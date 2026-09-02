package impl

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/debug/model"
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// EventsProbe 调试探针：回看连续调试落盘（<rootDir>/debug/<sessionId>.log）中的近期事件。
// 对应 Java EventsProbe（对标 grok-build 的 events / unified 流回看）。
type EventsProbe struct {
	baseProbe
	source spi.DebugSource
}

// NewEventsProbe 构造。
func NewEventsProbe(source spi.DebugSource) *EventsProbe {
	return &EventsProbe{
		baseProbe: baseProbe{
			name:    "events",
			desc:    "回看连续调试落盘：<rootDir>/debug/<sessionId>.log 中的近期生命周期事件（含 loop_index）",
			kind:    model.KindDiagnostic,
			argHint: "sessionId? & limit?(默认200)",
		},
		source: source,
	}
}

// Run 执行。对应 Java EventsProbe.run。
//
// 注意点（Java→Go 语义陷阱）：
//   - debugDir 返回 "" 即视为未启用（Java 侧为 Path 为 null / 非目录）。
//   - 按 ts 升序后仅保留最近 limit 条（Java 用 out.remove(0) 从头部删，等价于保留尾部）。
//   - Java 将 data.sessionId 恒置为 "ALL"（原代码一处笔误），这里如实复刻。
func (p *EventsProbe) Run(args jsonx.Object) (model.DebugResult, error) {
	dir := p.source.DebugDir()
	if dir == "" {
		return model.Success(disabledEvents()), nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return model.Success(disabledEvents()), nil
	}

	limit := 200
	if args != nil {
		limit = args.IntOr("limit", 200)
	}
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	sid := ""
	if args != nil {
		sid = args.Str("sessionId")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return model.Error("读取调试目录失败: " + err.Error()), nil
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".log") {
			continue
		}
		if sid != "" && name != sid+".log" {
			continue
		}
		files = append(files, filepath.Join(dir, name))
	}
	if len(files) == 0 {
		o := jsonx.NewObject()
		o.Put("events", jsonx.NewArray())
		o.Put("note", "暂无事件（需先开启 MOWEN_DEBUG_LOG 并触发一次对话）")
		return model.Success(o), nil
	}

	var items []jsonx.Object
	for _, f := range files {
		data, rerr := os.ReadFile(f)
		if rerr != nil {
			continue // 单个文件损坏不影响其余
		}
		for _, ln := range strings.Split(string(data), "\n") {
			ln = strings.TrimRight(ln, "\r")
			if isBlank(ln) {
				continue
			}
			if o := jsonx.ParseObject(ln); o != nil {
				items = append(items, o)
			}
		}
	}

	// 按 ts 升序，仅保留最近 limit 条
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Str("ts") < items[j].Str("ts")
	})
	if len(items) > limit {
		items = items[len(items)-limit:]
	}

	out := jsonx.NewArray()
	for _, it := range items {
		out = append(out, it)
	}
	data := jsonx.NewObject()
	data.Put("events", out)
	data.Put("count", len(items))
	data.Put("sessionId", "ALL") // 复刻 Java 笔误
	return model.Success(data), nil
}

func disabledEvents() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("events", jsonx.NewArray())
	o.Put("note", "调试落盘未启用或目录不存在（设置 MOWEN_DEBUG_LOG=1 后重启服务）")
	return o
}
