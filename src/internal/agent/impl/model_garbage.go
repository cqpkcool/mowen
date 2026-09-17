package impl

import (
	"unicode"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// isModelOutputGarbage 判定模型返回是否是无意义乱码。
// 某些高度量化 + MTP 模型在中断/切换时会把未完成的 token 解码成长串重复标点/符号/空白
// （如 ||||||||||||||||||!!!!!!!），既无字母/数字/CJK，也无正常语义。这种响应对上游来说
// 等价于一次瞬时失败，应由调用层触发重试而不是直接落库/渲染。
func isModelOutputGarbage(resp *model.ChatResponse) bool {
	if resp == nil {
		return false
	}
	return isGarbageString(resp.Reasoning) || isGarbageString(resp.Content)
}

// isGarbageString 判定单段文本是否为乱码：长度 ≥20 且有意义字符（字母/数字/CJK）占比 <10%。
// 阈值 20 保证不会把短分隔线/省略号误判；10% 阈值保证普通 Markdown 表格/代码仍有足够字母。
func isGarbageString(s string) bool {
	if len(s) < 20 {
		return false
	}
	var total, meaningful int
	for _, r := range s {
		total++
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			meaningful++
		}
	}
	if total == 0 {
		return false
	}
	return float64(meaningful)/float64(total) < 0.1
}
