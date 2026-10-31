// 验证【Word 预览：.doc / .docx 两种格式 + 版式格的导航外框 + 编辑工具栏】
//
//   0) .docx：「版式」页签显形、纸面至少一页、工具栏按钮齐（B/I/U/S + 上/下标 + 对齐 + 行距/缩进）
//   1) 点段落 p:2 → 范围提示落在 p:2；点「加粗」→ 纸面重排后该段真的变粗
//      （重排是重发 doc-layout 照文件画的，所以「变粗」证明**文件被改了**，不是乐观更新）
//   2) 「撤销」可用 → 点了回退，该段回到不加粗；「重做」再把那一步放回去
//   2c) ribbon 那几枚新旋钮：段落样式下拉（选项＝styles.xml 那三条）、大纲级别、
//       字号升降（按 Word 那张表跳档）、左缩进增减（一档 2 字符，发的是 em 不是磅）
//   2d) 查找：命中数、当前那条滚进视口、回车/Shift+回车双向环绕、Esc 把描痕撤干净，
//       且一整圈下来文件一个字节没动
//   2e) 页边距角标：每一张纸（含翻页克隆的那几张）的 ::before 四条边＝该节自己的四条 padding
//   3) 左栏大纲：条目数/层级/缩进都对齐后端读数；点一条 → 纸面滚到那一段且该条高亮
//   4) 状态栏：页码与纸面页数一致、字数非零；缩放 ±一档只改显示**不改页数**
//   5) .doc（Word 97-2003）：走 Markdown 预览 + 一句能力说明；**「版式」页签不显形**
//   6) 行网格 × 倍数行距：夹具五段各走一条分支（吸完整格再乘倍数 / 固定磅值不吸 / 没写行距吸成一格 /
//      明说不吸网格 / 混字号量不准就不动）——断的是**算出来的行高**，见下面 4) 那一段的理由
//   7) console.error = 0、pageerror = 0
//
// 为什么「变粗」要按重排后的纸面判，而不是按按钮的按下态判：
//   按下态来自前端自己的读数缓存，按钮亮了只能证明前端认为它亮了；
//   纸面是重发请求按**文件**画的，字重变了才说明后端真写进了 document.xml。
//   「界面变了、文件没变」正是这一族最难自查的症状，判据必须绕开它。
//
// 为什么缩放那条要断「页数不变」而不是断「字变大」：
//   缩放是**显示层**的东西，它的正确性全在「不许反过来影响排版」这一条上。
//   只断 label 从 100% 变 125%，一个「靠重排把纸放大」的错实现也能过——
//   而那种实现的症状是缩放一次页数就变，用户会以为文档被改了。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_doc_edit.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8367';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

const DOCX = 'doc_edit_fixture.docx';
const DOC = 'legacy.doc';
const GRID = 'doc_grid_fixture.docx';
const ANCHOR = 'p:2';

/** 纸面上某一段的读数（字重 + 文本）。每次现查：重排会把整棵纸面换掉。 */
const paraState = (page, anchor) => page.evaluate((a) => {
  const p = document.querySelector('#fmFormatPaper p[data-anchor="' + a + '"]');
  if (!p) return null;
  const s = p.querySelector('span') || p;
  return { weight: getComputedStyle(s).fontWeight, text: (p.textContent || '').trim() };
}, anchor);

const weightOf = (st) => (st ? (parseInt(st.weight, 10) || 400) : -1);

/** 等纸面上某段的字重进入（或退出）加粗区间。 */
const waitWeight = (page, anchor, wantBold) => page.waitForFunction((args) => {
  const p = document.querySelector('#fmFormatPaper p[data-anchor="' + args.a + '"]');
  if (!p) return false;
  const s = p.querySelector('span') || p;
  const w = parseInt(getComputedStyle(s).fontWeight, 10) || 400;
  return args.bold ? w >= 600 : w < 600;
}, { a: anchor, bold: wantBold }, { timeout: 20000 });

/** 状态栏那一行读数（页码/字数/缩放标签）。 */
const statusOf = (page) => page.evaluate(() => {
  const t = (id) => {
    const n = document.getElementById(id);
    return n ? (n.textContent || '').trim() : '';
  };
  return {
    page: t('fmDocPage'),
    words: t('fmDocWords'),
    zoom: t('fmZoomVal'),
    secs: document.querySelectorAll('#fmFormatPaper .wp-sec').length,
    // 缩放真的落到元素上了没有：算出来的 zoom 不是 1 就说明那个属性没被浏览器认（只在 label 上改数字的假实现会露在这里）。
    zoomApplied: (() => {
      const d = document.querySelector('#fmFormatPaper .fm-doc-pages');
      return d ? String(getComputedStyle(d).zoom) : '';
    })(),
  };
});

/** 拿状态栏那句「第 N 页 / 共 M 页」里的两个数。 */
function pageNums(s) {
  const m = /第\s*(\d+)\s*页\s*\/\s*共\s*(\d+)\s*页/.exec(s || '');
  return m ? { cur: Number(m[1]), total: Number(m[2]) } : null;
}

/** 文件面板默认是折叠的（.dock-acc-section.collapsed），先展开再谈双击。 */
async function ensureFilePanel(page) {
  await page.waitForFunction(
    () => !!document.querySelector('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]'),
    { timeout: 10000 }
  );
  const collapsed = await page.evaluate(() => {
    const s = document.querySelector('.dock-acc-section[data-acc="directory"]');
    return !!s && s.classList.contains('collapsed');
  });
  if (collapsed) {
    await page.click('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]');
  }
  // 栏顶那排按钮 2026-10-24 撤了，判据换成「worker 选上了」（见 lib/harness.js 的 filePanelReady）。
  await H.filePanelReady(page);
}

