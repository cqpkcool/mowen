/**
 * e2e：全屏「历史评审记录」时间线 —— 按 root task 聚合每轮（用户消息 + worker 产出 + 评审员评语）。
 *
 * 前置：假模型端点（REVIEW_SCRIPT_hist-reviewer=F1P：首轮 FAIL 带 2 条 file:line 证据，复审 PASS）。
 * 断言：
 *   H1  review-history 端点返回 rounds 数组（≥1）
 *   H2  每轮含非空 userMessage（我发的消息）
 *   H3  每轮含非空 workerOutput（worker 产出）
 *   H4  每轮含 reviewers 数组且至少 1 条带 decision（fail/pass）
 *   H5  点击「历史评审记录」按钮后 #reviewHistoryModal 激活（全屏弹出）
 *   H6  时间线渲染出 .rh-item 轮次条目
 *   H7  用户消息块包含标记文本（我发的消息）
 *   H8  worker 产出块非空
 *   H9  至少出现 1 个 FAIL 徽标 + 1 个 PASS 徽标（首轮 FAIL、复审 PASS）
 *   H10 评审员评语含 evidence 定位项（- file:line issue）
 *
 * 用法：node e2e/verify_review_history.js  （前置 server + fake 由 run_review_history.sh 拉起）
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18176';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18996';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '历史标记' + RUNID.toUpperCase();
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

  const worker = await api('POST', '/workers', {
    name: '历史员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_hist/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // F1P：首轮 FAIL（带 2 条 file:line 证据）→ 员工续改 → 复审 PASS。
  const rev = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true,
    modelConfig: mc('hist-reviewer'), maxRevisions: 3,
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

  // 等评审闭环收口
  let cycleStatus = null;
  for (let i = 0; i < 150; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
      if (cycleStatus === 'approved' || cycleStatus === 'exhausted' || cycleStatus === 'errored') break;
    } catch (e) { /* 接口未就绪 */ }
    await sleep(1000);
  }
  console.log('cycle =', cycleStatus);

  // ---- 端点结构断言 ----
  const hist = await api('GET', '/workers/' + WID + '/review-history');
  const rounds = (hist && hist.rounds) || [];
  rec('H1', 'review-history 返回 rounds 数组（≥1）', rounds.length >= 1, 'rounds=' + rounds.length);
  const r0 = rounds[0] || {};
  rec('H2', '每轮含非空 userMessage（我发的消息）',
    typeof r0.userMessage === 'string' && r0.userMessage.trim().length > 0, '首轮用户消息=' + JSON.stringify((r0.userMessage || '').slice(0, 40)));
  rec('H3', '每轮含非空 workerOutput（worker 产出）',
    typeof r0.workerOutput === 'string' && r0.workerOutput.trim().length > 0, '长度=' + (r0.workerOutput || '').length);
  const revs = r0.reviewers || [];
  rec('H4', '每轮含 reviewers 且至少 1 条带 decision',
    revs.length >= 1 && revs.some((x) => x.decision === 'fail' || x.decision === 'pass'),
    'reviewers=' + revs.length + ' decisions=' + revs.map((x) => x.decision).join(','));

  // ---- 浏览器弹窗 + 时间线渲染 ----
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1200);

  const histBtn = await page.$('#btnReviewHistory');
  rec('H5a', '委员会面板存在「历史评审记录」按钮', !!histBtn, histBtn ? 'ok' : '未找到 #btnReviewHistory');
  if (histBtn) await histBtn.click();
  let modalActive = false;
  try {
    await page.waitForSelector('#reviewHistoryModal.active', { timeout: 5000 });
    modalActive = true;
  } catch (e) { /* 未激活 */ }
  rec('H5', '点击后全屏历史评审记录弹窗激活', modalActive, modalActive ? 'active' : '未激活');

  const itemCount = await page.$$eval('#rhBody .rh-item', (els) => els.length).catch(() => 0);
  rec('H6', '时间线渲染出轮次条目（.rh-item）', itemCount >= 1, 'items=' + itemCount);

  const userText = await page.$eval('#rhBody .rh-block.user .rh-text', (e) => e.textContent).catch(() => '');
  rec('H7', '用户消息块包含标记文本', userText.includes(MARKER), '首 40 字=' + JSON.stringify(userText.slice(0, 40)));

  const workerText = await page.$eval('#rhBody .rh-block.worker .rh-text', (e) => e.textContent).catch(() => '');
  rec('H8', 'worker 产出块非空', workerText.trim().length > 0, '长度=' + workerText.length);

  const badges = await page.$$eval('#rhBody .rh-badge', (els) => els.map((e) => e.textContent.trim())).catch(() => []);
  const hasFail = badges.some((b) => b === '不通过' || b === 'FAIL' || b === '修订');
  const hasPass = badges.some((b) => b === '通过' || b === 'PASS');
  rec('H9', '至少出现 FAIL 与 PASS 两种徽标（首轮 FAIL、复审 PASS）',
    hasFail && hasPass, '徽标=' + JSON.stringify(badges));

  const evCount = await page.$$eval('#rhBody .rh-rev-ev-item', (els) => els.length).catch(() => 0);
  rec('H10', '评审员评语含 evidence 定位项（- file:line issue）', evCount >= 1, 'evidence 项=' + evCount);

  await shot(page, 'review_history');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_HISTORY_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_HISTORY_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：' + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
