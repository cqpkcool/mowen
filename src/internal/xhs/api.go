// Package xhs 是小红书自动化能力的工程内独立包（接口 / 实现 / 工厂三层）。
//
// 架构：
//   - api.go     本文件：Service 接口 + 对外类型别名，工具层只依赖这一层；
//   - factory.go 工厂：NewService() 按配置创建实现，进程内默认单例；
//   - impl.go    实现类：封装 core/service 的真实 rod 浏览器自动化；
//   - core/      内聚的底层业务包（xiaohongshu/browser/cookies/...），不对外暴露。
//
// 这样工具注册表、Function Graph、agentloop 只认 xhs.Service 接口，底层实现
// 可替换（真实现 / 测试桩），也不需要外部 MCP 进程或 HTTP 代理。
package xhs

import (
	"context"

	coresvc "github.com/mowen/mowen-go/src/internal/xhs/core/service"
	corexhs "github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
)

// Service 小红书自动化服务接口。所有方法语义与 core/service 一致：
// 登录态用 cookies 落盘复用；读工具只读，变更工具会写小红书账号。
type Service interface {
	DeleteCookies(ctx context.Context) error
	CheckLoginStatus(ctx context.Context) (*LoginStatusResponse, error)
	GetLoginQrcode(ctx context.Context) (*LoginQrcodeResponse, error)
	PublishContent(ctx context.Context, req *PublishRequest) (*PublishResponse, error)
	PublishVideo(ctx context.Context, req *PublishVideoRequest) (*PublishVideoResponse, error)
	ListFeeds(ctx context.Context) (*FeedsListResponse, error)
	SearchFeeds(ctx context.Context, keyword string, filters ...FilterOption) (*FeedsListResponse, error)
	GetFeedDetail(ctx context.Context, feedID, xsecToken string, loadAllComments bool) (*FeedDetailResponse, error)
	GetFeedDetailWithConfig(ctx context.Context, feedID, xsecToken string, loadAllComments bool, config CommentLoadConfig) (*FeedDetailResponse, error)
	UserProfile(ctx context.Context, userID, xsecToken, tab string) (*UserProfileResponse, error)
	PostCommentToFeed(ctx context.Context, feedID, xsecToken, content string) (*PostCommentResponse, error)
	LikeFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error)
	UnlikeFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error)
	FavoriteFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error)
	UnfavoriteFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error)
	ReplyCommentToFeed(ctx context.Context, feedID, xsecToken, commentID, userID, content string) (*ReplyCommentResponse, error)
	DeleteCommentFromFeed(ctx context.Context, feedID, xsecToken, commentID, userID string) (*ActionResult, error)
	// DeleteMyCommentsInOnePage 单页面顺序批删：整篇只开一个浏览器、导航一次，
	// 边滚加载评论边就地删除当前账号的评论。myID/myName 由上层登录检查后传入。
	DeleteMyCommentsInOnePage(ctx context.Context, feedID, xsecToken, myID, myName string, config corexhs.InPlaceDeleteConfig) (*corexhs.InPlaceDeleteResult, error)
	// DeleteMyCommentsAcrossFeeds 全量删除专用：一次开浏览器、N 个独立 page 并发逐篇批删。
	DeleteMyCommentsAcrossFeeds(ctx context.Context, feeds []FeedToClean, myID, myName string, config corexhs.InPlaceDeleteConfig) []OneFeedClean
	// DeleteMyCommentsLoop 单页面批删封装：先检查登录，再在单次导航里把当前账号的
	// 一级/二级评论边滚边删，直到评论区底部或达到滚动上限。
	DeleteMyCommentsLoop(ctx context.Context, feedID, xsecToken string, maxRounds int) (*DeleteMyCommentsResult, error)
	// DeleteMyCommentsEverywhere 零输入全量删除：自动从通知「评论和@」里聚合出
	// 我评论过的所有笔记（feed_id + xsec_token），逐篇调用边查边删。
	// 覆盖边界：只有"别人回复过我评论"的笔记才会产生通知，从未被回复的评论
	// 在网页端没有聚合入口，覆盖不到——这是小红书网页版的平台限制。
	DeleteMyCommentsEverywhere(ctx context.Context, maxFeeds, maxRoundsPerFeed, concurrency int) (*DeleteMyCommentsEverywhereResult, error)
	GetUnreadCount(ctx context.Context) (*corexhs.NotificationCount, error)
	ListNotifications(ctx context.Context, tab string, limit int) (*corexhs.NotificationList, error)
	LikeNotification(ctx context.Context, commentID string, unlike bool) (*corexhs.NotificationLikeResult, error)
	ReplyNotification(ctx context.Context, commentID, content string) (*corexhs.NotificationReplyResult, error)
	GetMyProfile(ctx context.Context, tab string) (*UserProfileResponse, error)
}

