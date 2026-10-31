package tray

import "testing"

// CenteredPositionFlag 的纯判据：「居中」怎么算三平台都一样长，这里不需要真屏幕。
// 四条各管一个失效方向：算错、负原点、超限、读数坏了。

func TestCenteredPositionFlagCentersWithinTheWorkArea(t *testing.T) {
	got := CenteredPositionFlag(0, 0, 1920, 1040, 1280, 860)
	if got != "--window-position=320,90" {
		t.Fatalf("居中算错了：%q", got)
	}
}

func TestCenteredPositionFlagKeepsNegativeOriginWorkAreas(t *testing.T) {
	// 副屏在主屏左边的机器上，工作区原点是负的：居中必须在那块屏自己的坐标系里算。
	got := CenteredPositionFlag(-1920, 0, 1920, 1040, 1280, 860)
	if got != "--window-position=-1600,90" {
		t.Fatalf("负原点工作区的居中算错了：%q", got)
	}
}

func TestCenteredPositionFlagClampsOversizedWindows(t *testing.T) {
	got := CenteredPositionFlag(0, 0, 800, 600, 1280, 860)
	if got != "--window-position=0,0" {
		t.Fatalf("比工作区还大的窗没有夹回左上角：%q", got)
	}
}

func TestCenteredPositionFlagWithoutAReadableScreenIsEmpty(t *testing.T) {
	if got := CenteredPositionFlag(0, 0, 0, 0, 1280, 860); got != "" {
		t.Fatalf("读不到工作区该回空串（不带参数），得到 %q", got)
	}
	if got := CenteredPositionFlag(0, 0, 1920, 1040, 0, 0); got != "" {
		t.Fatalf("没有窗尺寸也该回空串，得到 %q", got)
	}
}
