package impl

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ------------------------------------------------------------ create_paths
//
// 批量创建目录 / 文件的 function calling 工具。
//
// 设计目标是「模型怎么传都能落地」：
//   - paths 可以是字符串数组，也可以是 {path,type,content} 对象数组，甚至可以混着传
//   - 模型把数组写成 JSON 文本 / 换行分隔 / 逗号分隔，或把 key 写成 path / file_path / targets 都能识别
//   - 路径带引号、file:// 前缀、Windows 反斜杠、末尾斜杠、./ 前缀、重复的工作目录名前缀都能归一
//   - Windows 非法字符（: * ? " < > |）、保留名（CON/NUL/COM1）、末尾点空格会被修正而不是直接失败
//   - 已存在的目录 / 文件默认跳过（幂等），单条失败不影响其余条目继续创建
//   - 创建目录/文件前自动递归建父目录，Windows 下自动兜 MAX_PATH 超长路径

// maxCreatePaths 单次批量创建上限：挡住模型一次撒出上千个路径把磁盘写满。
const maxCreatePaths = 200

// createPathsTool 批量创建目录或文件。
type createPathsTool struct{ *services.BaseTool }

// NewCreatePathsTool 批量创建目录 / 文件工具。
func NewCreatePathsTool() *createPathsTool {
	// items 刻意不写死 type：字符串与对象都接受，避免部分模型对
	// "type": ["string","object"] 这类联合类型支持不佳而拒绝输出对象条目。
	itemSchema := services.Obj("description", "路径字符串（如 \"src/utils/\"），或对象 {\"path\":\"src/a.go\",\"type\":\"file\",\"content\":\"package src\"}")
	return &createPathsTool{BaseTool: services.NewBaseTool("create_paths",
		"批量创建目录和/或文件，参数为路径数组。自动递归创建父目录；已存在则跳过（幂等）。"+
			"判断规则：路径以 / 结尾 → 目录；带扩展名或给了 content → 文件；其余 → 目录。"+
			"不确定时可在条目里显式写 type=file|dir。路径支持相对工作区或绝对路径，Windows 反斜杠、引号、file:// 前缀都会被自动归一化。",
		false, "file",
		services.Schema(services.Obj(
			"paths", services.Arr("要创建的路径数组，每项为路径字符串或 {path,type,content} 对象", itemSchema),
			"type", services.Obj("type", "string", "description",
				"全部条目的默认类型：auto=自动判断（默认）/ file=文件 / dir=目录",
				"enum", jsonx.StrArray([]string{"auto", "file", "dir"})),
			"content", services.Str("新建文件的默认内容，条目自带 content 时以条目为准"),
			"overwrite", services.Bool("已存在的文件是否覆盖写入，默认 false（跳过）"),
		), "paths"))}
}

// createPathItem 一个待创建条目。
type createPathItem struct {
	raw        string // 原始路径文本
	kind       string // "" = auto / "file" / "dir"
	content    string
	hasContent bool
}

// createOutcome 单条执行结果。
type createOutcome struct {
	rel     string // 相对工作区的展示路径
	kind    string // file / dir
	state   string // created / overwritten / skipped / failed
	detail  string
	renamed bool
}

