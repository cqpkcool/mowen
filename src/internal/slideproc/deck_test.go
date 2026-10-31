// 放映序、画布、继承链与三道闸的契约。
//
// 盯的错法有三类，全是「看着像预览丢了点东西」那一类：
//   - 次序错：按 part 名或 zip 顺序排页，预览上的第 2 张与锚点里的 s:2 不是同一张；
//   - 地址错：继承链、showMasterSp、组合子空间这些读错了地方，位置整片偏而页面看着是齐的；
//   - 静默截断：撞闸那几枚/那几张没在页面上点名，「预览里没有」与「文件里本来就没有」分不开。
package slideproc

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// ── 画布与放映序 ─────────────────────────────────────────────────────

func TestRenderDrawsCanvasFromSldSz(t *testing.T) {
	v := fxRender(t, fx{})
	// 12192000/12700 = 960 磅，6858000/12700 = 540 磅（16:9 那档）。
	if v.WidthPt != 960 || v.HeightPt != 540 {
		t.Errorf("画布=%vx%v 磅，期望 960x540", v.WidthPt, v.HeightPt)
	}
	for _, want := range []string{`data-slide="1"`, `width:960pt;height:540pt`, `>标题<`} {
		if !strings.Contains(v.HTML, want) {
			t.Errorf("HTML 里没有 %q\n实际：%s", want, v.HTML)
		}
	}
	if v.Shapes != 1 {
		t.Errorf("Shapes=%d，期望 1", v.Shapes)
	}
	if b := v.Slides[0]; b.No != 1 || b.Title != "标题" || !b.Named {
		t.Errorf("概况=%+v，期望 No=1、Title=标题、Named=true", b)
	}
}

// TestCanvasDefaultIsAnnounced sldSz 缺席时补的是规范缺省（10×7.5 英寸），但那是**我们替文件补的**，
// 必须在页面上说：不然一份 16:9 的稿子被读成 4:3，用户只会看到「形状全挤在一起」。
func TestCanvasDefaultIsAnnounced(t *testing.T) {
	v := fxRender(t, fx{omitSldSz: true})
	if v.WidthPt != 720 || v.HeightPt != 540 {
		t.Errorf("缺省画布=%vx%v 磅，期望 720x540（10 英寸×7.5 英寸）", v.WidthPt, v.HeightPt)
	}
	mustWarn(t, v, "没写画布尺寸")
	if !strings.Contains(v.HTML, "width:720pt;height:540pt") {
		t.Error("缺省尺寸没落进 HTML")
	}

	// 反过来：写了 sldSz 就不能报这一条，否则警告就成了噪音。
	v2 := fxRender(t, fx{sldSz: `<p:sldSz cx="9144000" cy="6858000"/>`})
	mustNotWarn(t, v2, "没写画布尺寸")
	if v2.WidthPt != 720 {
		t.Errorf("读到的宽度=%v，期望 720", v2.WidthPt)
	}

	// 非法尺寸（0 或负）与缺席同档：那不是一个可依据的数。
	v3 := fxRender(t, fx{sldSz: `<p:sldSz cx="0" cy="0"/>`})
	mustWarn(t, v3, "没写画布尺寸")
}

