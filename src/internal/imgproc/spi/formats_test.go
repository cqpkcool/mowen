// 格式表的判据：表本身覆盖得全不全，以及四条读表出口在「没登记」时怎么退。
//
// 这张表被注册表选路、工厂遍历、错误文案、面板四处共读，所以这里的用例不是「测一张 map」，
// 而是钉住「四处读到的是同一份事实」。
package spi

import (
	"errors"
	"image"
	"strings"
	"testing"
)

func TestFormatInfosCoversAllFormats(t *testing.T) {
	for _, f := range AllFormats {
		info, ok := InfoOf(f)
		if !ok {
			t.Errorf("%s 没有登记 FormatInfo：PreferredExt 会回吐裸格式名、MIME 退成 octet-stream、保真告警当它没登记", f)
			continue
		}
		if info.Format != f {
			t.Errorf("%s 的登记项里 Format 写成了 %s", f, info.Format)
		}
		if info.Display == "" {
			t.Errorf("%s 没有人看的名字，告警文案里会出现空串", f)
		}
		if len(info.Exts) == 0 {
			t.Errorf("%s 一个扩展名都没有，FormatOfExt 永远认不出它的文件", f)
		}
		if info.MIME == "" {
			t.Errorf("%s 没有 MIME，HTTP 层会写成无类型响应", f)
		}
		if info.MaxBitDepth == 0 {
			t.Errorf("%s 没登记位深上限，降位告警会整条跳过", f)
		}
		for _, e := range info.Exts {
			if e == "" || strings.ToLower(e) != e || strings.HasPrefix(e, ".") {
				t.Errorf("%s 的扩展名 %q 没归一化（要小写、不含点、非空）", f, e)
			}
		}
	}
	// 顺序即面板顺序，也是「PSD 排第一格」那条产品决定。
	if AllFormats[0] != FormatPSD || AllFormats[1] != FormatPSB {
		t.Errorf("分层文档必须排在最前，实际 %v", AllFormats)
	}
}

func TestFormatTableHardFacts(t *testing.T) {
	// 这几格是转换判据的承重墙：判错一条就会对着「存得下 alpha」的容器压底色、
	// 或对着有损容器报「无损」。
	for _, tc := range []struct {
		f        Format
		hasAlpha bool
		lossy    bool
		maxW     int
		depth    int
	}{
		{FormatPSD, true, false, 0, 32},
		{FormatPNG, true, false, 0, 16},
		{FormatJPEG, false, true, 65535, 8},
		{FormatGIF, true, true, 65535, 8},
		{FormatWebP, true, true, 16384, 8},
		{FormatBMP, false, false, 0, 8},
		{FormatTIFF, true, false, 0, 8},
	} {
		info, _ := InfoOf(tc.f)
		if info.HasAlpha != tc.hasAlpha || info.Lossy != tc.lossy ||
			info.MaxWidth != tc.maxW || info.MaxBitDepth != tc.depth {
			t.Errorf("%s 的登记表与判据不符：%+v", tc.f, info)
		}
	}
	// PSD/PSB 自身没有边长上限这一格（300000 是合法的 PSB 尺寸），闸在实现那边按版本判。
	if w, h := MaxDimensions(FormatPSB); w != 0 || h != 0 {
		t.Errorf("PSB 不该在表里带边长闸，得 %dx%d", w, h)
	}
	if w, h := MaxDimensions(Format("tga")); w != 0 || h != 0 {
		t.Error("没登记的格式不该有上限")
	}
}

