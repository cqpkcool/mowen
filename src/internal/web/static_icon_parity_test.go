package web

// 品牌记号的四条交付路线一致性围栏。
//
// 这一族缺陷的表现从来不是报错，而是「同一个应用在桌面上有四种样子」：
// 托盘一枚、任务栏一枚、浏览器标签一枚、资源管理器里又一枚。历史上它已经发生了一次 ——
// 托盘用代码画的 #4A86E8 几何 M，而 favicon 与 PWA 安装图标是手写的 #2F6FEB 字体 M，
// 两处各自维护了两年谁也没发现，因为没有任何一条判据把它们放在一起比。
//
// 现在形状只有一处定义（internal/brandmark），资产由 cmd/genicons 从它重算，这里钉的是：
//  1. 盘上的每一份资产，逐像素/逐字节等于现在重算出来的那一份（漏重生成 = 红）；
//  2. exe 的 .syso 里装的就是 .ico 里那 8 张图（改了 .ico 忘了重算 = 红）；
//  3. 组图标在**壳去取的那个编号**上（这一格是桌面壳开出来没有图标那次的出处）；
//  4. 品牌色与前端主题的 --accent 是同一个值（换了主题色忘了换记号 = 红）；
//  5. 托盘那条由代码给出字节、盘上没有独立资产的路线还接在共享记号上（且不再自己现画）。
//
// 判据口径：位图比**像素**、容器比**字节**。PNG 的编码字节会随 Go 工具链的编码器实现变，
// 拿字节比资产会让一次无关升级变成一片假红；而「.syso 与 .ico 同一批」比的是原样搬运的字节，
// 那正是它该有的性质。资源**编号**比的是解析出来的目录树，不是字节 —— 编号是语义，
// COFF 的排布细节（对齐、符号表）变了不该红。

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/brandmark"
)

// 四条路线的资产位置。集中一张表，是为了让「新加一条路线」必须同时在这里登记 ——
// 加完不登记的后果是那枚图标没人管，而它不会自己变红。
var (
	pwaPngAssets = []struct {
		rel  string
		size int
		flat bool // maskable 那一枚是满幅版本
	}{
		{"src/internal/web/static/icons/mowen-192.png", 192, false},
		{"src/internal/web/static/icons/mowen-512.png", 512, false},
		{"src/internal/web/static/icons/mowen-maskable-512.png", 512, true},
	}
	icoRel  = "src/cmd/server/mowen.ico"
	sysoRel = "src/cmd/server/rsrc_windows_amd64.syso"
)

func readRepoBytes(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRootOf(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v（这份资产没进库、或路径改了没同步到这里）", rel, err)
	}
	return b
}

// 1a 三枚 PWA 图标必须就是 brandmark 现在画的那一枚。
func TestStaticPwaIconsAreTheBrandMark(t *testing.T) {
	for _, a := range pwaPngAssets {
		raw := readRepoBytes(t, a.rel)
		im, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s 解不开：%v", a.rel, err)
		}
		var want image.Image
		if a.flat {
			want = brandmark.RenderFlat(a.size)
		} else {
			want = brandmark.Render(a.size, false)
		}
		if got := im.Bounds(); got.Dx() != a.size || got.Dy() != a.size {
			t.Fatalf("%s 实际 %v，应为 %d×%d", a.rel, got, a.size, a.size)
		}
		if bad := countPixelDiff(im, want, a.size, 0); bad > 0 {
			t.Errorf("%s 与 brandmark 现算结果差 %d 个像素：形状改了没重生成（跑 go run ./src/cmd/genicons -write）", a.rel, bad)
		}
	}
}