// TestSlideOrderComesFromSldIdLst 页序只认 sldIdLst。
//
// 夹具故意把 part 名写成 7、3、5 的乱序：按文件名或按 zip entry 顺序排都会给出另一种页序，
// 而那种页序下预览里的「第 2 张」与 docproc 的 s:2 指向不同的页——抄锚点去改写就打偏。
func TestSlideOrderComesFromSldIdLst(t *testing.T) {
	one := func(text string) string {
		return fxShape("title", fxBox(80, 50, 800, 90), "", fxP("", "", fxRun(text, "")))
	}
	v := fxRender(t, fx{slides: []fxSlide{
		{name: "slides/slide7.xml", spTree: one("甲")},
		{name: "slides/slide3.xml", spTree: one("乙")},
		{name: "slides/slide5.xml", spTree: one("丙")},
	}})
	wantParts := []string{"ppt/slides/slide7.xml", "ppt/slides/slide3.xml", "ppt/slides/slide5.xml"}
	for i, want := range wantParts {
		if v.Slides[i].Part != want {
			t.Errorf("放映序第 %d 张=%q，期望 %q", i+1, v.Slides[i].Part, want)
		}
	}
	// 锚点跟着页序，不跟着 part 名，也不跟着内容：按文件名排的话 乙（slide3.xml）会领到 s:1，
	// 预览上的「第 1 张」与 docproc 的 s:1 就指向不同的一页，而两边都不报错。
	for no, want := range []string{"甲", "乙", "丙"} {
		anchor := "s:" + strconv.Itoa(no+1) + ".p:1"
		seg := paraSeg(v.HTML, anchor)
		if !strings.Contains(seg, want) {
			t.Errorf("%s 那一段里的文字不是 %q：%q", anchor, want, seg)
		}
		for _, other := range []string{"甲", "乙", "丙"} {
			if other != want && strings.Contains(seg, other) {
				t.Errorf("%s 那一段里混进了 %q：%q", anchor, other, seg)
			}
		}
	}
}

// TestHiddenTwoSwitches 放映里被跳过的页有两条独立开关：sldId@show="0" 与 p:sld@state="hidden"。
// 少认一条，「这一张在放映里根本不出现」这件事就只在一半的文件上说得出口。
func TestHiddenTwoSwitches(t *testing.T) {
	one := func(text string) string {
		return fxShape("title", fxBox(80, 50, 800, 90), "", fxP("", "", fxRun(text, "")))
	}
	t.Run("放映序上关", func(t *testing.T) {
		v := fxRender(t, fx{show: "0", slides: []fxSlide{{spTree: one("甲")}}})
		if !v.Slides[0].Hidden {
			t.Error(`sldId@show="0" 没判成隐藏`)
		}
		if !strings.Contains(v.HTML, `class="ws-slide ws-slide-hidden"`) {
			t.Error("隐藏的张没带上可辨的 class")
		}
	})
	t.Run("幻灯片自己关", func(t *testing.T) {
		v := fxRender(t, fx{slides: []fxSlide{{state: "hidden", spTree: one("甲")}}})
		if !v.Slides[0].Hidden {
			t.Error(`p:sld@state="hidden" 没判成隐藏`)
		}
	})
	t.Run("都没关", func(t *testing.T) {
		v := fxRender(t, fx{slides: []fxSlide{{state: "visible", spTree: one("甲")}}})
		if v.Slides[0].Hidden {
			t.Error(`state="visible" 判成了隐藏：这条开关是按「非 hidden 即不隐藏」走的，` +
				`写成「只要出现 state 就隐藏」会把整批正常页压掉`)
		}
	})
}

// ── 三道闸 ───────────────────────────────────────────────────────────

// TestMaxSlidesGateKeepsTheRestListed 超过闸的张**仍然进清单**，只是不画。
// 少列那几行，页面上的「共 M 张」就成了假读数。
func TestMaxSlidesGateKeepsTheRestListed(t *testing.T) {
	one := func(text string) string {
		return fxShape("title", fxBox(80, 50, 800, 90), "", fxP("", "", fxRun(text, "")))
	}
	f := fx{slides: []fxSlide{{spTree: one("甲")}, {spTree: one("乙")}, {spTree: one("丙")}}}
	v := fxRenderOpts(t, f, Options{MaxSlides: 2})
	if len(v.Slides) != 3 {
		t.Fatalf("清单只有 %d 张，期望 3 张（没画的也要占一行）", len(v.Slides))
	}
	if got := strings.Count(v.HTML, `class="ws-slide`); got != 2 {
		t.Errorf("HTML 里画了 %d 张，期望 2 张", got)
	}
	last := v.Slides[2]
	if !last.Truncated || last.No != 3 || last.Shapes != 0 {
		t.Errorf("第 3 张的概况=%+v，期望 Truncated=true、No=3、Shapes=0", last)
	}
	mustWarn(t, v, "自第 3 张起没画")
}

