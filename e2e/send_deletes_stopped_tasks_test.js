/**
 * e2e：点击「发送」按钮前先删除当前会话非运行中任务。
 *
 * 流程：
 *   - 启动 server.exe + fake_llm_server
 *   - 创建 worker，modelConfig 指向 fake LLM
 *   - 第一次发送消息 "task A"，fake 返回简单回复使任务完成
 *   - 等待任务列表出现 1 个 done 任务
 *   - 第二次在输入框输入 "task B" 并点击发送
 *   - 断言：旧任务在发送后被删除，最终列表只保留新任务
 */
'use strict';
const http = require('http');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

const REPO = path.resolve(__dirname, '..');
const NODE = process.env.MOWEN_NODE || 'C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe';
const SERVER_EXE = path.join(REPO, 'server.exe');
const FAKE_LLM = path.join(__dirname, 'fake_llm_server.js');

const FAKE_PORT = Number(process.env.FAKE_PORT || 18098);
const SRV_PORT = Number(process.env.SRV_PORT || 8250);
const FAKE_BASE = 'http://127.0.0.1:' + FAKE_PORT + '/v1';
const SRV = 'http://127.0.0.1:' + SRV_PORT;
const MODEL = 'worker-model';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';

const procs = [];
function shutdown(code) {
  for (const p of procs) { try { p.kill('SIGKILL'); } catch (e) {} }
  process.exit(code);
}

function req(method, url, body, headers) {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    const data = body == null ? null : (typeof body === 'string' ? body : JSON.stringify(body));
    const r = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname + u.search, method,
      headers: Object.assign({ 'Content-Type': 'application/json' }, headers || {}),
    }, (res) => {
      let buf = '';
      res.on('data', (c) => (buf += c));
      res.on('end', () => {
        let json = null;
        try { json = JSON.parse(buf); } catch (e) {}
        resolve({ status: res.statusCode, json, raw: buf });
      });
    });
    r.on('error', reject);
    if (data) r.write(data);
    r.end();
  });
}
const get = (u, h) => req('GET', u, null, h);
const post = (u, b, h) => req('POST', u, b, h);

function sleep(ms) { return new Promise((r) => setTimeout(r, ms)); }

async function waitHealth() {
  for (let i = 0; i < 60; i++) {
    try { const r = await get(SRV + '/api/health'); if (r.status === 200) return true; } catch (e) {}
    await sleep(500);
  }
  throw new Error('server 未就绪');
}

async function scriptFake(responses) {
  const r = await post('http://127.0.0.1:' + FAKE_PORT + '/__script', { model: MODEL, responses });
  if (r.status !== 200) throw new Error('script 注入失败 status=' + r.status + ' ' + r.raw);
}

function assert(cond, msg) {
  if (!cond) { console.error('  ✗ FAIL: ' + msg); throw new Error(msg); }
  console.log('  ✓ ' + msg);
}

