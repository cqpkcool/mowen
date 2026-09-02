/**
 * ⚠️ DEPRECATED（2026-08-31） —— 已随「工作室合并进员工模块」失效，现在跑必然失败，勿直接运行。
 *
 * 失效原因：
 *   - 依赖 `POST /api/ai/studios`（现 404）建工作室，以及
 *     /api/ai/studios/:id/{reviewers,committee,reviewer-runs,cycles} 全系列端点
 *   - 且本用例从未被任何 e2e/run_*.sh 调用（孤儿用例），失效后一直无人发现
 *
 * 各组断言的现行归属（均已覆盖，故不迁移而是直接废弃）：
 *   A 组 反馈文案（简明结论/≤3 条/无模板抬头/无私审原文）→ verify_feedback_text.js（B1–B7）
 *   C 组 循环终止与 maxRevisions 上限                → verify_serial_review.js（S/E/G/R 组）
 *   D 组 私审数据不渗进员工会话/落库                 → verify_review_isolation.js（I1–I6）
 *   M 组 跑次明细落库与脱敏                          → verify_run_detail_task.js（A1–A6）
 *   CL 组 一键清空历史 —— 对应 UI（历史 tab）已随委员会面板改版删除，
 *        DELETE /api/ai/workers/:workerId/{cycles,reviewer-runs} 仍注册但前端无调用，
 *        属「已注册未调用」的遗留路由，见 build_tmp/audit_routes.js 的反向报告。

 * 迁移到现行架构需要改的端点（评审员一律挂员工，不再有独立工作室）：
 *   评审员 CRUD：  GET/POST  /api/ai/workers/:workerId/reviewers
 *                  PUT/DELETE /api/ai/workers/:workerId/reviewers/:rid
 *                  POST       /api/ai/workers/:workerId/reviewers/:rid/toggle
 *   周期视图：      GET       /api/ai/workers/:workerId/committee
 *   跑次明细：      GET       /api/ai/workers/:workerId/reviewer-runs[/:runId]
 *   studio_id 仍需反查（工作室实体内部还在用）：
 *     studio_id IN (SELECT id FROM studios WHERE executor_worker_id=?)
 *   评审**无需手动 trigger**：员工任务完成后由 postDrain → ReviewAfterTask 自动拉起。
 *   假模型按 model 取剧本：REVIEW_SCRIPT_<model>=FP|F1P|P|FF|GREET|ERR
 *      （model 名含 "reviewer" 才走评审剧本；变量名带连字符须用 env 'K=V' 形式）
 *   【api() 约定】必须解包 {ok,data} 信封且 ok===false 视为失败，
 *     否则 `js.cycle` 恒 undefined，表现为「评审周期等不到终态」的假超时。
 *
 * 迁移完成后删掉本段告示，并补一个 e2e/run_<name>.sh 让它进回归电池。
 * 已迁移好的范例：e2e/verify_review_scope.js + e2e/run_review_scope.sh
 */
/**
 * e2e：按 docs/requirements.md（模拟人评审委员会 / 工作室）的「五、验收时我们关心」逐条验证。
 *
 *   A. 员工收到的反馈确实是「简明结论 + 少量具体意见」，而非模拟人的长篇思考过程
 *   B. 工作室界面确实是员工界面的复刻 + 一个监控面板，没有两套平行 UI（由 ui_check.js 覆盖）
 *   C. 循环能正常结束（通过，或改到上限后由人收尾）
 *   D. 模拟人的私审过程不会泄露到员工的对话 / 数据里
 *
 * 前置：
 *   1) 假模型端点已在 18091 运行（node e2e/fake_llm_server.js）
 *   2) 服务已在 18100 运行且 rootDir 指向干净临时库
 *      （./bin/mowen-go.exe --rootDir="D:/tmp/mw_e2e" --port=18100）
 *
 * 用法：
 *   node e2e/run_review_e2e.js            跑全部场景
 *   node e2e/run_review_e2e.js --json     额外输出结构化结果
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18100';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18091';
const FAKE2 = process.env.FAKE2 || 'http://127.0.0.1:18092';
const DB = process.env.DB || 'D:/tmp/mw_e2e/worker.db';
const { execFileSync } = require('child_process');
const PY = process.env.PY || 'F:/Program/anaconda3/python.exe';
const DBQ = require('path').join(__dirname, 'dbq.py');

const results = [];
function rec(id, name, ok, detail) {
  results.push({ id, name, ok, detail });
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  return ok;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) { /* 非 JSON */ }
  if (!res.ok) {
    const msg = json && json.message ? json.message : text.slice(0, 200);
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + msg);
  }
  return json;
}

