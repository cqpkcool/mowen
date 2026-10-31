    // ---------- 知识库管理面板 · 「文档块」与「检索测试」两格（2026-10-10）
    //
    // 骨架与上传在 02b（同闭包内，函数声明提升，跨片互相调用不需要顺序约束）。这一片只放：
    //   - 两格的 HTML 工厂 + 一次读写请求的 handler + paint 函数
    //   - 逐篇删除：走 DELETE /docs，删完立刻按回包那句 rescanWillRestore 说话（不在这拼 os.Stat）
    //
// 为什么「文档块」与「检索测试」不能各自拼一份挑库 UI：下拉的 options 唯一出处是
// info.bases（02b 的 alKbUploadPaintBases 里填）；两处各拼一份就会出现「文档块里 3 个库、检索里 2 个」
    // 那种永远对不齐的账面。所以这里两格只放 select 元素本身，options 交给 paintList 同步。

    /** 左栏「文档」（index.html 的常驻侧栏，三个 Tab 都在，2026-10-10 用户裁定
     *  「其它两个 page 的布局也应该是这样」）：标题 + 一枚筛标题的输入 + 汇总 + 一篇一行。
     *  它不在任何一格里面——三格切换时它原地不动，paint 也只填 list/sum 那两格。 */
    function alKbManageRailHTML() {
      return ''
        + '<aside class="kbmp-doc-rail">'
        + '  <div class="kbmp-rail-head">'
        + '    <div class="kbmp-rail-title">文档</div>'
        + '    <input class="input kbmp-doc-filter" type="text" data-kbup-docs="filter" placeholder="筛选文档标题" />'
        + '    <div class="kbmp-rail-sum" data-kbup-docs="sum"></div>'
        + '  </div>'
        + '  <div class="kbmp-doc-list" data-kbup-docs="list"></div>'
        + '</aside>';
    }

    /** 左栏宽度拖动条（2026-10-11）：按住改 .kbmp-shell 的 `--kbmp-rail-w`——列宽与默认值
     *  都读这一个变量，前端不养第二份宽度账（写两份就会出现「拖完看着变了、重开又回原样」
     *  的假动作）。松手即解绑：面板关掉后不留一对全局监听。 */
    function alKbManageBindRailResizer(panel) {
      var shell = panel.querySelector('.kbmp-shell');
      var bar = panel.querySelector('[data-kbup="rail-resizer"]');
      if (!shell || !bar) return;
      bar.addEventListener('mousedown', function (e) {
        e.preventDefault();
        var left = shell.getBoundingClientRect().left;
        function move(ev) {
          var w = Math.round(ev.clientX - left);
          if (w < 200) w = 200;
          else if (w > 520) w = 520;
          shell.style.setProperty('--kbmp-rail-w', w + 'px');
        }
        function up() {
          bar.classList.remove('dragging');
          window.removeEventListener('mousemove', move);
          window.removeEventListener('mouseup', up);
        }
        bar.classList.add('dragging');
        window.addEventListener('mousemove', move);
        window.addEventListener('mouseup', up);
      });
    }

    /** 面板正文的总壳（.qp-body 里就这一层）：左栏常驻 + 拖动条 + 右边「Tab 条 + 随 Tab 切换的三格」。
     *  Tab 条住在右栏顶（不挂面板级）：2026-10-10 用户裁定按 index.html 那样——左栏「文档」
     *  通高到底，Tab 只管右栏内容。挑库/刷新留在「文档块」格顶部——它们只作用于
     *  文档块那一格的读写，不该跟着侧栏走。 */
    function alKbManageShellHTML() {
      return ''
        + '<div class="kbmp-shell">'
        + alKbManageRailHTML()
        + '  <div class="col-resizer" data-kbup="rail-resizer" title="拖动调整文档栏宽度"></div>'
        + '  <section class="kbmp-main">'
        + '    <nav class="kbmp-tabs">'
        + '      <button class="kbmp-tab" type="button" data-kbup-tab="docs">文档块</button>'
        + '      <button class="kbmp-tab" type="button" data-kbup-tab="upload">导入文档</button>'
        + '      <button class="kbmp-tab" type="button" data-kbup-tab="search">检索测试</button>'
        + '      <button class="kbmp-tab" type="button" data-kbup-tab="info">库信息</button>'
        + '    </nav>'
        + '    <section class="kbmp-pane" data-kbup-pane="docs">' + alKbManageDocsPaneHTML() + '</section>'
        + '    <section class="kbmp-pane" data-kbup-pane="upload">' + alKbUploadPaneHTML() + '</section>'
        + '    <section class="kbmp-pane" data-kbup-pane="search">' + alKbManageSearchPaneHTML() + '</section>'
        + '    <section class="kbmp-pane" data-kbup-pane="info">' + alKbManageInfoPaneHTML() + '</section>'
        + '  </section>'
        + '</div>';
    }

    /** 「文档块」格（2026-10-10 第四轮，按用户给的 知识库管理.html 参考重排块卡）：
     *  挑库行（回落档，节点绑定时收起）+ 提示条 + 一条栏头（篇名·共N块 居左，
     *  「新增文档块 / 删除所选(N) / 全选」居右）+ 通栏关键词筛框 + 逐块卡片
     *  （勾选 + #编号 + 淡色头行「篇名居左 / N字·更新于·标签 居右」+ 两行摘要 + 展开钮 + 右端 编辑/删除）。
     *  默认两行是 2026-10-10 末轮实测定的：整段铺开时一屏只有两三块（46 块要滚很久），用户选了
     *  「两行摘要 + 点开展开」。展开态只在前端记 idx，正文本来就在 chunks 里，不发请求。
     *  chunkq 筛框刻意放在不重绘的 bar 里：paint 只填 dtitle/detail 那两格，
     *  不然一边打字一边被 innerHTML 抹掉。
     *  栏头那几枚都对着真端点（POST/PUT/DELETE chunks），没有一枚是摆设。左栏首行「全部文档块」
     *  是汇总读数（读 base.chunkCount），不是一张跨库分页的视图——GET chunks 只认单篇、一次回全，
     *  所以这里不摆「加载更多」：一个点了什么都不会多加载的按钮，比不摆更糟。 */
    function alKbManageDocsPaneHTML() {
      return ''
        + '<div class="kbmp-row"><span class="kbmp-kbwrap" data-kbup-docsk="pick"><label class="kbmp-k">知识库</label>'
        + '  <select class="input" data-kbup-docsk="kb"><option value="">（先选一个库）</option></select></span>'
        + '  <button class="qp-btn" type="button" data-kbup="docs-ask">刷新文档列表</button>'
        + '</div>'
        + '<div class="qp-notice" data-kbup-docs="notice"></div>'
        + '<section class="kbmp-doc-detail">'
        + '  <div class="kbmp-detail-bar" data-kbup-docs="bar">'
        + '    <div class="kbmp-bar-top">'
        + '      <div class="kbmp-detail-title" data-kbup-docs="dtitle"></div>'
        + '      <div class="kbmp-bar-actions">'
        + '        <button class="qp-btn qp-btn-primary" type="button" data-kbup="docs-add">新增文档块</button>'
        + '        <button class="qp-btn qp-btn-danger" type="button" data-kbup="docs-batch" hidden>删除所选</button>'
        + '        <label class="kbmp-check"><input type="checkbox" data-kbup="docs-all">全选</label>'
        + '      </div>'
        + '    </div>'
        + '    <input class="input kbmp-chunk-query" type="search" data-kbup-docs="chunkq" placeholder="在已加载的文档块中查找关键词" />'
        + '  </div>'
        + '  <div class="kbmp-detail-body" data-kbup-docs="detail"></div>'
        + '</section>';
    }

    /** 编辑抽屉（右滑）+ 遮罩：建在面板内、盖住整张面板（面板自己 absolute+inset:0 相对 .modal-box，
     *  抽屉用 absolute 相对它，天然落在弹窗里，不会像 fixed 那样跨出宿主去盖别的窗口）。
     *  所属文档一枚输入 + datalist（新增时可挑已有篇、或写一个新标题让后端建一条 manual 篇；编辑时锁死）；
     *  正文 textarea + 一句三态提示（新增／正文改了要重嵌／只改标签不重嵌）+ 标签输入；
     *  保存那颗的文案跟着提示那一档走（添加并向量化 / 保存并更新向量 / 保存）。 */
    function alKbManageDrawerHTML() {
      return ''
        + '<div class="kbmp-scrim" data-kbup="kbdr-scrim"></div>'
        + '<aside class="kbmp-drawer" data-kbup-drawer="root" aria-hidden="true">'
        + '  <header class="kbmp-dhead">'
        + '    <span class="kbmp-dtitle" data-kbup-drawer="title"></span>'
        + '    <button class="qp-close" type="button" data-kbup="kbdr-x" aria-label="关闭">'
        + '      <svg class="i-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><line x1="4" y1="4" x2="12" y2="12"/><line x1="12" y1="4" x2="4" y2="12"/></svg>'
        + '    </button>'
        + '  </header>'
        + '  <div class="kbmp-dbody">'
        + '    <label class="kbmp-df">所属文档<input class="input" type="text" data-kbup-drawer="doc" list="kbmpDocListOpts" placeholder="可直接选已有篇名，或写一个新标题（新增一篇 manual 文档）" /></label>'
        + '    <datalist id="kbmpDocListOpts"></datalist>'
        + '    <label class="kbmp-df">正文<textarea class="input" rows="13" data-kbup-drawer="text" placeholder="写入这条文档的正文；保存后按当前档位切块入库（改正文会重嵌，只改标签不会）"></textarea></label>'
        + '    <div class="kbmp-dhint" data-kbup-drawer="hint"></div>'
        + '    <label class="kbmp-df">标签（逗号分隔）<input class="input" type="text" data-kbup-drawer="tags" placeholder="例如：笔记, 向量库" /></label>'
        + '  </div>'
        + '  <footer class="kbmp-dfoot">'
        + '    <button class="qp-btn" type="button" data-kbup="kbdr-cancel">取消</button>'
        + '    <button class="qp-btn qp-btn-primary" type="button" data-kbup="kbdr-save">保存</button>'
        + '  </footer>'
        + '</aside>';
    }

    /** 检索那一格（按参考图二整版对齐）：控件包进主风格 `.form`（2026-10-10 用户裁定三格表单
     *  容器统一走它），内部仍是：挑库回落行 + 语句通栏 + 两枚滑块一行（标签在上、滑块居中、
     *  读数贴右）+ 检索钮 + 命中列表。 */
    function alKbManageSearchPaneHTML() {
      return ''
        + '<div class="form">'
        + '<div class="kbmp-row"><span class="kbmp-kbwrap" data-kbup-searchk="pick"><label class="kbmp-k">知识库</label>'
        + '  <select class="input" data-kbup-searchk="kb"><option value="">（先选一个库）</option></select></span>'
        + '</div>'
        + '<div class="form-group"><label>检索语句</label>'
        // 2026-10-11 用户指定：检索按钮搬到输入框后边（同一行右端），不再独占一行挂在滑块下面。
        + '  <div class="kbmp-qrow"><input class="input" type="text" data-kbup-search="query" placeholder="用一句自然语言打一次真召回" />'
        + '  <button class="qp-btn qp-btn-primary" type="button" data-kbup="search-ask">检索</button></div></div>'
        + '<div class="kbmp-sliders">'
        + '  <div class="kbmp-slider"><label>返回条数</label>'
        + '    <div class="kbmp-srow"><input class="kbmp-range" type="range" min="1" max="20" step="1" data-kbup-search="topk" />'
        + '      <span class="kbmp-sval" data-kbup-search="topk-label"></span></div></div>'
        + '  <div class="kbmp-slider"><label>最低相似度</label>'
        + '    <div class="kbmp-srow"><input class="kbmp-range" type="range" min="0" max="0.9" step="0.05" data-kbup-search="floor" />'
        + '      <span class="kbmp-sval" data-kbup-search="floor-label"></span></div></div>'
        + '</div>'
        + '<div class="qp-notice" data-kbup-search="notice"></div>'
        + '<div data-kbup-search="out"></div>'
        + '</div>';
    }

    /** 文档列表：GET docs?kbId=…&page=…&pageSize=…&q=…；选中那一篇的块正文另发一次 GET chunks。
     *  keepNotice=true 时不清 _kbup.docs.error：删完那一句「会被扫回」必须活到刷新之后的 paint，
     *  否则刚对用户说完的实话会被紧随其后的刷新抹成空（e2e 段 9 就是量这一点）。
     *  2026-10-11 用户裁定左侧文档列表加分页：page/pageSize 落 _kbup.docs，过滤词读左栏筛框现值。 */
    function alKbManageDocsAsk(keepNotice) {
      var kb = alKbManageDocsKbVal();
      _kbup.docs.kbId = kb;
      if (!keepNotice) _kbup.docs.error = '';
      if (!kb) { _kbup.docs.list = []; _kbup.docs.total = 0; _kbup.docs.sel = ''; _kbup.docs.chunks = []; _kbup.docs.picks = {}; _kbup.docs.page = 1; _kbup.docs.totalDocs = 0; alKbUploadPaintDocs(); return; }
      _kbup.docs.busy = true; alKbUploadPaintDocs();
      var filtEl = alKbUploadQs('[data-kbup-docs="filter"]');
      var q = filtEl ? encodeURIComponent(String(filtEl.value || '').trim()) : '';
      var url = alKbUploadUrl('docs') + '?kbId=' + encodeURIComponent(kb)
        + '&page=' + (_kbup.docs.page || 1)
        + '&pageSize=' + (_kbup.docs.pageSize || 8);
      if (q) url += '&q=' + q;
      api('GET', url).then(function (d) {
        _kbup.docs.list = (d && d.docs) || [];
        // 汇总那一句的块数抄 base（删除后由 refreshBaseCounts 现算），不在这一栏对 list 求第二次和。
        _kbup.docs.total = (d && d.base && d.base.chunkCount) || 0;
        _kbup.docs.totalDocs = (d && d.totalDocs) || 0;
        _kbup.docs.page = (d && d.page) || 1;
        _kbup.docs.pageSize = (d && d.pageSize) || 8;
        var still = _kbup.docs.list.some(function (x) { return x.id === _kbup.docs.sel; });
        _kbup.docs.sel = still ? _kbup.docs.sel : (_kbup.docs.list[0] && _kbup.docs.list[0].id) || '';
        _kbup.docs.chunks = [];
        if (_kbup.docs.sel) return alKbManageDocsPick(_kbup.docs.sel, true, keepNotice);
      }, function (e) {
        _kbup.docs.error = (e && e.message) || '读取文档列表失败';
      }).then(function () { _kbup.docs.busy = false; alKbUploadPaintDocs(); });
    }

    /** 挑中一篇：切 detail 那栏，另发一次 GET chunks（正文只从向量库读，见 handler listChunks 头部）。
     *  keepNotice=true 时不清 _kbup.docs.error——它是由 alKbManageDocsAsk 递下来的：刷新会自动选中
     *  第一篇并走到这里，若这里无条件抹掉 error，删完那句「会被扫回」就在紧随的刷新里二次夭折（e2e 段 9）。 */
    function alKbManageDocsPick(docId, fromAsk, keepNotice) {
      var kb = _kbup.docs.kbId || alKbManageDocsKbVal();
      _kbup.docs.kbId = kb; _kbup.docs.sel = docId; _kbup.docs.chunks = []; _kbup.docs.picks = {}; _kbup.docs.expanded = {};
      // 知识点预览随切换立即清空：留着不清就是「点下一篇时先看到上一篇的知识点全文」——那是别人的正文，
      // 也可能是这一篇根本没有的整理结果（非 PDF / 整理失败）。展开态同理归零。
      _kbup.docs.refined = ''; _kbup.docs.refinedBusy = false; _kbup.docs.refinedOpen = false;
      if (!keepNotice) _kbup.docs.error = '';
      alKbUploadPaintDocs();
      if (!kb || !docId) return;
      var row = _kbup.docs.list.filter(function (x) { return x.id === docId; })[0] || {};
      var isPdf = alKbIsPdfName(row.name);
      if (isPdf) _kbup.docs.refinedBusy = true;
      // fromAsk=true 时不在这里单独收一次 paint，而是把这一串 promise **返回给调用者**：
      // Ask 链尾那一次 paint 会等 chunks 真回来才跑（否则它跑在 GET 之前、画一帧空态，而块正文永远补不上）。
      // 独立点选（fromAsk=false）仍由这里收——那时没有上层在等。
      return api('GET', alKbUploadUrl('chunks') + '?kbId=' + encodeURIComponent(kb) + '&docId=' + encodeURIComponent(docId))
        .then(function (d) { _kbup.docs.chunks = (d && d.chunks) || []; _kbup.docs.unavail = false; },
              function (e) { _kbup.docs.error = (e && e.message) || '读取块正文失败'; _kbup.docs.unavail = true; })
        // 知识点全文接在块正文之后（串行、不用 Promise.all：这套分片里没有 Promise.all 的先例，
        // 顺序本来也是「主内容在前」——块正文是主，知识点是附加那一层，慢的一跳不该拖住主内容先露面）。
        // 失败**不占 error 横幅**：块正文读到了而附加层挂了，横幅写「读取知识点失败」会把「这一篇的块
        // 完全打不开」和「预览副本没有」说成同一件事；后端对无 sidecar 也是回空串，这里同口径当空。
        .then(function () {
          if (!isPdf) return null;
          return api('GET', alKbUploadUrl('refined') + '?kbId=' + encodeURIComponent(kb) + '&docId=' + encodeURIComponent(docId))
            .then(function (d) { _kbup.docs.refined = (d && d.text) || ''; },
                  function () { _kbup.docs.refined = ''; });
        })
        .then(function () { _kbup.docs.refinedBusy = false; if (!fromAsk) alKbUploadPaintDocs(); });
    }

    /** 逐篇删除：删完立刻重读一次列表；那句 rescanWillRestore / fileDeleted 由后端判、由面板原话递出。
     *  2026-10-11 用户裁定「删除时需要删除对应向量数据及目录下的文档」：源文件那步归核心层
     *  （manage.go 的 removeDocSourceFile，目录包含门在那边），面板不自己拼 os.Stat 判据。 */
    function alKbManageDocsDelete(docId) {
      var kb = _kbup.docs.kbId;
      if (!kb || !docId) return;
      _kbup.docs.busy = true; alKbUploadPaintDocs();
      api('DELETE', alKbUploadUrl('docs') + '?kbId=' + encodeURIComponent(kb) + '&docId=' + encodeURIComponent(docId))
        .then(function (d) {
          // 后端已按「磁盘上那份还在不在」给出提示（DocOnDisk 与扫描侧同一个判据）；
          // 面板不许在这里再拼 os.Stat 那种判据（那就是第二个出处）。
          if (d && d.rescanWillRestore) {
            _kbup.docs.error = '已删掉「' + (d.docName || '') + '」的向量块与台账行，但盘上那份源文件还在'
              + '（' + (d.sourcePath || '—') + '）——下一次整目录扫描会把它灌回来。'
              + '多半是被占用或无权限，处理掉那份文件即可。';
          } else if (d && d.fileDeleted) {
            _kbup.docs.error = '已删除「' + (d.docName || '') + '」：向量块、台账行与盘上源文件（'
              + (d.sourcePath || '—') + '）一并清掉，重扫不会再灌回来。';
          } else {
            _kbup.docs.error = '';
          }
          _kbup.docs.sel = '';
          // 带 keepNotice=true：这次刷新只为把左侧那一栏的计数改掉，不许顺手抹掉刚递出的那句实话。
          return alKbManageDocsAsk(true);
        })
        .catch(function (e) { _kbup.docs.error = (e && e.message) || '删除失败'; })
        .then(function () { _kbup.docs.busy = false; alKbUploadPaintDocs(); });
    }

    function alKbManageDocsKbVal() {
      var el = alKbUploadQs('[data-kbup-docsk="kb"]');
      return el ? el.value : '';
    }

    /** 执行检索测试：命中列表只从这份回包画，别处不另拼一套判据。 */
    function alKbManageSearchAsk() {
      var kb = alKbManageSearchKbVal();
      _kbup.search.kbId = kb;
      var qEl = alKbUploadQs('[data-kbup-search="query"]');
      _kbup.search.query = qEl ? String(qEl.value || '') : '';
      _kbup.search.error = '';
      if (!kb) { _kbup.search.error = '检索要先选定一个知识库——请先灌一次文档，或在上方挑一份已有的库。'; alKbUploadPaintSearch(); return; }
      if (!_kbup.search.query.trim()) { _kbup.search.error = '检索语句是空的。'; alKbUploadPaintSearch(); return; }
      var body = { kbId: kb, query: _kbup.search.query.trim() };
      var tk = alKbUploadQs('[data-kbup-search="topk"]'); if (tk && tk.value) body.topK = Number(tk.value);
      var fl = alKbUploadQs('[data-kbup-search="floor"]');
      // 「拖到最左」与「没拖」分两档：只有滑块真的被拖动过才带 minScore，且带 0 是显式不设门槛。
      // 缺键＝用配置现值；这是后端 SearchFloor 的两种语义，面板不许在这里合成一枚 0。
      if (fl && fl.getAttribute('data-touched') === '1' && fl.value !== '') body.minScore = Number(fl.value);
      var url = alKbUploadQs('[data-kbup="url"]'); if (url && url.value.trim()) body.serverUrl = url.value.trim();
      // 再检索一次＝换一批命中：上一张开着的大图对着的是旧命中，先收掉再发。
      alKbManageCloseLightbox();
      _kbup.search.busy = true; alKbUploadPaintSearch();
      api('POST', alKbUploadUrl('search'), body).then(function (d) {
        _kbup.search.hits = (d && d.hits) || [];
        _kbup.search.total = (d && d.total) || 0;
      }, function (e) {
        _kbup.search.hits = []; _kbup.search.total = 0;
        _kbup.search.error = (e && e.message) || '检索失败';
      }).then(function () { _kbup.search.busy = false; alKbUploadPaintSearch(); });
    }

    function alKbManageSearchKbVal() {
      var el = alKbUploadQs('[data-kbup-searchk="kb"]');
      return el ? el.value : '';
    }

    /** 毫秒 epoch → 「M/D HH:MM」（图一那一句「10/10 13:55」的形状）。0/空 → 空串，不写「—」占位。
     *  只在这里出现一次：日期怎么摆是这一格的形状，别处（块卡片的「更新于」）复用同一枚，两处各拼就漂。 */
    function alKbUploadDate(ms) {
      var n = Number(ms || 0);
      if (!n) return '';
      var d = new Date(n);
      var p = function (x) { return (x < 10 ? '0' : '') + x; };
      return (d.getMonth() + 1) + '/' + d.getDate() + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
    }

    /** 判断扩展名是否为图片：文档行右侧的「预览」钮只给图片文件出。
     *  判据与后端 PreviewableMediaPath 同口径（jpg/jpeg/png/gif/webp/bmp/svg）。 */
    function alKbIsImageName(name) {
      var ext = String(name || '').split('.').pop().toLowerCase();
      return ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'svg'].indexOf(ext) >= 0;
    }

    /** 判断扩展名是否为 PDF：只有 PDF 才有「知识点整理」那一份 sidecar（入库链路里只有 PDF 走大模型整理）。
     *  判据放宽到「是不是 PDF」而不是「是不是非图片」：其它格式（txt/md/docx）压根没有整理结果，
     *  对它们也发一次 refined 请求就是每次点篇都白跑一跳。后端对非 PDF 回 text:""，这道闸只是省那一跳。 */
    function alKbIsPdfName(name) {
      return String(name || '').split('.').pop().toLowerCase() === 'pdf';
    }

    /** 文档栏（图一布局）：左栏筛选 + 汇总 + 一篇一行（含删除与图片预览），右栏选中那一篇的块卡片。
     *  2026-10-11 用户裁定：左侧文档列表加分页；filter 改走后端 LIKE 过滤（不再只筛当前页）。
     *  chunkq 仍是纯前端筛「已加载的块」——不发请求，值只在 paint 时从 DOM 现读。 */
    function alKbUploadPaintDocs() {
      var list = alKbUploadQs('[data-kbup-docs="list"]');
      var detail = alKbUploadQs('[data-kbup-docs="detail"]');
      var notice = alKbUploadQs('[data-kbup-docs="notice"]');
      var sum = alKbUploadQs('[data-kbup-docs="sum"]');
      var bar = alKbUploadQs('[data-kbup-docs="bar"]');
      var dtitle = alKbUploadQs('[data-kbup-docs="dtitle"]');
      if (notice) notice.textContent = _kbup.docs.error || '';
      if (!list || !detail) return;
      var chunkEl = alKbUploadQs('[data-kbup-docs="chunkq"]');
      var chunkq = String(chunkEl && chunkEl.value || '').trim().toLowerCase();
      if (_kbup.docs.busy) { list.innerHTML = '<div class="al-test-loading">读取中…</div>'; return; }
      if (!_kbup.docs.kbId) {
        if (sum) sum.textContent = '';
        list.innerHTML = '<div class="qp-empty">先在上方挑一个知识库。</div>';
        if (bar) bar.style.display = 'none';
        detail.innerHTML = ''; return;
      }
      if (!_kbup.docs.list.length) {
        if (sum) sum.textContent = '全部文档块';
        list.innerHTML = '<div class="qp-empty">这个库还没有文档——去「导入文档」那一格灌一次。</div>';
        if (bar) bar.style.display = 'none';
        detail.innerHTML = ''; return;
      }
      // 汇总那一句的「N 块」读的是整个库的块数（base.chunkCount），不受这一栏的标题筛选影响——
      // 它答的是「这个库总共多少块」，而筛子只改下面那几行露不露脸。
      if (sum) sum.textContent = '全部文档块 / ' + (_kbup.docs.total || 0) + ' 块';
      var h = '';
      _kbup.docs.list.forEach(function (d) {
        var on = d.id === _kbup.docs.sel ? ' active' : '';
        var when = alKbUploadDate(d.ingestedAt);
        // 首字方块照主框架 worker 列表那枚 wx-avatar：色相由篇名 hash 出（同一篇永远同色、
        // 不同篇尽量散开），底 hsl(hue,42%,46%) 上白字——不引入新令牌，也没第二处要同步。
        var nm = String(d.name || '?');
        var hue = 0;
        for (var i = 0; i < nm.length; i++) hue = (hue * 31 + nm.charCodeAt(i)) % 360;
        var isImg = alKbIsImageName(nm);
        var previewBtn = isImg
          ? '<button class="qp-btn" type="button" data-kbup-preview="' + esc(d.id) + '" title="预览图片">预览</button>'
          : '';
        h += '<div class="kbmp-doc' + on + '" data-kbup-doc="' + esc(d.id) + '">'
          + '  <span class="kbmp-doc-avatar" style="background:hsl(' + hue + ',42%,46%)">' + esc(nm.charAt(0).toUpperCase()) + '</span>'
          + '  <div class="kbmp-doc-info">'
          + '    <div class="kbmp-doc-name">' + esc(nm) + '</div>'
          + '    <div class="kbmp-doc-meta">' + (d.chunkCount || 0) + ' 块'
          + (when ? ', ' + esc(when) : '') + (d.onDisk ? '' : ' · 盘上已无')
          + '    <span class="kbmp-doc-actions">' + previewBtn
          + '    <button class="qp-btn" type="button" data-kbup-del="' + esc(d.id) + '" title="删掉这一篇的向量块与台账行">删除</button></span>'
          + '    </div>'
          + '  </div>'
          + '</div>';
      });
      // 分页条（2026-10-11 用户裁定左侧文档列表加分页）：页码、总数、前后翻页。
      var page = _kbup.docs.page || 1;
      var pageSize = _kbup.docs.pageSize || 8;
      var totalDocs = _kbup.docs.totalDocs || 0;
      var totalPages = Math.max(1, Math.ceil(totalDocs / pageSize));
      if (totalDocs > 0) {
        h += '<div class="kbmp-pager">'
          + '<button class="qp-btn" type="button" data-kbup-page="' + (page - 1) + '"' + (page <= 1 ? ' disabled' : '') + '>上一页</button>'
          + '<span class="kbmp-pager-info">第 ' + page + ' / ' + totalPages + ' 页（共 ' + totalDocs + ' 篇）</span>'
          + '<button class="qp-btn" type="button" data-kbup-page="' + (page + 1) + '"' + (page >= totalPages ? ' disabled' : '') + '>下一页</button>'
          + '</div>';
      }
      list.innerHTML = h;

      var sel = _kbup.docs.list.filter(function (x) { return x.id === _kbup.docs.sel; })[0] || {};
      if (!sel.id) {
        if (bar) bar.style.display = 'none';
        detail.innerHTML = '<div class="qp-empty">左边挑一篇来看它的块正文。</div>';
        return;
      }
      if (_kbup.docs.unavail) {
        // 块正文一次都没读到（向量库连不上是唯一已知来源，原因已由上面那条 notice 原话递出）：
        // 「新增文档块 / 全选 / 查找」这排控件指向的全是注定失败的动作，块区那两句空态
        // （「还没有读到块正文——去导入」）更是误导——整块收掉，只留横幅（2026-10-11 用户裁定）。
        if (bar) bar.style.display = 'none';
        detail.innerHTML = '';
        return;
      }
      if (bar) bar.style.display = '';
      if (dtitle) dtitle.innerHTML = '<span class="kbmp-doc-title">' + esc(sel.name || '') + '</span>'
        + '<span class="kbmp-doc-count">共 ' + (sel.chunkCount || 0) + ' 块</span>';
      // 抽屉「所属文档」的 datalist 只在这里填（下拉 options 的唯一出处是 _kbup.docs.list）：
      // 挑一篇已有的名字进来＝往它尾部追加；写一个没见过的标题＝后端建一条 manual 篇。
      var dl = alKbUploadQs('#kbmpDocListOpts');
      if (dl) {
        var dopts = '';
        _kbup.docs.list.forEach(function (d) { dopts += '<option value="' + esc(d.name || '') + '"></option>'; });
        dl.innerHTML = dopts;
      }
      // 「知识点整理」那一块（2026-10-22 用户裁定「上传 PDF 要先整理成知识点才入向量库」的查看口）：
      // 入库的就是这一份而不是 PDF 原文，所以它摆在块正文**之上**——点开一篇 PDF 最先要确认的正是
      // 「它被整理成了什么」。没有 sidecar（非 PDF / 整理失败 / 文件被清）时整块不出现：那块位置
      // 留一句「还没有整理结果」反而像故障，用户对 PDF 的期待由块正文自己说话。
      var refinedHtml = '';
      var rtext = String(_kbup.docs.refined || '');
      if (_kbup.docs.refinedBusy) {
        refinedHtml = '<div class="kbmp-refined"><div class="kbmp-refined-head">'
          + '<span class="kbmp-refined-title">知识点整理</span>'
          + '<span class="kbmp-refined-meta">读取中…</span></div></div>';
      } else if (rtext) {
        var ropen = !!_kbup.docs.refinedOpen;
        refinedHtml = '<div class="kbmp-refined">'
          + '<div class="kbmp-refined-head">'
          + '  <span class="kbmp-refined-title">知识点整理</span>'
          + '  <span class="kbmp-refined-meta">' + rtext.length + ' 字 · 大模型整理，这一份才是入库内容</span>'
          + '  <button class="kbmp-more" type="button" data-kbup-refined="1">' + (ropen ? '收起' : '展开') + '</button>'
          + '</div>'
          + '<div class="kbmp-preview-text' + (ropen ? '' : ' kbmp-clamp2') + '">' + esc(rtext) + '</div>'
          + '</div>';
      }
      var chunks = _kbup.docs.chunks.filter(function (c) {
        return !chunkq || String(c.text || '').toLowerCase().indexOf(chunkq) >= 0;
      });
      var g = '';
      if (!_kbup.docs.chunks.length) g = '<div class="qp-empty">还没有读到这一篇的块正文——去「导入文档」写入一篇，或点右上「新增文档块」直接建一块。</div>';
      else if (!chunks.length) g = '<div class="qp-empty">已加载的块里没有含「' + esc(chunkq) + '」的正文。</div>';
      chunks.forEach(function (c) {
        var when = alKbUploadDate(c.updatedAt);
        var picked = _kbup.docs.picks[c.idx] ? ' checked' : '';
        var tagchips = (c.tags || []).map(function (t) { return '<span class="kbmp-tag">' + esc(t) + '</span>'; }).join('');
        // 默认两行摘要 + 一枚「展开/收起」：块文本来就整段铺开时，46 块一屏放不下两三块。
        var text = String(c.text || '');
        var open = !!(_kbup.docs.expanded || {})[c.idx];
        var long = text.length > 60;
        // 图片类型块（media 以 image 开头）：右侧出缩略图，点击放大。音频/视频块在检索测试卡出播放器，
        // 文档块格以「块正文」为主，这里只给图片出 inline 预览（与检索测试那套 preview 同地址）。
        var media = String(c.media || '');
        var isImg = media.indexOf('image') === 0;
        var thumb = '';
        if (isImg) {
          var thumbSrc = alKbUploadUrl('media') + '?kbId=' + encodeURIComponent(_kbup.docs.kbId)
            + '&docId=' + encodeURIComponent(_kbup.docs.sel);
          thumb = '<img class="kbmp-chunk-thumb" alt="图片预览" loading="lazy" title="点击放大" data-kbup-thumb="' + esc(_kbup.docs.sel) + '" src="' + esc(thumbSrc) + '" />';
        }
        g += '<div class="kbmp-chunk' + (isImg ? ' kbmp-chunk-media' : '') + '">'
          + '  <label class="kbmp-pick"><input type="checkbox" data-kbup-pick="' + c.idx + '"' + picked
          + ' aria-label="选择第 ' + (c.idx + 1) + ' 块"></label>'
          + '  <span class="kbmp-chunk-badge" title="文档内第 ' + (c.idx + 1) + ' 块">' + (c.idx + 1) + '</span>'
          + '  <div class="kbmp-chunk-main">'
          + '    <div class="kbmp-chunk-head"><span class="kbmp-chunk-name">' + esc(sel.name || '') + '</span>'
          + '      <span class="kbmp-chunk-meta">' + (c.chars || 0) + ' 字'
          + (when ? ' · 更新于 ' + esc(when) : '') + ' ' + tagchips + '</span></div>'
          + '    <div class="kbmp-preview-text' + (long && !open ? ' kbmp-clamp2' : '') + '">' + esc(text) + '</div>'
          + (long ? '    <button class="kbmp-more" type="button" data-kbup-more="' + c.idx + '">'
            + (open ? '收起' : '展开') + '</button>' : '')
          + '  </div>'
          + '  <div class="kbmp-ops">'
          + (thumb ? '<div class="kbmp-chunk-preview">' + thumb + '</div>' : '')
          + '    <button class="qp-btn" type="button" data-kbup-edit="' + c.idx + '">编辑</button>'
          + '    <button class="qp-btn qp-btn-danger" type="button" data-kbup-delchunk="' + c.idx + '">删除</button>'
          + '  </div>'
          + '</div>';
      });
      detail.innerHTML = refinedHtml + g;
      // 工具栏那两枚随「已选块数」显形：删除所选只在选了东西时露面并带上数量；全选按「可见块是否全被选」回勾。
      var nPick = Object.keys(_kbup.docs.picks).length;
      var batch = alKbUploadQs('[data-kbup="docs-batch"]');
      if (batch) { batch.hidden = nPick === 0; batch.textContent = '删除所选（' + nPick + '）'; }
      var all = alKbUploadQs('[data-kbup="docs-all"]');
      if (all) all.checked = chunks.length > 0 && chunks.every(function (c) { return _kbup.docs.picks[c.idx]; });
    }

    function alKbUploadPaintSearch() {
      var out = alKbUploadQs('[data-kbup-search="out"]');
      var notice = alKbUploadQs('[data-kbup-search="notice"]');
      if (notice) notice.textContent = _kbup.search.error || '';
      if (!out) return;
      if (_kbup.search.busy) { out.innerHTML = '<div class="al-test-loading">检索中…</div>'; return; }
      if (!_kbup.search.hits.length) {
        out.innerHTML = _kbup.search.query && _kbup.search.total === 0 && !_kbup.search.error
          ? '<div class="qp-empty">没有命中：调低「最低相似度」或换一句说法。</div>' : '';
        return;
      }
      var h = '<div class="al-hint">共 ' + _kbup.search.total + ' 条命中：</div>';
      _kbup.search.hits.forEach(function (x) {
        // 媒体命中（2026-10-11 用户裁定）：图片右端出缩略图、点击放大；
        // 音频/视频直接出播放器可播放。三者共用 GET media 地址（kbId+docId 寻址，
        // 门在核心层 PreviewableMediaPath 一处）——面板不在这里拼盘上路径。
        var media = String(x.media || '');
        var isMedia = !!media && x.docId;
        var isImg = isMedia && media.indexOf('image') === 0;
        var isAudio = isMedia && media.indexOf('audio') === 0;
        var isVideo = isMedia && media.indexOf('video') === 0;
        var mediaSrc = isMedia
          ? alKbUploadUrl('media') + '?kbId=' + encodeURIComponent(_kbup.search.kbId)
            + '&docId=' + encodeURIComponent(x.docId)
          : '';
        var thumb = '', player = '';
        if (isImg) {
          thumb = '<img class="kbmp-hit-thumb" alt="预览" loading="lazy" title="点击放大" data-kbup-thumb="' + esc(x.docId) + '" src="' + esc(mediaSrc) + '" />';
        } else if (isAudio) {
          player = '<audio class="kbmp-hit-player" controls preload="metadata" src="' + esc(mediaSrc) + '" title="' + esc(x.docName || '') + '"></audio>';
        } else if (isVideo) {
          player = '<video class="kbmp-hit-player" controls preload="metadata" src="' + esc(mediaSrc) + '" title="' + esc(x.docName || '') + '"></video>';
        }
        h += '<div class="kbmp-hit' + (isMedia ? ' kbmp-hit-media' : '') + '">'
          + '  <div class="kbmp-hit-body">'
          + '  <div class="kbmp-hit-head"><b>' + Number(x.score || 0).toFixed(3) + '</b> · '
          + esc(x.docName || '—') + ' · 第 ' + ((x.idx || 0) + 1) + ' 块 · ' + (x.chars || 0) + ' 字</div>'
          + '  <div class="kbmp-preview-text">' + esc(x.text || '') + '</div>'
          + (player ? '  <div class="kbmp-hit-playerwrap">' + player + '</div>' : '')
          + '  </div>'
          + thumb
          + '</div>';
      });
      out.innerHTML = h;
    }

    /** 点缩略图开大图（2026-10-11）：一枚临时覆盖层盖在面板上，点任意处收掉。
     *  不进 _kbup 状态——它是「看一眼就走」的东西，进了状态反而要回答「切 Tab/重检索时谁负责收」。
     *  文档块格的缩略图来自 _kbup.docs.kbId，检索测试的来自 _kbup.search.kbId；调用者传 kbId。 */
    function alKbManageOpenLightbox(docId, kbId) {
      var panel = _kbup.panel;
      if (!panel || !docId) return;
      if (panel.querySelector('.kbmp-lightbox')) return;
      var kb = kbId || _kbup.search.kbId || _kbup.docs.kbId;
      if (!kb) return;
      var ov = document.createElement('div');
      ov.className = 'kbmp-lightbox';
      var img = document.createElement('img');
      img.alt = '预览';
      img.src = alKbUploadUrl('media') + '?kbId=' + encodeURIComponent(kb)
        + '&docId=' + encodeURIComponent(docId);
      ov.appendChild(img);
      ov.addEventListener('click', function () {
        if (ov.parentNode) ov.parentNode.removeChild(ov);
      });
      panel.appendChild(ov);
    }

    /** 大图查看器开着时 Esc 先收它（与抽屉同一条纪律：一次按下只收最上面那层，不连面板一起关）。 */
    function alKbManageLightboxOpen() {
      return !!(_kbup.panel && _kbup.panel.querySelector('.kbmp-lightbox'));
    }

    function alKbManageCloseLightbox() {
      var ov = _kbup.panel && _kbup.panel.querySelector('.kbmp-lightbox');
      if (ov && ov.parentNode) ov.parentNode.removeChild(ov);
    }

    // ---------- 块级写侧的抽屉与三个动作（新增 / 编辑 / 删除块 + 全选批量删）----------
    //
    // 这四条都对着真端点（POST/PUT/DELETE chunks），没有一枚是摆设：写完一律走 alKbManageDocsAsk()
    // 整条重读一次（列表 + 选中篇的块 + base 计数），界面上的读数因此永远来自后端那一份，
    // 面板不自己拼「删了之后剩几块」那种第二套账（refreshBaseCounts 才是块数的唯一出处）。
    // 抽屉里的三态提示（添加并向量化 / 正文改了要重嵌 / 只改标签不重嵌）是给人看的预期，
    // 编辑保存后以回包那枚 reembedded 为准——两处各判就会有一处先漂。

    function alKbManageSplitTags(s) {
      var out = [];
      String(s || '').split(/[,，]/).forEach(function (t) {
        t = String(t || '').trim();
        if (t && out.indexOf(t) < 0) out.push(t);
      });
      return out;
    }

    function alKbManageDrawerVal(name) {
      var el = alKbUploadQs('[data-kbup-drawer="' + name + '"]');
      return el ? String(el.value || '') : '';
    }

    function alKbManageChunkByIdx(idx) {
      var n = Number(idx);
      return _kbup.docs.chunks.filter(function (c) { return c.idx === n; })[0] || null;
    }

    /** 打开抽屉：chunk 传一枚已加载的块＝编辑那一条（所属文档锁死、正文/标签预填）；
     *  传 null＝新增（所属文档可编辑并带 datalist，默认落到当前选中的那一篇）。origText 存一份正文
     *  只为把 hint 分成「改了正文」与「只改标签」两档——真正是否重嵌由后端比 payload 判。 */
    function alKbManageOpenDrawer(chunk) {
      _kbup.drawer.editing = chunk || null;
      _kbup.drawer.origText = chunk ? String(chunk.text || '') : '';
      var docEl = alKbUploadQs('[data-kbup-drawer="doc"]');
      var txtEl = alKbUploadQs('[data-kbup-drawer="text"]');
      var tagEl = alKbUploadQs('[data-kbup-drawer="tags"]');
      var titleEl = alKbUploadQs('[data-kbup-drawer="title"]');
      if (titleEl) titleEl.textContent = chunk ? ('编辑第 ' + (chunk.idx + 1) + ' 块') : '新增文档块';
      if (docEl) {
        var selDoc = _kbup.docs.list.filter(function (x) { return x.id === _kbup.docs.sel; })[0] || {};
        docEl.value = chunk ? (selDoc.name || '') : (selDoc.name || '');
        docEl.disabled = !!chunk;
      }
      if (txtEl) txtEl.value = chunk ? (chunk.text || '') : '';
      if (tagEl) tagEl.value = chunk ? (chunk.tags || []).join(', ') : '';
      _kbup.drawer.open = true;
      alKbManageUpdateHint();
      var root = alKbUploadQs('[data-kbup-drawer="root"]');
      if (root) { root.classList.add('open'); root.setAttribute('aria-hidden', 'false'); }
      var scrim = alKbUploadQs('[data-kbup="kbdr-scrim"]');
      if (scrim) scrim.classList.add('on');
    }

    function alKbManageCloseDrawer() {
      _kbup.drawer.open = false; _kbup.drawer.editing = null;
      var root = alKbUploadQs('[data-kbup-drawer="root"]');
      if (root) { root.classList.remove('open'); root.setAttribute('aria-hidden', 'true'); }
      var scrim = alKbUploadQs('[data-kbup="kbdr-scrim"]');
      if (scrim) scrim.classList.remove('on');
    }

    /** 三态提示 + 保存那颗的文案：新增／正文改了要重嵌／只改标签不重嵌。唯一读数是 fText 的现值。 */
    function alKbManageUpdateHint() {
      var editing = _kbup.drawer.editing;
      var t = alKbManageDrawerVal('text');
      var changed = !!editing && t !== _kbup.drawer.origText;
      var hint = alKbUploadQs('[data-kbup-drawer="hint"]');
      if (hint) {
        hint.className = 'kbmp-dhint' + (!editing || changed ? ' warn' : '');
        hint.textContent = t.length + ' 字。' + (!editing ? '保存时会为这段正文生成向量。'
          : changed ? '正文已改动，保存时会重新生成向量。' : '只改标签时不会重新生成向量。');
      }
      var save = alKbUploadQs('[data-kbup="kbdr-save"]');
      if (save) save.textContent = !editing ? '添加并向量化' : changed ? '保存并更新向量' : '保存';
    }

    /** 保存抽屉：新增走 POST（挑已有篇给 docId、写新标题给 docName），编辑走 PUT（按 idx 就地改）。
     *  成功后整条重读、按回包那枚 reembedded 说话；失败把后端那句原文递进 notice，一次都不重读。 */
    function alKbManageSaveDrawer() {
      var kb = _kbup.docs.kbId;
      var text = alKbManageDrawerVal('text').trim();
      var tags = alKbManageSplitTags(alKbManageDrawerVal('tags'));
      var urlEl = alKbUploadEl('url');
      var override = urlEl ? String(urlEl.value || '').trim() : '';
      if (!kb) { _kbup.docs.error = '先选一个知识库。'; alKbUploadPaintDocs(); return; }
      if (!text) { _kbup.docs.error = '正文不能为空——要清空请改用删除，别留一块什么都没有却占着计数。'; return; }
      var editing = _kbup.drawer.editing;
      var body = { kbId: kb, text: text, tags: tags };
      if (override) body.serverUrl = override;
      // 逐动词各写一枚字面量调用（而不是把 method 收成变量）：跨语言围栏按字面量钉「这条端点在 JS 里
      // 真被这样调」，变量名 method 在 JS 里读不到动词，那一格就退化成「chunks 被调过」——分不出新增与编辑。
      var req;
      if (editing) {
        body.docId = _kbup.docs.sel; body.idx = editing.idx;
        req = api('PUT', alKbUploadUrl('chunks'), body);
      } else {
        var title = alKbManageDrawerVal('doc').trim();
        if (!title) { _kbup.docs.error = '请填写所属文档——挑一篇已有的，或给它一个新标题由面板新建。'; return; }
        var ex = _kbup.docs.list.filter(function (d) { return d.name === title; })[0];
        if (ex) body.docId = ex.id; else body.docName = title;
        req = api('POST', alKbUploadUrl('chunks'), body);
      }
      _kbup.docs.busy = true; _kbup.docs.error = ''; alKbUploadPaintDocs();
      req.then(function (d) {
        if (editing && d && d.reembedded === false) toast('已保存（只改了标签，未重新生成向量）');
        else if (editing) toast('已保存，向量已更新');
        else toast('已添加');
        alKbManageCloseDrawer();
        return alKbManageDocsAsk();
      }, function (e) {
        _kbup.docs.error = (e && e.message) || (editing ? '编辑文档块失败' : '新增文档块失败');
        _kbup.docs.busy = false; alKbUploadPaintDocs();
      }).then(function () { _kbup.docs.busy = false; });
    }

    function alKbManageDeleteChunk(idx) {
      var c = alKbManageChunkByIdx(idx);
      var kb = _kbup.docs.kbId, docId = _kbup.docs.sel;
      if (!kb || !docId || !c) return;
      confirmDialog('删除第 ' + (c.idx + 1) + ' 块「' + String(c.text || '').slice(0, 40) + '…」？此操作不可恢复。')
        .then(function (ok) {
          if (!ok) return;
          _kbup.docs.busy = true; _kbup.docs.error = ''; alKbUploadPaintDocs();
          var body = { kbId: kb, docId: docId, idxs: [c.idx] };
          var urlEl = alKbUploadEl('url'); if (urlEl && urlEl.value.trim()) body.serverUrl = urlEl.value.trim();
          api('DELETE', alKbUploadUrl('chunks'), body).then(function (d) {
            toast('已删除 ' + ((d && d.deleted) || 0) + ' 块');
            return alKbManageDocsAsk();
          }, function (e) {
            _kbup.docs.error = (e && e.message) || '删除文档块失败';
            _kbup.docs.busy = false; alKbUploadPaintDocs();
          }).then(function () { _kbup.docs.busy = false; });
        });
    }

    function alKbManageBatchDelete() {
      var kb = _kbup.docs.kbId, docId = _kbup.docs.sel;
      var idxs = Object.keys(_kbup.docs.picks).map(Number);
      if (!kb || !docId || !idxs.length) return;
      confirmDialog('删除所选的 ' + idxs.length + ' 个文档块？此操作不可恢复。')
        .then(function (ok) {
          if (!ok) return;
          _kbup.docs.busy = true; _kbup.docs.error = ''; alKbUploadPaintDocs();
          var body = { kbId: kb, docId: docId, idxs: idxs };
          var urlEl = alKbUploadEl('url'); if (urlEl && urlEl.value.trim()) body.serverUrl = urlEl.value.trim();
          // 一次请求删一批（核心层按 id 精确删，不牵连其余块）：拆成 N 次单删时删到第 k 次失败就停在半删状态。
          api('DELETE', alKbUploadUrl('chunks'), body).then(function (d) {
            toast('已删除 ' + ((d && d.deleted) || idxs.length) + ' 块');
            _kbup.docs.picks = {};
            return alKbManageDocsAsk();
          }, function (e) {
            _kbup.docs.error = (e && e.message) || '删除所选失败';
            _kbup.docs.busy = false; alKbUploadPaintDocs();
          }).then(function () { _kbup.docs.busy = false; });
        });
    }

    // 全选只作用在「当前可见（已按关键词筛过）的块」上：勾选状态是纯前端的一层，
    // 与 chunkq 那把筛子同源——筛窄了再全选，删的就是筛出来那几块，不是整篇。
    function alKbManageVisibleIdxs() {
      var el = alKbUploadQs('[data-kbup-docs="chunkq"]');
      var q = String(el && el.value || '').trim().toLowerCase();
      return _kbup.docs.chunks.filter(function (c) {
        return !q || String(c.text || '').toLowerCase().indexOf(q) >= 0;
      }).map(function (c) { return c.idx; });
    }

    function alKbManageToggleAll(on) {
      alKbManageVisibleIdxs().forEach(function (i) {
        if (on) _kbup.docs.picks[i] = true; else delete _kbup.docs.picks[i];
      });
      alKbUploadPaintDocs();
    }

    /** 展开/收起一块的全文（2026-10-10 末轮，用户选「两行摘要 + 点开展开」）：
     *  默认两行是为了一屏能扫十几块——46 块整段铺开时一屏只有两三块，找块全靠滚。
     *  展开态按 idx 记在前端，不发请求（全文本来就在 chunks 里，只是没画出来）。
     *  切篇、切库、删块后由各自的空 chunks 一起清掉（见 alKbManageDocsPick / Open）。 */
    function alKbManageToggleExpand(idx) {
      var n = Number(idx);
      var ex = _kbup.docs.expanded || (_kbup.docs.expanded = {});
      if (ex[n]) delete ex[n]; else ex[n] = true;
      alKbUploadPaintDocs();
    }

    function alKbManageTogglePick(idx, on) {
      var i = Number(idx);
      if (on) _kbup.docs.picks[i] = true; else delete _kbup.docs.picks[i];
      alKbUploadPaintDocs();
    }
