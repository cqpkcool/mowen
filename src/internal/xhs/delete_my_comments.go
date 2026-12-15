package xhs

// 循环删除某篇笔记下「自己的」所有评论：边查边删。
// 放在 xhs 独立包的实现层，工具层只认 Service 接口，不碰 core/rod 细节。

import (
	"context"
	"fmt"
	"strings"

	corexhs "github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
)

const (
	myCommentsDefaultMaxRounds = 8
	myCommentsMaxRoundsCap     = 20
	// 单页面批删里，1 个"轮"映射成 5 次滚动（旧的"轮"是整篇重新加载，代价完全不同）。
	inPlaceScrollsPerRound = 5
)

// DeleteMyCommentsLoop 每轮重新拉评论 → 筛出当前账号的一级/二级评论 → 逐条删除；
// 下一轮再查，直到没有待删评论、达到轮次上限，或某一轮一条都没删成功（防死循环）。
// 单篇调用入口：先查一次登录态（开一次浏览器 ~5s），再做批删。
// 全量路径请用 deleteMyCommentsLoopAs 传入已查到的账号，避免每篇重复查登录。
func (s *rodService) DeleteMyCommentsLoop(ctx context.Context, feedID, xsecToken string, maxRounds int) (*DeleteMyCommentsResult, error) {
	// 单篇调用入口：先查一次登录态（开一次浏览器 ~5s），再做批删。
	// 全量路径请直接调 deleteMyCommentsLoopAs 传入已查到的账号，省掉每篇重复查登录。
	status, err := s.CheckLoginStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("检查登录状态失败：%w", err)
	}
	if status == nil || !status.IsLoggedIn {
		return nil, fmt.Errorf("小红书未登录，请先跑「扫码登录小红书并验证」模板")
	}
	return s.deleteMyCommentsLoopAs(ctx, feedID, xsecToken, maxRounds,
		strings.TrimSpace(status.UserID), strings.TrimSpace(status.Username))
}

// deleteMyCommentsLoopAs 是批删的实际实现，账号由调用方传入（已查过登录态）。
// 全量删除用它跳过每篇重复 CheckLoginStatus——那会为每篇多开一次浏览器（~5s）。
// feed_id/xsec_token 的占位符与空值校验在这里统一做，单篇与全量路径一致。
func (s *rodService) deleteMyCommentsLoopAs(ctx context.Context, feedID, xsecToken string, maxRounds int, myID, myName string) (*DeleteMyCommentsResult, error) {
	feedID = strings.TrimSpace(feedID)
	xsecToken = strings.TrimSpace(xsecToken)
	if feedID == "" {
		return nil, fmt.Errorf("缺少 feed_id：请填从搜索结果复制的笔记 ID")
	}
	// 模板里这两个参数是字面占位符，用户直接点运行就会带假值去查评论 →
	// 查询失败 → 以前又被吞成"没发现自己的评论"，表现为"一条没删也没提示"。
	// 这里显式拦下并给出可操作的提示，绝不带着占位符往下跑。
	if isPlaceholderArg(feedID) {
		return nil, fmt.Errorf("feed_id 还是模板占位符（%q）：请从搜索结果复制真实笔记 ID 替换后再运行", feedID)
	}
	if isPlaceholderArg(xsecToken) {
		return nil, fmt.Errorf("xsec_token 还是模板占位符（%q）：请从搜索结果复制真实令牌替换后再运行（在节点参数里改，不是在入口框）", xsecToken)
	}
	if maxRounds <= 0 {
		maxRounds = myCommentsDefaultMaxRounds
	}
	if maxRounds > myCommentsMaxRoundsCap {
		maxRounds = myCommentsMaxRoundsCap
	}
	if myID == "" && myName == "" {
		return nil, fmt.Errorf("已登录但拿不到当前账号 ID/昵称，无法判断哪些评论是自己的")
	}

	// 单页面顺序批删：整篇笔记只开一个浏览器、导航一次，边滚边删。
	// 旧的"多轮 + 每轮全量重载 + 逐条重开浏览器导航"是巨慢的根源，已整体替换。
	inPlace, err := s.DeleteMyCommentsInOnePage(ctx, feedID, xsecToken, myID, myName,
		corexhs.InPlaceDeleteConfig{
			MaxScrollRounds: maxRounds * inPlaceScrollsPerRound,
			ScrollSpeed:     "fast",
		})
	// 加载失败时批删会「带结果 + 带 error」一起返回：已删条数不能丢，
	// 但错误必须透传到前端 ERR。只有结果彻底为空才直接失败退出。
	if inPlace == nil {
		if err != nil {
			return nil, fmt.Errorf("单页面批删评论失败：%w", err)
		}
		return nil, fmt.Errorf("单页面批删评论失败：返回结果为空")
	}

	res := &DeleteMyCommentsResult{
		FeedID: feedID, UserID: myID, Username: myName,
		Rounds:     inPlace.Rounds,
		Found:      inPlace.Found,
		Deleted:    inPlace.Deleted,
		Failed:     inPlace.Failed,
		Remaining:  inPlace.Remaining, // 终检实测剩余（含删除失败、未滚到、收尾前新加载的），不再拿 Found 做减法
		Done:       inPlace.Done,
		StopReason: inPlace.StopReason,
		Items:      []DeleteMyCommentsItem{},
	}
	if res.Remaining < 0 {
		res.Remaining = 0
	}
	for _, it := range inPlace.Items {
		res.Items = append(res.Items, DeleteMyCommentsItem{
			Round: it.Round, ID: it.ID, Content: it.Content, UserID: it.UserID, Nickname: it.Nickname,
			OK: it.OK, Reason: it.Reason,
		})
	}
	res.Caption = fmt.Sprintf("单页面批删 %d 批，找到 %d 条，删除 %d 条，失败 %d 条，未删 %d 条",
		res.Rounds, res.Found, res.Deleted, res.Failed, res.Remaining)

	// 关键：失败绝不能再吞成成功。只要没删干净就返回 error，
	// 让注册表 Ok=false、前端显示 ERR；汇总与逐条失败原因都写进 error 文案。
	if deleteRunFailed(res) {
		return res, fmt.Errorf("%s；%s。%s", res.Caption, res.StopReason, deleteFailureDetail(res))
	}
	if err != nil {
		return res, fmt.Errorf("%s；单页面批删未完整覆盖：%w", res.Caption, err)
	}
	return res, nil
}

