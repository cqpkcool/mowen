  // ==================================================== 桌面壳：装成独立应用
  //
  // 「安装为桌面应用」不新增页面，只是把同一套前端换个窗口形态跑：
  //   - static/manifest.webmanifest 给名称/图标/独立窗口/任务栏身份；
  //   - static/sw.js 只为满足 Chromium 的可安装判定，它不缓存、也不中介任何请求。
  // 判定与注册都发生在浏览器侧，后端零改动 —— 装好后 start_url 仍是 '/'，同源相对路径
  // 与 SSE 流式那条链路完全复用。
  //
  // 为什么入口挂在左缘「更多」菜单、而不是顶栏：顶栏是常驻面，装完之后那枚按钮就永远
  // 多余；菜单项按「是否真的可安装」出现，装好或被忽略后自然不再占位。
  //
  // 为什么还要一条一次性提示：beforeinstallprompt 只在浏览器里、且判定通过后才发，
  // 单藏在菜单里没人去翻。提示只给一次（localStorage 记标记），点过装或没装都不再打扰。

  var PWA_HINT_SEEN_KEY = 'mowen_pwa_hint_seen';
  var pwaDeferredPrompt = null; // 被 preventDefault 拦下的安装提示，等用户主动点「安装」

  /** 已经跑在独立窗口里就不再谈「安装」：display-mode 是唯一可靠判据（iOS 走 navigator.standalone）。 */
  function pwaIsStandalone() {
    if (window.matchMedia) {
      var modes = ['standalone', 'window-controls-overlay', 'minimal-ui'];
      for (var i = 0; i < modes.length; i++) {
        try {
          if (window.matchMedia('(display-mode: ' + modes[i] + ')').matches) return true;
        } catch (e) { /* 老浏览器不认这个 media query，继续试下一个 */ }
      }
    }
    return !!window.navigator.standalone;
  }

  function pwaShowInstallEntry(on) {
    var item = $('#tsMenuPwaInstall');
    if (item) item.style.display = on ? '' : 'none';
  }

  /** 首启一次的安装提示；无论用户装不装，看过就不再出现。 */
  function pwaHintOnce() {
    var seen = '';
    try { seen = localStorage.getItem(PWA_HINT_SEEN_KEY) || ''; } catch (e) { return; }
    if (seen) return;
    try { localStorage.setItem(PWA_HINT_SEEN_KEY, '1'); } catch (e) { /* 隐私模式写不进，下次再提示 */ }
    toast('可在左缘「更多」里装成桌面应用（需本机服务常驻）', 'ok');
  }

  function pwaInstallNow() {
    if (!pwaDeferredPrompt) {
      toast('当前浏览器没有给出安装入口', 'err');
      return;
    }
    var evt = pwaDeferredPrompt;
    pwaDeferredPrompt = null;
    pwaShowInstallEntry(false);
    evt.prompt();
    evt.userChoice.then(function (choice) {
      if (choice && choice.outcome === 'accepted') {
        // 真正落地以 appinstalled 为准，这里只负责把「点了接受」说出来
        toast('正在安装…', 'ok');
      } else {
        // 拒绝后 Chromium 短期内不再发 beforeinstallprompt，入口就此收起
        log('info', 'pwa', '用户取消安装');
      }
    });
  }

  // 注册 SW：loopback（http://127.0.0.1）本身就是安全上下文，无需 HTTPS。
  // 注册失败不影响对话功能，只是拿不到安装入口，所以只记日志不弹错。
  if ('serviceWorker' in navigator && window.isSecureContext) {
    navigator.serviceWorker.register('/sw.js').catch(function (err) {
      log('warn', 'pwa', 'service worker 注册失败:', err && err.message);
    });
  }

  window.addEventListener('beforeinstallprompt', function (e) {
    e.preventDefault(); // 不拦就交给浏览器自己的安装气泡，菜单项永远轮不到
    if (pwaIsStandalone()) return;
    pwaDeferredPrompt = e;
    pwaShowInstallEntry(true);
    pwaHintOnce();
  });

  window.addEventListener('appinstalled', function () {
    pwaDeferredPrompt = null;
    pwaShowInstallEntry(false);
    toast('已装为桌面应用', 'ok');
  });

  // 已经装在桌面里时，把入口按死：判定通过与否都不该再显示
  if (pwaIsStandalone()) pwaShowInstallEntry(false);

  var pwaInstallItem = $('#tsMenuPwaInstall');
  if (pwaInstallItem) pwaInstallItem.addEventListener('click', pwaInstallNow);
