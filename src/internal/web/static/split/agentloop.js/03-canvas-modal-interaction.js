    // ---- 交互 ----
    function onDown(e) {
      if (e.button !== 0) return;
      // 每次按下重新起算：click 在 mouseup 之后才派发，靠这个标记把「拖完松手」和「单击」分开。
      cv.dragMoved = false;
      var t = e.target;
      // 小地图浮在视口之上：落在它身上的按下不能冒泡成「平移／清空选中」，地图一按画布就跑。
      // （节点面板以前也走这条豁免——它当时是盖在画布上的抽屉；现在它在侧栏里、压根不在
      //  viewport 内，按下事件到不了这里，不需要再排除。）
      if (t.closest && t.closest('.rf-cv-mini')) return;
      var portOut = t.closest ? t.closest('.rf-cport.rf-out') : null;
      var node = t.closest ? t.closest('.rf-cnode') : null;
      if (!isRunning() && portOut) { startEdge(portOut.getAttribute('data-nid'), e); return; }
      // ＋ 号挂在卡片里（closest('.rf-cnode') 同样命中），所以必须排在卡片分支之前。
      var plus = t.closest ? t.closest('.rf-cplus') : null;
      if (plus && !isRunning()) { alOpenPalette(plus.getAttribute('data-nid')); return; }
      if (node) {
        if (isRunning()) { selectNode(node.getAttribute('data-nid'), e.ctrlKey || e.metaKey); return; }
        startNodeDrag(node.getAttribute('data-nid'), e); return;
      }
      // 连线命中层：点选连线（Ctrl 多选）；非编辑态下再按 Delete / 「删除选中」删除。
      // 悬停浮出的 ✕ 排在它之前：那枚透明圆也压在命中线上，先判它才删得掉。
      var edgeX = t.closest ? t.closest('.rf-cv-edge-x-hit') : null;
      if (edgeX && !isRunning()) { delEdgeLocal(edgeX.getAttribute('data-eid')); return; }
      var edgeHit = t.closest ? t.closest('.rf-cv-edge-hit') : null;
      if (edgeHit) {
        selectEdge(edgeHit.getAttribute('data-eid'), e.ctrlKey || e.metaKey);
        return;
      }
      if (cv.mode === 'select') { startMarquee(e); }
      else { if (!e.ctrlKey && !e.metaKey) { cv.selNodes = {}; cv.selEdges = {}; updateSelVisual(); } startPan(e); }
    }
    function startNodeDrag(nid, e) {
      var additive = e.ctrlKey || e.metaKey;
      if (!cv.selNodes[nid]) { if (!additive) { cv.selNodes = {}; cv.selEdges = {}; } cv.selNodes[nid] = true; }
      updateSelVisual();
      var swx = screenToWorldX(e.clientX), swy = screenToWorldY(e.clientY);
      var base = {};
      // 卡片元素在按下时查一次就存进 base：onMove 若每帧都 querySelector，30 步拖动就是
      // 30 次查找，等于把「拖拽期不做压线检测」省下的开销吃回去一半。
      Object.keys(cv.selNodes).forEach(function (id) {
        var n = findNodeIn(id); if (!n) return;
        var b = { x: n.posX, y: n.posY, el: world.querySelector('.rf-cnode[data-nid="' + id + '"]') };
        // 这张卡的「压没压线」结论随拖动立即作废：先摘掉描边，松手时按最终位置统一重算。
        if (b.el) {
          b.el.classList.remove('rf-onedge');
          b.el.removeAttribute('data-onedge');
          b.el.removeAttribute('title');
        }
        base[id] = b;
      });
      cv.drag = { swx: swx, swy: swy, base: base, moved: false };
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
      e.preventDefault();
    }
    function startPan(e) {
      cv.pan = { sx: e.clientX, sy: e.clientY, tx: cv.tx, ty: cv.ty };
      viewport.classList.add('rf-panning');
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
    }
    function startEdge(nid, e) {
      var n = findNodeIn(nid); if (!n) return;
      var p = nodeOut(n);
      cv.edge = { from: nid, x1: p.x, y1: p.y, x2: p.x, y2: p.y, target: null };
      viewport.classList.add('rf-edging');
      var tp = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      tp.setAttribute('class', 'rf-cv-tmpedge'); tp.setAttribute('data-cv', 'tmpedge');
      svg.appendChild(tp); cv.edge.el = tp;
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
      e.preventDefault();
    }
    function startMarquee(e) {
      var r = viewport.getBoundingClientRect();
      cv.marquee = { x0: e.clientX - r.left, y0: e.clientY - r.top, x1: e.clientX - r.left, y1: e.clientY - r.top };
      marqueeEl.style.display = 'block';
      marqueeEl.style.left = cv.marquee.x0 + 'px'; marqueeEl.style.top = cv.marquee.y0 + 'px';
      marqueeEl.style.width = '0px'; marqueeEl.style.height = '0px';
      if (!e.ctrlKey && !e.metaKey) { cv.selNodes = {}; cv.selEdges = {}; updateSelVisual(); }
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
    }
    function onMove(e) {
      if (cv.drag) {
        var wx = screenToWorldX(e.clientX), wy = screenToWorldY(e.clientY);
        var dx = wx - cv.drag.swx, dy = wy - cv.drag.swy;
        if (Math.abs(dx) > 2 || Math.abs(dy) > 2) cv.drag.moved = true;
        Object.keys(cv.drag.base).forEach(function (nid) {
          var b = cv.drag.base[nid]; var n = findNodeIn(nid); if (!n) return;
          n.posX = snap(b.x + dx); n.posY = snap(b.y + dy);
          if (b.el) { b.el.style.left = n.posX + 'px'; b.el.style.top = n.posY + 'px'; }
        });
        renderEdges();
      } else if (cv.pan) {
        cv.tx = cv.pan.tx + (e.clientX - cv.pan.sx); cv.ty = cv.pan.ty + (e.clientY - cv.pan.sy); applyTransform();
      } else if (cv.edge) {
        cv.edge.x2 = screenToWorldX(e.clientX); cv.edge.y2 = screenToWorldY(e.clientY);
        // 拖出过一段距离才算「要接下一步」，原地按下松手不算（否则点一下端口就切到节点面板）。
        if (Math.abs(cv.edge.x2 - cv.edge.x1) + Math.abs(cv.edge.y2 - cv.edge.y1) > 8) cv.edge.moved = true;
        cv.edge.el.setAttribute('d', edgePath(cv.edge.x1, cv.edge.y1, cv.edge.x2, cv.edge.y2));
        var el = document.elementFromPoint(e.clientX, e.clientY);
        var pin = el && el.closest ? el.closest('.rf-cport.rf-in') : null;
        var anyPort = el && el.closest ? el.closest('.rf-cport') : null;

        // 清除上一次状态
        world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot', 'rf-hot-ok', 'rf-hot-err'); });
        cv.edge.el.classList.remove('rf-ok', 'rf-err');
        viewport.classList.remove('rf-edge-ok', 'rf-edge-err');
        cv.edge.target = null; cv.edge.reason = null;
        if (pin) {
          var toId = pin.getAttribute('data-nid');
          var v = validateEdge(cv.edge.from, toId);
          if (v.ok) {
            cv.edge.target = toId;
            pin.classList.add('rf-hot-ok');
            cv.edge.el.classList.add('rf-ok');
            viewport.classList.add('rf-edge-ok');
          } else {
            pin.classList.add('rf-hot-err');
            cv.edge.el.classList.add('rf-err');
            viewport.classList.add('rf-edge-err');
            cv.edge.reason = v.reason;
          }
        } else if (anyPort) {
          // 悬停在非输入端口（如 out→out）——给出明确反馈
          anyPort.classList.add('rf-hot-err');
          cv.edge.el.classList.add('rf-err');
          viewport.classList.add('rf-edge-err');
          cv.edge.reason = '请连接到目标节点的输入端口（左侧圆点）';
        }
      } else if (cv.marquee) {
        var r = viewport.getBoundingClientRect();
        cv.marquee.x1 = e.clientX - r.left; cv.marquee.y1 = e.clientY - r.top;
        var x = Math.min(cv.marquee.x0, cv.marquee.x1), y = Math.min(cv.marquee.y0, cv.marquee.y1);
        marqueeEl.style.left = x + 'px'; marqueeEl.style.top = y + 'px';
        marqueeEl.style.width = Math.abs(cv.marquee.x1 - cv.marquee.x0) + 'px';
        marqueeEl.style.height = Math.abs(cv.marquee.y1 - cv.marquee.y0) + 'px';
      }
    }
    function onUp() {
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      viewport.classList.remove('rf-panning', 'rf-edging');
      world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot'); });
      if (cv.drag) {
        if (cv.drag.moved) {
          // 拖拽期间跳过的压线检测在此补做**一次**全量（几何就是最后一次 renderEdges 算的），
          // 然后才刷侧栏 —— 顺序反了会把旧结论显示出来。
          markEdgeOverlaps(_cvGeo);
          persistPositions(Object.keys(cv.drag.base));
          // 侧栏「选中」区那行压线提示要跟着松手后的最终位置刷新
          //（拖拽过程中只重画连线，不重建侧栏，避免每帧 innerHTML 抖动）。
          updateSide();
        }
        // cv.drag 马上要清空，而 click 在此之后才派发：把「这一击到底挪过没有」留给 click 分派判断。
        cv.dragMoved = cv.drag.moved;
        cv.drag = null;
      } else       if (cv.edge) {
        var tgt = cv.edge.target;
        if (cv.edge.el && cv.edge.el.parentNode) cv.edge.el.parentNode.removeChild(cv.edge.el);
        viewport.classList.remove('rf-edge-ok', 'rf-edge-err');
        world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot', 'rf-hot-ok', 'rf-hot-err'); });
        if (tgt) {
          createEdgeLocal(cv.edge.from, tgt);
        } else if (cv.edge.reason) {
          toast(cv.edge.reason, 'warn');
        } else if (cv.edge.moved) {
          // 松手在空白处（既没落到输入端口、也没被规则拒绝）＝「这一步之后要接什么」→ 开节点面板。
          alOpenPalette(cv.edge.from);
        }
        cv.edge = null;
      } else if (cv.marquee) {
        finalizeMarquee(); marqueeEl.style.display = 'none'; cv.marquee = null;
      } else if (cv.pan) { cv.pan = null; }
    }
    function finalizeMarquee() {
      var x0 = Math.min(cv.marquee.x0, cv.marquee.x1), y0 = Math.min(cv.marquee.y0, cv.marquee.y1);
      var x1 = Math.max(cv.marquee.x0, cv.marquee.x1), y1 = Math.max(cv.marquee.y0, cv.marquee.y1);
      (cv.g.nodes || []).forEach(function (n) {
        var cx = n.posX + RF_CV_W / 2, cy = n.posY + RF_CV_H / 2;
        if (cx >= x0 && cx <= x1 && cy >= y0 && cy <= y1) cv.selNodes[n.id] = true;
      });
      updateSelVisual();
    }

    // ---- DOM 事件绑定 ----
    viewport.addEventListener('mousedown', onDown);
    // 单击节点左侧图标 = 打开本节点弹窗的「配置」Tab（压缩段就在这里，8 类调模型的节点共用同一入口）。
    // 卡片本体仍是「双击开弹窗」，图标是「单击开弹窗」：两者不冲突，图标的双击会在第一次按下时
    // 已经把弹窗叠到光标上，第二次点击落到弹窗里，不会再开一层。
    viewport.addEventListener('click', function (e) {
      if (isRunning()) return;
      if (cv.dragMoved) return;
      var icon = e.target.closest ? e.target.closest('.rf-cicon-cfg') : null;
      if (!icon) return;
      var node = icon.closest('.rf-cnode');
      if (!node) return;
      var n = findNodeIn(node.getAttribute('data-nid'));
      if (!n) return;
      e.preventDefault();
      alOpenNodeModal(n, null, { tab: 'config' });
    });
    // 双击节点：直接弹出属性编辑（等价侧栏「编辑」按钮）。
    viewport.addEventListener('dblclick', function (e) {
      if (isRunning()) return;
      var node = e.target.closest ? e.target.closest('.rf-cnode') : null;
      if (!node) return;
      var n = findNodeIn(node.getAttribute('data-nid'));
      if (!n) return;
      e.preventDefault();
      alOpenNodeModal(n);
    });
    // Delete / Backspace：删除选中节点与连线（输入控件内不劫持；弹窗关闭后自动解绑）。
    function onKeydown(e) {
      if (!document.body.contains(m.overlay)) { document.removeEventListener('keydown', onKeydown); return; }
      if (isRunning()) return;
      var t = e.target;
      var inField = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
      // Delete / Backspace：删除选中（输入框内不劫持）。
      if (e.key === 'Delete' || e.key === 'Backspace') {
        if (inField) return;
        if (!Object.keys(cv.selNodes).length && !Object.keys(cv.selEdges).length) return;
        e.preventDefault();
        deleteSelected();
        return;
      }
      // 快捷键：Ctrl/⌘ + Z/Y(重做)/C/V/A；无修饰键 F=适应视图。
      if (e.ctrlKey || e.metaKey) {
        var k = (e.key || '').toLowerCase();
        if (k === 'z') { if (inField) return; e.preventDefault(); if (e.shiftKey) redo(); else undo(); return; }
        if (k === 'y') { if (inField) return; e.preventDefault(); redo(); return; }
        if (k === 'c' || k === 'x') { if (inField) return; if (Object.keys(cv.selNodes).length) { e.preventDefault(); copySelection(); } return; }
        if (k === 'v') { if (inField) return; e.preventDefault(); pasteSelection(); return; }
        if (k === 'a') { if (inField) return; e.preventDefault(); selectAll(); return; }
        return;
      }
      if (e.key === 'f' || e.key === 'F') { if (inField) return; e.preventDefault(); fitView(); }
    }
    document.addEventListener('keydown', onKeydown);
    viewport.addEventListener('wheel', function (e) { e.preventDefault(); zoomBy(e.deltaY < 0 ? 1.1 : 1 / 1.1, e.clientX, e.clientY); }, { passive: false });
    // 工具组 2026-10-19 四轮起住在 .modal-head 里（原 .rf-cv-toolbar 那一行已删），仍走事件委托：
    // 整组一颗监听，按下去的按钮用 data-cv 自证身份，与侧栏那三条同范式。
    // 侧栏开关也在这组里（参考样式：贴在关闭钮左边），所以 side-toggle 分支归这里管。
    m.overlay.querySelector('.rf-cv-tools').addEventListener('click', function (e) {
      var t = e.target.closest('[data-cv]'); if (!t) return;
      var act = t.getAttribute('data-cv');
      if (act === 'zoom-in') zoomBy(1.2);
      else if (act === 'zoom-out') zoomBy(1 / 1.2);
      else       if (act === 'reset') { fitView(); }
      else if (act === 'auto-layout') { autoLayout(); toast('已自动布局', 'ok'); }
      else if (act === 'validate') { validateLoop(); }
      else if (act === 'stop') { alStopRun(); }
      else if (act === 'mode-pan') { cv.mode = 'pan'; updateModeBtns(); }
      else if (act === 'mode-select') { cv.mode = 'select'; updateModeBtns(); }
      else if (act === 'side-toggle') { m.overlay.classList.toggle('side-hidden'); }
      else if (act === 'del') deleteSelected();
      else if (act === 'undo') undo();
      else if (act === 'redo') redo();
      else if (act === 'load-default') alLoadDefaultCanvas();
      else if (act === 'add-node') { alOpenPalette(null); }
      else if (act === 'run') { alOpenRunModal(); }
    });
    // 侧栏两枚 Tab：「节点」= 添加节点面板，「信息」= 画布统计/选中/校验结果。
    // 面板条目是搜索后重画的，所以事件走委托而不是逐个绑定。拖动仍保留（drop 建节点这条
    // 路径与 e2e 的 dragNewNode 都靠它），点击＝在当前上下文里落点并打开新建弹窗。
    side.addEventListener('click', function (e) {
      var tab = e.target.closest ? e.target.closest('[data-cv="side-tab"]') : null;
      if (tab) { setSideTab(tab.getAttribute('data-stab')); return; }
      var it = e.target.closest ? e.target.closest('.rf-cpal-item') : null;
      if (it) { alAddFromPalette(it.getAttribute('data-nodetype')); return; }
      var t = e.target.closest('[data-cv]'); if (!t) return;
      var act = t.getAttribute('data-cv');
      if (act === 'edit-node') alOpenNodeModal(findNodeIn(t.getAttribute('data-nid')));
      else if (act === 'kb-upload') alKbUploadOpen(findNodeIn(t.getAttribute('data-nid')));
      else if (act === 'del-edge') delEdgeLocal(t.getAttribute('data-eid'));
    });
    palList.addEventListener('dragstart', function (e) {
      var it = e.target.closest ? e.target.closest('.rf-cpal-item') : null;
      if (!it || !e.dataTransfer) return;
      e.dataTransfer.setData('text/plain', it.getAttribute('data-nodetype'));
      e.dataTransfer.effectAllowed = 'copy';
    });
    palQ.addEventListener('input', function () { renderPalList(palQ.value); });
    palQ.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') {
        var first = palList.querySelector('.rf-cpal-item');
        if (first) alAddFromPalette(first.getAttribute('data-nodetype'));
        return;
      }
      // 没有浮层可关了：Esc 先清筛选词，词本来就空才挪回「信息」那一栏。
      if (e.key === 'Escape') {
        e.stopPropagation();
        if (palQ.value) { palQ.value = ''; renderPalList(''); return; }
        alClosePalette();
      }
    });
    viewport.addEventListener('dragover', function (e) { if (isRunning()) return; e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; viewport.classList.add('rf-dropping'); });
    viewport.addEventListener('dragleave', function () { viewport.classList.remove('rf-dropping'); });
    viewport.addEventListener('drop', function (e) {
      viewport.classList.remove('rf-dropping');
      if (isRunning()) return;
      e.preventDefault();
      var type = e.dataTransfer.getData('text/plain');
      if (!type || AL_PALETTE.indexOf(type) < 0) return;
      var wx = screenToWorldX(e.clientX), wy = screenToWorldY(e.clientY);
      var posX = snap(wx - RF_CV_W / 2), posY = snap(wy - RF_CV_H / 2);
      // 落点即选定：与点击那条出口同样收掉面板（切回「信息」），否则建完节点侧栏还占着一栏名单。
      alClosePalette();
      alOpenNodeModal({ type: type }, { posX: posX, posY: posY });
    });
    // 面板默认就停在「节点」这一栏，所以名单必须在开窗时铺一次——
    // 以前是打开抽屉才现画，现在没有「打开」这个动作了。
    // 接口清单同刻取：拖线拦截、「接口」页签、调色板灰态三处都读它，
    // 等用户第一次按下去才拉就会先画出一张「全都可连」的假名单。
    alLoadNodeInterfaces();
    renderPalList('');
    renderAll();
    fitView();
    _alCanvasReload = reloadCanvas;
    // 暴露闭包上下文给顶层 alRunLoop/alPollRun（异步运行实时高亮用）。
    _alCtx = {
      cv: cv, world: world, side: side, m: m,
      renderAll: renderAll, fitView: fitView, updateSelVisual: updateSelVisual,
      // autoLayout 也一并桥出去：02e 那片「加载默认画布」重置完要复用同一次拓扑铺开 + 居中，
      // 不在那边再抄一份布局算法（前后端共用 relayout 接口，见 02 的 autoLayout 注释）。
      autoLayout: autoLayout,
      reloadCanvas: reloadCanvas, findNodeIn: findNodeIn,
      highlightRunNodes: highlightRunNodes, clearRunHighlight: clearRunHighlight,
      highlightRunEdges: highlightRunEdges, clearRunEdgeHighlight: clearRunEdgeHighlight,
      updateRunStatus: updateRunStatus, alStopRun: alStopRun, validateLoop: validateLoop
    };
  }

  // ---------- 节点表单（Tab + 结构化配置项）----------
