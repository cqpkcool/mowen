//go:build cgo

package onnx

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
	"time"

	"github.com/mowen/mowen-go/src/internal/engine"
)

// 本文件是 OCR **管线**（不是模型）的实测尺子：夹具由真浏览器渲染出 1920x1080 的桌面截图，
// 逐行真值（文本 + 字形盒）住在 testdata/desktop_1080.json，由 gen_fixture.js 现量产出。
//
// 为什么要一本「量管线」而不是「量模型」的账：换 v5/v6 的收益是模型给的，但本包在模型前后各有一道
// 自己写的闸（检测最长边、识别宽度上限）与一段自己写的后处理（连通域轴对齐外接框）。
// 那三处不改，模型涨的点会被吃掉 —— 这不是猜测，下面的判据把它量成数字。

// ocrMinGuaranteedFontPx 是这条判据的承诺下限：屏幕上这么大的一行字必须被检出且自成一行。
// 12px 是 Windows 桌面应用正文/说明文字的常见最小尺寸，再小就不在这条承诺的范围里。
const ocrMinGuaranteedFontPx = 12

// TestOcrRecognizeEndToEndUsesShippedSizes 钉产品那一条入口（Recognize）真的按 consts.go 的出厂档走。
//
// 为什么单独一条：上面两本扫描都是**直接**调 p.detect(rgb, ms) / p.recognize(crop, mw) 扫档位的，
// 于是「Recognize 里那一行把常量换回字面量 960/320」这种改法一条判据都不会红 —— 面板上看得见的小字
// 从此检不出、长行认不全，而三本扫描照旧全绿。这一条是那条唯一的出口。
//
// 两条读数都相对**同一次运行里按真值裁的基线**算，不钉绝对数：绝对数会随模型与字体漂。
func TestOcrRecognizeEndToEndUsesShippedSizes(t *testing.T) {
	rgb, lines := loadOcrFixture(t)
	p, err := NewPaddleOcrOnnx()
	if err != nil {
		t.Skipf("本机没有可用的本地 OCR 模型（%v）—— 无引擎可量，本条不适用", err)
	}
	blocks, err := p.Recognize(rgb)
	if err != nil {
		t.Fatalf("Recognize 失败：%v", err)
	}
	boxes := make([]box, 0, len(blocks))
	var totalErr, totalLen float64
	for _, b := range blocks {
		boxes = append(boxes, box{b.X, b.Y, b.X + b.W, b.Y + b.H})
	}
	// 读数一：>=12px 的每行在**产品输出**里都要有专属块，且这一行的文字要能从块里拼回来。
	//
	// 拼回来而不是逐块比：连通域给出的是一截一截（本机实测一行常切成 2~3 段），拿半行去跟整行算
	// 编辑距离会掉到 0.26 —— 那是判据口径错，不是产品错。按 x 拼回一行再比，量的才是
	// 「丢字/错字」这件真有后果的事（search 那一路就是拿整行文本去匹配的）。
	var want, matched int
	for _, l := range lines {
		if l.Size < ocrMinGuaranteedFontPx {
			continue
		}
		want++
		tb := l.boxOf()
		joined, dedicated := joinLineText(blocks, boxes, l, tb)
		if !dedicated {
			t.Errorf("Recognize 出来的 %d 个块里没有 %dpx 那行「%.12s…」的专属块 —— 出厂档没生效",
				len(blocks), l.Size, l.Text)
			continue
		}
		matched++
		n := []rune(l.Text)
		totalErr += float64(levenshteinRune([]rune(joined), n))
		totalLen += math.Max(float64(len(n)), 1)
		if joined != l.Text {
			t.Logf("%dpx 拼回「%s」真值「%s」", l.Size, joined, l.Text)
		}
	}
	if want == 0 {
		t.Fatalf("夹具里没有 >=%dpx 的行 —— 这条端到端判据成了空转，先修夹具", ocrMinGuaranteedFontPx)
	}
	if matched == 0 {
		t.Fatalf("一行都没对上 —— 产品入口与扫描用的那两条不是同一条路")
	}
	endToEnd := 1 - totalErr/totalLen
	baseline := recAccuracyAt(p, rgb, lines, recImgW)
	t.Logf("端到端字准 %.3f（对上的行 %d/%d），按真值裁的同档基线 %.3f，引擎=%s",
		endToEnd, matched, want, baseline, p.Name())
	if endToEnd < baseline*e2eAccuracyTolerance {
		t.Errorf("端到端字准 %.3f 低于同档真值裁基线 %.3f 的 %d%% —— 检测给出的框（并框或过紧的裁）"+
			"在吃掉识别质量；若 Recognize 没按出厂档铺张量，这里也会掉",
			endToEnd, baseline, int(e2eAccuracyTolerance*100))
	}
	// 反向：Recognize 用的档必须与 consts.go 同源，所以它的检出框数不该比直接调那一档少。
	direct, err := p.detect(rgb, detMaxSide)
	if err != nil {
		t.Fatalf("直接按出厂档检测失败：%v", err)
	}
	if len(blocks) > len(direct) {
		t.Errorf("Recognize 给出 %d 块，而同一档直接检测只给 %d 框 —— 中间多出来的一步没被任何判据看着",
			len(blocks), len(direct))
	}
}

