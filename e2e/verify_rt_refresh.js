/**
 * e2e：修复「dispatch failed for event=event: scheduleRtRefresh is not defined」。
 *
 * 背景：roundSep（app.js）调用 scheduleRtRefresh() 刷新右侧逐轮追踪面板，但该函数
 * 定义在历史重构中被误删，导致每个 round 帧都在控制台抛 ReferenceError（用户截图）。
 * 修复：恢复 scheduleRtRefresh（防抖 + modal 打开时 loadRoundTraces）。
 *
 * 验证方式：Playwright 拦截前端自身的 POST /chat/stream SSE 响应，注入合成帧
 * （delta → round → delta → done），完全走前端真实的
 * handleFrame -> dispatch('event') -> onEventFrame -> roundSep -> scheduleRtRefresh 链路。
 *
 * 断言：
 *   R1  控制台无 "scheduleRtRefresh is not defined"。
 *   R2  聊天区渲染出 .round-sep（证明 roundSep 路径真实执行）。
 *   R3  防抖定时器窗口（1s）过后仍无任何脚本错误。
 */
const { chromium } = require('playwright');
const { markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18175';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let failed = false;
function rec(id, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + (detail ? '\n          → ' + detail : ''));
  if (!ok) { failed = true; markFailure(); }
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
  try { json = JSON.parse(text); } catch (e) {}
  if (!res.ok || (json && json.ok === false)) {
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + text.slice(0, 300));
  }
  return json && json.data !== undefined ? json.data : json;
}

(async () => {
  const worker = await api('POST', '/workers', {
    name: 'RT刷新员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: process.env.WSDIR || 'D:/tmp/rt_refresh/ws',
    systemPrompt: '你是一名开发员工。',
    modelConfig: {
      provider: 'openai', model: 'worker-model',
      baseUrl: 'http://127.0.0.1:1/v1', apiKey: 'sk-fake',
      temperature: 0.1, maxTokens: 512, timeoutMs: 5000, sseIdleMs: 5000, maxRetries: 0,
    },
  });
  console.log('worker =', worker.id);

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() === 'error') {
      const t = m.text();
      if (!/Failed to load resource/i.test(t)) errors.push(t);
    }
  });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  // MutationObserver：round-sep 插入后可能被后续 loadHistory 重渲染清掉（既有产品行为），
  // 用 Observer 计数抓住「插入过」这一事实，避免用最终 DOM 误判。
  await page.addInitScript(() => {
    window.__rtSeen = 0;
    const mo = new MutationObserver((muts) => {
      for (const m of muts) for (const n of m.addedNodes) {
        if (n.nodeType === 1) {
          const seps = (n.classList && n.classList.contains('round-sep')) ? 1
            : (n.querySelectorAll ? n.querySelectorAll('.round-sep').length : 0);
          if (seps) window.__rtSeen += seps;
        }
      }
    });
    document.addEventListener('DOMContentLoaded', () => {
      const b = document.getElementById('chatBody');
      if (b) mo.observe(b, { childList: true, subtree: true });
    });
  });

  // 拦截前端的 SSE 消费连接（openTail，带 Accept: text/event-stream），注入合成帧
  // （结构与真实服务端一致：外层 event 恒为 event，真实类型在 data.event）。
  // producer 的 POST /chat/stream（api() 辅助，期望 JSON）必须放行到真实服务端。
  // 必须在 goto 之前注册：选中员工时会建立真实 idle 消费连接，若不拦截，
  // 发送时 ensureTail 会复用该连接、不再发新请求，合成帧就永远送不进去。
  await page.route('**/chat/stream', async (route) => {
    const accept = (route.request().headers()['accept'] || '');
    if (accept.indexOf('text/event-stream') < 0) return route.fallback();
    const frames = [
      'event: event\ndata: {"event":"delta","text":"第一轮输出。"}',
      'event: event\ndata: {"event":"round","round":2,"max":8}',
      'event: event\ndata: {"event":"delta","text":"第二轮输出。"}',
      'event: event\ndata: {"event":"done"}',
    ];
    const body = frames.join('\n\n') + '\n\n';
    await route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' },
      body,
    });
  });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  let picked = false;
  for (let i = 0; i < 40 && !picked; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) {
      const t = await it.textContent();
      if (t && t.includes(worker.name)) { await it.click(); picked = true; break; }
    }
    if (!picked) await sleep(250);
  }
  rec('R0-select-worker', picked);
  await sleep(1000);

  await page.fill('#chatInput', 'RT标记' + RUNID + ' 触发两轮');
  await page.click('#btnSend');

  // 等 round 帧被消费（roundSep 执行 -> MutationObserver 计数）
  let rtSeen = 0;
  for (let i = 0; i < 30; i++) {
    rtSeen = await page.evaluate(() => window.__rtSeen || 0);
    if (rtSeen > 0) break;
    await sleep(400);
  }
  rec('R2-round-sep-rendered', rtSeen > 0, 'round 帧到达且 roundSep 执行（round-sep 插入 ' + rtSeen + ' 次；修复前此路径必抛 scheduleRtRefresh ReferenceError）');

  // 防抖定时器窗口后检查错误
  await sleep(1500);
  const rtErrs = errors.filter((t) => /scheduleRtRefresh/i.test(t));
  rec('R1-no-rt-refresh-error', rtErrs.length === 0, rtErrs.join(' | ').slice(0, 300));
  rec('R3-no-script-errors', errors.length === 0, errors.join(' | ').slice(0, 500));

  await browser.close();
  process.exit(failed ? 1 : 0);
})().catch((e) => { console.error('FATAL:', e.message); markFailure(); process.exit(1); });
