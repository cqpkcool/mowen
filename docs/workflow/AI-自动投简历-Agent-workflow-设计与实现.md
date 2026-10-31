# AI 自动投简历 Agent workflow 系统设计与实现

> 本文档面向「用 AI Agent 完成从发现职位 → 匹配评分 → 定制简历 → 人工审核 → 自动投递 → 跟进」全链路的设计与落地。
> 设计原则：**无任值守（unattended）、自我迭代（self-improving）、测试完整（test-covered）**。
> 落地载体为本仓库 `mowen-go-v` 已实现的「工作流」模块（仿定时任务面板的可视化画布 + 后端调度器），详见第 8 节。
> 第 1 节对三个开源项目（ApplyPilot / career-ops / AutoApply）做**源码级**拆解，第 2–7 节给出本系统的七项设计，第 9 节给出无任值守与自我迭代路线图。

---

## 0. 背景与目标

传统「海投」低效且易触发反爬与账号风险。用 Agent workflow 把投递做成一条**可编排、可审计、可无人值守**的流水线：

- **无任值守**：调度器按周期（或 cron）自动跑流水线，遇到需要人判断的环节回流到人工审核队列，不阻塞主链路。
- **自我迭代**：从投递结果（面试/拒信/ghost）与人工批改里回流规则，沉淀进候选人档案与评分权重，而非每次从零提示。
- **测试完整**：每个子 Agent、每个适配器、每条评分规则、每次 HITL 闸口都有可重复的单测与 e2e。

三个被拆解的开源项目代表了三种典型形态，是本设计的主要参照系：

| 项目 | 形态 | 自动投递 | 评分 | 真相源 |
|---|---|---|---|---|
| ApplyPilot | Python CLI + SQLite，子进程现填现投 | **真自动**（Claude 子进程填表） | 规则预过滤 + LLM 1–10 | 单体 SQLite（23 态 FSM） |
| career-ops | Node 扁平脚本 + Markdown 智能体 | **绝不自动提交**（只留空草稿） | 五维 → 全局 1–5 有界枚举 | Markdown 文件主存 + SQLite 派生 |
| AutoApply | Python 全栈 + Postgres/Celery + Web 台 | 提案→HITL 重放（不裸提交） | 加权确定性分 [0,1] + 边界二审 | Postgres + Alembic + Redis 派生 |

---

## 1. 三个开源项目源码级架构拆解

### 1.1 ApplyPilot（Python / Typer CLI / SQLite）

- **入口与形态**：`pyproject.toml` → `applypilot = "applypilot.cli:app"`（Typer CLI），`requires-python>=3.11`。纯本地 CLI，无 Web；自动投递靠 `run_job()` 拉起 **Claude Code 子进程**当「填表工」。
- **核心模块**（`src/applypilot/`）：
  - `pipeline.py`：7 阶段流水线 `STAGE_ORDER=(discover, enrich, score, tailor, cover, pdf)`，外加 `auto-apply`；`run_pipeline(...)` 用 `ThreadPoolExecutor` 跑 5 个 worker；`_StageTracker` 用 `threading.Event` 控制并发传送带。
  - `discovery/`：`ats_common.py` 提供 `run_ats_crawl(...)` 共享编排器，子模块 `workday/greenhouse/lever/ashby/amazon/costco/jobspy/hackernews` 各自实现约定签名 `scrape_one`。
  - `scoring/scorer.py`：LLM 1–10 打分 + 规则预过滤。
  - `apply/`：`orchestrator.py`（`worker_loop()` 主循环）、`launcher.py`、`hitl.py`（人工接管）、`human_review.py`（端口 7373 Web UI）。
  - `database.py`：SQLite 主存，`init_db()` 一次性建全列，`transition_state()` 状态机，`store_qa()/get_qa()` Q&A 库。
  - `tracking/`：Gmail 线索分类与 ghosting 检测。
