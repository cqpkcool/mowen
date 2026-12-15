package xiaohongshu

// 单页面顺序批删：打开一次详情页，滚动加载评论的同时就地删除当前账号的评论。
//
// 与旧链路（DeleteCommentFromFeed）的本质区别：
//   旧：每删一条评论 = 新开一个浏览器 + 重新导航详情页 + 从头滚动查找该评论。
//   新：整篇笔记只开一个浏览器、导航一次；评论一边滚进 DOM 一边就地删除。
//
// 拟人延迟、定位器、确认弹窗处理全部复用已验证的实现，不引入新的点击方式。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/go-rod/rod"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/xhs/core/humanize"
	"github.com/sirupsen/logrus"
)

var inplaceLog = common.LogOf("xhs-inplace-del")

// InPlaceDeleteConfig 单页面批删的运行时配置。
type InPlaceDeleteConfig struct {
	MaxComments       int      // 整篇最多删除多少条自己的评论，0 用默认
	MaxScrollRounds   int      // 最多滚动多少轮，0 用默认
	ScrollSpeed       string   // 滚动速度：slow/normal/fast
	MaxStagnantRounds int      // 已加载评论数连续多少轮不再增长才收尾，0 用默认（3）
	Concurrency       int      // 全量批删并发页签数，仅 DeleteMyCommentsAcrossFeeds 使用；0 用默认
	AlreadyDeletedIDs []string // 前一次尝试已确认删除成功的评论 ID：本轮绝不再下手删，防止重复删到同一条
}

func (c InPlaceDeleteConfig) normalize() InPlaceDeleteConfig {
	if c.MaxComments <= 0 {
		c.MaxComments = 100
	}
	if c.MaxScrollRounds <= 0 {
		c.MaxScrollRounds = 40
	}
	if c.ScrollSpeed == "" {
		c.ScrollSpeed = "fast"
	}
	if c.MaxStagnantRounds <= 0 {
		c.MaxStagnantRounds = 3
	}
	return c
}

// InPlaceDeleteItem 逐条删除结果，给上层汇总成前端表格。
type InPlaceDeleteItem struct {
	Round    int    `json:"round"`
	ID       string `json:"id"`
	Content  string `json:"content"`
	UserID   string `json:"user_id,omitempty"`
	Nickname string `json:"nickname,omitempty"`
	OK       bool   `json:"ok"`
	Reason   string `json:"reason,omitempty"`
}

// InPlaceDeleteResult 单页面批删结果。
type InPlaceDeleteResult struct {
	Found      int
	Deleted    int
	Failed     int
	Remaining  int // 终检时状态树里仍属于当前账号、且未确认删除成功的评论数
	Rounds     int
	EndReached bool
	Done       bool
	StopReason string
	Items      []InPlaceDeleteItem
}

// inPlaceRef 从评论树筛出的一条"自己的评论"。
type inPlaceRef struct {
	id, content, uid, nick string
}

// collectMyCommentRefs 递归收集一级评论与楼中楼里属于当前账号的评论。
// attempted 里的 ID 已处理过（含失败），不重试，防止卡死。
func collectMyCommentRefs(list []Comment, myID, myName string, attempted, seen map[string]bool, out *[]inPlaceRef) {
	for _, c := range list {
		uid := strings.TrimSpace(c.UserInfo.UserID)
		isMine := (myID != "" && uid != "" && strings.EqualFold(uid, myID)) ||
			(myName != "" && (c.UserInfo.Nickname == myName || c.UserInfo.NickName == myName))
		if isMine && c.ID != "" && !attempted[c.ID] && !seen[c.ID] {
			seen[c.ID] = true
			*out = append(*out, inPlaceRef{id: c.ID, content: c.Content, uid: uid, nick: c.UserInfo.Nickname})
		}
		collectMyCommentRefs(c.SubComments, myID, myName, attempted, seen, out)
	}
}

// countComments 递归统计状态树里已加载的评论数（含楼中楼）。
// 这是判断「评论还在不在增长」的唯一依据：小红书首屏只把 10 条一级评论塞进
// __INITIAL_STATE__，滚动才会灌入下一段（实测 10 → 20 → 30）。
func countComments(list []Comment) int {
	n := len(list)
	for _, c := range list {
		n += countComments(c.SubComments)
	}
	return n
}

