// 编辑档的测试。核心判据是「保真」：改一个字段之后，没被改的那些必须逐字节不变。
package impl

import (
	"bytes"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
)

// makeSample 造一份三层的 PSD 当编辑输入（从底到顶：底、中文名、隐藏层）。
func makeSample(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	p := filepath.Join(dir, "src.png")
	solidPNG(t, p, 4, 4, color.NRGBA{R: 40, G: 80, B: 120, A: 255})
	data, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{
			{Name: "底层", SourceImage: p},
			{Name: "中间层", SourceImage: p},
			{Name: "隐藏层", SourceImage: p, Visible: false},
		},
	})
	if err != nil {
		t.Fatalf("造夹具：%v", err)
	}
	f := filepath.Join(dir, "in.psd")
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return f, data
}

// TestEditRenameKeepsEverythingElse 改名的保真判据：
// 改完之后除了名字，合成图字节、资源段字节、其他图层记录都应与原文件一致。
func TestEditRenameKeepsEverythingElse(t *testing.T) {
	dir := t.TempDir()
	in, orig := makeSample(t, dir)
	out := filepath.Join(dir, "out.psd")

	rep, err := NewEngine().Edit(in, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetName, Index: 1, HasIndex: true, Text: "改过的名"}},
	}, out, spi.SaveOptions{})
	if err != nil {
		t.Fatalf("Edit：%v", err)
	}
	if len(rep.Applied) != 1 {
		t.Errorf("应有 1 条已落地，实际 %d：%v", len(rep.Applied), rep.Applied)
	}
	if rep.Size <= 0 {
		t.Error("报告里的落盘字节数应为正")
	}

	before, err := parseRaw(orig)
	if err != nil {
		t.Fatal(err)
	}
	afterBytes, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	after, err := parseRaw(afterBytes)
	if err != nil {
		t.Fatalf("改完的文件读不回来：%v", err)
	}

	if layerName(&after.layers[1]) != "改过的名" {
		t.Errorf("第 1 层名应是「改过的名」，实际 %q", layerName(&after.layers[1]))
	}
	if layerName(&after.layers[0]) != "底层" || layerName(&after.layers[2]) != "隐藏层" {
		t.Errorf("不该动的层名变了：%q / %q", layerName(&after.layers[0]), layerName(&after.layers[2]))
	}
	if !bytes.Equal(before.imageData, after.imageData) {
		t.Error("合成图字节被改了——只改名字不该碰合成图")
	}
	if !bytes.Equal(before.resourcesBytes, after.resourcesBytes) {
		t.Error("资源段字节被改了——只改名字不该碰资源（1057 的标志也不该动）")
	}
	if before.width != after.width || before.height != after.height {
		t.Errorf("文档尺寸变了：%dx%d → %dx%d", before.width, before.height, after.width, after.height)
	}
	// 未被建模的块要原样搬运：这里用记录里的块集合做对比。
	for i := range before.layers {
		kb, ka := blockKeys(&before.layers[i]), blockKeys(&after.layers[i])
		if !bytes.Equal(kb, ka) {
			t.Errorf("第 %d 层的块集合变了：%q → %q", i, kb, ka)
		}
	}
}

func blockKeys(l *layerRecord) []byte {
	var out []byte
	for _, b := range l.blocks {
		out = append(out, b.key...)
	}
	return out
}

// TestEditMarksCompositeStale 动了图层之后，合成图就是旧的：
// 资源 1057 的 has-real-merged-data 必须被写成 0，Photoshop 才会自己重算。
func TestEditMarksCompositeStale(t *testing.T) {
	dir := t.TempDir()
	in, _ := makeSample(t, dir)
	out := filepath.Join(dir, "out.psd")
	if _, err := NewEngine().Edit(in, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetOpacity, Index: 0, HasIndex: true, Value: 128}},
	}, out, spi.SaveOptions{}); err != nil {
		t.Fatalf("Edit：%v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	d, err := parseRaw(data)
	if err != nil {
		t.Fatal(err)
	}
	if mergedFlagOf(d.resourcesBytes) {
		t.Error("改了图层之后合成图是旧的，1057 却仍标着「真实」——用户会看到与屏幕不一致的图")
	}
	// 而且报告里必须说清这件事。
	rep, _ := NewEngine().Edit(in, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetOpacity, Index: 0, HasIndex: true, Value: 100}},
	}, filepath.Join(dir, "o2.psd"), spi.SaveOptions{})
	if len(rep.Warnings) == 0 {
		t.Error("合成图沿用旧缓存这件事必须进 warnings，不能静默")
	}
}

