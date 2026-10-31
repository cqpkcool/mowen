package nodes

// 本文件钉 2026-10-26 用户裁定的那一手：交付物的文件名**由模型在整理成稿这一刻起好**。
//
// 「告诉 AI 这么干」住在本节点的提示词里（constraintPrompt 那段「输出文件名」与 constraintRepairPrompt
// 那句「原样保留」），它是这条链唯一读者是模型的入口——那两段话整段删掉，工程侧的回落链照旧全绿
// （链本身由 workspace_naming_test.go 钉着），但模型永远学不会写 `__fileStem__`，
// 于是每一份交付都掉到「数据第一个文本」那一级：文件照落、回执照绿、名字是错的。
// 「配置与提示词填了却没人读」正是泛化要消灭的那类静默，所以判据必须落在提示词文本上。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/template/render"
)

// namingTestForm 一份两栏形状的最小模板推出来的契约（骨架与顶层键都从字节现推，与线上一条路）。
func namingTestForm(t *testing.T) constraintForm {
	t.Helper()
	tpl := []byte(`<h1>{{.title}}</h1><ul>{{range .items}}<li>{{.}}</li>{{end}}</ul>`)
	return constraintForm{schema: render.DocSchemaOf(tpl), require: []string{"title"}}
}

// TestConstraintPromptTeachesTheNamingChain 生成那一次的提示词要点名保留键、四级取名次序与「落盘前摘键」的承诺。
func TestConstraintPromptTeachesTheNamingChain(t *testing.T) {
	p := constraintPrompt("素材正文", namingTestForm(t), "")
	// 键名与次序逐字：模型写出的顶层键必须与工程侧读的那一枚一模一样（写成 __filename__ 就没人取得到），
	// 四级次序缺一条就会退化成「一律写姓名」——那正是被撤掉的那把尺换了个地方长回来。
	for _, needle := range []string{artifactFileStemKey, "输出文件名", "姓名", "文档名称", "上传文档的原文件名", "照内容起一个"} {
		if !strings.Contains(p, needle) {
			t.Errorf("提示词里没有 %q，模型学不会这一手：%s", needle, p)
		}
	}
	// 承诺侧也要在：模型若以为这一枚键会进交付数据，就可能把它当栏目写进模板引用里。
	if !strings.Contains(p, "整键摘掉") {
		t.Error("提示词没说这一枚键会在落盘前被整键摘掉，模型会以为它是内容的一部分")
	}
	// 占位名不许：链上每一级都过这把尺，提前在提示词里说破，省下一次重问。
	if !strings.Contains(p, "待填写") {
		t.Error("提示词没拦住「待填写」这类占位主干")
	}
}

// TestConstraintRepairPromptKeepsTheStem 重问那一次要保住上一轮起好的主干：
// 重问那句是「重新输出完整的一份 JSON」，不点名带着它，模型会顺手丢掉骨架之外的这一枚；
// 名字一改，两轮交付就落在两个目录里（同一份文档的两版互不相认）。
func TestConstraintRepairPromptKeepsTheStem(t *testing.T) {
	rep := render.ValidateDocData([]byte(`{"` + artifactFileStemKey + `":"季度纪要","title":""}`))
	p := constraintRepairPrompt(namingTestForm(t), "上一轮那份", rep)
	if !strings.Contains(p, artifactFileStemKey) {
		t.Errorf("重问提示词没点名保留键（模型会换一个名，两轮交付分成两个目录）：%s", p)
	}
	if !strings.Contains(p, "原样保留") {
		t.Error("重问提示词没要求主干原样保留")
	}
}
