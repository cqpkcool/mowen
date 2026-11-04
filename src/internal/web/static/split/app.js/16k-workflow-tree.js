  // ==================================================== 工作流左栏：任意目录树 + 右键菜单
  //
  // 第 18 轮之后「新建」改走弹出选择窗 + 基本信息窗；用户 2026-11-04 裁定：左栏是目录树（可建任意
  // 分类层级，工作流挂在分类之下），一切操作走右键菜单，新建工作流不再弹窗、直接在右栏铺两节点画布。
  // 这片只管「左栏树 + 右键菜单 + 目录的就地增改」；右栏编辑器（含两节点画布）仍住在 16f，
  // 节点属性（简历/招聘源）仍住在 16j。三片拼进同一个 IIFE，所以都能互相调到。
  //
  // 拆分理由同 16j：16f 已顶到千行围栏（repo_size_fence_test.go），再往里加树形 + 菜单就撞闸。

  // 目录树当前搜索过滤词（小写）；非空时只渲染命中的目录与叶子，并强制展开使其可见。
  var wfTreeFilter = '';

  // 目录图标（复用 .rf-pal-ico 描边画法，颜色由 --cv-muted 给）。
  var FOLDER_SVG = '<svg class="rf-pal-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>';

  /** 按 id 在 wfFolders 里找目录；找不到返回 null。 */
  function wfFolderById(id) {
    for (var i = 0; i < wfFolders.length; i++) if (wfFolders[i].id === id) return wfFolders[i];
    return null;
  }
  /** 按 id 在 wfWfs 里找工作流；找不到返回 null。 */
  function wfWfById(id) {
    for (var i = 0; i < wfWfs.length; i++) if (wfWfs[i].id === id) return wfWfs[i];
    return null;
  }
  /** 目录在树中的深度（根层 0）。 */
  function wfFolderDepth(id) {
    var d = 0, f = wfFolderById(id);
    while (f && f.parentId) { d++; f = wfFolderById(f.parentId); }
    return d;
  }

  /** 把工作流列表渲染成目录树：目录按 parentId 任意层级嵌套，工作流按 folderId 挂在对应目录之下。
   *  同层目录在前、工作流在后；各自沿用后端下发顺序（created_at 升序）。折叠态记在 box._wfCollapsed（按 id），
   *  跨重绘保留。空盘（既没目录也没工作流）给一句右键引导，与「读不出来」是两回事。 */
  function wfRenderTreeInto(box) {
    if (!box._wfCollapsed) box._wfCollapsed = {};
    if (!box._wfBound) { wfBindWfTreeMenu(box); box._wfBound = true; }
    if (!wfFolders.length && !wfWfs.length) {
      box.innerHTML = '<div class="wf-tempty">右键空白处可新建分类或工作流</div>';
      return;
    }
    // 目录按 parentId 分组；同层目录顺序沿用 wfFolders 既有顺序（后端 created_at 升序）。
    var byParent = {};
    wfFolders.forEach(function (f) { (byParent[f.parentId || ''] = byParent[f.parentId || ''] || []).push(f); });
    // 工作流按 folderId 分组（空 = 根层）。
    var wfByFolder = {};
    wfWfs.forEach(function (w) { (wfByFolder[w.folderId || ''] = wfByFolder[w.folderId || ''] || []).push(w); });

    // 过滤态：目录命中（自身名或任一后代命中）才显示，叶子按名命中。先算每枚目录是否该显。
    function leafHit(w) { return wfTreeFilter ? ((w.name || '').toLowerCase().indexOf(wfTreeFilter) >= 0) : true; }
    function folderHit(f) {
      if (!wfTreeFilter) return true;
      if ((f.name || '').toLowerCase().indexOf(wfTreeFilter) >= 0) return true;
      var kids = byParent[f.id] || [];
      for (var i = 0; i < kids.length; i++) if (folderHit(kids[i])) return true;
      var ws = wfByFolder[f.id] || [];
      for (var j = 0; j < ws.length; j++) if (leafHit(ws[j])) return true;
      return false;
    }

    var html = '';
    (function renderLevel(parentId, depth) {
      var folders = (byParent[parentId] || []).filter(folderHit);
      var wfs = (wfByFolder[parentId] || []).filter(leafHit);
      folders.forEach(function (f) {
        var collapsed = !!box._wfCollapsed['f:' + f.id];
        // 过滤态强制展开，否则命中子项会被父层收起藏住。
        var open = wfTreeFilter ? true : !collapsed;
        var pad = 8 + depth * 14;
        html += '<div class="wf-trow wf-tfolder' + (open ? ' wf-topen' : '') + '" data-ftype="folder" data-fid="' + esc(f.id) + '" style="padding-left:' + pad + 'px">';
        html += '<span class="wf-tcaret' + (open ? ' wf-tcaret-open' : '') + '">' + CARET_SVG + '</span>';
        html += '<span class="wf-tico">' + FOLDER_SVG + '</span>';
        html += '<span class="wf-tname">' + esc(f.name) + '</span></div>';
        if (open) renderLevel(f.id, depth + 1);
      });
      wfs.forEach(function (w) {
        var active = wfEdit && wfEdit.id === w.id ? ' wf-tsel' : '';
        var dot = w.enabled ? '<span class="wf-tdot on"></span>' : '<span class="wf-tdot off"></span>';
        // 文件树式叶子：名字为主，触发方式只在「自动」时给一枚小标签（手动/自动这一档必须看得见——
        // 「自动投递简历」每小时真去投，界面得有一格写着）。cron / 上次状态不挤在列表行里，进编辑器看。
        var tag = w.trigger === 'auto' ? '<span class="wf-ttag">自动</span>' : '';
        // 叶子比同层目录再缩一档，让文件名与目录名错开一列。
        var pad = 8 + depth * 14 + 14;
        html += '<div class="wf-trow wf-tleaf' + active + '" data-ftype="leaf" data-id="' + esc(w.id) +
          '" data-fid="' + esc(w.folderId || '') + '" data-name="' + esc((w.name || '').toLowerCase()) + '" style="padding-left:' + pad + 'px">';
        html += '<span class="wf-tcaret leaf"></span>' + dot;
        html += '<span class="wf-tname">' + esc(w.name || '未命名') + '</span>';
        html += tag + '</div>';
      });
    })('', 0);
    box.innerHTML = html;

    // 目录行：整行点一下切折叠（目录不可「打开」，展开即看子项）。
    box.querySelectorAll('.wf-tfolder').forEach(function (r) {
      r.addEventListener('click', function () {
        var fid = r.getAttribute('data-fid');
        // 过滤态下点击不收起（已被强制展开，收了就看不到命中项）。
        if (wfTreeFilter) return;
        box._wfCollapsed['f:' + fid] = !box._wfCollapsed['f:' + fid];
        wfRenderTreeInto(box);
      });
    });
    // 叶子行：点一下打开这条工作流（正在内联重命名时输入框自己吞点击，不触发选中）。
    box.querySelectorAll('.wf-tleaf').forEach(function (r) {
      r.addEventListener('click', function (e) {
        if (e.target && e.target.tagName === 'INPUT') return;
        wfSelectWf(r.getAttribute('data-id'));
      });
    });
    var q = $('#wfWfSearch');
    if (q && q.value) wfFilterTree(q.value);
  }

  /** 按名称过滤目录树：命中叶子显示、其所在目录链强制展开；清空则按折叠记忆还原。
   *  实现上只置过滤词再重绘（wfRenderTreeInto 会按 wkTreeFilter 过滤并强制展开）。 */
  function wfFilterTree(kw) {
    wfTreeFilter = (kw || '').toLowerCase().trim();
    var box = document.getElementById('wfWfList');
    if (box) wfRenderTreeInto(box);
  }

  /** 左栏右键菜单：空白处 / 目录行 / 工作流行 三类目标，菜单条目各不相同，统一走 mowenCtxOpen。
   *  复用共用右键菜单（app.js/01b 的 mowenCtxOpen），不在本片另起一份——那套「什么时候收起」四条腿
   *  是承重部分，自己另写必先在收起那一条上漂开（能力自检 / 文件面板的教训）。 */
  function wfBindWfTreeMenu(box) {
    box.addEventListener('contextmenu', function (e) {
      var folderRow = e.target.closest ? e.target.closest('.wf-tfolder') : null;
      var leafRow = e.target.closest ? e.target.closest('.wf-tleaf') : null;
      var items;
      if (folderRow) {
        var f = wfFolderById(folderRow.getAttribute('data-fid'));
        items = [
          { act: 'newsub', label: '在此新建子分类' },
          { act: 'newwf', label: '在此新建工作流' },
          { sep: true },
          { act: 'rename', label: '重命名' },
          { act: 'del', label: '删除分类', del: true },
          { sep: true },
          { act: 'reload', label: '刷新' }
        ];
        e.preventDefault();
        e.stopPropagation();
        mowenCtxOpen(e.clientX, e.clientY, items, function (act) { wfTreeCtxRun(act, { folder: f }); });
      } else if (leafRow) {
        var w = wfWfById(leafRow.getAttribute('data-id'));
        items = [
          { act: 'open', label: '打开' },
          { act: 'rename', label: '重命名' },
          { act: 'del', label: '删除工作流', del: true },
          { sep: true },
          { act: 'reload', label: '刷新' }
        ];
        e.preventDefault();
        e.stopPropagation();
        mowenCtxOpen(e.clientX, e.clientY, items, function (act) { wfTreeCtxRun(act, { wf: w }); });
      } else {
        items = [
          { act: 'newfolder', label: '新建分类' },
          { act: 'newwf', label: '新建工作流' },
          { sep: true },
          { act: 'reload', label: '刷新' }
        ];
        e.preventDefault();
        e.stopPropagation();
        mowenCtxOpen(e.clientX, e.clientY, items, function (act) { wfTreeCtxRun(act, { folder: null }); });
      }
    });
  }

  /** 右键菜单统一分发：目标（目录 / 工作流 / 空白处）留在闭包里，这一层只认 act。 */
  function wfTreeCtxRun(act, ctx) {
    if (act === 'newfolder') return wfCreateFolderInline(null);
    if (act === 'newsub') return wfCreateFolderInline(ctx.folder ? ctx.folder.id : null);
    if (act === 'newwf') return wfNewWf(ctx.folder ? ctx.folder.id : '');
    if (act === 'reload') return wfLoadWfs().catch(fail);
    if (ctx.folder) {
      if (act === 'rename') return wfRenameFolderInline(ctx.folder);
      if (act === 'del') return wfDeleteFolderConfirm(ctx.folder);
    }
    if (ctx.wf) {
      if (act === 'open') return wfSelectWf(ctx.wf.id);
      if (act === 'rename') return wfRenameWfInline(ctx.wf);
      if (act === 'del') return wfDeleteWfConfirm(ctx.wf);
    }
  }

  /** 就地新增目录：在树的恰当位置插一枚输入框（父目录之下 / 根层顶部），回车提交、Esc 取消。
   *  不弹窗——与「新建工作流不弹窗」同一裁定。parentId 空 = 根层。 */
  function wfCreateFolderInline(parentId) {
    var box = $('#wfWfList');
    if (!box) return;
    if (box.querySelector('.wf-tinput-row')) return; // 已经有在建输入框，避免叠多个
    var row = document.createElement('div');
    row.className = 'wf-trow wf-tinput-row';
    var pad = 8 + (parentId ? (wfFolderDepth(parentId) + 1) : 0) * 14;
    row.style.paddingLeft = pad + 'px';
    var input = document.createElement('input');
    input.className = 'wf-tinput';
    input.placeholder = '分类名称';
    row.appendChild(input);
    box.appendChild(row);
    input.focus();
    var done = false;
    function commit() {
      if (done) return;
      var name = input.value.trim();
      if (!name) { row.remove(); return; }
      done = true;
      api('POST', '/api/ai/workflows/folders', { name: name, parentId: parentId || '' }).then(function () {
        return wfLoadWfs();
      }).catch(function (e) { fail(e); });
    }
    function cancel() {
      if (done) return;
      done = true;
      row.remove();
    }
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); commit(); }
      else if (e.key === 'Escape') { e.preventDefault(); cancel(); }
    });
    // 失焦即取消（点了别处就算放弃这条新建）；已提交/已取消则不再动。
    input.addEventListener('blur', function () {
      if (done) return;
      // 延迟一拍，让「回车提交」先把 done 置位，再判失焦。
      setTimeout(function () { if (!done) cancel(); }, 0);
    });
  }

  /** 就地重命名目录：把目录名那枚 span 换成输入框，回车提交、Esc 取消。 */
  function wfRenameFolderInline(folder) {
    var box = $('#wfWfList');
    if (!box || !folder) return;
    var row = box.querySelector('.wf-tfolder[data-fid="' + folder.id + '"]');
    if (!row) return;
    var nameSpan = row.querySelector('.wf-tname');
    if (!nameSpan) return;
    var input = document.createElement('input');
    input.className = 'wf-tinput';
    input.value = folder.name;
    nameSpan.replaceWith(input);
    input.focus();
    input.select();
    var done = false;
    function commit() {
      if (done) return;
      var name = input.value.trim();
      if (!name || name === folder.name) { wfRenderTreeInto(box); return; }
      done = true;
      api('PUT', '/api/ai/workflows/folders/' + folder.id, { name: name }).then(function () {
        return wfLoadWfs();
      }).catch(function (e) { fail(e); });
    }
    function cancel() { if (!done) { done = true; wfRenderTreeInto(box); } }
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); commit(); }
      else if (e.key === 'Escape') { e.preventDefault(); cancel(); }
    });
    input.addEventListener('blur', function () { if (!done) setTimeout(function () { if (!done) commit(); }, 0); });
  }

  /** 就地重命名工作流：未落库的新建改内存里的 wfEdit.name；已落库走 PUT 更新。 */
  function wfRenameWfInline(wf) {
    var box = $('#wfWfList');
    if (!box || !wf) return;
    var row = box.querySelector('.wf-tleaf[data-id="' + wf.id + '"]');
    if (!row) return;
    var nameSpan = row.querySelector('.wf-tname');
    if (!nameSpan) return;
    var input = document.createElement('input');
    input.className = 'wf-tinput';
    input.value = wf.name || '';
    nameSpan.replaceWith(input);
    input.focus();
    input.select();
    var done = false;
    function commit() {
      if (done) return;
      var name = input.value.trim();
      if (!name) { wfRenderTreeInto(box); return; }
      done = true;
      // 正编辑着这条：先改内存，省一次往返，保存时一并落库。
      if (wfEdit && wfEdit.id === wf.id) {
        wfEdit.name = name;
        var nm = $('#wfName'); if (nm) nm.value = name;
        wfRenderTreeInto(box);
        return;
      }
      api('PUT', '/api/ai/workflows/' + wf.id, { name: name }).then(function () {
        return wfLoadWfs();
      }).catch(function (e) { fail(e); });
    }
    function cancel() { if (!done) { done = true; wfRenderTreeInto(box); } }
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); commit(); }
      else if (e.key === 'Escape') { e.preventDefault(); cancel(); }
    });
    input.addEventListener('blur', function () { if (!done) setTimeout(function () { if (!done) commit(); }, 0); });
  }

  /** 删除目录：非空（还有子目录或工作流）后端会 400 点名，这里只确认 + 调接口。 */
  function wfDeleteFolderConfirm(folder) {
    if (!folder) return;
    confirmDialog('确定删除分类「' + folder.name + '」？（非空分类需先清空，后端会拦）').then(function (ok) {
      if (!ok) return;
      api('DELETE', '/api/ai/workflows/folders/' + folder.id).then(function () {
        return wfLoadWfs();
      }).catch(fail);
    });
  }

  /** 删除工作流：已落库的走 DELETE，未落库的新建直接丢编辑态。 */
  function wfDeleteWfConfirm(wf) {
    if (!wf) return;
    if (wf.id) {
      confirmDialog('确定删除工作流「' + (wf.name || '未命名') + '」？').then(function (ok) {
        if (!ok) return;
        api('DELETE', '/api/ai/workflows/' + wf.id).then(function () {
          if (wfEdit && wfEdit.id === wf.id) wfCloseEditor();
          return wfLoadWfs();
        }).catch(fail);
      });
    } else {
      wfCloseEditor();
    }
  }

  /** 新建工作流（内联，不弹窗）：右栏直接铺「简历 + 招聘源」两节点画布，folderId 取调用方给的目录。
   *  这跟「在此新建工作流」右键、以及头部「＋」走同一条路；两节点结构复用 16j 那一套
   *  （wf_resume 存 candidateId、wf_source 存站点信息，右击输出接口去适配那个站）。 */
  function wfNewWfInline(folderId) {
    var nodes = [
      wfNormNode({ id: 'n_resume', type: 'wf_resume', x: 120, y: 160, config: { candidateId: '' } }),
      wfNormNode({ id: 'n_source', type: 'wf_source', x: 380, y: 160, config: { site: '', url: '', keywords: '', city: '', limit: 0, flowStatus: '', flowCause: '' } })
    ];
    var edges = [{ id: 'e1', from: 'n_resume', to: 'n_source' }];
    wfSeq = 1;
    wfEdit = {
      id: '', name: '', enabled: true, trigger: 'manual', cron: '', intervalSec: 0,
      workerId: '', folderId: folderId || '',
      nodes: nodes, edges: edges,
      nextRunAt: '', nextRunCause: '', lastStatus: '', lastSummary: '', lastRunAt: ''
    };
    wfSelectedNode = null;
    wfRenderEditor();
    wfSwitchTab('canvas');
    wfRenderList();
    toast('已新建：简历 + 招聘源两节点画布已铺好，填信息后点「保存」', 'ok');
  }
