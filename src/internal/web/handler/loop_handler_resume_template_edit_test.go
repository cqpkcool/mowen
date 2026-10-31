package handler

// 「改模板」那一页三条出口的测试（2026-10-24 新增：读源码 / 手改代码写回 / 按提示词改）。
//
// 住独立文件而不是塞进 loop_handler_resume_template_test.go：那一片已 765 行，
// 这三个出口各自要一段「为什么这条判据存在」的说明。夹具（rtEnv / rtUseLLM / rtReq）全复用。
//
// 三条判据是这一页独有的，别的地方量不到：
//  1. 出厂那 9 套**读得出、也改得动**（2026-10-24 改址：它们是 <数据根>/template/ 里的真文件，
//     不再嵌在二进制里）：writable 恒为 true，没填 as 就覆盖 内置/ 那一层那一份——
//     之所以不会「改一次就丢」，靠的是 ReleaseBuiltinTemplates 只补缺失、从不盖已存在的；
//  2. 手改那趟**不判像不像模板**：改出一版解析不过的也该让他存下去（报错由下一次预览给）；
//  3. 按提示词改那趟**不碰配套数据**（工具只收 template），且验收要拿现有数据真渲一遍。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// rtJSONBody 一个 JSON 请求体。
func rtJSONBody(t *testing.T, v map[string]any) *bytes.Reader {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(raw)
}

// rtPost 发一次 JSON POST（三条新出口都是 JSON 体，不是 multipart）。
func rtPost(t *testing.T, env *rtEnv, tail string, v map[string]any) (int, map[string]any, string) {
	t.Helper()
	return rtReq(t, env, http.MethodPost, rtPath(rtWorkerID, tail), rtJSONBody(t, v), "application/json")
}

// rtGetSource 读一份模板的源码。
func rtGetSource(t *testing.T, env *rtEnv, id string) (int, map[string]any, string) {
	t.Helper()
	return rtReq(t, env, http.MethodGet, rtPath(rtWorkerID, "/source?template="+id), nil, "")
}

// rtSaveUserTpl 直接往全局库里放一份用户模板（绕开上传那趟 agent：这一页的入参是现成模板）。
// 顺手存一份配套数据：按提示词改那趟的验收要拿它真渲一遍。
func rtSaveUserTpl(t *testing.T, env *rtEnv, rawID, html string) string {
	t.Helper()
	base := render.ResumeLibraryBase(env.rootDir)
	id, err := render.SaveUserTemplate(base, rawID, html)
	if err != nil {
		t.Fatalf("存用户模板失败: %v", err)
	}
	data, err := json.Marshal(rtDataFixture())
	if err != nil {
		t.Fatal(err)
	}
	if err := render.SaveUserData(base, id, data); err != nil {
		t.Fatalf("存配套数据失败: %v", err)
	}
	return id
}

// rtDiskTpl 读盘上那份模板字节（断言「真的写进去了」用）。
//
// ⚠ 这里问的是**产品那一条读口**（render.TemplateBytes），不是测试自己拼一遍落盘路径：
// 出厂那 9 枚的真位置是 `template/内置/<id>.html`，而这条「裸 id → 内置/ 那一层」的别名腿只有
// templateRel 一处出处（tree.go 口径 4）。测试再拼一遍就是第二把尺——它会在把路径改错的那一次
// 跟着一起错，或在一处改对、一处没改时红得指不到真凶。
// 用读口不削弱判据：出厂件那一份一旦被补出来就是出厂字节，写入若没落对位置这里读回来的还是旧字节，
// 与下面每一条「等于新内容」的断言同样报死。
func rtDiskTpl(t *testing.T, env *rtEnv, id string) string {
	t.Helper()
	b, err := render.TemplateBytes(render.ResumeLibraryBase(env.rootDir), id)
	if err != nil {
		t.Fatalf("盘上读不到模板（id=%s）: %v", id, err)
	}
	return string(b)
}

