//go:build cgo

package onnx

import "testing"

// TestPostprocessDetUsesItsOwnThreshAndUnclip 直接给 postprocessDet 喂概率图，
// 钉「它用的是传进来的那两枚读数，不是自己写死的那两枚」。
//
// 为什么必须给 helper 单独写用例，端到端那本不算覆盖：端到端的所有候选探针都走同一个
// postprocessDet，把阈值写死在函数体里（`data[i] > 0.3`）时，出厂读数与全部对照读数会一起
// 变成 0.3，四枚候选同分 ⇒ 「档位那枚是不是最好的」那条判据永远量不出差别，账面全绿。
// 这正是「两本模型共用一个后处理」这张表最容易失效的一格：v4 恰好也是 0.3，所以 v4 一路照旧，
// 只有 v6 的检出几何被偷偷改回去，而面板与结果里都看不出来。
//
// 夹具是一张手搓的 80x80 概率图：亮度 0.25 的那块矩形**刚好卡在两枚阈值之间**
// （0.2 检得出、0.3 检不出），所以「参数被写死」必然改变命中数，没有第二种解释。
func TestPostprocessDetUsesItsOwnThreshAndUnclip(t *testing.T) {
	const w, h = 80, 80
	// blob 取值落在 [10,30)x[20,40)：20x20=400 枚亮像素，远超连通域那道 area>=100 的闸。
	blob := func(v float32) []float32 {
		data := make([]float32, w*h)
		for y := 20; y < 40; y++ {
			for x := 10; x < 30; x++ {
				data[y*w+x] = v
			}
		}
		return data
	}
	shape := []int64{1, 1, h, w}

	// ① 阈值是参数：0.25 这块在 0.2 下检得出、在 0.3 下检不出。
	got := postprocessDet(blob(0.25), shape, 1, w, h, float32(0.2), 1.4)
	if len(got) != 1 {
		t.Fatalf("thresh=0.2 时检出 %d 枚框，应为 1 枚（夹具就是一块 20x20 的亮区）", len(got))
	}
	if n := len(postprocessDet(blob(0.25), shape, 1, w, h, float32(0.3), 1.4)); n != 0 {
		t.Errorf("thresh=0.3 时检出 %d 枚框，应为 0 枚 —— 阈值没被用，八成是写死在函数体里了", n)
	}
	// 反向对照：足够亮的块在两枚阈值下都要检得出，否则上面那条 0 枚可能只是夹具做坏了。
	for _, th := range []float32{float32(0.2), float32(0.3)} {
		if n := len(postprocessDet(blob(0.9), shape, 1, w, h, th, 1.4)); n != 1 {
			t.Fatalf("thresh=%.1f 在亮度 0.9 的同一块上检出 %d 枚，应为 1 枚 —— 夹具本身不成立，"+
				"前面那条「0.3 检不出」就是假证据", th, n)
		}
	}

	// ② 外扩系数是参数：同一枚框，1.4 铺出来的必须比 2.0 窄。
	narrow := postprocessDet(blob(0.9), shape, 1, w, h, float32(0.2), 1.4)
	wide := postprocessDet(blob(0.9), shape, 1, w, h, float32(0.2), 2.0)
	if len(narrow) != 1 || len(wide) != 1 {
		t.Fatalf("外扩对照拿不到框（%d / %d 枚）—— 这一格无从比较", len(narrow), len(wide))
	}
	nw, ww := narrow[0].x2-narrow[0].x1, wide[0].x2-wide[0].x1
	if ww <= nw {
		t.Errorf("unclip=2.0 铺出的宽 %d 没有大于 unclip=1.4 的宽 %d —— 外扩系数没被用，"+
			"八成与阈值同病（写死在 expandDetBoxes 的调用点上）", ww, nw)
	}
	// 两枚读数各铺多少要能对上式子：面积×ratio/周长。19x19 的盒每边各铺 round(4.75*ratio)，
	// 也就是 1.4→7、2.0→10，两枚的宽度差恰好 6px。这里不重算 helper 的公式，
	// 只钉「差一枚系数就得多铺 6px」——量的是调用点真的把参数递下去了，不是公式本身。
	if ww-nw != 6 {
		t.Errorf("两枚外扩系数的宽度差是 %d，应为 6（每边 5*ratio 之差 ×2）—— "+
			"unclip 的量纲漂了，v4/v6 两档会一起变成谁也对不上的框高", ww-nw)
	}
}
