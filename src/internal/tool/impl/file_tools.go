package impl

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ------------------------------------------------------------ read_file

type readFileTool struct {
	*services.BaseTool
	maxLines   int
	maxLineLen int
}

// NewReadFileTool 读文件工具；config 为空或读取失败时退回默认值，防止单次读取吞掉过大文件。
func NewReadFileTool(cfg config.ConfigService) *readFileTool {
	maxLines, maxLineLen := 2000, 2000
	if cfg != nil {
		maxLines = cfg.ToolReadFileMaxLines()
		maxLineLen = cfg.ToolReadFileMaxLineLen()
	}
	return &readFileTool{
		BaseTool: services.NewBaseTool("read_file",
			"读取工作区内某个文本文件的内容，返回带行号的文本。可用 offset/limit 读取大文件的片段。",
			true, "file",
			services.Schema(services.Obj(
				"target_file", services.Str("文件路径，相对工作区或绝对路径"),
				"offset", services.Num("起始行号（1 开始），默认 1"),
				"limit", services.Num("读取行数，默认 2000"),
			), "target_file")),
		maxLines: maxLines, maxLineLen: maxLineLen,
	}
}

func (t *readFileTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	p, err := ctx.Resolve(pickStr(args, pathKeys...))
	if err != nil {
		return "", err
	}
	if !fileExists(p) {
		return "文件不存在: " + ctx.Rel(p), nil
	}
	if fileIsDir(p) {
		return "这是一个目录，请使用 list_dir: " + ctx.Rel(p), nil
	}

	offset := maxInt(1, args.IntOr("offset", 1))
	limit := args.IntOr("limit", t.maxLines)
	// 夹取到配置上限：早期实现只在 limit<=0 时回退，模型传 limit=10^9 配一个大文件即可 OOM。
	if limit <= 0 || (t.maxLines > 0 && limit > t.maxLines) {
		limit = t.maxLines
	}
	if limit <= 0 {
		limit = 2000 // 配置未设时的兜底
	}
	lines, binary := readLines(p, int64(offset-1), int64(limit))
	if binary {
		return "文件无法以 UTF-8 解码，可能是二进制文件（非文本），无法读取: " + ctx.Rel(p), nil
	}

	var total int64 = -1
	if sz := fileSize(p); sz <= 5*1024*1024 {
		total = countLines(p)
	}

	from := offset
	to := offset + len(lines) - 1
	var sb strings.Builder
	sb.WriteString("文件 " + ctx.Rel(p))
	if total >= 0 {
		sb.WriteString(fmt.Sprintf("，共 %d 行", total))
	} else {
		sb.WriteString("（大文件，仅显示片段）")
	}
	if from > 1 || (total >= 0 && int64(to) < total) {
		sb.WriteString(fmt.Sprintf("，本次显示 %d-%d", from, to))
	}
	sb.WriteByte('\n')
	for i, line := range lines {
		if len(line) > t.maxLineLen {
			line = line[:t.maxLineLen] + "…(行已截断)"
		}
		sb.WriteString(fmt.Sprintf("%d\t%s\n", from+i, line))
	}
	if len(lines) == 0 {
		sb.WriteString("(该区间无内容)\n")
	}
	return sb.String(), nil
}

// ------------------------------------------------------------ write_file

type writeFileTool struct{ *services.BaseTool }

// NewWriteFileTool 写文件工具。
func NewWriteFileTool() *writeFileTool {
	return &writeFileTool{BaseTool: services.NewBaseTool("write_file",
		"创建新文件或整体覆盖已有文件的内容（UTF-8）。修改已有文件的局部内容请优先用 search_replace。",
		false, "file",
		services.Schema(services.Obj(
			"file_path", services.Str("文件路径，相对工作区"),
			"content", services.Str("完整文件内容"),
		), "file_path", "content"))}
}

func (t *writeFileTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	path := pickStr(args, pathKeys...)
	if strings.TrimSpace(path) == "" {
		return "file_path 不能为空", nil
	}
	p, err := ctx.ResolveForWrite(path)
	if err != nil {
		return "", err
	}
	// 目录被当成文件写：给出可操作的提示而不是抛出底层错误。
	if fileIsDir(p) {
		return "", fmt.Errorf("这是一个已存在的目录，不能当文件写入: %s（如需创建文件请用 create_files；如需创建目录请用 create_dirs）", ctx.Rel(p))
	}
	content := pickStr(args, contentKeys...)
	existed := fileExists(p)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("写入文件失败: %s —— %s", err, ctx.Rel(p))
	}
	lines := 0
	if content != "" {
		lines = strings.Count(content, "\n") + 1
	}
	verb := "已创建 "
	if existed {
		verb = "已覆盖写入 "
	}
	return verb + ctx.Rel(p) + fmt.Sprintf("，共 %d 行 / %d 字符。", lines, len([]rune(content))), nil
}

