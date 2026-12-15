package xhs

import (
	"context"

	coresvc "github.com/mowen/mowen-go/src/internal/xhs/core/service"
	corexhs "github.com/mowen/mowen-go/src/internal/xhs/core/xiaohongshu"
)

// rodService 是 Service 接口的真实实现：委托给 core/service 的 rod 浏览器自动化。
// 它存在的意义是把「接口 → 具体实现」这一层显式化，工具层永远看不到 core。
type rodService struct {
	inner *coresvc.XiaohongshuService
}

var _ Service = (*rodService)(nil)

func newRodService(inner *coresvc.XiaohongshuService) *rodService {
	return &rodService{inner: inner}
}

func (s *rodService) DeleteCookies(ctx context.Context) error { return s.inner.DeleteCookies(ctx) }
func (s *rodService) CheckLoginStatus(ctx context.Context) (*LoginStatusResponse, error) {
	return s.inner.CheckLoginStatus(ctx)
}
func (s *rodService) GetLoginQrcode(ctx context.Context) (*LoginQrcodeResponse, error) {
	return s.inner.GetLoginQrcode(ctx)
}
func (s *rodService) PublishContent(ctx context.Context, req *PublishRequest) (*PublishResponse, error) {
	return s.inner.PublishContent(ctx, req)
}
func (s *rodService) PublishVideo(ctx context.Context, req *PublishVideoRequest) (*PublishVideoResponse, error) {
	return s.inner.PublishVideo(ctx, req)
}
func (s *rodService) ListFeeds(ctx context.Context) (*FeedsListResponse, error) {
	return s.inner.ListFeeds(ctx)
}
func (s *rodService) SearchFeeds(ctx context.Context, keyword string, filters ...FilterOption) (*FeedsListResponse, error) {
	return s.inner.SearchFeeds(ctx, keyword, filters...)
}
func (s *rodService) GetFeedDetail(ctx context.Context, feedID, xsecToken string, loadAllComments bool) (*FeedDetailResponse, error) {
	return s.inner.GetFeedDetail(ctx, feedID, xsecToken, loadAllComments)
}
func (s *rodService) GetFeedDetailWithConfig(ctx context.Context, feedID, xsecToken string, loadAllComments bool, config CommentLoadConfig) (*FeedDetailResponse, error) {
	return s.inner.GetFeedDetailWithConfig(ctx, feedID, xsecToken, loadAllComments, config)
}
func (s *rodService) UserProfile(ctx context.Context, userID, xsecToken, tab string) (*UserProfileResponse, error) {
	return s.inner.UserProfile(ctx, userID, xsecToken, tab)
}
func (s *rodService) PostCommentToFeed(ctx context.Context, feedID, xsecToken, content string) (*PostCommentResponse, error) {
	return s.inner.PostCommentToFeed(ctx, feedID, xsecToken, content)
}
func (s *rodService) LikeFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	return s.inner.LikeFeed(ctx, feedID, xsecToken)
}
func (s *rodService) UnlikeFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	return s.inner.UnlikeFeed(ctx, feedID, xsecToken)
}
func (s *rodService) FavoriteFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	return s.inner.FavoriteFeed(ctx, feedID, xsecToken)
}
func (s *rodService) UnfavoriteFeed(ctx context.Context, feedID, xsecToken string) (*ActionResult, error) {
	return s.inner.UnfavoriteFeed(ctx, feedID, xsecToken)
}
func (s *rodService) ReplyCommentToFeed(ctx context.Context, feedID, xsecToken, commentID, userID, content string) (*ReplyCommentResponse, error) {
	return s.inner.ReplyCommentToFeed(ctx, feedID, xsecToken, commentID, userID, content)
}
func (s *rodService) DeleteCommentFromFeed(ctx context.Context, feedID, xsecToken, commentID, userID string) (*ActionResult, error) {
	return s.inner.DeleteCommentFromFeed(ctx, feedID, xsecToken, commentID, userID)
}
func (s *rodService) DeleteMyCommentsInOnePage(ctx context.Context, feedID, xsecToken, myID, myName string, config corexhs.InPlaceDeleteConfig) (*corexhs.InPlaceDeleteResult, error) {
	return s.inner.DeleteMyCommentsInOnePage(ctx, feedID, xsecToken, myID, myName, config)
}
func (s *rodService) DeleteMyCommentsAcrossFeeds(ctx context.Context, feeds []FeedToClean, myID, myName string, config corexhs.InPlaceDeleteConfig) []OneFeedClean {
	return s.inner.DeleteMyCommentsAcrossFeeds(ctx, feeds, myID, myName, config)
}
func (s *rodService) GetUnreadCount(ctx context.Context) (*corexhs.NotificationCount, error) {
	return s.inner.GetUnreadCount(ctx)
}
func (s *rodService) ListNotifications(ctx context.Context, tab string, limit int) (*corexhs.NotificationList, error) {
	return s.inner.ListNotifications(ctx, tab, limit)
}
func (s *rodService) LikeNotification(ctx context.Context, commentID string, unlike bool) (*corexhs.NotificationLikeResult, error) {
	return s.inner.LikeNotification(ctx, commentID, unlike)
}
func (s *rodService) ReplyNotification(ctx context.Context, commentID, content string) (*corexhs.NotificationReplyResult, error) {
	return s.inner.ReplyNotification(ctx, commentID, content)
}
func (s *rodService) GetMyProfile(ctx context.Context, tab string) (*UserProfileResponse, error) {
	return s.inner.GetMyProfile(ctx, tab)
}
