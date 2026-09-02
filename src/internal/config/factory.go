package config

import "strings"

// Create 由数据根目录构造配置服务。
func Create(rootDir string) ConfigService { return NewAiManagementConfig(rootDir) }

// CreateFromArgs 解析命令行参数并构造配置服务。
//
// 支持 --rootDir / --debugLog / --logSampling，后两者转成系统属性交给实现读取。
func CreateFromArgs(args []string) ConfigService {
	applyCliDebugLog(args)
	applyCliLogSampling(args)
	return NewAiManagementConfig(ResolveRootDir(args))
}

// applyCliDebugLog 把 --debugLog / --debugLog=true|false 转成系统属性。
func applyCliDebugLog(args []string) {
	for _, a := range args {
		if a == "--debugLog" {
			SetSysProp("ai.debug.log", "true")
		} else if strings.HasPrefix(a, "--debugLog=") {
			SetSysProp("ai.debug.log", strings.TrimPrefix(a, "--debugLog="))
		}
	}
}

// applyCliLogSampling 把 --logSampling / --logSampling=true|false 转成系统属性。
func applyCliLogSampling(args []string) {
	for _, a := range args {
		if a == "--logSampling" {
			SetSysProp("ai.log.sampling", "true")
		} else if strings.HasPrefix(a, "--logSampling=") {
			SetSysProp("ai.log.sampling", strings.TrimPrefix(a, "--logSampling="))
		}
	}
}