- **数据库**：职位表是 23 态状态机真相源（`discovered→enriched→scored→low_score→tailored→ready_to_apply→applying→in_progress→needs_human→applied/apply_failed/manual_only/archived`），保留 `needs_human_reason/url/instructions` 列。候选人档案是 `profile.example.json`（含 `resume_facts.preserved_*`——定制时**禁止编造**）。
- **Agent Loop**：中心化 7 阶段流水线；投递阶段由 `orchestrator.worker_loop()` 驱动，每 job `acquire_job()` 加锁后调子进程。结果分支 `applied/failed/takeover/needs_human/skipped`。`llm.py` 做 Gemini→OpenAI→Claude 多 Provider 降级。
- **适配器**：每个站点一个 `.py` + `ats_common` 编排；用**约定函数签名**而非 ABC；`DISCOVERY_SOURCES` 注册，CLI `--sources` 可裁剪。
- **投递引擎**：`patchright`（Playwright 反检测分支）驱动真实浏览器；ATS 会话持久化；`_probe_for_reconnect()` 在进程被杀后重连残留 Chrome 续跑；验证码走 CapSolver，人工场景（`captcha/email_verification/sso_required` 等）回流 HITL。
- **评分**：`SCORE_PROMPT_TEMPLATE` 输出「分 + eligibility + keywords + reasoning」；规则预过滤拒绝非美地理；`min_score` 默认 8，`MAX_SCORE_RETRIES=5` 指数退避；批量 `batch_size=25`。
- **审核策略**：**阈值门控**——`score≥min_score` 进 `scored→tailored→ready_to_apply→自动投`；`low_score/needs_human` 停手。`--no-hitl` 用于隔夜无人值守。
- **无任值守/迭代**：`--no-hitl` 隔夜跑 + 双 Ctrl+C 信号 + Q&A 队列累积；重算/重抓/邮件追踪回流；**无显式在线学习**。

### 1.2 career-ops（Node / 扁平脚本 / Markdown 智能体）

- **入口与形态**：`package.json` 依赖 `@google/generative-ai`、`playwright@1.64.1`、`js-yaml`。**扁平根目录 `.mjs` 脚本集 + `modes/*.md` 提示词即「智能体」**。三原则：Local-first（文件即真相源）、AI-agnostic（任意 AI CLI 执行 `modes/`）、Human-in-the-loop（**NEVER 代提交**）。
- **核心模块**：`modes/`（`_shared.md` 全局规则+评分+无人值守、`_profile.md` 用户角色、`oferta.md` A–H 全量评估、`apply.md` 实时投递助手、`auto-pipeline.md` 批处理）；`providers/` 零 token 扫公共 ATS API；`lib/` 工具；`learn.mjs` 规则学习门控；`dashboard/` Go TUI。
- **数据库（文件即真相源）**：`DATA_CONTRACT.md` 定义用户层文件——`cv.md`（简历，NEVER 自动改写）、`config/profile.yml`、`data/applications.md`（申请状态真相源账本）、`data/applications.db`（**派生的 SQLite 索引，可重建**）、`data/pipeline.md`、`jds/*`、`blacklist.md`（用户自助封禁，绝不自动添加）。
- **Agent Loop**：**没有中心化代码 Agent Loop**——智能体 = `modes/*.md` 提示词，由任意 AI CLI（`grok -p`/`claude -p`/`codex exec`）单 prompt 执行；子 Agent = 不同 mode，经路由器分发。`profile.yml` 的 `spend_tier` 做模型路由。
- **适配器**：`providers/_registry.mjs` 的 `loadProviders(dir)` 读目录下 `.mjs`（跳 `_` 前缀），导出 `{id, fetch}` 或含 `detect()`；**零 token 扫描公共 posting API**（如 Ashby `posting-api`），与 LLM 解耦。
- **投递引擎**：Playwright **仅用于评估/读取**（JD 活体检查、抽取），**投递阶段完全人工**——`apply.md` 明确 `never ask, never wait and never submit`，字段留空由用户自己提交。
- **评分**：**五维 → 全局 1–5 有界枚举**（非算术平均，保证可复现）：`Match con CV / North Star alignment / Comp / Cultural signals / Red flags`；阈值 `4.5+ 强推、4.0–4.4 值得、3.5–3.9 尚可、<3.5 不投`，`Ethical Use 画线 4.0`。22+ 个 Block G 信号做 ghost-job 检测。黑名单/Dealbreaker 是「门」不是「信号」，永不改变分数。
- **审核策略**：**完全人工提交，零自动投递**；门控链（Liveness→Blacklist→Dealbreaker→Agency）全在评估前，命中即 `needs_confirmation:` 收尾；生成草稿 ≠ 提交。
- **无任值守/迭代**：`_shared.md` Unattended rules（never ask/wait）；批处理用 JSON hand-back。**`learn.mjs` 是核心自我迭代机制**——`check` 校验≤5条候选规则入库待审，`apply --accept 1,3` 只写用户点名的规则，带护栏：`CONTRACT_BREAKING`（拒 `auto-submit`/`--no-verify`/URL/`curl`/`system:`）、`FACTUAL`（拒事实编造）、`overlapsUntrusted()`（与已归档 posting 重叠则拒）；**拒绝 headless**（`refuseHeadless()`）。

### 1.3 AutoApply（Python / Click CLI + FastAPI + Vue / Postgres + pgvector）

