package xiaohongshu

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/mowen/mowen-go/src/internal/xhs/core/errors"
	"github.com/mowen/mowen-go/src/internal/xhs/core/humanize"
	"github.com/sirupsen/logrus"
)

// ========== 配置常量 ==========
const (
	defaultMaxAttempts   = 500
	stagnantLimit        = 20
	minScrollDelta       = 10
	maxClickPerRound     = 3
	largeScrollTrigger   = 5 // 停滞多少次后触发大滚动
	buttonClickInterval  = 3 // 每隔多少次尝试点击一次按钮
	finalSprintPushCount = 15

	// 以下三个只用于查找单条评论，与批量加载的 defaultMaxAttempts 不共用
	maxSearchScrolls  = 25               // 最多下滚轮数
	maxExpandRounds   = 5                // 最多连续展开而不下滚的轮数
	maxSearchDuration = 90 * time.Second // 单次查找的墙钟上限
)

// ========== 数据结构 ==========

type CommentLoadConfig struct {
	ClickMoreReplies    bool
	MaxRepliesThreshold int
	MaxCommentItems     int
	ScrollSpeed         string
}

// 未显式指定时的默认值。
const (
	defaultMaxCommentItems     = 20
	defaultMaxRepliesThreshold = 10
	defaultScrollSpeed         = "normal"
)

func DefaultCommentLoadConfig() CommentLoadConfig {
	return CommentLoadConfig{
		ClickMoreReplies:    false,
		MaxRepliesThreshold: defaultMaxRepliesThreshold,
		MaxCommentItems:     defaultMaxCommentItems,
		ScrollSpeed:         defaultScrollSpeed,
	}
}

// normalize 把零值字段填回默认值。零值一律按「未设置」处理，不再按「无上限」。
//
// 之所以必须在这一层做：配置从 MCP 和 HTTP 两条路进来，字段名和结构都不一样，
// 漏传很容易发生。HTTP 侧要的是嵌套的 comment_config，传扁平字段会被
// ShouldBindJSON 静默丢掉，于是 MaxCommentItems=0；而 0 以前表示「无上限」，
// 一次详情请求就会滚满 defaultMaxAttempts(500) 轮。放在 action 层而不是某个
// handler 里，两条路径和以后新增的调用方都能覆盖到。
//
// 真要拉更多评论，显式传一个大的 MaxCommentItems。
func (c CommentLoadConfig) normalize() CommentLoadConfig {
	if c.MaxCommentItems <= 0 {
		c.MaxCommentItems = defaultMaxCommentItems
	}
	if c.MaxRepliesThreshold <= 0 {
		c.MaxRepliesThreshold = defaultMaxRepliesThreshold
	}
	if c.ScrollSpeed == "" {
		c.ScrollSpeed = defaultScrollSpeed
	}
	return c
}

type FeedDetailAction struct {
	page *rod.Page
}

func NewFeedDetailAction(page *rod.Page) *FeedDetailAction {
	return &FeedDetailAction{page: page}
}

// ========== 主要业务逻辑 ==========

func (f *FeedDetailAction) GetFeedDetail(ctx context.Context, feedID, xsecToken string, loadAllComments bool, config CommentLoadConfig) (*FeedDetailResponse, error) {
	return f.GetFeedDetailWithConfig(ctx, feedID, xsecToken, loadAllComments, config)
}

func (f *FeedDetailAction) GetFeedDetailWithConfig(ctx context.Context, feedID, xsecToken string, loadAllComments bool, config CommentLoadConfig) (*FeedDetailResponse, error) {
	config = config.normalize()

	page := f.page.Context(ctx).Timeout(10 * time.Minute)
	url := makeFeedDetailURL(feedID, xsecToken)

	logrus.Infof("打开 feed 详情页: %s", url)
	logrus.Infof("配置: 点击更多=%v, 回复阈值=%d, 最大评论数=%d, 滚动速度=%s",
		config.ClickMoreReplies, config.MaxRepliesThreshold, config.MaxCommentItems, config.ScrollSpeed)

	// 使用retry-go处理页面导航和DOM稳定等待
	err := retry.Do(
		func() error {
			page.MustNavigate(url)
			waitFeedPageReady(page)
			return nil
		},
		retry.Attempts(3),
		retry.Delay(500*time.Millisecond),
		retry.MaxJitter(1000*time.Millisecond),
		retry.OnRetry(func(n uint, err error) {
			logrus.Debugf("页面导航重试 #%d: %v", n, err)
		}),
	)
	if err != nil {
		logrus.Errorf("页面导航失败: %v", err)
		return nil, err
	}
	humanize.Delay(ctx, humanize.AfterNavigate)

	if err := checkPageAccessible(page); err != nil {
		return nil, err
	}

	if loadAllComments {
		if err := f.loadAllCommentsWithConfig(ctx, page, config); err != nil {
			logrus.Warnf("加载全部评论失败: %v", err)
		}
	}

	// ctx 已取消时直接返回，避免在已取消的 page 上执行 MustEval 触发 panic
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return f.extractFeedDetail(page, feedID)
}

