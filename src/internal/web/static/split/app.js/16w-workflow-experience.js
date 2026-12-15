  // 「从任务 / 会话提炼成功执行经验」的前端一面（app.js/16w-workflow-experience.js）。
  // 序号取 16w 而不是 16k：同序号两片会被 TestSplitShardNamesAndOrder 判成「修订位未递增」。
  // 分片拼进同一个 IIFE、函数声明整体提升，位置在 16k 之后不影响任何调用。
  //
  // 两个入口：任务行的 ✦ 按钮（08-files-trace.js）与会话行的「提炼」按钮（03-roles-dir-session-render.js）。
  // 生成的是一条普通 workflow_defs 行 —— 列表由 16k-workflow-tree.js 照常画出来，这里只给带
  // playbook 的行补一枚「经验」徽标，并在编辑器工具栏给一枚「应用到当前会话」。
  //
  // 经验本身存在 wf_model 节点的 config.playbook 里（后端 experience.go 写的），
  // 所以列表/编辑器读到的 wf.nodes 就是来源信息的唯一出处，不必再回查任务表。

  // ── 两代固化节点（与后端 workflow/experience_replay.go、pipeline.go 同一份词表）──
  // loop_* 是旧一代「固化 workloop 画布配置」的节点：只用于把存量旧行画出来，执行侧已拒跑。
  // pipe_* 是新一代「线性调用流水线」的节点：每一格装的是那次执行真实发生过的一份数据。
  // 这里只补「显示」用元数据：rf/cat 映射到 style.css/06 已有的 .rf-cnode.rf-* 类。
  // 16f 的调色板按这两个前缀跳过——它们是固化出来的，不是手建类型。
  var WF_REPLAY_META = {
    loop_start:             { rf: 'start',            cat: 'trigger', label: '开始',       brief: 'workloop 入口' },
    loop_model:             { rf: 'model',            cat: 'chat',    label: '模型思考',   brief: 'LLM 推理与决策' },
    loop_tools:             { rf: 'tools',            cat: 'env',     label: '调用工具',   brief: '执行工具链' },
    loop_judge:             { rf: 'judge',            cat: 'control', label: '质量判定',   brief: '按阈值判定' },
    loop_branch:            { rf: 'branch',           cat: 'control', label: '分支',       brief: '按规则选出边' },
    loop_intent:            { rf: 'intent',           cat: 'control', label: '意图分流',   brief: '按意图选路' },
    loop_plan:              { rf: 'plan',             cat: 'chat',    label: '步骤队列',   brief: '拆步骤' },
    loop_summarize:         { rf: 'summarize',        cat: 'chat',    label: '观察摘要',   brief: '压缩观察' },
    loop_compress:          { rf: 'compress',         cat: 'chat',    label: '分层压缩',   brief: '上下文压缩' },
    loop_repl:              { rf: 'repl',             cat: 'env',     label: '常驻内核',   brief: '跑代码' },
    loop_validate:          { rf: 'validate',         cat: 'action',  label: '校验闸门',   brief: '校验产出' },
    loop_e2e:               { rf: 'e',                cat: 'action',  label: 'E2E 测试',   brief: '端到端验收' },
    loop_knowledge:         { rf: 'knowledge',        cat: 'env',     label: '知识库检索', brief: '检索知识库' },
    'loop_word-template':   { rf: 'word-template',    cat: 'chat',    label: 'Word 模板',  brief: '模板成稿' },
    'loop_model-constraint':{ rf: 'model-constraint', cat: 'control', label: '成稿约束',   brief: '结构约束' },
    'loop_template-render': { rf: 'template-render',  cat: 'action',  label: '模板渲染',   brief: '多格式渲染' },
    loop_end:               { rf: 'end',              cat: 'trigger', label: '结束',       brief: 'workloop 出口' }
  };
  Object.keys(WF_REPLAY_META).forEach(function (k) { WF_NODE_META[k] = WF_REPLAY_META[k]; });

  // 线性调用流水线：一步一节点，画布严格线性、无回边。入口那一步复用 wf_input 类型。
  var WF_PIPELINE_META = {
    pipe_tool:   { rf: 'tools',   cat: 'env',     label: '工具调用', brief: '按固化参数直调一次工具' },
    pipe_model:  { rf: 'model',   cat: 'chat',    label: '模型生成', brief: '用固化的实发请求单次生成' },
    pipe_output: { rf: 'end',     cat: 'trigger', label: '产出核对', brief: '上次的答复（不产生调用）' }
  };
  Object.keys(WF_PIPELINE_META).forEach(function (k) { WF_NODE_META[k] = WF_PIPELINE_META[k]; });

  /** 一条工作流里固化的 workloop 节点；没有返回 null。 */
  function wfReplayOf(wf) {
    if (!wf || !Array.isArray(wf.nodes)) return null;
    var arr = wf.nodes.filter(function (n) { return n && n.config && n.config.loopNode; });
    return arr.length ? arr : null;
  }

  /** 双击回放节点的那一格：把全部列摊开（只读摘要 + 可改的完整 JSON）。
   *  只改内存里的 wfEdit，写库仍由画布右上角那枚「保存」统一负责，与这一族其它录入格同口径。 */
  function wfReplayNodePropsHtml(node) {
    if (!node || String(node.type).indexOf('loop_') !== 0) return '';
    var ln = (node.config && node.config.loopNode) || {};
    var rows = [
      ['节点类型', ln.type || String(node.type).slice(5)],
      ['工作角色', ln.workRole || '—'],
      ['工作模式', ln.workMode || '—'],
      ['系统提示词', ln.workSystemPrompt || '—'],
      ['运行参数 workConfig', ln.workConfigJson || '—'],
      ['分支规则 branchCond', ln.branchCondJson || '—'],
      ['判定阈值', (ln.passScore === 0 ? '0' : (ln.passScore || '—'))],
      ['反思', ln.enableReflect ? ('开 · ' + (ln.reflectPrompt || '')) : '关'],
      ['模型 / 客户端配置', '已固化（密钥脱敏，运行时用员工现行模型）'],
      ['序号 / 坐标', '#' + (ln.orderNo || 0) + ' @ ' + (ln.posX || 0) + ',' + (ln.posY || 0)]
    ].map(function (r) {
      return '<div class="wf-nc-note"><b>' + esc(r[0]) + '：</b>' + esc(String(r[1])) + '</div>';
    }).join('');
    var json = '';
    try { json = JSON.stringify(ln, null, 2); } catch (e) { json = '{}'; }
    return '<div class="wf-nc-head">workloop 节点属性（生成时固化）</div>' +
      '<div class="wf-nc-body">下面这些是原 agentloop 节点的全部列。「立即运行」会按这份属性逐节点回放；' +
      '改完点画布右上角「保存」写回，再运行才生效。</div>' +
      '<div class="form-group"><label>任务说明（画布卡片上的名字）</label>' +
      '<input id="wfReplayDesc" type="text" spellcheck="false" value="' +
      esc(node.name || ln.taskDesc || '') + '" /></div>' + rows +
      '<div class="form-group"><label>完整属性 JSON（与 workloop 节点一一对应，可直接改）</label>' +
      '<textarea id="wfReplayJson" rows="12" spellcheck="false">' + esc(json) + '</textarea></div>' +
      '<div class="wf-save-hint wf-dlg-hint" id="wfReplayHint" hidden></div>';
  }

  function wfReplayNodePropsBind(node) {
    if (!node || String(node.type).indexOf('loop_') !== 0) return;
    var desc = document.getElementById('wfReplayDesc');
    var json = document.getElementById('wfReplayJson');
    var hint = document.getElementById('wfReplayHint');
    function say(msg) { if (hint) { hint.textContent = msg || ''; hint.hidden = !msg; } }
    function raw() { return (node.config && node.config.loopNode) || {}; }
    function syncJson() { if (json) json.value = JSON.stringify(raw(), null, 2); }
    if (desc) desc.addEventListener('input', function () {
      var ln = raw();
      ln.taskDesc = desc.value;
      node.config = node.config || {};
      node.config.loopNode = ln;
      node.name = desc.value;
      syncJson();
      say('');
    });
    if (json) json.addEventListener('change', function () {
      try {
        var o = JSON.parse(json.value);
        if (!o || typeof o !== 'object' || Array.isArray(o)) throw new Error('要是一个 JSON 对象');
        node.config = node.config || {};
        node.config.loopNode = o;
        if (o.taskDesc) { node.name = String(o.taskDesc); if (desc) desc.value = node.name; }
        say('属性已暂存，点「保存」写回工作流');
      } catch (e) {
        say('JSON 不合法：' + ((e && e.message) || '解析失败') + '（这格没写回，画布仍是保存前那份）');
      }
    });
  }

  /** 固化出来的节点类型（旧 workloop 配置图 / 新线性流水线）：调色板不许拖出空壳。 */
  function wfSolidType(type) {
    var t = String(type || '');
    return t.indexOf('loop_') === 0 || t.indexOf('pipe_') === 0;
  }

  /** 保存校验里的「起点」：线性流水线没有 wf_start，入口就是那枚 wf_input 聊天录入节点。 */
  function wfIsStartNode(n) {
    if (!n) return false;
    if (n.type === 'wf_start' || n.type === 'loop_start') return true;
    return !!(wfEdit && wfEdit.format === 'pipeline' && n.type === 'wf_input');
  }

  /** 一条工作流里固化的流水线步骤；没有返回 null。 */
  function wfPipelineOf(wf) {
    if (!wf || !Array.isArray(wf.nodes)) return null;
    var arr = wf.nodes.filter(function (n) { return n && n.config && n.config.pipelineStep; });
    return arr.length ? arr : null;
  }

  /** config.pipelineStep 可能是对象，也可能被人手动编辑成了 JSON 字符串（与 playbook 同口径）。 */
  function wfPipeStep(node) {
    var s = (node && node.config && node.config.pipelineStep) || {};
    if (typeof s === 'string') { try { return JSON.parse(s); } catch (e) { return {}; } }
    return s || {};
  }

  function wfPipePretty(raw) {
    if (!raw) return '（这一格没留下原文）';
    var s = String(raw);
    try { return JSON.stringify(JSON.parse(s), null, 2); } catch (e) { return s; }
  }

  function wfPipeText(label, text, rows) {
    return '<div class="form-group"><label>' + esc(label) + '</label>' +
      '<textarea rows="' + (rows || 5) + '" readonly spellcheck="false">' +
      esc(String(text == null ? '' : text)) + '</textarea></div>';
  }

  /** 双击流水线节点的那一格：把「提交了什么数 / 返回了什么数 / 调了什么工具」摊开给人核对。
   *  与旧 workloop 属性窗的差别：这里不展示提示词、分支规则、工具白名单——流水线没有思考循环。 */
  function wfPipelineNodePropsHtml(node) {
    if (!node || !node.config || !node.config.pipelineStep) return '';
    var s = wfPipeStep(node);
    // 生成后那一份最小 jsonflow 固化在入口节点 config.jsonFlow 上；老行没有就不挂按钮，
    // 免得点开只得到一句「没有原文」。按钮走 document 委托，属性窗重绘不用重新接线。
    var body = (wjxFlowOfEdit()
      ? '<div class="wjx-entry"><button type="button" class="btn tiny" data-wjx-open="flow">' +
        '浏览 jsonflow</button><span class="wjx-entry-note">' +
        '生成时固化的最小记录：调用序列、确切参数与参数来源（只读）</span></div>'
      : '') +
      '<div class="wf-nc-head">线性调用流水线 · 第 ' + (Number(s.seq || 0) + 1) +
      ' 步（' + esc(s.kind || 'step') + '）</div>' +
      '<div class="wf-nc-body">下面是那次成功执行在这一格真实发生过的数据。「立即运行」按这条链按序执行：' +
      '工具按固化参数直调、模型用固化的实发请求单次生成，不再让 worker 重新思考。</div>' +
      '<div class="wf-nc-note"><b>为什么保留这一步：</b>' + esc(s.keptBecause || '—') + '</div>';
    if (s.kind === 'tool') {
      body += '<div class="wf-nc-note"><b>调用的工具：</b>' + esc(s.tool || node.name || '—') + '</div>';
      body += wfPipeText('提交给工具的参数（固化原文）', JSON.stringify(s.args || {}, null, 2), 5);
      // 智能流程：这一格哪几枚参数当初是 AI 按提示词生成的，运行时会按新任务重算。
      if (Array.isArray(s.smart) && s.smart.length) {
        var sm = s.smart.map(function (p) {
          return '<div class="wf-nc-note"><b>' + esc(p.key || '?') + '</b>：' +
            esc(p.hint || '按本轮任务重新生成') +
            '<br><span class="wf-nc-note">录制值：' + esc(p.original || '') + '</span></div>';
        }).join('');
        body += '<div class="wf-nc-head">智能参数（运行时由 AI 按新提示词生成，各调一次模型）</div>' + sm;
      }
      body += wfPipeText('上次工具返回的数据（核对基准；本轮会真调一次）',
        s.result || '（没留下返回原文）', 5);
    } else if (s.kind === 'model') {
      body += wfPipeText('提交给模型的数据（实发 request 原文）', wfPipePretty(s.request), 12);
      body += wfPipeText('模型返回的具体数据（上次 response 原文）', wfPipePretty(s.response), 8);
    } else {
      body += wfPipeText('这一格的文本', s.text || '', 5);
    }
    var cl = node.config.pipelineCleanup;
    if (cl) {
      body += '<div class="wf-nc-head">整理报告（这一条流水线整体）</div>' +
        '<div class="wf-nc-note">直调工具 <b>' + esc(cl.toolCalls || 0) + '</b> 次 · 必需模型调用 <b>' +
        esc(cl.modelCalls || 0) + '</b> 次 · 优化掉 <b>' + esc(cl.dropped || 0) +
        '</b> 轮「模型决定调工具」的决策与冗余过程。</div>';
      if (Array.isArray(cl.reasons) && cl.reasons.length) {
        body += '<div class="wf-nc-note">' +
          cl.reasons.map(function (r) { return '· ' + esc(String(r)); }).join('<br>') + '</div>';
      }
    }
    var json = '';
    try { json = JSON.stringify(s, null, 2); } catch (e) { json = '{}'; }
    return body +
      '<div class="form-group"><label>画布卡片上的名字</label>' +
      '<input id="wfPipeDesc" type="text" spellcheck="false" value="' +
      esc(node.name || s.label || '') + '" /></div>' +
      '<div class="form-group"><label>这一格的完整数据 JSON（可直接改）</label>' +
      '<textarea id="wfPipeJson" rows="10" spellcheck="false">' + esc(json) + '</textarea></div>' +
      '<div class="wf-save-hint wf-dlg-hint" id="wfPipeHint" hidden></div>';
  }

  function wfPipelineNodePropsBind(node) {
    if (!node || !node.config || !node.config.pipelineStep) return;
    var desc = document.getElementById('wfPipeDesc');
    var json = document.getElementById('wfPipeJson');
    var hint = document.getElementById('wfPipeHint');
    function pipeSay(msg) { if (hint) { hint.textContent = msg || ''; hint.hidden = !msg; } }
    if (desc) desc.addEventListener('input', function () { node.name = desc.value; pipeSay(''); });
    if (json) json.addEventListener('change', function () {
      try {
        var o = JSON.parse(json.value);
        if (!o || typeof o !== 'object' || Array.isArray(o)) throw new Error('要是一个 JSON 对象');
        node.config.pipelineStep = o;
        if (o.label) { node.name = String(o.label); if (desc) desc.value = node.name; }
        pipeSay('这一格已暂存，点「保存」写回工作流');
      } catch (e) {
        pipeSay('JSON 不合法：' + ((e && e.message) || '解析失败') + '（这一格没写回）');
      }
    });
  }

  /** 从一条工作流里读出经验草稿；不是经验工作流返回 null。
   *  判据与后端 PlaybookFromGraph 同形（version + 非空 steps），只认一份形状。 */
  function wfExperienceOf(wf) {
    if (!wf || !Array.isArray(wf.nodes)) return null;
    for (var i = 0; i < wf.nodes.length; i++) {
      var n = wf.nodes[i] || {};
      var p = n.config && n.config.playbook;
      if (p && p.version === 1 && Array.isArray(p.steps) && p.steps.length) return p;
    }
    return null;
  }

  /** 列表叶子上的「经验」小徽标：复用「自动」那枚 tag 的视觉 token，
   *  两枚同排时自动在前、经验在后，不会把名字挤出可视区。 */
  function wfExperienceBadge(wf) {
    if (!wfExperienceOf(wf)) return '';
    var pipe = wfPipelineOf(wf);
    var legacy = wfReplayOf(wf);
    // 一次提炼落两条：录制式（参数全固化）与智能式（目标参数运行时由 AI 按新提示词生成）。
    // 标签里恒带「经验」二字：列表筛选与真机判据都按它认行。
    var smart = wf && wf.flowKind === 'smart';
    var label = pipe ? (smart ? '经验·智能' : '经验·录制') : (legacy ? '经验·旧格式' : '经验');
    var tip = pipe
      ? (smart
        ? '由 jsonflow 整理出的智能流程；共 ' + pipe.length + ' 步，标出的目标参数在运行时由 AI 按新提示词生成，每格各调一次模型、不改步骤序列'
        : '由成功执行经验生成；固化了 ' + pipe.length + ' 步真实调用链，参数一字不改，立即运行按序执行')
      : (legacy ? '旧格式：固化的是 workloop 画布配置，已不可执行，请删掉重新提炼'
        : '由成功执行经验生成，可应用到当前会话');
    return '<span class="wf-ttag' + (smart ? ' wf-ttag-smart' : '') + '" title="' + esc(tip) + '">' + esc(label) + '</span>';
  }

  /** 工具栏那枚按钮只在「选中经验工作流」时出现；没选会话时禁用并点名原因。 */
  function wfRenderExperienceToolbar() {
    var note = document.getElementById('wfExecNote');
    if (note) {
      // 执行包说明：固化边界（快照摄于生成时刻、模型恒用员工当前配置、附件正文不保存）
      // + 换模型后的漂移提示。后端读时派生，旧行没有执行包时会点名「重新提炼一次」。
      var drift = (wfEdit && wfEdit.executionDrift) || '';
      var boundary = (wfEdit && wfEdit.executionBoundary) || '';
      var txt = '';
      if (drift) txt += '<b>执行环境已变化：</b>' + esc(drift);
      if (boundary) txt += (txt ? '<br>' : '') + esc(boundary);
      var fmt = (wfEdit && wfEdit.format) || '';
      if (wfEdit && wfEdit.legacyReplay) {
        txt += (txt ? '<br>' : '') + '<b>旧格式不可执行：</b>这条工作流固化的是 workloop 画布配置，' +
          '已整体替换成线性调用流水线。请删掉它，重新从一条成功的执行记录提炼。';
      } else if (fmt === 'pipeline') {
        txt += (txt ? '<br>' : '') + '<b>线性调用流水线：</b>按固化顺序直调工具、模型只生成最终答复，' +
          '不进入 workloop 思考循环，也不重复提交提示词。';
      }
      note.innerHTML = txt;
      note.hidden = !txt;
    }
    var btn = document.getElementById('wfApplyExp');
    if (!btn) return;
    var p = wfExperienceOf(wfEdit);
    btn.hidden = !p;
    if (!p) return;
    var sid = (S.sessionId || '');
    var pipe = wfPipelineOf(wfEdit);
    btn.disabled = !sid;
    btn.title = sid
      ? (pipe
        ? '把这份执行经验写进当前会话；「立即运行」会按 ' + pipe.length + ' 步真实调用链按序执行'
        : '把这份执行经验写进当前会话（后续任务会带上它），或从此撤出')
      : '当前没有选中会话：先回到聊天区选一个会话再应用';
  }

  /** 应用 / 移除的确认窗。后端 apply 一个出口两档（remove 布尔），这里把两档摆在一扇窗里，
   *  免得工具栏挂两枚按钮把动作带挤爆；文案说清「本会话后续任务都会带上」这一事实。 */
  function wfExperienceApplyDialog(wf) {
    var p = wfExperienceOf(wf);
    if (!p) return;
    var sid = S.sessionId || '';
    var sessName = '当前会话';
    if (Array.isArray(S.sessions)) {
      for (var i = 0; i < S.sessions.length; i++) {
        if (S.sessions[i].id === sid) { sessName = S.sessions[i].title || sid; break; }
      }
    }
    var html = '';
    html += '<div class="wf-nc-note">工作流「' + esc(wf.name || '') + '」· ' + esc(p.title || '') + '</div>';
    html += '<div class="wf-nc-note">目标会话：<b>' + esc(sessName) + '</b></div>';
    html += '<div class="wf-exp-preview">' + wfExperienceStepsHtml(p) + '</div>';
    html += '<div class="wf-nc-note">应用后，本会话后续提交的任务都会在模型上下文里带上这份执行指引；' +
      '移除只是把它移出上下文，原文仍留在会话记录里。它不会自动改动任何画布或工具配置。</div>';
    html += '<div class="wf-save-hint wf-dlg-hint" id="wfExpApplyHint" hidden></div>';
    var dlg = wfDialog('应用执行经验', 480, html);
    var hint = document.getElementById('wfExpApplyHint');
    function say(msg) {
      if (!hint) return;
      hint.textContent = msg || '';
      hint.hidden = !msg;
    }
    function doApply(remove) {
      api('POST', '/api/ai/workflows/experience/apply', {
        workflowId: wf.id, sessionId: sid, remove: !!remove
      }).then(function (d) {
        dlg.close();
        if (remove) toast('已把执行经验移出当前会话（移出 ' + (d.removed || 0) + ' 条指引）', 'ok');
        else toast('已应用「' + (d.title || p.title || '') + '」：本会话后续任务会带上这份执行经验', 'ok');
      }).catch(function (e) { say((e && e.message) || '操作失败：服务没有回应'); });
    }
    var cancel = document.createElement('button');
    cancel.className = 'btn ghost'; cancel.type = 'button'; cancel.textContent = '取消';
    cancel.addEventListener('click', dlg.close);
    var removeBtn = document.createElement('button');
    removeBtn.className = 'btn ghost'; removeBtn.type = 'button'; removeBtn.textContent = '移除指引';
    removeBtn.id = 'wfExpRemove';
    removeBtn.addEventListener('click', function () { doApply(true); });
    var okBtn = document.createElement('button');
    okBtn.className = 'btn primary'; okBtn.type = 'button'; okBtn.id = 'wfExpApply';
    okBtn.textContent = '应用到当前会话';
    okBtn.addEventListener('click', function () { doApply(false); });
    dlg.foot.appendChild(cancel);
    dlg.foot.appendChild(removeBtn);
    dlg.foot.appendChild(okBtn);
  }

  /** 提炼弹窗：先预览（不落库），让用户改名称 / 摘要 / 步骤 / 避坑点再确认生成。
   *  scope = { workerId, sessionId, taskId?, taskText?, sessionTitle? }。 */
  function openExperienceDialog(scope) {
    scope = scope || {};
    var wid = scope.workerId || (S.worker && S.worker.id) || '';
    var sid = scope.sessionId || '';
    if (!wid || !sid) { toast('先选中一个会话再提炼', 'warn'); return; }
    var origin = scope.taskId
      ? '任务「' + (scope.taskText || scope.taskId) + '」'
      : '会话「' + (scope.sessionTitle || sid) + '」';

    // 本仓无全局 [hidden] 兜底：这两格用 inline display 收放，别依赖 UA 的 [hidden] 规则
    // （wf-toolbar 那类自写 display 的元素历史上有过「hidden 了还占一行」的坑）。
    var html = '<div id="wfExpLoading" class="wf-nc-note">正在读取' + esc(origin) + '里成功完成的任务轨迹…</div>' +
      '<div id="wfExpForm" style="display:none"></div>' +
      '<div class="wf-save-hint wf-dlg-hint" id="wfExpHint" hidden></div>';
    var dlg = wfDialog('提炼为工作流', 560, html);
    var loading = document.getElementById('wfExpLoading');
    var formBox = document.getElementById('wfExpForm');
    var hint = document.getElementById('wfExpHint');
    var draft = null; // 跨 .then / 事件回调共用，必须留在链外

    function say(msg) {
      if (!hint) return;
      hint.textContent = msg || '';
      hint.hidden = !msg;
    }
    function lineList(s) {
      return String(s || '').split(/\r?\n/).map(function (x) { return x.trim(); })
        .filter(function (x) { return !!x; });
    }

    api('POST', '/api/ai/workflows/experience/preview', {
      workerId: wid, sessionId: sid, taskId: scope.taskId || ''
    }).then(function (d) {
      draft = d;
      var p = d.playbook || {};
      var pipeSteps = Number(d.pipelineSteps || 0);
      var byRules = d.generatedBy === 'rules';
      var head = '';
      head += '<div class="wf-nc-note">来源：' + esc(origin) + ' · ' + (d.taskCount || 0) +
        ' 条成功任务 · ' + (d.roundCount || 0) + ' 轮模型调用</div>';
      head += '<div class="wf-nc-note">' + (byRules
        ? '<b>按轨迹直接整理</b>（模型未参与）：' + esc(d.fallbackCause || '')
        : '<b>模型归纳</b>：下面是归纳出的执行方法，可直接改') + '</div>';
      // 生成之前就得说清整理出了什么：这一版固化的是真实调用序列，不是员工那张 workloop 画布。
      head += '<div class="wf-nc-note">' + (d.replayAvailable
        ? '<b>可整理成线性调用流水线</b>：' + pipeSteps + ' 步（直调工具 ' +
          (d.pipelineToolCalls || 0) + ' 次 / 必需模型调用 ' + (d.pipelineModelCalls || 0) +
          ' 次）；生成时优化掉 ' + (d.pipelineDropped || 0) +
          ' 轮「模型决定调工具」的决策与冗余过程。立即运行按序执行，不让模型重新思考'
        : '<b>不能生成流水线</b>：' + esc(d.pipelineCause || d.canvasCause || '读不到那次执行的逐步数据') +
          '；没有真实轨迹就不生成，绝不回落到旧的 workloop 配置图') + '</div>';
      // jsonflow：生成前只提取「调用序列 + 确切参数 + 参数来源」这三样会参与生成的数据，
      // 由 AI 整理成录制式 / 智能式两条独立工作流。最终答复、统计、工具返回原文、
      // 模型推理过程一律不产出，界面也就不再报这些数字（用户 2026-11-09）。
      if (d.flowMode === 'paired') {
        var flow = d.jsonFlowPreview || {};
        // 预览回包里的 jsonflow 先交给浏览窗暂存：按钮点击时再取，不把整份数据塞进 DOM，
        // 也不为此另开接口（预览只算不写、不调模型这条口径不变）。
        wjxSetPreviewFlow(flow);
        head += '<div class="wf-nc-head">jsonflow · 执行步骤与参数</div>' +
          '<div class="wjx-entry"><button type="button" class="btn tiny" data-wjx-open="preview">' +
          '数据浏览</button><span class="wjx-entry-note">' +
          '按交互式树预览这份最小记录：逐格展开、搜索 key / value、复制 JSON 与路径（只读）</span></div>' +
          '<div class="wf-nc-note">只留任务原文、每格的调用序列、确切参数与参数来源；' +
          '不含模型推理过程、最终答复、工具返回原文与统计数字。</div>' +
          '<div class="wf-nc-note"><b>将生成两条独立工作流</b>：' +
          '「' + esc(p.title || '已验证执行经验') + '」（录制式：' + pipeSteps +
          ' 步、参数全固化）与「' + esc(p.title || '已验证执行经验') +
          '·智能」（约 ' + (d.flowEstimatedSmartTotal || pipeSteps) +
          ' 步，其中 ' + (d.flowEstimatedSmartSteps || 0) + ' 格 / ' +
          (d.flowEstimatedSmartParams || 0) + ' 枚参数在运行时由 AI 按新提示词生成；' +
          '预计再去掉 ' + (d.flowEstimatedDropCount || 0) + ' 步冗余）。' +
          '生成时会把这份结构化 jsonflow 交给 AI 复核参数来源与冗余步骤。</div>';
      }
      // 2026-11-09：提炼读取可切换的 agentloop 画布。预览回包带着本次画布档案与
      // 全量模板清单；这里只做「看 / 切 / 刷新」，不重跑整份轨迹预览（会冲掉已编辑内容）。
      head += '<div class="wf-nc-head">提炼使用的 agentloop 画布</div>' +
        '<div class="wf-nc-note" id="wfExpCanvasInfo"></div>' +
        '<div class="wjx-entry">' +
        '<button type="button" class="btn tiny" id="wfExpOpenCanvas">查看画布</button>' +
        '<select id="wfExpCanvasType" aria-label="切换画布模板"></select>' +
        '<button type="button" class="btn tiny" id="wfExpSwitchCanvas">切换画布</button>' +
        '<button type="button" class="btn tiny ghost" id="wfExpReloadCanvas">重新读取</button>' +
        '</div>' +
        '<div class="wf-nc-note">切换会重载该员工的默认流程（清空手绘节点，有确认）；' +
        '提炼循环会改用新画布上的模型、节点提示词与迭代上限，产物仍是线性流水线。</div>';
      head += '<div class="form-group"><label for="wfExpName">工作流名称</label>' +
        '<input id="wfExpName" type="text" maxlength="60" spellcheck="false" value="' +
        esc(p.title || '已验证执行经验') + '" /></div>';
      head += '<div class="form-group"><label for="wfExpWorker">执行员工</label>' +
        '<select id="wfExpWorker">' + wfWorkerOptsHtml(wid) + '</select></div>';
      head += '<div class="form-group"><label for="wfExpSummary">目标与成功判据</label>' +
        '<textarea id="wfExpSummary" rows="3" spellcheck="false">' + esc(p.summary || '') + '</textarea></div>';
      head += '<div class="form-group"><label for="wfExpSteps">推荐步骤（每行一条）</label>' +
        '<textarea id="wfExpSteps" rows="7" spellcheck="false">' +
        esc((p.steps || []).join('\n')) + '</textarea></div>';
      head += '<div class="form-group"><label for="wfExpPitfalls">避坑点（每行一条，可留空）</label>' +
        '<textarea id="wfExpPitfalls" rows="3" spellcheck="false">' +
        esc((p.pitfalls || []).join('\n')) + '</textarea></div>';
      head += '<div class="form-group"><label>这份经验会用到的工具</label>' +
        '<div class="wf-nc-note">' + esc((d.tools || []).join('、') || '（轨迹里没有工具调用）') + '</div></div>';
      formBox.innerHTML = head;
      loading.style.display = 'none';
      formBox.style.display = 'block';
      // 画布档案只在这扇窗里刷新：paintCanvas 重画信息块与模板下拉，不碰名称 / 步骤等录入值。
      var canvasInfo = d.loopCanvas || {};
      function paintCanvas(c) {
        canvasInfo = c || {};
        var box = document.getElementById('wfExpCanvasInfo');
        if (box) {
          var miss = canvasInfo.source === 'canvas' ? ''
            : '（未读到画布：' + esc(canvasInfo.cause || '未知') + '，按默认配置提炼）';
          box.innerHTML = '<b>' + esc(canvasInfo.label || canvasInfo.loopType || '未读到画布') + '</b>' +
            '（' + esc(canvasInfo.loopType || '-') + '）· ' + Number(canvasInfo.nodeCount || 0) +
            ' 节点 / ' + Number(canvasInfo.edgeCount || 0) + ' 连线 · 提炼最多 ' +
            Number(canvasInfo.maxRounds || 0) + ' 轮' +
            (canvasInfo.modelUsable ? ' · 模型 ' + esc(canvasInfo.modelName || '') : ' · 沿用员工模型') + miss;
        }
        var sel = document.getElementById('wfExpCanvasType');
        if (sel) {
          var list = Array.isArray(canvasInfo.templates) ? canvasInfo.templates : [];
          sel.innerHTML = list.map(function (t) {
            return '<option value="' + esc(t.type) + '"' +
              (t.type === canvasInfo.loopType ? ' selected' : '') + '>' + esc(t.label) + '</option>';
          }).join('');
        }
      }
      paintCanvas(canvasInfo);
      function reloadCanvas() {
        return api('POST', '/api/ai/workflows/experience/canvas', { workerId: wid })
          .then(function (c) { paintCanvas(c); return c; })
          .catch(function (e) { say('读取画布失败：' + ((e && e.message) || '服务没有回应')); });
      }
      var openCanvasBtn = document.getElementById('wfExpOpenCanvas');
      if (openCanvasBtn) openCanvasBtn.addEventListener('click', function () {
        // 画布编辑器是整屏覆盖区弹窗，关掉后这扇提炼窗仍在，已填的内容不会丢。
        if (typeof window.openAgentLoopCanvas === 'function') window.openAgentLoopCanvas(wid);
        else say('画布编辑器还没加载，刷新页面后再试');
      });
      var reloadCanvasBtn = document.getElementById('wfExpReloadCanvas');
      if (reloadCanvasBtn) reloadCanvasBtn.addEventListener('click', function () { reloadCanvas(); });
      var switchCanvasBtn = document.getElementById('wfExpSwitchCanvas');
      if (switchCanvasBtn) switchCanvasBtn.addEventListener('click', function () {
        var sel = document.getElementById('wfExpCanvasType');
        var type = sel ? String(sel.value || '').trim() : '';
        if (!type) { say('先选一套画布模板'); return; }
        if (typeof window.setAgentLoopType !== 'function') {
          say('画布编辑器还没加载，不能切换画布'); return;
        }
        say('正在切换 agentloop 画布…');
        window.setAgentLoopType(wid, type).then(function (g) {
          if (!g) { say('切换未生效（已取消或失败）'); return null; }
          return reloadCanvas();
        }).then(function (c) {
          if (c) say('画布已切换为「' + (c.label || c.loopType) + '」，下一次生成会用新画布的配置');
        });
      });
      // 面板还没开过时 wfWorkers 是空的：照 wfInfoDialog 的口径现拉一次再重画下拉，
      // 否则窗上只挂「（请选择员工）」，而盘上明明有员工。
      if (!wfWorkersCause && !wfWorkers.length && !(Array.isArray(S.workers) && S.workers.length)) {
        wfLoadWorkers().then(function () {
          var sel = document.getElementById('wfExpWorker');
          if (sel) sel.innerHTML = wfWorkerOptsHtml(wid);
        });
      }

      var cancel = document.createElement('button');
      cancel.className = 'btn ghost'; cancel.type = 'button'; cancel.textContent = '取消';
      cancel.addEventListener('click', dlg.close);
      var ok = document.createElement('button');
      ok.className = 'btn primary'; ok.type = 'button'; ok.id = 'wfExpCreate';
      ok.textContent = '生成工作流';
      ok.addEventListener('click', function () {
        var name = String((document.getElementById('wfExpName') || {}).value || '').trim();
        var workerId = String((document.getElementById('wfExpWorker') || {}).value || '').trim();
        var steps = lineList((document.getElementById('wfExpSteps') || {}).value);
        if (!name) { say('工作流名称不能为空'); return; }
        if (!workerId) { say('执行员工要选一位'); return; }
        if (steps.length < 2) { say('推荐步骤至少要有 2 条，否则不成其为工作流'); return; }
        var pb = Object.assign({}, p);
        pb.version = 1;
        pb.title = name;
        pb.summary = String((document.getElementById('wfExpSummary') || {}).value || '').trim();
        pb.steps = steps;
        pb.pitfalls = lineList((document.getElementById('wfExpPitfalls') || {}).value);
        ok.disabled = true;
        // 生成不再是「写完一行就回话」：后端要真跑一次，跑不通还会把病因交给模型调整后再跑。
        ok.textContent = '正在生成并试跑…';
        api('POST', '/api/ai/workflows/experience', {
          // 画布按「弹窗打开时那位员工」读：即使这里把执行员工改派给别人，
          // 切换的仍是当前窗口那张画布，与「查看画布」按钮看到的一致。
          name: name, workerId: workerId, folderId: '', playbook: pb, canvasWorkerId: wid
        }).then(function (wf) {
          dlg.close();
          // ⚠ 用生成回包里的字段判，不照预览的记忆报：两次轨迹读取之间数据可能变了，
          // 落库那行若不是线性流水线，就不能说「已整理出调用链」。
          var isPipe = wf.format === 'pipeline' || !!wf.replayAvailable;
          var tail = isPipe
            ? '（' + (wf.pipelineSteps || 0) + ' 步线性流水线：工具 ' + (wf.pipelineToolCalls || 0) +
              ' 次 / 模型 ' + (wf.pipelineModelCalls || 0) + ' 次；省掉 ' + (wf.pipelineDropped || 0) + ' 轮决策）'
            : '（注意：' + String(wf.canvasCause || (draft && draft.pipelineCause) || '没有真实轨迹') +
              '，这条没能整理成流水线）';
          // 生成回包里的验证账按落库那份算：试跑通过才落库，跑不通后端直接回 400 走下面的 catch。
          var tries = Number(wf.verifyAttempts || 0);
          var verifyTail = wf.verified
            ? '；已试跑通过' + (tries > 1
              ? '（模型按失败病因调整了 ' + (tries - 1) + ' 次）'
              : '（一次跑通）')
            : '；注意：这一条没带验证结果，请手动点「立即运行」确认';
          // 提炼本身也是一轮 agentloop：模型有没有真的参与、连不上时回退到了谁，都要上屏，
          // 不能把「规则兜底出来的流水线」说成「模型思考过」。
          var refineTail = wf.refined
            ? '；模型提炼 ' + Number(wf.refineRounds || 0) + ' 轮 / 调工具 ' +
              Number(wf.refineToolCalls || 0) + ' 次'
            : '；模型没参与提炼（' + String(wf.refineCause || '未知原因').slice(0, 120) +
              '），已按规则 + 确定性自愈兜底';
          var fallbackTail = wf.refineModelNote ? '；⚠ ' + String(wf.refineModelNote) : '';
          // 一次提炼落两条：录制式是主流程，智能式单独一行。AI 整理有没有真的参与、
          // 第二条有没有落成，都要如实说，不能把规则兜底说成「模型整理过」。
          var flowTail = '';
          if (wf.flowMode === 'paired') {
            flowTail = '；已同时生成「' + String(wf.smartWorkflowName || (name + '·智能')) +
              '」' + (wf.smartWorkflowId
                ? '（' + Number(wf.flowSmartSteps || 0) + ' 格 / ' + Number(wf.flowSmartParams || 0) +
                  ' 枚参数运行时由 AI 生成，去掉 ' + Number(wf.flowDroppedCount || 0) + ' 步冗余）'
                : '（未落成：' + String(wf.smartWorkflowCause || '未知原因') + '）');
            flowTail += wf.flowOrganizeBy === 'llm'
              ? '；jsonflow 已由 AI 整理'
              : '；AI 整理未参与（' + String(wf.flowOrganizeCause || '模型不可用') + '），已按规则判参数来源';
            if (wf.flowModelNote) flowTail += '；⚠ ' + String(wf.flowModelNote);
          }
          var canvasTail = wf.loopCanvas
            ? '；提炼画布「' + String(wf.loopCanvas.label || wf.loopCanvas.loopType || '未读到') +
              '」' + Number(wf.loopCanvas.nodeCount || 0) + ' 节点 / 最多 ' +
              Number(wf.loopCanvas.maxRounds || 0) + ' 轮'
            : '';
          toast('已生成工作流「' + name + '」' + tail + verifyTail + refineTail + fallbackTail +
            flowTail + canvasTail + '：工作流列表里可以看到这两条', isPipe && wf.verified ? 'ok' : 'warn');
          // 生成的是一条普通行，落到根层；打开面板并选中，用户立刻看见它躺在列表里。
          openWorkflowModal();
          return wfLoadWfs().then(function () { wfSelectWf(wf.id); });
        }).catch(function (e) {
          ok.disabled = false;
          ok.textContent = '生成工作流';
          // 400 EXPERIENCE_VERIFY_FAILED 的 message 里带着「第几步 / 哪个工具 / 什么病因」
          // 和模型调整记录，原样上屏，别把它压成一句「生成失败」。
          say('没能生成：' + ((e && e.message) || '服务没有回应'));
        });
      });
      dlg.foot.appendChild(cancel);
      dlg.foot.appendChild(ok);
    }).catch(function (e) {
      loading.style.display = 'none';
      say((e && e.message) || '读取执行轨迹失败：服务没有回应');
      var cancel = document.createElement('button');
      cancel.className = 'btn ghost'; cancel.type = 'button'; cancel.textContent = '关闭';
      cancel.addEventListener('click', dlg.close);
      dlg.foot.appendChild(cancel);
    });
  }

  function wfExperienceStepsHtml(p) {
    var s = '<div class="wf-exp-summary">' + esc(p.summary || '') + '</div><ol class="wf-exp-steps">';
    (p.steps || []).forEach(function (x) { s += '<li>' + esc(x) + '</li>'; });
    s += '</ol>';
    if (p.pitfalls && p.pitfalls.length) {
      s += '<div class="wf-nc-note">避坑：' + esc(p.pitfalls.join('；')) + '</div>';
    }
    return s;
  }

  // 事件委托：不往 12-bind.js 里再塞一行（那一片已顶到体量围栏），
  // 且按钮是 wfRenderEditor 每次重绘之外的固定 DOM，委托一次就够。
  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest('#wfApplyExp') : null;
    if (!t || t.disabled || !wfEdit) return;
    e.preventDefault();
    e.stopPropagation();
    wfExperienceApplyDialog(wfEdit);
  });
