package nuphus

import (
	"encoding/json"
	"errors"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/engine"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// fakeModelConfigDao 只实现 FindByID 的模型配置 DAO 替身。
//
// 其余方法刻意靠内嵌的 nil 接口留着：本批任何一条用例都不该走到它们，
// 一旦走到就是 nil panic（把「local 档不碰 DAO」这条承诺变成会响的东西，而不是注释）。
type fakeModelConfigDao struct {
	daosvc.IModelConfigDao
	// row 按 id 命中时要返回的那一行（nil 表示「不存在」）。
	row *daosvc.ModelConfigRow
	// err 非空表示读取失败（模拟数据库异常那一路）。
	err error
	// hits 记录被问了几次，用来判「这一档到底碰没碰表」。
	mu   sync.Mutex
	hits int
}

// FindByID 返回预设的那一行；id 不匹配时按「那一行不存在」处理（与真实 DAO 同语义）。
func (f *fakeModelConfigDao) FindByID(id string) (*daosvc.ModelConfigRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits++
	if f.err != nil {
		return nil, f.err
	}
	if f.row == nil || f.row.ID != id {
		return nil, nil
	}
	return f.row, nil
}

// hitCount 读取命中次数（加锁：handler 与断言不在同一 goroutine 上取数）。
func (f *fakeModelConfigDao) hitCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits
}

// bindDaoForTest 把 DAO 注入包级绑定口，并在用例结束后还原，避免污染同包其他测试。
func bindDaoForTest(t *testing.T, dao daosvc.IModelConfigDao) {
	t.Helper()
	prev := modelConfigs
	BindModelConfigs(dao)
	t.Cleanup(func() { BindModelConfigs(prev) })
}

// ocrConfigOf 造一份「全局配置 → 图像与 OCR」三格都填好的真配置对象（走 UpdateConfig，
// 因此顺带钉住「getter 读到的就是刚写进去的那一份」）。
func ocrConfigOf(t *testing.T, kind, modelConfigId, prompt string) config.ConfigService {
	t.Helper()
	c := config.NewAiManagementConfig(t.TempDir())
	patch := jsonx.NewObject()
	patch.Put("ocrEngine", kind)
	patch.Put("ocrModelConfigId", modelConfigId)
	patch.Put("ocrTaskPrompt", prompt)
	c.UpdateConfig(patch)
	return c
}

