  // ============================================================ 本地待发队列
  //
  // 当前 (worker,session) 有任务在跑时，用户的新输入**不出本机**：写进 localStorage，
  // 渲染成输入框上方的列表，等这一轮 done 之后再按序推给服务端。
  //
  // 为什么不再走服务端排队（/chat/stream 的 (worker,session) FIFO）：
  //  - 消息一旦离开浏览器就回不来：刷新、换标签页、断网，用户看到的「已排队」全是假的；
  //  - 「编辑 / 删除」在服务端排队上做不到（排队期间没有任何可改的本地对象）；
  //  - 「插话」要求话还在用户手上——已经 POST 出去的消息只能排在后面，插不进正在跑的那一轮。
  // 服务端的排队能力原样保留（别的入口仍在用），只是聊天发送不再依赖它。
  //
  // 2026-09-26 卡顿整改（本节曾是主线程卡死的元凶，三条口径别改回去）：
  //  ① 落盘不进点击路径：updateQueue 只改内存 + 增量渲染，setItem 合并到 QUEUE_PERSIST_MS 一拍，
  //     卸载/切后台时 flush 兜底 —— 少了合并，长队列下每次入队都要 stringify+同步写整个多会话 map；
  //  ② 渲染按 data-qid diff：入队=追加一行、删除=摘掉一行，不再 innerHTML='' 整表重建；
  //  ③ 附件正文走旁路键 LS_CHAT_QUEUE_ATT：主 map 只存轻条目（text + nAtt），
  //     几十 KB 的 content 不参与每次落盘的 stringify。

  var CHAT_QUEUE_MAX = 200;     // 每个会话最多存 200 条，超出丢最旧的（队列是缓冲，不是存档）
  var QUEUE_RETRY_MS = 5000;    // 推送失败后的退避：状态流每 ~700ms 就会再触发一次 flush，不设退避等于死循环重投
  var QUEUE_PERSIST_MS = 400;   // 落盘合并窗口：连续入队/删除在这段时间里只持久化一次
  var _chatQueueMem = null;     // localStorage 写失败（配额 / 隐私模式）时的本次会话兜底
  var _queueAtts = null;        // itemId → 附件数组（旁路存储，持久化到 LS_CHAT_QUEUE_ATT）
  var _queueFlushing = false;   // 单飞：一次只推一条，等它投递完成再推下一条
  var _queueRetryAt = 0;        // 退避截止时间戳
  var _queuePersistTimer = null;
  var _queueDirty = false;      // 内存比 localStorage 新（有待合并的写入）
  var _queueHeld = {};          // 正在投递途中的条目 id：在飞期间旁路附件不许被清扫，否则失败重投会 bare 发

  /** 队列按会话分键：切员工/会话不能串台。 */
  function queueKey() {
    if (!S.worker) return '';
    return (S.worker.id || '') + '|' + (S.sessionId || '');
  }

  function readChatQueue() {
    if (_chatQueueMem) return _chatQueueMem;
    try {
      var j = JSON.parse(localStorage.getItem(LS_CHAT_QUEUE) || '{}');
      return (j && typeof j === 'object' && !Array.isArray(j)) ? j : {};
    } catch (e) { return {}; }
  }

  /** 写主键：内存兜底恒先更新，持久化失败只降级提示，绝不吞掉用户的话。 */
  function writeChatQueue(map) {
    _chatQueueMem = map;
    try {
      localStorage.setItem(LS_CHAT_QUEUE, JSON.stringify(map));
      return true;
    } catch (e) {
      toast('本地存储空间不足，待发送列表未能持久化（刷新后会丢失）', 'warn');
      return false;
    }
  }

  function ensureQueueAtts() {
    if (_queueAtts) return _queueAtts;
    try {
      var j = JSON.parse(localStorage.getItem(LS_CHAT_QUEUE_ATT) || '{}');
      _queueAtts = (j && typeof j === 'object' && !Array.isArray(j)) ? j : {};
    } catch (e) { _queueAtts = {}; }
    return _queueAtts;
  }

  /** 取某一行的附件：旧格式的内联字段优先，其余查旁路存储。 */
  function queueItemAtts(item) {
    if (!item) return [];
    if (item.atts && item.atts.length) return item.atts;
    return ensureQueueAtts()[item.id] || [];
  }

  /**
   * 真正落盘：收敛旧格式内联附件 → 清扫死附件 → 写两个键。
   * 只在合并窗口到点 / 页面隐藏 / 卸载时被调用，不同步挂在任何一次点击上。
   */
  function persistChatQueue() {
    if (!_queueDirty) return;
    _queueDirty = false;
    var map = _chatQueueMem || {};
    var atts = ensureQueueAtts();
    var alive = {};
    Object.keys(map).forEach(function (k) {
      var list = map[k];
      if (!Array.isArray(list)) return;
      for (var i = 0; i < list.length; i++) {
        var it = list[i];
        alive[it.id] = true;
        if (it.atts && it.atts.length) {   // 改版前存下的内联附件：顺手搬进旁路键
          atts[it.id] = it.atts;
          it.nAtt = it.atts.length;
          delete it.atts;
        }
      }
    });
    Object.keys(atts).forEach(function (id) {
      if (!alive[id] && !_queueHeld[id]) delete atts[id];
    });
    writeChatQueue(map);   // 主键自此只持久化轻条目，体积与附件字节数脱钩
    try {
      localStorage.setItem(LS_CHAT_QUEUE_ATT, JSON.stringify(atts));
    } catch (e) { /* 附件写不下就作罢：丢附件比丢正文好，且正文已经先落盘 */ }
  }

  function schedulePersistQueue() {
    _queueDirty = true;
    if (_queuePersistTimer) return;
    _queuePersistTimer = setTimeout(function () {
      _queuePersistTimer = null;
      persistChatQueue();
    }, QUEUE_PERSIST_MS);
  }

  /** 立即落盘（页面隐藏 / 卸载入口）：合并窗口不许吞掉「关掉页面前的最后几句话」。 */
  function flushQueuePersist() {
    if (_queuePersistTimer) { clearTimeout(_queuePersistTimer); _queuePersistTimer = null; }
    persistChatQueue();
  }

  /** 当前会话的待发列表（返回值仅供读取；改写请走 updateQueue）。 */
  function currentQueue() {
    var k = queueKey();
    if (!k) return [];
    var list = readChatQueue()[k];
    return Array.isArray(list) ? list : [];
  }

  function findQueueItem(id) {
    var list = currentQueue();
    for (var i = 0; i < list.length; i++) if (list[i].id === id) return list[i];
    return null;
  }

  /**
   * fn(list) → 新列表；空列表直接删键，避免 localStorage 里堆垃圾键。
   * 只改内存并增量重渲染；落盘经 schedulePersistQueue 合并，不在这里同步发生。
   */
  function updateQueue(fn) {
    var k = queueKey();
    if (!k) return;
    var map = readChatQueue();
    var next = fn(Array.isArray(map[k]) ? map[k] : []);
    if (!next || !next.length) delete map[k];
    else map[k] = next.slice(-CHAT_QUEUE_MAX);
    _chatQueueMem = map;
    schedulePersistQueue();
    renderChatQueue();
  }

  /**
   * 渲染输入框上方的待发列表。只用 textContent 落用户文本，附件内容不进 DOM。
   * 常态不写说明行：列表本身就意味着「等会儿发」。唯一例外是点过停止之后 ——
   * 那时队列看着像会自己发出去、实际永远不发，这一句播报是唯一能让用户看出来的地方。
   *
   * 增量口径：按 data-qid diff，行内容（正文 + 附件数）没变就不重建 DOM。
   * S.busy 不进比对指纹——它只影响「插话」可用性，命中行走一次属性刷新即可；
   * 正被就地编辑（.lq-input 在行里）的行一律不动，还原输入框由 editQueueEntry 自己负责。
   */
  function renderChatQueue() {
    var box = $('#localQueue');
    if (!box) return;
    var list = currentQueue();
    box.hidden = list.length === 0;
    // 停止后的播报行独立于行 diff：留 / 摘 / 改计数，都不触发整表重建。
    var stopMsg = '';
    var wantBanner = false;
    if (_stopRequested) {
      wantBanner = list.length > 0;
      stopMsg = '已停止：待发送的 ' + list.length + ' 条不会自动推送';
    }
    var banner = box.querySelector('.lq-stopped');
    if (wantBanner && !banner) box.insertBefore(el('div', 'lq-stopped', stopMsg), box.firstChild);
    else if (wantBanner && banner && banner.textContent !== stopMsg) banner.textContent = stopMsg;
    else if (!wantBanner && banner) banner.remove();
    /** queueRow 造一整行：只有新增/内容变化的行才走到这里，这是渲染里真正贵的一段。 */
    function queueRow(it, sig, nAtt) {
      var row = el('div', 'lq-row');
      row.setAttribute('data-qid', it.id);
      row.setAttribute('data-sig', sig);
      var mark = el('span', 'lq-mark');
      mark.innerHTML = LQ_MARK_SVG;
      row.appendChild(mark);
      var tEl = el('span', 'lq-text', it.text);
      // 单行省略后全文只能靠悬停看到
      tEl.title = it.text;
      row.appendChild(tEl);
      if (nAtt) row.appendChild(el('span', 'lq-att', nAtt + ' 个附件'));
      var btns = el('div', 'lq-btns');
      var bIn = el('button', 'lq-interject');
      bIn.type = 'button';
      bIn.innerHTML = LQ_INTERJECT_SVG + '<span>插话</span>';
      bIn.setAttribute('data-qact', 'interject');
      // 插话要有「正在执行的这一轮」才有意义；带附件的消息后端插话通道不携带附件，也不能插。
      bIn.disabled = !S.busy || nAtt > 0;
      bIn.title = nAtt ? '带附件的消息不能插话，将在当前任务结束后发送'
        : (S.busy ? '插进正在执行的这一轮' : '当前没有执行中的任务');
      btns.appendChild(bIn);
      var bEd = el('button', 'lq-icon');
      bEd.type = 'button';
      bEd.innerHTML = LQ_EDIT_SVG;
      bEd.title = '编辑';
      bEd.setAttribute('data-qact', 'edit');
      btns.appendChild(bEd);
      var bDel = el('button', 'lq-icon');
      bDel.type = 'button';
      bDel.innerHTML = LQ_DEL_SVG;
      bDel.title = '删除';
      bDel.setAttribute('data-qact', 'del');
      btns.appendChild(bDel);
      row.appendChild(btns);
      return row;
    }
    var existing = {};
    var kids = box.querySelectorAll('.lq-row');
    for (var i = 0; i < kids.length; i++) existing[kids[i].getAttribute('data-qid')] = kids[i];
    var head = box.querySelector('.lq-stopped');
    var anchor = head ? head.nextSibling : box.firstChild;
    for (var n = 0; n < list.length; n++) {
      var it = list[n];
      var nAtt = (it.atts && it.atts.length) || it.nAtt || 0;
      var sig = it.text + ':' + nAtt;
      var row = existing[it.id];
      if (row) {
        delete existing[it.id];
        if (row.getAttribute('data-sig') === sig || row.querySelector('.lq-input')) {
          var b = row.querySelector('.lq-interject');
          if (b) {
            b.disabled = !S.busy || nAtt > 0;
            b.title = nAtt ? '带附件的消息不能插话，将在当前任务结束后发送'
              : (S.busy ? '插进正在执行的这一轮' : '当前没有执行中的任务');
          }
        } else {
          var replaced = queueRow(it, sig, nAtt);
          box.replaceChild(replaced, row);
          row = replaced;
        }
      } else {
        row = queueRow(it, sig, nAtt);
        box.insertBefore(row, anchor || null);
      }
      anchor = row.nextSibling;
    }
    // existing 里剩下的行：已不在列表（删除 / 推送 / 换会话），逐个摘除
    var gone = Object.keys(existing);
    for (var g = 0; g < gone.length; g++) {
      if (existing[gone[g]].parentNode === box) box.removeChild(existing[gone[g]]);
    }
  }

  /** 点击委托：整张列表只绑一次，行怎么重渲染都不用重挂监听。 */
  function bindChatQueue() {
    var box = $('#localQueue');
    if (!box) return;
    box.addEventListener('click', function (e) {
      var btn = e.target && e.target.closest('[data-qact]');
      if (!btn || !box.contains(btn)) return;
      var row = btn.closest('.lq-row');
      var id = row && row.getAttribute('data-qid');
      if (!id) return;
      var act = btn.getAttribute('data-qact');
      if (act === 'interject') interjectQueueEntry(id);
      else if (act === 'edit') editQueueEntry(id, row);
      else if (act === 'del') removeQueueEntry(id);
    });
    // 落盘合并的卸载兜底：pagehide 覆盖关页/刷新，visibilitychange 覆盖切后台（移动端只有后者）。
    window.addEventListener('pagehide', flushQueuePersist);
    document.addEventListener('visibilitychange', function () {
      if (document.visibilityState === 'hidden') flushQueuePersist();
    });
  }

  /** 入队（不发包）。附件本体进旁路存储，主 map 里只留轻条目（text + nAtt）。 */
  function enqueueChatQueue(text, atts) {
    var list = atts || [];
    var item = {
      id: 'q' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8),
      workerId: S.worker.id,
      sessionId: S.sessionId || '',
      text: text,
      nAtt: list.length,
      createdAt: Date.now()
    };
    if (list.length) ensureQueueAtts()[item.id] = list;
    updateQueue(function (cur) {
      return cur.concat([item]);
    });
  }

  function removeQueueEntry(id) {
    updateQueue(function (cur) {
      return cur.filter(function (it) { return it.id !== id; });
    });
  }

  /** 行内编辑：就地把文本换成输入框，Enter/失焦提交，Esc 放弃。
   *  取消/无改动时把原 span 直接换回去：渲染已改按 diff 增量，输入框在的行不会被重建碰它。 */
  function editQueueEntry(id, row) {
    var item = findQueueItem(id);
    var txt = row && row.querySelector('.lq-text');
    if (!item || !txt) return;
    var inp = el('input', 'lq-input');
    inp.value = item.text;
    txt.replaceWith(inp);
    inp.focus();
    inp.select();
    var settled = false;
    function commit() {
      if (settled) return;
      settled = true;
      var v = (inp.value || '').trim();
      if (!v) { removeQueueEntry(id); return; }
      if (v === item.text) { inp.replaceWith(txt); return; }
      updateQueue(function (cur) {
        return cur.map(function (it) { return it.id === id ? Object.assign({}, it, { text: v }) : it; });
      });
    }
    function cancel() {
      if (settled) return;
      settled = true;
      inp.replaceWith(txt);
    }
    inp.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); commit(); }
      else if (e.key === 'Escape') { e.preventDefault(); cancel(); }
      e.stopPropagation();   // 别冒到文档级监听（Esc 关面板 / Enter 发送）
    });
    inp.addEventListener('blur', commit);
  }

  /** 「插话」：把队列里这句话送进**正在执行的这一轮**（下一次模型生成），而不是排在后面。 */
  function interjectQueueEntry(id) {
    var item = findQueueItem(id);
    if (!item) return;
    api('POST', API + '/' + S.worker.id + '/chat/interject', {
      message: item.text, sessionId: S.sessionId || ''
    }).then(function () {
      removeQueueEntry(id);
      toast('已插话到当前任务', 'ok');
    }).catch(function (e) {
      // 点下去的这一刻任务刚好收尾：后端回 409「没有在飞任务」。用户要的是「这句话生效」，
      // 那就当普通消息发出去——留在队列里等自动推送反而更慢。
      if (e && e.code === 'NOT_RUNNING') {
        removeQueueEntry(id);
        deliver(item.text, queueItemAtts(item));
        return;
      }
      toast('插话失败：' + (e && e.message ? e.message : '未知错误'), 'err');
    });
  }

  /** 延后一拍再推：setBusy(false) 的调用栈还在收尾，当场投递会把两轮搅在一起。 */
  function scheduleQueueFlush() { setTimeout(flushChatQueue, 0); }

  /**
   * 服务端任务列表为准的推送判定：这一轮还在 running、或服务端仍排着 pending，就不推，
   * 免得刷新/切会话时把话投进一个正在执行的会话。
   */
  function maybeFlushChatQueue(list) {
    var tasks = list || [];
    for (var i = 0; i < tasks.length; i++) {
      var st = tasks[i] && tasks[i].status;
      if (st === 'running' || st === 'pending') return;
    }
    flushChatQueue();
  }

  /**
   * 空闲时把本地队列按序推一条给服务端。
   * 一次只推一条：submitStreaming 只负责投递（POST 立刻返回），真正的产出由 tail 帧驱动，
   * 下一条要等这一轮 done → setBusy(false) → 再回到这里，所以这里不写循环。
   */
  function flushChatQueue() {
    if (_queueFlushing || !S.worker) return;
    if (_stopRequested) return;               // 用户点了停止：不再自动往下推
    if (S.busy || (S.pending || 0) > 0) return;
    if (Date.now() < _queueRetryAt) return;   // 上次投递失败的退避窗口
    var list = currentQueue();
    if (!list.length) return;
    var item = list[0];
    _queueFlushing = true;
    _queueHeld[item.id] = true;   // 在飞：这条的旁路附件对持久化清扫隐身
    updateQueue(function (cur) { return cur.slice(1); });
    deliver(item.text, queueItemAtts(item)).then(function (ok) {
      _queueFlushing = false;
      delete _queueHeld[item.id];
      if (ok === false) {
        // 没送到服务端：放回队首，列表里看得见，用户仍可手动处理（编辑后重发 / 删除）。
        updateQueue(function (cur) { return [item].concat(cur); });
        _queueRetryAt = Date.now() + QUEUE_RETRY_MS;
        toast('发送失败，消息已留在待发送列表', 'err');
        return;
      }
      // 送出去了：这条的旁路附件没了主人，就地回收（否则最后一次推送后再无 update，会烂在 localStorage）
      if (ensureQueueAtts()[item.id]) {
        delete ensureQueueAtts()[item.id];
        schedulePersistQueue();
      }
      flushChatQueue();  // 同步路径（submitSync）此时已跑完并回到空闲，接着推下一条
    });
  }
