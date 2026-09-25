  function alSafeObj(v) {
    if (!v) return {};
    if (typeof v === 'object' && !Array.isArray(v)) return v;
    try { var o = JSON.parse(v); return (o && typeof o === 'object' && !Array.isArray(o)) ? o : {}; } catch (e) { return {}; }
  }
  function alTabsHTML(tabs) {
    var bar = '<div class="al-tab-bar">';
    var panels = '<div class="al-tab-panels">';
    tabs.forEach(function (tab) {
      var active = tab.active ? ' active' : '';
      bar += '<div class="al-tab' + active + '" data-tab="' + tab.id + '">' + esc(tab.label) + '</div>';
      panels += '<div class="al-tab-content' + active + '" data-tab-panel="' + tab.id + '">' + tab.html + '</div>';
    });
    // 三个 </div> 分别关掉 al-tab-bar / al-tab-panels / al-tabs。
    // 少关最外层那一个会让浏览器把弹窗的 .modal-foot 解析成 .modal-body 的子节点：
    // foot 从此不参与 .modal-box 的三行 flex，而是排在整列内容尾部被 overflow:hidden 裁掉
    // ——内容高的 Tab（压缩节点的 10 个参数框、e2e 的工具清单）上「保存」按钮直接看不见。
    return '<div class="al-tabs">' + bar + '</div>' + panels + '</div>' + '</div>';
  }
  function alBindTabs(m) {
    m.body.querySelectorAll('.al-tab').forEach(function (t) {
      t.addEventListener('click', function () {
        var id = t.getAttribute('data-tab');
        m.body.querySelectorAll('.al-tab').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab') === id); });
        m.body.querySelectorAll('.al-tab-content').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab-panel') === id); });
      });
    });
  }

  // 友好表单辅助：长文本用 textarea、数字用 number（保留 spinner）、枚举用 select。
  function alTextareaField(id, label, val, rows) {
    return '<div class="form-group"><label>' + esc(label) + '</label><textarea id="' + id + '" class="input" rows="' + (rows || 3) + '">' + esc(val || '') + '</textarea></div>';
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
  // 规则类型 → 值字段名 / 输入框占位文案（与后端 services/engine.go branchRule 一一对应）。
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

  // 规则的中文短标签（连线徽标与节点卡片共用；语义与后端 engine.go matchRule 一致）。
  function alRuleShortLabel(r) {
    r = r || {};
    var type = r.type || 'judge';
    if (type === 'toolcalls') return r.when === 'none' ? '无工具' : '有工具';
    if (type === 'steps') return '步骤' + (r.when === 'done' ? '已跑完' : '有待办');
    if (type === 'count') {
      // 与后端 engine.go countRuleLabel 同款写法：执行轮<3 / 失败轮<3 / 连过轮≥2 / 讨论轮<8。
      var unit = { exec: '执行', attempts: '失败', streak: '连过', turns: '讨论' }[r.of] || '执行';
      var s = unit + '轮' + (AL_RULE_COUNT_OP[r.op] || '<') + (r.max == null ? 0 : r.max);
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
  var AL_RULE_HINT_BRANCH = '规则类型：judge=判定结果(pass/fail/skip)；score=分数≥阈值；output=输出包含子串；toolcalls=有无工具调用；e2e=E2E测试结果；intent=上游意图分类标签；steps=计划队列还有待办(pending)/已跑完(done)；count=执行/失败/连过/讨论轮次阈值；always=无条件命中。skip 表示「本次评估不适用」，不会触发修复回环。规则按顺序取首条命中，因此「回炉重做」的边要排在「结束」的边之前。未命中任何规则时走「默认走向」。';
  var AL_RULE_HINT_INTENT = '每条「意图(intent)」规则的标签既是本节点的候选分类集，也是路由条件（分类域即路由域，无需两处配置）。未命中任何意图时走「默认走向」；未配置意图规则则本节点不调用模型、直接透传上游产出。';
  function alBranchCondFields(obj, nodes, nodeType) {
    obj = obj || {};
    var isIntent = nodeType === 'intent';
    var defaultTo = obj.default || '';
    var rules = Array.isArray(obj.rules) ? obj.rules : [];
    var html = '<div class="form-group"><label>默认走向(default)</label><select id="alBranchDefault" class="input">' + alNodeOptions(nodes, defaultTo) + '</select></div>' +
      '<div class="al-section-title" id="alRulesTitle">' + (isIntent ? '意图规则（按顺序匹配首条）' : '分支规则（按顺序匹配首条）') + '</div>' +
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

  // 节点「配置」Tab：按类型渲染各自 workConfig 的字段（与后端 nodes/{plan,summarize,compact,repl}.go
  // 的 workConfig 结构一一对应）。model 只有多角色讨论用的 speaker 与「禁用工具」开关。
  //
  // AL_CONFIG_TAB_TYPES 是这份名单的唯一出处：Tab 是否可见、点保存时是否读回 workConfig 都查它。
  // 两处各写一份 if 链时，漏掉的那个类型表现是「面板填得明明白白，保存下来什么也没有」——
  // 静默丢配置，且不会有任何报错（契约测试按此比对 alNodeConfigTab / alReadNodeConfig 的分支集）。
  var AL_CONFIG_TAB_TYPES = ['plan', 'summarize', 'compact', 'repl', 'model', 'e2e'];
  var AL_PLAN_MODE_OPTIONS = [
    { value: '', label: '自动（队列空时规划，之后只取下一步）' },
    { value: 'generate', label: 'generate（每次进入都重新规划整份清单）' },
    { value: 'queue', label: 'queue（不调模型，只取下一步）' },
    { value: 'replan', label: 'replan（每轮回环都修订剩余步骤）' }
  ];
  // 压缩节点可覆写的参数表。key 必须与后端 nodes/compact.go 的 compactOverrideKeys 一字不差
  // （契约测试双向核对：面板上出现后端不认的键 = 假旋钮；后端能认、面板没有 = 想调却调不了）。
  // label/量程与 worker 面板（config/aimgmt.go「上下文与工具」一节）同源，def 取
  // ai-default-specs.properties 的默认值——只用于把「留空时继承到什么」写在输入框占位上。
  var AL_COMPACT_FIELDS = [
    { key: 'contextTokenBudget', group: 'gate', kind: 'int', label: '上下文压缩触发预算', unit: 'token', def: 0, min: 0, step: 1000, ph: '0 = 按字符预算 ÷4 推导' },
    { key: 'contextCharBudget', group: 'gate', kind: 'int', label: '上下文字符预算', unit: '字符', def: 48000, min: 2000, step: 1000 },
    { key: 'contextCompactTriggerPercent', group: 'gate', kind: 'float', label: '压缩触发阈值（预算占比）', unit: '', def: 0.85, min: 0.1, step: 0.05 },
    { key: 'contextCompactEvery', group: 'gate', kind: 'int', label: '长任务上下文压缩间隔', unit: '轮', def: 8, min: 0, step: 1 },
    { key: 'contextCompactMinNewTokens', group: 'gate', kind: 'int', label: '周期压缩新增门槛', unit: 'token', def: 4000, min: 0, step: 500 },
    { key: 'contextCompactMinCompactableTokens', group: 'gate', kind: 'int', label: '最小可压 token 下限', unit: 'token', def: 5000, min: 0, step: 500 },
    { key: 'contextHeadProtect', group: 'craft', kind: 'int', label: '头部保护条数', unit: '条', def: 3, min: 0, step: 1 },
    { key: 'contextTailRatio', group: 'craft', kind: 'int', label: '尾部窗口占比', unit: '%', def: 16, min: 0, step: 1 },
    { key: 'contextToolResultMaxChars', group: 'craft', kind: 'int', label: '工具结果折叠阈值', unit: '字符', def: 4000, min: 0, step: 500 },
    { key: 'contextCompactMaxReductionRatio', group: 'craft', kind: 'float', label: '收缩护栏比例', unit: '', def: 0.8, min: 0.1, step: 0.05 }
  ];
  var AL_COMPACT_MODE_OPTIONS = [
    { value: 'auto', label: 'auto（到点才压：超阈值或到间隔）' },
    { value: 'force', label: 'force（无条件压一次）' },
    { value: 'detect', label: 'detect（只报水位，不动历史）' }
  ];
  function alCompactFieldId(key) { return 'alCp' + key.charAt(0).toUpperCase() + key.slice(1); }
  // 一组压缩参数：横向两列排布（十来个数字框竖着堆会把弹窗撑到看不见底）。
  function alCompactGroupHTML(cfg, group, title) {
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
  function alNodeConfigTab(t, cfg, meta) {
    cfg = cfg || {};
    if (t === 'plan') {
      return '<div class="al-section-title">规划队列</div>' +
        alSelectField('alCfgPlanMode', '规划模式(mode)', AL_PLAN_MODE_OPTIONS, cfg.mode || '', '自动') +
        alNumberField('alCfgMaxSteps', '步骤数上限(maxSteps)', cfg.maxSteps > 0 ? cfg.maxSteps : 8, 1, 1) +
        '<div class="al-hint">清单可枚举、可核对是 Plan-and-Execute 的前提：步数上限过大会让模型一次写出一堆无法验证的「步骤」。</div>' +
        '<div class="al-hint">进度由本节点持有的「队列 + 游标」决定，下游分支请用「计划步骤(steps)」规则选边，不要再让模型自己数。</div>';
    }
    if (t === 'summarize') {
      return '<div class="al-section-title">观察压缩</div>' +
        alSelectField('alCfgSumMode', '摘要模式(mode)', [
          { value: 'once', label: 'once（只压缩上游这一份产出）' },
          { value: 'rolling', label: 'rolling（并入本轮既有摘要，越滚越精炼）' }
        ], cfg.mode || 'once') +
        alNumberField('alCfgMaxChars', '目标长度上限(maxChars)', cfg.maxChars > 0 ? cfg.maxChars : 800, 100, 100) +
        alTextareaField('alCfgFocus', '摘要口径(focus)', cfg.focus || '', 2) +
        '<div class="al-hint">上游产出不足 1200 字且非 rolling 时直接透传，不消耗一次模型调用。</div>';
    }
    if (t === 'compact') {
      return '<div class="al-section-title">压缩方式</div>' +
        alSelectField('alCfgCompactMode', '压缩方式(mode)', AL_COMPACT_MODE_OPTIONS, cfg.mode || 'auto') +
        '<div class="al-hint">auto：与模型节点每轮调用前的自动护栏是同一套判据（不挂本节点，自动压缩也照旧发生），只有「超阈值」或「到间隔且确有新增」才压。<br>' +
        'force：跳过冷却与判据、明确压一次，但仍受「最小可压 token 下限」保护——几十条消息的会话没有可压内容。<br>' +
        'detect：只报水位（当前估算 token / 触发阈值），判据成立也不动手，且不留任何轮次记账——自动压缩的节奏和没挂本节点时一模一样。</div>' +
        alCompactGroupHTML(cfg, 'gate', '触发条件（留空 = 继承全局）') +
        alCompactGroupHTML(cfg, 'craft', '压缩口径与护栏（留空 = 继承全局）') +
        '<div class="al-hint">本节点压的是「会话历史」而不是节点之间传的那份输出：上游产出仍原样流向下游，只是下游模型看到的消息变短了。想压某一份产出请用「观察摘要」节点。</div>' +
        '<div class="al-hint">压缩模式（fullreplace / headtail）与摘要器输入预算取全局配置；本节点填的每一项都会原样回显在运行报告的 effective 里，填了不生效即是缺陷。</div>';
    }
    if (t === 'repl') {
      return '<div class="al-section-title">常驻内核</div>' +
        alSelectField('alCfgKernel', '内核(kernel)', [
          { value: 'node', label: 'Node.js（vm 沙箱，跨轮共享变量）' },
          { value: 'python', label: 'Python（需本机 python3 可用）' }
        ], cfg.kernel || 'node') +
        alNumberField('alCfgTimeoutMs', '单次执行上限毫秒(timeoutMs)', cfg.timeoutMs > 0 ? cfg.timeoutMs : 30000, 1000, 1000) +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgWhole" ' + (cfg.wholeOutputAsCode ? 'checked' : '') + '> 把上游整段输出当代码（不找 ``` 围栏）</label></div>' +
        alSelectField('alCfgLang', '整段代码的语言(language)', [
          { value: '', label: '按内核设置' },
          { value: 'js', label: 'js / node' },
          { value: 'python', label: 'python' }
        ], cfg.language || '', '按内核设置') +
        '<div class="al-hint">超时或通信异常会强杀并重启内核，命名空间随之丢失。内核不是安全边界，只用于可信代码。</div>';
    }
    if (t === 'model') {
      return '<div class="al-section-title">多角色讨论与工具开关</div>' +
        '<div class="form-group"><label>讨论角色(speaker)</label><input id="alCfgSpeaker" class="input" type="text" value="' + esc(cfg.speaker || '') + '" placeholder="留空 = 普通单角色节点"></div>' +
        '<div class="al-hint">填上角色名（如 提案者 / 批评者）后，本节点每次发言会登记进讨论轮次，并把「上一位是谁、现在轮到你」注入模型上下文——同一画布上多个 model 节点各填一个名字即构成多角色讨论（架构 6）。</div>' +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgNoTools" ' + (cfg.tools && cfg.tools.enabled === false ? 'checked' : '') + '> 本节点禁用工具调用</label></div>' +
        '<div class="al-hint">CodeAct（架构 8）用：让模型只写代码、由 repl 节点执行，避免它退回逐个调用工具的老路。</div>';
    }
    // E2E 测试：三个真正被执行器消费的参数各配一格（留空 = 不发键 = 继承，与其余类型同一口径）。
    // 曾有「强制收敛文案让用户去调 maxIterations、面板上却压根没有这个输入」的假旋钮，见 e2e.go SkipReason。
    if (t === 'e2e') {
      var ms = meta || {};
      return '<div class="al-section-title">测试迭代与判定</div>' +
        alNumberField('alCfgE2EMaxIter', '迭代轮数上限(maxIterations)', cfg.maxIterations > 0 ? cfg.maxIterations : '', 1, 1, '留空 = 继承运行期配置') +
        alNumberField('alCfgE2ETimeoutMs', '单条 spec 执行上限毫秒(timeoutMs)', cfg.timeoutMs > 0 ? cfg.timeoutMs : '', 1000, 1000, '留空 = 继承默认 120000') +
        alNumberField('alCfgE2EPassScore', '通过分数线(0-100)', ms.passScore > 0 ? ms.passScore : '', 0, 1, '0 = 完全听模型判定') +
        '<div class="al-hint">达到迭代上限会强制收敛（记 skipped + pass=true，防测试自环空转）——测试反复不过时先看 issues 再考虑调大上限，而不是无脑加轮数。spec 上限过小会让复杂用例永远跑不完，并被当成基础设施问题跳过，比失败更危险。</div>' +
        '<div class="al-hint">分数线与判定节点同一列（passScore）：模型虽判通过但分数不达标仍算不通过，驱动分支回环重生成。</div>';
    }
    return '';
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
    } else if (t === 'compact') {
      o.mode = val(m, 'alCfgCompactMode') || 'auto';
      AL_COMPACT_FIELDS.forEach(function (f) {
        var raw = val(m, alCompactFieldId(f.key)).trim();
        // 留空必须整个键不发：发 0 会把「继承全局」变成「关掉这道护栏」（如 tokenBudget=0 = 压缩总开关关闭）。
        if (raw === '') { delete o[f.key]; return; }
        var n = f.kind === 'float' ? parseFloat(raw) : parseInt(raw, 10);
        if (isNaN(n)) { delete o[f.key]; return; }
        o[f.key] = n;
      });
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
      // 把「没填」写成 0 后端也当未配置回落，但发一个显式 0 会让面板分不清两种意图。
      var eMax = parseInt(val(m, 'alCfgE2EMaxIter'), 10);
      if (!isNaN(eMax) && eMax > 0) o.maxIterations = eMax; else delete o.maxIterations;
      var eTo = parseInt(val(m, 'alCfgE2ETimeoutMs'), 10);
      if (!isNaN(eTo) && eTo > 0) o.timeoutMs = eTo; else delete o.timeoutMs;
    }
    return o;
  }

  function alOpenNodeModal(preset, pos) {
    var editing = !!(preset && preset.id);
    var n = preset || {};
    var w = (typeof S !== 'undefined' && S && S.worker) ? S.worker : null;
    var workerConfig = alSafeObj((w && (w.config || w.worker_config)) || {});
    if (!editing) {
      // 新建节点：模型/工具/技能/MCP/运行参数、以及判定的审查模型统一继承 worker 配置；
      // 仅保留系统提示词/工作模式作为可选覆写。
      if (w) {
        if (!n.workSystemPrompt) n.workSystemPrompt = w.systemPrompt || '';
        if (!n.workMode) n.workMode = w.mode || '';
      }
    }
    var type = n.type || 'model';
    var workCfgObj = alSafeObj(n.workConfig);
    // E2E 测试节点默认使用工具白名单：首次编辑/新建且未配置 tools 时，自动选中 E2E 默认工具集。
    if (type === 'e2e' && (!workCfgObj.tools || Object.keys(workCfgObj.tools).length === 0)) {
      workCfgObj.tools = { enabled: true, selected: AL_E2E_DEFAULT_TOOLS.slice() };
    }
    var branchCondObj = alSafeObj(n.branchCond);
    var allNodes = (_alLoop && _alLoop.nodes) || [];

    var typeSel = '<div class="form-group"><label>节点类型</label><select id="alNodeType" class="input">';
    AL_PALETTE.forEach(function (t) { typeSel += '<option value="' + t + '"' + (t === type ? ' selected' : '') + '>' + alNodeLabel(t) + '</option>'; });
    typeSel += '</select></div>';
    var commonTab = typeSel + alTextareaField('alNodeTask', '任务说明(taskDesc)', n.taskDesc || '', 2);

    var roleTab =
      '<div class="al-section-title">角色与提示词</div>' +
      '<div class="al-hint">模型 / 工具 / 技能 / MCP / 运行参数统一继承 worker 配置，不在节点单独配置。</div>' +
      alTextareaField('alWorkSystemPrompt', '系统提示词覆写(workSystemPrompt)', n.workSystemPrompt || '', 2) +
      alSelectField('alWorkMode', '工作模式(workMode)', AL_WORK_MODE_OPTIONS, n.workMode || '', '继承 worker 默认');

    var judgeTab =
      '<div class="al-section-title">判定阈值</div>' +
      alNumberField('alPassScore', '通过分数线(0-100)', n.passScore || 0, 0, 1) +
      '<div class="al-hint">0 表示完全听模型判定；>0 时模型虽判通过但分数不达标仍判不通过，驱动分支回环重生成。</div>' +
      '<div class="form-group"><label class="switch"><input type="checkbox" id="alEnableReflect" ' + (n.enableReflect ? 'checked' : '') + '> 启用二次校验（基于 worker 模型复核）</label></div>' +
      '<div class="al-hint">判定与模型 / 工具节点一样统一使用 worker 现行模型（原「反思模型」独立配置已移除）；勾选下面开关后，审查提示词取本节点的反思配置（创建时从 worker 拷贝的快照，之后不随 worker 漂移）。</div>';

    var branchTab = alBranchCondFields(branchCondObj, allNodes, type);
    // 节点专属 workConfig（切类型时由 updateTabs 重绘，见 #alNodeCfg）。
    // meta 带 passScore：它不在 workConfig 里而是节点的独立列，e2e 的「配置」Tab 要回显它。
    var nodeMeta = { passScore: n.passScore || 0 };
    var configTab = '<div id="alNodeCfg">' + alNodeConfigTab(type, workCfgObj, nodeMeta) + '</div>';

    // 能力标签页：E2E 测试节点支持节点级工具 / 技能 / MCP 筛选。
    var capabilityTab =
      '<div class="al-section-title">节点级能力配置</div>' +
      '<div class="al-hint">以下工具 / 技能 / MCP 仅对本 E2E 测试节点生效；未声明的能力继承 worker 配置。</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">工具</div>' + alWorkConfigFields('param', null) + '</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">技能</div>' + alWorkConfigFields('skill', 'skill') + '</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">MCP</div>' + alWorkConfigFields('mcp', 'mcp') + '</div>';

    // 测试面板：已保存的节点可直接运行单节点测试，查看「提交了什么 / 返回了什么 / 流入下个节点什么」。
    var testTab =
      '<div class="al-test-box">' +
      (editing
        ? '<div class="form-group"><label>测试任务（task）</label>' +
          '<textarea id="alTestTask" class="input" rows="2" placeholder="输入一段测试任务，点击运行后从画布入口沿真实路由跑到本节点（不落库）"></textarea></div>' +
          '<button class="btn primary" id="alTestRun" type="button">运行测试</button>'
        : '<div class="al-test-hint">请先保存节点后再测试（测试需要节点已落库）。</div>') +
      '<div id="alTestResult" class="al-test-result"></div>' +
      '</div>';

    var tabs = [
      { id: 'basic', label: '基础', html: commonTab, active: true },
      { id: 'role', label: '角色', html: roleTab },
      { id: 'config', label: '配置', html: configTab },
      { id: 'capability', label: '能力', html: capabilityTab },
      { id: 'judge', label: '判定', html: judgeTab },
      { id: 'branch', label: type === 'intent' ? '意图分流' : '分支', html: branchTab },
      { id: 'help', label: '帮助', html: '<div id="alNodeHelp"></div>' },
      { id: 'test', label: '测试', html: testTab }
    ];

    var body = alTabsHTML(tabs);
    var m = alMakeModal(editing ? '编辑节点' : '新建节点', body, '保存');
    m.overlay.classList.add('rf-node-modal');
    alBindTabs(m);
    alBindNumberSteppers(m);
    alBindBranchCond(m, allNodes, type);
    m._workConfigOriginal = workCfgObj;
    alBindWorkConfig(m, workCfgObj, 'param', null);
    alBindWorkConfig(m, workCfgObj, 'skill', 'skill');
    alBindWorkConfig(m, workCfgObj, 'mcp', 'mcp');

    function updateTabs() {
      var t = m.body.querySelector('#alNodeType').value;
      var show = { basic: true, help: true, test: true };
      // 模型/工具/E2E/意图分流节点保留「角色」Tab（系统提示词/工作模式可选覆写）；
      // E2E 测试节点额外保留「能力」Tab，可单独配置本节点可见的工具 / 技能 / MCP。
      if (t === 'model' || t === 'tools' || t === 'e2e' || t === 'intent') {
        show.role = true;
      }
      // 「配置」Tab：见 AL_CONFIG_TAB_TYPES（名单与保存路径共用同一份，漏一项 = 面板填了不落库）。
      if (AL_CONFIG_TAB_TYPES.indexOf(t) >= 0) {
        show.config = true;
        var cfgEl = m.body.querySelector('#alNodeCfg');
        if (cfgEl) cfgEl.innerHTML = alNodeConfigTab(t, t === type ? workCfgObj : {}, nodeMeta);
      }
      if (t === 'e2e') {
        show.capability = true;
      }
      if (t === 'judge' || t === 'validate') {
        show.judge = true;
      } else if (t === 'branch' || t === 'intent') {
        show.branch = true;
      }
      // 切换类型时同步规则区的标题与提示（intent 节点按「意图规则」口径说明）。
      var isIntent = (t === 'intent');
      var rTitle = m.body.querySelector('#alRulesTitle');
      if (rTitle) rTitle.textContent = isIntent ? '意图规则（按顺序匹配首条）' : '分支规则（按顺序匹配首条）';
      var rHint = m.body.querySelector('#alRulesHint');
      if (rHint) rHint.textContent = isIntent ? AL_RULE_HINT_INTENT : AL_RULE_HINT_BRANCH;
      m.body.querySelectorAll('.al-tab').forEach(function (tab) {
        var id = tab.getAttribute('data-tab');
        tab.classList.toggle('hidden', !show[id]);
      });
      // 帮助 Tab 随节点类型刷新内容。
      var helpEl = m.body.querySelector('#alNodeHelp');
      if (helpEl) { helpEl.innerHTML = renderNodeHelp(t); }
      var activeTab = m.body.querySelector('.al-tab.active');
      if (activeTab && activeTab.classList.contains('hidden')) {
        var firstVisible = m.body.querySelector('.al-tab:not(.hidden)');
        if (firstVisible) {
          var id2 = firstVisible.getAttribute('data-tab');
          m.body.querySelectorAll('.al-tab').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab') === id2); });
          m.body.querySelectorAll('.al-tab-content').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab-panel') === id2); });
        }
      }
    }
    m.body.querySelector('#alNodeType').addEventListener('change', updateTabs);
    updateTabs();

    // 测试 Tab：运行单节点测试，查看「提交/返回/流入」三组 I/O。仅编辑已落库节点时按钮存在。
    var testRunBtn = m.body.querySelector('#alTestRun');
    if (testRunBtn) {
      testRunBtn.addEventListener('click', function () {
        var taskEl = m.body.querySelector('#alTestTask');
        var task = taskEl ? taskEl.value.trim() : '';
        if (!task) { toast('请先填写测试任务', 'warn'); return; }
        var resultEl = m.body.querySelector('#alTestResult');
        resultEl.innerHTML = '<div class="al-test-loading">测试运行中（不落库，仅追踪 I/O）…</div>';
        testRunBtn.disabled = true;
        api('POST', alBase() + '/nodes/' + encodeURIComponent(n.id) + '/test', { task: task })
          .then(function (res) {
            resultEl.innerHTML = renderTestResult(res);
          })
          .catch(function (e) {
            resultEl.innerHTML = '<div class="al-test-err">' + esc((e && e.message) || '测试失败') + '</div>';
          })
          .finally(function () { testRunBtn.disabled = false; });
      });
    }

    m.saveBtn.addEventListener('click', function () {
      var t = m.body.querySelector('#alNodeType').value;
      var payload = { type: t, taskDesc: val(m, 'alNodeTask') };
      if (pos) { payload.posX = pos.posX; payload.posY = pos.posY; }
      // 仅发送本节点类型实际消费过的字段。
      // 模型/工具节点：系统提示词/工作模式可选覆写，能力统一继承 worker。
      // E2E 测试节点：额外支持节点级能力配置（tools/skills/mcp 白名单/黑名单）。
      if (t === 'model' || t === 'tools' || t === 'e2e' || t === 'intent') {
        payload.workSystemPrompt = val(m, 'alWorkSystemPrompt');
        payload.workMode = val(m, 'alWorkMode');
      }
      if (t === 'e2e') {
        // E2E 的 workConfig 有两个来源：「能力」Tab 的工具/技能/MCP 白名单与「配置」Tab 的三个旋钮，
        // 必须以 alReadWorkConfig 为底再叠加读回——两条先后赋值会让前一个 Tab 填的东西静默消失。
        payload.workConfig = alReadNodeConfig(m, t, alReadWorkConfig(m));
      } else if (AL_CONFIG_TAB_TYPES.indexOf(t) >= 0) {
        payload.workConfig = alReadNodeConfig(m, t, workCfgObj);
      }
      if (t === 'judge' || t === 'validate') {
        payload.passScore = parseInt(val(m, 'alPassScore'), 10) || 0;
        var enableReflectEl = m.body.querySelector('#alEnableReflect');
        payload.enableReflect = enableReflectEl ? enableReflectEl.checked : false;
      } else if (t === 'e2e') {
        // passScore 与判定节点同一列（applyPassScore 在 e2e 的两条判定路径上都会读它）。
        payload.passScore = parseInt(val(m, 'alCfgE2EPassScore'), 10) || 0;
      } else if (t === 'branch' || t === 'intent') {
        payload.branchCond = JSON.stringify(alReadBranchCond(m));
      }
      var req;
      if (editing) req = api('PUT', alBase() + '/nodes/' + encodeURIComponent(n.id), payload);
      else req = api('POST', alBase() + '/nodes', payload);
      req.then(function () { m.close(); reloadAfterEdit(); }).catch(function (e) { toast((e && e.message) || '保存节点失败', 'err'); });
    });
    setTimeout(function () { var el = m.body.querySelector('#alNodeTask'); if (el) el.focus(); }, 30);
  }

  function reloadAfterEdit() {
    // 画布若开着，立即重载重绘（否则新建/编辑节点后画布不刷新，要重开才能看到）。
    if (typeof _alCanvasReload === 'function') { _alCanvasReload(); }
    loadAgentLoopRuns().catch(function () {});
  }

  // ---------- 运行 ----------
  // 注意：alRunLoop/alPollRun 是顶层函数（window.openAgentLoopRun 也会调用），
  // 但运行时高亮/状态都依赖画布弹窗内的闭包函数。通过 _alCtx 桥接，避免直接引用闭包作用域。
