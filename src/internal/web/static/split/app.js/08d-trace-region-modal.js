  // ==================================================== 调用追踪覆盖区弹窗（#traceModal）
  //
  // 从 08-files-trace.js 拆出（2026-10-13）：那一片原本 995 行，这张换成覆盖区形状后又补了
  // 捕获阶段那条 Esc，正好顶开 repo_size_fence 的 1,000 行闸门。切点按语义不按行数 —— 文件里
  // 那句「调用追踪覆盖区弹窗」的分节注释本来就是这条缝，而 08 剩下的整块是文件编辑（FileModal）。
  // 分片是拼接成一份 app.js 的，函数声明提升 ⇒ 调用点（app.js/12-bind.js 的 boot）在哪一片之后无所谓。
  function initTraceModal() {
    function closeTraceModal() {
      $('#traceModal').hidden = true;
      S._rtSessionId = '';
      S._rtTraceId = '';
      S._rtTaskId = '';
      S._rtOpenState = null;
    }
    $('#traceClose').addEventListener('click', function () { closeTraceModal(); });
    var rtBtn = $('#traceRefresh');
    if (rtBtn) rtBtn.addEventListener('click', function () { manualTraceRefresh(); });
    $('#traceModal').addEventListener('click', function (e) {
      if (e.target.id === 'traceModal') closeTraceModal();
    });
    // 开合走 hidden（.modal 家族的生命周期），但这张比那三张维护窗多四个状态要清（_rt* 那一组）。
    // bindModals 在 document 的**冒泡**阶段那条「Esc 把 .modal 一次全关」只置 hidden —— 谁先跑取决于
    // 注册顺序，它先跑本条就会在 hidden=true 上早退，下次打开时明细窗回到的是上一会话那份数。
    // 所以这里走**捕获**阶段并截住冒泡，给状态复位一个确定出口；口径同 #ctxCompactionModal /
    // #cmmAddModal / #ctxMsgsModal 那几张自建工，不是新造第二套开合。
    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape') return;
      var el = $('#traceModal');
      if (!el || el.hidden) return;
      e.stopPropagation();
      e.preventDefault();
      closeTraceModal();
    }, true);
  }
