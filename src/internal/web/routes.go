package web

// RouteDef 单条 HTTP 路由的声明式描述，是集中路由表的原子项。
type RouteDef struct {
	// Method HTTP 方法：GET / POST / PUT / DELETE。
	Method string
	// Pattern 路径模式，:name 为路径参数（如 /api/ai/workers/:id）。
	Pattern string
	// Group 所属模块（worker / agentloop / review / config / ...），用于全局审阅与交叉审计归类。
	Group string
}

// RouteTable 全部 HTTP 路由的声明式清单（单一事实来源），供人读与程序化交叉审计。
//
// 为什么需要集中表：
//   - 本项目前端是 go:embed 进二进制的单文件 SPA，前端调了而后端没注册的接口
//     不会在编译期 / 启动期报错，只会在点击时静默 404（曾因此漏掉
//     /api/ai/workers/:workerId/reviewers/:rid/toggle 从未注册）。
//   - 路由原本分散在 13 个 handler 的 Register / 子 handler 的 register 里，人肉 grep
//     既看不全也易漏（for _, p := range PREFIXES 这类写法静态扫描会漏前缀）。
//
// 把全部路由集中到一张表后：
//  1. 一眼审阅全局路由分布（按 Group 归类，便于发现遗漏 / 重复）。
//  2. web/route_table_test.go 做「生产真实路由表 ↔ 本声明表」一致性校验，
//     路由漂移时测试立刻失败，杜绝「表里一套、代码一套」。
//
// 设计取舍：本表是「审计用声明清单」，实际注册动作仍留在各 handler 的 Register（及其
// 子 handler 的 register）中完成——这样保持既有测试兼容、避免一次性大改 13 个 handler
// 带来的回归风险；一致性测试保证二者永不漂移，声明表即事实来源。
//
// 改路由时（新增 / 改名 / 删接口）：务必同步修改本表 + 对应 handler，并跑
// `go test ./internal/web/ -run TestRouteTableSync`，否则测试失败。
var RouteTable = []RouteDef{
	// ───────────────────────── worker：CRUD + 对话 + 任务 + 会话 + 文件 + 后台任务 + 状态流 + 查询
	{"POST", "/api/ai/workers", "worker"},
	{"GET", "/api/ai/workers", "worker"},
	{"GET", "/api/ai/workers/:id", "worker"},
	{"PUT", "/api/ai/workers/:id", "worker"},
	{"DELETE", "/api/ai/workers/:id", "worker"},

	{"POST", "/api/ai/workers/:id/chat", "worker"},
	{"POST", "/api/ai/workers/:id/chat/stream", "worker"},
	{"POST", "/api/ai/workers/:id/chat/interject", "worker"},

	{"POST", "/api/ai/workers/:id/task", "worker"},
	{"GET", "/api/ai/workers/:id/worker-status", "worker"},
	{"GET", "/api/ai/workers/:id/tasks", "worker"},
	{"POST", "/api/ai/workers/:id/stop-task", "worker"},

	{"GET", "/api/ai/workers/:id/sessions", "worker"},
	{"POST", "/api/ai/workers/:id/sessions", "worker"},
	{"PUT", "/api/ai/workers/:id/sessions/:sid", "worker"},
	{"DELETE", "/api/ai/workers/:id/sessions/:sid", "worker"},

	{"GET", "/api/ai/workers/:id/files", "worker"},
	{"POST", "/api/ai/workers/:id/files", "worker"},
	{"GET", "/api/ai/workers/:id/files/read", "worker"},
	{"GET", "/api/ai/workers/:id/files/raw", "worker"},
	{"GET", "/api/ai/workers/:id/files/pdf", "worker"},
	{"POST", "/api/ai/workers/:id/files/write", "worker"},
	{"POST", "/api/ai/workers/:id/files/delete", "worker"},
	{"POST", "/api/ai/workers/:id/files/open", "worker"},
	{"GET", "/api/ai/workers/:id/workspace", "worker"},
	{"GET", "/api/ai/workers/:id/workspace-diff", "worker"},
	{"GET", "/api/ai/workers/:id/workspace/branches", "worker"},
	{"POST", "/api/ai/workers/:id/workspace/checkout", "worker"},
	{"POST", "/api/ai/workers/:id/workspace/branch-create", "worker"},
	{"POST", "/api/ai/workers/:id/workspace/init-plan", "worker"},
	{"POST", "/api/ai/workers/:id/workspace/init-apply", "worker"},
	{"GET", "/api/ai/workers/:id/workspace-file-diff", "worker"},
	{"POST", "/api/ai/workers/:id/workspace/workdir-switch", "worker"},
	{"GET", "/api/ai/workers/:id/workspace/task-revert-plan", "worker"},
	{"POST", "/api/ai/workers/:id/workspace/task-revert", "worker"},

	{"GET", "/api/ai/workers/:id/background-tasks", "worker"},
	{"POST", "/api/ai/workers/:id/background-tasks/:taskId/kill", "worker"},
	{"GET", "/api/ai/workers/:id/background-tasks/:taskId/output", "worker"},

	// 微信监听生命周期（worker 编辑窗「启动/停止微信监听」按钮）：start 以该 worker 的
	// merged 微信配置拉起监听（targetWorkerId 留空 = 该 worker 自身即回复目标）；
	// stop 幂等；status 返回 running/runningOn/mine。全进程单监听，新 start 替换旧的。
	{"POST", "/api/ai/workers/:id/wechat/start", "worker"},
	{"POST", "/api/ai/workers/:id/wechat/stop", "worker"},
	{"GET", "/api/ai/workers/:id/wechat/status", "worker"},

	// 状态流必须注册在 GET /:id 之前，否则 /api/ai/workers/status-stream 会被 :id 捕获为 workerId 而 404。
	{"GET", "/api/ai/workers/status-stream", "worker"},

	{"GET", "/api/ai/workers/:id/messages", "worker"},
	{"DELETE", "/api/ai/workers/:id/pending-tasks/:taskId", "worker"},
	{"GET", "/api/ai/workers/:id/running-tasks", "worker"},
	{"GET", "/api/ai/workers/:id/session-tasks", "worker"},
	{"DELETE", "/api/ai/workers/:id/session-tasks/:taskId", "worker"},
	{"GET", "/api/ai/workers/:id/session-tasks/:taskId/artifacts", "worker"},
	{"GET", "/api/ai/workers/:id/chat-history", "worker"},
	{"POST", "/api/ai/workers/:id/clear-context", "worker"},
	{"GET", "/api/ai/workers/:id/round-traces", "worker"},
	{"GET", "/api/ai/workers/:id/context-usage", "worker"},
	{"POST", "/api/ai/workers/:id/compact-now", "worker"},
	{"GET", "/api/ai/workers/:id/context-compactions", "worker"},
	{"GET", "/api/ai/workers/:id/context-folded", "worker"},
	{"POST", "/api/ai/workers/:id/context-restore", "worker"},
	{"GET", "/api/ai/workers/:id/context-messages", "worker"},
	{"POST", "/api/ai/workers/:id/context-message-update", "worker"},
	{"POST", "/api/ai/workers/:id/context-message-add", "worker"},
	{"POST", "/api/ai/workers/:id/context-message-remove", "worker"},
	{"POST", "/api/ai/workers/:id/context-message-delete", "worker"},

	// ───────────────────────── agentloop：worker 一对一 agent loop 画布（singular，按 :workerId 寻址）
	{"GET", "/api/ai/workers/:workerId/agentloop", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/nodes", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop/nodes/:nid", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/nodes/:nid", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/nodes/:nid/test", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/edges", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop/edges/:eid", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/edges/:eid", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/reset", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/type", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/templates", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/relayout", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/run", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/runs/:rid/cancel", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/runs", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/runs/:rid", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/runs/:rid", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/undo", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/redo", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop/positions", "agentloop"},

	// ───────────────────────── review：无工作室化后的评审委员会（按 :workerId 寻址）
	{"GET", "/api/ai/workers/:workerId/reviewers", "review"},
	{"POST", "/api/ai/workers/:workerId/reviewers", "review"},
	{"PUT", "/api/ai/workers/:workerId/reviewers/:rid", "review"},
	{"DELETE", "/api/ai/workers/:workerId/reviewers/:rid", "review"},
	{"POST", "/api/ai/workers/:workerId/reviewers/:rid/toggle", "review"},
	{"DELETE", "/api/ai/workers/:workerId/reviewers", "review"},
	{"POST", "/api/ai/workers/:workerId/reviewers/auto-generate", "review"},
	{"GET", "/api/ai/workers/:workerId/committee", "review"},
	{"POST", "/api/ai/workers/:workerId/trigger", "review"},
	{"GET", "/api/ai/workers/:workerId/reviewer-runs", "review"},
	{"GET", "/api/ai/workers/:workerId/reviewer-runs/:runId", "review"},
	{"GET", "/api/ai/workers/:workerId/review-history", "review"},
	{"DELETE", "/api/ai/workers/:workerId/cycles", "review"},
	{"DELETE", "/api/ai/workers/:workerId/cycles/:cid", "review"},
	{"DELETE", "/api/ai/workers/:workerId/reviewer-runs", "review"},

	// ───────────────────────── knowledge：知识库（状态读数 + 目录入库 + 面板上传 + 管理面板只读与逐篇/逐块写，全部按 :workerId 寻址）
	// 同一前缀、按动词分末段：GET 读账/读篇/读块，POST 灌目录/传文件/预览/检索/新增块，PUT 编辑块，DELETE 逐篇删/逐块删。
	// 预览与检索是只读的：面板要能「先把参数调对再按写入」，否则每次试参数都要等一轮嵌入。
	// 块级写三条复用 chunks 这一末段（POST 追加 / PUT 编辑 / DELETE 删），与 docs 挂 GET+DELETE 同一形状，不新增末段。
	{"GET", "/api/ai/workers/:workerId/knowledge/bases", "knowledge"},
	{"POST", "/api/ai/workers/:workerId/knowledge/bases", "knowledge"},
	{"POST", "/api/ai/workers/:workerId/knowledge/uploads", "knowledge"},
	{"POST", "/api/ai/workers/:workerId/knowledge/preview", "knowledge"},
	{"POST", "/api/ai/workers/:workerId/knowledge/search", "knowledge"},
	{"GET", "/api/ai/workers/:workerId/knowledge/docs", "knowledge"},
	{"DELETE", "/api/ai/workers/:workerId/knowledge/docs", "knowledge"},
	{"GET", "/api/ai/workers/:workerId/knowledge/media", "knowledge"},
	{"GET", "/api/ai/workers/:workerId/knowledge/chunks", "knowledge"},
	{"POST", "/api/ai/workers/:workerId/knowledge/chunks", "knowledge"},
	{"PUT", "/api/ai/workers/:workerId/knowledge/chunks", "knowledge"},
	{"DELETE", "/api/ai/workers/:workerId/knowledge/chunks", "knowledge"},

	// ───────────────────────── qdrant：本机向量库进程（读状态 / 拉起 / 收掉 / 删未使用集合 / 读集合点样例，全局单例，不按 worker 寻址）
	// 五条都要：菜单里那一项一点开就得有读数，起与停只有这个已经跑着的进程能替用户做；
	// 删集合只接受名字、且后端闸住「知识库在用」的那一个（Local.DeleteCollection）；
	// 点样例是纯读的 GET（库信息格「点集合名看内容」那一面板的读口）。
	{"GET", "/api/ai/qdrant/status", "qdrant"},
	{"POST", "/api/ai/qdrant/start", "qdrant"},
	{"POST", "/api/ai/qdrant/stop", "qdrant"},
	{"POST", "/api/ai/qdrant/collection-delete", "qdrant"},
	{"GET", "/api/ai/qdrant/collection-points", "qdrant"},

	// ───────────────────────── config：AI 配置（provider / 模型 / 连通性探测）
	{"GET", "/api/ai/config/model", "config"},
	{"PUT", "/api/ai/config/model", "config"},
	{"GET", "/api/ai/config/kinds", "config"},
	{"POST", "/api/ai/config/probe", "config"},
	{"POST", "/api/ai/config/devenv-detect", "config"},
	{"GET", "/api/ai/config/models", "config"},
	{"POST", "/api/ai/config/models", "config"},
	{"PUT", "/api/ai/config/models/:id", "config"},
	{"DELETE", "/api/ai/config/models/:id", "config"},

	// ───────────────────────── basic_info：系统基础信息（运行参数维护）
	{"GET", "/api/ai/config", "basic_info"},
	{"PUT", "/api/ai/config", "basic_info"},

	// ───────────────────────── fs：文件系统浏览
	{"GET", "/api/fs/drives", "fs"},
	{"GET", "/api/fs/browse", "fs"},
	{"GET", "/api/fs/workspace", "fs"},

	// ───────────────────────── desktop：桌面形态（开机自启登录项 + 把地址交给系统浏览器，浏览器写不了、只能代做）
	{"GET", "/api/desktop/autostart", "desktop"},
	{"POST", "/api/desktop/autostart", "desktop"},
	{"POST", "/api/desktop/open-url", "desktop"},
	{"POST", "/api/desktop/reveal", "desktop"},

	// ───────────────────────── misc：调试代理 + 图片上传回看
	{"POST", "/api/ai/test-request", "misc"},
	{"POST", "/api/ai/uploads", "misc"},
	{"GET", "/uploads/:file", "misc"},

	// ───────────────────────── role_preset：角色预设
	{"GET", "/api/ai/role-presets", "role_preset"},
	{"POST", "/api/ai/role-presets", "role_preset"},
	{"POST", "/api/ai/role-presets/auto-generate", "role_preset"},
	{"PUT", "/api/ai/role-presets/:id", "role_preset"},
	{"DELETE", "/api/ai/role-presets/:id", "role_preset"},

	// ───────────────────────── mcp：扩展（条件注册，tool 注册表非空时）
	{"GET", "/api/mcp/servers", "mcp"},
	{"GET", "/api/mcp/tools", "mcp"},
	{"GET", "/api/mcp/config", "mcp"},
	{"PUT", "/api/mcp/config", "mcp"},
	{"POST", "/api/mcp/reload", "mcp"},

	// ───────────────────────── skill：扩展（条件注册，tool 注册表非空时）
	{"GET", "/api/skills", "skill"},
	{"GET", "/api/skills/status", "skill"},
	{"GET", "/api/skills/dirs", "skill"},
	{"POST", "/api/skills/reload", "skill"},
	{"POST", "/api/skills/:name/render", "skill"},
	{"GET", "/api/skills/:name", "skill"},

	// ───────────────────────── debug：扩展（条件注册，debug 探针非空时）
	{"GET", "/api/debug/probes", "debug"},
	{"POST", "/api/debug/reload", "debug"},
	{"GET", "/api/debug/:name", "debug"},

	// ───────────────────────── system：健康检查 + 全局工具清单/执行（factory 内联注册）
	{"GET", "/api/health", "system"},
	{"GET", "/api/tools", "system"},
	// execute 由 factory 条件注册（需工具注册表非空），但前端能力自测面板一直在调它。
	// 它此前只在 factory 里、不在这张表里，TestRouteTableSync 的装配段同样没它 —— 于是"表↔代码一致"
	// 这条审计对它是空转的（docs/project-function-map.md §10.3）。
	{"POST", "/api/tools/execute", "system"},
}
