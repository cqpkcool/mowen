    // ---------- 知识库管理面板 · 「库信息」那一格的集合管理族（2026-10-12 从 02c 搬来）
    //
    // 为什么单独一份：搬之前 02c 是 996 行，而仓库那道 1,000 行体量围栏（TestNoOversizedSourceFiles）
    // 数的是**磁盘上的分片**、不是拼接后的整体——「再往 02c 加一格」会先把那道闸撞红，
    // 这一批要加的统计卡片、集合详情与翻页浏览器远不止剩下的那 4 行余量。
    // 切在这一刀上是这套代码里最不动行为的选择：02c 剩下的读者是「文档块 + 检索测试」，
    // 这一片的读者全是本机向量库那十条出口，两组函数除了共用同一枚 _kbup 状态袋之外没有别的牵连。
    //
    // 三个前提（都在别处，这里只引用、不复制）：
    //   · 同闭包：本片与 02b/02c 拼进同一份 agentloop.js，函数声明提升 ⇒ 跨片互相调用不需要顺序约束
    //     （面板骨架 alKbUploadQs / alKbUploadQsa 住在 02b，_kbup 与 alKbManageVal 住在 01）；
    //   · `api` / `esc` / `fail` 由 app.js 那份的收尾统一挂到 window（见 app.js/17 末尾那一块），
    //     这一片跑在用户点击之后，拿得到；「复制」那一枚同理走 window.copyTextWithHint
    //     （execCommand 降级 + 按钮上方气泡，那是全局唯一的一份，这里不再造第二份）；
    //   · 那十条出口的路径与键名由 static_qdrant_admin_fence_test.go 与本片对账，
    //     这里不另立第二份判据。

    // alKbAttr：往 data-* / title 里塞值时用的那一层转义。
    // 为什么不是 esc：esc 只换 & < >，双引号原样出去就会撑破属性（值后面跟着 " 就是属性结束）。
    // 这一族现在有两条**用户手填**的名字会走到这里（新建集合的集合名、集合表里的既有名字），
    // 而 Go 那一道 kb.CheckCollectionName 只是第一层；界面这层必须自己站得住。
    function alKbAttr(s) { return String(esc(s === undefined || s === null ? '' : s)).replace(/"/g, '&quot;'); }

    /** 「库信息」那一格（2026-10-11 用户裁定新增）：只读展示两样——向量服务器地址端口、
     *  数据目录(kbRootPath)。值由 paint 填：节点单独配了就用节点那份，没配就回落后端默认值
     *  （serverUrl＝全机默认向量库地址；dir＝员工工作目录）。前端不重推任何领域规则，
     *  只把「实际会用到谁」如实说出来，并附一句「哪样是节点配的、哪样是默认的」说明。
     *  这两项不是新增的可填出处——面板与节点共用同一份读数，这里只是把那两份现成的读数亮出来。
     *  同日追加（用户红框：这一格缺了主框架 Qdrant 管理面板里那份信息）：向量服务状态 +
     *  启动/停止一枚钮（在应答时面文是「停止」，没在应答时是「启动」——同一枚钮按状态换面，
     *  两个动作都对着 12e 那套真端点，不是摆设）+ 集合清单表（集合/状态/向量维度/点数，
     *  后端已把「知识库在用」的旗标好，这里只排出来）。
     *  2026-10-12 用户按同一张红框改判形状：两行读数上面加**统计卡片**一排（服务/集合数/总点数/
     *  在用集合），地址与目录各带一枚复制、地址那一行另加一枚只读「测试连接」（它一个字都不写，
     *  也不改配置——地址唯一可写出处仍是节点配置那格），集合表加宽成「操作」两枚（清空/删除），
     *  表头挂「新建集合」那一张可展开的表单。点集合名进来的那一面同时是**集合详情 + 向量点翻页浏览器**。 */
    function alKbManageInfoPaneHTML() {
      return ''
        + '<div class="kbmp-info">'
        + '  <div class="kbmp-tiles">'
        + '    <div class="kbmp-tile"><div class="kbmp-tile-k">向量服务</div>'
        + '      <div class="kbmp-tile-v" data-kbup-info="tile-svc">—</div></div>'
        + '    <div class="kbmp-tile"><div class="kbmp-tile-k">集合数</div>'
        + '      <div class="kbmp-tile-v" data-kbup-info="tile-cols">—</div></div>'
        + '    <div class="kbmp-tile"><div class="kbmp-tile-k">向量点总数</div>'
        + '      <div class="kbmp-tile-v" data-kbup-info="tile-points">—</div></div>'
        + '    <div class="kbmp-tile"><div class="kbmp-tile-k">知识库在用</div>'
        + '      <div class="kbmp-tile-v" data-kbup-info="tile-active">—</div></div>'
        + '  </div>'
        + '  <div class="kbmp-info-row"><span class="kbmp-info-k">向量服务器地址端口</span>'
        + '    <span class="kbmp-info-v" data-kbup-info="server"></span>'
        + '    <span class="kbmp-info-actions">'
        + '      <button class="qp-btn" type="button" data-kbup="qd-copy" data-kbup-copy="server">复制</button>'
        + '      <button class="qp-btn" type="button" data-kbup="qd-probe">测试连接</button>'
        + '    </span></div>'
        + '  <div class="kbmp-info-note" data-kbup-info="probe-note"></div>'
        + '  <div class="kbmp-info-row"><span class="kbmp-info-k">数据目录 (kbRootPath)</span>'
        + '    <span class="kbmp-info-v" data-kbup-info="dir"></span>'
        + '    <span class="kbmp-info-actions">'
        + '      <button class="qp-btn" type="button" data-kbup="qd-copy" data-kbup-copy="dir">复制</button>'
        + '    </span></div>'
        + '  <div class="kbmp-info-note" data-kbup-info="note"></div>'
        + '  <div class="kbmp-info-row kbmp-svc-row"><span class="kbmp-info-k">向量服务</span>'
        + '    <span class="kbmp-info-v" data-kbup-info="svc"></span>'
        + '    <span class="kbmp-info-actions">'
        + '      <button class="qp-btn qp-btn-primary" type="button" data-kbup="qd-toggle">启动</button>'
        + '      <button class="qp-btn" type="button" data-kbup="qd-refresh" title="重新读一次状态">刷新</button>'
        + '    </span></div>'
        + '  <div class="kbmp-info-note" data-kbup-info="svc-note"></div>'
        + '  <div class="kbmp-colbar"><span class="kbmp-colbar-t">向量集合</span>'
        + '    <button class="qp-btn" type="button" data-kbup="qd-newcol">新建集合</button></div>'
        + '  <div class="kbmp-newcol" data-kbup-info="newcol" hidden>'
        + '    <div class="kbmp-newcol-row"><span class="kbmp-info-k">集合名</span>'
        + '      <input class="input" type="text" data-kbup-newcol="name"'
        + '        placeholder="只能用字母、数字、下划线与短横" /></div>'
        + '    <div class="kbmp-newcol-row"><span class="kbmp-info-k">向量维度</span>'
        + '      <input class="input" type="number" min="1" step="1" data-kbup-newcol="dim"'
        + '        placeholder="嵌入模型输出的数组长度，本机知识库是 768" /></div>'
        + '    <div class="kbmp-newcol-row"><span class="kbmp-info-k">距离度量</span>'
        + '      <span class="kbmp-newcol-fix">Cosine（与知识库打分口径同源，这里不给选）</span></div>'
        + '    <div class="kbmp-newcol-acts">'
        + '      <button class="qp-btn qp-btn-primary" type="button" data-kbup="qd-create">创建</button>'
        + '      <button class="qp-btn" type="button" data-kbup="qd-create-cancel">取消</button>'
        + '    </div>'
        + '    <div class="kbmp-info-note" data-kbup-info="create-note"></div>'
        + '  </div>'
        + '  <div class="kbmp-clear" data-kbup-info="clear" hidden>'
        + '    <div class="kbmp-clear-tip" data-kbup-info="clear-tip"></div>'
        + '    <div class="kbmp-newcol-row"><span class="kbmp-info-k">逐字输入名字</span>'
        + '      <input class="input" type="text" data-kbup-clear="name" placeholder="逐字输入这个集合的名字，一字不差才能清空" /></div>'
        + '    <div class="kbmp-newcol-acts">'
        + '      <button class="qp-btn kbmp-btn-danger" type="button" data-kbup="qd-clear-yes">确认清空</button>'
        + '      <button class="qp-btn" type="button" data-kbup="qd-clear-no">取消</button>'
        + '    </div>'
        + '    <div class="kbmp-info-note" data-kbup-info="clear-note"></div>'
        + '  </div>'
        + '  <div data-kbup-info="cols"></div>'
        + '</div>'
        // 集合面（2026-10-11 用户裁定：点集合名看向量点样例；2026-10-12 同一面加集合详情与翻页）：
        // 与上面那枚 .kbmp-info **同层**互斥（hidden 换面，不新开一层弹窗），带 ← 返回 与过滤框。
        // 它原本嵌在 .kbmp-info 里面，而换面靠的正是给 .kbmp-info 挂 hidden——父节点一藏，
        // 连「← 返回」一起没了影，点集合名就成了整格全黑（2026-10-11 用户截图）。
        + '<div class="kbmp-colpanel" data-kbup-info="colpanel" hidden>'
        + '  <div class="kbmp-col-head">'
        + '    <button class="qp-btn" type="button" data-kbup="col-back">← 返回</button>'
        + '    <span class="kbmp-col-title" data-kbup-info="col-title"></span>'
        + '    <input class="input kbmp-col-q" type="text" data-kbup-colq="q"'
        + '      placeholder="按内容 / 篇名 / 文档ID 过滤，回车或点「搜索」" />'
        + '    <button class="qp-btn" type="button" data-kbup="col-search">搜索</button>'
        + '  </div>'
        + '  <div class="kbmp-cdetail" data-kbup-info="col-detail"></div>'
        + '  <div class="kbmp-col-note" data-kbup-info="col-note"></div>'
        + '  <div class="kbmp-cbar">'
        + '    <label class="kbmp-cbar-all"><input type="checkbox" data-kbup="col-all" /> 全选本页</label>'
        + '    <span class="kbmp-cbar-sel" data-kbup-info="col-sel"></span>'
        + '    <button class="qp-btn" type="button" data-kbup="col-delpts">删除选中</button>'
        + '    <span class="spacer"></span>'
        + '    <button class="qp-btn" type="button" data-kbup="col-prev">上一页</button>'
        + '    <span class="kbmp-cpage" data-kbup-info="col-page"></span>'
        + '    <button class="qp-btn" type="button" data-kbup="col-next">下一页</button>'
        + '    <select class="input kbmp-csize" data-kbup-csize="size">'
        + '      <option value="10">10 条/页</option>'
        + '      <option value="20">20 条/页</option>'
        + '      <option value="50">50 条/页</option>'
        + '    </select>'
        + '  </div>'
        + '  <div class="kbmp-col-list" data-kbup-info="col-list"></div>'
        + '</div>';
    }

    /** 库信息格填充：节点配值（path/url 两格在 alKbUploadOpen 已按节点现值铺好、虽 display:none 但值仍在）
     *  优先，回落后端 info.upload 的默认值（serverUrl / defaultSourcePath）与 info.node.sourcePath。
     *  下半段是向量服务读数（_kbup.qd.info，GET /api/ai/qdrant/status 回包）：状态一句话、
     *  启动/停止那枚钮按 reachable 换面、集合表照抄回包——前端不自己判「该不该能点」，
     *  「该不该代停」的判据住在后端 StopAny（映像名闸），拒绝时那句话原样递进 svc-note。 */
    function alKbUploadPaintInfo() {
      var serverEl = alKbUploadQs('[data-kbup-info="server"]');
      var dirEl = alKbUploadQs('[data-kbup-info="dir"]');
      var noteEl = alKbUploadQs('[data-kbup-info="note"]');
      if (!serverEl || !dirEl) return;
      var nodeUrl = alKbUploadVal('url');
      var nodeDir = alKbUploadVal('path');
      var info = _kbup.info || {};
      var up = info.upload || {};
      var defUrl = up.serverUrl || '';
      var defDir = up.defaultSourcePath || (info.node && info.node.sourcePath) || '';
      serverEl.textContent = nodeUrl || defUrl || '—';
      dirEl.textContent = nodeDir || defDir || '—';
      var parts = [];
      // 2026-10-11 用户裁定：说明行只在节点**单独配置了**覆盖值时才说话——两行读数上方
      // 已经把默认值原样摆出来了，再补一句「未单独配置，用的是默认值」是复述，按默认值显示就行。
      if (nodeUrl) parts.push('向量库地址：节点单独配置了 ' + nodeUrl + '（不是全机默认 ' + (defUrl || '—') + '）');
      if (nodeDir) parts.push('数据目录：节点单独配置了 ' + nodeDir + '（不是回落值 ' + (defDir || '—') + '）');
      if (noteEl) noteEl.textContent = parts.join('；');
      alKbUploadPaintQdrant();
    }

    /** 向量服务这一面的总画笔：统计卡片 → 服务行与三枚钮 → 探测/新建/清空那三条一次性回执 →
     *  集合表。只照抄回包的旗子（reachable/owned/version/pid/collections），措辞与主框架 12e 的
     *  qdrantStateText 同一档，但不共享代码——两份各在各的闭包里，强行共享要把状态跨闭包递，
     *  比各抄一遍更容易漂。2026-10-11 起「停止」对不是本程序拉起的实例也真的停（后端 StopAny：
     *  netstat 反查 + 映像名闸），所以那一态把「可代停」说在明处。 */
    function alKbUploadPaintQdrant() {
      var svcEl = alKbUploadQs('[data-kbup-info="svc"]');
      var noteEl = alKbUploadQs('[data-kbup-info="svc-note"]');
      var colsEl = alKbUploadQs('[data-kbup-info="cols"]');
      var btn = alKbUploadQs('[data-kbup="qd-toggle"]');
      var qd = _kbup.qd || {};
      var d = qd.info;
      alKbManagePaintTiles(d);
      if (btn) {
        btn.disabled = !!qd.busy;
        btn.textContent = qd.busy ? '处理中…' : (d && d.reachable === true ? '停止' : '启动');
      }
      var refresh = alKbUploadQs('[data-kbup="qd-refresh"]');
      if (refresh) refresh.disabled = !!qd.busy;
      if (svcEl) {
        if (!d) svcEl.textContent = qd.busy ? '读取中…' : '还没读到状态';
        else if (d.reachable === true) {
          var ver = d.version ? ' v' + d.version : '';
          svcEl.textContent = '运行中' + ver + (d.owned === true
            ? (d.pid ? '，本程序拉起（PID ' + d.pid + '）' : '，本程序拉起')
            : '，不是本程序拉起的（点「停止」可代停）');
        } else svcEl.textContent = '已停止';
      }
      if (noteEl) {
        // 一次性动作错误优先亮出来（代停被拒 / 400 环境没就位都从这走），否则亮后端那句
        // 「为什么连不上」，再并上「上一次为什么退」——两格都能空，凑成一段人话。
        var msg = qd.error || (d && d.reason) || '';
        if (d && d.exitReason) msg = msg ? msg + ' 上一次退出：' + d.exitReason : '上一次退出：' + d.exitReason;
        noteEl.textContent = msg;
      }
      alKbManagePaintProbe(qd.probe);
      alKbManagePaintCreate(qd.create);
      alKbManagePaintClear(qd.clear);
      if (!colsEl) return;
      alKbManagePaintColTable(colsEl, d);
    }

    /** 统计卡片四格。四份数全从同一次 /status 回包里求，不在界面另开一条读数出口：
     *  「集合数」与「总点数」若各读各的，一次删集合就会画成「4 个集合 / 80 点」那种半新半旧。
     *  服务那一格与下面那行 svc 文案同源（同一枚 reachable），只是字号换档，不另立判据。
     *  四格各自恰好一次 set()：两档状态写进同一条表达式里，而不是 if/else 各写一遍——
     *  分两臂的话「哪一臂漏了一格」在文本上看不出来（症状：集合数被刷两遍、点数永远停在「—」）。 */
    function alKbManagePaintTiles(d) {
      var set = function (name, txt) {
        var e = alKbUploadQs('[data-kbup-info="' + name + '"]');
        if (e) e.textContent = txt;
      };
      var cols = (d && d.collections) || [];
      set('tile-svc', !d ? '未读到' : (d.reachable === true ? '运行中' : '已停止'));
      set('tile-cols', d && d.reachable === true ? String(cols.length) : '—');
      var sum = 0;
      cols.forEach(function (c) { sum += Number(c.pointsCount || 0); });
      set('tile-points', d && d.reachable === true ? String(sum) : '—');
      // 「在用」那一个的名字后端已按 ai.kb.collection 现值标好（active 旗），这里只挑出来；
      // 没标到就明说「没有」——留空会被读成「这一格坏了」。
      var act = null;
      cols.forEach(function (c) { if (c.active === true) act = c; });
      set('tile-active', !d || d.reachable !== true ? '—'
        : (act ? act.name + '（' + (act.pointsCount === undefined || act.pointsCount === null ? 0 : act.pointsCount) + ' 点）' : '没有'));
    }

    /** 连通性探测那一条回执：只回答「这个地址通不通」，一个字都不写。
     *  那句「不会写进任何配置」必须说在明处——这一格上面就是地址，用户很自然会以为点一下就改了它。 */
    function alKbManagePaintProbe(pr) {
      var el = alKbUploadQs('[data-kbup-info="probe-note"]');
      var btn = alKbUploadQs('[data-kbup="qd-probe"]');
      if (btn) btn.disabled = !!(pr && pr.busy);
      if (!el) return;
      if (!pr || (!pr.busy && !pr.data && !pr.error)) { el.textContent = ''; return; }
      if (pr.busy) { el.textContent = '测试中…'; return; }
      if (pr.error) { el.textContent = pr.error; return; }
      var dt = pr.data;
      el.textContent = dt.reachable === true
        ? '连通：' + dt.baseUrl + (dt.version ? ' v' + dt.version : '') + '（只读探测，不会写进任何配置）'
        : '不通：' + (dt.reason || '没有给出原因');
    }

    /** 新建集合那一格：开合只认 qd.create.open，错误原话递进 create-note。
     *  维度那一格不把默认值填进 input——填了用户就分不清「模型给的就是这个数」和「界面猜的」，
     *  留空并把它写在 placeholder 里，提交时空值由后端那句拒绝负责。 */
    function alKbManagePaintCreate(cr) {
      var box = alKbUploadQs('[data-kbup-info="newcol"]');
      var btn = alKbUploadQs('[data-kbup="qd-newcol"]');
      var go = alKbUploadQs('[data-kbup="qd-create"]');
      if (box) box.hidden = !(cr && cr.open === true);
      if (btn) btn.disabled = !!(cr && cr.busy);
      if (go) go.disabled = !!(cr && cr.busy);
      if (go && cr && cr.busy) go.textContent = '创建中…';
      if (go && cr && !cr.busy) go.textContent = '创建';
      var note = alKbUploadQs('[data-kbup-info="create-note"]');
      if (note) note.textContent = (cr && cr.error) ? cr.error : '';
    }

    /** 清空确认那一格：唯一一道「把名字逐字打一遍」的界面闸。它只是**前半道**——
     *  真闸在 handler 的 collection-clear（两边都比一遍），界面这层比的是「当场就说人话」，
     *  免得按下去才拿到一句 400。 */
    function alKbManagePaintClear(cl) {
      var box = alKbUploadQs('[data-kbup-info="clear"]');
      var on = !!(cl && cl.name);
      if (box) box.hidden = !on;
      if (!on) return;
      var tip = alKbUploadQs('[data-kbup-info="clear-tip"]');
      if (tip) {
        tip.textContent = '清空会把集合「' + cl.name + '」里的全部向量点删掉（集合本身按原维度重建、留着）。'
          + '这操作不可撤销，而且删的是向量——台账与盘上源文件都还在，下一次扫描会把它们重新灌回来。'
          + '请把名字逐字打一遍。';
      }
      var note = alKbUploadQs('[data-kbup-info="clear-note"]');
      if (note) note.textContent = (cl.error || '');
    }

    /** 集合表：五列（集合 / 状态 / 维度 / 点数 / 操作）。
     *  innerHTML 只在内容真变了时才写：一次动作前后两次 paint 会把同一张表连写两遍，
     *  集合行一多就是用户看见的那一下「闪」（2026-10-11）。 */
    function alKbManagePaintColTable(colsEl, d) {
      var cols = (d && d.collections) || [];
      var h;
      if (!d || d.reachable !== true) {
        h = '<div class="kbmp-qempty">没有在应答时读不到集合清单——先把它起来，或看上面那句原因。</div>';
      } else if (!cols.length) {
        h = '<div class="kbmp-qempty">地址在应答，但库里还没有任何集合。点上面的「新建集合」建一个，'
          + '或等第一次检索（或在「导入文档」那一格灌一次）自己建出第一个。</div>';
      } else {
        h = '<table class="kbmp-qtable"><thead><tr>'
          + '<th>集合</th><th>状态</th><th>向量维度</th><th>点数</th><th>操作</th>'
          + '</tr></thead><tbody>';
        cols.forEach(function (c) {
          var nm = alKbAttr(c.name || '');
          h += '<tr><td><span class="kbmp-qname" data-kbup-qcol="' + nm + '"'
            + ' title="点开看这个集合的详情与向量点">' + esc(c.name || '') + '</span>'
            + (c.active === true ? ' <span class="kbmp-qflag">知识库在用</span>' : '') + '</td>'
            + '<td>' + esc(c.status || '') + '</td>'
            + '<td>' + (c.vectorSize ? c.vectorSize : '—') + '</td>'
            + '<td>' + (c.pointsCount === undefined || c.pointsCount === null ? '—' : c.pointsCount) + '</td>'
            + '<td><span class="kbmp-qacts">'
            // 清空对**在用**的那一个也开放：那正是「重灌前清库」的入口，代价是界面上多一道逐字输入闸。
            + '<button class="qp-btn" type="button" data-kbup="qd-clear" data-kbup-col="' + nm + '">清空</button>'
            // 在用的那一个不画删除钮：后端 DeleteCollection 也闸着它，前端不给入口省得点了一脸 400。
            + (c.active === true ? '' : '<button class="qp-btn" type="button" data-kbup="qd-delcol" data-kbup-col="' + nm + '">删除</button>')
            + '</span></td></tr>';
        });
        h += '</tbody></table>';
      }
      if (colsEl.__kbupLast !== h) {
        colsEl.innerHTML = h;
        colsEl.__kbupLast = h;
      }
    }

    /** 读一次向量服务状态。失败不弹错：info 落 null，那一格按「还没读到状态」画，
     *  下一次切进这一格/点刷新会再问——与主框架 12e 同一口径（不加常驻轮询）。 */
    function alKbManageQdrantAsk() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      return api('GET', '/api/ai/qdrant/status').then(function (d) {
        _kbup.qd.info = d || null;
        _kbup.qd.error = '';
      }, function () {
        _kbup.qd.info = null;
      }).then(alKbUploadPaintInfo);
    }

    /** 启动/停止一枚钮：面文由 paint 按 reachable 换，这里只按**当时的读数**选动词——
     *  在应答就停、没在应答就起。动作回包就是动作之后的读数，一次往返直接画对；
     *  失败把原话递进 svc-note 就收——失败时端口上还是原来那一个，手上的读数仍是真的，
     *  不再补读一次状态：那次多余的读加 busy 前后两次 paint 会让集合表连画几遍，
     *  正是用户看见的「会闪」（2026-10-11）。 */
    function alKbManageQdrantToggle() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      if (_kbup.qd.busy) return;
      var action = (_kbup.qd.info && _kbup.qd.info.reachable === true) ? 'stop' : 'start';
      _kbup.qd.busy = true;
      _kbup.qd.error = '';
      alKbUploadPaintInfo();
      api('POST', '/api/ai/qdrant/' + action, {}).then(function (d) {
        _kbup.qd.info = d || null;
        _kbup.qd.error = '';
      }, function (e) {
        _kbup.qd.error = (e && e.message) || (action === 'start' ? '启动失败' : '停止失败');
      }).then(function () {
        _kbup.qd.busy = false;
        alKbUploadPaintInfo();
      });
    }

    /** 复制地址或目录：**复制界面上那一眼看到的字**，不复制回包里的 baseUrl。
     *  两者可以不同（节点单独配了地址时，界面上是节点那份，/status 回的是服务端进程自己那份），
     *  用户照着界面复制，粘出来就该是界面那串。 */
    function alKbManageQdrantCopy(kind, btn) {
      var sel = kind === 'dir' ? '[data-kbup-info="dir"]' : '[data-kbup-info="server"]';
      var el = alKbUploadQs(sel);
      var txt = el ? String(el.textContent || '').trim() : '';
      if (!txt || txt === '—') return;
      copyTextWithHint(txt, btn);
    }

    /** 只读探一次当前显示的地址。它不改配置、不建实例、不动进程——那三条纪律在实现类
     *  （Local.Probe：不带 API key、只打固定路径、一个字都不写），这里只负责把回执画出来。 */
    function alKbManageQdrantProbe() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      var el = alKbUploadQs('[data-kbup-info="server"]');
      var base = el ? String(el.textContent || '').trim() : '';
      if (!base || base === '—') return;
      var pr = _kbup.qd.probe || (_kbup.qd.probe = { busy: false, data: null, error: '' });
      pr.busy = true;
      pr.data = null;
      pr.error = '';
      alKbManagePaintProbe(pr);
      api('POST', '/api/ai/qdrant/probe', { baseUrl: base }).then(function (d) {
        pr.data = d || { reachable: false, reason: '没有给出读数' };
        pr.error = '';
      }, function (e) {
        pr.data = null;
        pr.error = (e && e.message) || '测试连接失败';
      }).then(function () {
        pr.busy = false;
        alKbManagePaintProbe(pr);
      });
    }

    /** 新建集合表单的开合：不带实参就是「按当前那一档翻面」（委托里只递得动动作名，
     *  把开合判断留在这一族自己这一头，02b 才不会替它记一份状态）。
     *  开的时候把上一次残留的错误清掉，但**不清用户已经打的字**
     *  （拒绝往往就是名字那一格写错了，清空等于让他从头再想一遍）。 */
    function alKbManageCreateToggle(open) {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      var cr = _kbup.qd.create || (_kbup.qd.create = { open: false, busy: false, error: '' });
      cr.open = open === undefined ? !cr.open : !!open;
      if (cr.open) {
        cr.error = '';
        alKbUploadPaintInfo();
        var box = alKbUploadQs('[data-kbup-newcol="name"]');
        if (box) box.focus();
        return;
      }
      cr.busy = false;
      cr.error = '';
      alKbUploadPaintInfo();
    }

    /** 提交建集合：维度从界面那一格现读，不在前端补任何「看起来合理」的缺省。
     *  名字/维度的闸全在核心层，原话递进 create-note——这一格拒绝时不许换成一句界面自造的提示。 */
    function alKbManageCreateSubmit() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      var cr = _kbup.qd.create || (_kbup.qd.create = { open: false, busy: false, error: '' });
      if (cr.busy) return;
      var nameEl = alKbUploadQs('[data-kbup-newcol="name"]');
      var dimEl = alKbUploadQs('[data-kbup-newcol="dim"]');
      var name = nameEl ? String(nameEl.value || '').trim() : '';
      var dim = dimEl ? Number(dimEl.value || 0) : 0;
      cr.busy = true;
      cr.error = '';
      alKbUploadPaintInfo();
      api('POST', '/api/ai/qdrant/collection-create', { name: name, dim: dim }).then(function (d) {
        _kbup.qd.info = d || null;
        cr.open = false;
        if (nameEl) nameEl.value = '';
        if (dimEl) dimEl.value = '';
      }, function (e) {
        cr.error = (e && e.message) || '建集合失败';
      }).then(function () {
        cr.busy = false;
        alKbUploadPaintInfo();
      });
    }

    /** 清空那一道的开合：一次只针对一个集合，点开新的一行就把输入框与旧错误收干净。 */
    function alKbManageClearToggle(name) {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      var cl = _kbup.qd.clear || (_kbup.qd.clear = { name: '', busy: false, error: '' });
      cl.name = String(name || '');
      cl.error = '';
      alKbUploadPaintInfo();
      if (cl.name) {
        var box = alKbUploadQs('[data-kbup-clear="name"]');
        if (box) { box.value = ''; box.focus(); }
      }
    }

    /** 提交清空。名字对不上时**当场就不发**这一发：后端有同一道闸（handler 的 confirm 比的是同两串），
     *  但在界面上先拦住，用户拿到的是「你打的和要点名的不一样」这一句，而不是一发往返后的 400。 */
    function alKbManageClearSubmit() {
      if (!_kbup.qd) _kbup.qd = { info: null, busy: false, error: '' };
      var cl = _kbup.qd.clear;
      if (!cl || !cl.name || cl.busy) return;
      var box = alKbUploadQs('[data-kbup-clear="name"]');
      var typed = box ? String(box.value || '').trim() : '';
      if (typed !== cl.name) {
        cl.error = '输入的名字与要清空的集合「' + cl.name + '」不一致——请逐字打一遍再提交。';
        alKbManagePaintClear(cl);
        return;
      }
      cl.busy = true;
      cl.error = '';
      alKbManagePaintClear(cl);
      api('POST', '/api/ai/qdrant/collection-clear', { name: cl.name, confirm: typed }).then(function (d) {
        _kbup.qd.info = d || null;
        cl.name = '';
        cl.busy = false;
        alKbUploadPaintInfo();
      }, function (e) {
        cl.busy = false;
        cl.error = (e && e.message) || '清空集合失败';
        alKbUploadPaintInfo();
      });
    }

    /** 删一个未使用集合：名字取自集合表那一行的 data-kbup-col，页面内确认框点头后递 POST；
     *  回包就是删完之后的读数，一次往返直接画对（与 start/stop 同一口径）。
     *  在用的集合后端也闸着拒（Local.DeleteCollection），但前端根本不给它画钮。 */
    function alKbManageQdrantDelCol(name) {
      if (!_kbup.qd || _kbup.qd.busy) return;
      name = String(name || '');
      if (!name) return;
      // 确认走页面内 confirmDialog（与本族其余删除口同一出口），不再弹浏览器原生那副白底窗。
      // 确认框是 Promise，所以后半段整体挪进 then 里：取消就是什么都不做，不 busy、不画、不发请求。
      confirmDialog('确定删除集合「' + name + '」？其中的向量数据会一并清掉，此操作不可恢复。').then(function (ok) {
        if (!ok) return;
        _kbup.qd.busy = true;
        _kbup.qd.error = '';
        alKbUploadPaintInfo();
        api('POST', '/api/ai/qdrant/collection-delete', { name: name }).then(function (d) {
          _kbup.qd.info = d || null;
          _kbup.qd.error = '';
        }, function (e) {
          _kbup.qd.error = (e && e.message) || '删除集合失败';
        }).then(function () {
          _kbup.qd.busy = false;
          alKbUploadPaintInfo();
        });
      });
    }

    /** 集合面（2026-10-11 用户裁定：点集合名看向量点样例；2026-10-12 同一面并上集合详情与翻页）。
     *  两读一屏：GET collection-detail（详情：段数/索引/度量/字段索引）+ GET collection-points（点列表，游标翻页）。
     *  详情**不**并进 /status：那张表每多一列，Status 就要多 N 次回环（实现类已是 N+1），
     *  而详情只在用户点进这一个集合时才有用。 */
    function alKbManageColOpen(name) {
      if (!_kbup.qcol) _kbup.qcol = { name: '', q: '', list: [], error: '', busy: false };
      name = String(name || '').trim();
      if (!name) return;
      alKbManageColReset();
      _kbup.qcol.name = name;
      alKbManageColDetailAsk();
      alKbManageColAsk();
    }

    /** 搜索：换了过滤词就是一整趟新扫描，游标栈必须从第一页重开——沿用旧栈会拿着
     *  上一个词的点 id 去续翻下一个词，那一发在语义上根本不是「第二页」。 */
    function alKbManageColSearch() {
      var st = _kbup.qcol;
      if (!st || !st.name || st.busy) return;
      var el = alKbUploadQs('[data-kbup-colq="q"]');
      st.q = el ? String(el.value || '').trim() : '';
      alKbManageColRestart();
      alKbManageColAsk();
    }

    /** 样例面板回到「没开」那一档：这里只清状态，两枚 hidden 由 alKbUploadPaint 尾部那一次
     *  alKbManageColPaint 收（DOM 与状态只有一个同步点）。切 Tab 与重开面板都必须调它——
     *  面板 DOM 是复用的（02b 的 build 命中就原样返回），不清的话上一次点开的集合会一直盖在
     *  库信息格上，而库信息格那一层的 hidden 也没人替用户摘掉。 */
    function alKbManageColReset() {
      _kbup.qcol = {
        name: '', q: '', list: [], error: '', busy: false,
        detail: null, detailError: '', detailBusy: false,
        nextOffset: '', scanned: 0, truncated: false,
        size: 20, offsets: [''], page: 0, sel: {}, payload: {}, done: ''
      };
    }

    function alKbManageColBack() {
      alKbManageColReset();
      alKbManageColPaint();
      // 回到库信息格顺手重读一次状态：面板开着的这段时间里集合可能被删/服务可能被停，
      // 让表格自己画最新读数，不给用户留一个「要再点一次刷新」的尾巴。
      alKbManageQdrantAsk();
    }

    /** 游标栈复位到第一页，顺带丢掉勾选与上一次的删点回执：换了搜索词就是另一趟扫描，
     *  旧游标指向的位置与新词毫无关系，旧勾选里的那些 id 也已经不在屏幕上。 */
    function alKbManageColRestart() {
      var st = _kbup.qcol;
      st.offsets = [''];
      st.page = 0;
      st.sel = {};
      st.done = '';
    }

    function alKbManageColNext() {
      var st = _kbup.qcol;
      if (!st || !st.name || st.busy || !st.nextOffset) return;
      if (st.page + 1 >= st.offsets.length) st.offsets.push(st.nextOffset);
      st.page++;
      st.sel = {};
      st.done = '';
      alKbManageColAsk();
    }

    function alKbManageColPrev() {
      var st = _kbup.qcol;
      if (!st || !st.name || st.busy || st.page <= 0) return;
      st.page--;
      st.sel = {};
      st.done = '';
      alKbManageColAsk();
    }

    /** 每页条数：后端那一头有硬上限 50（ScrollPoints 把 limit 夹在 1..50），这里的选择器
     *  只给 10/20/50 三档——给了 100 也不会多，画成能选就是骗人。 */
    function alKbManageColSizeApply() {
      var st = _kbup.qcol;
      if (!st || !st.name) return;
      var el = alKbUploadQs('[data-kbup-csize="size"]');
      var n = el ? Number(el.value || 0) : 0;
      st.size = (n === 10 || n === 20 || n === 50) ? n : 20;
      // 换每页条数会让服务端回的游标失去意义（同一枚游标配不同的 limit 指向不同的位置），
      // 所以这一档必须回到第一页重扫，而不是从当前那一页继续。
      st.offsets = [''];
      st.page = 0;
      st.sel = {};
      st.done = '';
      alKbManageColAsk();
    }

    function alKbManageColAsk() {
      var st = _kbup.qcol;
      st.busy = true;
      st.error = '';
      alKbManageColPaint();
      var offset = st.offsets[st.page] || '';
      var url = '/api/ai/qdrant/collection-points?name=' + encodeURIComponent(st.name)
        + '&limit=' + st.size
        + (offset ? '&offset=' + encodeURIComponent(offset) : '')
        + (st.q ? '&q=' + encodeURIComponent(st.q) : '');
      return api('GET', url).then(function (d) {
        st.list = (d && d.samples) || [];
        st.nextOffset = (d && d.nextOffset) || '';
        st.scanned = (d && d.scanned) || 0;
        st.truncated = !!(d && d.truncated);
        st.error = '';
      }, function (e) {
        st.list = [];
        st.nextOffset = '';
        st.scanned = 0;
        st.truncated = false;
        st.error = (e && e.message) || '读集合样例失败';
      }).then(function () {
        st.busy = false;
        alKbManageColPaint();
      });
    }

    function alKbManageColDetailAsk() {
      var st = _kbup.qcol;
      st.detailBusy = true;
      st.detail = null;
      st.detailError = '';
      alKbManageColPaintDetail(st);
      return api('GET', '/api/ai/qdrant/collection-detail?name=' + encodeURIComponent(st.name))
        .then(function (d) {
          st.detail = d || null;
          st.detailError = '';
        }, function (e) {
          st.detail = null;
          st.detailError = (e && e.message) || '读集合详情失败';
        }).then(function () {
          st.detailBusy = false;
          alKbManageColPaintDetail(st);
        });
    }

    /** 勾选/取消本页某一条：状态里的键是点 id，卡片的高亮直接从那枚 checkbox 往上找一张卡改
     *  （不再回查一遍选择器——点 id 会被拼进选择器串里，多一处拼字符串就多一处转义债）。
     *  删完之后这一份必须整份丢掉：游标还在往前，留着旧 id 会把「已经删掉的那几条」再发一遍，
     *  后端那句空 id 闸救不了这种。 */
    function alKbManageColPick(id, on, box) {
      var st = _kbup.qcol;
      if (!st || !st.name) return;
      id = String(id || '');
      if (!id) return;
      if (on) st.sel[id] = true; else delete st.sel[id];
      // 一动勾选，那一句「已按点名删除 N 条」就退场：这一格接下来要说的是眼下选了几条。
      st.done = '';
      var card = box && box.closest ? box.closest('.kbmp-scard') : null;
      if (card) card.className = 'kbmp-scard' + (on ? ' kbmp-scard-picked' : '');
      alKbManageColPaintBar(st);
    }

    function alKbManageColPickAll(on) {
      var st = _kbup.qcol;
      if (!st || !st.name) return;
      st.sel = {};
      st.done = '';
      if (on) {
        st.list.forEach(function (s) { st.sel[String(s.id)] = true; });
      }
      alKbManageColPaint();
    }

    /** 复制一条的点 id：粘进 curl 里排查「这一条到底删没删」用的就是它，不是篇名。 */
    function alKbManageColCopyId(id, btn) {
      id = String(id || '');
      if (!id) return;
      copyTextWithHint(id, btn);
    }

    /** 展开/收起一条的完整 payload：纯前端开关，不发请求（载荷本来就随这一页一起回来了）。 */
    function alKbManageColPayloadToggle(id) {
      var st = _kbup.qcol;
      if (!st || !st.name) return;
      id = String(id || '');
      if (!id) return;
      if (st.payload[id]) delete st.payload[id]; else st.payload[id] = true;
      alKbManageColPaintList(st);
    }

    /** 删掉勾选的那几条：回包是「动作之后的整包读数 + deleted」，所以集合表与详情一起更新，
     *  点列表再读一次当前这一页。deleted 画成「已按点名删除 N 条」——Qdrant 的删点回包里
     *  没有真落数那一列（本机 1.19.2 实测），界面不许说成「真删了 N 条」。 */
    function alKbManageColDelPoints() {
      var st = _kbup.qcol;
      if (!st || !st.name || st.busy) return;
      var ids = Object.keys(st.sel || {});
      if (!ids.length) {
        st.done = '先勾选要删的向量点（这一页里一条都没勾）。';
        alKbManageColPaintBar(st);
        return;
      }
      // 确认走页面内 confirmDialog：确认框是遮罩满屏的模态窗，勾选在点头之前不可能被改动，
      // 所以 ids 在闭包里抓一次就够，不必在 then 里重读一遍 st.sel。
      confirmDialog('确定删除选中的 ' + ids.length + ' 条向量点？此操作不可恢复（台账与盘上源文件还在，下次扫描会重新灌回向量）。').then(function (ok) {
        if (!ok) return;
        st.busy = true;
        st.done = '';
        alKbManageColPaint();
        api('POST', '/api/ai/qdrant/points-delete', { name: st.name, ids: ids }).then(function (d) {
          if (d && d.collections) _kbup.qd.info = d;
          st.done = '已按点名删除 ' + (d && d.deleted !== undefined ? d.deleted : ids.length) + ' 条。';
          st.sel = {};
        }, function (e) {
          st.done = (e && e.message) || '删除向量点失败';
        }).then(function () {
          st.busy = false;
          alKbManageColAsk();
          alKbManageColDetailAsk();
          alKbUploadPaintQdrant();
          alKbManageColPaintBar(st);
        });
      });
    }

    /** 换面 + 那一句读数。两枚 hidden 只在这里写（fence 钉 count==1）：切面是这一族唯一会
     *  整格黑掉的动作，两个出口就有一处先漂。 */
    function alKbManageColPaint() {
      if (!_kbup.qcol) alKbManageColReset();
      var st = _kbup.qcol;
      var info = alKbUploadQs('.kbmp-info');
      var panel = alKbUploadQs('[data-kbup-info="colpanel"]');
      if (!panel) return;
      var on = !!st.name;
      if (info) info.hidden = on;
      panel.hidden = !on;
      if (!on) return;
      var title = alKbUploadQs('[data-kbup-info="col-title"]');
      if (title) title.textContent = '集合「' + st.name + '」';
      // 过滤输入框不回写：那一格是用户正在打的草稿，st.q 是**已经搜过**的那一份。
      // 每次读都把它按回去，草稿就活不过一次翻页。
      var size = alKbUploadQs('[data-kbup-csize="size"]');
      if (size) size.value = String(st.size);
      alKbManageColPaintDetail(st);
      alKbManageColPaintNote(st);
      alKbManageColPaintBar(st);
      alKbManageColPaintList(st);
    }

    function alKbManageColPaintNote(st) {
      var note = alKbUploadQs('[data-kbup-info="col-note"]');
      if (!note) return;
      if (st.busy) { note.textContent = '读取中…'; return; }
      var t = st.truncated ? '（扫描到达上限，往后还有没匹配的）' : '';
      note.textContent = st.error
        || (st.list.length
          ? (st.q ? '匹配到本页 ' + st.list.length + ' 条' + t : '本页 ' + st.list.length + ' 条' + t)
          : (st.q ? '没有匹配这个过滤词的向量点' + t : '这个集合里还没有向量点（空集合）'));
    }

    /** 翻页条 + 勾选条：两行控件共用一次落笔，因为它们读的是同一份 st（page/nextOffset/sel）。
     *  「上一次删了什么」那句回执挂在**勾选那一格**上，不跟读数那一格混：读数格讲的是「这一页有什么」，
     *  回执讲的是「你刚才那一下改了什么」，两处各写一处就会互相盖掉（用户会看见删完以后那句话闪一下就没了）。 */
    function alKbManageColPaintBar(st) {
      var prev = alKbUploadQs('[data-kbup="col-prev"]');
      var next = alKbUploadQs('[data-kbup="col-next"]');
      var read = alKbUploadQs('[data-kbup-info="col-page"]');
      if (read) {
        read.textContent = (st.page + 1) + ' 页 · 扫过 ' + (st.scanned || 0) + ' 行 · '
          + (st.nextOffset ? '库里还有' : '已到末尾');
      }
      if (prev) prev.disabled = st.busy || st.page <= 0;
      if (next) next.disabled = st.busy || !st.nextOffset;
      var all = alKbUploadQs('[data-kbup="col-all"]');
      var picked = Object.keys(st.sel || {}).length;
      if (all) {
        all.checked = picked > 0 && picked >= st.list.length;
        all.disabled = st.busy || !st.list.length;
      }
      var del = alKbUploadQs('[data-kbup="col-delpts"]');
      if (del) del.disabled = st.busy || picked === 0;
      var sel = alKbUploadQs('[data-kbup-info="col-sel"]');
      if (sel) sel.textContent = picked ? '已选 ' + picked + ' 条' : (st.done || '没选条目');
    }

    function alKbManageColPaintDetail(st) {
      var box = alKbUploadQs('[data-kbup-info="col-detail"]');
      if (!box) return;
      if (!st.name) { box.innerHTML = ''; return; }
      if (st.detailBusy) { box.innerHTML = '<div class="kbmp-qempty">集合详情读取中…</div>'; return; }
      if (st.detailError || !st.detail) {
        box.innerHTML = '<div class="kbmp-qempty">' + esc(st.detailError || '没读到集合详情') + '</div>';
        return;
      }
      var dt = st.detail;
      var cell = function (k, v) {
        return '<div class="kbmp-drow"><span class="kbmp-dk">' + k + '</span><span class="kbmp-dv">' + v + '</span></div>';
      };
      var h = '<div class="kbmp-dgrid">'
        + cell('状态', esc(dt.status || '—'))
        + cell('向量维度', dt.vectorSize ? esc(dt.vectorSize) : '—')
        + cell('距离度量', esc(dt.distance || '—'))
        + cell('点数', dt.pointsCount === undefined || dt.pointsCount === null ? '—' : esc(dt.pointsCount))
        + cell('已建索引的向量', dt.indexedVectors === undefined || dt.indexedVectors === null ? '—' : esc(dt.indexedVectors))
        + cell('段数', dt.segmentsCount === undefined || dt.segmentsCount === null ? '—' : esc(dt.segmentsCount))
        + cell('优化器', esc(dt.optimizerStatus || '—'))
        + cell('载荷落盘', dt.onDiskPayload === true ? '是' : '否')
        + cell('知识库在用', dt.active === true ? '是（这个库正被检索链路读写）' : '否')
        + '</div>';
      // 字段索引：别的程序建的集合往往一条都没有，那一句要说成「没有」而不是留一片空——
      // 空白在这一族里从来读不出意思。
      var fs = dt.payloadFields || [];
      if (!fs.length) {
        h += '<div class="kbmp-dfields-none">没有建过任何载荷字段索引（按字段过滤检索时会是全表扫）。</div>';
      } else {
        h += '<table class="kbmp-qtable kbmp-dfields"><thead><tr><th>字段</th><th>索引类型</th><th>点数</th></tr></thead><tbody>';
        fs.forEach(function (pf) {
          h += '<tr><td>' + esc(pf.key) + '</td><td>' + esc(pf.dataType || '—') + '</td>'
            + '<td>' + (pf.points === undefined || pf.points === null ? '—' : esc(pf.points)) + '</td></tr>';
        });
        h += '</tbody></table>';
      }
      box.innerHTML = h;
    }

    /** 点列表：一条一张卡，卡头挂着「勾选 / 篇名 / 第几块 / 点 id / 复制 id / 载荷开关」。
     *  勾选与「载荷」都只改这一片 DOM，不重新发请求；整份重画会让用户刚展开的那格又合上，
     *  所以勾选走 alKbManageColPick（只重画那一条卡），载荷走 alKbManageColPayloadToggle。 */
    function alKbManageColPaintList(st) {
      var listEl = alKbUploadQs('[data-kbup-info="col-list"]');
      if (!listEl) return;
      if (st.busy) { listEl.innerHTML = '<div class="kbmp-qempty">读取中…</div>'; return; }
      if (st.error) { listEl.innerHTML = '<div class="kbmp-qempty">' + esc(st.error) + '</div>'; return; }
      if (!st.list.length) { listEl.innerHTML = ''; return; }
      var h = '';
      st.list.forEach(function (s) {
        var id = alKbAttr(s.id);
        var picked = !!st.sel[id];
        h += '<div class="kbmp-scard' + (picked ? ' kbmp-scard-picked' : '') + '"><div class="kbmp-scard-head">'
          + '<input type="checkbox" class="kbmp-scard-pick" data-kbup-ppick="' + id + '"'
          + (picked ? ' checked' : '') + ' title="勾选这一条" />'
          + '<span class="kbmp-scard-src" title="' + alKbAttr(s.sourceName || '') + '">' + esc(s.sourceName || '（无篇名）') + '</span>'
          + '<span class="kbmp-scard-meta">#' + (s.chunkIdx === undefined || s.chunkIdx === null ? '?' : s.chunkIdx)
          + (s.media ? ' · ' + esc(s.media) : '') + '</span>'
          + '<span class="kbmp-scard-id" title="向量点 id（删点与排查用的就是它）">' + esc(s.id) + '</span>'
          + '<button class="qp-btn kbmp-btn-mini" type="button" data-kbup="col-copyid" data-kbup-id="' + id + '">复制ID</button>'
          + '<button class="qp-btn kbmp-btn-mini" type="button" data-kbup="col-payload" data-kbup-id="' + id + '">'
          + (st.payload[id] ? '收起载荷' : '看载荷') + '</button>'
          + '</div><div class="kbmp-scard-text">' + esc(s.text || '') + '</div>';
        if (st.payload[id]) {
          h += '<pre class="kbmp-scard-payload">' + esc(s.payloadJson || '（这条点没有载荷）') + '</pre>';
        }
        h += '</div>';
      });
      listEl.innerHTML = h;
    }
