  function loadHistory() {
    if (!S.worker) return Promise.resolve();
    var reqSession = S.sessionId;
    var reqWorker = S.worker.id;   // 请求发出时挂在谁身上：回包时若已换人，这一页就不属于这一屏了
    var gen = ++S._histGen;   // A6：请求世代号，仅最新请求的响应才允许渲染
    var url = API + '/' + S.worker.id + '/chat-history'
      + (reqSession ? '?sessionId=' + encodeURIComponent(reqSession) + '&limit=' + HIST_PAGE : '');
    log('log', 'history', '开始: worker=' + S.worker.id + ' session=' + (reqSession || '(空)'));
    return api('GET', url).then(function (page) {
      var list = (page && page.items) || [];
      log('log', 'history', 'API 返回:', list.length, '条消息, 页外还有更旧:', !!(page && page.hasOlder));
      // A6：陈旧响应守卫（同会话也可能乱序：先发出的少消息请求后返回会回退 DOM）
      if (gen !== S._histGen) {
        log('log', 'history', '陈旧响应丢弃: gen=' + gen + ' 当前=' + S._histGen);
        return;
      }
      // 防止跨会话陈旧响应：请求发出后若已切换到其它会话，丢弃本次渲染
      if (S.sessionId !== reqSession) {
        log('log', 'history', '跨会话响应丢弃: 请求=' + reqSession + ' 当前=' + S.sessionId);
        return;
      }
      // 跨 worker 丢弃：上面那条守卫拦不住它 —— 两个 worker 各有各的默认会话、标题也能重名，
      // 只有 worker.id 分得开「这一页是从谁的 URL 上取下来的」。
      if (!S.worker || S.worker.id !== reqWorker) {
        log('log', 'history', '跨 worker 响应丢弃: 请求=' + reqWorker + ' 当前=' + (S.worker && S.worker.id));
        return;
      }
      // 服务端在这页的信封里点名了会话，就照它说的判（判据与上翻共用，见 historyPageIsMine）。
      if (!historyPageIsMine(page)) return;
      renderHistory(list, page);
      // 分页刷新后补拉：一页没铺满视口时既没有滚动条、用户也就没法上翻（高分屏 + 短回答必现）。
      fillHistoryViewport();
      // 全局防御：history 里同一 session 的多个轨迹块若各自带 running 节点，只保留最后一个呼吸，
      // 避免 attachTraceRows 把旧轮次/溢出轮次的残留 running 节点分到其它消息里时同时高亮。
      dedupeRunningTraceHighlights();
      // 恢复本地提交消息（若 history 来自 DB 但新消息尚未落库，会出现短暂缺失）
      maybeRestorePendingSubmit();
      // 记录本次是否返回了非空数据（供安全网判断"空白是正常还是异常"）
      S._historyHadData = list.length > 0;
      // 安全网：如果 API 返回了数据但 DOM 仍为空，说明 renderMessage 可能静默失败
      var body = $('#chatBody');
      if (list.length > 0 && body.children.length === 0) {
        log('warn', 'history', 'API 返回', list.length, '条但 renderHistory 产出 0 个 DOM 节点 — 重渲染一次');
        body.innerHTML = '';
        renderHistory(list, page);
      }
    }).catch(function (e) {
      log('err', 'history', 'loadHistory 失败:', e && e.message);
    });
  }

  /** historyPageIsMine 服务端这一页点名的会话，是不是当前屏幕上这个会话。
   *  为什么单开一个函数而不是在两处各写一遍比对：上翻（loadOlderHistory）与整帧重建（historyPageUsable）
   *  吃的是同一份信封，判据必须同源 —— 抄成两份的话改一处另一处仍按旧口径渲染，而那正是「把别的会话画进来」。
   *  取值口径（三种「判不了」一律放行，不许顺手改成拦）：
   *   · 信封没带 sessionId ⇒ 放行：limit=0 的整段历史那条出口与老调用方本来就不点名会话；
   *     /chat-history 与三处内嵌帧从 2026-10-18 起在信封里必带它，所以真页面上这一条是活的。
   *   · 本地还没定下会话（首屏未选）⇒ 没有可比的身份，放行。
   *  @param {Object} page 服务端信封 {sessionId}
   *  @return {boolean} 这一页能不能进当前这一屏 */
  function historyPageIsMine(page) {
    if (!page || !page.sessionId || !S.sessionId) return true;
    if (page.sessionId !== S.sessionId) {
      log('warn', 'render', '这页属于会话 ' + page.sessionId + '，当前是 ' + S.sessionId + ' —— 丢弃');
      return false;
    }
    return true;
  }

  /** historyPageUsable 判断服务端送来的这一页/这一段能不能拿来替换窗口。
   *  取代旧的 historyCoversDom（把 DOM 里每条用户消息的正文拿去页里做子串查找）。
   *  换掉的原因不是那条判据写错了，而是分页让它**必然误拦**：尾页本来就不含更旧的行，
   *  「页里找不到屏上那句话」从「这帧是坏的」退化成了常态，一轮 DONE 会被判成丢消息而拒绝重建。
   *  两条真判据，任一不过就保留现屏（宁可少画一次重建，也不许把用户刚看到的答案抹掉）：
   *    ① 会话归属：页里点名的 sessionId 必须是当前会话。老注释记着的那两类事故
   *       （DONE 帧按错误/过期的 sessionId 取数、流式中截断）在分页口径下这一条直接拦得住，
   *       而且比子串比对准——它问的是「这页是不是这个会话的」，不是「这句话像不像」。
   *       判据本体住在 historyPageIsMine：上翻那一路也走它，两条不许各写一份。
   *    ② 新旧：页里最新一行的 seq 不得比窗口里已有的最新一行更旧。乱序/陈旧的帧
   *       替换会把刚流出来并落库的那轮抹掉（表现为答完一句话，那句话自己消失）。
   *  不带 page（整段历史那条路）返回 true：整段本身就是权威，没有窗口概念可判。
   *  @param {Object} [page] 服务端信封 {items, sessionId}
   *  @return {boolean} */
  function historyPageUsable(page) {
    if (!page) return true;
    var items = page.items || [];
    if (!items.length) return false;   // 空页不许替换：能走到这里说明屏上有东西，替换只会画空
    if (!historyPageIsMine(page)) return false;   // ① 会话归属（与上翻同一个出处）
    var pageMax = 0;
    items.forEach(function (m) { if (m && m.seq > pageMax) pageMax = m.seq; });
    var body = $('#chatBody'), domMax = 0;
    for (var i = 0; i < body.children.length; i++) {
      var s = +body.children[i].getAttribute('data-seq') || 0;
      if (s > domMax) domMax = s;
    }
    if (pageMax > 0 && domMax > 0 && pageMax < domMax) {
      log('warn', 'render', '整帧重建跳过：页最新 seq=' + pageMax + ' 比屏上 seq=' + domMax + ' 更旧，属陈旧帧');
      return false;
    }
    return true;
  }

  /** loadHistory 的统一安全调用（P1-2）：失败只进诊断缓冲，绝不污染控制台。
   *  ctx 仅用于标记调用点（net / render），便于按域过滤。
   *  收敛了原先 5 处重复的 loadHistory().catch(e => console.error(...)) 模式。 */
  function safeLoadHistory(ctx) {
    return loadHistory().catch(function (e) {
      log('err', ctx || 'history', 'loadHistory 失败:', e && e.message);
    });
  }

  // 全局去重呼吸节点：renderHistory 重建完所有消息后，只保留 DOM 顺序最后一个 running 节点的高亮。
  // 双保险作用：(1) 后端/录制器把旧节点置为 done 因故未生效时；(2) attachTraceRows 把旧轮次/溢出
  // 轮次的残留 running 节点分到不同 assistant 消息时，避免多个消息里同时出现呼吸节点。
  //
  // 空闲（!S.busy）时一枚都不留：库里的 status=1 行只服务「正在执行」这一个事实，
  // 任务停了/杀进程重启后这个主体已不存在，任何呼吸都是撒谎（启动清扫 settleStaleTraceRunning
  // 治数据，这里治「清扫跑之前/清扫漏网」的展示层）。运行中维持旧口径：仅最后一枚呼吸，
  // 与实时轨迹「至多一个节点在执行」的不变量对齐。
  function dedupeRunningTraceHighlights() {
    var nodes = document.querySelectorAll('#chatBody .trace-node-name.rf-trace-running');
    if (!nodes || nodes.length === 0) return;
    var keep = S.busy ? 1 : 0;
    for (var i = 0; i < nodes.length - keep; i++) {
      nodes[i].classList.remove('rf-trace-running');
    }
  }

  /** buildHistoryFragment 把一段消息行建成 DOM 片段。
   *  刷新整块重画（renderHistory）与上翻前插（prependOlder）共用这一份构建：
   *  轮次分隔、bundled 跳过、逐条渲染口径只要在这里分叉一次，上翻看到的就和刷新看到的不是同一套东西。
   *
   *  每一行都带上 data-seq（消息在会话内的序号）：这是「窗口边界」在 DOM 里唯一的落点 ——
   *  renderHistory 要靠它认出哪些行属于要替换的那一段、哪些是上翻前插进来的更旧的行。
   *  轮次分隔线跟它下面那条消息同一个 seq，否则切点会停在分隔线上，留下一条没有归属的孤线。
   *  同时带上 data-htask（所属任务）：页边界现在可以切在一轮中间，前插的那一页靠它认出
   *  「屏上最旧那行属于哪一轮」，才不会给同一轮盖出第二枚步骤收据（见 domHeadTask）。 */
  function buildHistoryFragment(list) {
    var fragment = document.createDocumentFragment();
    // 刷新渲染口径：同任务内的中间轮消息（assistant 工具调用 / tool 结果）已收进执行轨迹节点，
    // 后端打 bundled 标记，这里跳过，避免非正文内容既挂节点下、又作为独立气泡重复出现。
    (list || []).forEach(function (m) {
      if (m.bundled) return;
      // 刷新渲染按轮对齐实时：带 traceRows 且 round>1 的 assistant 前插入「第 N / M 轮」分隔，
      // 与运行期 roundSep 同构（实时在下一轮 node_run 前下发）。round=0（历史数据）不插入，保持原单块。
      if (m.role === 'assistant' && m.traceRows && m.round && m.round > 1) {
        fragment.appendChild(stampSeq(buildRoundSep(m.round, m.roundTotal), m.seq, m.taskId));
      }
      fragment.appendChild(stampSeq(renderMessage(m), m.seq, m.taskId));
    });
    return fragment;
  }

  /** stampSeq 给一行 DOM 写上它所属消息的 seq，外加所属**任务**的 data-htask。
   *  写不上（返回值不是元素）就原样返回：少了 seq 戳只是这一行不参与窗口切分，少了 htask 戳只是
   *  这一行不参与「半截轮」识别，都不能因为盖不上戳就把整行丢掉。
   *  任务戳单开一个属性而不复用 data-task-id：后者是「用户气泡按任务幂等去重」的键，
   *  只该挂在用户自己发的消息行上；给每一行历史都盖上它，会凭空扩大去重表的命中集合。
   *  分页这一族只要知道「这一行属于哪一轮」，所以给它自己的属性。 */
  function stampSeq(node, seq, taskId) {
    if (!node || typeof node.setAttribute !== 'function') return node;
    if (seq > 0) node.setAttribute('data-seq', seq);
    if (taskId) node.setAttribute('data-htask', taskId);
    return node;
  }

  /** replaceHistoryWindow 只换掉「窗口那一段」，窗口以上的更旧行原地保留。
   *  切点 = 从头数第一个不属于更旧段的行；它和它之后的全部删掉，新页接在切点处。
   *  判据是「seq>0 且 seq<页首」，所以三种形状都会自动落对：
   *    · DOM 为空（刷新首屏）→ 切点=0，等价于追加；
   *    · list 是整段历史（min=0，没有分页）→ 没有任何行算「更旧」，切点=0 → 整块清空，与旧行为逐字一致；
   *    · DOM = 更旧若干行 + 窗口行 + 未落库的流式气泡 → 切点停在第一个窗口行，
   *      流式气泡（没有 data-seq）一并删掉，由新页里那条已落库的行替上，不会重复。
   *  ⚠ 上面那句「seq<页首」只在**同一个会话内**成立：seq 是会话内序号，跨会话比它会把上一个会话
   *  留在屏上的行认成自己人（见 historyWindowIsForeign）。所以 wholeScreen=true（要画进来的这一页
   *  属于另一个会话）时切点强制为 0 —— 整屏换掉，一行都不留。
   *  @param {Element} body 聊天区容器
   *  @param {Array} list 本次要渲染的行（服务端已按 seq 升序）
   *  @param {DocumentFragment} fragment list 建好的 DOM
   *  @param {boolean} [wholeScreen] 外来会话的一页进来：先把整屏清掉再追加 */
  function replaceHistoryWindow(body, list, fragment, wholeScreen) {
    var min = 0;
    (list || []).forEach(function (m) {
      if (m && m.seq > 0 && (min === 0 || m.seq < min)) min = m.seq;
    });
    var kids = body.children, cut = wholeScreen ? 0 : kids.length;
    for (var i = 0; !wholeScreen && i < kids.length; i++) {
      var s = +kids[i].getAttribute('data-seq') || 0;
      if (!(min > 0 && s > 0 && s < min)) { cut = i; break; }
    }
    while (body.children.length > cut) body.removeChild(body.lastChild);
    body.appendChild(fragment);
  }

  /** renderHistory 用服务端给的这一段重建聊天区。page 是信封 {items, olderThan, hasOlder, sessionId}，
   *  只有分页路径会带它；整段历史那几条路径不传 page ⇒ 没有更旧的，且窗口切点自动落到 0（整块重画）。
   *
   *  为什么不再是「innerHTML 清空 + 整块重建」：分页后屏上可能挂着上翻前插进来的**更旧的行**，
   *  它们不在这一页里。一轮结束的 DONE 帧每次都要重建窗口，如果连上面那段一起抹掉，
   *  用户刚翻上去看的内容会在任务收尾那一刻凭空消失（而重画本身看不出问题——底部看着是对的）。
   *  所以这里只替换窗口那一段，见 replaceHistoryWindow。 */
  function renderHistory(list, page) {
    var body = $('#chatBody');
    _msgDomIdx = 0;  // 历史重建：先归零，片段内的 data-mid 从 1 起；保留段插回后由 renumberUserMid 整屏重排
    var prevOlder = !!S._histHasOlder;   // 「屏顶之上还有没有更旧的」在这次重建之前的唯一读数
    // 每轮最后一条助手消息盖上本轮的 todo 清单，芯片才有归属；无清单的轮次不盖（也就不显示）。
    // 顺带把尾组那一张存进 historyStepsTodos：运行中进度条的步骤段在重连重放不到 todo_write
    // 帧时靠它兜底（见 pillStepTodos 上面那条注释）。
    setHistorySteps(stampTurnSteps(list));   // 每次整体重算：尾组没有清单就交回 null，不增量合并
    // 离屏构建所有消息节点后一次性替换，避免逐条 appendChild 导致的闪烁
    var fragment = buildHistoryFragment(list);
    // 外来会话的一页进来 ⇒ 整屏换掉。实参要在替换之前算：noteHistoryWindow 一跑，
    // 「屏上这一段属于哪个会话」就被这一页覆盖了，判据就永远说自己不是外来的。
    replaceHistoryWindow(body, list, fragment, historyWindowIsForeign(page));
    renumberUserMid(body);   // data-mid 必须按整屏顺序重排：editUserMessage 认的是「我发的第几条」
    noteHistoryWindow(list, page, prevOlder); // 游标在替换**之后**记：它读的是整屏的顶，而顶要到这儿才定
    log('log', 'render', 'renderHistory: 渲染', (list || []).length, '条消息, DOM子节点数:', body.children.length);
    // 全局去重呼吸节点：只保留最后一个 running 节点高亮，防止分块渲染后多个旧节点同时呼吸。
    dedupeRunningTraceHighlights();
    ChatScroll.scroll(true);  // 历史加载强制到底
    // 恢复本地提交消息（若 history 来自 DB 但新消息尚未落库，会出现短暂缺失）
    maybeRestorePendingSubmit();
    // 聊天区刚被整块重建：上一条 live 助手消息（连同挂在它里面的实时轨迹）已脱离文档。
    // 若此时仍有 run 在飞，必须显式作废，否则两处连锁哑故障：
    //   ① S.live 仍指向孤儿节点 —— 后续 delta 全写进看不见的地方，流式输出整段消失；
    //   ② Trace 因 liveReady() 为假改走 pending 缓冲，而下一次 round 帧的 finish() 会把
    //      这批缓冲按「上一轮已结束」清空 —— 本轮轨迹永久丢失，只有刷新才恢复
    //      （刷新走 traceRows→buildFromRows 只读重建，与 live 挂载无关）。
    // invalidateLive 与 finish 的区别就是**保留**缓冲；缓冲非空时立即重挂，让轨迹当场回来。
    if (S.busy && window.Trace && Trace.invalidateLive) {
      Trace.invalidateLive();
      S.live = null;
      S._liveMountLost = true;
      if (Trace.hasPending && Trace.hasPending()) openRoundMessage();
    }
  }
  // e2e 测试 seam：verify_trace.js 用它在真实浏览器里断言「刷新按轮渲染」与实时对齐。
  // 仅暴露只读的 renderHistory 引用，无副作用；非临时钩子，保留以保证该回归可测。
  window.__renderHistoryForTest = renderHistory;

  /** 在 reset→history 周期后检查：本地提交的用户消息是否被服务端 history 遗漏，若是则补回。 */
  function maybeRestorePendingSubmit() {
    if (!S._pendingSubmit) return;
    // 仅当暂存消息属于当前会话时才恢复；切到其它会话（含新建空会话）时丢弃，
    // 否则会把上一会话刚发送的消息泄漏进新会话的聊天体（表现为新建会话后残留上一条消息）。
    if (S._pendingSubmit.sessionId && S._pendingSubmit.sessionId !== S.sessionId) {
      S._pendingSubmit = null;
      return;
    }
    var body = $('#chatBody');
    var pendingText = (S._pendingSubmit.content || '').trim();
    if (!pendingText) { S._pendingSubmit = null; return; }
    // 检查当前 DOM 中是否已有用户气泡（history 可能已包含）。
    // 双向子串匹配：历史版本可能被归一化/截断，取较短串在较长串中查找。
    var bubbles = body.querySelectorAll('.tmsg.user .bubble');
    for (var i = 0; i < bubbles.length; i++) {
      var bt = (bubbles[i].textContent || '').trim();
      var shorter = pendingText.length <= bt.length ? pendingText : bt;
      var longer = pendingText.length <= bt.length ? bt : pendingText;
      if (longer.indexOf(shorter) >= 0 || shorter.length > 20 && longer.indexOf(shorter.slice(0, 20)) >= 0) {
        S._pendingSubmit = null;  // 已在 history 中，无需恢复
        return;
      }
    }
    // 未找到 — 用暂存数据重新渲染。锚点保留：服务端落库这条之前，重建后仍能补回；
    // 落库后上面那段 `.tmsg.user` 扫描命中即自动作废，所以一轮重建只会长出一个气泡。
    var ps = S._pendingSubmit;
    S._pendingSubmit = null;
    // 必须走 renderUserBubble：它把 role 写死成 'user'。暂存对象本身不带 role，直接喂给
    // renderUserMessageLocal → renderMessage 会命中 `m.role || 'assistant'` 默认值，
    // 于是「我刚发的那句话」被画成助手气泡（且因为回写的暂存不带 role，每重建一次就多一条）。
    // isLocal=true 保留暂存锚点：服务端还没落库这条消息时，后续任意次重建都能补回来。
    renderUserBubble(ps, true);
  }

  function renderMessage(m) {
    var role = m.role || 'assistant';
    if (role === 'tool') {
      return toolCardFromMessage(m);
    }
    // 微信客户消息（微信自动回复，source=wechat）：客户发来的话作为用户消息落库渲染，
    // 不能被误读成「我自己发的」——绿色系气泡 + 「微信客户」标签 + 客户昵称。
    var isWxMsg = (role === 'user' && m.source === 'wechat');
    var wrap = el('div', 'tmsg ' + role + (isWxMsg ? ' wx-msg' : ''));
    // 用户消息分配唯一 DOM 索引（供 editUserMessage 精确定位）；微信客户消息非本人所发，不可编辑，不分配
    var mid = 0;
    if (role === 'user' && !isWxMsg) { mid = ++_msgDomIdx; wrap.setAttribute('data-mid', mid); }
    // 用户气泡按任务幂等去重：history 重建（m.taskId 来自 messages.task_id）与 SSE user_msg 帧（m.taskId 来自 tasks.id）
    // 共用同一 taskId，前端据此去重，覆盖纯文本 / 图片 / 附件等所有内容形态（区别于脆弱的 textContent 子串匹配）。
    if (role === 'user' && !isWxMsg && m.taskId) { wrap.setAttribute('data-task-id', m.taskId); }
    // 发送方头像：助手/系统显示在左侧（头像+名称），用户显示在右侧（仅头像，用强调色区分）
    var wxName = m.sourceName || '微信客户'; // 头像首字母与标签后的名字取客户昵称，tag 本身已表明来源
    var name = isWxMsg ? wxName : roleLabel(role);
    var who = el('div', 'who');
    // 头像：首字母圆角方块；用户用强调色，微信客户用来源色，助手/其它保持绿色
    var avatarClass = 'who-avatar wx-avatar wx-avatar-sm' +
      (isWxMsg ? ' wx-cust-avatar' : (role === 'user' ? ' user-avatar' : ''));
    var avatar = el('span', avatarClass, name.charAt(0).toUpperCase());
    if (isWxMsg) {
      who.appendChild(avatar);
      who.appendChild(el('span', 'msg-src-tag wx-src-tag', '微信客户'));
      who.appendChild(document.createTextNode(' ' + wxName));
    } else if (role === 'user') {
      who.appendChild(avatar);
    } else {
      who.appendChild(avatar);
      who.appendChild(document.createTextNode(' ' + name));
    }
    wrap.appendChild(who);
    // 历史回看：本轮执行轨迹渲染为只读折叠块，置于回复内容之前，与运行期实时轨迹同构。
    // 优先用 chat_events 持久化轨迹行（traceRows：含节点名 name / 执行 guid / 状态 / 输出 parentId 关联）；
    // 回退到旧 messages.trace JSON（历史数据兼容）。二者结构不同，但都重建为「节点行 + 节点下挂输出」。
    var traceHasReasoning = false; // 轨迹行（chat_events）是否已承载本轮推理（避免正文重复渲染）
    if (role === 'assistant' && window.Trace) {
      var tb = null;
      if (m.traceRows && window.Trace.buildFromRows) {
        tb = window.Trace.buildFromRows(m.traceRows);
        for (var ti = 0; ti < m.traceRows.length; ti++) {
          if (m.traceRows[ti] && m.traceRows[ti].reasoning) { traceHasReasoning = true; break; }
        }
      } else if (m.trace && window.Trace.buildReadonly) {
        tb = window.Trace.buildReadonly(m.trace);
      }
      if (tb) wrap.appendChild(tb);
    }
    if (role === 'user' && m.kind === 'submit') {
      // submit 标签挂到气泡内 meta 行
    }
    // 本轮执行轨迹已承载工具调用 / 工具结果（挂在节点名下），正文不再重复渲染工具占位与工具卡片
    var hasTrace = !!(m.traceRows || m.trace);
    // 每一轮（含中间轮）的助手气泡保留该轮自身的最终答复文本——这与运行期实时轨迹对齐：
    // 实时渲染中每一轮也会在其气泡里显示本轮回复，刷新只是把同样的「气泡 + 节点下产出」重建出来，
    // 不重复进气泡的仅是工具占位 / 工具卡片（已在节点下），而非本轮的对话回复本身。
    var body0 = normalizeContent(m.content) || ((m.tool_calls && m.tool_calls.length && !hasTrace) ? '（请求调用工具）' : '');
    // 推理过程：折叠行显示（默认纯文本，点击展开）。若本轮执行轨迹行已带 reasoning（chat_events 持久化，
    // 已挂在「模型思考」节点名下），则不再于正文重复渲染一行 —— 推理只出现在节点里。
    if (m.reasoning_content && !traceHasReasoning) {
      var rtext = m.reasoning_content;
      var rpreview = reasonPreview(rtext);
      var rcard = el('div', 'toolcard reasoning-card');
      var rth = el('div', 'th');
      rth.appendChild(el('span', 'tname', '推理'));
      rcard.appendChild(rth);
      var rbody = el('div', 'rtext');
      rbody.textContent = rtext;
      rcard.appendChild(rbody);
      wrap.appendChild(buildCollapsibleInline('推理 ' + rpreview, rcard, 'reasoning'));
    }
    if (body0) {
      var bubble = el('div', 'bubble');
      // 用户消息：图片渲染在气泡内部文字上方
      if (role === 'user' && m.images && m.images.length) {
        var gal = el('div', 'msg-imgs');
        m.images.forEach(function (im) {
          var a = el('img', 'msg-img');
          a.src = im.url; a.alt = im.name || '';
          a.addEventListener('click', function () { window.open(im.url, '_blank'); });
          gal.appendChild(a);
        });
        bubble.appendChild(gal);
      }
      // 用户消息：非图片文件附件（HTML、文本等）渲染为文件 chip
      if (role === 'user' && m.attachments && m.attachments.length) {
        var fileChips = el('div', 'msg-file-chips');
        m.attachments.forEach(function (att) {
          if (att.kind === 'image') return; // 图片已在上方渲染
          var chip = el('span', 'msg-file-chip');
          chip.title = att.name || '';
          // 文件图标 SVG
          var ico = el('span', 'msg-file-ico');
          ico.innerHTML = '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>';
          chip.appendChild(ico);
          // 文件名（可点击打开）
          var nameEl = el('span', 'msg-file-name', att.name || '文件');
          var isHttpU = typeof att.url === 'string' && /^https?:\/\//i.test(att.url);
          var sameOriginU = false;
          if (isHttpU) { try { sameOriginU = new URL(att.url, location.href).host === location.host; } catch (e) {} }
          var localU = (att.url && (sameOriginU || /^\//.test(att.url))) ? att.url : '';
          if (localU) {
            // 本应用内的文件（/uploads/xxx 或同域地址）：点一下在资源管理器打开所在目录，不在浏览器打开。
            var spanU = el('span', 'msg-file-link');
            spanU.setAttribute('role', 'button');
            spanU.addEventListener('click', function (e) {
              e.preventDefault();
              if (!S.worker) return;
              api('POST', API + '/' + S.worker.id + '/files/open', { url: localU }).catch(function (err) {
                if (typeof toast === 'function') toast((err && err.message) || '打开文件夹失败', 'err');
              });
            });
            spanU.appendChild(nameEl);
            chip.appendChild(spanU);
          } else if (att.url) {
            // 真正的外链：新标签打开。
            var link = el('a', 'msg-file-link');
            link.href = att.url; link.target = '_blank'; link.rel = 'noopener'; link.appendChild(nameEl);
            chip.appendChild(link);
          } else {
            chip.appendChild(nameEl);
          }
          fileChips.appendChild(chip);
        });
        if (fileChips.children.length > 0) bubble.appendChild(fileChips);
      }
      if (role === 'user' && !isWxMsg) {
        // 用户自己发的消息：原样显示「我发的数据」——不过 md() 渲染。
        // 否则 # 标题 / *强调* / `代码` 等会被 markdown 解析器改写成样式，用户会误以为
        // 内容被改、不是自己发的原文（需求：「应该渲染成我发的数据」）。
        // createTextNode 天然防 XSS；多行文本由 .bubble 的 white-space:pre-wrap 保留换行。
        bubble.style.whiteSpace = 'pre-wrap';
        bubble.appendChild(document.createTextNode(body0));
      } else {
        // 不能把 md() 的产物「读回整串再拼回去」：那会把上面刚挂好的附件芯片重解析一遍，
        // 芯片上挂的 click 监听器跟着没了（本地文件那枚「打开文件夹」的监听器就是这么丢的）。
        // 先让 md() 的产物落进一枚临时容器，再把节点整批搬进气泡。
        var htmlBox = document.createElement('div');
        htmlBox.innerHTML = md(body0);
        while (htmlBox.firstChild) { bubble.appendChild(htmlBox.firstChild); }
      }
      // 用户消息：气泡下方右侧显示时间戳 + 复制/编辑图标
      if (role === 'user') {
        var meta = el('div', 'msg-meta');
        if (m.createdAt) {
          var ts = el('span', 'msg-time', fmtShortTime(m.createdAt));
          meta.appendChild(ts);
        }
        var copyBtn = el('span', 'msg-action');
        copyBtn.innerHTML = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>';
        copyBtn.title = '复制';
        copyBtn.style.position = 'relative';
        copyBtn.addEventListener('click', function () {
          // 含图片时同时复制 text/plain + image/png，粘贴可还原
          copyMessageWithImages(body0, m.images || [], copyBtn);
        });
        meta.appendChild(copyBtn);
        // 微信客户消息不给「编辑」入口：它不是用户敲的，改它会把客户原话伪造成用户新需求。
        if (!isWxMsg) {
          var editBtn = el('span', 'msg-action');
          editBtn.innerHTML = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.828 2.828 0 114 4L7.5 20.5 2 22l1.5-5.5L17 3z"/></svg>';
          editBtn.title = '编辑';
          editBtn.addEventListener('click', function () { editUserMessage(mid, body0, (m.images || []).slice(), (m.attachments || []).slice()); });
          meta.appendChild(editBtn);
        }
      }
      wrap.appendChild(bubble);
      // notice 消息：若 content 包含换行（首行=摘要，后续行=detail），渲染为紧凑行内可展开（tool-inline-row 风格）
      if (role === 'notice' && body0 && body0.indexOf('\n') >= 0) {
        var lines = body0.split('\n');
        var summary = lines[0];
        var detailText = lines.slice(1).join('\n').trim();
        var detailPanel = el('div', 'tool-panel notice-panel');
        detailPanel.appendChild(el('pre', 'notice-detail', esc(detailText)));
        var inlineNotice = buildCollapsibleInline(summary, detailPanel, 'notice');
        // 替换默认图标为警告图标
        var nIconEl = inlineNotice.querySelector('.tool-icon');
        if (nIconEl) nIconEl.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>';
        bubble.textContent = '';
        bubble.appendChild(inlineNotice);
      }
      if (role === 'user' && meta) {
        wrap.appendChild(meta);
      }
    }
    if (m.tool_calls && m.tool_calls.length && !hasTrace) {
      appendToolCallCards(wrap, m.tool_calls);
    }
    // 助手气泡尾部：本轮步骤进度芯片（由 stampTurnSteps 盖在整轮最后一条助手消息上）
    // 与工作区改动芯片（files_json 只挂在产生答复的那条上）。都没有就不建行。
    if (role === 'assistant') {
      var foot = buildTurnFoot(m);
      if (foot) wrap.appendChild(foot);
    }
    return wrap;
  }

  /** 统计 todo_write 参数里的任务项数（解析失败返回 0）。 */
  function countTodos(argsStr) {
    try {
      var o = JSON.parse(argsStr);
      if (o && Array.isArray(o.todos)) return o.todos.length;
      if (o && Array.isArray(o.arguments) && o.arguments[0] && Array.isArray(o.arguments[0].todos)) {
        return o.arguments[0].todos.length;
      }
    } catch (e) {}
    return 0;
  }

  /**
   * todo_write 是「任务清单」工具：完整清单已由步骤芯片（本轮脚部）与输入框上方的步骤段承载，
   * 不应再把整张 todos JSON 当成模型回复刷进聊天区（否则看起来像「模型把我的规划内容当回复吐出来了」）。
   * 聊天区只给一行极简提示，点击展开也只说明去看芯片，避免污染对话流。
   */
  function appendTodoWriteCard(wrap, argsStr) {
    var n = countTodos(argsStr);
    var card = el('div', 'toolcard');
    var th = el('div', 'th');
    th.appendChild(el('span', 'tname', 'todo_write'));
    card.appendChild(th);
    card.appendChild(el('div', 'ttext', '已规划 ' + n + ' 项任务 · 完整清单见本轮脚部的「步骤」芯片'));
    wrap.appendChild(buildCollapsibleInline('已规划 ' + n + ' 项任务', card, 'todo_write'));
  }

  /** 为本轮请求的工具调用渲染折叠行（默认纯文本，点击展开卡片）。 */
  function appendToolCallCards(wrap, toolCalls) {
    toolCalls.forEach(function (tc) {
      var fn = tc['function'] || {};
      var name = fn.name || tc.name || 'tool';
      var argsStr = fn.arguments || '';
      // todo_write 走极简渲染（见 appendTodoWriteCard），不把完整 todos JSON 刷进聊天区
      if (name === 'todo_write') { appendTodoWriteCard(wrap, argsStr); return; }
      // 生成摘要文本
      var summary = buildToolSummary(name, argsStr);
      var fullCard = buildToolCard(name, argsStr, null, '调用');
      wrap.appendChild(buildCollapsibleInline(summary, fullCard, name));
    });
  }

  /** 从 tool 结果消息生成折叠行（默认纯文本，点击展开卡片）。 */
  function toolCardFromMessage(m) {
    var name = m.name || 'tool';
    var raw = m.content || '';
    var status = '成功';
    var statusClass = 'ok';
    // 尝试判断失败
    if (raw && (raw.toLowerCase().includes('error') || raw.toLowerCase().includes('fail') || raw.toLowerCase().includes('异常'))) {
      status = '失败'; statusClass = 'fail';
    }
    var summary = buildToolSummary(name, raw);
    var fullCard = buildToolCard(name, raw, status, '结果', statusClass);
    return buildCollapsibleInline(summary, fullCard, name);
  }

  /** 生成工具调用的单行摘要文本。 */
  function buildToolSummary(name, content) {
    // 与推理摘要共用同一截断原语：实时 toolInlineSummary 与刷新侧 buildFromRows 都经这里。
    var preview = collapsePreview(content || '');
    var label = name === 'Bash' || name === 'bash' || name === 'shell' ? '已运行' : (name + '');
    return label + ' ' + preview;
  }

  /** collapsePreview 摘要截断的原语（≤120 字，先折叠空白再截断）。 */
  function collapsePreview(text) {
    var t = String(text == null ? '' : text).replace(/\s+/g, ' ').trim();
    return t.length > 120 ? t.slice(0, 117) + '...' : t;
  }

  /** reasonPreview 推理折叠行摘要的唯一口径。
   *  实时 onReasoning 标签 / trace.js buildReasoningInline / 正文推理卡三处必须同一函数，
   *  否则同一段思维链在流式期与刷新后读出两个不同的摘要（D3 分歧）。 */
  function reasonPreview(text) { return collapsePreview(text); }

  /** buildToolCallCard 工具折叠卡的展开体——实时（tool_start 半成品 / tool_end 成品）与
   *  刷新重建（trace_output 的 _tv 信封 tool 段）三方的唯一出处。形态约定：
   *    running=true ⇒ class 无 ok/fail、tstate「执行中…」、只挂参数；
   *    成品 ⇒ class 'toolcard ok|fail'、tstate「完成/失败 · ms」、挂结果 pre。
   *  ok 判据取 `=== false`（缺字段=成功），与后端 recorder「帧缺 ok 不落 false」的三态对齐。 */
  function buildToolCallCard(t) {
    var name = t.name || 'tool';
    var failed = !t.running && t.ok === false;
    var card = el('div', 'toolcard' + (t.running ? '' : failed ? ' fail' : ' ok'));
    var th = el('div', 'th');
    th.appendChild(el('span', 'tname', name));
    th.appendChild(el('span', 'tstate',
      t.running ? '执行中…' : (failed ? '失败' : '完成') + (t.ms ? ' · ' + t.ms + 'ms' : '')));
    card.appendChild(th);
    // todo_write 参数即完整 todos JSON，已由步骤芯片与输入框上方的步骤段展示，聊天区不展开刷屏（仍显示结果行）。
    if (t.args && name !== 'todo_write') card.appendChild(pre('targs', t.args));
    if (!t.running) card.appendChild(pre(null, t.output || ''));
    return card;
  }

  /** toolInlineSummary 折叠行摘要文案：执行中预览参数、完成后预览结果（两处先后替换，与旧实时口径一致）。 */
  function toolInlineSummary(t) {
    var name = t.name || 'tool';
    return buildToolSummary(name, t.running ? (t.args || name) : (t.output || ''));
  }

  /** buildToolCallInline 一次工具调用的折叠行（摘要行 + 展开卡片）。
   *  导出给 trace.js buildFromRows（经 window.__buildToolCallInline 接缝）做刷新侧重建：
   *  「实时渲染流与刷新渲染流一致」靠的就是两边走同一个函数，而不是各自模仿对方的 DOM。 */
  function buildToolCallInline(t) {
    return buildCollapsibleInline(toolInlineSummary(t), buildToolCallCard(t), t.name || 'tool');
  }
  window.__buildToolCallInline = buildToolCallInline;
  window.__reasonPreview = reasonPreview;

  /** 构建完整的工具卡片 DOM（展开态）。 */
  function buildToolCard(name, content, status, stateLabel, statusClass) {
    statusClass = statusClass || (status ? 'ok' : '');
    var card = el('div', 'toolcard' + (statusClass ? ' ' + statusClass : ''));
    var th = el('div', 'th');
    th.appendChild(el('span', 'tname', name));
    if (stateLabel) th.appendChild(el('span', 'tstate', stateLabel));
    if (status) {
      var st = el('span', 'tstatus', status);
      st.style.marginLeft = 'auto';
      st.style.color = statusClass === 'fail' ? '#F0A8A5' : '#8FCB7A';
      th.appendChild(st);
    }
    card.appendChild(th);
    // 内容区
    var json = tryParseJson(content);
    var body;
    if (json !== null) {
      body = el('pre', 'tjson');
      body.textContent = JSON.stringify(json, null, 2);
    } else {
      body = pre(null, content);
    }
    card.appendChild(body);
    return card;
  }

  /** 构建折叠行组件：极简模式 —— 左侧箭头与「执行工具」轨迹行头同款（折叠朝右 ▶ / 展开旋转 90° 朝下 ▼），
   *  默认收起只显示摘要行，点击切换展开/收起；复制按钮 hover 显示。 */
  function buildCollapsibleInline(summaryText, fullCardEl, typeName) {
    var wrapper = el('div', 'tool-inline');
    // 摘要行
    var row = el('div', 'tool-inline-row');
    // 展开箭头：置于行首（与轨迹行头 .trace-caret 同款样式与旋转行为）
    var expander = el('button', 'tool-expand');
    expander.innerHTML = CARET_SVG;
    expander.title = '展开';
    var icon = el('span', 'tool-icon');
    icon.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="2"/><path d="M9 12h6"/></svg>';
    var label = el('span', 'tool-label', summaryText);
    // 复制按钮：复制完整内容（摘要 + 展开后的详细文本/JSON）
    var copyBtn = el('button', 'tool-copy');
    copyBtn.innerHTML = '<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>';
    copyBtn.title = '复制';
    copyBtn.addEventListener('click', function (e) {
      e.stopPropagation();
      var detailText = fullCardEl && fullCardEl.textContent ? fullCardEl.textContent : '';
      var fullText = detailText ? (summaryText + '\n\n' + detailText) : summaryText;
      copyTextWithHint(fullText, copyBtn);
    });
    row.appendChild(expander);
    row.appendChild(icon);
    row.appendChild(label);
    row.appendChild(copyBtn);
    // 展开内容
    var panel = el('div', 'tool-panel');
    panel.style.display = 'none';
    panel.appendChild(fullCardEl);
    wrapper.appendChild(row);
    wrapper.appendChild(panel);
    // 点击切换
    row.addEventListener('click', function (e) {
      e.stopPropagation();
      var visible = panel.style.display !== 'none';
      panel.style.display = visible ? 'none' : '';
      wrapper.classList.toggle('expanded', !visible);
      expander.title = visible ? '展开' : '收起';
      expander.style.transform = visible ? '' : 'rotate(90deg)';
    });
    return wrapper;
  }

  /** 复制文本到剪贴板（含 execCommand 降级），并在按钮上方显示气泡提示。 */
  function copyTextWithHint(text, btn) {
    var ok = function () { showCopyTip(btn, '已复制'); };
    var fail = function () { showCopyTip(btn, '复制失败'); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(ok, function () {
        // 降级路径
        if (legacyCopy(text)) ok(); else fail();
      });
      return;
    }
    if (legacyCopy(text)) ok(); else fail();
  }

  /** 在按钮上方显示一个临时气泡提示（复制 tips），1.2s 后自动消失。 */
  function showCopyTip(btn, text) {
    if (!btn) return;
    var old = btn.querySelector('.copy-tip');
    if (old) old.parentNode.removeChild(old);
    var tip = el('span', 'copy-tip', text);
    btn.appendChild(tip);
    if (btn._tipTimer) clearTimeout(btn._tipTimer);
    btn._tipTimer = setTimeout(function () {
      if (tip.parentNode) tip.parentNode.removeChild(tip);
    }, 1200);
  }

  function legacyCopy(text) {
    try {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.top = '-1000px';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      var ok = document.execCommand('copy');
      document.body.removeChild(ta);
      return !!ok;
    } catch (e) { return false; }
  }

  /** 安全解析 JSON，失败返回 null。 */
  function tryParseJson(s) {
    if (typeof s !== 'string') return null;
    s = s.trim();
    if (!s || (s[0] !== '{' && s[0] !== '[')) return null;
    try { return JSON.parse(s); } catch (e) { return null; }
  }

  function pre(cls, text) {
    var p = el('pre', cls);
    p.textContent = String(text === undefined || text === null ? '' : text);
    return p;
  }

  function roleLabel(role) {
    if (role === 'user') return '我';
    if (role === 'assistant') return assistantName();
    if (role === 'notice') return '系统提示';
    if (role === 'error') return '错误';
    if (role === 'system') return 'system';
    return role;
  }

  /** 助手消息的发送者名：优先用当前 worker 名称，未选中时回退「AI」。 */
  function assistantName() {
    if (S.worker && (S.worker.name || S.worker.id)) return S.worker.name || S.worker.id;
    return 'AI';
  }

  // ---- Mermaid：优先用 vendor/mermaid.min.js（真 dagre 分层 + Brandes-Köpf 坐标），
  // 失败回落到下面的内置手写布局。
  //
  // 为什么要两条轨：md() 是同步返回 HTML 字符串的，而 mermaid.render 是异步的，所以
  // 先就地塞入手写 SVG 占位（保证「图一定在、且立刻可见」），再由 MutationObserver 把
  // .md-mermaid[data-mm] 异步替换成 mermaid 的产物。这样 3.5MB 的库只在页面真的出现
  // mermaid 代码块时才注入、且只注入一次；离线/加载失败/图语法超纲时占位图仍在，
  // 不会塌成空白。流式渲染每来一帧就重建一次 DOM，所以升级排程带一个静默期（MM_QUIET_MS），
  // 并跳过已被下一帧顶替掉的节点：一段流中的 mermaid 只按最终源码排版一次。
  // id 用单调递增序号而不是数组下标：MM_BY_ID 会淘汰最旧的条目，下标一旦平移，
  // DOM 里残留的 data-mm 就会指向别的图（把 A 图画在 B 块上）。
  var MM_IDX = Object.create(null), MM_BY_ID = Object.create(null), MM_SVG = Object.create(null);
  var MM_FAIL = Object.create(null), MM_WAIT = Object.create(null);
  var MM_NEXT = 0, MM_OLDEST = 1, MM_SEQ = 0, MM_LIB = null, MM_DEAD = false;
  var MM_TIMER = null;
  var MM_QUIET_MS = 400, MM_MAX_SRC = 400;

  // 三个映射都以模型输出的源码字符串为键，必须用无原型对象：否则源码恰好是
  // 'toString' / 'constructor' 时会命中原型上的函数，下游 +idx 变 NaN，图就悄悄不升级。
  function mmRemember(src) {
    var id = MM_IDX[src];
    if (id !== undefined) return id;
    id = ++MM_NEXT;
    MM_IDX[src] = id; MM_BY_ID[id] = src;
    if (MM_NEXT - MM_OLDEST >= MM_MAX_SRC) mmForget();
    return id;
  }

  // 流式渲染每来一帧都会登记一条「更长一截」的新源码，几百 token 就是几百条字符串。
  // 不封顶的话一个会话翻几页长回答就能攒下几十 MB 的死源码，所以只保留最新一半。
  function mmForget() {
    var cut = MM_NEXT - (MM_MAX_SRC >> 1);
    for (var id = MM_OLDEST; id < cut; id++) {
      var s = MM_BY_ID[id];
      if (s === undefined) continue;
      delete MM_BY_ID[id]; delete MM_IDX[s]; delete MM_SVG[s]; delete MM_FAIL[s]; delete MM_WAIT[id];
    }
    MM_OLDEST = cut;
  }

  function mmLoadLib() {
    if (MM_LIB) return MM_LIB;
    MM_LIB = new Promise(function (resolve, reject) {
      var s = document.createElement('script');
      s.src = 'vendor/mermaid.min.js?v=20260921v1';
      s.onload = function () {
        try {
          // securityLevel 用默认的 strict：气泡里的 mermaid 源码来自模型输出，
          // loose 会让 htmlLabels 走 innerHTML，等于给提示注入开了一条 XSS 通道。
          window.mermaid.initialize({
            startOnLoad: false,
            theme: 'base',
            flowchart: { nodeSpacing: 50, rankSpacing: 50, padding: 8, useMaxWidth: true },
            themeVariables: { fontFamily: 'inherit' }
          });
          resolve();
        } catch (e) { reject(e); }
      };
      s.onerror = function () { reject(new Error('mermaid.min.js 加载失败')); };
      document.head.appendChild(s);
    });
    MM_LIB.catch(function () { MM_DEAD = true; });
    return MM_LIB;
  }

  function mmApply(el, src, svg) {
    MM_SVG[src] = svg;
    if (!el.isConnected) return; // 流式重建后原节点已脱离文档，只留缓存
    el.innerHTML = svg;
    el.setAttribute('data-mm-done', '1');
  }

  function mmRender(el, src) {
    mmLoadLib().then(function () {
      if (MM_SVG[src]) { mmApply(el, src, MM_SVG[src]); return; }
      var id = 'mm-svg-' + (++MM_SEQ);
      return window.mermaid.render(id, src).then(function (r) { mmApply(el, src, r.svg); });
    }).catch(function (e) {
      MM_FAIL[src] = true; // 单张图失败只标记这张，保留它的占位布局
      if (window.console) console.warn('mermaid 渲染失败，保留内置布局：', (e && e.message) || e);
    });
  }

  // 每来一帧就重新排程，等源码「安静」MM_QUIET_MS 再渲染：dagre 一次几十毫秒，
  // 若按帧渲染，一段流式 mermaid 会把中间那几十上百个半成品全排一遍版。
  function mmSchedule() {
    if (MM_TIMER) clearTimeout(MM_TIMER);
    MM_TIMER = setTimeout(mmFlush, MM_QUIET_MS);
  }

  function mmFlush() {
    MM_TIMER = null;
    var wait = MM_WAIT;
    MM_WAIT = Object.create(null);
    Object.keys(wait).forEach(function (id) {
      var el = wait[id];
      // 节点已被更新的流式帧换掉 → 这张半成品不必再渲染（省掉大部分开销）。
      // 真留在屏上的（历史消息、已完成的回答）照常升级。
      if (!el.isConnected) return;
      var src = MM_BY_ID[id];
      if (src === undefined || MM_FAIL[src]) return;
      if (MM_SVG[src]) { mmApply(el, src, MM_SVG[src]); return; }
      mmRender(el, src);
    });
  }

  function mmOne(el) {
    var id = +el.getAttribute('data-mm');
    var src = MM_BY_ID[id];
    if (src === undefined || MM_FAIL[src]) return;
    if (MM_SVG[src]) { mmApply(el, src, MM_SVG[src]); return; }
    MM_WAIT[id] = el;
    mmSchedule();
  }

  function mmUpgrade(root) {
    if (MM_DEAD || !root || !root.querySelectorAll) return;
    var list = root.querySelectorAll('.md-mermaid[data-mm]:not([data-mm-done])');
    for (var k = 0; k < list.length; k++) mmOne(list[k]);
  }

