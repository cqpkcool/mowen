/*
 * Windows + MinGW 链接 MuPDF 静态库缺的那一个符号：__intrinsic_setjmpex。
 *
 * go-fitz 随包带的 libs/libmupdf_windows_amd64.a 用 MinGW 链接会报
 *   undefined reference to `__intrinsic_setjmpex'
 * 那是 setjmp 在 MSVC 那一侧的内建名；这份库是 MSVC 工具链编的，
 * 而 MinGW 只在 setjmp.h 里把它声明成宏或内联，不给可链接的符号。
 *
 * ── 为什么这里必须用 jmp，不能写成 C 函数转发 ────────────────────────────
 * 最早写成这样：
 *     int __intrinsic_setjmpex(jmp_buf b, void *f) { return _setjmp(b, f); }
 * 链接过去了，正常 PDF 也读得出来，但**遇到坏 PDF 会直接把进程打挂**
 * （实测：Exception 0xc0000005，崩在 fitz 打开文档那一步）。
 *
 * 根因是 setjmp 的语义约束：setjmp 保存的是「调用它的那一帧」的返回地址与栈指针，
 * longjmp 必须跳回**那一帧**。包一层 C 函数之后，_setjmp 保存的是这个包装函数自己的帧；
 * 等 MuPDF 在某处 fz_throw 触发 longjmp 时，包装函数早就返回了，于是跳回一个已经销毁的
 * 栈帧——未定义行为，实测就是访问违例。
 *
 * 而 jmp 是尾跳转，不新建栈帧：跳进 _setjmp 时，栈上还是 MuPDF 那一帧的返回地址，
 * 参数寄存器也没动，与「MuPDF 直接 call _setjmp」完全等价。
 * 这正是链接器 --defsym,__intrinsic_setjmpex=_setjmp 的做法——实测它能在坏 PDF 上
 * 优雅报错而不是崩溃；本文件只是把同一个别名搬进包里，免得每个构建入口都记得带那个参数。
 *
 * ── 为什么不写在 cgo 的 LDFLAGS 里 ──────────────────────────────────────
 * Go 对 #cgo LDFLAGS 有白名单，-Wl,--defsym 这类被判 invalid flag 直接拒绝编译；
 * 而走 CGO_LDFLAGS 环境变量，就得让每一个构建入口（开发、打包、CI）都记得带上它，
 * 漏一个就是「这台机器编不过」，那种失败最难查。
 *
 * 本文件扩展名必须是大写 .S：小写的 .s 会被当成 Plan 9 汇编，大写的才交给 C 编译器预处理后汇编。
 */

#if defined(_WIN64) || defined(_WIN32)

	.text
	.globl	__intrinsic_setjmpex

__intrinsic_setjmpex:
	jmp	_setjmp

#endif
