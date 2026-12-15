package handler

// 「简历模板」面板那一栏的后端出口测试（2026-10-21 起，2026-10-23 上传改语义后重写）。
//
// 这一族与 Word 模板上传同源思路：产品接口都不带鉴权，每多一条可达路径就多一个面，
// 所以测试既验「能做的事」（列/预览/上传/删除），也验「不该做的事」（内置不可删、
// 非 HTML 拒收、超限拒收、多份拒收、无工作目录时上传报死）。
//
// 2026-10-23 那一改加了三条只有真 handler 才量得到的事实，都靠剧本化的假客户端量：
//  1. 上传落盘的**不是上传那份原文**，而是 agent 整理出的模板语法（原文里的真实内容搬进配套数据）；
//  2. 模型不可用 / 整理不合格 ⇒ 盘上什么都不许留（「存一份没整理的原文」就是把失败推迟）；
//  3. 配套数据与模板同生共死：列表里标 hasData、预览空 data 时用它、删模板时一起删。

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/render"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// rtEnv 一次简历模板请求的环境：真 router + 指向临时目录的 worker（落盘根 = rootDir/workspace）。
type rtEnv struct {
	router  *services.Router
	rootDir string
	// llm 本环境挂上的假模型（没挂过为 nil）。断言侧用它回看「模型真被叫了几次、收到了什么」。
	llm *rtStubClient
	// mc 工厂被调用时收到的那份模型配置（= 本环境这个员工的生效配置）。
	// 回包里的 model 必须与它逐字相同：写死一个模型名就量不到「回包报的模型不是真用了的那个」。
	mc cfg.ModelConfig
}

// rtWorkerID 夹具员工 id。
const rtWorkerID = "wk-resume-tpl"

// rtPath 各末段的完整路径（末段不同：list/preview/uploads 与 delete 的 :id）。
func rtPath(workerID, tail string) string {
	return WORKER_LOOP_PREFIX + "/" + workerID + "/agentloop/template-library" + tail
}

// rtSetup 建环境。rootDir 显式填 t.TempDir()：Workspace() = rootDir/workspace 是落盘根，
// 留空会走默认目录链，把断言指向一个每次不同的路径。

// tools 可变参是给「上传整理那一趟真调用工具」那一族用的：不传＝注册表缺席，
// 工具那一维整条不开（下发清单仍只有那颗输出工具）。写成可变参而不是另起一份夹具，
// 是为了让全族共用同一个数据根与同一枚员工行——两份夹具迟早对不上账。
func rtSetup(t *testing.T, tools ...tsvc.ToolRegistry) *rtEnv {
	t.Helper()
	dir := t.TempDir()
	factory, err := dao.NewFactory(filepath.Join(dir, "mowen.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { factory.Close() })
	if _, err := factory.Workers.Create(&daosvc.Worker{ID: rtWorkerID, Name: "简历模板员工",
		WorkingDir: dir}); err != nil {
		t.Fatalf("建测试员工失败: %v", err)
	}
	loops, nodes, edges, runs, nodeRuns := loopdao.NewSqliteLoopDaos(factory.DB())
	wh := NewWorkerHandler(nil, cfg.CreateFromArgs([]string{"--rootDir", dir}),
		nil, factory.Workers, nil, nil, nil, nil, nil, nil)
	var reg tsvc.ToolRegistry
	if len(tools) > 0 {
		reg = tools[0]
	}
	h := NewAgentLoopHandler(nil, wh, loops, nodes, edges, runs, nodeRuns, nil, reg)
	router := services.NewRouter()
	h.Register(router)
	return &rtEnv{router: router, rootDir: dir}
}

// ───────────────────────────────────────────────────────── 假模型

// rtStubClient 剧本化的模型客户端：按「请求里下发的那颗工具名」作答。
//
// 刻意不写死工具名（tplimport 那边是包内常量）：真客户端就是照清单办的，
// 照清单答也让「清单只剩一颗工具」这件事本身被量到——名字漂了测试会当场红，而不是静默通过。
type rtStubClient struct {
	// replies 第 n 次 Chat 用第 n 条；用尽后重复最后一条。
	replies func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse
	// chatErr 非空＝每次调用都失败（演「模型那边连不上」）。
	chatErr error
	// reqs 收到的每一次请求原文。
	reqs []*clientmodel.ChatRequest
}

func (s *rtStubClient) Kind() string  { return "stub" }
func (s *rtStubClient) Model() string { return "stub-tpl" }

// Chat 记账并按剧本回一条。
func (s *rtStubClient) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	s.reqs = append(s.reqs, req)
	if s.chatErr != nil {
		return nil, s.chatErr
	}
	return s.replies(len(s.reqs), req), nil
}

// ChatStream 本族不发流式调用；真出现这条调用就是剧本没写好，直接判死。
func (s *rtStubClient) ChatStream(req *clientmodel.ChatRequest, l spi.StreamListener) (*clientmodel.ChatResponse, error) {
	return nil, errors.New("测试剧本没有准备流式调用")
}

// ListModels 同上，本族不探活。
func (s *rtStubClient) ListModels() (jsonx.Object, error) {
	return nil, errors.New("测试剧本没有准备探活")
}

// rtUseLLM 把 modelClientFactory 换成这份剧本（t.Cleanup 恢复默认工厂）。
// factoryErr 非空＝连客户端都造不出来（演「该员工没配模型」那一条硬失败）。
func rtUseLLM(t *testing.T, env *rtEnv, stub *rtStubClient, factoryErr error) {
	t.Helper()
	orig := modelClientFactory
	modelClientFactory = func(mc cfg.ModelConfig) (spi.ModelClient, error) {
		env.mc = mc
		if factoryErr != nil {
			return nil, factoryErr
		}
		return stub, nil
	}
	t.Cleanup(func() { modelClientFactory = orig })
	env.llm = stub
}

// rtToolName 取请求里下发的那唯一一颗工具名。
func rtToolName(t *testing.T, req *clientmodel.ChatRequest) string {
	t.Helper()
	if len(req.Tools) != 1 {
		t.Fatalf("上传整理应只下发一颗强制工具，实际 %d：%s", len(req.Tools), req.Tools.JSON())
	}
	one := jsonx.ToObject(req.Tools[0])
	if one == nil {
		t.Fatalf("工具清单第 0 项不是对象：%s", req.Tools.JSON())
	}
	return one.Obj("function").Str("name")
}

// rtAnswerWith 按给定模板与数据拼一条工具调用响应（arguments 交给客户端原样吐）。
func rtAnswerWith(t *testing.T, req *clientmodel.ChatRequest, tpl string, data map[string]any) *clientmodel.ChatResponse {
	t.Helper()
	args, err := json.Marshal(map[string]any{"template": tpl, "data": data})
	if err != nil {
		t.Fatal(err)
	}
	return &clientmodel.ChatResponse{
		FinishReason: "stop",
		ToolCalls: []clientmodel.ToolCall{{
			ID: "call_1", Type: "function", Name: rtToolName(t, req), Arguments: string(args),
		}},
	}
}

// rtDataFixture 一份能过 render.ValidateDocData 的配套数据（假模型交出去的那一份）。
// rtDataFixture 一份能过通用结构校验的配套数据（假模型交出去的那一份）。
func rtDataFixture() map[string]any {
	return map[string]any{
		"basic":                 map[string]any{"name": "李四", "title": "前端工程师"},
		"skillContent":          "Vue、TypeScript",
		"selfEvaluationContent": "五年前端经验。",
	}
}

// rtPlainDoc 上传用的成品文档：一处模板引用都没有 ⇒ 后台必须走「整理成模板语法」那一档。
const rtPlainDoc = `<!doctype html><html><body><h1>王五</h1><p>某公司 前端</p></body></html>`

// rtGoodTpl 假模型整理出来的那份模板（含一枚只有它能证明的标记串，盘上比对就认它）。
const rtGoodTpl = `<!doctype html><html><head><style>/*RT-AGENT-8842*/</style></head>` +
	`<body><h1>{{.Basic.Name}}</h1><p>{{.Basic.Title}}</p></body></html>`

// rtBlankTpl 语法合法、也能渲出来，但通篇不引用任何配套数据 ⇒ 渲出来的页面里看不到数据里的任何内容，
// 触发通用化之后那道「页面里要看得见数据」的判据（取代旧的「必须有姓名」）。
const rtBlankTpl = `<!doctype html><html><head></head><body><h1>模板占位标题</h1>` +
	`<p>这是一份没有用到任何配套数据的模板</p></body></html>`

// rtReq 发一次请求，返回 (状态码, 包络 data, message)。
func rtReq(t *testing.T, env *rtEnv, method, path string, body io.Reader, contentType string) (int, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)
	var out struct {
		OK      bool           `json:"ok"`
		Data    map[string]any `json:"data"`
		Message string         `json:"message"`
	}
	if w.Body.Len() > 0 {
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatalf("响应不是 JSON 包络：%q", w.Body.String())
		}
	}
	return w.Code, out.Data, out.Message
}

