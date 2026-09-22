// 断言：Agent Loop 画布弹窗的「运行中：只读」锁必须跟随**当前**运行态，而不是开窗那一刻的快照。
//
// 守护的缺陷（截图报的原文：已经停止了，为什么会出现「⚠ 运行中：只读，结构不可编辑」）：
//   旧实现 alRenderCanvasModal 在渲染时求值一次 `var running = loop.status === 'running'`，
//   把结果同时写进横幅 HTML 和闭包里的编辑守卫。此后没有任何路径重算它
//   （reloadCanvas 只替换 cv.g 再 renderAll，renderAll 不碰横幅），
//   而聊天驱动的 run 又没人发 agent_loops 事件（事件只在 loop_handler 的 HTTP 入口里发布）。
//   两个方向都坏：停完仍锁（截图这条），以及开窗时空闲、随后开跑却**一直保持可编辑**
//   ——后者更危险，等于允许在引擎读图时改结构。
//
// 因此本套件刻意「开一次弹窗就不再重开」，只用 HTTP 起停聊天任务来改变后端运行态，
// 观察弹窗自己会不会锁 / 解锁：
//   1) 基线：idle 画布打开后横幅不可见、四个编辑按钮可见（证明常驻 DOM + 切换没漏掉初始态）
//   2) 起任务：不重开弹窗，横幅必须自己出现、编辑按钮必须自己消失（守 A 实时求值 + B 引擎广播）
//   3) 停止：横幅必须自己消失，且服务端 status 回到 idle（就是用户报的那一幕）
//   4) 全程 .rf-cv-readonly 只允许存在 1 个（重绘不得叠加），console.error / pageerror 为 0
//
// 退出码：0=全通过 · 1=断言失败（harness.finish 设置）
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

// 弹窗内的锁相关元素快照（一次性读全，避免多条断言各读各的时刻）。
function probeLock(page) {
  return page.evaluate(() => {
    const modal = document.querySelector('.rf-canvas-modal');
    if (!modal) return { missing: true };
    const vis = (el) => {
      if (!el) return null;
      const cs = getComputedStyle(el);
      return cs.display !== 'none' && cs.visibility !== 'hidden';
    };
    const banners = modal.querySelectorAll('.rf-cv-readonly');
    const one = banners[0] || null;
    const hides = ['del', 'undo', 'redo', 'load-default'].map(function (a) {
      return modal.querySelector('[data-cv="' + a + '"]');
    });
    return {
      bannerCount: banners.length,
      bannerVisible: vis(one),
      bannerText: one ? (one.textContent || '').trim() : '',
      lockhideCount: modal.querySelectorAll('[data-lockhide]').length,
      editButtonsVisible: hides.map(vis),
      editButtonsMissing: hides.filter(function (e) { return !e; }).length,
    };
  });
}

async function waitFor(page, pred, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await pred();
    if (last && last.ok) return last;
    await page.waitForTimeout(200);
  }
  return last || { ok: false };
}

(async () => {
  const results = [];
  const api = (p) => BASE + '/api/ai/workers/' + encodeURIComponent(WID) + p;
  let browser = null;
  try {
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    // ── 1. 打开画布弹窗一次，之后全程不再重开（重开就等于把快照缺陷藏起来了）
    await page.evaluate((id) => window.openAgentLoopCanvas(id), WID);
    await page.waitForTimeout(700);

    const base = await probeLock(page);
    H.check(results, '弹窗已打开且只渲染一个只读横幅', base.missing !== true && base.bannerCount === 1, JSON.stringify(base));
    H.check(results, '空闲时横幅不可见', base.bannerVisible === false, 'visible=' + base.bannerVisible);
    H.check(results, '空闲时四个编辑按钮都可见',
      base.editButtonsMissing === 0 && base.lockhideCount >= 4 && base.editButtonsVisible.every(v => v === true),
      JSON.stringify(base.editButtonsVisible) + ' lockhide=' + base.lockhideCount);

    // ── 2. 起一个后台任务（聊天主链路 → 引擎驱动画布），不碰弹窗
    const started = await page.evaluate(async (u) => {
      const r = await fetch(u, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: 'SLOW 让这一轮跑得久一点，观察画布锁' })
      });
      const t = await r.text();
      let sid = '';
      try { sid = (JSON.parse(t).data || {}).sessionId || ''; } catch (e) { /* 交给下面的 fail-fast */ }
      return { status: r.status, sid, body: t.slice(0, 300) };
    }, api('/task'));
    if (started.status !== 200 || !started.sid) {
      throw new Error('POST /task 未取得任务回显，前置条件不满足（R6 fail-fast）：' + JSON.stringify(started));
    }

    const locked = await waitFor(page, async () => {
      const s = await probeLock(page);
      return { ok: s.bannerVisible === true && s.editButtonsVisible.every(v => v === false), s };
    }, 10000);
    // 后端在飞时 status 必须真是 running：否则「横幅出现」可能只是别的东西碰巧改了 DOM。
    const mid = await page.evaluate(async (u) => (await (await fetch(u)).json()).data, api('/agentloop'));
    H.check(results, '任务在飞时画布 status=running（服务端真相）', mid && mid.status === 'running', JSON.stringify(mid && mid.status));
    H.check(results, '不重开弹窗：横幅自己出现且编辑按钮自己消失', locked.ok, JSON.stringify(locked.s));
    const mid2 = await probeLock(page);
    H.check(results, '锁定时仍只有一个横幅元素', mid2.bannerCount === 1, 'count=' + mid2.bannerCount);
    H.check(results, '横幅文案未被改写成空壳', mid2.bannerText.indexOf('运行中') >= 0, mid2.bannerText);

    // ── 3. 停止该会话：用户截图里就是这一步之后横幅还在
    const stopped = await page.evaluate(async (arg) => {
      const r = await fetch(arg.u, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sessionId: arg.s })
      });
      return r.status;
    }, { u: api('/stop-task'), s: started.sid });
    H.check(results, '停止接口返回 200', stopped === 200, 'http=' + stopped);

    const unlocked = await waitFor(page, async () => {
      const s = await probeLock(page);
      return { ok: s.bannerVisible === false && s.editButtonsVisible.every(v => v === true), s };
    }, 20000);
    H.check(results, '停止后不重开弹窗：横幅自己消失、编辑能力回来', unlocked.ok, JSON.stringify(unlocked.s));

    const after = await page.evaluate(async (u) => (await (await fetch(u)).json()).data, api('/agentloop'));
    H.check(results, '停止后服务端 status 已收回 idle', after && after.status === 'idle', JSON.stringify(after && after.status));

    // ── 4. 全程不得有前端报错
    H.check(results, 'console.error 为 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('[e2e] 异常：' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
    if (browser) await H.finish(results, browser, 2);
    return;
  }
  await H.finish(results, browser);
})();
