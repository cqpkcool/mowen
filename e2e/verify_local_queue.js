// 断言：任务在跑时，用户输入**只留在本机**（localStorage），本轮结束后才按序推给服务端；
// 队列里每一行可以「插话」（塞进正在执行的这一轮）/ 编辑 / 删除，刷新后列表还在。
//
// 为什么必须真进程 + 真浏览器（而不是只靠 Go 侧静态围栏）：这条承诺横跨三层，
// 静态正则只能证明「代码写在那儿」，证不出「浏览器里真的一个包都没发出去」：
//   ① 网络层：忙时点发送 → POST /chat/stream 计数必须纹丝不动（这才是「本地队列」的全部意义）；
//   ② 引擎层：插话要打到一个**真实在飞**的 run 上（200 与 409 的分界只有真进程给得出）；
//   ③ 上下文层：排队的消息推给服务端后，要**真的作为用户文本进入模型上下文**
//      （由假模型 /__log 回读它到底收到哪句话，而不是看界面像不像）。
//
// 断言清单：
//   Q1 忙时入队：2 行待发，POST /chat/stream 仍只有 1 次、同步 /chat 为 0；
//      且列表上方没有任何说明行（Q1h），「插话」是 ↩ 图标 + 文字的裸按钮（Q1i）
//   Q2 插话：/chat/interject 返回 200、该行消失、流式中途就画出该用户气泡、/chat/stream 没变多
//   Q3 插话落库：这句话进了 GET /messages（引擎信箱随 run 收尾消失，落库才是持久证据）
//   Q4 行内编辑：Enter 提交后该行文案更新
//   Q5 自动推送：本轮结束后队列清空、/chat/stream 变 2 次、编辑后的文案真的出现在模型收到的上下文里
//   Q6 刷新持久：在飞时 reload，待发列表原样重建；🗑 只删那一行；清空后整块重新隐藏
//   Q9 停止之后：那一条播报出现且用告警色，该轮收尾后确实一个包都没推（说明行只活在异常态）
//   Q7 空闲时插话被明确拒绝：409 NOT_RUNNING（绝不「顺手入队」）
//   Q8 用户气泡不重复（每句恰好 1 个）+ console.error / pageerror 为 0
//
// 退出码：0=全通过 · 1=断言失败（harness.finish 设置）· 2=环境/前置异常
const H = require('./lib/harness.js');
const http = require('http');

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_FAKE_URL;
const WID = process.argv[2];
const API = '/api/ai/workers/';
const workerApi = () => BASE + API + encodeURIComponent(WID);

// ── Node 侧 HTTP 读取（假模型 /__log 与后端 /messages）
// 不走 page.evaluate：假模型没有 CORS 头，从页面里 fetch 必定被拦。
function getJson(url) {
  return new Promise((resolve, reject) => {
    http.get(url, { agent: false }, res => {
      let s = '';
      res.setEncoding('utf8');
      res.on('data', d => (s += d));
      res.on('end', () => {
        try { resolve({ status: res.statusCode, json: JSON.parse(s) }); }
        catch (e) { reject(new Error(url + ' 非 JSON(' + res.statusCode + '): ' + s.slice(0, 200))); }
      });
    }).on('error', reject);
  });
}

async function fakeCalls() {
  const r = await getJson(FAKE + '/__log');
  return (r.json && r.json.calls) || [];
}

// 模型上下文里是否真的出现过这句话。不能只看 lastUser：默认画布会在正文前注入台账/需求块，
// 那时最后一条 user 消息未必是用户原文，所以判「整包里含此句」。
async function modelSaw(text) {
  const calls = await fakeCalls();
  return calls.some(c => String(c.dump || '').indexOf(text) >= 0);
}

// 后端 session-tasks 强制要求 sessionId（缺了直接 400），而会话 id 只有浏览器知道。
function sessionId(page) {
  return page.evaluate(() => localStorage.getItem('mowen.session') || '');
}

async function sessionTasks(page) {
  const sid = await sessionId(page);
  if (!sid) return null;
  const r = await getJson(workerApi() + '/session-tasks?sessionId=' + encodeURIComponent(sid));
  return (r.json && r.json.data) || [];
}