// TestOnlyOneSlide 逐张出图那一档：只画放映序里的第 N 张，而锚点仍按全局页序发号。
func TestOnlyOneSlide(t *testing.T) {
	one := func(text string) string {
		return fxShape("title", fxBox(80, 50, 800, 90), "", fxP("", "", fxRun(text, "")))
	}
	f := fx{slides: []fxSlide{{spTree: one("甲")}, {spTree: one("乙")}, {spTree: one("丙")}}}
	v := fxRenderOpts(t, f, Options{Slide: 2})
	if got := strings.Count(v.HTML, `class="ws-slide`); got != 1 {
		t.Fatalf("画了 %d 张，期望 1 张", got)
	}
	if v.Slides[0].No != 2 || v.Slides[0].Part != "ppt/slides/slide2.xml" {
		t.Errorf("取到的是第 %d 张（%s），期望第 2 张", v.Slides[0].No, v.Slides[0].Part)
	}
	// 页码是全局的：第 2 张单独出图时它的段落仍是 s:2.p:1，不是 s:1.p:1。
	if !strings.Contains(v.HTML, `data-anchor="s:2.p:1"`) {
		t.Errorf("单独出图的锚点没按全局页序发号\n%s", v.HTML)
	}
	if _, err := Render(f.build(t), Options{Slide: 9}); err == nil {
		t.Error("取第 9 张（一共 3 张）居然不报错：越界要挡在门口，不能回一张空页")
	}
}

// TestMaxShapesGate 撞闸那一张：从第几枚起没画要说得出，且锚点必须是连续前缀。
//
// 这一条钉的是「先领号后撞闸」的次序：如果闸门在发号之前，第 3 枚的段落号就发了而段落没画，
// 页面上的锚点会跳成 p:1、p:2、p:4——用户抄 p:4 去改写，打到的却是第 3 段。
func TestMaxShapesGate(t *testing.T) {
	box := func(n int, text string) string {
		return fxShapeID(strconv.Itoa(2+n), text, "", "", fxBox(float64(n*10), 10, 20, 10), "",
			fxP("", "", fxRun(text, "")))
	}
	f := fx{slides: []fxSlide{{spTree: box(0, "甲") + box(1, "乙") + box(2, "丙")}}}
	m := fxModel(t, f)
	if len(m.shapes) != 3 || m.truncAt != 0 {
		t.Fatalf("不设闸时读到 %d 枚（truncAt=%d），期望 3 枚且不撞闸", len(m.shapes), m.truncAt)
	}

	v := fxRenderOpts(t, f, Options{MaxShapes: 2})
	if got := v.Slides[0].Shapes; got != 2 {
		t.Errorf("概况里画了 %d 枚，期望 2", got)
	}
	if got := v.Slides[0].TruncAt; got != 3 {
		t.Errorf("TruncAt=%d，期望 3（自第 3 枚起没画）", got)
	}
	mustWarn(t, v, "自第 3 枚起没画")
	for _, frag := range []string{`data-anchor="s:1.p:1"`, `data-anchor="s:1.p:2"`} {
		if !strings.Contains(v.HTML, frag) {
			t.Errorf("锚点里没有 %q", frag)
		}
	}
	if strings.Contains(v.HTML, `s:1.p:3`) {
		t.Error("没画的第 3 枚仍留下了锚点：锚点序列不连续，抄去改写会打偏一段")
	}
}

