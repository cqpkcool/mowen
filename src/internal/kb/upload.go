package kb

// 上传入库：把「一批文件」写成源目录里的一格子目录，再走整目录那条增量链。
//
// 为什么不另起一条「按内存字节入库」的路径：这条链上真正承重的是 Ingest 那四条口径
// （先删旧向量再写、台账排在向量之后、磁盘消失即剪枝、换地址整库重嵌）。在内存里再实现一遍
// 增量与剪枝，就是给同一批向量造第二个账本——两处各有一半的症状是「面板灌进去的篇数与节点
// 检索到的篇数永远对不上」，而这条域最贵的失效形态从来都是静默对不上，不是报错。
// 于是上传只做一件事：把文件放到扫描器看得见的地方。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrRejectedUpload 一次上传被退回、磁盘上一份都没动的统一错误类型，Message 是给人看的那句话。
//
// 与 ErrNotAvailable 同一形状、同一个理由：HTTP 那一头必须把「环境没就位」「用户能自己改好再传一次」
// 与「服务端 bug」分门别类。三者混成一个 500 的症状是用户去重启服务器，而真正要改的是一个文件名；
// 混成一个 400 则反过来——真 bug 被说成了参数问题，日志里就再没有线索了。
type ErrRejectedUpload struct{ Message string }

func (e *ErrRejectedUpload) Error() string { return e.Message }

// RejectedUpload 构造「整批退回、什么都没写盘」的错误。
func RejectedUpload(format string, args ...any) error {
	return &ErrRejectedUpload{Message: fmt.Sprintf(format, args...)}
}

// IsRejectedUpload 判断 err 是否为整批退回。
//
// 用 errors.As 而不是类型断言：与 IsUnavailable 同一条理由，中间任何一处包装都会让裸断言失效。
func IsRejectedUpload(err error) bool {
	var target *ErrRejectedUpload
	return errors.As(err, &target)
}

// UploadDirName 上传文件落在源目录里的子目录名。
//
// 落进子目录而不是直接落在源目录根上，是因为那份目录是用户自己的（缺省还是这个员工的工作目录，
// 画布产出的文件也住那儿）：面板替他放的东西必须一眼分得清。这不是洁癖——源目录里少一篇就剪一篇，
// 混在一起之后「这篇是我放的还是被谁删掉的」就无从回答了。
const UploadDirName = "kb-uploads"

// maxUploadNameLen 落盘文件名的长度上限（字节数，中文一个字三个字节，160 够放一份正常文档名）。
// 上限存在的理由是文件系统那边有 255 字节这一档，而超出的那一枚会在扫描侧变成一次读失败——
// 失败原因「文件名太长」出现在一篇 .md 的解析错误里，谁也想不到根因是名字。
const maxUploadNameLen = 160

// UploadedFile 一枚待入库的上传文件：客户端给的名字 + 内容。
type UploadedFile struct {
	Name string
	Data []byte
}

// UploadResult 一次「上传 + 入库」的完整产出。
type UploadResult struct {
	Base   *Base
	Ingest *IngestResult
	// Written 每枚文件落盘后的相对路径（正斜杠，给人看的），顺序与传入一致。
	// 面板逐枚点名是必要的：同名会覆盖，用户得知道自己刚传的那份顶掉了哪一份。
	Written []string
}

// IngestAt 带「向量库地址覆写」的入库入口（画布上那第七格的写侧落点）。
//
// 覆写只经 At 一处生效：面板与节点因此不可能各认一台 server。HTTP 侧自己拼 base URL 的那写法
// 会造出「面板灌进 A 台、节点检索 B 台」，而这条链上寻址错位的唯一表现是零召回。
func (s *Service) IngestAt(ctx context.Context, workerID, name, sourcePath, serverURLOverride string) (*Base, *IngestResult, error) {
	return s.At(serverURLOverride).Ingest(ctx, workerID, name, sourcePath)
}