// ---- 对外类型别名：工具层不再 import core，只认这里的名字 ----
type (
	FeedToClean          = coresvc.FeedToClean
	OneFeedClean         = coresvc.OneFeedClean
	LoginStatusResponse  = coresvc.LoginStatusResponse
	LoginQrcodeResponse  = coresvc.LoginQrcodeResponse
	PublishRequest       = coresvc.PublishRequest
	PublishResponse      = coresvc.PublishResponse
	PublishVideoRequest  = coresvc.PublishVideoRequest
	PublishVideoResponse = coresvc.PublishVideoResponse
	FeedsListResponse    = coresvc.FeedsListResponse
	FeedDetailResponse   = coresvc.FeedDetailResponse
	UserProfileResponse  = coresvc.UserProfileResponse
	PostCommentResponse  = coresvc.PostCommentResponse
	ReplyCommentResponse = coresvc.ReplyCommentResponse
	ActionResult         = coresvc.ActionResult

	FilterOption      = corexhs.FilterOption
	CommentLoadConfig = corexhs.CommentLoadConfig

	NotificationCount       = corexhs.NotificationCount
	NotificationList        = corexhs.NotificationList
	NotificationLikeResult  = corexhs.NotificationLikeResult
	NotificationReplyResult = corexhs.NotificationReplyResult
)

// DeleteMyCommentsEverywhereResult 零输入全量删除的汇总 + 逐篇明细。
// Caption 给前端结果区一句话摘要；Feeds 逐篇列出笔记与删除结果；
// SkippedFeeds 记下没拿到令牌、无法处理的笔记，避免静默漏项。
type DeleteMyCommentsEverywhereResult struct {
	Caption         string                           `json:"caption,omitempty"`
	Username        string                           `json:"username,omitempty"`
	Concurrency     int                              `json:"concurrency"`
	NotifScanned    int                              `json:"notif_scanned"`
	FeedsFound      int                              `json:"feeds_found"`
	FeedsDone       int                              `json:"feeds_done"`
	FeedsUnfinished int                              `json:"feeds_unfinished"` // 未完成（含超时/加载失败/终检有剩余）的篇数
	Found           int                              `json:"found"`
	Deleted         int                              `json:"deleted"`
	Failed          int                              `json:"failed"`
	Remaining       int                              `json:"remaining"` // 终检复核后仍属于当前账号、未删掉的评论数
	Feeds           []DeleteMyCommentsEverywhereFeed `json:"feeds"`
	SkippedFeeds    []string                         `json:"skipped_feeds,omitempty"`
	StopReason      string                           `json:"stop_reason,omitempty"`
	LimitNote       string                           `json:"limit_note,omitempty"`
}

// DeleteMyCommentsEverywhereFeed 单篇笔记的全量删除结果。
type DeleteMyCommentsEverywhereFeed struct {
	FeedID    string `json:"feed_id"`
	FeedTitle string `json:"feed_title,omitempty"`
	Deleted   int    `json:"deleted"`
	Found     int    `json:"found"`
	Failed    int    `json:"failed"`
	Remaining int    `json:"remaining"` // 该篇终检后仍剩几条自己的评论
	OK        bool   `json:"ok"`        // 仅当终检判定 truly 删净才算 true
	Reason    string `json:"reason,omitempty"`
}

// DeleteMyCommentsItem 循环删除里逐条评论的结果，直接给 Function Graph 结果区渲染成表格。
type DeleteMyCommentsItem struct {
	Round    int    `json:"round"`
	ID       string `json:"id"`
	Content  string `json:"content"`
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname,omitempty"`
	OK       bool   `json:"ok"`
	Reason   string `json:"reason,omitempty"`
}

// DeleteMyCommentsResult 循环删除的汇总 + 逐条明细。
// Caption 给前端结果区一句话摘要（结构化渲染优先用表头展示这一句）。
type DeleteMyCommentsResult struct {
	Caption    string                 `json:"caption,omitempty"`
	FeedID     string                 `json:"feed_id"`
	UserID     string                 `json:"user_id,omitempty"`
	Username   string                 `json:"username,omitempty"`
	Rounds     int                    `json:"rounds"`
	Found      int                    `json:"found"`
	Deleted    int                    `json:"deleted"`
	Failed     int                    `json:"failed"`
	Remaining  int                    `json:"remaining"`
	Done       bool                   `json:"done"`
	StopReason string                 `json:"stop_reason,omitempty"`
	Items      []DeleteMyCommentsItem `json:"items"`
}
