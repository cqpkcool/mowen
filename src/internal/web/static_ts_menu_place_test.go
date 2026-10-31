package web

// 左下「更多」菜单摆放的契约围栏（2026-10-12 用户截图那一格）。
//
// 缺陷形状：这张弹层里有**异步显隐**的行——「开机自动启动」要等 12c 读到 supported===true
// 才摘掉 display:none（「安装为桌面应用」那一行原本也住这一族，2026-10-12 用户裁定整行摘除）。
// 第一次点开时它们不占位，于是按「那一刻的高度」夹出来的 top 偏下；读数一落地行长出来，
// 弹层**往下**长高 ⇒ 最后一行掉出视口下沿（第二次点才正常：那时高度已经是最终值）。
//
// 静态这一半判的是接线形状：摆放算法被复制成两份、观察者被摘掉、夹取公式改用不含边框的高度——
// 这三种在屏幕上都是「安静」的，只有真浏览器量得出（那一半在 e2e/verify_qdrant_admin.js，
// 下面最后一格钉它同批在界）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTsMenuPlacementIsSingleOutlet 弹层的位置只有一个出口，且弹层自己盯着自己的尺寸。
func TestTsMenuPlacementIsSingleOutlet(t *testing.T) {
	blob := readStatic(t, "app.js")

	for _, c := range []struct{ what, needle string; min, max int }{
		{"摆放函数定义", "function placeTsMenu(", 1, 1},
		// 夹取公式：量的是 offsetHeight（含边框与内边距）。换成 clientHeight 会少算那一圈，
		// 夹出来的下沿照样越界，而这条在文本层只表现为一个词。
		{"夹取公式（只此一份，且用 offsetHeight）", "window.innerHeight - p.offsetHeight - 8", 1, 1},
		{"写 top 的那一句", `p.style.top = top + 'px'`, 1, 1},
		{"观察者挂在摆放函数上", "new ResizeObserver(placeTsMenu)", 1, 1},
		{"观察者盯的就是这枚弹层", "tsMenuRo.observe($('#tsMenuPopup'))", 1, 1},
		{"点开时走同一个出口", "placeTsMenu();", 1, 1},
	} {
		n := strings.Count(blob, c.needle)
		if n < c.min || n > c.max {
			t.Errorf("%s 判据失效：%s 在装配后的 app.js 里出现 %d 次（要 %d~%d 次）",
				c.what, c.needle, n, c.min, c.max)
		}
	}

	// 负向：不许有人把「先量一次存起来、之后再不复算」那套搬回来（那正是这一格的原始缺陷）。
	if strings.Contains(blob, "var ph = p.offsetHeight") {
		t.Error("app.js 里又出现了「点开时量一次高度就定终身」那份写法（ph 缓存）：这一族的缺陷就是这么来的")
	}
	// 负向：摆放函数不许被绕过——handler 里再手写一遍 left/top 就是第二个出口。
	if strings.Contains(blob, "p.style.left = (r.right + 6)") {
		// 允许它出现在 placeTsMenu 内部一次；出现两次以上说明有人复制。
		if n := strings.Count(blob, "p.style.left = (r.right + 6)"); n != 1 {
			t.Errorf("left 的摆法出现 %d 次（只许在 placeTsMenu 里那一份）", n)
		}
	}
}

// TestTsMenuAsyncRowIsStillTheReason 这一格守的是「为什么需要观察者」这件事本身：
// 那枚异步显隐的行还在（12c 自己把整行 display 掉）。它哪天改成常驻占位（不再长高），
// 观察者可以留，但这道因果说明就该改写——别让它变成一句没人负责的注释。
// （2026-10-12 之前这里数的是两行：12b 也会按「安装提示到没到」显隐那一行，用户裁定整行摘除，
// 于是这一格只剩 12c 一个读者。摘的不是观察者，是它盯的那一行少了一枚。）
func TestTsMenuAsyncRowIsStillTheReason(t *testing.T) {
	shard := readGo(t, "static/split/app.js/12c-desktop-autostart.js")
	if !strings.Contains(shard, "item.style.display = 'none'") {
		t.Error("12c 不再用 display 整行显隐「开机自动启动」：那行长高这条因果变了，摆放围栏的说明要一起改")
	}
}

// TestTsMenuOverflowHasABrowserTooth 跨层同批闸：JS 那半改了，e2e 那半的量尺必须在。
// 这一族「形状对、屏幕上看不见」的缺陷只有真浏览器答得了，所以两边必须一起走。
func TestTsMenuOverflowHasABrowserTooth(t *testing.T) {
	p, err := filepath.Abs("../../../e2e/verify_qdrant_admin.js")
	if err != nil {
		t.Fatalf("定位 e2e 失败：%v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读不到 %s（这份围栏就是钉它同批在界）：%v", p, err)
	}
	js := lf(string(b))
	for _, needle := range []string{
		"popBottom <= place.innerH",
		"place.hit === true",
		"getElementById('tsMenuQdrant')",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("e2e 里少了 %s：菜单越界这一族在真浏览器那一半没牙了", needle)
		}
	}
}
