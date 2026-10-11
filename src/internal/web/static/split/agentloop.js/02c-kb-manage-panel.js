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
        + '    <label class="kbmp-df">所属文档<input class="input" type="text" data-kbup-drawer="doc" list="kbmpDocListOpts" /></label>'
        + '    <datalist id="kbmpDocListOpts"></datalist>'
        + '    <label class="kbmp-df">正文<textarea class="input" rows="13" data-kbup-drawer="text"></textarea></label>'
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

    /** 「库信息」那一格（2026-10-11 用户裁定新增）：只读展示两样——向量服务器地址端口、
     *  数据目录(kbRootPath)。值由 paint 填：节点单独配了就用节点那份，没配就回落后端默认值
     *  （serverUrl＝全机默认向量库地址；dir＝员工工作目录）。前端不重推任何领域规则，
     *  只把「实际会用到谁」如实说出来，并附一句「哪样是节点配的、哪样是默认的」说明。
     *  这两项不是新增的可填出处——面板与节点共用同一份读数，这里只是把那两份现成的读数亮出来。
     *  同日追加（用户红框：这一格缺了主框架 Qdrant 管理面板里那份信息）：向量服务状态 +
     *  启动/停止一枚钮（在应答时面文是「停止」，没在应答时是「启动」——同一枚钮按状态换面，
     *  两个动作都对着 12e 那套真端点，不是摆设）+ 集合清单表（集合/状态/向量维度/点数，
     *  后端已把「知识库在用」的旗标好，这里只排出来）。 */
    function alKbManageInfoPaneHTML() {
      return ''
        + '<div class="kbmp-info">'
        + '  <div class="kbmp-info-row"><span class="kbmp-info-k">向量服务器地址端口</span>'
        + '    <span class="kbmp-info-v" data-kbup-info="server"></span></div>'
        + '  <div class="kbmp-info-row"><span class="kbmp-info-k">数据目录 (kbRootPath)</span>'
        + '    <span class="kbmp-info-v" data-kbup-info="dir"></span></div>'
        + '  <div class="kbmp-info-note" data-kbup-info="note"></div>'
        + '  <div class="kbmp-info-row kbmp-svc-row"><span class="kbmp-info-k">向量服务</span>'
        + '    <span class="kbmp-info-v" data-kbup-info="svc"></span>'
        + '    <span class="kbmp-info-actions">'
        + '      <button class="qp-btn qp-btn-primary" type="button" data-kbup="qd-toggle">启动</button>'
        + '      <button class="qp-btn" type="button" data-kbup="qd-refresh" title="重新读一次状态">刷新</button>'
        + '    </span></div>'
        + '  <div class="kbmp-info-note" data-kbup-info="svc-note"></div>'
        + '  <div data-kbup-info="cols"></div>'
        + '</div>'
        // 集合样例面板（2026-10-11 用户裁定：点集合名看前几条向量点样例）：与上面那枚 .kbmp-info
        // **同层**互斥（hidden 换面，不新开一层弹窗），带 ← 返回 与过滤框。
        // 它原本嵌在 .kbmp-info 里面，而换面靠的正是给 .kbmp-info 挂 hidden——父节点一藏，
        // 连「← 返回」一起没了影，点集合名就成了整格全黑（2026-10-11 用户截图）。
        + '<div class="kbmp-colpanel" data-kbup-info="colpanel" hidden>'
        + '  <div class="kbmp-col-head">'
        + '    <button class="qp-btn" type="button" data-kbup="col-back">← 返回</button>'
        + '    <span class="kbmp-col-title" data-kbup-info="col-title"></span>'
        + '    <input class="input kbmp-col-q" type="text" data-kbup-colq="q"'
        + '      placeholder="按内容 / 篇名 / 文档ID 过滤，回车或点「搜索」" />'
        + '    <button class="qp-btn" type="button" data-kbup="col-search">搜索</button>'
        + '  </div>'
        + '  <div class="kbmp-col-note" data-kbup-info="col-note"></div>'
        + '  <div class="kbmp-col-list" data-kbup-info="col-list"></div>'
        + '</div>';
    }

    /** 库信息格填充：节点配值（path/url 两格在 alKbUploadOpen 已按节点现值铺好、虽 display:none 但值仍在）
     *  优先，回落后端 info.upload 的默认值（serverUrl / defaultSourcePath）与 info.node.sourcePath。
     *  下半段是向量服务读数（_kbup.qd.info，GET /api/ai/qdrant/status 回包）：状态一句话、
     *  启动/停止那枚钮按 reachable 换面、集合表照抄回包——前端不自己判「该不该能点」，
     *  「该不该代停」的判据住在后端 StopAny（映像名闸），拒绝时那句话原样递进 svc-note。 */
    function alKbUploadPaintInfo() {
      var serverEl = alKbUploadQs('[data-kbup-info="server"]');
      var dirEl = alKbUploadQs('[data-kbup-info="dir"]');
      var noteEl = alKbUploadQs('[data-kbup-info="note"]');
      if (!serverEl || !dirEl) return;
      var nodeUrl = alKbUploadVal('url');
      var nodeDir = alKbUploadVal('path');
      var info = _kbup.info || {};
      var up = info.upload || {};
      var defUrl = up.serverUrl || '';
      var defDir = up.defaultSourcePath || (info.node && info.node.sourcePath) || '';
      serverEl.textContent = nodeUrl || defUrl || '—';
      dirEl.textContent = nodeDir || defDir || '—';
      var parts = [];
      // 2026-10-11 用户裁定：说明行只在节点**单独配置了**覆盖值时才说话——两行读数上方
      // 已经把默认值原样摆出来了，再补一句「未单独配置，用的是默认值」是复述，按默认值显示就行。
      if (nodeUrl) parts.push('向量库地址：节点单独配置了 ' + nodeUrl + '（不是全机默认 ' + (defUrl || '—') + '）');
      if (nodeDir) parts.push('数据目录：节点单独配置了 ' + nodeDir + '（不是回落值 ' + (defDir || '—') + '）');
      if (noteEl) noteEl.textContent = parts.join('；');
      alKbUploadPaintQdrant();
    }

    /** 向量服务那一行 + 集合表。只照抄回包的旗子（reachable/owned/version/pid/collections），
     *  措辞与主框架 12e 的 qdrantStateText 同一档，但不共享代码——两份各在各的闭包里，
     *  强行共享要把状态跨闭包递，比各抄一遍更容易漂。2026-10-11 起「停止」对不是本程序拉起的
     *  实例也真的停（后端 StopAny：netstat 反查 + 映像名闸），所以那一态把「可代停」说在明处。 */
    function alKbUploadPaintQdrant() {
      var svcEl = alKbUploadQs('[data-kbup-info="svc"]');
      var noteEl = alKbUploadQs('[data-kbup-info="svc-note"]');
      var colsEl = alKbUploadQs('[data-kbup-info="cols"]');
      var btn = alKbUploadQs('[data-kbup="qd-toggle"]');
      var qd = _kbup.qd || {};
      var d = qd.info;
      if (btn) {
        btn.disabled = !!qd.busy;
        btn.textContent = qd.busy ? '处理中…' : (d && d.reachable === true ? '停止' : '启动');
      }
      var refresh = alKbUploadQs('[data-kbup="qd-refresh"]');
      if (refresh) refresh.disabled = !!qd.busy;
      if (svcEl) {
        if (!d) svcEl.textContent = qd.busy ? '读取中…' : '还没读到状态';
        else if (d.reachable === true) {
          var ver = d.version ? ' v' + d.version : '';
          svcEl.textContent = '运行中' + ver + (d.owned === true
            ? (d.pid ? '，本程序拉起（PID ' + d.pid + '）' : '，本程序拉起')
            : '，不是本程序拉起的（点「停止」可代停）');
        } else svcEl.textContent = '已停止';
      }
      if (noteEl) {
        // 一次性动作错误优先亮出来（代停被拒 / 400 环境没就位都从这走），否则亮后端那句
        // 「为什么连不上」，再并上「上一次为什么退」——两格都能空，凑成一段人话。
        var msg = qd.error || (d && d.reason) || '';
        if (d && d.exitReason) msg = msg ? msg + ' 上一次退出：' + d.exitReason : '上一次退出：' + d.exitReason;
        noteEl.textContent = msg;
      }
      if (!colsEl) return;
      var cols = (d && d.collections) || [];
      var h;
      if (!d || d.reachable !== true) {
        h = '<div class="kbmp-qempty">没有在应答时读不到集合清单——先把它起来，或看上面那句原因。</div>';
      } else if (!cols.length) {
        h = '<div class="kbmp-qempty">地址在应答，但库里还没有任何集合。第一次检索（或在面板里灌一次目录）会建出第一个。</div>';
      } else {
        h = '<table class="kbmp-qtable"><thead><tr>'
          + '<th>集合</th><th>状态</th><th>向量维度</th><th>点数</th><th></th>'
          + '</tr></thead><tbody>';
        cols.forEach(function (c) {
          h += '<tr><td><span class="kbmp-qname" data-kbup-qcol="' + esc(c.name || '') + '"'
            + ' title="点开看这个集合里的前几条向量点样例">' + esc(c.name || '') + '</span>'
            + (c.active === true ? ' <span class="kbmp-qflag">知识库在用</span>' : '') + '</td>'
            + '<td>' + esc(c.status || '') + '</td>'
            + '<td>' + (c.vectorSize ? c.vectorSize : '—') + '</td>'
            + '<td>' + (c.pointsCount === undefined || c.pointsCount === null ? '—' : c.pointsCount) + '</td>'
            // 在用的那一个不画钮：后端 DeleteCollection 也闸着它，前端不给入口省得点了一脸 400。
            + '<td>' + (c.active === true ? '' : '<button class="qp-btn" type="button" data-kbup="qd-delcol" data-kbup-col="' + esc(c.name || '') + '">删除</button>') + '</td></tr>';
        });
        h += '</tbody></table>';
      }
      // innerHTML 只在内容真变了时才写：一次动作前后两次 paint 会把同一张表连写两遍，
      // 集合行一多就是用户看见的那一下「闪」（2026-10-11）。
      if (colsEl.__kbupLast !== h) {
        colsEl.innerHTML = h;
        colsEl.__kbupLast = h;
      }
    }

    /** 读一次向量服务状态。失败不弹错：info 落 null，那一格按「还没读到状态」画，
     *  下一次切进这一格/点刷新会再问——与主框架 12e 同一口径（不加常驻轮询）。 */
    function alKbManageQdrantAsk() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      return api('GET', '/api/ai/qdrant/status').then(function (d) {
        _kbup.qd.info = d || null;
        _kbup.qd.error = '';
      }, function () {
        _kbup.qd.info = null;
      }).then(alKbUploadPaintInfo);
    }

    /** 启动/停止一枚钮：面文由 paint 按 reachable 换，这里只按**当时的读数**选动词——
     *  在应答就停、没在应答就起。动作回包就是动作之后的读数，一次往返直接画对；
     *  失败把原话递进 svc-note 就收——失败时端口上还是原来那一个，手上的读数仍是真的，
     *  不再补读一次状态：那次多余的读加 busy 前后两次 paint 会让集合表连画几遍，
     *  正是用户看见的「会闪」（2026-10-11）。 */
    function alKbManageQdrantToggle() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      if (_kbup.qd.busy) return;
      var action = (_kbup.qd.info && _kbup.qd.info.reachable === true) ? 'stop' : 'start';
      _kbup.qd.busy = true;
      _kbup.qd.error = '';
      alKbUploadPaintInfo();
      api('POST', '/api/ai/qdrant/' + action, {}).then(function (d) {
        _kbup.qd.info = d || null;
        _kbup.qd.error = '';
      }, function (e) {
        _kbup.qd.error = (e && e.message) || (action === 'start' ? '启动失败' : '停止失败');
      }).then(function () {
        _kbup.qd.busy = false;
        alKbUploadPaintInfo();
      });
    }

    /** 删一个未使用集合：名字取自集合表那一行的 data-kbup-col，原话 confirm 后递 POST；
     *  回包就是删完之后的读数，一次往返直接画对（与 start/stop 同一口径）。
     *  在用的集合后端也闸着拒（Local.DeleteCollection），但前端根本不给它画钮。 */
    function alKbManageQdrantDelCol(name) {
      if (!_kbup.qd || _kbup.qd.busy) return;
      name = String(name || '');
      if (!name) return;
      if (!window.confirm('确定删除集合「' + name + '」？其中的向量数据会一并清掉，此操作不可恢复。')) return;
      _kbup.qd.busy = true;
      _kbup.qd.error = '';
      alKbUploadPaintInfo();
      api('POST', '/api/ai/qdrant/collection-delete', { name: name }).then(function (d) {
        _kbup.qd.info = d || null;
        _kbup.qd.error = '';
      }, function (e) {
        _kbup.qd.error = (e && e.message) || '删除集合失败';
      }).then(function () {
        _kbup.qd.busy = false;
        alKbUploadPaintInfo();
      });
    }

    /** 集合样例面板（2026-10-11 用户裁定：点集合名看前几条向量点样例，带返回与搜索）。
     *  数据入口 GET /api/ai/qdrant/collection-points（纯读，q 为子串过滤）：默认取前 5 条、
     *  搜索时最多 20 条——「top5」是用户点的那个数，搜索放宽是因为只给 5 条匹配没法用。
     *  面板盖在库信息格上（hidden 换面，不新开一层弹窗）；「← 返回」回库信息格并重读状态，
     *  集合表因此总能画着删完/停完之后的最新读数。 */
    function alKbManageColOpen(name) {
      if (!_kbup.qcol) _kbup.qcol = { name: '', q: '', list: [], error: '', busy: false };
      name = String(name || '').trim();
      if (!name) return;
      _kbup.qcol = { name: name, q: '', list: [], error: '', busy: false };
      alKbManageColAsk(5);
    }

    function alKbManageColSearch() {
      var st = _kbup.qcol;
      if (!st || !st.name || st.busy) return;
      var el = alKbUploadQs('[data-kbup-colq="q"]');
      st.q = el ? String(el.value || '').trim() : '';
      alKbManageColAsk(20);
    }

    /** 样例面板回到「没开」那一档：这里只清状态，两枚 hidden 由 alKbUploadPaint 尾部那一次
     *  alKbManageColPaint 收（DOM 与状态只有一个同步点）。切 Tab 与重开面板都必须调它——
     *  面板 DOM 是复用的（02b 的 build 命中就原样返回），不清的话上一次点开的集合会一直盖在
     *  库信息格上，而库信息格那一层的 hidden 也没人替用户摘掉。 */
    function alKbManageColReset() {
      _kbup.qcol = { name: '', q: '', list: [], error: '', busy: false };
    }

    function alKbManageColBack() {
      alKbManageColReset();
      alKbManageColPaint();
      // 回到库信息格顺手重读一次状态：面板开着的这段时间里集合可能被删/服务可能被停，
      // 让表格自己画最新读数，不给用户留一个「要再点一次刷新」的尾巴。
      alKbManageQdrantAsk();
    }

    function alKbManageColAsk(limit) {
      var st = _kbup.qcol;
      st.busy = true;
      st.error = '';
      alKbManageColPaint();
      var url = '/api/ai/qdrant/collection-points?name=' + encodeURIComponent(st.name)
        + '&limit=' + limit
        + (st.q ? '&q=' + encodeURIComponent(st.q) : '');
      return api('GET', url).then(function (d) {
        st.list = (d && d.samples) || [];
        st.error = '';
      }, function (e) {
        st.list = [];
        st.error = (e && e.message) || '读集合样例失败';
      }).then(function () {
        st.busy = false;
        alKbManageColPaint();
      });
    }

    function alKbManageColPaint() {
      var st = _kbup.qcol || { name: '', q: '', list: [], error: '', busy: false };
      var info = alKbUploadQs('.kbmp-info');
      var panel = alKbUploadQs('[data-kbup-info="colpanel"]');
      if (!panel) return;
      var on = !!st.name;
      if (info) info.hidden = on;
      panel.hidden = !on;
      if (!on) return;
      var title = alKbUploadQs('[data-kbup-info="col-title"]');
      if (title) title.textContent = '集合「' + st.name + '」· 向量点样例';
      var note = alKbUploadQs('[data-kbup-info="col-note"]');
      if (note) {
        note.textContent = st.busy ? '读取中…'
          : (st.error
            || (st.list.length
              ? (st.q ? '匹配到 ' + st.list.length + ' 条（按扫描顺序取，不足再放宽过滤词）'
                     : '按库里顺序取前 ' + st.list.length + ' 条')
              : ''));
      }
      var listEl = alKbUploadQs('[data-kbup-info="col-list"]');
      if (!listEl) return;
      if (st.busy) { listEl.innerHTML = '<div class="kbmp-qempty">读取中…</div>'; return; }
      if (st.error) { listEl.innerHTML = '<div class="kbmp-qempty">' + esc(st.error) + '</div>'; return; }
      if (!st.list.length) {
        listEl.innerHTML = '<div class="kbmp-qempty">'
          + (st.q ? '没有匹配这个过滤词的向量点。' : '这个集合里还没有向量点（空集合）。')
          + '</div>';
        return;
      }
      var h = '';
      st.list.forEach(function (s) {
        h += '<div class="kbmp-scard"><div class="kbmp-scard-head">'
          + '<span class="kbmp-scard-src" title="' + esc(s.sourceName || '') + '">' + esc(s.sourceName || '（无篇名）') + '</span>'
          + '<span class="kbmp-scard-meta">#' + (s.chunkIdx === undefined || s.chunkIdx === null ? '?' : s.chunkIdx)
          + (s.media ? ' · ' + esc(s.media) : '') + '</span>'
          + '</div><div class="kbmp-scard-text">' + esc(s.text || '') + '</div></div>';
      });
      listEl.innerHTML = h;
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
      if (!keepNotice) _kbup.docs.error = '';
      alKbUploadPaintDocs();
      if (!kb || !docId) return;
      // fromAsk=true 时不在这里单独收一次 paint，而是把这一串 promise **返回给调用者**：
      // Ask 链尾那一次 paint 会等 chunks 真回来才跑（否则它跑在 GET 之前、画一帧空态，而块正文永远补不上）。
      // 独立点选（fromAsk=false）仍由这里收——那时没有上层在等。
      return api('GET', alKbUploadUrl('chunks') + '?kbId=' + encodeURIComponent(kb) + '&docId=' + encodeURIComponent(docId))
        .then(function (d) { _kbup.docs.chunks = (d && d.chunks) || []; _kbup.docs.unavail = false; },
              function (e) { _kbup.docs.error = (e && e.message) || '读取块正文失败'; _kbup.docs.unavail = true; })
        .then(function () { if (!fromAsk) alKbUploadPaintDocs(); });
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
      detail.innerHTML = g;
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
      if (!confirm('删除第 ' + (c.idx + 1) + ' 块「' + String(c.text || '').slice(0, 40) + '…」？此操作不可恢复。')) return;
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
    }

    function alKbManageBatchDelete() {
      var kb = _kbup.docs.kbId, docId = _kbup.docs.sel;
      var idxs = Object.keys(_kbup.docs.picks).map(Number);
      if (!kb || !docId || !idxs.length) return;
      if (!confirm('删除所选的 ' + idxs.length + ' 个文档块？此操作不可恢复。')) return;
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
