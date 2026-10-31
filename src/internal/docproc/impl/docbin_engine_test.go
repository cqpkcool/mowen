package impl

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/docbin"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// TestDocEngineCapabilityCell .doc 那一格的能力形状：只有读。
//
// 两档被明确排除的操作必须钉住：给 .doc 挂上 Write 或 Patch 的代价不是「改得不好」，
// 而是一份 Word 打不开的文件，而它看起来完全正常。
func TestDocEngineCapabilityCell(t *testing.T) {
	e := NewDocEngine()
	for _, c := range []spi.Capability{spi.CapRead, spi.CapWrite, spi.CapPatch} {
		for _, x := range []spi.Ext{spi.ExtDoc, spi.ExtDocx, spi.ExtPptx, spi.ExtXlsx, spi.ExtPdf} {
			want := c == spi.CapRead && x == spi.ExtDoc
			if got := e.Supports(c, x); got != want {
				t.Errorf("Supports(%s, .%s)=%v，应为 %v（这台引擎只该占 read/.doc 那一格）", c, x, got, want)
			}
		}
	}
	if err := e.Write("x", "a.doc", spi.WriteOptions{}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("Write .doc 应报 ErrUnsupportedCap，实得 %v", err)
	}
	if _, err := e.Patch("a.doc", []spi.Edit{{Anchor: "p:0", NewText: "x"}}); !errors.Is(err, spi.ErrUnsupportedCap) {
		t.Errorf("Patch .doc 应报 ErrUnsupportedCap，实得 %v", err)
	}
	if !e.Available() {
		t.Error("纯 Go 读侧没有外部前置条件，Available 应恒真")
	}
}

// TestDocEngineReadsNonDocAsError 顶着 .doc 的文件名、内容却不是复合文件：
// 要给一句能看懂的话，不能静默产出空 Markdown（空串会让模型以为这份文档本来就没字），
// 也不能说成「不支持」（那条的解法是换格式，而这里的解法是换文件）。
func TestDocEngineReadsNonDocAsError(t *testing.T) {
	path := writeTempDoc(t, "not-a-doc.doc", []byte("这只是一段文字，不是 OLE2 复合文件"))
	res, err := NewDocEngine().Read(path, spi.ReadOptions{})
	if err == nil {
		t.Fatalf("假冒的 .doc 不该读成功，实得 %q", res.Markdown)
	}
	if strings.Contains(err.Error(), "不支持") {
		t.Errorf("错误里不该出现「不支持」：%v", err)
	}
}

