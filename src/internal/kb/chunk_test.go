package kb

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// chunk.go 的口径：按段落贪心装箱，块间留重叠，超长段先按句子再按定长降级。
// 下面每一格都对应一种「切坏了不会报错、只会让检索悄悄变差」的形状。
//
// 夹具一律用「每句带唯一序号」的文本而不是同一句复读：复读文本下相邻块逐字相同是内容的
// 性质而不是切块的性质，那种断言会把自己骗过去（等价变异最难发现的一类）。

func sentences(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "这是第%02d句正文，用来占长度。", i)
	}
	return b.String()
}

// textsOf 把切块结果拼成人话，供失败信息直接贴出切出来的形状。
func textsOf(chunks []Chunk) []string {
	out := make([]string, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, c.Text)
	}
	return out
}

func maxRunes(chunks []Chunk) int {
	m := 0
	for _, c := range chunks {
		if n := utf8.RuneCountInString(c.Text); n > m {
			m = n
		}
	}
	return m
}

func TestChunkTextRespectsLimitsAndIndexes(t *testing.T) {
	text := sentences(60)
	got := ChunkText(text, 120, 20)
	if len(got) < 2 {
		t.Fatalf("这么长的文本只切出 %d 块，装箱或断句没生效", len(got))
	}
	if n := maxRunes(got); n > 120 {
		t.Errorf("有块长 %d 字，超过 maxChars=120：超限的症状不是报错，是嵌入侧按 MaxTokens 静默截掉那块字的尾巴", n)
	}
	for i, c := range got {
		if c.Idx != i {
			t.Fatalf("第 %d 块的 Idx = %d：点 id 由 Idx 推出，编号断号会让重灌漏块", i, c.Idx)
		}
		if strings.TrimSpace(c.Text) == "" {
			t.Errorf("第 %d 块是空白块：白占一个向量点，还会被召回成「无意义引用」", i)
		}
		if !utf8.ValidString(c.Text) {
			t.Errorf("第 %d 块含非法 UTF-8（按字节切的证据）：替换字符进了向量，语义就脏了", i)
		}
	}

	// 容量必须把段落连接串那两个 rune 算进去。夹具卡在「两段各占满一半」这个边界上：
	// 漏算时 15+15=30 恰好不越过 maxChars=30，于是两块被拼成一块 32 字（连接处还多插了 \n\n）——
	// 不卡这个等号，前面的宽松夹具里怎么漏都量不出来。
	half := strings.Repeat("字", 15)
	boundary := ChunkText(half+"\n\n"+half, 30, 0)
	if len(boundary) != 2 {
		t.Errorf("边界夹具切出 %d 块，期望 2（漏算连接串时会拼成一块超限的）：%q",
			len(boundary), textsOf(boundary))
	}
	if n := maxRunes(boundary); n > 30 {
		t.Errorf("边界夹具产出 %d 字的块，超过 maxChars=30", n)
	}
	// 每块都必须是整句收尾：句子被腰斩时两块里都不完整。
	for i, c := range got {
		if !strings.HasSuffix(c.Text, "。") {
			t.Errorf("第 %d 块结尾是 %q，不是句子终止符", i, tailRunes(c.Text, 6))
		}
	}
}

// TestChunkTextOverlapKeepsBridgingSentenceVisible 跨块的那句话必须在两块里都完整出现，
// 且带上重叠不许顶穿 maxChars。
func TestChunkTextOverlapKeepsBridgingSentenceVisible(t *testing.T) {
	got := ChunkText(sentences(60), 60, 20)
	if len(got) < 2 {
		t.Fatalf("只切出 %d 块", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].Text == got[i-1].Text {
			t.Fatalf("第 %d 块与第 %d 块内容完全相同（夹具每句唯一，相同只可能是重叠吃满了整块）", i, i-1)
		}
		if n := runeLen(got[i].Text); n > 60 {
			t.Fatalf("第 %d 块长 %d > maxChars=60：重叠是「尽量带」不是「带满」", i, n)
		}
		// 重叠的判据：前一块的最后一句整句出现在后一块里。
		// 刻意不拿「前一块末尾 N 个字符」当尺子——重叠前缀是对齐到句子边界的，
		// 按字面尾巴去比只会因为削掉了半句而判成「没有重叠」。
		if last := lastSentence(got[i-1].Text); last == "" || !strings.Contains(got[i].Text, last) {
			t.Errorf("第 %d 块没接住第 %d 块的最后一句 %q：%q —— 切缝上的那句话在两块里不完整，召回漏的主要来源之一",
				i, i-1, last, got[i].Text)
		}
		// 反向：块首不许是那半句话的尾巴。
		if !strings.HasPrefix(got[i].Text, "这是第") {
			t.Errorf("第 %d 块以半句话开头：%q —— 重叠前缀没对齐到句子边界，块首那截残句会污染这一块的向量", i, tailRunes(got[i].Text, 12))
		}
	}
}