// seedDeletedIDs 把「上一次尝试已确认删除成功的评论 ID」预置进两个集合，供补跑复用：
//
//   - attempted：collectMyCommentRefs 会跳过这些 ID，本轮绝不再点「更多 → 删除评论」。
//     补跑会重开浏览器、重建 attempted，页面状态树又不一定同步移除已删评论，
//     不预置就会对同一条评论重复下手（轻则重复失败、重则误点到相邻别人的评论）。
//   - deletedIDs：终检的「状态树 − 已删 ID」差集要靠它扣掉陈旧条目，
//     否则首次已删、状态树里还留着的评论会被误判成「仍剩 N 条」，永远报未删净。
//
// 这两个集合同生源但用途不同，缺一不可；抽成纯函数便于围栏测试钉住。
func seedDeletedIDs(ids []string) (attempted, deleted map[string]bool) {
	attempted = map[string]bool{}
	deleted = map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		attempted[id] = true
		deleted[id] = true
	}
	return attempted, deleted
}

// remainingCommentRefs 从「状态树里所有自己的评论」里扣掉已确认删除成功的 ID，
// 剩下的就是还没删掉的：删除失败、DOM 没滚到、收尾前刚加载进来的都算。
// 用 ID 差集而不是只看状态树或只看 DOM：实测删除后 __INITIAL_STATE__ 不一定同步
// 移除（只看状态树会把已删的误判成剩余），虚拟列表又只渲染视口内评论（只看 DOM 会漏）。
func remainingCommentRefs(all []inPlaceRef, deletedIDs map[string]bool) []inPlaceRef {
	out := []inPlaceRef{}
	for _, r := range all {
		if !deletedIDs[r.id] {
			out = append(out, r)
		}
	}
	return out
}

const (
	// 真实账号实测：导航后 __INITIAL_STATE__ 约 1.4s 才出现，5 路并发时更慢。
	// 原来 5×400ms=2s 的预算会在页面刚起来时误报「无法获取初始状态数据」。
	detailReadAttempts = 12
	detailReadGap      = 500 * time.Millisecond
	// 整篇最多允许重新导航恢复 2 次：状态树中途消失（SPA 路由被重置/风控跳板页）
	// 时重新打开原笔记页接着删，比直接判「该篇未覆盖全部」有用得多。
	maxFeedRecoveries = 2
)

// readFeedDetail 带上下文地轮询状态树，直到拿到本 feed 的详情或预算耗尽。
// 加载失败与「真的没有评论」是两件事：这里只负责拿详情，不把失败伪装成 0。
func readFeedDetail(ctx context.Context, page *rod.Page, act *FeedDetailAction, feedID string) (*FeedDetailResponse, error) {
	var lastErr error
	for i := 0; i < detailReadAttempts; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		detail, derr := act.extractFeedDetail(page, feedID)
		if derr == nil && detail != nil {
			return detail, nil
		}
		if derr != nil {
			lastErr = derr
		} else {
			lastErr = fmt.Errorf("笔记详情为空")
		}
		if i < detailReadAttempts-1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(detailReadGap):
			}
		}
	}
	return nil, lastErr
}

// domCommentRef 是 DOM 兜底读到的评论。真实账号实测：同一 browser/page 连续打开
// 多篇笔记后，站点偶尔返回 `__INITIAL_STATE__` 存在但 `note.noteDetailMap` 消失的
// 页面壳，评论却照常渲染。此时不能报错跳过——DOM 上的评论一样要能删。
type domCommentRef struct {
	ID       string `json:"id"`
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname"`
	Content  string `json:"content"`
}

