package engine

import (
	"image"
	"strings"
	"unicode"
)

// 本文件是「两条通道合成一张 UI 视图」的那一层：OCR 只认字、图标检测只认框，
// 两边各自给出的东西在屏幕上却是同一块地方（一个按钮既有框又有「确定」两个字）。
// 不合成，模型就收到两条重影，得自己分辨哪个才是要点的地方 —— 而它分辨不出来：
// 合并后的那一条带着 kind（button/input），没合并的那两条永远不带。
//
// 移植出处是 nuphus-mcp 的 crates/desktop-api/src/vision/perceive.rs。下面两条与参照
// 实现**刻意不同**，各写在各处：
//   - 置信度不做「按文本长度估」：参照那边的 OcrBlock 天生不带置信度，只能估；本仓的
//     OcrEngine 交回的是量出来的值（本地是各时间步最大类概率的均值，BYOK 是模型自报）。
//     拿长度去替换一个实测值等于把信息丢掉，所以这里直接用块自身的置信度。
//   - 没有任何兜底实现顶替图标那一路（见 icon_factory.go 文件头），因此无 cgo 或
//     模型缺席时这一层收到的 icons 为空，合并结果退化成「全是 OCR 的、kind 全是 text」——
//     这正是调用方必须把 icon_available 如实报出去的原因。

// MergeIoUThreshold 是「这两个框说的是同一处」的判决线，取自参照实现
// （perceive.rs:41 的 IOU_MERGE_THRESHOLD）。
//
// 这个数字不能随手调：低于它会把「图标 + 它旁边那行标签」并成一个（点标签点不到按钮），
// 高于它会让同一个按钮出两条重影。0.3 是参照那边在真机截图上量出来的折中。
const MergeIoUThreshold = 0.3

// ElementKind 是合并后那条 UI 元素的**用途**判定（OCR 单独给不出这个：它只知道写着什么）。
type ElementKind string

const (
	KindText   ElementKind = "text"
	KindInput  ElementKind = "input"
	KindButton ElementKind = "button"
	KindIcon   ElementKind = "icon"
)

// ElementSource 记录这条元素出自哪一路，模型据此分辨「有框没字」和「有字没框」。
type ElementSource string

const (
	SourceOcr  ElementSource = "ocr"
	SourceIcon ElementSource = "icon"
	SourceBoth ElementSource = "both"
)

// UIElement 是合并后的一条 UI 元素。
//
// 没有 Text 的可选语义（图标那条是空串）：source 已经足够区分「这条路没给文字」与
// 「文字确实是空的」，再挂一个 HasText 布尔就是第三份要同步的账面。
type UIElement struct {
	ID         int
	Kind       ElementKind
	Text       string
	X, Y, W, H int
	Confidence float32
	Source     ElementSource
}

// CenterX/CenterY 给出可直接点击的中心点（与 IconBox/LocateResult 同一算法）。
func (e UIElement) CenterX() int { return e.X + e.W/2 }
func (e UIElement) CenterY() int { return e.Y + e.H/2 }

// Merge 把 OCR 文本块与图标方框合成一条序列。
//
// 形状照参照实现，三条都要保住：
//  1. 贪心且**先到先得**：按传入的 OCR 顺序，每块去未用过的图标框里挑 IoU 最大的那一个；
//     改成「全局最优配对」需要匈牙利算法，而这里要解决的从来只是重影，不是指派。
//  2. 命中时外接框取**图标那一条**（模型给的框比文字外接框贴近真正的可点区域），
//     kind 由文字 + 那块框的长宽比推断。
//  3. 收尾统一编号：id 是这条输出的**位置**，不是输入里的下标 —— 调用方按 id 回指，
//     两套下标混用会让第二次调用指到第一次的结果上。
func Merge(blocks []TextBlock, icons []IconBox) []UIElement {
	used := make([]bool, len(icons))
	out := make([]UIElement, 0, len(blocks)+len(icons))

	for _, b := range blocks {
		o := rect{x: b.X, y: b.Y, w: clampWH(b.W), h: clampWH(b.H)}
		best, bestIdx := float32(0), -1
		for j, ic := range icons {
			if used[j] {
				continue
			}
			iou := rectIoU(o, ic.rect())
			if iou > MergeIoUThreshold && iou > best {
				best, bestIdx = iou, j
			}
		}
		if bestIdx < 0 {
			out = append(out, UIElement{
				Kind:       KindText,
				Text:       b.Text,
				X:          o.x,
				Y:          o.y,
				W:          o.w,
				H:          o.h,
				Confidence: b.Confidence,
				Source:     SourceOcr,
			})
			continue
		}
		used[bestIdx] = true
		ic := icons[bestIdx]
		out = append(out, UIElement{
			Kind:       inferKind(b.Text, ic.W, ic.H),
			Text:       b.Text,
			X:          ic.X,
			Y:          ic.Y,
			W:          clampWH(ic.W),
			H:          clampWH(ic.H),
			Confidence: (b.Confidence + ic.Confidence) / 2.0,
			Source:     SourceBoth,
		})
	}

	for j, ic := range icons {
		if used[j] {
			continue
		}
		out = append(out, UIElement{
			Kind:       KindIcon,
			X:          ic.X,
			Y:          ic.Y,
			W:          clampWH(ic.W),
			H:          clampWH(ic.H),
			Confidence: ic.Confidence,
			Source:     SourceIcon,
		})
	}

	for i := range out {
		out[i].ID = i
	}
	return out
}

