package gemma

// 纯 Go 的 byte-level BPE 分词器，直接吃 HF 的 tokenizer.json。
//
// 为什么不引第三方分词库：能选的那几个都要么拖进 CGO/Python 运行时，要么自己另装一份词表，
// 而 tokenizer.json 已经带着我们要的全部事实（262144 词元 + 514906 条合并规则 + 24 枚特殊词元）。
// 自己实现换来的第二件事是：**这份实现能被逐 id 与 Rust tokenizers 对拍**（见 A1 金标准测试），
// 引库反而没有可对拍的边界。
//
// 实现前在这份 tokenizer.json 上逐条量过的事实（任何一条被破坏，对拍就会红，改代码前先重测）：
//   1. 初始符号是**码点**而不是字节（GPT-2 那套 pre-computed byte→unicode 映射在这里不存在），
//      且没有 continuing_subword_prefix / end_of_word_suffix，所以词首空格唯一地来自 normalizer
//      的 Replace(" "→"▁")。
//   2. 合并规则闭合：每条规则的 a、b 与拼接结果 a+b **全部**都在 vocab 里（实测 0 例外）。
//      于是「符号就是词元 id」这一简化成立，合并表可以按 id 对索引，不必持有字符串词表。
//   3. 没有任何一条合并规则的操作数是 <0xNN> 字节词元。于是一个不在词表里的码点，
//      在「分完就展开成字节词元」与 HF 的「合完再展开」两种顺序下结果相同——
//      它从不参与合并，提前展开不会丢任何一次合并机会。
//   4. <0xNN> 用**大写**十六进制，且 0x00–0x0F 这 16 枚不在词表里：那批控制字节只能落 <unk>，
//      配合 fuse_unk=true 把连续 unk 并成一枚。少了这一步，一段带 \x00 的文本会多出 15 个 unk。
//   5. pre_tokenizer 是 Split(" ", MergedWithPrevious)，而 normalizer 已经把全文的空格换成 ▁，
//      所以它压根切不出第二块——整段文本就是一个预词元，跨词合并因此是允许的（照 HF 语义办）。
//   6. fuse_unk=true 只在「码点不在词表 **且** 它的某个 UTF-8 字节是控制字节」时才可达；
//      byte_fallback=true 让其它情形一律走字节词元，永远落不到 unk。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

// bpe 加载好的分词器。
type bpe struct {
	// merges 合并表：键是 (a<<32)|b 两个词元 id，值含合并后的 id 与它在规则表里的名次。
	// 名次小者优先——BPE 的选择由名次决定，不是由「先出现者」决定，所以必须存名次。
	merges map[uint64]mergeEntry
	// runeToID 单码点词元（初始符号查这张表；不在表里的码点走字节兜底）。
	runeToID map[rune]int32
	// byteIDs 0x00–0xFF 每个字节对应的 <0xNN> 词元 id；-1 = 词表没有这枚（0x00–0x0F）。
	byteIDs [256]int32
	// specials 24 枚 added_tokens 的字面量，按长度**降序**排列（见 stripSpecials）。
	specials []string
	unkID    int32
	bosID    int32
	eosID    int32
	// fuseUnk 复刻 model.fuse_unk：true 时连续 <unk> 并成一枚。按文件里的声明走而不是写死，
	// 换一份导出如果把该标志改了，行为跟着变，而不是悄悄多算或少算 unk。
	fuseUnk  bool
	vocabLen int
	mergesN  int
}

type mergeEntry struct {
	merged int32
	rank   int32
}

