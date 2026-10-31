// 验证：done 收口后的实时 DOM 与 reload 后由历史重建的 DOM **结构签名序列相等**。
//
// 对应 docs/render-stream-consistency.md 的一致性契约（§0）：两条链路允许流式中途是
// 「半成品形态」，但一轮结束后必须收敛到同一棵树——刷新侧只有 chat_events/展示副本一份数据源，
// 若实时终态还留着只有帧流水线才能拼出的形状（旧 D1：工具卡两边各拼一遍；旧 D3：推理摘要
// 80/120 两套截断），刷新一次就会「换一副面孔」，用户读到的是同一轮执行的两个版本。
//
// 比对方式：不逐像素、不比 innerHTML（属性顺序/展开态噪音会淹没有效信号），而是把 #chatBody
// 压成一条 **token 序列**：每个承重节点（气泡 / 轨迹行 / 工具卡 / 推理行 / 轮次分隔）按
// 「类别 + 关键文案」出一个 token，两边序列做逐项相等断言，并打印第一处分叉帮助归因。
//
// 约定（对齐 e2e 范式）：WID 由 argv[2] 透传，BASE 取 process.env.MOWEN_E2E_BASE。
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8431';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

const norm = s => String(s == null ? '' : s).replace(/\s+/g, ' ').trim();
const cap = (s, n) => (s.length > n ? s.slice(0, n) + '…' : s);

// 等 chatStatus 回到「空闲」= 整轮收尾（SSE DONE + recorder Finish 屏障 + 可能的历史重建）。
async function waitIdle(page, maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    const s = norm(await page.textContent('#chatStatus'));
    if (s === '空闲') return Date.now() - t0;
    await page.waitForTimeout(300);
  }
  return -1;
}

/** #chatBody 的结构签名：按 DOM 顺序（含嵌套，querySelectorAll 天然文档序）逐节点出 token。 */
function signature(page) {
  return page.evaluate(() => {
    const root = document.querySelector('#chatBody');
    if (!root) return [];
    const norm = s => String(s == null ? '' : s).replace(/\s+/g, ' ').trim();
    const cap = (s, n) => (s.length > n ? s.slice(0, n) + '…' : s);
    const toks = [];
    root.querySelectorAll('.tmsg, .trace-inline, .trace-row, .round-sep, .toolcard').forEach(el => {
      if (el.classList.contains('tmsg')) {
        const role = el.classList.contains('user') ? 'user'
          : el.classList.contains('notice') ? 'notice'
            : el.classList.contains('error') ? 'error'
              : el.classList.contains('review') ? 'review' : 'assistant';
        toks.push('BUBBLE:' + role + ':' + cap(norm(el.innerText), 200));
      } else if (el.classList.contains('trace-inline')) {
        toks.push('BLOCK:head=' + cap(norm(el.innerText), 120));
      } else if (el.classList.contains('trace-row')) {
        const name = norm((el.querySelector(':scope > .trace-row-head .trace-node-name') || {}).textContent);
        toks.push('ROW:' + (el.classList.contains('running') ? 'running' : 'done') + ':' + (name || '?'));
      } else if (el.classList.contains('round-sep')) {
        toks.push('SEP:' + cap(norm(el.innerText), 40));
      } else if (el.classList.contains('toolcard')) {
        if (el.classList.contains('reasoning-card')) return; // 推理卡由所属 .tool-inline 的 token 承载
        const name = norm((el.querySelector('.tname') || {}).textContent);
        const state = norm((el.querySelector('.tstate') || {}).textContent);
        const cls = el.classList.contains('ok') ? 'ok' : el.classList.contains('fail') ? 'fail' : 'run';
        toks.push('CARD:' + cls + ':' + name + '|' + state);
      }
    });
    // 推理行（.tool-inline 里的 📄 推理 摘要行）：label 文案是 D3 口径的直接读数。
    root.querySelectorAll('.tool-inline').forEach(el => {
      const label = norm((el.querySelector(':scope > .tool-inline-row .tool-label') || {}).textContent);
      if (label.indexOf('推理') === 0) toks.push('REASON:' + cap(label, 140));
    });
    return toks;
  });
}

