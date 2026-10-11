package impl

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/subproc"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ============================================================
// grep 引擎 B：ripgrep(rg) 子进程包装
//
// 设计目标（对标 opencode / pi / hermes-agent / grok-build）：
//   - 优先用 rg 子进程：免费获得 .gitignore 语义、极速、多编码、`-C/-F/-i/--max-columns`；
//   - rg 不可用（未安装且未自举）时回退到 file_tools.go 的纯 Go 遍历（引擎 A），保证可移植；
//   - 输出保护：单行长行截断 + 总字节封顶 + 命中数封顶；
//   - 健壮性：硬超时 + 用户取消钩子；超时/取消返回已收集的部分结果；
//   - 零匹配引导：0 命中时跑 -i / --hidden --no-ignore / -F 三次 count-only 探测，给模型可操作提示。
//
// rg 二进制来源（优先级从高到低）：
//  1) 环境变量 MOWEN_RG_BIN 显式指定（指向任意 rg 可执行文件）；
//  2) 随程序分发的预编译二进制 <server.exe 目录>/.mowen/rg/rg.exe（已随部署放置）；
//  3) PATH 及 Windows 常见安装位置（cargo/scoop/winget）；
//  4) MOWEN_RG_BOOTSTRAP=1 时首次自动下载（默认关闭，避免意外网络出口/卡顿，失败静默回退纯 Go）。
// ============================================================

const (
	rgVersion           = "15.2.0"
	rgDefaultTimeoutSec = 30
	rgMaxLineLen        = 1000 // 单行长行截断，与 --max-columns 一致
	rgMaxTotalBytes     = 200 * 1024
)

var (
	rgOnce   sync.Once
	rgCached string // 空字符串表示本次进程内未找到/未装好 rg
)

// resolveRGPath 返回 rg 可执行文件路径；找不到且未开启自举则返回 ""（调用方回退纯 Go）。
func resolveRGPath() string {
	rgOnce.Do(func() {
		// 1) 显式覆盖（最高优先级）。
		if p := os.Getenv("MOWEN_RG_BIN"); p != "" && fileExists(p) {
			rgCached = p
			return
		}
		// 2) 随程序分发的预编译二进制：<exe 目录>/.mowen/rg/rg.exe。
		if p := bundledRG(); p != "" {
			rgCached = p
			return
		}
		// 3) PATH 及已知安装位置。
		rgCached = findRG()
		if rgCached == "" && os.Getenv("MOWEN_RG_BOOTSTRAP") == "1" {
			rgCached = bootstrapRG()
		}
	})
	return rgCached
}

// bundledRG 返回随程序分发的预编译 rg 路径：<可执行文件目录>/.mowen/rg/rg.exe。
// 该路径与 server.exe 同级，适合把 rg.exe 直接放在部署目录里随包发布。
func bundledRG() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	p := filepath.Join(filepath.Dir(exe), ".mowen", "rg", rgExeName())
	if fileExists(p) {
		return p
	}
	return ""
}

// findRG 在当前环境探测 rg（含 Windows 常见安装位置）。
func findRG() string {
	if p, err := exec.LookPath("rg"); err == nil && p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		home := os.Getenv("USERPROFILE")
		localApp := os.Getenv("LOCALAPPDATA")
		scoop := os.Getenv("SCOOP")
		if scoop == "" && home != "" {
			scoop = filepath.Join(home, "scoop")
		}
		var cands []string
		if home != "" {
			cands = append(cands, filepath.Join(home, ".cargo", "bin", "rg.exe"))
		}
		if scoop != "" {
			cands = append(cands, filepath.Join(scoop, "shims", "rg.exe"))
		}
		if localApp != "" {
			cands = append(cands, filepath.Join(localApp, "Microsoft", "WinGet", "Links", "rg.exe"))
		}
		for _, c := range cands {
			if fileExists(c) {
				return c
			}
		}
	}
	return ""
}

// ---- 自举下载（MOWEN_RG_BOOTSTRAP=1 时生效） ----

func rgExeName() string {
	if runtime.GOOS == "windows" {
		return "rg.exe"
	}
	return "rg"
}