func mergedFlagOf(res []byte) bool {
	r := &rawReader{b: res}
	for r.rem() >= 12 {
		sig, _ := r.take(4)
		if !knownResourceSig(string(sig)) {
			return false
		}
		id, _ := r.u16()
		if _, err := r.pascal(2); err != nil {
			return false
		}
		size, _ := r.u32()
		payload, err := r.take(int(size))
		if err != nil {
			return false
		}
		if id == resVersionInfo && len(payload) >= 5 {
			return payload[4] != 0
		}
		if size%2 == 1 {
			_ = r.skipN(1)
		}
	}
	return false
}

// TestEditRefusesBadLayerIndex 序号越界要报错并说清范围，不能静默跳过。
func TestEditRefusesBadLayerIndex(t *testing.T) {
	dir := t.TempDir()
	in, _ := makeSample(t, dir)
	out := filepath.Join(dir, "out.psd")
	_, err := NewEngine().Edit(in, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetName, Index: 99, HasIndex: true, Text: "不存在"}},
	}, out, spi.SaveOptions{})
	if err == nil {
		t.Fatal("越界序号应被拒")
	}
	if !isErr(err, spi.ErrNothingToApply) {
		t.Errorf("应是「无可落地动作」类错误，实际 %v", err)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Error("动作全被拒时不该落盘出文件")
	}
}

// TestEditRefusesSamePath 输出与输入同路径要拒：改写源文件不是本档的语义。
func TestEditRefusesSamePath(t *testing.T) {
	dir := t.TempDir()
	in, _ := makeSample(t, dir)
	_, err := NewEngine().Edit(in, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetName, Index: 0, HasIndex: true, Text: "x"}},
	}, in, spi.SaveOptions{})
	if err == nil {
		t.Fatal("输出与输入同路径应被拒")
	}
	if !isErr(err, spi.ErrSameAsSource) {
		t.Errorf("应是 ErrSameAsSource，实际 %v", err)
	}
}

// TestEditPreservesUnknownBlocks 保真的核心用例：
// 给一条记录塞一枚本实现不认识的块（模拟文字层 TySh / 图层样式 lfx2），改别的字段之后
// 那枚块必须原样还在。这一条钉住「不认识 ≠ 抹掉」。
func TestEditPreservesUnknownBlocks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "src.png")
	solidPNG(t, p, 4, 4, color.NRGBA{G: 60, A: 255})
	data, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{{Name: "带特效的层", SourceImage: p}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 塞一枚伪造的 TySh（文字层）与 lfx2（样式）：本实现不解析它们，只搬运。
	d, err := parseRaw(data)
	if err != nil {
		t.Fatal(err)
	}
	d.layers[0].blocks = append(d.layers[0].blocks,
		newBlock("TySh", []byte{1, 2, 3, 4, 5, 6, 7, 8}),
		newBlock("lfx2", bytes.Repeat([]byte{0xAB}, 12)),
	)
	injected, err := d.toBytes(true)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "in.psd")
	if err := os.WriteFile(f, injected, 0o644); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "out.psd")
	if _, err := NewEngine().Edit(f, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetOpacity, Index: 0, HasIndex: true, Value: 200}},
	}, out, spi.SaveOptions{}); err != nil {
		t.Fatalf("Edit：%v", err)
	}
	afterBytes, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	after, err := parseRaw(afterBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.layers) != 1 {
		t.Fatalf("应有 1 层，实际 %d", len(after.layers))
	}
	var gotTy, gotLfx []byte
	for _, b := range after.layers[0].blocks {
		switch b.key {
		case "TySh":
			gotTy = b.data
		case "lfx2":
			gotLfx = b.data
		}
	}
	if gotTy == nil {
		t.Fatal("TySh 块被抹掉了——不认识的高级特性必须原样搬运")
	}
	if !bytes.Equal(gotTy, []byte{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Errorf("TySh 载荷被改了：% x", gotTy)
	}
	if !bytes.Equal(gotLfx, bytes.Repeat([]byte{0xAB}, 12)) {
		t.Errorf("lfx2 载荷被改了：% x", gotLfx)
	}
	if after.layers[0].opacity != 200 {
		t.Errorf("改的不透明度没落地：%d", after.layers[0].opacity)
	}
}