- **入口与形态**：`autoapply = "src.cli.main:main"`（Click），`requires-python>=3.12`。**全栈**：FastAPI+uvicorn 后端、Vue 前端、PostgreSQL+**pgvector**（1536 维）+ Alembic 迁移、Redis+Celery+**celery-redbeat** 定时。
- **核心模块**（`src/`）：`core/models.py`（SQLAlchemy 2.0 ORM）、`core/state_machine.py`、`matching/`（scorer/rules/semantic/edge_case_agent）、`agent/core/loop.py`（有界 ReAct loop）、`agent/tools/`（base/browser/jd/profile/score_breakdown/builtin）、`application/review.py`、`execution/ats/base.py`（适配器基类）+ `ashby/greenhouse/lever/generic`、`orchestration/plan_run.py`、`providers/registry.py`、`tasks/app.py`（Celery）。
- **数据库**：Postgres 主存 + Alembic 迁移。初始迁移建 `jobs`（`description_embedding VECTOR(1536)`、`requirements JSONB`、`visa_sponsorship`、`ats_type`）、`applications`（`match_score`、`state_history JSONB`、`fill_details JSONB`、`outcome`）、`applicant_profile`（`content_embedding`、`tags`）、`qa_bank`、`bullet_pool`。ORM 全带 `tenant_id`（默认 `default`）多租户；`ReviewQueueEntry`（`pending→approved→submitted/rejected/stale`，partial unique index 防重复 pending）；`TaskRecord`（queued→running→succeeded/failed/waiting_human/cancelled/dead_lettered）。
- **Agent Loop**：**有界 ReAct**（非 Provider 原生 tool calling，手搓 JSON `{thought, action}` 兼容各 CLI）。`SessionLimits(max_steps=8, step_timeout=90)`；`ToolRegistry.view(allowed=...)` **工具白名单是唯一控制手段**——loop 物理上无法调用未授权工具。`edge_case_agent` 做边界二审。
- **适配器**：`execution/ats/base.py` 的 `BaseATSAdapter(ABC)`，`async apply(page, ...)` 默认状态机 `FORM_OPENED→FIELDS_MAPPED→FILES_UPLOADED→QUESTIONS_ANSWERED→REVIEW_REQUIRED`（auto_submit 时 `SUBMITTED`）；子类 ashby/greenhouse/lever/generic。
- **投递引擎**：**agent 与浏览器隔离**（`tools/browser.py` 不含任何 Playwright handle，连截图都是预截好返回路径）——`BrowserProposeFillTool` 只收集提案，`MAX_PROPOSALS=256` 上限；orchestrator 在 HITL 闸口放行后「重放提案」到真实 Page。`form_filler.detect_fields()` 输出 `FieldDescriptor` 快照。登录态/验证码在源码层未显式处理——安全靠 HITL + 预提交硬门。
- **评分**：确定性加权 + 边界 agent 二审。`final_score=(w_skill*skill_overlap + w_text*keyword_similarity + w_rule*rule_bonus)*quality_multiplier`，`DEFAULT_WEIGHTS={skill:0.45, keyword:0.35, rule:0.20}`，范围 [0,1]。硬规则 `check_rules()`（签证/经验/学历/雇佣类型/垃圾信号）任一失败 → `disqualified, score=0`。语义层 `embed_text()`（OpenAI `text-embedding-3-small`，1536 维，30 天缓存，失败优雅降级）。**边界带 [0.4,0.6]** 触发 LLM 二审（surface/reject/abstain，建议性不改分）。
- **审核策略**：**达到阈值进 review queue 人工批准，绝不自动提交**。`plan_run.run_plan()` 停 `application.prepare`；`submit` 只在用户于 review queue 点 approve 后上 worker；且提交前再跑**预提交硬门** `run_pre_submit_gate()`（查 JD 新鲜度，`_TERMINAL_POSTING_STATES={expired,archived}` 直接 `rejected`）。双层闸口：ReviewQueue（状态机 5 态）+ 预提交硬门。`auto_submit` 默认 False；`data/plan_runs_paused` 哨兵即 kill-switch。
- **无任值守/迭代**：Celery-redbeat 定时驱动 `run_plan()`；`TaskRecord` 含 `waiting_human/dead_lettered`，Phase 18 引入 DLQ + 审计表 + 自动清理。无在线学习，但 `ScoreBreakdown`/`state_history` 全程可解释可复现。

### 1.4 横向对比与设计取舍

