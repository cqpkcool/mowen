package services

// undeliveredNote 的单测：引擎收尾对「答复说交付了文件、本轮却没落盘」这条实况的判定口径。
//
// 这里只测**判据**（三个条件各自缺一不可），不测「画布真跑到那一步时答复长什么样」——
// 后者是 L1 画布流程矩阵的活（engine_canvas_matrix_test.go 里 simple / peer-debate / codeact
// 各四格实测「已完成 + 零工具执行 ⇒ 播报未落盘」）。两层各管一段：单测管口径，矩阵管真的会发生。
// （M2 那轮的教训就是只有前者：桩替被测对象补了它自己拿不到的输入，满绿却什么都没证明。）
import (
	"strings"
	"testing"

	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

const undeliveredMark = "未在工作区落盘"

func TestUndeliveredNoteFiresOnlyOnRealClaim(t *testing.T) {
	got := undeliveredNote("已完成：app.js", nil)
	if got == "" {
		t.Fatal("零产物 + 承诺交付 + 点名文件，必须播报")
	}
	if !strings.Contains(got, undeliveredMark) || !strings.Contains(got, "app.js") {
		t.Fatalf("播报里要有「%s」和被点名的文件，实际：%q", undeliveredMark, got)
	}
	// 只陈述引擎掌握的事实，不给模型定罪：文件可能是更早一轮写的。
	if !strings.Contains(got, "本轮没有执行过任何写文件操作") {
		t.Fatalf("播报没点出「本轮零写文件动作」这条依据：%q", got)
	}
	if strings.Contains(got, "撒谎") || strings.Contains(got, "骗") {
		t.Fatalf("实况不该替用户下道德判断：%q", got)
	}
}

// 三个条件各自不成立时都必须闭嘴：多播一条就是给纯问答答复添噪音。
func TestUndeliveredNoteStaysSilent(t *testing.T) {
	cases := []struct {
		name      string
		answer    string
		artifacts []string
	}{
		{"本轮真有产物", "已完成：app.js", []string{"app.js"}},
		{"没有交付承诺", "可以参考 app.js 的写法", nil},
		{"承诺但没点名文件", "分析已完成，结论如上", nil},
		{"空答复", "", nil},
		// 缩写与版本号都不算文件名：点号后必须有字母，且点号前至少两个字符。
		{"英文缩写", "已完成：见文档 e.g. 第 3 页", nil},
		{"版本号", "已完成：升级到 v1.2 即可", nil},
	}
	for _, c := range cases {
		if got := undeliveredNote(c.answer, c.artifacts); got != "" {
			t.Errorf("%s：不该播报，实际 %q（答复 %q）", c.name, got, c.answer)
		}
	}
}

// 文件名要截对：整条路径不该进实况（用户认的是最后那个名字），重复的只点一次，多的要封顶。
func TestUndeliveredNoteNamesFiles(t *testing.T) {
	got := undeliveredNote("已完成：src/pages/app.js，另外 src/pages/app.js 与 style.css、index.html、readme.md 也一并放好了", nil)
	if !strings.Contains(got, "app.js") {
		t.Fatalf("路径只该留最后一段：\n%s", got)
	}
	if strings.Contains(got, "src/pages/") {
		t.Fatalf("播报里出现了整条路径：\n%s", got)
	}
	if n := strings.Count(got, "app.js"); n != 1 {
		t.Fatalf("重复提到的文件应只点一次，实际出现 %d 次：\n%s", n, got)
	}
	names := []string{"a1.js", "a2.js", "a3.js"}
	for _, n := range names {
		if !strings.Contains(undeliveredNote("已完成：a1.js a2.js a3.js a4.js a5.js", nil), n) {
			t.Fatalf("前 %d 个文件都该被点名，缺 %s", deliveryNoteMaxFiles, n)
		}
	}
	if strings.Contains(undeliveredNote("已完成：a1.js a2.js a3.js a4.js a5.js", nil), "a4.js") {
		t.Fatalf("超过 %d 个就不该再往播报里塞", deliveryNoteMaxFiles)
	}
}

// 交付对账与「自检未通过」那条播报互不遮蔽：自检没过只说明质量差，不等于把
// 「文件根本没写出来」告诉了用户，所以 peer-debate 的 S4/S5 两格要同时挂上两条。
func TestUndeliveredNoteIsIndependentOfJudgeNote(t *testing.T) {
	unfinished := unfinishedNote("", "", &loopnodes.Judgment{Pass: false, Issues: []string{"还差一步"}})
	if unfinished == "" {
		t.Fatal("自检未通过时应当有播报")
	}
	if strings.Contains(unfinished, undeliveredMark) {
		t.Fatalf("自检未通过那条不该含落盘字样（否则交付对账会被它遮蔽）：\n%s", unfinished)
	}
}