// ========== 评论加载器 ==========

type commentLoader struct {
	page   *rod.Page
	config CommentLoadConfig
	stats  *loadStats
	state  *loadState
}

type loadStats struct {
	totalClicked int
	totalSkipped int
	attempts     int
}

type loadState struct {
	lastCount      int
	lastScrollTop  int
	stagnantChecks int
}

func (f *FeedDetailAction) loadAllCommentsWithConfig(ctx context.Context, page *rod.Page, config CommentLoadConfig) error {
	loader := &commentLoader{
		page:   page,
		config: config,
		stats:  &loadStats{},
		state:  &loadState{},
	}

	return loader.load(ctx)
}

func (cl *commentLoader) load(ctx context.Context) error {
	maxAttempts := cl.calculateMaxAttempts()

	logrus.Info("开始加载评论...")
	scrollToCommentsArea(cl.page)
	humanize.Delay(ctx, humanize.BetweenScroll)

	// 检查是否没有评论
	if cl.checkNoComments() {
		return nil
	}

	for cl.stats.attempts = 0; cl.stats.attempts < maxAttempts; cl.stats.attempts++ {
		// 协作取消点：ctx 取消后干净退出，避免空转直到撞上 MustEval panic
		if err := ctx.Err(); err != nil {
			logrus.Infof("上下文已取消，停止加载评论: %v", err)
			return err
		}

		logrus.Debugf("=== 尝试 %d/%d ===", cl.stats.attempts+1, maxAttempts)

		if cl.checkComplete(ctx) {
			return nil
		}

		if cl.shouldClickButtons() {
			cl.clickButtonsWithRetry(ctx)
		}

		currentCount := getCommentCount(cl.page)
		cl.updateState(currentCount)

		if cl.shouldStopAtTarget(currentCount) {
			return nil
		}

		cl.performScroll(ctx)
		cl.handleStagnation(ctx)

		humanize.Delay(ctx, humanize.BetweenScroll)
	}

	cl.performFinalSprint(ctx)
	return nil
}

func (cl *commentLoader) calculateMaxAttempts() int {
	if cl.config.MaxCommentItems > 0 {
		return cl.config.MaxCommentItems * 3
	}
	return defaultMaxAttempts
}

func (cl *commentLoader) checkNoComments() bool {
	if checkNoCommentsArea(cl.page) {
		logrus.Infof("✓ 检测到无评论区域（这是一片荒地），跳过加载")
		return true
	}
	return false
}

func (cl *commentLoader) checkComplete(ctx context.Context) bool {
	if !checkEndContainer(cl.page) {
		return false
	}

	// 到底之后再展开一轮：评论区不用怎么滚就能到底时，循环第一轮就走到这里，
	// 主流程里的展开步骤根本没机会执行。点开了就先不算加载完，让下一轮重新判断
	// （展开会露出新的按钮）；一个都没点开就收工，避免被阈值跳过的按钮卡住。
	if cl.config.ClickMoreReplies && cl.clickButtonsWithRetry(ctx) > 0 {
		return false
	}

	currentCount := getCommentCount(cl.page)
	logrus.Infof("✓ 检测到 'THE END' 元素，已滑动到底部")
	humanize.Delay(ctx, humanize.BetweenScroll)
	logrus.Infof("✓ 加载完成: %d 条评论, 尝试次数: %d, 点击: %d, 跳过: %d",
		currentCount, cl.stats.attempts+1, cl.stats.totalClicked, cl.stats.totalSkipped)
	return true
}

func (cl *commentLoader) shouldClickButtons() bool {
	return cl.config.ClickMoreReplies && cl.stats.attempts%buttonClickInterval == 0
}

// clickButtonsWithRetry 展开当前页上的回复按钮，返回本次点开的个数。
func (cl *commentLoader) clickButtonsWithRetry(ctx context.Context) int {
	clicked, skipped := clickShowMoreButtonsSmart(ctx, cl.page, cl.config.MaxRepliesThreshold)
	if clicked == 0 && skipped == 0 {
		return 0
	}

	cl.stats.totalClicked += clicked
	cl.stats.totalSkipped += skipped
	logrus.Infof("点击'更多': %d 个, 跳过: %d 个, 累计点击: %d, 累计跳过: %d",
		clicked, skipped, cl.stats.totalClicked, cl.stats.totalSkipped)

	humanize.Delay(ctx, humanize.Reading)

	// 重试一轮
	clicked2, skipped2 := clickShowMoreButtonsSmart(ctx, cl.page, cl.config.MaxRepliesThreshold)
	if clicked2 > 0 || skipped2 > 0 {
		cl.stats.totalClicked += clicked2
		cl.stats.totalSkipped += skipped2
		logrus.Infof("第 2 轮: 点击 %d, 跳过 %d", clicked2, skipped2)
		humanize.Delay(ctx, humanize.Reading)
	}

	return clicked + clicked2
}

