// 保真写回：把一份读入的 rawDoc（改过图层之后）重新排成字节流。
//
// 与 psdDocument 的差别只有一处：颜色模式数据、图像资源段、合成图这三段
// 都是原样搬运，只有图层与遮罩段是重新排的——因为只有它被编辑动过。
package impl

// toBytes 写回整份文件。
func (d *rawDoc) toBytes(hasRealMerged bool) ([]byte, error) {
	w := &writer{}
	// header。
	w.put([]byte(psdSignature))
	w.u16(d.version)
	w.put(make([]byte, 6))
	w.u16(d.channels)
	w.u32(d.height)
	w.u32(d.width)
	w.u16(d.depth)
	w.u16(d.colorMode)
	// 颜色模式段：长度恒 4 字节，载荷原样。
	if err := w.putLen(uint64(len(d.colorModeData)), false); err != nil {
		return nil, err
	}
	w.put(d.colorModeData)
	// 资源段：整段原始字节，长度恒 4 字节。
	if err := w.putLen(uint64(len(d.resourcesBytes)), false); err != nil {
		return nil, err
	}
	w.put(d.resourcesBytes)

	if err := d.writeLayerAndMask(w); err != nil {
		return nil, err
	}
	// 合成图：u16 压缩码 + 数据到文件尾。
	w.u16(d.imageCompression)
	w.put(d.imageData)
	_ = hasRealMerged
	return w.buf.Bytes(), nil
}

// writeLayerAndMask 图层与遮罩段。
func (d *rawDoc) writeLayerAndMask(w *writer) error {
	psb := d.version == versionPSB
	at := w.beginLen(psb)
	if len(d.layers) > 0 {
		liAt := w.beginLen(psb)
		body := &writer{}
		if err := writeLayerInfo(d.layers, d.version, d.mergedAlpha, body); err != nil {
			return err
		}
		w.put(body.buf.Bytes())
		if err := w.endLen(liAt, psb); err != nil {
			return err
		}
		// 全局图层蒙版：长度恒 4 字节 + 原样载荷。
		if err := w.putLen(uint64(len(d.globalLayerMask)), false); err != nil {
			return err
		}
		w.put(d.globalLayerMask)
	}
	// 全局标注块：先把承载图层信息那个块按改后的内容重建，其余原样。
	for _, b := range d.globalBlocks {
		if err := b.write(w, psb, 4); err != nil {
			return err
		}
	}
	if d.layersInGlobalBlock && len(d.layers) > 0 {
		body := &writer{}
		if err := writeLayerInfo(d.layers, d.version, d.mergedAlpha, body); err != nil {
			return err
		}
		if err := newBlock(d.layerBlockKey, body.buf.Bytes()).write(w, psb, 4); err != nil {
			return err
		}
	}
	return w.endLen(at, psb)
}

// setMergedFlag 改写资源 1057 的 has-real-merged-data 位。
func (d *rawDoc) setMergedFlag(hasReal bool) {
	if d.hasMergedResource {
		d.resourcesBytes = replaceVersionInfo(d.resourcesBytes, hasReal)
		return
	}
	// 原来没有 1057（比如某些精简工具写出的文件）：补一枚。
	d.resourcesBytes = setResource(d.resourcesBytes, versionInfoResource(hasReal))
	d.hasMergedResource = true
}

// layerCountFor 报告里报的图层条数：界桩与组记录都算进去（它们确实是文件里的记录）。
func (d *rawDoc) layerCountFor() int { return len(d.layers) }
