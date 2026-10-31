//go:build windows

// Package winocr 用 Windows 自带的 OCR 引擎（Windows.Media.Ocr，WinRT）识别内存图像。
//
// 为什么手写 WinRT 而不引第三方绑定：本包只用到 COM vtable 直调，纯 Go、无 CGO，
// 因此任何装了 Windows 10/11 的机器都能编译运行，不需要 Python、不需要 .NET 运行时，
// 也不需要把 onnxruntime.dll 之外的任何东西塞进交付包。
//
// 每一枚 IID 与槽号都出自本机 Windows SDK 的头文件，注释里的「源:」就是那一行的路径与行号；
// 两处独立来源（C 形态的 Vtbl 结构体、C++ 形态的 virtual 声明序）互相印证，
// 不靠记忆也不靠「规范应该怎么写」——本包真的栽过一次：IOcrEngineStatics 的第 0 枚成员是
// get_MaxImageDimension，凭印象从 6 起算会把语言表读成 10000。
package winocr

import (
	"encoding/hex"
	"strconv"
	"strings"
	"syscall"
)

// guid 把 "5BFFA85A-3384-3540-9940-699120D428A8" 这种字面量拆成 syscall.GUID。
//
// 为什么现拆而不手抄八个字段：Data4 是「尾两段十六进制按字节切开」，
// 人抄必错字节序，而错了之后只表现为 QI 一律失败、又查不出为什么。
// 段落数或十六进制长度不对就直接 panic——编译期跑不到，但首次调用一定跑到。
func guid(s string) syscall.GUID {
	segs := strings.Split(s, "-")
	if len(segs) != 5 || len(segs[3]) != 4 || len(segs[4]) != 12 {
		panic("winocr: 非法 IID 字面量 " + s)
	}
	tail := hexBytes(segs[3] + segs[4])
	return syscall.GUID{
		Data1: uint32(hexUint(segs[0])),
		Data2: uint16(hexUint(segs[1])),
		Data3: uint16(hexUint(segs[2])),
		Data4: [8]byte{tail[0], tail[1], tail[2], tail[3], tail[4], tail[5], tail[6], tail[7]},
	}
}

// hexUint 把一段十六进制读成整数，读不动就 panic（同上：宁可在第一次调用时炸，不要静默给零值）。
func hexUint(s string) uint64 {
	v, err := strconv.ParseUint(s, 16, 64)
	if err != nil {
		panic("winocr: IID 段不是十六进制: " + s)
	}
	return v
}

// hexBytes 把偶数长度的十六进制串解成字节。
func hexBytes(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic("winocr: IID 尾段不是十六进制: " + s)
	}
	return b
}

// ── 运行时类名（RoGetActivationFactory 的入参）──
const (
	// clsOcrEngine 系统 OCR 引擎类。源: windows.media.ocr.h（Interface Windows.Media.Ocr.OcrEngine）
	clsOcrEngine = "Windows.Media.Ocr.OcrEngine"
	// clsSoftwareBitmap 内存位图类，OCR 的唯一图像入参类型。源: windows.graphics.imaging.h
	clsSoftwareBitmap = "Windows.Graphics.Imaging.SoftwareBitmap"
	// clsBuffer 可写字节缓冲，用来把 Go 侧像素搬进 WinRT。源: windows.storage.streams.h
	clsBuffer = "Windows.Storage.Streams.Buffer"
)