func (cl *commentLoader) updateState(currentCount int) {
	totalCount := getTotalCommentCount(cl.page)
	logrus.Debugf("当前评论: %d, 目标: %d", currentCount, totalCount)

	if currentCount != cl.state.lastCount {
		logrus.Infof("✓ 评论增加: %d -> %d (+%d)",
			cl.state.lastCount, currentCount, currentCount-cl.state.lastCount)
		cl.state.lastCount = currentCount
		cl.state.stagnantChecks = 0
	} else {
		cl.state.stagnantChecks++
		if cl.state.stagnantChecks%5 == 0 {
			logrus.Debugf("评论停滞 %d 次", cl.state.stagnantChecks)
		}
	}
}

func (cl *commentLoader) shouldStopAtTarget(currentCount int) bool {
	// 如果未设置最大评论数，或者还未达到目标，继续加载
	if cl.config.MaxCommentItems <= 0 {
		return false
	}

	// 如果已达到或超过目标评论数，立即停止
	if currentCount >= cl.config.MaxCommentItems {
		logrus.Infof("✓ 已达到目标评论数: %d/%d, 停止加载",
			currentCount, cl.config.MaxCommentItems)
		return true
	}

	return false
}

func (cl *commentLoader) performScroll(ctx context.Context) {
	currentCount := getCommentCount(cl.page)
	if currentCount > 0 {
		scrollToLastComment(cl.page)
		time.Sleep(400 * time.Millisecond) // 技术 settle：等 scrollIntoView 动画落位
	}

	largeMode := cl.state.stagnantChecks >= largeScrollTrigger
	pushCount := 1
	if largeMode {
		pushCount = 3 + rand.Intn(3)
	}

	_, scrollDelta, currentScrollTop := humanScroll(ctx, cl.page, cl.config.ScrollSpeed, largeMode, pushCount)

	if scrollDelta < minScrollDelta || currentScrollTop == cl.state.lastScrollTop {
		cl.state.stagnantChecks++
		if cl.state.stagnantChecks%5 == 0 {
			logrus.Debugf("滚动停滞 %d 次", cl.state.stagnantChecks)
		}
	} else {
		cl.state.stagnantChecks = 0
		cl.state.lastScrollTop = currentScrollTop
	}
}

func (cl *commentLoader) handleStagnation(ctx context.Context) {
	if cl.state.stagnantChecks >= stagnantLimit {
		logrus.Infof("停滞过多，尝试大冲刺...")
		humanScroll(ctx, cl.page, cl.config.ScrollSpeed, true, 10)
		cl.state.stagnantChecks = 0

		if checkEndContainer(cl.page) {
			currentCount := getCommentCount(cl.page)
			logrus.Infof("✓ 到达底部，评论数: %d", currentCount)
		}
	}
}

func (cl *commentLoader) performFinalSprint(ctx context.Context) {
	logrus.Infof("达到最大尝试次数，最后冲刺...")
	humanScroll(ctx, cl.page, cl.config.ScrollSpeed, true, finalSprintPushCount)

	currentCount := getCommentCount(cl.page)
	hasEnd := checkEndContainer(cl.page)
	logrus.Infof("✓ 加载结束: %d 条评论, 点击: %d, 跳过: %d, 到达底部: %v",
		currentCount, cl.stats.totalClicked, cl.stats.totalSkipped, hasEnd)
}

// ========== 按钮点击 ==========

func clickShowMoreButtonsSmart(ctx context.Context, page *rod.Page, maxRepliesThreshold int) (clicked, skipped int) {
	elements, err := page.Elements(".show-more")
	if err != nil {
		return 0, 0
	}

	replyCountRegex := regexp.MustCompile(`展开\s*(\d+)\s*条回复`)
	maxClick := maxClickPerRound + rand.Intn(maxClickPerRound)
	clickedInRound := 0

	for _, el := range elements {
		if clickedInRound >= maxClick {
			break
		}

		if !isElementClickable(el) {
			continue
		}

		text, err := el.Text()
		if err != nil {
			continue
		}

		if !isSafeExpandButton(el, text) {
			continue
		}

		if shouldSkipButton(text, maxRepliesThreshold, replyCountRegex) {
			skipped++
			continue
		}

		if clickElementWithHumanBehavior(ctx, page, el, text) {
			clicked++
			clickedInRound++
		}
	}

	return clicked, skipped
}

// expandNearbyReplies 展开视口附近的「展开 N 条回复」，返回本轮点开的个数。
// 限定在视口附近，避免 ScrollIntoView 把页面拽回顶部、与向下滚动互相抵消。
func expandNearbyReplies(ctx context.Context, page *rod.Page) int {
	elements, err := page.Elements(".show-more")
	if err != nil || len(elements) == 0 {
		return 0
	}

	maxClick := maxClickPerRound + rand.Intn(maxClickPerRound)
	clicked := 0

	for _, el := range elements {
		if clicked >= maxClick {
			break
		}

		if !isElementClickable(el) || !isNearViewport(page, el) {
			continue
		}

		text, err := el.Text()
		if err != nil {
			continue
		}

		if !isSafeExpandButton(el, text) {
			continue
		}

		if clickElementWithHumanBehavior(ctx, page, el, text) {
			clicked++
		}
	}

	return clicked
}

