// 版式那一格换读者之后的三条新路，走**真产品路径**验：文件落进 worker 工作目录 →
// 前端文件面板双击 → GET /api/ai/workers/:id/files/doc-layout → 按响应里的 kind 选渲染器 →
// 浏览器里量最终落在屏幕上的形状。
//
// 断言分三层，缺一层就有一类症状抓不住：
//   A 分派：.xlsx/.pptx/.xls 都有「版式」页签，纸面按后端清单长出该长的单元数（缺一条＝左边那一栏是空的）
//   B 读数：名单/状态栏/警告条说的数来自后端清单，不来自纸面（按纸面数会把「没画上纸的那几张」说成不存在）
//   C 几何：**在浏览器里量**列宽、行高与形状落点——这一层 Go 侧判不了（没有字体、没有布局）
//
// .xls 那一段只到 A、B 两层：旧二进制这一路的读侧几何（列宽梯子、行高回落）在 Go 侧有整本判据，
// 而 ch 那把尺子与样式表是三种文件**共用**的一层（sheetproc 的 html.go），C 层在 .xlsx 那一段已经量过；
// 这一格多出来的独有事实是「档 B 的口径」——那四格画的必须是文件里那个数本身，不是折出来的一串。
//
// 为什么 C 层值得单独跑一趟真浏览器（本机实测过的两条都只在这层红）：
//   · 表宽缺省时 table-layout:fixed 根本不生效（CSS 2.1），文件写 42 字符的列画成 370 而不是 299；
//   · 应用那头的行距 1.6 被表格继承，把文件写的 30 磅一行撑成 26.47 磅——读侧一条都没错，画出来不对。
//   这两条的症状都是「预览能打开、形状是错的」，两半各自都不报错。
//
// 期望值全部从夹具自己的 spec 算（e2e/lib/make_xlsx.js 的 GRID_FIXTURE / make_pptx.js 的 DECK_FIXTURE），
// 脚本里不复述文件尺寸——复述就是第二把尺子，改夹具时会漏改这里，红点落在时序上而不是算错上。
// 唯一的例外是 Excel 那条 px = round(N×mdw + 5) 的加数 5 与行号槽的 4 字符：那是**规范里的数**，
// 从规范抄与从实现抄是两件事，所以照规范钉，实现跟着改就要这里一起红。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_doc_layout_three.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));
const { GRID_FIXTURE, DEFAULT_ROW_PT, E2E_FILE_NAME: XLSX } = require(path.resolve(__dirname, 'lib/make_xlsx.js'));
const { DECK_FIXTURE, E2E_FILE_NAME: PPTX } = require(path.resolve(__dirname, 'lib/make_pptx.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8373';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

// 两份新版的文件名跟着夹具自己走（XLSX / PPTX 由 require 改名带进来），这里不再抄一遍。
//
// 旧版 .xls 那一份没法在浏览器侧现造（zip.js 只够 OOXML 那两种），它是 e2e/fixtures/ 里在册的字节，
// 形状由 run_doc_layout_three.sh 那条 sha1 钉住。下面这几个数是照着那枚字节的 BIFF 记录数的：
// 一张「数字表」，第一行四格都存 1234.5，衣服依次是 常规 / 内置 14（日期） / 内置 10（两位小数） /
// 自定义 164（文件里那条 FORMAT 写的是 "0.00%"）。所以档 B 那两笔账是 2 与 1，四格全画成原值。
// 换字节就得重新按记录数一遍——只改这里的数不算验证。
const XLS_FIXTURE = {
  file: 'layout_legacy.xls',
  sheet: '数字表',
  value: '1234.5',
  rawNumber: 2,
  rawDate: 1,
};

// 磅→像素：CSS 规定 96px = 72pt，与屏幕 DPI 无关（这一条与产品里那把尺子同源，见 slideproc 包注释）。
const PT = (pt) => pt * 96 / 72;
const EXCEL_COL_PAD_PX = 5;   // xlsx 那条 px = round(N×mdw + 5) 的加数
const ROW_HEAD_CHARS = 4;     // 行号槽的宽度（字符），冻结列的 left 就是它

const near = (a, b, tol) => typeof a === 'number' && Math.abs(a - b) <= tol;

/** 文件面板默认折叠：先展开，再确认 worker 真的选上了（没选上就继续断言只会得到假失败，判据见 H.filePanelReady）。 */
async function ensureFilePanel(page) {
  await page.waitForFunction(
    () => !!document.querySelector('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]'),
    { timeout: 10000 });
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

/** 双击文件名打开。 */
async function openFileRow(page, name) {
  await ensureFilePanel(page);
  await H.ctxFilePanel(page, 'reload');  // 刷新现在住在右键菜单里
  await page.waitForFunction(
    (n) => Array.from(document.querySelectorAll('#fileList li.file-item .fname span'))
      .some((s) => (s.textContent || '').trim() === n),
    name, { timeout: 10000 });
  await page.locator('#fileList li.file-item', { hasText: name }).first().dblclick();
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    return !!m && m.classList.contains('active');
  }, { timeout: 10000 });
}

async function closeFile(page) {
  await page.click('#fmClose');
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    return !!m && !m.classList.contains('active');
  }, { timeout: 8000 });
}

