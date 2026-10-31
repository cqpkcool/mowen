//go:build windows

package uia

import (
	"fmt"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/nuphus"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 默认值与硬上限：
//   - 深度 14：UIA 一棵典型 Win32 应用主窗口 6~10 层就触到叶子；超过 14 多半是用户已经走偏到
//     整棵桌面树，再深就只在诊断里有用了。
//   - 节点 8000：与源对照 wxbot/uia/driver.go 的 maxNodes 一致；典型 Chrome/WeChat 主窗口 1k~3k。
//   - 上限 30 / 50000：诊断模式可以拉满，日常调用走默认。
//   - wait_for 的预算/间隔：默认 5s 预算、250ms 间隔。上限 30s 是「模型这一轮别卡太久」的会话侧
//     约束，不是技术上限——再长就该走 cron 或独立任务而不是在 tool call 里等。
//     poll 下限 50ms：低于此值就是拿 bfsWalk 打忙等、烧 worker 线程也烧 CPU。
const (
	defMaxDepth  = 14
	defMaxNodes  = 8000
	hardMaxDepth = 30
	hardMaxNodes = 50000
	defLimit     = 200

	defWaitTimeoutMs = 5000
	hardMaxWaitMs    = 30000
	defPollMs        = 250
	minPollMs        = 50
	maxPollMs        = 2000
)

// resolveHwnd 把 (hwnd | title) 折算成一张真实可见窗口的句柄。
//
// 三者依次：hwnd 非 0 直接用；否则 title 非空走 nuphus.FindWindow（与 desktop_window_screenshot
// 同源那条枚举链）；都空报错。这一条是硬闸：nuphus.FindWindow 的历史遗留——hwnd=0 且 title=""
// 时会把「第一枚可见窗口」当成命中返回——不能在这里被透传给模型，否则 uia_click_element 会点到
// 模型从没提过的窗口上。
func resolveHwnd(args jsonx.Object) (int, error) {
	h := args.Int("hwnd")
	if h != 0 {
		return h, nil
	}
	t := args.Str("title")
	if t == "" {
		return 0, fmt.Errorf("hwnd 或 title 至少给一个（hwnd 来自 desktop_windows_list，title 是窗口标题子串）")
	}
	hw := int(nuphus.FindWindow(0, t))
	if hw == 0 {
		return 0, fmt.Errorf("按 title=%q 没找到可见窗口", t)
	}
	return hw, nil
}

// readWindowArgs 拆 title / raw / max_depth / max_nodes；越界值回退默认而不是报错——
// 模型给出的边界值（depth=0 / nodes=-1 / nodes=999999）多半是「我没想约束」，按默认更友好。
// hwnd 不从这里出，走 resolveHwnd 单独一闸。
func readWindowArgs(args jsonx.Object) (raw bool, maxDepth, maxNodes int) {
	raw = args.Bool("raw")
	maxDepth = args.IntOr("max_depth", defMaxDepth)
	if maxDepth <= 0 || maxDepth > hardMaxDepth {
		maxDepth = defMaxDepth
	}
	maxNodes = args.IntOr("max_nodes", defMaxNodes)
	if maxNodes <= 0 || maxNodes > hardMaxNodes {
		maxNodes = defMaxNodes
	}
	return
}

// readSelector 从 args 拆 Selector；与 types.go 的 Selector 字段一一对应。
func readSelector(args jsonx.Object) Selector {
	return Selector{
		ControlType:  args.Str("control_type"),
		NameEq:       args.Str("name_eq"),
		NameHas:      args.Str("name_has"),
		ClassHas:     args.Str("class_has"),
		AutomationID: args.Str("automation_id"),
	}
}

// bfsWalk 在 Do 闭包内 BFS 一棵子树，至多 max_nodes 个节点、最深 max_depth 层。
//
// 返回的 Snap 数组里 Path 形如 "0/3/1"——BFS 顺序下「父路径 + 子节点序号」拼出来的稳定可人读路径，
// 同一棵树结构不变时 Path 在两次 dump 之间可对得上。结构变了 Path 会漂，所以模型要靠 AutomationId 锚定。
func bfsWalk(c *client, hwnd int, raw bool, maxDepth, maxNodes int) ([]Snap, error) {
	var out []Snap
	var fromErr error
	err := c.Do(func() error {
		root, e := c.fromHwnd(uintptr(hwnd))
		if e != nil {
			fromErr = e
			return nil
		}
		type item struct {
			el    *element
			depth int
			path  string
		}
		queue := []item{{el: root, depth: 0, path: "0"}}
		for len(queue) > 0 && len(out) < maxNodes {
			head := queue[0]
			queue = queue[1:]
			out = append(out, head.el.snapOf(head.depth, head.path))
			if head.depth >= maxDepth {
				continue
			}
			kids := head.el.children()
			for i, ch := range kids {
				queue = append(queue, item{
					el:    ch,
					depth: head.depth + 1,
					path:  fmt.Sprintf("%s/%d", head.path, i),
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if fromErr != nil {
		return nil, fromErr
	}
	return out, nil
}

// findFirst 在 Do 闭包里走 BFS，返回第一个命中 sel 的 Snap。
//
// 复用 bfsWalk 而不是另写一条命中即停的遍历：两条链的选择器规则要逐字一致，
// 否则会出现「find 找到了、click 说没找到」。bfsWalk 已经在 max_nodes 处停了，
// 再线性扫一遍 Snap 的代价远低于维护两条遍历的风险。
func findFirst(c *client, hwnd int, raw bool, sel Selector, maxDepth, maxNodes int) (Snap, bool, error) {
	snaps, err := bfsWalk(c, hwnd, raw, maxDepth, maxNodes)
	if err != nil {
		return Snap{}, false, err
	}
	for _, s := range snaps {
		if sel.Match(s) {
			return s, true, nil
		}
	}
	return Snap{}, false, nil
}

// clickAtSnap 把光标移到 Snap 中心 + 走物理通道点击。Snap 必须 !Offscreen 且宽高 > 0。
//
// Offscreen 不是「在屏幕外」——是「在 UIA 视角里这一帧被裁切/隐藏」，
// 物理坐标可能落在另一枚可见控件上，误点比不点更糟。所以这里直接拒。
func clickAtSnap(s Snap, button string, double bool) error {
	if s.Offscreen {
		return fmt.Errorf("目标元素 offscreen，已拒绝点击（path=%s, name=%q）", s.Path, s.Name)
	}
	w := int(s.Rect.Right - s.Rect.Left)
	h := int(s.Rect.Bottom - s.Rect.Top)
	if w <= 0 || h <= 0 {
		return fmt.Errorf("目标元素矩形宽高异常 (%d×%d)，已拒绝点击（path=%s）", w, h, s.Path)
	}
	cx, cy := s.Rect.Center()
	clickAt(cx, cy, button, double)
	return nil
}

// ───────────────────────── 5 枚 handler ─────────────────────────

func uiaDumpTree(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd, err := resolveHwnd(args)
	if err != nil {
		return "", err
	}
	raw, maxDepth, maxNodes := readWindowArgs(args)
	c, err := pick(raw)
	if err != nil {
		return "", err
	}
	snaps, err := bfsWalk(c, hwnd, raw, maxDepth, maxNodes)
	if err != nil {
		return "", err
	}
	arr := jsonx.NewArray()
	for _, s := range snaps {
		arr.Add(snapToObject(s))
	}
	return jsonx.NewObject().
		Put("hwnd", hwnd).
		Put("raw", raw).
		Put("count", len(snaps)).
		Put("truncated", len(snaps) >= maxNodes).
		Put("nodes", arr).JSON(), nil
}

func uiaFindElements(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd, err := resolveHwnd(args)
	if err != nil {
		return "", err
	}
	raw, maxDepth, maxNodes := readWindowArgs(args)
	sel := readSelector(args)
	if sel.Empty() {
		return "", fmt.Errorf("至少给一条命中条件：control_type / name_eq / name_has / class_has / automation_id")
	}
	limit := args.IntOr("limit", defLimit)
	if limit <= 0 {
		limit = defLimit
	}
	c, err := pick(raw)
	if err != nil {
		return "", err
	}
	snaps, err := bfsWalk(c, hwnd, raw, maxDepth, maxNodes)
	if err != nil {
		return "", err
	}
	arr := jsonx.NewArray()
	hits := 0
	for _, s := range snaps {
		if !sel.Match(s) {
			continue
		}
		arr.Add(snapToObject(s))
		hits++
		if hits >= limit {
			break
		}
	}
	return jsonx.NewObject().
		Put("hwnd", hwnd).
		Put("count", hits).
		Put("truncated", hits >= limit).
		Put("elements", arr).JSON(), nil
}

func uiaElementInfo(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd, err := resolveHwnd(args)
	if err != nil {
		return "", err
	}
	raw, maxDepth, maxNodes := readWindowArgs(args)
	sel := readSelector(args)
	if sel.Empty() {
		return "", fmt.Errorf("至少给一条命中条件")
	}
	c, err := pick(raw)
	if err != nil {
		return "", err
	}
	s, ok, err := findFirst(c, hwnd, raw, sel, maxDepth, maxNodes)
	if err != nil {
		return "", err
	}
	if !ok {
		return jsonx.NewObject().Put("found", false).Put("hwnd", hwnd).JSON(), nil
	}
	out := jsonx.NewObject().Put("found", true)
	out.PutAll(snapToObject(s))
	return out.JSON(), nil
}

func uiaSetFocus(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd, err := resolveHwnd(args)
	if err != nil {
		return "", err
	}
	raw, maxDepth, maxNodes := readWindowArgs(args)
	sel := readSelector(args)
	if sel.Empty() {
		return "", fmt.Errorf("至少给一条命中条件")
	}
	c, err := pick(raw)
	if err != nil {
		return "", err
	}
	// 命中即停走的是「在 Do 闭包内 BFS、第一次匹配调 SetFocus 然后 return」，而不是
	// findFirst + 二次 Do —— 后者会让模型看到的 Snap 来自 arena A、SetFocus 在 arena B 上做，
	// 两次 worker 调用之间窗口结构可能已经变了。
	var focusErr error
	var matched bool
	err = c.Do(func() error {
		root, e := c.fromHwnd(uintptr(hwnd))
		if e != nil {
			focusErr = e
			return nil
		}
		type item struct {
			el    *element
			depth int
		}
		queue := []item{{el: root, depth: 0}}
		seen := 0
		for len(queue) > 0 && seen < maxNodes {
			head := queue[0]
			queue = queue[1:]
			seen++
			sn := head.el.snapOf(head.depth, "")
			if sel.Match(sn) {
				if e := head.el.setFocus(); e != nil {
					focusErr = e
				} else {
					matched = true
				}
				return nil
			}
			if head.depth >= maxDepth {
				continue
			}
			for _, ch := range head.el.children() {
				queue = append(queue, item{el: ch, depth: head.depth + 1})
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if focusErr != nil {
		return "", focusErr
	}
	if !matched {
		return jsonx.NewObject().Put("focused", false).Put("reason", "选择器未命中任何元素").JSON(), nil
	}
	return jsonx.NewObject().Put("focused", true).JSON(), nil
}

func uiaClickElement(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd, err := resolveHwnd(args)
	if err != nil {
		return "", err
	}
	raw, maxDepth, maxNodes := readWindowArgs(args)
	sel := readSelector(args)
	if sel.Empty() {
		return "", fmt.Errorf("至少给一条命中条件")
	}
	button := args.StrOr("button", "left")
	if button == "" {
		button = "left"
	}
	if button != "left" && button != "right" && button != "middle" {
		return "", fmt.Errorf("button 仅支持 left/right/middle，收到 %q", button)
	}
	double := args.Bool("double")
	c, err := pick(raw)
	if err != nil {
		return "", err
	}
	// 点击走 findFirst 而不是 setFocus 那种「Do 内命中即点」：
	// SendInput 必须在 worker 线程之外跑——锁住那条 STA 线程去做鼠标 I/O 会把后续 Do 排队。
	// 代价是 worker 释放 arena 到 SendInput 落地之间窗口可能换 frame；
	// 这个 race 在 desktop_mouse 这一族一直存在，没有更便宜的形状。
	s, ok, err := findFirst(c, hwnd, raw, sel, maxDepth, maxNodes)
	if err != nil {
		return "", err
	}
	if !ok {
		return jsonx.NewObject().Put("clicked", false).Put("reason", "选择器未命中任何元素").JSON(), nil
	}
	if err := clickAtSnap(s, button, double); err != nil {
		return "", err
	}
	cx, cy := s.Rect.Center()
	return jsonx.NewObject().
		Put("clicked", true).
		Put("x", cx).Put("y", cy).
		Put("button", button).Put("double", double).
		Put("matched", snapToObject(s)).JSON(), nil
}

// uiaWaitFor 在同一张窗口上轮询 bfsWalk+Selector.Match，直到 state 条件满足。
//
// 复用 findFirst 而不是另写一条轮询：轮询语义就是「反复问同一条选择器命中了没」，
// 遍历/命中规则必须与 find/info/click 逐字相同（同 §2.3 那条不变量）——否则会出现
// 「wait_for 说出现了、click_element 找不到」这种最难复现的偏差。
//
// 每一轮都先看 ctx.Cancelled()：用户在 web 端点「停止」时 drain 会翻这面旗。
// 命中/超时都不算错误，一律返回 matched 布尔；错误只留给参数非法/COM 挂了/取消之外的失败。
//
// state=disappear 时不返 snap（本来就没命中，没什么可返），只回 waited_ms 表明预算用了多少。
func uiaWaitFor(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	hwnd, err := resolveHwnd(args)
	if err != nil {
		return "", err
	}
	raw, maxDepth, maxNodes := readWindowArgs(args)
	sel := readSelector(args)
	if sel.Empty() {
		return "", fmt.Errorf("至少给一条命中条件：control_type / name_eq / name_has / class_has / automation_id")
	}
	state := args.StrOr("state", "appear")
	if state != "appear" && state != "disappear" {
		return "", fmt.Errorf("state 仅支持 appear / disappear，收到 %q", state)
	}
	timeoutMs := args.IntOr("timeout_ms", defWaitTimeoutMs)
	if timeoutMs <= 0 || timeoutMs > hardMaxWaitMs {
		timeoutMs = defWaitTimeoutMs
	}
	pollMs := args.IntOr("poll_ms", defPollMs)
	if pollMs < minPollMs || pollMs > maxPollMs {
		pollMs = defPollMs
	}
	c, err := pick(raw)
	if err != nil {
		return "", err
	}
	wantFound := state == "appear"
	budget := time.Duration(timeoutMs) * time.Millisecond
	start := time.Now()
	for {
		if ctx != nil && ctx.Cancelled() {
			return jsonx.NewObject().
				Put("matched", false).
				Put("state", state).
				Put("waited_ms", time.Since(start).Milliseconds()).
				Put("reason", "已取消").JSON(), nil
		}
		s, found, e := findFirst(c, hwnd, raw, sel, maxDepth, maxNodes)
		if e != nil {
			return "", e
		}
		elapsed := time.Since(start).Milliseconds()
		if found == wantFound {
			out := jsonx.NewObject().
				Put("matched", true).
				Put("state", state).
				Put("waited_ms", elapsed).
				Put("hwnd", hwnd)
			if wantFound {
				out.Put("snap", snapToObject(s))
			}
			return out.JSON(), nil
		}
		if time.Duration(elapsed)*time.Millisecond >= budget {
			return jsonx.NewObject().
				Put("matched", false).
				Put("state", state).
				Put("waited_ms", elapsed).
				Put("reason", "超时未达成").JSON(), nil
		}
		time.Sleep(time.Duration(pollMs) * time.Millisecond)
	}
}

// snapToObject 把 Snap 转成对外输出的 JSON 对象。
//
// rect 拆成 x/y/width/height + center_x/center_y 五个整数键，而不是塞一个嵌套对象——
// 模型在「点击 / 截图区域」上拿到的 desktop_* 输出也是这套扁平形状，两边对得上一对一。
func snapToObject(s Snap) jsonx.Object {
	w := int(s.Rect.Right - s.Rect.Left)
	h := int(s.Rect.Bottom - s.Rect.Top)
	cx, cy := s.Rect.Center()
	return jsonx.NewObject().
		Put("depth", s.Depth).
		Put("path", s.Path).
		Put("name", s.Name).
		Put("class", s.Class).
		Put("control_type", s.TypeName).
		Put("control_type_id", s.ControlType).
		Put("automation_id", s.AutomationID).
		Put("x", int(s.Rect.Left)).
		Put("y", int(s.Rect.Top)).
		Put("width", w).
		Put("height", h).
		Put("center_x", cx).
		Put("center_y", cy).
		Put("offscreen", s.Offscreen)
}
