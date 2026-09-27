package handler

import "testing"

// 桌面壳三件套的 Content-Type。
//
// 为什么单独钉：清单与 SW 都是新扩展名，走的是 mimeOf 的 default 分支就会拿到
// application/octet-stream —— 浏览器对 manifest 仍可能解析成功，于是问题一路潜伏到
// 某个内核严格按类型拒绝时才炸，而那时没人会想到是这里少了一行 case。
func TestMimeOfCoversPwaShellAssets(t *testing.T) {
	cases := []struct {
		name, want string
	}{
		{"manifest.webmanifest", "application/manifest+json; charset=utf-8"},
		{"MANIFEST.WEBMANIFEST", "application/manifest+json; charset=utf-8"},
		{"sw.js", "application/javascript; charset=utf-8"},
		{"icons/mowen-192.png", "image/png"},
		{"icons/mowen.svg", "image/svg+xml"},
		{"unknown.bin", "application/octet-stream"}, // 兜底分支不能被上面的新 case 挤掉
	}
	for _, tc := range cases {
		if got := mimeOf(tc.name); got != tc.want {
			t.Errorf("mimeOf(%q) = %q，期望 %q", tc.name, got, tc.want)
		}
	}
}
