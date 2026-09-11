// 验证：chatStatus 忙时不本地渲染用户气泡，改由服务端 user_msg 帧在任务真正开始时补渲染。
//
// 核心命题的变化（2026-09-11 改造，见 docs/frontend-e2e-analysis.md §3.3）：
//   本功能真正的失败模式不是「气泡最终没出现」，而是：
//      模式 A：本地渲染了 + 服务端 user_msg 又补渲染 → 同一条消息出现两个气泡
//      模式 B：本地没渲染 + 服务端也没补         → 用户消息永久丢失
//   旧脚本只用 innerText.indexOf >= 0 判「有没有」，返回布尔，天然看不见重复；
//   而最能区分 A/B 的判别逻辑又被注释级贬为「信息项不计分」。
//   现在改为用 DOM 计数做硬断言：每个用户气泡最终【恰好 1 个】。
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8399';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

/** 等待 chatStatus 回到「空闲」（即整轮任务跑完，DOM 进入终态）。 */
async function waitIdle(page, maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    const s = ((await page.textContent('#chatStatus')) || '').trim();
    if (s === '空闲') return Date.now() - t0;
    await page.waitForTimeout(300);
  }
  return -1;
}

(async () => {
  let browser = null;
  let rc = 0;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);
    check('前端可用：window.selectWorker 已导出', true);

    const status0 = ((await page.textContent('#chatStatus')) || '').trim();
    console.log('  初始 chatStatus = "' + status0 + '"');

    // ── 第一条：空闲时发送 → 应本地立即渲染
    await page.fill('#chatInput', 'FIRST-ALPHA-ONE-SLOW');
    await page.click('#btnSend');
    await page.waitForTimeout(1200);

    const st1 = ((await page.textContent('#chatStatus')) || '').trim();
    console.log('  发送第一条后 chatStatus = "' + st1 + '"');
    check('第一条：进入忙态（chatStatus 非空闲）', st1 !== '空闲', 'status=' + st1);
    check('第一条：本地立即渲染（空闲路径）', await H.hasText(page, 'FIRST-ALPHA-ONE'));
    const cntAlphaEarly = await H.countUserBubbles(page, 'FIRST-ALPHA-ONE');
    check('第一条：气泡恰好 1 个（无重复渲染）', cntAlphaEarly === 1, 'count=' + cntAlphaEarly);

    // ── 第二条：忙时发送 → 不应本地渲染
    await page.fill('#chatInput', 'SECOND-BETA-TWO');
    await page.click('#btnSend');
    await page.waitForTimeout(900);

    const st2 = ((await page.textContent('#chatStatus')) || '').trim();
    console.log('  发送第二条后 chatStatus = "' + st2 + '"');
    const cntBetaEarly = await H.countUserBubbles(page, 'SECOND-BETA-TWO');
    check('第二条：忙时不本地渲染（关键断言）', cntBetaEarly === 0, '提交后 900ms 气泡数=' + cntBetaEarly);

    // 排队提示（后端 notice 帧）
    await page.waitForTimeout(1500);
    check('第二条：收到排队提示 notice', await H.hasText(page, '已收到你的信息'));

    // ── 等待第二条任务真正开始 → 服务端 user_msg 帧 → 补渲染
    const t0 = Date.now();
    let tAppear = -1;
    for (let i = 0; i < 200; i++) {
      await page.waitForTimeout(100);
      if (await H.hasText(page, 'SECOND-BETA-TWO')) { tAppear = Date.now() - t0; break; }
    }
    check('第二条：由服务端 user_msg 帧补渲染', tAppear >= 0, 't+' + tAppear + 'ms');

    const tIdle = await waitIdle(page, 60000);
    console.log('  第二条任务完成（回到空闲）耗时 = ' + tIdle + 'ms');

    // ── 真正的核心：终态下两条用户气泡各恰好 1 个
    const cntAlpha = await H.countUserBubbles(page, 'FIRST-ALPHA-ONE');
    const cntBeta = await H.countUserBubbles(page, 'SECOND-BETA-TWO');
    check('终态：第一条气泡恰好 1 个', cntAlpha === 1, 'count=' + cntAlpha);
    check('终态：第二条气泡恰好 1 个（既不重复也不丢失）', cntBeta === 1, 'count=' + cntBeta);

    // ── 顺序正确性
    const order = await page.evaluate(() => {
      const t = (document.querySelector('#chatBody') || document.body).innerText;
      return { a: t.indexOf('FIRST-ALPHA-ONE'), b: t.indexOf('SECOND-BETA-TWO') };
    });
    check('顺序正确：第一条气泡在第二条之前', order.a >= 0 && order.b > order.a, JSON.stringify(order));

    // ── 全项目硬指标：零未捕获异常（旧脚本对 pageerror 只打印不断言）
    check('【硬指标】pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));

    await page.screenshot({ path: require('path').join(__dirname, '.run', 'verify_defer_render.png'), fullPage: false });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    // R5：异常路径也必须关掉 headless Chrome
    await H.finish(results, browser, rc);
  }
})();
