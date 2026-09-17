package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ------------------------------------------------------------ create_dirs / create_files
//
// 把「批量创建目录」与「批量创建文件」拆成两个独立的 function calling 工具，
// 参数都只是一个路径数组（不再携带 content / type / overwrite），
// 模型调用更简单、schema 更瘦、误用面更小。
//
// 设计目标（与旧 create_paths 一致的高容错底盘）：
//   - paths 可以是字符串数组，也可以是 {path} 对象数组，甚至可以混着传
//   - 模型把数组写成 JSON 文本 / 换行分隔 / 逗号分隔，或把 key 写成 path / file_path / targets 都能识别
//   - 路径带引号、file:// 前缀、Windows 反斜杠、末尾斜杠、./ 前缀、重复的工作目录名前缀都能归一
//   - Windows 非法字符（: * ? " < > |）、保留名（CON/NUL/COM1）、末尾点空格会被修正而不是直接失败
//   - 已存在的目录 / 文件默认跳过（幂等），单条失败不影响其余条目继续创建
//   - 创建前自动递归建父目录，Windows 下自动兜 MAX_PATH 超长路径
//   - create_files 只创建空文件（不接收内容）；如需写内容请用 write_file

// maxCreatePaths 单次批量创建上限：挡住模型一次撒出上千个路径把磁盘写满。
const maxCreatePaths = 200

type createDirsTool struct{ *services.BaseTool }

type createFilesTool struct{ *services.BaseTool }

// NewCreateDirsTool 批量创建目录工具：参数为目录路径数组。
func NewCreateDirsTool() *createDirsTool {
	return &createDirsTool{BaseTool: services.NewBaseTool("create_dirs",
		"批量创建目录，参数为目录路径数组。自动递归创建父目录；已存在则跳过（幂等）。"+
			"路径支持相对工作区或绝对路径，Windows 反斜杠、引号、file:// 前缀、末尾斜杠都会被自动归一化。",
		false, "file",
		services.Schema(services.Obj(
			"paths", services.Arr("要创建的目录路径数组，每项为路径字符串",
				services.Str("目录路径，相对工作区或绝对路径；末尾斜杠可有可无")).
				Put("default", jsonx.StrArray([]string{"test_dir/sub1", "test_dir/sub2"})),
		), "paths"))}
}

// NewCreateFilesTool 批量创建文件工具：参数为文件路径数组（创建空文件，父目录自动创建）。
func NewCreateFilesTool() *createFilesTool {
	return &createFilesTool{BaseTool: services.NewBaseTool("create_files",
		"批量创建空文件，参数为文件路径数组。父目录自动递归创建；已存在则跳过（幂等）。"+
			"本工具不接收文件内容，只负责建空文件；如需写入内容请用 write_file。"+
			"路径支持相对工作区或绝对路径，Windows 反斜杠、引号、file:// 前缀都会被自动归一化。",
		false, "file",
		services.Schema(services.Obj(
			"paths", services.Arr("要创建的文件路径数组，每项为路径字符串",
				services.Str("文件路径，相对工作区或绝对路径；父目录自动创建")).
				Put("default", jsonx.StrArray([]string{"test_dir/a.txt", "test_dir/b.txt"})),
		), "paths"))}
}

func (t *createDirsTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return execCreate("dir", args, ctx)
}

func (t *createFilesTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return execCreate("file", args, ctx)
}

// execCreate 批量创建的核心实现，kind 固定为 dir / file（由具体工具决定）。
func execCreate(kind string, args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("创建失败：缺少执行上下文（未绑定工作目录）")
	}
	items := parseCreatePathStrings(args)
	if len(items) == 0 {
		return "", fmt.Errorf("paths 不能为空。示例：{\"paths\": [\"src/utils\", \"src/utils/http.go\"]}")
	}
	truncated := 0
	if len(items) > maxCreatePaths {
		truncated = len(items) - maxCreatePaths
		items = items[:maxCreatePaths]
	}

	var sb strings.Builder
	counts := map[string]int{}
	outcomes := make([]createOutcome, 0, len(items))
	seen := make(map[string]bool, len(items))
	cancelled := false

	for _, raw := range items {
		if ctx.Cancelled() {
			cancelled = true
			break
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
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
		outcome := applyCreate(abs, kind, "", false, ctx.WorkingDir())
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

// ------------------------------------------------------------ 参数解析（高容错）

// parseCreatePathStrings 从参数里尽可能解析出路径字符串数组（忽略条目里的 type / content）。
func parseCreatePathStrings(args jsonx.Object) []string {
	raws := collectRawPaths(args)
	out := make([]string, 0, len(raws))
	for _, v := range raws {
		if s := extractPathString(v); strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// extractPathString 把数组里的一个元素转成路径字符串：字符串直接取，对象取其 path 字段别名。
func extractPathString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		s := strings.TrimSpace(t)
		if strings.HasPrefix(s, "{") {
			if o := jsonx.ParseObject(s); o != nil {
				return firstPathInObject(o)
			}
		}
		return s
	case jsonx.Object:
		return firstPathInObject(t)
	case map[string]any:
		return firstPathInObject(jsonx.Object(t))
	default:
		return strings.TrimSpace(jsonx.ToString(v))
	}
}

// firstPathInObject 从 {path,...} 形式的对象里取路径别名（path / file_path / target / ...）。
func firstPathInObject(o jsonx.Object) string {
	return strings.TrimSpace(firstNonBlank(
		o.Str("path"), o.Str("file_path"), o.Str("filePath"), o.Str("target"),
		o.Str("target_file"), o.Str("name"), o.Str("filename"), o.Str("dir"),
		o.Str("directory"), o.Str("value")))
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

// ------------------------------------------------------------ 单条创建与路径修正

// createOutcome 单条执行结果。
type createOutcome struct {
	rel     string // 相对工作区的展示路径
	kind    string // file / dir
	state   string // created / overwritten / skipped / failed
	detail  string
	renamed bool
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
				return createOutcome{state: "skipped", detail: "文件已存在（如需覆盖请先用 write_file）"}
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
	return createOutcome{state: "created", detail: "文件已创建"}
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

// firstNonBlank 取首个非空非空白字符串。
func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
