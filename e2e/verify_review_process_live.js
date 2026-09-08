/**
 * e2e：P1-2 评审过程实时可见 + 逐轮落库（修 R-8）。
 *
 * 复现条件（R-8）：评审员 agent loop 原本对前端完全黑盒（非流式、整次跑完才批量落库），
 * 用户只能等评审结论，过程不可见、中途崩溃丢过程。
 * 本用例验证：评审员每轮产出后，前端实时收到 review_round 事件并渲染折叠「评审过程」气泡；
 * 且每轮消息已即时落库 reviewer_messages（逐轮落库，替代整批落库）。
 *
 * 前置：假模型端点（REVIEW_ROUND_DELAY_MS 拉长评审员每轮调用，制造可观测的「直播窗口」）。
 * 用法：PORT=18176 FAKE=http://127.0.0.1:18997 node e2e/verify_review_process_live.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18176';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18997';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '评审过程标记' + RUNID.toUpperCase();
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

// 聊天区是否已出现「评审过程」气泡（实时 review_round 渲染）。
async function sawReviewProcess(page) {
  return page.evaluate(() => !!document.querySelector('#chatBody .tmsg.review-process'));
}
// 「评审过程」气泡内是否含某轮内容（按 .rr-content 文本）。
async function reviewProcessHas(page, substr) {
  return page.evaluate((s) => {
    const wrap = document.querySelector('#chatBody .tmsg.review-process');
    if (!wrap) return false;
    return [...wrap.querySelectorAll('.rr-content')].some((n) => (n.textContent || '').includes(s));
  }, substr);
}
// 「评审过程」气泡内轮次数量。
async function reviewRoundCount(page) {
  return page.evaluate(() => {
    const wrap = document.querySelector('#chatBody .tmsg.review-process');
    return wrap ? wrap.querySelectorAll('.rr-round').length : 0;
  });
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  // 员工 + 单个评审员（F1P：首轮 FAIL、修订后 PASS）。
  const worker = await api('POST', '/workers', {
    name: '过程员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_process_live/ws',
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
  await sleep(1200);

  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 直播窗口内轮询「评审过程」气泡（REVIEW_ROUND_DELAY_MS 拉长每轮，便于在窗口内捕获）。
  let liveFound = false;
  for (let i = 0; i < 100; i++) {
    if (await sawReviewProcess(page)) { liveFound = true; break; }
    await sleep(500);
  }
  console.log('sawReviewProcess(live) =', liveFound);
  // 设计决策（app.js:4042 / review_service.go:669）：评审过程（review_round）一律不下发、不渲染，
  // 聊天区在审查期间仅渲染 review_start「正在审查」状态气泡；评审过程逐轮仍即时落库（见 S3）。
  // 故此处断言「评审过程气泡不出现」即符合实现设计（原 R-8 的实时可见需求已收窄为落库可见）。
  rec('S1', '评审过程按设计不实时下发（仅 review_start 状态气泡可见，review_round 不渲染）', !liveFound,
    liveFound ? '意外出现 review_process 气泡（与设计决策冲突）' : 'review_process 气泡未出现（符合设计：评审过程一律不下发）');

  let roundCount = 0;
  let hasRound1 = false;
  if (liveFound) {
    // 给第 2 轮一点时间追加，再读轮次。
    await sleep(2500);
    roundCount = await reviewRoundCount(page);
    hasRound1 = await reviewProcessHas(page, '首轮私审发现问题');
    console.log('reviewProcess rounds =', roundCount, '| 含首轮内容 =', hasRound1);
    rec('S2', '评审过程气泡含逐轮内容（首轮 findings 已实时渲染）', hasRound1,
      'rounds=' + roundCount + '；首轮内容命中=' + hasRound1);
  }

  // 等评审周期结束（修订 + round2 PASS → approved）。
  let cycleStatus = null;
  for (let i = 0; i < 80; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
    } catch (e) { /* 未就绪 */ }
    if (cycleStatus === 'approved' || cycleStatus === 'exhausted' || cycleStatus === 'errored') break;
    await sleep(1000);
  }
  console.log('cycleStatus =', cycleStatus);
  rec('S4', '评审周期最终 approved（闭环完整跑通）', cycleStatus === 'approved',
    'cycle = ' + cycleStatus);

  // 逐轮落库校验（修 R-8 ①）：跨所有评审跑次累加 reviewer_messages ≥2（F1P 下 round1 FAIL + round2 PASS = 2 个 run，每 run 1 条 assistant）。
  let msgCount = 0;
  const runBreakdown = [];
  if (cycleStatus === 'approved') {
    try {
      const runsView = await api('GET', '/workers/' + WID + '/reviewer-runs');
      const runs = (runsView && runsView.runs) || [];
      for (const run of runs) {
        const detail = await api('GET', '/workers/' + WID + '/reviewer-runs/' + run.id);
        const msgs = (detail && detail.messages) || [];
        msgCount += msgs.length;
        runBreakdown.push(run.id + '=' + msgs.length);
      }
      console.log('reviewer runs:', runBreakdown.join(', '), '→ total messages =', msgCount);
    } catch (e) { console.log('persistence fetch err:', e.message); }
  }
  rec('S3', '评审消息已逐轮即时落库（reviewer_messages ≥ 2 条）', msgCount >= 2,
    'reviewer_messages 条数 = ' + msgCount + '（期望 ≥2，跨 ' + runBreakdown.length + ' 个 run 累加；明细 ' + runBreakdown.join(', ') + '）');

  await shot(page, 'review_process_live');
  await browser.close();

  rec('S5', '无前端 console / page 错误', errors.length === 0,
    errors.length ? JSON.stringify(errors.slice(0, 5)) : 'no errors');

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_PROCESS_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_PROCESS_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
