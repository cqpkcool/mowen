package handler

import "testing"

func TestWorkerDefaultWorkingDir(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"张三", "./workspace/ZHANGSAN"},
		{"李四-dev", "./workspace/LISIDEV"},
		{"Backend", "./workspace/BACKEND"},
		{"张 三", "./workspace/ZHANGSAN"},     // 空格被移除
		{"张3三", "./workspace/ZHANG3SAN"},    // 数字保留
		{"★", "./workspace/WORKER"},          // 无字母数字 → 回落
		{"", "./workspace/WORKER"},           // 空名 → 回落
	}
	for _, c := range cases {
		got := WorkerDefaultWorkingDir(c.name)
		if got != c.want {
			t.Errorf("WorkerDefaultWorkingDir(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}