// 1b exe 的 .ico：目录里每一档都得是这一枚记号，一档不缺。
func TestExeIcoContainsEverySizeOfTheMark(t *testing.T) {
	raw := readRepoBytes(t, icoRel)
	entries, err := brandmark.DecodeICO(raw)
	if err != nil {
		t.Fatalf("%s 解不开：%v", icoRel, err)
	}
	if len(entries) != len(brandmark.ICOSizes) {
		t.Fatalf("%s 有 %d 档，应为 %d 档：%v vs %v", icoRel, len(entries), len(brandmark.ICOSizes), entries, brandmark.ICOSizes)
	}
	for _, e := range entries {
		img, err := e.Image()
		if err != nil {
			t.Fatalf("%s 的 %d 档解不开：%v", icoRel, e.Size, err)
		}
		if bad := countPixelDiff(img, brandmark.Render(e.Size, false), e.Size, 0); bad > 0 {
			t.Errorf("%s 的 %d 档与现算记号差 %d 个像素：.ico 是旧的（跑 go run ./src/cmd/genicons -write 一次重算全部四条形像）", icoRel, e.Size, bad)
		}
	}
}

// 1c .syso 与 .ico 必须同批。
//
// 为什么单独钉：Go 的链接器吃的是 .syso，不是 .ico。改了形状、重生成 .ico、忘了重跑
// genicons -write 的话，全仓库没有一处会红 —— 构建照样成功，只是 exe 的图标还是上一版。
// 这正是本文件开头那类缺陷。装资源的 winres 是把每张图**原样搬运**进资源的，所以这里比
// 字节而不是像素：比字节才顺带证明「这个文件真的是用这张 .ico 生成的」。
func TestWindowsIconResourceMatchesTheIco(t *testing.T) {
	ico := readRepoBytes(t, icoRel)
	syso := readRepoBytes(t, sysoRel)
	entries, err := brandmark.DecodeICO(ico)
	if err != nil {
		t.Fatalf("%s 解不开：%v", icoRel, err)
	}
	for _, e := range entries {
		if bytes.Index(syso, e.Data) < 0 {
			t.Errorf("%s 里找不到 .ico 的 %d 档（%d 字节）：.syso 是旧的一批，重跑 go run ./src/cmd/genicons -write",
				sysoRel, e.Size, len(e.Data))
		}
	}
	// 阳性对照：随便造一段不存在的图，必须判不出来 —— 否则上面那个循环可以在恒真上通过。
	if bytes.Index(syso, bytes.Repeat([]byte{0xAB}, 512)) >= 0 {
		t.Fatal("判据失效：一段凭空造的字节居然在 .syso 里找到了")
	}
}

