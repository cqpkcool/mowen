package kb

// 媒体入库链路的测试。
//
// 这里**不**加载真权重（那部分由 gemma 包的 golden 对拍守着），而是用假嵌入器
// 把「扫描 → 分块 → 嵌入 → 写点 → 记账」这条链接起来：真权重测的是「向量对不对」，
// 这里测的是「一份媒体到底有没有进库、进成几块、账记成了什么」——
// 后者的失效形态是界面上「上传成功、库里 0 条」，而它从来不报错。

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// TestMediaExtsAreAllClassified 白名单里每一枚媒体扩展名都能被判出模态。
//
// 清单与判据表是两处字面量（MediaExts 与 mediaKindByExt），最容易的错是加进清单忘了归类——
// 症状是那枚文件被当**文本**去解析，日志里一句「文档解析失败」，谁也想不到是归类漏了。
func TestMediaExtsAreAllClassified(t *testing.T) {
	for _, ext := range MediaExts {
		if MediaKindOf(ext) == "" {
			t.Errorf("扩展名 %s 在 MediaExts 里，但 MediaKindOf 判不出模态", ext)
		}
	}
	for _, tc := range []struct {
		ext  string
		want MediaKind
	}{
		{".png", MediaKindImage}, {".mp3", MediaKindAudio}, {".mp4", MediaKindVideo},
		{".md", ""}, {".pdf", ""}, {"", ""},
	} {
		if got := MediaKindOf(tc.ext); got != tc.want {
			t.Errorf("MediaKindOf(%q) = %q，期望 %q", tc.ext, got, tc.want)
		}
	}
}

func TestMediaInputValidate(t *testing.T) {
	ok := MediaInput{Kind: MediaKindImage, Image: []byte{1}}
	if err := ok.Validate(); err != nil {
		t.Errorf("合法图片输入被拒: %v", err)
	}
	// 混着给必须报错：一次嵌两种媒体会让召回说不清命中的是哪一路。
	mixed := MediaInput{Kind: MediaKindImage, Image: []byte{1}, Audio: []float32{0.1}}
	if err := mixed.Validate(); err == nil {
		t.Error("图片+音频混在一起没有报错")
	}
	empty := MediaInput{Kind: MediaKindAudio}
	if err := empty.Validate(); err == nil {
		t.Error("空音频输入没有报错")
	}
	unknown := MediaInput{Kind: "pdf"}
	if err := unknown.Validate(); err == nil {
		t.Error("未知模态没有报错")
	}
}

// writePNG 造一张真 PNG（不造假字节）：媒体那条链的入口判据是扩展名与字节，
// 拿一串随机字节也能跑通入库，但它掩盖「解码器不认这个文件」那一类真错。
func writePNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 48, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 48; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 5), G: uint8(y * 7), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestIngestImageBecomesOnePoint 一张图入库 = 一篇文档 + 一块向量，payload 带着模态标记。
func TestIngestImageBecomesOnePoint(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, dir, "cat.png")
	cfg := ingestConfig()
	svc, emb, st, _ := newIngestService(t, cfg)

	_, res, err := svc.Ingest(context.Background(), "w1", "kb", dir)
	if err != nil {
		t.Fatalf("入库失败: %v", err)
	}
	if res.Scanned != 1 || res.Added != 1 || res.Chunks != 1 {
		t.Fatalf("一本图库入库账面不对：%+v（期望 Scanned=1 Added=1 Chunks=1）", res)
	}
	if len(emb.mediaCalls) != 1 || emb.mediaCalls[0] != MediaKindImage {
		t.Errorf("媒体嵌入被调用了 %v，期望恰好一次 image", emb.mediaCalls)
	}
	pts := st.allPoints()
	if len(pts) != 1 {
		t.Fatalf("向量库里 %d 块，期望 1", len(pts))
	}
	p := pts[0].Payload
	if p.Media != "image" {
		t.Errorf("payload.Media = %q，期望 image", p.Media)
	}
	if got, want := p.Text, "[图片] cat.png"; got != want {
		t.Errorf("payload.Text = %q，期望 %q（检索结果里那一格要能看出这是张图）", got, want)
	}
	if p.ChunkIdx != 0 {
		t.Errorf("图片块的 ChunkIdx = %d，期望 0（图片恒一块）", p.ChunkIdx)
	}
}

