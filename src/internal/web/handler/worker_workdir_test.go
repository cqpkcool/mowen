package handler

import "testing"

func TestWorkerDefaultWorkingDir(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"张三", "./.mowen/workspace/ZHANGSAN"},
		{"李四-dev", "./.mowen/workspace/LISIDEV"},
		{"Backend", "./.mowen/workspace/BACKEND"},
		{"张 三", "./.mowen/workspace/ZHANGSAN"},  // 空格被移除
		{"张3三", "./.mowen/workspace/ZHANG3SAN"}, // 数字保留
		{"★", "./.mowen/workspace/WORKER"},      // 无字母数字 → 回落
		{"", "./.mowen/workspace/WORKER"},       // 空名 → 回落
	}
	for _, c := range cases {
		got := WorkerDefaultWorkingDir(c.name)
		if got != c.want {
			t.Errorf("WorkerDefaultWorkingDir(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}
