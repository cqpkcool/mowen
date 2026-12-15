package xhs

// 零输入「删除登录账号所有评论」。
//
// 小红书网页端没有「我发过的所有评论」聚合页（实测：通知只有评论和@/赞和收藏/新增关注，
// 个人主页只有笔记/收藏/点赞）。可行路径是从通知「评论和@」里的「回复了你的评论」
// 反推出「我评论过的笔记」——每条通知都带 feed_id + feed_xsec_token。聚合去重后
// 一次开浏览器、多个独立 page 并发批删该账号在这些笔记下的全部评论。
//
// 覆盖边界（必须如实告诉用户）：只有别人回复过、或我回复过别人而产生的通知里才带
// feed_id；从未产生通知的评论在网页端无从枚举，覆盖不到。这是平台限制，不是实现偷懒。
// 提速：账号登录态只在开头查一次；批删期间开 humanize 极速模式压缩拟人延迟；
// concurrency 个独立 page 并发（默认 5，节点属性可配 1~10），concurrency=1 退回纯顺序。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	coresvc "github.com/mowen/mowen-go/src/internal/xhs/core/service"
	corexhs "github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
)

const (
	everywhereDefaultMaxFeeds = 50
	everywhereMaxFeedsCap     = 200
	everywhereNotifLimit      = 100
	// 并发上下限只有一处真相：core/service 的导出常量（工具层、节点模板都跟着它）。
	// 这里留别名只是为了在回显前把越界值夹一次，别再写死数字，否则默认路数会漂移。
	everywhereDefaultConcurrency = coresvc.DefaultDeleteConcurrency
	everywhereConcurrencyCap     = coresvc.MaxDeleteConcurrency
	everywhereMaxRetry           = 1 // 未删净的篇最多补跑一次，避免无限重开浏览器
	everywhereRetryConcurrency   = 3 // 补跑降并发，别再因抢资源超时
)

var everywhereLog = common.LogOf("xhs-everywhere-del")

// feedRef 一篇"我评论过的笔记"及其打开所需的令牌。
type feedRef struct{ id, token, title string }

// collectMyCommentedFeeds 从通知列表反推"我评论过的笔记"：按 feed_id 去重，
// 没令牌的记进 skipped（打开笔记详情必须有 xsec_token），别静默漏。纯函数，可单测。
func collectMyCommentedFeeds(items []corexhs.NotificationItem) (refs []feedRef, skipped []string) {
	seen := map[string]bool{}
	skipped = []string{}
	for _, it := range items {
		fid := strings.TrimSpace(it.FeedID)
		if fid == "" || seen[fid] {
			continue
		}
		tok := strings.TrimSpace(it.FeedXsecToken)
		if tok == "" {
			label := fid
			if it.FeedTitle != "" {
				label = it.FeedTitle + "(" + fid + ")"
			}
			skipped = append(skipped, label+"：通知里没有 xsec_token")
			continue
		}
		seen[fid] = true
		refs = append(refs, feedRef{id: fid, token: tok, title: it.FeedTitle})
	}
	return refs, skipped
}

// cleanFeedOK 判定单篇是否真的「删完了」：没有 error、有终检结果、Done、
// 复核剩余 0、零删除失败。旧版只看 Deleted>0，删到一条就把其它篇的超时、
// 加载失败、漏删全掩盖成绿色成功——用户看到的「没删完就结束了」正是这里。
func cleanFeedOK(one OneFeedClean) bool {
	return one.Err == nil && one.Result != nil && one.Result.Done &&
		one.Result.Remaining == 0 && one.Result.Failed == 0
}

// unfinishedCleanIndexes 找出需要补跑的篇（只按完成态判定，零结果的超时篇也算）。
func unfinishedCleanIndexes(batch []OneFeedClean) []int {
	out := []int{}
	for i, one := range batch {
		if errors.Is(one.Err, corexhs.ErrFeedGone) {
			continue // 笔记 404 已删，补跑一百次也不会有评论可删
		}
		if !cleanFeedOK(one) {
			out = append(out, i)
		}
	}
	return out
}

