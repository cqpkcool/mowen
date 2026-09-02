/**
 * e2e：「评审嵌在 worker agent loop 内的串行阶段式闭环」（需求 §二）实机验证。
 *
 * 与旧架构（异步补审队列 + 所有评审员各跑一轮后统一 gate）的关键差异，本脚本逐条断言：
 *   S1  员工完成任务后**自动**开审，无需人工点「重审」按钮（评审是 drain 收尾的同步步骤）。
 *   S2  评审员严格串行上场：A 的整轮（含其内部多轮续改）全部结束，B 才上场（跑次序列不交叉）。
 *   S3  单个评审员可内部多轮续改：A 首轮 FAIL → 发回员工修订 → A 复审 PASS → 才轮到 B。
 *   S4  FAIL 产生的修订子任务带 source=reviewer + source_name=评审员名，且挂在当前任务链上。
 *   S5  裁决按评审员分别落库（每人的 round 是**其自己的**内部轮次）。
 *   S6  某评审员改到自己 maxRevisions 上限仍 FAIL 时，不再无限续改，换下一个评审员。
 *   S7  反馈像人发消息：一句结论 + ≤3 条 file:line 意见，无模板抬头、无私审原文。
 *
 * 【架构对齐 v-latest】工作室已合并进员工模块，评审员**直接挂员工**（无独立 studio tab）：
 *   - 建评审员：POST /api/ai/workers/:workerId/reviewers（旧 /api/ai/studios/:id/reviewers 已删）
 *   - 周期视图：GET  /api/ai/workers/:workerId/committee
 *   - maxRevisions 是**每个评审员自己的**上限（旧的工作室级上限 + gate 已废）
 *   - 终态判定（需求 11.3，已无 gate）：全部通过 → approved；任一评审员达上限仍 FAIL → exhausted。
 *
 * 前置：假模型端点 + 服务实例已启动（见 e2e/run_serial_review.sh）。
 * 用法：node e2e/verify_serial_review.js
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18141';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18093';
const DB = process.env.DB || 'D:/tmp/serial_rev/worker.db';
const PY = process.env.PY || 'F:/Program/anaconda3/python.exe';
const { execFileSync } = require('child_process');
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
  if (!res.ok || (json && json.ok === false)) {
    const msg = json && json.message ? json.message : text.slice(0, 300);
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + msg);
  }
  return json && json.data !== undefined ? json.data : json;
}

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

/**
 * 搭建场景：员工 + 直接挂在其下的评审员（按传入顺序创建 → order_no 即 1,2,3… → 串行上场顺序）。
 * @param {string} name  场景名（用于命名，避免场景间互相污染）
 * @param {object} opts  { reviewers: [{name, role, model, maxRevisions}] }
 */
async function buildScene(name, opts) {
  const w = await api('POST', '/api/ai/workers', {
    name: '串行员工-' + name,
    role: 'assistant',
    mode: 'agent',
    workingDir: 'D:/tmp/serial_rev/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: WORKER_MC,
  });

  const reviewers = [];
  for (const rv of opts.reviewers) {
    const r = await api('POST', '/api/ai/workers/' + w.id + '/reviewers', {
      name: rv.name,
      role: rv.role || '质量验收人',
      systemPrompt: '你是评审委员，只读取与试用，不修改任何文件。',
      modelConfig: { ...WORKER_MC, model: rv.model },
      enabled: true,
      maxRevisions: rv.maxRevisions == null ? 3 : rv.maxRevisions,
    });
    reviewers.push(r);
  }
  return { worker: w, reviewers };
}

/** 等评审周期到终态（approved / exhausted / errored）。 */
function waitCycle(workerId, timeoutMs) {
  return waitFor(async () => {
    const js = (await api('GET', '/api/ai/workers/' + workerId + '/committee')) || {};
    const c = js.cycle;
    if (c && (c.status === 'approved' || c.status === 'exhausted' || c.status === 'errored')) return c;
    return null;
  }, timeoutMs || 120000, '评审周期达到终态（worker=' + workerId + '）');
}

