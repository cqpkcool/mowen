package kb

// 媒体入库：图片 / 音频 / 视频进与文本同一个 768 维空间。
//
// 为什么不在 kb 这一层直接 import 嵌入实现（gemma）：那边反过来 import 本包取 Embedder 契约，
// 在这里 import 它就成环了。于是本文件只定义**数据的形状**与**可选能力的接口**，
// 由嵌入实现去满足它——kb 侧因此可以用假替身跑完整条入库链，不必真加载 284MB 的编码器权重。
//
// 一个贯穿的口径：媒体块与文本块**在同一个空间、同一张集合里**，不做第二处存放。
// 分两处存的症状是「搜到了图但搜不到讲同一件事的那段文字」，而统一空间正是这个模型
// （EmbeddingGemma 2）把五种输入压进一个 768 维空间的意义所在。

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// MediaKind 一份媒体的模态。存进 payload 与日志，检索侧靠它把命中说清楚。
type MediaKind string

const (
	MediaKindImage MediaKind = "image"
	MediaKindAudio MediaKind = "audio"
	MediaKindVideo MediaKind = "video"
)

// MediaExts 入库白名单里属于「媒体」的那部分扩展名（小写、含点）。
//
// 与文本扩展名分开列一份，不是为了多一个清单，而是因为两类文件的**大小上限不同**
// （见 Config.MaxMediaBytes）：拿 2MB 的文本上限去卡视频，等于视频永远进不来；
// 反过来把文本上限抬到 64MB，等于让一次扫描能读进一本几百 MB 的日志。
//
// 清单按「Go 标准库或 ffmpeg 能解」来收，收进来却解不了的扩展名会让用户以为支持、
// 实际每次都记一条失败——那比不收更糟。
var MediaExts = []string{
	// 图片：png/jpeg/gif/bmp/tiff 由 Go 标准库解；webp 由 golang.org/x/image 解。
	".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tiff", ".tif",
	// 音频：wav 由本包解，其余交给 ffmpeg 转 16k 单声道。
	".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus",
	// 视频：一律走 ffmpeg 抽帧 + 抽音轨，没有 ffmpeg 时这一族明确报「缺它」而不是静默跳过。
	".mp4", ".mov", ".mkv", ".avi", ".webm", ".flv", ".wmv",
}

var mediaKindByExt = func() map[string]MediaKind {
	m := make(map[string]MediaKind, len(MediaExts))
	for _, e := range MediaExts {
		switch e {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tiff", ".tif":
			m[e] = MediaKindImage
		case ".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus":
			m[e] = MediaKindAudio
		default:
			m[e] = MediaKindVideo
		}
	}
	return m
}()

// MediaKindOf 判一枚扩展名属于哪一类媒体；空串＝不是媒体（走文本那条链）。
//
// 唯一出处：扫描侧按比例判大小上限、入库侧按它选嵌入通道、上传侧按它挑报错文案，
// 三处各写一遍 switch 就会出现「上传放行了 .mp4、入库却当文本去解析」——那种错
// 落在日志里是一句「文档解析失败」，谁也想不到根因是清单不齐。
func MediaKindOf(ext string) MediaKind {
	return mediaKindByExt[strings.ToLower(strings.TrimSpace(ext))]
}

// IsMediaExt 这枚扩展名是不是媒体。
func IsMediaExt(ext string) bool { return MediaKindOf(ext) != "" }

// MediaInput 一次媒体嵌入的输入，三选一（与 Kind 必须对上）。
//
// 刻意收成**字节与 PCM** 而不是 image.Image：解码属于嵌入实现的私事（那边才知道
// 它注册了哪些格式），kb 这一层只负责「把盘上那份字节递过去」。反过来在这里就解成
// image.Image，等于把图片格式的白名单也搬到 kb，而它真正的读者是嵌入器的解码器。
type MediaInput struct {
	Kind MediaKind
	// Image Kind=image：整张图的编码字节（png/jpeg/...）。
	Image []byte
	// Frames Kind=video：按时间顺序抽出的帧，每帧一枚编码字节。
	Frames [][]byte
	// Audio Kind=audio：16kHz 单声道波形，归一化到 [-1,1]。
	Audio []float32
}

