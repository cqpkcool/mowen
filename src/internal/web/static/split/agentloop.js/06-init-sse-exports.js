  function alInit() {
    // 聊天头部「Agent Loop 画布」入口：始终使用当前选中的 worker id。
    var headBtn = document.getElementById('btnOpenAgentLoopChatHead');
    if (headBtn && !headBtn._alBound) {
      headBtn._alBound = true;
      headBtn.addEventListener('click', function () {
        var wid = headBtn.getAttribute('data-worker-id');
        if (!wid) { toast('请先选择 worker 再编辑 Agent Loop 画布', 'warn'); return; }
        openAgentLoopCanvas(wid);
      });
    }
  }
  // 供 app.js 的 SSE 分发调用：收到 agent_loops 事件时刷新（画布若开着则即时重绘，
  // 使跨标签页 / 撤销重做 / 外部变更都能在打开的编辑器里同步看到）。
  window.onAgentLoopsEvent = function (wid) {
    if (wid && wid !== alWid()) return;
    loadAgentLoopRuns().catch(function () {});
    if (typeof _alCanvasReload === 'function') _alCanvasReload();
  };

  alInit();
})();
