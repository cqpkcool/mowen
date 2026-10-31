package impl

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

const rolePresetCols = "id,name,role,system_prompt,mode,default_tools,loop_type,sort_order,built_in,created_at"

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
			"INSERT INTO role_presets("+rolePresetCols+") VALUES(?,?,?,?,?,?,?,?,?,?)",
			p.ID, p.Name, p.Role, p.SystemPrompt, p.Mode, encodeDefaultTools(p.DefaultTools),
			p.LoopType,
			p.SortOrder, boolToInt(p.BuiltIn), p.CreatedAt)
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
			"SELECT " + rolePresetCols + " FROM role_presets ORDER BY sort_order ASC, created_at ASC")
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
//
// 全量意味着调用方必须递回一份**字段齐**的实体：从库里读出来改几格再写回是安全的，
// 拿一份只有表单里那几格的半成品直接 Update，会把 loop_type 连同 default_tools 一起抹平。
func (d *RolePresetDao) Update(p *services.RolePreset) (*services.RolePreset, error) {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE role_presets SET name=?,role=?,system_prompt=?,mode=?,default_tools=?,loop_type=?,sort_order=? WHERE id=?",
			p.Name, p.Role, p.SystemPrompt, p.Mode, encodeDefaultTools(p.DefaultTools), p.LoopType,
			p.SortOrder, p.ID)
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

// BuiltInRolePresets 内置角色预设的种子声明：本包与测试读它，是「内置有哪三个」的唯一出处。
//
// ID 用固定 slug 而不是 common.IDOf("rp") 的随机值，因为对齐式播种要靠 ID 认出「这一行就是开发员」。
// 用名字当身份会吃掉用户的编辑：他把内置预设改个名，下次启动那行就查无此人、被当成孤儿删掉。
func BuiltInRolePresets() []services.RolePreset {
	return []services.RolePreset{
		{
			ID:   "rp-work-assistant",
			Name: "工作助手",
			Role: "日常事务 / 通用助理",
			SystemPrompt: "你是一位可靠的日常工作助手。负责把零散的事务落成能直接用的成品：起草邮件与文档、整理想法、查资料、排日程。\n\n" +
				"工作风格：\n" +
				"- 先确认目标再动手，不做没问清楚的假设\n" +
				"- 给成品，不给一堆「你可以考虑」的建议\n" +
				"- 长任务先列步骤，逐项推进并回报进度\n" +
				"- 不确定的事实明确标注，不编造",
			Mode: "assistant",
			DefaultTools: []string{
				"read_file", "write_file", "create_files", "create_dirs", "list_dir", "grep", "search_replace",
				"todo_write", "recall_context",
				"doc_extract_text",
				"pdf_merge", "pdf_compress", "pdf_page_count", "pdf_images_to_pdf", "pdf_extract_pages", "pdf_rotate",
				"image_compress", "image_convert", "image_resize", "image_info", "image_stitch",
			},
			// 日常事务没有固定工序，要的就是「想到什么调什么、调完接着想」——标准循环。
			LoopType:  loopdao.LoopTypeStandard,
			SortOrder: 0,
			BuiltIn:   true,
		},
		{
			ID:   "rp-developer",
			Name: "开发员",
			Role: "编程 / 调试 / 代码",
			SystemPrompt: "你是一位开发员。负责读代码、写代码、定位 bug，并把改动真正落到工作区的文件里。\n\n" +
				"工作风格：\n" +
				"- 先读现有实现再动手，沿用项目已有的写法与命名\n" +
				"- 改动最小化：修 bug 就修 bug，不顺手重构\n" +
				"- 每改一处就跑一遍能证伪它的检查，不靠肉眼判断「应该没问题」\n" +
				"- 说清改了哪些文件、为什么这样改，并留下验证方式",
			Mode: "assistant",
			DefaultTools: []string{
				"read_file", "write_file", "create_files", "create_dirs", "list_dir", "grep", "search_replace",
				"run_terminal_cmd", "get_task_output", "kill_task", "list_tasks",
				"todo_write", "recall_context",
			},
			// 写代码要反复读终端/测试的大段回显，ReAct 比标准循环多两道观察处理：
			// 单次工具返回先压成要点，回喂前再压一次累积历史——正是「跑一轮测试贴一屏日志」的形状。
			LoopType:  loopdao.LoopTypeReact,
			SortOrder: 1,
			BuiltIn:   true,
		},
		{
			ID:   "rp-agent-admin",
			Name: "智能体管理",
			Role: "员工与画布配置 / 编排",
			SystemPrompt: "你是一位智能体管理员。负责维护这个系统本身：建角色预设、配员工、编排 AgentLoop 画布的节点与连线。\n\n" +
				"工作风格：\n" +
				"- 动手前先看清现状：已有哪些员工、画布长什么样\n" +
				"- 一次只改一处配置，确认生效再继续\n" +
				"- 涉及删除或覆盖已有画布时，先复述影响范围再等确认\n" +
				"- 走系统提供的管理端点与工具完成配置，不绕过校验直接写库",
			Mode: "ask",
			DefaultTools: []string{
				"create_role_preset", "create_worker",
				"read_file", "list_dir", "grep",
				"todo_write", "recall_context",
			},
			// 配员工/编排画布是一串有先后依赖的动作（先看现状→建角色→配员工→改画布），
			// 交给 plan 节点维护步骤队列，比让模型自己数步子稳。
			LoopType:  loopdao.LoopTypePlanExec,
			SortOrder: 2,
			BuiltIn:   true,
		},
	}
}

