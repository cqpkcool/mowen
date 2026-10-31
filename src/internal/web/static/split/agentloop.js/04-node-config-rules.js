  function alSafeObj(v) {
    if (!v) return {};
    if (typeof v === 'object' && !Array.isArray(v)) return v;
    try { var o = JSON.parse(v); return (o && typeof o === 'object' && !Array.isArray(o)) ? o : {}; } catch (e) { return {}; }
  }
  // 节点弹窗的「分类导航 + 右栏面板」骨架（2026-10-21 用户裁定「编辑节点弹窗改成全局默认
  // 配置那种样式」）：顶部横页签换成左栏分类，结构与 #modalBasicInfo 同族 ——
  // nav.wm-cats（配置分类） + .col-resizer（可拖宽） + .wm-form（右栏各 .wm-pane）。
  // 类名整套复用 worker 编辑器那一份（wm-two-col/wm-config 的几何在 style.css/04），
  // 不新造第二套皮；节点弹窗自己的几何（盒宽/盒高/分类隐藏项）在 style.css/06。
  function alNodeCatsHTML(tabs) {
    var cats = '<nav class="wm-cats"><div class="wm-cats-title">配置分类</div><div class="wm-cat-list">';
    var panes = '<div class="wm-form">';
    tabs.forEach(function (tab) {
      var active = tab.active ? ' active' : '';
      cats += '<div class="wm-cat-item' + active + '" data-cat="' + tab.id + '">' + esc(tab.label) + '</div>';
      panes += '<div class="wm-pane' + active + '" data-panel="' + tab.id + '"><div class="wm-pane-header">' + esc(tab.label) + '</div>' + tab.html + '</div>';
    });
    // 三个 </div> 分别关掉 wm-cat-list / wm-cats / wm-form。
    // 少关最外层那一个会让浏览器把弹窗的 .modal-foot 解析成 .modal-body 的子节点：
    // foot 从此不参与 .modal-box 的三行 flex，而是排在整列内容尾部被 overflow:hidden 裁掉
    // ——内容高的分类（模型节点「配置」的压缩段、e2e 的工具清单、规则多的分支）上「保存」按钮直接看不见。
    // col-resizer 自带闭合，不占这三个名额。静态围栏在 static_contract_test.go（同名函数）。
    return cats + '</div></nav>' + '<div class="col-resizer" data-al-rail title="拖动调整分类栏宽度"></div>' + panes + '</div>';
  }
  function alBindNodeCats(m) {
    m.body.querySelectorAll('.wm-cat-item').forEach(function (c) {
      c.addEventListener('click', function () {
        var id = c.getAttribute('data-cat');
        m.body.querySelectorAll('.wm-cat-item').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-cat') === id); });
        m.body.querySelectorAll('.wm-pane').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-panel') === id); });
      });
    });
  }
  // 分类栏宽度拖动条：与「全局默认配置」那一根同族（app.js 的 bindWmRailResizer 按 modalId 绑，
  // 管不到动态建的节点弹窗），这里按元素绑。只写该弹窗 .modal-body 上的 --wm-rail-w 一个变量
  // ——栏宽与 grid 那一列都读它，不养第二份宽度账。松手即解绑。
  function alBindRailResizer(m) {
    var bar = m.body.querySelector('.col-resizer[data-al-rail]');
    if (!bar) return;
    // 下限 120：2026-10-24 用户把这一栏的缺省宽从 256 收到 160（style.css/06b 那条 --wm-rail-w），
    // 下限要是还钉在旧缺省上，「调小」就变成拖到 160 就再也拖不动——新缺省成了地板。
    // 上限照旧 520（再宽就吃掉右栏表单，那一栏本来就该窄）。
    var MIN = 120, MAX = 520;
    bar.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var left = m.body.getBoundingClientRect().left;
      function move(ev) {
        var w = Math.round(ev.clientX - left);
        if (w < MIN) w = MIN;
        else if (w > MAX) w = MAX;
        m.body.style.setProperty('--wm-rail-w', w + 'px');
      }
      function up() {
        bar.classList.remove('dragging');
        window.removeEventListener('mousemove', move);
        window.removeEventListener('mouseup', up);
      }
      bar.classList.add('dragging');
      window.addEventListener('mousemove', move);
      window.addEventListener('mouseup', up);
    });
  }

  // 友好表单辅助：长文本用 textarea、数字用 number（保留 spinner）、枚举用 select。
  function alTextareaField(id, label, val, rows, placeholder) {
    var ph = placeholder ? ' placeholder="' + esc(placeholder) + '"' : '';
    return '<div class="form-group"><label>' + esc(label) + '</label><textarea id="' + id + '" class="input" rows="' + (rows || 3) + '"' + ph + '>' + esc(val || '') + '</textarea></div>';
  }
  function alNumberField(id, label, val, min, step, placeholder) {
    var attrs = ' type="number" class="input al-input-number"';
    if (min !== undefined && min !== null) attrs += ' min="' + min + '"';
    if (step !== undefined && step !== null) attrs += ' step="' + step + '"';
    if (placeholder) attrs += ' placeholder="' + esc(placeholder) + '"';
    var inputHtml = '<input id="' + id + '"' + attrs + ' value="' + esc(val !== undefined && val !== null ? val : '') + '">';
    var btnsHtml = '<div class="al-number-btns">' +
      '<button type="button" class="al-number-btn al-number-up" data-target="' + id + '" data-dir="1" tabindex="-1"><svg class="trace-caret" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" style="transform:rotate(-90deg)"><path d="M9 18l6-6-6-6"/></svg></button>' +
      '<button type="button" class="al-number-btn al-number-down" data-target="' + id + '" data-dir="-1" tabindex="-1"><svg class="trace-caret" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" style="transform:rotate(90deg)"><path d="M9 18l6-6-6-6"/></svg></button>' +
      '</div>';
    return '<div class="form-group"><label>' + esc(label) + '</label><div class="al-number-wrap">' + inputHtml + btnsHtml + '</div></div>';
  }
  function alSelectField(id, label, options, current, placeholder) {
    var html = '<div class="form-group"><label>' + esc(label) + '</label><select id="' + id + '" class="input">';
    // 选项表里已经含 value '' 的那一项时不再加占位项：两个同值 option 让「不指定」在下拉里出现两次。
    // 判据按整类给：占位项只在「选项表自己不提供空值」时才有存在意义。
    var hasBlank = options.some(function (o) { return (typeof o === 'string' ? o : (o.value || '')) === ''; });
    if (placeholder !== undefined && !hasBlank) html += '<option value="">' + esc(placeholder || '（不指定）') + '</option>';
    options.forEach(function (o) {
      var value = typeof o === 'string' ? o : (o.value || '');
      var text = typeof o === 'string' ? o : (o.label || value);
      html += '<option value="' + esc(value) + '"' + (value === (current || '') ? ' selected' : '') + '>' + esc(text) + '</option>';
    });
    return html + '</select></div>';
  }
  // 为 alNumberField 右侧自定义 ▲/▼ 按钮绑定步进事件。
  function alBindNumberSteppers(m) {
    if (!m.body) return;
    m.body.addEventListener('click', function (e) {
      var btn = e.target.closest('.al-number-btn'); if (!btn) return;
      e.preventDefault();
      var targetId = btn.getAttribute('data-target'); if (!targetId) return;
      var input = m.body.querySelector('#' + targetId); if (!input) return;
      var dir = parseInt(btn.getAttribute('data-dir') || '1', 10) || 1;
      var step = parseFloat(input.step || '1') || 1;
      var min = input.min !== '' ? parseFloat(input.min) : NaN;
      var max = input.max !== '' ? parseFloat(input.max) : NaN;
      var val = input.value === '' ? NaN : parseFloat(input.value);
      if (isNaN(val)) val = isNaN(min) ? 0 : min;
      var next = Math.round((val + dir * step) * 1e6) / 1e6;
      if (!isNaN(min) && next < min) next = min;
      if (!isNaN(max) && next > max) next = max;
      input.value = next;
      input.dispatchEvent(new Event('input', { bubbles: true }));
      input.dispatchEvent(new Event('change', { bubbles: true }));
    });
  }

  var AL_WORK_MODE_OPTIONS = ['assistant', 'ask', 'plan'];

  // 运行参数结构化表单：用工具清单复选框 UI 配置，勾选语义与 worker 能力面板一致（勾选=启用/继承 worker，取消勾选=节点禁用）。
  // prefix 区分不同 Tab（param/skill/mcp），scope 决定工具分组过滤：
  //   null    -> 除「技能」「MCP」外的全部分组（工具 Tab）
  //   'skill' -> 仅技能分组
  //   'mcp'   -> 仅 MCP 分组
  function alWorkConfigFields(prefix, scope) {
    var searchLabel = prefix === 'skill' ? '搜索技能' : prefix === 'mcp' ? '搜索 MCP 工具' : '搜索工具';
    var hint;
    if (prefix === 'skill') hint = '勾选=启用该技能（继承 worker）；取消勾选=在当前节点禁用该技能。';
    else if (prefix === 'mcp') hint = '勾选=启用该 MCP 工具（继承 worker）；取消勾选=在当前节点禁用该 MCP 工具。';
    else hint = '勾选=启用该工具（继承 worker）；取消勾选=在当前节点禁用该工具。';
    return '<div class="form-group"><label>' + searchLabel + '</label><input type="text" id="alWorkToolsSearch_' + prefix + '" class="input" placeholder="输入名称 / 说明过滤…"></div>' +
      '<div class="al-hint">' + hint + '</div>' +
      '<div id="alWorkToolsList_' + prefix + '" class="al-tools-list"><div class="al-tools-loading">加载工具清单…</div></div>';
  }
  function alBindWorkConfig(m, obj, prefix, scope) {
    var cfgKey = scope === 'skill' ? 'skills' : scope === 'mcp' ? 'mcp' : 'tools';
    var sectionObj = ((obj || {})[cfgKey]) || {};
    var useSelected = Array.isArray(sectionObj.selected);
    var checkSet = {};
    if (useSelected) {
      (Array.isArray(sectionObj.selected) ? sectionObj.selected : []).forEach(function (n) { if (n) checkSet[n] = true; });
    } else {
      (Array.isArray(sectionObj.disabled) ? sectionObj.disabled : []).forEach(function (n) { if (n) checkSet[n] = true; });
    }
    var listEl = m.body.querySelector('#alWorkToolsList_' + prefix);
    var searchEl = m.body.querySelector('#alWorkToolsSearch_' + prefix);
    function render(tools) {
      if (!tools || !tools.length) { listEl.innerHTML = '<div class="al-tools-empty">暂无可配置工具</div>'; return; }
      // 按 scope 过滤分组。
      var scoped = tools.filter(function (t) {
        var g = t.group || '';
        if (scope === 'skill') return g === 'skill';
        if (scope === 'mcp') return g === 'mcp';
        return g !== 'skill' && g !== 'mcp';
      });
      if (!scoped.length) {
        listEl.innerHTML = '<div class="al-tools-empty">' + (scope === 'skill' ? '暂无可配置技能' : scope === 'mcp' ? '暂无可配置 MCP 工具' : '暂无可配置工具') + '</div>';
        m._workConfigRendered = true;
        return;
      }
      // 按 group 分组。
      var groups = {};
      scoped.forEach(function (t) {
        var g = t.group || '';
        if (!groups[g]) groups[g] = [];
        groups[g].push(t);
      });
      var html = '';
      Object.keys(groups).sort(function (a, b) { return alToolGroupOrder(a) - alToolGroupOrder(b); }).forEach(function (g) {
        var items = groups[g];
        var isChecked = function (name) { return useSelected ? !!checkSet[name] : !checkSet[name]; };
        var groupChecked = items.every(function (t) { return isChecked(t.name); });
        html += '<div class="al-tool-group" data-group="' + esc(g) + '" data-group-label="' + esc(alToolGroupLabel(g)) + '" data-collapsed="0" data-user-collapsed="0">' +
          '<div class="al-tool-group-title" title="点击折叠/展开该分类">' +
            '<span class="al-tool-group-toggle-icon">▾</span>' +
            '<span class="al-tool-group-dot"></span>' +
            '<span class="al-tool-group-name">' + esc(alToolGroupLabel(g)) + '</span>' +
            '<label class="al-tool-group-all"><input type="checkbox" class="al-tool-group-toggle"' + (groupChecked ? ' checked' : '') + '> 全选</label>' +
          '</div>' +
          '<div class="al-tool-items">';
        items.forEach(function (t) {
          var checked = isChecked(t.name);
          html += '<label class="al-tool-item" title="' + esc(t.description || '') + '">' +
            '<input type="checkbox" class="al-tool-checkbox-input" value="' + esc(t.name) + '"' + (checked ? ' checked' : '') + ' data-tool-name="' + esc(t.name) + '">' +
            '<div class="al-tool-info">' +
              '<div class="al-tool-name">' + esc(t.name) + '</div>' +
              '<div class="al-tool-desc">' + esc(alTrimToolDesc(t.description || '')) + '</div>' +
            '</div>' +
            '</label>';
        });
        html += '</div></div>';
      });
      listEl.innerHTML = html;
      // 绑定全选/全不选。
      listEl.querySelectorAll('.al-tool-group-toggle').forEach(function (toggle) {
        toggle.addEventListener('change', function () {
          var wrap = toggle.closest('.al-tool-group');
          wrap.querySelectorAll('.al-tool-checkbox-input').forEach(function (cb) { cb.checked = toggle.checked; });
        });
      });
      // 绑定单个选择时更新 group 全选状态。
      listEl.querySelectorAll('.al-tool-checkbox-input').forEach(function (cb) {
        cb.addEventListener('change', function () {
          var wrap = cb.closest('.al-tool-group');
          var all = wrap.querySelectorAll('.al-tool-checkbox-input');
          var checked = wrap.querySelectorAll('.al-tool-checkbox-input:checked');
          var groupToggle = wrap.querySelector('.al-tool-group-toggle');
          groupToggle.checked = all.length > 0 && all.length === checked.length;
        });
      });
      // 绑定分类折叠/展开：点击标题（除「全选」区域）切换，并记录用户折叠偏好。
      listEl.querySelectorAll('.al-tool-group-title').forEach(function (title) {
        title.addEventListener('click', function (e) {
          if (e.target.closest('.al-tool-group-all')) return;
          var wrap = title.closest('.al-tool-group');
          var collapsed = wrap.classList.toggle('collapsed');
          wrap.setAttribute('data-collapsed', collapsed ? '1' : '0');
          wrap.setAttribute('data-user-collapsed', collapsed ? '1' : '0');
          var icon = title.querySelector('.al-tool-group-toggle-icon');
          if (icon) icon.textContent = collapsed ? '▸' : '▾';
        });
      });
      m._workConfigRendered = true;
    }
    alLoadTools().then(render).catch(function (e) {
      listEl.innerHTML = '<div class="al-tools-empty">加载工具清单失败' + (e && e.message ? '：' + e.message : '') + '</div>';
    });
    // 搜索过滤。搜索时自动展开所有分组，确保命中项可见；清空时恢复用户折叠状态。
    if (searchEl) {
      searchEl.addEventListener('input', function () {
        var kw = (searchEl.value || '').trim().toLowerCase();
        if (kw) {
          listEl.querySelectorAll('.al-tool-group').forEach(function (gEl) {
            gEl.classList.remove('collapsed');
            gEl.setAttribute('data-collapsed', '0');
            var icon = gEl.querySelector('.al-tool-group-toggle-icon');
            if (icon) icon.textContent = '▾';
          });
        } else {
          listEl.querySelectorAll('.al-tool-group').forEach(function (gEl) {
            var userCollapsed = gEl.getAttribute('data-user-collapsed') === '1';
            if (userCollapsed) { gEl.classList.add('collapsed'); gEl.setAttribute('data-collapsed', '1'); }
            else { gEl.classList.remove('collapsed'); gEl.setAttribute('data-collapsed', '0'); }
            var icon = gEl.querySelector('.al-tool-group-toggle-icon');
            if (icon) icon.textContent = userCollapsed ? '▸' : '▾';
            gEl.querySelectorAll('.al-tool-item').forEach(function (el) { el.style.display = ''; });
          });
        }
        listEl.querySelectorAll('.al-tool-item').forEach(function (el) {
          var name = (el.querySelector('.al-tool-name').textContent || '').toLowerCase();
          var desc = (el.querySelector('.al-tool-desc').textContent || '').toLowerCase();
          var groupEl = el.closest('.al-tool-group');
          var group = (groupEl.getAttribute('data-group') || '').toLowerCase();
          var groupLabel = (groupEl.getAttribute('data-group-label') || '').toLowerCase();
          var visible = !kw || name.indexOf(kw) !== -1 || desc.indexOf(kw) !== -1 || group.indexOf(kw) !== -1 || groupLabel.indexOf(kw) !== -1;
          el.style.display = visible ? '' : 'none';
          // 过滤后若分组下没有可见项则隐藏整个分组。
          groupEl.style.display = Array.from(groupEl.querySelectorAll('.al-tool-item')).some(function (x) { return x.style.display !== 'none'; }) ? '' : 'none';
        });
      });
    }
  }
  function alReadWorkConfig(m) {
    // 基座：节点继承的 workConfig（已含 worker 的工具禁用与运行参数），保存时只覆盖被改动的部分。
    var rawObj = {};
    try { rawObj = JSON.parse(JSON.stringify(m._workConfigOriginal || {})); } catch (e) { rawObj = {}; }
    if (!rawObj || typeof rawObj !== 'object' || Array.isArray(rawObj)) rawObj = {};

    // 1) 友好表单（「参数」Tab）里被改动的运行参数覆盖基座（仅写差异，继承项不落地）。
    var friendly = alReadWorkConfigParams(m);
    Object.keys(friendly).forEach(function (k) { rawObj[k] = friendly[k]; });

    // 2) 工具/技能/MCP 三个 Tab：根据原配置语义写回。
    //    原配置使用 selected 白名单（如 E2E 节点）→ 写回 selected；否则写回 disabled。
    //    若工具清单尚未渲染完成，跳过工具覆盖，避免把继承的配置误清空。
    if (m._workConfigRendered) {
      ['param', 'skill', 'mcp'].forEach(function (p) {
        var key = p === 'param' ? 'tools' : p === 'skill' ? 'skills' : 'mcp';
        var sectionOriginal = ((m._workConfigOriginal || {})[key]) || {};
        var useSelected = Array.isArray(sectionOriginal.selected);
        var list = [];
        m.body.querySelectorAll('#alWorkToolsList_' + p + ' .al-tool-checkbox-input').forEach(function (cb) {
          var name = cb.getAttribute('data-tool-name') || cb.value;
          if (!name) return;
          if (useSelected) {
            if (cb.checked) list.push(name);
          } else {
            if (!cb.checked) list.push(name);
          }
        });
        rawObj[key] = rawObj[key] || {};
        if (useSelected) {
          if (list.length) rawObj[key].selected = list;
          else rawObj[key].selected = [];
          if (rawObj[key].disabled !== undefined) delete rawObj[key].disabled;
        } else {
          if (list.length) rawObj[key].disabled = list;
          else if (rawObj[key].disabled !== undefined) delete rawObj[key].disabled;
        }
        if (rawObj[key].enabled !== undefined) delete rawObj[key].enabled;
        if (!Object.keys(rawObj[key]).length) delete rawObj[key];
      });
    }

    if (!Object.keys(rawObj).length) return {};
    return rawObj;
  }

  function alReadWorkConfigParams(m) {
    if (!m._paramsRendered || !m._paramsSchema) return {};
    var out = {};
    var values = m._paramsValues || {};
    var workerConfig = m._paramsWorkerConfig || {};
    m._paramsSchema.forEach(function (f) {
      if (['tools', 'skills', 'mcp'].indexOf(f.name) !== -1) return;
      var el = m.body.querySelector('#alCfg_' + f.name);
      if (!el) return;
      var baseVal = (workerConfig[f.name] !== undefined) ? workerConfig[f.name] : values[f.name];
      if (baseVal === undefined || baseVal === null) baseVal = f.def;
      var v;
      if (f.type === 'bool') {
        v = el.checked;
      } else if (f.type === 'float') {
        v = parseFloat(el.value);
      } else if (f.type === 'int' || f.type === 'long') {
        v = parseInt(el.value, 10);
      } else {
        v = el.value;
      }
      if (v === '' || v === null || v === undefined) return;
      if (f.type !== 'bool' && isNaN(v)) return;
      if (v !== baseVal) out[f.name] = v;
    });
    return out;
  }

  // 分支条件结构化表单：default + 规则列表。nodeType 为 'intent' 时按「意图分流」口径渲染。
  function alNodeOptions(nodes, selected) {
    var html = '<option value="">（未选择）</option>';
    (nodes || []).forEach(function (nd) {
      html += '<option value="' + esc(nd.id) + '"' + (nd.id === selected ? ' selected' : '') + '>' + esc(alNodeLabel(nd.type) + ' · ' + (nd.taskDesc || nd.id)) + '</option>';
    });
    return html;
  }
  // 规则类型 → 值字段名 / 输入框占位文案（与后端 services/engine_branch.go branchRule 一一对应）。
  var AL_RULE_VAL_ATTR = { judge: 'verdict', score: 'min', output: 'contains', e2e: 'verdict', intent: 'is', toolcalls: 'when', steps: 'when', count: 'max' };
  var AL_RULE_PLACEHOLDER = { score: '最低分', output: '包含子串', intent: '意图标签，如 咨询 / 下单 / 修复', count: '阈值 N' };
  // 数值型规则值（读取时 parseInt/parseFloat）。
  var AL_RULE_NUM_ATTR = { score: 1, count: 1 };
  // 枚举型规则值 → 候选项：渲染成下拉框，避免手输错拼写导致规则永不命中。
  var AL_RULE_OPTIONS = {
    judge: ['pass', 'fail', 'skip'],
    e2e: ['pass', 'fail', 'skip'],
    toolcalls: ['any', 'none'],
    steps: ['pending', 'done']
  };
  var AL_RULE_OPTION_LABEL = {
    pass: '通过 pass', fail: '不通过 fail', skip: '不适用 skip',
    any: '有工具调用 any', none: '无工具调用 none',
    pending: '还有待办步骤 pending', done: '队列已跑完 done'
  };
  // count 规则的四个附加字段取值（of=数什么、op=比较符、verdict=只统计哪类判定）。
  var AL_RULE_COUNT_OF = { exec: '执行次数', attempts: '失败次数', streak: '连续通过', turns: '讨论轮次' };
  var AL_RULE_COUNT_OP = { lt: '<', le: '≤', gt: '>', ge: '≥', eq: '=' };
  var AL_RULE_TYPE_LABEL = {
    judge: '判定(judge)', score: '分数(score)', output: '输出包含(output)', toolcalls: '工具调用(toolcalls)',
    e2e: 'E2E测试(e2e)', intent: '意图(intent)', steps: '计划步骤(steps)', count: '次数阈值(count)', always: '无条件(always)'
  };
  var AL_RULE_TYPE_ORDER = ['judge', 'score', 'output', 'toolcalls', 'e2e', 'intent', 'steps', 'count', 'always'];

  // 规则行的「值」控件：枚举型用下拉，always 禁用，其余文本/数字输入。
  function alRuleValueHTML(type, rule) {
    if (type === 'always') {
      return '<input type="text" class="input al-rule-value" value="" placeholder="无需填写" disabled>';
    }
    var opts = AL_RULE_OPTIONS[type];
    if (opts) {
      var cur = rule[AL_RULE_VAL_ATTR[type]] || opts[0];
      var h = '<select class="input al-rule-value">';
      opts.forEach(function (o) {
        h += '<option value="' + o + '"' + (o === cur ? ' selected' : '') + '>' + esc(AL_RULE_OPTION_LABEL[o] || o) + '</option>';
      });
      return h + '</select>';
    }
    var attr = AL_RULE_VAL_ATTR[type] || '';
    return '<input type="' + (AL_RULE_NUM_ATTR[type] ? 'number' : 'text') + '" class="input al-rule-value"' +
      (type === 'count' ? ' min="0"' : '') + ' value="' + esc(rule[attr] == null ? '' : rule[attr]) + '"' +
      ' placeholder="' + (AL_RULE_PLACEHOLDER[type] || '无需填写') + '">';
  }

  // count 规则的附加字段行（数什么 / 比较符 / 统计哪个节点 / 只统计哪类判定）。
  function alRuleExtraHTML(type, rule, nodes) {
    if (type !== 'count') return '';
    function sel(cls, map, cur, head) {
      var h = '<select class="input ' + cls + '">';
      if (head) h += '<option value="">' + esc(head) + '</option>';
      Object.keys(map).forEach(function (k) {
        h += '<option value="' + k + '"' + (k === cur ? ' selected' : '') + '>' + esc(map[k]) + '</option>';
      });
      return h + '</select>';
    }
    return '<div class="al-rule-extra">' +
      '<span class="al-rule-extra-k">统计</span>' + sel('al-rule-count-of', AL_RULE_COUNT_OF, rule.of || 'exec') +
      '<span class="al-rule-extra-k">比较</span>' + sel('al-rule-count-op', AL_RULE_COUNT_OP, rule.op || 'lt') +
      '<span class="al-rule-extra-k">对象</span><select class="input al-rule-count-node">' + alNodeOptions(nodes, rule.node || '') + '</select>' +
      '<span class="al-rule-extra-k">仅判</span>' +
        '<select class="input al-rule-count-verdict">' +
          '<option value=""' + (!rule.verdict ? ' selected' : '') + '>不限</option>' +
          '<option value="pass"' + (rule.verdict === 'pass' ? ' selected' : '') + '>仅通过</option>' +
          '<option value="fail"' + (rule.verdict === 'fail' ? ' selected' : '') + '>仅不通过</option>' +
        '</select>' +
      '<span class="al-rule-extra-hint">对象留空：执行次数按本分支节点自身，失败次数汇总所有判定节点（连续通过须显式选择）。</span>' +
    '</div>';
  }

  // 单条规则行的内部结构（第一行：类型 / 值 / 走向 / 删除；第二行：count 附加字段）。
  function alRuleRowInner(rule, nodes) {
    rule = rule || {};
    var type = rule.type || 'judge';
    var opts = '';
    AL_RULE_TYPE_ORDER.forEach(function (t) {
      opts += '<option value="' + t + '"' + (t === type ? ' selected' : '') + '>' + esc(AL_RULE_TYPE_LABEL[t]) + '</option>';
    });
    return '<div class="al-rule-line">' +
      '<select class="input al-rule-type">' + opts + '</select>' +
      alRuleValueHTML(type, rule) +
      '<select class="input al-rule-to">' + alNodeOptions(nodes, rule.to || '') + '</select>' +
      '<button type="button" class="btn danger tiny al-rule-del">删除</button>' +
      '</div>' + alRuleExtraHTML(type, rule, nodes);
  }

  // 规则的中文短标签（连线徽标与节点卡片共用；语义与后端 engine_branch.go matchRule 一致）。
  function alRuleShortLabel(r) {
    r = r || {};
    var type = r.type || 'judge';
    if (type === 'toolcalls') return r.when === 'none' ? '无工具' : '有工具';
    if (type === 'steps') return '步骤' + (r.when === 'done' ? '已跑完' : '有待办');
    if (type === 'count') {
      // 与后端 engine_branch.go countRuleLabel 同款写法：执行轮<3 / 失败轮<3 / 连过轮≥2 / 讨论轮<8。
      var unit = { exec: '执行', attempts: '失败', streak: '连过', turns: '讨论' }[r.of] || '执行';
      // 阈值同款回落：后端 matchRule 在 max 缺省/为 0 时按 min 求值（存量画布、导入件里有只写 min 的），
      // 徽标只读 max 就会在那种规则上显示成「<0」——恒假的样子，而实边其实按 ≥3 在跑。
      var s = unit + '轮' + (AL_RULE_COUNT_OP[r.op] || '<') + (r.max || r.min || 0);
      if (r.verdict) s += '·仅' + r.verdict;
      return s;
    }
    var map = { judge: '判定', score: '分数', output: '输出', e2e: 'E2E测试', intent: '意图', always: '无条件' };
    var label = map[type] || type || '规则';
    var v = r.verdict || r.min || r.contains || r.is || '';
    return v ? label + ':' + v : label;
  }

  function alBranchRuleHTML(rule, idx, nodes, nodeType) {
    // intent 节点的规则默认即为 intent（其候选标签集来自这些规则）。
    var r = rule || {};
    if (!r.type && nodeType === 'intent') r = { type: 'intent', is: r.is || '', to: r.to || '' };
    return '<div class="al-rule-item" data-rule-idx="' + idx + '">' + alRuleRowInner(r, nodes) + '</div>';
  }
  var AL_RULE_HINT_BRANCH = '规则类型：judge=判定结果(pass/fail/skip)；score=分数≥阈值；output=输出包含子串；toolcalls=有无工具调用；e2e=E2E测试结果；intent=上游意图分类标签；steps=计划队列还有待办(pending)/已跑完(done)；count=执行/失败/连过/讨论轮次阈值；always=无条件命中。skip 表示「本次评估不适用」，判定 / E2E / 代码执行三类节点都把它归一为「不是失败」，不会触发修复回环。但**会产出它的只有 E2E（四道零成本闸门）与代码执行（挑不出可执行代码）两类**：判定节点的提示词只索取 pass/score/issues，不索取 skipped，所以那条下拉里的 `judge=skip` 对判定节点基本永不命中（要判「不适用」请用 e2e=skip，或给判定节点配 score 阈值）。求值是按**连线**逐条进行的（不是下方规则的上下顺序）：一条连线只要有一条规则命中就算它命中，最先命中的那条即去向；连线的先后目前画布上没有调序入口，所以想保证「回炉重做」赢过「结束」，就得让它们不同时命中（例如只给回炉那条配 judge=fail，把结束留作默认走向）。未命中任何规则时走「默认走向」。';
  var AL_RULE_HINT_INTENT = '每条「意图(intent)」规则的标签既是本节点的候选分类集，也是路由条件（分类域即路由域，无需两处配置）。未命中任何意图时走「默认走向」；未配置意图规则则本节点不调用模型、直接透传上游产出。';
  function alBranchCondFields(obj, nodes, nodeType) {
    obj = obj || {};
    var isIntent = nodeType === 'intent';
    var defaultTo = obj.default || '';
    var rules = Array.isArray(obj.rules) ? obj.rules : [];
    var html = '<div class="form-group"><label>默认走向(default)</label><select id="alBranchDefault" class="input">' + alNodeOptions(nodes, defaultTo) + '</select></div>' +
      '<div class="al-section-title" id="alRulesTitle">' + (isIntent ? '意图规则（按连线顺序取首条命中）' : '分支规则（按连线顺序取首条命中）') + '</div>' +
      '<div class="al-rule-list" id="alBranchRules">';
    rules.forEach(function (r, i) { html += alBranchRuleHTML(r, i, nodes, nodeType); });
    html += '</div>' +
      '<button type="button" class="btn ghost tiny" id="alBranchAddRule">+ 添加规则</button>' +
      '<div class="al-hint" id="alRulesHint">' + (isIntent ? AL_RULE_HINT_INTENT : AL_RULE_HINT_BRANCH) + '</div>';
    return html;
  }
  function alBindBranchCond(m, nodes, nodeType) {
    function reindex() {
      m.body.querySelectorAll('#alBranchRules .al-rule-item').forEach(function (el, i) { el.setAttribute('data-rule-idx', i); });
    }
    function liveType() {
      var sel = m.body.querySelector('#alNodeType');
      return sel ? sel.value : nodeType;
    }
    function addRule() {
      var wrap = m.body.querySelector('#alBranchRules');
      var div = document.createElement('div');
      div.innerHTML = alBranchRuleHTML({}, wrap.children.length, nodes, liveType());
      wrap.appendChild(div.firstElementChild);
      bindOne(wrap.lastElementChild);
      reindex();
    }
    function bindOne(el) {
      var typeSel = el.querySelector('.al-rule-type');
      typeSel.addEventListener('change', function () {
        // 换类型时整行重绘：值控件（下拉/数字/文本）与 count 附加字段随类型不同。
        var to = el.querySelector('.al-rule-to').value;
        el.innerHTML = alRuleRowInner({ type: typeSel.value, to: to }, nodes);
        bindOne(el);
      });
      el.querySelector('.al-rule-del').addEventListener('click', function () { el.parentNode.removeChild(el); reindex(); });
    }
    m.body.querySelectorAll('#alBranchRules .al-rule-item').forEach(bindOne);
    var addBtn = m.body.querySelector('#alBranchAddRule');
    if (addBtn) addBtn.addEventListener('click', addRule);
  }
  // 读取单行规则为对象（供 alReadBranchCond 汇总，也在换类型时用来保留走向）。
  function alReadRuleItem(el) {
    var type = el.querySelector('.al-rule-type').value;
    var rule = { type: type };
    var toEl = el.querySelector('.al-rule-to');
    if (toEl) rule.to = toEl.value;
    var valEl = el.querySelector('.al-rule-value');
    var attr = AL_RULE_VAL_ATTR[type];
    if (type !== 'always' && valEl && attr) {
      var v = String(valEl.value == null ? '' : valEl.value).trim();
      if (v !== '') rule[attr] = AL_RULE_NUM_ATTR[type] ? (type === 'count' ? parseInt(v, 10) : parseFloat(v)) : v;
    }
    if (type === 'count') {
      var get = function (sel) { var e = el.querySelector(sel); return e ? e.value : ''; };
      rule.of = get('.al-rule-count-of') || 'exec';
      rule.op = get('.al-rule-count-op') || 'lt';
      var nd = get('.al-rule-count-node'); if (nd) rule.node = nd;
      var vd = get('.al-rule-count-verdict'); if (vd) rule.verdict = vd;
    }
    return rule;
  }
  function alReadBranchCond(m) {
    var defaultTo = m.body.querySelector('#alBranchDefault').value;
    var rules = [];
    m.body.querySelectorAll('#alBranchRules .al-rule-item').forEach(function (el) {
      var rule = alReadRuleItem(el);
      // 未选走向、或需要填值的规则留空 → 丢弃（避免存下一条永不命中的规则）。
      if (!rule.to) return;
      if (rule.type !== 'always' && AL_RULE_VAL_ATTR[rule.type] && !AL_RULE_OPTIONS[rule.type] && rule[AL_RULE_VAL_ATTR[rule.type]] === undefined) return;
      rules.push(rule);
    });
    var o = {};
    if (defaultTo) o.default = defaultTo;
    if (rules.length) o.rules = rules;
    return o;
  }

  // 节点「配置」Tab：按类型渲染各自 workConfig 的字段（与后端 nodes/{plan,summarize,repl,model}.go
  // 的 workConfig 结构一一对应）。model 除了多角色讨论用的 speaker 与「禁用工具」开关，
  // 还带着上下文压缩那一格（compressMode + 七个白名单参数，见 nodes/compress_config.go）；
  // e2e / intent / judge / validate 四类没有本类型专属的 workConfig 参数（判定阈值与分支规则各走
  // 独立列），它们的配置页就是那一段压缩。
  //
  // AL_CONFIG_TAB_TYPES 是这份名单的唯一出处：Tab 是否可见、点保存时是否读回 workConfig、
  // 画布上那个节点图标能不能单击进来，三处都查它。
  // 两处各写一份 if 链时，漏掉的那个类型表现是「面板填得明明白白，保存下来什么也没有」——
  // 静默丢配置，且不会有任何报错（契约测试按此比对 alNodeConfigTab / alReadNodeConfig 的分支集）。
  var AL_CONFIG_TAB_TYPES = ['plan', 'summarize', 'compress', 'knowledge', 'word-template', 'model-constraint', 'repl', 'model', 'e2e', 'intent', 'judge', 'validate', 'template-render'];
  // 挂「上下文压缩」段的类型 = 画布上真会调模型的 8 类（repl 只把代码投进常驻内核，tools 只是转一圈
  // 工具，都不调模型 ⇒ 有配置页也不该出现压缩段）。与后端 nodes/*.go 里 newNodeCompactionTrace 的
  // 接线一一对应，也与节点执行明细那侧的 AL_COMPACT_ENTRY_TYPES 同源（契约测试互相核对两份名单）。
  var AL_COMPACT_TYPES = ['model', 'e2e', 'intent', 'judge', 'validate', 'plan', 'summarize', 'model-constraint'];
  // 只有整轮跑在会话上的类型才有「压历史」这条通道。其余六类在一次性评估会话上只跑这一次调用，
  // 压根没有累积历史可压——面板文案与节点执行明细都必须按这条分叉说话，否则就是在撒谎。
  var AL_COMPACT_HISTORY_TYPES = ['model', 'e2e'];
  // 内置简历主题的清单**不在这里**（2026-10-21 用户裁定「图1选模板的功能不要了」）：
  // theme 那一格改由节点弹窗的「模板」栏编辑（04a），选项直接来自 GET /resume-templates，
  // 值域是出厂那 9 套 ∪ 数据根下的 template/里已上传的模板。旧版在这里手抄过一枚下拉常量，
  // 后端加一套主题而下拉没跟着加，那一套就选不到、也没人报错（本文件底部那条围栏判据盯的就是它不能再长出来）。
  // 「必须写出内容的栏目」的取值域**不在这里**（2026-10-25 用户裁定：「基本信息 / 教育经历 / 工作经历 /
  // 项目 / 证书 这种信息默认从文档结构中抽取，不要写死」）：旧版在这里手抄过一份
  // AL_RESUME_SECTIONS＝render.BuiltinSections() 的十枚栏目名，后端加一栏、上传一份接口文档，
  // 面板都照样列不出它——那张画布于是只能出简历。现在那一格直接读 GET /template-library/schema
  // 的 roots（出处是 render.DocSchemaOf 从模板文本反推），见 04a 的 alResumeSectionsField；
  // 底部那条围栏判据盯的就是「这份手抄清单不许再长回来」。
  // PDF 纸张取值域（＝ htmlprint.Papers()）。非法值后端不回落，由 pdf 那一条回执点名，
  // 下拉里选不到东西正是这一条的用处。
  var AL_PDF_PAPER_OPTIONS = [
    { value: 'a4', label: 'a4（A4，出厂缺省）' },
    { value: 'letter', label: 'letter（美式 Letter）' }
  ];
  // 交付格式取值域（＝ export.Formats()）：面板按这三枚勾，而不是让用户手打格式名。
  var AL_DOC_FORMAT_OPTIONS = [
    { value: 'pdf', label: 'PDF 文档' },
    { value: 'docx', label: 'Word 文档' },
    { value: 'pptx', label: 'PPT 演示文稿' }
  ];
  // 渲染节点的「导出的格式(formats)」配置项（2026-10-23 从「模板」栏搬回「配置」栏）：
  // 勾选框用 data-dc-format，与后端读回链（alReadNodeConfig 里那句 querySelectorAll('[data-dc-format]:checked')）
  // 以及模板栏搬走前的形状完全一致，只换了个住的地方。
  function alTrFormatsField(cfg) {
    var need = {};
    String((cfg && cfg.formats) || '').split(/[,，、;；\s]+/).forEach(function (k) { if (k) need[k.replace(/^\./, '').toLowerCase()] = true; });
    var boxes = AL_DOC_FORMAT_OPTIONS.map(function (o) {
      return '<label class="switch"><input type="checkbox" data-dc-format="' + o.value + '" value="' + o.value + '"' +
        (need[o.value] ? ' checked' : '') + '> ' + o.label + '（' + o.value + '）</label>';
    }).join('');
    return '<div class="form-group"><label>导出的格式(formats)</label><div class="al-cap-section al-cap-chk-row">' + boxes + '</div>' +
      '<div class="al-hint">一个都不勾＝pdf / docx / pptx 三种全出；勾了就只出勾的那几种。</div></div>';
  }
  var AL_PLAN_MODE_OPTIONS = [
    { value: '', label: '自动（队列空时规划，之后只取下一步）' },
    { value: 'generate', label: 'generate（每次进入都重新规划整份清单）' },
    { value: 'queue', label: 'queue（不调模型，只取下一步）' },
    { value: 'replan', label: 'replan（每轮回环都修订剩余步骤）' }
  ];
  // 模型节点压缩入口可覆写的参数表。key 必须与后端 nodes/compress_config.go 的 compactOverrideKeys
  // 一字不差（契约测试双向核对：面板上出现后端不认的键 = 假旋钮；后端能认、面板没有 = 想调却调不了）。
  // label/量程与 worker 面板（config/aimgmt.go「上下文与工具」一节）同源，def 取
  // ai-default-specs.properties 的默认值——只用于把「留空时继承到什么」写在输入框占位上。
  // 判据收敛为纯阈值后（2026-09-23 用户裁定），另外四道闸（轮次间隔 / 新增量下限 / 历史规模下限 /
  // 压完收益比例）退出，这里也一并撤掉：面板上留一个代码里没人读的框，就是「填了没反应」的假旋钮
  // （aimgmt_drift_test.go 的 2b 已在 worker 面板侧禁了那四个键，本表是画布侧的同一裁定）。
  var AL_COMPACT_FIELDS = [
    { key: 'contextMaxTokens', group: 'gate', kind: 'int', label: '上下文 Token 上限', unit: 'token', def: 128000, min: 4000, step: 1000, ph: '留空 = 按全局窗口推导预算' },
    { key: 'contextTokenBudget', group: 'gate', kind: 'int', label: '上下文压缩触发预算', unit: 'token', def: 0, min: 0, step: 1000, ph: '0 = 按窗口 ×0.85 推导，再兜底字符预算 ÷4' },
    { key: 'contextCharBudget', group: 'gate', kind: 'int', label: '上下文字符预算', unit: '字符', def: 48000, min: 2000, step: 1000 },
    { key: 'contextCompactTriggerPercent', group: 'gate', kind: 'float', label: '压缩触发阈值（预算占比）', unit: '', def: 0.85, min: 0.1, step: 0.05 },
    { key: 'contextHeadProtect', group: 'craft', kind: 'int', label: '头部保护条数', unit: '条', def: 3, min: 0, step: 1 },
    { key: 'contextTailRatio', group: 'craft', kind: 'int', label: '尾部窗口占比', unit: '%', def: 16, min: 0, step: 1 },
    { key: 'contextToolResultMaxChars', group: 'craft', kind: 'int', label: '工具结果折叠阈值', unit: '字符', def: 4000, min: 0, step: 500 }
  ];
  // 压缩方式的下拉项必须与 compaction.Mode* 全量对齐（漏一项 = 存量节点带着一个下拉选不到、
  // 卡片上显示裸英文的模式）。off 是合并进模型节点后才有的：那条路径上压根不接线。
  var AL_COMPACT_MODE_OPTIONS = [
    { value: 'auto', label: 'auto（水位越过阈值才压）' },
    { value: 'force', label: 'force（无条件压一次）' },
    { value: 'detect', label: 'detect（只报水位，不动历史）' },
    { value: 'off', label: 'off（本节点不接线，压缩动作全跳过）' }
  ];
  function alCompactFieldId(key) { return 'alCp' + key.charAt(0).toUpperCase() + key.slice(1); }
  // 一组压缩参数：横向两列排布（数字框竖着堆会把弹窗撑到看不见底）。
  //
  // 「压缩口径」(craft) 那一组只在有会话历史的类型上渲染：头部保护条数 / 尾部窗口占比 /
  // 工具结果折叠阈值全是「消息数组」上的概念（一次挑几条头、尾部留多大窗口、哪条工具结果折成
  // 占位符），而判定 / 校验 / 意图 / 规划 / 摘要这五类走的是**一次性评估会话**——它们唯一的压缩
  // 动作是 compaction.CompactText，判据只有阈值一条，那三个键在整条通路上没有任何读取者
  // （2026-09-23 裁定：面板上留一个代码里没人读的框，就是「填了没反应」的假旋钮）。
  function alCompactGroupHTML(cfg, group, title, t) {
    // craft 组只在有会话历史的类型上渲染（判据就是「这条通道有没有读取者」，见上面那段）。
    if (group === 'craft' && AL_COMPACT_HISTORY_TYPES.indexOf(t) < 0) return '';
    var h = '<div class="al-section-title">' + esc(title) + '</div><div class="al-compact-grid">';
    AL_COMPACT_FIELDS.forEach(function (f) {
      if (f.group !== group) return;
      var v = cfg[f.key];
      var blank = v === undefined || v === null || v === '';
      h += alNumberField(alCompactFieldId(f.key), f.label + '(' + f.key + ')',
        blank ? undefined : v, f.min, f.step,
        f.ph || ('留空 = 全局 ' + f.def + (f.unit ? ' ' + f.unit : '')));
    });
    return h + '</div>';
  }
  // 节点「配置」Tab 里的压缩段：模式 + 两组参数。8 类调模型的节点共用这一格。
  // 键名 compressMode 与那七个参数都直接落在本节点的 workConfig 上（后端 compressCfgOf 读它们）。
  // 说明文字必须按「有没有历史通道」分叉：给五类一次性评估会话写「这里也压历史」，
  // 用户就会在判定节点上拧半天、去看会话水位为什么一动不动。
  function alCompactSectionHTML(cfg, t) {
    var scope = AL_COMPACT_HISTORY_TYPES.indexOf(t) >= 0
      ? '本节点跑在会话上：压会话历史与本轮上游投递两份数据，只想压某份产出请用「观察摘要」节点。'
      : '一次性评估会话没有历史可压：只压即将进这次调用的那段上游投递，会话历史不动；要压历史请到「模型」或「E2E 测试」节点。';
    return '<div class="al-section-title">上下文压缩（紧接本节点的这一次模型调用）</div>' +
      alSelectField('alCfgCompressMode', '压缩方式(compressMode)', AL_COMPACT_MODE_OPTIONS, cfg.compressMode || 'auto') +
      '<div class="al-hint">auto 看水位超「预算×触发比例」才压；force 直接压一次；detect 只报水位；off 完全不接线。</div>' +
      alCompactGroupHTML(cfg, 'gate', '触发条件（留空 = 继承全局）', t) +
      alCompactGroupHTML(cfg, 'craft', '压缩口径（留空 = 继承全局）', t) +
      '<div class="al-hint">' + scope + '</div>' +
      (AL_COMPACT_HISTORY_TYPES.indexOf(t) >= 0 ? '' :
        '<div class="al-hint">「头部保护条数」「尾部窗口占比」「工具结果折叠阈值」这三格在一次性评估节点上不渲染：文本通道没有任何读取者，留着就是假旋钮。</div>') +
      '<div class="al-hint">压缩模式与摘要器预算取全局；节点填的每一项都会回显在运行报告 effective 里。</div>';
  }
  function alNodeConfigTab(t, cfg, meta) {
    cfg = cfg || {};
    // 压缩段挂在 AL_COMPACT_TYPES 上，各类型的专属参数各写一条分支：漏一条 = 那一类的图标点开是空的。
    var compact = AL_COMPACT_TYPES.indexOf(t) >= 0 ? alCompactSectionHTML(cfg, t) : '';
    if (t === 'plan') {
      return '<div class="al-section-title">规划队列</div>' +
        alSelectField('alCfgPlanMode', '规划模式(mode)', AL_PLAN_MODE_OPTIONS, cfg.mode || '', '自动') +
        alNumberField('alCfgMaxSteps', '步骤数上限(maxSteps)', cfg.maxSteps > 0 ? cfg.maxSteps : 8, 1, 1,
          '留空 = 8（清单可枚举可核对；下游用「计划步骤」规则选边）') +
        compact;
    }
    if (t === 'summarize') {
      return '<div class="al-section-title">观察压缩</div>' +
        alSelectField('alCfgSumMode', '摘要模式(mode)', [
          { value: 'once', label: 'once（只压缩上游这一份产出）' },
          { value: 'rolling', label: 'rolling（并入本轮既有摘要，越滚越精炼）' }
        ], cfg.mode || 'once') +
        alNumberField('alCfgMaxChars', '目标长度上限(maxChars)', cfg.maxChars > 0 ? cfg.maxChars : 800, 100, 100,
          '留空 = 800（上游产出不超过 1200 字且非 rolling 时直接透传）') +
        alTextareaField('alCfgFocus', '摘要口径(focus)', cfg.focus || '', 2, '摘要时保留什么、丢掉什么（留空按默认口径）') +
        compact;
    }
    if (t === 'compress') {
      return '<div class="al-section-title">分层蒸馏压缩</div>' +
        alNumberField('alCfgDistillChunk', '每段字符预算(chunkChars)', cfg.chunkChars >= 200 ? cfg.chunkChars : 3000, 200, 500,
          '留空 = 3000（越小压得越细，调用数按段数涨）') +
        alNumberField('alCfgDistillCap', '段数上限(maxChunks)', cfg.maxChunks > 0 ? cfg.maxChunks : 8, 1, 1,
          '留空 = 8（不是丢弃线：超出时放大段预算重切，最多 8 轮）') +
        alNumberField('alCfgDistillMax', '归并后长度上限(maxChars)', cfg.maxChars > 0 ? cfg.maxChars : 1200, 100, 100,
          '留空 = 1200（压完不比原文少就退回原文，不会判死）') +
        alTextareaField('alCfgDistillFocus', '蒸馏口径(focus)', cfg.focus || '', 2,
          '蒸馏时保留什么、丢掉什么（留空按默认口径；整段一段预算装得下时不调用）');
    }
    if (t === 'knowledge') {
      return '<div class="al-section-title">知识库检索</div>' +
        '<div class="form-group"><label>数据目录(kbRootPath)</label><div class="path-row"><input id="alCfgKbRoot" class="input" type="text" value="' + esc(cfg.kbRootPath || '') + '" placeholder="留空＝这个员工的工作目录（首次会整目录建索引；需 Qdrant 在跑、模型在盘、目录有文档，缺一即报错）"><button type="button" class="btn tiny ghost path-pick" data-kb="pick-root">选择目录</button></div></div>' +
        '<div class="form-group"><label>库名(kbName)</label><input id="alCfgKbName" class="input" type="text" value="' + esc(cfg.kbName || '') + '" placeholder="留空＝那份目录本身（两把不同目录别共用同一个库名，否则后入库会剪掉先入库的）"></div>' +
        '<div class="form-group"><label>向量库地址(kbServerUrl)</label><input id="alCfgKbServerUrl" class="input" type="text" value="' + esc(cfg.kbServerUrl || '') + '" placeholder="留空＝全机默认（出厂是 http://127.0.0.1:6333）；改地址后首次执行会整库重嵌"></div>' +
        alSelectField('alCfgKbQueryFrom', '检索词取自(queryFrom)', [
          { value: 'task', label: 'task（本轮任务原话）' },
          { value: 'last', label: 'last（上游节点的产出）' }
        ], cfg.queryFrom || 'task') +
        alNumberField('alCfgKbTopK', '召回条数(topK)', cfg.topK > 0 ? cfg.topK : '', 1, 1, '留空 = 继承全局 5') +
        alNumberField('alCfgKbMinScore', '最低相似度(minScore)', cfg.minScore > 0 ? cfg.minScore : '', 0, 0.05, '留空 = 继承全局 0.7') +
        alNumberField('alCfgKbMaxChars', '注入字数上限(maxContextChars)', cfg.maxContextChars > 0 ? cfg.maxContextChars : '', 200, 500, '留空 = 4000（溢出条目截断并计入未注入）') +
        alKbIngestControlsHTML();
    }
    if (t === 'word-template') {
      return '<div class="al-section-title">Word 样式加载</div>' +
        // 上传那一块紧跟标题（2026-10-19 摆放裁定）：窗口高 ≤ ~700 CSS px 时它也必须在第一屏，
        // 那条量出来的教训见 static_word_template_config_contract_test.go 的摆放围栏。
        // 2026-10-20 用户裁定：上传不再落盘——后端当场读出样式表，保存时快照写进本节点的
        // templateStyles，执行时**只**读快照。同一批裁定的第二刀：原先「没有快照就去翻磁盘上的
        // .docx」那条老路撤掉，没有快照就是没有模板（只有一条路，行为不再分叉）。
        //
        // 2026-10-20 第三刀（用户截图裁定）：**提取到的样式直接显示在上传框里**。
        // 上一版是「框 + 回执一句 + 状态一句 + 单独一块清单」，四段在说同一件事，
        // 那块 220px 清单还把「条数上限」顶得贴在一起。现在框里三行就够：文件那一行
        // （名字·条数·大小·已保存/待保存徽标·更换/清除）、框内滚动的样式清单、空态提示；
        // 快照原文从这里递进去，首屏就照它画，不会先闪一个空框。
        alWtTemplateUploadControlsHTML(cfg.templateStyles) +
        alNumberField('alCfgWtMaxStyles', '条数上限(maxStyles)', cfg.maxStyles > 0 ? cfg.maxStyles : '', 1, 1, '留空 = 40 条（只砍尾巴、不重排；pBdr / 制表位 / 页面设置 / 页眉页脚 / 目录不在这张表里）') +
        alSelectField('alCfgWtMissing', '缺模板时(missingTemplate)', [
          { value: 'error', label: '报死：整轮判失败（缺省；无内嵌快照时才生效）' },
          { value: 'skip', label: '跳过：照常往下走，但投一句「本轮没有模板」（无快照时才生效）' }
        ], cfg.missingTemplate || 'error') +
        '<div class="al-hint">选中框里的 .docx（或拖进去）当场读出样式表，点「保存」才写进本节点的 <b>templateStyles</b> 格——框里那枚徽标写着「待保存」就是还没落库，原 .docx 也不会留在盘上。上面那格是本族唯一的一条来路：它只把样式快照递回面板，不在盘上写任何东西。<b>样式只有这一条来路</b>——本节点执行时一次文件查找都不做，不再翻磁盘上的任何 .docx，所以「选了模板但没点保存」与「根本没选」是同一种状态：没有快照就是没有模板。</div>';
    }
    if (t === 'model-constraint') {
      var mcRepair = (cfg.maxRepair === undefined || cfg.maxRepair === null || cfg.maxRepair === '') ? '' : cfg.maxRepair;
      return '<div class="al-section-title">受约束生成（只交一份合模板的简历 JSON）</div>' +
        // theme 这一格只剩一枚隐藏 input：它的编辑器搬到了「模板」那一栏（04a 的 alBindResumeTemplatePanel
        // 把面板选中项推进这里，读回链 alReadNodeConfig 照旧按 id 取值）。留 DOM 而不是再养一份状态，
        // 是为了不让「面板显示的」与「保存写入的」变成两笔账。
        '<input type="hidden" id="alCfgMcTheme" value="' + esc(cfg.theme || 'classic') + '" />' +
        '<div class="form-group"><label>数据文件名(jsonName)</label><input id="alCfgMcJsonName" class="input" type="text" value="' + esc(cfg.jsonName || '') + '" placeholder="留空＝resume.json；出厂 {__fileStem__}/{__fileStem__}.json（工作目录内相对路径，可写 {点分路径}，取不到按层级回落）"></div>' +
        '<div class="form-group"><label>HTML 模板文件名(templateName)</label><input id="alCfgMcTplName" class="input" type="text" value="' + esc(cfg.templateName || '') + '" placeholder="留空＝resume-template.html（刻意与下游成品页不同名；工作目录内相对路径）"></div>' +
        alNumberField('alCfgMcMaxRepair', '不合格时最多重问几次(maxRepair)', mcRepair, 0, 1,
          '留空 = 1 次；0 = 完全不重问，上限 3（每次一枚模型调用）') +
        '<div class="al-hint">模板(theme)与「必须写出内容的栏目」都在<b>「模板」那一栏</b>选，选完点右上角「保存」才落库；不选沿用库里已存的那份，缺省 classic。</div>' +
        '<div class="al-hint">本节点在独立评估会话上生成：合格才写内容通道并与选中的 HTML 模板同批落盘，不合格只写判定通道（score=0 + 逐条不合格点），回炉或收口交给画布分支。</div>' +
        compact;
    }
    if (t === 'repl') {
      return '<div class="al-section-title">常驻内核</div>' +
        alSelectField('alCfgKernel', '内核(kernel)', [
          { value: 'node', label: 'Node.js（vm 沙箱，跨轮共享变量）' },
          { value: 'python', label: 'Python（需本机 python3 可用）' }
        ], cfg.kernel || 'node') +
        alNumberField('alCfgTimeoutMs', '单次执行上限毫秒(timeoutMs)', cfg.timeoutMs > 0 ? cfg.timeoutMs : 30000, 1000, 1000,
          '留空 = 30000（超时会强杀并重启内核，命名空间随之丢失）') +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgWhole" ' + (cfg.wholeOutputAsCode ? 'checked' : '') + '> 把上游整段输出当代码（不找 ``` 围栏）</label></div>' +
        alSelectField('alCfgLang', '整段代码的语言(language)——仅在勾选上一项时保存', [
          { value: '', label: '按内核设置' },
          { value: 'js', label: 'js / node' },
          { value: 'python', label: 'python' }
        ], cfg.language || '', '按内核设置') +
        '<div class="al-hint">内核不是安全边界，只用于可信代码；「整段代码的语言」仅在勾选上一项时保存，否则按 ``` 围栏抽取、这一格不落库（未勾选时整键删掉）。</div>';
    }
    if (t === 'model') {
      return '<div class="al-section-title">多角色讨论与工具开关</div>' +
        '<div class="form-group"><label>讨论角色(speaker)</label><input id="alCfgSpeaker" class="input" type="text" value="' + esc(cfg.speaker || '') + '" placeholder="留空 = 普通单角色节点（填角色名即参与多角色讨论）"></div>' +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgNoTools" ' + (cfg.tools && cfg.tools.enabled === false ? 'checked' : '') + '> 本节点禁用工具调用</label></div>' +
        '<div class="al-hint">CodeAct 用：让模型只写代码、由 repl 节点执行，避免它退回逐个调用工具的老路。</div>' +
        compact;
    }
    // E2E 测试：三个真正被执行器消费的参数各配一格（留空 = 不发键 = 继承，与压缩段同一口径）。
    // 曾有「文案让用户去调 maxIterations、面板上却压根没有这个输入」的假旋钮，见 e2e.go 强制收敛提示。
    if (t === 'e2e') {
      var ms = meta || {};
      return '<div class="al-section-title">测试迭代与判定</div>' +
        alNumberField('alCfgE2EMaxIter', '迭代轮数上限(maxIterations)', cfg.maxIterations > 0 ? cfg.maxIterations : '', 1, 1,
          '留空 = 继承运行期配置（到上限强制收敛，防测试自环空转）') +
        alNumberField('alCfgE2ETimeoutMs', '单条 spec 执行上限毫秒(timeoutMs)', cfg.timeoutMs > 0 ? cfg.timeoutMs : '', 1000, 1000,
          '留空 = 继承默认 120000（过小会被当成基础设施问题跳过）') +
        alNumberField('alCfgE2EPassScore', '通过分数线(0-100)', ms.passScore > 0 ? ms.passScore : '', 0, 1,
          '0 = 完全听模型判定；分数不是模型自述，由断言映射（全过 100 / 无断言 90 / 有失败 0），只有 91~100 能拦伪通过') +
        compact;
    }
    if (t === 'template-render') {
      return '<div class="al-section-title">渲染并导出（JSON + 一份 HTML 模板 → 网页简历 → pdf / docx / pptx）</div>' +
        alSelectField('alCfgTrMode', '模板来源(templateMode)', [
          { value: 'upstream', label: 'upstream（取上游落盘的那份模板，出厂默认）' },
          { value: 'builtin', label: 'builtin（改用「模板」那一栏选中的那一份）' }
        ], cfg.templateMode || 'upstream') +
        // 与约束节点同一形状：theme 只剩一枚隐藏 input，编辑器在「模板」那一栏（04a），
        // 且只有 builtin 档真去读它——选 upstream 时这一格本轮不会被读，产出判定里会明说那一句。
        '<input type="hidden" id="alCfgTrTheme" value="' + esc(cfg.theme || 'classic') + '" />' +
        '<div class="form-group"><label>网页交付件文件名(htmlName)</label><input id="alCfgTrHtmlName" class="input" type="text" value="' + esc(cfg.htmlName || '') + '" placeholder="留空＝resume.html；出厂 {__fileStem__}/{__fileStem__}.html（相对工作目录，可写 {点分路径}；四种交付同目录同主干）"></div>' +
        alSelectField('alCfgDcPaper', 'PDF 纸张(paper)', AL_PDF_PAPER_OPTIONS, cfg.paper || 'a4') +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgDcBg" ' + (cfg.pdfBackground === false ? '' : 'checked') + '> 连同 CSS 背景一起打印(pdfBackground)</label></div>' +
        '<div class="form-group"><label>文档标题(docTitle)</label><input id="alCfgDcTitle" class="input" type="text" value="' + esc(cfg.docTitle || '') + '" placeholder="留空＝简历姓名，再空回落「简历」"></div>' +
        alTrFormatsField(cfg) +
        '<div class="al-hint">upstream 只认产物清单、拿不到就报死；builtin 读模板栏选中项、被删就回落 classic 并点名原值；选 upstream 时模板栏的 theme 本轮不读。</div>' +
        '<div class="al-hint">三种格式逐格式独立成单（没装 Chrome 时 docx/pptx 照样成功、pdf 回执点名 Chrome）；一个都不勾＝三种全出。本节点改写内容通道为逐条收据，不是那份 JSON。</div>' +
        '<div class="al-hint">纸张填了不认的值只让 pdf 那一条失败（回执点名），docx/pptx 照出；不打印背景会让分栏模板底色整块消失。</div>';
    }
    // 意图分流 / 判定 / 校验：本类型没有专属的 workConfig 参数——
    // 判定阈值走 passScore 列，分支与意图规则走 branch_cond_json 列，工具/技能/MCP 白名单走「能力」Tab。
    // 图标点开能看到的，就是这一段压缩。
    if (t === 'intent' || t === 'judge' || t === 'validate') {
      return compact;
    }
    return '';
  }
  // 把「配置」Tab 里那一段压缩读回 workConfig。8 类共用一份：谁都不该有「填了不落在库上」的特例。
  function alReadCompactConfig(m, o) {
    // auto 是后端 compressCfgOf 的缺省值，不写键——否则每个新建节点都带一份「什么都没改」的配置，
    // 面板与迁移都难读。
    var cm = val(m, 'alCfgCompressMode') || 'auto';
    if (cm === 'auto') delete o.compressMode; else o.compressMode = cm;
    AL_COMPACT_FIELDS.forEach(function (f) {
      var raw = val(m, alCompactFieldId(f.key)).trim();
      // 留空必须整个键不发：发 0 会把「继承全局」变成「关掉这道护栏」（如 tokenBudget=0 = 压缩总开关关闭）。
      if (raw === '') { delete o[f.key]; return; }
      var n = f.kind === 'float' ? parseFloat(raw) : parseInt(raw, 10);
      if (isNaN(n)) { delete o[f.key]; return; }
      o[f.key] = n;
    });
    return o;
  }
  // 读取「配置」Tab 并与原有 workConfig 合并（只改动本类型关心的键，其余原样保留）。
  function alReadNodeConfig(m, t, base) {
    var o = {};
    Object.keys(base || {}).forEach(function (k) { o[k] = base[k]; });
    function num(id, dft) { var v = parseInt(val(m, id), 10); return isNaN(v) || v <= 0 ? dft : v; }
    if (t === 'plan') {
      o.mode = val(m, 'alCfgPlanMode');
      o.maxSteps = num('alCfgMaxSteps', 8);
    } else if (t === 'summarize') {
      o.mode = val(m, 'alCfgSumMode') || 'once';
      o.maxChars = num('alCfgMaxChars', 800);
      var focus = val(m, 'alCfgFocus').trim();
      if (focus) o.focus = focus; else delete o.focus;
    } else if (t === 'compress') {
      // 三个数字都走 num()：填 0 或填坏（NaN）一律落回后端同一份默认值，不发一个 0 进库——
      // 段预算 0 在后端是「逐字硬切」的形状，compressCfg 会兜回默认，但面板不该假装存住了 0。
      var dc = num('alCfgDistillChunk', 3000);
      // 与后端 compressCfg 同一条兜底：低于下限（200）就回默认 3000，而不是回那个下限——
      // 面板存的数和后端真正吃的数必须一样，否则「存了 100、实际跑 3000」就是假旋钮。
      o.chunkChars = dc < 200 ? 3000 : dc;
      o.maxChunks = num('alCfgDistillCap', 8);
      o.maxChars = num('alCfgDistillMax', 1200);
      var dfocus = val(m, 'alCfgDistillFocus').trim();
      if (dfocus) o.focus = dfocus; else delete o.focus;
    } else if (t === 'knowledge') {
      // 七枚键与后端 nodes/knowledge_config.go 的 knowledgeConfigKeys 一字不差（跨语言围栏逐条对）。
      // 这两格留空 = 整个键不发，缺省由后端那一条链补上（目录＝这个员工的工作目录，库名＝那份目录本身）：
      // 把空串存进库里等于让面板显示「填过了一个空目录」，而执行时走的其实是缺省——两种形状在账上得分开。
      var kroot = val(m, 'alCfgKbRoot').trim();
      if (kroot) o.kbRootPath = kroot; else delete o.kbRootPath;
      var kname = val(m, 'alCfgKbName').trim();
      if (kname) o.kbName = kname; else delete o.kbName;
      // 地址同样「留空＝删键」：写一个空串进配置，后端 TrimSpace 之后也是走全机默认，
      // 但台账里留下一条 kbServerUrl:"" 会让人以为有人填过一台空服务器。
      var kurl = val(m, 'alCfgKbServerUrl').trim();
      if (kurl) o.kbServerUrl = kurl; else delete o.kbServerUrl;
      // task 是后端 knowledgeCfgOf 的缺省值，不写键（与 compressMode=auto 同一口径），
      // 否则每个新建节点都带一份「什么都没改」的配置。
      var kq = val(m, 'alCfgKbQueryFrom') || 'task';
      if (kq === 'task') delete o.queryFrom; else o.queryFrom = kq;
      var kt = parseInt(val(m, 'alCfgKbTopK'), 10);
      if (kt > 0) o.topK = kt; else delete o.topK;
      // minScore 是小数，必须 parseFloat：parseInt('0.7') 得 0，会把用户填的阈值静默抹成「继承全局」。
      var kms = parseFloat(val(m, 'alCfgKbMinScore'));
      if (!isNaN(kms) && kms > 0) o.minScore = kms; else delete o.minScore;
      var kmc = parseInt(val(m, 'alCfgKbMaxChars'), 10);
      if (kmc > 0) o.maxContextChars = kmc; else delete o.maxContextChars;
    } else if (t === 'word-template') {
      // 三枚键与后端 nodes/word_template_config.go 的 wordTemplateConfigKeys 一字不差（跨语言围栏逐条对）。
      // 白名单(styleFilter)那一格 2026-10-20 已退场：面板不再渲染、读回也不再取它；
      // 这里顺手把旧键清掉——存量节点上那条没人读的账不该一直挂着（后端会对旧值点名一次「已退场」，
      // 清掉之后就不再点名）。
      delete o.styleFilter;
      // 上限只认正整数：填 0、填坏（NaN）一律删键，回落到后端那份缺省（40 条），
      // 而不是存一个 0 进库——把「留空」存成「上限 0」就等于一条都不注入。
      var wtMax = parseInt(val(m, 'alCfgWtMaxStyles'), 10);
      if (wtMax > 0) o.maxStyles = wtMax; else delete o.maxStyles;
      // error 是后端 wordTemplateCfgOf 的缺省值，不写键（与 compressMode=auto、queryFrom=task 同一口径）：
      // 否则每个新建的模板节点都带一份「什么都没改」的配置，而「跳过」这一档只认字面值，
      // 存进别的东西（空串、Skip）会被后端当没配过、默默回到报死。
      var wtMissing = val(m, 'alCfgWtMissing') || 'error';
      if (wtMissing === 'error') delete o.missingTemplate; else o.missingTemplate = wtMissing;
      // templateStyles 是机器写入的键（上传回包里的样式快照），不来自任何输入框：
      // 刚上传过 → 写入（并撤销清除的意向）；点了「清除」→ 删键；两件都没发生 →
      // 保留落库里的原值（o 开头已把 base 整份拷贝）。三态之外不动它，
      // 否则每次保存都会把用户没碰过的快照抹掉或重写一遍。
      if (m._wtPendingStyles) o.templateStyles = m._wtPendingStyles;
      else if (m._wtClearEmbed) delete o.templateStyles;
    } else if (t === 'repl') {
      o.kernel = val(m, 'alCfgKernel') || 'node';
      o.timeoutMs = num('alCfgTimeoutMs', 30000);
      var wholeEl = m.body.querySelector('#alCfgWhole');
      o.wholeOutputAsCode = !!(wholeEl && wholeEl.checked);
      var lang = val(m, 'alCfgLang');
      if (o.wholeOutputAsCode && lang) o.language = lang; else delete o.language;
    } else if (t === 'model') {
      var sp = val(m, 'alCfgSpeaker').trim();
      if (sp) o.speaker = sp; else delete o.speaker;
      var noToolsEl = m.body.querySelector('#alCfgNoTools');
      var noTools = !!(noToolsEl && noToolsEl.checked);
      if (noTools || (o.tools && o.tools.enabled === false)) {
        var tools = {};
        Object.keys(o.tools || {}).forEach(function (k) { tools[k] = o.tools[k]; });
        tools.enabled = !noTools;
        o.tools = tools;
      }
    } else if (t === 'e2e') {
      // 留空 = 整个键不发：e2eMaxIterations 的优先级是「节点(>0) > 运行期配置 > 兜底常量」，
      // 把「没填」写成 0 目前后端也当未配置回落，但发一个显式 0 会让面板分不清两种意图。
      var eMax = parseInt(val(m, 'alCfgE2EMaxIter'), 10);
      if (!isNaN(eMax) && eMax > 0) o.maxIterations = eMax; else delete o.maxIterations;
      var eTo = parseInt(val(m, 'alCfgE2ETimeoutMs'), 10);
      if (!isNaN(eTo) && eTo > 0) o.timeoutMs = eTo; else delete o.timeoutMs;
    } else if (t === 'model-constraint') {
      // 五枚键与后端 nodes/model_constraint_config.go 的 modelConstraintConfigKeys 一字不差
      // （跨语言围栏逐条对）。classic 是后端缺省，不写键（与 compressMode=auto、queryFrom=task 同一口径）。
      var mcTheme = val(m, 'alCfgMcTheme') || 'classic';
      if (mcTheme === 'classic') delete o.theme; else o.theme = mcTheme;
      var mcJson = val(m, 'alCfgMcJsonName').trim();
      if (mcJson) o.jsonName = mcJson; else delete o.jsonName;
      var mcTpl = val(m, 'alCfgMcTplName').trim();
      if (mcTpl) o.templateName = mcTpl; else delete o.templateName;
      // requireSections 存成逗号分隔字符串（后端 splitSectionList 就是按分隔符收的），
      // 一个都没勾＝删键，而不是存一个空串——空串在账面上看不出「配过又清空」。
      var mcSecs = [];
      m.body.querySelectorAll('[data-mc-sec]:checked').forEach(function (x) { mcSecs.push(x.value); });
      if (mcSecs.length) o.requireSections = mcSecs.join(','); else delete o.requireSections;
      // 0 是合法取值（完全不重问），所以不能照 maxStyles 那样「>0 才收」；只有留空才删键。
      // 越界在面板侧先夹进 0..3：存的数必须与后端真正吃的数一致，否则「存了 9、实际跑 3」就是假旋钮。
      var mcRaw = val(m, 'alCfgMcMaxRepair').trim();
      if (mcRaw === '') delete o.maxRepair;
      else {
        var mcn = parseInt(mcRaw, 10);
        if (isNaN(mcn)) delete o.maxRepair;
        else o.maxRepair = mcn < 0 ? 0 : (mcn > 3 ? 3 : mcn);
      }
    } else if (t === 'template-render') {
      // 六枚键与 nodes/template_render_config.go 的 templateRenderConfigKeys 一字不差
      // （2026-10-21 合并：formats / paper / pdfBackground / docTitle 从「文档转换」那一格搬过来，
      //  baseName 不搬——导出的主干恒等于网页简历的文件名去扩展名）。
      // upstream / classic / a4 都是后端缺省，一律删键不发（留空与填了缺省值在库上同形，这一点由
      // 节点执行明细里的 RawTheme/ModeRaw 回显负责区分，不靠往库里写空串）。
      var trMode = val(m, 'alCfgTrMode') || 'upstream';
      if (trMode === 'upstream') delete o.templateMode; else o.templateMode = trMode;
      var trTheme = val(m, 'alCfgTrTheme') || 'classic';
      if (trTheme === 'classic') delete o.theme; else o.theme = trTheme;
      // 文件名那一格留着 {__fileStem__}/{__fileStem__}.html 这种形状：它是「按主干分目录」的唯一开关，
      // 不能在这里按 basename 收一遍（那会把目录段削掉，四种交付就分不成一层）。
      var trHtml = val(m, 'alCfgTrHtmlName').trim();
      if (trHtml) o.htmlName = trHtml; else delete o.htmlName;
      var trList = [];
      m.body.querySelectorAll('[data-dc-format]:checked').forEach(function (x) { trList.push(x.value); });
      if (trList.length) o.formats = trList.join(','); else delete o.formats;
      var dcPaper = val(m, 'alCfgDcPaper') || 'a4';
      if (dcPaper === 'a4') delete o.paper; else o.paper = dcPaper;
      // true 是后端 BoolOr 的缺省值，只有明确取消才存 false（与 compressMode=auto 同一口径）。
      var dcBgEl = m.body.querySelector('#alCfgDcBg');
      if (dcBgEl && dcBgEl.checked) delete o.pdfBackground; else o.pdfBackground = false;
      var dcTitle = val(m, 'alCfgDcTitle').trim();
      if (dcTitle) o.docTitle = dcTitle; else delete o.docTitle;
    } else if (t === 'intent' || t === 'judge' || t === 'validate') {
      // 这三类本类型专属的键由各自的列/Tab 负责（见 alNodeConfigTab 里同一分支），这里不读。
      // 分支留着不是摆设：契约测试拿它核对「AL_CONFIG_TAB_TYPES 里的每一类都在读回链上出现一次」，
      // 少一条分支 = 那一类的图标点开能填、保存下来什么也没有。
    }
    if (AL_COMPACT_TYPES.indexOf(t) >= 0) alReadCompactConfig(m, o);
    return o;
  }