// TestIngestMediaSkippedNotFailedWhenNoEncoder 没装编码器时媒体记 skipped，**不**记 failed。
//
// 这条是本轮最要紧的一档：把「本机没这能力」记成失败会把整库状态打成 error，
// 而文本那一半其实一篇都没错——用户看见红色只会以为知识库坏了。
func TestIngestMediaSkippedNotFailedWhenNoEncoder(t *testing.T) {
	dir := t.TempDir()
	writePNG(t, dir, "cat.png")
	writeFile(t, dir, "note.md", "# 一段正文用于确认文本那一半照常入库")
	cfg := ingestConfig()
	svc, emb, st, meta := newIngestService(t, cfg)
	emb.mediaAvail = false

	base, res, err := svc.Ingest(context.Background(), "w1", "kb", dir)
	if err != nil {
		t.Fatalf("入库失败: %v", err)
	}
	if res.Failed != 0 {
		t.Errorf("没装编码器时 Failed = %d，期望 0：能力缺失不是文件坏了", res.Failed)
	}
	if res.Skipped != 1 {
		t.Errorf("Skipped = %d，期望 1（那一枚图片）", res.Skipped)
	}
	if res.Added != 1 {
		t.Errorf("Added = %d，期望 1（那一篇 md 要照常入库）", res.Added)
	}
	if base.Status != BaseStatusReady {
		t.Errorf("整库状态 = %q，期望 ready（文本那一半没出错，不该被媒体拖成 error）", base.Status)
	}
	if len(st.allPoints()) == 0 {
		t.Error("文本那一半一块都没进库")
	}
	docs, err := meta.ListDocs(context.Background(), res.KBID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if filepath.Base(d.SourcePath) == "cat.png" && d.LastError == "" {
			t.Error("被跳过的图片没写原因：用户看见「跳过」却不知道为什么")
		}
	}
}

// TestUploadLimitUsesMediaTierForMedia 上传校验对媒体走另一档大小上限。
func TestUploadLimitUsesMediaTierForMedia(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxFileBytes = 1024
	cfg.MaxMediaBytes = 1 << 20
	svc := NewService(cfg, nil)
	if got := svc.uploadLimitFor(".md"); got != 1024 {
		t.Errorf("文本上限 = %d，期望 1024", got)
	}
	if got := svc.uploadLimitFor(".mp4"); got != 1<<20 {
		t.Errorf("媒体上限 = %d，期望 %d（拿文本那档卡视频＝视频永远传不进来）", got, 1<<20)
	}
	if got := limitKeyOf(".mp4"); got != "ai.kb.maxMediaBytes" {
		t.Errorf("超限文案点名的键 = %q，期望 ai.kb.maxMediaBytes（指错键＝改了不生效）", got)
	}
}

func TestSplitAudioChunks(t *testing.T) {
	// 45 秒 = 1.5 段 → 两段（30s + 15s），时间范围必须落在秒上。
	pcm := make([]float32, 45*mediaSampleRate)
	got := splitAudioChunks(MediaKindAudio, pcm)
	if len(got) != 2 {
		t.Fatalf("45 秒切成 %d 段，期望 2", len(got))
	}
	if got[0].Start != 0 || got[0].End != 30 {
		t.Errorf("第一段 = %d-%d，期望 0-30", got[0].Start, got[0].End)
	}
	if got[1].Start != 30 || got[1].End != 45 {
		t.Errorf("第二段 = %d-%d，期望 30-45", got[1].Start, got[1].End)
	}
	if len(got[0].Input.Audio) != 30*mediaSampleRate {
		t.Errorf("第一段采样数 = %d，期望 %d", len(got[0].Input.Audio), 30*mediaSampleRate)
	}
	// 段上限：10 分钟的音频不能切出无限段（那会把整轮入库顶到超时）。
	long := make([]float32, 60*60*mediaSampleRate)
	if n := len(splitAudioChunks(MediaKindAudio, long)); n != mediaMaxSegments {
		t.Errorf("一小时音频切成 %d 段，期望被 mediaMaxSegments=%d 截住", n, mediaMaxSegments)
	}
}