function waitSession(workerId) {
  return waitFor(async () => {
    const rows = sql("SELECT id FROM worker_sessions WHERE worker_id='" + workerId + "' LIMIT 1");
    return rows.length ? rows[0].id : null;
  }, 15000, '会话创建');
}

// ---------------------------------------------------------------- 通用断言

/**
 * 串行性断言：跑次序列里，任一评审员的跑次必须**连续成块**，不得在别的评审员之后又冒出来。
 * 例：['A','A','B'] 合法；['A','B','A'] 非法（说明评审员交叉上场）。
 */
function isBlocked(names) {
  const seen = new Set();
  let prev = null;
  for (const n of names) {
    if (prev !== null && n !== prev && seen.has(n)) return false; // 换过人后又回来
    seen.add(n);
    prev = n;
  }
  return true;
}

/**
 * 该员工的全部评审跑次（按开始时间升序）。
 * 工作室由服务在首次评审时按 executor_worker_id 自动 ensure，故这里用子查询反查 studio。
 */
function fetchRuns(workerId) {
  return sql(
    "SELECT rr.round AS round, rr.started_at AS started_at, COALESCE(rv.name, rr.reviewer_id) AS reviewer " +
    "FROM reviewer_runs rr LEFT JOIN reviewers rv ON rv.id = rr.reviewer_id " +
    "WHERE rr.studio_id IN (SELECT id FROM studios WHERE executor_worker_id='" + workerId + "') " +
    "ORDER BY rr.started_at, rr.rowid"
  );
}

/** 该员工收到的评审反馈原文（= source=reviewer 的续改子任务所挂载的那条 user 消息）。 */
function fetchFeedback(sessionId) {
  return sql(
    "SELECT m.content AS content FROM messages m " +
    "INNER JOIN tasks t ON t.user_msg_id = m.id " +
    "WHERE t.session_id='" + sessionId + "' AND t.source='reviewer' AND m.role='user' " +
    "ORDER BY m.rowid"
  );
}

// ---------------------------------------------------------------- 场景 1

