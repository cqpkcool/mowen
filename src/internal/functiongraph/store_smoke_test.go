package functiongraph

import (
	"database/sql"
	"os"
	"testing"

	_ "modernc.org/sqlite"
)

func newMem() (*Store, string, error) {
	// 用临时文件库而非 :memory:：modernc 的 :memory: 在单连接池下做「返回行的查询」时会死锁
	// （每行迭代持有连接、再开查询会互等）。生产用的是真实落盘库，临时文件最贴近它。
	f, err := os.CreateTemp("", "fgstore-*.db")
	if err != nil {
		return nil, "", err
	}
	path := f.Name()
	f.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, path, err
	}
	s := NewStore(db)
	return s, path, s.EnsureSchema()
}

func TestStoreSmoke(t *testing.T) {
	s, path, err := newMem()
	if err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	defer os.Remove(path)
	// 建根目录 + 子目录
	root, err := s.SaveFolder("", "根目录", "")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.SaveFolder("", "子目录", root.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 在子目录里存两张画布
	c1, err := s.SaveCanvas("", "画布一", sub.ID, `{"graph":{"nodes":[]},"functions":[],"settings":{}}`)
	if err != nil {
		t.Fatal(err)
	}
	if c1.ID == "" {
		t.Fatal("save canvas 未回填 id")
	}
	c2, err := s.SaveCanvas("", "画布二", sub.ID, `{}`)
	_ = c2
	if err != nil {
		t.Fatal(err)
	}
	// 覆盖 c1（同名按 id）
	c1b, err := s.SaveCanvas(c1.ID, "画布一改名", sub.ID, `{"graph":{"nodes":[{"id":"n1"}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if c1b.ID != c1.ID || c1b.Name != "画布一改名" {
		t.Fatalf("upsert 行为不对: %+v", c1b)
	}
	// 列表：2 目录 + 2 画布
	folders, canvases, err := s.ListItems()
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 2 || len(canvases) != 2 {
		t.Fatalf("列表数量不对: folders=%d canvases=%d", len(folders), len(canvases))
	}
	// 加载
	got, ok, err := s.GetCanvas(c1.ID)
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if got.Name != "画布一改名" {
		t.Fatalf("load name 不对: %s", got.Name)
	}
	// 级联删根目录：应带走子目录 + 两张画布
	if err := s.DeleteFolder(root.ID); err != nil {
		t.Fatal(err)
	}
	folders, canvases, err = s.ListItems()
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 0 || len(canvases) != 0 {
		t.Fatalf("级联删除不完整: folders=%d canvases=%d", len(folders), len(canvases))
	}
	// 删画布
	_, _ = s.SaveCanvas("", "孤立画布", "", `{}`)
	folders, canvases, _ = s.ListItems()
	if len(canvases) != 1 {
		t.Fatalf("孤立画布应只剩 1 张: %d", len(canvases))
	}
	if err := s.DeleteCanvas(canvases[0].ID); err != nil {
		t.Fatal(err)
	}
	_, canvases, _ = s.ListItems()
	if len(canvases) != 0 {
		t.Fatalf("删画布后应为 0: %d", len(canvases))
	}
}