// lastSentence 取一段文本里最后一句完整句子（夹具以「。」收尾，每句一枚）。
//
// 全程按字节索引是安全的：每一个「。」都落在 rune 边界上，LastIndex 返回的也是边界位置。
func lastSentence(s string) string {
	i := strings.LastIndex(s, "。")
	if i <= 0 {
		return ""
	}
	j := strings.LastIndex(s[:i], "。")
	if j < 0 {
		return s[:i+1]
	}
	return s[j+len("。") : i+1]
}

// TestChunkTextClampsWholeBlockOverlap overlap >= maxChars 时收到块长一半，
// 而不是照单全收（那会让每块都等于前一块）。
func TestChunkTextClampsWholeBlockOverlap(t *testing.T) {
	got := ChunkText(sentences(40), 30, 30)
	if len(got) < 2 {
		t.Fatalf("只切出 %d 块", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].Text == got[i-1].Text {
			t.Fatalf("第 %d 块与前一块逐字相同：重叠没被钳制，块数翻倍而语义没多一个字", i)
		}
	}
	if n := maxRunes(got); n > 30 {
		t.Errorf("钳制后仍有块长 %d > 30", n)
	}
	// 钳制到的那一档必须是「块长的一半」，而且等号这一侧也算越界：
	// overlap 恰等于 maxChars 时相邻两块近乎重复（整块被重叠带回来），与超过它没有区别。
	// 只测 > 的那一侧，把 >= 改成 > 照样绿——这格就是把等号钉住的那一颗。
	for _, over := range []int{30, 45} {
		if !sameChunkShape(ChunkText(sentences(40), 30, 15), got) {
			t.Errorf("overlap=%d 与 overlap=15（maxChars/2）切出的块不一样：钳制没落到「一半」这一档", over)
		}
	}
}

// sameChunkShape 两份切块结果逐块同字同数。
func sameChunkShape(a, b []Chunk) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Text != b[i].Text || a[i].Idx != b[i].Idx {
			return false
		}
	}
	return true
}

// TestChunkTextHeadingStaysWithItsBody 标题不许被孤零零留在块尾：
// 那一块剩下的是一半语义，而下一块的块首是没有出处的正文中段。
func TestChunkTextHeadingStaysWithItsBody(t *testing.T) {
	text := sentences(10) + "\n\n## 卸载\n\n第二步删除整个目录。"
	got := ChunkText(text, 90, 0)
	var seen, orphan int
	for _, c := range got {
		if strings.Contains(c.Text, "## 卸载") {
			seen++
			if !strings.Contains(c.Text, "第二步删除整个目录。") {
				orphan++
			}
		}
	}
	if seen == 0 {
		t.Fatal("标题行 ## 卸载 整个丢了：切块把结构信息切没了")
	}
	if seen > 1 {
		t.Errorf("标题出现在 %d 块里，重叠为 0 时不该有第二处", seen)
	}
	if orphan > 0 {
		t.Error("标题被留在块尾、正文另起一块：块首是正文中段时，用户看见引用也认不出出处")
	}
}

