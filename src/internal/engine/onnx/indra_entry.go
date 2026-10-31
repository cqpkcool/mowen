//go:build cgo

// Indra 的整页入口：源:pipeline.py 的 __call__:716-731 与 _read:733-771 那道胶水。
//
// 它把已经落地的零件串成一条整页读法：
//
//	preview → estimate_skew → orient 读「按行角转正过的缩略图」→ _turn
//	→ detect（含自适应重检）→ recognize（分派/分箱/解码/择路）→ assemble（切段/清理/阅读顺序）
//	→ 收尾三件事：page.skew 取两位、skew 回映（只在这一页真转过时）、竖排回映。
//
// 三处口径照源别改：
//   - **方向模型读的是「转过行角」的那张缩略图**（源:721-726）：斜着的页会被读成转过 90 度，
//     所以 `abs(a) >= DESKEW_MIN` 时先 rotate_page 再判；turn=false 时整支不跑、k 就是 0；
//   - **竖排页 `page.rotation` 记 0**（源:755 的 `0 if vertical else 90 * k`），因为竖排那 90 度
//     已经由「列变行」吃掉了；`page.skew` 记的是 `_turn` 回来的那枚角 round 到两位；
//   - **先 skew 回映、再竖排回映**（源:758-769 两段 if 的先后）：skew 回映用的是 `_turn` 之后那页的
//     宽高，竖排回映的 W 是**转正后那页的高**（= 原页的宽）。
//
// 阅读顺序在这里接真实现（源:638-659）：order 会话在盘上就走 line_features + 三头，
// 不在盘上或不足两枚框就退回 XY-cut 基线——那就是裁定 ④ 的「模型缺席不整页失败」在顺序这一层的形状。
//
// 判据（三本，都在 indra_page_e2e_golden_test.go）：14 页逐页对 page.json；竖排那一支由
// verticalgolden.py 记的 2 例钉（readTurned 的 k=4）；「先按行角转正、再读 orient」那三行由
// tilt60golden.py 的单页账钉（14 页里只有 tilt5 够得到 DESKEW_MIN，而它转不转正都是 k=0）。
// 本文件的单条算式（自适应长边、夹页、组名表）在 indra_engine_test.go；ORT 的真会话在那三本里跑。

package onnx

import (
	"fmt"
	"math"

	ort "github.com/yalue/onnxruntime_go"
)

// indraPage 是一页读下来的结果：源 Page 里本移植有读者的那几项。
type indraPage struct {
	// Lines 是阅读顺序排好的行（文本、框、置信度三位都是源里舍过的那一版）。
	Lines []indraPageLine
	// Rotation 是「消费者要把原图顺时针转回多少度」（源:755 的 90k；竖排页记 0）。
	Rotation int
	// Skew 是已经回映掉的那枚斜角，round 到两位（源:755）。
	Skew float64
	// Vertical 是「这一页是竖排页」（源:744，k == VERTICAL）。
	Vertical bool
	// Note 是装配段给的行序来源（"order=model" 或 "order=xycut"）。
	Note string
}

// readPage 是源:716-731 的 __call__：一页灰度 → 整页结果。turn=false 即源里
// 「这一页已知正放、不要 orient.onnx」那条支（k 直接是 0，方向会话不跑）。
func (s *indraSessions) readPage(gray []byte, gw, gh int, turn bool) (indraPage, error) {
	// 源:719：斜角搜索与方向模型都读缩略图，不读整页扫描。
	small, pw, ph := indraPreview(gray, gw, gh, indraPreviewSide)
	// 源:720：estimate_skew 的缺省 side=800，喂进去的是缩略图本身（不是原页）。
	a := indraEstimateSkew(small, pw, ph, indraSkewSide)
	k := 0
	if turn {
		var err error
		if k, err = s.orientationK(small, pw, ph, a); err != nil {
			return indraPage{}, err
		}
	}
	// 源:729：_read 收原页与它的缩略图（缩略图给 _turn 在转了 1/4 圈之后重测角用）。
	return s.readTurned(gray, gw, gh, k, a, small, pw, ph)
}

// orientationK 是源:721-726 那三行与 orientation:653-664：方向模型读的是
// 「按行角转正过的缩略图」（斜着的页否则会被读成转过 90 度），类概率再收成「逆时针几圈」。
// 盘上没有 orient.onnx 就是 0（源:662 的 `if p is None: return 0`）。
func (s *indraSessions) orientationK(small []byte, pw, ph int, a float64) (int, error) {
	if s.orient == nil {
		return 0, nil
	}
	src := small
	if math.Abs(a) >= indraSkewMin {
		src = indraRotatePage(small, pw, ph, a)
	}
	x := indraOrientInput(src, pw, ph, indraOrientSide)
	p, err := s.orientRun(x)
	if err != nil {
		return 0, err
	}
	return indraOrientation(p)
}

