//go:build cgo

// Indra 的页级转正与坐标回映：预览缩略（preview）、四分圈转向（numpy.rot90 那一支）、
// 斜角回映（unrotate_box）与竖排页的框回原页。
//
// 逐条对照 scratch/indra/venv2/Lib/site-packages/indra_ocr/pipeline.py：
//   - preview:152-161（缩到最长边不超过 side，INTER_AREA；s>=1 时**原样返回同一枚数组**）
//   - _turn:691-713（竖排页 rot90(+1)，其余 rot90(-k)；本文件的 indraTurnRot 只做那三次 rot90，
//     整条链——rot90 之后重测斜角、再按 |a|>=indraSkewMin 整页仿射——在 indra_skew.go 的 indraTurnPage）
//   - unrotate_box:189-201（把转正后那页上的框映回原页：四角过逆旋转矩阵、取外接、夹进页内、留一位小数）
//   - _read:763-767（竖排页的框映回原页：(x, y) -> (W - y, x)，W 是转正后那页的**高**）
//
// 判据是两本账，都由 indra_page_golden_test.go 现跑现比（本文件一个期望值都没手写）：
//   - goldens/<页>/stages.jsonl 里真实现记下的 page.preview（14 页各一笔，**全是原样返回那一支**）
//     与 page.unrotate_box（27 笔，全在 tilt5 那一页、全是同一枚 degrees=-5.000000000000002）；
//   - goldens/page_boundary.jsonl 里由 scratch/indra/pagegolden.py 调真 preview、真 np.rot90、
//     真 unrotate_box 与真 _turn 现跑现记的 50 笔边界账（preview 10 / rot90 12 / unrotate 19 /
//     vertical_back 4 / turn 5）——那才是盖住缩小那一支、rot90 的 k=0/1/2/3/-1/-3/5/-5、
//     四种夹法与**十分位平局**（degrees=0 的 x.25 那五枚：只有它们能分开 CPython 的平局取偶
//     与「先乘 10 再折回来」）的账，14 页夹具一枚都够不到（每页最长边都小于 1600，方向类号里没有 1/2/3）。
//
// 斜角搜索那一路现在住在 indra_skew.go（estimate_skew:124-146、rotate_page:180-186 与整条 _turn），
// 判据是同一本 goldens/skew_boundary.jsonl 由 indra_skew_golden_test.go 逐位比——仿射要逐位复刻
// cv2.warpAffine 才有判据，所以那本账是现跑真 cv2 5.0.0 记的，不在本文件的 50 笔里。
// 这一层还**没做**的一件事：__call__:716-724 那条整页流水（preview → 测角 → orient 读转正页 → _turn）
// 还没有 Go 侧入口，那一步归接线那一批。

package onnx

import (
	"math"
	"strconv"
)

// indraPreview 把一页 uint8 灰度缩到最长边不超过 side（源:152-161）：
// 长边比值 s>=1 时**原样返回**（源里 return gray 是同一枚数组，不复制、不改形状）；
// 否则按面积法缩到 (round(w*s), round(h*s))，两枚目标尺寸各夹在 1 以上。
//
// 与 orient_input 那一步的三条差别都写在源里：这里缩的是**页**不是墨度图（输出仍是 uint8）、
// side 是 1600 而不是 768、长边小于 side 时整个跳过缩放。取整口径同一个半取偶（indraRoundHalfEven）。
func indraPreview(gray []byte, gw, gh, side int) ([]byte, int, int) {
	s := float64(side) / float64(max(gh, gw))
	if s >= 1 {
		return gray, gw, gh
	}
	nw := max(1, indraRoundHalfEven(float64(gw)*s))
	nh := max(1, indraRoundHalfEven(float64(gh)*s))
	return indraResize8U(gray, gw, gh, nw, nh, true), nw, nh
}

