  function alOpenRunModal() {
    var body = '<div class="form-group"><label>任务（task）</label><textarea id="alRunTask" class="input" rows="3" placeholder="描述本次要做的任务…"></textarea></div>';
    var m = alMakeModal('运行 Agent Loop', body, '运行');
    m.saveBtn.addEventListener('click', function () {
      var task = m.body.querySelector('#alRunTask').value.trim();
      if (!task) { toast('请先填写任务', 'warn'); return; }
      m.close();
      alRunLoop(task);
    });
  }
  function alRunLoop(task) {
    api('POST', alBase() + '/run', { task: task }).then(function (run) {
      toast('已触发运行（后台执行，可随时停止）', 'ok');
      alPollRun(run.id);
    }).catch(function (e) {
      // 后端校验未通过会返回错误：直接提示并打开校验面板。
      toast((e && e.message) || '触发运行失败', 'err');
      if (_alCtx && _alCtx.validateLoop) _alCtx.validateLoop();
    });
  }
  function alPollRun(rid) {
    if (!_alCtx) return;
    var C = _alCtx;
    _alRunningRunId = rid;
    C.updateRunStatus('运行中…', true);
    if (_alPollTimer) clearInterval(_alPollTimer);
    _alPollTimer = setInterval(function () {
      api('GET', alBase() + '/runs/' + encodeURIComponent(rid)).then(function (d) {
        // 实时高亮当前已执行的节点。
        C.highlightRunNodes(d);
        if (d.status === 'running') return;
        clearInterval(_alPollTimer); _alPollTimer = null;
        _alRunningRunId = null; C.updateRunStatus('', false); C.clearRunHighlight();
        alOpenRunDetail(d);
        loadAgentLoopRuns().catch(function () {});
      }).catch(function () {
        clearInterval(_alPollTimer); _alPollTimer = null;
        _alRunningRunId = null; C.updateRunStatus('', false); C.clearRunHighlight();
      });
    }, 800);
  }
  // 树形折叠项（一级：节点）
  function alTreeNode(title, badgeHtml, childrenHtml, defaultOpen) {
    var open = defaultOpen ? ' open' : '';
    var arrow = defaultOpen ? '▼' : '▶';
    return '<div class="al-tree-node' + open + '">' +
      '<div class="al-tree-head">' +
        '<span class="al-tree-arrow">' + arrow + '</span>' +
        '<span class="al-tree-title">' + title + '</span>' +
        badgeHtml +
      '</div>' +
      '<div class="al-tree-body">' + childrenHtml + '</div>' +
    '</div>';
  }

  // 树形折叠项（二级：分类）
  function alTreeSection(title, childrenHtml, defaultOpen) {
    var open = defaultOpen ? ' open' : '';
    var arrow = defaultOpen ? '▼' : '▶';
    return '<div class="al-tree-section' + open + '">' +
      '<div class="al-tree-section-head">' +
        '<span class="al-tree-arrow">' + arrow + '</span>' +
        '<span class="al-tree-title">' + title + '</span>' +
      '</div>' +
      '<div class="al-tree-section-body">' + childrenHtml + '</div>' +
    '</div>';
  }

  // 耗时计算
  function alDuration(nr) {
    if (!nr.startedAt || !nr.endedAt) return '';
    var ms = nr.endedAt - nr.startedAt;
    return ms + 'ms';
  }

  function alOpenRunDetail(d) {
    var html = '';
    html += '<div class="rf-run-head">';
    html += '<div>任务：' + esc(d.task || '') + '</div>';
    html += '<div>状态：' + alStatusBadge(d.status) + ' · 模式：' + esc(d.mode || '') + '</div>';
    if (d.errorMsg) html += '<div class="rf-err">错误：' + esc(d.errorMsg) + '</div>';
    html += '</div>';

    var maxIter = d.maxIterations || 0;
    var nrs = d.nodeRuns || [];
    html += '<div class="al-tree-root">';
    nrs.forEach(function (nr, idx) {
      var nodeLabel = alNodeLabel(nr.nodeType);
      var statusBadge = alStatusBadge(nr.status);
      var duration = alDuration(nr);
      var roundInfo = nr.round ? '轮数 ' + nr.round + '/' + maxIter : '';

      var badges = statusBadge;
      if (roundInfo) badges += ' <span class="rf-badge">' + roundInfo + '</span>';
      if (duration) badges += ' <span class="rf-badge">' + duration + '</span>';

      var rts = nr.roundTraces || [];
      var rt = rts[0] || {};
      var children = '';

      // 流入数据
      var inflowChildren = '';
      if (rt.submittedMessages) {
        var msgs = typeof rt.submittedMessages === 'string' ? JSON.parse(rt.submittedMessages) : rt.submittedMessages;
        inflowChildren += alTreeSection('提交消息（' + (msgs ? msgs.length : 0) + ' 条）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(msgs, null, 2)) + '</pre>', false);
      }
      if (nr.output) {
        inflowChildren += alTreeSection('上一节点输出',
          '<pre class="al-tree-pre">' + esc(nr.output) + '</pre>', false);
      }
      if (inflowChildren) {
        children += alTreeSection('流入数据（上游输入）', inflowChildren, false);
      }

      // 节点配置
      if (rt.submittedConfig) {
        var cfg = typeof rt.submittedConfig === 'string' ? JSON.parse(rt.submittedConfig) : rt.submittedConfig;
        children += alTreeSection('节点配置（模型/温度/工具）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(cfg, null, 2)) + '</pre>', false);
      }

      // 可用工具
      if (rt.submittedTools) {
        var tools = typeof rt.submittedTools === 'string' ? JSON.parse(rt.submittedTools) : rt.submittedTools;
        children += alTreeSection('可用工具（' + (tools ? tools.length : 0) + ' 个）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(tools, null, 2)) + '</pre>', false);
      }

      // 流出数据
      var outflowChildren = '';
      if (rt.returnedContent) {
        outflowChildren += alTreeSection('模型返回文本',
          '<pre class="al-tree-pre">' + esc(rt.returnedContent) + '</pre>', false);
      }
      if (rt.returnedToolCalls) {
        var calls = typeof rt.returnedToolCalls === 'string' ? JSON.parse(rt.returnedToolCalls) : rt.returnedToolCalls;
        outflowChildren += alTreeSection('工具调用请求（' + (calls ? calls.length : 0) + ' 次）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(calls, null, 2)) + '</pre>', false);
      }
      if (nr.judge) {
        outflowChildren += alTreeSection('判定结果',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(nr.judge, null, 2)) + '</pre>', false);
      }
      if (outflowChildren) {
        children += alTreeSection('流出数据（本节点产出）', outflowChildren, false);
      }

      // 工具执行结果
      if (rt.toolsExecuted) {
        var execs = typeof rt.toolsExecuted === 'string' ? JSON.parse(rt.toolsExecuted) : rt.toolsExecuted;
        children += alTreeSection('工具执行结果（' + (execs ? execs.length : 0) + ' 个）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(execs, null, 2)) + '</pre>', false);
      }

      // 报错信息
      var errHtml = '';
      if (nr.errorMsg) {
        errHtml = '<div class="rf-err">' + esc(nr.errorMsg) + '</div>';
      } else if (rt.loopDetected) {
        errHtml = '<div class="rf-warn">⚠ 空转检测：streak=' + (rt.loopStreak || '') + '</div>';
      } else {
        errHtml = '<span class="rf-empty">无</span>';
      }
      children += alTreeSection('报错信息', errHtml, false);

      var defaultOpen = (idx === 0);
      html += alTreeNode(nodeLabel + '节点', badges, children, defaultOpen);
    });
    html += '</div>';

    if (d.lastOutput) {
      html += alTreeSection('最终产出',
        '<pre class="al-tree-pre">' + esc(d.lastOutput) + '</pre>', true);
    }

    alMakeModal('运行详情', html, '');

    // 绑定折叠/展开事件
    var modal = document.querySelector('.rf-modal:last-child .modal-body');
    if (modal) {
      modal.querySelectorAll('.al-tree-head, .al-tree-section-head').forEach(function (head) {
        head.addEventListener('click', function () {
          var node = this.parentElement;
          node.classList.toggle('open');
          var arrow = this.querySelector('.al-tree-arrow');
          if (arrow) arrow.textContent = node.classList.contains('open') ? '▼' : '▶';
        });
      });
    }
  }

  function loadAgentLoopRuns() {
    if (!alWid()) return Promise.resolve([]);
    return api('GET', alBase() + '/runs').then(function (rs) { _alRuns = rs || []; return _alRuns; }).catch(function () { return []; });
  }

  // ---------- 通用模态框 ----------
  // opts（可选，只节点编辑弹窗在用）：
  //   bodyClass —— 追加到 .modal-body 上的类（节点弹窗传 'wm-two-col wm-config'，
  //                即「全局默认配置」那一族的两栏外壳：左分类栏 + 拖动条 + 右表单栏）。
  //   qpHead    —— 头部换成维护窗体那一张（.modal-head.qp-head + .qp-title + .qp-close
  //                图标钮），与 #modalBasicInfo 同形；不传则仍是原来的 .rf-mtitle + .x。
  // 2026-10-22 用户裁定：qpHead 且带保存文案的（现在只有节点编辑弹窗这一种），「保存」
  // 上移进标题条、放在 qp-close 左边；底部操作条连同那枚「关闭」btn ghost 整条去掉——
  // 出口只剩标题条的 ✕、Esc 与点遮罩。其余调用方（不传 qpHead）维持 头+体+foot 三行。
  function alMakeModal(title, bodyHtml, saveLabel, opts) {
    opts = opts || {};
    var headCls = opts.qpHead ? 'modal-head qp-head' : 'modal-head';
    var titleCls = opts.qpHead ? 'qp-title' : 'rf-mtitle';
    var saveInHead = !!opts.qpHead && !!saveLabel;
    // 关闭钮两枚款式：qp-close 是 24×24 图标钮（SVG 画 ×，与 .x 那枚 20px 字符 × 不同源）；
    // spacer 把右端那组钮推右——.qp-head 里没有 .x 那条 margin-left:auto，靠它占位。
    var closeHtml = opts.qpHead
      ? '<span class="spacer"></span>' +
        (saveInHead ? '<button class="btn primary" data-al-save type="button">' + esc(saveLabel) + '</button>' : '') +
        '<button class="qp-close" type="button" data-al-close aria-label="关闭">' +
        '<svg class="i-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><line x1="4" y1="4" x2="12" y2="12"/><line x1="12" y1="4" x2="4" y2="12"/></svg></button>'
      : '<button class="x" type="button" data-al-close aria-label="关闭">×</button>';
    var footHtml = saveInHead ? '' :
      '<div class="modal-foot"><span class="spacer"></span>' +
      (saveLabel ? '<button class="btn primary" data-al-save type="button">' + esc(saveLabel) + '</button>' : '') +
      '<button class="btn ghost" data-al-close type="button">关闭</button></div>';
    var overlay = document.createElement('div');
    overlay.className = 'modal rf-modal';
    overlay.innerHTML =
      '<div class="modal-box wide">' +
      '<div class="' + headCls + '"><span class="' + titleCls + '">' + esc(title) + '</span>' +
      closeHtml + '</div>' +
      '<div class="modal-body' + (opts.bodyClass ? ' ' + opts.bodyClass : '') + '">' + bodyHtml + '</div>' +
      footHtml +
      '</div>';
    document.body.appendChild(overlay);
    function isTopModal(el) {
      var nodes = document.body.children;
      for (var i = nodes.length - 1; i >= 0; i--) { if (nodes[i] && nodes[i].classList && nodes[i].classList.contains('modal')) return nodes[i] === el; }
      return false;
    }
    function close() { if (overlay && overlay.parentNode) overlay.parentNode.removeChild(overlay); document.removeEventListener('keydown', onKey); }
    function onKey(e) { if (e.key === 'Escape' && isTopModal(overlay)) close(); }
    document.addEventListener('keydown', onKey);
    overlay.addEventListener('click', function (e) { if (e.target === overlay && isTopModal(overlay)) close(); });
    overlay.querySelectorAll('[data-al-close]').forEach(function (b) { b.addEventListener('click', close); });
    return { overlay: overlay, body: overlay.querySelector('.modal-body'), close: close, saveBtn: overlay.querySelector('[data-al-save]'), isTop: isTopModal };
  }

  function val(m, id) { var el = m.body.querySelector('#' + id); return el ? el.value : ''; }

  // ---------- 初始化 / SSE ----------