// tokenizerFileJSON tokenizer.json 的结构，只声明用得上的字段。
//
// model.merges 收成 json.RawMessage 而不是 [][]string：514906 行、每行两个字符串，
// 直接反序列化要按百万次分配小切片（实测内存峰值翻一倍），而我们要的只是把它们
// 一行一行折进合并表。流式读那一段原始字节即可，一趟就完成、不留中间产物。
type tokenizerFileJSON struct {
	AddedTokens []struct {
		ID      int32  `json:"id"`
		Content string `json:"content"`
		Special bool   `json:"special"`
	} `json:"added_tokens"`
	Model struct {
		Type         string           `json:"type"`
		UnkToken     string           `json:"unk_token"`
		ByteFallback bool             `json:"byte_fallback"`
		FuseUnk      bool             `json:"fuse_unk"`
		Vocab        map[string]int32 `json:"vocab"`
		Merges       json.RawMessage  `json:"merges"`
	} `json:"model"`
	Normalizer    json.RawMessage `json:"normalizer"`
	PreTokenizer  json.RawMessage `json:"pre_tokenizer"`
	PostProcessor json.RawMessage `json:"post_processor"`
}

// loadBPE 读 tokenizer.json 并建好三张表。
func loadBPE(path string) (*bpe, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读分词器失败: %s（%v）", path, err)
	}
	var f tokenizerFileJSON
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析分词器 JSON 失败: %s（%v）", path, err)
	}
	if f.Model.Type != "BPE" {
		return nil, fmt.Errorf("分词器类型不是 BPE 而是 %q，本实现只支持 byte-level BPE", f.Model.Type)
	}
	if !f.Model.ByteFallback {
		return nil, fmt.Errorf("分词器未开 byte_fallback：不在词表里的字符会一律落成 <unk>，中文文档会被吞掉")
	}
	t := &bpe{vocabLen: len(f.Model.Vocab), unkID: -1, bosID: -1, eosID: -1, fuseUnk: f.Model.FuseUnk}
	for i := range t.byteIDs {
		t.byteIDs[i] = -1
	}

	t.runeToID = make(map[rune]int32, len(f.Model.Vocab))
	for tok, id := range f.Model.Vocab {
		if r, n := utf8.DecodeRuneInString(tok); n == len(tok) && r != utf8.RuneError && len(tok) > 0 {
			t.runeToID[r] = id
		}
		if len(tok) == 6 && strings.HasPrefix(tok, "<0x") && tok[5] == '>' {
			if b, ok := hexByte(tok[3], tok[4]); ok && b < 256 {
				t.byteIDs[b] = id
			}
		}
	}
	if id, ok := f.Model.Vocab[f.Model.UnkToken]; ok {
		t.unkID = id
	}
	if t.unkID < 0 {
		return nil, fmt.Errorf("词表里找不到 unk_token %q", f.Model.UnkToken)
	}

	// 特殊词元字面量：全部按长度降序排，stripSpecials 靠这个顺序做到「长的优先」。
	// 必须长的优先：<|image|> 与 <|image> 同时在表里，先匹配短的会把前者劈成 <|image> + |>，
	// 剩下的 "|>" 又被当成正文嵌进提示词里。
	for _, a := range f.AddedTokens {
		if a.Special {
			t.specials = append(t.specials, a.Content)
		}
		switch a.Content {
		case "<bos>":
			t.bosID = a.ID
		case "<eos>":
			t.eosID = a.ID
		}
	}
	sort.Slice(t.specials, func(i, j int) bool { return len(t.specials[i]) > len(t.specials[j]) })
	if t.bosID < 0 || t.eosID < 0 {
		return nil, fmt.Errorf("added_tokens 里缺 <bos> 或 <eos>，无法复刻模板 %s", path)
	}

	if err := t.loadMerges(f.Model.Merges, f.Model.Vocab); err != nil {
		return nil, err
	}
	// 建完表就把整份词表放手：只保留 rune→id 与合并表，26 万条字符串不再常驻内存。
	return t, nil
}

