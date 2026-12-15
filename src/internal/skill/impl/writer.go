package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/skill/model"
)

// 本文件实现「可视化编辑技能」的写侧与目录树扫描。
//
// 安全边界：所有 create/save/delete 都经 safePath 校验——拒绝绝对路径、拒绝 .. 穿越、
// 拒绝落在任一技能根目录之外。技能根目录由配置解析（rootDir/skills、workspace/.mowen/skills…），
// 只有落在这些目录里的 SKILL.md 才可被编辑，杜绝借编辑器写穿到系统任意路径。
//
// 与 Java 对称：对应 com.mowen.chatroom.skill.internal.SkillWriter（新增能力，Go 侧先落地）。

// SkillRootInfo 一个技能发现目录的展示信息（/api/skills/tree 回包用）。
type SkillRootInfo struct {
	Path     string
	Scope    string
	Writable bool
	Exists   bool
}

// SkillTreeNode 目录树的一枚节点：dir 携带 Children，skill 携带 Info。
type SkillTreeNode struct {
	Type     string // "dir" | "skill"
	Name     string
	Path     string // 相对所属根目录的斜杠路径，供前端回传定位
	Abs      string // 绝对路径
	Writable bool
	Info     *model.SkillInfo // 仅 skill 节点
	Children []*SkillTreeNode // 仅 dir 节点
}

// SkillTreeResult /api/skills/tree 的万事包。
type SkillTreeResult struct {
	Roots     []SkillRootInfo
	Tree      []*SkillTreeNode // 每个根一棵（root.Type="dir"，Name 为根标签）
	ScanDepth int
}

// scanTree 递归扫描 roots，拼成「每根一棵」的目录树。解析失败的文件跳过，不阻断整树。
func ScanTree(roots []string, writableRoot string, maxNameLen, maxDescLen int, depth int) SkillTreeResult {
	res := SkillTreeResult{Roots: []SkillRootInfo{}, Tree: []*SkillTreeNode{}, ScanDepth: depth}
	wr := filepath.Clean(writableRoot)
	for _, root := range roots {
		absRoot := filepath.Clean(root)
		scope := model.ScopeLocal
		if isUnderHome(absRoot) {
			scope = model.ScopeUser
		}
		info, statErr := os.Stat(absRoot)
		exists := statErr == nil && info.IsDir()
		res.Roots = append(res.Roots, SkillRootInfo{
			Path: absRoot, Scope: scope.Key(), Writable: absRoot == wr, Exists: exists,
		})
		rootNode := &SkillTreeNode{
			Type: "dir", Name: filepath.Base(absRoot), Path: "", Abs: absRoot,
			Writable: absRoot == wr, Children: []*SkillTreeNode{},
		}
		if exists {
			rootNode.Children = scanDir(absRoot, absRoot, wr, 0, depth, maxNameLen, maxDescLen)
		}
		res.Tree = append(res.Tree, rootNode)
	}
	return res
}

// scanDir 扫描 single 目录：子目录在前、SKILL.md 在后，各自按名字排序。
func scanDir(dir, root, writableRoot string, level, maxDepth, maxNameLen, maxDescLen int) []*SkillTreeNode {
	out := []*SkillTreeNode{}
	if level > maxDepth {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	type dirEnt struct {
		name string
		full string
	}
	dirs := []dirEnt{}
	files := []dirEnt{}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			dirs = append(dirs, dirEnt{e.Name(), full})
		} else if e.Name() == "SKILL.md" {
			files = append(files, dirEnt{e.Name(), full})
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].name < dirs[j].name })
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	for _, d := range dirs {
		rel := slashRel(root, d.full)
		out = append(out, &SkillTreeNode{
			Type: "dir", Name: d.name, Path: rel, Abs: d.full,
			Writable: withinRoot(d.full, writableRoot),
			Children: scanDir(d.full, root, writableRoot, level+1, maxDepth, maxNameLen, maxDescLen),
		})
	}
	for _, f := range files {
		info, perr := ParseWithLimit(f.full, scopeOf(root), maxNameLen, maxDescLen)
		if perr != nil {
			continue
		}
		rel := slashRel(root, f.full)
		out = append(out, &SkillTreeNode{
			Type: "skill", Name: info.DisplayNameOrDefault(), Path: rel, Abs: f.full,
			Writable: withinRoot(f.full, writableRoot), Info: info,
		})
	}
	return out
}