// 「这一轮收尾了没」的判据：session-tasks 返回的是该会话**全部**任务（含 done），
// 所以只能看有没有非终态的，绝不能判空 —— 判空永远不成立。
function sessionIdle(page) {
  return sessionTasks(page).then(list => {
    if (!list) return { ok: false, list: null };
    const live = list.filter(t => t && (t.status === 'running' || t.status === 'pending'));
    return { ok: live.length === 0, list: live.map(t => t.status + ':' + t.userText) };
  });
}

function queueState(page) {
  return page.evaluate(() => {
    const box = document.querySelector('#localQueue');
    if (!box) return { missing: true };
    const rows = Array.prototype.slice.call(box.querySelectorAll('.lq-row'));
    // 行以外的兄弟节点 = 列表上方的播报。常态必须是空数组（图二里没有说明行），
    // 只有点过停止才允许出现那一条「不会自动推送」。
    const nonRow = Array.prototype.slice.call(box.children)
      .filter(n => !n.classList.contains('lq-row'))
      .map(n => n.className + '|' + String(n.textContent || '').trim());
    const btn = box.querySelector('.lq-interject');
    const cs = btn ? getComputedStyle(btn) : null;
    return {
      missing: false,
      hidden: !!box.hidden,
      rows: rows.length,
      nonRow: nonRow,
      interject: btn ? {
        svg: btn.querySelectorAll('svg').length,
        label: String(btn.textContent || '').trim(),
        borderStyle: cs.borderTopStyle,
        borderWidth: cs.borderTopWidth
      } : null,
      texts: rows.map(r => {
        const t = r.querySelector('.lq-text') || r.querySelector('.lq-input');
        if (!t) return '';
        return t.value ? t.value : (t.textContent || '');
      }),
      ids: rows.map(r => r.getAttribute('data-qid')),
      interjectDisabled: Array.prototype.slice
        .call(box.querySelectorAll('.lq-interject'))
        .map(b => !!b.disabled)
    };
  });
}

async function waitFor(pred, timeoutMs, intervalMs) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await pred();
    if (last && last.ok) return last;
    await new Promise(r => setTimeout(r, intervalMs || 250));
  }
  return last || { ok: false };
}

/** 走 UI 发送（绝不绕过按钮：绕过了就测不到「忙时点发送」这条真实路径）。 */
async function sendViaUI(page, text) {
  await page.fill('#chatInput', text);
  await page.click('#btnSend');
}

