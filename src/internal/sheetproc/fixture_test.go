package sheetproc

// 夹具与判据用的几条共享工具。
//
// 一律用 excelize 现造 xlsx，与 docproc 那一族同一条理由：包的结构（样式表、共享串表、
// 合并区写法、隐藏标记）由它按真实形状写出，手抄一份 XML 只能测到我抄的那一小截——
// 而这一族测的正是「读进去的样式号与画出来的衣服是不是同一件」。

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func copyFile(dst, src string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

func itoa(n int) string { return strconv.Itoa(n) }

func atoi(s string) (int, error) { return strconv.Atoi(strings.TrimSpace(s)) }

func writeXlsx(t *testing.T, build func(f *excelize.File)) string {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	build(f)
	path := filepath.Join(t.TempDir(), "probe.xlsx")
	if err := f.SaveAs(path); err != nil {
		t.Fatalf("写出夹具失败：%v", err)
	}
	return path
}

// set 写一格，失败直接让测试停下：夹具少写一格，判据就成了一句空话（而且是绿色的空话）。
func set(t *testing.T, f *excelize.File, sheet, ref string, v any) {
	t.Helper()
	if err := f.SetCellValue(sheet, ref, v); err != nil {
		t.Fatalf("写 %s!%s 失败：%v", sheet, ref, err)
	}
}

func styleOf(t *testing.T, f *excelize.File, st *excelize.Style) int {
	t.Helper()
	id, err := f.NewStyle(st)
	if err != nil {
		t.Fatalf("造样式失败：%v", err)
	}
	return id
}

func dress(t *testing.T, f *excelize.File, sheet, from, to string, id int) {
	t.Helper()
	if err := f.SetCellStyle(sheet, from, to, id); err != nil {
		t.Fatalf("给 %s:%s 穿衣服失败：%v", from, to, err)
	}
}

func render(t *testing.T, path string, o Options) *Viewed {
	t.Helper()
	v, err := Render(path, o)
	if err != nil {
		t.Fatalf("渲染失败：%v", err)
	}
	return v
}

// mustContain / mustAbsent 把「页面上有没有这串字节」说成一句带上下文的话：
// 失败时把整段 HTML 打出来，因为这一族的错大多是「位置错了」而不是「少了」。
func mustContain(t *testing.T, html, want string) {
	t.Helper()
	if !strings.Contains(html, want) {
		t.Errorf("产物里缺少 %s\n实际：\n%s", want, html)
	}
}

func mustAbsent(t *testing.T, html, want string) {
	t.Helper()
	if strings.Contains(html, want) {
		t.Errorf("产物里不该有 %s\n实际：\n%s", want, html)
	}
}

func joined(warns []string) string { return strings.Join(warns, "\n") }

// styleAttr 抓出产里每一条 style="…" 的属性值。只用于判「同一条 style 里属性名不重复」，
// 所以不需要完整 HTML 解析器：值里的双引号在写出前已被转成 &quot;，正则不会截错。
var styleAttr = regexp.MustCompile(`style="([^"]*)"`)

// duplicatePropNames 找出「一条 style 里同一个属性名写了两遍」的那些条。
//
// 这一族每格的 style 都由 style 那个构建器攒出来，形状上不该有重复；但 sticky 与溢出两支
// 都要写 position/z-index，历史上就真撞过第二次。重复的后果是静默的：前一条被后一条整条顶掉，
// 页面上看不出痕迹，只有冻结偏移量错的那一类现象。
func duplicatePropNames(t *testing.T, html string) []string {
	t.Helper()
	var bad []string
	for _, m := range styleAttr.FindAllStringSubmatch(html, -1) {
		seen := map[string]bool{}
		for _, decl := range strings.Split(m[1], ";") {
			decl = strings.TrimSpace(decl)
			if decl == "" {
				continue
			}
			i := strings.IndexByte(decl, ':')
			if i <= 0 {
				t.Errorf("style 里有一段不带冒号的声明：%q（整条 %s）", decl, m[1])
				continue
			}
			name := strings.ToLower(strings.TrimSpace(decl[:i]))
			if seen[name] {
				bad = append(bad, fmt.Sprintf("%s ∈ %s", name, m[1]))
			}
			seen[name] = true
		}
	}
	return bad
}

// dropThemePart 把一份已写好的 xlsx 里的主题表摘掉，另存到临时目录，回新路径。
//
// 为什么摘而不是手抄一份「无主题的工作簿」：夹具必须由真实现产出（excelize 写出来的包
// 才是 Excel 会写的那个形状），手抄只会测到我抄的那一小截。这里要造的坏法很具体——
// 第三方导出器与手工造的极简 xlsx 常常不带 xl/theme/*.xml，而 excelize 读色一律要走主题表。
func dropThemePart(t *testing.T, path string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开夹具包失败：%v", err)
	}
	defer zr.Close()
	out := filepath.Join(t.TempDir(), "no-theme.xlsx")
	fw, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer fw.Close()
	zw := zip.NewWriter(fw)
	dropped := 0
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "xl/theme/") {
			dropped++
			continue
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(w, rc); err != nil {
			rc.Close()
			t.Fatal(err)
		}
		rc.Close()
	}
	// 退化守卫：本来就没有主题表的话，这一趟什么也没摘掉，后面那条判据就是一句绿色的空话。
	if dropped == 0 {
		t.Fatal("夹具退化：这份 xlsx 本来就没有主题表，摘不动它")
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

// tdCells 把产出的每一格还原成 坐标 → 文本，供跨包对照用（文本按 HTML 反转义还回原样）。
func tdCells(html string) map[string]string {
	re := regexp.MustCompile(`(?s)<td class="ws-cell" data-ref="([A-Z]+[0-9]+)"[^>]*>(.*?)</td>`)
	out := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(html, -1) {
		txt := m[2]
		txt = strings.ReplaceAll(txt, "&lt;", "<")
		txt = strings.ReplaceAll(txt, "&gt;", ">")
		txt = strings.ReplaceAll(txt, "&quot;", `"`)
		txt = strings.ReplaceAll(txt, "&amp;", "&")
		out[m[1]] = txt
	}
	return out
}
