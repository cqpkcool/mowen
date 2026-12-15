package browser

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/sirupsen/logrus"
	"github.com/xpzouying/headless_browser"
	"github.com/mowen/mowen-go/src/internal/xhs/core/cookies"
)

type browserConfig struct {
	// fingerprintSeed 固定指纹 seed；>0 时钉死，同账号每次同一套指纹。0 = 每次随机。
	fingerprintSeed int
	// proxy 代理地址；非空时启用。
	proxy string
}

type Option func(*browserConfig)

// WithProxy 设置代理（http/https/socks5）。空字符串视为不启用。
func WithProxy(proxy string) Option {
	return func(c *browserConfig) {
		c.proxy = proxy
	}
}

// WithFingerprintSeed 设置 seed，seed<=0 视为未设，回退每次随机。
func WithFingerprintSeed(seed int) Option {
	return func(c *browserConfig) {
		c.fingerprintSeed = seed
	}
}

// maskProxyCredentials masks username and password in proxy URL for safe logging.
func maskProxyCredentials(proxyURL string) string {
	u, err := url.Parse(proxyURL)
	if err != nil || u.User == nil {
		return proxyURL
	}
	cred := "***"
	if _, hasPassword := u.User.Password(); hasPassword {
		cred = "***:***"
	}
	// 直接在原串替换 userinfo，避免 url.String() 把 * 编码成 %2A（日志变乱码）。
	return strings.Replace(proxyURL, u.User.String()+"@", cred+"@", 1)
}

func NewBrowser(headless bool, options ...Option) *headless_browser.Browser {
	cfg := &browserConfig{}
	for _, opt := range options {
		opt(cfg)
	}

	// 优先复用系统 Chrome（省下载），找不到才回退内置浏览器。
	binPath, bundled, err := resolveBrowserBin()
	if err != nil {
		panic(fmt.Sprintf("浏览器不可用，拒绝启动: %v", err))
	}

	opts := []headless_browser.Option{
		headless_browser.WithHeadless(headless),
		headless_browser.WithLanguage("zh-CN"), // 面向小红书
	}
	if bundled {
		// 内置 CloakBrowser 认识 --fingerprint 系列 flag，给稳定指纹。
		opts = append(opts,
			headless_browser.WithFingerprint(""), // 空 = 按运行 OS 自动
			headless_browser.WithStealthJS(false),
			headless_browser.WithExtraFlags(map[string]string{"fingerprint-brand": "Chrome"}),
		)
	} else {
		// 系统 Chrome 不认识 --fingerprint flag：硬传会被小红书风控识别，
		// 导航时关页面，报 -32000 "Inspected target navigated or closed"。
		// 改用 stealthJS 做反爬伪装，不碰指纹 flag。
		logrus.Info("系统 Chrome 模式：跳过 CloakBrowser 指纹 flag，改用 stealthJS")
		opts = append(opts, headless_browser.WithStealthJS(true))
	}
	opts = append(opts, headless_browser.WithChromeBinPath(binPath))

	// 代理（由调用方经 Option 传入，env 读取放在入口层）。
	if cfg.proxy != "" {
		opts = append(opts, headless_browser.WithProxy(cfg.proxy))
		logrus.Infof("Using proxy: %s", maskProxyCredentials(cfg.proxy))
	}

	// 固定指纹 seed 只对内置 CloakBrowser 有意义（系统 Chrome 不认 fingerprint flag）。
	if bundled && cfg.fingerprintSeed > 0 {
		opts = append(opts, headless_browser.WithFingerprintSeed(cfg.fingerprintSeed))
		logrus.Infof("fingerprint seed pinned: %d", cfg.fingerprintSeed)
	}

	// 加载 cookies
	cookiePath := cookies.GetCookiesFilePath()
	cookieLoader := cookies.NewLoadCookie(cookiePath)

	if data, err := cookieLoader.LoadCookies(); err == nil {
		opts = append(opts, headless_browser.WithCookies(string(data)))
		logrus.Debugf("loaded cookies from filesuccessfully")
	} else {
		logrus.Warnf("failed to load cookies: %v", err)
	}

	return headless_browser.New(opts...)
}