(async () => {
  const { chromium } = require('playwright-core');

  if (!fs.existsSync(SERVER_EXE)) throw new Error('server.exe 不存在，请先 go build');

  // 1) 启动 fake LLM
  const fake = spawn(NODE, [FAKE_LLM], {
    env: Object.assign({}, process.env, { PORT: String(FAKE_PORT), CASSETTE: '0' }),
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  procs.push(fake);
  fake.stdout.on('data', () => {});
  fake.stderr.on('data', (d) => process.stderr.write('[fake] ' + d));
  await sleep(800);

  // 2) 启动 server
  const rootDir = path.join(REPO, 'tmp', 'send_delete_e2e_' + Date.now());
  fs.mkdirSync(rootDir, { recursive: true });
  const server = spawn(SERVER_EXE, ['--rootDir', rootDir, '--port', String(SRV_PORT)], {
    env: Object.assign({}, process.env, {
      NO_PROXY: '127.0.0.1,localhost', no_proxy: '127.0.0.1,localhost',
      HTTP_PROXY: '', HTTPS_PROXY: '', http_proxy: '', https_proxy: '',
      MOWEN_MOCK_LOOP: '1',
    }),
    stdio: 'pipe',
  });
  procs.push(server);
  server.stdout.on('data', (d) => process.stdout.write(d.toString()));
  server.stderr.on('data', (d) => process.stderr.write(d.toString()));
  await waitHealth();
  console.log('server 就绪');

  // 3) 创建 worker
  const mc = { baseUrl: FAKE_BASE, model: MODEL, apiKey: 'x', provider: 'openai' };
  const cw = await post(SRV + '/api/ai/workers', { name: 'e2e-send-delete', system_prompt: '你是助手', modelConfig: mc });
  if (cw.status !== 200) throw new Error('建 worker 失败 status=' + cw.status + ' ' + cw.raw);
  const WID = cw.json.data.id;
  assert(!!WID, '创建 worker 成功');

  // 4) 打开浏览器并选中 worker
  const browser = await chromium.launch({
    executablePath: CHROME,
    headless: true,
    args: ['--no-sandbox', '--no-proxy-server'],
    proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') errors.push('CONSOLE: ' + m.text()); });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));

  // 记录 DELETE 请求
  let deleteUrls = [];
  await page.route('**/session-tasks/*', (route) => {
    const r = route.request();
    if (r.method() === 'DELETE') deleteUrls.push(r.url());
    route.continue();
  });

  await page.goto(SRV, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList', { timeout: 20000 });
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList', { timeout: 10000 });
  await page.waitForFunction((id) => !!document.querySelector('#workerList .wx-item[data-id="' + id + '"]'), WID, { timeout: 10000 });
  await page.click('#workerList .wx-item[data-id="' + WID + '"]');
  await sleep(500);

  // 5) 第一次发送：task A，fake 返回简单文本使任务完成
  await scriptFake(['收到，开始处理 task A']);
  await page.fill('#chatInput', 'task A');
  await page.click('#btnSend');

  // 等待任务列表出现 1 个 done 任务
  await page.waitForFunction(() => {
    const rows = document.querySelectorAll('#sessionTaskList .task-row');
    return rows.length === 1 && rows[0].textContent.includes('已完成');
  }, { timeout: 15000 });
  assert(true, '第一次发送后任务列表出现 1 个已完成任务');

  const firstTaskId = await page.evaluate(() => {
    const row = document.querySelector('#sessionTaskList .task-row');
    return row ? row.getAttribute('data-task-id') : null;
  });
  assert(!!firstTaskId, '旧任务存在 taskId');

  // 6) 第二次发送：task B
  await scriptFake(['收到，开始处理 task B']);
  await page.fill('#chatInput', 'task B');
  await page.click('#btnSend');

  // 断言：最终任务列表只有 1 个任务，且是 task B
  await page.waitForFunction(() => {
    const rows = document.querySelectorAll('#sessionTaskList .task-row');
    return rows.length === 1 && rows[0].textContent.includes('task B');
  }, { timeout: 15000 });

  // 断言：发送前/发送时，旧任务被 DELETE
  assert(deleteUrls.some((u) => u.includes('/session-tasks/' + firstTaskId)), '发送前旧任务被 DELETE 删除');

  // 断言：聊天历史里不再出现 task A 的用户消息
  const historyHasTaskA = await page.evaluate(() => {
    const msgs = document.querySelectorAll('#chatHistory .msg-content, #chatHistory .message-content, #chatHistory .msg-item');
    return Array.from(msgs).some((el) => (el.textContent || '').includes('task A'));
  });
  assert(!historyHasTaskA, '旧任务关联的 task A 消息已从聊天历史移除');

  const shot = path.join(REPO, 'tmp', 'send_deletes_stopped_tasks.png');
  await page.screenshot({ path: shot, fullPage: false });
  console.log('  截图: ' + shot);

  assert(errors.length === 0, '无 JS 报错: ' + errors.slice(0, 3).join(' | '));

  await browser.close();
  shutdown(0);
})().catch((e) => {
  console.error('ERR ' + e.message);
  shutdown(1);
});
