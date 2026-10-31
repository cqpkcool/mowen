  // ============================================================ 历史分页（刷新只取最新一页 + 上翻取更旧）
  //
  // 形状照搬 opencode 的会话刷新（packages/client/src/solid/data.ts 的 message.sync / loadMore）：
  //   ① 刷新只发一次请求、只取最新一页；② 滚到近顶才按游标取更旧的一页；
  //   ③ 一页没铺满视口时补拉，但补拉有界。
  // 三条判据都住在这一片，04 分片的 loadHistory / renderHistory 只负责「取到的一页怎么画」。
  //
  // 与 opencode 的一致性这条是真的：它的页边界可以切在一轮中间，本项目现在也可以 ——
  // DAO（ListHistoryTailPage）给每页一个**硬行数天花板**（返回行数 <=limit），所以一页不会再被
  // 一个超长任务撑成整段历史（那正是「13 行形同不存在」的根因）。
  // 切半截轮的代价不住在这一片，住两处：① 刷新侧的轮次归属改按时间锚定（attach_trace.go 的
  // roundBaseAt：第 k 轮对应该 task 第 k 条 assistant，页首那条可以从第 r0 轮起，不再要求整轮在页内）；
  // ② 步骤收据芯片不许给「已经上了屏的那一轮」的更旧半截盖第二枚，见 stampTurnSteps 的 openTailTask。

  /** HIST_PAGE 刷新与上翻一页取多少**行**（不是轮：一轮的行数由模型轮次决定，按轮数会算不准）。 */
  var HIST_PAGE = 13;

  /** HIST_FILL_MAX 视口没铺满时最多再补几页。有界是刻意的：无界补拉等于把分页退化成整段加载。 */
  var HIST_FILL_MAX = 3;

  /** HIST_NEAR_TOP 距顶多少 px 触发取更旧。与「回到顶部」按钮的显隐阈值同一数（见 05 分片 onScroll）。 */
  var HIST_NEAR_TOP = 90;

  /** domMinSeq 整屏最小的一条 data-seq（0 = 屏上没有历史行）。
   *  轮次分隔线也数：它与下面那条消息同 seq，读到的还是同一条边界，不会偏。 */
  function domMinSeq() {
    var body = $('#chatBody'), min = 0;
    if (!body) return 0;
    for (var i = 0; i < body.children.length; i++) {
      var s = +body.children[i].getAttribute('data-seq') || 0;
      if (s > 0 && (min === 0 || s < min)) min = s;
    }
    return min;
  }

  /** domHeadTask 屏上最旧一行的 taskId（屏上没有带任务戳的行时为空串）。
   *  它是「这一页的尾组是不是已经上屏那一轮的更旧半截」的判据输入：前插的页与屏上的页在同一轮
   *  中间切开时两侧读到同一个 taskId，于是那半截交给更新的一页盖芯片。
   *  取 DOM 顺序第一个带 data-htask 的行：轮次分隔线带的是它下面那条消息的同一个任务戳，所以切点
   *  恰好停在分隔线上时读到的仍是那一轮，不会退成空串。
   *  调用时机承重：必须在插新页**之前**读 —— 插完之后屏顶就是新页的第一行了。 */
  function domHeadTask() {
    var body = $('#chatBody');
    if (!body) return '';
    var nodes = body.querySelectorAll('[data-htask]');
    for (var i = 0; i < nodes.length; i++) {
      var t = nodes[i].getAttribute('data-htask');
      if (t) return t;
    }
    return '';
  }

  /** historyWindowIsForeign 要画进来的这一页，与屏上那一段行**不是同一个会话**。
   *  为什么这件事只能按会话判、不能按 seq 判：messages.seq 是会话内序号（appendMessageOn 取
   *  MAX(seq) WHERE session_id=? 再 +1），两个会话都有 seq=1。所以「屏顶那条比这一页的页首更旧」
   *  在跨会话时**照样成立** —— 上一个会话留在屏上的行会被认成「我这一屏更旧的行」而整段保留，
   *  表现就是切了员工/会话之后别人的会话还在屏幕上（而游标会被那个假屏顶骗成「已经到会话头」，
   *  新会话真正更旧的行从此再也翻不上来）。
   *  取值口径：任一侧说不清自己属于哪个会话都按「不外来」放行 —— 屏上没东西时切点本来就是 0，
   *  而没点名会话的那条整段历史出口（limit=0）本来就要整块重画，不需要这一条替它决定。
   *  @param {Object} [page] 服务端信封 {sessionId}
   *  @return {boolean} 这一页进来之前必须先把整屏换掉 */
  function historyWindowIsForeign(page) {
    var sid = (page && page.sessionId) || '';
    return !!sid && !!S._histWinSid && sid !== S._histWinSid;
  }

  /** noteHistoryWindow 记录「当前 DOM 覆盖了哪一段历史」——游标与窗口会话身份的唯一写入者。
   *  任何整块重画都必须经过它刷新游标：SSE 的 history 帧与 DONE 帧下发的是**这一页**，
   *  游标若停在旧位置，下一次上翻会把已经在屏上的行再拉一遍并重复前插。
   *
   *  两种形状分开算，这是分页窗口最容易算反的一格：
   *   · 屏顶就是这一页的页首（首屏、或整段重画）⇒ 服务端说什么就是什么：hasOlder 照抄，游标取页首；
   *   · 屏顶比这一页更旧（上面还留着上翻前插的行）⇒ **游标必须指到整屏的顶**，
   *     照抄页首会让下一次上翻去取已在屏上的那一段，插出来就是重复消息；
   *     而「还有没有更旧的」沿用上一次读数（prevHasOlder）：那条边这次根本没动过，
   *     只有它自己知道 —— 拿这一页的 hasOlder 回答会答错，因为这一页从来不含屏顶之上那段。
   *  @param {Array} list 本次渲染的消息行（带 seq）
   *  @param {Object} [page] 服务端信封 {olderThan, hasOlder}；整段历史那几条路径不传 ⇒ 没有更旧的
   *  @param {boolean} [prevHasOlder] 本次重建之前的读数，只在「屏顶更旧」那一支用 */
  function noteHistoryWindow(list, page, prevHasOlder) {
    // 先记「这一屏属于哪个会话」：窗口切分与游标必须同源，否则下一次渲染又按旧身份切。
    S._histWinSid = (page && page.sessionId) || '';
    var min = 0;
    (list || []).forEach(function (m) {
      var s = m && m.seq ? m.seq : 0;
      if (s > 0 && (min === 0 || s < min)) min = s;
    });
    var top = domMinSeq();
    if (top > 0 && min > 0 && top < min) {
      S._histHasOlder = !!prevHasOlder;
      S._histOlderThan = S._histHasOlder ? top : 0;
      return;
    }
    S._histHasOlder = !!(page && page.hasOlder) && min > 0;
    S._histOlderThan = S._histHasOlder ? (page.olderThan || min) : 0;
  }

  /** loadOlderHistory 按游标取更旧的一页并前插。返回 Promise<boolean>：是否真的前插了行。
   *  入口三条闸门（无会话 / 服务端说没有更旧 / 已有一页在飞）任一成立就当场返回 false，
   *  所以滚动事件连发调用它是安全的，不需要调用方自己节流。 */
  function loadOlderHistory() {
    if (!S.worker || !S.sessionId) return Promise.resolve(false);
    if (!S._histHasOlder || !(S._histOlderThan > 0) || S._histOlderLoading) return Promise.resolve(false);
    var reqSession = S.sessionId;
    var reqWorker = S.worker.id;   // 同 loadHistory：回包时若已换人，这一页就不属于这一屏了
    var before = S._histOlderThan;
    var gen = S._histGen;
    S._histOlderLoading = true;
    var url = API + '/' + S.worker.id + '/chat-history?sessionId=' + encodeURIComponent(reqSession)
      + '&limit=' + HIST_PAGE + '&before=' + before;
    return api('GET', url).then(function (page) {
      var items = (page && page.items) || [];
      // 三条丢弃：整块重画过（gen 变了）/ 已切到别的会话 / 游标已被别的路径挪走。
      // 命中任一条都不能前插 —— 这一页不再属于当前这一屏，插进去就是重复消息或跨会话泄漏。
      if (gen !== S._histGen || S.sessionId !== reqSession || before !== S._histOlderThan) {
        log('log', 'history', '更旧一页丢弃: gen=' + gen + ' session=' + reqSession + ' before=' + before);
        return false;
      }
      // 换人守卫：这一页是从「请求发出时那个 worker」的 URL 上取的。上面三条丢弃全是
      // 世代/会话/游标维度 —— 切了 worker 而新旧会话的 seq 恰好接得上时三条都不命中，
      // 于是把上一个 worker 的更旧一页前插进新 worker 的聊天区。只有 worker.id 分得开。
      if (!S.worker || S.worker.id !== reqWorker) {
        log('log', 'history', '跨 worker 更旧一页丢弃: 请求=' + reqWorker + ' 当前=' + (S.worker && S.worker.id));
        return false;
      }
      // 这一页点名的会话必须是当前会话（与整帧重建共用 historyPageIsMine，见 04 分片）。
      if (!historyPageIsMine(page)) return false;
      if (!items.length) {
        S._histHasOlder = false;  // 服务端发了空页：就地关门，别让用户反复撞
        S._histOlderThan = 0;
        return false;
      }
      prependOlder(items, page);
      return true;
    }).catch(function (e) {
      log('err', 'history', 'loadOlderHistory 失败:', e && e.message);
      return false;
    }).finally(function () { S._histOlderLoading = false; });
  }

  /** prependOlder 把更旧的一页插到聊天区顶部，并把滚动位置补偿回原处。
   *  只建片段 + insertBefore，绝不整块重画：renderHistory 会把在飞的 live 轨迹打成孤儿
   *  （见它尾部那段注释），而上翻时用户正盯着的就是那一轮。
   *  @param {Array} items 更旧一页的消息行（服务端已按 seq 升序）
   *  @param {Object} page 服务端信封，用于推进游标 */
  function prependOlder(items, page) {
    var body = $('#chatBody');
    var h0 = body.scrollHeight, t0 = body.scrollTop;
    // domHeadTask() 必须在下面 insertBefore **之前**取：插完之后屏顶就是这一页自己的第一行了。
    var headTask = domHeadTask();
    stampTurnSteps(items, headTask);  // 只取副作用（给这一页每一轮的最后一条助手盖 _steps，芯片才有归属）；
                            // 返回值刻意丢弃：尾组（在飞那一轮）的清单不在这一页里，不能覆盖 historyStepsTodos
    body.insertBefore(buildHistoryFragment(items), body.firstChild);
    renumberUserMid(body);
    noteHistoryWindow(items, page);
    // 视口锚定：新插了多少高度就把 scrollTop 补多少，用户看到的还是原来那一行，不会整屏跳走。
    body.scrollTop = body.scrollHeight - h0 + t0;
    dedupeRunningTraceHighlights();
    log('log', 'history', '前插更旧一页:', items.length, '条, 游标=', S._histOlderThan,
      '还有更旧:', S._histHasOlder);
  }

  /** renumberUserMid 前插后按 DOM 顺序重排 data-mid，并把计数器对齐到总数。
   *  为什么必须重排：editUserMessage 只认 data-mid 定位「我发的第几条」，而 mid 是渲染时 ++_msgDomIdx
   *  递增分配的 —— 前插的旧消息会拿到比屏上已有消息更小的编号，不重排则「改第 3 条」命中一条更旧的消息。
   *  计数器也要跟上：随后实时发的新气泡是接在底部的，编号必须比这一屏所有用户消息都大。 */
  function renumberUserMid(body) {
    var n = 0;
    (body.querySelectorAll('.tmsg.user[data-mid]') || []).forEach(function (node) {
      node.setAttribute('data-mid', ++n);
    });
    _msgDomIdx = n;
  }

  /** fillHistoryViewport 刷新后一页没铺满视口 → 补拉下一页，最多 HIST_FILL_MAX 页。
   *  没有它：短回答的会话在高分屏上会出现「上面大片空白 + 没有滚动条 ⇒ 用户根本没法上翻」。
   *  @param {number} [done] 已补拉的页数（递归计数，不暴露给调用方）
   *  @return {Promise<boolean>} 是否补拉过 */
  function fillHistoryViewport(done) {
    var pages = done || 0;
    var body = $('#chatBody');
    if (!body || !S._histHasOlder || S._histOlderLoading) return Promise.resolve(false);
    if (pages >= HIST_FILL_MAX) return Promise.resolve(false);
    if (body.scrollHeight > body.clientHeight + 1) return Promise.resolve(false); // 已铺满：交给上翻
    return loadOlderHistory().then(function (added) {
      if (!added) return false;
      return fillHistoryViewport(pages + 1);
    });
  }

  /** HIST_JUMP_MAX 「回到顶部」一路补拉最多几页。有界是刻意的：游标失灵时不许变成无限循环。 */
  var HIST_JUMP_MAX = 50;

  /** goHistoryTop 把更旧的页一路拉到底。
   *  两个调用点共用：① 回到顶部按钮（分页后「顶部」指整段会话的顶，不是当前页的顶）；
   *  ② e2e 里要把整段 DOM 拿来和实时侧比结构签名的场合。
   *  每前插一页，prependOlder 都会把 scrollTop 补偿回原处，所以这一串拉完之前画面不会跳。
   *  @return {Promise<boolean>} 是否至少补拉过一页 */
  function goHistoryTop() {
    var pages = 0;
    var step = function () {
      if (!S._histHasOlder || pages >= HIST_JUMP_MAX) return Promise.resolve(pages > 0);
      pages++;
      return loadOlderHistory().then(function (added) { return added ? step() : pages > 0; });
    };
    return step();
  }

  // e2e 测试 seam：把整段历史逐页拉到底，供「实时 vs 刷新」结构签名对齐类断言使用
  // （这类断言要拿整段 DOM 比，而分页后默认只画最新一页）。
  window.__loadAllHistoryForTest = goHistoryTop;

  /** __histPagingForTest 分页这一族的测试出口。
   *  为什么单开一个而不是复用 __mowen_test.getS()：这一族的判据长在「窗口切在哪、游标走到哪」，
   *  测试要能自己造一帧服务端信封喂进来重建（真实 DONE 帧的形状），也要能读到游标此刻的取值；
   *  两者都只有这一族自己的函数能给，隔着 S 读会读到第二个出处、把判据本身测没。 */
  window.__histPagingForTest = {
    loadOlderHistory: loadOlderHistory,
    goHistoryTop: goHistoryTop,
    fillHistoryViewport: fillHistoryViewport,
    historyPageUsable: historyPageUsable,
    /** historyPageIsMine 会话归属判据本体：上翻与整帧重建共用同一条，测试要能自己喂一帧信封点它。 */
    historyPageIsMine: historyPageIsMine,
    replaceHistoryWindow: replaceHistoryWindow,
    /** historyWindowIsForeign 「这一页与屏上那一段不是同一个会话」的判据本体：换员工/换会话/换完再翻
     *  页三条路都吃它。挂出来是为了让判据能被点名喂形状 —— 只从外面数 DOM 的话，「整屏换掉」到底是
     *  这条判据促成的、还是页首恰好等于会话首行碰上的，两者分不开。 */
    historyWindowIsForeign: historyWindowIsForeign,
    noteHistoryWindow: noteHistoryWindow,
    /** domHeadTask 屏上最旧一行的任务戳：半截轮识别的输入。不挂出来的话测试只能自己读 DOM 属性，
     *  那就变成「测试重算一遍判据」，而不是「页面交出的判据输入对不对」。 */
    domHeadTask: domHeadTask,
    renderHistory: renderHistory,
    /** pageSize 一页取多少行：测试拿它当「总数必须大于它」的前提，前提不成立就 fail-fast。 */
    pageSize: function () { return HIST_PAGE; },
    /** windowState 游标读数（只读快照，测试不许从这里写）。 */
    windowState: function () {
      return { olderThan: S._histOlderThan, hasOlder: S._histHasOlder, loading: !!S._histOlderLoading };
    }
  };
