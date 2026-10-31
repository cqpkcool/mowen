package kb

// 媒体抽取：把盘上一份图片 / 音频 / 视频变成嵌入器吃得下的字节与波形。
//
// 图片不需要外部程序（Go 标准库 + x/image 就能解），但音频与视频必须借 ffmpeg：
// 自己写一遍 mp3/mp4 的解封装不现实，而**借不到时要把话说清**——
// 静默跳过的症状是「我明明传了视频，库里没有、界面也不说为什么」。
// 于是这一族的错误文案一律点名 ffmpeg 与缺它该怎么办。

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// ffmpegDrainWait 是两处 ffmpeg 调用的收尾上限：直接子进程已退、
// 但它派生的东西还握着 stdout/stderr 那两根管道时，cmd.Run() 等不到 EOF，
// ctx 的超时替不了这一等 —— 到点就带着已经收到的输出收场。
var ffmpegDrainWait = 3 * time.Second

// 媒体分段的口径。
//
// 30 秒一段不是拍脑袋：嵌入器对音频的硬上限是 480000 采样点（= 30 秒 @16k，见 gemma.audioMaxSamples），
// 超出的部分会被**截断**而不是报错——不分段就意味着一份 10 分钟的会议录音只有开头半分钟能被搜到，
// 而界面上显示的是「入库成功、1 块」。视频同理：每段配 mediaSegmentFrames 帧，帧数按段切。
const (
	mediaSegmentSeconds = 30
	// mediaMaxSegments 一份媒体最多切几段（20 段 = 10 分钟）。
	// 上限存在的理由是入库时间：每段都要跑一次编码器，没有上限时一份两小时的视频
	// 会把整轮入库顶到 IngestTimeout 上，而超时之后这一轮**整批**都没写进去。
	mediaMaxSegments = 20
	// mediaSegmentFrames 视频每段抽几帧。8 帧 × 每帧 140 个软 token = 1120，
	// 落在 2048 的 token 预算内（取 16 帧就是 2240，超了）。
	mediaSegmentFrames = 8
	// mediaFrameRate 抽帧率（帧/秒）。1fps 是因为相邻帧几乎一模一样，
	// 抽密了只是把同一个画面重复喂给编码器，白白吃掉段数与时间。
	mediaFrameRate = 1
	// mediaMaxFrames 一次抽帧的总上限 = 段上限 × 每段帧数。
	mediaMaxFrames = mediaMaxSegments * mediaSegmentFrames
)

var (
	ffmpegOnce sync.Once
	ffmpegBin  string
	ffmpegErr  error
)

// ffmpegEnvVar 显式指 ffmpeg 路径的环境变量，优先级高于 PATH 查找。
//
// 与 MOWEN_KB_MODELS_DIR 同一档的做法（机器级事实，不进 ai.kb.*）：
// ffmpeg 不是装在每个用户的 PATH 里的（Windows 上多半是个解压目录），
// 而这个进程常常由 IDE 或计划任务拉起，拿不到用户交互 shell 那份 PATH。
// 没有它时的症状不是报错而是「视频永远进不来」，所以留一个明确的指路口。
const ffmpegEnvVar = "MOWEN_FFMPEG"

// ffmpegPath 找一次 ffmpeg：环境变量优先，其次 PATH（PATH 的结果缓存，见下）。
func ffmpegPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(ffmpegEnvVar)); p != "" {
		return p, nil
	}
	ffmpegOnce.Do(func() {
		ffmpegBin, ffmpegErr = exec.LookPath("ffmpeg")
		if ffmpegErr != nil {
			ffmpegErr = fmt.Errorf("找不到 ffmpeg（PATH 里没有，也可设 %s 直接指到它）：%w",
				ffmpegEnvVar, ffmpegErr)
		}
	})
	return ffmpegBin, ffmpegErr
}

// errNoFFmpeg 缺 ffmpeg 时的统一说法，两种媒体各补一句自己要做的事。
func errNoFFmpeg(what string) error {
	return fmt.Errorf("处理%s需要 ffmpeg，但本机找不到它（PATH 里没有，也没有设 %s）："+
		"装好 ffmpeg 后重新入库这一篇", what, ffmpegEnvVar)
}