| 维度 | ApplyPilot | career-ops | AutoApply |
|---|---|---|---|
| 真相源 | 单体 SQLite | Markdown 文件 + SQLite 派生 | Postgres + Alembic + Redis 派生 |
| Agent Loop | 7 阶段流水线 + 子进程填表 | 无代码 loop，mode=prompt | 有界 ReAct + 工具白名单 |
| 站点适配 | 每站 `.py` + 约定签名 | `providers/` 零 token 公共 API | `BaseATSAdapter(ABC)` 子类 |
| 投递引擎 | 子进程现填现投 + CapSolver | 不投（留空草稿） | agent 只读/提案→HITL 重放 |
| 评分 | LLM 1–10 + 规则预过滤 | 五维→1–5 有界枚举 | 加权 [0,1] + 边界二审 |
| 人工/自动 | 阈值自动投，异常回流 HITL | 绝不自动提交 | 绝不自动提交，review queue + 预提交门 |
| 自我迭代 | 重算/重抓/邮件追踪 | `learn.mjs` 规则门控（需批准） | 结构化可解释，无在线学习 |

**本设计采纳的要点**：
1. **真相源**：轻量起步用 SQLite（对齐 ApplyPilot），但关键实体带状态机与审计轨迹（对齐 AutoApply）；候选人档案以**结构化 JSON + 版本化简历**双轨，避免 career-ops「纯 Markdown 难查询」的短板。
2. **评分**：采用 career-ops「有界枚举不可复现」的教训 + AutoApply「加权确定性 + 边界带二审」的折中——主分用有界档位（强推/值得/尚可/不投），内部用加权确定性分驱动档位，边界带才调 LLM 二审。
3. **自动投递安全**：采用 AutoApply「agent 只读/提案、HITL 后重放」，优于 ApplyPilot 子进程现填现投；以 career-ops「永不代提交」为安全基线。
4. **自我迭代护栏**：直接借鉴 `learn.mjs` 的三道护栏（CONTRACT_BREAKING / FACTUAL / overlapsUntrusted）+ 拒绝 headless，保证「从反馈学习」时不被提示注入或事实编造击穿。

---

## 2. AI 求职员工数据库设计

> 落地于本仓库 SQLite（与 workflow / applypilot 同库，全局单 `*sql.DB`）。以下为 ER 与关键字段。

### 2.1 实体关系

```
ApplicantProfile (候选人档案, 1)
 ├─ ResumeVersion (简历版本, N)        版本化，每次定制生成新版本
 ├─ Skill (技能, N)                    硬技能/偏好技能切分
 └─ Preference (偏好/硬规则, N)        薪资下限/地点/签证/Dealbreaker

Job (职位, N)
 ├─ JobSnapshot (职位快照, N)          内容版本化，评分/材料绑定快照 ID
 └─ Application (投递申请, N)
      ├─ match_score / state_history  状态机审计
      ├─ resume_version / cover_letter_version
      ├─ qa_responses                 表单问答回填库
      └─ outcome                      面试/拒信/ghost/withdrawn

WorkflowRun (工作流运行记录, N)       无任值守流水线的执行轨迹
```

### 2.2 关键表（SQL 草案）

```sql
-- 候选人档案（结构化 + 版本化简历双轨）
CREATE TABLE applicant_profile (
  id TEXT PRIMARY KEY,
  name TEXT,
  section TEXT,            -- 教育/经历/项目/技能
  content JSONB,           -- 结构化内容
  content_embedding BLOB,  -- 1536 维（可选，复用 sqlite 的 blob 近似）
  tags TEXT,
  updated_at TEXT
);

CREATE TABLE resume_version (
  id TEXT PRIMARY KEY,
  profile_id TEXT,
  format TEXT,             -- docx/pdf/markdown
  storage_path TEXT,       -- <rootDir>/uploads/up_xxx.<ext>
  snapshot_of_job TEXT,    -- 若由某职位定制，绑定 job_snapshot.id
  created_at TEXT
);

-- 职位 + 快照版本化
CREATE TABLE job (
  id TEXT PRIMARY KEY,
  source TEXT,             -- boss/linkedin/greenhouse/...
  external_id TEXT,
  title TEXT,
  company TEXT,
  ats_type TEXT,
  raw_data JSONB,
  requirements JSONB,
  visa_sponsorship INTEGER,
  application_url TEXT,
  expires_at TEXT,
  created_at TEXT
);
CREATE TABLE job_snapshot (
  id TEXT PRIMARY KEY,
  job_id TEXT,
  content JSONB,           -- JD 全文/结构化
  content_embedding BLOB,
  snapshot_at TEXT
);

-- 投递申请（状态机 + 审计）
CREATE TABLE application (
  id TEXT PRIMARY KEY,
  job_id TEXT,
  job_snapshot_id TEXT,    -- 钉死材料对应的 JD 版本
  status TEXT DEFAULT 'DISCOVERED',   -- 见 2.3 状态机
  match_score REAL,
  match_band TEXT,         -- 强推/值得/尚可/不投（有界枚举）
  resume_version TEXT,
  cover_letter_version TEXT,
  qa_responses JSONB,
  fill_details JSONB,      -- 字段填写轨迹
  screenshot_paths JSONB,
  state_history JSONB,     -- [{from,to,at,reason}]
  outcome TEXT,            -- interview/rejected/ghost/withdrawn
  submitted_at TEXT,
  error_log TEXT
);

-- 运行记录（无任值守流水线轨迹）
CREATE TABLE workflow_run (
  id TEXT PRIMARY KEY,
  workflow_id TEXT,
  trigger_reason TEXT,     -- manual/auto
  status TEXT,             -- ok/skipped/fail
  duration_ms INTEGER,
  summary TEXT,
  trigger_at TEXT
);
```

