package impl

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/skill/model"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// SkillTool 把 Skill 桥接为 Mowen 内置 Tool（group="skill"）。
// 对应 Java com.mowen.chatroom.skill.internal.SkillTool
// （grok-build 的「Skill 工具」）。模型可通过 function-calling 调用本工具，
// 执行即按参数渲染对应 skill 的指令正文并回传给模型。
//
// 实现 tsvc.Tool：嵌入 *tsvc.BaseTool 获取 Name/Description/ReadOnly/Group/
// Semantics/Parameters/Spec 默认实现，仅补 Execute。
type SkillTool struct {
	*tsvc.BaseTool
	skill    spi.Skill
	renderer spi.SkillRenderer
}

// NewSkillTool 构造 skill 桥接工具。
func NewSkillTool(skill spi.Skill, renderer spi.SkillRenderer) *SkillTool {
	desc := skill.Description()
	if wtu := skill.WhenToUse(); wtu != "" {
		desc = desc + "（适用场景：" + wtu + "）"
	}
	params := tsvc.Schema(
		tsvc.Obj("args", tsvc.Str("调用参数，将替换 skill 中的 $ARGUMENTS 等变量")),
	)
	return &SkillTool{
		BaseTool: tsvc.NewBaseTool(skill.Name(), desc, true, "skill", params),
		skill:    skill,
		renderer: renderer,
	}
}

// Execute 执行；返回给模型的文本结果（渲染后的指令正文）。
// 对应 Java SkillTool.execute(JSONObject, ToolContext)。
//
// 语义陷阱：Java 在 execute 内部 catch 全部异常，失败时返回「skill 执行失败: ...」字符串
// 而非抛出异常。这里同样用 recover 兜底 panic，保证失败也以字符串回传（nil error）。
func (t *SkillTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (result string, err error) {
	defer func() {
		if r := recover(); r != nil {
			result = "skill 执行失败: " + fmt.Sprintf("%v", r)
			err = nil
		}
	}()

	a := ""
	if args != nil {
		a = args.Str("args")
	}
	var sid string
	if ctx != nil {
		sid = ctx.SessionID()
	}
	sc := model.OfSkillContext(t.skill.Path(), sid)
	if t.renderer == nil {
		return t.skill.Body(), nil
	}
	return t.renderer.Render(t.skill, a, sc), nil
}
