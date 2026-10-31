package common

// tempagentloop_test.go：会话那一棵（`<数据根>/work/tempagentloop`）的四条判据——
// 回落形状、圈归属、名字边界、年龄线，外加「两枚清扫器不许互相扫到对方的根」。
//
// 用例一律挂 withWorkRoot（它自带 t.Cleanup 还原绑定）；同包其它用例也依赖这一点，
// 谁忘了还原就会把 TempRoot 改掉——那是 temp_test.go 文件头记着的老坑。

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestAgentLoopTempRootFallsBackWhenUnbound 未绑定时会话根落在系统临时目录下面，
// 而不是数据根、也不是当前目录：装配不全的单测与独立工具链靠这一条活得下去。
func TestAgentLoopTempRootFallsBackWhenUnbound(t *testing.T) {
	withWorkRoot(t, "")
	want := filepath.Join(os.TempDir(), TempAgentLoopDirName)
	if got := AgentLoopTempRoot(); got != want {
		t.Errorf("未绑定时 AgentLoopTempRoot=%q，想要=%q", got, want)
	}
}

// TestAgentLoopTempRootIsChildOfWorkRoot 绑定后会话根必须是 work 那一枚的子目录。
//
// 这一条是沙箱的形状判据：文件工具只认 work 一圈，会话根要是落在圈外，
// 「模型在读文件的工具里看见自己这一趟的档案」这件被刻意接受的事就变成
// 「模型读不到」——而会话里写的路径与工具实际拿到的路径不再是同一处。
func TestAgentLoopTempRootIsChildOfWorkRoot(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	withWorkRoot(t, work)
	got := AgentLoopTempRoot()
	if want := filepath.Join(work, TempAgentLoopDirName); got != want {
		t.Errorf("AgentLoopTempRoot=%q，想要=%q", got, want)
	}
	if !IsWithin(work, got) {
		t.Errorf("会话根 %q 不在沙箱第 2 圈 %q 里面", got, work)
	}
}

// TestBindWorkRootDoesNotPrecreateAgentLoopRoot 绑定**不**预建这一棵。
//
// 钉的是刻意的不对称（temp/uploads 由绑定建、这一棵由用时建）：AgentLoopTempRoot 头上的理由
// 是「绑定那一刻建一枚永远空着的目录，等于往数据根添一枚没有日志会解释的条目」。
// 谁把它顺手加进 BindWorkRoot 的清单，这条会红——那时要改的是判据还是产品，得先想清楚。
func TestBindWorkRootDoesNotPrecreateAgentLoopRoot(t *testing.T) {
	withWorkRoot(t, "")
	root := t.TempDir()
	if _, err := BindWorkRoot(root); err != nil {
		t.Fatal(err)
	}
	if Exists(AgentLoopTempRoot()) {
		t.Error("绑定预建了会话根：那一棵只在真上传一份文档时才该长出来")
	}
	if !Exists(filepath.Join(root, "work", TempDirName)) {
		t.Error("夹具失效：work/temp 都没建出来，那上面那条「没预建」判的是空气")
	}
}

// TestMkdirAgentLoopTempSelfHealsMissingRoot 会话根不在时必须当场补建并成功，且结果落在圈内。
//
// 判据顺序是这一条的全部意义：先调用再判「在圈内」，那枚「删掉 EnsureDir」的变异体会以
// 建目录失败的形式红，看起来像夹具的错；先在这里断言成功，才钉得住自愈那一句本身。
func TestMkdirAgentLoopTempSelfHealsMissingRoot(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	withWorkRoot(t, work)
	// 盘上根本没有 work 这一棵（夹具刚发下来），等价于「绑定之后那棵又被删了」。
	p, err := MkdirAgentLoopTemp("简历模板-s1")
	if err != nil {
		t.Fatalf("会话根不在时 MkdirAgentLoopTemp 报死了：%v", err)
	}
	t.Cleanup(func() { os.RemoveAll(p) })
	if !IsWithin(work, p) {
		t.Errorf("补建出来的会话目录 %q 不在圈内 %q（回落系统临时目录＝散写又长回来一份）", p, work)
	}
	if filepath.Base(filepath.Dir(p)) != TempAgentLoopDirName {
		t.Errorf("会话目录 %q 的父级不是 %q，而是 %q", p, TempAgentLoopDirName, filepath.Base(filepath.Dir(p)))
	}
}

