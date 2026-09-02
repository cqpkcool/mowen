/**
 * e2e：员工切换 + 合并后入口收口（工作室已并入员工模块）。
 *
 * 【架构对齐】原用例测「#btnCreateReviewTeam → #modalStudios 建工作室」的创建流程，
 * 该 UI 已随工作室合并移除。改写后的价值点是两个真实回归风险：
 *   1. 切换员工时委员会面板必须**按新员工重新寻址**，不能残留上一个员工的评审员（数据串台）；
 *   2. 已删除的工作室入口不能复活（死 UI 守卫）。
 *
 * 断言：
 *   S1  工作室 tab / 工作室列表侧栏 / 创建评审团队按钮 均已不存在。
 *   S2  员工A-无团队：委员会面板为空态，且「+ 添加评审员」可见。
 *   S3  员工B-有团队（API 建 1 名评审员）：面板渲染出该评审员卡片。
 *   S4  切回员工A：面板不残留 B 的评审员（重新寻址正确，回到空态）。
 *   S5  遗留死标记均未复活（#modalStudios / #chatStudioName / .studio-only-head /
 *      .cm-edit-studio / .cm-del-studio / #stExecPickerChip）。
 *   S6  全程无 JS 错误。
 *
 * 前置：服务实例已启动，且已跑过 seed（需要「员工A-无团队」「员工B-有团队」）。
 * 用法：MERGE_PORT=18120 node e2e/merge_smoke.js
 */
const { chromium } = require('playwright');
const PORT = process.env.MERGE_PORT || '18110';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 6);
const REV_NAME = '冒烟委员' + RUNID;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const txt = await res.text();
  let json = null;
  try { json = JSON.parse(txt); } catch (e) { /* 非 JSON */ }
  if (!res.ok || (json && json.ok === false)) {
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + txt.slice(0, 200));
  }
  return json && json.data !== undefined ? json.data : json;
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

/** 等委员会列表里出现/消失某评审员名（手动刷新模型，需轮询）。 */
async function waitName(page, name, wantPresent, timeoutMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < (timeoutMs || 15000)) {
    const has = await page.evaluate((n) => {
      const list = document.querySelector('#rvList');
      return !!list && list.textContent.indexOf(n) >= 0;
    }, name);
    if (has === wantPresent) return true;
    await sleep(300);
  }
  return false;
}

async function selectWorker(page, name) {
  await page.click('#workerList .wx-item:has-text("' + name + '")');
  await sleep(900);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(600);
}