// rtList 取模板库列表（data.templates 已是 []any）。
func rtList(t *testing.T, env *rtEnv) []any {
	t.Helper()
	code, data, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, ""), nil, "")
	if code != 200 {
		t.Fatalf("list code=%d message=%q", code, msg)
	}
	list, _ := data["templates"].([]any)
	return list
}

// rtListByID 列表按 id 索引（断言 hasData 与行数用）。
func rtListByID(t *testing.T, env *rtEnv) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, it := range rtList(t, env) {
		m, _ := it.(map[string]any)
		id, _ := m["id"].(string)
		out[id] = m
	}
	return out
}

// rtUpload 装配并发送一次上传：若干份文件 + 那句提示词（prompt 传空就是不写）。
func rtUpload(t *testing.T, env *rtEnv, files [][2]string, prompt string) (int, map[string]any, string) {
	t.Helper()
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	for _, f := range files {
		part, err := mw.CreateFormFile(resumeTplField, f[0])
		if err != nil {
			t.Fatalf("装配 multipart 失败: %v", err)
		}
		if _, err := part.Write([]byte(f[1])); err != nil {
			t.Fatalf("写入部件失败: %v", err)
		}
	}
	if prompt != "" {
		if err := mw.WriteField(resumeTplPromptField, prompt); err != nil {
			t.Fatalf("写入提示词字段失败: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/uploads"), body, mw.FormDataContentType())
}

// rtUserDir 用户模板落盘目录：**全局模板库**（<数据根>/work/template/）。
//
// 走 render.ResumeLibraryBase 这一只手，与 handler.resumeTplBaseDir、执行侧 nodes.resumeLibraryDir
// 三处共用同一条规则——写死形状（比如 rootDir/template）会让测试比产品先认一套货币，
// 那一条「面板列得出、节点读不到」的静默失败就量不到了。
// 底下那两层名字（work/template）只能写死：libraryDir 是包内私有，测试拿不到，
// 所以这两枚字面值就是「改址」那条改动的现形处，改它必须一起改 render.libraryDir。
//
// 2026-10-24 起这一处不再按员工分家（旧状是每个员工工作目录一份）：内置那 9 套对哪个员工都
// 一视同仁，新增的也该一视同仁——否则换一个员工就看不到自己刚传的那份，而盘上那份好好地躺在
// 另一个员工的目录里。2026-10-27 与暂存、上传附件一起收进 <数据根>/work 这一圈。
func rtUserDir(env *rtEnv) string {
	return filepath.Join(render.ResumeLibraryBase(env.rootDir), "work", "template")
}

// TestResumeTemplateListHasNineBuiltin 列表只读、内置 9 套齐全且 builtin=true、hasData=false。
func TestResumeTemplateListHasNineBuiltin(t *testing.T) {
	env := rtSetup(t)
	list := rtList(t, env)
	if len(list) != 9 {
		t.Fatalf("内置模板应为 9 套，实际 %d：%v", len(list), list)
	}
	for _, it := range list {
		m, _ := it.(map[string]any)
		if m["builtin"] != true {
			t.Fatalf("内置模板 builtin 必须为 true：%v", m)
		}
		// 内置那 9 套在这一趟是 false：它们只落了 .html，没人给它们配过 .json。
		// 判据看的是 <id>.json 在不在，不是「它是不是内置」——真有人给 classic 配一份配套数据，
		// 这一格就该跟着翻，届时要改的是这条用例而不是产品里的 if。
		if m["hasData"] != false {
			t.Fatalf("内置模板 hasData 必须为 false：%v", m)
		}
	}
}

// TestResumeTemplateUploadRunsAgentAndPersistsPair 上传一份成品文档 ⇒ 后台 agent 整理成模板，
// 落盘的是**整理出来的那一份**（不是原文），配套数据同主干落盘，列表标 hasData，回执带档位与轮数。
func TestResumeTemplateUploadRunsAgentAndPersistsPair(t *testing.T) {
	env := rtSetup(t)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}
	rtUseLLM(t, env, stub, nil)

	code, data, msg := rtUpload(t, env, [][2]string{{"我的模板.html", rtPlainDoc}}, "保留单栏版式，联系方式放右上角")
	if code != 200 {
		t.Fatalf("upload code=%d message=%q", code, msg)
	}
	if len(stub.reqs) != 1 {
		t.Fatalf("首轮即合格应只叫一次模型，实际 %d 次", len(stub.reqs))
	}

	// 回执：档位 + 人话说明 + 轮数 + 引用清单 + 那份数据 + 用的哪个模型。
	if data["mode"] != "convert" {
		t.Errorf("mode 应为 convert（上传的是成品文档），实际 %v", data["mode"])
	}
	if desc, _ := data["modeDesc"].(string); !strings.Contains(desc, "整理成模板语法") {
		t.Errorf("modeDesc 应说清做了什么：%v", data["modeDesc"])
	}
	if att, _ := data["attempts"].(float64); int(att) != 1 {
		t.Errorf("attempts 应为 1，实际 %v", data["attempts"])
	}
	refs, _ := data["refs"].([]any)
	if len(refs) == 0 || refs[0] != "Basic" {
		t.Errorf("refs 应带出模板引用到的根名，实际 %v", refs)
	}
	if s, _ := data["data"].(string); !strings.Contains(s, "李四") {
		t.Errorf("回包的 data 应是整理出来那份：%q", data["data"])
	}
	if m, _ := data["model"].(string); m != env.mc.Model {
		t.Errorf("回包的 model 应是本次真正用的那个（%q），实际 %q", env.mc.Model, m)
	}

	saved, _ := data["templates"].([]any)
	if len(saved) != 1 {
		t.Fatalf("upload 应回执 1 份，实际 %d：%v", len(saved), saved)
	}
	item, _ := saved[0].(map[string]any)
	id, _ := item["id"].(string)
	if id != "我的模板" {
		t.Fatalf("落库 id 应为「我的模板」（basename 去 .html），实际 %q", id)
	}
	if item["hasSchema"] != true {
		t.Fatalf("回执那一行必须标 hasSchema=true（数据规则与模板同批落盘）：%v", item)
	}

	// 模型收到的那一条请求：原文与那句提示词都要在场（少一句就是「传了提示词没作用」）。
	first := stub.reqs[0]
	dumped := strings.Join(messageBodies(first.Messages), "\n")
	if !strings.Contains(dumped, rtPlainDoc) {
		t.Error("模型没收到上传的原文")
	}
	if !strings.Contains(dumped, "保留单栏版式") {
		t.Error("模型没收到面板上写的那句提示词")
	}

	dir := rtUserDir(env)
	// 落盘的模板 = 整理出来的那一份（认那枚只有它才有的标记串）。
	onDisk, err := os.ReadFile(filepath.Join(dir, id+".html"))
	if err != nil {
		t.Fatalf("整理后的模板未落盘：%v", err)
	}
	if !strings.Contains(string(onDisk), "RT-AGENT-8842") {
		t.Fatalf("落盘的不是 agent 整理出来的那一份：%q", onDisk)
	}
	// 反向一条：**不许是上传那份原文**。原样落盘就是 2026-10-23 改掉的那个旧形状：
	// 面板列得出它、节点用不了它（一处 {{.字段}} 都没有），选中后下一轮跑出来还是缺省那套。
	if strings.Contains(string(onDisk), "王五") {
		t.Fatal("上传的原文被原样落盘了：整理环节没生效")
	}
	// 数据规则同目录同主干（2026-10-26：每份模板一份 <id>.schema.json，按刚落盘那一份模板推导）。
	ud, err := os.ReadFile(filepath.Join(dir, id+".schema.json"))
	if err != nil {
		t.Fatalf("数据规则未落盘：%v", err)
	}
	// 推导出来的那一版必须说得出这份模板引用到的栏目（rtGoodTpl 引的是 basic）。
	if !strings.Contains(string(ud), "basic") {
		t.Fatalf("数据规则内容不对（没推出这份模板引用到的栏目）：%s", ud)
	}
	// 反向一条：不再写 `<id>.json` 那份配套数据（2026-10-26 裁定「预览示例不需要，砍掉」）。
	if _, err := os.Stat(filepath.Join(dir, id+".json")); !os.IsNotExist(err) {
		t.Fatal("还在落配套数据 <id>.json：那一族已整族撤掉，留着就是一份没有读者的演示数据")
	}
	// 反向一条：不许落到数据根工作区那一层（节点侧读的是员工工作目录，两处不同货币＝「选了没生效」）。
	if _, err := os.Stat(filepath.Join(env.rootDir, "workspace", "resume-templates")); !os.IsNotExist(err) {
		t.Fatal("模板库落到了数据根工作区那一层：那里不是节点侧读模板的地方")
	}

	byID := rtListByID(t, env)
	if len(byID) != 10 {
		t.Fatalf("上传后列表应为 10 项（配套数据不占一行），实际 %d", len(byID))
	}
	if byID[id]["hasSchema"] != true {
		t.Errorf("列表里这一行应标 hasSchema：%v", byID[id])
	}
}

