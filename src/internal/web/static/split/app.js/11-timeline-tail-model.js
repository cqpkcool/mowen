  function rtArray(v) {
    if (!v) return [];
    if (Array.isArray(v)) return v;
    if (typeof v === 'string') {
      if (!v.trim()) return [];
      try { var p = JSON.parse(v); return Array.isArray(p) ? p : []; } catch (e) { return []; }
    }
    return [];
  }
  function rtObject(v) {
    if (!v) return {};
    if (typeof v === 'object' && !Array.isArray(v)) return v;
    if (typeof v === 'string') {
      if (!v.trim()) return {};
      try { var p = JSON.parse(v); return (p && typeof p === 'object' && !Array.isArray(p)) ? p : {}; } catch (e) { return {}; }
    }
    return {};
  }

  // 把可能带转义换行符的原始文本，尽可能格式化成可读形式。
  // 优先当 JSON 美化；不是 JSON 则把 \n / \t 还原为真实空白。
  function formatRawText(s) {
    if (s == null) return '';
    var str = String(s).trim();
    if (!str) return '';
    // 外层是 JSON 字符串（含引号）时先解一次
    if (str.length > 1 && str.charAt(0) === '"' && str.charAt(str.length - 1) === '"') {
      try { str = JSON.parse(str); } catch (e) {}
    }
    // 尝试当对象/数组 JSON 美化
    try {
      var p = JSON.parse(str);
      if (p && typeof p === 'object') return JSON.stringify(p, null, 2);
    } catch (e) {}
    // 还原字面量换行/制表符
    return str.replace(/\\n/g, '\n').replace(/\\t/g, '\t').replace(/\\r/g, '\r').replace(/\\"/g, '"');
  }

  // 判断文本是否适合单行展示
  function isSingleLineFormatted(s) {
    if (!s) return true;
    var str = String(s).trim();
    if (str.indexOf('\n') !== -1) return false;
    if (str.indexOf('\\n') !== -1) return false;
    return str.length < 80;
  }

  // 可折叠分区：head 点击切换 body 显隐。
  // content 必须是单个 DOM 元素（可用 DocumentFragment 包多个）。
  function collapsibleSection(title, content, expanded) {
    var wrap = el('div', 'rt-section');
    var head = el('div', 'rt-section-head');
    var indicator = el('span', 'rt-section-indicator', expanded ? '\u25bc' : '\u25b6');
    var titleSpan = el('span', 'rt-section-title', title);
    head.appendChild(indicator);
    head.appendChild(titleSpan);
    var secBody = el('div', 'rt-section-body');
    secBody.appendChild(content);
    if (!expanded) secBody.style.display = 'none';
    head.addEventListener('click', function () {
      var isOpen = secBody.style.display !== 'none';
      secBody.style.display = isOpen ? 'none' : 'block';
      indicator.textContent = isOpen ? '\u25b6' : '\u25bc';
    });
    wrap.appendChild(head);
    wrap.appendChild(secBody);
    return wrap;
  }

  // 单轮卡片：返回可折叠 timeline 节点（与 #traceTimeline 共用样式系统）
  //   head: 第 N 轮 + 元信息 chips
  //   body: 提交配置 + 注册提交的工具 + 提交消息(来源标注) + 模型返回 + 重复对比
  function renderRoundCard(rt) {
    var rtMsgs = rtArray(rt.submittedMessages);
    var rtCfg = rtObject(rt.submittedConfig);
    var rtTools = rtArray(rt.submittedTools);
    var rtTokens = rtObject(rt.returnedTokens);
    var rtToolCalls = rtArray(rt.returnedToolCalls);
    var rtToolsExec = rtArray(rt.toolsExecuted);

    // ---- head 元信息（chips） ----
    var metaWrap = el('span', 'rt-round-meta');
    metaWrap.style.display = 'flex';
    metaWrap.style.gap = '6px';
    metaWrap.style.flexWrap = 'wrap';
    metaWrap.style.alignItems = 'center';
    metaWrap.appendChild(el('span', 'rt-chip', (rt.durationMs || 0) + ' ms'));
    if (rt.returnedFinishReason) metaWrap.appendChild(el('span', 'rt-chip', 'finish=' + rt.returnedFinishReason));
    var toolN = rtToolsExec.length || rtToolCalls.length;
    if (toolN) metaWrap.appendChild(el('span', 'rt-chip tool', '工具×' + toolN));
    metaWrap.appendChild(el('span', 'rt-chip', '消息×' + rtMsgs.length));
    if (rt.loopDetected) metaWrap.appendChild(el('span', 'rt-chip loop', '⚠ 空转 streak=' + rt.loopStreak));

    // ---- body 主体：树形分类结构 ----
    var body = el('div', 'tl-round-body');

    // ====== 流入数据（上游输入）======
    var inflowWrap = el('div', 'rt-tree-group');

    // 提交消息（来源标注）
    var srcCount = {};
    rtMsgs.forEach(function (m) { var s = m && m.source ? m.source : 'unannotated'; srcCount[s] = (srcCount[s] || 0) + 1; });
    var msgsFrag = document.createDocumentFragment();
    if (Object.keys(srcCount).length) {
      var statWrap = el('div', 'rt-src-stat');
      Object.keys(srcCount).sort().forEach(function (s) {
        statWrap.appendChild(el('span', 'rt-src rt-src-' + srcClass(s), s + ' × ' + srcCount[s]));
      });
      msgsFrag.appendChild(statWrap);
    }
    var subWrap = el('div', 'rt-msgs');
    rtMsgs.forEach(function (m, mi) {
      var row = el('div', 'rt-msg');
      row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
      row.appendChild(el('span', 'rt-src rt-src-' + srcClass(m && m.source), (m && m.source) || 'unannotated'));
      row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
      // content 可能是多模态块数组（用户消息带图时后端就是数组）→ rtMsgContentEl 出原文+缩略图；
      // 裸 String() 只会印出「[object Object], [object Object]」（2026-10-22 用户截图那两个对象）。
      var c = rtMsgContentEl(m);
      row.appendChild(c);
      subWrap.appendChild(row);
    });
    msgsFrag.appendChild(subWrap);
    inflowWrap.appendChild(collapsibleSection('提交消息（' + rtMsgs.length + ' 条）', msgsFrag, false));

    body.appendChild(collapsibleSection('流入数据（上游输入）', inflowWrap, false));

    // ====== 节点配置 ======
    var cfgKeys = Object.keys(rtCfg);
    if (cfgKeys.length) {
      var cfgWrap = el('div', 'rt-cfg');
      cfgKeys.sort().forEach(function (k) {
        var kv = el('span', 'rt-cfg-kv');
        kv.appendChild(el('span', 'rt-cfg-k', k));
        kv.appendChild(el('span', 'rt-cfg-v', String(rtCfg[k])));
        cfgWrap.appendChild(kv);
      });
      body.appendChild(collapsibleSection('节点配置（模型/温度/工具）', cfgWrap, false));
    }

    // ====== 可用工具（tool definitions）======
    if (rtTools.length) {
      var toolsWrap = el('div', 'rt-tools');
      rtTools.forEach(function (t, ti) {
        var def = t && (t.function || t);
        var tname = (def && def.name) || (t && t.name) || '(未命名)';
        var tdescRaw = (def && def.description) || '';
        var tdesc = formatRawText(tdescRaw);
        var params = (def && def.parameters) || (t && t.parameters) || null;
        var props = params && typeof params.properties === 'object' ? Object.keys(params.properties) : [];
        var required = params && Array.isArray(params.required) ? params.required : [];
        var hasParams = props.length > 0;
        var row = el('div', 'rt-tool');
        var head = el('div', 'rt-tool-head');
        head.appendChild(el('span', 'rt-tool-name', (ti + 1) + '. ' + tname));
        if (tdesc) {
          var desc = document.createElement('span');
          desc.className = 'rt-tool-desc';
          // 单行直接展示；多行折叠为摘要，点击展开
          if (isSingleLineFormatted(tdesc)) {
            desc.textContent = tdesc.length > 80 ? tdesc.slice(0, 80) + '\u2026' : tdesc;
          } else {
            var firstLine = tdesc.split('\n')[0].trim();
            desc.textContent = (firstLine.length > 70 ? firstLine.slice(0, 70) + '\u2026' : firstLine) + ' \u00b7 \u5c55\u5f00';
            desc.style.cursor = 'pointer';
            desc.title = '\u70b9\u51fb\u5c55\u5f00\u5b8c\u6574\u63cf\u8ff0';
            var descDetail = el('div', 'rt-tool-desc-detail');
            var descPre = el('pre', 'rt-tool-desc-pre');
            descPre.textContent = tdesc;
            descDetail.appendChild(descPre);
            row.appendChild(descDetail);
            desc.addEventListener('click', function (e) {
              e.stopPropagation();
              descDetail.classList.toggle('active');
            });
          }
          head.appendChild(desc);
        }
        var meta = el('span', 'rt-tool-meta');
        meta.textContent = '参数 ' + props.length + ' / 必填 ' + required.length;
        head.appendChild(meta);
        row.appendChild(head);
        if (hasParams) {
          var detail = el('div', 'rt-tool-detail');
          var detailInner = el('pre', 'rt-tool-params');
          detailInner.textContent = JSON.stringify(params, null, 2);
          detail.appendChild(detailInner);
          row.appendChild(detail);
          head.style.cursor = 'pointer';
          head.title = '点击展开/收起参数 schema';
          head.addEventListener('click', function () { detail.classList.toggle('active'); });
        }
        toolsWrap.appendChild(row);
      });
      body.appendChild(collapsibleSection('注册提交的工具（' + rtTools.length + ' 个）', toolsWrap, true));
    }

    // ====== 流出数据（本节点产出）======
    var outflowWrap = el('div', 'rt-tree-group');

    // 模型返回
    var respFrag = document.createDocumentFragment();
    if (rt.returnedContent) {
      var contentBox = el('div', 'rt-returned');
      contentBox.textContent = rt.returnedContent;
      respFrag.appendChild(contentBox);
    }
    if (rt.returnedReasoning) {
      respFrag.appendChild(el('div', 'rt-sub sub2', '推理 (reasoning)'));
      var rb = el('div', 'rt-returned reasoning');
      rb.textContent = rt.returnedReasoning;
      respFrag.appendChild(rb);
    }
    if (rtToolCalls.length) {
      respFrag.appendChild(el('div', 'rt-sub sub2', '请求的工具调用（' + rtToolCalls.length + '）'));
      var tcWrap = el('div', 'rt-toolcalls');
      rtToolCalls.forEach(function (tc) {
        var tcr = el('div', 'rt-toolcall');
        var tname = (tc && tc.name) || '(未知)';
        var targsRaw = (tc && tc.arguments) || '';
        var targs = formatRawText(targsRaw);
        var isSingle = isSingleLineFormatted(targs);
        var head = el('div', 'rt-tc-head');
        head.appendChild(el('span', 'rt-tc-name', tname));
        if (!isSingle) {
          var expand = el('span', 'rt-tc-toggle', '\u5c55\u5f00');
          head.appendChild(expand);
        }
        tcr.appendChild(head);
        var ta = el('pre', 'rt-tc-args' + (isSingle ? ' inline' : ''));
        ta.textContent = targs;
        tcr.appendChild(ta);
        if (!isSingle) {
          head.style.cursor = 'pointer';
          head.title = '点击展开/收起参数';
          head.addEventListener('click', function () {
            var active = ta.classList.toggle('expanded');
            expand.textContent = active ? '\u6536\u8d77' : '\u5c55\u5f00';
          });
        }
        tcWrap.appendChild(tcr);
      });
      respFrag.appendChild(tcWrap);
    }

    if (rtTokens.prompt || rtTokens.completion || rtTokens.total) {
      respFrag.appendChild(el('div', 'rt-sub sub2', 'Token：prompt=' + (rtTokens.prompt || 0) +
        ' completion=' + (rtTokens.completion || 0) + ' total=' + (rtTokens.total || 0)));
    }

    // 模型返回文本（从 respFrag 中提取出来作为流出数据的子项）
    outflowWrap.appendChild(collapsibleSection('模型返回文本', respFrag, false));

    // ====== 工具执行结果 ======
    if (rtToolsExec.length) {
      var execWrap = el('div', 'rt-tools-exec');
      rtToolsExec.forEach(function (te, i) {
        execWrap.appendChild(el('div', 'rt-tool-exec-item', (i+1) + '. ' + te));
      });
      body.appendChild(collapsibleSection('工具执行结果（' + rtToolsExec.length + ' 个）', execWrap, false));
    }

    body.appendChild(collapsibleSection('流出数据（本节点产出）', outflowWrap, false));

    // ====== 报错信息 ======
    var errWrap = el('div', 'rt-error-group');
    if (rt.loopDetected) {
      errWrap.appendChild(el('div', 'rt-err', '⚠ 空转检测：streak=' + (rt.loopStreak || '')));
    } else {
      errWrap.appendChild(el('div', 'rt-empty', '无'));
    }
    body.appendChild(collapsibleSection('报错信息', errWrap, false));

    // 重复对比
    if (rt.loopDetected) {
      var diffWrap = renderContentDiff(rt.loopPrevContent || '', rt.loopCurContent || '');
      body.appendChild(collapsibleSection('⚠ 文本空转：本轮与上轮 content 逐字对比', diffWrap, true));
    }

    var colorKey = rt.loopDetected ? 'round-loop' : 'round';
    return tlNode(colorKey, '第 ' + rt.round + ' 轮', metaWrap, 'round', body, rt.round);
  }

  // 轻量指纹（djb2），用于「内容是否同一份」的快速肉眼比对。
  function rtFingerprint(s) {
    var h = 5381;
    for (var i = 0; i < s.length; i++) { h = ((h << 5) + h + s.charCodeAt(i)) | 0; }
    return (h >>> 0).toString(16).padStart(8, '0');
  }

  // 把文本按「公共前缀 / 差异段 / 公共后缀」三段渲染，差异段高亮。
  function rtDiffSegments(text, pre, sufStart) {
    var frag = document.createDocumentFragment();
    if (pre > 0) frag.appendChild(el('span', 'rt-dseg same', text.slice(0, pre)));
    var mid = text.slice(pre, sufStart);
    if (mid) frag.appendChild(el('span', 'rt-dseg diff', mid));
    else frag.appendChild(el('span', 'rt-dseg empty', '∅'));
    if (sufStart < text.length) frag.appendChild(el('span', 'rt-dseg same', text.slice(sufStart)));
    return frag;
  }

  // 细粒度对比两段 content：字符数/行数/指纹 + 首个差异位置 + 公共前后缀对齐高亮。
  function renderContentDiff(prev, cur) {
    var box = el('div', 'rt-diff');
    var p = prev == null ? '' : String(prev);
    var c = cur == null ? '' : String(cur);
    var pr = Array.from(p), cr = Array.from(c);
    var identical = p === c;

    // 概要度量行
    var stat = el('div', 'rt-diff-stat');
    stat.appendChild(el('span', 'rt-chip', '上轮 ' + pr.length + ' 字符 / ' + p.split('\n').length + ' 行'));
    stat.appendChild(el('span', 'rt-chip', '本轮 ' + cr.length + ' 字符 / ' + c.split('\n').length + ' 行'));
    stat.appendChild(el('span', 'rt-chip', 'fp(上) ' + rtFingerprint(p)));
    stat.appendChild(el('span', 'rt-chip', 'fp(本) ' + rtFingerprint(c)));
    box.appendChild(stat);

    if (identical) {
      box.appendChild(el('div', 'rt-diff-same',
        '✓ 两轮 content 逐字节完全一致（' + pr.length + ' 字符，指纹 ' + rtFingerprint(p) + '）——判定为文本空转'));
      box.appendChild(el('div', 'rt-diff-col-head', '重复的 content（两轮相同）'));
      var same = el('div', 'rt-diff-text');
      same.textContent = c || '(空)';
      box.appendChild(same);
      return box;
    }

    // 公共前缀 / 公共后缀
    var pre = 0;
    while (pre < pr.length && pre < cr.length && pr[pre] === cr[pre]) pre++;
    var suf = 0;
    while (suf < pr.length - pre && suf < cr.length - pre &&
           pr[pr.length - 1 - suf] === cr[cr.length - 1 - suf]) suf++;
    var pMidLen = pr.length - pre - suf;
    var cMidLen = cr.length - pre - suf;

    box.appendChild(el('div', 'rt-diff-diff',
      '✗ 存在差异：公共前缀 ' + pre + ' 字符，公共后缀 ' + suf + ' 字符，' +
      '差异段 上轮 ' + pMidLen + ' 字符 / 本轮 ' + cMidLen + ' 字符（首个差异位于第 ' + (pre + 1) + ' 字符）'));

    box.appendChild(el('div', 'rt-diff-col-head', '上一轮 content（灰=相同，红=差异）'));
    var prevBox = el('div', 'rt-diff-text seg');
    prevBox.appendChild(rtDiffSegments(pr.join(''), pre, pr.length - suf));
    box.appendChild(prevBox);

    box.appendChild(el('div', 'rt-diff-col-head', '本轮 content（灰=相同，红=差异）'));
    var curBox = el('div', 'rt-diff-text seg');
    curBox.appendChild(rtDiffSegments(cr.join(''), pre, cr.length - suf));
    box.appendChild(curBox);
    return box;
  }

  function srcClass(src) {
    if (!src) return 'unannotated';
    if (src.indexOf('config') === 0) return 'config';
    if (src.indexOf('input') === 0) return 'input';
    if (src.indexOf('session') === 0) return 'session';
    if (src.indexOf('loop') === 0) return 'loop';
    if (src.indexOf('memory') === 0) return 'memory';
    if (src.indexOf('compact') === 0) return 'compact';
    return 'unannotated';
  }
  // 暴露给调试/测试（不依赖闭包）
  window.renderRoundTraces = renderRoundTraces;
  window.renderContentDiff = renderContentDiff;

  /** 切换单个节点的展开/收起 */
  function toggleNode(n) {
    n.classList.toggle('collapsed');
  }

  // ============================================================ 模型设置

  function loadModel() {
    return Promise.all([
      api('GET', '/api/ai/config/model'),
      api('GET', '/api/ai/config/models').catch(function () { return []; }),
      api('GET', '/api/ai/config/kinds').catch(function () { return []; })
    ]).then(function (r) {
      S.model = r[0] || {};
      S.modelConfigs = r[1] || [];
      S.kinds = r[2] || [];
      // 预设下拉从 model_configs 数据表取（不含自定义项）
      ['#gmPreset', '#gPreset'].forEach(function (selId) {
        var sel = document.getElementById(selId);
        if (!sel) return;
        sel.innerHTML = '';
        S.modelConfigs.forEach(function (p) {
          var o = el('option', null, (p.name || p.label || '') + '  ' + (p.model || ''));
          o.value = p.id;
          sel.appendChild(o);
        });
      });
      // 同步工具栏快捷模型按钮（解决刷新后显示「—（不指定）」的初始化 bug）
      if (S.syncQuickModelState) S.syncQuickModelState();
    });
  }

  /** 用已注册实现类类型填充 provider 下拉；extra 可追加额外项（如 'custom'）；保留当前值（即便不在列表中，避免既有配置丢失）。 */
  function fillProviderSelect(sel, current, extra) {
    var kinds = S.kinds || [];
    var opts = kinds.slice();
    if (current && opts.indexOf(current) < 0) opts.push(current);
    (extra || []).forEach(function (e) {
      if (opts.indexOf(e) < 0) opts.push(e);
    });
    sel.innerHTML = '';
    opts.forEach(function (k) {
      var o = el('option', null, k || '（请选择）');
      o.value = k || '';
      sel.appendChild(o);
    });
    sel.value = current || (opts[0] || '');
  }

  /** 确保下拉中存在某个取值对应的 option（用于预设回填等场景）。 */
  function ensureProviderOption(sel, value) {
    if (!value) return;
    for (var i = 0; i < sel.options.length; i++) {
      if (sel.options[i].value === value) return;
    }
    var o = el('option', null, value);
    o.value = value;
    sel.appendChild(o);
  }

  function openModelModal() {
    // 每次打开都重新拉取全局默认模型，避免沿用启动时可能已过期的 S.model
    loadModel().then(fillModelModal).catch(function (e) {
      fillModelModal();
      toast('模型配置读取失败：' + e.message, 'err');
    });
    // 注入存储键小字（古董兼容入口 #modalModel，本身仍存 model_defaults）
    applyCfgKeyHints(document.getElementById('modalModel'), CFG_KEY_HINTS_MODAL_MODEL);
  }

  function fillModelModal() {
    var m = S.model || {};
    fillProviderSelect($('#gmProvider'), m.provider || '');
    $('#gmModel').value = m.model || '';
    $('#gmBaseUrl').value = m.baseUrl || '';
    $('#gmApiKey').value = '';
    $('#gmApiKey').placeholder = m.apiKeySet ? ('已配置 ' + (m.apiKey || '****') + '（留空不修改）') : '未配置';
    $('#gmTemp').value = m.temperature !== undefined ? m.temperature : 0.7;
    $('#gmMaxTokens').value = m.maxTokens || 100000;
    $('#gmThinking').checked = !!m.thinking;
    $('#mReasoning').value = m.reasoningEffort || '';
    // 超时参数：后端存毫秒，界面统一「秒」（留空 = 继承内置默认）
    $('#mTimeout').value = (m.timeoutMs > 0) ? Math.round(m.timeoutMs / 1000) : '';
    $('#mConn').value = (m.connectTimeoutMs > 0) ? Math.round(m.connectTimeoutMs / 1000) : '';
    $('#mRetries').value = (m.maxRetries != null) ? m.maxRetries : '';
    $('#gmGlobalStream').checked = getGlobalStreamPref();
    $('#probeResult').textContent = '';
    $('#probeResult').className = 'probe';
    // 预设下拉无「当前默认」概念：默认选中第一个选项即可（用户点「选择」才拷贝字段）
    var defaultId = '';
    var sel = $('#gmPreset');
    // 先确保该 id 对应的 option 存在（防御性）
    var found = false;
    for (var j = 0; j < sel.options.length; j++) {
      if (sel.options[j].value === defaultId) { found = true; break; }
    }
    // 匹配不到则回退到第一个选项（无自定义项，下拉始终有选中）
    sel.value = found ? defaultId : (sel.options.length ? sel.options[0].value : '');
    show('#modalModel');
  }

  function modelForm() {
    var o = {
      provider: $('#gmProvider').value.trim(),
      model: $('#gmModel').value.trim(),
      baseUrl: $('#gmBaseUrl').value.trim(),
      temperature: Number($('#gmTemp').value),
      maxTokens: Number($('#gmMaxTokens').value),
      thinking: $('#gmThinking').checked,
      reasoningEffort: $('#mReasoning').value || undefined
    };
    var k = $('#gmApiKey').value.trim();
    if (k) o.apiKey = k;
    // 超时参数：界面以「秒」为单位，落库统一毫秒（留空 = 继承内置默认，不下发该键）
    var gmToMs = function (sel) {
      var el = $(sel); if (!el) return null;
      var raw = (el.value || '').trim();
      if (raw === '') return null;
      var s = parseInt(raw, 10);
      return (isFinite(s) && s > 0) ? s * 1000 : null;
    };
    var gtMs = gmToMs('#mTimeout'), gcMs = gmToMs('#mConn');
    if (gtMs) o.timeoutMs = gtMs;
    if (gcMs) o.connectTimeoutMs = gcMs;
    var grEl = $('#mRetries');
    if (grEl) {
      var grr = (grEl.value || '').trim();
      if (grr !== '') { var grn = parseInt(grr, 10); if (isFinite(grn) && grn >= 0) o.maxRetries = grn; }
    }
    return o;
  }

  function saveModel() {
    localStorage.setItem(LS_GLOBAL_STREAM, $('#gmGlobalStream').checked ? '1' : '0');
    api('PUT', '/api/ai/config/model', modelForm()).then(function () {
      hide('#modalModel');
      toast('模型配置已保存', 'ok');
      return loadModel();
    }).catch(fail);
  }

  function probeModel() {
    var box = $('#probeResult');
    box.className = 'probe';
    box.textContent = '测试中…';
    api('POST', '/api/ai/config/probe', modelForm()).then(function (d) {
      if (d.ok) {
        box.className = 'probe ok';
        box.textContent = '连接成功 · ' + (d.latencyMs || 0) + 'ms · ' + (d.endpoint || d.baseUrl || '');
      } else {
        box.className = 'probe bad';
        box.textContent = '连接失败：' + (d.error || '未知原因');
      }
    }).catch(function (e) {
      box.className = 'probe bad';
      box.textContent = '连接失败：' + e.message;
    });
  }

  /** 全局配置弹窗内模型配置的「测试连接」。 */
  function probeGlobalModel() {
    var box = $('#probeResultGlobal');
    if (!box) return;
    box.className = 'probe';
    box.textContent = '测试中…';
    var o = {
      provider: $('#gProvider').value.trim(),
      model: $('#gModel').value.trim(),
      baseUrl: $('#gBaseUrl').value.trim()
    };
    var k = $('#gApiKey').value.trim();
    if (k) o.apiKey = k;
    api('POST', '/api/ai/config/probe', o).then(function (d) {
      if (d.ok) {
        box.className = 'probe ok';
        box.textContent = '连接成功 · ' + (d.latencyMs || 0) + 'ms · ' + (d.endpoint || d.baseUrl || '');
      } else {
        box.className = 'probe bad';
        box.textContent = '连接失败：' + (d.error || '未知原因');
      }
    }).catch(function (e) {
      box.className = 'probe bad';
      box.textContent = '连接失败：' + e.message;
    });
  }

  function applyPreset(id) {
    if (!id) return;
    // 从 model_configs 数据表查找
    for (var i = 0; i < S.modelConfigs.length; i++) {
      var p = S.modelConfigs[i];
      if (p.id !== id) continue;
      // 回填全部字段
      if (p.provider) { ensureProviderOption($('#fProvider'), p.provider); $('#fProvider').value = p.provider; }
      if (p.model) $('#fModel').value = p.model;
      if (p.baseUrl) $('#fBaseUrl').value = p.baseUrl;
      if (p.apiKeySet) $('#fApiKey').placeholder = '预设自带 key（留空即用预设）';
      if (p.temperature != null) $('#fTemp').value = p.temperature;
      if (p.maxTokens) $('#fMaxTokens').value = p.maxTokens;
      if (p.thinking) $('#fThinking').checked = !!p.thinking;
      if (p.imageUrlEnabled !== undefined) $('#fVision').checked = !!p.imageUrlEnabled;
      if (p.reasoningEffort !== undefined) $('#fReasoning').value = p.reasoningEffort || '';
      toast('已加载模型配置：「' + (p.name || p.label || '') + '」', 'ok');
      return;
    }
  }

  // ============================================================ 弹窗 / dock

  function show(sel) { $(sel).hidden = false; }
  function hide(sel) { $(sel).hidden = true; }

  function bindModals() {
    // worker 编辑窗 2026-10-13 起也是 .modal.region（本身就带 .modal 类），一类全包
    $$('.modal').forEach(function (m) {
      m.addEventListener('click', function (e) {
        if (e.target === m) m.hidden = true;
        // closest 而非 hasAttribute：qp-close 里装的是 <svg><line/></svg>，命中的是那根线，
        // data-close 在钮上——只问最内层那个节点就永远关不掉。
        if (e.target.closest && e.target.closest('[data-close]')) m.hidden = true;
      });
    });
    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape') return;
      $$('.modal').forEach(function (m) {
        // 能力自检（2026-11-02 改成标签页）有专属两层 Esc：先收里面的 OCR 预览、再收宿主，
        // 交给它自己在 13-capability-selftest 的那条 keydown 处理；这里若一把全关，两层就塌成一层。
        if (m.id === 'capabilityTestModal') return;
        m.hidden = true;
      });
      // 「Esc 全关」这一刀之后，顶上那条标签栏还得跟着走：面板都被藏了，
      // 栏上就不能还立着一枚点了没反应的标签（12f 的回读口）。
      workTabsSyncFromPanels();
    });
  }

  function bindDock() {
    // 标准手风琴：全局同时只展开一个 section（不论 worker / studio 模块）。
    var allSections = $$('.dock-acc-section');
    function collapseOthers(section) {
      allSections.forEach(function (s) {
        if (s === section) return;
        s.classList.add('collapsed');
      });
    }
    $$('.dock-acc-header').forEach(function (header) {
      header.addEventListener('click', function () {
        var key = header.getAttribute('data-toggle');
        var section = header.closest('.dock-acc-section');
        var isCollapsed = section.classList.contains('collapsed');

        if (isCollapsed) {
          // 展开此项前，先收起同模块其余项（互斥）
          collapseOthers(section);
          section.classList.remove('collapsed');
          // 延迟加载数据
          if (key === 'directory') loadFiles(S.fileDir).catch(fail);
          if (key === 'pending') { loadSessionTasks().catch(fail); }
          localStorage.setItem(LS_DOCK, key);
        } else {
          // 已展开 → 收起（允许全部收起）
          section.classList.add('collapsed');
          localStorage.removeItem(LS_DOCK);
        }
      });
    });

    // 恢复上次展开状态（仅在同模块内恢复，避免跨模块污染）
    var saved = localStorage.getItem(LS_DOCK);
    if (saved) {
      var t = document.querySelector('.dock-acc-section[data-acc="' + saved + '"]');
      if (t) {
        // 只收起同模块的其他 section
        collapseOthers(t);
        t.classList.remove('collapsed');
      }
      // 如果 saved 指向的 section 不存在（被删/改 key），保持 HTML 默认（session 展开）
    }
  }

  // ============================================================ 启动

