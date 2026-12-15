  // ==================================================== 招聘源节点的属性窗 · 看板表（boards.json）
  //
  // 这张表的宿主是画布上那枚「招聘源」节点**双击出来的属性窗**（用户 2026-11-05 裁定：
  // 录入走双击节点、不住页签；批次 12 回来的那三枚页签只管画布/人工审核/运行记录三格读数）。它与同扇窗里的站点四格管两件不同的事：
  //   - 站点四格（16j）说的是「投哪一个站、右击去哪个站上跑一份序列」；
  //   - 这张表说的是「哪几块公开职位看板提供职位列表」，存 boards.json，一轮跑多家。
  //
  // 这一族过去与 candidate.json 被第 14 轮补上之前一样：只有读者、没有写者。界面上那句
  // 「未配置招聘源」后面点的是 boards.json 这个文件，等于是让用户手抄一份 JSON，抄完还要重启进程才生效。
  // 现在的链路是：加一行（类型 / 标识 / 上限 / 基址）→ 想确认就按「试抓」当场敲一次 → 保存落盘
  // → 下一轮自动投递现读它（applypilot.BoardSource，见 workflow 那侧的每轮现读）。
  //
  // 三条出口的后端住在 handler/workflow_boards_handler.go。这一片只把回包画上去，判定都不在这：
  //   - 「文件在、读不出来」（500）与「还没配」（configured:false）在屏上必须是两句话——
  //     并成一句就把人推向覆盖那份还能救的原文；
  //   - 读失败要清掉屏上旧读数（留着就会有人以为屏幕上这些字是盘上那份）；
  //   - 坏行照原样画出来并逐条点名（看不见就没法改）；
  //   - 试抓走不通时把站点自己的话原样上屏，那一句是唯一线索。

  // wfBrdRows 这一格的本地副本：四项与 BoardSpec 同键，probe 是屏上独有的那列读数
  // （它不进 PUT 的 body，所以下面 wfBrdBody 逐格挑键名，从不整份对象直接发出去）。
  var wfBrdRows = [];
  var wfBrdBusy = false;

  // 三块内置抓取器的类型；与 applypilot/boards.go 的 boardFetch 同表，多一种就要两处同批加。
  var WF_BRD_TYPES = ['greenhouse', 'lever', 'ashby'];

  // 两枚钮每次开窗重绑一遍（窗体每次双击整块重建，旧监听随旧元素一起没了）：
  // 留着「绑过一次就不再绑」的守卫，第二次开窗得到的就是两枚点了没反应的死钮。
  // 批次 14 起这里不再绑「保存看板」——那枚钮没了，写盘由顶栏那枚「保存」经 16f 的 wfPaneSave 调进来。
  function wfBindBoards() {
    var ad = $('#wfBoardsAdd'); if (ad) ad.addEventListener('click', wfBrdAddRow);
    var rl = $('#wfBoardsReload'); if (rl) rl.addEventListener('click', wfLoadBoards);
  }

  /** 这扇窗里的看板表整块形状：说明 + 表头 + 行落点。
   *
   *  2026-11-06 批次 13 裁定「框起来的这些内容都不要……按钮都放到工具栏」：顶上那条状态行、
   *  那条「这几行接不上」横幅与底部那条出口带整族退役，三枚钮搬进 wfBoardsToolbarHtml。
   *  「接不上」那句话一句没丢，改在现读与保存那一刻落到工具栏下方那一格（wfBrdSay）。
   *
   *  表头与每一行共用同一条 grid-template-columns（CSS 在 style.css/23 末尾那节），
   *  两处不一致列就会错位，而「看不出哪一格没填」正是这张表最怕的形状。
   *  行由 wfRenderBoards 现画：条数与试抓读数都来自服务端回包与本地副本。 */
  function wfBoardsFormHtml() {
    return '<div class="wf-brd">' +
      '<div class="wf-brd-note">每一行是一块<b>公开职位 API</b>（greenhouse 的 board token /' +
      ' lever·ashby 的公司标识），只读列表、不碰任何站点页面。按下「试抓」当场敲这一行一次，' +
      ' token 拼错与这家换了接口都会当场说破。保存只改盘，下一轮运行现读它（不必重启）。</div>' +
      '<div class="wf-brd-head">' +
      '<span>类型</span><span>看板标识</span><span>上限</span><span>API 基址（自托管才填）</span>' +
      '<span>试抓</span><span>删</span><span>这一行的回话</span></div>' +
      '<div class="wf-brd-rows" id="wfBoardsRows"></div>' +
      '</div>';
  }

  /** 工具栏里属于「招聘源」这一类的那几枚（由 16f 的 wfRenderToolbarActions 现填进 #wfToolbarNode）。
   *
   *  批次 14 起这一族只剩顶栏那一枚「保存」：它先经 16f 的 wfPaneSave 调 wfBrdSave 写 boards.json，
   *  那一步成了再 PUT 画布（站点四格与触发三格）。上一版这里挂着一枚「保存看板」，与并排那枚「保存」
   *  各写一份文件、各叫一个名字，而用户看到的是两个保存（原话「搞两个保存…都要懵逼」）。
   *  留下的这两枚都不写盘：「加一行」只长出一行空表，「重新读取」拿盘上那份盖掉整张表。
   *  id 一个没改：wfBindBoards 仍按 id 接监听。 */
  function wfBoardsToolbarHtml() {
    return '<button class="btn ghost" id="wfBoardsAdd" type="button">加一行</button>' +
      '<button class="btn ghost" id="wfBoardsReload" type="button">重新读取</button>';
  }

  /** 开完窗以后调这一句：接监听（每次开窗一次）+ 现读盘上那份 boards.json。
   *  现读是承重的：窗里画的是盘上那一份，不是上一次开窗时的内存快照。 */
  function wfBoardsFormOpen() {
    wfBindBoards();
    wfLoadBoards();
  }

  /** 现读一次：这一窗显示的是盘上的那一份，不是内存里任何快照。
   *
   *  批次 13 之后这条链只留两种话：读不出来（病因，必须点名）与有几行接不上。
   *  后者与简历那族的「缺哪几项」刻意不同档，理由是可见性：简历空着的那几格在表里就看得见，
   *  而一块 token 拼错的看板行与一填对的行在屏上一模一样，不当场说破就等于不说。
   *  白表（真没配）什么都不写——一张空表加一句「点『加一行』」的说明就在它上面。 */
  function wfLoadBoards() {
    wfBrdSay('正在读取盘上的招聘源…', '');
    api('GET', '/api/ai/workflows/boards').then(function (d) {
      if (!d || d.configured !== true) {
        // 真的没配（文件不在）：给一张白表，这是正常空态而不是失败。
        wfBrdRows = [];
        wfBrdLastIssues = [];
        wfRenderBoards();
        wfClearHint();
        return;
      }
      wfBrdRows = (d.boards || []).map(wfBrdNorm);
      wfBrdLastIssues = d.issues || [];
      wfRenderBoards();
      var bad = wfBrdIssueSentence(wfBrdLastIssues);
      if (bad) wfBrdSay(bad, 'warn'); else wfClearHint();
    }).catch(function (e) {
      // 500（文件在却读不出来）与 503（模块未装配）都走这一条：病因照原文上屏，表清空。
      // 留着上一份读数的话，用户会以为「读不出来的那一份」就是屏上这些字。
      wfBrdRows = [];
      wfBrdLastIssues = [];
      wfRenderBoards();
      wfBrdSay('招聘源读不出来：' + ((e && e.message) || '服务未响应') +
        '（表是空的因为那份压根没读到，别按「一行都没配」理解）', 'err');
    });
  }

  /** 服务端回的每行只认那四格（limit 缺失按 0，抓取侧会补成缺省 50）。 */
  function wfBrdNorm(r) {
    var v = r || {};
    return {
      type: v.type || '',
      token: v.token || '',
      base_url: v.base_url || '',
      limit: Number(v.limit) > 0 ? Number(v.limit) : 0,
      probe: ''
    };
  }

  /** 看板这一族「此刻有话要说」的唯一出口：工具栏下方那一格（16f 的 wfShowHint，档位同一把尺）。
   *  改名是为了不再骗人——它早已不写那条状态行。 */
  function wfBrdSay(msg, kind) { wfShowHint(msg, kind); }

  /** 那句「盘上有几行、几行接得上」：把接上的条数与坏的行数都带上，用户才看得见清单的真实形状。
   *  旧形状里它是常驻状态行（用户 2026-11-06 框掉的那一条），现在只在保存那一刻出现在工具栏下方。 */
  function brdSummary(d) {
    var total = (d.boards || []).length;
    var usable = d.usable || 0;
    var s = '盘上有 ' + total + ' 行，其中 ' + usable + ' 行接得上，下一轮自动投递会现读这一份';
    if (usable === 0) s += '（一行都没接上，这一轮会整轮跳过）';
    return s;
  }

  /** 「这几行接不上」那一句话：逐条点名（第 N 条 + 原因），与后端 Issues 同一把尺，前端不重算判定。
   *  空串＝一行都不坏，调用方据此什么都不写。 */
  function wfBrdIssueSentence(list) {
    if (!list || !list.length) return '';
    return '这几行接不上，本轮只会跑剩下的那些：' + list.join('；');
  }

  /** 把 wfBrdRows 画成那张表：行是现建的，读数（试抓那列）也来自本地副本。 */
  function wfRenderBoards() {
    var host = $('#wfBoardsRows');
    if (!host) return;
    host.innerHTML = '';
    if (!wfBrdRows.length) {
      var empty = document.createElement('div');
      empty.className = 'wf-brd-empty';
      empty.textContent = '一行都没有。这块清单为空时，运行会如实说「未配置任何招聘源」，不会去猜哪家在招人。';
      host.appendChild(empty);
    }
    wfBrdRows.forEach(function (row, i) { host.appendChild(wfBrdRowEl(row, i)); });
  }

  /** 一行的形状：类型下拉 + 标识 + 上限 + 基址 + 试抓 + 删除 + 那一行自己的读数。 */
  function wfBrdRowEl(row, i) {
    var el = document.createElement('div');
    el.className = 'wf-brd-row';

    var sel = document.createElement('select');
    sel.title = WF_BRD_TYPES.join(' / ') + '（内置抓取器只有这三家）';
    [''].concat(WF_BRD_TYPES).forEach(function (t) {
      var o = document.createElement('option');
      o.value = t;
      o.textContent = t === '' ? '（选一种）' : t;
      if (t === row.type) o.selected = true;
      sel.appendChild(o);
    });
    sel.addEventListener('change', function () { row.type = sel.value; row.probe = ''; wfRenderProbe(el, row); });
    el.appendChild(sel);

    var token = document.createElement('input');
    token.type = 'text';
    token.className = 'wf-brd-token';
    token.placeholder = 'greenhouse 的 board token／lever·ashby 的公司名';
    token.value = row.token;
    token.addEventListener('input', function () { row.token = token.value; });
    el.appendChild(token);

    var limit = document.createElement('input');
    limit.type = 'number';
    limit.min = '0';
    limit.step = '1';
    limit.className = 'wf-brd-limit';
    limit.title = '这块看板一次取几条（0 = 缺省 50）';
    limit.value = row.limit ? String(row.limit) : '';
    limit.placeholder = '50';
    limit.addEventListener('input', function () {
      var n = Number(limit.value);
      row.limit = isFinite(n) && n > 0 ? n : 0;
    });
    el.appendChild(limit);

    var base = document.createElement('input');
    base.type = 'text';
    base.className = 'wf-brd-base';
    base.placeholder = '留空用官方域名；自托管或走代理才填 https://…';
    base.value = row.base_url;
    base.addEventListener('input', function () { row.base_url = base.value; });
    el.appendChild(base);

    var pb = document.createElement('button');
    pb.className = 'btn tiny ghost wf-brd-probe-btn';
    pb.type = 'button';
    pb.textContent = '试抓';
    pb.addEventListener('click', function () { wfBrdProbe(i, el); });
    el.appendChild(pb);

    var rm = document.createElement('button');
    rm.className = 'btn tiny ghost wf-brd-del';
    rm.type = 'button';
    rm.title = '删掉这一行（要点「保存」才落到盘上）';
    rm.textContent = '删';
    rm.addEventListener('click', function () {
      wfBrdRows.splice(i, 1);
      wfRenderBoards();
      wfBrdSay('已删掉一行，还没保存：按「保存」才会落到盘上。', 'warn');
    });
    el.appendChild(rm);

    var read = document.createElement('span');
    read.className = 'wf-brd-read' + (row.probe ? ' filled' : '');
    read.textContent = row.probe;
    el.appendChild(read);
    return el;
  }

  function wfRenderProbe(el, row) {
    var read = el.querySelector('.wf-brd-read');
    if (!read) return;
    read.textContent = row.probe;
    read.className = 'wf-brd-read' + (row.probe ? ' filled' : '');
  }

  // 服务端上一次的逐条点名（前端不自己重算判定）：批次 13 之后它只在现读与保存那一刻被拼成一句话，
  // 不再画成常驻横幅，所以删行/加行那两处重画不必再带着它。
  var wfBrdLastIssues = [];

  function wfBrdAddRow() {
    wfBrdRows.push({ type: '', token: '', base_url: '', limit: 0, probe: '' });
    wfRenderBoards();
    wfBrdSay('加了一行，还没保存：填好按「保存」。', 'warn');
  }

  /** PUT 的 body：只带那四格（probe 是屏上的读数，不发）。键名与 BoardSpec 的 json tag 一致。 */
  function wfBrdBody() {
    return wfBrdRows.map(function (r) {
      return { type: r.type, token: r.token, base_url: r.base_url, limit: r.limit };
    });
  }

  /** 保存整张清单——批次 14 起它不再是用户能按到的一枚钮：顶栏那枚「保存」先调它、再 PUT 画布。
   *  返回值与 16h 的 wfCandSave 同一把尺：false 时那一半就没成，画布不许发出去。
   *  成功后用服务端回的那一份重画（归一化后的类型与标识由它定）。 */
  function wfBrdSave() {
    if (wfBrdBusy) return Promise.resolve(false);
    wfBrdBusy = true;
    wfBrdSay('正在保存…', '');
    return api('PUT', '/api/ai/workflows/boards', wfBrdBody()).then(function (d) {
      wfBrdRows = (d && d.boards || []).map(wfBrdNorm);
      wfBrdLastIssues = (d && d.issues) || [];
      wfRenderBoards();
      var bad = wfBrdIssueSentence(wfBrdLastIssues);
      wfBrdSay('已保存到盘上：' + brdSummary(d || {}) + (bad ? '。' + bad : ''), bad ? 'warn' : 'ok');
      return true;
    }).catch(function (e) {
      // 服务端整批校验：第 N 条哪一格不对它就说哪一格。屏上那几行保持原样等用户改。
      wfBrdSay('保存失败：' + ((e && e.message) || '服务未响应'), 'err');
      return false;
    }).then(function (ok) {
      wfBrdBusy = false;
      return ok;
    });
  }

  /** 试抓一行：只敲这一行，不入库、不评分。读数写在同一行右侧，通与不通都照实说。 */
  function wfBrdProbe(i, el) {
    var row = wfBrdRows[i];
    if (!row) return;
    row.probe = '正在敲这一家…';
    wfRenderProbe(el, row);
    api('POST', '/api/ai/workflows/boards/probe', {
      type: row.type, token: row.token, base_url: row.base_url, limit: row.limit
    }).then(function (d) {
      row.probe = '取回 ' + ((d && d.jobs) || 0) + ' 条职位';
      if (((d && d.jobs) || 0) === 0) row.probe = '通了，但这家现在没挂职位（取回 0 条）';
    }).catch(function (e) {
      // 502 的 message 就是站点那边的原话（404/401/解析失败/超时），一字不改地上屏。
      row.probe = '不通：' + ((e && e.message) || '服务未响应');
    }).then(function () {
      if (wfBrdRows[i] === row) wfRenderProbe(el, row);
    });
  }
