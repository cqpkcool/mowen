// psdedit 的 PSD/PSB 实现类：从若干扁平图新建一份分层 PSD，或在已有 PSD 上施加编辑动作后另存。
//
// 无状态：每次调用自己装载、自己落盘（与 wordproc 的 docxEngine 同款）。
package impl

import (
	"image"
	"image/png"
	"os"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
	imgspi "github.com/mowen/mowen-go/src/internal/imgproc/spi"
	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
)

// engine 是 PSD/PSB 的实现类。
type engine struct{}

// NewEngine 挂上 psdedit 的两档能力（新建 + 编辑）。
func NewEngine() *engine { return &engine{} }

func (e *engine) Name() string { return "psdedit-native-psd" }

func (e *engine) Available() bool { return true }

// ─────────────────────────────────────────────────── 新建

// Create 从若干扁平图新建一份分层 PSD。
//
// 图层规格按给定顺序从底到顶排列。分组靠 LayerSpec.Group 声明：同一个组名连续的若干层
// 会被包成一组，实现会在字节流里补出 Photoshop 需要的那两条记录（界桩 + 组本身）。
func (e *engine) Create(req *spi.CreateRequest) ([]byte, *spi.Report, error) {
	if req == nil {
		return nil, nil, imgspi.UnsupportedFormat("PSD")
	}
	rep := &spi.Report{}
	if req.Width < 1 || req.Height < 1 {
		return nil, nil, imgspi.Corrupt("画布尺寸 %dx%d 至少要是 1x1", req.Width, req.Height)
	}
	depth := req.Depth
	if depth == 0 {
		depth = 8
	}
	if depth != 8 && depth != 16 {
		return nil, nil, spi.UnsupportedDepth(depth)
	}
	version, err := pickVersion(req.Version, req.Width, req.Height)
	if err != nil {
		return nil, nil, err
	}
	compression := uint16(req.Compression)
	if req.Compression == 0 {
		compression = compRLE
	}
	if compression > compZipPrediction {
		return nil, nil, imgspi.Corrupt("不支持的压缩方式 %d（只认 0=Raw、1=RLE、2=Zip、3=Zip+预测）", req.Compression)
	}

	const cc = 3 // RGB
	entries, err := buildEntries(req.Layers, cc, depth, compression)
	if err != nil {
		return nil, nil, err
	}

	// 合成图：自己 flatten 出来，再按 Photoshop 的做法把透明处压白底。
	comp := newCanvas(req.Width, req.Height)
	for i := range entries.specs {
		s := entries.specs[i]
		mode, known := blendModeForName(s.blendName)
		if !known {
			rep.Warn("图层 %q 的混合模式 %q 不在表里，按 normal 合成", s.name, s.blendName)
			mode = fx.ModeNormal
		}
		compositeOnto(comp, s.img, s.rect, s.opacity, s.mask, s.maskRect, mode)
	}
	mergedAlpha := !compAllOpaque(comp)
	warnCompositeSkips(rep)

	doc := &psdDocument{
		version:   version,
		width:     uint32(req.Width),
		height:    uint32(req.Height),
		depth:     uint16(depth),
		colorMode: colorModeRGB,
		channels:  uint16(cc),
	}
	if mergedAlpha {
		doc.channels = uint16(cc + 1)
		doc.mergedAlpha = true
	}
	doc.imageData, err = encodeMerged(comp, cc, depth, version, compression, true)
	if err != nil {
		return nil, nil, err
	}
	doc.imageCompression = compression

	// 位深 16 且有图层时，图层信息要住进 Lr16 全局块（笔记 §4：这是 16 位图层唯一合法的位置）。
	if depth == 16 && len(entries.records) > 0 {
		body := &writer{}
		if err := writeLayerInfo(entries.records, version, mergedAlpha, body); err != nil {
			return nil, nil, err
		}
		doc.globalBlocks = []block{newBlock("Lr16", body.buf.Bytes())}
	} else {
		doc.layers = entries.records
	}

	// 资源段：DPI（可选）+ 版本信息（恒有；1057 声明合成图是不是真的算出来的）。
	if req.DPI > 0 {
		doc.resources = append(doc.resources, resolutionResource(req.DPI))
	}
	doc.resources = append(doc.resources, versionInfoResource(true))
	if version == versionPSB {
		rep.Warn("画布超过 PSD 的 30000 像素边长上限，已按 PSB 写出")
	}

	data, err := doc.toBytes()
	if err != nil {
		return nil, nil, err
	}
	rep.Width, rep.Height = req.Width, req.Height
	rep.Depth, rep.Version = depth, int(version)
	rep.LayerCount = len(entries.records)
	rep.Size = int64(len(data))
	for _, s := range entries.specs {
		rep.Applied = append(rep.Applied, "新建图层 "+itoa(s.index)+"「"+s.name+"」")
	}
	return data, rep, nil
}

