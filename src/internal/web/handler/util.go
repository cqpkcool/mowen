// Package handler web 层各业务路由处理器（对应 Java com.mowen.chatroom.web.handler.*）。
//
// WorkerHandler 同时是 chat.ChatEngineOwner 的实现（桥接：把引擎回调接到具体依赖），
// 并按职责拆分子 handler：WorkerCrudHandler / ChatHandler / WorkerQueryHandler /
// TaskHandler / SessionHandler / FileHandler，由 WorkerHandler 统一编排注册。
package handler

import (
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

var log = common.LogOf("WorkerHandler")

// nowMs 当前毫秒时间戳。
func nowMs() int64 { return time.Now().UnixMilli() }

// rethrow 上抛 DAO / 下层错误，保留业务码。
//
// 已携带业务码的错误（BizError，如 NOT_FOUND / DUPLICATE_NAME / WORKER_IN_USE）原样抛出，
// 由 Router 映射成对应的 4xx；其余未知错误才包装成 INTERNAL（500）。
// Java 侧 DAO 直接抛 BizException 冒泡到 Router，天然保留状态码；Go 侧返回 error，
// 若一律包装成 INTERNAL 会把 404 / 409 误报成 500（例如会话二次删除）。
func rethrow(err error, msg string) {
	if err == nil {
		return
	}
	if common.AsBizError(err) != nil {
		panic(err)
	}
	panic(common.ErrInternal(msg, err))
}

// isBlank 判断字符串是否空白。
func isBlank(s string) bool { return strings.TrimSpace(s) == "" }

// firstNonBlank 返回第一个非空白字符串；全空返回 ""。
func firstNonBlank(strs ...string) string {
	for _, s := range strs {
		if !isBlank(s) {
			return s
		}
	}
	return ""
}

// nz 空指针字符串回退 ""。
//
// 零引用但保留：同名的另 4 份恒等包装（agent/guard、agent/impl、client/impl、tool/impl）
// 已连同调用点一起解包装，这一份是真做 nil 兜底，见 docs/project-function-map.md。
func nz(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// parseImages 从请求体 images 数组解析图片引用（仅取带有效 url 的项）。
func parseImages(arr jsonx.Array) []model.ImageRef {
	out := make([]model.ImageRef, 0, len(arr))
	for _, it := range arr.Objects() {
		ir := model.ImageRefFromJSON(it)
		if isBlank(ir.URL) {
			continue // 必须有可回看的地址
		}
		out = append(out, ir)
	}
	return out
}

// parseAttachments 从请求体 attachments 数组解析通用文件附件（仅取带有效 url 的项）。
func parseAttachments(arr jsonx.Array) []jsonx.Object {
	out := make([]jsonx.Object, 0, len(arr))
	for _, it := range arr.Objects() {
		url := it.Str("url")
		if isBlank(url) {
			continue
		}
		item := jsonx.NewObject()
		item.Put("id", it.Str("id"))
		item.Put("url", url)
		item.Put("name", it.Str("name"))
		item.Put("mime", it.Str("mime"))
		item.Put("size", it.Int("size"))
		item.Put("kind", it.Str("kind")) // image | file
		if c := it.Str("content"); c != "" {
			item.Put("content", c)
		}
		out = append(out, item)
	}
	return out
}

// parseImagesJSON 解析图片引用 JSON 数组字符串（task.ImagesJS → []model.ImageRef）。
func parseImagesJSON(js string) []model.ImageRef {
	out := make([]model.ImageRef, 0)
	if isBlank(js) {
		return out
	}
	arr := jsonx.ParseArray(js)
	if arr == nil {
		return out
	}
	for _, it := range arr.Objects() {
		ir := model.ImageRefFromJSON(it)
		if !isBlank(ir.URL) {
			out = append(out, ir)
		}
	}
	return out
}

// parseAttachmentsJSON 解析任务行里存的附件 JSON 数组（tasks.attachments_json）。
//
// 与 parseAttachments 的分工：那条读的是**请求体**（得防脏字段、挑结构），
// 这条读的是我们自己刚写进库的那份，原样还原即可——两处都重新校验一遍字段，
// 就多一个「入库时能用、重建时被拒」的分叉机会。
func parseAttachmentsJSON(js string) []jsonx.Object {
	if isBlank(js) {
		return nil
	}
	arr := jsonx.ParseArray(js)
	if arr == nil {
		return nil
	}
	return arr.Objects()
}

// clip 截断过长字符串（日志可读性）。
// clip 按**字符**截断（n<=0 时原样返回，避免误配把所有内容截成空串）。
//
// 【缺陷修复】早期用 s[:n] 按字节截断，中文提示词会被切在字符中间产生乱码。
func clip(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// itoa 整数转字符串。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	buf := []byte{}
	for n > 0 {
		buf = append([]byte{byte('0' + n%10)}, buf...)
		n /= 10
	}
	if neg {
		buf = append([]byte{'-'}, buf...)
	}
	return string(buf)
}
