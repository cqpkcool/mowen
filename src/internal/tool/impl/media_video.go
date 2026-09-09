package impl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

var (
	videoInExts  = []string{"mp4", "mkv", "webm", "avi", "mov", "flv", "wmv", "m4v"}
	videoOutExts = []string{"mp4", "mkv", "webm", "avi", "mov", "m4v"}
	audioOutExts = []string{"mp3", "wav", "m4a", "flac"}
)

// ─────────────────────────────────────────────────────────── video_compress

type videoCompressTool struct{ *services.BaseTool }

// NewVideoCompressTool 压缩视频（libx264 重编码）。
func NewVideoCompressTool() *videoCompressTool {
	return &videoCompressTool{BaseTool: services.NewBaseTool("video_compress",
		"压缩视频：libx264 重编码。quality 可选 low/medium/high（默认 medium）。输入 input_path，输出 output_path（视频格式）。",
		false, "media_video",
		services.Schema(services.Obj(
			"input_path", services.Str("输入视频路径"),
			"output_path", services.Str("输出视频路径"),
			"quality", services.Str("压缩质量：low / medium / high，默认 medium"),
		), "input_path", "output_path"))}
}

func (t *videoCompressTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), videoOutExts)
	if err != nil {
		return err.Error(), nil
	}
	ff, _, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	q := strings.ToLower(strings.TrimSpace(args.Str("quality")))
	var vbr, abr string
	switch q {
	case "low":
		vbr, abr = "1M", "64k"
	case "high":
		vbr, abr = "4M", "128k"
	default:
		vbr, abr = "2M", "96k"
	}
	_, _, e2 := runCmd(ff, "-hide_banner", "-i", inAbs,
		"-c:v", "libx264", "-b:v", vbr, "-c:a", "aac", "-b:a", abr, "-y", outAbs)
	if e2 != nil {
		return e2.Error(), nil
	}
	sb, sa := fileSize(inAbs), fileSize(outAbs)
	return jsonResult(map[string]any{
		"output":      outRel,
		"quality":     q,
		"size_before": sb,
		"size_after":  sa,
		"saved_bytes": sb - sa,
	}), nil
}

// ─────────────────────────────────────────────────────────── video_extract_audio

type videoExtractAudioTool struct{ *services.BaseTool }

// NewVideoExtractAudioTool 从视频/音频提取音轨。
func NewVideoExtractAudioTool() *videoExtractAudioTool {
	return &videoExtractAudioTool{BaseTool: services.NewBaseTool("video_extract_audio",
		"从视频（或音频）提取音轨。format 可选 mp3（默认）/ wav。输入 input_path，输出 output_path。",
		false, "media_video",
		services.Schema(services.Obj(
			"input_path", services.Str("输入视频/音频路径"),
			"output_path", services.Str("输出音频路径（mp3/wav）"),
			"format", services.Str("音频格式：mp3 / wav，默认 mp3"),
		), "input_path", "output_path"))}
}

func (t *videoExtractAudioTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), audioOutExts)
	if err != nil {
		return err.Error(), nil
	}
	ff, _, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	fmt2 := strings.ToLower(strings.TrimSpace(args.Str("format")))
	if fmt2 == "" {
		fmt2 = "mp3"
	}
	args2 := []string{"-hide_banner", "-i", inAbs, "-vn"}
	switch fmt2 {
	case "wav":
		args2 = append(args2, "-acodec", "pcm_s16le", "-ar", "44100", "-ac", "2")
	default:
		args2 = append(args2, "-acodec", "libmp3lame", "-ab", "192k")
	}
	args2 = append(args2, "-y", outAbs)
	if _, _, e2 := runCmd(ff, args2...); e2 != nil {
		return e2.Error(), nil
	}
	return jsonResult(map[string]any{"output": outRel, "format": fmt2, "size_after": fileSize(outAbs)}), nil
}

// ─────────────────────────────────────────────────────────── video_extract_frames

type videoExtractFramesTool struct{ *services.BaseTool }

// NewVideoExtractFramesTool 按间隔抽帧为图片序列。
func NewVideoExtractFramesTool() *videoExtractFramesTool {
	return &videoExtractFramesTool{BaseTool: services.NewBaseTool("video_extract_frames",
		"从视频按固定间隔抽帧，输出为图片序列 frame_0001.jpg。输入 input_path，输出目录 output_dir，可选 interval_secs（默认 1）。",
		false, "media_video",
		services.Schema(services.Obj(
			"input_path", services.Str("输入视频路径"),
			"output_dir", services.Str("输出目录（帧图片）"),
			"interval_secs", services.Num("抽帧间隔秒数，默认 1（范围 0.001-3600）"),
		), "input_path", "output_dir"))}
}