// ------------------------------------------------------------ list_dir

type listDirTool struct{ *services.BaseTool }

const maxEntries = 500 // 单次目录列举上限（非配置项）

// NewListDirTool 列目录工具。
func NewListDirTool() *listDirTool {
	return &listDirTool{BaseTool: services.NewBaseTool("list_dir",
		"列出目录下的文件与子目录。用于快速了解项目结构。",
		true, "file",
		services.Schema(services.Obj(
			"target_directory", services.Str("目录路径，相对工作区；留空表示工作区根目录"),
			"depth", services.Num("递归深度，默认 1，最大 3"),
		)))}

}

func (t *listDirTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	raw := pickStr(args, dirKeys...)
	var dir string
	if raw == "" {
		dir = ctx.WorkingDir()
	} else {
		d, err := ctx.Resolve(raw)
		if err != nil {
			return "", err
		}
		dir = d
	}
	if !fileExists(dir) {
		return "目录不存在: " + ctx.Rel(dir), nil
	}
	if !fileIsDir(dir) {
		return "不是目录: " + ctx.Rel(dir), nil
	}
	depth := minInt(3, maxInt(1, args.IntOr("depth", 1)))

	type entry struct {
		rel   string
		isDir bool
		size  int64
	}
	var entries []entry
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		if isIgnored(p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		depthOf := strings.Count(rel, string(os.PathSeparator)) + 1
		if depthOf > depth {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		e := entry{rel: ctx.Rel(p), isDir: d.IsDir()}
		if !e.isDir {
			e.size = fileSize(p)
		}
		entries = append(entries, e)
		return nil
	})
	// 目录优先、再按名称（忽略大小写）排序，对齐 Java 的 Comparator。
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		return strings.ToLower(entries[i].rel) < strings.ToLower(entries[j].rel)
	})
	if len(entries) > maxEntries {
		entries = entries[:maxEntries]
	}

	var sb strings.Builder
	sb.WriteString("目录: ")
	if rd := ctx.Rel(dir); rd == "" {
		sb.WriteString(".\n")
	} else {
		sb.WriteString(rd + "\n")
	}
	if len(entries) == 0 {
		sb.WriteString("  （空目录）\n")
	}
	for _, e := range entries {
		if e.isDir {
			sb.WriteString("  [DIR ] " + e.rel + "/\n")
		} else {
			sb.WriteString("  [FILE] " + e.rel + "  (" + human(e.size) + ")\n")
		}
	}
	sb.WriteString(fmt.Sprintf("共 %d 项\n", len(entries)))
	if len(entries) >= maxEntries {
		sb.WriteString(fmt.Sprintf("…结果已截断至 %d 条\n", maxEntries))
	}
	return sb.String(), nil
}

// ------------------------------------------------------------ grep

type grepTool struct{ *services.BaseTool }

// NewGrepTool 检索工具。
func NewGrepTool() *grepTool {
	return &grepTool{BaseTool: services.NewBaseTool("grep",
		"在工作区内按正则表达式检索文件内容或按 glob 查找文件。output_mode=content 返回匹配行，files 返回命中文件列表。",
		true, "search",
		services.Schema(services.Obj(
			"pattern", services.Str("正则表达式；当只想按文件名查找时可传 .*"),
			"path", services.Str("检索起始路径，可以是目录或具体文件；传文件时只查该文件，忽略 glob"),
			"glob", services.Str("文件名过滤，如 *.java、**/*.js"),
			"output_mode", services.Obj("type", "string", "enum", jsonx.StrArray([]string{"content", "files"}),
				"description", "content=返回匹配行；files=只返回文件路径。默认 content"),
			"case_insensitive", services.Bool("忽略大小写，默认 false"),
			"head_limit", services.Num("最多返回条数，默认 80"),
			"context", services.Num("额外显示命中行前后各 N 行上下文，默认 0"),
			"literal", services.Bool("把 pattern 当作字面量而非正则匹配，默认 false"),
			"timeout", services.Num("检索超时秒数，默认 30，上限 300"),
			"hidden", services.Bool("是否包含隐藏文件，默认 true"),
		), "pattern"))}
}