// TestResumeTemplateUploadModelUnavailableWritesNothing 模型不可用 ⇒ 409 报死，盘上什么都不留。
//
// 这一条钉的是 2026-10-23 的裁定：不许回落成「那就先把原文存着」。
// 存一份没整理过的文档进模板库，用户看到的是一颗绿勾 + 一行选不出内容的模板。
func TestResumeTemplateUploadModelUnavailableWritesNothing(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{}, errors.New("没有配置 provider"))
	code, _, msg := rtUpload(t, env, [][2]string{{"我的模板.html", rtPlainDoc}}, "")
	if code != http.StatusConflict {
		t.Fatalf("模型不可用应 409，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "provider") {
		t.Fatalf("报错应带上模型那边的原因：%q", msg)
	}
	if _, err := os.Stat(rtUserDir(env)); !os.IsNotExist(err) {
		t.Fatal("模型不可用时不许创建模板目录")
	}
	if list := rtList(t, env); len(list) != 9 {
		t.Fatalf("列表应仍是 9 套内置，实际 %d", len(list))
	}
}

// TestResumeTemplateUploadAgentFailureWritesNothing 模型一直交不合格的东西 ⇒ 400 报死、什么都不留。
func TestResumeTemplateUploadAgentFailureWritesNothing(t *testing.T) {
	env := rtSetup(t)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		// 每一轮都只吐一段正文：一条产出通道都不走。
		return &clientmodel.ChatResponse{Content: "我已经整理好了，请看上文。", FinishReason: "stop"}
	}}
	rtUseLLM(t, env, stub, nil)
	code, _, msg := rtUpload(t, env, [][2]string{{"我的模板.html", rtPlainDoc}}, "")
	if code != 400 {
		t.Fatalf("整理失败应 400，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "整理模板失败") || !strings.Contains(msg, "模板与数据规则都没有落盘") {
		t.Fatalf("理由要说清没保存：%q", msg)
	}
	// 旧文案「没有保存任何文件」在这一族已经不再诚实：盘上确实留了一份过程留痕（裁定「失败保留」）。
	// 这句换掉的同时必须点名落点——不给路径的「保留」等于不存在。
	if !strings.Contains(msg, "tempagentloop") {
		t.Fatalf("失败回执没带上过程留痕的落点：%q", msg)
	}
	if len(stub.reqs) != 3 {
		t.Fatalf("应当烧满 3 轮（1+2 次重问）后报死，实际 %d 轮", len(stub.reqs))
	}
	if _, err := os.Stat(filepath.Join(rtUserDir(env), "我的模板.html")); !os.IsNotExist(err) {
		t.Fatalf("整理失败却在盘上留下了模板：%v", err)
	}
	if _, err := os.Stat(filepath.Join(rtUserDir(env), "我的模板.json")); !os.IsNotExist(err) {
		t.Fatalf("整理失败却在盘上留下了配套数据：%v", err)
	}
	// ⚠ 这里**不再断言模板目录不存在**（旧的一条是 `os.Stat(rtUserDir) ⇒ IsNotExist`）：
	// 整理那趟的提示词要读 内置/ 那一层的范例，那一次读会顺手把出厂 9 份补齐（TemplateBytes 的惰性自愈）。
	// 目录和那 9 份是程序自己该长的东西，不是这次失败的产物——这一条要拦的是「这次那份没留下」。
}

