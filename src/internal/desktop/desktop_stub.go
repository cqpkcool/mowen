//go:build !windows || !desktop

package desktop

// Run 是壳的占位实现：什么都不开，直接回 ErrUnsupported（值本身在 desktop.go，
// 带标签的构建也要能比对它）。
//
// 为什么留一个 Run 而不是让调用方也用标签包起来：调用侧（internal/app）于是只有一套
// 无条件编译的代码。「app 里藏着第二处 #ifdef」的后果是那条路径永远不参与默认构建，
// 于是它坏了对谁都是意外的。
//
// 校验照做：接线本身错了（地址不对、菜单没接）在无壳构建里也该当场报出来，
// 而不是等哪天带上标签构建时才红 —— 那时红的是另一个人。
func Run(spec Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	return ErrUnsupported
}

// RequestQuit 在没有壳的组合里什么都不做：压根没有窗口可关。
//
// 签名两边同源，调用方才不必为「这次构建有没有壳」写第二套代码 —— 那套代码永远不参与
// 默认构建，坏了也没人知道。
func RequestQuit() {}

// Reveal 在没有壳的组合里恒回零值（Shown=false）：压根没有窗口可带回前台，调用方因此走
// 它自己的退路（去叫浏览器）。签名与真实现同源，理由同 RequestQuit。
func Reveal() RevealResult { return RevealResult{} }

// ShellBuilt 在无壳构建里恒假：这次的可执行文件里没有窗口这件事，是一个**事实**而不是配置，
// 而调用方需要它来把「裸启动就开窗口」那条默认挡在外面。
//
// 少了这个出口，调用方只能无条件按默认开，然后靠 Run 回 ErrUnsupported 收场 —— 屏幕上
// 什么都不会多出来，但登录项那一条会跟着一起骗人：desktopFlagsOf 记的是「这一进程与开机
// 默认不同的那一面」，一个从来没开起来的窗口正好是这么一条差异，于是它被登记成开机要开的
// 窗口，下次开机起来还是无头。
// 两份文件导出同一组签名由 isolation_fence_test 钉着（一次构建只编到一份）。
func ShellBuilt() bool { return false }
