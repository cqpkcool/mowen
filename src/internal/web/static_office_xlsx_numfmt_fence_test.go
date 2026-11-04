// 围栏 ㉒：xlsx「增减小数位」那两枚钮的**只有一条尺**这件事。
//
// 这一族住在独立的一份文件里而不是塞进 ⑱ 的第⑤腿：⑱ 那份（static_office_view_tab_fence_test.go）
// 已经 956 行，再加一条腿就顶到全仓「单文件 ≤1000 行」那道闸（TestNoOversizedSourceFiles 把测试
// 文件一并计入）。切法的界线与 ⑲⑳㉑ 住在 deck 那一份同一个理由——问的是另一句话。
//
// 被钉的那句话：**格式码怎么变一位，只有一个地方知道。**
// sheetproc 的 numfmtstep.go 把每一格的成品码算好、当成 attribute 挂在 <td> 上；15h 只把那一串
// 原样发回 num_fmt。两边各写一遍算术时，分叉只在落盘之后才显形（页面上多一位、重读回来是另一串），
// 而那一类错在这一窗里从来量不到——所以这里比的两侧的名字与形状，不是抄一份期望值。
//
//	① 名字集合逐字相等：Go 侧在 fmt.Fprintf 里发射的那几个 `data-nf-*` ↔ 15h 在 getAttribute 里读的那几个。
//	   任一侧改名而另一侧不动，钮就永远不出现（读不到 attribute）或挂了没人读的死 attribute——两种都无声。
//	② 发出去的那一串必须**就是读进来的那一串**：num_fmt 的实参只认「由 getAttribute 赋过值的裸变量」，
//	   读了不发（哑 attribute）与不发读到的（现拼一个码）都红。四枚绝对钮走 `f.code` 那条字面量表，
//	   那是另一族（点下去无条件设某一档），带点的成员表达式被这条正则挡在外面，是刻意的。
//	③ 15h 的那一组里不许出现格式码算术（拼小数点、数 0 的个数那一族 API）。正对照问引擎一侧：
//	   那一串 Repeat 必须真的在 numfmtstep.go 里——否则 ③ 会在「两侧都没有」上假绿。
package web

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// sheetprocHTMLRel / sheetprocStepRel 引擎侧那两份源码（发射点与算码点）。
// 按文件读而不是按包读：这一格要问的是「发射这一句在不在 html.go 的那条 gate 里」，
// 拼整个包会把同名的别处发射也算进来，比对就恒真了。
const (
	sheetprocHTMLRel = "../sheetproc/html.go"
	sheetprocStepRel = "../sheetproc/numfmtstep.go"
)

// nfEmitNames 从 Go 源码里现读被发射的 attribute 名。只吃 `fmt.Fprintf` 那一行——
// 注释里同样会写 `data-nf-plus`（这一份文件头的口径就点名写着），按整份文件扫会把说明当发射。
func nfEmitNames(t *testing.T) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, l := range strings.Split(lf(readGo(t, sheetprocHTMLRel)), "\n") {
		if !strings.Contains(l, "fmt.Fprintf") {
			continue
		}
		for _, m := range regexp.MustCompile(`data-nf-[a-z]+`).FindAllString(l, -1) {
			counts[m]++
		}
	}
	return counts
}

