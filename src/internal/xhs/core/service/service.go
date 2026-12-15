package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/xhs/core/browser"
	"github.com/mowen/mowen-go/src/internal/xhs/core/configs"
	"github.com/mowen/mowen-go/src/internal/xhs/core/cookies"
	"github.com/mowen/mowen-go/src/internal/xhs/core/pkg/downloader"
	"github.com/mowen/mowen-go/src/internal/xhs/core/pkg/xhsutil"
	"github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
	"github.com/sirupsen/logrus"
	"github.com/xpzouying/headless_browser"
)

// XiaohongshuService 小红书业务服务
type XiaohongshuService struct {
	logins loginSessions
}

// NewXiaohongshuService 创建小红书服务实例
func NewXiaohongshuService() *XiaohongshuService {
	return &XiaohongshuService{}
}

// PublishRequest 发布请求
type PublishRequest struct {
	Title      string   `json:"title" binding:"required"`
	Content    string   `json:"content" binding:"required"`
	Images     []string `json:"images" binding:"required,min=1"`
	Tags       []string `json:"tags,omitempty"`
	AtUsers    []string `json:"at_users,omitempty"`    // 需要 @ 的用户昵称列表
	ScheduleAt string   `json:"schedule_at,omitempty"` // 定时发布时间，ISO8601格式，为空则立即发布
	IsOriginal bool     `json:"is_original,omitempty"` // 是否声明原创
	Visibility string   `json:"visibility,omitempty"`  // 可见范围: "公开可见"(默认), "仅自己可见", "仅互关好友可见"
	Products   []string `json:"products,omitempty"`    // 商品关键词列表，用于绑定带货商品
}

// LoginStatusResponse 登录状态响应
type LoginStatusResponse struct {
	IsLoggedIn bool   `json:"is_logged_in"`
	Username   string `json:"username,omitempty"` // 当前登录账号的昵称
	UserID     string `json:"user_id,omitempty"`  // 用户唯一标识（个人主页 URL 中的 ID）
}

// LoginQrcodeResponse 登录扫码二维码
type LoginQrcodeResponse struct {
	Timeout    string `json:"timeout"`
	IsLoggedIn bool   `json:"is_logged_in"`
	Img        string `json:"img,omitempty"`
}

// PublishResponse 发布响应
type PublishResponse struct {
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Images  int      `json:"images"`
	AtUsers []string `json:"at_users,omitempty"`
	Status  string   `json:"status"`
}

// PublishVideoRequest 发布视频请求（仅支持本地单个视频文件）
type PublishVideoRequest struct {
	Title      string   `json:"title" binding:"required"`
	Content    string   `json:"content" binding:"required"`
	Video      string   `json:"video" binding:"required"`
	Tags       []string `json:"tags,omitempty"`
	ScheduleAt string   `json:"schedule_at,omitempty"` // 定时发布时间，ISO8601格式，为空则立即发布
	IsOriginal bool     `json:"is_original,omitempty"` // 是否声明原创
	Visibility string   `json:"visibility,omitempty"`  // 可见范围: "公开可见"(默认), "仅自己可见", "仅互关好友可见"
	Products   []string `json:"products,omitempty"`    // 商品关键词列表，用于绑定带货商品
}

// PublishVideoResponse 发布视频响应
type PublishVideoResponse struct {
	Title   string `json:"title"`
	Content string `json:"content"`
	Video   string `json:"video"`
	Status  string `json:"status"`
}

// FeedsListResponse Feeds列表响应
type FeedsListResponse struct {
	Feeds []xiaohongshu.Feed `json:"feeds"`
	Count int                `json:"count"`
}

// UserProfileResponse 用户主页响应
type UserProfileResponse struct {
	UserBasicInfo xiaohongshu.UserBasicInfo      `json:"userBasicInfo"`
	Interactions  []xiaohongshu.UserInteractions `json:"interactions"`
	Feeds         []xiaohongshu.Feed             `json:"feeds"`
}

// DeleteCookies 删除 cookies 文件，用于登录重置
func (s *XiaohongshuService) DeleteCookies(ctx context.Context) error {
	cookiePath := cookies.GetCookiesFilePath()
	cookieLoader := cookies.NewLoadCookie(cookiePath)
	return cookieLoader.DeleteCookies()
}

