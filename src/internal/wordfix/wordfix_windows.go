//go:build windows

package wordfix

import (
	"fmt"
	"sync"
	"time"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

// wordTimeout 一次收尾最多等多久。
//
// 60 秒是「冷启动 Word + 打开 + 排版 + 存回」的宽裕上限：实测一份十几页的中文报告在冷机
// 上约 2～4 秒。它不是性能指标，而是一条逃生口——Word 弹出一个没人看见的模态框（缺字体、
// 文档损坏提示等）时，调用方不能被它一起拖死。
const wordTimeout = 60 * time.Second

// wordMu 串行化整条收尾：COM 的 STA 与「一个 Word 实例一次只伺候一本文档」都要求这样，
// 而且并发拉起多个看不见的 WINWORD 对一台办公机来说是纯负担。
var wordMu sync.Mutex

// refreshFields 借本机 Word 刷新 path 里的所有域并原地存回（仅 Windows）。
//
// 为什么是 Fields.Update 而不是 TablesOfContents(1).Update：文档里除了目录，页眉页脚的
// PAGE / NUMPAGES 也都在 dirty 名单上，只刷目录会让下一次打开继续为页眉那句弹窗。
func refreshFields(path string) error {
	wordMu.Lock()
	defer wordMu.Unlock()

	// COM 调用必须落在同一个 OS 线程上，且它可能长时间不返回：这里开一条独立协程跑，
	// 主线程只等一个带超时的 channel。超时后不再碰那份临时文件——
	// 后台协程可能刚好写到一半，此时删文件反而制造出一份半成品。
	type ret struct{ err error }
	ch := make(chan ret, 1)
	go func() { ch <- ret{runWord(path)} }()
	select {
	case r := <-ch:
		return r.err
	case <-time.After(wordTimeout):
		return fmt.Errorf("等本机 Word 超过 %s 没有回话", wordTimeout)
	}
}

// runWord 真正的那段 COM 流程：开一份不可见的 Word、打开文档、刷新域、存回、关掉。
func runWord(path string) error {
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		return fmt.Errorf("COM 初始化失败：%w", err)
	}
	defer ole.CoUninitialize()

	unk, err := oleutil.CreateObject("Word.Application")
	if err != nil {
		// 没装 Word（或装有 WPS 的机器上没有 Word 这个 ProgID）走这一支：
		// 这不是错误，只是这一台机器做不了收尾，调用方按「原文件未改动」处理。
		return fmt.Errorf("本机没有可自动化的 Word：%w", err)
	}
	defer unk.Release()
	app, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return fmt.Errorf("Word 的自动化接口取不到：%w", err)
	}
	defer app.Release()
	// 任何一条退出路径都要把这个看不见的 Word 收掉：否则任务管理器里会慢慢堆起 WINWORD。
	defer oleutil.CallMethod(app, "Quit")

	if _, err := oleutil.PutProperty(app, "Visible", false); err != nil {
		return fmt.Errorf("Word 不接受 Visible=false：%w", err)
	}
	// DisplayAlerts=0（wdAlertsNone）：把「要不要更新」「文档正在使用」这类模态框一律按默认答。
	// 少了这一句，收尾会以一个没人能点的弹窗挂在后台，最后撞上 wordTimeout。
	oleutil.PutProperty(app, "DisplayAlerts", int32(0))

	vDocs, err := oleutil.GetProperty(app, "Documents")
	if err != nil {
		return fmt.Errorf("取不到 Word 的文档集合：%w", err)
	}
	docs := vDocs.ToIDispatch()
	defer docs.Release()

	vDoc, err := oleutil.CallMethod(docs, "Open", path)
	if err != nil {
		return fmt.Errorf("Word 打不开这份文件（可能正被占用）：%w", err)
	}
	doc := vDoc.ToIDispatch()
	defer doc.Release()

	vFields, err := oleutil.GetProperty(doc, "Fields")
	if err != nil {
		return fmt.Errorf("取不到文档的域集合：%w", err)
	}
	fields := vFields.ToIDispatch()
	defer fields.Release()
	if _, err := oleutil.CallMethod(fields, "Update"); err != nil {
		return fmt.Errorf("刷新域失败：%w", err)
	}

	if _, err := oleutil.CallMethod(doc, "Save"); err != nil {
		return fmt.Errorf("存回失败：%w", err)
	}
	// 已经存过了，关闭时带 wdDoNotSaveChanges(0)：再存一次没有意义，还会覆盖掉上面的时间戳判断。
	if _, err := oleutil.CallMethod(doc, "Close", int32(0)); err != nil {
		return fmt.Errorf("关闭文档失败：%w", err)
	}
	return nil
}
