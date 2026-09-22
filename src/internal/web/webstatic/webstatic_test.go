package webstatic

import (
	"testing"
	"testing/fstest"
)

func TestReadPrefersWholeFileWhenNoSplitDir(t *testing.T) {
	f := fstest.MapFS{"static/app.js": {Data: []byte("whole")}}
	got, err := Read(f, "static/app.js")
	if err != nil || string(got) != "whole" {
		t.Fatalf("无分片目录时应读整体文件，got=%q err=%v", got, err)
	}
}

func TestReadJoinsSplitPartsInNameOrder(t *testing.T) {
	f := fstest.MapFS{
		"static/split/app.js/02-b.js": {Data: []byte("B\n")},
		"static/split/app.js/01-a.js": {Data: []byte("A\n")},
		"static/split/app.js/10-c.js": {Data: []byte("C")},
		// 分片目录里再套目录不算分片
		"static/split/app.js/sub/x.js": {Data: []byte("IGNORE")},
	}
	got, err := Read(f, "static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "A\nB\nC" {
		t.Fatalf("分片应按文件名升序原样拼接，got=%q", got)
	}
}

func TestReadEmptySplitDirFallsBackToFile(t *testing.T) {
	f := fstest.MapFS{"static/style.css": {Data: []byte("x")}}
	got, err := Read(f, "static/style.css")
	if err != nil || string(got) != "x" {
		t.Fatalf("空/缺分片目录应回落到整体文件，got=%q err=%v", got, err)
	}
}

func TestReadMissingResourcePropagatesError(t *testing.T) {
	f := fstest.MapFS{}
	if _, err := Read(f, "static/nope.js"); err == nil {
		t.Fatal("两者都不存在时必须报错，否则静态处理器无法判定 404")
	}
}

func TestSplitDirOf(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"static/app.js", "static/split/app.js"},
		{"static/vendor/mermaid.min.js", "static/vendor/split/mermaid.min.js"},
		{"app.js", "split/app.js"},
	} {
		if got := SplitDirOf(tc.in); got != tc.want {
			t.Errorf("SplitDirOf(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}