// CheckLoginStatus 检查登录状态
func (s *XiaohongshuService) CheckLoginStatus(ctx context.Context) (*LoginStatusResponse, error) {
	// 扫码会话进行中时，二维码绑在生成它的那个浏览器会话上。此时哪怕只是为了
	// 「确认登录没有」再开一个浏览器访问 explore，也会触发小红书轮换会话，让
	// 用户手上刚拿到的二维码几秒内变成「二维码已过期」（实测 930012 二维码为空）。
	// 后台 waiter 扫到登录会自己保存 cookies，所以这里直接回「未登录」即可。
	if s.logins.Pending() {
		logrus.Info("扫码会话进行中，跳过浏览器登录检查，避免二维码失效")
		return &LoginStatusResponse{IsLoggedIn: false}, nil
	}

	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	loginAction := xiaohongshu.NewLogin(page)

	isLoggedIn, err := loginAction.CheckLoginStatus(ctx)
	if err != nil {
		return nil, err
	}

	response := &LoginStatusResponse{
		IsLoggedIn: isLoggedIn,
	}

	// 已登录时从当前页读取真实账号信息；读不到只记 warn，不影响状态返回。
	if isLoggedIn {
		if user, err := loginAction.CurrentUser(ctx); err != nil {
			logrus.Warnf("failed to get current user info: %v", err)
		} else {
			response.Username = user.Nickname
			response.UserID = user.UserID
		}
	}

	return response, nil
}

// GetLoginQrcode 获取登录的扫码二维码
func (s *XiaohongshuService) GetLoginQrcode(ctx context.Context) (*LoginQrcodeResponse, error) {
	b := newBrowser()
	// 建页和取码都可能 panic。只有后台接手扫码后，才由它关闭浏览器。
	handedOff := false
	defer func() {
		if !handedOff {
			b.Close()
		}
	}()

	page := b.NewPage()
	loginAction := xiaohongshu.NewLogin(page)

	img, loggedIn, err := loginAction.FetchQrcodeImage(ctx)
	if err != nil {
		return nil, err
	}

	timeout := 4 * time.Minute

	if !loggedIn {
		s.waitScanInBackground(loginAction, page, b.Close, timeout)
		handedOff = true
	}

	return &LoginQrcodeResponse{
		Timeout: func() string {
			if loggedIn {
				return "0s"
			}
			return timeout.String()
		}(),
		Img:        img,
		IsLoggedIn: loggedIn,
	}, nil
}

// waitScanInBackground 在后台等用户扫码，扫上了就存 cookie。
//
// 浏览器必须一直活着才检测得到扫码，所以这里不能提前关；但也不能任由它堆积——
// 再取一次二维码就会把上一个还在等的会话关掉，同一时刻只留一个。
func (s *XiaohongshuService) waitScanInBackground(
	loginAction *xiaohongshu.LoginAction, page *rod.Page, closeBrowser func(), timeout time.Duration,
) {
	ctxTimeout, cancel := context.WithTimeout(context.Background(), timeout)
	seq := s.logins.start(cancel)
	logrus.Infof("等待扫码登录，会话 #%d，超时 %s", seq, timeout)

	go func() {
		defer closeBrowser()
		defer cancel()
		defer s.logins.finish(seq)

		if loginAction.WaitForLogin(ctxTimeout) {
			if err := saveCookies(page); err != nil {
				logrus.Errorf("扫码成功但保存 cookies 失败，会话 #%d: %v", seq, err)
				return
			}
			logrus.Infof("扫码登录成功，cookies 已保存，会话 #%d", seq)
			return
		}

		// 没等到扫码：要么超时，要么被新取的二维码取代
		logrus.Infof("登录会话 #%d 结束，未检测到扫码（超时或已被新的二维码取代）", seq)
	}()
}

