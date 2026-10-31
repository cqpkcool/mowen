  function alRenderCanvasModal() {
    var loop = _alLoop;
    var m = alMakeModal('Worker Agent Loop 画布' + (loop.workerName ? '：' + loop.workerName : ''), '', '');
    m.overlay.classList.add('rf-canvas-modal');

    var footEl = m.overlay.querySelector('.modal-foot');
    if (footEl && footEl.parentNode) footEl.parentNode.removeChild(footEl);

    var cv = {
      g: loop, scale: 1, tx: 20, ty: 20, mode: 'pan',
      selNodes: {}, selEdges: {}, drag: null, pan: null, edge: null, marquee: null
    };
    // 本轮压线判定结果：节点 id → 被压住的连线名（侧栏「选中」区读它，渲染处也读它）。
    var _cvOnEdge = {};
    // 最近一次 renderEdges 算出的连线几何（采样点 + 两端节点）。拖拽期间不判压线，
    // 松手时拿这份几何补算一次，省掉「每次 mousemove × 每个节点」的 DOM 查找。
    var _cvGeo = [];

    // 侧栏「节点」Tab 的条目（2026-10-05 二次裁定：节点面板从浮层抽屉搬进常驻侧栏，做成
    // 「节点 / 信息」两枚 Tab；抽屉那层整块退役）。
    // 分组就按 AL_NODE_CAT 现算，不另立一张分组表——两张表迟早分叉，色卡、分组、小地图
    // 必须读同一个来源。仍可拖动建节点（drop 走原来那条 alOpenNodeModal 路径）。
    function sidePalItem(type, parentType) {
      // 有上游上下文时（端口上的 ＋ / 把连线拖到空白处松手），这一枚会不会被兼容判据拒掉，
      // 在点下去之前就该说出来——查的是服务端下发的矩阵，不是这里重算的规则。
      var v = parentType ? alIfaceVerdict(parentType, type) : { ok: true, reason: '' };
      var off = !v.ok;
      var tip = off ? v.reason + '（拖到画布空白处仍可单独建节点，只是不接在这一枚之后）'
        : alNodeLabel(type) + '（拖动到画布、或点击建节点）';
      return '<div class="rf-cpal-item rf-' + type + (off ? ' rf-cpal-off' : '') + '" draggable="true" data-nodetype="' + type + '"'
        + ' style="--nc:var(--c-' + alNodeCat(type) + ')"'
        + ' title="' + esc(tip) + '">'
        + '<span class="rf-cpal-ic">' + alNodeIcon(type) + '</span>'
        + '<span class="rf-cpal-txt"><b>' + esc(alNodeLabel(type)) + '</b><small>' + esc(alNodeBrief(type)) + '</small></span>'
        + '</div>';
    }
    function sidePalCat(cat) {
      return '<div class="rf-cpal-cat">' + esc(AL_NODE_CATS[cat] || cat) + '</div>';
    }
    // 六分类分组后的 [cat, types] 清单（只列有成员的分类，空组不占一格）。
    function sidePalGroups() {
      var out = [];
      Object.keys(AL_NODE_CATS).forEach(function (c) {
        var items = AL_PALETTE.filter(function (t) { return alNodeCat(t) === c; });
        if (items.length) out.push([c, items]);
      });
      return out;
    }

    // 规划节点 mode 的中文说明（与后端 nodes/plan.go planWorkConfig.Mode 取值一致）。
    function alPlanModeLabel(mode) {
      var m = (mode || '').trim();
      if (m === 'generate') return '仅生成清单';
      if (m === 'queue') return '只取下一步(0调用)';
      if (m === 'replan') return '每轮重规划';
      return '自动(先规划后取步)';
    }

    // 压缩模式的中文说明，读在节点图标的悬停标题上（AL_COMPACT_TYPES 那 8 类都有）。
    // 与后端 nodes/compress_config.go compressModeKey 取值一致。
    function alCompactModeLabel(mode) {
      var m = (mode || '').trim();
      if (m === 'force') return '强制压一次';
      if (m === 'detect') return '只检测不动手';
      if (m === 'off') return '未接线';
      return '自动（超阈值才压）';
    }

    // 意图分流节点的候选标签（= branch_cond_json.rules 里 type=="intent" 的 is 值，去重）。
    // 与后端 nodes/intent.go → intentLabels 同口径：分类域即路由域。
    function alIntentLabels(n) {
      var bc = alSafeObj(n && n.branchCond);
      var rules = Array.isArray(bc.rules) ? bc.rules : [];
      var out = [], seen = {};
      rules.forEach(function (r) {
        if (r.type !== 'intent') return;
        var lbl = (r.is || '').trim();
        if (!lbl || seen[lbl]) return;
        seen[lbl] = 1; out.push(lbl);
      });
      return out;
    }

    // 计算分支/意图分流节点出边上的标签文案（把分支规则/默认走向直接显示在连线上）。
    function alBranchEdgeLabel(edge, fromNode, toNode) {
      if (fromNode.type !== 'branch' && fromNode.type !== 'intent') return '';
      var bc = alSafeObj(fromNode.branchCond);
      var rules = Array.isArray(bc.rules) ? bc.rules : [];
      var matched = [];
      rules.forEach(function (r) {
        if (r.to === edge.toNode) matched.push(alRuleShortLabel(r));
      });
      if (bc.default === edge.toNode) matched.push('默认');
      if (matched.length) return matched.join(' / ');
      // 没有任何规则匹配时，退而显示目标节点名称。
      var fallback = alNodeLabel(toNode.type) || '';
      if (toNode.taskDesc) fallback += '·' + toNode.taskDesc;
      return fallback;
    }

    var sideToggleIco = '<svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">'
      + '<rect x="1.5" y="2.5" width="13" height="11" rx="1.5" fill="none" stroke="currentColor" stroke-width="1.4"/>'
      + '<line x1="10" y1="2.5" x2="10" y2="13.5" stroke="currentColor" stroke-width="1.4"/></svg>';
    // 工具组（2026-10-19 四轮裁定：按钮改 IDEA 默认款后整组搬进 .modal-head，原 .rf-cv-toolbar 那一行删除；
    // 标题栏按用户给的参考样式布局——标题钉左，控件组整体靠右（margin-left:auto），
    // 侧栏开关图标 + 关闭 × 贴在控件组右端，与参考截图同一范式）。
    // 按钮一律 IDEA 默认款（.btn 本体实底描边，不挂 ghost）；侧栏开关是图标钮，保持幽灵款不抢戏。
    var toolsHTML = '<div class="rf-cv-tools">'
      + '<button class="btn tiny" data-cv="zoom-out" title="缩小">−</button>'
      + '<span class="rf-cv-zoom" data-cv="zoomlabel">100%</span>'
      + '<button class="btn tiny" data-cv="zoom-in" title="放大">＋</button>'
      + '<button class="btn tiny" data-cv="reset">重置视图</button>'
      + '<button class="btn tiny" data-cv="auto-layout" title="自动布局（拓扑分层）">自动布局</button>'
      + '<button class="btn tiny" data-lockhide data-cv="add-node" title="添加节点（右侧栏「节点」页，可搜索）">添加节点</button>'
      + '<button class="btn tiny" data-cv="validate" title="校验画布结构是否可运行">校验</button>'
      // 操作按钮：按用户要求放到「重置视图」后面；运行在最后。
      // 运行中要隐藏的那几个用 data-lockhide 标记，由 applyRunLock 切换（不能在此处求值一次）。
      + '<button class="btn tiny danger" data-lockhide data-cv="del">删除选中</button>'
      + '<button class="btn tiny" data-lockhide data-cv="undo" title="撤销（Ctrl+Z）">撤销</button>'
      + '<button class="btn tiny" data-lockhide data-cv="redo" title="重做（Ctrl+Y）">重做</button>'
      + '<button class="btn tiny" data-lockhide data-cv="load-default" title="加载默认画布模板">加载默认画布</button>'
      // 「简历模板」那颗按钮 2026-10-21 随「工具栏上的简历模板就不要了」删掉：入口搬进节点弹窗的「模板」栏（04a）。
      + '<button class="btn tiny ' + (cv.g.mode === 'closed' ? '' : 'primary') + '" data-cv="run">运行</button>'
      // 运行态指示（异步运行期间显示 + 停止按钮）。
      + '<span class="rf-run-status" data-cv="run-status" style="display:none">'
      + '<span class="rf-spin"></span><span data-cv="run-status-text">运行中…</span>'
      + '<button class="btn tiny danger" data-cv="stop" title="停止当前运行">停止</button></span>'
      + '<span class="rf-sep"></span>'
      + '<button class="btn tiny ' + (cv.mode === 'pan' ? 'primary' : '') + '" data-cv="mode-pan">平移</button>'
      + '<button class="btn tiny ' + (cv.mode === 'select' ? 'primary' : '') + '" data-cv="mode-select">框选</button>'
      + '<button class="btn tiny ghost rf-side-toggle" data-cv="side-toggle" title="显示/隐藏右侧栏（节点面板 / 画布信息）" aria-label="显示/隐藏右侧栏">' + sideToggleIco + '</button>'
      + '</div>';
    m.overlay.querySelector('.modal-head .x').insertAdjacentHTML('beforebegin', toolsHTML);
    m.body.innerHTML = ''
      + '<div class="rf-cv-readonly" data-cv="readonly">⚠ 运行中：只读，结构不可编辑（可平移 / 缩放 / 查看）</div>'
      + '<div class="rf-cv-body" data-cv="pane-canvas">'
      + '  <div class="rf-cv-viewport" data-cv="viewport">'
      + '    <div class="rf-cv-world" data-cv="world">'
      + '      <svg class="rf-cv-edges-hit" data-cv="edges-hit" width="8000" height="8000"></svg>'
      + '      <svg class="rf-cv-edges" data-cv="edges" width="8000" height="8000"></svg>'
      + '    </div>'
      + '    <div class="rf-cv-marquee" data-cv="marquee" style="display:none"></div>'
      + '    <div class="rf-cv-grid" data-cv="grid">缩放 100%</div>'
      + '    <div class="rf-cv-mini" data-cv="mini" title="小地图：整张画布的缩位与当前视野"><svg class="rf-cv-mini-svg"></svg></div>'
      + '  </div>'
      // 侧栏=常驻右栏（2026-10-05 二次裁定：不再用盖在画布上的浮层抽屉）。两枚 Tab：
      // 「节点」放添加节点面板（搜索 + 六分类列表，可拖可点），「信息」放画布统计/选中/校验结果。
      + '  <div class="rf-cv-side" data-cv="side">'
      + '    <div class="rf-side-tabs">'
      + '      <button class="rf-side-tab rf-on" data-cv="side-tab" data-stab="pal">节点</button>'
      + '      <button class="rf-side-tab" data-cv="side-tab" data-stab="info">信息</button>'
      + '    </div>'
      + '    <div class="rf-side-pane rf-cpal-pane rf-on" data-cv="side-pane" data-stab="pal">'
      + '      <div class="rf-cpal-ctx" data-cv="pal-title">添加节点</div>'
      + '      <input type="text" class="input rf-cpal-q" data-cv="pal-q" placeholder="搜索节点…（回车加首个）" />'
      + '      <div class="rf-cpal-list" data-cv="pal-list"></div>'
      + '    </div>'
      + '    <div class="rf-side-pane" data-cv="side-pane" data-stab="info"></div>'
      + '  </div>'
      + '</div>';

    var viewport = m.body.querySelector('[data-cv="viewport"]');
    var world = m.body.querySelector('[data-cv="world"]');
    var svgHit = m.body.querySelector('[data-cv="edges-hit"]');
    var svg = m.body.querySelector('[data-cv="edges"]');
    var marqueeEl = m.body.querySelector('[data-cv="marquee"]');
    var side = m.body.querySelector('[data-cv="side"]');
    var infoEl = side.querySelector('[data-cv="side-pane"][data-stab="info"]');
    var palList = side.querySelector('[data-cv="pal-list"]');
    var palQ = side.querySelector('[data-cv="pal-q"]');
    var palTitle = side.querySelector('[data-cv="pal-title"]');
    var miniSvg = m.body.querySelector('.rf-cv-mini-svg');
    // 「加在谁后面」的上下文：由端口上的 ＋ 或拖出连线松手在空白处写入，普通添加工具栏置空。
    var _cvPalParent = null;
    // 当前停在哪枚 Tab。默认「节点」——面板的主要用途是加节点，选中节点时会自动切到「信息」。
    var _cvSideTab = 'pal';

    // 切 Tab：两枚按钮与两块面板各按 data-stab 对上，只有一枚 rf-on、一块 rf-on。
    // 隐藏那块用 display:none（见 style.css 的 .rf-side-pane），所以「读得到」的东西不许留在隐藏侧——
    // 校验结果与选中态都归「信息」，而选中一定会把 Tab 切过去。
    function setSideTab(name) {
      _cvSideTab = name;
      side.querySelectorAll('[data-cv="side-tab"],[data-cv="side-pane"]').forEach(function (el) {
        el.classList.toggle('rf-on', el.getAttribute('data-stab') === name);
      });
    }

    // 运行态必须实时读，不能在渲染时求值一次：run 由聊天在后台起停，弹窗可能开着不动，
    // 快照会让「只读锁」永远停在开窗那一刻（停完仍锁 / 跑着却能改结构）。
    function isRunning() { return !!(cv.g && cv.g.status === 'running'); }
    function applyRunLock() {
      var r = isRunning();
      // lockhide 那几个住在 .modal-head 的工具组里（2026-10-19 四轮起），不在 m.body，必须从 overlay 找。
      m.overlay.querySelectorAll('[data-lockhide]').forEach(function (el) { el.style.display = r ? 'none' : ''; });
      var ro = m.body.querySelector('[data-cv="readonly"]');
      if (ro) ro.style.display = r ? '' : 'none';
      // 运行中只读：加不了节点，所以「节点」Tab 整块置灰（不隐藏——隐藏会让人以为面板坏了），
      // 并且把停在那一栏的人挪回「信息」，让运行态真正看得见的东西（选中、进度）在眼前。
      side.classList.toggle('rf-side-locked', r);
      if (r && _cvSideTab === 'pal') setSideTab('info');
    }
    applyRunLock();

    function findNodeIn(nid) { var ns = cv.g.nodes || []; for (var i = 0; i < ns.length; i++) if (ns[i].id === nid) return ns[i]; return null; }
    function nodeNameIn(nid) { var n = findNodeIn(nid); if (!n) return nid; return alNodeLabel(n.type) + (n.taskDesc ? '·' + n.taskDesc : ''); }
    function nodeOut(n) { return { x: n.posX + RF_CV_W, y: n.posY + RF_CV_PORT_Y }; }
    function nodeIn(n) { return { x: n.posX, y: n.posY + RF_CV_PORT_Y }; }
    function edgeCtrl(x1, y1, x2, y2, bow) {
      var dx = Math.max(40, Math.abs(x2 - x1) / 2);
      bow = bow || 0;
      var nx = 0, ny = 0;
      if (bow) {
        // 法向错开：同一对节点的双向边用同值 bow 即分居直线两侧成透镜形
        //（反向边的方向向量取反，非法向取反，故同值反而异侧；异值会落回同侧重叠）。
        var bl = Math.sqrt((x2 - x1) * (x2 - x1) + (y2 - y1) * (y2 - y1)) || 1;
        nx = -(y2 - y1) / bl * bow; ny = (x2 - x1) / bl * bow;
      }
      return { c1x: x1 + dx + nx, c1y: y1 + ny, c2x: x2 - dx + nx, c2y: y2 + ny };
    }
    function edgePath(x1, y1, x2, y2, bow) {
      var c = edgeCtrl(x1, y1, x2, y2, bow);
      return 'M' + x1 + ',' + y1 + ' C' + c.c1x + ',' + c.c1y + ' ' + c.c2x + ',' + c.c2y + ' ' + x2 + ',' + y2;
    }
    // 沿同一条三次贝塞尔等距采样。与绘制共用 edgeCtrl —— 否则「判压线」用的是另一套线形，
    // 曲率大的边上会出现告警与实际穿模不一致。
    function edgeSamples(x1, y1, x2, y2, bow, n) {
      var c = edgeCtrl(x1, y1, x2, y2, bow), pts = [];
      for (var i = 0; i <= n; i++) {
        var t = i / n, u = 1 - t;
        var w0 = u * u * u, w1 = 3 * u * u * t, w2 = 3 * u * t * t, w3 = t * t * t;
        pts.push(w0 * x1 + w1 * c.c1x + w2 * c.c2x + w3 * x2,
                 w0 * y1 + w1 * c.c1y + w2 * c.c2y + w3 * y2);
      }
      return pts;
    }
    // 卡片压在「与它无关」的连线上时，那条线正好从卡片的左/右端口之间穿过去
    //（连线画在节点上方：.rf-cv-edges z-index 5 > .rf-cnode z-index 3），于是看起来像这个节点
    // 被串进了那条流程 —— 不是遮挡问题，是**连线关系被读错**。描边点出来，侧栏再点名是哪条边。
    function markEdgeOverlaps(geo) {
      var hits = {};
      (cv.g.nodes || []).forEach(function (n) {
        var x0 = n.posX + RF_CV_ONEDGE_INSET, y0 = n.posY + RF_CV_ONEDGE_INSET;
        var x1 = n.posX + RF_CV_W - RF_CV_ONEDGE_INSET, y1 = n.posY + RF_CV_H - RF_CV_ONEDGE_INSET;
        var names = [];
        for (var i = 0; i < geo.length; i++) {
          var g = geo[i];
          if (g.from === n.id || g.to === n.id) continue; // 边自己的两端永远不算压线
          for (var k = 0; k < g.pts.length; k += 2) {
            if (g.pts[k] > x0 && g.pts[k] < x1 && g.pts[k + 1] > y0 && g.pts[k + 1] < y1) {
              names.push(g.label); break;
            }
          }
        }
        var el = world.querySelector('.rf-cnode[data-nid="' + n.id + '"]');
        if (el) {
          if (names.length) {
            el.classList.add('rf-onedge');
            el.setAttribute('data-onedge', names.join(' / '));
            el.setAttribute('title', '此节点压在连线「' + names.join(' / ') + '」上：线在节点之上，不代表相连');
          } else {
            el.classList.remove('rf-onedge');
            el.removeAttribute('data-onedge');
            el.removeAttribute('title');
          }
        }
        if (names.length) hits[n.id] = names;
      });
      _cvOnEdge = hits;
      return hits;
    }
    function snap(v) { return Math.round(v / RF_CV_GRID) * RF_CV_GRID; }

    function applyTransform() {
      world.style.transform = 'translate(' + cv.tx + 'px,' + cv.ty + 'px) scale(' + cv.scale + ')';
      // 网格线背景画在 viewport 上（它不随 world 缩放），所以格距与偏移都要手动按 scale 换算：
      // 少这一对赋值，缩放后「节点动、点不动」，网格密度就和节点脱节。
      viewport.style.backgroundPosition = cv.tx + 'px ' + cv.ty + 'px';
      viewport.style.backgroundSize = (RF_CV_DOT * cv.scale) + 'px ' + (RF_CV_DOT * cv.scale) + 'px';
      var pct = Math.round(cv.scale * 100);
      // zoomlabel 住在 .modal-head 的工具组里（2026-10-19 四轮起），不在 m.body。
      var z = m.overlay.querySelector('[data-cv="zoomlabel"]'); if (z) z.textContent = pct + '%';
      var grid = m.body.querySelector('[data-cv="grid"]'); if (grid) grid.textContent = '缩放 ' + pct + '%';
      drawMini();
    }
    function screenToWorldX(cx) { var r = viewport.getBoundingClientRect(); return (cx - r.left - cv.tx) / cv.scale; }
    function screenToWorldY(cy) { var r = viewport.getBoundingClientRect(); return (cy - r.top - cv.ty) / cv.scale; }

    function svgNode(tag, attrs) {
      var e = document.createElementNS('http://www.w3.org/2000/svg', tag);
      Object.keys(attrs).forEach(function (k) { e.setAttribute(k, attrs[k]); });
      return e;
    }
    // 小地图：整张画布的缩位（每个节点一枚分类色块）＋ 当前视野框。两者都写世界坐标，
    // 靠 viewBox 等比落进 170×110 的格子里，所以缩放/平移怎么变都不必在这里重算比例。
    function drawMini() {
      if (!miniSvg) return;
      while (miniSvg.firstChild) miniSvg.removeChild(miniSvg.firstChild);
      var ns = cv.g.nodes || [];
      if (!ns.length) { miniSvg.removeAttribute('viewBox'); return; }
      var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
      ns.forEach(function (n) {
        minX = Math.min(minX, n.posX); minY = Math.min(minY, n.posY);
        maxX = Math.max(maxX, n.posX + RF_CV_W); maxY = Math.max(maxY, n.posY + RF_CV_H);
      });
      var x0 = minX - 40, y0 = minY - 40;
      var w = Math.max(1, maxX + 40 - x0), h = Math.max(1, maxY + 40 - y0);
      miniSvg.setAttribute('viewBox', x0 + ' ' + y0 + ' ' + w + ' ' + h);
      miniSvg.setAttribute('preserveAspectRatio', 'xMidYMid meet');
      ns.forEach(function (n) {
        miniSvg.appendChild(svgNode('rect', {
          x: n.posX, y: n.posY, width: RF_CV_W, height: RF_CV_H, rx: 14,
          fill: 'var(--c-' + alNodeCat(n.type) + ')', opacity: '0.8'
        }));
      });
      var r = viewport.getBoundingClientRect();
      var vw = r.width / cv.scale, vh = r.height / cv.scale;
      if (vw > 0 && vh > 0) {
        miniSvg.appendChild(svgNode('rect', {
          x: -cv.tx / cv.scale, y: -cv.ty / cv.scale, width: vw, height: vh,
          fill: 'none', stroke: 'var(--accent)', 'stroke-width': Math.max(w, h) / 90
        }));
      }
    }

    // ---- 「节点」Tab：搜索 + 六分类分组 ----
    function renderPalList(filter) {
      var q = (filter || '').trim().toLowerCase();
      // 当前有没有「上游那一位」：没有就整份名单照旧全可点；有就按矩阵逐枚判。
      var pn = _cvPalParent ? findNodeIn(_cvPalParent) : null;
      var parentType = pn ? pn.type : '';
      var out = [];
      sidePalGroups().forEach(function (grp) {
        var items = grp[1].filter(function (t) {
          if (!q) return true;
          return (alNodeLabel(t) + ' ' + alNodeBrief(t) + ' ' + t).toLowerCase().indexOf(q) >= 0;
        });
        if (!items.length) return;
        out.push(sidePalCat(grp[0]));
        items.forEach(function (t) { out.push(sidePalItem(t, parentType)); });
      });
      palList.innerHTML = out.length ? out.join('') : '<div class="rf-cpal-empty">没有匹配的节点</div>';
    }
    // 打开「节点」Tab。parentNid 非空＝「加在这一节点之后」（端口上的 ＋、或把连线拖到空白处松手）。
    function alOpenPalette(parentNid) {
      _cvPalParent = parentNid || null;
      var p = parentNid ? findNodeIn(parentNid) : null;
      if (palTitle) {
        palTitle.textContent = p ? '接在「' + alNodeLabel(p.type) + '」之后' : '添加节点';
        palTitle.classList.toggle('rf-ctx', !!p);
      }
      // 侧栏被标题栏那枚开关收起来时，光切 Tab 是看不见的——点 ＋ 必须把栏子一起放出来。
      m.overlay.classList.remove('side-hidden');
      renderPalList(palQ ? palQ.value : '');
      setSideTab('pal');
      // 接口清单还没到货时那一份名单是「全可点」的假象：补画一次，让不兼容的条目显出灰态。
      if (p && !_alIfaceDoc) {
        alLoadNodeInterfaces().then(function (doc) {
          if (doc && _cvPalParent === parentNid) renderPalList(palQ ? palQ.value : '');
        });
      }
      if (palQ) setTimeout(function () { palQ.focus(); }, 60);
    }
    function alClosePalette() {
      _cvPalParent = null;
      if (palTitle) { palTitle.textContent = '添加节点'; palTitle.classList.remove('rf-ctx'); }
      if (palQ) { palQ.value = ''; }
      renderPalList('');
      setSideTab('info');
    }
    // 选定一个类型：落点沿用后端自动布局的列间距（有上游就排在它右邻一列），
    // 然后走与「拖动建节点」同一个新建弹窗——不另开一条落库路径。
    function alAddFromPalette(type) {
      var p = _cvPalParent ? findNodeIn(_cvPalParent) : null;
      // 这一条出口同样会产出一根连线，所以判据在这里再拦一次：面板上的灰态只是提示，
      // 清单还没到货时（查表放行）由后端 createEdge 用同一段 dao 兜底。拒绝时不关面板，
      // 用户要的就是「换一枚再点」。
      if (p) {
        var v = alIfaceVerdict(p.type, type);
        if (!v.ok) { toast(v.reason, 'warn'); return; }
      }
      var r = viewport.getBoundingClientRect();
      var posX, posY;
      if (p) { posX = snap(p.posX + RF_CV_W + RF_CV_HGAP); posY = snap(p.posY); }
      else { posX = snap(screenToWorldX(r.left + r.width / 2) - RF_CV_W / 2); posY = snap(screenToWorldY(r.top + r.height / 2) - RF_CV_H / 2); }
      alClosePalette();
      if (p) {
        alOpenNodeModal({ type: type }, { posX: posX, posY: posY }, {
          onCreated: function (nid) { createEdgeLocal(p.id, nid); }
        });
        return;
      }
      alOpenNodeModal({ type: type }, { posX: posX, posY: posY });
    }

    // 命中层与可见层是两棵独立 DOM 树（可见连线画在节点**上方**、命中线在节点下方），
    // CSS 的 :hover 只会落在命中层那一份 group 上，跨树选不到可见层的那一份 ⇒ 提亮与 ✕ 显形
    // 必须由 JS 把同一个 rf-hover 类同时盖到两层（同 data-eid）。
    function setEdgeHover(eid, on) {
      world.querySelectorAll('.rf-cv-edge-group[data-eid="' + eid + '"]').forEach(function (g) {
        if (g.classList) g.classList.toggle('rf-hover', !!on);
      });
    }
    function renderEdges() {
      // 双 SVG 分层：hit SVG（z-index:1）在节点下方，负责连线命中；
      // visible SVG（z-index:5）在节点上方，负责可见连线/箭头/标签。
      while (svgHit.firstChild) svgHit.removeChild(svgHit.firstChild);
      while (svg.firstChild) svg.removeChild(svg.firstChild);
      var geo = [];
      // 双向边预检：同一对节点同时存在 A→B 与 B→A（如执行工具↔汇总输出回环）时，
      // 两条线用同值 bow 错开成透镜形，避免完全重叠与箭头互撞。
      var pairDirs = {};
      (cv.g.edges || []).forEach(function (e) {
        var k = e.fromNode < e.toNode ? e.fromNode + '' + e.toNode : e.toNode + '' + e.fromNode;
        var d = pairDirs[k] || (pairDirs[k] = {});
        d[e.fromNode + '>' + e.toNode] = true;
      });
      (cv.g.edges || []).forEach(function (e) {
        var a = findNodeIn(e.fromNode), b = findNodeIn(e.toNode);
        if (!a || !b) return;
        var pk = e.fromNode < e.toNode ? e.fromNode + '' + e.toNode : e.toNode + '' + e.fromNode;
        var bow = Object.keys(pairDirs[pk] || {}).length > 1 ? 30 : 0;
        var p1 = nodeOut(a), p2 = nodeIn(b);
        var dx = p2.x - p1.x, dy = p2.y - p1.y;
        var len = Math.sqrt(dx * dx + dy * dy) || 1;
        var ux = dx / len, uy = dy / len;
        // 终点退让：线条停在节点边缘前 18px，留出一段开放空间画显式箭头。
        var ex = p2.x - ux * 18, ey = p2.y - uy * 18;
        var d = edgePath(p1.x, p1.y, ex, ey, bow);
        geo.push({ from: e.fromNode, to: e.toNode, label: nodeNameIn(e.fromNode) + '→' + nodeNameIn(e.toNode),
                   pts: edgeSamples(p1.x, p1.y, ex, ey, bow, RF_CV_EDGE_SAMPLES) });
        var grpCls = 'rf-cv-edge-group' + (cv.selEdges[e.id] ? ' rf-sel' : '');
        if (a.type === 'branch' || a.type === 'intent') grpCls += ' rf-branch';

        // 命中层（在节点下方）
        var groupHit = document.createElementNS('http://www.w3.org/2000/svg', 'g');
        groupHit.setAttribute('class', grpCls);
        groupHit.setAttribute('data-eid', e.id);
        svgHit.appendChild(groupHit);
        var hit = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        hit.setAttribute('d', d);
        hit.setAttribute('class', 'rf-cv-edge-hit');
        hit.setAttribute('data-eid', e.id);
        groupHit.appendChild(hit);

        // 可见层（在节点上方）
        var group = document.createElementNS('http://www.w3.org/2000/svg', 'g');
        group.setAttribute('class', grpCls);
        group.setAttribute('data-eid', e.id);
        svg.appendChild(group);
        var p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        p.setAttribute('d', d);
        p.setAttribute('class', 'rf-cv-edge');
        p.setAttribute('data-eid', e.id);
        group.appendChild(p);
        // 显式三角箭头：尖端抵达目标节点边缘前 2px，基部在线条终点，
        // 长度 16px、宽度 14px；现在可见 SVG 在节点上方，不会被遮挡。
        if (len > 40) {
          var tipX = p2.x - ux * 2, tipY = p2.y - uy * 2;
          var bx = ex, by = ey;
          var px = -uy, py = ux, half = 7;
          var arrow = document.createElementNS('http://www.w3.org/2000/svg', 'polygon');
          arrow.setAttribute('points',
            tipX + ',' + tipY + ' '
            + (bx + px * half) + ',' + (by + py * half) + ' '
            + (bx - px * half) + ',' + (by - py * half));
          arrow.setAttribute('class', 'rf-cv-arrow');
          arrow.setAttribute('data-eid', e.id);
          group.appendChild(arrow);
        }
        // 悬停即在连线中点浮出一枚 ✕：可见层（z-index 5，压在卡片上方）只画不负责点，
        // 真正的命中交给命中层那枚同位置的透明圆——两层同 data-eid，hover 态由 setEdgeHover 同步。
        var midX = (p1.x + ex) / 2, midY = (p1.y + ey) / 2;
        // 分支标签与 ✕ 本来住在同一个中点，芯片画在徽章之后（同一层里后写在上）⇒ 悬停时那枚 ✕
        // 整个被标签盖住。先量出芯片宽度，把徽章沿连线方向退到芯片之外；退让量按 len 夹住，
        // 短边不至于让徽章骑到源卡片上。lbl/lblW 只在这里算一次：避让宽度与画出来的芯片必须同源。
        var lbl = (a.type === 'branch' || a.type === 'intent') ? alBranchEdgeLabel(e, a, b) : '';
        var lblW = lbl ? Math.max(28, lbl.length * 7 + 10) : 0;
        var back = lblW ? Math.min(lblW / 2 + 14, len * 0.28) : 0;
        var xgX = midX - ux * back, xgY = midY - uy * back;
        var xg = document.createElementNS('http://www.w3.org/2000/svg', 'g');
        xg.setAttribute('class', 'rf-cv-edge-x');
        xg.setAttribute('transform', 'translate(' + xgX + ',' + xgY + ')');
        // 底盘必须透明：这枚徽章画在连线之上，实心圆盘会把连线拦腰截断（2026-10-05 裁定）。
        xg.appendChild(svgNode('circle', { r: 10, fill: 'none', stroke: 'var(--cv-err)', 'stroke-width': 1.5 }));
        xg.appendChild(svgNode('path', { d: 'M-3.5,-3.5 L3.5,3.5 M3.5,-3.5 L-3.5,3.5', stroke: 'var(--cv-err)', 'stroke-width': 2, fill: 'none' }));
        group.appendChild(xg);
        groupHit.appendChild(svgNode('circle', { r: 11, cx: xgX, cy: xgY, 'class': 'rf-cv-edge-x-hit', 'data-eid': e.id }));
        groupHit.addEventListener('mouseenter', function () { setEdgeHover(e.id, true); });
        groupHit.addEventListener('mouseleave', function () { setEdgeHover(e.id, false); });
        // 分支/意图分流节点出边标签
        if (lbl) {
            var lg = document.createElementNS('http://www.w3.org/2000/svg', 'g');
            lg.setAttribute('class', 'rf-cv-edge-label');
            lg.setAttribute('transform', 'translate(' + midX + ',' + midY + ')');
            var rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
            rect.setAttribute('class', 'rf-cv-edge-label-bg');
            rect.setAttribute('x', -lblW / 2);
            rect.setAttribute('y', -9);
            rect.setAttribute('width', lblW);
            rect.setAttribute('height', 18);
            rect.setAttribute('rx', 4);
            lg.appendChild(rect);
            var text = document.createElementNS('http://www.w3.org/2000/svg', 'text');
            text.setAttribute('class', 'rf-cv-edge-label-text');
            text.setAttribute('text-anchor', 'middle');
            text.setAttribute('dy', '0.35em');
            text.textContent = lbl;
            lg.appendChild(text);
            group.appendChild(lg);
        }
      });
      // 几何留着，松手时拿它补算一次压线（见 onUp 的 drag 分支）。
      _cvGeo = geo;
      // 拖拽期间只重画连线，不重算压线：markEdgeOverlaps 对**每个节点**都要 querySelector
      // 一次卡片 DOM，放在 mousemove 上就是「节点数 × 拖动次数」次查找（实测 6 节点拖 30 步
      // 花掉 210 次）。用户要看的是停下来之后的结论，松手补算那一次就够。
      if (!cv.drag) markEdgeOverlaps(geo);
    }
    function renderNodes() {
      Array.prototype.slice.call(world.querySelectorAll('.rf-cnode')).forEach(function (el) { el.parentNode.removeChild(el); });
      (cv.g.nodes || []).forEach(function (n) {
        var el = document.createElement('div');
        el.className = 'rf-cnode rf-' + n.type + (cv.selNodes[n.id] ? ' rf-sel' : '');
        el.style.left = n.posX + 'px'; el.style.top = n.posY + 'px';
        el.setAttribute('data-nid', n.id);
        var extra = '';
        if (n.type === 'judge' || n.type === 'validate') {
          extra = '<div class="rf-cjudge">通过分≥' + (n.passScore || 0) + (n.enableReflect ? ' · 带反思' : '') + '</div>';
        } else if (n.type === 'branch') {
          var brs = (alSafeObj(n.branchCond).rules || []).slice(0, 3).map(alRuleShortLabel);
          extra = '<div class="rf-cbranch">' + (brs.length ? '按 ' + esc(brs.join(' / ')) + ' 分流' : '按条件分支（默认首条边）') + '</div>';
        } else if (n.type === 'intent') {
          var ils = alIntentLabels(n);
          extra = '<div class="rf-cbranch rf-cintent">按意图分流' + (ils.length ? '：' + esc(ils.join('/')) : '（未配意图规则，直接透传）') + '</div>';
        } else if (n.type === 'plan') {
          var pc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-cplan">' + esc(alPlanModeLabel(pc.mode)) + ' · 最多 ' + (pc.maxSteps > 0 ? pc.maxSteps : 8) + ' 步</div>';
        } else if (n.type === 'summarize') {
          var sc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-csummarize">' + (sc.mode === 'rolling' ? '滚动摘要' : '单次压缩') +
            ' · ≤' + (sc.maxChars > 0 ? sc.maxChars : 800) + ' 字</div>';
        } else if (n.type === 'compress') {
          // 卡片上把「代价」报出来：调用数 = 段数 + 1，而段数由这两格共同决定，不看配置根本猜不到。
          var cc2 = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-ccompress">每段 ' + (cc2.chunkChars >= 200 ? cc2.chunkChars : 3000) +
            ' 字 · ≤' + (cc2.maxChunks > 0 ? cc2.maxChunks : 8) + ' 段 · 归并 ≤' +
            (cc2.maxChars > 0 ? cc2.maxChars : 1200) + ' 字</div>';
        } else if (n.type === 'knowledge') {
          // 卡片这一行先报「会不会报错」那两格：目录与库名缺任何一个，本节点都以 error 收尾，
          // 而 topK / minScore 只是效果旋钮（留空＝继承全局，报在卡片上反而是假读数）。
          var kc = alSafeObj(n.workConfig);
          var kbHead = (kc.kbRootPath && kc.kbName) ? '库「' + kc.kbName + '」' : '缺目录或库名（会报错）';
          extra = '<div class="rf-cbranch rf-cknowledge">' + esc(kbHead) +
            ' · 查' + (kc.queryFrom === 'last' ? '上游产出' : '任务原话') +
            (kc.topK > 0 ? ' · 取 ' + kc.topK + ' 条' : '') + '</div>';
        } else if (n.type === 'repl') {
          var rc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-crepl">' + esc(rc.kernel === 'python' ? 'Python 内核' : 'Node 内核') +
            ' · 超时 ' + (rc.timeoutMs > 0 ? Math.round(rc.timeoutMs / 1000) : 30) + 's</div>';
        } else if (n.type === 'model-constraint') {
          // 卡片这一行报的是「这一轮会交出什么」：模板（「模板」栏选的那一份）定版式，重问次数定代价（一次=一枚真调用）。
          var mc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-cmconstraint">模板 ' + esc(mc.theme || 'classic') +
            ' · 重问 ' + (mc.maxRepair === undefined || mc.maxRepair === '' ? 1 : mc.maxRepair) + ' 次' +
            (mc.requireSections ? ' · 必出 ' + esc(String(mc.requireSections).split(/[,，、;；\s]+/).filter(Boolean).length) + ' 栏' : '') +
            '</div>';
        } else if (n.type === 'template-render') {
          // 合并后这一行要同时说清三件事：用哪份模板、网页交付件叫什么（{__fileStem__} 是「按模型起好的主干分目录」）、
          // 以及转成哪几种格式——三种格式与它同目录同主干，所以只报这一个名字就够。
          var tr = alSafeObj(n.workConfig);
          var trFmt = String(tr.formats || '').split(/[,，、;；\s]+/).filter(Boolean);
          extra = '<div class="rf-cbranch rf-ctrender">' +
            (tr.templateMode === 'builtin' ? '用模板 ' + esc(tr.theme || 'classic') : '取上游模板') +
            ' → ' + esc(tr.htmlName || 'resume.html') +
            '（' + esc(trFmt.length ? trFmt.join('/') : 'pdf/docx/pptx') + ' 同目录同主干）</div>';
        }
        // n8n 风格卡片：左侧彩色图标徽标 + 右侧标签/说明，去掉原 PowerDesigner 形状 SVG。
        // 图标同时是「配置」入口（单击，见 03 的 click 分派）：卡片左下角那枚压缩芯片删掉后，
        // 入口按 AL_COMPACT_TYPES 那 8 类调模型的节点挂——配置页里只有这 8 类渲染压缩段，
        // 用 AL_CONFIG_TAB_TYPES（含 repl）当判据就是给没压缩段的节点挂假入口。
        var icoCls = 'rf-cicon rf-b-' + esc(n.type);
        var icoTitle = alNodeLabel(n.type);
        if (AL_COMPACT_TYPES.indexOf(n.type) >= 0) {
          icoCls += ' rf-cicon-cfg';
          var cc = alSafeObj(n.workConfig);
          var cOver = AL_COMPACT_FIELDS.filter(function (f) { return cc[f.key] !== undefined && cc[f.key] !== null && cc[f.key] !== ''; }).length;
          icoTitle = '上下文压缩：' + alCompactModeLabel(cc.compressMode) +
            ' · ' + (cOver ? '覆写 ' + cOver + ' 项参数' : '参数全继承全局') + '（单击图标配置本节点）';
        }
        el.innerHTML = '<div class="rf-cbody">'
          + '<div class="' + icoCls + '" title="' + esc(icoTitle) + '">' + alNodeIcon(n.type) + '</div>'
          + '<div class="rf-ctext">'
          + '<div class="rf-ctitle"><span class="rf-badge rf-b-' + esc(n.type) + '">' + alNodeLabel(n.type) + '</span></div>'
          + '<div class="rf-cdesc">' + esc(n.taskDesc || '') + '</div>'
          + extra
          + '</div></div>';
        var pin = document.createElement('div'); pin.className = 'rf-cport rf-in'; pin.setAttribute('data-nid', n.id);
        var pout = document.createElement('div'); pout.className = 'rf-cport rf-out'; pout.setAttribute('data-nid', n.id);
        el.appendChild(pin); el.appendChild(pout);
        // 还没有出边的节点：输出端口右侧挂一枚 ＋（悬停卡片才显形），点开侧栏「接在它后面」。
        var outCnt = 0; (cv.g.edges || []).forEach(function (x) { if (x.fromNode === n.id) outCnt++; });
        if (!isRunning() && !outCnt) {
          var pl = document.createElement('div'); pl.className = 'rf-cplus'; pl.setAttribute('data-nid', n.id);
          pl.setAttribute('title', '添加下一步（本节点还没有出边）'); pl.innerHTML = icoPlus;
          el.appendChild(pl);
        }
        world.appendChild(el);
      });
    }
    // 每次重绘都按当前 status 复位只读锁：所有改 cv.g 的路径（刷新/撤销/存盘回包）都走这里。
    function renderAll() { renderNodes(); renderEdges(); applyTransform(); updateSide(); applyRunLock(); }

    function updateSide() {
      var h = '<h4>画布</h4><div class="rf-meta">模式：' + alModeLabel(cv.g.mode) + ' · 循环上限：' + (cv.g.maxIterations || 0) + '（0=无限）</div>';
      h += '<div class="rf-meta">节点 ' + (cv.g.nodes ? cv.g.nodes.length : 0) + ' · 连线 ' + (cv.g.edges ? cv.g.edges.length : 0) + '</div>';
      // 存量不兼容连线：按裁定只**列出**——不拦运行、不自动删（ValidateForRun 一红会让引擎
      // 删掉整张用户画布重播种，那条后果不该由这份判据来承担）。判据仍是服务端那一张矩阵，
      // 所以这里说的「不兼容」和拖新线时被拒是同一句话。
      var stale = [];
      (cv.g.edges || []).forEach(function (e) {
        var a = findNodeIn(e.fromNode), b = findNodeIn(e.toNode);
        if (!a || !b) return;
        var v = alIfaceVerdict(a.type, b.type);
        if (!v.ok) stale.push({ id: e.id, from: e.fromNode, to: e.toNode, reason: v.reason });
      });
      if (stale.length) {
        h += '<h4 style="margin-top:10px">接口不兼容的连线（' + stale.length + '）</h4>';
        h += '<div class="rf-meta">判据生效前就连好的线，照旧能跑；想改就点它删掉再重连。</div>';
        stale.forEach(function (s) {
          h += '<div class="rf-edge"><span class="rf-badge">' + esc(nodeNameIn(s.from)) + ' → ' + esc(nodeNameIn(s.to)) + '</span>'
            + (isRunning() ? '' : ' <button class="btn tiny danger ghost" data-cv="del-edge" data-eid="' + esc(s.id) + '">删除</button>')
            + '</div><div class="rf-meta rf-onedge-text">' + esc(s.reason) + '</div>';
        });
      }
      var sn = Object.keys(cv.selNodes), se = Object.keys(cv.selEdges);
      h += '<h4 style="margin-top:10px">选中</h4>';
      if (!sn.length && !se.length) h += '<div class="rf-meta">未选中（点节点选中，Ctrl 多选）</div>';
      sn.forEach(function (id) {
        var n = findNodeIn(id); if (!n) return;
        h += '<div class="rf-node" data-nid="' + esc(id) + '">'
          + '<span class="rf-badge rf-b-' + esc(n.type) + '">' + alNodeLabel(n.type) + '</span> '
          + '<span class="rf-ndesc">' + esc(n.taskDesc || '(无任务说明)') + '</span>'
          + (isRunning() ? '' : ' <button class="btn tiny ghost" data-cv="edit-node" data-nid="' + esc(id) + '">编辑</button>')
          // 「管理」只挂在知识域卡片那一行：整块画布上能手动灌文档 / 逐块读回 / 试召回的去处
          // 只有这一颗节点的账本（库按 员工+库名 寻址，目录/地址三格都从它身上取初值），挂到别的卡片上
          // 就是一枚按下去不知该灌进哪儿的按钮。三 Tab 都在这颗节点的行里开：面板只决定「这一次读写哪儿」，
          // 不回写节点配置（那句承诺写在 02b 面板尾注）。
          + (isRunning() || n.type !== 'knowledge' ? '' : ' <button class="btn tiny ghost" data-cv="kb-upload" data-nid="' + esc(id) + '" title="打开知识库管理面板：文档块 / 导入文档 / 检索测试">管理</button>')
          + '</div>';
        // 选中态才点名：卡片描边只说「有问题」，这一行说「压住了哪条线」。
        if (_cvOnEdge[id]) {
          h += '<div class="rf-meta rf-onedge-text">⚠ 压在连线 ' + esc(_cvOnEdge[id].join(' / '))
            + ' 上：线画在节点之上，不代表相连</div>';
        }
      });
      se.forEach(function (id) {
        var e = null; (cv.g.edges || []).forEach(function (x) { if (x.id === id) e = x; });
        if (!e) return;
        h += '<div class="rf-edge"><span class="rf-badge">' + esc(nodeNameIn(e.fromNode)) + ' → ' + esc(nodeNameIn(e.toNode)) + '</span>'
          + (isRunning() ? '' : ' <button class="btn tiny danger ghost" data-cv="del-edge" data-eid="' + esc(id) + '">删除</button>') + '</div>';
      });
      infoEl.innerHTML = h;
      // 校验结果在 updateSide 重建 innerHTML 后重新挂回（持久显示直到下次校验）。
      if (_alLastValidation !== null) renderValidationResult();
    }
    function renderValidationResult() {
      var el = infoEl.querySelector('[data-cv="validate-result"]');
      if (!el) { el = document.createElement('div'); el.setAttribute('data-cv', 'validate-result'); el.className = 'rf-validate-result'; infoEl.appendChild(el); }
      var v = _alLastValidation || [];
      if (!v.length) { el.innerHTML = '<div class="rf-meta rf-ok-text">✓ 画布结构校验通过</div>'; return; }
      el.innerHTML = '<div class="rf-meta rf-err-text">✗ ' + v.length + ' 处问题：</div>'
        + v.map(function (x) { return '<div class="rf-meta">· ' + esc(x.msg) + '</div>'; }).join('');
    }

    function updateSelVisual() {
      // 一有选中就切到「信息」：选中态那一段（类型/任务说明/编辑按钮/压线告警）只住在那一栏，
      // 留在「节点」栏的话点了卡片等于什么都没看见——和校验那个坑同一个形状。
      // 清空选中不切：在「节点」栏里点空白只是想把视野挪一下，别把人拽走。
      if (Object.keys(cv.selNodes).length || Object.keys(cv.selEdges).length) setSideTab('info');
      world.querySelectorAll('.rf-cnode').forEach(function (el) {
        var id = el.getAttribute('data-nid');
        if (cv.selNodes[id]) el.classList.add('rf-sel'); else el.classList.remove('rf-sel');
      });
      [svgHit, svg].forEach(function (s) {
        s.querySelectorAll('.rf-cv-edge-group').forEach(function (el) {
          var id = el.getAttribute('data-eid');
          if (cv.selEdges[id]) el.classList.add('rf-sel'); else el.classList.remove('rf-sel');
        });
      });
      updateSide();
    }
    function selectNode(nid, additive) {
      if (!additive) { cv.selNodes = {}; cv.selEdges = {}; }
      cv.selNodes[nid] = true; updateSelVisual();
    }
    function selectEdge(eid, additive) {
      if (!additive) { cv.selNodes = {}; cv.selEdges = {}; }
      cv.selEdges[eid] = true; updateSelVisual();
    }

    function reloadCanvas() {
      api('GET', alBase()).then(function (g) { cv.g = g; _alLoop = g; renderAll(); }).catch(function (e) { toast((e && e.message) || '刷新画布失败', 'err'); });
    }
    function delEdgeLocal(eid) {
      api('DELETE', alBase() + '/edges/' + encodeURIComponent(eid)).then(function () { delete cv.selEdges[eid]; reloadCanvas(); }).catch(function (e) { toast((e && e.message) || '删除连线失败', 'err'); });
    }
    // 连线合法性：只在拖拽时实时判定；后端保留重复边校验作为兜底。
    function validateEdge(fromId, toId) {
      if (!fromId || !toId) return { ok: false, reason: '未找到目标端口' };
      if (fromId === toId) return { ok: false, reason: '不能连自己' };
      var from = findNodeIn(fromId), to = findNodeIn(toId);
      if (!from || !to) return { ok: false, reason: '节点不存在' };
      // 「开始只能出、结束只能入」和各类节点的输入/输出接口兼容，全部只问一张表：
      // 服务端下发的矩阵（dao/node_iface.go 算好），这里不再自判类型。
      // 于是页签上写的「能接/不能接」与拖线时的拦截不可能各说各话。
      var iv = alIfaceVerdict(from.type, to.type);
      if (!iv.ok) return { ok: false, reason: iv.reason };
      // 重复边
      for (var i = 0; i < (cv.g.edges || []).length; i++) {
        var e = cv.g.edges[i];
        if (e.fromNode === fromId && e.toNode === toId) return { ok: false, reason: '两点间已有连线' };
      }
      return { ok: true };
    }
    function createEdgeLocal(from, to) {
      // 乐观更新：让后续拖拽立即能感知到这条边，避免 reload 延迟导致重复边误判为合法。
      cv.g.edges = cv.g.edges || [];
      cv.g.edges.push({ id: '_pending_' + Date.now(), fromNode: from, toNode: to });
      api('POST', alBase() + '/edges', { fromNode: from, toNode: to })
        .then(function () { reloadCanvas(); })
        .catch(function (e) {
          // 失败时回滚乐观边
          cv.g.edges = (cv.g.edges || []).filter(function (x) { return x.fromNode !== from || x.toNode !== to; });
          toast((e && e.message) || '创建连线失败（可能被结构规则拒绝）', 'err');
        });
    }
    // 批量保存坐标：一次拖拽多个节点只打一个请求（替代逐个 PUT）。
    function persistPositions(ids) {
      var positions = ids.map(function (nid) {
        var n = findNodeIn(nid); return n ? { id: nid, posX: n.posX, posY: n.posY } : null;
      }).filter(Boolean);
      if (!positions.length) return;
      api('PUT', alBase() + '/positions', { positions: positions })
        .catch(function (e) { toast((e && e.message) || '保存坐标失败', 'err'); });
    }

    // ---- 撤销 / 重做（服务端快照：撤销栈由后端维护，避免前端脱敏配置回传覆盖真实 apiKey） ----
    function undo() {
      api('POST', alBase() + '/undo').then(function (g) {
        cv.g = g; _alLoop = g; renderAll(); fitView();
        toast('已撤销', 'ok');
      }).catch(function (e) { toast((e && e.message) || '撤销失败', 'err'); });
    }
    function redo() {
      api('POST', alBase() + '/redo').then(function (g) {
        cv.g = g; _alLoop = g; renderAll(); fitView();
        toast('已重做', 'ok');
      }).catch(function (e) { toast((e && e.message) || '重做失败', 'err'); });
    }

    // ---- 复制 / 粘贴 ----
    function copySelection() {
      var sn = Object.keys(cv.selNodes);
      if (!sn.length) { toast('请先选中要复制的节点', 'warn'); return; }
      var idset = {}; sn.forEach(function (id) { idset[id] = true; });
      var nodes = (cv.g.nodes || []).filter(function (n) { return idset[n.id]; })
        .map(function (n) { return JSON.parse(JSON.stringify(n)); });
      var edges = (cv.g.edges || []).filter(function (e) { return idset[e.fromNode] && idset[e.toNode]; })
        .map(function (e) { return { fromNode: e.fromNode, toNode: e.toNode, seq: e.seq }; });
      _alClipboard = { nodes: nodes, edges: edges };
      toast('已复制 ' + nodes.length + ' 个节点', 'ok');
    }
    function pasteSelection() {
      if (!_alClipboard || !_alClipboard.nodes.length) { toast('剪贴板为空（先选中节点按 Ctrl+C）', 'warn'); return; }
      var idmap = {};
      // 这一次粘贴被接口判据拒掉的连线理由（每次调用各留一份，绝不跨粘贴残留）。
      var pasteRejects = [];
      var chain = Promise.resolve();
      _alClipboard.nodes.forEach(function (n) {
        chain = chain.then(function () {
          var payload = {
            type: n.type, taskDesc: n.taskDesc || '', posX: (n.posX || 0) + 40, posY: (n.posY || 0) + 40,
            workRole: n.workRole || '', workSystemPrompt: n.workSystemPrompt || '', workMode: n.workMode || '',
            passScore: n.passScore || 0, branchCond: n.branchCond || '', enableReflect: !!n.enableReflect
          };
          return api('POST', alBase() + '/nodes', payload).then(function (cn) { idmap[n.id] = cn.id; });
        });
      });
      chain.then(function () {
        var echain = Promise.resolve();
        _alClipboard.edges.forEach(function (e) {
          echain = echain.then(function () {
            if (!idmap[e.fromNode] || !idmap[e.toNode]) return;
            // 被接口判据拒掉的内部连线要**数出来**（原来这里 .catch 空转，粘完只报「N 个节点」，
            // 少掉的那条线没人知道）：复制的是存量连线，判据生效前连好的线本来就接不上。
            return api('POST', alBase() + '/edges', { fromNode: idmap[e.fromNode], toNode: idmap[e.toNode] })
              .catch(function (err) { pasteRejects.push((err && err.message) || '连线被拒'); });
          });
        });
        return echain;
      }).then(function () {
        reloadCanvas();
        cv.selNodes = {}; Object.keys(idmap).forEach(function (k) { cv.selNodes[idmap[k]] = true; });
        updateSelVisual();
        toast('已粘贴 ' + Object.keys(idmap).length + ' 个节点'
          + (pasteRejects.length ? '，' + pasteRejects.length + ' 条连线被拒：' + pasteRejects[0] : ''),
          pasteRejects.length ? 'warn' : 'ok');
      }).catch(function (e) { toast((e && e.message) || '粘贴失败', 'err'); });
    }

    // ---- 全选 ----
    function selectAll() {
      cv.selNodes = {}; (cv.g.nodes || []).forEach(function (n) { cv.selNodes[n.id] = true; });
      cv.selEdges = {}; updateSelVisual();
    }

    // ---- 运行前校验（前端镜像后端 ValidateForRun，主动提示并高亮问题节点） ----
    function validateLoop() {
      var nodes = cv.g.nodes || [], edges = cv.g.edges || [];
      var v = [];
      if (!nodes.length) v.push({ code: 'V-LOOP-EMPTY', msg: '画布没有任何节点' });
      var byID = {}, entry = '', hasEnd = false;
      nodes.forEach(function (n) { byID[n.id] = n; if (n.type === 'start') entry = n.id; if (n.type === 'end') hasEnd = true; });
      if (!entry) nodes.forEach(function (n) { if ((n.type === 'model' || n.type === 'tools') && !entry) entry = n.id; });
      if (!entry) v.push({ code: 'V-LOOP-START', msg: '缺少入口节点（需要 start，或至少一个 model 节点）' });
      if (!hasEnd) v.push({ code: 'V-LOOP-END', msg: '缺少 end 节点作为出口' });
      var inDeg = {}; nodes.forEach(function (n) { inDeg[n.id] = 0; });
      edges.forEach(function (e) { if (byID[e.toNode] !== undefined) inDeg[e.toNode]++; });
      nodes.forEach(function (n) { if (n.id !== entry && inDeg[n.id] === 0) v.push({ code: 'V-LOOP-DANGLING', msg: '节点不可达（无入边）：' + alNodeLabel(n.type) }); });
      var reachable = {};
      if (entry && hasEnd) {
        var adj = {}; edges.forEach(function (e) { if (byID[e.fromNode] !== undefined) (adj[e.fromNode] = adj[e.fromNode] || []).push(e.toNode); });
        var stack = [entry], reach = false;
        while (stack.length) {
          var cur = stack.pop(); if (reachable[cur]) continue; reachable[cur] = true;
          if (byID[cur] && byID[cur].type === 'end') { reach = true; break; }
          (adj[cur] || []).forEach(function (x) { if (!reachable[x]) stack.push(x); });
        }
        if (!reach) v.push({ code: 'V-LOOP-REACH', msg: '从入口无法到达任何 end 节点（环中须有出口分支）' });
      }
      // 高亮：dangling + 不可达节点标红
      world.querySelectorAll('.rf-cnode').forEach(function (el) { el.classList.remove('rf-invalid'); });
      if (v.length) {
        nodes.forEach(function (n) {
          if (n.id !== entry && (inDeg[n.id] === 0 || (hasEnd && !reachable[n.id]))) {
            var el = world.querySelector('.rf-cnode[data-nid="' + n.id + '"]'); if (el) el.classList.add('rf-invalid');
          }
        });
      }
      updateSideValidation(v);
      if (v.length) toast('画布存在 ' + v.length + ' 处问题，已高亮', 'warn');
      else toast('画布结构合法，可以运行', 'ok');
    }
    function updateSideValidation(v) {
      _alLastValidation = v || [];
      // 校验结果只挂在「信息」那一栏：不切过去就等于按了校验却什么都没发生（静默）。
      setSideTab('info');
      renderValidationResult();
    }

    // ---- 异步运行实时高亮 ----
    function highlightRunNodes(d) {
      // 每个节点取最新一次 nodeRun 的状态上色。
      var last = {};
      (d.nodeRuns || []).forEach(function (nr) { last[nr.nodeId] = nr.status; });
      (cv.g.nodes || []).forEach(function (n) {
        var el = world.querySelector('.rf-cnode[data-nid="' + n.id + '"]');
        if (!el) return;
        el.classList.remove('rf-run-running', 'rf-run-done', 'rf-run-error');
        if (last[n.id] === 'running') el.classList.add('rf-run-running');
        else if (last[n.id] === 'done') el.classList.add('rf-run-done');
        else if (last[n.id] === 'error') el.classList.add('rf-run-error');
      });
    }
    function clearRunHighlight() {
      world.querySelectorAll('.rf-cnode').forEach(function (el) { el.classList.remove('rf-run-running', 'rf-run-done', 'rf-run-error'); });
    }
    // 执行轨迹（聊天实时下发）：高亮命中的分支出边、置灰未命中出边。
    // taken: [{from, to}] 由前端 Trace 模块按 edge_taken 事件累积传入。
    function highlightRunEdges(taken) {
      var takenSet = {};
      (taken || []).forEach(function (p) { takenSet[p.from + '->' + p.to] = true; });
      (cv.g.edges || []).forEach(function (e) {
        var fromNode = findNodeIn(e.fromNode);
        if (!fromNode || (fromNode.type !== 'branch' && fromNode.type !== 'intent')) return; // 仅条件路由节点（分支/意图分流）的出边区分命中/未命中
        var hit = !!takenSet[e.fromNode + '->' + e.toNode];
        var groups = world.querySelectorAll('.rf-cv-edge-group[data-eid="' + e.id + '"]');
        for (var i = 0; i < groups.length; i++) {
          groups[i].classList.toggle('rf-run-taken', hit);
          groups[i].classList.toggle('rf-run-skip', !hit);
        }
      });
    }
    function clearRunEdgeHighlight() {
      world.querySelectorAll('.rf-cv-edge-group.rf-run-taken, .rf-cv-edge-group.rf-run-skip').forEach(function (g) {
        g.classList.remove('rf-run-taken', 'rf-run-skip');
      });
    }
    function updateRunStatus(text, show) {
      // run-status 住在 .modal-head 的工具组里（2026-10-19 四轮起），不在 m.body。
      var box = m.overlay.querySelector('[data-cv="run-status"]');
      if (!box) return;
      box.style.display = show ? 'inline-flex' : 'none';
      if (text) { var t = box.querySelector('[data-cv="run-status-text"]'); if (t) t.textContent = text; }
    }
    function alStopRun() {
      if (!_alRunningRunId) return;
      api('POST', alBase() + '/runs/' + encodeURIComponent(_alRunningRunId) + '/cancel')
        .then(function () { toast('已发送停止信号', 'ok'); })
        .catch(function (e) { toast((e && e.message) || '停止失败', 'err'); });
    }
    function deleteSelected() {
      var se = Object.keys(cv.selEdges), sn = Object.keys(cv.selNodes);
      if (!se.length && !sn.length) { toast('未选中任何节点或连线', 'warn'); return; }
      var chain = Promise.resolve();
      se.forEach(function (eid) { chain = chain.then(function () { return api('DELETE', alBase() + '/edges/' + encodeURIComponent(eid)).catch(function () {}); }); });
      sn.forEach(function (nid) { chain = chain.then(function () { return api('DELETE', alBase() + '/nodes/' + encodeURIComponent(nid)).catch(function () {}); }); });
      chain.then(function () { cv.selNodes = {}; cv.selEdges = {}; reloadCanvas(); }).catch(function () { reloadCanvas(); });
    }
    // 加载默认画布：模板选择窗与它自己的确认框住在 02e-looptype-picker.js（那片只经 _alCtx
    // 回到本闭包的 cv/autoLayout），这里不再留一份实现——两处入口会各自漂。
    function updateModeBtns() {
      // 平移/框选两颗住在 .modal-head 的工具组里（2026-10-19 四轮起），不在 m.body；
      // 非激活态用 IDEA 默认实底款（不挂 ghost），与工具组其他按钮同一族。
      m.overlay.querySelector('[data-cv="mode-pan"]').className = 'btn tiny ' + (cv.mode === 'pan' ? 'primary' : '');
      m.overlay.querySelector('[data-cv="mode-select"]').className = 'btn tiny ' + (cv.mode === 'select' ? 'primary' : '');
    }
    function zoomBy(factor, cx, cy) {
      var r = viewport.getBoundingClientRect();
      if (cx == null) { cx = r.left + r.width / 2; cy = r.top + r.height / 2; }
      var wx = (cx - r.left - cv.tx) / cv.scale, wy = (cy - r.top - cv.ty) / cv.scale;
      var ns = cv.scale * factor;
      if (ns < RF_CV_MIN) ns = RF_CV_MIN; if (ns > RF_CV_MAX) ns = RF_CV_MAX;
      cv.scale = ns; cv.tx = cx - r.left - wx * ns; cv.ty = cy - r.top - wy * ns;
      applyTransform();
    }
    // 重置视图：自适应内容（把全部节点框进视口居中），而非拍回固定平移量——
    // 后者常常与当前视图一致，看起来「没有任何效果」。
    function fitView() {
      var r = viewport.getBoundingClientRect();
      var ns = cv.g.nodes || [];
      if (!ns.length) { cv.scale = 1; cv.tx = 20; cv.ty = 20; applyTransform(); return; }
      var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
      ns.forEach(function (n) {
        minX = Math.min(minX, n.posX); minY = Math.min(minY, n.posY);
        maxX = Math.max(maxX, n.posX + RF_CV_W); maxY = Math.max(maxY, n.posY + RF_CV_H);
      });
      var pad = 40;
      var w = Math.max(1, maxX - minX), h = Math.max(1, maxY - minY);
      var s = Math.min((r.width - pad * 2) / w, (r.height - pad * 2) / h);
      if (!isFinite(s) || s <= 0) s = 1;
      // 只缩不放：这一格的上限刻意是 1 而不是 RF_CV_MAX。节点少而画布大时，「框进视口」算出来的是
      // 1.66 倍，症状是打开默认比实际大六成、卡片上的中文被放大到发虚，而右下角那个百分比跟着说谎。
      // 要看清就自己点放大——那是用户主动要的；打开时替他放大不是。
      s = Math.max(0.3, Math.min(1, s));
      cv.scale = s;
      cv.tx = (r.width - w * s) / 2 - minX * s;
      cv.ty = (r.height - h * s) / 2 - minY * s;
      applyTransform();
    }

    // 自动布局：委托后端 relayoutLoop，按拓扑分层重算全部节点坐标并持久化。
    // 与「重置默认画布」共用同一套 LoopDefaultPositions 算法，保证前后端布局完全一致
    // （避免前端 JS 布局与后端因回边切割方式不同而产生分歧）。
    function autoLayout() {
      api('POST', alBase() + '/relayout').then(function (g) {
        cv.g = g; _alLoop = g; renderAll(); fitView();
      }).catch(function (e) { toast((e && e.message) || '自动布局失败', 'err'); });
    }