// ─────────────────────────────────────────────────── 条目编队

// entrySpec 一条已解析的图层规格（像素已解码、属性已定）。
type entrySpec struct {
	index     int
	name      string
	img       image.Image
	rect      image.Rectangle
	opacity   uint8
	visible   bool
	clipped   bool
	blendKey  string
	blendName string
	mask      image.Image
	maskRect  image.Rectangle
}

// entrySet 编队结果：记录序列（可直接进字节流）+ 供合成用的规格摘要。
type entrySet struct {
	records []layerRecord
	specs   []entrySpec
}

// buildEntries 把图层规格编成记录序列。
//
// 分组的形状（笔记 §7，对 builder.rs:385-414）：组底下压一条界桩记录（lsct=3），
// 随后是子层，组本身那条记录（lsct=1 展开 / 2 折叠）在子层之上。
// 界桩与组各占一个图层 id，且组记录带 8BIM + 混合键（通常是 pass）。
func buildEntries(specs []spi.LayerSpec, cc, depth int, compression uint16) (*entrySet, error) {
	set := &entrySet{}
	// 先把「组名声明」切成一段段连续的区间：一个组名从它第一次出现处开始，
	// 到下一个不同的组名（或规格末尾）为止。
	type span struct {
		name     string
		from, to int
	}
	var spans []span
	curName := ""
	curFrom := 0
	for i, s := range specs {
		if s.Group != curName {
			if curName != "" {
				spans = append(spans, span{curName, curFrom, i})
			}
			curName, curFrom = s.Group, i
		}
	}
	if curName != "" {
		spans = append(spans, span{curName, curFrom, len(specs)})
	}

	openAt := make(map[int][]string)
	closeAt := make(map[int][]string)
	for _, sp := range spans {
		openAt[sp.from] = append(openAt[sp.from], sp.name)
		closeAt[sp.to] = append(closeAt[sp.to], sp.name)
	}

	nextID := uint32(1)
	for i := range specs {
		s := specs[i]
		// 组起点：界桩记录在子层之下，所以先插。
		for _, gname := range openAt[i] {
			set.records = append(set.records, emptyRecord(cc, compression,
				sectionDividerBlock(sectBoundingDivider, ""), "</Layer group>", "norm", 255, true, nextID))
			nextID++
			_ = gname
		}

		rec, spec, err := buildPixelRecord(s, cc, depth, compression, nextID, i)
		if err != nil {
			return nil, err
		}
		nextID++
		set.records = append(set.records, rec)
		set.specs = append(set.specs, spec)

		// 组终点：组记录在子层之上。
		for range closeAt[i+1] {
			set.records = append(set.records, emptyRecord(cc, compression,
				sectionDividerBlock(sectOpenFolder, "pass"), lastGroupName(closeAt, i+1), "pass", 255, true, nextID))
			nextID++
		}
	}
	return set, nil
}

// lastGroupName 取该位置关闭的最后一个组名。
func lastGroupName(closeAt map[int][]string, at int) string {
	names := closeAt[at]
	if len(names) == 0 {
		return "组"
	}
	return names[len(names)-1]
}

