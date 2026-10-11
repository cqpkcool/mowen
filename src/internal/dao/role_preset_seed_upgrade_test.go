package dao

import (
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestFactoryUpgradesLegacyPresetSeed 存量库升级路径：老版本播下的五条随机 ID 内置预设，
// 必须在下一次启动（NewFactory）时被换成声明里那三条。
//
// 为什么单独测这条而不是只看新库：内置行在界面上删不掉（Delete 拒绝 built_in=1），
// 所以只要启动这条路没走通，用户看到的就还是旧五条，而且他没有任何自救入口 ——
// 这正是老写法「表非空即跳过」的失败模式，测试必须站在存量库这一侧。
func TestFactoryUpgradesLegacyPresetSeed(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "worker.db")

	ds, err := impl.NewDataStore(dbPath)
	if err != nil {
		t.Fatalf("造旧库失败: %v", err)
	}
	d := impl.NewRolePresetDao(ds)
	legacy := []string{"数据分析助手", "文案创作专家", "代码审查员", "SQL 专家", "会议纪要助手"}
	for i, n := range legacy {
		if _, e := d.Create(&services.RolePreset{
			Name: n, Role: "旧", SystemPrompt: "旧种子", Mode: "assistant", SortOrder: i, BuiltIn: true,
		}); e != nil {
			t.Fatalf("写入旧内置预设 %s 失败: %v", n, e)
		}
	}
	if e := ds.Close(); e != nil {
		t.Fatalf("关闭旧库失败: %v", e)
	}

	f, err := NewFactory(dbPath)
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	defer f.Close()

	list, err := f.RolePresets.List()
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	got := map[string]bool{}
	for _, p := range list {
		got[p.Name] = true
	}
	for _, n := range legacy {
		if got[n] {
			t.Fatalf("升级后旧内置预设 %q 还在列表里，且用户在界面上删不掉它", n)
		}
	}
	for _, p := range impl.BuiltInRolePresets() {
		if !got[p.Name] {
			t.Fatalf("升级后缺少内置预设 %q（现有=%v）", p.Name, got)
		}
	}
	if len(list) != len(impl.BuiltInRolePresets()) {
		t.Fatalf("升级后预设数量=%d, 期望=%d", len(list), len(impl.BuiltInRolePresets()))
	}
}