/** 打开一份文件并切到「版式」页签，等纸面长出该长的单元数。
 *  等的是**这一族该有几个单元**，不是「有没有节点」：单元数为 0 时这一句会超时，
 *  而不是让后面每一条都红在「读不到元素」上——那种报告看不出分派塌了还是渲染塌了。 */
async function openLayout(page, name, unitSel, wantUnits) {
  await openFileRow(page, name);
  const tabShown = await page.evaluate(() => {
    const t = document.getElementById('fmTabLayout');
    return !!t && getComputedStyle(t).display !== 'none';
  });
  await page.click('#fmTabLayout');
  await page.waitForFunction(
    (a) => document.querySelectorAll('#fmFormatPaper ' + a.sel).length === a.n,
    { sel: unitSel, n: wantUnits }, { timeout: 20000 });
  // 等纸面这一族的动画跑完再谈量尺寸：弹窗开合带的是 transform，动画中途那一帧
  // getBoundingClientRect 会被缩放（本机实测：1280 的画布量成 1260.58，而形状自己的
  // offsetLeft 不受 transform 影响、照旧对得上——两条一起红才像是时序，不像是几何算错）。
  await page.waitForFunction(() => {
    const p = document.getElementById('fmFormatPaper');
    return !p || p.getAnimations({ subtree: true }).length === 0;
  }, { timeout: 8000 });
  return tabShown;
}

/** 版式提示条里的全部文字（先展开再读：缺省是折叠的，折叠态只露首条）。 */
const warnText = (page) => page.evaluate(() => {
  const box = document.getElementById('fmLayoutWarn');
  if (!box) return { has: false, text: '' };
  const head = box.querySelector('.fm-warn-head');
  const body = box.querySelector('.fm-warn-body');
  if (body && body.hidden && head) head.click();
  return { has: true, text: (body ? body.textContent : '') + '|' + (head ? head.textContent : '') };
});

/** 左边那一栏的名单（文字 + 条目数）。 */
const navItems = (page) => page.evaluate(() => Array.from(
  document.querySelectorAll('#fmOutlineBody .fm-outline-item'))
  .map((d) => ({ text: (d.textContent || '').trim(), anchor: d.getAttribute('data-anchor') })));

/** 点名单第 i 条，量第 i 枚单元有没有被带到位。
 *
 *  三步是判据的一部分，不是铺垫：
 *  ① 先把缩放推到顶——内容比视口矮的话纸面根本没有可滚的距离，「点一条什么也没动」
 *     与「本来就停在那儿」在这一格里会长得一模一样（maxScroll 那条退化守卫就是留给这一种的）；
 *  ② 先把纸滚回顶，让点击前目标离上沿有一段路；
 *  ③ 判的是「落在几何允许的位置上」而不是「一定贴到上沿」：scrollIntoView({block:'start'})
 *     在最后几枚单元上会被最大滚动量夹住，贴不到顶不是病，夹错位置才是。 */
async function clickNavAndCheck(page, i, unitSel) {
  for (let k = 0; k < 6; k++) {
    const can = await page.evaluate(() => {
      const b = document.getElementById('fmZoomIn');
      if (!b || b.disabled) return false;
      b.click();
      return true;
    });
    if (!can) break;
  }
  await page.evaluate(() => { document.getElementById('fmFormatPaper').scrollTop = 0; });
  const before = await page.evaluate((a) => {
    const paper = document.getElementById('fmFormatPaper');
    const pr = paper.getBoundingClientRect();
    const unit = paper.querySelectorAll(a.sel)[a.i];
    return unit ? Math.round((unit.getBoundingClientRect().top - pr.top) * 10) / 10 : null;
  }, { sel: unitSel, i });
  await page.locator('#fmOutlineBody .fm-outline-item').nth(i).click();
  const after = await page.evaluate((a) => {
    const paper = document.getElementById('fmFormatPaper');
    const unit = paper.querySelectorAll(a.sel)[a.i];
    if (!unit) return { exists: false };
    const pr = paper.getBoundingClientRect(), ur = unit.getBoundingClientRect();
    const delta = Math.round((ur.top - pr.top) * 10) / 10;
    const maxScroll = paper.scrollHeight - paper.clientHeight;
    // 这一枚在文档坐标里的上沿（视口偏移 + 当前滚动量），与刚点之前那个数同源同刻度。
    const docTop = (ur.top - pr.top) + paper.scrollTop;
    return {
      exists: true, delta: delta, maxScroll: maxScroll,
      want: Math.round((docTop - Math.min(docTop, maxScroll)) * 10) / 10,
    };
  }, { sel: unitSel, i });
  return Object.assign({ i: i, before: before }, after);
}