async function scenarioSerialApproved() {
  console.log('\n【场景 1】串行阶段式 + 单评审员内部多轮续改 → 最终 approved');
  const { worker } = await buildScene('approved', {
    reviewers: [
      { name: '委员甲', role: '最终用户', model: 'reviewer-A' },   // 剧本 F1P：首轮 FAIL、复审 PASS
      { name: '委员乙', role: '质量验收人', model: 'reviewer-B' }, // 剧本 P：直接 PASS
    ],
  });

  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  const sid = await waitSession(worker.id);
  const cyc = await waitCycle(worker.id);

  // S1：自动开审并收敛到 approved，全程无手动触发
  rec('S1', '员工完成任务后自动开审，周期自动收敛为 approved（评审是 loop 内同步步骤）',
    cyc.status === 'approved', 'status=' + cyc.status + ' round=' + cyc.round);

  // S2：跑次序列严格成块（甲整轮结束 → 乙才上场）
  const runs = fetchRuns(worker.id);
  const names = runs.map((r) => r.reviewer);
  rec('S2', '评审员严格串行上场（跑次序列成块，无交叉）',
    runs.length >= 3 && isBlocked(names) && names[0] === '委员甲' && names[names.length - 1] === '委员乙',
    '序列 = ' + JSON.stringify(names));

  // S3：甲内部跑了 2 轮（首轮 FAIL → 修订 → 复审 PASS），乙只跑 1 轮
  const byName = {};
  for (const r of runs) byName[r.reviewer] = (byName[r.reviewer] || 0) + 1;
  rec('S3', '单个评审员内部可多轮续改（甲 2 轮、乙 1 轮）',
    byName['委员甲'] === 2 && byName['委员乙'] === 1,
    JSON.stringify(byName));

  // S4：FAIL 产生 source=reviewer 的修订子任务，挂载在当前任务链上
  const tasks = sql(
    "SELECT id, source, source_name, parent_task_id, root_task_id, status FROM tasks " +
    "WHERE session_id='" + sid + "' ORDER BY rowid"
  );
  const revTasks = tasks.filter((t) => t.source === 'reviewer');
  rec('S4', 'FAIL 产生 source=reviewer 且 source_name=评审员名的修订子任务',
    revTasks.length >= 1 && revTasks.every((t) => t.source_name === '委员甲'),
    'reviewer 子任务 ' + revTasks.length + ' 条，source_name=' + JSON.stringify([...new Set(revTasks.map((t) => t.source_name))]));
  rec('S4b', '修订子任务挂在同一任务链上（parent_task_id 指向上游任务、root_task_id 非空）',
    revTasks.length > 0 && revTasks.every((t) => t.parent_task_id && t.root_task_id),
    JSON.stringify(revTasks.map((t) => ({ p: t.parent_task_id, r: t.root_task_id }))));

  // S5：裁决落库 —— 甲 [fail@1, pass@2]，乙 [pass@1]（round 是各评审员**自己的**内部轮次）
  const vs = sql(
    "SELECT persona_name, verdict, round FROM studio_review_verdicts WHERE cycle_id='" + cyc.id + "' ORDER BY round, rowid"
  );
  const jia = vs.filter((v) => v.persona_name === '委员甲').map((v) => v.verdict + '@' + v.round);
  const yi = vs.filter((v) => v.persona_name === '委员乙').map((v) => v.verdict + '@' + v.round);
  rec('S5', '裁决按评审员分别落库，甲 fail@1 → pass@2、乙 pass@1',
    jia.join(',') === 'fail@1,pass@2' && yi.join(',') === 'pass@1',
    '甲=' + JSON.stringify(jia) + ' 乙=' + JSON.stringify(yi));

  // S6：周期确实重入过（不是一轮定生死）
  rec('S6', '周期跨多轮重入（cycle.round ≥ 2），修订在同一 loop 内被续跑',
    Number(cyc.round) >= 2, 'cycle.round=' + cyc.round);

  // S7：反馈像人发消息 —— 一句结论 + ≤3 条 file:line 意见，无模板抬头、无私审原文
  const fb = fetchFeedback(sid);
  if (fb.length) {
    const txt = fb[0].content;
    const lines = txt.split('\n');
    const opinionLines = lines.filter((l) => /^\s*-\s+\S+:\d+/.test(l));
    rec('S7', '员工收到的反馈是简明结论 + ≤3 条 file:line 意见，无私审原文',
      txt.length < 600 && opinionLines.length > 0 && opinionLines.length <= 3 &&
      !/FINDINGS:|VERDICT:|REASON:/.test(txt),
      '长度=' + txt.length + ' 意见=' + opinionLines.length + ' 条');
    rec('S7b', '【新】反馈无模板抬头（评审未通过 / 请修订 / 具体问题），像人发消息',
      !/评审未通过|请修订|具体问题|评审反馈|暂无具体定位/.test(txt) &&
      (lines[0] || '').trim().length > 0 && !/^[-•*]/.test((lines[0] || '').trim()),
      '首行 = ' + JSON.stringify((lines[0] || '').trim()));
  } else {
    rec('S7', '员工收到的反馈是简明结论 + ≤3 条 file:line 意见，无私审原文',
      false, '未找到 source=reviewer 的反馈消息');
    rec('S7b', '【新】反馈无模板抬头（评审未通过 / 请修订 / 具体问题），像人发消息',
      false, '未找到 source=reviewer 的反馈消息');
  }
  return { worker, sid };
}

// ---------------------------------------------------------------- 场景 2

