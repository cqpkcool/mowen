package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	daoimpl "github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// inMemoryRolePresetDAO 内存版 IRolePresetDao，仅满足 create_role_preset 工具测试所需。
type inMemoryRolePresetDAO struct {
	list []*daosvc.RolePreset
}

func (m *inMemoryRolePresetDAO) Create(p *daosvc.RolePreset) (*daosvc.RolePreset, error) {
	for _, e := range m.list {
		if e.Name == p.Name {
			return nil, common.ErrDuplicateName(p.Name)
		}
	}
	if p.ID == "" {
		p.ID = "rp-test-" + p.Name
	}
	m.list = append(m.list, p)
	return p, nil
}
func (m *inMemoryRolePresetDAO) FindByID(id string) (*daosvc.RolePreset, error) {
	for _, e := range m.list {
		if e.ID == id {
			return e, nil
		}
	}
	return nil, nil
}
func (m *inMemoryRolePresetDAO) List() ([]*daosvc.RolePreset, error) {
	return m.list, nil
}
func (m *inMemoryRolePresetDAO) Update(p *daosvc.RolePreset) (*daosvc.RolePreset, error) {
	return p, nil
}
func (m *inMemoryRolePresetDAO) Delete(id string) error { return nil }
func (m *inMemoryRolePresetDAO) EnsureBuiltIns()         {}

// TestCreateRolePresetTool_MissingName 验证未给 name 时给出可纠偏提示，不创建。
func TestCreateRolePresetTool_MissingName(t *testing.T) {
	dao := &inMemoryRolePresetDAO{}
	tool := NewCreateRolePresetTool(dao)
	out, err := tool.Execute(jsonx.NewObject().Put("role", "x"), nil)
	if err == nil {
		t.Fatalf("name 为空应返回错误，got out=%q", out)
	}
	if !strings.Contains(err.Error(), "name 不能为空") {
		t.Fatalf("name 为空应提示，got %q", err.Error())
	}
	if dao.list != nil && len(dao.list) != 0 {
		t.Fatalf("name 为空时不应创建，list=%v", dao.list)
	}
}

