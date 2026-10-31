package handler

// 清空会话时删除磁盘孤儿附件（deleteUploadFiles）的路径安全与真实删除判据。
//
// 这一支只动数据根 uploads/ 下的文件：
//   - 真实附件（up_xxx.ext）必须被删；
//   - 越界名（含 ../、/、\、:、..）必须被拒绝，绝不删到 uploads 之外；
//   - 已不存在的文件静默跳过（曾手动清掉过）。

import (
	"os"
	"path/filepath"
	"testing"

	cfg "github.com/mowen/mowen-go/src/internal/config"
)

func TestWorkerQueryHandler_deleteUploadFiles(t *testing.T) {
	dir := t.TempDir()
	upDir := filepath.Join(dir, "work", "uploads")
	if err := os.MkdirAll(upDir, 0o755); err != nil {
		t.Fatalf("建 uploads 目录失败: %v", err)
	}
	real := filepath.Join(upDir, "up_1.pdf")
	if err := os.WriteFile(real, []byte("pdf"), 0o644); err != nil {
		t.Fatalf("写真实附件失败: %v", err)
	}
	// uploads 之外的文件：清场绝不能碰到它
	outside := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatalf("写越界文件失败: %v", err)
	}

	h := &WorkerQueryHandler{owner: &WorkerHandler{config: cfg.Create(dir)}}
	h.owner.deleteUploadFiles(map[string]bool{
		"up_1.pdf":      true, // 真实附件 → 删
		"../secret.txt": true, // 越界（目录穿越）→ 拒绝
		"up_missing.pdf": true, // 已不存在 → 静默跳过
	})

	if _, err := os.Stat(real); !os.IsNotExist(err) {
		t.Fatal("真实上传附件应被删除")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("uploads 之外的文件不应被删：%v", err)
	}
}

func TestWorkerQueryHandler_deleteUploadFiles_SkipsBadNames(t *testing.T) {
	dir := t.TempDir()
	upDir := filepath.Join(dir, "work", "uploads")
	_ = os.MkdirAll(upDir, 0o755)
	keep := filepath.Join(upDir, "up_keep.pdf")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	h := &WorkerQueryHandler{owner: &WorkerHandler{config: cfg.Create(dir)}}
	// 全部是非法名，一个真实文件都不该被碰
	h.owner.deleteUploadFiles(map[string]bool{
		"":             true,
		"a/b.pdf":      true, // 含 /
		"a\\b.pdf":     true, // 含 \
		"a:b.pdf":      true, // 含 :
		"..%2f.pdf":    true,
		"../../x.pdf":  true,
	})
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("合法附件不应被非法名列表波及：%v", err)
	}
}
