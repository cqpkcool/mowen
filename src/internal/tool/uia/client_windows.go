//go:build windows

package uia

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ───────────────────────── COM / UIA 绑定（仅 stdlib + x/sys/windows，零 cgo） ─────────────────────────
//
// 源对照：C:\Users\alen\Desktop\demo\python\wxbot\internal\winapi\uia_windows.go
// vtable 槽位号取自 UIAutomationClient.h，按接口成员顺序硬编码——
// 这条链一旦槽位写错，调用方拿到的是 E_NOINTERFACE 这种「什么都没发生」的 HRESULT，
// 很难从外部症状反推；改槽位时务必同步改注释里那个成员名。

var (
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	oleaut32 = windows.NewLazySystemDLL("oleaut32.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")

	pCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	pCoUninitialize   = ole32.NewProc("CoUninitialize")
	pCoCreateInstance = ole32.NewProc("CoCreateInstance")
	pSysFreeString    = oleaut32.NewProc("SysFreeString")

	pSetCursorPos = user32.NewProc("SetCursorPos")
	pSendInput    = user32.NewProc("SendInput")
)

// guid 与 Win32 GUID 二进制兼容（16 字节，按 D1/D2/D3/D4 行优先）。
type guid struct {
	D1 uint32
	D2 uint16
	D3 uint16
	D4 [8]byte
}