// TestStaticOfficeXlsxDecimalStepperChannel 钉这一族那三件事。
func TestStaticOfficeXlsxDecimalStepperChannel(t *testing.T) {
	emits := nfEmitNames(t)
	// 正对照：发射侧必须认出至少两枚（增与减）。读空时下面每一条循环都在空集上假绿。
	if len(emits) < 2 {
		t.Fatalf("正对照失败：html.go 的 fmt.Fprintf 行里只认出 %d 枚 data-nf-* 发射名（%v）——"+
			"发射那条链断了或写法换出了 Fprintf，这一格无从比对", len(emits), emits)
	}
	for name, n := range emits {
		if n != 1 {
			t.Errorf("%s 在 html.go 里被发射 %d 次：同一枚名字挂两处就是两把尺子的开始（各自 gate 不同）", name, n)
		}
	}

	xlsxStyle := officeJs(t, officeShards[7]) // 15h
	group := jsFnBody(t, xlsxStyle, "officeXlsxNumfmtGroup", "15h-office-xlsx-style.js")

	// ① 名字集合两侧逐字相等。
	reads := map[string]bool{}
	reRead := regexp.MustCompile(`getAttribute\('(data-nf-[a-z]+)'\)`)
	var missingInJS, extraInJS []string
	for name := range emits {
		if !strings.Contains(group, "'"+name+"'") {
			missingInJS = append(missingInJS, name)
		}
	}
	for _, m := range reRead.FindAllStringSubmatch(group, -1) {
		if _, has := emits[m[1]]; !has {
			extraInJS = append(extraInJS, m[1])
		}
		if reads[m[1]] {
			t.Errorf("%s 在数字格式那一组里被读两遍：两处各决定一次什么时候画钮，就是两把尺子", m[1])
		}
		reads[m[1]] = true
	}
	sort.Strings(missingInJS)
	sort.Strings(extraInJS)
	if len(missingInJS) > 0 {
		t.Errorf("引擎发射了 %v 而 15h 的数字格式那一组里没有一处 getAttribute 读它：那一枚钮根本画不出，"+
			"页面上也没有任何一句话能说出这一档（暗旋钮）", missingInJS)
	}
	if len(extraInJS) > 0 {
		t.Errorf("15h 读了 %v 而引擎从不发射：那两枚钮永远不会出现——改名的一侧是引擎还是这一片都要当场点名", extraInJS)
	}

	// ② 读到的那一串必须原样发进 num_fmt，且发出去的裸变量必须是读到的那一个。
	// 实参只匹配裸标识符：`{ num_fmt: f.code }`（四枚绝对钮那张字面量表）与 `{ num_fmt: '0.00%' }`
	// 都不在这里——这一腿只管「从 attribute 来」那一路。
	reVar := regexp.MustCompile(`var (\w+) = td\.getAttribute\('(data-nf-[a-z]+)'\)`)
	readVar := map[string]string{} // attribute 名 → 变量名
	for _, m := range reVar.FindAllStringSubmatch(group, -1) {
		readVar[m[2]] = m[1]
	}
	if len(readVar) != len(reads) {
		t.Errorf("%d 处 getAttribute 里只有 %d 处是 `var X = td.getAttribute(...)` 的赋值形状："+
			"另外那几处读进来却没存住，② 这条「发的就是读的」配对对它们无从可查", len(reads), len(readVar))
	}
	reSend := regexp.MustCompile(`officeStyleSend\(\w+, \{ num_fmt: ([A-Za-z0-9_$]+) \}`)
	sent := map[string]bool{}
	for _, m := range reSend.FindAllStringSubmatch(group, -1) {
		sent[m[1]] = true
	}
	// 反方向：反向找「发出去的是个没从 attribute 来的裸变量」——那是现拼一个码（第二把尺子）。
	var blind []string
	for v := range sent {
		isReadVar := false
		for _, n := range readVar {
			if n == v {
				isReadVar = true
			}
		}
		if !isReadVar {
			blind = append(blind, v)
		}
	}
	sort.Strings(blind)
	if len(blind) > 0 {
		t.Errorf("数字格式那一组把 %v 当 num_fmt 发出去，而它不是从 data-nf-* 读进来的那一串："+
			"这一片自己算了一个码（或用了别处的值），页面上的位数与落盘后读回来的那一串就会分叉", blind)
	}
	for name, v := range readVar {
		if !sent[v] {
			t.Errorf("%s 读进了变量 %s 却没被任何一枚 num_fmt 发出去：那一枚钮按下去什么也不改（假旋钮）", name, v)
		}
	}

	// ③ 这一组里不许有格式码算术。正对照先问引擎那一侧真的在算——否则这一条会在「两侧都没有」上绿。
	step := lf(readGo(t, sheetprocStepRel))
	if !strings.Contains(step, `strings.Repeat("0", n)`) {
		t.Fatalf("正对照失败：%s 里找不到那位数拼装（strings.Repeat）——算码那一侧已经不在这儿，"+
			"下面这条禁令就是在替一个空档作证", sheetprocStepRel)
	}
	for _, bad := range []string{"repeat(", "padEnd", "padStart", "split(", "slice(", "indexOf(", "'.'"} {
		if strings.Contains(group, bad) {
			t.Errorf("数字格式那一组里出现了 %s：这是在本片里现算格式码。码由 sheetproc 的 numfmtstep.go 算完挂上，"+
				"这一片只许搬运那一串（口径⑥）", bad)
		}
	}

	// 两枚钮各自的名字（title 里那句「增加／减少一位小数」）必须在页面上说得出它发的是什么：
	// title 拼的是那一串成品码，而不是「一位」这种要用户自己去猜的相对说法。
	for name, v := range readVar {
		if !strings.Contains(group, "+ "+v) {
			t.Errorf("%s（读进变量 %s）没被拼进那枚钮的说明句：按下去之前页面上说不出会变成哪一串", name, v)
		}
	}
}
