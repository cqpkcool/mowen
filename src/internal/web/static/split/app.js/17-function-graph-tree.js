  // ======================================= Function Graph · 左栏存档树（2026-11-11）
  // 用户裁定：把「我的画布」改成文件管理器式目录树（截图样式：文件夹行＝展开箭头＋蓝色
  // 文件夹图标＋名称，子项缩进＋文档图标＋悬停高亮），可建任意层级子目录，创建 / 改名 /
  // 删除走右键菜单。与主片 / extra / view 同属一个 IIFE，按名升序排在主片之前，只定义函数。

  var fgTreeCollapsed = {};      // 折叠态只在内存里，不落 localStorage（用户裁定彻底不用）
  var fgLastTree = { folders: [], canvases: [] };
  var fgCtxMenuEl = null;
  var FG_ICON_FOLDER = '<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round"><path d="M1.6 4.2h4.8l1.5 1.7h6.5v7.9H1.6z"/></svg>';
  var FG_ICON_DOC = '<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round"><path d="M4 1.6h5.1l3 3v9.8H4z"/><path d="M9.1 1.6v3h3"/></svg>';

  // 拉目录/画布树。服务端未装配或超时都要看得见原因：早先这里静默吞错，结果「新建目录点
  // 确定后什么都没有」。请求挂死时 fetch 不会 reject，所以单独兜一层超时（不动全局 api）。
  function fgLoadCanvasTree() {
    var req = api('GET', '/api/ai/fgraph/tree');
    var timer = null;
    var guard = new Promise(function (_, reject) {
      timer = setTimeout(function () { reject(new Error('请求超时，服务端存档不可用')); }, 10000);
    });
    Promise.race([req, guard]).then(function (d) {
      if (timer) clearTimeout(timer);
      fgRenderCanvasTree((d && d.folders) || [], (d && d.canvases) || []);
    }).catch(function (e) {
      if (timer) clearTimeout(timer);
      var msg = (e && e.message) ? e.message : '服务端错误';
      fgStatus('读取画布列表失败：' + msg);
      fgRenderCanvasTreeError(msg);
    });
  }

  function fgRenderCanvasTreeError(msg) {
    var host = document.getElementById('fgCanvasTree');
    if (!host) return;
    host.innerHTML = '';
    var row = document.createElement('div'); row.className = 'fg-tree-empty';
    row.textContent = '画布列表读取失败：' + msg;
    host.appendChild(row);
  }

  // 扁平 folders / canvases → 递归树。folder.parentId 串层级，canvas.folderId 挂到目录。
  function fgRenderCanvasTree(folders, canvases) {
    var host = document.getElementById('fgCanvasTree');
    if (!host) return;
    folders = folders || []; canvases = canvases || [];
    fgLastTree = { folders: folders, canvases: canvases };
    host.innerHTML = '';
    var known = {}, byParent = {}, byFolder = {};
    folders.forEach(function (f) { known[f.id] = true; });
    // 老数据里可能有孤儿（父目录被删）或环：先归一到根层，否则整条分支凭空消失、或递归爆栈。
    folders.forEach(function (f) {
      if (f.parentId && !known[f.parentId]) f.parentId = '';
      (byParent[f.parentId || ''] = byParent[f.parentId || ''] || []).push(f);
    });
    canvases.forEach(function (c) {
      if (c.folderId && !known[c.folderId]) c.folderId = '';
      (byFolder[c.folderId || ''] = byFolder[c.folderId || ''] || []).push(c);
    });
    function folderRows(pid, box, depth, path) {
      (byParent[pid] || []).forEach(function (f) {
        if (path[f.id] || depth > 32) return;   // 防环兜底：一条路径上同名目录只展开一次
        var nextPath = {}, k;
        for (k in path) { if (Object.prototype.hasOwnProperty.call(path, k)) nextPath[k] = true; }
        nextPath[f.id] = true;
        var grp = document.createElement('div');
        grp.className = 'fg-fgroup';
        if (fgTreeCollapsed[f.id]) grp.hidden = true;
        box.appendChild(fgTreeRow('folder', f, depth));
        box.appendChild(grp);
        folderRows(f.id, grp, depth + 1, nextPath);
        canvasRows(f.id, grp, depth + 1);
      });
    }
    function canvasRows(fid, box, depth) {
      (byFolder[fid || ''] || []).forEach(function (c) {
        box.appendChild(fgTreeRow('canvas', c, depth));
      });
    }
    folderRows('', host, 0, {});
    canvasRows('', host, 0);
    if (!folders.length && !canvases.length) {
      var empty = document.createElement('div'); empty.className = 'fg-tree-empty';
      empty.textContent = '还没有画布 · 右键这里新建目录或画布';
      host.appendChild(empty);
    }
  }

  // 一行＝三角箭头 + 图标 + 名称。名字一律 textContent，绝不拼进 innerHTML（目录名是用户输入的）。
  function fgTreeRow(kind, item, depth) {
    var row = document.createElement('div');
    row.className = kind === 'folder' ? 'fg-folder-row' : 'fg-canvas-item';
    row.setAttribute('data-fgt-kind', kind);
    row.setAttribute('data-fgt-id', item.id);
    row.setAttribute('data-fgt-name', item.name || '');
    row.style.paddingLeft = (8 + depth * 16) + 'px';
    var caret = document.createElement('span');
    caret.className = 'fg-fcaret';
    if (kind === 'folder') {
      caret.textContent = fgTreeCollapsed[item.id] ? '▸' : '▾';
      caret.setAttribute('data-fgt-toggle', item.id);
    }
    row.appendChild(caret);
    var ico = document.createElement('span');
    ico.className = 'fg-fico ' + (kind === 'folder' ? 'fg-fico-folder' : 'fg-fico-doc');
    ico.innerHTML = kind === 'folder' ? FG_ICON_FOLDER : FG_ICON_DOC;
    row.appendChild(ico);
    var nm = document.createElement('span');
    nm.className = 'fg-fname';
    nm.textContent = item.name || (kind === 'folder' ? '未命名目录' : '未命名画布');
    nm.title = nm.textContent;
    row.appendChild(nm);
    // 当前画布所在目录蓝字高亮（对齐截图里 test 那一行的选中态）；当前画布本身薄荷底。
    if (kind === 'folder' && fgCurrentCanvas.folderId === item.id) row.classList.add('fg-fsel');
    if (kind === 'canvas' && fgCurrentCanvas.id === item.id) row.classList.add('fg-canvas-on');
    return row;
  }

  function fgRerenderTree() {
    fgRenderCanvasTree(fgLastTree.folders, fgLastTree.canvases);
  }

  function fgSetAllCollapsed(v) {
    fgTreeCollapsed = {};
    if (v) fgLastTree.folders.forEach(function (f) { fgTreeCollapsed[f.id] = true; });
    fgRerenderTree();
  }

  function fgBindCanvasTree() {
    var host = document.getElementById('fgCanvasTree');
    if (!host || host.getAttribute('data-fg-tree-bound') === '1') return;
    host.setAttribute('data-fg-tree-bound', '1');
    host.addEventListener('contextmenu', function (e) {
      var row = e.target && e.target.closest ? e.target.closest('[data-fgt-kind]') : null;
      e.preventDefault();
      fgShowCtxMenu(e.clientX, e.clientY, fgCtxItemsFor(row));
    });
    host.addEventListener('click', function (e) {
      var tg = e.target && e.target.closest ? e.target.closest('[data-fgt-toggle]') : null;
      var row = e.target && e.target.closest ? e.target.closest('[data-fgt-kind]') : null;
      if (tg) {
        var tid = tg.getAttribute('data-fgt-toggle');
        fgTreeCollapsed[tid] = !fgTreeCollapsed[tid];
        fgRerenderTree(); e.stopPropagation(); return;
      }
      if (!row) return;
      if (row.getAttribute('data-fgt-kind') === 'canvas') {
        fgOpenCanvas(row.getAttribute('data-fgt-id')); return;
      }
      // 点文件夹行＝展开 / 折叠，和文件管理器一致。
      var fid = row.getAttribute('data-fgt-id');
      fgTreeCollapsed[fid] = !fgTreeCollapsed[fid];
      fgRerenderTree();
    });
    document.addEventListener('pointerdown', function (e) {
      if (fgCtxMenuEl && !fgCtxMenuEl.contains(e.target)) fgHideCtxMenu();
    });
    window.addEventListener('blur', fgHideCtxMenu);
    window.addEventListener('resize', fgHideCtxMenu);
  }

  // 右键菜单项：空白区＝根级创建/视图操作；目录＝子目录/画布/改名/删除；画布＝打开/改名/删除。
  function fgCtxItemsFor(row) {
    if (!row) return [
      { label: '＋ 新建目录', run: function () { fgNewFolder(''); } },
      { label: '▦ 新建画布', run: function () { fgCreateCanvasIn(''); } },
      { sep: true },
      { label: '⟳ 刷新', run: function () { fgLoadCanvasTree(); } },
      { label: '⊞ 全部展开', run: function () { fgSetAllCollapsed(false); } },
      { label: '⊟ 全部折叠', run: function () { fgSetAllCollapsed(true); } }
    ];
    var kind = row.getAttribute('data-fgt-kind');
    var id = row.getAttribute('data-fgt-id');
    var name = row.getAttribute('data-fgt-name') || '';
    var head = { head: name || (kind === 'folder' ? '目录' : '画布') };
    if (kind === 'folder') return [
      head,
      { label: '＋ 新建子目录', run: function () { fgNewFolder(id); } },
      { label: '▦ 在此新建画布', run: function () { fgCreateCanvasIn(id); } },
      { sep: true },
      { label: '✎ 重命名', run: function () { fgRenameItem('folder', id, name); } },
      { label: '✕ 删除目录（含子目录与画布）', danger: true, run: function () { fgDeleteItem(id, 'folder'); } }
    ];
    return [
      head,
      { label: '↗ 打开', run: function () { fgOpenCanvas(id); } },
      { sep: true },
      { label: '✎ 重命名', run: function () { fgRenameItem('canvas', id, name); } },
      { label: '✕ 删除画布', danger: true, run: function () { fgDeleteItem(id, 'canvas'); } }
    ];
  }

  function fgShowCtxMenu(x, y, items) {
    fgHideCtxMenu();
    var m = document.createElement('div');
    m.className = 'fg-ctxmenu';
    m.setAttribute('role', 'menu');
    items.forEach(function (it) {
      var node;
      if (it.sep) {
        node = document.createElement('div'); node.className = 'fg-ctxmenu-sep';
        m.appendChild(node); return;
      }
      if (it.head) {
        node = document.createElement('div'); node.className = 'fg-ctxmenu-head';
        node.textContent = it.head; m.appendChild(node); return;
      }
      node = document.createElement('button');
      node.type = 'button';
      node.className = 'fg-ctxmenu-item' + (it.danger ? ' fg-ctxmenu-danger' : '');
      node.textContent = it.label;
      node.addEventListener('click', function (e) {
        e.stopPropagation(); fgHideCtxMenu(); it.run();
      });
      m.appendChild(node);
    });
    m.style.left = '-9999px'; m.style.top = '-9999px';
    document.body.appendChild(m);
    // 贴边时不许菜单跑出视口：先量尺寸再夹一次坐标。
    var w = m.offsetWidth, h = m.offsetHeight;
    m.style.left = Math.max(4, Math.min(x, window.innerWidth - w - 6)) + 'px';
    m.style.top = Math.max(4, Math.min(y, window.innerHeight - h - 6)) + 'px';
    fgCtxMenuEl = m;
  }

  function fgHideCtxMenu() {
    if (fgCtxMenuEl && fgCtxMenuEl.parentNode) fgCtxMenuEl.parentNode.removeChild(fgCtxMenuEl);
    fgCtxMenuEl = null;
  }

  // 新建一张空白画布（本地草稿，尚未存到服务端）。顶栏「＋画布」仍走这里；
  // 想直接落到某个目录请用右键「在此新建画布」→ fgCreateCanvasIn。
  function fgNewCanvas() {
    fgState.graph = { nodes: [], edges: [] };
    fgState.sel = null;
    fgCurrentCanvas = { id: '', name: '', folderId: '', dirty: false };
    fgCloseNodeDialog();   // 换整图：旧节点的属性窗体不能留在屏上
    fgRenderAll();
    fgResetView();
    fgUpdateSaveHint();
    fgRerenderTree();
    fgStatus('已新建空白画布');
  }

  // 保存：没 id 或没名字就先弹输入框录入名称，再 POST 服务端。整图一起落。
  function fgSaveCanvas() {
    fgPromptName('保存画布', fgCurrentCanvas.name || '', function (name) {
      if (name === null) return;
      if (!name) { fgStatus('名称不能为空'); return; }
      var payload = {
        id: fgCurrentCanvas.id, name: name, folderId: fgCurrentCanvas.folderId || '',
        data: { graph: fgState.graph, functions: fgState.functions, settings: fgState.settings }
      };
      api('POST', '/api/ai/fgraph/save', payload).then(function (d) {
        fgCurrentCanvas = { id: d.id, name: d.name, folderId: d.folderId || '', dirty: false };
        fgUpdateSaveHint();
        fgStatus('已保存：' + d.name);
        fgLoadCanvasTree();
      }).catch(function (e) {
        fgStatus('保存失败：' + (e && e.message ? e.message : '服务端错误'));
      });
    });
  }

  // 打开一张已保存的画布：取回整图灌进 fgState，并把视图框回这张图。
  function fgOpenCanvas(id) {
    api('GET', '/api/ai/fgraph/load?id=' + encodeURIComponent(id)).then(function (d) {
      var data = (d && d.data) || {};
      fgState.graph = (data.graph && data.graph.nodes) ? data.graph : { nodes: [], edges: [] };
      if (Array.isArray(data.functions)) fgState.functions = data.functions;
      if (data.settings) fgState.settings = data.settings;
      fgState.sel = null;
      fgCurrentCanvas = { id: id, name: d.name || '', folderId: d.folderId || '', dirty: false };
      fgCloseNodeDialog();   // 换整图：旧节点的属性窗体不能留在屏上
      fgRenderAll();
      fgFitView();
      fgUpdateSaveHint();
      fgRerenderTree();       // 蓝字高亮要跟着当前画布换目录
      fgStatus('已打开：' + (d.name || '未命名画布'));
    }).catch(function (e) {
      fgStatus('打开失败：' + (e && e.message ? e.message : '服务端错误'));
    });
  }

  // 新建目录：parentId 非空＝建子目录（多级树就是靠这个串起来的）。
  function fgNewFolder(parentId) {
    var pid = parentId || '';
    fgPromptName(pid ? '新建子目录' : '新建目录', '', function (name) {
      if (name === null || !name) return;
      api('POST', '/api/ai/fgraph/folder', { name: name, parentId: pid }).then(function () {
        if (pid) fgTreeCollapsed[pid] = false;   // 父目录展开，新建的子目录立刻看得见
        fgLoadCanvasTree();
        fgStatus('已创建目录：' + name);
      }).catch(function (e) {
        fgStatus('新建目录失败：' + (e && e.message ? e.message : '服务端错误'));
      });
    });
  }

  // 右键「在此新建画布」：直接落一张空画布到目标目录，树里立刻出现（不是本地草稿）。
  function fgCreateCanvasIn(folderId) {
    var fid = folderId || '';
    fgPromptName('新建画布', '', function (name) {
      if (name === null || !name) return;
      var payload = {
        id: '', name: name, folderId: fid,
        data: { graph: { nodes: [], edges: [] }, functions: [], settings: {} }
      };
      api('POST', '/api/ai/fgraph/save', payload).then(function (d) {
        if (fid) fgTreeCollapsed[fid] = false;
        fgLoadCanvasTree();
        fgOpenCanvas(d.id);
        fgStatus('已新建画布：' + d.name);
      }).catch(function (e) {
        fgStatus('新建画布失败：' + (e && e.message ? e.message : '服务端错误'));
      });
    });
  }

  // 重命名只改元数据：走独立 /rename，不复用 /save（后者会把画布正文整份覆盖掉）。
  function fgRenameItem(kind, id, oldName) {
    fgPromptName(kind === 'folder' ? '重命名目录' : '重命名画布', oldName, function (name) {
      if (name === null || !name) return;
      api('POST', '/api/ai/fgraph/rename', { id: id, kind: kind, name: name }).then(function () {
        if (kind === 'canvas' && fgCurrentCanvas.id === id) {
          fgCurrentCanvas.name = name; fgUpdateSaveHint();
        }
        fgLoadCanvasTree();
        fgStatus('已重命名为：' + name);
      }).catch(function (e) {
        fgStatus('重命名失败：' + (e && e.message ? e.message : '服务端错误'));
      });
    });
  }

  // 删除目录（后端级联所有层级子目录与其下画布）或画布。
  function fgDeleteItem(id, kind) {
    var msg = kind === 'folder'
      ? '删除该目录及其下所有子目录与画布？\n此操作不可恢复。'
      : '删除该画布？\n此操作不可恢复。';
    confirmDialog(msg).then(function (ok) {
      if (!ok) return;
      api('DELETE', '/api/ai/fgraph/delete', { id: id, kind: kind }).then(function () {
        if (kind === 'canvas' && fgCurrentCanvas.id === id) {
          fgCurrentCanvas = { id: '', name: '', folderId: '', dirty: false };
          fgUpdateSaveHint();
        }
        fgLoadCanvasTree();
        fgStatus('已删除');
      }).catch(function (e) {
        fgStatus('删除失败：' + (e && e.message ? e.message : '服务端错误'));
      });
    });
  }

  // 通用名称录入弹窗：确定回传 trim 后的名字，取消回传 null。复用 fgDialog 外壳。
  function fgPromptName(title, def, cb) {
    var body = '<div class="form-group"><label>名称</label>' +
      '<input id="fgNameInput" type="text" class="fg-name-input" value="' + fgEsc(def) +
      '" placeholder="输入名称…" autocomplete="off" spellcheck="false"></div>';
    var d = fgDialog(title, 380, body);
    var ok = document.createElement('button'); ok.className = 'btn primary'; ok.type = 'button'; ok.textContent = '确定';
    var cancel = document.createElement('button'); cancel.className = 'btn ghost'; cancel.type = 'button'; cancel.textContent = '取消';
    d.foot.appendChild(cancel); d.foot.appendChild(ok);
    var input = d.body.querySelector('#fgNameInput');
    if (input) { input.focus(); input.select(); }
    function commit() { var v = input ? (input.value || '').trim() : ''; d.close(); cb(v); }
    ok.addEventListener('click', commit);
    cancel.addEventListener('click', function () { d.close(); cb(null); });
    if (input) input.addEventListener('keydown', function (e) { if (e.key === 'Enter') commit(); });
  }