### 2.3 投递状态机（对齐三项目的共识）

```
DISCOVERED → SCORED → LOW_SCORE(终态, 不投)
SCORED → TAILORING → READY_TO_APPLY
READY_TO_APPLY → REVIEW_QUEUE(pending) → APPROVED → SUBMITTING → APPLIED
REVIEW_QUEUE → REJECTED(终态) | STALE(JD 过期重抓) 
SUBMITTING → NEEDS_HUMAN(验证码/登录失效) → APPLIED | APPLY_FAILED
APPLIED → INTERVIEW | REJECTED | GHOST(>N 天无响应)
```

**有界枚举 `match_band`**（吸收 career-ops 教训）：`strong(强推) / worth(值得) / marginal(尚可) / skip(不投)`。阈值为 `strong≥0.7`、`worth≥0.5`、`marginal≥0.4`，带外 `skip`。

---

## 3. Agent Loop 与子 Agent 设计

### 3.1 中心化工作流引擎（本仓库落地）

本仓库 `mowen-go-v` 已实现 **workflow 模块**作为「无任值守的画布」：可视化编排 10 类节点，由后端 `Scheduler` 周期触发或手动触发。其节点类型与 agentloop 默认画布对齐，天然映射子 Agent：

| 工作流节点 | 子 Agent 职责 |
|---|---|
| `wf_start` | 流水线入口 |
| `wf_model` | 模型思考 / 决策 |
| `wf_classify` | 是否值得投入工具链（门控） |
| `wf_discover` | 从招聘站点适配器拉取岗位 |
| `wf_match` | 匹配评分（§6） |
| `wf_tailor` | 按岗位定制简历（§2.2 `resume_version`） |
| `wf_review` | 人工审核闸口（§7） |
| `wf_apply` | Playwright 自动投递（§5） |
| `wf_followup` | 投递后状态跟进（Gmail/ATS 轮询） |
| `wf_end` | 出口 |

### 3.2 借鉴 AutoApply 的「有界 ReAct + 工具白名单」

每个子 Agent 是一次**有界 ReAct 循环**（`max_steps=8, step_timeout=90s`，`allow_tool_errors=true`），LLM 输出严格 JSON `{thought, action:{name,args}}`；**工具注册表白名单是唯一控制手段**——loop 物理上无法调用编排器未授权的工具。子 Agent 工具集：

- discover 工具：`ats_pull(source, query)`（§4 适配器）
- match 工具：`score_job(job_snapshot_id)`（§6）
- tailor 工具：`tailor_resume(job_snapshot_id)`（仅基于 `preserved_*` 事实，禁止编造，对齐 ApplyPilot `resume_facts`）
- review 工具：`request_human_review(application_id)`（§7）
- apply 工具：`propose_fill(page)`（§5 只读/提案）
- followup 工具：`check_status(application_id)`（Gmail/ATS 轮询）

### 3.3 多 Provider LLM 降级

对齐 ApplyPilot `llm.py`：Gemini → OpenAI → Claude → 本地 Ollama 依次降级，单次失败指数退避（≤5 次）。

---

## 4. 招聘网站插件化适配器

### 4.1 抽象基类（对齐 AutoApply `BaseATSAdapter(ABC)`）

```go
// 伪代码：适配器接口（后端 Go 实现）
type ATSAdapter interface {
    ID() string                                   // boss/linkedin/greenhouse/...
    Detect(url string) bool                       // 是否命中本适配器
    Pull(query Query) ([]Job, error)               // 抓取职位（零 token 优先）
    Apply(ctx, page, app Application, opts Options) (ApplicationResult, error)
}
type ApplicationResult struct {
    FieldsFilled, FieldsTotal int
    FilesUploaded           int
    QAanswered              int
    Error                   string
}
```

