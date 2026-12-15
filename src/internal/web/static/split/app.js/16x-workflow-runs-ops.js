  // 运行记录页的「操作」一面（app.js/16x-workflow-runs-ops.js）：
  //   · 每行删一条记录 / 整格清空（16f 的 wfLoadRuns 与 12-bind 的 #wfClearRuns 调进来）；
  //   · 绑定员工此刻的运行状态 + 运行中给一枚「终止执行」。
  // 单独成片而不是塞进 16f：16f 已经 935 行，再挤就撞 1000 行围栏。
  //
  // 2026-11-07 语义收敛：状态与终止都改读**执行台账**（/workflows/:id/runs 的
  // phase + loopRunId），不再扫 /workers/:wid/agentloop/runs 的 running。
  // 后者是「这个员工所有在飞 run」，没有 workflow_id 维度，终止会误伤同员工别的工作流；
  // 而且旧版在派发返回那几毫秒就把台账写成终态 ok，状态条与真实执行完全脱钩。
  // 线性调用流水线（pipe-*）沿用同一份台账，但跑在独立执行器上、不在 agentloop 取消索引里，
  // 故状态条只读不终止（见 wfRenderRunState）。

  var _wfRunningRunIds = [];
  var _wfRunStateTimer = null;

  /** 从全局员工名册里查绑定员工的显示名。查不到也不把内部 id 摊到屏上
   *  （上一轮的裁定是「运行记录里该显示员工名称」）。 */
  function wfRunsWorkerName(wid) {
    var list = (window.S && Array.isArray(window.S.workers)) ? window.S.workers : [];
    for (var i = 0; i < list.length; i++) {
      var w = list[i];
      if (w && String(w.id || '') === wid && String(w.name || '').trim()) {
        return String(w.name);
      }
    }
    return '已绑定员工（名称未加载）';
  }

  /** 按台账现画状态条：dispatched 行就是这一条工作流真正在飞的轮次。 */
  function wfRenderRunState(runs) {
    var box = document.getElementById('wfRunWorkerState');
    if (!box) return;
    if (_wfRunStateTimer) { clearTimeout(_wfRunStateTimer); _wfRunStateTimer = null; }
    var wid = (wfEdit && wfEdit.workerId) || '';
    var inflight = (runs || []).filter(function (r) { return r && r.phase === 'dispatched'; });
    // 线性流水线的 loopRunId 是合成的 pipe-*，不在 agentloop_runs 里：给它发 cancel 是空操作。
    // 状态条照旧报「运行中」，但终止按钮不亮，并点名这一族按序执行、不支持中途掐断。
    _wfRunningRunIds = inflight.map(function (r) { return String(r.loopRunId || ''); })
      .filter(function (x) { return !!x && x.indexOf('pipe-') !== 0; });
    var pipeRuns = inflight.filter(function (r) {
      return String(r.loopRunId || '').indexOf('pipe-') === 0;
    });
    var badge = inflight.length
      ? '<span class="wf-run-worker-busy">运行中 · ' + inflight.length + ' 条在飞</span>'
      : '<span class="wf-run-worker-idle">空闲</span>';
    if (pipeRuns.length) {
      badge += '<span class="wf-run-worker-idle">流水线按序执行，不支持中途终止</span>';
    }
    var stop = _wfRunningRunIds.length
      ? '<button class="btn tiny ghost" type="button" id="wfStopRuns">终止执行</button>'
      : '';
    var who = wid
      ? '<span class="wf-run-worker-name">' + esc(wfRunsWorkerName(wid)) + '</span>'
      : '<span class="wf-run-worker-idle">这条工作流还没绑定员工</span>';
    box.innerHTML = who + badge + stop;
    var btn = document.getElementById('wfStopRuns');
    if (btn) btn.addEventListener('click', wfStopRuns);
    // ⚠ 不挑页签：wfRunNow 刻意停在画布页签（16f），只在「运行记录」页签亮着时才刷新的
    // 旧写法会让状态条永远停在「运行中 · N 条在飞」、终止按钮一直悬着——用户读成这一轮
    // 卡死了，实际台账早已收成终态。面板关掉才不续约，避免后台空转。
    if (inflight.length) {
      _wfRunStateTimer = setTimeout(function () {
        var modal = document.getElementById('modalWorkflow');
        if (!modal || modal.hidden) return;
        wfLoadWorkerRunState();
      }, 2000);
    }
  }

  /** 状态条的刷新入口：重拉台账（表格与状态条共用同一份回包，不会两处口径打架）。 */
  function wfLoadWorkerRunState() {
    if (wfEdit && wfEdit.id) wfLoadRuns(wfEdit.id);
    else wfRenderRunState([]);
  }

  /** 终止这条工作流当前在飞的轮次。
   *  用既有的 POST .../agentloop/runs/:rid/cancel 逐个发信号，不碰 tasks 表、不删记录；
   *  这条能生效的前提是 runner 派发时给了 CancelCh（见 workflow/runner_applypilot.go
   *  的 replayRunOptions）——没接通道时这个接口回 200 也是空操作。
   *  loopRunId 取自台账，故只停本工作流这一轮，不会打掉同员工其它会话的画布运行。 */
  function wfStopRuns() {
    var wid = (wfEdit && wfEdit.workerId) || '';
    var ids = _wfRunningRunIds.slice();
    if (!wid || !ids.length) return;
    confirmDialog('终止这条工作流当前 ' + ids.length + ' 条在飞的执行？\n只向 agentloop run 发停止信号，不会删任务或运行记录。')
      .then(function (ok) {
        if (!ok) return;
        Promise.all(ids.map(function (rid) {
          return api('POST', '/api/ai/workers/' + encodeURIComponent(wid) +
            '/agentloop/runs/' + encodeURIComponent(rid) + '/cancel');
        })).then(function () {
          toast('已发送停止信号（' + ids.length + ' 条）', 'ok');
          // 取消要跑到下一个 abort 检查点才收尾，连刷几次让台账跟上真实终态。
          wfLoadWorkerRunState();
          setTimeout(wfLoadWorkerRunState, 1200);
          setTimeout(wfLoadWorkerRunState, 3000);
        }).catch(fail);
      });
  }

  /** 删单条运行记录。确认走全局 confirmDialog（原生 confirm 被围栏禁）。 */
  function wfDeleteRun(id, rid, btn) {
    if (!id || !rid) return;
    confirmDialog('删除这一条运行记录？此操作不可恢复。').then(function (ok) {
      if (!ok) return;
      if (btn) btn.disabled = true;
      api('DELETE', '/api/ai/workflows/' + encodeURIComponent(id) + '/runs/' + encodeURIComponent(rid))
        .then(function () { toast('已删除运行记录', 'ok'); wfLoadRuns(id); })
        .catch(function (err) { if (btn) btn.disabled = false; fail(err); });
    });
  }

  /** 清空这条工作流的全部运行记录；成功后重拉表格（不就地删 DOM）。 */
  function wfClearRuns() {
    if (!wfEdit || !wfEdit.id) return;
    var id = wfEdit.id;
    confirmDialog('清空这条工作流的全部运行记录？\n只清列表，不改工作流本身与触发设置。')
      .then(function (ok) {
        if (!ok) return;
        api('DELETE', '/api/ai/workflows/' + encodeURIComponent(id) + '/runs')
          .then(function (d) {
            toast('已清空 ' + (((d && d.deleted) != null) ? d.deleted : 0) + ' 条运行记录', 'ok');
            wfLoadRuns(id);
          }).catch(fail);
      });
  }

  /** 「聊天录入」运行窗：工作流的可复用入口（16f 的 wfRunNow 调）。
   *  Promise<string|null>：'' = 按默认内容重放；非空 = 用户录入的新需求；null = 取消。
   *  ⚠ 不用 promptDialog：它把空串当取消，而这里「留空／按原任务」是合法且最常用的选择。
   *  这一句只属于本轮 ctx，不改 workflow_defs，下一次点运行仍预填默认内容。
   *  弹窗动态创建、动态移除，不依赖 [hidden]（本仓没有全局 [hidden] 兜底）。 */
  function wfInputRunDialog(defaultText) {
    var def = String(defaultText || '');
    return new Promise(function (resolve) {
      var overlay = document.createElement('div');
      overlay.className = 'modal dialog-overlay';
      var box = document.createElement('div');
      box.className = 'modal-box';
      box.style.width = '560px';

      var head = el('div', 'modal-head');
      head.appendChild(document.createTextNode('聊天录入 · 立即运行'));
      var closeBtn = document.createElement('button');
      closeBtn.className = 'x';
      closeBtn.textContent = '\u00d7';
      closeBtn.addEventListener('click', function () { overlay.remove(); resolve(null); });
      head.appendChild(closeBtn);

      var body = el('div', 'modal-body');
      body.appendChild(el('div', 'wf-nc-note',
        '默认内容是原会话输入的任务。不改直接执行＝按原流程重放；改成新需求＝走同一套固化流程产出新结果。'));
      var ta = document.createElement('textarea');
      ta.id = 'wfRunInputTa'; // 样式走 .modal-body textarea 那条全局规则，不新增 class
      ta.rows = 6;
      ta.spellcheck = false;
      ta.value = def;
      body.appendChild(ta);

      var foot = el('div', 'modal-foot');
      foot.style.justifyContent = 'flex-end';
      foot.appendChild(mkBtn('按原任务执行（重放）', 'btn ghost', function () {
        overlay.remove(); resolve('');
      }));
      foot.appendChild(mkBtn('用这段执行', 'btn primary', function () {
        overlay.remove(); resolve(ta.value);
      }));

      box.appendChild(head); box.appendChild(body); box.appendChild(foot);
      overlay.appendChild(box);
      overlay.addEventListener('click', function (e) {
        if (e.target === overlay) { overlay.remove(); resolve(null); }
      });
      // 与 confirmDialog / promptDialog 同因：Esc 只收这一张，别把背后工作流面板一起关掉。
      overlay.addEventListener('keydown', function (e) {
        if (e.key === 'Escape') {
          e.preventDefault(); e.stopPropagation();
          overlay.remove(); resolve(null);
        }
      });
      document.body.appendChild(overlay);
      ta.focus();
    });
  }
