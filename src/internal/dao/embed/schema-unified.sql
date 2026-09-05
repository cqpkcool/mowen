-- mowen-worker 统一 schema（v4）
-- 仅 worker（单聊）相关表；团队编排不在本集范围。
-- 注意：依赖迁移列的索引不得放在此处，必须由 SqliteDataSource.migrate() 补列后 ensureIndex 创建。

PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS schema_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS workers (
  id                 TEXT PRIMARY KEY,
  name               TEXT NOT NULL UNIQUE,
  role               TEXT NOT NULL DEFAULT 'assistant',
  system_prompt      TEXT NOT NULL DEFAULT '',
  enabled            INTEGER NOT NULL DEFAULT 1,
  model_config       TEXT NOT NULL DEFAULT '{}',
  config_dir         TEXT NOT NULL DEFAULT '',
  working_dir        TEXT NOT NULL DEFAULT '',
  mode               TEXT NOT NULL DEFAULT 'agent',
  memory_config      TEXT NOT NULL DEFAULT '{}',
  default_session_id TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_workers_name    ON workers(name);
CREATE INDEX IF NOT EXISTS idx_workers_enabled ON workers(enabled);

CREATE TABLE IF NOT EXISTS worker_sessions (
  id            TEXT PRIMARY KEY,
  worker_id     TEXT NOT NULL,
  title         TEXT NOT NULL DEFAULT '',
  mode          TEXT NOT NULL DEFAULT 'agent',
  status        TEXT NOT NULL DEFAULT 'active',
  message_count INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL,
  CONSTRAINT fk_ws_worker FOREIGN KEY(worker_id) REFERENCES workers(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_ws_worker ON worker_sessions(worker_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_ws_status ON worker_sessions(status);

CREATE TABLE IF NOT EXISTS messages (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  task_id      TEXT NOT NULL DEFAULT '',
  role         TEXT NOT NULL,
  -- 消息来源：user=用户原始提交；reviewer=评审委员会反馈（作为子任务的用户消息下发）。
  -- 用于前端/评审上下文区分「用户提问」与「评审员反馈」，不把反馈伪装成用户消息（需求第八节）。
  source       TEXT NOT NULL DEFAULT 'user',
  content      TEXT NOT NULL DEFAULT '',
  tool_calls   TEXT NOT NULL DEFAULT '',
  tool_call_id TEXT NOT NULL DEFAULT '',
  name         TEXT NOT NULL DEFAULT '',
  tokens       INTEGER NOT NULL DEFAULT 0,
  in_context   INTEGER NOT NULL DEFAULT 1,
  seq          INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL,
  CONSTRAINT fk_messages_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_messages_session ON messages(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_messages_inctx   ON messages(session_id, in_context);

CREATE TABLE IF NOT EXISTS chat_log (
  id         TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  task_id    TEXT NOT NULL DEFAULT '',
  role       TEXT NOT NULL,
  content    TEXT NOT NULL DEFAULT '',
  rendered   TEXT NOT NULL DEFAULT '',
  seq        INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  CONSTRAINT fk_chatlog_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_chat_log_session ON chat_log(session_id, seq);

CREATE TABLE IF NOT EXISTS todos (
  id          TEXT PRIMARY KEY,
  session_id  TEXT NOT NULL,
  title       TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'pending',
  active_form TEXT NOT NULL DEFAULT '',
  metadata    TEXT NOT NULL DEFAULT '{}',
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  CONSTRAINT fk_todos_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_todos_session ON todos(session_id);
CREATE INDEX IF NOT EXISTS idx_todos_status  ON todos(session_id, status);

-- 注：旧版一级调用追踪表 call_trace 已在 v56 从代码与建表语句中彻底移除；
-- 旧库中的残留表无害（无任何代码再引用），不再做 DROP，避免对既有库触发额外写操作。

-- 逐轮调用追踪（细粒度）：每一次模型调用循环内的一轮落一条。
-- 记录该轮「提交给模型的消息（带来源标注）+ 模型原始返回 + 空转检测对比」，
-- 用于在前端逐轮回看「运行到第几轮、提交什么、返回什么、内容来自 session 还是配置、
-- 返回是否重复且逐字对比」。始终记录（不受采样日志开关控制）。
CREATE TABLE IF NOT EXISTS round_trace (
  id                  TEXT PRIMARY KEY,
  session_id          TEXT NOT NULL,
  trace_id            TEXT NOT NULL DEFAULT '',
  task_id             TEXT NOT NULL DEFAULT '',
  round               INTEGER NOT NULL DEFAULT 0,
  seq                 INTEGER NOT NULL DEFAULT 0,
  submitted_messages  TEXT NOT NULL DEFAULT '',
  submitted_config    TEXT NOT NULL DEFAULT '',
  returned_content    TEXT NOT NULL DEFAULT '',
  returned_reasoning  TEXT NOT NULL DEFAULT '',
  returned_tool_calls TEXT NOT NULL DEFAULT '[]',
  returned_finish_reason TEXT NOT NULL DEFAULT '',
  returned_tokens     TEXT NOT NULL DEFAULT '',
  loop_detected       INTEGER NOT NULL DEFAULT 0,
  loop_streak         INTEGER NOT NULL DEFAULT 0,
  loop_prev_content   TEXT NOT NULL DEFAULT '',
  loop_cur_content    TEXT NOT NULL DEFAULT '',
  tools_executed      TEXT NOT NULL DEFAULT '[]',
  duration_ms         INTEGER NOT NULL DEFAULT 0,
  created_at          INTEGER NOT NULL,
  CONSTRAINT fk_round_trace_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_round_trace_session ON round_trace(session_id);
CREATE INDEX IF NOT EXISTS idx_round_trace_trace   ON round_trace(trace_id);
-- 注：idx_round_trace_task 依赖 task_id 列（v12 迁移补列），旧库升级时由 migrate() 在 ensureColumn 之后幂等创建，故不在此处声明

-- LLM 采样日志（对标 grok-build 的 sampling.jsonl / --log-sampling）：
-- 每次模型调用（chat / chatStream）落一条，记录端点 / 模型 / token 用量 / 首 token 延迟 /
-- 总延迟 / 结束原因 / 请求与响应摘要。由 MOWEN_LOG_SAMPLING 开关控制是否写入。
CREATE TABLE IF NOT EXISTS sampling (
  id                TEXT PRIMARY KEY,
  session_id        TEXT NOT NULL,
  seq               INTEGER NOT NULL DEFAULT 0,
  created_at        INTEGER NOT NULL,
  provider          TEXT NOT NULL DEFAULT '',
  model             TEXT NOT NULL DEFAULT '',
  base_url          TEXT NOT NULL DEFAULT '',
  kind              TEXT NOT NULL DEFAULT '',
  prompt_tokens     INTEGER NOT NULL DEFAULT 0,
  completion_tokens INTEGER NOT NULL DEFAULT 0,
  total_tokens      INTEGER NOT NULL DEFAULT 0,
  first_token_ms    INTEGER NOT NULL DEFAULT -1,
  latency_ms        INTEGER NOT NULL DEFAULT 0,
  finish_reason     TEXT NOT NULL DEFAULT '',
  success           INTEGER NOT NULL DEFAULT 1,
  error             TEXT NOT NULL DEFAULT '',
  request           TEXT NOT NULL DEFAULT '',
  response          TEXT NOT NULL DEFAULT '',
  CONSTRAINT fk_sampling_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sampling_session ON sampling(session_id);
CREATE INDEX IF NOT EXISTS idx_sampling_seq     ON sampling(session_id, seq);

CREATE TABLE IF NOT EXISTS role_presets (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL UNIQUE,
  role            TEXT NOT NULL DEFAULT '',
  system_prompt   TEXT NOT NULL DEFAULT '',
  mode            TEXT NOT NULL DEFAULT 'assistant',
  sort_order      INTEGER NOT NULL DEFAULT 0,
  built_in        INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_role_presets_sort ON role_presets(sort_order);

-- 模型配置值表：预置的模型连接配置（基本 URL 类型）。
-- built_in=1 表示种子内置不可删。全局默认模型配置独立存于 global_default_model 表。
CREATE TABLE IF NOT EXISTS model_configs (
  id                 TEXT PRIMARY KEY,
  name               TEXT NOT NULL,
  provider           TEXT NOT NULL DEFAULT 'openai',
  model              TEXT NOT NULL DEFAULT '',
  base_url           TEXT NOT NULL DEFAULT '',
  api_key            TEXT NOT NULL DEFAULT '',
  temperature        REAL NOT NULL DEFAULT 0.7,
  max_tokens         INTEGER NOT NULL DEFAULT 100000,
  timeout_ms         INTEGER NOT NULL DEFAULT 120000,
  connect_timeout_ms INTEGER NOT NULL DEFAULT 8000,
  max_retries        INTEGER NOT NULL DEFAULT 1,
  thinking           INTEGER NOT NULL DEFAULT 1,
  image_url_enabled  INTEGER NOT NULL DEFAULT 0,
  reasoning_effort   TEXT NOT NULL DEFAULT '',
  built_in           INTEGER NOT NULL DEFAULT 0,
  sort_order         INTEGER NOT NULL DEFAULT 0,
  created_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_model_configs_sort    ON model_configs(sort_order);

-- 全局默认模型配置（单行）：所有 worker 的模型配置基础层。
-- 与 model_configs 解耦：选择预设时仅将预设字段拷贝到此表，不再引用 model_configs 行。
CREATE TABLE IF NOT EXISTS global_default_model (
  id                 TEXT PRIMARY KEY DEFAULT 'global',
  provider           TEXT NOT NULL DEFAULT 'openai',
  model              TEXT NOT NULL DEFAULT '',
  base_url           TEXT NOT NULL DEFAULT '',
  api_key            TEXT NOT NULL DEFAULT '',
  temperature        REAL NOT NULL DEFAULT 0.7,
  max_tokens         INTEGER NOT NULL DEFAULT 100000,
  timeout_ms         INTEGER NOT NULL DEFAULT 120000,
  connect_timeout_ms INTEGER NOT NULL DEFAULT 8000,
  max_retries        INTEGER NOT NULL DEFAULT 1,
  thinking           INTEGER NOT NULL DEFAULT 1,
  image_url_enabled  INTEGER NOT NULL DEFAULT 0,
  reasoning_effort   TEXT NOT NULL DEFAULT ''
);

-- 任务表：会话消息提交的持久化任务（取代内存 Inbox 队列）。
-- 提交即写 pending，调度器按 seq/created_at 顺序 claim 为 running 消费，完成置 done；
-- 进程重启后扫描 pending/running 续跑，避免提交丢失。
CREATE TABLE IF NOT EXISTS tasks (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL,
  session_id  TEXT NOT NULL,
  user_text   TEXT NOT NULL DEFAULT '',
  images_json TEXT NOT NULL DEFAULT '[]',
  mode        TEXT NOT NULL DEFAULT 'agent',
  status      TEXT NOT NULL DEFAULT 'pending',
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  started_at  INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  -- 已落库的用户消息 id：runOne 落库后置位，重启续跑时据此免重插（用户消息「正好一次」）。
  user_msg_id TEXT NOT NULL DEFAULT '',
  -- 任务链：评审「反馈回写 → 员工修订」闭环中，每轮修订是独立子任务，parent_task_id 指向上一轮任务，
  -- 根任务（用户原始提交）parent_task_id=''。评审员据此回溯完整任务链（需求第八节）。
  parent_task_id TEXT NOT NULL DEFAULT '',
  -- 任务来源：user=用户原始提交；reviewer=评审委员会反馈派生的修订子任务。
  -- 用于区分「用户消息」与「评审员反馈」，避免反馈覆写用户原始任务（需求第八节）。
  source TEXT NOT NULL DEFAULT 'user'
);
CREATE INDEX IF NOT EXISTS idx_tasks_session ON tasks(worker_id, session_id, status, seq);
CREATE INDEX IF NOT EXISTS idx_tasks_status  ON tasks(status);

-- ============================================================
-- 评审记录（原「工作室 = 评审委员会」概念已移除，需求第十一节「无工作室化」）
-- studio_review_* 仅记录评审过程，绝不写 worker 的 messages / tasks 表（需求硬约束 C2/C5）。
-- 评审容器不再有 studios 实体：评审周期直接按 worker_id 归属（见 v21 迁移删 studios 表）。
-- ============================================================

CREATE TABLE IF NOT EXISTS studio_review_cycles (
  id         TEXT PRIMARY KEY,
  task_id    TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  worker_id  TEXT NOT NULL DEFAULT '',
  cycle_no   INTEGER NOT NULL DEFAULT 0,
  status     TEXT NOT NULL DEFAULT 'reviewing',
  round      INTEGER NOT NULL DEFAULT 0,
  reviewer_idx   INTEGER NOT NULL DEFAULT 0,
  reviewer_round INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  updated_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_src_task   ON studio_review_cycles(task_id);

CREATE TABLE IF NOT EXISTS studio_review_verdicts (
  id            TEXT PRIMARY KEY,
  cycle_id      TEXT NOT NULL,
  persona_id    TEXT NOT NULL DEFAULT '',
  persona_name  TEXT NOT NULL DEFAULT '',
  verdict       TEXT NOT NULL DEFAULT 'undecided',
  findings_json TEXT NOT NULL DEFAULT '[]',
  opinion_text  TEXT NOT NULL DEFAULT '',
  round         INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  CONSTRAINT fk_srv_cycle FOREIGN KEY(cycle_id) REFERENCES studio_review_cycles(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_srv_cycle ON studio_review_verdicts(cycle_id);

CREATE TABLE IF NOT EXISTS studio_review_artifacts (
  id            TEXT PRIMARY KEY,
  cycle_id      TEXT NOT NULL,
  persona_id    TEXT NOT NULL DEFAULT '',
  artifact_path TEXT NOT NULL DEFAULT '',
  change_kind   TEXT NOT NULL DEFAULT '',
  fingerprint   TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL,
  CONSTRAINT fk_sra_cycle FOREIGN KEY(cycle_id) REFERENCES studio_review_cycles(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sra_cycle ON studio_review_artifacts(cycle_id);

-- ============================================================
-- v15：评审员独立存储（深抽：独立包 src/internal/reviewer + 独立表）
-- 评审员是独立实体（经 reviewer_assignments 归属 studio），
-- 运行历史（跑次/对话/决策）全部独立落表，与 worker message / studio_review_* 零耦合。
-- ============================================================

CREATE TABLE IF NOT EXISTS reviewers (
  id                TEXT PRIMARY KEY,
  name              TEXT NOT NULL,
  role              TEXT NOT NULL DEFAULT 'reviewer',
  system_prompt     TEXT NOT NULL DEFAULT '',
  model_config_json TEXT NOT NULL DEFAULT '{}',
  tool_config_json  TEXT NOT NULL DEFAULT '{}',
  working_dir       TEXT NOT NULL DEFAULT '',
  enabled           INTEGER NOT NULL DEFAULT 1,
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_reviewers_name ON reviewers(name);

-- reviewer_assignments 已移除（无工作室化：评审员直接归属员工，见 v21 迁移删表）

CREATE TABLE IF NOT EXISTS reviewer_runs (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL DEFAULT '',
  reviewer_id TEXT NOT NULL,
  session_id  TEXT NOT NULL DEFAULT '',
  task_id     TEXT NOT NULL DEFAULT '',
  cycle_id    TEXT NOT NULL DEFAULT '',
  round       INTEGER NOT NULL DEFAULT 1,
  status      TEXT NOT NULL DEFAULT 'pending',
  started_at  INTEGER NOT NULL DEFAULT 0,
  ended_at    INTEGER NOT NULL DEFAULT 0,
  -- v-latest：评审员逐轮明细落库（"比任务的逐轮模型调用明细更详细"）
  -- model_config_json：本跑次实际解析出的模型配置（provider/model/base_url/temperature/max_tokens…）
  -- tool_specs_json：本跑次实际下发给模型的工具规格（只读策略 + 禁用清单）
  -- token_usage_json：本跑次累计 token 用量（prompt/completion/total）
  model_config_json TEXT NOT NULL DEFAULT '{}',
  tool_specs_json   TEXT NOT NULL DEFAULT '[]',
  token_usage_json  TEXT NOT NULL DEFAULT '{}',
  request_url       TEXT NOT NULL DEFAULT '',
  CONSTRAINT fk_rr_reviewer FOREIGN KEY(reviewer_id) REFERENCES reviewers(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rr_task   ON reviewer_runs(task_id);
CREATE INDEX IF NOT EXISTS idx_rr_cycle  ON reviewer_runs(cycle_id);

CREATE TABLE IF NOT EXISTS reviewer_messages (
  id          TEXT PRIMARY KEY,
  run_id      TEXT NOT NULL,
  reviewer_id TEXT NOT NULL,
  role        TEXT NOT NULL,
  content     TEXT NOT NULL DEFAULT '',
  reasoning   TEXT NOT NULL DEFAULT '',
  tool_calls  TEXT NOT NULL DEFAULT '[]',
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_rm_run      FOREIGN KEY(run_id)      REFERENCES reviewer_runs(id) ON DELETE CASCADE,
  CONSTRAINT fk_rm_reviewer FOREIGN KEY(reviewer_id) REFERENCES reviewers(id)    ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rm_run ON reviewer_messages(run_id);

CREATE TABLE IF NOT EXISTS reviewer_decisions (
  id            TEXT PRIMARY KEY,
  run_id        TEXT NOT NULL,
  reviewer_id   TEXT NOT NULL,
  worker_id     TEXT NOT NULL DEFAULT '',
  cycle_id      TEXT NOT NULL DEFAULT '',
  task_id       TEXT NOT NULL DEFAULT '',
  decision      TEXT NOT NULL DEFAULT '',
  score         INTEGER NOT NULL DEFAULT 0,
  comments      TEXT NOT NULL DEFAULT '',
  evidence_json TEXT NOT NULL DEFAULT '[]',
  created_at    INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_rd_run      FOREIGN KEY(run_id)      REFERENCES reviewer_runs(id) ON DELETE CASCADE,
  CONSTRAINT fk_rd_reviewer FOREIGN KEY(reviewer_id) REFERENCES reviewers(id)    ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rd_run    ON reviewer_decisions(run_id);
CREATE INDEX IF NOT EXISTS idx_rd_cycle  ON reviewer_decisions(cycle_id);

-- ============================================================================
-- 反思模块（Reflect）v4：反思图挂在员工下，节点=一次 worker 配置切换+一段执行。
-- 仅新增表，不改动任何既有表结构（向后兼容）。独立存储（R-71）。
-- ============================================================================

CREATE TABLE IF NOT EXISTS reflect_graphs (
  id              TEXT PRIMARY KEY,
  worker_id       TEXT NOT NULL DEFAULT '',
  name            TEXT NOT NULL,
  enabled         INTEGER NOT NULL DEFAULT 1,
  mode            TEXT NOT NULL DEFAULT 'strict',
  is_default      INTEGER NOT NULL DEFAULT 0,
  status          TEXT NOT NULL DEFAULT 'idle',
  last_run_status TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,
  CONSTRAINT fk_rg_worker FOREIGN KEY(worker_id) REFERENCES workers(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rg_worker ON reflect_graphs(worker_id);

CREATE TABLE IF NOT EXISTS reflect_nodes (
  id                      TEXT PRIMARY KEY,
  graph_id                TEXT NOT NULL,
  type                    TEXT NOT NULL DEFAULT 'middle',
  order_no                INTEGER NOT NULL DEFAULT 0,
  task_desc               TEXT NOT NULL DEFAULT '',
  -- 干活阶段配置覆盖（与 worker 一致；空串=继承宿主/借用员工对应项）
  work_model_json         TEXT NOT NULL DEFAULT '{}',
  work_role               TEXT NOT NULL DEFAULT '',
  work_system_prompt      TEXT NOT NULL DEFAULT '',
  work_mode               TEXT NOT NULL DEFAULT '',
  work_memory_config_json TEXT NOT NULL DEFAULT '{}',
  work_config_json        TEXT NOT NULL DEFAULT '{}',
  work_user_memory        TEXT NOT NULL DEFAULT '',
  work_client_config      TEXT NOT NULL DEFAULT '',
  -- 反思专属配置（换角色/换角度/换模型）
  reflect_role            TEXT NOT NULL DEFAULT '',
  reflect_prompt          TEXT NOT NULL DEFAULT '',
  reflect_model_json      TEXT NOT NULL DEFAULT '{}',
  -- 反思参数
  max_reviews             INTEGER NOT NULL DEFAULT 3,
  pass_score              INTEGER NOT NULL DEFAULT 80,
  exhaust_action          TEXT NOT NULL DEFAULT 'continue',
  enable_reflect          INTEGER NOT NULL DEFAULT 1,
  -- 借用某员工配置（与节点自带配置互斥；默认不借用）
  borrow_worker_id        TEXT NOT NULL DEFAULT '',
  -- 画布视图坐标（R-76/R-78）：节点在画布上的位置；连线无坐标，由两端节点坐标推导。
  -- (0,0) 表示「未定位」，GET 时由后端按拓扑自动布局（R-78）。
  pos_x                   INTEGER NOT NULL DEFAULT 0,
  pos_y                   INTEGER NOT NULL DEFAULT 0,
  created_at              INTEGER NOT NULL,
  updated_at              INTEGER NOT NULL,
  CONSTRAINT fk_rn_graph FOREIGN KEY(graph_id) REFERENCES reflect_graphs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rn_graph ON reflect_nodes(graph_id);

CREATE TABLE IF NOT EXISTS reflect_edges (
  id          TEXT PRIMARY KEY,
  graph_id    TEXT NOT NULL,
  from_node   TEXT NOT NULL,
  to_node     TEXT NOT NULL,
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_re_graph FOREIGN KEY(graph_id)    REFERENCES reflect_graphs(id) ON DELETE CASCADE,
  CONSTRAINT fk_re_from  FOREIGN KEY(from_node)   REFERENCES reflect_nodes(id)   ON DELETE CASCADE,
  CONSTRAINT fk_re_to    FOREIGN KEY(to_node)     REFERENCES reflect_nodes(id)   ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_re_graph ON reflect_edges(graph_id);
CREATE INDEX IF NOT EXISTS idx_re_from  ON reflect_edges(from_node);

CREATE TABLE IF NOT EXISTS reflect_runs (
  id              TEXT PRIMARY KEY,
  worker_id       TEXT NOT NULL DEFAULT '',
  graph_id        TEXT NOT NULL,
  graph_deleted   INTEGER NOT NULL DEFAULT 0,
  task            TEXT NOT NULL DEFAULT '',
  mode            TEXT NOT NULL DEFAULT 'strict',
  status          TEXT NOT NULL DEFAULT 'pending',
  started_at      INTEGER NOT NULL DEFAULT 0,
  ended_at        INTEGER NOT NULL DEFAULT 0,
  total_calls     INTEGER NOT NULL DEFAULT 0,
  last_output     TEXT NOT NULL DEFAULT '',
  error_msg       TEXT NOT NULL DEFAULT '',
  -- 运行级五类标记聚合（R-38）
  marker_bad      INTEGER NOT NULL DEFAULT 0,
  marker_skip     INTEGER NOT NULL DEFAULT 0,
  marker_novision INTEGER NOT NULL DEFAULT 0,
  marker_crossdir INTEGER NOT NULL DEFAULT 0,
  marker_limit    INTEGER NOT NULL DEFAULT 0,
  -- M-5 人工反馈（赞/踩）："" 未评 / "up" 有价值 / "down" 无价值。轻量采纳率统计，不影响运行结果。
  feedback        TEXT NOT NULL DEFAULT '',
  -- 分支人工择优（R-79）："" 未指定 / 否则存被选中的结束分支 NodeRun 的 id，last_output 同步取该分支产出。
  chosen_branch   TEXT NOT NULL DEFAULT '',
  -- 运行中途动态调跳过（R-80）：JSON 对象 {nodeId:reason}，存运行途中人工指定跳过的节点（仅未开始、非开始/结束节点）。引擎到达该节点按 R-53 直通并标"已跳过 + 动态指定原因"。
  dynamic_skips   TEXT NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rr_worker ON reflect_runs(worker_id);
CREATE INDEX IF NOT EXISTS idx_rr_graph  ON reflect_runs(graph_id);

CREATE TABLE IF NOT EXISTS reflect_node_runs (
  id              TEXT PRIMARY KEY,
  run_id          TEXT NOT NULL,
  node_id         TEXT NOT NULL,
  node_type       TEXT NOT NULL DEFAULT '',
  session_id      TEXT NOT NULL DEFAULT '',
  branch_index    INTEGER NOT NULL DEFAULT 0,
  status          TEXT NOT NULL DEFAULT 'pending',
  round           INTEGER NOT NULL DEFAULT 0,
  reflect_role    TEXT NOT NULL DEFAULT '',
  reflect_model   TEXT NOT NULL DEFAULT '',
  started_at      INTEGER NOT NULL DEFAULT 0,
  ended_at        INTEGER NOT NULL DEFAULT 0,
  output          TEXT NOT NULL DEFAULT '',
  marker_bad      INTEGER NOT NULL DEFAULT 0,
  marker_skip     INTEGER NOT NULL DEFAULT 0,
  marker_novision INTEGER NOT NULL DEFAULT 0,
  marker_crossdir INTEGER NOT NULL DEFAULT 0,
  skip_reason     TEXT NOT NULL DEFAULT '',
  error_msg       TEXT NOT NULL DEFAULT '',
  CONSTRAINT fk_rnr_run FOREIGN KEY(run_id) REFERENCES reflect_runs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rnr_run ON reflect_node_runs(run_id);

CREATE TABLE IF NOT EXISTS reflect_reflections (
  id            TEXT PRIMARY KEY,
  run_id        TEXT NOT NULL,
  node_run_id   TEXT NOT NULL,
  node_id       TEXT NOT NULL,
  session_id    TEXT NOT NULL DEFAULT '',
  round         INTEGER NOT NULL DEFAULT 0,
  role          TEXT NOT NULL DEFAULT '',
  model         TEXT NOT NULL DEFAULT '',
  pass          INTEGER NOT NULL DEFAULT 0,
  score         INTEGER NOT NULL DEFAULT 0,
  issues_json   TEXT NOT NULL DEFAULT '[]',
  content       TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_rf_run     FOREIGN KEY(run_id)     REFERENCES reflect_runs(id)      ON DELETE CASCADE,
  CONSTRAINT fk_rf_noderun FOREIGN KEY(node_run_id) REFERENCES reflect_node_runs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_rf_run ON reflect_reflections(run_id);
CREATE INDEX IF NOT EXISTS idx_rf_noderun ON reflect_reflections(node_run_id);

-- ============================================================================
-- Worker Agent Loop 画布（AgentLoop）：worker 自身的一对一属性（每个 worker 有且只有一份），
-- 描述该 worker「这一轮怎么干」。画布节点/连线样式与反思图一致，但多出判断/分支节点（judge/branch/validate）
-- 用于控制流程。创建 worker 时自动 seeds 一份默认画布（start→model→branch→tools→end，tools→model 回环）。
-- loop_type 记录该画布当前遵循的默认类型（standard/simple/reflection/plan-execute），切换类型即重 seeds 对应流程。
-- 仅新增表，不改动任何既有表结构（向后兼容）。独立存储，不混入 reflect_* 表。
-- ============================================================================

CREATE TABLE IF NOT EXISTS worker_agentloop (
  worker_id       TEXT PRIMARY KEY,
  enabled         INTEGER NOT NULL DEFAULT 1,
  mode            TEXT NOT NULL DEFAULT 'strict',
  max_iterations  INTEGER NOT NULL DEFAULT 0,
  status          TEXT NOT NULL DEFAULT 'idle',
  layout_version  INTEGER NOT NULL DEFAULT 0,
  loop_type       TEXT NOT NULL DEFAULT 'standard',
  updated_at      INTEGER NOT NULL,
  CONSTRAINT fk_wal_worker FOREIGN KEY(worker_id) REFERENCES workers(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_wal_worker ON worker_agentloop(worker_id);

CREATE TABLE IF NOT EXISTS agentloop_nodes (
  id                      TEXT PRIMARY KEY,
  worker_id               TEXT NOT NULL,
  type                    TEXT NOT NULL DEFAULT 'model',
  order_no                INTEGER NOT NULL DEFAULT 0,
  task_desc               TEXT NOT NULL DEFAULT '',
  work_model_json         TEXT NOT NULL DEFAULT '{}',
  work_role               TEXT NOT NULL DEFAULT '',
  work_system_prompt      TEXT NOT NULL DEFAULT '',
  work_mode               TEXT NOT NULL DEFAULT '',
  work_memory_config_json TEXT NOT NULL DEFAULT '{}',
  work_config_json        TEXT NOT NULL DEFAULT '{}',
  work_user_memory        TEXT NOT NULL DEFAULT '',
  work_client_config      TEXT NOT NULL DEFAULT '',
  enable_reflect          INTEGER NOT NULL DEFAULT 0,
  reflect_role            TEXT NOT NULL DEFAULT '',
  reflect_prompt          TEXT NOT NULL DEFAULT '',
  reflect_model_json      TEXT NOT NULL DEFAULT '{}',
  pass_score              INTEGER NOT NULL DEFAULT 80,
  branch_cond_json        TEXT NOT NULL DEFAULT '{}',
  pos_x                   INTEGER NOT NULL DEFAULT 0,
  pos_y                   INTEGER NOT NULL DEFAULT 0,
  created_at              INTEGER NOT NULL,
  updated_at              INTEGER NOT NULL,
  CONSTRAINT fk_aln_worker FOREIGN KEY(worker_id) REFERENCES worker_agentloop(worker_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_aln_worker ON agentloop_nodes(worker_id);

CREATE TABLE IF NOT EXISTS agentloop_edges (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL,
  from_node   TEXT NOT NULL,
  to_node     TEXT NOT NULL,
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_ale_worker FOREIGN KEY(worker_id) REFERENCES worker_agentloop(worker_id) ON DELETE CASCADE,
  CONSTRAINT fk_ale_from   FOREIGN KEY(from_node)  REFERENCES agentloop_nodes(id) ON DELETE CASCADE,
  CONSTRAINT fk_ale_to     FOREIGN KEY(to_node)    REFERENCES agentloop_nodes(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_ale_worker ON agentloop_edges(worker_id);
CREATE INDEX IF NOT EXISTS idx_ale_from  ON agentloop_edges(from_node);

CREATE TABLE IF NOT EXISTS agentloop_runs (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL,
  task        TEXT NOT NULL DEFAULT '',
  mode        TEXT NOT NULL DEFAULT 'strict',
  status      TEXT NOT NULL DEFAULT 'running',
  started_at  INTEGER NOT NULL DEFAULT 0,
  ended_at    INTEGER NOT NULL DEFAULT 0,
  total_calls INTEGER NOT NULL DEFAULT 0,
  last_output TEXT NOT NULL DEFAULT '',
  error_msg   TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  CONSTRAINT fk_alr_worker FOREIGN KEY(worker_id) REFERENCES worker_agentloop(worker_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_alr_worker ON agentloop_runs(worker_id);

CREATE TABLE IF NOT EXISTS agentloop_node_runs (
  id          TEXT PRIMARY KEY,
  run_id      TEXT NOT NULL,
  node_id     TEXT NOT NULL,
  node_type   TEXT NOT NULL DEFAULT '',
  session_id  TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'pending',
  round       INTEGER NOT NULL DEFAULT 0,
  started_at  INTEGER NOT NULL DEFAULT 0,
  ended_at    INTEGER NOT NULL DEFAULT 0,
  output      TEXT NOT NULL DEFAULT '',
  judge_json  TEXT NOT NULL DEFAULT '{}',
  error_msg   TEXT NOT NULL DEFAULT '',
  CONSTRAINT fk_alnr_run FOREIGN KEY(run_id) REFERENCES agentloop_runs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_alnr_run ON agentloop_node_runs(run_id);