// TestResumeTemplateSourceReadsBuiltinAndUser 出厂与用户上传两份都读得出，且都标 writable。
func TestResumeTemplateSourceReadsBuiltinAndUser(t *testing.T) {
	env := rtSetup(t)

	code, data, msg := rtGetSource(t, env, "classic")
	if code != 200 {
		t.Fatalf("读内置模板源码 code=%d message=%q", code, msg)
	}
	if data["builtin"] != true {
		t.Errorf("classic 应标 builtin=true，实际 %v", data["builtin"])
	}
	// writable 现在是恒真的那一格：出厂件落在 内置/ 那一层，改它就是改盘上那一份（口径 4）。
	// 留着它是因为前端代码格照它决定「保存」那颗钮的文案，删了这格前端要现推。
	if data["writable"] != true {
		t.Errorf("出厂模板必须 writable=true（它就是盘上的一个文件），实际 %v", data["writable"])
	}
	if strings.TrimSpace(data["html"].(string)) == "" {
		t.Error("内置模板的源码是空的：这一页打开就是一格空框")
	}

	// 用户模板：builtin=false、源码与落盘那份**只差空白**（读出口格式化过，见 getResumeTemplateSource）。
	id := rtSaveUserTpl(t, env, "我的模板", rtGoodTpl)
	code, data, msg = rtGetSource(t, env, id)
	if code != 200 {
		t.Fatalf("读用户模板源码 code=%d message=%q", code, msg)
	}
	if data["builtin"] != false || data["writable"] != true {
		t.Errorf("用户模板应 builtin=false/writable=true，实际 %v / %v", data["builtin"], data["writable"])
	}
	got := data["html"].(string)
	// 逐字比已经不成立（2026-10-24 用户裁定「显示的 html 必须规范、格式化」），但**不许变成不比**：
	// 只比「剔掉全部空白之后逐字相同」，格式化那条不变量（只动空白、不动一个字符）就有了牙——
	// 读出口要是吞了 `{{.Basic.Name}}` 里的一个字母，这一格照样红。
	if rtDropWS(got) != rtDropWS(rtGoodTpl) {
		t.Errorf("读出来的源码与落盘那份不是同一份（剔空白后仍不同）：%q", got)
	}
	// 落盘那份是一整行，读出来必须变成多行：只验「同一份」的话，原样返回也会绿。
	if strings.Count(rtGoodTpl, "\n") > 0 || strings.Count(got, "\n") < 2 {
		t.Errorf("读出口没做格式化：盘上 %d 行 → 回包 %d 行",
			strings.Count(rtGoodTpl, "\n")+1, strings.Count(got, "\n")+1)
	}
}

