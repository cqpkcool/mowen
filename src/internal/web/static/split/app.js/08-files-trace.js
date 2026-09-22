  function openFile(path) {
    if (!S.worker) return;
    if (isImageFile(path)) { FileModal.openImage(path); return; }
    api('GET', API + '/' + S.worker.id + '/files/read?path=' + encodeURIComponent(path)).then(function (d) {
      FileModal.open(d.path, d.content || '', d.path, true);
    }).catch(fail);
  }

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
        iframe.srcdoc = src;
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
      $('#fmTabPreview').classList.add('active');
      $('#fmTabSource').classList.remove('active');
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
      var isSrc = (tab === 'source');
      $('#fmTabPreview').classList.toggle('active', !isSrc);
      $('#fmTabSource').classList.toggle('active', isSrc);
      $('#fmBodyPreview').classList.toggle('active', !isSrc);
      $('#fmBodySource').classList.toggle('active', isSrc);
      if (isSrc) { this.updateLineNumbers(); this.syncScroll(); }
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

  // ============================================================ 调用追踪全屏弹窗
  function initTraceModal() {
    function closeTraceModal() {
      $('#traceModal').classList.remove('active');
      S._rtSessionId = '';
      S._rtTraceId = '';
      S._rtTaskId = '';
      S._rtOpenState = null;
    }
    $('#traceClose').addEventListener('click', function () { closeTraceModal(); });
    var rtBtn = $('#traceRefresh');
    if (rtBtn) rtBtn.addEventListener('click', function () { manualTraceRefresh(); });
    $('#traceModal').addEventListener('click', function (e) {
      if (e.target.id === 'traceModal') closeTraceModal();
    });
    document.addEventListener('keydown', function (e) {
      if (!$('#traceModal').classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); closeTraceModal(); }
    });
  }

  function newEntry(isDir) {
    if (!S.worker) return;
    promptDialog(isDir ? '新目录名称' : '新文件名称（如 note.txt）', '').then(function (name) {
      if (name === null) return;
      name = name.trim();
      if (!name) return;
      var base = (S.fileDir && S.fileDir !== '.') ? S.fileDir + '/' + name : name;
      api('POST', API + '/' + S.worker.id + '/files', { path: base, isDir: isDir, content: '' })
        .then(function () { toast('已创建', 'ok'); return loadFiles(S.fileDir); })
        .catch(fail);
    });
  }

  function fileUp() {
    var cur = S.fileDir || '.';
    if (cur === '.' || cur === '') return;
    var i = cur.lastIndexOf('/');
    loadFiles(i > 0 ? cur.slice(0, i) : '.').catch(fail);
  }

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
      var li = el('li', 'msg-item task-row');
      li.setAttribute('data-task-id', t.id || '');
      // 任务链层级缩进：子任务相对父任务右移，直观呈现「评审反馈 → 修订」的串链关系（需求 8.6.3）。
      var depth = depthOfTask(t);
      if (depth > 0) li.style.marginLeft = (depth * 18) + 'px';
      // 状态徽章
      var statusMap = { pending: '排队中', running: '执行中', done: '已完成', failed: '失败', cancelled: '已取消', stopped: '已停止', reviewing: '审核中', revising: '修订中' };
      var statusCls = { pending: 'queue', running: 'running', done: 'done', failed: 'failed', cancelled: 'cancelled', stopped: 'stopped', reviewing: 'reviewing', revising: 'revising' };
      var top = el('div', 'mtop');
      // 若任务已被工作室接审，优先显示评审周期状态，避免员工任务「已完成」被误解为整个流程结束。
      var effectiveStatus = (t.reviewCycleStatus === 'reviewing' || t.reviewCycleStatus === 'revising') ? t.reviewCycleStatus : t.status;
      var scls = statusCls[effectiveStatus] || 'queue';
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
      top.appendChild(el('span', 'mpreview', preview || '\uff08\u7a7a\u6d88\u606f\uff09'));
      // 操作按钮组（右侧）：逐轮明细 + 删除
      var btns = el('span', 'task-btns');
      var traceBtn = el('button', 'pdel-btn trace-btn', '\uD83D\uDCCA'); // 📊 逐轮明细
      traceBtn.title = '查看该任务的逐轮模型调用明细';
      traceBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openTraceModal(t.id, preview);
      });
      btns.appendChild(traceBtn);
      // 产物按钮
      var artBtn = el('button', 'pdel-btn artifacts-btn', '\uD83D\uDCC1'); // 📁 查看产出
      artBtn.title = '查看该任务的文件产出清单';
      artBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        toggleTaskArtifacts(t.id, li, artBtn);
      });
      btns.appendChild(artBtn);
      // 运行统计按钮
      var statsBtn = el('button', 'pdel-btn stats-btn', '\uD83D\uDCC8'); // 📈 运行统计
      statsBtn.title = '查看该任务的运行统计（耗时 / 模型调用 / 步数 / 步骤轨迹）';
      statsBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        toggleTaskStats(t.id, li, statsBtn);
      });
      btns.appendChild(statsBtn);
      // 调试按钮：展示/复现该任务的提交参数与异常信息
      var debugBtn = el('button', 'pdel-btn debug-btn', '\uD83D\uDC1B'); // 🐛
      debugBtn.title = '查看下游 LLM 请求详情（提交配置 / 工具 / 消息）';
      debugBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openTaskDebugModal(t);
      });
      btns.appendChild(debugBtn);
      // 删除按钮
      var delBtn = el('button', 'pdel-btn tdel-btn', '\u00D7'); // ×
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
      // 发起者标记（需求 8.6.3：每一环标着是谁发起的 —— 用户原始提交标「我」、评审委员会反馈标「评审员 XXX」）。
      if (t.source === 'reviewer') {
        bottom.appendChild(el('span', 'msg-src-tag', '评审员 ' + (t.sourceName || '委员会')));
      } else if (t.source === 'user' || !t.source) {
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
   *  数据来源：/run-stats 聚合的 latestModelRequest（model 节点运行时捕获，已落库 agentloop_node_runs.request_json）。 */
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
    testBtn.title = '重新清空弹窗并拉取最新 run-stats（只读，不删除任务数据）';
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

    var url = API + '/' + encodeURIComponent(S.worker.id) + '/tasks/' + encodeURIComponent(t.id) + '/run-stats';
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

    // 拉取并渲染最新 run-stats（测试按钮复用：清空弹窗 → 重新请求）
    function loadDebug() {
      body.innerHTML = '';
      body.appendChild(el('div', 'n8n-debug-hint', '加载中…'));
      api('GET', url).then(function (j) {
        if (!overlay.isConnected) return; // 用户已关闭
        if (!j) { currentReq = null; paint(); return; }
        var req = j.latestModelRequest;
        if (!req || !req.model) {
          currentReq = null;
          var st = (j.summary && j.summary.status) || '';
          body.innerHTML = '';
          body.appendChild(el('div', 'n8n-debug-empty',
            '该任务暂无下游 LLM 请求记录（状态：' + (st || '未知') + '）。\n' +
            '可能尚未运行、未走到模型节点，或运行审计已清理。可改用「运行统计」查看步骤轨迹。'));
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

    // 测试：重新清空并拉取最新 run-stats（只读重拉，不删除任何任务数据）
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
        at.textContent = m.content;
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
   * ⚠️ 历史缺陷：旧实现删除「所有非运行中任务」，而后端删除任务会级联删 messages + chat_events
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
          var icon = el('span', 'art-file-icon', '📄'); // 📄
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

  // 任务运行统计：点击任务行「📈」按钮，展开/收起该次运行的摘要与步骤轨迹。
  // 数据由后端 /api/ai/workers/:wid/tasks/:tid/run-stats 聚合（agentloop_runs + agentloop_node_runs + chat_events）。
  function toggleTaskStats(taskId, rowEl, btnEl) {
    if (!S.worker) { toast('\u8BF7\u5148\u9009\u62E9 worker', 'warn'); return; }
    var modal = $('#taskStatsModal');
    var body = $('#taskStatsBody');
    if (!modal || !body) { toast('\u7EDF\u8BA1\u5F39\u7A97\u672A\u5C31\u7EEA', 'err'); return; }
    var taskLabel = (rowEl && rowEl.querySelector('.mpreview')) ? rowEl.querySelector('.mpreview').textContent : '';
    $('#taskStatsTitle').textContent = '\u4EFB\u52A1\u8FD0\u884C\u7EDF\u8BA1' + (taskLabel ? ' · ' + taskLabel.slice(0, 24) : '');
    body.innerHTML = '<span class="ts-loading">\u52A0\u8F7D\u4E2D\u2026</span>';
    modal.hidden = false; // 打开弹窗（close 由全局 data-close / Esc 处理）
    var url = API + '/' + encodeURIComponent(S.worker.id) + '/tasks/' + encodeURIComponent(taskId) + '/run-stats';
    api('GET', url).then(function (j) {
      if (modal.hidden) return; // 用户已关闭弹窗
      if (!j) { body.innerHTML = '<span class="ts-err">\u65E0\u6570\u636E</span>'; return; }
      renderTaskStats(body, j);
    }).catch(function (e) {
      if (!modal.hidden) body.innerHTML = '<span class="ts-err">\u52A0\u8F7D\u5931\u8D25\uFF1A' + esc(String(e && e.message || e)) + '</span>';
    });
  }

  // 渲染运行统计面板：上方摘要网格，下方步骤轨迹表格。
  function renderTaskStats(panel, j) {
    panel.innerHTML = '';
    var sum = j.summary || {};
    // 摘要网格
    var grid = el('div', 'ts-grid');
    function kv(k, v, cls) {
      var cell = el('div', 'ts-cell' + (cls ? ' ' + cls : ''));
      cell.appendChild(el('span', 'ts-k', k));
      cell.appendChild(el('span', 'ts-v', v == null || v === '' ? '\u2014' : String(v)));
      return cell;
    }
    var dur = sum.durationMs ? (sum.durationMs / 1000) : 0;
    var durStr = dur >= 60 ? (Math.floor(dur / 60) + '\u5206' + (dur % 60 ? (dur % 60) + '\u79D2' : '')) : (dur + '\u79D2');
    grid.appendChild(kv('\u5F00\u59CB', sum.startTime ? fmtTime(sum.startTime) : ''));
    grid.appendChild(kv('\u7ED3\u675F', sum.endTime ? fmtTime(sum.endTime) : ''));
    grid.appendChild(kv('\u603B\u8017\u65F6', durStr));
    grid.appendChild(kv('\u72B6\u6001', sum.status || ''));
    grid.appendChild(kv('\u9000\u51FA\u539F\u56E0', sum.exitReason || '', sum.exitReason ? 'ts-err-cell' : ''));
    grid.appendChild(kv('\u6A21\u578B\u8C03\u7528', sum.modelCalls != null ? sum.modelCalls + ' \u6B21' : ''));
    grid.appendChild(kv('\u5B8C\u6210\u6B65\u6570', sum.steps != null ? sum.steps + ' \u6B65' : ''));
    grid.appendChild(kv('\u4F7F\u7528\u6A21\u578B', sum.model || ''));
    panel.appendChild(grid);
    // 步骤轨迹
    var traj = j.stepTrajectory || [];
    var msgs = j.messages || [];
    if (traj.length === 0 && msgs.length === 0) {
      panel.appendChild(el('div', 'ts-empty', j.hasRun ? '\uFF08\u65E0\u8282\u70B9\u8FD0\u884C\u8BB0\u5F55\uFF09' : '\uFF08\u8BE5\u4EFB\u52A1\u672A\u8D70\u5F15\u64CD\u753B\u5E03\uFF0C\u4EE5 chat_events \u63A8\u5BFC\uFF09'));
    }
    if (traj.length > 0) {
      var tbl = el('table', 'ts-traj');
      var thead = el('thead');
      thead.innerHTML = '<tr><th>#</th><th>\u8282\u70B9</th><th>\u72B6\u6001</th><th>\u8017\u65F6</th><th>\u4EA7\u51FA\u9884\u89C8</th></tr>';
      tbl.appendChild(thead);
      var tbody = el('tbody');
      traj.forEach(function (nr, i) {
        var tr = el('tr');
        var stepDur = (nr.endedAt && nr.startedAt && nr.endedAt > nr.startedAt) ? Math.round((nr.endedAt - nr.startedAt) / 1000) + '\u79D2' : '\u2014';
        var out = nr.output || '';
        if (out.length > 80) out = out.slice(0, 80) + '\u2026';
        tr.innerHTML = '<td>' + (i + 1) + '</td>' +
          '<td>' + esc(nr.nodeType || '') + '</td>' +
          '<td>' + esc(nr.status || '') + '</td>' +
          '<td>' + esc(stepDur) + '</td>' +
          '<td class="ts-out">' + esc(out) + '</td>';
        tbody.appendChild(tr);
      });
      tbl.appendChild(tbody);
      var cap = el('div', 'ts-cap', '\u6B65\u9AA4\u8F68\u8FF9\uff08' + traj.length + ' \u4E2A\u8282\u70B9\u8FD0\u884C\uff09');
      panel.appendChild(cap);
      panel.appendChild(tbl);
    } else if (msgs.length > 0) {
      // 无 run：用 chat_events 时间线作为轨迹兜底
      var mtbl = el('table', 'ts-traj');
      var mhead = el('thead');
      mhead.innerHTML = '<tr><th>#</th><th>\u89D2\u8272</th><th>\u65F6\u95F4</th><th>\u9884\u89C8</th></tr>';
      mtbl.appendChild(mhead);
      var mbody = el('tbody');
      msgs.forEach(function (m, i) {
        var tr = el('tr');
        tr.innerHTML = '<td>' + (i + 1) + '</td>' +
          '<td>' + esc(m.role || '') + '</td>' +
          '<td>' + esc(m.createdAt ? fmtTime(m.createdAt) : '') + '</td>' +
          '<td class="ts-out">' + esc(m.preview || '') + '</td>';
        mbody.appendChild(tr);
      });
      mtbl.appendChild(mbody);
      var mcap = el('div', 'ts-cap', 'chat_events \u8BB0\u5F55\uff08' + msgs.length + ' \u6761\uff0C\u65E0\u5F15\u64CD\u753B\u5E03 run\uff09');
      panel.appendChild(mcap);
      panel.appendChild(mtbl);
    }
  }

  function loadTodos() {
    if (!S.worker) return Promise.resolve();
    var url = API + '/' + S.worker.id + '/todo-list' + (S.sessionId ? '?sessionId=' + encodeURIComponent(S.sessionId) : '');
    return api('GET', url).then(function (list) { renderTodos(list || []); });
  }

  function todoStatusInfo(s) {
    if (s === 'in_progress') return { label: '进行中', cls: 'prog' };
    if (s === 'completed') return { label: '已完成', cls: 'done' };
    return { label: '待办', cls: 'pend' };
  }

  function renderTodos(list) {
    var ul = $('#todoList');
    ul.innerHTML = '';
    $('#todoEmpty').style.display = list.length ? 'none' : 'block';
    list.forEach(function (t) {
      var info = todoStatusInfo(t.status);
      var li = el('li', 'msg-item');
      var top = el('div', 'mtop');
      top.appendChild(el('span', 'tstatus ' + info.cls, info.label));
      if (t.seq != null) top.appendChild(el('span', 'mseq', '#' + t.seq));
      top.appendChild(el('span', 'mtime', t.createdAt ? fmtTime(t.createdAt) : ''));
      li.appendChild(top);
      if (t.title) li.appendChild(el('div', 'ttitle', t.title));
      if (t.description) li.appendChild(el('div', 'tdesc', t.description));
      if (t.activeForm) li.appendChild(el('div', 'tactive', '↻ ' + t.activeForm));
      li.appendChild(el('div', 'mmeta', (t.sessionId || '') + (t.updatedAt ? ' · 更新 ' + fmtTime(t.updatedAt) : '')));
      ul.appendChild(li);
    });
  }

