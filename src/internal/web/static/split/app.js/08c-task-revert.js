  // ==================================================== 任务级回退（任务行 ↩ → #taskRevertModal）
  //
  // 一句话：把这个任务（连同它的评审修订子任务）动过的那些文件，换回**它开工之前**的样子。
  // 基准取的是影子快照里那一轮开工时的 tree，不是用户仓库的某个提交 —— 所以工作区没建过仓库
  // 也能回退，回退也不会往他的历史里塞一个提交。
  //
  // 四条口径，逐条都有对应的后端判据：
  //   ① 按钮画不画 = t.canRevert（这条链真留下了基准快照）**且** gitUiOn()（本机有 git）。
  //      少任一条都会画出一个点开只会报错的按钮：前者 404「没有基准」，后者 GIT_UNAVAILABLE。
  //      两个条件各管一件事，不能合并成一个字段 —— 一个是数据侧的历史事实，一个是机器侧的现在。
  //   ② 点 ↩ 先问 GET task-revert-plan。弹窗里那份清单与后端将要执行的同一份：POST 不接收客户端
  //      回传的清单（那等于「点一下按钮」= 「删任意工作区文件」）。
  //   ③ laterTouched 那一行标橙色「本任务之后又被改过」：回退会把那一步一起抹掉。这是本功能唯一
  //      会「多撤一点」的地方，藏起来就是替用户做决定。
  //   ④ 回退成功后，聊天区那枚轮末收据芯片**不会消失**（files_json 是历史事实，不改写）。
  //      盘上内容已变而收据还在，是本批写进文档的已知口径，不是漏修。
  //
  // 行的处置字母不能复用 filePopRow：那一行的 A/M/D 取自 files_json 的 kind（这一轮相对上一轮
  // 发生了什么），而这里的「写回 / 删除」由**基准 tree** 裁决（基准里有→写回，没有→删掉）。
  // 两者可以相反：任务新建了一个文件、而基准里恰好有同名文件（用户自己删过），kind 是 added、
  // 处置却是 restore。只借它的 class 名，不借它的判据。

  var trEls = null;        // 弹窗壳子（首次使用时建好，之后只换 body）
  var trPlan = null;       // 当前弹窗装的那一份预览回包：执行按钮只读它，不再拼第二次
  var trBusy = false;      // 在飞标记：预览与执行共用，防连点出两次落盘
  var trTask = null;       // 当前弹窗对应那一行任务（{id,userText}），只为重发预览用

  // 任务行那颗 ↩ 的字形：与同组按钮（TK_TRACE_SVG / TK_DEL_SVG…）同一套线性图标，只有本分片用得上，
  // 所以定义在这儿而不是塞进 01 那段公共常量里 —— 01 是全局状态，加一个只服务一枚按钮的字符串只会更乱。
  var TK_REVERT_SVG = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3.3 7.2h6.4a3.3 3.3 0 1 1 0 6.6H6.4"/><path d="M6 4.4L3.2 7.2 6 10"/></svg>';

  /** trShell 惰性建弹窗壳子。惯例与逐行 diff 弹窗一致：动态建进 body，不往 index.html 塞一段
   *  只会被 JS 里的 id 对账拖累的静态骨架。 */
  function trShell() {
    if (trEls) return trEls;
    var root = document.createElement('div');
    root.className = 'modal';
    root.id = 'taskRevertModal';
    root.hidden = true;
    root.innerHTML =
      '<div class="modal-box tr-box">' +
      '<div class="modal-head"><span class="bp-title"></span>' +
      '<span class="fd-sub"></span>' +
      '<button class="x" type="button" title="关闭">✕</button></div>' +
      '<div class="modal-body tr-body"></div>' +
      '</div>';
    document.body.appendChild(root);
    root.querySelector('.x').addEventListener('click', function () { trClose(); });
    root.addEventListener('click', function (e) { if (e.target === root) trClose(); });
    document.addEventListener('keydown', function (e) {
      if (!root.hidden && e.key === 'Escape') { e.preventDefault(); trClose(); }
    });
    // 标题与副标题沿用分支弹层 / diff 弹窗那两个既有类：外观一致，且不必为一段文字再造一份 CSS。
    trEls = {
      root: root,
      title: root.querySelector('.bp-title'),
      sub: root.querySelector('.fd-sub'),
      body: root.querySelector('.tr-body')
    };
    return trEls;
  }

  function trClose() {
    var s = trShell();
    s.root.hidden = true;
    s.body.innerHTML = '';
    s.title.textContent = '';
    s.sub.textContent = '';
    trPlan = null;
  }

  /** openTaskRevert 任务行 ↩ 的入口：先问预览，一个字节都不写。 */
  function openTaskRevert(t) {
    if (!S.worker || !t || !t.id || trBusy) return;
    var s = trShell();
    trTask = t;
    trBusy = true;
    s.title.textContent = '回退这个任务改过的文件';
    s.sub.textContent = '正在核对基准…';
    s.body.innerHTML = '';
    s.root.hidden = false;
    var q = '?sessionId=' + encodeURIComponent(S.sessionId || '') + '&taskId=' + encodeURIComponent(t.id);
    api('GET', API + '/' + S.worker.id + '/workspace/task-revert-plan' + q).then(function (d) {
      trBusy = false;
      if (trTask !== t) return;   // 回包路上已经换了行：丢掉，别把上一行的清单画到这一行上
      renderTaskRevert(d || {});
    }, function (e) {
      trBusy = false;
      if (trTask !== t) return;
      // 三种拒法（没基准 / 基准读不出来 / 这一轮正在跑）都是要说给人听的一句话，就地写出来。
      // 空清单最坏：前端把它画成「这个任务什么都没改」，而它其实是「问不出这个任务改了什么」。
      s.sub.textContent = '';
      s.body.innerHTML = '';
      s.body.appendChild(el('div', 'bp-hint', (e && e.message) || '读不出这个任务的回退清单。'));
    });
  }

  /** renderTaskRevert 把预览回包画成「逐行 + 一句汇总 + 确认按钮」。 */
  function renderTaskRevert(d) {
    var s = trShell();
    trPlan = d;
    var files = d.files || [];
    var restores = Number(d.restoreCount) || 0;
    var deletes = Number(d.deleteCount) || 0;
    var skips = Number(d.skipCount) || 0;
    s.sub.textContent = '基准：这一轮任务开工时的影子快照';
    s.body.innerHTML = '';
    if (!restores && !deletes) {
      // 一行都不写：没有可回退的东西（或这一轮压根没记下路径）。给一句实话，不给一个点了没反应的按钮。
      s.body.appendChild(el('div', 'bp-hint', '这个任务没有可回退的文件改动。'));
      return;
    }
    s.body.appendChild(el('div', 'bp-hint',
      '将把 ' + (restores + deletes) + ' 个文件换回该任务开工之前的样子：写回 ' + restores +
      ' 个、删除 ' + deletes + ' 个（共 ' + fmtSize(Number(d.totalBytes) || 0) + '）' +
      (skips ? '，另有 ' + skips + ' 条不会动' : '') + '。任务之后你自己改的其它文件不受影响。'));
    var list = el('div', 'tr-list');
    files.forEach(function (f) { list.appendChild(trRow(f)); });
    s.body.appendChild(list);
    var later = files.filter(function (f) { return f && f.laterTouched && f.action; }).length;
    if (later) {
      s.body.appendChild(el('div', 'tr-later',
        '其中 ' + later + ' 个文件在本任务之后又被别的任务改过：回退会把那部分一起抹掉，且无法撤销这一次回退。'));
    }
    var acts = el('div', 'bp-acts');
    var go = el('button', 'bp-create-btn tr-go', '确认回退');
    go.type = 'button';
    go.addEventListener('click', function () { runTaskRevert(go); });
    var cancel = el('button', 'bp-init-ghost', '取消');
    cancel.type = 'button';
    cancel.addEventListener('click', function () { trClose(); });
    acts.appendChild(cancel);
    acts.appendChild(go);
    s.body.appendChild(acts);
  }

  /** trRow 一行处置：字母 + 路径 + 体积 + 「之后又被改过」/「不动的原因」。 */
  function trRow(f) {
    var row = el('div', 'pop-row tr-row');
    var letter = el('span', 'pop-kind', '');
    if (f.action === 'restore') { letter.classList.add('pk-mod'); letter.textContent = '↩'; }
    else if (f.action === 'delete') { letter.classList.add('pk-del'); letter.textContent = 'D'; }
    else { letter.classList.add('tr-skip'); letter.textContent = '—'; }
    row.appendChild(letter);
    row.appendChild(el('span', 'pop-path', f.path || ''));
    if (f.action) row.appendChild(el('span', 'tr-size', fmtSize(Number(f.size) || 0)));
    if (f.laterTouched) row.appendChild(el('span', 'tr-tag', '之后又被改过'));
    var tip = (f.path || '（路径未知）') + '\n' +
      (f.action === 'restore' ? '写回开工之前的内容'
        : f.action === 'delete' ? '删掉（开工之前没有这个文件）'
          : '不动：' + (f.reason || '原因未知'));
    if (f.laterTouched) tip += '\n本任务之后它又被别的任务改过，回退会一并撤掉那一步';
    row.title = tip;
    if (!f.action) {
      var why = el('span', 'tr-why', f.reason || '不动');
      row.appendChild(why);
    }
    return row;
  }

  /** runTaskRevert 确认执行：POST 只带归属参数，清单由服务端重算。 */
  function runTaskRevert(btn) {
    if (!S.worker || !trTask || trBusy) return;
    trBusy = true;
    if (btn) btn.disabled = true;
    api('POST', API + '/' + S.worker.id + '/workspace/task-revert',
      { sessionId: S.sessionId || '', taskId: trTask.id }).then(function (d) {
      trBusy = false;
      var rep = d || {};
      var failed = rep.failed && typeof rep.failed === 'object' ? Object.keys(rep.failed) : [];
      if (failed.length) {
        // 部分失败绝不报「已回退」：那一半还停在中间态，用户需要知道是哪几个文件没写成。
        if (btn) btn.disabled = false;
        trShowFailures(rep, failed);
        return;
      }
      trClose();
      toast('已回退 ' + (rep.restored || []).length + ' 个文件、删除 ' + (rep.deleted || []).length + ' 个', 'ok');
      // 重问两样：任务行的 canRevert 可能因这一轮而变（不会，但同一套刷新口径），芯片上的分支/目录读数是
      // 回退之后新的事实；收据芯片刻意留着（见本节口径 ④）。
      loadSessionTasks();
      loadWorkspaceChips();
    }, function (e) {
      trBusy = false;
      if (btn) btn.disabled = false;
      var s = trShell();
      s.body.appendChild(el('div', 'bp-err', (e && e.message) || '回退失败'));
    });
  }

  /** trShowFailures 部分失败：就地列出没写成的那几条，弹窗不关（关掉就等于把这件事藏了）。 */
  function trShowFailures(rep, failed) {
    var s = trShell();
    s.sub.textContent = '没回退完';
    var box = el('div', 'bp-err');
    box.appendChild(el('div', '', '已写回 ' + (rep.restored || []).length + ' 个、删除 ' +
      (rep.deleted || []).length + ' 个，另有 ' + failed.length + ' 个失败：'));
    failed.forEach(function (p) {
      box.appendChild(el('div', '', p + ' —— ' + String((rep.failed || {})[p] || '未知原因')));
    });
    s.body.appendChild(box);
  }
