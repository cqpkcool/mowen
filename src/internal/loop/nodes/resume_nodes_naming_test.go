package nodes

// 本文件是「命名回落链」这一族在渲染节点侧的用例（2026-10-26 从 resume_nodes_test.go 剥出来：
// 那一份加完三条就顶到 1000 行那道体量围栏，而这几条与同文件其余用例读的是两套事）。
//
// 钉的都是同一件新事：**取不到名字不再报死**，改为沿五级回落链取名，且四种交付必须落在
// 与上游同一个目录里（同目录靠的是 .name.txt 边车，不是「再取一遍数据里那一栏」）。
// 夹具共用同包那份 newResumeCtx / resumeSampleJSON。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// TestTemplateRenderRetiredNameAliasFallsBack 存量画布上那句 `{name}`：单段别名 2026-10-25 整枚摘掉后
// 按字面读作「顶层有个键 name」，简历形状的数据里取不到。2026-10-26 裁定这一件事**不再判死**，
// 而是走命名回落链——这一条钉链上的取捨：数据里明明有 basic.name=张三，也不许回头去按姓名落盘。
//
// 三条退路都不许走：报死（旧口径）、静默按姓名落盘（＝别名其实还活着）、
// 把 `{name}` 原样落成字面带花括号的文件（＝「配置填了、没人读」的静默）。
// 夹具把任务原文写成带一份上传文档，让这一轮**确定地**停在「上传文档名」那一级
// （不留原料就会掉进时间戳兜底，账面里那一格就成了每轮不同的值，测不了）。
func TestTemplateRenderRetiredNameAliasFallsBack(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"htmlName":"{name}/{name}.html","formats":"docx,pptx"}`)
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	*ctx.LastOutput = resumeSampleJSON
	ctx.Task = "请按 内部系统-项目说明.docx 整理"
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("取不到名字该回落而不是报死：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	// 回落用的是任务原文里那份文档名（去扩展名），不是数据里的姓名。
	stem := "内部系统-项目说明"
	if _, e := os.Stat(filepath.Join(dir, stem, stem+".html")); e != nil {
		t.Errorf("没落到上传文档名那一份目录下：%v", e)
	}
	if _, e := os.Stat(filepath.Join(dir, "张三")); e == nil {
		t.Error("姓名目录被建出来了：单段别名没真摘掉（还在偷偷按 basic.name 落盘）")
	}
	if _, e := os.Stat(filepath.Join(dir, "{name}")); e == nil {
		t.Error("盘上躺着字面带花括号的目录名：回落链没接上这枚占位符")
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, `"namingLevel":"上传文档名"`) {
		t.Errorf("账面没记下这一轮命名回落到哪一级：%s", ctx.NodeRun.ResponseJSON)
	}
	// 「取不到」这件事必须出声（进判定 issues，不是进 fatals）：静默换名字正是泛化要消灭的那类错。
	if !strings.Contains(ctx.NodeRun.ResponseJSON, "name 在这份数据里取不到") {
		t.Errorf("判定明细里没点名 {name} 取不到：%s", ctx.NodeRun.ResponseJSON)
	}
}

// TestTemplateRenderNamelessDataFallsBackToFirstLeaf 数据里那一栏姓名是空白时不判死（2026-10-26 裁定：
// 「不是必填的都让它过」，命名这条也不再是内容闸门）⇒ 回落到数据里第一个非空文本。
func TestTemplateRenderFallsBackOnNamelessData(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"htmlName":"{basic.name}/{basic.name}.html"}`)
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "resume-template.html")
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath)
	// basic.name 是空白串：这一栏空的人不计其数（批量投递、匿名样本），旧口径在这里整节点判死。
	*ctx.LastOutput = `{"basic":{"name":"  ","title":"后端工程师"},"experience":[{"company":"某公司","position":"后端","date":"2020/01-2023/06","details":"做过导入导出"}],"skillContent":"Go"}`
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("姓名空白该回落不该报死：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	// 链上第四级＝数据里第一个非空文本叶子（这里按字典序落到 basic.title）。
	if _, e := os.Stat(filepath.Join(dir, "后端工程师", "后端工程师.html")); e != nil {
		t.Errorf("没回落到第一个非空文本那份：%v", e)
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, `"namingLevel":"数据第一个文本"`) {
		t.Errorf("账面没记下回落到了哪一级：%s", ctx.NodeRun.ResponseJSON)
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, "basic.name 在这份数据里取不到") {
		t.Errorf("判定明细里没点名缺的是姓名那一栏：%s", ctx.NodeRun.ResponseJSON)
	}
}

