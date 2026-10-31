package handler

// 「无本地分支时初始化本地仓库」（N 组四条裁定，2026-09-23 取齐）：
//   ① 动作 = git init + 生成 .gitignore + 首次提交；
//   ② 忽略清单由 LLM 生成，先在弹窗预览、可编辑，用户确认后才落盘 —— 所以拆成
//      plan / apply 两个端点：plan 只问模型、一个字节都不写；apply 落盘用户改过的那份；
//   ③ 工作区已有 .gitignore 时只追加、原文不动；
//   ④ 量级闸门（3,000 文件 / 200 MB 以上不自动提议）—— 系统从不自动提议（入口永远是
//      用户点说明芯片），plan 把真实量级报出来，越线时弹层要显式警告后用户再确认。
//
// 模型来源与其它 AI 生成入口同一惯例：worker 的 modelConfig 优先，缺配回退默认；
// 没配模型时 409 MODEL_NOT_CONFIGURED，报错里带 provider/model，让用户知道去哪儿配。

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

const (
	// initGateFiles / initGateBytes 裁定 ④ 的量级闸门：超过就在 plan 回包里置 overGate。
	initGateFiles = 3000
	initGateBytes = int64(200) << 20
	// initWalkCap 遍历硬上界：目录远超闸门时不再精确计数（闸门早已触发），
	// 继续走只会让「打开弹窗等一份清单」变成「等一次全盘遍历」。
	initWalkCap = 50000
	// initSampleTop 进提示词的顶层条目数上限；initSampleExts 扩展名种类上限。
	initSampleTop  = 60
	initSampleExts = 30
	// initIgnoreMaxBytes 用户编辑后的忽略清单落盘上限（防手滑贴一整份日志进来）。
	initIgnoreMaxBytes = 64 << 10
)

func (h *FileHandler) registerInitRoutes(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p+"/:id/workspace/init-plan", h.workspaceInitPlan)
		r.Post(p+"/:id/workspace/init-apply", h.workspaceInitApply)
	}
}

// workspaceInitPlan 量级测量 + LLM 生成 .gitignore 预览。不写任何文件。
// 「已是仓库」的判据取「有提交」而非「有 .git」：上一次 apply 死在 init 之后、首次提交之前
// 时目录正是「有 .git 零提交」，禁掉它用户就再也补不了这一脚（apply 同样放行，见下）。
func (h *FileHandler) workspaceInitPlan(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	dir := h.dirFor(w)
	if names, _, isRepo := filesnap.ListBranches(dir); isRepo && len(names) > 0 {
		panic(common.ErrConflict("该工作区已经是 git 仓库，无需初始化。"))
	}
	h.requireGitBin()
	st := measureWorkspace(dir)
	if st.err != nil {
		panic(common.ErrBadRequest("工作区目录不可读：" + st.err.Error()))
	}
	cli, mc, cliErr := workerModelClient(w, h.owner)
	if cliErr != nil {
		panic(cliErr)
	}
	existing := existingIgnoreText(dir)
	cr, berr := buildmessage.Default().BuildRequest(
		[]clientmodel.ChatMessage{
			clientmodel.SystemMessage(gitignoreSystemPrompt()),
			clientmodel.UserMessage(gitignoreUserPrompt(dir, w.Name, st, existing)),
		},
		buildmessage.Request{
			Model: buildmessage.ModelSpec{Model: mc.Model, MaxTokens: 2048},
		},
	)
	if berr != nil {
		rethrow(berr, "构造忽略清单生成请求失败")
	}
	resp, chatErr := cli.Chat(cr)
	if chatErr != nil {
		rethrow(chatErr, "调用 LLM 失败")
	}
	ignore := cleanGitignore(resp.Content)
	if ignore == "" {
		panic(common.ErrInternal("模型没有产出可用的忽略清单（返回内容为空）。未写入任何文件，可直接重试。", nil))
	}
	data := jsonx.NewObject()
	data.Put("gitignore", ignore)
	data.Put("fileCount", st.files)
	data.Put("totalBytes", st.bytes)
	data.Put("truncated", st.truncated)
	data.Put("overGate", st.files > initGateFiles || st.bytes > initGateBytes)
	data.Put("gateFiles", initGateFiles)
	data.Put("gateBytes", initGateBytes)
	data.Put("hasIgnoreFile", existing != "")
	data.Put("modelProvider", mc.Provider)
	data.Put("modelName", mc.Model)
	data.Put("dir", dir)
	c.Ok(data)
	return nil
}

