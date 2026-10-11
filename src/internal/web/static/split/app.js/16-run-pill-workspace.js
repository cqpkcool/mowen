  // ==================================================== 输入框区常驻指示器
  //
  // 四样东西，都在输入框上下，不随聊天区滚动而消失：
  //   ① 运行中进度条（#runPill）：转圈 + 「步骤 i / n」 + 「N 个文件已修改 +A −M」，只在忙时挂；
  //     两段各自是明细弹层（#runPillPop）的入口，按 kind 决定灌哪一段，行构造与轮末收据共用一份。
  //     展开方式与 #ctxGaugePop 同一套（2026-10-08 用户裁定）：悬停即出，显示与否归 CSS :hover，
  //     JS 只管内容 —— 本体每 4s 整段重绘也动不了悬停态，所以开合不记在任何模块变量上。
  //   ② 工作区芯片、③ git 分支芯片（#wsChips）：这一轮在哪个目录、哪个分支上干活，常驻。
  //   ④ 上下文用量进度条（#ctxGauge）：芯片行右端那一格，常驻，悬停出整份用量读数（见本节末段）。
  //
  // 三者的上下顺序（2026-09-23 用户按参照产品裁定）：进度条 → 待发队列 → 输入框 → 工作区/分支芯片；
  // 2026-09-24 追加的 ④ 与芯片同一行、贴右端（同一行才有「这一轮在哪儿干、上下文还剩多少」是一件事的观感）。
  //
  // 与助手气泡脚部那两枚芯片（见「轮次脚部芯片」一节）的分工：那两枚是「这一轮干完活的收据」，
  // 跟着气泡走、会被滚出视野；这里是「此刻的仪表盘」。长任务滚到哪儿都看得到进度，靠的就是这一条。
  //
  // 三条口径全部与后端/收据同源，且一律「问不出来就不显示」——唯一的例外是「问出来了、答案是确实没有」，
  // 那种情况要替用户说清楚（见最后一条的 repo）：
  //   · 步骤数取模型自报的 todo 清单 → stepStats。清单有两个来源、一个出口（pillStepTodos）：
  //     实时帧写进 liveStepsTodos，历史重建从消息里的 tool_calls 现推成 historyStepsTodos。
  //     少了后者，刷新页面看一个在飞的长任务时这一段会整段消失（后端重放只留最近 800 条事件）；
  //   · 文件改动数取 /workspace-diff：后端拿本轮开工快照与此刻现拍的 diff，
  //     与收尾写进 messages.files_json 的是同一对端点 ⇒ 运行中的数字和事后收据不会分叉；
  //     本机无 git / 会话不在飞 ⇒ 后端给空数组，这一段整块缺席（不是显示 0）；
  //   · 工作区名与分支取 /workspace：目录名由后端解析（workingDir 空时按 worker 名派生，前端拼不出来）；
  //     分支那一枚后端还回一个 repo，把「branch 为空」拆成两种完全不同的空：
  //       repo=false        确定不是 git 仓库 ⇒ 画一枚灰态说明芯片「没有可用的本地分支」（这是个结论，用户要知道）；
  //       repo=true 且分支空 是仓库但 HEAD 读不出来 ⇒ 什么都不画（这是「不知道」，不许画成「没有」）；
  //     端点失败 / 未选员工同样什么都不画，且判据写成严格 === false —— 字段整个缺席时也不许落到说明芯片。

  var RUN_PILL_POLL_MS = 4000;
  var runPillTimer = null;
  var runPillInflight = false;
  var runPillFiles = null;   // 最近一次问到的在飞改动清单；null = 还没问到 / 问不到
  var runPillPopKind = 'files';  // 弹层当前装的是哪一段的明细（'files' | 'steps'）：两个入口共用一个弹层
  var runPillPopSig = '';      // 上一次灌进弹层的读数（带 kind 前缀），用来判断「这一轮询到底要不要重建行」
  var wsChipsGen = 0;        // 请求世代号：切员工后旧回包不许画到新员工身上
  var wsChipInfo = null;     // 最近一次画芯片用的 /workspace 回包；目录弹层照它显示，与芯片同源

  // ==================================================== git 功能整类的开关
  //
  // 本机没有 git 二进制时，这一类入口一个都不画：分支芯片、「没有可用的本地分支」那颗说明芯片（它是
  // init 一支的入口位）、分支弹层的 manage / init 两支、逐行 diff 入口、任务行的回退按钮。
  // 目录芯片不是 git 功能，照旧在。
  // 状态挂在 S.gitAvailable，三态与 repo 那条纪律同一口径：null=还没问到 / true=有 / false=确认没有。
  // 严格 === false 才算「没有」——键缺席属于「不知道」，此时照旧显示，绝不把整类功能悄悄关掉。
  //
  // 为什么归因要单列一条、不能复用 repo=false：那颗说明芯片在没装 git 的机器上是一句**错的**话，
  // 它会把用户引去点「初始化仓库」，而那一步在没有二进制时永远做不成。

  /** gitUiOn 整类 git 入口的唯一判据。别在渲染处自己写 !d.git 或 !S.gitAvailable：前者漏一处就是
   *  一个点到报错的入口，后者把「还没问到」当成了「没有」。 */
  function gitUiOn() { return S.gitAvailable !== false; }

  /** setGitGate 更新整类开关。翻成「确认没有」时把已经画出来的任务列表重画一遍：芯片是本函数返回后
   *  由 paintWorkspaceChips 现画的，但任务列表可能先渲染好了 ↩ 按钮（两个请求同时发，谁先回不确定）。 */
  function setGitGate(d) {
    var prev = S.gitAvailable;
    S.gitAvailable = (d && d.git === false) ? false : true;
    if (S.gitAvailable === false && prev !== false) loadSessionTasks();
  }

  /** renderRunPill 忙态入口（setBusy / resetChatState / todo_write 帧都走这里）：显示或收掉进度条。 */
  function renderRunPill() {
    var host = $('#runPill');
    var wrap = $('#runPillWrap');
    if (!host) return;
    if (!S.busy) {
      stopRunPillPolling();
      host.hidden = true;
      host.innerHTML = '';
      if (wrap) wrap.hidden = true;
      runPillFiles = null;
      runPillPopKind = 'files';   // 弹层段落的唯一归零点：轮次结束必经这里，进入忙态时就不用再写一遍
      syncRunPillPop();   // 弹层不是 #runPill 的子节点，收条时得单独把它清掉
      return;
    }
    var wasHidden = host.hidden;
    if (wrap) wrap.hidden = false;
    host.hidden = false;
    // 从「没在跑」进入「在跑」：上一轮的数字一律作废，先只画步骤，等第一次轮询回包再补文件段。
    if (wasHidden) runPillFiles = null;
    paintRunPill(host);
    startRunPillPolling();
  }

  /** paintRunPill 重画进度条内容（整段重建：一行文案，不值得做增量 diff）。 */
  function paintRunPill(host) {
    host.innerHTML = '';
    host.appendChild(el('span', 'rp-spin'));
    var st = stepStats(pillStepTodos(), false);
    var stepsTrig = null;
    if (st.total) {
      // 步骤段和文件段一样是明细弹层的入口：长任务里「到哪一步了」问得比「改了几个文件」更勤，
      // 而光一个「1 / 4」答不了这一问。清单只在弹层里说一遍 —— 用户 2026-09-30 裁定：
      // 悬停那枚白色气泡是系统画的，与下面这张深色弹层是同一份清单说两遍，去掉。
      // 入口交互是悬停（2026-10-08 裁定，与 ctxGauge 同一套）：移上去即弹出该段明细，不占一次点击。
      stepsTrig = el('span', 'rp-steps-btn');
      stepsTrig.appendChild(el('span', 'rp-steps', '步骤 ' + st.done + ' / ' + st.total));
      stepsTrig.addEventListener('mouseenter', function () { setRunPillPopKind('steps'); });
      host.appendChild(stepsTrig);
    }
    var t = fileTotals(runPillFiles);
    var filesTrig = null;
    if (t.count) {
      if (st.total) host.appendChild(el('span', 'rp-sep', '·'));
      // 文件段是明细弹层的入口：运行中最常问的「到现在改了哪些文件」，光给一个数字答不了。
      filesTrig = el('span', 'rp-files-btn');
      filesTrig.appendChild(el('span', 'rp-files', t.count + ' 个文件已修改'));
      filesTrig.appendChild(el('span', 'tc-plus', '+' + t.adds));
      filesTrig.appendChild(el('span', 'tc-minus', '-' + t.dels));
      filesTrig.addEventListener('mouseenter', function () { setRunPillPopKind('files'); });
      host.appendChild(filesTrig);
    }
    if (!st.total && !t.count) host.appendChild(el('span', 'rp-idle', '运行中…'));
    syncRunPillPop();
  }

  /** setRunPillPopKind 悬停在某一段上 → 把共用弹层切到该段明细。
   *  开合本身归 CSS :hover（.run-pill-wrap:hover .rp-pop），这里只管换内容；
   *  悬停在本体上但没碰到任何一段时保持上一次的 kind，弹层不闪变。 */
  function setRunPillPopKind(kind) {
    if (runPillPopKind === kind) return;
    runPillPopKind = kind;
    syncRunPillPop();
  }

  /** syncRunPillPop 把当前那一段的明细灌进弹层。显示与否归 CSS :hover（.run-pill-wrap:hover
   *  .rp-pop），这里只管内容 —— 与 #ctxGaugePop 同一套机制，所以没有 .open 类可挂。
   *
   *  行构造一律复用收据那一份（文件走 filePopRows，步骤走 stepPopRows）：同一套 title、
   *  同一套「能不能点开逐行改动」/「三态怎么画」的判据。两处各写一遍的话，早晚变成
   *  「轮末那枚能点开、运行中那枚打不开」。
   *  ref 与收据刻意不同：这里不带 mid —— 运行中点开的是「本轮开工 → 此刻」，与芯片上那个
   *  +A −M 同一对端点，所以点开的行数加起来必然等于芯片的数字。
   *  读数没变就不重建行 —— 轮询每 4s 一次，鼠标正停在哪一行就把那行换掉，title 会当场消失。
   *  签名带 kind 前缀：步骤 3/3 和文件 3 个改动凑出同一个数字不算新鲜，切段必须重建。 */
  function syncRunPillPop() {
    var pop = $('#runPillPop');
    if (!pop) return;
    var rows, sig;
    if (runPillPopKind === 'steps') {
      rows = stepPopRows(pillStepTodos(), false);
      var st = stepStats(pillStepTodos(), false);
      sig = 'steps:' + st.done + '/' + st.total;
    } else {
      // 只带 sid 不带 mid：这一段的基准是「本轮开工 → 此刻」，与芯片上那个 +A −M 同一对端点。
      rows = filePopRows(runPillFiles, { sid: S.sessionId });
      var t = fileTotals(runPillFiles);
      sig = 'files:' + t.count + ':' + t.adds + ':' + t.dels;
    }
    if (!rows.length) {
      pop.innerHTML = '';
      runPillPopSig = '';
      return;
    }
    if (sig !== runPillPopSig) {
      runPillPopSig = sig;
      pop.innerHTML = '';
      rows.forEach(function (r) { pop.appendChild(r); });
    }
  }

  function startRunPillPolling() {
    if (runPillTimer) return;
    pollRunPill();   // 立刻问一次：不等满一个周期才出第一个数字
    runPillTimer = setInterval(pollRunPill, RUN_PILL_POLL_MS);
  }

  function stopRunPillPolling() {
    if (!runPillTimer) return;
    clearInterval(runPillTimer);
    runPillTimer = null;
  }

  /** pollRunPill 问一次「这一轮到现在改了多少」。在飞未回时直接跳过，不叠加请求。 */
  function pollRunPill() {
    if (runPillInflight || !S.worker || !S.sessionId) return;
    runPillInflight = true;
    var url = API + '/' + S.worker.id + '/workspace-diff?sessionId=' + encodeURIComponent(S.sessionId);
    api('GET', url).then(function (d) {
      runPillInflight = false;
      if (!S.busy) return;   // 回包时这一轮已收尾：别再往已经收掉的条上画
      runPillFiles = (d && d.active && d.files && d.files.length) ? d.files : null;
      var host = $('#runPill');
      if (host && !host.hidden) paintRunPill(host);
    }, function () {
      runPillInflight = false;   // 问不到就算了：进度条少一段，比弹一条错误提示好
    });
  }

  /** loadWorkspaceChips 拉当前员工的工作区名与 git 分支（切员工、每轮收尾时各问一次）。 */
  function loadWorkspaceChips() {
    var host = $('#wsChips');
    if (!host) return;
    host.innerHTML = '';
    if (!S.worker) return;
    var id = S.worker.id;
    var gen = ++wsChipsGen;
    api('GET', API + '/' + id + '/workspace').then(function (d) {
      if (gen !== wsChipsGen) return;
      setGitGate(d || {});   // 先更新整类开关再画：芯片与任务列表读的是同一个判据
      paintWorkspaceChips(host, d || {});
    }, function () { /* 问不到就不画：宁可少两枚芯片 */ });
  }

  function paintWorkspaceChips(host, d) {
    wsChipInfo = d || null;   // 目录弹层要显示「芯片此刻报的那条路径」，与芯片同源才不会两处不一样
    if (d.name) {
      var ws = el('div', 'ws-chip');
      ws.innerHTML = WS_DIR_SVG;
      ws.appendChild(el('span', 'ws-text', d.name));
      ws.title = (d.dir || d.name) + '（点击打开或切换目录）';
      // 这枚芯片是「打开目录 / 切换工作目录」的唯一入口位（与分支芯片同一惯例：
      // 入口长在读数上，不再挂第三个常驻元素）。
      ws.classList.add('ws-chip-btn');
      ws.setAttribute('role', 'button');
      ws.addEventListener('click', function () { openBranchPop('dir'); });
      host.appendChild(ws);
    }
    // 分支这一族整枚在此拦住（含「没有可用的本地分支」那颗说明芯片，它是 init 一支的入口位）：
    // 判据是「这台机器有没有 git」，不是「这个目录是不是仓库」。拦在这里而不是分别塞进下面两个分支，
    // 是为了以后再加一枚 git 芯片时不会漏判 —— 漏的那一枚点开就是一句 GIT_UNAVAILABLE。
    if (!gitUiOn()) return;
    if (d.branch) {
      var br = el('div', 'ws-chip ws-branch');
      br.innerHTML = WS_BRANCH_SVG;
      br.appendChild(el('span', 'ws-text', d.branch));
      br.title = '当前分支：' + d.branch + '（点击管理分支）';
      br.classList.add('ws-chip-btn');
      br.setAttribute('role', 'button');
      br.addEventListener('click', function () { openBranchPop('manage'); });
      host.appendChild(br);
    } else if (d.repo === false) {
      // 只在「问出来了，答案是确定不是 git 仓库」时画。用 === false 而不是 !d.branch：
      // repo 键缺失（旧回包）或 branch 为空但 repo=true（仓库、HEAD 读不出）都属于「不知道」，
      // 而「没有可用的本地分支」是一句断言，把不知道说成没有比少画一枚芯片糟糕得多。
      var none = el('div', 'ws-chip ws-branch-none');
      none.innerHTML = WS_BRANCH_SVG;
      none.appendChild(el('span', 'ws-text', BRANCH_NONE_TEXT));
      none.title = BRANCH_NONE_TITLE;
      // 这颗说明芯片就是「初始化仓库」的天然入口位（N 组裁定 2026-09-23 预留的那一句
      // 「让用户自己去 init」从此有了出路）：点开是 AI 生成 .gitignore 预览 → 确认落盘两步流。
      none.classList.add('ws-chip-btn');
      none.setAttribute('role', 'button');
      none.addEventListener('click', function () { openBranchPop('init'); });
      host.appendChild(none);
    }
  }

  var BRANCH_NONE_TEXT = '没有可用的本地分支';
  var BRANCH_NONE_TITLE = '工作区不是一个 git 仓库，所以没有分支可显示。点击这里可让 AI 生成忽略清单并初始化仓库，或在员工设置里指向一个已有仓库。';

  // ==================================================== ④ 上下文用量进度条（#ctxGauge）
  //
  // 上下文用量的唯一读面，常驻在芯片行右端：一条进度带 + 一个百分比，悬停出整份读数窗体。
  // 两条同源，一条不省：
  //   · 数据同源 —— 窗体与进度带吃同一次 /context-usage 回包（loadCtxUsage 画这一格、
  //     syncCtxGaugePop 把同一份数据排成窗体），不新增计时器：切员工 / 切会话 / 每轮收尾 /
  //     流式期 1.5s 节流，那几个触发点早就有了；
  //   · 分档同源 —— 颜色阈值走 ctxLevel()，同一个数在两处长成不同颜色会让人以为换了会话。
  //
  // 三态判据与上面分支芯片那一条同一口径（「问不出来」和「问出来是没有」不是一回事）：
  //   有分子有分母 → 进度带 + 百分比；
  //   问出来了但这个会话没有真读数（available=false，或 provider 从没回传 usage）→ 空轨道 + 灰「—」；
  //   还没问到 / 问失败 / 这份读数不是当前会话的 → 同样空轨道 + 灰「—」，但标题要说清是哪一种。
  // 刻意不把「没有读数」画成 0%：0% 是一句断言（这个会话一点上下文都没占），而它几乎必然为假。
  // 但轨道照画（2026-09-24 改判：原来空态连轨道一起省掉，那一格塌成一枚圆圈里的孤零零破折号，
  // 既认不出是个仪表，第一次读到数时芯片又从 ~22px 跳到 ~80px——正是 :899 那条固定 56px 轨道要防的抖）。

  var CTX_GAUGE_PENDING = '正在读取上下文用量：悬停在这一格上就能看到明细。';
  var CTX_GAUGE_NO_READING = '这个会话还没有用量读数：每一格都来自某一次真实提交前量出的整份请求。';
  var CTX_GAUGE_NO_SENT = '这一轮还没有 provider 回传的发送量：顶部百分比要下一次提交才重新有数，下面的提交前估算已按当前上下文量过。';

  /** ctxEmptyText 空态那一句要说清是哪一种：还没问到 / 问到但后端明说没有 / 这份读数不是当前会话的 / 有读数但这一轮没有 provider 回传。 */
  function ctxEmptyText(mine, d) {
    if (!mine || !ctxLoaded) return CTX_GAUGE_PENDING;
    // 有读数行、唯独没有 provider 回传的那一个数（刚手动压缩过，或模型这一轮没上报 usage）：
    // 这时窗体里估算与分类那些格子都是有数的，再说「还没有用量读数」就是假话。
    if (d && d.available) return CTX_GAUGE_NO_SENT;
    return ctxLoadErr || ((d && d.detail) || CTX_GAUGE_NO_READING);
  }

  /** paintCtxGauge 把一次用量回包画成芯片行右端那一格，并同步喂悬停窗体。 */
  function paintCtxGauge(d) {
    var host = $('#ctxGauge');
    if (!host) return;
    host.innerHTML = '';
    // 回包带 sessionId 时拿它自证归属：切会话与上一次请求的回包撞在一起时，
    // 这一格宁可空着，也不能把上一个会话的用量画在当前会话的位置上。
    var mine = !d || !d.sessionId || !S.sessionId || d.sessionId === S.sessionId;
    var maxTok = mine && d && d.available ? (d.totalTokens || 0) : 0;
    var sentTok = mine && d && d.available ? (d.sentTokens || 0) : 0;
    if (!maxTok || !sentTok) {
      host.appendChild(el('span', 'ctx-gauge-bar'));
      host.appendChild(el('span', 'ctx-gauge-none', '—'));
      host.title = ctxEmptyText(mine, d);
      syncCtxGaugePop(mine ? d : null, mine);
      return;
    }
    var pct = (sentTok / maxTok) * 100;
    var bar = el('span', 'ctx-gauge-bar');
    var fill = el('span', 'ctx-gauge-fill ' + ctxLevel(pct));
    fill.style.width = Math.min(pct, 100).toFixed(1) + '%';
    bar.appendChild(fill);
    host.appendChild(bar);
    host.appendChild(el('span', 'ctx-gauge-pct', pct.toFixed(1) + '%'));
    // 悬停要把三件读数说全（已用量 / 总容量 / 百分比）：芯片上只有百分比与一根轨道，
    // 「92% 」这一个数回答不了「还剩多少」。百分比刻意复用上面那个 pct —— 同一个数在两处
    // 各折一遍，迟早差 0.1 变成「芯片说 91.7%、悬停说 91.8%」。
    host.title = '上下文用量：已用量 ' + fmtChars(sentTok) + ' / 总容量 ' + fmtChars(maxTok)
      + ' tokens（' + pct.toFixed(1) + '%，' + (d.sentSource === 'usage' ? 'provider 回传' : '无回传') + '），悬停看明细';
    syncCtxGaugePop(d, true);
  }

  /** syncCtxGaugePop 悬停窗体：有读数就复用那一份排版（分类详情那一格可点），没有就一句如实的空态。
   *  显示与否归 CSS :hover，这里只管内容——所以它没有 .open 类（#runPillPop 自 2026-10-08
   *  起也是悬停展开，两处是同一套机制，都不挂 .open）。 */
  function syncCtxGaugePop(d, mine) {
    var pop = $('#ctxGaugePop');
    if (!pop) return;
    if (d && d.available && mine) { renderCtxUsage(d, pop); return; }
    pop.innerHTML = '<div class="ctx-empty">' + escHtml(ctxEmptyText(mine, d)) + '</div>';
  }

  var WS_DIR_SVG = '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 012-2h4l2 2h8a2 2 0 012 2v8a2 2 0 01-2 2H5a2 2 0 01-2-2z"/></svg>';
  var WS_BRANCH_SVG = '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="7" r="2"/><path d="M6 7v10M18 9v1c0 3-3 4-6 4"/></svg>';
