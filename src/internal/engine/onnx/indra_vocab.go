//go:build cgo

// Indra 的字表侧：meta.json 里那四套 vocab 的读取，以及 Vocab.decode 的逐条口径。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/vocab.py:159-246 与 pipeline.py:324-338。
//
// 这一层的坑不在公式，在**Unicode 口径**：Python 的 len/索引按码位、isalpha 按 Unicode 字母属性、
// normalize("NFC") 由 UAX #15 定，而 Go 的 len 按字节、utf8.RuneCountInString 才按码位。
// 所以每条都照 Python 的语义选 Go 的对应物，判据是 scratch/indra/goldens/vocab_decode.jsonl
// （由真 Vocab.decode 生成的 957 行差分账，期望值一个都没手写）。

package onnx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// indraJamoHead 是谚文字母「ᄀ」（U+1100）。源:164 就拿「字表里有没有它」判这套表是不是按 jamo 读韩文，
// 实测四套字表里只有 vocab_cjk 有（那一套的识别输出是拆开的字母，要靠 NFC 合成回音节）。
const indraJamoHead = "\u1100"

// indraBlankClass 是 CTC 空白类的下标（源:vocab.py:3 那句「Class 0 is the CTC blank」，
// 也是 from_json 只肯认的 blank 值，源:244-245）。
const indraBlankClass = 0

// indraVocab 是一套字表：识别类的下标 i 指向 chars[i-1]，下标 0 是空白、不进文本。
type indraVocab struct {
	// chars 是 token 表：一枚字符，或数学里的一个 LaTeX 命令（"\frac"）。
	chars []string
	// hasCommands 是「表里有长度 >1 的 token」，源:163。取值：base 为真（1697 枚里有 187 枚命令），
	// cjk/world/rtl 三套为假——那三套走源:228 的纯 join，不补空格。
	hasCommands bool
	// jamo 是「表里有 ᄀ 这一枚」，源:164。真时解码整串要过 NFC（只 vocab_cjk 命中）。
	jamo bool
}

// indraNewVocab 按源:160-164 那四行建出两套派生标志。
// has_commands 用「任一 token 的码位数 >1」，jamo 用「任一 token 等于 U+1100」（Python 是查 index 的键集）。
func indraNewVocab(chars []string) indraVocab {
	v := indraVocab{chars: chars}
	for _, c := range chars {
		if utf8.RuneCountInString(c) > 1 {
			v.hasCommands = true
		}
		if c == indraJamoHead {
			v.jamo = true
		}
	}
	return v
}