// ExtractVideoFrames 抽一段视频的帧，按时间顺序返回 PNG 字节。
//
// 抽的是**画面**不含音轨：声音与画面在同一个模型里是两个输入口，混进一次调用
// 之后命中时就说不清是画面像还是声音像了（见 MediaInput.Validate 对「一次一种媒体」的判据）。
// 要检索台词是另一条路（音轨单独入库），本轮不做。
func ExtractVideoFrames(ctx context.Context, path string) ([][]byte, error) {
	bin, err := ffmpegPath()
	if err != nil {
		return nil, errNoFFmpeg("视频")
	}
	dir, err := common.MkdirTemp("mowen-frames-")
	if err != nil {
		return nil, fmt.Errorf("建临时目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	pattern := filepath.Join(dir, "f%05d.png")
	// 参数表单独成行、spawn 与 NoConsole 挨着：整类围栏的挂载窗口只看构造点后三行，
	// 把 exec.CommandContext 摊成多行就等于没挂（那条窗口是刻意收紧的，别让中间的 return 绕过挂载）。
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-i", path,
		"-vf", "fps=" + strconv.Itoa(mediaFrameRate),
		"-frames:v", strconv.Itoa(mediaMaxFrames),
		"-f", "image2", pattern,
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	subproc.NoConsole(cmd) // 交付出去的 exe 是 GUI 子系统：孩子没有控制台可继承，也别新建一张
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// WaitDelay 必须赋在 Run 之前，否则那一次运行读不到它（整类围栏 TestFenceEveryCommandContextCarriesWaitDelay）。
	// 缺它的路径长这样：ffmpeg 那个直接子进程退了，而它派生的东西还握着 stderr 管道，
	// cmd.Run() 就等不到 EOF —— ctx 到点也替不掉这一等，入库那一格就此永远转圈。
	cmd.WaitDelay = ffmpegDrainWait
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg 抽帧失败（%v）：%s", err, strings.TrimSpace(stderr.String()))
	}
	names, err := filepath.Glob(filepath.Join(dir, "f*.png"))
	if err != nil {
		return nil, err
	}
	sort.Strings(names) // 帧必须按时间顺序：段号由下标推出，乱序会让「第 3 分钟」指向别的画面
	if len(names) > mediaMaxFrames {
		names = names[:mediaMaxFrames]
	}
	out := make([][]byte, 0, len(names))
	for _, n := range names {
		b, rerr := os.ReadFile(n)
		if rerr != nil {
			return nil, fmt.Errorf("读抽出的帧失败 %s: %w", n, rerr)
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("这段视频没抽到任何画面（可能只有音轨或编码解不了）")
	}
	return out, nil
}

// ExtractAudioPCM 取一份音频的 16kHz 单声道波形（归一化到 [-1,1]）。
//
// 重采样必须做：模型侧的 mel 参数（512 点 FFT / 160 hop / 8k 上限）是**按 16k 标定**的，
// 拿 44.1k 的波形直接喂进去不报错，只是把整条频谱挪到八度之外——检索时表现为「什么都搜不到」。
func ExtractAudioPCM(ctx context.Context, path string) ([]float32, error) {
	bin, err := ffmpegPath()
	if err != nil {
		return nil, errNoFFmpeg("音频（wav 之外的格式）")
	}
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-i", path,
		"-ar", "16000", "-ac", "1", "-f", "f32le", "-",
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	subproc.NoConsole(cmd) // 同上：GUI 子系统下别给孩子新开一张控制台
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// 这一处的 stdout 是 PCM 字节流，比抽帧那处更容易「子进程已退、管道还没人写」；
	// 兜底同 ffmpegDrainWait，口径见 ExtractVideoFrames 里那一段。
	cmd.WaitDelay = ffmpegDrainWait
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg 解码音频失败（%v）：%s", err, strings.TrimSpace(stderr.String()))
	}
	return f32leToFloats(stdout.Bytes())
}

// f32leToFloats 把 ffmpeg 的 f32le 裸流解成 []float32。
//
// 上限按「段上限 × 每段采样数」截：整段读进来再切会让一份两小时音频先吃掉几百 MB 内存，
// 而超出段上限的那部分本来也不会入库（见 splitMediaSegments）。
func f32leToFloats(b []byte) ([]float32, error) {
	maxBytes := mediaMaxSegments * mediaSegmentSeconds * 16000 * 4
	if len(b) > maxBytes {
		b = b[:maxBytes]
	}
	if len(b)%4 != 0 {
		b = b[:len(b)-len(b)%4]
	}
	out := make([]float32, 0, len(b)/4)
	r := bytes.NewReader(b)
	for r.Len() > 0 {
		var v float32
		if err := binary.Read(r, binary.LittleEndian, &v); err != nil {
			return nil, fmt.Errorf("解 f32le 波形失败: %w", err)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("这份音频解出 0 个采样点（可能只有封面或编码解不了）")
	}
	return out, nil
}

// DecodeWAV16kMono 纯 Go 解一枚 16bit PCM / 16kHz / 单声道的 wav，作无 ffmpeg 时的兜底。
//
// 只认这一档**是刻意的**：wav 容器里还装着 float32、8bit、立体声、44.1k 等等，
// 而 ffmpeg 缺席时我们没有重采样器，把 44.1k 的采样点当 16k 喂进 mel 不报错、
// 只是整条频谱错位（同 ExtractAudioPCM 那条注释）。宁可让用户装 ffmpeg，也不要产出一条错的向量。
func DecodeWAV16kMono(b []byte) ([]float32, error) {
	if len(b) < 44 {
		return nil, errWAVTooShort
	}
	if string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errWAVNotRIFF
	}
	pos := 12
	var channels, bits int
	rate := 0
	var data []byte
	for pos+8 <= len(b) {
		id := string(b[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(b[pos+4 : pos+8]))
		body := pos + 8
		if body > len(b) {
			break
		}
		switch id {
		case "fmt ":
			if size < 16 || body+16 > len(b) {
				return nil, errWAVBadFmt
			}
			format := int(binary.LittleEndian.Uint16(b[body : body+2]))
			channels = int(binary.LittleEndian.Uint16(b[body+2 : body+4]))
			rate = int(binary.LittleEndian.Uint32(b[body+4 : body+8]))
			bits = int(binary.LittleEndian.Uint16(b[body+14 : body+16]))
			if format != 1 {
				return nil, errWAVNotPCM16
			}
		case "data":
			end := body + size
			if end > len(b) {
				end = len(b)
			}
			data = b[body:end]
		}
		pos = body + size
		if size%2 == 1 {
			pos++ // chunk 按偶数字节对齐
		}
	}
	if bits != 16 {
		return nil, errWAVNotPCM16
	}
	if channels != 1 {
		return nil, fmt.Errorf("只认单声道 wav（这份是 %d 声道）；装好 ffmpeg 就能处理多声道", channels)
	}
	if rate != audioSampleRateForWAV {
		return nil, fmt.Errorf("只认 %dHz 的 wav（这份是 %dHz）；装好 ffmpeg 就能自动重采样",
			audioSampleRateForWAV, rate)
	}
	if len(data) < 2 {
		return nil, errWAVTooShort
	}
	out := make([]float32, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		v := int16(binary.LittleEndian.Uint16(data[i : i+2]))
		out = append(out, float32(v)/32768.0)
	}
	return out, nil
}

// audioSampleRateForWAV 纯 Go 那条 wav 兜底路径认的采样率（与模型侧 mel 标定一致）。
const audioSampleRateForWAV = 16000

// errWAVTooShort 等一组 wav 解析判据，与嵌入器里那一份同名同义
// （这里是 kb 侧的兜底路径，那边是 golden 对拍用的生产路径，两边不许互相引用）。
var (
	errWAVTooShort = fmt.Errorf("不是合法的 wav（文件太短）")
	errWAVNotRIFF  = fmt.Errorf("不是 RIFF/WAVE 文件")
	errWAVBadFmt   = fmt.Errorf("wav 的 fmt 段不完整")
	errWAVNotPCM16 = fmt.Errorf("只认 16bit PCM 的 wav")
)