// PublishContent 发布内容
func (s *XiaohongshuService) PublishContent(ctx context.Context, req *PublishRequest) (*PublishResponse, error) {
	// 验证标题长度（小红书限制：最大20个字）
	if xhsutil.CalcTitleLength(req.Title) > 20 {
		return nil, fmt.Errorf("标题长度超过限制")
	}

	imagePaths, err := s.processImages(req.Images)
	if err != nil {
		return nil, err
	}

	var scheduleTime *time.Time
	if req.ScheduleAt != "" {
		t, err := time.Parse(time.RFC3339, req.ScheduleAt)
		if err != nil {
			return nil, fmt.Errorf("定时发布时间格式错误，请使用 ISO8601 格式: %v", err)
		}

		// 校验定时发布时间范围：1小时至14天
		now := time.Now()
		minTime := now.Add(1 * time.Hour)
		maxTime := now.Add(14 * 24 * time.Hour)

		if t.Before(minTime) {
			return nil, fmt.Errorf("定时发布时间必须至少在1小时后，当前设置: %s，最早可选: %s",
				t.Format("2006-01-02 15:04"), minTime.Format("2006-01-02 15:04"))
		}
		if t.After(maxTime) {
			return nil, fmt.Errorf("定时发布时间不能超过14天，当前设置: %s，最晚可选: %s",
				t.Format("2006-01-02 15:04"), maxTime.Format("2006-01-02 15:04"))
		}

		scheduleTime = &t
		logrus.Infof("设置定时发布时间: %s", t.Format("2006-01-02 15:04"))
	}

	content := xiaohongshu.PublishImageContent{
		Title:        req.Title,
		Content:      req.Content,
		Tags:         req.Tags,
		AtUsers:      req.AtUsers,
		ImagePaths:   imagePaths,
		ScheduleTime: scheduleTime,
		IsOriginal:   req.IsOriginal,
		Visibility:   req.Visibility,
		Products:     req.Products,
	}

	if err := s.publishContent(ctx, content); err != nil {
		logrus.Errorf("发布内容失败: title=%s %v", content.Title, err)
		return nil, err
	}

	response := &PublishResponse{
		Title:   req.Title,
		Content: req.Content,
		Images:  len(imagePaths),
		AtUsers: req.AtUsers,
		Status:  "发布完成",
	}

	return response, nil
}

// processImages 处理图片列表，支持URL下载和本地路径
func (s *XiaohongshuService) processImages(images []string) ([]string, error) {
	processor := downloader.NewImageProcessor()
	return processor.ProcessImages(images)
}

// publishContent 执行内容发布
func (s *XiaohongshuService) publishContent(ctx context.Context, content xiaohongshu.PublishImageContent) error {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action, err := xiaohongshu.NewPublishImageAction(page)
	if err != nil {
		return err
	}

	return action.Publish(ctx, content)
}

// PublishVideo 发布视频（本地文件）
func (s *XiaohongshuService) PublishVideo(ctx context.Context, req *PublishVideoRequest) (*PublishVideoResponse, error) {
	// 标题长度校验（小红书限制：最大20个字）
	if xhsutil.CalcTitleLength(req.Title) > 20 {
		return nil, fmt.Errorf("标题长度超过限制")
	}

	// 本地视频文件校验
	if req.Video == "" {
		return nil, fmt.Errorf("必须提供本地视频文件")
	}
	if _, err := os.Stat(req.Video); err != nil {
		return nil, fmt.Errorf("视频文件不存在或不可访问: %v", err)
	}

	var scheduleTime *time.Time
	if req.ScheduleAt != "" {
		t, err := time.Parse(time.RFC3339, req.ScheduleAt)
		if err != nil {
			return nil, fmt.Errorf("定时发布时间格式错误，请使用 ISO8601 格式: %v", err)
		}

		// 校验定时发布时间范围：1小时至14天
		now := time.Now()
		minTime := now.Add(1 * time.Hour)
		maxTime := now.Add(14 * 24 * time.Hour)

		if t.Before(minTime) {
			return nil, fmt.Errorf("定时发布时间必须至少在1小时后，当前设置: %s，最早可选: %s",
				t.Format("2006-01-02 15:04"), minTime.Format("2006-01-02 15:04"))
		}
		if t.After(maxTime) {
			return nil, fmt.Errorf("定时发布时间不能超过14天，当前设置: %s，最晚可选: %s",
				t.Format("2006-01-02 15:04"), maxTime.Format("2006-01-02 15:04"))
		}

		scheduleTime = &t
		logrus.Infof("设置定时发布时间: %s", t.Format("2006-01-02 15:04"))
	}

	content := xiaohongshu.PublishVideoContent{
		Title:        req.Title,
		Content:      req.Content,
		Tags:         req.Tags,
		VideoPath:    req.Video,
		ScheduleTime: scheduleTime,
		IsOriginal:   req.IsOriginal,
		Visibility:   req.Visibility,
		Products:     req.Products,
	}

	if err := s.publishVideo(ctx, content); err != nil {
		return nil, err
	}

	resp := &PublishVideoResponse{
		Title:   req.Title,
		Content: req.Content,
		Video:   req.Video,
		Status:  "发布完成",
	}
	return resp, nil
}