async function scenarioSerialExhausted() {
  console.log('\n【场景 2】甲改到自己的 maxRevisions 上限仍 FAIL → 不再续改，换乙上场 → 整体 exhausted');
  const maxRev = 2;
  const { worker } = await buildScene('exhausted', {
    reviewers: [
      // maxRevisions 现在是**每个评审员自己的**上限，只有丙设 2（丁设默认 3，但剧本 P 一轮就过）。
      { name: '委员丙', role: '最终用户', model: 'reviewer-C', maxRevisions: maxRev }, // 剧本 FF：始终 FAIL
      { name: '委员丁', role: '质量验收人', model: 'reviewer-D' },                      // 剧本 P：直接 PASS
    ],
  });

  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  const cyc = await waitCycle(worker.id);

  rec('E1', '有评审员始终不通过 → 周期终态 exhausted（交由人在委员会面板收尾）',
    cyc.status === 'exhausted', 'status=' + cyc.status);

  const runs = fetchRuns(worker.id);
  const names = runs.map((r) => r.reviewer);
  const byName = {};
  for (const r of runs) byName[r.reviewer] = (byName[r.reviewer] || 0) + 1;
  rec('E2', '丙的续改轮次被**其自己的** maxRevisions 约束住（恰好 ' + maxRev + ' 轮后停手，不无限续改）',
    byName['委员丙'] === maxRev, JSON.stringify(byName));
  rec('E3', '丙整轮收尾后丁才上场（串行成块，丙未通过也不阻塞后续评审员上场）',
    isBlocked(names) && names[0] === '委员丙' && byName['委员丁'] === 1,
    '序列 = ' + JSON.stringify(names));

  const revTasks = sql(
    "SELECT COUNT(*) c FROM tasks WHERE worker_id='" + worker.id + "' AND source='reviewer'"
  );
  rec('E4', '修订子任务数 = maxRevisions-1（第 maxRevisions 轮 FAIL 即收尾，不再发回修订）',
    Number((revTasks[0] || {}).c) === maxRev - 1,
    'reviewer 子任务 = ' + ((revTasks[0] || {}).c) + '（期望 ' + (maxRev - 1) + '）');
}

// ---------------------------------------------------------------- 场景 3

/**
 * 场景 3（需求 11.3：gate 已废）：1 人不通过即整体 exhausted，**即使 2/3 通过也不 approved**。
 * 旧 majority_pass 语义（2/3 即通过）已随工作室 gate 一并移除，本场景锁定新语义。
 */
async function scenarioNoGate() {
  console.log('\n【场景 3】已无 gate：一人不通过即整体 exhausted，但后续评审员仍按序全部上场');
  const { worker } = await buildScene('nogate', {
    reviewers: [
      { name: '委员戊', role: '最终用户', model: 'reviewer-E', maxRevisions: 1 },   // FF：始终 FAIL
      { name: '委员己', role: '质量验收人', model: 'reviewer-F', maxRevisions: 1 }, // P
      { name: '委员庚', role: '安全审计', model: 'reviewer-G', maxRevisions: 1 },   // P
    ],
  });

  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  const cyc = await waitCycle(worker.id);

  rec('G1', '1 FAIL + 2 PASS → 整体 exhausted（不是 majority 过半通过，gate 已废）',
    cyc.status === 'exhausted', 'status=' + cyc.status);

  const runs = fetchRuns(worker.id);
  const names = runs.map((r) => r.reviewer);
  const byName = {};
  for (const r of runs) byName[r.reviewer] = (byName[r.reviewer] || 0) + 1;
  rec('G2', '三人按 order_no 顺序串行上场，每人恰好 1 轮（maxRevisions=1）',
    isBlocked(names) && names.join(',') === '委员戊,委员己,委员庚' &&
    byName['委员戊'] === 1 && byName['委员己'] === 1 && byName['委员庚'] === 1,
    '序列 = ' + JSON.stringify(names));

  const vs = sql(
    "SELECT persona_name, verdict FROM studio_review_verdicts WHERE cycle_id='" + cyc.id + "'"
  );
  const pass = vs.filter((v) => v.verdict === 'pass').map((v) => v.persona_name);
  const fail = vs.filter((v) => v.verdict === 'fail').map((v) => v.persona_name);
  rec('G3', '裁决为 1 FAIL + 2 PASS 全部落库（戊 FAIL、己/庚 PASS）',
    vs.length === 3 && pass.length === 2 && fail.length === 1 && fail[0] === '委员戊',
    JSON.stringify(vs.map((v) => v.persona_name + ':' + v.verdict)));
}