// indraRot90 按 numpy.rot90(m, k) 的语义转一页 uint8 灰度（源:701-703 与 :706 调的就是它）：
// k 是**逆时针 90 圈的个数**，可以为负（rot90(m,-1) = 顺时针一圈 = 逆时针三圈）。
// 输入是行主序的 gh×gw（高 gh、宽 gw），返回的那页是 gw×gh 量级的转置形状之一：
// k mod 4 为 1 或 3 时宽高互换，为 0 或 2 时不互换。
//
// 只做置换、不做插值，所以逐字节可复刻（warpAffine 那一支要插值，见文件头）。
func indraRot90(gray []byte, gw, gh, k int) ([]byte, int, int) {
	// ((k%4)+4)%4：Go 的 % 跟着被除数的符号走，负 k 要先绕回 0..3。
	n := ((k % 4) + 4) % 4
	if n == 0 {
		// 源里 k=0 那一支压根不调 rot90（_turn:702 的 elif k），返回值与 np.ascontiguousarray
		// 同一枚数组，所以这里也不复制。
		return gray, gw, gh
	}
	out := make([]byte, gw*gh)
	switch n {
	case 1: // out[r][c] = in[c][gw-1-r]：out 的高是 gw、宽是 gh
		for r := 0; r < gw; r++ {
			row := out[r*gh : r*gh+gh]
			src := gw - 1 - r
			for c := 0; c < gh; c++ {
				row[c] = gray[c*gw+src]
			}
		}
	case 2: // 两次逆时针 90 = 上下与左右同时翻
		for r := 0; r < gh; r++ {
			row := out[r*gw : r*gw+gw]
			src := gray[(gh-1-r)*gw : (gh-1-r)*gw+gw]
			for c := 0; c < gw; c++ {
				row[c] = src[gw-1-c]
			}
		}
	default: // n == 3：out[r][c] = in[gh-1-c][r]，out 的高是 gw、宽是 gh
		for r := 0; r < gw; r++ {
			row := out[r*gh : r*gh+gh]
			for c := 0; c < gh; c++ {
				row[c] = gray[(gh-1-c)*gw+r]
			}
		}
	}
	if n == 1 || n == 3 {
		return out, gh, gw
	}
	return out, gw, gh
}

// indraTurnRot 给出 _turn 那一支要调的 rot90 圈数（源:697-703）：
// 竖排页逆时针一圈（把「列」变成「行」，最右那一列落在顶上），其余档顺时针 k 圈（rot90 的 -k）。
//
// 正放页 k==0 时源里不调 rot90（elif k 那道闸），这里给 0，两个调用点（整页与探针页）各自守住那道闸。
func indraTurnRot(k int) int {
	if k == indraVertical {
		return 1
	}
	return -k
}

// indraRotationMatrix2D 是 cv2.getRotationMatrix2D(center, angle, scale) 的那枚 2×3 仿射矩阵
// （源:183 与 :193 都调它；返回按行排：[0]=a [1]=b [2]=tx [3]=-b [4]=a [5]=ty）。
//
// 照 OpenCV 的写法（modules/imgproc/src/imgwarp.cpp 的 getRotationMatrix2D_）：
// 角度先乘 CV_PI/180 化弧度（Go 的 math.Pi 就是 CV_PI 那枚 double，同一台机器上逐位相同），
// alpha=cos*scale、beta=sin*scale，平移项 (1-alpha)*cx - beta*cy 与 beta*cx + (1-alpha)*cy，
// **没有** 0.5 的像素中心修正。
// 中心在源里是 Point2f（float32），但两处调用传的都是 w/2 与 h/2，半整数在 float32 里精确，
// 所以这里用 float64 收下不丢位。
func indraRotationMatrix2D(cx, cy, angleDeg, scale float64) [6]float64 {
	rad := angleDeg * (math.Pi / 180.0)
	alpha := math.Cos(rad) * scale
	beta := math.Sin(rad) * scale
	return [6]float64{
		alpha, beta, (1-alpha)*cx - beta*cy,
		-beta, alpha, beta*cx + (1-alpha)*cy,
	}
}