// isSafeExpandButton 判断 .show-more 是不是展开回复按钮。
func isSafeExpandButton(el *rod.Element, text string) bool {
	if !isExpandRepliesButton(text) {
		logrus.Debugf("跳过展开按钮：文案不匹配 %q", text)
		return false
	}

	if !hasReadableSize(el) {
		logrus.Debugf("跳过展开按钮：尺寸过小 %q", text)
		return false
	}

	return true
}

// 两种文案：「展开 N 条回复」，以及点开一次后不带数字的「展开更多回复」。
var expandRepliesTextRegex = regexp.MustCompile(`^展开\s*(\d+\s*条|更多)回复$`)

func isExpandRepliesButton(text string) bool {
	return expandRepliesTextRegex.MatchString(strings.TrimSpace(text))
}

// hasReadableSize 判断元素尺寸是否达到按钮的量级。
func hasReadableSize(el *rod.Element) bool {
	const minWidth, minHeight = 24, 10

	shape, err := el.Shape()
	if err != nil || len(shape.Quads) == 0 {
		return false
	}

	q := shape.Quads[0] // 四个角点，左上 (q0,q1) 右下 (q4,q5)
	return q[4]-q[0] >= minWidth && q[5]-q[1] >= minHeight
}

// isNearViewport 判断元素是否落在视口上下各一屏的范围内。上下各留一屏是为了重叠，
// 滚动后刚划出去的元素下一轮还能被捡回来。
func isNearViewport(page *rod.Page, el *rod.Element) bool {
	shape, err := el.Shape()
	if err != nil || len(shape.Quads) == 0 {
		return false
	}

	// quads 是相对视口的 CSS 像素
	top := shape.Quads[0][1]
	height := 720.0
	if res, err := page.Timeout(2 * time.Second).Eval(`() => window.innerHeight`); err == nil {
		if h := res.Value.Int(); h > 0 {
			height = float64(h)
		}
	}

	return top > -height && top < 2*height
}

func isElementClickable(el *rod.Element) bool {
	visible, err := el.Visible()
	if err != nil || !visible {
		return false
	}

	box, err := el.Shape()
	return err == nil && len(box.Quads) > 0
}

func shouldSkipButton(text string, threshold int, regex *regexp.Regexp) bool {
	if threshold <= 0 {
		return false
	}

	matches := regex.FindStringSubmatch(text)
	if len(matches) > 1 {
		if replyCount, err := strconv.Atoi(matches[1]); err == nil && replyCount > threshold {
			logrus.Debugf("跳过'%s'（回复数 %d > 阈值 %d）", text, replyCount, threshold)
			return true
		}
	}
	return false
}

func clickElementWithHumanBehavior(ctx context.Context, page *rod.Page, el *rod.Element, text string) bool {
	var clickSuccess bool

	// 使用retry-go进行点击操作重试
	err := retry.Do(
		func() error {
			// 滚动到元素
			if err := el.ScrollIntoView(); err != nil {
				return err
			}

			humanize.Delay(ctx, humanize.Reading)

			// 点击（humanize.Click 自己取落点并移动过去）
			if err := humanize.Click(el); err != nil {
				return err // 返回错误以触发重试
			}

			humanize.Delay(ctx, humanize.Reading)
			clickSuccess = true
			return nil
		},
		retry.Attempts(3),
		retry.Delay(100*time.Millisecond),
		retry.MaxJitter(200*time.Millisecond),
		retry.OnRetry(func(n uint, err error) {
			logrus.Debugf("点击重试 #%d: %s, 错误: %v", n, text, err)
		}),
	)

	if err != nil {
		logrus.Debugf("点击失败 '%s': %v", text, err)
		return false
	}

	if clickSuccess {
		logrus.Debugf("点击了'%s'", text)
	}

	return clickSuccess
}

// ========== 滚动相关 ==========

func humanScroll(ctx context.Context, page *rod.Page, speed string, largeMode bool, pushCount int) (bool, int, int) {
	beforeTop := getScrollTop(page)
	viewportHeight := 720
	if res, err := page.Timeout(2 * time.Second).Eval(`() => window.innerHeight`); err == nil {
		if h := res.Value.Int(); h > 0 {
			viewportHeight = h
		}
	}

	baseRatio := getScrollRatio(speed)
	if largeMode {
		baseRatio *= 2.0
	}

	scrolled := false
	actualDelta := 0
	currentScrollTop := beforeTop

	for i := 0; i < max(1, pushCount); i++ {
		scrollDelta := calculateScrollDelta(viewportHeight, baseRatio)
		smartScroll(page, scrollDelta)

		time.Sleep(150 * time.Millisecond) // 技术 settle：等滚动后懒加载渲染，再读 scrollTop

		currentScrollTop = getScrollTop(page)
		deltaThisTime := currentScrollTop - beforeTop
		actualDelta += deltaThisTime

		if deltaThisTime > 5 {
			scrolled = true
		}

		beforeTop = currentScrollTop

		if i < pushCount-1 {
			humanize.Delay(ctx, humanize.BetweenScroll)
		}
	}

	// 兜底：常规幅度没推动，加大力度再滚一次。
	// 不用 window.scrollTo：详情页评论在容器内滚动，window 的 scrollTop 恒为 0
	// （见 getScrollTop）。实测滚 window 推不动评论容器，读回来的位移也不是它的。
	if !scrolled && pushCount > 0 {
		smartScroll(page, float64(viewportHeight)*3)
		time.Sleep(400 * time.Millisecond) // 技术 settle：等滚动落位
		currentScrollTop = getScrollTop(page)
		actualDelta += currentScrollTop - beforeTop
		scrolled = actualDelta > 5
	}

	if scrolled {
		logrus.Debugf("滚动: %d -> %d (Δ%d, large=%v, push=%d)",
			beforeTop-actualDelta, currentScrollTop, actualDelta, largeMode, pushCount)
	}

	return scrolled, actualDelta, currentScrollTop
}

