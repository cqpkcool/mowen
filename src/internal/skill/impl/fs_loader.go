package impl

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/skill/model"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
)

// FileSystemSkillLoader 文件系统 Skill 加载器：递归扫描某根目录下的 SKILL.md 并解析。
// 对应 Java com.mowen.chatroom.skill.internal.FileSystemSkillLoader
// （grok-build 的 find_skill_paths + walk_for_skill_md）。
//
// 作用域由根目录位置推导：用户主目录下为 USER，否则 LOCAL。
type FileSystemSkillLoader struct {
	root      string
	maxDepth  int
	maxNameLen int
	maxDescLen int
	scope     model.SkillScope
}

// NewFileSystemSkillLoader 使用内置默认上限（非配置路径，如纯测试 / 无 ConfigService 场景）。
// 对应 Java FileSystemSkillLoader(Path, int)。
func NewFileSystemSkillLoader(root string, maxDepth int) *FileSystemSkillLoader {
	return NewFileSystemSkillLoaderWithLimit(root, maxDepth, MaxNameLen, MaxDescLen)
}

// NewFileSystemSkillLoaderWithLimit 上限由配置层注入（便于运维调参）。
// 对应 Java FileSystemSkillLoader(Path, int, int, int)。
func NewFileSystemSkillLoaderWithLimit(base string, maxDepth, maxNameLen, maxDescLen int) *FileSystemSkillLoader {
	scope := model.ScopeLocal
	if isUnderHome(base) {
		scope = model.ScopeUser
	}
	return &FileSystemSkillLoader{
		root:       base,
		maxDepth:   maxDepth,
		maxNameLen: maxNameLen,
		maxDescLen: maxDescLen,
		scope:      scope,
	}
}

// Load 加载本来源下的全部 skill。解析失败的项跳过，不阻断其它 skill。
// 对应 Java FileSystemSkillLoader.load()。
func (l *FileSystemSkillLoader) Load() []spi.Skill {
	out := []spi.Skill{}
	if l.root == "" {
		return out
	}
	info, err := os.Stat(l.root)
	if err != nil || !info.IsDir() {
		return out
	}
	files := []string{}
	l.walk(l.root, 0, &files)
	for _, f := range files {
		info, perr := ParseWithLimit(f, l.scope, l.maxNameLen, l.maxDescLen)
		if perr != nil {
			// 单个解析失败不要阻断其它 skill
			common.LogOf("FileSystemSkillLoader").Errorf("跳过无法解析的 skill: %s -> %v", f, perr)
			continue
		}
		out = append(out, NewDefaultSkill(info, nil)) // 渲染器由注册表统一注入
	}
	return out
}

func (l *FileSystemSkillLoader) walk(dir string, depth int, acc *[]string) {
	if depth > l.maxDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	dirs := []string{}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			dirs = append(dirs, full)
		} else if e.Name() == "SKILL.md" {
			*acc = append(*acc, full)
		}
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		l.walk(d, depth+1, acc)
	}
}

// isUnderHome 判断路径是否位于用户主目录下。对应 Java isUnderHome(Path)。
func isUnderHome(p string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	abs = filepath.Clean(abs)
	homeAbs := filepath.Clean(home)
	rel, err := filepath.Rel(homeAbs, abs)
	if err != nil {
		return false
	}
	return rel != ".." && !filepath.IsAbs(rel)
}
