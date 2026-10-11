package common

// 应用派生的默认工作目录（./.mowen/workspace/<拼音>）到底按谁解析（2026-10-07 #64）。
//
// 病灶形状：那串默认值在创建 worker 时被写进库，之后每次读都走「相对路径 ⇒ 按进程 cwd 拼接」。
// 同一个 worker 换个 cwd 就换一套目录（实测两处都被真建出来），而数据根下的 <rootDir>\workspace
// 同时存在 = 第二套货币；桌面版经登录项自启时 cwd 由 Explorer 决定，默认工作区直接散开。
//
// 修法只认「默认形状」这一种取值 ⇒ 用例必须同时钉住反面：用户自己填的相对路径**照旧**按 cwd 解析，
// 否则就是把两条不同的口径捏成了一条。

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerDefaultTailRecognizesTheDerivedShape(t *testing.T) {
	cases := []struct {
		raw  string
		tail string
		ok   bool
	}{
		{"./.mowen/workspace/ZHANGSAN", "ZHANGSAN", true},
		{`.\.mowen\workspace\ZHANGSAN`, "ZHANGSAN", true}, // 库里/手输的反斜杠写法
		{"  ./.mowen/workspace/ZHANGSAN  ", "ZHANGSAN", true},
		{"./.mowen/workspace/ZHANGSAN/sub", "ZHANGSAN/sub", true}, // 尾巴保持正斜杠形式，由调用方 FromSlash
		{"./.mowen/workspace/", "", false},                        // 只有前缀、没有目录名：不是可用的默认值
		{"./workspace/ZHANGSAN", "", false},                       // 用户自己填的相对路径，别认
		{"/abs/ZHANGSAN", "", false},                              // 绝对路径原样走绝对分支
		{"", "", false},
	}
	for _, c := range cases {
		tail, ok := WorkerDefaultTail(c.raw)
		if ok != c.ok || tail != c.tail {
			t.Errorf("WorkerDefaultTail(%q) = (%q,%v)，期望 (%q,%v)", c.raw, tail, ok, c.tail, c.ok)
		}
	}
}

// TestResolveWorkingDirMapsDefaultUnderDataRoot 这一族的核心：默认形状落到 fallbackWorkspace 之下，
// 且**与进程 cwd 无关**（换 cwd 前后必须量到同一个目录）。
func TestResolveWorkingDirMapsDefaultUnderDataRoot(t *testing.T) {
	ws := t.TempDir()
	otherCwd := t.TempDir()
	orig := wd(t) // 必须在切之前抓住原目录：Cleanup 里再取就已经是切完的那个了

	first := ResolveWorkingDir(WorkerDefaultWorkingDir("张三"), ws)
	if want := filepath.Join(ws, "ZHANGSAN"); first != want {
		t.Fatalf("默认目录应落在数据根工作区之下：got=%s want=%s", first, want)
	}
	if !filepath.IsAbs(first) {
		t.Fatalf("解析结果必须是绝对路径，got=%s", first)
	}

	if err := os.Chdir(otherCwd); err != nil { // 用 os.Chdir 而不是 t.Chdir：下面还要切回来
		t.Fatalf("切 cwd 失败：%v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	second := ResolveWorkingDir(WorkerDefaultWorkingDir("张三"), ws)
	if second != first {
		t.Fatalf("换个 cwd 就换了一套目录（正是 #64 的形状）：第一次=%s 第二次=%s", first, second)
	}
	// 老形状（cwd 之下）不得再被创建出来。
	if _, err := os.Stat(filepath.Join(otherCwd, ".mowen", "workspace", "ZHANGSAN")); err == nil {
		t.Fatalf("cwd 旁边又被建出一份默认目录：%s", filepath.Join(otherCwd, ".mowen", "workspace", "ZHANGSAN"))
	}

	// 反斜杠写法同样得被认出来（存量库里那批是正斜杠，但用户能手输反斜杠）。
	if got := ResolveWorkingDir(`.\.mowen\workspace\ZHANGSAN`, ws); got != first {
		t.Fatalf("反斜杠写法没有被重映射：got=%s want=%s", got, first)
	}
}

// TestResolveWorkingDirKeepsCwdForUserRelativePaths 范围控制那一半：用户自己填的相对路径不变。
func TestResolveWorkingDirKeepsCwdForUserRelativePaths(t *testing.T) {
	ws := t.TempDir()
	cwd := t.TempDir()
	orig := wd(t)
	if err := os.Chdir(cwd); err != nil {
		t.Fatalf("切 cwd 失败：%v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

	got := ResolveWorkingDir("./proj", ws)
	if want := filepath.Join(cwd, "proj"); got != want {
		t.Fatalf("用户填的相对路径必须仍按 cwd 解析（这条修法只管应用派生的默认形状）：got=%s want=%s", got, want)
	}
	// 装配不全（fallbackWorkspace 空白）时不重映射，保持老行为。
	if got := ResolveWorkingDir("./.mowen/workspace/ZHANGSAN", ""); got != filepath.Join(cwd, ".mowen", "workspace", "ZHANGSAN") {
		t.Fatalf("fallbackWorkspace 空白时应退回老的按 cwd 解析，got=%s", got)
	}
}

// TestResolveWorkerWorkingDirBlankNameFallsBack 留空且拿不到 worker 名 → 兜底工作区（不开第三套目录）。
func TestResolveWorkerWorkingDirBlankNameFallsBack(t *testing.T) {
	ws := t.TempDir()
	if got := ResolveWorkerWorkingDir("", "", ws); got != filepath.Clean(ws) {
		t.Fatalf("raw 与 name 都空白应退回工作区，got=%s", got)
	}
	if got := ResolveWorkerWorkingDir("", "张三", ws); got != filepath.Join(ws, "ZHANGSAN") {
		t.Fatalf("raw 空白时应按 worker 名派生到工作区之下，got=%s", got)
	}
}

// wd 取当前工作目录（用例切完 cwd 要切回原地，避免影响同包其它用例）。
func wd(t *testing.T) string {
	t.Helper()
	p, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	return p
}