// orientRun 跑一次 orient.onnx：x 是 [side, side] 的墨度图，回平铺的类概率（源:666-668）。
func (s *indraSessions) orientRun(x []float32) ([]float32, error) {
	in, err := indraF32Tensor(x, 1, 1, int64(indraOrientSide), int64(indraOrientSide))
	if err != nil {
		return nil, fmt.Errorf("建 orient 输入失败: %w", err)
	}
	defer in.Destroy()
	outs := []ort.Value{nil}
	if err := s.orient.Run([]ort.Value{in}, outs); err != nil {
		return nil, fmt.Errorf("orient 推理失败: %w", err)
	}
	t := outs[0].(*ort.Tensor[float32])
	defer t.Destroy()
	// 源:668 的 `[0][0]`：批那一维只有一枚，摊平就是那一枚的概率向量。
	return append([]float32(nil), t.GetData()...), nil
}

// readTurned 是源:733-771 的 _read：转正 → 检测 → 识别 → 装配 → 三处收尾。
// k/a 是方向与斜角（k 允许是 VERTICAL 那一档），small 是原页缩略图（_turn 重测角用）。
func (s *indraSessions) readTurned(gray []byte, gw, gh, k int, a float64, small []byte, sw, sh int) (indraPage, error) {
	// 源:737：先把整页按 k 圈 rot90、再在 |a|>=DESKEW_MIN 时整页仿射；回的 skew 已归零过。
	pg, tw, th, skew := indraTurnPage(gray, gw, gh, k, a, small, sw, sh)
	// 源:740：detect_all 的 pictures 那半只在 det 输出带图块通道时才非空（本包 det 是三通道）。
	boxes, err := s.detect(pg, tw, th)
	if err != nil {
		return indraPage{}, err
	}
	// 源:744：竖排页是「整页转了 1/4 圈」的那种，recognize 与装配段都吃这一枚旗。
	vertical := indraVerticalPage(k)
	// 源:745：recognize 收的是**转正之后**那页与它上面的框。
	rec, err := indraRecognize(pg, tw, th, boxes, s.meta, vertical, s.recognizers(), s.scriptRun, s.recRun)
	if err != nil {
		return indraPage{}, err
	}
	// 源:746-752：装配段的宽高是**转正之后**那页的（不是原页）。
	// 顺序接缝不带 error，所以这里把错先收起来，装配回来再判——接缝签名是装配段那本账的契约。
	var orderErr error
	read := func(b []float32, texts []string, wh [2]int) ([]int, bool) {
		order, hasLayout, err := s.readingOrder(b, texts, wh)
		if err != nil {
			orderErr = err
		}
		return order, hasLayout
	}
	lines, note := indraAssemble(s.meta.Base, [2]int{tw, th}, indraBoxesFlat(boxes), rec, vertical, read)
	if orderErr != nil {
		return indraPage{}, orderErr
	}
	page := indraPage{Lines: lines, Vertical: vertical, Note: note, Skew: indraRoundPy(skew, 2)}
	if !vertical {
		page.Rotation = 90 * k
	}
	// 源:758-762：斜角回映只在真转过时做，宽高用转正后那页的（= 原页，整页仿射不改尺寸）。
	// 用的是**没 round** 的那枚 skew（页上记的两位版本在上一行才生成）。
	if skew != 0 {
		for i := range page.Lines {
			page.Lines[i].Box = indraUnrotateBox(page.Lines[i].Box, skew, tw, th)
		}
	}
	// 源:763-769：竖排回映 (x, y) -> (W - y, x)，W 是转正后那页的**高**。
	if vertical {
		for i := range page.Lines {
			page.Lines[i].Box = indraVerticalBackBox(page.Lines[i].Box, th)
		}
	}
	return page, nil
}

// indraBoxesFlat 把检测出来的行框摊成装配段吃的形状：每行只要前四列（源里各处都写 boxes[:, :4]），
// 第五列置信度在装配段没有读者。float32 这一步是源里数组自带的宽度，det 那本账已逐字节钉过。
func indraBoxesFlat(boxes []indraDetBox) []float32 {
	out := make([]float32, 0, len(boxes)*4)
	for _, b := range boxes {
		out = append(out, float32(b[0]), float32(b[1]), float32(b[2]), float32(b[3]))
	}
	return out
}

// readingOrder 是源:638-659 的 reading_order：不足两枚框或没有 order.onnx 就走 XY-cut 基线，
// 否则 line_features 的十六列喂 order 会话、三头交 decode_blocks_order。回第二枚是「模型带布局头」
// （源里就是 `layout is not None`），竖排支只认它。
//
// 模型缺席走基线而不是报错：整页照读，只是行序退化——这是裁定 ④ 在顺序这一层的唯一形状。
func (s *indraSessions) readingOrder(boxes []float32, texts []string, wh [2]int) ([]int, bool, error) {
	n := len(boxes) / 4
	if n < 2 || s.order == nil {
		return indraReadingOrder(boxes, nil, nil, nil, false), false, nil
	}
	feats := indraLineFeatures(boxes, wh[0], wh[1], texts)
	pair, same, cls, err := s.orderRun(feats, n)
	if err != nil {
		return nil, false, err
	}
	return indraReadingOrder(boxes, pair, same, cls, true), true, nil
}

