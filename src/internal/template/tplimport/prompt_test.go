package tplimport

import (
	"strings"
	"testing"
)

// TestDefaultSpecMentionsTemplateScope 说明书里必须点明「整篇文档都是模板、重复结构收成循环」这一规则：
// 成品文档档（接口文档、参考手册这类）下模型常犯两种错——要么把整篇当死内容（不循环），
// 要么照简历那套把「真实内容章节」整段删掉。用户裁定（2026-10-26 床带-开放接口.docx 那次）
// 这一类文档整篇都是模板，只有结构重复的位置收成 {{range}}，表头行保持原文字。少这一句，
// 模型就回到「只取框架、删掉正文」那一条老路，生成的接口模板里参数表全是死文本。
func TestDefaultSpecMentionsTemplateScope(t *testing.T) {
	spec := DefaultSpec()
	for _, want := range []string{
		"模板覆盖整篇文档",
		"{{range",
		"表头",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("缺省说明书缺 %q：模板「整篇覆盖 + 重复收循环」这条规则没讲给模型听，它会把参数表写成死内容", want)
		}
	}
}

// TestConvertPromptPointsAtTemplateScope 成品文档档的任务指令必须点名「整篇覆盖、重复收循环」，
// 否则它与 DefaultSpec 里那段规则互相打架、模型照更靠近末尾的那句办（taskLine 在最前，等于白说）。
func TestConvertPromptPointsAtTemplateScope(t *testing.T) {
	task := taskLine(ModeConvert, "")
	if !strings.Contains(task, "模板覆盖整篇文档") {
		t.Errorf("成品文档档任务指令没点名整篇覆盖：%q", task)
	}
	if !strings.Contains(task, "{{range}}") {
		t.Errorf("成品文档档任务指令没点名重复收循环：%q", task)
	}
}
