/**
 * ⚠️ DEPRECATED（2026-08-31） —— 已随「工作室合并进员工模块」失效，现在跑必然失败，勿直接运行。
 *
 * 失效原因：
 *   - 依赖 `POST /api/ai/studios` 且传 `gate:'all-pass'`（端点 404，gate 也已废除）
 *   - 前端流程走「选工作室 → 历史 tab」，而独立工作室 tab 与历史 tab 均已删除
 *     （委员会面板现在无 tab，委员列表默认展开；明细入口是评审员卡片下的 .rv-records）
 *   - maxRevisions 已由工作室级下放为每个评审员各自持有
 *
 * 需求 11.3 起无 gate：全 PASS → approved；任一评审员打到自己的 maxRevisions 仍 FAIL → exhausted。

 * 迁移到现行架构需要改的端点（评审员一律挂员工，不再有独立工作室）：
 *   评审员 CRUD：  GET/POST  /api/ai/workers/:workerId/reviewers
 *                  PUT/DELETE /api/ai/workers/:workerId/reviewers/:rid
 *                  POST       /api/ai/workers/:workerId/reviewers/:rid/toggle
 *   周期视图：      GET       /api/ai/workers/:workerId/committee
 *   跑次明细：      GET       /api/ai/workers/:workerId/reviewer-runs[/:runId]
 *   studio_id 仍需反查（工作室实体内部还在用）：
 *     studio_id IN (SELECT id FROM studios WHERE executor_worker_id=?)
 *   评审**无需手动 trigger**：员工任务完成后由 postDrain → ReviewAfterTask 自动拉起。
 *   假模型按 model 取剧本：REVIEW_SCRIPT_<model>=FP|F1P|P|FF|GREET|ERR
 *      （model 名含 "reviewer" 才走评审剧本；变量名带连字符须用 env 'K=V' 形式）
 *   【api() 约定】必须解包 {ok,data} 信封且 ok===false 视为失败，
 *     否则 `js.cycle` 恒 undefined，表现为「评审周期等不到终态」的假超时。
 *
 * 迁移完成后删掉本段告示，并补一个 e2e/run_<name>.sh 让它进回归电池。
 * 已迁移好的范例：e2e/verify_review_scope.js + e2e/run_review_scope.sh
 */
/**
 * 评审员逐轮明细 · 前端实机验证编排器。
 * 单前台进程：拉起 fake LLM + mowen → API 建好工作室并跑通评审闭环 →
 * 用系统 Chrome 无头驱动 SPA：选工作室 → 历史 tab → 点「逐轮明细」→
 * 断言弹窗渲染（模型参数/对话流/决策）并截图。退出前 kill 子进程。
 */
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const ROOT = __dirname + '/..';
const DB_DIR = 'D:/tmp/mw_meta_ui_' + Date.now();
const PORT = 18132;
const FAKE_PORT = 18096;
const BASE = 'http://127.0.0.1:' + PORT;
const FAKE = 'http://127.0.0.1:' + FAKE_PORT;
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const NODE_MODULES = 'C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules';

fs.mkdirSync(DB_DIR, { recursive: true });

const fake = spawn('node', ['e2e/fake_llm_server.js'], {
  cwd: ROOT, env: { ...process.env, PORT: String(FAKE_PORT), REVIEW_SCRIPT: 'FP' }, stdio: 'ignore',
});
const srv = spawn('mowen-go.exe', ['--rootDir=' + DB_DIR, '--port=' + PORT], {
  cwd: ROOT, env: process.env, stdio: 'ignore',
});

function cleanup() {
  try { fake.kill('SIGKILL'); } catch (e) {}
  try { srv.kill('SIGKILL'); } catch (e) {}
}
process.on('exit', cleanup);
process.on('SIGINT', () => { cleanup(); process.exit(1); });
process.on('uncaughtException', (e) => { console.error('ORCH ERR', e.message); cleanup(); process.exit(2); });

