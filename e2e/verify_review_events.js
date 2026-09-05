/**
 * e2e：P0-1 评审生命周期事件化 —— 评审阶段级可见。
 *
 * 行为约定（需求：审查过程不渲染到前端，仅渲染「正在审查」；审查完只有提出改进意见才提交给 worker，
 * 不输出没有实质意义的通过/不通过结论）：
 *   - 评审真正开始前（评审员 LLM 调用阻塞前）下发 review_start → 聊天区渲染「🔍 正在审查…」气泡；
 *   - 评审员恒 PASS → 周期 approved → review_start 气泡被 review_done 收掉（聊天区不再残留任何评审气泡）；
 *   - 聊天区绝不出现「通过 / 未通过」这类无信息量结论（有改进意见时也只作为评审员消息出现）。
 *
 * 断言（真机 + 浏览器渲染）：
 *   E1  审查期间聊天区出现过「正在审查」评审气泡（review_start 已下发并渲染）。
 *   E2  评审结束后聊天区无残留评审气泡（review_done 已把「正在审查」收掉）。
 *   E3  聊天区不含「通过 / 未通过」之类无信息量结论文本。
 *   E4  评审结论与委员会面板 cycle.status 一致（PASS 场景期望 approved）。
 *
 * 前置：假模型端点 + 服务实例已启动（见 run_review_events.sh）。
 * 用法：PORT=18174 FAKE=http://127.0.0.1:18995 node e2e/verify_review_events.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18174';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18995';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '评审事件标记' + RUNID.toUpperCase();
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

// 取聊天区评审气泡文本（.tmsg.review）。
async function reviewBubbles(page) {
  return page.evaluate(() =>
    [...document.querySelectorAll('.tmsg.review')].map((e) => String(e.textContent || '').trim()));
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: '评审事件员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_events/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // 评审员恒 PASS（脚本 P）→ 周期 approved，聊天区不应出现任何「通过/未通过」结论气泡。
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

  // 注入 MutationObserver：只要聊天区曾出现过 .tmsg.review 节点（哪怕又被移除），就记下标志。
  // 评审是同步串行步骤，review_start 气泡可能在两轮轮询之间一闪而过，靠轮询采样会漏；
  // 用 DOM 突变观察器捕获「曾经出现」，最可靠证明 review_start 已触发（需求：开始审查时渲染正在审查）。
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
  console.log('已提交：', MARKER);

  // 轮询直到周期进入终态（approved / exhausted / errored），再校验最终态。
  let cycleStatus = null;
  for (let i = 0; i < 150; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
    } catch (e) { /* 未就绪 */ }
    if (cycleStatus === 'approved' || cycleStatus === 'exhausted' || cycleStatus === 'errored') break;
    await sleep(800);
  }
  // 终态后稍等，确保 review_done 已把「正在审查」气泡收掉。
  await sleep(1500);
  console.log('cycle =', cycleStatus);

  const sawReview = await page.evaluate(() => !!window.__sawReview);
  const finalBubbles = await reviewBubbles(page);
  const finalText = finalBubbles.join(' | ');
  const hasVerdict = /通过|未通过|审查完成|评审结束/.test(finalText);

  rec('E1', '审查期间聊天区出现「正在审查」评审气泡（review_start 已渲染）', sawReview,
    sawReview ? 'MutationObserver 捕获到 .tmsg.review 节点出现' : '从未出现评审阶段气泡');
  rec('E2', '评审结束后聊天区无残留评审气泡（review_done 已收掉「正在审查」）', finalBubbles.length === 0,
    '残留评审气泡=' + JSON.stringify(finalBubbles));
  rec('E3', '聊天区不含「通过/未通过」之类无信息量结论文本', !hasVerdict,
    'finalText=' + JSON.stringify(finalText));
  const consistent = cycleStatus === 'approved';
  rec('E4', '评审结论与委员会面板 cycle.status 一致（PASS 场景期望 approved）', consistent,
    'cycle=' + cycleStatus);

  await shot(page, 'review_events');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_EVENTS_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_EVENTS_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
