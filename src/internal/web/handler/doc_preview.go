package handler

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/subproc"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 文档预览：把 worker 工作区里的 Office / 富文本文档经 LibreOffice 转成 PDF，再交由前端 PDF.js 渲染。
// 已是 PDF 的直接流式返回；soffice 缺失时给明确错误，前端据此提示安装。
// 路径解析复用 FileHandler 的 fileCtxFor 沙箱（见 filesRaw），越权在 HTTP 层映射为 400。

// convertibleExts 可由 LibreOffice 转成 PDF 的源格式（小写、不含点）。
var convertibleExts = map[string]bool{
	"doc": true, "docx": true, "odt": true,
	"xls": true, "xlsx": true, "ods": true,
	"ppt": true, "pptx": true, "odp": true,
	"rtf": true,
}

// pdfConvertMu 串行化 LibreOffice 调用：LibreOffice 单用户画像锁在并发时互相打架，
// 一次只允许一个转换进程，避免 "profile locked" 报错。转换本身仅数秒，串行代价可接受。
var pdfConvertMu sync.Mutex

// detectLibreOffice 定位 soffice 可执行文件。优先环境变量，其次常见默认路径，最后 PATH 查找。
// 返回空串表示未安装。
func detectLibreOffice() string {
	if p := os.Getenv("MOWEN_LIBREOFFICE_BIN"); p != "" && existsPath(p) {
		return p
	}
	cands := []string{
		`C:\Program Files\LibreOffice\program\soffice.exe`,
		`C:\Program Files (x86)\LibreOffice\program\soffice.exe`,
		`/usr/bin/soffice`, `/usr/bin/libreoffice`,
		`/opt/libreoffice/program/soffice`,
	}
	for _, c := range cands {
		if existsPath(c) {
			return c
		}
	}
	if p, err := exec.LookPath("soffice"); err == nil {
		return p
	}
	if p, err := exec.LookPath("libreoffice"); err == nil {
		return p
	}
	return ""
}

// filesPdf 文档预览端点：GET /:id/files/pdf?path=<相对工作区路径>。
// 已是 PDF → 直传；Office/RTF → 经 LibreOffice 转 PDF（带缓存）；其余 → 400；soffice 缺失 → 501。
func (h *FileHandler) filesPdf(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	rel := c.Require("path", "path")
	abs, err := ctx.Resolve(rel)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		panic(common.ErrNotFound("文件不存在: " + ctx.Rel(abs)))
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(abs), "."))

	if ext == "pdf" {
		if info.Size() > maxRawFileBytes {
			panic(common.ErrBadRequest("PDF 过大，不支持预览（上限 30MB）: " + ctx.Rel(abs)))
		}
		content, rerr := os.ReadFile(abs)
		if rerr != nil {
			rethrow(rerr, "读取文件失败")
		}
		c.W.Header().Set("Cache-Control", "no-store")
		c.Write(200, "application/pdf", content)
		return nil
	}

	if !convertibleExts[ext] {
		panic(common.ErrBadRequest("不支持的文档格式，无法预览: " + ctx.Rel(abs)))
	}

	lo := detectLibreOffice()
	if lo == "" {
		// 后端没装 LibreOffice：给明确错误，前端据此提示用户在服务端机器安装。
		c.Fail(501, "LO_MISSING", "未检测到 LibreOffice，无法将文档转换为 PDF。请在服务端所在机器安装 LibreOffice（https://www.libreoffice.org）后重试。")
		return nil
	}

	pdfBytes, perr := convertToPDF(lo, abs, info, h.owner.config.RootDir())
	if perr != nil {
		panic(common.ErrInternal("文档转 PDF 失败: "+perr.Error(), perr))
	}
	c.W.Header().Set("Cache-Control", "no-store")
	c.Write(200, "application/pdf", pdfBytes)
	return nil
}

// convertToPDF 调用 LibreOffice headless 把 src 转成 PDF。带缓存：缓存键含源文件 size+mtime，
// 命中且存在则直接返回；否则转换并写回缓存（best-effort）。
func convertToPDF(lo, src string, srcInfo os.FileInfo, rootDir string) ([]byte, error) {
	cacheDir := filepath.Join(rootDir, "pdfcache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	cacheKey := fmt.Sprintf("%s__%d__%d.pdf", base, srcInfo.Size(), srcInfo.ModTime().UnixNano())
	cachePath := filepath.Join(cacheDir, cacheKey)

	if b, err := os.ReadFile(cachePath); err == nil {
		return b, nil
	}

	pdfConvertMu.Lock()
	defer pdfConvertMu.Unlock()
	// 持锁后二次检查：避免并发两条都落入转换。
	if b, err := os.ReadFile(cachePath); err == nil {
		return b, nil
	}

	outDir, err := os.MkdirTemp("", "mowen-lo-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outDir)

	// 独立 user profile：避免触碰 / 锁定用户默认画像，也隔离并发互相锁。
	// UserInstallation 必须是 file:/// 三段式 URI（Windows 下 file:///C:/...），否则 soffice 启动失败。
	profile := filepath.Join(outDir, "profile")
	cmd := exec.Command(lo,
		"--headless", "--norestore", "--nofirststartwizard",
		"-env:UserInstallation=file:///"+filepath.ToSlash(profile),
		"--convert-to", "pdf", "--outdir", outDir, src)
	// 把工作目录切到 soffice 所在目录，消除 "Could not find platform independent libraries" 警告与启动不确定性。
	cmd.Dir = filepath.Dir(lo)
	subproc.NoConsole(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	done := make(chan error, 1)
	go func() { done <- cmd.Run() }()
	select {
	case err := <-done:
		if err != nil {
			return nil, fmt.Errorf("soffice 退出错误: %v；stderr=%s", err, stderr.String())
		}
	case <-time.After(90 * time.Second):
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("soffice 转换超时（>90s）")
	}

	// LibreOffice 通常输出 <basename>.pdf；个别版本会带原扩展名 <src>.pdf。
	outPDF := filepath.Join(outDir, base+".pdf")
	b, err := os.ReadFile(outPDF)
	if err != nil {
		if b2, err2 := os.ReadFile(filepath.Join(outDir, filepath.Base(src)+".pdf")); err2 == nil {
			b = b2
		} else {
			return nil, fmt.Errorf("找不到转换产物 %s；stderr=%s", outPDF, stderr.String())
		}
	}
	// 写缓存（best-effort，失败不影响本次返回）。
	_ = os.WriteFile(cachePath, b, 0o644)
	return b, nil
}
