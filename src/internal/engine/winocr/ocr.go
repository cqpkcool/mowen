//go:build windows

package winocr

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"time"
	"unsafe"
)

// Block 是一枚带像素位置的识别结果。
//
// 本包刻意不认识 engine.TextBlock：那条接口住在 engine，而 engine 要反过来构造本包的引擎，
// 双向依赖会编不过。形状对齐即可，转换只发生在 engine 那侧的一行包装里。
type Block struct {
	// Text 这一行的文本（系统 OCR 原生就是按行给整行文本，词只是它的下挂结构）。
	Text string
	// X, Y 这一行外接盒的左上角，单位是输入图像的像素。
	X, Y int
	// W, H 外接盒的宽高，单位是像素。
	W, H int
}

// Engine 一枚已握手成功的系统 OCR 引擎句柄。
//
// 里面的 comPtr 全部诞生在工位线程上，也只允许在工位线程上被调用；
// 因此对外只暴露 New / Recognize / LanguageTag 三个入口，句柄本身不外泄。
type Engine struct {
	// enginePtr IOcrEngine 接口指针。
	enginePtr comPtr
	// maxDim IOcrEngineStatics::get_MaxImageDimension 读出来的单边像素上限。
	maxDim uint32
	// tag 识别器语言标签，例如 zh-Hans-CN。
	tag string
}

// rect 是 Windows.Foundation.Rect 的内存形状：四个 float32，声明序 X/Y/Width/Height。
// 源: windows.foundation.h typedef struct Rect { FLOAT X; FLOAT Y; FLOAT Width; FLOAT Height; }
type rect struct {
	X, Y, Width, Height float32
}

// asyncPollInterval 轮询一次异步结果之间的间隔。
//
// 为什么不挂 Completed 回调：那要在 Go 侧实现一枚 COM 委托（自建 vtable + 引用计数），
// 是本包里最容易写出Use-After-Free 的一段；而 OCR 一次也就几十毫秒，轮询够用且无生命周期风险。
const asyncPollInterval = 5 * time.Millisecond

// asyncPollTimeout 异步结果最长等待；超过即认定这台机器上的调用没走通，如实报错。
const asyncPollTimeout = 20 * time.Second