func (t *createPathsTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx == nil {
		return "创建失败：缺少执行上下文（未绑定工作目录）", nil
	}
	items := parseCreatePathItems(args)
	if len(items) == 0 {
		return "paths 不能为空。示例：{\"paths\": [\"src/utils/\", \"src/utils/http.go\", \"README.md\"]}", nil
	}
	truncated := 0
	if len(items) > maxCreatePaths {
		truncated = len(items) - maxCreatePaths
		items = items[:maxCreatePaths]
	}
	defaultKind := normalizePathKind(args.Str("type"))
	defaultContent := args.Str("content")
	overwrite := args.Bool("overwrite")

	var sb strings.Builder
	counts := map[string]int{}
	outcomes := make([]createOutcome, 0, len(items))
	seen := make(map[string]bool, len(items))
	cancelled := false

	for _, it := range items {
		if ctx.Cancelled() {
			cancelled = true
			break
		}
		raw := strings.TrimSpace(it.raw)
		if raw == "" {
			continue
		}
		kind := normalizePathKind(it.kind)
		if kind == "" {
			kind = defaultKind
		}
		content := defaultContent
		if it.hasContent {
			content = it.content
		}
		// 类型推断必须在 Resolve 之前：Resolve 会抹掉末尾分隔符，
		// 而 "src/utils/" 的尾斜杠是「这是目录」的唯一显式信号。
		if kind == "" {
			kind = inferPathKind(raw, content)
		}
		// 去重键用「清洗后的路径 + 类型」，重复路径只处理一次。
		key := strings.ToLower(common.CleanUserPath(raw)) + "|" + kind
		if seen[key] {
			continue
		}
		seen[key] = true

		// 前置修正当前平台无法命名的分段（Windows 保留名 / 非法字符 / 末尾点空格）。
		// 必须放在 Resolve 之前：Windows 上 filepath.Abs 会把 "…/CON" 解析成设备路径
		// "\\.\CON"，一旦进入 Resolve 就会被软链围栏当成越界而整体失败。
		target := preSanitize(raw, ctx.WorkingDir())

		abs, err := ctx.Resolve(target)
		if err != nil {
			outcomes = append(outcomes, createOutcome{rel: common.CleanUserPath(raw), kind: kind, state: "failed", detail: err.Error()})
			continue
		}
		// 是否改过名：拿「原始路径」也解一次做对比；原始路径本身不可用（Windows 保留名）
		// 即说明确实做了修正，必须在回执里明确告知模型。
		renamed := true
		if base, berr := ctx.Resolve(raw); berr == nil && strings.EqualFold(base, abs) {
			renamed = false
		}
		rel := ctx.Rel(abs)
		if rel == "." {
			outcomes = append(outcomes, createOutcome{rel: ".", kind: "dir", state: "skipped", detail: "工作区根目录已存在"})
			continue
		}
		outcome := applyCreate(abs, kind, content, overwrite, ctx.WorkingDir())
		outcome.rel = rel
		outcome.kind = kind
		outcome.renamed = renamed
		outcomes = append(outcomes, outcome)
	}

	for _, o := range outcomes {
		counts[o.state]++
		sb.WriteString("  " + formatOutcome(o) + "\n")
	}

	var head strings.Builder
	head.WriteString(fmt.Sprintf("批量创建完成：新建 %d，覆盖 %d，跳过 %d，失败 %d（共 %d 项）\n",
		counts["created"], counts["overwritten"], counts["skipped"], counts["failed"], len(outcomes)))
	if truncated > 0 {
		head.WriteString(fmt.Sprintf("…paths 超过单次上限 %d，已截断 %d 项未处理\n", maxCreatePaths, truncated))
	}
	if cancelled {
		head.WriteString("…已停止：用户取消了本次操作，后续条目未处理\n")
	}
	if counts["failed"] > 0 {
		head.WriteString("失败项已逐条列出原因，可修正后重试；其余条目均已处理。\n")
	}
	return head.String() + sb.String(), nil
}

// formatOutcome 单行结果。
func formatOutcome(o createOutcome) string {
	tag := "目录"
	if o.kind == "file" {
		tag = "文件"
	}
	state := map[string]string{"created": "新建", "overwritten": "覆盖", "skipped": "跳过", "failed": "失败"}[o.state]
	if o.state == "" {
		state = "未知"
	}
	kindTag := tag
	if o.state == "failed" {
		kindTag = "路径"
	}
	line := fmt.Sprintf("[%s] %s: %s —— %s", state, kindTag, o.rel, o.detail)
	if o.renamed {
		line += "（名称含当前平台非法字符，已自动修正）"
	}
	return line
}

