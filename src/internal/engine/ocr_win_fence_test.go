//go:build windows

package engine

import (
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine/winocr"
)

// 本文件钉 windows 这一档**包装层**的四件事：构造失败不许换引擎、报错不许带包名、
// 未就绪不许回空结果、坐标换算不许串字段。
//
// 为什么和 ocr_windows_tier_test.go 分开写：那一本量的是「工厂有没有把档位路由对」，
// 判据只能靠引擎自报的名字；这一本量的是拿到句柄之后那几行包装。
// 更要紧的是「构造失败」那一路在装了识别器的机器上根本走不到——那本账对它只能沉默，
// 这里的判据本体（windowsOcrOf）可以直接喂一枚错误，于是那条承诺在任何机器上都被真验过。

// TestWindowsBuildFailureNeverBecomesLocal 钉「系统 OCR 造不出来」时的出口。
//
// 拦的改法：把 err 那一支改成 return NewOcrEngine()（或 return StubOcr{}）。
// 两者都不报错、都能跑，症状是「面板选了系统自带，实际在跑没装好的本地模型，
// 屏幕上明明有字却读不到」——从工具输出上看不出任何异常。
func TestWindowsBuildFailureNeverBecomesLocal(t *testing.T) {
	boom := "本机没有匹配当前用户语言的 OCR 识别器"
	e := windowsOcrOf(nil, errors.New(boom))
	if got := e.Name(); got != "misconfigured" {
		t.Fatalf("构造失败却拿到引擎 %q —— 必须是如实报错的那只，不能换成别的链", got)
	}
	if e.Available() {
		t.Fatal("构造失败还报可用")
	}
	_, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	if err == nil {
		t.Fatal("构造失败的引擎返回了无错误的空结果")
	}
	// 原因必须原样带到工具输出：用户靠它分清「该装语言包」还是「该换档位」。
	if !strings.Contains(err.Error(), boom) {
		t.Errorf("报错没带回构造期的原因：%v", err)
	}
}

// TestWindowsOcrNameCarriesRecognizerLanguage 钉引擎自报的名字里点名语言。
//
// 名字是这条链唯一的可见出口（工具输出的 engine 字段就是它）。只写 "windows" 不带语言，
// 用户与模型都分不清跑的是哪一枚识别器；而本机实测是 zh-Hans-CN，所以这一条有真值可比。
func TestWindowsOcrNameCarriesRecognizerLanguage(t *testing.T) {
	e := newWindowsOcr()
	if _, ok := e.(*windowsOcr); !ok {
		t.Skipf("本机没有可用的系统 OCR（%s），命名判据在这台机器上不适用", e.Name())
	}
	got := e.Name()
	if !strings.HasPrefix(got, "windows/") {
		t.Fatalf("引擎名 %q 没带语言后缀（应为 windows/<语言标签>）", got)
	}
	// 后缀必须来自引擎自报，不是抄来的常量：换了语言包的机器上它要跟着变。
	tag := winocrEngineTag(t)
	if tag != "" && got != "windows/"+tag {
		t.Errorf("引擎名后缀 %q 与 winocr 自报语言 %q 不符 —— 名字是拼出来的，不是读回来的", got, tag)
	}
}

// winocrEngineTag 现造一枚 winocr 引擎读它的语言标签（判据的分母，不是期望值）。
func winocrEngineTag(t *testing.T) string {
	t.Helper()
	e, err := winocr.New()
	if err != nil {
		t.Logf("读不到 winocr 语言（%v），后缀一致性这一半跳过", err)
		return ""
	}
	return e.LanguageTag()
}

// TestWindowsUnreadyEngineIsNotSilentlyUsable 钉「句柄没就绪」时 Recognize 必须是错误。
//
// 零值 windowsOcr 就是那条路径的形状（e 为 nil）。拦的改法：把 Available 那道闸删掉或
// 改成返回空结果——调用方会把「引擎没就绪」读成「这张图上没有字」，然后照空画面往下决策。
func TestWindowsUnreadyEngineIsNotSilentlyUsable(t *testing.T) {
	w := &windowsOcr{}
	if w.Available() {
		t.Error("零值包装层自称可用")
	}
	blocks, err := w.Recognize(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	if err == nil {
		t.Fatalf("未就绪的引擎返回了无错误的结果（%d 块）", len(blocks))
	}
	if !strings.Contains(err.Error(), "系统 OCR 不可用") {
		t.Errorf("报错没点名是哪一档坏了：%v", err)
	}
	// 反向那一半同样要量：闸写反（`if w.Available()`）时，可用的引擎会被这句「未就绪」挡死。
	// 只看正向那半条抓不到它——未就绪那一路另有 winocr 自己的一句同文错误兜着，两种写法都绿。
	// 喂 2x1 的纯透明图：只要求「这一句必须走得通」（不给错误），不要求它认出字来。
	if e, ok := newWindowsOcr().(*windowsOcr); ok {
		long, err := e.Recognize(image.NewRGBA(image.Rect(0, 0, 2, 1)))
		if err != nil {
			t.Fatalf("可用的系统 OCR 被包装层的可用性闸挡下：%v", err)
		}
		if len(long) != 0 {
			t.Fatalf("2x1 的纯透明图给出 %d 块（%q）—— 判据的分母不再可靠", len(long), long[0].Text)
		}
	}
}

// TestWindowsBlocksCarryThroughTheRightAxes 钉坐标换算逐字段落位，含最容易被串的两枚。
//
// 夹具刻意给一枚宽 30、高 10 的非方形块：方形块上 W/H 对调量不出来。
// Y 也单独给一个与 X 不同的值，防住「X 抄了两遍」这一类。
func TestWindowsBlocksCarryThroughTheRightAxes(t *testing.T) {
	got := windowsBlocks([]winocr.Block{{Text: "提交", X: 7, Y: 21, W: 30, H: 10}})
	if len(got) != 1 {
		t.Fatalf("一块进去 %d 块出来", len(got))
	}
	b := got[0]
	if b.Text != "提交" || b.X != 7 || b.Y != 21 || b.W != 30 || b.H != 10 {
		t.Fatalf("坐标串了：%+v（应 X=7 Y=21 W=30 H=10）", b)
	}
	// 空输入必须给非 nil 的空片：调用方按 len 判「有没有字」，nil 与空片在这里等价，
	// 但工具层把 blocks 直接编进 JSON 时 nil 会变成 null，前端按数组读会炸。
	if out := windowsBlocks(nil); out == nil {
		t.Error("空输入给回 nil，序列化出来是 null 而不是 []")
	}
}

// TestWindowsRecognizeErrorHasNoPackageName 钉报错文案不带包名。
//
// 这条错误会原样进工具输出给模型看：「winocr: 传入的图像是 nil」里的包名对模型和人
// 都是噪音，还会让人以为要去看某个第三方库。拦的改法：删掉剥前缀那一行。
func TestWindowsRecognizeErrorHasNoPackageName(t *testing.T) {
	e := newWindowsOcr()
	w, ok := e.(*windowsOcr)
	if !ok {
		t.Skipf("本机没有可用的系统 OCR（%s），剥包名这一行在这台机器上跑不到", e.Name())
	}
	_, err := w.Recognize(nil)
	if err == nil {
		t.Fatal("Recognize(nil) 返回了无错误的空结果")
	}
	if strings.Contains(err.Error(), "winocr") {
		t.Errorf("报错带着包名前缀（该剥掉）：%v", err)
	}
}
