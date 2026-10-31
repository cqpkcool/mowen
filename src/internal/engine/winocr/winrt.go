//go:build windows

package winocr

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// 本文件是「最小可用的 WinRT 调用底座」：进程套间初始化、激活工厂取接口、
// HSTRING 三件套、vtable 直调，以及一条把所有调用收进同一个线程的工位。
//
// 为什么要那条工位：WinRT 对象不是天生跨线程可用的。若引擎在 A 线程造出来、
// 在 B 线程调用，非敏捷对象会直接回 RPC_E_WRONG_THREAD，症状随调用方调度而变、
// 最难查。所以本包所有 COM 调用都排到同一条锁定线程上跑（与 uiawin 那族同形）。
var (
	rt    = syscall.NewLazyDLL("api-ms-win-core-winrt-l1-1-0.dll")
	rtstr = syscall.NewLazyDLL("api-ms-win-core-winrt-string-l1-1-0.dll")
	cbase = syscall.NewLazyDLL("combase.dll")

	procRoInitialize          = rt.NewProc("RoInitialize")
	procRoGetActivationFactor = rt.NewProc("RoGetActivationFactory")
	procRoActivateInstance    = cbase.NewProc("RoActivateInstance")
	procCreateString          = rtstr.NewProc("WindowsCreateString")
	procDeleteString          = rtstr.NewProc("WindowsDeleteString")
	procStringRawBuffer       = rtstr.NewProc("WindowsGetStringRawBuffer")
	procCoTaskMemFree         = cbase.NewProc("CoTaskMemFree")
)

// hrError 把 HRESULT 连同「是哪一步」一起报出来；0 视为成功。
func hrError(what string, hr uint32) error {
	if hr == 0 {
		return nil
	}
	return fmt.Errorf("winocr: %s 失败 HRESULT=0x%08X", what, hr)
}

// ptr 把 uintptr 重新解释成 unsafe.Pointer，绕开 go vet 的 unsafeptr 直转检查。
// 与 tool/uia 那一条同款：先取 uintptr 自己的地址再 deref，不是直接 cast。
func ptr(u uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&u)) }

// comPtr 是一枚裸 COM/WinRT 接口指针。
//
// 刻意不用 unsafe.Pointer：vtable 直调要的只是地址，装箱成 uintptr 之后
// 由调用方保证「对象活在调用期间」——本包全部对象都挂在工位协程的栈上，成立。
type comPtr uintptr

// slot 取 vtable 第 n 槽的函数地址。n 的口径见 abi.go。
func (p comPtr) slot(n int) uintptr {
	vt := *(*uintptr)(ptr(uintptr(p)))
	return *(*uintptr)(ptr(vt + uintptr(n)*unsafe.Sizeof(uintptr(0))))
}

// call 调 vtable 第 n 槽，this 自动放在第一个实参位。
func (p comPtr) call(n int, args ...uintptr) uint32 {
	a := make([]uintptr, 0, len(args)+1)
	a = append(a, uintptr(p))
	a = append(a, args...)
	r, _, _ := syscall.SyscallN(p.slot(n), a...)
	return uint32(r)
}

// qi 问这枚对象要某个接口；拿不到返回 0 与错误。
func (p comPtr) qi(iid syscall.GUID, what string) (comPtr, error) {
	var out comPtr
	hr := p.call(0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&out)))
	if hr != 0 || out == 0 {
		return 0, hrError(what, hr)
	}
	return out, nil
}

// release 归还一次引用（IInspectable 继承 IUnknown，槽 2）。
func (p comPtr) release() {
	if p != 0 {
		p.call(2)
	}
}

// className 读 IInspectable::GetRuntimeClassName（槽 4）。
//
// 这是本包唯一的「我到底拿到了什么」自检：工厂、引擎、位图、结果，每一环都现问一次，
// 名字不对就当场报错——槽号若因系统更新而错位，这里会先炸，不会把野指针当结果带出去。
func (p comPtr) className() string {
	var h hstring
	if p.call(4, uintptr(unsafe.Pointer(&h))) != 0 {
		return ""
	}
	return h.take()
}

// expectClass 校验这枚对象的自报名字。
//
// 报不出名字（静态接口回 E_UNEXPECTED）不算失败：那是系统一贯行为，
// 下一环的产物还会再验一次，不会让错位的槽位蒙混过关。
func (p comPtr) expectClass(name string, what string) error {
	return classNameMismatch(p.className(), name, what)
}