func TestFormatLookupsFallBackLoudly(t *testing.T) {
	if got := DisplayName(Format("tga")); got != "tga" {
		t.Errorf("没登记的格式该原样回吐标识，得 %q", got)
	}
	// 空串会被 HTTP 层写成无类型响应，所以未知格式必须回 octet-stream。
	if got := MIMEOf(Format("tga")); got != "application/octet-stream" {
		t.Errorf("未知 MIME 得 %q", got)
	}
	if got := PreferredExt(Format("tga")); got != "tga" {
		t.Errorf("未知扩展名回退得 %q", got)
	}
	// 大小写与点都得认：调用方拿到的是用户文件的名字，不是归一化过的标识。
	for _, ext := range []Ext{".PNG", "PNG", "png", ".ApNg"} {
		if got := FormatOfExt(ext); got != FormatPNG {
			t.Errorf("FormatOfExt(%q)=%q，应为 png", ext, got)
		}
	}
	if got := FormatOfExt("heic"); got != "" {
		t.Errorf("heic 本模块刻意不挂，不该认出格式：%s", got)
	}
	if got := FormatOfExt(""); got != "" {
		t.Error("空扩展名不该命中")
	}
}

func TestExtOf(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"a.png", "png"},
		{"A.PNG", "png"},
		{".png", "png"},
		{`C:\dir\a.b/c.jpeg`, "jpeg"},
		{"a.b/c.png", "png"},
		{"noext", ""},
		{"trailing.", ""},
		{"", ""},
		{"dir.with.dots/file", ""}, // 目录里的点不是扩展名
	} {
		if got := string(ExtOf(tc.path)); got != tc.want {
			t.Errorf("ExtOf(%q)=%q，应为 %q", tc.path, got, tc.want)
		}
	}
}

func TestDetect(t *testing.T) {
	head := func(s string) []byte { return append([]byte(s), make([]byte, 34)...) }
	for _, tc := range []struct {
		name string
		in   []byte
		want Format
	}{
		{"psd", head("8BPS\x00\x01"), FormatPSD},
		{"psb", head("8BPS\x00\x02"), FormatPSB},
		{"8BPS 版本 3 交给解码器判损坏", head("8BPS\x00\x03"), FormatPSD},
		{"只有签名没有版本", []byte("8BPS"), FormatPSD},
		{"png", head("\x89PNG\r\n\x1a\n"), FormatPNG},
		{"jpeg", head("\xFF\xD8\xFF\xE0"), FormatJPEG},
		{"jpeg 缺第三字节不算", head("\xFF\xD8\x00"), ""},
		{"tiff little", head("II*\x00"), FormatTIFF},
		{"tiff big", head("MM\x00*"), FormatTIFF},
		{"bigtiff little", head("II+\x00"), FormatTIFF},
		{"bigtiff big", head("MM\x00+"), FormatTIFF},
		{"webp", head("RIFF\x04\x00\x00\x00WEBPVP8 "), FormatWebP},
		{"webp 前 8 字节不够", head("RIFF\x04\x00\x00\x00XP"), ""},
		{"gif87a", head("GIF87a"), FormatGIF},
		{"gif89a", head("GIF89a"), FormatGIF},
		{"bmp", head("BM\x00\x00\x00\x00"), FormatBMP},
		{"空", nil, ""},
		{"杂字节", head("\x00\x01\x02\x03"), ""},
	} {
		if got := Detect(tc.in); got != tc.want {
			t.Errorf("%s：Detect 得 %q，应为 %q", tc.name, got, tc.want)
		}
	}
}

func TestLimitsCheck(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lim      Limits
		w, h     int
		wantErr  error
		wantNone bool
	}{
		{name: "零值取出厂闸", lim: Limits{}, w: 50000, h: 10, wantErr: ErrTooLarge},
		{name: "合格", lim: Limits{}, w: 100, h: 100, wantNone: true},
		{name: "负数宽是损坏不是超限", lim: Limits{}, w: -1, h: 10, wantErr: ErrCorrupt},
		{name: "负数高", lim: Limits{}, w: 10, h: -1, wantErr: ErrCorrupt},
		{name: "像素总量闸", lim: Limits{MaxPixels: 1000}, w: 100, h: 100, wantErr: ErrTooLarge},
		{name: "像素数溢出", lim: Limits{MaxWidth: -1, MaxHeight: -1, MaxPixels: 10}, w: 1 << 32, h: 1 << 31, wantErr: ErrTooLarge},
		{name: "负数＝这一维不判", lim: Limits{MaxWidth: -1, MaxHeight: -1}, w: 10_000_000, h: 10, wantNone: true},
		{name: "0 边长不是超限", lim: Limits{}, w: 0, h: 0, wantNone: true},
	} {
		err := tc.lim.Check(tc.w, tc.h)
		switch {
		case tc.wantNone && err != nil:
			t.Errorf("%s：不该拦，得 %v", tc.name, err)
		case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
			t.Errorf("%s：得 %v，应为 %v", tc.name, err, tc.wantErr)
		}
	}
}