func (t *videoExtractFramesTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_dir"), nil)
	if err != nil {
		return err.Error(), nil
	}
	if e := os.MkdirAll(outAbs, 0o755); e != nil {
		return fmt.Sprintf("创建输出目录失败：%s", e), nil
	}
	ff, _, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	interval := args.Float("interval_secs")
	if interval <= 0 || interval > 3600 {
		interval = 1.0
	}
	vf := fmt.Sprintf("fps=1/%s", strconv.FormatFloat(interval, 'f', -1, 64))
	pattern := filepath.Join(outAbs, "frame_%04d.jpg")
	if _, _, e2 := runCmd(ff, "-hide_banner", "-i", inAbs, "-vf", vf, "-q:v", "2", "-y", pattern); e2 != nil {
		return e2.Error(), nil
	}
	n := countFiles(outAbs)
	return jsonResult(map[string]any{
		"output_dir":    outRel,
		"frames":        n,
		"interval_secs": interval,
	}), nil
}

func countFiles(dir string) int {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return 0
	}
	n := 0
	for _, en := range entries {
		if !en.IsDir() {
			n++
		}
	}
	return n
}

// ─────────────────────────────────────────────────────────── video_info

type videoInfoTool struct{ *services.BaseTool }

// NewVideoInfoTool 获取视频信息（ffprobe）。
func NewVideoInfoTool() *videoInfoTool {
	return &videoInfoTool{BaseTool: services.NewBaseTool("video_info",
		"获取视频信息：时长、编码、分辨率、音轨编码。输入 path。",
		true, "media_video",
		services.Schema(services.Obj(
			"path", services.Str("视频文件路径"),
		), "path"))}
}

type ffprobeOut struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func (t *videoInfoTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return err.Error(), nil
	}
	_, fp, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	stdout, _, e2 := runCmd(fp, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", inAbs)
	if e2 != nil {
		return e2.Error(), nil
	}
	var p ffprobeOut
	if e := json.Unmarshal([]byte(stdout), &p); e != nil {
		return fmt.Sprintf("解析 ffprobe 输出失败：%s", e), nil
	}
	var vCodec, aCodec any = nil, nil
	var w, h any = nil, nil
	for _, s := range p.Streams {
		switch s.CodecType {
		case "video":
			vCodec, w, h = s.CodecName, s.Width, s.Height
		case "audio":
			aCodec = s.CodecName
		}
	}
	return jsonResult(map[string]any{
		"path":           inRel,
		"duration_seconds": p.Format.Duration,
		"video_codec":    vCodec,
		"audio_codec":    aCodec,
		"width":          w,
		"height":         h,
		"size_bytes":     fileSize(inAbs),
	}), nil
}

// ─────────────────────────────────────────────────────────── video_to_gif

type videoToGifTool struct{ *services.BaseTool }

// NewVideoToGifTool 视频转 GIF（palettegen 两段式，色彩更准）。
func NewVideoToGifTool() *videoToGifTool {
	return &videoToGifTool{BaseTool: services.NewBaseTool("video_to_gif",
		"将视频转为 GIF（palettegen 调色板两段式，色彩保留更好）。输入 input_path，输出 output_path（.gif），可选 fps（1-30，默认 10）、scale（输出宽度，16-2000，默认 480）。",
		false, "media_video",
		services.Schema(services.Obj(
			"input_path", services.Str("输入视频路径"),
			"output_path", services.Str("输出 GIF 路径（.gif）"),
			"fps", services.Num("帧率 1-30，默认 10"),
			"scale", services.Num("输出宽度 16-2000，默认 480（高度等比）"),
		), "input_path", "output_path"))}
}

func (t *videoToGifTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), []string{"gif"})
	if err != nil {
		return err.Error(), nil
	}
	ff, _, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	fps := args.Float("fps")
	if fps <= 0 {
		fps = 10
	}
	if fps < 1 {
		fps = 1
	}
	if fps > 30 {
		fps = 30
	}
	scale := args.Int("scale")
	if scale <= 0 {
		scale = 480
	}
	if scale < 16 {
		scale = 16
	}
	if scale > 2000 {
		scale = 2000
	}
	vf := fmt.Sprintf("fps=%s,scale=%d:-1:flags=lanczos", strconv.FormatFloat(fps, 'f', -1, 64), scale)
	palette := strings.TrimSuffix(outAbs, filepath.Ext(outAbs)) + ".palette.png"
	if _, _, e2 := runCmd(ff, "-hide_banner", "-i", inAbs, "-vf", vf+",palettegen", "-y", palette); e2 != nil {
		return e2.Error(), nil
	}
	defer os.Remove(palette)
	if _, _, e3 := runCmd(ff, "-hide_banner", "-i", inAbs, "-i", palette, "-lavfi", vf+"[x];[x][1:v]paletteuse", "-y", outAbs); e3 != nil {
		return e3.Error(), nil
	}
	sb, sa := fileSize(inAbs), fileSize(outAbs)
	return jsonResult(map[string]any{
		"output":      outRel,
		"size_before": sb,
		"size_after":  sa,
		"fps":         fps,
		"scale":       scale,
	}), nil
}

