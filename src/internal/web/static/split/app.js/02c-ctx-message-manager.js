  // ============================================================ 上下文消息管理（编辑 / 移出 / 彻底删除 / 新增 / 多选批量）
  //
  // 用量面板「上下文消息」按钮那一族。管理的对象是**当前在上下文里**的行（messages.in_context=1）：
  //   - 编辑原文：tokens 由后端按统一口径重算，读数同批换（面板数字跟着动，否则就是假按钮）；
  //   - 移出：软移出（in_context 1→0，行不删、聊天记录照旧），之后在「压缩前后对比」里可逐条放回；
  //   - 彻底删除：真 DELETE，不可逆 —— 界面侧两段式确认（先点出「确认删除？」再点一次），
  //     请求体必须带 confirm=true，缺了服务端直接拒；
  //   - 多选批量：勾上几条后走同一个「移出 / 彻底删除」出口，请求体带 ids（服务端同一批删、只换一次读数）。
  //     批量删除同样是两段式，且与单行武装态**互斥**：同时亮出两枚「确认删除？」的状态机没有意义，
  //     也让人分不清点的是哪一枚（e2e 靠 .cmm-del-armed 唯一性定位，这里也是同一条纪律）；
//   - 清空空正文：一键把**正文为空或只有空白**的行送进同一个「彻底删除」出口（2026-10-13 用户裁定）。
//     五枚批量动作里只有这一枚与下面那枚「去首尾空白」不看勾选：判据是 `content.trim()===''` 一条，
//     有字的行一条都不许动
//     （空白行留在上下文里只占 token，删掉没有信息损失，所以走不可逆那一支而不是软移出）。
//     同样两段式确认，且与另外两枚武装态互斥 —— 三枚共用一根 cmmArmBatch。
//   - 去首尾空白：一键把每条正文**首尾**的空格与空行去掉（2026-10-13 用户裁定）。与上一枚同一种点名法
//     （按内容判、不看勾选），但走的是编辑那一路：只改 content 与 tokens，一条行都不删，所以不需要
//     两段式确认。整行都是空白的刻意排除 —— 去空它等于凭空造一条空正文行，那是「清空空正文」的活。
//     一次请求改完整表（逐行发就是 N 次重读 + N 次换读数，中途失败会留下半新半旧）。
//   - 新增：一条自定义上下文行（user / assistant / system），不产生聊天气泡 ——
//     这一族管的是「模型看到什么」，要「发言」走聊天输入框。
//     表单收在**二级弹出框**里（2026-10-09 用户裁定）：主弹窗是「看与管」的清单，
//     常驻一条新增栏等于让每次打开都先路过一个用不上的表单；头部「新增」点出小窗，
//     提交即收口，结果（成功 toast / blocked 文案）落回主弹窗副标题。
//   - 导出：头部「导出」把当前清单逐条写成一份 .txt 下载（编号 / seq / 角色 / tokens / 原文），
//     导出的是「此刻在上下文里的名单」快照 —— 不含已移出的行（那些归压缩前后对比那一族管）。
  //
  // 视图是一根**时间线**（编号圆点 + 贯穿竖线），不是一摞卡片：这一族的序就是 seq，
  // 卡片墙把这个信息藏进了 y 轴。行内因此不再重复画卡片边框，边框只在「选中 / 正在编辑」
  // 这两种需要看见的状态下才出现 —— 装饰性边框与状态性边框混在一起时，状态就看不见了。
  //
  // 与压缩前后对比那一族的分界：那边管「已移出的行」（可放回），这边管「还在上下文里的行」。
  // 两族各管各的清单，别在界面上互相越界。
  //
  // 四条口径抄自 02b（改之前先读）：
  //   1. 只在打开 / 操作后重读一次，不参与用量面板那 1.5s 的轮询 —— 敢带整段原文正因为没人按秒问它；
  //   2. 所有写操作回包里 changed=0 时必须把 blockedText 摆到副标题上，不静默；
  //   3. 运行中也能改（2026-10-08 用户裁定「立即生效」）：入口不随 S.busy 禁用，服务端也不判
  //      运行中 —— 改的是「哪几条进上下文」，每回合重新查库组装，所以从本轮后续回合起生效；
  //   4. 操作成功后 loadCtxUsage() 必须重拉：动了上下文组成，面板读数就变了。

  var cmmEls = null;       // 弹窗壳子（惰性建）
  var cmmBusy = false;     // 在飞标记：列表重读与四个写操作共用，防连点出两次落库
  var cmmRows = [];        // 当前清单（按 id 取行）
  var cmmEditingId = '';   // 正在就地编辑的行 id（空 = 无）
  var cmmArmId = '';       // 处于「确认删除？」武装态的行 id
  var cmmArmBatch = '';    // 处于「确认删除？」武装态的**批量**按钮：'' / 'del'（彻底删除选中）/ 'empty'（清空空正文）。
                           // 三枚武装态（单行 cmmArmId + 这两枚）共用一根，同一时刻只许亮出一枚「确认删除？」。
  var cmmArmTimer = null;  // 武装态自动解除（4s 不点就回「彻底删除」）
  var cmmSel = {};         // 勾选的行 id → true。每次重读清单都清空（名单换了，选中态跟着换）
  var cmmExpanded = {};   // 展开的行 id → true。**默认全部折叠（简洁模式，2026-10-09 用户裁定）**：
                          // 清单长的时候一摞全文等于让人滚不完，先给一行 meta，点开才看正文。
                          // 按 id 记，重画/重读都不丢；关弹窗才清。编辑中的行强制展开（textarea
                          // 里的输入不能被折叠藏掉），保存/取消后回到默认折叠。

  function cmmShell() {
    if (cmmEls) return cmmEls;
    var root = document.createElement('div');
    root.className = 'modal region';
    root.id = 'ctxMsgsModal';
    root.hidden = true;
    root.innerHTML =
      '<div class="modal-box">' +
      '<div class="modal-head qp-head"><span class="qp-title">上下文消息管理</span>' +
      '<span class="cmm-sub"></span><span class="spacer"></span>' +
      '<button type="button" class="btn tiny cmm-head-add">新增</button>' +
      '<button type="button" class="btn tiny cmm-head-export">导出</button>' +
      '<button type="button" class="qp-close" data-close title="关闭（Esc）" aria-label="关闭">' + QP_CLOSE_SVG + '</button>' +
      '</div>' +
      '<div class="modal-body">' +
      '<div class="mowen-content">' +
      '<div class="cmm-hint">行默认收起（简洁模式），点行或 caret 展开正文，点时间线圆点勾选该行。编辑与移出只影响模型上下文；「移出」的行可在压缩前后对比里放回；「彻底删除」不可逆。勾选多条可批量移出 / 批量删除。「清空空正文」不看勾选，只删正文为空或全是空白的行；「去首尾空白」也不看勾选，只把每条正文首尾的空格与空行去掉，正文中间一字不动、一条行都不删。本轮运行中改也立即生效，从本轮后续回合起模型看到的就是新名单。</div>' +
      '<div class="cmm-list"></div>' +
      '<div class="cmm-sel-bar">' +
      '<label class="cmm-sel-all-lab"><input type="checkbox" class="cmm-sel-all">全选</label>' +
      '<span class="cmm-sel-info">未选中</span>' +
      '<span class="cmm-sel-gap"></span>' +
      '<button type="button" class="btn tiny cmm-sel-trim" title="只去每条正文首尾的空格与空行，正文中间一字不动；整行都是空白的不在这里处理（走「清空空正文」）">去首尾空白</button>' +
      '<button type="button" class="btn tiny cmm-sel-clear">清空选择</button>' +
      '<button type="button" class="btn tiny cmm-sel-remove">移出选中</button>' +
      '<button type="button" class="btn tiny cmm-sel-del">彻底删除选中</button>' +
      '<button type="button" class="btn tiny cmm-sel-empty" title="不可逆：只删正文为空或全是空白的行，有正文的一条都不动">清空空正文</button>' +
      '</div>' +
      '</div>' +
      '</div>' +
      '</div>';
    // 覆盖区的宿主是 section.layout，不是 body：grid-column: 2 / -1 只有当它是那块网格的子节点才落得下
    // （挂回 body 下面那三条几何静默失效，HTML 看起来一模一样）。
    $('.layout').appendChild(root);
    // 建壳发生在首次点开，bindModals 那批监听早在启动时就绑完了，所以这张自己接上同一条出口：
    // closest 往上走到带 data-close 的钮，与 bindModals 里那条逐字对齐。
    root.addEventListener('click', function (e) {
      if (e.target === root) { cmmClose(); return; }
      if (e.target.closest && e.target.closest('[data-close]')) cmmClose();
    });
    document.addEventListener('keydown', function (e) {
      // Escape 分层：新增小窗开着先关小窗，主弹窗不动 —— 两层同关会把「正填到一半」的输入整个带走。
      // 主弹窗现在是 .modal 家族，bindModals 那条「Esc 把 .modal 一次全关」挂在 document 的**冒泡**阶段，
      // 分层只能在**捕获**阶段截住它（口径同 #ctxCompactionModal / #cmmAddModal 那两层）。
      if (e.key !== 'Escape') return;
      if (cmmAddEls && cmmAddEls.root.classList.contains('active')) {
        e.preventDefault(); e.stopPropagation(); cmmAddClose(); return;
      }
      if (root.hidden) return;
      e.preventDefault(); e.stopPropagation();
      cmmClose();
    }, true);
    root.querySelector('.cmm-head-add').addEventListener('click', function () { cmmAddOpen(); });
    root.querySelector('.cmm-head-export').addEventListener('click', function () { cmmExport(); });
    root.querySelector('.cmm-sel-all').addEventListener('change', function () {
      cmmSetAllSel(root.querySelector('.cmm-sel-all').checked);
    });
    root.querySelector('.cmm-sel-clear').addEventListener('click', function () { cmmClearSel(); });
    root.querySelector('.cmm-sel-trim').addEventListener('click', function () { cmmTrimSpaces(); });
    root.querySelector('.cmm-sel-remove').addEventListener('click', function () { cmmSelRemove(); });
    root.querySelector('.cmm-sel-del').addEventListener('click', function () { cmmSelDelete(); });
    root.querySelector('.cmm-sel-empty').addEventListener('click', function () { cmmSelDeleteEmpty(); });
    cmmEls = {
      root: root,
      sub: root.querySelector('.cmm-sub'),
      list: root.querySelector('.cmm-list'),
      selAll: root.querySelector('.cmm-sel-all'),
      selInfo: root.querySelector('.cmm-sel-info'),
      selTrim: root.querySelector('.cmm-sel-trim'),
      selClear: root.querySelector('.cmm-sel-clear'),
      selRemove: root.querySelector('.cmm-sel-remove'),
      selDel: root.querySelector('.cmm-sel-del'),
      selEmpty: root.querySelector('.cmm-sel-empty')
    };
    return cmmEls;
  }

  // ── 新增小窗（二级弹出框，2026-10-09 用户裁定）：壳子与主弹窗分开惰性建，叠在其上（z-index 更高）──
  var cmmAddEls = null;

  function cmmAddShell() {
    if (cmmAddEls) return cmmAddEls;
    var root = document.createElement('div');
    root.className = 'cmm-add-modal';
    root.id = 'cmmAddModal';
    root.innerHTML =
      '<div class="cmm-add-modal-box">' +
      '<div class="cmm-add-modal-head"><span class="cmm-add-modal-title">新增上下文消息</span>' +
      '<span class="cmm-add-modal-close" title="关闭">✕</span></div>' +
      '<div class="cmm-add-modal-body">' +
      '<div class="cmm-add-bar">' +
      '<select class="cmm-add-role" title="新消息的角色">' +
      '<option value="user">user</option><option value="assistant">assistant</option><option value="system">system</option>' +
      '</select>' +
      '<textarea class="cmm-add-text" rows="4" placeholder="新增一条上下文消息（不产生聊天气泡，下一轮提交起模型可见）"></textarea>' +
      '</div>' +
      '<div class="cmm-add-modal-foot">' +
      '<span class="cmm-add-sub"></span>' +
      '<span class="cmm-add-foot-gap"></span>' +
      '<button type="button" class="btn tiny cmm-add-cancel">取消</button>' +
      '<button type="button" class="btn tiny primary cmm-add-btn">新增</button>' +
      '</div>' +
      '</div>' +
      '</div>';
    document.body.appendChild(root);
    root.querySelector('.cmm-add-modal-close').addEventListener('click', function () { cmmAddClose(); });
    root.querySelector('.cmm-add-cancel').addEventListener('click', function () { cmmAddClose(); });
    root.querySelector('.cmm-add-btn').addEventListener('click', function () { cmmAdd(); });
    // 点遮罩 = 取消：小窗里只有一件事，点外面收掉比摆一枚「确定要关吗」轻。
    root.addEventListener('click', function (e) { if (e.target === root) cmmAddClose(); });
    cmmAddEls = {
      root: root,
      sub: root.querySelector('.cmm-add-sub'),
      addRole: root.querySelector('.cmm-add-role'),
      addText: root.querySelector('.cmm-add-text')
    };
    return cmmAddEls;
  }

  function cmmAddOpen() {
    var s = cmmAddShell();
    s.addText.value = '';
    s.sub.textContent = '';
    s.root.classList.add('active');
    // 渲染完再聚焦：textarea 在 display:none 的容器里 focus() 是空操作
    setTimeout(function () { try { s.addText.focus(); } catch (e) {} }, 0);
  }

  function cmmAddClose() {
    if (!cmmAddEls) return;
    cmmAddEls.root.classList.remove('active');
  }

  function cmmClose() {
    var s = cmmShell();
    cmmAddClose();   // 主弹窗收掉时小窗不留孤儿：两层一起关
    s.root.hidden = true;
    s.list.innerHTML = '';
    cmmRows = [];
    cmmEditingId = '';
    cmmExpanded = {};
    cmmClearSel();
    cmmDisarm();
    s.sub.textContent = '';
  }

  function cmmDisarm() {
    cmmArmId = '';
    cmmArmBatch = '';
    if (cmmArmTimer) { clearTimeout(cmmArmTimer); cmmArmTimer = null; }
  }

  /** 打开弹窗并读一次清单。之后的重画只发生在每个写操作回包之后（口径 1）。 */
  function openCtxMessagesDialog() {
    if (!S.worker || cmmBusy) return;
    var s = cmmShell();
    cmmBusy = true;
    // 每次读都是一份新名单：旧的勾选按 id 也未必还在，整批清掉比逐条对齐更好解释。
    cmmClearSel();
    cmmDisarm();
    s.sub.textContent = '正在读取…';
    s.list.innerHTML = '';
    s.root.hidden = false;
    api('GET', API + '/' + S.worker.id + '/context-messages?sessionId=' + encodeURIComponent(S.sessionId || ''))
      .then(function (d) {
        cmmBusy = false;
        cmmRows = (d && d.items) || [];
        cmmRender();
      }, function (e) {
        cmmBusy = false;
        s.sub.textContent = (e && e.message) || '读不出上下文消息。';
      });
  }

  /** 写操作统一出口：回包 changed>0 → 重读清单 + 面板读数；=0 → blockedText 上副标题，不重读。 */
  function cmmAct(method, path, body, doing) {
    if (!S.worker || cmmBusy) return;
    cmmBusy = true;
    var s = cmmShell();
    s.sub.textContent = doing;
    api(method, API + '/' + S.worker.id + path, body).then(function (r) {
      cmmBusy = false;
      if (r && (r.changed || 0) > 0) {
        toast('已生效 · 上下文现有 ' + (r.kept || 0) + ' 条 · 估算 '
          + fmtChars(r.estBefore || 0) + '→' + fmtChars(r.estAfter || 0) + ' tokens', 'ok');
        loadCtxUsage().catch(function () {});
        openCtxMessagesDialog();
      } else {
        cmmEditingId = '';
        cmmDisarm();
        s.sub.textContent = (r && (r.blockedText || r.blocked)) || '没有改动任何记录';
        cmmRender(); // 解除编辑/武装态，列表本身没变
      }
    }, function (e) {
      cmmBusy = false;
      s.sub.textContent = (e && e.message) || '操作失败。';
      cmmRender();
    });
  }

  function cmmAdd() {
    var s = cmmAddShell();
    var role = s.addRole.value || 'user';
    var content = String(s.addText.value || '').trim();
    if (!content) { s.sub.textContent = '先写点什么再新增。'; return; }
    cmmAddClose();   // 提交即收口：进度与结果（成功 toast / blocked 文案）都落回主弹窗副标题
    cmmAct('POST', '/context-message-add', { sessionId: S.sessionId || '', role: role, content: content }, '正在新增…');
  }

  // ── 导出：把当前清单逐条写成一份 .txt 下载（Blob + a[download]，纯前端、不过服务端）──

  function cmmNowText() {
    var d = new Date();
    function p(n) { return n < 10 ? '0' + n : '' + n; }
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate())
      + ' ' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }

  /** 导出文本：头部元信息一行 + 每条「[编号] 元数据 + 原文」，与界面时间线同序（seq 升序）。 */
  function cmmExportText() {
    var tokens = 0;
    cmmRows.forEach(function (m) { tokens += Number(m.tokens) || 0; });
    var lines = [
      '上下文消息导出',
      'worker: ' + (S.worker && S.worker.id ? S.worker.id : '—') + ' · 会话: ' + (S.sessionId || '—'),
      '共 ' + cmmRows.length + ' 条 · 约 ' + fmtChars(tokens) + ' tokens',
      '导出时间: ' + cmmNowText(),
      ''
    ];
    cmmRows.forEach(function (m, i) {
      lines.push('[' + cmmNo(i) + '] #' + (m.seq != null ? m.seq : '—') + ' · ' + (m.role || '—')
        + ' · ' + fmtChars(Number(m.tokens) || 0) + ' t · ' + String(m.content || '').length + ' 字');
      lines.push(m.content || '（这条消息没有正文）');
      lines.push('');
    });
    return lines.join('\n');
  }

  function cmmExport() {
    if (!cmmRows.length) { cmmShell().sub.textContent = '清单是空的，没有可导出的内容。'; return; }
    var blob = new Blob([cmmExportText()], { type: 'text/plain;charset=utf-8' });
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url;
    a.download = 'context-messages-' + (S.sessionId || 'session') + '-' + cmmNowText().replace(/[-: ]/g, '') + '.txt';
    document.body.appendChild(a);
    a.click();
    setTimeout(function () {
      URL.revokeObjectURL(url);
      if (a.parentNode) a.parentNode.removeChild(a);
    }, 0);
    toast('已导出 ' + cmmRows.length + ' 条到文本文件。', 'ok');
  }

  // ── 多选：勾选集合是「当前清单 ∪ 勾选」的交集，所有动作都按 cmmRows 的顺序取 id ──

  /** 选中条的 id，按清单顺序（= seq 升序）返回。顺序稳定，服务端回包里的条数才对得上界面。 */
  function cmmSelIDs() {
    var out = [];
    cmmRows.forEach(function (m) {
      if (m && m.id && cmmSel[m.id]) out.push(m.id);
    });
    return out;
  }

  /** 点一下「全选」= 把当前清单整批勾上 / 整批取消。 */
  function cmmSetAllSel(on) {
    cmmSel = {};
    if (on) {
      cmmRows.forEach(function (m) { if (m && m.id) cmmSel[m.id] = true; });
    }
    cmmRender();
  }

  function cmmClearSel() {
    cmmSel = {};
    var s = cmmShell();
    s.list.querySelectorAll('.cmm-check').forEach(function (cb) { cb.checked = false; });
    cmmSyncSelBar();
  }

  /**
   * 刷新选择条：读数 + 五个批量按钮的可用态 + 全选框的三态 + 两枚删除那两枚的武装态文案。
   * 只动这一条，不整表重画 —— 重画会把正在编辑的行（textarea 里的输入）冲掉。
   *
   * 武装态的画法刻意与单行那枚分开（cmm-sel-armed 而非 cmm-del-armed）：单行那枚永远长在
   * `.cmm-row` 里，批量这两枚长在选择条上，两枚用同一个类名时「谁是当前那枚」就只能靠位置猜。
   * 「清空空正文」与「去首尾空白」不在这条尺子上：它们点名的永远是清单里现推出来的那几行，跟勾选无关。
   */
  function cmmSyncSelBar() {
    var s = cmmShell();
    var n = cmmSelIDs().length;
    var empties = cmmEmptyIDs();
    s.selInfo.textContent = n ? '已选 ' + n + ' 条' : '未选中';
    s.selAll.checked = n > 0 && n === cmmRows.length;
    s.selAll.indeterminate = n > 0 && n < cmmRows.length;
    s.selClear.disabled = n === 0;
    s.selTrim.disabled = cmmTrimmableIDs().length === 0;
    s.selRemove.disabled = n === 0;
    s.selDel.disabled = n === 0;
    s.selDel.textContent = cmmArmBatch === 'del' ? '确认删除选中的 ' + n + ' 条？' : '彻底删除选中';
    s.selDel.classList.toggle('cmm-sel-armed', cmmArmBatch === 'del');
    s.selEmpty.disabled = empties.length === 0;
    s.selEmpty.textContent = cmmArmBatch === 'empty'
      ? '确认删除 ' + empties.length + ' 条空正文？' : '清空空正文';
    s.selEmpty.classList.toggle('cmm-sel-armed', cmmArmBatch === 'empty');
  }

  /** 批量移出：一次点名所有勾选的行（服务端同一把尺，回包 changed 是真正移出的条数）。 */
  function cmmSelRemove() {
    var ids = cmmSelIDs();
    if (!ids.length) { cmmShell().sub.textContent = '先勾选要移出的消息。'; return; }
    cmmAct('POST', '/context-message-remove', { sessionId: S.sessionId || '', ids: ids },
      '正在移出选中的 ' + ids.length + ' 条…');
  }

  /** 批量彻底删除：两段式与单行一致（第一段武装，第二段带 confirm=true 才真删）。 */
  function cmmSelDelete() {
    var s = cmmShell();
    var ids = cmmSelIDs();
    if (!ids.length) { s.sub.textContent = '先勾选要删除的消息。'; return; }
    if (cmmArmBatch !== 'del') {
      cmmDisarm();            // 与其余两枚武装态互斥：同一时刻只许有一枚「确认删除？」
      cmmArmBatch = 'del';
      cmmArmTimer = setTimeout(function () { cmmDisarm(); cmmRender(); }, 4000);
      cmmRender();
      return;
    }
    cmmDisarm();
    cmmAct('POST', '/context-message-delete', { sessionId: S.sessionId || '', ids: ids, confirm: true },
      '正在彻底删除选中的 ' + ids.length + ' 条…');
  }

  /** 正文为空或只有空白（空格 / 换行 / 制表）的行 id，按清单顺序。判据只有 trim() 这一条。 */
  function cmmEmptyIDs() {
    var out = [];
    cmmRows.forEach(function (m) {
      if (m && m.id && !String(m.content || '').trim()) out.push(m.id);
    });
    return out;
  }

  /**
   * 一键清空空正文：把清单里所有 trim() 后为空的行送进「彻底删除」同一个端点（不可逆）。
   * 不看勾选 —— 勾选是「人点名」，这一枚是「按内容判」，两套点名句法混在一起会出现
   * 「勾了 2 条却删掉 5 条空行」这种没人能解释的状态。两段式与批量删除一致。
   */
  function cmmSelDeleteEmpty() {
    var s = cmmShell();
    var ids = cmmEmptyIDs();
    if (!ids.length) { s.sub.textContent = '清单里没有正文为空的行。'; return; }
    if (cmmArmBatch !== 'empty') {
      cmmDisarm();
      cmmArmBatch = 'empty';
      cmmArmTimer = setTimeout(function () { cmmDisarm(); cmmRender(); }, 4000);
      cmmRender();
      return;
    }
    cmmDisarm();
    cmmAct('POST', '/context-message-delete', { sessionId: S.sessionId || '', ids: ids, confirm: true },
      '正在删除 ' + ids.length + ' 条空正文…');
  }

  /**
   * 正文**首尾**带空白（空格 / 制表 / 空行）、且去完不会变成空白的行 id，按清单顺序。
   * 这一句与后端 TrimContextMessages 是同一把尺（trim 前后不相等 + trim 后非空）：可用态与真改的
   * 行集不一致时，那枚按钮就会「亮着却按了个空」，而那句 blockedText 会替人把它摆到副标题上。
   * 整行都是空白的刻意排除在外 —— 那是「清空空正文」那枚要删的东西，去空它只会留下一条空行。
   */
  function cmmTrimmableIDs() {
    var out = [];
    cmmRows.forEach(function (m) {
      if (!m || !m.id) return;
      var v = String(m.content || '');
      var t = v.trim();
      if (v !== t && t) out.push(m.id);
    });
    return out;
  }

  /**
   * 一键去掉首尾空白：与「清空空正文」同一种点名法（按内容判、不看勾选），但走编辑那一路
   * （只改 content 与 tokens，一条行都不删），所以不需要两段式确认，也不占 cmmArmBatch 那根武装杆。
   * 一次请求改完整表：逐行发就是 N 次重读清单 + N 次换读数，中间任何一次失败都会留下半新半旧。
   */
  function cmmTrimSpaces() {
    if (!cmmTrimmableIDs().length) { cmmShell().sub.textContent = '清单里没有首尾带空白的正文。'; return; }
    cmmAct('POST', '/context-message-trim', { sessionId: S.sessionId || '' }, '正在去掉首尾空白…');
  }

  function cmmRender() {
    var s = cmmShell();
    var tokens = 0;
    cmmRows.forEach(function (m) { tokens += Number(m.tokens) || 0; });
    s.sub.textContent = '共 ' + cmmRows.length + ' 条 · 约 ' + fmtChars(tokens) + ' tokens · 按 seq 升序';
    s.list.innerHTML = '';
    if (!cmmRows.length) {
      s.list.appendChild(el('div', 'bp-hint', '这个会话还没有进入上下文的消息。'));
      cmmSyncSelBar();
      return;
    }
    cmmRows.forEach(function (m, i) { s.list.appendChild(cmmRow(m, i)); });
    cmmSyncSelBar();
  }

  /** 时间线序号：01 / 02 …（两位数对齐，圆点里不会出现 1 与 10 两种宽度） */
  function cmmNo(i) {
    var n = String(i + 1);
    return n.length < 2 ? '0' + n : n;
  }

  /** 展开 / 收起一行（默认收起，简洁模式）。只动这一行的类名，不整表重画 ——
   *  重画会冲掉正在编辑的 textarea。编辑中的行永远展开（也折不上）：正文就是编辑的那件事，
   *  藏掉它等于把输入藏起来。 */
  function cmmToggleFold(id) {
    if (id === cmmEditingId) return;
    if (cmmExpanded[id]) { delete cmmExpanded[id]; } else { cmmExpanded[id] = true; }
    var row = cmmShell().list.querySelector('.cmm-row[data-cmm-id="' + id + '"]');
    if (row) row.classList.toggle('cmm-row-collapsed', !cmmExpanded[id]);
  }

  /** 勾选/取消一行。勾选框与时间线圆点是同一个动作的两个入口：这里一次改齐
   *  勾选集、行上的勾选框、行边框（含圆点的选中环，同由 .cmm-row-selected 驱动）与选择条。 */
  function cmmToggleSel(id) {
    var on = !cmmSel[id];
    if (on) { cmmSel[id] = true; } else { delete cmmSel[id]; }
    var row = cmmShell().list.querySelector('.cmm-row[data-cmm-id="' + id + '"]');
    if (row) {
      row.classList.toggle('cmm-row-selected', on);
      var cb = row.querySelector('.cmm-check');
      if (cb) cb.checked = on;
    }
    cmmSyncSelBar();
  }

  function cmmRow(m, idx) {
    var id = m.id || '';
    var role = m.role || '';
    var picked = !!cmmSel[id];
    var folded = !cmmExpanded[id] && id !== cmmEditingId;
    var row = el('div', 'cmm-row cmm-row-' + (role || 'other') + (id === cmmEditingId ? ' cmm-row-editing' : '')
      + (folded ? ' cmm-row-collapsed' : '') + (picked ? ' cmm-row-selected' : ''));
    row.setAttribute('data-cmm-id', id);

    // 时间线左轨：编号圆点 + 贯穿到下一行的竖线（竖线由 CSS 画，最后一行不画）。
    // 圆点是勾选的第二入口（2026-10-13 用户裁定）：轨道离正文最远，点它不需要横穿整行去够框。
    var rail = el('div', 'cmm-rail');
    var dot = el('span', 'cmm-dot', cmmNo(idx));
    dot.title = '勾选这条（与行首的框是同一个动作）';
    dot.addEventListener('click', function () { cmmToggleSel(id); });
    rail.appendChild(dot);
    row.appendChild(rail);

    var main = el('div', 'cmm-main');
    var meta = el('div', 'cmm-meta');
    var cb = document.createElement('input');
    cb.type = 'checkbox';
    cb.className = 'cmm-check';
    cb.checked = picked;
    cb.title = '勾选这条（用于批量移出 / 批量删除）';
    // 勾选框自己已翻过态；先按 cmmSel 里的旧值还原，再走共用出口 —— 两个入口共用一条
    // 状态推导，才不会出现「框勾上了、集合里却没有」这种分叉。
    cb.addEventListener('change', function () { cb.checked = !!cmmSel[id]; cmmToggleSel(id); });
    meta.appendChild(cb);
    meta.appendChild(el('span', 'cmm-role cmm-role-' + role, role || '—'));
    meta.appendChild(el('span', 'cmm-seq', '#' + (m.seq != null ? m.seq : '—')));
    meta.appendChild(el('span', 'cmm-tok', fmtChars(Number(m.tokens) || 0) + ' t'));
    meta.appendChild(el('span', 'cmm-chars', String((m.content || '').length) + ' 字'));
    if (m.sourceName) meta.appendChild(el('span', 'cmm-src', m.sourceName));

    // 三个操作长在 meta 行内（2026-10-08 用户裁定）：正文长的时候它们原来孤悬在卡片底，
    // 要滚过整段原文才够得着。挂在头部一眼可见。.cmm-ops 容器与按钮顺序不变 ——
    // e2e 与截图脚本都按 `.cmm-ops button:nth-child(n)` 定位，挪位置不改结构。
    var ops = el('div', 'cmm-ops');
    var btnEdit = mkBtn('编辑', 'btn tiny cmm-op-edit', function () {
      cmmEditingId = id;      // 编辑态强制展开（folded 判据里排除 cmmEditingId），textarea 不会被藏
      cmmDisarm();
      cmmRender();
    });
    var btnRemove = mkBtn('移出', 'btn tiny cmm-op-remove', function () {
      cmmAct('POST', '/context-message-remove',
        { sessionId: S.sessionId || '', ids: [id] }, '正在移出…');
    });
    btnRemove.title = '软移出：行不删、聊天记录照旧，可在压缩前后对比里放回';
    var btnDel = mkBtn(cmmArmId === id ? '确认删除？' : '彻底删除',
      'btn tiny cmm-op-del' + (cmmArmId === id ? ' cmm-del-armed' : ''), function () {
        if (cmmArmId !== id) {
          // 两段式确认：第一段武装，4s 不点自动解除 —— 不用弹原生 confirm，也不给误触留活路。
          // 武装单行前先撤掉批量那枚（互斥），否则同时亮着两枚「确认删除？」谁也说不清点的是哪条。
          cmmDisarm();
          cmmArmId = id;
          cmmArmTimer = setTimeout(function () { cmmDisarm(); cmmRender(); }, 4000);
          cmmRender();
          return;
        }
        cmmDisarm();
        cmmAct('POST', '/context-message-delete',
          { sessionId: S.sessionId || '', id: id, confirm: true }, '正在彻底删除…');
      });
    btnDel.title = '真删除，不可逆：聊天记录里也不再可见';
    ops.appendChild(btnEdit);
    ops.appendChild(btnRemove);
    ops.appendChild(btnDel);
    meta.appendChild(ops);

    // 折叠开关：caret 本体点它切换；meta 其余空白处点一下也是折叠/展开（勾选框与
    // 三个按钮自己有语义，closest 拦下不参与切换）。
    var fold = el('span', 'cmm-fold', '▾');
    fold.title = folded ? '展开正文' : '折叠正文';
    fold.addEventListener('click', function (e) { e.stopPropagation(); cmmToggleFold(id); });
    meta.appendChild(fold);
    meta.addEventListener('click', function (e) {
      if (e.target.closest('button, input, textarea, .cmm-fold')) return;
      cmmToggleFold(id);
    });
    main.appendChild(meta);

    var pre = el('pre', 'cmm-text', m.content || '');
    if (!m.content) pre.textContent = '（这条消息没有正文）';
    main.appendChild(pre);

    if (id === cmmEditingId) {
      var ta = document.createElement('textarea');
      ta.className = 'cmm-edit-text';
      ta.rows = Math.min(12, Math.max(3, String(m.content || '').split('\n').length + 1));
      ta.value = m.content || '';
      main.appendChild(ta);
      var editOps = el('div', 'cmm-ops cmm-edit-ops');
      editOps.appendChild(mkBtn('保存', 'btn tiny primary', function () {
        var v = String(ta.value || '');
        if (!v.trim()) { cmmShell().sub.textContent = '正文不能全空（要删走「移出」或「彻底删除」）。'; return; }
        cmmAct('POST', '/context-message-update',
          { sessionId: S.sessionId || '', id: id, content: v }, '正在保存…');
      }));
      editOps.appendChild(mkBtn('取消', 'btn tiny cmm-op-cancel', function () {
        cmmEditingId = '';
        cmmRender();
      }));
      main.appendChild(editOps);
      // 渲染完自动聚焦并把光标放末尾（编辑的就是正文这一件事）
      setTimeout(function () { try { ta.focus(); ta.setSelectionRange(ta.value.length, ta.value.length); } catch (e2) {} }, 0);
    }
    row.appendChild(main);
    return row;
  }
