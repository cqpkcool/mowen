  var ROLE_PRESET_API = '/api/ai/role-presets';

  /** 加载角色预设列表（幂等，重复调用覆盖）。 */
  function loadRolePresets() {
    return api('GET', ROLE_PRESET_API).then(function (list) {
      S.rolePresets = list || [];
    }).catch(function () { S.rolePresets = []; });
  }

  /** 渲染角色预设下拉列表。 */
  function renderRolePresetDropdown(filter) {
    var container = $('#rolePresetList');
    if (!container) return;
    filter = (filter || '').toLowerCase();
    var items = S.rolePresets.filter(function (p) {
      return !filter || p.name.toLowerCase().indexOf(filter) >= 0 || (p.role || '').toLowerCase().indexOf(filter) >= 0;
    });
    container.innerHTML = '';
    if (!items.length) {
      container.innerHTML = '<div class="role-preset-item" style="color:var(--text-dim,#777);cursor:default;padding:14px;text-align:center;font-size:12px;">无匹配的预设</div>';
      return;
    }
    items.forEach(function (p) {
      var el = document.createElement('div');
      el.className = 'role-preset-item';
      el.setAttribute('data-id', p.id);
      el.innerHTML = '<span class="rp-name">' + escHtml(p.name) + '</span>' +
        '<span class="rp-role">' + escHtml(p.role || '—') + '</span>';
      el.addEventListener('click', function (e) { e.stopPropagation(); applyRolePreset(p); });
      container.appendChild(el);
    });
  }

  /** 将选中的角色预设填入表单（名称、角色、系统提示词、工作模式、默认工具勾选）。 */
  function applyRolePreset(p) {
    if (!p) return;
    $('#fName').value = p.name || '';
    $('#fRole').value = p.role || '';
    $('#fPrompt').value = p.systemPrompt || '';
    // 设置工作模式
    var mode = p.mode || 'assistant';
    var fModeSel = document.getElementById('fMode');
    if (fModeSel) fModeSel.value = mode;
    // 默认工具：只有预设真的表态（下发数组）时才改员工弹窗的勾选；
    // 不限制的预设（defaultTools 为 null）保持用户当前勾选，不能顺手清成零工具。
    if (Array.isArray(p.defaultTools) && S_capEdit) {
      S_capEdit.tools.enabled = true;
      S_capEdit.tools.selected = p.defaultTools.slice();
      S_capEdit.tools.disabled = {};
      var master = $('#cap_tools_enabled');
      if (master) master.checked = true;
      renderCapLists();
    }
    // 关闭选择弹窗
    closeRolePickerModal();
    // 聚焦到名称输入框以便用户微调
    $('#fName').focus();
  }

  /** 打开角色预设选择弹窗。 */
  function openRolePickerModal() {
    var modal = $('#modalRolePicker');
    if (!modal) return;
    renderRolePresetDropdown($('#rolePresetSearch').value);
    modal.removeAttribute('hidden');
    modal.style.display = '';
    $('#rolePresetSearch').focus();
  }

  function closeRolePickerModal() {
    var modal = $('#modalRolePicker');
    if (modal) { modal.setAttribute('hidden', ''); modal.style.display = 'none'; }
  }

  function hideRolePresetDropdown() {
    closeRolePickerModal();
  }

  /** HTML 转义防 XSS。 */
  function escHtml(s) {
    if (!s) return '';
    return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  }

  /**
   * 渲染 source 字符串：把反引号 `` `xxx` `` 包起来的 DB 表/列名转成 `<code>` 高亮，
   * 其余文字转义。供 openCtxCatPopup 显示「DB 表 workers.system_prompt 列」之类。
   */
  function formatSourceHtml(s) {
    if (!s) return '';
    var out = escHtml(s);
    // 配对 ``…`` 转为 <code>…</code>（多次匹配）
    return out.replace(/`([^`]+)`/g, '<code class="ctx-source-code">$1</code>');
  }

  function openWorkerModal(w) {
    $('#workerModalTitle').textContent = w ? ('\u7f16\u8f91 AI worker \u00b7 ' + (w.name || w.id)) : '\u65b0\u5efa AI worker';
    $('#modalWorker').setAttribute('data-id', w ? w.id : '');
    // 确保模型数据（S.model / S.kinds / S.modelConfigs）已加载，否则 Provider 下拉为空
    var fillForm = function () {
    // 员工身份
    $('#fName').value = w ? (w.name || '') : '';
    $('#fRole').value = w ? (w.role || '') : '';
    $('#fPrompt').value = w ? (w.systemPrompt || '') : '';
    // 模式下拉：新建 worker 时默认取后端 config/info 的 defaultMode（避免前端硬编码 'assistant'）
    var curMode = (w && w.mode) ? w.mode : (S.info && S.info.defaultMode ? S.info.defaultMode : 'assistant');
    var fModeSel2 = document.getElementById('fMode');
    if (fModeSel2) fModeSel2.value = curMode;
    // 工作目录
    setWorkingDir(w ? (w.workingDir || '') : '');

    // 清空错误提示
    var errEl = $('#workerFormErr');
    if (errEl) errEl.textContent = '';

    // 运行参数面板（员工配置）：全局默认基座 + 本 worker 覆盖
    renderWorkerConfig(w);

    // 微信监控行（基本信息面板尾部）：仅「启用微信自动回复」对本 worker 生效时显示
    renderWechatListener(w);
    bindWechatListenerToggle();

    // 能力面板（工具 / 技能 / MCP）：主开关 + 逐项开关，默认开启
    initCapEdit(w);

    // 用户记忆 / 客户配置：以全局默认为基座，worker 留空即继承全局
    var wd = (S.workerDefaults || {});
    $('#fUserMemory').value = (w && (w.userMemory || w.user_memory)) ? (w.userMemory || w.user_memory) : (wd.userMemory || '');
    $('#fClientConfig').value = (w && (w.clientConfig || w.client_config)) ? (w.clientConfig || w.client_config) : (wd.clientConfig || '');

    // 模型配置面板：新建 worker 以「默认配置」全量填充（独立副本），编辑时以 worker 自身配置为准。
    var gm = S.model || {};
    var wm = (w && w.modelConfig) ? w.modelConfig : {};
    // 新建、或历史数据仍为继承壳（无实际字段 / 显式 inherit:true）时，用默认配置作为初始值
    // （后端会在未提供时再次以默认配置全量快照兜底，保证拿到完整独立副本）。
    var useDefault = !w || !wm || Object.keys(wm).length === 0 || wm.inherit === true;
    var src = useDefault ? gm : wm;
    fillProviderSelect($('#fProvider'), src.provider || '');
    $('#fModel').value = src.model || '';
    $('#fBaseUrl').value = src.baseUrl || '';
    $('#fApiKey').value = '';
    $('#fApiKey').placeholder = (src.apiKeySet || wm.apiKeySet)
      ? ('已配置 ' + ((wm.apiKey || gm.apiKey) || '****') + '（留空不修改）')
      : '未配置';
    $('#fTemp').value = (src.temperature !== undefined && src.temperature !== null) ? src.temperature : 0.7;
    $('#fMaxTokens').value = src.maxTokens || 100000;
    $('#fThinking').checked = (src.thinking !== undefined) ? !!src.thinking : true;
    $('#fVision').checked = (src.imageUrlEnabled !== undefined) ? !!src.imageUrlEnabled : false;
    $('#fReasoning').value = src.reasoningEffort || '';
    // 超时参数：后端存毫秒，界面统一「秒」（留空 = 继承全局默认，不预填）
    $('#fTimeout').value = (src.timeoutMs > 0) ? Math.round(src.timeoutMs / 1000) : '';
    $('#fConn').value = (src.connectTimeoutMs > 0) ? Math.round(src.connectTimeoutMs / 1000) : '';
    $('#fRetries').value = (src.maxRetries != null) ? src.maxRetries : '';

    // 默认显示「基本信息」tab
    switchWorkerTab('basic');
    $('#modalWorker').removeAttribute('hidden');
    // 注入存储键小字（worker 模型配置 / workers.client_config JSON）
    applyCfgKeyHints(document.getElementById('modalWorker'), CFG_KEY_HINTS_WORKER);
    };
    loadModel().then(fillForm).catch(function () { fillForm(); });
    // 加载模型配置值表，同步「预设选择」行显隐（表为空则隐藏）
    loadModelTable().then(function () {
      var row = $('#modelPresetRow');
      if (row) row.style.display = (mtRows && mtRows.length > 0) ? '' : 'none';
    }).catch(function () {});
  }

  /** 读取 worker 弹窗中的模型配置：返回完整独立配置对象（无 inherit）。apiKey 留空不修改时不发送。 */  function workerModelConfig() {
    var temp = parseFloat($('#fTemp').value);
    var maxT = parseInt($('#fMaxTokens').value, 10);
    var o = {
      provider: $('#fProvider').value.trim() || undefined,
      model: $('#fModel').value.trim() || undefined,
      baseUrl: $('#fBaseUrl').value.trim() || undefined,
      apiKey: $('#fApiKey').value.trim() || undefined,
      thinking: $('#fThinking').checked,
      imageUrlEnabled: $('#fVision').checked,
      reasoningEffort: $('#fReasoning').value || undefined
    };
    if (isFinite(temp)) o.temperature = temp;
    if (isFinite(maxT)) o.maxTokens = maxT;
    // 超时参数：界面以「秒」为单位，落库统一毫秒（留空 = 继承全局默认，不下发该键）
    var toMs = function (sel) {
      var el = $(sel); if (!el) return null;
      var raw = (el.value || '').trim();
      if (raw === '') return null;
      var s = parseInt(raw, 10);
      return (isFinite(s) && s > 0) ? s * 1000 : null;
    };
    var tMs = toMs('#fTimeout'), cMs = toMs('#fConn');
    if (tMs) o.timeoutMs = tMs;
    if (cMs) o.connectTimeoutMs = cMs;
    var rEl = $('#fRetries');
    if (rEl) {
      var rr = (rEl.value || '').trim();
      if (rr !== '') { var rn = parseInt(rr, 10); if (isFinite(rn) && rn >= 0) o.maxRetries = rn; }
    }
    return o;
  }

  function saveWorker() {
    var id = $('#modalWorker').getAttribute('data-id');
    var errEl = $('#workerFormErr');
    var name = $('#fName').value.trim();
    if (!name) { if (errEl) errEl.textContent = '\u8bf7\u586b\u5199\u540d\u79f0'; return; }

    var payload = {
      name: name,
      role: $('#fRole').value.trim() || undefined,
      mode: getSelectedMode(),
      workingDir: $('#fWorkingDir').value.trim(),
      systemPrompt: $('#fPrompt').value,
      modelConfig: workerModelConfig(),
      config: (function () {
        var cfg = collectConfigFields($('#workerCfgFieldsSchedule'), { schema: CONFIG_SCHEMA, base: CONFIG_VALUES, mode: 'worker' });
        Object.assign(cfg, collectConfigFields($('#workerCfgFieldsChatmode'), { schema: CONFIG_SCHEMA, base: CONFIG_VALUES, mode: 'worker' }));
        Object.assign(cfg, collectConfigFields($('#workerCfgFieldsContext'), { schema: CONFIG_SCHEMA, base: CONFIG_VALUES, mode: 'worker' }));
        // 能力面板（工具 / 技能 / MCP）：只按勾选项构建注册数据，必须把完整选中清单写死进
        // worker.config（不依赖全局默认，也不只在「与全局不同」时才写）。这样运行期只读取
        // worker 自身配置即可，避免未勾选的工具被全量注册。
        if (S_capEdit) {
          cfg.tools = capToSelectedCfg(S_capEdit.tools, S.catTools);
          cfg.skills = capToSelectedCfg(S_capEdit.skills, S.catSkills);
          cfg.mcp = capToSelectedCfg(S_capEdit.mcp, S.catMcp);
        }
        return cfg;
      })(),
      userMemory: overrideText($('#fUserMemory').value, (S.workerDefaults || {}).userMemory),
      clientConfig: overrideText($('#fClientConfig').value, (S.workerDefaults || {}).clientConfig)
    };
    var p = id ? api('PUT', API + '/' + id, payload) : api('POST', API, payload);
    p.then(function (w) {
      $('#modalWorker').setAttribute('hidden', '');
      toast(id ? '\u5df2\u4fdd\u5b58' : '\u5df2\u521b\u5efa ' + w.name, 'ok');
      return loadWorkers(w.id).then(function () { return loadFiles('.'); });
    }).catch(fail);
  }

  // ============================================================ 目录选择器（工作目录）

  /** 更新工作目录显示区与隐藏输入框。 */
  function setWorkingDir(path) {
    var input = $('#fWorkingDir'), display = $('#fWorkingDirDisplay'), clearBtn = $('#btnClearWorkingDir');
    if (input) input.value = path || '';
    if (display) {
      display.textContent = path || '留空使用默认 <应用数据目录>/workspace/<worker名称拼音大写>';
      display.classList.toggle('empty', !path);
      display.title = path || '';
    }
    if (clearBtn) clearBtn.disabled = !path;
  }

  var DirPicker = {
    mask: null,
    onSelect: null,
    state: { path: null, parent: '', drives: [], entries: [] },
    open: function (initialPath, onSelect) {
      if (this.mask) return;
      this.onSelect = onSelect || null;
      this.state = { path: null, parent: '', drives: [], entries: [] };
      var mask = el('div', 'wp-mask');
      mask.innerHTML =
        '<div class="wp-dialog">' +
          '<div class="wp-head"><span>选择工作目录</span><button class="x" id="wpClose">×</button></div>' +
          '<div class="wp-body">' +
            '<div class="wp-sidebar"><div class="wp-title">驱动器</div><div class="wp-drives" id="wpDrives"></div></div>' +
            '<div class="wp-main">' +
              '<div class="wp-pathbar"><button class="btn" id="wpUp">↑ 上级目录</button><div class="wp-spacer"></div><button class="btn" id="wpRefresh">↻ 刷新</button></div>' +
              '<div class="wp-current" id="wpCurrent"></div>' +
              '<div class="wp-list" id="wpList"></div>' +
            '</div>' +
          '</div>' +
          '<div class="wp-foot"><button class="modal-btn" id="wpCancel">取消</button><button class="modal-btn modal-btn-primary" id="wpOk">选择</button></div>' +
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
      mask.querySelector('#wpOk').onclick = function () {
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
    load: function (initialPath) {
      var self = this;
      return this.loadDrives().then(function () {
        var start = initialPath;
        if (!start) {
          return api('GET', '/api/fs/workspace').then(function (ws) {
            start = ws && ws.workspace;
            if (!start && self.state.drives.length) start = self.state.drives[0].path;
            if (start) return self.browse(start);
          }).catch(function () {
            if (self.state.drives.length) return self.browse(self.state.drives[0].path);
          });
        }
        return self.browse(start);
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
    browse: function (path) {
      var self = this;
      if (!path) return Promise.resolve();
      return api('GET', '/api/fs/browse?path=' + encodeURIComponent(path)).then(function (r) {
        if (r && r.path !== undefined) {
          self.state.path = r.path || path;
          self.state.parent = r.parent || '';
          self.state.entries = (r.entries || []).filter(function (it) { return it.isDir || it.is_dir; });
        } else {
          toast('浏览失败', 'err');
          self.state.path = path; self.state.parent = ''; self.state.entries = [];
        }
      }).catch(function (e) {
        toast('浏览失败：' + (e && e.message ? e.message : e), 'err');
        self.state.path = path; self.state.parent = ''; self.state.entries = [];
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
        row.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg><span>' + escHtml(d.name) + '</span>';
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
        var row = el('div', 'wp-item');
        row.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg><span>' + escHtml(it.name) + '</span>';
        row.onclick = function () { self.browse(it.path); };
        list.appendChild(row);
      });
    }
  };

  // ============================================================ 会话

  /**
   * 拉取某 worker 的会话列表。
   * @param {object} [opts] { heavy: true } 时额外重载 history / files / calls（切 worker、切会话、清空等需要全量）；
   *        消息发送完成（done）时传 { heavy:false }——history 已实时渲染，只刷新会话列表 + 调用追踪，避免界面闪烁与两次多余网络往返。
   */
  function loadSessions(preferId, opts) {
    opts = opts || {};
    var heavy = opts.heavy !== false;
    if (!S.worker) return Promise.resolve();
    var wid = S.worker.id;
    return api('GET', API + '/' + wid + '/sessions').then(function (list) {
      S.sessions = (list || []).filter(function (s) { return s.status !== 'deleted'; });
      var want = preferId || S.sessionId || S.worker.defaultSessionId || '';
      var hit = null;
      for (var i = 0; i < S.sessions.length; i++) if (S.sessions[i].id === want) hit = S.sessions[i];
      if (!hit && S.sessions.length) hit = S.sessions[0];
      S.sessionId = hit ? hit.id : '';
      if (S.sessionId) localStorage.setItem(LS_SESSION, S.sessionId);
      else localStorage.removeItem(LS_SESSION);
      renderSessions();
      renderChatHeader();
      if (!heavy) return Promise.resolve();
      return Promise.all([loadHistory(), loadFiles('.')]).then(function () {
        // 删除/切换会话后：旧消费线程仍订阅被删或旧会话，若不重建会导致新会话的流式输出不渲染。
        // 此处据 tailSession 与当前 sessionId 是否一致决定是否重建订阅。
        if (S.tailSession !== S.sessionId) return resumeStream();
      });
    });
  }

  function renderSessions() {
    var ul = $('#sessionList');
    ul.innerHTML = '';
    $('#sessionEmpty').style.display = S.sessions.length ? 'none' : 'block';

    S.sessions.forEach(function (s) {
      var li = el('li', 'session-item' + (s.id === S.sessionId ? ' active' : ''));
      li.setAttribute('data-id', s.id);
      var main = el('div', 'smain');
      main.appendChild(el('div', 'stitle', s.title || '未命名会话'));
      main.appendChild(el('div', 'smeta', (s.messageCount || 0) + ' 条 · ' + fmtTime(s.updatedAt || s.createdAt)));
      li.appendChild(main);

      var ops = el('div', 'row-ops');
      ops.appendChild(mkBtn('重命名', 'btn tiny ghost', function (ev) {
        ev.stopPropagation();
        promptDialog('新的会话名称', s.title || '').then(function (name) {
          if (name === null) return;
          name = name.trim();
          if (!name) return;
          api('PUT', API + '/' + S.worker.id + '/sessions/' + s.id, { title: name })
            .then(function () { return loadSessions(s.id); }).catch(fail);
        });
      }));
      ops.appendChild(mkBtn('删除', 'btn tiny ghost', function (ev) {
        ev.stopPropagation();
        confirmDialog('删除会话「' + (s.title || s.id) + '」？（软删除，历史仍保留在库中）').then(function (ok) {
          if (!ok) return;
          api('DELETE', API + '/' + S.worker.id + '/sessions/' + s.id, {}).then(function () {
            if (S.sessionId === s.id) S.sessionId = '';
            toast('会话已删除', 'ok');
            return loadSessions();
          }).catch(fail);
        });
      }));
      li.appendChild(ops);

      li.addEventListener('click', function () {
        if (S.sessionId === s.id) return;
        // 切会话前：断开旧流、清运行态，让按钮立刻回到空闲
        resetChatState();
        S.sessionId = s.id;
        localStorage.setItem(LS_SESSION, s.id);
        renderSessions();
        renderChatHeader();
        Promise.all([loadHistory(), loadSessionTasks()])
          .then(resumeStream)
          .catch(fail);
      });
      ul.appendChild(li);
    });
  }

  function newSession() {
    if (!S.worker) return;
    ChatScroll.userLocked = false;  // 新会话，解除锁定
    api('POST', API + '/' + S.worker.id + '/sessions', { title: '新会话 ' + fmtTime(Date.now()) })
      .then(function (s) { S.sessionId = s.id; return loadSessions(s.id); })
      .then(function () { toast('已创建会话', 'ok'); if (S.worker) loadCtxUsage(); loadSessionTasks().catch(function () {}); })
      .catch(fail);
  }

  // ============================================================ 对话渲染

  function renderChatHeader() {
    // 本地待发队列随上下文一起刷新：切员工/会话后显示的是「这个会话」自己的待发列表
    // （loadSessions 与会话点击都在 S.sessionId 落定后才调本函数，这里是唯一的收口点）。
    renderChatQueue();
    // 输入框下方的工作区/分支芯片同样以这里为收口点：S.worker 一变就复核（含切到「未选择 worker」）。
    loadWorkspaceChips();
    // col-mid（主对话区）显隐：按当前员工维度判定
    //   合并后只有「员工」模块：选中 worker 才显示主对话区
    var mid = document.querySelector('.col.col-mid');
    if (mid) {
      var showMid = !!S.worker;
      mid.style.display = showMid ? 'flex' : 'none';
    }
    // workbench.module-* 类控制 .worker-only-dock / .studio-only-dock 显隐。
    // 所有 S.worker/S.currentStudio 改变后自动同步（下沉到 renderChatHeader）。
    // has-review-team 由 S.currentStudio 是否绑定决定（无工作室=空态）。
    //       selectWorker(studio.executorWorkerId, {committee:true})，因此 S.worker 必然同时有值。
    //       这里绝不能加 `&& !S.worker`，否则工作室分支永假 → .studio-only-dock（委员会）永不显示。
    //   · _module==='studios'  → 工作室视图（用户点了工作室 tab、尚未选具体 studio；
    //       即便此时仍有 worker 被选中也要让工作室列表/dock 可见，否则点了 tab 像没反应）
    //   · S.worker 有值        → 员工视图
    //   · 都没有               → 都不显（dashboard：仅左员工栏）
    var wb = document.querySelector('.workbench');
    if (wb) {
      // 合并后只有「员工」模块；has-review-team 由 S.currentStudio 是否绑定决定
      wb.classList.toggle('module-workers', true);
      wb.classList.toggle('module-studios', false);
      wb.classList.toggle('has-review-team', !!S.currentStudio);
    }
    $('#chatWorkerName').textContent = S.worker ? (S.worker.name || S.worker.id) : '未选择 worker';
    // 聊天头部「Agent Loop 画布」入口：仅当选中 worker 时显示，并绑定当前 worker id
    var loopHeadBtn = $('#btnOpenAgentLoopChatHead');
    if (loopHeadBtn) {
      if (S.worker && S.worker.id) {
        loopHeadBtn.hidden = false;
        loopHeadBtn.setAttribute('data-worker-id', S.worker.id);
      } else {
        loopHeadBtn.hidden = true;
        loopHeadBtn.removeAttribute('data-worker-id');
      }
    }
    // （已删）工作室标题 #chatStudioName：工作室合并进员工后 S.currentStudio 恒为 null，
    // 该 span 与其 .studio-only-head 样式一并从 index.html / style.css 删除，此处同步移除填充代码。
    // 实现者换绑 picker 已移除（1:1 映射，执行员工=当前选中员工）
    // 标题栏头像（编辑员工入口）：有 worker 时显示首字 + 配色，否则显示占位
    var av = $('#btnEditEmployee');
    if (av) {
      if (S.worker) {
        var key = S.worker.name || S.worker.id;
        av.textContent = initial(key);
        av.style.background = avatarColor(key);
      } else {
        av.textContent = '?';
        av.style.background = '#4E5254';
      }
    }
    // 上下文用量：worker / 会话切换时刷新实时进度条
    if (S.worker) loadCtxUsage();
  }

  function setChatEnabled(on) {
    var busy = S.busy;
    // 流式进行中仍允许输入/发送：新消息交给服务端按 (worker,session) FIFO 排队，不再静默丢弃
    $('#chatInput').disabled = !on;
    refreshComposerButtons();
    $('#btnAttach').disabled = !on || !S.worker;
    $('#btnClearInput').disabled = !on;
    $('#btnClearChat').disabled = !on || S.busy;
    $('#btnNewSession').disabled = !on;
    $('#btnReloadSessions').disabled = !on;
    $('#btnReloadFiles').disabled = !on;
    $('#btnSwitchDir').disabled = !on;
    $('#btnNewFile').disabled = !on;
    $('#btnNewDir').disabled = !on;
    $('#btnOpenDir').disabled = !on;
    // 调用追踪面板、dock 的「上下文用量」面板都已删除，它们专用的那两枚刷新按钮不再存在
    $('#btnReloadPending').disabled = !on;
    $('#btnEditEmployee').disabled = !on;
    // chatStatus 细粒度：空闲 / 生成中…（worker 自身产出） / 审核中…（存在进行中的评审跑次）。
    // S.reviewing 仅 busy 时生效。
    var cls, txt;
    if (!busy) { cls = 'idle'; txt = '空闲'; }
    else if (S.reviewing) { cls = 'reviewing'; txt = '审核中…'; }
    else { cls = 'busy'; txt = '生成中…'; }
    $('#chatStatus').className = 'status ' + cls;
    $('#chatStatus').textContent = txt;
  }

  /** 进入/退出「任务运行中」态：联动输入框冻结与「停止」按钮激活态 + worker 列表动画。 */
  function setBusy(on) {
    S.busy = !!on;
    // 退出忙态时同步清掉「审核中」标记，避免陈旧状态在下次进入 busy 时误显示。
    if (!on) { S.reviewing = false; }
    // 维护 per-worker 运行状态映射（跨切换不丢失）
    if (S.worker) {
      if (on) _runningWorkerIds[S.worker.id] = true;
      else delete _runningWorkerIds[S.worker.id];
    }
    // 全量刷新所有 worker 项的 running 类（不再只刷 active）
    var items = document.querySelectorAll('#workerList .wx-item');
    for (var i = 0; i < items.length; i++) {
      var wid = items[i].getAttribute('data-id');
      var isRunning = !!_runningWorkerIds[wid];
      items[i].classList.toggle('running', isRunning);
      // 切换状态点：busy ↔ on
      var dot = items[i].querySelector('.wx-online');
      if (dot) {
        dot.classList.toggle('busy', isRunning);
        dot.classList.toggle('on', !isRunning);
      }
    }
    setChatEnabled(true);
    // 队列行的「插话」按钮可用性随 busy 变（空闲时无处可插），这里统一刷一次视图
    renderChatQueue();
    renderRunPill();   // 输入框上方的进度条随忙态出现/消失（退出忙态同时停掉它的轮询）
    // 退出忙态 = 没有任何运行还在飞：DOM 里所有呼吸节点当场熄灭（点「停止」后不必等重渲染，
    // 也不依赖库里 status 是否已被收尾写清 —— 展示层与业务态在这里对齐）。
    if (!on) dedupeRunningTraceHighlights();
    // 一轮跑完复核分支：agent 自己切过分支的话芯片得跟上
    if (!on) loadWorkspaceChips();
    if (!on) scheduleQueueFlush();  // 本轮收尾：把本地待发队列按序推给服务端
  }

  /**
   * 联动发送 / 停止按钮：单一按钮（#btnSend）二合一，仅用「颜色状态」区分两种角色。
   *  - 后台忙 且 输入框为空：红色 = 停止按钮（点击触发 stopChat）
   *  - 其余（空闲 / 忙但有文本可排队）：绿色 = 发送按钮（点击触发 send），无文本时置灰禁用
   * 图标随 stop-mode 切换（发送箭头 / 停止方块），但视觉主信号是颜色。
   */
  function refreshComposerButtons() {
    var on = !!S.worker;
    var busy = S.busy;
    var ta = $('#chatInput');
    var hasText = ta && (ta.value || '').trim().length > 0;
    var stopMode = busy && !hasText;
    var btn = $('#btnSend');
    if (!btn) return;
    btn.classList.toggle('stop-mode', stopMode);
    btn.disabled = !on || (!stopMode && !hasText);
    btn.title = stopMode ? '停止' : '发送';
  }

  /** 主动断开前端「消费线程」（切换 worker / 会话 / 离开页面时调用，避免旧流串入新视图）。 */
  function abortTail() {
    if (S.tailAbort) { try { S.tailAbort.abort(); } catch (e) {} S.tailAbort = null; }
    S.tail = null;
    S.tailSession = null;
  }

  // ---------------------------------------------------------- 内容流假死看门狗
  // 内容流（/chat/stream）用 fetch SSE，无 EventSource 自带的指数退避重连，也无心跳探活。
  // 评审阶段是静默的（评审员 Review() 直接 client.Chat，不出任何业务帧，仅服务端每 5s 一条 keepalive 注释），
  // 此时若连接因标签页后台节流 / 网络抖动而「假死」（reader.read() 挂起且无错误），
  // 评审结束后下发的 user_msg 帧会被漏收，只能刷新页面走 reset+history 从 DB 重建才出现 —— 即「反馈刷新后才出来」。
  // 看门狗：记录最近一次收到分块的时间；仅当内容流正订阅且处于 producing(busy) 态、且超过阈值无任何分块时，
  // 主动 abortTail + resumeStream 重连；重连后 reset+history（DB 权威源，runOne 落库后才发帧）即把漏掉的评审气泡补出。
  var _tailLastChunk = 0;        // 内容流最近一次收到分块的时间戳（看门狗判活依据）
  var _tailWatchdogStarted = false;
  var TAIL_WATCHDOG_MS = 20000;  // 假死阈值：>4× 服务端 5s keepalive 未收到任何分块即判定假死并重连
  var _streamDropCount = 0;      // 连续断流次数（pump 意外结束或看门狗超时均累加），用于限制最大自动重连次数
  var MAX_STREAM_RETRIES = 5;    // 最大自动重连次数，超出后放弃并恢复空闲（避免网络彻底故障时无限重连）
  var _stopRequested = false;    // 用户是否已点「停止」：为 true 时禁止自动重连拉起 busy 态（防停止后重连复活）
  var _historyReplaceAllowed = false;  // 是否允许下一个 history 帧覆盖 DOM：仅续连/刷新时置 true，正常发送时置 false
  function startTailWatchdog() {
    if (_tailWatchdogStarted) return;
    _tailWatchdogStarted = true;
    setInterval(function () {
      // 仅当内容流正订阅且 producing(busy) 时才需要 keepalive；非 busy/未订阅则视为健康并续期。
      if (!S.tail || !S.busy) { _tailLastChunk = Date.now(); return; }
      if (Date.now() - _tailLastChunk > TAIL_WATCHDOG_MS) {
        log('warn', 'reconnect', '内容流 ' + TAIL_WATCHDOG_MS + 'ms 无分块，疑似假死，自动重连以补全漏收帧');
        tryAutoReconnect('watchdog超时');
      }
    }, 5000);
  }

  /** 流意外断开时的自动重连逻辑（pump 结束 + 看门狗超时 共用）。
   *  仅当仍 busy 且未超限且用户未点停止时才重连；否则安全回落到空闲态。
   *  reason 仅用于日志区分触发来源。 */
  function tryAutoReconnect(reason) {
    if (_stopRequested) {
      log('warn', 'reconnect', '已请求停止，跳过重连 (' + reason + ')');
      return;
    }
    _streamDropCount++;
    if (_streamDropCount > MAX_STREAM_RETRIES) {
      log('warn', 'reconnect', '已达最大重连次数 (' + MAX_STREAM_RETRIES + ')，放弃重连并恢复空闲 (' + reason + ')');
      if (S.busy) { S.pending = 0; setBusy(false); S.live = null; pendingToolCards = {}; pendingToolFrames = []; }
      return;
    }
    log('warn', 'reconnect', '第 ' + _streamDropCount + ' 次重连 (' + reason + ')');
    abortTail();
    resumeStream();
  }

  // ---------------------------------------------------------- 全局任务状态流
  // 双源架构：
  //   - 内容流（/chat/stream）done 帧 → 即时信号源（0 延迟），优先级最高
  //   - 状态流（/status-stream）按需推送 → 事件驱动修正源（不再定时轮询数据库）
  // done 帧到达后设 _lastDoneTs，applyStatusSnapshot 在冷却期内信任本地 idle 判断，
  // 防止状态流旧快照（busy:true）覆盖已完成的正确状态。
  var _statusStream = null;   // EventSource 实例（全页生命周期，自带断线重连）
  var _statusById = {};       // workerId -> { busy, running, pending, runningSessions:[] }
  var _lastDoneTs = 0;        // 内容流最近一次 done 帧时间戳（用于冷却期守卫）
  var DONE_COOLDOWN_MS = 1500; // done 帧后冷却窗：此期内状态流的 busy 推送被降级为 idle
  var _lastStopTs = 0;        // 用户最近一次点「停止」的时间戳（防止状态流旧快照把按钮拉回停止态）
  var STOP_COOLDOWN_MS = 3000; // 停止后冷却窗：此期内状态流的 busy 推送被降级为 idle
  var _committeePrevBusy = false; // 上一帧当前员工是否 busy（用于检测忙→闲跳变，触发委员会刷新）
  function ensureStatusStream() {
    if (_statusStream && _statusStream.readyState !== 2 /* CLOSED */) return;
    if (typeof EventSource === 'undefined') return;
    try {
      var es = new EventSource(API + '/status-stream');
      _statusStream = es;
      es.addEventListener('status', function (ev) {
        // P1-3：状态流是 chatStatus 的唯一真相源，这里吞异常会表现为「状态卡死/错乱」且无任何痕迹。
        // 补诊断记录（仅进缓冲，不改控制流）——原先的空 catch 让这类故障完全无法定位。
        try { applyStatusSnapshot(JSON.parse(ev.data || '{}')); }
        catch (e) { log('err', 'net', 'status 帧解析/应用失败:', e && e.message, 'raw=', String(ev.data || '').slice(0, 200)); }
      });
      // 事件驱动：服务端仅在相关数据变化时经 SSE 推送同名事件，前端据此刷新对应面板，
      // 替代原先对 reviewers / reviewer-runs / session-tasks / background-tasks 的前端定时轮询。
      ['reviewers', 'reviewer_runs', 'session_tasks', 'background_tasks', 'agent_loops', 'role_presets', 'session_messages'].forEach(function (name) {
        es.addEventListener(name, onStatusDataEvent);
      });
      // EventSource 内置指数退避重连，无需手动重建；错误仅静默记录。
      es.onerror = function () {};
    } catch (e) {
      _statusStream = null;
    }
  }

  // 服务端推送的「数据变更」事件：按类型刷新对应面板（仅当面板展开 / 当前会话匹配时处理）。
  // 事件体含 {type, workerId, sessionId, payload, ts}：
  //   - workerId 与当前员工不一致时忽略（全局连接只关心当前员工）。
  //   - payload 非空时服务端已把最新数据一并推来，前端直接用其刷新 UI，不再发 GET。
  function onStatusDataEvent(ev) {
    try {
      var d = JSON.parse(ev.data || '{}');
      var type = d.type;
      var wid = d.workerId || '';
      if (wid && S.worker && wid !== S.worker.id) return;
      var payload = d.payload;
      if (type === 'reviewers' || type === 'reviewer_runs') {
        // 仅委员会 dock 段展开时刷新；cmApplyCommitteeData 复用 cmLoadReviewers 的渲染逻辑。
        var csec = document.querySelector('.dock-acc-section[data-acc="committee"]');
        if (csec && !csec.classList.contains('collapsed') && _committeeWorkerId) {
          if (payload && payload.reviewers && payload.runsView) {
            cmApplyCommitteeData(payload.reviewers, payload.runsView);
          } else {
            cmLoadReviewers();
          }
        }
      } else if (type === 'agent_loops') {
        if (typeof window.onAgentLoopsEvent === 'function') window.onAgentLoopsEvent(wid);
      } else if (type === 'session_messages') {
        // 服务端侧的运行（微信自动回复、异步画布运行）产生的会话消息：它们没有客户端 SSE
        // 生产者，内容流那条连接在空闲时已由服务端收尾，所以没人会主动把新消息画出来 ——
        // 用户只能手动点 worker 刷新（重新拉历史）才看得到。这里收到通知就把该会话历史重拉一次。
        //
        // 只在「不是本端正在流式输出的这一轮」时重拉：S.busy 为真说明内容流正在画，
        // 此时用历史整帧覆盖 DOM 会打断流式气泡（onHistory 的覆盖守卫也是为这件事设的）。
        if (!d.sessionId || d.sessionId !== S.sessionId) return;
        if (S.busy) return;
        safeLoadHistory('live');
      } else if (type === 'session_tasks') {
        if (d.sessionId && d.sessionId !== S.sessionId) return;
        if (payload && payload.tasks) {
          renderSessionTasks(payload.tasks);
        } else {
          loadSessionTasks().catch(function () {});
        }
      } else if (type === 'background_tasks') {
        var bsec = document.querySelector('.dock-acc-section[data-acc="background-tasks"]');
        if (bsec && !bsec.classList.contains('collapsed')) {
          if (payload && payload.tasks) {
            renderBackgroundTasks(payload.tasks);
          } else {
            loadBackgroundTasks().catch(function () {});
          }
        }
      } else if (type === 'role_presets') {
        // 角色预设被创建/更新/删除（含 LLM function calling 写入）后，刷新内存列表，
        // 若角色预设选择弹窗或维护面板正开着则立即重渲染。
        loadRolePresets().then(function () {
          var picker = document.getElementById('modalRolePicker');
          if (picker && !picker.hasAttribute('hidden')) {
            renderRolePresetDropdown($('#rolePresetSearch').value);
          }
          var maint = document.getElementById('modalRolePresets');
          if (maint && !maint.hasAttribute('hidden')) {
            renderRolePresetsTable($('#rpSearch').value);
          }
        }).catch(function () {});
      }
    } catch (e) {}
  }

  /** 状态快照收口：用服务端真相统一 worker 圆点 + 当前会话 chatStatus / btnSend。
   *  走 canonical setBusy() 路径（不再手动操作 S.busy + setChatEnabled），
   *  确保 _runningWorkerIds 维护、全量圆点刷新、chatStatus/btnSend 全部通过统一入口。
   *
   *  冷却期守卫：内容流 done 帧到达后 DONE_COOLDOWN_MS 内，
   *  若状态流仍推送当前 worker 为 busy（轮询延迟/旧快照），则降级为 idle——
   *  因为内容流的 done 帧是即时信号（0 延迟），比 700ms 轮询更准确。 */
  function applyStatusSnapshot(snap) {
    var inDoneCooldown = (Date.now() - _lastDoneTs) < DONE_COOLDOWN_MS;
    var inStopCooldown = (Date.now() - _lastStopTs) < STOP_COOLDOWN_MS;
    var inCooldown = inDoneCooldown || inStopCooldown;
    var workers = (snap && snap.workers) || [];
    _statusById = {};
    var liveIds = {};
    workers.forEach(function (w) {
      _statusById[w.id] = w;
      liveIds[w.id] = true;
      // 冷却期内：若内容流已报告完成，忽略状态流的 busy 残留
      if (w.busy && inCooldown && S.worker && w.id === S.worker.id) {
        delete _runningWorkerIds[w.id]; // 信任 content stream 的 done 帧
      } else if (w.busy) {
        _runningWorkerIds[w.id] = true;
      } else {
        delete _runningWorkerIds[w.id];
      }
    });
    // A7：清理快照中已不存在（被删除）的 worker 运行态标记，避免同 id 复用误显示运行中圆点
    for (var rid in _runningWorkerIds) {
      if (!liveIds[rid]) delete _runningWorkerIds[rid];
    }
    // 全量刷新所有 worker 项圆点（覆盖 w.busy 与旧 _runningWorkerIds 残留）
    var items = document.querySelectorAll('#workerList .wx-item');
    for (var i = 0; i < items.length; i++) {
      var wid = items[i].getAttribute('data-id');
      var isRunning = !!_runningWorkerIds[wid];
      items[i].classList.toggle('running', isRunning);
      var dot = items[i].querySelector('.wx-online');
      if (dot) {
        dot.classList.toggle('busy', isRunning);
        dot.classList.toggle('on', !isRunning);
      }
    }
    // 用 canonical setBusy 统一 chatStatus / btnSend
    var cur = S.worker && _statusById[S.worker.id];
    var effectiveBusy = !!(cur && cur.busy);
    // reviewing 仅当 busy 时有效：空闲员工不可能在审核；同时写入全局态供 setChatEnabled 渲染「审核中…」。
    var effectiveReviewing = !!(effectiveBusy && cur && cur.reviewing);
    // 只要前端还在等待内容流 done/error 帧（S.pending>0），就不允许状态流把 busy 覆盖成 false。
    // 否则员工任务刚完成、评审/续改间隙的 700ms 轮询窗口会把按钮恢复成「空闲」，
    // 而串行评审实际仍在同一 agent loop 内运行（需求：按钮保持处理中直到审核结束）。
    if (!effectiveBusy && (S.pending || 0) > 0) effectiveBusy = true;
    // 冷却期内且服务端说 busy → 强制 idle（done 帧优先）；但 pending 等待期间不适用冷却覆盖。
    if (effectiveBusy && inCooldown && (S.pending || 0) === 0) effectiveBusy = false;
    // 当前员工本轮由「忙」转「闲」：评审/任务结束时会由服务端下发 reviewer_runs / session_tasks
    // 事件并携带 payload 刷新对应面板，这里不再额外发 GET。
    _committeePrevBusy = effectiveBusy;
    // setBusy 只在状态**沿**上调用：它整段重绘待发队列 / 进度条 / worker 列表，
    // 而状态流约 700ms 推一帧——从前每一帧都无条件跑一遍，长队列 + 长流式输出时
    // 把「一次渲染」放大成了主线程周期性卡顿（2026-09-26 插话卡死诊断）。
    // 圆点与 chatStatus 在沿之外没有别的会漂移的真相源，跳过重刷是安全的。
    var changed = (effectiveBusy !== !!S.busy) || (effectiveBusy && effectiveReviewing !== !!S.reviewing);
    S.reviewing = effectiveReviewing;
    if (changed) setBusy(effectiveBusy);
    else if (!effectiveBusy) scheduleQueueFlush();  // 空闲平帧：跳过重绘但保留队列推送的唤醒（flush 自带全部守卫，空转即返回）
  }

  /**
   * 打开/复用前端「消费线程」：订阅当前 (worker,session) 的出站总线（SSE）。
   * 返回 Promise，在 SSE 握手完成（订阅已登记）后立即 resolve，便于生产者提交前确保已订阅。
   * 订阅后由 pump 独立消费事件并渲染；连接断开只是退订，不影响后端任务。
   */
  function openTail() {
    abortTail();
    startTailWatchdog(); // 幂等：仅首次启动看门狗定时器
    if (!S.worker) return Promise.resolve();
    S.tailAbort = new AbortController();
    S.tailSession = S.sessionId;
    _streamDropCount = 0;   // 新连接尝试：重置断流计数（用户显式操作或自动重连都走这里）
    // 注意：_stopRequested 不在此处重置——只有用户主动发消息才清停止标记
    var gen = ++S._tailGen;
    var url = API + '/' + S.worker.id + '/chat/stream';
    return fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Accept': 'text/event-stream' },
      body: JSON.stringify({ sessionId: S.sessionId || '' }),
      signal: S.tailAbort.signal
    }).then(function (res) {
      // A5：此前未检查 res.ok / res.body，服务端 500 等错误包络会被静默当"空闲"。
      if (!res.ok || !res.body) {
        if (gen !== S._tailGen) return null;
        S.tail = null;
        S._resuming = false;
        log('err', 'net', 'server returned ' + res.status + ' (not streaming)');
        safeLoadHistory('net');
        return null;
      }
      var ct = res.headers.get('content-type') || '';
      if (ct.indexOf('text/event-stream') < 0) {
        if (gen !== S._tailGen) return null;
        S.tail = null; // 空闲：无运行中任务，需主动加载持久化历史
        S._resuming = false; // 续连但无任务在跑：清除标记，避免误拉起面板
        // 【不再主动 setBusy(false)】状态流（/status-stream + applyStatusSnapshot）是唯一真相源，
        // 会在 ≤700ms 内自动推送快照修正 chatStatus/btnSend/圆点。
        // 此处若误 reset（V9 残留），会与任务列表"执行中"产生视觉矛盾——这正是用户反馈的根因。
        loadHistory().catch(function (e) {
          // worker 不存在等错误不应静默吞掉
          var msg = e && e.message ? e.message : '加载历史失败';
          log('err', 'net', 'loadHistory error:', msg);
        });
        return null;
      }
      // 若服务端正在生产中，会先发 reset 帧让前端清空并以缓冲重建；空闲则保留 loadHistory 已渲染的历史
      S.live = null;
      S.tail = res.body.getReader();
      _tailLastChunk = Date.now(); // 新连接：时间戳续期，避免看门狗在首帧到达前误判假死
      // pump 独立运行：订阅已登记，本 Promise 立即 resolve 以便生产者提交。
      // SSE 结束时与 DB 历史对账：即使续连期间个别 DONE 帧被错过，DOM 最终也与权威历史一致（不丢消息）。
      // 【修复】pump 意外结束时若仍 busy，不再直接 setBusy(false)（旧逻辑假设流结束=任务完成，但长时间运行
      // 的任务会因网络/节流导致 SSE 断开，后端仍在跑）。改为尝试自动重连（tryAutoReconnect），让新连接从服务端获取真实状态：
      //   - 服务端仍在生产 → 新流带 reset 帧 → onReset() → setBusy(true) ✓
      //   - 服务端已完成 → 新流返回非 SSE → loadHistory + 保持空闲 ✓
      // 仅当重连次数超限才放弃并恢复空闲（tryAutoReconnect 内部处理）。
      pump(S.tail).then(function () {
        if (gen !== S._tailGen) return; // A2：旧流已失效，跳过回调，避免覆盖新流状态
        S.tail = null;
        if (S.busy) {
          // 安全网：SSE 流意外结束时，若有未完成的 live 内容先收尾
          if (S.live && S.live.text) finishLive(null);
          tryAutoReconnect('pump正常结束仍busy');
        }
        safeLoadHistory('net');
      }).catch(function (err) {
        if (err && err.name === 'AbortError') return; // A1：主动切换中断，非错误（截图根因）
        if (gen !== S._tailGen) return; // A2：旧流已失效，跳过回调
        log('err', 'net', 'stream error:', err && err.message);
        S.tail = null;
        if (S.busy) {
          if (S.live && S.live.text) finishLive(null);
          tryAutoReconnect('pump异常结束仍busy');
        }
        safeLoadHistory('net');
      });
      return null;
    }).catch(function (e) {
      if (e && e.name === 'AbortError') return null; // 主动切换，忽略
      if (gen !== S._tailGen) return null; // A2：旧流已失效
      S.tail = null;
      return null;
    });
  }

  /** 确保消费线程已建立（且订阅的是当前会话），返回握手完成的 Promise。 */
  function ensureTail() {
    if (S.tail && S.tailSession === S.sessionId) return Promise.resolve();
    return openTail();
  }

  /**
   * 切worker/切会话前调用：断开旧流、清运行态，让按钮立刻回到空闲（避免「点工人却仍显示生成中」）。
   * 不等续连：UI 上立刻复位，后端真实状态由消费线程异步补上。
   */
  function resetChatState() {
    abortTail();
    _stopRequested = false;  // 切换会话/员工：清除停止标记
    _streamDropCount = 0;
    _historyReplaceAllowed = false;  // 切走/清空时不允许任何历史帧覆盖 DOM
    S.busy = false;
    S.pending = 0;
    S.live = null;
    pendingToolCards = {};
    pendingToolFrames = [];  // 切换会话/员工：缓冲的工具帧一并作废
    liveStepsTodos = null;   // 本轮清单属于「这一轮这个会话」，切走即作废
    setHistorySteps(null);   // 兜底那一份同一生命周期：新会话的历史还没渲染，不能拿旧会话的清单画进度
    renderRunPill();         // 上面直接改了 S.busy（没走 setBusy），进度条得自己收掉
    S._pendingSubmit = null;  // 切换会话/手动清空时丢弃暂存
    setChatEnabled(true);
  }

  /**
   * 续连（页面加载 / 切换会话后调用）：打开前端「消费线程」订阅出站总线。
   * 无运行中任务则保持空闲；有运行中任务则进入 busy 态并从缓冲重建当前这一轮。
   */
  function resumeStream() {
    S._resuming = true;  // 标记「刷新/切会话后的续连」，onReset 据此自动拉起「正在执行」面板
    _stopRequested = false;  // 刷新/续连：用户主动操作，清除停止标记
    return openTail();
  }

  function clearChatBody() {
    var b = $('#chatBody');
    if (b) b.innerHTML = '';
    if (window.Trace) Trace.clear();  // 清除执行轨迹容器（与聊天内容同步）
    pendingToolCards = {};
    pendingToolFrames = [];  // 会话/worker 切换：缓冲的工具帧一并作废
    _msgDomIdx = 0;  // 重置消息 DOM 索引（清空后重建，ID 从 1 开始）
    ChatScroll.userLocked = false;  // 内容重建，解除锁定
  }

