  // ============================================================ 目录 / 文件选择器
  //
  // 一处实现、两种模式：mode='dir' 只列目录（工作目录、知识库数据目录），mode='file' 连文件一起列
  // （工具测试参数、工具链可执行文件）；文件模式多一颗「选择当前目录」——file/path 这类键名的值域
  // 有时是文件有时是目录，两条出口比替用户猜一个更诚实。
  //
  // opts: { mode, title, root }
  //   - root：没有初值、或初值是相对路径（如 test_dir/input.txt）时的起点目录。工具测试拿它把根
  //     钉在 worker 工作目录；不传则沿用旧行为（/api/fs/workspace 的全局工作区）。
  //   - 初值给的是绝对文件路径时自动退到它的父目录并选中那一枚：浏览接口只认目录，
  //     不退就会在「选文件」时弹出「目录不存在」。
  // 兼容旧调用：open(path, onSelect) 等同 mode='dir'。

  /** 判断是否绝对路径（Windows 盘符 / UNC / POSIX 根）。 */
  function wpIsAbs(p) {
    return /^([a-zA-Z]:[\\/]|[\\/]{1,2})/.test(String(p || ''));
  }

  /** 拼 root + 相对路径，统一用正斜杠（浏览接口两种都认）。 */
  function wpJoin(root, rel) {
    return String(root || '').replace(/[\\/]+$/, '') + '/' + String(rel || '').replace(/^[\\/]+/, '');
  }

  /** 取父目录；盘符根自己也要能被识别（C:\x 的父目录是 C:\ 而不是 C:）。 */
  function wpParent(p) {
    var s = String(p || '').replace(/[\\/]+$/, '');
    var i = Math.max(s.lastIndexOf('\\'), s.lastIndexOf('/'));
    if (i < 0) return '';
    var d = s.slice(0, i);
    if (/^[a-zA-Z]:$/.test(d)) return d + '\\';
    return d;
  }

  function wpFolderSvg() {
    return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>';
  }

  function wpFileSvg() {
    return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M6 3h7l5 5v13H6z"/><path d="M13 3v5h5"/></svg>';
  }

  var DirPicker = {
    mask: null,
    onSelect: null,
    opts: null,
    state: { path: null, parent: '', drives: [], entries: [], filePath: '' },
    open: function (initialPath, onSelect, opts) {
      if (this.mask) return;
      this.onSelect = onSelect || null;
      this.opts = opts || {};
      var mode = this.opts.mode === 'file' ? 'file' : 'dir';
      this.opts.mode = mode;
      this.state = { path: null, parent: '', drives: [], entries: [], filePath: '' };
      var title = this.opts.title || (mode === 'file' ? '选择文件' : '选择工作目录');
      var mask = el('div', 'wp-mask');
      mask.innerHTML =
        '<div class="wp-dialog">' +
          '<div class="wp-head"><span>' + escHtml(title) + '</span><button class="x" id="wpClose">×</button></div>' +
          '<div class="wp-body">' +
            '<div class="wp-sidebar"><div class="wp-title">驱动器</div><div class="wp-drives" id="wpDrives"></div></div>' +
            '<div class="wp-main">' +
              '<div class="wp-pathbar"><button class="btn" id="wpUp">↑ 上级目录</button><div class="wp-spacer"></div><button class="btn" id="wpRefresh">↻ 刷新</button></div>' +
              '<div class="wp-current" id="wpCurrent"></div>' +
              '<div class="wp-list" id="wpList"></div>' +
            '</div>' +
          '</div>' +
          '<div class="wp-foot"><button class="modal-btn" id="wpCancel">取消</button>' +
            (mode === 'file' ? '<button class="modal-btn" id="wpPickDir">选择当前目录</button>' : '') +
            '<button class="modal-btn modal-btn-primary" id="wpOk">选择</button></div>' +
        '</div>';
      document.body.appendChild(mask);
      this.mask = mask;
      this.bind(mask);
      this.load(initialPath);
    },
    close: function () {
      if (this.mask) { this.mask.remove(); this.mask = null; }
      this.onSelect = null;
    },
    bind: function (mask) {
      var self = this;
      mask.addEventListener('mousedown', function (e) { if (e.target === mask) self.close(); });
      mask.querySelector('#wpClose').onclick = function () { self.close(); };
      mask.querySelector('#wpCancel').onclick = function () { self.close(); };
      mask.querySelector('#wpOk').onclick = function () { self.confirmPick(); };
      var pickDir = mask.querySelector('#wpPickDir');
      if (pickDir) pickDir.onclick = function () {
        if (!self.state.path) { toast('请先选择一个目录', 'err'); return; }
        if (self.onSelect) self.onSelect(self.state.path);
        self.close();
      };
      mask.querySelector('#wpUp').onclick = function () {
        if (self.state.parent) self.browse(self.state.parent);
      };
      mask.querySelector('#wpRefresh').onclick = function () {
        if (self.state.path) self.browse(self.state.path);
      };
    },
    confirmPick: function () {
      if (this.opts && this.opts.mode === 'file') {
        if (!this.state.filePath) { toast('请先选择一个文件', 'err'); return; }
        if (this.onSelect) this.onSelect(this.state.filePath);
      } else {
        if (!this.state.path) { toast('请先选择一个目录', 'err'); return; }
        if (this.onSelect) this.onSelect(this.state.path);
      }
      this.close();
    },
    load: function (initialPath) {
      var self = this;
      return this.loadDrives().then(function () {
        var start = String(initialPath || '').trim();
        if (start && !wpIsAbs(start)) start = self.opts.root ? wpJoin(self.opts.root, start) : '';
        if (start) return self.browse(start, true);
        if (self.opts.root) return self.browse(self.opts.root, false);
        return api('GET', '/api/fs/workspace').then(function (ws) {
          var s = ws && ws.workspace;
          if (!s && self.state.drives.length) s = self.state.drives[0].path;
          if (s) return self.browse(s, false);
        }).catch(function () {
          if (self.state.drives.length) return self.browse(self.state.drives[0].path, false);
        });
      });
    },
    loadDrives: function () {
      var self = this;
      return api('GET', '/api/fs/drives').then(function (r) {
        self.state.drives = (r && r.drives) || [];
      }).catch(function () {
        self.state.drives = [];
      }).then(function () {
        self.renderDrives();
      });
    },
    browse: function (path, fileFallback) {
      var self = this;
      if (!path) return Promise.resolve();
      return api('GET', '/api/fs/browse?path=' + encodeURIComponent(path)).then(function (r) {
        if (r && r.path !== undefined) {
          self.state.path = r.path || path;
          self.state.parent = r.parent || '';
          var all = r.entries || [];
          self.state.entries = self.opts.mode === 'file'
            ? all
            : all.filter(function (it) { return it.isDir || it.is_dir; });
          self.state.filePath = '';
        } else {
          toast('浏览失败', 'err');
          self.state.path = path; self.state.parent = ''; self.state.entries = []; self.state.filePath = '';
        }
      }).catch(function (e) {
        // 绝对文件路径：退到父目录，落定后把同一枚选中（见函数头「初值给的是绝对文件路径」）。
        var parent = fileFallback ? wpParent(path) : '';
        if (parent && parent !== path) {
          var keep = String(path);
          return self.browse(parent, false).then(function () {
            self.state.entries.forEach(function (it) {
              if (!(it.isDir || it.is_dir) && String(it.path).toLowerCase() === keep.toLowerCase()) {
                self.state.filePath = it.path;
              }
            });
          });
        }
        toast('浏览失败：' + (e && e.message ? e.message : e), 'err');
        self.state.path = path; self.state.parent = ''; self.state.entries = []; self.state.filePath = '';
      }).then(function () {
        self.renderDrives();
        self.renderBrowse();
      });
    },
    renderDrives: function () {
      var box = $('#wpDrives');
      if (!box) return;
      box.innerHTML = '';
      var self = this;
      this.state.drives.forEach(function (d) {
        var active = self.state.path && (self.state.path === d.path || self.state.path.toLowerCase().startsWith(d.path.toLowerCase()));
        var row = el('div', 'wp-drive' + (active ? ' active' : ''));
        row.innerHTML = wpFolderSvg() + '<span>' + escHtml(d.name) + '</span>';
        row.onclick = function () { self.browse(d.path); };
        box.appendChild(row);
      });
    },
    renderBrowse: function () {
      var pathEl = $('#wpCurrent'), list = $('#wpList'), up = $('#wpUp');
      if (pathEl) pathEl.textContent = this.state.path || '';
      if (up) up.disabled = !this.state.parent;
      if (!list) return;
      list.innerHTML = '';
      if (!this.state.entries.length) { list.innerHTML = '<div class="wp-empty">该目录为空</div>'; return; }
      var self = this;
      this.state.entries.forEach(function (it) {
        var isDir = it.isDir || it.is_dir;
        var selected = !isDir && self.state.filePath === it.path;
        var row = el('div', 'wp-item' + (isDir ? '' : ' wp-file') + (selected ? ' sel' : ''));
        row.innerHTML = (isDir ? wpFolderSvg() : wpFileSvg()) + '<span>' + escHtml(it.name) + '</span>';
        row.onclick = function () {
          if (isDir) return self.browse(it.path);
          self.state.filePath = it.path;
          self.renderBrowse();
        };
        if (!isDir) row.ondblclick = function () { self.state.filePath = it.path; self.confirmPick(); };
        list.appendChild(row);
      });
    }
  };
