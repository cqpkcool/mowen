package app

import (
	"strings"
	"testing"
)

// TestInstanceLockRunsBeforeDatabaseOpens 静态围栏：单实例锁必须在打开数据库之前抢到。
//
// 这条顺序是本功能的全部意义。锁挪到 Build 之后就完全失效：Build 的第一行是
// dao.NewFactory(dbPath)，也就是「第二个进程已经把 worker.db 打开并开始续跑任务」，
// 此刻再拒绝启动只是让第一个受害者多留一会儿。而这种挪动不会有任何测试变红
// —— 锁包自己的单测全在，只是没人再挡在开库路上了。
func TestInstanceLockRunsBeforeDatabaseOpens(t *testing.T) {
	src := readImplGo(t)

	at := strings.Index(src, "instancelock.Acquire(")
	if at < 0 {
		t.Fatal("runServe 里没有 instancelock.Acquire：单实例锁整条接线不见了")
	}
	bt := strings.Index(src, "Build(config, config.DBPath()")
	if bt < 0 {
		t.Fatal("找不到 runServe 里的 Build(config, config.DBPath() 调用，无法判定顺序")
	}
	if at > bt {
		t.Fatal("单实例锁抢在 Build（=打开 worker.db）之后：双开仍会同写一个库")
	}

	// 锁的键必须是数据根（DBPath 的父目录），不能是端口：不同端口同库同样会互踩。
	line := src[at:]
	if cut := strings.IndexByte(line, '\n'); cut > 0 {
		line = line[:cut]
	}
	if !strings.Contains(line, "filepath.Dir(config.DBPath())") {
		t.Fatalf("加锁对象不是数据根目录：%s", strings.TrimSpace(line))
	}
}

// TestInstanceLockReportsBusyAndExitCode 静态围栏：抢不到锁要说清「谁在跑」，
// 并且退出码要和真故障分开。
//
// 两半各管一件事：文案是用户唯一能看懂的信息（第二个实例必须告诉他去开哪个地址），
// 退出码是自动拉起那条路唯一的判据 —— 混成 1，计划任务就会把「已经在跑」当崩溃反复重启。
func TestInstanceLockReportsBusyAndExitCode(t *testing.T) {
	src := readImplGo(t)

	// 只取 busy 分支本身：从判定到它自己的 return。整段若一直取到 defer，
	// 会把紧邻的「非 busy 走 return 1」也圈进来，那条反向断言就永远在误报。
	i := strings.Index(src, "instancelock.IsBusy(err)")
	if i < 0 {
		t.Fatal("抢锁失败没区分「已有实例」与其它错误")
	}
	rel := strings.Index(src[i:], "return exitAlreadyRunning")
	if rel < 0 {
		t.Fatal("「已有实例」没有走专用退出码")
	}
	seg := src[i : i+rel+len("return exitAlreadyRunning")]
	if !strings.Contains(seg, "common.LogOf(\"Server\").Errorf") {
		t.Fatal("抢不到锁时没有任何日志：用户只会看到进程一闪而过")
	}
	if strings.Contains(seg, "return 1") {
		t.Fatal("「已有实例」分支里出现 return 1：与真故障混码，自动拉起会当成崩溃重启")
	}
}

// TestLockIdentityFilledAfterStart 静态围栏：服务地址必须在 Start 成功之后补写进锁身份。
//
// 抢锁发生在端口绑定之前，此刻根本没有地址可写；漏了这一步，第二次启动只能报出 pid，
// 用户依旧不知道去开哪个窗口。
func TestLockIdentityFilledAfterStart(t *testing.T) {
	src := readImplGo(t)
	at := strings.Index(src, "a.Server.Start()")
	bt := strings.Index(src, "instLock.SetBaseURL(")
	if at < 0 || bt < 0 {
		t.Fatalf("找不到 Start()=%d / SetBaseURL=%d 的接线", at, bt)
	}
	if at > bt {
		t.Fatal("SetBaseURL 在 Start 之前：地址还没绑定就补写身份，只能写出空值")
	}
	// 也必须在 ResumeAll 之前完成补写：续跑一开始就有任务在飞，那之后进程被打断的窗口不该留给身份缺失。
	if rt := strings.Index(src, "a.Worker.ResumeAll()"); rt < bt {
		t.Fatal("SetBaseURL 排到了 ResumeAll 之后：续跑期间第二个实例读不到服务地址")
	}
}

// readImplGo 交出 impl.go 里**只剩代码**的那一份（走 codeOf：解析时不收注释）。
//
// 读原文在这一族是双向都会读错：正例那边，「wakeRunningInstance 这句在场」只要注释里写过
// 一次就成立，于是真接线被删掉、说明文字留着，围栏照样绿；反例那边，注释里解释「为什么
// 另一支不唤醒」的那一句会撞上「else 分支里不许出现这一步」，红的是文档不是代码。
func readImplGo(t *testing.T) string {
	t.Helper()
	return codeOf(t, "impl.go")
}
