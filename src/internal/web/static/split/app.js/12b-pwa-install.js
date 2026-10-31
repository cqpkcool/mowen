  // ==================================================== 桌面壳：可安装性（产品内已无安装入口）
  //
  // 这套交付形态的判定全在浏览器侧，后端零改动：
  //   - static/manifest.webmanifest 给名称/图标/独立窗口/任务栏身份；
  //   - static/sw.js 只为满足 Chromium 的可安装判定，它不缓存、也不中介任何请求。
  // 2026-10-12 用户裁定「安装为桌面应用」那一行不要了：菜单项、它的显隐、那条一次性提示、
  // 以及「暂存事件等用户点安装」那一整条链都摘了；manifest / sw.js / 三枚图标留在盘上。
  //
  // 为什么 SW 注册还留着：摘掉它 Chromium 的可安装判定就过不去，那三份资产会从
  // 「入口没了」变成「连浏览器自己的安装能力也一起废掉」—— 那是改判，不是删入口。
  // 为什么 preventDefault 还留着：不拦，浏览器会在地址栏自己挂一枚安装按钮，等于把用户
  // 刚说不要的那个入口换个地方还回去。这两条都由 e2e/verify_pwa_install.js 在真浏览器里量。

  // 注册 SW：loopback（http://127.0.0.1）本身就是安全上下文，无需 HTTPS。
  // 注册失败不影响对话功能，只是拿不到可安装性，所以只记日志不弹错。
  if ('serviceWorker' in navigator && window.isSecureContext) {
    navigator.serviceWorker.register('/sw.js').catch(function (err) {
      log('warn', 'pwa', 'service worker 注册失败:', err && err.message);
    });
  }

  window.addEventListener('beforeinstallprompt', function (e) {
    e.preventDefault(); // 事件到此为止：既不弹浏览器自带气泡，也没有第二处去 prompt 它
  });