func (t *grepTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	patternStr := pickStr(args, "pattern", "regex", "query", "keyword")
	if patternStr == "" {
		return "pattern 不能为空", nil
	}
	// path 缺省即工作区根；传了就解析（别名兜底：path / dir / directory / target / root）。
	root := ctx.WorkingDir()
	if rawPath := pickStr(args, "path", "dir", "directory", "target", "root", "target_directory"); rawPath != "" {
		r, err := ctx.Resolve(rawPath)
		if err != nil {
			return "", err
		}
		root = r
	}
	if !fileExists(root) {
		return "路径不存在: " + ctx.Rel(root), nil
	}

	mode := args.Str("output_mode")
	filesOnly := strings.EqualFold(mode, "files")
	ci := args.Bool("case_insensitive")
	limit := args.IntOr("head_limit", 80)
	if limit <= 0 {
		limit = 80
	}

	// 新增参数（向后兼容：旧调用不传则取默认值）。
	contextLines := args.IntOr("context", 0)
	literal := args.Bool("literal")
	timeoutSec := args.IntOr("timeout", rgDefaultTimeoutSec)
	if timeoutSec <= 0 || timeoutSec > 300 {
		timeoutSec = rgDefaultTimeoutSec
	}
	hidden := args.BoolOr("hidden", true)

	// path 指向单个文件时，glob 对其无意义，忽略以避免误过滤。
	glob := args.Str("glob")
	rootIsFile := fileIsRegular(root)
	if rootIsFile {
		glob = ""
	}

	// —— 引擎 B：ripgrep 子进程（优先）；不可用时回退纯 Go 遍历（引擎 A） ——
	if rg := resolveRGPath(); rg != "" {
		if out, fb := t.runRG(rg, rgOptions{
			pattern:    patternStr,
			root:       root,
			glob:       glob,
			filesOnly:  filesOnly,
			ci:         ci,
			literal:    literal,
			context:    contextLines,
			limit:      limit,
			timeoutSec: timeoutSec,
			hidden:     hidden,
		}, ctx); !fb {
			return out, nil
		}
	}

	matcher := compileGlob(glob)

	patternStrCompiled := patternStr
	if ci {
		patternStrCompiled = "(?i)" + patternStr
	}
	pattern, err := regexp.Compile(patternStrCompiled)
	if err != nil {
		return "", fmt.Errorf("pattern 不是合法正则: %s", err)
	}

	var out []string
	scanned := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if isIgnored(p) {
			return nil
		}
		if matcher != nil && !matcher(p) {
			return nil
		}
		if len(out) >= limit {
			return nil
		}
		scanned++
		if fileSize(p) > 2*1024*1024 {
			return nil
		}
		lines, rerr := readAllLines(p)
		if rerr != nil || len(lines) == 0 {
			return nil
		}
		hit := false
		for i, line := range lines {
			if len(out) >= limit {
				break
			}
			if !pattern.MatchString(line) {
				continue
			}
			hit = true
			if filesOnly {
				break
			}
			if len(line) > 400 {
				line = line[:400] + " …"
			}
			out = append(out, ctx.Rel(p)+":"+itoa(i+1)+": "+line)
		}
		if filesOnly && hit {
			out = append(out, ctx.Rel(p))
		}
		return nil
	})

	var sb strings.Builder
	sb.WriteString("grep pattern=/")
	sb.WriteString(patternStr)
	sb.WriteString("/  root=")
	if rd := ctx.Rel(root); rd == "" {
		sb.WriteString(".")
	} else {
		sb.WriteString(rd)
	}
	sb.WriteString(fmt.Sprintf("  扫描 %d 个文件\n", scanned))
	if len(out) == 0 {
		sb.WriteString("（无匹配）\n")
	} else {
		for _, l := range out {
			sb.WriteString(l + "\n")
		}
		if len(out) >= limit {
			sb.WriteString(fmt.Sprintf("…（已截断到 %d 条）\n", limit))
		}
	}
	return sb.String(), nil
}

// ------------------------------------------------------------ search_replace

type searchReplaceTool struct{ *services.BaseTool }

// NewSearchReplaceTool 字符串替换工具（综合开源方案：精确 + 模糊容错 + 防破坏护栏）。
func NewSearchReplaceTool() *searchReplaceTool {
	return &searchReplaceTool{BaseTool: services.NewBaseTool("search_replace",
		"对已有文件做字符串替换。优先精确匹配；若因缩进/换行/空白/引号(花体' \"与直引号)等细微差异未命中，会逐级放宽匹配（line_trimmed→whitespace→unicode→trimmed_boundary→escape）。old_string 必须唯一出现（除非 replace_all=true），请包含足够上下文保证唯一性。",
		false, "file",
		services.Schema(services.Obj(
			"file_path", services.Str("目标文件路径"),
			"old_string", services.Str("要被替换的原文（与文件内容一致，含足够上下文；缩进/空白/引号差异可自动容忍）"),
			"new_string", services.Str("替换后的新文本"),
			"replace_all", services.Bool("是否替换全部出现处，默认 false"),
		), "file_path", "old_string", "new_string"))}
}

