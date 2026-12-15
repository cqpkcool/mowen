  // ==================== 运行时弹窗整扇可拖（2026-11-12 用户裁定）====================
  // 截图里的「弹出工具栏」＝ .modal.dialog-overlay 这一类运行时造的窗（用法 / 模板库 /
  // 工作流属性 / 确认 / 输入…）。拖它的 .modal-head，整扇 .modal-box 跟着走。
  // 走 document 委托而不是在 wfDialog / confirmDialog / promptDialog 三个工厂各接一遍：
  // 以后新加的入口只要沿用这套 DOM 就自动可拖，不会出现「换了皮却拖不动」的半截窗。
  // 位移只写 transform，不动 .modal 的 flex 居中布局流；关闭整扇时 .modal-box 一起移除，
  // 不留全局监听状态（pointermove 里用 isConnected 兜住「拖到一半被关掉」）。
  (function bindRuntimeDialogDrag() {
    var st = null;
    function finish() {
      if (!st) return;
      st.box.classList.remove('dlg-dragging');
      st = null;
    }
    document.addEventListener('pointerdown', function (e) {
      if (e.button !== 0 || st || !e.target || !e.target.closest) return;
      // × / 输入框 / 链接自有语义，别把它们的点击吞成拖动起点。
      if (e.target.closest('button, a, input, select, textarea, label, [contenteditable]')) return;
      var head = e.target.closest('.modal.dialog-overlay > .modal-box > .modal-head');
      if (!head) return;
      var box = head.parentElement;
      if (!box || !box.classList || !box.classList.contains('modal-box')) return;
      var m = /translate\((-?[\d.]+)px,\s*(-?[\d.]+)px\)/.exec(box.style.transform || '');
      var x = m ? parseFloat(m[1]) : 0, y = m ? parseFloat(m[2]) : 0;
      st = { head: head, box: box, sx: e.clientX, sy: e.clientY, bx: x, by: y, dx: x, dy: y };
      try { head.setPointerCapture(e.pointerId); } catch (_) { /* 老 WebView 没这 API 也能靠委托收 move */ }
      box.classList.add('dlg-dragging');
      e.preventDefault();
    });
    document.addEventListener('pointermove', function (e) {
      if (!st) return;
      if (!st.head.isConnected) { finish(); return; }
      var nx = st.bx + e.clientX - st.sx, ny = st.by + e.clientY - st.sy;
      var px = st.dx, py = st.dy;
      st.dx = nx; st.dy = ny;
      st.box.style.transform = 'translate(' + nx + 'px, ' + ny + 'px)';
      // 至少留 80px 标题条在视口里，别把窗拖得找不回来；越界就退回上一帧。
      var r = st.box.getBoundingClientRect();
      if (r.right < 80 || r.left > window.innerWidth - 80 ||
          r.bottom < 40 || r.top > window.innerHeight - 40) {
        st.dx = px; st.dy = py;
        st.box.style.transform = 'translate(' + px + 'px, ' + py + 'px)';
      }
    });
    document.addEventListener('pointerup', finish);
    document.addEventListener('pointercancel', finish);
  })();

  // ==================== 自定义对话框（替代原生 confirm / prompt）====================

  /**
   * 自定义确认对话框。返回 Promise<boolean>，true=确定，false=取消/关闭。
   * 与现有 .modal 样式体系一致，不使用浏览器原生 window.confirm。
   * ⚠ dialog-overlay 那一档不是装饰：这张窗的宿主可能是一层 z 比 .modal 基线（50）高得多的覆盖区
   *   （模型配置值表 122 / 文件弹窗 9999 / Qdrant 面板 120…），少了那一档就画在宿主底下，
   *   点确认没有可见反应、请求也从不发出。判据见 style.css/05 的 .modal.dialog-overlay 注释。
   */
  function confirmDialog(msg) {
    return new Promise(function (resolve) {
      var overlay = document.createElement('div');
      overlay.className = 'modal dialog-overlay';
      var box = document.createElement('div');
      box.className = 'modal-box';
      box.style.width = '400px';

      var head = el('div', 'modal-head');
      head.appendChild(document.createTextNode('确认'));
      var closeBtn = document.createElement('button');
      closeBtn.className = 'x';
      closeBtn.textContent = '\u00d7';
      closeBtn.addEventListener('click', function () { overlay.remove(); resolve(false); });
      head.appendChild(closeBtn);

      var body = el('div', 'modal-body');
      // 内距不再在这里 inline 写死：2026-11-08 起 .modal.dialog-overlay 这一族统一走
      // style.css/04 末尾的 --dlg-body-pad（18px），与 wfDialog / promptDialog 同一套皮。
      body.style.fontSize = '14px';
      body.style.lineHeight = '1.6';
      body.style.color = 'var(--text)';
      // 调用方在文案里用 \n 分「问句 / 后果」两行（原生 confirm 天生换行）；正文默认 white-space
      // 是 normal，那枚 \n 会被折成一个空格，两行并成一行。pre-line 只认换行、不认连续空格。
      body.style.whiteSpace = 'pre-line';
      body.textContent = msg;

      var foot = el('div', 'modal-foot');
      foot.style.justifyContent = 'flex-end';
      var btnOk = mkBtn('确定', 'btn primary', function () { overlay.remove(); resolve(true); });
      var btnCancel = mkBtn('取消', 'btn ghost', function () { overlay.remove(); resolve(false); });
      foot.appendChild(btnCancel);
      foot.appendChild(btnOk);

      box.appendChild(head);
      box.appendChild(body);
      box.appendChild(foot);
      overlay.appendChild(box);

      // 点击遮罩层关闭（视为取消）
      overlay.addEventListener('click', function (e) { if (e.target === overlay) { overlay.remove(); resolve(false); } });

      document.body.appendChild(overlay);
      // 聚焦确定按钮，支持 Enter 键
      btnOk.focus();
      // Escape 只收这一张：bindModals 在 document 上挂了一条「Esc 关掉所有 .modal」，而这张
      // 自己也是 .modal —— 不拦冒泡的话，一次 Escape 把确认框和把它呼出来的宿主窗一起关掉，
      // 与库里「叠着那两层要各关各的」那条口径相反（右键菜单那一条也是靠 stopPropagation 拿回来的）。
      overlay.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); btnOk.click(); }
        if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); btnCancel.click(); }
      });
    });
  }

  /**
   * 自定义输入对话框。返回 Promise<string|null>，null=取消/关闭。
   * 与现有 .modal 样式体系一致，不使用浏览器原生 window.prompt。
   * ⚠ dialog-overlay 与 Escape 那两条与 confirmDialog 同因，见上面那两处注释。
   */
  function promptDialog(msg, defaultVal) {
    defaultVal = defaultVal || '';
    return new Promise(function (resolve) {
      var overlay = document.createElement('div');
      overlay.className = 'modal dialog-overlay';
      var box = document.createElement('div');
      box.className = 'modal-box';
      box.style.width = '420px';

      var head = el('div', 'modal-head');
      head.appendChild(document.createTextNode('输入'));
      var closeBtn = document.createElement('button');
      closeBtn.className = 'x';
      closeBtn.textContent = '\u00d7';
      closeBtn.addEventListener('click', function () { overlay.remove(); resolve(null); });
      head.appendChild(closeBtn);

      var body = el('div', 'modal-body');
      var label = el('label', '', msg);
      var input = document.createElement('input');
      input.type = 'text';
      input.value = defaultVal;
      input.style.width = '100%';
      label.appendChild(input);
      body.appendChild(label);

      var foot = el('div', 'modal-foot');
      foot.style.justifyContent = 'flex-end';
      var btnOk = mkBtn('确定', 'btn primary', function () { overlay.remove(); resolve(input.value.trim() || null); });
      var btnCancel = mkBtn('取消', 'btn ghost', function () { overlay.remove(); resolve(null); });
      foot.appendChild(btnCancel);
      foot.appendChild(btnOk);

      box.appendChild(head);
      box.appendChild(body);
      box.appendChild(foot);
      overlay.appendChild(box);

      overlay.addEventListener('click', function (e) { if (e.target === overlay) { overlay.remove(); resolve(null); } });

      document.body.appendChild(overlay);
      // 自动聚焦输入框并全选
      input.focus();
      input.select();
      // Enter 确认、Escape 取消（Escape 同样只收这一张，理由见 confirmDialog 里那条）
      input.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); btnOk.click(); }
        if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); btnCancel.click(); }
      });
    });
  }

  function closeCurrentChat() {
    // 主动断开旧流、清运行态，回到空态（中间 chat 区隐藏）
    resetChatState();
    S.worker = null;
    S.sessionId = '';
    localStorage.removeItem(LS_WORKER);
    localStorage.removeItem(LS_SESSION);
    clearAttachments();
    renderWorkers();
    renderChatHeader();
    setChatEnabled(false);
  }

  // ============================================================ 上下文用量（输入框行那枚进度条 + 它的悬停窗体）
  var S_ctxUsage = null; // 缓存最近一次数据
  var ctxLoaded = false;  // 是否已加载过（避免每次悬停都发一次请求）
  var ctxLoadErr = '';    // 最近一次读数请求为什么没拿到数——空态必须说得出这一句
  var ctxCatPopupEscHandler = null;  // 「分类详情」弹窗的 ESC 关闭处理器（模块级，便于上层弹窗打开时拦截）
  // 手动压缩的进行中标记：窗体每 1.5s 就会被重画一次（流式期取数），按钮是每次新建的 DOM，
  // 只靠 disabled 属性挡不住「重画后又能点一下」，所以这一格状态必须住在模块级。
  var ctxCompacting = false;

  /** 加载上下文用量读数：一次回包同时喂进度条和它的悬停窗体（同一份数据的两个尺寸）。 */
  function loadCtxUsage() {
    // 进度条先用「手上已有的那份」重画一次：第一次调用时手上没有，画出来的就是灰「—」+「正在读取」；
    // 之后每次刷新（含流式期 1.5s 节流）保持上一个读数，等回包再换，避免每 1.5s 闪一次空窗。
    paintCtxGauge(S_ctxUsage);
    // sessionId 必须带上：后端在缺这个参数时回落 default 会话（worker_query_handler 的 contextUsage），
    // 于是「在 A 会话里聊、面板显示 default 会话的用量」。进度条要贴着当前会话走，窗体同理。
    var url = API + '/' + S.worker.id + '/context-usage?sessionId=' + encodeURIComponent(S.sessionId || '');
    return api('GET', url)
      .then(function (d) {
        S_ctxUsage = d; ctxLoaded = true; ctxLoadErr = '';
        paintCtxGauge(d);
      })
      .catch(function (e) {
        // 不再回落本地估算：兜底数在窗体上长得和实测一模一样，读的人和判据都以为量到了东西
        S_ctxUsage = null;
        ctxLoaded = true;
        ctxLoadErr = '用量读数不可用：' + ((e && e.message) || '后端未返回读数') + '（此处不做本地估算）。';
        paintCtxGauge(null);
      });
  }

  /** ctxLevel 水位分档（60% / 85%）。面板那根条和进度条这一格必须同一档，
   *  否则同一份读数在两处显示成不同颜色，读的人会以为换了个会话。 */
  function ctxLevel(pct) {
    return pct < 60 ? 'low' : (pct < 85 ? 'mid' : 'high');
  }

  /**
   * 渲染上下文用量读数，写进进度条的悬停窗体。这里就是唯一的读面（dock 那份面板已删），
   * 分类详情交互长在它身上。
   * @param host 写进哪个容器（#ctxGaugePop）。
   * 数据格式：{ available, sentTokens, totalTokens, usedTokens, estAfter, threshold,
   *            compressCount, lastStage, segmentsOk, compression:{...},
   *            categories: [{ name, label, color, pct, tokens, chars, source, textPreview? }] }
   * 每一格都是后端从 messages_compactions 那一行读出来的，这里只做排版，不现算任何读数。
   */
  function renderCtxUsage(d, host) {
    var body = host;
    if (!body) return;
    if (!d || !d.available) {
      body.innerHTML = '<div class="ctx-empty">'
        + escHtml((d && d.detail) || '这个会话还没有用量读数') + '</div>';
      return;
    }

    var maxTok = d.totalTokens || 0;
    var usedTok = d.usedTokens || 0;      // 提交前整份请求的估算（含工具与系统块）
    var sentTok = d.sentTokens || 0;      // 真 tokenizer 回传值；0 = 这一格还没有读数
    var estAfter = d.estAfter || 0;
    var sentPct = maxTok > 0 ? ((sentTok / maxTok) * 100).toFixed(1) : '0.0';
    var level = ctxLevel(Number(sentPct));
    var cats = d.categories || [];
    var sentSource = d.sentSource || 'none';
    var comp = d.compression || {};

    // 顶部百分比只在量到真实发送量时才有意义；没有 provider 回传就没有分子。
    var pctHtml;
    if (sentTok > 0) {
      pctHtml = '<div class="ctx-pct">' + sentPct + '%</div>';
    } else {
      pctHtml = '<div class="ctx-pct">—</div>';
    }
    var srcLabel = sentSource === 'usage' ? 'provider 回传' : '尚无回传（模型未上报 token 用量）';

    // 提交前压缩：这一行的 compressCount 只统计提交前那一条路径（会话内自动折叠另记 context_compactions）。
    var compText = '提交前压缩未触发';
    if (comp.count > 0) {
      compText = '提交前压缩 ' + comp.count + ' 次';
      if (comp.lastStage) compText += ' · 最近一级 ' + comp.lastStage;
      if (estAfter > 0) compText += ' · 最近 ' + fmtChars(comp.estBefore || usedTok) + ' → ' + fmtChars(estAfter) + ' tokens';
    }

    // 估算与实测的偏差：两条读数出自同一次提交才有可比性，否则不显示（不拿旧值凑一个数）。
    var errText = '';
    if (comp.count > 0 && estAfter > 0 && sentTok > 0) {
      var diff = estAfter - sentTok;
      var dpct = sentTok > 0 ? (Math.abs(diff) / sentTok * 100).toFixed(1) : '0.0';
      errText = '<div class="ctx-sub-detail">估算误差 ' + (diff >= 0 ? '+' : '-') + fmtChars(Math.abs(diff))
        + ' tokens（' + dpct + '%）：估算 ' + fmtChars(estAfter) + ' / 实测 ' + fmtChars(sentTok) + '</div>';
    }

    var html = '<div class="ctx-total">';
    html += pctHtml;
    html += '<div class="ctx-pct-detail">' + (sentTok > 0 ? '实际发送 ' : '实际发送无读数 · ')
      + fmtChars(sentTok) + '/' + fmtChars(maxTok) + ' tokens（' + srcLabel + '）</div>';
    html += '<div class="ctx-bar-wrap"><div class="ctx-bar-fill ' + level + '" style="width:'
      + Math.min(sentTok > 0 ? sentPct : 0, 100) + '%"></div></div>';
    html += '<div class="ctx-sub-detail">本次提交前估算 ' + fmtChars(usedTok) + ' tokens · ' + compText + '</div>';
    html += errText;
    if (d.threshold > 0) {
      html += '<div class="ctx-sub-detail">触发阈值 ' + fmtChars(d.threshold) + ' tokens'
        + (d.truncated ? ' · 最近一次已截断兜底' : '') + '</div>';
    }
    if (d.segmentsOk === false) {
      html += '<div class="ctx-sub-detail">⚠ 分段读数与总量不等（Σ分段 ≠ 估算总量），本次读数不可用于决策。</div>';
    }
    html += '</div>';

    // 分类列表 —— 各分类 pct 与顶部同一个分母（当次落库的窗口 token），合计即真实占比之和。
    // 只有「连接器及MCP」这一格后端给 null：不是 0，是「这一格没有独立读数」（它已并入工具段）。
    // 用户记忆 / 记忆注入两格是真的分段读数，0 就表示这次确实没花 —— 别和 null 混着看。
    if (cats.length) {
      var catSumPct = cats.reduce(function (s, c) { return s + (c.pct != null ? c.pct : 0); }, 0);
      var sumLabel = catSumPct > 0 ? catSumPct.toFixed(1) + '%' : '\u2014';
      html += '<div class="ctx-cat-section-label">内容占用（占窗口 ' + sumLabel + '）</div>';
      html += '<ul class="ctx-cat-list">';
      cats.forEach(function (c, ci) {
        var mid = c.tokens != null ? fmtChars(c.tokens) + ' tokens' : '无读数';
        html += '<li class="ctx-cat-item" data-cat-idx="' + ci + '" data-cat-name="' + escHtml(c.name || '') + '">';
        html += '<span class="ctx-cat-dot" style="background:' + (c.color || '#888') + '"></span>';
        html += '<span class="ctx-cat-name">' + escHtml(c.label || c.name) + '</span>';
        html += '<span class="ctx-cat-preq">' + mid + '</span>';
        html += '<span class="ctx-cat-pct">' + (c.pct != null ? c.pct.toFixed(1) + '%' : '\u2014') + '</span>';
        html += '</li>';
      });
      html += '</ul>';
    }

    // 手动压缩这一会话的历史。按下去压的是**库里的上下文成员**（被折掉的那几条置 in_context=0，
    // 行不删、聊天气泡一条不少）。按完这一格会立刻变：「提交前估算」按折叠后的上下文重新量过并落库
    // （2026-10-06 按用户裁定补的），顶部那枚 provider 回传的大百分比则清成「— · 尚无回传」——
    // 旧发送量描述的是已经换掉的那份请求，留着就是拿旧读数冒充新的，等下一轮真提交才重新有数。
    //
    // 运行中不再禁用（2026-10-08 用户裁定「立即生效」）：改的是「哪几条进上下文」，每回合都重新
    // 查库组装，所以从本轮后续回合起就生效 —— 按钮的唯一禁用理由是「这一次压缩还在飞」。
    html += '<div class="ctx-compact-row">';
    html += '<button type="button" class="ctx-compact-btn"'
      + (ctxCompacting ? ' disabled' : '') + '>'
      + (ctxCompacting ? '压缩中…' : '手动压缩') + '</button>';
    html += '<span class="ctx-compact-hint">'
      + (S.busy ? '运行中立即生效，本轮后续回合即用新上下文' : '压掉的行不删，聊天记录照旧可见') + '</span>';
    // 上下文消息管理入口（编辑 / 移出 / 彻底删除 / 新增）：压的是「哪几条进上下文」这一列的邻居
    // —— 它管的是上下文行本身。同一条裁定：运行中不再禁用（否则用户看着本轮跑不了却什么也查不了）。
    html += '<button type="button" class="ctx-compact-btn ctx-msgs-btn" style="margin-left:auto">上下文消息</button>';
    html += '</div>';

    // 压缩前后对比的入口。两个数都是零就整行不渲染（这个会话既没压过、也没有已移出的行，
    // 挂一个点开是空表的按钮等于多一枚常驻元素）；否则点开看的是两份数据：压过哪几次、
    // 当前哪几条不进了（可逐条放回）。见同目录 02b-ctx-compaction-history.js。
    var foldedN = d.outOfContext || 0;
    if (foldedN > 0 || (d.compactionCount || 0) > 0) {
      html += '<div class="ctx-folded-row"><button type="button" class="ctx-folded-btn">'
        + (foldedN > 0 ? '已移出 ' + foldedN + ' 条 · 压缩前后对比' : '压缩前后对比')
        + '</button></div>';
    }

    body.innerHTML = html;

    // 绑定分类项点击 → 弹出详情窗体（公式 / 文本长度 / 文本来源 / 文本预览 / 参数来源）
    body.querySelectorAll('.ctx-cat-item').forEach(function (item) {
      item.addEventListener('click', function () {
        var idx = this.getAttribute('data-cat-idx');
        openCtxCatPopup(idx);
      });
    });
    var compactBtn = body.querySelector('.ctx-compact-btn');
    if (compactBtn) {
      compactBtn.addEventListener('click', function () { compactContextNow(); });
    }
    var foldedBtn = body.querySelector('.ctx-folded-btn');
    if (foldedBtn) {
      foldedBtn.addEventListener('click', function () { openCtxCompactionDialog(); });
    }
    var msgsBtn = body.querySelector('.ctx-msgs-btn');
    if (msgsBtn) {
      msgsBtn.addEventListener('click', function () { openCtxMessagesDialog(); });
    }
  }

  /**
   * 把一次手动压缩的结果排成一句话。
   *
   * folded=0 时必须说清「为什么一条都没移出」：阶梯停在第 1~2 级（只截断工具输出、不落库）
   * 与「压根没动手」是两件不同的事，都显示成「压缩完成」就是让用户以为库里少了东西。
   */
  function compactResultText(r) {
    if (!r) return '压缩未返回读数';
    if (r.folded > 0) {
      // 那两个数是面板「提交前估算」那一格的前后两个时刻（后端按折叠后的上下文重新量了一遍），
      // 不是引擎那次 force 的读数 —— 后者不含本轮注入块，两个数摆一起就不是同一个口径。
      var reading = r.readingUpdated
        ? ' · 顶部百分比已清成「尚无回传」，下一轮重新量'
        : ' · 但面板读数没能刷新，上面那些数还是压之前的';
      return '已移出 ' + r.folded + ' 条消息（提交前估算 ' + fmtChars(r.estBefore || 0) + '→'
        + fmtChars(r.estAfter || 0) + ' tokens）' + reading;
    }
    return r.blockedText || ('没有移出任何消息（' + (r.blocked || r.refused || '未知原因') + '）');
  }

  /**
   * 手动压一次当前会话的历史，并把压掉的那几条软移出上下文（in_context=0，行不删）。
   *
   * 运行中也能点（2026-10-08 用户裁定「立即生效」）：服务端不再按运行中拒绝，压完的名单从本轮
   * 后续回合起生效（每回合重新查库组装）。前端剩下的唯一一道闸是这一格的重入（ctxCompacting）——
   * 别的标签页里同一会话正在跑也不再被拦，那一份已经发出去的请求不受影响，之后的回合用新名单。
   */
  function compactContextNow() {
    if (!S.worker || ctxCompacting) return;
    ctxCompacting = true;
    paintCtxGauge(S_ctxUsage); // 立刻把按钮换成「压缩中…」并禁用，不等回包
    return api('POST', API + '/' + S.worker.id + '/compact-now', { sessionId: S.sessionId || '' })
      .then(function (r) {
        toast(compactResultText(r), (r && r.folded > 0) ? 'ok' : 'err');
        return loadCtxUsage().catch(function () {});
      })
      .catch(function (e) { fail(e); })
      .then(function () {
        ctxCompacting = false;
        // 回包那一次重画发生在标记还是 true 的时候，不补这一下按钮会永远停在「压缩中…」。
        paintCtxGauge(S_ctxUsage);
      });
  }

  /**
   * 弹出分类详情窗体（仅展示：公式 / 文本长度 / 文本来源 / 文本预览 / 参数来源，不含压缩）。
   * 数字一律取后端那一行落库的读数，这里只把它们排成一条看得懂的等式。
   */
  function openCtxCatPopup(idx) {
    if (!S_ctxUsage || !S_ctxUsage.categories) return;
    var c = S_ctxUsage.categories[parseInt(idx, 10)];
    if (!c) return;

    var windowTok = S_ctxUsage.totalTokens || 0;
    var usedTok = S_ctxUsage.usedTokens || 0;
    var cChars = c.chars != null ? c.chars : null;
    var cTok = c.tokens != null ? c.tokens : null;

    // 公式：分段 token ÷ 当次窗口 × 100%。分子分母都是同一次提交前量出来的那一对。
    var formulaHtml;
    if (cTok != null && windowTok > 0) {
      formulaHtml = fmtChars(cTok) + ' tokens / ' + fmtChars(windowTok)
        + ' tokens（当次窗口）× 100% = ' + c.pct.toFixed(1) + '%';
    } else {
      formulaHtml = '这一格没有读数：它不是本次请求里可独立计量的部分（见下方文本来源）。';
    }

    var html = '';
    html += '<div class="ctx-popup-head"><span class="ctx-popup-dot" style="background:' + (c.color || '#888') + '"></span>';
    html += '<span class="ctx-popup-title">' + escHtml(c.label || c.name) + '</span>';
    html += '<span class="ctx-popup-pct">' + (c.pct != null ? c.pct.toFixed(1) + '%' : '无读数') + '</span>';
    html += '<button type="button" class="x ctx-popup-close" title="关闭 (ESC)">✕</button></div>';

    html += '<div class="ctx-popup-body">';
    html += '<div class="ctx-detail-formula"><span class="ctx-detail-label">计算公式</span><span class="ctx-detail-value">' + formulaHtml + '</span></div>';
    html += '<div class="ctx-detail-row"><span class="ctx-detail-label">文本长度</span><span class="ctx-detail-value ctx-detail-len">' + (cChars != null ? cChars.toLocaleString() + ' 字符' : '-') + '</span></div>';

    // 文本来源（后端 contextUsage 按分类返回 source 字段，标注 DB 表/列/字段语义）
    var source = c.source || '';
    if (source) {
      html += '<div class="ctx-detail-row ctx-detail-source"><span class="ctx-detail-label">文本来源</span>';
      html += '<span class="ctx-detail-value">' + formatSourceHtml(source) + '</span></div>';
    }

    var preview = c.textPreview || '';
    if (preview) {
      var truncated = preview.length > 600 ? preview.slice(0, 600) + '…' : preview;
      html += '<div class="ctx-detail-text-block"><span class="ctx-detail-label">文本预览</span>';
      html += '<pre class="ctx-text-preview">' + escHtml(truncated) + '</pre></div>';
    }
    html += '</div>'; // body

    // 参数来源说明：四个数各自的出处，全部是 messages_compactions 那一行的列。
    var comp = S_ctxUsage.compression || {};
    html += '<div class="ctx-popup-params">';
    html += '<div class="ctx-params-title">参数来源</div>';
    html += '<table class="ctx-params-table"><tbody>';
    html += '<tr><td class="ctx-param-name">window</td><td class="ctx-param-value">' + fmtChars(windowTok) + '</td><td class="ctx-param-src">当次生效的 <code>ai.context.maxTokens</code>（员工运行参数可覆盖），与水位同轮落库，事后改配置不会改写这次读数</td></tr>';
    html += '<tr><td class="ctx-param-name">threshold</td><td class="ctx-param-value">' + fmtChars(comp.threshold || 0) + '</td><td class="ctx-param-src">⌊ 预算 × <code>ai.context.compactTriggerPercent</code> ⌋；预算未显式配置时取窗口 × 85%（<code>ai.context.tokenBudget</code>）</td></tr>';
    html += '<tr><td class="ctx-param-name">est_before</td><td class="ctx-param-value">' + fmtChars(usedTok) + '</td><td class="ctx-param-src">提交前对<b>整份请求</b>（系统块 + <code>tools</code> 声明 + 消息）跑一遍 token 估算，就是判据看到的同一个数</td></tr>';
    html += '<tr><td class="ctx-param-name">sent_tokens</td><td class="ctx-param-value">' + fmtChars(S_ctxUsage.sentTokens || 0) + '</td><td class="ctx-param-src">provider 回传的真实用量；0 表示这一轮模型没有上报 usage</td></tr>';
    html += '</tbody></table>';
    html += '</div>';

    // 创建/复用弹窗
    var popup = document.getElementById('ctxCatPopup');
    if (!popup) {
      popup = document.createElement('div');
      popup.id = 'ctxCatPopup';
      popup.className = 'ctx-popup-overlay';
      document.body.appendChild(popup);
      popup.addEventListener('click', function (e) { if (e.target === popup) closeCtxCatPopup(); });
    }
    html = '<div class="ctx-popup">' + html + '</div>';
    popup.innerHTML = html;
    popup.classList.add('active');

    // 绑定关闭按钮（✕）
    popup.querySelector('.ctx-popup-close').addEventListener('click', function () { closeCtxCatPopup(); });

    // ESC 关闭
    ctxCatPopupEscHandler = function (e) {
      if (e.key !== 'Escape') return;
      closeCtxCatPopup();
    };
    document.addEventListener('keydown', ctxCatPopupEscHandler);
  }

  function closeCtxCatPopup() {
    var p = document.getElementById('ctxCatPopup');
    if (p) p.classList.remove('active');
    if (ctxCatPopupEscHandler) {
      document.removeEventListener('keydown', ctxCatPopupEscHandler);
      ctxCatPopupEscHandler = null;
    }
  }

  /** 千分位/K 简写（token 读数用）：不足 1K 原样，够 1K 显示一位小数。 */
  function fmtChars(n) {
    if (n >= 1000) return (n / 1000).toFixed(1) + 'K';
    return String(n);
  }

  /** 节流刷新：流式输出期间高频调用，最多每 1.5s 真正拉一次后端 */
  var ctxRefreshTimer = null;
  function requestCtxUsageRefresh() {
    if (ctxRefreshTimer) return;
    ctxRefreshTimer = setTimeout(function () {
      ctxRefreshTimer = null;
      if (S.worker) loadCtxUsage();
    }, 1500);
  }

  function selectWorker(id, opts) {
    // 切worker前：保存旧 worker 运行状态（防止 resetChatState 丢失）
    var prevId = S.worker ? S.worker.id : null;
    var prevBusy = S.busy;
    // 主动断开旧流、清运行态，让按钮立刻回到空闲
    resetChatState();
    // 恢复旧 worker 的运行状态到映射中（切换不丢失）
    if (prevId && prevBusy) _runningWorkerIds[prevId] = true;
    ctxLoaded = false; // 切 worker 后上下文需重新加载
    // 上一个 worker 的读数不能留在这一格上冒充当前会话：清成「还没问」的空态，等悬停或下一轮收尾再拉。
    S_ctxUsage = null;
    ctxLoadErr = '';
    paintCtxGauge(null);
    return api('GET', API + '/' + id).then(function (w) {
      S.worker = w;
      // 切 worker 后同步快捷模型按钮（继承全局 / 独立配置）
      if (S.syncQuickModelState) S.syncQuickModelState();
      clearAttachments();
      localStorage.setItem(LS_WORKER, w.id);
      renderWorkers();
      renderChatHeader();
      setChatEnabled(true);
      S.fileDir = '.';
      var wantSession = localStorage.getItem(LS_SESSION) || '';
      // 【V8 修复】传 heavy:false 避免 loadSessions 内部副作用。
      // 原因：heavy=true 时 loadSessions 内部会自行调用 loadHistory()+resumeStream()，
      // 与 selectWorker 后续的显式调用形成重复+竞态（第二次 resumeStream 会 abortTail 第一次的连接）。
      // 改为 heavy:false：loadSessions 仅加载会话列表+设置 S.sessionId，不触发加载/续连。
      return loadSessions(wantSession, { heavy: false }).then(function () {
        // 加载完会话后尝试续连：若该 (worker,session) 真在跑，resumeStream 会把按钮切回 running
        // 【V9 修复】loadSessionTasks 返回任务列表，若有 running 任务则乐观设 busy（不等 SSE reset 帧）
        // 根因：resetChatState 先设 S.busy=false，SSE 的 reset 帧到达前按钮显示"空闲"，
        // 但任务列表已从 API 正确显示"执行中"，造成状态不一致。
        loadSessionTasks().then(function (list) {
          if (list && list.some(function (t) { return t.status === 'running'; })) {
            setBusy(true);
          }
        }).catch(function () {});
        // 切 worker 时同步刷新右侧所有 dock 面板（用已恢复的 S.fileDir，刷新不丢失）
        loadFiles(S.fileDir).catch(function () {});
        loadBackgroundTasks().catch(function () {});
        if (ctxLoaded) loadCtxUsage().catch(function () {});
        // 【绝对顺序】loadHistory 先于 resumeStream：
        // ① DOM 立即有 DB 历史（用户可见）② SSE 的 history 帧到达时原子替换（无缝）
        return loadHistory();
      }).then(function () {
        // loadHistory 渲染完 DB 历史后才打开 SSE（此时 DOM 必定非空）
        return resumeStream();
      }).then(function () {
        // 【终极安全网】仅当 loadHistory 已完成但 DOM 仍异常空白时重试。
        // 防空会话误报：若最近一次 loadHistory 返回了空列表（新会话无消息），
        // 则 DOM 空白是正常状态，不再重试。同时用 _histGen 世代守卫避免与
        // SSE history 帧等后续 loadHistory 竞态导致冗余重试。
        var snapGen = S._histGen;
        var hadData = !!S._historyHadData;  // loadHistory 是否返回过非空数据
        var retries = [500, 1500, 3000];
        retries.forEach(function(delay) {
          setTimeout(function () {
            // 世代已变或有新数据到达 → 更新路径已处理，跳过
            if (snapGen !== S._histGen) return;
            // 空会话（API 返回 []）→ DOM 空白属正常，不误报
            if (!hadData) return;
            var body = $('#chatBody');
            if (body && body.children.length === 0 && S.worker) {
              log('warn', 'render', '安全网(' + delay + 'ms): 聊天区空白(历史非空), 强制重试 loadHistory');
              safeLoadHistory('render');
            }
          }, delay);
        });
      });
    }).catch(function (e) {
      // 记住的 worker 可能已被删除：清掉记忆、刷新列表、提示用户
      if (e && e.code === 'NOT_FOUND') {
        localStorage.removeItem(LS_WORKER);
        localStorage.removeItem(LS_SESSION);
        var oldName = S.worker ? (S.worker.name || S.worker.id) : '未知';
        S.worker = null;
        renderChatHeader();
        setChatEnabled(false);
        toast('Worker「' + oldName + '」不存在，已从列表移除', 'err');
        // 异步刷新 worker 列表（让用户看到可用选项）
        loadWorkers().catch(function () {});
        return null;
      }
      throw e;
    });
  }

  /** 面板/子页签切换后立即重排录入区（2026-11-21 用户报「上下文与工具有重复数据」）。
   *  真相不是数据重复：同一批字段在隐藏面板里没被量过，切换露出后 align 还靠
   *  MutationObserver 的 60ms 防抖，于是先按单列画一帧、再跳成多列，看着像画了两遍。
   *  切换是同步事件，这里直接调一次同步对齐，让新面板在下一帧就是最终布局，
   *  不再闪那个单列中间态。16z 尚未 boot 时（页面还在加载）静默跳过，靠观察器兜底。 */
  function realignVisibleForm() {
    try { if (typeof window.faAlignNow === 'function') window.faAlignNow(); } catch (e) {}
  }

  /** worker 弹窗左侧分类导航切换（2026-10-13 换成全局默认配置同款两栏后，
   *  旧的顶部八枚横页签 switchWorkerTab 退场：结构与 switchGlobalCat 同形 ——
   *  左栏 .wm-cat-item[data-cat] ↔ 右栏 .wm-pane[data-panel]，标题头跟着导航项走）。 */
  function switchWorkerCat(cat) {
    document.querySelectorAll('#workerSidebar .wm-cat-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-cat') === cat);
    });
    document.querySelectorAll('#modalWorker .wm-pane').forEach(function (p) {
      var isActive = p.getAttribute('data-panel') === cat;
      p.classList.toggle('active', isActive);
      if (isActive) {
        var header = p.querySelector('.wm-pane-header');
        var navItem = document.querySelector('#workerSidebar .wm-cat-item[data-cat="' + cat + '"]');
        if (header && navItem) header.textContent = navItem.textContent;
      }
    });
    realignVisibleForm();
  }

  /** 全局配置弹窗左侧分类导航切换。 */
  function switchGlobalCat(cat) {
    document.querySelectorAll('#biSidebar .wm-cat-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-cat') === cat);
    });
    document.querySelectorAll('#modalBasicInfo .wm-pane').forEach(function (p) {
      var isActive = p.getAttribute('data-panel') === cat;
      p.classList.toggle('active', isActive);
      if (isActive) {
        var header = p.querySelector('.wm-pane-header');
        var navItem = document.querySelector('#biSidebar .wm-cat-item[data-cat="' + cat + '"]');
        if (header && navItem) header.textContent = navItem.textContent;
      }
    });
    realignVisibleForm();
  }

  /** 两栏弹窗共用的分类栏宽度拖动条（2026-10-12 起，与「知识库管理」那根同族；
   *  2026-10-13 worker 弹窗同款，抽成一份按窗绑定）。
   *  只写该窗 .modal-body 上的 --wm-rail-w 一个变量——栏宽与 grid 那一列都读它，
   *  前端不养第二份宽度账（写两份就会出现「拖完看着变了、重开又回原样」的假动作）。
   *  松手即解绑：全局 mousemove 监听留在这里就是一对永远不掉的对象。 */
  function bindWmRailResizer(modalId, barId) {
    var body = document.querySelector('#' + modalId + ' .modal-body.wm-two-col');
    var bar = document.getElementById(barId);
    if (!body || !bar) return;
    var MIN = 160, MAX = 520;
    bar.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var left = body.getBoundingClientRect().left;
      function move(ev) {
        var w = Math.round(ev.clientX - left);
        if (w < MIN) w = MIN;
        else if (w > MAX) w = MAX;
        body.style.setProperty('--wm-rail-w', w + 'px');
      }
      function up() {
        bar.classList.remove('dragging');
        window.removeEventListener('mousemove', move);
        window.removeEventListener('mouseup', up);
      }
      bar.classList.add('dragging');
      window.addEventListener('mousemove', move);
      window.addEventListener('mouseup', up);
    });
  }
  function bindBasicInfoRailResizer() { bindWmRailResizer('modalBasicInfo', 'biRailResizer'); }
  function bindWorkerRailResizer() { bindWmRailResizer('modalWorker', 'workerRailResizer'); }

  /** 运行参数面板内部子分类切换（基本信息 / 调度连接 / 对话模式）。 */
  function switchRuntimeSub(sub) {
    document.querySelectorAll('#modalBasicInfo [data-panel="runtime"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalBasicInfo [data-panel="runtime"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
    realignVisibleForm();
  }

  /** modalWorker「运行参数」面板子导航切换（调度与连接 / 对话模式 / 上下文与工具 / 护栏与安全）。 */
  function switchWorkerRuntimeSub(sub) {
    document.querySelectorAll('#modalWorker [data-panel="runtime"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalWorker [data-panel="runtime"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
    realignVisibleForm();
  }

  /** modalWorker「能力」面板子导航切换（工具 / 技能 / MCP）——与全局默认配置那格同形。 */
  function switchWorkerCapSub(sub) {
    document.querySelectorAll('#modalWorker [data-panel="capabilities"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalWorker [data-panel="capabilities"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
    realignVisibleForm();
  }

  /** 默认记忆与能力面板内部子分类切换（记忆 / 工具 / 技能 / MCP）。 */
  function switchDefaultsSub(sub) {
    document.querySelectorAll('#modalBasicInfo [data-panel="capabilities"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalBasicInfo [data-panel="capabilities"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
    realignVisibleForm();
  }

  // 暴露到 window 供 HTML inline onclick 使用
  window.switchWorkerCat = switchWorkerCat;
  window.switchGlobalCat = switchGlobalCat;
  window.switchRuntimeSub = switchRuntimeSub;
  // 调试 / 测试 / e2e 入口
  window.openModelModal = openModelModal;
  window.openModelTableModal = openModelTableModal;
  window.openGlobalConfigModal = openGlobalConfigModal;
  window.openWorkerModal = openWorkerModal;
  window.applyCfgKeyHints = applyCfgKeyHints;
  window.switchDefaultsSub = switchDefaultsSub;
  window.switchWorkerRuntimeSub = switchWorkerRuntimeSub;
  window.switchWorkerCapSub = switchWorkerCapSub;

  /** 读取模式选择下拉框当前选中值。 */
  function getSelectedMode() {
    var sel = document.getElementById('fMode');
    return sel ? (sel.value || 'assistant') : 'assistant';
  }

  // ============================================================ 角色预设