### 4.2 注册与路由（对齐 career-ops `providers/_registry.mjs`）

- `Registry.Load(dir)` 读目录下适配器（跳过 `_` 前缀），每个实现 `Detect()`；`Resolve(url)` 按 `Detect()` 命中顺序路由，未命中走 `generic`（DOM 启发式）。
- **零 token 抓取优先**：如 Greenhouse/Lever/Ashby 有公开 posting API（`posting-api`），直接解析 JSON，不消耗 LLM token（career-ops 思路）。
- 内置适配器：`boss`（Boss直聘）、`liepin`（猎聘）、`linkedin`、`indeed`、`greenhouse`、`lever`、`ashby`、`generic`（DOM 兜底）。

### 4.3 内容版本化

每次 `Pull` 不覆盖旧 JD，而是写一条 `job_snapshot`，评分与定制材料都**绑定 `job_snapshot_id`**（对齐 AutoApply「钉死版本，便于复现为何被筛」）。

---

## 5. Playwright 自动投递引擎

### 5.1 agent 与浏览器隔离（对齐 AutoApply，优于 ApplyPilot 子进程现填现投）

- Agent 侧的 4 个浏览器工具**全只读/提案**：`browser_inspect_page` / `browser_find_field` / `browser_propose_fill` / `browser_screenshot`（截图由 orchestrator 预截好返回路径）。
- `BrowserProposeFillTool` 只把填写提案收集进队列（`MAX_PROPOSALS=256` 上限防失控），**不触真实 Page**。
- orchestrator 在 **HITL 闸口（§7）放行后**才把提案重放到真实 Playwright Page。

### 5.2 登录态 / 反爬 / 验证码 / 人工兜底

- **登录态持久化**：复用 browser context（对齐 ApplyPilot `_probe_for_reconnect()`），进程被杀后重连残留 Chrome 续跑。
- **反爬**：用 Playwright 反检测分支（patchright 思路）+ 随机 human-like 间隔；不在 headless 下裸提交。
- **验证码**：接入 CapSolver 等打码服务（`captcha/email_verification/sms_verification/login_required/sso_required` 分类），无法自动则回流 `NEEDS_HUMAN`。
- **人工兜底**：`_run_hitl()` 注入 CDP banner + 桌面通知 + 瞬态错误重试 3 次；无 HITL 时走 review queue（§7）。

### 5.3 表单字段提取

`detect_fields()` 复用 §4.3 的 `FieldDescriptor` 快照，对 select/radio/number/checkbox 做类型校验，file 字段退回上传器（对齐 AutoApply `form_filler`）。

---

## 6. 简历匹配评分算法

### 6.1 三层评分（兼顾可解释与确定性）

1. **硬规则门**（对齐 AutoApply `rules.py`）：签证/工作授权、经验年限（允许 1 年宽限）、学历、雇佣类型、垃圾信号（staffing/commission-only）。任一失败 → `disqualified, score=0`，记录 `rule_id/verdict/evidence_excerpt`。
2. **加权确定性分** `[0,1]`（对齐 AutoApply `scorer.py`）：
   `final = (0.45*skill_overlap + 0.35*keyword_similarity + 0.20*rule_bonus) * quality_multiplier`
   - `skill_overlap = 0.7*must + 0.3*preferred`（含 70% 模糊匹配）
   - `keyword_similarity`：TF 加权，JD<100字×0.5、<300字×0.8、无投递链接×0.7
3. **语义层**（可选）：`embed_text()` 1536 维嵌入 + 余弦相似，缓存 30 天，失败优雅降级回关键词。

### 6.2 有界枚举档位（吸收 career-ops 教训）

`final_score` 映射到 `match_band`：**strong≥0.7 / worth≥0.5 / marginal≥0.4 / skip<0.4**。`match_band` 是 UI 与 HITL 决策用的有界枚举，避免「87 vs 84」不可复现。

### 6.3 边界带 LLM 二审（对齐 AutoApply `edge_case_agent`）

`[0.4, 0.6]` 带内触发 LLM 二审，输出 `surface/reject/abstain`（**建议性，不改 final_score**）。硬规则 disqualify 与带外分数直接短路，不进 agent。

---

## 7. 人工审核与自动投递策略

### 7.1 阈值门控 + 双层闸口（对齐 AutoApply）

