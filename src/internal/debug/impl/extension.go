package impl

import (
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// DefaultDebugExtension 默认调试扩展实现：持有探针列表，按方法名路由分发
// （等价于 grok-build 的 x.ai/debug/* 分发器）。
//
// 对应 Java DefaultDebugExtension。线程安全：用读写锁保护探针集与名称索引，
// Dispatch 走读锁（无锁读语义），Stop / Reload 走写锁。
type DefaultDebugExtension struct {
	enabled bool

	mu      sync.RWMutex
	probes  []spi.DebugProbe
	byName  map[string]spi.DebugProbe
	initial []spi.DebugProbe // 构造时的探针快照，Reload 据此重建（探针本身无状态，可安全复用）
}

// NewDefaultDebugExtension 构造扩展。nil 探针会被跳过；non-enabled 时仍注册探针，
// 但 Enabled() 返回 false（由上层在装配期根据 enabled 决定是否注册——此处沿用 Java 行为：
// 探针始终挂上，enabled 仅作对外标志；Java 中 enabled=false 时由调用方决定不装配，这里保持一致语义）。
func NewDefaultDebugExtension(enabled bool, probes []spi.DebugProbe) *DefaultDebugExtension {
	snapshot := make([]spi.DebugProbe, 0, len(probes))
	for _, p := range probes {
		if p != nil {
			snapshot = append(snapshot, p)
		}
	}
	e := &DefaultDebugExtension{
		enabled: enabled,
		byName:  make(map[string]spi.DebugProbe),
		initial: snapshot,
	}
	for _, p := range snapshot {
		e.byName[p.Name()] = p
	}
	e.probes = append(e.probes, snapshot...)
	return e
}

// Add 链式注册一个探针（构造后补充用）。对应 Java DefaultDebugExtension.add。
func (e *DefaultDebugExtension) Add(p spi.DebugProbe) *DefaultDebugExtension {
	if p != nil {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.probes = append(e.probes, p)
		e.byName[p.Name()] = p
	}
	return e
}

// Enabled 是否启用。
func (e *DefaultDebugExtension) Enabled() bool { return e.enabled }

// Start 启动：探针为无状态 / 惰性，无需额外启动动作；保留扩展点。对应 Java start()。
func (e *DefaultDebugExtension) Start() error { return nil }

// Stop 停止：清空探针集。对应 Java stop()。
func (e *DefaultDebugExtension) Stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.probes = nil
	e.byName = make(map[string]spi.DebugProbe)
}

// Reload 重建探针集：清空后按构造时的快照重新注册。对应 Java reload()。
func (e *DefaultDebugExtension) Reload() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.probes = nil
	e.byName = make(map[string]spi.DebugProbe)
	for _, p := range e.initial {
		e.probes = append(e.probes, p)
		e.byName[p.Name()] = p
	}
}

// Get 按名称取探针；不存在返回 nil。
func (e *DefaultDebugExtension) Get(name string) spi.DebugProbe {
	if name == "" {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.byName[name]
}

// All 全部已注册探针。
func (e *DefaultDebugExtension) All() []spi.DebugProbe {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]spi.DebugProbe, len(e.probes))
	copy(out, e.probes)
	return out
}

// Count 探针数量。
func (e *DefaultDebugExtension) Count() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.probes)
}

// Dispatch 按方法名路由分发。对应 Java dispatch。
func (e *DefaultDebugExtension) Dispatch(name string, args jsonx.Object) jsonx.Object {
	t0 := time.Now().UnixMilli()
	if name == "" {
		return withTiming(errObj("probe name required"), name, nil, t0)
	}
	p := e.Get(name)
	if p == nil {
		return withTiming(errObj("unknown debug probe: "+name), name, nil, t0)
	}
	if args == nil {
		args = jsonx.NewObject()
	}
	res, err := p.Run(args)
	o := jsonx.NewObject()
	o.Put("ok", res.Ok)
	o.Put("probe", name)
	o.Put("kind", p.Kind().String())
	if res.Ok {
		o.Put("data", res.Data)
	} else {
		o.Put("error", res.Error)
	}
	// 探针自身抛异常（Go 侧以 error 表达），兜底成失败 JSON——对应 Java 的 catch (Exception)。
	if err != nil {
		o = jsonx.NewObject()
		o.Put("ok", false)
		o.Put("probe", name)
		o.Put("error", errMsg(err))
	}
	return withTiming(o, name, p, t0)
}

// Status 扩展状态：启用标志、探针数量、探针清单（含元信息）。对应 Java status()。
func (e *DefaultDebugExtension) Status() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("enabled", e.enabled)
	o.Put("count", e.Count())
	arr := jsonx.NewArray()
	for _, p := range e.All() {
		arr = append(arr, p.Meta().ToJSON())
	}
	o.Put("probes", arr)
	return o
}

// withTiming 追加耗时（ms），并补齐 probe / kind 字段（若尚缺）。对应 Java withTiming。
func withTiming(o jsonx.Object, name string, p spi.DebugProbe, t0 int64) jsonx.Object {
	o.Put("ms", time.Now().UnixMilli()-t0)
	if !o.Has("probe") && name != "" {
		o.Put("probe", name)
	}
	if !o.Has("kind") && p != nil {
		o.Put("kind", p.Kind().String())
	}
	return o
}

// errObj 构造失败 JSON（不含 timing）。对应 Java err。
func errObj(msg string) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("ok", false)
	o.Put("error", msg)
	return o
}

func errMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
