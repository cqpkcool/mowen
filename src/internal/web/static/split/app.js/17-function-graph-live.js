/* 17-function-graph-live.js — Function Graph「看得见」三件套
 *  ① 节点执行动态高亮：跑到哪一步，画布上对应节点就亮起（running / ok / err / skip）。
 *  ② 结构化数据展示：把工具返回从一坨 JSON 变成可读的表格 / 卡片 / 键值。
 *  ③ 结果导出 Word：把本次运行各节点结果打包成 .docx 下载。
 *
 * 由主片 fgRunTest / fgAppendResult 在运行时调用；函数声明跨分片 hoist 可见。
 * 全部纯前端，无后端依赖；任何异常都降级为原始文本，绝不影响运行链本身。
 */

/* ---------- ① 节点执行动态高亮 ---------- */
// state: pending | running | ok | err | skip；id 是 node id。找不到节点就静默。
// pending = 已排入本次运行队列、还没轮到（登录门禁/排队阶段也要让画布看得见「在运行」）。
function fgLiveNode(id, state) {
  if (!id) return;
  var d = document.querySelector('.fg-node[data-fg-node="' + (window.CSS && CSS.escape ? CSS.escape(id) : id) + '"]');
  if (!d) return;
  // skip 是终态：分支跳过后不能被后续的 ok 覆盖。
  if (state === 'ok' && d.classList.contains('fg-live-skip')) return;
  d.classList.remove('fg-live-pending', 'fg-live-running', 'fg-live-ok', 'fg-live-err', 'fg-live-skip');
  if (!state) return;
  d.classList.add('fg-live-' + state);
  var badge = d.querySelector('.fg-live-badge');
  if (!badge) {
    badge = document.createElement('span');
    badge.className = 'fg-live-badge';
    (d.querySelector('.fg-nhead') || d).appendChild(badge);
  }
  badge.textContent = state === 'pending' ? '·' : state === 'running' ? '⟳' : state === 'ok' ? '✓' : state === 'err' ? '✗' : '⊘';
  badge.setAttribute('data-live-state', state);
}
// 点「运行测试」就把整条拓扑链标成待运行：登录门禁/排队期间画布不再是死的。
function fgLivePendingAll(ids) {
  ids.forEach(function (id) { fgLiveNode(id, 'pending'); });
}
// 收尾时只摘掉还没轮到的 pending，不碰已经落定的 ok/err/skip。
function fgLiveDropPending(ids) {
  ids.forEach(function (id) {
    var d = document.querySelector('.fg-node[data-fg-node="' + (window.CSS && CSS.escape ? CSS.escape(id) : id) + '"]');
    if (d && d.classList.contains('fg-live-pending')) fgLiveNode(id, null);
  });
}
function fgLiveClear() {
  document.querySelectorAll('.fg-node').forEach(function (d) {
    d.classList.remove('fg-live-pending', 'fg-live-running', 'fg-live-ok', 'fg-live-err', 'fg-live-skip');
    var b = d.querySelector('.fg-live-badge'); if (b) b.remove();
  });
}
// 把一步执行包成「先亮 running，再按结果亮 ok/err」；skip 终态不被覆盖（见 fgLiveNode）。
function fgLiveWrap(id, fn) {
  return function () {
    fgLiveNode(id, 'running');
    return Promise.resolve().then(fn).then(function (v) {
      fgLiveNode(id, 'ok'); return v;
    }, function (e) {
      fgLiveNode(id, 'err'); throw e;
    });
  };
}

