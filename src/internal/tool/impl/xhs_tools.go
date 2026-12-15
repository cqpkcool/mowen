package impl

// 小红书自动化原生工具族（进程内通过 src/internal/xhs 独立包调用，非 MCP / 非 HTTP 代理）。
//
// 能力来自工程内独立包 xhs（接口 / 实现 / 工厂三层，底层 rod 自动化内聚在
// xhs/core）：只依赖 xhs.Service 接口，实现由 xhs.Default() 工厂单例注入。
// 本文件把这些能力实现成 tsvc.Tool，注册进全局 ToolRegistry，于是 /api/tools、
// Function Graph（自动化画布）、agentloop 节点、工作流的 pipe_tool 节点都能
// 像普通工具一样勾选、编排、直调。
//
// 拆两片：xhs_tools.go 放基类 + 只读工具 + 注册；xhs_tools_mutating.go 放变更工具。
// 单文件不超 1000 行仓库围栏。

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/xhs"
)

const xhsToolGroup = "xhs"

// xhsTool 小红书工具的通用载体：BaseTool 提供元数据，run 提供执行闭包。
// 与 experienceTool 同款工厂模式，18 枚工具共享一个 service 实例。
type xhsTool struct {
	*tsvc.BaseTool
	run func(args jsonx.Object, ctx *tsvc.ToolContext) (string, error)
}

var _ tsvc.Tool = (*xhsTool)(nil)

func (t *xhsTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	// rod 的 Must* 会 panic；注册表虽有一层 recover，这里再包一层把它变成
	// 可读错误并带上工具名，方便模型/工作流据此纠正参数。
	var out string
	var err error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("小红书工具 %s 执行异常: %v", t.Name(), rec)
			}
		}()
		out, err = t.run(args, ctx)
	}()
	return out, err
}

func newXhsTool(name, desc string, readOnly bool, params jsonx.Object,
	run func(jsonx.Object, *tsvc.ToolContext) (string, error)) tsvc.Tool {
	return &xhsTool{
		BaseTool: tsvc.NewBaseTool(name, desc, readOnly, xhsToolGroup, params),
		run:      run,
	}
}

// xhsService 进程内单例：由 xhs 工厂产出，依赖的是 xhs.Service 接口。
// cookies 落盘复用、登录会话表都在实现内部维护。
var xhsService xhs.Service = xhs.Default()

// xhsJSON 把 service 返回的 struct 序列化成给模型/工作流的文本结果。
func xhsJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// xhsResult 解包 service 的 (结果, error) 双返回值，直接作为工具 Execute 的返回。
// err 原样上抛（注册表会转成 Ok=false 回灌模型），结果 marshal 成文本。
func xhsResult(v any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return xhsJSON(v)
}

// xhsCtx 返回 service 方法要用的 context。service 接口只吃 context.Context，
// 这里用 Background；工作流节点要中断时用外层工具执行的 cancel 语义。
func xhsCtx(_ *tsvc.ToolContext) context.Context { return context.Background() }

// xhsInt 把 jsonx 数字（float64/int）归一成 int，供 limit 一类参数用。
func xhsInt(v any, def int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return def
}

// RegisterXhsTools 把 18 枚小红书工具注册进全局注册表。
// 由 tool.Create() 调用，与 experience_* 工具同一装配路径。
func RegisterXhsTools(reg tsvc.ToolRegistry) int {
	tools := XhsTools()
	for _, t := range tools {
		reg.Register(t)
	}
	return len(tools)
}

// XhsTools 构造全部小红书原生工具（便于单测枚举与围栏核对数量）。
func XhsTools() []tsvc.Tool {
	return append(xhsReadOnlyTools(), xhsMutatingTools()...)
}

// ---- 只读工具 ----

