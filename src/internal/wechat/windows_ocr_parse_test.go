//go:build windows

package wechat

import (
	"strings"
	"testing"
)

// TestNormalizeOCRText WinRT OCR 会在汉字/数字间插空格，归一化必须还原可判定文本。
// 样本取自真机实测（2026-09-30，微信 4.x / 614x452 窗口）。
func TestNormalizeOCRText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"你 好", "你好"},
		{"1 5 ： 28", "15：28"},
		{"1 5 : 55", "15:55"},
		{"06 / 20", "06/20"},
		{"  推 庄 干 什 么 ？  ", "推庄干什么？"},
		{"你已 鼠 匕 该 群 聊", "你已鼠匕该群聊"},
		{"hello world", "hello world"}, // 两侧拉丁字母 → 保留空格（英文单词）
		{"hello", "hello"},
		{"", ""},
	}
	for _, c := range cases {
		if got := normalizeOCRText(c.in); got != c.want {
			t.Errorf("normalizeOCRText(%q) = %q，want %q", c.in, got, c.want)
		}
	}
}

func TestIsNoiseLine(t *testing.T) {
	noise := []string{"15：28", "15:28", "15:28:07", "2025/09/30", "06/20", "2025-09-30",
		"上午10:00", "下午3:20", "昨天9:00", "已退出该群聊", "你撤回了一条消息", "折叠置顶聊天"}
	for _, s := range noise {
		if !isNoiseLine(normalizeOCRText(s)) {
			t.Errorf("isNoiseLine(%q) 应为噪声", s)
		}
	}
	msg := []string{"你好", "hello", "请问在吗？", "在干什么？", "最近3个会话："}
	for _, s := range msg {
		if isNoiseLine(normalizeOCRText(s)) {
			t.Errorf("isNoiseLine(%q) 不应为噪声", s)
		}
	}
}

// TestParseOCRLines 解析「x TAB y TAB w TAB h TAB W TAB H TAB text」并按图宽高归一化。
func TestParseOCRLines(t *testing.T) {
	tab := "\t"
	raw := strings.Join([]string{
		"173.20" + tab + "50.10" + tab + "14.70" + tab + "14.90" + tab + "614.00" + tab + "452.00" + tab + "你 好",
		"bad-line-without-tabs",
		"325.00" + tab + "212.00" + tab + "31.00" + tab + "11.00" + tab + "614.00" + tab + "452.00" + tab + "hello",
	}, "\n")
	lines := parseOCRLines(raw)
	if len(lines) != 2 {
		t.Fatalf("应解析出 2 行，实际 %d", len(lines))
	}
	if lines[0].Text != "你好" {
		t.Errorf("首行文本应为「你好」（已归一化），实际 %q", lines[0].Text)
	}
	if got := lines[0].Left; got < 0.28 || got > 0.29 {
		t.Errorf("首行 Left 归一化异常: %v", got)
	}
	if lines[1].Text != "hello" {
		t.Errorf("次行文本应为 hello，实际 %q", lines[1].Text)
	}
	// 无效行（列数不足）必须被丢弃，不能 panic
	if len(parseOCRLines("garbage")) != 0 {
		t.Errorf("无 TAB 的垃圾行应被丢弃")
	}
}

// TestPickCustomerMessage 只取「左对齐（对方）+ 非噪声」的最后一行。
// 坐标口径：相对「聊天区裁剪图」——侧栏/标题栏/输入框在裁剪阶段已去掉，
// 实测对方短消息 L≈0.22、时间戳居中 L≈0.45、我方右对齐 L≈0.55+。
func TestPickCustomerMessage(t *testing.T) {
	mk := func(left, top, right, bottom float64, text string) ocrLine {
		return ocrLine{Text: text, Left: left, Top: top, Right: right, Bottom: bottom}
	}
	base := []ocrLine{
		mk(0.450, 0.360, 0.505, 0.380, "15：28"), // 时间戳（居中）
		mk(0.215, 0.460, 0.280, 0.485, "hello"), // 对方消息
		mk(0.450, 0.570, 0.505, 0.590, "15：55"), // 时间戳
		mk(0.215, 0.640, 0.300, 0.665, "你好"),    // 对方最新消息
	}
	got, top := pickCustomerMessage(base)
	if got != "你好" {
		t.Errorf("应选中最后的对方消息「你好」，实际 %q", got)
	}
	if label := timeLabelAbove(base, top); label != "15：55" {
		t.Errorf("就近上方时间标签应为 15：55，实际 %q", label)
	}

	// 我方回复（右对齐）出现在最后 → 不能当成客户新消息
	withMine := append(append([]ocrLine{}, base...),
		mk(0.550, 0.750, 0.960, 0.775, "您好，请问有什么可以帮您？"))
	if got, _ := pickCustomerMessage(withMine); got != "你好" {
		t.Errorf("我方右对齐消息不应被选中，实际 %q", got)
	}

	// 空输入（没打开会话 / 裁剪后什么都没认出）→ 空 + top=-1
	if got, top := pickCustomerMessage(nil); got != "" || top >= 0 {
		t.Errorf("空输入应返回空/top=-1，实际 %q / %v", got, top)
	}
	// 只剩时间戳（对方消息都在裁剪区之外）→ 空
	if got, _ := pickCustomerMessage([]ocrLine{
		mk(0.450, 0.360, 0.505, 0.380, "15：28"),
	}); got != "" {
		t.Errorf("只有时间戳时应返回空，实际 %q", got)
	}
}

