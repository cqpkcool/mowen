/*
 * Reflection Graph 执行轨迹可视化（前端）
 * ------------------------------------------------------------
 * 由后端 agent loop 引擎实时下发的 node_run / edge_taken 事件驱动。
 *
 * 渲染形态（嵌入回复内容前、极简纯文本、按节点名折叠展开）：
 *   - 嵌入到当前助手 live 消息的「回复气泡之前」(.trace-inline 容器，由 app.js 在 newLive 末尾
 *     调用 Trace.bindLive(wrap) 挂载)，不以独立 banner 置顶、也不于聊天末尾追加卡片。
 *   - 每条节点 = 一行：节点名作箭头折叠头，该节点产出挂在节点名下方（规则 R2）。
 *       · 执行中：行自动展开（可见实时产出），节点名带「渐变呼吸」动效（规则 R3）。
 *       · 已完成/失败：自动折叠为极简列表，点击节点名/箭头展开复查。
 *       · 用户手动折叠/展开过的行，运行结束不再被自动切换覆盖。
 *   - 本轮「推理」折叠行（app.js newLive 创建）被移入思考节点（nodeType=model）名下的 .trace-nest，
 *     随该节点一起「收缩隐藏 / 展开显示」，避免与思考节点产出重复铺开。
 *   - 无容器方框、无分隔线、无状态徽标；失败节点仅以纯文本标红。
 *   - 条件分支命中详情（FR-4 / §3）：归属「分支节点」自身（落库 parent_id = 分支节点 guid），
 *     随该节点的收缩态一起隐藏 / 显示（规则 R7），不单独成一条顶层轨迹行。
 *
 * 渲染位置：唯一位置是「回复气泡之前」的 .trace-inline。曾经同步镜像到右侧 dock
 * 的「执行轨迹」面板（#dockTraceRows / #dockTraceBadge），因同一份轨迹在聊天与 dock
 * 两处重复出现，已按要求整体移除（index.html 面板 + 本模块镜像逻辑 + 对应 CSS）。
 *
 * 时序：首条 node_run 通常早于首条 reasoning/delta（即早于 newLive 创建 bubble），故在 live 容器
 * 就绪前先缓冲事件，bindLive 时一次性 flush。
 */
