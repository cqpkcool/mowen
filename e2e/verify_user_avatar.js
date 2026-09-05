const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');
const http = require('http');

const ROOT = path.resolve(__dirname, '..');
const ts = Date.now();
const DB_DIR = `D:/tmp/mw_user_avatar_${ts}`;
const PORT = 18140;
const BASE = `http://127.0.0.1:${PORT}`;

function req(method, urlPath, body) {
  return new Promise((resolve, reject) => {
    const opts = { method, hostname: '127.0.0.1', port: PORT, path: urlPath, headers: { 'Content-Type': 'application/json' } };
    const r = http.request(opts, (res) => {
      let data = '';
      res.on('data', (c) => (data += c));
      res.on('end', () => {
        try { resolve(JSON.parse(data)); } catch (e) { resolve({ raw: data }); }
      });
    });
    r.on('error', reject);
    if (body) r.write(JSON.stringify(body));
    r.end();
  });
}

function wait(ms) { return new Promise((r) => setTimeout(r, ms)); }

(async () => {
  fs.mkdirSync(DB_DIR, { recursive: true });
  const srv = spawn(path.join(ROOT, 'mowen-go.exe'), [`--rootDir=${DB_DIR}`, `--port=${PORT}`], { windowsHide: true });
  srv.stdout.on('data', (d) => process.stdout.write(`[srv] ${d}`));
  srv.stderr.on('data', (d) => process.stderr.write(`[srv] ${d}`));

  // 等待服务就绪
  for (let i = 0; i < 30; i++) {
    try { await req('GET', '/api/ai/workers'); break; } catch (e) { await wait(1000); }
  }

  // 创建 worker（用 mock provider，避免真实 LLM）
  const w = await req('POST', '/api/ai/workers', {
    name: 'tester',
    role: 'assistant',
    mode: 'chat',
    systemPrompt: 'you are a tester',
    modelConfig: {
      provider: 'mock',
      model: 'mock',
      baseUrl: '',
      apiKey: '',
      workingDir: DB_DIR,
      temperature: 0.1,
      maxTokens: 512,
      timeoutMs: 30000,
      sseIdleMs: 20000,
      maxRetries: 0
    }
  });
  if (!w.ok) throw new Error('create worker failed: ' + JSON.stringify(w));
  const workerId = w.data.id;

  // 创建会话
  const s = await req('POST', `/api/ai/workers/${workerId}/sessions`, { title: 'avatar-test' });
  const sessionId = s.data.id;

  // 启动浏览器
  const NODE_PATH = 'C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules';
  process.env.NODE_PATH = NODE_PATH;
  const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
  const browser = await chromium.launch({
    executablePath: 'C:/Program Files/Google/Chrome/Application/chrome.exe',
    headless: true
  });
  const context = await browser.newContext({ viewport: { width: 1280, height: 720 } });
  const page = await context.newPage();

  // 加载页面后选择 worker 并进入对应会话
  await page.goto(`${BASE}?worker=${workerId}&session=${sessionId}`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#chatInput', { timeout: 20000 });

  // 输入并发送
  await page.fill('#chatInput', 'hello');
  await page.click('#btnSend');

  // 等待用户消息渲染
  await page.waitForSelector('.tmsg.user .who .who-avatar.user-avatar', { timeout: 15000 });

  // 截图
  const savedShot = await shot(page, 'user_avatar', { fullPage: false });
  console.log('UI_VERIFY_PASS: user who-avatar rendered');
  if (savedShot) console.log('screenshot:', savedShot);

  // 检查控制台错误
  const logs = await page.evaluate(() => {
    return (window.__consoleErrors || []);
  }).catch(() => []);
  if (logs.length) console.log('console errors:', logs.slice(0, 5));

  await browser.close();
  srv.kill();
  console.log('done');
})().catch((e) => {
  console.error('FAIL:', e.message);
  process.exit(1);
});