// 直查 SQLite：只看 HTTP 响应会漏掉「数据是否落到正确的表」这类问题。
// 用 python + sqlite3 模块（本机没有独立 sqlite3.exe）。
function sql(query) {
  const out = execFileSync(PY, [DBQ, DB, query], { encoding: 'utf8', maxBuffer: 16 << 20 });
  return out.trim() ? JSON.parse(out) : [];
}

async function waitFor(fn, timeoutMs, label) {
  const t0 = Date.now();
  let last = null;
  while (Date.now() - t0 < timeoutMs) {
    last = await fn();
    if (last) return last;
    await sleep(500);
  }
  throw new Error('等待超时（' + timeoutMs + 'ms）：' + label + '；最后一次结果 = ' + JSON.stringify(last));
}

// ------------------------------------------------------------ 场景搭建

const WORKER_MC = {
  provider: 'openai',
  model: 'worker-model',
  baseUrl: FAKE + '/v1',
  apiKey: 'e2e-fake-key',
  temperature: 0.1,
  maxTokens: 2048,
  timeoutMs: 30000,
  sseIdleMs: 20000,
  maxRetries: 0,
};
const REVIEWER_MC = { ...WORKER_MC, model: 'reviewer-model' };

async function buildScene(name, maxRevisions, fakeBase) {
  const fb = fakeBase || FAKE;
  const WC = { ...WORKER_MC, baseUrl: fb + '/v1' };
  const RC = { ...REVIEWER_MC, baseUrl: fb + '/v1' };
  const w = (await api('POST', '/api/ai/workers', {
    name: 'e2e员工-' + name,
    role: 'assistant',
    mode: 'agent',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: WC,
  })).data;

  const st = (await api('POST', '/api/ai/studios', {
    name: 'e2e工作室-' + name,
    executorWorkerId: w.id,
    gate: 'all-pass',
    maxRevisions,
  })).data;

  const reviewers = [];
  for (const [nm, role] of [['委员甲', '最终用户'], ['委员乙', '质量验收人']]) {
    const r = (await api('POST', '/api/ai/studios/' + st.id + '/reviewers', {
      name: nm,
      role,
      systemPrompt: '你是评审委员，只读取与试用，不修改任何文件。',
      modelConfig: RC,
      enabled: true,
    })).data;
    reviewers.push(r);
  }
  return { worker: w, studio: st, reviewers };
}

// ------------------------------------------------------------ 场景 1：修订后通过

