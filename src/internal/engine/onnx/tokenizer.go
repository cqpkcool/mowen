//go:build cgo

package onnx

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// vocab 是词表：token 文本 → id。
type vocab struct {
	m    map[string]int
	unk  int
	cls  int
	sep  int
}

// loadVocab 从 vocab.txt（每行一个 token）加载 BERT 风格词表。
func loadVocab(path string) (*vocab, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开词表失败: %w", err)
	}
	defer f.Close()

	m := make(map[string]int)
	var cls, sep, unk int
	idx := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		tok := strings.TrimRight(sc.Text(), "\r")
		if tok == "" {
			continue
		}
		m[tok] = idx
		switch tok {
		case "[CLS]":
			cls = idx
		case "[SEP]":
			sep = idx
		case "[UNK]":
			unk = idx
		}
		idx++
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, fmt.Errorf("词表为空: %s", path)
	}
	return &vocab{m: m, unk: unk, cls: cls, sep: sep}, nil
}

// tokenize 对单段文本做 WordPiece 编码（含 CJK 按字切分）。
func (v *vocab) tokenize(text string) []int {
	words := splitWords(text)
	var out []int
	for _, w := range words {
		// CJK 字符直接按单字处理，更贴近 bge 中文行为
		if isCJK(w) {
			for _, r := range w {
				out = append(out, v.piece(string(r))...)
			}
			continue
		}
		out = append(out, v.wordPiece(w)...)
	}
	return out
}

// splitWords 按空白与基础标点粗切分。
func splitWords(text string) []string {
	fields := strings.Fields(text)
	var out []string
	for _, f := range fields {
		out = append(out, splitPunct(f)...)
	}
	return out
}

func splitPunct(s string) []string {
	var out []string
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if isPunct(r) {
			flush()
			out = append(out, string(r))
		} else {
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// wordPiece 对英文/混合词做最长匹配子词切分（续接子词加 "##" 前缀）。
func (v *vocab) wordPiece(word string) []int {
	if id, ok := v.m[word]; ok {
		return []int{id}
	}
	var sub []string
	runes := []rune(word)
	start := 0
	for start < len(runes) {
		end := len(runes)
		added := false
		for end > start {
			substr := string(runes[start:end])
			if start > 0 {
				substr = "##" + substr
			}
			if id, ok := v.m[substr]; ok {
				sub = append(sub, substr)
				_ = id
				start = end
				added = true
				break
			}
			end--
		}
		if !added {
			sub = append(sub, "[UNK]")
			start = len(runes)
		}
	}
	out := make([]int, 0, len(sub))
	for _, s := range sub {
		if id, ok := v.m[s]; ok {
			out = append(out, id)
		} else {
			out = append(out, v.unk)
		}
	}
	return out
}

// piece 单字查表，未登录回退 [UNK]。
func (v *vocab) piece(s string) []int {
	if id, ok := v.m[s]; ok {
		return []int{id}
	}
	return []int{v.unk}
}

func isCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func isPunct(r rune) bool {
	switch r {
	case '.', ',', '!', '?', ';', ':', '"', '\'', '(', ')', '（', '）', '，', '。', '！', '？', '；', '：', '、', '“', '”':
		return true
	}
	return false
}

// encode 把文本编码为 input_ids / attention_mask / token_type_ids（含 [CLS]…[SEP]）。
func (v *vocab) encode(text string, maxLen int) ([]int64, []int64, []int64) {
	ids := []int{v.cls}
	ids = append(ids, v.tokenize(text)...)
	ids = append(ids, v.sep)
	if len(ids) > maxLen {
		ids = append([]int{v.cls}, ids[1:maxLen-1]...)
		ids = append(ids, v.sep)
	}
	n := len(ids)
	inputIDs := make([]int64, n)
	mask := make([]int64, n)
	ttype := make([]int64, n)
	for i, id := range ids {
		inputIDs[i] = int64(id)
		mask[i] = 1
	}
	return inputIDs, mask, ttype
}