// deleteRunFailed 判定这轮删除是否算"没成功"：一条没删、有删失败的、
// 仍有剩余、或没走到完成态，都算失败，必须让调用方看见。
func deleteRunFailed(res *DeleteMyCommentsResult) bool {
	if res == nil {
		return true
	}
	return res.Deleted == 0 || res.Failed > 0 || res.Remaining > 0 || !res.Done
}

// deleteFailureDetail 把逐条失败原因拼进错误文案（含轮次与评论摘要），
// 让用户即使只看一行 ERR 也知道每条为什么没删掉。
func deleteFailureDetail(res *DeleteMyCommentsResult) string {
	if res == nil {
		return ""
	}
	var bad []string
	for _, it := range res.Items {
		if it.OK {
			continue
		}
		content := strings.TrimSpace(it.Content)
		if len([]rune(content)) > 20 {
			content = string([]rune(content)[:20]) + "…"
		}
		if content == "" {
			content = it.ID
		}
		bad = append(bad, fmt.Sprintf("第%d轮「%s」：%s", it.Round, content, it.Reason))
	}
	if len(bad) == 0 {
		return ""
	}
	return "失败明细 → " + strings.Join(bad, "；")
}

// isPlaceholderArg 识别 Function Graph 模板里的字面占位符参数。
// 真 feed_id 是 24 位十六进制，真 xsec_token 是一串无中文的令牌；
// 占位符含明显的中文提示词，直接拦下并提示去节点参数里替换。
func isPlaceholderArg(v string) bool {
	if v == "" {
		return false
	}
	for _, kw := range []string{
		"从搜索结果复制", "填笔记", "填要删除", "复制", "替换", "输入", "xxx", "XXX", "your_",
	} {
		if strings.Contains(v, kw) {
			return true
		}
	}
	// 含中文字符的一律视为占位符（真 ID / token 不含中文）。
	for _, r := range v {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// collectMyComments 递归收集一级评论与楼中楼；attempted 里的评论已在前面的轮次删过/试过。
func collectMyComments(list []corexhs.Comment, myID, myName string, attempted, seen map[string]bool, out *[]corexhs.Comment) {
	for _, c := range list {
		if c.ID != "" && !attempted[c.ID] && !seen[c.ID] && isMyComment(c, myID, myName) {
			seen[c.ID] = true
			*out = append(*out, c)
		}
		collectMyComments(c.SubComments, myID, myName, attempted, seen, out)
	}
}

func isMyComment(c corexhs.Comment, myID, myName string) bool {
	uid := strings.TrimSpace(c.UserInfo.UserID)
	if myID != "" && uid != "" && strings.EqualFold(uid, myID) {
		return true
	}
	if myName != "" && c.UserInfo.Nickname == myName {
		return true
	}
	return c.UserInfo.NickName != "" && myName != "" && c.UserInfo.NickName == myName
}
