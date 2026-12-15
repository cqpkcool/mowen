  // ═══════════════════════════════════════════════════════════════
  // 16l-docx-view.js — 首页标签式 Word 预览（图 1 的白色功能区 + 图 2 的顶栏标签）
  //
  // 与旧办公窗彻底分家：入口在 08 的 openFile，读者是 Go 侧独立的 internal/web/docxview，
  // 端点 /files/docx-view；wordproc / docproc 那份版式读数一概不碰。
  // 每份 .docx 追加一枚顶栏可关标签（12f 的动态 def），标签各挂一张整窗白底面板；
  // 同一份重复打开只切回已开的那枚，不叠第二张。
  // 功能区控件是纯外观（2026-11-05 裁定「全按图1」）：只切页签 / 改缩放 / 报页数，不接写侧。
  // ═══════════════════════════════════════════════════════════════

  /** 动态标签的 def 表：key 是 12f 的 data-wt，sel 指向这一份自己的那张面板。 */
  /** 01 的 $ / $$ 只认 document；同时开多张 docx 面板时必须锁在自己那一张上。 */
  function dvQ(panel, sel) { return panel.querySelector(sel); }
  function dvQA(panel, sel) { return Array.prototype.slice.call(panel.querySelectorAll(sel)); }

  var docxTabDefs = {};
  /** 路径 → 标签 key：同一份文件只开一枚标签。 */
  var dvPathKeys = {};
  /** key → {key, path, panel, data, zoom, pageH}。 */
  var dvStates = {};
  /** 标签序号：只用来造不重复的 key 与面板 id。 */
  var dvSeq = 0;
  /** 被按行切成几段的表格的编号源（id 只用来在下次重排时把几段拼回一张）。 */
  var dvTblSeq = 0;

  /** 把通道里同一张表被切出的几段拼回一张：不拼的话，上一轮的断点会当成起点，
   *  每次重排多切一刀，表格越切越碎。 */
  function dvMergeFrags(lane) {
    var first = {};
    Array.prototype.slice.call(lane.children).forEach(function (n) {
      if (!n.classList || !n.classList.contains('dv-tbl')) return;
      var id = n.getAttribute('data-dv-tblid');
      if (!id) return;
      if (!first[id]) { first[id] = n; return; }
      var dst = first[id].querySelector('tbody') || first[id];
      Array.prototype.slice.call(n.querySelectorAll('tr')).forEach(function (tr) { dst.appendChild(tr); });
      lane.removeChild(n);
    });
  }

  /** 剥掉后端 HTML 外面那层容器壳，让一枚枚正文块直接躺在通道里（顺序不动）。 */
  function dvUnwrapDocShell(lane) {
    var kids = Array.prototype.slice.call(lane.children);
    if (kids.length !== 1 || !kids[0].classList) return;
    var shell = kids[0];
    if (!shell.classList.contains('dv-doc') && !shell.classList.contains('dv-body')) return;
    while (shell.firstChild) lane.insertBefore(shell.firstChild, shell);
    lane.removeChild(shell);
  }

  /** 其余七枚页签的示意控件（图 1 只给了「开始」那一页；这里只补同类形状，不接写侧）。 */
  var DV_OTHER_TABS = {
    insert: { name: '插入', groups: [
      { label: '页', items: [['▤', '封面页'], ['▤', '空白页'], ['▤', '分页']] },
      { label: '表格', items: [['▦', '表格']] },
      { label: '插图', items: [['▣', '图片'], ['◇', '形状'], ['▥', '图表']] },
      { label: '链接', items: [['⛓', '链接'], ['❝', '书签']] },
      { label: '文本', items: [['▭', '文本框']] },
      { label: '页眉和页脚', items: [['▤', '页眉'], ['▤', '页脚'], ['#', '页码']] }
    ] },
    design: { name: '设计', groups: [
      { label: '文档格式', items: [['▣', '主题'], ['◨', '颜色'], ['A', '字体']] },
      { label: '页面背景', items: [['▤', '水印'], ['◨', '页面颜色'], ['▦', '页面边框']] }
    ] },
    layout: { name: '布局', groups: [
      { label: '页面设置', items: [['▤', '页边距'], ['▤', '纸张方向'], ['▤', '纸张大小'], ['▤', '分栏']] },
      { label: '段落', items: [['↕', '缩进'], ['↕', '间距']] },
      { label: '排列', items: [['▣', '位置'], ['▣', '文字环绕'], ['▣', '置于顶层'], ['▣', '组合']] }
    ] },
    references: { name: '引用', groups: [
      { label: '目录', items: [['≡', '目录'], ['+', '添加文字']] },
      { label: '脚注', items: [['¹', '插入脚注'], ['¹', '插入尾注']] },
      { label: '题注', items: [['▤', '插入题注'], ['≡', '交叉引用']] }
    ] },
    mailings: { name: '邮件', groups: [
      { label: '创建', items: [['✉', '信封'], ['▤', '标签']] },
      { label: '开始邮件合并', items: [['▤', '开始邮件合并'], ['▤', '选择收件人']] },
      { label: '完成', items: [['✉', '完成并合并']] }
    ] },
    review: { name: '审阅', groups: [
      { label: '校对', items: [['✓', '拼写检查'], ['A', '同义词']] },
      { label: '批注', items: [['❝', '新建批注'], ['×', '删除']] },
      { label: '修订', items: [['✎', '修订'], ['▤', '比较']] }
    ] },
    view: { name: '视图', groups: [
      { label: '视图', items: [['▤', '阅读视图'], ['▤', '页面视图'], ['▤', '大纲视图']] },
      { label: '显示', items: [['▤', '标尺'], ['▦', '网格线'], ['▤', '导航窗格']] },
      { label: '缩放', items: [['▤', '100%'], ['▤', '单页'], ['▤', '多页']] }
    ] }
  };

  /** 造一张整窗面板：外壳从 index.html/01f 的模板 clone，挂进 .layout（与 .modal.region 同一块网格地皮）。 */
  function dvCreatePanel(key, path) {
    var tpl = document.getElementById('dvShell');
    var layout = document.querySelector('.layout');
    if (!tpl || !layout) return null;
    var panel = document.createElement('div');
    panel.className = 'modal region tabbed dv-panel';
    panel.id = 'dvPanel_' + key;
    panel.setAttribute('hidden', '');
    var frag = tpl.content.cloneNode(true);
    panel.appendChild(frag);
    layout.appendChild(panel);
    var st = {
      key: key, path: path, panel: panel, data: null, zoom: 97, pageH: 1123, pages: 1,
      headOn: false, footOn: false, pnOn: false, hf: {}
    };
    dvStates[key] = st;
    dvQ(panel, '.dv-status-file').textContent = String(path || '').split('/').pop();
    dvBuildOtherGroups(panel);
    dvBind(panel, st);
    return st;
  }

  /** 七枚非「开始」页签的示意组，只建一次，之后靠 hidden 换。 */
  function dvBuildOtherGroups(panel) {
    var host = dvQ(panel, '.dv-other-groups');
    if (!host) return;
    Object.keys(DV_OTHER_TABS).forEach(function (tab) {
      var cfg = DV_OTHER_TABS[tab];
      var wrap = document.createElement('div');
      wrap.className = 'dv-ribbon-page dv-other-page';
      wrap.setAttribute('data-dv-page', tab);
      wrap.setAttribute('hidden', '');
      var groups = document.createElement('div');
      groups.className = 'dv-other-groups';
      cfg.groups.forEach(function (g) {
        var box = document.createElement('div');
        box.className = 'dv-other-group';
        var row = document.createElement('div');
        row.className = 'dv-other-btns';
        g.items.forEach(function (it) {
          var b = document.createElement('button');
          b.type = 'button'; b.className = 'dv-other-btn';
          var ico = document.createElement('span');
          ico.className = 'dv-other-ico'; ico.textContent = it[0];
          var txt = document.createElement('span'); txt.textContent = it[1];
          b.setAttribute('data-dv-a', 'tab:' + tab + ':' + it[1]);
          b.appendChild(ico); b.appendChild(txt); row.appendChild(b);
        });
        var lbl = document.createElement('div');
        lbl.className = 'dv-group-label'; lbl.textContent = g.label;
        box.appendChild(row); box.appendChild(lbl); groups.appendChild(box);
      });
      wrap.appendChild(groups);
      host.closest('.dv-ribbon').appendChild(wrap);
    });
  }

  /** 打开一份 .docx：有标签就切过去，没有就追加一枚，然后拉读数。 */
  function docxViewOpen(path) {
    if (!S.worker) return;
    var key = dvPathKeys[path];
    if (!key) {
      dvSeq += 1;
      key = 'dvx' + dvSeq;
      var st = dvCreatePanel(key, path);
      if (!st) return;
      dvPathKeys[path] = key;
      docxTabDefs[key] = {
        key: key, label: String(path || '').split('/').pop(), sel: '#dvPanel_' + key,
        onClose: function () { dvDispose(key); }
      };
    }
    workTabOpen(key);
    dvLoad(key);
  }

  /** 关标签时把这一份的面板、状态、路径索引一并收掉（顶栏只剩标签，不留幽灵面板）。 */
  function dvDispose(key) {
    if (typeof ovForget === 'function') ovForget(key);
    var st = dvStates[key];
    if (st && st.panel && st.panel.parentNode) st.panel.parentNode.removeChild(st.panel);
    delete dvStates[key];
    delete docxTabDefs[key];
    Object.keys(dvPathKeys).forEach(function (p) {
      if (dvPathKeys[p] === key) delete dvPathKeys[p];
    });
  }

  /** 12f 的 workTabActivate 收尾时调这一句：其余 docx 面板一律收起，只留当前 key 那一张。
   *  切到某一枚 docx 标签时还要把办公窗收掉：它不在 WORK_TABS 里，标签栏管不到它，
   *  而两层若同时亮着，盖在上面那一层收不到点击。走它自己的 close() 而不是直接摘 class。 */
  function docxTabApply(key) {
    Object.keys(dvStates).forEach(function (k) {
      var st = dvStates[k];
      if (st.panel) st.panel.hidden = (k !== key);
    });
    if (dvStates[key] && typeof OfficeView !== 'undefined' && typeof OfficeView.close === 'function') {
      OfficeView.close();
    }
  }

  /** 纸上那一行状态话（读取中 / 读取失败）：走的是真纸的形状，不藏进看不见的量高通道。 */
  function dvSay(st, text) {
    var stack = dvQ(st.panel, '.dv-paper-stack');
    if (!stack) return;
    dvQA(st.panel, '.dv-paper.dv-paged.dv-msg').forEach(function (n) { n.parentNode.removeChild(n); });
    var pg = document.createElement('div');
    pg.className = 'dv-paper dv-paged dv-msg';
    var bd = document.createElement('div');
    bd.className = 'dv-body dv-doc';
    var p = document.createElement('p');
    p.className = 'dv-p';
    p.textContent = text;
    bd.appendChild(p); pg.appendChild(bd); stack.appendChild(pg);
  }

  /** 从独立读者取纸面：/files/docx-view。 */
  function dvLoad(key) {
    var st = dvStates[key];
    if (!st || st.data) return;
    dvSay(st, '正在读取…');
    api('GET', API + '/' + S.worker.id + '/files/docx-view?path=' + encodeURIComponent(st.path))
      .then(function (d) {
        st.data = d;
        dvPaint(st);
      })
      .catch(function (e) {
        dvSay(st, '读取失败：' + (e && e.message ? e.message : e));
      });
  }

  /** 一页正文能装多高：纸高减去上下页边距（两个数都来自后端那份 page，不抄常数）。 */
  function dvCap(st) { return Math.max(1, st.pageH - st.mt - st.mb); }

  /** 一个块占掉的高度：自身加上下外边距。相邻边距不做合并——宁可多算几像素，
   *  也不要算少了把块裁在纸边上（裁掉的半行是用户看得见的错）。 */
  function dvBlockH(n) {
    var cs = window.getComputedStyle(n);
    return n.offsetHeight + (parseFloat(cs.marginTop) || 0) + (parseFloat(cs.marginBottom) || 0);
  }

  /** 开一张新纸：纸面 + 正文格 + 页眉页脚那两条带（带子只在开关打开时画）。 */
  function dvNewPage(st, stack) {
    var pg = document.createElement('div');
    pg.className = 'dv-paper dv-paged';
    var bd = document.createElement('div');
    bd.className = 'dv-body dv-doc';
    pg.appendChild(bd);
    if (st.headOn) {
      var hd = document.createElement('div');
      hd.className = 'dv-head';
      hd.appendChild(dvHfPara(st, 'dv-head-para'));
      pg.appendChild(hd);
    }
    if (st.footOn || st.pnOn) {
      var ft = document.createElement('div');
      ft.className = 'dv-foot';
      if (st.pnOn) ft.appendChild(el('span', 'dv-pagenum', ''));
      if (st.footOn) ft.appendChild(dvHfPara(st, 'dv-foot-para'));
      pg.appendChild(ft);
    }
    stack.appendChild(pg);
    return pg;
  }

  /** 页眉/页脚里那条可录入的正文：故意用 .dv-p，纸面录入那套焦点/光标机制才直接认它。 */
  function dvHfPara(st, cls) {
    var p = document.createElement('p');
    p.className = 'dv-p dv-hf ' + cls;
    if (st.hf && st.hf[cls]) p.textContent = st.hf[cls];
    return p;
  }

  /** 超出一页高的表格：按行切成几段，每段一张纸——真 Word 就是按行断表的。
   *  行是**搬过去**的（不是复制），所以表格里改过的字在下次重排后还在；几段共用同一枚
   *  data-dv-tblid，下次重排靠它拼回一张整表，不然断点会一轮一轮往下漂。 */
  function dvSplitTable(tbl, cap, put) {
    var rows = Array.prototype.slice.call(tbl.querySelectorAll('tr'));
    if (rows.length < 2) return false;
    if (!tbl.getAttribute('data-dv-tblid')) {
      tbl.setAttribute('data-dv-tblid', 'dt' + (++dvTblSeq));
    }
    var frag = null, body = null, used = 0;
    rows.forEach(function (tr) {
      var h = tr.offsetHeight;
      if (!frag || used + h > cap) {
        frag = tbl.cloneNode(false);
        frag.removeAttribute('id');
        body = document.createElement('tbody');
        frag.appendChild(body);
        put(frag);
        used = 0;
      }
      body.appendChild(tr);
      used += h;
    });
    return true;
  }

  /** 超出一页高的普通块：整块切片，每片一张纸，片内按整页高上移。原本留在量高通道里当
   *  重排的底本，片上是副本——段落被切在行中间时，副本上的编辑会随下次重排丢弃，
   *  所以只有「一块比一页还高」这种真没法整块落页的才走这条路（表格走按行切那条）。 */
  function dvSliceBlock(n, cap, h, put) {
    var k = Math.max(1, Math.ceil(h / cap));
    for (var j = 0; j < k; j++) {
      var box = el('div', 'dv-slice');
      box.style.height = cap + 'px';
      var c = n.cloneNode(true);
      c.setAttribute('data-dv-slice', String(j));
      c.style.marginTop = (-j * cap) + 'px';
      box.appendChild(c);
      put(box);
    }
  }

  /** 块流分页：把屏上这几张纸里的块按顺序收回量高通道，一次量完，再逐块落页。
   *  这是「分页符真的分页」的那台机器——插入点前后各成一页，页码与总页数当场重算。
   *  三步分开写是刻意的：边搬边量会让浏览器反复重排，四百块的文档就是四百次布局。 */
  function dvReflow(st) {
    var panel = st.panel;
    var stack = dvQ(panel, '.dv-paper-stack');
    var lane = dvQ(panel, '.dv-measure .dv-doc');
    if (!stack || !lane) return 0;
    var cap = dvCap(st);
    dvQA(panel, '.dv-paper.dv-paged').forEach(function (pg) {
      var bd = dvQ(pg, '.dv-doc');
      if (!bd) return;
      Array.prototype.slice.call(bd.children).forEach(function (n) {
        // 上一轮切出来的副本直接丢掉：底本一直躺在通道里，留下副本会一次比一次多。
        if (n.classList && n.classList.contains('dv-slice')) { bd.removeChild(n); return; }
        lane.appendChild(n);
      });
    });
    dvMergeFrags(lane);
    var blocks = Array.prototype.slice.call(lane.children);
    if (!blocks.length) {
      var hint = document.createElement('p');
      hint.className = 'dv-p';
      hint.textContent = '（这份文档没有可显示的正文）';
      lane.appendChild(hint);
      blocks = [hint];
    }
    var hs = blocks.map(dvBlockH);
    dvQA(panel, '.dv-paper.dv-paged').forEach(function (pg) { pg.parentNode.removeChild(pg); });
    var pg = null, body = null, used = 0, n, h, endedWithBreak = false;
    function put(node) {
      if (!pg) { pg = dvNewPage(st, stack); body = dvQ(pg, '.dv-doc'); used = 0; }
      body.appendChild(node);
      return node;
    }
    /** 收页并翻面：分页符与「段前分页」都走到这里，唯一的区别是元素放在哪一侧。 */
    function flush() { pg = null; body = null; used = 0; }
    for (var i = 0; i < blocks.length; i++) {
      n = blocks[i]; h = hs[i];
      if (n.classList && n.classList.contains('dv-page-break')) { put(n); flush(); endedWithBreak = true; continue; }
      endedWithBreak = false;
      if (n.classList && n.classList.contains('dv-break-before')) { flush(); }
      if (used > 0 && used + h > cap) flush();
      if (h > cap) {
        var cut = dvSplitTable(n, cap, function (frag) { flush(); put(frag); });
        if (cut) { lane.removeChild(n); flush(); continue; }
        dvSliceBlock(n, cap, h, function (box) { flush(); put(box); });
        flush();
        continue;
      }
      put(n);
      used += h;
    }
    // 文末那枚分页符也得翻出一页：不翻的话「没有选区时正好落在文末」这一枚按下去屏上什么都不变，
    // 而那正是用户日常点它的方式——2026-11-06 点名的「插入分页符没有真正的分页」就是这个形状。
    // 真 Word 在文末插分页符同样多出一页，那页上只有段落标记，所以这里补一条空段而不是留一张空纸。
    if (endedWithBreak) put(el('p', 'dv-p dv-blank', ''));
    if (!dvQ(panel, '.dv-paper.dv-paged')) dvNewPage(st, stack);
    st.pages = dvQA(panel, '.dv-paper.dv-paged').length;
    dvNumberPages(st);
    dvAnnotate(st);
    return st.pages;
  }

  /** 页码带：把每张纸页脚里那枚字段写成它真正的页序（真 Word 的 PAGE 域就是这个数）。 */
  function dvNumberPages(st) {
    dvQA(st.panel, '.dv-paper.dv-paged').forEach(function (pg, i) {
      var num = dvQ(pg, '.dv-pagenum');
      if (num) num.textContent = String(i + 1);
    });
  }

  /** 把后端递来的 HTML 铺成 N 张 A4：块流分页，一块落不进剩下的空间就整块翻到下一页。 */
  function dvPaint(st) {
    var d = st.data || {};
    var p = d.page || {};
    var pw = p.w || 794, ph = p.h || 1123;
    var mt = p.mt || 96, mr = p.mr || 96, mb = p.mb || 96, ml = p.ml || 96;
    st.pageH = ph;
    st.panel.style.setProperty('--dv-pw', pw + 'px');
    st.panel.style.setProperty('--dv-ph', ph + 'px');
    st.panel.style.setProperty('--dv-mt', mt + 'px');
    st.panel.style.setProperty('--dv-mr', mr + 'px');
    st.panel.style.setProperty('--dv-mb', mb + 'px');
    st.panel.style.setProperty('--dv-ml', ml + 'px');
    var fs = (d.size || 11) * 4 / 3;
    st.panel.style.setProperty('--dv-fs', fs.toFixed(2) + 'px');
    if (d.font) st.panel.style.setProperty('--dv-ff', '"' + d.font + '", "Microsoft YaHei", Calibri, sans-serif');
    var fam = dvQ(st.panel, '.dv-font-family');
    if (fam && d.font) {
      var opt = document.createElement('option'); opt.textContent = d.font; fam.insertBefore(opt, fam.firstChild);
      fam.value = d.font;
    }
    var siz = dvQ(st.panel, '.dv-font-size');
    if (siz && d.size) {
      var szText = String(d.size);
      var has = Array.prototype.some.call(siz.options, function (o) { return o.value === szText; });
      if (!has) {
        var szOpt = document.createElement('option'); szOpt.textContent = szText; siz.insertBefore(szOpt, siz.firstChild);
      }
      siz.value = szText;
    }

    st.page = { w: pw, h: ph, mt: mt, mr: mr, mb: mb, ml: ml };
    st.mt = mt; st.mb = mb;
    var stack = dvQ(st.panel, '.dv-paper-stack');
    if (!stack) return;
    dvQA(st.panel, '.dv-paper.dv-paged.dv-msg').forEach(function (n) { n.parentNode.removeChild(n); });
    // 量高通道是这份文档的**底本**：正文 HTML 只在这里落一次，之后的块都从纸上进出。
    var lane = dvQ(st.panel, '.dv-measure .dv-doc');
    if (!lane) {
      var measure = document.createElement('div');
      measure.className = 'dv-paper dv-measure';
      measure.setAttribute('aria-hidden', 'true');
      var mbody = document.createElement('div');
      mbody.className = 'dv-body dv-doc';
      measure.appendChild(mbody);
      stack.appendChild(measure);
      lane = mbody;
    }
    // 只有第一次画（纸上还没有块）才吃后端 HTML；之后重排读的是屏上真实的那一份，
    // 用户在预览里插的东西、改的字都不会被后端那份洗掉。
    if (!dvQA(st.panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-doc').length && !lane.children.length) {
      lane.innerHTML = d.html || '';
      // 后端那棵 HTML 外面套着一层 <div class="dv-doc">（docxview/render.go 的出口），而这条
      // 通道自己已经是 .dv-doc。壳留着的话，整份文档在分页机器眼里就是「一块」：分页符插不进
      // 块与块之间，页高也只跟一份巨型块比大小——2026-11-07 实测「插入分页符没有真正的分页」
      // 的根因就是这层壳。剥掉它，dvReflow 的主语才是一枚枚正文块。
      dvUnwrapDocShell(lane);
    }
    dvReflow(st);
    dvSetZoom(st, st.zoom);
    dvQ(st.panel, '.dv-status-words').textContent = '字数: ' + (d.words || 0);
    var warn = dvQ(st.panel, '.dv-status-warn');
    var ws = d.warnings || [];
    if (ws.length) { warn.textContent = ws.join('；'); warn.hidden = false; }
    else { warn.textContent = ''; warn.hidden = true; }
    dvReportPage(st);
  }

  /** 缩放：整叠纸用 CSS zoom，缩放后的页高按第一张真纸的矩形量（不用抄常数）。 */
  function dvSetZoom(st, z) {
    st.zoom = Math.max(50, Math.min(200, z));
    var stack = dvQ(st.panel, '.dv-paper-stack');
    if (stack) stack.style.zoom = (st.zoom / 100);
    dvQ(st.panel, '.dv-zoom-value').textContent = st.zoom + '%';
    dvQ(st.panel, '.dv-zoom').style.setProperty('--dv-zoom-fill', ((st.zoom - 50) / 150 * 100).toFixed(1) + '%');
    dvReportPage(st);
  }

  /** 状态栏「第 n 页, 共 m 页」：按滚动位置落在第几张纸上，m 是 dvReflow 排出来的页数。 */
  function dvReportPage(st) {
    var scroll = dvQ(st.panel, '.dv-scroll');
    if (!scroll) return;
    var paper = dvQ(st.panel, '.dv-paper.dv-paged');
    var step = paper ? paper.getBoundingClientRect().height + 18 : st.pageH + 18;
    var cur = Math.min(st.pages, Math.floor(scroll.scrollTop / Math.max(1, step)) + 1);
    dvQ(st.panel, '.dv-status-pages').textContent = '第 ' + cur + ' 页, 共 ' + st.pages + ' 页';
  }

  /** 一枚面板只绑一次：页签切换、命令总线、字号/字体下拉、缩放、滚动报页数。 */
  function dvBind(panel, st) {
    panel.addEventListener('click', function (e) {
      if (typeof ovRememberFocus === 'function') ovRememberFocus(panel, st.key, e);
      var rt = e.target.closest ? e.target.closest('[data-dv-tab]') : null;
      if (rt) {
        var tab = rt.getAttribute('data-dv-tab');
        dvQA(panel, '.dv-rtab').forEach(function (b) {
          var on = b === rt;
          b.classList.toggle('active', on);
          b.setAttribute('aria-selected', on ? 'true' : 'false');
        });
        dvQA(panel, '.dv-ribbon-page').forEach(function (pg) {
          pg.hidden = (pg.getAttribute('data-dv-page') !== (tab === 'home' ? 'home' : tab));
        });
        return;
      }
      var z = e.target.closest ? e.target.closest('[data-dv-zoom]') : null;
      if (z) { dvSetZoom(st, st.zoom + (z.getAttribute('data-dv-zoom') === 'in' ? 10 : -10)); return; }
      var a = e.target.closest ? e.target.closest('[data-dv-a]') : null;
      if (a && typeof ovExec === 'function') ovExec('dv', st, a.getAttribute('data-dv-a'), a);
    });
    // 页眉/页脚那两条带子是重排时按 st.hf 重建的，所以键入的字要当场存回状态，
    // 否则下一次翻页/插入就把用户刚写的字洗掉。
    panel.addEventListener('input', function (e) {
      var t = e.target;
      if (t && t.classList && t.classList.contains('dv-hf')) ovHfRemember(panel, st.key, t);
    });
    panel.addEventListener('change', function (e) {
      if (typeof ovSelectChanged !== 'function') return;
      var c = e.target.className || '';
      if (c.indexOf('dv-font-size') >= 0) ovSelectChanged('dv', st, 'font-size', e.target.value);
      else if (c.indexOf('dv-font-family') >= 0) ovSelectChanged('dv', st, 'font-family', e.target.value);
    });
    var scroll = dvQ(panel, '.dv-scroll');
    if (scroll) scroll.addEventListener('scroll', function () { dvReportPage(st); });
  }