// TestResumeTemplateUploadRepairLoopSettles 首轮交的模板渲出来是白纸 ⇒ 第二轮扶正了才落盘，attempts=2。
func TestResumeTemplateUploadRepairLoopSettles(t *testing.T) {
	env := rtSetup(t)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		if n == 1 {
			// 第一轮：模板通篇不引用任何配套数据 ⇒ 渲出来是白纸，
			// 被「页面里要看得见数据」那道通用判据拦下。
			return rtAnswerWith(t, req, rtBlankTpl, rtDataFixture())
		}
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}
	rtUseLLM(t, env, stub, nil)
	code, data, msg := rtUpload(t, env, [][2]string{{"两轮模板.html", rtPlainDoc}}, "")
	if code != 200 {
		t.Fatalf("第二轮扶正后应 200，code=%d message=%q", code, msg)
	}
	if att, _ := data["attempts"].(float64); int(att) != 2 {
		t.Fatalf("attempts 应为 2，实际 %v", data["attempts"])
	}
	// 第二轮的请求里必须带着第一轮那份不合格清单（否则「重问」只是重发同一句提示词）。
	second := strings.Join(messageBodies(stub.reqs[1].Messages), "\n")
	if !strings.Contains(second, "没有引用任何数据字段") {
		t.Fatalf("第二轮没带上不合格清单：%q", second)
	}
}

