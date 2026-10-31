//go:build windows

package winocr

import (
	"encoding/json"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// 本文件是 winocr 这条链的**实测**尺子：跑真系统 OCR，量真浏览器渲染出来的夹具截图，
// 逐行真值直接复用本地 ONNX 那本账的同一份 testdata（../onnx/testdata/desktop_1080.json），
// 于是「系统 OCR vs 本地 PP-OCRv4」是同一把尺上的两个读数，不是两套口径。
//
// 为什么要真跑：这条链全靠手写 vtable 槽位，任何一枚槽位错位都可能「调用成功、结果全空」，
// 静态判据一条都看不见。只有把真图喂进去、把真字读回来，才量得出它是不是真的在识别。
//
// 门槛：需要一台装有系统 OCR 语言包的 Windows；默认 skip，显式给 MOWEN_WINOCR_E2E_LIVE=1 才跑
// （与 tool/uia 那族 MOWEN_UIA_E2E_LIVE 同形）。跑批时务必带着这个变量，
// 否则 skip 会被当成通过。

// liveFontPx 与本地那本账同一个承诺下限：屏幕上这么大的一行字必须被检出。
const liveFontPx = 12

// gtLine 一行真值：文本 + 由浏览器现量的字形盒。
type gtLine struct {
	Text string  `json:"text"`
	Size float64 `json:"size"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

func (l gtLine) center() (float64, float64) { return l.X + l.W/2, l.Y + l.H/2 }

// TestLiveRecognizesRealScreenshot 把真夹具喂给真系统 OCR，量两条读数：
// 行召回（每一行都要有落在他盒内的块）与字准（按 x 拼回整行后与真值的编辑距离）。
//
// 两条都只设**下限**，不设上限：召回掉说明链或槽位坏了，字准掉说明颜色顺序/坐标货币错了。
// 数值本身不钉死——它随系统语言包与字体变，钉死就把判据变成了墓碑。
func TestLiveRecognizesRealScreenshot(t *testing.T) {
	if os.Getenv("MOWEN_WINOCR_E2E_LIVE") != "1" {
		t.Skip("未显式开 MOWEN_WINOCR_E2E_LIVE=1：本机系统 OCR 不参与本轮判定")
	}
	img, lines := loadLiveFixture(t)
	e, err := New()
	if err != nil {
		t.Fatalf("New 失败：%v", err)
	}
	t.Logf("引擎就绪：语言=%s 单边上限=%d", e.LanguageTag(), e.MaxImageDimension())

	blocks, err := e.Recognize(img)
	if err != nil {
		t.Fatalf("Recognize 失败：%v", err)
	}
	if len(blocks) == 0 {
		t.Fatalf("系统 OCR 一个块都没给 —— 这条链要么没真跑，要么喂进去的像素是空的")
	}
	t.Logf("给出 %d 块，第一块「%.30s」@(%d,%d %dx%d)",
		len(blocks), blocks[0].Text, blocks[0].X, blocks[0].Y, blocks[0].W, blocks[0].H)

	want, hit := 0, 0
	var errSum, lenSum float64
	for _, l := range lines {
		if l.Size < liveFontPx {
			continue
		}
		want++
		var pieces []Block
		cx, cy := l.center()
		for _, b := range blocks {
			if b.W <= 0 || b.H <= 0 {
				continue
			}
			bx, by := float64(b.X)+float64(b.W)/2, float64(b.Y)+float64(b.H)/2
			if math.Abs(bx-cx) <= l.W/2 && math.Abs(by-cy) <= l.H/2 {
				pieces = append(pieces, b)
			}
		}
		if len(pieces) == 0 {
			t.Errorf("%dpx 那行「%.20s」没被检出", int(l.Size), l.Text)
			continue
		}
		hit++
		sort.Slice(pieces, func(i, j int) bool { return pieces[i].X < pieces[j].X })
		var sb strings.Builder
		for _, p := range pieces {
			sb.WriteString(p.Text)
		}
		got := stripSpaces(sb.String())
		wantText := stripSpaces(l.Text)
		errSum += float64(levenshtein([]rune(got), []rune(wantText)))
		lenSum += math.Max(float64(len([]rune(wantText))), 1)
		if got != wantText {
			t.Logf("%dpx 读作「%s」真值「%s」", int(l.Size), got, wantText)
		}
	}
	if want == 0 {
		t.Fatalf("夹具里没有 >=%dpx 的行，判据空转", liveFontPx)
	}
	recall := float64(hit) / float64(want)
	acc := 1 - errSum/lenSum
	t.Logf("行召回 %.2f（%d/%d），字准 %.3f", recall, hit, want, acc)
	if hit == 0 {
		t.Fatalf("一行都没检出 —— 坐标货币或像素顺序错了")
	}
	// 下限取 0.5：系统 OCR 对小字号 UI 文字本来就弱（PowerShell 同图实测 0.721），
	// 这条判据要拦的是「链没接通」那一类，不是「模型不够强」那一类。
	if acc < 0.5 {
		t.Errorf("字准 %.3f 低于 0.5：多半是 BGRA 通道调换没做（颜色一反转，字几乎全丢）", acc)
	}
}

// loadLiveFixture 读那份与本地 ONNX 共用的真值夹具。
func loadLiveFixture(t *testing.T) (image.Image, []gtLine) {
	t.Helper()
	dir := filepath.Join("..", "onnx", "testdata")
	f, err := os.Open(filepath.Join(dir, "desktop_1080.png"))
	if err != nil {
		t.Fatalf("夹具图缺失（%s）：%v", dir, err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("夹具图解码失败：%v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "desktop_1080.json"))
	if err != nil {
		t.Fatalf("真值缺失：%v", err)
	}
	var doc struct {
		Lines []gtLine `json:"lines"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("真值解析失败：%v", err)
	}
	if len(doc.Lines) == 0 {
		t.Fatalf("真值里没有行")
	}
	return img, doc.Lines
}

// stripSpaces 去掉所有空白：中英混排的断词位置随引擎而变，空格不该算错字。
func stripSpaces(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// levenshtein 按 rune 算编辑距离。
func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func min3(a, b, c int) int {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	return m
}
