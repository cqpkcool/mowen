  // ==================================================== worker 编辑窗「微信」页签：监听启停
  //
  // 配置本体（weChatEnabled / weChatMode / weChatIntervalMs …）由 14-model-table-config.js 的
  // renderWorkerConfig 按 filterGroup='微信自动回复' 渲染进同一页签；本分片只管生命周期：
  // 拉 /wechat/status 刷状态行、按 data-mode 分流「启动 / 停止 / 接管」并调 /wechat/start|stop。
  //
  // 为什么放在 IIFE 内、编号 16d：app.js 的分片由 01 打开的 IIFE 包住、17 收尾，
  // 放在 17 之后会掉到全局作用域而拿不到 api()/toast()/API 这些闭包内的符号。
  // 为什么按 data-mode 分流：未启用时按钮是禁用引导态（按钮文案仍写「启动监听」），
  // 不能靠文案判断该不该发请求。

  // 配置与生命周期都在「微信」页签：上方监听状态行（本段），下方 weChatEnabled 等 ai.wechat.*
  // 字段组（renderWorkerConfig 按 filterGroup 渲染）。点启动 = POST /wechat/start（以本 worker
  // 的 merged 配置拉起，须先保存使配置落库），再点 = 停止；未启用时按钮禁用并给引导。
  // 全进程单监听：监听被别的 worker 持有时按钮显示「接管」。
  function renderWechatListener(w) {
    var enabled = !!(w && w.wechatEnabled);
    var wid = w && w.id;
    if (!enabled) { setWechatListenerNotEnabled(); return; }
    setWechatListenerUI(wid, null);
    api('GET', API + '/' + wid + '/wechat/status').then(function (st) {
      setWechatListenerUI(wid, st || {});
    }).catch(function () {
      setWechatListenerUI(wid, {});
    });
  }

  /** 未启用引导态：按钮禁用（配置就在同页签下方，无需跳转），提示先开启并保存。 */
  function setWechatListenerNotEnabled() {
    var txt = document.getElementById('wechatListenerStatus');
    var btn = document.getElementById('btnWechatToggle');
    if (!txt || !btn) return;
    txt.textContent = '未启用——先在下方开启「启用微信 1:1 自动回复」并保存，再回到此处启动';
    btn.textContent = '启动监听';
    btn.disabled = true;
    btn.setAttribute('data-mode', 'disabled');
  }

  /** 把状态回包刷进监控行；st=null 表示查询中。弹窗已切到别的 worker 时丢弃过期回包。 */
  function setWechatListenerUI(wid, st) {
    var txt = document.getElementById('wechatListenerStatus');
    var btn = document.getElementById('btnWechatToggle');
    if (!txt || !btn) return;
    if (document.getElementById('modalWorker').getAttribute('data-id') !== wid) return;
    if (!st) { txt.textContent = '查询监听状态…'; btn.disabled = true; return; }
    btn.disabled = false;
    btn.setAttribute('data-mode', 'toggle');
    if (st.mine) {
      txt.textContent = '监听运行中（本 worker 承接回复）';
      btn.textContent = '停止监听';
    } else if (st.running) {
      txt.textContent = '监听运行中，当前由其它 worker 承接';
      btn.textContent = '启动监听（接管）';
    } else {
      txt.textContent = '未启动';
      btn.textContent = '启动监听';
    }
  }

  /** 绑定启动/停止按钮（幂等：只绑一次，按 data-id 判断当前 worker）。 */
  function bindWechatListenerToggle() {
    var btn = document.getElementById('btnWechatToggle');
    if (!btn || btn._wechatBound) return;
    btn._wechatBound = true;
    btn.addEventListener('click', function () {
      if (btn.getAttribute('data-mode') !== 'toggle') return; // disabled 引导态不触发生命周期
      var wid = document.getElementById('modalWorker').getAttribute('data-id');
      if (!wid) return;
      var starting = btn.textContent.indexOf('停止') === -1;
      btn.disabled = true;
      btn.removeAttribute('data-mode');
      api('POST', API + '/' + wid + '/wechat/' + (starting ? 'start' : 'stop'), {}).then(function (st) {
        toast(starting ? '微信监听已启动' : '微信监听已停止', 'ok');
        setWechatListenerUI(wid, st || {});
      }).catch(function (e) {
        toast((e && e.message) || '微信监听操作失败', 'err');
        setWechatListenerUI(wid, {});
      });
    });
  }