// publishVideo 执行视频发布
func (s *XiaohongshuService) publishVideo(ctx context.Context, content xiaohongshu.PublishVideoContent) error {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action, err := xiaohongshu.NewPublishVideoAction(page)
	if err != nil {
		return err
	}

	return action.PublishVideo(ctx, content)
}

// ListFeeds 获取Feeds列表
func (s *XiaohongshuService) ListFeeds(ctx context.Context) (*FeedsListResponse, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewFeedsListAction(page)

	feeds, err := action.GetFeedsList(ctx)
	if err != nil {
		logrus.Errorf("获取 Feeds 列表失败: %v", err)
		return nil, err
	}

	response := &FeedsListResponse{
		Feeds: feeds,
		Count: len(feeds),
	}

	return response, nil
}

func (s *XiaohongshuService) SearchFeeds(ctx context.Context, keyword string, filters ...xiaohongshu.FilterOption) (*FeedsListResponse, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewSearchAction(page)

	feeds, err := action.Search(ctx, keyword, filters...)
	if err != nil {
		return nil, err
	}

	response := &FeedsListResponse{
		Feeds: feeds,
		Count: len(feeds),
	}

	return response, nil
}

// GetFeedDetail 获取Feed详情
func (s *XiaohongshuService) GetFeedDetail(ctx context.Context, feedID, xsecToken string, loadAllComments bool) (*FeedDetailResponse, error) {
	return s.GetFeedDetailWithConfig(ctx, feedID, xsecToken, loadAllComments, xiaohongshu.DefaultCommentLoadConfig())
}

// GetFeedDetailWithConfig 使用配置获取Feed详情
func (s *XiaohongshuService) GetFeedDetailWithConfig(ctx context.Context, feedID, xsecToken string, loadAllComments bool, config xiaohongshu.CommentLoadConfig) (*FeedDetailResponse, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewFeedDetailAction(page)

	result, err := action.GetFeedDetailWithConfig(ctx, feedID, xsecToken, loadAllComments, config)
	if err != nil {
		return nil, err
	}

	response := &FeedDetailResponse{
		FeedID: feedID,
		Data:   result,
	}

	return response, nil
}

// UserProfile 获取用户信息
func (s *XiaohongshuService) UserProfile(ctx context.Context, userID, xsecToken, tab string) (*UserProfileResponse, error) {
	parsed, err := xiaohongshu.ParseProfileTab(tab)
	if err != nil {
		return nil, err
	}

	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewUserProfileAction(page)

	result, err := action.UserProfile(ctx, userID, xsecToken, parsed)
	if err != nil {
		return nil, err
	}
	response := &UserProfileResponse{
		UserBasicInfo: result.UserBasicInfo,
		Interactions:  result.Interactions,
		Feeds:         result.Feeds,
	}

	return response, nil

}

// PostCommentToFeed 发表评论到Feed
func (s *XiaohongshuService) PostCommentToFeed(ctx context.Context, feedID, xsecToken, content string) (*PostCommentResponse, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewCommentFeedAction(page)

	if err := action.PostComment(ctx, feedID, xsecToken, content); err != nil {
		return nil, err
	}

	return &PostCommentResponse{FeedID: feedID, Success: true, Message: "评论发表成功"}, nil
}

// LikeFeed 点赞笔记
func (s *XiaohongshuService) LikeFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewLikeAction(page)
	if err := action.Like(ctx, feedID, xsecToken); err != nil {
		return nil, err
	}
	return &ActionResult{FeedID: feedID, Success: true, Message: "点赞成功或已点赞"}, nil
}

// UnlikeFeed 取消点赞笔记
func (s *XiaohongshuService) UnlikeFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewLikeAction(page)
	if err := action.Unlike(ctx, feedID, xsecToken); err != nil {
		return nil, err
	}
	return &ActionResult{FeedID: feedID, Success: true, Message: "取消点赞成功或未点赞"}, nil
}

// FavoriteFeed 收藏笔记
func (s *XiaohongshuService) FavoriteFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewFavoriteAction(page)
	if err := action.Favorite(ctx, feedID, xsecToken); err != nil {
		return nil, err
	}
	return &ActionResult{FeedID: feedID, Success: true, Message: "收藏成功或已收藏"}, nil
}

