package tray

// 「这张黑窗归谁」的判定用例（纯函数，三个平台都跑）。
//
// 为什么不写成行为测试：藏窗口动的是**当前进程**的控制台，在 `go test` 里调它就是把开发机
// 那个终端窗口变没（口径见 console_windows_test.go 的包头注释）。而判定的全部内容就是
// 「名单里有几个 PID、是不是我们自己」，一张表就钉得住 —— 钉不住的那一半（GetConsoleProcessList
// 到底怎么调）在 winapi_windows.go 的注释里，且由真机复验补一次实测。

import "testing"

func TestConsoleIsOwn(t *testing.T) {
	const self = uint32(4242)
	for _, tc := range []struct {
		name     string
		attached []uint32
		want     bool
	}{
		{"只有我们自己（资源管理器双击、登录项拉起）", []uint32{self}, true},
		{"同一个 PID 重复出现", []uint32{self, self}, true},
		{"cmd 还挂着（开发者在终端里跑）", []uint32{99, self}, false},
		{"powershell 在我们之后挂上来", []uint32{self, 77}, false},
		{"名单是空的（API 失败也算）", nil, false},
		{"名单里根本没有我们", []uint32{1, 2}, false},
	} {
		if got := consoleIsOwn(self, tc.attached); got != tc.want {
			t.Errorf("%s：consoleIsOwn(%v)=%v，应为 %v", tc.name, tc.attached, got, tc.want)
		}
	}
}

// TestConsoleIsOwnKeepsTheDevMachine 把这一族的**存在理由**单独钉一格。
//
// 判据反了（把「还有别人」当成可以藏）时的后果不是难看，是当着开发者的面把他的终端弄没 ——
// 而 e2e、包测试、CI 全都在「还有别人」那一侧，所以这一格同时是它们不被藏窗口波及的前提。
func TestConsoleIsOwnKeepsTheDevMachine(t *testing.T) {
	if consoleIsOwn(1, []uint32{1, 2}) {
		t.Error("多进程共用的控制台被判成了「我们的」：跑测试的人会亲眼看着自己的终端消失")
	}
}
