// Package iconres 把 brandmark 画好的那枚 .ico 装进 Windows 的资源文件（.syso）。
//
// 为什么不是一句 `rsrc -ico ...` 就完事（那是这一族前一代的做法）：编号。Windows 的图标资源
// 分两层 —— RT_ICON 放每张位图、RT_GROUP_ICON 放「这套尺寸叫几号」。Wails 给窗口取图标时
// 写死了 **3 号组图标**（internal/frontend/desktop/windows/window.go 里的
// NewIconFromResource(GetAppInstance(), AppIconID)，而 winc/app.go 把 AppIconID 定为 3，
// 注释里说那是 rsrc 的惯例）。实测两台都对不上：rsrc 把组图标放在 **1** 号，于是
// wails 取不到图标、标题栏与任务栏退回系统默认那枚 —— 窗口照开、日志照绿、构建照成功，
// 只有人眼看得出。编号由调用方定死、判据在测试里按字面值钉住，这条差价才有人守。
//
// 顺带把「跑一次外部工具」从交付步骤里删掉：漏跑 rsrc 与漏跑本命令现在是同一件事，
// 而 .syso 与 .ico 的关系由 src/internal/web 那批图标围栏逐条比（每张图的字节都在资源里、
// 组图标在 3 号），不是比时间戳。
package iconres

import (
	"bytes"
	"fmt"

	"github.com/tc-hib/winres"
)

// IconGroupID 是组图标（RT_GROUP_ICON）的编号，也就是壳取图标时找的那个号。
//
// 这个常量的值必须与 Wails 写死的 3 同值，而**不是**由测试引用它来证明同值 —— 那样
// 改坏它两边一起绿。判据住在 src/internal/web/static_icon_parity_test.go，按字面值比。
const IconGroupID = uint16(3)

// Build 把 .ico 的字节原样搬进一份 amd64 的 COFF 资源目标文件。
//
// 「原样」是要紧的性质：winres 解析 .ico 后逐张搬运位图数据，不重编码，所以围栏可以拿
// .ico 里每张图的字节在 .syso 里做子串比对，从而证明盘上这份确实是用这张 .ico 生成的。
// 输出对同一份输入是逐字节确定的（实测两次运行 sha1 相同），但比字节不是判据的口径 ——
// COFF 头会随工具链变，那会把一次无关升级变成一片假红。
func Build(ico []byte) ([]byte, error) {
	icon, err := winres.LoadICO(bytes.NewReader(ico))
	if err != nil {
		return nil, fmt.Errorf("读 .ico 失败：%w", err)
	}
	var rs winres.ResourceSet
	if err := rs.SetIcon(winres.ID(IconGroupID), icon); err != nil {
		return nil, fmt.Errorf("装图标失败：%w", err)
	}
	var out bytes.Buffer
	if err := rs.WriteObject(&out, winres.ArchAMD64); err != nil {
		return nil, fmt.Errorf("写 COFF 失败：%w", err)
	}
	return out.Bytes(), nil
}
