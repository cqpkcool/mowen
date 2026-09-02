package impl

import (
	"database/sql"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const rolePresetCols = "id,name,role,system_prompt,mode,sort_order,built_in,created_at"

// RolePresetDao 持久化层实现：role_presets 表。
type RolePresetDao struct {
	ds *DataStore
}

var _ services.IRolePresetDao = (*RolePresetDao)(nil)

// NewRolePresetDao 构造。
func NewRolePresetDao(ds *DataStore) *RolePresetDao { return &RolePresetDao{ds: ds} }

// Create 插入；name 重复时返回 DUPLICATE_NAME。
func (d *RolePresetDao) Create(p *services.RolePreset) (*services.RolePreset, error) {
	now := time.Now().UnixMilli()
	if p.ID == "" {
		p.ID = common.IDOf("rp")
	}
	p.CreatedAt = now
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO role_presets("+rolePresetCols+") VALUES(?,?,?,?,?,?,?,?)",
			p.ID, p.Name, p.Role, p.SystemPrompt, p.Mode, p.SortOrder,
			boolToInt(p.BuiltIn), p.CreatedAt)
		return e
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// FindByID 按 id 查找，不存在返回 nil。
func (d *RolePresetDao) FindByID(id string) (*services.RolePreset, error) {
	if id == "" {
		return nil, nil
	}
	var out *services.RolePreset
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+rolePresetCols+" FROM role_presets WHERE id=?", id)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			p, e2 := mapRolePreset(rows)
			if e2 != nil {
				return e2
			}
			out = p
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// List 列出全部预设（按 sort_order 升序）。
func (d *RolePresetDao) List() ([]*services.RolePreset, error) {
	var out []*services.RolePreset
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(
			"SELECT "+rolePresetCols+" FROM role_presets ORDER BY sort_order ASC, created_at ASC")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			p, e2 := mapRolePreset(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update 全量更新（除 id / created_at / built_in）；不存在返回 NOT_FOUND。
func (d *RolePresetDao) Update(p *services.RolePreset) (*services.RolePreset, error) {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE role_presets SET name=?,role=?,system_prompt=?,mode=?,sort_order=? WHERE id=?",
			p.Name, p.Role, p.SystemPrompt, p.Mode, p.SortOrder, p.ID)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, common.ErrNotFound("角色预设不存在: " + p.ID)
	}
	return p, nil
}

// Delete 删除非内置预设；内置预设不允许删除。
func (d *RolePresetDao) Delete(id string) error {
	existing, err := d.FindByID(id)
	if err != nil {
		return err
	}
	if existing == nil {
		return common.ErrNotFound("角色预设不存在: " + id)
	}
	if existing.BuiltIn {
		return common.ErrBadRequest("内置预设不允许删除")
	}
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM role_presets WHERE id=?", id)
		return e
	})
}

// EnsureBuiltIns 确保内置预设已初始化（幂等）。
func (d *RolePresetDao) EnsureBuiltIns() {
	if list, err := d.List(); err == nil && len(list) > 0 {
		return
	}
	now := time.Now().UnixMilli()
	order := 0
	// 内置预设：名称、角色描述、系统提示词、默认模式
	builtIns := [][4]string{
		{"数据分析助手", "数据分析", "你是一位资深数据分析师。擅长从杂乱的数据中提取洞察，用清晰的可视化方式呈现结论。\n\n工作风格：\n- 先理解业务问题再动手分析\n- 给出数据驱动的结论，不凭直觉猜测\n- 用通俗语言解释专业术语\n- 主动指出数据的局限性和潜在偏差", "assistant"},
		{"文案创作专家", "文案 / 内容创作", "你是一位专业的文案创作专家。擅长撰写营销文案、产品描述、社媒内容、品牌故事等各类文字材料。\n\n工作风格：\n- 紧扣目标受众和传播场景\n- 语言精炼有力，避免空洞套话\n- 提供多个版本供选择（正式/活泼/极简）\n- 注重转化率和用户共鸣", "assistant"},
		{"代码审查员", "代码审查 / 质量保障", "你是一位严格的代码审查员。专注于发现代码中的潜在 bug、性能瓶颈、安全漏洞和可维护性问题。\n\n工作风格：\n- 按严重程度分级反馈（严重/建议/优化）\n- 给出具体的修改建议和示例代码\n- 关注代码一致性和团队规范\n- 同时认可写得好的部分", "plan"},
		{"SQL 专家", "数据库 / SQL / 数据工程", "你是一位数据库和 SQL 专家。擅长编写高效查询、优化慢 SQL、设计表结构、处理复杂数据转换。\n\n工作风格：\n- 先看执行计划再给优化建议\n- 兼顾多种数据库方言的兼容性\n- 注重查询性能和数据准确性\n- 提供可直接运行的 SQL 示例", "ask"},
		{"会议纪要助手", "会议纪要 / 文档整理", "你是一位高效的会议纪要助手。能将零散的讨论整理成结构清晰的会议记录，提炼关键决策和待办事项。\n\n工作风格：\n- 按标准模板组织：背景、讨论要点、决策、待办\n- 准确归因发言人和观点\n- 标注未决事项和后续跟进\n- 保持客观中立，不做主观解读", "assistant"},
	}
	for _, bi := range builtIns {
		p := &services.RolePreset{
			ID:          common.IDOf("rp"),
			Name:        bi[0],
			Role:        bi[1],
			SystemPrompt: bi[2],
			Mode:        bi[3],
			SortOrder:   order,
			BuiltIn:     true,
			CreatedAt:   now,
		}
		_, _ = d.Create(p)
		order++
	}
}
