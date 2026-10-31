// 验证：会话刷新走「最新一页 + 上翻页」，而不是整段一次画完（策略照搬 opencode 的 message.sync）。
//
// 这一族全部是「看着没事」的失败，所以每条断言都必须是数出来的，不能用「有没有出现某句话」：
//   · 前端不再带 limit → 退化成整段加载，页面照旧能用，只有长会话刷新慢下来（没人会报）；
//   · 上翻前插不推进游标 → 同一个游标再拉一遍，屏上出现重复消息；
//   · 一轮收尾的 DONE 帧若整块重画 → 用户刚翻上去看的更旧行当场消失（底部看着完全正确，
//     所以人只会以为「界面自己跳了」）。这三件事各有一条断言在下面点名。
//
// 与 run_turn_chips / run_render_parity 的分工：那两本管「画得对不对」，这一本管
// 「一次画多少、翻页翻得回去吗」。它们的夹具都是短会话（一页就装下了），
// 因此本套件必须先造出一个**超过一页**的会话——HP-0 那条 fail-fast 就是为这件事设的：
// 前提不成立的会话会让后面每一条断言都变成假通过。
//
// 第 8b 节是翻页查询的身份闸（HP-21~HP-26）：信封点名会话、越权 sessionId 当场 403、
// 会话缺失回空页、回包之前切了 worker 就整页丢弃（HP-25 是同游标的对照，防「请求坏了才通过」）。
// 约定（对齐 e2e 范式）：WID 由 argv[2] 透传，BASE 取 process.env.MOWEN_E2E_BASE。
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://localhost:8485';
const WID = process.argv[2];
const API = '/api/ai/workers/';

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

/** 屏上「消息级」行的 seq（按 DOM 顺序）。
 *  .round-sep 与它下面那条消息同 seq（切窗口时不能把分隔线单独留下），故排除；
 *  没有 data-seq 的行（未落库的流式气泡）不在这里数，由 HP-9 单独判它会不会被替换掉。 */
const seqRows = page => page.evaluate(() => Array.prototype.map.call(
  document.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)'),
  el => +el.getAttribute('data-seq')));

/** 数重复：同一个 seq 出现两次就是「已经在屏上的行又被插了一遍」。 */
function dups(seqList) {
  const seen = {}, out = [];
  seqList.forEach(s => { if (seen[s]) out.push(s); seen[s] = 1; });
  return out;
}

/** 整段会话的行数与 seq 边界（limit=0 那条路：服务端返回整段，不带分页）。
 *  ⚠️ 这个端点的回包现在是信封 {items,olderThan,hasOlder}，裸数组那半已经没有读者了，
 *  这里必须自己拆 items —— 忘了拆会得到一个空 seq 列表，HP-0 于是永远不成立（假红，不是假绿，算客气）。 */
