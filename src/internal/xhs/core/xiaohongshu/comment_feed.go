package xiaohongshu

import (
	"context"
	"fmt"
	"time"

	"github.com/go-rod/rod"
	"github.com/mowen/mowen-go/src/internal/xhs/core/humanize"
	"github.com/sirupsen/logrus"
)

// CommentFeedAction 表示 Feed 评论动作
type CommentFeedAction struct {
	page *rod.Page
}

// NewCommentFeedAction 创建 Feed 评论动作
func NewCommentFeedAction(page *rod.Page) *CommentFeedAction {
	return &CommentFeedAction{page: page}
}

// PostComment 发表评论到 Feed
func (f *CommentFeedAction) PostComment(ctx context.Context, feedID, xsecToken, content string) error {
	// 不使用 Context(ctx)，避免继承外部 context 的超时
	page := f.page.Timeout(60 * time.Second)

	url := makeFeedDetailURL(feedID, xsecToken)
	logrus.Infof("打开 feed 详情页: %s", url)

	// 导航到详情页
	page.MustNavigate(url)
	waitFeedPageReady(page)
	humanize.Delay(ctx, humanize.AfterNavigate)

	// 检测页面是否可访问
	if err := checkPageAccessible(page); err != nil {
		return err
	}

	elem, err := page.Element("div.input-box div.content-edit span")
	if err != nil {
		logrus.Warnf("Failed to find comment input box: %v", err)
		return fmt.Errorf("未找到评论输入框，该帖子可能不支持评论或网页端不可访问: %w", err)
	}

	if err := humanize.Click(elem); err != nil {
		logrus.Warnf("Failed to click comment input box: %v", err)
		return fmt.Errorf("无法点击评论输入框: %w", err)
	}
	humanize.Delay(ctx, humanize.AfterClick)

	elem2, err := page.Element("div.input-box div.content-edit p.content-input")
	if err != nil {
		logrus.Warnf("Failed to find comment input field: %v", err)
		return fmt.Errorf("未找到评论输入区域: %w", err)
	}

	if err := humanize.Type(ctx, elem2, content); err != nil {
		logrus.Warnf("Failed to input comment content: %v", err)
		return fmt.Errorf("无法输入评论内容: %w", err)
	}

	humanize.Delay(ctx, humanize.AfterType)

	submitButton, err := page.Element("div.bottom button.submit")
	if err != nil {
		logrus.Warnf("Failed to find submit button: %v", err)
		return fmt.Errorf("未找到提交按钮: %w", err)
	}

	if err := humanize.Click(submitButton); err != nil {
		logrus.Warnf("Failed to click submit button: %v", err)
		return fmt.Errorf("无法点击提交按钮: %w", err)
	}

	humanize.Delay(ctx, humanize.AfterClick)

	// 就地校验：提交后评论应在评论区渲染出现；未出现则判定失败，避免假成功。
	if !waitCommentRendered(page, content, 4*time.Second) {
		logrus.Warnf("评论提交后未在评论区渲染，判定未成功: feed=%s", feedID)
		return fmt.Errorf("评论未确认成功：提交后未在评论区出现（可能账号被限制或发送失败），feed: %s", feedID)
	}

	logrus.Infof("Comment posted and verified to feed: %s", feedID)
	return nil
}

// commentRendered 就地读当前页评论区 DOM，判断指定文本的评论是否已渲染出现。
// 不重新导航、不滚动——只读已加载的 .comments-container 的可见文本。
func commentRendered(page *rod.Page, content string) bool {
	res, err := page.Eval(`(txt) => {
		const c = document.querySelector('.comments-container');
		return c ? c.innerText.includes(txt) : false;
	}`, content)
	if err != nil {
		return false
	}
	return res.Value.Bool()
}

