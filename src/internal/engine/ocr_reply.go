package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// 本文件是「视觉模型回的这一段话 → []TextBlock」的唯一解析处，两路远程 OCR
// （ModelOcr 与 ByokVisionOcr）共用，本地 PP-OCRv4 与桩不经过这里。

// ocrRawEchoRunes 报错消息里回显模型原文的字数上限。
// 300 字够看清「它回的到底是散文、还是另一种 schema」，又不会把整页识别结果灌进工具输出。
const ocrRawEchoRunes = 300

// ocrReplyEntry 模型回复里的一条候选元素。
//
// 两套键名各带一个别名（kind↔type、text↔content）：视觉模型对提示词里那份 schema 的
// 服从度很低，同一只模型两次回复可能用不同键名；只认一套就会把「它其实答对了」判成空结果。
type ocrReplyEntry struct {
	Kind    string `json:"kind"`
	Type    string `json:"type"`
	Text    string `json:"text"`
	Content string `json:"content"`
	Rect    struct {
		X, Y, W, H int
	} `json:"rect"`
	Confidence float32 `json:"confidence"`
}

// kindOf 这一条声明的类别：kind 优先，缺席回退 type。
func (e ocrReplyEntry) kindOf() string {
	if s := strings.TrimSpace(e.Kind); s != "" {
		return s
	}
	return strings.TrimSpace(e.Type)
}

// textOf 这一条的正文：text 优先，缺席回退 content。
func (e ocrReplyEntry) textOf() string {
	if e.Text != "" {
		return e.Text
	}
	return e.Content
}

// parseOcrReply 从模型回复里尽力提取文本块，并分开报出「有没有解析出数组」。
//
// parsedOK=false（回复压根不是 JSON 数组）与 parsedOK=true 且 0 条（图上确实没字，
// 或全被 kind 闸丢掉）是两件不同的事：混成一个空切片，用户就只能对着 count:0 猜，
// 而调用方也无从决定该不该报错。
func parseOcrReply(raw string) (blocks []TextBlock, parsedOK bool) {
	for _, span := range jsonArraysIn(raw) {
		var arr []ocrReplyEntry
		if err := json.Unmarshal([]byte(span), &arr); err != nil {
			continue
		}
		out := make([]TextBlock, 0, len(arr))
		for _, e := range arr {
			// kind 闸留着：BYOK 那一路的提示词会标出 button/input/icon，那些不是可读文字。
			// 只放过「压根没写 kind」的条目——OCR 专用模型常直接回 [{text,rect}]。
			if k := e.kindOf(); k != "" && !strings.EqualFold(k, "text") {
				continue
			}
			if e.textOf() == "" {
				continue
			}
			out = append(out, TextBlock{
				Text:       e.textOf(),
				X:          e.Rect.X,
				Y:          e.Rect.Y,
				W:          e.Rect.W,
				H:          e.Rect.H,
				Confidence: e.Confidence,
			})
		}
		return out, true
	}
	return nil, false
}

// jsonArraysIn 按括号深度扫出 raw 里每一段顶层 JSON 数组（字符串内部的括号不算嵌套）。
//
// 旧写法是「第一个 [ 到最后一个 ]」，两种真实回复会当场解析不出来：模型前面加一句带方括号的
// 散文（「看 [这张图]」），或后面补一句说明也带方括号——两头任一都会把合法数组截坏。
func jsonArraysIn(raw string) []string {
	var out []string
	depth, start := 0, -1
	inStr, escaped := false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inStr {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '[':
			if depth == 0 {
				start = i
			}
			depth++
		case ']':
			if depth > 0 {
				depth--
				if depth == 0 && start >= 0 {
					out = append(out, raw[start:i+1])
					start = -1
				}
			}
		}
	}
	return out
}

// errOcrReplyUnparsed 「回复提不出 JSON 数组」这条错，带上模型原文前一段。
//
// 为什么必须把原文交出去：客户端不记响应正文（.mowen/log/server.log 里搜不到 OCR 那趟），
// 以前这一路只回空结果，页面上一个 count:0 后面什么都没有——「模型没答」与「模型答了但格式
// 没对上」长得一模一样，用户没法自救。
//
// 自救文案有两条，而且**得分开给**（本机实测逼出来的）：一只通用视觉模型是不肯听 schema，
// 提示词写硬就能扳过来；而版面解析类模型（OvisOCR2 那一路）的输出格式是训练定死的，
// 它只会回 Markdown + `<img src="images/bbox_…jpg">`，提示词再硬也是死路——
// 只给「写得更硬」那一条，等于把人往改不成的地方推。
func errOcrReplyUnparsed(who, raw string) error {
	head := strings.TrimSpace(raw)
	total := utf8.RuneCountInString(head)
	if total == 0 {
		return fmt.Errorf("%s：模型回了空响应（既没有条目也没有正文）", who)
	}
	shown := total
	if shown > ocrRawEchoRunes {
		shown = ocrRawEchoRunes
		head = string([]rune(head)[:shown]) + "…"
	}
	return fmt.Errorf("%s：模型回复里提不出 JSON 数组，无法解析成文本块。原文共 %d 字，前 %d 字：%q"+
		"（两种成因分开办：会听指令的视觉模型，可在「全局配置 → 图像与 OCR → 远程 OCR 任务提示词」里"+
		"把格式要求写得更硬；版面解析类模型（如 OvisOCR2，只回固定 Markdown 与 bbox 占位图）"+
		"提示词无效，请在「远程 OCR 用的模型配置」里换一只通用视觉模型）", who, total, shown, head)
}