// 1d .syso 的文件名必须带平台约束。
//
// 裸 rsrc.syso 会被**所有**平台的构建吃掉（Go 只按扩展名认它），交叉编译 linux/mac 时
// 链接器拿到一个 Windows COFF 目标文件就整场构建失败。名字里的 _windows_amd64 不是装饰。
func TestIconResourceCarriesItsBuildConstraint(t *testing.T) {
	if filepath.Base(sysoRel) != "rsrc_windows_amd64.syso" {
		t.Fatalf("资源文件名是 %q，必须是 rsrc_windows_amd64.syso", sysoRel)
	}
	dir := filepath.Join(repoRootOf(t), filepath.FromSlash("src/cmd/server"))
	matches, err := filepath.Glob(filepath.Join(dir, "*.syso"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range matches {
		if base := filepath.Base(m); base != "rsrc_windows_amd64.syso" {
			t.Errorf("src/cmd/server 里有第二份资源文件 %q：没有平台约束的那份会污染 linux/mac 构建", base)
		}
	}
}

// 1e 组图标必须挂在壳去取的那个编号上。
//
// 这一格是**真机开窗**开出来的缺陷，不是推演出来的：窗口起来了、页面也落到服务地址了，
// 标题栏那枚却是系统默认的方块。原因是 Win32 的图标资源分两层 —— RT_ICON 放每张位图、
// RT_GROUP_ICON 放「这套尺寸叫什么号」—— 而 Wails 取窗口图标时写死了 3 号
// （internal/frontend/desktop/windows/window.go：NewIconFromResource(GetAppInstance(), AppIconID)，
// winc/app.go 把 AppIconID 定为 3，注释里说那是 rsrc 的惯例）。外部工具 rsrc 实际把组图标
// 放在 **1** 号（用探针按 id 直查 exe 的资源目录实测）。两边都不报错，只有人眼看得出。
//
// 所以这里比的是**编号**，而且 3 是写死在本文件里的字面值：判据要是去引用生成侧那个常量，
// 把常量改坏就两边一起绿 —— 那是条自证清白的围栏，等于没有。
//
// 另一条同族的判据（生成侧确实走 iconres.Build）在下面钉着：只看盘上这份，换个人手搓一份
// 编号正确的 .syso 也能过，而那条路下一次重生成就会走回 1 号。
func TestIconResourceCarriesTheGroupIDTheShellLooksUp(t *testing.T) {
	syso := readRepoBytes(t, sysoRel)
	ico := readRepoBytes(t, icoRel)
	entries, err := brandmark.DecodeICO(ico)
	if err != nil {
		t.Fatalf("%s 解不开：%v", icoRel, err)
	}
	groups, err := resourceIDs(syso, rtGroupIcon)
	if err != nil {
		t.Fatalf("解析 %s 的资源目录失败：%v", sysoRel, err)
	}
	if len(groups) != 1 {
		t.Fatalf(".syso 里有 %d 个组图标（%v）：应当恰好一个，多出来的那些资源管理器会挑哪一个说不清", len(groups), groups)
	}
	if groups[0] != 3 {
		t.Errorf("组图标编号是 %d，而壳（Wails）写死取 3 号：窗口标题栏与任务栏会退回系统默认那枚图标，构建与日志都不会红", groups[0])
	}
	icons, err := resourceIDs(syso, rtIcon)
	if err != nil {
		t.Fatalf("解析 %s 的资源目录失败：%v", sysoRel, err)
	}
	if len(icons) != len(entries) {
		t.Errorf("RT_ICON 有 %d 条，.ico 里有 %d 档：资源里少了图，窗口只能拿到一张凑数的", len(icons), len(entries))
	}
	// 反向对照：一个我们确实没装的类型必须解析成空集，否则上面那些数出来的东西可能是恒真的。
	if none, err := resourceIDs(syso, rtGroupCursor); err != nil || len(none) != 0 {
		t.Errorf("资源里查到了 RT_GROUP_CURSOR（%v, err=%v）：本仓库不装光标资源，查得到说明解析器在乱指", none, err)
	}
}

// 1f 生成侧必须真的走 iconres.Build。
//
// 「编号写成 3」这件事有两个失效方向：盘上那份是旧的（1e 管），以及有人把生成改回外部工具、
// 或者把 winres 那一行删了手搓一份（1e 管不到，因为下一次重生成才会露）。这一条钉住后者。
func TestIconResourceIsGeneratedInRepo(t *testing.T) {
	src := readRepoFile(t, filepath.Join("..", "..", "cmd", "genicons", "main.go"))
	if !strings.Contains(src, "iconres.Build(") {
		t.Errorf("cmd/genicons 不再调 iconres.Build：.syso 又回到「记得跑一次外部工具」那条路上了（编号没人算）")
	}
	gen := readRepoFile(t, filepath.Join("..", "iconres", "iconres.go"))
	if !strings.Contains(gen, "SetIcon(") {
		t.Error("internal/iconres 里没有 SetIcon：组图标编号没人定，装进去的只是一堆位图")
	}
}

// Win32 预定义资源类型编号。
const (
	rtIcon         = 3
	rtGroupIcon    = 14
	rtGroupCursor  = 12
	sizeOfFileHdr  = 20
	sizeOfSection  = 40
	sizeOfDirTable = 16
	dirEntrySize   = 8
)

// resourceIDs 读一份 COFF 资源目标文件（.syso）里某个类型的**编号**列表。
//
// 结构是 PE 规范里那两层：COFF 头 → 段表（找 .rsrc）→ 资源目录树（类型目录 → 名字/编号目录）。
// 只走两层：第三层是语言目录，它的条目指的是数据，不是我们要的编号。
//
// 为什么在测试里手搓解析而不是引一个库：判据要的只有一件事 —— 编号是不是 3。库会把
// 「解析不出来」变成「返回空」，而空集恰好是这条判据最怕的假绿。
func resourceIDs(syso []byte, typ uint16) ([]uint16, error) {
	if len(syso) < sizeOfFileHdr {
		return nil, fmt.Errorf("文件只有 %d 字节，连 COFF 头都不够", len(syso))
	}
	sections := int(binary.LittleEndian.Uint16(syso[2:4]))
	optSize := int(binary.LittleEndian.Uint16(syso[16:18]))
	table := syso[sizeOfFileHdr+optSize:]
	if len(table) < sections*sizeOfSection {
		return nil, fmt.Errorf("段表说有条目，文件却只到 %d 字节", len(table))
	}
	var rsrc []byte
	var found int
	for i := 0; i < sections; i++ {
		hdr := table[i*sizeOfSection : (i+1)*sizeOfSection]
		name := strings.TrimRight(string(hdr[0:8]), "\x00")
		if !strings.HasPrefix(name, ".rsrc") {
			continue
		}
		found++
		// 有的工具把资源切成 .rsrc$01（目录）与 .rsrc$02（数据）两段。这里不打算支持：
		// 支持错的话会把「找不到」读成「编号不对」，而这两者的修法完全不同。
		if found > 1 {
			return nil, fmt.Errorf("有 %d 个 .rsrc 段（%s…）：目录与数据分段了，这个解析器只会读一段", found, name)
		}
		rawSize := int(binary.LittleEndian.Uint32(hdr[16:20]))
		rawPtr := int(binary.LittleEndian.Uint32(hdr[20:24]))
		if rawPtr <= 0 || rawSize <= 0 || rawPtr+rawSize > len(syso) {
			return nil, fmt.Errorf("段 %s 指到 %d+%d，超出文件长度 %d", name, rawPtr, rawSize, len(syso))
		}
		rsrc = syso[rawPtr : rawPtr+rawSize]
	}
	if rsrc == nil {
		return nil, errors.New("这份 .syso 里没有 .rsrc 段：它根本不是资源目标文件")
	}
	// 类型目录：条目里的 Name/Id 高位是「按名字」标志，编号都在低 16 位里。
	named, idCount := int(binary.LittleEndian.Uint16(rsrc[12:14])), int(binary.LittleEndian.Uint16(rsrc[14:16]))
	entries := rsrc[sizeOfDirTable+named*dirEntrySize:]
	if len(entries) < idCount*dirEntrySize {
		return nil, fmt.Errorf("类型目录说有 %d 个编号条目，只剩 %d 字节", idCount, len(entries))
	}
	var out []uint16
	for i := 0; i < idCount; i++ {
		e := entries[i*dirEntrySize : (i+1)*dirEntrySize]
		if binary.LittleEndian.Uint32(e[0:4]) != uint32(typ) {
			continue
		}
		off := binary.LittleEndian.Uint32(e[4:8]) &^ 0x80000000 // 高位是「下面是子目录」，不是偏移的一部分
		sub := rsrc[off:]
		if len(sub) < sizeOfDirTable {
			return nil, fmt.Errorf("类型 %d 的子目录指到 %d，越界", typ, off)
		}
		n2, c2 := int(binary.LittleEndian.Uint16(sub[12:14])), int(binary.LittleEndian.Uint16(sub[14:16]))
		list := sub[sizeOfDirTable+n2*dirEntrySize:]
		if len(list) < c2*dirEntrySize {
			return nil, fmt.Errorf("类型 %d 说有 %d 个编号条目，只剩 %d 字节", typ, c2, len(list))
		}
		for j := 0; j < c2; j++ {
			out = append(out, uint16(binary.LittleEndian.Uint32(list[j*dirEntrySize:])))
		}
	}
	return out, nil
}

// 2 标签页 favicon：头部那一行必须**逐字节**是生成器给的那一行。
//
// 比整行而不是比颜色字符串：favicon 是内联 SVG，形状、留白、圆角、端点全是手写的，
// 只钉颜色的话有人把 M 换成字体版照样绿 —— 那正是历史上发生过的那次分叉。
func TestFaviconLineIsTheGeneratedMark(t *testing.T) {
	html := readStatic(t, "index.html")
	links := regexp.MustCompile(`(?m)^<link rel="icon".*>$`).FindAllString(html, -1)
	if len(links) != 1 {
		t.Fatalf("index.html 里有 %d 行 <link rel=\"icon\">，应为恰好 1 行（多出来的行浏览器不认，是死码）", len(links))
	}
	if want := brandmark.FaviconLinkTag(32); links[0] != want {
		t.Errorf("favicon 那一行不是 brandmark 算出来的那枚：\n 盘上 %s\n 应为 %s\n（跑 go run ./src/cmd/genicons -write）", links[0], want)
	}
}

// 1e 托盘这一条路线必须还在用共享的那枚记号。
//
// 为什么单独钉：四条路线里只有托盘的图标字节是**代码当场给出**的（exe / 安装 / favicon 那三条
// 读的是盘上资产），它一旦重新持有自己的形状 —— 无论是换成另一份画法，还是在本包里又抄一份
// 距离场 —— 表现就是「任务栏上那枚和桌面上那枚不一样」，而上面那几格逐字节比对全管不到它，
// 因为它们比的是盘上的文件。那正是这个记号历史上分叉过一次的方式。
//
// 换掉自写的那层 Win32 之后，这条同源反而更硬了：托盘拿的就是 brandmark.EncodeICO() 的返回值，
// 而盘上那份 .ico（→ exe 图标）逐字节等于同一个函数的输出，那一格由上面的字节比对钉着。
// 所以本格只钉接线：两串字节都得真的从 brandmark 来、且告警那一串真的被递进 shell。
func TestTrayDrawsTheSharedMarkAtBothCallSites(t *testing.T) {
	shell := goStripLineComments(readRepoFile(t, "../tray/tray_fyne_windows.go"))
	for _, need := range []string{
		"brandmark.EncodeICO()",     // 常态：与 exe 图标同一串字节
		"brandmark.EncodeICOAlert()", // 告警态：同一份形状，只多一个角标
		"slot = iconSlotAlert",       // 告警那串字节真的换上了，不是画好放着
	} {
		if !strings.Contains(shell, need) {
			t.Errorf("托盘的接线里没有 %q：这一条路线脱离共享记号了（它自己那枚图标没人比过）", need)
		}
	}

	// 反向两条，按整个包扫（新增文件自动在扫描面里）：
	//   - 不许再按 DPI 现画位图 —— 那份位图盘上没有可比的对象，同源链就此断掉；
	//   - 不许持有任何形状定义（func RenderIcon / 距离场那几个名字是旧实现留下的痕迹）。
	names, err := filepath.Glob("../tray/*.go")
	if err != nil || len(names) < 10 {
		t.Fatalf("扫不到托盘包的源码（命中 %d 个文件）：这条围栏在空集上恒真", len(names))
	}
	scanned := 0
	for _, f := range names {
		if strings.HasSuffix(f, "_test.go") {
			continue // 测试里出现 brandmark.Render 是拿它做期望值，不是第二条交付路线
		}
		scanned++
		code := goStripLineComments(readRepoFile(t, f))
		for _, dead := range []string{"brandmark.Render(", "func RenderIcon", "glyphSegments", "roundCoverage", "warnLayer"} {
			if strings.Contains(code, dead) {
				t.Errorf("%s 里还有 %q：形状与位图都只能在 internal/brandmark 有一份，两份必然分叉", filepath.Base(f), dead)
			}
		}
	}
	if scanned < 8 {
		t.Fatalf("托盘包的非测试源文件只有 %d 个：扫描面缩到没有意义了", scanned)
	}
}

// 3 品牌色与前端主题同值。
//
// 这条是「记号↔界面」的接缝：记号画在 --accent 上，用户在主题里看到的强调色就是它。
// 换主题色而没换 brandmark.AccentHex 的话，托盘那枚图标会突然和整个界面不是一个色系。
func TestBrandAccentIsTheThemeAccent(t *testing.T) {
	css := readStatic(t, "style.css")
	// 只认基础主题那一条：后面还有画布/委员会等模态框的局部 --accent 覆盖，那是另一套配色。
	base := regexp.MustCompile(`(?m)^\s*:root\s*\{`).FindStringIndex(css)
	if base == nil {
		t.Fatal("style.css 里找不到 :root 块：这条判据没有落点，先修围栏再谈颜色")
	}
	tail := css[base[1]:]
	m := regexp.MustCompile(`--accent:\s*(#[0-9A-Fa-f]{6})`).FindStringSubmatch(tail)
	if m == nil {
		t.Fatal(":root 块里没有 --accent：主题强调色改名了，这条围栏要跟着改口径")
	}
	if !strings.EqualFold(m[1], brandmark.AccentHex) {
		t.Errorf("前端 --accent 是 %s，brandmark.AccentHex 是 %s：记号和界面分叉了", m[1], brandmark.AccentHex)
	}
}

// 4 交付资产不许被 .gitignore 的兜底规则吃掉（口径同 PWA 那批踩过的 *.png）。
func TestIconDeliveryAssetsAreNotIgnored(t *testing.T) {
	rels := []string{icoRel, sysoRel}
	for _, a := range pwaPngAssets {
		rels = append(rels, a.rel)
	}
	for _, rel := range rels {
		assertNotGitIgnored(t, rel)
	}
}

// assertNotGitIgnored 问 git 自己「这份交付资产到底会不会被忽略」。
//
// 为什么不查 .gitignore 的文本：仓库根有一条兜底的 `*.png`（截图类测试产物），
// 例外是逐条开的。查文本的话，有人改例外规则改错一个字符看不出来；而本机文件就在盘上，
// 围栏照样全绿 —— 换台机器 clone 之后资产根本不存在。
func assertNotGitIgnored(t *testing.T, rel string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("本机没有 git，无法判定忽略规则")
	}
	cmd := exec.Command("git", "check-ignore", "-q", rel)
	cmd.Dir = repoRootOf(t)
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("git check-ignore %s 执行异常：%v", rel, err)
	}
	switch code {
	case 0:
		t.Fatalf("%s 被 .gitignore 判为忽略：它进不了库，换台机器 build 出来的桌面壳没有这份资产", rel)
	case 1:
	default:
		t.Fatalf("git check-ignore %s 返回意外退出码 %d（0=被忽略 / 1=未被忽略之外的值都算执行失败）：%v", rel, code, err)
	}
}

// countPixelDiff 数两张图有多少个像素对不上（容差按 RGBA 四通道之差求和）。
// 容差 0 是本包的期望值：记号是同一份代码画的，没有任何理由差一个通道值。
func countPixelDiff(got, want image.Image, size, tol int) int {
	bad := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			g := ny(got, x, y)
			w := ny(want, x, y)
			d := abs(g[0]-w[0]) + abs(g[1]-w[1]) + abs(g[2]-w[2]) + abs(g[3]-w[3])
			if d > tol {
				bad++
			}
		}
	}
	return bad
}

// ny 取**非预乘** RGBA。两边都走 NRGBAModel 这一条路：解码器给的是预乘还是非预乘
// 取决于图片类型（PNG 条目给 NRGBA、BMP 条目解出来也是 NRGBA，但 .At() 一律是预乘的 uint32），
// 一边预乘一边不预乘的话整张图会全红，看着像形状错了。
func ny(im image.Image, x, y int) [4]int {
	c := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA)
	return [4]int{int(c.R), int(c.G), int(c.B), int(c.A)}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