// ocrStubServer 起一台 OpenAI 兼容替身：把收到的请求体存下来，固定回一段带 rect 的 JSON 数组。
func ocrStubServer(t *testing.T, content string) (*httptest.Server, *string) {
	t.Helper()
	var mu sync.Mutex
	got := ""
	// content 本身是一段 JSON 文本，必须按字符串值转义后再嵌进回复里。
	quoted, err := json.Marshal(content)
	if err != nil {
		t.Fatalf("构造替身回复失败: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":` + string(quoted) + `}}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// TestResolveOcrLocalKeepsLegacyPath 钉 local（含未配置）档：引擎与既有工厂逐字同名，且不查表。
//
// 不查表这一半是承重墙：nuphus 的 42 条工具在无数据库的单测与冒烟里也在跑，
// 若 local 档也去 DAO 走一趟，那些场景会平白多一条报错路径。
func TestResolveOcrLocalKeepsLegacyPath(t *testing.T) {
	bindDaoForTest(t, &fakeModelConfigDao{row: &daosvc.ModelConfigRow{ID: "mc-1"}})
	ctx := services.OfConfig(t.TempDir(), ocrConfigOf(t, "local", "", ""))

	if got := resolveOcr(ctx).Name(); got != engine.NewOcrEngine().Name() {
		t.Fatalf("local 档应沿用原链路，got %q want %q", got, engine.NewOcrEngine().Name())
	}
}

// TestResolveOcrWithoutConfigDoesNotTouchDao 钉「配置里没选远程」这一整类场景都不碰 DAO：
// local 档、以及 ctx/config 缺席的兜底路径。
func TestResolveOcrWithoutConfigDoesNotTouchDao(t *testing.T) {
	dao := &fakeModelConfigDao{row: &daosvc.ModelConfigRow{ID: "mc-1"}}
	bindDaoForTest(t, dao)
	localName := engine.NewOcrEngine().Name()

	if got := resolveOcr(services.OfConfig(t.TempDir(), ocrConfigOf(t, "local", "mc-1", "要带 rect"))).Name(); got != localName {
		t.Fatalf("local 档即使残留了 id 也不该切远程: %q", got)
	}
	if got := resolveOcr(services.New(t.TempDir(), "", "", nil, nil, nil)).Name(); got != localName {
		t.Fatalf("ctx 无配置时应回原链路: %q", got)
	}
	if got := resolveOcr(nil).Name(); got != localName {
		t.Fatalf("ctx 为 nil 时应回原链路: %q", got)
	}
	if dao.hitCount() != 0 {
		t.Fatalf("local/无配置场景不该查模型配置表，实际查了 %d 次", dao.hitCount())
	}
}

// TestResolveOcrOffIsStub 钉 off 档直接给桩：不查表、Available 为 true 但结果恒空。
func TestResolveOcrOffIsStub(t *testing.T) {
	dao := &fakeModelConfigDao{row: &daosvc.ModelConfigRow{ID: "mc-1"}}
	bindDaoForTest(t, dao)
	ctx := services.OfConfig(t.TempDir(), ocrConfigOf(t, "off", "mc-1", "要带 rect"))

	e := resolveOcr(ctx)
	if _, ok := e.(engine.StubOcr); !ok {
		t.Fatalf("off 档应是桩，实际 %T", e)
	}
	if dao.hitCount() != 0 {
		t.Fatalf("off 档不该查模型配置表，实际查了 %d 次", dao.hitCount())
	}
}

// TestResolveOcrModelReportsWhyMissing 钉「选了远程却拿不到那一行」的四种原因，
// 每种都必须如实报错而不是静默换引擎。
//
// 静默回落本地是这个功能最坏的失败形状：用户以为在跑 oMLX，实际在跑一只没装好的本地引擎，
// 三处 OCR 出口一路空结果且无人报错。
func TestResolveOcrModelReportsWhyMissing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dao     daosvc.IModelConfigDao
		id      string
		wantSub string
	}{
		{"未选定 id", &fakeModelConfigDao{row: &daosvc.ModelConfigRow{ID: "mc-1"}}, "", "未选定远程 OCR 用的模型配置"},
		{"DAO 未绑定", nil, "mc-1", "模型配置表不可用"},
		{"那一行已删除", &fakeModelConfigDao{}, "mc-1", "已不存在"},
		{"读取报错", &fakeModelConfigDao{err: errors.New("db busy")}, "mc-1", "读取模型配置 id=mc-1 失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bindDaoForTest(t, tc.dao)
			ctx := services.OfConfig(t.TempDir(), ocrConfigOf(t, "model", tc.id, "识别并返回 JSON 数组"))

			e := resolveOcr(ctx)
			if e.Available() {
				t.Fatalf("配置拿不到时不该报可用，引擎=%s", e.Name())
			}
			_, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 2, 2)))
			if err == nil {
				t.Fatal("必须返回错误，不能回空结果")
			}
			if !strings.Contains(err.Error(), "OCR 引擎未正确配置") {
				t.Fatalf("报错应点名『未正确配置』，实际 %q", err.Error())
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("报错应点名原因（%s），实际 %q", tc.wantSub, err.Error())
			}
		})
	}
}