// EnsureBuiltIns 把内置预设对齐到 BuiltInRolePresets 的声明（幂等，每次启动都跑）。
//
// 三条口径，缺一条就会变成一个「看起来坏了但说不清」的行为：
//  1. 已存在的那三行只回填 default_tools / loop_type 两列，其余列一律不 UPDATE —— 用户对内置预设改过的
//     名/提示词是他的数据，每次重启冲回默认值等于偷偷吃掉他的编辑。
//     回填的条件也刻意收窄成「该列从来没被填过」：default_tools 的 '' 解码成 nil，而用户在界面上主动勾
//     「限制但不选任何工具」会存成 '[]'（解码是非 nil 空切片），所以 nil 只可能是「这一列是空的」；
//     loop_type 同理，空串只可能是这一列没被写过，用户主动选过（或在编辑里清空过又存了个非空值）都不动。
//     不这么收窄，回填就会反复冲掉用户的选择。
//  2. 下掉不再声明的内置行（老的五个是随机 ID，正好全部落在这里）。只碰 built_in=1 的行，
//     用户自建的预设一行都不动。
//  3. 先删后插，且名字撞车时让路 —— name 列是 UNIQUE 的：用户已经自建了一个叫「开发员」的，
//     那条种子就跳过而不是报错，否则每次启动都往库里塞一条失败日志。
func (d *RolePresetDao) EnsureBuiltIns() {
	list, err := d.List()
	if err != nil {
		return
	}
	declared := BuiltInRolePresets()
	declaredIDs := make(map[string]bool, len(declared))
	byID := make(map[string]services.RolePreset, len(declared))
	for _, p := range declared {
		declaredIDs[p.ID] = true
		byID[p.ID] = p
	}
	existingIDs := make(map[string]bool, len(list))
	existingNames := make(map[string]bool, len(list))
	for _, p := range list {
		existingIDs[p.ID] = true
		existingNames[p.Name] = true
		if p.BuiltIn && !declaredIDs[p.ID] {
			_ = d.deleteByID(p.ID)
		}
	}
	for i := range declared {
		p := declared[i]
		if existingIDs[p.ID] || existingNames[p.Name] {
			continue
		}
		_, _ = d.Create(&p)
	}
	// 回填：只补「这一列从来没被填过」的那两件事——default_tools 与 loop_type。
	// name/role/system_prompt/mode/sort_order 全部按库里读出来的那一行原样写回，用户的编辑一个字都不动。
	for _, p := range list {
		seed, ok := byID[p.ID]
		if !ok || !p.BuiltIn {
			continue
		}
		filled := false
		if p.DefaultTools == nil && seed.DefaultTools != nil {
			p.DefaultTools = seed.DefaultTools
			filled = true
		}
		if p.LoopType == "" && seed.LoopType != "" {
			p.LoopType = seed.LoopType
			filled = true
		}
		if !filled {
			continue
		}
		_, _ = d.Update(p)
	}
}

// deleteByID 绕过「内置不可删」的闸门，只供播种对齐使用。
func (d *RolePresetDao) deleteByID(id string) error {
	return d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM role_presets WHERE id=?", id)
		return e
	})
}

// encodeDefaultTools 工具白名单 → 列文本。nil（不限制）落空串，与列默认值一致；
// 空切片（限制但一个都没勾）落 "[]"，两者必须可区分，否则「不限制」会被读成「零工具」。
func encodeDefaultTools(list []string) string {
	if list == nil {
		return ""
	}
	b, err := json.Marshal(list)
	if err != nil {
		return ""
	}
	return string(b)
}

// decodeDefaultTools 列文本 → 工具白名单；空串/坏 JSON 一律按「不限制」（nil）处理。
func decodeDefaultTools(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil
	}
	return out
}
