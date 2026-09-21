// 验证：聊天区整块重建（renderHistory 的 innerHTML=''）期间与之后，用户消息与实时轨迹都不被画坏。
//
// 对应的真实故障（用户截图）：画布 run 正在跑（输入框显示「生成中…」），聊天区却只剩两串
// 一模一样的「我自己刚发的那句话」，整条执行轨迹不见；点刷新才恢复正常。
//
// 守护的硬指标：
//   1) 恢复暂存的用户消息必须渲染成【用户】气泡，且不随重建次数增长
//      （旧缺陷：暂存锚点 _pendingSubmit 不带 role，喂给 renderMessage 后命中
//       `m.role || 'assistant'` → 用户的话被画成助手气泡；且渲染时又回写一次锚点，
//       loadHistory 里 renderHistory 与它自己各调一次 maybeRestorePendingSubmit → 每轮长两条）；
//   2) run 在飞时重建后，Trace 必须与已脱离文档的 live 消息解绑、S.live 作废，
//      但**保留**事件缓冲 —— 否则下一个 round 帧的 finish() 会把缓冲清空，本轮轨迹永久丢失；
//   3) 重建后若本轮只剩纯工具节点（不再有 round/delta 帧），node_run 帧自己也要能把挂载点补回来；
//   4) 按轮切块以 node_run 帧自带的 round 为准：每轮一个块、同一次执行（nodeId#step）只有一个
//      节点行。图1 的实时重复渲染就出在这里 —— 意图路由画布的入口节点只跑第 1 轮，靠「入口
//      节点名重出现」猜轮次边界猜不出来，本轮模型节点的 running 行被画进上一块、done 行又在新
//      块里另起一行；
//   5) 帧不带 round（老引擎/老数据）时，「入口节点重执行」兜底判据仍能把标准 ReAct 画布切开。
//
// 约定（对齐 e2e 范式）：WID 由 argv[2] 透传，BASE 取 process.env.MOWEN_E2E_BASE。
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://localhost:8399';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

// 只在测试里出现的任务文本，避免与真实历史撞车。
const MARK = 'REBUILD-ECHO-7X';

/** 统计 #chatBody 下指定 role 的气泡中含 text 的**个数**（R7：计数而非 indexOf）。 */
function countBubbles(page, role, text) {
  return page.evaluate(a => {
    const nodes = document.querySelectorAll('#chatBody .tmsg.' + a[0]);
    let n = 0;
    for (const el of nodes) if ((el.innerText || '').indexOf(a[1]) >= 0) n++;
    return n;
  }, [role, text]);
}

const traceBlocks = page =>
  page.evaluate(() => document.querySelectorAll('#chatBody .trace-inline').length);

/** 每个轨迹块（.trace-inline）里的节点行名称序列（按 DOM 顺序，只数直属行）。 */
const blocksOf = page => page.evaluate(() => Array.prototype.map.call(
  document.querySelectorAll('#chatBody .trace-inline'),
  el => Array.prototype.map.call(el.querySelectorAll(':scope > .trace-row > .trace-row-head .trace-node-name'),
    n => n.textContent)));

/** 整页内某个「一次执行」的复合键（nodeId#step）建了几行 —— >1 即同一次执行被渲染两遍。 */
const rowCount = (page, key) => page.evaluate(a =>
  document.querySelectorAll('#chatBody .trace-inline [data-row="' + a[0] + '"]').length, [key]);

/** 注入一帧 node_run（必须走 app.js 的帧分发，那里才有 live 挂载复位判定）。 */
function feedNodeRun(page, nodeId, nodeType, taskDesc, step) {
  return page.evaluate(a => {
    window.__mowen_test.onEventFrame({
      event: 'node_run', runId: 'r-e2e', nodeId: a[0], nodeType: a[1],
      taskDesc: a[2], status: 'running', step: a[3]
    });
  }, [nodeId, nodeType, taskDesc, step]);
}