function waitServer() {
  return new Promise((resolve, reject) => {
    const start = Date.now();
    const tick = async () => {
      try { const r = await fetch(BASE + '/api/ai/workers'); if (r.ok) return resolve(); } catch (e) {}
      if (Date.now() - start > 40000) return reject(new Error('server start timeout'));
      setTimeout(tick, 500);
    };
    tick();
  });
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function api(method, p, body) {
  const res = await fetch(BASE + p, { method, headers: body ? { 'Content-Type': 'application/json' } : undefined, body: body ? JSON.stringify(body) : undefined });
  const text = await res.text();
  let j = null; try { j = JSON.parse(text); } catch (e) {}
  if (!res.ok) throw new Error(method + ' ' + p + ' → ' + res.status + ': ' + (j && j.message ? j.message : text.slice(0, 120)));
  return j;
}
async function waitFor(fn, ms, label) {
  const t0 = Date.now(); let last = null;
  while (Date.now() - t0 < ms) { last = await fn(); if (last) return last; await sleep(400); }
  throw new Error('等待超时 ' + label + ' last=' + JSON.stringify(last));
}

(async () => {
  console.log('[orch] 启动服务...');
  await waitServer();
  const MC = { provider: 'openai', model: 'reviewer-model', baseUrl: FAKE + '/v1', apiKey: 'e2e-fake-key-1234567890', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, maxRetries: 0 };
  const w = (await api('POST', '/api/ai/workers', { name: 'ui员工', role: 'assistant', mode: 'agent', systemPrompt: '你是开发员工。', modelConfig: { ...MC, model: 'worker-model' } })).data;
  const st = (await api('POST', '/api/ai/studios', { name: 'ui工作室', executorWorkerId: w.id, gate: 'all-pass', maxRevisions: 3 })).data;
  await api('POST', '/api/ai/studios/' + st.id + '/reviewers', { name: '委员甲', role: '最终用户', systemPrompt: '你是评审委员，只读取不修改。', modelConfig: MC, enabled: true });
  await api('POST', '/api/ai/workers/' + w.id + '/chat/stream', { text: '实现一个命令行小工具并写 README。' });
  await waitFor(async () => {
    const c = (await api('GET', '/api/ai/studios/' + st.id + '/committee')).data || {};
    return c.cycle && c.cycle.status === 'approved' ? c : null;
  }, 150000, 'approved');
  console.log('[orch] 评审闭环 approved，开始前端实机验证');

  // ---- 前端实机 ----
  const { chromium } = require(path.join(NODE_MODULES, 'playwright'));
  const browser = await chromium.launch({ headless: true, executablePath: CHROME, args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'] });
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const errors = [];
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('console', (m) => { if (m.type() === 'error') errors.push('CONSOLE: ' + m.text()); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  // 切到「工作室」模块
  await page.waitForSelector('#tsStudiosBtn', { timeout: 20000 });
  await page.click('#tsStudiosBtn');
  // 选工作室
  await page.waitForSelector('.wx-item[data-studio-id]', { timeout: 20000 });
  await page.click('.wx-item[data-studio-id]');
  // 历史 tab
  await page.waitForSelector('.dock-tab[data-tab="history"]', { timeout: 20000 });
  await page.click('.dock-tab[data-tab="history"]');
  // 逐轮明细按钮
  await page.waitForSelector('#rvHistory button.trace-btn[data-run]', { timeout: 20000 });
  await page.click('#rvHistory button.trace-btn[data-run]');
  // 弹窗渲染
  await page.waitForSelector('#rrBody .rt-cfg', { timeout: 20000 });
  await sleep(400); // 等卡片展开渲染稳定

  const title = await page.textContent('#rrTitle');
  const cfgText = await page.textContent('#rrBody .rt-cfg');
  const cardCount = await page.$$eval('#rrBody .rt-card', (els) => els.length);
  const bodyText = await page.textContent('#rrBody');
  const shot = path.join(ROOT, 'e2e', 'reviewer_run_modal.png');
  await page.screenshot({ path: shot, fullPage: false });

  const okTitle = /评审员逐轮明细/.test(title || '');
  const okApiKeyMasked = /已脱敏/.test(cfgText || '');
  const okModel = /reviewer-model/.test(cfgText || '');
  const okToken = /total/.test(bodyText || '');
  const okCards = cardCount >= 1;
  const okNoErr = errors.length === 0;

  console.log('  #rrTitle = ' + JSON.stringify(title));
  console.log('  rt-cfg 含 apiKey 脱敏 = ' + okApiKeyMasked + '  含模型名 = ' + okModel);
  console.log('  rt-card 数 = ' + cardCount + ' (≥1=' + okCards + ')');
  console.log('  决策卡含 total tokens = ' + okToken);
  console.log('  JS 运行期错误 = ' + (errors.length ? errors.join(' | ') : '无'));
  console.log('  截图 = ' + shot);

  await browser.close();
  const pass = okTitle && okApiKeyMasked && okModel && okToken && okCards && okNoErr;
  console.log('\n=== ' + (pass ? 'UI_VERIFY_PASS' : 'UI_VERIFY_FAIL') + ' ===');
  cleanup();
  process.exit(pass ? 0 : 1);
})().catch((e) => { console.error('[orch] ERR', e.message); cleanup(); process.exit(2); });