/** 文件面板里双击某个文件名（双击＝打开，见 renderFiles）。 */
async function openFileRow(page, name) {
  await ensureFilePanel(page);
  await H.ctxFilePanel(page, 'reload');  // 刷新现在住在右键菜单里
  await page.waitForFunction(
    (n) => Array.from(document.querySelectorAll('#fileList li.file-item .fname span'))
      .some((s) => (s.textContent || '').trim() === n),
    name,
    { timeout: 10000 }
  );
  const row = page.locator('#fileList li.file-item', { hasText: name }).first();
  await row.dblclick();
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    return !!m && m.classList.contains('active');
  }, { timeout: 10000 });
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);
    // 「撤销」走的是原生 confirm：不接住它，Playwright 默认 dismiss，撤销永远不落。
    page.on('dialog', (d) => d.accept());
    // 把 files/doc-format 这条线的往返抓下来：断言失败时它是第一手证据。
    // 「点了按钮没反应」有太多可能的落脚点（没发出去 / 400 / 后端跳过了这一条），
    // 只按 DOM 判的话，红的时候只能看到「没变」，看不出卡在哪一跳。
    const fmtCalls = [];
    page.on('response', (r) => {
      if (r.url().indexOf('/files/doc-format') < 0) return;
      r.text().then((t) => fmtCalls.push({ status: r.status(), body: t }))
        .catch((e) => fmtCalls.push({ status: r.status(), body: '<读不到响应体:' + e + '>' }));
    });

    // ══ 0) .docx：版式页签 + 纸面 + 工具栏 ══
    await openFileRow(page, DOCX);

    const tabVisible = await page.evaluate(() => {
      const t = document.getElementById('fmTabLayout');
      return t ? getComputedStyle(t).display !== 'none' : false;
    });
    H.check(results, '.docx：「版式」页签显形', tabVisible);

    await page.click('#fmTabLayout');
    await page.waitForFunction(
      (a) => !!document.querySelector('#fmFormatPaper p[data-anchor="' + a + '"]'),
      ANCHOR,
      { timeout: 15000 }
    );

    const paper = await page.evaluate(() => ({
      secs: document.querySelectorAll('#fmFormatPaper .wp-sec').length,
      paras: document.querySelectorAll('#fmFormatPaper p[data-anchor]').length,
      htmlEmpty: (document.getElementById('fmFormatPaper').innerHTML || '').trim().length === 0
    }));
    H.check(results, '.docx：纸面至少排出一页', paper.secs >= 1 && !paper.htmlEmpty,
      JSON.stringify(paper));
    H.check(results, '.docx：段落带 data-anchor（工具栏靠它定位）', paper.paras >= 3,
      'paras=' + paper.paras);

    const bar = await page.evaluate(() => {
      const keys = Array.from(document.querySelectorAll('#fmFormatBar [data-fmt-key]'))
        .map((b) => b.getAttribute('data-fmt-key'));
      return {
        keys,
        selects: document.querySelectorAll('#fmFormatBar .fm-fmt-select').length,
        outlineSel: !!document.querySelector('#fmFormatBar .fm-fmt-outline'),
        undoDisabled: (document.getElementById('fmFormatBar')
          .querySelector('[data-fmt-key="undo"]') || {}).disabled,
        redoDisabled: (document.getElementById('fmFormatBar')
          .querySelector('[data-fmt-key="redo"]') || {}).disabled,
      };
    });
    const need = ['undo', 'redo', 'bold', 'italic', 'underline', 'strike', 'super', 'sub',
      'al-left', 'al-center', 'al-right', 'al-both', 'defaults', 'page'];
    const missing = need.filter((k) => bar.keys.indexOf(k) < 0);
    H.check(results, '.docx：工具栏按钮齐（撤销/重做/粗斜下删/上下标/对齐/整篇入口）',
      missing.length === 0, 'missing=' + JSON.stringify(missing));
    H.check(results, '.docx：字号/字体/颜色/高亮/大纲级别五枚下拉在位',
      bar.selects >= 5 && bar.outlineSel, 'selects=' + bar.selects + ' outline=' + bar.outlineSel);
    H.check(results, '没有改动时「撤销」「重做」都是禁用的',
      bar.undoDisabled === true && bar.redoDisabled === true,
      'undo=' + bar.undoDisabled + ' redo=' + bar.redoDisabled);

    // ══ 0b) 状态栏：页码 / 字数 / 缩放 ══
    // 翻页是在纸面插完之后**异步**排的（等字体 + 双 rAF），所以「段落出现在 DOM 里」
    // 不等于「已经排完页」。不等这一下，下面读到的是排页前的旧状态（实测：共 1 页、0 字，
    // 而且这时点大纲会偏 161px——因为点完之后分页才落地、位置又变了一次）。
    // 判据就用状态栏自己那句话：它印出「共 N 页」（N≥2）时，分页必然是跑完了。
    await page.waitForFunction(() => {
      const m = /共\s*(\d+)\s*页/.exec((document.getElementById('fmDocPage') || {}).textContent || '');
      return !!m && Number(m[1]) >= 2;
    }, { timeout: 15000 }).catch(() => { /* 判据在下面：红的时候要看到状态栏到底印了什么 */ });

    const st0 = await statusOf(page);
    const pn0 = pageNums(st0.page);
    H.check(results, '.docx：状态栏页码格式正确且与纸面页数一致',
      !!pn0 && pn0.total === st0.secs && pn0.total >= 2,
      JSON.stringify({ status: st0.page, secs: st0.secs }));
    H.check(results, '.docx：字数非零（正文字数，不含页眉页脚）',
      /^[1-9]\d*\s*字$/.test(st0.words), JSON.stringify(st0.words));

    await page.click('#fmZoomIn');
    const stZ = await statusOf(page);
    // 缩放只该改显示：页数必须一动不动。这条是「缩放实现选错了」的唯一防线——
    // 靠重排把纸放大的写法能过 label 断言，但一缩页数就变。
    H.check(results, '放大一档：标签到 125% 且真的落到了缩放层上',
      stZ.zoom === '125%' && stZ.zoomApplied === '1.25',
      JSON.stringify({ zoom: stZ.zoom, applied: stZ.zoomApplied }));
    H.check(results, '放大一档：纸面页数不变（缩放不重排）', stZ.secs === st0.secs,
      'before=' + st0.secs + ' after=' + stZ.secs);
    await page.click('#fmZoomVal');
    const stR = await statusOf(page);
    H.check(results, '点缩放数字回到 100%（且页数仍不变）',
      stR.zoom === '100%' && stR.zoomApplied === '1' && stR.secs === st0.secs,
      JSON.stringify(stR));

    // ══ 0c) 左栏大纲：条目 / 层级 / 缩进 ══
    const outline = await page.evaluate(() => {
      const pane = document.getElementById('fmOutline');
      const items = Array.from(document.querySelectorAll('#fmOutline .fm-outline-item'));
      return {
        visible: !!pane && getComputedStyle(pane).display !== 'none'
          && pane.getBoundingClientRect().width > 100,
        n: items.length,
        levels: items.map((i) => Number(i.getAttribute('data-level'))),
        indents: items.map((i) => Math.round(parseFloat(getComputedStyle(i).paddingLeft))),
        texts: items.map((i) => (i.textContent || '').trim()),
      };
    });
    H.check(results, '.docx：左栏大纲显形', outline.visible, 'visible=' + outline.visible);
    H.check(results, '.docx：大纲按 data-outline 建出 4 条', outline.n === 4,
      JSON.stringify(outline.texts));
    // 层级两路来源都要有：0/2 是段属性直接写的，0/1 是 styles.xml 里那条样式给的。
    // 只断「有 4 条」的话，「层级取自样式表」那一路坏了还是绿的。
    H.check(results, '大纲层级两路来源都读出来了（[0,0,1,2]）',
      JSON.stringify(outline.levels) === '[0,0,1,2]', JSON.stringify(outline.levels));
    H.check(results, '大纲缩进随层级递增',
      outline.indents[2] > outline.indents[1] && outline.indents[3] > outline.indents[2],
      JSON.stringify(outline.indents));

    // 点最后一条（层级最深、位置在文档中段）→ 纸面滚过去 + 该条高亮
    const target = await page.evaluate(() => {
      const it = document.querySelectorAll('#fmOutline .fm-outline-item')[3];
      const a = it.getAttribute('data-anchor');
      it.click();
      return a;
    });
    await page.waitForTimeout(400);
    const jump = await page.evaluate((a) => {
      const paper = document.getElementById('fmFormatPaper');
      const p = document.querySelector('#fmFormatPaper p[data-anchor="' + a + '"]');
      if (!p) return { missing: true };
      const item = Array.from(document.querySelectorAll('#fmOutline .fm-outline-item'))
        .filter((x) => x.getAttribute('data-anchor') === a)[0];
      return {
        delta: Math.round(p.getBoundingClientRect().top - paper.getBoundingClientRect().top),
        scrolled: paper.scrollTop > 0,
        on: !!item && item.classList.contains('on'),
      };
    }, target);
    H.check(results, '点大纲一条：纸面滚到那一段（段顶贴住滚动口）',
      !jump.missing && jump.scrolled && Math.abs(jump.delta) <= 40, JSON.stringify(jump) + ' anchor=' + target);
    H.check(results, '被点的那一条高亮为「当前」', jump.on === true, JSON.stringify(jump));

    // 标题段是**一节之始**，不是容器：纸口落在两条标题之间（正读上一条的正文）时，亮的该是上一条。
    // 这一格钉的是 08g 里那个分派（fmNavItemsAreUnits）——把容器那把尺子（「下沿还在纸口之下的第一枚」）
    // 套到标题上，读数会在标题还没进视野时就整节跳到下一条；反过来把段首那把尺子套到 xlsx/pptx 的表与张上，
    // 纸面夹到纸尾时读数会留在已经整枚滚出视野的那一枚（版式套件的 xlsx 那一格抓的是后半）。
    const gapMid = await page.evaluate(() => {
      const paper = document.getElementById('fmFormatPaper');
      const its = Array.from(document.querySelectorAll('#fmOutline .fm-outline-item'));
      const elOf = (k) => document.querySelector('#fmFormatPaper p[data-anchor="'
        + its[k].getAttribute('data-anchor') + '"]');
      const a = elOf(2), b = elOf(3);
      if (!a || !b) return { missing: true };
      const pr = paper.getBoundingClientRect();
      const doc = (e) => { const r = e.getBoundingClientRect(); return [r.top - pr.top + paper.scrollTop, r.bottom - pr.top + paper.scrollTop]; };
      const ta = doc(a), tb = doc(b);
      // 退化守卫：两条标题之间必须真有一段距离（正文），否则这一格量的是「挨着的两条」，谈不上读数。
      const gap = tb[0] - ta[1];
      if (gap < 8) return { gap: gap, degraded: true };
      paper.scrollTop = Math.round(ta[1] + gap / 2);
      return { gap: Math.round(gap), at: paper.scrollTop };
    });
    await page.waitForTimeout(300);
    const gapRead = await page.evaluate(() => {
      const its = Array.from(document.querySelectorAll('#fmOutline .fm-outline-item'));
      return { on: its.map((x, i) => (x.classList.contains('on') ? i : -1)).filter((i) => i >= 0) };
    });
    H.check(results, '纸口落在两条标题中间时，亮的是上一条（标题按段首读数，不按容器）',
      !gapMid.missing && !gapMid.degraded && gapRead.on.length === 1 && gapRead.on[0] === 2,
      JSON.stringify({ mid: gapMid, read: gapRead }));

    // 滚回顶部：滚动时那条高亮要跟着走（状态栏页码也一样）。
    await page.evaluate(() => { document.getElementById('fmFormatPaper').scrollTop = 0; });
    await page.waitForTimeout(300);
    const backTop = await statusOf(page);
    H.check(results, '滚回顶部：状态栏页码回到第 1 页',
      (pageNums(backTop.page) || {}).cur === 1, JSON.stringify(backTop.page));

    // ══ 0d) 版面骨架的几何 ══
    // 「差得多」不是缺个类名，是**位置不对**。所以这一节不查 DOM 有没有，只量盒子：
    // 大纲栏在左、主区吃掉剩下的、状态栏在可视区内、纸面自己滚、A4 居中。
    const geo = await page.evaluate(() => {
      const r = (id) => {
        const n = document.getElementById(id);
        if (!n) return null;
        const b = n.getBoundingClientRect();
        return { x: Math.round(b.left), y: Math.round(b.top), w: Math.round(b.width), h: Math.round(b.height) };
      };
      const paper = document.getElementById('fmFormatPaper');
      const page1 = document.querySelector('#fmFormatPaper .wp-sec');
      const pb = paper.getBoundingClientRect();
      const q = page1 ? page1.getBoundingClientRect() : null;
      return {
        outline: r('fmOutline'),
        main: r('fmDocMain'),
        bar: r('fmFormatBar'),
        status: r('fmDocStatus'),
        paper: { y: Math.round(pb.top), w: Math.round(pb.width), h: Math.round(pb.height), sw: paper.scrollWidth, ch: paper.clientHeight, sh: paper.scrollHeight },
        page1: q ? { w: Math.round(q.width), cx: Math.round(q.left + q.width / 2) } : null,
        paperCx: Math.round(pb.left + pb.width / 2),
        modalBottom: Math.round(document.getElementById('fmBodyLayout').getBoundingClientRect().bottom),
      };
    });
    H.check(results, '骨架：大纲栏在左且宽 208，主区吃掉剩下的宽度',
      !!geo.outline && geo.outline.w === 208 && geo.outline.x < geo.main.x
      && Math.abs(geo.outline.w + geo.main.w - (geo.main.x + geo.main.w)) <= 2,
      JSON.stringify({ outline: geo.outline, main: geo.main }));
    H.check(results, '骨架：工具栏在纸面上方、状态栏在纸面下方（三段纵向不重叠）',
      geo.bar.y + geo.bar.h <= geo.paper.y + 2 && geo.paper.y + geo.paper.h <= geo.status.y + 2,
      JSON.stringify({ bar: geo.bar, paper: geo.paper, status: geo.status }));
    H.check(results, '骨架：状态栏整条落在模态可视区内（没被缩放推出屏幕）',
      geo.status.h >= 20 && geo.status.y + geo.status.h <= geo.modalBottom + 2,
      JSON.stringify({ status: geo.status, modalBottom: geo.modalBottom }));
    H.check(results, '骨架：纸面只在纵向滚（没有横向滚动条）',
      geo.paper.sw <= geo.paper.w + 2 && geo.paper.sh > geo.paper.ch,
      JSON.stringify(geo.paper));
    H.check(results, '骨架：A4 纸宽约 793px 且在纸面里居中',
      !!geo.page1 && Math.abs(geo.page1.w - 793) <= 4 && Math.abs(geo.page1.cx - geo.paperCx) <= 4,
      JSON.stringify({ page1: geo.page1, paperCx: geo.paperCx }));

    // ══ 1) 点段落 → 加粗 ══
    await page.click('#fmFormatPaper p[data-anchor="' + ANCHOR + '"]');
    await page.waitForTimeout(200);
    const hint = await page.evaluate(() => {
      const n = document.getElementById('fmFmtHint');
      return n ? (n.textContent || '') : '';
    });
    H.check(results, '点段落：范围提示落在 ' + ANCHOR, hint.indexOf(ANCHOR) >= 0, JSON.stringify(hint));

    const before = await paraState(page, ANCHOR);
    H.check(results, '加粗前该段不是粗体（夹具起点正确）', weightOf(before) < 600,
      JSON.stringify(before));

    await page.click('#fmFormatBar [data-fmt-key="bold"]');
    await waitWeight(page, ANCHOR, true).catch(() => { /* 判据在下面，红的时候要看到线上回包 */ });
    const after = await paraState(page, ANCHOR);
    H.check(results, '点「加粗」：重排后该段变粗（＝文件真的被改了）', weightOf(after) >= 600,
      JSON.stringify(after) + ' wire=' + JSON.stringify(fmtCalls));

    const undoEnabled = await page.evaluate(() => {
      const b = document.getElementById('fmFormatBar').querySelector('[data-fmt-key="undo"]');
      return b ? !b.disabled : false;
    });
    H.check(results, '改完之后「撤销」可用', undoEnabled, 'enabled=' + undoEnabled);

    // ══ 2) 撤销：回到上一步 ══
    await page.click('#fmFormatBar [data-fmt-key="undo"]');
    await waitWeight(page, ANCHOR, false).catch(() => { /* 同上：判据在下面 */ });
    const undone = await paraState(page, ANCHOR);
    H.check(results, '点「撤销」：该段回到不加粗', weightOf(undone) < 600,
      JSON.stringify(undone) + ' wire=' + JSON.stringify(fmtCalls));

    const histAfterUndo = await page.evaluate(() => {
      const q = (k) => document.getElementById('fmFormatBar').querySelector('[data-fmt-key="' + k + '"]');
      return { undo: !q('undo').disabled, redo: !q('redo').disabled };
    });
    H.check(results, '撤销之后：撤销转灰、重做转亮（两条快照的存亡是相反的）',
      histAfterUndo.undo === false && histAfterUndo.redo === true, JSON.stringify(histAfterUndo));

    // ══ 2b) 重做：把刚撤销的那一步放回去 ══
    // 反向那一步最容易写错的地方是「当前字节存进了哪条快照」，写反的症状是
    // 「重做之后文件变回改前」——按钮亮着、看着像成功了。所以判据仍然打在纸面的字重上。
    await page.click('#fmFormatBar [data-fmt-key="redo"]');
    await waitWeight(page, ANCHOR, true).catch(() => { /* 同上 */ });
    const redone = await paraState(page, ANCHOR);
    H.check(results, '点「重做」：该段又变粗（撤销的那一步真被放回去了）',
      weightOf(redone) >= 600, JSON.stringify(redone) + ' wire=' + JSON.stringify(fmtCalls));
    const histAfterRedo = await page.evaluate(() => {
      const q = (k) => document.getElementById('fmFormatBar').querySelector('[data-fmt-key="' + k + '"]');
      return { undo: !q('undo').disabled, redo: !q('redo').disabled };
    });
    H.check(results, '重做之后：撤销又可用、重做转灰',
      histAfterRedo.undo === true && histAfterRedo.redo === false, JSON.stringify(histAfterRedo));

    // ══ 2c) ribbon 上那几枚新旋钮：段落样式 / 大纲级别 / 字号升降 / 左缩进增减 ══
    //
    // 判据仍旧打在**重排后的纸面**上，但比字重那几条多一层意思：这几枚改的不是「有没有」
    // 而是「值是多少」，所以断的是纸面上的**属性值**（data-style、inline font-size、
    // inline margin-left）。按值断才杀得掉三类错实现——
    //   · 方向写反：字号码表是**降序**存的，升降两头若按升序扫描，从 12pt 点一次升会给 42pt；
    //   · 单位写错：缩进发成磅而不是字符，字号一变缩进就不再是「两字」（后端两套单位的原话）；
    //   · 乐观更新：前端把界面改了、文件没动——纸面是重发请求按文件画的，这类假成功在这里现形。
    const P2 = 'p:2';

    /** 纸面那一段的属性读数（inline 先看 run、再看段：字号住在 run 上，缩进住在段上）。 */
    const paperProp = (page, anchor) => page.evaluate((a) => {
      const p = document.querySelector('#fmFormatPaper p[data-anchor="' + a + '"]');
      if (!p) return { missing: true };
      const s = p.querySelector('span');
      return {
        styleId: p.getAttribute('data-style') || '',
        outline: p.getAttribute('data-outline') || '',
        fontSize: (s && s.style.fontSize) || p.style.fontSize || '',
        marginLeft: p.style.marginLeft || '',
        text: (p.textContent || '').trim(),
      };
    }, anchor);

    /** 等纸面上的属性变成期望值：apply 之后要重发 doc-layout 才重画，读早了拿到的是旧 DOM。
     *  到点还不符就把最后一次读数交回去——判据在下面，红的时候要看清它停在哪一步。 */
    async function waitPaperProp(page, anchor, pred, ms) {
      const deadline = Date.now() + (ms || 20000);
      for (;;) {
        const st = await paperProp(page, anchor);
        if (!st.missing && pred(st)) return st;
        if (Date.now() >= deadline) return st;
        await page.waitForTimeout(120);
      }
    }

    const styleSel = await page.evaluate(() => {
      const sel = document.querySelector('#fmFormatBar .fm-fmt-style');
      if (!sel) return null;
      return {
        values: Array.from(sel.options).map((o) => o.value),
        labels: Array.from(sel.options).map((o) => (o.textContent || '').trim()),
      };
    });
    H.check(results, '样式下拉的选项＝这份文档 styles.xml 里那三条（名字取 w:name，不是 id）',
      !!styleSel && JSON.stringify(styleSel.values) === '["","1","2","3"]'
      && styleSel.labels[1] === 'heading 1' && styleSel.labels[3] === 'heading 3',
      JSON.stringify(styleSel));

    await page.selectOption('#fmFormatBar .fm-fmt-style', '3');
    const styledP2 = await waitPaperProp(page, P2, (s) => s.styleId === '3');
    H.check(results, '选样式「heading 3」：重排后该段带上 data-style="3"（w:pStyle 真写进文件了）',
      styledP2.styleId === '3', JSON.stringify(styledP2) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));
    const echoStyle = await page.evaluate(() => {
      const sel = document.querySelector('#fmFormatBar .fm-fmt-style');
      return { value: sel.value, shown: (sel.options[0].textContent || '').trim() };
    });
    // 回显写在占位那一行上，value 必须退回空串：留着选中值，第二次点同一条样式就不发 change 了。
    H.check(results, '样式下拉回显当前段的样式名，且 value 退回空串（不然第二次点同一条没反应）',
      echoStyle.shown === 'heading 3' && echoStyle.value === '', JSON.stringify(echoStyle));
    const outlineEcho = await page.evaluate(() => {
      const sel = document.querySelector('#fmFormatBar .fm-fmt-outline');
      return sel ? (sel.options[0].textContent || '').trim() : '';
    });
    H.check(results, '套上 3 级标题后大纲级别下拉显出「3 级标题」（层级取自样式表那一路，0 基要 +1）',
      outlineEcho === '3 级标题', JSON.stringify({ echo: outlineEcho, p2: styledP2 }));

    // 大纲级别单独升回正文：这一枚只改 w:outlineLvl，不动样式，所以 data-style 必须还在。
    await page.selectOption('#fmFormatBar .fm-fmt-outline', '9');
    const demoted = await waitPaperProp(page, P2, (s) => s.outline === '' && s.styleId === '3');
    H.check(results, '大纲级别改「正文」：该段退出导航（data-outline 没了）但样式还在',
      demoted.outline === '' && demoted.styleId === '3',
      JSON.stringify(demoted) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));

    // 字号：先把该段钉成 12pt（夹具没写 w:sz，此时读到的是继承来的 16px＝12pt，
    // 但 inline 里没有它），再按升降两枚钮各挪一档——两档都要**按表**跳。
    await page.selectOption('#fmFormatBar .fm-fmt-size', '12');
    const sized12 = await waitPaperProp(page, P2, (s) => s.fontSize === '12pt');
    H.check(results, '字号下拉选「小四 12pt」：重排后该段 inline 就是 12pt',
      sized12.fontSize === '12pt', JSON.stringify(sized12) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));

    await page.click('#fmFormatBar [data-fmt-key="size-up"]');
    const sizedUp = await waitPaperProp(page, P2, (s) => s.fontSize === '14pt');
    H.check(results, 'A⁺：12pt 升一档＝四号 14pt（按表跳，不是 +1pt、也不是表上最大那档）',
      sizedUp.fontSize === '14pt', JSON.stringify(sizedUp) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));

    await page.click('#fmFormatBar [data-fmt-key="size-down"]');
    const sizedDown = await waitPaperProp(page, P2, (s) => s.fontSize === '12pt');
    H.check(results, 'Aˇ：14pt 降一档回到小四 12pt（降档扫反了会给五号 10.5 以外的一串）',
      sizedDown.fontSize === '12pt', JSON.stringify(sizedDown) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));

    // 左缩进：连点两次「增加缩进量」再点一次「减少缩进量」。
    // 断 em 而不是断 px：字号刚被改成 12pt，2em 就是两个字宽，而磅值会随字号漂。
    const indentState = async () => paperProp(page, P2);
    await page.click('#fmFormatBar [data-fmt-key="indent-in"]');
    const ind2 = await waitPaperProp(page, P2, (s) => s.marginLeft === '2em');
    H.check(results, '「增加缩进量」一档＝左缩进 2 字符（发成磅就不叫「两字」了）',
      ind2.marginLeft === '2em', JSON.stringify(ind2) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));
    await page.click('#fmFormatBar [data-fmt-key="indent-in"]');
    const ind4 = await waitPaperProp(page, P2, (s) => s.marginLeft === '4em');
    H.check(results, '再点一档是在当前值上累加＝4em（写死绝对值的实现会停在 2em）',
      ind4.marginLeft === '4em', JSON.stringify(ind4) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));
    await page.click('#fmFormatBar [data-fmt-key="indent-out"]');
    const indBack = await waitPaperProp(page, P2, (s) => s.marginLeft === '2em');
    H.check(results, '「减少缩进量」退回到 2em（当前值是从纸面 inline 的 em 反读回来的）',
      indBack.marginLeft === '2em', JSON.stringify(indBack) + ' wire=' + JSON.stringify(fmtCalls.slice(-1)));
    H.check(results, '缩进这一路没有把字号改动冲掉（两枚旋钮各改各的属性）',
      (await indentState()).fontSize === '12pt', JSON.stringify(await indentState()));

    // ══ 2d) 查找：只在纸面上找，不改文件 ══
    // 「尾段」在夹具里正好出现 40 次（尾段 1…尾段 40，各一段）。断这个**确切数**：
    // 少算＝漏了跨页的内容或只搜了当前页，多算＝把页眉页脚（每页一份）也数进去了。
    const findCount = () => page.evaluate(() => {
      const c = document.getElementById('fmFindCount');
      return {
        count: c ? (c.textContent || '').trim() : '',
        marks: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit').length,
        onN: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit.on').length,
        onText: (() => {
          const m = document.querySelector('#fmFormatPaper mark.fm-find-hit.on');
          return m ? m.textContent : '';
        })(),
      };
    });

    await page.fill('#fmFindBox', '尾段');
    await page.waitForFunction(() => (document.getElementById('fmFindCount') || {}).textContent === '1/40',
      undefined, { timeout: 15000 }).catch(() => { /* 判据在下面 */ });
    const f1 = await findCount();
    H.check(results, '输入「尾段」：命中 40 处并跳到第 1 处（数错＝搜漏了页，或多搜了页眉页脚）',
      f1.count === '1/40' && f1.marks === 40 && f1.onN === 1, JSON.stringify(f1));
    const f1box = await page.evaluate(() => {
      const m = document.querySelector('#fmFormatPaper mark.fm-find-hit.on');
      const paper = document.getElementById('fmFormatPaper');
      if (!m) return { missing: true };
      const r = m.getBoundingClientRect();
      const pr = paper.getBoundingClientRect();
      return { text: m.textContent, inView: r.top >= pr.top - 1 && r.bottom <= pr.bottom + 1 };
    });
    H.check(results, '当前那条描痕的文字＝查询串，且已滚进纸面视口',
      f1box.text === '尾段' && f1box.inView === true, JSON.stringify(f1box));

    await page.press('#fmFindBox', 'Enter');
    await page.waitForFunction(() => (document.getElementById('fmFindCount') || {}).textContent === '2/40',
      undefined, { timeout: 8000 }).catch(() => { /* 判据在下面 */ });
    H.check(results, '回车跳下一处：计数走到 2/40', (await findCount()).count === '2/40',
      JSON.stringify(await findCount()));

    await page.press('#fmFindBox', 'Shift+Enter');
    await page.waitForFunction(() => (document.getElementById('fmFindCount') || {}).textContent === '1/40',
      undefined, { timeout: 8000 }).catch(() => { /* 判据在下面 */ });
    await page.press('#fmFindBox', 'Shift+Enter');
    const fWrap = await findCount();
    H.check(results, '在第 1 处按 Shift+回车环绕到最后一条 40/40（不环绕就停在第 1 条）',
      fWrap.count === '40/40', JSON.stringify(fWrap));

    await page.press('#fmFindBox', 'Escape');
    await page.waitForFunction(() => document.querySelectorAll('#fmFormatPaper mark.fm-find-hit').length === 0,
      undefined, { timeout: 8000 }).catch(() => { /* 判据在下面 */ });
    const fClear = await findCount();
    H.check(results, 'Esc 清空：描痕全部撤掉、计数归空（mark 只活在 DOM 里，不许留在纸面上）',
      fClear.marks === 0 && fClear.count === '' && fClear.onN === 0, JSON.stringify(fClear));
    // 文件弹窗还在不在——这一条是上一那条的**后果**闸：弹窗在 document 上挂了「Esc 关窗」，
    // 查找框里按一下 Esc 若把事件放到 document，整张弹窗连同刚翻到的那一页一起消失，
    // 而用户想说的只是「不找了」。只断「描痕没了」的套件对这件事完全无感。
    const stillOpen = await page.evaluate(() => {
      const m = document.getElementById('fileModal');
      return !!m && m.classList.contains('active')
        && !!document.querySelector('#fmFormatPaper .wp-sec');
    });
    H.check(results, '按 Esc 只清查找，不关文件弹窗（Esc 在查找框里说的是「不找了」）',
      stillOpen, 'open=' + stillOpen);
    const fileUntouched = await paperProp(page, P2);
    H.check(results, '查找一圈下来，文件没被动过（该段还是样式 3＋12pt＋2em）',
      fileUntouched.styleId === '3' && fileUntouched.fontSize === '12pt' && fileUntouched.marginLeft === '2em',
      JSON.stringify(fileUntouched));

    // ══ 2e) 页边距角标：纸面四角那圈 L 形短线 ══
    // 图上那八条线画的是「版心在哪」，所以它的判据只有一个：**与这一节的页边距同位**。
    // 值是从 Go 侧算好的 padding 原样搬进自定义属性的（不重算），于是这里比的是
    // 「::before 的四条边」对「这张纸的四条 padding」——角标自己另算一套数就露在这里。
    const crop = await page.evaluate(() => {
      const secs = Array.from(document.querySelectorAll('#fmFormatPaper .wp-sec'));
      return {
        n: secs.length,
        rows: secs.map((s) => {
          const cs = getComputedStyle(s);
          const b = getComputedStyle(s, '::before');
          return {
            pad: [cs.paddingTop, cs.paddingRight, cs.paddingBottom, cs.paddingLeft].map(parseFloat),
            off: [b.top, b.right, b.bottom, b.left].map(parseFloat),
            layers: (b.backgroundSize || '').split(',').length,
            placed: (b.backgroundPosition || '').split(',').length,
            pe: b.pointerEvents,
            vars: ['--pad-t', '--pad-r', '--pad-b', '--pad-l'].map((v) => s.style.getPropertyValue(v)),
          };
        }),
      };
    });
    const cropOk = crop.n >= 2 && crop.rows.every((r) =>
      r.pad.every((v, i) => Math.abs(v - r.off[i]) < 0.6)
      && r.layers === 8 && r.placed === 8 && r.pe === 'none'
      && r.vars.every((v) => !!v));
    H.check(results, '页边距角标：每一张纸（含翻页克隆出来的那几张）都画在**这一节自己的**页边距上',
      cropOk, JSON.stringify(crop.rows.slice(0, 3)) + ' n=' + crop.n);
    H.check(results, '角标不吃鼠标：命中测试穿过去，纸面上的文字照样点得着',
      crop.rows.every((r) => r.pe === 'none'), JSON.stringify(crop.rows.map((r) => r.pe)));

    // ══ 3) .doc：Markdown 预览 + 能力说明 + 无版式页签 ══
    await page.click('#fmClose');
    await page.waitForFunction(() => {
      const m = document.getElementById('fileModal');
      return !!m && !m.classList.contains('active');
    }, { timeout: 8000 });

    await openFileRow(page, DOC);
    await page.waitForFunction(() => {
      const p = document.getElementById('fmBodyPreview');
      return !!p && (p.innerText || '').trim().length > 0
        && !document.querySelector('#fmBodyPreview .fm-pdf-loading');
    }, { timeout: 15000 });

    const legacy = await page.evaluate(() => {
      const p = document.getElementById('fmBodyPreview');
      const note = p.querySelector('.fm-doc-legacy');
      const t = document.getElementById('fmTabLayout');
      return {
        note: note ? (note.textContent || '') : '',
        noteInTextarea: (document.getElementById('fmTextarea').value || '').indexOf('旧版 .doc') >= 0,
        tabHidden: t ? getComputedStyle(t).display === 'none' : false,
        mdLen: (p.innerText || '').trim().length
      };
    });
    H.check(results, '.doc：正文读出来了（Markdown 预览可用）', legacy.mdLen > 20, 'len=' + legacy.mdLen);
    H.check(results, '.doc：画出了能力说明（读不出版式，没有版式页签）',
      legacy.note.indexOf('读不出') >= 0 && legacy.note.indexOf('版式') >= 0, JSON.stringify(legacy.note));
    H.check(results, '.doc：说明不进「源码」页签（它是界面上的实话，不是文档内容）',
      legacy.noteInTextarea === false, 'inTextarea=' + legacy.noteInTextarea);
    H.check(results, '.doc：「版式」页签不显形', legacy.tabHidden, 'hidden=' + legacy.tabHidden);

    // ══ 4) 行网格 × 倍数行距：吸完整格再乘倍数 ══
    //
    // 为什么这一族要在浏览器里判：Go 侧没有字体度量，「这一行自然多高」量不出来，
    // 于是每页行数、页数全是猜的。文件里写的两个数（w:docGrid/@w:linePitch 与 w:spacing/@w:line）
    // 由出口以 data-grid / line-height 递给预览页，合成什么值只能在这里量——
    // 所以这套件断的是**算出来的行高**，不是页数（页数还额外吃翻页与字体，红的时候分不清是哪一跳）。
    //
    // 五段各走一条分支，少一条都会让「统一 ×1.5」「统一吸」「谁都不吸」这类错实现蒙过去：
    //   p:0 1.5 倍＋网格 → 1.5 × 15.6pt = 23.4pt（Word 就是这个数；CSS 自己的 1.5 是 21px 量级，差一截）
    //   p:1 固定 21 磅＋网格 → 一动不动（固定行距本就不跟网格走）
    //   p:2 没写行距＋网格 → 吸成一格 15.6pt
    //   p:3 1.5 倍＋w:snapToGrid=0 → 听段自己的（CSS 的 1.5）
    //   p:4 1.5 倍＋混字号（各行行盒不齐）→ 量不准的不动手
    await page.click('#fmClose');
    await page.waitForFunction(() => {
      const m = document.getElementById('fileModal');
      return !!m && !m.classList.contains('active');
    }, { timeout: 8000 });

    await openFileRow(page, GRID);
    await page.click('#fmTabLayout');
    await page.waitForFunction(
      () => !!document.querySelector('#fmFormatPaper p[data-anchor="p:4"]'),
      { timeout: 15000 }
    );
    // 吸线跑过了没有：落地的那几个值带单位（'23.4pt'），文件自己写的倍数不带（'1.5'）。
    // 不等这一下，读到的是排版前的旧 DOM，五条断言会一起红在时序上而不是算错。
    //
    // 为什么盯 p:0 而不是「任一段的行高带单位」：夹具里 p:1 的 21pt 是**文件自己写的**，
    // 排版没跑它也已经是 '21pt'——用「任一段带单位」当闸等于一条恒真的等待，
    // 吸线整步没跑时五条断言会红在时序上，而红点看着像算错。
    // p:0 的那串只有吸线这一步发得出（文件写的是裸倍数 1.5），它才当得了这一下的凭证。
    await page.waitForFunction(
      () => {
        const p = document.querySelector('#fmFormatPaper p[data-anchor="p:0"]');
        return !!p && /pt$/.test(p.style.lineHeight || '');
      },
      { timeout: 15000 }
    ).catch(() => { /* 一条都没吸：判据在下面点名 */ });

    const gridRow = (anchor) => page.evaluate((a) => {
      const p = document.querySelector('#fmFormatPaper p[data-anchor="' + a + '"]');
      if (!p) return { missing: true };
      const cs = getComputedStyle(p);
      // rects / natRects：吸线那一步的两把尺子（行盒在「当前行距」与「normal」下的实际高度）。
      // 断言红了要能一眼看出是「没跑到吸线」「量出来不齐所以放弃了」还是「算出来但被只许变高挡住」——
      // 只有 lh 一个数的话，这三种红的修法完全不同。取完立刻还原，别把后一条断言的纸面弄脏。
      const box = (el) => {
        const r = document.createRange();
        r.selectNodeContents(el);
        return Array.from(r.getClientRects()).filter((x) => x.height > 0).map((x) => Math.round(x.height * 100) / 100);
      };
      const inline = p.style.lineHeight || '';
      const rects = box(p);
      p.style.lineHeight = 'normal';
      const natRects = box(p);
      p.style.lineHeight = inline;
      return {
        lh: parseFloat(cs.lineHeight),
        fs: parseFloat(cs.fontSize),
        inline,
        nosnap: !!p.getAttribute('data-nosnap'),
        rects, natRects,
      };
    }, anchor);

    const gridSec = await page.evaluate(() => {
      const s = document.querySelector('#fmFormatPaper .wp-sec');
      return s ? s.getAttribute('data-grid') || '' : '';
    });
    H.check(results, '行网格：sectPr 的 linePitch 以 data-grid 递给预览页（15.6pt）',
      gridSec === '15.6pt', 'data-grid=' + JSON.stringify(gridSec));

    const g0 = await gridRow('p:0');
    // 1.5 格 = 23.4pt = 31.2px。这条是本轮的正主：浏览器原先按 CSS 的 line-height:1.5 给的是
    // 字号的 1.5 倍（约 21px），每页因此多塞进三成行数，27 页的文档排成 20 页。
    H.check(results, '行网格：1.5 倍行距吸完整格再乘倍数＝23.4 磅（31.2px）',
      !g0.missing && Math.abs(g0.lh - 31.2) < 0.4, JSON.stringify(g0));

    const g1 = await gridRow('p:1');
    H.check(results, '行网格：固定 21 磅不跟网格走（还是 28px）',
      !g1.missing && Math.abs(g1.lh - 28) < 0.4 && g1.inline === '21pt', JSON.stringify(g1));

    const g2 = await gridRow('p:2');
    H.check(results, '行网格：没写行距的段吸成一格＝15.6 磅（20.8px）',
      !g2.missing && Math.abs(g2.lh - 20.8) < 0.4, JSON.stringify(g2));

    const g3 = await gridRow('p:3');
    H.check(results, '行网格：w:snapToGrid=0 的那段听段自己的（1.5 倍字号，不吸）',
      !g3.missing && g3.nosnap === true
      && Math.abs(g3.lh - g3.fs * 1.5) < 0.6 && Math.abs(g3.lh - 31.2) > 1,
      JSON.stringify(g3));

    const g4 = await gridRow('p:4');
    // 混字号那段各行行盒不齐，量出来的「自然行高」不可信——宁可少吸一段，
    // 也不给一段错的高（错的吸比不吸更假：它会把整页的行数算错）。
    H.check(results, '行网格：各行行盒不齐（混字号）的那段不动手',
      !g4.missing && Math.abs(g4.lh - g4.fs * 1.5) < 0.6, JSON.stringify(g4));

    // ══ 5) 无脚本报错 ══
    H.check(results, 'console.error = 0', h.errors.length === 0, JSON.stringify(h.errors.slice(0, 3)));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));
  } catch (e) {
    H.check(results, '脚本执行未抛异常', false, String(e && e.stack ? e.stack : e));
  } finally {
    await H.finish(results, browser);
  }
})();
