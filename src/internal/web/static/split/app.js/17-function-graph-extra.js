  // ======================================= Function Graph 优化层（2026-11-09 第二轮）
  // 与 17-function-graph.js / 17-function-graph-presets.js 同属主 IIFE；按文件名升序本片最前，
  // 只定义函数与常量、**不在加载期执行**，主片底部 fgBindGlobal() 之后才被调到。
  // 主片 914 行已贴全仓 1000 行天花板（TestNoOversizedSourceFiles），本轮新增逻辑一律落这里。
  //
  // 四件事：① 整图参数 JSON 预览（jsonflow 最小集）；② 离线模拟的结构化结果 + 每格入参回显；
  // ③ 运行结果汇总 / 复制 / 导出；④ 模板库搜索·分类·最近使用 + 画布按拓扑自动整理。

  var fgLastRun = [];
  var fgRunStart = 0;
  var fgPresetCat = '';
  var fgSkipped = 0;   // 本轮被分支裁掉的节点数，只在汇总条里露一次。

  /** FG 自己那四扇 wfDialog 弹窗统一挂 fg-dialog：外壳、录入框与底栏按钮跟着 36 分片的
      --sk-* 色板走，别让 Darcula 棕壳 + IDEA 蓝按钮压在深色卡片旁边。wfDialog 是全站共用
      组件，只在 FG 的调用外层套这一层，不动 wfDialog 本身。函数声明会 hoist，
      本片虽按文件名排在主片之前，主片里的四处调用照样拿得到。 */
  function fgDialog(title, width, bodyHtml) {
    var d = wfDialog(title, width, bodyHtml);
    var ov = d.body && d.body.closest ? d.body.closest('.dialog-overlay') : null;
    if (ov) ov.classList.add('fg-dialog');
    return d;
  }

  /* ---------- ① 整图参数 JSON 预览 ----------------------------------------------
     工具栏那枚「预览参数 JSON」原来只导出当前选中节点，没选中时甚至是空 steps，
     跟空画布引导卡写的「看整份参数与调用序列」对不上。这里按 fgTopo() 的执行次序
     把整张图摊成 steps，形状照 jsonflow 的最小生成集：version / taskText / steps，
     每格只有 seq / kind / tool / args / params，params 只有 key / origin。
     不产 thoughts / dropped / finalAnswer / 统计数字 —— 与 16w 的口径保持一致。 */
  function fgParamOrigin(v) {
    return typeof v === 'string' && /\$\{[^}]+\}/.test(v) ? 'input' : 'literal';
  }
  function fgPreviewGraphData() {
    var order = fgTopo(), steps = [], i, n, args, keys;
    for (i = 0; i < order.length; i++) {
      n = fgNode(order[i]);
      if (!n) continue;
      args = n.kind === 'input' ? { text: n.value || '' }
        : n.kind === 'llm' ? fgLlmPreviewArgs(n)
          : n.kind === 'condition' ? fgCondBranchArgs(n) : (n.params || {});
      keys = Object.keys(args);
      steps.push({
        seq: steps.length + 1,
        kind: n.kind,
        tool: n.kind === 'llm' ? 'llm.chat' : n.kind === 'condition' ? 'condition.check' : (n.ref || n.kind),
        args: args,
        params: keys.map(function (k) { return { key: k, origin: fgParamOrigin(args[k]) }; })
      });
    }
    return {
      version: 'mowen.fgraph/1',
      taskText: 'Function Graph · ' + fgState.graph.nodes.length + ' 格 / ' + fgState.graph.edges.length + ' 条连线',
      steps: steps
    };
  }
  function fgOpenGraphPreview() {
    wfJsonExplorer(fgPreviewGraphData(), { title: 'Function Graph · 整图参数与调用序列' });
  }

  /* ---------- ② 离线模拟：给出像样、可验参的结构化结果 ---------------------------
     旧版只回显第一个参数，OCR 模板跑出来「识别文本」显示的是图片路径，看不出跑没跑。
     按工具族分流：产出路径的仍回字符串（下游 ${upstream} 能直接吃），产出内容的给对象。 */
  var FG_SIM_FAMILIES = {
    ocr: 'image_ocr desktop_ocr',
    info: 'image_info video_info',
    count: 'pdf_page_count',
    text: 'doc_read doc_extract_text pdf_to_markdown browser_extract read_file grep find_tools list_dir ' +
      'wechat_read_messages wechat_get_history uia_dump_tree uia_find_elements desktop_perceive desktop_vision',
    // 小红书自动化 20 枚原生工具（2026-11-22）：离线模拟只给「这是什么调用」的结构化提示，
    // 真跑要先扫码登录；xhs_* 在 fgRunTool 里强制真跑，不看离线模拟开关。
    xhs: 'xhs_check_login_status xhs_get_login_qrcode xhs_delete_cookies xhs_publish_content xhs_publish_with_video ' +
      'xhs_list_feeds xhs_search_feeds xhs_get_feed_detail xhs_user_profile xhs_get_my_profile ' +
      'xhs_like_feed xhs_favorite_feed xhs_post_comment xhs_reply_comment xhs_delete_comment xhs_delete_my_comments ' +
      'xhs_delete_all_my_comments ' +
      'xhs_get_unread_count xhs_list_notifications xhs_like_notification xhs_reply_notification',
    action: 'browser_type browser_click',
    path: 'browser_navigate image_resize image_compress image_convert desktop_screenshot desktop_window_screenshot ' +
      'browser_screenshot video_cut video_to_gif video_extract_frames video_extract_audio ' +
      'audio_convert doc_write pdf_merge pdf_compress html_to_pdf search_replace'
  };
  function fgSimIn(family, name) {
    return (' ' + FG_SIM_FAMILIES[family] + ' ').indexOf(' ' + name + ' ') >= 0;
  }
  function fgSimFirst(args) {
    var k, keys = Object.keys(args || {});
    for (k = 0; k < keys.length; k++) {
      if (args[keys[k]] !== '' && args[keys[k]] != null) return String(args[keys[k]]);
    }
    return '';
  }
  /** 只造 data，不碰 {ok} 包络：fgRunTool / 上游 ${upstream} 的形状保持不变。 */
  function fgSimulateToolSmart(name, args) {
    var a = args || {}, first = fgSimFirst(a), src = String(a.path || a.url || a.input_path || a.target_file || first || '');
    if (fgSimIn('ocr', name)) {
      return { text: '［离线模拟］' + (src ? '对 ' + src + ' 的' : '') + '识别结果示例文本',
        blocks: [{ text: '示例文本', box: [12, 20, 160, 42], confidence: 0.96 }],
        confidence: 0.96, engine: 'simulate' };
    }
    if (fgSimIn('info', name)) {
      return { path: src, width: 1920, height: 1080, format: /video/.test(name) ? 'mp4' : 'png',
        duration_sec: /video/.test(name) ? 120 : undefined, source: 'simulate' };
    }
    if (fgSimIn('count', name)) return 12;
    if (fgSimIn('xhs', name)) {
      return { text: '［离线模拟］小红书工具 ' + name + ' 已按参数调用。真跑：先扫「扫码登录」模板登录，再在画布工具栏取消勾「离线模拟」。',
        tool: name, args: a, source: 'simulate' };
    }
    if (fgSimIn('text', name)) {
      return { text: '［离线模拟］' + name + ' 的返回内容', source: src || first, chars: 128, engine: 'simulate' };
    }
    if (fgSimIn('action', name)) return { done: true, tool: name, source: 'simulate' };
    if (fgSimIn('path', name)) return String(a.output_path || a.output_dir || a.path || first || '');
    if (/upper/i.test(name)) return first.toUpperCase();
    if (/pick/i.test(name)) {
      try { var o = JSON.parse(first); return o[a.key] !== undefined ? o[a.key] : first; }
      catch (e) { return first; }
    }
    return first;
  }

  /* ---------- ③ 运行结果汇总 / 复制 / 导出 ------------------------------------ */
  function fgRecordRun(label, data, ok, args) {
    fgLastRun.push({ label: label, ok: !!ok, args: args || {}, data: data });
  }
  function fgRunSummaryHtml(done) {
    var ok = 0, err = 0, i;
    for (i = 0; i < fgLastRun.length; i++) fgLastRun[i].ok ? ok++ : err++;
    var ms = done && fgRunStart ? (Date.now() - fgRunStart) : 0;
    // 无分支的旧图汇总文本保持原样，别把上一轮已经钉过的真机断言改红；有跳过才追加。
    var skip = done && fgSkipped > 0 ? ' · 跳过 ' + fgSkipped + ' 格' : '';
    var txt = done
      ? '共 ' + fgLastRun.length + ' 条结果 · OK ' + ok + ' / ERR ' + err + skip + ' · ' + ms + 'ms'
      : '运行中…';
    return '<span class="fg-run-sum-txt">' + txt + '</span>' +
      '<button class="btn ghost" type="button" data-fg-runcopy="1">复制</button>' +
      '<button class="btn ghost" type="button" data-fg-runeexportword="1">导出 Word</button>' +
      '<button class="btn ghost" type="button" data-fg-runexport="1">导出 JSON</button>';
  }
  function fgRunSummary(done) {
    var el = document.getElementById('fgRunSum');
    if (el) el.innerHTML = fgRunSummaryHtml(done);
  }
  function fgRunResultsText() {
    return fgLastRun.map(function (r) {
      var d = typeof r.data === 'string' ? r.data : JSON.stringify(r.data, null, 2);
      return '[' + (r.ok ? 'OK' : 'ERR') + '] ' + r.label + '\n入参: ' + JSON.stringify(r.args) + '\n' + d;
    }).join('\n\n');
  }
  function fgCopyRunResults() {
    var text = fgRunResultsText();
    if (!text) { toast('还没有运行结果', 'warn'); return; }
    var done = function () { toast('已复制 ' + fgLastRun.length + ' 条结果', 'ok'); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done).catch(function () { fgCopyFallback(text, done); });
    } else fgCopyFallback(text, done);
  }
  function fgCopyFallback(text, done) {
    var ta = document.createElement('textarea');
    ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
    document.body.appendChild(ta); ta.select();
    try { document.execCommand('copy'); done(); } catch (e) { toast('复制失败，请用「导出 JSON」', 'warn'); }
    ta.remove();
  }
  function fgExportRunResults() {
    if (!fgLastRun.length) { toast('还没有运行结果', 'warn'); return; }
    fgDownload('fgraph-run-' + Date.now() + '.json', {
      format: 'mowen.fgraph.run/1', at: new Date().toISOString(),
      simulate: fgState.settings.simulate, results: fgLastRun
    });
    toast('已导出运行结果', 'ok');
  }

  /* ---------- ④ 模板库：搜索 / 分类 ---------------------------------
     2026-11-11 用户裁定「彻底不用 localStorage」：移除「最近使用」记录
     （原本依赖 localStorage 追踪近期模板），模板仍按分类 + 搜索展示。 */
  function fgPresetToolsHtml() {
    return '<div class="fg-preset-tools">' +
      '<input type="text" class="fg-preset-search" id="fgPresetSearch" placeholder="搜模板名 / 说明 / 工具名 / 分类…" autocomplete="off" spellcheck="false">' +
      '<div class="fg-preset-chips"><button class="fg-preset-chip' + (fgPresetCat ? '' : ' fg-preset-chip-on') +
      '" type="button" data-fg-preset-cat="">全部 ' + FG_PRESETS.length + '</button>' +
      fgPresetGroups().map(function (g) {
        return '<button class="fg-preset-chip' + (fgPresetCat === g.key ? ' fg-preset-chip-on' : '') +
          '" type="button" data-fg-preset-cat="' + esc(g.key) + '">' + esc(g.label) + ' ' + g.items.length + '</button>';
      }).join('') +       '</div>' +
      '</div>';
  }
  /** 只 hidden 卡片，不重绘弹窗：输入光标不会丢。分类按钮与搜索框共用同一个状态。 */
  function fgPresetFilter() {
    var q = ((document.getElementById('fgPresetSearch') || {}).value || '').trim().toLowerCase();
    var list = document.querySelector('.fg-preset-list');
    if (!list) return;
    var cards = list.querySelectorAll('[data-fg-preset-card]'), i, el, sec, shown;
    for (i = 0; i < cards.length; i++) {
      el = cards[i];
      var hitCat = !fgPresetCat || el.getAttribute('data-fg-preset-group') === fgPresetCat;
      var hitQ = !q || (el.getAttribute('data-fg-preset-text') || '').toLowerCase().indexOf(q) >= 0;
      el.hidden = !(hitCat && hitQ);
    }
    var secs = list.querySelectorAll('.fg-preset-sec');
    for (i = 0; i < secs.length; i++) {
      sec = secs[i]; shown = 0;
      var inner = sec.querySelectorAll('[data-fg-preset-card]');
      for (var j = 0; j < inner.length; j++) if (!inner[j].hidden) shown++;
      sec.hidden = shown === 0;
    }
    var empty = list.querySelector('.fg-preset-none');
    if (empty) empty.hidden = !!list.querySelector('[data-fg-preset-card]:not([hidden])');
  }
  function fgPresetCardHtml(p, cat) {
    var text = p.name + ' ' + p.desc + ' ' + p.group + ' ' + fgPresetToolNames(p).join(' ');
    // ⚠ 卡片用 data-fg-preset-group，别碰 chip 的 data-fg-preset-cat：
    // document 委托里 closest('[data-fg-preset-cat]') 会先命中卡片，把「载入画布」吃成「切分类」。
    return '<div class="fg-preset-card" data-fg-preset-card="' + esc(p.id) + '" data-fg-preset-group="' + esc(cat) +
      '" data-fg-preset-text="' + esc(text) + '">' +
      '<div class="fg-preset-name">' + esc(p.name) + '</div>' +
      '<div class="fg-preset-desc">' + esc(p.desc) + '</div>' +
      '<div class="fg-preset-chain">' + esc(fgPresetToolNames(p).join(' → ')) + '</div>' +
      '<button class="btn ghost" type="button" data-fg-preset-load="' + esc(p.id) + '">载入画布</button></div>';
  }

  /* ---------- ⑤ 画布：按拓扑分层自动整理 ---------------------------------------
     手拖 / 连加节点容易把格子堆出可视区（.fg-canvas 是 overflow:hidden）。
     层级取最长入链，同层按顺序竖排；只改 x/y，不碰 edges，连线随 fgRenderCanvas 重算。 */
  function fgAutoLayout() {
    if (!fgState.graph.nodes.length) { toast('画布是空的', 'warn'); return; }
    var level = {}, byId = {}, row = {}, order = fgTopo(), i, j;
    fgState.graph.nodes.forEach(function (n) { byId[n.id] = n; level[n.id] = 0; });
    for (i = 0; i < order.length; i++) {
      for (j = 0; j < fgState.graph.edges.length; j++) {
        var e = fgState.graph.edges[j];
        if (e.from === order[i] && level[e.to] != null) level[e.to] = Math.max(level[e.to], level[order[i]] + 1);
      }
    }
    for (i = 0; i < order.length; i++) {
      var lv = level[order[i]];
      row[lv] = row[lv] || 0;
      byId[order[i]].x = 40 + lv * 210;
      byId[order[i]].y = 40 + row[lv] * 110;
      row[lv]++;
    }
    fgSave(); fgRenderCanvas(); fgFitView();
    fgStatus('已按拓扑整理 ' + order.length + ' 格布局');
    toast('已整理布局', 'ok');
  }

  /* ---------- ⑥ LLM 节点：系统角色 + 提示词 + 上个节点产出 -------------------------
     一格 LLM 节点就是一次单轮对话。system 是用户在检视器里定义的「系统角色」，
     prompt 是提示词模板；模板里的 ${upstream} 在运行时被直接上游的结果替换（对象
     自动转 JSON 文本），所以「提示 + 上个节点产出」是同一段文本，不需要第二套上下文
     组装口径。${input.text} / ${prev} / ${step.N} 与其它节点共用 fgResolveVal。
     离线模拟时本格给结构化模拟回答；取消「离线模拟」后真调 POST /api/ai/fgraph/llm，
     模型不可达也要交出带病因的降级文本，不能让后面的节点全部卡死。
     ⚠ FG_LLM_ROLES 与 FG_PRESETS 同口径：必须是合法 JSON（数组独立一行 `  ];` 收尾），
     function_graph_llm_test.go 会直接解析，钉住每个角色都有 system / prompt / ${upstream}。 */
  var FG_LLM_ROLES = [
    {"id":"assistant","label":"通用助手","desc":"按系统角色回答，带上游产出","system":"你是一个严谨的中文助手。只依据用户提供的上游产出作答，不要编造未给出的信息。","prompt":"请基于上个节点的产出作答，先给结论再给依据。\n\n【上个节点产出】\n${upstream}"},
    {"id":"summarize","label":"摘要提炼","desc":"把上游长文本压成要点","system":"你是一名文档摘要员。只使用给定文本里的信息，输出简洁的中文要点。","prompt":"把下面的内容提炼为 3 条要点：\n\n${upstream}"},
    {"id":"extract","label":"结构化抽取","desc":"把上游文本抽成 JSON","system":"你是一个信息抽取器。只输出合法 JSON，不要输出解释、代码块或多余文字。","prompt":"从下面的内容里抽取关键字段，输出一个 JSON 对象：\n\n${upstream}"},
    {"id":"rewrite","label":"改写翻译","desc":"按角色改写或翻译上游文本","system":"你是一名资深中文编辑，改写时保持事实不变、语气专业克制。","prompt":"请把下面的内容改写成通顺、简明的中文：\n\n${upstream}"}
  ];

  function fgLlmRole(id) {
    for (var i = 0; i < FG_LLM_ROLES.length; i++) if (FG_LLM_ROLES[i].id === id) return FG_LLM_ROLES[i];
    return null;
  }
  function fgLlmDefaults(id) {
    var r = fgLlmRole(id) || FG_LLM_ROLES[0];
    return { label: r.label, system: r.system, prompt: r.prompt, role: r.id };
  }
  /** 左侧「能力 → 大模型节点」的叶子：与其它工具叶同形，可拖可点，ref 是角色 id。 */
  function fgLlmLeavesHtml() {
    return FG_LLM_ROLES.map(function (r) {
      return '<div class="fg-leaf fg-llm-leaf" draggable="true" data-fg-add="llm" data-fg-ref="' + esc(r.id) +
        '" title="' + esc(r.label + ' · ' + r.desc) + '">' +
        '<span class="fg-arrow fg-arrow-leaf"></span>' +
        '<span class="fg-ico">' + fgLeafIcon() + '</span>' +
        '<span class="fg-body"><span class="fg-name">' + esc(r.label) +
        '</span><span class="fg-desc">' + esc(r.desc) + '</span></span></div>';
    }).join('');
  }
  /** 检视器：五个字段都走主片已有的 data-fg-val 通用写入（input 存、change 重绘画布）。 */
  function fgLlmInspectorHtml(n) {
    var role = fgLlmRole(n.role);
    var mode = fgState.settings.simulate
      ? '当前是<b>离线模拟</b>：本格给出结构化模拟回答，用来验系统角色与上游产出有没有拼对。'
      : '当前<b>真调模型</b>：本格请求 POST /api/ai/fgraph/llm；不可达时给带病因的降级文本。';
    return '<div class="fg-sec"><div class="fg-sh">LLM 节点 · ' + esc(n.label) + '</div><div class="fg-sb">' +
      '<div class="fg-llm-badge">' + esc(role ? role.label : '自定义角色') + ' · 提示词自动带上个节点产出</div>' +
      '<div class="fg-field"><label>系统角色（system）</label>' +
      '<textarea data-fg-val="system" rows="3" placeholder="例如：你是一名只依据给定材料作答的分析师">' + esc(n.system || '') + '</textarea></div>' +
      '<div class="fg-field"><label>提示词（prompt）</label>' +
      '<textarea data-fg-val="prompt" rows="5" placeholder="例如：请总结下面的内容：${upstream}">' + esc(n.prompt || '') + '</textarea></div>' +
      '<div class="fg-llm-insert"><button class="btn ghost" type="button" data-fg-insert-upstream="1">＋ 插入 ${upstream}</button></div>' +
      '<div class="fg-hintline">${upstream}＝直接上游结果（对象自动转 JSON 文本）；也认 ${input.text} / ${prev} / ${step.N}。系统角色同样支持这些模板。</div>' +
      '<div class="fg-llm-grid">' +
      '<div class="fg-field"><label>模型 ID（留空＝全局默认）</label><input type="text" data-fg-val="modelId" value="' + esc(n.modelId || '') + '" placeholder="留空用左侧配置里的模型"></div>' +
      '<div class="fg-field"><label>温度 0~2</label><input type="text" data-fg-val="temperature" value="' + esc(n.temperature == null ? '' : n.temperature) + '" placeholder="留空跟随模型配置"></div>' +
      '<div class="fg-field"><label>max tokens</label><input type="text" data-fg-val="maxTokens" value="' + esc(n.maxTokens == null ? '' : n.maxTokens) + '" placeholder="留空跟随模型配置"></div>' +
      '</div><div class="fg-hintline">' + mode + '</div>' +
      '<div class="fg-runbar"><button class="btn primary" type="button" data-fg-run="1">▶ 运行测试</button>' +
      '<button class="btn ghost" type="button" data-fg-run-llm="1">▶ 仅试跑本格</button>' +
      '<button class="btn ghost" type="button" data-fg-preview="node">预览本节点</button></div>' +
      '</div></div>';
  }
  /** 参数 JSON 预览用「未解析」的模板（要看见 ${upstream} 这个引用本身），运行结果回显用解析后的。 */
  function fgLlmPreviewArgs(n) {
    return {
      system: n.system || '', prompt: n.prompt || '',
      modelId: n.modelId || '', temperature: n.temperature == null ? '' : n.temperature,
      maxTokens: n.maxTokens == null ? '' : n.maxTokens
    };
  }
  function fgLlmText(v) {
    if (v === undefined || v === null) return '';
    return typeof v === 'string' ? v : JSON.stringify(v, null, 2);
  }
  function fgLlmNumber(v, min, max) {
    if (v === '' || v === undefined || v === null) return null;
    var f = Number(v);
    if (!isFinite(f) || f < min || f > max) return null;
    return f;
  }
  /** 把节点配置 + 运行上下文收成一次真请求的载荷。system / prompt 都过 fgResolveVal，
      所以「系统角色里引用上游」「提示词里插 ${upstream}」是同一条替换路径。 */
  function fgLlmRequest(n, ctx) {
    var up = ctx.prev === undefined ? '' : fgLlmText(ctx.prev);
    return {
      system: fgLlmText(fgResolveVal(String(n.system || ''), ctx)),
      prompt: fgLlmText(fgResolveVal(String(n.prompt || ''), ctx)),
      upstream: up,
      modelId: String(n.modelId || fgState.settings.modelId || ''),
      temperature: fgLlmNumber(n.temperature, 0, 2),
      maxTokens: fgLlmNumber(n.maxTokens, 1, 65536)
    };
  }
  function fgSimulateLLM(req) {
    var role = String(req.system || '').slice(0, 46) || '（未定义系统角色）';
    return '［离线模拟］系统角色：' + role + '\n提示词：' + String(req.prompt || '').slice(0, 300) +
      '\n上游产出：' + String(req.upstream || '（无上游产出）').slice(0, 300) +
      '\n\n（取消左侧「离线模拟」勾选后，本格会真调 /api/ai/fgraph/llm）';
  }
  function fgLlmFallback(req, cause) {
    return '［模型未响应·已降级］' + cause + '\n\n系统角色：' + String(req.system || '') +
      '\n提示词：' + String(req.prompt || '') +
      '\n上游产出：' + String(req.upstream || '').slice(0, 500);
  }
  function fgCallLLM(req) {
    if (fgState.settings.simulate) return Promise.resolve({ ok: true, data: fgSimulateLLM(req), cause: '' });
    var body = { system: req.system, prompt: req.prompt, modelId: req.modelId };
    if (req.temperature !== null) body.temperature = req.temperature;
    if (req.maxTokens !== null) body.maxTokens = req.maxTokens;
    return fgWithGuard(api('POST', '/api/ai/fgraph/llm', body), 25000).then(function (d) {
      if (d && d.ok && d.text) return { ok: true, data: d.text, cause: '' };
      var cause = (d && d.cause) || '模型未返回正文';
      return { ok: false, data: fgLlmFallback(req, cause), cause: cause };
    }).catch(function (e) {
      var cause = e && e.message ? e.message : 'LLM 接口不可用';
      return { ok: false, data: fgLlmFallback(req, cause), cause: cause };
    });
  }
  /** 返回 {ok,data,cause,args}：args 进结果区的「入参」回显，能直接核对提示词是否带上了游产出。 */
  function fgExecLLM(n, ctx) {
    var req = fgLlmRequest(n, ctx);
    var args = {
      system: req.system, prompt: req.prompt,
      upstream: String(req.upstream || '').slice(0, 600),
      model: req.modelId || '全局默认'
    };
    return fgCallLLM(req).then(function (r) {
      return { ok: r.ok, data: r.data, cause: r.cause, args: args };
    });
  }
  /** 单格试跑：入口文本 + 最近一次运行结果当上游，不必把整张图重跑一遍。 */
  function fgTestLLMNode() {
    var n = fgState.sel ? fgNode(fgState.sel) : null;
    if (!n || n.kind !== 'llm') { toast('先选中一个 LLM 节点', 'warn'); return; }
    var box = document.getElementById('fgRun');
    if (!box) return;
    fgEnsureRunDialog();
    var prev = fgLastRun.length ? fgLastRun[fgLastRun.length - 1].data : undefined;
    var ctx = { input: {}, prev: prev, steps: {} };
    for (var i = 0; i < fgState.graph.nodes.length; i++) {
      var nd = fgState.graph.nodes[i];
      if (nd.kind === 'input') {
        ctx.input = { value: nd.value, text: nd.value };
        if (prev === undefined) ctx.prev = nd.value;
        break;
      }
    }
    fgLastRun = []; fgRunStart = Date.now();
    box.innerHTML = '<div class="fg-run-sum" id="fgRunSum">' + fgRunSummaryHtml(false) + '</div>';
    fgExecLLM(n, ctx).then(function (r) {
      fgAppendResult('LLM · ' + n.label + (r.cause ? '（' + r.cause + '）' : ''), r.data, r.ok, null, null, r.args);
      box.insertAdjacentHTML('beforeend', '<div class="fg-note">✓ 单格试跑结束</div>');
      fgRunSummary(true);
      fgStatus('LLM 节点试跑完成');
    });
  }
  function fgLlmInsertUpstream() {
    var n = fgState.sel ? fgNode(fgState.sel) : null;
    if (!n || n.kind !== 'llm') return;
    n.prompt = String(n.prompt || '') + (n.prompt ? '\n' : '') + '${upstream}';
    fgSave(); fgRenderInspector(); fgRenderCanvas();
    toast('已在提示词末尾插入 ${upstream}', 'ok');
  }

  /* ---------- ⑦ 条件分支：让这张图真的会分叉（2026-11-09 第四轮） -----------------
     之前所有边无条件执行，图只是线性流水线。现在 condition 格读直接上游的产出做判断，
     从它拉出的第一条边＝「是」，第二条＝「否」，边中段的标签可以随时点着切换。
     运行期按「已决策的条件」算可达性：未命中分支及其**独占**下游跳过；若两条分支
     又汇到同一个输出格，那个格子仍会执行（存在一条启用的入边就算可达）。
     condition 自己透传上游，命中分支的第一格仍能吃到 ${upstream}。
     ⚠ FG_COND_ROLES 同 FG_LLM_ROLES / FG_PRESETS：合法 JSON，数组独立一行 `  ];` 收尾，
     function_graph_condition_test.go 会直接解析，钉住每枚角色都给了合法 op。 */
  var FG_COND_OPS = [
    { key: 'contains', label: '包含' }, { key: 'equals', label: '等于' },
    { key: 'not_empty', label: '非空' }, { key: 'gt', label: '大于' },
    { key: 'lt', label: '小于' }, { key: 'regex', label: '正则匹配' },
    { key: 'truthy', label: '为真' }
  ];
  var FG_COND_ROLES = [
    {"id":"has_text","label":"产出含关键词","desc":"上游文本包含指定词就走「是」","field":"","op":"contains","value":"示例"},
    {"id":"not_empty","label":"产出非空","desc":"上游有内容才继续，空白走「否」","field":"","op":"not_empty","value":""},
    {"id":"confidence","label":"置信度达标","desc":"按上游 confidence 字段设数值阈值","field":"confidence","op":"gt","value":"0.9"},
    {"id":"regex","label":"正则匹配","desc":"用正则筛上游 text 字段","field":"text","op":"regex","value":"要点|结论"}
  ];
  function fgCondRole(id) {
    for (var i = 0; i < FG_COND_ROLES.length; i++) if (FG_COND_ROLES[i].id === id) return FG_COND_ROLES[i];
    return null;
  }
  function fgCondDefaults(id) {
    var r = fgCondRole(id) || FG_COND_ROLES[0];
    return { label: r.label, field: r.field, op: r.op, value: r.value };
  }
  function fgCondOpLabel(op) {
    for (var i = 0; i < FG_COND_OPS.length; i++) if (FG_COND_OPS[i].key === op) return FG_COND_OPS[i].label;
    return op || '包含';
  }
  /** 左侧「能力 → 条件分支」的叶子：与其它能力叶同形，拖/点都能落一格。 */
  function fgCondLeavesHtml() {
    return FG_COND_ROLES.map(function (r) {
      return '<div class="fg-leaf fg-cond-leaf" draggable="true" data-fg-add="condition" data-fg-ref="' + esc(r.id) +
        '" title="' + esc(r.label + ' · ' + r.desc) + '">' +
        '<span class="fg-arrow fg-arrow-leaf"></span>' +
        '<span class="fg-ico">' + fgLeafIcon() + '</span>' +
        '<span class="fg-body"><span class="fg-name">' + esc(r.label) +
        '</span><span class="fg-desc">' + esc(r.desc) + '</span></span></div>';
    }).join('');
  }
  function fgCondSummary(n) {
    var f = n.field ? String(n.field) : '上游产出';
    return f + ' ' + fgCondOpLabel(n.op) + (n.value ? ' 「' + String(n.value).slice(0, 12) + '」' : '');
  }
  /** 画布上那条边的「是 / 否」标签。SVG 那层默认 pointer-events:none，样式里给标签反压回来。 */
  function fgEdgeBranchTag(e, i, mx, y) {
    if (!e.branch) return '';
    var yes = e.branch === 'true', label = yes ? '是' : '否';
    return '<g class="fg-edge-label" data-fg-branch="' + i + '">' +
      '<rect class="fg-edge-label-box' + (yes ? '' : ' fg-edge-label-no') + '" x="' + (mx - 13) + '" y="' + (y - 9) +
      '" width="26" height="17" rx="4"></rect>' +
      '<text class="fg-edge-label-txt" x="' + mx + '" y="' + (y + 3) + '" text-anchor="middle">' + label + '</text></g>';
  }
  function fgToggleBranch(i) {
    var e = fgState.graph.edges[i];
    if (!e || !e.branch) return;
    // 同一条件的两条出边互斥：切一条，另一条自动取反，别出现「两条都是」或「两条都否」。
    var want = e.branch === 'true' ? 'false' : 'true';
    fgState.graph.edges.forEach(function (x) {
      if (x.from !== e.from || !x.branch) return;
      x.branch = x === e ? want : (want === 'true' ? 'false' : 'true');
    });
    fgSave(); fgRenderCanvas();
    fgStatus('出边已换成「' + (want === 'true' ? '是' : '否') + '」分支，另一条自动取反');
  }
  /** 老工程 / 外部导入的图没有 branch 字段：按出边顺序补齐，别让两条边都算「是」。 */
  function fgNormalizeBranches() {
    var g = fgState.graph, changed = false;
    g.nodes.forEach(function (n) {
      if (n.kind !== 'condition') return;
      var hasYes = false;
      g.edges.forEach(function (e) {
        if (e.from !== n.id) return;
        if (!e.branch) { e.branch = hasYes ? 'false' : 'true'; changed = true; }
        if (e.branch === 'true') hasYes = true;
      });
    });
    if (changed) fgSave();
  }
  /** 从 condition 拉出的边按「已有几条是」自动定分支：首条「是」、次条及以后「否」。 */
  function fgBranchForNewEdge(from) {
    var src = fgNode(from);
    if (!src || src.kind !== 'condition') return null;
    var yes = 0;
    fgState.graph.edges.forEach(function (e) {
      if (e.from === from && (e.branch || 'true') === 'true') yes++;
    });
    return yes ? 'false' : 'true';
  }

  /* ---------- 条件求值 ---------- */
  function fgCondPick(up, field) {
    var v = up, parts = String(field || '').split('.').filter(function (x) { return x !== ''; });
    for (var i = 0; i < parts.length; i++) {
      if (v === null || v === undefined || typeof v !== 'object') return undefined;
      v = v[parts[i]];
    }
    return v;
  }
  function fgCondText(v) {
    if (v === undefined || v === null) return '';
    return typeof v === 'string' ? v : typeof v === 'object' ? JSON.stringify(v) : String(v);
  }
  /** 返回 {hit,args,data,why}：args 进结果区「入参」回显，data 是这一格展示的判定说明。 */
  function fgCondEvaluate(n, up, ctx) {
    var field = String(n.field || ''), op = n.op || 'contains';
    var picked = fgCondPick(up, field), text = fgCondText(picked);
    var cmp = fgCondText(fgResolveVal(String(n.value == null ? '' : n.value), ctx || { input: {}, prev: up, steps: {} }));
    var hit = false, why = '';
    if (op === 'contains') { if (!cmp) { why = '比较值为空，判定为「否」'; } else hit = text.indexOf(cmp) >= 0; }
    else if (op === 'equals') hit = text === cmp;
    else if (op === 'not_empty') hit = text.trim() !== '';
    else if (op === 'gt' || op === 'lt') {
      var a = Number(text), b = Number(cmp);
      if (text === '' || cmp === '' || !isFinite(a) || !isFinite(b)) why = '两侧不是可比较的数值，判定为「否」';
      else hit = op === 'gt' ? a > b : a < b;
    } else if (op === 'regex') {
      try { hit = new RegExp(cmp).test(text); if (!cmp) why = '正则为空，判定为「否」'; }
      catch (e) { why = '正则不合法：' + e.message; }
    } else if (op === 'truthy') {
      hit = typeof picked === 'boolean' ? picked : typeof picked === 'number' ? picked !== 0
        : Array.isArray(picked) ? picked.length > 0 : typeof picked === 'object' && picked !== null
          ? Object.keys(picked).length > 0 : text.trim() !== '';
    } else why = '未知运算符 ' + op;
    var args = {
      field: field || '（整个上游）', op: op, value: cmp,
      picked: text.slice(0, 400), branch: hit ? 'true（是）' : 'false（否）'
    };
    var data = {
      result: hit ? '命中「是」分支' : '走「否」分支',
      field: field || '(upstream)', op: fgCondOpLabel(op), compare: cmp,
      actual: text.slice(0, 400), note: why || (hit ? '条件成立' : '条件不成立')
    };
    return { hit: hit, args: args, data: data, why: why };
  }
  function fgCondPreviewArgs(n) {
    return { field: String(n.field || ''), op: n.op || 'contains', value: String(n.value == null ? '' : n.value) };
  }
  /** 整图预览才带分支去向：仍塞在 args 当作「参数」，不往 step 上加第六个字段，
      与 jsonflow 最小生成集（每格只有 seq/kind/tool/args/params）保持一致。 */
  function fgCondBranchArgs(n) {
    var a = fgCondPreviewArgs(n), yes = [], no = [];
    fgState.graph.edges.forEach(function (e) {
      if (e.from !== n.id) return;
      var t = fgNode(e.to);
      if (t) (e.branch === 'false' ? no : yes).push(t.label || t.ref || t.kind);
    });
    a.trueBranch = yes.join(' / ') || '（未连接）';
    a.falseBranch = no.join(' / ') || '（未连接）';
    return a;
  }
  function fgCondInspectorHtml(n) {
    var opts = FG_COND_OPS.map(function (o) {
      return '<option value="' + o.key + '"' + ((n.op || 'contains') === o.key ? ' selected' : '') + '>' + esc(o.label) + '</option>';
    }).join('');
    return '<div class="fg-sec"><div class="fg-sh">条件节点 · ' + esc(n.label) + '</div><div class="fg-sb">' +
      '<div class="fg-cond-badge">读直接上游的产出做判断：从本格拉出的第一条边是「是」，第二条是「否」；点连线中段的标签可以互换。未命中分支及其独占下游会被跳过。</div>' +
      '<div class="fg-cond-grid">' +
      '<div class="fg-field"><label>取值字段（留空＝整个上游）</label><input type="text" data-fg-val="field" value="' + esc(n.field || '') + '" placeholder="如 text / confidence / blocks.0.text"></div>' +
      '<div class="fg-field"><label>运算符</label><select data-fg-val="op">' + opts + '</select></div>' +
      '</div>' +
      '<div class="fg-field"><label>比较值（支持 ${input.text} / ${prev}）</label><input type="text" data-fg-val="value" value="' + esc(n.value == null ? '' : n.value) + '" placeholder="关键词、数值或正则；「非空」「为真」不用填"></div>' +
      '<div class="fg-hintline">上游是对象时按 <code>.</code> 逐层取字段（也认数组下标），取不到按空值处理；本格透传上游，命中分支里 <code>${upstream}</code> 仍是原来的产出。</div>' +
      '<div class="fg-runbar"><button class="btn primary" type="button" data-fg-run="1">▶ 运行测试</button>' +
      '<button class="btn ghost" type="button" data-fg-run-cond="1">▶ 仅试跑本格</button>' +
      '<button class="btn ghost" type="button" data-fg-preview="node">预览本节点</button></div>' +
      '</div></div>';
  }
  /** 单格试跑：拿最近一次运行结果（或入口文本）当上游，不用把整张图重跑。 */
  function fgTestCondNode() {
    var n = fgState.sel ? fgNode(fgState.sel) : null;
    if (!n || n.kind !== 'condition') { toast('先选中一个条件节点', 'warn'); return; }
    var box = document.getElementById('fgRun');
    if (!box) return;
    fgEnsureRunDialog();
    var prev = fgLastRun.length ? fgLastRun[fgLastRun.length - 1].data : undefined;
    var ctx = { input: {}, prev: prev, steps: {} };
    for (var i = 0; i < fgState.graph.nodes.length; i++) {
      var nd = fgState.graph.nodes[i];
      if (nd.kind === 'input') {
        ctx.input = { value: nd.value, text: nd.value };
        if (prev === undefined) ctx.prev = nd.value;
        break;
      }
    }
    var d = fgCondEvaluate(n, ctx.prev, ctx);
    fgLastRun = []; fgSkipped = 0; fgRunStart = Date.now();
    box.innerHTML = '<div class="fg-run-sum" id="fgRunSum">' + fgRunSummaryHtml(false) + '</div>';
    fgAppendResult('条件 · ' + n.label + (d.hit ? ' → 是' : ' → 否'), d.data, true, null, null, d.args);
    box.insertAdjacentHTML('beforeend', '<div class="fg-note">✓ 单格试跑结束</div>');
    fgRunSummary(true); fgStatus('条件节点试跑：' + (d.hit ? '命中「是」' : '走「否」'));
  }

  /* ---------- 分支可达性 ----------
     每个节点执行前按「目前已作出的决策」实时算一次：所有入边都来自未启用源 / 未命中分支
     就跳过。memo 不跨节点缓存 —— 决策是随执行推进逐步写入的。busy 兜住有环的旧工程。 */
  function fgBranchEnabled(id, decisions) {
    var edges = fgState.graph.edges, byId = {}, memo = {}, busy = {}, i;
    var nodes = fgState.graph.nodes;
    for (i = 0; i < nodes.length; i++) byId[nodes[i].id] = nodes[i];
    function enabled(x) {
      if (memo[x] !== undefined) return memo[x];
      if (busy[x]) return false;
      busy[x] = true;
      var ins = edges.filter(function (e) { return e.to === x; }), ok = true, j, e, src, d;
      if (ins.length) {
        ok = false;
        for (j = 0; j < ins.length; j++) {
          e = ins[j]; src = byId[e.from];
          if (!src || !enabled(e.from)) continue;
          if (src.kind === 'condition') {
            d = decisions[e.from];
            if (d === undefined || String(e.branch || 'true') !== (d ? 'true' : 'false')) continue;
          }
          ok = true; break;
        }
      }
      busy[x] = false; memo[x] = ok;
      return ok;
    }
    return enabled(id);
  }
  /** 只认「启用且分支命中」的那条入边，别让被跳过的旧结果混进 ${upstream}。 */
  function fgUpstreamFor(id, upstream, decisions) {
    var edges = fgState.graph.edges;
    for (var i = 0; i < edges.length; i++) {
      var e = edges[i];
      if (e.to !== id) continue;
      var src = fgNode(e.from);
      if (!src || !fgBranchEnabled(e.from, decisions)) continue;
      if (src.kind === 'condition') {
        var d = decisions[e.from];
        if (d === undefined || String(e.branch || 'true') !== (d ? 'true' : 'false')) continue;
      }
      if (upstream[e.from] !== undefined) return upstream[e.from];
    }
    return null;
  }
  function fgSkipNote(n, box) {
    fgSkipped++;
    box.insertAdjacentHTML('beforeend', '<div class="fg-note fg-skip">↷ 跳过「' + esc(n.label) + '」（所在分支未命中）</div>');
  }

  /* ---------- ⑧ 从主片腾行挪来的两枚弹窗（逻辑不变，只为守住 1000 行红线） ----------
     两片同属主 IIFE，函数提升保证主片底部 fgBindGlobal() 的点击委托照常调到。 */
  /** 使用逻辑：四步引导卡的正本在 01i 的 <template id="fgHelpCard">，开窗时 clone 进来；
   *  空画布不再常驻大卡片，只留一行短提示。四条关窗路径（头 × / 底部「关闭」/ 点遮罩 / Esc）
   *  都只收这一扇窗，不碰背后工作台标签。 */
  function fgHelpDialog() {
    var body = '<div class="fg-help">' +
      '<p>Function Graph 把一次「工具调用 / 模型调用 / 条件判断」画成一格节点，用连线把上游结果交给下游，最后按拓扑顺序逐步执行。函数与图都存在本机浏览器里。</p>' +
      '<details>' +
      '<summary>详细步骤与参数说明</summary>' +
      '<ol>' +
      '<li><b>入口</b>：点「＋ 输入节点」，再点这枚节点，在弹出的属性窗体里填参数名与值，作为整张图的输入。</li>' +
      '<li><b>处理格</b>：左侧「工具」树来自系统全局注册表，按「大类 → 细分组」分类（与能力自检面板同一套口径），展开分类后拖（或点）工具进画布即成一格；搜索框可直接搜分类名。「✨ AI 生成函数」用 function calling 让模型交出一枚 <code>name / description / parameters / steps</code> 函数，注册进「能力」树后可反复拖用。左侧「模板」树与工具栏「▤ 模板库」内置 29 张现成的图（含读取图片做 OCR、大模型链路与条件分支），点一下整张载入、直接可测。「能力 → 大模型节点」的四种角色（或工具栏「✦ LLM 节点」）拖进画布，就是一格可定义系统角色与提示词的模型调用；「能力 → 条件分支」或画布右下「◇ 条件节点」加一格判断，按上游产出走「是 / 否」两条边。</li>' +
      '<li><b>连线</b>：从上游节点右侧端口拖到下游节点左侧端口；点连线中段的 × 删边。从条件格拉出的第一条边是「是」、第二条是「否」，点边上的「是 / 否」标签可切换。最后放「＋ 输出节点」收结果。</li>' +
      '<li><b>配参</b>：点节点上的「✎ 点击编辑属性」才弹属性窗体（卡片其余位置按住即拖动节点），在窗体里填这枚工具的参数（节点卡上会直接列出已配的属性）；值可写 <code>${input.名字}</code>、<code>${upstream}</code>（直接上游结果）、<code>${prev}</code> 或 <code>${step.N}</code>。LLM 节点改「系统角色」「提示词」与模型 ID / 温度 / max tokens，点「＋ 插入 ${upstream}」把上个节点产出拼进提示词；条件节点填取值字段、运算符与比较值。</li>' +
      '<li><b>测试</b>：点「运行测试」按拓扑逐步执行，节点在画布上逐格高亮，画布下方的结果坞逐格显示实际入参与返回值，顶部汇总 OK / ERR、跳过格数与耗时，可一键「复制」或「导出」；不再弹结果窗体。默认勾「离线模拟」（按工具族给结构化结果，用来验传参）；取消后工具走 <code>/api/tools/execute</code>、LLM 格走 <code>/api/ai/fgraph/llm</code>（system + prompt 两条消息）真调模型，不可达时给带病因的降级文本，下游继续跑。未命中的分支及其独占下游会跳过；两条分支又汇到同一格时该格仍执行。LLM / 条件格都可「▶ 仅试跑本格」。</li>' +
      '<li><b>打包与预览</b>：函数叶上的 ⤓ 导出单枚 <code>*.function.json</code>；「导出工程 / 导入工程」存整张图；工具栏「预览参数 JSON」用 jsonflow 数据浏览器看<b>整图</b>调用序列，属性窗体里「预览本节点」只看这一格；「⤢ 整理布局」按拓扑分层重排节点。</li>' +
      '</ol>' +
      '</details>' +
      '<div class="fg-help-tip">模型没配、连不上或 20 秒内没响应时，AI 生成会自动退回本地启发式函数，离线也能走完整条流程。要真正用 function calling，先在「模型配置值表」里配一条可达模型。</div>' +
      '</div>';
    var dlg = fgDialog('Function Graph · 用法', 680, body);
    // 卡片插在导语与「详细步骤」之间；只 clone 不重抄 HTML，改文案不必两处同步。
    var help = dlg.body.querySelector('.fg-help');
    var tpl = document.getElementById('fgHelpCard');
    if (help && tpl && tpl.content) {
      var det = help.querySelector('details');
      var card = tpl.content.cloneNode(true);
      if (det) help.insertBefore(card, det); else help.appendChild(card);
    }
    // Esc 必须只收这一扇：wfDialog 自己的 keydown 挂在 overlay 上，焦点不在窗里时
    // document 那句「Esc 关所有 .modal」会抢先，把背后的工作台标签一起带走。
    // 捕获段先拦；从 × / 遮罩 / 底部按钮关掉后，下一次按键时监听自行摘除。
    var overlay = dlg.body.closest('.dialog-overlay');
    var onKey = function (e) {
      if (!overlay || !overlay.isConnected) { document.removeEventListener('keydown', onKey, true); return; }
      if (e.key !== 'Escape') return;
      e.preventDefault(); e.stopPropagation();
      document.removeEventListener('keydown', onKey, true);
      dlg.close();
    };
    document.addEventListener('keydown', onKey, true);
    var ok = document.createElement('button');
    ok.className = 'btn primary'; ok.type = 'button'; ok.textContent = '关闭';
    ok.addEventListener('click', function () {
      document.removeEventListener('keydown', onKey, true);
      dlg.close();
    });
    dlg.foot.appendChild(ok);
  }

  /* ---------- AI 生成函数（function calling） ---------- */
  function fgAiGenDialog() {
    var body = '<div class="fg-gen">' +
      '<div class="fg-field"><label>描述你要造的函数</label>' +
      '<textarea id="fgGenDesc" rows="3" placeholder="例如：输入城市名，查天气并汇总成一句话"></textarea></div>' +
      '<div class="fg-hintline">会强制模型调用 <code>mowen_create_function</code> 交出结构化定义；模型没配或连不上时退回本地启发式，离线也能用。</div>' +
      '<div class="fg-field"><label>模型配置 ID（可留空＝全局默认）</label>' +
      '<input type="text" id="fgGenModel" value="' + esc(fgState.settings.modelId || '') + '" placeholder="留空用全局默认模型"></div>' +
      '<div id="fgGenOut" class="fg-note"></div></div>';
    var dlg = fgDialog('AI 生成函数 · Function Graph', 560, body);
    var run = document.createElement('button');
    run.className = 'btn primary'; run.type = 'button'; run.textContent = '生成';
    run.addEventListener('click', function () {
      var desc = (dlg.body.querySelector('#fgGenDesc').value || '').trim();
      var out = dlg.body.querySelector('#fgGenOut');
      if (!desc) { toast('请先描述需求', 'warn'); return; }
      fgState.settings.modelId = (dlg.body.querySelector('#fgGenModel').value || '').trim();
      fgSave();
      run.disabled = true; out.textContent = '正在调用模型…';
      fgGenerate(desc).then(function (r) {
        fgRegisterFunction(r.fn);
        out.textContent = r.cause ? '本地兜底：' + r.cause : '已由模型生成：' + r.fn.name;
        toast('函数已加入「能力」：' + r.fn.name, 'ok');
        run.disabled = false;
        fgRenderAll();
      }).catch(function (e) { out.textContent = '生成失败：' + (e && e.message ? e.message : e); run.disabled = false; });
    });
    var cancel = document.createElement('button');
    cancel.className = 'btn ghost'; cancel.type = 'button'; cancel.textContent = '关闭';
    cancel.addEventListener('click', function () { dlg.close(); });
    dlg.foot.appendChild(cancel); dlg.foot.appendChild(run);
  }

  /* ---------- ⑤ 服务端存档：目录 + 画布树（2026-11-11）-----------------------------
     用户裁定：画布从「纯 localStorage」迁到服务端 SQLite，左侧加一棵「我的画布」树——
     可新建目录、新建画布、点击打开、删除。保存时弹一个输入框录入名称（其余随图一起落库）。 */

  // 当前正在编辑的画布在服务端的身份；id 为空表示「还没存过」的本地草稿。
  var fgCurrentCanvas = { id: '', name: '', folderId: '', dirty: false };

  function fgEsc(s) {
    return String(s == null ? '' : s).replace(/&/g, '&amp;').replace(/</g, '&lt;')
      .replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  }
  // fgSave 已改为只标脏（见主片）：任何改动先置 dirty，真正落盘在 fgSaveCanvas 走服务端。
  function fgMarkDirty() { fgCurrentCanvas.dirty = true; fgUpdateSaveHint(); }
  function fgUpdateSaveHint() {
    var s = document.getElementById('fgStatus');
    if (!s) return;
    var name = fgCurrentCanvas.name || '未命名画布';
    s.textContent = (fgCurrentCanvas.id ? '画布：' + name : '草稿：' + name) + (fgCurrentCanvas.dirty ? ' ● 未保存' : '');
  }

  // 存档组（拉树 / 渲染 / 新建 / 保存 / 打开 / 改名 / 删除 / 名称弹窗）2026-11-11 整体搬到
  // app.js/17-function-graph-tree.js：左栏改成多级文件树 + 右键菜单后逻辑翻倍，本片已贴
  // 1000 行红线。同一主 IIFE、函数声明提升，主片里的调用点一个都不用改。