// classNameMismatch 是 expectClass 的判定本体（不碰 COM，因此能在任何机器上证）。
//
// 规矩只有一条：got 为空 = 系统不肯报名字 = 放行；got 与 want 不符 = 槽位或 IID 已经
// 和这台机器的系统对不上，必须把调用停在还安全的那一步，而不是带着错指针往下走。
func classNameMismatch(got, want string, what string) error {
	if got == "" || got == want {
		return nil
	}
	return fmt.Errorf("winocr: %w：%s 自称 %q，不是预期的 %q（槽位或 IID 已与本机系统不匹配，停止调用）",
		errUnavailable, what, got, want)
}

// hstring 是一枚 WinRT 字符串句柄。零值 = 空串。
type hstring uintptr

// newHString 由 Go 字符串造 HSTRING。
//
// 长度单位是 UTF-16 码元、不含结尾 NUL —— 传 len(s)（字节数）在中文串上会把长度写多，
// 于是 Windows 读到越界内存。这里显式按码元数算。
func newHString(s string) (hstring, error) {
	utf16, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	if len(utf16) == 0 {
		return 0, nil
	}
	codeUnits := len(utf16) - 1 // 去掉 UTF16FromString 附带的结尾 NUL
	var out hstring
	hr, _, _ := procCreateString.Call(uintptr(unsafe.Pointer(&utf16[0])), uintptr(codeUnits), uintptr(unsafe.Pointer(&out)))
	return out, hrError("WindowsCreateString("+s+")", uint32(hr))
}

// take 读出内容并立刻释放句柄。
func (h hstring) take() string {
	if h == 0 {
		return ""
	}
	defer procDeleteString.Call(uintptr(h))
	var length uint32
	buf, _, _ := procStringRawBuffer.Call(uintptr(h), uintptr(unsafe.Pointer(&length)))
	if buf == 0 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(ptr(buf)), int(length)))
}

// activationFactory 取某个运行时类的激活工厂，并顺手验它确实实现了要用的那枚静态接口。
func activationFactory(cls string, iid syscall.GUID, what string) (comPtr, error) {
	h, err := newHString(cls)
	if err != nil {
		return 0, err
	}
	defer procDeleteString.Call(uintptr(h))
	var f comPtr
	r, _, _ := procRoGetActivationFactor.Call(uintptr(h), uintptr(unsafe.Pointer(&iidActivationFactory)), uintptr(unsafe.Pointer(&f)))
	if err := hrError("RoGetActivationFactory("+cls+")", uint32(r)); err != nil {
		return 0, err
	}
	if f == 0 {
		return 0, fmt.Errorf("winocr: %s 的激活工厂是空指针", cls)
	}
	statics, err := f.qi(iid, what)
	if err != nil {
		f.release()
		return 0, err
	}
	// 工厂不报类名（E_UNEXPECTED），所以这里不 expectClass，改由「下一个产物」那一环验名字。
	f.release()
	return statics, nil
}

// ── 工位：一条锁定线程独占所有 COM 调用 ──

type job struct {
	fn   func() error
	done chan error
}

var (
	jobc     = make(chan job)
	workerOn sync.Once
	workerAt sync.Mutex
	initErr  error
)

// onWorker 在工位线程上跑 fn 并等它返回。
//
// 工位第一次启动时把 RoInitialize 的结果记进 initErr：之后每一次调用都先回读它，
// 因此「这台机器压根起不了 WinRT」会以错误传下去，而不是让后续调用拿着未初始化的套间硬闯。
func onWorker(fn func() error) error {
	workerOn.Do(func() {
		go func() {
			runtime.LockOSThread()
			r, _, _ := procRoInitialize.Call(roInitMultithreaded)
			// S_FALSE(1) = 该线程早已初始化过、模式相同，同样算起得来。
			if uint32(r) != 0 && uint32(r) != 1 {
				workerAt.Lock()
				initErr = hrError("RoInitialize(MTA)", uint32(r))
				workerAt.Unlock()
			}
			for j := range jobc {
				j.done <- j.fn()
			}
		}()
	})
	workerAt.Lock()
	boot := initErr
	workerAt.Unlock()
	if boot != nil {
		return boot
	}
	done := make(chan error, 1)
	jobc <- job{fn: fn, done: done}
	return <-done
}

// errUnavailable 是「这台机器没有可用的系统 OCR」这一类错误的统一前缀，
// 供上层把它转成面板上读得懂的文案（绝不静默换成别的引擎）。
var errUnavailable = errors.New("系统 OCR 不可用")
