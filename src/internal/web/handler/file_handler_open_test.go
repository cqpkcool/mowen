package handler

import (
	"path/filepath"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// loopbackHost 是这一族最容易回退的地方：前端会给带端口的环回地址
// （localhost:8788 / 127.0.0.1:8788 / [::1]:8788），旧的判据只认裸 "localhost"，
// 会把「自己页面上的文件地址」误判成外链、然后拒绝打开资源管理器。
func TestLoopbackHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"", false},               // 相对地址：由调用方另行放行，这里只判 host
		{"localhost", true},       // 裸环回
		{"localhost:8788", true},  // 带端口
		{"127.0.0.1", true},       // 裸环回 IP
		{"127.0.0.1:8788", true},  // 带端口
		{"::1", true},             // 裸 IPv6 环回
		{"[::1]:8788", true},      // IPv6 环回带端口
		{"example.com", false},    // 外链
		{"evil.example:8788", false},
	}
	for _, c := range cases {
		if got := loopbackHost(c.host); got != c.want {
			t.Errorf("loopbackHost(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

// resolveServerFileURL 必须把「本应用内的文件地址」还原成磁盘路径，且拒绝外链。
// 关键场景：带端口的环回地址（前端同源绝对地址）要能被接受 —— 这是 2026-10-23 修复回退点。
func TestResolveServerFileURL(t *testing.T) {
	h, work := newSnapTestHandler(t)
	fh := NewFileHandler(h)
	selfHost := "127.0.0.1:8788"
	w := &daosvc.Worker{ID: "w1", Name: "测试员", WorkingDir: work}

	// ① 相对 /uploads/<name> → 数据根下的 uploads 目录
	got, err := fh.resolveServerFileURL(nil, "/uploads/up_abc.md", selfHost)
	if err != nil {
		t.Fatalf("① uploads 解析失败：%v", err)
	}
	wantUp := filepath.Join(h.config.UploadsDir(), "up_abc.md")
	if got != wantUp {
		t.Errorf("① uploads 路径 = %q, want %q", got, wantUp)
	}

	// ② 同源绝对地址（带端口）+ ?path=rel → 工作区相对路径还原
	got, err = fh.resolveServerFileURL(w, "http://localhost:8788/api/ai/workers/w1/files/raw?path=resume_resume_2k6s.md", selfHost)
	if err != nil {
		t.Fatalf("② 同源 ?path= 解析失败：%v", err)
	}
	if got != filepath.Join(work, "resume_resume_2k6s.md") {
		t.Errorf("② 同源 ?path= 路径 = %q, want %q", got, filepath.Join(work, "resume_resume_2k6s.md"))
	}

	// ③ 同源绝对地址（带端口）裸路径 → 工作区相对路径还原
	got, err = fh.resolveServerFileURL(w, "http://127.0.0.1:8788/files/raw?path=out/report.html", selfHost)
	if err != nil {
		t.Fatalf("③ 同源裸路径解析失败：%v", err)
	}
	if got != filepath.Join(work, "out", "report.html") {
		t.Errorf("③ 同源裸路径 = %q, want %q", got, filepath.Join(work, "out", "report.html"))
	}

	// ④ 外链必须被拒绝（不替外链起进程）
	if _, err := fh.resolveServerFileURL(w, "https://evil.example.com/secret", selfHost); err == nil {
		t.Errorf("④ 外链未被拒绝")
	}

	// ⑤ 写入类端点（files/open）不该被绕过：上传文件名带目录穿越要拒绝
	if _, err := fh.resolveServerFileURL(nil, "/uploads/../secret.md", selfHost); err == nil {
		t.Errorf("⑤ 上传路径穿越未被拒绝")
	}
}