// applyCreate 执行单条创建。返回 outcome（rel/kind 由调用方补）。
func applyCreate(abs, kind, content string, overwrite bool, workingDir string) createOutcome {
	st, err := os.Lstat(abs)
	if err == nil && st.Mode()&os.ModeSymlink != 0 {
		// 软链：先确认目标仍在工作区内，再按目标本体处理（防止 dangling link 把内容写到沙箱外）。
		if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil && resolved != "" && !common.IsWithin(workingDir, resolved) {
			return createOutcome{state: "failed", detail: "符号链接指向工作区之外，已拒绝"}
		}
		st, err = os.Stat(abs)
	}
	if err == nil {
		switch {
		case st.IsDir():
			if kind == "file" {
				return createOutcome{state: "failed", detail: "已存在同名目录，无法创建文件"}
			}
			return createOutcome{state: "skipped", detail: "目录已存在"}
		case st.Mode().IsRegular():
			if kind == "dir" {
				return createOutcome{state: "failed", detail: "已存在同名文件，无法创建目录"}
			}
			if !overwrite {
				return createOutcome{state: "skipped", detail: "文件已存在（如需覆盖请传 overwrite=true）"}
			}
			if werr := common.WriteFile(abs, []byte(content), 0o644); werr != nil {
				return createOutcome{state: "failed", detail: "覆盖写入失败: " + werr.Error()}
			}
			return createOutcome{state: "overwritten", detail: fmt.Sprintf("已覆盖写入（%d 字符）", len([]rune(content)))}
		default:
			return createOutcome{state: "failed", detail: "已存在同名的非普通文件（符号链接 / 设备 / 管道等）"}
		}
	}
	if kind == "dir" {
		if merr := common.EnsureDir(abs); merr != nil {
			return createOutcome{state: "failed", detail: "创建目录失败: " + merr.Error()}
		}
		return createOutcome{state: "created", detail: "目录已创建"}
	}
	if merr := common.EnsureDir(filepath.Dir(abs)); merr != nil {
		return createOutcome{state: "failed", detail: "创建父目录失败: " + merr.Error()}
	}
	if werr := common.WriteFile(abs, []byte(content), 0o644); werr != nil {
		return createOutcome{state: "failed", detail: "创建文件失败: " + werr.Error()}
	}
	return createOutcome{state: "created", detail: fmt.Sprintf("文件已创建（%d 字符）", len([]rune(content)))}
}

// preSanitize 在把路径交给 ctx.Resolve 之前，先修掉当前平台无法命名的分段，
// 返回可直接 Resolve 的斜杠形式路径。
//
// Windows 必须前置处理的原因：filepath.Abs 会调用系统 API，"…/work/CON" 会被归一成
// 设备路径 "\\.\CON"，后续任何 IsWithin 判定都会失败（表现为「越界」误报）。
func preSanitize(raw, workingDir string) string {
	cleaned := common.CleanUserPath(raw)
	if cleaned == "" {
		return ""
	}
	if !filepath.IsAbs(cleaned) {
		return sanitizeRelative(cleaned)
	}
	// 绝对路径：只修正「工作目录之后」的那一段，工作目录本身可能含空格 / 盘符 / 中文，不能动。
	// 比较前统一成正斜杠：模型给的是 "C:/Work/Proj/..."，工作目录是 "C:\Work\Proj"，
	// 直接按原文前缀比对会漏判，进而把整条绝对路径当成相对路径拼到工作目录下面。
	wdSlash := filepath.ToSlash(workingDir)
	if len(cleaned) > len(wdSlash)+1 && strings.EqualFold(cleaned[:len(wdSlash)], wdSlash) && cleaned[len(wdSlash)] == '/' {
		rest := sanitizeRelative(cleaned[len(wdSlash)+1:])
		if rest == "" {
			return cleaned
		}
		return wdSlash + "/" + rest
	}
	// 落在工作目录之外的绝对路径不做修正，原样交回：Resolve 会统一判定越界并给出原因。
	return cleaned
}

// sanitizeRelative 修正相对路径的每一段，返回斜杠形式；".." 原样保留交由 Resolve 判越界。
func sanitizeRelative(rel string) string {
	segs := common.PathSegments(rel)
	if len(segs) == 0 {
		return ""
	}
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg == ".." {
			out = append(out, seg)
			continue
		}
		s := seg
		if common.IsReservedName(s) {
			s = "_" + s
		}
		sanitized, _ := common.SanitizeSegment(s)
		if sanitized == "" {
			sanitized = "_"
		}
		out = append(out, sanitized)
	}
	return strings.Join(out, "/")
}

// normalizePathKind 归一化类型参数；无法识别返回 ""（= auto）。
func normalizePathKind(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "file", "f", "文件":
		return "file"
	case "dir", "directory", "d", "folder", "目录", "文件夹":
		return "dir"
	}
	return ""
}

