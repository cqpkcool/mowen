package web

// 角色预设的前后端同源契约：界面上的例子必须指向真实存在的人设。
//
// 内置预设的三个字段（名称/角色/默认模式）由 Go 侧种子声明，前端只在两处碰到它们：
// 弹窗里「例如：xxx」的占位例子、以及「工作模式」那颗三选一按钮组的 data-mode 词表。
// 两侧都没有编译期信号 —— 种子换了一批人设之后，占位例子会举一个界面上再也选不到的角色，
// 用户照着填就得到一个和任何预设都不沾边的员工；mode 一旦落在词表外，那条预设的
// 模式按钮组一个都不高亮，看起来像「没选」，实际是选了个前端不认识的枚举。

import (
	"regexp"
	"strings"
	"testing"
)

// retiredRolePresetNames 已被撤回的旧内置预设名。
// 它们是历史数据，只该出现在这里（当作「不许复活」的黑名单），不该再出现在任何用户看得见的文案里。
var retiredRolePresetNames = []string{"数据分析助手", "文案创作专家", "代码审查员", "SQL 专家", "会议纪要助手"}

func presetSeedSrc(t *testing.T) string {
	t.Helper()
	// dao/impl 这批文件是 CRLF，不先归一化就按 `\n}` 收口的正则会稳定匹配不上（读到文件却抽不到函数）。
	src := strings.ReplaceAll(readGo(t, "../dao/impl/role_preset_dao.go"), "\r\n", "\n")
	body := regexp.MustCompile(`(?s)func BuiltInRolePresets\(.*?\n\}\n`).FindString(src)
	if body == "" {
		t.Fatal("未定位到 dao/impl 的 BuiltInRolePresets（内置预设声明被改名或拆分？需同步本测试）")
	}
	return body
}

func literalsWithKey(t *testing.T, body, key string) []string {
	t.Helper()
	ms := regexp.MustCompile(`\b`+key+`:\s*"([^"]*)"`).FindAllStringSubmatch(body, -1)
	if ms == nil {
		t.Fatalf("种子声明里抽不到 %s 字段（写法变更需同步本测试）", key)
	}
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m[1])
	}
	return out
}

// TestStaticPresetPlaceholdersMatchSeed 弹窗里举的例子必须是种子真有的值。
func TestStaticPresetPlaceholdersMatchSeed(t *testing.T) {
	html := readStatic(t, "index.html")
	body := presetSeedSrc(t)
	names := literalsWithKey(t, body, "Name")
	roles := literalsWithKey(t, body, "Role")

	// 名称类例子（预设名输入框 + 员工名输入框）与角色类例子分别比对：
	// 员工名的 placeholder 也算，因为那颗 + 按钮就是预设选择器。
	for _, tc := range []struct{ id, want string }{
		{"rpFName", "Name"}, {"fName", "Name"}, {"rpFRole", "Role"},
	} {
		m := regexp.MustCompile(`<input id="` + tc.id + `"[^>]*placeholder="例如：([^"]+)"`).FindStringSubmatch(html)
		if m == nil {
			t.Fatalf("未定位到 #%s 的「例如：」占位例子（表单改版需同步本测试）", tc.id)
		}
		var pool []string
		switch tc.want {
		case "Name":
			pool = names
		case "Role":
			pool = roles
		}
		found := false
		for _, v := range pool {
			if v == m[1] {
				found = true
			}
		}
		if !found {
			t.Fatalf("#%s 举的例子 %q 不在内置预设声明里（现有=%v）", tc.id, m[1], pool)
		}
	}
}

// TestStaticPresetModesCoverSeedModes 种子的默认模式必须都在弹窗的模式词表内。
//
// 这条刻意反向于常见的「前端读的都在后端有」：这里比的是后端写出的取值前端认不认得。
// 不认得的后果不是报错，是那三条模式按钮全不高亮 —— 用户以为预设没设模式。
func TestStaticPresetModesCoverSeedModes(t *testing.T) {
	html := readStatic(t, "index.html")
	picked := map[string]bool{}
	for _, m := range regexp.MustCompile(`data-mode="([a-z_]+)"`).FindAllStringSubmatch(html, -1) {
		picked[m[1]] = true
	}
	if len(picked) == 0 {
		t.Fatal("弹窗里已找不到 data-mode 模式词表（改成别的写法需同步本测试）")
	}
	for _, mode := range literalsWithKey(t, presetSeedSrc(t), "Mode") {
		if !picked[mode] {
			t.Fatalf("内置预设的默认模式 %q 不在弹窗词表 %v 内：那条预设的模式按钮组一个都不会高亮", mode, keysOf(picked))
		}
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestStaticNoRetiredPresetNames 已撤回的旧内置名不得出现在任何前端资源里。
//
// 后端会把这些行从存量库中下掉，所以前端文案再举它们就是纯粹的谎言：
// 用户照着例子填一个名字，那个预设既不在列表里、也选不出来。
func TestStaticNoRetiredPresetNames(t *testing.T) {
	for _, asset := range []string{"index.html", "app.js", "style.css"} {
		src := readStatic(t, asset)
		for _, gone := range retiredRolePresetNames {
			if strings.Contains(src, gone) {
				t.Fatalf("%s 里又出现了已撤回的内置预设 %q（该人设已从种子里下掉，界面上选不到）", asset, gone)
			}
		}
	}
}
