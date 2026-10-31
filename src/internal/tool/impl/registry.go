// Package impl 提供工具层的内置实现：进程内注册表与全部内置工具。
package impl

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// nameRe 工具名正则（对齐 Java ^[a-zA-Z0-9_-]+$）。
var nameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// ErrUserCancelled 用户中断信号（对齐 Java InterruptedException）。
var ErrUserCancelled = errors.New("工具执行被用户中断")

// DefaultToolRegistry 进程内注册表（对齐 Java DefaultToolRegistry）。
type DefaultToolRegistry struct {
	mu    sync.Mutex
	tools map[string]services.Tool
}

// NewDefaultToolRegistry 构造空注册表。
func NewDefaultToolRegistry() *DefaultToolRegistry {
	return &DefaultToolRegistry{tools: make(map[string]services.Tool)}
}

func (r *DefaultToolRegistry) Register(tool services.Tool) {
	if tool == nil || tool.Name() == "" {
		return
	}
	if !nameRe.MatchString(tool.Name()) {
		// 工具名不合法，忽略
		common.LogOf("ToolRegistry").Warnf("[warn] 工具名不合法，已忽略: %s", tool.Name())
		return
	}
	r.mu.Lock()
	r.tools[tool.Name()] = tool
	r.mu.Unlock()
}

func (r *DefaultToolRegistry) Get(name string) services.Tool {
	if name == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tools[name]
}

func (r *DefaultToolRegistry) List() []services.Tool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]services.Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

func (r *DefaultToolRegistry) ReplaceGroup(group string, tools []services.Tool) int {
	if group == "" {
		return 0
	}
	r.mu.Lock()
	// 先摘掉该分组下的旧工具，避免扩展 reload 后残留已失效的工具名
	for name, t := range r.tools {
		if t.Group() == group {
			delete(r.tools, name)
		}
	}
	n := 0
	if tools != nil {
		for _, t := range tools {
			if t == nil {
				continue
			}
			if t.Group() != group {
				common.LogOf("ToolRegistry").Warnf("[warn] 工具 %s 的分组是 %s，与目标分组 %s 不符，已忽略", t.Name(), t.Group(), group)
				continue
			}
			r.tools[t.Name()] = t
			n++
		}
	}
	r.mu.Unlock()
	return n
}

func (r *DefaultToolRegistry) Specs(readOnlyOnly bool) jsonx.Array {
	policy := services.ToolPolicy(services.PolicyFull)
	if readOnlyOnly {
		policy = services.PolicyReadOnly
	}
	return r.SpecsWithPolicy(policy)
}

func (r *DefaultToolRegistry) SpecsWithPolicy(policy services.ToolPolicy) jsonx.Array {
	if policy == nil {
		policy = services.PolicyFull
	}
	arr := jsonx.NewArray()
	for _, t := range r.List() {
		if !policy.Allow(t) {
			continue
		}
		arr.Add(t.Spec())
	}
	return arr
}

func (r *DefaultToolRegistry) Invoke(name string, args jsonx.Object, ctx *services.ToolContext) services.ToolResult {
	t0 := time.Now()
	r.mu.Lock()
	tool := r.tools[name]
	r.mu.Unlock()
	if tool == nil {
		msg := "未知工具: " + name + "。可用工具: " + strings.Join(r.names(), ", ")
		return services.NewToolResult(name, false, msg, time.Since(t0).Milliseconds())
	}
	if args == nil {
		args = jsonx.NewObject()
	}
	var out string
	var err error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("工具执行 panic: %v", rec)
			}
		}()
		out, err = tool.Execute(args, ctx)
	}()
	if err != nil {
		// 工具硬失败统一以 Ok=false 回灌；文案优先保留工具自带的友好描述。
		// 仅当错误文本读不出任何「失败/异常」含义（纯底层异常，如 connection refused）时，
		// 才补 "工具执行失败: " 前缀，避免把机器味异常直接甩给模型，也避免对已友好化的文案重复加前缀。
		msg := describeErr(err)
		if msg == "" {
			msg = err.Error()
		}
		if !looksLikeFriendlyToolMsg(msg) {
			msg = "工具执行失败: " + msg
		}
		return services.NewToolResult(name, false, msg, time.Since(t0).Milliseconds())
	}
	return services.NewToolResult(name, true, out, time.Since(t0).Milliseconds())
}

// looksLikeFriendlyToolMsg 判断错误文本是否已含有「失败/异常」含义。
// 工具层已用中文把异常翻译成可纠偏说明（如 "读取文件失败: ..."、"路径越权..."），
// 这类文案直接作为工具结果回灌即可，无需 registry 再补 "工具执行失败: " 前缀。
func looksLikeFriendlyToolMsg(msg string) bool {
	for _, kw := range []string{
		"失败", "错误", "无法", "不存在", "拒绝", "超时", "缺失", "无效",
		"不支持", "越界", "必填", "未找到", "中断", "已暂停", "终止", "取消",
		"越权", "占用", "权限", "未配置", "缺少", "异常", "受限", "禁用",
	} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

func (r *DefaultToolRegistry) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.tools))
	for name := range r.tools {
		out = append(out, name)
	}
	return out
}

// describeErr 把异常翻译成模型可纠偏的中文说明，避免把机器味异常直接甩给模型。
func describeErr(e error) string {
	if e == nil {
		return ""
	}
	msg := e.Error()
	if errors.Is(e, ErrUserCancelled) {
		return "工具执行被用户中断"
	}
	if os.IsNotExist(e) {
		return "文件或目录不存在: " + msg
	}
	if os.IsPermission(e) {
		return "没有访问权限（文件可能只读或被其他程序占用）: " + msg
	}
	if strings.Contains(msg, services.SandboxRejectPrefix) {
		return "路径越权：只能访问工作目录或公共工作目录（" + common.WorkDirName + "）之内的文件"
	}
	if strings.Contains(msg, "命令被安全策略拒绝") {
		return msg
	}
	if strings.Contains(msg, "超时") && strings.Contains(msg, "被终止") {
		return msg
	}
	return strings.TrimSpace(msg)
}
