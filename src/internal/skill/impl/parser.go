package impl

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/mowen/mowen-go/src/internal/skill/model"
)


// 上限与 Java 对齐（DefaultSkillParser.MAX_NAME_LEN / MAX_DESC_LEN）。
const (
	MaxNameLen = 64
	MaxDescLen = 1024
)

// validName 与 Java VALID_NAME 对齐：^[a-z0-9]([a-z0-9-]*[a-z0-9])?$。
var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// 解析期高频复用的常量正则（避免每次 Parse 都重新编译）。
var (
	paraSplitRe  = regexp.MustCompile(`\n{2,}`) // 按空行切分段落
	wsCollapseRe = regexp.MustCompile(`\s+`)    // 折叠连续空白
)

// Parse 解析单个 SKILL.md 文件为 *model.SkillInfo（body 一并读出），使用内置默认上限。
// 对应 Java DefaultSkillParser.parse(Path, SkillScope)。
func Parse(file string, scope model.SkillScope) (*model.SkillInfo, error) {
	return ParseWithLimit(file, scope, MaxNameLen, MaxDescLen)
}

// ParseWithLimit 解析 SKILL.md，上限由调用方注入（便于运维调参）。
// 对应 Java DefaultSkillParser.parse(Path, SkillScope, int, int)。
func ParseWithLimit(file string, scope model.SkillScope, maxNameLen, maxDescLen int) (*model.SkillInfo, error) {
	contentBytes, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("读取 skill 文件失败: %s: %w", file, err)
	}
	return ParseContent(string(contentBytes), file, scope, maxNameLen, maxDescLen)
}

// ParseContent 解析内存中的 SKILL.md 文本（编辑器「源码」页签预览用），file 仅作路径/兜底名来源。
// 与 ParseWithLimit 共用同一套解析逻辑，保证「编辑预览」与「落盘后加载」看到的是同一份元数据。
func ParseContent(content, file string, scope model.SkillScope, maxNameLen, maxDescLen int) (*model.SkillInfo, error) {
	fallbackName := dirName(file)
	body := extractBody(content)
	fm := parseFrontmatter(content, fallbackName)

	name := normalizeName(fm.name, maxNameLen)
	if name == "" {
		// 规范化后仍非法（如目录名也非法）→ 用文件名兜底
		name = "skill-" + fmt.Sprint(javaStringHash(file))
	}

	description := fm.description
	if description == "" || strings.TrimSpace(description) == "" {
		description = deriveDescription(body, name, maxDescLen)
	} else if len(description) > maxDescLen {
		description = description[:maxDescLen]
	}

	displayName := fm.displayName
	if displayName == "" && fm.name != "" && fm.name != name {
		displayName = fm.name
	}

	// 空作用域回退 Local
	if scope == "" {
		scope = model.ScopeLocal
	}

	return &model.SkillInfo{
		Name:                   name,
		DisplayName:            displayName,
		Description:            description,
		ShortDescription:       fm.shortDescription,
		Author:                 fm.author,
		ArgumentHint:           fm.argumentHint,
		WhenToUse:              fm.whenToUse,
		Path:                   file,
		Scope:                  scope,
		UserInvocable:          fm.userInvocable,
		DisableModelInvocation: fm.disableModelInvocation,
		Enabled:                true,
		Body:                   body,
		Examples:               fm.examples,
	}, nil
}

// ---------------------------------------------------------------- frontmatter

type frontmatter struct {
	name                   string
	displayName            string // metadata.display-name：可视化编辑器的显示名，不改 name slug
	description            string
	shortDescription       string
	author                 string
	argumentHint           string
	whenToUse              string
	examples               []string
	userInvocable          bool
	disableModelInvocation bool
}

