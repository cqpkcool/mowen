package brandmark

import (
	"testing"
)

// .ico 的往返判据。这一格要钉的是「exe 图标里每一档画的都是这一枚记号」，
// 所以比的是**像素**而不是字节：PNG 的编码字节会随工具链变，像素不会。
func TestEncodeICOEntriesAreTheMarkItself(t *testing.T) {
	data := EncodeICO()
	entries, err := DecodeICO(data)
	if err != nil {
		t.Fatalf("自己编出来的 .ico 都解不开：%v", err)
	}
	if len(entries) != len(ICOSizes) {
		t.Fatalf("目录有 %d 条，应为 %d 条（少一档，对应缩放下由 shell 硬缩放另一档 ⇒ 图标是糊的）", len(entries), len(ICOSizes))
	}
	for _, e := range entries {
		want := Render(e.Size, false)
		got, err := e.Image()
		if err != nil {
			t.Fatalf("%d 这一档解不开：%v", e.Size, err)
		}
		if !want.Bounds().Eq(got.Bounds()) {
			t.Fatalf("%d 这一档解出来是 %v", e.Size, got.Bounds())
		}
		if !sameBytes(want.Pix, got.Pix) {
			t.Errorf("%d 这一档的像素与现算记号不一致：编码行序/通道序错了（表现是图标颜色不对或上下颠倒，不报错）", e.Size)
		}
	}
	// 最大那两档必须是 PNG 内嵌（256 的宽高在目录里放不下，格式就是这么规定的）。
	if !entries[len(entries)-1].PNG || entries[len(entries)-1].Size != 256 {
		t.Error("最后一档必须是 256 的 PNG 条目")
	}
	if entries[0].PNG {
		t.Error("16 这一档必须是 BMP：老 shell 对 PNG 型小图标的处理不一致")
	}
}

// 告警态那一份 .ico 必须是「同一枚记号 + 角标」，而不是另一套像素。
//
// 为什么单独钉：托盘换用 fyne.io/systray 之后，它两态拿的都是**编好的字节**（一次画好、
// 之后只换串），于是 brandmark 这一侧成了唯一还能逐档验像素的地方。这一格一旦松掉，
// 表现是「常态图标与 exe 图标一致、告警图标是另一枚不像的东西」，而 shell 只在需要时才换上去 ——
// 用户多半要等到登录项真的漂移那天才看见第二枚。
//
// 三条判据分别挡三种坏法：档位数（少一档 = 高缩放下硬缩放）、逐档像素（编码或通道序错）、
// 与常态的差别**只在右下象限**（角标爬到 M 上，或 alert 参数压根没传下去）。
func TestEncodeICOAlertIsTheSameMarkWithABadge(t *testing.T) {
	plain, err := DecodeICO(EncodeICO())
	if err != nil {
		t.Fatalf("常态那份解不开：%v", err)
	}
	alert, err := DecodeICO(EncodeICOAlert())
	if err != nil {
		t.Fatalf("告警那份解不开：%v", err)
	}
	if len(alert) != len(ICOSizes) || len(plain) != len(alert) {
		t.Fatalf("两枚图标的档位对不上（告警 %d / 常态 %d / 表 %d）：档位表必须是同一份，否则某一站会糊", len(alert), len(plain), len(ICOSizes))
	}
	if alert[0].Size != plain[0].Size || alert[len(alert)-1].Size != 256 {
		t.Errorf("档位顺序或最大档变了：告警那枚应当与常态逐档同尺寸")
	}

	var badgePixels int
	for i, e := range alert {
		want := Render(e.Size, true)
		got, err := e.Image()
		if err != nil {
			t.Fatalf("%d 这一档解不开：%v", e.Size, err)
		}
		if !sameBytes(want.Pix, got.Pix) {
			t.Errorf("%d 这一档的像素与现算的带角标记号不一致：alert 那一支在编码里丢了或被换成了别的画法", e.Size)
		}
		ps, err := plain[i].Image()
		if err != nil {
			t.Fatalf("常态 %d 解不开：%v", plain[i].Size, err)
		}
		for y := 0; y < e.Size; y++ {
			for x := 0; x < e.Size; x++ {
				o := (y*e.Size + x) * 4
				if got.Pix[o] == ps.Pix[o] && got.Pix[o+3] == ps.Pix[o+3] {
					continue
				}
				badgePixels++
				if x < e.Size/2 || y < e.Size/2 {
					t.Errorf("%d 这一档的差别出现在 (%d,%d)：告警态只该多一个右下角的角标，别处一个字都不许动", e.Size, x, y)
					return
				}
			}
		}
	}
	if badgePixels == 0 {
		t.Fatal("两枚 .ico 逐字节等价以外的像素也完全相同：EncodeICOAlert 的 alert 参数没往下传（托盘的告警态会永远不出现）")
	}
}

// 目录必须能被一个只认格式的读者读回去 —— 包括「条目数为 0」「类型不是 1」这类
// 会让 Windows 直接放弃整个文件的形状。
func TestDecodeICORejectsMalformed(t *testing.T) {
	good := EncodeICO()
	if _, err := DecodeICO(good[:len(good)/2]); err == nil {
		t.Error("截断一半的 .ico 必须报错，实际通过（围栏会在空集上判绿）")
	}
	bad := append([]byte(nil), good...)
	bad[2] = 2 // idType 改成非 1
	if _, err := DecodeICO(bad); err == nil {
		t.Error("资源类型不是 1 时必须报错")
	}
	bad2 := append([]byte(nil), good...)
	bad2[4], bad2[5] = 0, 0 // 条目数改 0
	if _, err := DecodeICO(bad2); err == nil {
		t.Error("目录条目数为 0 时必须报错，不能当成「没有要判的」")
	}
	sizes, err := ICOSizeList(good)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range sizes {
		if s != ICOSizes[i] {
			t.Fatalf("尺寸列表升序不对：第 %d 档 %d，应为 %d", i, s, ICOSizes[i])
		}
	}
}
