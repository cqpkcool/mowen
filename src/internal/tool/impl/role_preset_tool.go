package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ------------------------------------------------------------ create_role_preset

type createRolePresetTool struct {
	*services.BaseTool
	presets daosvc.IRolePresetDao
}

// NewCreateRolePresetTool 让 AI 自主创建角色预设并写入预设角色表（role_presets）的工具。
//
// 与 NewCreateWorkerTool 同构：依赖一个 DAO，无 DAO 时（纯文件冒烟）不注册。
// 录入「角色名」即可创建该角色，可选补充角色定位 / 系统提示词 / 默认模式；
// 创建成功后该角色即出现在 worker 配置弹窗的「角色预设」下拉框中。
func NewCreateRolePresetTool(presets daosvc.IRolePresetDao) *createRolePresetTool {
	return &createRolePresetTool{
		BaseTool: services.NewBaseTool("create_role_preset",
			"创建并保存一个角色预设（角色卡），写入「预设角色表」，供 worker 配置弹窗的「角色预设」下拉框直接选用。\n"+
				"【何时调用】当用户要求「新建 / 增加一个角色」「把这个角色存为预设」「记住这个角色设定」"+
				"或明确给出角色名与定位（例如：Python 性能优化专家、小红书爆款文案写手、资深产品经理）并希望持久化时调用。\n"+
				"【如何填写】\n"+
				"· name：角色预设的显示名称（必填，一句话中文角色名，如「Python 性能优化专家」），同一预设表内不可重复；\n"+
				"· role：一句话角色定位（如「后端性能调优 / 技术顾问」），帮助识别，可选；\n"+
				"· systemPrompt：该角色的系统提示词（可选但强烈建议）：用中文描述它的目标、专业知识、工作方式、语气与约束，越具体越称职；\n"+
				"· mode：可选，默认对话模式（assistant / plan / ask），不填取 assistant。\n"+
				"· defaultTools：可选，该角色的默认工具白名单（工具名字符串数组）。用户说「这个角色只用得上 X / 不要给它 Y」时填写；"+
				"不填表示不限制，套用该预设的 worker 保持它原有的工具勾选。\n"+
				"【结果】创建成功后返回新角色预设的 id 与名称，并提示它已出现在「角色预设」下拉框中。",
			false, "worker",
			services.Schema(services.Obj(
				"name", services.Str("角色预设的显示名称（必填）：一句话中文角色名，如「Python 性能优化专家」「小红书爆款文案写手」，同一预设表内不可重复。"),
				"role", services.Str("一句话角色定位 / 描述（可选）：如「后端性能调优 / 技术顾问」，便于用户在下拉框中识别。"),
				"systemPrompt", services.Str("该角色的系统提示词（可选但强烈建议）：用中文描述其目标、专业知识、工作方式、语气与约束，越具体越称职。"),
				"mode", services.Str("默认对话模式（可选）：assistant / plan / ask，不填则 assistant。"),
				"defaultTools", services.Arr("该角色的默认工具名白名单（可选）：每项是一个已注册工具名，如 read_file / write_file / run_terminal_cmd。",
					services.Str("工具名")),
			), "name")),
		presets: presets,
	}
}

func (t *createRolePresetTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if t.presets == nil {
		return "", fmt.Errorf("当前环境未启用角色预设存储，无法创建角色预设")
	}
	if args == nil || args.IsEmpty() {
		return "", fmt.Errorf("参数不能为空")
	}
	name := strings.TrimSpace(args.Str("name"))
	if common.IsBlank(name) {
		return "", fmt.Errorf("name 不能为空，请先确定这个角色预设的名称")
	}

	// 重名检测：避免直接落到 sqlite UNIQUE 约束，给出可纠偏的中文提示。
	if list, err := t.presets.List(); err == nil {
		for _, p := range list {
			if p.Name == name {
				return "已存在同名角色预设「" + name + "」，无需重复创建。", nil
			}
		}
	}

	rp := &daosvc.RolePreset{
		Name:         name,
		Role:         common.FirstNonBlank(strings.TrimSpace(args.Str("role")), ""),
		SystemPrompt: common.Nz(args.Str("systemPrompt")),
		Mode:         common.FirstNonBlank(strings.TrimSpace(args.Str("mode")), "assistant"),
		BuiltIn:      false,
	}
	// 缺键 = 不限制（nil）；显式空数组 = 限制但零工具。不要对缺键调用 StrList，
	// 那会把「不限制」写成 "[]"，套预设的人莫名得到一个没有任何工具的角色。
	if args.Has("defaultTools") {
		rp.DefaultTools = args.StrList("defaultTools")
	}
	// 排到末尾：sort_order 取现有最大值 + 1，保证新建项出现在下拉框底部。
	if list, err := t.presets.List(); err == nil {
		maxOrder := 0
		for _, p := range list {
			if p.SortOrder >= maxOrder {
				maxOrder = p.SortOrder
			}
		}
		rp.SortOrder = maxOrder + 1
	}

	created, err := t.presets.Create(rp)
	if err != nil {
		if common.ErrCode(err) == common.CodeDuplicateName {
			return "", fmt.Errorf("已存在同名角色预设「%s」，无需重复创建。", name)
		}
		return "", fmt.Errorf("创建角色预设失败：%s", err)
	}
	modeNote := ""
	if created.Mode != "assistant" {
		modeNote = "，默认模式=" + created.Mode
	}
	return fmt.Sprintf("已创建角色预设「%s」（id=%s%s）。它现在会出现在 worker 配置弹窗的「角色预设」下拉框中，用户可直接选用。",
		created.Name, created.ID, modeNote), nil
}