// loadMerges 把 merges 数组折成 (id对 → 合并结果+名次) 的表。
//
// 名次取它在数组里的下标，这是 BPE 的排序键；一行都不许跳过之外还要求 a、b、a+b 三者在词表里
// 都能查到（实测全表成立），查不到就报错而不是默默丢——丢一条规则的症状是「某几个词分不出来」，
// 而对拍测试正好只在那几个词上红，很难猜回去。
func (t *bpe) loadMerges(raw json.RawMessage, vocab map[string]int32) error {
	t.merges = make(map[uint64]mergeEntry, len(raw)/24+1)
	dec := json.NewDecoder(bytes.NewReader(raw))
	first, err := dec.Token()
	if err != nil {
		return fmt.Errorf("读 merges 失败: %w", err)
	}
	if dl, _ := first.(json.Delim); dl != '[' {
		return fmt.Errorf("merges 不是数组")
	}
	rank := int32(0)
	for dec.More() {
		var row []string
		if err := dec.Decode(&row); err != nil {
			return fmt.Errorf("读 merges 第 %d 行失败: %w", rank, err)
		}
		if len(row) != 2 {
			return fmt.Errorf("merges 第 %d 行有 %d 个元素，期望 2", rank, len(row))
		}
		a, okA := vocab[row[0]]
		b, okB := vocab[row[1]]
		m, okM := vocab[row[0]+row[1]]
		if !okA || !okB || !okM {
			return fmt.Errorf("merges 第 %d 行 (%q,%q) 的词元不全在词表里：a=%v b=%v ab=%v",
				rank, row[0], row[1], okA, okB, okM)
		}
		key := pairKey(a, b)
		if _, dup := t.merges[key]; !dup {
			t.merges[key] = mergeEntry{merged: m, rank: rank}
		}
		rank++
	}
	if rank == 0 {
		return fmt.Errorf("merges 是空的，分词器无法合并任何词元")
	}
	t.mergesN = int(rank)
	return nil
}

func pairKey(a, b int32) uint64 { return uint64(uint32(a))<<32 | uint64(uint32(b)) }

// hexByte 解析两枚大写/小写十六进制字符（<0xNN> 里的 NN）。
func hexByte(hi, lo byte) (int, bool) {
	a, ok1 := hexVal(hi)
	b, ok2 := hexVal(lo)
	if !ok1 || !ok2 {
		return 0, false
	}
	return a<<4 | b, true
}

func hexVal(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	}
	return 0, false
}

// Normalize 复刻 normalizer：把每个半角空格换成 ▁。
//
// 只做这一件事是刻意的：tokenizer.json 里的 normalizer 就是一个 Replace(" "→"▁")，
// 没有 NFD、没有小写化、没有去控制字符。多做任何一步都会让向量偏离模型见过的分布，
// 少做一步则词首没有 ▁。
func (t *bpe) Normalize(text string) string {
	return strings.ReplaceAll(text, " ", "▁")
}

// Encode 文本 → 词元 id（含 <bos>/<eos> 模板，不含任何截断）。
//
// 入库侧与查询侧的**前缀由调用方加**（见 queryPrefix / passagePrefix），这里只管分词本身，
// 于是「前缀有没有真的加」是一条能单独证伪的边界，而不是藏在分词器里。
func (t *bpe) Encode(text string) []int32 {
	ids := t.EncodePlain(text)
	out := make([]int32, 0, len(ids)+2)
	out = append(out, t.bosID)
	out = append(out, ids...)
	out = append(out, t.eosID)
	return out
}

// EncodePlain 文本 → 词元 id，不加模板词元（A1 对拍走这一条，与 tokenizers 的
// add_special_tokens=False 同一口径）。
func (t *bpe) EncodePlain(text string) []int32 {
	s := t.Normalize(t.stripSpecials(text))
	if s == "" {
		return nil
	}
	syms := t.initialSymbols(s)
	syms = t.applyMerges(syms)
	// fuse_unk：把连续 <unk> 并成一枚（HF 的同名标志，取自文件而不是写死）。
	if t.fuseUnk && len(syms) > 1 {
		out := syms[:0]
		prevUnk := false
		for _, id := range syms {
			if id == t.unkID {
				if prevUnk {
					continue
				}
				prevUnk = true
			} else {
				prevUnk = false
			}
			out = append(out, id)
		}
		syms = out
	}
	return syms
}

