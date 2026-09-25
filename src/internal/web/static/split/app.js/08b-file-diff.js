  // ==================================================== 本轮逐行改动弹窗（#fileDiffModal）
  //
  // 改动明细那一行点开看到的是**这一轮这个文件的 +/-**，不是文件此刻的全文。数据来自影子库里
  // 那一轮的两张快照，两条入口对应两种基准（口径与后端 workspaceFileDiff 一一对应）：
  //   · 轮末收据带 messageId —— 读该轮落库的 snap_from / snap_to，看到的是当时那一轮的改动，
  //     之后每一轮再怎么写都不混进来。这是历史唯一正确的基准：拿开工快照对「现在」，
  //     第 1 轮的收据会显示到第 8 轮为止的改动，而界面上一切正常。
  //   · 运行中进度条只带 sessionId —— 后端拿开工快照对此刻现拍，与芯片上那个 +A −M 同一对端点，
  //     所以点开的行数加起来必然等于芯片的数字。
  // 后端拒了就把原因那句话原样显示，绝不画一个空 diff：空 diff 与「这个文件那一轮没改」长得一样。

  var fdEls = null;      // 弹窗壳子（首次使用时建好，之后只换 body 内容）
  var fdLastFocus = null; // 打开前的焦点：关掉后还回去，否则键盘用户回不到原来那一行

  /** fdShell 惰性建弹窗壳子。挂进 body 而不是往 index.html 里塞一段：这一支的所有内容都是现算的，
   *  壳子里没有任何静态文案，写进 HTML 只是多一处要和 JS 里的 id 对账的地方。 */
  function fdShell() {
    if (fdEls) return fdEls;
    var root = document.createElement('div');
    root.className = 'modal';
    root.id = 'fileDiffModal';
    root.hidden = true;
    root.innerHTML =
      '<div class="modal-box fd-box">' +
      '<div class="modal-head"><span class="fd-title"></span><span class="fd-sub"></span>' +
      '<button class="x" type="button" title="关闭">✕</button></div>' +
      '<div class="modal-body fd-body"></div>' +
      '</div>';
    document.body.appendChild(root);
    var close = function () { fdClose(); };
    root.querySelector('.x').addEventListener('click', close);
    // 点遮罩关闭：这是弹窗，不是页面里的一块区域，点了外面就该走。
    root.addEventListener('click', function (e) { if (e.target === root) close(); });
    document.addEventListener('keydown', function (e) {
      if (!root.hidden && e.key === 'Escape') { e.preventDefault(); close(); }
    });
    fdEls = {
      root: root,
      title: root.querySelector('.fd-title'),
      sub: root.querySelector('.fd-sub'),
      body: root.querySelector('.fd-body')
    };
    return fdEls;
  }

  function fdClose() {
    var s = fdShell();
    s.root.hidden = true;
    s.body.innerHTML = '';
    if (fdLastFocus && fdLastFocus.focus) { try { fdLastFocus.focus(); } catch (e) { /* 原节点已被重绘掉 */ } }
    fdLastFocus = null;
  }

  /** fdUrl 拼一次请求。sessionId 必须带上：后端拿它比对消息归属，光凭 messageId 就能读到
   *  别的会话那一轮的内容。 */
  function fdUrl(path, ref) {
    var sid = (ref && ref.sid) || S.sessionId || '';
    var q = '?sessionId=' + encodeURIComponent(sid) + '&path=' + encodeURIComponent(path);
    if (ref && ref.mid) q += '&messageId=' + encodeURIComponent(ref.mid);
    return API + '/' + S.worker.id + '/workspace-file-diff' + q;
  }

  /** openFileDiff 点开一个文件在本轮的逐行改动。fromRow 只为关掉后把焦点还回去。 */
  function openFileDiff(path, ref, fromRow) {
    if (!S.worker || !path) return;
    var s = fdShell();
    fdLastFocus = fromRow || null;
    s.title.textContent = path;
    s.sub.textContent = '正在读取…';
    s.body.innerHTML = '';
    s.root.hidden = false;
    api('GET', fdUrl(path, ref)).then(function (d) {
      renderFileDiff(s, d || {});
    }, function (e) {
      s.sub.textContent = '';
      s.body.innerHTML = '';
      s.body.appendChild(el('div', 'fd-note', (e && e.message) || '读取逐行改动失败'));
    });
  }

  /** fdParseHunk 一行 hunk 头 → 两端起始行号；不是 hunk 头返回 null。
   *  行号是从这里往后逐行推出来的，所以只认 git 的那种写法，认不出就把这一行当上下文，
   *  绝不让编号从 (0,0) 重新开始 —— 那会把每一行的位置说错。 */
  function fdParseHunk(line) {
    var m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
    if (!m) return null;
    return { old: Number(m[1]), neu: Number(m[2]) };
  }

  /** renderFileDiff 把一段 unified diff 画成逐行改动：两端行号 + 符号 + 原文。
   *  全部走 textContent —— patch 里是用户工作区的文件内容，拼进 innerHTML 等于让文件内容写页面。 */
  function renderFileDiff(s, d) {
    var patch = String(d.patch || '');
    var rows = [];
    var oldNo = 0, neuNo = 0, inHunk = false;
    var adds = 0, dels = 0;
    if (patch.charAt(patch.length - 1) === '\n') patch = patch.slice(0, patch.length - 1);
    patch.replace(/\r\n/g, '\n').split('\n').forEach(function (line) {
      // CRLF 文件的每一条内容行都自带一个尾部 \r（\r 属于文件内容，git 自己的分隔符才是 \n）。
      // 上面那句 /\r\n/ → \n 的归一化碰不到它：patch 的结尾 \n 已经先被切掉，最后一行的 \r
      // 就落单留在正文里 —— 逐行剥一次才对所有行都成立。
      line = line.replace(/\r$/, '');
      var h = fdParseHunk(line);
      if (h) {
        // 起点为 0 表示这一侧根本没有行（新建 / 整删），这时第一格留空而不是写 0。
        oldNo = h.old; neuNo = h.neu; inHunk = true;
        rows.push({ k: 'hunk', old: '', neu: '', text: line });
        return;
      }
      if (!inHunk) return;   // diff / index / --- / +++ 头部：路径已经在标题上，不重复占行
      var t = line.charAt(0);
      if (t === '+') { rows.push({ k: 'add', old: '', neu: neuNo, text: line.slice(1) }); neuNo++; adds++; return; }
      if (t === '-') { rows.push({ k: 'del', old: oldNo, neu: '', text: line.slice(1) }); oldNo++; dels++; return; }
      rows.push({ k: 'ctx', old: oldNo || '', neu: neuNo || '', text: line.slice(1) });
      if (oldNo) oldNo++;
      if (neuNo) neuNo++;
    });

    s.body.innerHTML = '';
    s.sub.textContent = '新增 ' + adds + ' 行 · 删除 ' + dels + ' 行';
    if (!rows.length) {
      // 两种「没有行」都要说清是哪一种：后端给了空 patch（这一轮这个文件确实没有逐行改动，
      // 比如只是权限位/重命名）与「有改动但 git 没出行」不是同一句话。
      s.body.appendChild(el('div', 'fd-note', '这一轮这个文件没有逐行改动可显示。'));
      return;
    }
    rows.forEach(function (r) {
      var row = el('div', 'fd-row fd-' + r.k);
      row.appendChild(el('span', 'fd-no', r.old));
      row.appendChild(el('span', 'fd-no', r.neu));
      row.appendChild(el('span', 'fd-sign', r.k === 'add' ? '+' : r.k === 'del' ? '-' : r.k === 'hunk' ? '' : ' '));
      row.appendChild(el('span', 'fd-text', r.text));
      s.body.appendChild(row);
    });
    if (d.truncated) {
      s.body.appendChild(el('div', 'fd-note fd-trunc', '改动过大，只显示到这里的整行为止。'));
    }
  }