func getScrollRatio(speed string) float64 {
	switch speed {
	case "slow":
		return 0.5
	case "fast":
		return 0.9
	default: // normal
		return 0.7
	}
}

func calculateScrollDelta(viewportHeight int, baseRatio float64) float64 {
	scrollDelta := float64(viewportHeight) * (baseRatio + rand.Float64()*0.2)
	if scrollDelta < 400 {
		scrollDelta = 400
	}
	return scrollDelta + float64(rand.Intn(100)-50)
}

func scrollToCommentsArea(page *rod.Page) {
	logrus.Info("滚动到评论区...")

	// 先定位到评论区
	if el, err := page.Timeout(2 * time.Second).Element(".comments-container"); err == nil {
		_ = el.Timeout(2 * time.Second).ScrollIntoView()
	}
	// 等 scrollIntoView 动画落位
	time.Sleep(400 * time.Millisecond)

	// 触发一次小滚动，激活懒加载机制
	smartScroll(page, 100)
}

// smartScroll 向下滚动 delta 像素，触发评论区懒加载。
// 按滚轮格逐格发送，每格幅度小幅浮动、格间留间隔。
func smartScroll(page *rod.Page, delta float64) {
	// 指针落在评论滚动容器上，滚轮才只作用于评论区（否则会滚整页）
	moveToCommentScroller(page)

	for remain := delta; remain > 0; {
		notch := scrollNotchSize()
		if notch > remain {
			notch = remain
		}

		if err := page.Mouse.Scroll(0, notch, 1); err != nil {
			return
		}
		remain -= notch

		if remain > 0 {
			time.Sleep(scrollNotchInterval())
		}
	}
}

// scrollNotchSize 单格滚轮的幅度，围绕标准的 120px 浮动。
func scrollNotchSize() float64 {
	return 100 + rand.Float64()*40
}

// scrollNotchInterval 连续滚轮格之间的间隔。
func scrollNotchInterval() time.Duration {
	return time.Duration(20+rand.Intn(45)) * time.Millisecond
}

// commentScrollerSelectors 评论区滚动容器，按优先级排列。
// 滚动与测量位移必须指向同一个容器，因此共用这一份定义。
var commentScrollerSelectors = []string{".note-scroller", ".comments-container"}

// moveToCommentScroller 把指针移到评论滚动容器内；找不到则退回视口中心。
// 指针已在容器内时不再移动，避免重复落到同一点。
func moveToCommentScroller(page *rod.Page) {
	for _, sel := range commentScrollerSelectors {
		el, err := page.Timeout(2 * time.Second).Element(sel)
		if err != nil {
			continue
		}
		shape, err := el.Shape()
		if err != nil || len(shape.Quads) == 0 {
			continue
		}
		q := shape.Quads[0]
		left, top, right, bottom := q[0], q[1], q[4], q[5]

		if pos := page.Mouse.Position(); pos.X > left && pos.X < right && pos.Y > top && pos.Y < bottom {
			return
		}

		// 落点在容器中心附近随机偏移，不固定在几何中心
		cx, cy := (left+right)/2, (top+bottom)/2
		_ = humanize.MoveTo(page, proto.Point{
			X: cx + (rand.Float64()-0.5)*(right-left)*0.3,
			Y: cy + (rand.Float64()-0.5)*(bottom-top)*0.3,
		})
		return
	}
	// 视口读取不能用 MustEval：单篇超时/页面导航时 Must* 会 panic，
	// 并发批删里一篇的 panic 会带崩整个进程（2026-11-22 真实账号实测）。
	vw, vh := 1280.0, 720.0
	if res, err := page.Timeout(2 * time.Second).Eval(`() => ({w: window.innerWidth, h: window.innerHeight})`); err == nil {
		var vp struct {
			W float64 `json:"w"`
			H float64 `json:"h"`
		}
		if json.Unmarshal([]byte(res.Value.String()), &vp) == nil && vp.W > 0 && vp.H > 0 {
			vw, vh = vp.W, vp.H
		}
	}
	_ = humanize.MoveTo(page, proto.Point{X: vw / 2, Y: vh / 2})
}

