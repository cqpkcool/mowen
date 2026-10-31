  // ============================================================ Timeline 逐轮追踪
  var TL_ARROW = CARET_SVG;

  // -----------------------------------------------------------------
  // 通用 timeline 节点构造器（被 renderRoundTraces 复用）。
  //   color      - data-color 主题色（round/round-loop）
  //   label      - head 主标签
  //   metaHTML   - head 右侧一段 HTML（含 chip 等）
  //   iconKey    - tl-dot 内 SVG icon 名；传 'round'/'round-loop' 时会渲染轮次数字
  //   bodyHTML   - 可折叠内容区
  //   dotText    - 仅在 iconKey 为 'round'/'round-loop' 时使用（圆内数字替代 SVG）
  // -----------------------------------------------------------------
  function tlNode(color, label, metaHTML, iconKey, bodyHTML, dotText) {
    var n = el('div', 'tl-node');
    n.setAttribute('data-color', color);
    var dot = el('div', 'tl-dot');
    var useRoundNum = (iconKey === 'round' || iconKey === 'round-loop');
    if (useRoundNum) {
      var numSpan = el('span', 'tl-dot-num');
      numSpan.textContent = dotText != null ? String(dotText) : '';
      dot.appendChild(numSpan);
    }
    // 其它 iconKey 走空圆点（早期 6 段 trace 已删除，TL_ICONS 表不再维护）
    dot.addEventListener('click', function (e) { e.stopPropagation(); toggleNode(n); });
    n.appendChild(dot);
    var arrow = el('span', 'tl-arrow');
    arrow.innerHTML = TL_ARROW;
    arrow.addEventListener('click', function (e) { e.stopPropagation(); toggleNode(n); });
    n.appendChild(arrow);
    var head = el('div', 'tl-head');
    head.appendChild(el('span', 'tl-label', label));
    if (metaHTML) {
      var metaWrap = el('span', 'tl-meta');
      if (typeof metaHTML === 'string') metaWrap.textContent = metaHTML;
      else metaWrap.appendChild(metaHTML);
      head.appendChild(metaWrap);
    }
    head.addEventListener('click', function () { toggleNode(n); });
    n.appendChild(head);
    if (bodyHTML) {
      var body = el('div', 'tl-body');
      if (typeof bodyHTML === 'string') body.innerHTML = bodyHTML;
      else body.appendChild(bodyHTML);
      n.appendChild(body);
    }
    return n;
  }

  // 拉取并渲染逐轮调用追踪（细粒度）：每轮提交消息[来源标注] + 模型返回 + 空转逐字对比。
  // taskId 非空时仅拉取该任务的逐轮追踪（一次任务对应一次 Run 的所有轮次）。
  function loadRoundTraces(sessionId, traceId, taskId) {
    var panel = $('#roundTraceList');
    if (!panel) return;
    panel.innerHTML = '<div class="rt-loading">加载节点执行明细…</div>';
    if (!S.worker || !sessionId) { panel.innerHTML = '<div class="rt-empty">无会话，无法加载节点执行明细</div>'; return; }
    var url = API + '/' + S.worker.id + '/round-traces?limit=200' +
      '&sessionId=' + encodeURIComponent(sessionId) +
      (traceId ? '&traceId=' + encodeURIComponent(traceId) : '') +
      (taskId ? '&taskId=' + encodeURIComponent(taskId) : '');
    api('GET', url).then(function (data) {
      // 接口同时返回 roundTraces 和 nodeRuns
      var roundTraces = (data && data.roundTraces) || [];
      var nodeRuns = (data && data.nodeRuns) || [];
      renderRoundTraces(roundTraces, nodeRuns);
    }).catch(function (e) {
      panel.innerHTML = '<div class="rt-empty">节点执行明细加载失败：' + (e && e.message ? e.message : e) + '</div>';
    });
  }

  // 渲染逐轮追踪列表：优先按节点分组树形折叠，无 node_runs 时退化为按轮次平铺。
  function renderRoundTraces(list, nodeRuns) {
    var panel = $('#roundTraceList');
    if (!panel) return;
    panel.innerHTML = '';
    if (!list.length && !(nodeRuns && nodeRuns.length)) {
      panel.appendChild(el('div', 'rt-empty', '本轮运行暂无逐轮追踪记录（可能调用在进入循环前已失败）。'));
      return;
    }
    // 有 node_runs 时，按节点分组渲染树形结构
    if (nodeRuns && nodeRuns.length) {
      renderNodeTree(list, nodeRuns, panel);
      return;
    }
    // 无 node_runs 时，退化为原来的按轮次平铺
    var nodes = [];
    list.forEach(function (rt) {
      var n = renderRoundCard(rt);
      panel.appendChild(n);
      nodes.push(n);
    });
    for (var i = 0; i < nodes.length; i++) nodes[i].classList.add('collapsed');
  }

  // 节点类型 → 中文名称映射
  function nodeTypeLabel(type) {
    var map = {
      'start': '开始节点',
      'model': '模型节点',
      'tools': '工具节点',
      'judge': '判断节点',
      'branch': '分支节点',
      'intent': '意图分流节点',
      'validate': '验证节点',
      'plan': '规划节点',
      'summarize': '观察摘要节点',
      'compress': '分层压缩节点',
      'knowledge': '知识库检索节点',
      'word-template': 'Word 样式加载节点',
      'model-constraint': '模型调用约束节点',
      'template-render': '渲染并导出节点',
      'compact': '上下文压缩节点',
      'repl': '代码执行节点',
      'e2e': '端到端节点',
      'end': '结束节点'
    };
    return map[type] || (type ? type + '节点' : '未知节点');
  }

  // 路由目标怎么读：优先引擎落库的节点名（如「模型思考」），其次类型标签，最后才是裸 ID。
  // 直接把节点 ID 喂给 nodeTypeLabel 会落进「未知类型 → 原样拼『节点』」的兜底，渲染成
  // 「ln-xxxx节点（ln-xxxx）」——同一串 ID 写两遍，既读不出目标是谁，又像是数据坏了（2026-09-23 截图）。
  function routeTargetText(o) {
    if (!o) return '—';
    var id = o.nextNode || o.to || '';
    var name = o.nextName || o.toName || '';
    var type = o.nextType || o.toType || '';
    if (name) return name + '（' + (type ? nodeTypeLabel(type) + ' · ' : '') + id + '）';
    if (type) return nodeTypeLabel(type) + '（' + id + '）';
    return id ? '节点 ' + id : '—';
  }

  // 单条分支规则的求值结果：hit 命中 / miss 未命中 / unreached 同目标已被前面的规则命中、本条没轮到。
  function routeRuleStateText(r) {
    var s = r && r.state;
    if (s === 'hit') return '✓ 命中';
    if (s === 'unreached') return '· 未轮到';
    if (s === 'miss') return '— 未命中';
    return '?';
  }

  // 节点状态 → 徽章样式
  function nodeStatusBadge(status) {
    var cls = 'rt-node-badge';
    var label = status || '未知';
    if (status === 'done' || status === 'completed') { cls += ' done'; label = '完成'; }
    else if (status === 'error' || status === 'failed') { cls += ' error'; label = '出错'; }
    else if (status === 'running') { cls += ' running'; label = '运行中'; }
    else if (status === 'skipped') { cls += ' skipped'; label = '跳过'; }
    else if (status === 'stopped' || status === 'aborted') { cls += ' stopped'; label = '已停止'; }
    else if (status === 'pending') { cls += ' pending'; label = '待执行'; }
    return '<span class="' + cls + '">' + label + '</span>';
  }

  // 全局执行序号 → 带圈数字角标 ① ② ③ …
  function circledNum(n) {
    var circled = ['①','②','③','④','⑤','⑥','⑦','⑧','⑨','⑩','⑪','⑫','⑬','⑭','⑮','⑯','⑰','⑱','⑲','⑳'];
    if (n >= 1 && n <= 20) return circled[n - 1];
    return '(' + n + ')';
  }

  // 节点是否调用大模型（来自需求文档 4.4 索引）：true=调LLM / false=纯逻辑 / 'skip'=命中 skipped 三态未调
  function nodePowerInfo(type, nr) {
    var judge = (nr && nr.judge) || {};
    switch (type) {
      case 'model': return { cls: 'llm', tag: '调LLM' };
      case 'judge': return { cls: 'llm', tag: '调LLM' };
      case 'validate': return { cls: 'llm', tag: '调LLM' };
      case 'e2e':
        if (judge.skipped) return { cls: 'skip', tag: '跳过·未调LLM' };
        return { cls: 'llm', tag: '调LLM' };
      case 'intent':
        if (judge.intent === undefined) return { cls: 'logic', tag: '纯逻辑' }; // 未配意图规则：透传不调模型
        return { cls: 'llm', tag: '调LLM·意图分类' };
      // plan 只在 generate/replan 时调模型（responseJson.raw 有值）；queue 模式纯推进游标。
      case 'plan':
        if (!(nr && nr.responseJson && nr.responseJson.raw)) return { cls: 'logic', tag: '纯逻辑·取下一步' };
        return { cls: 'llm', tag: '调LLM·规划' };
      // summarize 在上游产出不长时零成本透传（不写 responseJson）。
      case 'summarize':
        if (!(nr && nr.responseJson && Object.keys(nr.responseJson).length)) return { cls: 'logic', tag: '纯逻辑·透传' };
        return { cls: 'llm', tag: '调LLM·压缩' };
      // compact 是否烧了 LLM 只取决于「这次真压了没有」：报告里的 summaryCallCount 是后端
      // 数出来的真实摘要次数（0 = 未触发/detect/被护栏放弃），不能拿 responseJson 是否有值来猜——
      // 压缩节点每次执行都写报告，包括没压的那次。
      case 'compact':
        var cr = nr && nr.responseJson && nr.responseJson.report;
        if (cr && cr.summaryCallCount > 0) return { cls: 'llm', tag: '调LLM·压缩' };
        if (cr && cr.mode === 'detect') return { cls: 'logic', tag: '纯逻辑·只检测' };
        return { cls: 'logic', tag: '纯逻辑·未触发' };
      // repl 自身不调模型，只把代码投进常驻内核执行。
      case 'repl':
        return { cls: 'logic', tag: '纯逻辑·内核执行' };
      // knowledge 一次 LLM 调用都不发：它跑的是本地 ONNX 嵌入（查询编码）加一次向量库查询，
      // 两者都不进模型调用计数，也不进会话历史。
      case 'knowledge':
        return { cls: 'logic', tag: '纯逻辑·本地嵌入检索' };
      // word-template 同样一次模型都不调：它只做一次本地 .docx 样式读数（解 styles.xml），
      // 产出的样式表靠「投递」进下游模型的上下文，本节点自己不吃任何调用。
      case 'word-template':
        return { cls: 'logic', tag: '纯逻辑·本地样式读数' };
      // model-constraint 每轮至少烧一次调用（不合格还要重问），属调 LLM 的那一族。
      case 'model-constraint':
        return { cls: 'llm', tag: '调LLM·格式约束' };
      // template-render（渲染并导出）一次模型都不调：stdlib html/template 渲页面 + 按勾选起
      // 本地写手（Chrome 打印 / docproc / pptxgen），都不进模型调用计数。
      case 'template-render':
        return { cls: 'logic', tag: '纯逻辑·渲染并导出' };
      default: return { cls: 'logic', tag: '纯逻辑' };
    }
  }

  // 通用折叠/展开绑定
  function bindToggle(headEl, bodyEl, arrowEl) {
    headEl.style.cursor = 'pointer';
    headEl.addEventListener('click', function () {
      var isOpen = bodyEl.style.display !== 'none';
      bodyEl.style.display = isOpen ? 'none' : 'block';
      if (arrowEl) arrowEl.textContent = isOpen ? '▶' : '▼';
    });
  }

  // 判断节点细化：解析 Judgment JSON，显示详细判定信息
  function renderJudgeDetail(judgeJson) {
    var frag = document.createDocumentFragment();
    if (!judgeJson || !Object.keys(judgeJson).length) {
      frag.appendChild(el('div', 'rt-empty', '无判定结果'));
      return frag;
    }

    // 意图分流节点：判定通道里放的是分类结果（intent + raw），没有 pass/score 语义。
    if (judgeJson.intent !== undefined) {
      var iRow = el('div', 'rt-judge-result');
      if (judgeJson.intent) {
        iRow.appendChild(el('span', 'rt-judge-badge pass', '意图：' + judgeJson.intent));
      } else {
        iRow.appendChild(el('span', 'rt-judge-badge skipped', '⚠ 未识别意图（走默认走向）'));
      }
      frag.appendChild(iRow);
      if (judgeJson.raw) {
        frag.appendChild(el('div', 'rt-sub sub2', '模型原始输出'));
        var rawPre0 = el('pre', 'rt-node-pre');
        rawPre0.textContent = String(judgeJson.raw);
        frag.appendChild(rawPre0);
      }
      return frag;
    }

    // 判定结果概览
    var pass = judgeJson.pass;
    var score = judgeJson.score;
    var skipped = judgeJson.skipped;
    var skipReason = judgeJson.skipReason;
    var issues = judgeJson.issues || [];

    // 结果徽章
    var resultRow = el('div', 'rt-judge-result');
    if (skipped) {
      resultRow.appendChild(el('span', 'rt-judge-badge skipped', '⚠ 不适用'));
      if (skipReason) {
        resultRow.appendChild(el('span', 'rt-judge-reason', '原因：' + skipReason));
      }
    } else if (pass) {
      resultRow.appendChild(el('span', 'rt-judge-badge pass', '✓ 通过'));
      if (score !== undefined) {
        resultRow.appendChild(el('span', 'rt-judge-score', '分数：' + score));
      }
    } else {
      resultRow.appendChild(el('span', 'rt-judge-badge fail', '✗ 不通过'));
      if (score !== undefined) {
        resultRow.appendChild(el('span', 'rt-judge-score', '分数：' + score));
      }
    }
    frag.appendChild(resultRow);

    // 问题列表
    if (issues.length) {
      frag.appendChild(el('div', 'rt-sub sub2', '发现的问题（' + issues.length + ' 个）'));
      var issuesWrap = el('div', 'rt-issues');
      issues.forEach(function (issue, i) {
        var row = el('div', 'rt-issue-item', (i + 1) + '. ' + issue);
        issuesWrap.appendChild(row);
      });
      frag.appendChild(issuesWrap);
    }

    // 原始 JSON
    var rawSec = el('div', 'rt-node-subsection');
    var rawHead = el('div', 'rt-node-subsection-head');
    rawHead.appendChild(el('span', 'rt-node-subsection-arrow', '▶'));
    rawHead.appendChild(el('span', 'rt-node-subsection-title', '原始判定数据'));
    var rawBody = el('div', 'rt-node-subsection-body');
    rawBody.style.display = 'none';
    var rawPre = el('pre', 'rt-node-pre');
    rawPre.textContent = JSON.stringify(judgeJson, null, 2);
    rawBody.appendChild(rawPre);
    rawSec.appendChild(rawHead);
    rawSec.appendChild(rawBody);
    frag.appendChild(rawSec);
    bindToggle(rawHead, rawBody, rawHead.querySelector('.rt-node-subsection-arrow'));

    return frag;
  }

  // 按节点分组渲染树形结构
  // ========== 工具函数：创建二级折叠区 ==========
  function makeSection(title, contentBuilder) {
    var sec = el('div', 'rt-node-section');
    var head = el('div', 'rt-node-section-head');
    head.appendChild(el('span', 'rt-node-section-arrow', '▶'));
    head.appendChild(el('span', 'rt-node-section-title', title));
    var body = el('div', 'rt-node-section-body');
    body.style.display = 'none';
    
    if (typeof contentBuilder === 'function') {
      contentBuilder(body);
    }
    
    sec.appendChild(head);
    sec.appendChild(body);
    bindToggle(head, body, head.querySelector('.rt-node-section-arrow'));
    return sec;
  }

  // ========== 工具函数：创建「键 → 值」行（复用 .rt-cfg-kv 样式）==========
  function makeKV(label, value) {
    var kv = el('div', 'rt-cfg-kv');
    kv.appendChild(el('span', 'rt-cfg-k', label));
    kv.appendChild(el('span', 'rt-cfg-v', value == null ? '' : String(value)));
    return kv;
  }

  // ========== 工具函数：创建子折叠区 ==========
  function makeSubSection(title, contentBuilder) {
    var sec = el('div', 'rt-node-subsection');
    var head = el('div', 'rt-node-subsection-head');
    head.appendChild(el('span', 'rt-node-subsection-arrow', '▶'));
    head.appendChild(el('span', 'rt-node-subsection-title', title));
    var body = el('div', 'rt-node-subsection-body');
    body.style.display = 'none';
    
    if (typeof contentBuilder === 'function') {
      contentBuilder(body);
    }
    
    sec.appendChild(head);
    sec.appendChild(body);
    bindToggle(head, body, head.querySelector('.rt-node-subsection-arrow'));
    return sec;
  }

  // ============================================================
  //  提交消息内容渲染（根治「[object Object], [object Object]」）
  //
  // 背景（2026-10-22 用户截图）：「节点执行明细 / 逐轮追踪」的提交消息行原本是
  //     c.textContent = String(m.content)
  // 而 model.ChatMessage.visionContent() 在**用户消息带图**时交出的是多模态块数组
  // （[{type:'text',text},{type:'image_url',image_url:{url}}, …]），String(数组) 只会
  // 得到「[object Object],[object Object]」——用户问的「这两个对象是啥」就是它：
  // 一个是文本块，一个是图片块，内容一条没丢，只是被 String() 抹成了对象壳。
  //
  // 所以这里不再允许任何一处裸 String(content)：文本块出原文、图片块出**真缩略图**
  // （点击放大）、附件/未知块出文件 chip 或 JSON 原文。任何形状都能读，且带预览。
  // ============================================================

  /** 从多模态块 / 附件对象里取图片地址（取不到返回空串）。兼容三种写法：
   *  OpenAI {image_url:{url}}、Anthropic {source:{media_type,data}}、以及裸 {url}/{data}。 */
  function rtPartImageURL(p) {
    if (!p || typeof p !== 'object') return '';
    var iu = p.image_url || p.imageUrl || p.image;
    if (typeof iu === 'string') return iu;
    if (iu && typeof iu === 'object') return iu.url || iu.data || '';
    var src = p.source;
    if (src && typeof src === 'object') {
      if (src.url) return src.url;
      if (src.data) return 'data:' + (src.media_type || src.mediaType || 'image/png') + ';base64,' + src.data;
    }
    if (typeof p.url === 'string' && /^(https?:|data:image\/|\/)/.test(p.url)) return p.url;
    if (typeof p.data === 'string' && p.media_type) return 'data:' + p.media_type + ';base64,' + p.data;
    return '';
  }

  /** 文件 chip：文档图标 + 文件名（可点开则成链接）+ 体积。
   *  filePath 是员工工作区相对路径（来自消息的 files 净改动清单）；url 是服务器地址
   *  （/uploads/xxx 上传附件，或 .../files/raw?path=rel 工作区文件）。两者任一存在且不是外链时，
   *  点击改为「在资源管理器打开文件所在的目录」；只有真正的外链（http/https 且非本应用）才新标签打开。 */
  function rtMsgFileChip(name, url, size, filePath) {
    var chip = el('span', 'rt-msg-file');
    var ico = el('span', 'rt-msg-file-ico');
    ico.innerHTML = '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>';
    chip.appendChild(ico);
    var label = el('span', 'rt-msg-file-name', name || '附件');
    var isHttp = function (s) { return typeof s === 'string' && /^https?:\/\//i.test(s); };
    // 是否「本应用同域」的 http(s) 地址：是的话也算本地文件，点开应在资源管理器打开，而不是新标签。
    var sameOriginHttp = function (s) {
      if (!isHttp(s)) return false;
      try { return new URL(s, location.href).host === location.host; } catch (e) { return false; }
    };
    // 本应用内的文件（worker 相对 path，或同域 / 相对服务器地址）→ 资源管理器打开所在目录。
    var localPath = filePath ? filePath : '';
    var localURL = (url && (sameOriginHttp(url) || /^\//.test(url))) ? url : '';
    var openable = !!(localPath || localURL);
    // 只有真正跨域的外链才新标签打开；同域地址一律按本地文件处理。
    var external = isHttp(url) && !sameOriginHttp(url);
    function onClick(e) {
      e.preventDefault();
      if (!openable) { if (external) window.open(url, '_blank'); return; }
      if (!S.worker) return;
      var body = localPath ? { path: localPath } : { url: localURL };
      api('POST', API + '/' + S.worker.id + '/files/open', body).catch(function (err) {
        if (typeof toast === 'function') toast((err && err.message) || '打开文件夹失败', 'err');
      });
    }
    if (openable) {
      // 本应用内的文件：点一下在资源管理器打开所在目录（不导航，用可点击的 span）。
      var s = el('span', 'rt-msg-file-link');
      s.setAttribute('role', 'button');
      s.addEventListener('click', onClick);
      s.appendChild(label);
      chip.appendChild(s);
    } else if (external) {
      // 真正的外链：保留成可新标签打开的链接（中键/右击也照常）。
      var a = el('a', 'rt-msg-file-link');
      a.href = url; a.target = '_blank'; a.rel = 'noopener';
      a.appendChild(label);
      chip.appendChild(a);
    } else {
      chip.appendChild(label);
    }
    if (size) chip.appendChild(el('span', 'rt-msg-file-size', fmtSize(Number(size) || 0)));
    chip.title = (name || '附件') + (openable ? ' · 在资源管理器打开所在目录' : (external ? ' · 点击在新标签打开' : ''));
    return chip;
  }

  /** 单个内容块 → 追加进容器。字符串/文本块出原文，图片块出缩略图，其余绝不退化成 [object Object]。 */
  function rtAppendMsgPart(box, p) {
    if (p == null) return;
    if (typeof p === 'string') { box.appendChild(document.createTextNode(p)); return; }
    if (typeof p !== 'object') { box.appendChild(document.createTextNode(String(p))); return; }
    if (typeof p.text === 'string' && (!p.type || p.type === 'text')) {
      box.appendChild(document.createTextNode(p.text));
      return;
    }
    var url = rtPartImageURL(p);
    if (url) {
      var iw = el('div', 'rt-msg-imgwrap');
      var img = el('img', 'rt-msg-img');
      img.src = url;
      img.alt = p.name || p.filename || '图片';
      img.title = '点击放大 / 再点还原';
      // data: 地址无法用 window.open 打开（顶层导航被浏览器拦），故就地放大而不是开新窗。
      img.addEventListener('click', function () { img.classList.toggle('rt-msg-img-zoom'); });
      iw.appendChild(img);
      var iname = p.name || p.filename;
      if (iname) iw.appendChild(el('span', 'rt-msg-imgname', String(iname)));
      box.appendChild(iw);
      return;
    }
    var nm = p.name || p.filename || p.file_name || (p.file && p.file.filename);
    var furl = typeof p.url === 'string' ? p.url : '';
    var fpath = typeof p.path === 'string' ? p.path : '';
    if (nm || furl) { box.appendChild(rtMsgFileChip(String(nm || furl), furl, p.size, fpath)); return; }
    // 未知形状：标出块类型 + 原样 JSON（宁可看 JSON，也不要 [object Object]）
    box.appendChild(el('div', 'rt-msg-parttype', '[' + (p.type || '未知块') + ']'));
    var pre = el('pre', 'rt-msg-pre');
    pre.textContent = JSON.stringify(p, null, 2);
    box.appendChild(pre);
  }

  /** 提交消息 → .rt-msg-content 元素（五处原 String(m.content) 全部改走这里）。 */
  function rtMsgContentEl(m) {
    var box = el('div', 'rt-msg-content');
    if (!m || m.content == null) return box;
    var c = m.content;
    if (typeof c === 'string') {
      box.textContent = c;
    } else if (Array.isArray(c)) {
      c.forEach(function (p) { rtAppendMsgPart(box, p); });
    } else {
      var pre = el('pre', 'rt-msg-pre');
      pre.textContent = JSON.stringify(c, null, 2);
      box.appendChild(pre);
    }
    // 附件（用户上传的文件）单独成行排在正文后：同样出 chip，不再被 String() 抹平。
    var atts = m.attachments || m.files;
    if (atts && atts.length) {
      var aw = el('div', 'rt-msg-files');
      atts.forEach(function (a) {
        var an = (a && (a.name || a.filename)) || (a && a.url) || '附件';
        aw.appendChild(rtMsgFileChip(String(an), (a && a.url) || '', a && a.size, (a && a.path) || ''));
      });
      box.appendChild(aw);
    }
    return box;
  }

  /** 提交消息 → 纯文本（「任务注入检查」这类只要文字的地方用；数组会被折成可读行）。 */
  function rtMsgText(m) {
    if (!m || m.content == null) return '';
    var c = m.content;
    if (typeof c === 'string') return c;
    if (Array.isArray(c)) {
      return c.map(function (p) {
        if (p == null) return '';
        if (typeof p === 'string') return p;
        if (typeof p.text === 'string') return p.text;
        var u = rtPartImageURL(p);
        if (u) return '[图片 ' + ((p && (p.name || p.filename)) || u.slice(0, 40)) + ']';
        return JSON.stringify(p);
      }).filter(Boolean).join('\n');
    }
    return JSON.stringify(c, null, 2);
  }

