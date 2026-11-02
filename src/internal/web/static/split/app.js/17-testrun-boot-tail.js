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

  document.addEventListener('DOMContentLoaded', function () {
    mmObserve(); // mermaid 占位图 → 异步换成 dagre 布局（见 mmLoadLib 注释）
    try {
      bind();
      officeBind(); // 办公窗（app.js/15 那一族）：关闭/撤销/重做/Esc，一次绑好
      bindLeftResizer();
      bindRightResizer();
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
    window.API_WORKER = API_WORKER;
    window.selectWorker = selectWorker;
    // 复制那一整套（navigator.clipboard + execCommand 降级 + 按钮上方气泡）全局只有这一份。
    // 画布侧「库信息」格里那两枚复制（向量库地址 / 点 id）要的是同一件事，再写一份就是
    // 第二把尺子——气泡样式与降级路径会先漂一处。
    window.copyTextWithHint = copyTextWithHint;
    // 目录选择器同样全局只有一份（03b 分片的 DirPicker：驱动器侧栏 + 逐级浏览 + 选中回调，
    // 目录/文件两种模式共用）。画布侧 knowledge 的目录格与工具测试的路径参数都要经 window 取它
    // （agentloop.js 是另一个 IIFE）；word-template 那一格的「选择目录」已随「上传即存快照」
    // 退场（2026-10-20），其模板不再有路径输入框可回填。
    window.DirPicker = DirPicker;
    // 自定义确认框（02 分片的 confirmDialog，返回 Promise<boolean>）：画布侧「加载默认画布」
    // 原先用浏览器原生 confirm，弹出来是系统那副白底窗（2026-10-23 用户裁定换成页面内款式）。
    // 与上面几枚同理——第二份实现会先把文案排版和 Esc/Enter 口径漂开。
    window.confirmDialog = confirmDialog;
    // 自定义输入框（02 分片 promptDialog，返回 Promise<string|null>）：模板库树「新建目录」要用
    // （04a 分片 alRtpCreateDir）。它和 confirmDialog 一样住在 app.js 这个 IIFE 里，agentloop.js
    // 是另一个 IIFE，只能经 window 过一道——早先只导出了 confirmDialog，没导出它，于是模板库「新建
    // 目录」一点就 ReferenceError: promptDialog is not defined（真机量到，删除走 confirmDialog 一直
    // 是绿的，所以这个坑拖到右键菜单改造才暴露）。Esc/Enter 口径与 confirmDialog 同一套。
    window.promptDialog = promptDialog;
    // iframe 那套深色滚条（01 分片 mowenWithIframeScrollbar）：agentloop.js 是另一个 IIFE，
    // 拿不到这边作用域里的函数，只能经 window 过一道——它那边简历预览的 srcdoc 要用同一段。
    window.mowenIframeScrollbarCss = mowenIframeScrollbarCss;
    window.mowenWithIframeScrollbar = mowenWithIframeScrollbar;
    // 共用右键菜单（01b 分片）：dock「文件」面板在这边用，模板库树在 agentloop.js 那边用。
    // 只导两枚开关（开与收）——条目与分发留在各自调用方，这一层不认识业务，导多了就变成
    // 谁都能改菜单内部状态的第二套判据。
    window.mowenCtxOpen = mowenCtxOpen;
    window.mowenCtxClose = mowenCtxClose;
    // 目录浏览的行图标构造器（01c 分片）：与上面那条同一个理由——模板库树在 agentloop.js 那个 IIFE 里，
    // 拿不到这边的函数。只导这一枚造 markup 的：轮廓与分类必须只有 01c 一个出处，
    // 两边各画一份的话，第二轮那两种目录盒/文字 `<>` 的分裂就会再长回来。
    window.mowenRowIcon = mowenRowIcon;
    // 树那枚三角（01c）：同上，模板库树那边要的是同一枚三角，不是「再画一个差不多的箭头」。
    window.mowenTreeTwisty = mowenTreeTwisty;
    // 缩进那一步的宽度（01c）：模板库树与 dock 那棵必须同宽，抄一份数就是第二把尺子。
    window.mowenTreeIndent = MOWEN_TREE_INDENT;
  }
})();
