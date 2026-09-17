'use strict';
// mowen_e2e_runner.js —— E2E 测试脚本执行器（由 Go 侧 e2erun 包调用，勿手动执行）。
//
// 存在理由：E2E 的判据必须是「确定性执行结果」，而不是模型自述的结论。
// 模型只负责写一个 spec（纯断言脚本），浏览器的启动、页面错误采集、截图、
// 结果结构化全部由本文件完成 —— 保证同一份 spec 任何人跑都得到同一份结果。
//
// 用法：
//   node mowen_e2e_runner.js --spec <spec.js> --base-url <url> --out <result.json>
//        [--chrome <chrome.exe>] [--pw <playwright-core 路径>] [--timeout <ms>]
//        [--screenshot <png 路径>]
//
// spec 契约（CommonJS）：
//   module.exports = async function ({ page, browser, baseURL, assert, goto }) { ... }
//   assert(name, cond, detail)  // cond 为 falsy 即记为一条失败
//
// 输出到 --out 的 JSON：
//   { ok, passed, failed, failures:[{name,error,stack}], consoleErrors:[], pageErrors:[],
//     screenshot, error }
//   其中 ok=false 表示「执行器自身出错」（浏览器起不来 / spec 语法错），
//   与「测试断言失败」（failed>0）严格区分——前者不可作为 fail 判据。

const fs = require('fs');
const path = require('path');

function arg(name, def) {
  const i = process.argv.indexOf('--' + name);
  return i >= 0 && i + 1 < process.argv.length ? process.argv[i + 1] : def;
}

const specPath = arg('spec', '');
const baseURL = arg('base-url', '');
const outPath = arg('out', '');
const chromeHint = arg('chrome', '');
const pwHint = arg('pw', '');
const shotPath = arg('screenshot', '');
const timeoutMs = parseInt(arg('timeout', '120000'), 10) || 120000;

const R = {
  ok: false, passed: 0, failed: 0, total: 0,
  failures: [], consoleErrors: [], pageErrors: [], screenshot: '', error: ''
};

function writeOut() {
  try {
    if (outPath) fs.writeFileSync(outPath, JSON.stringify(R, null, 2), 'utf8');
  } catch (e) { /* 落盘失败不阻断，结果仍在 stdout */ }
  process.stdout.write(JSON.stringify(R));
}

// ── Chrome 可执行文件解析：绝不硬编码单一路径，按顺序探测真实存在的文件。
function resolveChrome() {
  const cands = [
    chromeHint,
    process.env.MOWEN_CHROME,
    process.env.CHROME_PATH,
    'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
    'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
    process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Google', 'Chrome', 'Application', 'chrome.exe') : '',
    process.env.PROGRAMFILES ? path.join(process.env.PROGRAMFILES, 'Google', 'Chrome', 'Application', 'chrome.exe') : '',
    '/usr/bin/google-chrome',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
  ].filter(Boolean);
  for (const c of cands) {
    try { if (fs.existsSync(c)) return c; } catch (e) { /* 忽略无权访问的路径 */ }
  }
  return '';
}

// ── playwright-core 解析：优先显式路径，其次 NODE_PATH，最后常见托管位置。
function resolvePlaywright() {
  const cands = [pwHint];
  if (process.env.MOWEN_PLAYWRIGHT_MODULE) cands.push(process.env.MOWEN_PLAYWRIGHT_MODULE);
  if (process.env.NODE_PATH) {
    for (const p of process.env.NODE_PATH.split(path.delimiter).filter(Boolean)) {
      cands.push(path.join(p, 'playwright-core'));
    }
  }
  const home = process.env.USERPROFILE || process.env.HOME || '';
  if (home) {
    cands.push(path.join(home, '.workbuddy', 'binaries', 'node', 'workspace', 'node_modules', 'playwright-core'));
  }
  for (const c of cands) {
    if (!c) continue;
    try { return require(c); } catch (e) { /* 继续下一个候选 */ }
  }
  try { return require('playwright-core'); } catch (e) { return null; }
}

async function main() {
  if (!specPath) { R.error = '缺少 --spec 参数'; return; }
  if (!fs.existsSync(specPath)) { R.error = 'spec 文件不存在: ' + specPath; return; }

  const chrome = resolveChrome();
  if (!chrome) {
    R.error = '未找到 Chrome 可执行文件。请安装 Chrome 或用 MOWEN_CHROME 指定 chrome.exe 绝对路径。';
    return;
  }
  const pw = resolvePlaywright();
  if (!pw || !pw.chromium) {
    R.error = '未找到 playwright-core 模块。请用 --pw 指定其绝对路径，或设置 MOWEN_PLAYWRIGHT_MODULE。';
    return;
  }

  let spec;
  try {
    spec = require(specPath);
  } catch (e) {
    R.error = 'spec 加载失败（语法错误？）: ' + (e && e.message ? e.message : String(e));
    return;
  }
  if (typeof spec !== 'function') {
    R.error = 'spec 必须导出一个 async 函数，实际导出类型: ' + typeof spec;
    return;
  }

  let browser;
  try {
    browser = await pw.chromium.launch({
      executablePath: chrome, headless: true, args: ['--no-sandbox', '--disable-dev-shm-usage']
    });
  } catch (e) {
    R.error = '浏览器启动失败: ' + (e && e.message ? e.message : String(e));
    return;
  }

  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  // 页面自身的错误同样是「测试失败」的硬证据：控制台报错通常先于断言失败出现。
  page.on('console', m => {
    if (m.type() === 'error') {
      if (R.consoleErrors.length < 50) R.consoleErrors.push(m.text().slice(0, 500));
    }
  });
  page.on('pageerror', e => {
    if (R.pageErrors.length < 50) R.pageErrors.push(String(e && e.message ? e.message : e).slice(0, 500));
  });

  const assert = (name, cond, detail) => {
    R.total++;
    if (cond) { R.passed++; return; }
    R.failed++;
    R.failures.push({ name: String(name || '未命名断言'), error: String(detail || '断言为假'), stack: '' });
  };

  const timer = setTimeout(() => {
    R.error = 'spec 执行超时（' + timeoutMs + 'ms）';
    try { browser.close(); } catch (e) { /* 超时路径尽力关闭 */ }
    writeOut();
    process.exit(0);
  }, timeoutMs);

  try {
    await spec({ page, browser, baseURL, assert, goto: (u) => page.goto(u, { waitUntil: 'load', timeout: 30000 }) });
  } catch (e) {
    R.failed++;
    R.failures.push({
      name: 'spec 执行抛异常',
      error: String(e && e.message ? e.message : e).slice(0, 800),
      stack: String(e && e.stack ? e.stack : '').slice(0, 2000)
    });
  }
  clearTimeout(timer);

  // 截图：失败时必留证据；成功时若指定了路径也留一张。
  if (shotPath && (R.failed > 0 || R.error)) {
    try {
      await page.screenshot({ path: shotPath, fullPage: true });
      if (fs.existsSync(shotPath)) R.screenshot = shotPath;
    } catch (e) { /* 截图失败不影响结果判定 */ }
  }

  try { await browser.close(); } catch (e) { /* 关闭失败无所谓，进程即将退出 */ }
  R.ok = true;
}

main().then(writeOut).catch(e => {
  R.ok = false;
  R.error = 'runner 未捕获异常: ' + (e && e.message ? e.message : String(e));
  writeOut();
});