// ─────────────────────────────────────────────────────────── video_cut

type videoCutTool struct{ *services.BaseTool }

// NewVideoCutTool 截取视频片段（流复制，不重编码）。
func NewVideoCutTool() *videoCutTool {
	return &videoCutTool{BaseTool: services.NewBaseTool("video_cut",
		"截取视频片段：快速 seek + 流复制（不重编码，速度快）。输入 input_path，输出 output_path，可选 start_sec（默认 0）、end_sec（到末尾）。",
		false, "media_video",
		services.Schema(services.Obj(
			"input_path", services.Str("输入视频路径"),
			"output_path", services.Str("输出视频路径"),
			"start_sec", services.Num("开始时间（秒），默认 0"),
			"end_sec", services.Num("结束时间（秒），缺省到末尾"),
		), "input_path", "output_path"))}
}

func (t *videoCutTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), videoOutExts)
	if err != nil {
		return err.Error(), nil
	}
	ff, _, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	start := args.Float("start_sec")
	if start < 0 {
		start = 0
	}
	end := args.Float("end_sec")
	if end > 0 && end <= start {
		return "结束时间需大于开始时间", nil
	}
	cmd := []string{"-hide_banner", "-ss", strconv.FormatFloat(start, 'f', -1, 64), "-i", inAbs, "-c", "copy"}
	if end > 0 {
		cmd = append(cmd, "-to", strconv.FormatFloat(end, 'f', -1, 64))
	}
	cmd = append(cmd, "-y", outAbs)
	if _, _, e2 := runCmd(ff, cmd...); e2 != nil {
		return e2.Error(), nil
	}
	return jsonResult(map[string]any{
		"output":     outRel,
		"start_sec":  start,
		"end_sec":    endOrNull(end),
		"size_bytes": fileSize(outAbs),
	}), nil
}

func endOrNull(end float64) any {
	if end <= 0 {
		return nil
	}
	return end
}

// ─────────────────────────────────────────────────────────── audio_convert

type audioConvertTool struct{ *services.BaseTool }

// NewAudioConvertTool 音频格式转换（也接受视频输入提取音轨）。
func NewAudioConvertTool() *audioConvertTool {
	return &audioConvertTool{BaseTool: services.NewBaseTool("audio_convert",
		"音频格式转换（也可输入视频，自动提取音轨）。输出扩展名决定编码：mp3/libmp3lame、wav/pcm_s16le、m4a/aac、flac/flac。可选 bitrate（如 192k，mp3/m4a 生效）。",
		false, "media_video",
		services.Schema(services.Obj(
			"input_path", services.Str("输入音频/视频路径"),
			"output_path", services.Str("输出音频路径（mp3/wav/m4a/flac）"),
			"bitrate", services.Str("比特率，如 192k（mp3/m4a 可选）"),
		), "input_path", "output_path"))}
}

func (t *audioConvertTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	inAbs, _, err := mediaResolveInput(ctx, args.Str("input_path"))
	if err != nil {
		return err.Error(), nil
	}
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("output_path"), audioOutExts)
	if err != nil {
		return err.Error(), nil
	}
	ff, _, e := findFFmpeg()
	if e != nil {
		return e.Error(), nil
	}
	ext := extOf(outAbs)
	cmd := []string{"-hide_banner", "-i", inAbs}
	switch ext {
	case "mp3":
		cmd = append(cmd, "-c:a", "libmp3lame")
		if b := strings.TrimSpace(args.Str("bitrate")); b != "" {
			cmd = append(cmd, "-b:a", b)
		}
	case "wav":
		cmd = append(cmd, "-c:a", "pcm_s16le", "-ar", "44100", "-ac", "2")
	case "m4a":
		cmd = append(cmd, "-c:a", "aac")
		if b := strings.TrimSpace(args.Str("bitrate")); b != "" {
			cmd = append(cmd, "-b:a", b)
		}
	case "flac":
		cmd = append(cmd, "-c:a", "flac")
	}
	cmd = append(cmd, "-y", outAbs)
	if _, _, e2 := runCmd(ff, cmd...); e2 != nil {
		return e2.Error(), nil
	}
	return jsonResult(map[string]any{"output": outRel, "format": ext, "size_bytes": fileSize(outAbs)}), nil
}