// TestMkdirAgentLoopTempRefusesNamesThatAreNotOneSegment 名字边界：会话名来自用户上传弹窗里
// 用户自己填的那一格，而这里是它变成盘上形状的唯一边界。每一例都必须「报死且不落盘」。
//
// 特别要说清 SanitizeSegment 替代不了这一条：那一枚修的是平台创建不了的字符（控制符、Windows
// 禁符），它**不裁分隔符**（`a\b` 原样出来），也不认 `..`。
func TestMkdirAgentLoopTempRefusesNamesThatAreNotOneSegment(t *testing.T) {
	withWorkRoot(t, filepath.Join(t.TempDir(), "work"))
	cases := []struct {
		name string
		desc string
	}{
		{"", "空白"},
		{"   ", "只有空格"},
		{"..", "上级目录"},
		{".", "当前目录"},
		{"a/b", "带正斜杠"},
		{"a\\b", "带反斜杠"},
	}
	for _, c := range cases {
		p, err := MkdirAgentLoopTemp(c.name)
		if err == nil {
			t.Errorf("%s（%q）被放行了，还建出 %q——它可以在圈外落盘", c.desc, c.name, filepath.Dir(p))
			_ = os.RemoveAll(p)
			continue
		}
		if p != "" {
			t.Errorf("%s（%q）报了死却回了路径 %q", c.desc, c.name, p)
		}
	}
}

// TestMkdirAgentLoopTempRefusesReservedNameOnWindows 保留名那一判据只在它成立的平台判。
//
// 单列一枚而不是塞进上面那张表：common.IsReservedName 只在 Windows 生效（Linux 上 `nul`
// 是一枚完全正常的文件名），把它写在同一张表里会让非 Windows 的机器红一条「产品没错」的用例。
// 本机是 Windows，所以这一格在这里是真的在跑，不是装饰。
func TestMkdirAgentLoopTempRefusesReservedNameOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("保留名判据只在 Windows 生效")
	}
	withWorkRoot(t, filepath.Join(t.TempDir(), "work"))
	if _, err := MkdirAgentLoopTemp("nul"); err == nil {
		t.Error("Windows 保留名 nul 被放行：在 Windows 上这会建出一枚取不出来的目录")
	}
}

// TestSweepAgentLoopTempUsesHourLine 会话根那一边共用同一枚年龄线：2 小时前的会话该删，
// 30 分钟前的不该（那一枚正在被人看现场）。
func TestSweepAgentLoopTempUsesHourLine(t *testing.T) {
	work := t.TempDir()
	sess := filepath.Join(work, TempAgentLoopDirName)
	oldDir := filepath.Join(sess, "老现场")
	youngDir := filepath.Join(sess, "新现场")
	for _, d := range []string{oldDir, youngDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	young := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(oldDir, old, old); err != nil {
		t.Fatalf("造旧：%v", err)
	}
	if err := os.Chtimes(youngDir, young, young); err != nil {
		t.Fatalf("造新：%v", err)
	}
	withWorkRoot(t, work)
	n, err := SweepAgentLoopTemp()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("删掉 %d 条，想要 1（只有 2 小时前那棵超线）", n)
	}
	if Exists(oldDir) {
		t.Error("2 小时前的会话没删——maxTempSweepAge 被改大的话就是这一条红")
	}
	if !Exists(youngDir) {
		t.Error("30 分钟前的现场被删了：失败那一趟的档案本来就靠它留着")
	}
}

// TestTwoSweepersDoNotCrossRoots 两枚清扫器各扫各的根。
//
// 这一格把「分两枚」这个形状本身钉住：把 SweepAgentLoopTemp 改成扫 TempRoot()（看着一样能跑，
// 启动日志也照样出声），暂存那一棵会被扫两遍、会话那一棵永远没人收尸——盘上无声无息地堆档案。
func TestTwoSweepersDoNotCrossRoots(t *testing.T) {
	work := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	staging := filepath.Join(work, TempDirName, "老暂存")
	sess := filepath.Join(work, TempAgentLoopDirName, "老会话")
	for _, d := range []string{staging, sess} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatalf("造旧：%v", err)
		}
	}
	withWorkRoot(t, work)
	if n, err := SweepTempRoot(); err != nil || n != 1 {
		t.Errorf("SweepTempRoot 得到 (%d,%v)，想要 (1,nil)：它只该收掉暂存那一棵", n, err)
	}
	if !Exists(sess) {
		t.Error("SweepTempRoot 越界把会话那一棵也收了：两枚清扫器共用年龄线，但不共用根")
	}
	if n, err := SweepAgentLoopTemp(); err != nil || n != 1 {
		t.Errorf("SweepAgentLoopTemp 得到 (%d,%v)，想要 (1,nil)：暂存已被前一枚收掉，这里只剩会话那一棵", n, err)
	}
}

// TestSweepAgentLoopTempMissingDirQuiet 会话根不存在时回 (0, nil)：
// 回错误会让启动那句「建不出来才念一声」把一条正常路径（从来没上传过文档）报成故障。
func TestSweepAgentLoopTempMissingDirQuiet(t *testing.T) {
	withWorkRoot(t, filepath.Join(t.TempDir(), "no-such-work"))
	n, err := SweepAgentLoopTemp()
	if err != nil || n != 0 {
		t.Errorf("根不存在得到 (%d,%v)，想要 (0,nil)", n, err)
	}
}
