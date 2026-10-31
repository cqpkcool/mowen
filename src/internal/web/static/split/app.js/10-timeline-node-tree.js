  // ============================================================ 上下文占用（节点执行明细那三格）
  //
  // v10 起画布上没有独立压缩节点：压缩长在**调 LLM 的节点**上，压的是「紧接着那一次模型调用」的数据。
  // 这张名单与后端 nodes/compress_config.go 的使用点同源（漏一类 = 那一类节点压了却在看板上没有读数；
  // 多一类 = 面板凭空承诺一个压根不调模型的节点的压缩结论），跨语言那一头由契约测试钉住。
  var AL_COMPACT_ENTRY_TYPES = ['model', 'e2e', 'intent', 'judge', 'validate', 'plan', 'summarize', 'model-constraint'];

  // 有「会话历史」这条通道的节点：只有整轮跑在**主会话**上的那两类。
  // 其余六类（含「模型调用约束」）另起一次性评估会话调那一次或几次模型，那份会话里没有累积消息可压
  // ——所以那一格是「不适用」，不是「未触发」：把「这里压根没这条通道」写成「这轮没压」，读的人会以为去配参数能换来点什么。
  var AL_COMPACT_HISTORY_TYPES = ['model', 'e2e'];

  // 三张中文表的键 = compaction.Mode* / Blocked* / Reason* 三组常量的全量（漏一项，界面上就是裸英文）。
  var AL_COMPACT_MODE_TEXT = {
    auto: 'auto（水位越过阈值才压，与模型节点每轮前的自动护栏同一判据）',
    force: 'force（此处无条件压一次）',
    detect: 'detect（只报水位，不动手）',
    off: 'off（该入口不接线：修剪 / 压历史 / 提交前压缩三条都不做）'
  };
  var AL_COMPACT_BLOCKED_TEXT = {
    budget_off: '压缩总开关关闭（触发预算为 0）',
    not_due: '水位未越过阈值（估算 token ≤ 预算 × 触发比例）',
    disabled: '该入口的压缩开关是关着的（不是判据没过，是这里不压）',
    build_failed: '上下文组装失败，已放弃本次',
    nothing_to_compact: '没有可压内容',
    would_grow: '压完反而变大，已回滚不提交'
  };
  var AL_COMPACT_REASON_TEXT = {
    overBudget: '水位越过阈值',
    manual: 'force 档明确按下的那一次'
  };

  function compactModeText(m) { return AL_COMPACT_MODE_TEXT[m] || m || '无读数（后端没回显模式）'; }
  function compactBlockedText(b) { return AL_COMPACT_BLOCKED_TEXT[b] || b || '未知'; }
  function compactReasonText(r) { return AL_COMPACT_REASON_TEXT[r] || r || '未记原因'; }

  /** compactHistoryText 「本轮压历史」那一格：三态各有各的话（不适用 / 无读数 / 触发与否）。 */
  function compactHistoryText(nodeType, ct) {
    if (AL_COMPACT_HISTORY_TYPES.indexOf(nodeType) < 0) {
      return '不适用：本节点在一次性评估会话上调那一次模型，那份会话没有累积历史可压';
    }
    var hr = ct.history;
    if (!hr) {
      return '无读数：主会话这一轮没交回历史压缩报告（它不支持压缩，或在护栏之前就失败）';
    }
    var level = '（当前 ' + (hr.estBefore || 0) + ' / 触发线 ' + (hr.threshold || 0) + ' tokens）';
    if (hr.acted) {
      return '已压缩（' + compactReasonText(hr.reason) + '）：' + (hr.estBefore || 0) + ' → ' + (hr.estAfter || 0) +
        ' tokens（预算 ' + (hr.budget || 0) + '，触发线 ' + (hr.threshold || 0) + '；消息 ' +
        (hr.messagesBefore || 0) + ' → ' + (hr.messagesAfter || 0) + ' 条，摘要调用 ' + (hr.summaryCallCount || 0) +
        ' 次' + (hr.stage ? '，停在阶梯 ' + hr.stage : '') + '）';
    }
    if (hr.mode === 'detect' && hr.wouldAct) {
      return '未触发（detect 只报水位：判据成立，这一处若动手会压）' + level;
    }
    return '未触发（' + compactBlockedText(hr.blocked) + '）' + level;
  }

  /** compactInputText 「本轮压流程数据」那一格：压的是即将进本节点那一次模型的 prompt 片段。
   *  注意它**不改节点产出**——产出仍是模型自己的回复或节点的判定，与 v10 前那个独立压缩节点不同
   *  （那里输出就是压缩后的文本）。 */
  function compactInputText(ct) {
    if (ct.mode === 'off') return 'off 档：这一处压根不接线，没有去量这份流程数据';
    var ir = ct.input;
    if (!ir) return '无读数：这一轮没有可压的流程数据（上游没产出，或压缩用的评估会话没起来）';
    var level = '（触发线 ' + (ir.threshold || 0) + '，当前 ' + (ir.estBefore || 0) + ' tokens';
    if (ir.acted) {
      return '已压缩（' + compactReasonText(ir.reason) + '）：进模型的就是这份压缩后的文本' + level +
        ' → ' + (ir.estAfter || 0) + ' tokens，' + (ir.charsBefore || 0) + ' 字 → ' + (ir.charsAfter || 0) + ' 字）';
    }
    if (ir.wouldAct) return '未压（detect 只报水位：判据成立，这一处若动手会压），原文照进模型' + level + '）';
    return '未压（' + compactBlockedText(ir.blocked) + '），原文照进模型' + level + '）';
  }

  /** compactEffectiveText 这一处真正生效的那套参数（配置层算出来的，不是面板上填的那套）。 */
  function compactEffectiveText(ct) {
    var eff = ct.effective || {};
    var keys = Object.keys(eff);
    if (!keys.length) return '无读数：会话没回显生效参数（这条腿按 worker 全局口径跑）';
    var allZero = keys.every(function (k) { return !eff[k]; });
    if (allZero) return '无读数：回显的参数全是零值（这条会话不支持压缩口径，实际按 worker 全局口径跑）';
    return keys.map(function (k) { return k + '=' + eff[k]; }).join('　');
  }

  function renderNodeTree(roundTraces, nodeRuns, panel) {
    var rtList = roundTraces.slice();
    var modelRtIdx = 0;
    var treeRoot = el('div', 'rt-node-tree-root');
    // 手动刷新携带的折叠态（manualTraceRefresh 收集）；初次打开为 null，走默认首节点展开。
    var rtOpen = S._rtOpenState || null;
    S._rtOpenState = null;

    // 运行级汇总（供结束节点「结果汇总」与工具节点结果 join 用，一次遍历算完）：
    // maxRound 全运行最大轮次；totalTokens 各模型节点 usage.total 累加；
    // toolCallCount 各模型节点 responseJson.toolCalls 计数累加；
    // modelReqMsgsByRound[round] 模型节点 requestJson.messages（ToAPI 形状，tool 结果带 tool_call_id/name）；
    // modelRespCallsByRound[round] 模型节点 responseJson.toolCalls 原文（{id,function:{name,arguments}}）。
    var runAgg = { maxRound: 0, nodeCount: 0, totalTokens: 0, toolCallCount: 0 };
    var modelReqMsgsByRound = {};
    var modelRespCallsByRound = {};
    nodeRuns.forEach(function (r) {
      if (!r || r.status === 'pending') return;
      runAgg.nodeCount++;
      if (r.round > runAgg.maxRound) runAgg.maxRound = r.round;
      if ((r.nodeType || r.node_type) !== 'model') return;
      var resp = r.responseJson || r.response_json || {};
      var usage = resp.usage || {};
      runAgg.totalTokens += (+usage.total) || 0;
      var tcs = Array.isArray(resp.toolCalls) ? resp.toolCalls : [];
      runAgg.toolCallCount += tcs.length;
      if (r.round != null) {
        modelRespCallsByRound[r.round] = tcs;
        var rq = r.requestJson || r.request_json || {};
        if (Array.isArray(rq.messages)) modelReqMsgsByRound[r.round] = rq.messages;
      }
    });

    nodeRuns.forEach(function (nr, idx, arr) {
      if (nr.status === 'pending') return;

      var nodeType = nr.nodeType || nr.node_type || 'unknown';
      // 执行过程以「节点名称」为标题：轨迹重建路径带 name（如「模型思考」「是否调用工具」），
      // 画布引擎路径无独立 name 时回退到类型标签。有 name 时再附一个类型小标签，便于对照节点类型。
      var nodeName = nr.name || nodeTypeLabel(nodeType);
      var statusBadge = nodeStatusBadge(nr.status);
      var duration = nr.endedAt && nr.startedAt ? (nr.endedAt - nr.startedAt) + 'ms' : '—';
      var roundInfo = nr.round ? '第 ' + nr.round + ' 轮' : '';

      // 模型节点取 round_traces 只在「这一轮真的跑完了」时推进游标：trace 行是模型返回之后
      // 才落的（recordRoundTrace 排在返回处理之后，且报错/取消的分支直接 return），
      // 所以 status != done 的模型节点压根没有 trace 可配。
      // 曾经这里是无条件推进的：一次中断留下的 status=running 节点（request_json 也是空的）
      // 会白吃掉一格，从那一刻起这个会话的面板整条尾巴都往后错一位，
      // 跨 run 还会把上一个 run 的末轮配到下一个 run 的首轮 trace 上。
      var rt = {};
      if (nodeType === 'model' && nr.status === 'done' && modelRtIdx < rtList.length) {
        rt = rtList[modelRtIdx];
        modelRtIdx++;
      }

      var rtMsgs = rtArray(rt.submittedMessages);
      var rtCfg = rtObject(rt.submittedConfig);
      var rtTools = rtArray(rt.submittedTools);
      var rtTokens = rtObject(rt.returnedTokens);
      var rtToolCalls = rtArray(rt.returnedToolCalls);
      var rtToolsExec = rtArray(rt.toolsExecuted);

      // request_json / response_json 是 ModelExecutor 在「请求已组装、尚未提交」与「模型返回」
      // 两个时刻落库的真请求体与真回包（画布路径两条都写，内置 loop 也会经 loopSessionState 写）。
      var modelReqJ = (nodeType === 'model' && nr.requestJson) || {};
      var modelRespJ = (nodeType === 'model' && nr.responseJson) || {};
      // 「提交了什么」只认 request_json，rt 那份退回作兜底（节点没有 request_json 时，
      // 例如历史行或由 chat_events 轨迹重建出来的节点）。
      // 为什么不能优先用 rt.submitted_messages：它记的是 s.messages（会话内存里的历史），
      // 不是组装完发出去那份——本轮 attach 进去的系统块与压缩块都不在其中，
      // 实测同一轮相差 1~2 条、压缩那几轮 rt 反而多 10~22 条，
      // 而且 26/112 条的第一条直接是 user（压根没有人设与注入块）——面板显示它就是在展示一份没发出去的请求。
      // 来源芯片不因此丢：nodeRunObject 在读取侧已给 request_json 的 messages 补过 source
      // （buildmessage.MessageSource 按角色 + 头部判），只有要靠运行时位置判的那三档（本轮输入 / 会话历史 /
      // 循环生成）在这一路标不出来。
      var reqMsgs = rtArray(modelReqJ.messages);
      var effMsgs = reqMsgs.length ? reqMsgs : rtMsgs;
      var effCfg = rtCfg;
      if (!Object.keys(effCfg).length && (modelReqJ.model || modelReqJ.temperature != null)) {
        effCfg = {};
        if (modelReqJ.model) effCfg.model = modelReqJ.model;
        if (modelReqJ.temperature != null) effCfg.temperature = modelReqJ.temperature;
        if (modelReqJ.max_tokens) effCfg.max_tokens = modelReqJ.max_tokens;
        if (modelReqJ.tool_choice) effCfg.tool_choice = modelReqJ.tool_choice;
        if (modelReqJ.reasoning_effort) effCfg.reasoning_effort = modelReqJ.reasoning_effort;
        if (modelReqJ.thinking) effCfg.thinking = 'enabled';
        if (modelReqJ.stream != null) effCfg.stream = modelReqJ.stream;
      }
      // request/response 里的 tools / toolCalls 是 OpenAI 线上格式（function 内嵌），摊平成渲染器期望的结构。
      // 注意：round_traces 存的 submittedTools 与 request_json 存的 tools 是同一形状，都必须过归一化；
      // 此前只有回退分支做映射，round_traces 非空时直接用原文导致全部渲染成 unknown。
      var normTool = function (t) {
        if (typeof t === 'string') return { name: t, description: '', parameters: {} };
        var fn = (t && t.function) || {};
        return { name: fn.name || (t && t.name) || 'unknown', description: fn.description || (t && t.description) || '', parameters: fn.parameters || (t && t.parameters) || {} };
      };
      var effTools = (rtTools.length ? rtTools : rtArray(modelReqJ.tools)).map(normTool);
      var effToolCalls = rtToolCalls.length ? rtToolCalls : rtArray(modelRespJ.toolCalls).map(function (tc) {
        var fn = (tc && tc.function) || {};
        return { name: fn.name || (tc && tc.name) || 'unknown', arguments: fn.arguments != null ? fn.arguments : (tc && tc.arguments) };
      });
      var effTokens = (rtTokens.prompt || rtTokens.completion || rtTokens.total) ? rtTokens : {
        prompt: modelRespJ.usage && modelRespJ.usage.promptTokens,
        completion: modelRespJ.usage && modelRespJ.usage.completionTokens,
        total: modelRespJ.usage && modelRespJ.usage.totalTokens
      };
      var effContent = rt.returnedContent || modelRespJ.content || '';
      var effReasoning = rt.returnedReasoning || modelRespJ.reasoning || '';

      // 构建一级节点
      var nodeWrap = el('div', 'rt-node-tree-node');
      nodeWrap.setAttribute('data-nrid', nr.id || ('idx' + idx));

      // 标题行
      var head = el('div', 'rt-node-tree-head');
      var arrow = el('span', 'rt-node-tree-arrow', idx === 0 ? '▼' : '▶');
      var idxBadge = el('span', 'rt-node-idx', circledNum(idx + 1));
      var title = el('span', 'rt-node-tree-title', nodeName);
      var meta = el('span', 'rt-node-tree-meta');
      var power = nodePowerInfo(nodeType, nr);
      var toolCount = (nodeType === 'model') ? effToolCalls.length : 0;
      meta.innerHTML = statusBadge +
        (roundInfo ? ' <span class="rt-node-round">' + roundInfo + '</span>' : '') +
        ' <span class="rt-node-duration">' + duration + '</span>' +
        ' <span class="rt-node-power ' + power.cls + '">' + power.tag + '</span>' +
        (nr.name ? ' <span class="rt-node-type">' + nodeTypeLabel(nodeType) + '</span>' : '') +
        (toolCount ? ' <span class="rt-node-tools">⚙' + toolCount + '</span>' : '');
      head.appendChild(arrow);
      head.appendChild(idxBadge);
      head.appendChild(title);
      head.appendChild(meta);

      // 内容区
      var body = el('div', 'rt-node-tree-body');
      if (idx !== 0) body.style.display = 'none';

      // ==========================================
      //  1. 开始节点（start）：展示会话创建/复用、任务注入、配置加载、上下文初始化
      // ==========================================
      if (nodeType === 'start') {
        var startReq = nr.requestJson || {};
        var sess = startReq.session || {};
        var taskInj = startReq.taskInjection || {};
        var cfg = startReq.config || {};
        var ctxInit = startReq.contextInit || {};

        // ① 会话创建 / 复用
        body.appendChild(makeSection('会话创建 / 复用', function (body) {
          body.appendChild(makeKV('会话 ID', sess.id || '—'));
          body.appendChild(makeKV('Worker ID', sess.workerId || '—'));
          body.appendChild(makeKV('类型', sess.reused ? '复用既有会话' : '新建会话'));
        }));

        // ② 任务注入
        body.appendChild(makeSection('任务注入', function (body) {
          var status = taskInj.injected
            ? '已注入（跳过重复）'
            : (taskInj.userPersisted ? '用户消息已由调度器落库（跳过重复落库）' : '待注入为首条 user 消息');
          body.appendChild(makeKV('状态', status));
          // text = 本节点真正追加的那份（已注入时为空）；task = 本轮任务原文，恒在。
          // 只读 text 的话，凡是注入过的会话这一节都是空白——状态说「已注入」，却不说明注入了什么。
          var taskShow = taskInj.text || taskInj.task;
          if (taskShow) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = String(taskShow);
            body.appendChild(pre);
          }
        }));

        // ③ 配置加载（系统提示词 / 模型 / 工具）
        body.appendChild(makeSection('配置加载（系统提示词 / 模型 / 工具）', function (body) {
          body.appendChild(makeKV('模型', (cfg.provider ? cfg.provider + '/' : '') + (cfg.model || '—')));
          body.appendChild(makeKV('模式', cfg.mode || '—'));
          body.appendChild(makeKV('系统提示词', cfg.systemPromptLen ? (cfg.systemPromptLen + ' 字符') : '空'));
          var tools = (cfg.tools || []);
          body.appendChild(makeKV('工具数', String(tools.length)));
          if (tools.length) {
            var tw = el('div', 'rt-cfg');
            tools.forEach(function (t) {
              var chip = el('span', 'rt-cfg-kv');
              chip.appendChild(el('span', 'rt-cfg-k', '工具'));
              chip.appendChild(el('span', 'rt-cfg-v', t));
              tw.appendChild(chip);
            });
            body.appendChild(tw);
          }
        }));

        // ④ 上下文初始化（system + user）
        body.appendChild(makeSection('上下文初始化（system + user）', function (body) {
          if (ctxInit.systemPrompt) {
            body.appendChild(makeSubSection('system 提示词', function (b) {
              var pre = el('pre', 'rt-node-pre');
              pre.textContent = String(ctxInit.systemPrompt);
              b.appendChild(pre);
            }));
          }
          if (ctxInit.user) {
            body.appendChild(makeSubSection('user（首条消息）', function (b) {
              var pre = el('pre', 'rt-node-pre');
              pre.textContent = String(ctxInit.user);
              b.appendChild(pre);
            }));
          } else {
            body.appendChild(makeKV('user', '（已注入，不重复追加）'));
          }
        }));

        // ⑤ 流出数据（初始消息列表 → 流向模型节点）
        body.appendChild(makeSection('流出数据（初始消息列表 → 流向模型节点）', function (body) {
          if (nr.output) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = formatRawText(nr.output);
            body.appendChild(pre);
          }
        }));
      }

      // ==========================================
      //  2. 模型节点（model）
      // ==========================================
      if (nodeType === 'model') {
        // 输入（上游消息上下文）：模型节点的真实流入 = 本次提交给 LLM 的完整消息列表
        //（request_json.messages，含系统提示/历史/工具结果回喂），无记录时给出占位提示。
        // 注：不再展示「上一节点输出」—— nr.output 是本节点自身产出（已在流出数据展示），
        // 挂在流入下会与「模型产出」重复且标签错位。
        body.appendChild(makeSection('输入（上游消息上下文）', function (body) {
          // 提交消息
          if (effMsgs.length) {
            body.appendChild(makeSubSection('提交消息（' + effMsgs.length + ' 条）', function (body) {
              // 来源统计
              var srcCount = {};
              effMsgs.forEach(function (m) { var s = m && m.source ? m.source : 'unannotated'; srcCount[s] = (srcCount[s] || 0) + 1; });
              if (Object.keys(srcCount).length) {
                var statWrap = el('div', 'rt-src-stat');
                Object.keys(srcCount).sort().forEach(function (s) {
                  statWrap.appendChild(el('span', 'rt-src rt-src-' + srcClass(s), s + ' × ' + srcCount[s]));
                });
                body.appendChild(statWrap);
              }
              // 每条消息详情
              var subWrap = el('div', 'rt-msgs');
              effMsgs.forEach(function (m, mi) {
                var row = el('div', 'rt-msg');
                row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
                row.appendChild(el('span', 'rt-src rt-src-' + srcClass(m && m.source), (m && m.source) || 'unannotated'));
                row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
                // content 可能是多模态块数组（用户消息带图时后端就是数组）：走 rtMsgContentEl 出原文+缩略图，
                // 不再 String() 成「[object Object], [object Object]」（2026-10-22 用户截图那两个对象）。
                var c = rtMsgContentEl(m);
                row.appendChild(c);
                subWrap.appendChild(row);
              });
              body.appendChild(subWrap);
            }));
          } else {
            body.appendChild(el('div', 'rt-empty', '无提交消息记录（该节点未落库 request_json）'));
          }
        }));

        // 任务注入检查：首轮（round<=1）由首节点注入用户任务文本，非首轮不重复注入
        //（任务文本已在首轮进入会话历史）。注入文本取本轮提交消息中的首条 user 消息。
        body.appendChild(makeSection('任务注入检查', function (body) {
          if (nr.round != null && nr.round > 1) {
            body.appendChild(el('div', 'rt-sub sub2', '非首轮，不重复注入（任务文本已在首轮进入会话历史）'));
            return;
          }
          var firstUser = null;
          for (var ui = 0; ui < effMsgs.length; ui++) {
            if (effMsgs[ui] && effMsgs[ui].role === 'user') { firstUser = effMsgs[ui]; break; }
          }
          if (firstUser && firstUser.content) {
            body.appendChild(el('div', 'rt-sub sub2', '首轮已注入用户任务文本'));
            var injPre = el('pre', 'rt-node-pre');
            injPre.textContent = rtMsgText(firstUser);
            body.appendChild(injPre);
          } else {
            body.appendChild(el('div', 'rt-empty', '未找到可注入的用户任务文本'));
          }
        }));

        // 执行节拍：调用计数（轮次）/ 节点标签（流式打标）/ 提交前落库状态。
        // 全局累计调用计数未持久化，这里展示本轮轮次；流式 delta/reasoning 帧打标用 nodeId。
        body.appendChild(makeSection('执行节拍', function (body) {
          body.appendChild(makeKV('调用轮次', nr.round != null ? ('第 ' + nr.round + ' 轮模型调用') : '未知'));
          body.appendChild(makeKV('流式标签', nr.nodeId || nr.node_id || '—'));
          body.appendChild(makeKV('提交前落库', effMsgs.length
            ? ('request_json 已在请求组装完成时落库（' + effMsgs.length + ' 条消息 · ' + effTools.length + ' 个工具）')
            : '未落库（该节点缺失 request_json）'));
        }));

        // ② 节点配置（模型/温度/工具）
        var cfgKeys = Object.keys(effCfg);
        if (cfgKeys.length) {
          body.appendChild(makeSection('节点配置（模型/温度/工具）', function (body) {
            var cfgWrap = el('div', 'rt-cfg');
            cfgKeys.sort().forEach(function (k) {
              cfgWrap.appendChild(makeKV(k, effCfg[k]));
            });
            body.appendChild(cfgWrap);
          }));
        }

        // ③ 可用工具
        if (effTools.length) {
          body.appendChild(makeSection('可用工具（' + effTools.length + ' 个）', function (body) {
            var toolsWrap = el('div', 'rt-tools');
            effTools.forEach(function (tool, i) {
              var row = el('div', 'rt-tool');
              row.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              row.appendChild(el('span', 'rt-tool-name', tool.name || 'unknown'));
              if (tool.description) {
                row.appendChild(el('span', 'rt-tool-desc', tool.description));
              }
              // 参数 schema 可展开
              var hasParams = tool.parameters && Object.keys(tool.parameters).length;
              if (hasParams) {
                var detail = el('div', 'rt-tool-detail');
                var detailInner = el('pre', 'rt-tool-params');
                detailInner.textContent = JSON.stringify(tool.parameters, null, 2);
                detail.appendChild(detailInner);
                row.appendChild(detail);
                row.style.cursor = 'pointer';
                row.title = '点击展开/收起参数 schema';
                row.addEventListener('click', function () { detail.classList.toggle('active'); });
              }
              toolsWrap.appendChild(row);
            });
            body.appendChild(toolsWrap);
          }));
        }

        // ④ 流出数据（本节点产出）
        var hasOutflow = effContent || effReasoning || effToolCalls.length || effTokens.prompt || nr.output;
        if (hasOutflow) {
          body.appendChild(makeSection('流出数据（本节点产出）', function (body) {
            // 模型返回文本
            if (effContent || effReasoning) {
              body.appendChild(makeSubSection('模型返回文本', function (body) {
                if (effContent) {
                  var contentBox = el('div', 'rt-returned');
                  contentBox.textContent = effContent;
                  body.appendChild(contentBox);
                }
                if (effReasoning) {
                  body.appendChild(el('div', 'rt-sub sub2', '推理 (reasoning)'));
                  var rb = el('div', 'rt-returned reasoning');
                  rb.textContent = effReasoning;
                  body.appendChild(rb);
                }
              }));
            }
            // 来自 chat_events 轨迹重建（内置 loop 无 round_traces 映射）：直接展示节点输出
            if (!effContent && !effReasoning && nr.output) {
              body.appendChild(makeSubSection('模型产出（节点输出）', function (body) {
                var pre = el('pre', 'rt-node-pre');
                pre.textContent = formatRawText(nr.output);
                body.appendChild(pre);
              }));
            }
            // 工具调用请求
            if (effToolCalls.length) {
              body.appendChild(makeSubSection('工具调用请求（' + effToolCalls.length + ' 次）', function (body) {
                var tcWrap = el('div', 'rt-tool-calls');
                effToolCalls.forEach(function (tc, i) {
                  var tcRow = el('div', 'rt-tool-call');
                  tcRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
                  tcRow.appendChild(el('span', 'rt-tool-name', tc.name || 'unknown'));
                  if (tc.arguments) {
                    var paramsDetail = el('div', 'rt-tool-detail');
                    var paramsPre = el('pre', 'rt-tool-params');
                    paramsPre.textContent = typeof tc.arguments === 'string' ? tc.arguments : JSON.stringify(tc.arguments, null, 2);
                    paramsDetail.appendChild(paramsPre);
                    tcRow.appendChild(paramsDetail);
                    tcRow.style.cursor = 'pointer';
                    tcRow.addEventListener('click', function () { paramsDetail.classList.toggle('active'); });
                  }
                  tcWrap.appendChild(tcRow);
                });
                body.appendChild(tcWrap);
              }));
            }
            // Token 用量
            if (effTokens.prompt || effTokens.completion || effTokens.total) {
              body.appendChild(makeSubSection('Token 用量', function (body) {
                var tokRow = el('div', 'rt-cfg');
                tokRow.appendChild(makeKV('Prompt', effTokens.prompt || 0));
                tokRow.appendChild(makeKV('Completion', effTokens.completion || 0));
                tokRow.appendChild(makeKV('Total', effTokens.total || 0));
                body.appendChild(tokRow);
              }));
            }
          }));
        }

        // ⑤ 工具执行结果
        if (rtToolsExec.length) {
          body.appendChild(makeSection('工具执行结果（' + rtToolsExec.length + ' 个）', function (body) {
            var execWrap = el('div', 'rt-tools-exec');
            rtToolsExec.forEach(function (toolName, i) {
              var row = el('div', 'rt-tool-exec-item');
              row.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              row.appendChild(el('span', 'rt-tool-name', toolName));
              execWrap.appendChild(row);
            });
            body.appendChild(execWrap);
          }));
        }
        // ⑥ 输出更新与流向：lastOutput/lastToolCalls 写回会话上下文；
        // 有工具调用 → 工具节点（下一轮），否则 → 结束节点（直接答复）。
        body.appendChild(makeSection('输出更新与流向', function (body) {
          body.appendChild(makeKV('lastOutput', '已更新（' + (effContent || '').length + ' 字符）'));
          body.appendChild(makeKV('lastToolCalls', '已更新（' + effToolCalls.length + ' 个）'));
          body.appendChild(makeKV('流向', effToolCalls.length ? '→ 工具节点（存在工具调用请求）' : '→ 结束节点（无工具调用，直接答复）'));
        }));

        // ⑦ 错误处理：API 调用失败 / 空响应（nr.errorMsg 由 MarkError 写入）。
        if (nr.errorMsg) {
          body.appendChild(makeSection('错误处理', function (body) {
            var kind = '上游 API 调用失败';
            if (/空响应/.test(nr.errorMsg)) kind = '空响应（模型返回为空）';
            else if (/取消|cancel/i.test(nr.errorMsg)) kind = '用户手动终止';
            body.appendChild(makeKV('错误类型', kind));
            var errPre = el('pre', 'rt-node-pre');
            errPre.textContent = String(nr.errorMsg);
            body.appendChild(errPre);
          }));
        }
      }

      // ==========================================
      //  3. 判断 / 验证节点（judge / validate）
      // ==========================================
      if (nodeType === 'judge' || nodeType === 'validate') {
        // ① 流入数据（上游输入）
        body.appendChild(makeSection('流入数据（上游输入）', function (body) {
          if (nr.output) {
            body.appendChild(makeSubSection('判断输入（上一节点输出）', function (body) {
              var pre = el('pre', 'rt-node-pre');
              pre.textContent = formatRawText(nr.output);
              body.appendChild(pre);
            }));
          }
        }));

        // ② 流出数据（判定结果）
        if (nr.judge && Object.keys(nr.judge).length) {
          body.appendChild(makeSection('流出数据（判定结果）', function (body) {
            // 最终判定结果
            body.appendChild(makeSubSection('最终判定结果', function (body) {
              body.appendChild(renderJudgeDetail(nr.judge));
            }));
          }));
        }

        // ③ 模型调用详情（独立 eval 会话）
        var hasReq = nr.requestJson && Object.keys(nr.requestJson).length;
        var hasResp = nr.responseJson && Object.keys(nr.responseJson).length;
        if (hasReq || hasResp) {
          body.appendChild(makeSection('模型调用详情（独立 eval 会话）', function (body) {
            // 提交给 LLM 的请求
            if (hasReq) {
              body.appendChild(makeSubSection('提交给 LLM 的请求', function (body) {
                var reqMsgs = nr.requestJson.messages || [];
                if (reqMsgs.length) {
                  body.appendChild(el('div', 'rt-sub sub2', '提交消息（' + reqMsgs.length + ' 条）'));
                  var reqMsgWrap = el('div', 'rt-msgs');
                  reqMsgs.forEach(function (m, mi) {
                    var row = el('div', 'rt-msg');
                    row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
                    row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
                    // 同 rtMsgContentEl：数组型 content（多模态块）要出原文+缩略图，不能 String()。
                    var c = rtMsgContentEl(m);
                    row.appendChild(c);
                    reqMsgWrap.appendChild(row);
                  });
                  body.appendChild(reqMsgWrap);
                }
              }));
            }
            // LLM 返回的结果
            if (hasResp) {
              body.appendChild(makeSubSection('LLM 返回结果', function (body) {
                if (nr.responseJson.content) {
                  body.appendChild(el('div', 'rt-sub sub2', '返回文本'));
                  var respContent = el('div', 'rt-returned');
                  respContent.textContent = nr.responseJson.content;
                  body.appendChild(respContent);
                }
                if (nr.responseJson.tokens) {
                  var tok = nr.responseJson.tokens;
                  body.appendChild(el('div', 'rt-sub sub2', 'Token 用量'));
                  var tokRow = el('div', 'rt-cfg');
                  tokRow.appendChild(makeKV('Prompt', tok.prompt || 0));
                  tokRow.appendChild(makeKV('Completion', tok.completion || 0));
                  tokRow.appendChild(makeKV('Total', tok.total || 0));
                  body.appendChild(tokRow);
                }
              }));
            }
          }));
        }
      }

      // ==========================================
      //  4. 分支/意图分流节点（branch/intent）：自身仅透传，路由决策来自引擎 EDGE_TAKEN（已落库 nodeRun.responseJson）
      //     intent 的 responseJson 同时含分类模型返回，这里增量合并了 nextNode/label/reason。
      // ==========================================
      if (nodeType === 'branch' || nodeType === 'intent') {
        // ① 流入数据（上游输出文本，branch/intent 透传 lastOutput）
        if (nr.output) {
          body.appendChild(makeSection('流入数据（上游输出文本）', function (body) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = formatRawText(nr.output);
            body.appendChild(pre);
          }));
        }

        // ② 路由决策（来自运行时 EDGE_TAKEN：命中规则 label + 理由 + 目标节点）
        var dec = nr.responseJson || {};
        var decSec = makeSection('路由决策', function (body) {
          // 分支节点不调模型，所以这一节没有「提交信息 / 模型参数」——空着会被读成数据丢了，显式说明。
          if (dec.noModel) {
            body.appendChild(el('div', 'rt-route-reason-row',
              '本节点不调用模型，选边由引擎按规则求值（因此没有提交信息 / 模型参数）'));
          }
          if (dec.label) {
            body.appendChild(el('div', 'rt-route-label-row', '命中规则：' + dec.label));
          }
          if (dec.reason) {
            body.appendChild(el('div', 'rt-route-reason-row', '理由：' + dec.reason));
          }
          if (dec.nextNode) {
            var nextRow = el('div', 'rt-route-next-row');
            nextRow.appendChild(el('span', 'rt-route-label', '走向：'));
            nextRow.appendChild(el('span', 'rt-route-target', routeTargetText(dec)));
            body.appendChild(nextRow);
          }
          if (!dec.label && !dec.reason && !dec.nextNode) {
            body.appendChild(el('div', 'rt-empty', '无路由决策记录（运行时未下发 EDGE_TAKEN 或未落库）'));
          }

          // ③ 评估依据（引擎落库的整张规则清单求值结果 + 输入信号快照）。
          //    只给命中那一条回答不了「为什么不是那条 skip」——排在命中项之后、没轮到的规则也要看得见。
          //    历史 nodeRun 没有这两个键，整节不渲染（不靠前端凭不存在的数据编内容）。
          var decRules = Array.isArray(dec.rules) ? dec.rules : [];
          var sig = dec.signals || {};
          if (decRules.length || (sig && Object.keys(sig).length)) {
            body.appendChild(makeSubSection('评估依据（规则按出边顺序求值，首条命中即停）', function (sb) {
              if (decRules.length) {
                var rw = el('div', 'rt-cfg');
                decRules.forEach(function (r, ri) {
                  rw.appendChild(makeKV('#' + (ri + 1) + ' ' + ((r && r.label) || '?'),
                    routeRuleStateText(r) + ' → ' + routeTargetText(r)));
                });
                sb.appendChild(rw);
              }
              if (sig && Object.keys(sig).length) {
                sb.appendChild(el('div', 'rt-sub sub2', '求值时的输入快照'));
                var sw = el('div', 'rt-cfg');
                var sj = sig.judge || {};
                sw.appendChild(makeKV('判定', sj.verdict || '无判定'));
                if (sj.score !== undefined) sw.appendChild(makeKV('分数', String(sj.score)));
                if (sj.issues !== undefined) sw.appendChild(makeKV('问题数', String(sj.issues)));
                if (sj.skipReason) sw.appendChild(makeKV('不适用原因', sj.skipReason));
                if (sj.intent) sw.appendChild(makeKV('意图', sj.intent));
                if (sig.toolCalls !== undefined) sw.appendChild(makeKV('工具调用数', String(sig.toolCalls)));
                if (sig.outputChars !== undefined) sw.appendChild(makeKV('上游输出', sig.outputChars + ' 字符'));
                if (sig.planRemaining !== undefined) sw.appendChild(makeKV('计划剩余步骤', String(sig.planRemaining)));
                sb.appendChild(sw);
              }
            }));
          }
        });
        body.appendChild(decSec);
      }

      //  4b. 意图分流节点：分类结果（标签 + 模型原始输出）与被分类的输入文本
      if (nodeType === 'intent' && nr.judge && nr.judge.intent !== undefined) {
        body.appendChild(makeSection('流出数据（意图分类）', function (body) {
          body.appendChild(renderJudgeDetail(nr.judge));
        }));
      }

      // ==========================================
      //  5. 工具节点（tools）
      // ==========================================
      if (nodeType === 'tools') {
        // 输入：同轮模型节点返回的 tool_calls（{id, function:{name, arguments}}）；
        // 回退本节点 requestJson.toolCalls（轨迹重建路径）。无调用时为空转透传。
        var sameRoundCalls = modelRespCallsByRound[nr.round] || [];
        var ownReq = (nr.requestJson || nr.request_json) || {};
        var ownReqCalls = Array.isArray(ownReq.toolCalls) ? ownReq.toolCalls : [];
        var inCalls = sameRoundCalls.length ? sameRoundCalls : ownReqCalls;
        // 执行结果：下一轮（round+1）模型请求中的 role=tool 消息，
        // 按 tool_call_id 精确 join（兼容 toolCallId 写法），取不到时按工具名回退。
        var nextMsgs = modelReqMsgsByRound[(nr.round || 0) + 1] || [];
        var findToolResult = function (callId, callName) {
          for (var ri = 0; ri < nextMsgs.length; ri++) {
            var m = nextMsgs[ri];
            if (!m || m.role !== 'tool') continue;
            if (callId && (m.tool_call_id === callId || m.toolCallId === callId)) return m;
          }
          for (var rj = 0; rj < nextMsgs.length; rj++) {
            var m2 = nextMsgs[rj];
            if (m2 && m2.role === 'tool' && callName && m2.name === callName) return m2;
          }
          return null;
        };
        var normInCall = function (tc) {
          if (typeof tc === 'string') return { id: '', name: tc, args: '' };
          var fn = (tc && tc.function) || {};
          var args = fn.arguments != null ? fn.arguments : ((tc && tc.arguments) || '');
          return { id: (tc && (tc.id || tc.callId)) || '', name: fn.name || (tc && tc.name) || 'unknown', args: args };
        };
        // 结果文本是否命中失败标记（role=tool 消息不带成功位，只能按文案启发式判定）。
        var toolFailRe = /未知工具|执行失败|参数错误|执行超时|timeout|timed out/i;
        if (inCalls.length) {
          body.appendChild(makeSection('输入（模型返回的 tool_calls · ' + inCalls.length + ' 个）', function (body) {
            var tcWrap = el('div', 'rt-tool-calls');
            inCalls.forEach(function (rawTc, i) {
              var tc = normInCall(rawTc);
              var tcRow = el('div', 'rt-tool-call');
              tcRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              tcRow.appendChild(el('span', 'rt-tool-name', tc.name));
              if (tc.id) tcRow.appendChild(el('span', 'mmeta', tc.id));
              if (tc.args) {
                var paramsDetail = el('div', 'rt-tool-detail');
                var paramsPre = el('pre', 'rt-tool-params');
                paramsPre.textContent = typeof tc.args === 'string' ? tc.args : JSON.stringify(tc.args, null, 2);
                paramsDetail.appendChild(paramsPre);
                tcRow.appendChild(paramsDetail);
                tcRow.style.cursor = 'pointer';
                tcRow.addEventListener('click', function () { paramsDetail.classList.toggle('active'); });
              }
              tcWrap.appendChild(tcRow);
            });
            body.appendChild(tcWrap);
          }));
        } else {
          body.appendChild(makeSection('输入（模型返回的 tool_calls）', function (body) {
            body.appendChild(el('div', 'rt-empty', '本轮无工具调用请求（空转透传上游输出）'));
          }));
        }

        // 逐个执行与结果：逐调用展示执行结果（role=tool 回灌内容），
        // 兼容轨迹重建路径的结构化 toolResults（含成功态）。
        var toolResults = (nr.responseJson && nr.responseJson.toolResults) || [];
        var fedCount = 0;
        for (var fi = 0; fi < inCalls.length; fi++) {
          var fc = normInCall(inCalls[fi]);
          if (findToolResult(fc.id, fc.name)) fedCount++;
        }
        if (inCalls.length || nr.output || toolResults.length) {
          body.appendChild(makeSection('逐个执行与结果', function (body) {
            // 画布引擎路径：按调用 join 结果
            if (inCalls.length) {
              var tcWrap2 = el('div', 'rt-tool-calls');
              inCalls.forEach(function (rawTc, i) {
                var tc = normInCall(rawTc);
                var res = findToolResult(tc.id, tc.name);
                var resText = res && res.content != null ? String(res.content) : '';
                var tcRow = el('div', 'rt-tool-call');
                tcRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
                tcRow.appendChild(el('span', 'rt-tool-name', tc.name));
                var badgeCls = 'pending', badgeTxt = '… 待回灌';
                // 占位结果（normalize.go 系统补齐）：该调用从未执行——分支未路由到工具节点，
                // 文件不会被创建。必须先判，否则会误显示 ✓ 成功。
                var missingStub = res && resText.indexOf('工具结果缺失') >= 0;
                if (res) {
                  if (missingStub) { badgeCls = 'pending'; badgeTxt = '⚠ 未执行'; }
                  else if (toolFailRe.test(resText)) { badgeCls = 'fail'; badgeTxt = '✗ 失败'; }
                  else { badgeCls = 'success'; badgeTxt = '✓ 成功'; }
                }
                tcRow.appendChild(el('span', 'rt-status-badge ' + badgeCls, badgeTxt));
                if (missingStub) {
                  tcRow.appendChild(el('div', 'rt-sub sub2', '该调用未被执行（分支未路由到工具节点），对应文件未创建'));
                }
                // 涉及文件：调用参数 + 结果文本中提取路径，点击经文件弹窗打开（html 可渲染预览）。
                appendTraceFileRow(tcRow, extractFilePaths(tc.args, resText));
                if (res && res.content != null) {
                  var resultDetail = el('div', 'rt-tool-detail');
                  var resultPre = el('pre', 'rt-tool-params');
                  resultPre.textContent = '【role=tool' + (res.tool_call_id || res.toolCallId ? ' · ' + (res.tool_call_id || res.toolCallId) : '') + '】\n' + String(res.content);
                  resultDetail.appendChild(resultPre);
                  tcRow.appendChild(resultDetail);
                  tcRow.style.cursor = 'pointer';
                  tcRow.addEventListener('click', function () { resultDetail.classList.toggle('active'); });
                }
                tcWrap2.appendChild(tcRow);
              });
              body.appendChild(tcWrap2);
            }
            // 执行结果原文（本节点输出透传）
            if (nr.output) {
              body.appendChild(makeSubSection('节点输出原文', function (body) {
                var pre = el('pre', 'rt-node-pre');
                pre.textContent = formatRawText(nr.output);
                body.appendChild(pre);
              }));
            }
            // 轨迹重建路径的结构化结果清单（含成功态）
            if (toolResults.length) {
              var trWrap = el('div', 'rt-tool-results');
              toolResults.forEach(function (tr, i) {
                var trRow = el('div', 'rt-tool-result');
                trRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
                trRow.appendChild(el('span', 'rt-tool-name', tr.name || 'unknown'));
                var statusBadge = el('span', 'rt-status-badge ' + (tr.success ? 'success' : 'fail'));
                statusBadge.textContent = tr.success ? '✓ 成功' : '✗ 失败';
                trRow.appendChild(statusBadge);
                if (tr.result || tr.error) {
                  var resultDetail2 = el('div', 'rt-tool-detail');
                  var resultPre2 = el('pre', 'rt-tool-params');
                  resultPre2.textContent = tr.error ? ('错误：' + tr.error) : (typeof tr.result === 'string' ? tr.result : JSON.stringify(tr.result, null, 2));
                  resultDetail2.appendChild(resultPre2);
                  trRow.appendChild(resultDetail2);
                  trRow.style.cursor = 'pointer';
                  trRow.addEventListener('click', function () { resultDetail2.classList.toggle('active'); });
                }
                trWrap.appendChild(trRow);
              });
              body.appendChild(trWrap);
            }
          }));
        }

        // 结果格式化与历史回灌：工具结果已格式化为 role=tool 消息追加到会话历史，供下一轮模型调用。
        body.appendChild(makeSection('结果格式化与历史回灌', function (body) {
          body.appendChild(makeKV('回灌消息', fedCount + ' / ' + inCalls.length + ' 条 role=tool 消息已追加到会话历史'));
          body.appendChild(el('div', 'rt-sub sub2', '供下一轮模型调用使用'));
        }));

        // 输出流向与终止：有下一轮模型请求 → 回到模型节点；aborted → 护栏停止/用户终止。
        body.appendChild(makeSection('输出流向', function (body) {
          if (nr.status === 'aborted') {
            body.appendChild(makeKV('流向', '循环中止（工具护栏停止 / 用户终止，属正常终止）'));
          } else if (modelReqMsgsByRound[(nr.round || 0) + 1]) {
            body.appendChild(makeKV('流向', '→ 模型节点（第 ' + ((nr.round || 0) + 1) + ' 轮）'));
          } else {
            body.appendChild(makeKV('流向', '→ 模型节点（等待下一轮模型调用）'));
          }
        }));

        // 错误处理：工具不存在 / 参数解析失败 / 执行超时（由 errorMsg 携带）；aborted 属正常终止。
        if (nr.errorMsg) {
          body.appendChild(makeSection(nr.status === 'aborted' ? '终止说明' : '错误处理', function (body) {
            var kind = '工具执行失败';
            if (/未知工具/.test(nr.errorMsg)) kind = '工具不存在（已回错误消息给模型）';
            else if (/参数/.test(nr.errorMsg)) kind = '参数解析失败（已回参数错误给模型）';
            else if (/超时|timeout/i.test(nr.errorMsg)) kind = '执行超时（已回超时错误给模型）';
            else if (nr.status === 'aborted') kind = '护栏停止 / 用户终止（正常终止，非错误）';
            body.appendChild(makeKV('类型', kind));
            var errPre2 = el('pre', 'rt-node-pre');
            errPre2.textContent = String(nr.errorMsg);
            body.appendChild(errPre2);
          }));
        }
      }

      // ==========================================
      //  6. 结束节点（end）
      // ==========================================
      if (nodeType === 'end') {
        // 输入：上游节点输出（按执行顺序取前一个节点实例的产出）。
        var prevNr = (arr && idx > 0) ? arr[idx - 1] : null;
        body.appendChild(makeSection('输入（上游节点输出）', function (body) {
          if (prevNr && prevNr.output) {
            body.appendChild(el('div', 'rt-sub sub2', '来自：' + (prevNr.name || nodeTypeLabel(prevNr.nodeType || prevNr.node_type || ''))));
            var inPre = el('pre', 'rt-node-pre');
            inPre.textContent = formatRawText(prevNr.output);
            body.appendChild(inPre);
          } else {
            body.appendChild(el('div', 'rt-empty', '无上游输出记录'));
          }
        }));

        // 结果汇总：最终输出文本 + 运行轮次统计 + 总 token 用量 + 工具调用次数（同次运行聚合）。
        body.appendChild(makeSection('结果汇总', function (body) {
          if (nr.output) {
            body.appendChild(makeSubSection('最终输出文本', function (body) {
              var outPre = el('pre', 'rt-node-pre');
              outPre.textContent = formatRawText(nr.output);
              body.appendChild(outPre);
            }));
          }
          body.appendChild(makeKV('运行轮次统计', '共 ' + runAgg.maxRound + ' 轮 · ' + runAgg.nodeCount + ' 个节点实例'));
          body.appendChild(makeKV('总 Token 用量', runAgg.totalTokens || 0));
          body.appendChild(makeKV('工具调用次数', runAgg.toolCallCount || 0));
        }));

        // 状态持久化：node_run 行已标记 status=done。
        body.appendChild(makeSection('状态持久化', function (body) {
          body.appendChild(makeKV('node_run', (nr.id || '—')));
          body.appendChild(makeKV('status', nr.status === 'done' ? 'done（将会话标记为结束）' : (nr.status || '—')));
          body.appendChild(makeKV('落库时间', nr.endedAt ? fmtTime(nr.endedAt) : '—'));
        }));

        // 资源释放：会话关闭、临时资源释放（后端 Close 路径）。
        body.appendChild(makeSection('资源释放', function (body) {
          body.appendChild(el('div', 'rt-sub sub2', '会话已关闭，临时资源已释放，最终结果已给用户'));
        }));

        // 触发场景推断：按本次运行此前节点状态区分正常路由结束 / 手动终止或护栏停止后收尾。
        // 三种触发场景：分支路由到 end / 达到最大迭代次数强制结束 / 用户手动终止。
        body.appendChild(makeSection('触发场景', function (body) {
          var sawError = false, sawAbort = false;
          for (var ti = 0; ti < idx; ti++) {
            var pn = arr ? arr[ti] : null;
            if (!pn) continue;
            if (pn.status === 'error') sawError = true;
            if (pn.status === 'aborted' || pn.status === 'stopped') sawAbort = true;
          }
          body.appendChild(makeKV('推断', sawError ? '异常收尾（存在失败节点）'
            : (sawAbort ? '用户手动终止 / 护栏停止后收尾' : '分支路由到 end，正常结束')));
        }));
      }

      // ==========================================
      //  7. E2E 测试节点（e2e）
      // ==========================================
      if (nodeType === 'e2e') {
        var e2eReq = nr.requestJson || {};
        var e2eResp = nr.responseJson || {};

        // ① 待测产物清单（responseJson.artifacts：tools 节点从工具参数别名表收集的真实文件）
        var e2eArts = e2eResp.artifacts || [];
        var e2eIter = e2eResp.iteration || 0;
        var e2eMaxIter = e2eResp.maxIterations || 0;
        body.appendChild(makeSection('待测产物清单', function (body) {
          if (e2eIter && e2eMaxIter) {
            body.appendChild(makeKV('测试迭代', '第 ' + e2eIter + ' / ' + e2eMaxIter + ' 轮'));
          }
          if (typeof e2eResp.specWritten === 'boolean') {
            body.appendChild(makeKV('spec 脚本', (e2eResp.specWritten ? '✓ 已由模型落盘' : '· 模型未落盘 spec')
              + (e2eResp.specPath ? '：' + e2eResp.specPath : '')));
          }
          if (e2eResp.skippedBeforeModel) {
            body.appendChild(makeKV('未发起测试', e2eResp.skipReason || '（未给出原因）'));
          }
          if (!e2eArts.length) {
            body.appendChild(el('div', 'rt-empty', '本轮无待测产物：上游 tools 节点没有执行过写文件类工具（write_file / create_files / search_replace / browser_*），E2E 无对象可测。'));
            return;
          }
          body.appendChild(el('div', 'rt-sub sub2', '产物文件（' + e2eArts.length + ' 个，相对工作区或绝对路径）'));
          var artWrap = el('div', 'rt-cfg');
          e2eArts.forEach(function (p, i) {
            artWrap.appendChild(makeKV('#' + (i + 1), String(p)));
          });
          body.appendChild(artWrap);
        }));

        // ② 评估输入（上游输出）+ ③ 模型请求 / 响应（主会话，ask 阶段仅一次调用）
        //    按**小节内真会渲染的东西**判空，不能按「responseJson 非空」判：
        //    早退闸门也写了 responseJson（skippedBeforeModel / skipReason / artifacts），
        //    用非空当条件会挂出一个标题声称「问过模型」、内容却全空的小节。
        var e2eReqMsgs = (e2eReq.messages && e2eReq.messages.length) ? e2eReq.messages : [];
        if (e2eReqMsgs.length || e2eResp.content) {
          body.appendChild(makeSection('模型请求 / 响应（主会话，ask 阶段）', function (body) {
            if (e2eReqMsgs.length) {
              body.appendChild(makeSubSection('提交给 LLM 的请求（' + e2eReqMsgs.length + ' 条，含上游产出 + E2E 提示）', function (body) {
                var reqMsgWrap = el('div', 'rt-msgs');
                e2eReqMsgs.forEach(function (m, mi) {
                  var row = el('div', 'rt-msg');
                  row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
                  row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
                  // 同 rtMsgContentEl：数组型 content（多模态块）要出原文+缩略图，不能 String()。
                  var c = rtMsgContentEl(m);
                  row.appendChild(c);
                  reqMsgWrap.appendChild(row);
                });
                body.appendChild(reqMsgWrap);
              }));
            }
            if (e2eResp.content) {
              body.appendChild(makeSubSection('LLM 返回结果', function (body) {
                var rc = el('div', 'rt-returned');
                rc.textContent = e2eResp.content;
                body.appendChild(rc);
              }));
            }
          }));
        }

        // ④ 判定结果（三态：pass / score / skipped）
        if (nr.judge && Object.keys(nr.judge).length) {
          body.appendChild(makeSection('判定结果（三态）', function (body) {
            body.appendChild(makeSubSection('最终判定结果', function (body) {
              body.appendChild(renderJudgeDetail(nr.judge));
            }));
          }));
        }

        // ⑤ 测试摘要（NodeRun.Output = e2eResultSummary 写入）
        if (nr.output) {
          body.appendChild(makeSection('测试摘要', function (body) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = formatRawText(nr.output);
            body.appendChild(pre);
          }));
        }

        // ⑥ 交棒给画布的调用：本节点不执行工具，ask 阶段模型产出的 tool_calls 由「测试收敛」branch
        //    的 toolcalls:any 边交给 [执行工具] 节点落盘（spec 就写在那里）。
        //    artifactCalls 由后端用「工具层路径参数别名表」解析（前端不再猜 file_path / path 哪个对）。
        var e2eCalls = e2eResp.artifactCalls || [];
        if (!e2eCalls.length) {
          var legacy = e2eResp.toolCalls || [];
          e2eCalls = legacy.map(function (tc) {
            var fn = (tc && tc.function) || {};
            return { name: fn.name || (tc && tc.name) || 'unknown', paths: [] };
          });
        }
        if (e2eCalls.length) {
          body.appendChild(makeSection('交给 [执行工具] 节点的调用（' + e2eCalls.length + ' 次）', function (body) {
            var tcWrap = el('div', 'rt-tool-calls');
            e2eCalls.forEach(function (tc, i) {
              var t = tc || {};
              var row = el('div', 'rt-tool-call');
              row.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              row.appendChild(el('span', 'rt-tool-name', t.name || 'unknown'));
              var ps = t.paths || [];
              if (ps.length) {
                var pEl = el('span', 'rt-tool-args');
                pEl.textContent = '→ ' + ps.join('、');
                row.appendChild(pEl);
              }
              tcWrap.appendChild(row);
            });
            body.appendChild(tcWrap);
          }));
        }
      }

      // ==========================================
      //  8. 规划 / 观察摘要 / 代码执行（plan / summarize / repl）
      //     三者的结构化状态都落在 NodeRun.responseJson（见 loop/nodes 对应执行器）。
      // ==========================================
      function rtPre(text) {
        var pre = el('pre', 'rt-node-pre');
        pre.textContent = text == null ? '' : String(text);
        return pre;
      }
      // 独立 eval 会话（plan / summarize）提交给 LLM 的最后一条消息即完整 prompt。
      function rtEvalPromptSec(nr, title) {
        var msgs = (nr.requestJson && nr.requestJson.messages) || [];
        if (!msgs.length) return null;
        var last = msgs[msgs.length - 1];
        return makeSection(title, function (body) {
          body.appendChild(rtPre(last && last.content != null ? String(last.content) : ''));
        });
      }
      if (nodeType === 'plan') {
        var pState = nr.responseJson || {};
        var pSteps = pState.steps || [];
        body.appendChild(makeSection('步骤队列与进度（引擎侧事实，不靠模型自己数）', function (body) {
          body.appendChild(makeKV('进度', '第 ' + ((pState.cursor || 0) + 1) + ' / ' + pSteps.length + ' 步' +
            (pState.replans ? ' · 已重规划 ' + pState.replans + ' 次' : '')));
          if (!pSteps.length) {
            body.appendChild(el('div', 'rt-empty', '本次未产出步骤清单（取队列模式或规划失败）'));
            return;
          }
          pSteps.forEach(function (s, i) {
            if (!s) return;
            body.appendChild(makeKV((s.done ? '✓ ' : '· ') + '第' + (i + 1) + '步',
              (s.title || '') + (s.result ? ' → ' + String(s.result).replace(/\s+/g, ' ').slice(0, 200) : '')));
          });
        }));
        if (pState.raw) {
          body.appendChild(makeSection('规划模型原始输出', function (body) {
            body.appendChild(rtPre(pState.raw));
          }));
          var pPrompt = rtEvalPromptSec(nr, '提交给 LLM 的规划 prompt（独立 eval 会话）');
          if (pPrompt) body.appendChild(pPrompt);
        }
      }
      if (nodeType === 'summarize') {
        var sState = nr.responseJson || {};
        if (Object.keys(sState).length) {
          body.appendChild(makeSection('压缩情况（长产出 → 短结论）', function (body) {
            body.appendChild(makeKV('模式', sState.mode === 'rolling' ? '滚动摘要（并入本轮既有摘要）' : '单次压缩'));
            body.appendChild(makeKV('字符数', (sState.fromChars || 0) + ' → ' + (sState.toChars || 0)));
          }));
        } else {
          body.appendChild(makeSection('压缩情况（长产出 → 短结论）', function (body) {
            body.appendChild(el('div', 'rt-empty', '上游产出不长，本节点零成本透传（未调用模型）'));
          }));
        }
        if (nr.output) {
          body.appendChild(makeSection('流出数据（摘要 / 透传文本）', function (body) {
            body.appendChild(rtPre(nr.output));
          }));
        }
        if (sState.raw) {
          var sPrompt = rtEvalPromptSec(nr, '提交给 LLM 的压缩 prompt（独立 eval 会话）');
          if (sPrompt) body.appendChild(sPrompt);
        }
      }
      if (nodeType === 'repl') {
        var rState = nr.responseJson || {};
        if (Object.keys(rState).length) {
          body.appendChild(makeSection('内核执行', function (body) {
            body.appendChild(makeKV('内核', (rState.kernel || 'node') + (rState.restarted ? '（本轮重启，命名空间已丢失）' : '（常驻，跨轮共享变量）')));
            body.appendChild(makeKV('结果', rState.ok ? '成功' : '失败'));
            if (rState.durationMs != null) body.appendChild(makeKV('耗时', rState.durationMs + ' ms'));
          }));
          if (rState.code) {
            body.appendChild(makeSection('提交的代码', function (body) { body.appendChild(rtPre(rState.code)); }));
          }
          if (rState.logs) {
            body.appendChild(makeSection('stdout / 日志', function (body) { body.appendChild(rtPre(rState.logs)); }));
          }
          if (rState.value) {
            body.appendChild(makeSection('返回值', function (body) { body.appendChild(rtPre(rState.value)); }));
          }
          if (rState.error) {
            body.appendChild(makeSection('异常栈（回喂模型用于修复）', function (body) { body.appendChild(rtPre(rState.error)); }));
          }
        }
        if (nr.judge && Object.keys(nr.judge).length) {
          body.appendChild(makeSection('判定结果（供分支按失败次数回环）', function (body) {
            body.appendChild(renderJudgeDetail(nr.judge));
          }));
        }
        if (nr.output) {
          body.appendChild(makeSection('流出数据（观察文本）', function (body) {
            body.appendChild(rtPre(nr.output));
          }));
        }
      }

      // ==========================================
      //  9. 上下文占用——八类调 LLM 节点各有一份**本节点这一次执行**的压缩读数。
      //     出处：node_run.response_json.compaction（nodes/compress_config.go 的 nodeCompactionTrace）。
      //     三格是真读数：压缩模式 / 本轮压历史 / 本轮压流程数据。
      //     刻意不列「本轮压提交前」与「分类明细」：那两格的唯一出处是 messages_compactions 那一行
      //     （会话级 upsert，只留最近一次提交），一次节点执行没有它的落点——写在这里就是拿整条会话的账
      //     冒充这一轮。要看那两格去芯片行右端那枚进度条的悬停窗体（同一份 /context-usage 回包）。
      //     「不适用」和「没有读数」分两格说：judge/plan/model-constraint 那六类在一次性评估会话上调那一次模型，
      //     那份会话没有累积消息——不是「这轮没压」，是这一处压根不存在历史这条通道。
      // ==========================================
      if (AL_COMPACT_ENTRY_TYPES.indexOf(nodeType) >= 0) {
        var cTrace = (nr.responseJson || {}).compaction || null;
        body.appendChild(makeSection('上下文占用（本节点这一次执行）', function (cb) {
          if (!cTrace) {
            cb.appendChild(el('div', 'rt-empty', '这一次执行没有压缩读数：该记录早于「压缩入口并入调 LLM 节点」，或节点在走到压缩之前就失败'));
            return;
          }
          cb.appendChild(makeKV('压缩模式', compactModeText(cTrace.mode)));
          cb.appendChild(makeKV('本轮压历史', compactHistoryText(nodeType, cTrace)));
          cb.appendChild(makeKV('本轮压流程数据', compactInputText(cTrace)));
          cb.appendChild(makeKV('本次生效参数', compactEffectiveText(cTrace)));
        }));
      }

      // ==========================================
      //  9b. 老数据：v10 迁移之前的独立 compact 节点。画布上已经摘掉，新数据不再产生这种 node_run，
      //      但迁移之前的老会话记录还在库里，得照样读成中文。
      //      外层那四个键（report / input / ignoredKeys / overrides）是当时节点 marshal 的形状，
      //      后端如今已无生产者，所以改键名不会有任何新数据来告诉你读空了——只能靠这条注释钉住。
      //      ignoredKeys 必须显式显示——那是「面板上填了、后端不认」的假旋钮，不写出来没人会发现。
      //      input 那份不能省：它回答的是「流向下游的那段文本到底被压了没有」，与历史那侧是两个结论。
      // ==========================================
      if (nodeType === 'compact') {
        var cState = nr.responseJson || {};
        var cRep = cState.report || {};
        var cInp = cState.input || null;
        body.appendChild(makeSection('上下文压缩（两份数据：会话历史 + 上游那份产出）', function (cb) {
          if (!cState.report) {
            cb.appendChild(el('div', 'rt-empty', '未取得压缩结果（会话不支持压缩，或节点在执行前失败）'));
            return;
          }
          cb.appendChild(makeKV('方式', compactModeText(cRep.mode)));
          cb.appendChild(makeKV('会话历史', cRep.acted ? '已压缩（' + compactReasonText(cRep.reason) + '）'
            : cRep.mode === 'detect'
              ? (cRep.wouldAct ? '判据成立，此处可压缩（detect 不动手）' : '未达压缩条件（' + compactBlockedText(cRep.blocked) + '）')
              : '未压缩（' + compactBlockedText(cRep.blocked) + '）'));
          cb.appendChild(makeKV('历史估算 token', (cRep.estBefore || 0) + (cRep.acted ? ' → ' + (cRep.estAfter || 0) : '') +
            '（预算 ' + (cRep.budget || 0) + '，触发线 ' + (cRep.threshold || 0) + '）'));
          cb.appendChild(makeKV('消息条数', (cRep.messagesBefore || 0) + ' → ' + (cRep.messagesAfter || 0) +
            '（摘要模型调用 ' + (cRep.summaryCallCount || 0) + ' 次）'));
          if ((cRep.dropped || 0) + (cRep.compacted || 0) + (cRep.shrunk || 0) > 0) {
            cb.appendChild(makeKV('明细', '丢弃 ' + (cRep.dropped || 0) + ' 条 · 摘要 ' + (cRep.compacted || 0) +
              ' 条 · 折叠工具结果 ' + (cRep.shrunk || 0) + ' 条'));
          }
          // 内容通道那一份：同一阈值下的另一个结论（可能一个压了、另一个没到线）。
          if (!cInp) {
            cb.appendChild(makeKV('上游那份产出', '内容通道为空，本节点没有可压的文本'));
          } else {
            cb.appendChild(makeKV('上游那份产出', cInp.acted ? '已压缩，流往下游的就是压缩后的文本（' + compactReasonText(cInp.reason) + '）'
              : cInp.mode === 'detect'
                ? (cInp.wouldAct ? '判据成立，此处可压缩（detect 不动手，原文继续往下传）' : '未达压缩条件（' + compactBlockedText(cInp.blocked) + '），原文继续往下传')
                : '未压缩（' + compactBlockedText(cInp.blocked) + '），原文继续往下传'));
            cb.appendChild(makeKV('产出估算 token', (cInp.estBefore || 0) + (cInp.acted ? ' → ' + (cInp.estAfter || 0) : '') +
              '（同一触发线 ' + (cInp.threshold || 0) + '，' + (cInp.charsBefore || 0) + ' 字' +
              (cInp.acted ? ' → ' + (cInp.charsAfter || 0) + ' 字' : '') + '）'));
          }
          if (cState.ignoredKeys && cState.ignoredKeys.length) {
            cb.appendChild(el('div', 'rt-err', '未识别的参数（本次未生效）：' + cState.ignoredKeys.join('、')));
          }
          var cEff = cRep.effective || {}, cOv = cState.overrides || {};
          var cEffKeys = Object.keys(cEff);
          if (cEffKeys.length) {
            cb.appendChild(makeKV('本次生效值', cEffKeys.map(function (k) {
              return k + '=' + cEff[k] + (cOv[k] != null ? '（节点覆写）' : '（继承全局）');
            }).join('　')));
          }
        }));
        // 压过时节点输出**就是**那份压缩文本（未压时输出只是上面那行水位说明，不重复贴一遍）。
        if (cInp && cInp.acted && nr.output) {
          body.appendChild(makeSection('流出数据（压缩后的那份文本，不再是原文）', function (body) {
            body.appendChild(rtPre(nr.output));
          }));
        }
      }

      // ==========================================
      //  通用：报错信息（有错才显示）
      // ==========================================
      if (nr.errorMsg) {
        body.appendChild(makeSection('报错信息', function (body) {
          var errBox = el('div', 'rt-error-box');
          errBox.textContent = nr.errorMsg;
          body.appendChild(errBox);
        }));
      }

      // 组装节点
      nodeWrap.appendChild(head);
      nodeWrap.appendChild(body);
      treeRoot.appendChild(nodeWrap);

      // 绑定一级折叠
      head.addEventListener('click', function () {
        body.style.display = body.style.display === 'none' ? '' : 'none';
        arrow.textContent = body.style.display === 'none' ? '▶' : '▼';
      });
    });

    panel.appendChild(treeRoot);
    // 手动刷新：恢复收集到的折叠态（无记录时保持默认首节点展开）。
    if (rtOpen) restoreRtOpenState(rtOpen);
  }

  // 从调用参数与结果文本中提取文件路径（可点击打开）：
  // 参数常见字段 path/file_path/target_file/paths，结果文本匹配「已创建/已覆盖写入/已修改」与绝对路径。
  // 工具节点执行行与模型节点调用请求行共用（后者 resultText 传空，只从参数提取）。
  function extractFilePaths(argsVal, resultText) {
    var out = [];
    var push = function (p) {
      p = String(p == null ? '' : p).trim().replace(/[\s）】」’”'"，。、；：!?.]+$/, '');
      if (!p || out.indexOf(p) >= 0) return;
      out.push(p);
    };
    var grabArgs = function (o) {
      if (!o || typeof o !== 'object') return;
      ['path', 'file_path', 'target_file', 'file', 'filename'].forEach(function (k) {
        if (typeof o[k] === 'string') push(o[k]);
      });
      ['paths', 'files', 'dirs', 'targets'].forEach(function (k) {
        if (Array.isArray(o[k])) o[k].forEach(function (v) { if (typeof v === 'string') push(v); });
      });
    };
    if (typeof argsVal === 'string') {
      try { grabArgs(JSON.parse(argsVal)); } catch (e) { /* 非 JSON 参数不解析 */ }
    } else grabArgs(argsVal);
    var s = String(resultText || ''), m;
    var re1 = /(?:已创建|已覆盖写入|已修改)\s*([^，。\n]+)/g;
    while ((m = re1.exec(s))) push(m[1]);
    var re2 = /[A-Za-z]:\\[^\s"'<>|]+/g;
    while ((m = re2.exec(s))) push(m[0]);
    return out;
  }

  // 工具调用行下的文件行：线性文件图标 + 可点击路径（经 openFile 文件弹窗打开，可渲染预览 html）。
  function appendTraceFileRow(tcRow, filePaths) {
    if (!filePaths.length) return;
    var filesRow = el('div', 'rt-tool-files');
    var filesLabel = el('span', 'rt-sub sub2', '');
    filesLabel.innerHTML = ICO_FILE_SVG + ' 文件：';
    filesRow.appendChild(filesLabel);
    filePaths.forEach(function (fp) {
      var link = el('span', 'rt-file-link', fp.length > 60 ? '…' + fp.slice(-60) : fp);
      link.title = '点击打开：' + fp;
      (function (path) {
        link.addEventListener('click', function (e) {
          e.stopPropagation();
          openFile(path);
        });
      })(fp);
      filesRow.appendChild(link);
    });
    tcRow.appendChild(filesRow);
  }