// TestResumeTemplateUploadRejectsTwoFiles 一次只整理一份（同步等待，且档位说明每份不同）。
func TestResumeTemplateUploadRejectsTwoFiles(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	code, _, msg := rtUpload(t, env, [][2]string{
		{"第一份.html", rtPlainDoc},
		{"第二份.html", rtPlainDoc},
	}, "")
	if code != 400 {
		t.Fatalf("多份应 400，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "一次只能整理一份") {
		t.Fatalf("理由应说清只收一份：%q", msg)
	}
	if env.llm != nil && len(env.llm.reqs) != 0 {
		t.Fatal("多份拒收时不该调用模型")
	}
	if _, err := os.Stat(rtUserDir(env)); !os.IsNotExist(err) {
		t.Fatal("多份拒收时不许创建模板目录")
	}
}

// TestResumeTemplateUploadRollbacksTemplateWhenSchemaFails 两步落盘是一个整体（handler 口径 3）：
// 数据规则那一步写不进去，刚存下的模板必须一起删掉——留着就是面板上一行标着 hasSchema、
// 点进去却读不到规则的假记录，而它看起来像成功。
//
// 让第二步单独失败不靠注入桩：先把 <id>.schema.json 那一格占成**目录**。SaveUserSchema 走覆盖式
// 写文件，写进同名目录必然失败，而第一步（模板 .html）不受影响——两处只有真实磁盘能给这一档形状。
func TestResumeTemplateUploadRollbacksTemplateWhenSchemaFails(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	dir := rtUserDir(env)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建模板目录失败：%v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "配套回滚.schema.json"), 0o755); err != nil {
		t.Fatalf("把数据规则那一格占成目录失败：%v", err)
	}

	code, _, msg := rtUpload(t, env, [][2]string{{"配套回滚.html", rtPlainDoc}}, "")
	if code == 200 {
		t.Fatalf("数据规则存不下去时不该报成功：code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "模板与数据规则都没有落盘") || !strings.Contains(msg, "tempagentloop") {
		t.Fatalf("理由要说清什么都没留、且点名留痕落点：%q", msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "配套回滚.html")); !os.IsNotExist(err) {
		t.Fatal("模板没跟着回滚：盘上留下一行标着有数据规则、实际读不到的假记录")
	}
	if len(rtList(t, env)) != 9 {
		t.Fatalf("列表应仍是 9 套内置，实际 %d", len(rtList(t, env)))
	}
}

// TestResumeTemplateUploadAcceptsHtm .htm 与 .html 同等对待，且 id 不拖尾扩展名。
func TestResumeTemplateUploadAcceptsHtm(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	code, data, msg := rtUpload(t, env, [][2]string{{"我的文档.htm", rtPlainDoc}}, "")
	if code != 200 {
		t.Fatalf(".htm 应被收下，code=%d message=%q", code, msg)
	}
	saved, _ := data["templates"].([]any)
	id, _ := saved[0].(map[string]any)["id"].(string)
	// id 之后要进 workConfig.theme，节点侧按它拼 <id>.html：留一个点就成了对不上账的第二把尺。
	if id != "我的文档" {
		t.Fatalf("落库 id 不该带 .htm，实际 %q", id)
	}
	if _, err := os.Stat(filepath.Join(rtUserDir(env), "我的文档.html")); err != nil {
		t.Fatalf("落盘文件名应由 userTemplatePath 统一补 .html：%v", err)
	}
}

// TestResumeTemplateDeleteRemovesCompanion 删模板必须把数据规则一起删（留孤儿＝下次同名串台）。
func TestResumeTemplateDeleteRemovesCompanion(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	if code, _, msg := rtUpload(t, env, [][2]string{{"成对删除.html", rtPlainDoc}}, ""); code != 200 {
		t.Fatalf("上传失败 code=%d message=%q", code, msg)
	}
	dir := rtUserDir(env)
	if _, err := os.Stat(filepath.Join(dir, "成对删除.schema.json")); err != nil {
		t.Fatalf("数据规则没落盘：%v", err)
	}
	if code, _, msg := rtReq(t, env, http.MethodDelete, rtPath(rtWorkerID, "/templates?path=成对删除"), nil, ""); code != 200 {
		t.Fatalf("删除失败 code=%d message=%q", code, msg)
	}
	for _, name := range []string{"成对删除.html", "成对删除.schema.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("删除后仍留着 %s：%v", name, err)
		}
	}
	if list := rtList(t, env); len(list) != 9 {
		t.Fatalf("删除后列表应回到 9，实际 %d", len(list))
	}
}

