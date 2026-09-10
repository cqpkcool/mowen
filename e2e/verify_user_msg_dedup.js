// 用户气泡重复渲染回归（修「发一条消息渲染出两条，刷新后只剩一条」）。
//
// 复现条件：消息正文含换行 / markdown（旧去重靠「气泡 textContent 子串匹配」，
// 而气泡正文是 md() 渲染后的 HTML —— 换行变成 <br> 在 textContent 中消失、列表项丢掉
// "- " 前缀，原文与 DOM 文本对不上 → 判重失效 → 本地渲染 + user_msg 帧各来一条）。
//
// 覆盖场景：
//   1) 新会话首条消息（提交时 sessionId 尚未确定，_pendingSubmit.sessionId 守卫失效）
//   2) 已有会话的后续消息
// 断言：DOM 中用户气泡恒为 1 条，且与后端 history 的 user 消息数一致。
//
// 用法：PORT=18141 FAKE=http://127.0.0.1:18996 node e2e/verify_user_msg_dedup.js
const { chromium } = require('playwright');

const PORT = process.env.PORT || '18141';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18996';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let pass = 0, fail = 0;
function check(cond, msg) {
  if (cond) { pass++; console.log('  PASS  ' + msg); }
  else { fail++; console.log('  FAIL  ' + msg); }
}

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const j = await res.json().catch(() => ({}));
  if (!j.ok) throw new Error(method + ' ' + path + ' 失败: ' + JSON.stringify(j));
  return j.data;
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 512,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: 'dedup-' + Date.now(), role: 'assistant', mode: 'assistant',
    systemPrompt: '你是助手。', modelConfig: mc('worker-model'),
  });
  if (!worker || !worker.id) throw new Error('员工创建失败');
  console.log('worker=' + worker.id);

  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1360, height: 820 } });
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(600);
  await page.evaluate((id) => window.selectWorker(id), worker.id);
  await page.waitForTimeout(1200);

  const userCount = () => page.$$eval('#chatBody .tmsg.user', (ns) => ns.length);
  const assistantCount = () => page.$$eval('#chatBody .tmsg.assistant', (ns) => ns.length);

  async function sendAndSettle(text, label) {
    await page.click('#chatInput');
    await page.fill('#chatInput', text);
    await page.press('#chatInput', 'Enter');
    // 等助手回复出现
    for (let i = 0; i < 60; i++) {
      if (await assistantCount() > 0) break;
      await sleep(500);
    }
    // 再等 5s：覆盖 pump 结束后的 loadHistory / onDone 后的面板刷新等二次渲染窗口
    await sleep(5000);
    const uc = await userCount();
    console.log('[' + label + '] 用户气泡数=' + uc + ' 助手气泡数=' + (await assistantCount()));
    return uc;
  }

  // ── 场景 1：新会话首条（多行 + 列表 markdown）
  const before = await userCount();
  check(before === 0, '场景1 前置：聊天区应为空（实际 ' + before + '）');
  const u1 = await sendAndSettle('第一行需求说明\n第二行补充说明\n- 项目A\n- 项目B', '新会话首条');
  check(u1 === 1, '场景1：新会话首条消息应只有 1 条用户气泡（实际 ' + u1 + '）');

  // ── 场景 2：已有会话再发一条多行消息
  const u2 = await sendAndSettle('再来一条\n带换行的内容', '会话第二条');
  check(u2 === 2, '场景2：两条消息应恰好 2 条用户气泡（实际 ' + u2 + '）');

  // ── 与后端 history 对账
  const hist = await api('GET', '/workers/' + worker.id + '/chat-history');
  const userMsgs = (hist || []).filter((m) => m.role === 'user');
  check(userMsgs.length === 2, '后端 history 应含 2 条 user 消息（实际 ' + userMsgs.length + '）');

  // ── 刷新后仍为 2 条（DB 是唯一真相）
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(2500);
  const u3 = await userCount();
  check(u3 === 2, '刷新后应为 2 条用户气泡（实际 ' + u3 + '）');

  check(errors.length === 0, '页面无 JS 异常' + (errors.length ? '：' + errors.slice(0, 3).join(' | ') : ''));

  await browser.close();
  console.log('\nUSER_MSG_DEDUP: PASS=' + pass + ' FAIL=' + fail);
  process.exit(fail ? 1 : 0);
})().catch((e) => { console.error('E2E 异常：', e && e.message); process.exit(2); });
