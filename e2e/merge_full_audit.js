/**
 * e2e：工作室合并进员工模块后的全流程审计（干净实例）。
 *
 * 目的：不是验证「能不能用」，而是审计「合并后哪些入口/表现不对」，输出证据供逐项修复。
 *
 * 【架构对齐】原流程第 2 步是「UI 创建工作室」（#btnCreateReviewTeam → #modalStudios），
 * 第 3 步切「reviewers / history / records」三个 tab —— 这两块 UI 均已移除：
 *   · 评审员直接挂员工，创建入口是 #btnReviewerAdd / #modalReviewerAdd；
 *   · 委员会面板只剩「委员」列表，「诊断记录 / 历史」tab 已删，审批记录挂在委员卡片下（.rv-records）。
 * 故改为：API 建评审员 → UI 核对委员卡片 → 发消息跑评审闭环 → 审批记录出现 → 清空评审员。
 *
 * 关键输出（suite 用 grep '"backToEmpty": true' 判定）：清空评审员后委员会回到空态。
 *
 * 前置：服务实例（PORT）+ 可控假模型端点（FAKE_PORT，需带 REVIEW_SCRIPT_audit-reviewer=F1P）。
 * 用法：PORT=18120 FAKE_PORT=18998 node e2e/merge_full_audit.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const PORT = process.env.PORT || '18902';
const FAKE = 'http://127.0.0.1:' + (process.env.FAKE_PORT || '18998') + '/v1';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const txt = await res.text();
  let j = null;
  try { j = JSON.parse(txt); } catch (e) { /* 非 JSON */ }
  if (!res.ok || (j && j.ok === false)) {
    throw new Error(method + ' ' + path + ' → ' + res.status + ' ' + txt.slice(0, 300));
  }
  return j && j.data !== undefined ? j.data : {};
}

async function visible(page, sel) {
  return page.evaluate((s) => {
    const el = document.querySelector(s);
    return el ? (getComputedStyle(el).display !== 'none' && el.offsetWidth > 0) : false;
  }, sel);
}
async function text(page, sel) {
  return page.evaluate((s) => { const el = document.querySelector(s); return el ? el.textContent : null; }, sel);
}
async function clickWhenReady(page, sel, tries) {
  for (let i = 0; i < (tries || 60); i++) {
    const ok = await page.evaluate((s) => {
      const el = document.querySelector(s);
      if (el && el.offsetParent !== null) { el.click(); return true; }
      return false;
    }, sel);
    if (ok) return true;
    await sleep(120);
  }
  return false;
}
/**
 * 确保委员会 dock 段处于展开态。
 * 【坑】发消息 / 评审闭环结束后 dock 可能被重渲染而回到折叠态，此时 #committeeView 内的
 * 按钮（刷新 / 清空）offsetParent 为 null，page.click 会失败并被 .catch 静默吞掉，
 * 表现为「数据接口有跑次、面板却显示暂无审批记录」。故每次操作面板前显式确保展开。
 */