// rtDropWS 剔掉字符串里全部空白，用于「只动空白」那一族的比较。
func rtDropWS(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// TestResumeTemplateSourceOverwritesBuiltin 不填 as 改出厂件 ⇒ 直接写回 内置/ 那一层那一份（口径 4）。
//
// 旧形状里这一路是 400「内置模板改不动，请另存」；2026-10-24 起出厂件与用户模板同一条写路，
// 于是这条判据换了一头：要验的是**改完重启不会被冲回出厂值**。
// 那一句靠的是释放那条规矩——只补那一层缺失的那一份，已存在一律不动（见 ReleaseBuiltinTemplates）。
func TestResumeTemplateSourceOverwritesBuiltin(t *testing.T) {
	env := rtSetup(t)
	code, data, msg := rtPost(t, env, "/source", map[string]any{"template": "classic", "html": rtGoodTpl})
	if code != 200 {
		t.Fatalf("改出厂模板应 200（它就是盘上那一份真文件），code=%d message=%q", code, msg)
	}
	if data["template"] != "classic" || data["renamed"] != false {
		t.Errorf("回包不对：template=%v renamed=%v（覆盖出厂件不该自造新名字）", data["template"], data["renamed"])
	}
	if rtDiskTpl(t, env, "classic") != rtGoodTpl {
		t.Error("出厂件没真写到盘上：写的是别处，或根本没写")
	}
	// 改过之后再跑一次释放，盘上那份必须原样（用户裁定「只补缺失」的现形处）。
	if _, err := render.ReleaseBuiltinTemplates(render.ResumeLibraryBase(env.rootDir)); err != nil {
		t.Fatalf("再释放一次失败：%v", err)
	}
	if rtDiskTpl(t, env, "classic") != rtGoodTpl {
		t.Error("释放把用户改过的出厂件冲回了出厂值——那是偷偷吃用户的编辑")
	}
}

// TestResumeTemplateSourceSaveAsAndOverwrite 填了 as ⇒ 另存成那一份；没填 ⇒ 覆盖当前这份。
func TestResumeTemplateSourceSaveAsAndOverwrite(t *testing.T) {
	env := rtSetup(t)
	id := rtSaveUserTpl(t, env, "我的模板", rtGoodTpl)

	// ① 另存：原那份原样留着，多出一份新的。
	const edited = "<!doctype html><html><body><h1>{{.Basic.Name}}</h1><!--RT-EDIT--></body></html>"
	code, data, msg := rtPost(t, env, "/source", map[string]any{"template": id, "html": edited, "as": "改过的"})
	if code != 200 {
		t.Fatalf("另存 code=%d message=%q", code, msg)
	}
	if data["template"] != "改过的" || data["renamed"] != true {
		t.Errorf("另存的回包不对：template=%v renamed=%v", data["template"], data["renamed"])
	}
	if rtDiskTpl(t, env, id) != rtGoodTpl {
		t.Error("另存把原来那份也改了：那是「另存」与「覆盖」没分开")
	}
	if rtDiskTpl(t, env, "改过的") != edited {
		t.Error("另存的那一份没真落到盘上")
	}

	// ② 覆盖：不填 as 时改的就是当前这份。
	code, data, msg = rtPost(t, env, "/source", map[string]any{"template": "改过的", "html": rtGoodTpl})
	if code != 200 {
		t.Fatalf("覆盖 code=%d message=%q", code, msg)
	}
	if data["template"] != "改过的" || data["renamed"] != false {
		t.Errorf("覆盖的回包不对：template=%v renamed=%v", data["template"], data["renamed"])
	}
	if rtDiskTpl(t, env, "改过的") != rtGoodTpl {
		t.Error("覆盖没写进盘上那一份")
	}
}

// TestResumeTemplateSourceRejectsEmptyCode 空代码不许存：那会把一份真模板清成空文件。
func TestResumeTemplateSourceRejectsEmptyCode(t *testing.T) {
	env := rtSetup(t)
	id := rtSaveUserTpl(t, env, "我的模板", rtGoodTpl)
	code, _, msg := rtPost(t, env, "/source", map[string]any{"template": id, "html": "   "})
	if code != 400 {
		t.Fatalf("空代码应报死（400），实际 %d message=%q", code, msg)
	}
	if rtDiskTpl(t, env, id) != rtGoodTpl {
		t.Error("报死之后盘上那份被改了")
	}
}

// rtReviseTpl 假模型改完的那一份（带一枚只有它能证明的标记串）。
const rtReviseTpl = `<!doctype html><html><head><style>/*RT-REVISED*/</style></head>` +
	`<body><h1>{{.Basic.Name}}</h1></body></html>`

// TestResumeTemplateReviseHappyPath 按提示词改：落盘的是模型改完的那一版，配套数据原样留着。
func TestResumeTemplateReviseHappyPath(t *testing.T) {
	env := rtSetup(t)
	id := rtSaveUserTpl(t, env, "我的模板", rtGoodTpl)

	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		raw, err := json.Marshal(map[string]any{"template": rtReviseTpl})
		if err != nil {
			t.Fatal(err)
		}
		return &clientmodel.ChatResponse{
			FinishReason: "stop",
			ToolCalls: []clientmodel.ToolCall{{
				ID: "call_1", Type: "function", Name: rtToolName(t, req), Arguments: string(raw),
			}},
		}
	}}
	rtUseLLM(t, env, stub, nil)

	code, data, msg := rtPost(t, env, "/revise", map[string]any{"template": id, "prompt": "左侧栏改成深色"})
	if code != 200 {
		t.Fatalf("按提示词改 code=%d message=%q", code, msg)
	}
	if data["template"] != id {
		t.Errorf("改的应是同一份（没填 as），实际 %v", data["template"])
	}
	// 回包里的 html 是**格式化过的那一版**（进代码格给用户看的），盘上那一份仍是模型原样输出的字节
	// ——两条各验一头：格式化只在读出口，不许顺手改写用户存下去的文件。
	if rtDropWS(data["html"].(string)) != rtDropWS(rtReviseTpl) {
		t.Errorf("回包里的模板不是模型改出来的那一版（剔空白后仍不同）：%q", data["html"])
	}
	if strings.Count(data["html"].(string), "\n") < 2 {
		t.Errorf("回包里的模板没格式化：%q", data["html"])
	}
	if rtDiskTpl(t, env, id) != rtReviseTpl {
		t.Error("改完的那一版没真落到盘上")
	}
	// 那一趟不许碰配套数据：改配色不该把简历里的经历也换掉。
	before, _ := json.Marshal(rtDataFixture())
	after, err := render.UserDataBytes(render.ResumeLibraryBase(env.rootDir), id)
	if err != nil {
		t.Fatalf("配套数据读不到了：%v（改模板那一趟不许动它）", err)
	}
	if string(before) != string(after) {
		t.Errorf("配套数据被改了：\n前 %s\n后 %s", before, after)
	}
	// 模型收到的是「原模板」与「用户那句要求」，两样都在才叫「照着改」。
	if len(stub.reqs) == 0 {
		t.Fatal("模型一次都没被叫：这一趟根本没跑")
	}
	joined := ""
	for _, m := range stub.reqs[0].Messages {
		joined += m.Content
	}
	if !strings.Contains(joined, "左侧栏改成深色") {
		t.Error("提示词里没有用户那句要求")
	}
	if !strings.Contains(joined, "{{.Basic.Name}}") {
		t.Error("提示词里没有当前那份模板的内容")
	}
}