(async () => {
  const out = {};

  // ---------- 准备：给「员工B-有团队」建 1 名评审员（用例内自建自清） ----------
  const workers = await api('GET', '/workers');
  const wA = (workers || []).find((w) => w.name === '员工A-无团队');
  const wB = (workers || []).find((w) => w.name === '员工B-有团队');
  if (!wA || !wB) throw new Error('缺少种子员工：员工A-无团队 / 员工B-有团队');
  let createdRevId = null;
  const exist = await api('GET', '/workers/' + encodeURIComponent(wB.id) + '/reviewers');
  if ((exist || []).some((r) => r.name === REV_NAME)) {
    // 极不可能（名字带随机后缀），真遇到就直接用已有的
    createdRevId = exist.find((r) => r.name === REV_NAME).id;
  } else {
    const r = await api('POST', '/workers/' + encodeURIComponent(wB.id) + '/reviewers', {
      name: REV_NAME, role: '质量验收人', enabled: true,
      modelConfig: { provider: 'openai', model: 'e2e-reviewer', baseUrl: 'http://127.0.0.1:1/v1', apiKey: 'seed', temperature: 0.1, maxTokens: 1024 },
    });
    createdRevId = r && r.id;
  }
  out.seedReviewer = createdRevId;

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() !== 'error') return;
    const t = m.text();
    if (/Failed to load resource/i.test(t)) return; // 良性资源 404
    errors.push('CONSOLE: ' + t);
  });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  // ---------- S1 已移除的工作室入口 ----------
  out.removedEntries = await page.evaluate(() => ({
    studiosTab: !document.getElementById('tsStudiosBtn'),
    studioList: !document.getElementById('studioList'),
    btnCreateReviewTeam: !document.getElementById('btnCreateReviewTeam'),
  }));

  // ---------- S2 员工A-无团队：空态 ----------
  await selectWorker(page, '员工A-无团队');
  out.workerA = {
    addBtnVisible: await visible(page, '#btnReviewerAdd'),
    viewText: ((await text(page, '#committeeView')) || '').trim().slice(0, 80),
    hasReviewerB: await page.evaluate((n) => {
      const list = document.querySelector('#rvList');
      return !!list && list.textContent.indexOf(n) >= 0;
    }, REV_NAME),
  };
  out.workerA.isEmpty = /尚无评审员/.test(out.workerA.viewText);
  out.workerA.addBtnVisible = out.workerA.addBtnVisible;

  // ---------- S3 员工B-有团队：能看到自己的评审员 ----------
  await selectWorker(page, '员工B-有团队');
  out.workerB = {
    reviewerShown: await waitName(page, REV_NAME, true),
    viewText: ((await text(page, '#committeeView')) || '').trim().slice(0, 120),
  };

  // ---------- S4 切回员工A：不残留 B 的评审员（重新寻址） ----------
  await selectWorker(page, '员工A-无团队');
  out.backToA = {
    reviewerGone: await waitName(page, REV_NAME, false),
    viewText: ((await text(page, '#committeeView')) || '').trim().slice(0, 80),
  };
  out.backToA.isEmpty = /尚无评审员/.test(out.backToA.viewText);

  // ---------- S5 死 UI 守卫 ----------
  out.deadUi = await page.evaluate(() => ({
    modalStudiosGone: !document.getElementById('modalStudios'),
    chatStudioNameGone: !document.getElementById('chatStudioName'),
    studioOnlyHeadGone: document.querySelectorAll('.studio-only-head').length === 0,
    cmEditStudioGone: document.querySelectorAll('.cm-edit-studio').length === 0,
    cmDelStudioGone: document.querySelectorAll('.cm-del-studio').length === 0,
    execChipGone: !document.getElementById('stExecPickerChip'),
  }));

  await page.screenshot({ path: 'D:/dev/gencode/workspace/agent/grok/mowen-go-v/merge-smoke.png' }).catch(() => {});
  out.jsErrors = errors;
  console.log('MERGE_RESULT=' + JSON.stringify(out, null, 2));
  await browser.close();

  // 清理：删掉本用例建的评审员，避免污染后续用例（suite 第 6 步会 re-seed B）
  if (createdRevId) {
    try { await api('DELETE', '/workers/' + encodeURIComponent(wB.id) + '/reviewers/' + encodeURIComponent(createdRevId)); }
    catch (e) { /* 清理失败不阻断结果 */ }
  }

  const ok = out.removedEntries.studiosTab && out.removedEntries.studioList && out.removedEntries.btnCreateReviewTeam
    && out.workerA.isEmpty && out.workerA.addBtnVisible === true && out.workerA.hasReviewerB === false
    && out.workerB.reviewerShown === true
    && out.backToA.reviewerGone === true && out.backToA.isEmpty
    && out.deadUi.modalStudiosGone && out.deadUi.chatStudioNameGone && out.deadUi.studioOnlyHeadGone
    && out.deadUi.cmEditStudioGone && out.deadUi.cmDelStudioGone && out.deadUi.execChipGone
    && errors.length === 0;
  console.log(ok ? 'MERGE_SMOKE_OK' : 'MERGE_SMOKE_FAIL');
  process.exit(ok ? 0 : 2);
})().catch((e) => { console.error('MERGE_SMOKE_ERR', e); process.exit(1); });
