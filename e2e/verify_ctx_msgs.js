// 断言：用量面板「上下文消息管理」那一族（编辑 / 移出 / 彻底删除 / 新增 / 多选批量 / 整表去首尾空白）
// 在真浏览器 + 真进程下全链路可用，并且每个写操作都真的改写 messages 表、重算面板读数（不是假按钮）。
//
// 为什么必须真 DOM + 真进程（而不是只靠单元测试）：
//   ① 数据是真的：消息由 `POST /chat` 走真调度器 + 真（假）模型造出来并落库，不是夹具里塞的；
//   ② 接线是真的：弹窗按钮 → api() → 六个后端端点 → DAO 改 messages → refreshManualReading
//      重写面板读数。哪一段断链（按钮没绑、端点没注册、回包 changed=0 不重算），只有端到端才看得出来；
//   ③ 删除语义是真的：软移出（可放回）与彻底删除（二次确认 confirm=true）两条路径分别验证；
//   ④ 多选是真的：勾选集合住在 DOM 里，批量动作与选择条读数只有真页面才连得起来（单测测不到勾选态）。
//
// 行数预算（HTTP 段是破坏性的，必须算够）：4 轮真对话 = 8 行可牺牲的行，
// 新增 1 → 移出 1 → 批量移出 2+1 → 单条删除 1 → 批量删除 2，收尾剩 2 行供浏览器段用。
//
// 断言清单（HTTP 段为确定性主干，浏览器段验证入口与交互）：
//   PRE* 前置：四轮真对话落出库、回含 sessionId、上下文清单 ≥6 条
//   A*   编辑：changed>=1 + 重读后原文真的变了
//   B*   新增：changed>=1 + 清单里出现 source=manual 的行（不产生聊天气泡）
//   C*   移出：单条与批量两种；批量 changed 必须等于点名条数（不是「删到了就算一次」）
//   D*   彻底删除：无 confirm 一律 400（单条与批量各验一次）；带 confirm=true 才 changed>=1 + 清单里消失
//   E*   浏览器：按钮存在、弹窗打开并列出消息、编辑/新增（二级弹出框，2026-10-09）/移出/两段式删除、
//        多选批量两条路径、导出 .txt 下载的 UI 行为都成立；E25~E31 是「清空空正文」
//        （2026-10-13 裁定：不看勾选、只删 trim() 后为空的行、走彻底删除同一个端点）、
//        E32 是这五枚的 IDEA 形状、E33 是批量武装态互斥、E34/E35 是 IDEA 形状扩到整族
//        （头部 / 行级 / 小窗与选择条同一份量，行级与批量的后果色同源，2026-10-13 第二次裁定）、
//        E36 是行级武装态比常驻态多出的那层底、E37 是编辑行那两枚（只有点进编辑态才在 DOM 上）、
//        E39~E42 是「去首尾空白」（2026-10-13 按图指示：同样不看勾选、按内容判，但走编辑那一路，
//        一条行都不删，整行都是空白的刻意留给「清空空正文」）。
//   G*   浏览器：**运行中**那两枚（手动压缩 / 上下文消息）照样可用（2026-10-08 用户裁定「立即生效」）
//   F*   全程应用侧 console.error / pageerror 为 0
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');
const fs = require('fs');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

const results = [];

function check(name, ok, detail) {
  return H.check(results, name, ok, detail);
}

// 忙态探针一律读 window.S.busy（splits 里 `window.S = S` 是常态导出，不是调试开关）：
// 用 chatStatus 的文案猜「在不在跑」会把「刚点发送还没起流」与「已收口」都算成同一种。
async function busyOn(page) {
  return page.evaluate(() => !!(window.S && window.S.busy));
}

async function waitBusy(page, maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    if (await busyOn(page)) return true;
    await page.waitForTimeout(150);
  }
  return false;
}

async function waitIdle(page, maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    if (!(await busyOn(page))) return true;
    await page.waitForTimeout(300);
  }
  return false;
}

// 发一条会吊住模型的一轮：假模型对含 SLOW 的提问走 1.5s/token × 6 ≈ 9s（e2e/fake_llm.js）。
async function sendSlowRound(page, text) {
  await page.fill('#chatInput', text + ' SLOW 请慢慢回答');
  await page.click('#btnSend');
}

async function req(method, url, body, timeoutMs) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs || 30000);
  try {
    const r = await fetch(url, {
      method,
      signal: ctrl.signal,
      headers: body ? { 'Content-Type': 'application/json' } : undefined,
      body: body ? JSON.stringify(body) : undefined
    });
    const text = await r.text();
    let json = null;
    try {
      json = JSON.parse(text);
    } catch (e) {
      /* 交给调用方看 status + 原文 */
    }
    return { status: r.status, json, raw: text };
  } finally {
    clearTimeout(timer);
  }
}

function ctxMsgsUrl(sid) {
  return BASE + '/api/ai/workers/' + WID + '/context-messages?sessionId=' + encodeURIComponent(sid || '');
}
function ctxMsgPost(action) {
  return BASE + '/api/ai/workers/' + WID + '/context-message-' + action;
}

async function chat(message) {
  return req('POST', BASE + '/api/ai/workers/' + WID + '/chat', { message }, 240000);
}

function sidOf(r) {
  const d = (r && r.json) || {};
  const data = d.data || d;
  return data && data.sessionId;
}

// 重读一份「在上下文里」的清单，顺手把 data 段落抛给调用方。
async function listCtx(sid) {
  const r = await req('GET', ctxMsgsUrl(sid));
  const d = (r.json || {}).data;
  return (d && d.items) || [];
}

// ── 确定性主干：直接打五个端点，逐条核对「真的落库 + 读数重写」──
async function preflight() {
  const r1 = await chat('你好，请记住这句话：测试上下文消息管理。');
  check('PRE1 首轮对话 200', r1.status === 200, 'HTTP ' + r1.status + ' ' + (r1.raw || '').slice(0, 160));
  const sid = sidOf(r1);
  check('PRE2 回包含 sessionId', !!sid, 'sessionId=' + sid);
  if (!sid) return { sid: null };

  const r2 = await chat('再回复一句：上下文消息管理弹窗可用。');
  check('PRE3 次轮对话 200', r2.status === 200, 'HTTP ' + r2.status);

  // 批量段是破坏性的（移出 3 条 + 删除 3 条），先多落两轮对话把可牺牲的行垫够。
  let extraOK = true;
  for (const m of ['第三轮：批量段要用的行。', '第四轮：再垫一行。']) {
    const rx = await chat(m);
    if (rx.status !== 200) extraOK = false;
  }
  check('PRE4 补两轮对话（给批量段垫够可牺牲的行）', extraOK, '');

  const items0 = await listCtx(sid);
  check('PRE5 上下文消息清单 ≥6 条（四轮对话 = 8 行）', items0.length >= 6, 'count=' + items0.length);
  if (items0.length < 6) return { sid: null };

  const firstId = items0[0].id;
  const marker = '【已编辑】' + Date.now();

  // ── A：编辑 ──
  const upd = await req('POST', ctxMsgPost('update'), { sessionId: sid, id: firstId, content: marker });
  const ud = (upd.json || {}).data;
  check('A1 编辑回包 changed>=1', !!(ud && ud.changed >= 1),
    JSON.stringify(ud && { changed: ud.changed, blocked: ud.blocked, blockedText: ud.blockedText }));
  const edited = (await listCtx(sid)).filter(x => x.id === firstId)[0];
  check('A2 重读后原文真的更新了', !!(edited && edited.content === marker),
    JSON.stringify(edited && { content: (edited.content || '').slice(0, 40) }));

  // ── B：新增 ──
  const newContent = '新增的手动上下文消息 ' + Date.now();
  const add = await req('POST', ctxMsgPost('add'), { sessionId: sid, role: 'user', content: newContent });
  const ad = (add.json || {}).data;
  check('B1 新增回包 changed>=1', !!(ad && ad.changed >= 1), JSON.stringify(ad && { changed: ad.changed }));
  const added = (await listCtx(sid)).filter(x => x.source === 'manual')[0];
  check('B2 清单里出现 source=manual 的手动录入行', !!added && added.content === newContent,
    JSON.stringify(added && { source: added.source, content: (added.content || '').slice(0, 30) }));
  if (!added) return { sid: null };

  // ── C：软移出（单条 + 批量）──
  const rem = await req('POST', ctxMsgPost('remove'), { sessionId: sid, ids: [added.id] });
  const rd = (rem.json || {}).data;
  check('C1 单条移出回包 changed>=1', !!(rd && rd.changed >= 1), JSON.stringify(rd && { changed: rd.changed }));
  check('C2 移出后的行离开「在上下文」清单', !(await listCtx(sid)).some(x => x.id === added.id), '');

  // 批量移出：点名 2 条，回包 changed 必须**等于 2**（不是「有一条删到了就返回 1」）
  const items1 = await listCtx(sid);
  const batchRemoveIds = [items1[1].id, items1[2].id];
  const remB = await req('POST', ctxMsgPost('remove'), { sessionId: sid, ids: batchRemoveIds });
  const rb = (remB.json || {}).data;
  check('C3 批量移出 2 条回包 changed===2', !!(rb && rb.changed === 2),
    JSON.stringify(rb && { changed: rb.changed, kept: rb.kept }));
  const afterRemove = await listCtx(sid);
  check('C4 被批量移出的 2 条都离开清单', !batchRemoveIds.some(id => afterRemove.some(x => x.id === id)),
    'count=' + afterRemove.length);

  // 一批里混着「已移出的 id」：真移出的条数照实报（部分命中不整批失败）
  const liveId = afterRemove[0].id;
  const remMix = await req('POST', ctxMsgPost('remove'), { sessionId: sid, ids: [batchRemoveIds[0], liveId] });
  const rm = (remMix.json || {}).data;
  check('C5 批量里混已移出的 id：只算真移出的 1 条', !!(rm && rm.changed === 1),
    JSON.stringify(rm && { changed: rm.changed, blocked: rm.blocked }));

  // ── D：彻底删除（两段式：无 confirm 拒、带 confirm 才删）──
  const delNo = await req('POST', ctxMsgPost('delete'), { sessionId: sid, id: firstId });
  check('D1 单条无 confirm=true 一律 400 拒绝', delNo.status === 400, 'HTTP ' + delNo.status);

  const beforeSingle = await listCtx(sid);
  const victim = beforeSingle.filter(x => x.id !== firstId)[0];
  const del = await req('POST', ctxMsgPost('delete'), { sessionId: sid, id: victim.id, confirm: true });
  const dd = (del.json || {}).data;
  check('D2 单条带 confirm=true 彻底删除 changed>=1', !!(dd && dd.changed >= 1), JSON.stringify(dd && { changed: dd.changed }));
  check('D3 删除后的行不在上下文清单（不可逆）', !(await listCtx(sid)).some(x => x.id === victim.id), '');

  // 批量删除：无 confirm 同样 400；带 confirm 一次删 2 条且 changed===2
  const afterSingle = await listCtx(sid);
  const batchDelIds = [afterSingle[0].id, afterSingle[1].id];
  const delBNo = await req('POST', ctxMsgPost('delete'), { sessionId: sid, ids: batchDelIds });
  check('D4 批量无 confirm=true 同样 400 拒绝', delBNo.status === 400, 'HTTP ' + delBNo.status);
  const delB = await req('POST', ctxMsgPost('delete'), { sessionId: sid, ids: batchDelIds, confirm: true });
  const db = (delB.json || {}).data;
  check('D5 批量删除 2 条回包 changed===2', !!(db && db.changed === 2),
    JSON.stringify(db && { changed: db.changed, kept: db.kept }));
  const afterBatchDel = await listCtx(sid);
  check('D6 批量删掉的 2 条都不在清单（不可逆）', !batchDelIds.some(id => afterBatchDel.some(x => x.id === id)),
    'count=' + afterBatchDel.length);

  // 读数重写：编辑/新增/删除都走了 refreshManualReading，回包里这一格必须是 true
  const anyReadingUpdated = !!(ud && ud.readingUpdated) || !!(ad && ad.readingUpdated) || !!(dd && dd.readingUpdated)
    || !!(db && db.readingUpdated) || !!(rb && rb.readingUpdated);
  check('E1 至少一个写操作回包 readingUpdated=true（面板读数被重写）', anyReadingUpdated,
    JSON.stringify({ upd: ud && ud.readingUpdated, add: ad && ad.readingUpdated, del: dd && dd.readingUpdated, delB: db && db.readingUpdated }));

  return { sid };
}

