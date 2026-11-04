  // ==================================================== 工作流面板 · 招聘源（boards.json）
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
  var wfBrdBound = false;
  var wfBrdBusy = false;

  // 三块内置抓取器的类型；与 applypilot/boards.go 的 boardFetch 同表，多一种就要两处同批加。
  var WF_BRD_TYPES = ['greenhouse', 'lever', 'ashby'];

  // 三枚钮与表头在第一次进这一格时才绑（与 16h 同一条路子）：12-bind.js 出厂就压着体量围栏，
  // 把绑定挪进来是零新增行数——这一格的钮只有切进来以后才可能被按。
  function wfBindBoards() {
    if (wfBrdBound) return;
    wfBrdBound = true;
    var ad = $('#wfBoardsAdd'); if (ad) ad.addEventListener('click', wfBrdAddRow);
    var sv = $('#wfBoardsSave'); if (sv) sv.addEventListener('click', wfBrdSave);
    var rl = $('#wfBoardsReload'); if (rl) rl.addEventListener('click', wfLoadBoards);
  }

  /** 页签切到「招聘源」时现读一次：这一格显示的是盘上的那一份，不是内存里任何快照。 */
  function wfLoadBoards() {
    wfBindBoards();
    setBrdStatus('正在读取盘上的招聘源…', '');
    api('GET', '/api/ai/workflows/boards').then(function (d) {
      if (!d || d.configured !== true) {
        // 真的没配（文件不在）：给一张白表，这是正常空态而不是失败。
        wfBrdRows = [];
        wfBrdLastIssues = [];
        wfRenderBoards([]);
        setBrdStatus('还没配招聘源：点「加一行」填一块公开看板，保存后下一轮就现读它。', '');
        return;
      }
      wfBrdRows = (d.boards || []).map(wfBrdNorm);
      wfBrdLastIssues = d.issues || [];
      wfRenderBoards(wfBrdLastIssues);
      setBrdStatus(brdSummary(d), (d.issues && d.issues.length) ? 'warn' : 'ok');
    }).catch(function (e) {
      // 500（文件在却读不出来）与 503（模块未装配）都走这一条：病因照原文上屏，表清空。
      // 留着上一份读数的话，用户会以为「读不出来的那一份」就是屏上这些字。
      wfBrdRows = [];
      wfBrdLastIssues = [];
      wfRenderBoards([]);
      setBrdStatus('招聘源读不出来：' + ((e && e.message) || '服务未响应'), 'err');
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

  function setBrdStatus(msg, kind) {
    var st = $('#wfBoardsStatus');
    if (!st) return;
    st.textContent = msg;
    st.className = 'wf-brd-status' + (kind ? ' ' + kind : '');
  }

  /** 状态行那句「已配置」：把接上的条数与坏的行数都带上，用户才看得见自己那份清单的真实形状。 */
  function brdSummary(d) {
    var total = (d.boards || []).length;
    var usable = d.usable || 0;
    var s = '盘上有 ' + total + ' 行，其中 ' + usable + ' 行接得上　下一轮自动投递会现读这一份';
    if (usable === 0) s += '　（一行都没接上，这一轮会整轮跳过）';
    return s;
  }

  /** 「这几条接不上」横幅：逐条点名（第 N 条 + 原因），与后端 Issues 同一把尺。 */
  function wfRenderBrdIssues(list) {
    var box = $('#wfBoardsIssues');
    if (!box) return;
    if (!list || !list.length) { box.innerHTML = ''; box.hidden = true; return; }
    var html = '<span class="wf-brd-issues-lb">这几行接不上，本轮只会跑剩下的那些：</span>';
    list.forEach(function (m) { html += '<span class="wf-brd-chip">' + esc(m) + '</span>'; });
    box.innerHTML = html;
    box.hidden = false;
  }

  /** 把 wfBrdRows 画成那张表：行是现建的，读数（试抓那列）也来自本地副本。 */
  function wfRenderBoards(issues) {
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
    wfRenderBrdIssues(issues || []);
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
    rm.title = '删掉这一行（要点「保存全部」才落到盘上）';
    rm.textContent = '删';
    rm.addEventListener('click', function () {
      wfBrdRows.splice(i, 1);
      wfRenderBoards(currentBrdIssues());
      setBrdStatus('已删掉一行，还没保存：按「保存全部」才会落到盘上。', 'warn');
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

  // currentBrdIssues 删行/改行后重画时沿用服务端上一次的点名（前端不自己重算判定）。
  var wfBrdLastIssues = [];
  function currentBrdIssues() { return wfBrdLastIssues; }

  function wfBrdAddRow() {
    wfBrdRows.push({ type: '', token: '', base_url: '', limit: 0, probe: '' });
    wfRenderBoards(currentBrdIssues());
    setBrdStatus('加了一行，还没保存：填好按「保存全部」。', '');
  }

  /** PUT 的 body：只带那四格（probe 是屏上的读数，不发）。键名与 BoardSpec 的 json tag 一致。 */
  function wfBrdBody() {
    return wfBrdRows.map(function (r) {
      return { type: r.type, token: r.token, base_url: r.base_url, limit: r.limit };
    });
  }

  /** 保存整张清单：成功后用服务端回的那一份重画（归一化后的类型与标识由它定）。 */
  function wfBrdSave() {
    if (wfBrdBusy) return;
    var btn = $('#wfBoardsSave');
    wfBrdBusy = true;
    if (btn) btn.disabled = true;
    setBrdStatus('正在保存…', '');
    api('PUT', '/api/ai/workflows/boards', wfBrdBody()).then(function (d) {
      wfBrdRows = (d && d.boards || []).map(wfBrdNorm);
      wfBrdLastIssues = (d && d.issues) || [];
      wfRenderBoards(wfBrdLastIssues);
      setBrdStatus('已保存到盘上。' + brdSummary(d || {}), (wfBrdLastIssues.length ? 'warn' : 'ok'));
      toast('招聘源已保存，下一轮自动投递就现读它', 'ok');
    }).catch(function (e) {
      // 服务端整批校验：第 N 条哪一格不对它就说哪一格。屏上那几行保持原样等用户改。
      setBrdStatus('保存失败：' + ((e && e.message) || '服务未响应'), 'err');
    }).then(function () {
      wfBrdBusy = false;
      if (btn) btn.disabled = false;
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
