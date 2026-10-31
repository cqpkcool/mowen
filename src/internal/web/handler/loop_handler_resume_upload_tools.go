package handler

// loop_handler_resume_upload_tools.go：上传整理那一趟（POST …/template-library/uploads）
// **真去调用工具**时用的那枚工具集（2026-10-27 用户裁定「可以设置需要调用哪些工具」）。
//
// 为什么适配器住在 handler 而不是 tplimport：
// tplimport 只认三件事（Specs / Allowed / Invoke，见 tplimport/sink.go 的 ToolSet）：注册表、
// ToolPolicy、沙箱、截断上限**一概不认识**。这一枚把那一整套收窄成那三件事，所以它必须住在
// 装配这一层——把它挪进 tplimport 就等于让那条循环自己去碰注册表，而它的口径是「不认识工具从哪来」。
//
// 三条承重口径：
//  1. **基座策略是 PolicyReadOnly**，不是 PolicyFull：这一趟是用户同步等着的一次文档整理，
//     产出只从那颗输出工具走，写文件/执行命令这类工具在这里没有任何正当用途。
//     用户在面板上勾了什么都不会把写类工具放进来——勾选只在只读那一档内再做减法。
//  2. **工作目录钉在会话目录**：模型真去 read_file 时读到的是这一趟自己的现场
//     （draft.html、cands.txt、pages/*.png 都在那棵目录里，由 tplsession 落的盘）。
//     沙箱仍是那两圈（员工工作目录 + `<数据根>/work`），这一枚只是把第一圈挪到会话目录。
//  3. 名单外的名字**不进 Specs**，而 tplimport 在真调用前还会再问一次 Allowed——那是给模型
//     硬调清单外的东西准备的那一句回灌文案，不是第二道执行闸（同一件事在两处各判一次，
//     迟早有一处漂）。

