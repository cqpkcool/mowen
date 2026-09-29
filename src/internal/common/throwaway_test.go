package common

// 这条判据是「跑完就没了的构建产物」在整个仓库里的唯一出处（config 定数据根、autostart 定
// 登录项都调它）。测试因此分两层：一层算判据本身，一层钉「两边真的在调这一份、没有第二份」。
// 判据错一格只是路径不好看；接线断了则是同一个 exe 有两个答案，而且往往松的那一侧在管数据。

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// drive64 真机量到的形状：GOTMPDIR 一设，go run 的 exe 就不再落在 %TEMP% 下面，
// 而是落在构建缓存里。只盯 %TEMP% 的判据会把它当安装位置 ⇒ 数据根钉进 go clean -cache 带得走的目录。
const measuredCacheShape = `C:\Users\alen\AppData\Local\go-build\f9\f9029a5181ab794484c4456bc166687a15061058ac3863c33cffd5da6ffd3fc3-d\server.exe`

func TestThrowawayBuildDirRecognisesBothThrowawayShapes(t *testing.T) {
	const userTemp = `C:\Users\alen\AppData\Local\Temp`
	throwaway := []struct{ name, exe, temp string }{
		{"临时目录下面那一份（go run 的缺省落点）", userTemp + `\go-build917753501\b001\exe\server.exe`, userTemp},
		{"临时目录本身（exe 直接写在 %TEMP% 根上）", userTemp + `\server.exe`, userTemp},
		{"构建缓存里那一份：不在 %TEMP% 下，靠 go-build 那一段认", measuredCacheShape, userTemp},
		{"mac/linux 的 go run 落点（/T/go-build12/…）", "/var/folders/zz/T/go-build12/b001/exe/server", "/tmp"},
		{"临时目录带尾分隔符：削掉再比，不是拼出双斜杠", userTemp + `\x\server.exe`, userTemp + `\`},
		// Windows 大小写不敏感，注册表里存的是反斜杠：这两条不等价于「不是同一个目录」。
		{"临时目录与 exe 大小写不一致：同一个目录还是同一个目录", `C:\TEMP\x\server.exe`, `c:\temp`},
		{"exe 用正斜杠写、临时目录用反斜杠写：分隔符不归一就比不上", `C:/Users/alen/AppData/Local/Temp/go-build1/server.exe`, userTemp},
		{"拿不到 exe 位置（空串）：按跑完就没处理，不当安装位置", "", userTemp},
		{"只有空格的 exe：同上", "   ", userTemp},
		// 这一条不是「想要的行为」，是判据的**已知代价**，所以钉成用例而不是删掉：段名按前缀匹配，
		// 真把应用装进 D:\Apps\go-builder\ 这种目录会被一并认成产物。代价的方向是安全的 ——
		// 登录项少一枚图标、数据根退回按 cwd 那份（今天的样子），都不是把数据钉进会被回收的目录。
		{"以 go-build 起头的正经目录：一并认成产物（已知代价，方向安全）", `D:\Apps\go-builder\server.exe`, userTemp},
	}
	for _, tc := range throwaway {
		t.Run(tc.name, func(t *testing.T) {
			if !ThrowawayBuildDir(tc.exe, tc.temp) {
				t.Errorf("%q（临时目录 %q）该被认成跑完就没了的构建产物", tc.exe, tc.temp)
			}
		})
	}
}

func TestThrowawayBuildDirKeepsRealInstallLocations(t *testing.T) {
	const userTemp = `C:\Users\alen\AppData\Local\Temp`
	installed := []struct{ name, exe, temp string }{
		{"安装目录里的 exe", `D:\tools\mowen\server.exe`, userTemp},
		// 「看着像其实不是」那一类：少了分隔符这道闸，装在 D:\temp 下的正经安装会被当成临时目录。
		{"临时目录只是字面起头相同（C:\\Temporary）", `C:\Temporary\mowen\server.exe`, `C:\Temp`},
		{"名字里带 -build 但不以 go-build 起头的目录", `D:\Apps\mowen-build\server.exe`, userTemp},
		{"UNC 路径", `\\nas\tools\mowen\server.exe`, userTemp},
		{"unix 安装位置", "/opt/mowen/server", "/tmp"},
		{"没有「临时目录」这份事实时不瞎猜", `D:\mowen\server.exe`, ""},
	}
	for _, tc := range installed {
		t.Run(tc.name, func(t *testing.T) {
			if ThrowawayBuildDir(tc.exe, tc.temp) {
				t.Errorf("%q 是正常安装路径，不该被拒（否则数据根会退回 cwd、登录项登记不上）", tc.exe)
			}
		})
	}
}

// 本机版只许做一件事：把 os.TempDir 那份事实递进去。判据抄第二份的话，这条就会和上面那些用例分叉。
func TestLooksLikeThrowawayBuildOnlyInjectsTheHostFact(t *testing.T) {
	if got := LooksLikeThrowawayBuild(measuredCacheShape); !got {
		t.Error("本机版认不出构建缓存那份 exe：说明它没在调唯一出处那条判据")
	}
	if LooksLikeThrowawayBuild(`D:\Apps\Mowen\server.exe`) {
		t.Error("本机版把安装目录的 exe 拒了")
	}
	// 递进去的必须是**真的**那份临时目录：拿本机 os.TempDir 拼一条 exe 路径（不必落盘），
	// 认不出来就是接的是常量或别处读的那一份。
	if host := filepath.Join(os.TempDir(), "server.exe"); !LooksLikeThrowawayBuild(host) {
		t.Errorf("本机临时目录下面那份 %q 该被认成跑完就没", host)
	}
}

// os.TempDir 与判据的接线也要钉一条：把 LooksLikeThrowawayBuild 里的 os.TempDir() 划掉换成常量，
// 上面几格照样绿（它们用的是注入版），生产路径却再也不认得本机临时目录了。
// 比的是正则不是字面串：同一句调用被 gofmt 拆成多行不算接线断了。
func TestLooksLikeThrowawayBuildWiresTheRealTempDir(t *testing.T) {
	src := stripCommentsForFence(readSiblingForFence(t, "common", "throwaway.go"))
	if !regexp.MustCompile(`ThrowawayBuildDir\(\s*exePath\s*,\s*os\.TempDir\(\s*\)\s*,?\s*\)`).MatchString(src) {
		t.Error("LooksLikeThrowawayBuild 没把本机临时目录那份事实递给 ThrowawayBuildDir")
	}
}
