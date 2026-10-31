package impl

// 段落样式清单（spi.StyleBrief）的契约。
//
// 这一族只有一条理由：预览页那枚「段落样式」下拉要列的是**这份文档自己的**样式，而中文
// 模板里 id 是 a3/1 这种代号、用户在 Word 里看到的名字住在 w:name。清单只能由读数那趟产出
// （样式表已经解过一遍），前端再解一遍 styles.xml 就是第二把尺子。
//
// 夹具复用 docx_style_chain_test.go 的 chainStyles：它故意混着字符样式、同名重复、
// 没有 w:name 的那枚，以及成环/自指——正好是这份清单最容易列错的几种形状。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

func briefIDs(list []spi.StyleBrief) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.ID)
	}
	return out
}

func TestParaStyleBriefIsParagraphOnlyInFileOrder(t *testing.T) {
	lay, err := NewDocxEngine().Measure(docxWith(t, chainBody, chainStyles))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	got := briefIDs(lay.ParaStyles)
	want := []string{"a", "1", "2", "3", "Header", "cyc1", "cyc2", "self"}
	if len(got) != len(want) {
		t.Fatalf("清单应该是 %v，实得 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("次序应该是文件里的出现顺序，第 %d 位 want=%s got=%s（全表 %v）", i, want[i], got[i], got)
		}
	}
	// 字符样式不许进来：它填不进 w:pStyle，列出来就是一枚按下去被后端跳过的假旋钮。
	for _, s := range lay.ParaStyles {
		if s.ID == "Hyperlink" || s.ID == "Emph" {
			t.Errorf("字符样式 %s 进了段落样式清单", s.ID)
		}
	}
}

func TestParaStyleBriefNamesDefaultAndOutline(t *testing.T) {
	lay, err := NewDocxEngine().Measure(docxWith(t, chainBody, chainStyles))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	byID := map[string]spi.StyleBrief{}
	for _, s := range lay.ParaStyles {
		if _, dup := byID[s.ID]; dup {
			t.Fatalf("同名重复的第二条 %s 被列了两遍（装载只认先出现的那条）", s.ID)
		}
		byID[s.ID] = s
	}
	// 名字来自 w:name：用户在 Word 里看到的就是它。
	if byID["1"].Name != "heading 1" {
		t.Errorf(`"1" 的名字应该报 w:name，实得 %q`, byID["1"].Name)
	}
	// 文件没写 w:name 的那枚报空串，由前端退到 id——这里不替它编一个名字。
	if h := byID["Header"]; h.Name != "" {
		t.Errorf(`没写 w:name 的 "Header" 应该报空串，实得 %q`, h.Name)
	}
	// 缺省那一条认的是 w:default="1"，不是字面 id=="Normal"（中文模板的缺省段落样式常叫 "a"）。
	if !byID["a"].Default {
		t.Error(`w:default="1" 的 "a" 没被标成缺省样式`)
	}
	if byID["1"].Default {
		t.Error(`"1" 不该是缺省样式`)
	}
	// 层级只报样式自己写的那一条：3 的 basedOn 是字符样式，段落链不收，所以它没有层级。
	for id, want := range map[string]int{"1": 0, "2": 1, "3": -1, "a": -1} {
		if got := byID[id].Outline; got != want {
			t.Errorf(`"%s" 的层级 want=%d got=%d`, id, want, got)
		}
	}
}

func TestParaStyleBriefReachesRendered(t *testing.T) {
	file := docxWith(t, chainBody, chainStyles)
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	r, err := NewDocxEngine().RenderHTML(file, spi.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	got, want := briefIDs(r.ParaStyles), briefIDs(lay.ParaStyles)
	if len(got) != len(want) {
		t.Fatalf("出口拿到的清单与读数不是同一份：got=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("出口第 %d 位分叉了：%s vs %s", i, got[i], want[i])
		}
	}
}

// 没有样式表的文档：清单为空而不是 nil 崩在前端，也不许凭空造一条「Normal」。
func TestParaStyleBriefWithoutStylesPart(t *testing.T) {
	file := docxWith(t, `<w:p><w:r><w:t>只一段</w:t></w:r></w:p>`, "")
	lay, err := NewDocxEngine().Measure(file)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.ParaStyles) != 0 {
		t.Fatalf("没有 styles.xml 就不该有清单，实得 %v", briefIDs(lay.ParaStyles))
	}
}