func xhsReadOnlyTools() []tsvc.Tool {
	return []tsvc.Tool{
		// 1. 检查登录状态
		newXhsTool("xhs_check_login_status", "检查小红书登录状态，返回是否已登录及当前账号昵称/ID。", true,
			tsvc.Schema(tsvc.Obj()),
			func(_ jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.CheckLoginStatus(xhsCtx(ctx)))
			}),

		// 2. 获取登录二维码（扫码成功后 cookies 自动落盘，后续免扫码）
		newXhsTool("xhs_get_login_qrcode", "获取小红书登录二维码（Base64 图片 + 有效时长）。扫码登录后自动保存 cookies，后续复用会话无需再扫码。", true,
			tsvc.Schema(tsvc.Obj()),
			func(_ jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.GetLoginQrcode(xhsCtx(ctx)))
			}),

		// 3. 首页推荐流
		newXhsTool("xhs_list_feeds", "获取小红书首页推荐笔记流，含笔记 ID、标题、作者、点赞收藏评论数等。", true,
			tsvc.Schema(tsvc.Obj()),
			func(_ jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.ListFeeds(xhsCtx(ctx)))
			}),

		// 4. 搜索笔记
		newXhsTool("xhs_search_feeds", "按关键词搜索小红书笔记，支持排序、笔记类型、发布时间、搜索范围、地点等筛选。", true,
			tsvc.Schema(tsvc.Obj(
				"keyword", tsvc.Str("搜索关键词"),
				"filters", tsvc.Obj("type", "object", "description", "筛选选项（可选）", "properties", tsvc.Obj(
					"sort_by", tsvc.Str("排序：综合|最新|最多点赞|最多评论|最多收藏"),
					"note_type", tsvc.Str("笔记类型：不限|视频|图文"),
					"publish_time", tsvc.Str("发布时间：不限|一天内|一周内|半年内"),
					"search_scope", tsvc.Str("搜索范围：不限|已看过|未看过|已关注"),
					"location", tsvc.Str("位置距离：不限|同城|附近"),
				)),
			), "keyword"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				f := a.Obj("filters")
				filter := xhs.FilterOption{
					SortBy: f.Str("sort_by"), NoteType: f.Str("note_type"),
					PublishTime: f.Str("publish_time"), SearchScope: f.Str("search_scope"),
					Location: f.Str("location"),
				}
				return xhsResult(xhsService.SearchFeeds(xhsCtx(ctx), a.Str("keyword"), filter))
			}),

		// 5. 笔记详情
		newXhsTool("xhs_get_feed_detail", "获取小红书笔记详情，含正文、图片/视频、点赞收藏评论数，可选加载评论树。", true,
			tsvc.Schema(tsvc.Obj(
				"feed_id", tsvc.Str("笔记 ID，从列表/搜索结果获取"),
				"xsec_token", tsvc.Str("访问令牌，从列表/搜索结果的 xsec_token 字段获取"),
				"load_all_comments", tsvc.Bool("是否滚动加载全部评论（默认仅前 10 条一级评论）"),
				"limit", tsvc.Num("最多加载的一级评论数（默认 20）"),
				"click_more_replies", tsvc.Bool("是否展开二级回复"),
				"reply_limit", tsvc.Num("跳过回复数超过该值的评论（默认 10）"),
				"scroll_speed", tsvc.Str("滚动速度：slow|normal|fast"),
			), "feed_id", "xsec_token"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.GetFeedDetailWithConfig(
					xhsCtx(ctx), a.Str("feed_id"), a.Str("xsec_token"),
					a.Bool("load_all_comments"), xhs.CommentLoadConfig{
						ClickMoreReplies:    a.Bool("click_more_replies"),
						MaxRepliesThreshold: xhsInt(a.Get("reply_limit"), 10),
						MaxCommentItems:     xhsInt(a.Get("limit"), 20),
						ScrollSpeed:         a.Str("scroll_speed"),
					}))
			}),

		// 6. 用户主页
		newXhsTool("xhs_user_profile", "查询小红书用户主页信息、笔记列表（及公开的收藏/点赞）。", true,
			tsvc.Schema(tsvc.Obj(
				"user_id", tsvc.Str("用户 ID，从笔记列表获取"),
				"xsec_token", tsvc.Str("访问令牌，从笔记列表获取"),
				"tab", tsvc.Str("主页 tab：note(笔记,默认)|fav(收藏)|liked(点赞)"),
			), "user_id", "xsec_token"),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.UserProfile(xhsCtx(ctx), a.Str("user_id"), a.Str("xsec_token"), a.StrOr("tab", "note")))
			}),

		// 7. 我的主页
		newXhsTool("xhs_get_my_profile", "获取当前登录用户的个人信息与笔记列表。", true,
			tsvc.Schema(tsvc.Obj(
				"tab", tsvc.Str("主页 tab：note(笔记,默认)|fav(收藏)|liked(点赞)"),
			)),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.GetMyProfile(xhsCtx(ctx), a.StrOr("tab", "note")))
			}),

		// 8. 未读通知数
		newXhsTool("xhs_get_unread_count", "获取小红书通知的未读数量（评论和@、赞和收藏、新增关注）。", true,
			tsvc.Schema(tsvc.Obj()),
			func(_ jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.GetUnreadCount(xhsCtx(ctx)))
			}),

		// 9. 通知列表
		newXhsTool("xhs_list_notifications", "获取小红书通知列表，可按分区过滤并限制条数。", true,
			tsvc.Schema(tsvc.Obj(
				"tab", tsvc.Str("通知分区：mentions(评论和@,默认)|likes(赞和收藏)|connections(新增关注)"),
				"limit", tsvc.Num("返回条数上限（默认 20）"),
			)),
			func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
				return xhsResult(xhsService.ListNotifications(xhsCtx(ctx),
					a.StrOr("tab", "mentions"), a.IntOr("limit", 20)))
			}),
	}
}
