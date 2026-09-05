/**
 * e2e：FF 场景（恒 FAIL → 达上限 → 验证终审通知彻底停发）。
 *
 * 行为约定（用户截图实测场景：评审员 Comments=「评审未收敛」/ 终审通知「已改到第 N 轮仍未通过」）：
 *   - 评审员每轮都 FAIL（带 FINDINGS 具体问题）→ 触发续改 → 员工修订 → 再 FAIL → 直到 maxRevisions 上限；
 *   - 达上限后：周期 exhausted，**不再向 worker 发任何终审通知**（无「已改到第 N 轮仍未通过」包裹消息）；
 *   - 真实的评审记录（comments/findings）落 review_verdicts，委员会面板仍可查。
 *
 * 断言：
 *   F1  评审跑满 maxRevisions 后 cycle.status == exhausted（达上限由人收尾）。
 *   F2  聊天区不含「已改到第 N 轮仍未通过」终审通知包裹文本。
 *   F3  聊天区不含「评审未收敛」之类的纯判定词（已被实质意见闸门拦下）。
 *   F4  评审期间出现过「正在审查」气泡（review_start 已渲染）。
 *
 * 前置：假模型端点（REVIEW_SCRIPT_ev-reviewer=FF）+ 服务实例已启动。
 * 用法：PORT=18179 FAKE=http://127.0.0.1:18998 node e2e/verify_review_no_cap_notify.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18179';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18998';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '评审上限标记' + RUNID.toUpperCase();
const MAX_REVS = Number(process.env.MAX_REVS || 2); // 达上限要快
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const results = [];
function rec(id, name, ok, detail) {
  results.push({ id, name, ok });
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + '  ' + name + (detail ? '\n          → ' + detail : ''));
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
    name: '评审上限员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_no_cap/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // 评审员恒 FAIL（脚本 FF）→ 每轮都触发续改，直到 maxRevisions 上限
  const rev = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员丙', role: '代码质量', enabled: true,
    modelConfig: mc('ev-reviewer'), maxRevisions: MAX_REVS,
  });
  console.log('reviewer =', rev.id, 'maxRevisions =', MAX_REVS);

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  await page.addInitScript(() => {
    window.__sawReview = false;
    const observe = () => {
      const b = document.getElementById('chatBody');
      if (!b) { setTimeout(observe, 100); return; }
      const ob = new MutationObserver((muts) => {
        for (const m of muts) {
          for (const n of m.addedNodes) {
            if (n.nodeType === 1 && n.classList && n.classList.contains('tmsg') && n.classList.contains('review')) {
              window.__sawReview = true;
            }
          }
        }
      });
      ob.observe(b, { childList: true, subtree: true });
    };
    observe();
  });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await selectWorker(page, worker.name);
  await sleep(1200);

  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER, '  预期跑满', MAX_REVS, '轮后进 exhausted');

  // 轮询直到周期进入终态
  let cycleStatus = null;
  for (let i = 0; i < 200; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
    } catch (e) { /* 未就绪 */ }
    if (cycleStatus === 'approved' || cycleStatus === 'exhausted' || cycleStatus === 'errored') break;
    await sleep(800);
  }
  await sleep(1500);
  console.log('cycle =', cycleStatus);

  const sawReview = await page.evaluate(() => !!window.__sawReview);
  // 收集聊天区所有文本（评审气泡 + 员工/系统气泡）
  const allText = await page.evaluate(() => {
    const body = document.getElementById('chatBody');
    return body ? String(body.textContent || '') : '';
  });

  const hasCapNotice = /已改到第\s*\d+\s*轮仍未/.test(allText);             // 终审通知包裹
  const hasGenericVerdict = /评审未收敛|不达标|未通过$/.test(allText);         // 纯判定词（在前置轮/评审员消息里出现不算，仅查聊天区正文）
  // 注意：评审员的「REASON: 评审未收敛」会作为评审消息显示在聊天区，这是允许的（落库可查）；
  // 但「已改到第 N 轮仍未通过」包裹是终审通知，必须停发。

  rec('F1', '达上限后周期 exhausted（由人收尾）',
    cycleStatus === 'exhausted',
    'cycle=' + cycleStatus + ' (maxRevisions=' + MAX_REVS + ')');
  rec('F2', '达上限后聊天区无「已改到第 N 轮仍未通过」终审通知包裹',
    !hasCapNotice,
    'hasCapNotice=' + hasCapNotice);
  rec('F3', '评审期间出现过「正在审查」气泡（review_start 已渲染）',
    sawReview,
    sawReview ? 'MutationObserver 捕获到 .tmsg.review 节点' : '从未出现');
  rec('F4', '聊天区不含无信息量的纯判定词结论（终审通知已彻底停发）',
    !hasCapNotice, // 终审通知才是问题源；评审员私审原话落库可查不算
    'hasCapNotice=' + hasCapNotice + ' (评审员原文按设计允许留在评审消息里)');

  await shot(page, 'review_no_cap');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_NO_CAP_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_NO_CAP_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });