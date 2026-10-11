package gemma

// 判据 A1：把这份纯 Go 分词器逐 id 对到 Rust tokenizers 的产出上。
//
// 金标准文件 testdata/tokenizer_golden.json 不是这份 Go 实现的输出复述，而是
// 真正的分词器（HuggingFace 的 Rust 库，经 python 绑定）在同一份 tokenizer.json 上跑出来的
// 16 条编码结果。理由很直接：如果金标准是我自己生成的，实现里每一个错都会被
// 忠实地写进「期望值」，测试全绿而分词是错的——那是最贵的一种绿。
//
// 文件里记了 tokenizer.json 的 sha256：换一份词表却不重录金标准，测试会红，
// 而「红了」才是这里想要的结果（对拍对象必须与被移植的那一份是同一个文件）。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type goldenRow struct {
	Text   string   `json:"text"`
	IDs    []int32  `json:"ids"`
	Tokens []string `json:"tokens"`
}

type goldenFile struct {
	Source struct {
		ProducedBy          string `json:"produced_by"`
		TokenizerJSONSHA256 string `json:"tokenizer_json_sha256"`
		TokenizerJSONBytes  int64  `json:"tokenizer_json_bytes"`
		Note                string `json:"note"`
	} `json:"source"`
	Counts struct {
		Vocab     int    `json:"vocab"`
		Merges    int    `json:"merges"`
		Added     int    `json:"added"`
		ModelType string `json:"model_type"`
	} `json:"counts"`
	Specials     []string    `json:"specials"`
	WithSpecials []goldenRow `json:"with_specials"`
	Plain        []goldenRow `json:"plain"`
}

func readGolden(t *testing.T) goldenFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "tokenizer_golden.json"))
	if err != nil {
		t.Fatalf("读金标准失败: %v", err)
	}
	var g goldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("解析金标准失败: %v", err)
	}
	return g
}

// TestGoldenFileShape 永远跑：金标准本身得是「有内容可对」的形状。
//
// 为什么单独一格：需要模型目录的那两条在无模型的机器上是 skip，
// 而 skip 不会告诉任何人「其实一条也没对过」。这一格保证台账里至少有一格恒绿且有断言。
func TestGoldenFileShape(t *testing.T) {
	g := readGolden(t)
	if len(g.Plain) < 10 || len(g.WithSpecials) < 10 {
		t.Fatalf("金标准条数太少（plain %d / with_specials %d），对拍没有覆盖面", len(g.Plain), len(g.WithSpecials))
	}
	if g.Counts.Vocab <= 0 || g.Counts.Merges <= 0 || g.Counts.ModelType != "BPE" {
		t.Fatalf("金标准记的口径不对：vocab=%d merges=%d type=%q", g.Counts.Vocab, g.Counts.Merges, g.Counts.ModelType)
	}
	if g.Source.TokenizerJSONSHA256 == "" {
		t.Fatal("金标准没记 tokenizer.json 的 sha256：那它没法证明对的是同一份词表")
	}
	// 至少要有中文、空白、特殊词元字面量三类各一条：这三类是这套模型上最容易分错的形状。
	joined := strings.Builder{}
	for _, r := range g.Plain {
		joined.WriteString(r.Text)
	}
	hasCJK := false
	for _, r := range []rune(joined.String()) {
		if r >= 0x4E00 && r <= 0x9FFF {
			hasCJK = true
			break
		}
	}
	if !hasCJK {
		t.Fatal("金标准里没有中文条目：中文文档是这套知识库的主要语料，分词必须按它量")
	}
	if !strings.Contains(joined.String(), "  ") {
		t.Fatal("金标准里没有连续空格的条目：词首 ▁ 的来源就在这类输入上")
	}
}

