package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// ImageRef 一张随用户消息上传的图片引用。
//
// 持久化 / 前端展示用 Url（由后端 /uploads/* 静态服务）；
// 调用视觉模型时由 agent 把磁盘文件读成 base64 data: URL 填入 DataURL，
// 这样无论模型能否访问本机服务地址都能正确识别图片。
type ImageRef struct {
	// 后端存储 id（文件名，无扩展路径分隔符）。
	ID string `json:"id"`
	// 前端展示 / 模型回看用的服务地址，形如 /uploads/xxx.png。
	URL string `json:"url"`
	// 原始文件名（展示用）。
	Name string `json:"name"`
	// MIME，如 image/png。
	MIME string `json:"mime"`
	// 调模型时填充的 base64 data URL（不入库、不进展示 JSON）。
	DataURL string `json:"dataUrl"`
}

// ToJSON 对外展示 JSON（不含 dataUrl）。
func (im ImageRef) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", im.ID)
	o.Put("url", im.URL)
	o.Put("name", im.Name)
	o.Put("mime", im.MIME)
	return o
}

// ImageRefFromJSON 由 JSON 对象解析；nil 返回零值。
func ImageRefFromJSON(o jsonx.Object) ImageRef {
	r := ImageRef{}
	if o == nil {
		return r
	}
	r.ID = o.Str("id")
	r.URL = o.Str("url")
	r.Name = o.Str("name")
	r.MIME = o.Str("mime")
	r.DataURL = o.Str("dataUrl")
	return r
}
