/**
 * 验证「评审私审过程与员工数据面的隔离」：评审员的私审 prompt / 裁决原文
 * 只能落在 reviewer_* 这套独立表里，不能渗进员工的会话消息、聊天落库或任务内容。
 *
 * 与 verify_feedback_text（B5「发给员工的反馈不含私审原文」）互补：
 *   那边验的是**出站文案**，这边验的是**落库数据面**（chat_log / tasks / messages 接口），
 *   补的是 run_review_e2e.js 的 D 组断言 —— 该用例随 /api/ai/studios 删除而失效、且从未被 runner 调用。
 *
 * 断言：
 *   I1  评审周期正常结束（F1P：首轮 FAIL → 续改 → 复审 PASS，终态 approved）
 *   I2  员工消息接口（GET /messages）不含私审标记（VERDICT: / FINDINGS: / ISO_PRIVATE_TOKEN）
 *   I3  员工聊天落库 chat_log 不含私审标记
 *   I4  员工任务表 tasks 不含私审标记
 *   I5  反向证据：reviewer_messages 中确实含 VERDICT:（评审真的执行了）
 *       —— 排除「压根没评审，所以当然不泄露」的假通过
 *   I6  正向证据：员工侧确实收到了 reviewer 发起的续改任务（source='reviewer'）
 *       —— 排除「压根没把反馈发回员工，所以当然不泄露」的假通过
 *
 * 【架构迁移 2026-08-31】评审员直接挂员工，不再建工作室；评审由 agent loop 自动拉起。
 *   studio_id 仍需反查：studio_id IN (SELECT id FROM studios WHERE executor_worker_id=?)
 *
 * 前置：
 *   1) 假模型端点（默认 18991）已运行，且按 model 给剧本：
 *      env PORT=18991 'REVIEW_SCRIPT_iso-reviewer=F1P' node e2e/fake_llm_server.js
 *      （model 名含 "reviewer" 才走评审剧本；变量名带连字符必须用 env 'K=V' 形式）
 *   2) 服务在 18175 运行，rootDir 指向干净临时库
 *
 * 用法：node e2e/verify_review_isolation.js（或 bash e2e/run_review_isolation.sh）
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18175';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18991';
const DB = process.env.DB || 'D:/tmp/review_isolation/worker.db';
const WDIR = process.env.WDIR || 'D:/tmp/review_isolation/wd';
const { execFileSync } = require('child_process');
const PY = process.env.PY || 'F:/Program/anaconda3/python.exe';
const DBQ = require('path').join(__dirname, 'dbq.py');
const fs = require('fs');

// 评审员 systemPrompt 里埋的唯一标记：一旦出现在员工侧即为泄露
const TOKEN = 'ISO_PRIVATE_TOKEN';
const LEAK_MARKS = ['VERDICT:', 'FINDINGS:', TOKEN];

function sql(query) {
  const out = execFileSync(PY, [DBQ, DB, query], { encoding: 'utf8', maxBuffer: 16 << 20 });
  return out.trim() ? JSON.parse(out) : [];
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
  try { json = JSON.parse(text); } catch (e) {}
  // 【坑】所有 /api 响应都是 {ok, data} 信封，必须解包 data，且 ok===false 也要当失败。
  if (!res.ok || (json && json.ok === false)) {
    const msg = json && json.message ? json.message : text.slice(0, 300);
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + msg);
  }
  return json && json.data !== undefined ? json.data : json;
}
async function waitFor(fn, timeoutMs, label) {
  const t0 = Date.now();
  while (Date.now() - t0 < timeoutMs) {
    const r = await fn();
    if (r) return r;
    await sleep(500);
  }
  throw new Error('等待超时：' + label);
}
function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  return ok;
}
const hits = (text) => LEAK_MARKS.filter((m) => String(text || '').includes(m));

(async () => {
  console.log('=== 评审私审数据与员工数据面隔离验证 ===');
  console.log('BASE=' + BASE + '  FAKE=' + FAKE + '  DB=' + DB + '  WDIR=' + WDIR);

  if (!await fetch(FAKE + '/v1/models').then((r) => r.ok).catch(() => false)) {
    console.error('假模型端点未就绪: ' + FAKE); process.exit(1);
  }
  await fetch(FAKE + '/__reset');

  fs.mkdirSync(WDIR, { recursive: true });

  const wc = {
    provider: 'openai', model: 'iso-worker', baseUrl: FAKE + '/v1',
    apiKey: 'k', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, maxRetries: 0,
  };
  const rc = {
    provider: 'openai', model: 'iso-reviewer', baseUrl: FAKE + '/v1',
    apiKey: 'k', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, maxRetries: 0,
  };
  const w = await api('POST', '/api/ai/workers', {
    name: 'iso员工', role: 'assistant', mode: 'agent', workingDir: WDIR,
    systemPrompt: '你是员工。', modelConfig: wc,
  });
  const r = await api('POST', '/api/ai/workers/' + w.id + '/reviewers', {
    name: '隔离委员', role: '评审',
    systemPrompt: '你是评审委员。私有标记 ' + TOKEN + ' 仅应出现在评审私审流中。',
    modelConfig: rc, enabled: true,
  });
  console.log('  worker=' + w.id + '  reviewer=' + r.id);

  // 建会话后发一条任务；评审由 postDrain 自动拉起（无手动 trigger 端点）。
  // 【坑】chat/stream 必须显式带 sessionId：不传会落到员工的 default-w-<id> 会话，
  // 后面按 sid 查 chat_log / tasks 一条都查不到 —— 表现为「0 条泄露」的**空通过**。
  const sess = await api('POST', '/api/ai/workers/' + w.id + '/sessions', { title: '隔离验证会话' });
  const sid = sess && sess.id;
  await api('POST', '/api/ai/workers/' + w.id + '/chat/stream',
    { text: '实现一个 hello world 工具并写 README。', sessionId: sid });

  const cyc = await waitFor(async () => {
    const js = (await api('GET', '/api/ai/workers/' + w.id + '/committee')) || {};
    const c = js.cycle;
    if (c && (c.status === 'approved' || c.status === 'exhausted' || c.status === 'errored')) return c;
    return null;
  }, 150000, '评审周期终态');

  const results = [];
  const R = (id, name, ok, detail) => results.push({ id, ok: rec(id, name, ok, detail) });

  R('I1', '评审周期正常结束（F1P：首轮 FAIL → 续改 → 复审 PASS）',
    cyc.status === 'approved', 'status=' + cyc.status);

  // --- 员工侧：消息接口 ---
  const msgs = (await api('GET', '/api/ai/workers/' + w.id + '/messages?sessionId=' + (sid || ''))) || [];
  const msgLeak = [];
  (Array.isArray(msgs) ? msgs : []).forEach((m) => {
    const h = hits(m.content) ;
    if (h.length) msgLeak.push({ role: m.role, marks: h, head: String(m.content || '').slice(0, 80) });
  });
  R('I2', '员工消息接口响应不含私审标记', msgLeak.length === 0,
    msgLeak.length ? JSON.stringify(msgLeak.slice(0, 2)) : '0 条泄露（消息 ' + msgs.length + ' 条）');

  // --- 员工侧：chat_log 落库 ---
  // 【坑】「不含标记」这类断言必须先证明**有数据**：查到 0 行时 `filter(...).length === 0`
  // 也会成立，是一条永远不会红的空断言（本用例首跑就是这么假通过的）。
  const logs = sql("SELECT role, content FROM chat_log WHERE session_id='" + (sid || '') + "'");
  const logLeak = logs.filter((x) => hits(x.content).length);
  R('I3', '员工聊天落库 chat_log 不含私审标记（且确有落库数据）',
    logs.length > 0 && logLeak.length === 0,
    logLeak.length ? JSON.stringify(logLeak.slice(0, 2)) : '0 条泄露（chat_log ' + logs.length + ' 行）');

  // --- 员工侧：任务表（注意列名是 user_text，不是 content）---
  const tasks = sql("SELECT source, user_text FROM tasks WHERE session_id='" + (sid || '') + "'");
  const taskLeak = tasks.filter((x) => hits(x.user_text).length);
  R('I4', '员工任务表 tasks 不含私审标记（且确有任务数据）',
    tasks.length > 0 && taskLeak.length === 0,
    taskLeak.length ? JSON.stringify(taskLeak.slice(0, 2)) : '0 条泄露（tasks ' + tasks.length + ' 行）');

  // --- 反向证据：评审真的跑了（否则「不泄露」是空断言）---
  const revMsgs = sql(
    "SELECT m.content FROM reviewer_messages m JOIN reviewer_runs rr ON m.run_id=rr.id " +
    "WHERE rr.studio_id IN (SELECT id FROM studios WHERE executor_worker_id='" + w.id + "')"
  );
  const withVerdict = revMsgs.filter((x) => String(x.content || '').includes('VERDICT:')).length;
  R('I5', '反向证据：评审确实执行（reviewer_messages 含 VERDICT 的消息 > 0）',
    withVerdict > 0, '私审消息=' + revMsgs.length + ' 含 VERDICT=' + withVerdict);

  // --- 正向证据：反馈确实发回了员工（否则「不泄露」也可能是因为压根没发）---
  const revTasks = tasks.filter((x) => x.source === 'reviewer');
  R('I6', '正向证据：员工侧存在 source=reviewer 的续改任务（反馈确实发回了）',
    revTasks.length > 0, 'reviewer 任务=' + revTasks.length + ' / 全部任务=' + tasks.length);

  const bad = results.filter((x) => !x.ok).map((x) => x.id);
  if (bad.length) {
    console.log('\n=== 存在未通过: ' + bad.join(',') + ' ===');
    process.exit(1);
  }
  console.log('\n=== 全部通过（' + results.length + '/' + results.length + '）===');
  console.log('REVIEW_ISOLATION_OK');
  process.exit(0);
})().catch((e) => { console.error('验证异常: ' + e.message); process.exit(1); });