// indraRoundPy 是 Python 的 round(v, n)：按 v 的**精确二进制值**做 n 位小数的就近取整、
// 平局取偶，再把结果收成最接近的 double。
//
// 不能用 math.Round(v*10^n)/10^n：那是先乘再折回来，会把 2.675 这类本来就不精确落在二进制的
// 值乘出末位误差（实测 round(2.675,1)==2.7，而 2.675 的精确值是 2.67499999999999982…，
// 先乘 10 得 26.749999999999996 再折回 2.7 只是碰巧）。strconv 的两步走的才是 CPython 的口径：
// FormatFloat 的定长格式化按精确值正确舍入、平局取偶，ParseFloat 再把那串十进制解回最接近的 double。
// 平局那一侧有账：assemble:round_half_even（2.25 → 2.2、0.15625 → 0.1562，四舍五入会给出 x.3）。
func indraRoundPy(v float64, n int) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', n, 64), 64)
	if err != nil {
		// FormatFloat 的任何取值都解得回来；解不开只可能是这里写错了，留给调用侧红。
		panic(err)
	}
	return r
}

// indraRound1 是 round(v, 1) 的常写形（unrotate_box 的四枚坐标各用一次）——口径全在 indraRoundPy。
func indraRound1(v float64) float64 { return indraRoundPy(v, 1) }

// indraUnrotateBox 把「转正后那页」上的一个框映回转正之前的那页（源:189-201）：
// 四角过 getRotationMatrix2D((w/2,h/2), -degrees, 1.0)（**负角**，即把旋转转回来），
// 取四角的外接，逐轴夹进页内 [0,w] 与 [0,h]，四枚各留一位小数。
//
// degrees 是 _turn 落下来的那枚斜角（页上记的 page.skew 是它 round 到两位的那版，
// 源:755；回映用的是没 round 的那枚，源:760 传的是局部变量 skew=那个 float）。
// 返回的 [4]float64 顺序照源里那样是 x0,y0,x1,y1。
func indraUnrotateBox(box [4]float64, degrees float64, w, h int) [4]float64 {
	m := indraRotationMatrix2D(float64(w)/2.0, float64(h)/2.0, -degrees, 1.0)
	// 源:195 那句 M @ [[x0,x1,x0,x1],[y0,y0,y1,y1],[1,1,1,1]]：四枚角，
	// x 轴的两位下标是 (0,1,0,1)、y 轴是 (0,0,1,1)。
	xs := [4]float64{box[0], box[2], box[0], box[2]}
	ys := [4]float64{box[1], box[1], box[3], box[3]}
	cx := [4]float64{}
	cy := [4]float64{}
	for i := 0; i < 4; i++ {
		cx[i] = m[0]*xs[i] + m[1]*ys[i] + m[2]
		cy[i] = m[3]*xs[i] + m[4]*ys[i] + m[5]
	}
	wf, hf := float64(w), float64(h)
	x0, x1 := cx[0], cx[0]
	y0, y1 := cy[0], cy[0]
	for i := 1; i < 4; i++ {
		x0 = min(x0, cx[i])
		x1 = max(x1, cx[i])
		y0 = min(y0, cy[i])
		y1 = max(y1, cy[i])
	}
	// 源:197-200 的 np.clip(v, 0, w)：先抬到 0 以上，再压到页宽/页高以下。
	clamp := func(v, hi float64) float64 { return min(max(v, 0), hi) }
	return [4]float64{
		indraRound1(clamp(x0, wf)),
		indraRound1(clamp(y0, hf)),
		indraRound1(clamp(x1, wf)),
		indraRound1(clamp(y1, hf)),
	}
}

// indraVerticalBackBox 把竖排页转正之后那页上的框映回原页（源:766-767 的那个 back 闭包）：
// [W-b[3], b[0], W-b[1], b[2]]，其中 W 是**转正后那页的高**（源:764 那句 gray.shape[0]，
// 也就是原页的宽）。
//
// 为什么是这个形状：逆时针一圈把原页的 (x, y) 送到转正页的 (y', x')=(W-1-x?, ...) 那一类置换，
// 而源里按「列变行、最右一列落到顶上」来读，回映就是 (x, y) -> (W - y, x) 作用在框的四条边上：
// 左下与右上两枚对调成新的下边与上边。照抄那四行的下标即可，别再自己推一遍。
func indraVerticalBackBox(box [4]float64, W int) [4]float64 {
	w := float64(W)
	return [4]float64{w - box[3], box[0], w - box[1], box[2]}
}
