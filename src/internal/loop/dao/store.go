package dao

import (
	"database/sql"
)

// NewSqliteLoopDaos 构造 worker agent loop 画布的全部 5 个 DAO（共享同一 *sql.DB 连接）。
//
// 与反思模块（src/internal/reflect/dao）一致：DAO 层直接持有 *sql.DB，不经由 NewFactory 的具名 DAO 字段。
// 本工厂由 cmd/server/main.go 在装配点调用，传入 factory.DB()（与其它模块同一底层库）。
func NewSqliteLoopDaos(db *sql.DB) (AgentLoopDao, LoopNodeDao, LoopEdgeDao, LoopRunDao, LoopNodeRunDao) {
	return &sqliteAgentLoopDao{db: db},
		&sqliteLoopNodeDao{db: db},
		&sqliteLoopEdgeDao{db: db},
		&sqliteLoopRunDao{db: db},
		&sqliteLoopNodeRunDao{db: db}
}

// SeedDefaultAgentLoop 为某 worker 创建时 seeds 一份内置默认画布，1:1 对应 worker 的真实 agent loop：
//
//	start → model → branch(有工具调用? → tools / 无则 → end) → tools → model（回环，直到模型不再请求工具）
//
// 即「模型思考 → 调用工具 → 把结果回喂模型 → 再思考 … → 模型不再要工具则结束」的真实循环。
// 之前错误地做成 start→model→end 并让 model 节点一把跑完整个内置 loop（画布没有真正控制流程）；
// 现在画布本身就是循环控制器：model 节点只做单步模型调用，tools 节点执行工具，branch 节点按「是否产生工具调用」
// 决定回环还是结束，从而每个 worker 真正按自己的画布流程执行。
//
// 幂等：若已存在该 worker 的画布则跳过。失败返回 error，由调用方决定是阻断还是仅告警
// （worker 创建路径选择仅告警，保证 worker 创建不被画布种子失败阻断）。
// wc 为 worker 配置，用于把 worker 的对应配置项复制到每个节点的干活配置（见 WorkerConfig.Apply）。
func SeedDefaultAgentLoop(db *sql.DB, workerID string, wc WorkerConfig) error {
	return SeedAgentLoopOfType(db, workerID, LoopTypeStandard, wc)
}

// SeedAgentLoopOfType 为某 worker 创建时 seeds 指定类型的默认画布（1:1 对应 worker 的真实 agent loop）。
//
// 幂等：若已存在该 worker 的画布则跳过。失败返回 error，由调用方决定是阻断还是仅告警。
// loopType 经 NormalizeLoopType 规范化（空/未知回退 standard）。
// wc 为 worker 配置，用于把 worker 的对应配置项复制到每个节点的干活配置。
func SeedAgentLoopOfType(db *sql.DB, workerID, loopType string, wc WorkerConfig) error {
	if workerID == "" {
		return nil
	}
	loopType = NormalizeLoopType(loopType)
	loops := &sqliteAgentLoopDao{db: db}
	if existing, _ := loops.GetByWorker(workerID); existing != nil {
		return nil // 已存在，幂等跳过
	}

	now := loopNowMs()
	loop := &AgentLoop{
		WorkerID:      workerID,
		Enabled:       true,
		Mode:          LoopModeStrict,
		MaxIterations: 0,
		Status:        LoopStatusIdle,
		LayoutVersion: 0,
		LoopType:      loopType,
		UpdatedAt:     now,
	}
	if _, err := loops.Upsert(loop); err != nil {
		return err
	}
	return SeedTemplateGraph(&sqliteLoopNodeDao{db: db}, &sqliteLoopEdgeDao{db: db}, workerID, loopType, wc)
}

// SeedDefaultGraph 用 DAO 直接 seeds 内置默认画布（standard 5 节点真实 loop）。
//
// 单一事实来源：所有「重置默认画布 / 切换类型 / 创建 worker」都必须经 SeedTemplateGraph，
// 禁止再出现别的默认图版本。本函数保留为 standard 类型的便捷入口。
// wc 为 worker 配置，用于把 worker 的对应配置项复制到每个节点的干活配置。
func SeedDefaultGraph(nodes LoopNodeDao, edges LoopEdgeDao, workerID string, wc WorkerConfig) error {
	return SeedTemplateGraph(nodes, edges, workerID, LoopTypeStandard, wc)
}

// ListLoopGraph 读取某 worker 的画布（行 + 节点 + 边）；DAO 在内部构造，调用方只传 *sql.DB。
// 供测试与诊断直接取全图，无需暴露内部 DAO 类型。
func ListLoopGraph(db *sql.DB, workerID string) (*AgentLoop, []*LoopNode, []*LoopEdge, error) {
	loops := &sqliteAgentLoopDao{db: db}
	nodes := &sqliteLoopNodeDao{db: db}
	edges := &sqliteLoopEdgeDao{db: db}
	g, err := loops.GetByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	ns, err := nodes.ListByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	es, err := edges.ListByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	return g, ns, es, nil
}

