  // ═══════════════════════════════════════════════════════════════
  // 16o-view-core.js — 三形预览共用「命令总线」的工具层
  //
  // 形状抄 roe-desktop：app.slint:654 ribbon-action(string) → ribbon/mod.rs:191 dispatch
  // → writer_home.rs / calc_home.rs 具名命令。这里：外壳每枚 data-{dv,xv,pv}-a
  // → 16l/16m/16n 点击委托 → ovExec → OV_SPECS[act] → 16q 的执行器。
  // 边界（2026-11-06）：三套是只读预览（独立 reader、端点全 GET、无写侧），
  // 命令只落「预览语境里真实可见、浏览器量得到的效果」，绝不假装写回文件。
  // ═══════════════════════════════════════════════════════════════

  /** 每面板一份命令态：key 即 16l/16m/16n 的标签 key，多份预览互不串台。 */
  var ovStates = {};

  /** 取（或造）这一份面板的命令态。 */
  function ovState(key) {
    if (!ovStates[key]) {
      ovStates[key] = { focus: null, brush: '', hits: [], hit: -1, q: '', view: '', shown: {} };
    }
    return ovStates[key];
  }

  /** 关标签时收掉这一份态，与 dvDispose / xvDispose / pvDispose 同一条生命周期。 */
  function ovForget(key) { delete ovStates[key]; }

  /** 面板自己的 querySelector/All：全局 $ / $$ 只认 document，多面板必须锁在自己这一张。 */
  function ovQ(panel, sel) { return panel.querySelector(sel); }
  function ovQA(panel, sel) { return Array.prototype.slice.call(panel.querySelectorAll(sel)); }

  /** 三形各自的内容宿主、滚动容器、状态栏：命令的执行范围只在这一格里。
   *  dv 那一条**不能**写 '.dv-body'：量高通道（.dv-measure .dv-body）是整份文档的底本，
   *  它排在最前，选第一个匹配就等于把命令的主语落在一张看不见的纸上——选区判不中、
   *  插入也插进隐藏层。所以只认真纸上的正文格，取「最后」那一页（Word 的插入点在文末）。 */
  var OV_HOST = {
    dv: { root: '.dv-root', body: '.dv-paper.dv-paged:not(.dv-msg) .dv-body', scroll: '.dv-scroll', status: '.dv-status' },
    xv: { root: '.xv-root', body: '.xv-stage', scroll: '.xv-scroll', status: '.xv-status' },
    pv: { root: '.pv-root', body: '.pv-stage', scroll: '.pv-stage', status: '.pv-status' }
  };

  /** 三形里允许预览内录入的块：段 / 表格格 / 单元格 / 幻灯片正文。
   *  pv-td 是「插入表格」在演示文稿里画出的格子，dv-tbl td 同一纪律，不能插完就录不进字。 */
  var OV_EDIT_SEL = '.dv-p, .dv-h, .dv-tbl td, .xv-cell, .ws-cell, .pv-text, .pv-para, .pv-ph, .pv-td, .ov-shape-text, .ov-textbox-doc, .ov-sheet-hf-doc';

  /** 把插入点放到块末尾：原生 caret 和闪烁伪光标都从这一处显形。 */
  function ovPlaceCaret(node) {
    node.focus();
    if (!window.getSelection || !document.createRange) return;
    var r = document.createRange();
    r.selectNodeContents(node);
    r.collapse(false);
    var s = window.getSelection();
    s.removeAllRanges();
    s.addRange(r);
  }

  /** 点亮一枚预览内录入块：同面板只留一枚，纯 DOM 编辑，不写回文件。 */
  function ovActivateEditable(panel, key, node) {
    if (!node || !panel.contains(node)) return null;
    ovQA(panel, '.ov-edit-active').forEach(function (old) {
      if (old === node) return;
      old.classList.remove('ov-edit-active');
      ['contenteditable', 'role', 'aria-label', 'spellcheck', 'tabindex'].forEach(function (a) {
        old.removeAttribute(a);
      });
    });
    node.classList.add('ov-edit-active');
    node.setAttribute('contenteditable', 'plaintext-only');
    if (!node.isContentEditable) node.setAttribute('contenteditable', 'true');
    node.setAttribute('role', 'textbox');
    node.setAttribute('aria-label', '预览内录入（不写入文件）');
    node.setAttribute('spellcheck', 'false');
    node.setAttribute('tabindex', '0');
    ovState(key).focus = node;
    ovPlaceCaret(node);
    return node;
  }

  /** 内容宿主（当前可见的那一份纸 / 表 / 张）。 */
  function ovBody(panel, kind) { return ovQ(panel, OV_HOST[kind].body); }

  /** Word 一份文档是 N 张纸，命令的主语可能在任何一张上：遍历用这一条，单点兜底用 ovBody。 */
  function ovBodies(panel, kind) { return ovQA(panel, OV_HOST[kind].body); }

  /** 全选：跨页选区只能是一条 Range，所以起于第一张纸的正文、止于最后一张的正文。
   *  量高通道排在最前，绝不能当起点——它是隐藏层，选中它等于复制整份文档两遍。 */
  function ovSelectAll(panel, kind) {
    var hosts = ovBodies(panel, kind);
    if (!hosts.length || !window.getSelection || !document.createRange) return false;
    var first = hosts[0], last = hosts[hosts.length - 1];
    var r = document.createRange();
    try {
      r.setStartBefore(first.firstChild || first);
      r.setEndAfter(last.lastChild || last);
    } catch (e) { return false; }
    var s = window.getSelection();
    s.removeAllRanges();
    s.addRange(r);
    return true;
  }

  /** 状态栏回执位：第一次用到才注入，不改三份外壳。每条命令都留下可读证据。 */
  function ovNote(panel, kind, text, tone) {
    var st = ovQ(panel, OV_HOST[kind].status);
    if (!st) return;
    var slot = ovQ(panel, '.ov-note');
    if (!slot) {
      slot = el('span', 'ov-note');
      st.insertBefore(slot, ovQ(panel, '.dv-status-spacer, .xv-status-spacer, .pv-status-spacer') || null);
    }
    slot.className = 'ov-note' + (tone ? ' ov-note-err' : '');
    slot.textContent = text;
    slot.setAttribute('data-ov-said', text);
    if (slot._ovTimer) clearTimeout(slot._ovTimer);
    slot._ovTimer = setTimeout(function () { slot.textContent = ''; }, 7000);
  }

  /** 当前选区是否落在这张面板里；命令只对自己这份文件生效。
   *  判「在这张面板内且不在这条隐藏的量高通道里」，而不是判「在 ovBody 那一个格里」：
   *  Word 是 N 张纸，选区常在第二页，只看第一个宿主就会把真选区当成无。 */
  function ovRange(panel, kind) {
    var sel = window.getSelection && window.getSelection();
    if (!sel || !sel.rangeCount) return null;
    var r = sel.getRangeAt(0);
    var n = r.commonAncestorContainer;
    if (!panel.contains(n)) return null;
    var lane = ovQ(panel, '.dv-measure');
    if (lane && lane.contains(n)) return null;
    return r;
  }

  /** 无选区时的主语：最后一次点在纸面里的那个块（段 / 格 / 形状）。 */
  function ovFocusBlock(panel, os) {
    return (os.focus && os.focus.isConnected && panel.contains(os.focus)) ? os.focus : null;
  }

  /** 记录这一枚被点到了并点亮录入光标：格式命令据此找主语。 */
  function ovRememberFocus(panel, key, e) {
    var t = e && e.target && e.target.closest ? e.target.closest(OV_EDIT_SEL) : null;
    if (t && panel.contains(t)) ovActivateEditable(panel, key, t);
  }

  /** 给选区（或焦点块）套一层可见的即时格式；extractContents 自己切跨节点。 */
  function ovWrapSelection(panel, kind, key, cssText, cls) {
    var os = ovState(key);
    var r = ovRange(panel, kind);
    if (r && !r.collapsed) {
      var span = document.createElement('span');
      span.className = 'ov-fmt' + (cls ? ' ' + cls : '');
      span.setAttribute('style', cssText);
      span.appendChild(r.extractContents());
      r.insertNode(span);
      window.getSelection().removeAllRanges();
      os.focus = span;
      return span;
    }
    var blk = ovFocusBlock(panel, os);
    if (!blk) return null;
    blk.className = (blk.className || '') + ' ov-fmt';
    var old = blk.getAttribute('style') || '';
    blk.setAttribute('style', old + (old && old.slice(-1) !== ';' ? ';' : '') + cssText);
    return blk;
  }

  /** 即时格式类的清单（与 16q 里 'class:…' 那一族同串）。摘类时只认这几串：
   *  录入光标那一族（ov-edit-active 等）也是 ov- 开头，一起抹就把焦点弄丢了。 */
  var OV_IMMEDIATE_CLS = ['ov-fmt', 'ov-list-', 'ov-style-', 'ov-table-style', 'ov-cell-style'];

  /** 清掉本面板里所有即时格式（清除所有格式），回报清掉的条数——回执要按这个数点名。
   *  两种形状分开处理：套在选区外的 .ov-fmt 是一层 span，拆壳把字留在原位；
   *  焦点块是把自己挂了类／写了内联样式，只能摘类去 style——拆块等于把整段从纸上抹掉。 */
  function ovClearFmt(panel) {
    var n = 0;
    ovQA(panel, '.ov-fmt').forEach(function (node) {
      var par = node.parentNode;
      if (!par) return;
      if (node.tagName === 'SPAN') {
        while (node.firstChild) par.insertBefore(node.firstChild, node);
        par.removeChild(node);
        par.normalize();
      } else {
        node.className = String(node.className || '').split(/\s+/).filter(function (c) {
          return c && !OV_IMMEDIATE_CLS.some(function (k) {
            return c === k || (k.charAt(k.length - 1) === '-' && c.indexOf(k) === 0);
          });
        }).join(' ');
        node.removeAttribute('style');
      }
      n++;
    });
    return n;
  }

  /** 写系统剪贴板：优先 navigator.clipboard，失败回落 execCommand（http 页面上前者常被拒）。 */
  function ovClipWrite(text, msg) {
    var done = function () { toast(msg, 'ok'); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, function () { ovClipFallback(text, done); });
    } else {
      ovClipFallback(text, done);
    }
  }

  /** 剪贴板兜底：临时 textarea + execCommand('copy')。 */
  function ovClipFallback(text, done) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.className = 'ov-clip';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); done(); } catch (e) { /* 拒绝时回执另给 */ }
    document.body.removeChild(ta);
  }

  /** 选区文本（没有选区时取焦点块）。 */
  function ovSelectedText(panel, kind, key) {
    var r = ovRange(panel, kind);
    if (r) return r.toString();
    var blk = ovFocusBlock(panel, ovState(key));
    return blk ? (blk.textContent || '') : '';
  }

  /** 一次性按钮的可见反馈：按下态亮一下，不常驻（常驻亮法只给互斥开关）。 */
  function ovFlash(btn) {
    if (!btn) return;
    btn.classList.add('ov-pressed');
    setTimeout(function () { btn.classList.remove('ov-pressed'); }, 420);
  }

  /** 互斥开关：对齐 / 样式那几组，按下去清掉同族其余的亮法再切自己。 */
  function ovToggle(btn, scope) {
    if (!btn) return;
    var host = scope ? btn.closest(scope) : null;
    if (host) {
      ovQA(host, '[data-dv-a], [data-xv-a], [data-pv-a]').forEach(function (b) {
        b.classList.remove('active');
      });
    }
    btn.classList.add('active');
  }