(function () {
  'use strict';

  var NODE_TYPE_LABEL = {
    start: '开始', end: '结束', model: '模型思考', tools: '执行工具',
    judge: '判定', branch: '条件分支', validate: '校验', e2e: 'E2E 测试', intent: '意图分流',
    plan: '规划', summarize: '观察摘要', compress: '分层压缩', knowledge: '知识库检索', compact: '上下文压缩', repl: '代码执行',
    'word-template': 'Word 样式加载',
    'model-constraint': '格式约束生成', 'template-render': '渲染并导出'
  };
  function typeLabel(t) { return NODE_TYPE_LABEL[t] || t || '节点'; }

  // 「决定/决策」类节点：judge 与 validate 语义等价（judge + 通过/不通过），模型节点的产出
  // 应并入此类节点的展开体（决定下方），而非单独成行挂在末尾。
  var DECISION_TYPES = { judge: true, validate: true };

  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"]/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c];
    });
  }

  // 极简右向 chevron：折叠时朝右(▶)，展开时旋转 90° 朝下(▼)。
  var CARET_SVG = '<svg class="trace-caret" width="12" height="12" viewBox="0 0 24 24" fill="none" ' +
    'stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round">' +
    '<path d="M9 18l6-6-6-6"/></svg>';

  // ── tools 节点 trace_output 的 _tv 信封（渲染一致性 P0，见 docs/render-stream-consistency.md）──
  // 后端 trace_recorder 把每次工具调用落为 {kind:'tool',name,args,ok,ms,output} 段、
  // 节点自身产出落为 {kind:'text'} 段。刷新侧重建折叠卡必须与实时用同一个构建函数：
  // 卡构建器长在 app.js 闭包里，经 window.__buildToolCallInline 接缝注入（app.js 先于本文件
  // 执行，函数声明在加载期即挂出，无时序问题）。接缝缺席（分片被裁/测试单载 trace.js）时
  // 退回纯文本行——信息不丢，形态退化。
  function parseToolEnvelope(content) {
    if (!content || content.indexOf('"_tv"') < 0) return null;
    var o = null;
    try { o = JSON.parse(content); } catch (e) { return null; }
    if (o && o._tv === 1 && Object.prototype.toString.call(o.items) === '[object Array]') return o.items;
    return null;
  }
  function toolSegText(it) {
    var head = (it.name || 'tool') + (it.ok === false ? '（失败）' : '（成功）');
    return it.output ? head + '\n' + it.output : head;
  }
  function appendBodyText(b, ct) {
    if (!b || !ct) return;
    if (!b.textContent) b.textContent = ct;
    else b.textContent = b.textContent + '\n\n' + ct;
  }

  // 不渲染的节点类型：开始（R1）与结束（R1 扩展）。二者仅承载流程起止语义，
  // 没有用户可看的产出（结束节点的「已生成最终回复」提示无信息量），故一律不建行。
  function skipNode(nodeType) { return nodeType === 'start' || nodeType === 'end'; }
  // chat_events 轨迹行不存 nodeType，只能按节点名兜底识别结束节点（录制器已改为不落库，
  // 此处覆盖历史遗留数据：结束节点名 = taskDesc，一般为「结束」；任务描述缺省时回退为 nodeType「end」）。
  function isEndRowName(name) { return name === '结束' || name === 'end'; }

  // 本轮「推理」（思维链）折叠行：与 app.js buildCollapsibleInline 同构的 .tool-inline
  //（📄 推理 摘要 + 点击展开全文），使历史回看下节点内的推理行与运行期/正文行格式一致。
  function buildReasoningInline(text) {
    // 摘要口径单一出处：app.js 的 reasonPreview（λ脚本序 app.js 先加载，窗口钩子此时已在）。
    var preview = typeof window.__reasonPreview === 'function'
      ? window.__reasonPreview(text)
      : (function () {
        var p = String(text == null ? '' : text).replace(/\s+/g, ' ').trim();
        return p.length > 120 ? p.slice(0, 117) + '...' : p;
      })();
    var wrap = document.createElement('div');
    wrap.className = 'tool-inline';
    var row = document.createElement('div');
    row.className = 'tool-inline-row';
    var icon = document.createElement('span');
    icon.className = 'tool-icon';
    icon.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="2"/><path d="M9 12h6"/></svg>';
    var label = document.createElement('span');
    label.className = 'tool-label';
    label.textContent = '推理 ' + preview;
    // 展开箭头置于行首（与「执行工具」轨迹行头 .trace-caret 同款样式与旋转行为）
    var expander = document.createElement('button');
    expander.className = 'tool-expand';
    expander.title = '展开';
    expander.innerHTML = CARET_SVG;
    row.appendChild(expander);
    row.appendChild(icon);
    row.appendChild(label);
    var panel = document.createElement('div');
    panel.className = 'tool-panel';
    panel.style.display = 'none';
    var card = document.createElement('div');
    card.className = 'toolcard reasoning-card';
    var th = document.createElement('div');
    th.className = 'th';
    var tn = document.createElement('span');
    tn.className = 'tname';
    tn.textContent = '推理';
    th.appendChild(tn);
    card.appendChild(th);
    var rb = document.createElement('div');
    rb.className = 'rtext';
    rb.textContent = String(text == null ? '' : text);
    card.appendChild(rb);
    panel.appendChild(card);
    wrap.appendChild(row);
    wrap.appendChild(panel);
    row.addEventListener('click', function (e) {
      e.stopPropagation();
      var visible = panel.style.display !== 'none';
      panel.style.display = visible ? 'none' : '';
      wrap.classList.toggle('expanded', !visible);
      expander.title = visible ? '展开' : '收起';
      expander.style.transform = visible ? '' : 'rotate(90deg)';
    });
    return wrap;
  }

  var state = {
    runs: {},          // runId -> { rows:{}, nodeRuns:[], edges:[] }
    liveWrap: null,    // 当前助手 live 消息 wrap（.tmsg.assistant）
    inlineEl: null,    // 嵌入在 live 消息内的轨迹容器（位于 .bubble 之前）
    reasonEl: null,    // 本轮「推理」折叠行（将被移入思考节点名下）
    pending: [],       // liveWrap 就绪前的事件缓冲 [{type, data}]
    currentRunId: null,
    modelRowsByKey: {},  // nodeId#step -> rec（按「节点ID+执行轮数」唯一定位模型节点行，供流式产出归位）
    pendingModelOutput: {}, // nodeId#step -> 累积文本（节点行尚未建立时缓冲）
    sawIntermediateModel: false, // 本轮是否已出现「调用了工具的模型节点」（中间过程）
    finalAnswerMode: false,      // 当前流式中的模型节点是否为最终答复节点（产出去气泡而非节点）
    lastModelKey: null,          // 最近一个模型节点行的复合键（nodeId#step），其产出待并入紧随的「决定」节点
    firstNodeName: null,         // 本轮首个已渲染节点名（=入口节点名）；其名字重出现即新一轮（旧引擎无 round 字段时的兜底）
    firstNodeKey: null,          // 上述首节点的复合键（nodeId#step）：排除同一执行自身的 running/done 更新（同键不算重执行）
    seenRound: 1,                // 当前轨迹块所属轮次（单调递增，不随 startNewRound 复位）：node_run 帧的 round 超过它即说明进入了新一轮
    onRoundBoundary: null        // 新一轮边界回调（app.js 注册：作废当前 live 消息；「第 N / M 轮」分隔由随后的 round 帧补发）
  };

  // live 容器是否仍然可用：必须是当前助手 live 消息、且未被 renderHistory 重建摘除。
  function liveReady() { return !!(state.liveWrap && state.liveWrap.isConnected); }

  // ── 绑定当前助手 live 消息：把轨迹容器插入 .bubble 之前，并 flush 缓冲 ──
  function bindLive(wrap) {
    if (!wrap) return;
    if (state.liveWrap !== wrap) startNewRound();
    state.liveWrap = wrap;
    state.inlineEl = null;
    captureReasoning(wrap);
    ensureInline();
    var p = state.pending;
    if (p.length) {
      state.pending = [];
      for (var i = 0; i < p.length; i++) {
        if (p[i].type === 'node') applyNodeRun(p[i].data);
        else applyEdgeTaken(p[i].data);
      }
    }
    attachReasoning();  // 思考节点行若已存在，立即补挂推理内容
  }

  // 新一轮开始：重置本轮状态。旧一轮已渲染的 DOM 保持不动（归档），
  // 但模块不再指向它 —— 否则新一轮早到的 node_run 会错画进上一条回复的轨迹里。
  function startNewRound() {
    state.runs = {};
    state.currentRunId = null;
    state.inlineEl = null;
    state.reasonEl = null;
    state.modelRowsByKey = {};
    state.pendingModelOutput = {};
    state.sawIntermediateModel = false;
    state.finalAnswerMode = false;
    state.lastModelKey = null;
    state.firstNodeName = null;
    state.firstNodeKey = null;
  }

  function ensureInline() {
    if (state.inlineEl) return state.inlineEl;
    var wrap = state.liveWrap;
    if (!wrap) return null;
    var el = document.createElement('div');
    el.className = 'trace-inline';
    var bubble = wrap.querySelector('.bubble');
    if (bubble) wrap.insertBefore(el, bubble);
    else wrap.appendChild(el);
    state.inlineEl = el;
    return el;
  }

  // 认出 live 消息内的「推理」折叠行（含 .reasoning-card），避免误抓普通工具行。
  function captureReasoning(wrap) {
    if (!wrap) return;
    var cand = wrap.querySelector('.tool-inline');
    if (cand && cand.querySelector && cand.querySelector('.reasoning-card')) state.reasonEl = cand;
  }

  function currentModelRow() {
    var rs = state.currentRunId ? state.runs[state.currentRunId] : null;
    if (!rs) return null;
    for (var k in rs.rows) {
      if (!rs.rows.hasOwnProperty(k)) continue;
      if (rs.rows[k].nodeType === 'model') return rs.rows[k];
    }
    return null;
  }

  // 把本轮「推理」折叠行挂到思考节点名下的 .trace-nest（随该节点收缩隐藏 / 展开显示）。
  function attachReasoning(rec) {
    var el = state.reasonEl;
    var target = rec || currentModelRow();
    if (!el || !target || !target.inline) return false;
    var nest = target.inline.querySelector('.trace-nest');
    if (!nest) return false;
    if (el.parentNode === nest) return true;
    nest.appendChild(el);
    return true;
  }

  // ── run 状态桶 ──
  function ensureRun(runId) {
    if (state.runs[runId]) return state.runs[runId];
    var rs = { rows: {}, nodeRuns: [], edges: [] };
    state.runs[runId] = rs;
    return rs;
  }

  // 清除所有节点行上的「正在执行」呼吸动效（本轮结束后应为静态终态，不留残影）。
  function clearRunning() {
    for (var rid in state.runs) {
      if (!state.runs.hasOwnProperty(rid)) continue;
      var rows = state.runs[rid].rows;
      for (var k in rows) {
        if (!rows.hasOwnProperty(k)) continue;
        var el = rows[k].inline;
        if (!el) continue;
        var nm = el.querySelector('.trace-node-name');
        if (nm) nm.classList.remove('rf-trace-running');
      }
    }
  }

  function setRowCollapsed(rowEl, collapsed) {
    if (!rowEl) return;
    rowEl.classList.toggle('collapsed', !!collapsed);
    var tb = rowEl.querySelector('.trace-body');
    if (tb) tb.classList.toggle('collapsed', !!collapsed);
  }

  function buildRowEl() {
    var row = document.createElement('div');
    // 默认折叠为极简列表：节点产出挂在节点名下方，点箭头/节点名展开。
    // .trace-branch-detail（分支命中详情）与 .trace-body / .trace-nest 同属该行折叠域，
    // 折叠态由 CSS `.trace-row.collapsed .trace-branch-detail{display:none}` 统一隐藏。
    row.className = 'trace-row collapsed';
    row.innerHTML =
      '<div class="trace-row-head">' + CARET_SVG +
      '<span class="trace-node-name"></span>' +
      '</div>' +
      '<div class="trace-nest"></div>' +
      '<div class="trace-body collapsed"></div>' +
      '<div class="trace-branch-detail" style="display:none"></div>';
    row.querySelector('.trace-row-head').addEventListener('click', function () {
      setRowCollapsed(row, !row.classList.contains('collapsed'));
      row.__userToggled = true;  // 手动切换后，运行结束不再自动改折叠态
    });
    return row;
  }

  function makeRow(key, d) {
    // 本轮首个节点行 = 入口节点：记下其显示名与复合键，供 onNodeRun 的「兜底边界检测」（入口
    // 节点名重出现且非同一执行 = 新一轮）。帧自带 round 时走 round 判据，这里只为老引擎/老数据
    // 兜底；同键的 running/done 状态更新不算重执行，与「重试复用同一 guid 不误切」对齐。
    if (!state.firstNodeName) {
      state.firstNodeName = labelOf(d);
      state.firstNodeKey = key;
    }
    var inline = buildRowEl();
    inline.setAttribute('data-row', key);
    var inlineC = ensureInline();
    if (inlineC) inlineC.appendChild(inline);
    var rec = { inline: inline, nodeType: d.nodeType, key: key };
    // 思考节点：本轮「推理」内容挂进它名下，随它收缩隐藏 / 展开显示；并按「节点ID+执行轮数」
    // 复合键记录 O(1) 索引，供流式产出归位（多轮反射循环里同一模型节点会多次执行，step 不同）。
    if (d.nodeType === 'model') {
      attachReasoning(rec);
      state.modelRowsByKey[key] = rec;
      state.lastModelKey = key;   // 记录最近模型节点的复合键，供其产出并入紧随的「决定」节点
      flushPendingModelOutput(key, rec);
    }
    return rec;
  }

  function labelOf(d) { return d.taskDesc || typeLabel(d.nodeType); }

  function applyNodeRun(d) {
    var rs = ensureRun(d.runId);
    state.currentRunId = d.runId;
    var key = d.nodeId + '#' + (d.step != null ? d.step : 0);
    var rec = rs.rows[key];
    if (!rec) { rs.rows[key] = rec = makeRow(key, d); }
    var name = labelOf(d);
    var running = d.status === 'running';
    // 模型节点：区分「中间过程节点」与「最终答复节点」。
    //   - 运行开始时：若本轮已出现调用过工具的模型节点，则当前模型节点为最终答复（产出去气泡，不挂节点）。
    //   - 结束时：若本节点调用了工具（hasToolCalls），标记为已见中间过程，供后续最终节点判断。
    if (d.nodeType === 'model') {
      if (running) state.finalAnswerMode = state.sawIntermediateModel;
      else if (d.status === 'done' && d.hasToolCalls === true) state.sawIntermediateModel = true;
    }
    var rowEl = rec.inline;
    if (rowEl) {
      var nm = rowEl.querySelector('.trace-node-name');
      // 节点名即纯文本小标题；仅执行中加「渐变呼吸」动效（规则 R3），无状态徽标。
      if (nm) { nm.textContent = name; nm.classList.toggle('rf-trace-running', !!running); }
      var head = rowEl.querySelector('.trace-row-head');
      if (head) head.classList.toggle('trace-error', d.status === 'error');
      if (!running) {
        // 最终答复模型节点：产出（已在气泡展示）不重复挂进节点，节点体留空。
        if (d.nodeType === 'model' && d.hasToolCalls === false) clearBody(rowEl);
        else fillBody(rowEl, d);
      }
      // 执行中自动展开（可见实时产出）→ 结束自动折叠为极简列表。用户手动切换过的行不再被覆盖。
      if (!rowEl.__userToggled) setRowCollapsed(rowEl, !running);
    }
    // 决定类节点（判定/校验）：把上一模型节点的产出并入本节点展开体（决定下方），
    // 模型节点体留空（产出已归入决定，避免单独成行挂在末尾）。须在 done（fillBody 之后）注入，
    // 否则 done 的 fillBody 会整体覆盖正文、冲掉已注入的子块。
    if (DECISION_TYPES[d.nodeType] && !running && state.lastModelKey) {
      moveModelOutputToJudge(rec);
    }
    pushNodeRun(rs, d);
    highlightCanvas(rs);
    if (window.ChatScroll) { try { ChatScroll.scroll(); } catch (e) {} }
  }

  // 流式产出归位：把某模型节点（由复合键 nodeId#step 定位）的实时文本追加到其节点体下。
  // 仅处理「中间过程」模型节点（最终答复节点由 app.js 直接写气泡，不调用本方法）。
  // 用复合键而非 nodeId，确保多轮反射循环里每轮模型节点各自归位、互不串写。
  function appendModelOutput(key, text) {
    if (!text) return;
    var rec = state.modelRowsByKey[key];
    if (!rec) {
      // 节点行尚未建立（极少见：delta 早于 node_run running）：先按复合键缓冲，建立时 flush。
      state.pendingModelOutput[key] = (state.pendingModelOutput[key] || '') + text;
      return;
    }
    var rowEl = rec.inline;
    if (!rowEl) return;
    var b = rowEl.querySelector('.trace-body');
    if (!b) return;
    // 只往一枚文本节点后面追加增量：旧写法把「到目前为止的整串」读回来再写回去，每一帧都要把子节点全拆掉重建，
    // 输出越长每一帧越贵（整趟流下来是 O(n^2) 个字节），而且会把注入进来的子块一起抹掉。
    var tn = b.lastChild;
    if (!tn || tn.nodeType !== 3) {
      tn = document.createTextNode('');
      b.appendChild(tn);
    }
    tn.appendData(text);
    // 流式期间保持展开，便于实时看到产出。
    if (!rowEl.__userToggled) setRowCollapsed(rowEl, false);
  }

  function flushPendingModelOutput(key, rec) {
    var buf = state.pendingModelOutput[key];
    if (!buf) return;
    delete state.pendingModelOutput[key];
    appendModelOutput(key, buf);
  }

  // 返回当前执行工具节点（tools）名下的 .trace-nest 容器，供 app.js 把工具结果折叠行挂进来。
  // 优先找 running 状态的工具节点；没有 running 则退到本轮最近一次创建的工具节点。
  // 非 agent loop / 无 trace 时返回 null，app.js 回退到原来的 body 平铺行为。
  function currentToolNest() {
    if (!liveReady()) return null;
    var rs = state.currentRunId ? state.runs[state.currentRunId] : null;
    if (!rs) return null;
    var fallback = null;
    for (var k in rs.rows) {
      if (!rs.rows.hasOwnProperty(k)) continue;
      var rec = rs.rows[k];
      if (rec.nodeType !== 'tools' || !rec.inline) continue;
      var nest = rec.inline.querySelector('.trace-nest');
      if (!nest) continue;
      var nm = rec.inline.querySelector('.trace-node-name');
      var isRunning = nm && nm.classList.contains('rf-trace-running');
      if (isRunning) return nest;
      if (!fallback) fallback = nest;
    }
    return fallback;
  }

  function clearBody(rowEl) {
    if (!rowEl) return;
    var b = rowEl.querySelector('.trace-body');
    if (b) { b.textContent = ''; b.classList.add('collapsed'); }
  }

  // 把模型产出作为子块注入某行展开体（置于最前，即「模型产出」在「判定结果」之上）。
  function injectModelOutputSub(rec, out) {
    var rowEl = rec.inline;
    if (!rowEl) return;
    var b = rowEl.querySelector('.trace-body');
    if (!b) return;
    var sub = document.createElement('div');
    sub.className = 'trace-sub trace-sub-model';
    var lab = document.createElement('span');
    lab.className = 'trace-sub-label';
    lab.textContent = '模型产出';
    sub.appendChild(lab);
    sub.appendChild(document.createTextNode(out));
    b.insertBefore(sub, b.firstChild);
  }

  // 模型产出归位到「决定」节点（判定/校验）下方：读取最近模型节点体（按复合键 nodeId#step 定位）的文本，
  // 作为子块并入决定节点，并清空模型节点体（其名下的「推理」折叠行保留，继续挂在思考节点下）。
  // 决定节点默认展开以便查看。复合键确保多轮循环里每轮的模型产出并入「紧随其后的那一轮决定」。
  function moveModelOutputToJudge(judgeRec) {
    var rec = state.lastModelKey ? state.modelRowsByKey[state.lastModelKey] : null;
    if (!rec) return;
    var src = rec.inline;
    var sb = src ? src.querySelector('.trace-body') : null;
    var out = (sb && sb.textContent) ? sb.textContent : '';
    if (!out) { state.lastModelKey = null; return; }
    injectModelOutputSub(judgeRec, out);
    if (sb) { sb.textContent = ''; sb.classList.add('collapsed'); }
    if (judgeRec.inline && !judgeRec.inline.__userToggled) setRowCollapsed(judgeRec.inline, false);
    state.lastModelKey = null;
  }

  function fmtJudge(judgeStr) {
    if (!judgeStr) return '';
    try {
      var j = JSON.parse(judgeStr);
      // 意图分流节点：判定通道承载的是分类标签，而非 pass/score。
      if (typeof j.intent === 'string') {
        return j.intent ? '识别意图：' + j.intent : '意图未识别（走默认走向）';
      }
      var s = '判定：' + (j.pass === true ? '通过' : '未通过');
      if (typeof j.score === 'number') s += ' · 分数 ' + j.score;
      if (Array.isArray(j.issues) && j.issues.length) s += ' · ' + j.issues.join('；');
      return s;
    } catch (e) { return ''; }
  }

  function fillBody(rowEl, d) {
    var b = rowEl.querySelector('.trace-body');
    if (!b) return;
    var parts = [];
    if (d.judge) { var jt = fmtJudge(d.judge); if (jt) parts.push(jt); }
    if (d.output) parts.push(d.output);
    if (!parts.length) {
      if (d.errorMsg) parts.push('原因：' + d.errorMsg);
      else if (d.nodeType === 'end') parts.push('已生成最终回复');
      else if (d.nodeType === 'branch') { /* 分支节点正文留空：命中详情单独一行展示 */ }
      else parts.push('（无文本产出）');
    }
    // 引擎标记本节点 node_run 落库失败：节点执行明细里该行可能缺失或停留在旧状态，需在此可见。
    if (d.persistError) parts.push('⚠ 节点明细落库失败，节点执行明细中本行可能缺失或过期');
    b.textContent = parts.join('\n\n');
  }

  function applyEdgeTaken(d) {
    var rs = ensureRun(d.runId);
    var key = null;
    for (var k in rs.rows) {
      if (!rs.rows.hasOwnProperty(k)) continue;
      if (k.indexOf(d.fromNodeId + '#') === 0) { key = k; break; }
    }
    if (key) {
      var rec = rs.rows[key];
      var rowEl = rec.inline;
      var det = rowEl ? rowEl.querySelector('.trace-branch-detail') : null;
      if (det) {
        var isIntent = d.fromNodeType === 'intent';
        det.style.display = '';
        det.innerHTML = (isIntent ? '意图路由：' : '已选分支：') + esc(d.label || (isIntent ? '意图' : '分支')) +
          (d.reason ? ' <span class="tb-reason">' + esc(d.reason) + '</span>' : '');
      }
    }
    rs.edges.push({ from: d.fromNodeId, to: d.toNodeId });
    highlightCanvas(rs);
  }

  function pushNodeRun(rs, d) {
    for (var i = 0; i < rs.nodeRuns.length; i++) {
      if (rs.nodeRuns[i].nodeId === d.nodeId && rs.nodeRuns[i].step === d.step) {
        rs.nodeRuns[i].status = d.status;
        return;
      }
    }
    rs.nodeRuns.push({ nodeId: d.nodeId, status: d.status });
  }

  function highlightCanvas(rs) {
    if (window._alCtx) {
      try { if (window._alCtx.highlightRunNodes) window._alCtx.highlightRunNodes({ nodeRuns: rs.nodeRuns }); } catch (e) {}
      try { if (window._alCtx.highlightRunEdges) window._alCtx.highlightRunEdges(rs.edges); } catch (e) {}
    }
  }

  // ── 对外事件（带 live 容器就绪前的缓冲）──
  function onNodeRun(d) {
    if (!d || !d.runId) return;
    state.sawTraceEvent = true;  // 粘性标记：本会话确有画布轨迹（含 start/end 等被跳过的节点）
    if (skipNode(d.nodeType)) return; // 规则 R1：[开始]/[结束] 节点不渲染
    // 轮次边界（权威口径：node_run 帧自带的 round）。引擎的 ROUND 帧要等 ModelStep 开头才下发，
    // 比本轮模型节点的 running 帧晚一个模型往返 —— 只等 round 帧的话，本轮模型节点的 running 行
    // 会画进上一块，它的 done 行又在新块里另起一行（同一次执行渲染两遍，且本轮推理落在上一块）。
    // 第 1 轮不切块：round 1 的节点与首个模型调用之前的节点（意图识别 round=0）同属初始块，
    // 与 roundSep 的口径一致（round<=1 不下分隔线）。
    var rnd = Number(d.round) || 0;
    if (rnd > state.seenRound) {
      state.seenRound = rnd;
      closeRoundBlock();
    } else if (!rnd && liveReady() && state.firstNodeName &&
      labelOf(d) === state.firstNodeName &&
      (d.nodeId + '#' + (d.step != null ? d.step : 0)) !== state.firstNodeKey) {
      // 兜底（帧不带 round 的老数据/老引擎）：「本轮首个节点名」重新出现 = 入口节点被重新执行。
      // 对意图路由画布不成立（入口只跑第 1 轮），所以它只能当兜底，不能当主判据。
      closeRoundBlock();
    }
    if (!liveReady()) { state.pending.push({ type: 'node', data: d }); return; }
    applyNodeRun(d);
  }

  // 本轮结束：与当前轨迹块解绑，后续事件先进 pending，等新的 live 消息（round 帧到达时由
  // roundSep → openRoundMessage → bindLive）建立后再落位。
  function closeRoundBlock() {
    finish();
    if (typeof state.onRoundBoundary === 'function') {
      try { state.onRoundBoundary(); } catch (e) {}
    }
  }
  function onEdgeTaken(d) {
    if (!d || !d.runId) return;
    if (!liveReady()) { state.pending.push({ type: 'edge', data: d }); return; }
    applyEdgeTaken(d);
  }

  function finish() {
    // 已解绑（新一轮边界检测先行 finish 过）：保留 pending 缓冲，等新 live 消息就绪后 flush。
    // 入口 node_run 先于 round 帧到达时，roundSep 会二次调用本方法 —— 不得把已缓冲的新一轮事件清掉。
    if (!state.liveWrap) return;
    // 本轮结束：清除「执行中」残留 → 各节点保持收缩（极简列表），由用户按节点名展开复查。
    clearRunning();
    // 与已结束的这一轮解绑：下一轮早到的 node_run 先缓冲，等新的 live 消息就绪（bindLive）再渲染，
    // 避免错画进上一条回复的轨迹里。已渲染的 DOM 原样保留（归档）。
    state.liveWrap = null;
    state.inlineEl = null;
    state.reasonEl = null;
    state.pending = [];
  }

  // 只解绑、**保留** pending 缓冲：聊天区被整块重建（renderHistory 的 innerHTML=''）后，
  // 旧 live 消息已脱离文档，但已缓冲的 node_run/edge_taken 仍是这一轮的有效数据。
  // 不能复用 finish()——它按「本轮正常结束」的语义把缓冲清空，那些事件就再没人渲染了
  // （表现为画布 run 期间一切正常，直到某次历史重建把实时轨迹整段抹掉）。返回是否真的解绑过。
  function invalidateLive() {
    if (!state.liveWrap) return false;
    state.liveWrap = null;
    state.inlineEl = null;
    state.reasonEl = null;
    return true;
  }

  function clear() {
    // 摘除当前 live 消息内的轨迹容器（历史消息内已归档的轨迹块由 renderHistory 重建时自然清除）
    if (state.inlineEl && state.inlineEl.parentNode) state.inlineEl.parentNode.removeChild(state.inlineEl);
    state.runs = {};
    state.liveWrap = null;
    state.inlineEl = null;
    state.reasonEl = null;
    state.pending = [];
    state.currentRunId = null;
    state.modelRowsByKey = {};
    state.pendingModelOutput = {};
    state.sawIntermediateModel = false;
    state.finalAnswerMode = false;
    state.lastModelKey = null;
    state.firstNodeName = null;
    state.firstNodeKey = null;
    state.seenRound = 1;  // 新任务：轮次单调标记复位，否则第二个任务的所有帧都被当成「不超过 seenRound」
    state.sawTraceEvent = false;
  }

  // ── 历史回看：把持久化的 trace JSON 渲染成只读折叠轨迹（与运行期实时轨迹同构）──
  // trace JSON 结构：{ runId, events:[ node_run | edge_taken ... ] }。node_run 落库字段含
  // nodeId/nodeType/taskDesc/status/output/judge/errorMsg/hasToolCalls；edge_taken 含
  // fromNodeId/toNodeId/label/reason（分支命中详情）。
  function buildReadonly(traceJSON) {
    var obj;
    try { obj = JSON.parse(traceJSON); } catch (e) { return null; }
    if (!obj || !Array.isArray(obj.events) || !obj.events.length) return null;
    var cont = document.createElement('div');
    cont.className = 'trace-inline';
    var byNode = {};
    var lastModelRow = null; // 最近模型节点行，供其产出并入紧随的「决定」节点
    function moveModelOutToJudge(judgeRow) {
      if (!lastModelRow) return;
      var b = lastModelRow.querySelector('.trace-body');
      var out = b ? b.textContent : '';
      if (!out) { lastModelRow = null; return; }
      injectModelOutputSub({ inline: judgeRow }, out);
      if (b) { b.textContent = ''; b.classList.add('collapsed'); }
      lastModelRow = null;
    }
    obj.events.forEach(function (ev) {
      if (!ev) return;
      if (ev.nodeId) {
        if (skipNode(ev.nodeType)) return; // 规则 R1：[开始]/[结束] 不渲染
        var row = buildRowEl();
        var nm = row.querySelector('.trace-node-name');
        if (nm) nm.textContent = labelOf(ev);
        if (ev.status === 'error') {
          var hd = row.querySelector('.trace-row-head');
          if (hd) hd.classList.add('trace-error');
        }
        if (DECISION_TYPES[ev.nodeType]) {
          // 决定类节点：先渲染判定结果，再把上一模型节点的产出并入（决定下方，置于最前）
          fillBody(row, ev);
          moveModelOutToJudge(row);
        } else if (ev.nodeType === 'model' && ev.hasToolCalls === false) {
          clearBody(row);            // 最终答复模型节点：产出已在气泡，节点体留空
        } else {
          fillBody(row, ev);
        }
        if (ev.nodeType === 'model') lastModelRow = row;
        cont.appendChild(row);
        byNode[ev.nodeId] = row;
      } else if (ev.fromNodeId) {
        // 条件分支命中：挂到源节点行的分支详情
        var src = byNode[ev.fromNodeId];
        if (src) {
          var det = src.querySelector('.trace-branch-detail');
          if (det) {
            det.style.display = '';
            det.innerHTML = '已选分支：' + esc(ev.label || '分支') +
              (ev.reason ? ' <span class="tb-reason">' + esc(ev.reason) + '</span>' : '');
          }
        }
      }
    });
    if (!cont.children.length) return null;
    return cont;
  }

  // ── 历史回看（chat_events 轨迹行）：把持久化的 trace_node / trace_output / trace_edge 行重建为
  // 只读折叠轨迹，与 buildReadonly 同构（节点名 + 执行中呼吸动效 + 节点下挂输出 + 条件分支命中）。
  //
  // 行字段（MessageRow.ToJSON，仅轨迹角色带值）：
  //   role      trace_node | trace_output | trace_edge
  //   name      节点名（trace_node）/ 标签（trace_edge 的 fromDesc，可能为空）
  //   guid      节点执行唯一标识 runId:nodeId:step（trace_node）；trace_output=guid+":out"；trace_edge=guid+":edge"
  //   parentId  输出/分支子行的归属节点 guid（用户要求「输出消息 parentId 执行该节点」）
  //   status    1 正在执行 / 0 执行完成（仅轨迹角色）
  //   content   输出/分支文本
  //
  // 重建规则：同一 guid 仅建一次节点行；trace_output 按 parentId 挂到所属节点正文；
  // trace_edge 按 parentId 挂到源节点分支详情；status=1 的节点行带「正在执行」呼吸动效。
  function buildFromRows(traceRows) {
    if (!traceRows || !traceRows.length) return null;
    var cont = document.createElement('div');
    cont.className = 'trace-inline';
    var byGuid = {}; // 节点 guid -> rowEl

    // 第一遍：建立节点行（保持轨迹行顺序，同一 guid 仅建一次）。
    // runningGuids 收集所有「正在执行」(status=1) 的节点 guid——任意时刻至多一个节点在执行，
    // 刷新/崩渍残留可能让历史轮次节点也带 status=1；呼吸动效只给最后一个（当前真正执行的节点）。
    var runningGuids = [];
    for (var i = 0; i < traceRows.length; i++) {
      var t = traceRows[i];
      if (!t || t.role !== 'trace_node') continue;
      if (isEndRowName(t.name)) continue; // 结束节点不渲染（其输出/分支子行随之无归属，一并跳过）
      var guid = t.guid;
      if (!guid || byGuid[guid]) continue;
      var row = buildRowEl();
      var nm = row.querySelector('.trace-node-name');
      if (nm) {
        nm.textContent = t.name || '节点';
        // status=1 表示「正在执行」—— 仅记录，待第一遍结束后只给最后一个正在执行的节点加呼吸动效。
        if (t.status === 1) runningGuids.push(guid);
      }
      // 模型节点的思维链（reasoning 事件增量累积落库）：重建为「推理」折叠行（.tool-inline，
      // 与 app.js 正文推理行同构：📄 推理 摘要 + 点击展开全文），挂到节点名下的 .trace-nest，
      // 与运行期把推理行移入思考节点名下同构；默认随节点收缩隐藏，展开可见。
      // 仅 trace_node 行可能带 reasoning（后端只对模型节点写），故按 reasoning 是否存在判定即可。
      if (t.reasoning) {
        var nest = row.querySelector('.trace-nest');
        if (nest) nest.appendChild(buildReasoningInline(t.reasoning));
      }
      cont.appendChild(row);
      byGuid[guid] = row;
    }
    // 呼吸动效只落在「最后一个正在执行的节点」上：对应刷新/重连后唯一真正在跑的那一个；
    // 之前轮次因 done 事件丢失而残留 status=1 的节点不再高亮，与实时渲染口径一致（只有当前节点呼吸）。
    for (var ri = 0; ri < runningGuids.length; ri++) {
      var rrow = byGuid[runningGuids[ri]];
      if (!rrow) continue;
      var rnm = rrow.querySelector('.trace-node-name');
      if (rnm) rnm.classList.toggle('rf-trace-running', ri === runningGuids.length - 1);
    }

    // 第二遍：输出子行 / 分支子行按 parentId 挂到对应节点
    for (var j = 0; j < traceRows.length; j++) {
      var r2 = traceRows[j];
      if (!r2 || !r2.parentId) continue;
      var parentRow = byGuid[r2.parentId];
      if (!parentRow) continue;
      if (r2.role === 'trace_output') {
        var items = parseToolEnvelope(r2.content);
        if (items) {
          // tools 节点的结构化产出：tool 段重建为与实时同构的折叠卡（挂 .trace-nest，
          // 实时 toolStart 的落点），text 段并入节点正文。旧纯文本口径见 else 分支。
          var nest2 = parentRow.querySelector('.trace-nest');
          var body2 = parentRow.querySelector('.trace-body');
          for (var ii = 0; ii < items.length; ii++) {
            var it = items[ii] || {};
            if (it.kind === 'tool') {
              var node = null;
              if (typeof window.__buildToolCallInline === 'function') {
                try { node = window.__buildToolCallInline(it); } catch (e) { node = null; }
              }
              if (node && nest2) nest2.appendChild(node);
              else appendBodyText(body2, toolSegText(it));
            } else {
              appendBodyText(body2, it.text);
            }
          }
          continue;
        }
        var b = parentRow.querySelector('.trace-body');
        if (b) appendBodyText(b, r2.content || '');
      } else if (r2.role === 'trace_edge') {
        var det = parentRow.querySelector('.trace-branch-detail');
        if (det) {
          det.style.display = '';
          det.textContent = r2.content || ''; // 后端已预置「已选分支：label reason」，此处纯文本展示
        }
      }
    }

    if (!cont.children.length) return null;
    return cont;
  }

  window.Trace = {
    onNodeRun: onNodeRun, onEdgeTaken: onEdgeTaken,
    finish: finish, clear: clear, bindLive: bindLive, invalidateLive: invalidateLive,
    setRoundBoundary: function (fn) { state.onRoundBoundary = fn; },
    hasTraceActivity: function () { return state.sawTraceEvent; },
    hasPending: function () { return state.pending.length > 0; },
    appendModelOutput: appendModelOutput, isFinalAnswerMode: function () { return state.finalAnswerMode; },
    currentToolNest: currentToolNest,
    buildReadonly: buildReadonly, buildFromRows: buildFromRows, _state: state
  };
})();