async function scenarioApproved() {
  console.log('\n【场景 1】首轮不通过 → 员工修订 → 复审通过（验收点 C：循环能正常结束）');
  const { worker, studio } = await buildScene('approved', 3, FAKE);

  // 入队路径（/chat/stream）才会产生 task 与完成事件，从而触发评审钩子；
  // 同步 /chat 直跑 agent、不过任务表、不触发钩子。
  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  const sid = await waitFor(async () => {
    const rows = sql("SELECT id FROM worker_sessions WHERE worker_id='" + worker.id + "' LIMIT 1");
    return rows.length ? rows[0].id : null;
  }, 15000, '会话创建');

  const cyc = await waitFor(async () => {
    const js = (await api('GET', '/api/ai/studios/' + studio.id + '/committee')).data || {};
    const c = js.cycle;
    if (c && c.status === 'approved') {
      c._rounds = js.rounds || [];
      return c;
    }
    return null;
  }, 90000, '评审周期达到 approved');

  const rounds = (cyc._rounds || []).length;
  rec('C1', '首轮不通过 → 修订 → 复审通过，周期终态为 approved',
    cyc.status === 'approved', 'status=' + cyc.status + ' round=' + cyc.round + ' rounds=' + rounds);
  rec('C2', '确实跑了「修订后复审」的多轮循环（rounds ≥ 2，不是一轮定生死）',
    rounds >= 2, 'rounds=' + rounds);

  // ---- 验收点 A：反馈是「简明结论 + 少量具体意见」，且**像人发消息**（无系统抬头）
  // 反馈消息 = source='reviewer' 的续改子任务所挂载的那条 user 消息。
  const fb = sql(
    "SELECT m.content AS content FROM messages m " +
    "INNER JOIN tasks t ON t.user_msg_id = m.id " +
    "WHERE t.session_id='" + sid + "' AND t.source='reviewer' AND m.role='user'"
  );
  rec('A1', '员工会话里存在评审反馈消息（挂在 source=reviewer 的续改任务上）',
    fb.length >= 1, '命中 ' + fb.length + ' 条');

  if (fb.length) {
    const txt = fb[0].content;
    const lines = txt.split('\n');
    // 新形态：首行即评审员结论，空一行后是「- file:line issue」清单；无任何模板抬头。
    const opinionLines = lines.filter((l) => /^\s*-\s+/.test(l));
    rec('A2', '反馈意见 ≤ 3 条（需求：最多 3 条具体意见）',
      opinionLines.length <= 3 && opinionLines.length > 0, '意见条数 = ' + opinionLines.length);
    rec('A3', '每条意见都带 file:line 定位',
      opinionLines.every((l) => /-\s+\S+:\d+/.test(l)), JSON.stringify(opinionLines, null, 0));
    rec('A4', '反馈是简明结论而非长篇思考（总长度 < 600 字符）',
      txt.length < 600, '长度 = ' + txt.length);
    rec('A5', '反馈不含模拟人的私审痕迹（无 FINDINGS:/VERDICT:/我来分析/让我想想）',
      !/FINDINGS:|VERDICT:|REASON:|我来分析|让我想想|思考过程/.test(txt),
      '命中过滤词 = ' + (txt.match(/FINDINGS:|VERDICT:|REASON:/g) || []).join(',') || '（无）');
    rec('A6', '反馈像人发消息：不含「评审未通过，请修订：/具体问题：」等模板抬头',
      !/评审未通过|请修订|具体问题|评审反馈|暂无具体定位/.test(txt), JSON.stringify(txt));
    rec('A7', '反馈首行即评审员的结论（结论后空一行接具体意见）',
      /^[^\s].*\n\n- /.test(txt), JSON.stringify(txt.slice(0, 80)));
  }

  // ---- 验收点 D：私审过程不泄露进员工数据
  await checkIsolation(sid, studio.id);
  return { worker, studio, sid };
}

// ------------------------------------------------------------ 场景 2：改到上限由人收尾

