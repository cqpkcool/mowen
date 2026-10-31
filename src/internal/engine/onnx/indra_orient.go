//go:build cgo

// Indra 的页级方向：orient.onnx 读的缩略图，以及它的类概率到「逆时针转了几圈」的收口。
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/pipeline.py:204-213（orient_input）
// 与 :660-674（orientation_probs / orientation）。
//
// 判据是 scratch/indra/goldens/<页>/stages.jsonl 里真实现的两笔记录：
// page.orient_input（同一枚输入 uint8 页 → 768×768 float32 墨度图）与 run:orient
// （orient.onnx 的 out:0:p，[1,5] float32）；页级的落点由同目录 page.json 的
// rotation/vertical 两枚字段独立钉住（那是整趟流水线用掉这个类号之后的结果）。

package onnx

import (
	"errors"
)

// indraOrientInput 把一页 uint8 灰度做成 orient.onnx 读的 [side,side] float32 墨度图（源:204-213）：
// 长边缩到 side、左上角对齐，右侧与下侧补零到正方形（np.zeros 的初值就是 0，也就是「白纸」那一侧）。
//
// 与 det 那一步（indraPageToInput）只有两条差别，都是源里写死的：
//   - 这里**不补到 32 的倍数**，只补成正方形；
//   - 这里**永远走面积法**（源:209 那一句 cv2.resize(..., INTER_AREA)，没有按缩放比分派）。
//     页比 side 小时 s>1，OpenCV 的 INTER_AREA 在放大那一路退化成最近邻——indraResize8U 里
//     那条分支已经在 det 的账里跟 cv2 逐字节对过；本仓的夹具里有两页真的走到它
//     （micro 60×360、tiny 52×410），另外 12 页都是缩小，TestIndraOrientInputGolden 按页点名两边各几页。
//
// 返回的 x 长度是 side*side（行主序）。
func indraOrientInput(gray []byte, gw, gh, side int) []float32 {
	s := float64(side) / float64(max(gh, gw))
	nh := max(1, indraRoundHalfEven(float64(gh)*s))
	nw := max(1, indraRoundHalfEven(float64(gw)*s))
	small := indraResize8U(gray, gw, gh, nw, nh, true)
	out := make([]float32, side*side)
	for y := 0; y < nh; y++ {
		row := out[y*side : y*side+nw]
		src := small[y*nw : (y+1)*nw]
		for i, g := range src {
			// 源:212 那句 1.0 - small.astype(np.float32)/255.0：除法与减法都在 float32 上收口，
			// 一路用 float64 再收成 float32 会让墨度图差出末位（同 indraPageToInput 里那条）。
			row[i] = 1.0 - float32(g)/255.0
		}
	}
	return out
}

// indraOrientation 把 orient.onnx 的类概率收成「这一页逆时针转了几圈」（源:666-674）：
// argmax 那一类高于 indraOrientMin 才算数，否则当正放（返回 0 圈）。
//
// 两条必须照抄的口径：
//   - 平票取靠前的那一枚（实测 np.argmax([0.5,0.5,0.2]) 返回 0，见 scratch/indra/probe_orient_tie.py）；
//   - 比较**先把 float32 概率升到 float64 再严格大于** indraOrientMin，跟源里那句
//     `p[k] > ORIENT_MIN`（p[k] 过了 float()，是 double）同形。
//     要说清一件事：升宽本身在「严格大于」下与窄比同序（0.95 落在 float32 的
//     0.94999998807… 与 0.95000004768… 之间，两侧的比较给出同一个切点），
//     真正会走偏的是把这道比较写成 `>=`：那时 float32 域的 0.95 自己就过线，
//     而 double 的 0.95 谁也够不到。所以这两处（升宽 + 严格大于）要一起保留，
//     边界账里由 over_argmax1_exactly_f32_095 那一条钉住（scratch/indra/routegolden.py）。
//
// 取值域：出厂 orient.onnx 出 5 类（实测 out:0:p 是 [1,5]），0..3 是 0/90/180/270 圈，
// 4（indraVertical）是竖排页。概率向量为空算不出类，返回错；源里「盘上没有 orient.onnx」
// 那一支是 None→0（源:662-663、671-672），那一步归调用侧（它连会话都不会建）。
func indraOrientation(p []float32) (int, error) {
	if len(p) == 0 {
		return 0, errors.New("orient.onnx 的类概率是空的")
	}
	k := 0
	for i, v := range p {
		if v > p[k] {
			k = i
		}
	}
	if float64(p[k]) > indraOrientMin {
		return k, nil
	}
	return 0, nil
}

// indraVerticalPage 判这一页是不是竖排页（源:744 那句 vertical = k == VERTICAL）。
// 竖排页整页转 1/4 圈后按行读，且 page.rotation 记 0 而不是 90×k（源:755）。
func indraVerticalPage(k int) bool {
	return k == indraVertical
}