func TestFidelityListsWhatThisPortActuallyLoses(t *testing.T) {
	src := &Meta{HasAlpha: true, BitDepth: 16, Width: 70000, Height: 10, LayerCount: 3, ICC: []byte{1, 2}, XMP: []byte("<x/>"), DPI: 300}
	for _, tc := range []struct {
		to   Format
		want []string
		dont []string
	}{
		{
			to:   FormatJPEG,
			want: []string{"存不下", "降位", "有损", "会被编码器拒掉", "只剩合成图一份", "ICC 剖面", "XMP", "DPI 会丢"},
			dont: []string{"二值化"},
		},
		{
			to:   FormatGIF,
			want: []string{"二值化", "256 色调色板", "有损", "DPI 会丢"},
			dont: []string{"透明通道在"}, // GIF 容器存得下 1 位透明，这句只在目标压根没 alpha 时才说
		},
		{
			to:   FormatPNG,
			want: []string{"ICC 剖面", "DPI 会丢", "只剩合成图一份"},
			dont: []string{"透明通道在", "有损", "降位", "二值化"}, // PNG 存得下 alpha 与 16 位，也无损
		},
		{
			to:   FormatPSD,
			want: []string{"ICC 剖面", "DPI 会丢"},
			dont: []string{"只剩合成图一份", "有损", "透明通道在", "降位"},
		},
	} {
		got := strings.Join(Fidelity(FormatPSD, tc.to, src), "\n")
		for _, needle := range tc.want {
			if !strings.Contains(got, needle) {
				t.Errorf("转成 %s 的告警里少了 %q：\n%s", tc.to, needle, got)
			}
		}
		for _, needle := range tc.dont {
			if strings.Contains(got, needle) {
				t.Errorf("转成 %s 的告警里多了 %q：\n%s", tc.to, needle, got)
			}
		}
	}
	// 边长闸只对登记了上限的格式说话。
	narrow := &Meta{Width: 20000, Height: 20000}
	if got := strings.Join(Fidelity(FormatPNG, FormatWebP, narrow), "\n"); !strings.Contains(got, "16384×16384") {
		t.Errorf("WebP 的 16384 上限没说话：%s", got)
	}
	if got := Fidelity(FormatPNG, FormatPNG, narrow); len(got) != 0 {
		t.Errorf("PNG→PNG 同尺寸同位深不该有告警：%v", got)
	}
	// 源事实缺失（没 Inspect 过）时不许编造。
	if got := Fidelity(FormatPNG, FormatJPEG, nil); len(got) != 0 {
		t.Errorf("src 为 nil 该闭嘴：%v", got)
	}
	if got := Fidelity(FormatPNG, Format("tga"), &Meta{}); len(got) != 1 || !strings.Contains(got[0], "未审计") {
		t.Errorf("没登记的目标格式该报未审计：%v", got)
	}
}

func TestMetaAddWarningAppends(t *testing.T) {
	m := &Meta{}
	m.AddWarning("%s 少了 %d", "ICC", 3)
	m.AddWarning("第二条")
	if len(m.Warnings) != 2 || m.Warnings[0] != "ICC 少了 3" || m.Warnings[1] != "第二条" {
		t.Fatalf("告警拼接：%v", m.Warnings)
	}
	// Bitmap.Meta 与 Meta 是同一份事实的两个读者，指针方法必须改到调用方那份。
	b := &Bitmap{Image: image.NewNRGBA(image.Rect(0, 0, 1, 1)), Meta: *m}
	if len(b.Meta.Warnings) != 2 {
		t.Errorf("Meta 拷进 Bitmap 后告警丢了：%v", b.Meta.Warnings)
	}
}
