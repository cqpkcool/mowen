  // ============================================================ 压缩前后对比 · 已移出的记录（可放回）
  //
  // 这一族读的是两个此前没有读者的地方：context_compactions（每一次压缩的前后读数，v16 起带
  // 「这一次移出了哪几行」的名单）与 messages.in_context=0 的那批行（被手动压缩软移出的原文）。
  //
  // 四条口径写在这里，改之前先读：
  //   1. 前后对比只排**读数**（est / 字符数 / 移出条数 / 当时生效的那份参数），不排那两份
  //      before_json/after_json 全文。它们是压缩当场按内容截过断的快照（compaction.clampedMessagesJSON），
  //      摆进「对比」等于放一份看着像原文其实残缺的东西。逐条原文一律来自 context-folded，那一支读 messages 现值。
  //   2. 行从来没有被删过。这里所有「恢复」都只是把 in_context 翻回 1，所以没有任何
  //      「找回原文」的动作，也没有不可逆的确认框 —— 但放回会让上下文变大，所以代价要显式给。
  //   3. 「被移出」不等于「in_context=0」：notice / error 两类只给人看，从来就没进过上下文
  //      （判据在 DAO 那一侧的 outOfContextPred，界面不需要再判一遍）。所以这一族列出来的每一条
  //      都真的占着窗口，「放回后约 +N tokens」才量得出东西 —— 曾经这里把压缩通知也列进来，
  //      于是弹窗报出「共 5 条 · 约 +0 tokens」这种每一半都对、拼起来是假话的数。
  //   4. 展开明细与「只看这一次」都只重画本地那两份回包，不再问接口：这一族没有轮询，
  //      一次打开读到的就是这一屏的依据。边点边问会把「刚才看见的那一次」换成另一份数。

  var cxhEls = null;       // 弹窗壳子（惰性建）
  var cxhBusy = false;     // 在飞标记：预览与恢复共用，防连点出两次落库
  var cxhRows = [];        // 当前列出的已移出行，勾选时按 id 取回原始行
  var cxhLast = { hist: null, folded: null }; // 最近一次的两个回包，重画用（见口径 4）
  var cxhOpen = {};        // 已展开明细的压缩记录 id → true
  var cxhOnly = '';        // 「只看这一次移出的」那一条记录的 id，空 = 不筛

  /** 一次压缩的「动了什么」那一句。acted=false 时必须说清为什么没动。 */
  function cxhActionText(it) {
    if (it.acted) {
      // 只有手动那一路（mode=force）会把行真的移出库；自动那几级只在内存里折，
      // 库里一条都没改。把后者也写成「移出 0 条」，用户读到的是「这个按钮没生效」。
      var n = it.folded || 0;
      if (n > 0) return '移出 ' + n + ' 条';
      return it.mode === 'force' ? '只改写文本，没移出整行' : '只在内存里折，未改动库里的行';
    }
    return it.blockedText || it.blocked || '未动手';
  }

  /** target 那一格说的是动的哪份数据，两种的落库效果完全不同，不能混称「压缩」。 */
  function cxhTargetText(t) {
    if (t === 'input') return '本轮上游投递';
    return '会话历史';
  }

  function cxhTime(ms) {
    if (!ms) return '—';
    try { return new Date(Number(ms)).toLocaleString(); } catch (e) { return String(ms); }
  }

  /** 当时生效的那份参数快照摊成人读的 k=v。解析不出来就整串照抄，绝不静默丢掉那一格。 */
  function cxhParamsText(raw) {
    if (!raw) return '未记参数快照';
    var o = null;
    try { o = JSON.parse(raw); } catch (e) { return String(raw); }
    if (!o || typeof o !== 'object') return String(raw);
    var parts = [];
    Object.keys(o).forEach(function (k) {
      var v = o[k];
      if (v === '' || v == null) return;
      parts.push(k + '=' + (typeof v === 'object' ? JSON.stringify(v) : v));
    });
    return parts.length ? parts.join(' · ') : '未记参数快照';
  }

  /** cxhShell 惰性建弹窗壳子。形状＝那三张维护窗体同一种（.modal.region + qp-head），
   *  所以必须挂进 section.layout 而不是 body：覆盖范围由网格表达（grid-column: 2 / -1），
   *  挂到 body 下面那三条几何就落不到那块地上，而 HTML 看起来一模一样。
   *  建壳发生在首次点开，bindModals 那批监听早在启动时就绑完了，因此这一张自己接上同一条出口：
   *  钮带 data-close + 这里补一个 closest 监听，写法与 bindModals 里那条逐字对齐。 */
  function cxhShell() {
    if (cxhEls) return cxhEls;
    var root = document.createElement('div');
    root.className = 'modal region';
    root.id = 'ctxCompactionModal';
    root.hidden = true;
    root.innerHTML =
      '<div class="modal-box">' +
      '<div class="modal-head qp-head"><span class="qp-title">压缩前后对比</span>' +
      '<span class="cxh-sub"></span><span class="spacer"></span>' +
      '<button type="button" class="qp-close" data-close title="关闭（Esc）" aria-label="关闭">' + QP_CLOSE_SVG + '</button>' +
      '</div>' +
      '<div class="modal-body">' +
      '<div class="mowen-content"><div class="cxh-body"></div></div>' +
      '</div>' +
      '</div>';
    $('.layout').appendChild(root);
    root.addEventListener('click', function (e) {
      if (e.target === root) { cxhClose(); return; }
      if (e.target.closest && e.target.closest('[data-close]')) cxhClose();
    });
    // Esc 走自己这条而不是 bindModals 那条「.modal 一次全关」：那张只置 hidden，
    // 而 cxhClose 还要清 cxhOpen / cxhOnly —— 漏清就是下次打开时「只看这条」的筛选留在一份新名单上。
    // 所以必须在**捕获**阶段截住冒泡那条（口径同 #ctxCompactionModal 那两层）。
    document.addEventListener('keydown', function (e) {
      if (root.hidden || e.key !== 'Escape') return;
      e.stopPropagation();
      e.preventDefault();
      cxhClose();
    }, true);
    cxhEls = {
      root: root,
      sub: root.querySelector('.cxh-sub'),
      body: root.querySelector('.cxh-body')
    };
    return cxhEls;
  }

  function cxhClose() {
    var s = cxhShell();
    s.root.hidden = true;
    s.body.innerHTML = '';
    cxhRows = [];
    cxhOpen = {};
    cxhOnly = '';
    cxhLast = { hist: null, folded: null };
  }

  /**
   * 打开「压缩前后对比」。两个接口一起问：一份压缩事件流水 + 一份当前已移出的行。
   *
   * 只在打开时读一次，不参与用量面板那 1.5s 的轮询 —— 这一支敢把整段原文带回来，
   * 正因为没有人按秒问它。
   */
  function openCtxCompactionDialog() {
    if (!S.worker || cxhBusy) return;
    var s = cxhShell();
    cxhBusy = true;
    s.sub.textContent = '正在读取…';
    s.body.innerHTML = '';
    s.root.hidden = false;
    var q = '?sessionId=' + encodeURIComponent(S.sessionId || '');
    var base = API + '/' + S.worker.id;
    Promise.all([
      api('GET', base + '/context-compactions' + q),
      api('GET', base + '/context-folded' + q)
    ]).then(function (rs) {
      cxhBusy = false;
      cxhRender(rs[0] || {}, rs[1] || {});
    }, function (e) {
      cxhBusy = false;
      s.sub.textContent = '';
      s.body.innerHTML = '';
      s.body.appendChild(el('div', 'bp-hint', (e && e.message) || '读不出压缩记录。'));
    });
  }

  /** 上半：压过哪几次。每行一次压缩，前后两个时刻的读数并排放，不做任何本地换算。 */
  function cxhRenderHistory(list) {
    var wrap = el('div', 'cxh-sec');
    wrap.appendChild(el('div', 'cxh-sec-title', '压缩记录'));
    if (!list.length) {
      wrap.appendChild(el('div', 'bp-hint', '这个会话还没有压缩记录。'));
      return wrap;
    }
    var table = el('table', 'cxh-hist');
    list.forEach(function (it) {
      var tr = document.createElement('tr');
      tr.className = 'cxh-hist-row' + (cxhOpen[it.id] ? ' cxh-hist-open' : '');
      var cell = function (cls, txt, title) {
        var td = document.createElement('td');
        td.className = cls;
        td.textContent = txt;
        if (title) td.title = title;
        return td;
      };
      // 那一行本身就是开关：明细里那些数（阈值、参数、这一次移走了哪几条）没有别的出口。
      tr.title = '点开看这一次的明细（阈值 · 生效参数 · 移走的每一条）';
      tr.appendChild(cell('cxh-when', (cxhOpen[it.id] ? '▾ ' : '▸ ') + cxhTime(it.createdAt)));
      tr.appendChild(cell('cxh-kind', cxhTargetText(it.target) + ' · ' + (it.mode || '—')));
      tr.appendChild(cell(it.acted ? 'cxh-did' : 'cxh-did cxh-did-none', cxhActionText(it)));
      // 前后两个时刻：这两个数出自同一次压缩的同一个估算器，所以能直接并排放。
      tr.appendChild(cell('cxh-num', fmtChars(it.estBefore || 0) + ' → ' + fmtChars(it.estAfter || 0) + ' t',
        '压缩前后整份历史的 token 估算（判据看到的那一对）'));
      tr.appendChild(cell('cxh-num', fmtChars(it.lenBefore || 0) + ' → ' + fmtChars(it.lenAfter || 0) + ' 字',
        '压缩前后那份快照的字符数（人在这份数据里数得出来的口径）'));
      table.appendChild(tr);
      if (cxhOpen[it.id]) table.appendChild(cxhDetailRow(it));
      tr.addEventListener('click', function () {
        if (cxhOpen[it.id]) { delete cxhOpen[it.id]; } else { cxhOpen[it.id] = true; }
        cxhRender(cxhLast.hist, cxhLast.folded);
      });
    });
    wrap.appendChild(table);
    return wrap;
  }

  /** 一次压缩的明细：整行铺开，因为「哪一次压坏了什么」要一次看全，不该再点第二层。 */
  function cxhDetail(it) {
    var box = el('div', 'cxh-detail-box');
    var kv = function (k, v, title) {
      if (v === '' || v == null) return;
      var row = el('div', 'cxh-kv');
      row.appendChild(el('span', 'cxh-kv-k', k));
      var val = el('span', 'cxh-kv-v', v);
      if (title) val.title = title;
      row.appendChild(val);
      box.appendChild(row);
    };
    kv('归属', cxhTargetText(it.target) + ' · ' + (it.mode || '—')
      + (it.round ? ' · 第 ' + it.round + ' 轮' : '')
      + (it.runId ? ' · 画布 run ' + it.runId : ''),
      it.runId ? '这一条出自画布那一次执行' : '自动路径的记录不属于任何节点执行');
    kv('是否动手', it.acted ? '动了手' : '未动手');
    if (!it.acted) kv('为什么没动', it.blockedText || it.blocked || it.reason || '未记原因');
    else if (it.reason) kv('附言', it.reason);
    kv('水位', fmtChars(it.estBefore || 0) + ' / 阈值 ' + fmtChars(it.threshold || 0) + ' tokens',
      '判据看到的是这一对：压之前的估算与当时生效的窗口阈值');
    kv('字符比', (it.ratio != null ? Number(it.ratio).toFixed(3) : '—') + '（压后 / 压前）',
      '由审计行当场算：len_after / len_before。大于 1 是压完反而更长（摘要块比省掉的原文大）');
    kv('生效参数', cxhParamsText(it.params), '这一次真正生效的那份旋钮（含节点级覆盖）');
    // 这一次移走的每一条：名单在审计行里（folded_ids_json），原文在下面的现值里，
    // 两边按 compactionId 配对。放回去的那几条已经不在这份现值清单里了，所以只能报数不能列文。
    var mine = cxhFoldedOf(it.id);
    if ((it.folded || 0) > 0) {
      kv('这一次移走', mine.length + ' 条还在移出状态（当场共 ' + it.folded + ' 条）',
        '差额是后来被放回的行 —— 放回去之后它们就不再出现在下面的清单里，原文一条没少');
      if (mine.length) {
        var box2 = el('div', 'cxh-mini');
        mine.forEach(function (m) { box2.appendChild(cxhMiniRow(m)); });
        box.appendChild(box2);
      }
    }
    var btn = mkBtn('只看这一次移出的', 'btn tiny ghost', function (e) {
      if (e && e.stopPropagation) e.stopPropagation();
      cxhOnly = it.id;
      cxhRender(cxhLast.hist, cxhLast.folded);
    });
    box.appendChild(btn);
    return box;
  }

  function cxhDetailRow(it) {
    var tr = document.createElement('tr');
    tr.className = 'cxh-detail';
    var td = document.createElement('td');
    td.className = 'cxh-detail-cell';
    td.colSpan = 5;
    td.appendChild(cxhDetail(it));
    tr.appendChild(td);
    return tr;
  }

  /** 属于某一次压缩、且当前仍在移出状态的那些行。配对靠后端算好的 compactionId。 */
  function cxhFoldedOf(cid) {
    if (!cid) return [];
    var all = (cxhLast.folded && cxhLast.folded.items) || [];
    return all.filter(function (m) { return m && m.compactionId === cid; });
  }

  /** 明细里的紧凑一行：认得出是哪条就够，全文在下面那份清单里。 */
  function cxhMiniRow(m) {
    var text = (m.content || '').replace(/\s+/g, ' ').trim();
    var head = m.role + ' #' + (m.seq != null ? m.seq : '—') + ' · ' + fmtChars(Number(m.tokens) || 0) + ' t';
    return el('div', 'cxh-mini-row', head + ' · ' + (text ? text.slice(0, 90) : '（无正文）'));
  }

  /** 下半：当前已移出的行，逐条可勾回。原文取自 messages 现值，不是压缩当场那份截断快照。 */
  function cxhRenderFolded(d, byId) {
    var rows = d.items || [];
    var shown = cxhOnly ? rows.filter(function (m) { return m && m.compactionId === cxhOnly; }) : rows;
    cxhRows = shown;
    var wrap = el('div', 'cxh-sec');
    var title = el('div', 'cxh-sec-title', '已移出上下文的记录');
    wrap.appendChild(title);
    if (!rows.length) {
      wrap.appendChild(el('div', 'bp-hint',
        '没有已移出的记录。手动压缩折掉的行会列在这里，行本身从没被删除，聊天记录里照旧看得见。'));
      return wrap;
    }
    // 代价要显式给：这一列的量是「放回它们之后上下文会大多少」的唯一出处（后端按行 tokens 累加）。
    wrap.appendChild(el('div', 'bp-hint',
      '共 ' + rows.length + ' 条 · 放回后上下文约 +' + fmtChars(Number(d.tokens) || 0)
      + ' tokens。这些行没有从库里删除，只是不再进入模型上下文。'));
    if (Number(d.unattributed) > 0) {
      wrap.appendChild(el('div', 'cxh-warn',
        '其中 ' + d.unattributed + ' 条查不到是哪一次压缩移出的（那次还没记名单），只能逐条挑。'));
    }
    if (cxhOnly) {
      var bar = el('div', 'cxh-filter');
      bar.appendChild(el('span', 'cxh-filter-lab',
        '只看 ' + ((byId && byId[cxhOnly]) || '那一次') + ' 移出的 ' + shown.length + ' 条（会话共 ' + rows.length + ' 条）'));
      bar.appendChild(mkBtn('清除筛选', 'btn tiny ghost', function () { cxhOnly = ''; cxhRender(cxhLast.hist, cxhLast.folded); }));
      wrap.appendChild(bar);
      if (!shown.length) {
        wrap.appendChild(el('div', 'bp-hint', '那一次移出的行现在都不在移出状态里（后来被放回了，或者是 v16 之前那批没记名单的）。'));
        return wrap;
      }
    }
    var list = el('div', 'cxh-list');
    shown.forEach(function (m) { list.appendChild(cxhRow(m, byId)); });
    wrap.appendChild(list);

    var foot = el('div', 'cxh-foot');
    var all = document.createElement('input');
    all.type = 'checkbox';
    all.className = 'cxh-checkall';
    all.addEventListener('change', function () {
      list.querySelectorAll('.cxh-check').forEach(function (cb) { cb.checked = all.checked; });
    });
    var lab = el('span', 'cxh-checkall-lab', '全选');
    lab.insertBefore(all, lab.firstChild);
    foot.appendChild(lab);
    var selBtn = mkBtn('恢复所选', 'btn primary', function () {
      var ids = [];
      list.querySelectorAll('.cxh-check').forEach(function (cb) {
        if (cb.checked && cb.value) ids.push(cb.value);
      });
      cxhRestore(ids);
    });
    var allBtn = mkBtn('全部恢复', 'btn ghost', function () { cxhRestore([]); });
    // 「全部恢复」传空 ids，由后端按这个会话当前全部已移出的行来放：
    // 这里不能拿 rows.length 当总数传，那样界面若被截断就变成一次静默的漏恢复。
    allBtn.title = '放回这个会话当前全部已移出的记录（不是只放列表里看得见的这些）';
    foot.appendChild(selBtn);
    foot.appendChild(allBtn);
    wrap.appendChild(foot);
    return wrap;
  }

  function cxhRow(m, byId) {
    var row = el('div', 'cxh-row');
    var cb = document.createElement('input');
    cb.type = 'checkbox';
    cb.className = 'cxh-check';
    cb.value = m.id || '';
    row.appendChild(cb);
    var meta = el('div', 'cxh-meta');
    meta.appendChild(el('span', 'cxh-role', m.role || '—'));
    if (m.name) meta.appendChild(el('span', 'cxh-name', m.name));
    meta.appendChild(el('span', 'cxh-seq', '#' + (m.seq != null ? m.seq : '—')));
    meta.appendChild(el('span', 'cxh-tok', fmtChars(Number(m.tokens) || 0) + ' t'));
    // 字符数是这一行本地就量得出的第二个口径：token 是估算，人在这里数得出来的是字符。
    meta.appendChild(el('span', 'cxh-chars', String((m.content || '').length) + ' 字'));
    meta.appendChild(el('span', 'cxh-at', cxhTime(m.createdAt)));
    if (m.taskId) {
      var task = el('span', 'cxh-task', '任务 ' + m.taskId);
      task.title = '这一行属于任务 ' + m.taskId + '（同一次运行的行共享它）';
      meta.appendChild(task);
    }
    // 「是哪一次压缩把它移出去的」——后端已经把这条归属算好了（compactionId）。
    // 标签只报那一次的**时刻**：一个 opaque id 人读不出任何东西，而时刻与上半区那一行对得上。
    // 认不出归属的那几条（v16 之前的存量行）不带这一枚，由上面那句 unattributed 统一交代。
    var from = m.compactionId && byId && byId[m.compactionId];
    if (from) {
      var fromTag = el('span', 'cxh-from', from);
      fromTag.title = '属于压缩记录 ' + m.compactionId;
      meta.appendChild(fromTag);
    }
    row.appendChild(meta);
    // 整段原文就地展开，不折叠：这一族的存在理由就是「让人看清被移走的是什么」，
    // 折叠起来的原文等于还是要他点一下才敢恢复。
    var pre = el('pre', 'cxh-text', m.content || '');
    if (!m.content) pre.textContent = '（这条消息没有正文）';
    row.appendChild(pre);
    return row;
  }

  function cxhRender(hist, folded) {
    var s = cxhShell();
    cxhLast = { hist: hist || {}, folded: folded || {} };
    s.sub.textContent = '压掉的行不删，只是不再进入模型上下文';
    s.body.innerHTML = '';
    var items = cxhLast.hist.items || [];
    // 上半区那一行与下半区那枚标签共用这一份 id→时刻的对照。列表本身就是新→旧，
    // 所以上半区第 k 行与下半区标着同一时刻的那几条，说的就是同一次压缩。
    var byId = {};
    items.forEach(function (it) { if (it && it.id) byId[it.id] = cxhTime(it.createdAt); });
    s.body.appendChild(cxhRenderHistory(items));
    s.body.appendChild(cxhRenderFolded(cxhLast.folded, byId));
  }

  /**
   * 放回。ids 为空 = 全部恢复（后端解释，见 agent 层 RestoreContextRows）。
   *
   * 服务端那道 409 不是多余的：按钮禁用只看这一台浏览器的 S.busy，同一个会话可能在别的标签页
   * 或后台任务里正在跑。那一次按下必须如实报回来，不能显示成「放好了」。
   */
  function cxhRestore(ids) {
    if (!S.worker || cxhBusy) return;
    cxhBusy = true;
    var s = cxhShell();
    s.sub.textContent = '正在放回…';
    return api('POST', API + '/' + S.worker.id + '/context-restore',
      { sessionId: S.sessionId || '', ids: ids || [] }).then(function (r) {
      cxhBusy = false;
      toast(cxhResultText(r), (r && r.restored > 0) ? 'ok' : 'err');
      if (!r || r.restored > 0) {
        // 放回改的就是这一族列出来的东西，两个接口都要重问一遍；面板那行计数也要跟着换，
        // 而它住在 context-usage 的回包里，所以连它一起重读。
        loadCtxUsage().catch(function () {});
        openCtxCompactionDialog();
      } else {
        s.sub.textContent = (r && r.blockedText) || '没有改动任何记录';
      }
    }, function (e) {
      cxhBusy = false;
      s.sub.textContent = '';
      fail(e);
    });
  }

  /** 一次放回的回包话术。restored=0 必须说清为什么，且不能报出一个假的读数变化。 */
  function cxhResultText(r) {
    if (!r) return '放回未返回读数';
    if (r.restored > 0) {
      var reading = r.readingUpdated
        ? ' · 面板读数已按放回后的上下文重量过，顶部百分比清成「尚无回传」'
        : ' · 但面板读数没能刷新，上面那些数还是放回之前的';
      return '已放回 ' + r.restored + ' 条'
        + (r.requested > r.restored ? '（点名 ' + r.requested + ' 条，其余本来就在上下文里）' : '')
        // kept 是放回之后真正进入上下文的全部条数（后端现读 CountContext，不是「之前 + 改到」）：
        // 少了这一格，用户只知道「放回了 2 条」，不知道这一放把水位推回了哪里。
        + ' · 上下文里现有 ' + (r.kept || 0) + ' 条'
        + ' · 估算 ' + fmtChars(r.estBefore || 0) + '→' + fmtChars(r.estAfter || 0) + ' tokens' + reading;
    }
    return r.blockedText || ('没有放回任何记录（' + (r.blocked || '未知原因') + '）');
  }
