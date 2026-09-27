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