func TestSplitFrameChunks(t *testing.T) {
	frames := make([][]byte, 20)
	got := splitFrameChunks(MediaKindVideo, frames)
	if len(got) != 3 {
		t.Fatalf("20 帧切成 %d 段，期望 3（每段 %d 帧）", len(got), mediaSegmentFrames)
	}
	if len(got[0].Input.Frames) != mediaSegmentFrames {
		t.Errorf("第一段帧数 = %d，期望 %d", len(got[0].Input.Frames), mediaSegmentFrames)
	}
	if got[1].Start != mediaSegmentFrames/mediaFrameRate {
		t.Errorf("第二段 Start = %d，期望 %d（抽帧率 %d 时帧号即秒数）",
			got[1].Start, mediaSegmentFrames/mediaFrameRate, mediaFrameRate)
	}
}

// TestMediaChunkLabel 检索结果那一格写什么。
func TestMediaChunkLabel(t *testing.T) {
	if got := MediaChunkLabel(MediaKindImage, "a.png", 0, 0); got != "[图片] a.png" {
		t.Errorf("图片标签 = %q", got)
	}
	if got := MediaChunkLabel(MediaKindAudio, "a.mp3", 0, 30); got != "[音频] a.mp3 00:00-00:30" {
		t.Errorf("音频标签 = %q", got)
	}
	if got := MediaChunkLabel(MediaKindVideo, "a.mp4", 90, 120); got != "[视频] a.mp4 01:30-02:00" {
		t.Errorf("视频标签 = %q（时间范围要能让人直接跳过去）", got)
	}
}

// TestDecodeWAV16kMono 无 ffmpeg 时的 wav 兜底：只认 16k/单声道/16bit 那一档。
func TestDecodeWAV16kMono(t *testing.T) {
	good := buildWAV16k(t, []int16{0, 16384, -32768})
	pcm, err := DecodeWAV16kMono(good)
	if err != nil {
		t.Fatalf("16k 单声道 wav 解不出来: %v", err)
	}
	if len(pcm) != 3 {
		t.Fatalf("解出 %d 个采样点，期望 3", len(pcm))
	}
	if pcm[1] < 0.49 || pcm[1] > 0.51 {
		t.Errorf("16384 归一化后 = %v，期望 ≈0.5", pcm[1])
	}
	// 44.1k 的 wav 必须明确拒绝：拿它喂 mel 不报错、只是整条频谱错位。
	bad := buildWAV(t, 44100, 1, []int16{1, 2, 3})
	if _, err := DecodeWAV16kMono(bad); err == nil {
		t.Error("44.1k 的 wav 被接受了（缺 ffmpeg 时没有重采样器，这会产出一条错的向量）")
	}
}

// buildWAV16k / buildWAV 造一枚最小 wav。
func buildWAV16k(t *testing.T, samples []int16) []byte { return buildWAV(t, 16000, 1, samples) }

func buildWAV(t *testing.T, rate, channels int, samples []int16) []byte {
	t.Helper()
	var b bytes.Buffer
	data := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(data[i*2:], uint16(s))
	}
	b.WriteString("RIFF")
	put32(&b, uint32(36+len(data)))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	put32(&b, 16)
	put16(&b, 1) // PCM
	put16(&b, uint16(channels))
	put32(&b, uint32(rate))
	put32(&b, uint32(rate*channels*2))
	put16(&b, uint16(channels*2))
	put16(&b, 16)
	b.WriteString("data")
	put32(&b, uint32(len(data)))
	b.Write(data)
	return b.Bytes()
}

func put32(b *bytes.Buffer, v uint32) {
	var t [4]byte
	binary.LittleEndian.PutUint32(t[:], v)
	b.Write(t[:])
}
func put16(b *bytes.Buffer, v uint16) {
	var t [2]byte
	binary.LittleEndian.PutUint16(t[:], v)
	b.Write(t[:])
}
