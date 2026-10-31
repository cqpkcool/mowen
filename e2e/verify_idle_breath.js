// 验证：「进程被杀的运行」重启收口后不得残留呼吸节点（docs/render-stream-consistency.md D9）。
//
// 现场复刻：先正常跑完一轮，再发一条让模型吊住的消息，等画布上出现呼吸节点
// （trace_node status=1 已落库）后直接 taskkill 服务进程 —— recorder.Finish 的 defer 没机会跑，
// 库里留下一枚永远「正在执行」的行。
//
// ⚠️ 重启不是静默的：ResumeAll（chat_session_manager.go）设计上会把残留 running 任务重置为
// pending 续跑（重启不丢任务）。所以续跑会真地把这轮再跑一次 —— 想验「收口后不留呼吸」，
// 必须让续跑尽快收口：杀服务前先杀假模型，重启后 LLM 调用吃 ECONNREFUSED 即时失败，
// run 走错误路径收尾（这轮的 Finish 正常排水）。于是页面上看到的呼吸只可能来自
// 「上一次被杀进程留下的旧行」——启动清扫 settleStaleTraceRunning（数据层）+
// 空闲时 dedupeRunningTraceHighlights 清零（展示层）任一失守，这里就会红。
//
// 为什么浏览器要全程在场：若先关页面再杀进程，SSE 断连可能触发服务端取消路径，
// 取消会走 Finish 正常收尾 —— 残留行根本留不下来，测的就不是「杀进程」而是「优雅停止」。
//
// 约定：WID=argv[2]；BASE=env MOWEN_E2E_BASE；FAKE_PORT=env MOWEN_E2E_FAKE_PORT；
// EXE=env MOWEN_E2E_BIN；DATA=env MOWEN_E2E_DATA。
const H = require('./lib/harness.js');
const { execSync, spawn } = require('child_process');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8453';
const EXE = process.env.MOWEN_E2E_BIN || '';
const DATA = process.env.MOWEN_E2E_DATA || '';
const FAKE_PORT = parseInt(process.env.MOWEN_E2E_FAKE_PORT || '8452', 10);
const WID = process.argv[2];
const PORT = parseInt(new URL(BASE).port || '8453', 10);

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);
const norm = s => String(s == null ? '' : s).replace(/\s+/g, ' ').trim();

function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }

async function waitIdle(page, maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    if (norm(await page.textContent('#chatStatus')) === '空闲') return true;
    await page.waitForTimeout(300);
  }
  return false;
}

// 按端口反查 LISTENING 的 PID（Windows 红线：$! 不可信，端口是唯一权威句柄）。
// netstat 行是 ASCII 数字字段，latin1 读避开中文 Windows 的 GBK 噪音。
function pidsOnPort(port) {
  const out = execSync('netstat -ano -p tcp', { encoding: 'latin1' });
  const pids = new Set();
  for (const line of out.split(/\r?\n/)) {
    if (line.indexOf('LISTENING') < 0) continue;
    const cols = line.trim().split(/\s+/);
    if (cols.length < 5) continue;
    if (!cols[1].endsWith(':' + port)) continue;
    const pid = parseInt(cols[cols.length - 1], 10);
    if (pid > 0) pids.add(pid);
  }
  return [...pids];
}
const serverPidsOnPort = () => pidsOnPort(PORT);

async function waitPortFree(maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    const pids = serverPidsOnPort();
    const listening = pids.length > 0;
    if (!listening) return true;
    await sleep(300);
  }
  return false;
}

function startServer() {
  const log = require('fs').openSync(path.join(__dirname, '.run', 'server_idle_breath_re.log'), 'a');
  const child = spawn(EXE, [], {
    cwd: DATA,
    detached: true,
    stdio: ['ignore', log, log],
    env: Object.assign({}, process.env, {
      MOWEN_PORT: String(PORT),
      NO_PROXY: '127.0.0.1,localhost',
      no_proxy: '127.0.0.1,localhost',
    }),
  });
  child.unref();
  require('fs').closeSync(log);
  return child.pid;
}

async function waitServerReady(maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    try {
      const r = await fetch(BASE + '/api/ai/workers');
      if (r.status < 500) return true;
    } catch (e) { /* 未就绪 */ }
    await sleep(400);
  }
  return false;
}