func rgAssetName() (platform, ext string) {
	switch runtime.GOOS {
	case "windows":
		if runtime.GOARCH == "arm64" {
			return "aarch64-pc-windows-msvc", ".zip"
		}
		return "x86_64-pc-windows-msvc", ".zip"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "aarch64-apple-darwin", ".tar.gz"
		}
		return "x86_64-apple-darwin", ".tar.gz"
	default: // linux
		if runtime.GOARCH == "arm64" {
			return "aarch64-unknown-linux-gnu", ".tar.gz"
		}
		return "x86_64-unknown-linux-musl", ".tar.gz"
	}
}

func bootstrapRG() string {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	cacheDir = filepath.Join(cacheDir, "mowen", "rg")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return ""
	}
	target := filepath.Join(cacheDir, rgExeName())
	if fileExists(target) {
		return target
	}
	plat, ext := rgAssetName()
	url := fmt.Sprintf("https://github.com/BurntSushi/ripgrep/releases/download/%s/ripgrep-%s-%s%s",
		rgVersion, rgVersion, plat, ext)
	archive := filepath.Join(cacheDir, "rg-asset"+ext)
	if !downloadFile(url, archive, 20*time.Second) {
		return ""
	}
	defer os.Remove(archive)
	if !extractRG(archive, ext, target) {
		return ""
	}
	_ = os.Chmod(target, 0o755)
	return target
}

func downloadFile(url, dest string, timeout time.Duration) bool {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	f, err := os.Create(dest)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, err := io.Copy(f, resp.Body); err != nil {
		return false
	}
	return true
}

func extractRG(archive, ext, target string) bool {
	if ext == ".zip" {
		return extractZipRG(archive, target)
	}
	return extractTarGzRG(archive, target)
}

func extractZipRG(archive, target string) bool {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return false
	}
	defer zr.Close()
	for _, f := range zr.File {
		if filepath.Base(f.Name) == "rg.exe" {
			rc, err := f.Open()
			if err != nil {
				return false
			}
			ok := copyToFile(rc, target) == nil
			rc.Close()
			return ok
		}
	}
	return false
}

func extractTarGzRG(archive, target string) bool {
	f, err := os.Open(archive)
	if err != nil {
		return false
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		if filepath.Base(hdr.Name) == "rg" {
			return copyToFile(tr, target) == nil
		}
	}
	return false
}

func copyToFile(r io.Reader, target string) error {
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, r)
	return err
}

// ---- 参数与执行 ----

// rgOptions 汇总一次 grep 检索的所有参数。
type rgOptions struct {
	pattern    string
	root       string // 绝对搜索根
	glob       string
	filesOnly  bool
	ci         bool
	literal    bool
	context    int
	limit      int
	timeoutSec int
	hidden     bool
}

// buildRGArgs 把选项拼成 rg 参数。`--` 之后先是 pattern 再是 path，
// 这样即便 pattern 以 `-` 开头也不会被误判为 flag。
func buildRGArgs(o rgOptions) []string {
	a := []string{"--json", "--line-number", "--with-filename"}
	if o.hidden {
		a = append(a, "--hidden")
	}
	a = append(a, "--max-columns", strconv.Itoa(rgMaxLineLen), "--max-columns-preview")
	if o.ci {
		a = append(a, "--ignore-case")
	}
	if o.literal {
		a = append(a, "--fixed-strings")
	}
	if o.context > 0 {
		a = append(a, "-C", strconv.Itoa(o.context))
	}
	if o.glob != "" {
		a = append(a, "--glob", o.glob)
	}
	a = append(a, "--", o.pattern, o.root)
	return a
}

// rgMatch 一条已解析的匹配（已转成相对路径）。isContext 表示该行是 -C 上下文行而非命中行。
type rgMatch struct {
	rel        string
	line       int
	text       string
	isContext  bool
}

