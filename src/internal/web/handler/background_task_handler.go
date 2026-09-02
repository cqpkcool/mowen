package handler

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/bg"
	bgservices "github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	ws "github.com/mowen/mowen-go/src/internal/web/services"
)

// BackgroundTaskHandler 后台任务管理 API（供前端面板直接调用）。
//
// 提供：列出任务 / 终止任务 / 获取输出 三个端点。
type BackgroundTaskHandler struct {
	owner *WorkerHandler
}

// NewBackgroundTaskHandler 构造。
func NewBackgroundTaskHandler(owner *WorkerHandler) *BackgroundTaskHandler {
	return &BackgroundTaskHandler{owner: owner}
}

func (h *BackgroundTaskHandler) register(r *ws.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/background-tasks", h.listTasks)
		r.Post(p+"/:id/background-tasks/:taskId/kill", h.killTask)
		r.Get(p+"/:id/background-tasks/:taskId/output", h.getOutput)
	}
}

// listTasks 列出 worker 的全部后台任务（增强版，含 PID / 端口 / URL 等）。
func (h *BackgroundTaskHandler) listTasks(c *ws.Ctx) error {
	wid := c.Param("id")
	if wid == "" {
		c.Fail(400, "bad_request", "worker id 不能为空")
		return nil
	}
	if w, err := h.owner.workers.FindByID(wid); err != nil || w == nil {
		c.Fail(404, "worker_not_found", "worker 不存在: "+wid)
		return nil
	}

	store := bg.Instance()
	if store == nil {
		c.Ok(jsonx.NewObject().Put("tasks", jsonx.NewArray()))
		return nil
	}

	tasks := store.List("")
	arr := make(jsonx.Array, 0, len(tasks))
	for _, t := range tasks {
		arr = append(arr, taskToObj(t))
	}
	c.Ok(jsonx.NewObject().Put("tasks", arr))
	return nil
}

// killTask 终止指定后台任务。
func (h *BackgroundTaskHandler) killTask(c *ws.Ctx) error {
	wid := c.Param("id")
	taskId := c.Param("taskId")
	if wid == "" {
		c.Fail(400, "bad_request", "worker id 不能为空")
		return nil
	}
	if _, err := h.owner.workers.FindByID(wid); err != nil {
		c.Fail(404, "worker_not_found", "worker 不存在: "+wid)
		return nil
	}
	if taskId == "" {
		c.Fail(400, "bad_request", "taskId 不能为空")
		return nil
	}

	store := bg.Instance()
	if store == nil {
		c.Fail(500, "internal_error", "后台任务系统未初始化")
		return nil
	}

	task := store.Get(taskId)
	if task == nil {
		c.Fail(404, "task_not_found", "任务不存在: "+taskId)
		return nil
	}

	store.Kill(taskId)
	c.Ok(jsonx.NewObject().
		Put("taskId", taskId).
		Put("killed", true).
		Put("message", "已发送终止信号"))
	return nil
}

// getOutput 获取指定任务的累积输出。
//
// 查询参数：
//   - offset: 字符偏移量（可选，默认 0，用于分页）
//   - limit: 最大返回字符数（可选，默认 8192）
func (h *BackgroundTaskHandler) getOutput(c *ws.Ctx) error {
	wid := c.Param("id")
	taskId := c.Param("taskId")
	if wid == "" {
		c.Fail(400, "bad_request", "worker id 不能为空")
		return nil
	}
	if _, err := h.owner.workers.FindByID(wid); err != nil {
		c.Fail(404, "worker_not_found", "worker 不存在: "+wid)
		return nil
	}
	if taskId == "" {
		c.Fail(400, "bad_request", "taskId 不能为空")
		return nil
	}

	store := bg.Instance()
	if store == nil {
		c.Fail(500, "internal_error", "后台任务系统未初始化")
		return nil
	}

	task := store.Get(taskId)
	if task == nil {
		c.Fail(404, "task_not_found", "任务不存在: "+taskId)
		return nil
	}

	out := store.Output(taskId)
	limit := max(1, min(65536, c.QInt("limit", 8192)))
	offset := max(0, c.QInt("offset", 0))

	if offset < len(out) {
		end := min(offset+limit, len(out))
		out = out[offset:end]
	}

	c.Ok(jsonx.NewObject().
		Put("taskId", taskId).
		Put("output", out).
		Put("length", len(store.Output(taskId))).
		Put("offset", offset))
	return nil
}

// ------------------------------------------------------------ 任务名称提取

var (
	taskNamePatterns = []struct {
		re  *regexp.Regexp
		fmt string
	}{
		{regexp.MustCompile(`(?i)(python|node|java|go)\s+-m\s+(\S+)`), "$1 $2"},
		{regexp.MustCompile(`(?i)(npm|yarn|pnpm)\s+(run|start)\s+(\S+)`), "$1 $3"},
		{regexp.MustCompile(`(?i)(http\.server|SimpleHTTPServer)\s+(\d+)`), "HTTP:$2"},
		{regexp.MustCompile(`(?i)(java)\s+-jar\s+(\S+)`), "$1 $2"},
		{regexp.MustCompile(`(?i)(go)\s+run\s+(\S+)`), "$1 $2"},
	}
)

// taskToObj 将 BackgroundTask 转为 JSON 对象。
func taskToObj(t *bgservices.BackgroundTask) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", t.ID)
	o.Put("sessionId", t.SessionID)
	o.Put("command", t.Command)
	o.Put("cwd", t.Cwd)
	o.Put("status", t.Status)
	o.Put("exitCode", t.ExitCode)
	o.Put("pid", t.PID)
	o.Put("startedAt", t.StartedAt)
	o.Put("port", t.Port)
	o.Put("url", t.URL)
	o.Put("durationMs", t.DurationMs)
	o.Put("name", extractTaskName(t.Command))
	return o
}

// extractTaskName 从命令中提取简短显示名称。
func extractTaskName(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	for _, p := range taskNamePatterns {
		m := p.re.FindStringSubmatch(cmd)
		if len(m) >= 3 {
			result := p.fmt
			for i, g := range m[1:] {
				result = strings.ReplaceAll(result, "$"+strconv.Itoa(i+1), g)
			}
			return result
		}
	}
	if len(cmd) > 60 {
		return cmd[:60] + "..."
	}
	return cmd
}
