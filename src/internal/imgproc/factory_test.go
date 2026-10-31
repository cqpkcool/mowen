// 工厂的判据：出厂那张表必须「实现自报什么就挂什么」，一格不多、一格不少。
//
// 为什么单独立一本而不是靠 NewDefault 跑起来就完事：装配是遍历笛卡尔积 + 实现自报，
// 两处任一改动（新增格式没进 AllFormats、某实现改了 Supports 而工厂清单没跟上、
// 顺序被「整理」成字母序）都不会让任何一档格式的专用例变红——
// 它只会在面板上表现成「这一格看着有实现，取出来是 ErrUnsupportedCap」。
package imgproc

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

func TestEnginesLeadWithPSDAndHaveUniqueNames(t *testing.T) {
	list := Engines()
	if len(list) == 0 {
		t.Fatal("工厂一台实现都不挂：面板与所有转换都会报「没有可用实现」")
	}
	if list[0].Name() != "psd-native" {
		t.Errorf("PSD 必须排第一格（面板展示顺序的承诺）：首位得 %q", list[0].Name())
	}
	seen := map[string]bool{}
	for _, c := range list {
		if seen[c.Name()] {
			t.Errorf("实现名重复：%q——注册表按名字去重，第二台会被静默丢掉", c.Name())
		}
		seen[c.Name()] = true
		if !c.Available() {
			t.Errorf("%s 在本机不可用：纯 Go 实现没有外部前置条件，恒可用是出厂前提", c.Name())
		}
		if len(c.Formats()) == 0 {
			t.Errorf("%s 自报负责的格式是空的：它挂不上任何一格", c.Name())
		}
	}
}

// TestShippedCellsAreExactlyWhatEnginesSelfReport 逐格比对「挂上的清单」与「自报的清单」。
//
// 双向都量：少挂（工厂漏了格式）与多挂（装配处硬塞了一格）都会让调用方拿到
// 一个和错误文案不一样的行为——前者报 ErrUnsupportedCap，后者取出来才报。
func TestShippedCellsAreExactlyWhatEnginesSelfReport(t *testing.T) {
	r := NewDefault()
	engines := Engines()
	cells := 0
	for _, format := range spi.AllFormats {
		for _, cap := range factoryCaps {
			var want []string
			for _, c := range engines {
				if c.Supports(cap, format) && c.Available() {
					want = append(want, c.Name())
				}
			}
			cands, err := r.Pick(cap, format)
			got := names(cands)
			if len(want) == 0 {
				if err == nil {
					t.Errorf("%s/%s 没人自报，却被挂上了：%v", cap, format, got)
				}
				continue
			}
			cells++
			if err != nil {
				t.Errorf("%s/%s 本该由 %v 接住，Pick 却报：%v", cap, format, want, err)
				continue
			}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s/%s 挂的是 %v，实现自报的是 %v", cap, format, got, want)
			}
		}
	}
	if cells < len(spi.AllFormats) {
		t.Errorf("出厂只挂出 %d 个有实现的格子，格式有 %d 档：多半是 AllFormats 与实现清单脱钩了",
			cells, len(spi.AllFormats))
	}
}

// TestEveryReadFormatIsActuallyReadable 每档格式都得能在本机被解出像素并看到结构：
// 只挂编码不挂解码的格式，InspectFile 会报「这格式不支持」。
func TestEveryReadFormatIsActuallyReadable(t *testing.T) {
	r := NewDefault()
	for _, format := range spi.AllFormats {
		for _, cap := range []spi.Capability{spi.CapDecode, spi.CapInspect} {
			if _, err := r.Pick(cap, format); err != nil {
				t.Errorf("%s 的 %s 格取不出实现：%v", format, cap, err)
			}
		}
	}
}

// TestEncodeCellsMatchWhatThisMachineCanWrite 写得出的格式清单是明写的事实，
// 尤其 WebP（x/image 只有解码器）与 PSD（回写要保住整棵图层树，本模块刻意不做）：
// 这两档出现在编码格里，面板就会给出一个点了必失败的选项。
func TestEncodeCellsMatchWhatThisMachineCanWrite(t *testing.T) {
	writable := map[spi.Format]bool{
		spi.FormatPNG:  true,
		spi.FormatJPEG: true,
		spi.FormatGIF:  true,
		spi.FormatBMP:  true,
		spi.FormatTIFF: true,
	}
	r := NewDefault()
	for _, format := range spi.AllFormats {
		_, err := r.Pick(spi.CapEncode, format)
		want := writable[format]
		if want && err != nil {
			t.Errorf("%s 该写得出来却取不到编码器：%v", format, err)
		}
		if !want && err == nil {
			t.Errorf("%s 不该有编码格（本机的编码器压根没有，或格式压根不回写）", format)
		}
	}
}

func TestDefaultRegistryIsMountedOnceAndShared(t *testing.T) {
	first, second := Default(), Default()
	if first != second {
		t.Fatal("Default() 每次新装一台：一次装配要建八张能力表，热路径上会把延迟摊进用户第一次转换")
	}
	if first == NewDefault() {
		t.Fatal("NewDefault 返回了同一个指针：调用方往共享表里注册会污染整个进程")
	}
	// 共享那台必须和现装的一模一样：Once 里漏挂某台实现的话，只有第一格会看出来。
	if got, want := len(first.Matrix()), len(NewDefault().Matrix()); got != want {
		t.Errorf("Default() 的矩阵有 %d 格，NewDefault() 有 %d 格：惰性装配少挂了实现", got, want)
	}
}

// TestMatrixReportsEveryNonEmptyCell Matrix 必须与 Pick 逐格一致：
// 面板是从这里读「现在点哪格会成」的，少一格就是明明写得出来却给用户一个空白选项。
func TestMatrixReportsEveryNonEmptyCell(t *testing.T) {
	r := NewDefault()
	inMatrix := map[string]bool{}
	for _, c := range r.Matrix() {
		inMatrix[string(c.Cap)+"/"+string(c.Format)] = true
	}
	want := 0
	for _, format := range spi.AllFormats {
		for _, cap := range factoryCaps {
			_, err := r.Pick(cap, format)
			cell := string(cap) + "/" + string(format)
			if err == nil {
				want++
				if !inMatrix[cell] {
					t.Errorf("%s 这格 Pick 给得出实现，Matrix 却不列：面板少一个选项", cell)
				}
				continue
			}
			if inMatrix[cell] {
				t.Errorf("%s 这格选不出实现，Matrix 却列了：面板会给出点了没反应的选项", cell)
			}
		}
	}
	if got := len(r.Matrix()); got != want {
		t.Errorf("Matrix %d 格，非空格 %d 个：两处的格子数各说一套", got, want)
	}
}

func TestMatrixCoversEveryShippedCell(t *testing.T) {
	r := NewDefault()
	cells := r.Matrix()
	if len(cells) == 0 {
		t.Fatal("Matrix 是空的：面板一片白")
	}
	// Matrix 报的是「现在点了会成」的那几枚：每格至少一枚引擎。
	for _, c := range cells {
		if len(c.Engines) == 0 {
			t.Errorf("%s/%s 这格没报出任何引擎：%+v", c.Format, c.Cap, c)
		}
	}
	// 出厂矩阵里出现的格式必须都在 AllFormats 里，否则面板会列出一档错误文案认不出的格式。
	for _, c := range cells {
		found := false
		for _, f := range spi.AllFormats {
			if f == c.Format {
				found = true
			}
		}
		if !found {
			t.Errorf("%s 不在 AllFormats 里却进了面板", c.Format)
		}
	}
}
