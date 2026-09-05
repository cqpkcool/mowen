/**
 * e2e：chatStatus 细粒度（空闲 / 生成中… / 审核中…）真机验证。
 *
 * 驱动一个真实评审闭环（worker + reviewer 均指向假模型端点），用页面内高频记录器
 * 捕获 #chatStatus 的每一次文案/类名变化，断言完整状态轨迹：
 *   - 出现过「生成中…」（worker 自身产出）
 *   - 出现过「审核中…」（评审跑次活跃期）
 *   - 终态回到「空闲」
 * 评审员用 F1P（首轮 FAIL→续改→再 PASS），制造两轮评审窗口，最大化捕获「审核中…」的机会。
 *
 * 前置：假模型端点 + 服务实例已启动（见调用方 shell）。
 * 用法：PORT=18524 FAKE=http://127.0.0.1:18996 node e2e/verify_chatstatus_review_cycle.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18524';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18996';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = 'chatStatus标记' + RUNID.toUpperCase();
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
    name: 'chatStatus员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/chatstatus_cycle/ws',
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

  // 页面内高频记录器：捕获 #chatStatus 的每一次文案/类名变化（含极短窗口）。
  await page.addInitScript(() => {
    window.__statusLog = [];
    let last = '__init__';
    const sample = () => {
      const e = document.getElementById('chatStatus');
      if (!e) return;
      const s = e.textContent.trim() + '|' + e.className;
      if (s !== last) { last = s; window.__statusLog.push([Date.now(), s]); }
    };
    const el0 = document.getElementById('chatStatus');
    const ob = new MutationObserver(sample);
    if (el0) ob.observe(el0, { attributes: true, childList: true, characterData: true, subtree: true });
    setInterval(sample, 40);
  });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await selectWorker(page, worker.name);
  await sleep(1200);

  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 轮询直到周期进入终态。
  let cycleStatus = null;
  for (let i = 0; i < 200; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
    } catch (e) { /* 未就绪 */ }
    if (cycleStatus === 'approved' || cycleStatus === 'exhausted' || cycleStatus === 'errored') break;
    await sleep(700);
  }
  await sleep(1500);
  console.log('cycle =', cycleStatus);

  const log = await page.evaluate(() => window.__statusLog || []);
  const seen = new Set(log.map((x) => x[1]));
  const seenText = new Set([...seen].map((s) => s.split('|')[0]));
  console.log('STATUS TRAJECTORY:');
  for (const row of log) console.log('   ', new Date(row[0]).toISOString().substr(11, 12), row[1]);

  rec('S1', '出现过「生成中…」（worker 自身产出期）', seenText.has('生成中…'),
    'seen=' + JSON.stringify([...seenText]));
  rec('S2', '出现过「审核中…」（评审跑次活跃期）', seenText.has('审核中…'),
    'seen=' + JSON.stringify([...seenText]));
  rec('S3', '终态回到「空闲」', seenText.has('空闲') && cycleStatus === 'approved',
    'last=' + (log.length ? log[log.length - 1][1] : 'none') + ' cycle=' + cycleStatus);

  require('fs').mkdirSync('D:/tmp/chatstatus_cycle', { recursive: true });
  await shot(page, 'chatstatus_cycle');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'CHATSTATUS_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'CHATSTATUS_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