// TestTemplateRenderUsesUpstreamSidecarStem 下游这一格的名字来自上游那枚 `.name.txt` 边车，不是自己再取一遍。
//
// 2026-10-26 裁定的落盘形状：数据里那枚保留键在约束格落盘前已被整键摘掉，所以渲染节点在数据里
// 永远取不到 `{__fileStem__}` ——它必须读边车。把这一手写歪（比如去掉边车读取）不会报错，
// 只会让四种交付落在与数据/**模板不同名的另一层目录里**，模板那一份留在原地没人认领，
// 而每一步回执都是绿的：所以判据要钉「落在边车那一枚主干的目录下」，而不是「落在某个子目录下」。
// 夹具里数据本身有一个能取到的文本叶子（basic.title），故意让它与边车不同名——两边都成立时才算证明了读的是边车。
func TestTemplateRenderUsesUpstreamSidecarStem(t *testing.T) {
	ctx, dir := newResumeCtx(t, loopdao.LoopNodeTemplateRender,
		`{"htmlName":"{__fileStem__}/{__fileStem__}.html","formats":"docx,pptx"}`)
	tplBytes, err := render.BuiltinBytes(dir, "classic")
	if err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(dir, "宋哈娜", "宋哈娜-template.html")
	if err := os.MkdirAll(filepath.Dir(tplPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tplPath, tplBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// 上游同批落下的两份：模板 + 命名边车（边车的形状与 writeNameSidecar 逐字一致）。
	sidecar := filepath.Join(dir, "宋哈娜", "宋哈娜"+nameSidecarSuffix)
	if err := os.WriteFile(sidecar, []byte("宋哈娜"), 0o644); err != nil {
		t.Fatal(err)
	}
	*ctx.Artifacts = append(*ctx.Artifacts, tplPath, sidecar)
	*ctx.LastOutput = `{"basic":{"name":"张三","title":"后端工程师"},"experience":[{"company":"某公司","position":"后端","date":"2020/01-2023/06","details":"做过导入导出"}],"skillContent":"Go"}`
	if _, finish, err := (&TemplateRenderExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("沿用上游主干这一轮本该通过：finish=%q err=%v msg=%q", finish, err, ctx.NodeRun.ErrorMsg)
	}
	for _, n := range []string{"宋哈娜.html", "宋哈娜.docx", "宋哈娜.pptx"} {
		if _, e := os.Stat(filepath.Join(dir, "宋哈娜", n)); e != nil {
			t.Errorf("%s 没落在边车那一枚主干的目录里：%v", n, e)
		}
	}
	// 数据里那条路径取不到的事要出声（回落发生在哪一级，账面必须写）。
	if !strings.Contains(ctx.NodeRun.ResponseJSON, `"namingLevel":"模型取名"`) {
		t.Errorf("账面没记下这一轮的名字来自边车（模型取名那一级）：%s", ctx.NodeRun.ResponseJSON)
	}
	if !strings.Contains(ctx.NodeRun.ResponseJSON, "保留键 __fileStem__ 只用于命名") {
		t.Errorf("判定明细里没点名保留键已在落盘前摘掉：%s", ctx.NodeRun.ResponseJSON)
	}
}
