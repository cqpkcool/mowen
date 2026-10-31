// 编辑档：读入一份已有 PSD，施加若干动作后另存。
//
// 保真承诺：只有本次动作真正改到的字段被重写，其余全部按原始字节搬运过去——
// 未建模的标注块（文字层 TySh、调整层 SoCo、智能对象 SoLd、图层样式 lfx2、
// 矢量蒙版等）不会因为「本实现不认识它们」而被悄悄抹掉。
//
// 降级承诺：搬不动的东西（比如位深本档不写、或某类动作无法在原结构上表达）
// 一律在 Report.Warnings 里点名，不用「部分功能不支持」这种空话搪塞。
package impl

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/psdedit/spi"
)

func imageRect(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

// opCompression 新增图层这条动作要用的通道压缩方式（0＝沿用默认 RLE）。
func opCompression(op spi.Op) int {
	if op.Layer.Compression != 0 {
		return op.Layer.Compression
	}
	return 0
}

// Edit 读入 inAbs，施加 req.Ops，另存到 dstAbs。
func (e *engine) Edit(inAbs string, req *spi.EditRequest, dstAbs string, o spi.SaveOptions) (*spi.Report, error) {
	if req == nil {
		return nil, errors.New("psdedit: 没有编辑请求")
	}
	rep := &spi.Report{}

	src, err := os.ReadFile(inAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, spi.ErrTargetNotFound
		}
		return nil, err
	}
	if samePath(inAbs, dstAbs) {
		return rep, spi.SameAsSource(dstAbs)
	}
	d, err := parseRaw(src)
	if err != nil {
		return nil, err
	}
	if len(d.layers) == 0 {
		return rep, spi.NotLayered()
	}
	// 本档只写 8/16 位 RGB/灰度的图层通道；读到别的组合时按「原样搬运」处理，
	// 但一旦要动像素就说不清了，所以在这里把能力边界写清楚。
	if d.depth != 8 && d.depth != 16 {
		rep.Warn("这份文件是 %d 位，本档只建模了 8 位与 16 位的图层通道；未改像素的动作仍可安全写回", d.depth)
	}

	if len(req.Ops) == 0 {
		return rep, spi.ErrNothingToApply
	}
	pixelsChanged, touched, err := applyOps(d, req, rep)
	if err != nil {
		return rep, err
	}
	if !touched {
		// 一条都没落地：不落盘，但把报告交出去——调用方要看的是「哪条被拒、为什么」，
		// 那个信息在 rep.Skipped 里，光给一句「无可落地动作」等于把现场丢了。
		return rep, spi.ErrNothingToApply
	}

	// 合成图：只有动了图层集合或像素可见性以后，文件里存的那张才是旧的。
	// 改名不动像素，所以不标 stale——那会把一张仍然正确的合成图白白标成缓存。
	hasReal := d.hasMergedResource && mergedFlagTrue(d.resourcesBytes)
	if pixelsChanged {
		hasReal = false
		if req.RebuildComposite {
			if rebuilt, e2 := rebuildComposite(d); e2 == nil {
				d.imageData = rebuilt
				hasReal = true
			} else {
				rep.Warn("合成图没能重算（%v）：已在资源 1057 标记为旧缓存，Photoshop 打开时会自己重算", e2)
			}
		} else {
			rep.Warn("合成图沿用文件里的旧缓存，已在资源 1057 标记为过时：Photoshop 打开时会自己重算")
		}
	}
	d.setMergedFlag(hasReal)

	data, err := d.toBytes(hasReal)
	if err != nil {
		return rep, err
	}
	if _, statErr := os.Stat(dstAbs); statErr == nil && !o.Overwrite {
		return nil, fmt.Errorf("%w：%s 已存在（要覆盖请显式带上 overwrite）", spi.ErrSameAsSource, dstAbs)
	}
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(dstAbs, data); err != nil {
		return nil, err
	}
	rep.Output = dstAbs
	rep.Width, rep.Height = int(d.width), int(d.height)
	rep.Depth, rep.Version = int(d.depth), int(d.version)
	rep.LayerCount = d.layerCountFor()
	rep.Size = int64(len(data))
	return rep, nil
}