// TestResolveOcrModelUsesBoundRow 钉「id → 那一行 → 远程引擎」这条链真的接上：
// 引擎名点名 provider/model、提示词来自配置、图片以 data URL 出站。
func TestResolveOcrModelUsesBoundRow(t *testing.T) {
	const prompt = "按全局配置里那句：返回带 rect 的 JSON 数组"
	srv, gotBody := ocrStubServer(t, `[{"id":0,"kind":"text","text":"提交","rect":{"x":3,"y":4,"w":5,"h":6},"confidence":0.8}]`)
	bindDaoForTest(t, &fakeModelConfigDao{row: &daosvc.ModelConfigRow{
		ID: "mc-ovis", Name: "本机 oMLX", Provider: "omlx", Model: "OvisOCR2-8bit", BaseURL: srv.URL,
	}})
	ctx := services.OfConfig(t.TempDir(), ocrConfigOf(t, "model", "mc-ovis", prompt))

	e := resolveOcr(ctx)
	if got, want := e.Name(), "model:omlx/OvisOCR2-8bit"; got != want {
		t.Fatalf("引擎名应点名配置行里的 provider/model，got %q want %q", got, want)
	}
	if !e.Available() {
		t.Fatal("配置行齐时该报可用")
	}
	blocks, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 2, 2)))
	if err != nil {
		t.Fatalf("Recognize 出错: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Text != "提交" || blocks[0].X != 3 || blocks[0].W != 5 {
		t.Fatalf("远程结果要变成带坐标的文本块（desktop_perceive 靠它点击）: %+v", blocks)
	}
	if !strings.Contains(*gotBody, prompt) {
		t.Fatalf("发给模型的应是配置里那句提示词: %s", *gotBody)
	}
	if !strings.Contains(*gotBody, "data:image/png;base64,") {
		t.Fatalf("图片必须以 PNG data URL 出站: %s", *gotBody)
	}
}

// ocrTierWords 从全局配置的 schema 里现读 OCR 档位清单。
//
// 说明书那三格为什么读它而不抄一份：清单的出处是 config 的 ai.ocr.engine，说明书的出处是
// 本包的 defs 表——两处各抄一遍时，加一档只改一处不会有任何编译错，只会让模型按旧菜单行事
// （它唯一的说明书上压根没有那一档）。现读那一处，缺哪一档就点名哪一档。
func ocrTierWords(t *testing.T) []string {
	t.Helper()
	for _, it := range config.NewAiManagementConfig(t.TempDir()).AllConfig().Arr("schema").Objects() {
		if it.Str("name") == "ocrEngine" {
			return it.StrList("options")
		}
	}
	t.Fatal("schema 里没有 ocrEngine 那一格 —— 这把尺没了抓手")
	return nil
}

// TestOcrToolDescsDiscloseEngineSelection 三处 OCR 出口的说明文字必须交代「引擎由全局配置选」这件事。
//
// 工具描述是模型唯一的说明书：它要是还写着「本地 PP-OCRv4」，用户切了远程档位后
// 模型仍会按本地那套预期行事（例如以为结果里一定没有置信度、以为不调外部服务可以不传 path），
// 而画布上每一步看起来都正常。这里比的是**必须同时出现的那几个词**，不是整句抄写。
func TestOcrToolDescsDiscloseEngineSelection(t *testing.T) {
	byName := map[string]string{}
	for _, tl := range Tools() {
		byName[tl.Name()] = tl.Description()
	}
	for _, name := range []string{"image_ocr", "desktop_ocr", "desktop_perceive"} {
		desc := byName[name]
		if desc == "" {
			t.Fatalf("%s 不在工具表里（本围栏的抓手没了）", name)
		}
		for _, want := range append([]string{"全局配置"}, ocrTierWords(t)...) {
			if !strings.Contains(desc, want) {
				t.Fatalf("%s 的描述没提到 %q：三档选型对用户与模型都不可见，切档后它只会以为还在跑本地引擎", name, want)
			}
		}
	}
	// 远程档那两枚报 engine 字段（「实际用了哪一只」），desktop_perceive 也一样——engine 是这条链唯一的可见出口。
	for _, name := range []string{"image_ocr", "desktop_ocr"} {
		if !strings.Contains(byName[name], "engine 字段") {
			t.Fatalf("%s 的描述不再交代 engine 字段：用户无法确认这一趟真的走了所选引擎", name)
		}
	}
	// 远程档「提不出 JSON 数组就报错并回带原文」这条承诺必须写在说明书里。
	// 少了这句，模型会把一次解析失败读成「图上没有字」，然后照旧按空画面往下决策。
	for _, name := range []string{"image_ocr", "desktop_ocr", "desktop_perceive"} {
		if !strings.Contains(byName[name], "模型原文") {
			t.Fatalf("%s 的描述没交代远程档解析失败会报错带回模型原文：静默空结果与真的没文字会被读成同一件事", name)
		}
	}
	// windows 档那一条「本机没有识别器时如实报错，不改用本地」也必须三处同文。
	// 这一句是这条档位的核心裁定（选了系统自带就绝不偷跑本地）：说明书没交代，
	// 模型在报错那一趟只会以为「这台机器 OCR 坏了」，不会知道该回退到哪一档、更不知道该修配置。
	for _, name := range []string{"image_ocr", "desktop_ocr", "desktop_perceive"} {
		if !strings.Contains(byName[name], "不改用本地") {
			t.Fatalf("%s 的描述没交代 windows 档「报错不改用本地」：这条裁定只活在代码里，说明书上看不见", name)
		}
	}
}

