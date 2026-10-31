package handler

// loop_handler_resume_upload_tools_test.go：上传整理那一趟的工具集适配器（2026-10-27 用户裁定
// 「可以设置需要调用哪些工具」「有相应的临时工作目录」）。
//
// 这一族钉的是**收窄**那三件事，不重复 tplimport 那一族已经钉过的分派形状（名单外照样应答、
// 预算挡掉额外调用都在 toolloop_test.go）：
//  1. 那一维没开时交出的是 **nil 接口**（不是包着 nil 的接口），否则 withTools 会平白多并出一段空清单；
//  2. 勾选只在**只读那一档内**做减法：勾中 write_file 也开不出写文件的口子；
//  3. 工具看到的沙箱第一圈＝会话目录，第二圈＝<数据根>/work（那一条只有把 ctx 交进假工具里回看才量得到）。

import (
	"mime/multipart"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// fakeTool 一枚最小可执行工具：只读性由构造给定，Execute 记下拿到的 ctx 并回一句固定文本。
type fakeTool struct {
	*tsvc.BaseTool
	// out 执行结果文本（真注册表的口径：失败也走文本，不走 error）。
	out string
	// err 非空＝演「工具自己抛异常」那一支（registry 会把它折成文本，这里跳过 registry 直接给适配器看）。
	err error
	// seen 最后一次 Execute 拿到的 ctx：沙箱那两条判据只能从这里回看。
	seen *tsvc.ToolContext
	// calls 被真执行了几次（适配器不该重复执行，只该照发一次）。
	calls int
}

func (f *fakeTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	f.seen = ctx
	f.calls++
	return f.out, f.err
}

// fakeReg 只装 fakeTool 的最小注册表：List / SpecsWithPolicy / Invoke 三件照真注册表的语义做，
// 其余留空（本族用不到 Register/ReplaceGroup）。
type fakeReg struct {
	tools   []tsvc.Tool
	invoked []string
}

func (r *fakeReg) Register(t tsvc.Tool) {}
func (r *fakeReg) Get(name string) tsvc.Tool {
	for _, t := range r.tools {
		if t.Name() == name {
			return t
		}
	}
	return nil
}
func (r *fakeReg) List() []tsvc.Tool { return r.tools }
func (r *fakeReg) ReplaceGroup(group string, tools []tsvc.Tool) int {
	return 0
}
func (r *fakeReg) Specs(readOnlyOnly bool) jsonx.Array { return r.SpecsWithPolicy(tsvc.PolicyFull) }

// SpecsWithPolicy 与真注册表同语义：策略不许的一律不进清单。
func (r *fakeReg) SpecsWithPolicy(policy tsvc.ToolPolicy) jsonx.Array {
	arr := jsonx.NewArray()
	for _, t := range r.tools {
		if !policy.Allow(t) {
			continue
		}
		arr.Add(t.Spec())
	}
	return arr
}

// Invoke 记账后照发一次（工具失败由 tsvc.ToolResult.Ok 表达，与真注册表一致）。
func (r *fakeReg) Invoke(name string, args jsonx.Object, ctx *tsvc.ToolContext) tsvc.ToolResult {
	r.invoked = append(r.invoked, name)
	t := r.Get(name)
	if t == nil {
		return tsvc.NewToolResult(name, false, "未知工具: "+name, 0)
	}
	out, err := t.Execute(args, ctx)
	if err != nil {
		return tsvc.NewToolResult(name, false, "工具执行失败: "+err.Error(), 0)
	}
	return tsvc.NewToolResult(name, true, out, 0)
}

// limitConfig 只改一件事：把工具输出上限从桩的 0 换成能量出来的那一个数。
// WorkDir / UploadsDir 沿用 stubConfig（它俩本来就是从 rootDir 现推的，与真配置服务同一形状），
// 所以内嵌的那一枚必须给**值**而不是指针：指针为 nil 时 tool.Create 在里面取 RootDir 会当场panic，
// 而那口 panic 会被读成「注册表造不出来」。
type limitConfig struct {
	stubConfig
	outLimit int
}

func (c *limitConfig) ToolOutputLimit() int { return c.outLimit }

// limitCfg 造一份「数据根＝root、输出上限＝outLimit」的生效配置。
func limitCfg(root string, outLimit int) *limitConfig {
	return &limitConfig{stubConfig: stubConfig{rootDir: root}, outLimit: outLimit}
}

// newFakeReg 造一枚「两枚只读 + 一枚可写」的注册表，返回它和那枚被选中的只读工具。
func newFakeReg() (*fakeReg, *fakeTool) {
	read := &fakeTool{BaseTool: tsvc.NewBaseTool("read_file", "读文件", true, "file", jsonx.NewObject()),
		out: "这是文件正文"}
	list := &fakeTool{BaseTool: tsvc.NewBaseTool("list_dir", "列目录", true, "file", jsonx.NewObject())}
	write := &fakeTool{BaseTool: tsvc.NewBaseTool("write_file", "写文件", false, "file", jsonx.NewObject())}
	return &fakeReg{tools: []tsvc.Tool{read, list, write}}, read
}

// TestNewResumeTplToolsNilWhenDimensionOff 那一维没开时交出的是 nil **接口**。
//
// 四种「没开」都要落到 nil：注册表缺席（装配没给 Ext.Tools）、那一格压根没发、发的是空白、
// 勾中的名字注册表里一个都没有。返回包着空内容的非 nil 接口会让 tplimport 那边
// `tools == nil` 整片判空失效，于是下发清单多出空并一段、工具预算从 0 变成 8。
func TestNewResumeTplToolsNilWhenDimensionOff(t *testing.T) {
	reg, _ := newFakeReg()
	cases := []struct {
		what string
		reg  tsvc.ToolRegistry
		sel  []string
	}{
		{"注册表缺席", nil, []string{"read_file"}},
		{"那一格没发", reg, nil},
		{"发的是空白", reg, []string{"", "  "}},
		{"勾中的名字注册表里没有", reg, []string{"no_such_tool"}},
	}
	for _, c := range cases {
		if got := newResumeTplTools(c.reg, limitCfg("x", 0), "D:/somewhere", c.sel); got != nil {
			t.Errorf("%s：应当交出 nil 接口，实际 %T", c.what, got)
		}
	}
}

// TestNewResumeTplToolsFailClosedOnEmptySessionDir 会话目录是空串时一律不开那一维。
//
// 这条不是装饰性的判空，是沙箱承重墙：档案建不起来时 handler 只 WARN 而继续跑，那时 `sess.Dir()`
// 回空串，而空串一路走到 services.resolveWorkingDir 的 `filepath.Abs("")` —— 那回的是**跑着服务的
// 那个进程当前目录**（本机就是 exe 旁边那一圈＝数据根）。于是沙箱第一圈从「这一趟自己的会话目录」
// 胖成整个数据根，勾中的 read_file 直接读得到 worker.db 与 config.properties，而那句
// 「密钥与业务库在圈外」（common/rootlayout.go）当场失效。
//
// 判据只能这样量：拿真 cwd 去比会跟着跑测试的目录走，所以这里钉的是**空串这一支必须开不出工具集**。
// 后半条正向对照（非空目录照样开得出）不许删：少了它，「永远返回 nil」这种改法也过得去。
func TestNewResumeTplToolsFailClosedOnEmptySessionDir(t *testing.T) {
	reg, _ := newFakeReg()
	for _, dir := range []string{"", "   "} {
		if got := newResumeTplTools(reg, limitCfg("x", 0), dir, []string{"read_file"}); got != nil {
			t.Errorf("会话目录=%q 仍开出了工具集（%T）：第一圈会退化成服务进程的当前目录", dir, got)
		}
	}
	if set := newResumeTplTools(reg, limitCfg("x", 0), t.TempDir(), []string{"read_file"}); set == nil {
		t.Fatal("非空会话目录也开不出了：上面那条判据就成了恒真")
	}
}

// TestNewResumeTplToolsKeepsOnlySelectedReadOnly 勾选是减法，基座是只读：
// 名单外的只读工具与勾中的可写工具都开不出来。
func TestNewResumeTplToolsKeepsOnlySelectedReadOnly(t *testing.T) {
	reg, _ := newFakeReg()
	set := newResumeTplTools(reg, limitCfg("x", 0), t.TempDir(),
		[]string{"read_file", "write_file", "no_such_tool"})
	if set == nil {
		t.Fatal("勾中了 read_file 却交出了 nil：那一维等于没开")
	}
	if got := strings.Join(set.Names(), ","); got != "read_file" {
		t.Errorf("名单=%q，想要只留真存在且只读的那一枚", got)
	}
	if set.Allowed("write_file") {
		t.Error("write_file 被放行：勾一勾就能写文件，这一趟的裁定是「产出只从输出工具走」")
	}
	if set.Allowed("list_dir") {
		t.Error("没勾中的 list_dir 也被放行：勾选那一格就成了摆设")
	}
	if !set.Allowed("read_file") {
		t.Error("勾中的 read_file 反而不放行")
	}
	specs := set.Specs()
	if specs.Size() != 1 {
		t.Fatalf("下发清单有 %d 颗，想要 1：%s", specs.Size(), specs.JSON())
	}
	if !strings.Contains(specs.JSON(), "read_file") {
		t.Errorf("下发清单里那颗不是 read_file：%s", specs.JSON())
	}
}

// TestNewResumeTplToolsRealRegistryNeverExposesWriteTools 拿**真注册表**再钉一遍同一件事：
// 全仓那些可写工具（write_file / create_files / run_terminal_cmd…）无论怎么勾都进不来。
//
// 只拿假工具钉会漏判真那一张表里 ReadOnly 的取值：假夹具把 readOnly 写成 false 就永远绿。
func TestNewResumeTplToolsRealRegistryNeverExposesWriteTools(t *testing.T) {
	reg := tool.Create(limitCfg(t.TempDir(), 0), nil, nil, nil)
	var writable []string
	for _, tl := range reg.List() {
		if !tl.ReadOnly() {
			writable = append(writable, tl.Name())
		}
	}
	if len(writable) == 0 {
		t.Fatal("真注册表里竟然没有一枚可写工具：这条判据就退化了，先查 List()/ReadOnly()")
	}
	if set := newResumeTplTools(reg, limitCfg(t.TempDir(), 0), t.TempDir(), writable); set != nil {
		t.Errorf("把全部可写工具都勾上也开不出那一维，实际名单=%v", set.Names())
	}
	// 只读那一批单独勾中时要真开出来（否则上一条就成了「永远返回 nil」）。
	var readOnly []string
	for _, tl := range reg.List() {
		if tl.ReadOnly() {
			readOnly = append(readOnly, tl.Name())
		}
	}
	set := newResumeTplTools(reg, limitCfg(t.TempDir(), 0), t.TempDir(), readOnly[:1])
	if set == nil || set.Allowed(readOnly[0]) != true {
		t.Fatalf("勾中一枚真存在的只读工具却开不出来（名单=%v）", readOnly[0])
	}
}

// TestResumeTplToolsOfSplitsCommasAndDedupes multipart 那一格三种写法算出同一份名单。
func TestResumeTplToolsOfSplitsCommasAndDedupes(t *testing.T) {
	f := &multipart.Form{Value: map[string][]string{
		resumeTplToolsField: {"read_file,list_dir", "list_dir", "  ", "grep"},
	}}
	if got := strings.Join(resumeTplToolsOf(f), ","); got != "read_file,list_dir,grep" {
		t.Errorf("名单=%q，想要去重去空白后的 read_file,list_dir,grep", got)
	}
	if resumeTplToolsOf(nil) != nil {
		t.Error("没有表单时该交 nil（那一维没开），而不是空切片")
	}
}

// TestResumeTplToolsInvokeTruncatesAndNeverErrors 回灌给模型的那一段被截断，且工具失败也走文本。
//
// err 恒为 nil 是刻意的：真注册表把 panic 与异常都折成 Ok=false + 一句中文（registry.go:119），
// 适配器再包一层 error 只会让 tplimport 用「工具执行报错：」盖掉那句它本来能读懂的原因。
func TestResumeTplToolsInvokeTruncatesAndNeverErrors(t *testing.T) {
	reg, read := newFakeReg()
	read.out = strings.Repeat("正", 500)
	set := newResumeTplTools(reg, limitCfg(t.TempDir(), 40), t.TempDir(), []string{"read_file"})
	out, err := set.Invoke("read_file", jsonx.NewObject())
	if err != nil {
		t.Fatalf("适配器把工具失败包成了 error：%v", err)
	}
	if len([]rune(out)) > 120 {
		t.Errorf("回灌文本有 %d 个字，上限配的是 40：截断没生效（这一段会永久留在 messages 里）",
			len([]rune(out)))
	}
	if !strings.Contains(out, "正") {
		t.Errorf("截断截到的是别的东西：%q", out)
	}
	// 名单外那颗由 tplimport 挡（那里已钉过），这里钉的是「挡不住时也不会被执行」：
	// 适配器自己不执行任何一颗清单外的调用。
	reg2, _ := newFakeReg()
	off := newResumeTplTools(reg2, limitCfg(t.TempDir(), 40), t.TempDir(), []string{"read_file"})
	if off.Allowed("list_dir") {
		t.Error("Allowed 漏了清单外那颗")
	}
	if len(reg2.invoked) != 0 {
		t.Errorf("只是问了Allowed 就执行了工具：%v", reg2.invoked)
	}
}

// TestResumeTplToolsPinsSandboxToSessionDir 工具看到的两圈：第一圈是会话目录，第二圈是 <数据根>/work。
//
// 这条只能从工具那一侧回看（fakeTool.seen），因为 ctx 是适配器内部造的——而「模型读文件读得到
// 这一趟自己的现场」正是临时工作目录那一条裁定的全部含义。
func TestResumeTplToolsPinsSandboxToSessionDir(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(common.WorkDirOf(root), "tempagentloop", "一趟-als-x")
	reg, read := newFakeReg()
	set := newResumeTplTools(reg, limitCfg(root, 0), session, []string{"read_file"})
	if _, err := set.Invoke("read_file", jsonx.NewObject()); err != nil {
		t.Fatal(err)
	}
	if read.calls != 1 {
		t.Fatalf("工具被执行了 %d 次，想要 1", read.calls)
	}
	if read.seen == nil {
		t.Fatal("假工具没拿到 ctx：适配器根本没把沙箱递下去")
	}
	if got := read.seen.WorkingDir(); filepath.Clean(got) != filepath.Clean(session) {
		t.Errorf("工具的工作目录=%q，想要会话目录 %q", got, session)
	}
	if got := read.seen.WorkRoot(); filepath.Clean(got) != filepath.Clean(common.WorkDirOf(root)) {
		t.Errorf("沙箱第二圈=%q，想要 %q（少了它，模型读不到自己这一趟上传的文档正文之外的一切）",
			got, common.WorkDirOf(root))
	}
	if got := read.seen.UploadsDir(); filepath.Clean(got) != filepath.Clean(common.UploadsDirOf(root)) {
		t.Errorf("附件目录=%q，想要 %q（少了它 pdf_to_markdown 一律回「上传目录不可用」）",
			got, common.UploadsDirOf(root))
	}
}
