-- mowen-worker 统一 schema（v5）
-- 本文件是「声明 = 实态」的唯一事实来源：所有列（含历史迁移列）都在此声明，
-- migrate() 只保留对极老库的补列兜底，不再承担常规建表。
--
-- 命名规范（v5 收口，改表 / 加列时按此对齐）：
--   1. 表名：snake_case + 复数名词；一对多关系的从表用「<主体>_<关联复数>」（agentloop_nodes）。
--      容器级实体（一个 worker 的唯一画布）用 <域>_<实体>：agentloop_graphs。
--   2. 列名：snake_case；存 JSON 文档的列一律以 _json 结尾（model_config_json / images_json）；
--      纯文本配置列不加后缀（user_memory / client_config）；毫秒时间戳一律 *_at，
--      起止成对用 started_at / ended_at（不再混用 finished_at / last_at）。
--   3. 索引名：idx_<表名>_<列名...>（复合索引按列顺序全写），全局唯一且可从名字读出归属。
--      主键 / UNIQUE 自带隐式索引，不再为同列重复建索引；无查询路径的索引不建。
--   4. 外键约束名 fk_*：保留历史简称（fk_ws_worker / fk_srv_cycle / ...）。
--      约束名不参与任何查询与界面，改名却要重建全表并让「就地迁移后的库」与本文件不再一致，
--      收益为零、风险极高，故作为**有意的例外**不纳入规范。
--
-- ⚠️ 语法约束（见 impl.splitStatements）：语句以「行尾分号」为结束标记，行注释必须以 -- 开头独占一行，
--    因此字符串字面量里不得出现分号，也不得在语句行尾追加分号以外的内容。
--
-- 依赖迁移列的索引不得放在此处（老库补列前建索引会失败）——v5 起所有列均已在此声明，该限制仅对
-- 未来新增列仍然成立。

PRAGMA foreign_keys = ON;

