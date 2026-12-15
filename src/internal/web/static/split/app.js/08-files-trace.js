  /** 打开一份文件。三条分派各按各的读者走：图片与 PDF 与其余文本仍是文件弹窗那一套，
   *  而「办公三形」（docx / Excel 那一族 / pptx，判据只有一处＝officeKindByName）进整窗办公页。 */
  function openFile(path) {
    if (!S.worker) return;
    if (isImageFile(path)) { FileModal.openImage(path); return; }
    // 三形（docx / pptx 与新版 Excel 那一族六形）直接进办公窗，不再经过文件弹窗——
    // 用户裁定：「在列表里点它们就进那一页」。判据只有一处——officeKindByName 反查 08e 那张读者表，
    // 所以名单与「版式那一格有没有读者」同源：.doc（旧二进制，这一格没有读者）与 PDF（由浏览器画，
    // 不是那一页的形状）都落不进来，仍走下面两条原路。新版 Excel 的另外四形与 .xls 会一起进来，
    // 因为它们在 08e 那张表里就落在 xlsx 那一行（sheetproc 自己那一路 BIFF8 读者画得出它的网格）。
    // .docx 从 2026-11-05 起走首页标签式 Word 预览（16l + 独立的 docxview 读者），
    // 不再进下面那一格办公窗：那条旧链是暗色三形共用的，留在那里就不是「删了重做」。
    // .pptx 同日同样改走首页标签式 PowerPoint 预览（16m + 独立的 pptxview 读者），
    // 两枚入口都排在 officeKindByName 之前：旧办公窗那张 kind 表还留着 pptx 一行，
    // 但 layoutReaderByName 已不认这两形，于是它再也接不到它们（老预览只留壳，不再可达）。
    // .xlsx 那一族六形（新版 OOXML 五形 + 旧版 .xls）同日改走首页标签式 Excel 预览
    // （16n + 独立的 xlsxview 读者）：旧办公窗那张 kind 表还留着 xlsx 一行，但
    // layoutReaderByName 已不认这六形，于是它再也接不到它们。判据只有一处——
    // 下面那个正则与 08e 的 LAYOUT_EXT_KIND 是同一份清单的两次读法。
    if (/\.(xlsx|xlsm|xlt|xltm|xlam|xls)$/i.test(path || '')) { xlsxViewOpen(path); return; }
    if (/\.docx$/i.test(path || '')) { docxViewOpen(path); return; }
    if (/\.pptx$/i.test(path || '')) { pptxViewOpen(path); return; }
    if (officeKindByName(path)) { OfficeView.open(path); return; }
    if (isDocFile(path)) { openDocMarkdown(path); return; }
    if (isPdfFile(path)) { openDocument(path); return; }
    api('GET', API + '/' + S.worker.id + '/files/read?path=' + encodeURIComponent(path)).then(function (d) {
      FileModal.open(d.path, d.content || '', d.path, true);
    }).catch(fail);
  }

  // 正文那一路（files/doc → 这里 md() 渲染）此刻只剩一种文件还走它：旧版 .doc。
  // docx / Excel 那一族六形 / pptx 都不再进这一条——它们在 openFile 上面一行就被办公窗接走了，
  // 读侧与版式侧全由办公窗那一页出（判据只有一处：officeKindByName 反查 08e 那张读者表）。
  // PDF 走 files/pdf 直传 + 浏览器侧 PDF.js（见 openDocument / fillDocPdf / ensurePdfJs）。
  // 服务端不再需要任何外部程序——原先那族"起 soffice 转 PDF"的依赖已整条退场。
  //
  // .doc 留在这一条，是因为它压根没有版式读者：08e 那张表里没有 doc 那一行，点开它只有正文。
  // 而正文侧对旧版二进制只能尽力抽字，所以这一形要额外插一句能力说明
  // （isLegacyDocFile 与 fmDocLegacyNote，住在 08e，与 layoutReaderByName 同族）。
  // 两路读者各自报自己读得动的清单，谁画得出谁说话；这一行只负责在请求发出之前把那扇门开着。
  var DOC_EXT_RE = /\.doc$/i;
  var PDF_EXT_RE = /\.pdf$/i;
  function isDocFile(name) { return DOC_EXT_RE.test(name || ''); }
  function isPdfFile(name) { return PDF_EXT_RE.test(name || ''); }

  // 旧版 .doc 的判据（isLegacyDocFile）与那句能力说明（fmDocLegacyNote）住在 08e（与版式页签的
  // 显隐判据 layoutReaderByName 同族）：这一格已贴着千行围栏。（docMarkdownBody 必须留在这一格——契约围栏按分片读它。）

  /** 把后端 warnings 并成正文末尾的引用块：截断位置、样式无法识别、纯图片页没有文字层——
   *  这几条决定「这份预览能不能当准」，画出来而不是藏在响应字段里。 */
  function docMarkdownBody(d) {
    var body = d.markdown || '';
    var ws = d.warnings || [];
    if (!ws.length) return body;
    var lines = ['\n\n解析提示：\n\n'];
    for (var i = 0; i < ws.length; i++) { lines.push('> ' + ws[i] + '\n'); }
    return body + lines.join('');
  }

  /** 文档预览（Markdown 路）：点开即弹窗；正文什么时候取，见下面那两句。 */
  function openDocMarkdown(path) {
    if (!S.worker) return;
    var name = String(path || '').split('/').pop();
    $('#fmName').textContent = name;
    FileModal.state = { name: name, path: path, editable: false, binary: true, doc: true };
    var preview = $('#fmBodyPreview');
    preview.innerHTML = '';
    var ta = $('#fmTextarea');
    ta.value = '';
    ta.readOnly = true;
    FileModal.updateLineNumbers();
    $('#fmSave').style.display = 'none';
    FileModal.switchTab('preview');
    $('#fileModal').classList.add('active');
    fmDocMarkdownLoad(path);
  }

  /** 取正文那一段。守卫按 path 比而不是按 state 对象：连点两份文件时，
   *  先发的那一条响应可能后到——画到新文件上就是「点 A 打开的是 B」。 */
  function fmDocMarkdownLoad(path) {
    var preview = $('#fmBodyPreview');
    preview.innerHTML = '';
    var loading = document.createElement('div');
    loading.className = 'fm-pdf-loading';
    loading.textContent = '正在解析文档…';
    preview.appendChild(loading);
    preview.classList.remove('empty');
    var ta = $('#fmTextarea');
    ta.value = '';
    ta.readOnly = true;
    FileModal.updateLineNumbers();
    api('GET', API + '/' + S.worker.id + '/files/doc?path=' + encodeURIComponent(path)).then(function (d) {
      if (!FileModal.state || FileModal.state.path !== path) return;
      preview.innerHTML = '<div class="mowen-content md-preview">' + md(docMarkdownBody(d)) + '</div>';
      // .doc 的能力说明插在正文前（不进 ta，见 fmDocLegacyNote 那条注释）。
      if (isLegacyDocFile(path)) preview.insertBefore(fmDocLegacyNote(), preview.firstChild);
      preview.classList.remove('empty');
      ta.value = d.markdown || '';
      FileModal.updateLineNumbers();
    }).catch(function (e) {
      if (!FileModal.state || FileModal.state.path !== path) return;
      preview.innerHTML = '<div class="fm-pdf-err"></div>';
      preview.querySelector('.fm-pdf-err').textContent = (e && e.message) || String(e);
      preview.classList.add('empty');
    });
  }

  // PDF 那一族（openDocument / fillDocPdf / fmPdfBar / ensurePdfJs）住在 08a-doc-pdf.js：
  // 这一格装着文件弹窗与调用追踪两族，已经顶到千行围栏，不再往里堆。

  /* ========================= 全屏文件编辑弹窗（FileModal） ========================= */
  var FileModal = {
    state: null,
    keywords: new Set(['public','private','protected','static','final','abstract','class','interface','enum','extends','implements','import','package','return','if','else','for','while','do','switch','case','break','continue','new','try','catch','finally','throw','throws','this','super','void','int','long','double','float','boolean','char','byte','short','null','true','false','var','let','const','function','def','fn','fun','val','mut','struct','impl','use','mod','pub','type','in','of','as','elif','then','end','yield','async','await','from','export','default']),

    open: function(name, content, path, editable) {
      // 图片文件：正文是二进制，文本读出来是乱码，直接走原始字节预览。
      if (isImageFile(name)) { this.openImage(path || name); return; }
      var full = content || '';
      var truncated = (full.length > 60000);
      var src = truncated ? full.slice(0, 60000) + '\n\n… (内容过大，仅预览前 60000 字符）' : full;
      $('#fmName').textContent = name;
      this.state = { name: name, path: path || null, dirty: false, editable: !!editable };
      // 预览区
      var isHtml = /\.html?$/i.test(name);
      var isMd = /\.(md|markdown)$/i.test(name);
      var isCode = /\.(txt|json|js|ts|jsx|tsx|java|py|go|css|xml|properties|log|c|cpp|h|hpp|rs|sh|bash|zsh|yml|yaml|ini|toml|sql|bat|ps1|gradle|kt|kts|swift|php|rb|pl|lua|vue|svelte)$/i.test(name);
      var preview = $('#fmBodyPreview');
      if (isHtml) {
        preview.innerHTML = '';
        var iframe = document.createElement('iframe');
        // 带上深色滚条那一段（01 分片 mowenWithIframeScrollbar）：iframe 是另一份文档，
        // 宿主页的 CSS 管不到它，不给就是一条系统白滚条横在深色界面里。
        iframe.srcdoc = mowenWithIframeScrollbar(src);
        preview.appendChild(iframe);
        preview.classList.remove('empty');
      } else if (isMd) {
        preview.innerHTML = '<div class="mowen-content md-preview">' + md(src) + '</div>';
        preview.classList.remove('empty');
      } else if (isCode) {
        preview.innerHTML = '<div class="mowen-content">' + this.highlight(src) + '</div>';
        preview.classList.remove('empty');
      } else {
        preview.innerHTML = '<div>该文件类型不支持预览</div>';
        preview.classList.add('empty');
      }
      // 源码（文本显示）区
      var ta = $('#fmTextarea');
      ta.value = full;
      ta.readOnly = !this.state.editable;
      this.updateLineNumbers();
      $('#fmSave').style.display = this.state.editable ? '' : 'none';
      this.switchTab('preview');
      $('#fileModal').classList.add('active');
    },

    /** 图片预览：<img> 直连 files/raw 原始字节端点（不走文本 read，避免二进制乱码）。 */
    openImage: function(path) {
      var name = String(path || '').split('/').pop();
      $('#fmName').textContent = name;
      this.state = { name: name, path: path, dirty: false, editable: false, binary: true };
      var preview = $('#fmBodyPreview');
      preview.innerHTML = '';
      var img = document.createElement('img');
      img.className = 'fm-img-preview';
      img.alt = name;
      img.addEventListener('error', function () {
        preview.innerHTML = '<div>图片加载失败或格式不支持</div>';
        preview.classList.add('empty');
      });
      img.src = API + '/' + S.worker.id + '/files/raw?path=' + encodeURIComponent(path);
      preview.appendChild(img);
      preview.classList.remove('empty');
      // 源码 tab 对二进制无意义：占位只读，隐藏保存按钮。
      var ta = $('#fmTextarea');
      ta.value = '（二进制图片文件，不支持文本查看与编辑）';
      ta.readOnly = true;
      this.updateLineNumbers();
      $('#fmSave').style.display = 'none';
      this.switchTab('preview');
      $('#fileModal').classList.add('active');
    },

    close: function() {
      var fm = $('#fileModal');
      if (!fm.classList.contains('active')) return;
      if (this.state && this.state.dirty) {
        if (!confirm('有未保存的修改，确定关闭？')) return;
      }
      fm.classList.remove('active');
      var preview = $('#fmBodyPreview');
      preview.innerHTML = ''; preview.classList.add('empty');
      $('#fmTextarea').value = '';
      $('#fmLineNumbers').textContent = '';
      $('#fmBodyPreview').classList.remove('active');
      $('#fmBodySource').classList.remove('active');
      // 版式那格清干净：下一次打开别的 docx 时，残留的上一份纸面会在请求回来前先画出一眼旧内容。
      // 只清纸面与提示条，不动工具栏外壳——它是常驻的静态骨架（见 08f-doc-edit.js），
      // 清掉它反而要重建一次、并把挂在按钮上的绑定一起丢掉。
      var lay = $('#fmBodyLayout');
      var paper = $('#fmFormatPaper');
      if (paper) paper.innerHTML = '';
      var note = $('#fmFormatNote');
      if (note) { note.hidden = true; note.innerHTML = ''; }
      if (typeof fmFmtReset === 'function') fmFmtReset();
      // 导航那一族一起复位：大纲、页码、缩放都是「这一份文件」的东西，
      // 留到下一份上就是一条点了会跳错地方的大纲，和一条说着 150% 却已经回到 100% 的状态栏。
      if (typeof fmNavReset === 'function') fmNavReset();
      // PDF 那一族的家当（观察器、每一页的像素缓冲、PDF.js 的 worker）单独交还：
      // 上面那两句只拆得掉 DOM，拆不掉一个 121 页的文档对象与几百 MB 的画布。
      if (typeof fmPdfReset === 'function') fmPdfReset();
      lay.classList.remove('active');
      lay.classList.remove('empty');
      $('#fmTabPreview').classList.add('active');
      $('#fmTabSource').classList.remove('active');
      $('#fmTabLayout').classList.remove('active');
      this.state = null;
    },

    highlight: function(code) {
      var kw = this.keywords;
      var re = /(\/\/[^\n]*|\/\*[\s\S]*?\*\/)|("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`(?:[^`\\]|\\.)*`)|\b(\d+(?:\.\d+)?)\b|([A-Za-z_$][A-Za-z0-9_$]*)/g;
      var esc = function(s) { return String(s == null ? '' : s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); };
      var hlLine = function(line) {
        var safe = esc(line); var out = '', last = 0, m;
        while ((m = re.exec(safe)) !== null) {
          out += safe.slice(last, m.index);
          if (m[1]) out += '<span class="c-comment">' + m[1] + '</span>';
          else if (m[2]) out += '<span class="c-string">' + m[2] + '</span>';
          else if (m[3]) out += '<span class="c-number">' + m[3] + '</span>';
          else if (m[4]) {
            var w = m[4];
            if (kw.has(w)) out += '<span class="c-keyword">' + w + '</span>';
            else if (/^\s*\(/.test(safe.slice(re.lastIndex))) out += '<span class="c-method">' + w + '</span>';
            else out += w;
          }
          last = re.lastIndex;
        }
        return out + safe.slice(last);
      };
      var lines = String(code || '').replace(/\r\n/g,'\n').split('\n');
      return lines.map(function(line, i) {
        return '<div class="code-line"><span class="line-num">' + (i+1) + '</span><span class="line-code">' + hlLine(line) + '</span></div>';
      }).join('');
    },

    switchTab: function(tab) {
      // 三个页签一个出口：未知值一律回「预览」，否则会出现三格全灭的中间态。
      // 「版式」只在**这一格有读者的那四种**上存在（docx / xlsx / pptx 由后端画，PDF 由浏览器画；
      // 判据住在 08e 那张表），其余格式收到 layout 同样回预览，不画一枚必然报错的格子。
      var st = this.state;
      if (tab !== 'source' && !(tab === 'layout' && st && st.path && layoutReaderByName(st.path))) tab = 'preview';
      fmSyncLayoutTab();
      var pairs = [
        ['preview', 'fmTabPreview', 'fmBodyPreview'],
        ['layout', 'fmTabLayout', 'fmBodyLayout'],
        ['source', 'fmTabSource', 'fmBodySource']
      ];
      for (var i = 0; i < pairs.length; i++) {
        var on = pairs[i][0] === tab;
        $('#' + pairs[i][1]).classList.toggle('active', on);
        $('#' + pairs[i][2]).classList.toggle('active', on);
      }
      if (tab === 'source') { this.updateLineNumbers(); this.syncScroll(); }
      if (tab === 'layout') openDocLayout();
    },

    updateLineNumbers: function() {
      var ta = $('#fmTextarea');
      var count = ta.value.split('\n').length;
      var nums = [];
      for (var i = 1; i <= count; i++) nums.push(i);
      $('#fmLineNumbers').textContent = nums.join('\n');
    },

    syncScroll: function() {
      var ta = $('#fmTextarea');
      $('#fmLineNumbers').scrollTop = ta.scrollTop;
    },

    onInput: function() {
      if (this.state) this.state.dirty = true;
      this.updateLineNumbers();
      this.syncScroll();
    },

    save: function() {
      if (!this.state || !this.state.path) return;
      var self = this;
      var content = $('#fmTextarea').value;
      api('POST', API + '/' + S.worker.id + '/files/write', { path: this.state.path, content: content })
        .then(function () {
          self.state.dirty = false;
          toast('已保存', 'ok');
        })
        .catch(fail);
    },

    bind: function() {
      var self = this;
      $('#fmClose').addEventListener('click', function() { self.close(); });
      $('#fileModal').addEventListener('click', function(e) { if (e.target.id === 'fileModal') self.close(); });
      $('#fmTabPreview').addEventListener('click', function() { self.switchTab('preview'); });
      $('#fmTabLayout').addEventListener('click', function() { self.switchTab('layout'); });
      $('#fmTabSource').addEventListener('click', function() { self.switchTab('source'); });
      $('#fmSave').addEventListener('click', function() { self.save(); });
      $('#fmTextarea').addEventListener('input', function() { self.onInput(); });
      $('#fmTextarea').addEventListener('scroll', function() { self.syncScroll(); });
      document.addEventListener('keydown', function(e) {
        if (!$('#fileModal').classList.contains('active')) return;
        if (e.key === 'Escape') { e.preventDefault(); self.close(); }
      });
    }
  };

  /**
   * 新建文件或目录。
   * dir 契约：省略＝建在当前浏览目录（S.fileDir）；给值＝建在**那个目录里**——右键菜单点在某个
   * 目录行上时传的就是那一行的路径，此时当前目录还没进去，不传参就会把文件建到上一层。
   */
  function newEntry(isDir, dir) {
    if (!S.worker) return;
    promptDialog(isDir ? '新目录名称' : '新文件名称（如 note.txt）', '').then(function (name) {
      if (name === null) return;
      name = name.trim();
      if (!name) return;
      var where = (dir === undefined ? S.fileDir : dir) || '';
      var base = (where && where !== '.') ? where + '/' + name : name;
      api('POST', API + '/' + S.worker.id + '/files', { path: base, isDir: isDir, content: '' })
        .then(function () { toast('已创建', 'ok'); return loadFiles(S.fileDir); })
        .catch(fail);
    });
  }

  // fileUp（「返回上级目录」那一枚）已随 2026-10-25 的树形改判整条撤掉：树一次列全、就地开合，
  // 不再有「站在某一层、退到上一层」这个动作，也没有 `..` 那一行可退。

  // ============================================================ 调用追踪

  // 排队消息已并入 sessionTaskList（会话任务列表），不再有独立 pending 列表。
  // 保留 loadPending 作为兼容别名，统一刷新 sessionTaskList（含去重缓存同步）。
  function loadPending() {
    return loadSessionTasks();
  }

  // 会话任务列表：当前会话全部 tasks（含所有状态），按顺序显示在 pending 下方
  function loadSessionTasks() {
    if (!S.worker || !S.sessionId) {
      renderSessionTasks([]);
      return Promise.resolve();
    }
    var url = API + '/' + S.worker.id + '/session-tasks?sessionId=' + encodeURIComponent(S.sessionId);
    return api('GET', url).then(function (list) {
      renderSessionTasks(list || []);
      // 任务列表是「这个会话到底还在不在跑」的服务端真相，也是刷新/切会话后唯一会到达的
      // 队列推送时机（那种场景下 busy 从未变过，setBusy(false) 钩子不会触发）。
      maybeFlushChatQueue(list || []);
      return list || [];
    });
  }
  function renderSessionTasks(list) {
    S.sessionTasks = list || [];
    var ul = $('#sessionTaskList');
    if (!ul) return;
    ul.innerHTML = '';
    // 同步去重缓存（原 renderPending 的职责，现并入此函数，排队消息已统一在 sessionTaskList）
    pendingTexts.clear();
    (list || []).forEach(function (t) { if (t.userText) pendingTexts.add(t.userText); });
    if (!S.sessionId) return;
    // 有任务时隐藏「当前没有积压消息」，无任务时显示
    var empty = $('#pendingEmpty');
    if (empty) empty.hidden = list.length > 0;
    // 按 id 建索引，用于计算任务链深度（沿 parent_task_id 递归），实现「task#1 下挂 task#2、task#3」的层级缩进（需求 8.6.3）。
    var byId = {};
    (list || []).forEach(function (t) { if (t && t.id) byId[t.id] = t; });
    function depthOfTask(t) {
      var d = 0, cur = t, guard = {};
      while (cur && cur.parentTaskId && byId[cur.parentTaskId] && !guard[cur.parentTaskId]) {
        guard[cur.parentTaskId] = true;
        cur = byId[cur.parentTaskId];
        if (++d > 12) break; // 防御异常深链
      }
      return d;
    }
    list.forEach(function (t) {
      // 状态徽章
      var statusMap = { pending: '排队中', running: '执行中', done: '已完成', failed: '失败', cancelled: '已取消', stopped: '已停止' };
      var statusCls = { pending: 'queue', running: 'running', done: 'done', failed: 'failed', cancelled: 'cancelled', stopped: 'stopped' };
      var effectiveStatus = t.status;
      var scls = statusCls[effectiveStatus] || 'queue';
      // 行上的状态类：左侧那条状态色竖条靠它上色（光看第二行的药丸扫不出哪条在跑）。
      var li = el('li', 'msg-item task-row st-' + scls);
      li.setAttribute('data-task-id', t.id || '');
      // 任务链层级缩进：派生任务相对父任务右移，直观呈现串链关系（需求 8.6.3）。
      var depth = depthOfTask(t);
      if (depth > 0) {
        li.style.marginLeft = (depth * 18) + 'px';
        li.classList.add('is-child');
      }
      var statusTag = el('span', 'mrole ' + scls, statusMap[effectiveStatus] || effectiveStatus);
      // 失败徽章可点击：展开/收起失败详情面板（数据由 session-tasks 接口的 errorMsg 字段携带）。
      if (t.status === 'failed') {
        statusTag.classList.add('fail-clickable');
        statusTag.title = '点击查看失败详情';
        statusTag.addEventListener('click', function (e) {
          e.stopPropagation();
          toggleTaskError(t, li, statusTag);
        });
      }
      var text = t.userText || '';
      var preview = text.length > 50 ? text.slice(0, 50) + '\u2026' : text;
      var top = el('div', 'mtop');
      top.appendChild(el('span', 'mpreview', preview || '\uff08\u7a7a\u6d88\u606f\uff09'));
      // 操作按钮组（右侧）：节点执行明细 + 删除
      var btns = el('span', 'task-btns');
      var traceBtn = el('button', 'pdel-btn trace-btn', ''); // 节点执行明细
      traceBtn.innerHTML = TK_TRACE_SVG;
      traceBtn.title = '查看该任务的节点执行明细';
      traceBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openTraceModal(t.id, preview);
      });
      btns.appendChild(traceBtn);
      // 提炼为工作流：把这条任务（含派生链）的成功执行轨迹归纳成一条可复用的工作流，
      // 生成后直接出现在工作流列表里。失败/未完成的任务由后端判掉并给出病因。
      var expBtn = el('button', 'pdel-btn exp-btn', '✦');
      expBtn.title = '从这条成功任务提炼执行经验，生成工作流';
      expBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openExperienceDialog({
          workerId: S.worker && S.worker.id, sessionId: S.sessionId,
          taskId: t.id, taskText: t.userText || ''
        });
      });
      btns.appendChild(expBtn);
      // 产物按钮
      var artBtn = el('button', 'pdel-btn artifacts-btn', ''); // 查看产出
      artBtn.innerHTML = TK_ART_SVG;
      artBtn.title = '查看该任务的文件产出清单';
      artBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        toggleTaskArtifacts(t.id, li, artBtn);
      });
      btns.appendChild(artBtn);
      // 调试按钮：展示/复现该任务的提交参数与异常信息
      var debugBtn = el('button', 'pdel-btn debug-btn', '');
      debugBtn.innerHTML = TK_DEBUG_SVG;
      debugBtn.title = '查看下游 LLM 请求详情（提交配置 / 工具 / 消息）';
      debugBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openTaskDebugModal(t);
      });
      btns.appendChild(debugBtn);
      // 回退按钮（↩）：两个判据都不许省，各管一件事 ——
      //   t.canRevert === true  这条链留下了开工基准（数据侧的历史事实）；
      //   gitUiOn()             本机现在跑得动 git（机器侧的现在，整类隐藏的唯一判据）。
      // 少前者会画出一个点开只回 404 的按钮，少后者会画出一个点开回 GIT_UNAVAILABLE 的按钮。
      if (t.canRevert === true && gitUiOn()) {
        var revBtn = el('button', 'pdel-btn revert-btn', '');
        revBtn.innerHTML = TK_REVERT_SVG;
        revBtn.title = '把这个任务（连同派生任务那一环）改过的文件恢复到它开工之前';
        revBtn.addEventListener('click', function (e) {
          e.stopPropagation();
          openTaskRevert(t);
        });
        btns.appendChild(revBtn);
      }
      // 删除按钮
      var delBtn = el('button', 'pdel-btn tdel-btn', '');
      delBtn.innerHTML = TK_DEL_SVG;
      delBtn.title = '删除该任务及其关联消息';
      delBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        deleteSessionTask(t);
      });
      btns.appendChild(delBtn);
      top.appendChild(btns);
      li.appendChild(top);
      var bottom = el('div', 'mbottom');
      // 状态标签放在时间前面
      bottom.appendChild(statusTag);
      // 发起者标记（需求 8.6.3）：目前任务只有用户发起这一种来源，统一标「我」。
      if (t.source === 'user' || !t.source) {
        bottom.appendChild(el('span', 'mrole user', '我'));
      }
      if (t.createdAt) bottom.appendChild(el('span', 'mtime', fmtTime(t.createdAt)));
      if (t.mode) bottom.appendChild(el('span', 'mrole ' + t.mode, t.mode));
      li.appendChild(bottom);
      li.title = text || '\uff08\u7a7a\u6d88\u606f\uff09';
      ul.appendChild(li);
    });
  }

  /** 点「失败」徽章：展开/收起该任务的失败详情面板。
   *  数据来源：session-tasks（REST + SSE 推送均附带）里 failed 任务的 errorMsg 字段，
   *  由后端从 agentloop_runs 最新一条 run 的 error_msg 提取（截断至 4000 字符）。 */
  function toggleTaskError(t, rowEl, badgeEl) {
    var next = rowEl.nextElementSibling;
    if (next && next.classList && next.classList.contains('task-error-panel')) {
      next.remove();
      badgeEl.classList.remove('active');
      return;
    }
    // 先收起其它已展开的失败详情（同列表同时只留一个，避免视觉噪音）
    var panels = $('#sessionTaskList').querySelectorAll('.task-error-panel');
    Array.prototype.forEach.call(panels, function (p) { p.remove(); });
    $('#sessionTaskList').querySelectorAll('.fail-clickable.active').forEach(function (b) { b.classList.remove('active'); });
    var panel = el('div', 'task-error-panel');
    var head = el('div', 'tep-head');
    head.appendChild(el('span', 'tep-title', '失败详情' + (t.failEndedAt ? ' · ' + fmtTime(t.failEndedAt) : (t.finishedAt ? ' · ' + fmtTime(t.finishedAt) : ''))));
    var closeBtn = el('button', 'pdel-btn tep-close', '\u00D7');
    closeBtn.title = '收起';
    closeBtn.addEventListener('click', function (e) {
      e.stopPropagation();
      panel.remove();
      badgeEl.classList.remove('active');
    });
    head.appendChild(closeBtn);
    panel.appendChild(head);
    var msg = t.errorMsg && String(t.errorMsg).trim()
      ? String(t.errorMsg).trim()
      : '无错误记录（任务未进入 agent loop 即失败，或运行审计记录已被清理）';
    panel.appendChild(el('pre', 'tep-body', msg));
    rowEl.parentNode.insertBefore(panel, rowEl.nextSibling);
    badgeEl.classList.add('active');
  }

  /** 打开任务调试弹窗：展示「该任务最新一次提交给下游 LLM 的完整请求」——提交配置 / 提交工具 / 提交数据(消息)。
   *  数据来源：/round-traces?taskId= 的 nodeRuns（model 节点运行时捕获，已落库 agentloop_node_runs.request_json），
   *  取其中 startedAt 最大、requestJson 里带 model 的那一条 —— 与「节点执行明细」同一份数据。 */
  function openTaskDebugModal(t) {
    if (!S.worker) { toast('请先选择 worker', 'warn'); return; }
    // 满屏窗体：与画布弹窗共用 rf-modal / rf-canvas-modal 规范（见 R-14）。
    // 调试弹窗的内容量级（配置 pill / 工具清单 / 完整消息体）远超普通弹窗，
    // 局限式窗体（旧实现固定 720px）会让所有内容挤在窄列里反复内部滚动。
    var overlay = el('div', 'modal rf-modal rf-canvas-modal n8n-debug-modal');
    overlay.id = 'taskDebugModal';
    var box = el('div', 'modal-box n8n-debug-box');

    var head = el('div', 'modal-head n8n-debug-head');
    head.appendChild(el('span', 'n8n-debug-title', '调试 · 下游 LLM 请求详情 · ' + (t.id || '').slice(0, 12)));

    // 工具栏：测试（重新清空并拉取）/ 复杂（原始 JSON 视图）/ 复制（输出格式 JSON 到剪贴板）
    var toolbar = el('div', 'n8n-debug-toolbar');
    var testBtn = el('button', 'n8n-debug-btn', '测试');
    testBtn.title = '重新清空弹窗并拉取最新节点执行记录（只读，不删除任务数据）';
    var complexBtn = el('button', 'n8n-debug-btn', '复杂');
    complexBtn.title = '切换「原始 JSON」完整视图（含 _nodeRunId / _startedAt 等元字段）';
    var copyBtn = el('button', 'n8n-debug-btn', '复制');
    copyBtn.title = '复制输出格式 JSON 到剪贴板';
    toolbar.appendChild(testBtn);
    toolbar.appendChild(complexBtn);
    toolbar.appendChild(copyBtn);
    head.appendChild(toolbar);

    var closeBtn = el('button', 'x n8n-debug-x', '×');
    closeBtn.title = '关闭';
    closeBtn.addEventListener('click', function () { overlay.remove(); });
    head.appendChild(closeBtn);
    box.appendChild(head);

    var body = el('div', 'modal-body n8n-debug-body');
    body.appendChild(el('div', 'n8n-debug-hint', '加载中…'));
    box.appendChild(body);
    overlay.appendChild(box);
    document.body.appendChild(overlay);

    var url = API + '/' + encodeURIComponent(S.worker.id) + '/round-traces?sessionId=' +
      encodeURIComponent(S.sessionId || '') + '&taskId=' + encodeURIComponent(t.id);
    var currentReq = null; // 最近一次 latestModelRequest，供 复杂/复制 复用
    var rawMode = false;   // 复杂视图开关

    // 根据 currentReq 重绘正文（rawMode 时直接输出完整原始 JSON）
    function paint() {
      body.innerHTML = '';
      if (!currentReq) {
        body.appendChild(el('div', 'n8n-debug-empty', '该任务暂无下游 LLM 请求记录。'));
        return;
      }
      if (rawMode) {
        var pre = el('pre', 'n8n-debug-pre n8n-debug-raw');
        pre.textContent = JSON.stringify(currentReq, null, 2);
        body.appendChild(pre);
      } else {
        try {
          renderLLMRequestDebug(body, currentReq);
        } catch (e) {
          // 渲染异常与「加载失败」区分开，避免把前端 bug 伪装成接口问题。
          log('err', 'ui', 'taskDebug render failed:', String((e && e.message) || e));
          body.innerHTML = '';
          body.appendChild(el('div', 'n8n-debug-empty', '渲染失败：' + esc(String((e && e.message) || e))));
        }
      }
    }

    // 本任务链的 nodeRuns 里挑「最近一次真正提交给下游 LLM 的请求」：
    // 只认本任务（taskId 精确匹配，链上派生任务的请求不算）、model 节点、requestJson 带 model。
    function pickLatestModelRequest(j) {
      var runs = (j && j.nodeRuns) || [];
      var best = null;
      for (var i = 0; i < runs.length; i++) {
        var nr = runs[i];
        if (!nr || (nr.nodeType || nr.node_type) !== 'model') continue;
        if ((nr.taskId || nr.task_id || '') !== t.id) continue;
        var req = nr.requestJson || nr.request_json;
        if (!req || !req.model) continue;
        var at = Number(nr.startedAt || nr.started_at || 0);
        if (!best || at >= best.at) best = { req: req, at: at, id: nr.id };
      }
      if (!best) return null;
      best.req._nodeRunId = best.id;
      best.req._startedAt = best.at;
      return best.req;
    }

    // 拉取并渲染本任务最新一次下游请求（测试按钮复用：清空弹窗 → 重新请求）
    function loadDebug() {
      body.innerHTML = '';
      body.appendChild(el('div', 'n8n-debug-hint', '加载中…'));
      api('GET', url).then(function (j) {
        if (!overlay.isConnected) return; // 用户已关闭
        var req = pickLatestModelRequest(j);
        if (!req) {
          currentReq = null;
          body.innerHTML = '';
          body.appendChild(el('div', 'n8n-debug-empty',
            '该任务暂无下游 LLM 请求记录（状态：' + (t.status || '未知') + '）。\n' +
            '可能尚未运行、未走到模型节点，或运行审计已清理。'));
          return;
        }
        currentReq = req;
        paint();
      }).catch(function (e) {
        if (!overlay.isConnected) return;
        currentReq = null;
        body.innerHTML = '';
        body.appendChild(el('div', 'n8n-debug-empty', '加载失败：' + esc(String((e && e.message) || e))));
      });
    }

    // 测试：重新清空并拉取最新节点执行记录（只读重拉，不删除任何任务数据）
    testBtn.addEventListener('click', function () { loadDebug(); });

    // 复杂：切换原始 JSON 完整视图（含 _nodeRunId / _startedAt 等元字段）
    complexBtn.addEventListener('click', function () {
      rawMode = !rawMode;
      complexBtn.classList.toggle('active', rawMode);
      complexBtn.textContent = rawMode ? '简洁' : '复杂';
      paint();
    });

    // 复制：把输出格式 JSON 写入剪贴板（复用全局 copyTextWithHint，含 execCommand 降级 + 气泡提示）
    copyBtn.addEventListener('click', function () {
      if (!currentReq) { toast('暂无可复制的数据', 'warn'); return; }
      copyTextWithHint(JSON.stringify(currentReq, null, 2), copyBtn);
    });

    loadDebug();
  }

  /**
   * 可折叠区块：默认收缩；点击标题展开/收起。返回 {el, body, set}。
   * 注意：本文件另有一个旧版 collapsibleSection(title, content, expanded)（供 renderRoundCard 用），
   * 二者同名会被后者覆盖（函数声明提升，后者胜出），故此处必须用独立名字 —— 见 docs/reflection-graph-canvas-design.md R-11。
   */
  function dbgCollapsibleSection(title, subtitle, bodyEl, opts) {
    opts = opts || {};
    var wrap = el('div', 'n8n-debug-sec n8n-debug-sec-collapsible');
    if (opts.child) wrap.classList.add('n8n-debug-sec-child');
    var head = el('div', 'n8n-debug-sec-title n8n-debug-sec-head');
    var chevron = el('span', 'n8n-debug-chevron');
    chevron.innerHTML = CARET_SVG;
    head.appendChild(chevron);
    head.appendChild(el('span', 'n8n-debug-sec-bar'));
    var labelWrap = el('span', 'n8n-debug-sec-label-wrap');
    labelWrap.appendChild(el('span', 'n8n-debug-sec-label', title));
    if (subtitle) labelWrap.appendChild(el('span', 'n8n-debug-sec-subtitle', subtitle));
    head.appendChild(labelWrap);
    var body = el('div', 'n8n-debug-sec-body');
    if (bodyEl) body.appendChild(bodyEl);
    wrap.appendChild(head);
    wrap.appendChild(body);
    var expanded = false;
    function set(on) {
      expanded = on;
      body.style.display = on ? '' : 'none';
      chevron.style.transform = on ? 'rotate(90deg)' : '';
      head.classList.toggle('expanded', on);
    }
    head.addEventListener('click', function () { set(!expanded); });
    set(!!opts.defaultOpen); // 必须显式初始化：否则 body 保持默认可见，并非「默认收缩」
    return { el: wrap, body: body, set: set };
  }

  /** 渲染下游 LLM 请求详情（n8n 深色风格）：提交配置 + 提交工具 + 提交数据/消息。默认全部折叠。 */
  function renderLLMRequestDebug(body, req) {
    // 元信息：捕获自哪个节点运行、何时提交
    if (req._nodeRunId || req._startedAt) {
      var meta = el('div', 'n8n-debug-meta');
      if (req._nodeRunId) meta.appendChild(el('span', 'n8n-debug-chip n8n-chip-purple', '节点运行 ' + String(req._nodeRunId).slice(0, 10)));
      if (req._startedAt) meta.appendChild(el('span', 'n8n-debug-chip', '提交于 ' + fmtTime(req._startedAt)));
      body.appendChild(meta);
    }

    function cfgPill(label, val, kind) {
      var c = el('div', 'n8n-debug-pill' + (kind ? ' n8n-pill-' + kind : ''));
      c.appendChild(el('span', 'n8n-debug-pill-k', label));
      c.appendChild(el('span', 'n8n-debug-pill-v', (val == null || val === '') ? '—' : String(val)));
      return c;
    }

    // 1) 提交配置
    var cfgGrid = el('div', 'n8n-debug-grid');
    cfgGrid.appendChild(cfgPill('模型', req.model, 'accent'));
    cfgGrid.appendChild(cfgPill('温度', req.temperature));
    cfgGrid.appendChild(cfgPill('最大Token', req.max_tokens));
    cfgGrid.appendChild(cfgPill('流式', req.stream === true ? '开启' : (req.stream === false ? '关闭' : req.stream)));
    if (req.thinking) cfgGrid.appendChild(cfgPill('思考', typeof req.thinking === 'object' ? 'enabled' : req.thinking));
    if (req.reasoning_effort) cfgGrid.appendChild(cfgPill('推理强度', req.reasoning_effort, 'green'));
    if (req.tool_choice) cfgGrid.appendChild(cfgPill('工具选择', req.tool_choice));
    var toolCount = (req.tools && req.tools.length) || 0;
    cfgGrid.appendChild(cfgPill('工具数', toolCount + ' 个', toolCount > 0 ? 'accent' : ''));
    var shown = { model: 1, temperature: 1, max_tokens: 1, stream: 1, thinking: 1, reasoning_effort: 1, tool_choice: 1, tools: 1, messages: 1, stream_options: 1, _nodeRunId: 1, _startedAt: 1 };
    Object.keys(req).forEach(function (k) {
      if (shown[k]) return;
      cfgGrid.appendChild(cfgPill(k, typeof req[k] === 'object' ? JSON.stringify(req[k]) : req[k]));
    });
    body.appendChild(dbgCollapsibleSection('提交配置', '来源：配置层', cfgGrid).el);

    // 2) 提交工具
    var toolWrap = el('div', 'n8n-debug-tools');
    if (toolCount > 0) {
      (req.tools || []).forEach(function (tdef) {
        var fn = (tdef && tdef.function) || {};
        var name = fn.name || (tdef && tdef.name) || '(未命名)';
        var desc = fn.description || '';
        if (desc.length > 140) desc = desc.slice(0, 140) + '…';
        var tp = el('div', 'n8n-debug-tool');
        tp.appendChild(el('span', 'n8n-debug-tool-name', name));
        if (desc) tp.appendChild(el('span', 'n8n-debug-tool-desc', desc));
        toolWrap.appendChild(tp);
      });
    } else {
      toolWrap.appendChild(el('div', 'n8n-debug-empty', '（无工具 / 纯对话请求）'));
    }
    body.appendChild(dbgCollapsibleSection('提交工具', '(' + toolCount + ' 个)', toolWrap).el);

    // 3) 提交消息 / 数据
    var msgWrap = el('div', 'n8n-debug-msgs');
    var msgs = req.messages || [];
    if (msgs.length === 0) {
      msgWrap.appendChild(el('div', 'n8n-debug-empty', '（无消息）'));
    } else {
      msgs.forEach(function (m, i) { msgWrap.appendChild(renderDebugMessage(m, i)); });
    }
    body.appendChild(dbgCollapsibleSection('提交数据 · 消息', '(' + msgs.length + ' 条)', msgWrap).el);
  }

  /** 渲染单条提交消息：默认可折叠收缩；工具调用作为子项也默认可折叠收缩。 */
  function renderDebugMessage(m, idx) {
    var role = m.role || 'unknown';
    var card = el('div', 'n8n-debug-msg n8n-msg-' + role);
    var head = el('div', 'n8n-debug-msg-head n8n-debug-msg-head-collapsible');
    var chevron = el('span', 'n8n-debug-chevron');
    chevron.innerHTML = CARET_SVG;
    head.appendChild(chevron);
    head.appendChild(el('span', 'n8n-debug-msg-idx', '#' + (idx + 1)));
    head.appendChild(el('span', 'n8n-debug-role n8n-role-' + role, role));
    if (role === 'assistant' && m.tool_calls && m.tool_calls.length) {
      head.appendChild(el('span', 'n8n-debug-sub', '含工具调用 ×' + m.tool_calls.length));
    } else if (role === 'tool') {
      head.appendChild(el('span', 'n8n-debug-sub', '工具结果' + (m.tool_call_id ? ' · ' + m.tool_call_id : '')));
    } else if (role === 'system') {
      head.appendChild(el('span', 'n8n-debug-sub', '系统提示'));
    }
    card.appendChild(head);

    var content = el('div', 'n8n-debug-msg-body');
    if (role === 'assistant' && m.tool_calls && m.tool_calls.length) {
      m.tool_calls.forEach(function (tc, ti) {
        content.appendChild(renderDebugToolCall(tc, ti, true));
      });
      if (m.content) {
        var at = el('div', 'n8n-debug-text');
        at.textContent = rtMsgText(m);
        content.appendChild(at);
      }
    } else {
      var c = m.content;
      if (typeof c === 'string') {
        var tx = el('div', 'n8n-debug-text');
        tx.textContent = c;
        content.appendChild(tx);
      } else if (c && Array.isArray(c)) {
        c.forEach(function (part) {
          if (!part) return;
          if (part.type === 'text') {
            var pt = el('div', 'n8n-debug-text');
            pt.textContent = part.text;
            content.appendChild(pt);
          } else if (part.type === 'image_url' || part.type === 'image') {
            content.appendChild(el('div', 'n8n-debug-sub', '[图片内容 ' + part.type + ']'));
          } else {
            content.appendChild(el('div', 'n8n-debug-sub', '[非文本块 ' + (part.type || '?') + ']'));
          }
        });
      } else if (c != null) {
        var pre2 = el('pre', 'n8n-debug-pre');
        pre2.textContent = JSON.stringify(c, null, 2);
        content.appendChild(pre2);
      } else {
        content.appendChild(el('div', 'n8n-debug-sub', '（空内容）'));
      }
    }
    card.appendChild(content);

    var expanded = false;
    content.style.display = 'none';
    head.addEventListener('click', function () {
      expanded = !expanded;
      content.style.display = expanded ? '' : 'none';
      chevron.style.transform = expanded ? 'rotate(90deg)' : '';
      head.classList.toggle('expanded', expanded);
    });
    return card;
  }

  /** 渲染单条工具调用：默认折叠，点击函数名展开参数。 */
  function renderDebugToolCall(tc, idx, collapsed) {
    var fn = tc.function || {};
    var wrap = el('div', 'n8n-debug-tc');
    var head = el('div', 'n8n-debug-tc-head');
    var chevron = el('span', 'n8n-debug-chevron');
    chevron.innerHTML = CARET_SVG;
    head.appendChild(chevron);
    head.appendChild(el('span', 'n8n-debug-tc-name', fn.name || ''));
    wrap.appendChild(head);

    var args = fn.arguments;
    if (typeof args === 'string') { try { args = JSON.parse(args); } catch (e) {} }
    var pre = el('pre', 'n8n-debug-pre');
    pre.textContent = (typeof args === 'string') ? args : JSON.stringify(args, null, 2);
    var body = el('div', 'n8n-debug-tc-body');
    body.appendChild(pre);
    wrap.appendChild(body);

    var expanded = !collapsed;
    body.style.display = collapsed ? 'none' : '';
    chevron.style.transform = collapsed ? '' : 'rotate(90deg)';
    head.addEventListener('click', function () {
      expanded = !expanded;
      body.style.display = expanded ? '' : 'none';
      chevron.style.transform = expanded ? 'rotate(90deg)' : '';
      head.classList.toggle('expanded', expanded);
    });
    return wrap;
  }
  function deleteSessionTask(t) {
    if (!t.id || !S.worker) return;
    confirmDialog('删除任务「' + (t.userText || t.id).slice(0, 30) + '」？\n将同时删除该任务的关联消息记录。').then(function (ok) {
      if (!ok) return;
      deleteSessionTaskById(t.id, false);
    });
  }

  /** 实际删除任务。silent=true 时不弹 toast，用于发送前批量清理。 */
  function deleteSessionTaskById(taskId, silent) {
    if (!taskId || !S.worker) return Promise.resolve();
    return fetch(API + '/' + S.worker.id + '/session-tasks/' + taskId, { method: 'DELETE' })
      .then(function (r) { return r.json(); })
      .then(function (j) {
        if (j.ok !== false) {
          if (!silent) toast('已删除（消息 ' + (j.data && j.data.messages || 0) + ' 条）', 'ok');
          loadHistory().catch(function () {});
          loadSessionTasks().catch(function () {});
        } else {
          if (!silent) toast(j.message || '删除失败', 'err');
        }
      })
      .catch(function () { if (!silent) toast('删除失败', 'err'); });
  }

  /**
   * 发送前：只删除本会话的「空壳任务」——非运行中 **且** 无任何产出（无 assistant 回复、无气泡）。
   *
   * ⚠ 历史缺陷：旧实现删除「所有非运行中任务」，而后端删除任务会级联删 messages + chat_events
   * （task_store.go::DeleteByID），等于每发一条新消息就把上一轮的会话上下文与聊天气泡清空。
   * 现在只清「空壳」（排队未执行 / 启动即失败、什么都没留下的任务），有真实产出的任务一律保留。
   * hasOutput 由后端下发（GET /session-tasks 与 SSE 任务列表，TaskStore.TaskIDsWithOutput）；
   * 字段缺失/旧数据时保守视为「有产出」，宁可不删，避免误删历史。
   */
  function deleteNonRunningSessionTasks() {
    if (!S.worker || !S.sessionId) return Promise.resolve();
    var tasks = (S.sessionTasks || []).filter(function (t) {
      if (!t.id || t.status === 'running') return false;
      return t.hasOutput === false;
    });
    if (!tasks.length) return Promise.resolve();
    return Promise.all(tasks.map(function (t) { return deleteSessionTaskById(t.id, true); }));
  }

  // ---- 任务产物查看（内联展开/收起）----

  function toggleTaskArtifacts(taskId, rowEl, btnEl) {
    if (!S.worker || !S.sessionId) { toast('请先选择 worker 和会话', 'warn'); return; }
    var existing = rowEl.querySelector('.task-artifacts-panel');
    if (existing) {
      // 已展开 → 收起
      existing.remove();
      btnEl.classList.remove('active');
      return;
    }
    // 展开：先显示 loading 面板
    var panel = el('div', 'task-artifacts-panel');
    panel.innerHTML = '<span class="art-loading">加载中\u2026</span>';
    rowEl.appendChild(panel);
    btnEl.classList.add('active');
    fetch(API + '/' + S.worker.id + '/session-tasks/' + taskId + '/artifacts?sessionId=' + encodeURIComponent(S.sessionId))
      .then(function (r) { return r.json(); })
      .then(function (j) {
        if (!panel.isConnected) return; // 已被移除
        panel.innerHTML = '';
        if (j.ok === false) {
          panel.appendChild(el('span', 'art-err', j.message || '加载失败'));
          return;
        }
        var files = (j.data && j.data.artifacts) || [];
        var count = (j.data && j.data.count) || 0;
        if (count === 0) {
          panel.appendChild(el('span', 'art-empty', '\uFF08\u65E0\u6587\u4EF6\u4EA7\u51FA\uFF09'));
          return;
        }
        var list = el('ul', 'art-file-list');
        files.forEach(function (f) {
          var item = el('li', 'art-file-item');
          var icon = el('span', 'art-file-icon', '');
          icon.innerHTML = mowenRowIcon(f, false);
          var name = el('span', 'art-file-name', f);
          item.appendChild(icon);
          item.appendChild(name);
          // 产物直达：点击经文件弹窗打开（html 可渲染预览）。
          item.title = '点击打开：' + f;
          item.style.cursor = 'pointer';
          (function (path) {
            item.addEventListener('click', function () { openFile(path); });
          })(f);
          list.appendChild(item);
        });
        var header = el('div', 'art-header');
        header.appendChild(el('span', 'art-count', count + ' \u4E2A\u6587\u4EF6'));
        panel.appendChild(header);
        panel.appendChild(list);
      })
      .catch(function () {
        if (panel.isConnected) panel.innerHTML = '<span class="art-err">\u52A0\u8F7D\u5931\u8D25</span>';
      });
  }