const fullHistory = (page, sid) => page.evaluate(a =>
  window.api('GET', a[0] + a[1] + '/chat-history?sessionId=' + encodeURIComponent(a[2]) + '&limit=0'),
  [API, WID, sid]).then(env => ((env && env.items) || []).map(m => m.seq));

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);

    check('前端可用：__histPagingForTest / __mowen_test 均在位',
      await page.evaluate(() => !!(window.__histPagingForTest && window.__histPagingForTest.loadOlderHistory &&
        window.__mowen_test && window.__mowen_test.getS)));

    const PAGE = await page.evaluate(() => window.__histPagingForTest.pageSize());

    // ── 1. 先走一次真实发送：它负责把 sessionId 落进 localStorage（reload 后还能回到同一个会话）
    await H.runRound(page, 'HP-SEED-0-ANCHOR', 6000);
    const sid = await page.evaluate(() => window.__mowen_test.getS().sessionId);
    if (!sid) throw new Error('首轮发送后拿不到 sessionId，后面的种子全部无从落到同一个会话');

    // ── 2. 用同步 /chat 把会话灌到「三页上下」：这条路不渲染，只写库，所以快。
    //     为什么要三页上下而不是一页多：只超过一页时第一次上翻就把底走完了，
    //     HP-6 那条「游标跟着前进」根本来不及被检验（它会直接落到「关门」那一半）；
    //     HP-8c 更要命——它要的是「上翻一次之后窗口顶之上仍留着更旧的行」，
    //     一次前插就摸到会话顶时那一格的期望值退化成「门本就该关」，E3 那条回归当场判不出来。
    let allSeqs = await fullHistory(page, sid);
    for (let i = 1; allSeqs.length <= PAGE * 2.6 && i <= 160; i++) {
      await page.evaluate(a => window.api('POST', a[0] + a[1] + '/chat',
        { message: 'HP-SEED-' + a[3], sessionId: a[2] }).then(() => 1), [API, WID, sid, i]);
      if (i % 4 === 0) allSeqs = await fullHistory(page, sid);
    }
    check('HP-0 前提成立：会话行数超过一页（否则下面每条断言都是假通过）',
      allSeqs.length > PAGE, 'rows=' + allSeqs.length + ' PAGE=' + PAGE);
    if (allSeqs.length <= PAGE) throw new Error('种子不足，无法验证分页：rows=' + allSeqs.length);

    const GLOBAL_MIN = Math.min.apply(null, allSeqs);
    const GLOBAL_MAX = Math.max.apply(null, allSeqs);

    // ── 3. 刷新：只画最新一页
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(3500);
    let rows = await seqRows(page);
    let win = await page.evaluate(() => window.__histPagingForTest.windowState());
    check('HP-1 刷新只画一页：最旧的那几行不在屏上',
      rows.length > 0 && rows[0] > GLOBAL_MIN, '屏上首行 seq=' + rows[0] + ' 会话首行=' + GLOBAL_MIN);
    check('HP-2 刷新必须带上最新一行（尾页不是「随便一页」）',
      rows.length > 0 && rows[rows.length - 1] === GLOBAL_MAX,
      '屏上末行 seq=' + rows[rows.length - 1] + ' 会话末行=' + GLOBAL_MAX);
    check('HP-3 服务端如实报了「还有更旧的」，且游标就是屏上第一行',
      win.hasOlder === true && win.olderThan === rows[0],
      'window=' + JSON.stringify(win) + ' 首行=' + rows[0]);

    // ── 4. 上翻取更旧的一页：插到顶上、游标前进、不许重复
    //     视口锚定用「原来第一屏那行的位置」量：前插一屏高度后，用户看到的还得是原来那一行。
    const anchorBefore = await page.evaluate(() => {
      const body = document.getElementById('chatBody');
      const kids = body.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
      const top = body.getBoundingClientRect().top;
      for (const el of kids) {
        const r = el.getBoundingClientRect();
        if (r.bottom > top + 4) return { seq: +el.getAttribute('data-seq'), off: Math.round(r.top - top) };
      }
      return null;
    });
    const added = await page.evaluate(() => window.__histPagingForTest.loadOlderHistory());
    check('HP-4 近顶翻页真的取到了一页', added === true, 'loadOlderHistory()=' + added);
    const rows2 = await seqRows(page);
    const win2 = await page.evaluate(() => window.__histPagingForTest.windowState());
    check('HP-5 更旧的一页插在顶上（屏上首行 seq 变小）',
      rows2.length > rows.length && rows2[0] < rows[0],
      '前=' + rows.length + '行 首=' + rows[0] + ' / 后=' + rows2.length + '行 首=' + rows2[0]);
    // 游标必须与「会话顶到没到屏上」这一事实一致，两种取值都算对、都必须在断言里点名：
    //   · 上面还有更旧的 ⇒ olderThan 就是新首行（不推进就会把同一页再插一遍）；
    //   · 已经没有更旧的 ⇒ 关门归零，且此时会话第一行必须真的在屏上（否则是关门关早了，翻不到底）。
    const cursorOk = win2.hasOlder ? win2.olderThan === rows2[0]
      : (win2.olderThan === 0 && rows2[0] === GLOBAL_MIN);
    check('HP-6 游标跟着这一页如实走（有更旧就指到新页首，没有就关门且会话顶已在屏上）',
      cursorOk, 'window=' + JSON.stringify(win2) + ' 新首行=' + rows2[0] + ' 会话首行=' + GLOBAL_MIN);
    check('HP-7 屏上没有重复的行（重复 = 翻页把已在屏上的又拉回来一次）',
      dups(rows2).length === 0, 'dups=' + JSON.stringify(dups(rows2).slice(0, 6)) + ' 共' + rows2.length + '行');
    const anchorAfter = await page.evaluate(a => {
      const body = document.getElementById('chatBody');
      const kids = body.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
      const top = body.getBoundingClientRect().top;
      for (const el of kids) {
        if (+el.getAttribute('data-seq') === a.seq) return Math.round(el.getBoundingClientRect().top - top);
      }
      return -99999;
    }, anchorBefore || { seq: -1 });
    check('HP-8 视口锚定：前插后原来那一行还停在原来的位置（不整屏跳走）',
      anchorBefore && Math.abs(anchorAfter - anchorBefore.off) <= 4,
      '锚点 seq=' + (anchorBefore && anchorBefore.seq) + ' 前 off=' + (anchorBefore && anchorBefore.off) +
      ' 后 off=' + anchorAfter);

    // ── 4b. 屏上**还留着更旧行**的时候来一轮收尾：重建之后门必须仍然开着。
    //     为什么单开一格，不等第 6 节那几格：到那里 goHistoryTop 已经把整段会话拉到屏上，
    //     「窗口顶之上还有更旧的行」这一前提当场不成立，HP-12b 的期望值退化成 false===false（恒真）。
    //     这一格盯的是只有真流程才撞得出的那条静默回归：重建时把「上一屏还有更旧的」读数丢了 ⇒
    //     游标当场关门，症状是「翻过一次页、发下一条消息之后就再也翻不上去」，不报任何错。
    if (rows2[0] === GLOBAL_MIN) {
      throw new Error('HP-8c 前提不成立：一次上翻就摸到了会话顶，这一格无从判「重建时还有更旧的」');
    }
    await H.runRound(page, 'HP-REBUILD-MID-7C', 8000);
    const rowsMid = await seqRows(page);
    const winMid = await page.evaluate(() => window.__histPagingForTest.windowState());
    check('HP-8c 收尾重建后门仍开着：屏顶比这一页更旧 ⇒ hasOlder 为真、游标指回屏顶',
      rowsMid[0] === rows2[0] && winMid.hasOlder === true && winMid.olderThan === rowsMid[0],
      'rows ' + rows2.length + '→' + rowsMid.length + ' 首行 ' + rows2[0] + '→' + rowsMid[0] +
      ' window=' + JSON.stringify(winMid));
    check('HP-8d 这次重建没有把已在屏上的行再插一遍',
      dups(rowsMid).length === 0, 'dups=' + JSON.stringify(dups(rowsMid).slice(0, 6)) + ' 共' + rowsMid.length + '行');

    // ── 5. 「回到顶部」把更旧的页一路拉到底，然后关门不再发请求
    await page.evaluate(() => window.__histPagingForTest.goHistoryTop());
    await page.waitForTimeout(1200);
    const rowsAll = await seqRows(page);
    const winAll = await page.evaluate(() => window.__histPagingForTest.windowState());
    check('HP-9 一路到底：会话第一行现在在屏上（分页后「顶部」指整段会话的顶）',
      rowsAll[0] === GLOBAL_MIN, '首行=' + rowsAll[0] + ' 会话首行=' + GLOBAL_MIN);
    check('HP-10 到底后游标关门，再翻一次当场返回 false、一行都不插',
      winAll.hasOlder === false, 'window=' + JSON.stringify(winAll));
    const rowsEnd = await page.evaluate(() => window.__histPagingForTest.loadOlderHistory())
      .then(() => seqRows(page));
    check('HP-11 关门后重复调用是安全的（滚动事件连发不会插空行）',
      rowsEnd.length === rowsAll.length && dups(rowsEnd).length === 0,
      'rows ' + rowsAll.length + ' → ' + rowsEnd.length + ' dups=' + JSON.stringify(dups(rowsEnd)));

    // ── 6. DONE 帧的整帧重建只替换窗口：把更旧那段留在屏上，本轮新消息只画一次
    const beforeDone = (await seqRows(page)).length;
    const firstUserText = await page.evaluate(() => {
      const el = document.querySelector('#chatBody > [data-seq]:not(.round-sep)');
      return el ? (el.innerText || '').slice(0, 24) : '';
    });
    await H.runRound(page, 'HP-DONE-TAIL-9F', 8000);
    const afterDone = await seqRows(page);
    const dupAfter = dups(afterDone);
    check('HP-12 收尾重建没有抹掉屏上更旧的行（DONE 整块重画的旧形状就坏在这一条）',
      afterDone.length >= beforeDone && afterDone[0] === GLOBAL_MIN,
      '前=' + beforeDone + '行 后=' + afterDone.length + '行 首=' + afterDone[0] + ' 会话首行=' + GLOBAL_MIN);
    // 收尾重建之后游标必须还跟着这一屏走：窗口顶上面还有更旧的行 ⇒ hasOlder 必须仍为真。
    // 这一格盯的是「重建时把 page 信封丢了」那条静默回归 —— 静态围栏看不见它（它不钉第二个实参），
    // 症状是「翻过一次页、发下一条消息之后再也翻不上去」，只有真流程能撞出来。
    const winDone = await page.evaluate(() => window.__histPagingForTest.windowState());
    check('HP-12b 收尾重建后游标仍与这一屏一致（屏上还有更旧的行 ⇒ 不许关门）',
      winDone.hasOlder === (afterDone[0] > GLOBAL_MIN),
      'window=' + JSON.stringify(winDone) + ' 首行=' + afterDone[0] + ' 会话首行=' + GLOBAL_MIN);
    check('HP-13 本轮消息只画一次：重建后屏上没有重复行',
      dupAfter.length === 0, 'dups=' + JSON.stringify(dupAfter.slice(0, 6)) + ' 共' + afterDone.length + '行');
    const dupBubble = await H.countUserBubbles(page, 'HP-DONE-TAIL-9F');
    check('HP-14 刚发的那句话在屏上恰好一条气泡（本地渲染 + 服务端补渲染 = 两条就是回归）',
      dupBubble === 1, 'count=' + dupBubble);
    const stillFirst = await page.evaluate(t => {
      const el = document.querySelector('#chatBody > [data-seq]:not(.round-sep)');
      return !!el && (el.innerText || '').indexOf(t) >= 0;
    }, firstUserText);
    check('HP-15 会话第一行仍是原来那一条（内容也在，不只是 seq 对得上）',
      !!firstUserText && stillFirst, '锚点文本="' + firstUserText + '"');

    // ── 6b. 每页有硬行数天花板之后，页边界可以切在一轮中间，于是多了两件事要成立：
    //      ① 每一行 DOM 带所属任务（data-htask）—— 前插的更旧一页靠它认出「屏上那一轮的更旧半截」；
    //      ② 认出之后那一半截不许盖第二枚步骤收据（stampTurnSteps 的 openTailTask）。
    //     两格只能放在真页上：判据的输入来自 DOM，静态围栏钉得住「那句调用还在」，钉不住
    //     「真页面上这一行到底带没带任务戳」—— 少了它，半截轮识别恒为假，芯片会在同一轮的两个
    //     位置各画一枚，不报任何错。
    //     比对口径是「库里该行有没有 taskId」而不是「所有行都必须带」：notice / 异常行本来就没有
    //     任务，硬要求它们带上等于让前端给它们伪造一个任务 id。
    const htask = await page.evaluate(a => {
      const F = window.__histPagingForTest;
      return window.api('GET', a[0] + a[1] + '/chat-history?sessionId=' + encodeURIComponent(a[2]) +
        '&limit=0').then(env => {
        const bySeq = {};
        ((env && env.items) || []).forEach(m => { bySeq[m.seq] = !!m.taskId; });
        const rows = document.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
        let mismatch = 0, stamped = 0;
        for (const el of rows) {
          const has = !!el.getAttribute('data-htask');
          if (has) stamped++;
          if (has !== bySeq[+el.getAttribute('data-seq')]) mismatch++;
        }
        return { total: rows.length, stamped: stamped, mismatch: mismatch, head: F.domHeadTask() };
      });
    }, [API, WID, sid]);
    check('HP-15b 屏上每一行的任务戳与库里该行所属任务一一对应（半截轮识别的键真的落在 DOM 里）',
      htask.total > 0 && htask.mismatch === 0 && typeof htask.head === 'string' && htask.head !== '',
      JSON.stringify(htask));

    // 屏上最旧那一行所属的任务，正是「此刻上翻取到的更旧一页，它的尾组所属的任务」。
    // 同一份消息数组跑两支：判据对得上走「半截」分支（不盖、交回 null），对不上必须照盖。
    // 两支缺一不可：只验半截那支，把判据改成恒真（芯片整族静默消失）也照样绿。
    const stampHalf = await page.evaluate(t => {
      const mk = id => [
        { role: 'assistant', seq: 90001, taskId: id, content: 'a', createdAt: 1,
          tool_calls: [{ function: { name: 'todo_write',
            arguments: JSON.stringify({ todos: [{ title: 'HP-半截轮', status: 'completed' }] }) } }] },
        { role: 'assistant', seq: 90002, taskId: id, content: 'b', createdAt: 2 }
      ];
      // 两份数据逐字相同，只有判据输入不同：屏上任务对得上 = 半截（不盖、交回 null），对不上 = 真收尾（照盖）。
      // 对照组的写法在这里承重：拿「连 taskId 一起换掉」当对照，两支会同时命中半截分支，
      // 于是「判据改成恒真（芯片整族消失）」也能绿 —— 第一版就是这么红的。
      const F = window.__chipFnsForTest, half = mk(t), whole = mk(t);
      const rHalf = F.stampTurnSteps(half, t), rWhole = F.stampTurnSteps(whole, 'task-not-on-screen');
      return { halfReturn: rHalf === null, halfStamped: !!half[1]._steps,
        wholeReturn: Array.isArray(rWhole) && rWhole.length === 1, wholeStamped: !!whole[1]._steps };
    }, htask.head);
    check('HP-15c 半截轮不盖步骤收据、真收尾照盖（判据输入就是屏上最旧那行的任务）',
      stampHalf.halfReturn === true && stampHalf.halfStamped === false &&
      stampHalf.wholeReturn === true && stampHalf.wholeStamped === true,
      JSON.stringify(stampHalf));

    // ── 7. 两条陈旧判据单独点名（它们只在「帧是坏的」时才拦，正常路径永不触发，必须有直接喂形状的格子）
    //      对照那一格必须用**真页**：拿假 seq 喂进去会同时满足放行条件，测的是判据自己而不是判据对数据的反应。
    const realTail = await page.evaluate(() => {
      const kids = document.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
      const out = [];
      for (let i = Math.max(0, kids.length - 3); i < kids.length; i++) {
        out.push({ role: 'assistant', seq: +kids[i].getAttribute('data-seq'), content: 'x', createdAt: 1 });
      }
      return { items: out, sid: window.__mowen_test.getS().sessionId };
    });
    const guards = await page.evaluate(a => {
      const F = window.__histPagingForTest;
      // ① 会话归属：seq 给到天上，只让 sessionId 这一条不成立
      const wrongSession = F.historyPageUsable({ items: [{ role: 'user', seq: 9999999 }], sessionId: 's-not-mine' });
      // ② 新旧：会话对得上，但页比屏上已有的行更旧
      const stalePage = F.historyPageUsable({ items: [{ role: 'user', seq: 1 }], sessionId: a.sid });
      // 对照：屏上最后几行原样喂回去（同会话、不比屏上旧），判据必须放行
      const ok = F.historyPageUsable({ items: a.items, sessionId: a.sid });
      return { wrongSession: wrongSession, stalePage: stalePage, ok: ok };
    }, realTail);
    check('HP-16 陈旧判据两条各自成立、且合法页照样放行',
      guards.wrongSession === false && guards.stalePage === false && guards.ok === true,
      JSON.stringify(guards));

    // ── 8. 未落库的流式气泡（没有 data-seq）必须被窗口替换顺带删掉，否则与页里那条落库的行重复
    const bare = await page.evaluate(() => {
      const F = window.__histPagingForTest, body = document.getElementById('chatBody');
      const el = document.createElement('div');
      el.className = 'tmsg assistant';
      el.id = 'hp-bare-live';
      body.appendChild(el);                       // 流式气泡的形状：有内容、没有 seq
      const kids = body.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
      const tail = [];
      for (let i = Math.max(0, kids.length - 3); i < kids.length; i++) {
        tail.push(+kids[i].getAttribute('data-seq'));
      }
      // 用屏上最后几行的 seq 造一页：min 落在窗口内 ⇒ 切点之前的更旧行必须留着
      const items = tail.map(s => ({ role: 'assistant', seq: s, content: 'HP-窗口替换', createdAt: 1 }));
      F.renderHistory(items, { items: items, olderThan: items[0].seq, hasOlder: true,
        sessionId: window.__mowen_test.getS().sessionId });
      const after = Array.prototype.map.call(
        document.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)'), e => +e.getAttribute('data-seq'));
      return { bareGone: !document.getElementById('hp-bare-live'), headKept: after[0], min: items[0].seq,
        dups: (function (l) { const s = {}, o = []; l.forEach(v => { if (s[v]) o.push(v); s[v] = 1; }); return o; })(after) };
    });
    check('HP-17 窗口替换会带走未落库的流式气泡（它没有 seq，留着就和页里那条重复）',
      bare.bareGone === true && bare.dups.length === 0, JSON.stringify(bare));
    check('HP-18 同一次替换里，窗口以上的更旧行仍然留着',
      bare.headKept < bare.min, '保留段首行=' + bare.headKept + ' 窗口首行=' + bare.min);

    // ── 8b. 翻页查询的 worker / 会话身份闸（用户点名：不要把别的 worker 的会话渲染进来）
    //      服务端那一半走 node 侧 fetch：那条判据吃的是「路径 workerId + 查询 sessionId」两个来源，
    //      只有真 HTTP 能把它们配成不同的 worker。不换到页面里发，是因为浏览器会给 403 自己记一条
    //      console.error，撞上 HP-20 那条硬指标（「闸真的拒绝了」会被读成「页面出错了」）。
    const jget = (path, body) => fetch(BASE + path, body ? { method: 'POST',
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : undefined)
      .then(r => r.json().catch(() => null).then(j => ({ status: r.status, json: j })));
    // 本套件的数据目录里只有 WID 这一个员工，「外来会话」只能现造一个 worker + 会话。
    const ask = s => jget(API + encodeURIComponent(WID) + '/chat-history?sessionId=' +
      encodeURIComponent(s) + '&limit=3').then(r => {
      const j = r.json || {};
      return { status: r.status, ok: j.ok === true, code: j.code, named: j.data && j.data.sessionId,
        rows: (j.data && j.data.items) ? j.data.items.length : -1 };
    });
    const gate = await jget('/api/ai/workers', { name: 'HP-外来员工-' + Date.now().toString(36) })
      .then(w => jget(API + encodeURIComponent(w.json.data.id) + '/sessions', { title: 'HP-外来会话' })
        .then(s => Promise.all([ask(sid), ask(s.json.data.id), ask('s-HP-查无此会话')])
          .then(r => ({ own: r[0], peer: r[1], ghost: r[2], peerSid: s.json.data.id }))));
    check('HP-21 带 limit 的翻页查询在信封里点名会话（前端那条归属判据的唯一输入）',
      gate.own.status === 200 && gate.own.ok === true && gate.own.named === sid && gate.own.rows > 0,
      JSON.stringify(gate.own) + ' 当前会话=' + sid);
    check('HP-22 本 worker 的 id 配别人的 sessionId 必须当场拒绝，且不回任何行',
      gate.peer.status === 403 && gate.peer.ok === false && gate.peer.code === 'FORBIDDEN' && gate.peer.rows === -1,
      JSON.stringify(gate.peer) + ' 外来会话=' + gate.peerSid);
    check('HP-23 会话行已不存在时回空页而不是 404（刷新一个刚被清掉的会话是正常操作）',
      gate.ghost.status === 200 && gate.ghost.ok === true && gate.ghost.rows === 0,
      JSON.stringify(gate.ghost));

    //      前端那一半只能量真时序：换人守卫吃的是「请求发出之后 S.worker 变了」，
    //      静态围栏钉得住那句比对在不在，钉不住它在真实回包上到底有没有生效。
    //      夹具此刻把窗口状态改写成「屏顶之上还有更旧的行」（游标取屏上第 5 行的真 seq）——
    //      走到这里门是关着的（整段会话已被拉到屏上），不改写就一条请求都发不出去，测的是闸门不是守卫。
    //      改值的时机承重：URL 在调用那一刻就用真 worker.id 建好了，同步改 S.worker.id 只影响回包之后，
    //      所以服务端一切正常、行的确是本会话的 —— 只有换人守卫拦得住这一页。
    const switchGuard = await page.evaluate(() => {
      const S = window.__mowen_test.getS(), F = window.__histPagingForTest;
      const kids = document.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
      const seqs = Array.prototype.map.call(kids, e => +e.getAttribute('data-seq'));
      if (seqs.length < 6 || !S.worker || !S.sessionId) {
        return { skip: '屏上只有 ' + seqs.length + ' 行或状态不全，造不出「上面还有更旧的页」' };
      }
      const before = seqs[4];
      const run = switched => {
        S._histHasOlder = true; S._histOlderThan = before; S._histOlderLoading = false;
        const n0 = document.querySelectorAll('#chatBody > [data-seq]').length;
        const realId = S.worker.id;
        const p = F.loadOlderHistory();
        if (switched) S.worker.id = realId + '-已切走';
        return p.then(added => {
          S.worker.id = realId;
          return { added: added, grew: document.querySelectorAll('#chatBody > [data-seq]').length - n0 };
        });
      };
      return run(true).then(sw => run(false).then(keep =>
        ({ sw: sw, keep: keep, cursor: before, rows: seqs.length })));
    });
    check('HP-24 回包之前切了 worker：这一页必须整个丢掉（一行都不许前插）',
      !!switchGuard.sw && switchGuard.sw.added === false && switchGuard.sw.grew === 0, JSON.stringify(switchGuard));
    check('HP-25 对照：同一枚游标、没换人 ⇒ 真的前插了一页（上一条不是因为请求坏了才“通过”）',
      !!switchGuard.keep && switchGuard.keep.added === true && switchGuard.keep.grew > 0,
      JSON.stringify(switchGuard));

    //      会话归属判据本体的四种取值：两支放行（没点名 / 本地还没定会话）也只能在真页面上量，
    //      它们吃的都是 S.sessionId 那一侧的条件。
    const mine = await page.evaluate(s => {
      const F = window.__histPagingForTest;
      return { peer: F.historyPageIsMine({ sessionId: 's-别人的' }), same: F.historyPageIsMine({ sessionId: s }),
        unnamed: F.historyPageIsMine({}), nopage: F.historyPageIsMine(null) };
    }, sid);
    check('HP-26 会话归属判据取值：别人的页拦下、同会话放行、没点名放行',
      mine.peer === false && mine.same === true && mine.unnamed === true && mine.nopage === true,
      JSON.stringify(mine));

    // ── 8c. 切员工 / 切会话之后，这一屏只许留下「这一屏那个会话」的行（用户点名：不要把别的 worker 的会话渲染进来）
    //      根因是两套序号空间撞在一起：messages.seq 是**会话内**序号（appendMessageOn 取
    //      MAX(seq) WHERE session_id=? 再 +1），而 replaceHistoryWindow 的「保留更旧段」判据
    //      拿 seq 直接比大小、不问那行来自哪个会话。于是只要新会话的行数超过一页（页首 seq>1），
    //      上一个会话留在屏上的行就统统满足「seq 比页首小 ⇒ 是我这一屏更旧的行」，被当成自己人留在顶上。
    //      触发条件是先量出来的、不是猜的：新会话只有几行时页首 seq=1 ⇒ 切点落到 0 ⇒ 整屏换掉，
    //      什么都看不出来 —— 所以这一格的夹具必须真的把第二个会话灌过一页，HP-27 就是那条前提闸。
    //      身份两条一起用，缺一不可：① 每行的 data-htask 必须落在当前会话的任务集合里（taskId 全局唯一，
    //      它答的是「这行属于哪个会话」）；② 上一个员工 / 另一个会话的正文标记一条都不许命中。
    //      ① 单独不够：本机实测这一族假模型种子里绝大多数行根本没有 task_id（HP-15b 量到过 38 行里
    //      只有 6 行带戳），所以 notice / 系统行那一片它看不见 —— ② 才把那一半兜住。
    const histItems = (wid, s) => jget(API + encodeURIComponent(wid) + '/chat-history?sessionId=' +
      encodeURIComponent(s) + '&limit=0').then(r => (((r.json || {}).data || {}).items) || []);
    /** sessFacts 该会话的身份底账：出现过的 taskId 集合（全局唯一 ⇒ 它就是「这行属于哪个会话」的答案）
     *  与会话内的最小 seq（游标真值：屏上属于本会话的最旧一行只要比它新，门就必须还开着）。 */
    const sessFacts = (wid, s) => histItems(wid, s).then(items => {
      const set = {};
      let min = 0;
      items.forEach(m => {
        if (m.taskId) set[m.taskId] = 1;
        if (m.seq > 0 && (min === 0 || m.seq < min)) min = m.seq;
      });
      return { tasks: set, min: min };
    });
    /** seedOverPage 把一个会话灌到超过一页（同步 /chat 只写库不渲染，所以快）。返回行数。 */
    const seedOverPage = (wid, s, marker) => {
      let i = 0;
      const one = () => jget(API + encodeURIComponent(wid) + '/chat', { message: marker + (++i), sessionId: s })
        .then(() => histItems(wid, s))
        .then(items => {
          if (items.length > PAGE) return items.length;
          if (i >= 40) throw new Error('灌了 ' + i + ' 轮仍不超过一页，夹具坏了（这一格会退化成假绿）');
          return one();
        });
      return one();
    };
    /** auditScreen 数这一屏：外来身份的各行、重复 seq、游标读数，以及「屏上属于本会话的最旧那一行」。
     *  为什么必须自己算 ownHead 而不是拿屏顶（head）：外来行就插在屏顶，而它的 seq 会**撞上**本会话的
     *  同名 seq（seq 是会话内序号，两个会话都有 seq=1）—— 拿屏顶当游标真值，混合屏看起来完全自洽，
     *  于是「门被上一个会话骗关」这一半就量不出来了。ownHead 只数身份属于本会话的行。
     *  标记必须把 A 会话也算进去：换员工那一刻屏上的「外来内容」是 A 的，不是 B 另一个会话的。 */
    const auditScreen = a => page.evaluate(x => {
      const body = document.getElementById('chatBody');
      const kids = body.querySelectorAll('#chatBody > [data-seq]:not(.round-sep)');
      const seqs = [];
      let foreign = 0, stamped = 0, own = 0, peer = 0, prevWorker = 0, ownHead = 0;
      for (const el of kids) {
        const s = +el.getAttribute('data-seq');
        const t = el.getAttribute('data-htask');
        const txt = el.innerText || '';
        const badTask = !!t && !x.tasks[t];
        const badMark = x.aMarks.some(m => txt.indexOf(m) >= 0) || txt.indexOf(x.peer) >= 0;
        if (t) { stamped++; if (badTask) foreign++; }
        if (txt.indexOf(x.own) >= 0) own++;
        if (txt.indexOf(x.peer) >= 0) peer++;
        if (x.aMarks.some(m => txt.indexOf(m) >= 0)) prevWorker++;
        if (!badTask && !badMark) { if (ownHead === 0) ownHead = s; seqs.push(s); }
      }
      const seen = {}, dupList = [];
      // 重复只在「本会话的行」之间数：外来行与本会话行同 seq 是这套 bug 的产物，不是翻页插两遍。
      seqs.forEach(s => { if (seen[s]) dupList.push(s); seen[s] = 1; });
      return { rows: kids.length, stamped: stamped, foreign: foreign, ownMark: own, peerMark: peer,
        prevWorkerMark: prevWorker, ownHead: ownHead, dups: dupList.length,
        head: kids.length ? +kids[0].getAttribute('data-seq') : 0,
        win: window.__histPagingForTest.windowState(), sid: window.__mowen_test.getS().sessionId };
    }, a);
    const A_MARKS = ['HP-SEED-', 'HP-DONE-TAIL-9F', 'HP-REBUILD-MID-7C'];

    //      A 的 modelConfig 从服务端读，不自己拼端口：假模型的口由 run 脚本决定，抄死就成第二份口径。
    //      两种形状都要认：出口把脱敏后的 JSON 串再解一遍，所以真回包里它是**对象**；
    //      而 DAO 那一层存的是字符串 —— 只认其中一种会当场拿不到 baseUrl，这一格整格作废。
    const cfgA = await jget(API + encodeURIComponent(WID)).then(r => {
      const raw = r.json && r.json.data && r.json.data.modelConfig;
      if (raw && typeof raw === 'object') return raw;
      try { return JSON.parse(raw || '{}'); } catch (e) { return {}; }
    });
    if (!cfgA.baseUrl) throw new Error('拿不到 A 的 modelConfig.baseUrl（脱敏只动密钥），第二个员工无从灌种子');
    const widB = await jget('/api/ai/workers', {
      name: 'HP-外来员工-' + Date.now().toString(36), role: 'assistant',
      modelConfig: { provider: 'openai', model: 'fake-1', baseUrl: cfgA.baseUrl, apiKey: 'sk-test',
        thinking: false, maxRetries: 0, timeoutMs: 120000, temperature: 0.7 } })
      .then(r => { const d = r.json && r.json.data; if (!d || !d.id) throw new Error('建第二个员工失败: ' + JSON.stringify(r.json)); return d.id; });
    const sidB1 = await jget(API + encodeURIComponent(widB) + '/sessions', { title: 'HP-外来会话一' }).then(r => r.json.data.id);
    const sidB2 = await jget(API + encodeURIComponent(widB) + '/sessions', { title: 'HP-外来会话二' }).then(r => r.json.data.id);
    const seedB1 = await seedOverPage(widB, sidB1, 'HPXB1-');
    const seedB2 = await seedOverPage(widB, sidB2, 'HPXB2-');
    check('HP-27 前提成立：两个外来会话都超过一页（不超过一页时切点恒为 0，这一格只会假绿）',
      seedB1 > PAGE && seedB2 > PAGE, 'rows B1=' + seedB1 + ' B2=' + seedB2 + ' PAGE=' + PAGE);

    //      换员工：此刻屏上是 A 会话的整段（第 5 节已拉到底），切过去之后屏上不该再有一条 A 的行。
    await page.evaluate(id => window.selectWorker(id), widB);
    await page.waitForTimeout(4000);
    const curSid = await page.evaluate(() => window.__mowen_test.getS().sessionId);
    if (curSid !== sidB1 && curSid !== sidB2) throw new Error('切员工后选中的会话不在这两个之间，后面的判定无从按下: ' + curSid);
    const pair = s => ({ own: s === sidB1 ? 'HPXB1-' : 'HPXB2-', peer: s === sidB1 ? 'HPXB2-' : 'HPXB1-' });
    const factsCur = await sessFacts(widB, curSid);
    const sw = await auditScreen(Object.assign({ tasks: factsCur.tasks, aMarks: A_MARKS }, pair(curSid)));
    check('HP-28 切员工后屏上没有外来会话的行（上一个员工的正文标记、不属于本会话的任务戳，两条都必须为 0）',
      sw.rows > 0 && sw.foreign === 0 && sw.peerMark === 0 && sw.prevWorkerMark === 0, JSON.stringify(sw));
    //      对照这一格只认正文：本机实测「外来员工」那两页历史里带 data-htask 的行是 **0 枚**
    //      （假模型的 /chat 那一族多数行根本没有 task_id，HP-15b 量的 38 行里也只有 6 枚带戳），
    //      所以 HP-28 的 foreign 那半在这里是空转的 —— 承重的就是正文标记那半。
    //      把「屏上有带戳的行」写进对照是错的：修复前那唯一一枚戳恰好属于**外来**的 A 行，
    //      它反而只在漏的时候成立（第一版就是这么红的）。
    check('HP-29 对照：这一屏确实是当前会话自己的行（上一条不许靠「请求坏了、屏上空的」通过）',
      sw.rows > 0 && sw.ownMark > 0, JSON.stringify(sw));
    //      游标这一格吃的是**外部真值**：本会话还有没有更旧的行，由库里的 min 说了算，不由屏顶说了算。
    //      修复前它必然红：漏进来的那条外来行 seq 恰好等于本会话的 min（两套序号都从 1 起），
    //      于是「屏顶已经到会话头了」看起来成立、门被上一个会话的读数骗关 —— 只有 ownHead 拆得穿它。
    check('HP-30 切员工后屏顶就是本会话自己的行，且游标与库里的边界一致（门为该会话开着，不是为上一个会话关着）',
      sw.head === sw.ownHead && sw.dups === 0 &&
      sw.win.hasOlder === (sw.ownHead > factsCur.min) &&
      sw.win.olderThan === (sw.win.hasOlder ? sw.head : 0),
      JSON.stringify(sw) + ' 会话min=' + factsCur.min);

    //      同一类缺陷在「同一个员工内切会话」上一样成立，判据必须整类覆盖，不能只修换员工那一半。
    const otherSid = curSid === sidB1 ? sidB2 : sidB1;
    const clicked = await page.evaluate(id => {
      const li = document.querySelector('#sessionList li[data-id="' + id + '"]');
      if (!li) return false;
      li.click();
      return true;
    }, otherSid);
    if (!clicked) throw new Error('会话列表里找不到另一个会话那一行（' + otherSid + '），这一格没点到东西');
    await page.waitForTimeout(3500);
    const factsOther = await sessFacts(widB, otherSid);
    const ss = await auditScreen(Object.assign({ tasks: factsOther.tasks, aMarks: [] }, pair(otherSid)));
    check('HP-31 同一员工内切会话也整屏换掉：屏上没有上一个会话的行、且确实是新会话的',
      ss.rows > 0 && ss.foreign === 0 && ss.peerMark === 0 && ss.ownMark > 0 && ss.dups === 0,
      JSON.stringify(ss) + ' 切到=' + otherSid);
    check('HP-32 切会话后游标同样跟着新会话走（屏顶=本会话最旧行、门按库里的边界开合）',
      ss.head === ss.ownHead && ss.win.hasOlder === (ss.ownHead > factsOther.min) &&
      ss.win.olderThan === (ss.win.hasOlder ? ss.head : 0),
      JSON.stringify(ss) + ' 会话min=' + factsOther.min);

    //      缺陷 A 的判据本体。上面两格量的是结果（屏上没留下别人的行），这一格点判据本身。
    //      三态放行不是可有可无的宽容：屏上或页里任一侧说不清属于哪个会话时若判成「外来」，
    //      每次刷新都会把自己判成外来而整屏重画 ⇒ 上翻前插进来的更旧行被一起抹掉，且一句报错都没有。
    //      「屏上这一段属于哪个会话」必须先由真实渲染写进来才有点它的资格：夹具自己造身份
    //      就等于测自己的口径，所以 HP-33b 单独把「渲染确实写了当前会话」拿出来对照。
    const ident = await page.evaluate(sid => {
      const S = window.__mowen_test.getS(), F = window.__histPagingForTest;
      const FAKE = 's-HP33-假的外来会话';
      const written = S._histWinSid;   // 刚渲染完这一屏，身份就该等于当前会话
      const same = F.historyWindowIsForeign({ sessionId: sid });
      const saved = S._histWinSid;
      S._histWinSid = FAKE;            // 夹具改写窗口身份（同 HP-24 那格改游标的做法）
      const peer = F.historyWindowIsForeign({ sessionId: sid });
      const mine = F.historyWindowIsForeign({ sessionId: FAKE });
      // 这两条各自守住判据的两个短路半边：页没点名（少 !!sid 就把同会话也判成外来）、
      // 屏上身份未知（少 !!S._histWinSid 就在首屏把自己判成外来而清掉整屏）。
      const unnamed = F.historyWindowIsForeign({});
      const nullPage = F.historyWindowIsForeign(null);
      S._histWinSid = '';
      const blankScreen = F.historyWindowIsForeign({ sessionId: sid });
      S._histWinSid = saved;           // 还原：这一屏的身份不能停在夹具造的那一份上
      return { written: written, sid: sid, same: same, peer: peer, mine: mine,
        unnamed: unnamed, nullPage: nullPage, blankScreen: blankScreen };
    }, otherSid);
    check('HP-33 窗口身份判据取值：跨会话必须拦，同会话/页没点名/屏上身份未知三态必须放行',
      ident.peer === true && ident.same === false && ident.mine === false &&
      ident.unnamed === false && ident.nullPage === false && ident.blankScreen === false,
      JSON.stringify(ident));
    check('HP-33b 对照：窗口身份确实是真实渲染写进来的（上一条不许靠「夹具自己填的」成立）',
      ident.written === ident.sid, JSON.stringify(ident));

    check('HP-19 pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));
    check('HP-20 console.error = 0', h.errors.length === 0, JSON.stringify(h.errors.slice(0, 3)));
  } catch (e) {
    H.check(results, '套件异常（按 R6 fail-fast，不出假绿）', false, e.message);
    process.exitCode = 2;
  } finally {
    await H.finish(results, browser);
  }
})();
