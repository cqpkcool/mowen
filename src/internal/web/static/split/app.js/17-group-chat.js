  // ============================================================ 员工群聊（2026-11-19）
  //
  // DS-Bot 群聊语义在 mowen-go-v 的落地面。后端已经把 Room/ledger/runRound/openingCall
  // 搬进 internal/groupchat；这一片只管把那套账本画出来，并把用户的话递进去。
  //
  // 架构约束（别在这里破）：
  //   · 面板 #modalGroupChat 是 .modal.region.tabbed，开合只走 12f 的 WORK_TABS（key: chat）；
  //   · 左下角「更多 → 服务 → 群聊」由本片运行时注入 —— 01-head-layout 已贴 1000 行围栏；
  //   · 每个成员仍由后端用 gc-<群>-<worker> 独立 session 跑自己的画布，前端不缓存成员上下文；
  //   · 账本更新走既有 /status-stream 的 group_chat 事件（接线在 03），不另开 SSE、不轮询。
  //
  // 本片排在 17-testrun-boot-tail.js 之前：后者才合上 app.js 最外层 IIFE，
  // 这里要复用同一个闭包里的 $ / el / api / toast / fail / closeTsMenu / workTabOpen。

  var GC_API = '/api/ai/groups';

  var gcState = {
    groups: [],
    currentId: '',
    lines: [],
    lastSeq: 0,
    workers: [],
    slots: [],
    roundId: '',
    atStart: -1,
    atIndex: 0,
    atItems: [],
    bound: false,
    statusTimer: 0
  };

  /** 左下角菜单入口：运行时插进「服务」那一组，不碰已到 999 行的 01-head-layout。 */
  function gcInjectMenu() {
    if ($('#tsMenuGroupChat')) return;
    var box = $('#tsMenuGroupService');
    if (!box) return;
    var sub = box.querySelector('.ctx-sub');
    if (!sub) return;
    var item = document.createElement('div');
    item.className = 'ctx-item';
    item.setAttribute('id', 'tsMenuGroupChat');
    item.innerHTML = '<svg class="i-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><circle cx="5.3" cy="6" r="2"/><circle cx="11" cy="6.6" r="1.7"/><path d="M2 12.5c0-1.8 1.5-2.9 3.3-2.9s3.3 1.1 3.3 2.9"/><path d="M9.2 12.5c0-1.4.8-2.3 2-2.3s1.9.9 1.9 2.3"/></svg><span>群聊</span>';
    sub.appendChild(item);
  }

  function gcOpen() {
    closeTsMenu();
    workTabOpen('chat');
  }

  /** WORK_TABS 每次切到这一页都跑：DOM 常驻，读数会过期。 */
  function gcOnShow() {
    gcInjectMenu();
    gcBindGlobal();
    gcLoadWorkers().then(gcLoadGroups).catch(fail);
  }

  function gcLoadWorkers() {
    return api('GET', API).then(function (list) {
      gcState.workers = (list || []).map(function (w) {
        return { id: w.id, name: w.name || w.id };
      });
      gcRenderNewMembers();
      if (gcState.currentId) gcRenderSettings();
    });
  }

  function gcLoadGroups() {
    return api('GET', GC_API).then(function (d) {
      gcState.groups = (d && d.groups) || [];
      gcRenderGroups();
      var id = gcState.currentId;
      if (id && !gcFindGroup(id)) id = '';
      if (!id && gcState.groups.length) id = gcState.groups[0].id;
      if (!id) {
        gcClearSelection();
        return null;
      }
      return gcSelect(id, false);
    });
  }

  function gcFindGroup(id) {
    for (var i = 0; i < gcState.groups.length; i++) {
      if (gcState.groups[i].id === id) return gcState.groups[i];
    }
    return null;
  }

  function gcWorkerName(id, group) {
    for (var i = 0; i < gcState.workers.length; i++) {
      if (gcState.workers[i].id === id) return gcState.workers[i].name;
    }
    if (group && group.members) {
      for (var j = 0; j < group.members.length; j++) {
        if (group.members[j].id === id && group.members[j].name) return group.members[j].name;
      }
    }
    return id;
  }

  function gcRenderGroups() {
    var box = $('#gcGroupList');
    if (!box) return;
    box.innerHTML = '';
    if (!gcState.groups.length) {
      box.appendChild(el('div', 'gc-empty', '还没有群聊，点「+」建一个。'));
      return;
    }
    gcState.groups.forEach(function (g) {
      var item = el('div', 'gc-group-item' + (g.id === gcState.currentId ? ' active' : ''));
      item.setAttribute('data-id', g.id);
      item.appendChild(el('div', 'gc-group-name', g.name || '未命名群'));
      var mode = g.mode === 'everyone' ? '全员轮流' : '管理员模式';
      item.appendChild(el('div', 'gc-group-meta', (g.members ? g.members.length : 0) + ' 人 · ' + mode));
      box.appendChild(item);
    });
  }

  function gcClearSelection() {
    gcState.currentId = '';
    gcState.lines = [];
    gcState.lastSeq = 0;
    gcState.slots = [];
    gcState.roundId = '';
    var title = $('#gcTitle'); if (title) title.textContent = '选择一个群聊';
    var stream = $('#gcStream');
    if (stream) {
      stream.innerHTML = '';
      stream.appendChild(el('div', 'gc-empty', '左栏选择群聊，或点「+」建一个。'));
    }
    var composer = $('#gcComposer'); if (composer) composer.hidden = true;
    var right = $('#gcRight'); if (right) right.hidden = true;
    var stop = $('#gcStop'); if (stop) stop.hidden = true;
    var state = $('#gcRoundState'); if (state) state.textContent = '';
    gcRenderGroups();
  }

  function gcSelect(id, force) {
    var changed = force || gcState.currentId !== id;
    gcState.currentId = id;
    if (changed) {
      gcState.lines = [];
      gcState.lastSeq = 0;
      gcState.slots = [];
      gcState.roundId = '';
    }
    gcRenderGroups();
    gcRenderSelection();
    gcLoadLines();
    gcLoadStatus();
  }

  function gcRenderSelection() {
    var g = gcFindGroup(gcState.currentId);
    var composer = $('#gcComposer');
    var right = $('#gcRight');
    if (!g) {
      if (composer) composer.hidden = true;
      if (right) right.hidden = true;
      return;
    }
    if (composer) composer.hidden = false;
    if (right) right.hidden = false;
    var title = $('#gcTitle');
    if (title) title.textContent = g.name + (g.idlePaused ? '（空转暂停）' : '');
    gcRenderLines();
    gcRenderSettings();
    gcRenderStatus();
  }

  function gcRenderLines() {
    var box = $('#gcStream');
    if (!box) return;
    var nearBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 48;
    box.innerHTML = '';
    if (!gcState.lines.length) {
      box.appendChild(el('div', 'gc-empty', '这个群还没有消息，先说一句吧。'));
      return;
    }
    gcState.lines.forEach(function (line) { box.appendChild(gcLineNode(line)); });
    if (nearBottom) box.scrollTop = box.scrollHeight;
  }

  function gcLineNode(line) {
    var kind = line.kind || '';
    var sys = kind === 'notice' || kind === 'working' || kind === 'done' ||
      kind === 'pass' || kind === 'stopped' || kind === 'failed';
    var mine = kind === 'anchor' || line.who === 'User';
    var cls = sys ? 'gc-msg gc-msg-sys' : (mine ? 'gc-msg gc-msg-user' : 'gc-msg gc-msg-member');
    var node = el('div', cls);
    if (!sys) node.appendChild(el('div', 'gc-msg-who', mine ? '我' : (line.who || '成员')));
    var text = line.text || (kind === 'pass' ? '（沉默 / PASS）' : '');
    node.appendChild(el('div', 'gc-msg-text', text));
    if (line.at) node.setAttribute('title', new Date(line.at).toLocaleString());
    return node;
  }

  function gcAppendLine(line) {
    if (!line || typeof line.seq !== 'number') return;
    if (line.seq > gcState.lastSeq) gcState.lastSeq = line.seq;
    for (var i = 0; i < gcState.lines.length; i++) {
      if (gcState.lines[i].seq === line.seq) return;
    }
    gcState.lines.push(line);
    gcState.lines.sort(function (a, b) { return a.seq - b.seq; });
    if (gcState.lines.length > 400) gcState.lines.shift();
    gcRenderLines();
  }

  function gcLoadLines() {
    var id = gcState.currentId;
    if (!id) return;
    var url = GC_API + '/' + encodeURIComponent(id) + '/lines';
    if (gcState.lastSeq > 0) url += '?since=' + gcState.lastSeq;
    api('GET', url).then(function (d) {
      if (id !== gcState.currentId) return;
      var lines = (d && d.lines) || [];
      if (!gcState.lines.length && lines.length > 200) lines = lines.slice(-200);
      lines.forEach(gcAppendLine);
      if (d && typeof d.lastSeq === 'number' && d.lastSeq > gcState.lastSeq) gcState.lastSeq = d.lastSeq;
    }).catch(function () {});
  }

  function gcLoadStatus() {
    var id = gcState.currentId;
    if (!id) return;
    api('GET', GC_API + '/' + encodeURIComponent(id) + '/status').then(function (d) {
      if (id !== gcState.currentId) return;
      gcApplySlots(d || {});
    }).catch(function () {});
  }

  function gcApplySlots(d) {
    gcState.roundId = d.roundId || '';
    gcState.slots = d.slots || [];
    gcRenderStatus();
  }

  function gcSlotLabel(status) {
    switch (status) {
      case 'speaking': return '正在发言';
      case 'waiting': return '等待中';
      case 'working': return '处理中';
      case 'passed': return '沉默';
      case 'missed': return '超时';
      case 'failed': return '失败';
      default: return status || '';
    }
  }

  function gcRenderStatus() {
    var state = $('#gcRoundState');
    var stop = $('#gcStop');
    if (!state || !stop) return;
    stop.hidden = !gcState.roundId;
    if (!gcState.roundId) { state.textContent = ''; return; }
    var live = [];
    gcState.slots.forEach(function (s) {
      if (s.status === 'speaking' || s.status === 'waiting' || s.status === 'working') {
        live.push((s.name || s.workerId) + '（' + gcSlotLabel(s.status) + '）');
      }
    });
    state.textContent = live.length ? '轮次进行中 · ' + live.join('、') : '轮次进行中';
  }

  function gcScheduleStatus() {
    if (gcState.statusTimer) clearTimeout(gcState.statusTimer);
    gcState.statusTimer = setTimeout(function () {
      gcState.statusTimer = 0;
      gcLoadStatus();
    }, 200);
  }

  /** 状态流事件（03 的 onStatusDataEvent 转过来）：payload = {groupId, line} 或 {groupId, roundId, slots}。 */
  function gcOnStream(payload) {
    if (!payload || !payload.groupId || payload.groupId !== gcState.currentId) return;
    if (payload.line) gcAppendLine(payload.line);
    if (payload.roundId !== undefined) gcApplySlots(payload);
    gcScheduleStatus();
  }

  function gcUnionIds(group) {
    var ids = [];
    gcState.workers.forEach(function (w) { if (ids.indexOf(w.id) < 0) ids.push(w.id); });
    if (group && group.members) {
      group.members.forEach(function (m) {
        var id = typeof m === 'string' ? m : m.id;
        if (id && ids.indexOf(id) < 0) ids.push(id);
      });
    }
    return ids;
  }

  function gcMemberRow(id, checked, name, onChange) {
    var row = el('label', 'gc-member-row');
    var cb = document.createElement('input');
    cb.type = 'checkbox';
    cb.value = id;
    cb.checked = !!checked;
    row.appendChild(cb);
    row.appendChild(document.createTextNode(' ' + (name || id)));
    if (onChange) cb.addEventListener('change', onChange);
    return row;
  }

  function gcFillAdminSelect(sel, ids, current, group) {
    if (!sel) return;
    sel.innerHTML = '';
    var empty = document.createElement('option');
    empty.value = '';
    empty.textContent = '（不设管理员）';
    sel.appendChild(empty);
    ids.forEach(function (id) {
      var opt = document.createElement('option');
      opt.value = id;
      opt.textContent = gcWorkerName(id, group);
      sel.appendChild(opt);
    });
    sel.value = current && ids.indexOf(current) >= 0 ? current : '';
  }

  function gcRenderNewMembers() {
    var box = $('#gcNewMembers');
    if (!box) return;
    box.innerHTML = '';
    if (!gcState.workers.length) {
      box.appendChild(el('div', 'gc-empty', '还没有员工，先去左侧建一个。'));
      return;
    }
    gcState.workers.forEach(function (w) {
      box.appendChild(gcMemberRow(w.id, false, w.name));
    });
  }

  function gcRenderSettings() {
    var g = gcFindGroup(gcState.currentId);
    if (!g) return;
    var name = $('#gcSetName'); if (name) name.value = g.name || '';
    var mode = $('#gcSetMode'); if (mode) mode.value = g.mode === 'everyone' ? 'everyone' : 'admin';
    var notice = $('#gcSetNotice'); if (notice) notice.value = g.notice || '';

    var ids = gcUnionIds(g);
    var chosen = [];
    if (g.members) {
      g.members.forEach(function (m) {
        var id = typeof m === 'string' ? m : m.id;
        chosen.push(id);
      });
    }
    var list = $('#gcSetMembers');
    if (list) {
      list.innerHTML = '';
      ids.forEach(function (id) {
        list.appendChild(gcMemberRow(id, chosen.indexOf(id) >= 0, gcWorkerName(id, g), function () {
          gcFillAdminSelect($('#gcSetAdmin'), gcChecked('#gcSetMembers'), g.adminId || '', g);
        }));
      });
    }
    gcFillAdminSelect($('#gcSetAdmin'), chosen, g.adminId || '', g);
  }

  function gcChecked(rootSel) {
    var out = [];
    $$(rootSel + ' input[type=checkbox]:checked').forEach(function (cb) { out.push(cb.value); });
    return out;
  }

  function gcOpenNew() {
    gcRenderNewMembers();
    var name = $('#gcNewName'); if (name) name.value = '';
    var mode = $('#gcNewMode'); if (mode) mode.value = 'admin';
    gcFillAdminSelect($('#gcNewAdmin'), [], '', null);
    var dlg = $('#gcNewDlg'); if (dlg) dlg.hidden = false;
  }

  function gcCloseNew() {
    var dlg = $('#gcNewDlg'); if (dlg) dlg.hidden = true;
  }

  function gcCreateGroup() {
    var nameEl = $('#gcNewName');
    var name = nameEl ? nameEl.value.trim() : '';
    if (!name) { toast('给群起个名字', 'warn'); if (nameEl) nameEl.focus(); return; }
    var ids = gcChecked('#gcNewMembers');
    if (ids.length < 2) { toast('群聊至少选 2 位员工', 'warn'); return; }
    var modeEl = $('#gcNewMode');
    var adminEl = $('#gcNewAdmin');
    api('POST', GC_API, {
      name: name,
      mode: modeEl ? modeEl.value : 'admin',
      adminId: adminEl ? adminEl.value : '',
      memberIds: ids
    }).then(function (g) {
      gcCloseNew();
      return gcLoadGroups().then(function () { return gcSelect(g.id, true); });
    }).then(function () {
      toast('群已创建', 'ok');
    }).catch(fail);
  }

  function gcSaveSettings() {
    var g = gcFindGroup(gcState.currentId);
    if (!g) return;
    var nameEl = $('#gcSetName');
    var name = nameEl ? nameEl.value.trim() : '';
    if (!name) { toast('群名不能为空', 'warn'); if (nameEl) nameEl.focus(); return; }
    var ids = gcChecked('#gcSetMembers');
    if (ids.length < 2) { toast('群聊至少保留 2 位员工', 'warn'); return; }
    var modeEl = $('#gcSetMode');
    var noticeEl = $('#gcSetNotice');
    var adminEl = $('#gcSetAdmin');
    api('PUT', GC_API + '/' + encodeURIComponent(g.id), {
      name: name,
      mode: modeEl ? modeEl.value : g.mode,
      notice: noticeEl ? noticeEl.value : '',
      adminId: adminEl ? adminEl.value : '',
      memberIds: ids
    }).then(function (updated) {
      for (var i = 0; i < gcState.groups.length; i++) {
        if (gcState.groups[i].id === updated.id) gcState.groups[i] = updated;
      }
      gcRenderGroups();
      gcRenderSelection();
      toast('群设置已保存', 'ok');
    }).catch(fail);
  }

  function gcDeleteGroup() {
    var g = gcFindGroup(gcState.currentId);
    if (!g) return;
    confirmDialog('确定解散群聊「' + g.name + '」？\n账本一并删除，不可恢复。').then(function (ok) {
      if (!ok) return;
      return api('DELETE', GC_API + '/' + encodeURIComponent(g.id)).then(function () {
        gcState.currentId = '';
        return gcLoadGroups();
      }).then(function () { toast('群已解散', 'ok'); });
    }).catch(fail);
  }

  function gcSend() {
    var g = gcFindGroup(gcState.currentId);
    var ta = $('#gcInput');
    if (!g || !ta) return;
    var text = ta.value.trim();
    if (!text) { toast('写点什么再发', 'warn'); return; }
    ta.disabled = true;
    api('POST', GC_API + '/' + encodeURIComponent(g.id) + '/post', { text: text }).then(function (d) {
      ta.value = '';
      gcHideAt();
      if (d && d.line) gcAppendLine(d.line);
      gcScheduleStatus();
    }).catch(fail).then(function () { ta.disabled = false; });
  }

  function gcStopRound() {
    var id = gcState.currentId;
    if (!id) return;
    api('POST', GC_API + '/' + encodeURIComponent(id) + '/stop', {}).then(function () {
      gcLoadStatus();
      toast('已请求停止本轮', 'ok');
    }).catch(fail);
  }

  // -------- @ 点名菜单：与后端 mentions.go 同名匹配，长名优先由后端负责 --------

  function gcHideAt() {
    var menu = $('#gcAtMenu');
    if (menu) menu.hidden = true;
    gcState.atStart = -1;
    gcState.atIndex = 0;
    gcState.atItems = [];
  }

  function gcAtOptions(query) {
    var opts = [{ name: '所有人' }];
    gcState.workers.forEach(function (w) { opts.push({ name: w.name }); });
    var q = (query || '').replace(/\s+/g, '').toLowerCase();
    if (!q) return opts;
    return opts.filter(function (o) {
      return (o.name || '').replace(/\s+/g, '').toLowerCase().indexOf(q) >= 0;
    });
  }

  function gcRenderAtMenu() {
    var menu = $('#gcAtMenu');
    if (!menu) return;
    var opts = gcAtOptions(gcState.atQuery || '');
    gcState.atItems = opts;
    if (!opts.length) { gcHideAt(); return; }
    if (gcState.atIndex >= opts.length) gcState.atIndex = 0;
    menu.innerHTML = '';
    opts.forEach(function (o, i) {
      var item = el('div', 'gc-at-item' + (i === gcState.atIndex ? ' active' : ''), '@' + o.name);
      item.setAttribute('data-gc-at', String(i));
      menu.appendChild(item);
    });
    menu.hidden = false;
  }

  function gcOnInput() {
    var ta = $('#gcInput');
    if (!ta) return;
    var pos = ta.selectionStart;
    var before = ta.value.slice(0, pos);
    var m = before.match(/(^|\s)@([^\s@]*)$/);
    if (!m) { gcHideAt(); return; }
    gcState.atStart = pos - m[2].length - 1;
    gcState.atQuery = m[2];
    gcState.atIndex = 0;
    gcRenderAtMenu();
  }

  function gcPickAt(index) {
    var ta = $('#gcInput');
    var opt = gcState.atItems[index];
    if (!ta || !opt || gcState.atStart < 0) return;
    var pos = ta.selectionStart;
    var prefix = ta.value.slice(0, gcState.atStart);
    var suffix = ta.value.slice(pos);
    var insert = '@' + opt.name + ' ';
    ta.value = prefix + insert + suffix;
    var caret = prefix.length + insert.length;
    ta.focus();
    ta.setSelectionRange(caret, caret);
    gcHideAt();
  }

  function gcMoveAt(delta) {
    if (!gcState.atItems.length) return false;
    var n = gcState.atItems.length;
    gcState.atIndex = (gcState.atIndex + delta + n) % n;
    gcRenderAtMenu();
    return true;
  }

  function gcOnInputKey(e) {
    if (e.key === 'ArrowDown') { if (gcMoveAt(1)) e.preventDefault(); return; }
    if (e.key === 'ArrowUp') { if (gcMoveAt(-1)) e.preventDefault(); return; }
    if (e.key === 'Escape') { gcHideAt(); return; }
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      if (gcState.atItems.length && gcState.atStart >= 0) gcPickAt(gcState.atIndex);
      else gcSend();
    }
  }

  /** 全局点击委托：菜单/面板/动态账本行都不常驻，只在 IIFE 顶层接一次。 */
  function gcBindGlobal() {
    if (gcState.bound) return;
    gcState.bound = true;

    document.addEventListener('click', function (e) {
      var t = e.target && e.target.closest ? e.target : null;
      if (!t) return;

      if (t.closest('#tsMenuGroupChat')) { e.preventDefault(); gcOpen(); return; }

      var at = t.closest('[data-gc-at]');
      if (at) { e.preventDefault(); gcPickAt(parseInt(at.getAttribute('data-gc-at'), 10) || 0); return; }

      if (t.closest('#gcNew')) { gcOpenNew(); return; }
      if (t.closest('#gcReload')) { gcLoadGroups().catch(fail); return; }
      if (t.closest('#gcNewClose') || t.closest('#gcNewCancel')) { gcCloseNew(); return; }
      if (t.closest('#gcNewCreate')) { gcCreateGroup(); return; }
      if (t.closest('#gcSend')) { gcSend(); return; }
      if (t.closest('#gcStop')) { gcStopRound(); return; }
      if (t.closest('#gcSaveSettings')) { gcSaveSettings(); return; }
      if (t.closest('#gcDelete')) { gcDeleteGroup(); return; }
      if (t.id === 'gcNewDlg') { gcCloseNew(); return; }

      var item = t.closest('#gcGroupList .gc-group-item');
      if (item) { gcSelect(item.getAttribute('data-id'), false); return; }

      if (!t.closest('#gcAtMenu') && !t.closest('#gcInput')) gcHideAt();
    });

    var ta = $('#gcInput');
    if (ta) {
      ta.addEventListener('input', gcOnInput);
      ta.addEventListener('keydown', gcOnInputKey);
    }
  }

  // 面板与菜单都在静态标记里，入口绑定可以现在做；真正的读数等切到这一页再拉。
  gcInjectMenu();
  gcBindGlobal();