// orderRun 跑一次 order.onnx：feats 是 n×16 的特征（源:645 的 `line_features(...)[None]`），
// mask 全真（源:646 的 `np.ones((1, len(boxes)), bool)`）。
//
// 回的三头是 a（成对顺序 logit）、same（同块 logit）、cls（块类别 logit），都摊成 n 那一维在前。
// 模型的第二维可能被补齐到比 n 大（实测这版 n 就是 n）：源里按二维下标取，所以这里只取左上 n×n。
func (s *indraSessions) orderRun(feats []float32, n int) (pair, same, cls []float32, err error) {
	f, err := indraF32Tensor(feats, 1, int64(n), int64(indraFeatCols))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("建 order 的 feats 失败: %w", err)
	}
	defer f.Destroy()
	maskData := make([]bool, n)
	for i := range maskData {
		maskData[i] = true
	}
	m, err := ort.NewTensor[bool](ort.NewShape(1, int64(n)), maskData)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("建 order 的 mask 失败: %w", err)
	}
	defer m.Destroy()
	// 第四路 tab 只有 table_heads 那支会读（出厂 False），这里不请求。
	outs := []ort.Value{nil, nil, nil}
	if err := s.order.Run([]ort.Value{f, m}, outs); err != nil {
		return nil, nil, nil, fmt.Errorf("order 推理失败: %w", err)
	}
	a, sameT, clsT, err := indraOrderOutputs3(outs)
	if err != nil {
		return nil, nil, nil, err
	}
	return a, sameT, clsT, nil
}

// indraOrderOutputs3 从 order 的三枚输出张量里拷出本移植要的数组（调用方负责 Destroy 交给这里）。
// 形状按实测：[1,n,n2] / [1,n,n2] / [1,n,10]；n2 大于 n 时按源里的二维下标取左上 n×n。
func indraOrderOutputs3(outs []ort.Value) (pair, same, cls []float32, err error) {
	shapes := make([][]int64, 3)
	data := make([][]float32, 3)
	for i, o := range outs {
		t, ok := o.(*ort.Tensor[float32])
		if !ok {
			return nil, nil, nil, fmt.Errorf("order 的第 %d 枚输出不是 FLOAT", i)
		}
		defer t.Destroy()
		shapes[i] = append([]int64(nil), t.GetShape()...)
		data[i] = append([]float32(nil), t.GetData()...)
	}
	if len(shapes[0]) != 3 || len(shapes[1]) != 3 || len(shapes[2]) != 3 {
		return nil, nil, nil, fmt.Errorf("order 输出的形状是 %v/%v/%v，该是三枚三维张量", shapes[0], shapes[1], shapes[2])
	}
	n := int(shapes[0][1])
	if int(shapes[1][1]) != n || int(shapes[2][1]) != n {
		return nil, nil, nil, fmt.Errorf("order 三头的第一维对不上：%d/%d/%d", n, shapes[1][1], shapes[2][1])
	}
	// a 与 same 在解码里都按 [n][n] 展平取（indraDecodeBlocksOrder 的 a[p*n+j]、indraClusterSame 的 n*n），
	// cls 按 [n][10]（indraBlockArgClass 的 r*10）。缺列就报错，别拿短数组往后读。
	if pair, err = indraCropCols(data[0], n, int(shapes[0][2]), n); err != nil {
		return nil, nil, nil, fmt.Errorf("order 的 a: %w", err)
	}
	if same, err = indraCropCols(data[1], n, int(shapes[1][2]), n); err != nil {
		return nil, nil, nil, fmt.Errorf("order 的 same: %w", err)
	}
	if cls, err = indraCropCols(data[2], n, int(shapes[2][2]), indraFeatClassCols); err != nil {
		return nil, nil, nil, fmt.Errorf("order 的 cls: %w", err)
	}
	return pair, same, cls, nil
}

// indraCropCols 把 [n, m] 平铺数组截成 [n, cols]：模型把第二维补齐到比 cols 大时丢掉右边那几列，
// 源里是二维下标取数，补齐那几列本来就读不到。m < cols 说明模型与这版解码的口径对不上，报错。
func indraCropCols(data []float32, n, m, cols int) ([]float32, error) {
	if m < cols {
		return nil, fmt.Errorf("输出的第二维只有 %d 列，解码要 %d 列", m, cols)
	}
	if m == cols {
		return data, nil
	}
	out := make([]float32, n*cols)
	for i := 0; i < n; i++ {
		copy(out[i*cols:(i+1)*cols], data[i*m:i*m+cols])
	}
	return out, nil
}
