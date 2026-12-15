package impl

// 小红书原生工具族 —— 变更类（发布 / 互动 / 评论 / 登录重置 / 通知回复）。
// 与 xhs_tools.go 同属 xhs 分组，共享进程内 xhsService 单例。

import (
	"encoding/json"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/xhs"
)

// xhsStrList 取字符串数组参数。工作流 pipe_tool 节点的 Args 是 map[string]string，
// 数组会被摊成 JSON 字符串；agentloop/function-graph 走 function calling 时是真数组。
// 两种形态都认，保证同一枚工具在三条执行路径上都能用。
func xhsStrList(a jsonx.Object, key string) []string {
	if list := a.StrList(key); len(list) > 0 {
		return list
	}
	s := a.Str(key)
	if s == "" {
		return nil
	}
	var parsed []string
	if err := json.Unmarshal([]byte(s), &parsed); err == nil {
		return parsed
	}
	return nil
}

func xhsMutatingTools() []tsvc.Tool {
	return []tsvc.Tool{
		// 10. 删除 cookies / 强制重新登录
		newXhsTool("xhs_delete_cookies", "删除小红书本地 cookies、重置登录状态。删除后需重新扫码登录。", false,
			tsvc.Schema(tsvc.Obj()),
			func(_ jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				if err := xhsService.DeleteCookies(xhsCtx(ctx)); err != nil {
					return "", err
				}
				return xhsJSON(map[string]any{"success": true, "message": "cookies 已删除，请重新扫码登录"})
			}),

		// 11. 发布图文笔记
		newXhsTool("xhs_publish_content", "发布小红书图文笔记。图片支持本地绝对路径或 HTTPS 链接（自动下载）；可自定义标题(≤20字)、正文、话题标签、可见范围、定时发布(1小时~14天)、带货商品、@用户。", false,
			tsvc.Schema(tsvc.Obj(
				"title", tsvc.Str("标题（最多 20 个中文字或英文单词，必填）"),
				"content", tsvc.Str("正文，不含 # 开头的标签；标签统一放 tags（必填）"),
				"images", tsvc.Arr("图片列表，至少 1 张。本地绝对路径或 HTTP/HTTPS 链接（必填）", tsvc.Str("图片路径或链接")),
				"tags", tsvc.Arr("话题标签列表，如 [美食, 旅行]", tsvc.Str("标签")),
				"at_users", tsvc.Arr("要 @ 的用户，支持 昵称 / 昵称|user_id / user_id", tsvc.Str("用户")),
				"schedule_at", tsvc.Str("定时发布，ISO8601 如 2024-01-20T10:30:00+08:00，1小时~14天内；不填立即发布"),
				"is_original", tsvc.Bool("是否声明原创"),
				"visibility", tsvc.Str("可见范围：公开可见(默认)|仅自己可见|仅互关好友可见"),
				"products", tsvc.Arr("带货商品关键词/ID 列表，自动搜索取第一个匹配", tsvc.Str("商品")),
			), "title", "content", "images"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.PublishContent(xhsCtx(ctx), &xhs.PublishRequest{
					Title: a.Str("title"), Content: a.Str("content"),
					Images: xhsStrList(a, "images"), Tags: xhsStrList(a, "tags"),
					AtUsers: xhsStrList(a, "at_users"), ScheduleAt: a.Str("schedule_at"),
					IsOriginal: a.Bool("is_original"), Visibility: a.Str("visibility"),
					Products: xhsStrList(a, "products"),
				}))
			}),

		// 12. 发布视频
		newXhsTool("xhs_publish_with_video", "发布本地视频笔记（单个视频文件，建议 <1GB；网页端自动转码）。可自定义标题(≤20字)、正文、标签、可见范围、定时发布、带货商品。", false,
			tsvc.Schema(tsvc.Obj(
				"title", tsvc.Str("标题（最多 20 字，必填）"),
				"content", tsvc.Str("正文，不含 # 标签（必填）"),
				"video", tsvc.Str("本地视频绝对路径（必填）"),
				"tags", tsvc.Arr("话题标签列表", tsvc.Str("标签")),
				"schedule_at", tsvc.Str("定时发布 ISO8601，1小时~14天内；不填立即发布"),
				"is_original", tsvc.Bool("是否声明原创"),
				"visibility", tsvc.Str("可见范围：公开可见(默认)|仅自己可见|仅互关好友可见"),
				"products", tsvc.Arr("带货商品关键词/ID 列表", tsvc.Str("商品")),
			), "title", "content", "video"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.PublishVideo(xhsCtx(ctx), &xhs.PublishVideoRequest{
					Title: a.Str("title"), Content: a.Str("content"), Video: a.Str("video"),
					Tags: xhsStrList(a, "tags"), ScheduleAt: a.Str("schedule_at"),
					IsOriginal: a.Bool("is_original"), Visibility: a.Str("visibility"),
					Products: xhsStrList(a, "products"),
				}))
			}),

		// 13. 点赞 / 取消点赞（智能检测当前状态，避免重复操作）
		newXhsTool("xhs_like_feed", "点赞或取消点赞一篇小红书笔记。unlike=true 取消点赞，默认点赞；服务端智能检测当前状态避免重复操作。", false,
			xhsFeedIDSchema("是否取消点赞，true 为取消，默认点赞", "unlike"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				if a.Bool("unlike") {
					return xhsResult(xhsService.UnlikeFeed(xhsCtx(ctx), a.Str("feed_id"), a.Str("xsec_token")))
				}
				return xhsResult(xhsService.LikeFeed(xhsCtx(ctx), a.Str("feed_id"), a.Str("xsec_token")))
			}),

		// 14. 收藏 / 取消收藏
		newXhsTool("xhs_favorite_feed", "收藏或取消收藏一篇小红书笔记。unfavorite=true 取消收藏，默认收藏；服务端智能检测当前状态避免重复操作。", false,
			xhsFeedIDSchema("是否取消收藏，true 为取消，默认收藏", "unfavorite"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				if a.Bool("unfavorite") {
					return xhsResult(xhsService.UnfavoriteFeed(xhsCtx(ctx), a.Str("feed_id"), a.Str("xsec_token")))
				}
				return xhsResult(xhsService.FavoriteFeed(xhsCtx(ctx), a.Str("feed_id"), a.Str("xsec_token")))
			}),

		// 15. 发表评论
		newXhsTool("xhs_post_comment", "在一篇小红书笔记下发表评论。", false,
			tsvc.Schema(tsvc.Obj(
				"feed_id", tsvc.Str("笔记 ID，从列表/搜索获取"),
				"xsec_token", tsvc.Str("访问令牌，从列表/搜索获取"),
				"content", tsvc.Str("评论内容"),
			), "feed_id", "xsec_token", "content"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.PostCommentToFeed(xhsCtx(ctx),
					a.Str("feed_id"), a.Str("xsec_token"), a.Str("content")))
			}),

		// 16. 回复特定评论
		newXhsTool("xhs_reply_comment", "回复一篇笔记下的特定评论（按 comment_id 或 user_id 定位目标）。", false,
			tsvc.Schema(tsvc.Obj(
				"feed_id", tsvc.Str("笔记 ID"),
				"xsec_token", tsvc.Str("访问令牌"),
				"comment_id", tsvc.Str("目标评论 ID，从评论列表获取"),
				"user_id", tsvc.Str("目标评论用户 ID（与 comment_id 二选一）"),
				"content", tsvc.Str("回复内容"),
			), "feed_id", "xsec_token", "content"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.ReplyCommentToFeed(xhsCtx(ctx),
					a.Str("feed_id"), a.Str("xsec_token"), a.Str("comment_id"), a.Str("user_id"), a.Str("content")))
			}),

		// 16b. 删除自己的评论（按 comment_id 或 user_id 定位目标）
		newXhsTool("xhs_delete_comment", "删除自己在某篇小红书笔记下的一条评论（只能删自己的）。按 comment_id 或 user_id 定位目标评论，删除后校验其从页面消失。", false,
			tsvc.Schema(tsvc.Obj(
				"feed_id", tsvc.Str("笔记 ID，从列表/搜索获取"),
				"xsec_token", tsvc.Str("访问令牌，从列表/搜索获取"),
				"comment_id", tsvc.Str("目标评论 ID，从笔记详情的评论列表获取"),
				"user_id", tsvc.Str("目标评论用户 ID（与 comment_id 二选一）"),
			), "feed_id", "xsec_token"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.DeleteCommentFromFeed(xhsCtx(ctx),
					a.Str("feed_id"), a.Str("xsec_token"), a.Str("comment_id"), a.Str("user_id")))
			}),

		// 16c. 循环删除自己在某篇笔记下的所有评论（边查边删）
		newXhsTool("xhs_delete_my_comments", "循环删除自己在某篇小红书笔记下的所有评论（含一级和楼中楼）：每轮重新加载评论，只删当前登录账号的评论，删完再查，直到清空或达到轮次上限；返回逐条删除明细与汇总。", false,
			tsvc.Schema(tsvc.Obj(
				"feed_id", tsvc.Str("笔记 ID，从列表/搜索获取"),
				"xsec_token", tsvc.Str("访问令牌，从列表/搜索获取"),
				"max_rounds", tsvc.Num("最多查删轮次（默认 8，上限 20）；每轮删完会重新查询"),
			), "feed_id", "xsec_token"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.DeleteMyCommentsLoop(xhsCtx(ctx),
					a.Str("feed_id"), a.Str("xsec_token"), xhsInt(a.Get("max_rounds"), 0)))
			}),

		// 16d. 零输入：删除当前登录账号在所有（通知可反推到的）笔记下的评论
		newXhsTool("xhs_delete_all_my_comments", "零输入全量删除登录账号自己的所有评论：自动从通知「评论和@」反推我评论过的笔记（feed_id+令牌），多页签并发删除自己的一级/楼中楼评论，无需手填 feed_id 或令牌。每篇会滚动到评论数不再增长为止，收尾复核自己的评论是否归零；已删成功的评论按 ID 记账，补跑与并发都不会对同一条重复下手、也不会重复计数；加载失败、超时或仍有剩余都会明确报错，未删净的篇自动补跑一次，绝不提前显示成功。注意：网页端没有『我的评论』全量列表，只有被回复过的评论会产生通知、能被反推到；从未出现在通知里的评论覆盖不到。", false,
			tsvc.Schema(tsvc.Obj(
				"max_feeds", tsvc.Num("最多处理多少篇笔记（默认 50，上限 200）"),
				"max_rounds_per_feed", tsvc.Num("每篇笔记最多查删轮次（默认 8）"),
				"concurrency", tsvc.Num("并发页签数，可在节点属性里改（默认 5，可配 1~10；填 1 退回单页顺序；并发过高可能触发账号风控）"),
			)),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.DeleteMyCommentsEverywhere(xhsCtx(ctx),
					xhsInt(a.Get("max_feeds"), 0), xhsInt(a.Get("max_rounds_per_feed"), 0),
					xhsInt(a.Get("concurrency"), 0)))
			}),

		// 17. 通知点赞 / 取消点赞
		newXhsTool("xhs_like_notification", "给通知里的评论点赞或取消点赞。unlike=true 取消。", false,
			tsvc.Schema(tsvc.Obj(
				"comment_id", tsvc.Str("目标评论 ID，从 xhs_list_notifications 获取"),
				"unlike", tsvc.Bool("是否取消点赞，true 为取消，默认点赞"),
			), "comment_id"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.LikeNotification(xhsCtx(ctx), a.Str("comment_id"), a.Bool("unlike")))
			}),

		// 18. 通知回复
		newXhsTool("xhs_reply_notification", "在通知页就地回复一条评论。", false,
			tsvc.Schema(tsvc.Obj(
				"comment_id", tsvc.Str("目标评论 ID，从 xhs_list_notifications 获取"),
				"content", tsvc.Str("回复内容"),
			), "comment_id", "content"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.ReplyNotification(xhsCtx(ctx), a.Str("comment_id"), a.Str("content")))
			}),
	}
}

// xhsFeedIDSchema 点赞/收藏共用的参数形状：feed_id + xsec_token + 一个布尔开关。
func xhsFeedIDSchema(boolDesc, boolKey string) jsonx.Object {
	return tsvc.Schema(tsvc.Obj(
		"feed_id", tsvc.Str("笔记 ID，从列表/搜索获取"),
		"xsec_token", tsvc.Str("访问令牌，从列表/搜索获取"),
		boolKey, tsvc.Bool(boolDesc),
	), "feed_id", "xsec_token")
}