// New 造出系统 OCR 引擎，并把三件事当场验一遍：能不能拿到静态接口、
// 能不能造出引擎、造出来的那位自报名字对不对。
//
// 任何一步不通都返回错误，由上层转成「如实报错」的引擎——本包绝不静默改用别的 OCR，
// 否则用户在配置里选了系统自带，实际却在跑本地模型，等于没选。
func New() (*Engine, error) {
	e := &Engine{}
	err := onWorker(func() error {
		statics, err := activationFactory(clsOcrEngine, iidOcrEngineStatics, "IOcrEngineStatics")
		if err != nil {
			return err
		}
		defer statics.release()

		// 槽 6 是 get_MaxImageDimension（不是语言表——这是本包最容易抄错的一枚，见 abi.go 注释）。
		var maxDim uint32
		if err := hrError("IOcrEngineStatics::get_MaxImageDimension",
			statics.call(slotStaticsMaxImageDimension, uintptr(unsafe.Pointer(&maxDim)))); err != nil {
			return err
		}
		if maxDim == 0 {
			return fmt.Errorf("winocr: %w：系统报出的图像上限是 0", errUnavailable)
		}
		e.maxDim = maxDim

		// 语言表读一遍：读得到就顺手记下识别器语言，读不到不影响主链（有些机器没有配置语言）。
		e.tag = readRecognizerLanguage(statics)

		var eng comPtr
		if err := hrError("IOcrEngineStatics::TryCreateFromUserProfileLanguages",
			statics.call(slotStaticsTryCreateFromProfileLang, uintptr(unsafe.Pointer(&eng)))); err != nil {
			return err
		}
		if eng == 0 {
			return fmt.Errorf("winocr: %w：本机没有匹配当前用户语言的 OCR 识别器（系统返回空指针）", errUnavailable)
		}
		// 自报名字校验：槽位一旦因系统更新而错位，这里就是第一道拦住的闸。
		if err := eng.expectClass("Windows.Media.Ocr.OcrEngine", "引擎对象"); err != nil {
			eng.release()
			return err
		}
		e.enginePtr = eng
		return nil
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}

// readRecognizerLanguage 从静态接口的语言表里取第一枚语言标签；取不到就留空串，不报错。
func readRecognizerLanguage(statics comPtr) string {
	var langs comPtr
	if hr := statics.call(slotStaticsAvailableLanguages, uintptr(unsafe.Pointer(&langs))); hr != 0 || langs == 0 {
		return ""
	}
	defer langs.release()
	if n := vectorSize(langs); n == 0 {
		return ""
	}
	var first comPtr
	if hr := langs.call(slotVectorGetAt, uintptr(0), uintptr(unsafe.Pointer(&first))); hr != 0 || first == 0 {
		return ""
	}
	defer first.release()
	// ILanguage 的第一枚自有成员是 get_LanguageTag；这里只当字符串读，读不动就留空。
	var h hstring
	if first.call(6, uintptr(unsafe.Pointer(&h))) != 0 {
		return ""
	}
	return h.take()
}

// LanguageTag 返回识别器语言（例如 zh-Hans-CN）；未知时返回空串。
func (e *Engine) LanguageTag() string { return e.tag }

// MaxImageDimension 返回系统报出的单边像素上限，供上层判「这张图要不要先缩」。
func (e *Engine) MaxImageDimension() uint32 { return e.maxDim }

// Available 报告句柄是否仍然可用（造得出就可用；这里不做二次探测，避免每次调用都过一趟工位）。
func (e *Engine) Available() bool { return e != nil && e.enginePtr != 0 }

// Recognize 对一张内存图像做 OCR，返回按行给出的文本块。
//
// 契约：坐标系与输入图像一致（左上角、像素）。返回的顺序是系统给出的行序，
// 本包不重排——重排会把「同一视觉行被拆成两块」这种差异掩盖掉。
func (e *Engine) Recognize(img image.Image) ([]Block, error) {
	if !e.Available() {
		return nil, fmt.Errorf("winocr: %w：引擎未就绪", errUnavailable)
	}
	rgb, w, h, err := toBGRA(img)
	if err != nil {
		return nil, err
	}
	if uint32(w) > e.maxDim || uint32(h) > e.maxDim {
		return nil, fmt.Errorf("winocr: 图像 %dx%d 超过系统 OCR 的单边上限 %d，请先缩放", w, h, e.maxDim)
	}
	var out []Block
	err = onWorker(func() error { return e.recognizeLocked(rgb, w, h, &out) })
	if err != nil {
		return nil, err
	}
	return out, nil
}

// recognizeLocked 是真正的调用链，只在工位线程上跑。
func (e *Engine) recognizeLocked(pixels []byte, w, h int, out *[]Block) error {
	bitmap, err := softwareBitmap(pixels, w, h)
	if err != nil {
		return err
	}
	defer bitmap.release()

	var async comPtr
	if err := hrError("IOcrEngine::RecognizeAsync",
		e.enginePtr.call(slotEngineRecognizeAsync, uintptr(bitmap), uintptr(unsafe.Pointer(&async)))); err != nil {
		return err
	}
	if async == 0 {
		return fmt.Errorf("winocr: %w：RecognizeAsync 返回空指针", errUnavailable)
	}
	defer async.release()

	var result comPtr
	deadline := time.Now().Add(asyncPollTimeout)
	for {
		hr := async.call(slotAsyncGetResults, uintptr(unsafe.Pointer(&result)))
		if hr == 0 && result != 0 {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("winocr: 等待系统 OCR 结果超时，最后 HRESULT=0x%08X", hr)
		}
		time.Sleep(asyncPollInterval)
	}
	defer result.release()
	if err := result.expectClass("Windows.Media.Ocr.OcrResult", "识别结果"); err != nil {
		return err
	}
	blocks, err := linesOf(result)
	if err != nil {
		return err
	}
	*out = blocks
	return nil
}

// softwareBitmap 把 Go 侧的 BGRA 像素搬进一枚 WinRT 位图。
//
// 走 Buffer + CreateCopyFromBuffer 这条路：SDK 头里没有 CreateCopyFromPixels
// （现查 windows.graphics.imaging.h 的 ISoftwareBitmapStaticsVtbl 只有到 Surface 那几枚），
// 而 Buffer 是唯一能安全拿到裸指针的入口。
func softwareBitmap(pixels []byte, w, h int) (comPtr, error) {
	factory, err := activationFactory(clsBuffer, iidBufferFactory, "IBufferFactory")
	if err != nil {
		return 0, err
	}
	defer factory.release()

	var buf comPtr
	if err := hrError("IBufferFactory::Create",
		factory.call(slotBufferFactoryCreate, uintptr(len(pixels)), uintptr(unsafe.Pointer(&buf)))); err != nil {
		return 0, err
	}
	defer buf.release()

	// 裸指针来自 IBufferByteAccess（只继承 IUnknown，所以 Buffer() 在槽 3）。
	access, err := buf.qi(iidBufferByteAccess, "IBufferByteAccess")
	if err != nil {
		return 0, err
	}
	defer access.release()
	var base uintptr
	if err := hrError("IBufferByteAccess::Buffer",
		access.call(slotBufferByteAccessBuffer, uintptr(unsafe.Pointer(&base)))); err != nil {
		return 0, err
	}
	if base == 0 {
		return 0, fmt.Errorf("winocr: %w：Buffer 给出的像素地址是空", errUnavailable)
	}
	copy(unsafe.Slice((*byte)(ptr(base)), len(pixels)), pixels)

	// Create 出来的 Buffer 长度是 0，而 CopyFromBuffer 校验的是 Length；不写这一步，
	// 后面必然得到一个「参数不对」而不是「没数据」的错，很难归因。
	if err := hrError("IBuffer::put_Length",
		buf.call(slotBufferPutLength, uintptr(len(pixels)))); err != nil {
		return 0, err
	}

	sbStatics, err := activationFactory(clsSoftwareBitmap, iidSoftwareBitmapStatics, "ISoftwareBitmapStatics")
	if err != nil {
		return 0, err
	}
	defer sbStatics.release()

	var bitmap comPtr
	if err := hrError("ISoftwareBitmapStatics::CreateCopyFromBuffer",
		sbStatics.call(slotBitmapStaticsCreateCopyFromBuffer,
			uintptr(buf), uintptr(bgra8), uintptr(w), uintptr(h), uintptr(unsafe.Pointer(&bitmap)))); err != nil {
		return 0, err
	}
	if err := bitmap.expectClass("Windows.Graphics.Imaging.SoftwareBitmap", "位图"); err != nil {
		bitmap.release()
		return 0, err
	}
	return bitmap, nil
}

// linesOf 把 OcrResult 的行表摊平成 Block 列表。
//
// 一行的盒 = 它所有词的矩形并（IOcrLine 自己不给矩形，只有 Words 带）。
// 系统对中文是「一个字一枚词」，所以这里并出来的就是整行的字面盒。
func linesOf(result comPtr) ([]Block, error) {
	var lines comPtr
	if err := hrError("IOcrResult::get_Lines",
		result.call(slotResultLines, uintptr(unsafe.Pointer(&lines)))); err != nil {
		return nil, err
	}
	defer lines.release()

	n := vectorSize(lines)
	blocks := make([]Block, 0, n)
	for i := uint32(0); i < n; i++ {
		var line comPtr
		if err := hrError("IOcrResult::Lines.GetAt",
			lines.call(slotVectorGetAt, uintptr(i), uintptr(unsafe.Pointer(&line)))); err != nil {
			return nil, err
		}
		b, err := blockOfLine(line)
		line.release()
		if err != nil {
			return nil, err
		}
		if b.Text != "" {
			blocks = append(blocks, b)
		}
	}
	return blocks, nil
}

// blockOfLine 取一行的整行文本，并把它的词盒并成行盒。
func blockOfLine(line comPtr) (Block, error) {
	var txt hstring
	if err := hrError("IOcrLine::get_Text",
		line.call(slotLineText, uintptr(unsafe.Pointer(&txt)))); err != nil {
		return Block{}, err
	}
	blk := Block{Text: txt.take()}

	var words comPtr
	if err := hrError("IOcrLine::get_Words",
		line.call(slotLineWords, uintptr(unsafe.Pointer(&words)))); err != nil {
		return blk, nil // 没有词盒也要交出文本：文本本身就是结果，盒只是定位用。
	}
	defer words.release()

	x0, y0 := math.MaxFloat32, math.MaxFloat32
	x1, y1 := -math.MaxFloat32, -math.MaxFloat32
	seen := false
	for i, n := uint32(0), vectorSize(words); i < n; i++ {
		var word comPtr
		if hr := words.call(slotVectorGetAt, uintptr(i), uintptr(unsafe.Pointer(&word))); hr != 0 || word == 0 {
			continue
		}
		var r rect
		hr := word.call(slotWordBoundingRect, uintptr(unsafe.Pointer(&r)))
		word.release()
		if hr != 0 {
			continue
		}
		seen = true
		x0 = math.Min(float64(x0), float64(r.X))
		y0 = math.Min(float64(y0), float64(r.Y))
		x1 = math.Max(float64(x1), float64(r.X+r.Width))
		y1 = math.Max(float64(y1), float64(r.Y+r.Height))
	}
	if seen && x1 > x0 && y1 > y0 {
		blk.X, blk.Y = int(math.Round(x0)), int(math.Round(y0))
		blk.W, blk.H = int(math.Round(x1-x0)), int(math.Round(y1-y0))
	}
	return blk, nil
}

// vectorSize 读 IVectorView 的元素个数（槽 7，见 abi.go 那两条互证的来源）。
func vectorSize(v comPtr) uint32 {
	var n uint32
	if v.call(slotVectorSize, uintptr(unsafe.Pointer(&n))) != 0 {
		return 0
	}
	return n
}

// toBGRA 把任意 image.Image 铺成 WinRT 要的 BGRA8 连续像素。
//
// 注意通道顺序：Go 的 NRGBA/RGBA 是 R,G,B,A，系统这边 BitmapPixelFormat_Bgra8 是 B,G,R,A，
// 逐通道调换是必须的——忘了调换的话颜色反过来，深色底上的浅字会变成浅底上的深字，
// 识别结果会整片掉光而错误一个都不报。
func toBGRA(img image.Image) ([]byte, int, int, error) {
	if img == nil {
		return nil, 0, 0, fmt.Errorf("winocr: 传入的图像是 nil")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, fmt.Errorf("winocr: 图像尺寸非法 %dx%d", w, h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Rect, img, b.Min, draw.Src)
	out := make([]byte, 0, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := dst.PixOffset(x, y)
			out = append(out, dst.Pix[i+2], dst.Pix[i+1], dst.Pix[i], dst.Pix[i+3])
		}
	}
	return out, w, h, nil
}