// inferPathKind 自动判断路径是目录还是文件。
//
// 优先级：末尾分隔符 → 目录；提供了内容 → 文件；点开头且只有一个点（.env/.gitignore）→ 文件；
// 末段含扩展名 → 文件；其余 → 目录。判断错误不会造成破坏，模型可用 type 显式纠正。
func inferPathKind(raw, content string) string {
	probe := strings.ReplaceAll(common.StripQuotes(strings.TrimSpace(raw)), `\`, "/")
	if strings.HasSuffix(probe, "/") {
		return "dir"
	}
	if content != "" {
		return "file"
	}
	base := path.Base(common.CleanUserPath(raw))
	if base == "" || base == "." || base == ".." {
		return "dir"
	}
	if strings.HasPrefix(base, ".") && strings.Count(base, ".") == 1 {
		return "file" // .env / .gitignore / .eslintrc
	}
	if i := strings.LastIndex(base, "."); i > 0 {
		return "file"
	}
	return "dir"
}

// ------------------------------------------------------------ 参数解析（高容错）

// parseCreatePathItems 从参数里尽可能解析出待创建条目。
func parseCreatePathItems(args jsonx.Object) []createPathItem {
	raws := collectRawPaths(args)
	items := make([]createPathItem, 0, len(raws))
	for _, v := range raws {
		if it, ok := toCreatePathItem(v); ok {
			items = append(items, it)
		}
	}
	return items
}

// pathArgKeys 模型可能写出的「路径数组」参数名，按优先级排列。
var pathArgKeys = []string{
	"paths", "path_list", "targets", "items", "entries",
	"path", "file_path", "filePath", "target", "target_file", "target_paths",
	"files", "dirs", "directories", "folders",
}

// collectRawPaths 从参数里捞出路径数组。
//
// 容错点：模型常把数组写成字符串（JSON 文本 / 换行分隔 / 逗号分隔），
// 或把 key 写成 path / file_path / targets 等别名，这里逐一兜住。
func collectRawPaths(args jsonx.Object) []any {
	if args == nil {
		return nil
	}
	for _, k := range pathArgKeys {
		if !args.Has(k) {
			continue
		}
		v := args.Get(k)
		if v == nil {
			continue
		}
		if arr := jsonx.ToArray(v); arr != nil && len(arr) > 0 {
			return arr
		}
		s := strings.TrimSpace(jsonx.ToString(v))
		if s == "" {
			continue
		}
		// 数组被序列化成文本：优先按 JSON 数组解析（"[]" 也要认，避免把 "[]" 当成目录名）。
		if strings.HasPrefix(s, "[") {
			return jsonx.ParseArray(s)
		}
		lines := strings.Split(s, "\n")
		if len(lines) == 1 && strings.Contains(lines[0], ",") {
			lines = strings.Split(lines[0], ",")
		}
		out := make([]any, 0, len(lines))
		for _, l := range lines {
			out = append(out, l)
		}
		return out
	}
	return nil
}

// toCreatePathItem 把数组里的一个元素转成条目。
func toCreatePathItem(v any) (createPathItem, bool) {
	switch t := v.(type) {
	case nil:
		return createPathItem{}, false
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return createPathItem{}, false
		}
		if strings.HasPrefix(s, "{") {
			if o := jsonx.ParseObject(s); o != nil {
				return itemFromObject(o)
			}
		}
		return createPathItem{raw: s}, true
	case jsonx.Object:
		return itemFromObject(t)
	case map[string]any:
		return itemFromObject(jsonx.Object(t))
	default:
		s := strings.TrimSpace(jsonx.ToString(v))
		if s == "" {
			return createPathItem{}, false
		}
		return createPathItem{raw: s}, true
	}
}

// itemFromObject 从 {path,type,content} 形式的条目取值，键名同样支持别名。
func itemFromObject(o jsonx.Object) (createPathItem, bool) {
	raw := firstNonBlank(o.Str("path"), o.Str("file_path"), o.Str("filePath"), o.Str("target"),
		o.Str("target_file"), o.Str("name"), o.Str("filename"), o.Str("dir"), o.Str("directory"), o.Str("value"))
	if strings.TrimSpace(raw) == "" {
		return createPathItem{}, false
	}
	it := createPathItem{raw: raw, kind: normalizePathKind(firstNonBlank(o.Str("type"), o.Str("kind")))}
	for _, ck := range []string{"content", "text", "data", "body", "code"} {
		if o.Has(ck) {
			it.content = o.Str(ck)
			it.hasContent = true
			break
		}
	}
	return it, true
}

// firstNonBlank 取首个非空非空白字符串。
func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
