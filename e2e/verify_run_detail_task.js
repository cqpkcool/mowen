/**
 * e2e：评审跑次明细弹窗「评审对象」卡 —— 展示被评审任务到底提交了什么消息。
 *
 * 背景：审批记录 → 跑次明细弹窗原先只有「评审员 / 模型构建参数 / 消息时间线 / 决策」，
 *       看不出这次评审审的是哪条提交。本次改动后端在 reviewerRunDetail 里按 run.task_id
 *       回查 tasks 行并随详情下发，前端渲染「评审对象」卡（来源 / 模式 / 原文）。
 *
 * 断言：
 *   A1  详情接口返回 task 对象，且 task.id === run.taskId（关联正确，不是空壳）。
 *   A2  存在 source='user' 的跑次，其 task.userText 与用户原文一致（含唯一标记）。
 *   A3  存在 source='reviewer' 的跑次（FAIL → 续改产生的修订子任务），userText 非空且是评审反馈。
 *   A4  浏览器里点开跑次 → #rrBody 出现「评审对象」小标题。
 *   A5  #rrBody 里渲染出用户原文（唯一标记命中）。
 *   A6  修订子任务那次跑次的来源 chip 显示「评审反馈」。
 *
 * 前置：假模型端点（REVIEW_SCRIPT_reviewer-A=F1P / reviewer-B=P）+ 服务实例已启动。
 * 用法：node e2e/verify_run_detail_task.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18161';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18997';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '任务标记' + RUNID.toUpperCase();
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
    name: '明细员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/run_detail/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // reviewer-A(F1P)：首轮 FAIL → 员工续改 → 复审 PASS；reviewer-B(P)：直接 PASS。
  // 于是会产生两类跑次：审「用户原提交」的、审「评审反馈修订子任务」的。
  const revA = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true, modelConfig: mc('reviewer-A'), maxRevisions: 3,
  });
  const revB = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员乙', role: '质量验收人', enabled: true, modelConfig: mc('reviewer-B'), maxRevisions: 3,
  });
  console.log('reviewers =', revA.id, revB.id);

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

  // 发消息 → 员工完成 → 评审串行闭环（甲 FAIL → 续改 → 甲复审 PASS → 乙 PASS）
  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 轮询：跑次列表（/reviewer-runs）+ 周期状态（/committee）都收口才算完。
  // 注意 runs 不在 committee 视图里，是两个独立接口（前端 cmLoadReviewers 也是并发拉这两个）。
  let runs = [], cycleStatus = null;
  for (let i = 0; i < 150; i++) {
    try {
      const rv = await api('GET', '/workers/' + WID + '/reviewer-runs');
      runs = (rv && rv.runs) || [];
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
      if (runs.length >= 3 && (cycleStatus === 'approved' || cycleStatus === 'rejected'
        || cycleStatus === 'exhausted' || cycleStatus === 'errored')) break;
    } catch (e) { /* 接口未就绪 */ }
    await sleep(1000);
  }
  console.log('cycle =', cycleStatus, 'runs =', runs.length);
  if (!runs.length) { console.log('RUN_DETAIL_TASK_FAIL 未产生任何评审跑次'); await browser.close(); process.exit(1); }

  // ---------- 后端断言：详情接口里的 task ----------
  const details = [];
  for (const r of runs) {
    const d = await api('GET', '/workers/' + WID + '/reviewer-runs/' + r.id);
    details.push(d);
  }

  const withTask = details.filter((d) => d.task && d.task.id && d.task.id === d.run.taskId);
  rec('A1', '详情接口返回 task 且 id 与 run.taskId 一致', withTask.length === details.length,
    withTask.length + '/' + details.length + ' 条跑次带正确 task');

  const userRun = details.find((d) => d.task && d.task.source === 'user' && String(d.task.userText || '').includes(MARKER));
  rec('A2', '存在 source=user 的跑次，task.userText 即用户原文', !!userRun,
    userRun ? 'taskId=' + userRun.task.id + ' 原文=' + JSON.stringify(String(userRun.task.userText).slice(0, 60)) : '未找到');

  const revRun = details.find((d) => d.task && d.task.source === 'reviewer');
  rec('A3', '存在 source=reviewer 的跑次（续改修订子任务），userText 非空', !!(revRun && String(revRun.task.userText || '').trim()),
    revRun ? 'taskId=' + revRun.task.id + ' sourceName=' + revRun.task.sourceName
      + ' 反馈=' + JSON.stringify(String(revRun.task.userText).slice(0, 60))
      : '未找到 reviewer 来源跑次（可能首轮全 PASS）');

  rec('A3b', 'task 带 mode 字段（模式 chip 有值）', details.every((d) => d.task && d.task.mode),
    JSON.stringify(details.map((d) => d.task && d.task.mode)));

  // ---------- 前端断言：明细弹窗渲染 ----------
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1200);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await page.waitForSelector('#committeeView .rv-run-item', { timeout: 20000 });
  await sleep(600);

  async function openRun(runId) {
    // 关掉上一次的弹窗：必须用 Escape（弹窗自带 Esc 处理器），
    // 不能 inline 改 display —— 那会盖掉 .active 类的显隐规则，导致下次打开仍是 hidden。
    const opened = await page.evaluate(() => {
      const m = document.querySelector('#reviewerRunModal');
      return !!(m && m.classList.contains('active'));
    });
    if (opened) { await page.keyboard.press('Escape'); await sleep(600); }
    await page.click('.rv-run-item[data-run="' + runId + '"]');
    await page.waitForSelector('#reviewerRunModal', { state: 'visible', timeout: 10000 });
    await sleep(1200);
    return page.evaluate(() => {
      const b = document.querySelector('#rrBody');
      if (!b) return { text: '(no #rrBody)' };
      const sub = [...b.querySelectorAll('.rt-sub')].map((e) => e.textContent.trim());
      const kv = [...b.querySelectorAll('.rt-cfg-kv')].map((e) => e.textContent.trim());
      const taskTextEl = b.querySelector('.rt-returned.task-text');
      return {
        text: String(b.textContent || ''),
        subs: sub,
        kv,
        taskText: taskTextEl ? String(taskTextEl.textContent || '') : null,
      };
    });
  }

  let domUser = null, domRev = null;
  if (userRun) domUser = await openRun(userRun.run.id);
  if (revRun) domRev = await openRun(revRun.run.id);

  rec('A4', '明细弹窗出现「评审对象」小标题', !!(domUser && domUser.subs.includes('评审对象')),
    domUser ? 'subs=' + JSON.stringify(domUser.subs) : '无 user 跑次');

  rec('A5', '明细弹窗渲染出用户原文（唯一标记命中）',
    !!(domUser && domUser.taskText && domUser.taskText.includes(MARKER)),
    domUser ? 'taskText=' + JSON.stringify(String(domUser.taskText).slice(0, 80)) : '无 user 跑次');

  rec('A6', '修订子任务跑次的来源 chip 显示「评审反馈」',
    !!(domRev && domRev.kv.some((s) => s.includes('评审反馈'))),
    domRev ? 'kv=' + JSON.stringify(domRev.kv) : '无 reviewer 跑次');

  await shot(page, 'run_detail');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'RUN_DETAIL_TASK_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'RUN_DETAIL_TASK_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