async function scenarioExhausted() {
  console.log('\n【场景 2】始终不通过 → 改到上限后由人收尾（验收点 C：循环能正常结束）');
  const { worker, studio } = await buildScene('exhausted', 2, FAKE2);

  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  const cyc = await waitFor(async () => {
    const js = (await api('GET', '/api/ai/studios/' + studio.id + '/committee')).data || {};
    const c = js.cycle;
    if (c && (c.status === 'exhausted' || c.status === 'approved')) {
      c._rounds = js.rounds || [];
      return c;
    }
    return null;
  }, 120000, '评审周期达到终态');

  const maxRev = (sql("SELECT config_json FROM studios WHERE id='" + studio.id + "'")[0] || {}).config_json || '';
  rec('C3', '始终不通过时循环不会无限跑，最终置为 exhausted（由人收尾）',
    cyc.status === 'exhausted', 'status=' + cyc.status + ' round=' + cyc.round + ' config=' + maxRev);
  rec('C4', '轮次被 maxRevisions 上限约束住（round ≤ maxRevisions）',
    Number(cyc.round) <= 2, 'round=' + cyc.round + ' maxRevisions=2');

  // exhausted 后委员不再自动开审（需求：循环能正常结束，不是无限循环）
  const before = (sql("SELECT COUNT(*) c FROM studio_review_cycles WHERE studio_id='" + studio.id + "'")[0] || {}).c;
  await sleep(6000);
  const after = (sql("SELECT COUNT(*) c FROM studio_review_cycles WHERE studio_id='" + studio.id + "'")[0] || {}).c;
  rec('C5', 'exhausted 后不再自作主张续开新周期（等待人工收尾）',
    before === after, '周期数 ' + before + ' → ' + after);
  return { worker, studio };
}

// ------------------------------------------------------------ 验收点 D：隔离

async function checkIsolation(workerSid, studioId) {
  console.log('\n【验收点 D】模拟人的私审过程不泄露到员工的对话 / 数据里');

  // D1：员工会话消息里不应出现评审 prompt 或委员的裁决原文
  const leaked = sql(
    "SELECT role, substr(content,1,120) AS c FROM messages WHERE session_id='" + workerSid + "' " +
    "AND (content LIKE '%你是一名评审委员%' OR content LIKE '%VERDICT:%' OR content LIKE '%FINDINGS:%' " +
    "OR content LIKE '%【员工的产出（仅当前 task 的消息）】%')"
  );
  rec('D1', '员工会话消息（messages）不含评审 prompt / 裁决原文',
    leaked.length === 0, leaked.length ? JSON.stringify(leaked) : '0 条泄露');

  // D2：员工展示用聊天记录（chat_log）同样干净
  const leakedLog = sql(
    "SELECT role, substr(content,1,120) AS c FROM chat_log WHERE session_id='" + workerSid + "' " +
    "AND (content LIKE '%你是一名评审委员%' OR content LIKE '%VERDICT:%' OR content LIKE '%FINDINGS:%')"
  );
  rec('D2', '员工聊天记录（chat_log）不含私审内容',
    leakedLog.length === 0, leakedLog.length ? JSON.stringify(leakedLog) : '0 条泄露');

  // D3：委员私审消息必须落在独立表，而不是员工的 messages
  const revTables = sql("SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'reviewer%'");
  const hasRev = revTables.some((t) => t.name === 'reviewer_messages');
  rec('D3', '委员私审数据存放在独立的 reviewer_* 表（未混进员工表）',
    hasRev, 'reviewer_* 表 = ' + revTables.map((t) => t.name).join(', '));

  if (hasRev) {
    const n = (sql('SELECT COUNT(*) c FROM reviewer_messages')[0] || {}).c;
    rec('D4', '委员私审过程确实产生了数据（说明评审真的跑了，不是空断言）',
      Number(n) > 0, 'reviewer_messages 行数 = ' + n);

    // 私审里应当含裁决原文（证明内容确实落在了正确的地方）
    const withVerdict = sql("SELECT COUNT(*) c FROM reviewer_messages WHERE content LIKE '%VERDICT:%'");
    rec('D5', '裁决原文只出现在 reviewer_messages（该出现的地方法出现了）',
      Number((withVerdict[0] || {}).c) > 0, '含 VERDICT 的行数 = ' + ((withVerdict[0] || {}).c || 0));
  }

  // D6：接口层面——员工的消息接口不应吐出委员内容
  const workerId = (sql("SELECT worker_id FROM worker_sessions WHERE id='" + workerSid + "'")[0] || {}).worker_id;
  const msgs = (await api('GET', '/api/ai/workers/' + workerId + '/messages?sessionId=' + workerSid)).data;
  const arr = Array.isArray(msgs) ? msgs : (msgs.messages || []);
  const bad = arr.filter((m) => /VERDICT:|FINDINGS:|你是一名评审委员/.test(String(m.content || '')));
  rec('D6', '员工消息接口响应不含委员私审内容',
    bad.length === 0, bad.length ? JSON.stringify(bad.slice(0, 2)) : '0 条（共 ' + arr.length + ' 条消息）');
}