func scopeOf(root string) model.SkillScope {
	if isUnderHome(root) {
		return model.ScopeUser
	}
	return model.ScopeLocal
}

// slashRel 返回相对根目录的斜杠路径（跨平台回包统一用 /）。
func slashRel(root, full string) string {
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return filepath.Base(full)
	}
	return filepath.ToSlash(rel)
}

// withinRoot 判断 full 是否位于 root 之内（含 root 本身）。
func withinRoot(full, root string) bool {
	if root == "" {
		return false
	}
	f := filepath.Clean(full)
	r := filepath.Clean(root)
	if f == r {
		return true
	}
	rel, err := filepath.Rel(r, f)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// safePath 把「根目录 + 相对路径」收敛成一个绝对文件路径，并强制其仍在根目录内。
// 拒绝：空的/绝对的相对路径、含 .. 穿越、解析后逃出根目录。
func safePath(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	// Windows 上 "/etc/passwd" 不算 IsAbs（无盘符）但 FromSlash 后是根相对路径，
	// 与 root Join 会丢掉 root——必须显式拒掉任何以分隔符开头的输入。
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", fmt.Errorf("路径必须是相对于技能目录的相对路径")
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) ||
		filepath.IsAbs(clean) || strings.HasPrefix(clean, `/`) || strings.HasPrefix(clean, `\`) {
		return "", fmt.Errorf("路径不允许穿越或绝对路径")
	}
	absRoot := filepath.Clean(root)
	full := filepath.Join(absRoot, clean)
	if !withinRoot(full, absRoot) {
		return "", fmt.Errorf("路径超出技能目录范围")
	}
	return full, nil
}

// ResolveReadable 把前端传来的路径校验为「位于任一已配置技能根内」的 SKILL.md，
// 并返回是否可写。打开/查看允许只读来源（workspace / 用户级），保存/删除才走 ResolveEditable。
// 相对路径按主技能根解析，兼容前端只带相对 path 的场景。
func ResolveReadable(abs string, roots []string, writableRoot string) (string, bool, error) {
	full, err := resolveWithinRoots(abs, roots, writableRoot)
	if err != nil {
		return "", false, err
	}
	return full, withinRoot(full, writableRoot), nil
}

// resolveEditable 把前端传来的路径校验为「位于主技能根内」的 SKILL.md。
func ResolveEditable(abs string, roots []string, writableRoot string) (string, error) {
	full, err := resolveWithinRoots(abs, roots, writableRoot)
	if err != nil {
		return "", err
	}
	if !withinRoot(full, writableRoot) {
		return "", fmt.Errorf("该技能来自只读目录，不能在此编辑（可导出后另存到本机技能目录）")
	}
	return full, nil
}

// resolveWithinRoots 公共路径校验：SKILL.md 文件名 + 位于任一技能根内 + 绝对路径。
// 相对路径按主技能根解析（writableRoot），便于 tree 节点只给相对 path 时也能定位。
func resolveWithinRoots(abs string, roots []string, writableRoot string) (string, error) {
	if strings.TrimSpace(abs) == "" {
		return "", fmt.Errorf("缺少技能路径")
	}
	full := filepath.Clean(filepath.FromSlash(abs))
	// Windows 上 \tmp\... 这类盘内根相对路径 IsAbs=false，但已带分隔符、不能再 Join 到根上，
	// 否则会被当成相对路径送进 safePath 误拒；只要带前导分隔符就按绝对路径处理，最终仍过 roots 白名单。
	rooted := filepath.IsAbs(full) || strings.HasPrefix(full, "/") || strings.HasPrefix(full, `\`)
	if !rooted {
		base := strings.TrimSpace(writableRoot)
		if base == "" {
			return "", fmt.Errorf("技能路径必须是绝对路径")
		}
		joined, jerr := safePath(base, abs)
		if jerr != nil {
			return "", jerr
		}
		full = joined
	}
	if !strings.EqualFold(filepath.Base(full), "SKILL.md") {
		return "", fmt.Errorf("只能编辑 SKILL.md 文件")
	}
	inRoot := false
	for _, r := range roots {
		if withinRoot(full, r) {
			inRoot = true
			break
		}
	}
	if !inRoot {
		return "", fmt.Errorf("技能不在已配置的技能目录内")
	}
	return full, nil
}

// ReadSource 读取 SKILL.md 原文，并附解析后的元数据。可编辑技能恒在主技能目录（local 作用域）。
func ReadSource(abs string, maxNameLen, maxDescLen int) (string, *model.SkillInfo, error) {
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", nil, fmt.Errorf("读取技能失败: %v", err)
	}
	content := string(b)
	info, perr := ParseContent(content, abs, model.ScopeLocal, maxNameLen, maxDescLen)
	if perr != nil {
		return content, nil, perr
	}
	return content, info, nil
}

// writeSource 原子写：先写临时文件再改名，避免半截文件被扫描器读到。
func WriteSource(abs, content string) error {
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %v", err)
	}
	tmp := abs + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return fmt.Errorf("写入失败: %v", err)
	}
	if err := os.Rename(tmp, abs); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("落盘失败: %v", err)
	}
	return nil
}

// deleteSource 删除 SKILL.md，并向上清理因此变空的技能目录（止于技能根）。
func DeleteSource(abs, writableRoot string) error {
	if err := os.Remove(abs); err != nil {
		return fmt.Errorf("删除失败: %v", err)
	}
	dir := filepath.Dir(filepath.Clean(abs))
	root := filepath.Clean(writableRoot)
	for withinRoot(dir, root) && dir != root {
		entries, err := os.ReadDir(dir)
		if err == nil && len(entries) == 0 {
			_ = os.Remove(dir)
			dir = filepath.Dir(dir)
			continue
		}
		break
	}
	return nil
}

// createSkill 在可写技能根下新建 <dir>/<slug>/SKILL.md；source 为空时用模板。
func CreateSkill(writableRoot, relDir, displayName, source string, maxNameLen, maxDescLen int) (string, *model.SkillInfo, error) {
	slug := normalizeName(displayName, maxNameLen)
	if slug == "" {
		return "", nil, fmt.Errorf("技能名称不合法（需用小写字母/数字/连字符）")
	}
	dirRel := ""
	if strings.TrimSpace(relDir) != "" {
		// 目录段也要过一遍安全校验：只允许安全 slug 段，用 / 拼多级。
		segs := strings.Split(filepath.ToSlash(strings.TrimSpace(relDir)), "/")
		clean := []string{}
		for _, s := range segs {
			s = strings.TrimSpace(s)
			if s == "" || s == "." || s == ".." {
				continue
			}
			clean = append(clean, s)
		}
		dirRel = strings.Join(clean, "/")
	}
	rel := slug + "/SKILL.md"
	if dirRel != "" {
		rel = dirRel + "/" + rel
	}
	abs, err := safePath(writableRoot, rel)
	if err != nil {
		return "", nil, err
	}
	if _, statErr := os.Stat(abs); statErr == nil {
		return "", nil, fmt.Errorf("技能已存在: %s", rel)
	}
	content := source
	if strings.TrimSpace(content) == "" {
		content = TemplateSource(displayName)
	}
	if err := WriteSource(abs, content); err != nil {
		return "", nil, err
	}
	info, perr := ParseContent(content, abs, model.ScopeLocal, maxNameLen, maxDescLen)
	if perr != nil {
		return abs, nil, nil // 落盘成功但解析异常时不阻断，前端重拉会看到
	}
	return abs, info, nil
}

// TemplateSource 新建技能的 SKILL.md 初稿（表单字段齐全，正文给一段引导）。
func TemplateSource(displayName string) string {
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = "新技能"
	}
	return Serialize(&model.SkillInfo{
		Name: name, DisplayName: name, Description: "用一句话描述这个技能能做什么",
		UserInvocable: true, Enabled: true, Scope: model.ScopeLocal,
		Body: "# 技能说明\n\n在这里写下交给模型执行的指令正文。\n\n支持变量：$ARGUMENTS、$ARGUMENTS[0]、$N、${SKILL_DIR}、${SESSION_ID}。\n",
	})
}

// Serialize 把 SkillInfo + Body 序列化回 SKILL.md 文本（表单页签保存用）。
// 所有文本字段统一用块标量 |- 写出，保证含冒号/引号/多行时 Parser 都能原样读回。
func Serialize(info *model.SkillInfo) string {
	if info == nil {
		return ""
	}
	// name 字段恒写 slug（规范化后的标识），显示名放 metadata.display-name。
	// 否则中文/空格显示名会被 Parser 规范化成另一个 slug，保存一次名字就漂移一次。
	name := normalizeName(info.Name, MaxNameLen)
	if name == "" {
		name = "skill"
	}
	hasDisplay := strings.TrimSpace(info.DisplayName) != "" && info.DisplayName != name
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: " + yamlInline(name) + "\n")
	b.WriteString(yamlBlock("description", info.Description))
	if hasDisplay || strings.TrimSpace(info.ShortDescription) != "" || strings.TrimSpace(info.Author) != "" {
		b.WriteString("metadata:\n")
		if hasDisplay {
			b.WriteString("  display-name: " + yamlInline(info.DisplayName) + "\n")
		}
		if strings.TrimSpace(info.ShortDescription) != "" {
			b.WriteString("  short-description: " + yamlInline(info.ShortDescription) + "\n")
		}
		if strings.TrimSpace(info.Author) != "" {
			b.WriteString("  author: " + yamlInline(info.Author) + "\n")
		}
	}
	if strings.TrimSpace(info.ArgumentHint) != "" {
		b.WriteString(yamlBlock("argument-hint", info.ArgumentHint))
	}
	if strings.TrimSpace(info.WhenToUse) != "" {
		b.WriteString(yamlBlock("when-to-use", info.WhenToUse))
	}
	b.WriteString("user-invocable: " + boolStr(info.UserInvocable) + "\n")
	b.WriteString("disable-model-invocation: " + boolStr(info.DisableModelInvocation) + "\n")
	if len(info.Examples) > 0 {
		b.WriteString("examples:\n")
		for _, e := range info.Examples {
			b.WriteString("  - " + yamlInline(e) + "\n")
		}
	}
	b.WriteString("---\n\n")
	b.WriteString(info.Body)
	if !strings.HasSuffix(info.Body, "\n") {
		b.WriteString("\n")
	}
	return b.String()
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// yamlInline 单行标量：包一层双引号。Parser 的 unquote 只剥首尾引号、不做反转义，
// 所以这里也绝不写入反斜杠转义——原文原样包进去，读回来才不失真。换行压成空格避免破坏行解析。
func yamlInline(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	return `"` + s + `"`
}

// yamlBlock 块标量：用 |- 保留多行，每行缩进两空格。空值写一行的空串。
func yamlBlock(key, value string) string {
	value = strings.ReplaceAll(value, "\r", "")
	if strings.TrimSpace(value) == "" {
		return key + ": \"\"\n"
	}
	var b strings.Builder
	b.WriteString(key + ": |-\n")
	for _, line := range strings.Split(value, "\n") {
		b.WriteString("  " + line + "\n")
	}
	return b.String()
}