// TestDecorationsDoNotConsumeTheGate 版式与母版带来的装饰既不领形状号，也不吃本张那道闸。
// 闸若吃它们，第一页就会把后面的装饰全关掉——而它们每页都重复。
func TestDecorationsDoNotConsumeTheGate(t *testing.T) {
	deco := func(from, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			id := strconv.Itoa(1 + from + i)
			tag := string(rune('A' + from + i)) // 两拨各给一个不重名的名字，红起来才分得清是哪拨
			b.WriteString(fxShapeID(id, "装饰"+tag, "", "", fxBox(float64(i*5), 400, 10, 10), "",
				fxP("", "", fxRun("装"+tag, ""))))
		}
		return b.String()
	}
	f := fx{
		masterSpTree: deco(0, 3),
		layoutSpTree: deco(3, 3),
		slides: []fxSlide{{spTree: fxShape("title", fxBox(80, 50, 800, 90), "",
			fxP("", "", fxRun("甲", ""))) + fxShapeID("9", "乙", "", "", fxBox(90, 200, 200, 30), "",
			fxP("", "", fxRun("乙", "")))}},
	}
	v := fxRenderOpts(t, f, Options{MaxShapes: 2})
	if v.Slides[0].TruncAt != 0 {
		t.Fatalf("六枚装饰把本张那道闸挤占了（TruncAt=%d）", v.Slides[0].TruncAt)
	}
	m := fxModel(t, f)
	if len(m.shapes) != 8 {
		t.Errorf("读到 %d 枚，期望 8 枚（6 枚装饰 + 2 枚本张）", len(m.shapes))
	}
	if m.drawn != 2 {
		t.Errorf("drawn=%d，期望 2（只有本张领名额）", m.drawn)
	}
	// 装饰不领号 ⇒ 不写 data-shape。写一枚 data-shape="0" 会让前端以为画布上有个第 0 枚本张形状。
	for _, s := range m.shapes {
		want := `data-shape="` + strconv.Itoa(s.no) + `"`
		if s.no == 0 {
			if strings.Contains(v.HTML, want) {
				t.Errorf("装饰 %q 领到了形状号", s.name)
			}
			continue
		}
		if !strings.Contains(v.HTML, want) {
			t.Errorf("本张形状 %q（第 %d 枚）没写 data-shape", s.name, s.no)
		}
	}
	// 装饰的段落不进 s:N.p:M 体系：那几段住在版式与母版的 part 里，本张的号表没有它们。
	// 这一条必须真给装饰写上文字才量得到——空 txBody 时循环一次都不进，等于没测。
	seen := 0
	for _, s := range m.shapes {
		for _, p := range s.paras {
			if s.no == 0 {
				seen++
				if p.anchor != "" {
					t.Errorf("装饰 %q 的段落拿到了锚点 %q：改写会打到版式 part 上", s.name, p.anchor)
				}
			}
		}
	}
	if seen != 6 {
		t.Errorf("装饰里带文字的枚数=%d，期望 6（夹具没生效，上面那条循环是空的）", seen)
	}
}

// ── 继承链 ───────────────────────────────────────────────────────────