// TestA1PlainMatchesRustTokenizers 判据 A1 的主格：逐 id 与 Rust tokenizers 相同。
//
// 需要本机有 .mowen/models/embeddinggemma-2/tokenizer.json（32MB，不入库）。
// 没有就 skip——但 skip 的前提要说清：这一格只有在装了模型的机器上才真的量过。
func TestA1PlainMatchesRustTokenizers(t *testing.T) {
	g := readGolden(t)
	tok := loadRealBPE(t)

	if got := len(tok.runeToID); got == 0 {
		t.Fatal("词表加载后 rune→id 表是空的")
	}
	if tok.vocabLen != g.Counts.Vocab {
		t.Fatalf("词表大小 %d 与金标准记的 %d 不符：对的不是同一份 tokenizer.json", tok.vocabLen, g.Counts.Vocab)
	}
	if tok.mergesN != g.Counts.Merges {
		t.Fatalf("合并规则条数 %d 与金标准记的 %d 不符（重复对被去重过也会在这里露出来）", tok.mergesN, g.Counts.Merges)
	}

	specialSet := map[string]bool{}
	for _, s := range g.Specials {
		specialSet[s] = true
	}
	specialIDs := map[int32]string{tok.bosID: "<bos>", tok.eosID: "<eos>", padTokenID: "<pad>", tok.unkID: "<unk>"}

	diverged := 0
	for i, row := range g.Plain {
		want := row.IDs
		got := tok.EncodePlain(row.Text)
		if eqIDs(want, got) {
			continue
		}
		// 唯一一类刻意的不同：用户文本里真写了特殊词元字面量。
		// HF 会把它当成那枚特殊词元本身（症状是用户能在文档里注入 <bos>/<|tool>），
		// 我们剥掉它。这一条不能当成对拍失败，但必须**被断言**而不是被跳过——
		// 「剥掉了」这件事本身要有一格测试，否则它和「忘了剥」在结果上看不出区别。
		if containsSpecialLiteral(row.Text, g.Specials) {
			diverged++
			for _, id := range got {
				if name, bad := specialIDs[id]; bad && id != padTokenID {
					t.Errorf("第 %d 行剥完特殊词元后仍产出 %s（id %d）：注入面没堵住", i, name, id)
				}
			}
			if len(got) >= len(want) {
				t.Errorf("第 %d 行 %q：期望偏离（HF 把特殊词元字面量当词元），但我们输出 %d 个 id，HF 是 %d 个——"+
					"没剥干净或根本没剥", i, snippet(row.Text), len(got), len(want))
			}
			continue
		}
		t.Errorf("第 %d 行分词不一致 %q\n 期望(Rust tokenizers) %v\n 实得(Go)          %v",
			i, snippet(row.Text), want, got)
	}
	if diverged == 0 {
		t.Error("金标准里那一条「文本含特殊词元字面量」的用例不见了：偏离是刻意的，但它必须被量到")
	}
}

// TestA1WithSpecialsMatchesTemplate 同一批文本，带 <bos>/<eos> 模板的口径。
func TestA1WithSpecialsMatchesTemplate(t *testing.T) {
	g := readGolden(t)
	tok := loadRealBPE(t)
	specials := g.Specials
	for i, row := range g.WithSpecials {
		if containsSpecialLiteral(row.Text, specials) {
			continue // 同一类刻意偏离，已在上一格断言
		}
		got := tok.Encode(row.Text)
		if eqIDs(row.IDs, got) {
			continue
		}
		t.Errorf("第 %d 行（含模板）分词不一致 %q\n 期望 %v\n 实得 %v", i, snippet(row.Text), row.IDs, got)
	}
	// 模板口径必须正好是 plain 口径加两头：这条断言看着像废话，
	// 但它是「post_processor 只加不删」的凭证——去掉 Encode 里任何一段都会红。
	for _, row := range g.WithSpecials {
		if containsSpecialLiteral(row.Text, specials) {
			continue
		}
		plain := tok.EncodePlain(row.Text)
		full := tok.Encode(row.Text)
		if len(full) != len(plain)+2 || full[0] != tok.bosID || full[len(full)-1] != tok.eosID {
			t.Errorf("模板没落在两端：%q → plain %d 个，full %d 个", snippet(row.Text), len(plain), len(full))
			break
		}
	}
}

// loadRealBPE 找到本机的 tokenizer.json 并加载；找不到就 skip（原因写清楚）。
func loadRealBPE(t *testing.T) *bpe {
	t.Helper()
	dir := cwdUpward()
	if dir == "" {
		t.Skipf("本机没有 %s 下的模型目录，A1 对拍需要 32MB 的 tokenizer.json（它不入库）", ".mowen/models/"+modelSubdir)
	}
	p := filepath.Join(dir, tokenizerFile)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Skipf("读不到 %s：%v", p, err)
	}
	sum := sha256.Sum256(raw)
	g := readGolden(t)
	if g.Source.TokenizerJSONSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("本机 %s 的 sha256 是 %s，金标准是对着 %s 录的：两者不是同一份词表，对拍无意义。"+
			"要么把模型换回录制时那一份，要么用录制时的实现重录 testdata/tokenizer_golden.json",
			tokenizerFile, hex.EncodeToString(sum[:]), g.Source.TokenizerJSONSHA256)
	}
	if int64(len(raw)) != g.Source.TokenizerJSONBytes {
		t.Fatalf("本机 tokenizer.json 是 %d 字节，金标准记的是 %d", len(raw), g.Source.TokenizerJSONBytes)
	}
	tok, err := loadBPE(p)
	if err != nil {
		t.Fatalf("加载分词器失败: %v", err)
	}
	return tok
}

func eqIDs(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// containsSpecialLiteral 文本里是否写了某枚特殊词元的字面量。
func containsSpecialLiteral(text string, specials []string) bool {
	for _, s := range specials {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

func snippet(s string) string {
	s = strings.ReplaceAll(s, "\n", "\\n")
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}
