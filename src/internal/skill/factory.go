package skill

import (
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/skill/impl"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
)

// Create 按配置装配注册表（不扫盘）。需显式调用 SkillRegistry.Start()。
// 对应 Java SkillFactory.create(ConfigService)。
func Create(cfg config.ConfigService) spi.SkillRegistry {
	return impl.Create(cfg)
}

// CreateRoots 按指定发现目录装配注册表（不扫盘）。
// 对应 Java SkillFactory.create(List<Path>, boolean)。
func CreateRoots(roots []string, enabled bool) spi.SkillRegistry {
	return impl.CreateRoots(roots, enabled)
}

// Roots 当前的发现目录（已去重、绝对化）。
// 对应 Java SkillFactory.roots(ConfigService)。
func Roots(cfg config.ConfigService) []string {
	return impl.ResolveRoots(cfg)
}

// ScanDepth 目录递归扫描深度上限。
// 对应 Java SkillFactory.scanDepth()。
func ScanDepth() int {
	return impl.ScanDepth
}

// Start 装配并扫盘；失败降级为「空注册表」而非抛异常（技能缺失不应阻断服务启动）。
// 对应 Java SkillFactory.start(ConfigService)。
func Start(cfg config.ConfigService) spi.SkillRegistry {
	reg := Create(cfg)
	func() {
		defer func() { _ = recover() }() // 兜底整体异常，绝不冒泡阻断启动
		reg.Start()
	}()
	return reg
}
