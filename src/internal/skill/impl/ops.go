package impl

// 本文件是「技能编辑器右键菜单」的写侧动作实现：目录增删改名、副本、在资源管理器中定位、
// 以及从 URL / zip 安装一整份技能（含 scripts / references 等附属文件）。
//
// 安全边界与 writer.go 一致：所有落盘都经 safePath 收敛到可写技能根，绝不跟随输入里的
// 绝对路径 / .. 穿越；删除只允许删技能根内的子目录，不能删根本身。
// 与 writer.go 的分工：那边管「一份 SKILL.md」的读写，这边管「一整个技能目录」。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/skill/model"
)

// resolveAnyWithinRoots 校验任意路径（目录或文件）落在已配置技能根内；只接受绝对路径。
// 相对路径在这里一律拒绝：右键菜单传的是目录树节点的 abs，含糊的按根解析反而容易点错目标。
func resolveAnyWithinRoots(abs string, roots []string) (string, error) {
	if strings.TrimSpace(abs) == "" {
		return "", fmt.Errorf("缺少路径")
	}
	full := filepath.Clean(filepath.FromSlash(abs))
	rooted := filepath.IsAbs(full) || strings.HasPrefix(full, "/") || strings.HasPrefix(full, `\`)
	if !rooted {
		return "", fmt.Errorf("路径必须是技能目录内的绝对路径")
	}
	for _, r := range roots {
		if withinRoot(full, r) {
			return full, nil
		}
	}
	return "", fmt.Errorf("路径不在已配置的技能目录内")
}

// RelDirUnderRoot 把右键菜单传来的「父目录绝对路径」换算成相对可写技能根的斜杠路径。
// 前端只认树节点的 abs，让它手算 rel 容易在 Windows 盘符 / 大小写上漂移；统一在后端算。
// 空串代表技能根本身；父目录可以还不存在（新建技能时会顺带 MkdirAll）。
func RelDirUnderRoot(writableRoot, parentAbs string) (string, error) {
	root := filepath.Clean(writableRoot)
	if strings.TrimSpace(parentAbs) == "" {
		return "", nil
	}
	full := filepath.Clean(filepath.FromSlash(parentAbs))
	if !filepath.IsAbs(full) && !strings.HasPrefix(full, "/") && !strings.HasPrefix(full, `\`) {
		return "", fmt.Errorf("父目录必须是技能目录内的绝对路径")
	}
	if !withinRoot(full, root) {
		return "", fmt.Errorf("父目录不在主技能目录内")
	}
	if full == root {
		return "", nil
	}
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("父目录不在主技能目录内")
	}
	return filepath.ToSlash(rel), nil
}

// RevealDir 算出「在资源管理器中打开」的目标目录：传文件则开它所在目录，传目录则开目录本身。
// 只读来源也允许定位（查看文件所在位置不修改任何东西），但仍限制在已配置技能根内。
func RevealDir(abs string, roots []string) (string, error) {
	full, err := resolveAnyWithinRoots(abs, roots)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(full)
	if err != nil {
		return "", fmt.Errorf("路径不存在: %v", err)
	}
	if !st.IsDir() {
		return filepath.Dir(full), nil
	}
	return full, nil
}

// MkdirSkill 在可写技能根下新建一层或多层目录；空目录也会出现在目录树里，便于右键继续建技能。
func MkdirSkill(writableRoot, relDir string) (string, error) {
	rel := strings.TrimSpace(relDir)
	if rel == "" {
		return "", fmt.Errorf("目录名不能为空")
	}
	abs, err := safePath(writableRoot, rel)
	if err != nil {
		return "", err
	}
	if abs == filepath.Clean(writableRoot) {
		return "", fmt.Errorf("不能创建技能根目录本身")
	}
	if st, statErr := os.Stat(abs); statErr == nil && !st.IsDir() {
		return "", fmt.Errorf("同名文件已存在: %s", rel)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %v", err)
	}
	return abs, nil
}

// DeleteSkillDir 删除可写技能根内的一个子目录（含其下全部技能）；根本身与只读来源一律拒绝。
func DeleteSkillDir(abs, writableRoot string) error {
	full := filepath.Clean(abs)
	root := filepath.Clean(writableRoot)
	if full == root || !withinRoot(full, root) {
		return fmt.Errorf("只能删除主技能目录内的子目录")
	}
	st, err := os.Lstat(full)
	if err != nil {
		return fmt.Errorf("路径不存在: %v", err)
	}
	if !st.IsDir() {
		return fmt.Errorf("不是目录，请用「删除技能」")
	}
	if err := os.RemoveAll(full); err != nil {
		return fmt.Errorf("删除目录失败: %v", err)
	}
	return nil
}

// RenameEntry 重命名一个技能目录或普通目录；技能会同步改写 frontmatter 的 name，
// 否则目录名变了、工具名还是旧的，注册表里会出现两个不一致的入口。
func RenameEntry(abs, newName, writableRoot string, maxNameLen, maxDescLen int) (string, *model.SkillInfo, error) {
	full, err := resolveAnyWithinRoots(abs, []string{writableRoot})
	if err != nil {
		return "", nil, err
	}
	root := filepath.Clean(writableRoot)
	dir := full
	if strings.EqualFold(filepath.Base(full), "SKILL.md") {
		dir = filepath.Dir(full)
	}
	if dir == root || !withinRoot(dir, root) {
		return "", nil, fmt.Errorf("只能重命名主技能目录内的技能或子目录")
	}
	if st, statErr := os.Stat(dir); statErr != nil || !st.IsDir() {
		return "", nil, fmt.Errorf("目标不是有效目录")
	}
	slug := normalizeName(newName, maxNameLen)
	if slug == "" {
		return "", nil, fmt.Errorf("名称不合法（需小写字母/数字/连字符）")
	}
	target := filepath.Join(filepath.Dir(dir), slug)
	if target == dir {
		return target, nil, nil
	}
	if _, statErr := os.Stat(target); statErr == nil {
		return "", nil, fmt.Errorf("同名目录已存在: %s", slug)
	}
	if err := os.Rename(dir, target); err != nil {
		return "", nil, fmt.Errorf("重命名失败: %v", err)
	}
	skillFile := filepath.Join(target, "SKILL.md")
	if _, statErr := os.Stat(skillFile); statErr != nil {
		return target, nil, nil // 普通目录，没有技能文件
	}
	src, rerr := os.ReadFile(skillFile)
	if rerr != nil {
		return target, nil, nil
	}
	if werr := WriteSource(skillFile, rewriteFrontmatterName(string(src), slug)); werr != nil {
		return target, nil, nil
	}
	_, info, perr := ReadSource(skillFile, maxNameLen, maxDescLen)
	if perr != nil {
		return target, nil, nil
	}
	return skillFile, info, nil
}

// rewriteFrontmatterName 只改 frontmatter 里顶层那一行 name，其余字节原样保留，
// 避免整体 Serialize 把用户自定义字段/注释冲掉。
func rewriteFrontmatterName(src, name string) string {
	lines := strings.Split(src, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return src
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			break
		}
		if strings.HasPrefix(lines[i], "name:") {
			lines[i] = "name: " + yamlInline(name)
			return strings.Join(lines, "\n")
		}
	}
	return src
}

// CopySkill 复制一整个技能目录（含附属文件）为新名字，并改写 name。
func CopySkill(abs, newName, writableRoot, relDir string, maxNameLen, maxDescLen int) (string, *model.SkillInfo, error) {
	full, err := resolveAnyWithinRoots(abs, []string{writableRoot})
	if err != nil {
		return "", nil, err
	}
	srcDir := full
	if strings.EqualFold(filepath.Base(full), "SKILL.md") {
		srcDir = filepath.Dir(full)
	}
	if srcDir == filepath.Clean(writableRoot) || !withinRoot(srcDir, writableRoot) {
		return "", nil, fmt.Errorf("只能复制主技能目录内的技能")
	}
	slug := normalizeName(newName, maxNameLen)
	if slug == "" {
		return "", nil, fmt.Errorf("名称不合法（需小写字母/数字/连字符）")
	}
	rel := slug + "/_probe_"
	if d := strings.TrimSpace(relDir); d != "" {
		rel = filepath.ToSlash(d) + "/" + rel
	}
	probe, err := safePath(writableRoot, rel)
	if err != nil {
		return "", nil, err
	}
	dstDir := filepath.Dir(probe)
	if _, statErr := os.Stat(dstDir); statErr == nil {
		return "", nil, fmt.Errorf("同名技能已存在: %s", slug)
	}
	files, err := readDirFiles(srcDir)
	if err != nil {
		return "", nil, err
	}
	// 副本必须连 frontmatter 的 name 一起改：目录名换了而工具名还是旧的，
	// 注册表里会出现两个名字不一致的入口。其余字节原样保留。
	if src, ok := files["SKILL.md"]; ok {
		files["SKILL.md"] = []byte(rewriteFrontmatterName(string(src), slug))
	}
	written, err := writeSkillFiles(writableRoot, relDir, slug, files, false, maxNameLen, maxDescLen)
	if err != nil {
		_ = os.RemoveAll(dstDir)
		return "", nil, err
	}
	info := written.Info
	return written.SkillFile, info, nil
}

// readDirFiles 递归读出目录里的普通文件（跳过符号链接，避免把根外文件带进来）。
func readDirFiles(dir string) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return rerr
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		out[filepath.ToSlash(rel)] = b
		return nil
	})
	return out, err
}

// InstalledSkill 一次安装的落盘结果。
type InstalledSkill struct {
	SkillFile string
	Files     []string
	Info      *model.SkillInfo
}

// InstallSkillFiles 把一组「技能目录内相对路径 → 内容」落盘成一份技能。
// files 里必须有一枚 SKILL.md；允许 zip 里带一层外层目录前缀（GitHub 下载包的惯例），
// 由 normalizeSkillFiles 统一剥掉。
func InstallSkillFiles(writableRoot, relDir, preferredName string, files map[string][]byte,
	overwrite bool, maxNameLen, maxDescLen int) (*InstalledSkill, error) {
	norm, err := normalizeSkillFiles(files)
	if err != nil {
		return nil, err
	}
	src, ok := norm["SKILL.md"]
	if !ok {
		return nil, fmt.Errorf("安装包里找不到 SKILL.md")
	}
	info, perr := ParseContent(string(src), "SKILL.md", model.ScopeLocal, maxNameLen, maxDescLen)
	if perr != nil {
		return nil, fmt.Errorf("SKILL.md 解析失败: %v", perr)
	}
	name := normalizeName(preferredName, maxNameLen)
	if name == "" {
		name = normalizeName(info.Name, maxNameLen)
	}
	if name == "" {
		return nil, fmt.Errorf("无法确定技能名称（SKILL.md 缺 name，且未指定名称）")
	}
	// 指定名称时用新名字重写 frontmatter，保证目录名与工具名一致。
	if preferredName != "" && name != info.Name {
		norm["SKILL.md"] = []byte(rewriteFrontmatterName(string(src), name))
	}
	return writeSkillFiles(writableRoot, relDir, name, norm, overwrite, maxNameLen, maxDescLen)
}

const maxInstallFiles = 300
const maxInstallTotal = 8 << 20 // 单份技能总大小上限 8MB

// writeSkillFiles 真正的落盘：每个相对路径都过 safePath，总量/文件数封顶。
func writeSkillFiles(writableRoot, relDir, slug string, files map[string][]byte,
	overwrite bool, maxNameLen, maxDescLen int) (*InstalledSkill, error) {
	base := slug
	if d := strings.TrimSpace(relDir); d != "" {
		base = filepath.ToSlash(strings.TrimSpace(d)) + "/" + slug
	}
	total := 0
	for _, b := range files {
		total += len(b)
	}
	if len(files) > maxInstallFiles || total > maxInstallTotal {
		return nil, fmt.Errorf("安装包过大（%d 个文件 / %d 字节）", len(files), total)
	}
	first, err := safePath(writableRoot, base+"/SKILL.md")
	if err != nil {
		return nil, err
	}
	dstDir := filepath.Dir(first)
	if _, statErr := os.Stat(dstDir); statErr == nil {
		if !overwrite {
			return nil, fmt.Errorf("技能已存在: %s（可勾选覆盖）", slug)
		}
		if derr := os.RemoveAll(dstDir); derr != nil {
			return nil, fmt.Errorf("清理旧技能失败: %v", derr)
		}
	}
	out := &InstalledSkill{SkillFile: first, Files: []string{}}
	for rel, b := range files {
		abs, err := safePath(writableRoot, base+"/"+rel)
		if err != nil {
			_ = os.RemoveAll(dstDir)
			return nil, err
		}
		if err := WriteSource(abs, string(b)); err != nil {
			_ = os.RemoveAll(dstDir)
			return nil, err
		}
		out.Files = append(out.Files, abs)
	}
	_, info, perr := ReadSource(first, maxNameLen, maxDescLen)
	if perr == nil {
		out.Info = info
	}
	return out, nil
}

// normalizeSkillFiles 剥掉 zip 常见的外层目录（repo-main/… / skills/pdf/…），
// 并把键收敛成「相对技能根」的斜杠路径；拒绝任何穿越 / 绝对路径条目。
func normalizeSkillFiles(files map[string][]byte) (map[string][]byte, error) {
	skillKey := ""
	for k := range files {
		if strings.EqualFold(filepath.ToSlash(filepath.Base(k)), "SKILL.md") {
			if skillKey == "" || len(k) < len(skillKey) {
				skillKey = k
			}
		}
	}
	if skillKey == "" {
		return nil, fmt.Errorf("安装包里找不到 SKILL.md")
	}
	prefix := pathDirSlash(skillKey)
	out := map[string][]byte{}
	for k, v := range files {
		rel := filepath.ToSlash(k)
		// 先按原始键判一次：只查剥掉外层前缀之后的 rel 会漏掉前缀里的 ..，
		// 那种条目虽然落盘时不会逃逸，但属于明显的恶意输入，整包拒掉更干净。
		if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || strings.ContainsAny(rel, `\:`) {
			return nil, fmt.Errorf("安装包含非法路径: %s", k)
		}
		for _, seg := range strings.Split(rel, "/") {
			if seg == ".." {
				return nil, fmt.Errorf("安装包含非法路径: %s", k)
			}
		}
		if prefix != "" {
			if !strings.HasPrefix(rel, prefix+"/") {
				continue // 包里其它技能，先只装 SKILL.md 最浅的这一份
			}
			rel = rel[len(prefix)+1:]
		}
		rel = strings.TrimPrefix(rel, "./")
		if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) ||
			strings.Contains(rel, "..") || strings.ContainsAny(rel, `\:`) {
			return nil, fmt.Errorf("安装包含非法路径: %s", k)
		}
		clean := filepath.ToSlash(filepath.Clean(rel))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("安装包含非法路径: %s", k)
		}
		out[clean] = v
	}
	if _, ok := out["SKILL.md"]; !ok {
		return nil, fmt.Errorf("安装包里找不到 SKILL.md")
	}
	return out, nil
}

func pathDirSlash(p string) string {
	s := filepath.ToSlash(p)
	i := strings.LastIndex(s, "/")
	if i < 0 {
		return ""
	}
	return s[:i]
}
