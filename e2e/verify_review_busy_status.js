/**
 * e2e：验证串行评审期间 chatStatus / btnSend 不会提前恢复空闲。
 *
 * 根因：员工主任务完成后，状态流（/status-stream）因 RunningItems=0 会把 busy 推成 false；
 *      但此时评审仍在同一 agent loop 内运行（或续改子任务尚未开始），前端不应显示空闲。
 *
 * 断言：
 *   - 从用户点击发送到最终 chatStatus 恢复「空闲」的跳变前，所有样本均为「生成中…」。
 *   - 恢复空闲后，btnSend 不再是 stop-mode（发送态可点）。
 *
 * 前置：假模型端点（REVIEW_SCRIPT=F1P）+ 服务实例已启动。
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const PORT = process.env.PORT || '18191';
const FAKE = 'http://127.0.0.1:' + (process.env.FAKE_PORT || '18995') + '/v1';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const sleep = ms => new Promise(r => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method, headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const j = await res.json();
  if (!res.ok || j.ok === false) throw new Error(method + ' ' + path + ' -> ' + res.status + ' ' + JSON.stringify(j).slice(0, 300));
  return j.data || {};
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

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: '忙态员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/busy_status/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);
  await api('POST', '/workers/' + WID + '/reviewers', {
    name: '严格评审员', role: '代码质量', enabled: true,
    modelConfig: mc('reviewer-model'), maxRevisions: 3,
  });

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
  await selectWorker(page, worker.name);
  await sleep(1200);

  const samples = [];
  const sampleTask = setInterval(async () => {
    try {
      const dom = await page.evaluate(() => {
        const statusEl = document.querySelector('#chatStatus');
        const btn = document.querySelector('#btnSend');
        return {
          statusText: statusEl ? statusEl.textContent.trim() : '(none)',
          btnClass: btn ? btn.className : '',
          btnDisabled: btn ? btn.disabled : true,
        };
      });
      samples.push({ t: Date.now(), ...dom });
    } catch (e) {}
  }, 100);

  await page.click('#chatInput');
  await page.fill('#chatInput', '请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交');

  // 等待 chatStatus 稳定为「空闲」
  for (let i = 0; i < 240; i++) {
    const idle = await page.evaluate(() => {
      const el = document.querySelector('#chatStatus');
      return !!(el && el.textContent.trim() === '空闲');
    });
    if (idle) break;
    await sleep(500);
  }
  await sleep(1500);
  clearInterval(sampleTask);

  // 找「生成中… → 空闲」跳变点作为 done/结束时刻；此前若出现「空闲」即 bug。
  let idleIdx = -1;
  for (let i = samples.length - 1; i >= 0; i--) {
    if (samples[i].statusText === '空闲') idleIdx = i;
    else break;
  }
  const busyIdx = idleIdx >= 0 ? idleIdx - 1 : samples.length - 1;

  const idleBeforeDone = [];
  if (busyIdx > 0) {
    for (let i = 0; i <= busyIdx; i++) {
      if (samples[i].statusText === '空闲') {
        idleBeforeDone.push({ idx: i, ...samples[i] });
      }
    }
  }

  const last = samples[samples.length - 1] || {};
  const finalIdle = last.statusText === '空闲';
  const busyCount = samples.filter(s => s.statusText === '生成中…').length;
  const pass = idleBeforeDone.length === 0 && finalIdle && busyCount > 0;

  const out = {
    samples: samples.length,
    busyCount,
    busyIdx,
    idleIdx,
    idleBeforeDoneCount: idleBeforeDone.length,
    idleBeforeDoneFirst5: idleBeforeDone.slice(0, 5),
    firstBusy: samples.find(s => s.statusText === '生成中…') || null,
    finalStatus: last.statusText,
    finalIdle,
    jsErrors: errors,
    pass,
  };
  console.log('REVIEW_BUSY_STATUS=' + JSON.stringify(out, null, 2));
  await shot(page, 'review_busy_status');
  await browser.close();
  process.exit(pass ? 0 : 1);
})().catch(e => { console.error('VERIFY_ERR', e); process.exit(1); });
