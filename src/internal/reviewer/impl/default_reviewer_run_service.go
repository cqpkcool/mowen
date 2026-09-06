package impl

import (
	"errors"
	"strings"
	"time"

	cfg "github.com/mowen/mowen-go/src/internal/config"
	chat "github.com/mowen/mowen-go/src/internal/chat"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/reviewer/dao"
	"github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/reviewer/services"
)

// DefaultReviewerRunService 评审调度：worker 完成 task 后由引擎钩子触发，按 studio 串行调度评审员。
type DefaultReviewerRunService struct {
	reviewerDao   dao.ReviewerDao
	runDao        dao.ReviewerRunDao
	msgDao        dao.ReviewerMessageDao
	decisionDao   dao.ReviewerDecisionDao
	factory       services.ReviewerFactory
	workerDao     daosvc.IWorkersDao     // 注入仅为了解析 executor_worker.workingDir（评审运行时 context 用）
	taskDao       daosvc.ITaskDao        // 注入仅为了解析任务链（root_task_id / 各环来源与角色名，需求第八节）
	modelConfigDao daosvc.IModelConfigDao // 注入为了在评审员自身未配模型时继承全局默认
	bus          services.ReviewEventBus // 评审过程逐轮广播（P1-2 修 R-8）；结构类型 chat.SessionOutputBus 满足，main 装配时注入
	// cancels 取消登记处（P1-3 修 R-5）：与 WorkerHandler 共用同一 *chat.CancelRegistry 实例，
	// 使评审 loop 能感知用户在 web 端点的「停止」信号。由 main.go 在 web.Create 后通过 SetCancels 注入
	// （因 WorkerHandler 在 web.Create 内才创建，构造期尚不可见）。nil 时取消探针永不触发（单测路径）。
	cancels *chat.CancelRegistry
	// config 评审配置（P1-3 修 R-6）：取消/错误路径持久化本跑次 modelConfigJSON 时，需读取
	// ReviewerTimeoutMs() 作为评审级独立超时覆盖（默认 120000，与 worker 的 model.timeoutMs 解耦），
	// 否则被取消/失败的 run 的 modelConfigJSON 恒为空（前端/调试无法看到该 run 用了什么配置）。
	config cfg.ConfigService
}

// SetCancels 注入与 WorkerHandler 共用的取消登记处（P1-3 修 R-5）。main.go 在 web.Create 取得
// workerHandler.Cancels() 后调用，保证评审 loop 与 worker 主任务查询同一份取消标记。
func (s *DefaultReviewerRunService) SetCancels(c *chat.CancelRegistry) { s.cancels = c }

var _ services.ReviewerRunService = (*DefaultReviewerRunService)(nil)

// NewDefaultReviewerRunService 构造。
func NewDefaultReviewerRunService(reviewerDao dao.ReviewerDao, runDao dao.ReviewerRunDao,
	msgDao dao.ReviewerMessageDao, decisionDao dao.ReviewerDecisionDao, factory services.ReviewerFactory,
	workerDao daosvc.IWorkersDao, taskDao daosvc.ITaskDao,
	modelConfigDao daosvc.IModelConfigDao, bus services.ReviewEventBus, config cfg.ConfigService) *DefaultReviewerRunService {
	return &DefaultReviewerRunService{
		reviewerDao: reviewerDao, runDao: runDao, msgDao: msgDao, decisionDao: decisionDao, factory: factory,
		workerDao: workerDao, taskDao: taskDao, modelConfigDao: modelConfigDao, bus: bus, config: config,
	}
}

// executorWorkingDir 解析 binding employee (workerID) 的 workingDir（评审员独立评审运行时回退链用）。
// 解析失败 / 未传入 → 返回空串（agent 层会再降级到 RootDir）；
// worker 未配 workingDir → 按 worker 名分配默认目录（与员工 agent workingDirOf 对齐）。
func (s *DefaultReviewerRunService) executorWorkingDir(workerID string) string {
	if s.workerDao == nil || workerID == "" {
		return ""
	}
	if w, err := s.workerDao.FindByID(workerID); err == nil && w != nil {
		if wd := strings.TrimSpace(w.WorkingDir); wd != "" {
			return wd
		}
		return common.WorkerDefaultWorkingDir(w.Name)
	}
	return ""
}