// ── 接口 IID，逐枚出自本机 SDK 头 ──
//
// 值一律写成头里 MIDL_INTERFACE(...) 的那串原样，由 guid() 现拆。
var (
	// iidActivationFactory 每个激活工厂都实现的接口。
	// 源: 系统文档 IActivationFactory {00000035-0000-0000-C000-000000000046}（探针 1 现问 GetIids 印证）
	iidActivationFactory = guid("00000035-0000-0000-C000-000000000046")
	// iidOcrEngineStatics OcrEngine 的静态方法接口（取引擎、取可用语言）。
	// 源: windows.media.ocr.h:682 MIDL_INTERFACE("5bffa85a-3384-3540-9940-699120d428a8")
	iidOcrEngineStatics = guid("5BFFA85A-3384-3540-9940-699120D428A8")
	// iidOcrEngine 引擎实例接口（RecognizeAsync）。源: windows.media.ocr.h:642
	iidOcrEngine = guid("5A14BC41-5B76-3140-B680-8825562683AC")
	// iidOcrResult 识别结果接口。源: windows.media.ocr.h:771
	iidOcrResult = guid("9BD235B2-175B-3D6A-92E2-388C206E2F63")
	// iidOcrLine 结果里的一行。源: windows.media.ocr.h:732
	iidOcrLine = guid("0043A16F-E31F-3A24-899C-D444BD088124")
	// iidOcrWord 行里的一个词，带像素矩形。源: windows.media.ocr.h:813
	iidOcrWord = guid("3C2A477A-5CD9-3525-BA2A-23D1E0A68A1D")
	// iidSoftwareBitmapStatics 位图的静态构造方法（CreateCopyFromBuffer）。
	// 源: windows.graphics.imaging.h ISoftwareBitmapStatics
	iidSoftwareBitmapStatics = guid("DF0385DB-672F-4A9D-806E-C2442F343E86")
	// iidBufferFactory Buffer 类的构造函数接口（按容量建一块可写字节）。
	// 源: windows.storage.streams.h IBufferFactory
	iidBufferFactory = guid("71AF914D-C10F-484B-BC50-14BC623B3A27")
	// iidBuffer 缓冲本体接口（put_Length）。源: windows.storage.streams.h IBuffer
	iidBuffer = guid("905A0FE0-BC53-11DF-8C49-001E4FC686DA")
	// iidBufferByteAccess 拿裸字节指针的互操作接口。源: robuffer.h:27
	iidBufferByteAccess = guid("905A0FEF-BC53-11DF-8C49-001E4FC686DA")
)

// ── vtable 槽号 ──
//
// 编号口径：0-2 = IUnknown，3-5 = IInspectable，自有成员从 6 起，
// 顺序 = 头文件里 Vtbl 结构体成员的声明序（C++ 形态的 virtual 声明序与之逐条一致）。
const (
	// 源: robuffer.h IBufferByteAccess 只继承 IUnknown，故 Buffer() 就在 3。
	slotBufferByteAccessBuffer = 3

	// 源: windows.media.ocr.h:1959-1972 IOcrEngineStaticsVtbl
	slotStaticsMaxImageDimension        = 6
	slotStaticsAvailableLanguages       = 7
	slotStaticsTryCreateFromProfileLang = 10

	// 源: windows.media.ocr.h IOcrEngineVtbl（RecognizeAsync 是第 0 枚自有成员）
	slotEngineRecognizeAsync = 6

	// 源: windows.media.ocr.h:970-995 __FIAsyncOperation_1_..._COcrResultVtbl
	slotAsyncPutCompleted = 6
	slotAsyncGetCompleted = 7
	slotAsyncGetResults   = 8

	// 源: windows.media.ocr.h IOcrResultVtbl
	slotResultLines = 6
	slotResultText  = 8

	// 源: windows.media.ocr.h IOcrLineVtbl
	slotLineWords = 6
	slotLineText  = 7

	// 源: windows.media.ocr.h IOcrWordVtbl
	slotWordBoundingRect = 6
	slotWordText         = 7

	// 源: windows.graphics.imaging.h ISoftwareBitmapStaticsVtbl（Copy/Convert/ConvertWithAlpha 在前）
	slotBitmapStaticsCreateCopyFromBuffer = 9

	// 源: windows.storage.streams.h IBufferFactoryVtbl
	slotBufferFactoryCreate = 6
	// 源: windows.storage.streams.h IBufferVtbl（get_Capacity/get_Length/put_Length）
	slotBufferPutLength = 8

	// 源: windows.foundation.collections.h:538-553 IVectorView_impl —— 注意 GetAt 在 get_Size 之前，
	// 与「属性排在前面」的直觉相反；C 形态的 __FIVectorView_1_*Vtbl 是同一序，两处互证。
	slotVectorGetAt = 6
	slotVectorSize  = 7
)

// bgra8 是 BitmapPixelFormat_Bgra8 的取值。源: windows.graphics.imaging.h:1590
const bgra8 = 87

// roInitMultithreaded 给 RoInitialize 的多线程套间标志；本包全程用 MTA，
// 不做消息泵，因此不需要 STA。源: windows.combase.h RO_INIT_MULTITHREADED = 1
const roInitMultithreaded = 1