func parseFrontmatter(content, fallbackName string) *frontmatter {
	fm := &frontmatter{
		userInvocable:          true,
		disableModelInvocation: false,
	}
	trimmed := strings.TrimLeft(content, " \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		// 无 frontmatter：name 用目录名（由调用方在 parse 中处理），description 回退
		return fm
	}
	afterOpen := strings.Index(trimmed, "---") + 3
	rest := trimmed[afterOpen:]
	close := strings.Index(rest, "\n---")
	if close < 0 {
		// 无法识别的 frontmatter，整体当作 body 处理
		return fm
	}
	yaml := strings.TrimSpace(rest[:close])
	scalars := map[string]string{}
	metadata := map[string]string{}
	parseYamlBlock(yaml, scalars, metadata)

	fm.name = scalars["name"]
	// display-name 是可视化编辑器写入 metadata 的人类可读名：name 仍是 slug，
	// 展示名另走这一键，避免中文/空格显示名把 slug 冲掉（往返漂移）。
	fm.displayName = metadata["display-name"]
	fm.description = scalars["description"]
	fm.whenToUse = pick(scalars, "when-to-use", "when_to_use")
	fm.argumentHint = scalars["argument-hint"]
	fm.shortDescription = metadata["short-description"]
	fm.author = metadata["author"]
	fm.examples = parseExamples(yaml)
	if v, ok := scalars["user-invocable"]; ok {
		fm.userInvocable = isTrue(v)
	}
	if v, ok := scalars["disable-model-invocation"]; ok {
		fm.disableModelInvocation = isTrue(v)
	}
	return fm
}

// parseExamples 从 frontmatter YAML 中提取 examples 列表（支持 examples: 下的 - item 形式）。
func parseExamples(yaml string) []string {
	list := []string{}
	if strings.TrimSpace(yaml) == "" {
		return list
	}
	lines := strings.Split(yaml, "\n")
	inExamples := false
	baseIndent := -1
	for _, raw := range lines {
		stripped := strings.TrimLeft(raw, " \t")
		if strings.TrimSpace(stripped) == "" || strings.HasPrefix(stripped, "#") {
			continue
		}
		if inExamples {
			if strings.HasPrefix(stripped, "- ") {
				item := strings.TrimSpace(stripped[2:])
				item = unquote(item)
				if item != "" {
					list = append(list, item)
				}
				continue
			}
			if indentOf(raw) <= baseIndent {
				inExamples = false
			}
		}
		if strings.HasPrefix(stripped, "examples:") {
			inExamples = true
			baseIndent = indentOf(raw)
			after := strings.TrimSpace(stripped[len("examples:"):])
			if after != "" && after != "|" && after != ">" && after != "|-" && after != ">-" {
				list = append(list, unquote(after))
			}
		}
	}
	return list
}

// parseYamlBlock 解析一段 YAML 为「顶层标量」与「metadata 子映射」。处理块标量（| />）。
// 行级解析，足够覆盖 Skill frontmatter；不做完整 YAML 语义。
func parseYamlBlock(yaml string, scalars, metadata map[string]string) {
	lines := strings.Split(yaml, "\n")
	i := 0
	for i < len(lines) {
		line := lines[i]
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			i++
			continue
		}
		colon := strings.Index(line, ":")
		if colon < 0 {
			i++
			continue
		}
		key := strings.TrimSpace(line[:colon])
		if key == "" {
			i++
			continue
		}
		valid := true
		for _, c := range key {
			if !(isLetterOrDigit(c) || c == '-' || c == '_') {
				valid = false
				break
			}
		}
		if !valid {
			i++
			continue
		}
		after := line[colon+1:]
		val := strings.TrimSpace(after)
		if val == "" || val == "|" || val == ">" || val == "|-" || val == ">-" {
			// 块标量：收集后续缩进行
			j := i + 1
			var sb strings.Builder
			for j < len(lines) {
				bl := lines[j]
				if strings.TrimSpace(bl) == "" {
					sb.WriteString("\n")
					j++
					continue
				}
				if indentOf(bl) <= indentOf(line) {
					break
				}
				sb.WriteString(strings.TrimLeft(bl, " \t"))
				sb.WriteString("\n")
				j++
			}
			blockVal := strings.TrimSpace(sb.String())
			if key == "metadata" {
				parseMetadataBlock(blockVal, metadata)
			} else {
				scalars[key] = blockVal
			}
			i = j
			continue
		}
		scalars[key] = unquote(val)
		i++
	}
}

