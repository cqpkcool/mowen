package applypilot

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// TestLoadBoards_UnreadableFileIsNotSilentlyEmpty 校验两条不同的空：
// boards.json 真不存在 = 没配（空清单 + err==nil）；文件在而读不出来 = 必须把病因带回调用方，
// 旧写法一律 return nil, nil，把「读不出来」伪装成「没配招聘源」。用一个目录制造确定性的非「不存在」错误。
func TestLoadBoards_UnreadableFileIsNotSilentlyEmpty(t *testing.T) {
	dir := t.TempDir()
	specs, err := LoadBoards(filepath.Join(dir, "boards.json"))
	if err != nil || len(specs) != 0 {
		t.Fatalf("缺文件该当没配：specs=%d err=%v", len(specs), err)
	}
	unreadable := filepath.Join(dir, "d")
	if err := os.Mkdir(unreadable, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBoards(unreadable); err == nil {
		t.Fatal("读不出来的配置被当成「没配招聘源」，病因没点名")
	}
}

// TestJobCompany_MissingRowIsNotAReadFailure 校验投递上限计数那一眼窄查询的两态：
// 库里没这一行回 ("", false, nil)（真没有，不阻塞本轮），连接已关才是读失败（回 err，调用方据此降级为需人工）。
func TestJobCompany_MissingRowIsNotAReadFailure(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	if comp, found, err := r.JobCompany("no-such-job"); err != nil || found || comp != "" {
		t.Fatalf("不存在的职位该是 (\"\", false, nil)，得到 (%q,%v,%v)", comp, found, err)
	}
	if cerr := db.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	if _, found, err := r.JobCompany("any"); err == nil {
		t.Fatal("库已经读不动，却被当成「这一行没有」——上限会少计")
	} else if found {
		t.Fatal("读失败却报 found=true")
	}
}