// TestResumeTemplateReviseRejectsEmptyPrompt 没写提示词 ⇒ 报死（不知道要改成什么样）。
func TestResumeTemplateReviseRejectsEmptyPrompt(t *testing.T) {
	env := rtSetup(t)
	id := rtSaveUserTpl(t, env, "我的模板", rtGoodTpl)
	stub := &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		t.Fatal("没写提示词时不该调模型")
		return nil
	}}
	rtUseLLM(t, env, stub, nil)

	code, _, msg := rtPost(t, env, "/revise", map[string]any{"template": id, "prompt": "  "})
	if code != 400 {
		t.Fatalf("没写提示词应报死（400），实际 %d message=%q", code, msg)
	}
	if rtDiskTpl(t, env, id) != rtGoodTpl {
		t.Error("报死之后盘上那份被改了")
	}
}

// rtReviseStub 一条每次都交同一份模板的假模型（出厂件那两趟「按提示词改」共用剧本）。
func rtReviseStub(t *testing.T) *rtStubClient {
	t.Helper()
	return &rtStubClient{replies: func(n int, req *clientmodel.ChatRequest) *clientmodel.ChatResponse {
		raw, err := json.Marshal(map[string]any{"template": rtReviseTpl})
		if err != nil {
			t.Fatal(err)
		}
		return &clientmodel.ChatResponse{
			FinishReason: "stop",
			ToolCalls: []clientmodel.ToolCall{{
				ID: "call_1", Type: "function", Name: rtToolName(t, req), Arguments: string(raw),
			}},
		}
	}}
}

