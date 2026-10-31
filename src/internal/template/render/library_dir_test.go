package render

// library_dir_test.go：模板库那一圈的**字面**形状。
//
// 为什么单开这一本：全包十几处判据都是拿 libraryDir(base) 去算期望落点，等于「用被测的那只手
// 算答案」——把 libraryDir 里的 work 那一层删掉，它们会跟着一起挪窝，一条都不会红。
// 而这一层正是 2026-10-27「三棵树并进 work 圈」那次的承重墙：它在包外只有两枚字面读者
// （loop/nodes 与 web/handler 各有一处写死 "work" 的落盘校验），一旦节点那侧被改掉，
// 库的落点就没有任何东西钉住了。这里用字面量重算一遍，与 helper 无关。
//
// 同理，ResumeLibraryBase 的「原样返回数据根」也必须钉：它一旦改成拼 work，
// 库根就变成 <数据根>/work/work/template —— 而包内所有拿 helper 算期望的用例照样全绿。

import (
	"path/filepath"
	"testing"
)

// TestLibraryDirIsWorkTemplateCircle 库根 = <base>/work/template，逐字面拼出来比对。
func TestLibraryDirIsWorkTemplateCircle(t *testing.T) {
	got := libraryDir(`D:\root`)
	want := filepath.Join(`D:\root`, "work", "template")
	if got != want {
		t.Errorf("libraryDir=%q want=%q（work 那一层是沙箱只认一枚前缀的前提，丢了它就退回三处各判一次）", got, want)
	}
}

// TestResumeLibraryBaseIsDataRootVerbatim 基目录就是数据根本身，不多不少一层。
func TestResumeLibraryBaseIsDataRootVerbatim(t *testing.T) {
	if got := ResumeLibraryBase("  D:\\root  "); got != `D:\root` {
		t.Errorf("ResumeLibraryBase=%q，该是去掉首尾空白的数据根：节点/面板/工具三处传的都是数据根，"+
			"这里多拼一层 work 就把库根变成 work/work/template", got)
	}
	if got := ResumeLibraryBase(""); got != "" {
		t.Errorf("没有数据根时必须回空串（让调用方报「缺数据根」），实际 %q", got)
	}
}
