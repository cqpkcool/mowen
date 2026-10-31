package common

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// DebugLog 连续调试落盘（对应 grok-build 的 firehose debug/<sid>.txt）。
//
// 通过 MOWEN_DEBUG_LOG 环境变量 / ai.debug.log 配置项 / --debugLog 启动参数开启；
// 开启后把 agent 单轮循环的关键生命周期事件以 JSONL 形式追加写入
// <rootDir>/debug/<sessionId>.log。每条事件带 ts / sessionId / type 与若干键值。
//
// 任何写入失败都静默吞掉，绝不阻断主链路。
type DebugLog struct {
	enabled bool
	dir     string
	mu      sync.Mutex
	files   map[string]*os.File // sessionID → 已打开的日志文件
	dirOnce sync.Once
}

// NewDebugLog 构造调试落盘器。rootDir 为空则禁用。
func NewDebugLog(enabled bool, rootDir string) *DebugLog {
	d := ""
	if rootDir != "" {
		d = filepath.Join(rootDir, debugDirName)
	}
	return &DebugLog{enabled: enabled, dir: d, files: map[string]*os.File{}}
}

// Enabled 是否已开启。
func (d *DebugLog) Enabled() bool { return d != nil && d.enabled }

// Event 追加一条调试事件（JSONL）。kv 须为偶数长度的「键, 值」序列。
func (d *DebugLog) Event(sessionID, typ string, kv ...any) {
	if d == nil || !d.enabled || d.dir == "" || sessionID == "" {
		return
	}
	o := jsonx.NewObject()
	o.Put("ts", time.Now().Format(time.RFC3339Nano))
	o.Put("sessionId", sessionID)
	o.Put("type", typ)
	for i := 0; i+1 < len(kv); i += 2 {
		o.Put(jsonx.ToString(kv[i]), kv[i+1])
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	// 目录只建一次：早期实现每条事件都 MkdirAll + OpenFile + Close（3+ 次 syscall），
	// 而 agent 单轮循环里这是高频调用，直接拖慢主链路。
	d.dirOnce.Do(func() {
		if err := os.MkdirAll(d.dir, 0o755); err != nil {
			d.enabled = false // 目录不可用时直接关闭，避免每条事件都重试 syscall
			return
		}
	})
	if !d.enabled {
		return
	}
	f, ok := d.files[sessionID]
	if !ok || f == nil {
		nf, err := os.OpenFile(filepath.Join(d.dir, sessionID+".log"),
			os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		f = nf
		if d.files == nil {
			d.files = map[string]*os.File{}
		}
		d.files[sessionID] = f
	}
	_, _ = f.WriteString(o.JSON() + "\n")
}

// Close 关闭全部已打开的日志文件（进程退出时调用）。
func (d *DebugLog) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for sid, f := range d.files {
		if f != nil {
			_ = f.Close()
		}
		delete(d.files, sid)
	}
}
