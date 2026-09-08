/**
 * 针对性验证：需求 §8.6.3「会话任务列表显示整条链 + 每一环标着是谁发起的」。
 * 驱动一次评审闭环（F1P 脚本：首轮 FAIL → 修订 → 通过），然后断言：
 *   A1 会话任务列表出现 ≥ 2 行（用户原始任务 + 评审反馈子任务）
 *   A2 用户原始任务标「我」
 *   A3 评审反馈子任务标「评审员 XXX」（带具体评审员名）
 *   A4 子任务相对父任务有层级缩进（marginLeft > 0）
 *   A5 后端 /session-tasks 证据：存在 source=user 根任务 + source=reviewer 子任务（parent 指向根）
 *   A6 无 JS 错误
 *
 * 【架构迁移 2026-08-31】原实现用已删除的独立工作室 UI 建场景
 * （#btnCreateReviewTeam → #modalStudios → #stSave，三者已从 index.html 移除）。
 * 现改为：评审员直接挂员工（POST /api/ai/workers/:workerId/reviewers），
 * 评审由 agent loop 自动拉起（无需 /api/ai/studios/:id/trigger），
 * 委员会视图走 GET /api/ai/workers/:workerId/committee。
 * 后半段的 DOM 断言（#sessionTaskList .task-row / .msg-src-tag / .mrole.user / marginLeft）原样保留。
 *
 * 前置：
 *   1) 假模型端点（默认 18992）已运行，且按 model 给剧本：
 *      env PORT=18992 'REVIEW_SCRIPT_chain-reviewer=F1P' node e2e/fake_llm_server.js
 *      （model 名含 "reviewer" 才走评审剧本；变量名带连字符必须用 env 'K=V' 形式）
 *   2) 服务在 18174 运行，rootDir 指向干净临时库
 *
 * 用法：node e2e/verify_tasklist_labels.js
 *      （或用一键脚本 bash e2e/run_tasklist_labels.sh）
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const PORT = process.env.PORT || '18174';
const FAKE = 'http://127.0.0.1:' + (process.env.FAKE_PORT || '18992') + '/v1';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const WDIR = process.env.WDIR || 'D:/tmp/tasklist_labels/ws';
const sleep = ms => new Promise(r => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method, headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let j = null;
  try { j = JSON.parse(text); } catch (e) {}
  // 【坑】必须解包 {ok,data} 信封，且 ok===false 也要当失败（业务错误可能仍返 HTTP 200）。
  if (!res.ok || (j && j.ok === false)) {
    throw new Error(method + ' ' + path + ' -> ' + res.status + ' ' + text.slice(0, 300));
  }
  return j && j.data !== undefined ? j.data : {};
}

async function clickWhenReady(page, sel, tries = 60) {
  for (let i = 0; i < tries; i++) {
    const ok = await page.evaluate(s => {
      const el = document.querySelector(s);
      if (el && el.offsetParent !== null) { el.click(); return true; }
      return false;
    }, sel);
    if (ok) return true;
    await sleep(120);
  }
  return false;
}

async function selectWorker(page, name) {
  for (let i = 0; i < 30; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) {
      const t = await it.textContent();
      if (t && t.includes(name)) { await it.click(); return true; }
    }
    await sleep(200);
  }
  return false;
}

function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  if (!ok) markFailure();
  return ok;
}

(async () => {
  const MC = { provider: 'openai', model: 'chain-worker', baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048 };
  const MC_REV = { provider: 'openai', model: 'chain-reviewer', baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048 };

  const worker = await api('POST', '/workers', {
    name: '标签员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: WDIR, modelConfig: MC,
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // 评审员直接挂员工（不再建工作室）。F1P 剧本：首轮 FAIL → 产生 reviewer 子任务 → 复审 PASS。
  const revs = [];
  for (const [nm, role] of [['性能官', '性能评审'], ['安全官', '安全评审']]) {
    const r = await api('POST', '/workers/' + WID + '/reviewers',
      { name: nm, role, enabled: true, modelConfig: MC_REV });
    revs.push(r.id);
  }
  console.log('reviewers =', revs.join(' '));

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async d => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  if (!await selectWorker(page, worker.name)) throw new Error('未能选中员工：' + worker.name);
  await sleep(1200);

  // 展开委员会 dock 面板（accordion）—— 仅用于确认评审员已挂载，不影响本用例断言
  await clickWhenReady(page, '.dock-acc-header[data-toggle="committee"]');
  await sleep(500);
  const committeeText = await page.evaluate(() => {
    const e = document.querySelector('#committeeView');
    return e ? e.textContent : '';
  });
  const reviewersShown = ['性能官', '安全官'].filter(n => committeeText.includes(n));
  console.log('委员会面板显示评审员 =', reviewersShown.join(',') || '（无）');

  await clickWhenReady(page, '#btnReloadPending');
  await sleep(500);

  // 发消息 → 员工完成 → 评审首轮 FAIL → 反馈子任务 → 修订 → 复审 PASS
  await page.click('#chatInput');
  await page.fill('#chatInput', '请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');

  // A1：等待会话任务列表出现至少 2 条（原始任务 + 评审反馈子任务）
  let taskRowsEnough = false;
  for (let i = 0; i < 150; i++) {
    const n = await page.evaluate(() => document.querySelectorAll('#sessionTaskList .task-row').length);
    if (n >= 2) { taskRowsEnough = true; break; }
    await sleep(500);
  }

  // 【坑】#sessionTaskList 在「待处理」dock 面板（data-toggle="pending"）内，而上一步为了看
  // 评审员展开了 committee 面板 —— accordion 同时只开一个，pending 此时是折叠的。
  // 折叠态下 querySelectorAll 仍能取到 .task-row（元素在 DOM 里，只是不可见），
  // 断言会「通过」但其实验的是隐藏 DOM，且 #btnReloadPending 因 offsetParent 为 null 点不到。
  // 故断言前必须显式展开 pending 面板，并把「面板确实可见」本身做成断言 A0。
  // 展开待处理面板（幂等：仅当尚未展开时才点击，避免 onReset 在续连时强制展开 pending 后
  // 一次多余点击把它又收起，导致 A0 的 visible=false）。
  const pendingOpened = await page.evaluate(() => {
    const sec = document.querySelector('.dock-acc-section[data-acc="pending"]');
    const header = document.querySelector('.dock-acc-header[data-toggle="pending"]');
    if (!header) return false;
    if (sec && sec.classList.contains('collapsed')) { header.click(); }
    return true;
  });
  await sleep(400);
  const pendingVisible = await page.evaluate(() => {
    const ul = document.getElementById('sessionTaskList');
    return !!ul && ul.offsetParent !== null && ul.offsetWidth > 0;
  });

  // 手动刷新会话任务列表（不静默吞失败：记进结果，便于区分「没点到」和「真没数据」）
  const reloadClicked = await clickWhenReady(page, '#btnReloadPending');
  await sleep(800);

  const dom = await page.evaluate(() => {
    const ul = document.getElementById('sessionTaskList');
    if (!ul) return null;
    return [...ul.querySelectorAll('.task-row')].map(li => {
      const rtag = li.querySelector('.msg-src-tag');        // 评审员反馈标签
      const utag = li.querySelector('.mrole.user');         // 用户原始提交标签「我」
      return {
        preview: (li.querySelector('.mpreview') ? li.querySelector('.mpreview').textContent : '').slice(0, 40),
        reviewerTag: rtag ? rtag.textContent : null,
        userTag: utag ? utag.textContent : null,
        status: li.querySelector('.mrole') ? li.querySelector('.mrole').textContent : '',
        marginLeft: li.style.marginLeft || '',
      };
    });
  });

  // 后端 JSON 证据
  let json = null;
  try {
    const sessions = await api('GET', '/workers/' + WID + '/sessions');
    const list = sessions.sessions || sessions.list || (Array.isArray(sessions) ? sessions : []);
    const sid = list.length ? (list[0].id || list[0].sessionId) : null;
    if (sid) {
      json = await api('GET', '/workers/' + WID + '/session-tasks?sessionId=' + encodeURIComponent(sid));
    }
  } catch (e) { json = { error: String(e.message || e) }; }

  const rows = dom || [];
  const hasUser = rows.some(r => r.userTag === '我');
  const hasReviewer = rows.some(r => r.reviewerTag && r.reviewerTag.indexOf('评审员') >= 0);
  const hasIndent = rows.some(r => r.marginLeft && parseInt(r.marginLeft, 10) > 0);

  const tasks = Array.isArray(json) ? json : [];
  const rootTask = tasks.find(t => t.source === 'user');
  const revTask = tasks.find(t => t.source === 'reviewer');
  const apiOk = !!rootTask && !!revTask && revTask.parentTaskId === rootTask.id;

  const out = {
    taskRowsEnough, totalDomRows: rows.length,
    pendingOpened, pendingVisible, reloadClicked,
    dom: rows,
    apiTasks: tasks.map(t => ({
      id: t.id, source: t.source, sourceName: t.sourceName,
      parentTaskId: t.parentTaskId, status: t.status,
      userText: (t.userText || '').slice(0, 36),
    })),
    jsErrors: errors,
  };

  console.log('\n=== 断言 ===');
  let bad = [];
  // A0 是 A1–A4 的前提：面板没展开的话后面几条断言全在验隐藏 DOM，等于没验。
  if (!rec('A0', '「待处理」面板已展开（后续断言作用在可见 DOM 上）',
    pendingOpened && pendingVisible,
    'opened=' + pendingOpened + ' visible=' + pendingVisible + ' reloadClicked=' + reloadClicked)) bad.push('A0');
  if (!rec('A1', '会话任务列表出现 ≥2 行（原始任务 + 评审反馈子任务）',
    taskRowsEnough && rows.length >= 2, '行数=' + rows.length)) bad.push('A1');
  if (!rec('A2', '用户原始任务标「我」', hasUser,
    'userTag 集合=' + JSON.stringify([...new Set(rows.map(r => r.userTag))]))) bad.push('A2');
  if (!rec('A3', '评审反馈子任务标「评审员 XXX」', hasReviewer,
    'reviewerTag 集合=' + JSON.stringify([...new Set(rows.map(r => r.reviewerTag))]))) bad.push('A3');
  if (!rec('A4', '子任务有层级缩进（marginLeft > 0）', hasIndent,
    'marginLeft 集合=' + JSON.stringify([...new Set(rows.map(r => r.marginLeft))]))) bad.push('A4');
  if (!rec('A5', '后端证据：source=user 根任务 + source=reviewer 子任务（parent 指向根）', apiOk,
    rootTask && revTask
      ? 'root=' + rootTask.id + ' reviewer=' + revTask.id + ' parent=' + revTask.parentTaskId
      : 'tasks=' + JSON.stringify(tasks.map(t => t.source)))) bad.push('A5');
  if (!rec('A6', '无 JS 错误', errors.length === 0, JSON.stringify(errors.slice(0, 3)))) bad.push('A6');

  console.log('\nTASKLIST_LABELS=' + JSON.stringify(out, null, 2));
  await shot(page, 'verify_tasklist_labels-1');
  await browser.close();

  if (bad.length) {
    console.log('\n=== 存在未通过: ' + bad.join(',') + ' ===');
    process.exit(1);
  }
  console.log('\n=== 全部通过（7/7）===');
  console.log('TASKLIST_LABELS_OK');
  process.exit(0);
})().catch(e => { console.error('VERIFY_ERR', e); process.exit(1); });