func (t *searchReplaceTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	path := pickStr(args, pathKeys...)
	if strings.TrimSpace(path) == "" {
		return "file_path 不能为空", nil
	}
	p, err := ctx.Resolve(path)
	if err != nil {
		return "", err
	}
	if !fileIsRegular(p) {
		return "文件不存在: " + ctx.Rel(p), nil
	}
	oldStr := pickStr(args, "old_string", "oldString", "old", "search", "find", "from")
	newStr := pickStr(args, "new_string", "newString", "new", "replace", "replacement", "to")
	if oldStr == "" {
		return "old_string 不能为空", nil
	}
	if oldStr == newStr {
		return "old_string 与 new_string 相同，无需修改", nil
	}
	replaceAll := args.Bool("replace_all")

	raw, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %s —— %s", err, ctx.Rel(p))
	}
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("文件无法以 UTF-8 解码，可能是二进制文件，无法替换: %s", ctx.Rel(p))
	}

	// BOM 与 CRLF 保护：匹配在 LF 空间进行，写回时还原。
	hasBOM := bytes.HasPrefix(raw, utf8BOM)
	body := raw
	if hasBOM {
		body = raw[len(utf8BOM):]
	}
	hadCRLF := bytes.Contains(body, []byte("\r\n"))
	content := strings.ReplaceAll(string(body), "\r\n", "\n")

	// 已应用检测（hermes 风格降噪）：new 已存在且 old 已消失 → 成功空操作，避免循环重试。
	if len([]rune(newStr)) >= 8 && strings.Contains(content, newStr) && !strings.Contains(content, oldStr) {
		return fmt.Sprintf("目标修改已存在于 %s，无需重复应用。", ctx.Rel(p)), nil
	}

	// 模糊查找（综合开源算法）。
	strategy, matches := fuzzyFind(content, oldStr, replaceAll)
	if len(matches) == 0 {
		return buildNoMatchHint(content, oldStr, ctx.Rel(p)), nil
	}
	if len(matches) > 1 && !replaceAll {
		return "", fmt.Errorf("old_string 在 %s 中匹配到 %d 处，不唯一。请补充上下文，或设置 replace_all=true。\n匹配位置:\n%s",
			ctx.Rel(p), len(matches), formatMatchLocations(content, matches))
	}
	// 过大匹配守卫：模糊匹配可能吞掉过多内容，命中则拒绝。
	for _, m := range matches {
		if isDisproportionate(content, m, oldStr) {
			return "", fmt.Errorf("拒绝替换：匹配到的文本块远大于 old_string，疑似模糊匹配吞掉了过多内容，请扩充 old_string 上下文后重试。")
		}
	}

	// 写回。
	var result string
	replaced := len(matches)
	if replaceAll {
		result = applyReplacementsAll(content, matches, newStr)
	} else {
		m := matches[0]
		result = content[:m.start] + newStr + content[m.end:]
		replaced = 1
	}
	outBytes := []byte(result)
	if hadCRLF {
		outBytes = []byte(strings.ReplaceAll(result, "\n", "\r\n"))
	}
	if hasBOM {
		outBytes = append(utf8BOM, outBytes...)
	}

	// 防丢失更新：写前比对磁盘内容是否与读取时一致（staleness 守卫）。
	if msg := staleGuard(p, raw); msg != "" {
		return msg, nil
	}
	if err := os.WriteFile(p, outBytes, 0o644); err != nil {
		return "", fmt.Errorf("写入文件失败: %s —— %s", err, ctx.Rel(p))
	}
	// 写后校验（hermes 风格）：读回比对，捕获静默持久化失败。
	if reread, rerr := os.ReadFile(p); rerr == nil && !bytes.Equal(reread, outBytes) {
		return "", fmt.Errorf("写入后校验失败：磁盘内容与预期不一致（可能被外部进程改动），请重新读取文件后重试。")
	}
	return fmt.Sprintf("已修改 %s，替换 %d 处（匹配策略：%s）。", ctx.Rel(p), replaced, strategy), nil
}

// ------------------------------------------------------------ 参数别名容错（跨平台 / 跨模型通用）

