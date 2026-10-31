  // ==================================================== Qdrant 管理（本机向量库进程 + 集合管理）
  //
  // 这一项把「先得有人把 qdrant.exe 起来」那条命令行步骤接到界面上。为什么必须在界面上：
  // 装成桌面壳的人名下没有终端，而知识库那条链在向量库没应答时只会报一句不可用 ——
  // 文档里那句「cd .mowen/qdrant && ./qdrant.exe」对他等于没说。浏览器自己起不了进程，
  // 只能由这个已经跑着的进程代做（与 12c 的开机自启同一条理由、同一个入口）。
  //
  // 三条口径：
  //   ① 只在展开「更多」菜单时读一次，面板开着时按「刷新」再读；不加常驻轮询。
  //     一次状态读含一次 TCP 探测与每集合两趟 HTTP，为一张没人看的表每分钟打它不值。
  //   ② 点一下 = 一次显式动作。起/停改的是这台机器上的进程，绝不在页面加载时替用户起；
  //     面板上每一格都只照抄回包，不自己猜「我应该已经起好了」。
  //   ③ 「不是本程序起的那一个」与「本程序起的」分开说：那一枚钮按下去时，后端要么真的收掉
  //     在应答的那一个，要么原话回一句不代停 —— 两种都看得见，不存在灰着不动的沉默失败。
  //
  // 2026-10-12 两次改判。第一次（按画布侧「库信息」那一格的截图）：统计卡片一排、只读「测试连接」、
  // 集合表加「操作」列（清空 / 删除）、表头挂「新建集合」表单、点集合名进**集合详情 + 向量点翻页浏览器**。
  // 第二次（同一块面板的第二张截图，红框圈的正是 header 那一条）：**整面按那一格重画** ——
  //   · header 只剩标题与 ×，状态行与刷新/启动/停止三枚钮退场（× 与 Esc 一定留着，否则这块
  //     覆盖整块工作区的面板没有出口）；
  //   · 动作挂回自己那一行：地址那行带「复制 + 测试连接」，服务那行带「那一枚起停合一的钮 + 刷新」；
  //   · 起与停合成**一枚按 reachable 换面文的钮**（与画布侧同一形状，两个动作仍对着同两条真出口）；
  //   · 读数从五格（服务地址/本机程序/版本/进程/自动拉起）并成三行（地址端口/向量服务/自动拉起）：
  //     版本与 PID 并进服务那一行那句话，「这台机器上跑的是盘上哪一个 exe」这一句在界面上不再有出口。
  //   数据目录那一行**没有搬过来**：这块面板是全局的，而 /status 的回包里根本没有目录那一格
  //   （它归员工工作目录，是画布那面按节点/工作区现读的），搬过来要么是没诚实的值、要么是给这块
  //   面板新开一条出口 —— 那会动到出口名单那十条定死的闸。
  //
  // 与画布侧那一份（agentloop.js/02d）**刻意不共享代码**，同一条理由写在 02d 片头：两块面板分属
  // app.js 与 agentloop.js 两份产物，共享要把状态袋与模态生命周期跨闭包递，比各抄一遍更容易漂。
  // 两边真正同源的是出口层那十条路径与投影键，由 static_qdrant_admin_fence_test.go 与两片分别对账。

  var qdrantInfo = null;   // 最近一次 /api/ai/qdrant/status 回包；null = 还没问到 / 问失败
  var qdrantBusy = false;  // 在飞的那一次起/停：期间不接第二下（两条命令在同一个端口上会互相踩）
  // 状态那一发本身失败时那句「为什么」的落处。回包没答上时读数一片「—」，与「库里什么都没有」
  // 在界面上分不开，所以这一串必须有地方说 —— header 那条状态行退场之后，它的落处就是服务那一行下面。
  var qpStatusError = '';
  var qpProbe = null;      // {busy, data, error} 「测试连接」那一次回执
  var qpCreate = null;     // {open, busy, error} 新建集合表单那一格
  var qpClear = null;      // {name, busy, error} 清空确认那一格（一次只针对一个集合）
  var qpCol = null;        // 集合面状态袋；null 或 .name 为空 = 没开

  /** 菜单那一行的措辞：只说「在不在应答」，归属与原因留进面板 —— 那一行放不下第二句话。 */
  function qdrantMenuText(info) {
    if (!info) return 'Qdrant 管理';
    if (info.reachable === true) return 'Qdrant 管理：运行中';
    return 'Qdrant 管理：未运行';
  }

  /** 服务那一行的读数：把「谁的进程」说出来，因为那一枚钮按下去的行为正由它决定。
   *  版本与 PID 都并在这句话里（它们原来各占一格，2026-10-12 第三次改判后并成一行）；
   *  归属两半不许合并 —— owned 与 reachable 在回包里是两格，画成一句话时也是两件事。 */
  function qpSvcText(info) {
    if (!info) return qdrantBusy ? '处理中…' : '还没读到状态';
    if (info.reachable === true) {
      var ver = info.version ? ' v' + info.version : '';
      return '运行中' + ver + '，' + (info.owned === true
        ? '本程序拉起' + (info.pid ? '（PID ' + info.pid + '）' : '')
        : '不是本程序拉起的（点「停止」可代停）');
    }
    return '已停止';
  }

  /** 一行读数：值缺席时写「—」而不是空串——空串与「读到了但是空的」在界面上分不开。 */
  function qdrantFill(sel, val) {
    var n = $(sel);
    if (n) n.textContent = (val === undefined || val === null || val === '') ? '—' : String(val);
  }

  /** 面板内那一族动态格子的唯一取节点出口。
   *  为什么不用 $：读数那三行必须只从 qdrantFill 这一条漏斗落笔（同一行两个落笔出口就是
   *  这一族最贵的形状），而这一族的格子是按 data 属性寻址的，得另有一把尺。 */
  function qpQs(sel) { return document.querySelector('#qdrantPanel ' + sel); }

  /** 往 data-* / title 里塞值时用的那一层转义（与画布侧 alKbAttr 同一条理由）：
   *  esc 只换 & < >，双引号原样出去就会撑破属性。集合名是用户手填的，Go 那道
   *  kb.CheckCollectionName 只是第一层，界面这层必须自己站得住。 */
  function qpAttr(s) { return String(esc(s === undefined || s === null ? '' : s)).replace(/"/g, '&quot;'); }

  /** 统计卡片四格：四份数全从同一次 /status 回包里求，不在界面另开一条读数出口——
   *  「集合数」与「总点数」若各读各的，一次删集合就会画成「4 个集合 / 80 点」那种半新半旧。
   *  四格各自恰好一次 set()：两档状态写进同一条表达式里，而不是 if/else 各写一遍。 */
  function qpPaintTiles(d) {
    var set = function (name, txt) {
      var e = qpQs('[data-qp-info="' + name + '"]');
      if (e) e.textContent = txt;
    };
    var cols = (d && d.collections) || [];
    set('tile-svc', !d ? '未读到' : (d.reachable === true ? '运行中' : '已停止'));
    set('tile-cols', d && d.reachable === true ? String(cols.length) : '—');
    var sum = 0;
    cols.forEach(function (c) { sum += Number(c.pointsCount || 0); });
    set('tile-points', d && d.reachable === true ? String(sum) : '—');
    // 「在用」那一个的名字后端已按 ai.kb.collection 现值标好（active 旗），这里只挑出来；
    // 没标到就明说「没有」——留空会被读成「这一格坏了」。
    var act = null;
    cols.forEach(function (c) { if (c.active === true) act = c; });
    set('tile-active', !d || d.reachable !== true ? '—'
      : (act ? act.name + '（' + (act.pointsCount === undefined || act.pointsCount === null ? 0 : act.pointsCount) + ' 点）' : '没有'));
  }

  /** 服务那一行：一句话读数 + 那一枚起停合一的钮 + 刷新 + 它下面那句「为什么」。
   *  钮的面文按 reachable 换，而**按下去发哪一发**由 qpToggleService 读同一个旗子决定 ——
   *  两处各判一次就会出现「面文写着停止、按下却发了启动」那种没人能复现的一下。
   *  下面那一行是三份话的共用落处：状态那一发失败的那句、后端「为什么连不上」的那句、
   *  上一次退出的那句。前两份按优先级取一，不并列堆——同一格里堆三句就读不出哪句要紧。 */
  function qpPaintSvcRow(info) {
    qdrantFill('[data-qp-info="svc"]', qpSvcText(info));
    var toggle = qpQs('[data-qp="qd-toggle"]');
    if (toggle) {
      toggle.disabled = qdrantBusy;
      toggle.textContent = qdrantBusy ? '处理中…'
        : (info && info.reachable === true ? '停止' : '启动');
    }
    var refresh = qpQs('[data-qp="qd-refresh"]');
    if (refresh) refresh.disabled = qdrantBusy;
    var note = qpQs('[data-qp-info="svc-note"]');
    if (!note) return;
    var msg = qpStatusError || (info && info.reason) || '';
    if (info && info.exitReason) {
      msg = msg ? msg + '\n上一次退出：' + info.exitReason : '上一次退出：' + info.exitReason;
    }
    note.textContent = msg;
  }

  /** 连通性探测那一条回执：只回答「这个地址通不通」，一个字都不写。
   *  那句「不会写进任何配置」必须说在明处——这一行左边就是地址，用户很自然会以为点一下就改了它。 */
  function qpPaintProbe(pr) {
    var el = qpQs('[data-qp-info="probe-note"]');
    var btn = qpQs('[data-qp="probe"]');
    if (btn) btn.disabled = !!(pr && pr.busy);
    if (!el) return;
    if (!pr || (!pr.busy && !pr.data && !pr.error)) { el.textContent = ''; return; }
    if (pr.busy) { el.textContent = '测试中…'; return; }
    if (pr.error) { el.textContent = pr.error; return; }
    var dt = pr.data;
    el.textContent = dt.reachable === true
      ? '连通：' + dt.baseUrl + (dt.version ? ' v' + dt.version : '') + '（只读探测，不会写进任何配置）'
      : '不通：' + (dt.reason || '没有给出原因');
  }

  /** 新建集合那一格：开合只认 qpCreate.open，错误原话递进 create-note。
   *  维度那一格不把默认值填进 input——填了用户就分不清「模型给的就是这个数」和「界面猜的」。 */
  function qpPaintCreate(cr) {
    var box = qpQs('[data-qp-info="newcol"]');
    var btn = qpQs('[data-qp="newcol"]');
    var go = qpQs('[data-qp="create"]');
    if (box) box.hidden = !(cr && cr.open === true);
    if (btn) btn.disabled = !!(cr && cr.busy);
    if (go) {
      go.disabled = !!(cr && cr.busy);
      go.textContent = (cr && cr.busy) ? '创建中…' : '创建';
    }
    var note = qpQs('[data-qp-info="create-note"]');
    if (note) note.textContent = (cr && cr.error) ? cr.error : '';
  }

  /** 清空确认那一格：唯一一道「把名字逐字打一遍」的界面闸。它只是**前半道**——
   *  真闸在 handler 的 collection-clear（两边都比一遍），界面这层比的是「当场就说人话」。 */
  function qpPaintClear(cl) {
    var box = qpQs('[data-qp-info="clear"]');
    var on = !!(cl && cl.name);
    if (box) box.hidden = !on;
    if (!on) return;
    var tip = qpQs('[data-qp-info="clear-tip"]');
    if (tip) {
      tip.textContent = '清空会把集合「' + cl.name + '」里的全部向量点删掉（集合本身按原维度重建、留着）。'
        + '这操作不可撤销，而且删的是向量——台账与盘上源文件都还在，下一次扫描会把它们重新灌回来。'
        + '请把名字逐字打一遍。';
    }
    var note = qpQs('[data-qp-info="clear-note"]');
    if (note) note.textContent = (cl.error || '');
  }

  /** 集合表：五列（集合 / 状态 / 向量维度 / 点数 / 操作）。后端已把点数、维度与「是不是当前那个」
   *  算好，这里只排出来，不再算一遍。
   *  innerHTML 只在内容真变了时才写：一次动作前后两次 paint 会把同一张表连写两遍，
   *  集合行一多就是用户看见的那一下「闪」。 */
  function qdrantPaintList(info) {
    var box = $('#qpList');
    if (!box) return;
    var cols = (info && info.collections) || [];
    var h;
    if (!info || info.reachable !== true) {
      h = '<div class="qp-empty">没有在应答时读不到集合清单——先把它起来，或看上面那句原因。</div>';
    } else if (!cols.length) {
      h = '<div class="qp-empty">地址在应答，但库里还没有任何集合。点上面的「新建集合」建一个，'
        + '或等画布上第一次检索自己建出第一个。</div>';
    } else {
      h = '<table class="qp-table"><thead><tr>'
        + '<th>集合</th><th>状态</th><th>向量维度</th><th>点数</th><th>操作</th>'
        + '</tr></thead><tbody>';
      cols.forEach(function (c) {
        var nm = qpAttr(c.name || '');
        h += '<tr><td><span class="kbmp-qname" data-qp-qcol="' + nm + '"'
          + ' title="点开看这个集合的详情与向量点">' + esc(c.name || '') + '</span>'
          // 「当前那个」的旗子由后端按 ai.kb.collection 的现值标（active），前端不认配置键名
          + (c.active === true ? ' <span class="qp-flag">知识库在用</span>' : '') + '</td>'
          + '<td>' + esc(c.status || '') + '</td>'
          + '<td>' + (c.vectorSize ? c.vectorSize : '—') + '</td>'
          + '<td>' + (c.pointsCount === undefined || c.pointsCount === null ? '—' : c.pointsCount) + '</td>'
          + '<td><span class="kbmp-qacts">'
          // 清空对**在用**的那一个也开放：那正是「重灌前清库」的入口，代价是界面上多一道逐字输入闸。
          + '<button class="qp-btn" type="button" data-qp="clear" data-qp-col="' + nm + '">清空</button>'
          // 在用的那一个不画删除钮：后端 DeleteCollection 也闸着它，前端不给入口省得点了一脸 400。
          + (c.active === true ? '' : '<button class="qp-btn" type="button" data-qp="delcol" data-qp-col="' + nm + '">删除</button>')
          + '</span></td></tr>';
      });
      h += '</tbody></table>';
    }
    if (box.__qpLast !== h) {
      box.innerHTML = h;
      box.__qpLast = h;
    }
  }

  /** 整块面板的画笔：读数五格 → 原因行 → 卡片 → 探测/新建/清空三条一次性回执 → 集合表 → 换面。
   *  面板没显形时只更新菜单那一行（菜单每展开一次就打一次状态，为一张看不见的表重排整屏不值）。 */
  function qdrantPaint() {
    var item = $('#tsMenuQdrant');
    if (item) {
      var label = $('#tsMenuQdrantLabel');
      if (label) label.textContent = qdrantMenuText(qdrantInfo);
      // 悬停那句话带后端的原因（为什么连不上、程序在不在盘上），与 12c 那一项同一形状
      if (qdrantInfo && qdrantInfo.reason) item.title = qdrantInfo.reason;
    }
    var panel = $('#qdrantPanel');
    if (!panel || !panel.classList.contains('active')) return;
    var info = qdrantInfo;
    qdrantFill('[data-qp-info="server"]', info && info.baseUrl);
    // 「启动时会不会自动拉起」是配置（ai.kb.autoStart）的现值，不是这个进程的属性，所以它独立成一行、
    // 不复用服务那一行那句状态。三态分开画：回包里没这一格时画「—」而不是「关」——
    // 「后端没说到」与「后端说这次不动它」是两句话，混成一句就是这一族最不好查的那种谎。
    var as = info ? info.autoStart : null;
    qdrantFill('[data-qp-info="auto-start"]', as === true ? '开 · 启动时自动检测并拉起'
      : as === false ? '关 · 启动时不动它（ai.kb.autoStart=false）' : '');
    qpPaintTiles(info);
    qpPaintSvcRow(info);
    qpPaintProbe(qpProbe);
    qpPaintCreate(qpCreate);
    qpPaintClear(qpClear);
    qdrantPaintList(info);
    // 换面放在最后：集合面开着时整张信息面要藏起来，而藏之前上面那些格子得先画成最新读数
    //（回到信息面那一刻不必再补一次读，用户看见的就是刚刚那一份）。
    qpPaintFace();
  }

  /** 读一次状态。失败不弹错（菜单里那一行读不到就按「未运行」画），面板开着时才把那句搬进去。 */
  function qdrantAsk() {
    return api('GET', '/api/ai/qdrant/status').then(function (d) {
      qdrantInfo = d || null;
      qpStatusError = '';
    }, function (err) {
      qdrantInfo = null;
      log('warn', 'qdrant', '读向量库状态失败:', err && err.message);
      // 服务本身没答上时那句「为什么」只能在这儿落地：面板开着就把它写进服务那一行下面，
      // 否则用户看到的是一片「—」，而那与「库里什么都没有」在界面上分不开
      qpStatusError = (err && err.message) || '状态读取失败';
    }).then(qdrantPaint);
  }

  /** 起 / 停。动作之后的那一整包读数直接用来重画，不再补一次 GET（那一次会读到中间态）。 */
  function qdrantAct(action) {
    if (qdrantBusy) return Promise.resolve();
    qdrantBusy = true;
    qdrantPaint();
    return api('POST', '/api/ai/qdrant/' + action).then(function (d) {
      qdrantInfo = d || null;
      toast(action === 'start' ? '向量库已启动' : '向量库已停止', 'ok');
    }, function (err) {
      toast((err && err.message) || (action === 'start' ? '向量库启动失败' : '向量库停止失败'), 'err');
      log('warn', 'qdrant', action + ' 失败:', err && err.message);
      return qdrantAsk();
    }).then(function () {
      qdrantBusy = false;
      qdrantPaint();
    });
  }

  /** 那一枚起停合一的钮按下去发哪一发，读的就是画它那一句用的同一枚旗子（reachable）。
   *  两条动作字面留在这里而不是拼成变量：出口围栏按字面数「start / stop 各有一处」，
   *  拼成 'qdrantAct(kind)' 那种写法会把 404 藏在运行时。 */
  function qpToggleService() {
    if (qdrantInfo && qdrantInfo.reachable === true) return qdrantAct('stop');
    return qdrantAct('start');
  }

  // ── 集合管理族与集合面（详情 + 向量点翻页）：两条出口漏斗 ──────────────────────────
  //
  // 为什么各只留一处 api(...) 字面：这一族最坏的缺陷形状是「同一个动作有两个出口，其中一处先漂」，
  // 而漂的那一处从来不报错——按钮点了没反应、或那一格永远停在旧读数。两条漏斗各被数一次，
  // 想加第三个出口就必须同时改这道围栏（static_qdrant_admin_fence_test.go 的计数格）。

  /** 只读出口那一条漏斗（集合详情 / 向量点页）。路径带查询串，由调用方拼完整。 */
  function qpGet(path) {
    return api('GET', '/api/ai/qdrant/' + path);
  }

  /** 写出口那一条漏斗（探测 / 建 / 清空 / 删集合 / 删点）。动词一律 POST：这一族的写动作
   *  不需要幂等覆盖语义，而 DELETE 字面被那把闸拦在分片之外（见 TestQdrantUnauthorizedFacesStayOut）。 */
  function qpPost(path, body) {
    return api('POST', '/api/ai/qdrant/' + path, body || {});
  }

  /** 动作回包就是动作之后的整包读数：一次往返画对，不补 GET（同 qdrantAct 那一条口径）。 */
  function qpTakeReading(rd) {
    qdrantInfo = rd || null;
  }

  /** 复制界面上那一串地址：**复制用户眼睛刚看到的那一份**（与画布侧同一条口径），不取配置现值——
   *  两者在面板显形的那一刻是同一个数，取界面那一份才保证「粘出去的就是屏上读到的」。
   *  原来「本机程序」那一格也有一枚复制（2026-10-12 第三次改判随那三格一起退场）：它是全仓唯一一处
   *  把回包里的 exePath 原值抄给用户的入口，它没了之后「这台机器上跑的是盘上哪一个 exe」只剩后端日志一个出口。 */
  function qpCopyServer(btn) {
    var n = qpQs('[data-qp-info="server"]');
    var txt = n ? String(n.textContent || '').trim() : '';
    if (!txt || txt === '—') return;
    copyTextWithHint(txt, btn);
  }

  /** 只读探一次当前显示的地址。它不改配置、不建实例、不动进程——那三条纪律在实现类
   *  （Local.Probe：不带 API key、只打固定路径、一个字都不写），这里只负责把回执画出来。 */
  function qpProbeAsk() {
    var el = qpQs('[data-qp-info="server"]');
    var base = el ? String(el.textContent || '').trim() : '';
    if (!base || base === '—') return;
    var pr = qpProbe || (qpProbe = { busy: false, data: null, error: '' });
    pr.busy = true;
    pr.data = null;
    pr.error = '';
    qpPaintProbe(pr);
    qpPost('probe', { baseUrl: base }).then(function (rd) {
      pr.data = rd || { reachable: false, reason: '没有给出读数' };
      pr.error = '';
    }, function (e) {
      pr.data = null;
      pr.error = (e && e.message) || '测试连接失败';
    }).then(function () {
      pr.busy = false;
      qpPaintProbe(pr);
    });
  }

  /** 新建集合表单的开合：开的时候清掉上一次的错误，但**不清用户已经打的字**
   *  （拒绝往往就是名字那一格写错了，清空等于让他从头再想一遍）。 */
  function qpCreateToggle(open) {
    var cr = qpCreate || (qpCreate = { open: false, busy: false, error: '' });
    cr.open = open === undefined ? !cr.open : !!open;
    if (cr.open) {
      cr.error = '';
      qdrantPaint();
      var box = qpQs('[data-qp-newcol="name"]');
      if (box) box.focus();
      return;
    }
    cr.busy = false;
    cr.error = '';
    qdrantPaint();
  }

  /** 提交建集合：维度从界面那一格现读，不在前端补任何「看起来合理」的缺省。
   *  名字/维度的闸全在核心层，原话递进 create-note——这一格拒绝时不许换成一句界面自造的提示。 */
  function qpCreateSubmit() {
    var cr = qpCreate || (qpCreate = { open: false, busy: false, error: '' });
    if (cr.busy) return;
    var nameEl = qpQs('[data-qp-newcol="name"]');
    var dimEl = qpQs('[data-qp-newcol="dim"]');
    var name = nameEl ? String(nameEl.value || '').trim() : '';
    var dim = dimEl ? Number(dimEl.value || 0) : 0;
    cr.busy = true;
    cr.error = '';
    qdrantPaint();
    qpPost('collection-create', { name: name, dim: dim }).then(function (rd) {
      qpTakeReading(rd);
      cr.open = false;
      if (nameEl) nameEl.value = '';
      if (dimEl) dimEl.value = '';
    }, function (e) {
      cr.error = (e && e.message) || '建集合失败';
    }).then(function () {
      cr.busy = false;
      qdrantPaint();
    });
  }

  /** 清空那一道的开合：一次只针对一个集合，点开新的一行就把输入框与旧错误收干净。 */
  function qpClearToggle(name) {
    var cl = qpClear || (qpClear = { name: '', busy: false, error: '' });
    cl.name = String(name || '');
    cl.error = '';
    qdrantPaint();
    if (cl.name) {
      var box = qpQs('[data-qp-clear="name"]');
      if (box) { box.value = ''; box.focus(); }
    }
  }

  /** 提交清空。名字对不上时**当场就不发**这一发：后端有同一道闸（handler 的 confirm 比的是同两串），
   *  但在界面上先拦住，用户拿到的是「你打的和要点名的不一样」这一句，而不是一发往返后的 400。 */
  function qpClearSubmit() {
    var cl = qpClear;
    if (!cl || !cl.name || cl.busy) return;
    var box = qpQs('[data-qp-clear="name"]');
    var typed = box ? String(box.value || '').trim() : '';
    if (typed !== cl.name) {
      cl.error = '输入的名字与要清空的集合「' + cl.name + '」不一致——请逐字打一遍再提交。';
      qpPaintClear(cl);
      return;
    }
    cl.busy = true;
    cl.error = '';
    qpPaintClear(cl);
    qpPost('collection-clear', { name: cl.name, confirm: typed }).then(function (rd) {
      qpTakeReading(rd);
      cl.name = '';
      cl.busy = false;
      qdrantPaint();
    }, function (e) {
      cl.busy = false;
      cl.error = (e && e.message) || '清空集合失败';
      qdrantPaint();
    });
  }

  /** 删一个未使用集合：名字取自集合表那一行的 data-qp-col。在用的集合后端也闸着拒
   *  （Local.DeleteCollection），但前端根本不给它画钮。 */
  function qpDelCol(name) {
    if (qdrantBusy) return;
    name = String(name || '');
    if (!name) return;
    if (!window.confirm('确定删除集合「' + name + '」？其中的向量数据会一并清掉，此操作不可恢复。')) return;
    qdrantBusy = true;
    qdrantPaint();
    qpPost('collection-delete', { name: name }).then(function (rd) {
      qpTakeReading(rd);
    }, function (e) {
      toast((e && e.message) || '删除集合失败', 'err');
    }).then(function () {
      qdrantBusy = false;
      qdrantPaint();
    });
  }

  // ── 集合面：详情 + 向量点翻页浏览器 ──────────────────────────────────────────────
  //
  // 两读一屏：GET collection-detail（段数/索引/度量/字段索引）+ GET collection-points（点列表，游标翻页）。
  // 详情**不**并进 /status：那张表每多一列，Status 就要多 N 次回环（实现类已是 N+1），
  // 而详情只在用户点进这一个集合时才有用。

  /** 状态袋回到「没开」那一档：DOM 与状态只有一个同步点（qpPaintFace），切面与关面板都必须走它。 */
  function qpColReset() {
    qpCol = {
      name: '', q: '', list: [], error: '', busy: false,
      detail: null, detailError: '', detailBusy: false,
      nextOffset: '', scanned: 0, truncated: false,
      size: 20, offsets: [''], page: 0, sel: {}, payload: {}, done: ''
    };
  }

  function qpColOpen(name) {
    name = String(name || '').trim();
    if (!name) return;
    qpColReset();
    qpCol.name = name;
    qpPaintFace();
    qpColDetailAsk();
    qpColAsk();
  }

  function qpColBack() {
    qpColReset();
    qpPaintFace();
    // 回到信息面顺手重读一次状态：集合面开着的这段时间里集合可能被删/服务可能被停，
    // 让表格自己画最新读数，不给用户留一个「要再点一次刷新」的尾巴。
    qdrantAsk();
  }

  /** 搜索：换了过滤词就是一整趟新扫描，游标栈必须从第一页重开——沿用旧栈会拿着
   *  上一个词的点 id 去续翻下一个词，那一发在语义上根本不是「第二页」。 */
  function qpColSearch() {
    var st = qpCol;
    if (!st || !st.name || st.busy) return;
    var el = qpQs('[data-qp-colq="q"]');
    st.q = el ? String(el.value || '').trim() : '';
    qpColRestart();
    qpColAsk();
  }

  function qpColRestart() {
    var st = qpCol;
    st.offsets = [''];
    st.page = 0;
    st.sel = {};
    st.done = '';
  }

  function qpColNext() {
    var st = qpCol;
    if (!st || !st.name || st.busy || !st.nextOffset) return;
    if (st.page + 1 >= st.offsets.length) st.offsets.push(st.nextOffset);
    st.page++;
    st.sel = {};
    st.done = '';
    qpColAsk();
  }

  function qpColPrev() {
    var st = qpCol;
    if (!st || !st.name || st.busy || st.page <= 0) return;
    st.page--;
    st.sel = {};
    st.done = '';
    qpColAsk();
  }

  /** 每页条数：后端那一头有硬上限 50（ScrollPoints 把 limit 夹在 1..50），这里的选择器
   *  只给 10/20/50 三档——给了 100 也不会多，画成能选就是骗人。 */
  function qpColSizeApply() {
    var st = qpCol;
    if (!st || !st.name) return;
    var el = qpQs('[data-qp-csize="size"]');
    var n = el ? Number(el.value || 0) : 0;
    st.size = (n === 10 || n === 20 || n === 50) ? n : 20;
    // 换每页条数会让服务端回的游标失去意义（同一枚游标配不同的 limit 指向不同的位置），
    // 所以这一档必须回到第一页重扫，而不是从当前那一页继续。
    st.offsets = [''];
    st.page = 0;
    st.sel = {};
    st.done = '';
    qpColAsk();
  }

  /** 翻页只顺着服务端回的游标走，界面不许自己算「页码 × 每页条数」：带过滤词时实现类是
   *  「扫够 N 条才停」，命中密度不均，两者根本不成比例（画布侧那条同判据的围栏也钉这一句）。 */
  function qpColAsk() {
    var st = qpCol;
    if (!st || !st.name) return Promise.resolve();
    st.busy = true;
    st.error = '';
    qpPaintFace();
    var offset = st.offsets[st.page] || '';
    var url = 'collection-points?name=' + encodeURIComponent(st.name)
      + '&limit=' + st.size
      + (offset ? '&offset=' + encodeURIComponent(offset) : '')
      + (st.q ? '&q=' + encodeURIComponent(st.q) : '');
    return qpGet(url).then(function (pg) {
      st.list = (pg && pg.samples) || [];
      st.nextOffset = (pg && pg.nextOffset) || '';
      st.scanned = (pg && pg.scanned) || 0;
      st.truncated = !!(pg && pg.truncated);
      st.error = '';
    }, function (e) {
      st.list = [];
      st.nextOffset = '';
      st.scanned = 0;
      st.truncated = false;
      st.error = (e && e.message) || '读集合样例失败';
    }).then(function () {
      st.busy = false;
      qpPaintFace();
    });
  }

  function qpColDetailAsk() {
    var st = qpCol;
    if (!st || !st.name) return;
    st.detailBusy = true;
    st.detail = null;
    st.detailError = '';
    qpPaintDetail(st);
    qpGet('collection-detail?name=' + encodeURIComponent(st.name)).then(function (rd) {
      st.detail = rd || null;
      st.detailError = '';
    }, function (e) {
      st.detail = null;
      st.detailError = (e && e.message) || '读集合详情失败';
    }).then(function () {
      st.detailBusy = false;
      qpPaintDetail(st);
    });
  }

  /** 换面：两枚 hidden 只在这里写（fence 钉 count==1）。切面是这一族唯一会整格黑掉的动作，
   *  两个出口就有一处先漂。 */
  function qpPaintFace() {
    var faceInfo = $('#qpInfo');
    var panel = qpQs('[data-qp-info="colpanel"]');
    if (!faceInfo || !panel) return;
    var on = !!(qpCol && qpCol.name);
    faceInfo.hidden = on;
    panel.hidden = !on;
    if (!on) return;
    var st = qpCol;
    var title = qpQs('[data-qp-info="col-title"]');
    if (title) title.textContent = '集合「' + st.name + '」';
    // 过滤输入框不回写：那一格是用户正在打的草稿，st.q 是**已经搜过**的那一份。
    // 每次读都把它按回去，草稿就活不过一次翻页。
    var size = qpQs('[data-qp-csize="size"]');
    if (size) size.value = String(st.size);
    qpPaintDetail(st);
    qpPaintNote(st);
    qpPaintBar(st);
    qpPaintPoints(st);
  }

  function qpPaintNote(st) {
    var note = qpQs('[data-qp-info="col-note"]');
    if (!note) return;
    if (st.busy) { note.textContent = '读取中…'; return; }
    var t = st.truncated ? '（扫描到达上限，往后还有没匹配的）' : '';
    note.textContent = st.error
      || (st.list.length
        ? (st.q ? '匹配到本页 ' + st.list.length + ' 条' + t : '本页 ' + st.list.length + ' 条' + t)
        : (st.q ? '没有匹配这个过滤词的向量点' + t : '这个集合里还没有向量点（空集合）'));
  }

  /** 翻页条 + 勾选条共用一次落笔，因为它们读的是同一份 st（page/nextOffset/sel）。
   *  「上一次删了什么」那句回执挂在**勾选那一格**上，不跟读数那一格混：两处各写一处就会互相盖掉。 */
  function qpPaintBar(st) {
    var prev = qpQs('[data-qp="col-prev"]');
    var next = qpQs('[data-qp="col-next"]');
    var read = qpQs('[data-qp-info="col-page"]');
    if (read) {
      read.textContent = (st.page + 1) + ' 页 · 扫过 ' + (st.scanned || 0) + ' 行 · '
        + (st.nextOffset ? '库里还有' : '已到末尾');
    }
    if (prev) prev.disabled = st.busy || st.page <= 0;
    if (next) next.disabled = st.busy || !st.nextOffset;
    var all = qpQs('[data-qp="col-all"]');
    var picked = Object.keys(st.sel || {}).length;
    if (all) {
      all.checked = picked > 0 && picked >= st.list.length;
      all.disabled = st.busy || !st.list.length;
    }
    var del = qpQs('[data-qp="col-delpts"]');
    if (del) del.disabled = st.busy || picked === 0;
    var sel = qpQs('[data-qp-info="col-sel"]');
    if (sel) sel.textContent = picked ? '已选 ' + picked + ' 条' : (st.done || '没选条目');
  }

  function qpPaintDetail(st) {
    var box = qpQs('[data-qp-info="col-detail"]');
    if (!box) return;
    if (!st.name) { box.innerHTML = ''; return; }
    if (st.detailBusy) { box.innerHTML = '<div class="qp-empty">集合详情读取中…</div>'; return; }
    if (st.detailError || !st.detail) {
      box.innerHTML = '<div class="qp-empty">' + esc(st.detailError || '没读到集合详情') + '</div>';
      return;
    }
    var dt = st.detail;
    var cell = function (k, v) {
      return '<div class="kbmp-drow"><span class="kbmp-dk">' + k + '</span><span class="kbmp-dv">' + v + '</span></div>';
    };
    var h = '<div class="kbmp-dgrid">'
      + cell('状态', esc(dt.status || '—'))
      + cell('向量维度', dt.vectorSize ? esc(dt.vectorSize) : '—')
      + cell('距离度量', esc(dt.distance || '—'))
      + cell('点数', dt.pointsCount === undefined || dt.pointsCount === null ? '—' : esc(dt.pointsCount))
      + cell('已建索引的向量', dt.indexedVectors === undefined || dt.indexedVectors === null ? '—' : esc(dt.indexedVectors))
      + cell('段数', dt.segmentsCount === undefined || dt.segmentsCount === null ? '—' : esc(dt.segmentsCount))
      + cell('优化器', esc(dt.optimizerStatus || '—'))
      + cell('载荷落盘', dt.onDiskPayload === true ? '是' : '否')
      + cell('知识库在用', dt.active === true ? '是（这个库正被检索链路读写）' : '否')
      + '</div>';
    // 字段索引：别的程序建的集合往往一条都没有，那一句要说成「没有」而不是留一片空——
    // 空白在这一族里从来读不出意思。
    var fs = dt.payloadFields || [];
    if (!fs.length) {
      h += '<div class="kbmp-dfields-none">没有建过任何载荷字段索引（按字段过滤检索时会是全表扫）。</div>';
    } else {
      h += '<table class="qp-table kbmp-dfields"><thead><tr><th>字段</th><th>索引类型</th><th>点数</th></tr></thead><tbody>';
      fs.forEach(function (pf) {
        h += '<tr><td>' + esc(pf.key) + '</td><td>' + esc(pf.dataType || '—') + '</td>'
          + '<td>' + (pf.points === undefined || pf.points === null ? '—' : esc(pf.points)) + '</td></tr>';
      });
      h += '</tbody></table>';
    }
    box.innerHTML = h;
  }

  /** 点列表：一条一张卡，卡头挂着「勾选 / 篇名 / 第几块 / 点 id / 复制 id / 载荷开关」。
   *  勾选与「载荷」都只改这一片 DOM，不重新发请求：整份重画会让用户刚展开的那格又合上。 */
  function qpPaintPoints(st) {
    var listEl = qpQs('[data-qp-info="col-list"]');
    if (!listEl) return;
    if (st.busy) { listEl.innerHTML = '<div class="qp-empty">读取中…</div>'; return; }
    if (st.error) { listEl.innerHTML = '<div class="qp-empty">' + esc(st.error) + '</div>'; return; }
    if (!st.list.length) { listEl.innerHTML = ''; return; }
    var h = '';
    st.list.forEach(function (s) {
      var id = qpAttr(s.id);
      var picked = !!st.sel[id];
      h += '<div class="kbmp-scard' + (picked ? ' kbmp-scard-picked' : '') + '"><div class="kbmp-scard-head">'
        + '<input type="checkbox" class="kbmp-scard-pick" data-qp-ppick="' + id + '"'
        + (picked ? ' checked' : '') + ' title="勾选这一条" />'
        + '<span class="kbmp-scard-src" title="' + qpAttr(s.sourceName || '') + '">' + esc(s.sourceName || '（无篇名）') + '</span>'
        + '<span class="kbmp-scard-meta">#' + (s.chunkIdx === undefined || s.chunkIdx === null ? '?' : s.chunkIdx)
        + (s.media ? ' · ' + esc(s.media) : '') + '</span>'
        + '<span class="kbmp-scard-id" title="向量点 id（删点与排查用的就是它）">' + esc(s.id) + '</span>'
        + '<button class="qp-btn kbmp-btn-mini" type="button" data-qp="col-copyid" data-qp-id="' + id + '">复制ID</button>'
        + '<button class="qp-btn kbmp-btn-mini" type="button" data-qp="col-payload" data-qp-id="' + id + '">'
        + (st.payload[id] ? '收起载荷' : '看载荷') + '</button>'
        + '</div><div class="kbmp-scard-text">' + esc(s.text || '') + '</div>';
      if (st.payload[id]) {
        h += '<pre class="kbmp-scard-payload">' + esc(s.payloadJson || '（这条点没有载荷）') + '</pre>';
      }
      h += '</div>';
    });
    listEl.innerHTML = h;
  }

  /** 勾选/取消本页某一条：卡片的高亮直接从那枚 checkbox 往上找一张卡改（不把点 id 拼进选择器串，
   *  多一处拼字符串就多一处转义债）。一动勾选，「已按点名删除 N 条」那句回执就退场。 */
  function qpColPick(id, on, box) {
    var st = qpCol;
    if (!st || !st.name) return;
    id = String(id || '');
    if (!id) return;
    if (on) st.sel[id] = true; else delete st.sel[id];
    st.done = '';
    var card = box && box.closest ? box.closest('.kbmp-scard') : null;
    if (card) card.className = 'kbmp-scard' + (on ? ' kbmp-scard-picked' : '');
    qpPaintBar(st);
  }

  function qpColPickAll(on) {
    var st = qpCol;
    if (!st || !st.name) return;
    st.sel = {};
    st.done = '';
    if (on) {
      st.list.forEach(function (s) { st.sel[String(s.id)] = true; });
    }
    qpPaintFace();
  }

  /** 复制一条的点 id：粘进 curl 里排查「这一条到底删没删」用的就是它，不是篇名。 */
  function qpColCopyId(id, btn) {
    id = String(id || '');
    if (!id) return;
    copyTextWithHint(id, btn);
  }

  /** 展开/收起一条的完整载荷：纯前端开关，不发请求（载荷本来就随这一页一起回来了）。 */
  function qpColPayloadToggle(id) {
    var st = qpCol;
    if (!st || !st.name) return;
    id = String(id || '');
    if (!id) return;
    if (st.payload[id]) delete st.payload[id]; else st.payload[id] = true;
    qpPaintPoints(st);
  }

  /** 删掉勾选的那几条：回包是「动作之后的整包读数 + deleted」，所以集合表与详情一起更新。
   *  deleted 画成「已按点名删除 N 条」——Qdrant 的删点回包里没有真落数那一列（本机 1.19.2 实测），
   *  界面不许说成「真删了 N 条」。 */
  function qpColDelPoints() {
    var st = qpCol;
    if (!st || !st.name || st.busy) return;
    var ids = Object.keys(st.sel || {});
    if (!ids.length) {
      st.done = '先勾选要删的向量点（这一页里一条都没勾）。';
      qpPaintBar(st);
      return;
    }
    if (!window.confirm('确定删除选中的 ' + ids.length + ' 条向量点？此操作不可恢复（台账与盘上源文件还在，下次扫描会重新灌回向量）。')) return;
    st.busy = true;
    st.done = '';
    qpPaintFace();
    qpPost('points-delete', { name: st.name, ids: ids }).then(function (rd) {
      if (rd && rd.collections) qpTakeReading(rd);
      st.done = '已按点名删除 ' + (rd && rd.deleted !== undefined ? rd.deleted : ids.length) + ' 条。';
      st.sel = {};
    }, function (e) {
      st.done = (e && e.message) || '删除向量点失败';
    }).then(function () {
      st.busy = false;
      qpColAsk();
      qpColDetailAsk();
      qdrantPaint();
    });
  }

  function qdrantOpenPanel() {
    closeTsMenu();
    // 同一块地皮只有一个主人：**非标签**的覆盖区（worker 编辑窗、轨迹详情那几张）
    // 层叠序号比这块面板高一档，不先摘掉就是按了没反应。
    // 标签页那几张不必在这里摘：标签本身互斥（12f 的 workTabActivate 收起其余面板）。
    $$('.modal.region:not(.tabbed)').forEach(function (m) { m.hidden = true; });
    // 显形、重拉读数（qdrantPaint/qdrantAsk）住在 12f WORK_TABS 的 onShow 上：
    // 切标签回来也要重拉，放在这里就只覆盖「从菜单点开」那一条路。
    workTabOpen('qdrant');
  }

  function qdrantClosePanel() {
    // 关的是标签（栏上那枚 ✕ / Esc）：集合面收回由 12f WORK_TABS 的 onClose 负责 ——
    // 面板 DOM 是常驻复用的，不丢掉那一份状态的话，下一次点开会直接落在上一次那个集合的翻页面上。
    workTabClose('qdrant');
  }

  var qdrantMenuItem = $('#tsMenuQdrant');
  if (qdrantMenuItem) qdrantMenuItem.addEventListener('click', qdrantOpenPanel);

  // 面板自带的 ✕ 已随换形退场（出口是标签上那枚 ✕，见 12f）。

  // 起停与刷新不再各自绑一枚按钮：header 那几枚钮已退场，动作挂在服务那一行上，走下面同一条委托。

  // 展开「更多」菜单时顺带刷新一次读数（点开才算，不开不打扰）——与 12c 那一项同一个时机
  var qdrantMenuBtn = $('#tsMenuBtn');
  if (qdrantMenuBtn) qdrantMenuBtn.addEventListener('click', function () { qdrantAsk(); });

  // ── 面板内那一片的委托：一块静态 DOM，一套生命周期 ────────────────────────────────
  //
  // 与画布侧 02b 同一形状（委托而非逐个绑定：这一族现在有 19 枚钮 + 两枚勾选 + 一枚下拉，
  // 一套比 21 套省心）。checkbox 与 select 的 change 不走 click，单独接一次。
  var qpPanelRoot = $('#qdrantPanel');
  if (qpPanelRoot) {
    qpPanelRoot.addEventListener('click', function (e) {
      var t = e.target.closest ? e.target.closest('[data-qp],[data-qp-qcol]') : null;
      if (!t) return;
      if (t.hasAttribute('data-qp-qcol')) { qpColOpen(t.getAttribute('data-qp-qcol')); return; }
      var act = t.getAttribute('data-qp');
      if (act === 'copy-server') qpCopyServer(t);
      else if (act === 'probe') qpProbeAsk();
      else if (act === 'qd-toggle') qpToggleService();
      else if (act === 'qd-refresh') qdrantAsk();
      else if (act === 'newcol') qpCreateToggle();
      else if (act === 'create') qpCreateSubmit();
      else if (act === 'create-cancel') qpCreateToggle(false);
      else if (act === 'clear') qpClearToggle(t.getAttribute('data-qp-col'));
      else if (act === 'clear-yes') qpClearSubmit();
      else if (act === 'clear-no') qpClearToggle('');
      else if (act === 'delcol') qpDelCol(t.getAttribute('data-qp-col'));
      else if (act === 'col-back') qpColBack();
      else if (act === 'col-search') qpColSearch();
      else if (act === 'col-prev') qpColPrev();
      else if (act === 'col-next') qpColNext();
      else if (act === 'col-delpts') qpColDelPoints();
      else if (act === 'col-payload') qpColPayloadToggle(t.getAttribute('data-qp-id'));
      else if (act === 'col-copyid') qpColCopyId(t.getAttribute('data-qp-id'), t);
    });
    qpPanelRoot.addEventListener('change', function (e) {
      var t = e.target;
      if (!t || !t.getAttribute) return;
      if (t.getAttribute('data-qp') === 'col-all') qpColPickAll(!!t.checked);
      else if (t.getAttribute('data-qp-csize') === 'size') qpColSizeApply();
      else if (t.hasAttribute('data-qp-ppick')) qpColPick(t.getAttribute('data-qp-ppick'), !!t.checked, t);
    });
    // 过滤框那句 placeholder 写了「回车或点搜索」，就得真的接住回车：
    // 不接的话用户按下回车什么也没发生，而那正是他判断「这一格坏了」的依据。
    qpPanelRoot.addEventListener('keydown', function (e) {
      if (e.key !== 'Enter') return;
      var t = e.target;
      if (t && t.getAttribute && t.hasAttribute('data-qp-colq')) { qpColSearch(); return; }
      if (t && t.getAttribute && t.hasAttribute('data-qp-clear')) { qpClearSubmit(); }
    });
  }

  // Esc 关掉这块面板：绑定在 capture 阶段并截断冒泡。
  // 为什么必须截断：bindModals 在 document 的冒泡阶段挂了「Esc 把所有 .modal 全关」，
  // 这块面板不是 .modal（它盖的是整块工作区，样式与生命周期都不同），不截就会一次按下关掉两层。
  document.addEventListener('keydown', function (e) {
    var panel = $('#qdrantPanel');
    if (e.key === 'Escape' && panel && panel.classList.contains('active')) {
      e.stopPropagation();
      qdrantClosePanel();
    }
  }, true);