// TestEditRejectsFlatFile 没有图层段的扁平 PSD 不该被这一档改。
func TestEditRejectsFlatFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "src.png")
	solidPNG(t, p, 4, 4, color.NRGBA{R: 9, A: 255})
	// 造一份无图层的文件：直接用只有合成图的文档模型。
	doc := &psdDocument{
		version: versionPSD, channels: 3,
		width: 4, height: 4, depth: 8, colorMode: colorModeRGB,
		layerInfoAbsent:  true,
		imageCompression: compRaw,
		imageData:        make([]byte, 3*4*4),
	}
	doc.resources = append(doc.resources, versionInfoResource(true))
	data, err := doc.toBytes()
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "flat.psd")
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = NewEngine().Edit(f, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpSetName, Index: 0, HasIndex: true, Text: "x"}},
	}, filepath.Join(dir, "o.psd"), spi.SaveOptions{})
	if err == nil {
		t.Fatal("扁平图没有图层段，应被拒")
	}
	if !isErr(err, spi.ErrNotLayered) {
		t.Errorf("应是 ErrNotLayered，实际 %v", err)
	}
}

// TestEditRemoveLayerShiftsIndexes 删掉一层之后，剩下的层序与名字要对得上。
func TestEditRemoveLayerShiftsIndexes(t *testing.T) {
	dir := t.TempDir()
	in, _ := makeSample(t, dir)
	out := filepath.Join(dir, "out.psd")
	if _, err := NewEngine().Edit(in, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpRemoveLayer, Index: 0, HasIndex: true}},
	}, out, spi.SaveOptions{}); err != nil {
		t.Fatalf("Edit：%v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	d, err := parseRaw(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.layers) != 2 {
		t.Fatalf("删掉一层后应是 2 层，实际 %d", len(d.layers))
	}
	if layerName(&d.layers[0]) != "中间层" || layerName(&d.layers[1]) != "隐藏层" {
		t.Errorf("层序错了：%q / %q", layerName(&d.layers[0]), layerName(&d.layers[1]))
	}
	// 读侧也要能读回来。
	if _, err := readBack(t, data); err != nil {
		t.Errorf("删层之后读不回来：%v", err)
	}
}

// TestEditRefusesRemovingGroup 分组与界桩删掉会让组结构散架，本档只删普通图层。
func TestEditRefusesRemovingGroup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "src.png")
	solidPNG(t, p, 4, 4, color.NRGBA{B: 9, A: 255})
	data, _, err := NewEngine().Create(&spi.CreateRequest{
		Width: 4, Height: 4,
		Layers: []spi.LayerSpec{{Name: "组内层", SourceImage: p, Group: "某组"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "g.psd")
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = NewEngine().Edit(f, &spi.EditRequest{
		Ops: []spi.Op{{Kind: spi.OpRemoveLayer, Index: 2, HasIndex: true}},
	}, filepath.Join(dir, "o.psd"), spi.SaveOptions{})
	if err == nil {
		t.Fatal("删分组记录应被拒（会让组结构散架）")
	}
	if !isErr(err, spi.ErrNothingToApply) {
		t.Errorf("应是「无可落地动作」，实际 %v", err)
	}
}