(async () => {
  const results = [];
  let browser = null;
  try {
    if (!BASE || !FAKE) throw new Error('缺少 MOWEN_E2E_BASE / MOWEN_FAKE_URL（由 run_local_queue.sh 注入）');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 2000 });

    // ── 网络层计数：出站 POST 按端点分类，插话另存状态码
    const net = { stream: 0, sync: 0, interject: 0, interjectStatus: [] };
    page.on('request', r => {
      if (r.method() !== 'POST') return;
      const u = r.url();
      if (/\/chat\/stream(\?|$)/.test(u)) net.stream++;
      else if (/\/chat\/interject(\?|$)/.test(u)) net.interject++;
      else if (/\/chat(\?|$)/.test(u)) net.sync++;
    });
    page.on('response', r => {
      if (r.request().method() === 'POST' && /\/chat\/interject(\?|$)/.test(r.url())) {
        net.interjectStatus.push(r.status());
      }
    });

    // ── Q1 前提：容器在、空队列时整块隐藏
    const pre = await queueState(page);
    H.check(results, 'Q1a 输入框上方存在待发队列容器', pre.missing === false, JSON.stringify(pre));
    H.check(results, 'Q1b 空闲且队列为空时整块隐藏', pre.hidden === true && pre.rows === 0, JSON.stringify(pre));

    // ── 第一轮：文案含 SLOW → 假模型 8 token × 1100ms ≈ 9s 忙窗口
    const MSG1 = '队列套件第一轮SLOW 主任务请慢慢回答';
    await sendViaUI(page, MSG1);
    // 等假模型真的收到这一轮才算「在飞」：否则插话可能打在一个还没起来的 run 上（那是环境时序，不是缺陷）
    const started = await waitFor(async () => {
      const calls = await fakeCalls();
      return { ok: calls.some(c => String(c.dump || '').indexOf(MSG1) >= 0), n: calls.length };
    }, 15000);
    if (!started.ok) {
      throw new Error('假模型 15s 内没收到第一轮，前置条件不满足（R6 fail-fast）：' + JSON.stringify(started));
    }
    await page.waitForTimeout(1200);

    const MSG2 = '排队甲：这一句要插话进当前这一轮';
    const MSG3 = '排队乙：这一句会被编辑后自动推送';
    const MSG3ED = '排队乙已编辑EDITED-7c1f';
    await sendViaUI(page, MSG2);
    await page.waitForTimeout(400);
    await sendViaUI(page, MSG3);
    await page.waitForTimeout(700);

    const q1 = await queueState(page);
    const v1 = JSON.stringify(q1) + ' net=' + JSON.stringify(net);
    H.check(results, 'Q1c 忙时连发两条 → 待发列表恰好 2 行', q1.rows === 2, v1);
    H.check(results, 'Q1d 排队期间一个包都没发（/chat/stream 仍 1 次）', net.stream === 1, v1);
    H.check(results, 'Q1e 也没有回落成同步 /chat', net.sync === 0, v1);
    H.check(results, 'Q1f 待发文案原样显示在行内',
      (q1.texts[0] || '').indexOf('排队甲') >= 0 && (q1.texts[1] || '').indexOf('排队乙') >= 0, v1);
    H.check(results, 'Q1g 忙时「插话」按钮可用', q1.interjectDisabled.join(',') === 'false,false', v1);
    H.check(results, 'Q1h 常态下列表上方没有任何说明行（图二里没有这一行）',
      q1.nonRow.length === 0, JSON.stringify(q1.nonRow));
    H.check(results, 'Q1i「插话」是 ↩ 图标 + 文字、无边框',
      !!q1.interject && q1.interject.svg === 1 && q1.interject.label === '插话' &&
      q1.interject.borderStyle === 'none' && q1.interject.borderWidth === '0px',
      JSON.stringify(q1.interject));

    // ── Q2 插话第一行
    await page.click('.lq-row[data-qid="' + q1.ids[0] + '"] .lq-interject');
    const inj = await waitFor(async () => {
      const s = await queueState(page);
      return { ok: s.rows === 1, s };
    }, 6000);
    const midBubbles = await H.countUserBubbles(page, MSG2);
    H.check(results, 'Q2a 插话请求发出去了（/chat/interject 计数 1）', net.interject === 1, 'net=' + JSON.stringify(net));
    H.check(results, 'Q2b 插话打到在飞 run：返回 200', net.interjectStatus[0] === 200, JSON.stringify(net.interjectStatus));
    H.check(results, 'Q2c 插话后该行从待发列表移除', inj.ok, JSON.stringify(inj.s));
    H.check(results, 'Q2d 插话没有把消息再当新任务发一遍（/chat/stream 仍 1 次）', net.stream === 1, JSON.stringify(net));
    H.check(results, 'Q2e 流式进行中就画出这条插话气泡（恰好 1 个）', midBubbles === 1, 'count=' + midBubbles);

    // ── Q4 行内编辑剩下的那一行
    await page.click('.lq-row[data-qid="' + inj.s.ids[0] + '"] [data-qact="edit"]');
    await page.waitForSelector('.lq-input', { timeout: 4000 });
    await page.fill('.lq-input', MSG3ED);
    await page.press('.lq-input', 'Enter');
    const edited = await waitFor(async () => {
      const s = await queueState(page);
      return { ok: s.texts.length === 1 && s.texts[0] === MSG3ED, s };
    }, 4000);
    H.check(results, 'Q4a 编辑 Enter 提交后行文案更新', edited.ok, JSON.stringify(edited.s || {}));

    // ── Q5 本轮收尾后自动推送
    const pushed = await waitFor(async () => {
      const s = await queueState(page);
      return { ok: s.rows === 0 && net.stream === 2, s: s, net: net };
    }, 90000);
    H.check(results, 'Q5a 本轮结束后待发队列清空且自动推送 1 条', pushed.ok,
      JSON.stringify(pushed.s || {}) + ' net=' + JSON.stringify(net));
    const saw = await waitFor(async () => ({ ok: await modelSaw(MSG3ED) }), 30000);
    H.check(results, 'Q5b 编辑后的文案真的作为用户文本进了模型上下文', saw.ok,
      'calls=' + (await fakeCalls()).length);

    // ── Q3 插话落库 + Q5c 两轮收尾
    const msgs = (await getJson(workerApi() + '/messages?limit=500')).json.data || [];
    const userTexts = msgs.filter(m => m && m.role === 'user').map(m => String(m.content || ''));
    H.check(results, 'Q3a 插话那句话已写进会话消息（信箱随 run 消失，落库才可靠）',
      userTexts.some(t => t.indexOf(MSG2) >= 0), 'users=' + userTexts.length);
    H.check(results, 'Q3b 自动推送的那句也落库了',
      userTexts.some(t => t.indexOf(MSG3ED) >= 0), 'users=' + userTexts.length);
    const round1Done = await waitFor(() => sessionIdle(page), 60000);
    H.check(results, 'Q5c 服务端已无非终态任务（推送的那轮也收尾）', round1Done.ok, JSON.stringify(round1Done.list));

    // ── Q8a 每句话的用户气泡恰好 1 个（本地乐观渲染 + done 帧 history 重渲染不得并存）
    const b1 = await H.countUserBubbles(page, MSG1);
    const b2 = await H.countUserBubbles(page, MSG2);
    const b3 = await H.countUserBubbles(page, MSG3ED);
    H.check(results, 'Q8a 三句话的用户气泡各 1 个', b1 === 1 && b2 === 1 && b3 === 1, [b1, b2, b3].join(','));

    // ── Q6 刷新持久化：在飞时 reload，队列必须从 localStorage 重建
    await sendViaUI(page, '队列套件第二轮SLOW 刷新持久化专用');
    const started2 = await waitFor(async () => {
      const calls = await fakeCalls();
      return { ok: calls.some(c => String(c.dump || '').indexOf('刷新持久化专用') >= 0), n: calls.length };
    }, 15000);
    if (!started2.ok) throw new Error('第二轮 15s 内没进假模型，前置条件不满足（R6 fail-fast）');
    await page.waitForTimeout(800);
    await sendViaUI(page, '刷新前排队一');
    await page.waitForTimeout(400);
    await sendViaUI(page, '刷新前排队二');
    await page.waitForTimeout(600);
    const beforeReload = await queueState(page);
    H.check(results, 'Q6a 刷新前待发 2 行', beforeReload.rows === 2, JSON.stringify(beforeReload));

    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(4000);
    const afterReload = await waitFor(async () => {
      const s = await queueState(page);
      return { ok: s.rows === 2, s: s };
    }, 12000);
    H.check(results, 'Q6b 刷新后队列从 localStorage 原样重建（还是 2 行、文案一致）', afterReload.ok,
      JSON.stringify(afterReload.s || {}));

    if (afterReload.ok) {
      await page.click('.lq-row[data-qid="' + afterReload.s.ids[1] + '"] [data-qact="del"]');
      const afterDel = await waitFor(async () => {
        const s = await queueState(page);
        return { ok: s.rows === 1 && s.texts[0] === afterReload.s.texts[0], s: s };
      }, 6000);
      H.check(results, 'Q6c 🗑 只删掉点的那一行（2 → 1，另一行文案不变）', afterDel.ok,
        JSON.stringify(afterDel.s || {}));
      await page.click('.lq-row[data-qid="' + afterDel.s.ids[0] + '"] [data-qact="del"]');
      const emptied = await waitFor(async () => {
        const s = await queueState(page);
        return { ok: s.rows === 0 && s.hidden === true, s: s };
      }, 6000);
      H.check(results, 'Q6d 清空后整块重新隐藏（也不会留下空壳键）', emptied.ok, JSON.stringify(emptied.s || {}));
    }

    // ── Q9 点「停止」之后：那句「不会自动推送」是改版后唯一的安全信号，必须真浏览器里看得见
    await sendViaUI(page, '队列套件第三轮SLOW 停止后不得自动推送');
    const started3 = await waitFor(async () => {
      const calls = await fakeCalls();
      return { ok: calls.some(c => String(c.dump || '').indexOf('停止后不得自动推送') >= 0), n: calls.length };
    }, 15000);
    if (!started3.ok) throw new Error('第三轮 15s 内没进假模型，无法判定「停止后不推送」（R6 fail-fast）');
    await page.waitForTimeout(600);
    await sendViaUI(page, '停止时还排在队列里的一条');
    await page.waitForTimeout(600);
    const streamAtStop = net.stream;
    // 「停止」与「发送」是同一颗按钮：忙 + 输入框为空 = 停止。
    await page.fill('#chatInput', '');
    await page.click('#btnSend');
    const stopped = await waitFor(async () => {
      const s = await queueState(page);
      return { ok: s.rows === 1 && s.nonRow.length === 1 && /不会自动推送/.test(s.nonRow[0]), s };
    }, 8000);
    H.check(results, 'Q9a 点停止后：待发那条仍在，上方出现唯一一行「不会自动推送」播报',
      stopped.ok, JSON.stringify(stopped.s || {}));
    const warnInk = await page.evaluate(() => {
      const w = document.querySelector('#localQueue .lq-stopped');
      const t = document.querySelector('#localQueue .lq-text');
      return {
        warn: w ? getComputedStyle(w).color : '',
        row: t ? getComputedStyle(t).color : ''
      };
    });
    H.check(results, 'Q9b 播报用告警色，不是待发文案的同一色（同色等于没有播报）',
      !!warnInk.warn && warnInk.warn !== warnInk.row, JSON.stringify(warnInk));
    // 推送只发生在「这一轮收尾」时刻：先等它真的进终态，再多等一拍看有没有包
    const afterStopIdle = await waitFor(() => sessionIdle(page), 60000);
    await page.waitForTimeout(3000);
    const quiet = await queueState(page);
    H.check(results, 'Q9c 该轮已收尾却仍未自动推送（/chat/stream 计数不变、行还在）',
      afterStopIdle.ok && net.stream === streamAtStop && quiet.rows === 1,
      'idle=' + afterStopIdle.ok + ' stream=' + net.stream + '/' + streamAtStop + ' rows=' + quiet.rows);

    // ── Q7 空闲时插话必须被明确拒绝（绝不「顺手入队」）
    const idle = await waitFor(() => sessionIdle(page), 90000);
    if (!idle.ok) throw new Error('等待所有任务收尾超时，无法判定「空闲时插话」的行为');
    // 探针前后各取一次基线：本断言管的是【应用自己】有没有报错，
    // 而 Q7 故意打出的 409 会让 Chrome 记一条 "Failed to load resource ... 409" —— 那是
    // 浏览器对非 2xx 资源的固有噪声（真实场景里用户点「插话」撞上收尾也是同一条），
    // 不是应用异常。因此只放行这一类，其余（含 Uncaught / TypeError）照旧判红。
    const errBeforeProbe = h.errors.length;
    const rejected = await page.evaluate(async arg => {
      const r = await fetch(arg.u, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ message: '空闲时不该被受理的插话', sessionId: arg.sid })
      });
      let code = '';
      try { code = (await r.json()).code || ''; } catch (e) { /* 交给断言报出去 */ }
      return { status: r.status, code: code };
    }, { u: workerApi() + '/chat/interject', sid: await sessionId(page) });
    H.check(results, 'Q7 没有在飞任务时插话 → 409 NOT_RUNNING',
      rejected.status === 409 && rejected.code === 'NOT_RUNNING', JSON.stringify(rejected));

    const probeErrors = h.errors.slice(errBeforeProbe).filter(t => !/409 \(Conflict\)/.test(t));
    const appErrors = h.errors.slice(0, errBeforeProbe).concat(probeErrors);
    H.check(results, 'Q8b 应用侧 console.error 为 0（放行探针自己的 409 资源日志）',
      appErrors.length === 0, appErrors.slice(0, 3).join(' | '));
    H.check(results, 'Q8c pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('[e2e] 异常：' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
    if (browser) await H.finish(results, browser, 2);
    return;
  }
  await H.finish(results, browser);
})();
