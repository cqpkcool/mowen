package tray

import "testing"

// 记号本身的形状判据已经跟着形状一起搬去 internal/brandmark（那四条交付路线共用它）。
// 这里只剩托盘这一族独有的那条否定判据。

func TestAutostartNeedsAlertOnlyWhenActuallyBroken(t *testing.T) {
	cases := []struct {
		name string
		a    AutostartState
		want bool
	}{
		{"一切正常", AutostartState{Supported: true, Registered: true, Matches: true}, false},
		{"没开启不是故障", AutostartState{Supported: true}, false},
		{"本平台没有这形态", AutostartState{Registered: true}, false},
		{"指向不一致", AutostartState{Supported: true, Registered: true, Matches: false}, true},
		{"登记的 exe 已不在盘上", AutostartState{Supported: true, Registered: true, Matches: true, StaleExe: true}, true},
	}
	for _, c := range cases {
		if got := AutostartNeedsAlert(c.a); got != c.want {
			t.Errorf("%s：角标该是 %v，实际 %v", c.name, c.want, got)
		}
	}
}
