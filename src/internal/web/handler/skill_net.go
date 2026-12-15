package handler

// 「从 URL 安装技能 / 查网上技能」的取数与拆包工具。
// 这一族接口会把用户给的地址真的发出去，所以 SSRF 防护是硬要求：
//   1. 每跳 URL（含重定向）都过 common.IsBlockedURL（scheme + 字面 host）；
//   2. 域名先自行解析，任一 A/AAAA 落在内网/回环/链路本地就整条拒掉，防 DNS rebinding；
//   3. 只允许 GET、单次下载封顶 8MB、重定向最多 5 跳、全程 25s 超时。
// 走 http.ProxyFromEnvironment 是为了兼容只配了代理才能出网的环境；因为代理本身就是
// 127.0.0.1，SSRF 判定放在「请求 URL」上而不是 DialContext 的拨号地址上。

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

const maxSkillDownload = 8 << 20 // 单份技能下载/落盘总量上限 8MB
const maxSkillZipFiles = 300     // zip 条目数上限，与 impl 的落盘上限同口径

var reGithubRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var reSkillID = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)

// assertPublicURL 是请求发出前唯一的安全闸门：字面 host + DNS 解析结果双判。
func assertPublicURL(raw string) error {
	if blocked, why := common.IsBlockedURL(raw); blocked {
		return fmt.Errorf("地址不可用：%s", why)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("地址不合法")
	}
	host := u.Hostname()
	if net.ParseIP(host) != nil {
		return nil // IP 字面量已由 IsBlockedHost 判过
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("域名解析失败：%v", err)
	}
	for _, a := range addrs {
		if common.IsBlockedHost(a.IP.String()) {
			return fmt.Errorf("域名解析到内网/回环地址，已拒绝访问")
		}
	}
	return nil
}

// skillHTTPClient 每跳重定向都重新过一遍闸门，避免 302 把请求带进内网。
func skillHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 25 * time.Second,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return fmt.Errorf("重定向次数过多")
			}
			return assertPublicURL(req.URL.String())
		},
	}
}

// fetchRemote 下载一个 http/https 资源；非 200 / 超长一律报错。
func fetchRemote(raw string) ([]byte, error) {
	if err := assertPublicURL(raw); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimSpace(raw), nil)
	if err != nil {
		return nil, fmt.Errorf("地址不合法：%v", err)
	}
	req.Header.Set("User-Agent", "mowen-skill-installer/1.0")
	resp, err := skillHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSkillDownload+1))
	if err != nil {
		return nil, fmt.Errorf("读取下载内容失败：%v", err)
	}
	if len(b) > maxSkillDownload {
		return nil, fmt.Errorf("下载内容超过 8MB 上限")
	}
	return b, nil
}

// skillFilesFromPayload 把下载结果拆成「技能目录内相对路径 → 内容」：
// 支持直接一份 SKILL.md、zip 安装包，以及 GitHub 仓库页（自动换成 raw 地址）。
func skillFilesFromPayload(body []byte, raw string) (map[string][]byte, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("下载内容为空")
	}
	u, _ := url.Parse(raw)
	path := strings.ToLower(u.Path)
	isZip := strings.HasSuffix(path, ".zip") ||
		(len(body) >= 4 && body[0] == 'P' && body[1] == 'K' && (body[2] == 3 || body[2] == 5 || body[2] == 7))
	if !isZip {
		return map[string][]byte{"SKILL.md": body}, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, fmt.Errorf("zip 包解析失败：%v", err)
	}
	out := map[string][]byte{}
	total := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if len(out) >= maxSkillZipFiles {
			return nil, fmt.Errorf("zip 包文件数超过 %d 上限", maxSkillZipFiles)
		}
		if f.UncompressedSize64 > uint64(maxSkillDownload) {
			return nil, fmt.Errorf("zip 条目过大：%s", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("读取 zip 条目失败：%v", err)
		}
		b, rerr := io.ReadAll(io.LimitReader(rc, maxSkillDownload+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, fmt.Errorf("读取 zip 条目失败：%v", rerr)
		}
		total += len(b)
		if total > maxSkillDownload {
			return nil, fmt.Errorf("zip 解压后超过 8MB 上限")
		}
		out[f.Name] = b
	}
	return out, nil
}

