  // ---------- 节点接口声明（输入/输出接口变量 + 连线兼容判据）----------
  //
  // 这一族数据只有一个出处：src/internal/loop/dao/node_iface.go，经
  // GET {base}/node-interfaces 下发「逐类声明 + 14×14 预计算矩阵」。前端两处都用**查表**：
  // 节点弹窗的「接口」页签读 types，拖连线读 matrix。刻意不在 JS 里再算一遍
  // 「必需输入 ⊆ 上游产出」——那会造出第二份判据，页签说的和实际拦的迟早分叉。
  //
  // 三种状态必须分得开，否则用户会把「没接口」读成「接口没问题」：
  //   - 还没拉到货：页签显式写「接口清单未加载」，不画空表；
  //   - 拉取失败：把原因原样贴出来（后端 createEdge 仍会按同一判据兜底拒绝，弹窗里那句理由就是它给的）；
  //   - 已加载：表格里每一格都来自服务端，前端不补任何自造字段。
  var _alIfaceDoc = null;
  var _alIfacePromise = null;
  var _alIfaceErr = '';

  // alLoadNodeInterfaces 拉取并缓存整份接口声明。并发调用共用同一次请求；失败不抛，
  // 只把原因留在 _alIfaceErr，由渲染处显出来（这份数据缺失不该拦住画布本身）。
  function alLoadNodeInterfaces(force) {
    if (_alIfaceDoc && !force) return Promise.resolve(_alIfaceDoc);
    if (_alIfacePromise && !force) return _alIfacePromise;
    _alIfaceErr = '';
    _alIfacePromise = api('GET', alBase() + '/node-interfaces').then(function (doc) {
      _alIfacePromise = null;
      _alIfaceDoc = (doc && doc.matrix) ? doc : null;
      if (!_alIfaceDoc) _alIfaceErr = '接口清单返回为空（没有矩阵）';
      return _alIfaceDoc;
    }).catch(function (e) {
      _alIfacePromise = null;
      _alIfaceErr = (e && e.message) || '接口清单拉取失败';
      return null;
    });
    return _alIfacePromise;
  }

  // alIfaceOf 取某一类节点的接口声明；未到货或类型没登记时返回 null。
  function alIfaceOf(type) {
    var list = (_alIfaceDoc && _alIfaceDoc.types) || [];
    for (var i = 0; i < list.length; i++) {
      if (list[i].type === type) return list[i];
    }
    return null;
  }

  // alIfaceVerdict 查「源类型 → 目标类型」能不能连。纯查表，不重算规则。
  //
  // 查不到格子（清单还没到货、或后端新增类型而这份缓存是旧的）时**放行**：
  // 落库那一头由 createEdge 调同一段 dao 判据兜底，用户看到的拒绝理由与页签同源。
  function alIfaceVerdict(fromType, toType) {
    var row = _alIfaceDoc && _alIfaceDoc.matrix ? _alIfaceDoc.matrix[fromType] : null;
    var v = row ? row[toType] : null;
    if (!v) return { ok: true, reason: '' };
    return { ok: !!v.ok, reason: v.reason || '' };
  }

  // alIfaceRow 输出一行接口格。列序与表头一一对应，缺列补空串而不是省掉 <td>
  //（省掉会让后面几列整体左移，看起来像「说明挂错了通道」）。
  function alIfaceRow(sig, withGivers) {
    var h = '<tr><td class="al-iface-name">' + esc(sig.label || sig.name)
      + '<span class="al-iface-key">' + esc(sig.name) + '</span></td>'
      + '<td>' + esc(sig.kind || '') + '</td>'
      + '<td class="al-iface-mode' + (sig.mode === '必需' ? ' al-iface-req' : '') + '">' + esc(sig.mode || '') + '</td>'
      + '<td>' + esc(sig.note || '') + '</td>';
    if (withGivers) {
      var gs = sig.producers || [];
      h += '<td>' + (gs.length
        ? '<span class="al-iface-giver">' + esc(alJoinCn(gs)) + '</span>'
        : '<span class="al-iface-none">没有任何节点写入</span>') + '</td>';
    }
    h += '<td class="al-iface-code">' + esc(sig.codeRef || '') + '</td></tr>';
    return h;
  }

  // alJoinCn 用顿号串起来（后端理由里也是这个分隔，两处读起来该像一个声音）。
  function alJoinCn(xs) { return (xs || []).join('、'); }

  // alIfaceTable 一张接口表；空表必须说一句为什么空，而不是留一块空白。
  function alIfaceTable(title, cols, rowsHtml, emptyText) {
    var h = '<div class="al-help-sec"><div class="al-help-sec-title">' + esc(title) + '</div>'
      + '<div class="al-help-sec-body">';
    if (!rowsHtml) return h + '<div class="al-iface-none">' + esc(emptyText) + '</div></div></div>';
    h += '<table class="al-iface-table"><thead><tr>';
    (cols || []).forEach(function (c) { h += '<th>' + esc(c) + '</th>'; });
    h += '</tr></thead><tbody>' + rowsHtml + '</tbody></table></div></div>';
    return h;
  }

  // alIfaceChips 「可接的上游 / 可接的下游」两串芯片。名字直接取服务端下发的 label，
  // 与画布卡片同一套称呼（这一族的中文文案只有一处主人，见 dao/node_iface.go）。
  function alIfaceChips(title, list) {
    var h = '<div class="al-help-sec"><div class="al-help-sec-title">' + esc(title) + '</div><div class="al-help-sec-body">';
    if (!list || !list.length) return h + '<div class="al-iface-none">没有可接的类型。</div></div></div>';
    h += (list || []).map(function (t) {
      var it = alIfaceOf(t);
      return '<span class="al-iface-chip">' + esc(it ? it.label : alNodeLabel(t)) + '</span>';
    }).join('');
    return h + '</div></div>';
  }

  // alNodeIfaceHtml 「接口」页签正文：小结 + 输入表 + 输出表 + 可接上下游。
  function alNodeIfaceHtml(type) {
    if (!_alIfaceDoc) {
      return '<div class="al-iface-warn">接口清单未加载' + (_alIfaceErr ? '：' + esc(_alIfaceErr) : '')
        + '。这一格不做猜测——连线仍会在保存时被后端按同一份判据校验。</div>';
    }
    var iface = alIfaceOf(type);
    if (!iface) {
      return '<div class="al-iface-warn">类型「' + esc(alNodeLabel(type)) + '」没有登记接口声明'
        + '（多半是已退役的旧节点残留在画布上）。这种类型的连线判据一律放行。</div>';
    }
    var ins = (iface.inputs || []).map(function (s) { return alIfaceRow(s, true); }).join('');
    var outs = (iface.outputs || []).map(function (s) { return alIfaceRow(s, false); }).join('');
    var h = '<div class="al-iface">'
      + '<div class="al-help-desc">' + esc(iface.summary || '') + '</div>'
      + alIfaceTable('输入接口（上游要递给它什么）',
        ['接口变量', '类型', '取用', '这一格在本节点怎么用', '谁能写入', '读取点'], ins,
        '本节点不要求上游给出任何通道，接在任何产出之后都可以。')
      + alIfaceTable('输出接口（它递给下游什么）',
        ['接口变量', '类型', '写入还是透传', '产出的是什么', '写入点'], outs,
        '本节点不往任何通道里放东西。')
      + alIfaceChips('可以接在哪些节点之后', iface.upstreamOk)
      + alIfaceChips('可以接哪些节点', iface.downstreamOk)
      + '</div>';
    return h;
  }

  // alRenderNodeIface 把接口页书写进容器；清单还没到货时先占位、到货后自己补画一次。
  // 少了这第二次，用户第一次打开节点弹窗就会永久停在「未加载」——而数据其实几毫秒前就在路上。
  function alRenderNodeIface(el, type) {
    if (!el) return;
    el.innerHTML = alNodeIfaceHtml(type);
    if (_alIfaceDoc) return;
    alLoadNodeInterfaces().then(function (doc) {
      // el.parentNode 而非 el.isConnected：弹窗已被关掉时这一格不该再往里写。
      if (doc && el.parentNode) el.innerHTML = alNodeIfaceHtml(type);
    });
  }
