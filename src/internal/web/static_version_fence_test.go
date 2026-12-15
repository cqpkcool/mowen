package web

// 静态资源版本号围栏：防止「改了分片却忘了 bump ?v=」。
//
// 上一轮真出过一次：v3 的 bump（13:41）早于 16x-workflow-runs-ops.js 的最后改动（13:46），
// 浏览器拿到的是旧 app.js。那次靠服务重启时 ETag 里的启动时间变化兜住了，但版本号口径
// 已经失真——版本号本来就该是「这一批静态资源的代次」，不能靠重启救。
//
// 判据取「版本里的日期 >= 所有分片文件里最新的修改日期」，而不是比对某个写死的字面量：
// 后者每次改动都要人肉改测试，等于把围栏变成又一个容易忘的地方。

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func TestStatic_CacheBustVersionCoversNewestShard(t *testing.T) {
	tail := readRepoFile(t, "static/split/index.html/04-modal-config-tail")
	head := readRepoFile(t, "static/split/index.html/01-head-layout")
	appRe := regexp.MustCompile(`app\.js\?v=(\d{8})v(\d+)`)
	cssRe := regexp.MustCompile(`style\.css\?v=(\d{8})v(\d+)`)
	a := appRe.FindStringSubmatch(tail)
	c := cssRe.FindStringSubmatch(head)
	if a == nil || c == nil {
		t.Fatal("app.js / style.css 的 ?v= 版本号有一个读不出来（改了形状？）")
	}
	if a[1] != c[1] || a[2] != c[2] {
		t.Fatalf("app.js=%sv%s 与 style.css=%sv%s 不同代：两份资源一半新一半旧", a[1], a[2], c[1], c[2])
	}

	newest := time.Time{}
	var newestPath string
	err := filepath.Walk("static/split", func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return err
		}
		if info.ModTime().After(newest) {
			newest, newestPath = info.ModTime(), path
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历静态分片失败：%v", err)
	}
	if newest.IsZero() {
		t.Fatal("一个分片都没找到：围栏在空集上假绿")
	}
	want := newest.Format("20060102")
	if a[1] < want {
		t.Fatalf("版本号日期 %s 早于最新分片 %s 的修改日 %s：改了静态资源却没 bump ?v=，浏览器会拿到旧缓存",
			a[1], newestPath, want)
	}
}