// ------------------------------------------------------------ 场景 3：解耦守卫

async function scenarioDecoupling() {
  console.log('\n【附加】员工模块不背评审：普通员工（未绑工作室）完成任务不应自动开审');
  // 基线：场景 1/2 已产生的周期数（在启动本场景前快照）
  const before = Number((sql("SELECT COUNT(*) c FROM studio_review_cycles")[0] || {}).c);

  const w = (await api('POST', '/api/ai/workers', {
    name: 'e2e员工-普通', role: 'assistant', mode: 'agent', modelConfig: WORKER_MC,
  })).data;

  await api('POST', '/api/ai/workers/' + w.id + '/chat/stream', { text: '写个 hello world。' });

  await waitFor(async () => {
    const t = sql("SELECT COUNT(*) c FROM tasks WHERE worker_id='" + w.id + "' AND status='done'");
    return Number((t[0] || {}).c) > 0;
  }, 40000, '普通员工任务完成');

  await sleep(6000); // 给钩子充分时间，确认它确实没被触发
  const after = Number((sql("SELECT COUNT(*) c FROM studio_review_cycles")[0] || {}).c);
  rec('D7', '未绑定工作室的员工完成任务后不自动产生评审周期（入口只在工作室）',
    after === before, 'review_cycles: ' + before + ' → ' + after + '（应无新增）');
  return w;
}

// ------------------------------------------------------------ 场景 4：清空功能（两个 tab 一键清空）

async function scenarioClear(scene) {
  const studio = scene.studio;
  const sid = studio.id;
  console.log('\n【场景 4】委员会面板「清空」功能（诊断记录 + 历史 两个 tab 的一键清空）');

  const cnt = (q) => Number((sql(q)[0] || {}).c);
  const beforeCycles = cnt("SELECT COUNT(*) c FROM studio_review_cycles WHERE studio_id='" + sid + "'");
  const beforeVerdicts = cnt("SELECT COUNT(*) c FROM studio_review_verdicts v JOIN studio_review_cycles c ON v.cycle_id=c.id WHERE c.studio_id='" + sid + "'");
  const beforeRuns = cnt("SELECT COUNT(*) c FROM reviewer_runs WHERE studio_id='" + sid + "'");
  const beforeDecisions = cnt("SELECT COUNT(*) c FROM reviewer_decisions WHERE studio_id='" + sid + "'");
  rec('CL0', '清空前工作室存在评审数据（供断言对照）',
    beforeCycles > 0 && beforeRuns > 0 && beforeDecisions > 0,
    'cycles=' + beforeCycles + ' verdicts=' + beforeVerdicts + ' runs=' + beforeRuns + ' decisions=' + beforeDecisions);

  // 诊断记录 tab 一键清空：DELETE /cycles
  await api('DELETE', '/api/ai/studios/' + sid + '/cycles');
  const afterCycles = cnt("SELECT COUNT(*) c FROM studio_review_cycles WHERE studio_id='" + sid + "'");
  const afterVerdicts = cnt("SELECT COUNT(*) c FROM studio_review_verdicts v JOIN studio_review_cycles c ON v.cycle_id=c.id WHERE c.studio_id='" + sid + "'");
  const runsAfterCycles = cnt("SELECT COUNT(*) c FROM reviewer_runs WHERE studio_id='" + sid + "'");
  rec('CL1', '诊断记录清空：studio_review_cycles 归零', afterCycles === 0, 'cycles ' + beforeCycles + '→' + afterCycles);
  rec('CL2', '诊断记录清空：关联裁决 studio_review_verdicts 级联归零', afterVerdicts === 0, 'verdicts ' + beforeVerdicts + '→' + afterVerdicts);
  rec('CL3', '诊断记录清空：不误伤历史面板数据（reviewer_runs 不变）', runsAfterCycles === beforeRuns, 'runs ' + beforeRuns + '→' + runsAfterCycles);

  // 历史 tab 一键清空：DELETE /reviewer-runs
  await api('DELETE', '/api/ai/studios/' + sid + '/reviewer-runs');
  const afterRuns = cnt("SELECT COUNT(*) c FROM reviewer_runs WHERE studio_id='" + sid + "'");
  const afterDecisions = cnt("SELECT COUNT(*) c FROM reviewer_decisions WHERE studio_id='" + sid + "'");
  rec('CL4', '历史清空：reviewer_runs 归零', afterRuns === 0, 'runs ' + beforeRuns + '→' + afterRuns);
  rec('CL5', '历史清空：reviewer_decisions 级联归零', afterDecisions === 0, 'decisions ' + beforeDecisions + '→' + afterDecisions);
}

