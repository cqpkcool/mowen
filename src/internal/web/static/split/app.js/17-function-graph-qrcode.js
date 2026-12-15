/* 17-function-graph-qrcode.js — 小红书登录二维码「运行弹窗」 */
//
// 用户裁定：运行 Function Graph 的「扫码登录」模板时，二维码必须直接弹窗显示，
// 让人拿手机扫；不是把二维码写进结果区的一堆 Base64，更不是在对话里输出图片文件。
//
// 挂接方式：主片 fgRunTool() 拿到 xhs_get_login_qrcode 的真实返回后调用
// fgMaybeShowXhsQrcode(name, result)。本片只做展示 + 轮询登录态，不改运行链本身。
//
// 结果区里的 Base64 会被折叠成一行摘要（fgQrcodeDigest），避免几千字符刷屏。

var fgQrDlg = null;          // 当前二维码弹窗的 wfDialog 句柄
var fgQrPollTimer = null;    // 登录态轮询定时器
var fgQrDeadline = 0;        // 本次二维码的截止时间戳
var fgQrDone = false;        // 已登录 / 已关闭，停止轮询
var fgQrOnLogin = null;      // 登录成功回调（运行前门禁用它放行后续节点）
var fgQrOnCancel = null;     // 关窗/放弃回调（门禁用它中止流程，不带着未登录硬跑）

/* ---------- 运行前登录门禁（2026-11-22）------------------------------------------
   截图里「全量删除我的评论」直接 ERR「小红书未登录」：流程启动前没验登录。
   规则：图里含需要登录的 xhs_ 工具时，先真检查登录；未登录弹同一张二维码窗，
   确认登录后放行后续节点，关窗/失败则中止并在结果区如实回显。
   登录模板自身（取码 + 查状态）与「删除 cookies」不需要门禁，否则会死循环。 */
var FG_QR_NO_GATE = 'xhs_get_login_qrcode xhs_check_login_status xhs_delete_cookies';

/** 这张图里有没有「必须先登录」的小红书工具（含函数节点里打包的 steps）。 */
function fgFlowNeedsXhsLogin() {
  var nodes = (fgState && fgState.graph && fgState.graph.nodes) || [];
  var i, j, k, n, f, t;
  for (i = 0; i < nodes.length; i++) {
    n = nodes[i];
    t = n.ref || n.tool || '';
    if (typeof t === 'string' && t.indexOf('xhs_') === 0 &&
        (' ' + FG_QR_NO_GATE + ' ').indexOf(' ' + t + ' ') < 0) return true;
    if (n.kind === 'func' && n.ref) {
      for (j = 0; j < fgState.functions.length; j++) {
        f = fgState.functions[j];
        if (!f || f.id !== n.ref || !f.steps) continue;
        for (k = 0; k < f.steps.length; k++) {
          t = f.steps[k].tool || '';
          if (typeof t === 'string' && t.indexOf('xhs_') === 0 &&
              (' ' + FG_QR_NO_GATE + ' ').indexOf(' ' + t + ' ') < 0) return true;
        }
      }
    }
  }
  return false;
}

/** 工具执行失败文案里是否含小红书风控标记（300013 / 安全限制 / too many requests）。 */
function fgXhsRateLimitedText(txt) {
  return /300013|安全限制|too\s*many\s*requests|security verification|requests too frequent/i.test(String(txt == null ? '' : txt));
}

/** 真查一次登录态（不走离线模拟，与 fgRunTool 的 xhs_ 强制真跑一致）。
 *  返回 'rate_limited' / true / false 三态：风控必须单独识别，
 *  否则会被当成"未登录"而弹二维码——账号只是被临时限流，扫一百次码也没用。 */
function fgGateCheckLogin() {
  return api('POST', '/api/tools/execute', { name: 'xhs_check_login_status', args: {} }).then(function (d) {
    var data = d && d.data !== undefined ? d.data : d;
    var txt = (data && data.result !== undefined) ? data.result : data;
    if ((d && d.ok === false) && fgXhsRateLimitedText(txt)) {
      toast('小红书账号被临时风控（300013 Too many requests），请稍后再登录或降低并发；此时扫码无法解除限制', 'err');
      return 'rate_limited';
    }
    var obj = txt;
    if (typeof txt === 'string') { try { obj = JSON.parse(txt); } catch (e) {} }
    if (fgXhsRateLimitedText(txt)) return 'rate_limited';
    return !!(obj && (obj.is_logged_in === true || obj.isLoggedIn === true));
  }).catch(function () { return false; });
}

