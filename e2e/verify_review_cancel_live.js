/**
 * e2e：P1-3 评审可取消 + 评审级独立超时（修 R-5 / R-6）。
 *
 * 复现条件（R-5）：评审员 agent loop 原取消探针恒 false，用户在评审中点「停止」无效，
 * 评审员会一路跑到自然结束、继续走 gate（表现为「停止不生效」）。
 * 本用例验证：评审进行中（reviewer-runs 状态 running）点「停止」→ 取消信号经共用的
 * CancelRegistry 传入评审 loop → 本轮调用返回后即时中止 → run 状态 cancelled、决策 cancel，
 * 周期放弃（复用 errored 终态），绝不给 worker 回灌修订/反馈。
 *
 * 独立超时（R-6）：reviewer run 的 modelConfigJSON 应含 timeoutMs=120000（reviewer.timeoutMs，
 * 与 worker 的 model.timeoutMs 解耦），底层 http.Client.Timeout 据此约束非流式评审调用，
 * 端点挂起时按此上限放弃（本用例不直接跑满 120s，仅断言配置已生效）。
 *
 * 前置：假模型端点（REVIEW_ROUND_DELAY_MS 拉长评审员每轮调用，制造可点停止的「评审进行中」窗口）。
 * 用法：PORT=18179 FAKE=http://127.0.0.1:18998 node e2e/verify_review_cancel_live.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18179';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18998';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '评审取消标记' + RUNID.toUpperCase();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const results = [];
function rec(id, name, ok, detail) {
  results.push({ id, name, ok });
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  if (!ok) markFailure();
  return ok;
}

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) { /* 非 JSON */ }
  if (!res.ok || (json && json.ok === false)) {
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + text.slice(0, 300));
  }
  return json && json.data !== undefined ? json.data : json;
}

async function selectWorker(page, name) {
  for (let i = 0; i < 40; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) {
      const t = await it.textContent();
      if (t && t.includes(name)) { await it.click(); return true; }
    }
    await sleep(250);
  }
  return false;
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  // 员工 + 单个评审员（评审模型 ev-reviewer，worker 模型 worker-model）。
  const worker = await api('POST', '/workers', {
    name: '取消员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_cancel_live/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  const rev = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true,
    modelConfig: mc('ev-reviewer'), maxRevisions: 3,
  });
  console.log('reviewer =', rev.id);

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await selectWorker(page, worker.name);
  await sleep(800);

  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py 实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 轮询 reviewer-runs 直到出现 running（评审员开始调用模型，阻塞在 REVIEW_ROUND_DELAY_MS 窗口内），
  // 命中即点「停止」——验证 R-5：停止信号能在评审进行中下发并被 loop 感知。
  let stopped = false;
  let runningSeenAt = -1;
  for (let i = 0; i < 200; i++) {
    let running = false;
    try {
      const runsView = await api('GET', '/workers/' + WID + '/reviewer-runs');
      const runs = (runsView && runsView.runs) || [];
      running = runs.some((r) => r.status === 'running');
    } catch (e) { /* 评审尚未建 run */ }
    if (running) {
      runningSeenAt = i;
      await api('POST', '/workers/' + WID + '/cancel', {});
      stopped = true;
      console.log('在评审进行中（i=' + i + '）点了停止');
      break;
    }
    await sleep(150);
  }
  rec('S1', '评审进行中成功点停止（取消信号已下发）', stopped,
    stopped ? ('runningSeenAt i=' + runningSeenAt) : '未捕获到 reviewer run running 状态（评审太快或端点异常）');

  // 等待 run 变为 cancelled（停止生效，未继续走 gate）。
  let cancelled = false;
  let runStatus = '';
  let runID = '';
  for (let i = 0; i < 120; i++) {
    try {
      const runsView = await api('GET', '/workers/' + WID + '/reviewer-runs');
      const runs = (runsView && runsView.runs) || [];
      const run = runs.find((r) => r.status === 'cancelled');
      if (run) { cancelled = true; runStatus = run.status; runID = run.id; break; }
    } catch (e) {}
    await sleep(250);
  }
  rec('S2', '评审 run 状态 = cancelled（停止生效，未继续 gate）', cancelled, 'runStatus=' + runStatus);

  // 该 run 的决策应为 cancel（证明走 P1-3 的 cancel 分支，而非 error / fail / pass；绝不回灌 worker）。
  let decision = '';
  if (runID) {
    try {
      const detail = await api('GET', '/workers/' + WID + '/reviewer-runs/' + runID);
      const dec = (detail && detail.decision) || (detail && detail.decisions && detail.decisions[0]);
      decision = (dec && dec.decision) || '';
    } catch (e) { console.log('run detail err:', e.message); }
  }
  rec('S3', '评审决策 = cancel（走取消分支，未回灌 worker、未伪装 error）', decision === 'cancel',
    'decision=' + decision);

  // 评审级独立超时已生效：run 的 modelConfig.timeoutMs=120000（reviewer.timeoutMs，默认 120s，与 worker 的 30000 解耦）。
  // detail 接口把 modelConfig 嵌套在 run.modelConfig（脱敏对象），直接读字段。
  let timeoutMs = -1;
  if (runID) {
    try {
      const detail = await api('GET', '/workers/' + WID + '/reviewer-runs/' + runID);
      const mc = detail && detail.run && detail.run.modelConfig;
      if (mc && typeof mc.timeoutMs === 'number') timeoutMs = mc.timeoutMs;
    } catch (e) { console.log('timeout parse err:', e.message); }
  }
  rec('S4', '评审级独立超时生效（modelConfigJSON timeoutMs=120000，不复用 worker 的 30000）', timeoutMs === 120000,
    'timeoutMs=' + timeoutMs);

  rec('S5', '无前端 console / page 错误', errors.length === 0,
    errors.length ? JSON.stringify(errors.slice(0, 5)) : 'no errors');

  await shot(page, 'review_cancel_live');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_CANCEL_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_CANCEL_FAIL ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：' +
      failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => {
  console.error('E2E_CRASH:', e);
  process.exit(2);
});