func parseMetadataBlock(block string, metadata map[string]string) {
	for _, ln := range strings.Split(block, "\n") {
		c := strings.Index(ln, ":")
		if c < 0 {
			continue
		}
		k := strings.TrimSpace(ln[:c])
		v := strings.TrimSpace(ln[c+1:])
		if k != "" {
			metadata[k] = unquote(v)
		}
	}
}

// ---------------------------------------------------------------- 名称/描述

// normalizeName 规范化 name 为 slug：小写、非 [a-z0-9] 变 '-'、合并、去首尾 '-'；非法返回 ""。
func normalizeName(raw string, maxNameLen int) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var sb strings.Builder
	for _, c := range strings.ToLower(strings.TrimSpace(raw)) {
		if isLetterOrDigit(c) {
			sb.WriteRune(c)
		} else {
			if sb.Len() == 0 || sb.String()[sb.Len()-1] == '-' {
				continue
			}
			sb.WriteRune('-')
		}
	}
	s := sb.String()
	for strings.HasPrefix(s, "-") {
		s = s[1:]
	}
	for strings.HasSuffix(s, "-") {
		s = s[:len(s)-1]
	}
	if s == "" || len(s) > maxNameLen {
		return ""
	}
	if validName.MatchString(s) {
		return s
	}
	return ""
}

// deriveDescription 从 body 首段（跳过标题行）推导描述。
func deriveDescription(body, name string, maxDescLen int) string {
	if strings.TrimSpace(body) == "" {
		return name
	}
	for _, para := range paraSplitRe.Split(body, -1) {
		t := strings.TrimSpace(para)
		if t == "" {
			continue
		}
		// 跳过纯标题段
		if strings.HasPrefix(t, "#") {
			ls := strings.Split(t, "\n")
			var sb strings.Builder
			for _, l := range ls {
				if strings.HasPrefix(l, "#") {
					continue
				}
				if strings.TrimSpace(l) != "" {
					sb.WriteString(strings.TrimSpace(l))
					sb.WriteString(" ")
				}
			}
			t = strings.TrimSpace(sb.String())
			if t == "" {
				continue
			}
		}
		flat := strings.TrimSpace(wsCollapseRe.ReplaceAllString(t, " "))
		if len(flat) > maxDescLen {
			return flat[:maxDescLen]
		}
		return flat
	}
	return name
}

// extractBody 提取 frontmatter 之后的正文。
func extractBody(content string) string {
	trimmed := strings.TrimLeft(content, " \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		return trimmed
	}
	afterOpen := strings.Index(trimmed, "---") + 3
	rest := trimmed[afterOpen:]
	close := strings.Index(rest, "\n---")
	if close < 0 {
		return trimmed
	}
	body := rest[close+4:]
	return strings.TrimLeft(body, " \t\r\n")
}

// ---------------------------------------------------------------- 工具

func dirName(file string) string {
	p := strings.TrimRight(file, string(os.PathSeparator))
	idx := strings.LastIndex(p, string(os.PathSeparator))
	if idx < 0 {
		return "skill"
	}
	name := p[idx+1:]
	if name == "" {
		return "skill"
	}
	return name
}

func pick(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return ""
}

func isTrue(v string) bool {
	t := strings.TrimSpace(v)
	return t == "true" || t == "1" || t == "yes"
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func indentOf(line string) int {
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	return n
}

func isLetterOrDigit(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// javaStringHash 复刻 Java String.hashCode：s[0]*31^(n-1) + ... （用于 name 冲突兜底）。
func javaStringHash(s string) int {
	h := 0
	for i := 0; i < len(s); i++ {
		h = 31*h + int(s[i])
	}
	if h < 0 {
		h = -h
	}
	return h
}