// ------------------------------------------------------------ 场景 5：评审员逐轮明细落库 + 明细接口脱敏

async function scenarioReviewerDetail() {
  console.log('\n【场景 5】评审员逐轮明细：三列 JSON 真实落库 + 明细接口脱敏（需求：比任务逐轮更详细）');
  // 用 FAKE2（始终 FAIL）→ 必然触发多轮修订，产出多个 round 的 reviewer_runs，便于校验 round 透传。
  const { worker, studio } = await buildScene('detail', 3, FAKE2);

  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  // 等循环到终态（approved 或 exhausted），期间 reviewer_runs 会被写入
  await waitFor(async () => {
    const js = (await api('GET', '/api/ai/studios/' + studio.id + '/committee')).data || {};
    const c = js.cycle;
    if (c && (c.status === 'approved' || c.status === 'exhausted')) return c;
    return null;
  }, 120000, '评审周期达到终态');

  // M1：三列非空真实落库（比任务逐轮更详细：模型配置 + 工具规格 + token 用量）
  const runs = sql(
    "SELECT id, round, model_config_json, tool_specs_json, token_usage_json " +
    "FROM reviewer_runs WHERE studio_id='" + studio.id + "' ORDER BY round, id"
  );
  const nonempty = (s) => s != null && String(s).trim() !== '' && String(s).trim() !== '{}';
  rec('M1', 'reviewer_runs 存在且 model_config_json / token_usage_json 非空真实落库',
    runs.length > 0 && runs.every((r) => nonempty(r.model_config_json) && nonempty(r.token_usage_json)),
    'runs=' + runs.length + (runs[0] ? ' 首轮 round=' + runs[0].round : ''));
  rec('M1b', 'tool_specs_json 已落库（实际下发给评审员的工具规格）',
    runs.length > 0 && runs.every((r) => r.tool_specs_json != null && String(r.tool_specs_json).length > 0),
    '样例=' + (runs[0] && runs[0].tool_specs_json ? runs[0].tool_specs_json.slice(0, 60) : 'n/a'));

  // M2：round 正确透传（多轮时不是恒为 1）
  const distinctRounds = [...new Set(runs.map((r) => r.round))].sort((a, b) => a - b);
  rec('M2', '评审跑次 round 正确透传（多轮 → 非恒为 1）',
    runs.length >= 2 && distinctRounds.length >= 2,
    'rounds=' + JSON.stringify(distinctRounds));

  // M3~M6：明细接口（GET /reviewer-runs/:runId）脱敏 + 结构完整
  if (runs.length) {
    const runId = runs[0].id;
    const detail = (await api('GET', '/api/ai/studios/' + studio.id + '/reviewer-runs/' + runId)).data;
    const run = detail.run || {};
    const mc = run.modelConfig || {};
    const apiKey = mc.apiKey;
    const masked = !apiKey || String(apiKey).includes('****');
    rec('M3', '明细接口返回脱敏 modelConfig（apiKey 掩码，不泄露明文）',
      masked && mc.apiKeySet === true,
      'apiKey=' + JSON.stringify(apiKey) + ' apiKeySet=' + mc.apiKeySet);
    rec('M4', '明细接口含 toolSpecs（字符串 JSON）与 tokenUsage（对象）',
      typeof run.toolSpecs === 'string' && run.toolSpecs.length > 0 &&
      run.tokenUsage && typeof run.tokenUsage === 'object',
      'toolSpecs.len=' + (run.toolSpecs ? run.toolSpecs.length : 'n/a') +
      ' tokenUsage=' + JSON.stringify(run.tokenUsage || {}));
    const msgs = Array.isArray(detail.messages) ? detail.messages : [];
    rec('M5', '明细接口含评审对话流（messages）与决策（decision）',
      msgs.length > 0 && detail.decision != null,
      'messages=' + msgs.length);
    const withVerdict = msgs.filter((m) => String(m.content || '').includes('VERDICT:')).length;
    rec('M6', '明细 messages 确为评审私审流（含 VERDICT 原文，落在正确位置）',
      withVerdict > 0, '含 VERDICT 的消息数 = ' + withVerdict);
  }
  return { worker, studio };
}

