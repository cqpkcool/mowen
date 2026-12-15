  // ============================================================ Function Graph · 无限画布视图
  // 用户 2026-11-11 改裁定：画布照 Worker Agent Loop 那张（agentloop.js/02 的 .rf-cv-viewport）
  // 的外观 —— n8n 式 24px 方格铺满整格、无边框、可拖空白平移 / 滚轮缩放，不再是带虚线框的
  // 有界点阵矩形。视图模型与它同款但 CSS 自成一套：viewport 画网格（不缩放），world 层
  // translate+scale，节点 n.x/n.y 一律是**世界坐标**，与当前缩放无关、存档格式不变。
  //
  // ⚠ 所有屏幕坐标必须经 fgScreenToWorldX/Y 换算。漏一处就会出现「缩到 60% 后拖节点乱跑」、
  // 「从资源树拖进来的叶子落在光标左上方」——坐标错位是这类改造最容易留下的暗伤。
  // 这一片同时收了原先散在 17-function-graph.js 里的三个画布交互函数（拖放 / 拖节点 / 拉连线），
  // 让视图相关的坐标口径集中在一处，也把那个分片从 1012 行降回千行围栏以内。

  var FG_CV_GRID = 24, FG_CV_MIN = 0.3, FG_CV_MAX = 2;
  var fgView = { scale: 1, tx: 20, ty: 20, pan: null };
  // 整卡可拖之后，「拖完顺带派发的那一下 click」不能再被当成点开属性窗体。
  // 判据只有一份：位移过阈值就置位，click 委托读一次即清，没派发 click 时由 up 延时兜底清。
  var fgNodeDragMoved = false;

  function fgViewport() { return document.getElementById('fgCanvas'); }
  function fgWorld() { return document.getElementById('fgWorld'); }

  function fgApplyTransform() {
    var v = fgViewport(), w = fgWorld();
    if (!v || !w) return;
    var k = fgView.scale;
    w.style.transform = 'translate(' + fgView.tx + 'px,' + fgView.ty + 'px) scale(' + k + ')';
    // 网格画在 viewport 上（world 缩放时它不动），所以格距与偏移都得按 scale/tx/ty 手算：
    // 少这一对赋值就是「节点动、格线不动」，缩放后网格密度与节点脱节。
    v.style.backgroundPosition = fgView.tx + 'px ' + fgView.ty + 'px';
    v.style.backgroundSize = (FG_CV_GRID * k) + 'px ' + (FG_CV_GRID * k) + 'px';
    var z = document.getElementById('fgZoomVal');
    if (z) z.textContent = '缩放 ' + Math.round(k * 100) + '%';
    fgDrawMini();
  }
  // 节点卡从「一行摘要」改成逐条属性后高度不再固定，包围盒取真实卡片尺寸；
  // 面板还 hidden / 首帧尚未渲染时退回旧常量，不让 fitView 与 minimap 读到 0。
  function fgNodeBox(n) {
    var d = document.querySelector('.fg-node[data-fg-node="' + n.id + '"]');
    return { w: d && d.offsetWidth ? d.offsetWidth : 172, h: d && d.offsetHeight ? d.offsetHeight : 132 };
  }
  function fgScreenToWorldX(cx) {
    var v = fgViewport(); if (!v) return 0;
    var r = v.getBoundingClientRect();
    return (cx - r.left - fgView.tx) / fgView.scale;
  }
  function fgScreenToWorldY(cy) {
    var v = fgViewport(); if (!v) return 0;
    var r = v.getBoundingClientRect();
    return (cy - r.top - fgView.ty) / fgView.scale;
  }
  // 以屏幕上某点为锚缩放：锚点下的那个世界坐标缩放前后必须停在原处。
  function fgZoomAt(cx, cy, factor) {
    var v = fgViewport(); if (!v) return;
    var r = v.getBoundingClientRect(), k = fgView.scale * factor;
    if (k < FG_CV_MIN) k = FG_CV_MIN;
    if (k > FG_CV_MAX) k = FG_CV_MAX;
    var wx = (cx - r.left - fgView.tx) / fgView.scale;
    var wy = (cy - r.top - fgView.ty) / fgView.scale;
    fgView.scale = k;
    fgView.tx = cx - r.left - wx * k;
    fgView.ty = cy - r.top - wy * k;
    fgApplyTransform();
  }
  function fgZoomBy(factor) {
    var v = fgViewport(); if (!v) return;
    var r = v.getBoundingClientRect();
    fgZoomAt(r.left + r.width / 2, r.top + r.height / 2, factor);
  }
  // 重置视图＝把全部节点框进视口居中（只缩不放，与 agentloop 的 fitView 同口径：
  // 节点少而画布大时替用户放大到 1.6 倍，中文会发虚，百分比读数还会跟着说谎）。
  function fgFitView() {
    var v = fgViewport(); if (!v) return;
    var r = v.getBoundingClientRect();
    if (r.width < 10 || r.height < 10) return;  // 面板还 hidden 时别算脏值
    var ns = fgState.graph.nodes || [];
    if (!ns.length) { fgView.scale = 1; fgView.tx = 20; fgView.ty = 20; fgApplyTransform(); return; }
    var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
    ns.forEach(function (n) {
      var sz = fgNodeBox(n);
      minX = Math.min(minX, n.x); minY = Math.min(minY, n.y);
      maxX = Math.max(maxX, n.x + sz.w); maxY = Math.max(maxY, n.y + sz.h);
    });
    var w = Math.max(1, maxX - minX), h = Math.max(1, maxY - minY), pad = 48;
    var s = Math.min((r.width - pad * 2) / w, (r.height - pad * 2) / h);
    if (!isFinite(s) || s <= 0) s = 1;
    s = Math.max(FG_CV_MIN, Math.min(1, s));
    fgView.scale = s;
    fgView.tx = (r.width - w * s) / 2 - minX * s;
    fgView.ty = (r.height - h * s) / 2 - minY * s;
    fgApplyTransform();
  }
  function fgResetView() { fgView.scale = 1; fgView.tx = 20; fgView.ty = 20; fgApplyTransform(); }

  /* ---------- 右下小地图：节点色块 + 当前视野框（都写世界坐标，缩放平移不必重算比例） ---------- */
  function fgMiniColor(kind) {
    return kind === 'input' ? '#85b7d0' : kind === 'output' ? '#d08a85' :
      kind === 'llm' ? '#d6bd83' : kind === 'cond' ? '#9bd5c9' :
      kind === 'tool' ? '#9bc9a7' : '#c4a0c9';
  }
  function fgDrawMini() {
    var svg = document.getElementById('fgMiniSvg'), v = fgViewport();
    if (!svg || !v) return;
    while (svg.firstChild) svg.removeChild(svg.firstChild);
    var r = v.getBoundingClientRect();
    if (r.width < 10 || r.height < 10) return;
    var k = fgView.scale;
    var vx = -fgView.tx / k, vy = -fgView.ty / k, vw = r.width / k, vh = r.height / k;
    var minX = vx, minY = vy, maxX = vx + vw, maxY = vy + vh;
    var ns = fgState.graph.nodes || [];
    ns.forEach(function (n) {
      var sz = fgNodeBox(n);
      minX = Math.min(minX, n.x); minY = Math.min(minY, n.y);
      maxX = Math.max(maxX, n.x + sz.w); maxY = Math.max(maxY, n.y + sz.h);
    });
    var pad = 40, w = maxX - minX + pad * 2, h = maxY - minY + pad * 2;
    minX -= pad; minY -= pad;
    svg.setAttribute('viewBox', minX + ' ' + minY + ' ' + w + ' ' + h);
    ns.forEach(function (n) {
      var sz = fgNodeBox(n);
      var box = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
      box.setAttribute('x', n.x); box.setAttribute('y', n.y);
      box.setAttribute('width', sz.w); box.setAttribute('height', sz.h);
      box.setAttribute('rx', 8); box.setAttribute('fill', fgMiniColor(n.kind));
      box.setAttribute('opacity', '.85');
      svg.appendChild(box);
    });
    var frame = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
    frame.setAttribute('x', vx); frame.setAttribute('y', vy);
    frame.setAttribute('width', vw); frame.setAttribute('height', vh);
    frame.setAttribute('fill', 'none'); frame.setAttribute('stroke', '#9bd5c9');
    frame.setAttribute('stroke-width', Math.max(4, w / 120));
    svg.appendChild(frame);
  }

  /* ---------- 交互接线（从 17-function-graph.js 搬来，坐标一律换成世界坐标） ---------- */
  function fgBindDrag() {
    var leaves = document.getElementById('fgTree');
    if (!leaves) return;
    leaves.addEventListener('dragstart', function (e) {
      var t = e.target && e.target.closest ? e.target.closest('[data-fg-add]') : null;
      if (!t || !e.dataTransfer) return;
      e.dataTransfer.setData('text/plain', t.getAttribute('data-fg-add') + '|' + t.getAttribute('data-fg-ref'));
      e.dataTransfer.effectAllowed = 'copy';
      t.classList.add('fg-dragging');
    });
    leaves.addEventListener('dragend', function (e) {
      var t = e.target && e.target.closest ? e.target.closest('[data-fg-add]') : null;
      if (t) t.classList.remove('fg-dragging');
    });
    var canvas = fgViewport();
    canvas.addEventListener('dragover', function (e) {
      e.preventDefault(); if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
      canvas.classList.add('fg-drop-on');
    });
    canvas.addEventListener('dragleave', function (e) {
      if (!canvas.contains(e.relatedTarget)) canvas.classList.remove('fg-drop-on');
    });
    canvas.addEventListener('drop', function (e) {
      e.preventDefault(); canvas.classList.remove('fg-drop-on');
      var data = e.dataTransfer ? e.dataTransfer.getData('text/plain') : '';
      if (!data || data.indexOf('|') < 0) return;
      var i = data.indexOf('|');
      // 落点是光标在**世界坐标系**里的位置，否则缩放后叶子会偏到光标左上方。
      // ⚠ 无限画布没有第一象限限制：world 允许平移到负坐标，落点也必须是带符号的原值。
      // 旧代码在这里套 Math.max(0, ...)，把视口上半/左半丢进来的叶子全钉到 x=0/y=0。
      fgAddNode(data.slice(0, i), data.slice(i + 1),
        fgScreenToWorldX(e.clientX) - 20, fgScreenToWorldY(e.clientY) - 14);
      toast('已加入画布', 'ok');
    });
  }
  function fgBindNodeInteract() {
    var host = document.getElementById('fgNodes');
    host.addEventListener('pointerdown', function (e) {
      var port = e.target && e.target.closest ? e.target.closest('.fg-port-out') : null;
      var node = e.target && e.target.closest ? e.target.closest('[data-fg-node]') : null;
      if (port && port.getAttribute('data-fg-port') === 'out') { fgStartConnect(e, port); return; }
      // 整张卡都是拖拽热区（旧版只认 .fg-nhead，按在正文区往上拖＝纹丝不动）；
      // 端口（拉连线）与标题条那枚 ×（删节点）除外，其余位置按下即准备拖节点。
      var skip = e.target && e.target.closest ? e.target.closest('.fg-port, [data-fg-del]') : null;
      if (node && !skip) {
        var n = fgNode(node.getAttribute('data-fg-node'));
        if (!n) return;
        e.preventDefault();
        var sx = e.clientX, sy = e.clientY, ox = n.x, oy = n.y;
        function mv(ev) {
          if (Math.abs(ev.clientX - sx) > 3 || Math.abs(ev.clientY - sy) > 3) fgNodeDragMoved = true;
          // 屏幕位移要除以 scale 才是世界位移，否则缩小时节点跟不上手。
          // ⚠ 不套 Math.max(0, ...)：无限画布的节点坐标允许为负，旧钳制让节点一贴到
          // x=0/y=0 就再也拖不上/拖不左（模板载入后常见 y=0，直接表现成「往上拖不动」）。
          n.x = ox + (ev.clientX - sx) / fgView.scale;
          n.y = oy + (ev.clientY - sy) / fgView.scale;
          node.style.left = n.x + 'px'; node.style.top = n.y + 'px'; fgEdgeHtml();
        }
        function up() {
          document.removeEventListener('pointermove', mv); document.removeEventListener('pointerup', up);
          fgSave();
          if (fgNodeDragMoved) setTimeout(function () { fgNodeDragMoved = false; }, 150);
        }
        document.addEventListener('pointermove', mv); document.addEventListener('pointerup', up);
      }
    });
  }
  function fgStartConnect(e, port) {
    e.preventDefault(); e.stopPropagation();
    var svg = document.getElementById('fgEdges');
    var from = port.getAttribute('data-fg-id'), a = fgNode(from);
    if (!a || !svg) return;
    var p1 = fgPortPos(a, 'out');
    var temp = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    // 临时预览线改用 .fg-edge-temp（橙虚线），与工作流 .rf-cv-tmpedge 同款观感；
    // 落定的实线边仍是 .fg-edge-line（薄荷色 + 流向箭头），两者分工明确。
    temp.setAttribute('class', 'fg-edge-temp'); svg.appendChild(temp);
    function clearHot() {
      // 端口住在 #fgNodes（world 层），不是 SVG 的后代；从 svg 里查永远查不到，高亮会残留。
      var ps = document.querySelectorAll('#fgNodes .fg-port');
      for (var i = 0; i < ps.length; i++) ps[i].classList.remove('fg-hot', 'fg-hot-ok', 'fg-hot-err');
      temp.classList.remove('fg-ok', 'fg-err');
    }
    function mv(ev) {
      var x2 = fgScreenToWorldX(ev.clientX), y2 = fgScreenToWorldY(ev.clientY), mx = (p1.x + x2) / 2;
      temp.setAttribute('d', 'M' + p1.x + ',' + p1.y + ' C' + mx + ',' + p1.y + ' ' + mx + ',' + y2 + ' ' + x2 + ',' + y2);
      // 端口命中高亮（对齐工作流 rf-hot / rf-hot-ok / rf-hot-err，2026-11-11）：
      // 悬停任意端口＝橙；拖到合法入端口＝绿、非法（自连/重复/非入端口）＝红。
      clearHot();
      var inPort = ev.target && ev.target.closest ? ev.target.closest('.fg-port-in') : null;
      if (inPort) {
        var to = inPort.getAttribute('data-fg-id');
        var ok = to && to !== from && !fgState.graph.edges.some(function (x) { return x.from === from && x.to === to; });
        inPort.classList.add(ok ? 'fg-hot-ok' : 'fg-hot-err');
        temp.classList.add(ok ? 'fg-ok' : 'fg-err');
      } else {
        var anyPort = ev.target && ev.target.closest ? ev.target.closest('.fg-port') : null;
        if (anyPort) anyPort.classList.add('fg-hot');
      }
    }
    function up(ev) {
      document.removeEventListener('pointermove', mv); document.removeEventListener('pointerup', up);
      clearHot();
      if (temp.parentNode) temp.parentNode.removeChild(temp);
      var tgt = ev.target && ev.target.closest ? ev.target.closest('.fg-port-in') : null;
      if (!tgt) return;
      var to = tgt.getAttribute('data-fg-id');
      if (!to || to === from) return;
      var dup = fgState.graph.edges.some(function (x) { return x.from === from && x.to === to; });
      if (!dup) {
        var edge = { from: from, to: to }, br = fgBranchForNewEdge(from);
        if (br) edge.branch = br;
        fgState.graph.edges.push(edge); fgSave(); fgRenderCanvas();
      }
    }
    document.addEventListener('pointermove', mv); document.addEventListener('pointerup', up);
  }

  /* ---------- 平移 / 缩放 / 控件绑定 ---------- */
  function fgBindCanvasView() {
    var v = fgViewport();
    if (!v) return;
    fgBindDrag();
    fgBindNodeInteract();
    // 拖空白平移：节点、端口、连线命中层、右下工具条、左下缩放条、空提示都不算「空白」。
    v.addEventListener('pointerdown', function (e) {
      if (e.button !== 0 || fgView.pan) return;
      var t = e.target;
      if (t && t.closest && t.closest('.fg-node, .fg-port, .fg-edge-hit, .fg-edge-del, .fg-edge-label, .btn, .fg-cv-zoombar, .fg-canvas-tools, .fg-cv-mini, .fg-empty')) return;
      fgView.pan = { sx: e.clientX, sy: e.clientY, tx: fgView.tx, ty: fgView.ty };
      v.classList.add('fg-panning');
      e.preventDefault();
      function mv(ev) {
        if (!fgView.pan) return;
        fgView.tx = fgView.pan.tx + ev.clientX - fgView.pan.sx;
        fgView.ty = fgView.pan.ty + ev.clientY - fgView.pan.sy;
        fgApplyTransform();
      }
      function up() {
        document.removeEventListener('pointermove', mv);
        document.removeEventListener('pointerup', up);
        fgView.pan = null;
        v.classList.remove('fg-panning');
      }
      document.addEventListener('pointermove', mv);
      document.addEventListener('pointerup', up);
    });
    // 滚轮缩放必须以光标为锚；passive:false 才能 preventDefault，否则页面会跟着滚。
    v.addEventListener('wheel', function (e) {
      e.preventDefault();
      fgZoomAt(e.clientX, e.clientY, e.deltaY < 0 ? 1.1 : 1 / 1.1);
    }, { passive: false });
    var out = document.getElementById('fgZoomOut');
    if (out) out.addEventListener('click', function () { fgZoomBy(1 / 1.2); });
    var inn = document.getElementById('fgZoomIn');
    if (inn) inn.addEventListener('click', function () { fgZoomBy(1.2); });
    var fit = document.getElementById('fgZoomFit');
    if (fit) fit.addEventListener('click', fgFitView);
    fgApplyTransform();
  }
