package web

// RouteDef 单条 HTTP 路由的声明式描述，是集中路由表的原子项。
type RouteDef struct {
	// Method HTTP 方法：GET / POST / PUT / DELETE。
	Method string
	// Pattern 路径模式，:name 为路径参数（如 /api/ai/workers/:id）。
	Pattern string
	// Group 所属模块（worker / agentloop / config / ...），用于全局审阅与交叉审计归类。
	Group string
}

// RouteTable 全部 HTTP 路由的声明式清单（单一事实来源），供人读与程序化交叉审计。
//
// 为什么需要集中表：
//   - 本项目前端是 go:embed 进二进制的单文件 SPA，前端调了而后端没注册的接口
//     不会在编译期 / 启动期报错，只会在点击时静默 404。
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
	{"GET", "/api/ai/workers/:id/files/doc", "worker"},
	{"GET", "/api/ai/workers/:id/files/doc-layout", "worker"},
	{"GET", "/api/ai/workers/:id/files/docx-view", "worker"},
	{"GET", "/api/ai/workers/:id/files/pptx-view", "worker"},
	{"GET", "/api/ai/workers/:id/files/xlsx-view", "worker"},
	{"POST", "/api/ai/workers/:id/files/doc-format", "worker"},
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

	// 通用定时任务（任务画布）：cron 驱动一张工作流画布（触发器 / 微信读取 / 通知节点）。
	// 仅管任务的 CRUD、启停、立即运行与执行记录；真正的「到点触发画布」由后端 schedule.Scheduler 周期执行。
	{"GET", "/api/ai/scheduled-tasks", "schedule"},
	{"POST", "/api/ai/scheduled-tasks", "schedule"},
	{"GET", "/api/ai/scheduled-tasks/:id", "schedule"},
	{"PUT", "/api/ai/scheduled-tasks/:id", "schedule"},
	{"DELETE", "/api/ai/scheduled-tasks/:id", "schedule"},
	{"POST", "/api/ai/scheduled-tasks/:id/toggle", "schedule"},
	{"POST", "/api/ai/scheduled-tasks/:id/run", "schedule"},
	{"GET", "/api/ai/scheduled-tasks/:id/runs", "schedule"},

	// 工作流模块（模仿定时任务）：无任值守的一张带触发策略的画布（默认工作流 / 自动投简历 / 用户自建）。
	// 仅管工作流的 CRUD、启停、立即运行与执行记录；真正的「到点触发画布」由后端 workflow.Scheduler 周期执行。
	// 从任务 / 会话提炼成功执行经验：预览（不落库）/ 生成工作流 / 手动应用到当前会话。
	// 经验提炼的字面段与 /:id 同段数，注册时必须排在通配之前（见 WorkerHandler.Register）。
	{"POST", "/api/ai/workflows/experience/preview", "workflow"},
	{"POST", "/api/ai/workflows/experience", "workflow"},
	{"POST", "/api/ai/workflows/experience/apply", "workflow"},
	// 只读：当前提炼依据的 agentloop 画布档案 + 可切换的模板清单。
	{"POST", "/api/ai/workflows/experience/canvas", "workflow"},
	// AI 求职员工档案：读现状 / 上传简历让模型抽草稿 / 保存落盘。
	{"GET", "/api/ai/workflows/candidate", "workflow"},
	{"PUT", "/api/ai/workflows/candidate", "workflow"},
	{"POST", "/api/ai/workflows/candidate/extract", "workflow"},
	// 简历的三条出口：版式清单 / 按数据渲染的预览 / 导出 docx+pdf（文件由既有的 GET /uploads/:file 取）。
	{"GET", "/api/ai/workflows/candidate/themes", "workflow"},
	{"POST", "/api/ai/workflows/candidate/preview", "workflow"},
	{"POST", "/api/ai/workflows/candidate/export", "workflow"},
	// 招聘源清单（boards.json）：读现状 / 整批保存 / 逐行试抓一次。盘上那份每轮现读，存完不必重启。
	{"GET", "/api/ai/workflows/boards", "workflow"},
	{"PUT", "/api/ai/workflows/boards", "workflow"},
	{"POST", "/api/ai/workflows/boards/probe", "workflow"},
	// 国内常用招聘网站的预设清单（后端单一出处，界面那枚下拉现读它）。
	{"GET", "/api/ai/workflows/site-presets", "workflow"},
	// 人工审核闭环：投递记录队列（读）+ 审核通过真投递 / 跳过（写）。
	{"GET", "/api/ai/workflows/applications", "workflow"},
	{"POST", "/api/ai/workflows/applications/:appId/approve", "workflow"},
	{"POST", "/api/ai/workflows/applications/:appId/skip", "workflow"},
	{"GET", "/api/ai/workflows", "workflow"},
	{"POST", "/api/ai/workflows", "workflow"},
	{"GET", "/api/ai/workflows/:id", "workflow"},
	{"PUT", "/api/ai/workflows/:id", "workflow"},
	{"DELETE", "/api/ai/workflows/:id", "workflow"},
	{"POST", "/api/ai/workflows/:id/toggle", "workflow"},
	{"POST", "/api/ai/workflows/:id/run", "workflow"},
	{"GET", "/api/ai/workflows/:id/runs", "workflow"},
	{"DELETE", "/api/ai/workflows/:id/runs", "workflow"},
	{"DELETE", "/api/ai/workflows/:id/runs/:rid", "workflow"},
	// 站点工作流（第 18 轮）：一个招聘源适配一份在该站上真跑通过的浏览器操作序列。生成挂在节点上，读侧给画布角标。
	{"POST", "/api/ai/workflows/:id/nodes/:nid/generate", "workflow"},
	{"GET", "/api/ai/workflows/:id/site-flows", "workflow"},
	{"GET", "/api/ai/workflows/:id/nodes/:nid/site-flow", "workflow"},
	// 工作流目录树（2026-11-04）：任意层级分类，工作流按 folderId 挂在分类之下。
	{"GET", "/api/ai/workflows/folders", "workflow"},
	{"POST", "/api/ai/workflows/folders", "workflow"},
	{"PUT", "/api/ai/workflows/folders/:fid", "workflow"},
	{"DELETE", "/api/ai/workflows/folders/:fid", "workflow"},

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
	{"POST", "/api/ai/workers/:id/context-message-trim", "worker"},

	// ───────────────────────── agentloop：worker 一对一 agent loop 画布（singular，按 :workerId 寻址）
	{"GET", "/api/ai/workers/:workerId/agentloop", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/nodes", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop/nodes/:nid", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/nodes/:nid", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/nodes/:nid/test", "agentloop"},
	// 模板上传：全仓唯一一条为「Word 样式加载」那格开的写路由，上传那一刻读出样式快照递回面板，
	// 一个字节都不落工作目录（2026-10-20 用户裁定）；刻意没有配对的 GET——
	// 上传口子带不出去任何读权限（本仓产品接口都不带鉴权）。
	{"POST", "/api/ai/workers/:workerId/agentloop/word-template/uploads", "agentloop"},
	// 简历模板库（面板）：列模板 / 预览渲染 / 上传 HTML 文档（同一条写路由：交后台 agent 整理成
	// 模板语法 + 配套数据，两份一起落**全局模板库** <数据根>/template/ 里，可带目录；2026-10-24 起不再按员工分家）/ 删除用户模板（一对一起删）。
	{"GET", "/api/ai/workers/:workerId/agentloop/template-library", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/template-library/tree", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/preview", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/uploads", "agentloop"},
	// 上传弹窗里那格「怎么写」说明书的缺省正文（2026-10-25 泛化批次 4：默认显示、可手动修改）。
	{"GET", "/api/ai/workers/:workerId/agentloop/template-library/upload-spec", "agentloop"},
	// 「改模板」那一页（2026-10-24 新增）：读源码（内置那 9 套同样读得到，回包 writable 恒 true）
	// / 手改代码写回（覆盖当前这一份，出厂件也一样）/ 一句提示词交给后台 agent 改。
	{"GET", "/api/ai/workers/:workerId/agentloop/template-library/source", "agentloop"},
	// 模板数据规则读口（2026-10-25 泛化批次 3）：顶层栏目清单 + 骨架，供面板列「必须写出内容的栏目」的可选值；
	// 2026-10-26 起还是「数据规则」那一页的正文读口（盘上有 <id>.schema.json 就交那一版）。
	{"GET", "/api/ai/workers/:workerId/agentloop/template-library/schema", "agentloop"},
	// 数据规则写回（2026-10-26 用户裁定「数据规则可修改，每个模板对应一个文件」）：存进 <id>.schema.json。
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/schema", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/source", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/revise", "agentloop"},
	// 树形目录：建 / 递归删一个目录；把内置模板归位进某个目录。
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/dirs", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/template-library/dirs", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/move", "agentloop"},
	// 右键菜单「在资源管理器中打开」：路径 → 该打开的那一层目录（尺在 render.TemplateRevealDir），再起一次文件管理器。
	{"POST", "/api/ai/workers/:workerId/agentloop/template-library/reveal", "agentloop"},
	// 删用户模板：path 走 query（模板 id 含 /，`:id` 路径参数只能吃单段）。
	{"DELETE", "/api/ai/workers/:workerId/agentloop/template-library/templates", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/edges", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop/edges/:eid", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/edges/:eid", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/reset", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/type", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/templates", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/node-interfaces", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/relayout", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/run", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/runs/:rid/cancel", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/runs", "agentloop"},
	{"GET", "/api/ai/workers/:workerId/agentloop/runs/:rid", "agentloop"},
	{"DELETE", "/api/ai/workers/:workerId/agentloop/runs/:rid", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/undo", "agentloop"},
	{"POST", "/api/ai/workers/:workerId/agentloop/redo", "agentloop"},
	{"PUT", "/api/ai/workers/:workerId/agentloop/positions", "agentloop"},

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
	// 整理结果预览：PDF 经大模型整理出的「知识点全文」落盘成 sidecar（<DataRoot>/kb-refine/<hash>.md），
	// 管理面板选中某篇 PDF 时按 docID 查台账取 ContentHash 再读回，供直接预览（只读、不连向量库）。
	{"GET", "/api/ai/workers/:workerId/knowledge/refined", "knowledge"},

	// ───────────────────────── qdrant：本机向量库进程（状态 / 起停 / 集合的读建清空删 / 点的读删 / 连通性探测，全局单例，不按 worker 寻址）
	// 十条的形状是「读三条、写六条、探一条」：
	//   · status 与 collection-points、collection-detail 是纯读 GET，菜单一展开就要有读数，
	//     点集合名看内容、看详情也都归这一档（可以被任意频率打）；
	//   · 起与停只有这个已经跑着的进程能替用户做（浏览器自己起不了 exe）；
	//   · 删集合只接受名字、且后端闸住「知识库在用」的那一个（Local.DeleteCollection）；
	//   · 建集合与清空是 2026-10-12 用户裁定的面（此前全仓没有建库入口，清空集合的闸在 handler 的
	//     逐字输入确认上）；删点只按前端点名的 id 走，回包里的 deleted 是点名条数、不是服务端落点数。
	//   · probe 不带 API key、只打固定路径、一个字都不写：它回答「这个地址会不会通」，不改配置。
	{"GET", "/api/ai/qdrant/status", "qdrant"},
	{"POST", "/api/ai/qdrant/start", "qdrant"},
	{"POST", "/api/ai/qdrant/stop", "qdrant"},
	{"POST", "/api/ai/qdrant/collection-delete", "qdrant"},
	{"GET", "/api/ai/qdrant/collection-points", "qdrant"},
	{"GET", "/api/ai/qdrant/collection-detail", "qdrant"},
	{"POST", "/api/ai/qdrant/collection-create", "qdrant"},
	{"POST", "/api/ai/qdrant/collection-clear", "qdrant"},
	{"POST", "/api/ai/qdrant/points-delete", "qdrant"},
	{"POST", "/api/ai/qdrant/probe", "qdrant"},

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
	{"POST", "/api/ai/uploads", "misc"},
	{"GET", "/uploads/:file", "misc"},

	// ───────────────────────── role_preset：角色预设
	{"GET", "/api/ai/role-presets", "role_preset"},
	{"POST", "/api/ai/role-presets", "role_preset"},
	{"POST", "/api/ai/role-presets/auto-generate", "role_preset"},
	{"GET", "/api/ai/role-presets/loop-types", "role_preset"},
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
	{"GET", "/api/skills/tree", "skill"},
	{"GET", "/api/skills/source", "skill"},
	{"POST", "/api/skills/preview", "skill"},
	{"POST", "/api/skills/create", "skill"},
	{"POST", "/api/skills/save", "skill"},
	{"POST", "/api/skills/delete", "skill"},
	{"POST", "/api/skills/reveal", "skill"},
	{"POST", "/api/skills/mkdir", "skill"},
	{"POST", "/api/skills/rename", "skill"},
	{"POST", "/api/skills/copy", "skill"},
	{"POST", "/api/skills/delete-dir", "skill"},
	{"POST", "/api/skills/install-url", "skill"},
	{"POST", "/api/skills/install-online", "skill"},
	{"GET", "/api/skills/search-online", "skill"},
	{"POST", "/api/skills/reload", "skill"},
	{"POST", "/api/skills/:name/render", "skill"},
	{"GET", "/api/skills/:name", "skill"},

	// ───────────────────────── debug：扩展（条件注册，debug 探针非空时）
	{"GET", "/api/debug/probes", "debug"},
	{"POST", "/api/debug/reload", "debug"},
	{"GET", "/api/debug/:name", "debug"},

	// ───────────────────────── fgraph：Function Graph 模块（工具清单/执行复用 /api/tools）
	{"POST", "/api/ai/fgraph/generate", "fgraph"},
	{"POST", "/api/ai/fgraph/llm", "fgraph"},
	// fgraph 服务端存档（2026-11-11）：目录/画布树、新建目录、保存画布、改名、加载画布、删除
	{"GET", "/api/ai/fgraph/tree", "fgraph"},
	{"POST", "/api/ai/fgraph/folder", "fgraph"},
	{"POST", "/api/ai/fgraph/save", "fgraph"},
	{"POST", "/api/ai/fgraph/rename", "fgraph"},
	{"GET", "/api/ai/fgraph/load", "fgraph"},
	{"DELETE", "/api/ai/fgraph/delete", "fgraph"},

	// ───────────────────────── groupchat：员工群聊（群 = 现有 worker 的组合，独立会话，账本广播）
	// 群成员按 worker id 引用；发言由 groupchat.Engine 编排成轮次，每成员用自己的会话跑画布。
	// 字面段 groups 与 /api/ai/workers 不冲突，注册在 WorkerHandler.Register 内。
	{"GET", "/api/ai/groups", "groupchat"},
	{"POST", "/api/ai/groups", "groupchat"},
	{"GET", "/api/ai/groups/:id", "groupchat"},
	{"PUT", "/api/ai/groups/:id", "groupchat"},
	{"DELETE", "/api/ai/groups/:id", "groupchat"},
	{"POST", "/api/ai/groups/:id/post", "groupchat"},
	{"GET", "/api/ai/groups/:id/lines", "groupchat"},
	{"POST", "/api/ai/groups/:id/stop", "groupchat"},
	{"GET", "/api/ai/groups/:id/status", "groupchat"},

	// ───────────────────────── system：健康检查 + 全局工具清单/执行（factory 内联注册）
	{"GET", "/api/health", "system"},
	{"GET", "/api/tools", "system"},
	// execute 由 factory 条件注册（需工具注册表非空），但前端能力自测面板一直在调它。
	// 它此前只在 factory 里、不在这张表里，TestRouteTableSync 的装配段同样没它 —— 于是"表↔代码一致"
	// 这条审计对它是空转的（docs/project-function-map.md §10.3）。
	{"POST", "/api/tools/execute", "system"},
}