// workspaceInitApply 落盘用户确认（可能编辑过）的那份清单，并 init + 首次提交。
// 入参 gitignore 是弹窗里那一刻的**全文**——所见即所得，后端不再问模型。
//
// 半成功必须可重入：动作顺序定为「写忽略清单 → init → 首次提交」，前两步失败时各自留下的
// 残局（只多一个 .gitignore 文本 / 仓库建好但零提交）都不挡第三次点击 —— 「已是仓库」只禁
// **有提交**的目录，零提交的仓库正是「上次死在首次提交前」的样子，重跑 = 跳过 init 补齐提交。
// 若反过来先 init 再写清单，清单写失败会把用户永久卡在「已是仓库」门外。
func (h *FileHandler) workspaceInitApply(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ignore := cleanGitignore(c.Body().Str("gitignore"))
	if ignore == "" {
		panic(common.ErrBadRequest("忽略清单为空：请至少保留一行内容，或清空后重新生成。"))
	}
	if len(ignore) > initIgnoreMaxBytes {
		panic(common.ErrBadRequest("忽略清单过长（超过 " + strconv.Itoa(initIgnoreMaxBytes>>10) + " KB），请精简后再初始化。"))
	}
	dir := h.dirFor(w)
	names, _, isRepo := filesnap.ListBranches(dir)
	if isRepo && len(names) > 0 {
		panic(common.ErrConflict("该工作区已经是 git 仓库，无需初始化。"))
	}
	h.rejectWhileBusy(w.ID)
	s := h.requireGitBin()
	appended, err := mergeGitignore(dir, ignore)
	if err != nil {
		rethrow(err, "写入 .gitignore 失败")
	}
	if !isRepo {
		if err := s.InitRepo(dir); err != nil {
			rethrow(err, "git init 失败")
		}
	}
	branch, _ := filesnap.Branch(dir)
	if err := s.CommitAll(dir, "chore: initialize repository"); err != nil {
		// 仓库已经建出来了，只是首个提交没成 —— 如实分开报，别把半成功说成全失败；
		// 此刻目录是「零提交仓库」，重跑本端点（弹窗里的「确认初始化」还在）即可补齐。
		c.Fail(500, common.CodeInternal, "仓库已初始化，但首次提交失败："+err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().Put("branch", branch).Put("appended", appended))
	return nil
}

// workerModelClient 解析 worker 模型配置并构造客户端；失败返回可 panic 的 BizError。
func workerModelClient(w *daosvc.Worker, owner *WorkerHandler) (spi.ModelClient, cfg.ModelConfig, error) {
	mc, mcErr := resolveWorkerModelConfig(w, owner)
	if mcErr != nil {
		return nil, mc, common.WrapBizError(common.CodeModelNotConfigured,
			"解析员工模型配置失败："+mcErr.Error(), mcErr)
	}
	cli, cliErr := modelClientFactory(mc)
	if cliErr != nil {
		return nil, mc, common.WrapBizError(common.CodeModelNotConfigured,
			"初始化模型客户端失败（执行员工="+w.Name+"，provider="+mc.Provider+"，model="+mc.Model+"）："+cliErr.Error(), cliErr)
	}
	return cli, mc, nil
}

// existingIgnoreText 工作区已有 .gitignore 的原文（没有/读失败给空串）。
// 它进提示词（让模型只补差异）也决定 apply 时走追加还是新建。
func existingIgnoreText(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
}

// fmtHumanBytes 字节数 → 人话（进提示词与报错，别让用户自己除 1024）。
func fmtHumanBytes(n int64) string {
	switch {
	case n >= int64(1024)*1024*1024:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(int64(1024)*1024*1024))
	case n >= int64(1024)*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(int64(1024)*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}

// ------------------------------------------------------------ 量级测量

type wsStat struct {
	files     int
	bytes     int64
	truncated bool
	sample    []string // 顶层条目（目录带 /），供提示词采样
	exts      map[string]int
	err       error
}

// measureWorkspace 遍历工作区（跳过 .git），数文件、累计字节、采顶层清单与扩展名分布。
// 上界数的是**所有条目**（目录也算）而不是只数文件：只数文件的旧口径挡不住「巨量目录、
// 零星文件」的树（node_modules 深层半成品、工具缓存目录），那种树上闸门的计数永远是 0，
// 打开弹窗等一份预览会变成等一次全盘遍历。到界就停：闸门只需回答「这目录多大别自动提议」，
// 触发后继续走得不到精确值，truncated 如实报「下面这些是下限」。
func measureWorkspace(dir string) wsStat {
	return measureWorkspaceCap(dir, initWalkCap)
}

func measureWorkspaceCap(dir string, capEntries int) wsStat {
	st := wsStat{exts: map[string]int{}}
	if _, err := os.ReadDir(dir); err != nil {
		st.err = err
		return st
	}
	top := []string{}
	walked := 0
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p != dir && d.Name() == ".git" {
			// 目录形态跳过整棵；**文件形态也必须跳**——linked worktree/子模块的 .git 是一行
			// gitdir 指针（约几十字节文本），旧判据带 IsDir()，这种工作区里它会被数进量级、
			// 进顶层清单还喂进提示词（模型给一个 git 指针文件写忽略规则纯属胡来）。
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil || rel == "." {
			return nil
		}
		walked++
		if walked > capEntries {
			st.truncated = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			if !strings.Contains(rel, string(filepath.Separator)) && len(top) < initSampleTop {
				top = append(top, d.Name()+"/")
			}
			return nil
		}
		if !strings.Contains(rel, string(filepath.Separator)) && len(top) < initSampleTop {
			top = append(top, d.Name())
		}
		st.files++
		if fi, ferr := d.Info(); ferr == nil {
			st.bytes += fi.Size()
			if ext := strings.ToLower(filepath.Ext(p)); ext != "" && len(ext) <= 12 {
				st.exts[ext]++
			}
		}
		return nil
	})
	st.sample = top
	return st
}

// sampleText 把测量结果拼成提示词里的那段目录画像。
func (st wsStat) sampleText() string {
	var b strings.Builder
	b.WriteString("顶层条目（最多 " + strconv.Itoa(initSampleTop) + " 项）：\n")
	b.WriteString(strings.Join(st.sample, "  "))
	exts := make([]string, 0, len(st.exts))
	for e := range st.exts {
		exts = append(exts, e)
	}
	sort.Slice(exts, func(i, j int) bool {
		if st.exts[exts[i]] != st.exts[exts[j]] {
			return st.exts[exts[i]] > st.exts[exts[j]]
		}
		return exts[i] < exts[j]
	})
	if len(exts) > initSampleExts {
		exts = exts[:initSampleExts]
	}
	b.WriteString("\n\n扩展名分布（前 " + strconv.Itoa(initSampleExts) + " 种）：\n")
	for _, e := range exts {
		b.WriteString(e + " ×" + strconv.Itoa(st.exts[e]) + "\n")
	}
	return b.String()
}

// ------------------------------------------------------------ .gitignore 生成与合并

func gitignoreSystemPrompt() string {
	return "你是资深工程师，任务是根据目录画像生成一份 .gitignore 文件内容。\n" +
		"规则（硬性）：\n" +
		"1. 只输出文件内容本身：一行一条规则，不写解释、不用 markdown 代码块、不加引号。\n" +
		"2. 只忽略不该进版本库的东西：构建产物、依赖目录、本地缓存、日志、IDE 工作区文件、密钥/凭据类文件（如 .env、*.pem）。\n" +
		"3. 绝不忽略源代码、测试代码、文档与配置文件本体。\n" +
		"4. 结合目录画像里的实际条目给规则，不要堆与本项目无关的模板条目；常见语言/框架的产物目录（node_modules、dist、build、__pycache__、target、.venv 等）只在目录里真有这样生态的迹象时才写。\n" +
		"5. 行数控制在 60 行以内。"
}

func gitignoreUserPrompt(dir, workerName string, st wsStat, existing string) string {
	var b strings.Builder
	b.WriteString("我要把工作目录 " + filepath.Base(dir) + "（员工：" + workerName + "）初始化成 git 仓库。\n\n")
	b.WriteString(st.sampleText())
	if existing != "" {
		b.WriteString("\n\n该目录已有一份 .gitignore（内容如下，你只需给出**补充**条目，不要重复其中已有的规则）：\n")
		b.WriteString(existing)
	}
	b.WriteString(fmt.Sprintf("\n\n目录共 %d 个文件、约 %s。请输出 .gitignore 内容。\n",
		st.files, fmtHumanBytes(st.bytes)))
	return b.String()
}

// cleanGitignore 剥掉模型常见的 markdown 围栏与首尾空白，统一换行。
// 围栏按「块」摘取而不是判整段开头：提示词禁止解释文字，但模型常在围栏外带一句前言或尾注
// （"好的：```gitignore…"、闭合栏后又补话）—— 只认 s 开头的旧写法会让前言、裸 ``` 与尾注
// 整行漏进落盘的规则。开栏连同挤在它同一行的前言一起丢，正文取到闭合栏为止；
// 「正文在前、只补了尾栏」与「前言后开栏未闭合」形状不可判定，按后者口径取围栏之后。
func cleanGitignore(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if i := strings.Index(s, "```"); i >= 0 {
		if j := strings.Index(s[i:], "\n"); j >= 0 {
			body := s[i+j+1:] // 丢掉开栏行（含挤在同一行的前言与语言名）
			if k := strings.Index(body, "```"); k >= 0 {
				body = body[:k] // 闭合栏之后的尾注一并丢弃
			}
			s = body
		}
	}
	s = strings.TrimSpace(s)
	lines := make([]string, 0, 32)
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimRight(l, " \t")
		if strings.HasPrefix(t, "```") { // 正文里蹦出的多余围栏行：整行丢弃，规则里不会有反引号行
			continue
		}
		// 自废规则：清单无视自己 ⇒ add -A 颗粒无收，首次提交必死 "nothing to commit"
		// （git 2.39 实测），重入弹窗永远补不上这一脚。提示词规则 3 已禁「忽略配置文件本体」，
		// 模型违约是已知形态，这里确定性兜底；只判整行恰好等于这两种的形态，glob 语义不扩张。
		if t == ".gitignore" || t == "/.gitignore" {
			continue
		}
		lines = append(lines, t)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// mergeGitignore 裁定 ③：已有 .gitignore 时只追加、原文一个字节不动。
// 追加时跳过与原文逐行同义的条目（重复规则没有信息量，只会让文件越滚越长）。
// 返回 appended=true 表示走的是追加路径。
func mergeGitignore(dir, generated string) (bool, error) {
	path := filepath.Join(dir, ".gitignore")
	old, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return false, err
		}
		return false, os.WriteFile(path, []byte(generated+"\n"), 0o644)
	}
	have := map[string]bool{}
	for _, l := range strings.Split(string(old), "\n") {
		have[strings.TrimSpace(l)] = true
	}
	add := make([]string, 0, 16)
	for _, l := range strings.Split(generated, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || have[t] {
			continue
		}
		have[t] = true
		add = append(add, t)
	}
	if len(add) == 0 {
		return true, nil // 原文已覆盖全部建议条目：一个字都不用加
	}
	sep := "\n"
	if len(old) > 0 && !strings.HasSuffix(string(old), "\n") {
		sep = "\n\n"
	}
	block := sep + "# —— 由 mowen 仓库初始化补充 ——\n" + strings.Join(add, "\n") + "\n"
	f, ferr := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if ferr != nil {
		return true, ferr
	}
	defer f.Close()
	_, werr := f.WriteString(block)
	return true, werr
}