// readCommentRefsFromDOM 从已渲染的 .comment-item 读当前账号评论。
// 过滤口径与状态树完全一致：user_id 精确匹配（忽略大小写），或昵称精确匹配。
// 绝不按"有删除菜单"判断归属——菜单对别人的评论也可能存在。
func readCommentRefsFromDOM(ctx context.Context, page *rod.Page, myID, myName string, attempted map[string]bool) ([]inPlaceRef, int, error) {
	res, err := page.Timeout(4 * time.Second).Eval(`() => {
		const container = document.querySelector('.comments-container');
		if (!container) return JSON.stringify({ready: false, items: []});
		const items = Array.from(document.querySelectorAll('.comment-item')).map(function (el) {
			const id = (el.id || '').replace(/^comment-/, '');
			const u = el.querySelector('[data-user-id]');
			const nick = el.querySelector('.author .name, .name');
			const content = el.querySelector('.content');
			return {
				id: id,
				user_id: u ? (u.getAttribute('data-user-id') || '') : '',
				nickname: nick ? (nick.innerText || '').trim() : '',
				content: content ? (content.innerText || '').trim() : ''
			};
		});
		return JSON.stringify({ready: true, items: items});
	}`)
	if err != nil {
		return nil, 0, err
	}
	var payload struct {
		Ready bool            `json:"ready"`
		Items []domCommentRef `json:"items"`
	}
	if err := json.Unmarshal([]byte(res.Value.String()), &payload); err != nil {
		return nil, 0, fmt.Errorf("解析评论 DOM 失败: %w", err)
	}
	if !payload.Ready {
		return nil, 0, fmt.Errorf("评论区容器未渲染（页面可能未加载或已被风控拦截）")
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	out := []inPlaceRef{}
	for _, it := range payload.Items {
		id := strings.TrimSpace(it.ID)
		uid := strings.TrimSpace(it.UserID)
		nick := strings.TrimSpace(it.Nickname)
		isMine := (myID != "" && uid != "" && strings.EqualFold(uid, myID)) ||
			(myName != "" && (nick == myName))
		if isMine && id != "" && !attempted[id] {
			out = append(out, inPlaceRef{id: id, content: it.Content, uid: uid, nick: nick})
		}
	}
	return out, len(payload.Items), nil
}

// recoverFeedPage 用原来的 feedID+xsec_token 重新导航。已删评论靠 attempted 账本跳过，
// 重开页面不会重复下手；只是滚动进度回到顶部，下一轮重新加载即可。
func recoverFeedPage(ctx context.Context, page *rod.Page, feedID, xsecToken string) error {
	url := makeFeedDetailURL(feedID, xsecToken)
	err := retry.Do(func() error {
		if err := page.Navigate(url); err != nil {
			return err
		}
		// 404 跳板页 3s 后会自动跳走，必须在 waitFeedPageReady 之前先认出来
		if err := checkPageAccessible(page); err != nil {
			return err
		}
		waitFeedPageReady(page)
		return nil
	}, retry.Attempts(2), retry.Delay(500*time.Millisecond), retry.MaxJitter(500*time.Millisecond))
	if err != nil {
		return fmt.Errorf("重新打开笔记页失败：%w", err)
	}
	humanize.Delay(ctx, humanize.AfterNavigate)
	return checkPageAccessible(page)
}

// verifyNoMyCommentsLeft 收尾复核：重新读一次状态树，算「还有几条自己的评论没删掉」。
// 必须传空 attempted——沿用主循环「试过就不再重试」的集合会把删除失败的条目静默排除，
// 复核必然得 0，等于没验。前面每轮 loadCommentRefs 都成功读过，到这里列表为空
// 只可能是评论真的清空了，不能当成加载失败。
func verifyNoMyCommentsLeft(ctx context.Context, page *rod.Page, act *FeedDetailAction, feedID, myID, myName string, deletedIDs map[string]bool) (int, error) {
	// 与主循环完全同口径：状态树 + DOM 取并集。状态树只留首屏 10 条，用户滚进 DOM
	// 的楼中楼回复不在里面；只验状态树会把它们全漏掉，误报 Remaining=0 提前收尾。
	var stateRefs []inPlaceRef
	stateCount := 0
	stateOK := false
	if detail, err := act.extractFeedDetail(page, feedID); err == nil && detail != nil {
		stateRefs = []inPlaceRef{}
		collectMyCommentRefs(detail.Comments.List, myID, myName, nil, map[string]bool{}, &stateRefs)
		stateCount = countComments(detail.Comments.List)
		stateOK = true
	}
	domRefs, domCount, domErr := readCommentRefsFromDOM(ctx, page, myID, myName, nil)
	if domErr != nil {
		domRefs, domCount = nil, 0
	}
	if stateOK || domErr == nil {
		all, _ := mergeCommentRefs(stateRefs, domRefs, stateCount, domCount)
		if !stateOK && domErr == nil {
			inplaceLog.Infof("终检状态树不可用，改用 DOM 复核 feed=%s", feedID)
		}
		inplaceLog.Infof("终检并集复核 feed=%s: 状态树%d条+DOM%d条 → 自己%d条，已删账本%d",
			feedID, stateCount, domCount, len(all), len(deletedIDs))
		return len(remainingCommentRefs(all, deletedIDs)), nil
	}
	detail, derr := readFeedDetail(ctx, page, act, feedID)
	if derr == nil && detail != nil {
		all := []inPlaceRef{}
		collectMyCommentRefs(detail.Comments.List, myID, myName, nil, map[string]bool{}, &all)
		return len(remainingCommentRefs(all, deletedIDs)), nil
	}
	if derr != nil {
		return 0, fmt.Errorf("终检复核失败（重试 %d 次）：%v；DOM 兜底也失败：%v", detailReadAttempts, derr, domErr)
	}
	return 0, fmt.Errorf("终检复核失败：状态树评论列表为空且 DOM 兜底失败：%v", domErr)
}

// verifyWithRecovery 复核失败时先重开页面再验一次。状态树中途消失是真实账号上
// 反复出现的现象，直接报错会让本来删净的篇被误标为未完成。
func verifyWithRecovery(ctx context.Context, page *rod.Page, detailAction *FeedDetailAction, feedID, xsecToken, myID, myName string, deletedIDs map[string]bool, recoveries *int) (int, error) {
	left, err := verifyNoMyCommentsLeft(ctx, page, detailAction, feedID, myID, myName, deletedIDs)
	if err == nil || *recoveries >= maxFeedRecoveries {
		return left, err
	}
	inplaceLog.Warnf("终检读取失败，重新导航恢复 feed=%s: %v", feedID, err)
	if rerr := recoverFeedPage(ctx, page, feedID, xsecToken); rerr != nil {
		return left, fmt.Errorf("%v；恢复页面失败：%v", err, rerr)
	}
	*recoveries++
	return verifyNoMyCommentsLeft(ctx, page, detailAction, feedID, myID, myName, deletedIDs)
}

// mergeCommentRefs 把「状态树筛出的自己的评论」和「DOM 筛出的自己的评论」按评论 ID
// 去重合并，评论数取两者最大值。
//
// 为什么必须取并集，而不是「状态树有数据就直接用」：2026-11-23 真实账号实测，
// 小红书 __INITIAL_STATE__.note.noteDetailMap[feed].comments.list 永远只保留首屏
// 10 条，滚动加载出来的评论只进 DOM、不进状态树。用户自己的 10 条楼中楼回复到第
// 46 轮（scrollTop=30853）才进 DOM。旧代码在状态树有 10 条时直接 return，从不读
// DOM，于是这些评论永远筛不到、永远删不掉；评论数又恒为状态树的 10，连续 3 轮
// 判停滞就收尾，终检也只读状态树误判 Remaining=0 —— 整篇 deleted=0 却显示成功。
// 状态树与 DOM 是同一评论区在不同加载阶段的两个视图，取并集才是真相。
func mergeCommentRefs(stateRefs, domRefs []inPlaceRef, stateCount, domCount int) ([]inPlaceRef, int) {
	seen := map[string]bool{}
	out := make([]inPlaceRef, 0, len(stateRefs)+len(domRefs))
	for _, r := range stateRefs {
		id := strings.TrimSpace(r.id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, r)
	}
	for _, r := range domRefs {
		id := strings.TrimSpace(r.id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, r)
	}
	loaded := stateCount
	if domCount > loaded {
		loaded = domCount
	}
	return out, loaded
}

// loadCommentRefs 同时读状态树与 DOM 并取并集，筛出自己的评论，返回已加载评论总数。
//
// P0：旧代码把 extractFeedDetail 失败、以及状态树里空评论列表，全都静默当成
// 「没有自己的评论」——实测有一篇导航 34s、状态树 0|0|0（页面压根没加载出来），
// 程序照样跳过、不报错、不重试，用户看到的就是「一直在跑却没删」。
// 现在把「评论数据没就绪」和「真的没有自己的评论」严格分开：前者重试，
// 重试耗尽返回明确 error，由上层如实回显，绝不伪装成 0 条。
func loadCommentRefs(ctx context.Context, page *rod.Page, act *FeedDetailAction, feedID, myID, myName string, attempted map[string]bool) ([]inPlaceRef, int, error) {
	// 状态树快读：只作为并集的一部分，不再「有数据就短路返回」。
	var stateRefs []inPlaceRef
	stateCount := 0
	stateOK := false
	if detail, err := act.extractFeedDetail(page, feedID); err == nil && detail != nil && len(detail.Comments.List) > 0 {
		stateRefs = []inPlaceRef{}
		collectMyCommentRefs(detail.Comments.List, myID, myName, attempted, map[string]bool{}, &stateRefs)
		stateCount = countComments(detail.Comments.List)
		stateOK = true
	}

	// DOM 快读：滚动加载的评论只在这里。状态树卡在首屏 10 条时，DOM 才是完整视图。
	domRefs, domCount, domErr := readCommentRefsFromDOM(ctx, page, myID, myName, attempted)
	domOK := domErr == nil
	if !domOK {
		domRefs, domCount = nil, 0
	}

	if stateOK || domOK {
		refs, loaded := mergeCommentRefs(stateRefs, domRefs, stateCount, domCount)
		logrus.Debugf("读评论并集 feed=%s 状态树%d条 DOM%d条 → 自己%d条", feedID, stateCount, domCount, len(refs))
		if !stateOK && domOK && domCount > 0 {
			inplaceLog.Warnf("状态树未就绪，改用 DOM 读取 feed=%s（本轮 %d 条评论）", feedID, domCount)
		}
		return refs, loaded, nil
	}

	// 两个快读通道都没数据：可能页面还在加载，走完整重试预算后再判失败。
	detail, derr := readFeedDetail(ctx, page, act, feedID)
	if derr == nil && detail != nil && len(detail.Comments.List) > 0 {
		refs := []inPlaceRef{}
		collectMyCommentRefs(detail.Comments.List, myID, myName, attempted, map[string]bool{}, &refs)
		return refs, countComments(detail.Comments.List), nil
	}
	if derr != nil {
		return nil, 0, fmt.Errorf("评论数据加载失败（重试 %d 次仍不可用）：%v；DOM 兜底也失败：%v", detailReadAttempts, derr, domErr)
	}
	return nil, 0, fmt.Errorf("评论数据加载失败（重试 %d 次仍不可用）：状态树里当前笔记的评论列表为空（页面可能仍在加载或已被风控拦截）；DOM 兜底也失败：%v", detailReadAttempts, domErr)
}

// DeleteMyCommentsInPlace 在一次导航里，边滚边删当前账号的全部评论。
// myID/myName 由上层 CheckLoginStatus 拿到后传入（本层不重复检查登录，省一次浏览器启动）。
func (f *CommentFeedAction) DeleteMyCommentsInPlace(ctx context.Context, feedID, xsecToken, myID, myName string, cfg InPlaceDeleteConfig) (*InPlaceDeleteResult, error) {
	cfg = cfg.normalize()

	// 批删全程开极速模式：压缩拟人延迟与曲线鼠标移动，但保留真实 CDP 鼠标事件
	// （页面 Vue 的删除逻辑只认 isTrusted 事件，纯 JS dispatchEvent 点不开菜单）。
	// 速度从 ~10s/条降到 ~1s/条，删除效果与真人点击一致。
	exitFast := humanize.EnterFastMode()
	defer exitFast()

	page := f.page.Context(ctx).Timeout(10 * time.Minute)
	url := makeFeedDetailURL(feedID, xsecToken)
	inplaceLog.Infof("开始单页面批删 feed=%s maxComments=%d maxRounds=%d", feedID, cfg.MaxComments, cfg.MaxScrollRounds)
	logrus.Infof("单页面批删：打开 %s (maxComments=%d, maxRounds=%d)", url, cfg.MaxComments, cfg.MaxScrollRounds)

	// 导航只做一次（旧的每条评论导航一次正是慢的根源）。
	// 用非 Must 的 Navigate：MustNavigate 失败是 panic，retry.Do 根本接不住，
	// 3 次重试形同虚设；并发时某个页签导航失败必须能被 catch 并重试/报错。
	if err := retry.Do(func() error {
		if err := page.Navigate(url); err != nil {
			return err
		}
		// 404 跳板页几秒后自动跳回首页，必须先于 waitFeedPageReady 识别，
		// 否则就只看得到首页壳，误报成"评论数据加载失败"。
		if err := checkPageAccessible(page); err != nil {
			return err
		}
		waitFeedPageReady(page)
		return nil
	}, retry.Attempts(3), retry.Delay(500*time.Millisecond), retry.MaxJitter(1000*time.Millisecond)); err != nil {
		return nil, fmt.Errorf("导航笔记详情页失败：%w", err)
	}
	humanize.Delay(ctx, humanize.AfterNavigate)

	res := &InPlaceDeleteResult{Items: []InPlaceDeleteItem{}}
	// 跨补跑的已删账本：这些 ID 上一次已删成功，本轮既不再删，终检也不把它们算成剩余。
	attempted, deletedIDs := seedDeletedIDs(cfg.AlreadyDeletedIDs) // 含本轮真正下手删过的 ID（成功/失败都不重试）
	if len(attempted) > 0 {
		inplaceLog.Infof("跳过 %d 条已删评论（补跑账本），不再重复删除", len(attempted))
	}
	maxSeenComments := 0 // 已加载评论数历史峰值（删掉评论会让它下降，故只记峰值）
	stagnantRounds := 0  // 评论数连续多少轮没超过峰值
	cleanStable := false // 是否出现过「评论数稳定 + 复核无剩余」的可信收尾点
	var loadErr error
	recoveries := 0 // 状态树中途消失时重新导航的次数（有上限，不能死循环）
	detailAction := NewFeedDetailAction(page)

	// 导航完成后先等评论数据就绪再进主循环。真实账号实测状态树约 1.4s 才出现，
	// 并发 5 路时更慢；DOM 已经渲染出评论时则无需再等状态树。
	if _, derr := detailAction.extractFeedDetail(page, feedID); derr != nil {
		if _, _, domErr := readCommentRefsFromDOM(ctx, page, myID, myName, attempted); domErr != nil {
			if _, derr = readFeedDetail(ctx, page, detailAction, feedID); derr != nil {
				inplaceLog.Warnf("进入主循环前评论数据未就绪 feed=%s: %v，尝试重新导航", feedID, derr)
				if rerr := recoverFeedPage(ctx, page, feedID, xsecToken); rerr != nil {
					return res, fmt.Errorf("笔记评论数据未就绪：%v；重新导航失败：%v", derr, rerr)
				}
				recoveries++
			}
		}
	}

	scrollToCommentsArea(page)
	humanize.Delay(ctx, humanize.BetweenScroll)

	for round := 1; round <= cfg.MaxScrollRounds; round++ {
		if err := ctx.Err(); err != nil {
			res.StopReason = "已取消：" + err.Error()
			break
		}
		res.Rounds = round

		// 2026-11-23 真实账号关键修复：先推进滚动，再展开楼中楼，最后读评论。
		// 旧代码把滚动放在循环末尾、停滞判定之后，形成死锁：
		//   评论数不增长 → 判停滞 → 终检只读首屏 → Remaining=0 → 收尾；
		//   而深处的评论根本还没滚进 DOM。必须每轮先滚、再读，评论数才会持续增长。
		// 滚轮在删过几条后鼠标落点变化会卡在半程（实测 scrollTop≈16702），
		// 因此每轮都用 forceScrollComments 直接推容器兜底（独立探针稳定推到 30853）。
		// 楼中楼必须用 JS 无脑展开：rod 的精确文案+视口+尺寸过滤在真实账号上点击
		// 成功率低，导致 scrollHeight 不够、滚到 206 条就"到底"，深处评论加载不出来
		// （独立探针无脑 click 全部 .show-more 才能撑到 233 条、露出自己的 10 条回复）。
		// 展开按钮是 Vue 的普通 click 处理，JS click 有效；删除菜单才必须 isTrusted 事件。
		expandedJS := expandVisibleRepliesJS(page)
		if expandedJS > 0 {
			logrus.Debugf("第%d轮 JS展开楼中楼 %d 处", round, expandedJS)
			time.Sleep(300 * time.Millisecond) // 等展开的楼中楼渲染进 DOM
		}
		if round > 1 {
			_, _, _ = humanScroll(ctx, page, cfg.ScrollSpeed, false, 1)
			forced := forceScrollComments(page, 800)
			logrus.Debugf("第%d轮 JS兜底滚动推动=%dpx", round, forced)
			time.Sleep(450 * time.Millisecond) // 等懒加载把下一批评论渲染进 DOM
		}

		// 从页面状态树 + DOM 取并集读评论。加载失败必须重试并最终报错，不能静默当成「没有我的评论」。
		refs, loaded, rerr := loadCommentRefs(ctx, page, detailAction, feedID, myID, myName, attempted)
		if rerr != nil && recoveries < maxFeedRecoveries {
			// 状态树中途消失：重新导航一次接着删，已删 ID 靠账本跳过，不会重复下手。
			inplaceLog.Warnf("第%d轮 读取评论失败，重新导航恢复 feed=%s: %v", round, feedID, rerr)
			if nerr := recoverFeedPage(ctx, page, feedID, xsecToken); nerr == nil {
				recoveries++
				scrollToCommentsArea(page)
				refs, loaded, rerr = loadCommentRefs(ctx, page, detailAction, feedID, myID, myName, attempted)
			} else {
				rerr = fmt.Errorf("%v；重新导航恢复失败：%v", rerr, nerr)
			}
		}
		if rerr != nil {
			loadErr = rerr
			res.StopReason = "评论数据读取失败：" + rerr.Error()
			inplaceLog.Warnf("第%d轮 读取评论失败 feed=%s: %v", round, feedID, rerr)
			break
		}
		// 首屏只有 10 条一级评论，滚动才灌入下一段。只有「评论数不再增长」才说明
		// 真的滚到底了；「首屏没命中自己的」绝不能作为收尾理由（v17 就是这样漏删第 11 条之后）。
		if loaded > maxSeenComments {
			maxSeenComments = loaded
			stagnantRounds = 0
		} else {
			stagnantRounds++
		}
		inplaceLog.Infof("第%d轮: 展开%d, 已加载评论%d条(峰值%d, 连续不增长%d轮), 命中自己%d条, 累计已删%d失败%d",
			round, expandedJS, loaded, maxSeenComments, stagnantRounds, len(refs), res.Deleted, res.Failed)

		deletedThisRound := 0
		for _, r := range refs {
			if len(res.Items) >= cfg.MaxComments {
				break
			}
			// 元素还没滚进 DOM 就不记 attempted——等下一轮滚到了再删，避免漏删。
			el := lookupComment(page, r.id, r.uid)
			if el == nil {
				continue
			}
			attempted[r.id] = true
			if err := el.ScrollIntoView(); err != nil {
				res.Items = append(res.Items, InPlaceDeleteItem{Round: round, ID: r.id, Content: r.content, UserID: r.uid, Nickname: r.nick, Reason: "评论无法滚入视口：" + err.Error()})
				res.Failed++
				continue
			}
			humanize.Delay(ctx, humanize.BetweenScroll)
			err := deleteCommentElement(ctx, page, el, r.id, r.uid)
			item := InPlaceDeleteItem{Round: round, ID: r.id, Content: r.content, UserID: r.uid, Nickname: r.nick, OK: err == nil}
			if err != nil {
				item.Reason = err.Error()
				res.Failed++
				inplaceLog.Warnf("第%d轮删除失败 %s: %s", round, r.id, item.Reason)
			} else {
				res.Deleted++
				deletedThisRound++
				deletedIDs[r.id] = true
				inplaceLog.Infof("第%d轮删除成功 %s: %s", round, r.id, r.content)
			}
			res.Items = append(res.Items, item)
			if err := ctx.Err(); err != nil {
				res.StopReason = "已取消：" + err.Error()
				break
			}
		}
		res.Found = res.Deleted + res.Failed

		if res.StopReason != "" {
			break
		}
		if len(res.Items) >= cfg.MaxComments {
			res.StopReason = fmt.Sprintf("达到最大删除数 %d", cfg.MaxComments)
			break
		}

		// 评论数连续 N 轮不再增长 ≠ 删完了。懒加载慢、并发抢资源、评论还没滚进 DOM，
		// 都会让这一轮看起来"到底了"。2026-11-22 用户裁定：没复核到「自己的评论归零」
		// 就不许收尾——复核还有剩余就重置停滞计数继续滚，别在这里提前结束。
		// 每轮都 checkEndContainer 会白吃 ~2s × 40 轮，只在准备收尾且已无剩余时查一次。
		if stagnantRounds >= cfg.MaxStagnantRounds {
			left, verr := verifyWithRecovery(ctx, page, detailAction, feedID, xsecToken, myID, myName, deletedIDs, &recoveries)
			if verr != nil {
				res.Done = false
				res.StopReason = "终检复核失败：" + verr.Error()
				inplaceLog.Warnf("第%d轮 复核失败 feed=%s: %v", round, feedID, verr)
				return res, fmt.Errorf("%s（已完成%d轮、已删除%d条，该篇未覆盖全部）", res.StopReason, res.Rounds, res.Deleted)
			}
			res.Remaining = left
			if left > 0 {
				cleanStable = false
				stagnantRounds = 0
				inplaceLog.Infof("第%d轮 复核仍有%d条自己的评论未删，继续滚动（不提前收尾）", round, left)
			} else {
				res.EndReached = checkEndContainer(page)
				cleanStable = true
				res.Done = res.Failed == 0
				if res.EndReached {
					res.StopReason = fmt.Sprintf("评论数连续%d轮不再增长、已到底且复核无剩余", cfg.MaxStagnantRounds)
				} else {
					res.StopReason = fmt.Sprintf("评论数连续%d轮不再增长且复核无剩余（未检测到 THE END 标记）", cfg.MaxStagnantRounds)
				}
				break
			}
		}

		humanize.Delay(ctx, humanize.BetweenScroll)
	}

	// 加载失败必须让上层看见：带上 res 返回，已删条数不丢，但注册表会标 ERR。
	if loadErr != nil {
		inplaceLog.Warnf("批删中止 feed=%s: %d轮后评论数据加载失败（已删%d条）: %v",
			feedID, res.Rounds, res.Deleted, loadErr)
		res.Done = false
		return res, fmt.Errorf("%v（已完成%d轮、已删除%d条，该篇未覆盖全部）", loadErr, res.Rounds, res.Deleted)
	}
	if res.StopReason == "" {
		// 循环是因轮次用尽而自然结束的（到底/取消/上限都会先设 StopReason 并 break），
		// 不能当成"删除完成"——没到底就还有未加载的评论。
		res.StopReason = "达到最大滚动轮次，可能还有未加载的评论（可调大轮次）"
	}

	// 统一终检：任何退出路径（到底 / 轮次用尽 / 删除数上限 / 滚动停滞 / 取消）
	// 都必须再验一次「自己的评论是否真的归零」。以前"没检测到 THE END"、
	// "达到最大轮次"、"删失败几条"全都 return res,nil，上层看到 err=nil 就当成功，
	// 表现就是「还有评论没删却结束了」。现在没验过一律带 error 返回。
	left, verr := verifyWithRecovery(ctx, page, detailAction, feedID, xsecToken, myID, myName, deletedIDs, &recoveries)
	if verr != nil {
		res.Done = false
		inplaceLog.Warnf("批删终检失败 feed=%s: %v", feedID, verr)
		return res, fmt.Errorf("终检复核失败：%v（已完成%d轮、已删除%d条，该篇未覆盖全部）", verr, res.Rounds, res.Deleted)
	}
	res.Remaining = left
	if left == 0 && res.Failed == 0 {
		// 轮次用尽的长笔记也会走到统一终检；复核亲自确认「自己的评论归零」
		// 就是可信收尾点，不该因为没在循环里撞到停滞分支而误报未删净。
		// 真正危险的是"没验就说完成"——这里已经验过了，且失败数为 0。
		cleanStable = true
	}
	if left > 0 || res.Failed > 0 || !cleanStable {
		res.Done = false
		inplaceLog.Warnf("批删未删净 feed=%s: 剩余%d 失败%d 到底=%v 原因=%s",
			feedID, left, res.Failed, res.EndReached, res.StopReason)
		return res, fmt.Errorf("该篇未删净：仍剩%d条自己的评论、删除失败%d条、已到底=%v（已完成%d轮、已删除%d条）；%s",
			left, res.Failed, res.EndReached, res.Rounds, res.Deleted, res.StopReason)
	}
	res.Done = true
	inplaceLog.Infof("批删结束 feed=%s: %d轮, 找到%d, 删除%d, 失败%d, 剩余%d, done=%v, 原因=%s",
		feedID, res.Rounds, res.Found, res.Deleted, res.Failed, res.Remaining, res.Done, res.StopReason)
	return res, nil
}