// deletedIDsFromClean 从单篇明细里抽出「已确认删除成功」的评论 ID（按 ID 去重）。
// 补跑必须把它交给下一轮：状态树不保证同步移除已删评论，不带账本就会对同一条
// 评论重复下手，而且终检会把首次已删的陈旧条目误判成「仍剩 N 条」，永远报未删净。
func deletedIDsFromClean(one OneFeedClean) []string {
	if one.Result == nil {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, it := range one.Result.Items {
		id := strings.TrimSpace(it.ID)
		if !it.OK || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// retryFeedsFor 给未删净的篇构造补跑目标，逐篇带上首次已删的 ID 账本。
// 纯函数：围栏测试可以钉住「补跑不许丢账本」。
func retryFeedsFor(batch []OneFeedClean, todo []int, base []FeedToClean) []FeedToClean {
	out := make([]FeedToClean, 0, len(todo))
	for _, i := range todo {
		if i < 0 || i >= len(base) || i >= len(batch) {
			continue
		}
		out = append(out, FeedToClean{
			FeedID:            base[i].FeedID,
			XsecToken:         base[i].XsecToken,
			AlreadyDeletedIDs: deletedIDsFromClean(batch[i]),
		})
	}
	return out
}

// dedupDeleteItems 合并两轮逐条明细，按评论 ID 去重：同一条评论只保留一条记录。
// 成功优先——首次删成功就不该被补跑里同 ID 的失败记录盖掉；首次失败、补跑救回来的
// 则换成成功那条。没有 ID 的条目用「轮次+内容」兜底，仍不会被误合成一条。
func dedupDeleteItems(first, again []corexhs.InPlaceDeleteItem) []corexhs.InPlaceDeleteItem {
	byKey := map[string]corexhs.InPlaceDeleteItem{}
	order := []string{}
	add := func(it corexhs.InPlaceDeleteItem) {
		key := strings.TrimSpace(it.ID)
		if key == "" {
			key = fmt.Sprintf("\x00no-id:%d:%s", it.Round, it.Content)
		}
		old, exists := byKey[key]
		if !exists {
			order = append(order, key)
			byKey[key] = it
			return
		}
		if !old.OK && it.OK {
			byKey[key] = it
		}
	}
	for _, it := range first {
		add(it)
	}
	for _, it := range again {
		add(it)
	}
	out := make([]corexhs.InPlaceDeleteItem, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

// mergeCleanAttempts 把补跑结果并回首次结果：明细按评论 ID 去重后重算删除/失败数，
// 绝不把两轮的 Deleted 直接相加（同一条评论被删两次会被算成 2 条）。
// 完成态 / 终检剩余 / 到底状态 / 停止原因一律以补跑为准，
// 绝不拿首次那个半截结论当最终结论。
func mergeCleanAttempts(first, again OneFeedClean) OneFeedClean {
	out := first
	if again.Result == nil {
		out.Err = again.Err
		return out
	}
	if first.Result == nil {
		out.Result = again.Result
		out.Err = again.Err
		return out
	}
	merged := *again.Result
	items := dedupDeleteItems(first.Result.Items, again.Result.Items)
	merged.Items = items
	merged.Deleted, merged.Failed = 0, 0
	for _, it := range items {
		if it.OK {
			merged.Deleted++
		} else {
			merged.Failed++
		}
	}
	merged.Found = len(items)
	merged.Rounds = first.Result.Rounds + again.Result.Rounds
	out.Result = &merged
	out.Err = again.Err
	return out
}

// DeleteMyCommentsEverywhere 见文件头说明。用户零输入，只需要处于登录态。
func (s *rodService) DeleteMyCommentsEverywhere(ctx context.Context, maxFeeds, maxRoundsPerFeed, concurrency int) (*DeleteMyCommentsEverywhereResult, error) {
	if maxFeeds <= 0 {
		maxFeeds = everywhereDefaultMaxFeeds
	}
	if maxFeeds > everywhereMaxFeedsCap {
		maxFeeds = everywhereMaxFeedsCap
	}
	if concurrency <= 0 {
		concurrency = everywhereDefaultConcurrency
	}
	if concurrency > everywhereConcurrencyCap {
		concurrency = everywhereConcurrencyCap
	}

	// 1. 确认登录态，拿到账号标识（结果里回显，让用户确认删的是哪个号）
	status, err := s.CheckLoginStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("检查登录状态失败：%w", err)
	}
	if status == nil || !status.IsLoggedIn {
		return nil, fmt.Errorf("小红书未登录，请先跑「扫码登录小红书并验证」模板")
	}

	myID := strings.TrimSpace(status.UserID)
	myName := strings.TrimSpace(status.Username)
	res := &DeleteMyCommentsEverywhereResult{
		Username:     myName,
		Concurrency:  concurrency,
		Feeds:        []DeleteMyCommentsEverywhereFeed{},
		SkippedFeeds: []string{},
		LimitNote: "小红书网页端没有「我的评论」全量列表；本工具从通知「评论和@」里反推我评论过的笔记。" +
			"只有被回复过的评论才会产生通知，从未出现在通知里的评论网页端无法枚举，删除覆盖不到。",
	}

	// 2. 拉「评论和@」通知，聚合我评论过的笔记（按 feed_id 去重）
	notifs, err := s.ListNotifications(ctx, string(corexhs.TabMentions), everywhereNotifLimit)
	if err != nil {
		return nil, fmt.Errorf("读取通知「评论和@」失败：%w", err)
	}
	if notifs == nil {
		return nil, fmt.Errorf("通知「评论和@」返回空结果")
	}
	res.NotifScanned = len(notifs.Items)

	refs, skipped := collectMyCommentedFeeds(notifs.Items)
	res.SkippedFeeds = skipped
	res.FeedsFound = len(refs)
	if len(refs) == 0 {
		res.StopReason = "通知「评论和@」里没有拿到任何带令牌的笔记，无从反推我评论过的笔记"
		res.Caption = fmt.Sprintf("扫描 %d 条通知，未找到可处理的笔记", res.NotifScanned)
		return res, fmt.Errorf("%s；%s", res.Caption, res.StopReason)
	}
	if len(refs) > maxFeeds {
		refs = refs[:maxFeeds]
		res.StopReason = fmt.Sprintf("我评论过的笔记超过 %d 篇，本次只处理前 %d 篇（可调大 max_feeds）", maxFeeds, maxFeeds)
	}

	// 3. 一次开浏览器、N 个独立 page 并发批删（只删当前登录账号自己的评论）。
	//    旧实现逐篇 newBrowser ~6s，单 page 顺序又只能一篇篇等；现在墙钟时间约降到 1/N。
	//    账号开头查过一次，逐篇不再重复 CheckLoginStatus。
	toClean := make([]FeedToClean, 0, len(refs))
	for _, r := range refs {
		toClean = append(toClean, FeedToClean{FeedID: r.id, XsecToken: r.token})
	}
	cfg := corexhs.InPlaceDeleteConfig{
		MaxScrollRounds:   maxRoundsPerFeed * inPlaceScrollsPerRound,
		ScrollSpeed:       "fast",
		MaxStagnantRounds: 3, // 评论数连续 3 轮不再增长才收尾，覆盖首屏 10 条之后
		Concurrency:       concurrency,
	}
	batch := s.DeleteMyCommentsAcrossFeeds(ctx, toClean, myID, myName, cfg)
	// 未删净的篇自动补跑：超时被强杀、状态树加载失败、终检仍有剩余，都值得用全新
	// 浏览器重来一遍。重跑会重建 attempted，单篇里「试过就不重试」的失败条目因此
	// 也有第二次机会；但「已删成功」的 ID 通过账本带过来预置进 attempted，绝不会对
	// 同一条评论重复下手。单篇内部仍不重试，不会死循环。全删净时这里零额外开销。
	for round := 1; round <= everywhereMaxRetry; round++ {
		todo := unfinishedCleanIndexes(batch)
		if len(todo) == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			everywhereLog.Warnf("取消补跑：%v", err)
			break
		}
		// 关键点：补跑目标必须带上「首次已删成功的评论 ID」，否则重开页面后
		// 状态树里残留的同一条评论会被再删一次，终检还会把它误报成剩余。
		againFeeds := retryFeedsFor(batch, todo, toClean)
		if len(againFeeds) != len(todo) {
			everywhereLog.Warnf("补跑目标构造失败：期望%d实际%d，保留首次结果", len(todo), len(againFeeds))
			break
		}
		carried := 0
		for _, f := range againFeeds {
			carried += len(f.AlreadyDeletedIDs)
		}
		retryCfg := cfg
		if retryCfg.Concurrency <= 0 || retryCfg.Concurrency > everywhereRetryConcurrency {
			retryCfg.Concurrency = everywhereRetryConcurrency
		}
		everywhereLog.Infof("补跑第%d轮：%d篇未删净（并发%d路），携带%d条已删评论ID账本避免重复删",
			round, len(todo), retryCfg.Concurrency, carried)
		redo := s.DeleteMyCommentsAcrossFeeds(ctx, againFeeds, myID, myName, retryCfg)
		if len(redo) != len(todo) {
			everywhereLog.Warnf("补跑结果条数不匹配：期望%d实际%d，保留首次结果", len(todo), len(redo))
			break
		}
		for k, i := range todo {
			batch[i] = mergeCleanAttempts(batch[i], redo[k])
		}
	}
	// 全局账本：同一条评论 ID 只能在总数里算一次删除。不同笔记理论上不会共享评论 ID，
	// 但补跑合并、通知反推出重复笔记时仍可能撞上；宁可少报一条虚高的数字，
	// 也不能让用户看到「删了 2 条」其实只有 1 条。
	globalDeleted := map[string]bool{}
	for i, one := range batch {
		r := refs[i]
		fr := DeleteMyCommentsEverywhereFeed{FeedID: r.id, FeedTitle: r.title}
		// 即使这一篇最终以 error 收尾（例如没滚到底），已经删掉的条数也必须如实计入，
		// 不能因为 derr != nil 就把 one 丢掉——否则"删了 2 条"只显示 1 条。
		if one.Result != nil {
			fr.Found = one.Result.Found
			fr.Deleted = one.Result.Deleted
			fr.Failed = one.Result.Failed
			fr.Remaining = one.Result.Remaining
			for _, it := range one.Result.Items {
				id := strings.TrimSpace(it.ID)
				if !it.OK || id == "" {
					continue
				}
				if globalDeleted[id] {
					fr.Deleted--
					everywhereLog.Warnf("评论 %s 已在别的篇/补跑里计入删除，此处不再重复计数（feed=%s）", id, r.id)
					continue
				}
				globalDeleted[id] = true
			}
			if fr.Deleted < 0 {
				fr.Deleted = 0
			}
			res.Found += one.Result.Found
			res.Deleted += fr.Deleted
			res.Failed += one.Result.Failed
			res.Remaining += one.Result.Remaining
		}
		if errors.Is(one.Err, corexhs.ErrRateLimited) {
			res.StopReason = "账号被小红书风控限流（300013），请稍后再试并把 concurrency 调到 1~3"
		}
		feedGone := errors.Is(one.Err, corexhs.ErrFeedGone)
		label := r.id
		if r.title != "" {
			label = r.title + "(" + r.id + ")"
		}
		if feedGone {
			// 笔记 404：站点上已经不存在，根本没有评论可删。如实记进跳过清单，
			// 不能当"没删净"让整批报错，也不能假装这篇删净了。
			fr.OK = true
			fr.Reason = one.Err.Error()
			res.SkippedFeeds = append(res.SkippedFeeds, label+"："+one.Err.Error())
		} else {
			fr.OK = cleanFeedOK(one)
		}
		if fr.OK && !feedGone {
			res.FeedsDone++
		}
		if !fr.OK {
			var why []string
			if one.Err != nil {
				why = append(why, one.Err.Error())
			}
			if one.Result != nil {
				why = append(why, fmt.Sprintf("终检 done=%v 剩余%d条 失败%d条：%s",
					one.Result.Done, one.Result.Remaining, one.Result.Failed, one.Result.StopReason))
			} else {
				why = append(why, "该篇没有返回任何结果（超时被强杀或导航失败）")
			}
			fr.Reason = strings.Join(why, "；")
			if one.Result == nil {
				res.Failed++
			}
			res.FeedsUnfinished++
		}
		res.Feeds = append(res.Feeds, fr)
		if err := ctx.Err(); err != nil {
			res.StopReason = "已取消：" + err.Error()
			break
		}
	}

	partial := 0
	for _, f := range res.Feeds {
		if !f.OK && f.Deleted > 0 {
			partial++
		}
	}
	res.Caption = fmt.Sprintf("扫描 %d 条通知，锁定 %d 篇我评论过的笔记，本次并发处理 %d 篇（%d 路），删净 %d 篇，部分处理 %d 篇，未删完 %d 篇，跳过不可访问 %d 篇；"+
		"共找到 %d 条自己的评论，删除 %d 条，失败 %d 条，仍剩 %d 条未删",
		res.NotifScanned, res.FeedsFound, len(res.Feeds), res.Concurrency, res.FeedsDone, partial, res.FeedsUnfinished,
		len(res.SkippedFeeds), res.Found, res.Deleted, res.Failed, res.Remaining)
	// 只要有一篇没删净就必须报错，绝不能用「总共删到了几条」把 ERR 吞成 OK。
	// 这正是 2026-11-22 用户「没有删完怎么就结束了」的直接修复点。
	if res.FeedsUnfinished > 0 || res.Remaining > 0 || res.Failed > 0 {
		// 失败必须逐篇可见，不能只给一句"失败 3 条"让用户猜为什么。
		var details []string
		for _, f := range res.Feeds {
			if f.OK || strings.TrimSpace(f.Reason) == "" {
				continue
			}
			label := f.FeedID
			if f.FeedTitle != "" {
				label = f.FeedTitle + "(" + f.FeedID + ")"
			}
			details = append(details, label+"："+f.Reason)
			if len(details) >= 5 {
				break
			}
		}
		extra := ""
		if res.FeedsUnfinished > len(details) {
			extra = fmt.Sprintf("；另有 %d 篇未逐一列出", res.FeedsUnfinished-len(details))
		}
		return res, fmt.Errorf("未删净：%d 篇笔记仍有 %d 条自己的评论未删除（已自动补跑 %d 轮）。%s；%s%s%s",
			res.FeedsUnfinished, res.Remaining, everywhereMaxRetry, res.Caption, res.StopReason, res.LimitNote,
			func() string {
				if len(details) == 0 {
					return ""
				}
				return "；失败明细 → " + strings.Join(details, "；") + extra
			}())
	}
	return res, nil
}
