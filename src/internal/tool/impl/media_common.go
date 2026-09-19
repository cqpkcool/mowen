package impl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ─────────────────────────────────────────────────────────── ffmpeg 探测

const ffmpegHint = "未找到 ffmpeg/ffprobe。请安装 FFmpeg 并将其加入 PATH，或放到 E:/tool/tool/ffmpeg/bin/ 下"

// findFFmpeg 探测 ffmpeg / ffprobe 可执行文件路径。
//
// 探测顺序：1) PATH；2) 常见安装位置（含 Windows 与本机 E:/tool/tool/ffmpeg）。
// 不硬编码单一路经，避免换机即失效（对齐 nuphus 的 ensure_ffmpeg_suite 探测链）。
func findFFmpeg() (ffmpeg, ffprobe string, err error) {
	if p, e := exec.LookPath("ffmpeg"); e == nil {
		ffmpeg = p
	}
	if p, e := exec.LookPath("ffprobe"); e == nil {
		ffprobe = p
	}
	if ffmpeg != "" && ffprobe != "" {
		return ffmpeg, ffprobe, nil
	}
	cands := []struct {
		path string
		kind string
	}{
		{`E:\tool\tool\ffmpeg\bin\ffmpeg.exe`, "ff"},
		{`E:\tool\tool\ffmpeg\bin\ffprobe.exe`, "fp"},
		{`C:\tool\ffmpeg\bin\ffmpeg.exe`, "ff"},
		{`C:\tool\ffmpeg\bin\ffprobe.exe`, "fp"},
		{`/e/tool/tool/ffmpeg/bin/ffmpeg`, "ff"},
		{`/e/tool/tool/ffmpeg/bin/ffprobe`, "fp"},
		{`/usr/bin/ffmpeg`, "ff"},
		{`/usr/bin/ffprobe`, "fp"},
		{`/usr/local/bin/ffmpeg`, "ff"},
		{`/usr/local/bin/ffprobe`, "fp"},
	}
	for _, c := range cands {
		if _, e := os.Stat(c.path); e == nil {
			if c.kind == "ff" && ffmpeg == "" {
				ffmpeg = c.path
			}
			if c.kind == "fp" && ffprobe == "" {
				ffprobe = c.path
			}
		}
	}
	if ffmpeg == "" || ffprobe == "" {
		return "", "", fmt.Errorf("%s（ffmpeg=%q ffprobe=%q）", ffmpegHint, ffmpeg, ffprobe)
	}
	return ffmpeg, ffprobe, nil
}

// runCmd 执行命令并捕获 stdout/stderr。ffmpeg 把进度写在 stderr，
// 仅在进程返回非 0 时才视为错误（stderr 尾部截取便于定位）。
func runCmd(name string, args ...string) (stdout, stderr string, err error) {
	cmd := exec.Command(name, args...)
	var so, se bytes.Buffer
	cmd.Stdout = &so
	cmd.Stderr = &se
	runErr := cmd.Run()
	stdout, stderr = so.String(), se.String()
	if runErr != nil {
		err = fmt.Errorf("%s 执行失败: %v\nstderr: %s", filepath.Base(name), runErr, tailStr(stderr, 1500))
	}
	return stdout, stderr, err
}

// runCmdCtx 执行命令并捕获 stdout/stderr，执行期间感知用户「停止」：
// 用户点停止（ToolContext.Cancelled()）时立即终止子进程，
// 使长耗时媒体处理（ffmpeg 转码/抽帧等）不再阻塞停止信号生效。
func runCmdCtx(tc *services.ToolContext, name string, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if tc != nil {
		go func() {
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if tc.Cancelled() {
						cancel()
						return
					}
				}
			}
		}()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	var so, se bytes.Buffer
	cmd.Stdout = &so
	cmd.Stderr = &se
	runErr := cmd.Run()
	stdout, stderr = so.String(), se.String()
	if runErr != nil {
		if tc != nil && tc.Cancelled() {
			return "", "", fmt.Errorf("%s 已取消（用户停止）", filepath.Base(name))
		}
		err = fmt.Errorf("%s 执行失败: %v\nstderr: %s", filepath.Base(name), runErr, tailStr(stderr, 1500))
	}
	return stdout, stderr, err
}

func tailStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// ─────────────────────────────────────────────────────────── 路径 / 结果 辅助

// mediaResolveInput 在工作目录沙箱内解析输入文件。
func mediaResolveInput(ctx *services.ToolContext, raw string) (abs, rel string, err error) {
	if ctx == nil {
		return "", "", fmt.Errorf("缺少执行上下文（未绑定工作目录）")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("路径参数不能为空")
	}
	abs, err = ctx.Resolve(raw)
	if err != nil {
		return "", "", err
	}
	return abs, ctx.Rel(abs), nil
}

// mediaResolveOutput 在工作目录沙箱内解析输出路径，并校验扩展名白名单。
func mediaResolveOutput(ctx *services.ToolContext, raw string, allowedExts []string) (abs, rel string, err error) {
	if ctx == nil {
		return "", "", fmt.Errorf("缺少执行上下文（未绑定工作目录）")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("输出路径不能为空")
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(raw), "."))
	if len(allowedExts) > 0 && !containsStr(allowedExts, ext) {
		return "", "", fmt.Errorf("输出扩展名必须是 %s 之一", strings.Join(allowedExts, " / "))
	}
	abs, err = ctx.ResolveForWrite(raw)
	if err != nil {
		return "", "", err
	}
	return abs, ctx.Rel(abs), nil
}

// mediaCollectPaths 从参数里尽量宽容地收集路径数组。
//
// 容错点：模型可能把数组写成 JSON 数组文本 / 换行分隔 / 逗号分隔，
// 或把 key 写成 input_paths / inputs / paths / files 等别名。逐一兜住。
func mediaCollectPaths(args jsonx.Object, keys ...string) []string {
	if args == nil {
		return nil
	}
	for _, k := range keys {
		if !args.Has(k) {
			continue
		}
		v := args.Get(k)
		if arr := jsonx.ToArray(v); len(arr) > 0 {
			out := make([]string, 0, len(arr))
			for _, e := range arr {
				if s := strings.TrimSpace(jsonx.ToString(e)); s != "" {
					out = append(out, s)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		s := strings.TrimSpace(jsonx.ToString(v))
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "[") {
			if a := jsonx.ParseArray(s); len(a) > 0 {
				out := make([]string, 0, len(a))
				for _, e := range a {
					if ps := strings.TrimSpace(jsonx.ToString(e)); ps != "" {
						out = append(out, ps)
					}
				}
				if len(out) > 0 {
					return out
				}
			}
			continue
		}
		var out []string
		for _, line := range strings.Split(s, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.Contains(line, ",") && !strings.Contains(line, " ") {
				for _, p := range strings.Split(line, ",") {
					if ps := strings.TrimSpace(p); ps != "" {
						out = append(out, ps)
					}
				}
			} else {
				out = append(out, line)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func containsStr(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func mediaFileSize(path string) int64 {
	if fi, e := os.Stat(path); e == nil {
		return fi.Size()
	}
	return 0
}

// jsonResult 把结果结构序列化为带缩进的 JSON，作为给模型的工具回执。
func jsonResult(v any) string {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// mb 把字节数格式化为易读字符串（供文本说明，结果仍以字节返回 JSON）。
func mb(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
}