// TestResumeTemplateReviseBuiltinWithoutAsOverwrites 不填 as 改出厂件 ⇒ 写回 内置/ 那一层那一份（口径 4）。
//
// 旧形状是「必须另存，否则 400」；出厂件落成盘上真文件之后，这一路与用户模板同一条写路。
// 顺带量到一条新事实：读那一份输入时库里还没有它（rtSetup 不释放），
// 是 TemplateBytes 那次惰性自愈补出来的——没有它这一趟会在读输入时就报死。
func TestResumeTemplateReviseBuiltinWithoutAsOverwrites(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, rtReviseStub(t), nil)

	code, data, msg := rtPost(t, env, "/revise", map[string]any{"template": "classic", "prompt": "改成深色"})
	if code != 200 {
		t.Fatalf("改出厂模板应 200，code=%d message=%q", code, msg)
	}
	if data["template"] != "classic" || data["renamed"] != false {
		t.Errorf("回包不对：template=%v renamed=%v（覆盖出厂件不许自造新名字）", data["template"], data["renamed"])
	}
	if rtDiskTpl(t, env, "classic") != rtReviseTpl {
		t.Error("改好的出厂件没写回 内置/ 那一层那一份")
	}
}

// TestResumeTemplateReviseBuiltinWithAsLeavesBuiltin 填了 as ⇒ 另存成一份新的，出厂那一份原样不动。
//
// 这一条是「另存」与「覆盖」分开的那道闸在出厂件身上的形状：用户点了另存，
// 库里就该多一份、原来那份一个字都不变——静默顺手改掉了出厂件，下次启动也补不回来
// （释放只补缺失），那就是把别人的版式悄悄换成了这一版。
func TestResumeTemplateReviseBuiltinWithAsLeavesBuiltin(t *testing.T) {
	env := rtSetup(t)
	rtUseLLM(t, env, rtReviseStub(t), nil)

	// 先把 内置/ 那一层那一份放好：这一条要比的是「它一个字节没动」，那就得先有初值可读
	// （rtSetup 只建环境不释放，出厂件是被读或列表那一刻才落盘的）。
	base := render.ResumeLibraryBase(env.rootDir)
	if _, err := render.ReleaseBuiltinTemplates(base); err != nil {
		t.Fatalf("释放出厂模板失败：%v", err)
	}
	before := rtDiskTpl(t, env, "classic")
	if strings.Contains(before, "RT-REVISED") {
		t.Fatal("夹具一开场出厂件就带着改过的标记，后面那条断言成空话")
	}
	code, data, msg := rtPost(t, env, "/revise",
		map[string]any{"template": "classic", "prompt": "改成深色", "as": "深色经典"})
	if code != 200 {
		t.Fatalf("另存那一路 code=%d message=%q", code, msg)
	}
	if data["template"] != "深色经典" {
		t.Errorf("另存出来的名字不对：%v", data["template"])
	}
	if rtDiskTpl(t, env, "深色经典") != rtReviseTpl {
		t.Error("另存的那一份没真落到盘上")
	}
	if rtDiskTpl(t, env, "classic") != before {
		t.Error("另存把出厂那一份一起改了：它不该动")
	}
	// 出厂那份仍在 内置/ 那一层，且 BuiltinBytes 读的就是它（读口只有一条，别再从 embed 抄第二份）。
	b, err := render.BuiltinBytes(render.ResumeLibraryBase(env.rootDir), "classic")
	if err != nil {
		t.Fatalf("出厂模板读不到了：%v", err)
	}
	if string(b) != before {
		t.Error("BuiltinBytes 读出来的与盘上那份不同：说明还留着第二条读路")
	}
}
