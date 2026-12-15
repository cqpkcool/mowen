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
        // 由成功执行经验生成的行加一枚「经验」徽标：普通行与它同处根层，
        // 不给标记的话用户没法一眼认出哪些是提炼出来的。
        tag += wfExperienceBadge(w);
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
      // 改名当场就落库：编辑器里那一行名称输入框已经删掉（批次 11），「先改内存、等按保存一并落库」
      // 那句旧话从此没有落点——名字改了却没人存，重启就回到旧名，而屏上已经写着新名。
      // 正编辑着这条时把内存那份也跟上，否则下一次「保存」会用旧名字把它盖回去。
      if (wfEdit && wfEdit.id === wf.id) wfEdit.name = name;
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

  /** 新建那一张出厂画布：简历 + 招聘源两枚节点、一条连线（结构复用 16j 那一套：
   *  wf_resume 存 candidateId、wf_source 存站点信息，右击输出接口去适配那个站）。
   *  节点形状与 wfBuildGraph 那一份逐键一致（含 name），否则窗里 POST 出去的那张画布与
   *  之后 PUT 回来的那张长得不一样，读回来的 label 会凭空换一次。 */
  function wfSeedCanvasGraph() {
    var raw = [
      { id: 'n_resume', type: 'wf_resume', x: 120, y: 160, config: { candidateId: '' } },
      { id: 'n_source', type: 'wf_source', x: 380, y: 160, config: { site: '', url: '', keywords: '', city: '', limit: 0, flowStatus: '', flowCause: '' } }
    ];
    return {
      nodes: raw.map(function (n) {
        return { id: n.id, type: n.type, name: (WF_NODE_META[n.type] || {}).label || n.type, x: n.x, y: n.y, config: n.config };
      }),
      edges: [{ id: 'e1', from: 'n_resume', to: 'n_source' }]
    };
  }

  /** 基础数据那一扇窗（2026-11-06 批次 11 的裁定：点「新建工作流」弹一扇窗录图2那种基础数据）。
   *
   *  mode='new'：名称 + 执行员工，确定即 POST 出一条已落库的行再打开它。旧形状是把空画布先铺在右栏、
   *    名字与员工写在顶行、等用户自己想到要按「保存」——于是「新建」之后屏上那一条其实还不存在，
   *    关掉面板就什么都没留下。现在确定之前它必须存在，两格都必填（用户裁定）。
   *  mode='edit'：执行员工 + 启用，给已经存在的那一条改绑定。名称不在这一档里——改名字只有左栏右键
   *    「重命名」一把，两处都能改姓名就是串台的起点。
   *  两档共用同一扇窗、同一枚读数格：另写一扇就会长成「窗里改了、保存用的还是另一份」。
   *  落库只有一把写者：edit 档把两个字段写进 wfEdit 再交给 wfSave()，因为另起一条 PUT 就会少掉
   *  wfSave 前面那五道画布闸（批次 13 之后画布落库在屏上只剩顶栏那枚「保存」，同一裁定）。 */
  function wfInfoDialog(mode, folderId) {
    var isNew = mode !== 'edit';
    if (!isNew && !wfEdit) return;
    var cur = isNew ? { workerId: '', enabled: true } : wfEdit;

    var html = '';
    if (isNew) {
      html += '<div class="form-group"><label for="wfDlgName">工作流名称</label>' +
        '<input id="wfDlgName" type="text" maxlength="60" spellcheck="false"' +
        ' placeholder="请输入工作流名称（例：每日早报推送）" /></div>';
    }
    html += '<div class="form-group"><label for="wfDlgWorker">执行员工</label>' +
      '<select id="wfDlgWorker">' + wfWorkerOptsHtml(cur.workerId || '') + '</select>' +
      '<div class="wf-nc-note">这一轮派发给谁、文件参数按谁的工作目录解析。必填。</div></div>';
    if (!isNew) {
      html += '<div class="form-group"><label class="worker-check wf-enabled-chk">' +
        '<input type="checkbox" id="wfDlgEnabled"' + (cur.enabled !== false ? ' checked' : '') + ' />' +
        ' <span>启用</span></label>' +
        '<div class="wf-nc-note">停用后调度器不再自动跑这张画布，「立即运行」仍可手动走一次。</div></div>';
    }
    html += '<div class="wf-save-hint wf-dlg-hint" id="wfDlgHint" hidden></div>';

    var dlg = wfDialog(isNew ? '新建工作流' : '基本信息', 420, html);
    var nameEl = document.getElementById('wfDlgName');
    var workerEl = document.getElementById('wfDlgWorker');
    var enabledEl = document.getElementById('wfDlgEnabled');
    var hintEl = document.getElementById('wfDlgHint');

    // 候选还没备好的那一眼（面板刚开、openWorkflowModal 那次预取还在路上）：现拉一次再重画这一枚下拉。
    // 不重画的话窗上只挂着「（请选择员工）」，而盘上明明有员工——那是「读不出来」的另一种长相。
    if (!wfWorkersCause && !wfWorkers.length && !(Array.isArray(S.workers) && S.workers.length)) {
      wfLoadWorkers().then(function () {
        var sel = document.getElementById('wfDlgWorker');
        if (sel) sel.innerHTML = wfWorkerOptsHtml(cur.workerId || '');
      });
    }

    /** 这一扇窗自己的读数格：窗盖在面板之上，#wfSaveHint 写在它背后就是「点了没反应」。 */
    function say(msg) {
      if (!hintEl) return;
      hintEl.textContent = msg || '';
      hintEl.hidden = !msg;
    }

    var cancelBtn = document.createElement('button');
    cancelBtn.className = 'btn ghost';
    cancelBtn.type = 'button';
    cancelBtn.textContent = '取消';
    cancelBtn.addEventListener('click', dlg.close);
    var okBtn = document.createElement('button');
    okBtn.className = 'btn primary';
    okBtn.id = isNew ? 'wfDlgCreate' : 'wfDlgSave';
    okBtn.type = 'button';
    okBtn.textContent = isNew ? '新建' : '保存';
    dlg.foot.appendChild(cancelBtn);
    dlg.foot.appendChild(okBtn);
    if (nameEl) {
      nameEl.addEventListener('input', function () {
        say('');
        nameEl.classList.remove('err');
      });
      nameEl.focus();
    }

    okBtn.addEventListener('click', function () {
      var name = nameEl ? String(nameEl.value || '').trim() : (wfEdit.name || '');
      if (isNew && !name) {
        say('工作流名称不能为空');
        nameEl.classList.add('err');
        nameEl.focus();
        return;
      }
      var wid = workerEl ? (workerEl.value || '') : '';
      if (!wid) {
        // 必填这一条要分两种念法：候选没读到是服务的锅，读到却没人选才是让用户补一格（口径②）。
        say(wfWorkersCause
          ? '员工列表读不出来：' + wfWorkersCause + '（这一栏没有候选，这不是「没有员工」）'
          : '执行员工要选一位（不选就没有人来跑这张画布）');
        return;
      }
      if (isNew) {
        var g = wfSeedCanvasGraph();
        api('POST', '/api/ai/workflows', {
          name: name, enabled: true, trigger: 'manual', cron: '', intervalSec: 0,
          workerId: wid, folderId: folderId || '', graph: g
        }).then(function (t) {
          dlg.close();
          toast('已新建「' + name + '」：简历 + 招聘源两节点画布已落库', 'ok');
          return wfLoadWfs().then(function () { wfSelectWf(t.id); });
        }).catch(function (e) { say((e && e.message) || '新建失败：服务没有回应'); });
        return;
      }
      wfEdit.workerId = wid;
      wfEdit.enabled = enabledEl ? !!enabledEl.checked : (wfEdit.enabled !== false);
      dlg.close();
      wfSave();
    });
  }

  /** 「＋ 新建工作流」与右键「在此新建工作流」共同的那一扇窗。folderId 空 = 根层。 */
  function wfNewWfDialog(folderId) {
    wfInfoDialog('new', folderId || '');
  }

  /** 顶栏那枚「基本信息」：给已经存在的那一条换执行员工、启用或停用。 */
  function wfBasicInfoDialog() {
    if (!wfEdit) return;
    wfInfoDialog('edit', wfEdit.folderId || '');
  }
