    // ---------- 知识库管理面板（三 Tab 中的「导入文档」那一格 + 共用面板骨架）
    //
    // 2026-10-10 用户裁定："参数截图来改进知识库入库功能" ⇒ 面板从单一上传扩成三 Tab
    // （文档块 / 导入文档 / 检索测试）。骨架、Tab 切换、上传与预览都在这一片；
    // 「文档块」与「检索测试」两格住在 02c（同闭包内，函数声明提升可跨片互相调用）。
    //
    // 形状照搬 Qdrant 管理面板：`.qp-head/.qp-body/.qp-btn/.qp-close` 那套类名与「头部动作钮 +
    // 覆盖式出流 + Esc 关闭」的骨架都住在 style.css/16（那一块里唯一没照搬的是 .qp-foot：本面板
    // 自 2026-10-10 末轮起不挂尾注，理由见下面 alKbUploadBuild 里那一段）。
    // 宿主是整张画布弹窗的对话框壳子（.rf-canvas-modal 的 .modal-box），不是画布那一格：
    // 2026-10-10 用户裁定「kbup-panel 要覆盖在 rf-modal rf-canvas-modal 上面」——挂在 .rf-cv-body 时
    // 只盖住画布区，标题栏「Worker Agent Loop 画布」与那一排工具条（运行/平移/框选…）还露在面板上方。
    // 出流那一条同样承重：面板 absolute+inset:0 相对 .modal-box，宿主给上 position:relative；
    // 若在流里就是 .modal-box 那根 flex 列里多出来的一项（几何与实测写在 style.css/17，Tab 条在 18）。
    //
    // 后端为什么仍然落盘再扫（而不是内存里直接切块）：增量、剪枝、台账、先删旧向量再写新的那四条
    // 口径全仓只有一份，理由在 kb/upload.go 头部。面板因此只需要表单 + 文件框 + 正文粘贴 + 滑块。
    //
    // 三格初值取自画布上那颗节点的 workConfig 现值，提交也只送这几格——面板不回写那颗节点。
    // 这句话必须写在面板上：否则用户以为在这里改了目录，画布上那颗节点也跟着换了，而下一轮
    // 跑起来读的还是旧目录，静默且没有任何地方报错。
    var _kbup = {
      info: null, result: null, preview: null, error: '', busy: false, panel: null, tab: 'docs',
      // src：「导入文档」那一格的来源档（2026-10-11 用户裁定「来源二选一」）。'file'＝上传文件、
      // 'paste'＝粘贴正文，两档互斥：只显示当前那一档的字段，提交也只送当前那一档。
      // 为什么必须互斥而不是「两个都填就两个都发」：摊平成一排字段时，「文档标题只给粘贴那篇
      // 命名」「预览只切正文」「正文与文件其实会变成两篇」这三件事只能靠读代码才知道——
      // 界面把来源摆到明面上，这三件事就由界面结构自己说出来了，不必再写一段说明。
      src: 'file',
      // files：上传文件档「已选文档」那一栏的账本（2026-10-11 后续优化）。原生 file input 不能增删单枚，
      // 所以这里养一份 JS 数组，每枚是 {file, key}：key＝name:size:lastModified，用来去重。
      // 选/拖文件都往这一份里追加（不覆盖），渲染成可逐枚移除、可一键清空的列表——「增加其它文档」
      // 与「删掉/清空」都靠它；提交按这份发，圆点与来源切换也从这份读，不丢已选。
      files: [],
      // filter/chunkq 是两把纯前端筛子（左栏按标题筛篇、右栏在「已加载的块」里找关键词）——
      // 值只在 paint 时从 DOM 现读，不落 _kbup，免得和真正的读请求回包混成两套货币。
      // total 抄的是 listDocs 回包里那一份 base.chunkCount（唯一的块数出处），不在这栏自己求和。
      // picks 是「这一篇里勾掉了哪几块」的纯前端一层（键＝块 idx），全选/批量删靠它，切篇即清。
      docs:   { kbId: '', list: [], sel: '', chunks: [], error: '', busy: false, total: 0, picks: {}, page: 1, pageSize: 8, totalDocs: 0, unavail: false, refined: '', refinedBusy: false, refinedOpen: false },
      // drawer：编辑抽屉那一格的一次性会话。editing=null＝新增，非 null＝编辑那一条；origText 只为
      // 把提示分成「改了正文」与「只改标签」两档（真正是否重嵌由后端比 payload 判）。
      drawer: { open: false, editing: null, origText: '' },
      search: { kbId: '', query: '', hits: [], total: 0, error: '', busy: false },
      // qd：「库信息」格里那枚向量服务读数（2026-10-11）。info 是最近一次 /api/ai/qdrant/status
      // 回包（与主框架 12e 那份读数同源同端点，但各读各的——两格开合时机不同，共用一份只会
      // 互相画出对方的中间态）；busy 是在飞的那一次起/停，期间不接第二下。
      // 2026-10-12 同一格里开出三条一次性通道，各带自己的 busy（它们互不阻塞：探测不该挡住启停）：
      //   probe  只读连通性测试的回执（一个字都不写）；create 新建集合那张可展开表单；
      //   clear  清空确认那一格，name 非空＝这一格开着、正指着那一个集合。
      qd:     { info: null, busy: false, error: '',
                probe: { busy: false, data: null, error: '' },
                create: { open: false, busy: false, error: '' },
                clear: { name: '', busy: false, error: '' } },
      // 集合面（02d alKbManageCol*）：name 非空＝面板开着，盖在库信息格上。
      // 2026-10-12 这一面同时是「集合详情 + 向量点翻页浏览器」：
      //   detail/detailError/detailBusy  GET collection-detail 那一屏；
      //   offsets 是**游标栈**（第 N 项＝第 N 页要递的 offset，空串＝从头扫）——Qdrant 的游标是
      //   「看过的那一枚点 id」，不能由界面自己按 limit 算，算出来的那一发会整页跳过点；
      //   sel 勾选的那几枚点 id；payload 展开载荷的那几枚；size 每页条数（后端上限 50）；
      //   done 上一次删点的回执（只在勾选那一格说一次，动过勾选/翻页就退场）。
      qcol:   { name: '', q: '', list: [], error: '', busy: false,
                detail: null, detailError: '', detailBusy: false,
                nextOffset: '', scanned: 0, truncated: false,
                size: 20, offsets: [''], page: 0, sel: {}, payload: {}, done: '' }
    };

    function alKbUploadEl(name) {
      return _kbup.panel ? _kbup.panel.querySelector('[data-kbup="' + name + '"]') : null;
    }
    function alKbUploadVal(name) {
      var el = alKbUploadEl(name);
      return el ? String(el.value || '').trim() : '';
    }
    // 端点拼接的唯一出处：API_WORKER + 员工 id + /knowledge/ + kinds。围栏拿这四段去对
    // Go 侧路由表里的整条路径——写成两条完整字面量时，改前缀只会对上一半。
    function alKbUploadUrl(kind) {
      return API_WORKER + '/' + encodeURIComponent(alWid()) + '/knowledge/' + kind;
    }
    function alKbUploadMB(n) {
      var v = Number(n || 0) / 1048576;
      return (v >= 1 ? Math.round(v) : Math.round(v * 10) / 10) + 'MB';
    }
    // alKbUploadQs：面板内按任意选择器取一枚。alKbUploadEl 只按 data-kbup 拿值格，
    // 三 Tab 里还有 data-kbup-docs/-search/-doc 三套，各写一层 helper 就重复了。
    function alKbUploadQs(sel) { return _kbup.panel ? _kbup.panel.querySelector(sel) : null; }

    /** 骨架：第一次点开才建。画布每次重绘只重建 world 与侧栏，这块不在其列，所以复用同一份 DOM。
     *  宿主取整张弹窗的对话框壳子 .modal-box（不是画布那一格 .rf-cv-body）——面板要盖住标题栏与工具条。 */
    function alKbUploadBuild() {
      if (_kbup.panel) return _kbup.panel;
      var host = m.overlay.querySelector('.modal-box');
      var p = document.createElement('div');
      p.className = 'kbup-panel';
      p.innerHTML = ''
        // 头部按 index.html 顶栏那一条重排（2026-10-10 用户裁定「按 index.html 布局改，样式用主风格」）：
        // 标题 + 关闭（最右）。state 徽 / 读数 / 刷新按钮 2026-10-11 用户裁定从面板摘掉（信息沉进各格）。
        + '<header class="qp-head">'
        + '  <span class="qp-title">知识库管理</span>'
        + '  <span class="spacer"></span>'
        + '  <button class="qp-close" type="button" data-kbup="close" title="关闭（Esc）" aria-label="关闭">'
        + '    <svg class="i-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><line x1="4" y1="4" x2="12" y2="12"/><line x1="12" y1="4" x2="4" y2="12"/></svg>'
        + '  </button>'
        + '</header>'
        // Tab 条不再挂在面板级（横贯头顶）——2026-10-10 用户裁定按 index.html 那样：
        // 左栏「文档」通高，Tab 条挪进右栏（.kbmp-main）顶部，见 02c 的总壳。
        + '<div class="qp-body">'
        // 正文一层总壳（02c）：左栏「文档」常驻三格共用，右边才是随 Tab 显形的文档块/导入/检索。
        + alKbManageShellHTML()
        + '</div>'
        // 尾注那一块（「写进上传子目录 / 不改画布上那颗节点 / 首次建索引要几分钟」三行）自 2026-10-10
        // 末轮起不再出：用户红框圈掉了它。它原本要防的那种误解——「在这里改了目录，画布上那颗节点
        // 也跟着换了」——已经被上面那三格整体收起这件事本身消除了：面板没有一格能填「灌进哪儿」，
        // 就无从以为自己改的是节点。写一句已经不成立的承诺比不写更糟，所以整块摘掉而不是藏起来。
        // 2026-10-11 晚间用户裁定「框架布局照全局默认配置弹窗」：那张弹窗底部有一条通栏底栏
        // （.modal-foot：左提示/右按钮），面板照补一条——但只放一句不涉承诺的实话（去哪看状态），
        // 旧三行连同它们的说法仍然禁（Go 围栏与 e2e 双面钉着）。
        + '<footer class="kbmp-foot">'
        + '  <span class="kbmp-foot-hint">知识库的读写都落在当前绑定的向量库上；向量服务状态与集合清单见「库信息」页签。</span>'
        + '</footer>'
        + alKbManageDrawerHTML();
      host.appendChild(p);
      _kbup.panel = p;
      // 左栏拖动条要在 DOM 落定后才挂得上（02c 那条壳刚被拼进来）。
      alKbManageBindRailResizer(p);
      // dropzone 的拖拽与键盘事件走不了 click 委托，单独绑一次（dataset 旗防重复）。
      alKbUploadBindDropzone();
      // 委托而非逐个绑定：钮比上传那一族多了 Tab / 挑篇 / 删除 / 预览 / 检索 / 块级写侧，一套生命周期比 N 套省心。
      p.addEventListener('click', function (e) {
        var t = e.target.closest ? e.target.closest('[data-kbup],[data-kbup-tab],[data-kbup-src],[data-kbup-doc],[data-kbup-del],[data-kbup-edit],[data-kbup-delchunk],[data-kbup-more],[data-kbup-refined],[data-kbup-thumb],[data-kbup-preview],[data-kbup-page],[data-kbup-file-rm],[data-kbup-qcol]') : null;
        if (!t) return;
        if (t.hasAttribute('data-kbup-tab')) { alKbUploadSwitchTab(t.getAttribute('data-kbup-tab')); return; }
        if (t.hasAttribute('data-kbup-qcol')) { alKbManageColOpen(t.getAttribute('data-kbup-qcol')); return; }
        if (t.hasAttribute('data-kbup-src')) { alKbUploadSwitchSrc(t.getAttribute('data-kbup-src')); return; }
        if (t.hasAttribute('data-kbup-thumb')) { alKbManageOpenLightbox(t.getAttribute('data-kbup-thumb')); return; }
        if (t.hasAttribute('data-kbup-preview')) { alKbManageOpenLightbox(t.getAttribute('data-kbup-preview'), _kbup.docs.kbId); return; }
        if (t.hasAttribute('data-kbup-more')) { alKbManageToggleExpand(t.getAttribute('data-kbup-more')); return; }
        // 「知识点整理」那一块的展开/收起：状态只有一枚布尔（同一时刻只预览一篇，没有按块的 idx 维度）。
        if (t.hasAttribute('data-kbup-refined')) { _kbup.docs.refinedOpen = !_kbup.docs.refinedOpen; alKbUploadPaintDocs(); return; }
        if (t.hasAttribute('data-kbup-doc')) { alKbManageDocsPick(t.getAttribute('data-kbup-doc')); return; }
        if (t.hasAttribute('data-kbup-file-rm')) { alKbUploadRemoveFile(Number(t.getAttribute('data-kbup-file-rm'))); return; }
        if (t.hasAttribute('data-kbup-del')) {
          var delId = t.getAttribute('data-kbup-del');
          var delName = '';
          var delRow = _kbup.docs.list.filter(function (x) { return x.id === delId; })[0];
          if (delRow) delName = delRow.name || '';
          // 确认走页面内 confirmDialog（原生 confirm 会把 \n 之外的排版交给系统窗，与这套深色壳不同源）
          confirmDialog('确定删除「' + (delName || delId) + '」？\n这会一并删掉它的向量块、台账行与盘上源文件（如存在）。此操作不可恢复。')
            .then(function (ok) { if (ok) alKbManageDocsDelete(delId); });
          return;
        }
        if (t.hasAttribute('data-kbup-page')) {
          var np = Number(t.getAttribute('data-kbup-page'));
          if (np > 0) { _kbup.docs.page = np; alKbManageDocsAsk(); }
          return;
        }
        if (t.hasAttribute('data-kbup-edit')) { alKbManageOpenDrawer(alKbManageChunkByIdx(t.getAttribute('data-kbup-edit'))); return; }
        if (t.hasAttribute('data-kbup-delchunk')) { alKbManageDeleteChunk(t.getAttribute('data-kbup-delchunk')); return; }
        var act = t.getAttribute('data-kbup');
        if (act === 'close') alKbUploadClose();
        else if (act === 'dropzone') { var b = alKbUploadEl('files'); if (b) b.click(); }
        else if (act === 'submit') alKbUploadSubmit();
        else if (act === 'preview') alKbManagePreviewAsk();
        else if (act === 'docs-ask') alKbManageDocsAsk();
        else if (act === 'search-ask') alKbManageSearchAsk();
        else if (act === 'docs-add') alKbManageOpenDrawer(null);
        else if (act === 'docs-batch') alKbManageBatchDelete();
        else if (act === 'files-clear') { _kbup.files = []; var cb = alKbUploadEl('files'); if (cb) cb.value = ''; alKbUploadPaint(); }
        else if (act === 'kbdr-save') alKbManageSaveDrawer();
        else if (act === 'kbdr-x' || act === 'kbdr-cancel' || act === 'kbdr-scrim') alKbManageCloseDrawer();
        else if (act === 'qd-toggle') alKbManageQdrantToggle();
        else if (act === 'qd-refresh') alKbManageQdrantAsk();
        else if (act === 'qd-delcol') alKbManageQdrantDelCol(t.getAttribute('data-kbup-col'));
        else if (act === 'qd-copy') alKbManageQdrantCopy(t.getAttribute('data-kbup-copy'), t);
        else if (act === 'qd-probe') alKbManageQdrantProbe();
        else if (act === 'qd-newcol') alKbManageCreateToggle();
        else if (act === 'qd-create') alKbManageCreateSubmit();
        else if (act === 'qd-create-cancel') alKbManageCreateToggle(false);
        else if (act === 'qd-clear') alKbManageClearToggle(t.getAttribute('data-kbup-col'));
        else if (act === 'qd-clear-yes') alKbManageClearSubmit();
        else if (act === 'qd-clear-no') alKbManageClearToggle('');
        else if (act === 'col-back') alKbManageColBack();
        else if (act === 'col-search') alKbManageColSearch();
        else if (act === 'col-prev') alKbManageColPrev();
        else if (act === 'col-next') alKbManageColNext();
        else if (act === 'col-delpts') alKbManageColDelPoints();
        else if (act === 'col-payload') alKbManageColPayloadToggle(t.getAttribute('data-kbup-id'));
        else if (act === 'col-copyid') alKbManageColCopyId(t.getAttribute('data-kbup-id'), t);
      });
      // select 的 change 不走 click 委托：挑库、全选、逐块勾选得单独接一次；滑块 input 在 seed 里绑。
      p.addEventListener('change', function (e) {
        var t = e.target;
        if (!t || !t.getAttribute) return;
        if (t.getAttribute('data-kbup-docsk') === 'kb') { _kbup.docs.kbId = t.value; alKbManageDocsAsk(); }
        else if (t.getAttribute('data-kbup-searchk') === 'kb') { _kbup.search.kbId = t.value; alKbUploadPaintSearch(); }
        else if (t.getAttribute('data-kbup') === 'docs-all') { alKbManageToggleAll(!!t.checked); }
        else if (t.getAttribute('data-kbup') === 'col-all') { alKbManageColPickAll(!!t.checked); }
        else if (t.getAttribute('data-kbup-csize') === 'size') { alKbManageColSizeApply(); }
        else if (t.hasAttribute('data-kbup-ppick')) { alKbManageColPick(t.getAttribute('data-kbup-ppick'), !!t.checked, t); }
        else if (t.hasAttribute('data-kbup-pick')) { alKbManageTogglePick(t.getAttribute('data-kbup-pick'), !!t.checked); }
        else if (t.getAttribute('data-kbup') === 'files') { alKbUploadAddFilesFromInput(); }
      });
      // 前端筛子 + 抽屉正文：输入即重画当前那一栏 / 当前那一档提示，都不发请求。
      // 2026-10-11 用户裁定左侧文档列表加分页：filter 改走后端 LIKE 过滤，输入时重置到第 1 页再请求。
      p.addEventListener('input', function (e) {
        var t = e.target;
        if (!t || !t.getAttribute) return;
        var k = t.getAttribute('data-kbup-docs');
        if (k === 'filter') { _kbup.docs.page = 1; alKbManageDocsAsk(); }
        else if (k === 'chunkq') alKbUploadPaintDocs();
        else if (t.getAttribute('data-kbup-drawer') === 'text' || t.getAttribute('data-kbup-drawer') === 'tags') alKbManageUpdateHint();
      });
      // 样例面板的过滤框回车即搜（与点「搜索」同一入口）；keydown 不走 click/input 委托，单独接。
      // 新建集合与清空确认那两格同理回车即提交：它们都是「填完那一格就该走」的一次性表单，
      // 逼用户把视线挪回右上角去摸那枚钮，比少一次回车更费事。
      p.addEventListener('keydown', function (e) {
        var t = e.target;
        if (!t || !t.getAttribute) return;
        if (t.getAttribute('data-kbup-colq') === 'q' && e.key === 'Enter') {
          e.preventDefault();
          alKbManageColSearch();
        }
        if (e.key !== 'Enter') return;
        if (t.getAttribute('data-kbup-newcol') === 'name' || t.getAttribute('data-kbup-newcol') === 'dim') {
          e.preventDefault();
          alKbManageCreateSubmit();
        } else if (t.getAttribute('data-kbup-clear') === 'name') {
          e.preventDefault();
          alKbManageClearSubmit();
        }
      });
      return p;
    }

    /** 「导入文档」那一格（2026-10-11 来源二选一）：
     *  去处一句话 → 来源分段（上传文件 / 粘贴正文）→ **当前那一档**的字段
     *  → 两枚滑块（两档共用）→ 同名覆盖那句说明 → 主按钮一行。
     *
     *  为什么改成互斥两档——原状那四处错位，用户「会不会很难理解」问的就是它们：
     *    ① 文档标题：原来排在最上面、像给整批命名，实际只在粘贴正文时才推文件名；选了文件
     *       又填标题，那一格被后端静默丢掉（文件篇一律用原文件名）。现在它只活在粘贴档里。
     *    ② 正文：原来像备注区，实际会被包成一枚虚拟文件与选中的文件并列——两个都填＝两篇。
     *       两档互斥之后，「一次提交悄悄变两篇」这件事从结构上不再可能。
     *    ③ 预览切块：原来与「上传并入库」并肩，却只吃正文；选了文件点它只得到一句「先把正文
     *       粘进来」。现在它搬进粘贴档，紧挨着它所切的那一个框。
     *    ④ 「同名先删再写」原来是 checked+disabled 的勾选框——长成开关却是说明，用户第一反应
     *       是开关坏了。现在降格成一行 .kbmp-note，不再占用控件的形状。
     *  隐藏那一档的值**不提交**（提交按 _kbup.src 分两支取），但也不清空：切档时在另一枚
     *  分段钮上点一枚圆点，把「那边还有东西、这次不带它」说出来——清空是静默丢，带着走又是
     *  假承诺（两者都是让界面说的与做的分叉）。
     *
     *  data-kbup 名（path/name/url/title/text/files/max/overlap/submit/preview）与它们
     *  对应的 multipart 字段名全部原样保留——Go 围栏按 fd.append 的七枚字面与 handler 的
     *  FormValue 对齐、e2e 按这些钩子取元素，重排只动 DOM 形状，不动一个名字。
     *  数据目录/库名/向量库地址三格收进 data-kbup="kb-target" 里且**永远收起**（2026-10-10
     *  用户裁定「这些是取编辑节点的值就行。不要显示」）：灌进哪儿只认这颗节点编辑窗里配的
     *  那份。面板因此既不留可填的地方，也不留那一行只读摘要——摘要行与台账明细表那枚
     *  占位 div 一并按末轮用户红框摘掉（后者早在末轮就停止渲染，只剩一枚空 div 给 paint
     *  造了一个「有没有」的假依赖）。三格的值原样留在 DOM 里（上面三行刚按节点现值铺好）：提交、检索 override、块级写侧照旧从这三格读，链路一行不改。 */
    function alKbUploadPaneHTML() {
      return ''
        + '<div class="form">'
        + '  <div data-kbup="kb-target">'
        + '    <div class="kbmp-frow">'
        + '      <div class="form-group"><label>数据目录</label>'
        + '        <input class="input" type="text" data-kbup="path" placeholder="留空＝这个员工的工作目录" />'
        + '        <div class="al-hint" data-kbup="path-hint"></div></div>'
        + '      <div class="form-group"><label>库名</label>'
        + '        <input class="input" type="text" data-kbup="name" placeholder="留空＝上面那份目录本身" /></div>'
        + '    </div>'
        + '    <div class="form-group"><label>向量库地址</label>'
        + '      <input class="input" type="text" data-kbup="url" placeholder="留空＝全机默认那一个地址" /></div>'
        + '  </div>'
        + '  <div class="kbmp-srcnote">导入的内容写进这颗节点配的知识库——目录与库名取自节点配置，这里不改。</div>'
        + '  <div class="kbmp-srcseg">'
        + '    <button class="kbmp-srcbtn" type="button" data-kbup-src="file">上传文件'
        + '      <span class="kbmp-src-dot" data-kbup-srcdot="file" hidden'
        + '        title="这一档里还有已选的文件，切回来才会带它"></span></button>'
        + '    <button class="kbmp-srcbtn" type="button" data-kbup-src="paste">粘贴正文'
        + '      <span class="kbmp-src-dot" data-kbup-srcdot="paste" hidden'
        + '        title="这一档里还有正文没提交，切回来才会带它"></span></button>'
        + '  </div>'
        + '  <div data-kbup-grp="file">'
        + '    <div class="form-group"><label>选择文档</label>'
        // 2026-10-11 用户裁定：原生 file input 换成 n8n 深色款 dropzone（虚线框 + 上传图标 +
        // 「把文件拖到这里 / 或点击选择，可多选」）。input 本体退到 hidden 只作「选择框」的触发器，
        // 真正的账本是 _kbup.files 数组（选/拖都往里累加、可逐枚移除）——alKbUploadPicked /
        // submit 的 fd.append / e2e 的 setInputFiles 都走它；dropzone 把「拖进来」与「点开选择框」
        // 两件事画在明面上。同日再裁定：已选列表**住进 dropzone 里面**（选中后收起大图标换成
        // 一行小字提示 + 清空），「已选 N 个：逐枚点名」那行摘要删掉——列表本身就在眼前，再念一遍是复述。
        + '      <input class="input" type="file" multiple data-kbup="files" hidden />'
        + '      <div class="kbup-dropzone" data-kbup="dropzone" role="button" tabindex="0"'
        + '        aria-label="把文件拖到这里，或点击选择文件，可多选">'
        + '        <svg class="kbup-dz-icon" viewBox="0 0 24 24" width="26" height="26" aria-hidden="true">'
        + '          <path d="M12 15V4M12 4L7.5 8.5M12 4l4.5 4.5M5 20h14" fill="none" stroke="currentColor"'
        + '            stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>'
        + '        <div class="kbup-dz-title">把文件拖到这里</div>'
        + '        <div class="kbup-dz-sub">或点击选择，可多选 · 选过还能继续加</div>'
        + '        <div class="kbup-picked" data-kbup="file-picked"></div>'
        + '      </div>'
        + '      <div class="al-hint" data-kbup="file-hint"></div></div>'
        + '  </div>'
        + '  <div data-kbup-grp="paste">'
        + '    <div class="form-group"><label>文档标题</label>'
        + '      <input class="input" type="text" data-kbup="title" placeholder="这一篇落盘的文件名，没扩展名会补 .md" />'
        + '      <div class="al-hint" data-kbup="title-hint"></div></div>'
        + '    <div class="form-group"><label>正文</label>'
        + '      <textarea class="input" rows="7" data-kbup="text" placeholder="把一段内容粘在这里——它会落成一篇，文件名用上面的标题；「预览切块」只切这一格给你看，不写盘、不嵌入"></textarea></div>'
        + '    <div class="kbmp-row kbmp-row-inline">'
        + '      <button class="qp-btn" type="button" data-kbup="preview" title="只切「正文」那一格，不落盘、不嵌入、不连向量库">预览切块</button>'
        + '    </div>'
        + '  </div>'
        + '  <div class="kbmp-sliders">'
        + '    <div class="kbmp-slider"><label>每块最大字数</label>'
        + '      <div class="kbmp-srow"><input class="kbmp-range" type="range" min="100" max="2000" step="50" data-kbup="max" />'
        + '        <span class="kbmp-sval" data-kbup="max-label"></span></div></div>'
        + '    <div class="kbmp-slider"><label>块重叠字数</label>'
        + '      <div class="kbmp-srow"><input class="kbmp-range" type="range" min="0" max="500" step="10" data-kbup="overlap" />'
        + '        <span class="kbmp-sval" data-kbup="overlap-label"></span></div></div>'
        + '  </div>'
        + '  <div class="kbmp-row kbmp-submit-row">'
        + '    <span class="kbmp-note">同名文档已存在时，会先清除它的旧块再写入——这条链只有这一个行为，无需选择。</span>'
        + '    <button class="qp-btn qp-btn-primary" type="button" data-kbup="submit">上传并入库</button>'
        + '  </div>'
        + '</div>'
        + '<div class="qp-notice" data-kbup="notice"></div>'
        + '<div data-kbup="out"></div>'
        + '<div data-kbup="preview-out"></div>';
    }

    /** 开面板：先按那颗节点现值铺三格，再读一次环境与口径。读数没回来前面板就在，画「—」。 */
    function alKbUploadOpen(node) {
      if (!node) return;
      var cfg = alSafeObj(node.workConfig);
      var p = alKbUploadBuild();
      p.classList.add('active');
      // 初值取节点上那份而不是台账上那份：用户改了目录没点保存，也该灌他刚填的这一份
      // （与节点弹窗里那枚「扫描这个目录并入库」同一口径，两处各认一份就是两套货币）。
      alKbUploadEl('path').value = cfg.kbRootPath || '';
      alKbUploadEl('name').value = cfg.kbName || '';
      alKbUploadEl('url').value = cfg.kbServerUrl || '';
      // 「导入文档」那三格（目录/库名/地址）永远收起——2026-10-10 用户裁定「这些是取编辑
      // 节点的值就行。不要显示」：灌进哪儿只认这颗节点编辑窗里配的那份，面板不再提供
      // 第二个可填的地方。三格的值原样留在 DOM 里（上面三行刚按节点现值铺好）：
      // 提交、检索 override、块级写侧照旧从这三格读，链路一行不改。
      _kbup.result = null;
      _kbup.preview = null;
      _kbup.error = '';
      _kbup.tab = 'docs';
      // 来源档每次开面板都回到「上传文件」：面板不记住上一次用的是哪一档——记住的话，
      // 用户下次打开看到的是「粘贴正文」而自己其实是要传文件，那一次误提交就会灌进一篇
      // 以旧标题命名的空壳（正文格上一次已清空，只剩标题还在，后端会照收）。
      _kbup.src = 'file';
      // 已选文档列表每次开面板都清空：面板不记住上一批选了什么——记住的话下次打开看到一堆旧文件，
      // 那一次误提交就会把上一批也重传一遍（且界面上完全看不出是旧的）。
      _kbup.files = [];
      // 文档块与检索两格是「独立会话」：初值清空，用户切过去自己挑库；不抄三格那份目录，
      // 因为「节点上写的目录」与「此刻想查的那个库」是两码事——抄了就是让面板替用户猜。
      // expanded＝「点开了全文」那几块的 idx 集合（2026-10-10 末轮：默认两行摘要，一屏能扫十几块）。
      _kbup.docs = { kbId: '', list: [], sel: '', chunks: [], error: '', busy: false, total: 0, picks: {}, expanded: {}, unavail: false, refined: '', refinedBusy: false, refinedOpen: false };
      _kbup.drawer = { open: false, editing: null, origText: '' };
      _kbup.search = { kbId: '', query: '', hits: [], total: 0, error: '', busy: false };
      // 样例面板也复位：DOM 是复用的（上面 build 命中就直接返回那张旧面板），上一趟点开集合时
      // 挂给 .kbmp-info 的 hidden 会原样留在盘着的 DOM 上——不复位就是「重开面板整格还是黑的」。
      alKbManageColReset();
      alKbUploadPaint();
      alKbUploadAsk();
      document.addEventListener('keydown', alKbUploadOnKey, true);
    }

    function alKbUploadClose() {
      if (_kbup.panel) _kbup.panel.classList.remove('active');
      document.removeEventListener('keydown', alKbUploadOnKey, true);
    }

    function alKbUploadOnKey(e) {
      if (e.key !== 'Escape') return;
      // 面板已随画布弹窗一起离开文档：收掉绑定，这一次按下别拦截。
      if (!_kbup.panel || !document.body.contains(_kbup.panel)) { alKbUploadClose(); return; }
      // 大图查看器开着时 Esc 先收它（与抽屉同一条纪律：一次按下只收最上面那层）。
      if (alKbManageLightboxOpen()) { alKbManageCloseLightbox(); e.stopPropagation(); return; }
      // 抽屉开着时 Esc 先收抽屉（与遮罩那一下点击同一路），别让一次按下把整张面板连抽屉一起关掉。
      if (_kbup.drawer && _kbup.drawer.open) { alKbManageCloseDrawer(); e.stopPropagation(); return; }
      // Esc 归谁：只有画布弹窗仍是最上面那张 modal 时才接。节点配置弹窗叠在它上面
      // （判据就是 alMakeModal 自己那一个 isTop），那时按下该关掉上面那张，而不是把底下的
      // 面板收了、留一张弹窗盖着一片已经看不见的东西。
      if (!m.isTop(m.overlay)) return;
      // 截断冒泡：bindModals 在 document 冒泡阶段挂了「Esc 把所有 .modal 全关」，不截就一次
      // 按下关掉两层（与 Qdrant 面板同一坑）。
      e.stopPropagation();
      alKbUploadClose();
    }

    /** 读一次 GET 回包：环境就绪与否、库里已有的台账、上传口径、三枚滑块的现值，
     *  以及「这颗节点运行时读哪条台账」的绑定读数（后端按节点两格原话推，前端不自己猜第二遍）。 */
    function alKbUploadAsk() {
      var q = '?sourcePath=' + encodeURIComponent(alKbUploadVal('path'))
        + '&name=' + encodeURIComponent(alKbUploadVal('name'));
      return api('GET', alKbUploadUrl('bases') + q).then(function (d) {
        _kbup.info = d || null;
        _kbup.error = '';
      }, function (e) {
        _kbup.info = null;
        _kbup.error = (e && e.message) || '读知识库状态失败';
      }).then(alKbUploadPaint);
    }

    function alKbUploadPicked() {
      // 账本改从 _kbup.files 读（原生 file input 不能增删单枚，选/拖都累加进数组）。
      return (_kbup.files || []).map(function (x) { return x.file; });
    }
    // 文件体积按 B/KB/MB 三档展示（与 alKbUploadMB 同一份人话口径，但按单枚尺寸分档）。
    function alKbUploadFileSize(n) {
      var v = Number(n || 0);
      if (v < 1024) return v + ' B';
      var kb = v / 1024;
      if (kb < 1024) return (Math.round(kb * 10) / 10) + ' KB';
      var mb = kb / 1024;
      return (Math.round(mb * 10) / 10) + ' MB';
    }
    // 把一批 File 追加进 _kbup.files，按 key 去重（同名同尺寸同修改时间的只留第一枚）。
    // 选/拖都走这一枚：点 dropzone 选第二批不会把第一批冲掉，「增加其它文档」由此成立。
    function alKbUploadAddFiles(list) {
      if (!_kbup.files) _kbup.files = [];
      var seen = {};
      _kbup.files.forEach(function (x) { seen[x.key] = true; });
      for (var i = 0; i < list.length; i++) {
        var f = list[i];
        var key = f.name + ':' + f.size + ':' + (f.lastModified || 0);
        if (seen[key]) continue;
        seen[key] = true;
        _kbup.files.push({ file: f, key: key });
      }
    }
    // 移除已选列表里的某一枚（按当前数组下标定位，重画前不再动它，下标稳定）。
    function alKbUploadRemoveFile(idx) {
      if (!_kbup.files || idx < 0 || idx >= _kbup.files.length) return;
      _kbup.files.splice(idx, 1);
      alKbUploadPaint();
    }
    // file input 的 change：setInputFiles（e2e）或手选都走这里。读完即清空原生 input，
    // 账本只认 _kbup.files——否则「选过一批后再选一批」原生 input 会被覆盖而不是累加。
    function alKbUploadAddFilesFromInput() {
      var box = alKbUploadEl('files');
      if (box && box.files && box.files.length) alKbUploadAddFiles(box.files);
      if (box) box.value = '';
      alKbUploadPaint();
    }

    /** dropzone 的拖拽/键盘事件：click 委托够不着（drag 系不在 click 流里），只能逐个绑。
        账本仍是 hidden 的 file input——drop 落下的 FileList 直接赋给 input.files，
        后续 picked/submit/清空 全走原路，一行都不多养。 */
    function alKbUploadBindDropzone() {
      var p = _kbup.panel;
      if (!p || p.dataset.kbupDzBound === '1') return;
      p.dataset.kbupDzBound = '1';
      var dz = alKbUploadEl('dropzone'), box = alKbUploadEl('files');
      if (!dz || !box) return;
      dz.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); box.click(); }
      });
      ['dragenter', 'dragover'].forEach(function (n) {
        dz.addEventListener(n, function (e) {
          e.preventDefault(); e.stopPropagation();
          dz.classList.add('dragover');
        });
      });
      dz.addEventListener('dragleave', function (e) {
        // 移到子元素上不算离开，否则图标/文案三行之间晃一下就闪一次。
        if (dz.contains(e.relatedTarget)) return;
        dz.classList.remove('dragover');
      });
      dz.addEventListener('drop', function (e) {
        e.preventDefault(); e.stopPropagation();
        dz.classList.remove('dragover');
        var fl = e.dataTransfer && e.dataTransfer.files;
        if (fl && fl.length) alKbUploadAddFiles(fl);
        if (box) box.value = '';
        alKbUploadPaint();
      });
    }

    /** Tab 切换：只改 class 与 paint。唯一例外是「库信息」（2026-10-11）：切进去读一次实时
     *  状态——启动/停止那枚钮的面文案就是这份读数，读到旧的「运行中」用户就会按错方向，
     *  所以这一格宁可多发一枚 GET（一次状态读＝一次 TCP 探测，与主框架 Qdrant 面板同口径）。 */
    function alKbUploadSwitchTab(name) {
      _kbup.tab = name || 'docs';
      // 大图查看器是「检索测试」那一格的临时覆盖层：离开这一格就收掉，别让它悬在别的格上。
      alKbManageCloseLightbox();
      // 集合样例面板同理：它盖在「库信息」格上，切走这一格就该收（02c alKbManageColReset）。
      // 不收的话 hidden 换面那两枚标记没人摘，切回来还是上一趟点开的那一个集合。
      alKbManageColReset();
      // 首次进「文档块」时顺手补一次读列表：库下拉已由 paintList 填好，那一格只差一次 docs GET。
      // 带着旧错切进来也重读一次：上一趟可能是向量库没起（unavail 横幅还挂着），现在起好了——
      // 旧错只是「读的那一瞬间」的真话，不是这一格的常驻判词，切页签就该用新事实重说一遍。
      if (_kbup.tab === 'docs' && _kbup.docs.kbId
        && (!_kbup.docs.list.length || _kbup.docs.error || _kbup.docs.unavail)) alKbManageDocsAsk();
      if (_kbup.tab === 'info') alKbManageQdrantAsk();
      alKbUploadPaint();
    }

    /** 来源切档（上传文件 ⇄ 粘贴正文）。只改 _kbup.src 并重画，**不动任何一档里已填的值**：
     *  切一下就把用户粘了半天的一段字清掉，代价远大于「那边还留着点东西」。
     *  留着的东西不算数也不瞒着——那枚圆点就是为它摆的（见 alKbUploadPaintSrc）。
     *  预览结果一并清掉：它是另一档那一格的形状，跨档留着就成了「预览的与我眼前的不一样」。 */
    function alKbUploadSwitchSrc(name) {
      _kbup.src = (name === 'paste') ? 'paste' : 'file';
      _kbup.error = '';
      _kbup.preview = null;
      alKbUploadPaint();
    }

    /** 上传并入库。multipart 只能裸 fetch（api() 只发 JSON），所以信封在这里自己拆。 */
    function alKbUploadSubmit() {
      if (_kbup.busy) return;
      var src = _kbup.src || 'file';
      var files = (src === 'file') ? alKbUploadPicked() : [];
      // 三句前置拦截都只拦**当前那一档**：后端对零文件/零正文/有正文无标题各有一句 400，
      // 但那一趟是白跑的往返。措辞不复述后端那句——两处各写一遍就会有一处先漂移。
      if (src === 'file' && !files.length) {
        _kbup.error = '还没有选文件：把文件拖进上面那个框，或点它挑几个。';
        alKbUploadPaint();
        return;
      }
      if (src === 'paste' && !alKbUploadVal('text')) {
        _kbup.error = '「正文」那一格还是空的——把要入库的内容粘进去。';
        alKbUploadPaint();
        return;
      }
      if (src === 'paste' && !alKbUploadVal('title')) {
        _kbup.error = '粘贴正文要有「文档标题」：这一篇落盘的文件名由它推，留空就没法命名。';
        alKbUploadPaint();
        return;
      }
      var fd = new FormData();
      // 只带当前那一档。**另一档的值留在 DOM 里（切回去还在），但这一次不带**：
      // 「两个都填＝悄悄变两篇」正是最看不懂的那一处，界面既已互斥，提交就必须跟着互斥，
      // 否则就变成「界面说不带你、实际带你走了」——与那枚假开关同一类谎。
      if (src === 'file') {
        for (var i = 0; i < files.length; i++) fd.append('files', files[i]);
      } else {
        fd.append('title', alKbUploadVal('title'));
        fd.append('text', alKbUploadVal('text'));
      }
      // 五枚共用字段名与 handler 里 FormValue 的字面同源（围栏对齐）；留空就发空串，
      // 缺省由后端那条链推——前端不拦，否则「面板说能留空、按钮却拦着」就是两套口径。
      fd.append('sourcePath', alKbUploadVal('path'));
      fd.append('name', alKbUploadVal('name'));
      fd.append('serverUrl', alKbUploadVal('url'));
      fd.append('maxChars', alKbUploadVal('max'));
      fd.append('overlapChars', alKbUploadVal('overlap'));
      _kbup.busy = true;
      _kbup.error = '';
      _kbup.result = null;
      alKbUploadPaint();
      fetch(alKbUploadUrl('uploads'), { method: 'POST', body: fd })
        .then(function (res) {
          return res.text().then(function (txt) { return { status: res.status, txt: txt }; });
        })
        .then(function (r) {
          var j = null;
          try { j = JSON.parse(r.txt); } catch (err) { throw new Error('回包不是 JSON（HTTP ' + r.status + '）'); }
          if (!j || j.ok !== true) throw new Error((j && j.message) || '上传入库失败');
          return j.data || {};
        })
        .then(function (d) {
          _kbup.result = d;
          // 传完清空选择与正文，以及已选列表：留着下一次点按钮会把同一批再传一遍，而界面上看着像传了新东西。
          var box = alKbUploadEl('files');
          if (box) box.value = '';
          var tx = alKbUploadEl('text'); if (tx) tx.value = '';
          _kbup.files = [];
          // 上传成功后自动刷新左侧常驻文档列表：用户不必手动点「刷新文档列表」就能看到刚灌进去的篇目。
          return alKbUploadAsk().then(function () { return alKbManageDocsAsk(); });
        })
        .catch(function (e) { _kbup.error = (e && e.message) || '上传入库失败'; })
        .then(function () { _kbup.busy = false; alKbUploadPaint(); });
    }

    /** 预览切块：纯 CPU，不落盘、不嵌入、不连向量库。改滑块后想立刻看见块数变化的那一条路。 */
    function alKbManagePreviewAsk() {
      var text = alKbUploadVal('text');
      if (!text) {
        _kbup.preview = null;
        // 这一枚钮现在就站在正文那一格下面（2026-10-11 来源二选一），所以「预览切的是哪一格」
        // 已由位置说出去了，这里只需说清还差什么：把正文粘进来。
        _kbup.error = '「正文」那一格还是空的——把内容粘进去再预览。';
        alKbUploadPaint();
        return;
      }
      var body = { text: text };
      var mx = alKbUploadVal('max'); if (mx) body.maxChars = Number(mx);
      var ov = alKbUploadVal('overlap'); if (ov) body.overlapChars = Number(ov);
      _kbup.busy = true; _kbup.error = ''; alKbUploadPaint();
      api('POST', alKbUploadUrl('preview'), body).then(function (d) {
        _kbup.preview = d || { total: 0, chunks: [] };
      }, function (e) {
        _kbup.preview = null;
        _kbup.error = (e && e.message) || '预览失败';
      }).then(function () { _kbup.busy = false; alKbUploadPaint(); });
    }

    function alKbUploadPaint() {
      var info = _kbup.info, pol = (info && info.upload) || {};
      // （state 徽 / 读数 / 刷新按钮已 2026-10-11 从面板摘掉，环境就绪与否由各格内部提示与上传口径文案承载。）
      // Tab 条 active 类由这里刷；三格里只有当前那格 display:flex，其余 display:none（CSS 18 定义）。
      if (_kbup.panel) {
        var tabs = _kbup.panel.querySelectorAll('[data-kbup-tab]');
        for (var i = 0; i < tabs.length; i++) {
          tabs[i].classList.toggle('active', tabs[i].getAttribute('data-kbup-tab') === _kbup.tab);
        }
        var panes = _kbup.panel.querySelectorAll('[data-kbup-pane]');
        for (var j = 0; j < panes.length; j++) {
          panes[j].classList.toggle('active', panes[j].getAttribute('data-kbup-pane') === _kbup.tab);
        }
      }
      // 目标三格永远收起（2026-10-10 用户裁定「取编辑节点的值就行，不要显示」）：UI 上一格都不露脸，
      // 值仍只从这三格（path/name/url）读——提交、检索 override、块级写侧全靠它们，链路一行不改。
      var tg = alKbUploadEl('kb-target');
      if (tg) tg.style.display = 'none';
      // 三枚滑块的初值与读数：Config 是唯一出处（chunk / search），抄字面量就有第二个尺子。
      alKbUploadSeedSliders();
      alKbUploadPaintSrc();
      var ph = alKbUploadEl('path-hint');
      if (ph) ph.textContent = pol.defaultSourcePath
        ? '这一格留空时灌进：' + pol.defaultSourcePath
        : '这一格留空时本该灌进这个员工的工作目录，但现在读不到那一个——请在这里手工填一份目录。';
      var fh = alKbUploadEl('file-hint');
      if (fh) fh.textContent = pol.exts && pol.exts.length
        ? '认 ' + pol.exts.join(' / ') + '，文本单篇不超过 ' + alKbUploadMB(pol.maxBytes)
          + '、图片/音视频不超过 ' + alKbUploadMB(pol.mediaMaxBytes)
          + '；文件写进「数据目录」下的 ' + pol.subDir + '/ 再整目录扫。'
        : '上传口径还没读到——重新打开面板会再读一次。';
      var box = alKbUploadEl('files');
      // accept 只是文件选择框的过滤提示，收不收仍由后端那一条白名单判（同一份 exts）。
      if (box && pol.exts && pol.exts.length) box.setAttribute('accept', pol.exts.join(','));
      // 已选文档列表（2026-10-11 用户裁定：住进 dropzone 里面）：原生 input 隐了，选了哪几枚、
      // 能不能逐枚移除/一键清空都得在这里说出来。「已选 N 个：逐枚点名」那行摘要删掉——
      // 条目本身就在眼前，再念一遍是复述；头部只留一枚「清空」与一行「还能继续加」的小字。
      // dropzone 带 has-files 旗时由 CSS 收起大图标与两行大字（17 分片）。
      var fp = alKbUploadEl('file-picked');
      var dzEl = alKbUploadEl('dropzone');
      if (fp && dzEl) {
        var files = _kbup.files || [];
        dzEl.classList.toggle('has-files', files.length > 0);
        if (!files.length) {
          fp.innerHTML = '';
        } else {
          var head = '<div class="kbup-picked-head">'
            + '<span class="kbup-picked-hint">已选 ' + files.length + ' 个 · 还能拖进来或点击空白处继续加</span>'
            + '<button class="kbup-picked-clear" type="button" data-kbup="files-clear" title="移除全部已选文件">清空</button>'
            + '</div>';
          var items = '<ul class="kbup-filelist">';
          files.forEach(function (x, i) {
            items += '<li class="kbup-fileitem">'
              + '<span class="kbup-file-name" title="' + esc(x.file.name) + '">' + esc(x.file.name) + '</span>'
              + '<span class="kbup-file-size">' + alKbUploadFileSize(x.file.size) + '</span>'
              + '<button class="kbup-file-rm" type="button" data-kbup-file-rm="' + i + '" title="移除这一枚">移除</button>'
              + '</li>';
          });
          items += '</ul>';
          fp.innerHTML = head + items;
        }
      };
      var notice = alKbUploadEl('notice');
      if (notice) notice.textContent = _kbup.error
        || (info && info.ready !== true ? ((info.reason || '环境未就位') + '（现在传上去也只会被退回）') : '');
      // 主按钮的禁用与面文案归 alKbUploadPaintSrc（面文案随来源档变，两处各写一遍就会漂）。
      var pv = alKbUploadEl('preview');
      if (pv) { pv.disabled = _kbup.busy; pv.textContent = _kbup.busy ? '处理中…' : '预览切块'; }
      alKbUploadPaintResult();
      alKbUploadPaintPreview();
      alKbUploadPaintBases();
      alKbUploadPaintDocs();
      alKbUploadPaintSearch();
      alKbUploadPaintInfo();
      // 样例面板的显形跟着状态走，收在这一次 paint 的尾部：DOM 复用 + 三处复位（切 Tab / 重开 /
      // 点返回）都只改 _kbup.qcol，谁也不许自己去摸那两枚 hidden——两个出口就会有一处先漂。
      alKbManageColPaint();
    }

    /** 三枚滑块的现值与初值：只在没被用户动过时才回填，动过就保留（否则拖动会被刷新覆盖）。 */
    function alKbUploadSeedSliders() {
      var chunk = (_kbup.info && _kbup.info.chunk) || {};
      var srch = (_kbup.info && _kbup.info.search) || {};
      var setSlider = function (sel, val, labelSel, fmt) {
        var el = alKbUploadQs(sel); if (!el) return;
        if (el.getAttribute('data-touched') !== '1' && val !== undefined && val !== null) el.value = String(val);
        var lb = alKbUploadQs(labelSel);
        if (lb) lb.textContent = el.value !== '' ? fmt(el.value) : '（未填＝用配置现值 ' + fmt(val) + '）';
      };
      setSlider('[data-kbup="max"]', chunk.maxChars, '[data-kbup="max-label"]', function (v) { return v + ' 字'; });
      setSlider('[data-kbup="overlap"]', chunk.overlapChars, '[data-kbup="overlap-label"]', function (v) { return v + ' 字'; });
      setSlider('[data-kbup-search="topk"]', srch.topK, '[data-kbup-search="topk-label"]', function (v) { return v + ' 条'; });
      setSlider('[data-kbup-search="floor"]', srch.minScore, '[data-kbup-search="floor-label"]', function (v) {
        // 拖到 0：显式不设门槛（后端 SearchFloor(present=true,0)=哨兵）。这句话要说清，
        // 否则用户会以为拖到最左＝用配置里那 0.7 的门槛，症状与"资料明明灌了、还是召不回"完全同形。
        return Number(v) === 0 ? '0（不设门槛）' : Number(v).toFixed(2);
      });
      // 滑块一动就打上"被拖过"旗：下一次 paint 不许再抄 Config 覆盖它，否则"改了滑块、刷新一次又跳回 600"。
      if (_kbup.panel && !_kbup.panel.dataset.kbmpSliderBound) {
        _kbup.panel.dataset.kbmpSliderBound = '1';
        ['[data-kbup="max"]', '[data-kbup="overlap"]', '[data-kbup-search="topk"]', '[data-kbup-search="floor"]']
          .forEach(function (sel) {
            var el = alKbUploadQs(sel);
            if (el) el.addEventListener('input', function () { el.setAttribute('data-touched', '1'); alKbUploadPaint(); });
          });
      }
    }

    /** 来源两档的显隐与主按钮面文案（2026-10-11）：选中哪档就只显示哪档的字段。
     *  另一档里还有内容时，在**那一枚**分段钮上点一枚圆点——「那边还有东西、这次不带它」
     *  必须看得见，否则「填了却没生效」与「压根没填」在界面上完全同形，而前者是静默丢数据。
     *  圆点只给非当前档：当前档有内容是当然的事，给它点一枚反而像在报警。 */
    function alKbUploadPaintSrc() {
      var src = _kbup.src || 'file';
      var segs = (_kbup.panel ? _kbup.panel.querySelectorAll('[data-kbup-src]') : []);
      for (var i = 0; i < segs.length; i++) {
        var on = segs[i].getAttribute('data-kbup-src') === src;
        segs[i].classList.toggle('active', on);
        segs[i].setAttribute('aria-pressed', on ? 'true' : 'false');
      }
      var has = { file: alKbUploadPicked().length > 0, paste: !!alKbUploadVal('text') };
      ['file', 'paste'].forEach(function (k) {
        var g = alKbUploadQs('[data-kbup-grp="' + k + '"]');
        if (g) g.style.display = (k === src) ? '' : 'none';
        var dot = alKbUploadQs('[data-kbup-srcdot="' + k + '"]');
        if (dot) dot.hidden = !(has[k] && k !== src);
      });
      var th = alKbUploadEl('title-hint');
      if (th) th.textContent = (src === 'paste')
        ? '这一篇落盘的文件名就由它推：填「产品手册」就存成 产品手册.md'
        : '';
      var btn = alKbUploadEl('submit');
      if (btn) {
        btn.disabled = !!_kbup.busy;
        btn.textContent = _kbup.busy ? '入库中…' : (src === 'paste' ? '粘贴并入库' : '上传并入库');
      }
    }

    function alKbUploadPaintResult() {
      var out = alKbUploadEl('out');
      if (!out) return;
      if (_kbup.busy) { out.innerHTML = '<div class="al-test-loading">入库中：逐篇切块再逐条嵌入，文档多要几分钟。</div>'; return; }
      var d = _kbup.result;
      if (!d) { out.innerHTML = ''; return; }
      // 计数行与节点弹窗里那枚「扫描这个目录并入库」共用同一个函数（alKbIngestSummary），
      // 面板只在它后面补两行只有上传才有得说的：这批落到哪几个文件名、向量此刻在哪台上。
      var html = alKbIngestSummary(d);
      var w = d.written || [];
      html += '<div class="al-hint">这次写下 ' + w.length + ' 份：' + (esc(w.join('、')) || '—') + '</div>';
      var b = d.base || {};
      html += '<div class="al-hint">向量写到了：' + esc(b.serverUrl || '—') + '</div>';
      out.innerHTML = html;
    }

    function alKbUploadPaintPreview() {
      var out = alKbUploadEl('preview-out');
      if (!out) return;
      var pv = _kbup.preview;
      if (!pv) { out.innerHTML = ''; return; }
      var list = pv.chunks || [];
      var h = '<div class="al-hint">预览切了 <b>' + (pv.total || 0) + '</b> 块（这只是当前滑块下的形状，不写盘、不嵌入）：</div>';
      h += '<div class="kbmp-preview">';
      list.forEach(function (c) {
        h += '<div class="kbmp-preview-row"><span class="kbmp-preview-idx">#' + (c.idx + 1) + '</span>'
          + '<span class="kbmp-preview-chars">' + (c.chars || 0) + ' 字</span>'
          + '<div class="kbmp-preview-text">' + esc(c.text || '') + '</div></div>';
      });
      out.innerHTML = h + '</div>';
    }

    /** 两格「知识库」下拉的 options 与节点绑定：options 的唯一出处是 info.bases，两格共用同一份，
     *  两处各拼一份就会出现「文档块里 3 个库、检索里 2 个」那种永远对不齐的账面。
     *  名字里那个 list 已随台账明细表一起摘掉（2026-10-10 末轮用户红框）——这一格现在只做
     *  「把下拉同步到台账、把节点绑定钉死」，不再渲染任何一张表。 */
    function alKbUploadPaintBases() {
      var bases = (_kbup.info && _kbup.info.bases) || [];
      // 节点绑定（2026-10-10 用户裁定「节点有的就用节点配置的数据，不用再在面板上显示切换」）：
      // 后端按节点配置推出来了那一条台账（info.node.base）就把两格下拉直接绑上去并收起切换器，
      // 文档块跟着自动读那份列表；没推出来（节点没配/数据根没接线/那份台账还没建）才保留下拉
      // 让用户自己挑——那是回落档，不是第二种口径。
      var nd = (_kbup.info && _kbup.info.node) || null;
      var bindId = (nd && nd.base && nd.base.id) || '';
      var dwrap = alKbUploadQs('[data-kbup-docsk="pick"]');
      if (dwrap) dwrap.style.display = bindId ? 'none' : '';
      var swrap = alKbUploadQs('[data-kbup-searchk="pick"]');
      if (swrap) swrap.style.display = bindId ? 'none' : '';
      // 下拉同步：文档块 / 检索测试两格各自要挑库。保留用户已经选的那一枚（若仍在列表里）；
      // 有节点绑定时绑定的那枚赢——切换器都已收起，留着旧值就是画两套账。
      ['[data-kbup-docsk="kb"]', '[data-kbup-searchk="kb"]'].forEach(function (sel) {
        var el = alKbUploadQs(sel); if (!el) return;
        var keep = el.value;
        var opts = '<option value="">（先选一个库）</option>';
        bases.forEach(function (b) { opts += '<option value="' + esc(b.id) + '">' + esc(b.name || b.id) + '</option>'; });
        el.innerHTML = opts;
        if (bindId && bases.some(function (b) { return b.id === bindId; })) {
          el.value = bindId;
          if (sel.indexOf('docsk') >= 0) {
            // 只在真换了库时拉一次列表：paintList 每帧都会跑到，无条件 ask 就是自问自答的死循环。
            if (_kbup.docs.kbId !== bindId) { _kbup.docs.kbId = bindId; alKbManageDocsAsk(); }
          } else {
            _kbup.search.kbId = bindId;
          }
          return;
        }
        if (keep && bases.some(function (b) { return b.id === keep; })) el.value = keep;
      });
    }