// ──── A/B 层：分派与读数（xlsx） ────
async function readoutXlsx(page) {
  const sheetNames = GRID_FIXTURE.map((sh) => sh.name);
  const units = await page.evaluate(() => Array.from(
    document.querySelectorAll('#fmFormatPaper .ws-sheet'))
    .map((s) => ({
      name: s.getAttribute('data-sheet'),
      rows: s.querySelectorAll('tbody tr').length,
      cols: s.querySelectorAll('colgroup col.ws-col').length,
      hiddenMarked: s.hasAttribute('data-sheet-hidden'),
    })));
  H.check(results, 'xlsx：纸面每张表一枚单元，名字＝文件里的表名（含被隐藏的与空的）',
    units.length === sheetNames.length && units.map((u) => u.name).join('|') === sheetNames.join('|'),
    JSON.stringify(units));

  const nav = await navItems(page);
  const wantNav = GRID_FIXTURE.map((s) => s.name + (s.state === 'hidden' ? '（文件里被隐藏）' : ''));
  H.check(results, 'xlsx：左边那一栏＝后端清单（隐藏那条带着它为什么不该出现的说明）',
    nav.length === wantNav.length && nav.every((n, i) => n.text === wantNav[i]),
    JSON.stringify(nav));

  const status = await page.evaluate(() => ({
    page: (document.getElementById('fmDocPage') || {}).textContent || '',
    words: (document.getElementById('fmDocWords') || {}).textContent || '',
  }));
  // 「共 N 张表」取的是后端清单长度（含没画上纸的那些），而格子数由后端数——两处都不按纸面数。
  // 期望的格数从夹具自己算：被隐藏的那些**行**里的格不画上纸，因此不该被数进去
  // （按夹具的 cells 总数算会多数一条，而那条红点看着像「后端数错了」）。
  const cells = GRID_FIXTURE.reduce((n, s) => {
    const hidden = new Set((s.rows || []).filter((r) => r.hidden).map((r) => r.num));
    return n + (s.cells || []).filter((c) => !hidden.has(Number(/(\d+)$/.exec(c.ref)[1]))).length;
  }, 0);
  H.check(results, 'xlsx：状态栏说「共 3 张表」而不是「纸面上几张」，右下报后端数的格数',
    /第\s*1\s*张表\s*\/\s*共\s*3\s*张表/.test(status.page) && status.words === cells + ' 格',
    JSON.stringify(status) + ' 清单=' + GRID_FIXTURE.length + ' 格=' + cells);

  const bar = await page.evaluate(() => {
    const b = document.getElementById('fmFormatBar');
    return { missing: !b, hidden: !!b && b.hidden };
  });
  H.check(results, 'xlsx：Word 那一排编辑钮在表格上摘掉（这一格只画不改）',
    bar.hidden === true, JSON.stringify(bar));

  const w = await warnText(page);
  const hits = ['被隐藏', '斜线边框', '图案填充'].map((k) => w.text.indexOf(k) >= 0);
  H.check(results, 'xlsx：三件「画不出来 / 跳过」的事都在版式提示里点名（隐藏行、斜线边框、图案填充）',
    w.has && hits.every(Boolean), JSON.stringify({ has: w.has, hits }));
}