/* ---------- ② 结构化数据展示 ---------- */
// 把任意工具返回渲染成可读 HTML：数组→表格、对象→键值卡、字符串→原样。
function fgRenderResultData(data) {
  var obj = data;
  if (typeof obj === 'string') {
    try { obj = JSON.parse(obj); } catch (e) { return null; } // 非 JSON 字符串走原样 <pre>
  }
  if (obj === null || obj === undefined) return null;

  // 真错误文本（形如 "xxx 执行异常"/"等待…失败"/"context deadline exceeded"）保持原样
  if (typeof obj === 'string') return null;

  // 数组 → 表格（小红书 feeds / notifications / comments 等）
  if (Array.isArray(obj)) {
    if (!obj.length) return '<div class="fg-data-empty">（空列表 · 0 条）</div>';
    return fgDataTable(obj);
  }
  if (typeof obj === 'object') {
    // 常见「包裹数组」：{feeds:[...]}, {notes:[...]}, {items:[...]}, {comments:[...]}
    var arrKey = null;
    ['feeds', 'notes', 'items', 'comments', 'notifications', 'list', 'data', 'results'].forEach(function (k) {
      if (arrKey === null && Array.isArray(obj[k])) arrKey = k;
    });
    if (arrKey) {
      var arr = obj[arrKey];
      // 工具可以在 caption 里给一句话汇总（如循环删除的轮次/成功/失败/剩余），
      // 优先显示在数据表头上，免得用户只看到 8 行明细却不知道总共删了多少。
      var head = '<div class="fg-data-cap">' + fgEsc(obj.caption || (arrKey + ' · ' + arr.length + ' 条')) + '</div>';
      if (!arr.length) return head + '<div class="fg-data-empty">（空列表）</div>';
      // 小红书推荐流/搜索：feeds[].noteCard 有标题/作者/互动数——专门渲染成人读的卡片列表。
      if (typeof fgXhsFeedsHtml === 'function') {
        var xhs = fgXhsFeedsHtml(arr);
        if (xhs) return head + xhs;
      }
      return head + fgDataTable(arr);
    }
    return fgDataKV(obj);
  }
  return null;
}
function fgEsc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
    return ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c];
  });
}
// 小红书笔记列表专用渲染：把 noteCard 里的标题/作者/点赞收藏评论/封面展开成人读的卡片行。
// 认 noteCard 或 note 两种包裹；都不是则返回 null 走通用表格。
function fgXhsFeedsHtml(rows) {
  var items = [];
  for (var i = 0; i < rows.length; i++) {
    var r = rows[i];
    var nc = r && (r.noteCard || r.note) || r;
    if (!nc || typeof nc !== 'object' || (!nc.displayTitle && !nc.title && !nc.user)) return null;
    var user = nc.user || {}, inter = nc.interactInfo || {};
    // 不嵌封面图：小红书 CDN 有防盗链，前端 <img> 直连必 403 报错。用类型角标代替。
    items.push({
      title: nc.displayTitle || nc.title || '（无标题）',
      author: user.nickname || user.nickName || '',
      liked: inter.likedCount || '0',
      collected: inter.collectedCount || '0',
      comment: inter.commentCount || '0',
      type: nc.type || '',
      img: ''
    });
  }
  if (!items.length) return null;
  var h = '<div class="fg-xhs-list">';
  items.forEach(function (it, i) {
    h += '<div class="fg-xhs-item">' +
      (it.img ? '<img class="fg-xhs-cover" src="' + fgEsc(it.img) + '" alt="" loading="lazy">' : '') +
      '<div class="fg-xhs-main">' +
      '<div class="fg-xhs-title">' + (i + 1) + '. ' + fgEsc(it.title) + '</div>' +
      '<div class="fg-xhs-meta">' +
      (it.author ? '<span class="fg-xhs-author">👤 ' + fgEsc(it.author) + '</span>' : '') +
      '<span>❤ ' + fgEsc(it.liked) + '</span>' +
      '<span>⭐ ' + fgEsc(it.collected) + '</span>' +
      '<span>💬 ' + fgEsc(it.comment) + '</span>' +
      (it.type ? '<span class="fg-xhs-type">' + fgEsc(it.type) + '</span>' : '') +
      '</div></div></div>';
  });
  return h + '</div>';
}

