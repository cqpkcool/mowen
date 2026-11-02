  // ==================================================== 桌面壳：开机自动启动
  //
  // 这一项把 --autostart 那条命令行能力接到界面上。为什么必须在界面上：装成 PWA 的人
  // 不会去翻终端文档，而图标点开的是 http://127.0.0.1:8080 —— 没人监听就是一片「无法访问」。
  // 只有已经在跑的这个进程能替用户写操作系统的登录项（浏览器自己写不了），所以入口长在
  // 菜单里、动作打在 /api/desktop/autostart 上。
  //
  // 三条口径：
  //   ① 只在展开「更多」菜单时问一次，不加常驻轮询：登录项一年改不了几次，为此每几秒打
  //     一条请求不值；问不出来（失败/不支持）就整项不画，与 git 功能那套纪律同口径 ——
  //     宁可看不见，也不画一枚按了才告诉用户「本机没这功能」的开关。
  //   ② 点一下 = 一次显式写入。这项动作改的是操作系统开机行为，绝不在页面加载时替用户开；
  //     后端钉了同一条（POST 只认 enable/disable，且写完必回读再报），所以这里的标签只照抄
  //     回包，不自己猜「我应该已经写上了」。
  //   ③ 四种状态各有各的一句话：已开启 / 未开启 / 登记指向别处（换过安装目录）/
  //     登记指向已删除的程序 —— 后两种正是「图标某天早上起来点不开」的成因，
  //     按这一下就把它改回本机现值，所以文字里带「点一下」。

  var autostartInfo = null;   // 最近一次 /api/desktop/autostart 回包；null = 还没问到 / 问失败
  var autostartBusy = false;  // 在飞的那一次点击：期间不接第二下（两个动作在登录项上会互相踩）

  /** 一句话状态，取自回包三个旗子的组合；顺序即优先级（最要紧的「起不来」先说）。 */
  function autostartText(info) {
    if (info.registered === true) {
      if (info.staleExe === true) return '开机自动启动：指向的程序已不在（点一下改回本机）';
      if (info.matches !== true) return '开机自动启动：指向的不是本机这套（点一下改回）';
      return '开机自动启动：已开启';
    }
    if (info.canEnable === false) return '开机自动启动：现在开不了';
    return '开机自动启动：未开启';
  }

  function autostartPaint() {
    var item = $('#tsMenuAutostart');
    if (!item) return;
    var info = autostartInfo;
    // supported 判据用严格 === false 之外的「不是真」：键整个缺席时也不该画（后端一定会给，
    // 缺席说明打到的是旧服务，那时开关按下去是 404）
    if (!info || info.supported !== true) {
      item.style.display = 'none';
      return;
    }
    item.style.display = '';
    var label = $('#tsMenuAutostartLabel');
    if (label) label.textContent = autostartText(info);
    // title 里带的是后端那句实话（含为什么不能开、以及 mac 的「本次登录不会生效」）
    var tip = info.summary || '';
    if (info.reason) tip = tip ? tip + '\n' + info.reason : info.reason;
    if (info.hint) tip = tip ? tip + '\n' + info.hint : info.hint;
    item.title = tip;
  }

  /** 读一次登记状态。失败不弹错：菜单里的一行字读不到就是不显示，用户没在等它。 */
  function autostartAsk() {
    return api('GET', '/api/desktop/autostart').then(function (d) {
      autostartInfo = d || null;
    }, function (err) {
      autostartInfo = null;
      log('warn', 'autostart', '读开机自启状态失败:', err && err.message);
    }).then(autostartPaint);
  }

  /** 真写一次操作系统登录项：wantOff=true 摘登记，false 开（或把「指向别处/已删程序」改回本机现值）。 */
  function autostartWrite(wantOff) {
    autostartBusy = true;
    return api('POST', '/api/desktop/autostart', { action: wantOff ? 'disable' : 'enable' }).then(function (d) {
      autostartInfo = d || null;
      var on = !!(d && d.registered === true && d.matches === true);
      toast(on ? '已设为开机自动启动' : '已取消开机自动启动', 'ok');
      // mac 写完 plist 并不会让本次登录就带上它 —— 不提醒等于让用户重启才发现没起
      if (d && d.hint) toast(d.hint, 'ok');
    }, function (err) {
      toast((err && err.message) || '开机自动启动设置失败', 'err');
      log('warn', 'autostart', '写入失败:', err && err.message);
    }).then(function () {
      autostartBusy = false;
      autostartPaint();
    });
  }

  function autostartToggle() {
    var info = autostartInfo;
    if (!info || autostartBusy) return;
    // 「关」只有一种情形：登记确实指向本机这一套。指向别处 / 指向已删的程序时，
    // 这一行字承诺的是「点一下改回本机」，所以那一下必须写回现值 —— 摘掉它是下一次点击的事。
    var wantOff = info.registered === true && info.matches === true;
    if (!wantOff && info.canEnable === false) {
      // 灰着不动是沉默失败：这一行字既然显示出来了，按下去就得说出为什么不行
      toast(info.reason || '当前不能开启开机自动启动', 'err');
      return;
    }
    closeTsMenu();
    // 2026-11-02 用户裁定「开机启动需要弹用户确认对话框，才开启」：开启（含「指向别处 / 已删程序」
    // 的修复）是一次对操作系统登录项的写入，先让用户确认；点「取消」就什么都不做。关闭不确认。
    if (wantOff) return autostartWrite(true);
    return confirmDialog('开启后，本程序会在每次登录系统时自动启动。\n确定要把「开机自动启动」打开吗？').then(function (ok) {
      if (ok) return autostartWrite(false);
    });
  }

  // 入口挂在「更多」按钮上：每次展开菜单顺带刷新一次读数（点开才算，不开不打扰）
  var autostartMenuBtn = $('#tsMenuBtn');
  if (autostartMenuBtn) autostartMenuBtn.addEventListener('click', function () { autostartAsk(); });

  var autostartItem = $('#tsMenuAutostart');
  if (autostartItem) autostartItem.addEventListener('click', autostartToggle);