// ──── C 层：浏览器里的几何（xlsx） ────
async function geometryXlsx(page) {
  const g = await page.evaluate(() => {
    const sheet = document.querySelector('#fmFormatPaper .ws-sheet');
    const tbl = sheet.querySelector('table.ws-tbl');
    const cs = getComputedStyle(tbl);
    // ch 用**这张表自己的字体**量：CSS 的 ch 就是当前字体里 0 的前进宽度，
    // 拿页面别处的字体量出来的那个数是另一把尺子（列宽公式因此整体偏移）。
    const probe = document.createElement('span');
    probe.style.cssText = 'position:absolute;visibility:hidden;display:inline-block;height:0;width:1ch';
    probe.style.fontFamily = cs.fontFamily;
    probe.style.fontSize = cs.fontSize;
    probe.style.fontWeight = cs.fontWeight;
    probe.style.fontStyle = cs.fontStyle;
    document.body.appendChild(probe);
    const ch = probe.getBoundingClientRect().width;
    probe.remove();

    const rowH = (n) => {
      const tr = sheet.querySelector('tbody tr[data-row="' + n + '"]');
      return tr ? Math.round(tr.getBoundingClientRect().height * 100) / 100 : null;
    };
    const cell = (ref) => sheet.querySelector('td[data-ref="' + ref + '"]');
    const num = (el, prop) => (el ? parseFloat(getComputedStyle(el)[prop]) : null);
    const cellPx = (ref) => { const c = cell(ref); return c ? Math.round(c.getBoundingClientRect().width * 100) / 100 : null; };
    // 行号槽没有 <col> 的可量盒子（col 不参与布局），量它自己的表头格。
    const rh = sheet.querySelector('th.ws-row-head');
    // sticky 是加在 <th> 上的（Chrome 不认 <tr> 上的 sticky），量 tr 会永远读到 static：
    // 那是量错了元素，不是产品没钉住。列字母那一格的计算样式才是这一判据的对象。
    const colHead = sheet.querySelector('thead th.ws-col-head');
    const frozenA = cell('A2');
    return {
      ch: Math.round(ch * 1000) / 1000,
      gutter: rh ? Math.round(rh.getBoundingClientRect().width * 100) / 100 : null,
      cols: { A: cellPx('A2'), B: cellPx('B2'), C: cellPx('C2') },
      // 相邻两列的**差**：加数（Excel 那条 +5）在差里被消掉，所以这一对比只由字符数比例决定。
      diffBA: cellPx('B2') !== null && cellPx('A2') !== null ? cellPx('B2') - cellPx('A2') : null,
      rows: { one: rowH(1), two: rowH(2), four: rowH(4), threePresent: !!sheet.querySelector('tbody tr[data-row="3"]') },
      b2bg: (() => { const c = cell('B2'); return c ? getComputedStyle(c).backgroundColor : ''; })(),
      a1: (() => { const c = cell('A1'); return c ? { w: getComputedStyle(c).fontWeight, s: num(c, 'fontSize') } : null; })(),
      a4: (() => { const c = cell('A4'); return c ? Number(c.getAttribute('colspan') || 1) : null; })(),
      b4Present: !!cell('B4'),
      headSticky: colHead ? getComputedStyle(colHead).position : '',
      headTop: colHead ? Math.round(num(colHead, 'top') * 100) / 100 : null,
      aSticky: frozenA ? getComputedStyle(frozenA).position : '',
      aLeft: frozenA ? Math.round(num(frozenA, 'left') * 100) / 100 : null,
      sheetBg: getComputedStyle(sheet).backgroundColor,
      lineH: Math.round(num(sheet, 'lineHeight') * 100) / 100,
      fontS: Math.round(num(tbl, 'fontSize') * 100) / 100,
      empty: document.querySelectorAll('#fmFormatPaper .ws-sheet')[2]
        ? document.querySelectorAll('#fmFormatPaper .ws-sheet')[2].querySelectorAll('tbody tr').length : -1,
    };
  });

  const c0 = GRID_FIXTURE[0].cols;
  const wOf = (letter) => c0.find((c) => c.min === letter.charCodeAt(0) - 64).width;
  // 主判据：差的公式里只剩字符数——列宽必须由文件里写的那串数字说了算，而不是由内容撑。
  H.check(results, 'xlsx：两列实测宽之差＝(42−8)×当前字体的 0 宽（列宽由文件说了算，不是内容撑开）',
    g.ch > 0 && near(g.diffBA, (wOf('B') - wOf('A')) * g.ch, 1.2),
    JSON.stringify({ ch: g.ch, diffBA: g.diffBA, want: (wOf('B') - wOf('A')) * g.ch }));
  const absOk = ['A', 'B', 'C'].every((L) => near(g.cols[L], wOf(L) * g.ch + EXCEL_COL_PAD_PX, 1.2));
  H.check(results, 'xlsx：每一列的绝对宽＝Excel 那条 round(N×mdw + 5)（加数也钉住）',
    absOk, JSON.stringify({ cols: g.cols, ch: g.ch,
      want: { A: wOf('A') * g.ch + 5, B: wOf('B') * g.ch + 5, C: wOf('C') * g.ch + 5 } }));
  H.check(results, 'xlsx：行号槽宽＝4 个字符 + 那一条加数（冻结列的 left 与它同源）',
    near(g.gutter, ROW_HEAD_CHARS * g.ch + EXCEL_COL_PAD_PX, 1.2),
    JSON.stringify({ gutter: g.gutter, want: ROW_HEAD_CHARS * g.ch + EXCEL_COL_PAD_PX }));
  H.check(results, 'xlsx：文件写 30 磅的那一行量出来就是 40 像素（没被继承的行距撑高）',
    near(g.rows.one, PT(30), 0.6), JSON.stringify(g.rows));
  H.check(results, 'xlsx：没写行高的那行抄这份工作簿自己的缺省（15 磅＝20 像素），不猜也不缺',
    near(g.rows.two, PT(DEFAULT_ROW_PT), 0.6), JSON.stringify({ two: g.rows.two, want: PT(DEFAULT_ROW_PT) }));
  H.check(results, 'xlsx：纸面上没有第 3 行（文件里被隐藏的行按 Excel 的样子跳过）',
    g.rows.threePresent === false, JSON.stringify(g.rows));
  H.check(results, 'xlsx：文件里的底色落到格子上（rgb 31,78,121）',
    g.b2bg === 'rgb(31, 78, 121)', JSON.stringify({ b2bg: g.b2bg }));
  H.check(results, 'xlsx：加粗 14 磅那件衣服落地（700 与 18.67 像素）',
    g.a1 && (g.a1.w === '700' || g.a1.w === 'bold') && near(g.a1.s, PT(14), 0.3),
    JSON.stringify(g.a1));
  H.check(results, 'xlsx：合并区只出一枚格并带跨度（被接管的那格不占轨道）',
    g.a4 === 2 && g.b4Present === false, JSON.stringify({ a4: g.a4, b4Present: g.b4Present }));
  H.check(results, 'xlsx：冻结的列头与 A 列都是 sticky（列头钉在 top:0），且 A 列停在行号槽之外',
    g.headSticky === 'sticky' && g.headTop === 0 && g.aSticky === 'sticky' && near(g.aLeft, g.gutter, 0.6),
    JSON.stringify({ headSticky: g.headSticky, headTop: g.headTop, aSticky: g.aSticky, aLeft: g.aLeft, gutter: g.gutter }));
  H.check(results, 'xlsx：一张表是白底（画布是深灰桌面，白底只能来自这一层）',
    g.sheetBg === 'rgb(255, 255, 255)', JSON.stringify({ sheetBg: g.sheetBg }));
  H.check(results, 'xlsx：网格行距是一条真倍数且小于 1.3（大于它就吃掉文件写的行高）',
    g.lineH > 0 && g.lineH / g.fontS < 1.3, JSON.stringify({ lineH: g.lineH, fontS: g.fontS }));
  H.check(results, 'xlsx：空表照样画上纸（一张 0 行的表，而不是少一条名单）',
    g.empty === 0, '空表数据行=' + g.empty);
}