async function ensureCommitteeOpen(page) {
  const open = await page.evaluate(() => {
    const sec = document.querySelector('.dock-acc-section[data-acc="committee"]');
    const view = document.querySelector('#committeeView');
    if (!view) return false;
    const visible = view.offsetWidth > 0;
    const collapsed = sec ? sec.classList.contains('collapsed') : false;
    return visible && !collapsed;
  });
  if (!open) {
    await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
    await sleep(700);
  }
  return page.evaluate(() => {
    const view = document.querySelector('#committeeView');
    return !!view && view.offsetWidth > 0;
  });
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
  // ---------- 0. 建一名员工（指向可控假模型） ----------
  const MC = { provider: 'openai', model: 'audit-worker', baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048 };
  const MC_REV = { provider: 'openai', model: 'audit-reviewer', baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048 };
  const worker = await api('POST', '/workers', {
    name: '审计员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/merge_audit/ws', modelConfig: MC,
  });
  const WID = worker.id;
  console.log('worker =', WID);

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() !== 'error') return;
    const t = m.text();
    if (/Failed to load resource/i.test(t)) return;
    errors.push('CONSOLE: ' + t);
  });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  const out = {};
  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  // ---------- 1. 选员工 → 委员会面板空态 ----------
  out.workerSelected = await selectWorker(page, worker.name);
  await sleep(1200);
  // 已移除的工作室入口
  out.studiosTabGone = await page.evaluate(() => !document.getElementById('tsStudiosBtn'));
  out.sidebarStudioListGone = await page.evaluate(() => !document.getElementById('studioList'));
  out.createTeamBtnGone = await page.evaluate(() => !document.getElementById('btnCreateReviewTeam'));

  out.committeeOpened = await ensureCommitteeOpen(page);
  out.committeePaneVisible = await visible(page, '#committeeView');
  out.emptyText = ((await text(page, '#committeeView')) || '').trim().slice(0, 80);
  out.isEmpty = /尚无评审员/.test(out.emptyText);
  out.addReviewerBtn = await visible(page, '#btnReviewerAdd');
  out.autoReviewerBtn = await visible(page, '#btnReviewerAuto');

  // ---------- 2. API 建 2 名评审员（保证评审闭环能跑） ----------
  const base = API + '/workers/' + encodeURIComponent(WID) + '/reviewers';
  out.reviewers = [];
  for (const [nm, role] of [['性能官', '性能评审'], ['安全官', '安全评审']]) {
    const r = await fetch(base, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: nm, role, enabled: true, modelConfig: MC_REV, maxRevisions: 2 }),
    });
    const jj = await r.json();
    out.reviewers.push({ name: nm, ok: !!(jj && jj.ok !== false), status: r.status });
  }
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1000);
  await ensureCommitteeOpen(page);
  await sleep(500);
  out.reviewerCards = await page.evaluate(() => [...document.querySelectorAll('#rvList .msg-item[data-rid]')]
    .map((li) => {
      const d = li.querySelector('.tdesc');
      return d ? d.textContent.trim() : null;
    }));

  // ---------- 3. 发消息 → 评审闭环 ----------
  const USER_TEXT = '请写一个 demo.py，实现 sum_even(nums)';
  await page.click('#chatInput');
  await page.fill('#chatInput', USER_TEXT);
  await page.click('#btnSend');

  // 等评审周期收口（approved / exhausted / errored）
  let cycleStatus = null;
  for (let i = 0; i < 180; i++) {
    try {
      const v = await api('GET', '/workers/' + encodeURIComponent(WID) + '/committee');
      const c = v && v.cycle;
      if (c && ['approved', 'exhausted', 'errored'].indexOf(c.status) >= 0) { cycleStatus = c.status; out.cycleRound = c.round; break; }
    } catch (e) { /* 未就绪 */ }
    await sleep(1000);
  }
  out.cycleStatus = cycleStatus;

  await sleep(1500);
  out.chatState = await page.evaluate(() => {
    const msgs = [...document.querySelectorAll('#chatBody .tmsg')];
    return {
      total: msgs.length,
      order: msgs.map((m) => (m.classList.contains('user')
        ? (m.classList.contains('reviewer-msg') ? 'REVIEWER' : 'user')
        : (m.classList.contains('assistant') ? 'assistant' : m.className))),
    };
  });
  // 刷新委员会面板 → 审批记录应挂在委员卡片下
  out.committeeReopened = await ensureCommitteeOpen(page);
  out.refreshClicked = await clickWhenReady(page, '#btnReviewerRefresh');
  await sleep(1500);
  out.records = await page.evaluate(() => {
    const boxes = [...document.querySelectorAll('#rvList .rv-records')];
    return {
      boxes: boxes.length,
      items: document.querySelectorAll('#rvList .rv-run-item[data-run]').length,
      sample: boxes.length ? boxes[0].textContent.replace(/\s+/g, ' ').slice(0, 120) : null,
    };
  });

  // ---------- 4. 清空评审员 → 回空态 ----------
  await ensureCommitteeOpen(page);
  out.clearClicked = await clickWhenReady(page, '#btnReviewerClear');
  await sleep(700);
  out.confirmVisible = await visible(page, '#cmConfirm');
  out.confirmOkClicked = await clickWhenReady(page, '#cmConfirmOk');
  let back = false;
  for (let i = 0; i < 50; i++) {
    const t = ((await text(page, '#committeeView')) || '');
    if (/尚无评审员/.test(t)) { back = true; break; }
    await sleep(250);
  }
  out.backToEmpty = back;

  out.jsErrors = errors;
  console.log('MERGE_AUDIT=' + JSON.stringify(out, null, 2));
  await shot(page, 'audit', { fullPage: false });
  await browser.close();
  process.exit(0);
})().catch((e) => { console.error('AUDIT_ERR', e); process.exit(1); });