// pickStr 从多个候选键里取首个非空白的值。
//
// 不同模型对同一个参数偏好的命名差异很大（target_file / file_path / filePath / path…），
// 只认一个名字会让一次笔误变成整轮任务失败。统一在这里做别名兜底。
//
// 注意：只判断是否空白，不裁剪返回值——content / old_string 这类内容参数的
// 首尾空白是有意义的，裁掉会改坏文件内容。
func pickStr(args jsonx.Object, keys ...string) string {
	for _, k := range keys {
		if v := args.Str(k); strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// pathKeys 路径类参数的常见别名（由具体到宽泛）。
var pathKeys = []string{"target_file", "file_path", "filePath", "filename", "file_name", "path", "target", "name", "file"}

// dirKeys 目录类参数的常见别名。
var dirKeys = []string{"target_directory", "target_dir", "directory", "dir", "folder", "path", "target"}

// contentKeys 内容类参数的常见别名。
var contentKeys = []string{"content", "text", "body", "data", "code", "source", "value"}

// ------------------------------------------------------------ 文件辅助

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func fileIsDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func fileIsRegular(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func fileSize(p string) int64 {
	info, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return info.Size()
}

func readLines(p string, skip, take int64) (out []string, binary bool) {
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var collected, lineNo int64
	for sc.Scan() {
		if lineNo < skip {
			lineNo++
			continue
		}
		if collected >= take {
			break
		}
		line := sc.Text()
		if !utf8.ValidString(line) {
			return nil, true
		}
		out = append(out, line)
		collected++
		lineNo++
	}
	return out, false
}

func readAllLines(p string) ([]string, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var out []string
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out, sc.Err()
}

// countLines 字节级统计行数：扫描换行符，不解码、不缓存，常量内存。
func countLines(p string) int64 {
	f, err := os.Open(p)
	if err != nil {
		return -1
	}
	defer f.Close()
	var lines int64
	lastNewline := true
	buf := make([]byte, 8192)
	for {
		n, rerr := f.Read(buf)
		for i := 0; i < n; i++ {
			if buf[i] == '\n' {
				lines++
				lastNewline = true
			} else {
				lastNewline = false
			}
		}
		if rerr != nil {
			break
		}
	}
	if !lastNewline {
		lines++
	}
	return lines
}

func isIgnored(p string) bool {
	for _, part := range strings.Split(p, string(os.PathSeparator)) {
		switch part {
		case ".git", "node_modules", "target", ".idea", "__pycache__", ".gradle":
			return true
		}
	}
	return false
}

func human(b int64) string {
	switch {
	case b < 1024:
		return itoa(int(b)) + "B"
	case b < 1024*1024:
		return fmt.Sprintf("%.1fK", float64(b)/1024.0)
	default:
		return fmt.Sprintf("%.1fM", float64(b)/1024.0/1024.0)
	}
}

// glob 占位符：先把通配符换成不可能出现在路径里的哨兵串，
// 等 regexp.QuoteMeta 把其它元字符转义干净后再还原成正则片段。
//
// 【缺陷修复】早期实现是「先 QuoteMeta 再替换 `\*\*`」：
// QuoteMeta 会把 `*` 转成 `\*`，导致用户自己的单星号（`*.js`）被当成字面星号，
// 正则退化成 `^.*/\*\.js$`，任何含 `*` 的 glob 永不匹配（grep glob="*.go" 恒返回空）。
const (
	globStarStarPlaceholder = "\x00GLOB_SS\x00"
	globStarPlaceholder     = "\x00GLOB_S\x00"
)

func compileGlob(glob string) func(string) bool {
	if glob == "" {
		return nil
	}
	g := glob
	if !strings.Contains(g, "/") {
		g = "**/" + g
	}
	// 1) 通配符 → 哨兵（先双星后单星，避免 `**` 被当成两个单星）
	masked := strings.ReplaceAll(g, "**", globStarStarPlaceholder)
	masked = strings.ReplaceAll(masked, "*", globStarPlaceholder)
	// 2) 转义全部正则元字符（哨兵里的 \x00 不在转义集合内，原样保留）
	reStr := "^" + regexp.QuoteMeta(masked)
	// 3) 哨兵 → 正则片段：`**/` 匹配「零或多个目录」（故可命中根目录文件），`*` 不跨目录
	reStr = strings.ReplaceAll(reStr, globStarStarPlaceholder+"/", "(?:.*/)?")
	reStr = strings.ReplaceAll(reStr, globStarStarPlaceholder, ".*")
	reStr = strings.ReplaceAll(reStr, globStarPlaceholder, "[^/]*")
	if !strings.HasSuffix(g, "/") {
		reStr += "$"
	}
	re, err := regexp.Compile(reStr)
	if err != nil {
		return nil
	}
	return func(p string) bool { return re.MatchString(filepath.ToSlash(p)) }
}

func itoa(n int) string { return fmt.Sprint(n) }

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