// runRG 用 rg 子进程执行检索。返回 (输出, fallback)：fallback=true 表示 rg 根本无法启动，
// 调用方应回退纯 Go 遍历。
func (t *grepTool) runRG(rg string, o rgOptions, ctx *services.ToolContext) (string, bool) {
	args := buildRGArgs(o)
	cctx, cancel := context.WithTimeout(context.Background(), time.Duration(o.timeoutSec)*time.Second)
	defer cancel()

	// 轮询用户取消信号；命中即取消底层 context（CommandContext 会杀掉 rg）。
	// 主流程结束后通过 close(done) 通知协程退出，避免“等待整个超时周期”式死等。
	done := make(chan struct{})
	pollStopped := make(chan struct{})
	go func() {
		defer close(pollStopped)
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-cctx.Done():
				return
			case <-ticker.C:
				if ctx.Cancelled() {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { close(done); <-pollStopped }()

	cmd := exec.CommandContext(cctx, rg, args...)
	subproc.NoConsole(cmd)
	cmd.WaitDelay = subprocDrainWait
	cmd.Dir = o.root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", true
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return "", true
	}

	matches, fileSet, scanned, _, limitHit, lineCapHit := parseRGStream(stdout, o, ctx, cancel)
	_ = cmd.Wait()

	aborted := ctx.Cancelled() || cctx.Err() == context.DeadlineExceeded
	rootRel := ctx.Rel(o.root)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("grep pattern=/%s/ root=%s  (rg)\n", o.pattern, rootRel))
	if aborted {
		reason := "已取消"
		if cctx.Err() == context.DeadlineExceeded {
			reason = fmt.Sprintf("超时（>%ds）", o.timeoutSec)
		}
		sb.WriteString(fmt.Sprintf("  （检索%s，以下为已收集的部分结果）\n", reason))
	} else {
		sb.WriteString(fmt.Sprintf("  扫描约 %d 个匹配\n", scanned))
	}

	if len(matches) == 0 {
		if aborted {
			sb.WriteString("（无结果）\n")
			return sb.String(), false
		}
		// 真实错误：rg 退出非 0 且有 stderr 信息（例如非法正则）。
		if stderrBuf.Len() > 0 {
			sb.WriteString("grep 执行出错: " + strings.TrimSpace(stderrBuf.String()) + "\n")
			return sb.String(), false
		}
		// 零匹配引导。
		if hint := t.zeroMatchProbe(rg, o, ctx); hint != "" {
			sb.WriteString("（无匹配）\n" + hint + "\n")
		} else {
			sb.WriteString("（无匹配）\n")
		}
		return sb.String(), false
	}

	if o.filesOnly {
		paths := make([]string, 0, len(fileSet))
		_ = fileSet
		for _, m := range matches {
			paths = append(paths, m.rel)
		}
		sb.WriteString(fmt.Sprintf("命中 %d 个文件：\n", len(paths)))
		for _, p := range paths {
			sb.WriteString(p + "\n")
		}
	} else {
		for _, m := range matches {
			if m.isContext {
				sb.WriteString(fmt.Sprintf("%s:%d: │ %s\n", m.rel, m.line, m.text))
			} else {
				sb.WriteString(fmt.Sprintf("%s:%d: %s\n", m.rel, m.line, m.text))
			}
		}
	}
	if limitHit {
		sb.WriteString(fmt.Sprintf("…（已截断，达到上限 %d 条或字节上限 %s）\n", o.limit, human(rgMaxTotalBytes)))
	}
	if lineCapHit {
		sb.WriteString(fmt.Sprintf("…（部分超长行已截断到 %d 字符）\n", rgMaxLineLen))
	}
	return sb.String(), false
}

// parseRGStream 解析 rg --json 输出流，做命中数封顶 / 总字节封顶 / 单行长行截断，
// 达到上限时通过 kill() 终止 rg 进程。
func parseRGStream(r io.Reader, o rgOptions, ctx *services.ToolContext, kill func()) (
	matches []rgMatch, fileSet map[string]bool, scanned, totalBytes int, limitHit, lineCapHit bool) {

	fileSet = make(map[string]bool)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // rg --json 单行可能含长 content

	var evt struct {
		Type string `json:"type"`
		Data struct {
			Path struct {
				Text string `json:"text"`
			} `json:"path"`
			LineNumber int `json:"line_number"`
			Lines      struct {
				Text string `json:"text"`
			} `json:"lines"`
		} `json:"data"`
	}

	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			continue
		}
		if evt.Type != "match" && evt.Type != "context" {
			continue
		}
		isCtx := evt.Type == "context"
		rel := ctx.Rel(evt.Data.Path.Text)
		text := strings.TrimRight(evt.Data.Lines.Text, "\n")
		if len(text) > rgMaxLineLen {
			text = text[:rgMaxLineLen] + " …"
			lineCapHit = true
		}
		if !isCtx {
			scanned++
		}
		if o.filesOnly {
			if !fileSet[rel] {
				fileSet[rel] = true
				matches = append(matches, rgMatch{rel: rel})
			}
		} else {
			matches = append(matches, rgMatch{rel: rel, line: evt.Data.LineNumber, text: text, isContext: isCtx})
		}
		totalBytes += len(rel) + len(text) + 16
		if scanned >= o.limit || totalBytes >= rgMaxTotalBytes {
			limitHit = true
			kill()
			break
		}
	}
	return matches, fileSet, scanned, totalBytes, limitHit, lineCapHit
}

