// Command genicons 把 internal/brandmark 那枚记号落成四条交付路线用的资产。
//
// 跑法（仓库根）：
//
//	go run ./src/cmd/genicons            # 只报告哪些资产与代码不一致，不写盘
//	go run ./src/cmd/genicons -write     # 重算并写盘（PNG / ICO / favicon 那一行）
//
// 为什么要有这个命令、而不是直接改文件：图标有四份资产三种格式，手工维护的表现是
// 「改了形状，托盘换了，桌面图标还是旧的」—— 没有任何一处会报错。现在形状只在
// brandmark 里改一次，资产由这里重算，围栏（src/internal/web/static_icon_parity_test.go）
// 逐字节/逐像素比对盘上的资产与代码的输出，漏重生成 = 测试红。
//
// exe 的 .syso 现在也在这条线上（以前差一步外部工具 rsrc，见 internal/iconres 的说明）：
// 少跑一次 rsrc 与少跑一次本命令是同一件事，而编号这种「只有把窗口开起来才看得见」的
// 性质由 internal/iconres 定值、由围栏按字面值钉住。
//
// .syso 一旦生成就要**提交**：Go 的链接器在 Windows 构建时自动吃同目录的 .syso，
// 而 e2e 与打包脚本都只跑 `go build`、没有代码生成步骤 —— 靠"记得先跑一次"迟早漏。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mowen/mowen-go/src/internal/brandmark"
	"github.com/mowen/mowen-go/src/internal/iconres"
)

const (
	iconDir     = "src/internal/web/static/icons"
	headShard   = "src/internal/web/static/split/index.html/01-head-layout"
	icoPath     = "src/cmd/server/mowen.ico"
	sysoPath    = "src/cmd/server/rsrc_windows_amd64.syso"
	faviconSize = 32
)

// assetTarget 是「哪份图画到哪个路径」这一对配对本身。
type assetTarget struct {
	path string
	data []byte
	what string
}

// iconTargets 是四条交付路线里那三份位图容器、.ico 与 .syso 的写入表。
//
// 单列成函数是因为这张表本身要能被钉：web 包那批围栏比的是**盘上的资产**与 brandmark 的输出，
// 那条路要先有人跑过一次 -write 才有意义。表里把 192 的图画进 512 的路径、
// 或者把 maskable 那枚画成带留边的普通版，都是跑一次 -write 就把坏资产种下去了 ——
// 而盘上那份从此与代码一致，围栏全绿。所以配对关系得在这头单独有一格判据。
func iconTargets() ([]assetTarget, error) {
	ico := brandmark.EncodeICO()
	syso, err := iconres.Build(ico)
	if err != nil {
		return nil, fmt.Errorf("生成 %s 失败：%w", sysoPath, err)
	}
	return []assetTarget{
		{filepath.Join(iconDir, "mowen-192.png"), brandmark.EncodePNG(brandmark.Render(192, false)), "PWA 安装图标 192"},
		{filepath.Join(iconDir, "mowen-512.png"), brandmark.EncodePNG(brandmark.Render(512, false)), "PWA 安装图标 512"},
		{filepath.Join(iconDir, "mowen-maskable-512.png"), brandmark.EncodePNG(brandmark.RenderFlat(512)), "PWA maskable 512"},
		{icoPath, ico, "exe 文件图标（8 档尺寸）"},
		{sysoPath, syso, "exe 资源段（组图标在壳找的那个编号上）"},
	}, nil
}

func main() {
	write := flag.Bool("write", false, "写盘；不加这个开关只报告差异")
	root := flag.String("root", ".", "仓库根目录")
	flag.Parse()

	targets, err := iconTargets()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
	var changed int
	for _, t := range targets {
		p := filepath.Join(*root, t.path)
		old, err := os.ReadFile(p)
		switch {
		case err != nil && !os.IsNotExist(err):
			fmt.Fprintf(os.Stderr, "读 %s 失败：%v\n", p, err)
			os.Exit(1)
		case err == nil && string(old) == string(t.data):
			fmt.Printf("  一致  %-46s %7d 字节  %s\n", t.path, len(t.data), t.what)
		default:
			changed++
			fmt.Printf("  过期  %-46s 现算 %d 字节，盘上 %d 字节  %s\n", t.path, len(t.data), len(old), t.what)
			if *write {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					fmt.Fprintf(os.Stderr, "建目录失败：%v\n", err)
					os.Exit(1)
				}
				if err := os.WriteFile(p, t.data, 0o644); err != nil {
					fmt.Fprintf(os.Stderr, "写 %s 失败：%v\n", p, err)
					os.Exit(1)
				}
			}
		}
	}

	// favicon 是内联在 HTML 里的一整行，不是文件，所以单独比。
	if err := syncFavicon(*root, *write); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
	if !*write {
		if changed > 0 {
			fmt.Printf("\n有 %d 份资产与代码不同步：加 -write 重算\n", changed)
			os.Exit(1)
		}
		fmt.Printf("\n全部资产与 brandmark 一致\n")
		return
	}
	fmt.Printf("\n已写盘。%s 与 %s 都要跟着 Windows 构建提交（链接器自动吃同目录的 .syso）。\n", icoPath, sysoPath)
}

var faviconLine = regexp.MustCompile(`(?m)^<link rel="icon" href="data:image/svg\+xml,.*">$`)

// syncFavicon 把头部那一行 <link rel="icon"> 换成由几何算出来的那一枚。
//
// 两个细节各自对应一种静默失败：
//   - 分片是 CRLF，正则的 $ 在 "\r" 前面不成立 ⇒ 先把 \r 摘掉再匹配，写回时原样补回；
//   - 匹配不到必须报错退出，不能"没找到就算一致"—— 那等于这条路线从此没人管。
func syncFavicon(root string, write bool) error {
	p := filepath.Join(root, headShard)
	raw, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("读 %s 失败：%w", p, err)
	}
	crlf := strings.Contains(string(raw), "\r\n")
	body := string(raw)
	if crlf {
		body = strings.ReplaceAll(body, "\r\n", "\n")
	}
	want := brandmark.FaviconLinkTag(faviconSize)
	lines := strings.Split(body, "\n")
	hit := 0
	for i, l := range lines {
		if faviconLine.MatchString(l) {
			hit++
			if l == want {
				fmt.Printf("  一致  %-46s favicon（内联 SVG）\n", headShard)
				continue
			}
			changed := "过期"
			fmt.Printf("  %s  %-46s 现算:\n    %s\n    盘上是:\n    %s\n", changed, headShard, want, l)
			if write {
				lines[i] = want
			}
		}
	}
	switch {
	case hit == 0:
		return fmt.Errorf("%s 里找不到 <link rel=\"icon\"> 那一行：这一路线的资产没人生成（是标签页图标丢了，还是那行被改写了格式？）", headShard)
	case hit > 1:
		return fmt.Errorf("%s 里有 %d 行 favicon：浏览器取第一行，其余是死码，先删干净再生成", headShard, hit)
	}
	if write {
		out := strings.Join(lines, "\n")
		if crlf {
			out = strings.ReplaceAll(out, "\n", "\r\n")
		}
		if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
			return fmt.Errorf("写 %s 失败：%w", p, err)
		}
	}
	return nil
}
