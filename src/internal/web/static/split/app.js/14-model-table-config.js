  /** 新建/编辑表单是一张独立的弹式窗体（叠在值表之上），开合只有这一个出口。
   *  窗体收掉就是回到列表，所以旧那枚「← 返回列表」没有读者了；值表本体也不再带底部操作条。 */
  function mtFormOpen(on) {
    $('#modalModelForm').hidden = !on;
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
        // showIf 联动要靠这个句柄找到整行（见函数末尾那段显隐），别改名也别省。
        fg.setAttribute('data-cfg-field', f.name);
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
          // 档位文案唯一出处 = 后端 schema 的 optionLabels（config/aimgmt_fields.go）。
          // 这里不再自备对照表：旧表只覆盖 defaultMode 一族，其余五族（含 OCR 引擎四档）全落到 token 本身。
          var labels = f.optionLabels || {};
          (f.options || []).forEach(function (o) {
            var op = document.createElement('option');
            op.value = o;
            op.textContent = labels[o] || o;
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
        } else if (f.type === 'modelConfig') {
          // 远程 OCR 用哪一行模型配置：值是那行的 id，显示「名称 · provider/model」。
          // 刻意不让用户手抄 mc-xxxx 那种 id；baseUrl / apiKey 一概不在这里出现——
          // 密钥只住在 model_configs 那一行，全局配置的 values 里没有它（见安全红线脱敏纪律）。
          input = el('select', 'worker-select'); input.id = cfgInputId(f.name);
          var none = document.createElement('option');
          none.value = ''; none.textContent = '（未选择）';
          input.appendChild(none);
          (opts.models || []).forEach(function (r) {
            var op = document.createElement('option');
            op.value = r.id;
            op.textContent = (r.name || r.label || r.model || r.id) + ' · ' + (r.provider || 'openai') + '/' + (r.model || '');
            if (String(val) === String(r.id)) op.selected = true;
            input.appendChild(op);
          });
        } else if (f.type === 'text') {
          // 多行长文本（如远程 OCR 的任务提示词：本体是一条带 JSON 形状的长句，
          // 单行输入框读不了也改不了）。整格跨两列，见 .cfg-wide。
          input = el('textarea'); input.id = cfgInputId(f.name); input.rows = 4;
          input.value = val == null ? '' : String(val);
          fg.classList.add('cfg-wide');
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
    applyCfgVisibility(container, filtered);
  }

  /** 依赖显隐：schema 里带 showIf 的字段，只在「控制字段」当前取值落在 equals 里时露出。
   *  形状：{ showIf: { field: 'ocrEngine', equals: ['model'] } } —— 与后端 fieldVisibility 那一张表同源。
   *
   *  只切 class、绝不删节点：collectConfigFields 是按 getElementById 取值的，
   *  删掉节点会让「切回 local 再保存」把远程那两格抹成空值落进 config.properties。 */
  function applyCfgVisibility(container, rendered) {
    var deps = rendered.filter(function (f) { return f.showIf && f.showIf.field; });
    if (!deps.length) return;
    var byCtrl = {};
    deps.forEach(function (f) { (byCtrl[f.showIf.field] = byCtrl[f.showIf.field] || []).push(f); });
    Object.keys(byCtrl).forEach(function (ctrlName) {
      var ctrl = document.getElementById(cfgInputId(ctrlName));
      // 控制字段没和这几格渲染在同一片容器（全局配置各面板是分开渲染的）：保守地全显，不收。
      if (!ctrl) return;
      var rows = byCtrl[ctrlName].map(function (f) {
        return { equals: f.showIf.equals || [], node: container.querySelector('[data-cfg-field="' + f.name + '"]') };
      }).filter(function (r) { return r.node; });
      var apply = function () {
        var v = String(ctrl.value);
        rows.forEach(function (r) { r.node.classList.toggle('cfg-hidden', r.equals.indexOf(v) < 0); });
      };
      ctrl.addEventListener('change', apply);
      apply();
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
      if (f.type === 'select' || f.type === 'enum' || f.type === 'modelConfig') val = inp.value;
      else if (f.type === 'bool') val = inp.checked;
      else if (f.type === 'string' || f.type === 'text') val = (inp.value || '').trim();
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

  // 开发环境·工具链路径的 5 行控件（渲染/回填/收集）住在 14b 分片；这里只做 schema 过滤与保存接线。

  /** 检测本机开发环境：POST /api/ai/config/devenv-detect（纯读，后端不落库），
   *  把探测到的工具链路径合并进「工具链路径」多行文本控件、整段「开发环境说明」填进说明框；
   *  点「保存」才真正生效。只覆盖探测到的路径：没找到的工具链不动用户已填的值（空覆盖会把手工填的路径擦掉）。 */
  function detectDevEnv() {
    var btn = $('#devEnvDetect');
    if (btn) { btn.disabled = true; btn.textContent = '检测中…'; }
    api('POST', '/api/ai/config/devenv-detect').then(function (d) {
      // 以 5 行现值作基座，探测到的 key 覆盖，再整体回填（没找到的不动已填的值）。
      var cur = collectDevEnvPaths();
      ['mavenPath', 'goPath', 'pythonPath', 'javaPath', 'nodePath'].forEach(function (k) {
        if (d[k]) cur[k] = d[k];
      });
      fillDevEnvRows(cur);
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
    Promise.all([loadGlobalConfig(), loadModel(), loadOcrModelRows()]).then(function (res) {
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
      // 5 个路径 key 由 #devEnvPaths 的五行控件渲染（14b），这里 schema 只留 envDesc。
      renderConfigFields($('#cfgFieldsDevEnv'), {
        schema: d.schema.filter(function (f) { return !DEVENV_PATH_KEY_SET[f.name]; }),
        values: d.values, mode: 'global', filterGroup: '开发环境'
      });
      var devEnvHost = $('#devEnvPaths');
      if (devEnvHost) fillDevEnvRows(d.values || {});
      // 图像与 OCR：档位 + 远程那一行的模型配置（下拉选项来自 res[2]）+ 任务提示词。
      // 三格同属 schema 的「图像与 OCR」分组；后两格由 showIf 只在 ocrEngine=model 时露出。
      renderConfigFields($('#cfgFieldsOcr'), {
        schema: d.schema, values: d.values, mode: 'global',
        filterGroup: '图像与 OCR', models: res[2] || []
      });
      // 引擎档位与远程提示词都在这一页配，测 image_ocr 不必再绕回 worker 弹窗：
      // 「工具测试…」贴在「OCR 引擎」标签那一行（开的是同一张 #capabilityTestModal）。
      // 必须在 renderConfigFields 之后调：那一行是渲染出来的，早于它就找不到挂点。
      injectOcrToolTestEntry();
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
      workTabOpen('cfg');
    }).catch(fail);
  }

  /** 「图像与 OCR」面板里那枚「工具测试…」入口：开的是 worker 弹窗那张能力自检全屏窗
   *  （#capabilityTestModal，开合与内容全在 12/13 分片）。这一页没有 worker 上下文，
   *  测试按全局工作区执行（openCapabilityTestModal 里 workerId 为空的那一支）。
   *
   *  形式：贴在「OCR 引擎」标签同一行的右侧（用户的定形），不另起一行——
   *  这一页的表单是两列网格，另起一行会把它后面那格挤下去。
   *  行锚点用 data-cfg-field 而不是位置：字段与文案都是 schema 下发的，按位置取早晚会取错行。 */
  function injectOcrToolTestEntry() {
    var row = document.querySelector('#cfgFieldsOcr [data-cfg-field="ocrEngine"]');
    if (!row || row.querySelector('#ocrToolTestBtn')) return;
    var label = null;
    for (var i = 0; i < row.children.length; i++) {
      if (row.children[i].tagName === 'LABEL') { label = row.children[i]; break; }
    }
    if (!label) return;
    // 包一层 flex 行而不是把钮塞进 <label>：label 的 for= 会把点它的那一下转给下拉框。
    var head = el('div', 'cfg-label-row');
    row.insertBefore(head, label);
    head.appendChild(label);
    var btn = el('button', 'btn tiny', '工具测试…');
    btn.type = 'button';
    btn.id = 'ocrToolTestBtn';
    btn.title = '实测工具 / 技能 / MCP 是否正常运行（全局配置下按全局工作区执行）';
    btn.addEventListener('click', openCapabilityTestModal);
    head.appendChild(btn);
  }

  /** 「图像与 OCR」远程档的下拉数据源：model_configs 表的全部预设行（含 name/provider/model）。
   *  失败回空数组——下拉只剩「（未选择）」，用户看得见没加载出来，比整弹窗打不开好。 */
  function loadOcrModelRows() {
    return api('GET', '/api/ai/config/models').then(function (list) { return list || []; })
      .catch(function () { return []; });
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
    // 工具链路径：5 行结构化输入，空串照收（留空＝这台机器不配该工具链）
    var devEnv = collectDevEnvPaths();
    var bodyS = collectConfigFields($('#cfgFieldsSchedule'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyC = collectConfigFields($('#cfgFieldsChatmode'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyX = collectConfigFields($('#cfgFieldsContext'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyG = collectConfigFields($('#cfgFieldsGuard'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyD = collectConfigFields($('#cfgFieldsDevEnv'), { schema: CONFIG_SCHEMA, mode: 'global' });
    // 图像与 OCR 那三格：被 showIf 藏起来的远程两格仍在 DOM 里，照旧收得到值（藏 ≠ 清空）。
    var bodyO = collectConfigFields($('#cfgFieldsOcr'), { schema: CONFIG_SCHEMA, mode: 'global' });
    Object.assign(bodyD, devEnv);
    var body = Object.assign({}, bodyS, bodyC, bodyX, bodyG, bodyD, bodyO);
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
      // 保存即收工：关的是「全局默认配置」那枚标签（不是把面板藏了、栏上还留着它）。
      workTabClose('cfg');
      return Promise.all([loadGlobalConfig(), loadModel()]);
    }).catch(fail);
  }

  /** 新建/编辑 worker 弹窗里的「运行参数」面板：全局默认基座 + 该 worker 局部覆盖。 */
  function renderWorkerConfig(w) {
    var ov = (w && w.config) ? (typeof w.config === 'string' ? safeJson(w.config) : w.config) : {};
    var merged = Object.assign({}, CONFIG_VALUES, ov);
    // modalWorker 运行参数：4 个子分类（无基本信息 tab）。
    // 「微信自动回复」组不再在此渲染（2026-10-13 迁往定时任务面板，收归全局配置）。
    renderConfigFields($('#workerCfgFieldsSchedule'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '调度与连接' });
    renderConfigFields($('#workerCfgFieldsChatmode'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '对话模式' });
    renderConfigFields($('#workerCfgFieldsContext'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '上下文与工具' });
    renderConfigFields($('#workerCfgFieldsGuard'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '护栏与安全' });
  }

  /** 一键继承全局：把本 worker 的全部运行参数输入框回落到全局默认值，能力覆盖回落全局默认。
   * 仅影响前端编辑态，保存后 worker.config 才会真正只携带差异项（collectConfigFields 仅回写差异）。 */
  function resetWorkerToGlobal() {
    ['workerCfgFieldsSchedule', 'workerCfgFieldsChatmode', 'workerCfgFieldsContext', 'workerCfgFieldsGuard'].forEach(function (id) {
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
  var GROUP_LABELS = { core: '核心', file: '文件', search: '搜索', shell: '命令行', plan: '计划', context: '上下文', worker: '管理', browser: 'browser', studio: 'studio', skill: '技能', mcp: 'MCP', media_video: '视频', media_image: '图片', media_doc: '文档', doc_proc: '文档读写', word_proc: 'Word 排版', ps: 'PS 设计', nuphus_browser: '浏览器', nuphus_desktop: '桌面', yolo: '目标检测与训练' };

  /** 构造一条 cap-item 行（label + checkbox + 名称 + group badge + 只读 + 描述）。
   *  opts.noGroupBadge：树形面板里工具行不再挂分组徽章 —— 组名已经在父级组头上，
   *  同一行再印一次只是噪音（且树里第二级的显示名可能与 GROUP_LABELS 不同族）。
   *  opts.treeLeaf：这一行是「大类 → 分组 → 工具」树的第三级。树里的行是扁的（2026-10-30 对齐 dock
   *  文件树）：按层数给 padding-left、行首补一枚三角空位、名字前一枚通用工具图标 —— 与上面两级
   *  的图标在同一条竖线上。技能 / MCP 那些平铺列表不传它，形状照旧。 */
  function buildCapItem(it, state, key, opts) {
    var row = el('label', 'cap-item');
    var treeLeaf = !!(opts && opts.treeLeaf);
    if (treeLeaf) {
      row.classList.add('cap-leaf');
      row.style.paddingLeft = (MOWEN_TREE_ROW_PAD + MOWEN_TREE_INDENT * 2) + 'px';
      // 与父级那枚三角同宽的空位（01c 唯一出处）：少了它叶子图标就比上级左移一格。
      row.appendChild(el('span', 'ftw ftw-leaf'));
    }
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
    if (treeLeaf) html += mowenToolLeafIcon();
    html += '<span class="cap-item-name">' + escHtml(it.label || it.name) + '</span>';
    if (it.group && !(opts && opts.noGroupBadge)) {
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
    // 「可用工具」面板走大类 → 分组 → 工具的多级树（见 14c-cap-tool-tree.js）
    if (key === 'tools' && c.dataset && c.dataset.toolsList === '1') {
      renderToolsTree(containerId, items, state);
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

  // 员工域端点根：画布（agentloop.js）经 window.API_WORKER 也用它拼 /agentloop、/knowledge 等路径。
  var API_WORKER = '/api/ai/workers';
