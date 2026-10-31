// 「加载默认画布」模板选择窗：卡片只留标题，详细说明改成悬浮时出现在那张卡片正下方的浮层，选定后走页面内确认框再重置。
// 2026-10-23 从 02 外提（那片顶到 999 行，撞 repo_size_fence_test.go 那道 1,000 行闸）。
// 分片按文件名升序拼进同一个 IIFE、函数声明整体提升，所以 03 的工具栏分发直接调这里的
// alLoadDefaultCanvas，时机与拆前完全一样；画布闭包里的 cv / autoLayout 只经 _alCtx 取。

  // ---------- 悬浮浮层 ----------
  // 形状（2026-10-23 第四次裁定，推翻第三次那版「铺满弹窗内宽」）：浮层贴在**那张卡片的正下方**，
  // 宽度与左沿都跟鼠标底下那枚一致——hint 就该是那张卡片自己往下展开的样子。
  // 两条硬要求缺一不可，都在 style.css/06 的 .rf-looptype-tip 上：
  //   position:fixed —— 占位的说明条一显形就把整排卡片从指针底下挪走 → mouseleave 收起 → 再显形，
  //                      实测悬浮抖到根本读不完（上一版就死在这条上）。
  //   pointer-events:none —— 浮层吃了指针，它自己就成了 hover 目标，卡片立刻 mouseleave 把它收掉。
  // 挂在遮罩（overlay）上而不是 document.body：摘掉遮罩时浮层跟着消失，不必给
  // 「点卡片 / Esc / 点遮罩」三条出口各补一次顺手收起，也不会留下一张孤儿浮层。
  function alMakeHoverTip(overlay) {
    var el = document.createElement('div');
    el.className = 'rf-looptype-tip';
    overlay.appendChild(el);
    function hide() { el.style.display = 'none'; }
    function show(card, text) {
      if (!text) { hide(); return; }
      el.textContent = text;
      el.style.display = 'block';
      var r = card.getBoundingClientRect();
      // 宽度＝那张卡片的宽度、左沿＝那张卡片的左沿（2026-10-23 第四次裁定；上一版铺满弹窗内宽已否）：
      // 横向不出列，同一排那枚邻居（拿来比较的那一张）就绝不会被盖住。
      el.style.width = Math.round(r.width) + 'px';
      el.style.left = Math.round(r.left) + 'px';
      // 只在卡片下沿往下展开，**不翻到上方**：翻上去会把上面那几排整列盖掉，而那几排正是刚比过的。
      var top = Math.round(r.bottom + 6);
      el.style.top = top + 'px';
      // 高度夹到「卡片下沿→视口下缘」这段空处（最后一排只剩 ~80px）：超出就裁，不越窗。
      // 压住下面几排是「贴在元素下方的 hint」自带的，靠 style.css/06 的半透明淡底 + 模糊让它们透出来。
      el.style.maxHeight = Math.max(48, window.innerHeight - 8 - top) + 'px';
    }
    hide();
    return { show: show, hide: hide };
  }

  // ---------- 模板选择窗 ----------
  // 十二套模板的正文常驻会把选择窗撑成一整页滚动，而正文只在「要不要选它」那一刻才需要读，
  // 故改成悬浮时才出现（2026-10-23 用户裁定，推翻 style.css/06 那条「备注必须常驻可见」旧钉）。
  function alLoadDefaultCanvas() {
    api('GET', alBase() + '/templates').then(function (types) {
      var list = types || [];
      var items = list.map(function (t) {
        return '<div class="rf-looptype-card" data-type="' + esc(t.type) + '">'
          + '<div class="rf-looptype-title">' + esc(t.label) + '</div>'
          + '</div>';
      }).join('');
      if (!items) { toast('没有可用的默认模板', 'warn'); return; }
      var m = alMakeModal('加载默认画布', '<div class="rf-looptype-grid">' + items + '</div>', '');
      var tip = alMakeHoverTip(m.overlay);
      // 正文按 type 存在这张表里，不塞进 data-* ——模板说明是整段中文，进 HTML 属性要多一层
      // 转义与还原，而 esc() 漏一处就是 XSS 面。
      var descOf = {};
      list.forEach(function (t) { descOf[t.type] = t.description || ''; });
      m.body.querySelectorAll('.rf-looptype-card').forEach(function (card) {
        var type = card.getAttribute('data-type');
        card.addEventListener('mouseenter', function () { tip.show(card, descOf[type]); });
        card.addEventListener('mouseleave', function () { tip.hide(); });
        card.addEventListener('click', function () {
          tip.hide();
          m.close();
          alResetToType(type);
        });
      });
      // 列表一滚，浮层就指错卡片（它的位置是按卡片当时的屏幕矩形算的，而它自己不在滚动容器里），
      // 所以滚动即收起；指针若还停在某张卡片上，下一次 mousemove 会重新把它浮出来。
      m.body.addEventListener('scroll', function () { tip.hide(); }, true);
    }).catch(function (e) { toast((e && e.message) || '加载模板列表失败', 'err'); });
  }

  // 选定模板 → 页面内确认框 → 清空当前图并 seeds 对应默认流程。
  function alResetToType(type) {
    confirmDialog('确定加载「' + type + '」默认画布？当前节点与连线将清空。').then(function (ok) {
      if (!ok) return;
      api('POST', alBase() + '/reset', { type: type }).then(function (g) {
        var C = _alCtx;
        if (!C) return;
        C.cv.g = g; _alLoop = g;
        // 重置后必须再做一次自动布局：reset 接口返回的节点可能仍带 (0,0)，
        // 自动布局按拓扑分层铺开，然后 fitView 居中显示。
        C.autoLayout();
        toast('已加载「' + type + '」默认画布', 'ok');
      }).catch(function (e) { toast((e && e.message) || '加载默认画布失败', 'err'); });
    });
  }