func waitCommentRendered(page *rod.Page, content string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if commentRendered(page, content) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// ReplyToComment 回复指定评论
func (f *CommentFeedAction) ReplyToComment(ctx context.Context, feedID, xsecToken, commentID, userID, content string) error {
	// 增加超时时间，因为需要滚动查找评论
	// 注意：不使用 Context(ctx)，避免继承外部 context 的超时
	page := f.page.Timeout(5 * time.Minute)
	url := makeFeedDetailURL(feedID, xsecToken)
	logrus.Infof("打开 feed 详情页进行回复: %s", url)

	// 导航到详情页
	page.MustNavigate(url)
	waitFeedPageReady(page)
	humanize.Delay(ctx, humanize.AfterNavigate)

	// 检测页面是否可访问
	if err := checkPageAccessible(page); err != nil {
		return err
	}

	time.Sleep(2 * time.Second)

	// 使用 Go 实现的查找逻辑
	commentEl, err := findCommentElement(ctx, page, commentID, userID)
	if err != nil {
		return fmt.Errorf("无法找到评论: %w", err)
	}

	// 滚动到评论位置
	logrus.Info("滚动到评论位置...")
	commentEl.MustScrollIntoView()
	humanize.Delay(ctx, humanize.BetweenScroll)

	logrus.Info("准备点击回复按钮")

	// 查找并点击回复按钮
	replyBtn, err := commentEl.Element(".right .interactions .reply")
	if err != nil {
		return fmt.Errorf("无法找到回复按钮: %w", err)
	}

	if err := humanize.Click(replyBtn); err != nil {
		return fmt.Errorf("点击回复按钮失败: %w", err)
	}

	humanize.Delay(ctx, humanize.AfterClick)

	// 查找回复输入框
	inputEl, err := page.Element("div.input-box div.content-edit p.content-input")
	if err != nil {
		return fmt.Errorf("无法找到回复输入框: %w", err)
	}

	// 输入内容
	if err := humanize.Type(ctx, inputEl, content); err != nil {
		return fmt.Errorf("输入回复内容失败: %w", err)
	}

	humanize.Delay(ctx, humanize.AfterType)

	// 查找并点击提交按钮
	submitBtn, err := page.Element("div.bottom button.submit")
	if err != nil {
		return fmt.Errorf("无法找到提交按钮: %w", err)
	}

	if err := humanize.Click(submitBtn); err != nil {
		return fmt.Errorf("点击提交按钮失败: %w", err)
	}

	humanize.Delay(ctx, humanize.AfterClick)

	// 就地校验：回复应在评论区渲染出现，否则判定未成功。
	if !waitCommentRendered(page, content, 4*time.Second) {
		logrus.Warnf("回复提交后未在评论区渲染，判定未成功: feed=%s", feedID)
		return fmt.Errorf("回复未确认成功：提交后未在评论区出现（可能账号被限制或发送失败）")
	}

	logrus.Infof("回复评论成功并已确认")
	return nil
}

// findCommentElement 滚动查找指定评论：提供 commentID 时精确匹配，仅未提供时按 userID 匹配。
// 二级评论折叠在「展开 N 条回复」后面，未展开时不在 DOM 里，因此查找过程中要展开。
func findCommentElement(ctx context.Context, page *rod.Page, commentID, userID string) (*rod.Element, error) {
	logrus.Infof("开始查找评论 - commentID: %s, userID: %s", commentID, userID)

	scrollToCommentsArea(page)
	humanize.Delay(ctx, humanize.BetweenScroll)

	lastCommentCount := 0
	stagnantChecks := 0
	expandRounds := 0
	deadline := time.Now().Add(maxSearchDuration)

	// attempt 只数下滚，展开不计入，由 deadline 收口。
	for attempt := 0; attempt < maxSearchScrolls; {
		if time.Now().After(deadline) {
			logrus.Warnf("查找超过 %s，停止", maxSearchDuration)
			return nil, fmt.Errorf("评论区过大，%s 内未找到目标评论 (commentID: %s, userID: %s)",
				maxSearchDuration, commentID, userID)
		}

		// 1. 先查已渲染的评论
		if el := lookupComment(page, commentID, userID); el != nil {
			logrus.Infof("✓ 找到目标评论（下滚 %d 次）", attempt)
			return el, nil
		}

		// 2. 展开视野里的楼中楼后再查一次
		if expandRounds < maxExpandRounds {
			if expanded := expandNearbyReplies(ctx, page); expanded > 0 {
				expandRounds++
				humanize.Delay(ctx, humanize.Reading)

				if el := lookupComment(page, commentID, userID); el != nil {
					logrus.Infof("✓ 展开楼中楼后找到目标评论（下滚 %d 次）", attempt)
					return el, nil
				}

				continue
			}
		}
		expandRounds = 0
		attempt++

		// 3. 到底则不再加载
		if checkEndContainer(page) {
			logrus.Info("已到达评论底部，未找到目标评论")
			break
		}

		// 4. 评论数停滞说明加载不动了
		currentCount := getCommentCount(page)
		if currentCount != lastCommentCount {
			lastCommentCount = currentCount
			stagnantChecks = 0
		} else {
			stagnantChecks++
			if stagnantChecks >= 10 {
				logrus.Info("评论数量停滞，停止查找")
				break
			}
		}

		// 5. 滚到最后一条评论再继续下滚，触发懒加载
		if currentCount > 0 {
			if elements, err := page.Timeout(2 * time.Second).Elements(".comment-item"); err == nil && len(elements) > 0 {
				if err := elements[len(elements)-1].ScrollIntoView(); err != nil {
					logrus.Debugf("滚动到最后一条评论失败: %v", err)
				}
			}
			humanize.Delay(ctx, humanize.BetweenScroll)
		}

		humanScroll(ctx, page, "normal", false, 1)
		humanize.Delay(ctx, humanize.BetweenScroll)
	}

	return nil, fmt.Errorf("未找到评论 (commentID: %s, userID: %s)", commentID, userID)
}

// lookupComment 在当前已渲染的评论里查找目标，找不到返回 nil。
func lookupComment(page *rod.Page, commentID, userID string) *rod.Element {
	return lookupCommentTarget(commentID, userID,
		func(id string) *rod.Element {
			if el, err := page.Timeout(2 * time.Second).Element(fmt.Sprintf("#comment-%s", id)); err == nil {
				return el
			}
			return nil
		},
		func(id string) *rod.Element {
			// 一级和二级评论都带 .comment-item；.parent-comment 会把整个楼层一起匹配上。
			elements, err := page.Timeout(2 * time.Second).Elements(".comment-item")
			if err != nil {
				return nil
			}
			for _, el := range elements {
				if userEl, err := el.Timeout(500 * time.Millisecond).Element(fmt.Sprintf(`[data-user-id="%s"]`, id)); err == nil && userEl != nil {
					return el
				}
			}
			return nil
		})
}

// lookupCommentTarget 将评论定位策略与页面查询分开。
func lookupCommentTarget(commentID, userID string, findByID, findByUserID func(string) *rod.Element) *rod.Element {
	if commentID != "" {
		// 同一用户可能有多条评论；ID 未命中时留给上层展开、滚动后重查，不能按用户兜底。
		return findByID(commentID)
	}
	if userID != "" {
		return findByUserID(userID)
	}
	return nil
}

// markVisibleTextElement 在当前页找「可见且文本命中」的元素，打临时属性后交给 rod 点击。
//
// rod 的 Page.Element() 底层就是 querySelector，只吃 CSS 选择器，不认
// Puppeteer 的 text 斜杠语法：一旦把它混进选择器，整条 querySelector 直接抛 SyntaxError，
// 于是永远点不到菜单里的删除项（表现为每条评论都删失败）。这里改用 JS 判可见性 + 文本，
// 命中后打一个临时属性，再用合法 CSS 属性选择器取回元素，humanize.Click 照常点。
func markVisibleTextElement(page *rod.Page, selector, texts, marker string) (*rod.Element, error) {
	res, err := page.Eval(`(a) => {
		const kws = a.texts.split('|').filter(Boolean);
		const txt = (el) => (el.innerText || el.textContent || '').trim();
		// 与 humanize.Visible 同口径：祖先 opacity 连乘。浮层刚弹出时带
		// v-enter-from（opacity:0），只看元素自身会选中还在淡入、点不动的项。
		const effectiveOpacity = (el) => {
			let v = 1;
			for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
				const s = getComputedStyle(n);
				if (s.display === 'none' || s.visibility === 'hidden') return 0;
				const o = parseFloat(s.opacity);
				if (!isNaN(o)) v *= o;
			}
			return v;
		};
		const visible = (el) => {
			const r = el.getBoundingClientRect();
			return r.width > 0 && r.height > 0 && effectiveOpacity(el) >= 0.1;
		};
		const nodes = Array.from(document.querySelectorAll(a.selector)).filter(visible);
		// 精确匹配优先，避免「删除」误中「删除并拉黑」之类。
		const target = nodes.find((el) => kws.includes(txt(el))) ||
			nodes.find((el) => kws.some((k) => txt(el).includes(k)));
		if (!target) return false;
		target.setAttribute(a.marker, '1');
		return true;
	}`, map[string]string{"selector": selector, "texts": texts, "marker": marker})
	if err != nil {
		return nil, err
	}
	if !res.Value.Bool() {
		return nil, fmt.Errorf("没有可见且文本命中 %s 的元素", texts)
	}
	return page.Timeout(2 * time.Second).Element("[" + marker + "]")
}

// waitVisibleTextElement 给 markVisibleTextElement 加一段短暂轮询，兼容菜单渐显动画。
func waitVisibleTextElement(page *rod.Page, selector, texts, marker string, timeout time.Duration) (*rod.Element, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		el, err := markVisibleTextElement(page, selector, texts, marker)
		if err == nil && el != nil {
			return el, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, lastErr
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// DeleteComment 删除自己在某篇笔记下的一条评论。
//
// 小红书网页端的删除入口藏在评论 hover 后的「…」菜单里：
//
//	hover 评论 → 点「…」→ 点「删除」→ 确认弹窗里点「确认」。
//
// 只能删自己的评论；评论必须先在 DOM 里（findCommentElement 会滚动 + 展开楼中楼查找）。
// 删除后校验该评论节点从 DOM 消失，避免"点了没生效"的假成功。
func (f *CommentFeedAction) DeleteComment(ctx context.Context, feedID, xsecToken, commentID, userID string) error {
	page := f.page.Timeout(5 * time.Minute)
	url := makeFeedDetailURL(feedID, xsecToken)
	logrus.Infof("打开 feed 详情页进行删除评论: %s (commentID=%s, userID=%s)", url, commentID, userID)

	page.MustNavigate(url)
	waitFeedPageReady(page)
	humanize.Delay(ctx, humanize.AfterNavigate)

	if err := checkPageAccessible(page); err != nil {
		return err
	}

	// 1. 找到目标评论（滚动 + 展开楼中楼）
	comment, err := findCommentElement(ctx, page, commentID, userID)
	if err != nil {
		return fmt.Errorf("未找到待删除的评论，无法删除: %w", err)
	}

	// 2-6. 就地删除：hover → 更多 → 删除评论 → 确认 → 校验消失。
	// 与单页面批删共用同一份实现（deleteCommentElement），避免两套定位器漂移。
	return deleteCommentElement(ctx, page, comment, commentID, userID)
}

const moreMarker = "data-mowen-del-more"

// markVisibleMoreInComment 在目标评论节点内找到真实可见的「更多」入口并打临时标记。
//
// 真实 DOM（2026-11-22 实测）：.comment-menu > .delete-dropdown.comment-delete-dropdown > svg.reds-icon.more。
// 旧实现直接 comment.Element('[class*="more"]') 有两个坑：虚拟列表滚过后 comment 可能已 detach，
// 且 svg 命中区只有 16px、常因 WaitInteractable 超时。这里用 JS 在节点内找可见的父级 div，
// 再走合法 CSS 属性选择器取回，交给 humanize.Click 保持拟人点击。
func markVisibleMoreInComment(comment *rod.Element, marker string) (*rod.Element, error) {
	// 清掉上一次失败遗留的标记，避免点到旧节点。
	if _, err := comment.Page().Eval(`(m) => {
		document.querySelectorAll('[' + m + ']').forEach(function (e) { e.removeAttribute(m); });
	}`, marker); err != nil {
		return nil, err
	}
	res, err := comment.Eval(`function (m) {
		const root = this;
		const effOpacity = function (el) {
			let v = 1;
			for (let n = el; n && n.nodeType === 1; n = n.parentElement) {
				const s = getComputedStyle(n);
				if (s.display === 'none' || s.visibility === 'hidden') return 0;
				const o = parseFloat(s.opacity);
				if (!isNaN(o)) v *= o;
			}
			return v;
		};
		const visible = function (el) {
			const r = el.getBoundingClientRect();
			return r.width > 1 && r.height > 1 && effOpacity(el) >= 0.05;
		};
		const nodes = Array.from(root.querySelectorAll('*')).filter(visible);
		const sels = [
			'.delete-dropdown.comment-delete-dropdown',
			'[class*="delete-dropdown"]',
			'.comment-menu svg.reds-icon.more',
			'[class*="more"]', '[class*="More"]',
			'svg[name="more"]'
		];
		let target = null;
		for (const sel of sels) {
			const hit = nodes.find(function (n) {
				try { return n.matches(sel); } catch (e) { return false; }
			});
			if (hit) { target = hit; break; }
		}
		if (!target) return false;
		// 命中 svg/use 时退回它的可点击父级 div，避免 16px 图标的交互性等待超时。
		if (target.tagName === 'svg' || target.tagName === 'use') {
			const parent = target.parentElement;
			if (parent && visible(parent)) target = parent;
		}
		target.setAttribute(m, '1');
		return true;
	}`, marker)
	if err != nil || !res.Value.Bool() {
		return nil, fmt.Errorf("未找到可见的更多入口: %v", err)
	}
	return comment.Page().Timeout(2 * time.Second).Element(`[` + marker + `="1"]`)
}

// deleteCommentElement 就地删除一个已经在 DOM 里的评论元素。
// 与 DeleteComment 的区别：不导航、不 findCommentElement 从头滚动查找——元素已在手。
// hover → 更多 → 删除评论 → 确认 → 校验消失，定位器全部复用已验证的 waitVisibleTextElement。
func deleteCommentElement(ctx context.Context, page *rod.Page, comment *rod.Element, commentID, userID string) error {
	// 虚拟列表会在滚动中重渲染；用 ID 重新取一次，避免拿到已 detach 的旧节点。
	if fresh := lookupComment(page, commentID, userID); fresh != nil {
		comment = fresh
	}
	if comment == nil {
		return fmt.Errorf("目标评论已不在页面上: %s", commentID)
	}

	// 1. hover 评论，让「…」更多按钮显形
	if err := humanize.Hover(comment); err != nil {
		return fmt.Errorf("无法悬停到目标评论: %w", err)
	}
	humanize.Delay(ctx, humanize.AfterClick)

	// 2. 找「…」更多操作按钮（JS 可见性定位 + 旧选择器兜底）
	more, moreErr := markVisibleMoreInComment(comment, moreMarker)
	if moreErr != nil || more == nil {
		var err error
		more, err = comment.Timeout(2 * time.Second).Element(
			`[class*="more"], [class*="More"], .right .icon, .action .more, svg[name="more"], i[class*="more"]`)
		if err != nil || more == nil {
			return fmt.Errorf("目标评论未显示「更多」菜单（可能不是自己的评论，或网页端不支持删除）: %v", moreErr)
		}
	}
	openedByJS := false
	if err := humanize.Click(more); err != nil {
		// 拟人点击偶尔被动画/遮挡挡住；保留全部延迟，只把最后一次点击退回 DOM click。
		logrus.Warnf("拟人点击「更多」失败，退回 DOM 点击继续: %v", err)
		if _, e := more.Eval(`(e) => { e.click(); return true; }`); e != nil {
			return fmt.Errorf("无法打开评论「更多」菜单: %w", err)
		}
		openedByJS = true
	}
	humanize.Delay(ctx, humanize.AfterClick)

	// 3. 点菜单里的「删除评论」。菜单是浮层（.dropdown-items），必须用文本定位，
	//    但不能把 Puppeteer 的 text 斜杠语法塞进 CSS 选择器 —— 详见 markVisibleTextElement 注释。
	delBtn, err := waitVisibleTextElement(page,
		`.dropdown-items .menu-item, [class*="dropdown-items"] [class*="menu-item"]`,
		"删除评论|删除", "data-mowen-del-menu", 3*time.Second)
	if err != nil && !openedByJS {
		if _, e := more.Eval(`(e) => { e.click(); return true; }`); e == nil {
			openedByJS = true
			humanize.Delay(ctx, humanize.AfterClick)
			delBtn, err = waitVisibleTextElement(page,
				`.dropdown-items .menu-item, [class*="dropdown-items"] [class*="menu-item"]`,
				"删除评论|删除", "data-mowen-del-menu", 3*time.Second)
		}
	}
	if err != nil {
		return fmt.Errorf("菜单里未找到「删除评论」项（只能删除自己发布的评论）: %w", err)
	}
	if err := humanize.Click(delBtn); err != nil {
		return fmt.Errorf("无法点击「删除评论」: %w", err)
	}
	humanize.Delay(ctx, humanize.AfterClick)

	// 4. 确认弹窗（若出现）：点「确认 / 确定」。只认真正可见的按钮。
	// 真实弹窗（2026-11 探测）：`<div class="foot-btn strong">确定</div>` —— 不是 button，
	// 也没有 btn/confirm/dialog 类名，必须把 .foot-btn 也纳入候选；文本精确匹配「确定」。
	confirm, e := waitVisibleTextElement(page,
		`button, [role="button"], [class*="btn"], [class*="foot-btn"], [class*="confirm"], .mask *, [class*="dialog"] *`,
		"确定|确认|确认删除", "data-mowen-del-confirm", 1800*time.Millisecond)
	if e == nil && confirm != nil {
		if err := humanize.Click(confirm); err != nil {
			return fmt.Errorf("无法确认删除: %w", err)
		}
		humanize.Delay(ctx, humanize.AfterClick)
	} else {
		logrus.Infof("未出现删除确认弹窗，按直接删除继续: commentID=%s", commentID)
	}

	// 5. 就地校验：目标评论从 DOM 消失
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if lookupComment(page, commentID, userID) == nil {
			logrus.Infof("评论已删除并从 DOM 消失: commentID=%s, userID=%s", commentID, userID)
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("删除后评论仍在页面上，判定未成功（可能无权限或非本人评论）: commentID=%s, userID=%s", commentID, userID)
}
