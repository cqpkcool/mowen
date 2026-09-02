package impl

import (
	"path/filepath"
	"runtime"
	"time"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	toolservices "github.com/mowen/mowen-go/src/internal/tool/services"
)

// WorkerDebugSource 对应 Java WorkerDebugSource：从配置 / 工具注册表 / DAO 汇总快照。
//
// 所有取值都包了 try-catch（Go 侧以 panic-recover + error 判空）并降级为默认值 ——
// 调试接口在故障现场被调用，若自身因为某个子系统已经挂掉而抛异常，就失去了诊断价值。
type WorkerDebugSource struct {
	startedAt int64

	config    config.ConfigService
	tools     toolservices.ToolRegistry
	workers   services.IWorkersDao
	sessions  services.IWorkerSessionDao
	conv      services.IConversationDao
	mcp       spi.StatusProvider
	skills    spi.StatusProvider
}

// NewWorkerDebugSource 构造 worker 侧数据源。各参数均允许为 nil（对应字段降级）。
func NewWorkerDebugSource(config config.ConfigService,
	tools toolservices.ToolRegistry,
	workers services.IWorkersDao,
	sessions services.IWorkerSessionDao,
	conv services.IConversationDao,
	mcp spi.StatusProvider,
	skills spi.StatusProvider) spi.DebugSource {
	return &WorkerDebugSource{
		startedAt: time.Now().UnixMilli(),
		config:    config,
		tools:     tools,
		workers:   workers,
		sessions:  sessions,
		conv:      conv,
		mcp:       mcp,
		skills:    skills,
	}
}

// Health 服务健康快照。对应 Java health()。
func (s *WorkerDebugSource) Health() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("startedAt", s.startedAt)
	o.Put("uptimeMs", time.Now().UnixMilli()-s.startedAt)
	o.Put("host", safeStr(func() string { return s.config.Host() }))
	o.Put("port", safeInt(func() int { return s.config.Port() }))
	o.Put("rootDir", safeStr(func() string { return s.config.RootDir() }))
	o.Put("dbPath", safeStr(func() string { return s.config.DBPath() }))
	o.Put("workspace", safeStr(func() string { return s.config.Workspace() }))
	o.Put("defaultMode", safeStr(func() string { return s.config.DefaultMode() }))
	o.Put("maxLoopRounds", safeInt(func() int { return s.config.MaxLoopRounds() }))

	ws := s.allWorkers()
	enabledWorkers := 0
	sessionTotal := 0
	for _, w := range ws {
		if w.Enabled {
			enabledWorkers++
		}
		var c int
		func() {
			defer func() { _ = recover() }()
			c = s.sessions.CountByWorker(w.ID)
		}()
		sessionTotal += c
	}
	o.Put("workerCount", len(ws))
	o.Put("enabledWorkerCount", enabledWorkers)
	o.Put("sessionCount", sessionTotal)
	o.Put("toolCount", len(s.Tools()))

	// 进程侧观测值，排查内存 / 线程泄漏时够用（Go 无 JVM 概念，以下为近似映射）。
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	jvm := jsonx.NewObject()
	jvm.Put("heapUsedMb", m.Alloc/(1024*1024))      // 近似 Java (totalMemory-freeMemory)
	jvm.Put("heapMaxMb", m.Sys/(1024*1024))         // 近似 Java maxMemory（Go 无固定最大堆，以进程提交内存 Sys 作代理）
	jvm.Put("threadCount", runtime.NumGoroutine())  // 近似 Java Thread.activeCount()
	o.Put("jvm", jvm)

	o.Put("mcp", s.statusOrOffline(s.mcp))
	o.Put("skill", s.statusOrOffline(s.skills))
	return o
}

// Tools 全部已注册工具。对应 Java tools()。
func (s *WorkerDebugSource) Tools() []toolservices.Tool {
	if s.tools == nil {
		return nil
	}
	var list []toolservices.Tool
	func() {
		defer func() { _ = recover() }()
		list = s.tools.List()
	}()
	if list == nil {
		return nil
	}
	return list
}

// Sessions 活跃会话快照数组。对应 Java sessions()。
func (s *WorkerDebugSource) Sessions() jsonx.Array {
	arr := jsonx.NewArray()
	for _, w := range s.allWorkers() {
		var list []*services.WorkerSession
		func() {
			defer func() { _ = recover() }()
			list, _ = s.sessions.ListByWorker(w.ID)
		}()
		if list == nil {
			continue
		}
		for _, sess := range list {
			if sess == nil {
				continue
			}
			o := sess.ToJSON()
			o.Put("workerName", w.Name)
			o.Put("workerEnabled", w.Enabled)
			arr = append(arr, o)
		}
	}
	return arr
}

// DebugDir 连续调试落盘目录 <rootDir>/debug；未配置或不可用时返回 ""。对应 Java debugDir()。
func (s *WorkerDebugSource) DebugDir() string {
	if s.config == nil {
		return ""
	}
	rd := s.config.RootDir()
	if isBlank(rd) {
		return ""
	}
	return filepath.Join(rd, "debug")
}

// SamplingLogs LLM 采样日志快照（取自 sampling 表）。对应 Java samplingLogs()。
func (s *WorkerDebugSource) SamplingLogs(sessionID string, limit int) jsonx.Array {
	arr := jsonx.NewArray()
	if s.conv == nil || isBlank(sessionID) {
		return arr
	}
	if limit <= 0 {
		limit = 20
	}
	list, err := s.conv.ListSampling(sessionID, limit)
	if err == nil && list != nil {
		for _, l := range list {
			if l != nil {
				arr.Add(l.ToJSON())
			}
		}
	}
	return arr
}

// ------------------------------------------------------------ 内部工具

func (s *WorkerDebugSource) allWorkers() []*services.Worker {
	if s.workers == nil {
		return nil
	}
	var list []*services.Worker
	func() {
		defer func() { _ = recover() }()
		list, _ = s.workers.List()
	}()
	if list == nil {
		return nil
	}
	return list
}

func (s *WorkerDebugSource) statusOrOffline(p spi.StatusProvider) jsonx.Object {
	if p == nil {
		return offline()
	}
	return safeJSON(func() jsonx.Object { return p.Status() })
}

func offline() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("enabled", false)
	o.Put("note", "未装配")
	return o
}

// safeStr 取值，panic / 异常时降级为空串（对齐 Java safeStr）。
func safeStr(fn func() string) string {
	defer func() { _ = recover() }()
	return fn()
}

// safeInt 取值，panic / 异常时降级为 0（对齐 Java safeInt）。
func safeInt(fn func() int) int {
	defer func() { _ = recover() }()
	return fn()
}

// safeJSON 取值，panic / 异常时降级为空对象或带 error 的对象（对齐 Java safeJson）。
func safeJSON(fn func() jsonx.Object) jsonx.Object {
	defer func() { _ = recover() }()
	v := fn()
	if v == nil {
		return jsonx.NewObject()
	}
	return v
}
