// 验证：忙时发出去的那条消息既不本地重复渲染、也不丢失，终态下【每条用户气泡恰好 1 个】。
//
// 核心命题（2026-09-11 改造，见 docs/frontend-e2e-analysis.md §3.3）——真正的失败模式从来不是
// 「气泡最终没出现」，而是：
//      模式 A：本地渲染了 + 补渲染又来一次 → 同一条消息出现两个气泡
//      模式 B：本地没渲染 + 补渲染也没发生 → 用户消息永久丢失
//   旧脚本只用 innerText.indexOf >= 0 判「有没有」，返回布尔，天然看不见重复；
//   而最能区分 A/B 的判别逻辑又被注释级贬为「信息项不计分」。
//   现在改为用 DOM 计数做硬断言：每个用户气泡最终【恰好 1 个】。
//
// 机制变化（2026-09-22 本地待发队列）：本页忙时提交**根本不发请求**，改为进输入框上方的本地队列，
// 上一条结束后自动推送。所以原先钉在两处服务端机制上的断言已按实况改写：
//   · 「忙时那条」的证据 = 待发队列里恰好 1 行 + 出站 POST 计数为 0（DOM 看不出没发请求，必须计数）；
//   · 服务端排队提示 notice 并没有被删，只是**单页路径再也触发不了**它 —— 它属于 busyAtSubmit
//     （chat_handler.go），只有另一个客户端在本页忙时提交才会走到。故下面用一发跨客户端提交把它钉住，
//     而不是把断言删掉当作没这回事。
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8399';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

/** 输入框上方待发队列的实况（选择器与 verify_local_queue.js 同源，别各写一套）。 */
function queueState(page) {
  return page.evaluate(() => {
    const box = document.querySelector('#localQueue');
    if (!box) return { missing: true };
    const rows = Array.prototype.slice.call(box.querySelectorAll('.lq-row'));
    return {
      missing: false,
      hidden: !!box.hidden,
      rows: rows.length,
      texts: rows.map(r => {
        const t = r.querySelector('.lq-text') || r.querySelector('.lq-input');
        if (!t) return '';
        return t.value ? t.value : (t.textContent || '');
      })
    };
  });
}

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

    // 出站**生产者**提交计数：本地队列的承诺是「忙时这条根本不发请求」，DOM 上完全看不出来。
    // 只数带 message 字段的 POST —— 客户端的续看订阅也打同一个端点，但请求体只有 sessionId（app.js:2594），
    // 不按这个条件区分就会被重连计数带偏。
    let streamPosts = 0;
    page.on('request', r => {
      if (r.method() !== 'POST' || !/\/chat\/stream(\?|$)/.test(r.url())) return;
      const pd = r.postData() || '';
      if (pd.indexOf('"message"') >= 0) streamPosts++;
    });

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

    // ── 第二条：忙时发送 → 不本地渲染、不发请求，只进本地待发队列
    const postsBefore = streamPosts;
    await page.fill('#chatInput', 'SECOND-BETA-TWO');
    await page.click('#btnSend');
    await page.waitForTimeout(900);

    const st2 = ((await page.textContent('#chatStatus')) || '').trim();
    console.log('  发送第二条后 chatStatus = "' + st2 + '"');
    const cntBetaEarly = await H.countUserBubbles(page, 'SECOND-BETA-TWO');
    check('第二条：忙时不本地渲染（关键断言）', cntBetaEarly === 0, '提交后 900ms 气泡数=' + cntBetaEarly);

    const qBusy = await queueState(page);
    check('第二条：忙时进本地待发队列（整块可见、恰好 1 行、文案一致）',
      !qBusy.missing && !qBusy.hidden && qBusy.rows === 1 &&
        (qBusy.texts || []).some(t => t.indexOf('SECOND-BETA-TWO') >= 0),
      JSON.stringify(qBusy));
    check('第二条：忙时零出站提交（本地队列短路，没走服务端排队）',
      streamPosts === postsBefore, 'before=' + postsBefore + ' after=' + streamPosts);

    // 排队提示 notice：本页这条不该出现（上面已钉零请求）。留着这条断言是为了让「不出现」是**测出来**的，
    // 而不是我们没测 —— 真正的 notice 见下面跨客户端那发。
    await page.waitForTimeout(1500);
    check('第二条：本地队列这条不产生服务端排队提示',
      !(await H.hasText(page, '已收到你的信息')), 'notice 不该出现在零请求的提交上');

    // ── 服务端排队提示仍然存活，但触发条件已变：只有**另一个客户端**在本页忙时提交，才会走到
    //    chat_handler.go 的 busyAtSubmit 分支。这里以同一 sessionId 直接打一发提交来复现它，
    //    钉住「忙时提交 → 下发 notice 告知稍后处理」这条后端承诺（删断言等于丢覆盖，不做）。
    const sid = await page.evaluate(() => localStorage.getItem('mowen.session') || '');
    if (!sid) throw new Error('前置条件不成立：localStorage 里没有 mowen.session（第一条还没拿到 sessionId）');
    const cross = await fetch(BASE + '/api/ai/workers/' + WID + '/chat/stream', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ message: 'CROSS-CLIENT-GAMMA', sessionId: sid })
    });
    const crossBody = await cross.json().catch(() => ({}));
    const crossData = (crossBody && crossBody.data) || {};
    check('跨客户端提交：忙时被接受为排队任务（queued=true）',
      cross.status === 200 && crossData.queued === true,
      'status=' + cross.status + ' body=' + JSON.stringify(crossBody));
    let sawNotice = false;
    for (let i = 0; i < 30 && !sawNotice; i++) {
      sawNotice = await H.hasText(page, '已收到你的信息');
      if (!sawNotice) await page.waitForTimeout(200);
    }
    check('跨客户端提交：本页收到排队提示 notice（后端 busyAtSubmit 分支仍在生效）', sawNotice);
    // notice 是系统气泡，不能混进用户气泡计数（否则模式 A 的判别被污染）。
    check('notice 不计作用户气泡',
      (await H.countUserBubbles(page, '已收到你的信息')) === 0,
      'notice 必须落在 .tmsg.notice 而不是 .tmsg.user');

    // ── 等第一条任务结束 → 待发队列自动推送第二条
    const t0 = Date.now();
    let tAppear = -1;
    for (let i = 0; i < 200; i++) {
      await page.waitForTimeout(100);
      if (await H.hasText(page, 'SECOND-BETA-TWO')) { tAppear = Date.now() - t0; break; }
    }
    check('第二条：上一条结束后由待发队列自动推送并渲染', tAppear >= 0, 't+' + tAppear + 'ms');
    const qAfter = await queueState(page);
    check('第二条：推送后队列行摘除（不残留待发列表）',
      !qAfter.missing && qAfter.rows === 0 && qAfter.hidden === true, JSON.stringify(qAfter));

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