import (
	"mime/multipart"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/template/tplimport"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// resumeTplToolsOf 取 multipart 里那组工具名：可空、可重复、也可以用逗号挤在一格里。
//
// 三种写法都认的理由是**前端与手工探针会各写一种**：FormData.append('tools', n) 连发 N 次是
// 复选框最自然的形状，而 curl 试接口的人习惯 `tools=a,b`。两种算出来的名单必须相同，
// 否则「页面上勾了、curl 里没生效」这种假故障永远查不下去。
// 空白项直接丢：空串进名单只会让 Specs 少一颗却什么都不说明。
func resumeTplToolsOf(form *multipart.Form) []string {
	if form == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, v := range form.Value[resumeTplToolsField] {
		for _, part := range strings.Split(v, ",") {
			n := strings.TrimSpace(part)
			if n == "" || seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// toolSetNames 档案里那一格要念的名单。没开那一维时交 nil 而不是空切片：
// 档案读的人要能区分「这一趟压根没有工具」与「有工具但一个都没勾中」，
// 而 Record.Tools 带 omitempty，两者落盘形状相同才诚实。
func toolSetNames(set tplimport.ToolSet) []string {
	if set == nil {
		return nil
	}
	return set.Names()
}

// resumeTplTools 一趟上传整理的工具集，实现 tplimport.ToolSet。
type resumeTplTools struct {
	// reg 全仓唯一的工具注册表（按策略取规格、按名字执行）。
	reg tsvc.ToolRegistry
	// ctx 这一趟的沙箱：工作目录＝会话目录，第二圈＝<数据根>/work。
	ctx *tsvc.ToolContext
	// specs 已按「只读 + 白名单」过滤完的下发清单。构造时算一次：
	// 每一次模型调用都要用它，边走边筛会把顺序与内容都筛成不确定的。
	specs jsonx.Array
	// names 名单原文，只给「清单里没有它」那句回灌文案点名用。
	names []string
	// allowed names 的查表形状。
	allowed map[string]bool
	// outLimit / outRatio 工具输出截断上限与头部占比（**该员工的生效值**，不是全局缺省转抄）。
	outLimit int
	outRatio int
}

// newResumeTplTools 按 multipart 里勾中的名字造这一趟的工具集。
//
// selected 为空 ⇒ 返回 nil 接口（那一维**没开**，而不是「开着一颗都不给」）：旧客户端、e2e 夹具
// 与「没勾选」都走这一支，tplimport 那边 tools==nil 时下发清单与轮数形状与加这一维之前逐字节相同。
// 真一个工具都不要，用户不勾即可；勾了却一颗都不在注册表里，那是前端与注册表漂了，
// 下面 names 为空会让 Specs 只剩输出工具——形状仍然是「没开」，不会报死。
//
// ⚠ sessionDir 是空白时同样一律不开这一维（fail closed），这条是沙箱承重墙不是 defensive 装饰：
// 会话档案建不起来时 handler 只 WARN 而继续跑（文档照样整理完），那时 `sess.Dir()` 是空串，
// 而空串会一路走到 `services.resolveWorkingDir` 的 `filepath.Abs("")` —— 那回的是**服务进程的当前目录**，
// 本机就是 exe 旁边那一圈，也就是数据根。于是沙箱第一圈从「这一趟自己的会话目录」胖成整个数据根，
// 那句「密钥与业务库在圈外」（common/rootlayout.go）当场失效：勾中的 read_file 能读到 worker.db 与
// config.properties。宁可这一趟没有工具（档案里 Tools 为空，与「没勾」同形、诚实），
// 也不能让它换一个没人认领的根。
func newResumeTplTools(reg tsvc.ToolRegistry, effCfg cfg.ConfigService,
	sessionDir string, selected []string) tplimport.ToolSet {
	if reg == nil || len(selected) == 0 || strings.TrimSpace(sessionDir) == "" {
		return nil
	}
	keep := make(map[string]bool, len(selected))
	for _, n := range selected {
		if n != "" {
			keep[n] = true
		}
	}
	// 黑名单形状：注册表里**没被勾中**的那些一律拒绝。PolicyFilter 只有减法这一手，
	// 而勾中的那一格里还可能有写类工具——基座 PolicyReadOnly 会在它之上再挡一次。
	var denied []string
	var names []string
	for _, t := range reg.List() {
		if t == nil {
			continue
		}
		if !tsvc.PolicyReadOnly.Allow(t) {
			continue // 写类/执行类：连进名单的资格都没有
		}
		if keep[t.Name()] {
			names = append(names, t.Name())
		} else {
			denied = append(denied, t.Name())
		}
	}
	if len(names) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(names))
	for _, n := range names {
		allowed[n] = true
	}
	policy := tsvc.PolicyFilter(tsvc.PolicyReadOnly, denied)
	tctx := tsvc.OfConfig(sessionDir, effCfg)
	// 第二圈与附件目录：与画布那条主路同一只手（loop_session.go 里那两行 SetWorkRoot/SetUploadsDir）。
	// 少了这两行，工具只看得到会话目录那一圈，pdf_to_markdown 之类的附件解析会一律回「上传目录不可用」。
	if effCfg != nil {
		tctx.SetWorkRoot(effCfg.WorkDir())
		tctx.SetUploadsDir(effCfg.UploadsDir())
	}
	s := &resumeTplTools{
		reg:     reg,
		ctx:     tctx,
		specs:   reg.SpecsWithPolicy(policy),
		names:   names,
		allowed: allowed,
	}
	if effCfg != nil {
		s.outLimit = effCfg.ToolOutputLimit()
		s.outRatio = effCfg.ToolOutputMiddleRatio()
	}
	return s
}

// Specs 下发清单（已过滤）。
func (s *resumeTplTools) Specs() jsonx.Array { return s.specs }

// Allowed 名单内才放行。
func (s *resumeTplTools) Allowed(name string) bool { return s.allowed[name] }

// Names 名单原文。
func (s *resumeTplTools) Names() []string { return s.names }

// Invoke 执行一颗工具，回**要发给模型的那一段文本**。
//
// 注册表自己不抛异常：硬失败以 Ok=false + 一句中文原因回灌（registry.go:119），所以这里不判 Ok
// 也不造第二套失败文案——判据只有一处。截断按工具语义分型（终端/日志保头尾、文档保头），
// 与画布那条主路同一只手（default_agent_tools.go 的 execTool）。
//
// ⚠ 档案里那一份由 tplimport 直接记**截断后**的文本：会话目录存在的意义是「复盘这一趟问了什么」，
// 而模型下一轮读到的正是这一段。
func (s *resumeTplTools) Invoke(name string, args jsonx.Object) (string, error) {
	res := s.reg.Invoke(name, args, s.ctx)
	return buildmessage.TruncateToolOutput(res.Output, s.outLimit,
		buildmessage.ToolTruncateMode(name), s.outRatio), nil
}
