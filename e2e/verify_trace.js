// 执行轨迹 UI 真实浏览器验证（Reflection Graph Trace · 嵌入回复前 / 极简折叠版）。
// 启动系统 Chrome，加载 SPA，构造一条助手 live 消息（含「推理」折叠行）并 bindLive，注入合成
// node_run / edge_taken 事件，断言：轨迹容器嵌入回复气泡之前、产出挂在节点名下且默认收缩隐藏、
// 点击箭头展开显示、执行中节点带「渐变呼吸」动效、本轮推理内容挂到思考节点名下、
// 节点名/执行轮数索引、条件分支命中详情折叠到所属节点下（规则 R7）、
// 右侧 dock「执行轨迹」镜像面板已移除（轨迹只在回复内出现一次，避免重复）。
// 约定（对齐 e2e 范式）：WID 由 argv[2] 透传（此处仅占位），BASE 取 process.env.MOWEN_E2E_BASE。
const { chromium } = require('playwright-core');

const BASE = process.env.MOWEN_E2E_BASE || 'http://localhost:8399';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';

(async () => {
  const results = [];
  const ok = (name, cond, extra) => results.push({ name, pass: !!cond, extra: extra || '' });
  let browser;
  try {
    browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
    const page = await browser.newPage();
    const pageErrors = [];
    page.on('pageerror', e => pageErrors.push(String(e)));
    // 确定化：拦截 workers 列表返回空 —— SPA boot 会自动选中第一个 worker 并 loadHistory
    // 清空 chatBody（renderHistory innerHTML=''），与下方合成轨迹注入竞态（偶发把注入内容整块清掉）。
    // 本脚本只测 Trace 模块行为，不依赖任何真实 worker（WID 仅占位），空列表即无自动选中、无清空。
    await page.route('**/api/ai/workers', route =>
      route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true,"data":[]}' }));
    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    // 等待 Trace 模块与 #chatBody 就绪
    await page.waitForFunction(() => !!window.Trace && !!document.getElementById('chatBody'), null, { timeout: 15000 });
    ok('Trace 模块已加载', true);

    // 构造一条助手 live 消息（含「推理」折叠行 .tool-inline/.reasoning-card）并 bindLive。
    // 真实环境由 app.js newLive 调用，此处复刻同样的 DOM 结构。
    await page.evaluate(() => {
      const bd = document.getElementById('chatBody');
      const wrap = document.createElement('div');
      wrap.className = 'tmsg assistant';
      wrap.appendChild(document.createElement('div')).className = 'who';

      const reasoning = document.createElement('div');
      reasoning.className = 'tool-inline';
      const rrow = document.createElement('div'); rrow.className = 'tool-inline-row';
      const rlabel = document.createElement('span'); rlabel.className = 'tool-label';
      rlabel.textContent = '推理 用户想要用 HTML 模拟太阳系…';
      rrow.appendChild(rlabel);
      const rpanel = document.createElement('div'); rpanel.className = 'tool-panel';
      const rcard = document.createElement('div'); rcard.className = 'toolcard reasoning-card';
      const rtext = document.createElement('div'); rtext.className = 'rtext';
      rtext.textContent = '用户想要用 HTML 模拟太阳系。这应该是一个包含 CSS 动画和/或 JavaScript 的太阳系模拟。';
      rcard.appendChild(rtext);
      rpanel.appendChild(rcard);
      reasoning.appendChild(rrow);
      reasoning.appendChild(rpanel);
      wrap.appendChild(reasoning);

      wrap.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap);
      window.Trace.bindLive(wrap);
      window.__vtWrap = wrap; // 确定性引用：避免历史消息里的 .tmsg.assistant 污染 querySelector
    });

    // 注入合成轨迹事件（覆盖：model 完成、branch 运行→命中、tools 完成、end 完成；start 应被忽略）
    await page.evaluate(() => {
      const runId = 'trace-e2e-run';
      window.Trace.onNodeRun({ runId, nodeId: 'start', nodeType: 'start', taskDesc: '开始', status: 'running', step: 0 });
      window.Trace.onNodeRun({ runId, nodeId: 'start', nodeType: 'start', taskDesc: '开始', status: 'done', step: 0 });

      window.Trace.onNodeRun({ runId, nodeId: 'n1', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 1 });
      window.Trace.onNodeRun({ runId, nodeId: 'n1', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, output: '你好，这是模型回复。' });

      window.Trace.onNodeRun({ runId, nodeId: 'n2', nodeType: 'branch', taskDesc: '是否调用工具', status: 'running', step: 2, startedAt: 3 });
      window.Trace.onEdgeTaken({ runId, fromNodeId: 'n2', toNodeId: 'n3', label: '有工具', reason: 'tool_calls=2 > 0（有工具调用）' });
      window.Trace.onNodeRun({ runId, nodeId: 'n2', nodeType: 'branch', taskDesc: '是否调用工具', status: 'done', step: 2, startedAt: 3, endedAt: 4 });

      window.Trace.onNodeRun({ runId, nodeId: 'n3', nodeType: 'tools', taskDesc: '执行工具', status: 'running', step: 3, startedAt: 5 });
      window.Trace.onNodeRun({ runId, nodeId: 'n3', nodeType: 'tools', taskDesc: '执行工具', status: 'done', step: 3, startedAt: 5, endedAt: 6, output: '调用了 2 个工具。' });

      window.Trace.onNodeRun({ runId, nodeId: 'n4', nodeType: 'end', taskDesc: '结束', status: 'done', step: 4, startedAt: 7, endedAt: 8 });
    });

    // 断言 1：轨迹容器嵌在 bubble 之前，且含 4 个节点行（start 被忽略）
    const info = await page.evaluate(() => {
      const wrap = window.__vtWrap || document.querySelector('.tmsg.assistant');
      const inline = wrap && wrap.querySelector('.trace-inline');
      const bubble = wrap && wrap.querySelector('.bubble');
      const rows = inline ? inline.querySelectorAll('.trace-row') : [];
      const names = Array.prototype.map.call(rows, r => r.querySelector('.trace-node-name').textContent);
      // 分支命中详情归属「是否调用工具」节点自身（后端 parent_id = 分支节点 guid）：
      // 折叠态随节点一起隐藏，展开节点才可见（规则 R7）。
      let branchText = '', branchHiddenWhenCollapsed = null, branchVisibleWhenExpanded = null;
      for (const r of rows) {
        if (r.querySelector('.trace-node-name').textContent === '是否调用工具') {
          const det = r.querySelector('.trace-branch-detail');
          if (det) {
            branchText = det.textContent;
            branchHiddenWhenCollapsed = getComputedStyle(det).display === 'none';
            const head = r.querySelector('.trace-row-head');
            head.click();  // 展开该节点
            branchVisibleWhenExpanded = getComputedStyle(det).display !== 'none';
            head.click();  // 收回，恢复默认收缩（后续断言的前提）
          }
          break;
        }
      }
      const beforeBubble = inline && bubble && (inline.compareDocumentPosition(bubble) & Node.DOCUMENT_POSITION_FOLLOWING);
      return {
        hasInline: !!inline, beforeBubble: !!beforeBubble,
        rowCount: rows.length, names: names, branchText: branchText,
        branchHiddenWhenCollapsed: branchHiddenWhenCollapsed,
        branchVisibleWhenExpanded: branchVisibleWhenExpanded
      };
    });
    ok('轨迹容器已嵌入回复气泡之前', info.hasInline && info.beforeBubble, JSON.stringify({ hasInline: info.hasInline, beforeBubble: info.beforeBubble }));
    ok('节点行数=3（start/end 被忽略）', info.rowCount === 3, 'rowCount=' + info.rowCount);
    ok('节点名含显示名「模型思考/是否调用工具/执行工具」且无「结束」',
      info.names.indexOf('模型思考') >= 0 && info.names.indexOf('是否调用工具') >= 0 &&
      info.names.indexOf('执行工具') >= 0 && info.names.indexOf('结束') < 0,
      JSON.stringify(info.names));
    ok('条件分支详情渲染「已选分支：有工具」',
      info.branchText.indexOf('已选分支') >= 0 && info.branchText.indexOf('有工具') >= 0,
      info.branchText);
    ok('已选分支详情折叠到「是否调用工具」节点下（节点收缩时不可见）',
      info.branchHiddenWhenCollapsed === true, 'hiddenWhenCollapsed=' + info.branchHiddenWhenCollapsed);
    ok('展开「是否调用工具」后可见已选分支详情（不再单独成顶层行）',
      info.branchVisibleWhenExpanded === true, 'visibleWhenExpanded=' + info.branchVisibleWhenExpanded);

    // 断言 2：model 节点产出挂在节点名下、默认收缩隐藏（无徽标）
    const modelRow = await page.evaluate(() => {
      const rows = document.querySelectorAll('.trace-inline .trace-row');
      for (const r of rows) {
        if (r.querySelector('.trace-node-name').textContent === '模型思考') {
          const badge = r.querySelector('.trace-badge');
          const body = r.querySelector('.trace-body');
          return {
            badge: badge ? badge.textContent : '',
            bodyText: body ? body.textContent : '',
            running: r.querySelector('.trace-node-name').classList.contains('rf-trace-running'),
            collapsed: body ? body.classList.contains('collapsed') : false,
            bodyVisible: body ? getComputedStyle(body).display !== 'none' : false,
            nestDisplay: (() => { const n = r.querySelector('.trace-nest'); return n ? getComputedStyle(n).display : ''; })()
          };
        }
      }
      return {};
    });
    ok('model 节点无状态徽标(纯文本)', modelRow.badge === '', 'badge=' + modelRow.badge);
    ok('model 节点产出含回复文本（挂在节点名下）', (modelRow.bodyText || '').indexOf('模型回复') >= 0, modelRow.bodyText);
    ok('已结束节点默认收缩隐藏（产出不可见）', modelRow.collapsed === true && modelRow.bodyVisible === false, JSON.stringify({ collapsed: modelRow.collapsed, visible: modelRow.bodyVisible }));

    // 断言 3：本轮「推理」折叠行已移入思考节点名下，且随节点一起隐藏
    const nest = await page.evaluate(() => {
      const rows = document.querySelectorAll('.trace-inline .trace-row');
      let modelRowEl = null;
      for (const r of rows) { if (r.querySelector('.trace-node-name').textContent === '模型思考') { modelRowEl = r; break; } }
      const nestEl = modelRowEl && modelRowEl.querySelector('.trace-nest');
      const reason = nestEl ? nestEl.querySelector('.tool-inline .reasoning-card') : null;
      return {
        nestedUnderModel: !!reason,
        text: reason ? reason.textContent : '',
        nestHiddenWhenCollapsed: nestEl ? getComputedStyle(nestEl).display === 'none' : false
      };
    });
    ok('本轮推理内容已挂到「模型思考」节点名下', nest.nestedUnderModel === true && nest.text.indexOf('太阳系模拟') >= 0, nest.text.slice(0, 60));
    ok('折叠态下推理内容随节点一起隐藏', nest.nestHiddenWhenCollapsed === true);

    // 断言 4：分支节点同样无徽标（纯文本）
    const branchBadge = await page.evaluate(() => {
      const rows = document.querySelectorAll('.trace-inline .trace-row');
      for (const r of rows) {
        if (r.querySelector('.trace-node-name').textContent === '是否调用工具') {
          const b = r.querySelector('.trace-badge');
          return b ? b.textContent : '';
        }
      }
      return '';
    });
    ok('branch 节点无徽标(纯文本)', branchBadge === '', 'badge=' + branchBadge);

    // 断言 5：整条轨迹为极简纯文本 —— 全程不存在 .trace-badge / .trace-card / #traceBanner 方框
    const plain = await page.evaluate(() => {
      return {
        hasBadge: !!document.querySelector('.trace-inline .trace-badge'),
        hasCard: !!document.querySelector('.trace-card'),
        hasBanner: !!document.getElementById('traceBanner')
      };
    });
    ok('极简纯文本：无状态徽标/卡片/置顶 banner', !plain.hasBadge && !plain.hasCard && !plain.hasBanner);

    // 断言 6：箭头切换折叠/展开（默认收缩隐藏 → 展开显示产出，再收起）
    const toggle = await page.evaluate(() => {
      const rows = document.querySelectorAll('.trace-inline .trace-row');
      let target = null;
      for (const r of rows) { if (r.querySelector('.trace-node-name').textContent === '执行工具') { target = r; break; } }
      const body = target.querySelector('.trace-body');
      const head = target.querySelector('.trace-row-head');
      const beforeCollapsed = body.classList.contains('collapsed');
      head.click();                                   // 展开
      const expanded = body.classList.contains('collapsed') === false && getComputedStyle(body).display !== 'none';
      const expandText = body.textContent;
      head.click();                                   // 收起（回到极简）
      const recollapsed = body.classList.contains('collapsed') === true;
      return { beforeCollapsed, expanded, expandText, recollapsed, caretRotated: getComputedStyle(target.querySelector('.trace-caret')).transform };
    });
    ok('节点默认收缩隐藏（展开前）', toggle.beforeCollapsed === true);
    ok('点击行头展开显示产出内容', toggle.expanded === true && (toggle.expandText || '').indexOf('调用了 2 个工具') >= 0, toggle.expandText);
    ok('再次点击收起回极简列表', toggle.recollapsed === true);

    // 断言 7：执行中节点带「渐变呼吸」动效，且行自动展开
    const running = await page.evaluate(() => {
      window.Trace.onNodeRun({ runId: 'trace-e2e-run', nodeId: 'n3', nodeType: 'tools', taskDesc: '执行工具', status: 'running', step: 9, startedAt: 9 });
      const rowEl = document.querySelector('.trace-row[data-row="n3#9"]');
      const nm = rowEl.querySelector('.trace-node-name');
      const cs = getComputedStyle(nm);
      return {
        hasRunningClass: nm.classList.contains('rf-trace-running'),
        animation: cs.animationName,
        gradient: cs.backgroundImage,
        shot: cs.backgroundImage.indexOf('linear-gradient') >= 0 && cs.animationName.indexOf('trace-breathe') >= 0,
        expanded: !rowEl.classList.contains('collapsed')
      };
    });
    ok('执行中节点带渐变呼吸动效类 rf-trace-running', running.hasRunningClass === true, JSON.stringify(running));
    ok('渐变呼吸动效生效（渐变色 + trace-breathe 动画）', running.shot === true, JSON.stringify({ a: running.animation, g: (running.gradient || '').slice(0, 60) }));
    ok('执行中节点行自动展开（可见实时内容）', running.expanded === true);

    // 断言 8：该节点结束后自动折叠、呼吸动效移除
    const finished = await page.evaluate(() => {
      window.Trace.onNodeRun({ runId: 'trace-e2e-run', nodeId: 'n3', nodeType: 'tools', taskDesc: '执行工具', status: 'done', step: 9, startedAt: 9, endedAt: 10, output: '工具批次 2 执行完毕。' });
      const rowEl = document.querySelector('.trace-row[data-row="n3#9"]');
      return {
        running: rowEl.querySelector('.trace-node-name').classList.contains('rf-trace-running'),
        collapsed: rowEl.classList.contains('collapsed')
      };
    });
    ok('节点结束后移除呼吸动效', finished.running === false);
    ok('节点结束后自动收缩隐藏', finished.collapsed === true);

    // 断言 9：finish() 清除残留呼吸动效，全部节点保持收缩（极简）
    const afterFinish = await page.evaluate(() => {
      window.Trace.finish();
      const anyRunning = !!document.querySelector('.trace-inline .trace-node-name.rf-trace-running');
      const collapsedAll = Array.prototype.every.call(document.querySelectorAll('.trace-inline .trace-row'), r => r.classList.contains('collapsed'));
      return { anyRunning: anyRunning, collapsedAll: collapsedAll };
    });
    ok('finish() 清除残留呼吸动效', afterFinish.anyRunning === false);
    ok('finish() 后全部节点收缩为极简列表', afterFinish.collapsedAll === true);

    // 断言 10：右侧 dock「执行轨迹」镜像面板已整体移除（轨迹只在回复内呈现一次，不再重复）
    const dockGone = await page.evaluate(() => ({
      rows: document.querySelectorAll('#dockTraceRows .trace-row').length,
      el: !!document.getElementById('dockTraceRows'),
      badge: !!document.getElementById('dockTraceBadge'),
      empty: !!document.getElementById('dockTraceEmpty'),
      section: !!document.querySelector('.dock-acc-section[data-acc="trace"]'),
      titleCount: Array.prototype.filter.call(document.querySelectorAll('.dock-acc-header .dah-title'), t => t.textContent === '执行轨迹').length
    }));
    ok('dock 执行轨迹面板已移除（容器 / 徽标 / 空态 / 手风琴节均不存在）',
      dockGone.el === false && dockGone.badge === false && dockGone.empty === false &&
      dockGone.section === false && dockGone.titleCount === 0,
      JSON.stringify(dockGone));
    ok('dock 不再镜像任何轨迹行', dockGone.rows === 0, 'rows=' + dockGone.rows);

    // 断言 11：轮次隔离 —— finish() 后下一轮早到的 node_run 不应画进上一条回复的轨迹
    const newRound = await page.evaluate(() => {
      const oldInline = (window.__vtWrap || document.querySelector('.tmsg.assistant')).querySelector('.trace-inline');
      const oldCount = oldInline.querySelectorAll('.trace-row').length;
      window.Trace.finish();
      // 真实时序：新一轮 node_run 早于新一轮 live 消息（delta/reasoning）
      window.Trace.onNodeRun({ runId: 'trace-e2e-run2', nodeId: 'm2', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 11 });
      const bufferedOldCount = oldInline.querySelectorAll('.trace-row').length;

      const bd = document.getElementById('chatBody');
      const wrap2 = document.createElement('div');
      wrap2.className = 'tmsg assistant';
      const rw = document.createElement('div'); rw.className = 'tool-inline';
      const rc = document.createElement('div'); rc.className = 'toolcard reasoning-card';
      rc.textContent = '第二轮推理：继续完善公转轨道参数。';
      rw.appendChild(rc);
      wrap2.appendChild(rw);
      wrap2.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap2);
      window.Trace.bindLive(wrap2);

      const inline2 = wrap2.querySelector('.trace-inline');
      return {
        oldCount: oldCount,
        bufferedOldCount: bufferedOldCount,
        newRows: inline2 ? inline2.querySelectorAll('.trace-row').length : -1,
        newNested: !!(inline2 && inline2.querySelector('.trace-row .trace-nest .reasoning-card'))
      };
    });
    ok('新一轮 node_run 不会画进上一条回复的轨迹', newRound.bufferedOldCount === newRound.oldCount, JSON.stringify({ old: newRound.oldCount, after: newRound.bufferedOldCount }));
    ok('新一轮轨迹在新回复内渲染', newRound.newRows === 1, 'newRows=' + newRound.newRows);
    ok('新一轮推理挂到新一轮思考节点名下', newRound.newNested === true);

    // 断言 11b：roundSep 真实解绑 Trace —— 模拟后端 ROUND 事件到来（DONE 被 hold 到最终才下发），
    // roundSep 必须调用 Trace.finish() 解绑旧 live wrap；否则后续 node_run 会错画进上一轮轨迹。
    const roundSepIsolate = await page.evaluate(() => {
      window.Trace.finish();
      const bd = document.getElementById('chatBody');
      // 旧回复
      const wrapOld = document.createElement('div');
      wrapOld.className = 'tmsg assistant';
      wrapOld.appendChild(document.createElement('div')).className = 'who';
      wrapOld.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrapOld);
      window.Trace.bindLive(wrapOld);
      window.Trace.onNodeRun({ runId: 'rs-old', nodeId: 'm-old', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, output: '旧轮产出', hasToolCalls: true });
      const oldInline = wrapOld.querySelector('.trace-inline');
      const oldCount = oldInline ? oldInline.querySelectorAll('.trace-row').length : -1;

      // 模拟 ROUND 事件：分隔线 + 解绑 Trace（修复后 roundSep 内部调用 Trace.finish）
      window.__mowen_test.roundSep({ round: 2, max: 2 });
      const sepCount = bd.querySelectorAll('.round-sep').length;

      // 新一轮 node_run 早于新 live bubble（delta/reasoning）到达，应被缓冲而非画进旧 wrap
      window.Trace.onNodeRun({ runId: 'rs-new', nodeId: 'm-new', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 10 });
      const bufferedOldCount = oldInline ? oldInline.querySelectorAll('.trace-row').length : -1;

      // 新 live bubble 就绪，bindLive 应 flush 缓冲到新 wrap
      const wrapNew = document.createElement('div');
      wrapNew.className = 'tmsg assistant';
      const rw = document.createElement('div'); rw.className = 'tool-inline';
      const rc = document.createElement('div'); rc.className = 'toolcard reasoning-card';
      rc.textContent = '新一轮推理。';
      rw.appendChild(rc);
      wrapNew.appendChild(rw);
      wrapNew.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrapNew);
      window.Trace.bindLive(wrapNew);

      const newInline = wrapNew.querySelector('.trace-inline');
      return {
        oldCount: oldCount,
        bufferedOldCount: bufferedOldCount,
        newRows: newInline ? newInline.querySelectorAll('.trace-row').length : -1,
        newNested: !!(newInline && newInline.querySelector('.trace-row .trace-nest .reasoning-card')),
        sepCount: sepCount
      };
    });
    ok('roundSep 产生「第 2 / 2 轮」分隔线', roundSepIsolate.sepCount >= 1);
    ok('roundSep 后新一轮 node_run 不画进旧轨迹', roundSepIsolate.bufferedOldCount === roundSepIsolate.oldCount, JSON.stringify({ old: roundSepIsolate.oldCount, after: roundSepIsolate.bufferedOldCount }));
    ok('roundSep 后新轨迹在新 live 消息内渲染', roundSepIsolate.newRows === 1, 'newRows=' + roundSepIsolate.newRows);
    ok('roundSep 后新一轮推理挂到新思考节点名下', roundSepIsolate.newNested === true);

    // 断言 11c：实时轮次边界（本次修复的核心场景）—— 真实时序里「新一轮入口节点的 node_run」
    // 先于 round 帧（引擎在 ModelStep 开头才发 ROUND）到达，此时上一轮 live 消息仍处于绑定态。
    // Trace 必须按「本轮首个节点名重出现 = 新一轮」（与后端 assignTraceRounds 同规则）先行解绑：
    // 该事件进缓冲、不画进上一轮轨迹；等新 live 消息 bindLive 后 flush 进新轨迹；
    // 随后到达的 round 帧（roundSep）二次 finish 时不得清掉已缓冲事件（幂等 finish）。
    const liveBoundary = await page.evaluate(() => {
      window.Trace.finish();
      const bd = document.getElementById('chatBody');
      // 第 1 轮 live 消息：模型思考 → 是否调用工具 → 执行工具
      const wrapA = document.createElement('div');
      wrapA.className = 'tmsg assistant';
      wrapA.appendChild(document.createElement('div')).className = 'who';
      wrapA.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrapA);
      window.Trace.bindLive(wrapA);
      const runId = 'lb-run';
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 1 });
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, hasToolCalls: true });
      window.Trace.onNodeRun({ runId, nodeId: 'b1', nodeType: 'branch', taskDesc: '是否调用工具', status: 'done', step: 2, startedAt: 3, endedAt: 4 });
      window.Trace.onNodeRun({ runId, nodeId: 't1', nodeType: 'tools', taskDesc: '执行工具', status: 'done', step: 3, startedAt: 5, endedAt: 6, output: '已创建文件' });
      const inlineA = wrapA.querySelector('.trace-inline');
      const oldCount = inlineA.querySelectorAll('.trace-row').length;

      // 新一轮入口节点 node_run（同名「模型思考」）先于 round 帧到达 → 应触发边界：缓冲，不画进上一轮
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 4, startedAt: 7 });
      const afterBoundaryCount = inlineA.querySelectorAll('.trace-row').length;

      // 随后 round 帧到达（roundSep 二次 finish，必须幂等、保留缓冲）+ 分隔线
      window.__mowen_test.roundSep({ round: 2, max: 2000 });
      const afterRoundSepCount = inlineA.querySelectorAll('.trace-row').length;

      // 新一轮 live 消息就绪（真实由首条 reasoning/delta 触发 newLive → bindLive）→ 缓冲 flush 进新轨迹
      const wrapB = document.createElement('div');
      wrapB.className = 'tmsg assistant';
      const rw = document.createElement('div'); rw.className = 'tool-inline';
      const rc = document.createElement('div'); rc.className = 'toolcard reasoning-card';
      rc.textContent = '第二轮推理内容。';
      rw.appendChild(rc);
      wrapB.appendChild(rw);
      wrapB.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrapB);
      window.Trace.bindLive(wrapB);
      const inlineB = wrapB.querySelector('.trace-inline');
      const newRows = inlineB ? inlineB.querySelectorAll('.trace-row') : [];
      const newNames = Array.prototype.map.call(newRows, r => r.querySelector('.trace-node-name').textContent);
      return {
        oldCount: oldCount,
        afterBoundaryCount: afterBoundaryCount,
        afterRoundSepCount: afterRoundSepCount,
        newRowCount: newRows.length,
        newFirstName: newNames[0] || '',
        newRunning: !!(newRows[0] && newRows[0].querySelector('.trace-node-name').classList.contains('rf-trace-running')),
        reasonNested: !!(inlineB && inlineB.querySelector('.trace-row .trace-nest .reasoning-card')),
        sepCount: bd.querySelectorAll('.round-sep').length
      };
    });
    ok('新一轮入口 node_run 先于 round 帧到达时不画进上一轮轨迹', liveBoundary.afterBoundaryCount === liveBoundary.oldCount, JSON.stringify(liveBoundary));
    ok('round 帧二次 finish 幂等（不清掉已缓冲的新一轮事件）', liveBoundary.afterRoundSepCount === liveBoundary.oldCount, JSON.stringify(liveBoundary));
    ok('round 帧补发「第 2 / 2000 轮」分隔线', liveBoundary.sepCount >= 1, 'sepCount=' + liveBoundary.sepCount);
    ok('缓冲的新一轮入口节点在 bindLive 后渲染进新轨迹（带呼吸态）',
      liveBoundary.newRowCount === 1 && liveBoundary.newFirstName === '模型思考' && liveBoundary.newRunning === true,
      JSON.stringify({ rows: liveBoundary.newRowCount, first: liveBoundary.newFirstName, running: liveBoundary.newRunning }));
    ok('新一轮推理挂到新轨迹的思考节点名下', liveBoundary.reasonNested === true);

    // 断言 11d：纯工具调用轮的按轮隔离（20260916 第二次修复）——
    // 真实画布循环（模型思考→是否调用工具→执行工具→模型思考）里，模型轮常常「纯工具调用、
    // 零 reasoning/文本输出」。旧行为下 live 消息由文本帧驱动创建，等不到文本帧 → 多轮 node_run
    // 在 Trace pending 堆积，最终 flush 进同一条消息：上一轮「执行工具」后多出带呼吸的下一轮
    // 「模型思考」、一条消息连续两个「模型思考」、呼吸动效落在旧消息的行上。
    // 修复：ROUND 帧（每轮模型执行必发，权威轮次边界）到达时立即 ensureLive() 开本轮消息并落位缓冲。
    const pureToolRounds = await page.evaluate(() => {
      window.Trace.clear();
      const bd = document.getElementById('chatBody');
      const S = window.__mowen_test.getS();
      const sepBefore = bd.querySelectorAll('.round-sep').length;  // 此前小节遗留的分隔线不计入 11e
      S.live = null;
      S.busy = true;   // openRoundMessage 仅在生成中生效（生产由 setBusy(true) 保证）
      const runId = 'puretool-run';
      // 第 1 轮：start（不渲染）→ 模型思考 running 先到（缓冲）→ round=1 帧
      window.Trace.onNodeRun({ runId, nodeId: 'start', nodeType: 'start', taskDesc: '开始', status: 'running', step: 0 });
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 1 });
      window.__mowen_test.roundSep({ round: 1, max: 3 });
      const wrap1 = S.live && S.live.wrap;
      // 该轮纯工具调用：模型 done（有工具）→ 是否调用工具 → 执行工具，零文本帧，全部应落进 wrap1
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, hasToolCalls: true });
      window.Trace.onNodeRun({ runId, nodeId: 'b1', nodeType: 'branch', taskDesc: '是否调用工具', status: 'done', step: 2, startedAt: 3, endedAt: 4 });
      window.Trace.onNodeRun({ runId, nodeId: 't1', nodeType: 'tools', taskDesc: '执行工具', status: 'running', step: 3, startedAt: 5 });
      window.Trace.onNodeRun({ runId, nodeId: 't1', nodeType: 'tools', taskDesc: '执行工具', status: 'done', step: 3, startedAt: 5, endedAt: 6, output: '已创建文件' });
      const rows1 = wrap1 ? wrap1.querySelectorAll('.trace-inline .trace-row').length : -1;
      const names1 = wrap1 ? Array.prototype.map.call(wrap1.querySelectorAll('.trace-inline .trace-node-name'), n => n.textContent) : [];

      // 第 2 轮：下一轮模型 running（先于 round 帧，无任何文本帧）→ 边界检测缓冲；round=2 帧 → 立即开新消息
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 4, startedAt: 7 });
      window.__mowen_test.roundSep({ round: 2, max: 3 });
      const wrap2 = S.live && S.live.wrap;
      const rows2 = wrap2 ? wrap2.querySelectorAll('.trace-inline .trace-row').length : -1;
      const running2 = !!(wrap2 && wrap2.querySelector('.trace-inline .trace-node-name.rf-trace-running'));
      // 第 2 轮也是纯工具调用：全部落进 wrap2，不得溢回 wrap1
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 4, startedAt: 7, endedAt: 8, hasToolCalls: true });
      window.Trace.onNodeRun({ runId, nodeId: 'b2', nodeType: 'branch', taskDesc: '是否调用工具', status: 'done', step: 5, startedAt: 9, endedAt: 10 });
      window.Trace.onNodeRun({ runId, nodeId: 't2', nodeType: 'tools', taskDesc: '执行工具', status: 'done', step: 6, startedAt: 11, endedAt: 12, output: '第二批工具完成' });
      const rows1After = wrap1 ? wrap1.querySelectorAll('.trace-inline .trace-row').length : -1;
      const rows2After = wrap2 ? wrap2.querySelectorAll('.trace-inline .trace-row').length : -1;
      // 旧消息不得残留呼吸动效（本轮开始时 clearRunning 已清）；新消息的模型思考行必须呼吸
      const running1After = !!(wrap1 && wrap1.querySelector('.trace-inline .trace-node-name.rf-trace-running'));
      // 第 3 轮最终答复：模型节点无工具调用 → 产出进气泡
      window.Trace.onNodeRun({ runId, nodeId: 'm1', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 7, startedAt: 13 });
      window.__mowen_test.roundSep({ round: 3, max: 3 });
      const wrap3 = S.live && S.live.wrap;
      const rows3 = wrap3 ? wrap3.querySelectorAll('.trace-inline .trace-row').length : -1;
      const running3 = !!(wrap3 && wrap3.querySelector('.trace-inline .trace-node-name.rf-trace-running'));
      S.busy = false;
      return {
        hasWrap1: !!wrap1, rows1: rows1, names1: names1,
        hasWrap2: !!wrap2, rows2: rows2, running2: running2,
        rows1After: rows1After, rows2After: rows2After, running1After: running1After,
        hasWrap3: !!wrap3, rows3: rows3, running3: running3,
        sepCount: bd.querySelectorAll('.round-sep').length,
        sepBefore: sepBefore
      };
    });
    ok('round=1 帧立即创建第 1 轮消息并接住该轮全部节点（纯工具调用轮不堆积）', pureToolRounds.hasWrap1 && pureToolRounds.rows1 === 3 &&
      pureToolRounds.names1[0] === '模型思考', JSON.stringify(pureToolRounds));
    ok('纯工具调用轮的 branch/tools 行落进本轮消息（不堆积）', pureToolRounds.rows1After === 3, 'rows1=' + pureToolRounds.rows1After);
    ok('round=2 帧立即创建第 2 轮消息，下一轮「模型思考」带呼吸落位新消息（不再挤进上一轮）',
      pureToolRounds.hasWrap2 && pureToolRounds.rows2 === 1 && pureToolRounds.running2 === true, JSON.stringify(pureToolRounds));
    ok('第 1 轮消息不被第 2 轮污染（仍 3 行、无呼吸残留）',
      pureToolRounds.rows1After === 3 && pureToolRounds.running1After === false, JSON.stringify(pureToolRounds));
    ok('第 2 轮全部节点落进第 2 轮消息（3 行）', pureToolRounds.rows2After === 3, 'rows2=' + pureToolRounds.rows2After);
    ok('round=3 帧创建第 3 轮消息（最终答复轮，模型思考呼吸中）',
      pureToolRounds.hasWrap3 && pureToolRounds.rows3 === 1 && pureToolRounds.running3 === true, JSON.stringify(pureToolRounds));
    ok('每轮一条消息：共 3 条助手消息 + 轮次分隔齐全',
      pureToolRounds.hasWrap1 && pureToolRounds.hasWrap2 && pureToolRounds.hasWrap3 && pureToolRounds.sepCount >= 2, 'sep=' + pureToolRounds.sepCount);

    // 断言 11e：分隔线必须紧贴其引入的本轮消息**之前**（20260917 第三次修复）——
    // roundSep 先 openRoundMessage 再插入分隔线：即使本轮消息先于 round 帧存在（重连重放/
    // 乱序窗口），分隔线也不得落到本轮消息之后（视觉上「第 N 轮」错位一轮，出现在下一轮前面）。
    const sepOrder = await page.evaluate((from) => {
      const bd = document.getElementById('chatBody');
      const seps = Array.prototype.slice.call(bd.querySelectorAll('.round-sep')).slice(from);
      return seps.map(s => {
        const n = s.nextElementSibling;
        return !!(n && n.classList.contains('tmsg') && n.classList.contains('assistant'));
      });
    }, pureToolRounds.sepBefore);
    ok('每条「第 N / M 轮」分隔线都紧贴本轮助手消息之前', sepOrder.length >= 2 && sepOrder.every(x => x), JSON.stringify(sepOrder));

    // 断言 12：流式产出归位 —— appendModelOutput 把模型节点文本挂到「模型思考」节点名下（而非气泡）
    const routeOut = await page.evaluate(() => {
      // 新一轮：模型节点 n-mid（调用工具，属中间过程）+ 末尾模型节点 n-final（无工具，最终答复）
      window.Trace.finish();
      const bd = document.getElementById('chatBody');
      const wrap3 = document.createElement('div');
      wrap3.className = 'tmsg assistant';
      wrap3.appendChild(document.createElement('div')).className = 'who';
      wrap3.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap3);
      window.Trace.bindLive(wrap3);

      const runId = 'trace-e2e-run3';
      window.Trace.onNodeRun({ runId, nodeId: 'n-mid', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 1 });
      window.Trace.onNodeRun({ runId, nodeId: 'n-mid', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, output: '我先创建文件。', hasToolCalls: true });
      // 中间过程模型节点的流式产出（模拟后端 delta 帧，nodeType=model）：归位到节点名下
      window.Trace.appendModelOutput('n-mid#1', '我来为你创建项目文件。');

      const midRow = wrap3.querySelector('.trace-row[data-row="n-mid#1"]');
      const midBody = midRow.querySelector('.trace-body');
      const bubbleText = wrap3.querySelector('.bubble').textContent;
      return {
        bodyText: midBody ? midBody.textContent : '',
        inBubble: (bubbleText || '').indexOf('我来为你创建') >= 0
      };
    });
    ok('模型节点流式产出挂到节点名下（模型思考）', (routeOut.bodyText || '').indexOf('我来为你创建') >= 0, routeOut.bodyText);
    ok('模型节点流式产出不写入回复气泡（仅最终答复留气泡）', routeOut.inBubble === false);

    // 断言 14：决定类节点（判定）归位 —— 模型节点产出并入「判定」节点展开体（决定下方），
    // 模型节点体留空、不再单独成行挂在末尾；判定节点默认展开便于查看。
    const nestDecide = await page.evaluate(() => {
      window.Trace.finish();
      const bd = document.getElementById('chatBody');
      const wrap4 = document.createElement('div');
      wrap4.className = 'tmsg assistant';
      wrap4.appendChild(document.createElement('div')).className = 'who';
      wrap4.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap4);
      window.Trace.bindLive(wrap4);

      const runId = 'trace-e2e-run4';
      // 中间过程模型节点（调用工具）→ 其流式产出
      window.Trace.onNodeRun({ runId, nodeId: 'm-dec', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 1 });
      window.Trace.appendModelOutput('m-dec', '我先创建项目文件。');
      window.Trace.onNodeRun({ runId, nodeId: 'm-dec', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, output: '我先创建项目文件。', hasToolCalls: true });
      // 紧随的判定（决定）节点：模型产出应并入其展开体
      window.Trace.onNodeRun({ runId, nodeId: 'j-dec', nodeType: 'judge', taskDesc: '判定', status: 'running', step: 2, startedAt: 3 });
      window.Trace.onNodeRun({ runId, nodeId: 'j-dec', nodeType: 'judge', taskDesc: '判定', status: 'done', step: 2, startedAt: 3, endedAt: 4, judge: JSON.stringify({ pass: true, score: 90, issues: [] }) });

      const modelRow = wrap4.querySelector('.trace-row[data-row="m-dec#1"]');
      const judgeRow = wrap4.querySelector('.trace-row[data-row="j-dec#2"]');
      const modelBody = modelRow ? modelRow.querySelector('.trace-body') : null;
      const judgeBody = judgeRow ? judgeRow.querySelector('.trace-body') : null;
      const sub = judgeRow ? judgeRow.querySelector('.trace-sub-model') : null;
      return {
        modelBodyText: modelBody ? modelBody.textContent : 'NO_ROW',
        judgeBodyText: judgeBody ? judgeBody.textContent : 'NO_ROW',
        judgeHasModelSub: !!(sub && (sub.textContent || '').indexOf('我先创建项目文件') >= 0),
        judgeExpanded: judgeRow ? !judgeRow.classList.contains('collapsed') : false
      };
    });
    ok('模型产出并入「判定」节点（决定下方）', nestDecide.judgeHasModelSub === true, JSON.stringify(nestDecide));
    ok('模型产出不再单独挂在模型节点体（已移入决定）', (nestDecide.modelBodyText || '').indexOf('我先创建项目文件') < 0, 'modelBody=' + nestDecide.modelBodyText);
    ok('判定节点默认展开以展示「模型产出+判定结果」', nestDecide.judgeExpanded === true);

    // 断言 13：历史回看 —— buildReadonly 把持久化 trace JSON 渲染成只读折叠轨迹（同构）
    const readonly = await page.evaluate(() => {
      const traceJSON = JSON.stringify({
        runId: 'trace-e2e-run3',
        events: [
          { runId: 'trace-e2e-run3', nodeId: 'n-mid', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, output: '我先创建文件。', hasToolCalls: true },
          { runId: 'trace-e2e-run3', nodeId: 'n-branch', nodeType: 'branch', taskDesc: '是否调用工具', status: 'done', step: 2, output: '' },
          { runId: 'trace-e2e-run3', fromNodeId: 'n-branch', toNodeId: 'n-mid', label: '有工具', reason: 'tool_calls>0' },
          { runId: 'trace-e2e-run3', nodeId: 'n-end', nodeType: 'end', taskDesc: '结束', status: 'done', step: 3, output: '' },
          { runId: 'trace-e2e-run3', nodeId: 'start', nodeType: 'start', taskDesc: '开始', status: 'running', step: 0 }
        ]
      });
      const el = window.Trace.buildReadonly(traceJSON);
      if (!el) return { ok: false };
      // 脱离文档的子树不参与 CSS 级联（getComputedStyle 看不到祖先 .trace-row.collapsed 的影响），
      // 故临时挂到 body 测量折叠可见性，测完立刻摘除，避免污染后续 document 级查询。
      document.body.appendChild(el);
      const rows = el.querySelectorAll('.trace-row');
      const names = Array.prototype.map.call(rows, r => r.querySelector('.trace-node-name').textContent);
      let branchText = '', branchHiddenWhenCollapsed = null, branchVisibleWhenExpanded = null;
      for (const r of rows) {
        const det = r.querySelector('.trace-branch-detail');
        // inline display 非 none = 已挂上分支命中详情（未挂的行初始为 display:none）
        if (det && det.style.display !== 'none') {
          branchText = det.textContent;
          branchHiddenWhenCollapsed = getComputedStyle(det).display === 'none';
          const head = r.querySelector('.trace-row-head');
          head.click();   // 展开所属节点
          branchVisibleWhenExpanded = getComputedStyle(det).display !== 'none';
          head.click();   // 收回
        }
      }
      const allCollapsed = Array.prototype.every.call(rows, r => r.classList.contains('collapsed'));
      document.body.removeChild(el);
      return { ok: true, count: rows.length, names: names, branchText: branchText, allCollapsed: allCollapsed,
        branchHiddenWhenCollapsed: branchHiddenWhenCollapsed, branchVisibleWhenExpanded: branchVisibleWhenExpanded };
    });
    ok('buildReadonly 渲染折叠轨迹（忽略 start/end 节点）', readonly.ok && readonly.count === 2 && readonly.names.indexOf('模型思考') >= 0 && readonly.names.indexOf('是否调用工具') >= 0 && readonly.names.indexOf('结束') < 0, JSON.stringify(readonly));
    ok('buildReadonly 还原分支命中详情「已选分支：有工具」', (readonly.branchText || '').indexOf('已选分支') >= 0 && (readonly.branchText || '').indexOf('有工具') >= 0, readonly.branchText);
    ok('buildReadonly 分支详情折叠到所属节点下（收缩隐藏 / 展开可见）',
      readonly.branchHiddenWhenCollapsed === true && readonly.branchVisibleWhenExpanded === true,
      JSON.stringify({ hidden: readonly.branchHiddenWhenCollapsed, visible: readonly.branchVisibleWhenExpanded }));
    ok('buildReadonly 默认全部收缩为极简列表', readonly.allCollapsed === true);

    // 断言 16：buildFromRows —— 把 chat_events 持久化轨迹行（trace_node/trace_output/trace_edge）重建为
    // 只读折叠轨迹（对齐后端落库结构：节点名 name + 执行 guid + 状态 status + 输出 parentId 关联）。
    // 覆盖：节点行按 guid 建立、输出子行按 parentId 挂到所属节点、分支命中详情、status=1 行带「正在执行」态。
    const fromRows = await page.evaluate(() => {
      const traceRows = [
        { role: 'trace_node', name: '模型思考', guid: 'run1:n1:1', status: 0, reasoning: '先分析需求：需要创建文件。' },
        { role: 'trace_output', name: '模型思考', guid: 'run1:n1:1:out', parentId: 'run1:n1:1', content: '我先创建项目文件。' },
        { role: 'trace_node', name: '是否调用工具', guid: 'run1:n2:2', status: 0 },
        { role: 'trace_edge', name: '', guid: 'run1:n2:2:edge', parentId: 'run1:n2:2', content: '已选分支：有工具 tool_calls>0' },
        { role: 'trace_node', name: '执行工具', guid: 'run1:n3:3', status: 0 },
        { role: 'trace_output', name: '执行工具', guid: 'run1:n3:3:out', parentId: 'run1:n3:3', content: '调用了 2 个工具。' },
        { role: 'trace_node', name: '判定', guid: 'run1:j1:4', status: 0 },
        { role: 'trace_output', name: '判定', guid: 'run1:j1:4:out', parentId: 'run1:j1:4', content: '判定：通过 · 分数 90' },
        { role: 'trace_node', name: '正在执行节点', guid: 'run1:live:5', status: 1 }, // 模拟中断残留：status=1 表示「正在执行」
        { role: 'trace_node', name: '结束', guid: 'run1:e1:6', status: 0 },          // 结束节点：不渲染（与 start 同）
        { role: 'trace_output', name: '结束', guid: 'run1:e1:6:out', parentId: 'run1:e1:6', content: '已生成最终回复' }
      ];
      const el = window.Trace.buildFromRows(traceRows);
      if (!el) return { ok: false };
      // 同 buildReadonly：脱离文档的子树不参与 CSS 级联，临时挂载以测量折叠可见性
      document.body.appendChild(el);
      const rows = el.querySelectorAll('.trace-row');
      // buildFromRows 重建的节点行不设 data-row（只读重建，不挂 live 状态），故按节点名索引（合成数据名唯一）
      const byName = {};
      for (const r of rows) byName[r.querySelector('.trace-node-name').textContent] = r;
      const modelRow = byName['模型思考'];
      const branchRow = byName['是否调用工具'];
      const toolRow = byName['执行工具'];
      const judgeRow = byName['判定'];
      const liveRow = byName['正在执行节点'];
      let branchText = '', branchHiddenWhenCollapsed = null, branchVisibleWhenExpanded = null;
      if (branchRow) {
        const d = branchRow.querySelector('.trace-branch-detail');
        if (d && d.style.display !== 'none') {
          branchText = d.textContent;
          branchHiddenWhenCollapsed = getComputedStyle(d).display === 'none';
          const head = branchRow.querySelector('.trace-row-head');
          head.click();   // 展开分支节点
          branchVisibleWhenExpanded = getComputedStyle(d).display !== 'none';
          head.click();   // 收回
        }
      }
      const allCollapsed = Array.prototype.every.call(rows, r => r.classList.contains('collapsed'));
      document.body.removeChild(el);
      return {
        ok: true,
        count: rows.length,
        names: Array.prototype.map.call(rows, r => r.querySelector('.trace-node-name').textContent),
        modelBody: modelRow ? modelRow.querySelector('.trace-body').textContent : '',
        toolBody: toolRow ? toolRow.querySelector('.trace-body').textContent : '',
        judgeBody: judgeRow ? judgeRow.querySelector('.trace-body').textContent : '',
        branchText: branchText,
        branchHiddenWhenCollapsed: branchHiddenWhenCollapsed,
        branchVisibleWhenExpanded: branchVisibleWhenExpanded,
        liveRunning: liveRow ? liveRow.querySelector('.trace-node-name').classList.contains('rf-trace-running') : false,
        allCollapsed: allCollapsed,
        hasBadge: !!el.querySelector('.trace-badge'),
        modelReasoning: modelRow ? (() => {
          const w = modelRow.querySelector('.trace-nest .tool-inline');
          if (!w) return '';
          const lb = w.querySelector('.tool-label');
          const rc = w.querySelector('.reasoning-card');
          return (lb ? lb.textContent : '') + '||' + (rc ? rc.textContent : '');
        })() : 'NO_ROW',
        modelReasoningIsInline: modelRow ? !!modelRow.querySelector('.trace-nest .tool-inline .tool-expand') : false,
        modelReasoningCollapsed: modelRow ? modelRow.classList.contains('collapsed') : true
      };
    });
    ok('buildFromRows 重建节点行（5 个 trace_node，结束节点被跳过）', fromRows.ok && fromRows.count === 5, JSON.stringify({ count: fromRows.count }));
    ok('buildFromRows 节点名含「模型思考/是否调用工具/执行工具/判定/正在执行节点」且无「结束」',
      fromRows.names.indexOf('模型思考') >= 0 && fromRows.names.indexOf('是否调用工具') >= 0 &&
      fromRows.names.indexOf('执行工具') >= 0 && fromRows.names.indexOf('判定') >= 0 && fromRows.names.indexOf('正在执行节点') >= 0 &&
      fromRows.names.indexOf('结束') < 0,
      JSON.stringify(fromRows.names));
    ok('buildFromRows 输出子行按 parentId 挂到节点（模型产出）', (fromRows.modelBody || '').indexOf('我先创建项目文件') >= 0, fromRows.modelBody);
    ok('buildFromRows 工具节点产出挂到节点下', (fromRows.toolBody || '').indexOf('调用了 2 个工具') >= 0, fromRows.toolBody);
    ok('buildFromRows 判定节点产出挂到节点下（判定：通过·分数90）', (fromRows.judgeBody || '').indexOf('判定：通过') >= 0 && (fromRows.judgeBody || '').indexOf('分数 90') >= 0, fromRows.judgeBody);
    ok('buildFromRows 还原分支命中「已选分支：有工具」', (fromRows.branchText || '').indexOf('已选分支') >= 0 && (fromRows.branchText || '').indexOf('有工具') >= 0, fromRows.branchText);
    ok('buildFromRows 分支详情折叠到所属节点下（收缩隐藏 / 展开可见）',
      fromRows.branchHiddenWhenCollapsed === true && fromRows.branchVisibleWhenExpanded === true,
      JSON.stringify({ hidden: fromRows.branchHiddenWhenCollapsed, visible: fromRows.branchVisibleWhenExpanded }));
    ok('buildFromRows status=1 节点带「正在执行」呼吸态', fromRows.liveRunning === true, 'liveRunning=' + fromRows.liveRunning);
    ok('buildFromRows 默认全部收缩为极简列表（无徽标）', fromRows.allCollapsed === true && fromRows.hasBadge === false, JSON.stringify({ collapsed: fromRows.allCollapsed, badge: fromRows.hasBadge }));
    ok('buildFromRows 重建模型节点「推理」折叠行（chat_events reasoning 列）', (fromRows.modelReasoning || '').indexOf('先分析需求') >= 0, fromRows.modelReasoning);
    ok('buildFromRows 「推理」行采用 📄 推理 折叠行格式（.tool-inline + 展开按钮）',
      (fromRows.modelReasoning || '').indexOf('推理') >= 0 && fromRows.modelReasoningIsInline === true, 'isInline=' + fromRows.modelReasoningIsInline);
    ok('buildFromRows 「推理」折叠行挂节点名下随节点收缩隐藏', fromRows.modelReasoningCollapsed === true, 'collapsed=' + fromRows.modelReasoningCollapsed);

    // 断言 15：节点ID+执行轮数关联 —— 同一 model 节点多次执行（多轮反射循环），
    // 每轮的流式产出必须并入「紧随其自身的那一轮判定」，不可串写到别的轮次。
    // 真实时序：每轮 model 执行 = 一条新 live 消息 + 一段新轨迹（入口节点名重出现触发轮次边界），
    // 故此处两轮分别 bindLive 各自的 wrap（与断言 11c 验证的边界行为一致）。
    const roundKey = await page.evaluate(() => {
      window.Trace.finish();
      const bd = document.getElementById('chatBody');
      const wrap5 = document.createElement('div');
      wrap5.className = 'tmsg assistant';
      wrap5.appendChild(document.createElement('div')).className = 'who';
      wrap5.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap5);
      window.Trace.bindLive(wrap5);

      const runId = 'trace-e2e-run5';
      // 第 1 轮：model(m#1, 工具) → judge(j1#2)
      window.Trace.onNodeRun({ runId, nodeId: 'm', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 1, startedAt: 1 });
      window.Trace.appendModelOutput('m#1', '第一轮候选：用 div 画太阳，再补 CSS 自转。');
      window.Trace.onNodeRun({ runId, nodeId: 'm', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, output: '第一轮候选：用 div 画太阳，再补 CSS 自转。', hasToolCalls: true });
      window.Trace.onNodeRun({ runId, nodeId: 'j1', nodeType: 'judge', taskDesc: '判定', status: 'running', step: 2, startedAt: 3 });
      window.Trace.onNodeRun({ runId, nodeId: 'j1', nodeType: 'judge', taskDesc: '判定', status: 'done', step: 2, startedAt: 3, endedAt: 4, judge: JSON.stringify({ pass: false, score: 40, issues: ['轨道参数缺失'] }) });

      // 第 2 轮：新一轮 live 消息（真实时序：round 帧后 newLive → bindLive）
      window.Trace.finish();
      const wrap5b = document.createElement('div');
      wrap5b.className = 'tmsg assistant';
      wrap5b.appendChild(document.createElement('div')).className = 'who';
      wrap5b.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap5b);
      window.Trace.bindLive(wrap5b);
      // model(m#3, 工具) → judge(j2#4)，验证第一轮产出不串入第二轮
      window.Trace.onNodeRun({ runId, nodeId: 'm', nodeType: 'model', taskDesc: '模型思考', status: 'running', step: 3, startedAt: 5 });
      window.Trace.appendModelOutput('m#3', '第二轮候选：改用 canvas 画轨道并计算公转。');
      window.Trace.onNodeRun({ runId, nodeId: 'm', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 3, startedAt: 5, endedAt: 6, output: '第二轮候选：改用 canvas 画轨道并计算公转。', hasToolCalls: true });
      window.Trace.onNodeRun({ runId, nodeId: 'j2', nodeType: 'judge', taskDesc: '判定', status: 'running', step: 4, startedAt: 7 });
      window.Trace.onNodeRun({ runId, nodeId: 'j2', nodeType: 'judge', taskDesc: '判定', status: 'done', step: 4, startedAt: 7, endedAt: 8, judge: JSON.stringify({ pass: true, score: 95, issues: [] }) });

      const j1 = wrap5.querySelector('.trace-row[data-row="j1#2"]');
      const j2 = wrap5b.querySelector('.trace-row[data-row="j2#4"]');
      const m1 = wrap5.querySelector('.trace-row[data-row="m#1"]');
      const m3 = wrap5b.querySelector('.trace-row[data-row="m#3"]');
      const j1Text = j1 ? j1.querySelector('.trace-body').textContent : '';
      const j2Text = j2 ? j2.querySelector('.trace-body').textContent : '';
      return {
        j1HasRound1: j1Text.indexOf('第一轮候选') >= 0,
        j1HasRound2: j1Text.indexOf('第二轮候选') >= 0,           // 期望 false（不串写）
        j2HasRound2: j2Text.indexOf('第二轮候选') >= 0,
        j2HasRound1: j2Text.indexOf('第一轮候选') >= 0,           // 期望 false（不串写）
        m1Empty: m1 ? (m1.querySelector('.trace-body').textContent || '').length === 0 : false,
        m3Empty: m3 ? (m3.querySelector('.trace-body').textContent || '').length === 0 : false
      };
    });
    ok('第1轮模型产出并入第1轮判定(j1#2)', roundKey.j1HasRound1 === true, JSON.stringify(roundKey));
    ok('第1轮判定不含第2轮产出（不串写）', roundKey.j1HasRound2 === false, 'j1HasRound2=' + roundKey.j1HasRound2);
    ok('第2轮模型产出并入第2轮判定(j2#4)', roundKey.j2HasRound2 === true, JSON.stringify(roundKey));
    ok('第2轮判定不含第1轮产出（不串写）', roundKey.j2HasRound1 === false, 'j2HasRound1=' + roundKey.j2HasRound1);
    ok('两轮模型节点体均已清空（产出归位到各自判定）', roundKey.m1Empty === true && roundKey.m3Empty === true, JSON.stringify({ m1Empty: roundKey.m1Empty, m3Empty: roundKey.m3Empty }));

    // 断言 17：刷新/切会话按轮渲染 —— 多轮会话 history 经 renderHistory 后，每个非首轮 assistant 前
    // 出现「第 N / M 轮」分隔（与运行期 roundSep 同构对齐），且中间轮 assistant 气泡正文被抑制
    // （该轮产出已在执行轨迹节点下，不重复进气泡）；末轮 assistant 保留最终答复。
    const refreshRound = await page.evaluate(() => {
      if (!window.__renderHistoryForTest) return { ok: false, reason: 'no hook' };
      // 模拟后端 attachTraceRows 产出的单 task 两轮 payload
      const payload = [
        { role: 'user', content: '帮我做X', sessionId: 's1', seq: 1 },
        { role: 'assistant', content: '第一轮：我先分析需求并调用工具。', round: 1, roundTotal: 2, seq: 2,
          traceRows: [
            { role: 'trace_node', name: '模型思考', guid: 'r1:n1:1', status: 0, reasoning: '先分析需求' },
            { role: 'trace_output', name: '模型思考', guid: 'r1:n1:1:out', parentId: 'r1:n1:1', content: '我先分析需求' },
            { role: 'trace_node', name: '是否调用工具', guid: 'r1:n2:2', status: 0 },
            { role: 'trace_edge', name: '', guid: 'r1:n2:2:edge', parentId: 'r1:n2:2', content: '已选分支：有工具' },
            { role: 'trace_node', name: '执行工具', guid: 'r1:n3:3', status: 0 },
            { role: 'trace_output', name: '执行工具', guid: 'r1:n3:3:out', parentId: 'r1:n3:3', content: '调用了工具' }
          ]
        },
        { role: 'assistant', content: '第二轮：这是最终答复。', round: 2, roundTotal: 2, seq: 3,
          traceRows: [
            { role: 'trace_node', name: '模型思考', guid: 'r2:n1:1', status: 0 },
            { role: 'trace_output', name: '模型思考', guid: 'r2:n1:1:out', parentId: 'r2:n1:1', content: '生成最终答复' },
            { role: 'trace_node', name: '执行工具', guid: 'r2:n2:2', status: 0 },
            { role: 'trace_output', name: '执行工具', guid: 'r2:n2:2:out', parentId: 'r2:n2:2', content: '完成收尾' }
          ]
        }
      ];
      const bd = document.getElementById('chatBody');
      bd.innerHTML = '';   // 清空前面断言构造的 live 消息，仅测量本次历史渲染
      window.__renderHistoryForTest(payload);
      const seps = bd.querySelectorAll('.round-sep');
      const sepText = seps.length ? seps[0].textContent : '';
      const assistants = bd.querySelectorAll('.tmsg.assistant');
      const bubble1 = assistants[0] ? assistants[0].querySelector('.bubble') : null;
      const bubble2 = assistants[1] ? assistants[1].querySelector('.bubble') : null;
      const traceRows1 = assistants[0] ? assistants[0].querySelectorAll('.trace-inline .trace-row').length : -1;
      const traceRows2 = assistants[1] ? assistants[1].querySelectorAll('.trace-inline .trace-row').length : -1;
      return {
        ok: true,
        sepCount: seps.length,
        sepText: sepText,
        bubble1Text: bubble1 ? bubble1.textContent.trim() : 'NO_BUBBLE',
        bubble2Text: bubble2 ? bubble2.textContent.trim() : 'NO_BUBBLE',
        traceRows1: traceRows1,
        traceRows2: traceRows2,
        assistantCount: assistants.length
      };
    });
    ok('刷新渲染按轮分隔：非首轮前出现「第 N / M 轮」', refreshRound.ok && refreshRound.sepCount === 1 && (refreshRound.sepText || '').indexOf('第 2 / 2 轮') >= 0, JSON.stringify(refreshRound));
    ok('刷新渲染中间轮 assistant 气泡保留本轮回复（与实时对齐，产出另在节点下）', refreshRound.ok && (refreshRound.bubble1Text || '').indexOf('第一轮') >= 0, 'bubble1=' + JSON.stringify(refreshRound.bubble1Text));
    ok('刷新渲染末轮 assistant 气泡保留最终答复', refreshRound.ok && (refreshRound.bubble2Text || '').indexOf('最终答复') >= 0, 'bubble2=' + refreshRound.bubble2Text);
    ok('刷新渲染两轮轨迹在各自消息下重建（中间轮3节点 / 末轮2节点，结束节点跳过）',
      refreshRound.ok && refreshRound.traceRows1 === 3 && refreshRound.traceRows2 === 2,
      JSON.stringify({ t1: refreshRound.traceRows1, t2: refreshRound.traceRows2 }));

    // 断言 18：实时工具结果折叠到「执行工具」节点名下（用户需求：工具结果卡应折叠在 执行工具 下，而非作为独立卡片平铺在聊天区）。
    // 覆盖：运行期执行工具节点 running 时，SSE 的 tool_start/tool_end 经 app.js 内部 toolStart/toolEnd，
    // 把工具结果卡包进 .tool-inline 并挂到该节点 .trace-nest 之下；结束自动收起；非 agent loop 时回退 body 平铺（此处测新路径）。
    const toolNest = await page.evaluate(() => {
      window.Trace.finish();
      const bd = document.getElementById('chatBody');
      const wrap = document.createElement('div');
      wrap.className = 'tmsg assistant';
      wrap.appendChild(document.createElement('div')).className = 'who';
      wrap.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap);
      window.Trace.bindLive(wrap);

      const runId = 'trace-e2e-toolnest';
      // 执行工具节点 running：currentToolNest() 应命中其 .trace-nest
      window.Trace.onNodeRun({ runId, nodeId: 'tn', nodeType: 'tools', taskDesc: '执行工具', status: 'running', step: 1, startedAt: 1 });

      // 模拟 SSE 帧：工具开始
      window.__mowen_test.toolStart({ name: 'read_file', args: { path: 'main.go' }, id: 'tool-1' });
      const rowSel = '.trace-row[data-row="tn#1"]';
      const startInfo = (function () {
        const row = document.querySelector(rowSel);
        const nest = row ? row.querySelector('.trace-nest') : null;
        const inline = nest ? nest.querySelector('.tool-inline') : null;
        const panel = inline ? inline.querySelector('.tool-panel') : null;
        const card = panel ? panel.querySelector('.toolcard') : null;
        const label = inline ? inline.querySelector('.tool-label') : null;
        return {
          hasInlineInNest: !!inline,
          inlineExpanded: inline ? inline.classList.contains('expanded') : false,
          cardInPanel: !!card,
          cardName: card && card.querySelector('.tname') ? card.querySelector('.tname').textContent : '',
          labelText: label ? label.textContent : '',
          standaloneInBody: !!document.querySelector('#chatBody > .toolcard')
        };
      })();

      // 模拟 SSE 帧：工具结束
      window.__mowen_test.toolEnd({ name: 'read_file', id: 'tool-1', ok: true, result: 'package main', ms: 12 });
      const endInfo = (function () {
        const row = document.querySelector(rowSel);
        const nest = row ? row.querySelector('.trace-nest') : null;
        const inline = nest ? nest.querySelector('.tool-inline') : null;
        const panel = inline ? inline.querySelector('.tool-panel') : null;
        const card = panel ? panel.querySelector('.toolcard') : null;
        const label = inline ? inline.querySelector('.tool-label') : null;
        const state = card && card.querySelector('.tstate') ? card.querySelector('.tstate').textContent : '';
        // 结果块是卡片内第二个 <pre>（第一个是 .targs 参数块），用 :not(.targs) 精确命中。
        const resultPre = card ? card.querySelector('pre:not(.targs)') : null;
        const resultText = resultPre ? resultPre.textContent : '';
        return {
          inlineCollapsed: inline ? !inline.classList.contains('expanded') : false,
          panelHidden: panel ? getComputedStyle(panel).display === 'none' : false,
          labelText: label ? label.textContent : '',
          cardState: state,
          cardResult: resultText
        };
      })();

      return { startInfo: startInfo, endInfo: endInfo };
    });
    ok('工具开始：结果卡折叠进「执行工具」节点 .trace-nest（而非 body 平铺独立卡片）',
      toolNest.startInfo.hasInlineInNest && !toolNest.startInfo.inlineExpanded && toolNest.startInfo.cardInPanel &&
      toolNest.startInfo.cardName === 'read_file' && toolNest.startInfo.standaloneInBody === false,
      JSON.stringify(toolNest.startInfo));
    ok('工具开始：折叠行默认收起（极简模式）且摘要含工具名',
      !toolNest.startInfo.inlineExpanded && (toolNest.startInfo.labelText || '').indexOf('read_file') >= 0,
      toolNest.startInfo.labelText);
    ok('工具结束：折叠行自动收起（panel 隐藏）',
      toolNest.endInfo.inlineCollapsed && toolNest.endInfo.panelHidden,
      JSON.stringify(toolNest.endInfo));
    ok('工具结束：摘要更新为结果预览、状态显示完成、结果块含返回值',
      (toolNest.endInfo.labelText || '').indexOf('package main') >= 0 &&
      (toolNest.endInfo.cardState || '').indexOf('完成') >= 0 &&
      (toolNest.endInfo.cardResult || '').indexOf('package main') >= 0,
      JSON.stringify(toolNest.endInfo));

    // 断言 18b：工具帧缓冲落位（20260916 修复）—— tool_start/tool_end 到达时若 Trace 未绑定 live 消息
    //（首个 live 创建前 / 轮次边界 finish 之后 / 断线重放窗口），不得孤儿化平铺在聊天顶层；
    // 应与 node_run 一样缓冲，等 bindLive flush 轨迹节点后再落位到「执行工具」节点名下。
    // 同时验证非画布回退：本会话从未出现轨迹事件时，工具卡仍平铺 body（旧行为保留）。
    const toolBuffer = await page.evaluate(() => {
      window.Trace.clear();   // 重置：sawTraceEvent=false，模拟「非画布会话」
      const bd = document.getElementById('chatBody');

      // 场景 B（回退）：无轨迹事件 → tool_start 直接平铺 body（旧行为）
      window.__mowen_test.toolStart({ name: 'bash', args: { cmd: 'ls' }, id: 'tb-fallback' });
      const fallbackCard = document.querySelector('#chatBody > .toolcard');
      const fallbackName = fallbackCard && fallbackCard.querySelector('.tname') ? fallbackCard.querySelector('.tname').textContent : '';
      window.__mowen_test.toolEnd({ name: 'bash', id: 'tb-fallback', ok: true, result: 'file1\nfile2', ms: 3 });
      const fallbackState = fallbackCard && fallbackCard.querySelector('.tstate') ? fallbackCard.querySelector('.tstate').textContent : '';
      const fallbackOk = !!fallbackCard && fallbackName === 'bash' && fallbackState.indexOf('完成') >= 0;
      if (fallbackCard) fallbackCard.remove();   // 清理，避免污染后续断言

      // 场景 A（修复目标）：已出现轨迹事件（画布任务）但 Trace 未绑定 live → tool_start/tool_end 缓冲
      // 真实时序：start 节点 node_run（sawTraceEvent=true，不渲染）→ 模型产出工具调用 →
      // tool_start 先于 live 就绪到达 → tools 节点 running（缓冲）→ tool_end → 首条 delta 建 live → 落位
      window.Trace.onNodeRun({ runId: 'bf-run', nodeId: 'start', nodeType: 'start', taskDesc: '开始', status: 'running', step: 0 });
      window.__mowen_test.toolStart({ name: 'write_file', args: { content: '<html></html>' }, id: 'tb-buffered' });
      const bufferedNoStandalone = !document.querySelector('#chatBody > .toolcard');   // 不孤儿化
      const bufferedQueued = (window.getS ? window.getS() : {}) && true;                // 占位，真实断言看落位结果
      window.Trace.onNodeRun({ runId: 'bf-run', nodeId: 'tf', nodeType: 'tools', taskDesc: '数据分析助手', status: 'running', step: 2, startedAt: 1 });
      window.__mowen_test.toolEnd({ name: 'write_file', id: 'tb-buffered', ok: true, result: '已创建 solar-system.html', ms: 1 });

      // live 消息就绪：bindLive flush 轨迹节点 → flushPendingToolFrames 落位工具卡
      const wrapB = document.createElement('div');
      wrapB.className = 'tmsg assistant';
      wrapB.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrapB);
      window.Trace.bindLive(wrapB);
      window.__mowen_test.flushPendingToolFrames();

      const row = wrapB.querySelector('.trace-row[data-row="tf#2"]');
      const nest = row ? row.querySelector('.trace-nest') : null;
      const inline = nest ? nest.querySelector('.tool-inline') : null;
      const panel = inline ? inline.querySelector('.tool-panel') : null;
      const card = panel ? panel.querySelector('.toolcard') : null;
      const resultPre = card ? card.querySelector('pre:not(.targs)') : null;
      return {
        fallbackOk: fallbackOk,
        bufferedNoStandalone: bufferedNoStandalone,
        bufferedQueued: bufferedQueued,
        rowFound: !!row,
        rowName: row ? row.querySelector('.trace-node-name').textContent : '',
        nestedInToolsNode: !!(card && row && row.querySelector('.trace-node-name').textContent === '数据分析助手'),
        cardState: card && card.querySelector('.tstate') ? card.querySelector('.tstate').textContent : '',
        cardResult: resultPre ? resultPre.textContent : '',
        stillNoStandalone: !document.querySelector('#chatBody > .toolcard')
      };
    });
    ok('非画布回退：无轨迹事件时工具卡仍平铺 body（旧行为保留）', toolBuffer.fallbackOk === true);
    ok('画布任务无 live 时 tool_start 不孤儿化（缓冲等待，不出顶层卡）',
      toolBuffer.bufferedNoStandalone === true && toolBuffer.rowFound === true &&
      toolBuffer.nestedInToolsNode === true && toolBuffer.stillNoStandalone === true,
      JSON.stringify(toolBuffer));
    ok('缓冲的 tool_end flush 后按序生效（状态完成 + 结果在卡内）',
      (toolBuffer.cardState || '').indexOf('完成') >= 0 && (toolBuffer.cardResult || '').indexOf('solar-system.html') >= 0,
      JSON.stringify({ state: toolBuffer.cardState, result: toolBuffer.cardResult }));

    ok('无页面 JS 异常', pageErrors.length === 0, pageErrors.join(' | '));

    await browser.close();
  } catch (e) {
    if (browser) try { await browser.close(); } catch (_) {}
    results.push({ name: '运行异常', pass: false, extra: String(e && e.stack || e) });
  }

  const passed = results.filter(r => r.pass).length;
  const failed = results.filter(r => !r.pass);
  console.log('TRACE_E2E_RESULT ' + JSON.stringify({ total: results.length, passed: passed, failed: failed.length, details: results }));
  process.exitCode = failed.length ? 1 : 0;
})();
