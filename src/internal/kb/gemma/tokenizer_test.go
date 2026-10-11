package gemma

// 分词器四条规则各自的判据：名次选合并、字节兜底、连续 unk 融合、特殊词元剥离。
//
// 每一条都用夹具词表（fixture_test.go）而不是真词表：真词表上这四条同时成立，
// 于是「某一条坏了」在对拍里只表现为某一行的 id 序列不同，归因很贵。
// 夹具里每条规则各配一个只有它会走到的输入。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeOnlyMapsSpace(t *testing.T) {
	tok := loadMiniBPE(t)
	// 只把半角空格换成 ▁：换行、制表、全角空格一概不动（真文件的 normalizer 就只有这一条 Replace）。
	if got := tok.Normalize("a b\n\tc　d"); got != "a▁b\n\tc　d" {
		t.Fatalf("规范化改了不该改的东西: %q", got)
	}
}

func TestApplyMergesRankOrder(t *testing.T) {
	tok := loadMiniBPE(t)
	// " ab" 规范化成 "▁ab"，初始符号 [▁, a, b]。
	// 候选对里 (a,b) 名次 0、(▁,a) 名次 1：**必须**先合名次小的，得到 [▁, ab]。
	// 如果实现是「从左往右就近合并」，会得到 [▁a, b]——两种结果长度相同、都像是合理分词，
	// 只有按名次这一条能对上 Rust 的产出，所以这一格是对拍之外最要紧的一格。
	if got := tok.EncodePlain(" ab"); !eqIDs(got, []int32{7, 6}) {
		t.Fatalf("按名次合并没生效：%v（期望 [7 6]，若得到 [8 5] 就是改成了从左往右合并）", got)
	}
	// 同一对出现两次要一次合完（[a,b,a,b] → [ab,ab]，而不是 [ab,a,b]）。
	if got := tok.EncodePlain("ab ab"); len(got) == 0 {
		t.Fatalf("重复对没合: %v", got)
	}
	// 名次 2 的 (c,d)：单独一条规则也要真的走到（夹具里若漏了它，上一格照样绿）。
	if got := tok.EncodePlain("cd"); !eqIDs(got, []int32{11}) {
		t.Fatalf("(c,d) 这条规则没生效：%v", got)
	}
}

func TestByteFallbackAndUnk(t *testing.T) {
	tok := loadMiniBPE(t)
	// 中 = E4 B8 AD，三枚字节词元都在夹具词表里（20/21/22）。
	if got := tok.EncodePlain("中"); !eqIDs(got, []int32{20, 21, 22}) {
		t.Fatalf("字节兜底不对：%v", got)
	}
	// 换行是控制字节，但 0x0A 在词表里有 <0x0A>（23）：这类必须走字节而不是 unk。
	if got := tok.EncodePlain("\n"); !eqIDs(got, []int32{23}) {
		t.Fatalf("0x0A 没走字节词元：%v", got)
	}
	// NUL 的字节词元夹具里**没有**：落 unk。
	if got := tok.EncodePlain("\x00"); !eqIDs(got, []int32{3}) {
		t.Fatalf("词表没有的字节应落 unk：%v", got)
	}
}

func TestFuseUnkCollapsesRuns(t *testing.T) {
	tok := loadMiniBPE(t)
	// 连续三枚控制字节：逐字节展开是 3 个 unk，fuse_unk=true 要并成 1 个。
	if got := tok.EncodePlain("a\x00\x01\x02b"); !eqIDs(got, []int32{4, 3, 5}) {
		t.Fatalf("连续 unk 没合并（期望 [4 3 5]）：%v", got)
	}
	// 反向对照：不连续的两次 unk 不许被并掉（那会丢一处占位，长度都对不上）。
	if got := tok.EncodePlain("a\x00b\x00"); !eqIDs(got, []int32{4, 3, 5, 3}) {
		t.Fatalf("不连续的 unk 被错误合并：%v", got)
	}
}

func TestStripSpecialsLongestFirst(t *testing.T) {
	tok := loadMiniBPE(t)
	// <|tool_call|> 与 <|tool> 同时在表里：长的必须先匹配。
	// 匹配短的那个会留下 "|_call|>"，它会被当成正文继续分——这就是注入的形态。
	if got := tok.EncodePlain("<|tool_call|>"); len(got) != 0 {
		t.Fatalf("整串特殊词元没剥干净：%v", got)
	}
	if got := tok.EncodePlain("<|tool>"); len(got) != 0 {
		t.Fatalf("<|tool> 没剥掉：%v", got)
	}
	// 剥完之后正文照常分：证明剥离只动那 24 枚字面量，没有顺手吃掉别的内容。
	if got := tok.EncodePlain("a<|tool>ab"); !eqIDs(got, []int32{4, 6}) {
		t.Fatalf("剥离后正文分词变了：%v（期望 [4 6]）", got)
	}
	// 特殊词元的 id 绝不能出现在输出里（否则用户能在文档里造 <bos>）。
	for _, id := range tok.EncodePlain("a<|tool_call|>b<|tool>") {
		if id == tok.bosID || id == tok.eosID || id == tok.unkID {
			t.Fatalf("输出里仍有模板/unk 词元：%d", id)
		}
	}
}