// IngestUploadAt 把一批文件写进源目录的上传子目录，再按整目录增量入库。
//
// 三道顺序不能换：
//  1. 先判 Ready 再落盘——环境没就位时（纯 Go 二进制 / 向量库没应答）如果先把文件写进去，
//     用户重试一次就叠一份，而那次失败在界面上看起来像「传上去了但没索引」。
//  2. 整批校验通过之后才写第一枚。任一枚不合法就一句实话退回整批，一份都不落盘：
//     只挑能收的收会让用户以为「那五份都进去了」，而其中两份其实被格式挡在门外。
//  3. 落盘排在入库之前，且入库失败不回滚——已经写下的文件是用户放进目录的真东西，
//     下一次增量会正常收进它，回滚反而把用户的文件删了。
func (s *Service) IngestUploadAt(ctx context.Context, workerID, name, sourcePath, serverURLOverride string, files []UploadedFile) (*UploadResult, error) {
	svc := s.At(serverURLOverride)
	if ok, why := svc.Ready(); !ok {
		return nil, Unavailable("%s", why)
	}
	abs, err := resolveDir(sourcePath)
	if err != nil {
		// 目录那一格是用户填的，读不到就是他能改的一档，且此刻什么都没写盘——归进「退回」而不是 500。
		return nil, RejectedUpload("%s", err)
	}
	if len(files) == 0 {
		return nil, RejectedUpload("没有收到任何文件")
	}
	targets, err := svc.planUploads(abs, files)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(abs, UploadDirName), 0o755); err != nil {
		return nil, fmt.Errorf("创建上传子目录失败 %s: %v", filepath.Join(abs, UploadDirName), err)
	}
	written := make([]string, 0, len(targets))
	for _, t := range targets {
		if err := os.WriteFile(t.abs, t.data, 0o644); err != nil {
			return nil, fmt.Errorf("写入上传文件失败 %s: %v（已写下的那几份会由下一次入库正常收进）", t.rel, err)
		}
		written = append(written, t.rel)
	}
	base, res, err := svc.Ingest(ctx, workerID, name, abs)
	if err != nil {
		return nil, err
	}
	return &UploadResult{Base: base, Ingest: res, Written: written}, nil
}

// uploadTarget 一枚文件校验通过后的落点。
type uploadTarget struct {
	rel  string
	abs  string
	data []byte
}