// writeTempDoc 在测试临时目录里落一枚文件，回绝对路径。
func writeTempDoc(t *testing.T, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestDocEngineOnARealDoc 真机 .doc 走完整条链：docbin → docRenderer → Markdown。
// 锚点那把尺子复用包里的 anchorRe（docx_test.go 声明，两条链认的是同一个形状）。
//
// 需要一份真文件，路径由环境变量给，缺省跳过。为什么必须有这一条：合成夹具只能钉住单条
// 规则，钉不住「这些规则凑在一起能不能把 Word 2013 真写出来的文件摊成一份形状对的
// Markdown」——piece 表与两张 FKP 的偏移错一位，夹具照样全绿。
//
// 断言一律是**结构不变量**而不是数出来的条数：那份文件不在仓库里，
// 任何具体数字都会在换一份样本时变成假红。
func TestDocEngineOnARealDoc(t *testing.T) {
	src := os.Getenv("MOWEN_REAL_DOC")
	if src == "" {
		t.Skip("MOWEN_REAL_DOC 未设置：这一条需要一份真机 .doc")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("读不到 %s：%v", src, err)
	}
	raw, err := docbin.Parse(data)
	if err != nil {
		t.Fatalf("docbin 直接解析失败：%v", err)
	}
	e := NewDocEngine()
	full, err := e.Read(src, spi.ReadOptions{Anchors: true})
	if err != nil {
		t.Fatalf("读真机 .doc 失败：%v", err)
	}
	plain, err := e.Read(src, spi.ReadOptions{})
	if err != nil {
		t.Fatalf("不带锚点再读一次失败：%v", err)
	}

	if full.Engine != "native-docbin" || full.Meta.Format != "doc" {
		t.Errorf("记账错了：engine=%s format=%s（回退链与前端芯片都读这两个字段）", full.Engine, full.Meta.Format)
	}

	// ① 锚点不重不漏：段落序列里每一段恰好一枚，号是 0..n-1 的一个排列。
	//    漏一段（表格单元格是最高发的地方）后面每一个 p:N 都错位一格，
	//    而错位后的锚点看着完全正常——只是指向别的段落。
	hits := anchorRe.FindAllStringSubmatch(full.Markdown, -1)
	if len(hits) != len(raw.Paras) {
		t.Errorf("锚点 %d 枚，段落 %d 段：两者必须逐一对上", len(hits), len(raw.Paras))
	}
	nums := make([]int, 0, len(hits))
	for _, h := range hits {
		n := 0
		for _, d := range h[1] {
			n = n*10 + int(d-'0')
		}
		nums = append(nums, n)
	}
	sort.Ints(nums)
	for i, n := range nums {
		if n != i {
			t.Errorf("锚点号不是 0..%d 的完整序列（第 %d 位是 %d，前 %d 个：%v）",
				len(nums)-1, i, n, len(head(nums)), head(nums))
			break
		}
	}

	// ② 四类形状都真的显形。必须**先去掉锚点**再量：锚点写在块首，
	//    按「行首是不是 #」去数会一条都数不到（本轮真的这样错过一次，统计口径整个是假的）。
	lines := strings.Split(spi.StripAnchors(plain.Markdown), "\n")
	headings, tableRows := 0, 0
	for _, l := range lines {
		if strings.HasPrefix(l, "#") {
			headings++
		}
		if strings.HasPrefix(l, "|") {
			tableRows++
		}
	}
	t.Logf("块=%d 字节=%d 标题=%d 表格行=%d 粗片段=%d 链接=%d warning=%d",
		plain.Meta.Blocks, len(plain.Markdown), headings, tableRows,
		strings.Count(plain.Markdown, "**")/2, strings.Count(plain.Markdown, "]("), len(plain.Meta.Warnings))
	for _, w := range plain.Meta.Warnings {
		t.Logf("  warning: %s", w)
	}
	if headings == 0 {
		t.Error("标题行一条都没有：这份真机文件里确有标题样式段，读丢了就是静默失效")
	}
	if tableRows == 0 {
		t.Error("表格行一条都没有：这份真机文件里确有表格段，单元格那一族没落到 Markdown 上")
	}
	if !strings.Contains(plain.Markdown, "**") {
		t.Error("一处粗体都没有：字符格式那一路（ChpxFkp 与 piece 的 Prm）在 Markdown 里没落点")
	}
	if !strings.Contains(plain.Markdown, "](") {
		t.Error("一处链接都没有：HYPERLINK 域那一路没落点")
	}

	// ③ 上限那把闸对表格那一路也必须生效（预览页靠它挡住千页文档）。
	capped, err := e.Read(src, spi.ReadOptions{MaxBlocks: 20})
	if err != nil {
		t.Fatalf("带上限再读一次失败：%v", err)
	}
	if capped.Meta.Blocks != 20 {
		t.Errorf("max_blocks=20 时块数应为 20，实得 %d（表格那一路绕过了闸）", capped.Meta.Blocks)
	}
	if !strings.Contains(strings.Join(capped.Meta.Warnings, "\n"), "max_blocks=20") {
		t.Errorf("截断必须点名，warnings=%q", capped.Meta.Warnings)
	}
}

// head 取诊断用的前若干个数：整串上百个数字铺在失败消息里没人看。
func head(ns []int) []int {
	if len(ns) > 12 {
		return ns[:12]
	}
	return ns
}
