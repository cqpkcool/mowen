  function onEventFrame(data) {
    var ev = data.event || '';
    if (ev === 'tool_start') { toolStart(data); return; }
    if (ev === 'tool_end') { toolEnd(data); return; }
    // 执行轨迹（Reflection Graph Trace）：节点进入/结束 + 条件分支命中。
    // 节点执行明细 modal 不自动刷新，轨迹事件只驱动左侧执行轨迹。
    if (ev === 'node_run') {
      if (window.Trace) {
        // 挂载点曾被历史重建抹掉（S._liveMountLost）：本轮接下来可能只剩纯工具节点，既没有
        // round 也没有 delta 帧，缓冲就永远没人 flush。node_run 是这条链上唯一还在来的帧，
        // 由它补一次重挂。正常运行期首节点不触发此分支（那时标记为假），不会打乱按轮对齐。
        if (S._liveMountLost && !S.live) openRoundMessage();
        Trace.onNodeRun(data);
      }
      return;
    }
    if (ev === 'edge_taken') { if (window.Trace) Trace.onEdgeTaken(data); return; }
    if (ev === 'round') { roundSep(data); return; }
    if (ev === 'error') { appendError(data.message || data.text || '对话出错'); return; }
    if (ev === 'notice') { appendNotice(data, data.text || '', data.detail || ''); return; }
    // 护栏检测通知：文本空转 / 工具停滞 —— 渲染为带样式的系统告警气泡（不再只写后端日志）
    if (ev === 'text_loop_warning') { appendGuard('warn', data.message || '文本空转预警'); return; }
    if (ev === 'text_loop_abort') { appendGuard('abort', data.message || '文本空转已终止'); return; }
    if (ev === 'stagnation_warning') { appendGuard('warn', data.message || '工具停滞预警'); return; }
    if (ev === 'stagnation_abort') { appendGuard('abort', data.message || '工具停滞已终止'); return; }
    if (ev === 'stagnation_paused') { appendGuard('paused', data.message || '工具已暂停'); return; }
    // user_msg 帧：服务端在「开始处理某任务」时下发的提交信息（需求 8.6）。
    //   source=user（我发的）：点击发送时已本地渲染过，这里按去重规则跳过，避免重复气泡。
    if (ev === 'user_msg') { onUserMsgFrame(data); return; }
    // tool_delta 等暂不渲染
    //    // trace_ready 事件不再发出（一级调用追踪面板已删除）。
    // round_ready：节点执行明细 modal 改为纯手动刷新，这里只消费事件不拉取。
    if (ev === 'round_ready') { return; }
  }

  /** 当前 DOM 中是否已存在与给定文本相同的用户气泡（用于去重，避免重复渲染）。 */
  function domHasUserBubble(text) {
    if (!text) return false;
    var bubbles = document.querySelectorAll('#chatBody .tmsg.user .bubble');
    for (var i = 0; i < bubbles.length; i++) {
      if ((bubbles[i].textContent || '').indexOf(text) >= 0) return true;
    }
    return false;
  }

  /** 当前 DOM 中是否已存在带指定 taskId 的「我发的」用户气泡（taskId 级去重兜底）。 */
  function domHasUserBubbleByTaskId(taskId) {
    if (!taskId) return false;
    var nodes = document.querySelectorAll('#chatBody .tmsg.user[data-task-id]');
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].getAttribute('data-task-id') === taskId) return true;
    }
    return false;
  }

  /**
   * 本地暂存的提交与服务端下发的 user_msg 帧是否为「同一条」。
   * 必须比对内容而不是比对 sessionId：同一会话里可以同时有好几条用户话 ——
   * 「本轮乐观提交的原文」还挂在 S._pendingSubmit 上时，插话帧带着**同一个 sessionId** 到达，
   * 按 sessionId 粗判会把插话气泡当成重复而永久漏渲染。
   */
  function samePendingSubmit(p, m) {
    if (!p || !m) return false;
    if (normalizeContent(p.content || '') !== normalizeContent(m.content || '')) return false;
    if (((p.images && p.images.length) || 0) !== ((m.images && m.images.length) || 0)) return false;
    if (((p.attachments && p.attachments.length) || 0) !== ((m.attachments && m.attachments.length) || 0)) return false;
    return true;
  }

  /**
   * 渲染一条「用户」气泡（不含本地暂存逻辑）。
   * isLocal=true 表示本地点击发送（需写入 S._pendingSubmit 供续连恢复）；
   * isLocal=false 表示来自服务端 user_msg 帧（续连/系统代发的自规划任务），仅渲染、不污染暂存态。
   */
  function renderUserBubble(m, isLocal) {
    var content = normalizeContent(m.content || '');
    if (!content && !(m.images && m.images.length) && !(m.attachments && m.attachments.length)) return;
    var wrap = renderMessage({
      role: 'user',
      content: m.content || '',
      images: m.images || [],
      attachments: m.attachments || [],
      createdAt: m.createdAt || Date.now(),
      kind: 'submit'
    });
    wrap.classList.add('msg-submit');
    wrap.setAttribute('data-kind', 'submit');
    if (m.taskId) wrap.setAttribute('data-task-id', m.taskId);
    $('#chatBody').appendChild(wrap);
    S.live = null;   // 用户消息自成一笔，不并入助手 live 气泡
    if (isLocal) {
      S._pendingSubmit = {
        content: m.content, images: m.images, attachments: m.attachments,
        createdAt: m.createdAt, sessionId: S.sessionId
      };
    }
    ChatScroll.scroll();
  }

  /**
   * 处理服务端下发的 user_msg 帧（需求 8.6）。
   * 我发的消息在点击发送时已本地渲染，此处按去重规则跳过重复气泡。
   */
  function onUserMsgFrame(data) {
    var m = data && data.message ? data.message : null;
    if (!m) return;
    var content = normalizeContent(m.content || '');

    // 我发的消息：本地点击发送（send 路径）通常已渲染。
    // 若 S._pendingSubmit 存在说明本地刚发过，由 renderHistory/maybeRestorePendingSubmit 接管，
    // 本帧不再渲染（避免与历史重建/恢复路径产生重复气泡）。
    // 以下按优先级去重，避免重复气泡：
    // 0) 本地乐观渲染暂存（S._pendingSubmit）——必须与本帧内容一致才算命中：
    //    插话帧带着同一 sessionId 在流式中到达，而暂存里还是本轮最初的原文，按会话粗判会把插话漏掉；
    // 1) taskId 级：history 重建或已渲染气泡已带 data-task-id（覆盖图片/附件等 content 为空场景）；
    // 2) 文本兜底：content 子串匹配（taskId 缺失时的最后防线）。
    if (S._pendingSubmit && S._pendingSubmit.sessionId === S.sessionId &&
        samePendingSubmit(S._pendingSubmit, m)) return;
    if (m.taskId && domHasUserBubbleByTaskId(m.taskId)) return;
    if (content && domHasUserBubble(content)) return;
    renderUserBubble(m, false);
  }

  function toolStart(d) {
    var body = $('#chatBody');
    var name = d.name || 'tool';
    var argsStr = d.args ? (typeof d.args === 'string' ? d.args : JSON.stringify(d.args)) : '';
    // todo_write 帧顺带驱动本轮的步骤芯片：清单是整表提交，直接以最新一张为准。
    if (name === 'todo_write') refreshLiveSteps(todosFromToolArgs(argsStr));

    // agent loop 实时轨迹：把工具结果折叠到「执行工具」节点名下，不再作为独立卡片平铺。
    var nest = window.Trace && window.Trace.currentToolNest ? window.Trace.currentToolNest() : null;
    var key = d.id || name;
    // 画布任务但轨迹容器未就绪（首个 live 创建前 / 轮次边界 finish 之后 / 重连重放窗口）：
    // 此时 nest 必为 null，直接落 body 会孤儿化 —— 与 node_run 同策略先缓冲，bindLive 时按序 flush。
    // 判据用「本会话已出现过轨迹事件」(hasTraceActivity)：非画布任务永远不会有 node_run，保持 body 平铺回退。
    if (!nest && window.Trace && window.Trace.hasTraceActivity && window.Trace.hasTraceActivity()) {
      pendingToolFrames.push({ kind: 'tool_start', d: d });
      if (pendingToolFrames.length > 100) pendingToolFrames.shift();  // 有界防泄漏
      if (S.live) S.live = null;   // 与正常路径一致：工具执行后模型继续输出时另起新气泡
      return;
    }
    // 折叠卡三形态（执行中 / 完成 / 失败）的唯一出处是 buildToolCallCard/buildToolCallInline，
    // 刷新侧 buildFromRows 从 _tv 信封重建走的也是同一对函数——两边不再各拼一遍 DOM。
    var startT = { name: name, args: argsStr, running: true };
    var inline = buildToolCallInline(startT);
    var card = inline.querySelector('.toolcard');
    if (nest) {
      // 极简模式：工具调用默认收起，只显示一行摘要；点击行可展开查看参数/结果卡
      nest.appendChild(inline);
      pendingToolCards[key] = { card: card, inline: inline, inTrace: true, name: name, args: argsStr };
    } else {
      body.appendChild(card);
      pendingToolCards[key] = { card: card, inTrace: false, name: name, args: argsStr };
    }
    // 工具执行后模型还会继续输出：结束当前气泡，后续 delta 建新气泡
    if (S.live) S.live = null;
    ChatScroll.scroll();  // 工具开始：智能滚动
  }

  function toolEnd(d) {
    // 一次工具收尾，盘上多半已经变了：让 dock 那一列树自己追平（07a 的 scheduleFileTreeRefresh，
    // 那里带 800ms 合并与「这一节收着就不刷」两道闸）。
    // 刻意**不按工具名过滤**：前端再抄一份 Go 那份 isArtifactTool 名单就是第二套口径，加工具时
    // 两边静默漂移；而 run_terminal_cmd 这类「名字看不出有没有写盘」的工具本来也不在那张表里，
    // 它恰恰是最常见的一条写盘路（echo/重定向、脚本自己落盘）。
    // 只跳过明确失败的收尾：那次调用没走完，盘上落到哪一步说不清，这一趟刷新是白花的钱。
    if (d.ok !== false) scheduleFileTreeRefresh();
    var key = d.id || d.name;
    // 对应的 tool_start 还在缓冲队列里（未 flush、无卡片）：把 end 一并入队，flush 时按序配对。
    for (var qi = 0; qi < pendingToolFrames.length; qi++) {
      if (pendingToolFrames[qi].kind === 'tool_start' &&
          ((pendingToolFrames[qi].d.id || pendingToolFrames[qi].d.name || 'tool') === key)) {
        pendingToolFrames.push({ kind: 'tool_end', d: d });
        return;
      }
    }
    var pt = pendingToolCards[key] || null;
    var out = d.result !== undefined ? d.result : d.output;
    if (pt && pt.inTrace && pt.inline) {
      // 轨迹折叠路径：整行按 buildToolCallInline 重建并原地替换——实时终态 DOM 与刷新侧
      // 从 _tv 信封重建的是同一次函数调用的产物（摘要换结果预览、工具完成自动收起都内含）。
      var fname = d.name || pt.name || 'tool';
      var fresh = buildToolCallInline({ name: fname, args: pt.args || '', ok: d.ok, ms: d.ms, output: out || '' });
      if (pt.inline.parentNode) pt.inline.parentNode.replaceChild(fresh, pt.inline);
      delete pendingToolCards[key];
      ChatScroll.scroll();  // 工具结束：智能滚动
      return;
    }
    var card = pt ? pt.card : null;
    // 兜底：映射未命中（如历史卡片/非 trace 场景）时按 DOM 倒序匹配同名「执行中…」卡片
    if (!card) {
      var cards = $('#chatBody').querySelectorAll('.toolcard');
      for (var i = cards.length - 1; i >= 0; i--) {
        var nm = cards[i].querySelector('.tname');
        if (nm && nm.textContent === (d.name || '') && cards[i].querySelector('.tstate').textContent === '执行中…') { card = cards[i]; break; }
      }
    }
    if (!card) return;
    delete pendingToolCards[key];
    // 平铺回退路径（无轨迹的纯聊天）：保持原地更新——这条形态没有历史侧重建对应物，形态不变。
    card.className = 'toolcard ' + (d.ok === false ? 'fail' : 'ok');
    card.querySelector('.tstate').textContent = (d.ok === false ? '失败' : '完成') + (d.ms ? ' · ' + d.ms + 'ms' : '');
    card.appendChild(pre(null, out || ''));
    ChatScroll.scroll();  // 工具结束：智能滚动
  }

  // flushPendingToolFrames 把缓冲的工具帧按序重放：bindLive 已 flush 轨迹节点事件，
  // 此时 currentToolNest 必能命中「执行工具」节点（running 优先，否则回退最近一次创建的），
  // 工具卡随之挂进节点名下的 .trace-nest，与实时路径同构。任务终止仍未 flush 的帧直接丢弃
  // （工具结果已由 trace_recorder 落库为节点 trace_output，节点展开可见，无需补卡）。
  function flushPendingToolFrames() {
    if (!pendingToolFrames.length) return;
    var q = pendingToolFrames;
    pendingToolFrames = [];
    for (var i = 0; i < q.length; i++) {
      try {
        if (q[i].kind === 'tool_start') toolStart(q[i].d);
        else toolEnd(q[i].d);
      } catch (e) { log('warn', 'render', 'flushPendingToolFrames 异常', e); }
    }
    ChatScroll.scroll();
  }

  // 判断 trace modal 是否处于打开状态且有查询条件
  function _rtSessionId() {
    return $('#traceModal') && !$('#traceModal').hidden ? (S._rtSessionId || '') : '';
  }

  // 手动刷新节点执行明细：先记录当前折叠态，拉取后原样恢复（刷新不再冲掉手动折叠）。
  function manualTraceRefresh() {
    if (!_rtSessionId()) return;
    S._rtOpenState = collectRtOpenState();
    loadRoundTraces(S._rtSessionId, S._rtTraceId, S._rtTaskId);
  }

  // 收集当前弹窗的展开态：顶层节点（data-nrid）+ 各级 section（节点 key + 标题）。
  function collectRtOpenState() {
    var open = { nodes: {}, secs: {} };
    var list = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
    for (var i = 0; i < list.length; i++) {
      var n = list[i];
      var key = n.getAttribute('data-nrid');
      if (!key) continue;
      var b = n.querySelector('.rt-node-tree-body');
      var nodeOpen = b && b.style.display !== 'none';
      if (nodeOpen) open.nodes[key] = true;
      var secs = n.querySelectorAll('.rt-node-section');
      for (var si = 0; si < secs.length; si++) {
        var st = secs[si].querySelector('.rt-node-section-title');
        var sbody = secs[si].querySelector('.rt-node-section-body');
        if (st && sbody && sbody.style.display !== 'none') open.secs[key + '|' + st.textContent] = true;
        var subs = secs[si].querySelectorAll('.rt-node-subsection');
        for (var ui = 0; ui < subs.length; ui++) {
          var ut = subs[ui].querySelector('.rt-node-subsection-title');
          var ubody = subs[ui].querySelector('.rt-node-subsection-body');
          if (ut && ubody && ubody.style.display !== 'none' && st) {
            open.secs[key + '|' + st.textContent + '|' + ut.textContent] = true;
          }
        }
      }
    }
    return open;
  }

  // 恢复折叠态（manualTraceRefresh 拉取后调用；无记录时走默认首节点展开）。
  function restoreRtOpenState(open) {
    if (!open) return false;
    var list = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
    for (var i = 0; i < list.length; i++) {
      var n = list[i];
      var key = n.getAttribute('data-nrid');
      if (!key) continue;
      var b = n.querySelector('.rt-node-tree-body');
      var arrow = n.querySelector('.rt-node-tree-arrow');
      var show = !!open.nodes[key];
      if (b) b.style.display = show ? '' : 'none';
      if (arrow) arrow.textContent = show ? '▼' : '▶';
      var secs = n.querySelectorAll('.rt-node-section');
      for (var si = 0; si < secs.length; si++) {
        var st = secs[si].querySelector('.rt-node-section-title');
        var sbody = secs[si].querySelector('.rt-node-section-body');
        var sarrow = secs[si].querySelector('.rt-node-section-arrow');
        var sshow = !!(st && open.secs[key + '|' + st.textContent]);
        if (sbody) sbody.style.display = sshow ? 'block' : 'none';
        if (sarrow) sarrow.textContent = sshow ? '▼' : '▶';
        var subs = secs[si].querySelectorAll('.rt-node-subsection');
        for (var ui = 0; ui < subs.length; ui++) {
          var ut = subs[ui].querySelector('.rt-node-subsection-title');
          var ubody = subs[ui].querySelector('.rt-node-subsection-body');
          var uarrow = subs[ui].querySelector('.rt-node-subsection-arrow');
          var ushow = !!(ut && st && open.secs[key + '|' + st.textContent + '|' + ut.textContent]);
          if (ubody) ubody.style.display = ushow ? 'block' : 'none';
          if (uarrow) uarrow.textContent = ushow ? '▼' : '▶';
        }
      }
    }
    return true;
  }

  // 打开「节点执行明细」modal。
  // 唯一公开入口：顶部工具栏按钮（sessionId 视角）+ 任务列表每行的「明细」按钮（taskId 视角）。
  // 行为：
  //   1) 把当前会话写入 S._rtSessionId（_rtSessionId() 自动拿 modal active 状态判断是否触发 round 自动刷新）
  //   2) 标题写当前 sessionId 末段（任务视角追加任务文本预览）
  //   3) 立即调 loadRoundTraces(sessionId, '', taskId) 拉一遍当前快照
  //   4) 显示 modal（active 类）
  function openTraceModal(taskId, taskLabel) {
    if (!S.worker) { toast('请先选择 worker', 'warn'); return; }
    if (!S.sessionId) { toast('当前会话为空', 'warn'); return; }
    var sessionId = S.sessionId;
    var shortId = sessionId.length > 14 ? sessionId.slice(0, 14) + '…' : sessionId;
    $('#traceTitle').textContent = '节点执行明细 · ' + shortId +
      (taskId && taskLabel ? ' · ' + taskLabel : '');
    S._rtSessionId = sessionId;
    S._rtTraceId = '';
    S._rtTaskId = taskId || '';
    $('#traceModal').hidden = false;
    loadRoundTraces(sessionId, '', S._rtTaskId);
  }

  function roundSep(d) {
    var round = d && d.round ? Number(d.round) : 0;
    // 第 1 轮不画分隔线，但同样要立即开本轮消息（见下方 openRoundMessage 根因说明）。
    if (!round || round <= 1) {
      if (round === 1) openRoundMessage();
      return;
    }
    // 与上一轮的执行轨迹解绑：DONE 帧被后端 hold 到任务最终才下发，round 事件到来时
    // Trace 仍指向旧 live wrap；若不 finish，后续 node_run 会错画进上一轮轨迹。
    // 注意：引擎对入口节点的 node_run 先于本 round 帧下发，且该帧自带 round —— Trace 的
    // 「新一轮边界检测」（帧的 round 超过当前块轮号）已先行 finish 解绑，此处 finish 幂等
    // （已解绑则保留缓冲），仅作为 round 帧先到的兜底。
    if (window.Trace && window.Trace.finish) Trace.finish();
    S.live = null;
    openRoundMessage();
    // 分隔线必须紧贴本轮消息**之前**：openRoundMessage 可能复用「先于 round 帧被文本帧创建」
    // 的本轮消息（重连重放/乱序窗口），若把分隔线 append 到容器尾，它会落到本轮消息之后——
    // 视觉上分隔线错位一轮（「第 2 轮」出现在第 2 轮消息后面）。故插到本轮消息元素之前。
    var body = $('#chatBody');
    var sep = el('div', 'round-sep');
    sep.appendChild(el('span', null, '第 ' + round + ' / ' + (d.max || '?') + ' 轮'));
    var liveEl = S.live && S.live.wrap && S.live.wrap.parentNode === body ? S.live.wrap : null;
    if (liveEl) body.insertBefore(sep, liveEl);
    else body.appendChild(sep);
    ChatScroll.scroll();  // 轮次分隔：智能滚动
    // 节点执行明细 modal 不自动刷新（手动 ⟳ 按钮负责）。
  }

  // openRoundMessage：轮次边界处立即创建本轮助手 live 消息，并把 Trace 缓冲的本轮 node_run
  // 事件落位到新消息的轨迹里（bindLive flush + flushPendingToolFrames）。
  //
  // 根因（2026-09-16）：live 消息原本要等首条 reasoning/delta 才创建（newLive 由文本帧驱动），
  // 而画布循环（模型思考→是否调用工具→执行工具→模型思考）里很多模型轮「纯工具调用、零文本输出」，
  // 等不到任何文本帧 —— 下一轮的 node_run 便在 Trace pending 里持续堆积，最终随未来某条文本帧
  // 一起 flush 进同一条消息。表现为：
  //   1) 上一轮消息的「执行工具」后面多出一条带呼吸动效的「模型思考」（实为下一轮的 running 节点）；
  //   2) 一条消息里连续出现两个「模型思考」（本轮 done 行 + 下一轮 running 行）；
  //   3) 呼吸动效落在「上一轮消息」的行上，最新消息的行反而不呼吸。
  // ROUND 帧每轮模型执行都会下发（loop_session.ModelStep 开头），是权威轮次边界：在此立即
  // ensureLive()，每轮轨迹严格落进各自的消息，与刷新后的按轮渲染（traceRounds）口径一致。
  function openRoundMessage() {
    if (!S.busy) return;  // 仅生成中的任务开新消息；DONE 后的迟到 round 帧不再造空消息
    // 非画布任务（全程无轨迹事件）不开：保持纯文本聊天的旧行为
    if (!(window.Trace && Trace.hasTraceActivity && Trace.hasTraceActivity())) return;
    ensureLive();
  }

  // buildRoundSep 刷新/历史回看用的「第 N / M 轮」分隔元素（与运行期 roundSep 同构，但返回 DOM 供离屏 fragment 使用）。
  function buildRoundSep(round, total) {
    var sep = el('div', 'round-sep');
    sep.appendChild(el('span', null, '第 ' + (round || '?') + ' / ' + (total || '?') + ' 轮'));
    return sep;
  }

  // 系统提示气泡。data 为原始 notice 帧：noticeId 用于重连重放去重，keepLive 用于保住正在流式输出的 live 气泡落点。
  function appendNotice(data, text, detail) {
    var nd = data || {};
    // 去重：后端给排队提示打了 noticeId（queued:<taskId>）。同一帧在 SSE 断线重连时会被重放，
    // 无去重则消息流里会堆出多条一模一样的提示气泡。
    var nid = nd.noticeId || '';
    if (nid && document.querySelector('#chatBody > [data-notice-id="' + nid + '"]')) return;
    var wrap = el('div', 'tmsg notice');
    if (nid) wrap.setAttribute('data-notice-id', nid);
    var b = el('div', 'bubble');
    if (detail) {
      // 紧凑行内可展开（tool-inline-row 风格）：左侧警告图标 + 摘要文本 + 右侧 > 箭头
      var detailPanel = el('div', 'tool-panel notice-panel');
      detailPanel.appendChild(el('pre', 'notice-detail', esc(detail)));
      var inlineNotice = buildCollapsibleInline(text, detailPanel, 'notice');
      // 替换默认图标为警告图标
      var nIconEl = inlineNotice.querySelector('.tool-icon');
      if (nIconEl) nIconEl.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>';
      b.appendChild(inlineNotice);
    } else {
      b.textContent = text;
    }
    wrap.appendChild(b);
    $('#chatBody').appendChild(wrap);
    // keepLive：提示帧只是旁路确认，不是流的分隔点。无条件清空 S.live 会让下一条 delta 经
    // ensureLive() 新建气泡——表现为「一条回复被这条提示劈成两半」。
    if (!nd.keepLive) S.live = null;
    ChatScroll.scroll();  // 系统提示：智能滚动
  }

  // 护栏检测通知：文本空转 / 工具停滞的预警、终止、暂停，渲染为独立样式气泡。
  // kind ∈ {warn, abort, paused}，对应 style.css 中 .tmsg.guard.* 三档配色。
  function appendGuard(kind, text) {
    var wrap = el('div', 'tmsg guard ' + kind);
    var b = el('div', 'bubble', text);
    wrap.appendChild(b);
    $('#chatBody').appendChild(wrap);
    S.live = null;
    ChatScroll.scroll();  // 护栏告警：智能滚动
  }

  function appendError(text) {
    var wrap = el('div', 'tmsg error');
    wrap.appendChild(el('div', 'who', '错误'));
    var b = el('div', 'bubble');
    // 错误文本可点击展开（长错误信息折叠显示，点击后展示完整内容）
    var summary = text || '未知错误';
    var isLong = summary.length > 80;
    if (isLong) {
      var detailPanel = el('div', 'error-detail-panel');
      detailPanel.appendChild(el('pre', 'error-detail', esc(summary)));
      var inlineErr = buildCollapsibleInline(summary.slice(0, 80) + '…', detailPanel, 'error');
      b.appendChild(inlineErr);
    } else {
      // 短错误也支持点击复制完整信息
      b.innerHTML = '<span class="error-msg" title="' + esc(summary.replace(/"/g, '&quot;')) + '">' + esc(summary) + '</span>';
      b.style.cursor = 'pointer';
      b.addEventListener('click', function () {
        // 点击展开完整错误详情
        if (b.querySelector('.error-detail')) return; // 已展开
        var detail = el('div', 'error-detail');
        detail.textContent = summary;
        b.appendChild(detail);
      });
    }
    wrap.appendChild(b);
    $('#chatBody').appendChild(wrap);
    S.live = null;
    ChatScroll.scroll();  // 错误提示：智能滚动
  }

  function finishLive(d) {
    // 尾帧竞态收口（D5）：最后一个 delta 排的 md 慢路径 rAF 若晚于 done 帧到达，
    // 回调守卫（S.live !== lv）会跳过渲染，气泡残留原始 markdown 文本；而「history 安全网
    // 拒绝覆盖」路径不会再经 renderHistory 重画，分叉就永久留在屏上。收口前先同步补渲染一次。
    if (S.live && S.live.text && S.live.bubble) {
      var lvd = S.live;
      lvd._mdQueued = false;
      if (hasMd(lvd.text)) lvd.bubble.innerHTML = md(lvd.text);
      else lvd.bubble.textContent = lvd.text;
    }
    if (d && d.sessionId) {
      S.sessionId = d.sessionId;
      localStorage.setItem(LS_SESSION, d.sessionId);
    }
    // 以服务端这一页历史为准重建窗口，保证刷新前后一致。
    // 帧里带的是尾页信封（不是整段）：一轮收尾若整块重画，会把用户上翻前插进来的更旧行一起抹掉，
    // 也白白重画一遍几十行。renderHistory 只替换窗口，窗口以上不动。
    // 判据见 historyPageUsable：会话归属对不上（DONE 按错误/过期 sessionId 取数）
    // 或这页比屏上更旧（乱序帧）都拒绝重建，保留当前 DOM（流式气泡已是正确结果）。
    var hp = d && d.history;
    if (hp && hp.items && hp.items.length) {
      if (historyPageUsable(hp)) {
        renderHistory(hp.items, hp);
      }
    }
    // 本轮结束：实时清单作废（收据芯片由上面的历史重建按 stampTurnSteps 盖出来；
    // 走「这一页不可用所以跳过重建」那条兜底路时本轮不留收据，刷新即恢复）。
    // 输入框上方的进度条随 setBusy(false) 收掉，不在这里结算。
    liveStepsTodos = null;
    // 运行失败：把错误明确渲染到聊天区。DONE 帧的 renderHistory 会把 onError 已加的错误气泡冲掉，
    // 这里在重渲染之后重建一次，确保用户一定看得到报错原因。
    if (d && d.success === false && d.error) {
      var errMsg = d.error;
      // 去重：移除可能被 onError 已添加的同类气泡，避免重复
      var prevErr = document.querySelectorAll('#chatBody > .tmsg.error');
      for (var i = 0; i < prevErr.length; i++) prevErr[i].remove();
      appendError(errMsg);
    }
    if (d && d.success === false) toast('对话未成功：' + (d.error || d.exitCondition || '未知原因'), 'err');
    else if (d && d.exitCondition && d.exitCondition !== 'stop') toast('结束原因：' + d.exitCondition);
    // 本轮收尾：把尚未到点的滚动合并窗口立刻结算掉。renderHistory 那条路径自己会滚到底，
    // 但「history 不覆盖 DOM 所以跳过重渲染」的兜底路径不会 —— 不 flush 就会留下一个
    // 最多 MERGE_MS 的滞后位置（新内容在视口外）。
    ChatScroll.flushScroll();
    S.live = null;
    pendingToolCards = {};
    if (S.worker) loadCtxUsage();  // 一轮结束，刷新上下文用量实时进度条
    // busy 态由 dispatch('done'/'error') 按 pending 计数统一解除；此处不再无条件复位
    if (!document.querySelector('.dock-acc-section[data-acc="pending"]').classList.contains('collapsed')) {
      loadPending().catch(fail);
      loadSessionTasks().catch(fail);
    }
  }

  function stopChat() {
    if (!S.worker) return;
    // 立即同步停掉「当前会话」：一次点击即生效，不依赖后端枚举返回——
    // 此前先做 GET /running-tasks 再决定，导致几百 ms 延迟 + 多任务弹窗，
    // 用户体感「点了没反应」而重复点击（点两次才停）。
    // 前端 tail 立即断开 + busy 立即解除，体感即时停止；后端 cancel 异步完成。
    doStopSession(S.sessionId, true);
    // 后台枚举该 worker 下是否还有其他 running 任务；仅当存在「其他会话」时才弹窗让用户选择是否一并停止。
    api('GET', API + '/' + S.worker.id + '/running-tasks').then(function (list) {
      list = list || [];
      var others = list.filter(function (p) { return (p.sessionId || '') !== S.sessionId; });
      if (others.length) openStopTasksModal(others);
    }).catch(function () {});
  }

  /** 停止某个会话的后台任务并清空其排队；若为当前会话则前端立即解除 busy。silent=true 时不单独吐司。 */
  function doStopSession(sid, silent) {
    if (!S.worker) return;
    S.pending = 0;
    _stopRequested = true;   // 标记「已请求停止」：禁止自动重连拉回 busy 态（防停止后重连复活）
    _streamDropCount = MAX_STREAM_RETRIES; // 达到上限，阻止后续自动重连
    abortTail();             // 断开当前 tail：防止看门狗/重连在停止生效前重新连上 SSE 并收到 reset 帧恢复 busy
    if (sid === S.sessionId) {
      setBusy(false);
      // 启动停止冷却期：状态流可能因轮询延迟仍推送 busy:true，避免按钮被旧快照拉回停止态，
      // 导致用户感觉「点了停止没反应、需要再点一次」。
      _lastStopTs = Date.now();
    }
    api('POST', API + '/' + S.worker.id + '/stop-task', { sessionId: sid || '' })
      .then(function () { if (!silent) toast('已请求停止'); })
      .catch(fail);
  }

  /** 多选弹窗：列出所有正在运行的后台任务，用户勾选后逐个停止。 */
  function openStopTasksModal(list) {
    var overlay = document.createElement('div');
    overlay.className = 'modal';
    overlay.id = 'stopTasksModal';
    var box = document.createElement('div');
    box.className = 'modal-box';
    box.style.width = '460px';

    var head = el('div', 'modal-head');
    head.appendChild(document.createTextNode('选择要停止的任务'));
    var closeBtn = document.createElement('button');
    closeBtn.className = 'x';
    closeBtn.textContent = '×';
    closeBtn.addEventListener('click', function () { overlay.remove(); });
    head.appendChild(closeBtn);

    var body = el('div', 'modal-body');
    body.style.padding = '10px 14px';
    body.style.maxHeight = '60vh';
    body.style.overflowY = 'auto';

    var cbs = [];
    list.forEach(function (p) {
      var row = el('label', 'stop-task-row');
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.checked = true;
      cb.value = p.sessionId || '';
      var text = p.userText || '（空消息）';
      var preview = text.length > 50 ? text.slice(0, 50) + '…' : text;
      var meta = (p.sessionId ? ('会话 ' + p.sessionId) : '') + (p.submittedAt ? (' · ' + fmtTime(p.submittedAt)) : '');
      var span = el('span', 'stop-task-label');
      span.appendChild(document.createTextNode(preview));
      if (meta) span.appendChild(el('span', 'stop-task-meta', meta));
      row.appendChild(cb);
      row.appendChild(span);
      // 行内点击切换勾选（点 checkbox 本身不重复触发）
      row.addEventListener('click', function (e) { if (e.target !== cb) { cb.checked = !cb.checked; updateStopCount(); } });
      body.appendChild(row);
      cbs.push(cb);
    });

    var foot = el('div', 'modal-foot');
    foot.style.justifyContent = 'flex-end';
    var btnCancel = mkBtn('取消', 'btn ghost', function () { overlay.remove(); });
    var btnOk = mkBtn('停止选中', 'btn primary', function () {
      var chosen = cbs.filter(function (c) { return c.checked; }).map(function (c) { return c.value; });
      overlay.remove();
      if (!chosen.length) return;
      chosen.forEach(function (sid) { doStopSession(sid, true); });
      toast('已请求停止 ' + chosen.length + ' 个任务');
    });
    foot.appendChild(btnCancel);
    foot.appendChild(btnOk);

    function updateStopCount() {
      var n = cbs.filter(function (c) { return c.checked; }).length;
      btnOk.textContent = '停止选中' + (n ? ' (' + n + ')' : '');
      btnOk.disabled = n === 0;
    }
    updateStopCount();

    box.appendChild(head);
    box.appendChild(body);
    box.appendChild(foot);
    overlay.appendChild(box);
    overlay.addEventListener('click', function (e) { if (e.target === overlay) overlay.remove(); });
    document.body.appendChild(overlay);
    btnOk.focus();
    overlay.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.preventDefault(); overlay.remove(); }
    });
  }

  function clearChat() {
    if (!S.worker) return;
    confirmDialog('清空当前会话的全部消息？').then(function (ok) {
      if (!ok) return;
      api('POST', API + '/' + S.worker.id + '/clear-context', { sessionId: S.sessionId || '' })
        .then(function () {
          // 立即丢弃本地暂存并清空 DOM：
          // renderHistory([]) 后会调用 maybeRestorePendingSubmit，若 S._pendingSubmit 仍在，
          // 会把「用html模拟太阳系」这类已删除消息重新渲染出来，导致清空后仍有残留。
          S._pendingSubmit = null;
          S.live = null;
          _historyReplaceAllowed = false;  // 清空后禁止历史帧覆盖，避免残留或错位
          clearChatBody();
          // 清空会话后，若「逐轮追踪」modal 开着且绑定当前会话，立即重载（后端 round_traces 已一并删除）。
          // 任务明细视角在清空后失效（任务与追踪已删），退回整会话视角。
          if (_rtSessionId() && S._rtSessionId === S.sessionId) {
            S._rtTaskId = '';
            loadRoundTraces(S._rtSessionId, '', '');
          }
          toast('已清空', 'ok');
          return Promise.all([loadHistory(), loadSessions(S.sessionId), loadPending(), loadSessionTasks()]);
        })
        .then(function () { if (S.worker) loadCtxUsage(); })
        .catch(fail);
    });
  }

  /** 图片扩展名白名单（与后端 files/raw 的 imageContentTypes 对齐）。 */
  var IMAGE_EXT_RE = /\.(png|jpe?g|gif|webp|bmp|svg|ico|avif)$/i;
  function isImageFile(name) { return IMAGE_EXT_RE.test(name || ''); }

