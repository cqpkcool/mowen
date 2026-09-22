  function send() {
    if (!S.worker) return;
    ChatScroll.userLocked = false;
    var input = $('#chatInput');
    var text = (input.value || '').trim().replace(ATT_REF_RE, '').replace(/[ \t]+/g, ' ').trim();
    var atts = (S.attachments || []).slice();
    if (!text && !atts.length) { toast('请输入内容或选择文件', 'err'); return; }

    clearPlaceholder();
    input.value = '';
    S._fitInput && S._fitInput();
    refreshComposerButtons();
    clearAttachments();

    // 忙 → 只入本地队列，**一个请求都不发**（见「本地待发队列」一节）：这一轮结束后由 flushChatQueue
    // 按序推送，期间用户随时可以编辑、删除，或者点「插话」把它塞进正在跑的这一轮。
    if (S.busy) { enqueueChatQueue(text, atts); return; }
    deliver(text, atts);
  }

  /** 上传文件到服务端，返回 [{id,url,name,mime,size}]。所有模型都可用（后端不再限定图片）。 */
  function uploadFiles(files) {
    if (!files || !files.length) return Promise.resolve([]);
    var fd = new FormData();
    for (var i = 0; i < files.length; i++) fd.append('file', files[i]);
    return fetch('/api/ai/uploads', { method: 'POST', body: fd })
      .then(function (res) { return res.text(); })
      .then(function (txt) {
        var j = JSON.parse(txt);
        if (!j.ok) throw new ApiError(j.code || 'ERROR', j.message || '上传失败');
        return (j.data && j.data.items) || [];
      });
  }

  /** 正则：匹配输入框中的附件引用（[图片 N:...] 或 [文件 N:...]） */
  var ATT_REF_RE = /\[(?:图片|文件) (\d+):[^\]]*\]/g;

  /** 将附件渲染为输入框上方的视觉 chip（图标+文件名），hover 显示删除按钮。 */
  function renderAttachPreview() {
    var box = $('#attachPreview');
    if (!box) return;
    var list = S.attachments || [];
    box.innerHTML = '';
    var has = list.length > 0;
    box.hidden = !has;
    box.classList.toggle('hidden', !has);
    // 同步清理输入框中的旧引用文本
    var input = $('#chatInput');
    if (input) {
      var val = (input.value || '').trim().replace(ATT_REF_RE, '').replace(/\s{2,}/g, ' ').trim();
      input.value = val;
      S._fitInput && S._fitInput();
    }
    list.forEach(function (att, idx) {
      var isImg = att.kind === 'image';
      var chip = el('div', 'att-chip' + (isImg ? ' att-chip-img' : ' att-chip-file'));
      // 图标（SVG：图片=相框山景 / 文件=文档）
      var ico = el('span', 'att-ico');
      ico.innerHTML = isImg
        ? '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="M21 15l-5-5L5 21"/></svg>'
        : '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>';
      chip.appendChild(ico);
      // 文件名
      var name = el('span', 'att-name', att.name || (isImg ? '图片' : '文件'));
      chip.appendChild(name);
      // 删除按钮（hover 显示）
      var rm = el('button', 'att-rm', '\u00D7');
      rm.title = '移除 ' + (att.name || '');
      rm.addEventListener('click', function (e) {
        e.stopPropagation();
        S.attachments.splice(idx, 1);
        renderAttachPreview();
      });
      chip.appendChild(rm);
      chip.title = att.name || '';
      box.appendChild(chip);
    });
  }

  /** 清空已选图片（切换 worker / 发送后调用）。 */
  function clearAttachments() {
    S.attachments = [];
    S.skippedImages = [];
    renderAttachPreview();
    renderSkippedImages();
  }

  /** 渲染「被跳过的图片」持久提示行（无视觉模型选了图片时）。toast 仅作即时反馈，这里保证可见可关。 */
  function renderSkippedImages() {
    var box = $('#attachSkipped');
    if (!box) return;
    var list = S.skippedImages || [];
    box.innerHTML = '';
    if (!list.length) {
      box.hidden = true;
      box.classList.add('hidden');
      return;
    }
    box.hidden = false;
    box.classList.remove('hidden');
    var warn = el('span', 'skipped-warn', '⚠ ' + list.length + ' 张图片已跳过：当前模型无视觉能力');
    box.appendChild(warn);
    if (list.length <= 3) {
      var names = el('span', 'skipped-names', list.join('、'));
      box.appendChild(names);
    } else {
      var namesMore = el('span', 'skipped-names', list.slice(0, 3).join('、') + ' 等 ' + list.length + ' 张');
      box.appendChild(namesMore);
    }
    var rm = el('button', 'skipped-rm', '×');
    rm.title = '忽略此提示';
    rm.setAttribute('type', 'button');
    rm.addEventListener('click', function (e) {
      e.stopPropagation();
      S.skippedImages = [];
      renderSkippedImages();
    });
    box.appendChild(rm);
  }

  /** 非流式：同步 /chat，保持原逻辑。 */
  function submitSync(payload) {
    _stopRequested = false;  // 用户主动发消息：清除停止标记
    _streamDropCount = 0;
    setBusy(true);
    S.pending = (S.pending || 0) + 1;
    return api('POST', API + '/' + S.worker.id + '/chat', payload).then(function (data) {
      if (data && data.history && data.history.length) {
        if (historyCoversDom(data.history)) renderHistory(data.history);
        else log('warn', 'render', 'submitSync 跳过整帧重渲染：history 未覆盖 DOM 已有用户消息，防止丢消息');
      }
      if (data && data.success === false) toast('对话未成功：' + (data.error || '未知原因'), 'err');
      if (data && data.sessionId) { S.sessionId = data.sessionId; localStorage.setItem(LS_SESSION, data.sessionId); }
      // 聊天若由 worker 的 agent loop 画布驱动，给出可跳转的运行入口。
      if (data && data.agentLoopRunId && typeof window.openAgentLoopRun === 'function') {
        try {
          var chip = document.createElement('div');
          chip.className = 'al-run-chip';
          chip.textContent = '↳ 本次由 Agent Loop 画布驱动 · 查看运行';
          chip.title = '查看本次对话的画布运行详情';
          chip.addEventListener('click', function () { window.openAgentLoopRun(S.worker.id, data.agentLoopRunId); });
          var body = document.getElementById('chatBody');
          if (body) body.appendChild(chip);
        } catch (_) {}
      }
      return true;   // 已送到服务端（对话是否成功另说）
    }).catch(function (e) {
      if (e && e.code === 'DUPLICATE') { toast('该消息已在队列中', 'warn'); return true; }  // 服务端已有这条，别放回本地队列重投
      appendError(e.message); fail(e);
      return false;
    }).then(function (delivered) {
      S.pending = Math.max(0, (S.pending || 0) - 1);
      if (!S.pending) setBusy(false);
      loadSessions(S.sessionId, { heavy: false }).catch(function () {});
      loadPending().catch(function () {}); // 刷新去重缓存（与后端真实排队状态同步）
      return delivered !== false;
    });
  }

  /** 流式：先确保消费线程已订阅，再 POST 入队；输出由消费线程从出站总线渲染。 */
  function submitStreaming(payload) {
    _stopRequested = false;  // 用户主动发消息：清除停止标记，允许新的 SSE 连接正常工作
    _streamDropCount = 0;     // 重置断流计数
    setBusy(true);
    S.pending = (S.pending || 0) + 1;
    // 【修复】Producer 先于 Consumer：旧逻辑 ensureTail() 在 api() 之前执行，
    // consumer 向 /chat/stream 查询时任务尚未启动 → 服务端返回非 SSE → consumer 关闭。
    // 等 producer 真正触发任务后 SSE 流无人监听，导致长任务无实时渲染。
    // 新逻辑：先发送消息触发任务，再建立消费连接（此时服务端已有运行中任务，consumer 能正确接上）。
    return api('POST', API + '/' + S.worker.id + '/chat/stream', payload).then(function (data) {
      // 同步服务端返回的 sessionId（确保后续请求使用同一会话）
      if (data && data.sessionId) {
        S.sessionId = data.sessionId;
        localStorage.setItem(LS_SESSION, data.sessionId);
      }
      // Producer 成功后重建消费连接：任务已在服务端运行，consumer 可接上 SSE 流
      return ensureTail();
    }).then(function () {
      loadSessions(S.sessionId, { heavy: false }).catch(function () {});
      return true;   // 投递成功：本地队列可以把这条摘掉
    }).catch(function (e) {
      S.pending = Math.max(0, (S.pending || 0) - 1);
      if (!S.pending) setBusy(false);
      if (e && e.code === 'DUPLICATE') { toast('该消息已在队列中', 'warn'); return true; }
      var msg = e && e.message ? e.message : '提交失败';
      appendError(msg);
      toast(msg, 'err');  // 双重提示：聊天区错误气泡 + 顶部 toast，确保用户可见
      return false;
    }).then(function (delivered) {
      // 无论成功/失败，刷新 pending 去重缓存（与后端真实状态同步；DUPLICATE 被拒后自动允许重试）
      loadPending().catch(function () {});
      return delivered;
    });
  }

  /** 清除首屏占位（空会话提示），避免与真实消息混排。 */
  function clearPlaceholder() {
    var body = $('#chatBody');
    var ph = $('#chatPlaceholder');
    if (ph && ph.parentNode) ph.parentNode.removeChild(ph);
    var placeholder = body.querySelector('.placeholder');
    if (placeholder) body.removeChild(placeholder);
  }

  // ============================================================ 斜杠指令面板（/ 启动器：指令 + 技能）
  // 输入以 / 开头的词时弹出；列出内置指令与已加载技能，支持过滤、键盘导航与选择插入。
  // 指令中 clear / new 由前端直接执行，其余插入 /token（伪命令，由模型解释）；技能插入 /<技能名>。
  var SLASH_COMMANDS = [
    { cmd: 'help',   title: '帮助',     desc: '显示可用命令与用法说明' },
    { cmd: 'recap',  title: '会话总结', desc: '让助手总结当前会话要点（伪命令，由模型处理）' },
    { cmd: 'export', title: '导出会话', desc: '导出当前会话为文件（伪命令，由模型处理）' },
    { cmd: 'clear',  title: '清空会话', desc: '清空当前会话的全部消息', run: 'clear' },
    { cmd: 'new',    title: '新建会话', desc: '新建一个会话', run: 'new' },
    { cmd: 'skills', title: '列出技能', desc: '列出当前已加载的全部技能' },
    { cmd: 'tools',  title: '列出工具', desc: '列出当前 worker 可用的 function 工具' }
  ];

  var S_slash = { open: false, items: [], index: 0, wordStart: 0 };

  // ============================================================ 通用自动完成面板辅助（斜杠 / @ 共用）
  // caretWord / setPaletteIndex / open|closePaletteDom / insertTokenAtCaret / attachPaletteDelegation
  // 被下方「/ 指令」与「@ 文件」两套面板复用，消除重复实现。

  /** 取 caret 处「以 trigger 开头、且不含空格」的当前词；否则返回 inactive。 */
  function caretWord(trigger) {
    var ta = $('#chatInput');
    if (!ta) return { active: false };
    var val = ta.value;
    var pos = (ta.selectionStart != null) ? ta.selectionStart : val.length;
    var before = val.slice(0, pos);
    var sp = before.lastIndexOf(' ');
    var word = before.slice(sp + 1);
    if (word.charAt(0) === trigger && word.indexOf(' ') < 0) {
      return { active: true, query: word.slice(1), wordStart: sp + 1, wordEnd: pos };
    }
    return { active: false };
  }

  function setPaletteIndex(state, boxId, i) {
    if (!state.items.length) return;
    state.index = (i + state.items.length) % state.items.length;
    var box = $(boxId);
    if (!box) return;
    Array.prototype.forEach.call(box.querySelectorAll('.slash-item'), function (el, idx) {
      el.classList.toggle('active', idx === state.index);
    });
    var act = box.querySelector('.slash-item.active');
    if (act) act.scrollIntoView({ block: 'nearest' });
  }

  function openPaletteDom(state, boxId) {
    var box = $(boxId);
    if (box) box.hidden = false;
    state.open = true;
  }

  function closePaletteDom(state, boxId, resetFn) {
    var box = $(boxId);
    if (box) box.hidden = true;
    state.open = false;
    state.items = [];
    state.index = 0;
    if (resetFn) resetFn();
  }

  /** 把 prefix+token+空格 插入 caret 当前 trigger 词处并保留焦点（斜杠/ @ 共用）。 */
  function insertTokenAtCaret(triggerChar, prefix, token, ta) {
    var st = caretWord(triggerChar);
    var wordStart = st.active ? st.wordStart : (ta.value.lastIndexOf(triggerChar) >= 0 ? ta.value.lastIndexOf(triggerChar) : 0);
    var pos = (ta.selectionStart != null) ? ta.selectionStart : ta.value.length;
    var before = ta.value.slice(0, wordStart);
    var after = ta.value.slice(pos);
    var ins = prefix + token + ' ';
    ta.value = before + ins + after;
    var caret = (before + ins).length;
    ta.setSelectionRange(caret, caret);
    ta.focus();
    if (S._fitInput) S._fitInput();
    refreshComposerButtons();
  }

  /** 事件委托：面板只绑定一次，点击/悬停按 data-i 派发到 state.items。 */
  function attachPaletteDelegation(boxId, state, applyFn) {
    var box = $(boxId);
    if (!box || box._pb) return;
    box._pb = true;
    box.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var el = e.target.closest('.slash-item');
      if (!el) return;
      applyFn(state.items[+el.getAttribute('data-i')]);
    });
    box.addEventListener('mouseover', function (e) {
      var el = e.target.closest('.slash-item');
      if (!el) return;
      setPaletteIndex(state, boxId, +el.getAttribute('data-i'));
    });
  }

  /** 按 query 过滤：内置指令 + 已加载技能（复用 S.catSkills）。 */
  function slashBuildItems(query) {
    var q = (query || '').toLowerCase();
    var cmds = SLASH_COMMANDS.filter(function (c) {
      if (!q) return true;
      return c.cmd.toLowerCase().indexOf(q) >= 0
        || c.title.toLowerCase().indexOf(q) >= 0
        || (c.desc || '').toLowerCase().indexOf(q) >= 0;
    }).map(function (c) {
      return { kind: 'cmd', token: c.cmd, title: c.title, desc: c.desc, run: c.run };
    });
    var skills = (S.catSkills || []).filter(function (s) {
      if (!q) return true;
      return (s.name || '').toLowerCase().indexOf(q) >= 0
        || (s.label || '').toLowerCase().indexOf(q) >= 0
        || (s.desc || '').toLowerCase().indexOf(q) >= 0;
    }).map(function (s) {
      return { kind: 'skill', token: s.name, title: s.label || s.name, desc: s.desc || '' };
    });
    return cmds.concat(skills);
  }

  /** 输入框内容变化时调用：决定显示 / 隐藏面板并刷新列表。 */
  function updateSlashMenu() {
    var st = caretWord('/');
    if (!st.active) { closeSlashMenu(); return; }
    var items = slashBuildItems(st.query);
    S_slash.items = items;
    S_slash.wordStart = st.wordStart;
    S_slash.index = 0;
    if (!items.length) { closeSlashMenu(); return; }
    renderSlashMenu(items);
    openPaletteDom(S_slash, '#slashMenu');
  }

  function renderSlashMenu(items) {
    var box = $('#slashMenu');
    if (!box) return;
    if (!items.length) { box.innerHTML = '<div class="slash-empty">无匹配项</div>'; return; }
    var html = '';
    var lastKind = null;
    items.forEach(function (it, i) {
      if (it.kind !== lastKind) {
        html += '<div class="slash-group">' + (it.kind === 'cmd' ? '指令' : '技能') + '</div>';
        lastKind = it.kind;
      }
      var active = (i === S_slash.index) ? ' active' : '';
      html += '<div class="slash-item' + active + '" data-i="' + i + '">';
      html += '<span class="slash-badge slash-badge-' + it.kind + '">' + (it.kind === 'cmd' ? '指令' : '技能') + '</span>';
      html += '<div class="slash-text"><div class="slash-name">/' + escHtml(it.token) + '</div>';
      if (it.desc) html += '<div class="slash-desc">' + escHtml(it.desc) + '</div>';
      html += '</div></div>';
    });
    box.innerHTML = html;
    var act = box.querySelector('.slash-item.active');
    if (act) act.scrollIntoView({ block: 'nearest' });
  }

  function setSlashIndex(i) { setPaletteIndex(S_slash, '#slashMenu', i); }
  function slashMove(d) { setSlashIndex(S_slash.index + d); }
  function closeSlashMenu() { closePaletteDom(S_slash, '#slashMenu'); }

  /** 选中某项：clear/new 直接执行，其余把 /token + 空格插入 caret 当前 / 词处并保留焦点。 */
  function applySlash(it) {
    if (!it) return;
    if (it.run === 'clear') { closeSlashMenu(); clearChat(); return; }
    if (it.run === 'new') { closeSlashMenu(); newSession(); return; }
    var ta = $('#chatInput');
    insertTokenAtCaret('/', '/', it.token, ta);
    closeSlashMenu();
  }

  // ============================================================ @ 文件引用面板（@ 启动器：引用对话文件）
  // 输入 @ 弹出当前 worker 工作区文件列表（支持子目录下钻），选中文件插入 @<相对路径> 引用，模型/工具按工作区解析。
  var S_at = { open: false, items: [], index: 0, wordStart: 0, dir: '.', entries: null };

  function atLoadEntries(dir, cb) {
    if (!S.worker) { cb([]); return; }
    api('GET', API + '/' + S.worker.id + '/files?path=' + encodeURIComponent(dir || '.'))
      .then(function (d) { cb(d.entries || []); })
      .catch(function () { cb([]); });
  }

  function atParentDir(dir) {
    if (!dir || dir === '.' || dir === '' || dir === '/') return '.';
    var parts = String(dir).split('/');
    parts.pop();
    return parts.length ? parts.join('/') : '.';
  }

  /** caret 处「以 @ 开头、且不含空格」的当前词（复用通用 caretWord）。 */
  function atFilter(entries, q) {
    q = (q || '').toLowerCase();
    var list = (entries || []).filter(function (f) {
      if (!q) return true;
      return (f.name || '').toLowerCase().indexOf(q) >= 0
        || (f.path || '').toLowerCase().indexOf(q) >= 0;
    });
    list.sort(function (a, b) {
      if (!!a.isDir !== !!b.isDir) return a.isDir ? -1 : 1;
      return (a.name || '').localeCompare(b.name || '');
    });
    return list;
  }

  /** 输入框内容变化时调用：决定显示 / 隐藏 @ 面板并刷新列表（首次进入目录异步拉取）。 */
  function updateAtMenu() {
    var st = caretWord('@');
    if (!st.active) { closeAtMenu(); return; }
    S_at.wordStart = st.wordStart;
    S_at.index = 0;
    if (S_at.entries == null) {
      openPaletteDom(S_at, '#atMenu');
      renderAtMenu([], true);
      atLoadEntries(S_at.dir, function (entries) {
        S_at.entries = entries;
        if (!caretWord('@').active) return; // 拉取期间已失焦 / 关闭
        renderAtMenu(atFilter(entries, st.query));
      });
      return;
    }
    renderAtMenu(atFilter(S_at.entries, st.query));
    openPaletteDom(S_at, '#atMenu');
  }

  function renderAtMenu(items, loading) {
    var box = $('#atMenu');
    if (!box) return;
    if (loading && (!items || !items.length)) { box.innerHTML = '<div class="slash-empty">加载中…</div>'; return; }
    var showUp = S_at.dir !== '.' && S_at.dir !== '' && S_at.dir !== '/';
    var rows = [];
    if (showUp) rows.push({ kind: 'up', name: '..', path: atParentDir(S_at.dir), isDir: true });
    (items || []).forEach(function (f) {
      rows.push({ kind: f.isDir ? 'dir' : 'file', name: f.name, path: f.path, isDir: !!f.isDir, size: f.size, modifiedAt: f.modifiedAt });
    });
    S_at.items = rows;
    if (!rows.length) { box.innerHTML = '<div class="slash-empty">无匹配文件</div>'; return; }
    var html = '';
    rows.forEach(function (it, i) {
      var active = (i === S_at.index) ? ' active' : '';
      var badge = it.kind === 'up' ? '上级' : (it.kind === 'dir' ? '目录' : '文件');
      var bcls = it.kind === 'up' ? 'up' : (it.kind === 'dir' ? 'dir' : 'file');
      var meta = '';
      if (it.kind === 'file') {
        meta = (it.path && it.path !== it.name ? it.path + ' · ' : '') + fmtSize(it.size || 0);
        if (it.modifiedAt) meta += ' · ' + fmtTime(it.modifiedAt);
      } else if (it.kind === 'dir') {
        meta = it.path;
      } else {
        meta = atParentDir(S_at.dir);
      }
      html += '<div class="slash-item' + active + '" data-i="' + i + '">';
      html += '<span class="slash-badge slash-badge-' + bcls + '">' + badge + '</span>';
      html += '<div class="slash-text"><div class="slash-name">' + escHtml(it.name) + '</div>';
      if (meta) html += '<div class="slash-desc">' + escHtml(meta) + '</div>';
      html += '</div></div>';
    });
    box.innerHTML = html;
    var act = box.querySelector('.slash-item.active');
    if (act) act.scrollIntoView({ block: 'nearest' });
  }

  function setAtIndex(i) { setPaletteIndex(S_at, '#atMenu', i); }
  function atMove(d) { setAtIndex(S_at.index + d); }
  function closeAtMenu() { closePaletteDom(S_at, '#atMenu', function () { S_at.dir = (S.fileDir || '.'); S_at.entries = null; }); }

  /** 选中某项：目录 / 上级 下钻，文件插入 @<相对路径> 引用。 */
  function applyAtRef(it) {
    if (!it) return;
    if (it.kind === 'up' || it.isDir) { atDrill(it.path); return; }
    var ta = $('#chatInput');
    insertTokenAtCaret('@', '@', it.path, ta);
    closeAtMenu();
  }

  /** 下钻到某目录：把 caret 处的 @ 词重置为纯 @，重载该目录条目并保持面板打开。 */
  function atDrill(dirPath) {
    S_at.dir = dirPath;
    S_at.entries = null;
    var ta = $('#chatInput');
    var st = caretWord('@');
    if (st.active) {
      var pos = (ta.selectionStart != null) ? ta.selectionStart : ta.value.length;
      var before = ta.value.slice(0, st.wordStart);
      var after = ta.value.slice(pos);
      ta.value = before + '@' + after;
      var caret = (before + '@').length;
      ta.setSelectionRange(caret, caret);
      if (S._fitInput) S._fitInput();
    }
    updateAtMenu();
  }

  function pump(reader) {
    var dec = new TextDecoder('utf-8');
    var buf = '';
    var MAX_BUF = 8 * 1024 * 1024; // A4：单帧缓冲上限 8MB，超限丢弃已缓冲内容，防长会话 done 帧拖垮标签页
    function step() {
      return reader.read().then(function (r) {
        if (r.done) return null;
        _tailLastChunk = Date.now(); // 看门狗：任何分块到达即视为连接存活（含 keepalive 注释分块）
        buf += dec.decode(r.value, { stream: true });
        var idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          var frame = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          handleFrame(frame);
        }
        if (buf.length > MAX_BUF) {
          log('err', 'frame', '单帧缓冲 > 8MB，丢弃最旧一半并保留尾部待重同步');
          buf = buf.slice(buf.length - (MAX_BUF >> 1));
          S._frameOverflows = (S._frameOverflows || 0) + 1;
        }
        return step();
      });
    }
    return step();
  }

  function handleFrame(frame) {
    var name = '';
    var dataLines = [];
    frame.split('\n').forEach(function (line) {
      if (line.indexOf('event:') === 0) name = line.slice(6).trim();
      else if (line.indexOf('data:') === 0) dataLines.push(line.slice(5).trim());
      // ": xxx" 为保活注释，忽略
    });
    if (!name) return;
    var data = {};
    if (dataLines.length) {
      // P1-3：坏帧静默降级成 {} 会让该帧「看起来成功了」却什么也没做，是典型隐形故障。记缓冲留痕。
      try { data = JSON.parse(dataLines.join('\n')) || {}; }
      catch (e) { data = {}; log('err', 'frame', 'JSON 解析失败 event=' + name + ':', e && e.message); }
    }
    try {
      dispatch(name, data); // A3：单帧渲染异常不应杀死整个 pump 循环，坏帧跳过并留痕
    } catch (e) {
      log('err', 'frame', 'dispatch 失败 event=' + name + ':', e && e.message);
    }
  }

  function newLive() {
    var body = $('#chatBody');
    var wrap = el('div', 'tmsg assistant');
    var aname = assistantName();
    var who = el('div', 'who');
    var avatar = el('span', 'who-avatar wx-avatar wx-avatar-sm', aname.charAt(0).toUpperCase());
    who.appendChild(avatar);
    who.appendChild(document.createTextNode(' ' + aname));
    wrap.appendChild(who);
    // 推理：流式期间先隐藏，内容到达后转为折叠行
    var reasoningWrap = el('div', 'tool-inline');
    var rrow = el('div', 'tool-inline-row');
    var ricon = el('span', 'tool-icon');
    ricon.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 5v14M5 12h14"/></svg>';
    var rlabel = el('span', 'tool-label', '推理中...');
    // 整行可点击展开/收起，不再单独放展开箭头按钮（冗余图标）
    rrow.appendChild(ricon); rrow.appendChild(rlabel);
    var rpanel = el('div', 'tool-panel');
    rpanel.style.display = 'none';
    var rcard = el('div', 'toolcard reasoning-card');
    var rth = el('div', 'th');
    rth.appendChild(el('span', 'tname', '推理'));
    rcard.appendChild(rth);
    var rtext = el('div', 'rtext');
    rcard.appendChild(rtext);
    rpanel.appendChild(rcard);
    reasoningWrap.appendChild(rrow);
    reasoningWrap.appendChild(rpanel);
    // 点击切换
    rrow.addEventListener('click', function () {
      var visible = rpanel.style.display !== 'none';
      rpanel.style.display = visible ? 'none' : '';
      reasoningWrap.classList.toggle('expanded', !visible);
    });
    reasoningWrap.style.display = 'none';
    var bubble = el('div', 'bubble');
    wrap.appendChild(reasoningWrap);
    wrap.appendChild(bubble);
    // 本轮已报过 todo 清单的话，把步骤芯片搬到这个新气泡的尾部（实时进度只跟最新气泡）
    mountLiveSteps(wrap);
    body.appendChild(wrap);
    // 执行轨迹：把轨迹容器挂到当前助手消息内、回复气泡之前（node_run 可能早于本调用，已在 Trace 内缓冲）
    if (window.Trace && window.Trace.bindLive) { try { Trace.bindLive(wrap); } catch (e) {} }
    // 轨迹节点已就位（缓冲的 node_run 已 flush）：把缓冲的工具帧落位到「执行工具」节点名下
    flushPendingToolFrames();
    ChatScroll.scroll();  // 智能滚动：用户上翻时不强制跟手
    S._liveMountLost = false;  // 挂载点已复位：node_run 帧不必再补一次重挂（见 renderHistory 收尾）
    return { wrap: wrap, bubble: bubble, reasoning: reasoningWrap, rtext: rtext, rlabel: rlabel, text: '', tools: {}, _garbageCleared: false,
             // 推理正文的本地缓冲与乱码增量计数器（见 onReasoning），rlabel 是「上一次写出去的文案」
             rbuf: '', _gLen: 0, _gMean: 0, _rlabel: '' };
  }

  function ensureLive() {
    if (!S.live) S.live = newLive();
    return S.live;
  }

  /** 事件帧路由：把 SSE 事件分发到对应的处理器。 */
  function dispatch(name, data) {
    switch (name) {
      case 'history':   return onHistory(data);
      case 'delta':     return onDelta(data);
      case 'reasoning': return onReasoning(data);
      case 'reset':     return onReset();
      case 'error':     return onError(data);
      case 'done':      return onDone(data);
      case 'event':     return onEventFrame(data);
    }
  }

  // 生产中点刷新：服务端先下发权威历史（含已落库的用户输入与历史轮次）再重放本轮流式输出，
  // 既不与已落库 history 重复，也不会错流到别的 (worker,session)，刷新绝不丢消息。
  //
  // 防护：historyForReconnect 会截断最后一条 user 之后的 assistant（假设后续由 delta 帧重建）。
  // 当 assistant 已通过后端原地更新落库、无 delta 帧重建时，SSE history
  // 是 loadHistory 已渲染数据的子集。若直接 renderHistory 会 innerHTML='' 清掉完整数据导致丢消息。
  // 因此仅当 SSE history 数据量 > 当前 DOM 子节点数时才执行替换（SSE 数据更完整才覆盖）。
  function onHistory(data) {
    // history 帧随 reset 帧下发，reset 帧已经把「是否允许覆盖」记录到 _historyReplaceAllowed。
    // 非续连/刷新场景（正常发送新消息后服务端产出的 reset+history）禁止覆盖 DOM，
    // 否则会把本地已渲染的用户气泡或前一条助手回复清空。
    var allowed = _historyReplaceAllowed;
    _historyReplaceAllowed = false;  // 消费一次即复位
    if (data && data.history && data.history.length > 0) {
      if (!allowed) {
        log('log', 'render', 'onHistory 跳过（非续连/刷新场景，禁止覆盖 DOM）');
        return;
      }
      var body = $('#chatBody');
      // 只统计「消息级」直接子节点：.round-sep（轮次分隔）在 history 里没有对应条目，
      // 计入会让 domCount 虚高 → 权威 history 被误判为「不比 DOM 更完整」而整帧跳过 → 本轮新消息永久丢失。
      // 消息级节点共三类：.tmsg（用户/助手/评审/提示/错误气泡）、.toolcard（流式中的工具卡）、
      // .tool-inline（history 里 role=tool 的行）。嵌套的 .tool-inline（推理折叠行/提示详情）不计，故用子选择器。
      var domCount = document.querySelectorAll('#chatBody > .tmsg, #chatBody > .toolcard, #chatBody > .tool-inline').length;
      if (domCount > 0 && data.history.length <= domCount) {
        log('log', 'render', 'onHistory 跳过（DOM已有', domCount, '条 ≥ SSE history', data.history.length, '条，防止截断覆盖）');
        return;
      }
      // 安全网：即便数量占优，也要确认不会丢消息（DONE/reset 帧的 history 可能因 session 取数错误而缺消息）
      if (!historyCoversDom(data.history)) {
        log('warn', 'render', 'onHistory 跳过整帧重渲染：history 未覆盖 DOM 已有用户消息，防止丢消息（点 worker 刷新可恢复）');
        return;
      }
      renderHistory(data.history);
    }
  }

  // 内容归一化：仅裁「整条消息级」的首位空白/首空行；整体仅空白时返回 ''（避免空气泡）。
  // 注意：绝不对单帧 delta 内部做裁剪，以免破坏流式与代码块边界；真实内容到达后 /^\\s+/ 即 no-op。
  function normalizeContent(text) {
    var s = String(text == null ? '' : text);
    return s.replace(/^\s+/, '');
  }

  function onDelta(data) {
    // 模型节点（画布）的流式产出：归位到「模型思考」轨迹节点名下（中间过程），
    // 最终答复节点则仍走气泡。后端已在 delta 帧打上 nodeType/nodeId/step 标签；
    // step 为该节点本次执行轮次，用 nodeId#step 复合键唯一定位，多轮反射循环互不串写。
    if (data && data.nodeType === 'model' && data.nodeId && window.Trace) {
      var isFinal = window.Trace.isFinalAnswerMode && window.Trace.isFinalAnswerMode();
      if (!isFinal) {
        var mkey = data.nodeId + '#' + (data.step != null ? data.step : 0);
        window.Trace.appendModelOutput(mkey, data.text || '');
        return;
      }
      // 最终答复节点：继续下方气泡渲染逻辑
    }
    var lv = ensureLive();
    lv.text += (data.text || '');
    lv.text = normalizeContent(lv.text);   // 流式累积中持续裁首位空白，真实内容到达后即不再触发
    if (!lv.text) { ChatScroll.scroll(); return; }  // 纯空白帧：不落空气泡
    // 快路径：纯文本（无 markdown 标记）直接用 textContent，避免每帧全量重解析 md()（长回复 O(n²)）
    if (!hasMd(lv.text)) {
      lv._mdQueued = false;  // 文本已同步覆盖，挂起的 md 渲染不再需要
      lv.bubble.textContent = lv.text;
    } else if (!lv._mdQueued) {
      // 慢路径按帧合并：高频 delta 只排一次 rAF，避免每帧全量 md() 重解析
      lv._mdQueued = true;
      requestAnimationFrame(function () {
        lv._mdQueued = false;
        if (S.live !== lv || !lv.text) return;  // done/切会话后 live 已回收，不写游离节点
        lv.bubble.innerHTML = md(lv.text);
        ChatScroll.scroll();
      });
    }
    ChatScroll.scroll();  // 流式文本：智能滚动
    requestCtxUsageRefresh();  // 上下文用量实时刷新（节流）
  }

  // 有意义字符计数（字母/数字/CJK），口径与 isModelGarbageText 的字符类逐位对齐。
  // 为什么要单独一个「只扫本次增量」的函数：整串 replace(/[^…]/g,'') 每来一个 token 就复制
  // 一遍全文，是 O(n²) 的主凶之一；分类是可加的，累加即可等价。
  function countMeaningful(s) {
    var n = 0;
    for (var i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i);
      if ((c >= 48 && c <= 57) || (c >= 65 && c <= 90) || (c >= 97 && c <= 122) || (c >= 0x4e00 && c <= 0x9fa5)) n++;
    }
    return n;
  }

  // 检测模型输出是否为无意义乱码：长度 ≥20 且有意义字符占比 <10%。
  // 传入的是「累计总长 + 累计有意义数」，与整串重算逐字符等价，但成本 O(1)。
  function isModelGarbage(len, meaningful) {
    if (len < 20) return false;
    return meaningful / len < 0.1;
  }

  function onReasoning(data) {
    var l2 = ensureLive();
    // 本轮已经命中过乱码并清空：后续 reasoning 增量大概率仍是乱码残骸，直接丢弃，
    // 避免清空后下一个 chunk 又把竖线/感叹号重新填回来。
    if (l2._garbageCleared) return;
    var add = String((data && data.text) || '');
    // 首位空白只裁「整条推理文本的前导」那一次：缓冲还空 ⇒ 本次增量的前导空白就是整串前导空白。
    if (!l2.rbuf) add = add.replace(/^\s+/, '');
    if (l2.reasoning.style.display === 'none') l2.reasoning.style.display = '';
    if (add) {
      // 增量上屏：追加一个文本节点，绝不把已收全文读出来再写回去。
      l2.rbuf += add;
      l2.rtext.appendChild(document.createTextNode(add));
      l2._gLen += add.length;
      l2._gMean += countMeaningful(add);
    }
    // 模型乱码检测：一旦捕获到连续无意义字符，立即保存提交参数并中断当前 reasoning 渲染，
    // 避免用户看到满屏竖线/感叹号；同时给出可展开的错误提示与复现入口。
    if (isModelGarbage(l2._gLen, l2._gMean)) {
      l2._garbageCleared = true;
      var captured = {
        type: 'model_garbage',
        time: Date.now(),
        preview: l2.rbuf.slice(0, 200),
        submitParams: S._lastSubmitParams || null
      };
      S._debugCapture = captured;
      try { localStorage.setItem('mowen.debug.capture', JSON.stringify(captured)); } catch (e) {}
      log('warn', 'render', '检测到模型乱码，已保存提交参数:', captured.preview.slice(0, 80));
      // 清空乱码残骸，改为异常提示（整段写在全轮里只发生这一次）
      l2.rbuf = '';
      l2.rtext.textContent = '';
      l2.rlabel.textContent = '推理异常（乱码）';
      l2.reasoning.classList.add('reasoning-abnormal');
      var tip = el('div', 'reasoning-abnormal-tip', '⚠️ 模型输出异常（无意义乱码），已保留提交参数。可点击任务项上的 🐛 调试图标复现。');
      l2.rtext.appendChild(tip);
      ChatScroll.scroll();
      return;
    }
    // 更新摘要标签：预览取正文**开头** 77 字，文本一过 80 字它就是常量 ⇒ 只在文案真的变了才写
    if (l2.rlabel) {
      var full = l2.rbuf;
      var preview = full.length > 80 ? full.slice(0, 77) + '...' : full;
      var label = '推理 ' + preview.replace(/\s+/g, ' ').trim();
      if (label !== l2._rlabel) { l2._rlabel = label; l2.rlabel.textContent = label; }
    }
    ChatScroll.scroll();  // 推理过程：智能滚动
    requestCtxUsageRefresh();  // 上下文用量实时刷新（节流）
  }

  // 服务端告知「正在生产中、请清空并以缓冲重建当前这一轮」：避免与已落库 history 重复
  function onReset() {
    var wasResuming = S._resuming;   // 本次是否是「刷新/切会话后的续连」
    _historyReplaceAllowed = wasResuming; // 仅续连/刷新场景才允许后续 history 帧覆盖 DOM；正常发送时不允许。
    S._resuming = false;
    _streamDropCount = 0;           // 收到 reset 帧：重连成功且服务端确在生产，重置断流计数
    setBusy(true);                  // 复用标准 busy 入口：更新 worker 列表动画 + 启动轮询
    log('log', 'render', 'onReset: wasResuming=', wasResuming, '不清空DOM(重构后)');
    // 【重构】不再主动清空 DOM！
    // 旧逻辑问题：reset 帧到达时立即 clearChatBody()，但 history 帧尚未到达 → 空白窗口。
    // 后续修复（_pendingResetClear 延迟清空）仍有竞态窗口。
    // 新逻辑：loadHistory 已在 resumeStream 之前完成，DOM 必定已有 DB 历史。
    // reset 帧仅设置状态标志，由后续 history 帧触发 renderHistory 原子替换（无缝）。
    // 若 history 帧永远不到达（极端异常），DOM 保留 loadHistory 的数据，用户至少能看到历史。
    // 注意：续连时【不再】清空 S._pendingSubmit —— 本地乐观渲染的用户消息（空闲时 send 路径）
    // 需要它作为「renderHistory 清空 DOM 后」的恢复锚点。切换会话的清理由 resetChatState 负责，
    // 跨会话泄漏由 maybeRestorePendingSubmit 的 sessionId 校验拦截，此处多此一举只会让刚提交的
    // 用户消息在 history 重建时永久丢失（表现为「清了渲染框却没渲染我发的数据」）。
    S.live = null;
    pendingToolCards = {};
    pendingToolFrames = [];  // 重连重建：缓冲的工具帧随历史重渲染作废（结果已在轨迹节点 trace_output 里）
    // 续连且确有任务在跑：自动拉起「消息队列」面板（含内嵌正在执行），恢复脉冲动画
    if (wasResuming) {
      var psec = document.querySelector('.dock-acc-section[data-acc="pending"]');
      if (psec) {
        // 全局手风琴：收起所有其他 section
        var allSecs = document.querySelectorAll('.dock-acc-section');
        for (var i = 0; i < allSecs.length; i++) {
          if (allSecs[i] === psec) continue;
          allSecs[i].classList.add('collapsed');
        }
        psec.classList.remove('collapsed');
        localStorage.setItem(LS_DOCK, 'pending');
      }
    }
  }

  // 出错：本任务结束，pending 减一；归零才解除 busy（队列中仍有任务则保持）
  function onError(data) {
    S.pending = Math.max(0, (S.pending || 0) - 1);
    if (!S.pending) { setBusy(false); _lastDoneTs = Date.now(); }
    appendError(data.message || '对话出错');
  }

  // 一轮结束：pending 减一；归零才解除 busy（队列中仍有排队任务则保持生成态）
  function onDone(data) {
    if (window.Trace) Trace.finish();  // 收尾执行轨迹 banner（卡片保留为归档）
    S.pending = Math.max(0, (S.pending || 0) - 1);
    if (!S.pending) {
      setBusy(false); // 内部会清 S.reviewing
      _lastDoneTs = Date.now(); // 标记内容流 done 帧时间，冷却期内状态流不覆盖
    }
    finishLive(data);
    loadSessionTasks().catch(function () {}); // 任务完成（含 done/stopped/cancelled）后刷新会话任务列表
    // 逐轮明细 modal 不自动刷新（会冲掉用户手动折叠态），由标题栏 ⟳ 按钮手动刷新。
  }

