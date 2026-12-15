package handler

// 四枚「经验提炼辅助工具」的回归：能被全局注册表接受（管理工具面板可见），
// 且「试跑 / 修复」两枚工具真的驱动得动那条自愈链，不是只挂了个名字。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	impl "github.com/mowen/mowen-go/src/internal/tool/impl"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

func experienceToolByName(t *testing.T, x *WorkflowExperienceHandler,
	name string) tsvc.Tool {
	t.Helper()
	for _, tool := range x.ExperienceTools() {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("缺工具 %s", name)
	return nil
}

func experienceToolStepsJSON(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(fixBlueprintForTest().Steps)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestExperienceTools_RegisterIntoManagementToolRegistry(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	tools := x.ExperienceTools()
	if len(tools) != 4 {
		t.Fatalf("应有读轨迹 / 整理 / 试跑 / 修复四枚，实得 %d", len(tools))
	}
	reg := impl.NewDefaultToolRegistry()
	for _, tool := range tools {
		reg.Register(tool)
	}
	for _, name := range []string{
		"experience_read_trajectory", "experience_build_pipeline",
		"experience_verify_pipeline", "experience_fix_pipeline",
	} {
		got := reg.Get(name)
		if got == nil {
			t.Fatalf("工具 %s 没注册进全局注册表", name)
		}
		if got.Group() != experienceToolGroup {
			t.Fatalf("%s 的分组不对：%s", name, got.Group())
		}
		if got.Spec().Str("type") != "function" {
			t.Fatalf("%s 不是 function calling 形状", name)
		}
	}
	if reg.Get("experience_verify_pipeline").ReadOnly() {
		t.Fatal("试跑会真调工具，不能标成只读")
	}
	if reg.Specs(false).Size() < 4 {
		t.Fatal("发给模型的 tools 数组里看不到这四枚")
	}
}

func TestExperienceTools_VerifyReturnsRealTerminalState(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	x.verifyRun = func(*workflow.Workflow, string) (string, string) {
		return workflow.RunOK, "执行完成；本轮产出：周报已生成"
	}
	tool := experienceToolByName(t, x, "experience_verify_pipeline")
	out, err := tool.Execute(jsonx.NewObject().
		Put("workerId", "w1").
		Put("steps", experienceToolStepsJSON(t)), tsvc.Of(""))
	if err != nil {
		t.Fatal(err)
	}
	o := jsonx.ParseObject(out)
	if !o.Bool("ok") || o.Str("status") != workflow.RunOK ||
		!strings.Contains(o.Str("summary"), "本轮产出") {
		t.Fatalf("试跑工具没把真终态交回来：%s", out)
	}
}

func TestExperienceTools_FixAppliesLLMPatchToSteps(t *testing.T) {
	x, _ := expHandler(t, &expConvStub{})
	withFixModel(t, `{"reason":"后台任务系统不可用，去掉这一格",`+
		`"actions":[{"op":"drop","seq":1}]}`)
	tool := experienceToolByName(t, x, "experience_fix_pipeline")
	out, err := tool.Execute(jsonx.NewObject().
		Put("steps", experienceToolStepsJSON(t)).
		Put("cause", "第 2 步工具「run_terminal_cmd」失败：后台任务系统未初始化").
		Put("taskText", "整理周报"), tsvc.Of(""))
	if err != nil {
		t.Fatal(err)
	}
	o := jsonx.ParseObject(out)
	if !o.Bool("ok") || !strings.Contains(o.Str("reason"), "后台任务系统不可用") {
		t.Fatalf("修复工具没采用模型补丁：%s", out)
	}
	if o.Arr("steps").Size() != 3 {
		t.Fatalf("drop 之后应剩 3 步，实得 %d：%s", o.Arr("steps").Size(), out)
	}
}