// ------------------------------------------------------------ main

(async () => {
  console.log('=== 模拟人评审委员会 e2e（依据 docs/requirements.md）===');
  console.log('BASE=' + BASE + '  FAKE=' + FAKE + '  DB=' + DB);

  // 连通性自检
  const probe = await fetch(FAKE + '/v1/models').then((r) => r.ok).catch(() => false);
  if (!probe) { console.error('假模型端点未就绪：' + FAKE); process.exit(1); }
  const probe2 = await fetch(FAKE2 + '/v1/models').then((r) => r.ok).catch(() => false);
  if (!probe2) { console.error('假模型端点(FF)未就绪：' + FAKE2); process.exit(1); }
  await fetch(FAKE + '/__reset');
  await fetch(FAKE2 + '/__reset');

  let failed = 0;
  let s1 = null;
  try {
    s1 = await scenarioApproved();
  } catch (e) { failed++; console.error('场景 1 异常：' + e.message); }

  if (s1) {
    try {
      await scenarioClear(s1);
    } catch (e) { failed++; console.error('场景 4 异常：' + e.message); }
  }

  try {
    await scenarioExhausted();
  } catch (e) { failed++; console.error('场景 2 异常：' + e.message); }

  try {
    await scenarioDecoupling();
  } catch (e) { failed++; console.error('场景 3 异常：' + e.message); }

  try {
    await scenarioReviewerDetail();
  } catch (e) { failed++; console.error('场景 5 异常：' + e.message); }

  const bad = results.filter((r) => !r.ok);
  console.log('\n=== 汇总 ===');
  console.log('通过 ' + (results.length - bad.length) + '/' + results.length +
    (failed ? '，另有 ' + failed + ' 个场景执行异常' : ''));
  if (bad.length) {
    console.log('\n未通过项：');
    for (const b of bad) console.log('  - ' + b.id + ' ' + b.name + (b.detail ? '  → ' + b.detail : ''));
  }
  if (process.argv.includes('--json')) {
    const outPath = require('path').join(require('path').dirname(DB), 'e2e-results.json');
    require('fs').writeFileSync(outPath, JSON.stringify(results, null, 2));
    console.log('\n结构化结果已写入 ' + outPath);
  }
  process.exit(bad.length || failed ? 1 : 0);
})();