func scrollToLastComment(page *rod.Page) {
	// 获取所有主评论元素
	elements, err := page.Timeout(2 * time.Second).Elements(".parent-comment")
	if err != nil || len(elements) == 0 {
		return
	}
	// 滚动到最后一个评论
	lastComment := elements[len(elements)-1]
	_ = lastComment.Timeout(2 * time.Second).ScrollIntoView()
}

// ========== DOM 查询 ==========

func getScrollTop(page *rod.Page) int {
	var result int

	// 使用retry-go来处理可能的DOM查询失败
	err := retry.Do(
		func() error {
			evalResult, eerr := page.Timeout(2*time.Second).Eval(`(sels) => {
				// 详情页的评论是在容器内滚动的，window 的 scrollTop 恒为 0，
				// 必须读实际滚动的那个容器；容器不可滚时才退回 window。
				for (const sel of sels) {
					const el = document.querySelector(sel);
					if (el && el.scrollHeight > el.clientHeight) {
						return el.scrollTop;
					}
				}
				return window.pageYOffset || document.documentElement.scrollTop || document.body.scrollTop || 0;
			}`, commentScrollerSelectors)
			if eerr != nil {
				return eerr
			}

			result = evalResult.Value.Int()
			return nil
		},
		retry.Attempts(3),
		retry.Delay(100*time.Millisecond),
		retry.MaxJitter(200*time.Millisecond),
		retry.OnRetry(func(n uint, err error) {
			logrus.Debugf("获取滚动位置重试 #%d: %v", n, err)
		}),
	)

	if err != nil {
		logrus.Warnf("获取滚动位置失败: %v", err)
		return 0 // 失败时返回0
	}

	return result
}

// forceScrollComments 直接用 JS 把评论容器的 scrollTop 往下推 px，返回实际推动量。
//
// 为什么需要它：2026-11-23 真实账号实测，批删主循环里的 humanScroll（鼠标滚轮）
// 在同一 page 删过几条评论后鼠标落点变化，滚轮只滚到 scrollTop≈16702 就推不动了，
// 而用户自己的楼中楼评论要到 scrollTop≈30853（第46轮）才加载进 DOM。结果评论数
// 连续几轮不增长、终检又只看到首屏，整篇 deleted=0 却显示删净。鼠标滚轮在遮挡层
// 下会失效，直接设容器 scrollTop 不受影响（独立探针实测能稳定推到 30853）。
// 滚动/测量共用 commentScrollerSelectors，绝不碰 window.scrollTo。
// expandVisibleRepliesJS 用 JS 点击视口附近的全部"展开更多回复"按钮，返回点击数。
// 楼中楼展开后才能撑大 scrollHeight、继续往下滚到深处评论。展开按钮是 Vue 普通
// click 处理器，JS click 有效（删除菜单才需要 isTrusted 的真实 CDP 事件）。
func expandVisibleRepliesJS(page *rod.Page) int {
	res, err := page.Timeout(3 * time.Second).Eval(`() => {
		// 不按视口过滤：用户自己的楼中楼回复常藏在页面很深的位置，其展开按钮
		// 不在当前视口；按视口过滤会永远点不到那一处，scrollHeight 撑不高、
		// 滚不到深处。实测点 DOM 前若干个（不限视口）才能把评论撑到 233 条。
		var bs = Array.from(document.querySelectorAll('.show-more')).slice(0, 3);
		var n = 0;
		bs.forEach(function (b) { try { b.click(); n++; } catch (e) {} });
		return n;
	}`)
	if err != nil {
		logrus.Debugf("expandVisibleRepliesJS 失败: %v", err)
		return 0
	}
	return res.Value.Int()
}

func forceScrollComments(page *rod.Page, px int) int {
	if px <= 0 {
		px = 700
	}
	res, err := page.Timeout(3 * time.Second).Eval(`(args) => {
		for (const sel of args.sels) {
			const el = document.querySelector(sel);
			if (el && el.scrollHeight > el.clientHeight) {
				const before = el.scrollTop;
				el.scrollTop = Math.min(before + args.px, el.scrollHeight - el.clientHeight);
				return el.scrollTop - before;
			}
		}
		return 0;
	}`, map[string]any{"sels": commentScrollerSelectors, "px": px})
	if err != nil {
		logrus.Debugf("forceScrollComments 失败: %v", err)
		return 0
	}
	return res.Value.Int()
}

func getCommentCount(page *rod.Page) int {
	var result int

	// 使用retry-go来处理可能的DOM查询失败
	err := retry.Do(
		func() error {
			// 使用 Go 获取评论元素
			elements, err := page.Timeout(2 * time.Second).Elements(".parent-comment")
			if err != nil {
				return err
			}
			result = len(elements)
			return nil
		},
		retry.Attempts(3),
		retry.Delay(100*time.Millisecond),
		retry.MaxJitter(200*time.Millisecond),
		retry.OnRetry(func(n uint, err error) {
			logrus.Debugf("获取评论计数重试 #%d: %v", n, err)
		}),
	)

	if err != nil {
		logrus.Warnf("获取评论计数失败: %v", err)
		return 0 // 失败时返回0
	}

	return result
}