// e2eAccuracyTolerance 允许的相对落差：端到端字准必须不低于同档真值裁基线的八成。
// 留这一成是因为产品那一路的裁来自连通域外接盒，一行被切成几段后拼接处必然少一个空格。
const e2eAccuracyTolerance = 0.8

// joinLineText 把落在这一行内的块按 x 拼成一行文本，并回报是否存在专属块
// （IoU>=0.25 且块中心落在行内 —— 与 detLineStats 用的同一条尺）。
func joinLineText(blocks []engine.TextBlock, boxes []box, l gtLine, tb box) (string, bool) {
	type piece struct {
		x    int
		text string
	}
	var pieces []piece
	dedicated := false
	for i, b := range blocks {
		bb := boxes[i]
		if l.centerIn(bb) && iouOf(tb, bb) > 0 {
			pieces = append(pieces, piece{bb.x1, b.Text})
		}
		if iouOf(tb, bb) >= 0.25 && l.centerIn(bb) {
			dedicated = true
		}
	}
	sort.SliceStable(pieces, func(i, j int) bool { return pieces[i].x < pieces[j].x })
	var sb strings.Builder
	for _, pc := range pieces {
		sb.WriteString(pc.text)
	}
	return sb.String(), dedicated
}

// gtLine 是一行真值：文本与字形盒（页面里 span 的 getBoundingClientRect，四舍五入到整像素）。
type gtLine struct {
	Text string `json:"text"`
	Size int    `json:"size"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

// gtDoc 是真值 JSON 的顶层：图尺寸 + 逐行矩形。尺寸那两枚用来证「图和真值是同一次生成的」。
type gtDoc struct {
	Width  int      `json:"width"`
	Height int      `json:"height"`
	Lines  []gtLine `json:"lines"`
}

// loadOcrFixture 读回夹具图与真值。
func loadOcrFixture(t *testing.T) (*image.RGBA, []gtLine) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "desktop_1080.png"))
	if err != nil {
		t.Fatalf("夹具图缺失（跑 node src/internal/engine/onnx/testdata/gen_fixture.js 生成）：%v", err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("解不开夹具图：%v", err)
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "desktop_1080.json"))
	if err != nil {
		t.Fatalf("真值 JSON 缺失：%v", err)
	}
	var d gtDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("解不开真值 JSON：%v", err)
	}
	if len(d.Lines) == 0 {
		t.Fatal("真值 JSON 里一行都没有 —— 夹具与真值不是同一次生成的")
	}
	rgb := toRGBA(img)
	if rgb.Bounds().Dx() != d.Width || rgb.Bounds().Dy() != d.Height {
		t.Fatalf("夹具图 %dx%d 与真值声明的 %dx%d 不符 —— 两份资产不同源",
			rgb.Bounds().Dx(), rgb.Bounds().Dy(), d.Width, d.Height)
	}
	return rgb, d.Lines
}

// boxOf 把真值矩形转成本包的 box，好与检测结果用同一套几何。
func (l gtLine) boxOf() box { return box{l.X, l.Y, l.X + l.W, l.Y + l.H} }

// centerIn 判「真值行的中心点落在这枚框里」—— 行合并那一格靠它，不看 IoU。
func (l gtLine) centerIn(b box) bool {
	cx, cy := l.X+l.W/2, l.Y+l.H/2
	return cx >= b.x1 && cx < b.x2 && cy >= b.y1 && cy < b.y2
}

// iouOf 是两个矩形的交并比；不相交或面积为 0 时给 0（除零防线）。
func iouOf(a, b box) float64 {
	ix1, iy1 := max(a.x1, b.x1), max(a.y1, b.y1)
	ix2, iy2 := min(a.x2, b.x2), min(a.y2, b.y2)
	if ix2 <= ix1 || iy2 <= iy1 {
		return 0
	}
	inter := float64((ix2 - ix1) * (iy2 - iy1))
	union := float64((a.x2-a.x1)*(a.y2-a.y1)) + float64((b.x2-b.x1)*(b.y2-b.y1)) - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}

// hasDedicatedBox 判这行是否有「属于自己的」那枚框：IoU 够高、且框中心也落在该行内。
// 两半都要：只看 IoU 会让一枚粘住相邻两行的框给其中一行记上命中。
func hasDedicatedBox(boxes []box, l gtLine) bool {
	tb := l.boxOf()
	for _, b := range boxes {
		if iouOf(tb, b) >= 0.25 && l.centerIn(b) {
			return true
		}
	}
	return false
}

// detLineStats 汇总两个读数：拿到专属框的行数、吃掉两行以上的框数。
func detLineStats(boxes []box, lines []gtLine) (hit, merged int) {
	for _, l := range lines {
		if hasDedicatedBox(boxes, l) {
			hit++
		}
	}
	for _, b := range boxes {
		n := 0
		for _, l := range lines {
			if l.centerIn(b) {
				n++
			}
		}
		if n >= 2 {
			merged++
		}
	}
	return hit, merged
}

// TestOcrDetResolutionSweep 在真模型上量「检测最长边上限」每一档的专属命中与并框，逐档打表。
//
// 为什么不钉「档越大命中越多」这种单调律：面积闸（area>=100）量在缩放后的坐标系上、阈值 0.3 量在
// 概率图上，两者都随档变；旧口径（只看 IoU）实测 1280→1536 的命中数会掉（11→10）。把一次运气钉成
// 定律，换个夹具就红而产品没坏。所以这里只打表 + 钉出厂那一档的两条绝对要求。
func TestOcrDetResolutionSweep(t *testing.T) {
	rgb, lines := loadOcrFixture(t)
	p, err := NewPaddleOcrOnnx()
	if err != nil {
		t.Skipf("本机没有可用的本地 OCR 模型（%v）—— 无引擎可量，本条不适用", err)
	}
	t.Logf("引擎=%s 夹具=%dx%d 真值行数=%d", p.Name(), rgb.Bounds().Dx(), rgb.Bounds().Dy(), len(lines))
	t.Logf("%-8s %-8s %-8s %-8s %-8s", "maxSide", "检出框", "专属命中", "并框", "检测ms")
	for _, ms := range []int{640, 960, 1280, 1536, 1920, 2560} {
		start := time.Now()
		boxes, err := p.detect(rgb, ms)
		if err != nil {
			t.Fatalf("maxSide=%d 检测失败：%v", ms, err)
		}
		elapsed := time.Since(start)
		hit, merged := detLineStats(boxes, lines)
		t.Logf("%-8d %-8d %-8d %-8d %-8.0f", ms, len(boxes), hit, merged, float64(elapsed.Milliseconds()))
	}

	boxes, err := p.detect(rgb, detMaxSide)
	if err != nil {
		t.Fatalf("出厂档 maxSide=%d 检测失败：%v", detMaxSide, err)
	}
	// 绝对要求一：>=12px 的每行都要有专属框。
	var want int
	for _, l := range lines {
		if l.Size < ocrMinGuaranteedFontPx {
			continue
		}
		want++
		if !hasDedicatedBox(boxes, l) {
			t.Errorf("maxSide=%d 时 %dpx 那行「%.12s…」没有专属框（真值盒 %v）—— "+
				"屏幕上的小字对用户可见、对引擎不存在，或者粘进了相邻行",
				detMaxSide, l.Size, l.Text, l.boxOf())
		}
	}
	if want == 0 {
		t.Fatalf("夹具里没有 >=%dpx 的行 —— 上面那条绝对要求成了空转，先修夹具", ocrMinGuaranteedFontPx)
	}
	// 绝对要求二：出厂档不许把两行粘成一枚。并框在识别侧是一枚裁图喂两行字，认出来必是错字。
	if _, merged := detLineStats(boxes, lines); merged > 0 {
		t.Errorf("maxSide=%d 时 %d 枚框吃了两行以上 —— 行间距小于检测分辨率，"+
			"要么提档，要么给连通域加行向间隔判据", detMaxSide, merged)
	}

	// 绝对要求三：框高要**真包住字形**（量成 0.7~1.6 倍真值字高），这一条量的就是 unclip 那一步值多少。
	//
	// 为什么单独立一条而不仅靠端到端字准：字准把三件事混在一起（检测分辨率、外扩、识别宽度），
	// 换一本字典或换个模型它就跟着变；而「概率图上只有字形核心亮着」这件事实是管线自己的形状，
	// 与认得对不对无关。少了这一步（比例改回 0）实测框高/字高只有 0.19~0.39 —— 那条改动
	// 只靠端到端那条红，而端到端一红要查三处。区间上沿 1.6 挡「外扩过头把相邻两行圈进来」。
	t.Logf("出厂档逐行框高/真值字高（ratio=%.1f）", detUnclipRatio)
	for _, l := range lines {
		if l.Size < ocrMinGuaranteedFontPx {
			continue
		}
		b := bestBoxForLine(boxes, l)
		if b == nil {
			continue // 上面「每行有专属框」那条已经报过
		}
		ratio := float64((*b).y2-(*b).y1) / float64(l.H)
		if ratio < detBoxHeightRatioLo || ratio > detBoxHeightRatioHi {
			t.Errorf("%dpx 那行「%.10s…」的框高 %d 是真值字高 %d 的 %.2f 倍（允许 %.1f~%.1f）—— "+
				"框太瘦等于把一行裁成薄片，拉伸后送进识别；框太胖会圈进相邻行",
				l.Size, l.Text, (*b).y2-(*b).y1, l.H, ratio, detBoxHeightRatioLo, detBoxHeightRatioHi)
		}
		t.Logf("  %2dpx 框高 %-4d 字高 %-4d 比值 %.2f", l.Size, (*b).y2-(*b).y1, l.H, ratio)
	}
}

// detBoxHeightRatioLo / Hi 是「框包住字形」的允许区间：下沿挡外扩不足，上沿挡外扩过头。
// 出厂档实测落在 0.88~1.21（见上面那张逐行表），两端各留一倍余量。
const (
	detBoxHeightRatioLo = 0.7
	detBoxHeightRatioHi = 1.6
)

// bestBoxForLine 返回与该行 IoU 最高的那枚框（没有一枚框与它相交时给 nil）。
func bestBoxForLine(boxes []box, l gtLine) *box {
	tb := l.boxOf()
	var best *box
	bestIoU := 0.0
	for i := range boxes {
		v := iouOf(tb, boxes[i])
		if v > bestIoU {
			bestIoU, best = v, &boxes[i]
		}
	}
	return best
}

// TestDbUnclipDistance 直接给外扩那两枚 helper 写用例（真模型上只量得到合成效果，
// 量不到「式子本身对不对」—— 而式子写错时效果可能照样变好，那条 e2e 会放过它）。
func TestDbUnclipDistance(t *testing.T) {
	// 一格：长行（w>>h）时式子必须趋近 ratio*h/2，否则行越长外扩越离谱、必然圈进相邻行。
	line := box{0, 100, 200, 120} // 200x20
	if got := dbUnclipDistance(line, 2.0); math.Abs(got-18.1818) > 0.01 {
		t.Errorf("200x20 的框在 ratio=2 时外扩 %v，期望 18.18（= 面积/周长×2）", got)
	}
	// 二格：长行的外扩有上界。ratio*h/2 是式子在 w→∞ 时的极限（100x8、ratio=2 给 7.4，极限是 8）；
	// 下界 0.9 倍挡「把 w 漏进式子」那一类写错 —— 到不了那一档，长行的外扩会小到包不住字形。
	// 上界那条是承重墙：外扩若随行长无限变大，一行就会把上下相邻的行圈进同一枚框（并框判据会红）。
	for _, c := range []struct{ w, h int }{{100, 8}, {280, 14}, {640, 20}} {
		got := dbUnclipDistance(box{0, 0, c.w, c.h}, 2.0)
		lim := 2.0 * float64(c.h) / 2
		if got > lim*1.001 || got < lim*0.9 {
			t.Errorf("%dx%d 的外扩 %v 不在 [%.2f, %.2f]（上界是 ratio×行高/2 的极限）—— "+
				"超出上限=长行会无限变胖并圈进相邻行，低于下限=式子里少了那一项",
				c.w, c.h, got, lim*0.9, lim)
		}
	}
	// 三格：退化框给 0。零宽或零高那两枚是「面积=0」算式自然给 0；
	// 四角重合那一枚连周长也是 0，**只有除零防线挡得住**（无防线时给 NaN，
	// 而 int(NaN) 在 amd64 上是一个极大的负数，会把一枚点大的框撑成覆盖整屏的裁图）。
	for _, c := range []box{{5, 5, 5, 90}, {5, 5, 90, 5}, {7, 7, 7, 7}} {
		if got := dbUnclipDistance(c, 2.0); got != 0 {
			t.Errorf("退化框 %v 外扩 %v，期望 0（给非 0 会凭空造出一枚框；给 NaN 会把矩形撑翻）", c, got)
		}
	}
	// 四格：外扩是四边等量、且随 ratio 单调放大。
	got := expandDetBoxes([]box{{10, 100, 210, 120}}, 2.0)
	if len(got) != 1 || got[0] != (box{-8, 82, 228, 138}) {
		t.Errorf("200x20 的框在 ratio=2 下外扩成 %v，期望 {-8 82 228 138}（四边各 18）", got)
	}
	big := expandDetBoxes([]box{{10, 100, 210, 120}}, 4.0)
	if d0 := dbUnclipDistance(box{10, 100, 210, 120}, 4.0); d0 <= dbUnclipDistance(box{10, 100, 210, 120}, 2.0) {
		t.Errorf("ratio 从 2 翻到 4，外扩距离却没变大（%v）—— 式子里 ratio 没进分子", d0)
	}
	if big[0].y2 <= got[0].y2 {
		t.Errorf("ratio=4 的框 %v 不比 ratio=2 的 %v 高 —— 系数失效", big[0], got[0])
	}
	// 四格：空表进空表出（nil 输入不许 panic，也不许造出一枚框）。
	if len(expandDetBoxes(nil, 2.0)) != 0 {
		t.Error("nil 输入被外扩成非空 —— 后面会拿一枚不存在的框去裁图")
	}
}

// TestOcrRecWidthSweepOnTrueCrops 在真模型上量「识别宽度上限」：每行按**真值矩形**裁，
// 绕开检测，只看这一道闸。读数是该档下逐行编辑距离与真值的比值（1 = 全对）。
//
// 为什么按真值裁：混着检测误差就读不出「压扁」这一项单独值多少。模型输入那两维实测是动态的
// （[-1,3,-1,-1]），所以 maxW 是本包自己挑的上限 —— 超过它就整幅横向压扁到 maxW，
// 而中英混排一行的长宽比实测到 21（夹具里 16px 那行 440x21），压到 320 高 48 就是 3 倍形变。
func TestOcrRecWidthSweepOnTrueCrops(t *testing.T) {
	rgb, lines := loadOcrFixture(t)
	p, err := NewPaddleOcrOnnx()
	if err != nil {
		t.Skipf("本机没有可用的本地 OCR 模型（%v）—— 无引擎可量，本条不适用", err)
	}
	t.Logf("%-8s %-12s %-12s %-10s", "maxW", "平均字准", "全对行数", "逐行ms")
	for _, mw := range []int{320, 640, 960, 1280} {
		var totalErr, totalLen, exact float64
		var ms float64
		for _, l := range lines {
			b := l.boxOf()
			crop := cropImage(rgb, b.x1, b.y1, b.x2, b.y2)
			start := time.Now()
			got, _, err := p.recognize(crop, mw)
			ms += float64(time.Since(start).Microseconds()) / 1000
			if err != nil {
				t.Fatalf("maxW=%d 行「%.8s…」识别失败：%v", mw, l.Text, err)
			}
			d := levenshteinRune([]rune(got), []rune(l.Text))
			n := []rune(l.Text)
			totalErr += float64(d)
			totalLen += math.Max(float64(len(n)), 1)
			if d == 0 {
				exact++
			}
			if got != l.Text {
				t.Logf("maxW=%d %dpx 差%d 出「%s」", mw, l.Size, d, got)
			}
		}
		t.Logf("%-8d %-12.3f %-12.0f %-10.1f", mw, 1-totalErr/totalLen, exact, ms/float64(len(lines)))
	}
	// 牙一：出厂档的字准不许明显低于最宽那一档 —— 这条是「别把上限调回 320」的落点。
	// 用比值而不是绝对数：绝对数会随模型与字体变，钉死它等于钉一次运气。
	base := recAccuracyAt(p, rgb, lines, recImgW)
	floor := recAccuracyAt(p, rgb, lines, 1280)
	if base < floor*recAccuracyTolerance {
		t.Errorf("出厂 maxW=%d 的字准 %.3f 低于宽档 maxW=1280 的 %.3f 的 %d%%（形变把字压坏了）",
			recImgW, base, floor, int(recAccuracyTolerance*100))
	}
	// 牙二：空格那一格必须真解得出来（ctcDecode 里 isSpace 那一路 + buildCharList 末位对齐）。
	// 只挑「真值里空格 >=2 且几乎全是 ASCII」的行：中文行不在承诺内 —— 实测模型在 CJK 与拉丁之间
	// 本来就不吐空格（「模型配置 · 推理…」认成「模型配置·推理…」），钉它会红得没有道理。
	var checked int
	for _, l := range lines {
		if !spaceBearingLatinLine(l.Text) {
			continue
		}
		checked++
		b := l.boxOf()
		got, _, err := p.recognize(cropImage(rgb, b.x1, b.y1, b.x2, b.y2), recImgW)
		if err != nil {
			t.Fatalf("出厂档识别「%.12s…」失败：%v", l.Text, err)
		}
		if strings.Count(got, " ") == 0 {
			t.Errorf("带 %d 个空格的拉丁行认出来一个空格都没有（出「%s」）—— 空格那一格没解出来，"+
				"词与词会全黏在一起", strings.Count(l.Text, " "), got)
		}
	}
	if checked == 0 {
		t.Fatalf("夹具里没有「带空格的纯拉丁行」—— 牙二成了空转，先修夹具")
	}
}

// recAccuracyTolerance 允许的相对落差：出厂档的字准必须不低于宽档的九成。
// 留一成是因为贪心 CTC 在长序列上有固有抖动，逐字完全一致不是这条判据要的东西。
const recAccuracyTolerance = 0.9

// spaceBearingLatinLine 判这行是不是「空格判据能管得着」的那一类：>=2 个空格且 ASCII 占比 >=80%。
func spaceBearingLatinLine(s string) bool {
	if strings.Count(s, " ") < 2 {
		return false
	}
	var ascii, total int
	for _, r := range s {
		total++
		if r < 128 {
			ascii++
		}
	}
	return total > 0 && float64(ascii)/float64(total) >= 0.8
}

// recAccuracyAt 返回按真值裁、给定宽度上限时的平均字准（1 - 总编辑距离/总字数）。
func recAccuracyAt(p *PaddleOcrOnnx, rgb *image.RGBA, lines []gtLine, maxW int) float64 {
	var totalErr, totalLen float64
	for _, l := range lines {
		b := l.boxOf()
		got, _, err := p.recognize(cropImage(rgb, b.x1, b.y1, b.x2, b.y2), maxW)
		if err != nil {
			panic(err)
		}
		n := []rune(l.Text)
		totalErr += float64(levenshteinRune([]rune(got), n))
		totalLen += math.Max(float64(len(n)), 1)
	}
	return 1 - totalErr/totalLen
}

// levenshteinRune 是按 rune 的编辑距离（判「认错了几个字」用，两行都空给 0）。
func levenshteinRune(a, b []rune) int {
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

// min3 是三值最小（Go 的内置 min 只吃两枚，编辑距离那一格要三项比）。
func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// TestBoxesFromBitmapAreaGate 直接给连通域那一步写用例：面积闸 100 的两个方向都要钉住。
//
// 为什么不能只靠真模型那本扫描：夹具里最小的那行也有几百个前景像素，把闸从 100 提到 400
// 在 1920 宽的桌面上**逐档读数都不变**（该变异体实测存活）。而这道闸的真实后果是
// 「屏幕上很小、很短的一块文字（一枚 2 字标签、一行 10px 说明）还算不算被检出」——
// 那是产品承诺的一部分，必须有一格能算得出数的判据看着它，否则改它没人会知道。
func TestBoxesFromBitmapAreaGate(t *testing.T) {
	// 一格：12x12 实心块（144 个前景像素 > 100）必须成框，且矩形就是前景的四至。
	got := boxesFromBitmap(solidBitmap(200, 40, 20, 10, 12), 200, 40, 1)
	if len(got) != 1 {
		t.Fatalf("144 像素的实心块给出 %d 枚框，期望 1 —— 面积闸把小字号的一行当噪声丢了：%v", len(got), got)
	}
	if want := (box{20, 10, 31, 21}); got[0] != want {
		t.Errorf("框是 %v，期望 %v（外接矩形要正好包住前景像素）", got[0], want)
	}
	// 二格：9x9 实心块（81 像素 < 100）必须丢掉 —— 反向那一半。少了这格，把闸改成 0 也活得下来，
	// 而闸一为 0，压缩噪声、图标边角、单像素抖动都会变成「文本框」喂给识别。
	if g := boxesFromBitmap(solidBitmap(200, 40, 20, 10, 9), 200, 40, 1); len(g) != 0 {
		t.Errorf("81 像素的块给出 %d 枚框，期望 0 —— 面积闸失效，噪声也会被判成文字：%v", len(g), g)
	}
	// 三格：概率图坐标要按缩放比还原回原图坐标（scale=0.5 时四至翻倍）。
	// 除错缩放比的症状是「框在图上、但坐标与鼠标点击对不上」，局部识别与局部点击会各说各话。
	if g := boxesFromBitmap(solidBitmap(200, 40, 20, 10, 12), 200, 40, 0.5); len(g) != 1 || g[0] != (box{40, 20, 62, 42}) {
		t.Errorf("scale=0.5 时给出 %v，期望 [{40 20 62 42}] —— 缩放比还原错了，检出位置与真实像素对不上", g)
	}
	// 四格：两块分开的实心块给两枚框（连通域本身不许并，也不许漏掉第二块）。
	if g := boxesFromBitmap(twoBlockBitmap(200, 40), 200, 40, 1); len(g) != 2 {
		t.Errorf("两块分开的 12x12 给出 %d 枚框，期望 2：%v", len(g), g)
	}
}

// solidBitmap 造一张 w×h 的概率位图，在 (x,y) 起点放一枚 size×size 的实心前景块。
// 前景像素数因此是已知的 size*size —— 面积闸判的正是这个数。
func solidBitmap(w, h, x, y, size int) []bool {
	bm := make([]bool, w*h)
	for dy := 0; dy < size; dy++ {
		for dx := 0; dx < size; dx++ {
			bm[(y+dy)*w+x+dx] = true
		}
	}
	return bm
}

// twoBlockBitmap 造两块各 12x12、横向相距 58px 的前景块（间距远大于一枚字，不许并成一块）。
func twoBlockBitmap(w, h int) []bool {
	bm := solidBitmap(w, h, 20, 10, 12)
	for dy := 0; dy < 12; dy++ {
		for dx := 0; dx < 12; dx++ {
			bm[(10+dy)*w+90+dx] = true
		}
	}
	return bm
}