// zeroMatchProbe 0 命中时跑代价极低的 count-only 探测，给出可操作提示。
func (t *grepTool) zeroMatchProbe(rg string, o rgOptions, ctx *services.ToolContext) string {
	probes := []struct {
		flags []string
		tmpl  string
	}{
		{[]string{"--ignore-case"}, "0 精确匹配，但发现 %d 处大小写不敏感匹配（如：%s）——可能是大小写问题，试试 case_insensitive=true。"},
		{[]string{"--hidden", "--no-ignore"}, "0 可见文件匹配，但发现 %d 处隐藏/被 .gitignore 忽略文件的匹配（如：%s）——这些默认被排除。"},
	}
	// 仅当 pattern 含正则元字符时，才建议用字面量匹配。
	if hasRegexMeta(o.pattern) {
		probes = append(probes, struct {
			flags []string
			tmpl  string
		}{[]string{"--fixed-strings"}, "0 正则匹配，但发现 %d 处字面量匹配（如：%s）——pattern 可能含正则元字符，需转义或设 literal=true。"})
	}
	for _, p := range probes {
		total, paths := countRGMatches(rg, o, p.flags, ctx)
		if total > 0 {
			shown := strings.Join(paths, ", ")
			if len(paths) > 5 {
				shown = strings.Join(paths[:5], ", ") + " …"
			}
			return fmt.Sprintf(p.tmpl, total, shown)
		}
	}
	return ""
}

// countRGMatches 用给定额外 flag 跑一次 count-only 检索，返回总命中数与前若干文件路径。
func countRGMatches(rg string, o rgOptions, extraFlags []string, ctx *services.ToolContext) (int, []string) {
	args := []string{"--count-matches", "--no-heading"}
	args = append(args, extraFlags...)
	if o.glob != "" {
		args = append(args, "--glob", o.glob)
	}
	args = append(args, "--", o.pattern, o.root)

	cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, rg, args...)
	subproc.NoConsole(cmd)
	cmd.WaitDelay = subprocDrainWait
	cmd.Dir = o.root
	out, err := cmd.Output()
	if err != nil {
		return 0, nil
	}
	total := 0
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// rg --count-matches 输出形如 "path:count"
		if idx := strings.LastIndex(line, ":"); idx > 0 {
			if n, e := strconv.Atoi(strings.TrimSpace(line[idx+1:])); e == nil {
				total += n
				paths = append(paths, line[:idx])
			}
		}
	}
	return total, paths
}

// subprocDrainWait 是「外部进程已经没了、但它的输出管道还被人握着」这段等待的上界。
// 规矩与 filesnap 的 gitDrainWait、browserexec 的 procDrainWait 同一条：
// exec.CommandContext 到点只 Kill 直接子进程，而 cmd.Wait() 还要等管道写端全部关闭才返回；
// 一个继承了 stdout 的孙子就能让「超时/已取消」那两句人话永远说不出口。
// 写成 var：用例要能把它调小来判「到点真的返回」，而不是真等满三秒。
var subprocDrainWait = 3 * time.Second

// hasRegexMeta 判断 pattern 是否包含正则元字符（用于决定是否提示「用字面量匹配」）。
func hasRegexMeta(s string) bool {
	return strings.ContainsAny(s, ".[](){}?*+^$|\\")
}