// resolveChain 解析当前 task 所在的整条任务链（需求 8.2/8.7）。
//
// 步骤：先用冗余列 root_task_id 一次取出整链 id 列表（不层层回溯 parent），再批量补齐每一环的
// source / source_name。任务链信息缺失（taskDao 未装配、任务已删除等）时返回 nil，
// 调用方会把评审内容退化为「只读当前 task」，保证老路径不因链解析失败而整体不可用。
func (s *DefaultReviewerRunService) resolveChain(workerID, sessionID, taskID string) (string, []services.ChainTask) {
	if s.taskDao == nil || taskID == "" || sessionID == "" {
		return "", nil
	}
	root := s.taskDao.RootTaskID(taskID)
	if root == "" {
		return "", nil
	}
	ids := s.taskDao.ListChain(root)
	if len(ids) == 0 {
		// 兜底：root_task_id 列尚未回填（极老数据）时退回「沿 parent 回溯」。
		ids = s.taskDao.ChainFromRoot(taskID)
	}
	if len(ids) == 0 {
		return root, nil
	}
	// 一次拉全会话任务，避免「每环一次查询」的 N+1。
	byID := make(map[string]*daosvc.TaskRow, len(ids))
	for _, t := range s.taskDao.ListBySession(workerID, sessionID) {
		byID[t.ID] = t
	}
	chain := make([]services.ChainTask, 0, len(ids))
	for _, id := range ids {
		ct := services.ChainTask{ID: id, Source: "user", SourceName: "我"}
		if t, ok := byID[id]; ok && t != nil {
			if t.Source != "" {
				ct.Source = t.Source
			}
			if t.SourceName != "" {
				ct.SourceName = t.SourceName
			}
		}
		chain = append(chain, ct)
	}
	return root, chain
}

// resolveReviewerModelConfig 解析评审员实际生效的模型配置。
// 继承优先级：评审员自身 > 执行员工 > 全局默认；任何一级可用即返回，避免空配置直接报错。
func resolveReviewerModelConfig(own, worker, global jsonx.Object) cfg.ModelConfig {
	mc := cfg.DefaultModelConfig().Merge(own)
	if mc.Usable() {
		return mc
	}
	if len(worker) > 0 {
		mc = mc.Merge(worker)
		if mc.Usable() {
			return mc
		}
	}
	if len(global) > 0 {
		mc = mc.Merge(global)
	}
	return mc
}

// persistRunMeta 持久化本跑次实际生效的模型配置（含评审级独立超时覆盖 reviewer.timeoutMs）。
// 正常成功路径由 agent 返回的 result.ModelConfigJSON 落库；取消/调用失败路径 run 提前返回，
// 需在此显式落库，否则 reviewer_runs.modelConfigJSON 恒为空（前端/调试看不到该 run 用了什么配置）。
func (s *DefaultReviewerRunService) persistRunMeta(runID string, effective cfg.ModelConfig) {
	if s.config != nil {
		effective.TimeoutMs = s.config.ReviewerTimeoutMs()
	}
	// 取消/调用失败路径：run 提前返回，需显式落库请求端点 URL（与成功路径 result.RequestURL 一致），
	// 否则 reviewer_runs.request_url 恒为空（前端/调试看不到该 run 提交到了哪个端点）。
	_ = s.runDao.SetMeta(runID, effective.ToJSON().String(), "", "{}", effective.Endpoint())
}