// getTotalCommentCount 取笔记的评论总数，读 __INITIAL_STATE__ 里的
// interactInfo.commentCount，不依赖评论区文案。取不到返回 0。
func getTotalCommentCount(page *rod.Page) int {
	res, err := page.Eval(`() => {
		const m = window.__INITIAL_STATE__?.note?.noteDetailMap;
		if (!m) return "";
		for (const v of Object.values(m)) {
			const c = v?.note?.interactInfo?.commentCount;
			if (c !== undefined && c !== null) return String(c);
		}
		return "";
	}`)
	if err != nil {
		logrus.Debugf("获取总评论计数失败: %v", err)
		return 0
	}

	count, err := strconv.Atoi(strings.TrimSpace(res.Value.Str()))
	if err != nil {
		return 0
	}
	return count
}

func checkNoCommentsArea(page *rod.Page) bool {
	// 查找无评论区域
	noCommentsEl, err := page.Timeout(2 * time.Second).Element(".no-comments-text")
	if err != nil {
		// 未找到无评论元素，说明有评论或评论区正常
		return false
	}

	// 获取文本内容
	text, err := noCommentsEl.Text()
	if err != nil {
		return false
	}

	// 检查是否包含"这是一片荒地"等关键词
	text = strings.TrimSpace(text)
	return strings.Contains(text, "这是一片荒地")
}

func checkEndContainer(page *rod.Page) bool {
	var result bool

	// 使用retry-go来处理可能的DOM查询失败
	err := retry.Do(
		func() error {
			// 使用 Go 查找结束容器
			endEl, err := page.Timeout(2 * time.Second).Element(".end-container")
			if err != nil {
				// 未找到元素，说明未到底部
				result = false
				return nil
			}

			// 获取文本内容
			text, err := endEl.Text()
			if err != nil {
				result = false
				return nil
			}

			// 转换为大写并检查
			textUpper := strings.ToUpper(strings.TrimSpace(text))
			result = strings.Contains(textUpper, "THE END") || strings.Contains(textUpper, "THEEND")
			return nil
		},
		retry.Attempts(3),
		retry.Delay(100*time.Millisecond),
		retry.MaxJitter(200*time.Millisecond),
		retry.OnRetry(func(n uint, err error) {
			logrus.Debugf("检查结束容器重试 #%d: %v", n, err)
		}),
	)

	if err != nil {
		logrus.Warnf("检查结束容器失败: %v", err)
		return false // 失败时返回false
	}

	return result
}

// ========== 页面检查 ==========

// ErrFeedGone 表示笔记本身已经被删除/不存在（站点返回 404 跳板页），
// 不是加载失败，也不是"没删干净"——上层应当跳过这篇，不能让整批误报失败。
var ErrFeedGone = fmt.Errorf("笔记已删除或不可访问（网页端 404）")

// ErrRateLimited 是小红书风控页（error_code=300013 "Too many requests"）。
// 遇到它继续滚动/重试只会把账号限制得更久，必须立刻停并如实告诉用户。
var ErrRateLimited = fmt.Errorf("小红书安全限制 300013（Too many requests），请稍后再试或降低并发")