// UnfavoriteFeed 取消收藏笔记
func (s *XiaohongshuService) UnfavoriteFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewFavoriteAction(page)
	if err := action.Unfavorite(ctx, feedID, xsecToken); err != nil {
		return nil, err
	}
	return &ActionResult{FeedID: feedID, Success: true, Message: "取消收藏成功或未收藏"}, nil
}

// ReplyCommentToFeed 回复指定评论
func (s *XiaohongshuService) ReplyCommentToFeed(ctx context.Context, feedID, xsecToken, commentID, userID, content string) (*ReplyCommentResponse, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewCommentFeedAction(page)

	if err := action.ReplyToComment(ctx, feedID, xsecToken, commentID, userID, content); err != nil {
		return nil, err
	}

	return &ReplyCommentResponse{
		FeedID:          feedID,
		TargetCommentID: commentID,
		TargetUserID:    userID,
		Success:         true,
		Message:         "评论回复成功",
	}, nil
}

// DeleteMyCommentsInOnePage 单页面顺序批删：整篇笔记只开一次浏览器、导航一次，
// 边滚加载评论边就地删除当前账号的评论。myID/myName 由上层登录检查后传入，
// 本方法不再重复 CheckLoginStatus（省一次浏览器启动）。
func (s *XiaohongshuService) DeleteMyCommentsInOnePage(ctx context.Context, feedID, xsecToken, myID, myName string, config xiaohongshu.InPlaceDeleteConfig) (*xiaohongshu.InPlaceDeleteResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewCommentFeedAction(page)
	return action.DeleteMyCommentsInPlace(ctx, feedID, xsecToken, myID, myName, config)
}

// FeedToClean 批量批删的一篇目标笔记。
type FeedToClean struct {
	FeedID            string
	XsecToken         string
	AlreadyDeletedIDs []string // 上一次尝试已删成功的评论 ID；补跑时带给单篇，防止重复删同一条
}

// OneFeedClean 批量批删里单篇的结果。
type OneFeedClean struct {
	FeedID string
	Result *xiaohongshu.InPlaceDeleteResult
	Err    error
}

const (
	// 并发路数＝同时开几个独立 page，由工具参数 concurrency / FG 节点属性决定。
	// 两枚常量导出给上层 xhs 复用，避免「工具默认 5 路、上层又默认 3 路」两套真相。
	DefaultDeleteConcurrency = 5  // 默认 5 路同时删；concurrency=1 可退回纯顺序
	MaxDeleteConcurrency     = 10 // 上限：同账号再多浏览器并发容易触发风控、吃满内存
	// 单篇硬超时：正常一篇 10~30s。超时后强杀该 worker 的浏览器并重建，
	// 该篇记明确错误，worker 立刻接着处理下一篇，绝不拖死整批。
	// 真实账号实测：少数笔记在 5 路并发下导航 + 状态树就绪 + 40 轮滚动会逼近 90s，
	// 硬砍会把本来能删净的篇记成"加载卡住"。放宽到 150s；外层仍会强杀卡住的浏览器，
	// 不会像过去那样把整批拖死。
	perFeedTimeout = 150 * time.Second
)

var batchDelLog = common.LogOf("xhs-batch-del")

// feedCleanOutcome 单篇批删结果，用于在独立 goroutine 与超时 select 之间传递。
type feedCleanOutcome struct {
	res *xiaohongshu.InPlaceDeleteResult
	err error
}

// resolveConcurrency 纯函数：算出实际启用几路，便于单测钉住上下限与边界。
func resolveConcurrency(feedCount, want int) int {
	if feedCount <= 0 {
		return 1
	}
	if want <= 0 {
		want = DefaultDeleteConcurrency
	}
	if want > MaxDeleteConcurrency {
		want = MaxDeleteConcurrency
	}
	if want > feedCount {
		want = feedCount
	}
	return want
}