// planUploads 整批校验并定名：任一枚不过就返回错误，调用方因此不会写盘。
func (s *Service) planUploads(root string, files []UploadedFile) ([]uploadTarget, error) {
	exts, _ := s.UploadPolicy()
	allowed := map[string]bool{}
	for _, e := range exts {
		allowed[e] = true
	}
	var bad []string
	out := make([]uploadTarget, 0, len(files))
	for _, f := range files {
		name, nerr := SafeUploadName(f.Name)
		if nerr != nil {
			bad = append(bad, nerr.Error())
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !allowed[ext] {
			bad = append(bad, fmt.Sprintf("「%s」：%s", name, s.rejectExt(ext, exts)))
			continue
		}
		if limit := s.uploadLimitFor(ext); int64(len(f.Data)) > limit {
			bad = append(bad, fmt.Sprintf("「%s」：超出单篇上限 %d 字节（实为 %d）——把这份拆小或调 %s",
				name, limit, len(f.Data), limitKeyOf(ext)))
			continue
		}
		abs := filepath.Join(root, UploadDirName, name)
		out = append(out, uploadTarget{rel: UploadDirName + "/" + name, abs: abs, data: f.Data})
	}
	if len(bad) > 0 {
		return nil, RejectedUpload("这批文件里有 %d 枚不能入库，已整批退回（一份都没有写盘）：%s",
			len(bad), strings.Join(bad, "；"))
	}
	return out, nil
}

// rejectExt 一句点名「为什么这枚不收」的话，带上当前的白名单现值。
//
// 清单必须从配置抄而不是写死：用户改过 ai.kb.includeExts 之后，一句背出来的旧清单会把人引去
// 检查一个根本没问题的文件。旧二进制格式单独补一句该怎么救（另存为哪一档），因为那是最常见的一档。
func (s *Service) rejectExt(ext string, exts []string) string {
	why := "扩展名不在入库白名单里（当前认 " + strings.Join(exts, " ") + "）"
	if ext == "" {
		why = "文件名没有扩展名（入库按扩展名选解析器）"
	}
	if modern, legacy := legacyOfficeTarget(ext); legacy {
		why += "；旧版 Office 二进制格式解析不了，请先另存为 " + modern
	}
	return why
}

// legacyOfficeTarget 旧二进制三件套 → 该另存成的现代格式。
func legacyOfficeTarget(ext string) (string, bool) {
	switch strings.ToLower(ext) {
	case ".doc":
		return ".docx", true
	case ".xls":
		return ".xlsx", true
	case ".ppt":
		return ".pptx", true
	}
	return "", false
}

// SafeUploadName 把客户端给的名字收成一枚能落盘的文件名。
//
// 唯一一处净化：浏览器多数只递 basename，但完整路径与 .. 都真的在野出现过（旧内核、被改过的客户端）。
// Base 之后只剩三种形状要挡：留点号那两枚（落盘会写进上传目录本身），超长名（文件系统那一头
// 有 255 字节一档，超出的那枚在扫描侧会变成一句读失败，而原因「文件名太长」谁也不会往名字上想），
// 以及 Windows 的保留设备名（见 isWinReservedBase——那一族才是本域唯一「写成功却没落盘」的静默）。
func SafeUploadName(raw string) (string, error) {
	n := filepath.Base(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")))
	if n == "." || n == ".." {
		return "", fmt.Errorf("文件名不合法（%q）", raw)
	}
	if len(n) > maxUploadNameLen {
		return "", fmt.Errorf("文件名过长（%d 字节，上限 %d 字节）", len(n), maxUploadNameLen)
	}
	if runtime.GOOS == "windows" && isWinReservedBase(n) {
		return "", fmt.Errorf("文件名 %q 是 Windows 保留设备名（写它会送进空设备、内容丢失），请改名后再传", n)
	}
	return n, nil
}

// isWinReservedBase 判一枚文件名在 Windows 上是否会被认成设备名（纯字符串判据，不含平台开关，
// 于是保留名那张表在任意宿主上都能被单测逐枚量到；调用方用 runtime.GOOS 决定要不要启用它）。
//
// 为什么非拦不可——这是本域唯一「写成功却没落盘」的一档：os.WriteFile 打 NUL 这一族时**返回 nil**，
// 字节被送进空设备，盘上没有、读回来是 0 长。症状不是报错而是面板报「这次写下 1 份 / 台账 +1」，
// 而那一篇下一次扫描读到空正文、记成 skipped——向量库里根本没有它。这正是这条链一路在消灭的
// 静默对不上。COM/LPT 那一族打不开会干净报错（落在写侧的 500，噪声大但不吞数据），CON 那一族更会
// 直接把读阻塞在控制台上；三种都归「用户改个文件名就能救」的一档，所以在落盘前整批退回、回 400。
//
// 判据形状按微软「Naming Files」那一条：设备名匹配在**第一个点号前**的基名上、大小写不敏感、
// 尾随空格会被剥掉（所以 "nul " 与 "nul.md" 与 "com1 .txt" 都算保留名）。CLOCK$ 一并列上：它同样被系统保留。
// 只在 Windows 启用不是洁癖——这些名字在 POSIX 下是合法文件名，无条件拦会断掉 mac/Linux 用户的正常上传。
//
// 那张表逐枚写开而不是拿前缀算术去凑（COM/LPT + 一位数字）：凑出来的判据对 "COM10" 与 "com1 " 这类
// 边界各有各的漏，而这一格唯一的读者是「改名重传」的人，漏一枚就是又一次静默。字面清单也才是
// 能被单测逐枚量到的形状。
func isWinReservedBase(name string) bool {
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(strings.TrimRight(base, " ")) {
	case "CON", "PRN", "AUX", "NUL", "CLOCK$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// uploadLimitFor 一枚上传文件的大小上限；媒体走比文本高两个数量级的那一档。
//
// 与 scan 那条（ingest.go）必须同一个判据：两处各判一次的症状是「面板放行了 30MB 的视频、
// 入库时它被记成 oversize 跳过」，界面上显示「上传成功 +1」，库里却什么都没有。
func (s *Service) uploadLimitFor(ext string) int64 {
	c := s.Config()
	if IsMediaExt(ext) {
		if c.MaxMediaBytes > 0 {
			return c.MaxMediaBytes
		}
		return DefaultConfig().MaxMediaBytes
	}
	if c.MaxFileBytes > 0 {
		return c.MaxFileBytes
	}
	return DefaultConfig().MaxFileBytes
}

// limitKeyOf 超限文案里该点名哪个配置键。
//
// 点名配置键而不是只报数字：用户要去改的是那一格，说「超出 2097152 字节」
// 他不知道去哪儿改；而两种文件对应两个键，指错键的症状是改了不生效。
func limitKeyOf(ext string) string {
	if IsMediaExt(ext) {
		return "ai.kb.maxMediaBytes"
	}
	return "ai.kb.maxFileBytes"
}

// UploadPolicy 上传这一族对外要照抄的两条口径：认哪些扩展名、单篇上限多少字节。
//
// 唯一出处是 Config（出厂值 ⇔ ai.kb.includeExts / ai.kb.maxFileBytes 同一份）。面板把清单抄进
// accept 属性就是第二个出处，症状是「改了配置，界面上还按旧清单拦人」。
// 未装配（nil 接收者）给出厂默认：读数与「真装配一份」时同源，不留 0 值陷阱。
func (s *Service) UploadPolicy() (exts []string, maxBytes int64) {
	c := s.Config()
	maxBytes = c.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = DefaultConfig().MaxFileBytes
	}
	seen := map[string]bool{}
	for _, e := range c.IncludeExts {
		if n := normExt(e); n != "" && !seen[n] {
			seen[n] = true
			exts = append(exts, n)
		}
	}
	if len(exts) == 0 {
		exts = append(exts, DefaultConfig().IncludeExts...)
	}
	return exts, maxBytes
}