// TestCreateRolePresetTool_CreatesWithDefaults 验证录入角色名即创建，缺省字段合理补全。
func TestCreateRolePresetTool_CreatesWithDefaults(t *testing.T) {
	dao := &inMemoryRolePresetDAO{}
	tool := NewCreateRolePresetTool(dao)
	out, err := tool.Execute(jsonx.NewObject().
		Put("name", "Python 性能优化专家").
		Put("role", "后端性能调优 / 技术顾问").
		Put("systemPrompt", "你是 Python 性能优化专家。"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(dao.list) != 1 {
		t.Fatalf("应创建 1 条，got %d", len(dao.list))
	}
	p := dao.list[0]
	if p.Name != "Python 性能优化专家" {
		t.Fatalf("name = %q", p.Name)
	}
	if p.Role != "后端性能调优 / 技术顾问" {
		t.Fatalf("role = %q", p.Role)
	}
	if p.Mode != "assistant" {
		t.Fatalf("默认 mode 应为 assistant，got %q", p.Mode)
	}
	// 空表时排序号应为 1（max 0 + 1）
	if p.SortOrder != 1 {
		t.Fatalf("SortOrder = %d, want 1", p.SortOrder)
	}
	if p.BuiltIn {
		t.Fatal("经工具创建的预设不应是内置")
	}
	if out == "" {
		t.Fatal("应返回成功提示")
	}
}

// TestCreateRolePresetTool_DuplicateName 验证同名不重复创建，给出友好提示。
func TestCreateRolePresetTool_DuplicateName(t *testing.T) {
	dao := &inMemoryRolePresetDAO{list: []*daosvc.RolePreset{
		{ID: "rp-1", Name: "已存在角色", Role: "r", Mode: "assistant"},
	}}
	tool := NewCreateRolePresetTool(dao)
	out, err := tool.Execute(jsonx.NewObject().Put("name", "已存在角色"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(dao.list) != 1 {
		t.Fatalf("重名时不应新增，仍应为 1 条，got %d", len(dao.list))
	}
	if !contains(out, "已存在同名角色预设") {
		t.Fatalf("应提示已存在同名，got %q", out)
	}
}

// TestCreateRolePresetTool_PersistsToTable 集成测试：用真实 SQLite DAO 验证角色真正落库到 role_presets 表。
func TestCreateRolePresetTool_PersistsToTable(t *testing.T) {
	dir := t.TempDir()
	ds, err := daoimpl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	dao := daoimpl.NewRolePresetDao(ds)
	// 先播一个内置，确保排序号接在末尾
	if _, err := dao.Create(&daosvc.RolePreset{Name: "内置示例", Role: "r", Mode: "assistant", SortOrder: 2, BuiltIn: true}); err != nil {
		t.Fatal(err)
	}

	tool := NewCreateRolePresetTool(dao)
	out, err := tool.Execute(jsonx.NewObject().
		Put("name", "小红书爆款文案写手").
		Put("role", "内容创作").
		Put("systemPrompt", "你是小红书爆款文案写手。").
		Put("mode", "plan"), nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := dao.List()
	if err != nil {
		t.Fatal(err)
	}
	// 1 内置 + 1 新建
	if len(list) != 2 {
		t.Fatalf("role_presets 应为 2 条，got %d", len(list))
	}
	var created *daosvc.RolePreset
	for _, p := range list {
		if p.Name == "小红书爆款文案写手" {
			created = p
		}
	}
	if created == nil {
		t.Fatal("新建角色未出现在 role_presets 表中")
	}
	if created.Mode != "plan" {
		t.Fatalf("mode = %q, want plan", created.Mode)
	}
	// 排序号应接在内置(2)之后 = 3
	if created.SortOrder != 3 {
		t.Fatalf("SortOrder = %d, want 3", created.SortOrder)
	}
	if !contains(out, created.ID) {
		t.Fatalf("返回提示应含新 id，got %q", out)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// TestCreateRolePresetTool_RegistryInvoke 端到端：经由工具注册表 Invoke（与 agent 循环调用工具的
// 同一入口）调用 create_role_preset，验证函数调用确实把角色持久化到 role_presets 表。
func TestCreateRolePresetTool_RegistryInvoke(t *testing.T) {
	dir := t.TempDir()
	ds, err := daoimpl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	dao := daoimpl.NewRolePresetDao(ds)

	reg := NewDefaultToolRegistry()
	reg.Register(NewCreateRolePresetTool(dao))

	res := reg.Invoke("create_role_preset", jsonx.NewObject().
		Put("name", "资深产品经理").
		Put("role", "产品规划 / 需求分析").
		Put("systemPrompt", "你是资深产品经理。").
		Put("mode", "plan"), nil)
	if !res.Ok {
		t.Fatalf("Invoke 应成功，got ok=%v output=%q", res.Ok, res.Output)
	}
	if !contains(res.Output, "资深产品经理") {
		t.Fatalf("返回提示应含角色名，got %q", res.Output)
	}
	list, err := dao.List()
	if err != nil {
		t.Fatal(err)
	}
	var found *daosvc.RolePreset
	for _, p := range list {
		if p.Name == "资深产品经理" {
			found = p
		}
	}
	if found == nil {
		t.Fatal("经注册表 Invoke 调用后，role_presets 表中未找到该角色（函数调用未真正落库）")
	}
	if found.Mode != "plan" || found.Role != "产品规划 / 需求分析" {
		t.Fatalf("落库字段不符：mode=%q role=%q", found.Mode, found.Role)
	}

	// 未知工具名应返回失败且 ok=false，不 panic。
	bad := reg.Invoke("no_such_tool", jsonx.NewObject(), nil)
	if bad.Ok {
		t.Fatal("未知工具应返回 ok=false")
	}
}

