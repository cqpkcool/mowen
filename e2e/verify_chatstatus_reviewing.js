// 验证 chatStatus 细粒度：空闲 / 生成中… / 审核中…
// 真机浏览器驱动：加载页面 → 选中员工 → 初始应为「空闲」；
// 往 reviewer_runs 注入 status='running'（模拟评审进行中）后，状态流应在 ≤~1s 内把 pill 翻成「审核中…」；
// 移除后回到「空闲」。DB 注入/清理由本脚本自管（sqlite3），无需外部协调。
const { chromium } = require('playwright');
const { execSync } = require('child_process');

const BASE = process.env.BASE || 'http://127.0.0.1:18523';
const WID = process.env.WID;
const DB = process.env.DB;            // worker.db 绝对路径
const SQLITE = process.env.SQLITE || '/f/Program/anaconda3/Library/bin/sqlite3';
const OUT = process.env.OUT_DIR || 'D:/tmp/chatstatus_e2e';
const RRID = 'rr-verify-' + Date.now();

function sh(cmd) {
  try { return execSync(cmd, { stdio: 'pipe' }).toString().trim(); }
  catch (e) { return (e.stdout || '').toString() + (e.stderr || '').toString(); }
}
function seedRunning() {
  sh(`"${SQLITE}" "${DB}" "INSERT INTO reviewer_runs(id,worker_id,reviewer_id,session_id,task_id,cycle_id,round,status,started_at,ended_at,model_config_json,tool_specs_json,token_usage_json,request_url) VALUES('${RRID}','${WID}','rv-x','s-x','t-x','c-x',1,'running',strftime('%s','now')*1000,0,'{}','[]','{}','')"`);
}
function unseed() {
  sh(`"${SQLITE}" "${DB}" "DELETE FROM reviewer_runs WHERE id='${RRID}'"`);
}
function assert(cond, msg) {
  if (!cond) { console.error('ASSERT FAIL:', msg); process.exitCode = 1; }
  else { console.log('PASS:', msg); }
}

(async () => {
  const browser = await chromium.launch({
    executablePath: 'C:/Program Files/Google/Chrome/Application/chrome.exe',
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));

  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  const sel = `#workerList .wx-item[data-id="${WID}"]`;
  await page.waitForSelector(sel, { timeout: 15000 });
  await page.click(sel);
  await page.waitForTimeout(600);

  const readStatus = async () => page.evaluate(() => {
    const el = document.getElementById('chatStatus');
    return el ? { text: el.textContent.trim(), cls: el.className } : null;
  });

  // 初始应为空闲
  let st = await readStatus();
  console.log('INITIAL status =', JSON.stringify(st));
  assert(st && st.text === '空闲', '初始状态应为「空闲」');

  // 注入活跃评审跑次 → 期待「审核中…」
  seedRunning();
  let becameReviewing = false;
  for (let i = 0; i < 30; i++) {
    st = await readStatus();
    if (st && st.text.indexOf('审核中') === 0) { becameReviewing = true; break; }
    await page.waitForTimeout(500);
  }
  st = await readStatus();
  console.log('REVIEWING status =', JSON.stringify(st));
  assert(becameReviewing && /reviewing/.test(st.cls), '注入活跃评审后应为「审核中…」且带 reviewing 类');
  await page.screenshot({ path: OUT + '/chatstatus_reviewing.png' });

  // 移除 → 期待回到空闲
  unseed();
  let becameIdle = false;
  for (let i = 0; i < 30; i++) {
    st = await readStatus();
    if (st && st.text === '空闲') { becameIdle = true; break; }
    await page.waitForTimeout(500);
  }
  st = await readStatus();
  console.log('IDLE status =', JSON.stringify(st));
  assert(becameIdle, '移除评审跑次后应回到「空闲」');
  await page.screenshot({ path: OUT + '/chatstatus_idle.png' });

  assert(errors.length === 0, '无 console/page error（实际: ' + JSON.stringify(errors).slice(0, 300) + '）');

  await browser.close();
  console.log('DONE');
})().catch(e => { console.error('FATAL', e); process.exit(2); });
