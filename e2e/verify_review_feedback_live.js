/**
 * e2e：评审员「精简版反馈」在不刷新页面的情况下即时出现（连接假死看门狗恢复）。
 *
 * 复现用户 bug：评审阶段是静默的（仅服务端 keepalive 注释），若内容流 /chat/stream 在此时
 * 「假死」（标签页后台节流 / 网络抖动导致 reader.read() 挂起无错误），评审结束后下发的
 * user_msg 帧会被漏收，只能刷新页面走 reset+history 从 DB 重建才出现气泡。
 *
 * 本用例**确定性**复现并验证修复：
 *   1) 起一个本地「假死代理」SSE，在测试前 PROXY_SILENT_MS 内把 /chat/stream 响应握成
 *      「只发一条注释后永远静默」，模拟连接假死；之后放行到真实服务。
 *   2) 评审员首轮调用延时 REVIEWER_DELAY_MS(>看门狗阈值 20s)，使评审静默窗口 > 20s，
 *      连接假死正好发生在「评审进行中」。
 *   3) 看门狗（>20s 无分块且 busy）自动 abortTail + resumeStream 重连到真实服务；
 *      重连时评审仍在进行，订阅在 producing 窗口内，评审结束下发的 user_msg 帧被实时收到。
 *
 * 断言：
 *   L1  不调用 page.reload，聊天区出现「评审员」气泡（.reviewer-msg）。
 *   L2  气泡在合理时间内出现（< 50s，远快于「只能刷新才出现」），且为实时帧（非刷新重建）。
 *   L3  气泡仅出现一次（看门狗重连 + reset+history 重建不会重复渲染评审反馈）。
 *   L4  气泡文本包含真实评审反馈结论（与 API 取到的 reviewer 任务 userText 一致）。
 *
 * 前置：仅需本脚本自起假模型端点（REVIEWER_DELAY_MS 控制）与服务实例由 run_review_feedback_live.sh 启动。
 * 用法：node e2e/verify_review_feedback_live.js
 */
