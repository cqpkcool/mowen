  // ═══════════════════════════════════════════════════════════════
  // 16p-view-find.js — 命令总线的「查找 / 替换」执行器
  //
  // 形状抄 roe-desktop 的 writer_find / writer_replace_all（main.rs:6119/6177），
  // 录入条抄 08g 的 fmFindControl：内联挂在功能区与内容之间，不弹窗（用户裁定）。
  // 预览只读：替换改的是**屏上这份 DOM**，回执里明说「预览内替换，不写入文件」。
  // ═══════════════════════════════════════════════════════════════

  /** 清掉上一轮描痕：把 mark 里的文字节点放回原位再 normalize，避免反复切碎。 */
  function ovFindClear(panel) {
    ovQA(panel, 'mark.ov-hit').forEach(function (m) {
      var par = m.parentNode;
      if (!par) return;
      while (m.firstChild) par.insertBefore(m.firstChild, m);
      par.removeChild(m);
      par.normalize();
    });
  }

  /** 内容里可搜的文本节点（先收齐再动 DOM，边走边插会指数翻）。
   *  Word 一份文档是 N 张纸：搜「这份文件」就得遍历每一张，只搜第一个宿主会漏掉
   *  第二页往后的全部命中（症状是「找到 3 处」而文档里明明有三十处）。 */
  function ovFindTextNodes(panel, kind) {
    var out = [];
    ovBodies(panel, kind).forEach(function (host) {
      var walk = document.createTreeWalker(host, NodeFilter.SHOW_TEXT, {
        acceptNode: function (n) {
          return (n.data || '').length ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_REJECT;
        }
      });
      var n;
      while ((n = walk.nextNode())) out.push(n);
    });
    return out;
  }

  /** 现找一遍：按词重包 <mark>，跳到第一条，状态栏报命中数。 */
  function ovFindRun(panel, kind, key, q) {
    var os = ovState(key);
    var word = String(q == null ? '' : q).trim().toLowerCase();
    os.q = word;
    os.hits = [];
    os.hit = -1;
    ovFindClear(panel);
    if (word) {
      ovFindTextNodes(panel, kind).forEach(function (n) {
        var s = n.data || '', low = s.toLowerCase(), at = low.indexOf(word);
        if (at < 0) return;
        var frag = document.createDocumentFragment(), cursor = 0;
        while (at >= 0) {
          if (at > cursor) frag.appendChild(document.createTextNode(s.slice(cursor, at)));
          var m = document.createElement('mark');
          m.className = 'ov-hit';
          m.textContent = s.slice(at, at + word.length);
          frag.appendChild(m);
          os.hits.push(m);
          cursor = at + word.length;
          at = low.indexOf(word, cursor);
        }
        if (cursor < s.length) frag.appendChild(document.createTextNode(s.slice(cursor)));
        n.parentNode.replaceChild(frag, n);
      });
      if (os.hits.length) ovFindGoto(panel, kind, key, 0);
    }
    ovFindCount(panel, kind, key);
  }

  /** 命中读数：状态栏回执位里写「n/m · 关键词」。 */
  function ovFindCount(panel, kind, key) {
    var os = ovState(key);
    var cnt = ovQ(panel, '.ov-bar-count');
    if (cnt) cnt.textContent = os.q ? (os.hits.length ? (os.hit + 1) + '/' + os.hits.length : '无匹配') : '';
    if (os.q) ovNote(panel, kind,
      os.hits.length ? ('找到 ' + os.hits.length + ' 处「' + os.q + '」') : ('没有找到「' + os.q + '」'),
      !os.hits.length);
  }

  /** 上一处 / 下一处：环绕走，整屏滚到命中并把当前那条单独点亮。 */
  function ovFindGoto(panel, kind, key, i) {
    var os = ovState(key);
    if (!os.hits.length) return;
    os.hit = ((i % os.hits.length) + os.hits.length) % os.hits.length;
    os.hits.forEach(function (m, k) { m.classList.toggle('ov-hit-on', k === os.hit); });
    var cur = os.hits[os.hit];
    if (cur && cur.scrollIntoView) cur.scrollIntoView({ block: 'center', inline: 'nearest' });
    ovFindCount(panel, kind, key);
  }

  /** Enter / 上下一枚按钮：按方向走一步。 */
  function ovFindStep(panel, kind, key, dir) {
    var os = ovState(key);
    if (!os.hits.length) return;
    ovFindGoto(panel, kind, key, os.hit + dir);
  }

  /** 预览内替换：把当前命中（或全部命中）的文字换成用户给的那串，不碰文件。 */
  function ovFindReplace(panel, kind, key, text, all) {
    var os = ovState(key);
    if (!os.hits.length) { ovNote(panel, kind, '没有可替换的命中，请先查找', true); return 0; }
    var picked = all ? os.hits.slice() : [os.hits[os.hit] || os.hits[0]];
    picked.forEach(function (m) { m.textContent = text; m.classList.add('ov-replaced'); });
    ovNote(panel, kind, '预览内替换了 ' + picked.length + ' 处（不写入文件）');
    return picked.length;
  }

  /** 收起查找条并清描痕。 */
  function ovFindBarClose(panel, kind, key) {
    var bar = ovQ(panel, '.ov-bar');
    if (bar) bar.parentNode.removeChild(bar);
    ovFindClear(panel);
    var os = ovState(key);
    os.hits = []; os.hit = -1; os.q = ''; os.findMode = '';
  }

  /** 打开（或改模式）内联查找条：只有一条，并把焦点交给当前模式的录入框。 */
  function ovFindBar(panel, kind, key, mode) {
    var os = ovState(key);
    os.findMode = mode || 'find';
    var bar = ovQ(panel, '.ov-bar');
    if (!bar) {
      bar = el('div', 'ov-bar');
      var inp = el('input', 'ov-bar-input');
      inp.type = 'text';
      inp.placeholder = mode === 'replace' ? '查找 / 替换内容' : '查找内容';
      inp.setAttribute('aria-label', '查找内容');
      var rep = el('input', 'ov-bar-replace');
      rep.type = 'text';
      rep.placeholder = '替换为';
      rep.setAttribute('aria-label', '替换为');
      var prev = el('button', 'ov-bar-btn', '‹');
      prev.type = 'button'; prev.title = '上一处';
      var next = el('button', 'ov-bar-btn', '›');
      next.type = 'button'; next.title = '下一处';
      var go = el('button', 'ov-bar-btn ov-bar-go', '替换');
      go.type = 'button'; go.title = '替换当前 / 全部';
      var cnt = el('span', 'ov-bar-count', '');
      var close = el('button', 'ov-bar-btn ov-bar-close', '×');
      close.type = 'button'; close.title = '关闭查找';
      bar.appendChild(inp); bar.appendChild(rep); bar.appendChild(prev);
      bar.appendChild(next); bar.appendChild(go); bar.appendChild(cnt); bar.appendChild(close);
      var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace, .pv-body');
      (ws || ovBody(panel, kind)).parentNode.insertBefore(bar, ws || ovBody(panel, kind));
      inp.addEventListener('input', function () { ovFindRun(panel, kind, key, inp.value); });
      inp.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); ovFindStep(panel, kind, key, e.shiftKey ? -1 : 1); }
        if (e.key === 'Escape') { ovFindBarClose(panel, kind, key); }
      });
      prev.addEventListener('click', function () { ovFindStep(panel, kind, key, -1); });
      next.addEventListener('click', function () { ovFindStep(panel, kind, key, 1); });
      go.addEventListener('click', function () { ovFindReplace(panel, kind, key, rep.value, false); });
      close.addEventListener('click', function () { ovFindBarClose(panel, kind, key); });
    }
    bar.classList.toggle('ov-bar-replace-on', mode === 'replace');
    var f = ovQ(bar, mode === 'replace' ? '.ov-bar-replace' : '.ov-bar-input');
    if (f) {
      f.focus();
      if (f.setSelectionRange) f.setSelectionRange(f.value.length, f.value.length);
    }
    return bar;
  }