// safeDeleteInPlace 把单篇处理里的 panic 收成该篇的 error。
// rod 的 Must* 在页面因超时/导航被打断时会 panic（headless_browser 开了 WithPanic），
// 如果不在这里兜住，一篇的异常会直接把整个批删进程带崩，其它篇的结果全丢。
func safeDeleteInPlace(action *xiaohongshu.CommentFeedAction, ctx context.Context, f FeedToClean, myID, myName string, config xiaohongshu.InPlaceDeleteConfig) (res *xiaohongshu.InPlaceDeleteResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			batchDelLog.Warnf("单篇处理内部异常已隔离 feed=%s: %v", f.FeedID, r)
			res, err = nil, fmt.Errorf("单篇处理内部异常: %v", r)
		}
	}()
	return action.DeleteMyCommentsInPlace(ctx, f.FeedID, f.XsecToken, myID, myName, config)
}

// DeleteMyCommentsAcrossFeeds 全量删除专用：N 路并发，每路独占一个独立 browser + page，
// worker pool 逐篇批删。相比单 page 顺序（每篇 ~10s），墙钟时间约降到 1/N。
//
// 为什么每路独立 browser，而不是一个 browser 开多个 page：
//
//	实测一个 browser 并发 3 个 page 导航小红书时，有 2 个页签永久 hang 在 CDP
//	调用上（共享 websocket 被拖住），且 context 取消无法中断已挂起的调用，
//	整批 wg.Wait() 十分钟不返回。独立进程互不干扰，还能被 Close 强制回收。
//
// 其它并发安全要点：
//   - 每篇用独立 goroutine 跑，外层 select 等结果或 perFeedTimeout；超时直接
//     Close 掉整个 browser 强制中断，再重建给下一篇用，绝不拖死整批。
//   - cookie 在 newBrowser() 里注入，每个进程各自带登录态。
//   - humanize 极速模式是引用计数开关，多路同时进出不会互相关闭。
//   - 结果按输入下标写回预分配 slice，汇总顺序稳定，不随完成先后乱序。
func (s *XiaohongshuService) DeleteMyCommentsAcrossFeeds(ctx context.Context, feeds []FeedToClean, myID, myName string, config xiaohongshu.InPlaceDeleteConfig) []OneFeedClean {
	out := make([]OneFeedClean, len(feeds))
	if len(feeds) == 0 {
		return out
	}
	workers := resolveConcurrency(len(feeds), config.Concurrency)

	launch := func() (*headless_browser.Browser, *rod.Page) {
		b := newBrowser()
		return b, b.NewPage()
	}

	batchDelLog.Infof("并发批删启动：%d 篇笔记 / %d 路独立浏览器", len(feeds), workers)

	jobs := make(chan int)
	var wg sync.WaitGroup
	for wi := 0; wi < workers; wi++ {
		wg.Add(1)
		go func(wi int) {
			defer wg.Done()
			b, p := launch()
			defer func() {
				_ = p.Close()
				b.Close()
			}()
			action := xiaohongshu.NewCommentFeedAction(p)

			for i := range jobs {
				f := feeds[i]
				if err := ctx.Err(); err != nil {
					out[i] = OneFeedClean{FeedID: f.FeedID, Err: err}
					continue
				}
				feedCtx, cancel := context.WithTimeout(ctx, perFeedTimeout)
				ch := make(chan feedCleanOutcome, 1)
				// 每篇复制一份配置：AlreadyDeletedIDs 是逐篇不同的补跑账本，
				// 直接改共享的 config 会在多路并发下造成数据竞争、A 篇的账本串到 B 篇。
				perFeedCfg := config
				perFeedCfg.AlreadyDeletedIDs = f.AlreadyDeletedIDs
				go func() {
					res, err := safeDeleteInPlace(action, feedCtx, f, myID, myName, perFeedCfg)
					ch <- feedCleanOutcome{res: res, err: err}
				}()

				var o feedCleanOutcome
				select {
				case o = <-ch:
				case <-time.After(perFeedTimeout):
					// ctx 取消拦不住已挂起的 CDP 调用，只能强杀浏览器回收。
					batchDelLog.Warnf("[路%d] feed=%s 单篇超时 %s，重建浏览器", wi+1, f.FeedID, perFeedTimeout)
					_ = p.Close()
					b.Close()
					b, p = launch()
					action = xiaohongshu.NewCommentFeedAction(p)
					o = feedCleanOutcome{err: fmt.Errorf("该篇处理超过 %s 被跳过（页面加载卡住或被风控拦截）", perFeedTimeout)}
				case <-ctx.Done():
					o = feedCleanOutcome{err: ctx.Err()}
				}
				cancel()
				out[i] = OneFeedClean{FeedID: f.FeedID, Result: o.res, Err: o.err}
				del, fail := 0, 0
				if o.res != nil {
					del, fail = o.res.Deleted, o.res.Failed
				}
				batchDelLog.Infof("[路%d] 完成 %d/%d feed=%s 删除%d 失败%d err=%v",
					wi+1, i+1, len(feeds), f.FeedID, del, fail, o.err)
			}
		}(wi)
	}

	for i := 0; i < len(feeds); {
		select {
		case jobs <- i:
			i++
		case <-ctx.Done():
			for j := i; j < len(feeds); j++ {
				out[j] = OneFeedClean{FeedID: feeds[j].FeedID, Err: ctx.Err()}
			}
			i = len(feeds)
		}
	}
	close(jobs)
	wg.Wait()
	batchDelLog.Infof("并发批删结束：%d 篇 / %d 路", len(feeds), workers)
	return out
}

