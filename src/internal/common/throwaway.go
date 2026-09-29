package common

// Package common 里这一族只有一个问题：「这条 exe 是不是跑完就没了的构建产物」。
//
// 它被并到一处是有实测依据的，不是讲究整洁。这个问题在产品里有两个下游，两边后果的量级差得很远：
//   - 登录项那一侧（autostart.NotPinnable）拿它决定「登记了也白登记」，判错的代价是多一枚死图标；
//   - 数据根那一侧（config.defaultRootDir）拿它决定「这份 exe 算不算安装位置」，判错是把这个人
//     的全部数据钉进一个 `go clean -cache` 就能带走的目录，而且每改一次代码换一个目录 = 换一套数据。
//
// 在并成这一处之前，两边各写了一份、口径还不一样：autostart 认 %TEMP% **或** 任一段以 go-build 开头，
// config 只认 %TEMP%。于是同一个 exe 会得到两个相反的答案，而答案更松的那一侧恰好是管数据根的那一侧。
// 触发条件真机量过（drive64，2026-09-28）：`go env` 的 GOTMPDIR 一设，`go run` 那份可执行文件就不再落在
// %TEMP% 下面，而是落在构建缓存里 —— 实测读数
//
//	C:\Users\alen\AppData\Local\go-build\f9\f9029a5181ab794484c4456bc166687a15061058ac3863c33cffd5da6ffd3fc3-d\probe.exe
//	os.TempDir() = C:\Users\alen\AppData\Local\Temp
//
// 也就是说「不在 %TEMP% 下」和「不是构建产物」这两件事本来就不等价，只看 %TEMP% 的那一份判据
// 从今天起就没资格单独决定数据根落在哪儿。

import (
	"os"
	"strings"
)

// ThrowawayBuildDir 判一条 exe 路径是不是「跑完就没了」的构建产物：
// go run / go build 落在临时目录或 go-build 缓存里的二进制，会在下一次开机之前消失。
//
// 纯函数：两份宿主事实（exePath、tempDir）都从外面递进来，两侧的用例都能在测里构造，
// 不需要真去跑一次 go run。拿不到 exe 位置（空串）按「跑完就没」处理 —— 宁可不登记、
// 也不把数据根钉到一个不存在的地方。
//
// 分隔符与大小写先折成可跨平台比较的形态：Windows 大小写不敏感，注册表里存的是反斜杠，
// 而三平台的用例又都得在同一台 Windows 主机上构造。
func ThrowawayBuildDir(exePath, tempDir string) bool {
	p := foldPathForCompare(exePath)
	if p == "" {
		return true
	}
	// 尾分隔符要先削掉再补一个：`C:\Temp` 是 `C:\Temporary\x` 的字符串前缀却不是目录前缀，
	// 少了这道分隔符，装在 D:\temp 下的正经安装会被当成临时目录。
	if tmp := strings.TrimSuffix(foldPathForCompare(tempDir), "/"); tmp != "" && strings.HasPrefix(p, tmp+"/") {
		return true
	}
	// go run / go build 的落点形如 …/go-build3012/b001/exe/server（或缓存目录 …/go-build/…），
	// 目录名后面跟着随机后缀，所以按「某一段以 go-build 开头」判，而不是匹配整串。
	// 按前缀判的已知代价：正经装在 …\go-builder\ 这类目录里的 exe 会被一并认成产物 —— 那个方向是
	// 安全的（登录项少一枚、数据根退回按 cwd 那一份），反过来的代价才是把数据钉进会被回收的目录。
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, "go-build") {
			return true
		}
	}
	return false
}

// LooksLikeThrowawayBuild 是 ThrowawayBuildDir 的本机版：临时目录那份事实取 os.TempDir。
// 要能构造的判据请直调 ThrowawayBuildDir。
func LooksLikeThrowawayBuild(exePath string) bool {
	return ThrowawayBuildDir(exePath, os.TempDir())
}

// foldPathForCompare 把路径折成小写正斜杠形态，只为比较，不回写任何地方。
func foldPathForCompare(p string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
}