// TestResumeTemplateUploadRejectsNonHtml 非 HTML 整批 400，且理由点名文件与扩展名。
//
// 这一条不需要假客户端：扩展名闸排在调用模型**之前**，所以不合格的文件一次模型都不该叫。
func TestResumeTemplateUploadRejectsNonHtml(t *testing.T) {
	env := rtSetup(t)
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	part, _ := mw.CreateFormFile(resumeTplField, "简历.txt")
	_, _ = part.Write([]byte("plain"))
	_ = mw.Close()
	code, _, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/uploads"), body, mw.FormDataContentType())
	if code != 400 {
		t.Fatalf("非 HTML 应 400，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "简历.txt") || !strings.Contains(msg, ".txt") {
		t.Fatalf("退回理由没点名文件与扩展名：%q", msg)
	}
	// 落盘目录不应被创建（一份都没保存）。
	if _, err := os.Stat(rtUserDir(env)); !os.IsNotExist(err) {
		t.Fatalf("拒收时不应创建落盘目录")
	}
}

// TestResumeTemplateDeleteBuiltinRejected 出厂模板不可删 → 400，且理由说清「删了也会长回来」。
//
// 2026-10-24 改址之后这一条的理由换了口径：出厂件现在是 内置/ 那一层里的真文件，删得掉，
// 但下次启动 ReleaseBuiltinTemplates 会按出厂字节补回来——所以「删了没意义」必须说破，
// 否则用户在盘上删一次就以为永久删掉了（旧文案那句「它嵌在二进制里」已经不再是理由）。
func TestResumeTemplateDeleteBuiltinRejected(t *testing.T) {
	env := rtSetup(t)
	code, _, msg := rtReq(t, env, http.MethodDelete, rtPath(rtWorkerID, "/templates?path=classic"), nil, "")
	if code != 400 {
		t.Fatalf("删内置应 400，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "不可删除") {
		t.Fatalf("理由应说明这是不可删的那一类：%q", msg)
	}
	if !strings.Contains(msg, "补回来") {
		t.Fatalf("理由要点名「下次启动会补回来」这一层后果：%q", msg)
	}
}

// TestResumeTemplateAcceptExt 直接量判据：扩展名关（六枚放行）与大小关（不真传 8MB）。
//
// 2026-10-23 起这一格不再只收 HTML：pdf / docx / pptx / ppt 也在列（ppt 为的是给它一句
// 点名解法的拒绝语），所以「认的扩展名」这条断言必须把四种都钉上——只钉 .html 的话，
// 哪天有人把这张表改回单枚，测试照样绿，而用户那边是「选了 PDF 被拒、看不出为什么」。
func TestResumeTemplateAcceptExt(t *testing.T) {
	bad := &multipart.FileHeader{Filename: "a.txt", Size: 100}
	if name, why := resumeTplAccept(bad); name != "" || !strings.Contains(why, ".txt") {
		t.Fatalf("name=%q why=%q，不认的扩展名要拒并点名它", name, why)
	}
	if name, why := resumeTplAccept(&multipart.FileHeader{Filename: "无扩展名", Size: 100}); name != "" || !strings.Contains(why, "没有扩展名") {
		t.Fatalf("name=%q why=%q，没有扩展名要单独念出来", name, why)
	}
	for _, fn := range []string{"ok.html", "OK.HTML", "ok.htm", "ok.pdf", "OK.PDF", "ok.docx", "ok.pptx", "ok.ppt"} {
		good := &multipart.FileHeader{Filename: fn, Size: 100}
		if name, why := resumeTplAccept(good); why != "" || name != fn {
			t.Fatalf("正常 %s 该放行，name=%q why=%q", fn, name, why)
		}
	}
	oversize := &multipart.FileHeader{Filename: "太大.html", Size: resumeTplFileMax + 1}
	if name, why := resumeTplAccept(oversize); name != "" || !strings.Contains(why, "超过单份上限") {
		t.Fatalf("超限该拒并点名上限，name=%q why=%q", name, why)
	}
}

// TestResumeTemplateIDOfEveryAcceptedExt 四种格式的上传文件名落盘时都不许带着那一枚扩展名。
//
// 2026-10-23 这一格从「只收 HTML」扩到四种格式才多出这一条：render.safeUserTemplateID 只剥
// .html/.htm，于是传一份 .pdf 会在面板上留下一行名叫「我的简历.pdf」的 HTML 模板——
// 它渲染出来是网页，名字却说自己是 PDF，而这个 id 还要进 workConfig.theme。
func TestResumeTemplateIDOfEveryAcceptedExt(t *testing.T) {
	cases := []struct{ in, want string }{
		{"a.html", "a"}, {"a.htm", "a"}, {"a.pdf", "a"}, {"a.docx", "a"},
		{"a.pptx", "a"}, {"a.ppt", "a"},
		// 主干里带点的那种只能剥**最后**一枚：写成按第一个点切会把「v1.2」也切掉。
		{"v1.2.html", "v1.2"},
		// 没有扩展名（用户改过名的那种）原样过，不许被切成空串——空 id 会回落到 tpl-<pid>。
		{"无扩展名", "无扩展名"},
	}
	for _, c := range cases {
		if got := resumeTplIDOf(c.in); got != c.want {
			t.Fatalf("resumeTplIDOf(%q)=%q，要 %q", c.in, got, c.want)
		}
	}
}

// TestResumeTemplateNameOf 模板名那一格（2026-10-24）：填了用他填的，空就回落到文件名。
// 前端 alRtpFillNameFromFile 替用户填的正是「文件名去扩展名」，两条路必须算出同一个名字，
// 否则面板上显示的名字与盘上落的名字分叉——而这种分叉界面上没有任何提示。
func TestResumeTemplateNameOf(t *testing.T) {
	empty := &multipart.Form{Value: map[string][]string{}}
	if got := resumeTplNameOf(empty, "我的简历.pdf"); got != "我的简历" {
		t.Fatalf("留空该回落成文件名去扩展名，got=%q", got)
	}
	if got := resumeTplNameOf(nil, "季度汇报.docx"); got != "季度汇报" {
		t.Fatalf("表单整体缺失时也该回落，got=%q", got)
	}
	blank := &multipart.Form{Value: map[string][]string{resumeTplNameField: {"   "}}}
	if got := resumeTplNameOf(blank, "a.pptx"); got != "a" {
		t.Fatalf("全是空白也算没填，got=%q", got)
	}
	filled := &multipart.Form{Value: map[string][]string{resumeTplNameField: {"  季度汇报 "}}}
	if got := resumeTplNameOf(filled, "a.pptx"); got != "季度汇报" {
		t.Fatalf("填了就用填的（两端空白要剥），got=%q", got)
	}
	// 填的不许被文件名悄悄改掉：这一格是用户起的名，回落只在「没填」时发生。
	if got := resumeTplNameOf(filled, "b.html"); got != "季度汇报" {
		t.Fatalf("填了却回落成了文件名，got=%q", got)
	}
}

// TestResumeTemplateNameFieldIsName 前端交的字段名与后端认的必须是同一枚。
// 这两处分住两侧：写岔了用户填的名字被静默忽略（落成文件名），而界面上只回一句「已整理成模板」。
func TestResumeTemplateNameFieldIsName(t *testing.T) {
	if resumeTplNameField != "name" {
		t.Fatalf("字段名是 %q：前端 fd.append('name', ...) 交的是 'name'", resumeTplNameField)
	}
}

// TestResumeTemplateKindOfEveryAcceptedExt 认的每一枚扩展名都要有一条「转成 HTML」的路，
// 且不等于 KindUnknown——这两张表分住两处（handler 的 resumeTplExts 与 tplimport.KindOf），
// 一边加一枚另一边忘了加，用户拿到的是一句「认不出这份文档的类型」的报错，
// 而那一句看着像文件坏了。
func TestResumeTemplateKindOfEveryAcceptedExt(t *testing.T) {
	for _, e := range resumeTplExts {
		if k := tplimport.KindOf("x" + e); k == tplimport.KindUnknown {
			t.Fatalf("扩展名 %s 在 resumeTplExts 里放行，tplimport.KindOf 却认不出它", e)
		}
	}
}

// TestResumeTemplateUnknownWorker404 员工不存在 → 404。
func TestResumeTemplateUnknownWorker404(t *testing.T) {
	env := rtSetup(t)
	code, _, msg := rtReq(t, env, http.MethodGet, rtPath("wk-not-exist", ""), nil, "")
	if code != 404 {
		t.Fatalf("未知员工应 404，code=%d message=%q", code, msg)
	}
}

// TestResumeTemplateSchemaUnknownWorker404 schema 读口同样先认员工：未知员工 → 404。
func TestResumeTemplateSchemaUnknownWorker404(t *testing.T) {
	env := rtSetup(t)
	code, _, msg := rtReq(t, env, http.MethodGet, rtPath("wk-not-exist", "/schema?template=classic"), nil, "")
	if code != 404 {
		t.Fatalf("未知员工应 404，code=%d message=%q", code, msg)
	}
}

// rtWriteLibTpl 往全局模板库根层直接落一份模板文件，返回它的 id（= 相对库根、去扩展名）。
//
// 绕开上传那一路（要挂假模型、走 agent 整理）：这一格测的是「库里有什么形状就读出什么形状」，
// 与它是怎么进库的无关。落盘目录走 rtUserDir 那一之手，写死路径就会测到一个产品里没有的库。
func rtWriteLibTpl(t *testing.T, env *rtEnv, name, html string) string {
	t.Helper()
	dir := rtUserDir(env)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建模板库目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(html), 0o644); err != nil {
		t.Fatalf("落夹具模板失败：%v", err)
	}
	return name
}

// TestResumeTemplateSchemaDerivesFromTheTemplateItself 一份**用户**模板的取值域来自它自己的引用，
// 不是出厂那 10 枚栏目键（2026-10-25 泛化批次 3 的承重判据）。
//
// 这一条钉的是面板那一格最坏的一种失效：取值域写死成简历清单之后，用户模板的栏目名（overview、items）
// 一律被读成「表外」，那一格填了也没人认——而账面只说「这轮不要求任何栏目」，读起来像配置没接上线。
func TestResumeTemplateSchemaDerivesFromTheTemplateItself(t *testing.T) {
	env := rtSetup(t)
	id := rtWriteLibTpl(t, env, "季度纪要",
		`<h1>{{.Title}}</h1><ul>{{range .Items}}<li>{{.Name}}</li>{{end}}</ul><p>{{.Footer}}</p>`)
	code, data, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/schema?template="+url.QueryEscape(id)), nil, "")
	if code != 200 {
		t.Fatalf("schema code=%d message=%q", code, msg)
	}
	if data["hasShape"] != true {
		t.Fatalf("这份模板明明有引用，hasShape 却是 %v", data["hasShape"])
	}
	if got := rtRootNames(data["roots"]); strings.Join(got, ",") != "footer,items,title" {
		t.Errorf("顶层栏目该是这份模板自己声明的那三枚（字典序）：%q（模板：%s）", got, id)
	}
	if data["builtin"] != false {
		t.Errorf("用户上传的模板被报成内置：%v", data["builtin"])
	}
	// 骨架必须是能解析的 JSON，且顶层键与 roots 逐枚对得上：面板把这两样分别画成预览与可选值，
	// 对不上就是两把尺——用户照预览填、系统照另一套判。
	skel, _ := data["skeleton"].(string)
	var obj map[string]any
	if err := json.Unmarshal([]byte(skel), &obj); err != nil {
		t.Fatalf("骨架不是合法 JSON：%q err=%v", skel, err)
	}
	for _, k := range rtRootNames(data["roots"]) {
		if _, has := obj[k]; !has {
			t.Errorf("roots 里的 %q 在骨架里找不到：%s", k, skel)
		}
	}
}

// TestResumeTemplateSchemaStaticTemplateHasNoShape 模板里一个数据引用都没有 ⇒ hasShape=false。
//
// 面板必须提前拿到这一格并说同一句话：执行那一刻的约束节点拿这种模板是**直接报死**的
// （拿空骨架去问模型「照这个格式写点什么」必然换回一份谁也用不上的 JSON）。
// 少这一格，用户就是选中一份渲不出东西的模板、跑一轮才知道为什么。
func TestResumeTemplateSchemaStaticTemplateHasNoShape(t *testing.T) {
	env := rtSetup(t)
	id := rtWriteLibTpl(t, env, "静态一页纸", `<p>固定文案，没有任何引用</p>`)
	code, data, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/schema?template="+id), nil, "")
	if code != 200 {
		t.Fatalf("schema code=%d message=%q", code, msg)
	}
	if data["hasShape"] != false {
		t.Errorf("没有引用的模板该回 hasShape=false，实际 %v", data["hasShape"])
	}
	if got := rtRootNames(data["roots"]); len(got) != 0 {
		t.Errorf("没有引用时顶层栏目该是空清单：%q", got)
	}
	if s, _ := data["skeleton"].(string); s != "{}" {
		t.Errorf("空形状的骨架该是 {}，实际 %q", s)
	}
}

// TestResumeTemplateSchemaNeedsTemplateParam 那一格留空与库里没有的那一份都必须报死并点名，
// 而不是回一份空形状——面板会把「空 roots」画成「这份模板不要求任何栏目」，那是假成功。
func TestResumeTemplateSchemaNeedsTemplateParam(t *testing.T) {
	env := rtSetup(t)
	if code, _, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/schema"), nil, ""); code != 400 {
		t.Errorf("缺 template 参数应 400，code=%d message=%q", code, msg)
	}
	code, _, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/schema?template=没有这一份"), nil, "")
	if code != 400 {
		t.Fatalf("库里没有的那份应 400，code=%d message=%q", code, msg)
	}
	if !strings.Contains(msg, "没有这一份") {
		t.Errorf("报错没点名读不到的是哪一枚 id：%q", msg)
	}
}