// 对象数组 → <table>：列取所有对象的键并集，单元格对象/数组压缩成 JSON 摘要。
function fgDataTable(rows) {
  var keys = [], seen = {};
  rows.slice(0, 50).forEach(function (r) {
    if (r && typeof r === 'object' && !Array.isArray(r)) {
      Object.keys(r).forEach(function (k) { if (!seen[k]) { seen[k] = 1; keys.push(k); } });
    }
  });
  if (!keys.length) {
    return '<div class="fg-data-list">' + rows.slice(0, 50).map(function (r) {
      return '<div class="fg-data-li">' + fgEsc(typeof r === 'object' ? JSON.stringify(r) : r) + '</div>';
    }).join('') + '</div>';
  }
  keys = keys.slice(0, 8); // 列太多横向挤，取前 8 列
  var h = '<div class="fg-data-scroll"><table class="fg-data-table"><thead><tr>';
  keys.forEach(function (k) { h += '<th>' + fgEsc(k) + '</th>'; });
  h += '</tr></thead><tbody>';
  rows.slice(0, 50).forEach(function (r) {
    h += '<tr>';
    keys.forEach(function (k) {
      var v = r && typeof r === 'object' ? r[k] : undefined;
      var txt = (v === undefined || v === null) ? '' :
        (typeof v === 'object' ? JSON.stringify(v) : String(v));
      if (txt.length > 120) txt = txt.slice(0, 120) + '…';
      h += '<td title="' + fgEsc(txt) + '">' + fgEsc(txt) + '</td>';
    });
    h += '</tr>';
  });
  h += '</tbody></table></div>';
  if (rows.length > 50) h += '<div class="fg-data-cap">仅显示前 50 条，共 ' + rows.length + ' 条</div>';
  return h;
}
// 单个对象 → 键值表（跳过超长 base64 字段）
function fgDataKV(obj) {
  var keys = Object.keys(obj).filter(function (k) {
    var v = obj[k];
    return !(typeof v === 'string' && v.length > 500);
  });
  if (!keys.length) return '<div class="fg-data-empty">（无可展示字段）</div>';
  var h = '<table class="fg-data-table fg-data-kv"><tbody>';
  keys.slice(0, 40).forEach(function (k) {
    var v = obj[k];
    var txt = (v === undefined || v === null) ? '' :
      (typeof v === 'object' ? JSON.stringify(v) : String(v));
    if (txt.length > 200) txt = txt.slice(0, 200) + '…';
    h += '<tr><th>' + fgEsc(k) + '</th><td>' + fgEsc(txt) + '</td></tr>';
  });
  h += '</tbody></table>';
  return h;
}

