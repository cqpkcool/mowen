package spi

// PDF 正文提取的乱码判据。
//
// 为什么需要这一道：PDF 的字体解码（impl/pdf.go）在字体是 CID/Type3 子集、而解码器没能取到
// ToUnicode 映射时，会把**字形编号当字节原样吐出来**。那种产出「非空」——于是下游所有
// 「空正文才算没内容」的口径都拦不住它，两条后果比空更糟：
//   - 知识库拿它去切块入库，向量库里从此躺着一批检索得到、读不懂的块；
//   - 而且是先送大模型整理成知识点（见 kb.Ingest 里 .pdf 那条分支），模型对着噪声只能编，
//     产出「汉字都对、语义为零」的段落——比空着更难发现，因为它看起来像内容。
//
// 判据：把正文逐字符分成「可读」与「噪声」，看噪声占比。噪声 = 控制字符、U+FFFD，
// 以及落在任何人类可读区间之外的字符；可读 = ASCII 可打印、拉丁字母符号区、CJK 与全角、
// 通用标点与货币符号。
//
// 两个数是拿真实样本标出来的，不是拍的：正常提取的中/英文 PDF 落在 0%–5.7%，
// 而字形编号直吐的那一份是 24.9%。判据刻意不做「CJK 占比」这类语种假设——
// 它必须同时对纯英文文档成立，否则英文 PDF 乱码就成了漏网之鱼。

// MangledNoiseRatio 噪声占比高于此值即判乱码。
const MangledNoiseRatio = 0.15

// MangledMinChars 非空白字符少于此值时不判：样本太小，比例没有意义
// （一份只有 20 个字符的封面页，三枚噪声就是 15%）。
const MangledMinChars = 50

// MangledTextReason 判为乱码时写进台账/警告的那句话。
//
// 必须点名「字体没给映射」而不是笼统说「解析失败」：用户能据此判断该去换一份
// 带文本层的 PDF，还是该去接 OCR；说「解析失败」他会以为文件坏了。
const MangledTextReason = "PDF 字体未提供可用的 ToUnicode 映射，提取出的是字形编号而不是文字（需要 OCR 才能取出正文）"

// TextLooksMangled 判一段提取正文是不是乱码。
//
// 空正文不算乱码：那是另一回事（扫描件/空文档），由调用方各自那条「空」的口径管，
// 混在一起会让「扫不出字」与「扫出了一堆废字」在台账上变成同一句话。
func TextLooksMangled(s string) bool {
	noise, total := mangledTally(s)
	if total < MangledMinChars {
		return false
	}
	return float64(noise)/float64(total) > MangledNoiseRatio
}

// mangledTally 数出噪声与非空白字符总数；供判据与测试共用同一个口径。
func mangledTally(s string) (noise, total int) {
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == '\v' || r == '\f' {
			continue
		}
		total++
		if !isReadableRune(r) {
			noise++
		}
	}
	return noise, total
}

// isReadableRune 一枚字符是否落在人类可读区间。
//
// 区间逐个写开而不是拿「非控制字符」去反推：反推会把私有区与未分配码位也算成可读，
// 而那正是「字形编号直吐」最容易落进去的地方（编号不是文字，但它确实不是控制字符）。
func isReadableRune(r rune) bool {
	switch {
	case r >= 0x20 && r < 0x7f: // ASCII 可打印
		return true
	case r >= 0xa0 && r <= 0xff: // 拉丁字母符号区（é Ê § ° × ©…）
		return true
	case r >= 0x2000 && r <= 0x206f: // 通用标点
		return true
	case r >= 0x2070 && r <= 0x209f: // 上标下标
		return true
	case r >= 0x20a0 && r <= 0x20bf: // 货币符号
		return true
	case r >= 0x3000 && r <= 0x303f: // CJK 标点
		return true
	case r >= 0x3400 && r <= 0x4dbf: // CJK 扩展 A
		return true
	case r >= 0x4e00 && r <= 0x9fff: // CJK 基本区
		return true
	case r >= 0xf900 && r <= 0xfaff: // CJK 兼容表意文字
		return true
	case r >= 0xff00 && r <= 0xffef: // 全角/半角形式
		return true
	}
	return false
}
