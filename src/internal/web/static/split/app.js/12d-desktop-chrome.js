  // ==================================================== 桌面壳：无边框形状的窗口把手
  //
  // 这一段只在桌面壳的**无边框形状**里跑起来。判据是地址上那段壳标记
  // （#mowen-shell=1&close=hide|quit），它由 Go 侧 desktop.shellMarker 拼在跳转地址上 ——
  // 那是唯一出处，这里不猜第二遍。
  //
  // 为什么不拿「window.chrome.webview 在不在」当判据：装了 Edge 的**普通浏览器**里那个对象同样
  // 存在（它是 WebView2 的宿主桥，不是 Wails 才有的东西），拿它当判据的结果是浏览器标签上长出
  // 一条假的窗口把手，按下去把窗口消息投给一个根本不存在的壳。反过来「标记在而桥不在」也确实
  // 存在：用户把带片段的地址收藏了、第二天在浏览器里打开 —— 那一刻要的是退回原生那张脸
  // （把手整条不画），而不是画三枚点不动的钮。两道判据各挡一侧，所以都在。
  //
  // 投出去的都是 Wails 前端消息分发器认得的**裸字符串**（drag / resize:<边> / Wm / Wt / WH / Q），
  // 不走 window.wails.* 那套绑定 API：换源之后文档里根本没有 wails 对象（实测 hasWails 与
  // hasRuntime 都是 undefined），只剩 go-webview2 注入的这一条 postMessage。而这条通道上每一条
  // 消息都要过 Go 侧 BindingsAllowedOrigins 那道闸门（口径见 desktop.bindingsOrigin）——
  // 闸门没开时的表现是「按了没反应」，日志外面一条报错都不会有。
  //
  // 三条口径：
  //   ① 关闭那枚钮投 WH 还是 Q 直接抄地址里的 close= 值：起了托盘时关窗该是「藏起来，托盘还能
  //     把它带回前台」，没起托盘时关窗该是「退出」。两种情形下它都是用户手里唯一的把手，
  //     投错的那一下是「窗口不见了而进程还在，而且再也找不回来」。
  //   ② 拖动只在左键、且只在一次点击的第一下投：第二下要留给 dblclick（双击顶部栏 = 最大化/还原），
  //     而 drag 一投出去就进了操作系统的移动循环，那一下再也回不到 dblclick。栏里的交互件不启动
  //     拖动 —— 否则点「最小化」的那一下会先把窗口拖走，click 永远等不到。
  //     这道白名单按**角色**认，不能只认 <button>：2026-10-30 标签栏搬进顶栏之后，工作区标签是
  //     <div role="tab">（里面那个 ✕ 才是 button），只认 button 的那一版会把「点标签」变成「拖窗口」，
  //     表现就是栏上每枚标签都点了没反应、而同一排的 ✕ 关得掉。
  //   ③ 边框带按下去投的是**那一条带自己 data-edge 上写的边名**，JS 里不再维护第二份八方向的表：
  //     第一份住在 CSS（光标形状），第三份一旦出现就必然分叉。

  (function () {
    var hash = (location.hash || '').replace(/^#/, '');
    if (hash.indexOf('mowen-shell=1') < 0) return;
    var bridge = window.chrome && window.chrome.webview;
    if (!bridge || typeof bridge.postMessage !== 'function') return;

    // close= 缺省时按 Q（退出）而不是按 WH（藏起来）：那一刻没有托盘会替用户把它带回来，
    // 留一个「窗口没了但进程还在」比多退一次进程难发现得多。
    var closeMatch = hash.match(/(?:^|&)close=(hide|quit)(?:&|$)/);
    var closeMsg = closeMatch && closeMatch[1] === 'hide' ? 'WH' : 'Q';

    // 这个 class 是 CSS 那一族规则的唯一开关（三条外沿让位 + 顶部栏禁选文字）。
    document.documentElement.classList.add('sb-frameless');
    $('#sbBtns').hidden = false;
    $('#sbEdges').hidden = false;

    function post(msg) { bridge.postMessage(msg); }

    // 顶部那条栏兼作拖动区：它本来就写着应用名，也就是原生形状下标题栏该在的位置。
    var topbar = $('.topbar');
    topbar.addEventListener('mousedown', function (e) {
      if (e.button !== 0 || e.detail !== 1) return;
      if (e.target.closest('button, [role="tab"]')) return;
      post('drag');
    });
    topbar.addEventListener('dblclick', function (e) {
      if (e.target.closest('button, [role="tab"]')) return;
      post('Wt');
    });

    $('#sbMinBtn').addEventListener('click', function () { post('Wm'); });
    // 最大化与还原是同一条消息：分发器上的 Wt 是 toggle，而页面拿不到窗口的真实状态 ——
    // 所以这一枚不自称「已最大化」，图标始终是那一方框（画一个假的勾比没有勾更糟）。
    $('#sbMaxBtn').addEventListener('click', function () { post('Wt'); });
    $('#sbCloseBtn').addEventListener('click', function () { post(closeMsg); });

    $$('.sb-edge').forEach(function (band) {
      band.addEventListener('mousedown', function (e) {
        if (e.button !== 0) return;
        post('resize:' + band.getAttribute('data-edge'));
      });
    });

    // ==================================================== 「打开一个地址」交给系统浏览器
    //
    // 原生窗口里没有「新窗口」这件事：Wails 从不处理 NewWindowRequested，于是 window.open 交回的是一个
    // 永远不显示的上下文（#43 实测：句柄不 null、不 closed、一秒后连 location 都读不到，
    // 而进程名下的顶层窗口一个都不多）。页面里那几处「点开大图 / 点开外链」因此全是静默失效。
    //
    // 两条入口都要管，因为页面里两种写法都在用：`window.open(...)`（图片气泡、附件 chip）
    // 与 `<a target="_blank">`（正文 markdown 链接、后台任务那条 URL）。
    //
    // 判据仍是上面那一道（壳标记 + 桥在）：这一条其实用不到桥，但「用户把带片段的地址
    // 收藏了、第二天在浏览器里打开」那一侧要的正是**别**把 window.open 换掉 —— 在真浏览器里
    // 它是好的，换掉反而把唯一能用的一条路堵了。两道判据一个开关，不在这另起第二个判断。
    // 只代做这一张表里的协议，表本身与 Go 侧 openableURL 的白名单是同一条判据的两份写法 ——
    // 所以它是一张表而不是一个字面量正则：围栏能把两侧各自读出来比一遍。
    // 分叉的表现是**静默**的：这里放行、Go 那侧拒了，请求吃一个 400 又被 .catch 吞掉，
    // 用户看到的仍然是「点了没反应」，也就是这一族开工前要治的那个病本身。
    // mailto:/blob:/data: 在操作系统那侧各有各的形态（blob: 更是只活在这一页里，
    // 交给外部浏览器必然是一个打不开的地址），而这一族的用途只有「打开一个网页」。
    // 不在表里就是「别拦，让原生那条路自己走」—— 宁可点了没反应，也不要假装开了。
    var openableSchemes = ['http', 'https'];
    var openableRe = new RegExp('^(' + openableSchemes.join('|') + '):', 'i');

    function toSystemBrowser(raw) {
      var abs = '';
      try { abs = new URL(raw, location.href).href; } catch (e) { return false; }
      if (!openableRe.test(abs)) return false;
      api('POST', '/api/desktop/open-url', { url: abs }).catch(function () {});
      return true;
    }

    var nativeOpen = window.open;
    window.open = function (u, t) {
      // 只接「开新窗口」这一类：`_self` 与不传地址的写法（拿空白页再写内容那一族）一律交回原生 ——
      // 幽灵句柄是壳的性质，不是这里的选择，能不改的行为就不改。
      var target = (t === undefined || t === null || t === '') ? '_blank' : String(t);
      if (u && target === '_blank' && toSystemBrowser(String(u))) return null;
      return nativeOpen ? nativeOpen.apply(window, arguments) : null;
    };

    // 捕获阶段（true）：链接上那些自己的 click 处理（复制地址、埋点）照旧跑，
    // 冒泡阶段的监听器也就看见「点了但没导航」这个终态，而不是被这里提前掐断。
    document.addEventListener('click', function (e) {
      var a = e.target && e.target.closest ? e.target.closest('a') : null;
      if (!a) return;
      var href = a.getAttribute('href');
      if (!href) return;
      var abs = '';
      try { abs = new URL(href, location.href).href; } catch (err) { return; }
      // 两种都要拦：带 target=_blank 的（开新窗口 = 壳里开不出来），
      // 以及跨源、不带 target 的 —— 后者在壳里更糟，它会把**当前这一页**换成别人的网站，
      // 而这一页没有地址栏、也没有后退，用户只剩关掉窗口这一条路。
      // 同源、不带 target 的普通导航在壳里是活的（实测页面确实被换掉），所以**不动它**。
      var blank = a.target === '_blank';
      var cross = false;
      try { cross = new URL(abs).origin !== location.origin; } catch (err2) { cross = false; }
      if (!blank && !cross) return;
      if (toSystemBrowser(abs)) { e.preventDefault(); e.stopPropagation(); }
    }, true);
  })();