// Validate 形状自检：Kind 与载荷必须对上，且不能都空。
//
// 为什么在入口就查：少一枚载荷的症状在嵌入器里是「input_ids 全是占位符、没有特征」，
// 报错点名 image_features，看上去像模型坏了，其实是调用方漏填。
func (in MediaInput) Validate() error {
	switch in.Kind {
	case MediaKindImage:
		if len(in.Image) == 0 {
			return fmt.Errorf("图片输入为空（Kind=image 但没有图像字节）")
		}
		if len(in.Frames) > 0 || len(in.Audio) > 0 {
			return fmt.Errorf("图片输入混进了帧或音频：一次只嵌一种媒体")
		}
	case MediaKindVideo:
		if len(in.Frames) == 0 {
			return fmt.Errorf("视频输入为空（Kind=video 但没有抽到帧）")
		}
		if len(in.Image) > 0 || len(in.Audio) > 0 {
			return fmt.Errorf("视频输入混进了图片或音频：一次只嵌一种媒体")
		}
	case MediaKindAudio:
		if len(in.Audio) == 0 {
			return fmt.Errorf("音频输入为空（Kind=audio 但没有波形）")
		}
		if len(in.Image) > 0 || len(in.Frames) > 0 {
			return fmt.Errorf("音频输入混进了图片或帧：一次只嵌一种媒体")
		}
	default:
		return fmt.Errorf("未知的媒体类型 %q（只认 image / audio / video）", string(in.Kind))
	}
	return nil
}

// MediaEmbedder 文本嵌入器之外的第二条通道（可选能力）。
//
// 为什么不往 Embedder 接口上加方法：Embedder 是全仓替身最多的一个契约（fakes_test 里那批），
// 加一个方法就要让每一份替身都长出一段它压根不测的代码。媒体是「有就多一路」的能力，
// 于是做成可选接口，由 Service.MediaEmbedder 做一次类型断言探测。
type MediaEmbedder interface {
	// MediaAvailable 报告媒体这一路能不能真跑；false 时必须给出人话原因。
	// 与 Embedder.Available 同一口径：那句话会原样进入库结果与日志。
	MediaAvailable() (bool, string)
	// EmbedMedia 一份媒体 → 一条 768 维向量（与文本同一空间）。
	EmbedMedia(in MediaInput) ([]float32, error)
}

// mediaSampleRate 媒体音频侧的统一采样率（与嵌入器 mel 参数的标定一致）。
const mediaSampleRate = 16000

// MediaChunk 一份媒体切出来的一块：它在第几段、覆盖哪一段时间、要嵌什么。
//
// 图片恒为一块（Start/End 都是 0）；音频与视频按时长切成若干段。
// 分块而不是整份一个向量，理由是召回粒度：一整段两小时的视频压成一个向量之后，
// 命中了也说不清是哪一分钟像，而 payload 上那个时间范围正是用户要用来定位的东西。
type MediaChunk struct {
	Idx   int
	Start int // 起始秒（含）
	End   int // 结束秒（不含）；图片与不分段时为 0
	Input MediaInput
}

// prepareMedia 读一份媒体文件，切成待嵌入的若干块。
//
// 读文件发生在这里而不是 scan 里：scan 为算哈希已经读过一遍全部字节，但媒体动辄几十 MB，
// 把两份都留在内存里会让一次整库入库的峰值内存随目录大小线性上涨。哈希那一趟读完即弃，
// 真正要嵌的字节在这一趟才读。
func prepareMedia(ctx context.Context, path, ext string) ([]MediaChunk, error) {
	kind := MediaKindOf(ext)
	switch kind {
	case MediaKindImage:
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return []MediaChunk{{Idx: 0, Input: MediaInput{Kind: kind, Image: b}}}, nil

	case MediaKindAudio:
		pcm, err := loadAudioPCM(ctx, path, ext)
		if err != nil {
			return nil, err
		}
		return splitAudioChunks(kind, pcm), nil

	case MediaKindVideo:
		frames, err := ExtractVideoFrames(ctx, path)
		if err != nil {
			return nil, err
		}
		return splitFrameChunks(kind, frames), nil
	}
	return nil, fmt.Errorf("不是受支持的媒体类型：%s", ext)
}

// loadAudioPCM 取音频波形：优先 ffmpeg（能重采样），缺它时 wav 走纯 Go 兜底。
func loadAudioPCM(ctx context.Context, path, ext string) ([]float32, error) {
	if _, err := ffmpegPath(); err == nil {
		return ExtractAudioPCM(ctx, path)
	}
	if strings.EqualFold(ext, ".wav") {
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, rerr
		}
		return DecodeWAV16kMono(b)
	}
	return nil, errNoFFmpeg("音频")
}

