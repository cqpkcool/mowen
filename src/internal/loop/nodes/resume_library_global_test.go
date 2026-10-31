package nodes

// 模板库「存放位置」这一条口径的正面钉子（2026-10-24 改址：新增模板与内置/内容模板存到**同一处**）。
//
// 住独立文件而不塞进 resume_nodes_test.go：那一片已顶在 1000 行体量围栏上，
// 而这一条钉子自带一整段「为什么夹具必须把两个目录分开」的说明，塞进去就得靠删别人的注释腾地方。

import (
	"path/filepath"
	"strings"
	"testing"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// TestResumeLibraryIsGlobalNotPerWorker 新增模板与内容模板存在**同一处**：员工工作目录与数据根
// 刻意分开时，节点仍要从全局库里读出面板上传的那一份。
//
// 这是 2026-10-24 存储改址的正面钉子。旧状是「每个员工工作目录一份 resume-templates/」，
// 面板（数据根）与节点（工作目录）各解各的，新增模板就落在两个不同的地方——
// 面板上选得出、执行时读不到，是一条没有任何回执的静默失败。内置那 9 套对哪个员工都一视同仁，
// 新增的也该一视同仁。
//
// ⚠ 夹具里两个目录**必须分开**：像 newResumeCtx 那样让 DataRoot 与工作目录合成同一个临时目录，
// 走回老路也照样绿，这条回归就量不出东西。
func TestResumeLibraryIsGlobalNotPerWorker(t *testing.T) {
	ctx, _ := newResumeCtx(t, loopdao.LoopNodeTemplateRender, `{"templateMode":"builtin"}`)
	root := t.TempDir()
	ctx.DataRoot = root
	ctx.WorkspaceRoot = filepath.Join(root, "workspace")
	ctx.Host = &daosvc.Worker{Name: "某个员工", WorkingDir: filepath.Join(root, "workspace", "某个员工")}

	// 面板那一侧：新增模板存进全局库（render.SaveUserTemplate 用的正是 resumeTplBaseDir 那一处）。
	id, err := render.SaveUserTemplate(render.ResumeLibraryBase(root), "新增模板",
		`<html><body>【全局】{{.Basic.Name}}</body></html>`)
	if err != nil {
		t.Fatalf("存全局模板失败：%v", err)
	}
	// 节点这一侧解出来的库目录，必须与面板落盘处逐字相同。
	got, err := resumeLibraryDir(ctx)
	if err != nil {
		t.Fatalf("resumeLibraryDir 失败：%v", err)
	}
	if want := render.ResumeLibraryBase(root); got != want {
		t.Fatalf("节点解的模板库=%q，面板落盘处=%q（两处不同＝面板列得出、节点读不到）", got, want)
	}
	tpl, err := resolveResumeTemplate(got, id)
	if err != nil {
		t.Fatalf("节点读不到面板新增的那份模板：%v（模板库=%q）", err, got)
	}
	if tpl.ID != id || !strings.Contains(string(tpl.Bytes), "【全局】") {
		t.Errorf("读到的不是新增的那一份：%+v", tpl)
	}
}