// TestPlaceholderGeomInherited 本张没写版面框时，位置沿「版式 → 母版」那条链往下取。
// 幻灯片上的标题占位符**通常什么都不写**，认不出这条链就等于整页标题没有位置。
func TestPlaceholderGeomInherited(t *testing.T) {
	own := fxShape("title", "", "", fxP("", "", fxRun("标题", "")))

	t.Run("版式给了框", func(t *testing.T) {
		m := fxModel(t, fx{
			layoutSpTree: fxShape("title", fxBox(60, 40, 840, 100), "", ""),
			slides:       []fxSlide{{spTree: own}},
		})
		sh := onlyShape(t, m)
		if sh.frm.x != 60 || sh.frm.y != 40 || sh.frm.w != 840 || sh.frm.h != 100 {
			t.Errorf("继承到的框=%+v，期望 (60,40) 840x100", sh.frm)
		}
	})
	t.Run("版式没给母版给", func(t *testing.T) {
		m := fxModel(t, fx{
			layoutSpTree: fxShape("title", "", "", ""),
			masterSpTree: fxShape("title", fxBox(70, 45, 800, 90), "", ""),
			slides:       []fxSlide{{spTree: own}},
		})
		sh := onlyShape(t, m)
		if sh.frm.x != 70 || sh.frm.w != 800 {
			t.Errorf("继承到的框=%+v，期望母版那一条 (70,45) 800x90", sh.frm)
		}
	})
	t.Run("近处的赢", func(t *testing.T) {
		m := fxModel(t, fx{
			layoutSpTree: fxShape("title", fxBox(60, 40, 840, 100), "", ""),
			masterSpTree: fxShape("title", fxBox(70, 45, 800, 90), "", ""),
			slides:       []fxSlide{{spTree: own}},
		})
		if sh := onlyShape(t, m); sh.frm.x != 60 {
			t.Errorf("框=%+v，期望版式那一条赢（x=60）", sh.frm)
		}
	})
	t.Run("整条链都没有", func(t *testing.T) {
		v := fxRender(t, fx{slides: []fxSlide{{spTree: own}}})
		mustWarn(t, v, "都没写出版面框")
		if !strings.Contains(v.HTML, `data-slide="1"`) {
			t.Error("这一张应当仍然画出来（只是没有那枚形状）")
		}
		if strings.Contains(v.HTML, ">标题<") {
			t.Error("没有版面框的形状被画出来了：位置只能由文件给出，这一层不猜")
		}
	})
}

// TestInheritedBoxKeepsOwnRotation 位置继承来了，旋转与翻转仍照本张自己写的。
// 混在一起的错法是「继承了版式的 xfrm 就整枚照抄」，那一枚形状自己的 rot 就丢了。
func TestInheritedBoxKeepsOwnRotation(t *testing.T) {
	m := fxModel(t, fx{
		layoutSpTree: fxShape("title", fxBox(60, 40, 840, 100), "", ""),
		slides: []fxSlide{{spTree: fxShape("title",
			`<a:xfrm rot="540000"><a:off x="0" y="0"/><a:ext cx="0" cy="0"/></a:xfrm>`, "",
			fxP("", "", fxRun("标题", "")))}},
	})
	sh := onlyShape(t, m)
	if sh.frm.x != 60 || sh.frm.w != 840 {
		t.Errorf("位置没继承到：%+v", sh.frm)
	}
	if sh.frm.rot != 9 {
		t.Errorf("rot=%v，期望 9 度（540000 是 9 度的 60000 分之一）", sh.frm.rot)
	}
}

// TestPlaceholderIdxWinsOverType 一张版式上可以并排几枚同 type 的占位符，只靠 type 分不开。
// 认错的后果不是报错而是「这两枚内容互换了位置」——页面上看着仍然是齐的。
//
// 判据observable 吃的是**继承来的那一格内边距**：两枚占位符各写一个不同的 lIns，
// 本张那枚自己不写，于是量到的 lIns 就是说清了「链上接的是哪一枚」。
func TestPlaceholderIdxWinsOverType(t *testing.T) {
	// lIns 是 EMU：12700＝1 磅，127000＝10 磅。
	left := fxShapeNv("2", "左", `<p:ph type="obj" idx="1"/>`, fxBox(50, 300, 200, 100), "",
		fxBody(`lIns="12700"`))
	right := fxShapeNv("3", "右", `<p:ph type="obj" idx="2"/>`, fxBox(600, 300, 200, 100), "",
		fxBody(`lIns="127000"`))
	f := fx{
		layoutSpTree: left + right,
		slides: []fxSlide{{spTree: fxShapeID("9", "内容", "obj", "2", fxBox(0, 0, 10, 10), "",
			fxP("", "", fxRun("写在右边的", "")))}},
	}
	m := fxModel(t, f)
	sh := onlyShape(t, m)
	// 本张自己写了框，位置当然照本张；这里要验的是**匹配到哪一枚占位符**。
	if sh.frm.x != 0 {
		t.Fatalf("本张的框没赢：%+v", sh.frm)
	}
	if sh.tx.lIns != 10 {
		t.Errorf("继承来的左内边距=%v 磅，期望 10（idx=2 那一枚）；量到 1 就是按 type 取了第一条", sh.tx.lIns)
	}
	// 版式那两枚占位符都不该被当成装饰画出来（PowerPoint 也只在本张没那枚时不显示）。
	if hasName(m, "左") || hasName(m, "右") {
		t.Error("版式的占位符被当成形状画了出来：那是「单击此处添加标题」那一类提示文字")
	}
}

