package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/sheetproc"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 这一族判据钉的是 doc_extract_text 的入口闸：它决定「这个文件要不要交给 docproc」，
// 而 docproc 那侧的白名单是另一份。两份清单分叉的症状不是编译错误，是模型对着明明读得动的
// .xlsm 收到一句「不支持的文档格式」，然后以为这格式不支持、换路或放弃。

// TestDocTextGateMatchesExcelFamily Excel 那一族必须整条在闸里，且闸不能比「三形 + 这一族」更宽。
//
// 清单从 sheetproc.Family() 现取，不在测试里重抄一遍——重抄的那份会和两边一起漂。
func TestDocTextGateMatchesExcelFamily(t *testing.T) {
	fam := sheetproc.Family()
	if len(fam) < 5 || !containsStr(fam, "xlsx") {
		t.Fatalf("Excel 家族清单退化（得 %v）：这条判据就没有内容了", fam)
	}
	for _, e := range fam {
		if !containsStr(docTextExts, e) {
			t.Errorf("闸里少了 .%s：sheetproc 认它，doc_extract_text 却先把它挡在门外", e)
		}
	}
	want := map[string]bool{"docx": true, "pptx": true, "doc": true}
	for _, e := range fam {
		want[e] = true
	}
	if len(docTextExts) != len(want) {
		t.Errorf("闸的格数 %d 与「docx/pptx/doc + Excel 家族 %d」不等：%v", len(docTextExts), len(want), docTextExts)
	}
	for _, e := range docTextExts {
		if !want[e] {
			t.Errorf("闸里多出 .%s：docproc 没有它的读者，放行只会把失败推到更深一层", e)
		}
	}
}

// TestDocTextGateKeepsBinaryFormatsOut 旧二进制格式不能进这道闸：这一层还没有 BIFF 读者。
func TestDocTextGateKeepsBinaryFormatsOut(t *testing.T) {
	for _, e := range []string{"xls", "ppt", "pdf", "xlsb"} {
		if containsStr(docTextExts, e) {
			t.Errorf("闸里出现了 .%s，而它要么读不动、要么该走别的工具", e)
		}
	}
}

// TestDocExtractSpecNamesEveryGatedExt 工具描述必须点名闸里每一形。
//
// 描述是模型唯一能看见的能力清单：闸放行而描述没说，等于这条能力对模型不存在。
// 只读 Description()、不读 Spec()——Spec 里还带着参数说明那半句清单，
// 描述漏了名字而参数没漏时，整份 Spec 照样 Contains 得过去（M8e 实测就是这么活的）。
func TestDocExtractSpecNamesEveryGatedExt(t *testing.T) {
	desc := strings.ToLower(NewDocExtractTextTool().Description())
	for _, e := range docTextExts {
		if !strings.Contains(desc, e) {
			t.Errorf("doc_extract_text 的描述没说到 .%s（闸里明明收它）：%s", e, NewDocExtractTextTool().Description())
		}
	}
}

// TestDocExtractRejectionSentenceListsTheGate 被拒时那句「支持 …」的清单必须是闸本身。
//
// 这句话现在由 docTextExts 现拼，判据量的却是拼出来的字符串——闸被切成一小截
// （docTextExts[:1] 那种改法）编译照过、闸照收，模型看到的能力清单却少了好几形。
func TestDocExtractRejectionSentenceListsTheGate(t *testing.T) {
	ctx := services.New(t.TempDir(), "doc-gate", "s1", nil, nil, nil)
	tool := NewDocExtractTextTool()

	out, err := tool.Execute(jsonx.NewObject().Put("path", "note.pdf"), ctx)
	if err != nil {
		t.Fatalf("拒绝该写成一句人话（text, nil），却回了 error：%v", err)
	}
	if strings.Contains(out, "提取文档文本失败") {
		t.Fatalf(".pdf 该被入口闸挡下，却放行了 docproc：%q", out)
	}
	if !strings.Contains(out, "不支持的文档格式：.pdf") {
		t.Fatalf("被拒话术没点名 .pdf：%q", out)
	}
	for _, e := range docTextExts {
		if !strings.Contains(out, e) {
			t.Errorf("拒绝话术没列出 .%s（闸收它，模型就该看得见它）：%q", e, out)
		}
	}

	// 正对照：闸放行的那几形走的是另一条出口，上面那一串 Contains 不是空转出来的。
	passed, err := tool.Execute(jsonx.NewObject().Put("path", "book.xlsm"), ctx)
	if err != nil {
		t.Fatalf("闸放行后由 docproc 报错也该写成一句人话：%v", err)
	}
	if !strings.Contains(passed, "提取文档文本失败") {
		t.Fatalf(".xlsm 没走到 docproc（话术：%q），闸与话术那两条分支就分不出谁在生效", passed)
	}
}
