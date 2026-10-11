package gemma

// 一份手搓的最小 BPE 词表，只给行为测试用（A1 对拍走的是真词表，不是这一份）。
//
// 为什么要在没有 174MB 模型的机器上也能测分词：合并名次、字节兜底、fuse_unk、
// 特殊词元剥离这四条规则各自都要有一个「真的走到它」的输入，
// 而拿真词表测它们的结果是——每条规则都在，但没几条被单独证过。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// miniTokenizerJSON 写成 tokenizer.json 的形状（字段名与真文件一致，加载路径同一条）。
//
// 词表（刻意做成单码点词元，符合真文件的那条性质）：
//
//	<pad>0 <eos>1 <bos>2 <unk>3 a4 b5 ab6 "▁"7 "▁a"8 c9 d10 cd11 <0xE4>20 <0xB8>21 <0xAD>22 <0x0A>23
//
// 合并规则按名次：rank0 ("a","b")→ab，rank1 ("▁","a")→▁a，rank2 ("c","d")→cd。
// 名次顺序是这份夹具里最要紧的东西：真词表的 rank0 未必是 (a,b)，但**谁先合**这件事
// 只由名次决定，所以夹具里把两条规则摆成相邻候选才测得到选择逻辑（见 TestApplyMergesRankOrder）。
func miniTokenizerJSON() string {
	return `{
 "added_tokens": [
  {"id":0,"content":"<pad>","special":true},
  {"id":1,"content":"<eos>","special":true},
  {"id":2,"content":"<bos>","special":true},
  {"id":3,"content":"<unk>","special":true},
  {"id":40,"content":"<|tool_call|>","special":true},
  {"id":41,"content":"<|tool>","special":true}
 ],
 "normalizer": {"type":"Replace","pattern":{"String":" "},"replacement":"▁"},
 "pre_tokenizer": {"type":"Split","pattern":{"Type":"String","String":" "},"behavior":"Isolated"},
 "post_processor": {"type":"TemplateProcessing","special_tokens":{"<s>":"<bos>","</s>":"<eos>"},"single":["<s>","A","</s>"]},
 "model": {
  "type": "BPE",
  "unk_token": "<unk>",
  "byte_fallback": true,
  "fuse_unk": true,
  "vocab": {
   "<pad>":0,"<eos>":1,"<bos>":2,"<unk>":3,"a":4,"b":5,"ab":6,"▁":7,"▁a":8,"c":9,"d":10,"cd":11,
   "<0xE4>":20,"<0xB8>":21,"<0xAD>":22,"<0x0A>":23
  },
  "merges": [["a","b"],["▁","a"],["c","d"]]
 }
}`
}

// writeMiniModelDir 造一个「三件套齐备」的目录：模型与权重是空壳，词表是上面那份。
//
// 空壳的图里不含 defaultModelFile+weightsFileSuffix 这串字节，于是 checkFiles 对外部权重
// 那条判据在这里走的是「自包含导出」分支——正好是它另一条分支的阴性对照。
func writeMiniModelDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), modelSubdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStubModel(t, dir)
	if err := os.WriteFile(filepath.Join(dir, defaultModelFile), []byte("fake onnx graph"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, tokenizerFile), []byte(miniTokenizerJSON()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadMiniBPE(t *testing.T) *bpe {
	t.Helper()
	tok, err := loadBPE(filepath.Join(writeMiniModelDir(t), tokenizerFile))
	if err != nil {
		t.Fatalf("加载夹具词表失败: %v", err)
	}
	return tok
}

// TestMiniFixtureIsWhatItClaims 先把夹具自己钉住：它必须真的编译成一张可用的表。
//
// 这一格存在的原因很实际：夹具改坏（比如 merges 里引用了词表没有的词元）会让 loadBPE 报错，
// 于是所有用它的测试一起红，看起来像实现坏了。先把「夹具本身可用」单列一格，归因才分得开。
func TestMiniFixtureIsWhatItClaims(t *testing.T) {
	tok := loadMiniBPE(t)
	if tok.vocabLen != 16 {
		t.Fatalf("夹具词表大小 %d，期望 16", tok.vocabLen)
	}
	if tok.mergesN != 3 {
		t.Fatalf("夹具合并规则 %d 条，期望 3", tok.mergesN)
	}
	if tok.bosID != 2 || tok.eosID != 1 || tok.unkID != 3 || padTokenID != 0 {
		t.Fatalf("夹具的模板词元编号不对：bos=%d eos=%d unk=%d pad=%d", tok.bosID, tok.eosID, tok.unkID, padTokenID)
	}
	if !tok.fuseUnk {
		t.Fatal("夹具声明了 fuse_unk=true，加载后却是 false（那是加载漏读，不是夹具的问题）")
	}
	// 特殊词元必须按长度降序：<|tool_call|> 排在 <|tool> 之前，否则后者会先劈开前者。
	if len(tok.specials) < 2 || tok.specials[0] != "<|tool_call|>" {
		t.Fatalf("特殊词元排序不对（长的必须在前）：%v", tok.specials)
	}
	// 词表里没 <0x00>：控制字节必须落 unk，这是 fuse_unk 那条路的入口。
	if tok.byteIDs[0x00] != -1 {
		t.Fatalf("夹具里 0x00 竟然有字节词元：%d", tok.byteIDs[0x00])
	}
	if tok.byteIDs[0x0A] != 23 {
		t.Fatalf("夹具里 0x0A 的字节词元编号不对：%d", tok.byteIDs[0x0A])
	}
	// 原始 JSON 能被标准库解析：形状写错的话 loadBPE 会先报错，但这条断言能点名是哪一段。
	var probe map[string]any
	if err := json.Unmarshal([]byte(miniTokenizerJSON()), &probe); err != nil {
		t.Fatalf("夹具 JSON 本身不合法: %v", err)
	}
}
