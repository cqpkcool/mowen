/**
 * e2e：内联「审批记录」只展示当前最新 task 关联的跑次；全屏时间线仍展示全部历史轮次。
 *
 * 前置：假模型端点（REVIEW_SCRIPT_cur-reviewer=F1P：第 1 次 FAIL → 员工修订 → 第 2 次 PASS）。
 *   由于按 model 维度全局计数，本套件的两次提交会产生：
 *     · 第 1 次提交（根任务 T1）：评审员 n=1 FAIL + n=2 PASS → 2 条跑次（root=T1）
 *     · 第 2 次提交（根任务 T2）：评审员 n=3 PASS        → 1 条跑次（root=T2）
 *   故该评审员共 3 条跑次，但内联「审批记录」只应显示当前最新任务 T2 的 1 条（头部标注 1/3）。
 *
 * 断言：
 *   C1  /reviewer-runs 返回 currentTaskId 非空（= 最近一次跑次归属的根任务 T2）
 *   C2  每条跑次带 rootTaskId；按 rootTaskId 分组得 ≥2 个根（过滤确有意义，非退化）
 *   C3  存在 rootTaskId === currentTaskId 的跑次（T2），也存在不同 rootTaskId 的跑次（T1）
 *   C4  内联审批记录头部含「最新任务」标记，且形如「N/M」
 *   C5  内联审批记录条目数 == API 中 rootTaskId===currentTaskId 的跑次数（只显示当前任务）
 *   C6  全屏历史时间线 .rh-item 轮次数 == 不同 rootTaskId 数（==2，全部历史都在）
 *
 * 用法：node e2e/verify_review_cur_task.js  （前置 server + fake 由 run_review_cur_task.sh 拉起）
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18177';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18997';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER1 = '当前任务A' + RUNID.toUpperCase();
const MARKER2 = '当前任务B' + RUNID.toUpperCase();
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

async function waitCycleApproved(page, wid, label) {
  let status = null;
  for (let i = 0; i < 180; i++) {
    try {
      const view = await api('GET', '/workers/' + wid + '/committee');
      status = view && view.cycle && view.cycle.status;
      if (status === 'approved' || status === 'exhausted' || status === 'errored') break;
    } catch (e) { /* 接口未就绪 */ }
    await sleep(1000);
  }
  console.log(label + ' cycle =', status);
  return status;
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: '当前任务员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_curtask/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  const rev = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true,
    modelConfig: mc('cur-reviewer'), maxRevisions: 3,
  });
  const REV = rev.id;
  console.log('reviewer =', REV);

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

  // ---- 第 1 次提交（根任务 T1）----
  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER1 + ' 请实现 sum_even(nums)：返回偶数之和');
  await page.click('#btnSend');
  console.log('已提交 T1：', MARKER1);
  await waitCycleApproved(page, WID, 'T1');

  // ---- 第 2 次提交（根任务 T2）----
  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER2 + ' 再实现 product_odd(nums)：返回奇数之积');
  await page.click('#btnSend');
  console.log('已提交 T2：', MARKER2);
  await waitCycleApproved(page, WID, 'T2');

  // ---- 端点结构断言（先轮询到数据稳定：T2 的跑次可能晚于 legacy cycle 翻 approved 才落库）----
  let rv = null;
  for (let i = 0; i < 40; i++) {
    rv = await api('GET', '/workers/' + WID + '/reviewer-runs');
    const n = (rv && rv.runs) ? rv.runs.length : 0;
    // 本剧本确定产出 3 条跑次（T1: FAIL+PASS，T2: PASS）；等到 3 条即视为稳定。
    if (n >= 3) break;
    await sleep(1000);
  }
  const runs = (rv && rv.runs) || [];
  const currentTaskId = (rv && rv.currentTaskId) || '';
  rec('C1', '/reviewer-runs 返回非空 currentTaskId', currentTaskId.length > 0, 'currentTaskId=' + currentTaskId);
  const roots = {};
  let allHaveRoot = true;
  runs.forEach((r) => {
    if (!r.rootTaskId) allHaveRoot = false;
    (roots[r.rootTaskId] = roots[r.rootTaskId] || []).push(r);
  });
  rec('C2', '每条跑次带 rootTaskId 且按 root 分组得 ≥2 个根', allHaveRoot && Object.keys(roots).length >= 2,
    '根数=' + Object.keys(roots).length + ' 各根跑次=' + JSON.stringify(Object.keys(roots).map((k) => roots[k].length)));
  const curRuns = roots[currentTaskId] || [];
  const otherRoots = Object.keys(roots).filter((k) => k !== currentTaskId);
  rec('C3', '存在 T2(current) 与 T1(历史) 两类根跑次', curRuns.length >= 1 && otherRoots.length >= 1,
    'currentRuns=' + curRuns.length + ' 历史根数=' + otherRoots.length);

  // ---- 浏览器：内联审批记录只显示当前任务 ----
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1400);
  // 展开委员会面板（dock 是手风琴，同时只开一个）
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(1000);
  // 等待一次面板重渲染完成（polling 2.5s），确保拿到带 currentTaskId 的最新渲染
  await sleep(1800);

  const inline = await page.evaluate((rev) => {
    const card = document.querySelector('.committee-view .msg-item[data-rid="' + rev + '"]');
    if (!card) return { found: false };
    const items = card.querySelectorAll('.rv-run-item');
    const head = card.querySelector('.rv-records-head');
    return { found: true, runCount: items.length, head: head ? head.textContent.trim() : '' };
  }, REV);
  rec('C4', '内联审批记录头部含「最新任务」且形如 N/M',
    inline.found && /最新任务/.test(inline.head) && /\uFF08\s*\d+\s*\/\s*\d+\s*\uFF09/.test(inline.head),
    'head=' + JSON.stringify(inline.head));
  rec('C5', '内联审批记录条目数 == 当前任务跑次数（只显示最新任务）',
    inline.found && inline.runCount === curRuns.length,
    '内联=' + (inline.found ? inline.runCount : '?') + ' API当前任务=' + curRuns.length);

  // ---- 浏览器：全屏历史时间线展示全部轮次 ----
  const histBtn = await page.$('#btnReviewHistory');
  rec('C5a', '委员会面板存在「历史评审记录」按钮', !!histBtn, histBtn ? 'ok' : '未找到 #btnReviewHistory');
  if (histBtn) await histBtn.click();
  let modalActive = false;
  try {
    await page.waitForSelector('#reviewHistoryModal.active', { timeout: 5000 });
    modalActive = true;
  } catch (e) { /* 未激活 */ }
  rec('C5b', '点击后全屏历史评审记录弹窗激活', modalActive, modalActive ? 'active' : '未激活');

  // 内容异步渲染：modal 的 active 类在 openReviewHistoryModal 同步加上，但 #rhBody 的 .rh-item
  // 要等 GET /review-history 返回并 renderReviewHistory 完成后才写入。断言前必须等内容真正就绪。
  if (modalActive) {
    try { await page.waitForSelector('#rhBody .rh-item', { timeout: 5000 }); } catch (e) { /* 超时则 itemCount=0，C6 失败会暴露 */ }
  }
  const itemCount = await page.$$eval('#rhBody .rh-item', (els) => els.length).catch(() => 0);
  rec('C6', '全屏时间线轮次数 == 不同根任务数（全部历史都在）',
    itemCount === Object.keys(roots).length, '时间线轮次=' + itemCount + ' 根数=' + Object.keys(roots).length);

  // 历史时间线应同时含两次提交的标记文本
  const histText = await page.$eval('#rhBody', (e) => e.textContent).catch(() => '');
  rec('C7', '历史时间线含两次提交的标记文本', histText.includes(MARKER1) && histText.includes(MARKER2),
    '含A=' + histText.includes(MARKER1) + ' 含B=' + histText.includes(MARKER2));

  await shot(page, 'cur_task');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_CUR_TASK_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_CUR_TASK_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：' + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