// indraDecode 把折叠后的识别类下标序列拼成文本（源:vocab.py:223-236）。
//
// 四条口径按源里的先后排：
//   - 先滤下标：只收 0 < i <= len(chars)（源:224）；空白 0 与越界的数一律丢；
//   - jamo 那支：整串连起来再过 NFC，把拆开的谚文字母合成音节（源:225-226）；
//   - 没有命令 token 的表：纯 join，不补任何空格（源:228）；
//   - 有命令的表：一枚命令后面紧跟字母时要补一个空格，否则 "\alpha"+"x" 读回来就成了 "\alphax"（源:232-235）。
//     补空格的判定是「码位数 >2 且首枚是反斜杠且去掉首枚全是字母」，而下一枚要「首字符是字母」；
//     下一枚缺席（收尾）时 Python 拿 "" 比，isalpha() 为假 ⇒ 收尾的命令不补。
func (v indraVocab) indraDecode(ids []int64) string {
	toks := make([]string, 0, len(ids))
	for _, i := range ids {
		if i > indraBlankClass && i <= int64(len(v.chars)) {
			toks = append(toks, v.chars[i-1])
		}
	}
	if v.jamo {
		return indraNFC(strings.Join(toks, ""))
	}
	if !v.hasCommands {
		return strings.Join(toks, "")
	}
	var sb strings.Builder
	for k, t := range toks {
		sb.WriteString(t)
		nxt := ""
		if k+1 < len(toks) {
			nxt = toks[k+1]
		}
		if utf8.RuneCountInString(t) > 2 && t[0] == '\\' && indraIsAlphaAll(t[1:]) && indraFirstRuneIsAlpha(nxt) {
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

// indraGraphemeJoiner 是 U+034F「组合字形连接符」。x/text 的 NFC 按 UAX #15 的 Stream-Safe
// 处理，在连着 30 枚以上的「非起音」之后硬插一枚它（composition.go:91 那句
// 「GraphemeJoiner is inserted after maxNonStarters non-starter runes」，谚文字母 V/T 被算作非起音），
// 而被移植的那一侧 CPython 的 unicodedata.normalize 不插（实测 40/100 枚连排谚文字母：两边都原样保留、
// 输出里没有一枚 U+034F）。所以插进来的那枚要摘掉，否则谚文长串会比参考实现多出一枚隐形字符。
//
// 触发要 30 枚以上的连排「非起音」，而 14 页 291 枚真实读法里连排谚文字母最长只有 21 枚 ⇒ 流水线的判据
// 永远看不见这条差异，只有字表合成账（cjk 的 11,749 枚顺序铺满与 161 枚连排那两行）杀得掉——台账 V4/V5。
const indraGraphemeJoiner = "\u034F"

// indraNFC 是源:vocab.py:226 那句 normalize("NFC", "".join(tokens))。
//
// 摘 U+034F 是安全的：四套出厂字表没有任何一枚 token 含它（TestIndraVocabDecodeGolden 里有一条前提
// 校验钉着），所以解码结果的输入里不可能有它，输出里出现的那一枚只可能是插进来的。
// 被移植的那一侧 CPython 的 unicodedata.normalize 从不插入（实测 40 枚与 100 枚连排的谚文字母：
// 两边都原样保留、输出里零枚 U+034F），所以摘掉才回到参考实现的形状。
func indraNFC(s string) string {
	return strings.ReplaceAll(norm.NFC.String(s), indraGraphemeJoiner, "")
}

// indraIsAlphaAll 是 Python 的 str.isalpha()：非空，且每一枚码位都是 Unicode 字母（源:vocab.py:234）。
// 用 unicode.IsLetter 对上了本仓字表里所有命令 token（全是 ASCII 字母尾巴）；
// 数字、罗马数字那类「非 L 族」的字符两边都判假。
func indraIsAlphaAll(s string) bool {
	runeN := 0
	for _, r := range s {
		runeN++
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return runeN > 0
}

// indraFirstRuneIsAlpha 是源:234 那句 nxt[:1].isalpha()：只看下一枚 token 的**第一枚码位**，
// 空串（下一枚缺席）两边都判假。
func indraFirstRuneIsAlpha(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(r)
}

// indraGroupVocab 是一套分组字表与它的组名（组名就是 rec_<组>.onnx 里那个 <组>）。
type indraGroupVocab struct {
	Name  string
	Vocab indraVocab
}

// indraMeta 是 meta.json 里识别这一侧要用的几项（源:pipeline.py:324-352 读的就是这些键）。
type indraMeta struct {
	// DetLongSide 是 det 那一步把长边重采样到的像素数（源:347，实测出厂 1024）。
	DetLongSide int
	// RecHeight 是单行带的高（源:348，实测 32）。
	RecHeight int
	// RecWindow 是基识别器读的窗口行数（源:351，meta.get 缺省 1，实测 3）。
	RecWindow int
	// ScriptGroups 是 script.onnx 的类别顺序（源:330，meta 没写就用 GROUPS 那四档）。
	ScriptGroups []string
	// Base 是 rec.onnx 的字表（meta 的 "vocab"）。
	Base indraVocab
	// Groups 是各分组识别器的字表，**顺序就是 meta.json 里 vocab_<组> 这几个键出现的顺序**。
	// 这个顺序有后果：recognize 按它逐组读同一枚行框、只留置信度更高的那条读法（源:509-512），
	// 两边置信度恰好相等时留下的是先读的那组——所以不能解进 map 再遍历。
	// 源里还有一道「rec_<组>.onnx 在盘上才收」的过滤（pipeline.py:332），那道过滤归调用侧。
	Groups []indraGroupVocab
}

// indraDefaultScriptGroups 是源:pipeline.py:86 的 GROUPS（meta.json 没写 script_groups 时用它）。
var indraDefaultScriptGroups = []string{"base", "cjk", "rtl", "other"}

// indraParseMeta 解 meta.json，保住 vocab_<组> 的键序（源:pipeline.py:331 那句 for k in meta 就是这个序）。
//
// 逐键 switch，没认出来的键（lm_params 之类）整块跳过：识别侧不读它们。
func indraParseMeta(b []byte) (indraMeta, error) {
	m := indraMeta{}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return m, fmt.Errorf("读 meta.json： %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return m, fmt.Errorf("读 meta.json：顶层不是对象")
	}
	sawBase := false
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return m, fmt.Errorf("读 meta.json 的键名： %w", err)
		}
		key, ok := kt.(string)
		if !ok {
			return m, fmt.Errorf("读 meta.json：键名不是字符串")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return m, fmt.Errorf("读 meta.json 的 %s： %w", key, err)
		}
		switch {
		case key == "vocab":
			v, err := indraParseVocabJSON(raw)
			if err != nil {
				return m, err
			}
			m.Base, sawBase = v, true
		case strings.HasPrefix(key, "vocab_"):
			v, err := indraParseVocabJSON(raw)
			if err != nil {
				return m, err
			}
			m.Groups = append(m.Groups, indraGroupVocab{Name: key[len("vocab_"):], Vocab: v})
		case key == "script_groups":
			if err := json.Unmarshal(raw, &m.ScriptGroups); err != nil {
				return m, fmt.Errorf("meta.json 的 script_groups 不是字符串列表： %w", err)
			}
		case key == "det_long_side":
			if err := json.Unmarshal(raw, &m.DetLongSide); err != nil {
				return m, fmt.Errorf("meta.json 的 det_long_side 不是整数： %w", err)
			}
		case key == "rec_height":
			if err := json.Unmarshal(raw, &m.RecHeight); err != nil {
				return m, fmt.Errorf("meta.json 的 rec_height 不是整数： %w", err)
			}
		case key == "rec_window":
			if err := json.Unmarshal(raw, &m.RecWindow); err != nil {
				return m, fmt.Errorf("meta.json 的 rec_window 不是整数： %w", err)
			}
		}
	}
	if !sawBase {
		return m, fmt.Errorf("meta.json 里没有 vocab")
	}
	if m.RecWindow == 0 {
		// 源:351 是 meta.get("rec_window", 1)：没这个键就按单行窗口读。
		m.RecWindow = 1
	}
	if len(m.ScriptGroups) == 0 {
		m.ScriptGroups = indraDefaultScriptGroups
	}
	return m, nil
}

// indraParseVocabJSON 解「字符串里再套一层 JSON」的那枚字表（meta.json 把 vocab 存成字符串，源:325）。
// blank 只认 0（源:244-245 那句 raise），chars 缺席算坏文件。
func indraParseVocabJSON(raw json.RawMessage) (indraVocab, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return indraVocab{}, fmt.Errorf("meta.json 的字表不是字符串： %w", err)
	}
	var d struct {
		Blank *int     `json:"blank"`
		Chars []string `json:"chars"`
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil {
		return indraVocab{}, fmt.Errorf("解字表里那层 JSON： %w", err)
	}
	if d.Blank != nil && *d.Blank != indraBlankClass {
		return indraVocab{}, fmt.Errorf("只支持 blank=%d 的字表，meta 里写的是 %d", indraBlankClass, *d.Blank)
	}
	if d.Chars == nil {
		return indraVocab{}, fmt.Errorf("字表里没有 chars")
	}
	return indraNewVocab(d.Chars), nil
}
