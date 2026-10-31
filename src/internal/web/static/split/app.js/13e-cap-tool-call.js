// ============================================================ 能力自检 · 第四页签「工具调用」
//
// 这一页判的是**协议现场**，不是某枚工具本身：真发一轮带 tools 的模型请求，把出站声明的
// 串行标志、模型回的 finish_reason、它交出的 tool_calls、本仓逐枚执行的结果，以及
// 「自报调工具却没给可执行调用」那条提醒到底会不会触发，一次性摊在页面上。
// 左边三个页签判「这枚工具跑不跑得动」（/api/tools/execute，模型不参与），分工不可混。
//
// 三条形状约束（改之前先看自己会撞哪一条）：
// ① 判据只有一处：后端 ToolCallProbeHandler（/api/tools/call-protocol）按主循环的顺序
//    （先摘残缺调用、再判自报）算好 nudged/announced 交下来，本分片只读回包、不另算一遍。
//    两处各算一遍的结局是页面报「会提醒」而主循环没做（或反过来），且没人查得出信谁。
// ② 每次点「发起一轮」都是一次真实推理：会花 token、可能等很久。这句写在卡片描述与状态字里，
//    不藏成一枚看起来免费的按钮。
// ③ 勾选集刻意跨页签保留（换页签、关窗再开都不清）：用户勾完发现要去看一眼工具描述再回来，
//    把勾选清空只会让他从头再点一遍。工具名全仓唯一，所以用扁平表存。

  // capToolCallPicked 勾选集：工具名 → true。
  var capToolCallPicked = {};
  // capToolCallModelsLoaded 模型清单只拉一次；失败时放回 false，下次进页签再试。
  var capToolCallModelsLoaded = false;
  // CAP_TOOL_CALL_PROMPT 首次进入时预填的提示词。刻意挑一句「必然要动手」的：
  // 纯问答类提示词模型多半不调工具，那样这一页永远只显示「没给调用」，验不到东西。
  var CAP_TOOL_CALL_PROMPT = '请调用工具看看当前工作区里有哪些文件和目录，然后用一句话告诉我一共有几项。';

  /** enterCapToolCallTab 切进第四页签时调（13 的 switchCapabilityTab 里那一支）：
   *  首次填提示词、拉模型清单、把「已勾选 N 枚」刷新到当前值。 */
  function enterCapToolCallTab() {
    var ta = $('#ctCallPrompt');
    if (ta && !ta.value) ta.value = CAP_TOOL_CALL_PROMPT;
    loadCapToolCallModels();
    syncCapToolCallPicks();
  }

  /** loadCapToolCallModels 用值表（GET /api/ai/config/models）填下拉。
   *  第一项是「全局默认模型」（value 为空）：后端收到空 modelId 就走 GetGlobalDefault。 */
  function loadCapToolCallModels() {
    var sel = $('#ctCallModel');
    if (!sel || capToolCallModelsLoaded) return;
    capToolCallModelsLoaded = true;
    setText('#ctCallNote', '正在读取模型配置…');
    api('GET', '/api/ai/config/models').then(function (list) {
      sel.innerHTML = '';
      var def = document.createElement('option');
      def.value = '';
      def.textContent = '全局默认模型';
      sel.appendChild(def);
      (list || []).forEach(function (m) {
        if (!m || !m.id) return;
        var o = document.createElement('option');
        o.value = m.id;
        o.textContent = (m.name || m.model || m.id) + '（' + (m.provider || '') + ' / ' + (m.model || '') + '）';
        sel.appendChild(o);
      });
      setText('#ctCallNote', (list || []).length ? '' : '值表里还没有模型配置，先用全局默认');
    }).catch(function (e) {
      capToolCallModelsLoaded = false;
      setText('#ctCallNote', '模型清单读取失败：' + ((e && e.message) ? e.message : '请求错误'));
    });
  }

  /** toggleCapToolCallPick 勾选/取消一枚工具（左列点一下）。只改那一行与页脚计数，不重画列表：
   *  重画会把用户刚展开的分组收回去，点几下就找不着自己勾的那一行了。 */
  function toggleCapToolCallPick(name) {
    if (!name) return;
    if (capToolCallPicked[name]) delete capToolCallPicked[name];
    else capToolCallPicked[name] = true;
    var list = $('#ctList');
    if (list) list.querySelectorAll('.ct-list-item').forEach(function (n) {
      if (n.getAttribute('data-name') !== name) return;
      n.classList.toggle('ct-li-picked', capToolCallPicked[name] === true);
    });
    syncCapToolCallPicks();
  }

  /** capToolCallPickedNames 勾选的工具名，按注册表（列表）顺序给出。
   *  用 capTools 的顺序而不是 Object.keys：出站 tools 的顺序就是列表里的顺序，看得见才对得上；
   *  顺带把已经从注册表里消失的旧名字筛掉。 */
  function capToolCallPickedNames() {
    var out = [];
    capTools.forEach(function (t) { if (t && t.name && capToolCallPicked[t.name]) out.push(t.name); });
    return out;
  }

  /** syncCapToolCallPicks 页脚那行「已勾选 N 枚工具」。 */
  function syncCapToolCallPicks() {
    setText('#ctCallPicks', '已勾选 ' + capToolCallPickedNames().length + ' 枚工具');
  }

  /** setCapToolCallRunning 推理中的按钮态（与 13 的 setCapRunning 同形，只是换一组 id）。 */
  function setCapToolCallRunning(running) {
    var btn = $('#ctCallRun');
    var spin = $('#ctCallSpinner');
    var txt = btn ? btn.querySelector('.ct-btn-text') : null;
    if (btn) btn.disabled = !!running;
    if (spin) spin.hidden = !running;
    if (txt) txt.textContent = running ? '推理中' : '发起一轮';
  }

  /** setCapToolCallStatus 状态字的两色（ok / err / 其余灰）。 */
  function setCapToolCallStatus(kind) {
    var s = $('#ctCallStatus');
    if (!s) return;
    s.classList.remove('ok', 'err');
    if (kind === 'ok') s.classList.add('ok');
    else if (kind === 'err') s.classList.add('err');
  }

  /** runCapToolCall 发一轮真请求。三处前置校验都在本地拦下（勾选空 / 提示词空），
   *  不浪费一次推理；其余一切（模型没配好、调不通）都由后端回 ok=false + error 原样展示。 */
  function runCapToolCall() {
    var names = capToolCallPickedNames();
    if (!names.length) {
      setText('#ctCallStatus', '先在左侧勾选至少一枚工具');
      setCapToolCallStatus('err');
      return;
    }
    var ta = $('#ctCallPrompt');
    var prompt = ta ? String(ta.value || '').trim() : '';
    if (!prompt) {
      setText('#ctCallStatus', '提示词不能为空');
      setCapToolCallStatus('err');
      return;
    }
    var sel = $('#ctCallModel');
    // 工作目录与其余页签同源：从 worker 弹窗进来就带 workerId，否则全局工作区（后端解析）。
    var workerModal = document.getElementById('modalWorker');
    var workerId = workerModal ? (workerModal.getAttribute('data-id') || '') : '';
    setCapToolCallRunning(true);
    setText('#ctCallStatus', '推理中…（真实调用，可能要一会儿）');
    setCapToolCallStatus('running');
    var box = $('#ctCallResult'); if (box) box.hidden = true;
    api('POST', '/api/tools/call-protocol', {
      modelId: sel ? sel.value : '',
      toolNames: names,
      prompt: prompt,
      workerId: workerId
    }).then(function (d) {
      setCapToolCallRunning(false);
      showCapToolCallResult(d || {});
    }).catch(function (e) {
      setCapToolCallRunning(false);
      setText('#ctCallStatus', '请求失败');
      setCapToolCallStatus('err');
      showCapToolCallResult({ ok: false, error: (e && e.message) ? e.message : '请求失败' });
    });
  }

  /** capToolCallVerdict 一句话结论（第一行）。分支只看回包里已经算好的读数：
   *  有调用就数执行结果，没调用才轮到「提醒」那两条。 */
  function capToolCallVerdict(d) {
    var calls = Array.isArray(d.toolCalls) ? d.toolCalls : [];
    var execs = Array.isArray(d.executed) ? d.executed : [];
    var bad = 0;
    execs.forEach(function (r) { if (!r || !r.ok) bad++; });
    if (calls.length) {
      return '模型给了 ' + calls.length + ' 枚调用，本仓按顺序执行 ' + execs.length + ' 枚' +
        (bad ? '，其中 ' + bad + ' 枚失败' : '，全部成功');
    }
    if (d.nudged) return '模型自报调工具却一枚可执行调用都没交 —— 主循环会补一条提醒（每轮上限 2 次）';
    if (d.droppedCorrupt) return '模型给的 ' + d.droppedCorrupt + ' 枚调用参数都残缺（撞 max_tokens），按主循环口径丢弃，且不补提醒';
    return '模型没给任何调用（finish_reason=' + (d.finishReason || '空') + '）';
  }

  /** capToolCallNudgeText 那条提醒的判定结果。四态与主循环一一对应：
   *  nudged ⇒ 补；announced 且摘过残缺调用 ⇒ 不补（dropped==0 那道闸）；
   *  已给出可执行调用 ⇒ 本来就不是「自报空口」（announced 的定义就要求没有调用）；
   *  其余 ⇒ finish_reason 不是 tool_calls。 */
  function capToolCallNudgeText(d) {
    if (d.nudged) return '会触发（模型自报 tool_calls，摘完残缺调用后仍一枚不剩）';
    if (d.announced && d.droppedCorrupt) return '不触发（自报了，但残留的调用参数残缺被丢弃，dropped==0 那道闸不过）';
    if (Array.isArray(d.toolCalls) && d.toolCalls.length) {
      return '不触发（模型已经给出可执行调用，不存在「自报空口」）';
    }
    return '不触发（finish_reason=' + (d.finishReason || '空') + '，模型没声明 tool_calls）';
  }

  /** capToolCallMeta 结果卡片底部那行读数（模型 / 工具数 / 串行声明 / 耗时）。
   *  每一项都「有才写」：连不上模型时回包里没有 declaredSerial，写成「未带（异常）」是假读数。 */
  function capToolCallMeta(d) {
    var bits = [];
    if (d.model) bits.push('模型 ' + (d.provider ? d.provider + '/' : '') + d.model);
    if (d.toolCount != null) bits.push('工具 ' + d.toolCount + ' 枚');
    if (typeof d.declaredSerial === 'boolean') {
      bits.push('串行声明 ' + (d.declaredSerial ? 'parallel_tool_calls=false' : '未带（异常）'));
    }
    if (d.latencyMs != null) bits.push('耗时 ' + d.latencyMs + ' ms');
    return bits.join(' · ');
  }

  /** showCapToolCallResult 把回包摊成纯文本台账（复制出来即可贴给模型或贴进 defect 单）。 */
  function showCapToolCallResult(d) {
    var box = $('#ctCallResult');
    if (!box) return;
    var ran = d.ok === true;
    box.hidden = false;
    box.classList.toggle('ok', ran);
    box.classList.toggle('err', !ran);
    var label = $('#ctCallResultLabel');
    if (label) label.textContent = ran ? '调用现场' : '没跑通';
    setText('#ctCallStatus', ran ? '已跑完' : '没跑通');
    setCapToolCallStatus(ran ? 'ok' : 'err');

    var lines = [];
    if (!ran) {
      // 模型没配好 / 调不通：后端把原因原样放在 error 里，这一页要显示的就是那句话。
      lines.push('结论：这一轮没跑通，原因原样贴在下面');
      lines.push(String(d.error || '（后端没给原因）'));
    } else {
      var calls = Array.isArray(d.toolCalls) ? d.toolCalls : [];
      var execs = Array.isArray(d.executed) ? d.executed : [];
      lines.push('结论：' + capToolCallVerdict(d));
      lines.push('finish_reason：' + (d.finishReason || '（空）'));
      lines.push('并行声明：' + (d.declaredSerial
        ? '已声明 parallel_tool_calls=false（出站体确实带着）'
        : '未声明 ← 出站体没带这一位，逐条串行执行的承诺落不了地'));
      lines.push('「声明了 tool_calls 却没给可执行调用」提醒：' + capToolCallNudgeText(d));
      if (d.droppedCorrupt) lines.push('参数残缺被丢弃：' + d.droppedCorrupt + ' 枚');

      lines.push('');
      lines.push('【模型给的 tool_calls】' + calls.length + ' 枚');
      if (!calls.length) lines.push('（一枚都没给）');
      calls.forEach(function (tc, i) {
        var fn = (tc && tc.function) || {};
        lines.push((i + 1) + '. ' + (fn.name || '（无名）'));
        lines.push('   参数 ' + String(fn.arguments == null ? '' : fn.arguments));
      });

      lines.push('');
      lines.push('【本仓执行结果】' + execs.length + ' 枚');
      if (!execs.length) lines.push('（没有可执行的调用）');
      execs.forEach(function (r, i) {
        lines.push((i + 1) + '. ' + (r.name || '') + (r.ok ? ' ✓' : ' ✗') + '  ' + (r.durationMs || 0) + ' ms');
        // 输出只留前 600 字：这一页判「跑成没跑成」，不是结果浏览器；要看全文去工具页签。
        var out = String(r.output == null ? '' : r.output);
        if (out.length > 600) out = out.slice(0, 600) + '\n…（截断，共 ' + out.length + ' 字）';
        if (out) lines.push('   ' + out.split('\n').join('\n   '));
      });

      if (d.content) { lines.push(''); lines.push('【模型文本】'); lines.push(String(d.content)); }
      if (d.reasoning) { lines.push(''); lines.push('【模型思考】'); lines.push(String(d.reasoning)); }
      var u = d.usage || {};
      if (u.promptTokens || u.completionTokens || u.totalTokens) {
        lines.push('');
        lines.push('【用量】prompt ' + (u.promptTokens || 0) + ' / completion ' + (u.completionTokens || 0) +
          ' / total ' + (u.totalTokens || 0));
      }
    }
    setText('#ctCallBody', lines.join('\n'));
    setText('#ctCallMeta', capToolCallMeta(d));
  }

  /** copyCapToolCallResult 复制那份台账（与其它结果卡同一套剪贴板兜底）。 */
  function copyCapToolCallResult() {
    var body = $('#ctCallBody');
    if (!body) return;
    var text = body.textContent || '';
    if (!text) return;
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        var btn = $('#ctCallCopy');
        if (btn) { btn.textContent = '已复制'; btn.classList.add('copied'); setTimeout(function () { btn.textContent = '复制'; btn.classList.remove('copied'); }, 1500); }
        toast('已复制到剪贴板', 'ok');
      }).catch(function () { fallbackCopy(text); });
    } else {
      fallbackCopy(text);
    }
  }