// TestThreeOcrConsumersSwitchTogether 钉住「全切」这条裁定：
// image_ocr / desktop_ocr / desktop_perceive 三处出口在同一份配置下报出同一只引擎。
//
// 三处共用 resolveOcr 是本功能唯一的接线方式；这里各跑一遍真工具，
// 是为了让「有人把某一路改回 engine.NewOcrEngine()」立刻红——那会是半截状态：
// 同一个画布里读图走远程、桌面感知走本地，两种货币（有无 rect）混在一起。
func TestThreeOcrConsumersSwitchTogether(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.png")
	if err := writeTestPNG(p, 4, 4); err != nil {
		t.Fatalf("造测试图失败: %v", err)
	}

	want := "model:omlx/OvisOCR2-8bit"

	cases := []struct {
		name string
		run  func(jsonx.Object, *services.ToolContext) (string, error)
	}{
		{"image_ocr", imageOcr},
		{"desktop_ocr", desktopOcr},
		{"desktop_perceive", desktopPerceive},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := ocrStubServer(t, `[{"id":0,"kind":"text","text":"提交","rect":{"x":3,"y":4,"w":5,"h":6},"confidence":0.8}]`)
			bindDaoForTest(t, &fakeModelConfigDao{row: &daosvc.ModelConfigRow{
				ID: "mc-ovis", Provider: "omlx", Model: "OvisOCR2-8bit", BaseURL: srv.URL,
			}})
			ctx := services.OfConfig(dir, ocrConfigOf(t, "model", "mc-ovis", "识别并返回带 rect 的 JSON 数组"))

			out, err := c.run(jsonx.NewObject().Put("path", p), ctx)
			if err != nil {
				t.Fatalf("%s 执行出错: %v", c.name, err)
			}
			obj := jsonx.ParseObject(out)
			if obj == nil {
				t.Fatalf("%s 返回非 JSON: %q", c.name, out)
			}
			// 三处出口都用 engine 字段报出「这一趟真的用了谁」。
			if got := obj.Str("engine"); got != want {
				t.Fatalf("%s 的 engine 字段应是 %q，实际 %q（这一路没跟着配置切引擎）", c.name, want, got)
			}
			// 远程档也必须把坐标带出来：desktop_perceive 的点击与 image_ocr 的 blocks 都靠它。
			list := obj.Arr("blocks")
			if list == nil {
				list = obj.Arr("elements")
			}
			if list == nil || list.Size() != 1 {
				t.Fatalf("%s 应有 1 条识别结果: %s", c.name, out)
			}
			if r := list.Obj(0).Obj("rect"); r.Int("x") != 3 || r.Int("w") != 5 {
				t.Fatalf("%s 的 rect 未透出（远程档掉坐标 ⇒ 感知点击落空）: %v", c.name, r.JSON())
			}
		})
	}
}