// CLSID_CUIAutomation / IID_IUIAutomation 字面值来自 UIAutomationClient.h。
// 任何改动都直接打断 CoCreateInstance，没有可观察的中间态——别动。
var (
	clsidCUIAutomation = guid{0xff48dba4, 0x60ef, 0x4201, [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iidIUIAutomation   = guid{0x30cbe57d, 0xd9d0, 0x452a, [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
)

// ptr 把 uintptr 重新解释成 unsafe.Pointer，绕开 go vet 的 unsafeptr 直转检查。
// 与 nuphus/globalLock 那一条同款；这条技巧是「先经指针的地址再 deref」，不是直接 cast。
func ptr(u uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&u)) }

// vcall 走 COM vtable 第 slot 个槽位。所有 args 已经按 ABI 顺序排好，第一个固定是 this。
func vcall(obj uintptr, slot int, args ...uintptr) uintptr {
	vt := *(*uintptr)(ptr(obj))
	fn := *(*uintptr)(ptr(vt + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

// release IUnknown::Release（slot 2）。
func release(obj uintptr) {
	if obj != 0 {
		vcall(obj, 2)
	}
}

// bstrToString 把 BSTR 拷成 Go 字符串并通过 SysFreeString 释放；上限 64K 字符（防御超长名字打挂遍历）。
func bstrToString(b uintptr) string {
	if b == 0 {
		return ""
	}
	var s []uint16
	for i := uintptr(0); i < 1<<16; i++ {
		c := *(*uint16)(ptr(b + i*2))
		if c == 0 {
			break
		}
		s = append(s, c)
	}
	pSysFreeString.Call(b)
	return syscall.UTF16ToString(s)
}

// ───────────────────────── 客户端：常驻 STA worker ─────────────────────────

// client 一条 LockOSThread 协程持有 COM STA + IUIAutomation + 视图 walker。
//
// 所有元素访问必须在 Do 闭包内发生；Do 返回时 arena 里所有元素自动 Release。
// 这是 UIA 这条链的硬约束：IUIAutomationElement 的接口指针绑在创建它的那条 apartment 上，
// 跨线程持有就会得到 RPC_E_WRONG_THREAD。
type client struct {
	jobs   chan func()
	auto   uintptr
	walker uintptr
	arena  []uintptr
	closed bool
	mu     sync.Mutex
}

// newClient 起一条 worker：CoInitializeEx(STA) + CoCreateInstance(CUIAutomation) + 取视图 walker。
//
// raw=false 走 ControlView（slot 14），raw=true 走 RawView（slot 16）。两个 walker 不可互相替换：
// 一次 worker 一旦选定视图，整棵遍历树就在那个视图里——所以进程级单例要起两条 worker（见 pick）。
func newClient(raw bool) (*client, error) {
	c := &client{jobs: make(chan func())}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// dwInitMode=0 == COINIT_APARTMENTTHREADED(STA)。
		// RPC_E_CHANGED_MODE(0x80010106) 容忍：本协程是新起的、COM 没在这条线程切过模型；
		// 这条返回值只在「同一线程已经被前一段代码改成别的模型」时出现，留作防御。
		if hr, _, _ := pCoInitializeEx.Call(0, 0); int32(hr) < 0 && uint32(hr) != 0x80010106 {
			ready <- fmt.Errorf("CoInitializeEx: 0x%x", uint32(hr))
			return
		}
		defer pCoUninitialize.Call()
		hr, _, _ := pCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, 1, // 1 == CLSCTX_INPROC_SERVER
			uintptr(unsafe.Pointer(&iidIUIAutomation)),
			uintptr(unsafe.Pointer(&c.auto)),
		)
		if int32(hr) < 0 || c.auto == 0 {
			ready <- fmt.Errorf("CoCreateInstance(CUIAutomation): 0x%x", uint32(hr))
			return
		}
		slot := 14 // IUIAutomation::get_ControlViewWalker
		if raw {
			slot = 16 // IUIAutomation::get_RawViewWalker
		}
		if hr := vcall(c.auto, slot, uintptr(unsafe.Pointer(&c.walker))); int32(hr) < 0 {
			ready <- fmt.Errorf("get_*ViewWalker(raw=%v): 0x%x", raw, uint32(hr))
			return
		}
		ready <- nil
		for job := range c.jobs {
			job()
		}
		release(c.walker)
		release(c.auto)
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return c, nil
}

// Close 关停 worker 协程（关闭 jobs 通道 → 那条线程在循环退出后 Release walker/auto + CoUninitialize）。
//
// 幂等：第二次 Close 走 recover 静默返回。这一族对收尾的容忍就是「不再放第二道闸」——
// Shutdown 那层已经有 closeOnce，client 这层的 recover 只防「同一个 client 被外部显式二次关」。
func (c *client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	defer func() { _ = recover() }()
	close(c.jobs)
}

// Do 把 fn 派发到 worker 协程上执行；fn 里通过 wrap 出来的所有元素在 Do 返回前自动 Release。
//
// 派发本身（jobs <- ...）也可能 panic：通道已被 Close 关掉。
// 这一层用 defer + recover 把那条 panic 如实转成 error 交回 caller，而不是把它外抛给注册表的 recover。
func (c *client) Do(fn func() error) error {
	done := make(chan error, 1)
	defer func() {
		if r := recover(); r != nil {
			// 通道已关：client 已经被 Shutdown，调用方收到这条错误，不要永远等。
			done <- fmt.Errorf("uia 派发失败（worker 已关停？）: %v", r)
		}
	}()
	c.jobs <- func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("uia panic: %v", r)
			}
			for _, p := range c.arena {
				release(p)
			}
			c.arena = c.arena[:0]
		}()
		done <- fn()
	}
	return <-done
}

// ───────────────────────── 元素句柄（只在 Do 闭包内有效） ─────────────────────────

// element 一个 UIA 元素句柄；p 是 IUIAutomationElement 的 vtable 指针。
type element struct {
	c *client
	p uintptr
}

// wrap 把外部交回来的 IUIAutomationElement* 登记进 arena 并包成 *element。
func (c *client) wrap(p uintptr) *element {
	if p == 0 {
		return nil
	}
	c.arena = append(c.arena, p)
	return &element{c: c, p: p}
}

// fromHwnd IUIAutomation::ElementFromHandle = slot 6。
func (c *client) fromHwnd(h uintptr) (*element, error) {
	var out uintptr
	if hr := vcall(c.auto, 6, h, uintptr(unsafe.Pointer(&out))); int32(hr) < 0 || out == 0 {
		return nil, fmt.Errorf("ElementFromHandle(hwnd=%d): 0x%x", h, uint32(hr))
	}
	return c.wrap(out), nil
}

// bstr 走「slot 取一个 BSTR 出参」的统一形状。失败回 ""，由调用方按字段语义决定要不要报错。
func (e *element) bstr(slot int) string {
	var b uintptr
	if hr := vcall(e.p, slot, uintptr(unsafe.Pointer(&b))); int32(hr) < 0 {
		return ""
	}
	return bstrToString(b)
}

func (e *element) name() string         { return e.bstr(23) } // IUIAutomationElement::get_CurrentName
func (e *element) automationID() string { return e.bstr(29) } // get_CurrentAutomationId
func (e *element) class() string        { return e.bstr(30) } // get_CurrentClassName

func (e *element) controlType() int {
	var v int32
	vcall(e.p, 21, uintptr(unsafe.Pointer(&v))) // get_CurrentControlType
	return int(v)
}

func (e *element) rect() Rect {
	var r Rect
	vcall(e.p, 43, uintptr(unsafe.Pointer(&r))) // get_CurrentBoundingRectangle
	return r
}

func (e *element) offscreen() bool {
	var v int32
	vcall(e.p, 38, uintptr(unsafe.Pointer(&v))) // get_CurrentIsOffscreen
	return v != 0
}

// setFocus IUIAutomationElement::SetFocus = slot 3。
//
// 与「Invoke/Value/Toggle」那种 pattern-based 操作相比，SetFocus 是元素本体上的方法，
// 不依赖 provider 实现 IUIAutomation*Pattern 接口——微信那种自绘 provider 也基本都接得住。
func (e *element) setFocus() error {
	if hr := vcall(e.p, 3); int32(hr) < 0 {
		return fmt.Errorf("SetFocus: 0x%x", uint32(hr))
	}
	return nil
}

// children 返回直接子元素（按当前视图）。
// walker 槽位：IUIAutomationTreeWalker::GetFirstChildElement = 4 / GetNextSiblingElement = 6。
func (e *element) children() []*element {
	var out []*element
	var cur uintptr
	if hr := vcall(e.c.walker, 4, e.p, uintptr(unsafe.Pointer(&cur))); int32(hr) < 0 {
		return nil
	}
	for cur != 0 {
		el := e.c.wrap(cur)
		out = append(out, el)
		var next uintptr
		if hr := vcall(e.c.walker, 6, cur, uintptr(unsafe.Pointer(&next))); int32(hr) < 0 {
			break
		}
		cur = next
	}
	return out
}

// snapOf 把一份 element 拷成平台无关的快照；必须在 Do 闭包内调（arena 还没释放）。
func (e *element) snapOf(depth int, path string) Snap {
	ct := e.controlType()
	return Snap{
		Depth:        depth,
		Path:         path,
		Name:         e.name(),
		Class:        e.class(),
		ControlType:  ct,
		TypeName:     controlTypeName(ct),
		AutomationID: e.automationID(),
		Rect:         e.rect(),
		Offscreen:    e.offscreen(),
	}
}

// ───────────────────────── 进程级单例 ─────────────────────────

// 进程内共享两条 client：控件视图 + 原始视图。
//
// 不能合成一条 + 每次切换视图：IUIAutomation 上 walker 是一次性 Get 出来的指针，
// 想换视图要么销毁整条 apartment 重来（贵且会让并发调用看到中途失效），
// 要么各起一条带固定视图的 worker 让调用方按 raw 标志挑——后者实现简单且天然并发安全。
// 两条 worker 各占一条 LockOSThread 协程；冷启 ~5ms、空载不耗 CPU。
var (
	pickOnce   sync.Once
	controlCli *client
	controlErr error
	rawCli     *client
	rawErr     error
	closeOnce  sync.Once
)

func pick(raw bool) (*client, error) {
	pickOnce.Do(func() {
		controlCli, controlErr = newClient(false)
		rawCli, rawErr = newClient(true)
	})
	if raw {
		return rawCli, rawErr
	}
	return controlCli, controlErr
}

// Shutdown 释放两条常驻 worker，由宿主收尾链调用一次（见 internal/tool/factory.go 的 ShutdownUIA）。
//
// 不调也不会出大事——进程在退、COM apartment 随线程终止——但 Close 是这一族「打开/关闭」对称契约，
// 留着不调就是漏；与 nuphus.Shutdown 同语义。第二次走 closeOnce 直接返回。
func Shutdown() {
	closeOnce.Do(func() {
		if controlCli != nil {
			controlCli.Close()
		}
		if rawCli != nil {
			rawCli.Close()
		}
	})
}

// ───────────────────────── SendInput 物理点击（独立一份让本包自足，与 nuphus/desktop_windows.go 同形） ─────────────────────────

// mouseInput 与 Win32 MOUSEINPUT 二进制兼容（dx/dy/mouseData/flags/time/dwExtraInfo）。
type mouseInput struct {
	Dx        int32
	Dy        int32
	MouseData int32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

// input 对应 Windows INPUT：Type(4) + 4 字节对齐填充 + 24 字节联合（MOUSEINPUT/KEYBDINPUT/HARDWAREINPUT 共享）。
type input struct {
	Type uint32
	_    uint32
	Data [24]byte
}

func (in *input) mouse() *mouseInput { return (*mouseInput)(unsafe.Pointer(&in.Data[0])) }

const (
	inputMouse            = 0
	mouseEventFLeftDown   = 0x0002
	mouseEventFLeftUp     = 0x0004
	mouseEventFRightDown  = 0x0008
	mouseEventFRightUp    = 0x0010
	mouseEventFMiddleDown = 0x0020
	mouseEventFMiddleUp   = 0x0040
)

func sendInputs(inputs []input) {
	if len(inputs) == 0 {
		return
	}
	pSendInput.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		uintptr(unsafe.Sizeof(input{})),
	)
}

func mouseEvent(flags uint32) {
	var in input
	in.Type = inputMouse
	m := in.mouse()
	// ABSOLUTE 标志位（0x8000）不放：SendInput 的 dx/dy 走相对模式，
	// 与 desktop_mouse 一致地把坐标当 SCREEN 绝对坐标看（因为先 SetCursorPos 已落点）。
	m.Flags = flags
	sendInputs([]input{in})
}

// clickAt 把光标移到 (x, y) + 按下/抬起；button ∈ {"left","right","middle"}，double=true 走两次。
//
// 与 nuphus/desktop_windows.go 的 sendMouseClick 同形，但坐标由调用方（UIA 的 rect 中心）算好。
// 中间 20ms 的睡眠让 SetCursorPos 真的把光标落到目标——少了这一步的话，
// 在某些远程会话里 down/up 会落在上一帧的光标位置上。
func clickAt(x, y int, button string, double bool) {
	pSetCursorPos.Call(uintptr(x), uintptr(y))
	time.Sleep(20 * time.Millisecond)
	var down, up uint32
	switch button {
	case "right":
		down, up = mouseEventFRightDown, mouseEventFRightUp
	case "middle":
		down, up = mouseEventFMiddleDown, mouseEventFMiddleUp
	default:
		down, up = mouseEventFLeftDown, mouseEventFLeftUp
	}
	mouseEvent(down)
	mouseEvent(up)
	if double {
		time.Sleep(50 * time.Millisecond)
		mouseEvent(down)
		mouseEvent(up)
	}
}