// _runOne 跑**单个**评审员的一整次评审：模型解析 → 跑独立 agent loop → 落 reviewer_runs/messages/decisions。
// 返回该评审员本轮决策；调用失败（模型/基础设施）时返回 Decision="error" 的决策（而非上抛 error——上抛会让
// 整个周期在 studio 层被统一判为 errored，但本方法希望把"单评审员 error"与"调度基础设施 error"区分开，
// 由 studio 层按 decision.Decision=="error" 判定）。
func (s *DefaultReviewerRunService) _runOne(r *model.Reviewer, workerID, sessionID, taskID string, round int,
	workerModelJSON, globalModelJSON jsonx.Object) (*model.ReviewerDecision, error) {
	// 解析评审员实际生效的模型配置：自身 → 执行员工 → 全局默认。
	// 避免空配置评审员直接把整个评审周期终止为 error。
	effective := resolveReviewerModelConfig(r.ModelConfigJSON(), workerModelJSON, globalModelJSON)
	reviewer := r
	if effective.Usable() {
		// 实际使用了生效配置：构造一个临时副本，让 agent 使用生效配置，但不回写 DB。
		rc := *r
		rc.ModelConfig = effective.ToJSON().String()
		reviewer = &rc
	}

	run, e := s.runDao.Create(&model.ReviewerRun{
		WorkerID: workerID, ReviewerID: r.ID, SessionID: sessionID, TaskID: taskID,
		Round: round, Status: "running",
	})
	if e != nil {
		return nil, e
	}
	// 解析任务链：评审内容 = 从根任务到当前任务的整条链（需求 8.4），
	// 让评审员看到「原始需求 → 各轮评审反馈与修订 → 本轮待验收」。
	rootTaskID, chain := s.resolveChain(workerID, sessionID, taskID)
	ctx := &services.ReviewerContext{
		RunID: run.ID, ReviewerID: r.ID,
		SessionID: sessionID, TaskID: taskID, Round: round,
		RootTaskID: rootTaskID, Chain: chain,
		ExecutorWorkingDir: s.executorWorkingDir(workerID),
	}
	// 逐条落库回调：agent 每产出一条消息即落库 reviewer_messages，使评审过程中途崩溃不丢过程
	// （过程本身不再下发给前端 —— 评审过程对用户不可见，前端只显示「评审中」状态气泡）。
	ctx.OnMessage = func(msg *model.ReviewerMessage) {
		msg.RunID = run.ID
		msg.ReviewerID = r.ID
		if me := s.msgDao.Append(msg); me != nil {
			log.Warnf("评审消息逐条落库失败 run=%s: %v", run.ID, me)
		}
	}
	// 取消探针（P1-3 修 R-5）：与 WorkerHandler 共用同一取消登记处，用户在 web 端点「停止」即中止评审。
	// nil 安全：未注入 cancels 时（单测路径）取消探针永不触发。
	ctx.Cancel = func() bool {
		return s.cancels != nil && s.cancels.Cancelled(workerID, sessionID)
	}
	agent := s.factory.New(reviewer)
	result, e := agent.Review(ctx)
	if e != nil {
		// 用户主动取消（P1-3 修 R-5）：评审 loop 探测到「停止」信号后返回 ErrReviewerCancelled。
		// 标记 run=cancelled、写一条 Decision="cancel" 裁决（真实原因落库），返回（不回灌 worker，不视为 error）。
		// studio 层 case "cancel" 据此放弃整个周期（复用 errored 终态），绝不给员工发修订/反馈。
		if errors.Is(e, services.ErrReviewerCancelled) {
			s.persistRunMeta(run.ID, effective)
			_ = s.runDao.Update(&model.ReviewerRun{ID: run.ID, Status: "cancelled"})
			dec := &model.ReviewerDecision{
				RunID: run.ID, ReviewerID: r.ID, WorkerID: workerID, TaskID: taskID,
				Decision: "cancel",
				Comments: "评审已被用户取消",
				CreatedAt: time.Now().UnixMilli(),
			}
			d, ce := s.decisionDao.Create(dec)
			if ce == nil {
				return d, nil
			}
			return nil, ce
		}
		// 评审调用失败（模型配置 / 基础设施问题，例如模型端点 4xx/5xx、连接被拒、鉴权失败、未配置可用模型）。
		// 这与「委员正常返回 VERDICT:FAIL」是两类完全不同的事：后者是评审结论，前者是评审根本没跑起来。
		// 记一条 Decision="error" 决策（而非 fail），让 studio 层能识别并终止评审、把真实错误上抛给人，
		// 而不是把 "HTTP 404" 之类伪装成修订反馈回写员工（员工改代码也修不了模型配置）。
		// 【红线】此分支绝不可把 e.Error() 拼进任何会发给 worker 的内容（不走 ContinueTask、不进 feedback）。
		// 调用失败时 worker 必须什么都收不到——否则 worker 会误把"评审系统的错误"当成"用户/评审的修改指令"。
		log.Warnf("评审员调用失败（模型/基础设施）reviewer=%s: %v", r.ID, e)
		s.persistRunMeta(run.ID, effective)
		_ = s.runDao.Update(&model.ReviewerRun{ID: run.ID, Status: "error"})
		dec := &model.ReviewerDecision{
			RunID: run.ID, ReviewerID: r.ID, WorkerID: workerID, TaskID: taskID,
			Decision: "error",
			Comments: "评审模型调用失败（模型配置或基础设施问题）: " + e.Error(),
			CreatedAt: time.Now().UnixMilli(),
		}
		d, ce := s.decisionDao.Create(dec)
		if ce == nil {
			return d, nil
		}
		return nil, ce
	}
	// 落 reviewer_messages 已改为 agent 内部逐条 Append（见 ctx.OnMessage 回调，P1-2 修 R-8），
	// 此处不再整批落库，保证「评审进行中/中途崩溃」消息已实时入库、不丢过程。
	// 落 decision。
	dec := &model.ReviewerDecision{
		RunID: run.ID, ReviewerID: r.ID, WorkerID: workerID, TaskID: taskID,
		Decision: result.Decision, Score: result.Score, Comments: result.Comments,
		EvidenceJSON: result.Evidence.String(), CreatedAt: time.Now().UnixMilli(),
	}
		d, ce := s.decisionDao.Create(dec)
		if ce == nil {
			_ = s.runDao.SetMeta(run.ID, result.ModelConfigJSON, result.ToolSpecsJSON, result.TokenUsageJSON, result.RequestURL)
			_ = s.runDao.Update(&model.ReviewerRun{ID: run.ID, Status: "done"})
			return d, nil
		}
	log.Warnf("评审决策落库失败 run=%s: %v", run.ID, ce)
	_ = s.runDao.Update(&model.ReviewerRun{ID: run.ID, Status: "error"})
	return nil, ce
}

