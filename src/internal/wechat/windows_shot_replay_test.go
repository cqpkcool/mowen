//go:build windows

package wechat

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"
)

// TestShotReplayOffline 离线回放：拿一张落盘的真机整窗截图，跑完整生产链路
// （裁剪聊天区 → 放大+自适应二值化 → OCR → 气泡归属 → 挑客户消息），打印每一步。
//
// 「回复词不达意」这类问题几乎都是几何/归属错，而不是模型错 —— 真机复现一次代价很高，
// 把截图存下来就能随时离线回归。用法（截图用 MOWEN_WECHAT_SHOT_DIR 配合真机探针落盘，
// 或任意截图工具抓整窗）：
//
//	cd src && MOWEN_WECHAT_SHOT_FILE=<整窗.png> go test -run TestShotReplayOffline -v -count=1 ./internal/wechat/
//
// 2026-09-30 用它定位到两件事：会话列表一旦被裁进聊天区，选中项会变成 "肖永生"、"那在干什么？"
// 这类会话预览（＝线上「词不达意」）；以及非整数缩放下 1px 分隔缝会变成 2px 淡带（见 chatLineMinDrop）。
func TestShotReplayOffline(t *testing.T) {
	path := os.Getenv("MOWEN_WECHAT_SHOT_FILE")
	if path == "" {
		t.Skip("需要整窗截图：设 MOWEN_WECHAT_SHOT_FILE=<png 路径>")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开截图失败: %v", err)
	}
	defer f.Close()
	full, err := png.Decode(f)
	if err != nil {
		t.Fatalf("解码 PNG 失败: %v", err)
	}
	fmt.Printf("整窗截图 %v\n", full.Bounds().Size())

	mean, spread := rowLumaProfile(full)
	top, bottom, _ := detectChatAreaLines(full)
	fmt.Printf("检测到的分隔缝: 标题栏下沿 y=%d, 输入框上沿 y=%d\n", top, bottom)
	showRow(mean, spread, top)
	showRow(mean, spread, bottom)
	dumpDividerCandidates(mean, spread, chatHeaderSearchLo, chatHeaderSearchHi, "标题栏下沿")
	dumpDividerCandidates(mean, spread, chatInputSearchLo, chatInputSearchHi, "输入框上沿")

	chat := cropChatArea(full)
	if chat.Bounds().Empty() {
		t.Fatalf("裁剪聊天区为空")
	}
	fmt.Printf("聊天区裁剪 %v (占整窗宽 %.3f / 高 %.3f)\n",
		chat.Bounds().Size(),
		float64(chat.Bounds().Dx())/float64(full.Bounds().Dx()),
		float64(chat.Bounds().Dy())/float64(full.Bounds().Dy()))
	if dir := os.Getenv("MOWEN_WECHAT_SHOT_DIR"); dir != "" {
		dumpPNG(dir, "replay-chat.png", chat)
	}

	c := NewWindowsCompanion(Config{Mode: "windows", AutoSend: true})
	run := func(name string, img image.Image) {
		lines, err := c.ocrLines(adaptiveBinarizeGray(asRGBA(img), ocrUpscale, ocrAdaptiveWindow, ocrAdaptiveC))
		if err != nil {
			fmt.Printf("   [%s] OCR 失败: %v\n", name, err)
			return
		}
		markBubbleOwner(lines, img)
		for i, l := range lines {
			mark := "  "
			switch {
			case l.Ours:
				mark = "我方"
			case l.Left < incomingLeftRatio && !isNoiseLine(l.Text):
				mark = "对方"
			}
			fmt.Printf("   [%s] [%s] #%02d L=%.3f T=%.3f R=%.3f %q\n", name, mark, i, l.Left, l.Top, l.Right, l.Text)
		}
		text, pos := pickCustomerMessage(lines)
		fmt.Printf("   [%s] → 选中客户消息 = %q (top=%.3f)\n", name, text, pos)
	}
	run("缝几何", chat)

	// A/B 对照：同一张图走「纯比例」旧几何。裁剪范围一变 OCR 的行切分就会变（行数不代表对错，
	// 最终「选中哪条」才算），这里主要是为了暴露「丢内容」和「把会话列表读进来」两类回归。
	fb := full.Bounds()
	oldCrop := cropImage(full, image.Rect(
		fb.Min.X+int(float64(fb.Dx())*chatAreaLeftRatio),
		fb.Min.Y+int(float64(fb.Dy())*chatAreaTopRatio),
		fb.Max.X,
		fb.Min.Y+int(float64(fb.Dy())*chatAreaBottomRatio)))
	run("旧比例", oldCrop)
}

func showRow(mean, spread []float64, y int) {
	if y < 1 || y >= len(mean)-1 {
		return
	}
	fmt.Printf("    采纳行 y=%d luma=%.0f spread=%.0f 上邻=%.0f 下邻=%.0f\n",
		y, mean[y], spread[y], mean[y-1], mean[y+1])
}

// dumpDividerCandidates 打印某个搜索区间里「浅灰且整行同色」的候选行，
// 便于回答「为什么这条缝没被找到」：要么亮度不在区间、要么行内有文字、要么两侧背景不比它亮。
func dumpDividerCandidates(mean, spread []float64, loRatio, hiRatio float64, what string) {
	if mean == nil {
		return
	}
	h := len(mean)
	lo := maxInt(1, int(float64(h)*loRatio))
	hi := minInt(h-1, int(float64(h)*hiRatio))
	var cands []string
	for i := lo; i < hi; i++ {
		l, s := mean[i], spread[i]
		if l < chatLineMinLuma || l > chatLineMaxLuma || s > chatLineMaxSpread {
			continue
		}
		drop := seamBackdrop(mean, i) - l
		verdict := "采纳"
		if drop < float64(chatLineMinDrop) {
			verdict = "弃(两侧背景不比它亮)"
		}
		cands = append(cands, fmt.Sprintf("y=%d luma=%.0f spread=%.0f 背景差=%.0f→%s", i, l, s, drop, verdict))
	}
	fmt.Printf("  [%s] 行区间 %d..%d 候选 %d 条：%v\n", what, lo, hi, len(cands), cands)
}