// ── 浏览器段的小工具（都作用在 #ctxMsgsModal 上）──
async function uiRowCount(page) {
  return page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length);
}

// 新增走二级弹出框（2026-10-09）：点头部「新增」→ 小窗弹出 → 填正文 → 提交 →
// 清单出现该行（提交即收口，小窗自动关闭）。
async function uiAdd(page, text) {
  await page.click('#ctxMsgsModal .cmm-head-add');
  await page.waitForSelector('#cmmAddModal.active', { timeout: 5000 });
  await page.fill('#cmmAddModal .cmm-add-text', text);
  await page.click('#cmmAddModal .cmm-add-btn');
  await page.waitForFunction(
    t => (document.querySelector('#ctxMsgsModal .cmm-list') || {}).textContent.indexOf(t) >= 0,
    text,
    { timeout: 15000 }
  );
}

// 勾选正文里含 text 的那些行（点 checkbox 会触发 change，与真人操作同一条路径）。
async function uiCheckByText(page, text) {
  await page.evaluate(t => {
    const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
    for (const r of rows) {
      if (r.textContent.indexOf(t) >= 0) {
        const cb = r.querySelector('.cmm-check');
        if (cb && !cb.checked) cb.click();
      }
    }
  }, text);
}

async function uiSelInfo(page) {
  return page.evaluate(() => {
    const el = document.querySelector('#ctxMsgsModal .cmm-sel-info');
    return el ? el.textContent : null;
  });
}