// emptyRecord 空记录（分组界桩与组本身）。通道是 0×0 的空通道：
// 每个声明长度 0（present=false），数据区不产字节。
func emptyRecord(cc int, compression uint16, divider block, name, blendKey string, opacity uint8, visible bool, id uint32) layerRecord {
	l := layerRecord{
		blendKey: blendKey, opacity: opacity,
		flags:          layerFlags(visible),
		blendingRanges: blendingRangesFull(cc),
		legacyNameStr:  name,
		blocks:         []block{unicodeNameBlock(name), layerIDBlock(id), divider},
	}
	for c := -1; c < cc; c++ {
		l.channels = append(l.channels, channelData{id: int16(c), compression: compression, present: false})
	}
	return l
}

// buildPixelRecord 一条有像素的图层记录。通道顺序：-1 透明在前，然后 0..cc-1 颜色。
func buildPixelRecord(s spi.LayerSpec, cc, depth int, compression uint16, id uint32, index int) (layerRecord, entrySpec, error) {
	img, err := loadImage(s.SourceImage)
	if err != nil {
		return layerRecord{}, entrySpec{}, err
	}
	w, h := s.Width, s.Height
	if w <= 0 || h <= 0 {
		b := img.Bounds()
		w, h = b.Dx(), b.Dy()
	}
	opacity := s.Opacity
	if opacity == 0 {
		opacity = 255
	}
	blendName := s.BlendMode
	if blendName == "" {
		blendName = "normal"
	}
	key, ok := blendKeyFor(blendName)
	if !ok {
		key = "norm"
	}
	rect := image.Rect(s.X, s.Y, s.X+w, s.Y+h)
	name := s.Name
	if name == "" {
		name = defaultName(filepath.Base(s.SourceImage))
	}

	chans, err := channelsFromImage(img, rect, cc, depth, compression)
	if err != nil {
		return layerRecord{}, entrySpec{}, err
	}
	blocks := []block{unicodeNameBlock(name), layerIDBlock(id)}
	rec := layerRecord{
		top: int32(rect.Min.Y), left: int32(rect.Min.X),
		bottom: int32(rect.Max.Y), right: int32(rect.Max.X),
		channels: chans, blendKey: key, opacity: opacity,
		clipping: boolByte(s.Clipped), flags: layerFlags(s.Visible),
		blendingRanges: blendingRangesFull(cc),
		legacyNameStr:  name,
		blocks:         blocks,
	}
	spec := entrySpec{
		index: index, name: name, img: img, rect: rect,
		opacity: opacity, visible: s.Visible, clipped: s.Clipped,
		blendKey: key, blendName: blendName,
	}

	// 用户遮罩：通道 -2 + 20 字节的简单遮罩记录。
	if s.MaskPath != "" {
		maskImg, e := loadImage(s.MaskPath)
		if e != nil {
			return layerRecord{}, entrySpec{}, e
		}
		mrect := rect
		if mb := maskImg.Bounds(); mb.Dx() != w || mb.Dy() != h {
			mrect = mb
		}
		plane := grayPlane(maskImg, mrect, depth)
		rec.channels = append(rec.channels, channelData{id: chUserMask, compression: compression, present: true, data: plane})
		sortChannelsLocked(rec.channels)
		rec.maskData = maskRecord20(mrect, 0, 0)
		spec.mask, spec.maskRect = maskImg, mrect
	}
	return rec, spec, nil
}

// channelsFromImage 一张图的通道数据：透明通道 + 各颜色通道。
func channelsFromImage(img image.Image, rect image.Rectangle, cc, depth int, compression uint16) ([]channelData, error) {
	w, h := rect.Dx(), rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, imgspi.Corrupt("图层矩形是空的（%dx%d）", rect.Dx(), rect.Dy())
	}
	chans := make([]channelData, 0, cc+1)
	alpha := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			_, _, _, a := img.At(rect.Min.X+x, rect.Min.Y+y).RGBA()
			alpha[y*w+x] = uint8(a >> 8)
		}
	}
	chans = append(chans, channelData{id: chTransparency, compression: compression, present: true, data: expandToDepth(alpha, depth)})
	for c := 0; c < cc; c++ {
		chans = append(chans, channelData{id: int16(c), compression: compression, present: true,
			data: expandToDepth(colorPlane(img, rect, c), depth)})
	}
	sortChannelsLocked(chans)
	return chans, nil
}