(async () => {
  let browser = null;
  try {
    if (!WID || !EXE || !DATA) throw new Error('缺少 WID / MOWEN_E2E_BIN / MOWEN_E2E_DATA');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 1. 正常跑完一轮（历史里必须有已完结的轨迹块，与截图现场同构）
    await page.fill('#chatInput', '你好，用一句话自我介绍');
    await page.click('#btnSend');
    check('前置：第一轮正常收口（chatStatus 回空闲）', await waitIdle(page, 120000));
    await page.waitForTimeout(1500);

    // ── 2. 发吊住的一轮，等呼吸节点出现（trace_node status=1 已落库）
    await page.fill('#chatInput', 'SLOW 这条会让模型吊住');
    await page.click('#btnSend');
    let breathing = 0;
    for (let i = 0; i < 100; i++) {
      breathing = await page.evaluate(() => document.querySelectorAll('#chatBody .rf-trace-running').length);
      if (breathing > 0) break;
      await page.waitForTimeout(200);
    }
    check('前置：在飞轮次出现呼吸节点（残留素材已造出来）', breathing > 0, 'breathing=' + breathing);
    await page.waitForTimeout(800); // 让建行帧确实穿过写队列落到 SQLite

    // ── 3. 先杀假模型（让重启后的续跑即时失败收口），再硬杀服务（浏览器连接被动掐断）
    for (const p of pidsOnPort(FAKE_PORT)) {
      try { execSync('taskkill /PID ' + p + ' /T /F', { encoding: 'latin1' }); } catch (e) { /* 已死 */ }
    }
    const pids = serverPidsOnPort();
    check('前置：定位到被测服务 PID', pids.length > 0, 'pids=' + pids.join(','));
    for (const p of pids) {
      try { execSync('taskkill /PID ' + p + ' /T /F', { encoding: 'latin1' }); } catch (e) { /* 已死 */ }
    }
    check('服务端口已释放（进程确被硬杀）', await waitPortFree(15000));

    // ── 4. 重启同数据目录：ResumeAll 续跑那笔 running 任务 → LLM 连接拒绝 → 快速失败收尾
    check('重启后服务就绪', await (async () => { startServer(); return waitServerReady(60000); })());
    await page.goto(BASE, { waitUntil: 'domcontentloaded' }).catch(() => {});
    await page.waitForTimeout(2000);
    await page.evaluate(id => window.selectWorker(id), WID);
    // 续跑收口需要时间（claim → 模型失败 → 任务终态）：等到 chatStatus 回空闲为止。
    check('续跑任务已收口（chatStatus 回到空闲）', await waitIdle(page, 90000), 'status 停在生成中=任务没收口');
    await page.waitForTimeout(1500);
    // 收口后做一次完全干净的整页刷新：终局断言落在「纯刷新重建」路径上（用户症状现场就是刷新）。
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(2000);
    await page.evaluate(id => window.selectWorker(id), WID);
    await page.waitForTimeout(3000);

    const after = await page.evaluate(() => {
      const s = document.querySelector('#chatStatus');
      return {
        status: s ? s.textContent.trim() : '(缺)',
        breathing: document.querySelectorAll('#chatBody .rf-trace-running').length,
        users: document.querySelectorAll('#chatBody .tmsg.user').length,
        traceRows: document.querySelectorAll('#chatBody .trace-row').length,
      };
    });
    check('【契约】重启+刷新后呼吸节点为 0（杀进程残留被启动清扫+空闲守卫双保险熄灭）',
      after.breathing === 0, JSON.stringify(after));
    check('重启后 chatStatus 为空闲（没把死掉的 run 当在飞）', after.status === '空闲', after.status);
    check('历史没丢：两条用户消息都在、第一轮轨迹仍重建',
      after.users >= 2 && after.traceRows >= 1, JSON.stringify(after));

    // 二次保险：等一轮异步补丁落地后再数一次（呼吸若由晚到的重建画出来，第一次数不到）
    await page.waitForTimeout(2500);
    const b2 = await page.evaluate(() => document.querySelectorAll('#chatBody .rf-trace-running').length);
    check('静置 2.5s 后仍为 0（不是抢跑假绿）', b2 === 0, 'breathing=' + b2);

    check('pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
    // 硬杀窗口的资源加载失败（SSE/fetch 掐断）是场景自带噪音，不算前端缺陷；JS 异常仍须为 0。
    const noisy = (h.errors || []).filter(e => !/Failed to load resource/.test(e));
    check('console.error = 0（排除硬杀窗口的连接中断噪音）', noisy.length === 0, noisy.slice(0, 3).join(' | '));

    await page.screenshot({ path: path.join(__dirname, '.run', 'verify_idle_breath.png') });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    check('脚本执行未抛异常', false, String(e && e.message || e));
  } finally {
    await H.finish(results, browser);
  }
})();