/** 两条 token 序列的第一处分叉（供失败信息直接指认漂移形态）。 */
function firstDiff(a, b) {
  const n = Math.max(a.length, b.length);
  for (let i = 0; i < n; i++) {
    if (a[i] !== b[i]) return '@' + i + ' live=' + (a[i] || '(缺)') + ' reload=' + (b[i] || '(缺)');
  }
  return '';
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 1. 真跑一轮画布：write_file → run_terminal_cmd → 纯文本收尾（fake_llm_canvas 剧本）
    await page.fill('#chatInput', 'CANVAS_JS 请写出 hello.js 并运行它');
    await page.click('#btnSend');
    const tIdle = await waitIdle(page, 180000);
    check('画布轮跑完（chatStatus 回到空闲）', tIdle >= 0, 't=' + tIdle + 'ms');

    // 收口后额外静置：mermaid/懒渲染等异步补丁都应已落地。
    await page.waitForTimeout(1500);
    const live = await signature(page);
    check('前置：终态 DOM 确有工具折叠卡（≥2 张：write_file + run_terminal_cmd）',
      live.filter(t => t.indexOf('CARD:') === 0).length >= 2,
      'cards=' + JSON.stringify(live.filter(t => t.indexOf('CARD:') === 0)));
    check('前置：终态 DOM 确有轨迹块与节点行',
      live.some(t => t.indexOf('BLOCK:') === 0) && live.some(t => t.indexOf('ROW:') === 0),
      'tokens=' + live.length);
    check('前置：没有停在「执行中」残影的节点行（除末节点外应收口）',
      !live.some(t => t.indexOf('ROW:running') === 0),
      live.filter(t => t.indexOf('ROW:running') === 0).join(' | '));
    check('前置：工具卡全部终态（无 run 半成品格）',
      !live.some(t => t.indexOf('CARD:run') === 0));

    // 「完成 · Nms」计时必须可见（recorder 落 ms、重建侧读 it.ms 的接线证明）。
    check('工具卡带「完成 · 毫秒」终态文案',
      live.some(t => /^CARD:ok:.+\|完成 · \d+/.test(t)),
      live.filter(t => t.indexOf('CARD:') === 0).join(' | '));

    // live 收口即空闲：停止/DONE 的 setBusy(false) 必须当场熄灭全部呼吸态（缺陷①前端侧）。
    const breathLive = await page.evaluate(() => document.querySelectorAll('#chatBody .rf-trace-running').length);
    check('live 收口后（空闲）呼吸节点为 0', breathLive === 0, 'breathing=' + breathLive);

    // ── 2. reload：整页重开会话，由 chat-history → buildFromRows 重建
    await page.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(3000);
    await page.evaluate(id => window.selectWorker(id), WID);
    await page.waitForTimeout(3000);
    const re = await signature(page);
    check('前置：reload 侧也重建出工具卡', re.filter(t => t.indexOf('CARD:') === 0).length >= 2);

    // ── 2b. 2026-09-25 截图两缺陷的直接断言（docs/render-stream-consistency.md D9/D10）：
    //   ① 任务停了不该还有呼吸节点（空闲态一枚都不留，reload 重建侧）；
    //   ② 所有非正文消息（推理折叠行 / 工具卡）必须挂在轨迹节点之下，不得平铺在气泡层。
    // 签名与 DOM 查询之间留一拍：dedupe 在 renderHistory 尾部同步跑，但 mermaid/懒补丁可能晚到。
    await page.waitForTimeout(800);
    const nest = await page.evaluate(() => {
      const out = { breathing: 0, flat: [], traceBlocks: 0 };
      document.querySelectorAll('#chatBody .rf-trace-running').forEach(() => out.breathing++);
      document.querySelectorAll('#chatBody .trace-inline').forEach(() => out.traceBlocks++);
      document.querySelectorAll('#chatBody .tool-inline, #chatBody .toolcard').forEach(el => {
        if (!el.closest('.trace-inline')) {
          const n = el.querySelector('.tool-label, .tname');
          out.flat.push((n ? n.textContent : el.className).trim().slice(0, 40));
        }
      });
      return out;
    });
    check('reload 空闲态呼吸节点为 0（「任务停了还在呼吸」修复的 DOM 判据）',
      nest.breathing === 0, 'breathing=' + nest.breathing);
    check('reload 非正文行/卡全部嵌在轨迹块之下（无平铺推理行与裸工具卡）',
      nest.traceBlocks > 0 && nest.flat.length === 0,
      'blocks=' + nest.traceBlocks + ' flat=' + JSON.stringify(nest.flat.slice(0, 4)));

    // ── 3. 核心断言：两序列逐项相等
    const same = live.length === re.length && live.every((t, i) => t === re[i]);
    check('【契约】done 终态 DOM 与 reload 重建 DOM 结构签名相等',
      same,
      same ? 'len=' + live.length : 'len live=' + live.length + ' reload=' + re.length +
        (same ? '' : ' 首个分叉 ' + firstDiff(live, re)));
    if (!same) {
      console.log('  live   = ' + JSON.stringify(live, null, 1));
      console.log('  reload = ' + JSON.stringify(re, null, 1));
    }

    // ── 4. 内容级抽查：刷新侧不只是「有卡」，参数/结果都得在
    const reload = await page.evaluate(() => {
      const out = { args: 0, result: 0, names: [] };
      document.querySelectorAll('#chatBody .toolcard').forEach(c => {
        if (c.classList.contains('reasoning-card')) return;
        if (c.querySelector('.targs')) out.args++;
        const pre = c.querySelector('pre:last-of-type');
        if (pre && normOf(pre.textContent).length > 0) out.result++;
        const n = c.querySelector('.tname');
        if (n) out.names.push(normOf(n.textContent));
      });
      function normOf(s) { return String(s || '').replace(/\s+/g, ' ').trim(); }
      return out;
    });
    check('reload 工具卡含参数区（args 由 tool_start 帧缓存落 _tv 段）', reload.args >= 2,
      JSON.stringify(reload));
    check('reload 工具卡含结果区且非空（write_file/run 输出回读）', reload.result >= 2,
      JSON.stringify(reload));
    check('reload 工具卡点名到具体工具',
      reload.names.some(n => n === 'write_file') && reload.names.some(n => n === 'run_terminal_cmd'),
      JSON.stringify(reload.names));

    // ── 5. 全程零未捕获异常
    check('pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
    check('console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));

    await page.screenshot({ path: require('path').join(__dirname, '.run', 'verify_render_parity.png') });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    check('脚本执行未抛异常', false, String(e && e.message || e));
  } finally {
    await H.finish(results, browser);
  }
})();