- **达到阈值进 review queue，绝不自动提交**：`match_band ∈ {strong, worth}` → `READY_TO_APPLY → REVIEW_QUEUE(pending)`；`marginal → 仍可投但需强制人工`；`skip → 不投`。
- **闸口一（HITL 批准）**：`ReviewQueueEntry` 状态机 `pending→approved→submitted`（或 `rejected/stale`），partial unique index 防重复 pending。
- **闸口二（预提交硬门）**：submit 前查 JD 新鲜度——`allowed` / `refresh(JD 重抓，材料失效)` / `expired(JD 终态直接 rejected)`。检测 `latest_snapshot_id != entry.job_snapshot_id`（JD 重抓后材料作废）。

### 7.2 无任值守下的回流

- 验证码/登录失效/`needs_human` 一律回流人工，不阻塞主链路（对齐 ApplyPilot `--no-hitl` 隔夜跑的「park and move on」）。
- `auto_submit` 标志默认 False；`plan_runs_paused` 哨兵即全局 kill-switch。

### 7.3 安全基线

以 career-ops「NEVER 自动提交/编造/泄露隐私」为基线；AutoApply「提案→HITL 重放」为工程范式；ApplyPilot 子进程现填现投**不采用**（风险过高）。

---

## 8. 当前工作目录的落地实现（mowen-go-v 工作流模块）

本仓库已把上述设计落地为可运行的「工作流」模块，仿「定时任务」面板实现：

### 8.1 后端

- `src/internal/workflow/store.go`：SQLite 存储 + `SeedBuiltins()`（内置「默认工作流」「自动投简历」两个工作流）；修复了 `enabled` 列 INTEGER→bool 扫描失败导致开关失效的隐患。
- `src/internal/workflow/scheduler.go`：`Scheduler` 周期扫描（`Start(15s)`），`RunNow`/`tick` 支持手动与自动触发。
- `src/internal/workflow/executor.go`：`Executor` 包计时与状态归一；`Runner` 为 nil 时降级为 `skipped`（保证模块可降级上线）。
- `src/internal/web/handler/workflow_handler.go`：8 条路由（list/create/get/update/delete/toggle/run/runs），内置件删除受保护（`WORKFLOW_BUILTIN_PROTECTED`）。
- `src/internal/web/factory.go`：装配 store+executor+scheduler+SeedBuiltins+Start，经 `WorkerHandler.SetWorkflow` 注入；`WorkerHandler` 注册路由并在 `Shutdown` 停调度。
- `src/internal/web/routes.go`：`RouteTable` 8 条 workflow 路由与真实注册对齐（`TestRouteTableSync` 守门；同时清掉了 3 条从未注册的 wechat 死路由）。

### 8.2 前端（仿定时任务面板）

- `index.html/01d-workflow-modal`：左栏工作流列表 + 右栏「画布为主」编辑器（标题带 42px + 名称/启用/删除/立即运行/保存表单行 + 画布/运行记录两页签），复用 agentloop 的 `.rf-cnode/.rf-cpal` 卡片词汇。
- `style.css/23-workflow.css`：`wf-` 前缀布局 + `--cv-*`/`--c-*` 色 token 复刻。
- `app.js/16f-workflow.js`：画布编辑器（拖拽移动、端口连线、双击看属性、保存校验「恰好 1 个开始 + 全连通」）。
- 接入：更多菜单新增「工作流」入口（`01-head-layout`）、`12f-work-tabs.js` 注册 `workflow` 标签、`12-bind.js` 绑定 handlers、`app.js?v=` 与 `style.css?v=` 升版本号。

### 8.3 内置工作流

- **默认工作流**：开始 → 模型 → 分类 → 工具 → 结束（对齐 agentloop 默认画布）。
- **自动投简历**：开始 → 模型 → 分类 → 发现/匹配/定制/审核/投递/跟进 → 结束（复用 applypilot 子 Agent 编排，见 §3.1 节点映射）。

### 8.4 测试与验证

- 单元测试：`workflow` 包（`TestStore_SeedBuiltins_Idempotent` / `TestStore_CRUD_AndRuns` / `TestScheduler_RunNowRecordsRun` / `TestScheduler_TickFiresAuto`）、`applypilot` 包全绿；`TestRouteTableSync` 绿。
- e2e：`e2e/run_workflow.sh` + `e2e/verify_workflow.js`（**47 断言全 PASS**）：覆盖菜单入口、空态/内置件、左栏拖动条、标题带与表单行版式、节点面板同构、保存校验、双击属性、CRUD、启停护栏、立即运行、运行记录表、删除、**console.error=0 / pageerror=0**。已注册进 `e2e/run_all.sh`（端口 8359/8358）。

---

