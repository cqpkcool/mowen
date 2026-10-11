  // ==================================================== Qdrant 管理（本机向量库进程）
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
  //   ③ 「不是本程序起的那一个」与「本程序起的」分开说：停止那枚按下去时，后端要么真的收掉
  //     自己拉起的那个，要么原话回一句不代停 —— 两种都看得见，不存在灰着不动的沉默失败。

  var qdrantInfo = null;   // 最近一次 /api/ai/qdrant/status 回包；null = 还没问到 / 问失败
  var qdrantBusy = false;  // 在飞的那一次起/停：期间不接第二下（两条命令在同一个端口上会互相踩）

  /** 菜单那一行的措辞：只说「在不在应答」，归属与原因留进面板 —— 那一行放不下第二句话。 */
  function qdrantMenuText(info) {
    if (!info) return 'Qdrant 管理';
    if (info.reachable === true) return 'Qdrant 管理：运行中';
    return 'Qdrant 管理：未运行';
  }

  /** 面板顶部那一行：把「谁的进程」说出来，因为停止那枚的行为正由它决定。 */
  function qdrantStateText(info) {
    if (!info) return '还没读到状态';
    if (info.reachable === true) {
      var ver = info.version ? ' v' + info.version : '';
      return info.owned === true
        ? '正在应答' + ver + '，本程序拉起' + (info.pid ? '（PID ' + info.pid + '）' : '')
        : '正在应答' + ver + '，不是本程序拉起的';
    }
    return '没有在应答';
  }

  /** 一行读数：值缺席时写「—」而不是空串——空串与「读到了但是空的」在界面上分不开。 */
  function qdrantFill(sel, val) {
    var n = $(sel);
    if (n) n.textContent = (val === undefined || val === null || val === '') ? '—' : String(val);
  }

  /** 集合表：后端已把点数、维度与「是不是当前那个」算好，这里只排出来，不再算一遍。 */
  function qdrantPaintList(info) {
    var box = $('#qpList');
    if (!box) return;
    while (box.firstChild) box.removeChild(box.firstChild);
    var cols = (info && info.collections) || [];
    if (!info || info.reachable !== true) {
      box.appendChild(el('div', 'qp-empty', '没有在应答时读不到集合清单——先把它起来，或看上面那句原因。'));
      return;
    }
    if (!cols.length) {
      box.appendChild(el('div', 'qp-empty', '地址在应答，但库里还没有任何集合。画布上的知识库节点第一次检索（或面板里灌一次目录）会建出第一个。'));
      return;
    }
    var table = el('table', 'qp-table');
    var head = el('tr');
    ['集合', '状态', '向量维度', '点数'].forEach(function (h) { head.appendChild(el('th', '', h)); });
    table.appendChild(head);
    var body = el('tbody');
    cols.forEach(function (c) {
      var tr = el('tr');
      var nameTd = el('td');
      nameTd.appendChild(document.createTextNode(c.name || ''));
      // 「当前那个」的旗子由后端按 ai.kb.collection 的现值标（active），前端不认配置键名
      if (c.active === true) nameTd.appendChild(el('span', 'qp-flag', '知识库在用'));
      tr.appendChild(nameTd);
      tr.appendChild(el('td', '', c.status || ''));
      tr.appendChild(el('td', '', c.vectorSize ? c.vectorSize : '—'));
      tr.appendChild(el('td', '', c.pointsCount === undefined ? '—' : c.pointsCount));
      body.appendChild(tr);
    });
    table.appendChild(body);
    box.appendChild(table);
  }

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
    qdrantFill('#qpState', qdrantStateText(info));
    qdrantFill('#qpBase', info && info.baseUrl);
    var exe = info && info.exePresent === true ? info.exePath : ((info && info.exePath) || '') + '（不在盘上）';
    qdrantFill('#qpExe', info ? exe : '');
    qdrantFill('#qpVersion', info && info.version);
    var proc = '';
    if (info && info.owned === true && info.pid) {
      proc = '本程序拉起 · PID ' + info.pid;
      if (info.startedAtMs) proc += ' · ' + new Date(info.startedAtMs).toLocaleString();
    } else if (info && info.reachable === true) {
      proc = '不是本程序拉起的';
    }
    qdrantFill('#qpPid', info ? proc : '');
    // 一句话把「连不上的原因」和「刚退出是为什么」并成一处：两格都能空，用户只需读一段
    var notice = '';
    if (info) {
      if (info.reason) notice = info.reason;
      if (info.exitReason) notice = notice ? notice + '\n上一次退出：' + info.exitReason : '上一次退出：' + info.exitReason;
    }
    var box = $('#qpNotice');
    if (box) box.textContent = notice;
    qdrantPaintList(info);
    var startBtn = $('#qpStartBtn'), stopBtn = $('#qpStopBtn');
    if (startBtn) startBtn.textContent = qdrantBusy ? '处理中…' : '启动';
    if (stopBtn) stopBtn.textContent = qdrantBusy ? '处理中…' : '停止';
  }

  /** 读一次状态。失败不弹错（菜单里那一行读不到就按「未运行」画），面板开着时才把这句搬进去。 */
  function qdrantAsk() {
    return api('GET', '/api/ai/qdrant/status').then(function (d) {
      qdrantInfo = d || null;
    }, function (err) {
      qdrantInfo = null;
      log('warn', 'qdrant', '读向量库状态失败:', err && err.message);
      // 服务本身没答上时那句「为什么」只能在这儿落地：面板开着就把它写进原因格，
      // 否则用户看到的是一片「—」，而那与「库里什么都没有」在界面上分不开
      var box = $('#qpNotice');
      if (box) box.textContent = (err && err.message) || '状态读取失败';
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

  function qdrantOpenPanel() {
    closeTsMenu();
    var panel = $('#qdrantPanel');
    if (!panel) return;
    // 同一块地皮只有一个主人：三张维护窗体现在也是「图标条右侧、顶栏以下」那整块覆盖区
    // （style.css/05 的 .modal.region），它们的层叠序号比这块面板高一档，不先摘掉就是按了没反应。
    $$('.modal.region').forEach(function (m) { m.hidden = true; });
    panel.classList.add('active');
    qdrantPaint();
    qdrantAsk();
  }

  function qdrantClosePanel() {
    var panel = $('#qdrantPanel');
    if (panel) panel.classList.remove('active');
  }

  var qdrantMenuItem = $('#tsMenuQdrant');
  if (qdrantMenuItem) qdrantMenuItem.addEventListener('click', qdrantOpenPanel);

  var qdrantCloseBtn = $('#qpCloseBtn');
  if (qdrantCloseBtn) qdrantCloseBtn.addEventListener('click', qdrantClosePanel);

  var qdrantStartBtn = $('#qpStartBtn');
  if (qdrantStartBtn) qdrantStartBtn.addEventListener('click', function () { qdrantAct('start'); });

  var qdrantStopBtn = $('#qpStopBtn');
  if (qdrantStopBtn) qdrantStopBtn.addEventListener('click', function () { qdrantAct('stop'); });

  var qdrantRefreshBtn = $('#qpRefreshBtn');
  if (qdrantRefreshBtn) qdrantRefreshBtn.addEventListener('click', qdrantAsk);

  // 展开「更多」菜单时顺带刷新一次读数（点开才算，不开不打扰）——与 12c 那一项同一个时机
  var qdrantMenuBtn = $('#tsMenuBtn');
  if (qdrantMenuBtn) qdrantMenuBtn.addEventListener('click', function () { qdrantAsk(); });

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