/** 注入任意帧（默认 node_run；传 event:'round' 即轮次帧）。node_run 带 round = 新引擎口径。 */
function feed(page, frame) {
  return page.evaluate(a => {
    window.__mowen_test.onEventFrame(Object.assign({ event: 'node_run', runId: 'r-e2e' }, a));
  }, frame);
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);
    check('前端可用：__mowen_test / Trace / __renderHistoryForTest 均在位',
      await page.evaluate(() => !!(window.__mowen_test && window.__mowen_test.onEventFrame &&
        window.Trace && window.Trace._state && window.__renderHistoryForTest)));

    // ══ 1. 恢复锚点：角色必须是 user，且不随重建增长 ══════════════════════
    await page.evaluate(a => {
      const S = window.__mowen_test.getS();
      S.sessionId = a[1];
      S.busy = false;
      S.live = null;
      // 复刻 send() 里 renderUserMessageLocal 存下的锚点形状（关键：本来就不带 role）
      S._pendingSubmit = { content: a[0], images: [], attachments: [], createdAt: Date.now(), sessionId: a[1] };
    }, [MARK, 'e2e-rebuild-sess']);

    await page.evaluate(() => window.__renderHistoryForTest([]));
    check('重建 1 次：锚点渲染成【用户】气泡（恰好 1 个）',
      (await countBubbles(page, 'user', MARK)) === 1);
    check('重建 1 次：没有任何助手气泡冒领用户文本',
      (await countBubbles(page, 'assistant', MARK)) === 0);

    await page.evaluate(() => {
      window.__renderHistoryForTest([]);
      window.__renderHistoryForTest([]);
    });
    check('连续重建：用户气泡仍恰好 1 个（不随重建次数增长）',
      (await countBubbles(page, 'user', MARK)) === 1,
      'count=' + (await countBubbles(page, 'user', MARK)));
    check('连续重建：助手气泡仍为 0',
      (await countBubbles(page, 'assistant', MARK)) === 0);

    // ══ 2. run 在飞时重建：解绑孤儿 wrap、保留缓冲、下一帧能重挂 ═══════════
    await page.evaluate(() => {
      window.Trace.clear();
      const S = window.__mowen_test.getS();
      S.busy = true;
      S.live = null;
    });
    await feedNodeRun(page, 'n-a', 'model', '任务处理-A', 1);
    await page.evaluate(() => window.__mowen_test.roundSep({ round: 1, max: 2 }));
    check('运行期：第 1 轮实时轨迹块已挂上', (await traceBlocks(page)) >= 1);
    check('运行期：节点行「任务处理-A」可见', await H.hasText(page, '任务处理-A'));

    await page.evaluate(() => window.__renderHistoryForTest([]));
    const probe = await page.evaluate(() => {
      const T = window.Trace, S = window.__mowen_test.getS();
      return {
        liveWrapNull: T._state.liveWrap === null,
        liveNull: !S.live,
        lost: S._liveMountLost === true,
        // 重建后聊天区不该还留着那个已脱离文档的旧轨迹块
        blocks: document.querySelectorAll('#chatBody .trace-inline').length
      };
    });
    check('重建后：Trace 与已脱离文档的 live wrap 解绑', probe.liveWrapNull === true);
    check('重建后：S.live 作废（后续 delta 不再写进看不见的孤儿节点）', probe.liveNull === true);
    check('重建后：标记「挂载点已丢」，供 node_run 帧自行补挂', probe.lost === true);
    check('重建后：旧轨迹块确实已不在 DOM 里', probe.blocks === 0);

    // 纯工具轮：此后不再有 round/delta 帧，只能靠 node_run 自己补挂
    await feedNodeRun(page, 'n-b', 'tool', '执行工具-B', 1);
    check('重建后仅靠 node_run 帧即可重挂轨迹',
      (await traceBlocks(page)) >= 1 && (await H.hasText(page, '执行工具-B')));

    // ══ 3. 再重建一次：缓冲必须活过 round 帧边界的 finish() ════════════════
    // 这里**直接喂 Trace**（不经 app.js 的帧分发），刻意复刻最坏时序：重建后先到的只有轨迹
    // 事件、live 还没重挂 → 事件进 pending；随后 round 帧的 finish() 若把 pending 当「上一轮
    // 已结束」清掉，这一轮的节点行就永久消失了（正是旧缺陷里「刷新才有轨迹」的那一半）。
    await page.evaluate(() => window.__renderHistoryForTest([]));
    await page.evaluate(() => {
      window.Trace.onNodeRun({
        event: 'node_run', runId: 'r-e2e', nodeId: 'n-c', nodeType: 'model',
        taskDesc: '模型思考-C', status: 'running', step: 2
      });
    });
    check('重建后未重挂前：事件进 pending 而非错画进已脱离文档的旧轨迹',
      await page.evaluate(() => window.Trace._state.pending.length > 0));
    await page.evaluate(() => window.__mowen_test.roundSep({ round: 2, max: 2 }));
    check('round 帧边界：重建时缓冲的节点行未被 finish() 清掉',
      await H.hasText(page, '模型思考-C'));
    check('round 帧边界：按轮分隔仍正常下发', await H.hasText(page, '第 2 / 2 轮'));

    await page.evaluate(() => { window.__mowen_test.getS().busy = false; });

    // ══ 4. 按轮切块：node_run 帧自带的 round 是权威轮次边界（意图路由画布） ══
    // 图1 的真实形态：入口「意图识别」只执行第 1 轮，第 2 轮起不再重出现 —— 「入口节点名重
    // 出现」这条兜底判据失效，本轮模型节点的 running 行被画进上一块，它的 done 行又在新块里
    // 另起一行（同一次执行渲染两遍，且本轮推理落在上一块）。
    await page.evaluate(() => {
      window.__renderHistoryForTest([]);
      window.Trace.clear();
      const S = window.__mowen_test.getS();
      S.busy = true;
      S.live = null;
      S._liveMountLost = false;
    });
    // 第 1 轮：意图识别（round=0，引擎在首个模型调用之前的节点给 0）+ 模型 + 分支 + 工具
    await feed(page, { nodeId: 'n-intent', nodeType: 'intent', taskDesc: '意图识别', step: 1, status: 'running', round: 0 });
    await feed(page, { nodeId: 'n-intent', nodeType: 'intent', taskDesc: '意图识别', step: 1, status: 'done', round: 0, output: '问答' });
    await feed(page, { nodeId: 'n-model', nodeType: 'model', taskDesc: '任务处理', step: 2, status: 'running', round: 1 });
    await feed(page, { event: 'round', round: 1, max: 3 });
    await feed(page, { nodeId: 'n-model', nodeType: 'model', taskDesc: '任务处理', step: 2, status: 'done', round: 1, hasToolCalls: true, output: '轮1产出' });
    await feed(page, { nodeId: 'n-branch', nodeType: 'branch', taskDesc: '是否调用工具', step: 3, status: 'done', round: 1 });
    await feed(page, { nodeId: 'n-tools', nodeType: 'tools', taskDesc: '执行工具', step: 4, status: 'done', round: 1, output: '工具结果' });
    // 第 2 轮：**模型节点 running 帧先到、round 帧后到**（引擎时序），且本轮不再有意图识别
    await feed(page, { nodeId: 'n-model', nodeType: 'model', taskDesc: '任务处理', step: 5, status: 'running', round: 2 });
    await feed(page, { event: 'round', round: 2, max: 3 });
    await feed(page, { nodeId: 'n-model', nodeType: 'model', taskDesc: '任务处理', step: 5, status: 'done', round: 2, hasToolCalls: true, output: '轮2产出' });
    await feed(page, { nodeId: 'n-branch', nodeType: 'branch', taskDesc: '是否调用工具', step: 6, status: 'done', round: 2 });
    await feed(page, { nodeId: 'n-tools', nodeType: 'tools', taskDesc: '执行工具', step: 7, status: 'done', round: 2, output: '工具结果' });
    // 第 3 轮：最终答复（无工具调用）
    await feed(page, { nodeId: 'n-model', nodeType: 'model', taskDesc: '任务处理', step: 8, status: 'running', round: 3 });
    await feed(page, { event: 'round', round: 3, max: 3 });
    await feed(page, { nodeId: 'n-model', nodeType: 'model', taskDesc: '任务处理', step: 8, status: 'done', round: 3, hasToolCalls: false, output: '最终答复' });

    const blocks = await blocksOf(page);
    check('按 round 切块：3 轮 = 3 个轨迹块', blocks.length === 3,
      'blocks=' + JSON.stringify(blocks.map(b => b.length)));
    check('按 round 切块：各块行数 = 4 / 3 / 1',
      blocks.length === 3 && blocks[0].length === 4 && blocks[1].length === 3 && blocks[2].length === 1,
      JSON.stringify(blocks));
    check('第 2 轮的 running 行没被画进上一块（本轮首行即本轮模型节点）',
      blocks.length === 3 && blocks[1][0] === '任务处理', JSON.stringify(blocks[1]));
    check('同一次执行（n-model#5）全局只有 1 个节点行（图1 重复渲染已消）',
      (await rowCount(page, 'n-model#5')) === 1, 'count=' + (await rowCount(page, 'n-model#5')));
    check('按轮分隔线随 round 帧下发（第 2 / 3、第 3 / 3 轮）',
      (await H.hasText(page, '第 2 / 3 轮')) && (await H.hasText(page, '第 3 / 3 轮')));

    // ══ 5. 兜底判据仍在位：帧不带 round（老引擎/老数据）时靠入口节点重执行切块 ═════
    await page.evaluate(() => {
      window.__renderHistoryForTest([]);
      window.Trace.clear();
      const S = window.__mowen_test.getS();
      S.busy = true;
      S.live = null;
      S._liveMountLost = false;
    });
    await feed(page, { nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', step: 1, status: 'running' });
    await feed(page, { event: 'round', round: 1, max: 2 });
    await feed(page, { nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', step: 1, status: 'done', hasToolCalls: true });
    await feed(page, { nodeId: 't1', nodeType: 'tools', taskDesc: '执行工具', step: 2, status: 'done', output: 'x' });
    await feed(page, { nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', step: 3, status: 'running' });
    await feed(page, { event: 'round', round: 2, max: 2 });
    check('无 round 字段时：入口节点重执行仍能切出新块（ReAct 画布兜底）',
      (await blocksOf(page)).length === 2, JSON.stringify(await blocksOf(page)));

    await page.evaluate(() => { window.__mowen_test.getS().busy = false; });

    // ══ 6. 全程无 JS 报错 ═════════════════════════════════════════════════
    check('pageerror = 0', h.pageErrors.length === 0, h.pageErrors.join(' | '));
    check('console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
  } catch (e) {
    check('脚本执行未抛异常', false, String(e && e.message || e));
  } finally {
    await H.finish(results, browser);
  }
})();
