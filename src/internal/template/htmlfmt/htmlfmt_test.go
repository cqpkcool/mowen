package htmlfmt

import (
	"os"
	"strings"
	"testing"
)

// stripAll 去掉全部空白：用来判「这一趟只动了空白、没动任何一个字符」。
func stripAll(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
	}), "")
}

// TestBlocksGetOwnLinesButInlineRunsStayTogether 是这包存在的全部理由：
// 块级边界换行，一串行内内容不许被拆开（拆了就多出一个渲染出来的空格）。
func TestBlocksGetOwnLinesButInlineRunsStayTogether(t *testing.T) {
	in := `<div class="hd"><h1>张三</h1><p>姓名：<b>张三</b> ｜ 岗位：<b>前端</b></p></div>`
	out := Format(in)
	want := strings.Join([]string{
		`<div class="hd">`,
		`  <h1>张三</h1>`,
		`  <p>姓名：<b>张三</b> ｜ 岗位：<b>前端</b></p>`,
		`</div>`,
	}, "\n")
	if out != want {
		t.Fatalf("排版不符：\n%s\n--- 期望 ---\n%s", out, want)
	}
}

// TestSpaceBetweenInlineSiblingsSurvives 钉口径 1：两枚行内元素之间那个空格是真内容。
// 判据不看「有没有空格」（整行去掉空白再比也一样过），而是量那一行的行内段还在同一行。
func TestSpaceBetweenInlineSiblingsSurvives(t *testing.T) {
	in := `<p><span>a</span> <span>b</span></p>`
	out := Format(in)
	if strings.Count(out, "\n") != 0 {
		t.Fatalf("行内串被折行了（会多出/丢掉渲染出来的空格）：\n%s", out)
	}
	if !strings.Contains(out, "</span> <span>") {
		t.Fatalf("两个 span 之间那个空格没了：\n%s", out)
	}
}

// TestVoidTagsNeverNest 空元素与 XHTML 自闭写法：都不许把后面的内容吸进去。
func TestVoidTagsNeverNest(t *testing.T) {
	out := Format(`<div><br><img src="a.png"><hr/><span>x</span></div>`)
	if !strings.Contains(out, "\n  <br>") || !strings.Contains(out, "<span>x</span>") {
		t.Fatalf("空元素把兄弟吸走了：\n%s", out)
	}
	if stripAll(out) != stripAll(`<div><br><img src="a.png"><hr/><span>x</span></div>`) {
		t.Fatalf("字节变了（只该动空白）：\n%s", out)
	}
}

// TestStyleBlockGetsOneDeclarationPerLine 出厂模板最长的那一行就是内联样式表，
// 不排它等于没排：整段仍然是一坨。
//
// ⚠ 期望里 `color:#222` 冒号后没有空格、块内最后一条声明没有分号——这包**只重排空白**，
// 补一个 ':' 后的空格或补一个 ';' 都是往字节里加字符（判据「去掉全部空白后与输入相同」当场就红）。
func TestStyleBlockGetsOneDeclarationPerLine(t *testing.T) {
	in := `<style>body{color:#222;font-size:13px}@media print{body{margin:0}}</style>`
	out := Format(in)
	want := strings.Join([]string{
		`<style>`,
		`  body {`,
		`    color:#222;`,
		`    font-size:13px`,
		`  }`,
		`  @media print {`,
		`    body {`,
		`      margin:0`,
		`    }`,
		`  }`,
		`</style>`,
	}, "\n")
	if out != want {
		t.Fatalf("样式表排版不符：\n%s\n--- 期望 ---\n%s", out, want)
	}
}

// TestCSSStringsAndURLsAreUntouched 分号与空格在字符串里不是分隔符：动了就是把样式改坏。
func TestCSSStringsAndURLsAreUntouched(t *testing.T) {
	in := `.a{content:"x; y";background:url(b c.png) no-repeat}`
	out := Format(`<style>` + in + `</style>`)
	for _, lit := range []string{`"x; y"`, `url(b c.png)`} {
		if !strings.Contains(out, lit) {
			t.Fatalf("样式里的字面量被动过（%s）：\n%s", lit, out)
		}
	}
	if strings.Contains(out, "content: \"x;\n") {
		t.Fatalf("字符串里的分号被当成声明结束：\n%s", out)
	}
}

// TestPreKeepsItsOwnWhitespace pre 里的换行与缩进是内容，不是可重排的空白。
func TestPreKeepsItsOwnWhitespace(t *testing.T) {
	in := "<div><pre>  a\n  b</pre></div>"
	out := Format(in)
	if !strings.Contains(out, "  a\n  b") {
		t.Fatalf("pre 内容被改了：\n%q", out)
	}
}

// TestCommentAndDeclStayOnTheirOwnLines 注释与 <!doctype> 各占一行，内容照抄。
func TestCommentAndDeclStayOnTheirOwnLines(t *testing.T) {
	out := Format(`<!doctype html><html><head><!-- 只有一行注释 --><title>简历</title></head></html>`)
	if !strings.HasPrefix(out, "<!doctype html>\n<html>") {
		t.Fatalf("声明或根标签形状不对：\n%s", out)
	}
	if !strings.Contains(out, "<!-- 只有一行注释 -->") || !strings.Contains(out, "<title>简历</title>") {
		t.Fatalf("注释/标题被拆坏：\n%s", out)
	}
}

// TestUnclosedTagIsTolerated 源不合法时不许 panic，也不许把后面的内容整段吞掉。
func TestUnclosedTagIsTolerated(t *testing.T) {
	out := Format(`<div><p>a</div>`)
	if !strings.Contains(out, "a") {
		t.Fatalf("内容丢了：\n%s", out)
	}
	if !strings.Contains(out, "</p>") || !strings.Contains(out, "</div>") {
		t.Fatalf("缺的结束标签没补上（输出该是合法文本）：\n%s", out)
	}
}

// TestRealBuiltinTemplates 拿仓库里真那 9 份出厂模板过一遍：三件事都得成立。
// ① 从一行变成几十上百行（这包存在的意义）；② 只动空白；③ 幂等（显示读它、保存也写它）。
func TestRealBuiltinTemplates(t *testing.T) {
	ids := []string{"classic", "creative", "editorial", "elegant", "left-right", "minimalist", "modern", "swiss", "timeline"}
	for _, id := range ids {
		b, err := os.ReadFile("../render/templates/" + id + ".html")
		if err != nil {
			t.Fatalf("读不到出厂模板 %s：%v", id, err)
		}
		src := string(b)
		if strings.Contains(src, "\n") {
			t.Fatalf("夹具假设出厂模板是单行的，%s 已经不是了（这条判据要换形）", id)
		}
		out := Format(src)
		if n := strings.Count(out, "\n"); n < 40 {
			t.Fatalf("%s 排出来只有 %d 行，还是没排开", id, n+1)
		}
		if stripAll(out) != stripAll(src) {
			t.Fatalf("%s 排版改动了非空白的字符", id)
		}
		if again := Format(out); again != out {
			t.Fatalf("%s 不幂等：第二次排出来的与第一次不同\n--- 第一次 ---\n%s\n--- 第二次 ---\n%s", id, out, again)
		}
	}
}
