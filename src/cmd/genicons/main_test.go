package main

// 生成器自身的两格围栏。它写的是四条交付路线里的三份位图与 favicon 那一行，
// 而 web 包那批 parity 围栏只比「盘上的资产 vs brandmark 现算」—— 那一条要有人先跑过 -write 才成立。
// 所以这里钉的是写盘这一步本身：路径与画法的配对、以及 CRLF 宿主文件的往返。

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/brandmark"
	"github.com/mowen/mowen-go/src/internal/iconres"
)

// 预期以「文件名 → 该画成哪一枚」的形式在这里**另写一遍**：
// 表里配错时两边就对不上，而只在表上自检的话任何配错都是自洽的。
//
// .syso 这一格只比「是不是由这张 .ico 生成的」——那枚组图标该落在几号，判据在
// src/internal/web 的 COFF 解析里按字面值 3 钉着；这里再抄一遍解析器只会跟着一起错。
func TestIconTargetTableDrawsTheRightMarkAtTheRightPath(t *testing.T) {
	ico := brandmark.EncodeICO()
	syso, err := iconres.Build(ico)
	if err != nil {
		t.Fatalf("现算 .syso 失败：%v", err)
	}
	want := map[string][]byte{
		"mowen-192.png":           brandmark.EncodePNG(brandmark.Render(192, false)),
		"mowen-512.png":           brandmark.EncodePNG(brandmark.Render(512, false)),
		"mowen-maskable-512.png":  brandmark.EncodePNG(brandmark.RenderFlat(512)),
		"mowen.ico":               ico,
		"rsrc_windows_amd64.syso": syso,
	}
	targets, err := iconTargets()
	if err != nil {
		t.Fatalf("iconTargets 报错：%v", err)
	}
	seen := map[string]bool{}
	for _, tg := range targets {
		base := filepath.Base(tg.path)
		exp, ok := want[base]
		if !ok {
			t.Fatalf("目标表里有没登记过的资产 %q：新增一条路线必须同时在这里写明它该画成什么样", base)
		}
		if !bytes.Equal(tg.data, exp) {
			t.Errorf("%s 生成的字节与预期画法不符（%s）：路径与画法配错了，跑一次 -write 就种下坏资产", base, tg.what)
		}
		seen[base] = true
	}
	for base := range want {
		if !seen[base] {
			t.Errorf("目标表里少了 %s：这条路线从此没人生成，而它不会自己变红", base)
		}
	}
}

var faviconTagRe = regexp.MustCompile(`(?m)^<link rel="icon"`)

// 手写的那一行：形状与颜色都故意与 brandmark 不同，重跑后必须被整行换掉。
const staleFavicon = `<link rel="icon" href="data:image/svg+xml,%3Csvg%3E%232F6FEB%3C/svg%3E">`

func writeHostShard(t *testing.T, root string, lines []string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(headShard))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("建夹具目录失败：%v", err)
	}
	// 分片在库里是 CRLF 的；这里必须照原样造夹具，否则 CRLF 往返那条路根本没被走到。
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o644); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	return p
}

func TestSyncFaviconReplacesTheStaleLineAndKeepsCRLF(t *testing.T) {
	root := t.TempDir()
	p := writeHostShard(t, root, []string{"<html>", staleFavicon, "</html>"})

	if err := syncFavicon(root, true); err != nil {
		t.Fatalf("syncFavicon 报错：%v", err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Contains(strings.ReplaceAll(body, "\r\n", ""), "\n") {
		t.Error("写回的分片里出现了裸 \\n：CRLF 没还原，下一次 git diff 会整篇重写")
	}
	got := faviconTagRe.FindAllString(body, -1)
	if len(got) != 1 {
		t.Fatalf("写回后有 %d 行 <link rel=\"icon\">，应为恰好 1 行", len(got))
	}
	if !strings.Contains(body, brandmark.FaviconLinkTag(faviconSize)) {
		t.Error("那一行没被换成 brandmark 算出来的记号")
	}
	// 阳性对照：换色后的旧值不许还留在文件里 —— 否则「Contains 到新行」可以在整篇没动时通过。
	if strings.Contains(body, staleFavicon) {
		t.Error("手写的旧 favicon 行还在：syncFavicon 没真的改写")
	}

	// 再跑一次应当是幂等的（幂等失败的表现是每次 build 前都要人肉确认这一行）。
	if err := syncFavicon(root, true); err != nil {
		t.Fatalf("第二次 syncFavicon 报错：%v", err)
	}
	again, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, raw) {
		t.Error("第二次写盘改变了文件：这一行不是不动点，资产永远差一次重生成")
	}
}

// 「找不到那行」和「找到两行」都必须报错退出：静默通过等于这条路线从此没人管。
func TestSyncFaviconFailsLoudlyOnWrongLineCount(t *testing.T) {
	cases := []struct {
		what  string
		lines []string
	}{
		{"没有 favicon 行", []string{"<html>", "</html>"}},
		{"有两行 favicon", []string{"<html>", staleFavicon, staleFavicon, "</html>"}},
	}
	for _, c := range cases {
		root := t.TempDir()
		writeHostShard(t, root, c.lines)
		if err := syncFavicon(root, true); err == nil {
			t.Errorf("%s：syncFavicon 居然成功了，这一路线就此没有生成者", c.what)
		}
	}
}
