  function trRenderHeaders() {
    var el = $('#trHeaders'); if (!el) return;
    var key = (($('#trApiKey') || {}).value || '').trim();
    var lines = trHeadersText();
    el.innerHTML = lines.map(function (l) {
      var warn = /未填写/.test(l);
      return '<div class="tr-h-line' + (warn ? ' warn' : '') + '">' + esc(l) + '</div>';
    }).join('');
    el.classList.toggle('has-key', !!key);
  }

  // 实时校验请求体 JSON，并把结果写进 #trBodyMeta
  function trCheckBody() {
    var ta = $('#trBodyText');
    if (!ta) return { ok: false, err: '缺少请求体输入框', obj: null };
    var raw = ta.value || '';
    var p = tryParseJsonText(raw);
    var bytes = trByteLen(raw);
    if (p === null) {
      var why = '';
      try { JSON.parse(raw); } catch (e) { why = (e && e.message) ? String(e.message) : ''; }
      trSetMeta('#trBodyMeta', 'JSON 解析失败' + (why ? '：' + why : '') + ' · ' + bytes + ' B', 'err');
      return { ok: false, err: '请求体不是合法 JSON', obj: null };
    }
    var n = Array.isArray(p) ? (p.length + ' 项') : (Object.keys(p).length + ' 键');
    trSetMeta('#trBodyMeta', 'JSON 合法 · 顶层 ' + n + ' · ' + bytes + ' B', 'ok');
    return { ok: true, obj: p, err: '' };
  }

  // 把响应渲染成折叠 JSON（非 JSON 时按原文回退）
  // 4xx/5xx 时叠加 .tr-resp-err（红边） + 顶部红 banner（从 JSON 里抽 error/message 字段）
  function trRenderResponse(status, statusText, elapsedMs, text) {
    var resp = $('#trResp'); if (!resp) return;
    var parsed = tryParseJsonText(text);
    var isErr = status >= 400;
    var banner = '';
    if (isErr && parsed !== null) {
      var msg = trExtractError(parsed);
      if (msg) banner = '<div class="tr-resp-banner" data-tr-banner="1">⚠ ' + esc(msg) + '</div>';
    }
    if (parsed === null) {
      resp.className = 'tr-empty' + (isErr ? ' tr-resp-err' : '');
      resp.innerHTML = banner + '<pre>' + esc(text || '(空响应体)') + '</pre>';
    } else {
      resp.className = 'jv-area' + (isErr ? ' tr-resp-err' : '');
      resp.innerHTML = banner + renderJsonViewer(text);
      bindJsonViewer(resp);
      // 错误态：自动展开整棵 JSON 树，方便一眼看到 type / code 等结构化字段，
      // 不必逐层点击。banner 与 JSON 内 error.message 重复可接受 —— 一行结论 + 完整结构同时可见。
      if (isErr) trExpandAllJson(resp);
    }
    trSetMeta('#trRespMeta',
      'HTTP ' + status + (statusText ? ' ' + statusText : '') + ' · ' + elapsedMs + ' ms · ' + trByteLen(text) + ' B'
      + (parsed === null ? ' · 非 JSON，按原文显示' : ''),
      isErr ? 'err' : 'ok');
  }

  // 从常见 JSON 错误结构里抽第一条人类可读的错误文本。
  // 命中顺序：error.message > message > error（string） > detail > msg > error.code > err。
  function trExtractError(obj) {
    if (!obj || typeof obj !== 'object') return '';
    if (typeof obj.error === 'string' && obj.error) return obj.error;
    if (obj.error && typeof obj.error === 'object') {
      if (typeof obj.error.message === 'string' && obj.error.message) return obj.error.message;
      if (obj.error.code !== undefined && obj.error.code !== null) return String(obj.error.code);
      if (typeof obj.error.type === 'string' && obj.error.type) return obj.error.type;
    }
    if (typeof obj.message === 'string' && obj.message) return obj.message;
    if (typeof obj.detail === 'string' && obj.detail) return obj.detail;
    if (typeof obj.msg === 'string' && obj.msg) return obj.msg;
    if (typeof obj.err === 'string' && obj.err) return obj.err;
    return '';
  }

  // 发送测试：经 mowen 后端代理（POST /api/ai/test-request）发起真实 HTTP 请求。
  // 不走浏览器直连 —— 模型端点大多不放行 CORS，直连会被同源策略拦成 "Failed to fetch"。
  // apiKey 仅随本次请求内存态传递，后端不落盘。
  function trSubmit() {
    if (_trSending) return;
    var chk = trCheckBody();
    if (!chk.ok) { toast(chk.err || '请求体不是合法 JSON', 'warn'); return; }
    var urlEl = $('#trUrl'), keyEl = $('#trApiKey'), btn = $('#trSubmit');
    var url = ((urlEl && urlEl.value) || '').trim();
    if (!url) { toast('请填写请求端点 URL', 'warn'); return; }
    if (!/^https?:\/\//i.test(url)) { toast('URL 必须以 http:// 或 https:// 开头', 'warn'); return; }
    var key = ((keyEl && keyEl.value) || '').trim();

    _trSending = true;
    if (btn) { btn.disabled = true; btn.textContent = '发送中…'; }
    trSetMeta('#trRespMeta', '请求已发出，等待响应…', '');
    var resp = $('#trResp');
    if (resp) { resp.className = 'tr-empty'; resp.textContent = '等待响应…'; }

    // 经服务端代理发出（POST /api/ai/test-request），不走浏览器直连：
    // 模型端点大多不放行 CORS，浏览器直连会被同源策略拦成莫名其妙的 "Failed to fetch"。
    api('POST', '/api/ai/test-request', { url: url, apiKey: key, body: chk.obj })
      .then(function (d) {
        d = d || {};
        if (d.ok === false) {
          // 代理层就失败了（地址被拦 / 连不上 / 构造请求出错）—— 没有 HTTP 状态码
          var resp2 = $('#trResp');
          if (resp2) {
            resp2.className = 'tr-empty tr-resp-err';
            resp2.innerHTML = '<div class="tr-resp-banner">⚠ ' + esc(d.error || '请求失败') + '</div>';
          }
          trSetMeta('#trRespMeta', '请求未发出 · ' + (d.elapsedMs || 0) + ' ms · ' + esc(url), 'err');
          return;
        }
        trRenderResponse(d.status || 0, d.statusText || '', d.elapsedMs || 0, d.body || '');
      })
      .catch(function (e) {
        var msg = (e && e.message) ? String(e.message) : String(e);
        var resp2 = $('#trResp');
        if (resp2) {
          resp2.className = 'tr-empty tr-resp-err';
          resp2.innerHTML = '<div class="tr-resp-banner">⚠ ' + esc('测试接口调用失败：' + msg) + '</div>';
        }
        trSetMeta('#trRespMeta', '请求失败', 'err');
      })
      .then(function () {
        _trSending = false;
        var b2 = $('#trSubmit');
        if (b2) { b2.disabled = false; b2.textContent = '发送测试'; }
      });
  }

  function openTestRunModal(data) {
    var run = (data && data.run) || {}, rev = (data && data.reviewer) || {};
    var raw = trRequestBodyOf(data);
    if (!run.requestUrl && !raw) { toast('该跑次没有记录请求端点与请求体，无法测试', 'warn'); return; }
    _trOriginalBody = trBuildFullBody(data);
    var u = $('#trUrl'); if (u) u.value = run.requestUrl || '';
    var k = $('#trApiKey'); if (k) k.value = '';   // 服务端不下发明文 key，每次手工填，仅内存态
    var ta = $('#trBodyText'); if (ta) ta.value = _trOriginalBody;
    var sub = $('#trSub');
    if (sub) sub.textContent = (rev.name || run.reviewerId || '') + ' · 第' + (run.round || 1) + '轮 · ' + (((run.modelConfig || {}).model) || '');
    trSetMeta('#trRespMeta', '尚未发送', '');
    var resp = $('#trResp'); if (resp) { resp.className = 'tr-empty'; resp.textContent = '等待发送…'; }
    trRenderHeaders();
    trCheckBody();
    $('#testRunModal').classList.add('active');
    if (ta) setTimeout(function () { try { ta.focus(); } catch (e) {} }, 30);
  }

  function initTestRunModal() {
    var m = $('#testRunModal');
    if (!m) return;
    function close() { m.classList.remove('active'); }
    var c = $('#trClose'); if (c) c.addEventListener('click', close);
    m.addEventListener('click', function (e) { if (e.target.id === 'testRunModal') close(); });
    var ta = $('#trBodyText');
    if (ta) ta.addEventListener('input', function () { trCheckBody(); });
    // URL / apiKey 变化 → 实时刷新「实际请求头」预览
    var ue = $('#trUrl'); if (ue) ue.addEventListener('input', trRenderHeaders);
    var ke = $('#trApiKey'); if (ke) ke.addEventListener('input', trRenderHeaders);
    var s = $('#trSubmit'); if (s) s.addEventListener('click', trSubmit);
    var r = $('#trReset');
    if (r) r.addEventListener('click', function () {
      var ta2 = $('#trBodyText'); if (ta2) ta2.value = _trOriginalBody;
      trCheckBody();
      toast('已恢复为本次跑次的原始请求体', 'ok');
    });
    document.addEventListener('keydown', function (e) {
      if (!m.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); close(); }
    });
  }

  // ---------------------------------------------------------- 全屏历史评审记录（时间线）
  function openReviewHistoryModal() {
    if (!_committeeWorkerId) { toast('请先选择员工', 'warn'); return; }
    var body = $('#rhBody');
    if (body) body.innerHTML = '<div class="rh-loading">加载历史评审记录…</div>';
    var sub = $('#rhSub');
    if (sub) sub.textContent = '';
    $('#reviewHistoryModal').classList.add('active');
    api('GET', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/review-history')
      .then(function (d) { renderReviewHistory(d || {}); })
      .catch(function (e) {
        var b = $('#rhBody');
        if (b) b.innerHTML = '<div class="rh-empty">加载失败：' + esc(e && e.message ? e.message : e) + '</div>';
      });
  }

  // 渲染历史评审记录时间线：每轮 = 用户消息（我发的）+ worker 产出 + 各评审员评语。
  function renderReviewHistory(data) {
    var box = $('#rhBody');
    if (!box) return;
    var rounds = (data && data.rounds) || [];
    var sub = $('#rhSub');
    if (sub) sub.textContent = rounds.length ? ('共 ' + rounds.length + ' 轮评审') : '';
    if (!rounds.length) {
      box.innerHTML = '<div class="rh-empty">该员工暂无评审历史记录</div>';
      return;
    }
    var html = '<div class="rh-timeline">';
    rounds.forEach(function (r, i) {
      html += '<div class="rh-item" data-idx="' + i + '">';
      // —— 轮次头（可点击折叠）——
      html += '<div class="rh-round-head" title="点击折叠/展开">';
      html += '<span class="rh-chevron">' + CARET_SVG + '</span>';
      html += '<span class="rh-round-no">第 ' + (rounds.length - i) + ' 轮</span>';
      if (r.createdAt) html += '<span class="rh-round-time">' + esc(fmtTime(r.createdAt)) + '</span>';
      html += '</div>';
      // —— 轮次内容 ——
      html += '<div class="rh-round-body">';
      // —— 用户消息（我发的）——
      html += '<div class="rh-block user"><div class="rh-block-label">' + ICO_CHAT_SVG + ' 我发的消息</div>';
      var um = (r.userMessage || '').trim();
      html += '<div class="rh-text' + (um ? '' : ' empty') + '">' + (um ? esc(um) : '（无消息内容）') + '</div></div>';
      // —— worker 产出 ——
      html += '<div class="rh-block worker"><div class="rh-block-label">' + ICO_TOOL_SVG + ' worker 产出</div>';
      var wo = (r.workerOutput || '').trim();
      html += '<div class="rh-text' + (wo ? '' : ' empty') + '">' + (wo ? esc(wo) : '（无产出内容）') + '</div></div>';
      // —— 评审员评语 ——
      var revs = r.reviewers || [];
      html += '<div class="rh-block revs"><div class="rh-block-label">⚖ 评审员评语（' + revs.length + '）</div>';
      if (!revs.length) {
        html += '<div class="rh-text empty">（本轮无评审员评语）</div>';
      } else {
        revs.forEach(function (rv) {
          html += '<div class="rh-rev-card">';
          html += '<div class="rh-rev-head">';
          html += '<span class="rh-badge mrole ' + cmVerdictClass(rv.decision) + '">' + esc(cmVerdictLabel(rv.decision)) + '</span>';
          html += '<span class="rh-rev-name">' + esc(rv.reviewerName || rv.reviewerId) + '</span>';
          if (rv.reviewerRole) html += '<span class="rh-rev-role">' + esc(rv.reviewerRole) + '</span>';
          if (rv.round) html += '<span class="rh-rev-round">第' + rv.round + '轮</span>';
          html += '</div>';
          var cm = (rv.comments || '').trim();
          if (cm) html += '<div class="rh-rev-comment">' + esc(cm) + '</div>';
          var ev = rv.evidence || [];
          if (ev.length) {
            html += '<div class="rh-rev-ev">';
            ev.forEach(function (e) {
              var loc = (e.file || '') + (e.line ? ':' + String(e.line) : '');
              html += '<div class="rh-rev-ev-item">- <span class="ev-loc">' + esc(loc) + '</span> ' + esc(e.issue || '') + '</div>';
            });
            html += '</div>';
          }
          html += '</div>';
        });
      }
      html += '</div>'; // end revs block
      html += '</div>'; // end rh-round-body
      html += '</div>'; // end rh-item
    });
    html += '</div>'; // end timeline
    box.innerHTML = html;
    // 绑定轮次折叠：点击 rh-round-head 切换本 rh-item 的 .collapsed
    var items = box.querySelectorAll('.rh-item');
    items.forEach(function (item) {
      var head = item.querySelector('.rh-round-head');
      if (head) {
        head.addEventListener('click', function () {
          item.classList.toggle('collapsed');
        });
      }
    });
  }

  function initReviewHistoryModal() {
    function close() { $('#reviewHistoryModal').classList.remove('active'); }
    var c = $('#rhClose'); if (c) c.addEventListener('click', close);
    var m = $('#reviewHistoryModal');
    if (m) m.addEventListener('click', function (e) { if (e.target.id === 'reviewHistoryModal') close(); });
    document.addEventListener('keydown', function (e) {
      if (!m || !m.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); close(); }
    });
  }

  // ---------------------------------------------------------- 后台任务面板（worker 模块）
  // 数据刷新改为服务端事件驱动（见 onStatusDataEvent），不再有前端定时器轮询。

  // 状态 → dock 已有 .mrole.* 配色（assistant=绿/user=蓝/queue=橙/tool=红），不另造样式
  function bgStatusClass(s) {
    switch (s) {
      case 'running': return 'assistant';   // 绿：运行中
      case 'starting': return 'queue';      // 橙：启动中
      case 'done': return 'user';           // 蓝：已退出
      case 'failed': return 'tool';         // 红：失败
      case 'killed': return 'tool';         // 红：被终止
      default: return '';
    }
  }

  function bgFmtDuration(ms) {
    if (!ms || ms < 1000) return (ms || 0) + 'ms';
    var s = Math.floor(ms / 1000);
    if (s < 60) return s + 's';
    var m = Math.floor(s / 60);
    if (m < 60) return m + 'm' + (s % 60) + 's';
    var h = Math.floor(m / 60);
    return h + 'h' + (m % 60) + 'm';
  }

  // 拉取并渲染当前 worker 的后台任务列表
  function loadBackgroundTasks() {
    if (!S.worker) return Promise.resolve();
    var refreshBtn = $('#btnBgTasksRefresh');
    if (refreshBtn) refreshBtn.disabled = false;
    return api('GET', API + '/' + encodeURIComponent(S.worker.id) + '/background-tasks').then(function (data) {
      renderBackgroundTasks((data && data.tasks) || []);
      return data;
    }).catch(function (e) {
      if (e && e.code !== 'NOT_FOUND') toast((e && e.message) || '加载后台任务失败', 'err');
      throw e;
    });
  }

  function renderBackgroundTasks(tasks) {
    var list = $('#bgTaskList'), empty = $('#bgTaskEmpty'), badge = $('#bgTaskBadge');
    if (!list) return;
    // 保存已展开输出的 taskId（polling 重写 DOM 后会丢失展开态）
    var expandedOutTasks = [];
    list.querySelectorAll('.bgt-out').forEach(function (pre) {
      if (!pre.classList.contains('hidden')) {
        var taskId = pre.id.replace('bgt-out-', '');
        if (taskId) expandedOutTasks.push(taskId);
      }
    });
    if (badge) {
      var running = tasks.filter(function (t) { return t.status === 'running'; }).length;
      badge.textContent = tasks.length ? (running ? (running + '/' + tasks.length) : String(tasks.length)) : '';
      badge.classList.toggle('has', tasks.length > 0);
    }
    if (!tasks.length) {
      list.innerHTML = '';
      if (empty) empty.style.display = '';
      return;
    }
    if (empty) empty.style.display = 'none';
    var html = '';
    tasks.forEach(function (t) {
      var portLine = t.port > 0
        ? '<a class="bg-url" href="' + esc(t.url) + '" target="_blank" rel="noopener" title="点击打开 ' + esc(t.url) + '">' + ICO_GLOBE_SVG + ' ' + esc(t.url) + '</a>'
        : '';
      var dur = t.durationMs > 0 ? bgFmtDuration(t.durationMs) : '';
      html += '<li class="msg-item bg-task" data-task="' + esc(t.id) + '">';
      html += '<div class="mtop">';
      html += '<span class="mrole ' + bgStatusClass(t.status) + '">' + esc(t.status) + '</span>';
      html += '<span class="bgt-name">' + esc(t.name || t.command || t.id) + '</span>';
      if (t.pid > 0) html += '<span class="bgt-pid">PID ' + t.pid + '</span>';
      if (t.port > 0) html += '<span class="bgt-port">:' + t.port + '</span>';
      if (dur) html += '<span class="mtime">' + dur + '</span>';
      html += '</div>';
      html += '<div class="mmeta bgt-cmd">' + esc(t.command) + '</div>';
      if (portLine) html += '<div class="bgt-urlrow">' + portLine + '</div>';
      html += '<div class="mmeta bgt-actions">';
      html += '<button class="btn tiny ghost bgt-output" data-task="' + esc(t.id) + '" title="查看累积输出">' + ICO_SEARCH_SVG + ' 输出</button>';
      if (t.status === 'running' || t.status === 'starting') {
        html += '<button class="btn tiny danger ghost bgt-kill" data-task="' + esc(t.id) + '" title="终止进程">⏹ 停止</button>';
      }
      html += '</div>';
      html += '<pre class="bgt-out hidden" id="bgt-out-' + esc(t.id) + '"></pre>';
      html += '</li>';
    });
    list.innerHTML = html;
    // 恢复已展开输出（重新拉取最新内容并展开）
    expandedOutTasks.forEach(function (taskId) { bgShowOutput(taskId); });
  }

  // 查看任务累积输出（GET .../output），写入对应 <pre> 并切换显隐
  function bgShowOutput(taskId) {
    var pre = document.getElementById('bgt-out-' + taskId);
    if (!pre) return;
    if (!pre.classList.contains('hidden')) { pre.classList.add('hidden'); pre.textContent = ''; return; }
    api('GET', API + '/' + encodeURIComponent(S.worker.id) + '/background-tasks/' + encodeURIComponent(taskId) + '/output')
      .then(function (d) {
        var out = (d && d.output) || '';
        pre.textContent = out || '（暂无输出）';
        pre.classList.remove('hidden');
      })
      .catch(fail);
  }

  // 终止任务（POST .../kill），成功后刷新列表
  function bgKillTask(taskId) {
    api('POST', API + '/' + encodeURIComponent(S.worker.id) + '/background-tasks/' + encodeURIComponent(taskId) + '/kill')
      .then(function () { toast('已发送终止信号', 'ok'); loadBackgroundTasks().catch(function () {}); })
      .catch(fail);
  }

  // 后台任务面板刷新：已由服务端事件驱动（background_tasks 事件 → onStatusDataEvent → loadBackgroundTasks），
  // 仅当后台任务 dock 段展开时拉取，无定时器轮询。

  // ---------------------------------------------------------- 委员会面板滚动同步（轻量，非轮询）
  // 仅注册一次全局滚动监听：#rvList 每次 cmLoadReviewers 渲染会被 innerHTML 重写，
  // 渲染后从 _rvScrollTops['rvList'] 恢复滚动位置，避免事件驱动刷新时跳回顶部。
  // 数据刷新已全部改为服务端事件驱动（见 onStatusDataEvent），此处不再有任何定时器。
  var _committeeScrollBound = false;

  function ensureCommitteeScrollSync() {
    if (_committeeScrollBound) return;
    _committeeScrollBound = true;
    document.addEventListener('scroll', function (e) {
      if (e.target && e.target.id === 'rvList') _rvScrollTops['rvList'] = e.target.scrollTop;
    }, true);
  }

  // ---------------------------------------------------------- 工作室管理弹窗 / 实现者换绑 picker（已移除）
  // 无工作室化后不再有「新建/编辑/删除工作室」入口，评审员直接归属员工（需求第十一节）；
  // 侧栏 #studioList 与换绑 chip 的 HTML 一并删除 → 工作室数据仍可由 by-worker committee 端点取，
  // 但前端不再维护独立列表，也不再换绑执行员工（1:1 映射：执行员工就是当前选中员工）。

  // ---------------------------------------------------------- 左侧模块（合并后仅「员工」）
  var _module = 'workers';

  function switchModule(m) {
    _module = 'workers';
    $('#tsWorkersBtn').classList.toggle('active', true);
    $('#workerList').style.display = 'block';
    var title = document.querySelector('.col-left .session-header-title');
    if (title) title.textContent = '员工';
    var search = $('#workerSearch');
    if (search) { search.placeholder = '搜索worker'; search.value = ''; }
    var wb = document.querySelector('.workbench');
    if (wb) {
      wb.classList.toggle('module-workers', true);
      wb.classList.toggle('module-studios', false);
      wb.classList.toggle('has-review-team', !!S.currentStudio);
    }
    renderChatHeader();
  }
  function clearCommitteePanel() {
    var viewEl = $('#committeeView');
    // 合并后委员会面板是员工模块的常驻 dock 面板，不再存在独立的「工作室视图」——
    // 旧文案「委员会面板仅在工作室视图显示」会让用户以为走错了地方。
    if (viewEl) viewEl.innerHTML = '<div class="empty small">请先在左侧选择一个员工</div>';
    _committeeWorkerId = null;
  }

  // ---------------------------------------------------------- 委员会面板：手动刷新绑定
  // 工作室管理弹窗（#modalStudios）已废弃，不再绑定其保存/删除逻辑（见需求第十一节）。
  function bindCommittee() {
    var viewEl = $('#committeeView');
    if (!viewEl) return;
    // 点击面板空白处手动刷新；不拦截按钮、评审员卡片、审批记录等交互元素。
    viewEl.addEventListener('click', function (e) {
      var t = e.target;
      if (t.closest('button, input, select, textarea, .msg-item, .rv-run-item, .rv-records, a')) return;
      loadCommittee().catch(function () {});
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    mmObserve(); // mermaid 占位图 → 异步换成 dagre 布局（见 mmLoadLib 注释）
    try {
      bind();
      bindCommittee();
      bindLeftResizer();
      bindRightResizer();
      // bindExecPickerTrigger 已移除（实现者换绑 picker 已删除）
      // 执行轨迹「新一轮边界」回调（判据是 node_run 帧自带的 round，与后端 traceRounds 同口径）：
      // 作废当前 live 消息，使新一轮推理/正文落进新气泡；
      // 「第 N / M 轮」分隔由随后到达的 round 帧补发（roundSep）。
      if (window.Trace && window.Trace.setRoundBoundary) {
        window.Trace.setRoundBoundary(function () { S.live = null; });
      }
      setChatEnabled(false);
      renderChatHeader();
      boot(false);
    } catch (e) {
      setConn('offline');
      toast('初始化失败：' + (e && e.message ? e.message : e), 'err');
    }
  });

  // 兜底：任何漏网的 Promise 拒绝转成 toast，避免污染控制台。
  //
  // 注意（P2-2）：Playwright 的 pageerror 只捕获同步未捕获异常，不捕获 unhandledrejection。
  // 所以这条兜底在 e2e 口径下是隐形的——它让用户「看得见提示」，却也让错误源永久消失。
  // 故除 toast 外必须写入诊断缓冲，否则排障时无从追查（__mowenDiag({level:'err'}) 可查）。
  window.addEventListener('unhandledrejection', function (e) {
    if (e && e.preventDefault) e.preventDefault();
    var r = e && e.reason;
    var msg = r && r.message ? r.message : String(r);
    log('err', 'ui', 'unhandledrejection:', msg);
    toast('未处理错误：' + msg, 'err');
  });

  // ============================================================ cmConfirm
  // 通用确认 modal 工具：复用 #cmConfirm 弹窗，避免到处写 confirm/alert。
  //
  // 关键设计：
  // · 自定义 modal（不调浏览器 confirm），与本项目 modal 体系（data-close + capture Esc）一致；
  // · capture 阶段拦截 Esc，避免被全局 bindModals 提前 hidden=true 短路；
  // · 每次 open 前先 close（清理上一次的状态/事件），杜绝重复绑定与事件泄漏；
  // · danger=true 时确认按钮加 .danger 样式并改文案前缀「确认」。
  function cmConfirm(opts) {
    var m = $('#cmConfirm');
    if (!m) { log('warn', 'ui', 'cmConfirm: #cmConfirm 不存在'); return Promise.resolve(false); }
    var title = (opts && opts.title) || '请确认';
    var body = (opts && opts.body) || '';
    var okText = (opts && opts.okText) || '确认';
    var cancelText = (opts && opts.cancelText) || '取消';
    var danger = !!(opts && opts.danger);
    var onOk = (opts && opts.onOk) || null;

    cmConfirmClose(); // 先关一次，清理旧状态

    $('#cmConfirmTitle').textContent = title;
    $('#cmConfirmBody').textContent = body;
    var okBtn = $('#cmConfirmOk');
    okBtn.textContent = danger ? '确认' + (okText === '确认' ? '' : okText) : okText;
    okBtn.classList.toggle('danger', danger);
    var cancelBtn = $('#cmConfirmCancel');
    cancelBtn.textContent = cancelText;

    function done(result) {
      cmConfirmClose();
      if (result && onOk) { try { onOk(); } catch (e) { log('err', 'ui', 'cmConfirm 确认回调异常:', e && e.message); } }
    }

    okBtn._cmHandler = function () { done(true); };
    cancelBtn._cmHandler = function () { done(false); };
    // × 关闭视同取消
    var xBtn = m.querySelector('.x');
    if (xBtn) xBtn._cmHandler = function () { done(false); };
    okBtn.addEventListener('click', okBtn._cmHandler);
    cancelBtn.addEventListener('click', cancelBtn._cmHandler);
    if (xBtn) xBtn.addEventListener('click', xBtn._cmHandler);

    m._cmEscHandler = function (e) {
      if (e.key === 'Escape') {
        e.stopImmediatePropagation();
        e.preventDefault();
        done(false);
      }
    };
    document.addEventListener('keydown', m._cmEscHandler, true);

    m.hidden = false;
    // 焦点放到取消（破坏性操作默认取消更安全）
    setTimeout(function () { cancelBtn.focus(); }, 0);
  }

  function cmConfirmClose() {
    var m = $('#cmConfirm');
    if (!m) return;
    m.hidden = true;
    if (m._cmEscHandler) {
      document.removeEventListener('keydown', m._cmEscHandler, true);
      m._cmEscHandler = null;
    }
    var okBtn = $('#cmConfirmOk');
    var cancelBtn = $('#cmConfirmCancel');
    var xBtn = m.querySelector('.x');
    if (okBtn && okBtn._cmHandler) okBtn.removeEventListener('click', okBtn._cmHandler);
    if (cancelBtn && cancelBtn._cmHandler) cancelBtn.removeEventListener('click', cancelBtn._cmHandler);
    if (xBtn && xBtn._cmHandler) xBtn.removeEventListener('click', xBtn._cmHandler);
    if (okBtn) okBtn._cmHandler = null;
    if (cancelBtn) cancelBtn._cmHandler = null;
    if (xBtn) xBtn._cmHandler = null;
  }

  // ============================================================ 评审员：自动生成 / 清空

  // cmAutoGenerating 控制「自动生成评审员」按钮的全局 loading 态。
  // 因为 committee panel 每 2.5s polling 会重绘整个 DOM，按钮必须在渲染时就根据
  // 该标志输出 loading 样式，否则请求过程中会被 polling 刷回初始态。
  var cmAutoGenerating = false;

  // cmAutoGenerateReviewers 调后端 LLM（function calling）按绑定员工人设推荐 3 个互补评审员。
  // 全程 loading 态包裹按钮，避免双击重复触发；polling 重绘也会保持该态。
  // 错误处理走专属分支（不调全局 fail），避免 MODEL_NOT_CONFIGURED 时自动弹出
  // 「全局默认模型」窗 —— 该窗与本流程无关（评审员直接用绑定 worker 模型，不应让用户去配全局默认）。
  function cmAutoGenerateReviewers() {
    var sid = _committeeWorkerId;
    if (!sid) { toast('请先选择员工', 'err'); return; }
    if (cmAutoGenerating) return;
    cmAutoGenerating = true;
    // 只更新按钮为 loading 态，不要调用无参 renderCommittee()——那会因 view 缺失
    // 把整个面板清空成黑屏。polling 后续重绘会保持 loading。
    var btn = $('#btnReviewerAuto');
    if (btn) {
      btn.disabled = true;
      btn.classList.add('btn-loading');
      btn.textContent = '生成中…';
    }
    api('POST', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers/auto-generate', null)
      .then(function (data) {
        var created = (data && data.created) || [];
        var failed = (data && data.failed) || [];
        var cleared = (data && data.cleared) || 0;
        var lines = [];
        if (cleared > 0) {
          lines.push('已清空 ' + cleared + ' 名原评审员，成功 ' + created.length + ' / 失败 ' + failed.length);
        } else {
          lines.push('成功 ' + created.length + ' / 失败 ' + failed.length);
        }
        if (created.length) {
          lines.push('新建：' + created.map(function (c) { return c.name + '（' + c.role + '）'; }).join('、'));
        }
        if (failed.length) {
          lines.push('失败：' + failed.map(function (f) { return (f.name || '?') + '（' + f.reason + '）'; }).join('、'));
        }
        if (data && data.modelName) {
          lines.push('（模型：' + (data.modelProvider || '?') + ' / ' + data.modelName + '）');
        }
        toast(lines.join('\n'), failed.length ? 'warn' : 'ok');
        // 自动生成完成后服务端会下发 reviewers 事件并携带 payload 刷新面板，不再主动 GET。
      })
      .catch(function (e) {
        // 专属错误分支：MODEL_NOT_CONFIGURED → 提示去给执行员工配模型（不是全局默认）；
        // 后端响应 message 已带「执行员工=名字/ID + provider」上下文，照原样显示。
        // 其它错误给通用提示，绝不打开 #modalModel 干扰用户。
        toast('自动生成评审员失败：' + (e && e.message ? e.message : '未知错误'), 'err');
      })
      .then(function () {
        cmAutoGenerating = false;
        renderCommittee();
      });
  }

  // cmClearReviewersConfirm 弹自定义确认 modal，确认后调 DELETE 清空。
  // 预拉列表失败也用通用 body 弹（不能因为读不到数量就完全不弹——用户已经点按钮了）。
  function cmClearReviewersConfirm() {
    var sid = _committeeWorkerId;
    if (!sid) { toast('请先选择员工', 'err'); return; }
    var btn = $('#btnReviewerClear');
    if (btn) btn.disabled = true;
    var genericBody = '将清空本员工的全部评审员（评审员本体删除，不再归属该员工）。\n\n' +
      '· 历史评审记录保留在系统内（审计可追溯）。\n' +
      '· 此操作不可撤销。';
    var showConfirm = function (n) {
      var body = n === 0
        ? '本员工当前没有评审员，无需清空。'
        : genericBody.replace('将清空本员工的全部评审员', '将清空本员工的全部 ' + n + ' 名评审员');
      if (n === 0) { toast(body, 'warn'); if (btn) btn.disabled = false; return; }
      cmConfirm({
        title: '确认清空评审员',
        body: body,
        danger: true,
        okText: '清空',
        onOk: function () { cmClearReviewersExec(sid); }
      });
      if (btn) btn.disabled = false;
    };
    api('GET', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers', null)
      .then(function (list) { showConfirm(Array.isArray(list) ? list.length : 0); })
      .catch(function () { showConfirm(-1); }); // -1 → 用通用 body（不显示具体数量）
  }

  function cmClearReviewersExec(sid) {
    var btn = $('#btnReviewerClear');
    if (btn) btn.disabled = true;
    api('DELETE', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers', null)
      .then(function (data) {
        toast('已清空 ' + (data && data.deleted != null ? data.deleted : 0) + ' 名评审员', 'ok');
        // 清空完成后服务端会下发 reviewers 事件并携带 payload 刷新面板，不再主动 GET。
      })
      .catch(fail)
      .then(function () { if (btn) btn.disabled = false; });
  }

  // 测试用 hook：暴露给 e2e 验证使用，不影响生产逻辑
  if (typeof window !== 'undefined') {
    window.__mowen_test = {
      renderMessage: renderMessage,
      copyMessageWithImages: copyMessageWithImages,
      uploadFiles: uploadFiles,
      getS: function () { return S; },
      roundSep: roundSep,
      onEventFrame: onEventFrame,  // e2e：注入 node_run/edge_taken 帧必须走这里（含 live 挂载复位判定）
      toolStart: toolStart,
      toolEnd: toolEnd,
      flushPendingToolFrames: flushPendingToolFrames
    };
  }

  // 暴露给 agentloop.js（worker agent loop 画布脚本，reflection.js 的 1:1 镜像）复用的全局辅助。
  // 注意：删除反思图模块时，原 reflection.js 同款 window.* 暴露 block 被一并移除；
  // agentloop.js 仍依赖以下全局，故在此恢复暴露（不含反思专属的 rfWorkerCtl）。
  if (typeof window !== 'undefined') {
    window.api = api;
    window.esc = esc;
    window.toast = toast;
    window.fail = fail;
    window.cmField = cmField;
    window.API_WORKER = API_WORKER;
    window.selectWorker = selectWorker;
  }
})();
