package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestArchiveCapFieldsWired 副仓配额两键的接线护栏（默认值/schema/values/回环落盘四段都要过）。
//
// 这一族最坏的失效形状是**静默不生效**：getter 加了、fields 表漏登记 ⇒ 面板看不见；
// 键名拼错 ⇒ 读出来永远是默认值；漏进 renderUserFile 的 keys ⇒ 改了不落盘。
// 三种都编译得过、跑得起来、副仓照涨，只有按「面板字段名 → properties 键名 → 磁盘」这条链
// 逐段量才抓得住。
func TestArchiveCapFieldsWired(t *testing.T) {
	dir := t.TempDir()
	c := NewAiManagementConfig(dir)

	// ① 默认值必须**按默认值量**：这两个键读到 0 的语义是「没有上限」，而「没有上限」正是本族要修的缺陷。
	//    所以默认值不是「大概两千」这种量级问题，是有一条恒真判据守着的缺省分支。
	if got := c.ContextArchiveMaxRows(); got != 2000 {
		t.Fatalf("副仓条数默认上限应为 2000，实际 %d", got)
	}
	if got := c.ContextArchiveMaxBytes(); got != 2000000 {
		t.Fatalf("副仓字符默认上限应为 2000000，实际 %d", got)
	}
	// ② 访问器刻意用字面量而不用 defaultOf（见 aimgmt.go 上的说明），于是「字面量」与
	//    「出厂 properties」两处出处必须对齐，否则用户文件缺失/损坏时会与出厂值分叉。
	if d := defaultOf("ai.context.archiveMaxRows"); d != "2000" {
		t.Fatalf("ai.context.archiveMaxRows 出厂默认值 %q 与访问器字面量 2000 不一致", d)
	}
	if d := defaultOf("ai.context.archiveMaxBytes"); d != "2000000" {
		t.Fatalf("ai.context.archiveMaxBytes 出厂默认值 %q 与访问器字面量 2000000 不一致", d)
	}

	// ③ 面板可见：两键都要出现在 schema 与 values 里。
	all := c.AllConfig()
	have := map[string]bool{}
	for _, it := range all.Arr("schema").Objects() {
		have[it.Str("name")] = true
	}
	vals := all.Obj("values")
	for _, name := range []string{"contextArchiveMaxRows", "contextArchiveMaxBytes"} {
		if !have[name] {
			t.Fatalf("前端 schema 缺 %s（fields 表漏登记）", name)
		}
		if !vals.Has(name) {
			t.Fatalf("前端 values 缺 %s", name)
		}
	}

	// ④ 回环 + 落盘：改完既要在内存里生效，也要出现在用户文件里（漏进 keys 就只活在内存，重启即失）。
	patch := jsonx.NewObject()
	patch.Put("contextArchiveMaxRows", 800)
	patch.Put("contextArchiveMaxBytes", 90000)
	c.UpdateConfig(patch)
	if got := c.ContextArchiveMaxRows(); got != 800 {
		t.Fatalf("contextArchiveMaxRows 回环失败，got %d", got)
	}
	if got := c.ContextArchiveMaxBytes(); got != 90000 {
		t.Fatalf("contextArchiveMaxBytes 回环失败，got %d", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, userFileName))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, k := range []string{"ai.context.archiveMaxRows=800", "ai.context.archiveMaxBytes=90000"} {
		if !strings.Contains(body, k) {
			t.Fatalf("用户配置里没有 %s（renderUserFile 的 keys 漏登记，改了不落盘）", k)
		}
	}
}

// TestArchiveCapLowerBoundsAreNotZero 面板下界必须 >0。
//
// 下界一旦允许 0，「在面板上把这一栏填成 0」就等于关掉治理，而消费侧对 0 的裁定是**不执法**
// （见 archive_caps_test.go 判据④）。夹取边界是这两条判据唯一的交点，所以在这里钉住。
func TestArchiveCapLowerBoundsAreNotZero(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	cases := []struct {
		name string
		min  int
		read func() int
	}{
		{"contextArchiveMaxRows", 50, c.ContextArchiveMaxRows},
		{"contextArchiveMaxBytes", 50000, c.ContextArchiveMaxBytes},
	}
	for _, tc := range cases {
		patch := jsonx.NewObject()
		patch.Put(tc.name, 0)
		c.UpdateConfig(patch)
		if got := tc.read(); got != tc.min {
			t.Fatalf("%s 填 0 应被夹到下界 %d（下界为 0 等于给面板开了一个「关掉治理」的口子），实际 %d",
				tc.name, tc.min, got)
		}
		up := jsonx.NewObject()
		up.Put(tc.name, 1<<30)
		c.UpdateConfig(up)
		if got := tc.read(); got >= 1<<30 {
			t.Fatalf("%s 没被夹住：一个越界坏值直接就是配额（面板区间应封顶）", tc.name)
		}
	}
}

