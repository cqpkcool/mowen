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