// TestTimeLabelAbove 时间标签独立通道：只认「消息行上方最近的一条纯时间行」。
func TestTimeLabelAbove(t *testing.T) {
	mk := func(left, top, right, bottom float64, text string) ocrLine {
		return ocrLine{Text: text, Left: left, Top: top, Right: right, Bottom: bottom}
	}
	lines := []ocrLine{
		mk(0.450, 0.200, 0.505, 0.220, "15：28"),
		mk(0.215, 0.300, 0.280, 0.325, "hello"),
		mk(0.450, 0.500, 0.505, 0.520, "16：13"),
		mk(0.215, 0.600, 0.300, 0.625, "你好"),
	}
	if got := timeLabelAbove(lines, 0.600); got != "16：13" {
		t.Errorf("应就近取 16：13，实际 %q", got)
	}
	if got := timeLabelAbove(lines, 0.300); got != "15：28" {
		t.Errorf("应就近取 15：28，实际 %q", got)
	}
	// top 为 -1（未选中任何消息）→ 空
	if got := timeLabelAbove(lines, -1); got != "" {
		t.Errorf("top<0 应返回空，实际 %q", got)
	}
	// 上方没有时间行 → 空
	if got := timeLabelAbove(lines[:1], 0.200); got != "" {
		t.Errorf("自身上方无时间行应返回空，实际 %q", got)
	}
	// 带「上午/下午」前缀也算时间行
	if got := timeLabelAbove([]ocrLine{mk(0.45, 0.10, 0.5, 0.12, "上午10:00")}, 0.5); got != "上午10:00" {
		t.Errorf("带上午前缀的时间行应被识别，实际 %q", got)
	}
}

// TestPickCustomerMessageRepeatedContent 客户重复发同一句话时，靠「就近时间标签」区分成两条新消息。
func TestPickCustomerMessageRepeatedContent(t *testing.T) {
	mk := func(left, top, right, bottom float64, text string) ocrLine {
		return ocrLine{Text: text, Left: left, Top: top, Right: right, Bottom: bottom}
	}
	// 第一次：15:56 你好
	first := []ocrLine{
		mk(0.450, 0.520, 0.505, 0.540, "15：56"),
		mk(0.215, 0.580, 0.300, 0.604, "你好"),
	}
	// 第二次：内容相同但时间标签变为 16:13（客户又发了一条「你好」）
	second := []ocrLine{
		mk(0.450, 0.520, 0.505, 0.540, "15：56"),
		mk(0.215, 0.580, 0.300, 0.604, "你好"),
		mk(0.450, 0.700, 0.505, 0.720, "16：13"),
		mk(0.215, 0.760, 0.300, 0.784, "你好"),
	}
	t1, top1 := pickCustomerMessage(first)
	t2, top2 := pickCustomerMessage(second)
	if t1 != "你好" || t2 != "你好" {
		t.Fatalf("正文应均为「你好」，实际 %q / %q", t1, t2)
	}
	l1 := timeLabelAbove(first, top1)
	l2 := timeLabelAbove(second, top2)
	if l1 == l2 {
		t.Fatalf("重复内容应因时间标签不同而区分，实际两者都=%q", l1)
	}
	if l2 != "16：13" {
		t.Errorf("第二次的时间标签应为 16：13，实际 %q", l2)
	}
}

// TestIsOurOwnText 我方已发出的回复被 OCR 回读时不得当成客户新消息（防「回复自己的回复」死循环）。
func TestIsOurOwnText(t *testing.T) {
	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	c.sent = []SentRecord{
		{PeerID: "wechat-customer", Text: "您好，请问有什么可以帮您？"},
	}
	if !c.isOurOwnText("您好， 请问有什么可以帮您？") { // OCR 会在字间插空格
		t.Errorf("已发送内容（带 OCR 空格）应判为我方消息")
	}
	if !c.isOurOwnText("您好，请问有什么可以帮您") { // OCR 丢尾标点
		t.Errorf("已发送内容的近似串应判为我方消息")
	}
	if c.isOurOwnText("你好") {
		t.Errorf("客户短消息不应被判为我方消息")
	}
	if c.isOurOwnText("") || c.isOurOwnText("好") {
		t.Errorf("过短文本不应判为我方消息")
	}
}