// TestTypeOnlyAndEmptyTypeInherit 老文件常常只写 type 不写 idx。那条路必须仍然走得通，
// 而 type 省略时规范定为 body（不是「什么都匹配不上」）。
func TestTypeOnlyAndEmptyTypeInherit(t *testing.T) {
	m := fxModel(t, fx{
		layoutSpTree: fxShape("body", fxBox(50, 200, 400, 200), "", ""),
		slides: []fxSlide{{spTree: fxShapeBarePh("9", "正文", "", "",
			fxP("", "", fxRun("正文", "")))}},
	})
	sh := onlyShape(t, m)
	if sh.frm.y != 200 || sh.frm.w != 400 {
		t.Errorf("type 省略时没按 body 继承：%+v", sh.frm)
	}
	if sh.ph != "body" {
		t.Errorf("ph=%q，期望补成 body", sh.ph)
	}
}

// TestShowMasterSpOnLayout 母版装饰的开关住在**版式根元素**的属性上（CT_SlideLayout@showMasterSp）。
//
// 这一条是搬家验出来的：那个属性一度被当成住在 presentation.xml 的 sldLayoutId 上，
// 而真文件的 presentation.xml 里根本没有 sldLayoutIdLst（它在母版那侧，只带 id 与 r:id）。
// 读错地址的症状是这条开关静默失效——用户在版式上关掉「显示母版形状」，预览照画。
func TestShowMasterSpOnLayout(t *testing.T) {
	f := fx{
		masterSpTree: fxShapeID("7", "母版装饰", "", "", fxBox(10, 500, 50, 10), "", ""),
		layoutSpTree: fxShapeID("8", "版式装饰", "", "", fxBox(30, 500, 50, 10), "", ""),
		slides:       []fxSlide{{spTree: fxShapeID("9", "本张", "title", "", fxBox(80, 50, 800, 90), "", "")}},
	}
	base := fxModel(t, f)
	if len(base.shapes) != 3 {
		t.Fatalf("属性缺席时应画 3 枚（规范缺省为真），读到 %d 枚：%s", len(base.shapes), shapeNames(base))
	}
	off := "0"
	f.showMasterSp = &off
	m := fxModel(t, f)
	if len(m.shapes) != 2 {
		t.Fatalf("showMasterSp=0 时读到 %d 枚，期望 2 枚（母版装饰整批不画）：%s", len(m.shapes), shapeNames(m))
	}
	if hasName(m, "母版装饰") {
		t.Error("关掉了却没关掉：母版装饰仍在读数里")
	}
	// 关的是母版那一拨，版式自己的装饰照画。
	if !hasName(m, "版式装饰") {
		t.Errorf("版式装饰也被关掉了，读到：%s", shapeNames(m))
	}
	// 缺省那一档（属性不写）必须与写 "1" 同解。
	one := "1"
	f.showMasterSp = &one
	withOne := fxModel(t, f)
	if len(withOne.shapes) != 3 || !hasName(withOne, "母版装饰") {
		t.Errorf(`showMasterSp="1" 应照画，读到：%s`, shapeNames(withOne))
	}
}

// ── 组合与画布外 ─────────────────────────────────────────────────────

