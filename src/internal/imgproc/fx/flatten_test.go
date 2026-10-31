// 压平的判据：直边不细分、圆弧的弦高按容差收敛、段数有上界。
// 逐条抄自 photocraft 的 Rust 测试（crates/vector/src/flatten.rs:144-171）。
package fx

import (
	"math"
	"testing"
)

// TestLinesAreNotSubdivided 全直边的三角形：每条段原样输出，且末点与首点重合时收掉，
// 3 枚结点、3 个折点，全部标成真结点。源:flatten.rs:146-152。
func TestLinesAreNotSubdivided(t *testing.T) {
	s := PolygonSubpath([]Point{NewPoint(0, 0), NewPoint(10, 0), NewPoint(10, 10)})
	p := FlattenSubpath(s, 0.1)
	if len(p.Pts) != 3 {
		t.Fatalf("折点数 %d，应为 3：%+v", len(p.Pts), p.Pts)
	}
	for i, k := range p.Knot {
		if !k {
			t.Errorf("第 %d 个折点被记成压平插入点，直边的连接方式就会跟着变", i)
		}
	}
}

// TestCircleFlatteningRespectsTolerance 圆的压平：每根弦的中点最多比真圆半径短 tol（外加
// kappa 近似本身的 0.03 像素余量），并且段数受弦高公式的上界约束。
// 这条同时钉住 pieces() 里的 0.75 系数与 size·1e-3 那条按比例收紧的容差。
// 源:flatten.rs:154-170。
func TestCircleFlatteningRespectsTolerance(t *testing.T) {
	for _, tol := range []float64{1.0, 0.25, 0.01} {
		path := EllipsePath(0.0, 0.0, 200.0, 200.0)
		p := FlattenSubpath(path.Subpaths[0], tol)
		for i := 0; i+1 < len(p.Pts); i++ {
			mx := (p.Pts[i].X+p.Pts[i+1].X)/2.0 - 100.0
			my := (p.Pts[i].Y+p.Pts[i+1].Y)/2.0 - 100.0
			r := math.Hypot(mx, my)
			if !(100.0-r <= tol+0.03) {
				t.Fatalf("tol %v: 弦中点落在 r=%v（应不短于 %v）", tol, r, 100.0-tol-0.03)
			}
		}
		eff := math.Min(tol, 0.15)
		bound := 4 * (1 + int(math.Sqrt(0.75*100.0/eff)) + 1)
		if !(len(p.Pts) < bound) {
			t.Fatalf("tol %v: 折点数 %d 超过上界 %d", tol, len(p.Pts), bound)
		}
	}
}

// TestClosedSubpathDoesNotRepeatFirstPoint 闭合子路径收尾时把重复的首点收掉，
// 并把真结点标记并到幸存者上——丢了那一步，描边会在收口处多出一个假折角。
// 源:flatten.rs:112-136（closed 那段收口）。
func TestClosedSubpathDoesNotRepeatFirstPoint(t *testing.T) {
	s := PolygonSubpath([]Point{NewPoint(0, 0), NewPoint(8, 0), NewPoint(8, 8)})
	p := FlattenSubpath(s, 0.1)
	if len(p.Pts) != 3 || p.Pts[len(p.Pts)-1] == p.Pts[0] {
		t.Fatalf("闭合折线不该在末尾重复首点：%+v", p.Pts)
	}
	if !p.Closed {
		t.Errorf("Closed 标记丢了，描边就会按开放折线补两个端帽")
	}
}