/* ---------- ③ 结果导出 Word ---------- */
// 用 Word 能打开的 HTML(.doc) 打包：无需外部库，保留了表格/标题结构。
// 用户要 .docx 时，Word/WPS 打开 .doc 后另存即可；这里优先保证"能直观看到+能存成文档"。
function fgExportRunWord() {
  if (typeof fgLastRun === 'undefined' || !fgLastRun.length) {
    if (typeof toast === 'function') toast('还没有运行结果', 'warn');
    return;
  }
  var esc = fgEsc;
  var html = '<html xmlns:o="urn:schemas-microsoft-com:office:office" ' +
    'xmlns:w="urn:schemas-microsoft-com:office:word" xmlns="http://www.w3.org/TR/REC-html40">' +
    '<head><meta charset="utf-8"><title>Function Graph 运行结果</title>' +
    '<style>' +
    'body{font-family:"Microsoft YaHei",sans-serif;font-size:11pt;color:#222;}' +
    'h1{font-size:18pt;color:#1a5c54;} h2{font-size:13pt;margin-top:18pt;border-bottom:1px solid #ccc;padding-bottom:4px;}' +
    'table{border-collapse:collapse;width:100%;margin:8px 0;font-size:10pt;}' +
    'th,td{border:1px solid #bbb;padding:4px 6px;text-align:left;vertical-align:top;}' +
    'th{background:#eef4f2;} .meta{color:#666;font-size:9pt;}' +
    '.ok{color:#1a7f5a;font-weight:bold;} .err{color:#c0392b;font-weight:bold;}' +
    'pre{white-space:pre-wrap;word-break:break-all;font-size:9pt;}' +
    '</style></head><body>';
  html += '<h1>Function Graph 运行结果</h1>';
  html += '<p class="meta">导出时间：' + new Date().toLocaleString() + ' · 共 ' + fgLastRun.length + ' 条结果</p>';
  fgLastRun.forEach(function (r, i) {
    var d = typeof r.data === 'string' ? r.data : JSON.stringify(r.data, null, 2);
    html += '<h2>' + (i + 1) + '. ' + esc(r.label) +
      ' <span class="' + (r.ok ? 'ok' : 'err') + '">' + (r.ok ? 'OK' : 'ERR') + '</span></h2>';
    if (r.args && Object.keys(r.args).length) {
      html += '<p class="meta">入参：' + esc(JSON.stringify(r.args)) + '</p>';
    }
    // 结构化数据也尽量用表格写进 Word
    var rendered = fgRenderResultDataForWord(r.data);
    if (rendered) html += rendered;
    else html += '<pre>' + esc(String(d == null ? '' : d)) + '</pre>';
  });
  html += '</body></html>';

  var blob = new Blob(['\ufeff', html], { type: 'application/msword;charset=utf-8' });
  var a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = 'FunctionGraph-运行结果-' + fgWordStamp() + '.doc';
  document.body.appendChild(a); a.click();
  setTimeout(function () { URL.revokeObjectURL(a.href); a.remove(); }, 0);
  if (typeof toast === 'function') toast('已导出 Word 文档', 'ok');
}
function fgWordStamp() {
  var d = new Date(), p = function (n) { return (n < 10 ? '0' : '') + n; };
  return '' + d.getFullYear() + p(d.getMonth() + 1) + p(d.getDate()) + '-' + p(d.getHours()) + p(d.getMinutes());
}
// Word 版结构化表格（fgRenderResultData 的 HTML 带 class，Word 不完全认，这里出干净的 table）
function fgRenderResultDataForWord(data) {
  var obj = data;
  if (typeof obj === 'string') { try { obj = JSON.parse(obj); } catch (e) { return null; } }
  if (!obj || typeof obj !== 'object') return null;
  var rows = Array.isArray(obj) ? obj : null;
  if (!rows) {
    ['feeds', 'notes', 'items', 'comments', 'notifications', 'list', 'data', 'results'].forEach(function (k) {
      if (!rows && Array.isArray(obj[k])) rows = obj[k];
    });
  }
  if (!rows || !rows.length) return null;
  // 小红书 feeds：Word 里也展开成人读列，而不是 xsecToken/noteCard 原始 JSON。
  var firstNc = rows[0] && (rows[0].noteCard || rows[0].note);
  if (firstNc && typeof firstNc === 'object' &&
      (firstNc.displayTitle || firstNc.title || firstNc.user)) {
    var h0 = '<table><thead><tr><th>#</th><th>标题</th><th>作者</th><th>点赞</th><th>收藏</th><th>评论</th></tr></thead><tbody>';
    rows.slice(0, 50).forEach(function (r, i) {
      var nc = (r && (r.noteCard || r.note)) || {}, u = nc.user || {}, it = nc.interactInfo || {};
      h0 += '<tr><td>' + (i + 1) + '</td><td>' + fgEsc(nc.displayTitle || nc.title || '') +
        '</td><td>' + fgEsc(u.nickname || u.nickName || '') + '</td><td>' + fgEsc(it.likedCount || '') +
        '</td><td>' + fgEsc(it.collectedCount || '') + '</td><td>' + fgEsc(it.commentCount || '') + '</td></tr>';
    });
    return h0 + '</tbody></table>';
  }
  var keys = [], seen = {};
  rows.slice(0, 50).forEach(function (r) {
    if (r && typeof r === 'object' && !Array.isArray(r)) {
      Object.keys(r).forEach(function (k) { if (!seen[k]) { seen[k] = 1; keys.push(k); } });
    }
  });
  if (!keys.length) return null;
  keys = keys.slice(0, 8);
  var h = '<table><thead><tr>';
  keys.forEach(function (k) { h += '<th>' + fgEsc(k) + '</th>'; });
  h += '</tr></thead><tbody>';
  rows.slice(0, 50).forEach(function (r) {
    h += '<tr>';
    keys.forEach(function (k) {
      var v = r && typeof r === 'object' ? r[k] : undefined;
      var txt = (v === undefined || v === null) ? '' : (typeof v === 'object' ? JSON.stringify(v) : String(v));
      if (txt.length > 200) txt = txt.slice(0, 200) + '…';
      h += '<td>' + fgEsc(txt) + '</td>';
    });
    h += '</tr>';
  });
  return h + '</tbody></table>';
}