// TestGroupChildSpaceMapped 组合的子空间（chOff/chExt）要映射，不换算就整组偏位。
// 期望值按线性映射手算：x' = 父.x + (子.x − chOff.x) × 父.w/chExt.w。
func TestGroupChildSpaceMapped(t *testing.T) {
	grp := func(inner string, chOff, chSize, parent frame, rot float64) string {
		r := ""
		if rot != 0 {
			r = fmt.Sprintf(` rot="%d"`, int(rot*60000))
		}
		return `<p:grpSp><p:nvGrpSpPr><p:cNvPr id="50" name="组"/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` +
			`<p:grpSpPr><a:xfrm` + r + `><a:off x="` + itoa(fxEmu(parent.x)) + `" y="` + itoa(fxEmu(parent.y)) +
			`"/><a:ext cx="` + itoa(fxEmu(parent.w)) + `" cy="` + itoa(fxEmu(parent.h)) + `"/>` +
			`<a:chOff x="` + itoa(fxEmu(chOff.x)) + `" y="` + itoa(fxEmu(chOff.y)) + `"/>` +
			`<a:chExt cx="` + itoa(fxEmu(chSize.w)) + `" cy="` + itoa(fxEmu(chSize.h)) + `"/></a:xfrm></p:grpSpPr>` +
			inner + `</p:grpSp>`
	}
	child := fxShapeID("51", "子", "", "", fxBox(10, 10, 20, 20), "", fxP("", "", fxRun("组里", "")))
	// 父空间：(100,100) 200x100；子空间：原点 (0,0)、尺寸 100x50 ⇒ 两轴都放大 2 倍。
	one := fx{slides: []fxSlide{{spTree: grp(child, frame{}, frame{w: 100, h: 50},
		frame{x: 100, y: 100, w: 200, h: 100}, 0)}}}
	m := fxModel(t, one)
	sh := byName(t, m, "子")
	if sh.frm.x != 120 || sh.frm.y != 120 || sh.frm.w != 40 || sh.frm.h != 40 {
		t.Errorf("映射后的框=%+v，期望 (120,120) 40x40", sh.frm)
	}
	// 子形状照样领本张的名额与号：它属于这一张，不属于版式。
	if sh.no == 0 {
		t.Error("组合里的本张形状没领到形状号")
	}

	// 非等比缩放单独出现时形状仍然精确（只是被拉扁），不该记「角度不保持」那笔账。
	flat := fx{slides: []fxSlide{{spTree: grp(child, frame{}, frame{w: 100, h: 100},
		frame{x: 100, y: 100, w: 200, h: 100}, 0)}}}
	if sh2 := byName(t, fxModel(t, flat), "子"); sh2.frm.w != 40 || sh2.frm.h != 20 {
		t.Errorf("非等比映射=%+v，期望 40x20", sh2.frm)
	}
	mustNotWarn(t, fxRender(t, flat), "不再严格保持")

	// 旋转叠非等比才是那一档：角度与轮廓不能再同时保持，页面上要点名。
	spin := fx{slides: []fxSlide{{spTree: grp(child, frame{}, frame{w: 100, h: 100},
		frame{x: 100, y: 100, w: 200, h: 100}, 9)}}}
	v3 := fxRender(t, spin)
	mustWarn(t, v3, "不再严格保持")
	// 角度相加：本张 0 度 + 组合 9 度。
	if sh3 := byName(t, fxModel(t, spin), "子"); sh3.frm.rot != 9 {
		t.Errorf("组合旋转没加进子形状：rot=%v，期望 9", sh3.frm.rot)
	}
	// 只有旋转（等比）不记那一笔：闸的口径是「两样同时才不精确」。
	even := fx{slides: []fxSlide{{spTree: grp(child, frame{}, frame{w: 100, h: 100},
		frame{x: 100, y: 100, w: 200, h: 200}, 9)}}}
	mustNotWarn(t, fxRender(t, even), "不再严格保持")
}