// stripSpecials 去掉用户文本里的特殊词元字面量。
//
// 这是安全边界而不是清洗偏好：模型侧把 <bos>/<|tool>/… 当真实词元，用户若在提问或入库文档里
// 写下 "<|tool_call|>"，不剥掉就等于让他往提示词里注入一条指令。
// 代价说清楚：正文里真含这些字面量时（例如讨论这套模型的文件）会丢那几个字符串的语义，
// 24 枚字面量都是这套模板的控制串，正常语料里出现它们的概率远低于被拿来注入的概率。
func (t *bpe) stripSpecials(text string) string {
	for _, sp := range t.specials {
		if strings.Contains(text, sp) {
			text = strings.ReplaceAll(text, sp, "")
		}
	}
	return text
}

// initialSymbols 把规范化后的文本切成初始符号（逐码点查词元 id，查不到就按 UTF-8 字节兜底）。
func (t *bpe) initialSymbols(s string) []int32 {
	out := make([]int32, 0, len(s))
	for _, r := range s {
		if id, ok := t.runeToID[r]; ok {
			out = append(out, id)
			continue
		}
		var buf [4]byte
		n := utf8.EncodeRune(buf[:], r)
		for _, b := range buf[:n] {
			if id := t.byteIDs[b]; id >= 0 {
				out = append(out, id)
			} else {
				// 词表没这枚字节词元（0x00–0x0F）：落成 unk，交由 fuse_unk 合并。
				out = append(out, t.unkID)
			}
		}
	}
	return out
}

// applyMerges 反复找名次最小的相邻词元对并合并，直到没有可合并的对。
//
// 每一轮把该对的**全部**出现一次合完（GPT-2/HF 的经典做法），于是相邻两对共用一个符号时
// （a b 与 b c 都可合并）由名次决定谁先动——与 HF 的优先队列在这一点上等价，
// 因为合并新形成的对的名称次一定不小于当前对（BPE 训练顺序保证）。
func (t *bpe) applyMerges(syms []int32) []int32 {
	if len(syms) < 2 {
		return syms
	}
	for {
		bestKey := uint64(0)
		bestRank := int32(-1)
		for i := 0; i+1 < len(syms); i++ {
			key := pairKey(syms[i], syms[i+1])
			e, ok := t.merges[key]
			if !ok {
				continue
			}
			if bestRank < 0 || e.rank < bestRank {
				bestRank, bestKey = e.rank, key
			}
		}
		if bestRank < 0 {
			return syms
		}
		merged := t.merges[bestKey].merged
		next := make([]int32, 0, len(syms))
		for i := 0; i < len(syms); {
			if i+1 < len(syms) && pairKey(syms[i], syms[i+1]) == bestKey {
				next = append(next, merged)
				i += 2
				continue
			}
			next = append(next, syms[i])
			i++
		}
		syms = next
		if len(syms) < 2 {
			return syms
		}
	}
}

// Truncate 把词元 id 裁到 maxTokens 以内，保住模板的两端（<bos> 与 <eos>）。
//
// 为什么保尾而不是只砍尾部文本：<eos> 是模型判定句子边界的词元，砍掉它会让最后一块的
// 向量整体变味，而那恰好是用户最可能在意的长文档末段。maxTokens<=0 时不截。
func (t *bpe) Truncate(ids []int32, maxTokens int) []int32 {
	if maxTokens <= 0 || len(ids) <= maxTokens {
		return ids
	}
	if maxTokens < 2 {
		// 连模板都放不下：退化成只留 <bos>，好过返回空张量（空张量会让模型吐出一个无意义向量）。
		return ids[:1]
	}
	keep := maxTokens - 2
	out := make([]int32, 0, maxTokens)
	out = append(out, ids[0])
	out = append(out, ids[1:1+keep]...)
	out = append(out, ids[len(ids)-1])
	return out
}