/** 弹二维码并等扫码结果：登录 resolve(true)，关窗/取码失败 resolve(false)。 */
function fgGateWaitQrcode() {
  return new Promise(function (resolve) {
    var settled = false;
    function settle(ok) { if (settled) return; settled = true; fgQrOnLogin = null; fgQrOnCancel = null; resolve(!!ok); }
    api('POST', '/api/tools/execute', { name: 'xhs_get_login_qrcode', args: {} }).then(function (d) {
      var data = d && d.data !== undefined ? d.data : d;
      var txt = (data && data.result !== undefined) ? data.result : data;
      var obj = txt;
      if (typeof txt === 'string') { try { obj = JSON.parse(txt); } catch (e) {} }
      if (!obj || !obj.img || !/^data:image\//.test(obj.img)) {
        fgQrStatus('取二维码失败：' + (obj && obj.error ? obj.error : '未拿到图片'));
        settle(false);
        return;
      }
      fgShowXhsQrcodeDialog(obj,
        function () { settle(true); },
        function () { settle(false); });
    }).catch(function (e) {
      settle(false);
      toast('取二维码失败：' + (e && e.message ? e.message : e), 'err');
    });
  });
}

/** fgRunTest 在构造执行链前 await 这个门禁；返回 true 放行、false 中止。 */
function fgEnsureXhsLoginBeforeRun() {
  if (!fgFlowNeedsXhsLogin()) return Promise.resolve(true);
  return fgGateCheckLogin().then(function (logged) {
    if (logged === 'rate_limited') {
      // 风控不是"没登录"：弹码空转只会把账号锁更久，如实中止并提示。
      if (document.getElementById('fgGateNote')) {
        document.getElementById('fgGateNote').textContent = '账号被小红书临时风控（300013），请稍后再试；本次未执行删除。';
      }
      throw new Error('__fg_rate_limited__');
    }
    if (logged) return true;
    toast('小红书未登录，请先扫码确认，再继续执行流程', 'warn');
    return fgGateWaitQrcode();
  });
}


