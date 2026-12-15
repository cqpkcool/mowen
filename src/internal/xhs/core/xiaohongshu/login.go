package xiaohongshu

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

type LoginAction struct {
	page *rod.Page
}

func NewLogin(page *rod.Page) *LoginAction {
	return &LoginAction{page: page}
}

// isRiskControlPage 识别小红书临时风控：账号被限流时 explore 会被跳到
// /website-login/captcha（"Security Verification / Requests too frequent"）或
// 安全限制页（error_code=300013）。此时 cookie 其实是有效的，只是被临时拦截；
// 旧代码只认头部 DOM 选择器，把风控误判成「未登录」，前端门禁便会无限弹二维码、
// 删除流程永远拿不到放行。必须识别成明确的 ErrRateLimited 如实上抛。
func isRiskControlPage(raw string) bool {
	for _, kw := range []string{
		"/website-login/captcha", "Security Verification", "Requests too frequent",
		"error_code=300013", "300013", "Too many requests", "安全限制",
	} {
		if strings.Contains(raw, kw) {
			return true
		}
	}
	return false
}

func (a *LoginAction) CheckLoginStatus(ctx context.Context) (bool, error) {
	// 加超时保护：只是查登录态的快速检查，不应无限挂（登录扫码的等待在 Login/WaitForLogin 里）
	pp := a.page.Context(ctx).Timeout(30 * time.Second)
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	// 风控页可能几百毫秒后才跳出来，短轮询几轮；同时双通道判登录，别只认头部 DOM。
	var lastRisk string
	for i := 0; i < 6; i++ {
		res, err := pp.Eval(`() => JSON.stringify({
			url: location.href,
			title: document.title,
			text: document.body ? (document.body.innerText || '').slice(0, 300) : '',
			domUser: !!document.querySelector('.main-container .user .link-wrapper .channel'),
			stateUser: (function () {
				const u = window.__INITIAL_STATE__ && window.__INITIAL_STATE__.user;
				const info = u && u.userInfo && u.userInfo.value !== undefined ? u.userInfo.value : (u && u.userInfo);
				return !!(info && !info.guest && (info.userId || info.user_id));
			})()
		})`)
		if err == nil {
			var st struct {
				URL       string `json:"url"`
				Title     string `json:"title"`
				Text      string `json:"text"`
				DomUser   bool   `json:"domUser"`
				StateUser bool   `json:"stateUser"`
			}
			if e := json.Unmarshal([]byte(res.Value.String()), &st); e == nil {
				lastRisk = st.URL + " " + st.Title + " " + st.Text
				if isRiskControlPage(lastRisk) {
					logrus.Warnf("登录检查命中风控页: %s", st.URL)
					return false, fmt.Errorf("%w: %s", ErrRateLimited, st.URL)
				}
				// 双通道：头部入口（旧判据）+ 页面状态里的真实登录用户。
				if st.DomUser || st.StateUser {
					return true, nil
				}
			}
		}
		if i < 5 {
			time.Sleep(400 * time.Millisecond)
		}
	}

	// 风控短轮询窗口内没出现风控页、也没识别到登录，才如实报未登录。
	return false, nil
}

// CurrentUser 当前登录用户的基础信息。
type CurrentUser struct {
	Nickname string `json:"nickname"`
	UserID   string `json:"userId"`
}

// CurrentUser 从当前页面的 __INITIAL_STATE__ 读取登录用户信息。
// 需在 CheckLoginStatus 之后调用：复用已加载的 explore 页，不做额外导航。
func (a *LoginAction) CurrentUser(ctx context.Context) (*CurrentUser, error) {
	pp := a.page.Context(ctx).Timeout(10 * time.Second)

	res, err := pp.Eval(`() => {
		const u = window.__INITIAL_STATE__ && window.__INITIAL_STATE__.user;
		const info = u && u.userInfo && u.userInfo.value !== undefined ? u.userInfo.value : (u && u.userInfo);
		if (!info || info.guest) return "";
		return JSON.stringify({nickname: info.nickname, userId: info.userId || info.user_id});
	}`)
	if err != nil {
		return nil, errors.Wrap(err, "read current user state failed")
	}

	raw := res.Value.String()
	if raw == "" {
		return nil, errors.New("current user not found in page state")
	}

	var user CurrentUser
	if err := json.Unmarshal([]byte(raw), &user); err != nil {
		return nil, errors.Wrap(err, "unmarshal current user failed")
	}

	return &user, nil
}

func (a *LoginAction) Login(ctx context.Context) error {
	pp := a.page.Context(ctx)

	// 导航到小红书首页，这会触发二维码弹窗
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	time.Sleep(2 * time.Second)

	if exists, _, _ := pp.Has(".main-container .user .link-wrapper .channel"); exists {
		return nil
	}

	pp.MustElement(".main-container .user .link-wrapper .channel")

	return nil
}

func (a *LoginAction) FetchQrcodeImage(ctx context.Context) (string, bool, error) {
	pp := a.page.Context(ctx)

	// 导航到小红书首页，这会触发二维码弹窗
	pp.MustNavigate("https://www.xiaohongshu.com/explore").MustWaitLoad()

	time.Sleep(2 * time.Second)

	if exists, _, _ := pp.Has(".main-container .user .link-wrapper .channel"); exists {
		return "", true, nil
	}

	src, err := pp.MustElement(".login-container .qrcode-img").Attribute("src")
	if err != nil {
		return "", false, errors.Wrap(err, "get qrcode src failed")
	}
	if src == nil || len(*src) == 0 {
		return "", false, errors.New("qrcode src is empty")
	}

	return *src, false, nil
}

func (a *LoginAction) WaitForLogin(ctx context.Context) bool {
	pp := a.page.Context(ctx)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			// 双通道：头部用户入口（旧判据）+ 页面状态里的真实登录用户。
			// 手机确认后有时弹层关了但头部还没重画，只看 DOM 会漏；
			// __INITIAL_STATE__.user.userInfo 一旦 guest=false 就是真登录。
			if el, err := pp.Element(".main-container .user .link-wrapper .channel"); err == nil && el != nil {
				return true
			}
			if res, err := pp.Eval(`() => {
				const u = window.__INITIAL_STATE__ && window.__INITIAL_STATE__.user;
				const info = u && u.userInfo && u.userInfo.value !== undefined ? u.userInfo.value : (u && u.userInfo);
				return !!(info && !info.guest && (info.userId || info.user_id));
			}`); err == nil && res.Value.Bool() {
				return true
			}
		}
	}
}
