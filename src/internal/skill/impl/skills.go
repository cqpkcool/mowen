package impl

import (
	"os"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
)

// Skills 翻译 Java com.mowen.chatroom.skill.internal.Skills 的装配职责：
// 按运行期路径装配 SkillRegistry。与 McpServers 对称。
//
// 发现顺序（后者不覆盖前者，重名以先加载者为准）：
//  1. <rootDir>/skills —— 本机主目录，前端「技能维护」的落盘位置；
//  2. <workspace>/.mowen/skills、<workspace>/.agents/skills —— 随工作区走的项目级技能；
//  3. ~/.agents/skills —— 用户级共享技能。
//
// ScanDepth 目录递归扫描深度上限，避免在大工作区里深挖。对应 Java Skills.SCAN_DEPTH。
const ScanDepth = 5

// Create 按配置装配注册表（不扫盘）。对应 Java Skills.create(ConfigService)。
func Create(cfg config.ConfigService) spi.SkillRegistry {
	roots := ResolveRoots(cfg)
	loaders := make([]spi.SkillLoader, 0, len(roots))
	for _, root := range roots {
		loaders = append(loaders, NewFileSystemSkillLoaderWithLimit(
			root, ScanDepth, cfg.SkillMaxNameLen(), cfg.SkillMaxDescLen()))
	}
	return NewDefaultSkillRegistry(true, loaders, &DefaultSkillRenderer{})
}

// CreateRoots 按指定发现目录装配注册表（不扫盘）。对应 Java Skills.create(List<Path>, boolean)。
func CreateRoots(roots []string, enabled bool) spi.SkillRegistry {
	renderer := &DefaultSkillRenderer{}
	loaders := make([]spi.SkillLoader, 0, len(roots))
	for _, root := range roots {
		loaders = append(loaders, NewFileSystemSkillLoader(root, ScanDepth))
	}
	return NewDefaultSkillRegistry(enabled, loaders, renderer)
}

// ResolveRoots 解析发现目录（去重、绝对化）。对应 Java Skills.resolveRoots(ConfigService)。
func ResolveRoots(cfg config.ConfigService) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		if raw == "" {
			return
		}
		abs := raw
		if !filepath.IsAbs(raw) {
			if a, err := filepath.Abs(raw); err == nil {
				abs = a
			}
		}
		abs = filepath.Clean(abs)
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	add(cfg.SkillsDir())

	if ws := cfg.Workspace(); ws != "" {
		add(filepath.Join(ws, ".mowen/skills"))
		add(filepath.Join(ws, ".agents/skills"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".agents/skills"))
	}
	return out
}