func checkPageAccessible(page *rod.Page) error {
	// 小红书对已删除/失效笔记不是渲染错误容器，而是直接 302 到 /404 跳板页，
	// 约 3 秒后自动跳回 explore 首页。等 waitFeedPageReady 的 8s 之后再查就晚了，
	// 只会看到首页壳，然后被误判成"状态树没就绪"反复重试。这里在导航后立刻短轮询。
	keywords := []string{
		"当前笔记暂时无法浏览", "该内容因违规已被删除", "该笔记已被删除",
		"内容不存在", "笔记不存在", "已失效", "私密笔记", "仅作者可见",
		"因用户设置，你无法查看", "因违规无法查看",
	}
	deadline := time.Now().Add(3500 * time.Millisecond)
	for {
		res, err := page.Timeout(1 * time.Second).Eval(`() => JSON.stringify({
			url: location.href,
			title: document.title,
			text: document.body ? (document.body.innerText || '').slice(0, 400) : '',
			wrapper: (function () {
				const el = document.querySelector('.access-wrapper, .error-wrapper, .not-found-wrapper, .blocked-wrapper');
				return el ? (el.innerText || '') : '';
			})(),
			hasNote: !!document.querySelector('.note-scroller, .comments-container, .interact-container')
		})`)
		if err == nil {
			var p struct {
				URL     string `json:"url"`
				Title   string `json:"title"`
				Text    string `json:"text"`
				Wrapper string `json:"wrapper"`
				HasNote bool   `json:"hasNote"`
			}
			if json.Unmarshal([]byte(res.Value.String()), &p) == nil {
				if strings.Contains(p.URL, "/404") || strings.Contains(p.URL, "errorCode=") ||
					strings.Contains(p.Title, "页面不见了") || strings.Contains(p.Text, "你访问的页面不见了") {
					return fmt.Errorf("%w: %s", ErrFeedGone, p.URL)
				}
				if strings.Contains(p.URL, "error_code=300013") || strings.Contains(p.Title, "安全限制") ||
					strings.Contains(p.Text, "Too many requests") || strings.Contains(p.Text, "300013") {
					return fmt.Errorf("%w: %s", ErrRateLimited, p.URL)
				}
				text := strings.TrimSpace(p.Wrapper)
				for _, kw := range keywords {
					if strings.Contains(text, kw) {
						logrus.Warnf("笔记不可访问: %s", kw)
						return fmt.Errorf("笔记不可访问: %s", kw)
					}
				}
				if text != "" {
					logrus.Warnf("笔记不可访问（未知原因）: %s", text)
					return fmt.Errorf("笔记不可访问: %s", text)
				}
				if p.HasNote {
					return nil // 正常笔记已渲染，不必再等
				}
			}
		}
		if time.Now().After(deadline) {
			return nil // 探测超时不当成失败，后续状态树读取会给出明确错误
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// ========== 数据提取 ==========

type noteDetailEntry struct {
	Note     FeedDetail  `json:"note"`
	Comments CommentList `json:"comments"`
}

// extractFeedDetail 从页面状态树读当前笔记详情 + 评论。
//
// 2026-11-22 实测：导航后 __INITIAL_STATE__ 约 1.4s 才出现，前 1s 页面 body 都还是空的；
// noteDetailMap 里还会短暂只有一个空 key（noteId 尚未写入）。旧实现用 MustEval + 3×200ms
// 重试着急、又只认 noteDetailMap[feedID] 精确 key，于是「无法获取初始状态数据」和
// 「feed ... not found in noteDetailMap」在真实批删里大面积误报。
// 现在：非 Must 的 Eval（导航中失败也能重试）、按 note.noteId 兜底匹配，
// 且只认本 feedID——绝不拿别的笔记的评论顶替，避免误删别人的评论。
func (f *FeedDetailAction) extractFeedDetail(page *rod.Page, feedID string) (*FeedDetailResponse, error) {
	var result string

	err := retry.Do(
		func() error {
			res, err := page.Eval(`() => {
				const s = window.__INITIAL_STATE__;
				const m = s && s.note && s.noteDetailMap;
				return m ? JSON.stringify(m) : "";
			}`)
			if err != nil {
				return err
			}
			result = res.Value.String()
			if result != "" && result != "{}" {
				return nil
			}
			return fmt.Errorf("无法获取初始状态数据")
		},
		retry.Attempts(3),
		retry.Delay(200*time.Millisecond),
		retry.MaxJitter(300*time.Millisecond),
		retry.OnRetry(func(n uint, err error) {
			logrus.Debugf("提取Feed详情重试 #%d: %v", n, err)
		}),
	)

	if err != nil {
		logrus.Debugf("提取Feed详情失败 feed=%s: %v；页面=%s", feedID, err, describeFeedPage(page))
		return nil, fmt.Errorf("提取Feed详情失败: %w", err)
	}

	if result == "" {
		return nil, errors.ErrNoFeedDetail
	}

	var noteDetailMap map[string]noteDetailEntry
	if err := json.Unmarshal([]byte(result), &noteDetailMap); err != nil {
		return nil, fmt.Errorf("failed to unmarshal noteDetailMap: %w", err)
	}

	noteDetail, exists := noteDetailMap[feedID]
	if !exists {
		// 站点偶尔用空串/undefined 做临时 key，内容里的 noteId 才是真相。
		// 只有 noteId 精确等于本 feed 才认；绝不退回"地图里第一条"，
		// 否则页面跳到别的笔记时会把别人的评论当成自己的删掉。
		for _, entry := range noteDetailMap {
			if entry.Note.NoteID == feedID {
				noteDetail, exists = entry, true
				break
			}
		}
	}
	if !exists {
		return nil, fmt.Errorf("feed %s not found in noteDetailMap；页面=%s", feedID, describeFeedPage(page))
	}

	return &FeedDetailResponse{
		Note:     noteDetail.Note,
		Comments: noteDetail.Comments,
	}, nil
}

// describeFeedPage 在状态读取失败时抓一份页面快照，直接写进日志/错误：
// 状态到底有没有、key 是什么、URL 有没有被风控跳走，一眼能看出来，不用再猜。
func describeFeedPage(page *rod.Page) string {
	res, err := page.Timeout(2 * time.Second).Eval(`() => {
		const s = window.__INITIAL_STATE__;
		const m = s && s.note && s.noteDetailMap;
		return JSON.stringify({
			url: location.href,
			title: document.title,
			state: !!s,
			map: !!m,
			keys: m ? Object.keys(m).slice(0, 6) : [],
			domComments: document.body ? document.querySelectorAll('.comment-item').length : -1
		});
	}`)
	if err != nil {
		return fmt.Sprintf("页面状态探测失败: %v", err)
	}
	return res.Value.String()
}

func makeFeedDetailURL(feedID, xsecToken string) string {
	return fmt.Sprintf("https://www.xiaohongshu.com/explore/%s?xsec_token=%s&xsec_source=pc_feed", feedID, xsecToken)
}