// splitAudioChunks 波形 → 每段 mediaSegmentSeconds 秒的若干块。
func splitAudioChunks(kind MediaKind, pcm []float32) []MediaChunk {
	per := mediaSegmentSeconds * mediaSampleRate
	n := (len(pcm) + per - 1) / per
	if n > mediaMaxSegments {
		n = mediaMaxSegments
	}
	if n == 0 {
		return nil
	}
	out := make([]MediaChunk, 0, n)
	for i := 0; i < n; i++ {
		s := i * per
		e := s + per
		if e > len(pcm) {
			e = len(pcm)
		}
		out = append(out, MediaChunk{
			Idx:   i,
			Start: i * mediaSegmentSeconds,
			End:   i*mediaSegmentSeconds + (e-s)/mediaSampleRate,
			Input: MediaInput{Kind: kind, Audio: append([]float32(nil), pcm[s:e]...)},
		})
	}
	return out
}

// splitFrameChunks 帧序列 → 每段 mediaSegmentFrames 帧的若干块（抽帧率 1fps，于是帧号即秒数）。
func splitFrameChunks(kind MediaKind, frames [][]byte) []MediaChunk {
	n := (len(frames) + mediaSegmentFrames - 1) / mediaSegmentFrames
	if n > mediaMaxSegments {
		n = mediaMaxSegments
	}
	if n == 0 {
		return nil
	}
	out := make([]MediaChunk, 0, n)
	for i := 0; i < n; i++ {
		s := i * mediaSegmentFrames
		e := s + mediaSegmentFrames
		if e > len(frames) {
			e = len(frames)
		}
		out = append(out, MediaChunk{
			Idx:   i,
			Start: s / mediaFrameRate,
			End:   e / mediaFrameRate,
			Input: MediaInput{Kind: kind, Frames: frames[s:e]},
		})
	}
	return out
}

// MediaChunkLabel 一块媒体的正文位该写什么。
//
// 媒体没有「正文」，但 payload 的 text 一列是检索结果里唯一给人看的那格：
// 留空的症状是命中列表里躺着一条空白，用户无法判断它是不是自己要找的那份。
// 于是写一句带类型与时间范围的话——它同时也是文件名那一路字面匹配的落点
// （搜「会议录音」时，文件名里的字会经这条文本通道被同一套切块/嵌入处理到）。
func MediaChunkLabel(kind MediaKind, name string, start, end int) string {
	switch kind {
	case MediaKindImage:
		return "[图片] " + name
	case MediaKindAudio:
		return fmt.Sprintf("[音频] %s %s-%s", name, clockOf(start), clockOf(end))
	case MediaKindVideo:
		return fmt.Sprintf("[视频] %s %s-%s", name, clockOf(start), clockOf(end))
	}
	return name
}

// clockOf 秒 → mm:ss。超过一小时也不补时位：时间范围的读者是「跳到第几分钟看」的人，
// 而媒体段的上限是 10 分钟，用不上小时位；真超了那段本来也不会入库。
func clockOf(sec int) string {
	if sec < 0 {
		sec = 0
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

// MediaEmbedder 取媒体嵌入能力；当前嵌入器不支持时返回 nil。
//
// 探测一次就锁在 memo 里不假，但**不缓存**「不可用」这件事：嵌入器实例是懒构造的，
// 缓存住 nil 之后就算后来模型装好了也得重启进程才认。取的是接口而不是具体实现，
// 于是测试塞一个假替身就能跑通整条入库链。
func (s *Service) MediaEmbedder() MediaEmbedder {
	if s == nil {
		return nil
	}
	me, _ := s.Embedder().(MediaEmbedder)
	return me
}

// mediaEmbedderWithReason 取媒体嵌入能力，并给出「为什么没有」的一句话。
func (s *Service) mediaEmbedderWithReason() (MediaEmbedder, string) {
	me := s.MediaEmbedder()
	if me == nil {
		return nil, "当前嵌入引擎不支持图片/音频/视频（只有文本那一路）"
	}
	if ok, why := me.MediaAvailable(); !ok {
		return nil, why
	}
	return me, ""
}
