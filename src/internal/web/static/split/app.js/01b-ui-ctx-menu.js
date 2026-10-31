  // ============================================================ 共用右键菜单
  //
  // 一处形状，两处注册条目（2026-10-24 用户裁定「功能按钮都转移到右键菜单」）：
  // 简历模板库那棵目录树（agentloop.js/04a）与 dock 的「文件」面板（app.js/07-stream-frames）。
  // 为什么不许各写一份：这套东西的承重部分不是长相，是「什么时候收起」这四条腿
  // （点别处 / Esc / 窗口失焦 / 点条目本身）。少一条就是菜单挂在屏幕上盖住半个界面，
  // 而两份实现会先在这一条上漂开——抄第二份的那一刻起，两边修的就不再是同一个 bug。
  //
  // 挂 document.body + position:fixed 是硬要求，不是风格：宿主那一栏（模板列表 .rtp-list、
  // 文件列表 .file-list）都带 overflow-y:auto，菜单若在宿主里面就被它的下沿裁掉；
  // 而 fixed 相对视口定位，才能盖在节点弹窗之上。

  /** 菜单元素本体（惰性建，全站只一枚）。 */
  var _ctxEl = null;
  /** 当前这次打开对应的分发回调：点条目时拿它跑，收起即清空——留着会让下一次点击跑到上一个目标的闭包上。 */
  var _ctxRun = null;

  /** 收起菜单。Hide 只切 hidden 属性，不销毁元素：下一次打开要复用同一枚监听器（销毁重建会把那四条收起腿重新挂一遍）。 */
  function mowenCtxClose() {
    if (_ctxEl) _ctxEl.hidden = true;
    _ctxRun = null;
  }

  /** 建出那枚常驻菜单并挂好收起逻辑；已存在则原样返回。 */
  function mowenCtxEnsure() {
    if (_ctxEl) return _ctxEl;
    _ctxEl = document.createElement('div');
    _ctxEl.className = 'ui-ctx';
    _ctxEl.hidden = true;
    document.body.appendChild(_ctxEl);
    _ctxEl.addEventListener('click', function (e) {
      var b = e.target.closest ? e.target.closest('[data-ctx-act]') : null;
      if (!b) return;
      var act = b.getAttribute('data-ctx-act');
      var run = _ctxRun;
      mowenCtxClose();
      if (run) run(act);
    });
    // capture 阶段抢在宿主自己的 click 委托之前收：菜单项的点击被上面那条先吃掉，
    // contains 那一判就是「点在菜单里不收起」。
    document.addEventListener('click', function (e) {
      if (!_ctxEl || _ctxEl.hidden) return;
      if (_ctxEl.contains(e.target)) return;
      mowenCtxClose();
    }, true);
    // Esc 这一腿必须抢在宿主之前，且只有菜单真在屏上时才认领这一下：
    // 节点弹窗/画布弹窗自己也监听 document 的 keydown（agentloop.js/03 那一条按最上层收起），
    // 两条都在冒泡阶段听 ⇒ 实测一次 Escape 把菜单和宿主弹窗**一起**关了（填了一半的表单被一键清空）。
    // capture + stopPropagation 是把它从宿主那一层手里拿回来的唯一办法（知识库上传面板同一条路）。
    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape') return;
      if (!_ctxEl || _ctxEl.hidden) return;
      mowenCtxClose();
      e.stopPropagation();
      if (e.preventDefault) e.preventDefault();
    }, true);
    window.addEventListener('blur', mowenCtxClose);
    return _ctxEl;
  }

  /**
   * 在视口坐标 (x,y) 呼出右键菜单。
   * 契约：items 是 [{act, label, del}]（del 只改那一条的颜色，红字表示不可恢复）；
   * 中间可夹 {sep:true} 画一条分组线（2026-10-25 加：文件行那五条里「在此新建…」是另一拨事）。
   * ⚠ 分组线必须是 div 而不是 button：e2e 与调用方按 .ui-ctx-item 数条目，
   *   把它也算成一条会把「菜单里有几条动作」的量错一格。
   * onRun(act) 由调用方自己分发——目标（哪一行/哪个目录）留在调用方的闭包里，这一层不认识业务。
   * items 为空则什么都不显（宁可右键没菜单，也不显一枚空白方块）。
   * 位置贴光标，超出视口就夹：横向右翻、纵向上翻，右下角永远留 8px 气口。
   */
  function mowenCtxOpen(x, y, items, onRun) {
    if (!items || !items.length) return;
    var el = mowenCtxEnsure();
    _ctxRun = onRun;
    el.innerHTML = items.map(function (it) {
      if (!it || it.sep) return '<div class="ui-ctx-sep"></div>';
      return '<button type="button" class="ui-ctx-item' + (it.del ? ' ui-ctx-del' : '') +
        '" data-ctx-act="' + esc(it.act) + '">' + esc(it.label) + '</button>';
    }).join('');
    el.hidden = false;
    var r = el.getBoundingClientRect();
    var px = x, py = y;
    if (px + r.width > window.innerWidth - 8) px = Math.max(8, window.innerWidth - r.width - 8);
    if (py + r.height > window.innerHeight - 8) py = Math.max(8, y - r.height);
    el.style.left = px + 'px';
    el.style.top = py + 'px';
  }
