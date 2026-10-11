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
  -- 本轮对该 worker 工作区的净改动清单（filesnap 影子快照 diff 出来的数组）。
  -- 只有非空才写库；'[]'（无改动 / 本机无 git）与缺失一样，前端不显示芯片。
  files_json   TEXT NOT NULL DEFAULT '[]',
  -- 本轮开工 / 收尾两张影子快照的 tree 哈希（影子 git 对象库里的 tree id，40 位十六进制）。
  -- 只存指针不存正文：正文本来就在对象库里，这两个哈希就是「本轮改了什么」的坐标。
  -- 有了它，点开轮末收据里某个文件才能看到**那一轮**的增删行，而不是「该文件相对现在的差异」
  -- ——后者会被后续轮次的写入混进来。空串 = 那一轮没拍下快照（本机无 git / 快照超时），
  -- 前端据此说「无法回放」，而不是给一个看起来像答案的空 diff。
  snap_from    TEXT NOT NULL DEFAULT '',
  snap_to      TEXT NOT NULL DEFAULT '',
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

-- todos 表已于 v12 删除（老库里的残留由 migrateV12 负责 DROP）。
-- todo_write 工具本身保留：它回给模型的清单有用，只是不再落库，
-- 待办的真实来源一直是 messages.tool_calls（现算，见 internal/compaction/todo_ledger.go）。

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
  -- 本轮的压缩读数（不是流水，也不是原文）。形如 {"history":{...},"submit":{...}}，
  -- 每一段只有那一条路本轮真的跑过才存在；空串 = 本轮压根没有压缩读数。
  --
  -- 为什么只有读数、没有 before_json/after_json：前后两份全量住在 context_compactions，
  -- 在这里抄第二份就是第四个出处（会话级 /context-usage、逐次动作、逐节点各有一份口径），
  -- 而它换到的只有「两张表会各说一遍话」。本列换到的东西是：逐轮视图不必再靠
  -- session_id + round 回那张表拼「这一轮动没动手」。
  compaction_json     TEXT NOT NULL DEFAULT '',
  created_at          INTEGER NOT NULL,
  CONSTRAINT fk_round_trace_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_round_traces_session_id ON round_traces(session_id);
CREATE INDEX IF NOT EXISTS idx_round_traces_trace_id   ON round_traces(trace_id);
CREATE INDEX IF NOT EXISTS idx_round_traces_task_id    ON round_traces(task_id);

-- 【已退场的表，已于 v12 删除】compression_snapshots：会话级上下文压缩快照，
-- 曾经是 /context-usage 面板的数据源。internal/compression 包与它的读写适配器早已整体删除，
-- 退场时它无读者也无写者；migrateV9 把历史累计原地接管进 messages_compactions，
-- 所以面板读数不受影响，老库里的这张表由 migrateV12 DROP 掉。