// TestResumeTemplateSchemaRoundTripsThroughFile 数据规则是**每份模板一枚落盘的文件**：
// 存进去的那一版，下次读回来的必须还是它（不是按模板重推的那一版）。
//
// 这一条钉的是 2026-10-26 那条裁定里最静默的那一半：读写顺序反了（每次打开都用模板重推一遍）、
// 或者压根没落盘，界面上都还是「有内容」，而人改过的规则就此消失、且没有任何报错。
// 反向一条也在里面：不合法的 JSON 一律拒，且拒了之后盘上那一版不许被冲掉。
func TestResumeTemplateSchemaRoundTripsThroughFile(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	if code, _, msg := rtUpload(t, env, [][2]string{{"规则往返.html", rtPlainDoc}}, ""); code != 200 {
		t.Fatalf("上传失败 code=%d message=%q", code, msg)
	}
	// 上传那一趟已经推导落盘：读回来必须认「盘上那一版」（fromFile=true）。
	code, got, msg := rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/schema?template=规则往返"), nil, "")
	if code != 200 {
		t.Fatalf("schema code=%d message=%q", code, msg)
	}
	if got["fromFile"] != true {
		t.Fatalf("上传落盘的那份规则没被认成盘上那一版：%v", got)
	}
	if _, err := os.Stat(filepath.Join(rtUserDir(env), "规则往返.schema.json")); err != nil {
		t.Fatalf("数据规则没落盘：%v", err)
	}

	// 改一版存进去（比推出来的那一版多声明一栏 extra）。
	mine := `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object",` +
		`"properties":{"extra":{"type":"string"},"basic":{"type":"object"}},"required":["extra"]}`
	payload, _ := json.Marshal(map[string]string{"template": "规则往返", "schema": mine})
	if code, _, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/schema"),
		bytes.NewReader(payload), "application/json"); code != 200 {
		t.Fatalf("保存规则失败 code=%d message=%q", code, msg)
	}
	code, got, msg = rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/schema?template=规则往返"), nil, "")
	if code != 200 {
		t.Fatalf("schema code=%d message=%q", code, msg)
	}
	if s, _ := got["schema"].(string); !strings.Contains(s, "extra") {
		t.Fatalf("存进去的那一版没被读回来：%q", s)
	}
	// 取值域跟着**文件**走（人在规则里加了一栏，勾选框那一格就该多出一项）。
	roots := rtRootNames(got["roots"])
	if len(roots) == 0 || roots[0] != "basic" {
		t.Fatalf("roots 没跟着规则文件走：%v（期望至少含 basic，且按字典序）", roots)
	}
	for _, r := range roots {
		if r == "extra" {
			return
		}
	}
	t.Fatalf("roots 里没有人在规则文件里加的那一栏 extra：%v", roots)
}