// OnReviewerCompleted 只跑**单个**评审员（按 reviewerID），返回该评审员本轮决策。
// 用于「串行阶段式评审」：评审编排层把各评审员按 order_no 串成一条流水线，每人独占一整个闭环阶段
// （该评审员未 PASS 或达修订上限前，下一评审员不得上场），而非「所有评审员各跑一轮后统一 gate」。
func (s *DefaultReviewerRunService) OnReviewerCompleted(reviewerID, workerID, sessionID, taskID string, round int) (*model.ReviewerDecision, error) {
	r, err := s.reviewerDao.FindByID(reviewerID)
	if err != nil {
		return nil, err
	}
	if r == nil || !r.Enabled {
		return nil, common.ErrNotFound("评审员不存在或未启用: " + reviewerID)
	}
	// 预加载执行员工与全局默认模型配置，供未配置模型的评审员继承。
	var workerModelJSON jsonx.Object
	if s.workerDao != nil && workerID != "" {
		if w, err := s.workerDao.FindByID(workerID); err == nil && w != nil {
			workerModelJSON = w.ModelConfigJSON()
		}
	}
	var globalModelJSON jsonx.Object
	if s.modelConfigDao != nil {
		if g, err := s.modelConfigDao.GetGlobalDefault(); err == nil && g != nil {
			globalModelJSON = g.ToModelConfig().ToJSON()
		}
	}
	return s._runOne(r, workerID, sessionID, taskID, round, workerModelJSON, globalModelJSON)
}