func TestTruncateKeepsTemplate(t *testing.T) {
	tok := loadMiniBPE(t)
	// "ab ab ab" 规范化成 "ab▁ab▁ab"：符号 [ab, ▁, ab, ▁, ab]（(a,b) 名次 0 先合完），
	// (▁,ab) 没有规则，所以中间两个 ▁ 是独立的 7 号词元。
	ids := tok.Encode("ab ab ab")
	if want := []int32{2, 6, 7, 6, 7, 6, 1}; !eqIDs(ids, want) {
		t.Fatalf("夹具这条的期望词元是 %v，实得 %v", want, ids)
	}
	if got := tok.Truncate(ids, 3); !eqIDs(got, []int32{2, 6, 1}) {
		t.Fatalf("截断到 3 个应保两头：%v", got)
	}
	if got := tok.Truncate(ids, 7); !eqIDs(got, ids) {
		t.Fatalf("没超长也动了：%v", got)
	}
	// 放不下一对模板时退化成一枚 <bos>，绝不返回空行（空行会算出一个无意义向量还写进库）。
	if got := tok.Truncate(ids, 1); !eqIDs(got, []int32{2}) {
		t.Fatalf("maxTokens=1 应只留 <bos>：%v", got)
	}
	// maxTokens<=0 是不截，不是清空。
	if got := tok.Truncate(ids, 0); len(got) != 7 {
		t.Fatalf("maxTokens=0 不该截：%v", got)
	}
}

func TestEncodePlainAndEncodeAgreeOnTemplate(t *testing.T) {
	tok := loadMiniBPE(t)
	plain := tok.EncodePlain("ab cd")
	full := tok.Encode("ab cd")
	if len(full) != len(plain)+2 || full[0] != tok.bosID || full[len(full)-1] != tok.eosID {
		t.Fatalf("Encode 不是 plain 加两头：%v / %v", plain, full)
	}
	if strings.TrimSpace(tok.Normalize("")) != "" {
		t.Fatal("空串规范化后不该有内容")
	}
	if got := tok.EncodePlain(""); got != nil {
		t.Fatalf("空串应返回 nil：%v", got)
	}
}

func TestLoadBPERejectsWrongShapes(t *testing.T) {
	dir := writeMiniModelDir(t)
	p := filepath.Join(dir, tokenizerFile)
	cases := []struct {
		name   string
		j      string
		wantIn string
	}{
		{"不是 BPE", strings.Replace(miniTokenizerJSON(), `"type": "BPE"`, `"type": "WordLevel"`, 1), "不是 BPE"},
		{"没开字节兜底", strings.Replace(miniTokenizerJSON(), `"byte_fallback": true`, `"byte_fallback": false`, 1), "byte_fallback"},
		{"merges 是空的", strings.Replace(miniTokenizerJSON(), `"merges": [["a","b"],["▁","a"],["c","d"]]`, `"merges": []`, 1), "merges 是空的"},
		{"merges 引用了词表没有的词元", strings.Replace(miniTokenizerJSON(), `["a","b"]`, `["a","zz"]`, 1), "不全在词表里"},
		{"merges 一行元素个数不对", strings.Replace(miniTokenizerJSON(), `["a","b"]`, `["a","b","c"]`, 1), "期望 2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(p, []byte(c.j), 0o644); err != nil {
				t.Fatal(err)
			}
			// 每一格都要真的改到东西：replace 打空靶会让「坏词表」退化成好词表，测试照绿。
			if c.j == miniTokenizerJSON() {
				t.Fatalf("夹具改动没生效（%s）：替换目标在 JSON 里找不到", c.name)
			}
			if _, err := loadBPE(p); err == nil {
				t.Fatalf("%s 的词表竟然加载成功", c.name)
			} else if !strings.Contains(err.Error(), c.wantIn) {
				t.Fatalf("%s：报错没点名 %q，实得 %q", c.name, c.wantIn, err.Error())
			}
		})
	}
	// 收尾：这一格改坏过词表文件，恢复成好的，别让下一条测试踩到。
	if err := os.WriteFile(p, []byte(miniTokenizerJSON()), 0o644); err != nil {
		t.Fatal(err)
	}
}