func TestChunkTextEmptyAndDefaults(t *testing.T) {
	for _, s := range []string{"", "   \n\n  \t ", "\n"} {
		if got := ChunkText(s, 100, 10); got != nil {
			t.Errorf("空文本 %q 切出 %d 块（应当是 nil，入库侧据此判 skipped）", s, len(got))
		}
	}
	def := DefaultConfig()
	got := ChunkText(sentences(80), 0, 0)
	if len(got) == 0 {
		t.Fatal("maxChars=0 时一块都没切出来")
	}
	if n := maxRunes(got); n > def.ChunkChars {
		t.Errorf("默认口径下块长 %d 超过 ChunkChars=%d", n, def.ChunkChars)
	}
	// 负重叠必须与「重叠为 0」逐块相同：按 0 处理不是随手忽略。
	neg := ChunkText(sentences(12), 50, -7)
	zero := ChunkText(sentences(12), 50, 0)
	if len(neg) != len(zero) {
		t.Fatalf("负重叠切出 %d 块，重叠为 0 切出 %d 块", len(neg), len(zero))
	}
	for i := range neg {
		if neg[i].Text != zero[i].Text {
			t.Fatalf("第 %d 块不同：%q vs %q", i, neg[i].Text, zero[i].Text)
		}
	}
}

func TestChunkTextNormalizesCRLF(t *testing.T) {
	body := "第一段还在继续。\r\n还是第一段。\r\n\r\n第二段。"
	crlf := ChunkText(body, 100, 0)
	lf := ChunkText(strings.ReplaceAll(body, "\r\n", "\n"), 100, 0)
	if len(crlf) != len(lf) {
		t.Fatalf("CRLF 与 LF 切出不同块数：%d vs %d —— 同一篇文档在 Windows 检出与 Linux 落盘会灌出两种形状", len(crlf), len(lf))
	}
	for i := range crlf {
		if crlf[i].Text != lf[i].Text {
			t.Fatalf("第 %d 块不同：%q vs %q", i, crlf[i].Text, lf[i].Text)
		}
		if strings.Contains(crlf[i].Text, "\r") {
			t.Errorf("块里还留着 \\r：%q —— 向量里带着另一种行尾，台账哈希比的却是源文件", crlf[i].Text)
		}
	}
}

// TestChunkTextCoversAllText 切块不许丢字：每块都能在原文件里逐字找到，
// 且每一句至少出现在某一块里（重叠钳制之后仍然覆盖全文）。
func TestChunkTextCoversAllText(t *testing.T) {
	src := sentences(40)
	got := ChunkText(src, 60, 20)
	for _, c := range got {
		// 段落连接串是切块自己插进去的，去掉它之后每一块都必须是原文的子串。
		if !strings.Contains(src, strings.ReplaceAll(c.Text, chunkJoin, "")) {
			t.Fatalf("块内容不在原文里（造出了原文没有的形状）：%q", c.Text)
		}
	}
	for i := 1; i <= 40; i++ {
		want := fmt.Sprintf("第%02d句", i)
		found := false
		for _, c := range got {
			if strings.Contains(c.Text, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("第 %d 句一块都没进：切块丢内容，那篇文档的这一段永远召不回", i)
		}
	}
}

// TestSplitLongHardCut 一句到底没有终止符（长 URL、代码块）时必须定长硬切，
// 且不许把多字节字符劈成两半。
func TestSplitLongHardCut(t *testing.T) {
	url := "https://example.com/" + strings.Repeat("a", 200)
	got := ChunkText(url, 60, 0)
	if len(got) < 4 {
		t.Fatalf("200+ 字符的无终止符长串只切出 %d 块", len(got))
	}
	if n := maxRunes(got); n > 60 {
		t.Errorf("硬切失效，块长 %d > 60", n)
	}
	cjk := strings.Repeat("汉", 200)
	for _, c := range ChunkText(cjk, 61, 0) {
		if strings.Contains(c.Text, string(utf8.RuneError)) {
			t.Fatal("硬切按字节切开了多字节字符：替换字符进了向量")
		}
	}
}

// TestSplitUnitsDropsBlankParas 连续空行/纯空白段不该产出空 unit（否则会出现空块与假重叠）。
func TestSplitUnitsDropsBlankParas(t *testing.T) {
	units := splitUnits("甲\n\n\n\n   \n乙", 100)
	if len(units) != 2 {
		t.Fatalf("切出 %d 个 unit：%q", len(units), units)
	}
	if units[0] != "甲" || units[1] != "乙" {
		t.Errorf("unit 内容不对：%q", units)
	}
}
