  function bind() {
    $('#btnNewWorker').addEventListener('click', function () {
      openWorkerModal(null);
    });
    // 顶部工具栏：编辑员工配置
    $('#btnEditEmployee').addEventListener('click', function () {
      if (!S.worker) { toast('请先从左侧选择一个 worker', 'warn'); return; }
      openWorkerModal(S.worker);
    });
    // 新建worker弹窗：保存 / 取消 / 关闭（×）
    $('#createOk').addEventListener('click', saveWorker);
    $('#createCancel').addEventListener('click', function () { $('#modalWorker').hidden = true; hideRolePresetDropdown(); });
    $('#workerClose').addEventListener('click', function () { $('#modalWorker').hidden = true; hideRolePresetDropdown(); });
    // 一键继承全局：清空本 worker 全部运行参数 / 能力覆盖（运行参数输入框回落全局默认，能力回落全局默认）。
    $('#btnWorkerResetGlobal').addEventListener('click', function () {
      resetWorkerToGlobal();
      toast('已重置为继承全局默认（保存后生效）', 'ok');
    });
    // 工作目录选择器
    $('#btnPickWorkingDir').addEventListener('click', function () {
      DirPicker.open($('#fWorkingDir').value.trim(), function (path) { setWorkingDir(path); });
    });
    $('#btnClearWorkingDir').addEventListener('click', function () { setWorkingDir(''); });
    // 角色预设选择器（弹窗模式）
    $('#btnRolePreset').addEventListener('click', function (e) {
      e.stopPropagation();
      openRolePickerModal();
    });
    $('#rolePresetSearch').addEventListener('input', function () {
      renderRolePresetDropdown(this.value);
    });
    $('#rolePresetSearch').addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { closeRolePickerModal(); $('#fName').focus(); }
    });
    // 弹窗关闭按钮 / 取消按钮
    $('#rpPickClose').addEventListener('click', function () { closeRolePickerModal(); });
    $('#rpPickCancel').addEventListener('click', function () { closeRolePickerModal(); });
    // 能力面板（工具 / 技能 / MCP）主开关：联动列表显隐与禁用态
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.addEventListener('change', function () { setCapMaster(key, this.checked); });
    });
    // 模式下拉框（助理 / 计划 / 问答）：原生 select 自管理选中态，无需额外点击绑定
    var fModeInit = document.getElementById('fMode');
    if (fModeInit && !fModeInit.value) fModeInit.value = 'assistant';
    // 模型配置不再有「继承全局」开关：每个 worker 独立保存（见 openWorkerModal / workerModelConfig）。
    $('#btnReloadWorkers').addEventListener('click', function () {
      loadWorkers().catch(fail);
    });
    // 模型配置：从预设表选择按钮
    var btnPick = $('#btnPickModelPreset');
    if (btnPick) btnPick.addEventListener('click', function () {
      mtPickMode = true;
      mtPickTarget = 'worker';
      closeTsMenu();
      mtEditingId = null;
      $('#mtForm').hidden = true;
      $('#mtSave').hidden = true;
      $('#mtNew').style.display = 'none';
      $('#modalModelTable .modal-head span').textContent = '选择模型预设';
      $('#mtSearch').value = '';
      loadModelTable().then(function () { show('#modalModelTable'); }).catch(fail);
    });
    // 全局配置：从预设表选择按钮
    var btnPickG = $('#btnPickGlobalModelPreset');
    if (btnPickG) btnPickG.addEventListener('click', function () {
      mtPickMode = true;
      mtPickTarget = 'global';
      closeTsMenu();
      mtEditingId = null;
      $('#mtForm').hidden = true;
      $('#mtSave').hidden = true;
      $('#mtNew').style.display = 'none';
      $('#modalModelTable .modal-head span').textContent = '选择模型预设';
      $('#mtSearch').value = '';
      loadModelTable().then(function () { show('#modalModelTable'); }).catch(fail);
    });

    // 左缘图标导航 + 分组侧边栏交互
    $('#tsWorkersBtn').addEventListener('click', function () {
      switchModule('workers');
      var c = $('#workerList'); if (c) c.scrollTop = 0;
      var s = $('#workerSearch'); if (s) { s.focus(); s.select(); }
    });
    // （工作室 tab 已合并进员工模块：tsStudiosBtn 已从 DOM 移除，评审委员会作为员工模块附加 dock 面板）
    // 工具条最上方：仅控制左侧员工栏 <aside id="colLeft" class="col col-left tool-window"> 的显示/隐藏
    $('#tsToggleLeft').addEventListener('click', function () {
      var left = $('#colLeft');
      if (!left) return;
      var hidden = left.classList.toggle('hidden');
      this.classList.toggle('active', !hidden);
      this.title = hidden ? '显示员工栏' : '隐藏员工栏';
    });
    $('#tsMenuBtn').addEventListener('click', function (e) {
      e.stopPropagation();
      var p = $('#tsMenuPopup');
      if (p.style.display === 'block') { p.style.display = 'none'; this.classList.remove('active'); return; }
      var r = this.getBoundingClientRect();
      p.style.left = (r.right + 6) + 'px';
      p.style.bottom = 'auto';
      p.style.transform = 'none';
      p.style.display = 'block';
      // 先显示再测量高度：按钮贴底时向上展开，避免弹出菜单溢出视口
      var ph = p.offsetHeight;
      var belowSpace = window.innerHeight - r.bottom;
      if (ph + 8 <= belowSpace) {
        p.style.top = (r.bottom + 6) + 'px';
      } else {
        p.style.top = Math.max(8, r.top - ph - 6) + 'px';
      }
      this.classList.add('active');
    });
    document.addEventListener('click', function (e) {
      var p = $('#tsMenuPopup');
      if (p && p.style.display === 'block' && !e.target.closest('#tsMenuPopup') && !e.target.closest('#tsMenuBtn')) {
        p.style.display = 'none';
        var b = $('#tsMenuBtn'); if (b) b.classList.remove('active');
      }
    });
    // 更多功能：维护入口（工具自检入口已移入 worker 编辑弹窗「工具」页签）
    $('#tsMenuRolePresets').addEventListener('click', openRolePresetsModal);
    $('#tsMenuModelTable').addEventListener('click', openModelTableModal);
    $('#tsMenuBasicInfo').addEventListener('click', openGlobalConfigModal);
    // worker 弹窗「工具」页签：工具测试入口（以该 worker 的工作目录实测工具 / 技能 / MCP）
    var btnToolTest = $('#btnWorkerToolTest');
    if (btnToolTest) btnToolTest.addEventListener('click', openCapabilityTestModal);
    // 弹窗内左侧分类导航：点击切换右侧面板（worker 弹窗已改为标题栏折叠，无需此绑定）
    document.querySelectorAll('#biSidebar .wm-cat-item').forEach(function (it) {
      it.addEventListener('click', function () { switchGlobalCat(it.getAttribute('data-cat')); });
    });
    // 角色预设维护表单
    $('#rpSearch').addEventListener('input', function () { renderRolePresetsTable(this.value); });
    $('#rpNew').addEventListener('click', newRolePreset);
    $('#rpSave').addEventListener('click', saveRolePreset);
    $('#rpCancel').addEventListener('click', function () { $('#modalRolePresets').hidden = true; });
    document.querySelectorAll('#rpFModeRow .mode-pick').forEach(function (btn) {
      btn.addEventListener('click', function () {
        $$('#rpFModeRow .mode-pick').forEach(function (b) { b.classList.remove('active'); });
        btn.classList.add('active');
      });
    });
    // 模型配置值表维护表单
    $('#mtSearch').addEventListener('input', function () { renderModelTable(this.value); });
    $('#mtNew').addEventListener('click', newModelRow);
    $('#mtSave').addEventListener('click', saveModelRow);
    $('#mtCancel').addEventListener('click', function () { $('#modalModelTable').hidden = true; });
    // 基础信息维护表单
    $('#biSave').addEventListener('click', saveGlobalConfig);
    $('#workerSearch').addEventListener('input', function () { filterWorkers(this.value); });

    // 压制 Chrome 自动补全下拉框：先设 readonly（Chrome 不对 readonly 弹历史列表），
    // 聚焦时再移除 readonly 恢复可输入。
    var es = $('#workerSearch');
    if (es) {
      es.setAttribute('readonly', '');
      es.addEventListener('focus', function () { this.removeAttribute('readonly'); });
      es.addEventListener('blur', function () { this.setAttribute('readonly', ''); });
    }

    // 新建worker表单：拦截 Enter 隐式提交（避免页面刷新），统一走保存按钮
    var ef = $('#workerForm');
    if (ef) ef.addEventListener('submit', function (e) { e.preventDefault(); saveWorker(); });

    // 顶部「全局配置」按钮已移除（worker 模型配置改为独立副本，入口在 worker 弹窗 / 快捷模型）
    var bm = $('#btnModel');
    if (bm) bm.addEventListener('click', openGlobalConfigModal);
    $('#btnSaveModel').addEventListener('click', saveModel);
    $('#btnProbe').addEventListener('click', probeModel);
    var btnProbeGlobal = $('#btnProbeGlobal');
    if (btnProbeGlobal) btnProbeGlobal.addEventListener('click', probeGlobalModel);
    $('#gmPreset').addEventListener('change', function () { applyPreset($('#gmPreset').value); });

    // 单按钮二合一：忙且无文本 → 停止；有文本 → 发送（忙时只入本地队列，不碰服务端）
    // 发送前会先删除当前会话所有非运行中任务，避免旧任务/旧消息干扰重发（需求：先调用 tdel-btn 删除逻辑再重新发送）。
    $('#btnSend').addEventListener('click', function () {
      var ta = $('#chatInput');
      var hasText = ta && (ta.value || '').trim().length > 0;
      if (S.busy && !hasText) { stopChat(); return; }
      // 忙时 send() 只会写本地队列，一个请求都不发 —— 也就没理由顺手删服务端的积压任务。
      if (S.busy) { send(); return; }
      deleteNonRunningSessionTasks().then(send).catch(send);
    });
    $('#btnAttach').addEventListener('click', function () {
      var fi = $('#fileAttach');
      if (fi && !fi.disabled) fi.click();
    });
    $('#btnClearInput').addEventListener('click', function () {
      var input = $('#chatInput');
      input.value = '';
      S._fitInput && S._fitInput();
      refreshComposerButtons();
      clearAttachments();
    });
    $('#fileAttach').addEventListener('change', function () {
      var files = Array.prototype.slice.call(this.files || []);
      var self = this;
      if (!files.length) return;
      var vision = !!(S.worker && S.worker.visionEnabled);
      // 非视觉模型：过滤掉图片（用户需求：不支持视觉的模型不发送图片）
      var picked = [], skippedImg = 0, skippedNames = [];
      files.forEach(function (f) {
        var isImg = (f.type && f.type.indexOf('image/') === 0);
        if (isImg && !vision) { skippedImg++; skippedNames.push(f.name); return; }
        picked.push(f);
      });
      if (skippedImg) {
        toast('当前模型不支持图片，已跳过 ' + skippedImg + ' 个图片文件', 'warn');
        S.skippedImages = S.skippedImages || [];
        skippedNames.forEach(function (n) { if (S.skippedImages.indexOf(n) < 0) S.skippedImages.push(n); });
        renderSkippedImages();
      }
      if (!picked.length) { self.value = ''; return; }
      // 先并行读取文本类文件内容（发送时随附件注入模型正文），读完再上传
      var reads = picked.map(function (f) {
        if (!isTextFile(f)) return Promise.resolve(null);
        return readFileText(f).then(function (txt) { return { key: f.name + '\u0000' + f.size, txt: txt }; });
      });
      Promise.all(reads).then(function (resList) {
        var textMap = {};
        resList.forEach(function (r) { if (r) textMap[r.key] = r.txt; });
        return uploadFiles(picked).then(function (items) {
          items.forEach(function (it) {
            var mime = it.mime || '';
            var isImg = mime.indexOf('image/') === 0;
            var key = it.name + '\u0000' + it.size;
            // 优先使用客户端读取的内容，其次用服务端返回的 content（后端对文本文件已注入）
            var content = textMap[key] != null ? textMap[key] : (it.content || null);
            S.attachments.push({
              id: it.id, url: it.url, name: it.name, mime: mime, size: it.size,
              kind: isImg ? 'image' : (it.kind || 'file'), content: content
            });
          });
          renderAttachPreview();
        });
      }).catch(function (e) {
        toast('文件上传失败：' + (e && e.message ? e.message : '未知错误'), 'err');
      }).then(function () { self.value = ''; });
    });
    $('#btnClearChat').addEventListener('click', clearChat);
    // 快捷模型设置（⚙ 按钮）：两行 + 子菜单 + 存储位置提示
    //   模型行：选项取自 /api/ai/config/models（即 model_configs 表），不再硬编码温度档。
    //   推理强度：固定 enum（暂无 API 暴露），仅写入 reasoningEffort 字段。
    //   读写端点：始终写入当前 worker 自身的 modelConfig（详见 persistQuickModel）。
    initQuickModelSettings();
    function initQuickModelSettings() {
      var btn = $('#btnQuickModel');
      var pop = $('#quickModelPopover');
      var sub = $('#qmSubmenu');
      if (!btn || !pop || !sub) return;
      // 推理强度 enum（与全局默认配置 → 模型配置 → 推理强度下拉完全对齐：
      //   (不指定)/最小/低/中/高/最高；最高档 v='maximum' 在 DeepSeek 端归一化为 'max'）
      var QM_REASONING_OPTS = [
        { v: '',         label: '(不指定)' },
        { v: 'minimal',  label: '最小' },
        { v: 'low',      label: '低' },
        { v: 'medium',   label: '中' },
        { v: 'high',     label: '高' },
        { v: 'maximum',  label: '最高' },
      ];
      function reasoningText(v) {
        var o = QM_REASONING_OPTS.find(function (x) { return x.v === v; });
        return o ? o.label : String(v || '');
      }
      // 当前选中模型对象（优先 liveModels，其次 modelConfigs）
      function pickModelById(id) {
        if (!id) return null;
        var live = (S.liveModels || []).find(function (m) { return m.id === id; });
        if (live) return { id: live.id, label: live.id, provider: live.provider, baseUrl: live.baseUrl, _source: 'live' };
        var row = (S.modelConfigs || []).find(function (m) { return m.id === id; });
        if (row) return row;
        return { id: id, label: id, _source: 'unknown' };
      }
      function modelLabel(m) {
        if (!m) return '—';
        // 优先展示真实模型名：model_configs 预设行的 name 是「预设别名」（如「内网 MLX」），
        // 折叠态按钮应显示实际模型名（如 Qwen3.6-35B-A3B-8bit）而非别名；live 模型无 model 字段则回落 id。
        return m.model || m.label || m.name || m.id || '—';
      }
      function truncate(s, n) {
        s = String(s || '');
        return s.length > n ? s.slice(0, n - 1) + '…' : s;
      }
      function renderRowTexts() {
        var rt = $('#qmReasoningText'); if (rt) rt.textContent = reasoningText(S.quickReasoningEffort);
        var mt = $('#qmModelText'); if (mt) mt.textContent = modelLabel(pickModelById(S.quickModelId));
        renderQuickModelLabel();
      }
      function renderQuickModelLabel() {
        var main = $('#qmMainLabel'); var sub = $('#qmSubLabel');
        if (!main || !sub) return;
        var m = pickModelById(S.quickModelId);
        main.textContent = truncate(modelLabel(m), 18);
        sub.textContent = reasoningText(S.quickReasoningEffort);
      }
      // 根据当前生效配置（worker 独立配置或默认配置）同步快捷按钮状态，不触发远端探活。
      // 远端模型列表仍延迟到 popover 打开时拉取（loadCurrentModelConfig）。
      function syncQuickModelState() {
        var cfg = null;
        if (S.worker && S.worker.modelConfig && Object.keys(S.worker.modelConfig).length &&
            S.worker.modelConfig.inherit !== true) {
          cfg = S.worker.modelConfig;
        } else {
          cfg = S.model || {};
        }
        S.quickReasoningEffort = (cfg && cfg.reasoningEffort) || '';
        var modelName = (cfg && cfg.model) || '';
        S.quickModelId = modelName;
        if (S.modelConfigs && modelName) {
          var match = S.modelConfigs.find(function (m) { return m.model === modelName; });
          if (match) S.quickModelId = match.id;
        }
        renderQuickModelLabel();
      }
      S.syncQuickModelState = syncQuickModelState;
      // 初始化默认值（boot 完成 / worker 切换 / loadModel 后会由 syncQuickModelState 覆盖为真实值）
      S.quickModelId = '';
      S.quickReasoningEffort = '';
      S.liveModels = [];        // 当前 worker 远端 /v1/models 返回的实时模型列表 [{id, owned_by, provider, baseUrl}]
      S.liveModelsKey = '';     // 缓存键：provider + '|' + baseUrl
      S.liveModelsLoading = false;     // 探活进行中（子菜单显示「正在获取…」而非基础表兜底）
      S.liveModelsUnreachable = false; // 下游不可达（探活失败）：子菜单显示空，不回退基础表
      S._liveModelsPromise = null;     // 进行中的探活 promise（子菜单打开时用于完成后重渲染）
      S._qmLiveCfg = null;             // 最近一次探活的 {provider, baseUrl}
      renderRowTexts();

      /**
       * 按当前 worker 配置（provider+baseUrl）走「后端代理」调 /v1/models 拿实时模型列表。
       * 不从基础表 model_configs 取（那些是预置的 DeepSeek 官方 / 内网 MLX 等少数几条，跟实际 worker
       * 连接的下游服务器能提供的模型清单不一致，例如 MLX 上面有 Qwen3.6-27B / Qwen3.6-35B-A3B-6bit /
       * Qwen3.6-35B-A3B-8bit / Qwen3.8-27B 等 7 个 Qwen 系列）。
       *
       * 用 POST /api/ai/config/probe：body 只传 {provider, baseUrl}（不传 apiKey，
       * 让后端用该 worker 落库的 model_config（含独立 apiKey）调用远端，避免前端持有/传输密钥）。
       *
       * 缓存：相同 workerId+provider+baseUrl 60s 内复用；切换 worker / 改 baseUrl 后重新拉。
       */
      function loadLiveModels(cfg) {
        if (!cfg || !cfg.baseUrl) {
          S.liveModels = [];
          S.liveModelsKey = '';
          S.liveModelsLoading = false;
          S.liveModelsUnreachable = false;
          return Promise.resolve([]);
        }
        var key = (cfg.workerId || '') + '|' + (cfg.provider || '') + '|' + cfg.baseUrl;
        var now = Date.now();
        if (key === S.liveModelsKey && S.liveModels && S.liveModels._ts && (now - S.liveModels._ts) < 60000) {
          return Promise.resolve(S.liveModels);
        }
        S.liveModelsLoading = true;
        var p = api('POST', '/api/ai/config/probe', { workerId: cfg.workerId, provider: cfg.provider, baseUrl: cfg.baseUrl })
          .then(function (d) {
            S.liveModelsLoading = false;
            var data = (d && d.data) ? d.data : d;
            if (!data || !data.ok) {
              // 下游不可达：显示空，不缓存（下次打开重试），也不回退基础表预置列表
              S.liveModels = [];
              S.liveModelsKey = '';
              S.liveModelsUnreachable = true;
              return [];
            }
            S.liveModelsUnreachable = false;
            var list = [];
            if (data.models) {
              // OpenAI standard: {object:'list', data:[{id, owned_by, ...}]}
              var arr = data.models;
              if (arr && arr.data && Array.isArray(arr.data)) arr = arr.data;
              if (Array.isArray(arr)) {
                arr.forEach(function (it) {
                  if (!it) return;
                  var id = it.id || it.model || it.name;
                  if (!id) return;
                  list.push({
                    id: id,
                    owned_by: it.owned_by || it.owner || '',
                    provider: cfg.provider,
                    baseUrl: cfg.baseUrl,
                  });
                });
              }
            }
            list._ts = now;
            list._key = key;
            S.liveModels = list;
            S.liveModelsKey = key;
            return list;
          })
          .catch(function (e) {
            // 探活异常（网络失败/接口报错）＝下游不可达：显示空，不缓存（下次打开重试），不回退基础表
            S.liveModelsLoading = false;
            S.liveModels = [];
            S.liveModelsKey = '';
            S.liveModelsUnreachable = true;
            return [];
          });
        S._liveModelsPromise = p;
        return p;
      }

      function buildModelOptions() {
        // 下游不可达（探活失败）：显示空，绝不回退 modelConfigs（基础表预置列表会误导用户以为模型可用）
        if (S.liveModelsUnreachable) return [];
        // 优先 liveModels（远端实时），仅「无可探活端点（无 baseUrl）」才 fallback modelConfigs
        var live = S.liveModels || [];
        if (live.length) {
          return live.map(function (m) {
            return {
              id: m.id,
              label: m.id,
              sub: m.owned_by ? ' ' + m.owned_by : (' ' + (m.provider || '') + ' · 实时'),
            };
          });
        }
        var list = S.modelConfigs || [];
        return list.map(function (m) {
          return {
            id: m.id,
            label: modelLabel(m),
            sub: m.provider ? (' ' + m.provider + '/' + (m.model || m.id)) : '',
          };
        });
      }
      function openSubmenu(rowEl) {
        var key = rowEl.getAttribute('data-qm-row');
        sub.dataset.key = key;
        pop.querySelectorAll('.qm-row.qm-open').forEach(function (r) { r.classList.remove('qm-open'); });
        rowEl.classList.add('qm-open');
        var html = '';
        if (key === 'model') {
          if (S.liveModelsLoading) {
            // 探活进行中：显示加载态，完成后若子菜单仍开着则原地重渲染
            html = '<div class="qm-sub-empty">正在获取模型列表…</div>';
            var pLive = S._liveModelsPromise;
            if (pLive) pLive.then(function () {
              if (!sub.hidden && sub.dataset.key === 'model') openSubmenu(rowEl);
            });
          } else {
            // 无缓存（首次/已过期）且已知探活端点：现场补一次探活，完成后原地重渲染
            if (!S.liveModelsKey && !S.liveModelsUnreachable && S._qmLiveCfg && S._qmLiveCfg.baseUrl) {
              var p2 = loadLiveModels(S._qmLiveCfg);
              if (p2) p2.then(function () {
                if (!sub.hidden && sub.dataset.key === 'model') openSubmenu(rowEl);
              });
              if (S.liveModelsLoading) html = '<div class="qm-sub-empty">正在获取模型列表…</div>';
            }
            if (!html) {
              var opts = buildModelOptions();
              if (!opts.length) {
                html = '<div class="qm-sub-empty">' + (S.liveModelsUnreachable
                  ? '下游模型不可达，暂无可用模型'
                  : '暂无模型（请去「更多 → 模型配置值表」添加）') + '</div>';
              } else {
                opts.forEach(function (o) {
                  var sel = o.id === S.quickModelId;
                  html += '<div class="qm-sub-opt' + (sel ? ' selected' : '') + '" data-qm-sub-value="' + escHtml(o.id) + '">' +
                    '<span class="qm-sub-name">' + escHtml(o.label) + '</span>' +
                    '<span class="qm-sub-sub">' + escHtml(o.sub) + '</span>' +
                    '</div>';
                });
              }
            }
          }
        } else if (key === 'reasoning') {
          QM_REASONING_OPTS.forEach(function (o) {
            var sel = o.v === S.quickReasoningEffort;
            html += '<div class="qm-sub-opt' + (sel ? ' selected' : '') + '" data-qm-sub-value="' + escHtml(o.v) + '">' + escHtml(o.label) + '</div>';
          });
        }
        sub.innerHTML = html;
        sub.hidden = false;
        // 「都向上弹」+ 子菜单 fixed 自适应：
        //   left = popover.right + 4（超视口右则贴右；超左则贴左）
        //   bottom = vh - row.top + 4 → sub 底边贴在 row 上方 4px（向上展开）
        //   max-height = row 上方可用空间（避免越出视口顶）
        //   必要时把 popover 下移（同步 rowR0）使 sub 完全在视口内
        var MENU_PAD = 6;
        var ROW_GAP = 4;
        var vh = window.innerHeight || document.documentElement.clientHeight;
        var vw = window.innerWidth || document.documentElement.clientWidth;
        var popR = pop.getBoundingClientRect();
        var rowR0 = rowEl.getBoundingClientRect();
        // 第一次布局：贴 rowEl 上方（向上弹）
        sub.style.left = Math.min(popR.right + 4, Math.max(MENU_PAD, vw - 144 - MENU_PAD)) + 'px';
        sub.style.top = 'auto';
        sub.style.bottom = (vh - rowR0.top + ROW_GAP) + 'px';
        // 上方可用高度 = row.top - GAP - PAD（向下展开时 = vh - bottom）
        var availH = Math.max(60, rowR0.top - ROW_GAP - MENU_PAD);
        sub.style.maxHeight = availH + 'px';
        var subR = sub.getBoundingClientRect();
        // 顶部越界（row 接近视口顶）：把 popover 下移 → rowR0 下移 → 上方空间变大
        if (subR.top < MENU_PAD) {
          var diffTop = MENU_PAD - subR.top;
          var curTop1 = parseFloat(pop.style.top) || popR.top;
          pop.style.top = (curTop1 + diffTop) + 'px';
          var newRowTop = rowR0.top + diffTop;
          sub.style.bottom = (vh - newRowTop + ROW_GAP) + 'px';
          sub.style.maxHeight = Math.max(60, newRowTop - ROW_GAP - MENU_PAD) + 'px';
          subR = sub.getBoundingClientRect();
        }
        // 底部越界（向上弹理论上 subR.bottom ≤ row.top - 4，但 row 接近视口底要兜底）
        if (subR.bottom > vh - MENU_PAD) {
          var diffBot = subR.bottom - (vh - MENU_PAD) + MENU_PAD;
          var curTop2 = parseFloat(pop.style.top) || popR.top;
          pop.style.top = (curTop2 + diffBot) + 'px';
          var newRowTop2 = rowR0.top + diffBot;
          sub.style.bottom = (vh - newRowTop2 + ROW_GAP) + 'px';
          sub.style.maxHeight = Math.max(60, newRowTop2 - ROW_GAP - MENU_PAD) + 'px';
          subR = sub.getBoundingClientRect();
        }
        // 左/右越界
        if (subR.left < MENU_PAD) sub.style.left = MENU_PAD + 'px';
        if (subR.right > vw - MENU_PAD) sub.style.left = Math.max(MENU_PAD, vw - subR.width - MENU_PAD) + 'px';
      }
      function closeSubmenu() { sub.hidden = true; }
      function closePopover() { pop.hidden = true; closeSubmenu(); }
      // 按钮 click：切换主 popover（向上弹：避免视口底部空间不足被裁）
      btn.addEventListener('click', function (e) {
        e.stopPropagation();
        if (pop.hidden) {
          var rect = btn.getBoundingClientRect();
          // 先临时显示以测量高度，再定位到按钮上方
          pop.hidden = false;
          pop.style.left = rect.left + 'px';
          pop.style.visibility = 'hidden';
          var h = pop.offsetHeight || 200;
          pop.style.visibility = '';
          pop.style.top = Math.max(6, rect.top - h - 6) + 'px';
          loadCurrentModelConfig().then(renderRowTexts);
        } else {
          closePopover();
        }
      });
      // 行 click：打开子菜单
      pop.querySelectorAll('.qm-row[data-qm-row]').forEach(function (row) {
        row.addEventListener('click', function (e) {
          e.stopPropagation();
          openSubmenu(row);
        });
      });
      // 子菜单选项 click：更新 state + 写入后端（按 inherit 选端点）+ 渲染 + 关闭子菜单
      sub.addEventListener('click', function (e) {
        e.stopPropagation();
        var opt = e.target.closest('.qm-sub-opt');
        if (!opt) return;
        var v = opt.getAttribute('data-qm-sub-value');
        var key = sub.dataset.key;
        if (!key) return;
        if (key === 'model') S.quickModelId = v;
        else if (key === 'reasoning') S.quickReasoningEffort = v;
        renderRowTexts();
        // 持久化到后端（按 inherit 选全局或独立端点）
        persistQuickModel(key);
        closeSubmenu();
      });

      /**
       * 若 worker edit dialog 当前正打开且编辑的就是 S.worker，
       * 重新填充「继承全局 / 模型 / 推理强度 / temperature / thinking / vision / maxTokens」
       * 等所有派生自 S.model 或 S.worker.modelConfig 的字段。
       * 不重置 fApiKey（保留用户已输入但未保存的 key 草稿）。
       */
      function refreshWorkerModalIfOpen() {
        var modal = document.getElementById('modalWorker');
        if (!modal || modal.hidden) return;
        if (modal.getAttribute('data-id') !== (S.worker && S.worker.id)) return;
        var w = S.worker;
        var wm = (w && w.modelConfig) || {};
        var gm = S.model || {};
        // 新建、或历史数据仍为继承壳（无实际字段 / 显式 inherit:true）时回退默认配置。
        var useDefault = !wm || Object.keys(wm).length === 0 || wm.inherit === true;
        var src = useDefault ? gm : wm;
        fillProviderSelect($('#fProvider'), src.provider || '');
        $('#fModel').value = src.model || '';
        $('#fBaseUrl').value = src.baseUrl || '';
        // fApiKey 不动（用户可能正在输入）
        $('#fTemp').value = (src.temperature !== undefined && src.temperature !== null) ? src.temperature : 0.7;
        $('#fMaxTokens').value = src.maxTokens || 100000;
        $('#fThinking').checked = (src.thinking !== undefined) ? !!src.thinking : true;
        $('#fVision').checked = (src.imageUrlEnabled !== undefined) ? !!src.imageUrlEnabled : false;
        $('#fReasoning').value = src.reasoningEffort || '';
      }

      /**
       * 持久化当前选择：
       *   - model 行：写 provider + model + temperature（来自被选 model_configs 行）+ 当前 reasoningEffort
       *   - reasoning 行：只更新 reasoningEffort，不动 model 相关字段
       *
       * 端点：始终写入当前 worker 自身（workers.model_config_json JSON 列）。
       * 每个 worker 拥有独立模型配置，与默认配置无继承关系。
       * 失败 toast，成功静默。
       */
      function persistQuickModel(changedKey) {
        if (!S.worker) return;
        var wm = (S.worker.modelConfig) || {};
        var picked = pickModelById(S.quickModelId);
        var reasoningEffort = S.quickReasoningEffort || '';
        // 以 worker 自身配置为基座（独立副本），叠加本次选择。
        // 关键：apiKey 绝对不能回传。S.worker.modelConfig 来自 API 出口脱敏对象，
        // 若回传会把掩码串写回 DB；即使后端 mergeModelConfig 会识别 ****，
        // 前端也不应承担此风险。快速选择器只改 model/reasoning，不应带 apiKey。
        var newMc = Object.assign({}, wm, { reasoningEffort: reasoningEffort });
        delete newMc.apiKey;
        delete newMc.api_key;
        delete newMc.apikey;
        if (changedKey === 'model' || (changedKey === undefined && picked)) {
          // 兼容两种来源：
          //   modelConfigs 行: {id, name, provider, model, baseUrl, temperature, ...}
          //   liveModels 项:   {id, provider, baseUrl, _source:'live'}  （同一 baseUrl 共享）
          //   切换 model 时只换 model 名字，baseUrl/provider 保留当前 worker 的；temperature 来自 wm 默认
          var pickedModelName = picked ? (picked.model || picked.id) : '';
          var pickedProvider = picked ? (picked.provider || '') : '';
          var pickedBaseUrl = picked ? (picked.baseUrl || '') : '';
          newMc.model = pickedModelName;
          if (pickedProvider) newMc.provider = pickedProvider;
          if (pickedBaseUrl) newMc.baseUrl = pickedBaseUrl;
          newMc.temperature = (typeof picked.temperature === 'number') ? picked.temperature : (wm.temperature || 0.7);
        }
        // 写 worker 自身：本地缓存同步 + 刷新行文字 + 若 dialog 开着也重渲染
        api('PUT', '/api/ai/workers/' + S.worker.id, { modelConfig: newMc })
          .then(function () {
            S.worker.modelConfig = newMc;
            if (Array.isArray(S.workers)) {
              var i2 = S.workers.findIndex(function (x) { return x.id === S.worker.id; });
              if (i2 >= 0) S.workers[i2].modelConfig = newMc;
            }
            renderRowTexts();
            renderQuickModelLabel();
            refreshWorkerModalIfOpen();
          })
          .catch(function (e) {
            toast('保存 worker 设置失败：' + (e && e.message || '未知'), 'err');
          });
      }

      /**
       * 打开 popover 时拉取当前实际生效配置：worker 独立配置直接取自身；
       * 仅历史数据显式 inherit:true 才回退全局默认。
       * 拉完后再走「远端 /v1/models」实时拉当前 worker 端点可用的模型列表（写入 S.liveModels），
       * 优先按 provider+model 命中 liveModels 项，回填到 S.quickModelId。
       */
      function loadCurrentModelConfig() {
        if (!S.worker) return Promise.resolve();
        var wm = (S.worker.modelConfig) || {};
        var inherit = wm.inherit === true; // 仅历史数据显式 inherit:true 才回退全局
        var cfgP = inherit
          ? api('GET', '/api/ai/config/model').catch(function () { return null; })
          : Promise.resolve(wm);
        return cfgP.then(function (cfg) {
          if (!cfg) return;
          // 推理强度
          var re = (typeof cfg.reasoningEffort !== 'undefined')
            ? cfg.reasoningEffort
            : (typeof cfg.reasoning_effort !== 'undefined' ? cfg.reasoning_effort : '');
          S.quickReasoningEffort = re || '';
          // 实时拉当前 worker 端点的模型列表
          S._qmLiveCfg = { provider: cfg.provider, baseUrl: cfg.baseUrl, workerId: S.worker && S.worker.id };
          return loadLiveModels({ provider: cfg.provider, baseUrl: cfg.baseUrl, workerId: S.worker && S.worker.id }).then(function (live) {
            if (!cfg.model) return;
            // 优先按 liveModels 命中：相同 baseUrl 下找同名 model
            var match = null;
            if (live && live.length) {
              match = live.find(function (m) { return m.id === cfg.model; }) || null;
            }
            if (!match && S.modelConfigs && S.modelConfigs.length) {
              // 退化：基础表里按 provider+model 命中
              match = (S.modelConfigs || []).find(function (m) {
                return m.provider === cfg.provider && m.model === cfg.model;
              }) || null;
              if (!match) match = (S.modelConfigs || []).find(function (m) { return m.model === cfg.model; }) || null;
              if (match) match = { id: match.id };
            }
            if (!match && cfg.model) {
              // 最后兜底：直接把 model 名作为 id（用户在远端新加的模型）
              match = { id: cfg.model };
            }
            S.quickModelId = match ? match.id : '';
          });
        });
      }
      // 全局点击 / ESC：关闭主 popover + 子菜单
      document.addEventListener('click', function (e) {
        if (pop.hidden && sub.hidden) return;
        if (e.target.closest('#quickModelPopover') || e.target.closest('#btnQuickModel')) return;
        closePopover();
      });
      document.addEventListener('keydown', function (e) {
        if (e.key === 'Escape') closePopover();
      });
    }
    $('#btnToggleDock').addEventListener('click', function () {
      var right = $('#colRight');
      var hidden = right.classList.toggle('dock-hidden');
      var rs = $('#rightResizer');
      if (rs) rs.classList.toggle('hidden', hidden);
      this.classList.toggle('off', hidden);
      this.title = hidden ? '显示右侧面板' : '隐藏右侧面板';
    });
    $('#btnCloseChat').addEventListener('click', closeCurrentChat);
    // 上下文用量：dock 面板刷新按钮 + 展开时自动加载
    var reloadCtxBtn = $('#btnReloadCtxUsage');
    if (reloadCtxBtn) reloadCtxBtn.addEventListener('click', function () { if (S.worker) loadCtxUsage(); });
    // 监听 context 面板展开 → 首次展开时自动加载
    document.querySelectorAll('.dock-acc-header[data-toggle="context"]').forEach(function (h) {
      h.addEventListener('click', function () {
        var sec = this.closest('.dock-acc-section');
        if (sec && !sec.classList.contains('collapsed') && S.worker && !ctxLoaded) {
          loadCtxUsage();
        }
      });
    });
    $('#chatInput').addEventListener('keydown', function (e) {
      if (S_slash.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); slashMove(1); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); slashMove(-1); return; }
        if (e.key === 'Enter' || e.key === 'Tab') {
          if (S_slash.items.length) { e.preventDefault(); applySlash(S_slash.items[S_slash.index]); }
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); closeSlashMenu(); return; }
      } else if (S_at.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); atMove(1); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); atMove(-1); return; }
        if (e.key === 'Enter' || e.key === 'Tab') {
          if (S_at.items.length) { e.preventDefault(); applyAtRef(S_at.items[S_at.index]); }
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); closeAtMenu(); return; }
      }
      // 输入法组词期间的回车是在「确认候选词」，不是发送 —— 中文输入下少这一道就会误发。
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(); }
    });

    // 本地待发队列：整张列表只绑一次点击委托
    bindChatQueue();

    /* textarea 自动撑高：随内容行数动态调整高度 */
    (function () {
      var ta = $('#chatInput');
      function fit() {
        ta.style.height = 'auto';
        ta.style.height = Math.min(ta.scrollHeight, 200) + 'px';
        refreshComposerButtons();
      }
      ta.addEventListener('input', fit);
      // 初始适配 + 窗口 resize 后也重新计算（防极端情况）
      fit();
      window.addEventListener('resize', fit);
      // 暴露给 send() 清空后调用
      S._fitInput = fit;
      // 斜杠指令 / @文件引用 面板：输入时分别根据 caret 处 / 或 @ 开头的词触发与过滤
      ta.addEventListener('input', function () { updateSlashMenu(); updateAtMenu(); });
      // 事件委托：面板只绑定一次，避免每次渲染重复 addEventListener
      attachPaletteDelegation('#slashMenu', S_slash, applySlash);
      attachPaletteDelegation('#atMenu', S_at, applyAtRef);
    })();

    // 点击面板外部（非输入框、非面板）时关闭斜杠 / @ 菜单
    document.addEventListener('click', function (e) {
      var sbox = $('#slashMenu');
      if (sbox && !sbox.hidden && !sbox.contains(e.target) && e.target !== $('#chatInput')) closeSlashMenu();
      var abox = $('#atMenu');
      if (abox && !abox.hidden && !abox.contains(e.target) && e.target !== $('#chatInput')) closeAtMenu();
    });

    // 输入框粘贴图片：剪贴板里 image/* → 上传到 /api/ai/uploads → 加为附件
    // 兜底：若剪贴板无 image 但与 S._lastCopy 缓存的文本一致且在 60s 内，从内存补回图片
    $('#chatInput').addEventListener('paste', function (e) {
      var cd = e.clipboardData;
      if (!cd) return;
      var files = [];
      for (var i = 0; i < cd.items.length; i++) {
        var it = cd.items[i];
        if (it.kind === 'file' && it.type && it.type.indexOf('image/') === 0) {
          var f = it.getAsFile();
          if (f) files.push(f);
        }
      }
      // 兜底：clipboardData 里的图片丢了 → 查 S._lastCopy 内存缓存
      if (!files.length && S._lastCopy && (Date.now() - S._lastCopy.ts) < 60000) {
        var pastedText = cd.getData && cd.getData('text/plain') || '';
        if (pastedText.trim() && pastedText.trim() === S._lastCopy.text.trim()) {
          files = S._lastCopy.blobs.map(function (b) {
            return new File([b.blob], b.name, { type: b.mime });
          });
        }
      }
      if (!files.length) return; // 让浏览器默认处理纯文本粘贴
      e.preventDefault();
      // 把剪贴板里的文本手动插入到 input（替代被 preventDefault 阻止的默认行为）
      var pastedText2 = cd.getData && cd.getData('text/plain') || '';
      if (pastedText2) {
        var input = $('#chatInput');
        if (input) {
          if (document.queryCommandSupported && document.queryCommandSupported('insertText')) {
            document.execCommand('insertText', false, pastedText2);
          } else {
            var start = input.selectionStart || input.value.length;
            var end = input.selectionEnd || input.value.length;
            input.value = input.value.slice(0, start) + pastedText2 + input.value.slice(end);
            input.selectionStart = input.selectionEnd = start + pastedText2.length;
            input.dispatchEvent(new Event('input', { bubbles: true }));
          }
        }
      }
      uploadFiles(files).then(function (items) {
        items.forEach(function (it) {
          S.attachments.push({
            id: it.id, url: it.url, name: it.name, mime: it.mime || '', size: it.size,
            kind: 'image', content: it.content || null
          });
        });
        renderAttachPreview();
        toast('已粘贴 ' + files.length + ' 张图片', 'ok');
      }).catch(function (err) {
        toast('粘贴图片失败：' + (err && err.message || '未知错误'), 'err');
      });
    });

    $('#btnNewSession').addEventListener('click', newSession);
    $('#btnReloadSessions').addEventListener('click', function () { loadSessions(S.sessionId).catch(fail); });

    // 用户记忆 / 客户配置已合并进 worker 编辑弹窗的「记忆」面板（不再作为独立 tab），不再需要独立按钮绑定

    $('#btnReloadFiles').addEventListener('click', function () { loadFiles(S.fileDir).catch(fail); });
    $('#btnSwitchDir').addEventListener('click', function () {
      if (!S.worker) return;
      // 用当前完整路径（worker工作目录 + 当前子目录）作为初始路径
      var base = S.worker.workingDir || '';
      var cur = (S.fileDir && S.fileDir !== '.') ? S.fileDir : '';
      var initial = cur ? base + (base.endsWith('/') || base.endsWith('\\') ? '' : '/') + cur : base;
      DirPicker.open(initial, function (absPath) {
        // 先关闭弹窗（不依赖内部 close 时序）
        DirPicker.close();
        // 提交到服务端：把选中的绝对路径作为 worker 的新工作目录持久化
        var wd = absPath;
        api('PUT', API + '/' + S.worker.id, { workingDir: wd }).then(function (w) {
          S.worker = w;
          S.fileDir = '.';
          $('#filePath').textContent = (w.workingDir || wd);
          toast('已切换工作目录', 'ok');
          return loadFiles('.');
        }).catch(function (e) { fail(e); loadFiles('.').catch(function(){}); });
      });
    });
    $('#btnNewFile').addEventListener('click', function () { newEntry(false); });
    $('#btnNewDir').addEventListener('click', function () { newEntry(true); });
    $('#btnOpenDir').addEventListener('click', function () {
      if (!S.worker) return;
      api('POST', API + '/' + S.worker.id + '/files/open', { path: S.fileDir || '.' })
        .then(function () { toast('已在资源管理器中打开'); }).catch(fail);
    });
    FileModal.bind();
    initTraceModal();
    initReviewerRunModal();
    initTestRunModal();
    initReviewHistoryModal();
    initCapabilityTestModal();
    ChatScroll.init();

    bindModals();
    bindDock();
    $('#btnReloadTodos').addEventListener('click', function () { loadTodos().catch(fail); });
    // 刷新按钮：排队消息已并入 sessionTaskList，统一刷新该列表
    $('#btnReloadPending').addEventListener('click', function () { loadSessionTasks().catch(fail); });
    // 后台任务面板：刷新按钮 + 列表事件委托（输出 / 停止）
    var btnBgRefresh = $('#btnBgTasksRefresh');
    if (btnBgRefresh) btnBgRefresh.addEventListener('click', function () { loadBackgroundTasks().catch(fail); });
    var bgList = $('#bgTaskList');
    if (bgList) bgList.addEventListener('click', function (e) {
      var tgt = e.target.closest ? e.target.closest('button[data-task]') : null;
      if (!tgt) return;
      var tid = tgt.getAttribute('data-task');
      if (tgt.classList.contains('bgt-output')) bgShowOutput(tid);
      else if (tgt.classList.contains('bgt-kill')) bgKillTask(tid);
    });
  }

  // ============================================================ 维护：角色预设
  var rpEditingId = null;
  var mtRows = [];
  var mtEditingId = null;
  var mtPickMode = false;
  var mtPickTarget = 'worker'; // 'worker' | 'global'

  function closeTsMenu() {
    var p = $('#tsMenuPopup'); if (p) p.style.display = 'none';
    var b = $('#tsMenuBtn'); if (b) b.classList.remove('active');
  }

  // ---------------------------------------------------------- 全屏能力自检（function calling / MCP / Skill）
  function openCapabilityTestModal() {
    closeTsMenu();
    $('#capabilityTestModal').classList.add('active');
    // 从 worker 弹窗打开时提示测试以该 worker 的工作目录执行；否则为全局工作区。
    var wm = document.getElementById('modalWorker');
    var wid = wm ? (wm.getAttribute('data-id') || '') : '';
    setText('#ctSub', wid
      ? '点击左侧 工具 / 技能 / MCP 项开始测试；测试以当前 worker 的工作目录执行'
      : '点击左侧 工具 / 技能 / MCP 项，右侧弹出测试窗体（功能描述 + demo 参数 + 测试按钮），点击测试执行实际功能');
    capDynamicOptions = {};
    if (wid) loadCapDynamicOptions(wid);
    loadCapabilityTools();
  }

  function closeCapabilityTestModal() {
    $('#capabilityTestModal').classList.remove('active');
  }

  // 加载能力自检所需的动态下拉数据（如 session_id 下拉列表）。
  function loadCapDynamicOptions(wid) {
    if (!wid) return;
    api('GET', API + '/' + encodeURIComponent(wid) + '/sessions')
      .then(function (data) {
        if (Array.isArray(data)) {
          capDynamicOptions.sessions = data;
          // 若当前已渲染的表单包含 session_id 下拉，刷新之
          if (capCurrentTool) renderSchemaForm(capCurrentTool.parameters, collectFormArgs());
        }
      })
      .catch(function (e) { log('warn', 'cap', 'loadCapDynamicOptions 失败:', e && e.message); });
  }