// colorPlane 取一张图某个颜色通道的平面字节（大端）。
func colorPlane(img image.Image, rect image.Rectangle, c int) []byte {
	w, h := rect.Dx(), rect.Dy()
	out := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, _ := img.At(rect.Min.X+x, rect.Min.Y+y).RGBA()
			var v uint8
			switch c {
			case 0:
				v = uint8(r >> 8)
			case 1:
				v = uint8(g >> 8)
			default:
				v = uint8(b >> 8)
			}
			out[y*w+x] = v
		}
	}
	return out
}

// grayPlane 取遮罩用的灰度平面（取 alpha 通道，与 photocraft 的遮罩口径一致）。
func grayPlane(img image.Image, rect image.Rectangle, depth int) []byte {
	w, h := rect.Dx(), rect.Dy()
	out := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			_, _, _, a := img.At(rect.Min.X+x, rect.Min.Y+y).RGBA()
			out[y*w+x] = uint8(a >> 8)
		}
	}
	return expandToDepth(out, depth)
}

// expandToDepth 8 位 → 16 位是 v*257（0↔0、255↔65535）。8 位原样返回。
func expandToDepth(v []byte, depth int) []byte {
	if depth == 8 {
		return v
	}
	out := make([]byte, len(v)*2)
	for i, b := range v {
		hi := uint16(b) * 257
		out[2*i] = byte(hi >> 8)
		out[2*i+1] = byte(hi)
	}
	return out
}

func boolByte(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func defaultName(base string) string {
	ext := filepath.Ext(base)
	if ext != "" {
		base = base[:len(base)-len(ext)]
	}
	if base == "" {
		return "图层"
	}
	return base
}

// compAllOpaque 合成图是否每一处都不透明。全不透明时按规范去掉 alpha 通道。
// Pix 是 0..1 的 float32，所以判据是「小于 1」而不是「小于 255」。
func compAllOpaque(c *canvas) bool {
	for i := 3; i < len(c.Pix); i += 4 {
		if c.Pix[i] < 1 {
			return false
		}
	}
	return true
}

// encodeMerged 合成图编码。透明处按 Photoshop 的做法压白底。
func encodeMerged(c *canvas, cc, depth int, version uint16, compression uint16, matte bool) ([]byte, error) {
	w, h := c.Width, c.Height
	per := depth / 8
	planes := cc
	if !matte {
		planes = cc + 1
	}
	out := make([]byte, w*h*per*planes)
	idx := func(p, i int) int { return (p*w*h + i) * per }
	for i := 0; i < w*h; i++ {
		// Pix 是 0..1 的 float32（直通 alpha 的合成底座），这里才落到 8/16 位整数。
		alpha := float64(c.Pix[i*4+3])
		vals := [3]float64{float64(c.Pix[i*4+0]), float64(c.Pix[i*4+1]), float64(c.Pix[i*4+2])}
		for p := 0; p < cc; p++ {
			v := vals[p]
			if matte && alpha < 1 {
				// 白底预乘：builder.rs:86-112。alpha==0 时短接回原始色值（不压白）。
				v = vals[p]*alpha + (1 - alpha)
			}
			if depth == 8 {
				out[idx(p, i)] = quant8(float32(v))
			} else {
				putU16(out[idx(p, i):], uint16(clampUnit(v)*65535.0+0.5))
			}
		}
		if !matte {
			if depth == 8 {
				out[idx(cc, i)] = quant8(float32(alpha))
			} else {
				putU16(out[idx(cc, i):], uint16(clampUnit(alpha)*65535.0+0.5))
			}
		}
	}
	lay := planeLayout{planes: planes, width: w, height: h, depth: depth, psb: version == versionPSB}
	return encodePlanes(compression, out, lay)
}

func putU16(b []byte, v uint16) {
	b[0] = byte(v >> 8)
	b[1] = byte(v)
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// loadImage 解一张扁平图当图层像素来源。
func loadImage(path string) (image.Image, error) {
	if path == "" {
		return nil, imgspi.Corrupt("图层没有给像素来源")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, imgspi.Corrupt("读不出图像 %s：%v（这一档的像素来源目前只认 PNG）", filepath.Base(path), err)
	}
	return img, nil
}
