package web

// 「服务」与「自动化」两枚父类分开的静态围栏（2026-11-07 用户裁定）。
//
// 缺陷形状：原来一枚「服务与自动化」把四行平铺在同一张 .ctx-sub 里，服务状态（开机自启 /
// Qdrant 进程）和流程入口（定时任务 / 工作流）混在一起。叶子 id 一个都没换，所以「只看 id 在不在」
// 的判据对「又把四行并回一组」这种回归恒绿 —— 必须量**归属**，也就是每一行落在谁的 .ctx-sub 里。
// 真浏览器那一半在 e2e/verify_workflow.js（量的也是 DOM 父子关系，不是源码字符串）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTsMenuServiceAndAutomationAreSeparateGroups(t *testing.T) {
	html := lf(readStatic(t, "index.html"))

	for _, needle := range []string{
		`id="tsMenuGroupService"`, `id="tsMenuGroupAutomation"`,
		"<span>服务</span>", "<span>自动化</span>",
	} {
		if !strings.Contains(html, needle) {
			t.Errorf("装配后的 index.html 少了 %s：两枚父类要各自成立", needle)
		}
	}
	if strings.Contains(html, "<span>服务与自动化</span>") {
		t.Error("旧的合并分类「服务与自动化」又回来了：用户裁定两类不要放到一起")
	}

	// 菜单顺序固定为 配置与维护 / 服务 / 自动化 / 开发与调试，按 id 切出两枚父类的整段，
	// 段内出现哪些叶子 id 就是它们的归属。
	iSvc := strings.Index(html, `id="tsMenuGroupService"`)
	iAuto := strings.Index(html, `id="tsMenuGroupAutomation"`)
	iDev := strings.Index(html, `id="tsMenuGroupDev"`)
	if iSvc < 0 || iAuto < 0 || iDev < 0 || !(iSvc < iAuto && iAuto < iDev) {
		t.Fatalf("父类顺序不对：service=%d automation=%d dev=%d", iSvc, iAuto, iDev)
	}
	svc, auto := html[iSvc:iAuto], html[iAuto:iDev]

	for _, c := range []struct{ what, block, id string }{
		{"开机自启归服务", svc, `id="tsMenuAutostart"`},
		{"Qdrant 归服务", svc, `id="tsMenuQdrant"`},
		{"定时任务归自动化", auto, `id="tsMenuTasks"`},
		{"工作流归自动化", auto, `id="tsMenuWorkflow"`},
	} {
		if !strings.Contains(c.block, c.id) {
			t.Errorf("%s：这一组里找不到 %s", c.what, c.id)
		}
	}
	for _, c := range []struct{ what, block, id string }{
		{"定时任务不许混进服务组", svc, `id="tsMenuTasks"`},
		{"工作流不许混进服务组", svc, `id="tsMenuWorkflow"`},
		{"开机自启不许混进自动化组", auto, `id="tsMenuAutostart"`},
		{"Qdrant 不许混进自动化组", auto, `id="tsMenuQdrant"`},
	} {
		if strings.Contains(c.block, c.id) {
			t.Errorf("%s：%s 出现在了另一枚父类里", c.what, c.id)
		}
	}
	// 两组各自都要有且仅有一层 .ctx-sub（拆组不许变成嵌套子菜单）。
	if strings.Count(svc, `class="ctx-sub"`) != 1 || strings.Count(auto, `class="ctx-sub"`) != 1 {
		t.Errorf("子菜单层数不对：service=%d automation=%d（各须 1）",
			strings.Count(svc, `class="ctx-sub"`), strings.Count(auto, `class="ctx-sub"`))
	}
}

// TestTsMenuSplitHasABrowserTooth 静态那一半判形状，真机那一半判 DOM 归属与手风琴隔离。
func TestTsMenuSplitHasABrowserTooth(t *testing.T) {
	p, err := filepath.Abs("../../../e2e/verify_workflow.js")
	if err != nil {
		t.Fatalf("定位 e2e 失败：%v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读不到 %s（这份围栏钉它同批在界）：%v", p, err)
	}
	js := lf(string(b))
	for _, needle := range []string{
		"服务与自动化分成两枚独立父类",
		"menuSplit.siblings",
		"展开「自动化」时「服务」那组收起",
		"#tsMenuGroupAutomation > .ctx-parent-row",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("e2e 里少了 %q：菜单分组在真浏览器那一半没牙了", needle)
		}
	}
	if strings.Contains(js, "#tsMenuGroupService > .ctx-parent-row") {
		t.Error("工作流套件还在点旧的「服务」父类展开工作流：拆分后那一组里已经没有工作流了")
	}
}
