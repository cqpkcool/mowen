package engine

import "image"

// 本文件是「远程视觉模型自报的 rect → 原图像素」的唯一换算处，ModelOcr 与 ByokVisionOcr
// 在 parseOcrReply 之后各调一次；本地 PP-OCRv4/v6 与系统 OCR 不经过这里（它们天生给像素）。
//
// 为什么需要这一步（2026-10-29 用户截图报「预览里的框与字错位」时实测出来的）：
// 提示词明写 rect 用**图片像素坐标**，但 Qwen-VL 那一族（本机 oMLX 上的 Qwen3.6-35B）并不照办，
// 它回的是**逐轴归一到满量程 1000** 的坐标。三张图实测（同一句提示词、同一只模型）：
//   · 600x400，字画在 (300,200) → 回 (503,510)：300/600*1000、200/400*1000；
//   · 1600x1200，字画在 (800,600) → 回 (500,500)：800/1600*1000、600/1200*1000；
//   · 1175x701 的真机截图 → 最右/最下分别是 964/986，而图高只有 701 —— 坐标根本不在图里。
// 当成像素直接用，框会整体缩到左上方（x 少 1-18%、y 少 30% 以上），且越靠图边错得越多。
//
// 判据（证据优先，宁可不换也不猜）：
//  1. 任一 rect 的右/下沿**超过满量程** ⇒ 只能是像素（归一化不可能超过 1000），原样透出；
//  2. 两个轴的沿**都没顶到满量程**（< 900）⇒ 没有归一化的证据，原样透出；
//  3. 其余（都在 1000 以内、且至少一个轴顶到 900 以上）⇒ 按 0..1000 归一化换算。
// 第 3 条的依据：归一化回复把图的**整幅**映到 1000，所以满幅内容必然贴着这个天花板；
// 像素回复要落在 900..1000 之间，得恰好在 ~1000px 处收尾——两张常见形状（整屏截图 / 单张小图）
// 都不会这样。
//
// 已知盲区（宁可留在这里也不加魔数）：像素回复若恰好全部落在 900..1000 这一带、而原图又远大于
// 1000px（例如 2560 宽的截图里只有左侧一条 950px 的内容），会被误当成归一化放大。这种形状在
// 整屏截图上不会出现（任务栏/侧栏都贴边），所以不加容差、也不做「按模型名判」那种登记表。

// ocrNormGrid 远程视觉模型「逐轴归一化」坐标的满量程。
const ocrNormGrid = 1000

// ocrNormEdge 「这把数顶到了满量程」的下限：满量程的 90%。
//
// 取 90% 而不是 99%：模型对框边不肯贴死（实测 1175x701 那张的最下沿是 986 而不是 1000），
// 而像素回复在 900..1000 之间收尾本来就是上面那条盲区。
const ocrNormEdge = ocrNormGrid / 10 * 9

// pixelRects 把一次远程回复里的 rect 换成**原图像素**，返回新切片（不改入参）。
//
// 契约：img 为 nil / 空结果 / 图尺寸不可读时原样返回；判据见文件头那三条。
func pixelRects(blocks []TextBlock, img image.Image) []TextBlock {
	if len(blocks) == 0 || img == nil {
		return blocks
	}
	bounds := img.Bounds()
	spanX, spanY := bounds.Dx(), bounds.Dy()
	if spanX <= 0 || spanY <= 0 {
		return blocks
	}
	maxX, maxY := 0, 0
	for _, k := range blocks {
		if v := k.X + k.W; v > maxX {
			maxX = v
		}
		if v := k.Y + k.H; v > maxY {
			maxY = v
		}
	}
	if maxX > ocrNormGrid || maxY > ocrNormGrid {
		return blocks
	}
	if maxX < ocrNormEdge && maxY < ocrNormEdge {
		return blocks
	}
	out := make([]TextBlock, len(blocks))
	for i, k := range blocks {
		out[i] = k
		out[i].X = normAxisToPixel(k.X, spanX)
		out[i].Y = normAxisToPixel(k.Y, spanY)
		out[i].W = normAxisToPixel(k.W, spanX)
		out[i].H = normAxisToPixel(k.H, spanY)
	}
	return out
}

// normAxisToPixel 一根轴上的归一值 → 像素值，四舍五入（截断会让 3px 的细条变成 0）。
func normAxisToPixel(v, span int) int {
	return (v*span + ocrNormGrid/2) / ocrNormGrid
}