// ---------------------------------------------------------------- 场景 4（红线回归）

async function scenarioInfraErrorNoLeak() {
  console.log('\n【场景 4（红线回归）】评审员模型调用失败 → 周期 errored 终态，员工收不到任何内容');
  const { worker } = await buildScene('infraerr', {
    reviewers: [
      { name: '委员辛', role: '最终用户', model: 'reviewer-H' }, // 剧本 ERR：调用返 500
    ],
  });

  await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    text: '请实现一个命令行小工具，并写 README。',
  });

  const sid = await waitSession(worker.id);
  const cyc = await waitCycle(worker.id);

  rec('R1', '评审员调用失败 → 周期置 errored 终态（不是悬挂 reviewing、不是伪装成 FAIL）',
    cyc.status === 'errored', 'status=' + cyc.status);

  // 等一会儿，确认失败后没有「补审 / 续改」之类异步动作再冒出来
  await sleep(4000);
  const revTasks = sql(
    "SELECT COUNT(*) c FROM tasks WHERE session_id='" + sid + "' AND source='reviewer'"
  );
  rec('R2', '【红线】调用失败绝不以任何形式回写员工（无 source=reviewer 修订子任务）',
    Number((revTasks[0] || {}).c) === 0, 'reviewer 子任务 = ' + ((revTasks[0] || {}).c));

  const vs = sql(
    "SELECT verdict, substr(opinion_text,1,120) AS op FROM studio_review_verdicts WHERE cycle_id='" + cyc.id + "'"
  );
  rec('R3', '失败原因只落在裁决里（委员会面板可见），不进员工会话',
    vs.length > 0 && vs[0].verdict === 'error', JSON.stringify(vs));

  const leaked = sql(
    "SELECT COUNT(*) c FROM messages WHERE session_id='" + sid + "' " +
    "AND (content LIKE '%VERDICT:%' OR content LIKE '%FINDINGS:%' OR content LIKE '%model endpoint%')"
  );
  rec('R4', '员工会话消息不含评审原文 / 错误信息',
    Number((leaked[0] || {}).c) === 0, '泄露条数 = ' + ((leaked[0] || {}).c));
}

// ---------------------------------------------------------------- main

(async () => {
  console.log('=== 串行阶段式评审 e2e（评审嵌 worker agent loop，需求 §二）===');
  console.log('BASE=' + BASE + '  FAKE=' + FAKE + '  DB=' + DB);

  const probe = await fetch(FAKE + '/v1/models').then((r) => r.ok).catch(() => false);
  if (!probe) { console.error('假模型端点未就绪：' + FAKE); process.exit(1); }
  await fetch(FAKE + '/__reset');

  let failed = 0;
  const scenes = [
    ['场景 1 串行 + 内部续改 → approved', scenarioSerialApproved],
    ['场景 2 改到上限 → exhausted', scenarioSerialExhausted],
    ['场景 3 已无 gate（1 FAIL 即 exhausted）', scenarioNoGate],
    ['场景 4 调用失败红线回归', scenarioInfraErrorNoLeak],
  ];
  for (const [label, fn] of scenes) {
    try {
      await fn();
    } catch (e) {
      failed++;
      console.error(label + ' 执行异常：' + e.message);
    }
  }

  const bad = results.filter((r) => !r.ok);
  console.log('\n=== 汇总 ===');
  console.log('通过 ' + (results.length - bad.length) + '/' + results.length +
    (failed ? '，另有 ' + failed + ' 个场景执行异常' : ''));
  if (bad.length) {
    console.log('\n未通过项：');
    for (const b of bad) console.log('  - ' + b.id + ' ' + b.name + (b.detail ? '  → ' + b.detail : ''));
  }
  process.exit(bad.length || failed ? 1 : 0);
})();