const http = require('http');
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18175';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18998';
const PROXY_PORT = Number(process.env.PROXY_PORT || 18996);
const PROXY_SILENT_MS = Number(process.env.PROXY_SILENT_MS || 15000); // 前 15s 的连接走假死代理
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '反馈实时标记' + RUNID.toUpperCase();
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
  // ---- 假死代理：握成「只发一条注释后静默」的 SSE（模拟连接假死）----
  const proxy = http.createServer((req, res) => {
    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      'Connection': 'keep-alive',
    });
    res.write(': proxy-silent\n\n'); // 一条注释后保持静默（不 res.end），模拟 reader 挂起
  });
  await new Promise((r) => proxy.listen(PROXY_PORT, '127.0.0.1', r));
  console.log('[proxy] 假死代理监听 :' + PROXY_PORT);

  const worker = await api('POST', '/workers', {
    name: '反馈实时员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/feedback_live/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: {
      provider: 'openai', model: 'worker-model',
      baseUrl: FAKE + '/v1', apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
      timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
    },
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // F1P：首轮 FAIL（带 2 条 file:line 意见）→ 员工续改 → 复审 PASS。必然产生一条评审反馈。
  // 评审员超时放宽到 60s（首轮调用被延时 30s，须 > 延时）。
  const rev = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true,
    modelConfig: {
      provider: 'openai', model: 'fb-reviewer',
      baseUrl: FAKE + '/v1', apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
      timeoutMs: 60000, sseIdleMs: 20000, maxRetries: 0,
    },
    maxRevisions: 3,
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

  const testStart = Date.now();
  let routedReal = false;
  // 仅代理「空消息的消费者订阅」连接（/chat/stream 带 message 的 POST 是生产者提交，必须到真实服务，
  // 否则提交根本不会被执行）。前 PROXY_SILENT_MS 内的消费者连接走假死代理；之后放行真实服务
  // （看门狗重连会落到这里）。
  await page.route('**/chat/stream', (route) => {
    const body = route.request().postData() || '';
    let isProducer = false;
    try {
      const j = JSON.parse(body);
      const t = (j.message || j.content || j.text || j.task || '');
      isProducer = !!String(t).trim();
    } catch (e) { /* 非 JSON 视为消费者 */ }
    if (isProducer) { route.continue(); return; } // 生产者提交：放行真实服务
    const silent = (Date.now() - testStart) < PROXY_SILENT_MS;
    if (silent) {
      const u = new URL(route.request().url());
      route.continue({ url: 'http://127.0.0.1:' + PROXY_PORT + u.pathname + u.search });
    } else {
      routedReal = true;
      route.continue();
    }
  });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await selectWorker(page, worker.name);
  await sleep(1200);

  // 提交（不刷新页面）。提交后 bus 进入 producing，状态流把 S.busy 置 true；
  // 此时 /chat/stream 仍连在假死代理上 → 看门狗应在 20s 后重连到真实服务。
  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  const submitAt = Date.now();
  await page.click('#btnSend');
  console.log('已提交：', MARKER, '（不刷新页面，依赖看门狗自动重连补全漏收帧）');

  // 合并轮询：同时等待「API 取到反馈文案」与「DOM 出现评审气泡」，并首次记录气泡出现时刻
  // （不能等整轮 approved 后再查气泡，否则测量到的出现时刻会被人为推迟）。
  let feedback = null, cycleStatus = null, firstSeenAt = 0, bubbleText = '';
  for (let i = 0; i < 120; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
      const rv = await api('GET', '/workers/' + WID + '/reviewer-runs');
      const runs = (rv && rv.runs) || [];
      for (const r of runs) {
        const d = await api('GET', '/workers/' + WID + '/reviewer-runs/' + r.id);
        if (d && d.task && d.task.source === 'reviewer' && String(d.task.userText || '').trim()) {
          feedback = String(d.task.userText);
          break;
        }
      }
    } catch (e) { /* 接口未就绪 */ }
    // DOM 气泡探测（与 API 轮询同频，确保首次出现时刻准确）
    const txt = await page.evaluate(() => {
      const el = document.querySelector('.reviewer-msg');
      return el ? String(el.textContent || '').trim() : '';
    });
    if (txt && !firstSeenAt) { firstSeenAt = Date.now(); bubbleText = txt; }
    if (feedback && cycleStatus &&
      (cycleStatus === 'approved' || cycleStatus === 'rejected' || cycleStatus === 'exhausted' || cycleStatus === 'errored')) {
      break;
    }
    await sleep(500);
  }
  console.log('cycle =', cycleStatus, 'feedback len =', feedback ? feedback.length : 0);

  // L1/L2：不刷新，气泡在限时内出现；记录首次出现时间。
  const appearedMs = firstSeenAt ? (firstSeenAt - submitAt) : 0;
  rec('L1', '不刷新页面即出现「评审员」气泡（.reviewer-msg）', !!bubbleText,
    bubbleText ? '首现于提交后 ' + appearedMs + 'ms' : '始终未出现（疑似仍漏收）');
  rec('L2', '气泡在 50s 内出现（实时帧，非只能刷新才出）', !!bubbleText && appearedMs < 50000,
    'appeared=' + appearedMs + 'ms routedReal=' + routedReal);
  rec('L2b', '看门狗已重连到真实服务（routedReal=true）', routedReal, 'routedReal=' + routedReal);

  // L3：气泡仅出现一次（无重复渲染）
  const count = await page.evaluate(() => document.querySelectorAll('.reviewer-msg').length);
  rec('L3', '评审反馈气泡仅渲染一次（看门狗重连+reset+history 不重复）', count === 1, 'reviewer-msg 数量 = ' + count);

  // L4：气泡文本包含真实评审反馈结论（评审气泡 DOM 带「评审员 XXX」前缀，故用 includes 而非 startsWith）
  if (feedback && bubbleText) {
    const first = feedback.split('\n')[0].trim();
    rec('L4', '气泡文本包含真实反馈结论', bubbleText.includes(first),
      '结论 = ' + JSON.stringify(first));
  } else {
    rec('L4', '气泡文本与真实反馈一致', false, 'feedback=' + (feedback ? '有' : '无') + ' bubble=' + (bubbleText ? '有' : '无'));
  }

  await shot(page, 'feedback_live');
  await browser.close();
  try { proxy.close(); } catch (e) {}

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_FEEDBACK_LIVE_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_FEEDBACK_LIVE_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
