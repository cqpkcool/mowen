// 验证：前端调试日志「默认静默 + 可观测性不丢 + 开关可回切」。
//
// 背景（2026-09-11）：app.js 头部约定「e2e 硬指标 console.error=0, pageerror=0」，
// 但历史上 27 处裸 console 调用无条件输出，而 e2e 只把 page console/pageerror 打印出来、
// 从不 fail —— 指标从未真正执行过。本套件把这两项升级为硬断言，并验证：
//   ① 默认门控关闭（控制台零污染）；
//   ② 日志并未丢失（进内存环形缓冲，window.__mowenDiag() 可取）；
//   ③ ?debug=1 开关生效；
//   ④ 运行时 __mowenSetDebug(0) 可回切到静默。
const { chromium } = require('playwright-core');
const path = require('path');
const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8397';
const WID = process.argv[2];

// 统一诊断日志的 tag 域（与 app.js 中 log(level, tag, ...) 的 tag 一致）
const TAGS = ['net', 'history', 'render', 'reconnect', 'frame', 'ui', 'cap'];
const TAG_RE = new RegExp('\\[(' + TAGS.join('|') + ')\\]');

const results = [];
function check(name, pass, detail) {
  results.push({ name, pass, detail: detail || '' });
  console.log((pass ? '  PASS  ' : '  FAIL  ') + name + (detail ? '  :: ' + detail : ''));
}

/** 挂上 console/pageerror 收集器，返回句柄。 */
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

/** 打开页面并选中目标 worker。 */
async function open(browser, url) {
  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  const h = watch(page);
  await page.goto(url, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(3000);
  const hasSelect = await page.evaluate(() => typeof window.selectWorker === 'function');
  if (hasSelect) await page.evaluate(id => window.selectWorker(id), WID);
  await page.waitForTimeout(2000);
  return { page, h };
}

/** 跑一轮真实对话（触发 loadHistory / renderHistory / SSE 全链路）。 */
async function runOneRound(page, text, waitMs) {
  await page.fill('#chatInput', text);
  await page.click('#btnSend');
  await page.waitForTimeout(waitMs || 6000);
}

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });

  // ═══════════════════════════════════════════ ① 默认态：必须完全静默
  console.log('\n  ── ① 默认态（门控关闭）──');
  const a = await open(browser, BASE);

  const hasDiagApi = await a.page.evaluate(() =>
    typeof window.__mowenDiag === 'function' && typeof window.__mowenSetDebug === 'function');
  check('诊断接口已导出（__mowenDiag / __mowenSetDebug）', hasDiagApi === true);

  // 清空缓冲，确保后续读到的都是本轮产生的（不受页面加载期干扰）
  await a.page.evaluate(() => { window.__mowenDiag().length; });
  const before = await a.page.evaluate(() => window.__mowenDiag().length);

  await runOneRound(a.page, 'DIAG-SMOKE-ALPHA');
  // 同一页面内再跑一轮，覆盖 loadHistory / renderHistory / SSE 全链路。
  // ⚠️ 不能用 location.reload() 来「多覆盖一次」：reload 会重建页面、环形缓冲随之清空，
  //    于是「缓冲是否增长」的断言必然失败（首跑即踩：before=12 after=7）。
  await runOneRound(a.page, 'DIAG-SMOKE-ALPHA-2', 5000);

  const after = await a.page.evaluate(() => window.__mowenDiag().length);
  const tagMsgs = a.h.logs.filter(t => TAG_RE.test(t)).concat(a.h.warns.filter(t => TAG_RE.test(t)));

  check('【硬指标】console.error = 0', a.h.errors.length === 0, a.h.errors.slice(0, 3).join(' | '));
  check('【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
  check('默认态：控制台无诊断日志输出（门控真的关着）', tagMsgs.length === 0,
    tagMsgs.slice(0, 3).join(' | '));
  check('默认态：日志仍进环形缓冲（可观测性未丢）', after > before,
    'before=' + before + ' after=' + after);

  const sample = await a.page.evaluate(() => {
    const all = window.__mowenDiag();
    return { total: all.length, levels: Array.from(new Set(all.map(x => x.level))).sort(), last: all[all.length - 1] || null };
  });
  console.log('    缓冲样本: total=' + sample.total + ' levels=' + JSON.stringify(sample.levels) +
    ' last=' + JSON.stringify(sample.last));
  check('缓冲条目含分级与 tag 字段', !!sample.last && !!sample.last.level && !!sample.last.tag,
    JSON.stringify(sample.last));

  // 过滤能力（e2e 与人工排查的主要用法）
  const filtered = await a.page.evaluate(() => {
    const all = window.__mowenDiag();
    const one = all.length ? all[all.length - 1].tag : null;
    return one ? window.__mowenDiag({ tag: one }).every(x => x.tag === one) : false;
  });
  check('缓冲可按 tag 过滤', filtered === true);

  // ═══════════════════════════════════════════ ② ?debug=1：开关生效
  console.log('\n  ── ② ?debug=1（URL 开关）──');
  const b = await open(browser, BASE + '/?debug=1');
  await runOneRound(b.page, 'DIAG-SMOKE-BETA', 5000);
  const bTags = b.h.logs.filter(t => TAG_RE.test(t)).concat(b.h.warns.filter(t => TAG_RE.test(t)));

  check('?debug=1 时诊断日志开始输出', bTags.length > 0, '条数=' + bTags.length + ' 例: ' + (bTags[0] || ''));
  check('?debug=1 下仍无 console.error（红线 R1）', b.h.errors.length === 0,
    b.h.errors.slice(0, 3).join(' | '));
  check('?debug=1 下仍无 pageerror', b.h.pageErrors.length === 0, b.h.pageErrors.slice(0, 3).join(' | '));

  // ═══════════════════════════════════════════ ③ 运行时回切静默
  console.log('\n  ── ③ __mowenSetDebug(0) 回切 ──');
  const off = await b.page.evaluate(() => window.__mowenSetDebug(0));
  check('__mowenSetDebug(0) 返回 false', off === false);
  const cntBefore = b.h.logs.length + b.h.warns.length;
  await runOneRound(b.page, 'DIAG-SMOKE-GAMMA', 5000);
  const gained = (b.h.logs.concat(b.h.warns)).slice(cntBefore).filter(t => TAG_RE.test(t));
  check('回切后恢复静默（无新增诊断输出）', gained.length === 0, gained.slice(0, 3).join(' | '));

  const stillRecording = await b.page.evaluate(() => window.__mowenDiag().length);
  check('回切后缓冲仍在记录', stillRecording > 0, 'total=' + stillRecording);

  await a.page.screenshot({ path: path.join(__dirname, '.run', 'verify_frontend_diag.png'), fullPage: false });

  const pass = results.filter(r => r.pass).length;
  console.log('\n  RESULT: PASS=' + pass + ' FAIL=' + (results.length - pass));
  await browser.close();
  process.exit(results.length - pass === 0 ? 0 : 1);
})().catch(e => { console.error('SCRIPT ERROR: ' + e.message); process.exit(2); });