// DeleteCommentFromFeed 删除自己在某篇笔记下的一条评论。
// 只能删自己的评论；commentID / userID 二选一用于定位目标评论。
func (s *XiaohongshuService) DeleteCommentFromFeed(ctx context.Context, feedID, xsecToken, commentID, userID string) (*ActionResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	action := xiaohongshu.NewCommentFeedAction(page)
	if err := action.DeleteComment(ctx, feedID, xsecToken, commentID, userID); err != nil {
		return nil, err
	}
	return &ActionResult{FeedID: feedID, Success: true, Message: "评论删除成功"}, nil
}

// GetUnreadCount 获取通知未读数
func (s *XiaohongshuService) GetUnreadCount(ctx context.Context) (*xiaohongshu.NotificationCount, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	return xiaohongshu.NewNotificationAction(page).UnreadCount(ctx)
}

// ListNotifications 获取指定分区的通知列表
func (s *XiaohongshuService) ListNotifications(ctx context.Context, tab string, limit int) (*xiaohongshu.NotificationList, error) {
	parsed, err := xiaohongshu.ParseNotificationTab(tab)
	if err != nil {
		return nil, err
	}

	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	return xiaohongshu.NewNotificationAction(page).List(ctx, parsed, limit)
}

// LikeNotification 给通知里的评论点赞或取消点赞
func (s *XiaohongshuService) LikeNotification(ctx context.Context, commentID string, unlike bool) (*xiaohongshu.NotificationLikeResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	return xiaohongshu.NewNotificationAction(page).Like(ctx, commentID, unlike)
}

// ReplyNotification 在通知页就地回复评论
func (s *XiaohongshuService) ReplyNotification(ctx context.Context, commentID, content string) (*xiaohongshu.NotificationReplyResult, error) {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	return xiaohongshu.NewNotificationAction(page).Reply(ctx, commentID, content)
}

func newBrowser() *headless_browser.Browser {
	return browser.NewBrowser(configs.IsHeadless(),
		browser.WithFingerprintSeed(configs.FingerprintSeed()),
		browser.WithProxy(configs.Proxy()),
	)
}

func saveCookies(page *rod.Page) error {
	cks, err := page.Browser().GetCookies()
	if err != nil {
		return err
	}

	data, err := json.Marshal(cks)
	if err != nil {
		return err
	}

	cookieLoader := cookies.NewLoadCookie(cookies.GetCookiesFilePath())
	return cookieLoader.SaveCookies(data)
}

// withBrowserPage 执行需要浏览器页面的操作的通用函数
func withBrowserPage(fn func(*rod.Page) error) error {
	b := newBrowser()
	defer b.Close()

	page := b.NewPage()
	defer page.Close()

	return fn(page)
}

// GetMyProfile 获取当前登录用户的个人信息
func (s *XiaohongshuService) GetMyProfile(ctx context.Context, tab string) (*UserProfileResponse, error) {
	parsed, err := xiaohongshu.ParseProfileTab(tab)
	if err != nil {
		return nil, err
	}

	var result *xiaohongshu.UserProfileResponse

	err = withBrowserPage(func(page *rod.Page) error {
		action := xiaohongshu.NewUserProfileAction(page)
		result, err = action.GetMyProfileViaSidebar(ctx, parsed)
		return err
	})

	if err != nil {
		return nil, err
	}

	response := &UserProfileResponse{
		UserBasicInfo: result.UserBasicInfo,
		Interactions:  result.Interactions,
		Feeds:         result.Feeds,
	}

	return response, nil
}