// TestArchiveCapPerWorkerOverride 第三个接线点：merged 覆盖层。
//
// 全局键接好了、worker 那一层漏写 m.oi(...)，症状是「长会话的员工配了大窗口却仍然按全局砍」——
// 同样静默、同样编译得过。覆盖与回落两个方向都要量，只量一边会让「永远取全局」的实现照过。
func TestArchiveCapPerWorkerOverride(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextArchiveMaxRows", 9000)
	ov.Put("contextArchiveMaxBytes", 300000)
	w := NewMergedConfig(base, ov)
	if got := w.ContextArchiveMaxRows(); got != 9000 {
		t.Fatalf("worker 覆盖没生效：contextArchiveMaxRows=%d，期望 9000", got)
	}
	if got := w.ContextArchiveMaxBytes(); got != 300000 {
		t.Fatalf("worker 覆盖没生效：contextArchiveMaxBytes=%d，期望 300000", got)
	}
	if base.ContextArchiveMaxRows() != 2000 || base.ContextArchiveMaxBytes() != 2000000 {
		t.Fatalf("worker 覆盖泄漏进全局了：(%d,%d)", base.ContextArchiveMaxRows(), base.ContextArchiveMaxBytes())
	}
	inherit := NewMergedConfig(base, jsonx.NewObject())
	if mn, mx := inherit.ContextArchiveMaxRows(), inherit.ContextArchiveMaxBytes(); mn != 2000 || mx != 2000000 {
		t.Fatalf("无覆盖时应回落全局默认，实际 (%d,%d)", mn, mx)
	}
}

// TestArchiveCapDefaultsAreLiteralsNotDefaultOf 两个访问器的缺省分支必须是**字面量**，且与出厂值同数。
//
// 这一族大多数 getter 都写 `c.num(prop, parseInt(defaultOf(prop)))`；这两个刻意不这么写，理由是
// 「读到 0」在消费侧的裁定是**不执法**（见 archive_caps_test.go 判据④）。让 defaultOf 成为缺省出处，
// 一旦出厂文件漏了那一行，语义就静默变成「副仓没有上限」——那正是本族要修的缺陷本身。
//
// 但字面量带来第二处出处，必须与出厂文件对齐，否则两处会分叉；而「用的是字面量」这件事在盘上
// 无从观测（读一个空目录也能拿到 2000，因为出厂文件就带着它），运行期测不到，只能静态钉：
// 逐个函数体量「形状是 c.num(prop, <整数字面量>)」+「那个字面量 == 出厂值」两件事，缺一不可。
func TestArchiveCapDefaultsAreLiteralsNotDefaultOf(t *testing.T) {
	src := strings.Join(strings.Fields(codeOfNoComments(t, "aimgmt.go")), " ")
	shape := regexp.MustCompile(`func \(c \*aiManagementConfig\) (\w+)\(\) int \{ return c\.num\("([^"]+)", (\d+)\) \}`)
	literal := map[string][3]string{}
	for _, m := range shape.FindAllStringSubmatch(src, -1) {
		literal[m[1]] = [3]string{m[1], m[2], m[3]}
	}
	cases := []struct{ fn, prop string }{
		{"ContextArchiveMaxRows", "ai.context.archiveMaxRows"},
		{"ContextArchiveMaxBytes", "ai.context.archiveMaxBytes"},
	}
	for _, tc := range cases {
		got, ok := literal[tc.fn]
		if !ok {
			t.Fatalf("%s 的缺省出处不是「c.num(键, 整数字面量)」这一形状（换成 defaultOf 就等于把「没有上限」设成缺省分支——本族修的正是它）。\n定位串：%s",
				tc.fn, "func (c *aiManagementConfig) "+tc.fn+"() int {")
		}
		if got[1] != tc.prop {
			t.Fatalf("%s 读错了键名：源码里是 %q，期望 %q（键名错了就永远是缺省值，面板改了也不生效）",
				tc.fn, got[1], tc.prop)
		}
		def := strings.TrimSpace(defaultOf(tc.prop))
		if def == "" {
			t.Fatalf("%s 没写进出厂 ai-default-specs.properties：%s 只靠代码字面量活着", tc.prop, tc.fn)
		}
		if got[2] != def {
			t.Fatalf("%s 的字面量缺省 %s 与出厂值 %s 分叉：两处出处必须同数", tc.fn, got[2], def)
		}
	}
}