// applyOps 依次施加动作。返回两类事实：
//   - pixelsChanged：图层集合或像素可见性变了（增删层、改不透明度/可见性/混合模式），
//     这时候文件里存的那张合成图就是旧的。
//   - touched：任何字段被动过（含改名）。改名不动像素，合成图仍然正确，
//     所以不能拿它当「合成图过期」的依据——那会把好图白白标成缓存。
func applyOps(d *rawDoc, req *spi.EditRequest, rep *spi.Report) (pixelsChanged, touched bool, err error) {
	for _, op := range req.Ops {
		switch op.Kind {
		case spi.OpSetName:
			idx, e := locate(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			setLayerName(&d.layers[idx], op.Text)
			rep.Apply("第 %d 层改名成「%s」", idx, op.Text)
			touched = true

		case spi.OpSetOpacity:
			idx, e := locate(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			v := op.Value
			if v < 0 || v > 255 {
				rep.Skip(op, "不透明度要在 0..255 之间，收到的是 %d", v)
				continue
			}
			d.layers[idx].opacity = uint8(v)
			rep.Apply("第 %d 层不透明度设为 %d/255", idx, v)
			pixelsChanged, touched = true, true

		case spi.OpSetVisible:
			idx, e := locate(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			if op.Value != 0 {
				d.layers[idx].flags &^= 0x02
				rep.Apply("第 %d 层改为可见", idx)
			} else {
				d.layers[idx].flags |= 0x02
				rep.Apply("第 %d 层改为隐藏", idx)
			}
			pixelsChanged, touched = true, true

		case spi.OpSetBlend:
			idx, e := locate(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			key, ok := blendKeyFor(op.Text)
			if !ok {
				rep.Skip(op, "不认识混合模式 %q", op.Text)
				continue
			}
			d.layers[idx].blendKey = key
			rep.Apply("第 %d 层混合模式设为 %s", idx, op.Text)
			pixelsChanged, touched = true, true

		case spi.OpRemoveLayer:
			idx, e := locate(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			if k := layerKind(&d.layers[idx]); k != spi.KindLayer {
				rep.Skip(op, "第 %d 层是分组或界桩，删掉它会让组结构散架；本档只删普通像素图层", idx)
				continue
			}
			name := layerName(&d.layers[idx])
			d.layers = append(d.layers[:idx:idx], d.layers[idx+1:]...)
			rep.Apply("删掉第 %d 层「%s」", idx, name)
			pixelsChanged, touched = true, true

		case spi.OpReorder:
			idx, e := locate(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			to := op.Value
			if to < 0 || to >= len(d.layers) {
				rep.Skip(op, "目标序号 %d 不在 0..%d 之间（这份文档有 %d 条记录）", to, len(d.layers)-1, len(d.layers))
				continue
			}
			rec := d.layers[idx]
			d.layers = append(d.layers[:idx:idx], d.layers[idx+1:]...)
			rest := append([]layerRecord(nil), d.layers[to:]...)
			d.layers = append(append(d.layers[:to:to], rec), rest...)
			rep.Apply("第 %d 层挪到序号 %d", idx, to)
			pixelsChanged, touched = true, true

		case spi.OpAddLayer:
			rec, name, e := buildAddLayer(d, op)
			if e != nil {
				rep.Skip(op, "%v", e)
				continue
			}
			at := len(d.layers)
			if op.HasIndex && op.Index >= 0 && op.Index <= len(d.layers) {
				at = op.Index
			}
			d.layers = append(d.layers, layerRecord{})
			copy(d.layers[at+1:], d.layers[at:])
			d.layers[at] = rec
			rep.Apply("在序号 %d 插入图层「%s」", at, name)
			pixelsChanged, touched = true, true

		default:
			rep.Skip(op, "不认识的编辑动作 %q", string(op.Kind))
		}
	}
	return pixelsChanged, touched, nil
}

// buildAddLayer 为 OpAddLayer 建一条新记录（像素从 op.Layer.SourceImage 来）。
func buildAddLayer(d *rawDoc, op spi.Op) (layerRecord, string, error) {
	s := op.Layer
	if s.SourceImage == "" {
		return layerRecord{}, "", errors.New("新增图层没有给像素来源")
	}
	cc, err := colorChannelsOf(d.colorMode)
	if err != nil {
		return layerRecord{}, "", err
	}
	comp := uint16(compRLE)
	if req0 := opCompression(op); req0 != 0 {
		comp = uint16(req0)
	}
	img, err := loadImage(s.SourceImage)
	if err != nil {
		return layerRecord{}, "", err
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
	blend := s.BlendMode
	if blend == "" {
		blend = "normal"
	}
	key, ok := blendKeyFor(blend)
	if !ok {
		key = "norm"
	}
	name := s.Name
	if name == "" {
		name = defaultName(filepath.Base(s.SourceImage))
	}
	rect := imageRect(s.X, s.Y, w, h)
	depth := int(d.depth)
	chans, err := channelsFromImage(img, rect, cc, depth, comp)
	if err != nil {
		return layerRecord{}, "", err
	}
	id := uint32(len(d.layers) + 1)
	rec := layerRecord{
		top: int32(rect.Min.Y), left: int32(rect.Min.X),
		bottom: int32(rect.Max.Y), right: int32(rect.Max.X),
		channels: chans, blendKey: key, opacity: opacity,
		clipping: b2u8(s.Clipped), flags: layerFlags(s.Visible),
		blendingRanges: blendingRangesFull(cc),
		legacyNameStr:  name,
		blocks:         []block{unicodeNameBlock(name), layerIDBlock(id)},
	}
	setLayerName(&rec, name)
	if s.MaskPath != "" {
		mi, e := loadImage(s.MaskPath)
		if e != nil {
			return layerRecord{}, "", e
		}
		mrect := rect
		if mb := mi.Bounds(); mb.Dx() != w || mb.Dy() != h {
			mrect = mb
		}
		plane := grayPlane(mi, mrect, depth)
		rec.channels = append(rec.channels, channelData{id: chUserMask, compression: comp, present: true, data: plane})
		sortChannelsLocked(rec.channels)
		rec.maskData = maskRecord20(mrect, 0, 0)
	}
	return rec, name, nil
}

// locate 按序号或名字找图层。序号优先——psd_read 报的就是序号。
func locate(d *rawDoc, op spi.Op) (int, error) {
	if op.HasIndex {
		if op.Index < 0 || op.Index >= len(d.layers) {
			return 0, fmt.Errorf("图层序号 %d 不在 0..%d 之间（这份文档有 %d 条记录）", op.Index, len(d.layers)-1, len(d.layers))
		}
		return op.Index, nil
	}
	if op.Name != "" {
		for i := range d.layers {
			if layerName(&d.layers[i]) == op.Name {
				return i, nil
			}
		}
		return 0, spi.LayerNotFound("名为「" + op.Name + "」的图层")
	}
	return 0, errors.New("这一条动作既没给图层序号也没给图层名")
}

// colorChannelsOf 色彩模式的颜色通道数。本档只写 RGB 与灰度。
func colorChannelsOf(mode uint16) (int, error) {
	switch mode {
	case colorModeRGB:
		return 3, nil
	case colorModeGray:
		return 1, nil
	}
	return 0, spi.UnsupportedMode(colorModeName(mode))
}

// rebuildComposite 按当前图层重算合成图。
//
// 只在能可靠算的时候调用：位深/色彩模式不认识、或者任一层带遮罩/分组混合，
// 都返回错误让调用方改走「标记为旧缓存」那条路——半张对的合成图比没有更糟。
func rebuildComposite(d *rawDoc) ([]byte, error) {
	cc, err := colorChannelsOf(d.colorMode)
	if err != nil {
		return nil, err
	}
	if d.depth != 8 && d.depth != 16 {
		return nil, fmt.Errorf("位深 %d 没有对应的合成路径", d.depth)
	}
	c := newCanvas(int(d.width), int(d.height))
	// 从底到顶：文件里的顺序正是这个方向。分组与界桩不参与混合。
	for i := range d.layers {
		l := &d.layers[i]
		if k := layerKind(l); k != spi.KindLayer {
			return nil, errors.New("这份文档含分组，本档的合成只走平铺的普通图层")
		}
		if len(l.maskData) >= 20 {
			return nil, errors.New("这一层带用户遮罩，本档的合成没建模遮罩对结果的约束")
		}
		img, e := layerImageOf(l, cc, int(d.depth))
		if e != nil {
			return nil, e
		}
		mode, known := blendModeForKey(l.blendKey)
		if !known {
			return nil, fmt.Errorf("混合模式键 %q 不在表里", l.blendKey)
		}
		compositeOnto(c, img, rectOf(l), l.opacity, nil, image.Rect(0, 0, 0, 0), mode)
	}
	matte := true
	alpha := !compAllOpaque(c)
	if !alpha {
		// 全不透明时按规范去掉 alpha 通道，同时把 layer-info 的计数符号翻正。
		d.mergedAlpha = false
	}
	comp := uint16(d.imageCompression)
	if comp != compRaw && comp != compRLE && comp != compZip && comp != compZipPrediction {
		comp = compRLE
	}
	return encodeMerged(c, cc, int(d.depth), d.version, comp, matte)
}

// layerImageOf 从一条记录的通道里取出像素（矩形尺寸）。
func layerImageOf(l *layerRecord, cc, depth int) (image.Image, error) {
	rect := rectOf(l)
	w, h := rect.Dx(), rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("图层矩形是空的")
	}
	lay := planeLayout{planes: 1, width: w, height: h, depth: depth, psb: false}
	planes := make([][]byte, cc+1)
	for c := 0; c <= cc; c++ {
		id := int16(c - 1) // -1 透明，0..cc-1 颜色
		var ch *channelData
		for i := range l.channels {
			if l.channels[i].id == id {
				ch = &l.channels[i]
				break
			}
		}
		if ch == nil || !ch.present || len(ch.data) == 0 {
			// 缺哪枚通道就补该方向的极值：alpha 补不透明，颜色补黑。
			if id == chTransparency {
				planes[c] = fillByte(w*h*(depth/8), 0xFF)
			} else {
				planes[c] = make([]byte, w*h*(depth/8))
			}
			continue
		}
		dec, err := decodeCh(ch, lay)
		if err != nil {
			return nil, err
		}
		planes[c] = dec
	}
	return planesToImage(planes, rect, cc, depth), nil
}

func fillByte(n int, v byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = v
	}
	return b
}

// decodeCh 解一条通道到原生样点（与读侧同口径）。
func decodeCh(ch *channelData, lay planeLayout) ([]byte, error) {
	return decodePlanesForEdit(ch.compression, ch.data, lay)
}

// samePath 两个路径是否指同一处（Windows 上大小写不敏感）。
func samePath(a, b string) bool {
	na, nb := filepath.Clean(a), filepath.Clean(b)
	if strings.EqualFold(na, nb) {
		return true
	}
	aa, ea := filepath.Abs(na)
	bb, eb := filepath.Abs(nb)
	return ea == nil && eb == nil && strings.EqualFold(aa, bb)
}

// writeFileAtomic 原子落盘：先写临时文件再改名。
//
// 覆盖一份用户可能还开着的 PSD 时，中途失败留下半个文件是最糟的结果。
func writeFileAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	f, err := os.CreateTemp(dir, ".psdedit-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // 改名成功后这次是空操作
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func b2u8(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}