(async () => {
  if (!BASE || !WID) {
    console.log('[e2e] 用法：node verify_ctx_msgs.js <workerId>');
    process.exitCode = 2;
    return;
  }

  let browser = null;
  let crashed = false;
  let pre = null;
  try {
    pre = await preflight();
  } catch (e) {
    console.log('  FAIL  前置异常：' + (e && e.stack ? e.stack : e));
    crashed = true;
  }

  if (crashed || !pre || !pre.sid) {
    console.log('  前置未通过：没跑出真实上下文消息，跳过浏览器段（原因见上面 PRE*）');
    await H.finish(results, null, 2);
    return;
  }

  try {
    browser = await H.launch();
    const opened = await H.openApp(browser, BASE, WID);
    const page = opened.page;

    // 用量悬停窗体里才有「上下文消息」按钮（与 §9 同族），先 hover 把它亮出来。
    await page.hover('#ctxGauge');
    await page.waitForTimeout(350);
    const hasBtn = await page.evaluate(() => !!document.querySelector('.ctx-msgs-btn'));
    check('E2 用量面板存在「上下文消息」按钮', hasBtn, '');
    if (!hasBtn) { await H.finish(results, browser); return; }
    await page.click('.ctx-msgs-btn');
    await page.waitForFunction(
      () => {
        const m = document.getElementById('ctxMsgsModal');
        return !!m && !m.hidden && m.querySelectorAll('.cmm-list .cmm-row').length > 0;
      },
      null,
      { timeout: 15000 }
    );
    const rowCount0 = await uiRowCount(page);
    check('E3 弹窗打开并列出上下文消息', rowCount0 >= 2, 'rows=' + rowCount0);

    // ── 编辑交互：对第一行点编辑 → 改正文 → 保存 → 列表出现新文案 ──
    const editMarker = '【浏览器编辑】' + Date.now();
    await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      row.querySelector('.cmm-ops button:nth-child(1)').click(); // 编辑
    });
    await page.waitForSelector('#ctxMsgsModal .cmm-row-editing textarea', { timeout: 5000 });
    await page.fill('#ctxMsgsModal .cmm-row-editing textarea', editMarker);
    await page.evaluate(() => {
      document.querySelector('#ctxMsgsModal .cmm-row-editing .cmm-edit-ops button:nth-child(1)').click(); // 保存
    });
    await page.waitForFunction(
      t => (document.querySelector('#ctxMsgsModal .cmm-list') || {}).textContent.indexOf(t) >= 0,
      editMarker,
      { timeout: 15000 }
    );
    check('E4 浏览器内编辑后列表出现新原文', true, 'marker=' + editMarker.slice(0, 24));

    // ── 新增交互（2026-10-09 起走二级弹出框）：壳子行为 → 空正文拦截 → 真提交 ──
    const headBtns = await page.evaluate(() => ({
      inline: !!document.querySelector('#ctxMsgsModal .cmm-add-bar'),
      add: !!document.querySelector('#ctxMsgsModal .cmm-head-add'),
      exp: !!document.querySelector('#ctxMsgsModal .cmm-head-export')
    }));
    check('E5a 内联新增条已从主弹窗移除，头部挂上新增/导出两枚入口',
      !headBtns.inline && headBtns.add && headBtns.exp, JSON.stringify(headBtns));

    await page.click('#ctxMsgsModal .cmm-head-add');
    await page.waitForSelector('#cmmAddModal.active', { timeout: 5000 });
    check('E5b 点头部「新增」弹出二级新增窗', true, '');
    check('E5c 新增窗里有角色下拉与正文输入', (await page.evaluate(() =>
      !!document.querySelector('#cmmAddModal .cmm-add-role') && !!document.querySelector('#cmmAddModal .cmm-add-text')
    )), '');
    check('E5d 新增窗层级在主弹窗之上（遮罩盖得住）', (await page.evaluate(() => {
      const z = getComputedStyle(document.getElementById('cmmAddModal')).zIndex;
      return Number(z) > Number(getComputedStyle(document.getElementById('ctxMsgsModal')).zIndex);
    })), '');

    await page.click('#cmmAddModal .cmm-add-cancel');
    await page.waitForFunction(() => !document.querySelector('#cmmAddModal.active'), null, { timeout: 5000 });
    check('E5e 点「取消」新增窗关闭', true, '');

    await page.click('#ctxMsgsModal .cmm-head-add');
    await page.waitForSelector('#cmmAddModal.active', { timeout: 5000 });
    await page.click('#cmmAddModal .cmm-add-btn');   // 空正文提交
    check('E5f 空正文提交被拦（小窗仍开且提示非空）', (await page.evaluate(() => {
      const m = document.getElementById('cmmAddModal');
      const sub = document.querySelector('#cmmAddModal .cmm-add-sub');
      return m.classList.contains('active') && !!sub && sub.textContent.length > 0;
    })), (await page.evaluate(() => (document.querySelector('#cmmAddModal .cmm-add-sub') || {}).textContent)));
    // 收口小窗再走真提交：小窗是全屏遮罩，开着时点主弹窗头部的「新增」会被它拦下（真机 e2e 实测）。
    await page.click('#cmmAddModal .cmm-add-cancel');
    await page.waitForFunction(() => !document.querySelector('#cmmAddModal.active'), null, { timeout: 5000 });

    const addMarker = '【浏览器新增】' + Date.now();
    await uiAdd(page, addMarker);
    check('E5g 提交成功后新增窗自动收口', (await page.evaluate(() =>
      !document.querySelector('#cmmAddModal.active')
    )), '');
    const rowCount1 = await uiRowCount(page);
    check('E5 浏览器内新增后列表多一行', rowCount1 === rowCount0 + 1, 'before=' + rowCount0 + ' after=' + rowCount1);

    // ── 移出交互：对新增那一行点移出 → 行数 -1 ──
    await page.evaluate(t => {
      const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
      for (const row of rows) {
        if (row.textContent.indexOf(t) >= 0) {
          row.querySelector('.cmm-ops button:nth-child(2)').click(); // 移出
          break;
        }
      }
    }, addMarker);
    await page.waitForFunction(
      (args) => {
        const t = args[0], n = args[1];
        const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
        const still = Array.prototype.some.call(rows, r => r.textContent.indexOf(t) >= 0);
        return !still && rows.length === n - 1;
      },
      [addMarker, rowCount1],
      { timeout: 15000 }
    );
    const rowCount2 = await uiRowCount(page);
    check('E6 浏览器内移出后列表少一行', rowCount2 === rowCount1 - 1, 'before=' + rowCount1 + ' after=' + rowCount2);

    // ── 彻底删除两段式：点「彻底删除」→ 文案变「确认删除？」→ 再点一次 → 行消失 ──
    // 取当前列表第一行（移出之后还在上下文里的最老一条）做删除目标。
    const delTarget = await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      return row ? row.textContent.slice(0, 24) : null;
    });
    check('E7 有可删除的目标行', !!delTarget, 'target=' + delTarget);
    if (delTarget) {
      await page.evaluate(() => {
        const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
        row.querySelector('.cmm-ops button:nth-child(3)').click(); // 彻底删除（第一段：武装）
      });
      await page.waitForFunction(
        () => {
          const armed = document.querySelector('#ctxMsgsModal .cmm-del-armed');
          return !!armed && armed.textContent.indexOf('确认删除') >= 0;
        },
        null,
        { timeout: 5000 }
      );
      check('E8 第一段点完出现「确认删除？」武装态', true, '');
      // 互斥的另一半：单行武装时批量那枚不许也是武装态（两枚同屏时谁也说不清点的是哪一条）
      check('E8b 单行武装时批量按钮不是武装态（两者互斥）',
        (await page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-sel-armed').length)) === 0, '');
      const rowCountBeforeDel = await uiRowCount(page);
      await page.evaluate(() => {
        const armed = document.querySelector('#ctxMsgsModal .cmm-del-armed');
        if (armed) { const row = armed.closest('.cmm-row'); row.querySelector('.cmm-ops button:nth-child(3)').click(); }
      });
      await page.waitForFunction(
        n => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length === n - 1,
        rowCountBeforeDel,
        { timeout: 15000 }
      );
      const rowCountAfterDel = await uiRowCount(page);
      check('E9 第二段确认后该行从上下文消失', rowCountAfterDel === rowCountBeforeDel - 1,
        'before=' + rowCountBeforeDel + ' after=' + rowCountAfterDel);
    }

    // ── 简洁模式（2026-10-09 用户裁定）：行**默认折叠**成一行 meta，点 caret / meta 空白处
    //    展开正文；折叠行的操作按钮（长在 meta 里）必须仍然可见可点。编辑行强制展开。──
    check('E9b 简洁模式默认折叠：所有行都是折叠态且正文不可见', (await page.evaluate(() => {
      const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
      if (!rows.length) return false;
      for (const r of rows) {
        if (!r.classList.contains('cmm-row-collapsed')) return 'not-collapsed';
        const pre = r.querySelector('.cmm-text');
        if (!pre || pre.offsetParent !== null) return 'pre-visible';
      }
      return true;
    })), '');
    await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      row.querySelector('.cmm-fold').click();
    });
    await page.waitForFunction(
      () => {
        const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
        return row && !row.classList.contains('cmm-row-collapsed');
      },
      null, { timeout: 5000 }
    );
    check('E9c 点 caret 展开：正文可见', (await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      const pre = row.querySelector('.cmm-text');
      return !!pre && pre.offsetParent !== null;
    })), '');
    check('E9d 操作组长在 meta 行内（不再孤悬卡片底）', (await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      return !!row.querySelector('.cmm-meta .cmm-ops') && !row.querySelector('.cmm-main > .cmm-ops');
    })), '');
    // 再点一次折回；折叠行的操作按钮仍可见（折叠藏正文不藏操作）
    await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      row.querySelector('.cmm-fold').click();
    });
    await page.waitForSelector('#ctxMsgsModal .cmm-row-collapsed', { timeout: 5000 });
    check('E9e 再点 caret 折回：正文藏起、操作按钮仍可见', (await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      if (!row.classList.contains('cmm-row-collapsed')) return false;
      const pre = row.querySelector('.cmm-text');
      const ops = row.querySelector('.cmm-meta .cmm-ops');
      return !!pre && pre.offsetParent === null && !!ops && ops.offsetParent !== null;
    })), '');
    // meta 空白处（角色芯片）点一下也是折叠开关：点一下应当展开
    await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      row.querySelector('.cmm-role').click();
    });
    await page.waitForFunction(
      () => {
        const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
        return row && !row.classList.contains('cmm-row-collapsed');
      },
      null, { timeout: 5000 }
    );
    check('E9f 点 meta 空白处：折叠态解除（展开）', true, '');

    // ── 多选批量：勾选 → 选择条读数 → 批量移出 ──
    const batchA1 = '【批量移出A】' + Date.now();
    const batchA2 = '【批量移出B】' + Date.now();
    await uiAdd(page, batchA1);
    await uiAdd(page, batchA2);
    const rowCount3 = await uiRowCount(page);

    // 未勾选时三枚按钮必须点不动（而不是点了才弹一句「先勾选」）
    const idleDisabled = await page.evaluate(() => {
      const ids = ['.cmm-sel-clear', '.cmm-sel-remove', '.cmm-sel-del'];
      return ids.every(s => {
        const b = document.querySelector('#ctxMsgsModal ' + s);
        return !!b && b.disabled;
      });
    });
    check('E10 未勾选时三枚批量按钮都不可用', idleDisabled, '');
    check('E11 未勾选时选择条读数为「未选中」', (await uiSelInfo(page)) === '未选中', 'info=' + await uiSelInfo(page));

    await uiCheckByText(page, batchA1);
    await uiCheckByText(page, batchA2);
    const checkedN = await page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-check:checked').length);
    check('E12 勾选 2 行后选择条读数为「已选 2 条」', checkedN === 2 && (await uiSelInfo(page)) === '已选 2 条',
      'checked=' + checkedN + ' info=' + await uiSelInfo(page));
    const enabledNow = await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-sel-remove');
      return !!b && !b.disabled;
    });
    check('E13 勾选后批量移出按钮可用', enabledNow, '');

    await page.click('#ctxMsgsModal .cmm-sel-remove');
    await page.waitForFunction(
      n => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length === n - 2,
      rowCount3,
      { timeout: 15000 }
    );
    const afterBatchRemove = await uiRowCount(page);
    check('E14 批量移出 2 条后列表少 2 行', afterBatchRemove === rowCount3 - 2,
      'before=' + rowCount3 + ' after=' + afterBatchRemove);
    check('E15 批量移出后选择条与勾选态被清空',
      (await uiSelInfo(page)) === '未选中'
      && (await page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-check:checked').length)) === 0,
      'info=' + await uiSelInfo(page));

    // ── 多选批量：全选 → 批量彻底删除（两段式）──
    const batchB1 = '【批量删除A】' + Date.now();
    const batchB2 = '【批量删除B】' + Date.now();
    await uiAdd(page, batchB1);
    await uiAdd(page, batchB2);
    const rowCount4 = await uiRowCount(page);

    await uiCheckByText(page, batchB1);
    await uiCheckByText(page, batchB2);
    await page.click('#ctxMsgsModal .cmm-sel-del');   // 第一段：武装（文案换成「确认删除选中的 N 条？」）
    await page.waitForFunction(
      () => {
        const b = document.querySelector('#ctxMsgsModal .cmm-sel-armed');
        return !!b && b.textContent.indexOf('确认删除') >= 0;
      },
      null,
      { timeout: 5000 }
    );
    check('E16 批量删除第一段出现「确认删除选中的 N 条？」武装态', true,
      await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-sel-armed').textContent));
    // 武装态必须与单行那枚区分开：此刻行内不该出现 .cmm-del-armed（两枚同屏谁都不清点的是哪条）
    check('E17 批量武装时行内不出现单行武装态（两者互斥）',
      (await page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-row .cmm-del-armed').length)) === 0, '');

    await page.click('#ctxMsgsModal .cmm-sel-del');   // 第二段：真删
    await page.waitForFunction(
      n => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length === n - 2,
      rowCount4,
      { timeout: 15000 }
    );
    const afterBatchDel = await uiRowCount(page);
    check('E18 批量确认后 2 行从上下文消失', afterBatchDel === rowCount4 - 2,
      'before=' + rowCount4 + ' after=' + afterBatchDel);

    // ── 全选 / 清空选择 ──
    await page.evaluate(() => { document.querySelector('#ctxMsgsModal .cmm-sel-all').click(); });
    await page.waitForTimeout(200);
    const selInfoAll = await uiSelInfo(page);
    const checkedAll = await page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-check:checked').length);
    check('E19 全选勾上全部行且读数与行数一致', checkedAll === afterBatchDel && selInfoAll === '已选 ' + afterBatchDel + ' 条',
      'checked=' + checkedAll + ' rows=' + afterBatchDel + ' info=' + selInfoAll);

    await page.evaluate(() => { document.querySelector('#ctxMsgsModal .cmm-sel-clear').click(); });
    await page.waitForTimeout(200);
    const checkedNone = await page.evaluate(() => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-check:checked').length);
    check('E20 清空选择后勾选态与读数都归零', checkedNone === 0 && (await uiSelInfo(page)) === '未选中',
      'checked=' + checkedNone + ' info=' + await uiSelInfo(page));

    // 选中态的行必须看得见（.cmm-row-selected 是「状态性边框」的唯一来源）
    await page.evaluate(() => {
      const cb = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row .cmm-check');
      if (cb && !cb.checked) cb.click();
    });
    await page.waitForTimeout(150);
    const selVisual = await page.evaluate(() => {
      const r = document.querySelector('#ctxMsgsModal .cmm-row-selected');
      if (!r) return null;
      const cs = getComputedStyle(r.querySelector('.cmm-main'));
      return { border: cs.borderTopColor, bg: cs.backgroundColor };
    });
    check('E21 勾选后该行有可见的选中样式（不是无样式的钩子类）',
      !!selVisual && selVisual.border !== 'rgba(0, 0, 0, 0)', JSON.stringify(selVisual));

    // ── 时间线圆点 = 勾选的第二入口（2026-10-13 用户裁定）＋ caret 折叠态要画得出来 ──
    // E21 刚用勾选框勾上第一行：先点它的圆点，必须「取消勾选」—— 两个入口共用一份勾选集，
    // 点圆点变复选（勾上→再点没勾上）才证得同一条状态，而不是各勾各的。
    const dotIdx = await page.evaluate(() => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      const i = rows.findIndex(r => r.querySelector('.cmm-check:checked'));
      if (i >= 0) rows[i].querySelector('.cmm-dot').click();
      return i;
    });
    await page.waitForTimeout(150);
    // 判据与 E21 量同一行：按点之前记下的行号取行。
    const dotState = await page.evaluate((i) => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      const r = rows[i];
      if (!r) return null;
      const cb = r.querySelector('.cmm-check');
      return {
        checked: !!cb && cb.checked,
        rowSelected: r.classList.contains('cmm-row-selected'),
        info: document.querySelector('#ctxMsgsModal .cmm-sel-info').textContent,
        anyChecked: document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-check:checked').length
      };
    }, dotIdx);
    check('E21b 点圆点即取消勾选：框/行边框/读数三处同步归零（与勾选框同一入口）',
      !!dotState && dotState.checked === false && dotState.rowSelected === false
      && dotState.info === '未选中' && dotState.anyChecked === 0,
      JSON.stringify(dotState));
    await page.evaluate((i) => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      rows[i].querySelector('.cmm-dot').click();   // 再点回来，留给 E21c 量选中环
    }, dotIdx);
    await page.waitForTimeout(200);
    const dotVisual = await page.evaluate((i) => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      const r = rows[i];
      if (!r) return null;
      const cs = getComputedStyle(r.querySelector('.cmm-dot'));
      return {
        checked: r.querySelector('.cmm-check').checked,
        shadow: cs.boxShadow,
        cursor: cs.cursor
      };
    }, dotIdx);
    check('E21c 圆点点出的勾选与勾选框同步，且选中环真的画在圆点上（box-shadow 非默认、cursor 手型）',
      !!dotVisual && dotVisual.checked === true
      && /rgba\(74,\s*158,\s*255/.test(dotVisual.shadow || '')
      && dotVisual.cursor === 'pointer', JSON.stringify(dotVisual));

    // caret 折叠态：旋转 + 提亮 + 淡底三者都要真的算出来（只挂类名不算样式生效）。
    // 先点、等 transition 跑完再量：同一任务里改完类名立刻 getComputedStyle，读到的还是
    // 过渡起点（恒等矩阵 + 透明底），那是量的时机错了，不是样式没写。
    await page.evaluate((i) => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      const r = rows[i];
      if (r && !r.classList.contains('cmm-row-collapsed')) r.querySelector('.cmm-fold').click();
    }, dotIdx);
    await page.waitForTimeout(400);
    const caretVisual = await page.evaluate((i) => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      const r = rows[i];
      if (!r) return null;
      const cs = getComputedStyle(r.querySelector('.cmm-fold'));
      return {
        collapsed: r.classList.contains('cmm-row-collapsed'),
        transform: cs.transform,
        bg: cs.backgroundColor,
        preHidden: r.querySelector('.cmm-text').offsetParent === null
      };
    }, dotIdx);
    await page.waitForTimeout(150);
    check('E21d caret 折叠态画得出来：▸ 旋转 + 淡底 + 正文确实不可见',
      !!caretVisual && caretVisual.collapsed === true
      && caretVisual.transform !== 'none' && caretVisual.transform !== 'matrix(1, 0, 0, 1, 0, 0)'
      && caretVisual.bg !== 'rgba(0, 0, 0, 0)' && caretVisual.preHidden === true,
      JSON.stringify(caretVisual));
    // 复原：展开回去，别把折叠态留给后面的导出段（E23 要从 .cmm-text 取锚点）。
    await page.evaluate((i) => {
      const rows = [...document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row')];
      const r = rows[i];
      if (r && r.classList.contains('cmm-row-collapsed')) r.querySelector('.cmm-fold').click();
      const cb = r.querySelector('.cmm-check');
      if (cb && cb.checked) cb.click();   // 勾选也复原，E25 之后的段按未勾选起步
    }, dotIdx);

    // ── 导出（2026-10-09）：头部「导出」→ 真 .txt 下载，文件里逐条可读、条数与清单一致 ──
    const exportRows = await uiRowCount(page);
    const exportAnchor = await page.evaluate(() => {
      const t = document.querySelector('#ctxMsgsModal .cmm-list .cmm-text');
      return t ? t.textContent.slice(0, 20) : null;
    });
    const dlPromise = page.waitForEvent('download', { timeout: 10000 });
    await page.click('#ctxMsgsModal .cmm-head-export');
    const dl = await dlPromise;
    const dlName = dl.suggestedFilename() || '';
    const dlPath = await dl.path();
    const exported = fs.readFileSync(dlPath, 'utf8');
    const entryCount = (exported.match(/^\[\d+\]/gm) || []).length;
    check('E22 导出触发 .txt 下载（文件名以 context-messages 开头）',
      /^context-messages-.*\.txt$/.test(dlName), 'filename=' + dlName);
    check('E23 导出文本含清单首行原文（导的是同一份名单）',
      !!exportAnchor && exported.indexOf(exportAnchor) >= 0, 'anchor=' + exportAnchor);
    check('E24 导出条目数与清单行数一致', entryCount === exportRows,
      'entries=' + entryCount + ' rows=' + exportRows);

    // ── 清空空正文（2026-10-13 用户裁定）：只清 trim() 后为空的行，走「彻底删除」同一个端点 ──
    // 空正文行只能从 HTTP 造：界面两枚入口（新增、编辑保存）都自己拦了空正文，
    // 而真数据里的空行正是工具/节点回包留下的 —— 这一枚要清的就是那种行。
    // 行数预算到这一段已经是变量（前面移出/吃掉多少行取决于流程），所以自己垫三行必定带正文的，
    // 点名要空掉的永远是**垫出来的那两行**：按索引取头两行会把垫行一起改空 ——
    // 那样 E26 那句「有正文的一行没少」就退化成对空集成立，等于没验（实测 kept=0）。
    const blankSeed = '【空正文垫行】' + Date.now();
    for (const k of ['A', 'B', 'C']) await uiAdd(page, blankSeed + k);
    const seededRows = await uiRowCount(page);
    const beforeBlank = await listCtx(pre.sid);
    const blankTargets = beforeBlank.filter(x => String(x.content || '').indexOf(blankSeed) >= 0).slice(0, 2);
    for (const t of blankTargets) {
      await req('POST', ctxMsgPost('update'), { sessionId: pre.sid, id: t.id, content: ' \t\n ' });
    }
    const afterBlank = await listCtx(pre.sid);
    const blankN = afterBlank.filter(x => !String(x.content || '').trim()).length;
    const nonBlankIds = afterBlank.filter(x => String(x.content || '').trim()).map(x => x.id);
    check('E25 造出 2 条空正文行（HTTP 改，界面自己拦的那条路）',
      blankTargets.length === 2 && blankN >= 2,
      'targets=' + blankTargets.length + ' blanks=' + blankN + ' rows=' + beforeBlank.length);
    check('E26 同时还有带正文的行留下（用来验「一条都不许多删」）', nonBlankIds.length >= 2,
      'kept=' + nonBlankIds.length);

    // 重开弹窗读一遍新清单：弹窗不参与轮询（口径 1），只能靠重开刷新
    // 关闭只认覆盖区那枚 [data-close]（每张壳子里它有且仅有一枚），满屏层连同 .close-btn 已在
    // 2026-10-13 整族退场，所以这里不再留「两版壳子都点得到」的退路：那条 || 会在钮被改名时
    // 一个都不点、窗还开着继续往下跑，把后面的重开读数变成在旧清单上量。选择器落空就该 rc=2。
    await page.click('#ctxMsgsModal [data-close]');
    await page.hover('#ctxGauge');
    await page.waitForTimeout(300);
    await page.click('#ctxGaugePop .ctx-msgs-btn');
    await page.waitForFunction(
      n => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length === n,
      afterBlank.length, { timeout: 15000 }
    );
    check('E26b 重开后 DOM 行数与 HTTP 清单一致（也证明垫的那行进了上下文）',
      seededRows === afterBlank.length, 'dom=' + seededRows + ' http=' + afterBlank.length);

    // ── E38 这张换成覆盖区形状之后，长清单必须用户自己滚得动 ──
    // 这一族的 `.modal-body` 是 overflow:hidden（05 那条），滚动要由正文里自己那一层接住：
    // 三张维护窗交给 .maint-table-wrap，四张明细窗与这两张 JS 建壳的交给 .mowen-content。
    // 少接一层是**静默裁切**：每行 DOM 都在、上面那些行数断言照旧绿，屏幕上第 N 行之后看不见。
    // 尺子用真滚轮而不是写 scrollTop（写 scrollTop 会放过 overflow:hidden ——
    // 见 verify_round_detail.js 的 A12，同一坑在那里被变异当场抓出来）。
    const vpBefore = page.viewportSize();
    await page.setViewportSize({ width: vpBefore.width, height: 300 });
    await page.waitForTimeout(250);
    const cmmWheel = await page.evaluate(() => {
      const box = document.querySelector('#ctxMsgsModal .modal-box');
      const body = document.querySelector('#ctxMsgsModal .modal-body');
      const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
      if (!box || !body || !rows.length) return null;
      // 滚动者从 body 的**整棵子树**里找，不是从清单往下找：这张的正文是 .mowen-content 包着
      // hint + 清单 + 选择条。第一版从 .cmm-list 起找 ⇒ 把「尺子找错了层」读成了「没接滚动」。
      let scroller = null;
      for (const el of Array.from(body.querySelectorAll('*'))) {
        const oy = getComputedStyle(el).overflowY;
        if (oy === 'auto' || oy === 'scroll') { scroller = el; break; }
      }
      const b = box.getBoundingClientRect();
      // 归零，让后面那次滚轮是唯一的位移来源（否则前面点过行、残留的 scrollTop 会让「推动了」空转）。
      const resetTop = scroller ? (scroller.scrollTop = 0) : null;
      // 目标点取**第一行的中心**，不取卡片下沿：滚轮是按光标底下的那个滚动者分派的，
      // 第一版落在 box.bottom-24 上——那一点不是 .mowen-content，滚轮推了个空，scrollTop 停在 0。
      const first = rows[0].getBoundingClientRect();
      const x = Math.round(first.left + Math.min(first.width / 2, 120));
      const y = Math.round(first.top + first.height / 2);
      const tgt = document.elementFromPoint(x, y);
      return {
        rows: rows.length,
        boxH: Math.round(b.height),
        resetTop,
        targetClass: tgt ? String(tgt.className || tgt.tagName) : null,
        targetInsideScroller: !!(tgt && scroller && scroller.contains(tgt)),
        bodyOverflowY: getComputedStyle(body).overflowY,
        scrollerClass: scroller ? String(scroller.className || scroller.tagName) : null,
        overflowing: !!scroller && scroller.scrollHeight > scroller.clientHeight + 1,
        x, y
      };
    });
    if (cmmWheel && cmmWheel.scrollerClass) {
      await page.mouse.move(cmmWheel.x, cmmWheel.y);
      await page.mouse.wheel(0, 6000);
      await page.waitForTimeout(250);
    }
    const cmmLast = await page.evaluate(() => {
      const body = document.querySelector('#ctxMsgsModal .modal-body');
      const sc = body ? body.querySelector('.mowen-content') : null;
      return sc ? { scrollTop: sc.scrollTop, atBottom: sc.scrollTop + sc.clientHeight >= sc.scrollHeight - 1 }
        : null;
    });
    await page.setViewportSize(vpBefore);
    await page.waitForTimeout(150);
    // 只量承重的那两条：① body 自己不滚（这一族的规矩）② 正文那一层存在、内容比框高，而且
    // **一次真滚轮真的推动了它**。「滚到底时最后一行必须整行在框内」我一开始也写进去了，实测红：
    // 选择条是正文层里的常驻元素，滚到底时它占住下沿，最后一行被挤到框外——那是夹具几何，不是缺陷。
    check('E38 压扁视口后清单由正文那一层接滚动：body 不滚、.mowen-content 被真滚轮推动',
      !!cmmWheel && !!cmmLast
      && cmmWheel.bodyOverflowY === 'hidden'
      && cmmWheel.scrollerClass === 'mowen-content' && cmmWheel.targetInsideScroller === true
      && cmmWheel.overflowing && cmmLast.scrollTop > 0 && cmmLast.atBottom,
      JSON.stringify({ before: cmmWheel, after: cmmLast }));
    const barState = await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-sel-empty');
      return {
        has: !!b, disabled: b ? !!b.disabled : null, text: b ? b.textContent : '',
        othersDisabled: ['.cmm-sel-clear', '.cmm-sel-remove', '.cmm-sel-del'].every(s =>
          document.querySelector('#ctxMsgsModal ' + s).disabled),
        info: document.querySelector('#ctxMsgsModal .cmm-sel-info').textContent
      };
    });
    // 这一枚与另外三枚不同尺：它点名的永远是清单里现推出来的空行，跟勾选无关。
    check('E27 未勾选但有空正文行时「清空空正文」可用（不看勾选）',
      barState.has && barState.disabled === false && barState.info === '未选中', JSON.stringify(barState));
    check('E28 同一时刻另外三枚仍点不动（没被空正文行一起点亮）', barState.othersDisabled === true,
      JSON.stringify(barState));

    const rowsBeforeBlankDel = await uiRowCount(page);
    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-sel-empty').click());
    await page.waitForFunction(
      () => {
        const b = document.querySelector('#ctxMsgsModal .cmm-sel-armed');
        return !!b && b.textContent.indexOf('空正文') >= 0;
      }, null, { timeout: 5000 }
    );
    const armedBlank = await page.evaluate(() => {
      const all = document.querySelectorAll('#ctxMsgsModal .cmm-sel-armed');
      return { n: all.length, text: all.length ? all[0].textContent : '' };
    });
    check('E29 第一段武装：文案点名空正文条数且全弹窗只有一枚武装态',
      armedBlank.n === 1 && armedBlank.text === '确认删除 ' + blankN + ' 条空正文？',
      JSON.stringify(armedBlank) + ' blanks=' + blankN);

    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-sel-empty').click());
    await page.waitForFunction(
      n => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length === n,
      rowsBeforeBlankDel - blankN, { timeout: 15000 }
    );
    const rowsAfterBlankDel = await uiRowCount(page);
    const stillList = await listCtx(pre.sid);
    check('E30 第二段确认后只少空正文那几条（有正文的一行没少）',
      rowsAfterBlankDel === rowsBeforeBlankDel - blankN
      && nonBlankIds.every(id => stillList.some(x => x.id === id)),
      'before=' + rowsBeforeBlankDel + ' after=' + rowsAfterBlankDel + ' blanks=' + blankN);
    check('E31 清完后「清空空正文」回到不可用且文案复位', (await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-sel-empty');
      return !!b && b.disabled === true && b.textContent === '清空空正文';
    })), '');

    // ── 去首尾空白（2026-10-13 用户按图指示的第二枚「按内容判」批量钮）──
    // 与「清空空正文」同一把尺（不看勾选、按清单现推），但走编辑那一路：只改 content 与 tokens，
    // 一条行都不删，因此也没有两段式确认。夹具三条：两条首尾带空白（其中一条正文中间也有空格，
    // 用来验「只动首尾、中间一字不动」），第三条整行都是空白 —— 那一行刻意不归这枚管，
    // 去空它只会留下一条空行，那是「清空空正文」的活。
    // 空白只能从 HTTP 垫：界面那枚「新增」提交前自己 trim() 过（cmmAdd），按图要清的就是工具/节点
    // 回包留下的那种行 —— 与 E25 那一段同一个理由。
    const trimSeed = '【去空白垫行】' + Date.now();
    const padW = '\n  ' + trimSeed + 'W  \t';
    const padX = '  ' + trimSeed + 'X mid  y  ';
    const padY = ' \t\n';
    for (const k of ['W', 'X', 'Y']) await uiAdd(page, trimSeed + k);
    const trimList0 = await listCtx(pre.sid);
    const idOf = k => (trimList0.filter(x => String(x.content || '').indexOf(trimSeed + k) === 0)[0] || {}).id;
    const trimIds = { W: idOf('W'), X: idOf('X'), Y: idOf('Y') };
    check('E39a 三条垫行都进了上下文清单', !!(trimIds.W && trimIds.X && trimIds.Y),
      JSON.stringify(trimIds));
    for (const [k, v] of [['W', padW], ['X', padX], ['Y', padY]]) {
      await req('POST', ctxMsgPost('update'), { sessionId: pre.sid, id: trimIds[k], content: v });
    }
    const trimList1 = await listCtx(pre.sid);
    const trimmable = trimList1.filter(x => {
      const v = String(x.content || '');
      return v !== v.trim() && v.trim();
    }).map(x => x.id);
    check('E39b 两条首尾带空白的行都在「可去」集合里（中间那处空格不算）',
      trimmable.indexOf(trimIds.W) >= 0 && trimmable.indexOf(trimIds.X) >= 0,
      'trimmable=' + trimmable.length + ' ids=' + JSON.stringify(trimmable));

    // 重开一次再量那枚按钮：弹窗不参与轮询（口径 1），界面上那份 cmmRows 还是 HTTP 改之前的旧快照，
    // 而「去首尾空白」的可用态正是从它现推的 —— 不重开就是拿旧清单判新状态（实测 disabled=true，
    // 后面那点变成「按了没反应」，E40 会挂在 waitForResponse 超时上）。E26b 那一段同一个手法。
    await page.click('#ctxMsgsModal [data-close]');
    await page.hover('#ctxGauge');
    await page.waitForTimeout(300);
    await page.click('#ctxGaugePop .ctx-msgs-btn');
    await page.waitForFunction(
      n => document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length === n,
      trimList1.length, { timeout: 15000 }
    );

    const trimBar = await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-sel-trim');
      return {
        has: !!b, disabled: b ? !!b.disabled : null, text: b ? b.textContent : '',
        selDisabled: ['.cmm-sel-clear', '.cmm-sel-remove', '.cmm-sel-del'].every(s =>
          document.querySelector('#ctxMsgsModal ' + s).disabled),
        info: document.querySelector('#ctxMsgsModal .cmm-sel-info').textContent
      };
    });
    // 这一枚与「清空空正文」同尺：亮不亮只看清单内容，与另外三枚（勾选驱动）互不牵连。
    check('E39 未勾选但有空白可去时「去首尾空白」可用（不看勾选，且没点亮勾选驱动那三枚）',
      trimBar.has && trimBar.disabled === false && trimBar.selDisabled === true && trimBar.info === '未选中',
      JSON.stringify(trimBar));

    const rowsBeforeTrim = await uiRowCount(page);
    const trimResp = page.waitForResponse(r => r.url().indexOf('/context-message-trim') >= 0, { timeout: 60000 });
    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-sel-trim').click());
    const trimBody = (await (await trimResp).json().catch(() => null) || {}).data;
    check('E40 一次点击改完整表：changed>=2 且换了读数（不逐行发、不留半新半旧）',
      !!trimBody && trimBody.changed >= 2 && trimBody.readingUpdated === true && !trimBody.blocked,
      JSON.stringify(trimBody && { changed: trimBody.changed, blocked: trimBody.blocked, readingUpdated: trimBody.readingUpdated }));

    // 弹窗不参与轮询，成功后由 cmmAct 重开重读；按 data-cmm-id 定位那三行的正文原文
    // （.cmm-text 是 <pre>，textContent 逐字保留空白 —— innerText 会把折叠行的空白吃掉，量不出「首尾去干净」）。
    await page.waitForFunction(
      ids => {
        const t = id => {
          const row = document.querySelector('#ctxMsgsModal .cmm-row[data-cmm-id="' + id + '"] .cmm-text');
          return row ? row.textContent : null;
        };
        const w = t(ids.W), x = t(ids.X);
        return !!w && !!x && w === w.trim() && x === ids.XTrim;
      },
      { W: trimIds.W, X: trimIds.X, XTrim: trimSeed + 'X mid  y' },
      { timeout: 15000 }
    );
    const trimAfter = await page.evaluate(ids => {
      const t = id => {
        const row = document.querySelector('#ctxMsgsModal .cmm-row[data-cmm-id="' + id + '"] .cmm-text');
        return row ? row.textContent : null;
      };
      return { W: t(ids.W), X: t(ids.X), Y: t(ids.Y), rows: document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row').length };
    }, trimIds);
    check('E41 只去首尾：正文中间那处空格一字未动，整行空白的第三条原样留着、一条行都没删',
      trimAfter.W === trimSeed + 'W'
      && trimAfter.X === trimSeed + 'X mid  y'
      && trimAfter.Y === padY
      && trimAfter.rows === rowsBeforeTrim,
      JSON.stringify({ got: trimAfter, rowsBefore: rowsBeforeTrim }));
    await page.waitForTimeout(400);   // 选择条刚重画，禁用态的淡底还在过渡
    check('E42 去完这枚回到不可用（可用态与真改的行集同一把尺）', (await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-sel-trim');
      return !!b && b.disabled === true && b.textContent === '去首尾空白';
    })), '');

    // IDEA 形状（2026-10-13 裁定）：五枚批量钮都是实心淡底 + 4px 圆角 + 描边一律同一色。
    // 「描边一律」这一条才是 ghost→实心的承重墙：旧形状是每枚各带一条彩色描边（ghost + !important），
    // 只量圆角的话把 ghost 加回去照样绿。
    // 必须等动画跑完再量：选择条是壳子里的常驻元素（cmmRender 只重建 .cmm-list），刚按完的那枚
    // 正从武装态的实心红过渡回淡底，中途读到的是插值（实测差 2~3 阶 ⇒ E32 假红）。
    await page.waitForTimeout(400);
    const ideaShape = await page.evaluate(() => {
      const sels = ['.cmm-sel-clear', '.cmm-sel-remove', '.cmm-sel-del', '.cmm-sel-empty', '.cmm-sel-trim'];
      const got = sels.map(s => {
        const b = document.querySelector('#ctxMsgsModal ' + s);
        if (!b) return null;
        const cs = getComputedStyle(b);
        return { radius: cs.borderTopLeftRadius, bg: cs.backgroundColor, border: cs.borderTopColor };
      });
      if (got.some(x => !x)) return { missing: true, got };
      const transparent = got.filter(x => x.bg === 'rgba(0, 0, 0, 0)').length;
      const round = got.filter(x => x.radius !== '4px').length;
      const borders = new Set(got.map(x => x.border));
      return { missing: false, transparent, round, borderKinds: borders.size, got };
    });
    check('E32 五枚批量钮是 IDEA 实心形状（不透明底 + 4px 圆角 + 描边五枚同色）',
      !ideaShape.missing && ideaShape.transparent === 0 && ideaShape.round === 0 && ideaShape.borderKinds === 1,
      JSON.stringify(ideaShape));

    // 第五枚加进来之后必须还是**看得见**的一枚：量的是几何不是类名 —— 选择条不换行时五枚一起挤出去，
    // 最右那枚会被覆盖区裁掉（DOM 全在、computed 样式照旧、E32 照旧绿，屏幕上点不到）。
    // 判据取「每枚的盒都落在选择条那个盒的水平范围里 + 相邻两枚不重叠 + 每枚有实面积」。
    const barFit = await page.evaluate(() => {
      const bar = document.querySelector('#ctxMsgsModal .cmm-sel-bar');
      if (!bar) return null;
      const sels = ['.cmm-sel-trim', '.cmm-sel-clear', '.cmm-sel-remove', '.cmm-sel-del', '.cmm-sel-empty'];
      const r = bar.getBoundingClientRect();
      const got = sels.map(s => {
        const b = document.querySelector('#ctxMsgsModal ' + s);
        if (!b) return null;
        const q = b.getBoundingClientRect();
        return { s, inside: q.left >= r.left - 0.5 && q.right <= r.right + 0.5
          && q.width > 20 && q.height > 10 };
      });
      const rects = sels.map(s => document.querySelector('#ctxMsgsModal ' + s).getBoundingClientRect());
      let overlap = 0;
      for (let i = 1; i < rects.length; i++) if (rects[i].left < rects[i - 1].right - 0.5) overlap++;
      return { n: got.filter(Boolean).length, outOfBar: got.filter(x => !x || !x.inside).length,
        overlap, bar: { l: Math.round(r.left), r: Math.round(r.right) },
        btns: rects.map(q => [Math.round(q.left), Math.round(q.right)]) };
    });
    check('E43 五枚钮都在选择条可见范围里且相邻不重叠（第五枚真的显形了）',
      !!barFit && barFit.n === 5 && barFit.outOfBar === 0 && barFit.overlap === 0,
      JSON.stringify(barFit));

    // 批量武装态互斥（变异扫描 M3 补的判据）：勾两行、按一次「彻底删除选中」进武装，
    // 选择条里只许红这一枚。E29 那格量的是「空正文」武装态，而 M3 那一刀只把 selEmpty 的
    // 类名条件从 === 'empty' 换成「任何批量武装态」⇒ 空正文武装时它照旧只红一枚，整轮全绿；
    // 反过来（del 武装）才会红两枚。红色是「按下就不可逆」的读者，红错一枚等于给人一个
    // 看起来能按的删除口。
    await page.evaluate(() => {
      const rows = document.querySelectorAll('#ctxMsgsModal .cmm-list .cmm-row');
      [rows[0], rows[1]].forEach(r => { if (r) r.querySelector('.cmm-check').click(); });
    });
    await page.click('#ctxMsgsModal .cmm-sel-del');
    await page.waitForFunction(
      () => {
        const b = document.querySelector('#ctxMsgsModal .cmm-sel-del');
        return !!b && b.classList.contains('cmm-sel-armed');
      }, null, { timeout: 5000 }
    );
    await page.waitForTimeout(400);   // 同上：类名刚换，底色还在过渡
    const armExclusive = await page.evaluate(() => {
      const bar = document.querySelector('#ctxMsgsModal .cmm-sel-bar');
      const armed = bar ? Array.from(bar.querySelectorAll('.cmm-sel-armed')) : [];
      return {
        n: armed.length,
        onlyDel: armed.length === 1 && armed[0].classList.contains('cmm-sel-del'),
        texts: armed.map(b => b.textContent)
      };
    });
    check('E33 「彻底删除选中」武装时选择条只红这一枚（批量武装态互斥）',
      armExclusive.n === 1 && armExclusive.onlyDel, JSON.stringify(armExclusive));
    // 收口：等那 4s 自动解除跑完再取消勾选。清空选择只撤勾选、不撤武装态，
    // 先撤勾选会把「确认删除选中的 0 条？」这句留在钮上到超时为止（按钮此时已禁用，不误点）。
    await page.waitForFunction(
      () => !document.querySelector('#ctxMsgsModal .cmm-sel-bar .cmm-sel-armed'),
      null, { timeout: 8000 }
    );
    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-sel-clear').click());

    // IDEA 形状扩到整族（2026-10-13 第二次裁定「行级按钮也换成 IDEA 风格」）：
    // 头部两枚 + 行级三枚 + 选择条五枚必须与 E32 那五枚同一份量。这条判据是**防改窄**的：
    // CSS 那条选择器只要少写一组（比如把 .cmm-ops 摘掉），行级就静默回到 ghost 的透明底，
    // 而只量选择条的 E32 照旧全绿。底色/描边/圆角三样都按「十枚同一种」量，
    // 再验一次后果色同源：行级「移出」与批量「移出选中」同色、行级「彻底删除」与批量同色，
    // 而两枚非后果动作（「清空选择」「去首尾空白」）同一种淡色 —— 红色是「按下就不可逆」的读者，
    // 给一枚不删行的钮穿上红，就是界面 E33 那条纪律点名的「看起来能按的删除口」。
    await page.waitForTimeout(400);   // 上一段刚解除武装，底色还在从红往淡底过渡
    const famShape = await page.evaluate(() => {
      const sels = ['.cmm-head-add', '.cmm-head-export', '.cmm-op-edit', '.cmm-op-remove', '.cmm-op-del',
        '.cmm-sel-clear', '.cmm-sel-remove', '.cmm-sel-del', '.cmm-sel-empty', '.cmm-sel-trim'];
      const got = sels.map(s => {
        const b = document.querySelector('#ctxMsgsModal ' + s);
        if (!b) return null;
        const cs = getComputedStyle(b);
        return { s, r: cs.borderTopLeftRadius, bg: cs.backgroundColor, bd: cs.borderTopColor, c: cs.color };
      });
      const at = s => got.filter(x => x && x.s === s)[0];
      return {
        miss: sels.filter(s => !at(s)),
        // 「同一种」不够：整条 CSS 被删时十枚一起回 6px 透明底，kinds 仍是 1。
        // 所以既要一致、也要点名那一个值（E32 同一条纪律）。
        notRound4: got.filter(x => !x || x.r !== '4px').length,
        transparent: got.filter(x => x && x.bg === 'rgba(0, 0, 0, 0)').length,
        radiusKinds: new Set(got.map(x => x && x.r)).size,
        bgKinds: new Set(got.map(x => x && x.bg)).size,
        borderKinds: new Set(got.map(x => x && x.bd)).size,
        removeSame: !!at('.cmm-op-remove') && at('.cmm-op-remove').c === at('.cmm-sel-remove').c,
        delSame: !!at('.cmm-op-del') && at('.cmm-op-del').c === at('.cmm-sel-del').c,
        neutralSame: !!at('.cmm-sel-trim') && at('.cmm-sel-trim').c === at('.cmm-sel-clear').c,
        delColor: !!at('.cmm-sel-del') && at('.cmm-sel-del').c === 'rgb(255, 107, 107)',
        got
      };
    });
    check('E34 整族十枚钮同一份 IDEA 形状（逐枚 4px + 逐枚不透明底 + 描边一种）且后果色同源、非后果那两枚不穿红',
      famShape.miss.length === 0 && famShape.notRound4 === 0 && famShape.transparent === 0
      && famShape.radiusKinds === 1 && famShape.bgKinds === 1
      && famShape.borderKinds === 1 && famShape.removeSame === true && famShape.delSame === true
      && famShape.neutralSame === true && famShape.delColor === true,
      JSON.stringify(famShape));

    // 小窗那两枚走的是同一条 CSS（`.cmm-add-modal .btn`）：不点开量不到，而少了这一组选择器
    // 上面十枚照样全绿 —— 所以这里点开一次、量完圆角、按取消收口（不提交，免得清单多一行）。
    await page.click('#ctxMsgsModal .cmm-head-add');
    await page.waitForSelector('#cmmAddModal.active', { timeout: 5000 });
    await page.waitForTimeout(400);
    const addShape = await page.evaluate(() => {
      const got = ['.cmm-add-cancel', '.cmm-add-btn'].map(s => {
        const b = document.querySelector('#cmmAddModal ' + s);
        return b ? { s, r: getComputedStyle(b).borderTopLeftRadius } : null;
      });
      return { n: got.filter(Boolean).length, kinds: Array.from(new Set(got.map(x => x && x.r))) };
    });
    await page.click('#cmmAddModal .cmm-add-cancel');
    await page.waitForTimeout(200);
    check('E35 新增小窗那两枚同为 4px 圆角', addShape.n === 2 && addShape.kinds.length === 1
      && addShape.kinds[0] === '4px', JSON.stringify(addShape));

    // 行级武装态还得多一层底（E34 把「彻底删除」的常驻色换成红的同一批改的）：
    // 文字色原来就是「武装=红字」的读者，现在淡红成了常驻色，武装态再只靠文字与描边就读不出来了，
    // 所以加深改由底色承担。这一格量的就是那层底真的在（未武装 vs 武装），不是量类名。
    const delPlain = await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-row .cmm-op-del');
      return { bg: getComputedStyle(b).backgroundColor, bd: getComputedStyle(b).borderTopColor };
    });
    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-row .cmm-op-del').click());
    await page.waitForFunction(
      () => !!document.querySelector('#ctxMsgsModal .cmm-row .cmm-del-armed'), null, { timeout: 5000 });
    await page.waitForTimeout(400);   // .btn 自带 .12s 过渡，中途量到的是插值
    const delArmed = await page.evaluate(() => {
      const b = document.querySelector('#ctxMsgsModal .cmm-row .cmm-del-armed');
      if (!b) return null;
      const cs = getComputedStyle(b);
      return { bg: cs.backgroundColor, bd: cs.borderTopColor, text: b.textContent };
    });
    // 收口：只等它自动解除（4s），绝不再点一次 —— 第二下就是真删除。
    await page.waitForFunction(
      () => !document.querySelector('#ctxMsgsModal .cmm-row .cmm-del-armed'), null, { timeout: 8000 });
    check('E36 行级「彻底删除」武装时那层淡红底真的在（底色变了 + 描边转红 + 文案点名）',
      !!delArmed && delArmed.bg !== delPlain.bg && delArmed.bd === 'rgb(255, 107, 107)'
      && delArmed.text === '确认删除？',
      'plain=' + JSON.stringify(delPlain) + ' armed=' + JSON.stringify(delArmed));

    // 编辑行那两枚（保存 / 取消）住在 `.cmm-ops cmm-edit-ops` 里，只有点进编辑态才在 DOM 上。
    // 整族那条 CSS 靠 `.cmm-ops .btn` 选中它们 —— 少挂这个容器类名时上面十枚照旧全绿，
    // 所以必须真点进编辑态量一次，再按取消收口（不落库，清单条数不变）。
    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-row .cmm-op-edit').click());
    await page.waitForSelector('#ctxMsgsModal .cmm-edit-ops', { state: 'attached', timeout: 5000 });
    await page.waitForTimeout(400);
    const editShape = await page.evaluate(() => {
      const got = Array.prototype.slice
        .call(document.querySelectorAll('#ctxMsgsModal .cmm-edit-ops .btn')).map(function (b) {
          const cs = getComputedStyle(b);
          return { t: b.textContent, r: cs.borderTopLeftRadius, bg: cs.backgroundColor };
        });
      return { n: got.length, notRound4: got.filter(function (x) { return x.r !== '4px'; }).length,
        transparent: got.filter(function (x) { return x.bg === 'rgba(0, 0, 0, 0)'; }).length, got };
    });
    await page.evaluate(() => document.querySelector('#ctxMsgsModal .cmm-op-cancel').click());
    await page.waitForFunction(
      () => !document.querySelector('#ctxMsgsModal .cmm-edit-ops'), null, { timeout: 5000 });
    check('E37 编辑行那两枚同为 IDEA 实心（逐枚 4px + 逐枚不透明底）',
      editShape.n === 2 && editShape.notRound4 === 0 && editShape.transparent === 0,
      JSON.stringify(editShape));

    // ── G：运行中这两枚照样可用（2026-10-08 用户裁定「立即生效」）──
    // 原来两道闸都在「本轮在跑」上：前端按 S.busy 禁用、服务端按 cancels.Busy 回 409。
    // 这条裁定把两处一起撤了，所以这一段必须**真造一个在跑的窗口**再去点，否则测的还是旧行为。
    // 分两轮造窗口（一轮验「上下文消息」、一轮验「手动压缩」）：SLOW 窗口只有 ~9s，
    // 同一轮里做两件事会撞上尾巴，断言会变成「有时过」。
    // 2026-10-13 起这张是 .modal.region 覆盖区（压在图标条右侧那一整块上），开合看 hidden。
    // 收口必须走真的关闭钮：把 #ctxGauge 藏在覆盖区下面的时候点它，点到的会是那张窗。
    const closeMsgs = async () => {
      await page.evaluate(() => {
        const m = document.getElementById('ctxMsgsModal');
        const btn = m && m.querySelector('.qp-close');
        if (btn) btn.click();
      });
      await page.waitForFunction(
        () => { const m = document.getElementById('ctxMsgsModal'); return !!m && m.hidden; },
        null, { timeout: 8000 }
      );
    };
    await closeMsgs();

    // ── 第一轮：窗口里验「上下文消息」入口 + 弹窗里的写操作 ──
    await sendSlowRound(page, '运行中可用性验证（上下文消息）');
    check('G1 造出「真在跑」的窗口（S.busy=true）', await waitBusy(page, 15000), 'busy=' + (await busyOn(page)));
    await page.hover('#ctxGauge');
    await page.waitForTimeout(300);
    const rowBusy = await page.evaluate(() => {
      const msgs = document.querySelector('#ctxGaugePop .ctx-msgs-btn');
      const compact = document.querySelector('#ctxGaugePop .ctx-compact-btn:not(.ctx-msgs-btn)');
      const hint = document.querySelector('#ctxGaugePop .ctx-compact-hint');
      return {
        hasMsgs: !!msgs, msgsDisabled: msgs ? !!msgs.disabled : null,
        hasCompact: !!compact, compactDisabled: compact ? !!compact.disabled : null,
        hint: hint ? hint.textContent : ''
      };
    });
    check('G2 运行中「上下文消息」入口存在且可用（不随 S.busy 禁用）',
      rowBusy.hasMsgs && rowBusy.msgsDisabled === false, JSON.stringify(rowBusy));
    check('G3 运行中「手动压缩」按钮同为可用态',
      rowBusy.hasCompact && rowBusy.compactDisabled === false, JSON.stringify(rowBusy));
    check('G4 运行中那一支提示写的是「立即生效」，不再是「本轮结束后再压」',
      rowBusy.hint.indexOf('立即生效') >= 0 && rowBusy.hint.indexOf('本轮结束后再压') < 0, 'hint=' + rowBusy.hint);

    await page.click('#ctxGaugePop .ctx-msgs-btn');
    await page.waitForFunction(
      () => {
        const m = document.getElementById('ctxMsgsModal');
        return !!m && !m.hidden && m.querySelectorAll('.cmm-list .cmm-row').length > 0;
      },
      null,
      { timeout: 15000 }
    );
    const rowsBusy = await uiRowCount(page);
    check('G5 运行中能打开弹窗并列出清单（读面不禁）', rowsBusy >= 1, 'rows=' + rowsBusy);
    check('G6 弹窗提示写明运行中改也立即生效',
      ((await page.textContent('#ctxMsgsModal .cmm-hint')) || '').indexOf('立即生效') >= 0, '');

    // 运行中真改一条：回包必须是 200 + changed>=1（旧行为是 409「本轮仍在运行」）。
    const busyEdit = '【运行中编辑】' + Date.now();
    const updResp = page.waitForResponse(r => r.url().indexOf('/context-message-update') >= 0, { timeout: 20000 });
    await page.evaluate(() => {
      const row = document.querySelector('#ctxMsgsModal .cmm-list .cmm-row');
      row.querySelector('.cmm-ops button:nth-child(1)').click(); // 编辑
    });
    await page.waitForSelector('#ctxMsgsModal .cmm-row-editing textarea', { timeout: 5000 });
    await page.fill('#ctxMsgsModal .cmm-row-editing textarea', busyEdit);
    await page.evaluate(() => {
      document.querySelector('#ctxMsgsModal .cmm-row-editing .cmm-edit-ops button:nth-child(1)').click(); // 保存
    });
    const updRes = await updResp;
    const updBody = await updRes.json().catch(() => null);
    const updData = (updBody || {}).data;
    check('G7 运行中编辑被受理（HTTP 200，不再 409）', updRes.status() === 200,
      'HTTP ' + updRes.status() + ' ' + JSON.stringify(updBody).slice(0, 160));
    check('G8 运行中编辑真的改了库（changed>=1）', !!(updData && updData.changed >= 1),
      JSON.stringify(updData && { changed: updData.changed, blocked: updData.blocked, blockedText: updData.blockedText }));

    // ── 第二轮：窗口里验「手动压缩」 ──
    await closeMsgs();
    check('G9 第一轮收口回空闲（下一轮才能从空闲态发起，否则会被排成插话）', await waitIdle(page, 90000), '');

    await sendSlowRound(page, '运行中可用性验证（手动压缩）');
    check('G10 造出第二个「真在跑」的窗口', await waitBusy(page, 15000), 'busy=' + (await busyOn(page)));
    await page.hover('#ctxGauge');
    await page.waitForTimeout(300);
    check('G11 运行中「手动压缩」按得动',
      (await page.evaluate(() => {
        const b = document.querySelector('#ctxGaugePop .ctx-compact-btn:not(.ctx-msgs-btn)');
        return !!b && !b.disabled;
      })), '');
    const compactResp = page.waitForResponse(r => r.url().indexOf('/compact-now') >= 0, { timeout: 60000 });
    await page.click('#ctxGaugePop .ctx-compact-btn:not(.ctx-msgs-btn)');
    const compactRes = await compactResp;
    const compactBody = await compactRes.json().catch(() => null);
    check('G12 运行中手动压缩被受理（HTTP 200，不再 409）', compactRes.status() === 200,
      'HTTP ' + compactRes.status() + ' ' + JSON.stringify(compactBody).slice(0, 160));
    check('G13 压缩回包是那套预期字段（folded 是数、blockedText 在场）',
      !!(compactBody && compactBody.data && typeof compactBody.data.folded === 'number'
        && typeof compactBody.data.blockedText === 'string'),
      JSON.stringify(compactBody && compactBody.data).slice(0, 200));
    await waitIdle(page, 90000);

    // ── F：零前端报错 ──
    check('F1 应用侧 console.error 为 0', opened.h.errors.length === 0, opened.h.errors.slice(0, 3).join(' | '));
    check('F2 pageerror 为 0', opened.h.pageErrors.length === 0, opened.h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('  FAIL  浏览器段异常：' + (e && e.stack ? e.stack : e));
    results.push({ name: '浏览器段异常退出', pass: false, detail: String((e && e.message) || e) });
  } finally {
    await H.finish(results, browser);
  }
})();
