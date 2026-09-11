// 验证：前端调试日志「默认静默 + 可观测性不丢 + 开关可回切」。
//
// 背景（2026-09-11）：app.js 头部约定「e2e 硬指标 console.error=0, pageerror=0」，
// 但历史上 27 处裸 console 调用无条件输出，而 e2e 只把 page console/pageerror 打印出来、
// 从不 fail —— 指标从未真正执行过。本套件把这两项升级为硬断言，并验证：
//   ① 默认门控关闭（控制台零污染）；
//   ② 日志并未丢失（进内存环形缓冲，window.__mowenDiag() 可取）；
//   ③ ?debug=1 开关生效；
//   ④ 运行时 __mowenSetDebug(0) 可回切到静默。
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8397';
const WID = process.argv[2];

// 统一诊断日志的 tag 域（与 app.js 中 log(level, tag, ...) 的 tag 一致）
const TAGS = ['net', 'history', 'render', 'reconnect', 'frame', 'ui', 'cap'];
const TAG_RE = new RegExp('\\[(' + TAGS.join('|') + ')\\]');

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);
const tagged = h => h.logs.filter(t => TAG_RE.test(t)).concat(h.warns.filter(t => TAG_RE.test(t)));

(async () => {
  let browser = null;
  let rc = 0;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();

    // ═══════════════════════════════════════════ ① 默认态：必须完全静默
    console.log('\n  ── ① 默认态（门控关闭）──');
    const a = await H.openApp(browser, BASE, WID);

    check('诊断接口已导出（__mowenDiag / __mowenSetDebug）',
      await a.page.evaluate(() =>
        typeof window.__mowenDiag === 'function' && typeof window.__mowenSetDebug === 'function'));

    // 记录基线，确保后续读到的都是本轮产生的（不受页面加载期干扰）
    const before = await a.page.evaluate(() => window.__mowenDiag().length);

    await H.runRound(a.page, 'DIAG-SMOKE-ALPHA');
    // 同一页面内再跑一轮，覆盖 loadHistory / renderHistory / SSE 全链路。
    // ⚠️ 不能用 location.reload() 来「多覆盖一次」：reload 会重建页面、环形缓冲随之清空，
    //    于是「缓冲是否增长」的断言必然失败（首跑即踩：before=12 after=7）。
    await H.runRound(a.page, 'DIAG-SMOKE-ALPHA-2', 5000);

    const after = await a.page.evaluate(() => window.__mowenDiag().length);
    const tagMsgs = tagged(a.h);

    check('【硬指标】console.error = 0', a.h.errors.length === 0, a.h.errors.slice(0, 3).join(' | '));
    check('【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
    check('默认态：控制台无诊断日志输出（门控真的关着）', tagMsgs.length === 0, tagMsgs.slice(0, 3).join(' | '));
    check('默认态：日志仍进环形缓冲（可观测性未丢）', after > before, 'before=' + before + ' after=' + after);

    const sample = await a.page.evaluate(() => {
      const all = window.__mowenDiag();
      return {
        total: all.length,
        levels: Array.from(new Set(all.map(x => x.level))).sort(),
        last: all[all.length - 1] || null
      };
    });
    console.log('    缓冲样本: total=' + sample.total + ' levels=' + JSON.stringify(sample.levels) +
      ' last=' + JSON.stringify(sample.last));
    check('缓冲条目含分级与 tag 字段', !!sample.last && !!sample.last.level && !!sample.last.tag,
      JSON.stringify(sample.last));

    // 过滤能力（e2e 与人工排查的主要用法）
    check('缓冲可按 tag 过滤', await a.page.evaluate(() => {
      const all = window.__mowenDiag();
      const one = all.length ? all[all.length - 1].tag : null;
      return one ? window.__mowenDiag({ tag: one }).every(x => x.tag === one) : false;
    }));

    // ═══════════════════════════════════════════ ② ?debug=1：开关生效
    console.log('\n  ── ② ?debug=1（URL 开关）──');
    const b = await H.openApp(browser, H.joinUrl(BASE, '/?debug=1'), WID);
    await H.runRound(b.page, 'DIAG-SMOKE-BETA', 5000);
    const bTags = tagged(b.h);

    check('?debug=1 时诊断日志开始输出', bTags.length > 0,
      '条数=' + bTags.length + ' 例: ' + (bTags[0] || ''));
    check('?debug=1 下仍无 console.error（红线 R1）', b.h.errors.length === 0,
      b.h.errors.slice(0, 3).join(' | '));
    check('?debug=1 下仍无 pageerror', b.h.pageErrors.length === 0,
      b.h.pageErrors.slice(0, 3).join(' | '));

    // ═══════════════════════════════════════════ ③ 运行时回切静默
    console.log('\n  ── ③ __mowenSetDebug(0) 回切 ──');
    const off = await b.page.evaluate(() => window.__mowenSetDebug(0));
    check('__mowenSetDebug(0) 返回 false', off === false);
    const cntBefore = b.h.logs.length + b.h.warns.length;
    await H.runRound(b.page, 'DIAG-SMOKE-GAMMA', 5000);
    // 回切后到本轮结束之间的增量；concat 顺序与计数时的顺序一致，故可按下标切
    const inc = (b.h.logs.concat(b.h.warns)).slice(cntBefore).filter(t => TAG_RE.test(t));
    check('回切后恢复静默（无新增诊断输出）', inc.length === 0, inc.slice(0, 3).join(' | '));

    const stillRecording = await b.page.evaluate(() => window.__mowenDiag().length);
    check('回切后缓冲仍在记录', stillRecording > 0, 'total=' + stillRecording);

    await a.page.screenshot({ path: path.join(__dirname, '.run', 'verify_frontend_diag.png'), fullPage: false });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    // R5：异常路径也必须关掉 headless Chrome
    await H.finish(results, browser, rc);
  }
})();