CREATE TABLE IF NOT EXISTS role_presets (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL UNIQUE,
  role            TEXT NOT NULL DEFAULT '',
  system_prompt   TEXT NOT NULL DEFAULT '',
  mode            TEXT NOT NULL DEFAULT 'assistant',
  -- 该角色的默认工具白名单（JSON 字符串数组）。空串 = 不限制；"[]" = 限制但一个都没勾（零工具）。
  -- 两者必须可区分，否则「不限制」会被读成「什么都不给」。
  default_tools   TEXT NOT NULL DEFAULT '',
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
  -- 评审员节点明细落库：本跑次实际解析出的模型配置 / 实际下发的工具规格 / 累计 token 用量，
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
-- (session_id, seq) 是**唯一**索引，不只是加速器：
--   · seq 由 AppendArchive 在同一次临界区里取 MAX+1，重复 seq 意味着有一行的原文再也读不出来
--     （ListArchiveAfter 的增量口按 seq 切窗口，两条同号 → 后写的那条永远进不了召回索引）；
--   · 头部淘汰的判据也靠它：缓存只敢「丢掉 seq < minSeq 的那些」，前提是同号不会有两行。
-- 名字刻意与历史那个非唯一索引（idx_context_archives_session_id_seq）不同：同名会让
-- CREATE UNIQUE INDEX IF NOT EXISTS 在存量库上直接命中「名字已存在」而静默跳过，
-- 约束看似已声明、实则从未生效。存量库靠 migrateV5 的「白名单外即删」换掉旧索引，
-- 重复 seq 由 v15 迁移（dedupArchiveSeq）先renumber掉，否则唯一索引建不出来。
CREATE UNIQUE INDEX IF NOT EXISTS uq_context_archives_session_id_seq ON context_archives(session_id, seq);

-- 压缩审计（每一次压缩都留一行，messages 表全量不动）
-- 目的：回答「这次到底压了什么、压成了什么样、按什么参数压的」。
--   · context_archives 存的是**未被截断的原文**（防失忆，供召回）；
--   · compression_snapshots 已退场并在 v12 删除（快照包删除后无读者无写者）；面板那份水位读数
--     现在住 messages_compactions——一行一个会话，唯一读者是 /context-usage；
--   · 本表存的是**逐次压缩的前后两份数据 + 当时的生效参数**（供复盘「模型为什么突然不记得了」）。
--     三者语义不重叠：本表是唯一能回答「压缩前那 200 条到底是什么」的地方，
--     也是唯一能回答「哪一次压缩移出了哪几行 messages」的地方（folded_ids_json，v16）。
--
-- target 区分动的哪份数据：history=会话消息（ModelStep 自动路径与模型节点压缩入口的第一职责），
--   input=本轮那份要交给模型的上游投递（pendingInject，压完直接进模型；不碰会话历史，也不作为节点产出往下游传）。
CREATE TABLE IF NOT EXISTS context_compactions (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL DEFAULT '',
  session_id  TEXT NOT NULL,
  run_id      TEXT NOT NULL DEFAULT '',
  node_id     TEXT NOT NULL DEFAULT '',
  round       INTEGER NOT NULL DEFAULT 0,
  target      TEXT NOT NULL DEFAULT 'history',
  mode        TEXT NOT NULL DEFAULT 'auto',
  -- params_json 本次**真正生效**的压缩参数快照（预算/触发比例/头部保护…，含节点级覆盖）。
  -- 没有它，事后翻到一条压坏了的记录也不知道当时是哪颗旋钮拧到了哪里。
  params_json TEXT NOT NULL DEFAULT '{}',
  before_json TEXT NOT NULL DEFAULT '',
  after_json  TEXT NOT NULL DEFAULT '',
  -- len_* 是字符数（人看的口径），est_* 是 token 估算（判据用的口径）。两对都存：
  -- 判据按 token 算，但「压缩百分比」要能对得上用户在那份数据里看到的长度。
  len_before  INTEGER NOT NULL DEFAULT 0,
  len_after   INTEGER NOT NULL DEFAULT 0,
  ratio       REAL    NOT NULL DEFAULT 0,
  est_before  INTEGER NOT NULL DEFAULT 0,
  est_after   INTEGER NOT NULL DEFAULT 0,
  threshold   INTEGER NOT NULL DEFAULT 0,
  acted       INTEGER NOT NULL DEFAULT 0,
  blocked     TEXT NOT NULL DEFAULT '',
  reason      TEXT NOT NULL DEFAULT '',
  -- folded_ids_json（v16）：这一次**真的**软移出了 messages 的哪几行（id 的 JSON 字符串数组）。
  -- 只有手动压缩那一路会填：自动链路只在内存里折、不碰 messages，它没有「移出」这个动作可言。
  -- 没有这一列，本表答得上「这次压掉了多少 token」，答不上「压掉了哪几条」——
  -- 而后者才是「撤销这一次」的前提：折掉的名单在 CompactSessionNow 里算完就扔，库里查无此据。
  -- 空串 = 这一次一条都没移出（未动手 / 只改写了工具输出文本 / 名单没通过对账被拒）。
  -- 刻意不与 before_json 混用：那两份是按内容截断过的快照，看的是现场；这一列是行主键清单，点的是名。
  folded_ids_json TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  CONSTRAINT fk_ctxcompact_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_context_compactions_session_id ON context_compactions(session_id);

-- 会话级「上下文用量」汇总：一行一个会话，只存**最新**一次提交的读数与压缩前后两份整份请求。
-- 唯一读者是 /context-usage 面板（替代 compression_snapshots 那份，见 migrateV9 的原地接管）。
--
-- 列的取舍口径只有一条：**面板上看得见什么就存什么，面板没有的一律不落**。
-- 「哪一轮 / 哪个节点压的、第 3 到第 7 轮一共省了多少」不归它管——那些事实
-- agentloop_node_runs 与 round_traces 每轮都存了，在这里抄第二份就是冗余的第四个出处。
--
-- 六条裁定，写在这里以免后人「顺手补全」把它们当缺列加回来：
--   1. 覆盖写，不是流水。每次提交都覆盖读数那几列（sent_tokens / window_tokens / est_before /
--      est_after / threshold / segments_json / truncated），无论有没有压；只有压缩那几列
--      （compress_count / last_stage 与 before_json + after_json）在真压过时才动。
--      于是表体积是 O(会话数)，「每会话保留最近 N 行」的裁剪器不再需要。
--   2. 不落派生值。顶部百分比 = sent_tokens / window_tokens，五段占比 = 各自 tokens / window_tokens，
--      一律由读的一方现算——落派生值就是给「两个答案不一致」留位置。
--   3. sent_tokens 一列两用：既是面板顶部那个百分比的分子（provider 真吐回来的 promptTokens），
--      也是下一次提交的判据锚点。两处同源，锚点不必再扫 round_traces。
--   4. window_tokens 与 threshold 必须落：两者都是**当时**生效的数。worker 事后换模型或改配置，
--      拿现读配置去解释历史读数会得出另一个百分比。
--   5. 不存画布坐标：run_id / node_id / node_run_id / round 四列一律不要（本表一会话一行，
--      天生答不了「哪一次」，而那些归属在 agentloop_node_runs 里已经是持久化的事实）。
--      同样不要老快照那六列：compressed / last_dropped / last_shrunk / last_compacted /
--      last_estimated_chars / last_budget_chars（前四个是「压了什么动作」的流水字段，
--      后两个单位与 token 口径不同源，接管时原样搬一次即弃）。
--   6. 没压过时两份 JSON 留 '{}'，compress_count=0 与 last_stage='' 就如实表达「未触发」；
--      把 after_json 复制成 before_json 会让面板两栏显示同一份内容，读的人以为压缩白做了。
--      「为什么没压」属于诊断，走事件与日志（context_compact_skipped），不进这张表。
--
-- 不建任何二级索引：主键就是全部查询条件（WHERE session_id=?），一次读一行。
CREATE TABLE IF NOT EXISTS messages_compactions (
  session_id     TEXT PRIMARY KEY,
  compress_count INTEGER NOT NULL DEFAULT 0,
  last_stage     TEXT    NOT NULL DEFAULT '',
  sent_tokens    INTEGER NOT NULL DEFAULT 0,
  window_tokens  INTEGER NOT NULL DEFAULT 0,
  est_before     INTEGER NOT NULL DEFAULT 0,
  est_after      INTEGER NOT NULL DEFAULT 0,
  threshold      INTEGER NOT NULL DEFAULT 0,
  segments_json  TEXT    NOT NULL DEFAULT '[]',
  before_json    TEXT    NOT NULL DEFAULT '{}',
  after_json     TEXT    NOT NULL DEFAULT '{}',
  truncated      INTEGER NOT NULL DEFAULT 0,
  updated_at     INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_msgcompact_session FOREIGN KEY(session_id) REFERENCES worker_sessions(id) ON DELETE CASCADE
);

-- ============================================================================
-- 知识库（kb 域）：一个 worker 可以挂几台「目录型知识库」，每台指向本机一个目录。
-- 命名按规范 1 的 <域>_<实体>：knowledge_bases 是容器级实体（一台库一行），
-- knowledge_docs 是它的从表。见 docs/knowledge-base-embeddinggemma-qdrant.md。
--
-- 本域只存**台账**（哪个目录、有哪几篇、内容哈希是多少），不存向量也不存块正文：
-- 那两样在 Qdrant 里只有一份，抄进 SQLite 就是两处货币——改一边忘一边，且没有第三个出处裁决谁对。
-- 这里存在的唯一理由：增量入库要问「这个文件的内容哈希和上次一样吗」，
-- 那是按 kb_id 过滤的关系查询，向量库答不了。
--
-- 三条裁定：
--   1. status / last_error 必须落：一次整目录入库要跑几分钟，「库建好了但一篇都没灌进去」
--      和「灌好了」在界面上必须分得开，否则用户只能靠猜。
--   2. ingested_at 与 updated_at 分两列：前者只在**成功入库**时动，后者每次写行都动。
--      合成一列就答不了「这台库多久没重新灌过了」。
--   3. doc_count / chunk_count 是入库结束时的一次性快照，不是实时计数。
--      面板要精确数就现算 COUNT(*)，别让两份口径并存。
-- 时间戳一律毫秒 epoch（与全仓同一货币，不是秒）。
-- ============================================================================

CREATE TABLE IF NOT EXISTS knowledge_bases (
  id          TEXT PRIMARY KEY,
  worker_id   TEXT NOT NULL,
  name        TEXT NOT NULL,
  source_path TEXT NOT NULL,
  -- 最近一次入库时向量实际落在哪台 server 上（节点可改，留空＝全机默认 ai.kb.qdrantBaseUrl）。
  -- 存的是换好的生效值而不是用户填的原文，理由见 internal/kb/meta.go 的 Base.ServerURL。
  server_url  TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'empty',
  doc_count   INTEGER NOT NULL DEFAULT 0,
  chunk_count INTEGER NOT NULL DEFAULT 0,
  last_error  TEXT,
  ingested_at INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  CONSTRAINT fk_kbase_worker FOREIGN KEY(worker_id) REFERENCES workers(id) ON DELETE CASCADE
);
-- ListBases 的形状是 WHERE worker_id=? ORDER BY name ASC：复合索引一次覆盖过滤与排序，
-- 不必再为 worker_id 单建一枚（同列两条索引只会让「哪条在用」变成猜谜）。
CREATE INDEX IF NOT EXISTS idx_knowledge_bases_worker_id_name ON knowledge_bases(worker_id, name);

-- 一台库里的一篇文档。id = DocID(kbID, 绝对路径)，与向量侧的 doc 过滤键同源。
-- 外键级联是本表**唯一**的删除通道：DeleteBase 只删库行，靠这里把文档行一起带走
-- （契约测试用 pragma_foreign_key_check 钉它成立）。
CREATE TABLE IF NOT EXISTS knowledge_docs (
  id           TEXT PRIMARY KEY,
  kb_id        TEXT NOT NULL,
  source_path  TEXT NOT NULL,
  source_name  TEXT NOT NULL DEFAULT '',
  content_hash TEXT NOT NULL DEFAULT '',
  chunk_count  INTEGER NOT NULL DEFAULT 0,
  bytes        INTEGER NOT NULL DEFAULT 0,
  status       TEXT NOT NULL DEFAULT 'ok',
  last_error   TEXT,
  ingested_at  INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  -- manual=1 ⇒ 这一篇是面板「新增文档块」直接建出来的，磁盘上没有源文件；整目录扫描的剪枝那一步据此跳过它
  -- （否则用户刚加的块会被当成「文件已消失」静默删掉）。理由与补法见 internal/kb/meta.go 的 Doc.Manual
  -- 与 datasource.go 的 ensureColumn("knowledge_docs","manual",…)。存量库靠补列，这里只给新库出厂形状。
  manual       INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_kdoc_base FOREIGN KEY(kb_id) REFERENCES knowledge_bases(id) ON DELETE CASCADE
);
-- ListDocs 的形状是 WHERE kb_id=? ORDER BY source_path ASC；顺带它是「按库删向量」
-- 那条增量口径（删库前先列出它名下所有 doc）的取数路径。
CREATE INDEX IF NOT EXISTS idx_knowledge_docs_kb_id_source_path ON knowledge_docs(kb_id, source_path);
