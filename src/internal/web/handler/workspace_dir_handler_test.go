package handler

// 「切换工作目录」端点的用例。验的都是这条链上会静默出错的部分：
// 相对路径会被解析到服务进程的 cwd（用户看不见的位置）、危险根目录会让沙箱失去边界、
// 忙时换目录等于让一轮读写跨两个工作区、缓存不失效则下一轮仍写进旧目录。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
)

// dirOf 读 stub 里当前生效的 WorkingDir（判断「到底落库了没有」的唯一出处）。
func dirOf(t *testing.T, h *WorkerHandler) string {
	t.Helper()
	return h.workers.(*stubWorkerDao).worker.WorkingDir
}

func TestWorkdirSwitchRejectsRelativePath(t *testing.T) {
	h, _ := newSnapTestHandler(t)
	before := dirOf(t, h)

	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceWorkdirSwitch, `{"dir":"./somewhere"}`)
	if st != 400 {
		t.Fatalf("相对路径应 400，实际 %d（%s）", st, msg)
	}
	if !strings.Contains(msg, "绝对路径") {
		t.Fatalf("报错要说清为什么拒（相对路径落在服务进程 cwd）：%s", msg)
	}
	if dirOf(t, h) != before {
		t.Fatal("被拒的请求仍然改掉了工作目录")
	}
}

func TestWorkdirSwitchRejectsDriveRoot(t *testing.T) {
	h, work := newSnapTestHandler(t)
	root := filepath.VolumeName(work) + string(filepath.Separator)
	if root == string(filepath.Separator) {
		t.Skip("非 Windows 卷标环境")
	}
	body := `{"dir":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceWorkdirSwitch, body)
	if st != 400 {
		t.Fatalf("盘符根应 400（沙箱失去边界），实际 %d（%s）", st, msg)
	}
	if !strings.Contains(msg, "盘符根") {
		t.Fatalf("报错该给出拒的具体判据：%s", msg)
	}
}

func TestWorkdirSwitchCreatesMissingDirAndPersists(t *testing.T) {
	h, work := newSnapTestHandler(t)
	target := common.AbsNorm(filepath.Join(filepath.Dir(work), "picked", "deeper"))
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}

	st, _, msg, data := callPOST(t, NewFileHandler(h).workspaceWorkdirSwitch, `{"dir":"`+esc(target)+`"}`)
	if st != 200 {
		t.Fatalf("切到一个还不存在的目录应成功（DirPicker 里刚新建的目录），实际 %d（%s）", st, msg)
	}
	if data.Str("dir") != target {
		t.Fatalf("回包 dir 应是归一化后的生效目录：%q != %q", data.Str("dir"), target)
	}
	if !data.Bool("created") {
		t.Fatal("顺手建了目录却没报 created=true")
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("目录没真建出来：%v", err)
	}
	if got := dirOf(t, h); got != target {
		t.Fatalf("没落库：workers.WorkingDir=%q", got)
	}
	if data.Str("name") != filepath.Base(target) {
		t.Fatalf("回包 name 应是目录最后一段：%q", data.Str("name"))
	}
}

// TestWorkdirSwitchOnExistingDirReportsNotCreated 已存在的目录：created 必须是 false。
// 这颗旗子唯一的作用就是说清「我顺手建了个目录」，恒真是谎。
func TestWorkdirSwitchOnExistingDirReportsNotCreated(t *testing.T) {
	h, work := newSnapTestHandler(t)
	target := filepath.Join(filepath.Dir(work), "already-here")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, _, data := callPOST(t, NewFileHandler(h).workspaceWorkdirSwitch, `{"dir":"`+esc(target)+`"}`)
	if data.Bool("created") {
		t.Fatal("目录本来就在，created 不该为 true")
	}
}

// TestWorkdirSwitchInvalidatesWorkerCache 换完目录后，读侧端点必须立刻看到新目录。
//
// 这条专门钉 InvalidateWorkerCache：mustWorker 走带缓存的 WorkerByID，而本端点自己就先读了一次
// （拿到旧值），若保存后不失效，切完芯片仍报旧目录 —— 用户眼前「没生效」，库里其实已经改了。
func TestWorkdirSwitchInvalidatesWorkerCache(t *testing.T) {
	h, work := newSnapTestHandler(t)
	target := common.AbsNorm(filepath.Join(filepath.Dir(work), "cache-probe"))

	if _, _, _, d := callPOST(t, NewFileHandler(h).workspaceWorkdirSwitch, `{"dir":"`+esc(target)+`"}`); d == nil {
		t.Fatal("切换端点没回包")
	}
	data := callJSON(t, NewFileHandler(h).workspaceInfo, "")
	if got := data.Str("dir"); got != target {
		t.Fatalf("读侧仍报旧目录（缓存没失效）：%q != %q", got, target)
	}
}

func TestWorkdirSwitchRefusesWhileBusy(t *testing.T) {
	h, work := newSnapTestHandler(t)
	before := dirOf(t, h)
	target := common.AbsNorm(filepath.Join(filepath.Dir(work), "busy-refused"))

	h.bus.StartProducing("w1", "sx") // 与检出同一判据：producing 窗口也算忙
	st, _, msg, _ := callPOST(t, NewFileHandler(h).workspaceWorkdirSwitch, `{"dir":"`+esc(target)+`"}`)
	if st != 409 {
		t.Fatalf("忙时应 409，实际 %d（%s）", st, msg)
	}
	if !strings.Contains(msg, "停止") {
		t.Fatalf("409 要给出路（等本轮结束/先停止）：%s", msg)
	}
	if got := dirOf(t, h); got != before {
		t.Fatalf("被拒的请求仍然改掉了工作目录：%q", got)
	}
	// 闸门排在一切磁盘动作之前：被拒的意图连目录都不该留下。
	if _, err := os.Stat(target); err == nil {
		t.Fatal("忙时被拒之后仍在磁盘上建出了目标目录")
	}
}

// esc 把 Windows 路径转成 JSON 字符串字面量里的样子。
func esc(p string) string {
	return strings.ReplaceAll(p, `\`, `\\`)
}
