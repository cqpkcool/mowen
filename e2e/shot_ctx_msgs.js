// 给「上下文消息管理」功能拍两张真浏览器截图（对话造真消息 + 弹窗交互），
// 产物落到 tmp/，便于人工肉眼确认 UI（对齐上一期 devenv_paths_shot.png 的做法）。
//
// 调用方：e2e/shot_ctx_msgs.sh（负责起假模型 + 被测服务 + 建 worker）。
// 退出码：0=两张都拍到 · 2=环境/前置异常
const H = require('./lib/harness.js');
const fs = require('fs');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
const OUT_DIR = process.env.MOWEN_SHOT_DIR || (require('path').join(__dirname, '..', 'tmp'));

function ensureDir(p) {
  try { fs.mkdirSync(p, { recursive: true }); } catch (e) { /* 已存在 */ }
}

async function req(method, url, body) {
  const r = await fetch(url, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined
  });
  const text = await r.text();
  let json = null; try { json = JSON.parse(text); } catch (e) { /* ignore */ }
  return { status: r.status, json };
}

(async () => {
  if (!BASE || !WID) {
    console.log('[shot] 用法：node shot_ctx_msgs.js <workerId>');
    process.exitCode = 2; return;
  }

  ensureDir(OUT_DIR);
  let browser = null;
  let sid = null;
  try {
    // 三轮真对话，造出 user + assistant 真实消息落库（3 轮 = 6 行，时间线看得出贯不贯穿）
    const r1 = await req('POST', BASE + '/api/ai/workers/' + WID + '/chat',
      { message: '你好，请记住：这是用于截图验证的上下文消息。' }, 240000);
    if (r1.status !== 200 || !((r1.json && r1.json.data) || r1.json || {}).sessionId) {
      console.log('  FAIL  首轮对话异常：HTTP ' + r1.status + ' ' + JSON.stringify(r1.json).slice(0, 160));
      process.exitCode = 2; return;
    }
    sid = ((r1.json && r1.json.data) || r1.json).sessionId;
    await req('POST', BASE + '/api/ai/workers/' + WID + '/chat',
      { message: '再回复一句：上下文消息管理弹窗可以编辑、移出、彻底删除、新增。' }, 240000);
    await req('POST', BASE + '/api/ai/workers/' + WID + '/chat',
      { message: '第三轮：多选批量移出 / 批量删除也用这棵时间线上的行。' }, 240000);

    browser = await H.launch();
    const opened = await H.openApp(browser, BASE, WID);
    const page = opened.page;

    // 用量悬停窗体里才有「上下文消息」按钮
    await page.hover('#ctxGauge');
    await page.waitForTimeout(400);
    await page.click('.ctx-msgs-btn');
    await page.waitForFunction(
      () => {
        const m = document.getElementById('ctxMsgsModal');
        return !!m && !m.hidden &&
          m.querySelectorAll('.cmm-list .cmm-row').length > 0;
      }, null, { timeout: 15000 }
    );
    await page.waitForTimeout(500);

    // 新增小窗（2026-10-09 起收进二级弹出框）：点头部「新增」→ 拍一张 →
    // 顺手量一下角色下拉 / 正文输入 / 提交钮的实际几何（确认没有互相挤压），再取消收口。
    await page.click('#ctxMsgsModal .cmm-head-add');
    await page.waitForSelector('#cmmAddModal.active', { timeout: 5000 });
    await page.waitForTimeout(300);
    const addRects = await page.evaluate(() => {
      const pick = sel => {
        const el = document.querySelector(sel);
        if (!el) return null;
        const r = el.getBoundingClientRect();
        return { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) };
      };
      return {
        box: pick('#cmmAddModal .cmm-add-modal-box'),
        role: pick('#cmmAddModal .cmm-add-role'),
        text: pick('#cmmAddModal .cmm-add-text'),
        cancel: pick('#cmmAddModal .cmm-add-cancel'),
        btn: pick('#cmmAddModal .cmm-add-btn')
      };
    });
    console.log('[shot] 新增小窗几何：' + JSON.stringify(addRects));
    const addModalPath = require('path').join(OUT_DIR, 'ctx_msgs_add_modal_shot.png');
    await page.screenshot({ path: addModalPath, fullPage: false });
    console.log('[shot] 新增小窗截图 → ' + addModalPath);
    await page.click('#cmmAddModal .cmm-add-cancel');
    await page.waitForTimeout(200);

    // 诊断：时间线行控件的实际几何
    const rects = await page.evaluate(() => {
      const pick = sel => {
        const el = document.querySelector(sel);
        if (!el) return null;
        const r = el.getBoundingClientRect();
        return { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) };
      };
      return {
        rail: pick('#ctxMsgsModal .cmm-rail'),
        dot: pick('#ctxMsgsModal .cmm-dot'),
        main: pick('#ctxMsgsModal .cmm-main'),
        selbar: pick('#ctxMsgsModal .cmm-sel-bar')
      };
    });
    console.log('[shot] 几何：' + JSON.stringify(rects));

    // 时间线的竖线是 ::before 画的，getBoundingClientRect 取不到它 —— 这里单独量一次：
    // 头尾两个圆点各画一段线，取第一段的高度与位置，确认它真的从圆点下方延到行底。
    const seam = await page.evaluate(() => {
      const rail = document.querySelector('#ctxMsgsModal .cmm-rail');
      if (!rail) return null;
      const before = getComputedStyle(rail, '::before');
      return { display: before.display, top: before.top, bottom: before.bottom, width: before.width, bg: before.backgroundImage.slice(0, 60) };
    });
    console.log('[shot] 时间线竖线 ::before = ' + JSON.stringify(seam));

    const listPath = require('path').join(OUT_DIR, 'ctx_msgs_shot.png');
    await page.screenshot({ path: listPath, fullPage: false });
    console.log('[shot] 列表视图截图 → ' + listPath);

    // 简洁模式（2026-10-09）：行默认折叠 —— 上面拍的列表视图就是简洁态。
    // 这里把第 1、2 行展开再拍一张（caret 转向、正文铺开、meta 与操作按钮仍在）。
    await page.evaluate(() => {
      const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
      if (rows[0]) rows[0].querySelector('.cmm-fold').click();
      if (rows[1]) rows[1].querySelector('.cmm-fold').click();
    });
    await page.waitForFunction(
      () => !!document.querySelector('#ctxMsgsModal .cmm-list .cmm-row:not(.cmm-row-collapsed)'),
      null, { timeout: 5000 }
    );
    await page.waitForTimeout(250);
    const foldedPath = require('path').join(OUT_DIR, 'ctx_msgs_expanded_shot.png');
    await page.screenshot({ path: foldedPath, fullPage: false });
    console.log('[shot] 展开态截图 → ' + foldedPath);
    await page.evaluate(() => {
      document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row:not(.cmm-row-collapsed) .cmm-fold')
        .forEach(f => f.click());
    });
    await page.waitForTimeout(200);

    // 多选态：勾两行 + 点一次「彻底删除选中」进武装态（选择条 + 实心红按钮都要看得见）
    await page.evaluate(() => {
      const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
      if (rows[1]) rows[1].querySelector('.cmm-check').click();
      if (rows[2]) rows[2].querySelector('.cmm-check').click();
    });
    await page.click('#ctxMsgsModal .cmm-sel-del');
    await page.waitForTimeout(300);
    const selPath = require('path').join(OUT_DIR, 'ctx_msgs_select_shot.png');
    await page.screenshot({ path: selPath, fullPage: false });
    console.log('[shot] 多选态截图 → ' + selPath);
    await page.click('#ctxMsgsModal .cmm-sel-clear');
    await page.waitForTimeout(200);

    // 进入第一行编辑态，拍一张编辑态（textarea + 保存/取消）
    await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      row.querySelector('.cmm-ops button:nth-child(1)').click(); // 编辑
    });
    await page.waitForSelector('#ctxMsgsModal .cmm-row-editing textarea', { timeout: 5000 });
    await page.waitForTimeout(300);
    const editPath = require('path').join(OUT_DIR, 'ctx_msgs_edit_shot.png');
    await page.screenshot({ path: editPath, fullPage: false });
    console.log('[shot] 编辑态截图 → ' + editPath);

    // ── 运行中那一屏：开一轮吊住模型的对话，在**真在跑**的时候悬停用量面板 ──
    // 用户报的就是这一屏（原来那两枚在这时是禁用的）。截图自带判据：提示那一行若还写着
    // 「本轮结束后再压」，说明拿到的是改之前的页面。
    await page.evaluate(() => {
      const m = document.getElementById('ctxMsgsModal');
      if (m) m.classList.remove('active');
    });
    await page.fill('#chatInput', '运行中面板截图 SLOW 请慢慢回答');
    await page.click('#btnSend');
    let busy = false;
    for (let i = 0; i < 80; i++) {
      busy = await page.evaluate(() => !!(window.S && window.S.busy));
      if (busy) break;
      await page.waitForTimeout(150);
    }
    await page.hover('#ctxGauge');
    await page.waitForTimeout(400);
    const busyPath = require('path').join(OUT_DIR, 'ctx_msgs_busy_shot.png');
    await page.screenshot({ path: busyPath, fullPage: false });
    console.log('[shot] 运行中面板截图 → ' + busyPath);
    const busyInfo = await page.evaluate(() => {
      const c = document.querySelector('#ctxGaugePop .ctx-compact-btn:not(.ctx-msgs-btn)');
      const m = document.querySelector('#ctxGaugePop .ctx-msgs-btn');
      const hint = document.querySelector('#ctxGaugePop .ctx-compact-hint');
      return {
        busy: !!(window.S && window.S.busy),
        compactDisabled: c ? !!c.disabled : null,
        msgsDisabled: m ? !!m.disabled : null,
        hint: hint ? hint.textContent : ''
      };
    });
    console.log('[shot] 运行中面板状态：' + JSON.stringify(busyInfo));
    if (!busyInfo.busy || busyInfo.compactDisabled || busyInfo.msgsDisabled) {
      console.log('  FAIL  这一屏没拍成「运行中且两枚可用」：' + JSON.stringify(busyInfo));
      process.exitCode = 2;
    }
    // 等这一轮收口再退出：不然干净的收尾日志里会混着「任务被服务停掉」的噪音。
    for (let i = 0; i < 200; i++) {
      if (!(await page.evaluate(() => !!(window.S && window.S.busy)))) break;
      await page.waitForTimeout(300);
    }

    console.log('[shot] OK');
  } catch (e) {
    console.log('  FAIL  截图异常：' + (e && e.stack ? e.stack : e));
    process.exitCode = 2;
  } finally {
    if (browser) await browser.close().catch(() => {});
  }
})();