/** 判断工具结果是不是二维码响应，并弹窗。由 fgRunTool 在真调用后调用。 */
function fgMaybeShowXhsQrcode(name, result) {
  if (name !== 'xhs_get_login_qrcode') return result;
  var obj = result;
  if (typeof result === 'string') {
    try { obj = JSON.parse(result); } catch (e) { return result; }
  }
  if (!obj || typeof obj !== 'object' || !obj.img) return result;
  // 模拟态的 img 是占位串，不弹真窗。
  if (!/^data:image\//.test(obj.img)) return result;
  fgShowXhsQrcodeDialog(obj);
  // 结果区回显去掉 Base64，只留结构摘要。
  var digest = {};
  Object.keys(obj).forEach(function (k) {
    digest[k] = (k === 'img') ? ('<Base64 PNG ' + obj.img.length + ' 字符，见弹窗>') : obj[k];
  });
  return digest;
}

/** 把毫秒/时长串换算成截止时间。后端返回如 "4m0s"。 */
function fgQrcodeDeadline(timeout) {
  var ms = 4 * 60 * 1000;
  if (typeof timeout === 'string') {
    var m = timeout.match(/(\d+)m/), s = timeout.match(/(\d+)s/);
    if (m) ms = parseInt(m[1], 10) * 60000 + (s ? parseInt(s[1], 10) * 1000 : 0);
  } else if (typeof timeout === 'number' && timeout > 0) {
    ms = timeout > 1e9 ? timeout : timeout * 1000;
  }
  return Date.now() + ms;
}

/** 弹二维码窗：图片 + 状态 + 「我已扫码，检查登录」按钮 + 自动轮询。
 *  onLogin/onCancel 由运行前门禁挂上：确认登录放行流程，关窗则中止流程；
 *  登录模板自己的调用不传回调，行为与以前完全一样。 */
function fgShowXhsQrcodeDialog(obj, onLogin, onCancel) {
  // 二次运行「扫码登录」模板会重新取码；旧会话已被后端 start() 取消，
  // 旧弹窗若留着，用户扫到那张失效码就永远登录不上。先关旧窗再开新窗。
  // 关旧窗会触发它的 onCancel——旧门禁本就该中止，不能把回调留到新窗。
  if (fgQrDlg) fgCloseXhsQrcode();
  fgStopXhsQrPoll();
  if (onLogin) fgQrOnLogin = onLogin;
  if (onCancel) fgQrOnCancel = onCancel;
  fgQrDone = false;
  fgQrDeadline = fgQrcodeDeadline(obj.timeout);
  var d = fgDialog('扫码登录小红书',
    420,
    '<div class="fg-qr" id="fgQrBody">' +
    '  <div class="fg-qr-tip">请用<b>小红书 App</b> 扫描下方二维码。扫码成功后 cookies 自动保存，之后免扫码。</div>' +
    '  <div class="fg-qr-imgbox"><img src="' + esc(obj.img) + '" alt="小红书登录二维码"></div>' +
    '  <div class="fg-qr-status" id="fgQrStatus">等待扫码…</div>' +
    '  <div class="fg-qr-foot">' +
    '    <button type="button" class="btn primary" data-fg-qr-check="1">我已扫码，检查登录</button>' +
    '    <button type="button" class="btn ghost" data-fg-qr-refresh="1">刷新二维码</button>' +
    '    <button type="button" class="btn ghost" data-fg-qr-close="1">关闭</button>' +
    '  </div>' +
    '</div>');
  fgQrDlg = d;
  fgQrPollStart();
}

function fgQrStatus(text) {
  var el = document.getElementById('fgQrStatus');
  if (el) el.textContent = text;
}

/** 轮询登录态：每 3 秒一次，直到登录成功 / 超时 / 关闭。 */
function fgQrPollStart() {
  fgStopXhsQrPoll();
  fgQrPollTimer = setInterval(function () {
    if (fgQrDone) { fgStopXhsQrPoll(); return; }
    if (Date.now() > fgQrDeadline) {
      fgQrStatus('二维码已过期，请点「刷新二维码」');
      fgStopXhsQrPoll();
      return;
    }
    fgQrCheckLogin(false);
  }, 3000);
}

function fgStopXhsQrPoll() {
  if (fgQrPollTimer) { clearInterval(fgQrPollTimer); fgQrPollTimer = null; }
}

/** 查一次登录态。manual=true 时给用户明确反馈。 */
function fgQrCheckLogin(manual) {
  // 小红书工具一律强制真跑（见 fgRunTool 的 fgForceReal），不再因「离线模拟」开关短路——
  // 否则弹窗给出「取消离线模拟后扫码才生效」的误导提示，而此处本就该真调后端确认扫码。
  api('POST', '/api/tools/execute', { name: 'xhs_check_login_status', args: {} }).then(function (d) {
    var data = d && d.data !== undefined ? d.data : d;
    var txt = (data && data.result !== undefined) ? data.result : data;
    var obj = txt;
    if (typeof txt === 'string') { try { obj = JSON.parse(txt); } catch (e) {} }
    var logged = obj && (obj.is_logged_in === true || obj.isLoggedIn === true);
    if (logged) {
      fgQrDone = true;
      fgStopXhsQrPoll();
      fgQrStatus('✓ 登录成功！cookies 已保存，后续无需再扫。');
      toast('小红书登录成功', 'ok');
      // 登录成功后延迟关窗，留一瞬让用户看到成功态。
      // 先摘掉 onCancel：确认登录而关窗，绝不能反过来把流程中止。
      var onLogin = fgQrOnLogin;
      fgQrOnCancel = null;
      fgQrOnLogin = null;
      setTimeout(function () {
        fgCloseXhsQrcode();
        if (typeof onLogin === 'function') onLogin();
      }, 1200);
    } else if (manual) {
      fgQrStatus('还没有检测到扫码，请在手机小红书 App 里确认登录');
    } else {
      fgQrStatus('等待扫码…');
    }
  }).catch(function (e) {
    if (manual) fgQrStatus('检查失败：' + (e && e.message ? e.message : e));
  });
}

/** 刷新二维码：重新取一张，替换 img 并重置轮询窗口。 */
function fgRefreshXhsQrcode() {
  // 同上：小红书工具强制真跑，刷新二维码不再被「离线模拟」开关拦截。
  fgQrStatus('正在刷新二维码…');
  api('POST', '/api/tools/execute', { name: 'xhs_get_login_qrcode', args: {} }).then(function (d) {
    var data = d && d.data !== undefined ? d.data : d;
    var txt = (data && data.result !== undefined) ? data.result : data;
    var obj = txt;
    if (typeof txt === 'string') { try { obj = JSON.parse(txt); } catch (e) {} }
    if (!obj || !obj.img) { fgQrStatus('刷新失败：未拿到二维码'); return; }
    var img = document.querySelector('#fgQrBody .fg-qr-imgbox img');
    if (img) img.src = obj.img;
    fgQrDone = false;
    fgQrDeadline = fgQrcodeDeadline(obj.timeout);
    fgQrStatus('二维码已刷新，请重新扫码…');
    fgQrPollStart();
  }).catch(function (e) {
    fgQrStatus('刷新失败：' + (e && e.message ? e.message : e));
  });
}

function fgCloseXhsQrcode() {
  fgQrDone = true;
  fgStopXhsQrPoll();
  if (fgQrDlg && fgQrDlg.close) { try { fgQrDlg.close(); } catch (e) {} }
  fgQrDlg = null;
  // 用户主动关窗 / 被新码替换：告诉运行前门禁中止，别带着未登录硬跑后面的节点。
  // 登录成功路径已在上面先把 onCancel 摘掉，不会误伤。
  var onCancel = fgQrOnCancel;
  fgQrOnLogin = null;
  fgQrOnCancel = null;
  if (typeof onCancel === 'function') onCancel();
}

// 弹窗内的三个按钮：事件委托挂在 document，脚本加载时 document 已就绪。
document.addEventListener('click', function (e) {
  var t = e.target && e.target.closest ? e.target : null;
  if (!t) return;
  if (t.closest('[data-fg-qr-check]')) { fgQrCheckLogin(true); return; }
  if (t.closest('[data-fg-qr-refresh]')) { fgRefreshXhsQrcode(); return; }
  if (t.closest('[data-fg-qr-close]')) { fgCloseXhsQrcode(); return; }
});
