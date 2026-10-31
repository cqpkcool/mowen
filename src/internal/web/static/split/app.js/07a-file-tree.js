  // ============================================================ 文件面板（工作目录树）
  //
  // 2026-10-25 用户裁定「右边的树型改成图三那种」：这一栏由「一次只看一层 + 行首一枚 `..`」
  // 换成真树——目录行行首一枚三角（收起 ▸ / 展开 ▾），展开就地长在下面、逐层缩进；
  // 「进入某一层」这种换视图的动作整条退场，`..` 那一行随之退场（树的根就是工作目录，没有上一级可退）。
  // 与节点弹窗里那棵模板库树（agentloop.js/04a）同一套形状：三角、行图标、缩进那一步的宽度
  // 三样都出自 app.js/01c（模板库那边经 window.* 取），两处各写一份＝同一个形状又长成两张脸。
  //
  // 三条不许改回去的口径，各记一句理由：
  //  · **子层懒拉**：只有某一层第一次展开时才问后端要那一层（工作目录可能有几千个文件，
  //    开局把整棵树拉回来＝每次开面板卡一次）；
  //  · **刷新只重拉展开过的那几层**（S.fileOpen），没展开的部分盘上变了也看不见，那是对的——
  //    看不见的东西不值得一次请求；
  //  · **选中记的是路径**：树一次列好几层，S.fileSel 必须是「哪一条」而不是「当前层里第几条」。
  //
  // 2026-10-24 那条「形状对齐 IDEA 项目视图、动作只剩右键菜单一条入口」的裁定整条保留：
  // 行上仍然只有 [三角 + 图标 + 名字]，没有第二行元信息、没有行内钮。

  /** 后端一条 entry → 树上一个结点。children 为 null 表示文件（没有下一层），[] 表示还没拉过。 */
  function fileNode(e) {
    return {
      name: e.name, path: e.path, isDir: !!e.isDir, size: e.size, modifiedAt: e.modifiedAt,
      children: e.isDir ? [] : null, loaded: false, open: false
    };
  }

  /** 路径 → 它所在那一层（'a/b/c.txt' → 'a/b'；'c.txt' → '.'）。文件行那三条目录动作都落在它上。 */
  function fileParentDir(path) {
    var p = String(path || '').replace(/\\/g, '/').replace(/\/+$/, '');
    var i = p.lastIndexOf('/');
    return i > 0 ? p.slice(0, i) : '.';
  }

  /** 在已加载的那部分树里按路径找结点（深度优先，够用——同一条路径在树里只有一处）。 */
  function fileFind(path) {
    var hit = null;
    (function walk(n) {
      if (hit || !n) return;
      if (n.path === path) { hit = n; return; }
      (n.children || []).forEach(walk);
    })(S.fileTree);
    return hit;
  }

  /** 把某一层（及其所有祖先）记成「要展开的」：新建之后那一层若还收着，东西就建在看不见的地方。 */
  function fileOpenDir(path) {
    var p = String(path || '').replace(/\\/g, '/').replace(/\/+$/, '');
    if (!p || p === '.') return;
    S.fileOpen[p] = true;
    var up = fileParentDir(p);
    if (up !== p && up !== '.') fileOpenDir(up);
  }

  /** 把拉回来的那一层挂到结点上并展开。两处共用：点开的那一趟要重画，刷新那一趟不逐层重画。 */
  function fileSetChildren(node, entries) {
    node.children = (entries || []).map(fileNode);
    node.loaded = true;
    node.open = true;
    S.fileOpen[node.path] = true;
  }

  /**
   * 拉一次那一层填进 children（懒拉的那一趟）。
   * 拉回来就顺手展开：人点开一层期待的是看见里面，展开态不该等第二次点击。
   */
  function fileLoadChildren(node) {
    if (!node || !node.isDir || node.loaded) return Promise.resolve();
    return api('GET', API + '/' + S.worker.id + '/files?path=' + encodeURIComponent(node.path))
      .then(function (d) {
        fileSetChildren(node, d.entries);
        paintFileTree();
      })
      .catch(function (e) { fail(e); });
  }

  /** 开合一层：收起就是收起（不再拉）；展开第一次要拉一次那一层。 */
  function fileToggle(node) {
    if (!node || !node.isDir) return;
    if (node.open) {
      node.open = false;
      delete S.fileOpen[node.path];
      paintFileTree();
      return;
    }
    if (node.loaded) {
      node.open = true;
      S.fileOpen[node.path] = true;
      paintFileTree();
      return;
    }
    fileLoadChildren(node);
  }

  /** 刷新之后把展开过的那几层依次补回来（按层数从浅到深：父层不在树里，子层就无处可挂）。 */
  function fileReopen() {
    var keys = [];
    Object.keys(S.fileOpen || {}).forEach(function (p) { if (p && p !== '.') keys.push(p); });
    keys.sort(function (a, b) {
      return String(a).split('/').length - String(b).split('/').length;
    });
    var chain = Promise.resolve();
    keys.forEach(function (p) {
      chain = chain.then(function () {
        var n = fileFind(p);
        if (!n || !n.isDir || n.loaded) return null;
        return api('GET', API + '/' + S.worker.id + '/files?path=' + encodeURIComponent(n.path))
          .then(function (d) { fileSetChildren(n, d.entries); })
          .catch(function () { delete S.fileOpen[p]; });
      });
    });
    return chain.then(function () { paintFileTree(); });
  }

  /**
   * 拉整棵树（= 拉根那一层 + 补回展开过的那几层）。
   * 传 path 是换根（「切换工作目录」走这一条），不传＝按当前根刷新（刷新/增删改之后走这一条）。
   */
  function loadFiles(path) {
    if (!S.worker) return Promise.resolve();
    if (path !== undefined) { S.fileDir = path || '.'; S.fileOpen = {}; }
    var root = S.fileDir || '.';
    return api('GET', API + '/' + S.worker.id + '/files?path=' + encodeURIComponent(root))
      .then(function (d) {
        S.fileDir = d.path || '.';
        S.fileTree = {
          name: '.', path: S.fileDir, isDir: true,
          children: (d.entries || []).map(fileNode), loaded: true, open: true
        };
        // 选中的那一条若已经不在树里就清掉：留着就是下一次重画给一行不存在的高亮。
        if (S.fileSel && !fileFind(S.fileSel)) S.fileSel = '';
        paintFileTree();
        return fileReopen();
      })
      .catch(function (e) {
        S.fileTree = null;
        S.fileSel = '';
        paintFileTree();
        if (e && e.code !== 'NOT_FOUND') throw e;
      });
  }

  /** 画整列行：只走「已展开的那几层」，其余一概不画（树里没有的行，屏幕上也不该有）。 */
  function paintFileTree() {
    var ul = $('#fileList');
    ul.innerHTML = '';
    bindFilePanelMenu(ul);
    bindFilePanelKeys(ul);
    var rows = [];
    (function walk(list, depth) {
      (list || []).forEach(function (n) {
        rows.push(fileRow(n, depth));
        if (n.isDir && n.open) walk(n.children, depth + 1);
      });
    })(S.fileTree ? S.fileTree.children : [], 0);
    rows.forEach(function (li) { ul.appendChild(li); });
    $('#fileEmpty').style.display = rows.length ? 'none' : 'block';
  }

  /** 拼一行；结点挂在 li._f 上给右键菜单与键盘用（路径里有中文与斜杠，走 dataset 再编一遍是第二套口径）。 */
  function fileRow(n, depth) {
    var li = el('li', 'file-item');
    // 缩进＝行内 padding-left：树一层层往右让，靠的是这一枚数（e2e 量计算值，不量类名）。
    li.style.paddingLeft = (6 + depth * MOWEN_TREE_INDENT) + 'px';
    li.title = n.name + '（' + (n.isDir ? '点开合，' : '双击打开，') + '右键更多操作）';
    var ico = mowenRowIcon(n.name, !!n.isDir);
    li.innerHTML = mowenTreeTwisty(!!n.isDir, !!n.open) +
      '<div class="fname">' + ico + '<span>' + escHtml(n.name) + '</span></div>';
    li._f = n;
    if (n.path === S.fileSel) li.classList.add('sel');
    li.addEventListener('click', function () {
      // 点目录行＝选中并开合（图三那一档：看一层不必多点一下），三角长在行里，点它同一条路。
      selectFileRow(li);
      if (n.isDir) fileToggle(n);
    });
    li.addEventListener('dblclick', function () {
      if (n.isDir) fileToggle(n); else openFile(n.path);
    });
    return li;
  }

  /** 单击选中一行：只换类名与 S.fileSel，不重新拉（选一下就发一次 GET，是把视觉账记到网络上）。 */
  function selectFileRow(li) {
    var n = li._f;
    $$('#fileList .file-item.sel').forEach(function (x) { x.classList.remove('sel'); });
    if (!n) { S.fileSel = ''; return; }
    S.fileSel = n.path;
    li.classList.add('sel');
  }

  /** 在系统文件管理器里打开某一层。 */
  function openInExplorer(path) {
    api('POST', API + '/' + S.worker.id + '/files/open', { path: path || '.' })
      .then(function () { toast('已在资源管理器中打开'); }).catch(fail);
  }

  /** 换 worker 的工作目录：DirPicker 取绝对路径 → PUT 到 worker → 从新根重列。 */
  function switchWorkingDir() {
    var base = S.worker.workingDir || '';
    var initial = base;
    DirPicker.open(initial, function (absPath) {
      // 先关闭弹窗（不依赖内部 close 时序）
      DirPicker.close();
      api('PUT', API + '/' + S.worker.id, { workingDir: absPath }).then(function (w) {
        S.worker = w;
        S.fileSel = '';
        toast('已切换工作目录', 'ok');
        return loadFiles('.');
      }).catch(function (e) { fail(e); loadFiles('.').catch(function () {}); });
    });
  }

  /** 删一个条目（文件或目录）：确认句点明是哪一类，删完重列当前树。 */
  function deleteFileEntry(n) {
    confirmDialog('删除' + (n.isDir ? '目录' : '文件') + ' ' + n.name + '？').then(function (ok) {
      if (!ok) return;
      api('POST', API + '/' + S.worker.id + '/files/delete', { path: n.path })
        .then(function () {
          toast('已删除', 'ok');
          if (S.fileSel === n.path) S.fileSel = '';
          return loadFiles();
        }).catch(fail);
    });
  }

  /** 右键那几条动作的落点目录：目录＝它自己，文件＝它所在那一层，空白处＝树根。 */
  function fileCtxDir(n) {
    if (!n) return S.fileDir || '.';
    return n.isDir ? n.path : fileParentDir(n.path);
  }

  /** 右键菜单那几条动作的唯一分发处；n 为 null 表示右键点在列表空白处（树根级动作）。 */
  function fileCtxRun(act, n) {
    if (act === 'toggle') fileToggle(n);
    else if (act === 'open') openFile(n.path);
    else if (act === 'newfile') { fileOpenDir(fileCtxDir(n)); newEntry(false, fileCtxDir(n)); }
    else if (act === 'newdir') { fileOpenDir(fileCtxDir(n)); newEntry(true, fileCtxDir(n)); }
    else if (act === 'explorer') openInExplorer(fileCtxDir(n));
    else if (act === 'reload') loadFiles().catch(fail);
    else if (act === 'switchdir') switchWorkingDir();
    else if (act === 'del') deleteFileEntry(n);
  }

  /**
   * 列表的右键菜单：绑一次挂在常驻的 #fileList 上（paintFileTree 每次清 innerHTML，逐行绑会越积越多，
   * 而这个 ul 来自静态标记、永不重建）。三类目标：目录行 / 文件行 / 空白处。
   * 「刷新」三类都给（2026-10-25 用户裁定）：树自己不轮询，盘上变了得靠这一条要回来。
   * 2026-10-26 之后「agent 用工具写了文件」那一种已经不用手动要了（见下面 scheduleFileTreeRefresh），
   * 这条仍然留着：外部改的盘（资源管理器、别的进程、另一台客户端）没有任何通知会进来。
   */
  function bindFilePanelMenu(ul) {
    if (ul._ctxBound) return;
    ul._ctxBound = true;
    ul.addEventListener('contextmenu', function (e) {
      if (!S.worker) return;
      var li = e.target.closest ? e.target.closest('.file-item') : null;
      var n = li && li._f ? li._f : null;
      var items;
      if (n && n.isDir) {
        selectFileRow(li);
        items = [
          { act: 'toggle', label: n.open ? '折叠' : '展开' },
          { act: 'newfile', label: '在此新建文件' },
          { act: 'newdir', label: '在此新建目录' },
          { sep: true },
          { act: 'explorer', label: '在资源管理器中打开' },
          { act: 'reload', label: '刷新' },
          { act: 'del', label: '删除目录', del: true }
        ];
      } else if (n) {
        // 文件行那三条「在此…」落在**它所在那一层**（2026-10-25 用户裁定）：
        // 落在文件自己身上没有意义（往一个文件里建目录），落在树根又与他眼睛看着的那一层无关。
        selectFileRow(li);
        items = [
          { act: 'open', label: '打开' },
          { act: 'newfile', label: '在此新建文件' },
          { act: 'newdir', label: '在此新建目录' },
          { sep: true },
          { act: 'explorer', label: '在资源管理器中打开' },
          { act: 'reload', label: '刷新' },
          { act: 'del', label: '删除文件', del: true }
        ];
      } else {
        items = [
          { act: 'newfile', label: '新建文件' },
          { act: 'newdir', label: '新建目录' },
          { act: 'explorer', label: '在资源管理器中打开' },
          { act: 'reload', label: '刷新' },
          { act: 'switchdir', label: '切换工作目录' }
        ];
      }
      e.preventDefault();
      window.mowenCtxOpen(e.clientX, e.clientY, items, function (act) { fileCtxRun(act, n); });
    });
  }

  /**
   * 列表的键盘驱动（2026-10-24 裁定「dock 的选中态不能只有视觉后果」，2026-10-25 随树补两条）：
   * ↑/↓ 移动选中、← 收起一层、→ 展开一层、Enter 开合目录或打开文件、Delete 删除选中那一行。
   * 绑在常驻的 #fileList 上（那一枚 ul 有 tabindex="0"，见 index.html/01），不逐行绑。
   * 动作一律走 fileCtxRun 那唯一分发处——键盘与菜单必须同一条路。
   */
  function bindFilePanelKeys(ul) {
    if (ul._keyBound) return;
    ul._keyBound = true;
    ul.addEventListener('keydown', function (e) {
      if (!S.worker) return;
      var rows = $$('#fileList .file-item');
      var at = -1;
      rows.forEach(function (li, i) { if (li.classList.contains('sel')) at = i; });
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        if (!rows.length) return;
        var to = e.key === 'ArrowDown' ? Math.min(rows.length - 1, at + 1) : Math.max(0, at - 1);
        if (at < 0 && e.key === 'ArrowDown') to = 0;
        selectFileRow(rows[to]);
        rows[to].scrollIntoView({ block: 'nearest' });
      } else if (e.key === 'Enter') {
        if (at < 0) return;
        var n = rows[at]._f;
        if (n.isDir) fileToggle(n); else openFile(n.path);
      } else if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
        if (at < 0) return;
        var d = rows[at]._f;
        if (!d.isDir) return;
        if (e.key === 'ArrowRight' && !d.open) fileToggle(d);
        if (e.key === 'ArrowLeft' && d.open) fileToggle(d);
      } else if (e.key === 'Delete') {
        if (at < 0) return;
        deleteFileEntry(rows[at]._f);
      } else {
        return;
      }
      // 不拦就顺着冒泡去滚页面：列表自己带 overflow-y:auto，↑↓ 该只动这一列。
      e.preventDefault();
      e.stopPropagation();
    });
  }

  /**
   * 「文件」那一节此刻是否摊在屏上。收起时不刷：这一栏是手风琴（全局同时只开一节），
   * 收着的那节去拉盘上变化，是把请求花在看不见的东西上——与上面「子层懒拉」同一条口径。
   */
  function filePanelVisible() {
    var sec = document.querySelector('.dock-acc-section[data-acc="directory"]');
    return !!sec && !sec.classList.contains('collapsed');
  }

  // 两次自动刷新之间的最小间隔。它不是算出来的数，是「比一次工具执行短、比一次肉眼换页长」
  // 的那个量级：连着四五个工具收尾时只补拉一趟，而工具刚跑完人还没往下看，树就已经追平了。
  var FILE_TREE_REFRESH_MS = 800;
  var _fileRefreshTimer = null;

  /**
   * 工具收尾之后补拉一次树——盘上变了而树不动，只有右键「刷新」这一条要回来的路，
   * 那就是用户眼里的「agent 明明写了文件，面板里什么都没有」。
   * 唯一调用点是 07-stream-frames 的 toolEnd。
   */
  function scheduleFileTreeRefresh() {
    if (!S.worker || !filePanelVisible()) return;
    if (_fileRefreshTimer) return;   // 已有一趟在路上：这一拍并进去，不另起
    _fileRefreshTimer = setTimeout(function () {
      _fileRefreshTimer = null;
      // 等窗口的这 800ms 里人可能已经把这一节收起来了，也可能切了员工（S.worker 换了人）。
      if (!S.worker || !filePanelVisible()) return;
      refreshFileTreeKeepingOld();
    }, FILE_TREE_REFRESH_MS);
  }

  /**
   * 补拉一趟，失败时把刷新前那一版原样放回去。
   * loadFiles 的失败分支会先把树清空、重画成空列表再抛（手动刷新那条是配着 toast 走的，
   * 空列表至少说明了发生了什么）。自动这条一趟工具收尾就发一次，一轮里弹十几次错误太吵，
   * 所以吞掉提示——但吞提示不等于吞掉整列行：看不见原因、又看不见内容，就是纯坏了。
   */
  function refreshFileTreeKeepingOld() {
    var keep = { dir: S.fileDir, open: S.fileOpen, tree: S.fileTree, sel: S.fileSel };
    return loadFiles().catch(function () {
      S.fileDir = keep.dir;
      S.fileOpen = keep.open;
      S.fileTree = keep.tree;
      S.fileSel = keep.sel;
      paintFileTree();
    });
  }
