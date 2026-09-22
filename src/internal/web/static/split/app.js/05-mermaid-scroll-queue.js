  function mmObserve() {
    if (!window.MutationObserver || !document.body) return;
    new MutationObserver(function (muts) {
      for (var a = 0; a < muts.length; a++) {
        var nodes = muts[a].addedNodes;
        for (var b = 0; b < nodes.length; b++) {
          var n = nodes[b];
          if (!n || n.nodeType !== 1) continue;
          if (n.matches && n.matches('.md-mermaid[data-mm]:not([data-mm-done])')) mmOne(n);
          mmUpgrade(n);
        }
      }
    }).observe(document.body, { childList: true, subtree: true });
  }

  /** Markdown 渲染：先整体转义 HTML 再解析，天然防 XSS。
   *  块级：标题 #~######、分隔线、引用 >、无序/有序列表、表格、围栏代码块、段落(单换行转 <br>)。
   *  行内：行内代码、粗体 **、斜体 *、删除线 ~~、链接 [t](u)、图片 ![a](u)。 */
  function md(text) {
    var src = String(text === undefined || text === null ? '' : text);
    if (!src) return '';
    // 换行归一化：Windows 文件是 CRLF，split('\n') 会留下行尾 \r，
    // 导致 `$` 锚定的标题/分隔线等判定失效、而 isBlockStart（无 `$` 锚点）仍命中，
    // 段落循环一次都不消费 → 外层死循环 push 直到 Invalid array length（双击 .md 文件必现）。
    src = src.replace(/\r\n?/g, '\n');

    // 1) 抽取围栏代码块（内容不解析行内 markdown），用占位符保护
    var blocks = [];
    src = src.replace(/```([^\n]*)\n([\s\S]*?)```/g, function (_all, info, body) {
      blocks.push({ lang: (info || '').trim(), body: body.replace(/\n$/, '') });
      return '\u0000CB' + (blocks.length - 1) + '\u0000';
    });

    var lines = src.split('\n');
    var out = [];
    var i = 0;

    function codeBlockHtml(b) {
      if ((b.lang || '').toLowerCase() === 'mermaid') {
        var src = b.body;
        // 已渲染过（流式重建同一段源码）→ 直接出终态，observer 不再插手
        if (MM_SVG[src]) return '<div class="md-mermaid" data-mm="' + mmRemember(src) + '" data-mm-done="1">' + MM_SVG[src] + '</div>';
        return '<div class="md-mermaid" data-mm="' + mmRemember(src) + '">' + (renderMermaidFlowchart(src) || '') + '</div>';
      }
      return '<pre class="md-pre"' + (b.lang ? ' data-lang="' + esc(b.lang) + '"' : '') + '><code>' + esc(b.body) + '</code></pre>';
    }

    // mermaid flowchart 子集渲染（零依赖 SVG）：支持 flowchart LR/TD，
    // 节点 A[框]/A(体育场)/A{菱形}/A[(圆柱回退体育场)]/A[[子程序回退方框]]，
    // 边 A-->B、A-->|文|B、A -- 文 --> B、A-.文.->B（虚线）。
    // 解析失败返回 ''，调用方回退为代码块展示。纯字符串拼接，可在 node 下单测。
    var __mmuid = 0;
    function renderMermaidFlowchart(body) {
      try {
        var g = parseMermaidFlowchart(String(body || ''));
        if (!g || !g.nodes.length || !g.edges.length) return '';
        return layoutMermaidSvg(g);
      } catch (e) { return ''; }
    }
    function parseMermaidFlowchart(text) {
      var lines = String(text).split('\n');
      var dir = 'TD', nodes = {}, order = [], edges = [];
      var i, line;
      for (i = 0; i < lines.length; i++) {
        line = lines[i].trim();
        if (!line || line.indexOf('%%') === 0) continue;
        var dm = line.match(/^flowchart\s+(LR|RL|TD|TB|BT)$/i);
        if (dm) { dir = dm[1].toUpperCase(); continue; }
        if (/^flowchart\s*$/i.test(line)) continue;
        parseMermaidEdgeLine(line, nodes, order, edges);
      }
      if (!order.length) return null;
      return { dir: dir, nodes: order.map(function (id) { return nodes[id]; }), edges: edges };
    }
    function mmNode(nodes, order, id, label, shape) {
      id = (id || '').trim();
      if (!id) return null;
      if (!nodes[id]) {
        nodes[id] = { id: id, label: label != null ? label : id, shape: shape || 'rect' };
        order.push(id);
      } else if (label != null && (nodes[id].label === nodes[id].id)) {
        nodes[id].label = label;
        if (shape) nodes[id].shape = shape;
      } else if (label != null && shape && nodes[id].shape === 'rect') {
        nodes[id].shape = shape;
      }
      return nodes[id];
    }
    function mmUnquote(s) {
      s = (s || '').trim();
      if (s.length >= 2 && s.charAt(0) === '"' && s.charAt(s.length - 1) === '"') return s.slice(1, -1);
      return s;
    }
    // 解析单行边语句（含节点定义）：返回 true 表示消费成功，无法识别返回 false（整行忽略）。
    function parseMermaidEdgeLine(line, nodes, order, edges) {
      // 节点定义必须出现在行首（锚定 ^）：否则 `T --> A[xxx]` 会把行尾的 A 定义误判成行首，
      // 整行提前返回，边永远解析不出来。注意 alternation 把两字符 opener 放前面，
      // 否则 `[(` 会被 `[` 抢先匹配，圆柱节点永远解析成带括号文本的方框。
      var reNode = /^([A-Za-z0-9_\u4e00-\u9fa5]+)\s*(\[\[|\[\(|\(\(|\[|\(|\{)([\s\S]*)$/;
      var m = line.match(reNode);
      var rest = line, firstId = null;
      if (m && (rest = m[3], true)) {
        firstId = m[1];
        var open = m[2], closeRe, shape = 'rect';
        if (open === '[[') { closeRe = /\]\]/; }
        else if (open === '[(') { closeRe = /\)\]/; shape = 'cylinder'; }
        else if (open === '[') { closeRe = /\]/; }
        else if (open === '((') { closeRe = /\)\)/; shape = 'stadium'; }
        else if (open === '(') { closeRe = /\)/; shape = 'stadium'; }
        else if (open === '{') { closeRe = /\}/; shape = 'diamond'; }
        var ci = rest.search(closeRe);
        if (ci < 0) return false;
        mmNode(nodes, order, firstId, mmUnquote(rest.slice(0, ci)), shape);
        rest = rest.slice(ci + (open === '[[' || open === '[(' || open === '((' ? 2 : 1)).trim();
        if (!rest) return true;
      }
      // 边链：A --> B / A -->|t| B / A -- t --> B / A -.t.-> B / A ==> B
      var reEdge = /^(--[=>]\s*(?:\|([^|]*)\|\s*)?|--\s+([^-]+?)\s+--[=>]\s*|-\.\s*([^-.]*?)\s*\.-?>\s*)/;
      var cur = firstId;
      var guard = 0;
      while (rest && guard++ < 32) {
        var e = rest.match(reEdge);
        if (!e || !cur) {
          // 行首裸 ID（A --> ... 中 A 无预定义）：尝试取 ID 开头
          var im = rest.match(/^([A-Za-z0-9_\u4e00-\u9fa5]+)\s*(.*)$/);
          if (!im) return cur ? true : false;
          cur = mmNode(nodes, order, im[1], null, null) ? im[1] : null;
          rest = (im[2] || '').trim();
          continue;
        }
        var label = (e[2] != null ? e[2] : (e[3] != null ? e[3] : (e[4] != null ? e[4] : ''))).trim();
        var dotted = rest.charAt(0) === '-' && rest.charAt(1) === '.';
        rest = rest.slice(e[0].length).trim();
        var nm = rest.match(/^([A-Za-z0-9_\u4e00-\u9fa5]+)\s*(\[\[|\[\(|\(\(|\[|\(|\{)?/);
        if (!nm) return true;
        var nid = nm[1], nshape = null, nlabel = null;
        if (nm[2]) {
          // 目标带内联形状：复用节点定义解析
          var sub = rest.slice(nm[0].length);
          var closer = nm[2] === '[[' ? /\]\]/ : nm[2] === '[(' ? /\)\]/ : nm[2] === '((' ? /\)\)/ : nm[2] === '[' ? /\]/ : nm[2] === '(' ? /\)/ : /\}/;
          var si = sub.search(closer);
          if (si >= 0) {
            nlabel = mmUnquote(sub.slice(0, si));
            nshape = nm[2] === '{' ? 'diamond' : (nm[2] === '[(' ? 'cylinder' : (nm[2] === '(' || nm[2] === '((' ? 'stadium' : 'rect'));
            rest = sub.slice(si + (nm[2].length > 1 ? 2 : 1)).trim();
          } else { rest = ''; }
          mmNode(nodes, order, nid, nlabel, nshape);
        } else {
          mmNode(nodes, order, nid, null, null);
          rest = rest.slice(nm[1].length).trim();
        }
        edges.push({ from: cur, to: nid, label: label, dotted: dotted });
        cur = nid;
      }
      return true;
    }
    // 文本宽度估算（15px 系统字体：CJK 15px，其余 7.5px），用于盒宽与 label 背景。
    function mmTextW(s) {
      var w = 0, i, c;
      s = String(s == null ? '' : s);
      for (i = 0; i < s.length; i++) { c = s.charCodeAt(i); w += c > 255 ? 15 : 7.5; }
      return w;
    }
    function mmWrap(label, maxW) {
      var out = [''], cur = '';
      var curW = 0, i, ch, w;
      label = String(label == null ? '' : label);
      for (i = 0; i < label.length; i++) {
        ch = label[i]; w = label.charCodeAt(i) > 255 ? 15 : 7.5;
        if (curW + w > maxW && cur) { out.push(''); curW = 0; }
        if (!cur) out[out.length - 1] = '';
        out[out.length - 1] += ch; cur = out[out.length - 1]; curW += w;
        if (out.length >= 3) {
          // 最多 3 行，超长截断
          var rest = label.slice(i + 1);
          if (rest) out[out.length - 1] += '…';
          break;
        }
      }
      return out.filter(function (l, li) { return li === 0 || l; });
    }
    function layoutMermaidSvg(g) {
      var horiz = (g.dir === 'LR' || g.dir === 'RL');
      var W = 170, H = 64, GX = 70, GY = 90;
      // BFS 分层（环边忽略已访问，保证终止）
      var incoming = {}, i, e, id;
      g.nodes.forEach(function (n) { incoming[n.id] = 0; });
      g.edges.forEach(function (ed) { if (incoming[ed.to] != null && ed.from !== ed.to) incoming[ed.to]++; });
      var depth = {}, queue = [];
      g.nodes.forEach(function (n) { if (!incoming[n.id]) { depth[n.id] = 0; queue.push(n.id); } });
      if (!queue.length) { depth[g.nodes[0].id] = 0; queue.push(g.nodes[0].id); }
      var adj = {};
      g.edges.forEach(function (ed) { (adj[ed.from] = adj[ed.from] || []).push(ed.to); });
      while (queue.length) {
        var cur = queue.shift();
        (adj[cur] || []).forEach(function (nx) {
          if (depth[nx] == null) { depth[nx] = depth[cur] + 1; queue.push(nx); }
        });
      }
      g.nodes.forEach(function (n) { if (depth[n.id] == null) depth[n.id] = 0; });
      var maxD = 0;
      g.nodes.forEach(function (n) { if (depth[n.id] > maxD) maxD = depth[n.id]; });
      var layers = [];
      g.nodes.forEach(function (n) { (layers[depth[n.id]] = layers[depth[n.id]] || []).push(n); });
      // 盒尺寸（按文本估算，label 最多折 3 行）
      g.nodes.forEach(function (n) {
        var ls = mmWrap(n.label, 160);
        n._lines = ls.length ? ls : [''];
        var tw = 0;
        n._lines.forEach(function (l) { tw = Math.max(tw, mmTextW(l)); });
        n._w = Math.min(320, Math.max(140, tw + 60));
        n._h = Math.max(60, n._lines.length * 22 + 26);
        if (n.shape === 'diamond') { n._w = Math.max(n._w, 140); n._h = Math.max(n._h, 84); }
      });
      var maxW = 0;
      layers.forEach(function (L) {
        var w = 0;
        L.forEach(function (n) { w = Math.max(w, n._w); });
        L._w = w;
        if (w > maxW) maxW = w;
      });
      // 坐标：每层独立宽度、整层居中；再自底向上把父节点拉到子节点均值处（对称扇出），
      // 同层重叠时右移消解，最后整体归一化到 padding。
      var pos = {};
      var layerW = layers.map(function (L) {
        var w = 0;
        L.forEach(function (n) { w += n._w; });
        return w + GX * (L.length - 1);
      });
      var canvasW = Math.max.apply(null, layerW.concat([0]));
      // LR 纵向主轴：按最宽层（节点最多层）定中线，各层对称扇出
      var lrRows = 1;
      layers.forEach(function (L) { lrRows = Math.max(lrRows, L.length); });
      var lrMidY = 70 + (lrRows - 1) * 116 / 2;
      var layerY = [];
      if (!horiz) {
        var accY = 60, li;
        for (li = 0; li < layers.length; li++) {
          var mh = 0;
          layers[li].forEach(function (n) { mh = Math.max(mh, n._h); });
          layers[li]._mh = mh;
          layerY[li] = accY + mh / 2;
          accY += mh + 66;
        }
      }
      layers.forEach(function (L, d) {
        var x = (canvasW - layerW[d]) / 2;
        L.forEach(function (nd, k) {
          if (horiz) {
            // 同层节点以画布纵向中线为轴对称扇出：单节点落主轴，多节点上下对称
            pos[nd.id] = { x: d * (maxW + 150) + maxW / 2, y: lrMidY + (k - (L.length - 1) / 2) * 116 };
          } else {
            pos[nd.id] = { x: x + nd._w / 2, y: layerY[d] };
            x += nd._w + GX;
          }
        });
      });
      if (!horiz) {
        var dd, k, j;
        for (dd = maxD - 1; dd >= 0; dd--) {
          var Ld = layers[dd] || [];
          Ld.forEach(function (nd) {
            var kids = (adj[nd.id] || []).filter(function (c) { return depth[c] === dd + 1 && pos[c]; });
            if (!kids.length) return;
            var mean = 0;
            kids.forEach(function (c) { mean += pos[c].x; });
            pos[nd.id].x = mean / kids.length;
          });
          var sorted = Ld.slice().sort(function (a, b) { return pos[a.id].x - pos[b.id].x; });
          for (k = 1; k < sorted.length; k++) {
            var need = (sorted[k - 1]._w + sorted[k]._w) / 2 + 26;
            if (pos[sorted[k].id].x - pos[sorted[k - 1].id].x < need) {
              var shift = need - (pos[sorted[k].id].x - pos[sorted[k - 1].id].x);
              for (j = k; j < sorted.length; j++) pos[sorted[j].id].x += shift;
            }
          }
        }
        // 归一化：最左盒边距到 40
        var minX = Infinity;
        g.nodes.forEach(function (n) { if (pos[n.id]) minX = Math.min(minX, pos[n.id].x - n._w / 2); });
        if (minX !== Infinity && minX < 40) {
          var dx0 = 40 - minX;
          g.nodes.forEach(function (n) { if (pos[n.id]) pos[n.id].x += dx0; });
        }
      }
      var uid = 'mm' + (++__mmuid) + '_';
      var s = '';
      var maxX = 0, maxY = 0;
      g.nodes.forEach(function (n) {
        var p = pos[n.id], hw = n._w / 2, hh = n._h / 2;
        maxX = Math.max(maxX, p.x + hw); maxY = Math.max(maxY, p.y + hh);
      });
      // 逆流边（TD 往上）右侧绕行通道预留：必须在 viewBox 写出前计入，否则绕行线被裁剪。
      if (!horiz) {
        g.edges.forEach(function (ed) {
          var pa = pos[ed.from], pb = pos[ed.to];
          if (pa && pb && pb.y < pa.y - 10) { maxX += 150; return; }
        });
      } else {
        // LR 逆流回边下方绕行（下偏 D 按跨度加深，保证 U 形底部低于途中所有盒子）：
        // 短回边 D=110，多层长回边按跨度加深（上限 260），viewBox 按实际最大下潜预留。
        var needPadY = 0;
        g.edges.forEach(function (ed) {
          var pa = pos[ed.from], pb = pos[ed.to];
          if (pa && pb && pb.x < pa.x - 10) {
            var na2 = null, nb2 = null;
            g.nodes.forEach(function (n) { if (n.id === ed.from) na2 = n; if (n.id === ed.to) nb2 = n; });
            var ax2 = pa.x + (na2 ? na2._w / 2 : 60), bx2 = pb.x - (nb2 ? nb2._w / 2 : 60);
            var dd = Math.min(260, 110 + (ax2 - bx2) * 0.12);
            needPadY = Math.max(needPadY, Math.max(pa.y, pb.y) + dd);
          }
        });
        if (needPadY > 0) maxY = Math.max(maxY, needPadY);
      }
      maxX += 40; maxY += 40;
      // 配色对齐 mermaid 官方 flowchart-v2（claude.ai 渲染实测）：
      // 节点 #f4efe4 / 描边 #7a6c52 / 1px，边线与箭头 #8a7f6d / 1px，
      // 边标签白底（label 白底 pill），字体系统 sans。
      var mmFont = "-apple-system,BlinkMacSystemFont,'Segoe UI','Microsoft YaHei',sans-serif";
      s += '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ' + maxX + ' ' + maxY + '" width="100%" style="max-width:900px;height:auto;display:block;font-family:' + mmFont + ';">';
      s += '<defs><marker id="' + uid + 'ar" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path class="mm-arrow" d="M0,0 L10,5 L0,10 z" fill="#8a7f6d"></path></marker></defs>';
      var escT = function (t) { return esc(t); };
      // 边（平滑贝塞尔：TD 纵向 S 形，LR 横向 S 形；回边同样适用）。
      // 逆流边（TD 往上 / LR 往左）走绕行通道，禁止直线横穿节点盒：
      // TD 从右侧绕（控制点右偏 D），LR 从下方绕（控制点下偏 D）。
      g.edges.forEach(function (ed) {
        var a = pos[ed.from], b = pos[ed.to];
        if (!a || !b) return;
        var na = g.nodes.filter(function (n) { return n.id === ed.from; })[0];
        var nb = g.nodes.filter(function (n) { return n.id === ed.to; })[0];
        var ax = a.x, ay = a.y + (na ? na._h / 2 : 26), bx = b.x, by = b.y - (nb ? nb._h / 2 : 26);
        var d, lx, ly;
        if (horiz) {
          ax = a.x + (na ? na._w / 2 : 60); ay = a.y;
          bx = b.x - (nb ? nb._w / 2 : 60); by = b.y;
          var c1x = ax, c1y = ay, c2x = bx, c2y = by;
          if (bx < ax - 10) {
            // 逆流回边：下方绕行 U 形，下潜深度与预留算法一致（跨度越大越深）
            var spanD = Math.min(260, 110 + (ax - bx) * 0.12);
            c1y = ay + spanD; c2y = by + spanD;
          } else {
            var mx = (ax + bx) / 2;
            c1x = mx; c2x = mx;
          }
          d = 'M' + ax + ',' + ay + ' C' + c1x + ',' + c1y + ' ' + c2x + ',' + c2y + ' ' + bx + ',' + by;
          lx = (ax + 3 * c1x + 3 * c2x + bx) / 8; ly = (ay + 3 * c1y + 3 * c2y + by) / 8;
        } else {
          var dUp = by < ay - 10;
          var dd = dUp ? 130 : 0;
          var cc1x = ax + (dUp ? dd : 0), cc2x = bx + (dUp ? dd : 0);
          var my = (ay + by) / 2;
          var ccy1 = dUp ? ay : my, ccy2 = dUp ? by : my;
          d = 'M' + ax + ',' + ay + ' C' + cc1x + ',' + ccy1 + ' ' + cc2x + ',' + ccy2 + ' ' + bx + ',' + by;
          lx = (ax + 3 * cc1x + 3 * cc2x + bx) / 8; ly = (ay + 3 * ccy1 + 3 * ccy2 + by) / 8;
        }
        s += '<path class="mm-edge" d="' + d + '" fill="none" stroke="#8a7f6d" stroke-width="1"' + (ed.dotted ? ' stroke-dasharray="5,4"' : '') + ' marker-end="url(#' + uid + 'ar)"></path>';
        if (ed.label) {
          // 边标签底衬（官方 edgeLabel 白底半透明）；深色预览里由 CSS 换成深底 + 细描边
          var lw = mmTextW(ed.label) + 18;
          s += '<g><rect class="mm-elabel-bg" x="' + (lx - lw / 2) + '" y="' + (ly - 11) + '" width="' + lw + '" height="22" fill="#ffffff" opacity="0.92"></rect>';
          s += '<text class="mm-label" x="' + lx + '" y="' + (ly + 4.5) + '" text-anchor="middle" font-size="13" fill="#42392e">' + escT(ed.label) + '</text></g>';
        }
      });
      // 节点
      g.nodes.forEach(function (n) {
        var p = pos[n.id], hw = n._w / 2, hh = n._h / 2;
        var box = '#f4efe4', ink = '#42392e', line = '#7a6c52';
        var inner = '';
        var dyOff = n.shape === 'cylinder' ? 5 : 0;
        n._lines.forEach(function (ln, li) {
          var ty = p.y - ((n._lines.length - 1) * 22) / 2 + li * 22 + 5.5 + dyOff;
          inner += '<text class="mm-label" x="' + p.x + '" y="' + ty + '" text-anchor="middle" font-size="15" fill="' + ink + '">' + escT(ln) + '</text>';
        });
        if (n.shape === 'diamond') {
          s += '<polygon class="mm-box" points="' + p.x + ',' + (p.y - hh) + ' ' + (p.x + hw) + ',' + p.y + ' ' + p.x + ',' + (p.y + hh) + ' ' + (p.x - hw) + ',' + p.y + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></polygon>' + inner;
        } else if (n.shape === 'cylinder') {
          // 数据库圆柱：顶椭圆 + 柱体 + 底弧
          var ry = Math.min(11, hh * 0.28);
          s += '<path class="mm-box" d="M' + (p.x - hw) + ',' + (p.y - hh + ry) + ' L' + (p.x - hw) + ',' + (p.y + hh - ry) + ' A' + hw + ',' + ry + ' 0 0 0 ' + (p.x + hw) + ',' + (p.y + hh - ry) + ' L' + (p.x + hw) + ',' + (p.y - hh + ry) + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></path>';
          s += '<ellipse class="mm-box" cx="' + p.x + '" cy="' + (p.y - hh + ry) + '" rx="' + hw + '" ry="' + ry + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></ellipse>' + inner;
        } else if (n.shape === 'stadium') {
          s += '<rect class="mm-box" x="' + (p.x - hw) + '" y="' + (p.y - hh) + '" width="' + n._w + '" height="' + n._h + '" rx="' + hh + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></rect>' + inner;
        } else {
          s += '<rect class="mm-box" x="' + (p.x - hw) + '" y="' + (p.y - hh) + '" width="' + n._w + '" height="' + n._h + '" rx="2" fill="' + box + '" stroke="' + line + '" stroke-width="1"></rect>' + inner;
        }
      });
      s += '</svg>';
      return s;
    }

    while (i < lines.length) {
      var line = lines[i];

      // 独立成行的代码块占位符
      var m = line.match(/^\u0000CB(\d+)\u0000$/);
      if (m) { out.push(codeBlockHtml(blocks[+m[1]])); i++; continue; }

      // 空行
      if (/^\s*$/.test(line)) { i++; continue; }

      // 标题
      var h = line.match(/^(#{1,6})\s+(.*)$/);
      if (h) { var lvl = h[1].length; out.push('<h' + lvl + '>' + inline(esc(h[2].trim())) + '</h' + lvl + '>'); i++; continue; }

      // 分隔线
      if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) { out.push('<hr>'); i++; continue; }

      // 引用
      if (/^\s*>\s?/.test(line)) {
        var q = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          q.push(inline(esc(lines[i].replace(/^\s*>\s?/, ''))));
          i++;
        }
        out.push('<blockquote>' + q.join('<br>') + '</blockquote>');
        continue;
      }

      // 表格：表头含 | 且下一行是分隔行
      if (/\|/.test(line) && i + 1 < lines.length && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(lines[i + 1])) {
        var head = splitRow(line);
        var aligns = splitRow(lines[i + 1]).map(function (c) {
          var t = c.trim(); var l = t.charAt(0) === ':'; var r = t.charAt(t.length - 1) === ':';
          return l && r ? 'center' : r ? 'right' : l ? 'left' : '';
        });
        i += 2;
        var trows = [];
        while (i < lines.length && /\|/.test(lines[i]) && !/^\s*$/.test(lines[i])) {
          trows.push(splitRow(lines[i])); i++;
        }
        var thead = '<tr>' + head.map(function (c, idx) {
          return '<th' + (aligns[idx] ? ' style="text-align:' + aligns[idx] + '"' : '') + '>' + inline(esc(c)) + '</th>';
        }).join('') + '</tr>';
        var tbody = trows.map(function (row) {
          return '<tr>' + row.map(function (c, idx) {
            return '<td' + (aligns[idx] ? ' style="text-align:' + aligns[idx] + '"' : '') + '>' + inline(esc(c)) + '</td>';
          }).join('') + '</tr>';
        }).join('');
        out.push('<div class="md-table-wrap"><table>' + thead + tbody + '</table></div>');
        continue;
      }

      // 无序列表
      if (/^\s*[-*+]\s+/.test(line)) {
        var ul = [];
        while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
          ul.push('<li>' + inline(esc(lines[i].replace(/^\s*[-*+]\s+/, ''))) + '</li>');
          i++;
        }
        out.push('<ul>' + ul.join('') + '</ul>');
        continue;
      }

      // 有序列表
      if (/^\s*\d+\.\s+/.test(line)) {
        var ol = [];
        while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
          ol.push('<li>' + inline(esc(lines[i].replace(/^\s*\d+\.\s+/, ''))) + '</li>');
          i++;
        }
        out.push('<ol>' + ol.join('') + '</ol>');
        continue;
      }

      // 段落：吞掉连续的非块起始行
      var para = [];
      while (i < lines.length && !/^\s*$/.test(lines[i]) && !isBlockStart(lines[i], lines[i + 1])) {
        para.push(inline(esc(lines[i])));
        i++;
      }
      out.push('<p>' + para.join('<br>') + '</p>');
    }

    var html = out.join('');
    // 还原任何残留的代码块占位符（例如行内 ```）
    html = html.replace(/\u0000CB(\d+)\u0000/g, function (_a, n) { return codeBlockHtml(blocks[+n]); });
    return html;
  }

  /** 行内 markdown：在已 esc 的文本上做标记替换（安全）。 */
  function inline(s) {
    var codes = [];
    s = s.replace(/`([^`\n]+)`/g, function (_a, c) { codes.push(c); return '\u0001IC' + (codes.length - 1) + '\u0001'; });
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/\*([^*\n]+)\*/g, '<em>$1</em>');
    s = s.replace(/~~([^~]+)~~/g, '<del>$1</del>');
    s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, function (_a, t, u) {
      if (/^(https?:|\/|#|mailto:)/i.test(u)) {
        u = u.replace(/["'<>\s]/g, '');
        return '<a href="' + u + '" target="_blank" rel="noopener noreferrer">' + t + '</a>';
      }
      return t;
    });
    s = s.replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, function (_a, alt, u) {
      if (/^(https?:|\/|data:image\/)/i.test(u)) {
        u = u.replace(/["'<>\s]/g, '');
        return '<img alt="' + alt + '" src="' + u + '">';
      }
      return '';
    });
    s = s.replace(/\u0001IC(\d+)\u0001/g, function (_a, n) { return '<code>' + codes[+n] + '</code>'; });
    return s;
  }

  /** 判断某行是否开启新的块级结构（供段落吞并时排除）。 */
  function isBlockStart(line, next) {
    if (/^\s*$/.test(line)) return true;
    if (/^\u0000CB\d+\u0000$/.test(line)) return true;
    if (/^#{1,6}\s+/.test(line)) return true;
    if (/^\s*>\s?/.test(line)) return true;
    if (/^\s*[-*+]\s+/.test(line)) return true;
    if (/^\s*\d+\.\s+/.test(line)) return true;
    if (/\|/.test(line) && next && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(next)) return true;
    return false;
  }

  /** 表格行拆分（去掉首尾管道符，按 | 切分）。 */
  function splitRow(r) {
    var s = String(r || '').trim().replace(/^\|/, '').replace(/\|$/, '');
    if (!s) return [];
    return s.split('|').map(function (c) { return c.trim(); });
  }

  /** 判断文本是否含 markdown 语法（用于流式渲染的快/慢路径切换）。 */
  function hasMd(t) {
    return t.indexOf('`') >= 0 || t.indexOf('**') >= 0 || t.indexOf('~~') >= 0
      || t.indexOf('#') >= 0 || t.indexOf('>') >= 0 || t.indexOf('|') >= 0
      || t.indexOf('[') >= 0 || t.indexOf('!') >= 0
      || /(^|\n)\s*[-*+]\s/.test(t) || /(^|\n)\s*\d+\.\s/.test(t)
      || /(^|\n)\s*#{1,6}\s/.test(t) || /(^|\n)\s*>/.test(t)
      || /^-{3,}\s|^\*{3,}\s|^\s*_{3,}\s/.test(t);
  }

  // 调试/测试辅助：暴露 markdown 渲染器供 e2e 自检（不影响正常渲染）
  try { if (typeof window !== 'undefined') window.MD = md; } catch (e) {}

  // ============================================================ 智能滚动（用户滚动锁定版）

  var ChatScroll = {
    msgs: null,
    scrollBtn: null,
    scrollTopBtn: null,

    /** 用户是否主动上翻并锁定了自动滚动（一旦锁定，流式输出不再强制拉到底） */
    userLocked: false,

    /** 判定"在底部"的容差（px）—— 仅用于判断是否需要显示回底按钮 */
    BOTTOM_TOLERANCE: 60,

    /** 判定"用户主动上翻"的阈值（px）—— 超过此距离视为用户想留在当前位置 */
    LOCK_THRESHOLD: 120,

    /** 滚动跟随的合并窗口（ms）：热路径每 token 调 scroll()，几何读取每窗口至多一次。 */
    MERGE_MS: 60,

    /** 已排队的合并窗口句柄（0 = 没排）。 */
    _mergeTimer: 0,

    init: function () {
      this.msgs = $('#chatBody');
      this.scrollBtn = $('#scrollToBottom');
      this.scrollTopBtn = $('#scrollToTop');
      if (this.scrollBtn) this.scrollBtn.onclick = function () { ChatScroll.forceBottom(); };
      if (this.scrollTopBtn) this.scrollTopBtn.onclick = function () { ChatScroll.scrollToTop(); };
      if (this.msgs) this.msgs.addEventListener('scroll', function () { ChatScroll.onScroll(); }, { passive: true });
    },

    /** 当前距底部多少 px（正值=未到底部的距离，0=贴底） */
    distFromBottom: function () {
      var m = this.msgs;
      if (!m) return 0;
      return m.scrollHeight - m.scrollTop - m.clientHeight;
    },

    /** 是否在底部附近（容差 BOTTOM_TOLERANCE） */
    atBottom: function () {
      return this.distFromBottom() < this.BOTTOM_TOLERANCE;
    },

    /**
     * 滚动事件处理 —— 核心改动：追踪用户意图
     * - 用户向上滚超过 LOCK_THRESHOLD → 加锁（后续流式不再拉到底）
     * - 用户回到接近底部 → 解锁
     */
    onScroll: function () {
      var dist = this.distFromBottom();
      // 向上滚离底部超过阈值 → 用户想看上面的内容，加锁
      if (dist > this.LOCK_THRESHOLD) {
        this.userLocked = true;
      }
      // 回到接近底部 → 自动解锁
      if (dist < this.BOTTOM_TOLERANCE) {
        this.userLocked = false;
      }
      // 更新按钮显隐
      var atB = !this.userLocked && dist < this.BOTTOM_TOLERANCE;
      this._setScrollBtn(!atB, this.userLocked);
      var nearT = this.msgs && this.msgs.scrollTop < 90;
      this._setScrollTopBtn(!nearT);
    },

    _setScrollBtn: function (show, hasNew) {
      if (!this.scrollBtn) return;
      this.scrollBtn.classList.toggle('hidden', !show);
      this.scrollBtn.classList.toggle('has-new', !!hasNew);
    },
    _setScrollTopBtn: function (show) {
      if (!this.scrollTopBtn) return;
      this.scrollTopBtn.classList.toggle('hidden', !show);
    },

    /**
     * 智能滚动（被流式/消息插入频繁调用）：热路径合并入口。
     * - 用户已锁定 → 只亮"有新消息"按钮，绝不滚
     * - force=true → 强制解锁 + 立刻滚到底（用户动作，不等合并窗口）
     * - 其余 → 排一次 MERGE_MS 的合并窗口，到点才做跟随判断
     *
     * 为什么必须合并：`scrollHeight/clientHeight/scrollTop` 的读取会强制同步布局。流式时
     * 「每个 token 调一次」= 每个 token 一次强制回流（实测 160 帧推理里读了 648 次几何）。
     * 判定「在不在底部」这件事每 60ms 做一次，肉眼与每帧无异。
     */
    scroll: function (force) {
      if (force) { this.forceBottom(); return; }
      if (this._mergeTimer) return;          // 已排在队：窗口内后续 token 一次几何都不读
      var self = this;
      this._mergeTimer = setTimeout(function () {
        self._mergeTimer = 0;
        self.applyScroll();
      }, this.MERGE_MS);
    },

    /** 真正的跟随判定：会现读几何，因此只由合并窗口到点或收尾时刻调用。 */
    applyScroll: function () {
      // 用户已主动上翻锁定 → 绝不打扰
      if (this.userLocked) {
        this._setScrollBtn(true, true);
        return;
      }
      // 未锁定但在底部附近 → 正常跟随
      if (this.atBottom()) {
        if (this.msgs) this.msgs.scrollTop = this.msgs.scrollHeight;
        this._setScrollBtn(false, false);
      } else {
        this._setScrollBtn(true, true);
      }
    },

    /** 丢弃排队的合并窗口并立刻执行一次（本轮结束/切会话时用，避免留下 60ms 的滞后态）。 */
    flushScroll: function () {
      if (this._mergeTimer) { clearTimeout(this._mergeTimer); this._mergeTimer = 0; }
      this.applyScroll();
    },

    /** 强制滚到底部（点击按钮 / 发送消息等场景调用），同时解除用户锁定 */
    forceBottom: function () {
      this.userLocked = false;
      if (this.msgs) this.msgs.scrollTop = this.msgs.scrollHeight;
      this._setScrollBtn(false, false);
    },

    scrollToTop: function () {
      if (this.msgs) this.msgs.scrollTop = 0;
      this._setScrollTopBtn(false);
    }
  };

  // ============================================================ 发送 / 流式

  // ============================================================ 本地待发队列
  //
  // 当前 (worker,session) 有任务在跑时，用户的新输入**不出本机**：写进 localStorage，
  // 渲染成输入框上方的列表，等这一轮 done 之后再按序推给服务端。
  //
  // 为什么不再走服务端排队（/chat/stream 的 (worker,session) FIFO）：
  //  - 消息一旦离开浏览器就回不来：刷新、换标签页、断网，用户看到的「已排队」全是假的；
  //  - 「编辑 / 删除」在服务端排队上做不到（排队期间没有任何可改的本地对象）；
  //  - 「插话」要求话还在用户手上——已经 POST 出去的消息只能排在后面，插不进正在跑的那一轮。
  // 服务端的排队能力原样保留（别的入口仍在用），只是聊天发送不再依赖它。

  var CHAT_QUEUE_MAX = 200;     // 每个会话最多存 200 条，超出丢最旧的（队列是缓冲，不是存档）
  var QUEUE_RETRY_MS = 5000;    // 推送失败后的退避：状态流每 ~700ms 就会再触发一次 flush，不设退避等于死循环重投
  var _chatQueueMem = null;     // localStorage 写失败（配额 / 隐私模式）时的本次会话兜底
  var _queueFlushing = false;   // 单飞：一次只推一条，等它投递完成再推下一条
  var _queueRetryAt = 0;        // 退避截止时间戳

  /** 队列按会话分键：切员工/会话不能串台。 */
  function queueKey() {
    if (!S.worker) return '';
    return (S.worker.id || '') + '|' + (S.sessionId || '');
  }

  function readChatQueue() {
    if (_chatQueueMem) return _chatQueueMem;
    try {
      var j = JSON.parse(localStorage.getItem(LS_CHAT_QUEUE) || '{}');
      return (j && typeof j === 'object' && !Array.isArray(j)) ? j : {};
    } catch (e) { return {}; }
  }

  /** 写队列：内存兜底恒先更新，持久化失败只降级提示，绝不吞掉用户的话。 */
  function writeChatQueue(map) {
    _chatQueueMem = map;
    try {
      localStorage.setItem(LS_CHAT_QUEUE, JSON.stringify(map));
      return true;
    } catch (e) {
      toast('本地存储空间不足，待发送列表未能持久化（刷新后会丢失）', 'warn');
      return false;
    }
  }

  /** 当前会话的待发列表（返回值仅供读取；改写请走 updateQueue）。 */
  function currentQueue() {
    var k = queueKey();
    if (!k) return [];
    var list = readChatQueue()[k];
    return Array.isArray(list) ? list : [];
  }

  function findQueueItem(id) {
    var list = currentQueue();
    for (var i = 0; i < list.length; i++) if (list[i].id === id) return list[i];
    return null;
  }

  /** fn(list) → 新列表；空列表直接删键，避免 localStorage 里堆垃圾键。 */
  function updateQueue(fn) {
    var k = queueKey();
    if (!k) return;
    var map = readChatQueue();
    var next = fn(Array.isArray(map[k]) ? map[k] : []);
    if (!next || !next.length) delete map[k];
    else map[k] = next.slice(-CHAT_QUEUE_MAX);
    writeChatQueue(map);
    renderChatQueue();
  }

  /** 渲染输入框上方的待发列表。只用 textContent 落用户文本，附件内容不进 DOM。 */
  function renderChatQueue() {
    var box = $('#localQueue');
    if (!box) return;
    var list = currentQueue();
    box.innerHTML = '';
    box.hidden = list.length === 0;
    if (!list.length) return;
    box.appendChild(el('div', 'lq-head', (_stopRequested
      ? '待发送 ' + list.length + ' 条 · 已停止，暂不自动推送'
      : '待发送 ' + list.length + ' 条 · 当前任务结束后自动推送')));
    for (var i = 0; i < list.length; i++) {
      var it = list[i];
      var row = el('div', 'lq-row');
      row.setAttribute('data-qid', it.id);
      row.appendChild(el('span', 'lq-text', it.text));
      var nAtt = (it.atts && it.atts.length) || 0;
      if (nAtt) row.appendChild(el('span', 'lq-att', nAtt + ' 个附件'));
      var btns = el('div', 'lq-btns');
      var bIn = el('button', 'lq-btn lq-interject', '插话');
      bIn.type = 'button';
      bIn.setAttribute('data-qact', 'interject');
      // 插话要有「正在执行的这一轮」才有意义；带附件的消息后端插话通道不携带附件，也不能插。
      bIn.disabled = !S.busy || nAtt > 0;
      bIn.title = nAtt ? '带附件的消息不能插话，将在当前任务结束后发送'
        : (S.busy ? '插进正在执行的这一轮' : '当前没有执行中的任务');
      btns.appendChild(bIn);
      var bEd = el('button', 'lq-icon');
      bEd.type = 'button';
      bEd.innerHTML = LQ_EDIT_SVG;
      bEd.title = '编辑';
      bEd.setAttribute('data-qact', 'edit');
      btns.appendChild(bEd);
      var bDel = el('button', 'lq-icon');
      bDel.type = 'button';
      bDel.innerHTML = LQ_DEL_SVG;
      bDel.title = '删除';
      bDel.setAttribute('data-qact', 'del');
      btns.appendChild(bDel);
      row.appendChild(btns);
      box.appendChild(row);
    }
  }

  /** 点击委托：整张列表只绑一次，行怎么重渲染都不用重挂监听。 */
  function bindChatQueue() {
    var box = $('#localQueue');
    if (!box) return;
    box.addEventListener('click', function (e) {
      var btn = e.target && e.target.closest('[data-qact]');
      if (!btn || !box.contains(btn)) return;
      var row = btn.closest('.lq-row');
      var id = row && row.getAttribute('data-qid');
      if (!id) return;
      var act = btn.getAttribute('data-qact');
      if (act === 'interject') interjectQueueEntry(id);
      else if (act === 'edit') editQueueEntry(id, row);
      else if (act === 'del') removeQueueEntry(id);
    });
  }

  /** 入队（不发包）。附件整条存下来，推送时原样重建提交体。 */
  function enqueueChatQueue(text, atts) {
    updateQueue(function (cur) {
      return cur.concat([{
        id: 'q' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8),
        workerId: S.worker.id,
        sessionId: S.sessionId || '',
        text: text,
        atts: atts || [],
        createdAt: Date.now()
      }]);
    });
  }

  function removeQueueEntry(id) {
    updateQueue(function (cur) {
      return cur.filter(function (it) { return it.id !== id; });
    });
  }

  /** 行内编辑：就地把文本换成输入框，Enter/失焦提交，Esc 放弃。 */
  function editQueueEntry(id, row) {
    var item = findQueueItem(id);
    var txt = row && row.querySelector('.lq-text');
    if (!item || !txt) return;
    var inp = el('input', 'lq-input');
    inp.value = item.text;
    txt.replaceWith(inp);
    inp.focus();
    inp.select();
    var settled = false;
    function commit() {
      if (settled) return;
      settled = true;
      var v = (inp.value || '').trim();
      if (!v) { removeQueueEntry(id); return; }
      if (v === item.text) { renderChatQueue(); return; }
      updateQueue(function (cur) {
        return cur.map(function (it) { return it.id === id ? Object.assign({}, it, { text: v }) : it; });
      });
    }
    function cancel() {
      if (settled) return;
      settled = true;
      renderChatQueue();
    }
    inp.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); commit(); }
      else if (e.key === 'Escape') { e.preventDefault(); cancel(); }
      e.stopPropagation();   // 别冒到文档级监听（Esc 关面板 / Enter 发送）
    });
    inp.addEventListener('blur', commit);
  }

  /** 「插话」：把队列里这句话送进**正在执行的这一轮**（下一次模型生成），而不是排在后面。 */
  function interjectQueueEntry(id) {
    var item = findQueueItem(id);
    if (!item) return;
    api('POST', API + '/' + S.worker.id + '/chat/interject', {
      message: item.text, sessionId: S.sessionId || ''
    }).then(function () {
      removeQueueEntry(id);
      toast('已插话到当前任务', 'ok');
    }).catch(function (e) {
      // 点下去的这一刻任务刚好收尾：后端回 409「没有在飞任务」。用户要的是「这句话生效」，
      // 那就当普通消息发出去——留在队列里等自动推送反而更慢。
      if (e && e.code === 'NOT_RUNNING') {
        removeQueueEntry(id);
        deliver(item.text, item.atts);
        return;
      }
      toast('插话失败：' + (e && e.message ? e.message : '未知错误'), 'err');
    });
  }

  /** 延后一拍再推：setBusy(false) 的调用栈还在收尾，当场投递会把两轮搅在一起。 */
  function scheduleQueueFlush() { setTimeout(flushChatQueue, 0); }

  /**
   * 服务端任务列表为准的推送判定：这一轮还在 running、或服务端仍排着 pending，就不推，
   * 免得刷新/切会话时把话投进一个正在执行的会话。
   */
  function maybeFlushChatQueue(list) {
    var tasks = list || [];
    for (var i = 0; i < tasks.length; i++) {
      var st = tasks[i] && tasks[i].status;
      if (st === 'running' || st === 'pending') return;
    }
    flushChatQueue();
  }

  /**
   * 空闲时把本地队列按序推一条给服务端。
   * 一次只推一条：submitStreaming 只负责投递（POST 立刻返回），真正的产出由 tail 帧驱动，
   * 下一条要等这一轮 done → setBusy(false) → 再回到这里，所以这里不写循环。
   */
  function flushChatQueue() {
    if (_queueFlushing || !S.worker) return;
    if (_stopRequested) return;               // 用户点了停止：不再自动往下推
    if (S.busy || (S.pending || 0) > 0) return;
    if (Date.now() < _queueRetryAt) return;   // 上次投递失败的退避窗口
    var list = currentQueue();
    if (!list.length) return;
    var item = list[0];
    _queueFlushing = true;
    updateQueue(function (cur) { return cur.slice(1); });
    deliver(item.text, item.atts).then(function (ok) {
      _queueFlushing = false;
      if (ok === false) {
        // 没送到服务端：放回队首，列表里看得见，用户仍可手动处理（编辑后重发 / 删除）。
        updateQueue(function (cur) { return [item].concat(cur); });
        _queueRetryAt = Date.now() + QUEUE_RETRY_MS;
        toast('发送失败，消息已留在待发送列表', 'err');
        return;
      }
      flushChatQueue();  // 同步路径（submitSync）此时已跑完并回到空闲，接着推下一条
    });
  }

  /** 由文本 + 附件构造提交体（发送、队列推送、插话回落共用，避免两处口径漂移）。 */
  function buildPayload(text, atts) {
    var payload = { message: text, sessionId: S.sessionId || '' };
    var list = atts || [];
    if (list.length) {
      // 通用文件附件：文本类带 content，交给后端注入到用户正文
      payload.attachments = list.map(function (a) {
        var o = { id: a.id, url: a.url, name: a.name, mime: a.mime, size: a.size, kind: a.kind };
        if (a.content != null) o.content = a.content;
        return o;
      });
      // 视觉模型：图片仍走 images 多模态通道（保持现有逻辑）
      var imgs = list.filter(function (a) { return a.kind === 'image'; });
      if (imgs.length) payload.images = imgs.map(function (a) { return { id: a.id, url: a.url, name: a.name, mime: a.mime }; });
    }
    return payload;
  }

  /** 交付一条消息：本地立即画用户气泡 + 按流式偏好投递。返回「是否送到服务端」的 Promise。 */
  function deliver(text, atts) {
    renderUserMessageLocal({
      role: 'user',
      content: text,
      images: (atts || []).filter(function (a) { return a.kind === 'image'; })
        .map(function (a) { return { url: a.url, name: a.name }; }),
      attachments: (atts || []).filter(function (a) { return a.kind !== 'image'; })
        .map(function (a) { return { url: a.url, name: a.name, mime: a.mime, kind: a.kind }; }),
      createdAt: Date.now()
    });
    return dispatchPayload(buildPayload(text, atts));
  }

  /** 把提交体送出去：按 worker 的流式偏好走同步 /chat 或流式 /chat/stream。 */
  function dispatchPayload(payload) {
    // 保留提交参数：一旦发生竖线乱码等渲染异常，可据此复现或调试。
    S._lastSubmitParams = JSON.parse(JSON.stringify(payload));
    S._lastSubmitParams.submittedAt = Date.now();
    if (!getWorkerStreamPref(S.worker && S.worker.id)) return submitSync(payload);
    return submitStreaming(payload);
  }

  /** 本地立即渲染用户提交信息（正常流程：点击发送即显示，无去重，不由服务端决定时机）。 */
  function renderUserMessageLocal(m) {
    if (!m || (!m.content && !(m.images && m.images.length) && !(m.attachments && m.attachments.length))) return; // 不渲染空气泡
    var wrap = renderMessage(m);
    wrap.classList.add('msg-submit');
    wrap.setAttribute('data-kind', 'submit');
    $('#chatBody').appendChild(wrap);
    S.live = null;           // 用户消息自成一笔，不并入助手 live 气泡
    // 记住本次本地提交，以便在 reset→history 周期中恢复（防止服务端帧清空后丢失）
    S._pendingSubmit = { content: m.content, images: m.images, attachments: m.attachments, createdAt: m.createdAt, sessionId: S.sessionId };
    ChatScroll.scroll();
  }