// TestResumeTemplateSchemaSaveRejectsBrokenJSON 不合法的数据规则一律拒（400），
// 且拒了之后盘上原来那一版不许被冲掉——「保存失败」把上一版也一起带走是最难查的那一族。
func TestResumeTemplateSchemaSaveRejectsBrokenJSON(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		return rtAnswerWith(t, req, rtGoodTpl, rtDataFixture())
	}}, nil)
	if code, _, msg := rtUpload(t, env, [][2]string{{"坏规则.html", rtPlainDoc}}, ""); code != 200 {
		t.Fatalf("上传失败 code=%d message=%q", code, msg)
	}
	before, err := os.ReadFile(filepath.Join(rtUserDir(env), "坏规则.schema.json"))
	if err != nil {
		t.Fatalf("数据规则没落盘：%v", err)
	}
	for _, bad := range []string{"", "   ", "{不是 JSON", `["数组不是对象"]`} {
		payload, _ := json.Marshal(map[string]string{"template": "坏规则", "schema": bad})
		if code, _, msg := rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, "/schema"),
			bytes.NewReader(payload), "application/json"); code != 400 {
			t.Fatalf("规则 %q 应被拒，code=%d message=%q", bad, code, msg)
		}
	}
	after, err := os.ReadFile(filepath.Join(rtUserDir(env), "坏规则.schema.json"))
	if err != nil {
		t.Fatalf("拒收之后盘上那一版也没了：%v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("拒收把盘上那一版也冲掉了：%s", head(string(after), 120))
	}
}

// rtRootNames 把回包里的 roots 摊成字符串切片（jsonx 的 Array 解出来是 []any）。
func rtRootNames(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		s, _ := it.(string)
		out = append(out, s)
	}
	return out
}

// messageBodies 把一条消息列表摊成纯文本（断言「模型收到了什么」用，不看角色）。
func messageBodies(msgs []clientmodel.ChatMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Content)
	}
	return out
}