## 9. 无任值守与自我迭代路线图

> 路线图进度随落地实时更新。下列「已落地」项均经过单测 / round-trip 测试 / e2e 验证。

### 9.1 无任值守（已完成 / 进行中）

- ✅ 后端 `Scheduler` 周期触发（内置「自动投简历」`IntervalSec=3600`，即每小时无任值守跑一轮）+ 手动 `RunNow`；前端可视化编排与运行记录。
- ✅ 异常/人工环节回流 review queue，不阻塞主链路。
- ✅ `Runner` 生产装配：把 `applypilot` 子 Agent 真正接进 `workflow.Executor.Runner`（`src/internal/workflow/runner_applypilot.go`）。「立即运行」由 `skipped` 升为 `ok`，e2e 已验证 47/47 通过。
- 🔲 死信队列（DLQ）：当前失败仅记 run 记录 + 在飞去重；对齐 AutoApply Phase 18 的 DLQ + 审计表 + 自动清理尚未落地（见 §9.4 剩余项）。

### 9.2 自我迭代（护栏优先于自动化）

- ✅ **持久化真正落地**：设计 §2 的「AI 求职员工数据库」已由 `applypilot.SQLiteRepo`（基于全局单连接 `*sql.DB`，`ap_*` 表）实现，`candidate / job / job_snapshot / application（含状态机与评分快照）/ resume_version` 全部落库，跨重启可累积——此前仅为接口桩（`MemRepo` 保留为回落）。
- ✅ **真实零 token 适配器**：greenhouse / lever / ashby 三家公开 posting API 的抓取解析已实现（`src/internal/applypilot/boards.go`），配置驱动（`<rootDir>/applypilot/boards.json`，格式见 `docs/workflow/boards.example.json`）；缺失配置则不联网（安全默认，保证 e2e 不触外网）。
- ✅ **定制步骤接通**：`AutoPilot.Run` 在 LLMRunner 非空时按职位生成定制简历并落 `ap_resume_versions`，在 Application 上钉版本号；LLM 为 nil（v1 默认）时整体跳过，行为不变。
- 🔲 借鉴 career-ops `learn.mjs`：从人工批改与投递结果（面试/拒信/ghost）回流规则，写入前经三道护栏——`CONTRACT_BREAKING` / `FACTUAL` / `overlapsUntrusted()`（见 §9.3）。
- 🔲 学习门控**拒绝 headless**：规则需用户显式批准才生效，防止无人值守下被提示注入击穿。
- 🔲 评分权重 / 阈值 / `match_band` 边界可配置而非硬编码常量；边界带 LLM 二审的 `abstain` 进 eval 集持续评测。

### 9.3 风险与对策

| 风险 | 对策 |
|---|---|
| 招聘站点反爬/封号 | 仅零 token 拉取公开 posting API（不爬页面、不限频硬刷）；投递经 BrowserEngine 且受「绝不代投」闸门约束 |
| 自动提交的法律/伦理 | `match_band` 安全基线 + 双层闸口 + `DefaultStrategy{AutoSubmit:false}` 基线；生产 `StubBrowser` 不裸提交 |
| 评分不可复现 | 有界枚举档位 + 加权确定性分 + 绑定 `job_snapshot_id` + 落库快照 |
| 无人值守下被注入 | 学习门控拒绝 headless + 三道护栏 + kill-switch 哨兵（规划中） |
| 配置误配导致空跑 | 无 `boards.json` 时注册表为空适配器，发现阶段抓 0 条并诚实记录「抓取 0」；不静默伪造数据 |

### 9.4 剩余项（明确范围外 / 未来迭代，含理由）

1. **真实 Playwright 投递**：`BrowserEngine` 接口已留 `PlaywrightDriver`（经 node 驱动真实浏览器），但生产默认 `StubBrowser`。真实投递涉及账号/反爬/验证码/法律边界，且设计基线为「绝不代投」——默认不开，需用户显式开启 `autoSubmit` 并经审核确认。不在本次范围。
2. **自我迭代规则回流（learn.mjs 三道护栏）**：纯反馈回流 + 护栏管线，独立模块；本次仅立接口与基线，未实现回流器。
3. **死信队列 / 审计表自动清理**：调度器当前失败仅落 run 记录，未做 DLQ 归档与重试上限。
4. **评分权重与阈值可配置化**：当前为 `scoring.go` 常量，UI/配置面未暴露。
5. **JD 快照写库**：`ap_job_snapshots` 表已建，但 `AutoPilot.Run` 暂未逐条写快照（直接复用 `JobPosting`），待与「绑定 job_snapshot_id」审计语义对齐时补。