// githubRawURL 把 github.com/<owner>/<repo>/tree/<branch>/<path> 换成 raw 地址。
// 用户从网页复制仓库链接是很常见的输入，直接拿 HTML 当 SKILL.md 会装出一份垃圾。
func githubRawURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
		return "", false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 4 || (segs[2] != "tree" && segs[2] != "blob") {
		return "", false
	}
	branch, rest := segs[3], strings.Join(segs[4:], "/")
	if branch == "" || rest == "" {
		return "", false
	}
	tail := strings.TrimSuffix(rest, "/")
	if !strings.HasSuffix(strings.ToLower(tail), "/skill.md") && strings.ToLower(tail) != "skill.md" {
		tail += "/SKILL.md"
	}
	return "https://raw.githubusercontent.com/" + segs[0] + "/" + segs[1] + "/" + branch + "/" + tail, true
}

// installCandidates 把输入 URL 变成一组按优先级尝试的下载地址。
func installCandidates(raw string) []string {
	if u, ok := githubRawURL(raw); ok {
		return []string{u}
	}
	// skills.sh 的技能详情页（/s/<owner>/<repo>/<skillId>）也当安装链接用，
	// 直接下载 HTML 会装出一份没有 frontmatter 的垃圾。
	if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && strings.EqualFold(u.Hostname(), "skills.sh") {
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) >= 4 && segs[0] == "s" {
			source := segs[1] + "/" + segs[2]
			skillID := strings.Join(segs[3:], "/")
			if urls, uerr := onlineSkillURLs(source, skillID); uerr == nil {
				return urls
			}
		}
	}
	return []string{strings.TrimSpace(raw)}
}

// onlineSkillURLs 由 skills.sh 的检索结果拼出候选 raw 地址：不同仓库的分支与目录层级不统一，
// 逐个试到 200 为止；每个地址仍要过 assertPublicURL。
func onlineSkillURLs(source, skillID string) ([]string, error) {
	// 正则里允许点号，必须再单独挡掉 `..` 段：否则 "../etc" 也能拼出一条 raw 地址。
	if !reGithubRepo.MatchString(source) || !reSkillID.MatchString(skillID) ||
		strings.Contains(source, "..") || strings.Contains(skillID, "..") {
		return nil, fmt.Errorf("在线技能的仓库或技能 ID 不合法")
	}
	base := "https://raw.githubusercontent.com/" + source + "/"
	var out []string
	for _, branch := range []string{"main", "master"} {
		for _, prefix := range []string{"skills/", ""} {
			out = append(out, base+branch+"/"+prefix+skillID+"/SKILL.md")
		}
	}
	return out, nil
}

// onlineSkillSearch 代理 skills.sh 的检索接口，回包收敛成前端好用的扁平字段。
func onlineSkillSearch(query string, limit int) (jsonx.Array, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("搜索词不能为空")
	}
	if len(query) > 100 {
		return nil, fmt.Errorf("搜索词太长（上限 100 字）")
	}
	if limit < 1 || limit > 20 {
		limit = 10
	}
	endpoint := "https://skills.sh/api/search?q=" + url.QueryEscape(query) + "&limit=" + strconv.Itoa(limit)
	body, err := fetchRemote(endpoint)
	if err != nil {
		return nil, fmt.Errorf("网上技能检索失败：%v", err)
	}
	var raw struct {
		Skills []struct {
			ID       string `json:"id"`
			Source   string `json:"source"`
			SkillID  string `json:"skillId"`
			Name     string `json:"name"`
			Installs int    `json:"installs"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("网上技能检索回包解析失败：%v", err)
	}
	arr := jsonx.NewArray()
	for _, s := range raw.Skills {
		o := jsonx.NewObject()
		o.Put("id", s.ID)
		o.Put("source", s.Source)
		o.Put("skillId", s.SkillID)
		o.Put("name", s.Name)
		o.Put("installs", s.Installs)
		o.Put("pageUrl", "https://skills.sh/s/"+s.ID)
		arr.Add(o)
	}
	return arr, nil
}
