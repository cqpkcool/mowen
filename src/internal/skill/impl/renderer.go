package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/skill/model"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
)

// DefaultSkillRenderer Skill 默认渲染器：变量替换 + <skill> 信封封装。
// 对应 Java com.mowen.chatroom.skill.internal.DefaultSkillRenderer
// （grok-build 的 apply_substitutions + build_skill_message）。
//
// 支持的变量（Mowen 暂无插件体系，故不含插件令牌）：
//   - $ARGUMENTS — 完整参数串；
//   - $ARGUMENTS[N] — 第 N 个参数（0 起）；
//   - $N — 同上简写（不被后续数字吞并）；
//   - ${SKILL_DIR} — SKILL.md 所在目录；
//   - ${SESSION_ID} — 当前会话 id。
//
// 仅当使用了「参数令牌」时，参数才内联展开；否则在末尾追加 **ARGUMENTS:** ... 后缀。
type DefaultSkillRenderer struct{}

func (r *DefaultSkillRenderer) Render(skill spi.Skill, args string, ctx *model.SkillContext) string {
	content := ""
	if skill.Body() != "" {
		content = skill.Body()
	}
	argsStr := args
	if argsStr == "" {
		argsStr = ""
	}

	argv := []string{}
	if strings.TrimSpace(argsStr) != "" {
		for _, p := range strings.Split(strings.TrimSpace(argsStr), " ") {
			if p != "" {
				argv = append(argv, p)
			}
		}
	}

	substituted := false

	maxIdx := len(argv)
	if maxIdx < 1 {
		maxIdx = 1
	}
	// $ARGUMENTS[N] 先（避免被 $ARGUMENTS 部分匹配），高到低
	for i := maxIdx + 20; i >= 0; i-- {
		pat := "$ARGUMENTS[" + itoa(i) + "]"
		if strings.Contains(content, pat) {
			repl := ""
			if i < len(argv) {
				repl = argv[i]
			}
			content = strings.ReplaceAll(content, pat, repl)
			substituted = true
		}
	}
	// $N 简写（高到低，避免 $12 被 $1 误替）
	for i := maxIdx + 20; i >= 0; i-- {
		content, substituted = replaceArgIndex(content, i, i < len(argv) && i >= 0, argv, substituted)
	}
	// $ARGUMENTS 完整串
	if strings.Contains(content, "$ARGUMENTS") {
		content = strings.ReplaceAll(content, "$ARGUMENTS", argsStr)
		substituted = true
	}
	// ${SKILL_DIR}
	if ctx != nil && ctx.SkillDirOrEmpty() != "" && strings.Contains(content, "${SKILL_DIR}") {
		content = strings.ReplaceAll(content, "${SKILL_DIR}", ctx.SkillDirOrEmpty())
	}
	// ${SESSION_ID}
	if ctx != nil && ctx.SessionIDOrEmpty() != "" && strings.Contains(content, "${SESSION_ID}") {
		content = strings.ReplaceAll(content, "${SESSION_ID}", ctx.SessionIDOrEmpty())
	}
	// 无参数令牌消耗参数时，追加后缀（路径令牌不抑制）
	if !substituted && strings.TrimSpace(argsStr) != "" {
		content = content + "\n\n**ARGUMENTS:** " + argsStr
	}

	return wrap(skill, content)
}

// wrap 把渲染后的正文包裹进 <skill> 信封。
func wrap(skill spi.Skill, body string) string {
	return "<skill name=\"" + skill.Name() + "\" description=\"" + skill.Description() +
		"\" path=\"" + skill.Path() + "\">\n" + body + "\n</skill>"
}

// replaceArgIndex 替换 $N（N 为数字）；要求其后不是数字，避免 $100 误替。
// 返回新内容与是否发生过替换。
func replaceArgIndex(s string, n int, ok bool, argv []string, substituted bool) (string, bool) {
	pat := "$" + itoa(n)
	lenPat := len(pat)
	var sb strings.Builder
	repl := ""
	if ok {
		repl = argv[n]
	}
	i := 0
	for i < len(s) {
		if strings.HasPrefix(s[i:], pat) {
			after := byte(0)
			if i+lenPat < len(s) {
				after = s[i+lenPat]
			}
			if !(after >= '0' && after <= '9') {
				sb.WriteString(repl)
				substituted = true
				i += lenPat
				continue
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String(), substituted
}

// itoa 小整数转字符串（避免引入 strconv 依赖点；仅用于变量下标）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	pos := len(buf)
	for n > 0 {
		pos--
		buf[pos] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}