// TestOffSlideAnnounced 整枚写在画布外的形状：PowerPoint 的放映里看不见它，
// 预览仍按文件的位置画、由画布裁掉，所以画面上「没有」这一笔必须有一条说明顶着。
func TestOffSlideAnnounced(t *testing.T) {
	v := fxRender(t, fx{slides: []fxSlide{{spTree: fxShapeID("2", "右边跑出去的", "", "", fxBox(1000, 10, 50, 20), "", "") +
		fxShapeID("3", "还在画布上的", "", "", fxBox(100, 10, 50, 20), "", "")}}})
	mustWarn(t, v, "1 枚形状整个写在画布外")

	// 擦边算（x+w==0 与 x==画布宽是「整枚在外面」的临界，PowerPoint 同样看不见）。
	v2 := fxRender(t, fx{slides: []fxSlide{{spTree: fxShapeID("2", "正好贴左边界外", "", "", fxBox(-50, 10, 50, 20), "", "")}}})
	mustWarn(t, v2, "1 枚形状整个写在画布外")

	// 部分出界不算整枚：那种形状放映里看得见，页面上也该看得见。
	v3 := fxRender(t, fx{slides: []fxSlide{{spTree: fxShapeID("2", "压着右边线", "", "", fxBox(930, 10, 50, 20), "", "")}}})
	mustNotWarn(t, v3, "写在画布外")
}

// ── 标题那一档（本轮那个驼峰/小写分叉的回归）──────────────────────────

// TestCtrTitleCountsAsTitle 居中标题版式写的是 type="ctrTitle"，而 phSelOf 把 type 统一转成小写。
//
// 曾经这两处按驼峰比较（"ctrTitle"），于是**永远不命中**：症状不是报错，而是那种版式的稿子
// 预览里标题栏全空、标题的字还吃正文那一节的字号。判据现在只有一处（isTitleType），
// 这一条用例同时钉住「清单里的标题」与「吃 titleStyle」两件事。
func TestCtrTitleCountsAsTitle(t *testing.T) {
	f := fx{
		masterTx: fxTxStyles(4400, 1800, 1800),
		slides: []fxSlide{{spTree: fxShape("ctrTitle", fxBox(80, 50, 800, 90), "",
			fxP("", "", fxRun("居中大标题", "")))}},
	}
	v := fxRender(t, f)
	if v.Slides[0].Title != "居中大标题" || !v.Slides[0].Named {
		t.Errorf("概况标题=%q（Named=%v），期望「居中大标题」", v.Slides[0].Title, v.Slides[0].Named)
	}
	m := fxModel(t, f)
	if got := onlyShape(t, m).paras[0].defSize; got != 44 {
		t.Errorf("缺省字号=%v 磅，期望 44（吃 titleStyle 的 4400 百分之一磅）", got)
	}

	// 普通标题同一条路；subTitle 那一档不该被当成标题。
	f2 := fx{
		masterTx: fxTxStyles(4400, 1800, 1800),
		slides: []fxSlide{{spTree: fxShape("subTitle", fxBox(80, 150, 800, 60), "",
			fxP("", "", fxRun("副标题", "")))}},
	}
	if got := onlyShape(t, fxModel(t, f2)).paras[0].defSize; got != 18 {
		t.Errorf("subTitle 的字号=%v，期望 18（它吃 bodyStyle，不是 titleStyle）", got)
	}
	if fxRender(t, f2).Slides[0].Title != "" {
		t.Error("subTitle 被当成了这一张的标题")
	}
	f3 := fx{
		masterTx: fxTxStyles(4400, 1800, 1800),
		slides: []fxSlide{{spTree: fxShape("title", fxBox(80, 50, 800, 90), "",
			fxP("", "", fxRun("普通标题", "")))}},
	}
	if got := onlyShape(t, fxModel(t, f3)).paras[0].defSize; got != 44 {
		t.Errorf("type=\"title\" 的字号=%v，期望 44", got)
	}
}
