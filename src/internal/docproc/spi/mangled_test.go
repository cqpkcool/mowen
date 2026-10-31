package spi

import (
	"strings"
	"testing"
)

// garbledExcerpt 真实乱码样本的一段：来自一份中文简历 PDF 的第 1 页，
// 字体是 Type3 子集、ToUnicode 没被取到，于是字形编号被当字节原样吐了出来。
//
// 留它当回归夹具的理由：判据的阈值是照这一类样本标出来的（实测噪声 24.9%，
// 而正常提取的中文/英文 PDF 在 0%–5.7%）。样本换了形状而判据没跟着调时这条会先红。
const garbledExcerpt = "\n\n§\x9e\nP$\x16\x11\nP$7·\n\x94C+BWB7YY\nbQ uÊ/=¿Ò~Y¨ÉN\n" +
	"\x01 \x18Ã\x12\x12\x84X\n\nP1·Ü\x10·¨\n\"Õw·\n{\nqÅ6\x90\n\x84\x15s\x1a\n" +
	"{6wP(ðR\n¹·\x16×\x15\x18Å÷\x03\x99¹W\"oy>PW\"oh>P:\x03o·\x8f¦ Ä®P(\x99Ô·Òª6wb®ÏÂ\"]w\n" +
	"7·z1 Úu°\x1c?P·§>+\x80d>·m\x1a:cÒrÎe\x1fïý>P:\x03od·CcEÒP\x14\x11\x06C\x15\x11\x06ÒP(7·$zvÓ{\n" +
	"§>Ê¹P(\x87·ïDD¢`\x13_Ó\x1a\x12XÏ6wú\x8cú\x07\x9fMÝbÒùM·Ñ%{\x04>P:\x03oËÍïý·bG>Px$y\x13T\n" +
	"whwM\x9a\x11\x8aÓ1\x86"

// TestTextLooksMangledCatchesGlyphIDPassthrough 判「真乱码判得出来」这一半。
func TestTextLooksMangledCatchesGlyphIDPassthrough(t *testing.T) {
	if !TextLooksMangled(garbledExcerpt) {
		noise, total := mangledTally(garbledExcerpt)
		t.Fatalf("真实乱码样本没被判出来：噪声 %d / 非空白 %d（占比 %.1f%%，阈值 %.0f%%）",
			noise, total, float64(noise)/float64(total)*100, MangledNoiseRatio*100)
	}
}

// TestTextLooksMangledPassesRealText 判「正常正文不误杀」这一半——误杀的代价是整篇文档静默不入库。
//
// 三种语言都列上：判据刻意不做语种假设，中文过得去而英文被误杀同样是 bug。
func TestTextLooksMangledPassesRealText(t *testing.T) {
	cases := map[string]string{
		"中文": "这是一份正常的中文文档正文，讲的是环境搭建的准备工作与环境检查。" +
			"操作系统要求 Microsoft Windows 7/8/10（32 位或 64 位），内存最低 3 GB。",
		"英文": "This is a normal English document. It describes the installation steps, " +
			"the system requirements, and how to verify that everything works as expected.",
		"带重音字母的法文": "Le café est très chaud. Voilà une naïve résumé de la situation, " +
			"avec des caractères accentués : é à ç ü ï œ.",
		"含全角与货币": "价格：￥1,280.00（含税）。折扣 −15%，仅限本月。注：※ 标记项为必填。",
	}
	for name, s := range cases {
		if TextLooksMangled(s) {
			noise, total := mangledTally(s)
			t.Errorf("%s 被误判成乱码：噪声 %d / 非空白 %d（占比 %.1f%%）",
				name, noise, total, float64(noise)/float64(total)*100)
		}
	}
}

// TestTextLooksMangledIgnoresTinySamples 样本太小时不判：20 个字符里 3 枚噪声就是 15%，
// 那不是乱码，只是样本不够。误判会让一页封面直接整篇不入库。
func TestTextLooksMangledIgnoresTinySamples(t *testing.T) {
	short := strings.Repeat("a", MangledMinChars-1) + "\x01\x02\x03"
	if TextLooksMangled(short) {
		t.Errorf("少于 %d 个非空白字符时不该判乱码（实为 %d）", MangledMinChars, MangledMinChars+2)
	}
	if TextLooksMangled("") {
		t.Error("空正文不算乱码：那是「没有正文」另一回事，由调用方那条空的口径管")
	}
}

// TestMangledTallyCountsOnlyNonSpace 口径本身：空白不进分母，否则排版松散的文档
// 会因为换行多而被冲淡噪声占比。
func TestMangledTallyCountsOnlyNonSpace(t *testing.T) {
	// "ab\x01\n\n\t cd" 的非空白字符是 a b \x01 c d 五枚（\n \n \t 与那枚空格都不进分母）
	noise, total := mangledTally("ab\x01\n\n\t cd")
	if total != 5 {
		t.Errorf("非空白字符数 = %d，期望 5（空白不该进分母）", total)
	}
	if noise != 1 {
		t.Errorf("噪声数 = %d，期望 1", noise)
	}
}
