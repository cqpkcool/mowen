package engine

import (
	"math"
	"sort"
)

// 这一族是 YOLO 图标检测的**后半段**：把模型输出的那张张量翻成屏幕上的方框，再做非极大值抑制。
//
// 为什么放在核心层（不带 //go:build cgo）而不是和推理一起住在 onnx/ 子包：
// 这半段只吃 `[]float32` 和四个数，不碰 ORT、不碰 dll、不碰模型文件，所以它的每一条判据
// 都能在 CGO_ENABLED=0 的那份构建里跑。推理那半段换到另一台机器上可能整个不可用（没有
// C 编译器、包里没有 dll），如果几何也跟着住进 cgo 文件，那这些算术就**再也没有构建能验证它**——
// 而这一族的失效形状恰好是「框偏了几个像素」，只有拿数据喂进去才量得出来。

// YOLO 的检测参数。三个数字都照参照实现逐字搬来
// （nuphus-mcp crates/desktop-api/src/vision/yolo.rs:14-16），各自钉着一个具体后果：
//   - InputSize 改了必须与模型导出时的尺寸一致（本仓那枚 icon_detect.onnx 的输入实测是
//     [1,3,640,640]，见 onnx 包里那条按模型实测的判据）；
//   - ConfThreshold 是「报不报这个框」的线，调低会灌进一排假图标（模型会去点它们）；
//   - NmsIoU 是「两个框算不算同一个」的线，调高会让同一枚图标出两条重影。
const (
	YoloInputSize       = 640
	YoloConfThreshold   = 0.25
	YoloNmsIoUThreshold = 0.45
)

// YoloLabel 是这一路给方框打的名字：模型只有一类（UI 元素），所以框上带的就是这一枚标签。
// 参照实现同样把所有候选一律映射成 Icon（yolo.rs 的 detect 收尾那句），
// 「按钮 / 输入框」那种更细的用途判定是合并层用文字 + 长宽比推出来的，不是这一路给的。
const YoloLabel = "icon"

// DecodeYoloOutput 把一次前向的输出翻成屏幕像素坐标下的方框。
//
// 张量形状是 (1, channels, count) 的**通道主序**（实测本仓那枚模型：channels=5、count=8400，
// 五通道依次是 cx / cy / w / h / conf），所以取第 i 个候选的第 c 通道是 `data[c*count+i]`，
// 不是 `data[i*channels+c]`。这两者会把每个框读成一堆毫不相干的数，而输出看起来仍然是「框」——
// 这是这一族最贵的一类错，故上面那行注释与 onnx 包里那条实测判据一起才算钉住。
//
// 坐标换算是**逐轴**缩放（x 用 frameW/640、y 用 frameH/640）：预处理是把整幅画面直接拉伸到
// 640x640（不做等比 + 补边），所以反变换也必须逐轴，否则非 640 比例的屏幕会整体偏位。
// 这个形状照参照实现（yolo.rs 的 scale_x / scale_y 两个独立因子）。
func DecodeYoloOutput(data []float32, channels, count, frameW, frameH int) []IconBox {
	if channels < 5 || count <= 0 || frameW <= 0 || frameH <= 0 {
		return nil
	}
	if len(data) < channels*count {
		return nil
	}
	scaleX := float32(frameW) / float32(YoloInputSize)
	scaleY := float32(frameH) / float32(YoloInputSize)

	var out []IconBox
	for i := 0; i < count; i++ {
		conf := data[4*count+i]
		if conf < YoloConfThreshold {
			continue
		}
		cx := data[i] * scaleX
		cy := data[count+i] * scaleY
		w := data[2*count+i] * scaleX
		h := data[3*count+i] * scaleY

		x := int(math.Max(0, float64(cx-w/2)))
		y := int(math.Max(0, float64(cy-h/2)))
		// 宽高各自夹到「不超出画面」与「至少 1 像素」：负坐标那半边已经被上面的 max(0,…) 收掉，
		// 而 0 宽的框到了合并层面积为 0，IoU 的除法会给出 0/0 那一支。
		rw := int(math.Max(1, math.Min(float64(w), float64(frameW-x))))
		rh := int(math.Max(1, math.Min(float64(h), float64(frameH-y))))
		out = append(out, IconBox{Label: YoloLabel, X: x, Y: y, W: rw, H: rh, Confidence: conf})
	}
	return out
}

// NMSBoxes 做非极大值抑制：按置信度降序走，后面的框与已留下的框重叠超过阈值就丢掉。
//
// 三条形状都要保住，缺一条就换一种失效：
//   - 排序读者是**置信度**、降序：留强丢弱。写成升序会把每个弱框都当成「先来的那个」，
//     结果一枚图标留下四五个框、而真正紧的那个被丢掉。
//   - 稳定排序：同分时保持原序。不然同一张截图两次调用会给出不同的编号（模型按 id 回指）。
//   - 判决是严格大于：IoU 恰等于阈值的两个框算两个东西（参照实现同一口径）。
func NMSBoxes(boxes []IconBox, iouThreshold float32) []IconBox {
	if len(boxes) == 0 {
		return nil
	}
	idx := make([]int, len(boxes))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		return boxes[idx[a]].Confidence > boxes[idx[b]].Confidence
	})

	keep := make([]bool, len(boxes))
	for i := range keep {
		keep[i] = true
	}
	for p := 0; p < len(idx); p++ {
		a := idx[p]
		if !keep[a] {
			continue
		}
		for _, b := range idx[p+1:] {
			if !keep[b] {
				continue
			}
			if rectIoU(boxes[a].rect(), boxes[b].rect()) > iouThreshold {
				keep[b] = false
			}
		}
	}
	out := make([]IconBox, 0, len(boxes))
	for _, i := range idx {
		if keep[i] {
			out = append(out, boxes[i])
		}
	}
	return out
}