// ──── A/B/C 层：pptx ────
async function deckChecks(page) {
  const d = await page.evaluate(() => {
    const slides = Array.from(document.querySelectorAll('#fmFormatPaper .ws-slide'));
    const boxOf = (el) => {
      // 落点用 offsetLeft/Top 而不是 getBoundingClientRect：旋转那枚的外框会随角度胀开，
      // 量外框就把「文件写的落点」读成一个被旋转算大过的数（本机实测错过一次）。
      const p = el.offsetParent;
      return {
        l: el.offsetLeft, t: el.offsetTop, w: el.offsetWidth, h: el.offsetHeight,
        onCanvas: !p || p.classList.contains('ws-slide'),
      };
    };
    return {
      units: slides.map((s) => ({
        no: s.getAttribute('data-slide'),
        w: Math.round(s.getBoundingClientRect().width * 100) / 100,
        h: Math.round(s.getBoundingClientRect().height * 100) / 100,
        shapes: Array.from(s.querySelectorAll('.ws-sh')).map((sh) => Object.assign(
          { name: sh.getAttribute('data-name'), shape: sh.getAttribute('data-shape') }, boxOf(sh),
          { bg: getComputedStyle(sh).backgroundColor, radius: getComputedStyle(sh).borderTopLeftRadius,
            borderW: parseFloat(getComputedStyle(sh).borderTopWidth),
            // 描边宽度按**文件里那个磅值**判：计算样式那条会被浏览器量化到整像素
            // （2pt=2.667px 在 DPR 1 上报 2px），拿它当尺子就会把「单位换算错了」读成「渲染差了半个像素」。
            // 计算值仍然要量：它证明这条声明真的落到了元素上（>0），不是只活在 style 串里。
            borderInlinePt: parseFloat(sh.style.borderTopWidth) || 0,
            borderColor: getComputedStyle(sh).borderTopColor,
            pos: getComputedStyle(sh).position,
            // 字号与字重住在 <span> 上：一段可以由多串(run)拼成，各穿各的衣服，<p> 自己身上没这些数。
            // 量 <p> 会永远读到浏览器的 16 像素/400——那是量错了元素，不是预览没画（本机踩过一次）。
            run0: (() => { const r = sh.querySelector('p span'); return r ? {
              fs: parseFloat(getComputedStyle(r).fontSize), fw: getComputedStyle(r).fontWeight,
              text: (r.textContent || '').trim() } : null; })() })),
      })),
    };
  });

  const specShapes = (i) => (DECK_FIXTURE.slides[i].shapes || []).filter((sh) => !sh.noXfrm);
  const U = d.units;
  H.check(results, 'pptx：纸面一枚单元对应放映序里的一张，编号取文件的数（data-slide）',
    U.length === DECK_FIXTURE.slides.length && U.every((u, i) => u.no === String(i + 1)),
    JSON.stringify(U.map((u) => u.no)));
  H.check(results, 'pptx：画布尺寸＝文件里的 sldSz（960×540 磅＝1280×720 像素）',
    U.length === 2 && near(U[0].w, PT(DECK_FIXTURE.canvasPt[0]), 0.6)
    && near(U[0].h, PT(DECK_FIXTURE.canvasPt[1]), 0.6),
    JSON.stringify({ w: U[0] && U[0].w, h: U[0] && U[0].h, want: [PT(960), PT(540)] }));

  const want = specShapes(0);
  const got = U[0] ? U[0].shapes : [];
  const offOk = want.every((sh, i) => got[i] && got[i].onCanvas
    && near(got[i].l, PT(sh.x), 0.6) && near(got[i].t, PT(sh.y), 0.6)
    && near(got[i].w, PT(sh.w), 0.6) && near(got[i].h, PT(sh.h), 0.6));
  H.check(results, 'pptx：每一枚形状按文件写的 EMU 落在 absolute 的位置上（旋转那枚按落点量，不按旋转后的外框）',
    got.length === want.length && offOk,
    JSON.stringify({ want: want.map((s) => [s.x, s.y, s.w, s.h]), got: got.map((s) => [s.l, s.t, s.w, s.h]) }));
  H.check(results, 'pptx：这一张只画 3 枚——没写版面框的那一枚不出现（宁可不画，也不替它猜一个位置）',
    got.length === 3, '画上纸=' + got.length + ' 文件里=' + (DECK_FIXTURE.slides[0].shapes || []).length);

  const title = got[0];
  const titleSpec = specShapes(0)[0];
  H.check(results, 'pptx：底色、描边宽度与颜色、字号字重与那一串字都落到那一枚上',
    title && title.bg === 'rgb(255, 204, 0)'
    && title.borderInlinePt === titleSpec.lineW && title.borderW > 0
    && title.borderColor === 'rgb(31, 78, 121)' && title.pos === 'absolute'
    && title.run0 && near(title.run0.fs, PT(titleSpec.sz), 0.4)
    && (title.run0.fw === '700' || title.run0.fw === 'bold')
    && title.run0.text === titleSpec.text,
    JSON.stringify(title));
  const circle = got[1];
  H.check(results, 'pptx：预设几何 ellipse 画成圆（border-radius 50%），rect 保持方角',
    circle && circle.radius === '50%' && title && (title.radius === '0px' || !title.radius),
    JSON.stringify({ circle: circle && circle.radius, rect: title && title.radius }));
  const second = U[1] ? U[1].shapes : [];
  const s0 = specShapes(1)[0];
  H.check(results, 'pptx：第二张里那一枚的位置也对（放映时跳过 ≠ 画上纸的位置不同）',
    second.length === 1 && near(second[0].l, PT(s0.x), 0.6) && near(second[0].t, PT(s0.y), 0.6),
    JSON.stringify(second));

  const nav = await navItems(page);
  H.check(results, 'pptx：张名单两行，第二行带着「放映时跳过」这句文件里的事实',
    nav.length === 2 && nav[1].text.indexOf('放映时跳过') >= 0 && nav[0].text.indexOf('这一枚的位置') >= 0,
    JSON.stringify(nav));
  const status = await page.evaluate(() => ({
    page: (document.getElementById('fmDocPage') || {}).textContent || '',
    words: (document.getElementById('fmDocWords') || {}).textContent || '',
  }));
  const drawn = specShapes(0).length + specShapes(1).length;
  H.check(results, 'pptx：状态栏报「共 2 张」，右下报后端数的形状数（装饰不计）',
    /第\s*1\s*张\s*\/\s*共\s*2\s*张/.test(status.page) && status.words === drawn + ' 个形状',
    JSON.stringify(status) + ' 画上纸=' + drawn);

  const w = await warnText(page);
  H.check(results, 'pptx：两条「画不出来」都点名（没有版面框的那枚、这条链上读不到的背景色）',
    w.has && w.text.indexOf('版面框') >= 0 && w.text.indexOf('背景色') >= 0,
    JSON.stringify({ has: w.has, text: w.text.slice(0, 160) }));
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);
    // 非 2xx 的响应逐条记下（带 URL）。最后那条 console.error 判据要用它点名：
    // 浏览器控制台里那句「Failed to load resource: … 400」不带路径，光看它分不清
    // 是**正文那一路对旧二进制 .xls 的回绝**（文件的事实，页面上有对应的一句话）还是版式真的塌了。
    const badReplies = [];
    page.on('response', (r) => { if (r.status() >= 400) badReplies.push(r.status() + ' ' + r.url()); });
    // 视口压矮一格：默认那张（1400×900）比这两份夹具的纸面还高，纸面就没有可滚的距离，
    // 「点一条名单跳过去」那条判据会自己成立——配套的退化守卫（maxScroll>0）会红在这里，
    // 红点说的是「这一格没量到东西」，而不是假装通过。
    await page.setViewportSize({ width: 1400, height: 480 });

    // ══ 1) .xlsx ══
    const xlsxTab = await openLayout(page, XLSX, '.ws-sheet', GRID_FIXTURE.length);
    H.check(results, 'xlsx：「版式」页签显形（这一格不再只认 docx 一种读者）', xlsxTab === true);
    await readoutXlsx(page);
    await geometryXlsx(page);
    const jump = await clickNavAndCheck(page, 1, '.ws-sheet');
    H.check(results, 'xlsx：点名单第 2 条把那张表带到几何允许的位置（配对按 data-sheet，不按次序数）',
      jump.exists && Math.abs(jump.delta - jump.want) <= 2 && jump.before !== jump.delta,
      JSON.stringify(jump));
    // 退化守卫：纸面滚不动时上面那条「点到哪算哪」会自动成立，红点得留给判据本身。
    H.check(results, 'xlsx：上面那条量得出东西（推到最大缩放后纸面确有可滚距离）',
      jump.maxScroll > 0, JSON.stringify({ maxScroll: jump.maxScroll }));
    // 读数一起带出来：高亮这一条的红有两种长得一样的原因——「配对配错了」（名单与纸面不是同一枚）
    // 与「夹位之后无越线」（目标进了视野但到不了上沿）。少了下面这几个数就分不开。
    const active = await page.evaluate(() => {
      const on = document.querySelectorAll('#fmOutlineBody .fm-outline-item.on');
      const paper = document.getElementById('fmFormatPaper');
      const pr = paper.getBoundingClientRect();
      return {
        active: on.length ? on[0].textContent.trim() : '',
        // 状态栏那句「第 N 张」与高亮必须同数（08g 那条注释就是这么承诺的），带上它才知道是两处一起这样、
        // 还是只有一处掉队。
        status: (document.getElementById('fmDocPage') || {}).textContent || '',
        atBottom: Math.round((paper.scrollTop - (paper.scrollHeight - paper.clientHeight)) * 10) / 10,
        tops: Array.from(paper.querySelectorAll('.ws-sheet')).map((s) => ({
          n: s.getAttribute('data-sheet'),
          // 相对滚动口的上沿：负数＝头已滚出视野（越线），大于可视高度＝整张都在下面
          top: Math.round((s.getBoundingClientRect().top - pr.top) * 10) / 10,
          bottom: Math.round((s.getBoundingClientRect().bottom - pr.top) * 10) / 10,
        })),
      };
    });
    H.check(results, 'xlsx：跳过去之后名单里亮着的就是那一条（不是上一份文件留下的）',
      active.active.indexOf(GRID_FIXTURE[1].name) >= 0
      && active.status.indexOf('第 2 ') === 0,
      JSON.stringify({ clicked: GRID_FIXTURE[1].name, jump: jump, active: active }));

    // 再压一枚到纸口**中间**：上面那一格是边缘（纸面夹在纸尾、目标到不了上沿），这一格才是常态。
    // 两条都要：只留夹尾那一格，「第一个上沿还在纸口之下的算当前」（读数会滞后一整枚）也照样绿；
    // 反过来只留这一格，夹尾时把上一枚（已经整枚滚出视野的那枚）当读数的那条老判据也抓不住。
    const mid = await page.evaluate(() => {
      const paper = document.getElementById('fmFormatPaper');
      const s0 = paper.querySelector('.ws-sheet');
      const pr = paper.getBoundingClientRect();
      const doc = (e) => e.getBoundingClientRect().top - pr.top + paper.scrollTop;
      paper.scrollTop = Math.round(doc(s0) + 60);
      const r = s0.getBoundingClientRect();
      return {
        // 退化守卫：纸口必须真的压在这一枚里（上沿在它之上、下沿在它之下），否则下面量的是别的东西。
        inFirst: r.top < pr.top + 1 && r.bottom > pr.top + 1,
        tops: [r.top - pr.top, r.bottom - pr.top].map((v) => Math.round(v * 10) / 10),
      };
    });
    await page.waitForTimeout(150);
    const midRead = await page.evaluate(() => {
      const on = document.querySelector('#fmOutlineBody .fm-outline-item.on');
      return {
        active: on ? on.textContent.trim() : '',
        status: (document.getElementById('fmDocPage') || {}).textContent || '',
      };
    });
    H.check(results, 'xlsx：纸口压在第一张表中间时，两处读数都报第一张（不是已经滚出视野的那一枚）',
      mid.inFirst && midRead.active.indexOf(GRID_FIXTURE[0].name) >= 0
      && midRead.status.indexOf('第 1 ') >= 0,
      JSON.stringify({ mid: mid, read: midRead }));
    await closeFile(page);

    // ══ 2) .pptx ══
    const pptxTab = await openLayout(page, PPTX, '.ws-slide', DECK_FIXTURE.slides.length);
    H.check(results, 'pptx：「版式」页签显形', pptxTab === true);
    await deckChecks(page);
    const jump2 = await clickNavAndCheck(page, 1, '.ws-slide');
    H.check(results, 'pptx：点名单第 2 条滚到第 2 张（配对按 data-slide 的文件编号）',
      jump2.exists && Math.abs(jump2.delta - jump2.want) <= 2 && jump2.before !== jump2.delta,
      JSON.stringify(jump2));
    H.check(results, 'pptx：上面那条量得出东西（纸面确有可滚距离）',
      jump2.maxScroll > 0, JSON.stringify({ maxScroll: jump2.maxScroll }));
    const bar = await page.evaluate(() => {
      const b = document.getElementById('fmFormatBar');
      return { hidden: !!b && b.hidden };
    });
    H.check(results, 'pptx：Word 那一排编辑钮在幻灯片上同样摘掉', bar.hidden === true, JSON.stringify(bar));

    // 换文件之后上一份的名单不能留着（留着的症状是点一条跳到另一份文件的位置）。
    const stale = await page.evaluate(() => Array.from(
      document.querySelectorAll('#fmOutlineBody .fm-outline-item')).map((d) => d.textContent.trim()));
    H.check(results, 'pptx：名单是这一份的（换文件时整族重来，没留 docx/xlsx 的条目）',
      stale.length === DECK_FIXTURE.slides.length && stale.every((t) => t.indexOf('第 ') === 0 || /^\d+\./.test(t)),
      JSON.stringify(stale));
    await closeFile(page);

    // ══ 3) .xls（旧二进制：sheetproc 自造的那一路 BIFF8 读者，喂的是同一把尺子）══
    // 这一族在 Go 侧已有整本判据（biff_*_test.go 与 render_xls_test.go），这一格要的是**真产品路径**：
    // 文件面板认得它 → doc-layout 那一张表里 xls→xlsx 的别名走得通（08e）→ 同一份渲染器把网格画上纸
    // → 档 B 那两句「画的是文件里那个数本身」在提示条里点名。
    // 少这一趟的症状是「后端读得动、前端那一格还挂着不支持」，两侧各自都不报错。
    const xlsTab = await openLayout(page, XLS_FIXTURE.file, '.ws-sheet', 1);
    H.check(results, 'xls：「版式」页签显形（旧二进制这一形也有读者，不再只会报不支持）', xlsTab === true);
    // 正文那一页照旧说「不支持」，而且要说得出为什么——这一形的读者只到版式为止（两路读者不吃同一台机器）。
    // 这一条与上面那条成对：只钉「版式显形」的话，「正文悄悄空着」与「正文明说读不出」在报告里长得一样。
    const xlsBody = await page.evaluate(() => {
      const err = document.querySelector('#fmBodyPreview .fm-pdf-err');
      return { said: err ? (err.textContent || '').trim() : '', hasErrNode: !!err };
    });
    H.check(results, 'xls：正文那一页明说读不出（这一形只有版式读者，两路本来不是同一台机器）',
      xlsBody.hasErrNode && xlsBody.said.indexOf('不支持') >= 0, JSON.stringify(xlsBody.said.slice(0, 160)));
    const xls = await page.evaluate(() => {
      const s = document.querySelector('#fmFormatPaper .ws-sheet');
      const tr = s ? s.querySelector('tbody tr') : null;
      return {
        name: s ? s.getAttribute('data-sheet') : '',
        rows: s ? s.querySelectorAll('tbody tr').length : 0,
        cols: s ? s.querySelectorAll('colgroup col.ws-col').length : 0,
        texts: tr ? Array.from(tr.querySelectorAll('td')).map((td) => td.textContent.trim()) : [],
        nav: Array.from(document.querySelectorAll('#fmOutlineBody .fm-outline-item'))
          .map((d) => d.textContent.trim()),
        status: (document.getElementById('fmDocPage') || {}).textContent || '',
        words: (document.getElementById('fmDocWords') || {}).textContent || '',
      };
    });
    H.check(results, 'xls：纸面一枚单元，名字与行列数＝文件里那张表（数字表 / 1 行 4 列）',
      xls.name === XLS_FIXTURE.sheet && xls.rows === 1 && xls.cols === 4,
      JSON.stringify({ name: xls.name, rows: xls.rows, cols: xls.cols }));
    // 四格都画成文件里那个数本身——这一条就是档 B 的口径。别改回「像 Excel 那样折一串」：
    // 折字那一步在这条路上还不存在，页面上写一串折出来的日期等于替文件编内容。
    const wantTexts = [0, 0, 0, 0].map(() => XLS_FIXTURE.value).join('|');
    H.check(results, 'xls：四格都画成文件里存的那个数（不折千分位、不折日期串）',
      xls.texts.join('|') === wantTexts, JSON.stringify(xls.texts));
    H.check(results, 'xls：名单一条＝那张表，状态栏「共 1 张表」与右下报的是后端数的 4 格',
      xls.nav.length === 1 && xls.nav[0].indexOf(XLS_FIXTURE.sheet) >= 0
      && /第\s*1\s*张表\s*\/\s*共\s*1\s*张表/.test(xls.status) && xls.words === '4 格',
      JSON.stringify({ nav: xls.nav, status: xls.status, words: xls.words }));
    const xw = await warnText(page);
    H.check(results, 'xls：档 B 那两句都点名（几格是数式、几格是日期格式，各按格数说）',
      xw.has && xw.text.indexOf(XLS_FIXTURE.rawNumber + ' 格写着数字格式') >= 0
      && xw.text.indexOf(XLS_FIXTURE.rawDate + ' 格写着日期或时间格式') >= 0
      && xw.text.indexOf('那个数本身') >= 0 && xw.text.indexOf('序列号') >= 0,
      JSON.stringify({ has: xw.has, text: xw.text.slice(0, 200) }));
    const xbar = await page.evaluate(() => {
      const b = document.getElementById('fmFormatBar');
      return { hidden: !!b && b.hidden };
    });
    H.check(results, 'xls：Word 那一排编辑钮同样摘掉（这一形只画不改）', xbar.hidden === true, JSON.stringify(xbar));
    await closeFile(page);

    // console.error 这一格只许那一条有名有姓的：正文那一路对 .xls 回 400（文件的事实，
    // 页面上那句「不支持」就是它的出口）。不写「凡 400 都放行」——多一条别的红照样要抓得住，
    // 所以把非 2xx 的 URL 与状态一起核：只这一条、只这个路由、只这一份文件。
    const onlyRefusal = badReplies.length === 1 && badReplies[0].indexOf('400 ') === 0
      && badReplies[0].indexOf('/files/doc?path=') >= 0
      && badReplies[0].indexOf(XLS_FIXTURE.file) >= 0;
    H.check(results, 'console.error 只许那一条（正文对 .xls 的 400 回绝），非 2xx 也只有它',
      h.errors.length === 1 && onlyRefusal, JSON.stringify({ errors: h.errors.slice(0, 3), badReplies }));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));
  } catch (e) {
    H.check(results, '脚本执行未抛异常', false, String(e && e.stack ? e.stack : e));
  } finally {
    await H.finish(results, browser);
  }
})();
