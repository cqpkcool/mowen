  // ============================================================ Function Graph（2026-11-09）
  // 「更多 → 自动化」下与工作流并列的模块。面板 #modalFunctionGraph（index.html/01i），
  // 开合走 12f 的 WORK_TABS，样式在 style.css/36-function-graph.css。
  //
  // 这一片只做四件事：① 三级树（配置 / 能力 / 工具，叶子可拖进画布）；② 节点画布与连线；
  // ③ 节点参数检视与拓扑执行；④ 函数打包与工程导入导出。
  // 画布存档：2026-11-11 起迁到服务端 SQLite（左栏「我的画布」目录 + 画布树），不再用 localStorage
  // 主存档（用户裁定「彻底不用 localStorage」）。整图（图 + 函数 + 设置）随「保存」落服务端，
  // 保存时弹输入框录入名称。后端既有 + 新增出口：
  //   GET  /api/tools              工具清单（factory 挂的全局注册表）
  //   POST /api/tools/execute      逐步测试时真执行一次工具（能力自检同一枚）
  //   POST /api/ai/fgraph/generate 用 function calling 造一枚函数定义（ok=false 时本地兜底）
  //   POST /api/ai/fgraph/llm     LLM 节点：系统角色 + 提示词（含上游产出）单轮对话
  //   GET  /api/ai/fgraph/tree    目录 + 画布树
  //   POST /api/ai/fgraph/folder  新建/改名目录
  //   POST /api/ai/fgraph/save    保存画布（含整图 JSON）
  //   GET  /api/ai/fgraph/load    按 id 拉画布正文
  //   DELETE /api/ai/fgraph/delete 删除目录（级联）或画布
  // 参数 JSON 预览直接调 16y 的 wfJsonExplorer —— jsonflow 那棵数据浏览器，不另造第二套皮。

  var fgState = {
    functions: [], tools: [], settings: { modelId: '', simulate: true },
    graph: { nodes: [], edges: [] }, sel: null
  };
  // 首帧四层全收起（2026-11-11 用户裁定：整棵树换成「工具测试」那样扁行树，
  // 打开先看见分类名，不预先撑开任何一支）；展开态只在用户点三角时切换。
  // 搜索时 fgTreeHtml 里强制全展开，但不写这份记忆 —— 清空搜索框要回到原样。
  // 2026-11-11 用户裁定「彻底不用 localStorage」：展开态仅存活于本次会话内存，
  // 刷新页面后回到全收起（画布存档走服务端 /api/ai/fgraph/*，与树的展开态无关）。
  var fgTreeOpen = {};
  var fgToolsLoaded = false;
  var fgPresetDlg = null;   // 模板库弹窗句柄：点「载入画布」先关窗再换图。

  function fgUid(p) { return p + '_' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6); }
  function fgSave() {
    // 服务端存档（2026-11-11）：不再写 localStorage（用户裁定「彻底不用 localStorage」）。
    // 这里只标脏——整图真正落盘发生在点「保存」时，由 fgSaveCanvas 走 /api/ai/fgraph/save。
    fgMarkDirty();
  }
  // 存档已迁到服务端（用户裁定「彻底不用 localStorage」）：打开面板由 fgLoadCanvasTree 拉
  // 「我的画布」树，点击某张画布才由 fgOpenCanvas 载入。旧 fgLoad 空壳已删（零引用死代码）。
  function fgNode(id) {
    for (var i = 0; i < fgState.graph.nodes.length; i++) {
      if (fgState.graph.nodes[i].id === id) return fgState.graph.nodes[i];
    }
    return null;
  }
  function fgFunction(id) {
    for (var i = 0; i < fgState.functions.length; i++) {
      if (fgState.functions[i].id === id) return fgState.functions[i];
    }
    return null;
  }
  function fgTool(name) {
    for (var i = 0; i < fgState.tools.length; i++) {
      if (fgState.tools[i].name === name) return fgState.tools[i];
    }
    return null;
  }
  function fgStatus(text) {
    var e = document.getElementById('fgStatus');
    if (e) e.textContent = text;
  }
  function fgCount(text) {
    var e = document.getElementById('fgCount');
    if (e) e.textContent = text || '';
  }

  /* ---------- 菜单入口与工具清单 ---------- */
  function fgOpen() {
    closeTsMenu();
    workTabOpen('fgraph');
  }
  function fgOnShow() {
    fgRenderAll();
    fgFitView();   // 打开面板时把当前整图框进视口（视图变换，不动节点坐标）
    if (!fgToolsLoaded) fgLoadTools();
    fgLoadCanvasTree();
    fgUpdateSaveHint();
  }
  function fgFallbackTools() {
    return [
      { name: 'echo', group: 'builtin', description: '原样回显一段文本', parameters: { type: 'object', properties: { text: { type: 'string', description: '要回显的文本' } } } },
      { name: 'string_upper', group: 'builtin', description: '把文本转成大写', parameters: { type: 'object', properties: { text: { type: 'string', description: '输入文本' } } } },
      { name: 'json_pick', group: 'builtin', description: '从 JSON 文本里取一个字段', parameters: { type: 'object', properties: { text: { type: 'string', description: 'JSON 文本' }, key: { type: 'string', description: '字段名' } } } }
    ];
  }
  function fgLoadTools() {
    return api('GET', '/api/tools').then(function (d) {
      var list = d && d.tools ? d.tools : [];
      fgState.tools = list.length ? list : fgFallbackTools();
      fgToolsLoaded = true;
      fgStatus(list.length ? '工具 ' + list.length + ' 枚（来自全局注册表）' : '注册表为空，已用内置演示工具');
      fgRenderTree(); fgRenderInspector(); fgUpdateCount();
    }).catch(function () {
      fgState.tools = fgFallbackTools();
      fgToolsLoaded = true;
      fgStatus('工具清单读不到，已用内置演示工具');
      fgRenderTree(); fgUpdateCount();
    });
  }
  /** 工具参数形状不统一：注册表给的是 JSON Schema，也有历史工具给数组。两边都收成 [{name}]。 */
  function fgParamNames(tool) {
    var out = [], p = tool && tool.parameters, i;
    if (Array.isArray(p)) {
      for (i = 0; i < p.length; i++) if (p[i] && p[i].name) out.push(p[i].name);
    } else if (p && p.properties) {
      for (var k in p.properties) if (Object.prototype.hasOwnProperty.call(p.properties, k)) out.push(k);
    }
    return out;
  }
  /** 取工具入参的中文说明（/api/tools 的 JSON Schema），节点属性窗据此提示，免得只看到英文 key。 */
  function fgParamDesc(tool, name) {
    var p = tool && tool.parameters, i;
    if (Array.isArray(p)) {
      for (i = 0; i < p.length; i++) if (p[i] && p[i].name === name && p[i].description) return p[i].description;
      return '';
    }
    var prop = p && p.properties ? p.properties[name] : null;
    return prop && prop.description ? prop.description : '';
  }

  /* fgHelpDialog 已挪到 17-function-graph-extra.js 的 ⑧ 段：主片要守住 1000 行红线。 */

  /* ---------- 内置模板：模板库弹窗 + 整图载入 ---------- */
  function fgPresetDialog() {
    fgPresetCat = '';   // 每次打开回到「全部」，别把上回的筛选带进来。
    var html = '<div class="fg-preset-list">' +
      fgPresetGroups().map(function (g) {
        return '<div class="fg-preset-sec"><div class="fg-preset-h">' + esc(g.label) + ' · ' + g.items.length + ' 张</div>' +
          '<div class="fg-preset-grid">' + g.items.map(function (p) { return fgPresetCardHtml(p, g.key); }).join('') +
          '</div></div>';
      }).join('') +
      '<div class="fg-preset-none" hidden>没有匹配的模板，换个关键词或点「全部」。</div></div>';
    fgPresetDlg = fgDialog('Function Graph · 内置模板（' + FG_PRESETS.length + ' 张）', 760,
      fgPresetToolsHtml() + html);
    var close = document.createElement('button');
    close.className = 'btn ghost'; close.type = 'button'; close.id = 'fgPresetClose'; close.textContent = '关闭';
    close.addEventListener('click', function () { fgPresetDlg.close(); fgPresetDlg = null; });
    fgPresetDlg.foot.appendChild(close);
  }
  /** 载入＝整张替换当前画布。画布非空时先弹确认，别让人白搭的图一键没了。 */
  function fgLoadPreset(id) {
    var p = fgPresetById(id);
    if (!p) { toast('模板不存在', 'warn'); return; }
    var apply = function () {
      fgState.graph = fgPresetGraph(p);
      // 载入即选中入口格（2026-11-22：不再自动弹属性窗，只有点「✎ 点击编辑属性」才弹）。
      var first = null;
      for (var i = 0; i < fgState.graph.nodes.length; i++) {
        if (fgState.graph.nodes[i].kind === 'input') { first = fgState.graph.nodes[i]; break; }
      }
      fgState.sel = first ? first.id : null;
      fgSave(); fgRenderAll(); fgFitView();
      fgStatus('已载入「' + p.name + '」：' + p.desc + ' · 把示例路径换成实际值再点「▶ 运行测试」（默认离线模拟）');
      toast('已载入模板：' + p.name, 'ok');
    };
    if (!fgState.graph.nodes.length) { apply(); return; }
    fgConfirmReplace(p.name, apply);
  }
  function fgConfirmReplace(name, onOk) {
    var d = fgDialog('载入内置模板', 420,
      '<div class="fg-help"><p>当前画布会被「' + esc(name) + '」整张替换。要保留现有图，先点「导出工程」。</p></div>');
    var no = document.createElement('button');
    no.className = 'btn ghost'; no.type = 'button'; no.textContent = '取消';
    no.addEventListener('click', function () { d.close(); });
    var yes = document.createElement('button');
    yes.className = 'btn primary'; yes.type = 'button'; yes.id = 'fgReplaceOk'; yes.textContent = '替换并载入';
    yes.addEventListener('click', function () { d.close(); onOk(); });
    d.foot.appendChild(no); d.foot.appendChild(yes);
  }

  /* fgAiGenDialog 已挪到 17-function-graph-extra.js 的 ⑧ 段，逻辑一字未改。 */
  /** 前端再兜一层：后端有 20s 硬超时，但代理/断网时 fetch 可能连响应都等不到。 */
  function fgWithGuard(call, ms) {
    return new Promise(function (resolve, reject) {
      var t = setTimeout(function () {
        var e = new Error('模型响应超时，已退回本地生成'); e.fgTimeout = true; reject(e);
      }, ms);
      call.then(function (v) { clearTimeout(t); resolve(v); },
        function (e) { clearTimeout(t); reject(e); });
    });
  }
  function fgGenerate(desc) {
    var names = [];
    for (var i = 0; i < fgState.tools.length; i++) names.push(fgState.tools[i].name);
    // 比后端 fgraphChatBudget 略长，让后端那条更具体的 cause 优先到达。
    return fgWithGuard(api('POST', '/api/ai/fgraph/generate', {
      description: desc, modelId: fgState.settings.modelId || '', toolNames: names
    }), 25000).then(function (d) {
      if (d && d.ok && d.function) return { fn: fgNormalizeFunction(d.function, desc), cause: '' };
      return { fn: fgHeuristicFunction(desc), cause: (d && d.cause) || '模型未交出定义' };
    }).catch(function (e) {
      return { fn: fgHeuristicFunction(desc), cause: (e && e.fgTimeout) ? e.message : '生成接口不可用' };
    });
  }
  /** 服务端已归一过，这里只补一个本地 id，并挡住空壳。 */
  function fgNormalizeFunction(raw, desc) {
    var steps = Array.isArray(raw.steps) ? raw.steps : [];
    var params = Array.isArray(raw.parameters) ? raw.parameters : [];
    var name = String(raw.name || '').trim() || fgHeuristicName(desc);
    return {
      id: fgUid('fn'), name: name,
      description: String(raw.description || desc || '').trim(),
      parameters: params, steps: steps
    };
  }
  function fgHeuristicName(desc) {
    var t = (desc || '').replace(/[^a-zA-Z0-9\u4e00-\u9fa5 ]/g, ' ').trim();
    var hit = /(天气|weather)/i.test(t) ? 'fetch_weather' : /(股价|股票|stock)/i.test(t) ? 'fetch_stock' :
      /(搜索|search)/i.test(t) ? 'search_text' : /(翻译|translate)/i.test(t) ? 'translate_text' : 'run_task';
    return hit;
  }
  function fgHeuristicFunction(desc) {
    var tool = fgState.tools.length ? fgState.tools[0].name : 'echo';
    var arg = fgParamNames(fgTool(tool))[0] || 'text';
    var args = {}; args[arg] = '${input.text}';
    return {
      id: fgUid('fn'), name: fgHeuristicName(desc),
      description: (desc || '').slice(0, 80),
      parameters: [{ name: 'text', type: 'string', description: '入口文本', required: true }],
      steps: [{ tool: tool, args: args }]
    };
  }
  function fgRegisterFunction(fn) {
    for (var i = 0; i < fgState.functions.length; i++) {
      if (fgState.functions[i].name === fn.name) { fgState.functions[i] = fn; fgSave(); return fn; }
    }
    fgState.functions.push(fn); fgSave(); return fn;
  }

  /* ---------- 三级树 ---------- */
  /** 工具分类口径直接复用 14c「大类 → 细分组」那棵树（同一主 IIFE，14c 排在 17 前拼合）：
      不另抄一份分类表，免得能力自检面板新挂一族工具、这边就漂移。
      toolFineGroup 把 doc_proc / media_doc / ps / nuphus 这类混装 group 拆细，
      toolTreeParentOf 再归到「文档与办公 / 浏览器 / 运行与计划」等大类，未知族落「其它」。 */
  function fgToolClass(t) {
    var fine = typeof toolFineGroup === 'function' ? toolFineGroup(t) : (t.group || 'misc');
    var par = typeof toolTreeParentOf === 'function' ? toolTreeParentOf(fine) : null;
    var labels = typeof TOOL_TREE_GROUP_LABELS !== 'undefined' ? TOOL_TREE_GROUP_LABELS : {};
    var plain = typeof GROUP_LABELS !== 'undefined' ? GROUP_LABELS : {};
    return {
      cat: par ? par.key : 'other',
      catLabel: par ? par.label : '其它',
      fine: fine,
      fineLabel: labels[fine] || plain[fine] || fine
    };
  }
  /** 按 TOOL_TREE 的大类顺序分桶，桶内再按细分组收拢；只返回真的有工具的桶。
      组内工具按名字排，123 枚平铺时靠肉眼找工具的日子到此为止。 */
  function fgToolBuckets(tools) {
    var cats = typeof TOOL_TREE !== 'undefined' ? TOOL_TREE : [];
    var byCat = {}, out = [], i, t, cl, b;
    for (i = 0; i < tools.length; i++) {
      t = tools[i]; cl = fgToolClass(t); b = byCat[cl.cat];
      if (!b) { b = byCat[cl.cat] = { key: cl.cat, label: cl.catLabel, subs: {}, subOrder: [], total: 0 }; }
      b.total++;
      if (!b.subs[cl.fine]) {
        b.subs[cl.fine] = { key: cl.fine, label: cl.fineLabel, items: [] };
        b.subOrder.push(cl.fine);
      }
      b.subs[cl.fine].items.push(t);
    }
    for (i = 0; i < cats.length; i++) if (byCat[cats[i].key]) { out.push(byCat[cats[i].key]); delete byCat[cats[i].key]; }
    for (var k in byCat) if (Object.prototype.hasOwnProperty.call(byCat, k)) out.push(byCat[k]);
    for (i = 0; i < out.length; i++) {
      for (var j = 0; j < out[i].subOrder.length; j++) {
        out[i].subs[out[i].subOrder[j]].items.sort(function (a, z) {
          return String(a.name || '').localeCompare(String(z.name || ''));
        });
      }
    }
    return out;
  }
  /** 扁行树的三枚构件（2026-11-11 对齐「工具测试」页签那套）：
      三角直接取 01-util 的 CARET_SVG、分类彩色图标取 01c 的 mowenToolCatIcon /
      mowenToolLeafIcon —— 形状、着色、尺寸类名都只有一处出处，这里只负责塞进 FG 的行里。 */
  function fgCaret(isOpen) {
    return '<span class="fg-arrow' + (isOpen ? ' fg-open' : '') + '">' +
      (typeof CARET_SVG !== 'undefined' ? CARET_SVG : '▸') + '</span>';
  }
  function fgCatIcon(key, small) {
    return typeof mowenToolCatIcon === 'function' ? mowenToolCatIcon(key, small) : '';
  }
  function fgLeafIcon() {
    return typeof mowenToolLeafIcon === 'function' ? mowenToolLeafIcon() : '';
  }
  function fgTreeHtml() {
    var q = ((document.getElementById('fgSearch') || {}).value || '').trim().toLowerCase();
    var searching = !!q;
    function hit(s) { return !q || String(s || '').toLowerCase().indexOf(q) >= 0; }
    function open(key) { return searching ? true : !!fgTreeOpen[key]; }
    /** 行 = 三角 + 彩色分类图标 + 粗体名 + 灰计数；缩进与行形状全在 style.css/36。
        iconKey 缺省时拿 key 去 01c 表查（顶层四枚已登记为 fg_cfg / fg_cap / fg_tool / fg_preset）。 */
    function parent(key, label, inner, cnt, iconKey) {
      var on = open(key);
      return '<div class="fg-parent">' +
        '<div class="fg-parent-row" data-fg-parent-row="' + key + '">' + fgCaret(on) +
        '<span class="fg-ico">' + fgCatIcon(iconKey || 'fg_' + key) + '</span>' +
        '<span class="fg-row-name">' + label + '</span><span class="fg-cnt">' + cnt + '</span></div>' +
        '<div class="fg-children"' + (on ? '' : ' hidden') + '>' + inner + '</div></div>';
    }
    function group(key, label, inner, cnt, iconKey) {
      var on = open(key);
      // 8 大类是这一屏的主角：图标用大号（与工具测试的 parent 同款）；
      // 配置 / 能力 / 模板那些二级组仍用小一号，别跟大类抢视觉。
      var small = key.indexOf('toolcat_') !== 0;
      return '<div class="fg-group">' +
        '<div class="fg-group-row" data-fg-group-row="' + key + '">' + fgCaret(on) +
        '<span class="fg-ico">' + fgCatIcon(iconKey || key, small) + '</span>' +
        '<span class="fg-row-name">' + label + '</span>' +
        (cnt != null ? '<span class="fg-cnt">' + cnt + '</span>' : '') + '</div>' +
        '<div class="fg-children"' + (on ? '' : ' hidden') + '>' + inner + '</div></div>';
    }
    function leaf(kind, ref, ico, name, desc, extra) {
      return '<div class="fg-leaf" draggable="true" data-fg-add="' + kind + '" data-fg-ref="' + esc(ref) +
        '" title="' + esc(name + ' · ' + desc) + '">' +
        '<span class="fg-arrow fg-arrow-leaf"></span>' +
        '<span class="fg-ico">' + (fgLeafIcon() || ico) + '</span>' +
        '<span class="fg-body"><span class="fg-name">' + esc(name) +
        '</span><span class="fg-desc">' + esc(desc) + '</span></span>' + (extra || '') + '</div>';
    }
    var cfg = '<div class="fg-cfg"><label class="fg-cfg-label">模型 ID</label>' +
      '<input class="fg-cfg-input" type="text" data-fg-cfg="modelId" value="' + esc(fgState.settings.modelId || '') + '" placeholder="留空＝全局默认"></div>' +
      '<div class="fg-cfg"><label class="fg-cfg-label">离线模拟</label>' +
      '<input class="fg-cfg-check" type="checkbox" data-fg-cfg="simulate"' + (fgState.settings.simulate ? ' checked' : '') + '></div>';
    var cfgCount = 2;
    var fns = fgState.functions.filter(function (f) { return hit(f.name + ' ' + f.description); });
    var fnHtml = fns.length ? fns.map(function (f) {
      return leaf('func', f.id, 'ƒ', f.name, (f.description || '').slice(0, 40),
        '<button class="fg-leaf-btn" type="button" data-fg-pack="' + esc(f.id) + '" title="打包该函数">⤓</button>');
    }).join('') : '<div class="fg-empty-note">还没有函数，点「✨ AI 生成函数」。</div>';
    // 分类名也参与搜索：搜「浏览器」应当把整族工具带出来，而不是零结果。
    var tools = fgState.tools.filter(function (t) {
      var cl = fgToolClass(t);
      return hit(t.name + ' ' + t.description + ' ' + cl.catLabel + ' ' + cl.fineLabel);
    });
    var toolHtml = fgToolBuckets(tools).map(function (b) {
      var inner = b.subOrder.map(function (sk) {
        var s = b.subs[sk];
        // 只有一个细分组时别再重复一行组名；多族混装的大类才用浅色小标题隔开。
        var head = b.subOrder.length > 1
          ? '<div class="fg-subhead"><span>' + esc(s.label) + '</span><span class="fg-subhead-cnt">' + s.items.length + '</span></div>'
          : '';
        return head + s.items.map(function (t) {
          return leaf('tool', t.name, '⚙', t.name, (t.description || '').slice(0, 40));
        }).join('');
      }).join('');
      // 第 5 参把 TOOL_TREE 的大类键交给 01c 的彩色图标表，别让 8 大类落成「其它」灰图标。
      return group('toolcat_' + b.key, b.label, inner, b.total, b.key);
    }).join('') || '<div class="fg-empty-note">没有匹配的工具。</div>';
    var presetMatched = 0;
    var presetHtml = fgPresetGroups().map(function (g) {
      var items = g.items.filter(function (p) { return hit(p.name + ' ' + p.desc + ' ' + g.label); });
      presetMatched += items.length;
      return group(g.key, g.label, items.length ? items.map(function (p) {
        var d = String(p.desc || '').slice(0, 40);
        return '<div class="fg-leaf fg-preset-leaf" data-fg-preset="' + esc(p.id) +
          '" title="' + esc(p.name + ' · ' + d) + '">' +
          '<span class="fg-arrow fg-arrow-leaf"></span>' +
          '<span class="fg-ico">' + fgLeafIcon() + '</span>' +
          '<span class="fg-body"><span class="fg-name">' + esc(p.name) +
          '</span><span class="fg-desc">' + esc(d) + '</span></span></div>';
      }).join('') : '<div class="fg-empty-note">没有匹配的模板。</div>', g.items.length, 'fg_preset');
    }).join('');
    return parent('cfg', '配置', group('cfg_model', '模型接入', cfg, null, 'fg_cfg'), cfgCount) +
      parent('cap', '能力', group('cap_fn', '自定义函数', fnHtml, fns.length, 'fg_cap') +
        group('cap_llm', '大模型节点', fgLlmLeavesHtml(), FG_LLM_ROLES.length, 'fg_cap') +
        group('cap_cond', '条件分支', fgCondLeavesHtml(), FG_COND_ROLES.length, 'fg_cap'),
        fns.length + FG_LLM_ROLES.length + FG_COND_ROLES.length) +
      parent('tool', '工具', toolHtml, tools.length) +
      parent('preset', '模板', presetHtml, presetMatched);
  }
  function fgRenderTree() {
    var box = document.getElementById('fgTree');
    if (!box) return;
    box.innerHTML = fgTreeHtml();
  }

  /* ---------- 画布 ---------- */
  /** 点工具栏连续加节点时的默认落点：三列网格 + 避让，别让新格压在旧格上。
      节点宽 172、高约 60，原来的 22/18 步进必然叠成一摞。拖入的落点由调用方给，不走这里。 */
  function fgNextSpot() {
    var k = fgState.graph.nodes.length, col = k % 3, row = Math.floor(k / 3), i, j, x, y, clash;
    for (i = 0; i < 30; i++) {
      x = 40 + col * 220; y = 40 + row * 110; clash = false;
      for (j = 0; j < fgState.graph.nodes.length; j++) {
        var n = fgState.graph.nodes[j];
        if (Math.abs(n.x - x) < 190 && Math.abs(n.y - y) < 82) { clash = true; break; }
      }
      if (!clash) return { x: x, y: y };
      col++; if (col > 2) { col = 0; row++; }
    }
    return { x: 40 + col * 220, y: 40 + row * 110 };
  }
  function fgAddNode(kind, ref, x, y) {
    var spot = (x != null && y != null) ? { x: x, y: y } : fgNextSpot();
    var n = {
      id: fgUid('nd'), kind: kind,
      x: spot.x, y: spot.y
    };
    if (kind === 'input') { n.label = '输入'; n.value = '上海'; }
    else if (kind === 'output') { n.label = '输出'; }
    else if (kind === 'tool') { n.ref = ref; n.label = ref; n.params = {}; }
    else if (kind === 'condition') {
      var c = fgCondDefaults(ref);
      n.label = c.label; n.field = c.field; n.op = c.op; n.value = c.value;
    }
    else if (kind === 'llm') {
      var d = fgLlmDefaults(ref);
      n.role = d.role; n.label = d.label; n.system = d.system; n.prompt = d.prompt;
      n.modelId = ''; n.temperature = ''; n.maxTokens = '';
    }
    else {
      var f = fgFunction(ref);
      n.ref = ref; n.label = f ? f.name : ref; n.params = {};
    }
    fgState.graph.nodes.push(n);
    fgState.sel = n.id; fgSave(); fgRenderAll();
  }
  function fgDelNode(id) {
    fgState.graph.nodes = fgState.graph.nodes.filter(function (n) { return n.id !== id; });
    fgState.graph.edges = fgState.graph.edges.filter(function (e) { return e.from !== id && e.to !== id; });
    if (fgState.sel === id) fgState.sel = null;
    fgCloseNodeDialogIf(id);
    fgSave(); fgRenderAll();
  }
  function fgNodeHtml(n) {
    var cls = 'fg-node';
    if (n.kind === 'input' || n.kind === 'output') cls += ' fg-node-io';
    if (n.kind === 'func') cls += ' fg-node-func';
    if (n.kind === 'tool') cls += ' fg-node-tool';
    if (n.kind === 'llm') cls += ' fg-node-llm';
    if (n.kind === 'condition') cls += ' fg-node-cond';
    var ico = n.kind === 'condition' ? '◇' : n.kind === 'llm' ? '✦' : n.kind === 'func' ? 'ƒ' : n.kind === 'tool' ? '⚙' : n.kind === 'input' ? '▶' : '◀';
    // 2026-11-12：右栏属性面板取消，属性逐条直接列在节点卡上；正文构造收在
    // 17-function-graph-node-dialog.js 的 fgNodeBodyHtml（本片守住 1000 行红线）。
    return '<div class="' + cls + '" data-fg-node="' + esc(n.id) + '" style="left:' + n.x + 'px;top:' + n.y + 'px">' +
      '<div class="fg-nhead"><span class="fg-nh-ico">' + ico + '</span><span class="fg-nh-title">' + esc(n.label) + '</span>' +
      '<button class="fg-nh-x" type="button" data-fg-del="' + esc(n.id) + '">×</button></div>' +
      '<div class="fg-nbody">' + fgNodeBodyHtml(n) + '</div>' +
      (n.kind === 'input' ? '' : '<div class="fg-port fg-port-in" data-fg-port="in" data-fg-id="' + esc(n.id) + '"></div>') +
      (n.kind === 'output' ? '' : '<div class="fg-port fg-port-out" data-fg-port="out" data-fg-id="' + esc(n.id) + '"></div>') +
      '</div>';
  }
  function fgPortPos(n, side) {
    var d = document.querySelector('.fg-node[data-fg-node="' + n.id + '"]');
    var w = d ? d.offsetWidth : 168, h = d ? d.offsetHeight : 66;
    return side === 'out' ? { x: n.x + w, y: n.y + h / 2 } : { x: n.x, y: n.y + h / 2 };
  }
  function fgEdgeHtml() {
    var svg = document.getElementById('fgEdges');
    var host = document.getElementById('fgNodes');
    if (!svg || !host) return;
    var W = Math.max(host.clientWidth, 600), H = Math.max(host.clientHeight, 400);
    svg.setAttribute('viewBox', '0 0 ' + W + ' ' + H);
    // 流向箭头：目标端画一枚实心三角，说明数据从上游流向下游。
    // 填色钉死为 --sk-mint 的十六进制，避开 SVG 表示属性里 CSS 变量不解析的坑。
    //
    // ⚠ 几何（2026-11-12 第三轮，用户裁定「连线需要箭头」）：
    // 第一轮 refX=8.5 / 7 单位，三角贴在终点上，被 z-index:3 的 9px 入端口圆点整个吞掉；
    // 第二轮 refX=17 / 12 单位，三角是看得见了，但尖端离终点还有约 10px，线仍从三角里
    // 继续穿出去 —— 观感是「线上一个疙瘩」，不是末端箭头。
    // 这一轮两处一起改：① 路径终点提前 8px 让出圆点；② refX=9 让三角尖端正好落在
    // 新终点，尺寸放大到 14 单位。线在箭头尖处收尾，三角紧贴端口指向下游，随 world 层缩放。
    // 行内 marker-end 是双保险：某些 WebView 对 CSS 里的 url(#id) 解析不稳，表示属性照样挂得上；
    // style.css/36 的 .fg-edge-line { marker-end: url(#fgArrow) } 仍是主挂载（围栏钉着）。
    // 改这几个数务必先用真实浏览器截图复核，别只改代码不验渲染。
    var s = '<defs><marker id="fgArrow" viewBox="0 0 10 10" refX="9" refY="5" ' +
      'markerWidth="14" markerHeight="14" orient="auto" markerUnits="userSpaceOnUse">' +
      '<path d="M1,1 L9,5 L1,9 z" fill="#9bd5c9"></path></marker></defs>';
    fgState.graph.edges.forEach(function (e, i) {
      var a = fgNode(e.from), b = fgNode(e.to);
      if (!a || !b) return;
      var p1 = fgPortPos(a, 'out'), p2 = fgPortPos(b, 'in'), mx = (p1.x + p2.x) / 2;
      var endX = p2.x - 8;   // 让出入端口圆点：箭头尖端落在这里，不再被圆点压住
      var path = 'M' + p1.x + ',' + p1.y + ' C' + mx + ',' + p1.y + ' ' + mx + ',' + p2.y + ' ' + endX + ',' + p2.y;
      s += '<g class="fg-edge-grp"><path class="fg-edge-line" marker-end="url(#fgArrow)" d="' + path + '"></path>' +
        '<path class="fg-edge-hit" d="' + path + '"></path>' +
        '<circle class="fg-edge-del" cx="' + mx + '" cy="' + p2.y + '" r="8" data-fg-deledge="' + i + '"></circle>' +
        '<text class="fg-edge-del" x="' + mx + '" y="' + (p2.y + 4) + '" text-anchor="middle" data-fg-deledge="' + i + '">×</text>' +
        fgEdgeBranchTag(e, i, mx, p1.y > 24 ? p1.y - 14 : p1.y + 16) + '</g>';
    });
    svg.innerHTML = s;
  }
  function fgRenderCanvas() {
    var box = document.getElementById('fgNodes');
    if (!box) return;
    fgNormalizeBranches();   // 旧工程 / 导入工程里没标分支的条件出边，首条补「是」、其余补「否」。
    box.innerHTML = fgState.graph.nodes.map(fgNodeHtml).join('');
    for (var i = 0; i < fgState.graph.nodes.length; i++) {
      var n = fgState.graph.nodes[i];
      var d = box.querySelector('.fg-node[data-fg-node="' + n.id + '"]');
      if (d) d.classList.toggle('fg-nsel', fgState.sel === n.id);
    }
    var empty = document.getElementById('fgEmpty');
    if (empty) empty.hidden = fgState.graph.nodes.length > 0;
    fgEdgeHtml();
    fgDrawMini();   // 节点增删后小地图要跟着重画（视图变换本身也会调它）
  }
  function fgUpdateCount() {
    fgCount('节点 ' + fgState.graph.nodes.length + ' · 函数 ' + fgState.functions.length +
      ' · 工具 ' + fgState.tools.length + ' / ' + fgToolBuckets(fgState.tools).length + ' 类');
  }
  function fgRenderAll() {
    fgRenderTree(); fgRenderCanvas(); fgRenderInspector(); fgUpdateCount();
  }

  /* ---------- 检视器 ---------- */
  function fgInspectorHtml() {
    var n = fgState.sel ? fgNode(fgState.sel) : null;
    if (!n) return '<div class="fg-sec"><div class="fg-sh">节点属性</div><div class="fg-sb"><div class="fg-note">点画布上任一节点，会弹出这扇窗体配置参数；点「运行测试」自动收窗，结果显示在画布下方的结果坞。</div></div></div>';
    if (n.kind === 'input') {
      return '<div class="fg-sec"><div class="fg-sh">入口节点</div><div class="fg-sb">' +
        '<div class="fg-field"><label>入口文本</label><textarea data-fg-val="value" rows="3">' + esc(n.value || '') + '</textarea></div>' +
        '<div class="fg-hintline">下游用 ${input.text} 或 ${upstream} 引用这段文本。</div>' +
        '<div class="fg-runbar"><button class="btn primary" type="button" data-fg-run="1">▶ 运行测试</button>' +
        '<button class="btn ghost" type="button" data-fg-preview="node">预览本节点</button></div></div></div>';
    }
    if (n.kind === 'output') {
      return '<div class="fg-sec"><div class="fg-sh">输出节点</div><div class="fg-sb">' +
        '<div class="fg-note">连接上游函数后，运行测试会在这里显示最终产出。</div>' +
        '<div class="fg-runbar"><button class="btn primary" type="button" data-fg-run="1">▶ 运行测试</button></div></div></div>';
    }
    if (n.kind === 'llm') return fgLlmInspectorHtml(n);
    if (n.kind === 'condition') return fgCondInspectorHtml(n);
    var params = [], isFunc = n.kind === 'func';
    var tool = isFunc ? null : fgTool(n.ref);
    if (isFunc) {
      var f = fgFunction(n.ref);
      params = f ? f.parameters.map(function (p) { return p.name; }) : [];
    } else {
      params = fgParamNames(tool);
    }
    // 参数说明挂在属性窗体里：像 concurrency 这种英文键，用户要能看懂并直接改数。
    var descs = isFunc ? [] : params.map(function (p) {
      var d = fgParamDesc(tool, p);
      return d ? p + '：' + d : '';
    }).filter(Boolean).slice(0, 3);
    var rows = params.length ? params.map(function (p) {
      return '<div class="fg-field"><label>' + esc(p) + '</label>' +
        '<input type="text" data-fg-param="' + esc(p) + '" value="' + esc(n.params[p] != null ? n.params[p] : '${upstream}') + '" placeholder="${upstream} / ${input.text} / 字面值"></div>';
    }).join('') : '<div class="fg-note">这枚工具没有声明入参。</div>';
    var title = isFunc ? '函数：' + esc(n.label) : '工具：' + esc(n.ref);
    return '<div class="fg-sec"><div class="fg-sh">' + title + '</div><div class="fg-sb">' + rows +
      '<div class="fg-hintline">' + (descs.length ? esc(descs.join('；')) + '<br>' : '') +
      '模板：${input.text} 取入口；${upstream} 取直接上游；${prev} 取上一步；${step.N} 取第 N 步结果。</div>' +
      '<div class="fg-runbar"><button class="btn primary" type="button" data-fg-run="1">▶ 运行测试</button>' +
      '<button class="btn ghost" type="button" data-fg-preview="node">预览本节点</button>' +
      (isFunc ? '<button class="btn ghost" type="button" data-fg-pack="' + esc(n.ref) + '">⤓ 打包函数</button>' : '') +
      '</div></div></div>';
  }
  function fgRenderInspector() {
    var box = document.getElementById('fgIns');
    if (box) box.innerHTML = fgInspectorHtml();
  }
  function fgNodeParams(n) {
    if (n.kind === 'llm' || n.kind === 'condition') return [];
    var params = n.kind === 'func' ? (function () {
      var f = fgFunction(n.ref); return f ? f.parameters.map(function (p) { return p.name; }) : [];
    })() : fgParamNames(fgTool(n.ref));
    return params;
  }
  /** 预览喂给 jsonflow 那棵树的数据：节点配置 + 函数定义，形状照 jsonflow 的最小生成集。 */
  function fgPreviewData() {
    var n = fgState.sel ? fgNode(fgState.sel) : null;
    if (!n) return { taskText: '（未选中节点）', steps: [], parameters: {}, graph: { nodes: fgState.graph.nodes.length, edges: fgState.graph.edges.length } };
    var f = n.kind === 'func' ? fgFunction(n.ref) : null;
    var pargs = n.kind === 'llm' ? fgLlmPreviewArgs(n) : n.kind === 'condition' ? fgCondPreviewArgs(n) : (n.params || {});
    var steps = f ? f.steps.map(function (s, i) {
      return { seq: i + 1, kind: 'tool', tool: s.tool, args: s.args,
        params: Object.keys(s.args || {}).map(function (k) { return { key: k, origin: 'input' }; }) };
    }) : [{ seq: 1, kind: n.kind === 'llm' ? 'llm' : n.kind === 'condition' ? 'condition' : 'tool',
      tool: n.kind === 'llm' ? 'llm.chat' : n.kind === 'condition' ? 'condition.check' : (n.ref || n.kind), args: pargs,
      params: Object.keys(pargs).map(function (k) { return { key: k, origin: 'input' }; }) }];
    return {
      taskText: n.label,
      parameters: pargs, value: n.value || '',
      steps: steps
    };
  }
  /** 工具栏＝整张图的调用序列；检视器那枚＝当前选中节点的定义与入参。 */
  function fgOpenPreview() { fgOpenGraphPreview(); }
  function fgOpenNodePreview() {
    wfJsonExplorer(fgPreviewData(), { title: 'Function Graph · 当前节点参数' });
  }

  /* ---------- 执行 ---------- */
  function fgTopo() {
    var nodes = fgState.graph.nodes, edges = fgState.graph.edges;
    var indeg = {}, order = [], i;
    nodes.forEach(function (n) { indeg[n.id] = 0; });
    edges.forEach(function (e) { if (indeg[e.to] != null) indeg[e.to]++; });
    var queue = nodes.filter(function (n) { return indeg[n.id] === 0; }).map(function (n) { return n.id; });
    while (queue.length) {
      var id = queue.shift(); order.push(id);
      edges.forEach(function (e) {
        if (e.from !== id || indeg[e.to] == null) return;
        indeg[e.to]--; if (indeg[e.to] === 0) queue.push(e.to);
      });
    }
    nodes.forEach(function (n) { if (order.indexOf(n.id) < 0) order.push(n.id); });
    return order;
  }
  function fgLookup(ref, ctx) {
    if (ref === 'upstream' || ref === 'prev') return ctx.prev;
    if (ref === 'input') return ctx.input;
    if (ref.indexOf('input.') === 0) return ctx.input ? ctx.input[ref.slice(6)] : undefined;
    if (ref.indexOf('step.') === 0) return ctx.steps[ref.slice(5)];
    return undefined;
  }
  function fgResolveVal(raw, ctx) {
    if (typeof raw !== 'string') return raw;
    var full = /^\$\{([^}]+)\}$/.exec(raw.trim());
    if (full) { var v = fgLookup(full[1], ctx); return v === undefined ? '' : v; }
    return raw.replace(/\$\{([^}]+)\}/g, function (all, ref) {
      var v = fgLookup(ref, ctx);
      if (v === undefined) return '';
      return typeof v === 'object' ? JSON.stringify(v) : String(v);
    });
  }
  function fgSimulateTool(name, args) {
    // 结构化模拟体在 17-function-graph-extra.js：按工具族给文本 / 路径 / 信息对象，
    // 让内置模板离线跑完的结果能看出传参对不对，而不是只回显第一个参数。
    return Promise.resolve({ ok: true, data: fgSimulateToolSmart(name, args) });
  }
  function fgRunTool(name, args) {
    // 全部小红书工具强制真跑：离线模拟拿不到真数据/真二维码，用户裁定「8 张流程都要真跑」。
    // 不允许把找「离线模拟」开关的负担丢给用户（开关还藏在设置面板深处，主界面看不到）。
    var fgForceReal = (typeof name === 'string' && name.indexOf('xhs_') === 0);
    if (fgState.settings.simulate && !fgForceReal) return fgSimulateTool(name, args);
    return api('POST', '/api/tools/execute', { name: name, args: args }).then(function (d) {
      var result = d ? (d.result !== undefined ? d.result : d) : '';
      // 小红书登录二维码：真调用拿到 img 就弹窗展示、独立轮询登录态（见 17-function-graph-qrcode.js）。
      // 只改回显形状，不碰返回值给下游 ${upstream} 的语义（下游只需知道已取到码）。
      if (typeof fgMaybeShowXhsQrcode === 'function') result = fgMaybeShowXhsQrcode(name, result);
      return { ok: d && d.ok !== false, data: result };
    }).catch(function (e) { return { ok: false, data: String(e && e.message ? e.message : e) }; });
  }
  function fgAppendResult(label, data, ok, nodeId, upstream, args) {
    var box = document.getElementById('fgRun');
    if (!box) return;
    var text = typeof data === 'string' ? data : JSON.stringify(data, null, 2);
    // 结构化数据（feeds/对象等）渲染成可读表格 / 键值；非结构化仍走 <pre> 原样。
    var rich = (typeof fgRenderResultData === 'function') ? fgRenderResultData(data) : null;
    var bodyHtml = rich
      ? rich
      : '<pre class="fg-pre">' + esc(text == null ? '' : String(text).slice(0, 4000)) + '</pre>';
    var html = '<div class="fg-result ' + (ok ? 'fg-res-ok' : 'fg-res-err') + '">' +
      '<div class="fg-res-head"><span>' + esc(label) + '</span><span>' + (ok ? 'OK' : 'ERR') + '</span></div>' +
      (args && Object.keys(args).length ? '<div class="fg-res-args">入参 ' + esc(JSON.stringify(args)) + '</div>' : '') +
      bodyHtml + '</div>';
    box.insertAdjacentHTML('beforeend', html);
    box.scrollTop = box.scrollHeight;
    fgRecordRun(label, data, ok, args);
    if (nodeId && upstream) upstream[nodeId] = data;
  }
  function fgRunTest() {
    var box = document.getElementById('fgRun');
    if (!box) return;
    fgEnsureRunDialog();   // 直接调用也要展开结果坞（点击委托里已调一次，重复无副作用）
    fgLastRun = []; fgSkipped = 0; fgRunStart = Date.now();
    if (typeof fgLiveClear === 'function') fgLiveClear();   // 清掉上一次运行的高亮
    var order = fgTopo(), branchDecisions = {};
    // 点运行就让整条链亮「待运行」：登录门禁/排队阶段画布也要看得见流程已经启动，
    // 不能只有结果坞写「运行中…」而画布一片死寂。
    if (typeof fgLivePendingAll === 'function') fgLivePendingAll(order);
    var needsGate = !!(typeof fgEnsureXhsLoginBeforeRun === 'function' &&
      typeof fgFlowNeedsXhsLogin === 'function' && fgFlowNeedsXhsLogin());
    // 小红书工具一律强制真跑，故含 xhs_ 节点的流程即便开着「离线模拟」也显示真实调用，别再误导。
    var fgHasXhs = (fgState.graph.nodes || []).some(function (n) {
      var t = n.tool || n.ref || '';
      return typeof t === 'string' && t.indexOf('xhs_') === 0;
    });
    var fgRunModeNote = (fgState.settings.simulate && !fgHasXhs) ? '离线模拟执行' : '真实调用 /api/tools/execute';
    box.innerHTML = '<div class="fg-run-sum" id="fgRunSum">' + fgRunSummaryHtml(false) + '</div>' +
      '<div class="fg-note">' + fgRunModeNote + '…</div>' +
      (needsGate ? '<div class="fg-note" id="fgGateNote">正在检查小红书登录…未登录会自动弹二维码。</div>' : '');
    var ctx = { input: {}, prev: undefined, steps: {} }, upstream = {};
    // 登录门禁（2026-11-22）：含小红书工具的图，先真查登录 / 未登录弹二维码；
    // 未确认登录就抛中止标记，下面所有节点的 then 全被跳过，绝不带着未登录硬跑。
    var chain = (needsGate ? fgEnsureXhsLoginBeforeRun() : Promise.resolve(true)).then(function (ok) {
        var g = document.getElementById('fgGateNote'); if (g) g.remove();
        if (!ok) throw new Error('__fg_login_aborted__');
      });
    var stepNo = 0;
    order.forEach(function (id) {
      chain = chain.then(fgLiveWrap(id, function () {
        var n = fgNode(id);
        if (!n) return null;
        if (!fgBranchEnabled(id, branchDecisions)) {
          fgLiveNode(id, 'skip');
          fgSkipNote(n, box); return null;
        }
        var up = fgUpstreamFor(id, upstream, branchDecisions);
        ctx.prev = up !== null ? up : ctx.prev;
        if (n.kind === 'input') {
          ctx.input = { value: n.value, text: n.value }; ctx.prev = n.value;
          upstream[id] = n.value;
          fgAppendResult('输入', n.value, true, id, upstream);
          return null;
        }
        if (n.kind === 'output') {
          fgAppendResult('输出', ctx.prev === undefined ? '（无上游结果）' : ctx.prev, true, id, upstream);
          return null;
        }
        var innerCtx = { input: ctx.input, prev: ctx.prev, steps: ctx.steps };
        if (n.kind === 'condition') {
          var cd = fgCondEvaluate(n, ctx.prev, innerCtx);
          branchDecisions[id] = cd.hit;
          upstream[id] = ctx.prev;   // 透传上游：命中分支第一格的 ${upstream} 仍是原产出。
          // 不传 nodeId：fgAppendResult 会把 upstream[nodeId] 覆写成判定说明，透传就断了。
          fgAppendResult('条件 · ' + n.label + (cd.hit ? ' → 是' : ' → 否'), cd.data, true, null, null, cd.args);
          return ctx.prev;
        }
        if (n.kind === 'llm') {
          return fgExecLLM(n, innerCtx).then(function (r) {
            stepNo++; ctx.steps[String(stepNo)] = r.data; ctx.prev = r.data; upstream[id] = r.data;
            fgAppendResult('LLM · ' + n.label + (r.cause ? '（' + r.cause + '）' : ''),
              r.data, r.ok, id, upstream, r.args);
            return r.data;
          });
        }
        if (n.kind === 'func') {
          var f = fgFunction(n.ref);
          if (!f) { fgAppendResult('函数 ' + n.label, '函数定义已不存在', false, id, upstream); return null; }
          var input = {};
          f.parameters.forEach(function (p) {
            input[p.name] = fgResolveVal(n.params[p.name] != null ? n.params[p.name] : '${upstream}', innerCtx);
          });
          var inner = Promise.resolve();
          f.steps.forEach(function (s) {
            inner = inner.then(function () {
              var args = {};
              Object.keys(s.args || {}).forEach(function (k) {
                var v = s.args[k];
                if (typeof v === 'string' && v.indexOf('${input.') === 0) {
                  args[k] = fgResolveVal(v, { input: input, prev: innerCtx.prev, steps: ctx.steps });
                } else args[k] = fgResolveVal(v, innerCtx);
              });
              return fgRunTool(s.tool, args).then(function (r) {
                stepNo++; ctx.steps[String(stepNo)] = r.data; innerCtx.prev = r.data;
                fgAppendResult(f.name + ' · ' + s.tool, r.data, r.ok, null, null, args);
                return r.data;
              });
            });
          });
          return inner.then(function (last) {
            ctx.prev = last; upstream[id] = last;
            fgAppendResult('函数 ' + n.label + ' 返回', last, true, id, upstream, input);
            return last;
          });
        }
        var targs = {};
        fgNodeParams(n).forEach(function (p) {
          targs[p] = fgResolveVal(n.params[p] != null ? n.params[p] : '${upstream}', innerCtx);
        });
        return fgRunTool(n.ref, targs).then(function (r) {
          stepNo++; ctx.steps[String(stepNo)] = r.data; ctx.prev = r.data; upstream[id] = r.data;
          fgAppendResult('工具 ' + n.ref, r.data, r.ok, id, upstream, targs);
          return r.data;
        });
      }));
    });
    chain.then(function () {
      var g = document.getElementById('fgGateNote'); if (g) g.remove();
      if (typeof fgLiveDropPending === 'function') fgLiveDropPending(order);
      box.insertAdjacentHTML('beforeend', '<div class="fg-note">✓ 运行结束</div>');
      fgRunSummary(true);
      fgStatus('测试完成，共 ' + order.length + ' 个节点' + (fgSkipped ? '，按分支跳过 ' + fgSkipped + ' 格' : ''));
    }).catch(function (e) {
      var g = document.getElementById('fgGateNote'); if (g) g.remove();
      if (typeof fgLiveDropPending === 'function') fgLiveDropPending(order);
      if (e && e.message === '__fg_rate_limited__') {
        box.insertAdjacentHTML('beforeend',
          '<div class="fg-note">✗ 小红书账号被临时风控（300013 Too many requests），本次未执行删除。' +
          '请稍后再试或降低并发；风控期间扫码无法解除限制。</div>');
      } else if (e && e.message === '__fg_login_aborted__') {
        box.insertAdjacentHTML('beforeend',
          '<div class="fg-note">✗ 已取消：未确认小红书登录，后续节点未执行。请扫码登录后重新运行。</div>');
      } else {
        box.insertAdjacentHTML('beforeend', '<div class="fg-note">✗ 运行中断：' + esc(String(e)) + '</div>');
      }
      fgRunSummary(true);
    });
  }

  /* ---------- 打包与工程导入导出 ---------- */
  function fgDownload(name, obj) {
    var blob = new Blob([JSON.stringify(obj, null, 2)], { type: 'application/json' });
    var a = document.createElement('a');
    a.href = URL.createObjectURL(blob); a.download = name;
    document.body.appendChild(a); a.click();
    setTimeout(function () { URL.revokeObjectURL(a.href); a.remove(); }, 0);
  }
  function fgPackFunction(id) {
    var f = fgFunction(id);
    if (!f) { toast('函数不存在', 'warn'); return; }
    fgDownload(f.name + '.function.json', { format: 'mowen.function/1', function: f });
    toast('已打包：' + f.name, 'ok');
  }
  function fgExportProject() {
    fgDownload('function-graph.project.json', {
      format: 'mowen.fgraph.project/1',
      functions: fgState.functions, graph: fgState.graph, settings: fgState.settings
    });
    toast('工程已导出', 'ok');
  }
  function fgImportFile(file) {
    var reader = new FileReader();
    reader.onload = function () {
      try {
        var d = JSON.parse(String(reader.result));
        if (d.format === 'mowen.function/1' && d.function) {
          var fn = fgNormalizeFunction(d.function, d.function.description || '');
          fgRegisterFunction(fn); toast('已导入函数：' + fn.name, 'ok');
        } else if (d.format === 'mowen.fgraph.project/1' && d.graph) {
          fgState.functions = Array.isArray(d.functions) ? d.functions : [];
          fgState.graph = d.graph; fgState.settings = d.settings || fgState.settings;
          fgState.sel = null; toast('工程已导入', 'ok');
        } else { toast('不是受支持的函数包 / 工程文件', 'warn'); return; }
          fgCloseNodeDialog(); fgSave(); fgRenderAll(); fgFitView();
      } catch (e) { toast('文件解析失败：' + e.message, 'err'); }
    };
    reader.readAsText(file);
  }

  /* ---------- 画布交互接线（拖放 / 拖节点 / 拉连线 / 平移缩放 / 小地图）----------
     全部收在 17-function-graph-view.js：那里统一管世界坐标换算与视图变换，本片不要再起一套。
     下面只剩检视器、资源树与顶栏那几组 document 委托。 */
  function fgBindInputs() {
    // 2026-11-12：属性窗体是运行时挂到 body 上的，加载期没有 #fgIns 可绑；
    // 两组录入统一走 document 委托，靠 data-fg-param / data-fg-val 认控件。
    // 每次输入都重绘画布，节点卡上那几行属性才能跟着敲键实时变（焦点在窗体里，不受重绘影响）。
    document.addEventListener('input', function (e) {
      var t = e.target, n = fgState.sel ? fgNode(fgState.sel) : null;
      if (!n || !t.getAttribute) return;
      var p = t.getAttribute('data-fg-param'), v = t.getAttribute('data-fg-val');
      if (p) n.params[p] = t.value;
      if (v) n[v] = t.value;
      if (p || v) { fgSave(); fgRenderCanvas(); }
    });
    document.addEventListener('change', function (e) {
      var t = e.target, n = fgState.sel ? fgNode(fgState.sel) : null;
      if (!n || !t.getAttribute) return;
      var p = t.getAttribute('data-fg-param'), v = t.getAttribute('data-fg-val');
      if (p) n.params[p] = t.value;
      if (v) n[v] = t.value;
      if (p || v) { fgSave(); fgRenderCanvas(); }
    });
    var tree = document.getElementById('fgTree');
    tree.addEventListener('input', function (e) {
      var k = e.target.getAttribute && e.target.getAttribute('data-fg-cfg');
      if (!k) return;
      fgState.settings[k] = k === 'simulate' ? !!e.target.checked : e.target.value;
      fgSave();
    });
    tree.addEventListener('change', function (e) {
      var k = e.target.getAttribute && e.target.getAttribute('data-fg-cfg');
      // LLM 检视器里那句「当前离线模拟 / 当前真调模型」要跟着开关换，别等重开面板。
      if (k === 'simulate') { fgState.settings.simulate = !!e.target.checked; fgSave(); fgRenderInspector(); }
    });
    var search = document.getElementById('fgSearch');
    search.addEventListener('input', function () { fgRenderTree(); });
    var file = document.getElementById('fgFileInput');
    file.addEventListener('change', function (e) {
      if (e.target.files && e.target.files[0]) fgImportFile(e.target.files[0]);
      e.target.value = '';
    });
  }
  function fgBindGlobal() {
    document.addEventListener('click', function (e) {
      var t = e.target && e.target.closest ? e.target : null;
      if (!t || !t.closest) return;
      // ── 服务端存档组（2026-11-11）：新建画布、新建目录、保存 ──
      // 左栏树自身的点击/右键由 17-function-graph-tree.js 的 fgBindCanvasTree 接管，
      // 这里只留三枚动作键；行内原先那两颗 ✕ 删除已随文件树样式退役，删除走右键菜单。
      if (t.closest('#fgNewCanvas')) { fgNewCanvas(); return; }
      if (t.closest('#fgSave')) { fgSaveCanvas(); return; }
      if (t.closest('#fgNewFolder')) { fgNewFolder(''); return; }
      if (t.closest('#fgRunDockClose')) { fgRunDockHide(); return; }
      var menu = t.closest('#tsMenuFunctionGraph');
      if (menu) { e.preventDefault(); fgOpen(); return; }
      var leaf = t.closest('[data-fg-add]');
      if (leaf && !t.closest('[data-fg-pack]')) {
        fgAddNode(leaf.getAttribute('data-fg-add'), leaf.getAttribute('data-fg-ref')); return;
      }
      var pack = t.closest('[data-fg-pack]');
      if (pack) { e.stopPropagation(); fgPackFunction(pack.getAttribute('data-fg-pack')); return; }
      var par = t.closest('[data-fg-parent-row]');
      if (par) { fgToggleTree(par.getAttribute('data-fg-parent-row')); return; }
      var grp = t.closest('[data-fg-group-row]');
      if (grp) { fgToggleTree(grp.getAttribute('data-fg-group-row')); return; }
      var del = t.closest('[data-fg-del]');
      if (del) { e.stopPropagation(); fgDelNode(del.getAttribute('data-fg-del')); return; }
      var de = t.closest('[data-fg-deledge]');
      if (de) { e.stopPropagation(); fgState.graph.edges.splice(+de.getAttribute('data-fg-deledge'), 1); fgSave(); fgRenderCanvas(); return; }
      var br = t.closest('[data-fg-branch]');
      if (br) { e.stopPropagation(); fgToggleBranch(+br.getAttribute('data-fg-branch')); return; }
      // 端口只管拉连线：点 / 拖完端口那一下 click 不能顺手弹出属性窗体。
      if (t.closest('.fg-port')) return;
      var nd = t.closest('[data-fg-node]');
      if (nd) {
        var nid = nd.getAttribute('data-fg-node');
        // 2026-11-22 用户裁定：只有点卡片上的「✎ 点击编辑属性」才弹属性窗；
        // 卡片其余整块都是拖拽热区（拖动由 view 片的 pointerdown 管），
        // 单击只选中高亮，绝不弹窗。
        if (t.closest('.fg-nedit')) {
          if (fgNodeDragMoved) { fgNodeDragMoved = false; return; }
          fgOpenNodeDialog(nid); return;
        }
        if (fgNodeDragMoved) { fgNodeDragMoved = false; return; }
        if (fgState.sel !== nid) { fgState.sel = nid; fgRenderCanvas(); }
        return;
      }
      // 2026-11-22：运行结果写画布下方的结果坞。无论这枚按钮在工具栏还是属性窗里，
      // 都先收掉可能开着的属性窗，否则结果坞会被弹窗遮罩盖住（用户裁定「点运行不该弹窗体」）。
      if (t.closest('[data-fg-run]')) { fgCloseNodeDialog(); fgEnsureRunDialog(); fgRunTest(); return; }
      if (t.closest('[data-fg-run-llm]')) { fgCloseNodeDialog(); fgEnsureRunDialog(); fgTestLLMNode(); return; }
      if (t.closest('[data-fg-run-cond]')) { fgCloseNodeDialog(); fgEnsureRunDialog(); fgTestCondNode(); return; }
      if (t.closest('[data-fg-insert-upstream]')) { fgLlmInsertUpstream(); return; }
      if (t.closest('[data-fg-preview]')) { fgOpenNodePreview(); return; }
      if (t.closest('#fgAddInput')) { fgAddNode('input'); return; }
      if (t.closest('#fgAddOutput')) { fgAddNode('output'); return; }
      if (t.closest('#fgAddLLM')) { fgAddNode('llm', 'assistant'); return; }
      if (t.closest('#fgAddCond')) { fgAddNode('condition', 'has_text'); return; }
      if (t.closest('#fgAiGen')) { fgAiGenDialog(); return; }
      if (t.closest('#fgPreview')) { fgOpenPreview(); return; }
      if (t.closest('#fgHelp') || t.closest('#fgEmptyHelp')) { fgHelpDialog(); return; }
      if (t.closest('#fgPresets')) { fgPresetDialog(); return; }
      if (t.closest('#fgLayout')) { fgAutoLayout(); return; }
      var pcat = t.closest('.fg-preset-chip[data-fg-preset-cat]');
      if (pcat) {
        fgPresetCat = pcat.getAttribute('data-fg-preset-cat');
        var chips = document.querySelectorAll('.fg-preset-chip');
        for (var ci = 0; ci < chips.length; ci++) {
          chips[ci].classList.toggle('fg-preset-chip-on', chips[ci] === pcat);
        }
        fgPresetFilter(); return;
      }
      if (t.closest('[data-fg-runcopy]')) { fgCopyRunResults(); return; }
      if (t.closest('[data-fg-runexport]')) { fgExportRunResults(); return; }
      if (t.closest('[data-fg-runeexportword]')) { fgExportRunWord(); return; }
      var pload = t.closest('[data-fg-preset-load]');
      if (pload) {
        if (fgPresetDlg) { fgPresetDlg.close(); fgPresetDlg = null; }
        fgLoadPreset(pload.getAttribute('data-fg-preset-load')); return;
      }
      var ptpl = t.closest('[data-fg-preset]');
      if (ptpl) { fgLoadPreset(ptpl.getAttribute('data-fg-preset')); return; }
      if (t.closest('#fgExport')) { fgExportProject(); return; }
      if (t.closest('#fgImport')) { document.getElementById('fgFileInput').click(); return; }
      if (t.closest('#fgClear')) {
        fgState.graph = { nodes: [], edges: [] }; fgState.sel = null;
        fgCloseNodeDialog();
        fgSave(); fgRenderAll(); fgResetView(); fgStatus('画布已清空'); return;
      }
    });
    // 模板库弹窗是运行时造出来的，搜索框只能走 document 级委托；
    // 过滤只 hidden 卡片，不重绘弹窗，输入焦点不会丢。
    document.addEventListener('input', function (e) {
      if (e.target && e.target.id === 'fgPresetSearch') fgPresetFilter();
    });
  }
  function fgToggleTree(key) {
    if (!key) return;
    fgTreeOpen[key] = !fgTreeOpen[key];
    fgRenderTree();
  }

  /* 左栏两页签「我的画布 / 资源树」（2026-11-11 用户裁定）：整块互斥，屏上只放一格。
     只切 .active 与 hidden，两格里的树、搜索框、动作键都常驻 DOM —— 切回来时
     搜索词、分类展开态、画布树选中项都还在，不重绘也就不会丢事件与滚动位置。 */
  function fgSwitchTab(name) {
    if (name !== 'canvases' && name !== 'resources') return;
    document.querySelectorAll('#modalFunctionGraph [data-fgtab]').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-fgtab') === name);
    });
    document.querySelectorAll('#modalFunctionGraph [data-fgpane]').forEach(function (p) {
      p.hidden = p.getAttribute('data-fgpane') !== name;
    });
  }

  // 不再从 localStorage 读整图（用户裁定「彻底不用 localStorage」）；打开面板时由
  // fgOnShow → fgLoadCanvasTree 拉「我的画布」树，点击某张画布才载入。
  fgBindCanvasView();
  fgBindCanvasTree();
  fgBindInputs();
  fgBindGlobal();
  document.querySelectorAll('#modalFunctionGraph [data-fgtab]').forEach(function (b) {
    b.addEventListener('click', function () { fgSwitchTab(b.getAttribute('data-fgtab')); });
  });
  fgSwitchTab('canvases');   // 静态标记与运行时同一份初始态，避免只改一边时两格一起显形