// MergeDetect 跑「OCR + 图标 → 合并」这一整条链，供 desktop_perceive 用。
//
// 为什么把顺序写在这一层而不是工具层：工具的输出形状（元素列表 + 两路各自的读数 +
// 两路的可用性）就是这条链的形状，放工具里会变成「每个调用点各自决定谁先跑」。
//
// 两路各报各的可用性、各退各的：图标那一路不可用**不是**错误（OCR 结果照样有价值），
// 但一定要以 available=false 的形式如实带出去。
func MergeDetect(img image.Image, ocr OcrEngine, icons IconDetector) (merged []UIElement, ocrCount, iconCount int, ocrAvailable, iconAvailable bool, err error) {
	blocks, err := ocr.Recognize(img)
	if err != nil {
		return nil, 0, 0, false, false, err
	}
	ocrAvailable = ocr.Available()
	ocrCount = len(blocks)

	iconAvailable = icons.Available()
	if iconAvailable {
		var boxes []IconBox
		boxes, err = icons.Detect(img)
		if err != nil {
			// 图标那一路失败不能带走 OCR 的结果：调用方拿到的是「文字有、框没有」，
			// 而那正是纯 Go 那份二进制本来的形状。错误单独报出去，不混进 merged。
			return Merge(blocks, nil), ocrCount, 0, ocrAvailable, false, err
		}
		iconCount = len(boxes)
		return Merge(blocks, boxes), ocrCount, iconCount, ocrAvailable, true, nil
	}
	return Merge(blocks, nil), ocrCount, 0, ocrAvailable, false, nil
}

// ───────────────────────── kind 推断 ─────────────────────────

// inputKeywords 是「这块八成是个输入框」的词表（照参照实现那份，一条不多一条不少：
// 多一条就多一类被误判成输入框的正文，少一条就漏掉一类真输入框，两边都没有报错）。
//
// 为什么把「用户名/密码」这类**标签**也算输入框：登录页上图标检测框住的那块就是「用户名」
// 那行占位符所在的框，判成 text 模型就不会往那里打字了。
var inputKeywords = []string{
	"输入",
	"搜索",
	"请输入",
	"password",
	"email",
	"用户名",
	"密码",
}

// inferKind 用文字内容 + 那块框的长宽比判用途。三条规则的**先后**就是判据的一部分：
// 长宽比在前是因为一条又长又窄的「请输入用户名」该判输入框，而不是因为字数少判成按钮。
func inferKind(text string, w, h int) ElementKind {
	trimmed := strings.TrimSpace(text)
	if h > 0 && float32(w)/float32(h) > 3.0 {
		return KindInput
	}
	lower := strings.ToLower(trimmed)
	for _, kw := range inputKeywords {
		if strings.Contains(lower, kw) {
			return KindInput
		}
	}
	if n := len([]rune(trimmed)); n >= 1 && n <= 4 && !containsPunctuation(trimmed) {
		return KindButton
	}
	return KindText
}

// containsPunctuation 判「这段文字里有没有标点」。按钮上的字不带标点，
// 带标点的那一行是正文 —— 所以这一格直接决定「确定」是不是按钮、
// 「确定。」只是一段文字。
//
// 两份表都要显式列出，谁也不能顶替谁：unicode.IsPunct 走的是 Unicode 类别，
// 与参照实现那份 ASCII 标点表**双向**不同集（+ < = > | ~ 是数学符号 Sm、$ 是货币 Sc，
// 前者一个都不收），而两个都盖不住全角那 16 枚。只留 unicode.IsPunct 会把「确定 +」
// 判成按钮，只留 ASCII 会把「确定。」判成按钮。
func containsPunctuation(s string) bool {
	return strings.ContainsFunc(s, func(c rune) bool {
		if c < unicode.MaxASCII {
			return isASCIIPunct(c)
		}
		switch c {
		case '。', '，', '、', '；', '：', '？', '！', '…', '（', '）', '《', '》', '“', '”', '‘', '’':
			return true
		}
		return false
	})
}

// isASCIIPunct 逐字对应参照实现那一段 is_ascii_punctuation 的四段区间
// （Rust 源码里是 matches! 的四个范围；写成函数会让这一格跟着 Unicode 类别表漂移）。
func isASCIIPunct(c rune) bool {
	return (c >= '!' && c <= '/') ||
		(c >= ':' && c <= '@') ||
		(c >= '[' && c <= '`') ||
		(c >= '{' && c <= '~')
}

// ───────────────────────── 几何 ─────────────────────────

// rect 是这一层内部的框（两种输入各有一个自己的类型，但 IoU 只吃这四个数）。
type rect struct{ x, y, w, h int }

func (b IconBox) rect() rect { return rect{x: b.X, y: b.Y, w: clampWH(b.W), h: clampWH(b.H)} }

// clampWH 把负宽高收成 0：面积是 w*h，一条负的宽高会算出负的并集，
// 而那个除法在负数上给出的 IoU 是**正数**（负负得正），会把毫不相干的两个框并成一个。
func clampWH(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// rectIoU 是两个框的交并比。边贴边（交集宽或高为 0）算 0，不算相交。
func rectIoU(a, b rect) float32 {
	ax2, ay2 := a.x+a.w, a.y+a.h
	bx2, by2 := b.x+b.w, b.y+b.h
	ix1, iy1 := max(a.x, b.x), max(a.y, b.y)
	ix2, iy2 := min(ax2, bx2), min(ay2, by2)
	if ix2 <= ix1 || iy2 <= iy1 {
		return 0
	}
	inter := float32(ix2-ix1) * float32(iy2-iy1)
	union := float32(a.w*a.h) + float32(b.w*b.h) - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
