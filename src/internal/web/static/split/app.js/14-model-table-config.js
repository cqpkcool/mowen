  /** 编辑/新建表单与底部「保存 / 返回列表」按钮同开同关，收口到一处防三个节点显隐分叉。 */
  function mtFormOpen(on) {
    $('#mtForm').hidden = !on;
    $('#mtSave').hidden = !on;
    $('#mtBack').hidden = !on;
  }

  function newModelRow() {
    mtEditingId = null;
    $('#mtFormTitle').textContent = '新建配置';
    $('#mtFName').value = '';
    // 以全局默认模型配置（后端 GET /api/ai/config/model）为预填模板，避免前端硬编码默认值
    var m = S.model || {};
    fillProviderSelect($('#mtFProvider'), m.provider || 'openai', ['custom']);
    $('#mtFModel').value = m.model || '';
    $('#mtFBaseUrl').value = m.baseUrl || '';
    $('#mtFApiKey').value = '';
    $('#mtFApiKey').placeholder = '输入 API Key';
    $('#mtFTemp').value = m.temperature !== undefined ? m.temperature : 0.7;
    $('#mtFMaxTokens').value = m.maxTokens || 100000;
    // 超时：界面「秒」（后端毫秒），读时 ÷1000；兜底 600s 与 model.timeoutMs 默认一致
    $('#mtFTimeoutMs').value = (m.timeoutMs > 0) ? Math.round(m.timeoutMs / 1000) : 600;
    $('#mtFConnMs').value = (m.connectTimeoutMs > 0) ? Math.round(m.connectTimeoutMs / 1000) : 8;
    $('#mtFRetries').value = m.maxRetries != null ? m.maxRetries : 1;
    $('#mtFRetryCap').value = m.maxRetryAttemptsCap != null ? m.maxRetryAttemptsCap : 5;
    $('#mtFRetryBackoffMs').value = m.retryBackoffMs != null ? m.retryBackoffMs : 3000;
    $('#mtFThinking').checked = !!m.thinking;
    $('#mtFVision').checked = !!m.imageUrlEnabled;
    $('#mtFReasoning').value = m.reasoningEffort || '';
    $('#mtFormErr').textContent = '';
    mtFormOpen(true);
    $('#mtFName').focus();
  }

  function editModelRow(r) {
    mtEditingId = r.id;
    $('#mtFormTitle').textContent = '编辑配置 · ' + (r.name || r.id);
    $('#mtFName').value = r.name || '';
    fillProviderSelect($('#mtFProvider'), r.provider || 'openai', ['custom']);
    $('#mtFModel').value = r.model || '';
    $('#mtFBaseUrl').value = r.baseUrl || '';
    $('#mtFApiKey').value = r.apiKey || '';
    $('#mtFApiKey').placeholder = r.apiKeySet ? '（已脱敏，留空保留原值）' : '输入 API Key';
    $('#mtFTemp').value = r.temperature != null ? r.temperature : 0.7;
    $('#mtFMaxTokens').value = r.maxTokens || 100000;
    // 超时：界面「秒」（后端毫秒），读时 ÷1000
    $('#mtFTimeoutMs').value = (r.timeoutMs > 0) ? Math.round(r.timeoutMs / 1000) : 600;
    $('#mtFConnMs').value = (r.connectTimeoutMs > 0) ? Math.round(r.connectTimeoutMs / 1000) : 8;
    $('#mtFRetries').value = r.maxRetries != null ? r.maxRetries : 1;
    $('#mtFRetryCap').value = r.maxRetryAttemptsCap != null ? r.maxRetryAttemptsCap : 5;
    $('#mtFRetryBackoffMs').value = r.retryBackoffMs != null ? r.retryBackoffMs : 3000;
    $('#mtFThinking').checked = !!r.thinking;
    $('#mtFVision').checked = !!r.imageUrlEnabled;
    $('#mtFReasoning').value = r.reasoningEffort || '';
    $('#mtFormErr').textContent = '';
    mtFormOpen(true);
    $('#mtFName').focus();
  }

  function saveModelRow() {
    var name = $('#mtFName').value.trim();
    var model = $('#mtFModel').value.trim();
    var baseUrl = $('#mtFBaseUrl').value.trim();
    if (!name) { $('#mtFormErr').textContent = '名称不能为空'; return; }
    if (!model) { $('#mtFormErr').textContent = '模型名不能为空'; return; }
    if (!baseUrl) { $('#mtFormErr').textContent = 'Base URL 不能为空'; return; }
    var body = {
      name: name,
      provider: $('#mtFProvider').value,
      model: model,
      baseUrl: baseUrl,
      temperature: Number($('#mtFTemp').value),
      maxTokens: Number($('#mtFMaxTokens').value),
      // 超时：界面填「秒」，落库统一毫秒（空值不下发，后端按默认处理）
      timeoutMs: secondsToMs($('#mtFTimeoutMs').value) || undefined,
      connectTimeoutMs: secondsToMs($('#mtFConnMs').value) || undefined,
      maxRetries: Number($('#mtFRetries').value),
      maxRetryAttemptsCap: Number($('#mtFRetryCap').value),
      retryBackoffMs: Number($('#mtFRetryBackoffMs').value),
      thinking: $('#mtFThinking').checked,
      imageUrlEnabled: $('#mtFVision').checked,
      reasoningEffort: $('#mtFReasoning').value
    };
    var k = $('#mtFApiKey').value.trim();
    if (k) body.apiKey = k;
    var p = mtEditingId
      ? api('PUT', MODEL_API + '/' + mtEditingId, body)
      : api('POST', MODEL_API, body);
    p.then(function () {
      mtFormOpen(false);
      toast(mtEditingId ? '已更新配置' : '已新建配置', 'ok');
      return loadModelTable().then(function () { return loadModel(); });
    }).catch(fail);
  }

  function deleteModelRow(id, name) {
    confirmDialog('删除模型配置「' + (name || id) + '」？').then(function (ok) {
      if (!ok) return;
      api('DELETE', MODEL_API + '/' + id).then(function () {
        toast('已删除', 'ok');
        return loadModelTable().then(function () { return loadModel(); });
      }).catch(fail);
    });
  }

  // ============================================================ 维护：配置（全局默认 / 员工运行参数 共用一套渲染）

  /** 全局默认配置 schema 与值（boot 时拉取，新建 worker 弹窗也复用）。 */
  var CONFIG_SCHEMA = [];
  var CONFIG_VALUES = {};

  function cfgInputId(name) { return 'cfg_' + name; }

  function safeJson(x) {
    try { return typeof x === 'string' ? JSON.parse(x) : (x || {}); } catch (e) { return {}; }
  }

  /**
   * 通用配置字段渲染：按 schema 分组渲染输入控件。
   * opts: { schema, values, base, mode } —— mode='worker' 时与 base 比较，差异项标「已覆盖」并提供「恢复全局」。
   */
  function renderConfigFields(container, opts) {
    var schema = opts.schema || [], values = opts.values || {}, base = opts.base || {}, mode = opts.mode || 'global', filterGroup = opts.filterGroup || null;
    container.innerHTML = '';
    var filtered = filterGroup ? schema.filter(function (f) { return f.group === filterGroup; }) : schema;
    if (!filtered.length) { container.appendChild(el('div', 'maint-form-err', '暂无可配置项')); return; }
    var groups = {};
    filtered.forEach(function (f) { (groups[f.group] = groups[f.group] || []).push(f); });
    Object.keys(groups).forEach(function (g) {
      container.appendChild(el('div', 'cfg-group-title', g));
      groups[g].forEach(function (f) {
        var val = (values[f.name] != null) ? values[f.name] : f.def;
        var fg = el('div', 'form-group');
        // bool 类型由 cfg-check-row 自带 label，不在此处重复添加
        if (f.type !== 'bool') {
          // 给 label 加 for= 关联到 input，消除 DevTools "No label associated with a form field" 警告
          var lab = el('label', null, f.label + (f.unit ? '（' + f.unit + '）' : ''));
          lab.htmlFor = cfgInputId(f.name);
          fg.appendChild(lab);
        }
        var input;
        if (f.type === 'select' || f.type === 'enum') {
          input = el('select', 'worker-select'); input.id = cfgInputId(f.name);
          var modeLabels = { assistant: '助理（直接干）', ask: '问答（只回答）', plan: '计划（先规划）', agent: '智能体模式' };
          (f.options || []).forEach(function (o) {
            var op = document.createElement('option');
            op.value = o;
            op.textContent = (f.type === 'enum' && modeLabels[o]) ? modeLabels[o] : o;
            if (String(val) === o) op.selected = true;
            input.appendChild(op);
          });
        } else if (f.type === 'bool') {
          input = el('input'); input.type = 'checkbox'; input.id = cfgInputId(f.name);
          input.checked = (val === true || val === 'true' || val === 1 || val === '1');
          var checkRow = el('div', 'cfg-check-row');
          checkRow.appendChild(input);
          // 给布尔 label 加 for= 关联到 checkbox，DevTools 友好
          var boolLab = el('label', 'cfg-check-label', f.label);
          boolLab.htmlFor = cfgInputId(f.name);
          checkRow.appendChild(boolLab);
          fg.appendChild(checkRow);
        } else if (f.type === 'string') {
          // 文本字段必须用 text 输入并原样保留字符串（曾因落到 number 分支，空值经
          // Number("")=0 落库成数字 0，如 weChatTargetWorkerId）。
          input = el('input'); input.type = 'text'; input.id = cfgInputId(f.name);
          input.value = (val == null || val === 0) ? '' : String(val);
        } else {
          input = el('input'); input.type = 'number'; input.id = cfgInputId(f.name);
          // 浮点字段（如轮询间隔秒，可小数）放开 step，否则 number input 默认 step=1 无法录入 0.2
          input.step = (f.type === 'float') ? 'any' : '1';
          if (f.min != null) input.min = f.min;
          if (f.max != null) input.max = f.max;
          input.value = val;
        }
        if (f.type !== 'bool') fg.appendChild(input);
        // 存储键小字标识（schema 驱动版：worker 弹窗 + 全局配置的运行参数面板共用）
        // 注意：不加 data-cfg-key 标记，避免 openWorkerModal/openGlobalConfigModal 末尾的
        // applyCfgKeyHints(formRoot, ...) 把这些节点误清（它只清 [data-cfg-key]）。
        var keyHint = el('div', 'cfg-key');
        keyHint.textContent = (mode === 'worker')
          ? ('key: workers.config["' + f.name + '"]')
          : ('key: ' + f.name + ' (config.properties)');
        keyHint.title = '双击复制完整 key';
        keyHint.addEventListener('dblclick', function () {
          try { navigator.clipboard.writeText(keyHint.textContent || ''); } catch (_) {}
        });
        fg.appendChild(keyHint);
        container.appendChild(fg);
      });
    });
  }

  /** 两个配置值是否相等（按类型归一化比较）。 */
  function valsEqual(a, b, type) {
    if (type === 'bool') return !!a === !!b;
    return String(a) === String(b);
  }

  /** 从容器收集字段值。
   * mode='worker'：仅返回与全局默认（base）不同的覆盖项，未改的键不写入 —— 使 worker.config 最小、
   * 「已覆盖」标注有意义，且契合「新增 worker 用全局配置初始化、只记录真正个性化的差异」的语义。
   * mode='global'：整体返回（全局配置本就是全量）。 */
  function collectConfigFields(container, opts) {
    var schema = opts.schema || [], base = opts.base || {}, mode = opts.mode || 'global';
    var out = {};
    schema.forEach(function (f) {
      var inp = document.getElementById(cfgInputId(f.name));
      if (!inp) return;
      var val;
      if (f.type === 'select' || f.type === 'enum') val = inp.value;
      else if (f.type === 'bool') val = inp.checked;
      else if (f.type === 'string') val = (inp.value || '').trim();
      else val = Number(inp.value);
      if (mode === 'worker') {
        var b = (base[f.name] === undefined || base[f.name] === null) ? f.def : base[f.name];
        if (valsEqual(val, b, f.type)) return;
        // 字符串空值不写覆盖：视作「回落全局/未配置」，避免空串与 0 之类的脏值落库。
        if (f.type === 'string' && val === '') return;
      }
      out[f.name] = val;
    });
    return out;
  }

  // ── 开发环境·工具链路径（多行文本控件）──
  // 5 个路径 key（mavenPath/goPath/pythonPath/javaPath/nodePath）不再各自占一个 input，
  // 合并进 #devEnvPaths 一个 textarea：每行「名称: 路径」，保存时按名称解析回各 config key。
  var DEVENV_PATH_FIELDS = [
    { key: 'mavenPath', label: 'Maven' },
    { key: 'goPath', label: 'Go' },
    { key: 'pythonPath', label: 'Python' },
    { key: 'javaPath', label: 'Java' },
    { key: 'nodePath', label: 'Node.js' }
  ];
  // 名称 → config key（小写匹配；node 三种常见写法都收）
  var DEVENV_LABEL_MAP = {
    'maven': 'mavenPath', 'go': 'goPath', 'python': 'pythonPath',
    'java': 'javaPath', 'node.js': 'nodePath', 'nodejs': 'nodePath', 'node': 'nodePath'
  };
  var DEVENV_PATH_KEY_SET = { mavenPath: 1, goPath: 1, pythonPath: 1, javaPath: 1, nodePath: 1 };

  /** 路径对象 → textarea 文本（固定 5 行，未填的留空，保持槽位可见）。 */
  function devEnvPathsToText(paths) {
    paths = paths || {};
    return DEVENV_PATH_FIELDS.map(function (f) {
      var v = paths[f.key];
      return f.label + ': ' + (v == null ? '' : String(v));
    }).join('\n');
  }

  /** textarea 文本 → { paths, unknown }。
   * 每行「名称: 路径」（中英冒号均可，名称大小写不限）；名称识别不了的**非空行**进 unknown，
   * 由保存侧拦截——防止用户手滑写错标签时路径被静默丢弃。 */
  function devEnvTextToPaths(text) {
    var out = { paths: {}, unknown: [] };
    String(text || '').split(/\r?\n/).forEach(function (line) {
      if (!line.trim()) return;
      var m = line.match(/^\s*([^:：]+)\s*[:：]\s*(.*)$/);
      var key = m ? DEVENV_LABEL_MAP[m[1].trim().toLowerCase()] : null;
      if (!key) { out.unknown.push(line.trim()); return; }
      out.paths[key] = m[2].trim();
    });
    return out;
  }

  /** 检测本机开发环境：POST /api/ai/config/devenv-detect（纯读，后端不落库），
   *  把探测到的工具链路径合并进「工具链路径」多行文本控件、整段「开发环境说明」填进说明框；
   *  点「保存」才真正生效。只覆盖探测到的路径：没找到的工具链不动用户已填的值（空覆盖会把手工填的路径擦掉）。 */
  function detectDevEnv() {
    var btn = $('#devEnvDetect');
    if (btn) { btn.disabled = true; btn.textContent = '检测中…'; }
    api('POST', '/api/ai/config/devenv-detect').then(function (d) {
      var ta = $('#devEnvPaths');
      if (ta) {
        // 以控件里已解析出的路径为基座，探测到的 key 覆盖，再整体回写
        var cur = devEnvTextToPaths(ta.value).paths;
        ['mavenPath', 'goPath', 'pythonPath', 'javaPath', 'nodePath'].forEach(function (k) {
          if (d[k]) cur[k] = d[k];
        });
        ta.value = devEnvPathsToText(cur);
      }
      var desc = document.getElementById(cfgInputId('envDesc'));
      if (desc && d.envDesc) desc.value = d.envDesc;
      var found = ['javaPath', 'mavenPath', 'pythonPath', 'goPath', 'nodePath'].filter(function (k) { return d[k]; }).length;
      toast('检测完成：找到 ' + found + '/5 个工具链' + (d.osVersion ? ('，' + d.osVersion) : '') + '。点「保存」生效', 'ok');
    }).catch(fail).finally(function () {
      if (btn) { btn.disabled = false; btn.textContent = '检测本机环境并填充'; }
    });
  }

  function openGlobalConfigModal() {
    closeTsMenu();
    Promise.all([loadGlobalConfig(), loadModel()]).then(function (res) {
      var d = res[0];
      var ro = $('#biReadonly');
      if (ro) {
        ro.innerHTML = '';
        [
          ['服务地址', (d.values.host || '') + ':' + (d.values.port != null ? d.values.port : '')],
          ['数据目录', d.values.rootDir || ''],
          ['数据库', d.values.dbPath || ''],
          ['工作区', d.values.workspace || ''],
          ['MCP 目录', d.values.mcpDir || ''],
          ['技能目录', d.values.skillsDir || ''],
          ['版本', d.values.version || '']
        ].forEach(function (kv) {
          ro.appendChild(el('div', 'info-key', kv[0]));
          ro.appendChild(el('div', 'info-val', kv[1]));
        });
      }
      renderConfigFields($('#cfgFieldsSchedule'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '调度与连接' });
      renderConfigFields($('#cfgFieldsChatmode'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '对话模式' });
      renderConfigFields($('#cfgFieldsContext'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '上下文与工具' });
      renderConfigFields($('#cfgFieldsGuard'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '护栏与安全' });
      // 开发环境（全局默认，客户端本机工具链路径）
      // 5 个路径 key 已合并进上方 #devEnvPaths 多行文本控件，这里 schema 只留 envDesc。
      renderConfigFields($('#cfgFieldsDevEnv'), {
        schema: d.schema.filter(function (f) { return !DEVENV_PATH_KEY_SET[f.name]; }),
        values: d.values, mode: 'global', filterGroup: '开发环境'
      });
      var devEnvTa = $('#devEnvPaths');
      if (devEnvTa) devEnvTa.value = devEnvPathsToText(d.values || {});
      // 回填全局 worker 默认配置（记忆 + 能力开关）
      var wd = normalizeWorkerDefaults(d.values && d.values.workerDefaults);
      $('#gUserMemory').value = wd.userMemory || '';
      $('#gClientConfig').value = wd.clientConfig || '';
      $('#gNonEmployeeInfo').value = wd.nonEmployeeInfo || '';
      $('#gToolsEnabled').checked = wd.tools.enabled !== false;
      $('#gSkillsEnabled').checked = wd.skills.enabled !== false;
      $('#gMcpEnabled').checked = wd.mcp.enabled !== false;
      // 初始化全局能力编辑态，用于渲染列表和收集禁用项
      S_globalCapEdit = {
        tools: capDefault(wd.tools),
        skills: capDefault(wd.skills),
        mcp: capDefault(wd.mcp)
      };
      // 渲染全局默认工具/技能/MCP 列表（与 worker 弹窗共用同一份目录数据）
      ensureCapCatalogs().then(function () {
        renderCapList('gToolsList', 'tools', S.catTools || [], S_globalCapEdit.tools);
        renderCapList('gSkillsList', 'skills', S.catSkills || [], S_globalCapEdit.skills);
        renderCapList('gMcpList', 'mcp', S.catMcp || [], S_globalCapEdit.mcp);
      }).catch(function () {
        renderCapList('gToolsList', 'tools', [], S_globalCapEdit.tools);
        renderCapList('gSkillsList', 'skills', [], S_globalCapEdit.skills);
        renderCapList('gMcpList', 'mcp', [], S_globalCapEdit.mcp);
      });
      // 回填全局模型配置
      (function () {
        var m = S.model || {};
        fillProviderSelect($('#gProvider'), m.provider || '');
        $('#gModel').value = m.model || '';
        $('#gBaseUrl').value = m.baseUrl || '';
        $('#gApiKey').value = '';
        $('#gApiKey').placeholder = m.apiKeySet ? ('已配置（留空不修改）') : '未配置';
        $('#gTemp').value = m.temperature !== undefined ? m.temperature : 0.7;
        $('#gMaxTokens').value = m.maxTokens || 100000;
        $('#gThinking').checked = !!m.thinking;
        $('#gVision').checked = !!m.imageUrlEnabled;
        $('#gReasoning').value = m.reasoningEffort || '';
        $('#gGlobalStream').checked = getGlobalStreamPref();
        // 预设下拉无「当前默认」概念：默认选中第一个选项（用户点「选择」才拷贝字段）
        var sel = $('#gPreset');
        if (sel) {
          sel.value = sel.options.length ? sel.options[0].value : '';
        }
      })();
      // 全局能力主开关联动：取消勾选时列表变灰 + 禁用子项
      [
        { cb: 'gToolsEnabled', list: 'gToolsList', key: 'tools' },
        { cb: 'gSkillsEnabled', list: 'gSkillsList', key: 'skills' },
        { cb: 'gMcpEnabled', list: 'gMcpList', key: 'mcp' }
      ].forEach(function (pair) {
        var el = $('#' + pair.cb);
        if (!el) return;
        // 移除旧监听（防重复绑定）
        var newEl = el.cloneNode(true);
        el.parentNode.replaceChild(newEl, el);
        newEl.addEventListener('change', function () {
          if (S_globalCapEdit) S_globalCapEdit[pair.key].enabled = this.checked;
          var list = $('#' + pair.list);
          if (list) {
            list.classList.toggle('cap-off', !this.checked);
            list.querySelectorAll('input[type=checkbox]').forEach(function (cb) { cb.disabled = !this.checked; }.bind(this));
          }
        });
      });
      $('#biFormErr').textContent = '';
      // 注入存储键小字（全局默认模型对应 model_defaults 表 row id='global'）
      applyCfgKeyHints(document.getElementById('biConfigMain'), CFG_KEY_HINTS_GLOBAL_MODEL);
      show('#modalBasicInfo');
    }).catch(fail);
  }

  function loadGlobalConfig() {
    return api('GET', '/api/ai/config').then(function (d) {
      S.config = d;                 // { values, schema }
      CONFIG_SCHEMA = d.schema || [];
      CONFIG_VALUES = d.values || {};
      S.info = d.values || {};      // 兼容新建 worker 弹窗取 defaultMode
      S.workerDefaults = normalizeWorkerDefaults(d.values && d.values.workerDefaults);
      return d;
    });
  }

  /** 规范化全局 worker 默认配置：补齐缺失键，保证结构稳定。 */
  function normalizeWorkerDefaults(o) {
    o = (o && typeof o === 'object') ? o : {};
    var out = {
      userMemory: o.userMemory || '',
      clientConfig: o.clientConfig || '',
      nonEmployeeInfo: o.nonEmployeeInfo || '',
      tools: capDefault(o.tools),
      skills: capDefault(o.skills),
      mcp: capDefault(o.mcp)
    };
    return out;
  }
  function capDefault(c) {
    c = (c && typeof c === 'object') ? c : {};
    var selected = Array.isArray(c.selected) ? c.selected : null;
    var disabled = Array.isArray(c.disabled) ? c.disabled : [];
    return { enabled: c.enabled !== false, selected: selected, disabled: disabled.slice() };
  }

  function saveGlobalConfig() {
    $('#biFormErr').textContent = '';
    // 工具链路径：从多行文本控件解析回各 config key；识别不了的行拦截保存（防静默丢路径）
    var devEnv = devEnvTextToPaths($('#devEnvPaths') ? $('#devEnvPaths').value : '');
    if (devEnv.unknown.length) {
      $('#biFormErr').textContent = '「工具链路径」存在无法识别的行（格式应为「Maven: 路径」，每行一条）：' + devEnv.unknown[0];
      return;
    }
    var bodyS = collectConfigFields($('#cfgFieldsSchedule'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyC = collectConfigFields($('#cfgFieldsChatmode'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyX = collectConfigFields($('#cfgFieldsContext'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyG = collectConfigFields($('#cfgFieldsGuard'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyD = collectConfigFields($('#cfgFieldsDevEnv'), { schema: CONFIG_SCHEMA, mode: 'global' });
    Object.assign(bodyD, devEnv.paths);
    var body = Object.assign({}, bodyS, bodyC, bodyX, bodyG, bodyD);
    // 全局 worker 默认配置（记忆 + 能力开关）
    var gCap = S_globalCapEdit || { tools: capDefault(), skills: capDefault(), mcp: capDefault() };
    body.workerDefaults = {
      userMemory: $('#gUserMemory').value,
      clientConfig: $('#gClientConfig').value,
      nonEmployeeInfo: $('#gNonEmployeeInfo').value,
      tools: capToSelectedCfg(gCap.tools, S.catTools),
      skills: capToSelectedCfg(gCap.skills, S.catSkills),
      mcp: capToSelectedCfg(gCap.mcp, S.catMcp)
    };
    api('PUT', '/api/ai/config', body).then(function () {
      // 同时保存全局模型配置
      var modelBody = {
        provider: $('#gProvider').value.trim(),
        model: $('#gModel').value.trim(),
        baseUrl: $('#gBaseUrl').value.trim(),
        temperature: Number($('#gTemp').value),
        maxTokens: Number($('#gMaxTokens').value),
        thinking: $('#gThinking').checked,
        imageUrlEnabled: $('#gVision').checked,
        reasoningEffort: $('#gReasoning').value
      };
      var gKey = $('#gApiKey').value.trim();
      if (gKey) modelBody.apiKey = gKey;
      localStorage.setItem(LS_GLOBAL_STREAM, $('#gGlobalStream').checked ? '1' : '0');
      return api('PUT', '/api/ai/config/model', modelBody);
    }).then(function () {
      toast('全局默认配置已保存（运行参数 + 模型即时生效）', 'ok');
      $('#modalBasicInfo').setAttribute('hidden', '');
      return Promise.all([loadGlobalConfig(), loadModel()]);
    }).catch(fail);
  }

  /** 新建/编辑 worker 弹窗里的「运行参数」面板：全局默认基座 + 该 worker 局部覆盖。 */
  function renderWorkerConfig(w) {
    var ov = (w && w.config) ? (typeof w.config === 'string' ? safeJson(w.config) : w.config) : {};
    var merged = Object.assign({}, CONFIG_VALUES, ov);
    // 承接回复的 worker 默认=当前编辑的 worker：未配置（或历史脏值 0）时回填自身 id，
    // 保存后显式落库，语义「本 worker 承接回复」。留空/apI 直启的兜底仍在 Manager.Start。
    if (w && w.id && (!merged.weChatTargetWorkerId || merged.weChatTargetWorkerId === 0)) {
      merged.weChatTargetWorkerId = w.id;
    }
    // modalWorker 运行参数：4 个子分类（无基本信息 tab）
    renderConfigFields($('#workerCfgFieldsSchedule'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '调度与连接' });
    renderConfigFields($('#workerCfgFieldsChatmode'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '对话模式' });
    renderConfigFields($('#workerCfgFieldsContext'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '上下文与工具' });
    renderConfigFields($('#workerCfgFieldsGuard'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '护栏与安全' });
    // 微信自动回复组渲染进独立「微信」页签（监听启停 + 配置同页管理）
    renderConfigFields($('#workerCfgFieldsWechat'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '微信自动回复' });
  }

  /** 一键继承全局：把本 worker 的全部运行参数输入框回落到全局默认值，能力覆盖回落全局默认。
   * 仅影响前端编辑态，保存后 worker.config 才会真正只携带差异项（collectConfigFields 仅回写差异）。 */
  function resetWorkerToGlobal() {
    ['workerCfgFieldsSchedule', 'workerCfgFieldsChatmode', 'workerCfgFieldsContext', 'workerCfgFieldsGuard', 'workerCfgFieldsWechat'].forEach(function (id) {
      CONFIG_SCHEMA.forEach(function (f) {
        var inp = document.getElementById(cfgInputId(f.name));
        if (!inp) return;
        var gv = (CONFIG_VALUES[f.name] !== undefined && CONFIG_VALUES[f.name] !== null) ? CONFIG_VALUES[f.name] : f.def;
        if (f.type === 'bool') inp.checked = !!gv;
        else inp.value = gv;
      });
    });
    // 能力：回落全局默认（全部启用、无停用项）。
    var wd = normalizeWorkerDefaults(S.workerDefaults);
    S_capEdit = { tools: capDefault(wd.tools), skills: capDefault(wd.skills), mcp: capDefault(wd.mcp) };
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.checked = S_capEdit[key].enabled;
    });
    renderCapLists();
  }

  // ============================================================ 能力面板（工具 / 技能 / MCP）
  // 每个能力一组「主开关 + 逐项开关」：默认开启，可手动关闭/停用。
  // 编辑态暂存于 S_capEdit，保存时写入 worker.config 的 tools / skills / mcp 字段。
  var S_capEdit = null;
  // 全局默认配置的能力编辑态（与 S_capEdit 独立，用于 modalBasicInfo 的 defaults 面板）
  var S_globalCapEdit = null;

  // 新建 worker 时的默认工具勾选集（function calling 白名单）：
  // 与系统内置管理 worker 的默认工具一致（用户指定）：视频7 + 管理2 + 命令行4 + nuphus2。
  // 新建时默认只勾选这些、不全部勾选；其余工具由用户按需手动勾选。
  // 与后端 create_worker 工具（misc_tools.go defaultToolSelection）保持一致。
  var DEFAULT_TOOL_SELECTION = [
    // 视频（7）
    'video_compress', 'video_extract_audio', 'video_extract_frames', 'video_info',
    'video_to_gif', 'video_cut', 'audio_convert',
    // 管理（2）
    'create_role_preset', 'create_worker',
    // 命令行（4）
    'run_terminal_cmd', 'get_task_output', 'kill_task', 'list_tasks',
    // nuphus（2）
    'image_ocr', 'semantic_search'
  ];

  /** 拉取三类能力的服务端全量清单（一次拉取，多次复用）。 */
  function loadCapabilityCatalogs() {
    return Promise.all([
      api('GET', '/api/tools').then(function (d) {
        // 全局 ToolRegistry 包含 skill/mcp 桥接工具；工具面板只展示真正的 function calling 工具，
        // 排除 skill / mcp 分组（它们各自有独立的「技能」「MCP」面板）。
        var EXCLUDE_GROUPS = { skill: 1, mcp: 1 };
        S.catTools = ((d && d.tools) || []).filter(function (t) { return !EXCLUDE_GROUPS[t.group]; }).map(function (t) {
          return {
            name: t.name,
            label: t.name,
            desc: t.description || '',
            group: t.group || '',
            ro: !!t.readOnly
          };
        });
      }).catch(function () { S.catTools = []; }),
      api('GET', '/api/skills').then(function (d) {
        S.catSkills = ((d && d.skills) || []).map(function (s) {
          return {
            name: s.name,
            label: s.displayName || s.name,
            desc: s.description || (s.scope ? ('作用域：' + s.scope) : ''),
            group: 'skill',
            ro: false
          };
        });
      }).catch(function () { S.catSkills = []; }),
      api('GET', '/api/mcp/servers').then(function (d) {
        var servers = (d && d.servers) || [];
        S.catMcp = servers.map(function (s) {
          var tip = s.connected ? (s.toolCount + ' 个工具') : (s.enabled === false ? '已禁用' : '未连接');
          return {
            name: s.id,
            label: s.id,
            desc: (s.kind || 'mcp') + ' · ' + tip,
            group: 'mcp',
            ro: false
          };
        });
      }).catch(function () { S.catMcp = []; })
    ]).then(function () { S._capLoaded = true; });
  }

  /** 确保清单已加载（幂等）。 */
  function ensureCapCatalogs() {
    if (S._capLoaded) return Promise.resolve();
    return loadCapabilityCatalogs();
  }

  /** 从 worker.config 解析某能力的开关状态（worker 未配置时回落全局默认）。 */
  function capFromCfg(cfg, key, global) {
    var s = (cfg && cfg[key]) ? cfg[key] : (global || {});
    // 白名单 selected（显式勾选的工具名）；存在即生效，空数组表示「未选中任何项」。
    // 旧黑名单 disabled（未勾选的工具名映射）仍兼容：无 selected 时按 disabled 反推勾选态。
    var selected = Array.isArray(s.selected) ? s.selected : null;
    var disabled = {};
    (Array.isArray(s.disabled) ? s.disabled : []).forEach(function (n) { disabled[n] = true; });
    return { enabled: s.enabled !== false, selected: selected, disabled: disabled };
  }

  /** 打开弹窗时初始化编辑态：回填主开关 + 渲染列表。worker 未配置能力时以全局默认为基座。 */
  function initCapEdit(w) {
    var ov = (w && w.config) ? (typeof w.config === 'string' ? safeJson(w.config) : w.config) : {};
    var wd = S.workerDefaults || normalizeWorkerDefaults();
    S_capEdit = {
      tools: capFromCfg(ov, 'tools', wd.tools),
      skills: capFromCfg(ov, 'skills', wd.skills),
      mcp: capFromCfg(ov, 'mcp', wd.mcp)
    };
    // 新建 worker 且工具能力未显式限定（无 selected 白名单）时，
    // 默认只勾选核心工具集、不全部勾选；编辑已有 worker
    // 或全局默认已配置 selected 时保持原样。
    if (!w && S_capEdit.tools.enabled && !Array.isArray(S_capEdit.tools.selected)) {
      S_capEdit.tools.selected = DEFAULT_TOOL_SELECTION.slice();
    }
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.checked = S_capEdit[key].enabled;
    });
    ensureCapCatalogs().then(renderCapLists).catch(function () { renderCapLists(); });
  }

  /** 渲染三个能力的列表。 */
  function renderCapLists() {
    renderCapList('toolsList', 'tools', S.catTools || [], S_capEdit.tools);
    renderCapList('skillsList', 'skills', S.catSkills || [], S_capEdit.skills);
    renderCapList('mcpList', 'mcp', S.catMcp || [], S_capEdit.mcp);
  }

  // 分组标签中文映射（按 group 字段值映射成截图里的可读名称）
  var GROUP_LABELS = { core: '核心', file: '文件', search: '搜索', shell: '命令行', plan: '计划', context: '上下文', worker: '管理', browser: 'browser', studio: 'studio', skill: '技能', mcp: 'MCP', media_video: '视频', media_image: '图片', media_doc: '文档', nuphus_browser: '浏览器', nuphus_desktop: '桌面' };

  /** 构造一条 cap-item 行（label + checkbox + 名称 + group badge + 只读 + 描述）。 */
  function buildCapItem(it, state, key) {
    var row = el('label', 'cap-item');
    var cb = document.createElement('input');
    cb.type = 'checkbox';
    // 白名单语义：勾选态 = 主开关开 且（selected 存在则「在 selected 中」/ 否则「不在 disabled 映射中」）。
    var checked = state.enabled && (Array.isArray(state.selected)
      ? state.selected.indexOf(it.name) !== -1
      : !state.disabled[it.name]);
    cb.checked = checked;
    cb.disabled = !state.enabled;
    cb.setAttribute('data-name', it.name);
    cb.addEventListener('change', function () {
      if (Array.isArray(state.selected)) {
        // 白名单：勾选=加入 selected；取消=从 selected 移除。
        if (this.checked) {
          if (state.selected.indexOf(it.name) === -1) state.selected.push(it.name);
        } else {
          state.selected = state.selected.filter(function (n) { return n !== it.name; });
        }
      } else {
        // 兼容旧黑名单：勾选=移出 disabled；取消=加入 disabled。
        if (this.checked) delete state.disabled[it.name];
        else state.disabled[it.name] = true;
      }
    });
    row.appendChild(cb);
    var txt = el('div', 'cap-item-txt');
    var html = '';
    html += '<div class="cap-item-head">';
    html += '<span class="cap-item-name">' + escHtml(it.label || it.name) + '</span>';
    if (it.group) {
      var gLabel = GROUP_LABELS[it.group] || it.group;
      html += '<span class="cap-badge cap-badge-' + escHtml(it.group) + '">' + escHtml(gLabel) + '</span>';
    }
    if (it.ro) html += '<span class="cap-badge cap-badge-ro">只读</span>';
    html += '</div>';
    if (it.desc) html += '<span class="cap-item-desc">' + escHtml(it.desc) + '</span>';
    txt.innerHTML = html;
    row.appendChild(txt);
    return row;
  }

  function renderCapList(containerId, key, items, state) {
    var c = $('#' + containerId);
    if (!c) return;
    // 「可用工具」面板走按 group 折叠模式（数据驱动的 dataset.toolsList）
    if (key === 'tools' && c.dataset && c.dataset.toolsList === '1') {
      renderToolsGrouped(containerId, items, state);
      return;
    }
    c.classList.toggle('cap-off', !state.enabled);
    c.innerHTML = '';
    if (!items.length) {
      c.innerHTML = '<div class="cap-empty">暂无可选项（服务未提供清单）</div>';
      return;
    }
    items.forEach(function (it) { c.appendChild(buildCapItem(it, state, key)); });
  }

  /** 同步"全部展开/收缩"按钮文案：当且仅当所有分组都已展开时显示"全部收缩"，否则"全部展开"。 */
  function syncExpandAllBtn(c) {
    if (!c) return;
    var bar = c.previousElementSibling;
    var btn = bar && bar.querySelector ? bar.querySelector('.cap-tools-expand-all') : null;
    if (!btn) return;
    var bodies = c.querySelectorAll('.cap-group-body');
    var collapsedCount = c.querySelectorAll('.cap-group-body-collapsed').length;
    var allExpanded = bodies.length > 0 && collapsedCount === 0;
    btn.textContent = allExpanded ? '全部收缩' : '全部展开';
  }

  /** 渲染"工具"面板：按 group 折叠 + 顶部搜索 + 全部展开按钮。
   *  折叠态由 c._expandedGroups（group 名集合）记忆，跨搜索重渲染保留，避免"一打字就折叠"的错乱。 */
  function renderToolsGrouped(containerId, items, state) {
    var c = $('#' + containerId);
    if (!c) return;
    if (!c._expandedGroups) c._expandedGroups = new Set();
    c.classList.toggle('cap-off', !state.enabled);
    c.innerHTML = '';

    // 把数据驱动的 dataset 写到容器自身（位置独立于 list 内部，避免搜索框被擦）
    // 阅读 search 值：从兄弟 bar 元素读（同一 modal 内）
    var bar = c.previousElementSibling;
    var searchInput = bar && bar.classList.contains('cap-tools-bar') ? bar.querySelector('.cap-tools-search') : null;
    var q = searchInput ? (searchInput.value || '').trim().toLowerCase() : '';

    // 过滤 & 分组
    var filtered = items.filter(function (it) {
      if (!q) return true;
      var gLabel = GROUP_LABELS[it.group] || (it.group || '');
      var blob = ((it.label || it.name) + ' ' + (it.name || '') + ' ' + (it.desc || '') + ' ' + gLabel).toLowerCase();
      return blob.indexOf(q) !== -1;
    });
    if (!filtered.length) {
      c.innerHTML = '<div class="cap-empty">没有匹配的工具</div>';
      syncExpandAllBtn(c);
      return;
    }

    // 按 group 顺序聚合（保持 first-seen 顺序）
    var groups = {};
    var order = [];
    filtered.forEach(function (it) {
      var g = it.group || 'misc';
      if (!groups[g]) { groups[g] = []; order.push(g); }
      groups[g].push(it);
    });

    order.forEach(function (g) {
      var gItems = groups[g];
      var isChecked = function (it) {
        return state.enabled && (Array.isArray(state.selected)
          ? state.selected.indexOf(it.name) !== -1
          : !state.disabled[it.name]);
      };
      var enabledCount = gItems.filter(isChecked).length;
      var groupRow = el('div', 'cap-group');
      groupRow.setAttribute('data-g', g);
      var header = el('div', 'cap-group-head');
      if (!state.enabled) header.classList.add('cap-group-off');
      var expanded = c._expandedGroups.has(g);
      var arrow = el('span', 'cap-group-arrow');
      arrow.innerHTML = CARET_SVG;
      arrow.style.transform = expanded ? 'rotate(90deg)' : '';
      header.appendChild(arrow);
      var gLabel = GROUP_LABELS[g] || g;
      header.appendChild(el('span', 'cap-group-name', gLabel));
      header.appendChild(el('span', 'cap-group-count', String(gItems.length)));
      var on = el('span', 'cap-group-on', '✓' + enabledCount);
      header.appendChild(on);
      groupRow.appendChild(header);
      var body = el('div', 'cap-group-body' + (expanded ? '' : ' cap-group-body-collapsed'));
      gItems.forEach(function (it) { body.appendChild(buildCapItem(it, state, 'tools')); });
      header.addEventListener('click', function () {
        var collapsed = body.classList.contains('cap-group-body-collapsed');
        if (collapsed) { body.classList.remove('cap-group-body-collapsed'); c._expandedGroups.add(g); arrow.style.transform = 'rotate(90deg)'; }
        else { body.classList.add('cap-group-body-collapsed'); c._expandedGroups.delete(g); arrow.style.transform = ''; }
        syncExpandAllBtn(c);
      });
      groupRow.appendChild(body);
      // 徽章必须跟着勾选走：enabledCount 是渲染那一刻的快照，而复选框的 change 只改内存里的
      // state.selected（见 buildCapItem），于是取消两项后底部「已勾 N 个」实时变了、组头还停在
      // 旧数字。从 DOM 现数而不是重算 state：白名单/旧黑名单两种模式都不用在这里分支。
      groupRow.addEventListener('change', function () {
        var n = 0;
        body.querySelectorAll('input[type=checkbox]').forEach(function (cb) { if (cb.checked) n++; });
        on.textContent = '✓' + n;
      });
      c.appendChild(groupRow);
    });

    syncExpandAllBtn(c);
    // 绑定 bar（搜索框 + 全部展开/折叠按钮）。bind 一次即可（重复调用可重绑，避免内存泄漏）。
    bindToolsBar(c, bar);
  }

  /** 绑定"可用工具"bar（搜索框 + 全部展开）。bar 是 list 容器的紧邻前一兄弟元素。 */
  function bindToolsBar(c, bar) {
    if (!bar || !bar.classList.contains('cap-tools-bar') || bar.__bind) return;
    bar.__bind = true;
    var searchInput = bar.querySelector('.cap-tools-search');
    var expandAllBtn = bar.querySelector('.cap-tools-expand-all');
    // 搜索框：input 即时过滤（debounce 在浏览器 16ms 内足够，避免 focus 抖动）
    if (searchInput) {
      searchInput.addEventListener('input', function () {
        // 取当前 state 并重渲染列表（bar 自身不变，保焦点）
        var st = _resolveStateForToolsList(c);
        if (!st) return;
        renderToolsGrouped(c.id, S.catTools || [], st);
        // restore focus + caret
        var ni = bar.querySelector('.cap-tools-search');
        if (ni) { ni.focus(); var v = ni.value; ni.setSelectionRange(v.length, v.length); }
      });
    }
    if (expandAllBtn) {
      expandAllBtn.addEventListener('click', function () {
        var bodies = c.querySelectorAll('.cap-group-body');
        var anyCollapsed = bodies.length > 0 && c.querySelectorAll('.cap-group-body-collapsed').length > 0;
        // 语义：还有折叠的 → 展开全部；已全部展开 → 收缩全部。按钮文字随动作切换，绝不反转。
        var expand = anyCollapsed;
        expandAllBtn.textContent = expand ? '全部收缩' : '全部展开';
        c.querySelectorAll('.cap-group-body').forEach(function (b) {
          if (expand) b.classList.remove('cap-group-body-collapsed');
          else b.classList.add('cap-group-body-collapsed');
        });
        c.querySelectorAll('.cap-group-arrow').forEach(function (a) {
          a.style.transform = expand ? 'rotate(90deg)' : '';
        });
        // 同步容器记忆集合
        if (c._expandedGroups) {
          c._expandedGroups = new Set();
          if (expand) c.querySelectorAll('.cap-group').forEach(function (grp) { c._expandedGroups.add(grp.getAttribute('data-g')); });
        }
      });
    }
  }

  /** 从容器反推当前编辑态（4 处 panels 共用渲染函数）。 */
  function _resolveStateForToolsList(c) {
    if (!c) return null;
    var id = c.id || '';
    if (id === 'toolsList' && S_capEdit) return S_capEdit.tools;
    if (id === 'gToolsList' && S_globalCapEdit) return S_globalCapEdit.tools;
    if (id === 'rvmToolsList' && _rvCapEdit) return _rvCapEdit.tools;
    if (id === 'rvToolsList' && _rvCapEdit) return _rvCapEdit.tools;
    if (id === 'rpToolsList' && S_rpCapEdit) return S_rpCapEdit.tools;
    return null;
  }

  /** 主开关变化：更新编辑态并刷新列表（保留逐项禁用集合）。 */
  function setCapMaster(key, on) {
    if (!S_capEdit) return;
    S_capEdit[key].enabled = on;
    var catalog = (key === 'tools') ? (S.catTools || []) : (key === 'skills') ? (S.catSkills || []) : (S.catMcp || []);
    renderCapList(key + 'List', key, catalog, S_capEdit[key]);
  }

  /** 把编辑态序列化为保存用的结构。 */
  // 把编辑态转换为可下发的白名单能力配置 { enabled, selected:[勾选的工具名] }。
  // selected 为「仅这些工具被注册」的显式清单——运行期只按 selected 构建注册数据。
  //   - state.selected 存在（白名单路径）：直接采用。
  //   - state.selected 为 null（旧黑名单路径）：由「全部 - disabled 映射」反推勾选项。
  function capToSelectedCfg(state, items) {
    var sel = [];
    if (state && state.enabled) {
      if (Array.isArray(state.selected)) {
        sel = state.selected.slice();
      } else {
        (items || []).forEach(function (it) { if (!state.disabled[it.name]) sel.push(it.name); });
      }
    }
    return { enabled: !!(state && state.enabled), selected: sel };
  }

  /** 比较两个能力开关状态是否一致（enabled + selected 集合；兼容旧 disabled 映射）。 */

  /** 记忆文本覆盖判断：与全局默认一致则回落（返回空串继承全局），否则返回当前值。 */
  function overrideText(v, global) {
    var g = (global == null ? '' : String(global)).trim();
    var cur = (v == null ? '' : String(v)).trim();
    return cur === g ? '' : (v == null ? '' : String(v));
  }

  function boot(isReload) {
    ensureStatusStream(); // 全页生命周期的全局状态流：worker 圆点 + chatStatus 唯一真相源
    var tasks = [
      loadModel().catch(function (e) { toast('模型配置读取失败：' + e.message, 'err'); }),
      loadGlobalConfig().catch(function (e) { toast('全局配置读取失败：' + e.message, 'err'); }),
      loadRolePresets().catch(function () { /* 非关键 */ }),
      loadCapabilityCatalogs().catch(function () { /* 非关键 */ }),
      loadWorkers().catch(fail)
    ];
    return Promise.all(tasks).then(function () {
      setConn('online');
      if (isReload) toast('已刷新', 'ok');
    }).catch(function () { setConn('offline'); });
  }

  // 左侧工具栏宽度拖拽调整
  function bindLeftResizer() {
    var layout = document.querySelector('.layout');
    var resizer = $('#leftResizer');
    if (!layout || !resizer) return;
    var RAIL = 42;          // 左缘图标导航列宽
    var MIN = 160, MAX = 480;
    var dragging = false;

    // 恢复上次保存的宽度
    try {
      var saved = parseInt(localStorage.getItem('mowen_left_w'), 10);
      if (saved >= MIN && saved <= MAX) layout.style.setProperty('--left-w', saved + 'px');
    } catch (e) {}

    resizer.addEventListener('mousedown', function (e) {
      e.preventDefault();
      dragging = true;
      resizer.classList.add('dragging');
      document.body.style.cursor = 'col-resize';
      document.body.style.userSelect = 'none';
    });
    document.addEventListener('mousemove', function (e) {
      if (!dragging) return;
      var rect = layout.getBoundingClientRect();
      var x = e.clientX - rect.left - RAIL;
      if (x < MIN) x = MIN;
      if (x > MAX) x = MAX;
      layout.style.setProperty('--left-w', x + 'px');
    });
    document.addEventListener('mouseup', function () {
      if (!dragging) return;
      dragging = false;
      resizer.classList.remove('dragging');
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      try { localStorage.setItem('mowen_left_w', layout.style.getPropertyValue('--left-w')); } catch (e) {}
    });
  }

  function bindRightResizer() {
    var main = document.querySelector('.chat-main');
    var resizer = $('#rightResizer');
    var dock = $('#colRight');
    if (!main || !resizer || !dock) return;
    var MIN = 220, MAX = 560;
    var dragging = false;

    // 恢复上次保存的宽度（首屏前已由 head 内联脚本预置，这里仅兜底）
    try {
      var saved = parseInt(localStorage.getItem('mowen_right_w'), 10);
      if (saved >= MIN && saved <= MAX) document.documentElement.style.setProperty('--right-w', saved + 'px');
    } catch (e) {}

    resizer.addEventListener('mousedown', function (e) {
      e.preventDefault();
      dragging = true;
      resizer.classList.add('dragging');
      document.body.style.cursor = 'col-resize';
      document.body.style.userSelect = 'none';
    });
    document.addEventListener('mousemove', function (e) {
      if (!dragging) return;
      var rect = main.getBoundingClientRect();
      // 鼠标到 chat-main 右缘的距离即 dock 目标宽度（右移鼠标 → dock 变窄）
      var w = rect.right - e.clientX;
      if (w < MIN) w = MIN;
      if (w > MAX) w = MAX;
      document.documentElement.style.setProperty('--right-w', w + 'px');
    });
    document.addEventListener('mouseup', function () {
      if (!dragging) return;
      dragging = false;
      resizer.classList.remove('dragging');
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      try {
        var cur = parseInt(getComputedStyle(dock).width, 10);
        localStorage.setItem('mowen_right_w', cur);
      } catch (e) {}
    });
  }

  // ============================================================ 评审员委员会（无工作室化）
  // 评审委员会直接挂在员工上：评审员即一切，不再有「工作室」概念（需求第十一节）。
  // 所有请求走 /api/ai/workers/:workerId/... 端点。
  var API_WORKER = '/api/ai/workers';
  var _committeeWorkerId = null;     // 当前选中员工 id（用于拼接 /api/ai/workers/:workerId 端点）

  // ---------------------------------------------------------- 委员会面板
  // 无工作室化：委员会面板随「当前选中员工」常驻显示，没有独立的工作室视图。
  // 端点统一为 /api/ai/workers/:workerId/committee。
  function loadCommittee() {
    var viewEl = $('#committeeView');
    var wid = S.worker && S.worker.id;
    if (!wid) {
      if (viewEl) viewEl.innerHTML = '<div class="empty small">请先在左侧选择一个员工</div>';
      return Promise.resolve();
    }
    _committeeWorkerId = wid;
    var url = API_WORKER + '/' + encodeURIComponent(wid) + '/committee';
    return api('GET', url).then(function (view) {
      renderCommittee(view || {});
      return view;
    }).catch(function (e) {
      // 接口失败仍保持面板可见（显示空态引导），不阻断用户操作。
      renderCommittee({ studio: { executorWorkerId: wid, reviewerCount: 0 } });
      throw e;
    });
  }

