package functiongraph

import (
	"os"
	"strings"
	"testing"
)

// 左栏改成多级文件树（2026-11-11）后的后端契约：任意深度子目录、只改名的元数据更新、
// 级联删除到最深层、以及会把前端递归渲染搞死的坏父级（孤儿 / 自环 / 挂到自己的后代）。

func TestStoreMultiLevelTreeAndRename(t *testing.T) {
	s, path, err := newMem()
	if err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	defer os.Remove(path)

	a, err := s.SaveFolder("", "一级目录", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveFolder("", "二级目录", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.SaveFolder("", "三级目录", b.ID)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"graph":{"nodes":[{"id":"n1"}]},"functions":[],"settings":{}}`
	canvas, err := s.SaveCanvas("", "深层画布", c.ID, body)
	if err != nil {
		t.Fatal(err)
	}

	folders, canvases, err := s.ListItems()
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 3 || len(canvases) != 1 {
		t.Fatalf("三级目录 + 1 画布应全在列表里：folders=%d canvases=%d", len(folders), len(canvases))
	}
	byID := map[string]Folder{}
	for _, f := range folders {
		byID[f.ID] = f
	}
	if byID[b.ID].ParentID != a.ID || byID[c.ID].ParentID != b.ID {
		t.Fatal("子目录的 parent_id 没串成多级链")
	}
	if canvases[0].FolderID != c.ID {
		t.Fatal("画布没挂在三级目录下")
	}

	// 改名不许洗掉画布正文 —— 复用 SaveCanvas 改名正是这轮新开 rename 路由的原因。
	if ok, err := s.RenameItem(canvas.ID, "canvas", "深层画布·改名"); err != nil || !ok {
		t.Fatalf("画布改名失败: ok=%v err=%v", ok, err)
	}
	if ok, err := s.RenameItem(b.ID, "folder", "二级目录·改名"); err != nil || !ok {
		t.Fatalf("目录改名失败: ok=%v err=%v", ok, err)
	}
	got, ok, err := s.GetCanvas(canvas.ID)
	if err != nil || !ok {
		t.Fatalf("改名后画布读不回来: ok=%v err=%v", ok, err)
	}
	if got.Name != "深层画布·改名" || got.DataJSON != body {
		t.Fatalf("改名把正文洗掉了或名字没生效: name=%q data=%q", got.Name, got.DataJSON)
	}
	folders, _, _ = s.ListItems()
	for _, f := range folders {
		if f.ID == b.ID && f.Name != "二级目录·改名" {
			t.Fatalf("目录名没更新: %q", f.Name)
		}
	}

	if found, err := s.RenameItem("no-such-id", "folder", "x"); err != nil || found {
		t.Fatalf("不存在的 id 应回 found=false: found=%v err=%v", found, err)
	}
	if _, err := s.RenameItem(a.ID, "bogus", "x"); err == nil {
		t.Fatal("未知 kind 必须报错，不能凭字符串拼表名")
	}

	// 删根：三层级联到最深层，画布一起走。
	if err := s.DeleteFolder(a.ID); err != nil {
		t.Fatal(err)
	}
	folders, canvases, _ = s.ListItems()
	if len(folders) != 0 || len(canvases) != 0 {
		t.Fatalf("三层级联删除不完整: folders=%d canvases=%d", len(folders), len(canvases))
	}
}

func TestStoreFolderParentGuards(t *testing.T) {
	s, path, err := newMem()
	if err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	defer os.Remove(path)

	a, _ := s.SaveFolder("", "A", "")
	b, _ := s.SaveFolder("", "B", a.ID)
	c, _ := s.SaveFolder("", "C", b.ID)

	for _, tc := range []struct {
		name string
		id   string
		pid  string
		want string
	}{
		{"父目录不存在", "", "fgf_not_exists", "父目录不存在"},
		{"挂到自己下面", a.ID, a.ID, "自己下面"},
		{"把祖先挂到后代下面", a.ID, c.ID, "子目录下"},
	} {
		_, err := s.SaveFolder(tc.id, "改名", tc.pid)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s 应被拒（含 %q），实际 err=%v", tc.name, tc.want, err)
		}
	}

	// 合法移动（把 C 移到根层）仍要能走通，别把正常多级操作一起挡掉。
	if _, err := s.SaveFolder(c.ID, "C", ""); err != nil {
		t.Fatalf("合法改父级被误拒: %v", err)
	}
	folders, _, _ := s.ListItems()
	for _, f := range folders {
		if f.ID == c.ID && f.ParentID != "" {
			t.Fatalf("合法改父级没生效: parent=%q", f.ParentID)
		}
	}
}