-- schema_meta 是版本记录表：key='version' 的 value 即当前 schema 大版本（由 migrate() 末尾落章）。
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
  model_config_json  TEXT NOT NULL DEFAULT '{}',
  config_dir         TEXT NOT NULL DEFAULT '',
  working_dir        TEXT NOT NULL DEFAULT '',
  mode               TEXT NOT NULL DEFAULT 'agent',
  memory_config_json TEXT NOT NULL DEFAULT '{}',
  default_session_id TEXT NOT NULL DEFAULT '',
  -- 历史迁移列（v5 / v7）：运行参数覆盖 + 用户记忆 + 客户配置。
  -- config_json 是 JSON 文档（故带后缀）；后两者是纯文本可编辑块（故不带后缀）。
  config_json        TEXT NOT NULL DEFAULT '{}',
  user_memory        TEXT NOT NULL DEFAULT '',
  client_config      TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);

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
-- 会话列表唯一的查询形状：WHERE worker_id=? AND status<>? ORDER BY updated_at DESC。
-- 故不再单建 status 索引（status 只作为 <> 过滤、且基数极低，走上面的复合索引更准）。
CREATE INDEX IF NOT EXISTS idx_worker_sessions_worker_id_updated_at ON worker_sessions(worker_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS messages (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  task_id      TEXT NOT NULL DEFAULT '',
  role         TEXT NOT NULL,
  -- 消息来源：user=用户原始提交；reviewer=评审委员会反馈（作为子任务的用户消息下发）。
  -- 用于前端/评审上下文区分「用户提问」与「评审员反馈」，不把反馈伪装成用户消息（需求第八节）。
  source       TEXT NOT NULL DEFAULT 'user',
  -- 本条消息发起者的角色名：user 恒为「我」；reviewer 为具体评审员名（与 source 配套）。
  source_name  TEXT NOT NULL DEFAULT '',
  content      TEXT NOT NULL DEFAULT '',
  -- tool_calls 是 OpenAI 协议字段名，不套 _json 后缀（见本文件头规范第 2 条的协议例外）。
  tool_calls   TEXT NOT NULL DEFAULT '',
  tool_call_id TEXT NOT NULL DEFAULT '',
  name         TEXT NOT NULL DEFAULT '',
  tokens       INTEGER NOT NULL DEFAULT 0,
  in_context   INTEGER NOT NULL DEFAULT 1,
  seq          INTEGER NOT NULL DEFAULT 0,
  -- 历史迁移列（v4 / v6 / v11 / v18）：思维链原文 + 附件引用 + 本轮执行轨迹。
  reasoning    TEXT NOT NULL DEFAULT '',
  images_json  TEXT NOT NULL DEFAULT '[]',
  attachments_json TEXT NOT NULL DEFAULT '[]',
  trace_json   TEXT NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL,
  CONSTRAINT fk_messages_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_messages_session_id_seq           ON messages(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_messages_session_id_in_context    ON messages(session_id, in_context);

-- chat_events（原 chat_log）：会话的「展示 + 执行轨迹」事件流。
-- 叫 log 名不副实——它既承载聊天行，也承载 role=trace_* 的执行轨迹行，本质是事件流。
CREATE TABLE IF NOT EXISTS chat_events (
  id         TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  task_id    TEXT NOT NULL DEFAULT '',
  role       TEXT NOT NULL,
  content    TEXT NOT NULL DEFAULT '',
  rendered   TEXT NOT NULL DEFAULT '',
  seq        INTEGER NOT NULL DEFAULT 0,
  -- 执行轨迹行（role in trace_node/trace_output/trace_edge）专用：
  --   name       执行节点名（如「模型思考」「判定」）
  --   guid       本次节点执行的唯一标识（runId:nodeId:step），输出子行据此归属
  --   parent_id  父 guid —— 输出子行指向它所属的「执行节点」guid
  --   status     1 正在执行 / 0 执行完成
  --   reasoning  模型节点的思维链（reasoning 事件增量累积），刷新/切会话后据此重建「推理」折叠行
  --   round      该次执行所属的轮次（历史库经 v27 迁移补列，前端分轮渲染的事实来源）
  name       TEXT NOT NULL DEFAULT '',
  guid       TEXT NOT NULL DEFAULT '',
  parent_id  TEXT NOT NULL DEFAULT '',
  status     INTEGER NOT NULL DEFAULT 0,
  reasoning  TEXT NOT NULL DEFAULT '',
  round      INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  CONSTRAINT fk_chatlog_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_chat_events_session_id_seq  ON chat_events(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_chat_events_session_id_guid ON chat_events(session_id, guid);
CREATE INDEX IF NOT EXISTS idx_chat_events_task_id        ON chat_events(task_id);

CREATE TABLE IF NOT EXISTS todos (
  id          TEXT PRIMARY KEY,
  session_id  TEXT NOT NULL,
  title       TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'pending',
  active_form TEXT NOT NULL DEFAULT '',
  metadata_json TEXT NOT NULL DEFAULT '{}',
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  CONSTRAINT fk_todos_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
-- 只留 (session_id, status)：单列 session_id 是它的前缀，重复建索引纯浪费写放大。
CREATE INDEX IF NOT EXISTS idx_todos_session_id_status ON todos(session_id, status);

-- 注：旧版一级调用追踪表 call_trace 已在 v56 从代码与建表语句中彻底移除；
-- 旧库中的残留表无害（无任何代码再引用），不再做 DROP，避免对既有库触发额外写操作。

-- 逐轮调用追踪（细粒度）：每一次模型调用循环内的一轮落一条。
-- 记录该轮「提交给模型的消息（带来源标注）+ 模型原始返回 + 空转检测对比」，
-- 用于在前端逐轮回看「运行到第几轮、提交什么、返回什么、内容来自 session 还是配置、
-- 返回是否重复且逐字对比」。始终记录（不受日志采样开关控制——采样表已作为冗余删除）。
-- 注：returned_tokens 同时是 /context-usage 面板「真实 promptTokens」的来源（与 provider 计费一致）。
CREATE TABLE IF NOT EXISTS round_traces (
  id                  TEXT PRIMARY KEY,
  session_id          TEXT NOT NULL,
  trace_id            TEXT NOT NULL DEFAULT '',
  task_id             TEXT NOT NULL DEFAULT '',
  round               INTEGER NOT NULL DEFAULT 0,
  seq                 INTEGER NOT NULL DEFAULT 0,
  submitted_messages  TEXT NOT NULL DEFAULT '',
  submitted_config    TEXT NOT NULL DEFAULT '',
  submitted_tools     TEXT NOT NULL DEFAULT '[]',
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
CREATE INDEX IF NOT EXISTS idx_round_traces_session_id ON round_traces(session_id);
CREATE INDEX IF NOT EXISTS idx_round_traces_trace_id   ON round_traces(trace_id);
CREATE INDEX IF NOT EXISTS idx_round_traces_task_id    ON round_traces(task_id);

-- 会话级上下文压缩快照（持久化，进程重启不丢；供 /context-usage 面板回填真实的
-- 「自动压缩 N 次 / 压缩后体量」。每次 BuildContext 截断时由 compression.Record 落库）。
-- session_id 即主键 → 不再重复建单列索引。
CREATE TABLE IF NOT EXISTS compression_snapshots (
  session_id           TEXT PRIMARY KEY,
  compressed           INTEGER NOT NULL DEFAULT 0,
  count                INTEGER NOT NULL DEFAULT 0,
  last_dropped         INTEGER NOT NULL DEFAULT 0,
  last_shrunk          INTEGER NOT NULL DEFAULT 0,
  last_compacted       INTEGER NOT NULL DEFAULT 0,
  last_estimated_chars INTEGER NOT NULL DEFAULT 0,
  last_budget_chars    INTEGER NOT NULL DEFAULT 0,
  last_compressed_at   INTEGER NOT NULL DEFAULT 0
);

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
CREATE INDEX IF NOT EXISTS idx_role_presets_sort_order ON role_presets(sort_order);

-- 模型配置值表：预置的模型连接配置（基本 URL 类型）。
-- built_in=1 表示种子内置不可删。全局默认模型配置独立存于 model_defaults 表。
CREATE TABLE IF NOT EXISTS model_configs (
  id                 TEXT PRIMARY KEY,
  name               TEXT NOT NULL,
  provider           TEXT NOT NULL DEFAULT 'openai',
  model              TEXT NOT NULL DEFAULT '',
  base_url           TEXT NOT NULL DEFAULT '',
  api_key            TEXT NOT NULL DEFAULT '',
  temperature        REAL NOT NULL DEFAULT 0.7,
  max_tokens         INTEGER NOT NULL DEFAULT 100000,
  timeout_ms         INTEGER NOT NULL DEFAULT 600000,
  connect_timeout_ms INTEGER NOT NULL DEFAULT 8000,
  max_retries        INTEGER NOT NULL DEFAULT 1,
  thinking           INTEGER NOT NULL DEFAULT 1,
  image_url_enabled  INTEGER NOT NULL DEFAULT 0,
  reasoning_effort   TEXT NOT NULL DEFAULT '',
  built_in           INTEGER NOT NULL DEFAULT 0,
  sort_order         INTEGER NOT NULL DEFAULT 0,
  created_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_model_configs_sort_order ON model_configs(sort_order);

-- 全局默认模型配置（单行）：所有 worker 的模型配置基础层。
-- 与 model_configs 解耦：选择预设时仅将预设字段拷贝到此表，不再引用 model_configs 行。
CREATE TABLE IF NOT EXISTS model_defaults (
  id                 TEXT PRIMARY KEY DEFAULT 'global',
  provider           TEXT NOT NULL DEFAULT 'openai',
  model              TEXT NOT NULL DEFAULT '',
  base_url           TEXT NOT NULL DEFAULT '',
  api_key            TEXT NOT NULL DEFAULT '',
  temperature        REAL NOT NULL DEFAULT 0.7,
  max_tokens         INTEGER NOT NULL DEFAULT 100000,
  timeout_ms         INTEGER NOT NULL DEFAULT 600000,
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
  ended_at    INTEGER NOT NULL DEFAULT 0,
  -- 已落库的用户消息 id：runOne 落库后置位，重启续跑时据此免重插（用户消息「正好一次」）。
  user_msg_id TEXT NOT NULL DEFAULT '',
  -- 任务链：评审「反馈回写 → 员工修订」闭环中，每轮修订是独立子任务，parent_task_id 指向上一轮任务，
  -- 根任务（用户原始提交）parent_task_id=''。
  parent_task_id TEXT NOT NULL DEFAULT '',
  -- root_task_id 冗余存本条任务链的根任务 id（我发的第一条）。有了它，查整条链只需一次
  -- WHERE root_task_id=? 排序，不必从最后一环沿 parent_task_id 层层回溯（故 parent 不建索引）。
  root_task_id   TEXT NOT NULL DEFAULT '',
  -- 任务来源：user=用户原始提交；reviewer=评审委员会反馈派生的修订子任务。
  -- source_name 本环发起者的角色名（user→「我」；reviewer→具体评审员名）。
  source      TEXT NOT NULL DEFAULT 'user',
  source_name TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tasks_worker_id_session_id_status_seq ON tasks(worker_id, session_id, status, seq);
CREATE INDEX IF NOT EXISTS idx_tasks_status                          ON tasks(status);
CREATE INDEX IF NOT EXISTS idx_tasks_root_task_id                    ON tasks(root_task_id);

-- ============================================================
-- 评审记录（原「工作室 = 评审委员会」概念已移除，需求第十一节「无工作室化」）
-- task_review_* 仅记录评审过程，绝不写 worker 的 messages / tasks 表（需求硬约束 C2/C5）。
-- 评审容器不再有 studios 实体：评审周期直接按 worker_id 归属（见 v21 迁移删 studios 表）。
-- 产物快照表 studio_review_artifacts 已删除（v5）：从无调用点，产物清单由 chat_events 的
-- tool 结果实时解析（handler.parseTaskArtifactsFromLog）。
-- ============================================================

CREATE TABLE IF NOT EXISTS task_review_cycles (
  id         TEXT PRIMARY KEY,
  task_id    TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  worker_id  TEXT NOT NULL DEFAULT '',
  cycle_no   INTEGER NOT NULL DEFAULT 0,
  status     TEXT NOT NULL DEFAULT 'reviewing',
  round      INTEGER NOT NULL DEFAULT 0,
  -- 串行阶段式进度（P1-5，R-7）：当前评审员下标 + 该评审员内部已审轮次（DB 为真相源）。
  reviewer_idx   INTEGER NOT NULL DEFAULT 0,
  reviewer_round INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  ended_at    INTEGER NOT NULL DEFAULT 0,
  -- 最后活动时间戳：启动时扫描「滞留周期」置 errored 的依据。
  updated_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_task_review_cycles_task_id   ON task_review_cycles(task_id);
CREATE INDEX IF NOT EXISTS idx_task_review_cycles_worker_id ON task_review_cycles(worker_id);

CREATE TABLE IF NOT EXISTS task_review_verdicts (
  id            TEXT PRIMARY KEY,
  cycle_id      TEXT NOT NULL,
  persona_id    TEXT NOT NULL DEFAULT '',
  persona_name  TEXT NOT NULL DEFAULT '',
  verdict       TEXT NOT NULL DEFAULT 'undecided',
  findings_json TEXT NOT NULL DEFAULT '[]',
  opinion_text  TEXT NOT NULL DEFAULT '',
  -- 裁决所属轮次：委员会面板按轮次独立展示。
  round         INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  CONSTRAINT fk_srv_cycle FOREIGN KEY(cycle_id) REFERENCES task_review_cycles(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_task_review_verdicts_cycle_id ON task_review_verdicts(cycle_id);

-- ============================================================
-- v15：评审员独立存储（深抽：独立包 src/internal/reviewer + 独立表）
-- 评审员是独立实体（v19 起直接归属员工，不再经 reviewer_assignments），
-- 运行历史（跑次/对话/决策）全部独立落表，与 worker message / task_review_* 零耦合。
-- ============================================================

CREATE TABLE IF NOT EXISTS reviewers (
  id                TEXT PRIMARY KEY,
  worker_id         TEXT NOT NULL DEFAULT '',
  name              TEXT NOT NULL,
  role              TEXT NOT NULL DEFAULT 'reviewer',
  system_prompt     TEXT NOT NULL DEFAULT '',
  model_config_json TEXT NOT NULL DEFAULT '{}',
  tool_config_json  TEXT NOT NULL DEFAULT '{}',
  working_dir       TEXT NOT NULL DEFAULT '',
  enabled           INTEGER NOT NULL DEFAULT 1,
  order_no          INTEGER NOT NULL DEFAULT 0,
  max_revisions     INTEGER NOT NULL DEFAULT 3,
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_reviewers_worker_id ON reviewers(worker_id);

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
  -- 评审员逐轮明细落库：本跑次实际解析出的模型配置 / 实际下发的工具规格 / 累计 token 用量，
  -- 以及每次提交给大模型的端点 URL（同一跑次各轮复用同一端点）。
  model_config_json TEXT NOT NULL DEFAULT '{}',
  tool_specs_json   TEXT NOT NULL DEFAULT '[]',
  token_usage_json  TEXT NOT NULL DEFAULT '{}',
  request_url       TEXT NOT NULL DEFAULT '',
  CONSTRAINT fk_rr_reviewer FOREIGN KEY(reviewer_id) REFERENCES reviewers(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_reviewer_runs_worker_id ON reviewer_runs(worker_id);
CREATE INDEX IF NOT EXISTS idx_reviewer_runs_task_id   ON reviewer_runs(task_id);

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
CREATE INDEX IF NOT EXISTS idx_reviewer_messages_run_id ON reviewer_messages(run_id);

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
CREATE INDEX IF NOT EXISTS idx_reviewer_decisions_run_id    ON reviewer_decisions(run_id);
CREATE INDEX IF NOT EXISTS idx_reviewer_decisions_worker_id ON reviewer_decisions(worker_id);

-- ============================================================================
-- Worker Agent Loop 画布（AgentLoop）：worker 自身的一对一属性（每个 worker 有且只有一份），
-- 描述该 worker「这一轮怎么干」。画布节点/连线样式与反思图一致，但多出判断/分支节点（judge/branch/validate）
-- 用于控制流程。创建 worker 时自动 seeds 一份默认画布（start→model→branch→tools→end，tools→model 回环）。
-- loop_type 记录该画布当前遵循的默认类型（standard/simple/reflection/plan-execute），切换类型即重 seeds 对应流程。
-- agentloop_graphs（原 worker_agentloop）：它是「一张图」这一实体，而非 workers 的属性附表，
-- 故按 <域>_<实体> 命名；worker_id 即主键 → 不再重复建单列索引。
-- ============================================================================

CREATE TABLE IF NOT EXISTS agentloop_graphs (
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
  -- pass_score<=0 表示不启用阈值（完全听模型判定），>0 表示「分数低于阈值强行判不通过」。
  -- 历史库默认 80 但引擎从不读取，故由 backfillAgentLoopPassScore 统一回填为 0 保留原行为。
  pass_score              INTEGER NOT NULL DEFAULT 0,
  branch_cond_json        TEXT NOT NULL DEFAULT '{}',
  pos_x                   INTEGER NOT NULL DEFAULT 0,
  pos_y                   INTEGER NOT NULL DEFAULT 0,
  created_at              INTEGER NOT NULL,
  updated_at              INTEGER NOT NULL,
  CONSTRAINT fk_aln_worker FOREIGN KEY(worker_id) REFERENCES agentloop_graphs(worker_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_agentloop_nodes_worker_id ON agentloop_nodes(worker_id);

CREATE TABLE IF NOT EXISTS agentloop_edges (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL,
  from_node   TEXT NOT NULL,
  to_node     TEXT NOT NULL,
  seq         INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_ale_worker FOREIGN KEY(worker_id) REFERENCES agentloop_graphs(worker_id) ON DELETE CASCADE,
  CONSTRAINT fk_ale_from   FOREIGN KEY(from_node)  REFERENCES agentloop_nodes(id) ON DELETE CASCADE,
  CONSTRAINT fk_ale_to     FOREIGN KEY(to_node)    REFERENCES agentloop_nodes(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_agentloop_edges_worker_id  ON agentloop_edges(worker_id);
CREATE INDEX IF NOT EXISTS idx_agentloop_edges_from_node  ON agentloop_edges(from_node);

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
  -- task_id 使「删除任务 / 清空会话」能精确级联清理运行记录（node_runs 随外键 CASCADE 自动删）。
  task_id     TEXT NOT NULL DEFAULT '',
  CONSTRAINT fk_alr_worker FOREIGN KEY(worker_id) REFERENCES agentloop_graphs(worker_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_agentloop_runs_worker_id ON agentloop_runs(worker_id);

CREATE TABLE IF NOT EXISTS agentloop_node_runs (
  id           TEXT PRIMARY KEY,
  run_id       TEXT NOT NULL,
  node_id      TEXT NOT NULL,
  node_type    TEXT NOT NULL DEFAULT '',
  session_id   TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL DEFAULT 'pending',
  round        INTEGER NOT NULL DEFAULT 0,
  started_at   INTEGER NOT NULL DEFAULT 0,
  ended_at     INTEGER NOT NULL DEFAULT 0,
  output       TEXT NOT NULL DEFAULT '',
  judge_json   TEXT NOT NULL DEFAULT '{}',
  error_msg    TEXT NOT NULL DEFAULT '',
  -- request_json / response_json：model 节点本次真正提交给 LLM 的请求体与返回的
  -- content/tool_calls/token 等，供「▶ 测试本次请求」与逐轮回看。
  request_json TEXT NOT NULL DEFAULT '{}',
  response_json TEXT NOT NULL DEFAULT '{}',
  CONSTRAINT fk_alnr_run FOREIGN KEY(run_id) REFERENCES agentloop_runs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_agentloop_node_runs_run_id ON agentloop_node_runs(run_id);

-- ============================================================
-- 团队（Phase 1 实体 + 成员关系）。
-- 团队编排的运行态（原 team_runs / team_run_items）已在 v5 删除：UI 只渲染本次请求的返回，
-- 没有「历史派发列表」入口，故落库是零消费方的写路径（见 src/internal/orchestration 包注释）。
-- ============================================================

CREATE TABLE IF NOT EXISTS teams (
  id                TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
  name              TEXT NOT NULL UNIQUE,
  description       TEXT,
  system_prompt     TEXT,
  manager_worker_id TEXT,
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS team_members (
  team_id      TEXT NOT NULL,
  worker_id    TEXT NOT NULL,
  role_in_team TEXT,
  priority     INTEGER NOT NULL DEFAULT 0,
  joined_at    INTEGER NOT NULL,
  PRIMARY KEY (team_id, worker_id),
  CONSTRAINT fk_tm_team   FOREIGN KEY(team_id)  REFERENCES teams(id)   ON DELETE CASCADE,
  CONSTRAINT fk_tm_worker FOREIGN KEY(worker_id) REFERENCES workers(id) ON DELETE RESTRICT
);
-- team_id 是主键最左前缀（隐式索引已覆盖）→ 只建 worker_id（worker 被团队引用时的 RESTRICT 检查）。
CREATE INDEX IF NOT EXISTS idx_team_members_worker_id ON team_members(worker_id);

-- 上下文无损副仓（防失忆 · C1）
-- 目的：工具结果的**原文**落入窗口之前先在此存一份，使后续无论发生
--   · 工具输出截断（ai.agent.toolOutputLimit）→ 中段永久不可见
--   · 旧工具结果清理（prune）→ 换占位符
--   · 上下文压缩（fullReplace / structuralCompact）→ 整段摘要为单条
-- 哪一种，原文都还能被「按用户本轮意图」重新检索回来。
-- 与之配套的是「意图感知召回」：见 src/internal/buildmessage/recall.go。
--
-- ⚠️ 写入红线：必须在 clip/truncateOutput **之前**写全文。
--    default_agent.go execTool 里 forModel := clip(...) 之后的 content 已是残废版本，
--    若用那个版本入库，本表就退化成 messages 表的副本，失去全部意义。
CREATE TABLE IF NOT EXISTS context_archives (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  seq          INTEGER NOT NULL DEFAULT 0,
  kind         TEXT NOT NULL DEFAULT 'tool',
  tool_call_id TEXT NOT NULL DEFAULT '',
  tool_name    TEXT NOT NULL DEFAULT '',
  args_brief   TEXT NOT NULL DEFAULT '',
  content      TEXT NOT NULL DEFAULT '',
  entities     TEXT NOT NULL DEFAULT '',
  is_error     INTEGER NOT NULL DEFAULT 0,
  size         INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL,
  CONSTRAINT fk_ctxarch_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_context_archives_session_id_seq ON context_archives(session_id, seq);
