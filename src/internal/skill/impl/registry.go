package impl

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// DefaultSkillRegistry Skill 默认注册表：聚合多个 SkillLoader、按 name 去重
// （保留更高优先级作用域）、提供查找/列举/状态/Tool 桥接。
// 对应 Java com.mowen.chatroom.skill.internal.DefaultSkillRegistry
// （grok-build 的 list_skills_with_plugins）。
type DefaultSkillRegistry struct {
	enabled  bool
	loaders  []spi.SkillLoader
	renderer spi.SkillRenderer

	mu      sync.Mutex
	byName  map[string]spi.Skill
	started bool
}

// NewDefaultSkillRegistry 构造注册表。对应 Java DefaultSkillRegistry.of(...)。
func NewDefaultSkillRegistry(enabled bool, loaders []spi.SkillLoader, renderer spi.SkillRenderer) *DefaultSkillRegistry {
	ls := make([]spi.SkillLoader, 0, len(loaders))
	for _, l := range loaders {
		if l != nil {
			ls = append(ls, l)
		}
	}
	if renderer == nil {
		renderer = &DefaultSkillRenderer{}
	}
	return &DefaultSkillRegistry{
		enabled:  enabled,
		loaders:  ls,
		renderer: renderer,
		byName:   map[string]spi.Skill{},
	}
}

func (r *DefaultSkillRegistry) Enabled() bool { return r.enabled }

// Start 启动加载（幂等）。对应 Java start()。
func (r *DefaultSkillRegistry) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		return
	}
	r.byName = map[string]spi.Skill{}
	if r.enabled {
		for _, loader := range r.loaders {
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						common.LogOf("DefaultSkillRegistry").Errorf("加载器失败: %v", rec)
					}
				}()
				for _, s := range loader.Load() {
					if s == nil {
						continue
					}
					// 注入统一渲染器
					if ds, ok := s.(*DefaultSkill); ok && ds.Info() != nil {
						s = NewDefaultSkill(ds.Info(), r.renderer)
					}
					ex, exists := r.byName[s.Name()]
					if !exists || s.Scope().HigherThan(ex.Scope()) {
						r.byName[s.Name()] = s
					}
				}
			}()
		}
	}
	r.started = true
}

// Stop 停止并清空。对应 Java stop()。
func (r *DefaultSkillRegistry) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byName = map[string]spi.Skill{}
	r.started = false
}

// Reload 停止后重新启动。对应 Java reload()。
func (r *DefaultSkillRegistry) Reload() {
	r.Stop()
	r.Start()
}

// All 去重后的全部 skill。对应 Java all()。
func (r *DefaultSkillRegistry) All() []spi.Skill {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]spi.Skill, 0, len(r.byName))
	for _, s := range r.byName {
		out = append(out, s)
	}
	return out
}

// Get 按 name 查找。对应 Java get(String)。
func (r *DefaultSkillRegistry) Get(name string) spi.Skill {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byName[name]
}

// Count skill 数量（去重后）。对应 Java count()。
func (r *DefaultSkillRegistry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byName)
}

// EnabledCount 已启用且允许模型调用的 skill 数量。对应 Java enabledCount()。
func (r *DefaultSkillRegistry) EnabledCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, s := range r.byName {
		if s.Enabled() && !s.DisableModelInvocation() {
			n++
		}
	}
	return n
}

// AllTools 桥接为 Mowen 内置 Tool（group=skill）。对应 Java allTools()。
func (r *DefaultSkillRegistry) AllTools() []tsvc.Tool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]tsvc.Tool, 0)
	for _, s := range r.byName {
		if s.Enabled() && !s.DisableModelInvocation() {
			out = append(out, NewSkillTool(s, r.renderer))
		}
	}
	return out
}

// Status 连接与工具清单状态（供 /api/skills 展示）。对应 Java status()。
func (r *DefaultSkillRegistry) Status() jsonx.Object {
	r.mu.Lock()
	defer r.mu.Unlock()
	o := jsonx.NewObject()
	o.Put("enabled", r.enabled)
	o.Put("started", r.started)
	o.Put("count", len(r.byName))
	n := 0
	for _, s := range r.byName {
		if s.Enabled() && !s.DisableModelInvocation() {
			n++
		}
	}
	o.Put("enabledCount", n)
	arr := jsonx.NewArray()
	for _, s := range r.byName {
		if s.Info() != nil {
			arr.Add(s.Info().ToJson())
		}
	}
	o.Put("skills", arr)
	return o
}
