  // ============================================================ Function Graph · 节点属性窗体
  // 2026-11-12 用户裁定：「取消属性面板，把属性都放到节点上。点击可以弹出一个窗体编辑对应属性。」
  //
  // 落地口径：① 右栏 .fg-right 整块删掉，画布吃满中栏；② 节点卡正文由原来的一行摘要换成
  // 逐条属性（工具/函数＝每个声明入参，LLM＝五个字段，条件＝三个字段，入口＝入口文本）；
  // ③ 点节点卡上的「✎ 点击编辑属性」才开一扇 fgDialog 窗体（2026-11-22 裁定），
  //    卡片其余位置是拖拽热区，单击只选中高亮、绝不弹窗；窗体里只放 #fgIns（原检视器表单）。
  // ④ 2026-11-22 用户裁定「点运行不该弹窗体」：#fgRun 从弹窗里拿掉，常驻在主面板的
  //    #fgRunDock 结果坞；主片那些 getElementById('fgRun') 因此一行都不用动，只是宿主换了。
  //
  // ⚠ 唯一实例：#fgIns 全页只能有一份，所以同一时刻只认一扇 FG 属性弹窗（fgNodeDlg）。
  //   切节点复用同一扇窗（换标题 + 重绘表单），点「运行测试」先收窗再展开结果坞。
  //   wfDialog 的 × / 遮罩点击会直接 remove overlay，故 fgActiveNodeDialog 每次都回读 isConnected，
  //   顺手摘掉 Esc 捕获监听；否则关窗后再按 Esc 会把背后的工作台标签一起带走。
  // ⚠ 本片按文件名排在主片之前，只定义函数与常量、加载期不执行；主片底部 fgBindGlobal()
  //   与 fgNodeHtml() 调用这里的函数靠函数提升照常拿到。

  var FG_NODE_PROP_MAX = 8;   // 节点卡最多列几行属性：再多就收成「…还有 N 项」，全部值仍在窗体里。
  var fgNodeDlg = null;

  /** 这枚节点要在卡上展示的属性：统一成 [键, 值] 数组，值允许空。 */
  function fgNodePropRows(n) {
    if (n.kind === 'input') return [['入口文本', n.value]];
    if (n.kind === 'output') return [];
    if (n.kind === 'llm') return [
      ['系统角色', n.system], ['提示词', n.prompt], ['模型 ID', n.modelId],
      ['温度', n.temperature], ['max tokens', n.maxTokens]
    ];
    if (n.kind === 'condition') return [
      ['取值字段', n.field], ['运算符', n.op], ['比较值', n.value]
    ];
    var names = fgNodeParams(n) || [];
    return names.map(function (p) {
      return [p, n.params && n.params[p] != null ? n.params[p] : '${upstream}'];
    });
  }
  /** esc() 只转 & < >；放进双引号属性还得再转引号，否则用户值里的 " 会把 title 截断。 */
  function fgNodeAttr(s) { return esc(s).replace(/"/g, '&quot;').replace(/'/g, '&#39;'); }
  /** 节点卡正文：属性逐条列出 + 一行「点击编辑属性」的入口提示。 */
  function fgNodeBodyHtml(n) {
    var rows = fgNodePropRows(n);
    var headRow = (n.kind === 'tool' || n.kind === 'func')
      ? '<div class="fg-nprop"><span class="fg-nprop-k">工具</span><span class="fg-nprop-v" title="' +
        fgNodeAttr(n.ref || '') + '">' + esc(n.ref || '') + '</span></div>' : '';
    var html = rows.slice(0, FG_NODE_PROP_MAX).map(function (r) {
      var text = String(r[1] == null ? '' : r[1]).replace(/\s+/g, ' ').trim();
      var short = text.length > 24 ? text.slice(0, 24) + '…' : text;
      return '<div class="fg-nprop"><span class="fg-nprop-k" title="' + fgNodeAttr(r[0]) + '">' + esc(r[0]) + '</span>' +
        '<span class="fg-nprop-v' + (text ? '' : ' fg-nprop-empty') + '" title="' + fgNodeAttr(text) + '">' +
        esc(text ? short : '—') + '</span></div>';
    }).join('');
    var more = rows.length > FG_NODE_PROP_MAX
      ? '<div class="fg-nprop-more">… 还有 ' + (rows.length - FG_NODE_PROP_MAX) + ' 项</div>' : '';
    if (!rows.length) html = '<div class="fg-nstub">连接上游后显示最终产出</div>';
    return '<div class="fg-nprops">' + headRow + html + more + '</div>' +
      '<div class="fg-nedit">✎ 点击编辑属性</div>';
  }

  /* ---------- 窗体本体 ---------- */
  function fgNodeDialogBody(withForm) {
    // 2026-11-22：结果区搬到画布下方的 #fgRunDock，弹窗只留属性表单。
    // withForm=false 这条分支已无人调用（fgEnsureRunDialog 改成展开结果坞），
    // 但函数签名与测试围栏都留着，万一外部再调也只是给一句提示，不会再开第二扇空窗。
    return '<div class="fg-node-dlg">' +
      (withForm ? '<div class="fg-node-dlg-ins" id="fgIns"></div>' :
        '<div class="fg-node-dlg-empty">运行结果显示在画布下方的「运行测试 · 逐步结果」面板，不另弹窗体。</div>') +
      '</div>';
  }
  function fgSetNodeDialogTitle(cur, n) {
    var box = cur.dlg.body.closest ? cur.dlg.body.closest('.modal-box') : null;
    var head = box ? box.querySelector('.modal-head') : null;
    // wfDialog 的标题是 head 的第一个文本节点，× 是后面那枚 button。
    if (head && head.firstChild && head.firstChild.nodeType === 3) {
      head.firstChild.nodeValue = '节点属性 · ' + n.label;
    }
  }
  /** 还开着的那一扇；× / 遮罩直接 remove 掉 overlay 时也在这里把句柄与 Esc 监听收干净。 */
  function fgActiveNodeDialog() {
    if (!fgNodeDlg) return null;
    var cur = fgNodeDlg;
    if (!cur.overlay || !cur.overlay.isConnected) {
      document.removeEventListener('keydown', cur.onKey, true);
      fgNodeDlg = null;
      return null;
    }
    return cur;
  }
  /** 接住 Esc：只收这扇窗，别让 document 那句「Esc 关所有 .modal」把工作台标签一起关掉。 */
  function fgRegisterNodeDialog(d, id, withForm) {
    var overlay = d.body.closest ? d.body.closest('.dialog-overlay') : null;
    if (overlay) overlay.setAttribute('data-fg-node-dlg', '1');
    var onKey = function (e) {
      if (!overlay || !overlay.isConnected) { document.removeEventListener('keydown', onKey, true); return; }
      if (e.key !== 'Escape') return;
      e.preventDefault(); e.stopPropagation();
      document.removeEventListener('keydown', onKey, true);
      d.close(); fgNodeDlg = null;
    };
    document.addEventListener('keydown', onKey, true);
    var ok = document.createElement('button');
    ok.className = 'btn primary'; ok.type = 'button'; ok.textContent = '关闭';
    ok.addEventListener('click', function () {
      document.removeEventListener('keydown', onKey, true);
      d.close(); fgNodeDlg = null;
    });
    d.foot.appendChild(ok);
    fgNodeDlg = { dlg: d, overlay: overlay, id: id, withForm: withForm, onKey: onKey };
    return fgNodeDlg;
  }
  function fgCloseNodeDialog() {
    var cur = fgActiveNodeDialog();
    if (!cur) return;
    document.removeEventListener('keydown', cur.onKey, true);
    cur.dlg.close();
    fgNodeDlg = null;
  }
  /** 删掉的正好是窗体当前节点时收窗；删别的节点不动它。 */
  function fgCloseNodeDialogIf(id) {
    var cur = fgActiveNodeDialog();
    if (cur && cur.id === id) fgCloseNodeDialog();
  }
  /** 点「✎ 点击编辑属性」＝选中 + 弹窗编辑；已经开着就复用同一扇，切节点只换标题与表单。 */
  function fgOpenNodeDialog(id) {
    var n = fgNode(id);
    if (!n) return;
    fgState.sel = id;
    fgRenderCanvas();
    var cur = fgActiveNodeDialog();
    if (cur) {
      cur.id = id;
      if (!cur.withForm) {   // 纯运行窗被点成了属性窗：补出表单区
        var ins = document.createElement('div');
        ins.className = 'fg-node-dlg-ins'; ins.id = 'fgIns';
        var host = cur.dlg.body.querySelector('.fg-node-dlg');
        if (host) host.insertBefore(ins, host.firstChild);
        cur.withForm = true;
      }
      fgSetNodeDialogTitle(cur, n);
      fgRenderInspector();
      return;
    }
    var d = fgDialog('节点属性 · ' + n.label, 560, fgNodeDialogBody(true));
    fgRegisterNodeDialog(d, id, true);
    fgRenderInspector();
  }
  /** 结果坞本体：#fgRun 是静态 DOM（见 01i），全文只有这一份，别再动态造第二个。 */
  function fgRunDock() { return document.getElementById('fgRunDock'); }
  /** 展开画布下方的结果坞；顺手把 .fg-main 切成两行，让画布让出高度而不是被浮层盖住。
      name 沿用 fgEnsureRunDialog 是历史围栏钉着的函数名，语义已是「确保结果可见」，不再开窗。 */
  function fgEnsureRunDialog() {
    var dock = fgRunDock();
    if (!dock) return;
    var wasHidden = dock.hidden;
    dock.hidden = false;
    var main = document.querySelector('#modalFunctionGraph .fg-main');
    if (main) main.classList.add('fg-main-with-results');
    if (wasHidden) setTimeout(function () { if (typeof fgFitView === 'function') fgFitView(); }, 0);
  }
  /** 只收结果坞，不动节点属性窗；下次点运行会重新展开并保留最近一次结果。 */
  function fgRunDockHide() {
    var dock = fgRunDock();
    if (!dock) return;
    dock.hidden = true;
    var main = document.querySelector('#modalFunctionGraph .fg-main');
    if (main) main.classList.remove('fg-main-with-results');
  }
