// e2e 共享断言基座（Playwright）——由各 verify_*.js require，解决 e2e 四处重复缺陷：
//
//   R5 浏览器必须 finally{close()}      —— 旧代码异常路径直接 process.exit(2)，泄漏 headless Chrome
//   R6 前置条件不满足必须 fail-fast      —— 旧代码 `if (hasSelect)` 静默跳过，断言跑在错误页面上
//   R7 断言数量用 DOM 计数，不用 indexOf —— indexOf 返回布尔，天然掩盖「重复渲染」
//   B-1 Chrome 路径不得硬编码           —— 旧代码两个脚本各写死一次绝对路径
//
// 用法：
//   const H = require('./lib/harness.js');
//   const browser = await H.launch();
//   try {
//     const page = await H.openApp(browser, BASE, WID);
//     H.check(results, '某断言', cond, detail);
//   } finally {
//     await H.finish(results, browser);   // 打印汇总 + 关浏览器 + 设置 exitCode
//   }

const { chromium } = require('playwright-core');

// ───────────────────────────────────────────── Chrome 可执行文件解析
// 旧缺陷：两个脚本各硬编码一份绝对路径，换机器就全挂且报错隐晦。
// 优先读环境变量，其次按常见安装位置探测。
const CHROME_CANDIDATES = [
  process.env.MOWEN_CHROME,
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  process.env.LOCALAPPDATA && process.env.LOCALAPPDATA + '\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe'
].filter(Boolean);

function resolveChrome() {
  const fs = require('fs');
  for (const p of CHROME_CANDIDATES) {
    try {
      if (fs.existsSync(p)) return p;
    } catch (e) { /* 继续探测 */ }
  }
  throw new Error(
    '找不到 Chromium 可执行文件。已尝试：\n  ' +
    CHROME_CANDIDATES.join('\n  ') +
    '\n请用环境变量指定： MOWEN_CHROME=<chrome.exe 绝对路径>'
  );
}

// ───────────────────────────────────────────── URL 拼接
// 旧缺陷：BASE + '/?debug=1' 在 BASE 末尾带斜杠时拼成 //?debug=1
function joinUrl(base, suffix) {
  return String(base).replace(/\/+$/, '') + (String(suffix).startsWith('/') ? '' : '/') + suffix;
}

// ───────────────────────────────────────────── 断言收集
function check(results, name, pass, detail) {
  results.push({ name, pass: !!pass, detail: detail || '' });
  console.log((pass ? '  PASS  ' : '  FAIL  ') + name + (detail ? '  :: ' + detail : ''));
  return !!pass;
}

function summary(results) {
  const pass = results.filter(r => r.pass).length;
  const fail = results.length - pass;
  console.log('\n  RESULT: PASS=' + pass + ' FAIL=' + fail);
  if (fail) {
    console.log('  失败项：');
    for (const r of results.filter(x => !x.pass)) {
      console.log('    - ' + r.name + (r.detail ? '  :: ' + r.detail : ''));
    }
  }
  return fail === 0 ? 0 : 1;
}

// ───────────────────────────────────────────── 页面与浏览器生命周期
async function launch() {
  return chromium.launch({ executablePath: resolveChrome(), headless: true });
}

/** 持久化 profile 启动（返回 BrowserContext，可直接喂给 openApp / finish）。
 *
 *  为什么需要：playwright 默认的 launch() 起的是无痕上下文，Chromium 对无痕站点
 *  直接判「不可安装」（Page.getInstallabilityErrors 返回 in-incognito），
 *  beforeinstallprompt 永远不发 —— 桌面壳那一格的判定必须有真 profile 才测得到。
 *  目录由调用方给（临时目录），结束随套件删掉。
 */
async function launchPersistent(userDataDir) {
  return chromium.launchPersistentContext(userDataDir, {
    executablePath: resolveChrome(),
    headless: true,
    args: ['--no-first-run', '--no-default-browser-check']
  });
}

/** 挂上 console / pageerror 收集器。返回句柄 {errors, warns, logs, pageErrors} */
function watch(page) {
  const h = { errors: [], warns: [], logs: [], pageErrors: [] };
  page.on('console', m => {
    const t = m.text();
    if (m.type() === 'error') h.errors.push(t);
    else if (m.type() === 'warning') h.warns.push(t);
    else h.logs.push(t);
  });
  page.on('pageerror', e => h.pageErrors.push(e.message));
  return h;
}

/** 打开应用并选中目标 worker。⚠️ R6：selectWorker 缺失时抛错，绝不静默继续。 */
async function openApp(browser, base, wid, opts) {
  const o = opts || {};
  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  // opts.init：导航前必须装好的页内钩子（如工作量采集器）。放在这里而不是各套件自己
  // newPage，是为了让 R6 的 fail-fast 与 console 收集只有一份实现。
  if (o.init) await o.init(page);
  const h = watch(page);
  await page.goto(base, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(o.settleMs || 3000);

  const hasSelect = await page.evaluate(() => typeof window.selectWorker === 'function');
  if (!hasSelect) {
    await page.close().catch(() => {});
    throw new Error(
      'window.selectWorker 未导出 —— 前端初始化失败（可能是 IIFE 提前抛错）。\n' +
      '  此时继续断言只会得到假通过或无意义失败，因此按 R6 fail-fast。'
    );
  }
  await page.evaluate(id => window.selectWorker(id), wid);
  await page.waitForTimeout(o.selectMs || 2000);
  return { page, h };
}

// ───────────────────────────────────────────── DOM 查询原语
/** 文案是否出现在聊天区（布尔）。注意：判断「是否出现」用它是合适的。 */
function hasText(page, text) {
  return page.evaluate(
    t => (document.querySelector('#chatBody') || document.body).innerText.indexOf(t) >= 0,
    text
  );
}

/**
 * ⚠️ R7：统计【用户气泡】中文案含 text 的个数（不是字符串出现次数）。
 *
 * 旧缺陷：用 innerText.indexOf(x) >= 0 判「有没有」，返回布尔，
 * 于是「本地渲染了 + 服务端又补渲染」这种重复缺陷永远看不见。
 * 用户气泡有稳定选择器 #chatBody .tmsg.user（app.js 以 el('div','tmsg '+role) 生成）。
 */
function countUserBubbles(page, text) {
  return page.evaluate(t => {
    const nodes = document.querySelectorAll('#chatBody .tmsg.user');
    let n = 0;
    for (const el of nodes) {
      if ((el.innerText || '').indexOf(t) >= 0) n++;
    }
    return n;
  }, text);
}

/** 跑一轮对话（触发 loadHistory / renderHistory / SSE 全链路）。 */
async function runRound(page, text, waitMs) {
  await page.fill('#chatInput', text);
  await page.click('#btnSend');
  await page.waitForTimeout(waitMs || 6000);
}

// ───────────────────────────────────────────── 收尾（R5）
/**
 * 打印汇总、关闭浏览器、设置 process.exitCode。
 * 必须在 finally 里调用 —— 异常路径也必须关掉 headless Chrome。
 */
async function finish(results, browser, extraExit) {
  let rc = summary(results);
  if (typeof extraExit === 'number' && extraExit !== 0) rc = extraExit;
  if (browser) {
    await browser.close().catch(() => {});
  }
  process.exitCode = rc;
  return rc;
}

module.exports = {
  resolveChrome,
  joinUrl,
  check,
  summary,
  launch,
  launchPersistent,
  watch,
  openApp,
  hasText,
  countUserBubbles,
  runRound,
  finish
};
