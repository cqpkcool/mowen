package xiaohongshu

import (
	"time"

	"github.com/go-rod/rod"
	"github.com/sirupsen/logrus"
)

// feedReadyTimeout 等待详情页关键容器的上限，超时不算失败。
const feedReadyTimeout = 8 * time.Second

// feedReadySelectors 详情页已出结果的判据：正常笔记容器，或 checkPageAccessible 认的错误容器。
const feedReadySelectors = ".interact-container, .note-scroller, " +
	".access-wrapper, .error-wrapper, .not-found-wrapper, .blocked-wrapper"

// waitFeedPageReady 等待 feed 详情页可用：load 事件 + 关键容器出现，不要求整页 DOM 静止。
//
// 两步都必须有界：并发多页签时，同账号同时开多个详情页可能让某个页面的 load 事件
// 永远不来（请求被风控 hang 住）。旧版用无界 MustWaitLoad，叠加 page 的 10 分钟超时，
// 一个卡住的页签就能让整批 wg.Wait() 卡死十分钟、HTTP 永远不返回。
func waitFeedPageReady(page *rod.Page) {
	if err := page.Timeout(feedReadyTimeout).WaitLoad(); err != nil {
		logrus.Warnf("详情页 load 事件未在 %s 内到达，继续尝试: %v", feedReadyTimeout, err)
	}

	if _, err := page.Timeout(feedReadyTimeout).Element(feedReadySelectors); err != nil {
		// 没等到也继续，后续 Element 各自带轮询
		logrus.Warnf("详情页关键容器未在 %s 内出现，继续尝试: %v", feedReadyTimeout, err)
	}
}
