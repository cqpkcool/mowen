// 版式那格的 PDF 读者（2026-10-15 整批改形）走**真产品路径**验：
// 文件落进 worker 工作目录 → 前端双击 .pdf → openDocument 直接把弹窗开到「版式」那一格 →
// GET /files/pdf 拿原样字节 → 浏览器侧 PDF.js 出占位、像素与文字层 → 在真 Chromium 里量。
//
// 为什么这一套必须存在（旧形状量出来的三条，全部是「点一下才坏」的）：
//   · 纸上永远只有一枚 canvas（renderPage 里 innerHTML='' 之后 appendChild 一次）——
//     能滚的距离就是当前那一页的下半截（本机 253px），滚轮、拖拽、PageDown 无处可去；
//   · 一枚文字层都没建，全选拿到 0 个字，页内查找永远是「无匹配」；
//   · 「版式」页签对 .pdf 是藏着的（display:none），用户连这一格都进不去。
//   这三条在 Go 侧单测里一条都看不见（没有布局、没有 PDF.js），在静态围栏里也只钉得住接线。
//
// 断言分五层，缺一层就有一类症状抓不住：
//   A 分派与形状：页签显形、每页一枚盒子、宽高比例＝文件 MediaBox 的比例（横竖混排才量得出）
//   B 连续滚动：可滚距离＝各页高度之和（不是「当前那一页的下半截」），滚轮与读数都跟得上
//   C 懒画与回收：远处那几页此刻没有像素缓冲，滚近才出，滚远交还（121 页那次实测的账）
//   D 文字层：可选中可复制、字数＝spec 现算的那一个数、查找命中数＝spec 里出现次数
//   E 控件：名单一行一页可跳转、键盘四族、缩放一档会**重出位图**（不是把旧位图拉糊）
//
// 期望值全部从 e2e/lib/make_pdf.js 那份 spec 现算（页数、比例、字数、命中数），
// 脚本里不复述文件尺寸，也不拿产品输出的数回填——复述/回填就是第二把尺子。
// 唯一的例外是缩放档位 125%：那是界面自己的刻度表（FM_ZOOM_STEPS），不是文件里的数。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_pdf_scroll.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));
const {
  PDF_FIXTURE, expectedWordCount, expectedHits, hitPagesOf, firstLineOf, E2E_FILE_NAME: PDF,
} = require(path.resolve(__dirname, 'lib/make_pdf.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8621';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

const NPAGES = PDF_FIXTURE.pages.length;
// 缩放档位表（界面刻度，与文件无关）：1 的下一档是 1.25，见 08g 的 FM_ZOOM_STEPS。
const ZOOM_NEXT = 1.25;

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

/** 双击文件名打开。PDF 这一路 openDocument 会自己把弹窗切到「版式」，所以这里不等页签、只等格子里长出页。 */
async function openPdf(page) {
  await ensureFilePanel(page);
  await H.ctxFilePanel(page, 'reload');  // 刷新现在住在右键菜单里
  await page.waitForFunction(
    (n) => Array.from(document.querySelectorAll('#fileList li.file-item .fname span'))
      .some((s) => (s.textContent || '').trim() === n),
    PDF, { timeout: 10000 });
  await page.locator('#fileList li.file-item', { hasText: PDF }).first().dblclick();
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    return !!m && m.classList.contains('active');
  }, { timeout: 10000 });
  // 等的是**这一份该有几页**，不是「有没有节点」：页数为 0 时这一句超时，
  // 后面每一条就不会红在「读不到元素」上——那种报告看不出分派塌了还是渲染塌了。
  await page.waitForFunction(
    (n) => document.querySelectorAll('#fmFormatPaper .wp-pdf-page').length === n,
    NPAGES, { timeout: 30000 });
  // 再等整篇文字层建完（口径 ③ 的那一步是 fillDocPdf 链的最后一跳，它的信号就是字数读数落定）。
  await page.waitForFunction(() => /^\d+ 字$/.test((document.getElementById('fmDocWords') || {}).textContent || ''),
    { timeout: 30000 });
}

async function closeFile(page) {
  await page.click('#fmClose');
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    return !!m && !m.classList.contains('active');
  }, { timeout: 8000 });
}

/** 每一页盒子的屏幕尺寸与它的画布状态。width/height 取 rect（含祖先的 zoom，刻度与 docTop 一致）。 */
const pageBoxes = (page) => page.evaluate(() => {
  const paper = document.getElementById('fmFormatPaper');
  const pr = paper.getBoundingClientRect();
  return Array.from(document.querySelectorAll('#fmFormatPaper .wp-pdf-page')).map((b, i) => {
    const r = b.getBoundingClientRect();
    const cv = b.querySelector('canvas.wp-pdf-canvas');
    return {
      idx: i,
      no: b.getAttribute('data-page'),
      w: Math.round(r.width * 10) / 10,
      h: Math.round(r.height * 10) / 10,
      docTop: Math.round((r.top - pr.top + paper.scrollTop) * 10) / 10,
      scale: (window.getComputedStyle(b).getPropertyValue('--scale-factor') || '').trim(),
      // 像素缓冲的尺寸。注意它**不能**当「画没画过」的判据：一枚从没动过的 canvas 缺省是 300×150，
      // 只有被回收（fmPdfReleasePage 归零）之后才是 0。所以「出没出过像素」看下面那个 ink。
      cw: cv ? cv.width : -1,
      ink: cv && cv.width > 0 ? (() => {
        const d = cv.getContext('2d').getImageData(0, 0, cv.width, cv.height).data;
        for (let k = 3; k < d.length; k += 4) if (d[k] > 0) return true;
        return false;
      })() : false,
    };
  });
});

/** 等某一页真的出了像素（或真的被回收成 0）。
 *  等的是**墨**不是节点：懒画那一族的两条判据（进视野才画、离视野三屏才回收）都只能由像素证明。 */
async function waitInk(page, no, want) {
  await page.waitForFunction((a) => {
    const b = document.querySelectorAll('#fmFormatPaper .wp-pdf-page')[a.no - 1];
    if (!b) return false;
    const cv = b.querySelector('canvas.wp-pdf-canvas');
    if (!cv || cv.width === 0) return a.want === false && cv && cv.width === 0;
    const d = cv.getContext('2d').getImageData(0, 0, cv.width, cv.height).data;
    let ink = false;
    for (let k = 3; k < d.length; k += 4) if (d[k] > 0) { ink = true; break; }
    return ink === a.want;
  }, { no, want }, { timeout: 20000 });
}

/** 滚动纸面并读回状态栏与名单高亮。 */
async function scrollTo(page, top) {
  await page.evaluate((t) => { document.getElementById('fmFormatPaper').scrollTop = t; }, top);
  await page.waitForTimeout(200); // scroll 事件是同步派发的，但名单高亮与读数各有一跳
  return page.evaluate(() => ({
    scrollTop: document.getElementById('fmFormatPaper').scrollTop,
    status: (document.getElementById('fmDocPage') || {}).textContent || '',
    active: (() => {
      const on = document.querySelector('#fmOutlineBody .fm-outline-item.on');
      return on ? on.textContent.trim() : '';
    })(),
  }));
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);
    await openPdf(page);

    // ══ A 分派与形状 ══
    const shell = await page.evaluate(() => {
      const lay = document.getElementById('fmBodyLayout');
      const tab = document.getElementById('fmTabLayout');
      const bar = document.getElementById('fmFormatBar');
      return {
        layoutActive: !!lay && lay.classList.contains('active'),
        tabShown: !!tab && getComputedStyle(tab).display !== 'none',
        roots: document.querySelectorAll('#fmFormatPaper .wp-pdf-doc').length,
        tips: document.querySelectorAll('#fmFormatPaper .fm-pdf-loading').length,
        aria: bar ? bar.getAttribute('aria-label') : '',
        findBox: !!document.getElementById('fmFindBox'),
        // Word 那排编辑钮（写侧）在 PDF 上必须缺席：这里数的是「按得动但什么都不做」的假旋钮。
        editBtns: Array.from(document.querySelectorAll('#fmFormatBar [data-fmt-key]'))
          .map((b) => b.getAttribute('data-fmt-key')),
      };
    });
    H.check(results, 'pdf：openDocument 直接把弹窗开到「版式」那一格（页签显形且是活动页）',
      shell.layoutActive && shell.tabShown, JSON.stringify(shell));
    H.check(results, 'pdf：纸面只有一棵 .wp-pdf-doc（重开时旧的整块交还，没叠第二份）',
      shell.roots === 1, JSON.stringify({ roots: shell.roots }));
    H.check(results, 'pdf：等待话术已经退场（纸上有页就不该还写着「正在读」）',
      shell.tips === 0, JSON.stringify({ tips: shell.tips }));
    // Word 那一排编辑钮（写侧）在 PDF 上必须缺席。这一条比的是「条上除查找那一对外没有别的键」：
    // 查找那两个钮与 Word 那排用的是同一枚 data-fmt-key，写侧任何一枚回来都会让集合变大。
    H.check(results, 'pdf：工具栏说的是「PDF 阅读」，只带查找那一组、不带 Word 的写侧按钮',
      shell.aria === 'PDF 阅读工具栏' && shell.findBox === true
      && shell.editBtns.slice().sort().join(',') === 'find-next,find-prev',
      JSON.stringify(shell));

    const boxes = await pageBoxes(page);
    H.check(results, `pdf：纸面 ${NPAGES} 枚页盒，data-page 就是文件的页号（不是纸面次序）`,
      boxes.length === NPAGES && boxes.every((b, i) => String(i + 1) === b.no),
      JSON.stringify(boxes.map((b) => b.no)));
    // 横竖混排这一处是刻意的：全同尺寸的夹具量不出 fit 取的是**最宽那一页**。
    const wantRatio = PDF_FIXTURE.pages[1].w / PDF_FIXTURE.pages[0].w;
    const gotRatio = boxes[1].w / boxes[0].w;
    H.check(results, 'pdf：两页的屏幕宽度比＝文件 MediaBox 的宽比（横版那张不会被当成竖版排）',
      near(gotRatio, wantRatio, 0.01), JSON.stringify({ want: wantRatio, got: gotRatio }));
    const aspectBad = boxes.filter((b, i) => {
      const spec = PDF_FIXTURE.pages[i];
      return Math.abs(b.h / b.w - spec.h / spec.w) > 0.01;
    });
    H.check(results, 'pdf：每一页的高宽比都守住文件里那一页的形状',
      aspectBad.length === 0,
      JSON.stringify(aspectBad.map((b) => ({ no: b.no, got: b.h / b.w, spec: PDF_FIXTURE.pages[b.idx] }))));
    // --scale-factor 必须等于递给 renderTextLayer 的 viewport.scale：不等时 PDF.js 当场 console.error，
    // 屏幕上的症状是「选中的位置与看到的字差一截」（这里先钉它是纸上那个量，末尾再钉控制台干净）。
    H.check(results, 'pdf：每页的 --scale-factor 与盒子/文件的比例同源（文字层与位图同一把尺）',
      boxes.every((b) => near(parseFloat(b.scale), b.w / PDF_FIXTURE.pages[b.idx].w, 0.02)),
      JSON.stringify(boxes.map((b) => b.scale)));

    // ══ B 连续滚动：可滚距离＝各页之和，不是「当前那一页的下半截」 ══
    const scroll0 = await page.evaluate(() => {
      const p = document.getElementById('fmFormatPaper');
      return { sh: p.scrollHeight, ch: p.clientHeight, sw: p.scrollWidth, cw: p.clientWidth };
    });
    const sumH = boxes.reduce((n, b) => n + b.h, 0);
    const dist = scroll0.sh - scroll0.ch;
    H.check(results, 'pdf：可滚距离 ≈ 各页高度之和 − 纸口高（旧形状只有当前那一页的下半截 253px）',
      dist > 2 * boxes[0].h && near(dist, sumH - scroll0.ch, sumH * 0.12 + 120),
      JSON.stringify({ dist, sumH, ch: scroll0.ch }));
    H.check(results, 'pdf：100% 档上纸面不该有横向滚动条（fit 减掉了纸面内距与滚动条宽）',
      scroll0.sw <= scroll0.cw + 1, JSON.stringify(scroll0));

    const beforeWheel = scroll0.ch;
    await page.mouse.move(700, 500);
    await page.evaluate(() => { document.getElementById('fmFormatPaper').scrollTop = 0; });
    await page.mouse.wheel(0, 400);
    await page.waitForTimeout(250);
    const afterWheel = await page.evaluate(() => document.getElementById('fmFormatPaper').scrollTop);
    H.check(results, `pdf：滚轮真的滚得动（0 → ${afterWheel}px；旧形状恒为 0，纸口高 ${beforeWheel}）`,
      afterWheel > 100, JSON.stringify({ afterWheel }));

    // 读数：滚到第 4 页那一页里（顶部 +5px 处），状态栏与名单高亮都必须报第 4 页。
    const p4 = boxes[3];
    const r4 = await scrollTo(page, Math.round(p4.docTop + 5));
    H.check(results, 'pdf：状态栏「第 N 页」随滚动走（滚进第 4 页就报第 4 页，共 ' + NPAGES + ' 页）',
      r4.status.indexOf('第 4 页') >= 0 && r4.status.indexOf('共 ' + NPAGES + ' 页') >= 0,
      JSON.stringify(r4));
    H.check(results, 'pdf：名单亮的就是纸口压着的那一行（与状态栏同一枚，不是两处各算一遍）',
      r4.active.indexOf('第 4 页') >= 0, JSON.stringify(r4));

    // ══ C 懒画与回收 ══
    // 口径 ② 的另一半：远处那几页此刻**没有像素缓冲**。一次全画 121 页是 2.2 秒 + 数百 MB，
    // 所以「画哪几页」由纸面位置决定。这里判的是第一屏停在顶上时最后那页还没出像素。
    await scrollTo(page, 0);
    // 等第一页真的出墨再量：出像素是排队的，早一步量会读到「谁也还没画」。
    // 超时不抛出去：这一格要把「当时每一页的缓冲尺寸」一起报回来，否则下一次红还是只知道「没等到」。
    let inkWait = 'ok';
    try { await waitInk(page, 1, true); } catch (e) { inkWait = String(e && e.message).slice(0, 40); }
    const boxesTop = await pageBoxes(page);
    const first = boxesTop.filter((b) => b.ink).map((b) => Number(b.no));
    const lastInk = boxesTop[boxesTop.length - 1].ink;
    H.check(results, 'pdf：停在纸头时第一页已出像素、最后一页还没有（懒画，不是一次铺满）',
      inkWait === 'ok' && first.indexOf(1) >= 0 && first.length < boxesTop.length && lastInk === false,
      JSON.stringify({ inkWait, inkPages: first, cw: boxesTop.map((b) => b.cw), last: boxesTop.length }));
    // 滚到底：最后一页出像素，第一页的缓冲交还（离视野 ≥3 屏）。
    await page.evaluate(() => {
      const p = document.getElementById('fmFormatPaper');
      p.scrollTop = p.scrollHeight;
    });
    await waitInk(page, NPAGES, true);
    await page.waitForTimeout(300);
    const boxesBottom = await pageBoxes(page);
    H.check(results, 'pdf：滚到底时最后一页画上纸，第一页的位图缓冲已交还（回收那条真的在跑）',
      boxesBottom[boxesBottom.length - 1].ink === true && boxesBottom[0].cw === 0,
      JSON.stringify({ firstCw: boxesBottom[0].cw, lastCw: boxesBottom[boxesBottom.length - 1].cw }));

    // ══ D 文字层：选中复制 / 字数 / 查找 ══
    // 滚回顶部再选第一页：文字层是整篇一次建的（口径 ③），选哪一页都不依赖它进没进视野。
    await scrollTo(page, 0);
    const layer = await page.evaluate((n) => {
      const b = document.querySelectorAll('#fmFormatPaper .wp-pdf-page')[n];
      const spans = Array.from(b.querySelectorAll('.textLayer span'));
      const sel = window.getSelection();
      sel.removeAllRanges();
      const r = document.createRange();
      r.selectNodeContents(b.querySelector('.textLayer'));
      sel.addRange(r);
      const text = sel.toString();
      sel.removeAllRanges();
      return { spans: spans.length, picked: text };
    }, 0);
    const wantLine = firstLineOf(PDF_FIXTURE, 0);
    H.check(results, `pdf：第一页的文字层有 span（${layer.spans} 枚），选中能拿到文件里那句话`,
      layer.spans > 0 && layer.picked.indexOf(wantLine) >= 0,
      JSON.stringify({ spans: layer.spans, picked: layer.picked.slice(0, 60), want: wantLine }));
    const words = await page.evaluate(() => (document.getElementById('fmDocWords') || {}).textContent || '');
    const wantWords = expectedWordCount(PDF_FIXTURE);
    H.check(results, `pdf：字数读数＝spec 现算的 ${wantWords} 字（整篇文字层建完才算得出，少一页就对不上）`,
      words === wantWords + ' 字', JSON.stringify({ words, wantWords }));

    // 查找：命中数来自 spec 里这串词出现的次数（不是页面上黄块的个数——那正是被验的那件事）。
    const needle = 'REVENUE';
    const wantHits = expectedHits(PDF_FIXTURE, needle);
    // 每一处命中落在第几页（文档顺序）：跳转那两格的期望值从这里取，不从页面上读回来。
    const revPages = hitPagesOf(PDF_FIXTURE, needle);
    await page.fill('#fmFindBox', needle);
    await page.waitForTimeout(300);
    const find1 = await page.evaluate(() => ({
      marks: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit').length,
      count: (document.getElementById('fmFindCount') || {}).textContent || '',
      // 第一条命中必须被单独标出来（只有一串黄块时看不出「找到的是哪一个」）。
      on: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit.on').length,
    }));
    H.check(results, `pdf：查找「${needle}」命中 ${wantHits} 处＝spec 里出现的次数，且当前那条被单独点亮`,
      find1.marks === wantHits && find1.count === '1/' + wantHits && find1.on === 1,
      JSON.stringify({ find1, wantHits }));

    await page.locator('#fmFindBox').press('Enter');
    await page.waitForTimeout(300);
    const find2 = await page.evaluate(() => {
      const on = document.querySelector('#fmFormatPaper mark.fm-find-hit.on');
      const paper = document.getElementById('fmFormatPaper');
      const pr = paper.getBoundingClientRect();
      const r = on ? on.getBoundingClientRect() : null;
      return {
        count: (document.getElementById('fmFindCount') || {}).textContent || '',
        scrollTop: paper.scrollTop,
        // 跳到的那一处必须在纸口里（否则「第 2/3」只是把数字换了个数，页面没动）。
        visible: !!r && r.top < pr.bottom - 2 && r.bottom > pr.top + 2,
        // 号由命中框自己所属的那枚页盒说出：状态栏的「第 N 页」按视觉位置算，
        // block:'center' 跳完之后它合理地可能仍停在上一页，拿它当期望值会把正确行为判成缺陷。
        page: on && on.closest('.wp-pdf-page') ? on.closest('.wp-pdf-page').getAttribute('data-page') : '',
      };
    });
    H.check(results, `pdf：回车跳第 2 处，那一处真的被带进纸口，且它就在 spec 说的那一页（第 ${revPages[1]} 页）`,
      find2.count === '2/' + wantHits && find2.visible === true
      && find2.scrollTop > 0 && find2.page === String(revPages[1]),
      JSON.stringify({ find2, want: revPages[1] }));

    await page.locator('#fmFindBox').press('Shift+Enter');
    await page.waitForTimeout(200);
    const find3 = await page.evaluate(() => (document.getElementById('fmFindCount') || {}).textContent || '');
    H.check(results, 'pdf：Shift+回车回到第 1 处（环绕着走，与 Word 的查找导航同一条）',
      find3 === '1/' + wantHits, JSON.stringify({ find3 }));

    await page.locator('#fmFindBox').press('Escape');
    await page.waitForTimeout(200);
    const closed = await page.evaluate(() => ({
      modal: document.getElementById('fileModal').classList.contains('active'),
      marks: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit').length,
      value: (document.getElementById('fmFindBox') || {}).value,
    }));
    H.check(results, 'pdf：框子里按 Esc 只清空描痕，不把弹窗一起带走（stopPropagation 那条）',
      closed.modal === true && closed.marks === 0 && closed.value === '',
      JSON.stringify(closed));

    // 只属于第 6 页的那串词：跳过去之后命中的那一枚盒子必须就在 spec 说的那一页。
    const zebraPages = hitPagesOf(PDF_FIXTURE, 'ZEBRA');
    await page.fill('#fmFindBox', 'ZEBRA');
    await page.waitForTimeout(400);
    const find6 = await page.evaluate(() => {
      const on = document.querySelector('#fmFormatPaper mark.fm-find-hit.on');
      const pg = on ? on.closest('.wp-pdf-page') : null;
      return {
        marks: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit').length,
        page: pg ? pg.getAttribute('data-page') : '',
        status: (document.getElementById('fmDocPage') || {}).textContent || '',
      };
    });
    H.check(results, `pdf：另一串词命中数另算（ZEBRA 在 spec 里 ${zebraPages.length} 处），跳到的那一枚盒子就是第 ${zebraPages[0]} 页`,
      find6.marks === zebraPages.length && find6.page === String(zebraPages[0]),
      JSON.stringify({ find6, want: zebraPages }));
    await page.fill('#fmFindBox', '');
    await page.waitForTimeout(150);

    // 跨节点那一条（口径 ④）：夹具第 3 页那行被切成两条 run，'GLYPH' 正好骑在边界上。
    // 期望值仍旧只从 spec 取（命中几处、落在第几页），碎片枚数由文件的切法决定——写死成一也是抄产品。
    const pcText = 'GLYPH';
    const wantPc = expectedHits(PDF_FIXTURE, pcText);
    const pcPages = hitPagesOf(PDF_FIXTURE, pcText);
    await page.fill('#fmFindBox', pcText);
    await page.waitForTimeout(400);
    const findPc = await page.evaluate(() => {
      const marks = Array.from(document.querySelectorAll('#fmFormatPaper mark.fm-find-hit'));
      const pg = marks[0] ? marks[0].closest('.wp-pdf-page') : null;
      return {
        n: marks.length,
        joined: marks.map((m) => m.textContent).join(''),
        allOn: marks.length > 0 && marks.every((m) => m.classList.contains('on')),
        count: (document.getElementById('fmFindCount') || {}).textContent || '',
        page: pg ? pg.getAttribute('data-page') : '',
        // 夹具那道边界在不在：没有任何一枚 span 整个装着这串词，才说明这一处真的横跨了节点。
        wholeSpan: Array.from(document.querySelectorAll('#fmFormatPaper .textLayer span'))
          .some((s) => (s.textContent || '').includes('GLYPH')),
      };
    });
    H.check(results, 'pdf：夹具那一串词确实骑在两条 run 的边界上（没有一枚 span 整个装着它）——跨节点那条口径有真形状可走',
      findPc.wholeSpan === false, JSON.stringify(findPc));
    H.check(results, `pdf：跨 span 的一串词仍算 ${wantPc} 处命中（不是 ${pcText.length} 处），${findPc.n} 枚碎片拼回整词、整组一起亮、跳到 spec 说的第 ${pcPages[0]} 页`,
      findPc.n >= 2 && findPc.joined === pcText && findPc.allOn === true
      && findPc.count === '1/' + wantPc && findPc.page === String(pcPages[0]),
      JSON.stringify({ findPc, wantHits: wantPc, wantPage: pcPages[0] }));
    await page.fill('#fmFindBox', '');
    await page.waitForTimeout(150);

    // 同一根门槛的反面：上一行的尾巴接下一行的开头，纸面上连不到一起，不许当成命中。
    // （这条不是凑数——把 FM_FIND_LINE_TOL 从 0.6 抄高到 6 就命中了，见台账 M8。）
    const xlineNeedle = 'YETSPL';
    await page.fill('#fmFindBox', xlineNeedle);
    await page.waitForTimeout(400);
    const findXl = await page.evaluate(() => ({
      marks: document.querySelectorAll('#fmFormatPaper mark.fm-find-hit').length,
      count: (document.getElementById('fmFindCount') || {}).textContent || '',
    }));
    H.check(results, `pdf：跨行的那串（「…NOT YET」+「SPLIT…」）不命中，报「无匹配」（匹配的单位是一行，不是整页）`,
      findXl.marks === 0 && findXl.count === '无匹配', JSON.stringify({ findXl, needle: xlineNeedle }));
    await page.fill('#fmFindBox', '');
    await page.waitForTimeout(150);

    // ══ E 控件：名单跳转 / 键盘 / 缩放 ══
    await scrollTo(page, 0);
    const thumbs = await page.evaluate(() => {
      const items = Array.from(document.querySelectorAll('#fmOutlineBody .fm-outline-item'));
      return {
        n: items.length,
        labels: items.map((d) => d.textContent.trim()),
        canvases: items.map((d) => {
          const c = d.querySelector('.fm-outline-thumb canvas');
          return c ? { w: c.width, cssW: Math.round(c.getBoundingClientRect().width) } : null;
        }),
      };
    });
    H.check(results, `pdf：名单一行一页（${NPAGES} 行），每行带一枚缩略图节点`,
      thumbs.n === NPAGES && thumbs.canvases.every((c) => c && c.w > 0 && c.cssW > 0)
      && thumbs.labels[0] === '第 1 页' && thumbs.labels[NPAGES - 1] === '第 ' + NPAGES + ' 页',
      JSON.stringify({ n: thumbs.n, first: thumbs.labels[0], last: thumbs.labels[NPAGES - 1] }));
    // 视野里的那几行必须已经画上（观察器与纸面共用一台泵）；判据只看真的进了名单视野的行。
    const inkRows = await page.evaluate(() => {
      const body = document.getElementById('fmOutlineBody');
      const br = body.getBoundingClientRect();
      return Array.from(document.querySelectorAll('#fmOutlineBody .fm-outline-item')).map((d) => {
        const c = d.querySelector('.fm-outline-thumb canvas');
        const r = d.getBoundingClientRect();
        const inView = r.bottom > br.top && r.top < br.bottom;
        let ink = false;
        if (c && c.width > 0) {
          const dd = c.getContext('2d').getImageData(0, 0, c.width, c.height).data;
          for (let k = 3; k < dd.length; k += 4) if (dd[k] > 0) { ink = true; break; }
        }
        return { inView, ink };
      });
    });
    H.check(results, 'pdf：缩略图按「这一行进没进名单视野」出像素（口径 ④：一次铺满 2344ms 被实测否掉）',
      inkRows.filter((r) => r.inView).every((r) => r.ink === true),
      JSON.stringify(inkRows));

    await page.evaluate(() => { document.getElementById('fmFormatPaper').scrollTop = 0; });
    await page.locator('#fmOutlineBody .fm-outline-item').nth(2).click();
    await page.waitForTimeout(350);
    const jumped = await page.evaluate(() => {
      const paper = document.getElementById('fmFormatPaper');
      const pr = paper.getBoundingClientRect();
      const b3 = document.querySelectorAll('#fmFormatPaper .wp-pdf-page')[2].getBoundingClientRect();
      return {
        delta: Math.round((b3.top - pr.top) * 10) / 10,
        status: (document.getElementById('fmDocPage') || {}).textContent || '',
        scrollTop: paper.scrollTop,
      };
    });
    H.check(results, 'pdf：点名单第 3 行滚到第 3 页（配对用盒子本身，不是另一个出处找的节点）',
      jumped.scrollTop > 0 && jumped.status.indexOf('第 3 页') >= 0 && jumped.delta > -60,
      JSON.stringify(jumped));

    // 键盘四族：焦点必须在纸面上（不带 tabindex 时 PageDown 会被派给外层滚动容器）。
    await page.evaluate(() => { document.getElementById('fmFormatPaper').scrollTop = 0; });
    await page.focus('#fmFormatPaper');
    const kb = await page.evaluate(() => {
      const p = document.getElementById('fmFormatPaper');
      return { ch: p.clientHeight, max: p.scrollHeight - p.clientHeight, focus: document.activeElement === p };
    });
    await page.keyboard.press('PageDown');
    await page.waitForTimeout(200);
    const pd = await page.evaluate(() => document.getElementById('fmFormatPaper').scrollTop);
    H.check(results, `pdf：纸面能聚焦，PageDown 走一屏（${kb.ch}px − 24；旧形状按了不动）`,
      kb.focus && pd >= kb.ch - 24 - 6 && pd <= kb.ch - 24 + 6,
      JSON.stringify({ kb, pd }));
    await page.keyboard.press('ArrowDown');
    await page.waitForTimeout(150);
    const ad = await page.evaluate(() => document.getElementById('fmFormatPaper').scrollTop);
    H.check(results, 'pdf：上下键按行走（+40px）', near(ad, pd + 40, 2), JSON.stringify({ pd, ad }));
    await page.keyboard.press('End');
    await page.waitForTimeout(200);
    const end = await page.evaluate(() => document.getElementById('fmFormatPaper').scrollTop);
    await page.keyboard.press('Home');
    await page.waitForTimeout(200);
    const home = await page.evaluate(() => document.getElementById('fmFormatPaper').scrollTop);
    H.check(results, 'pdf：End 到纸尾、Home 回纸头', near(end, kb.max, 2) && home === 0,
      JSON.stringify({ end, max: kb.max, home }));

    // 缩放一档：DOM 随 zoom 放大，位图必须**重出缓冲**（只动 zoom 的话放大的是一张糊图）。
    const zoomBefore = await pageBoxes(page);
    // 分母只用「放大前后都出墨」的那一页：一枚从没画过的 canvas 缺省是 300×150，
    // 拿它当分母会量出一个凭空的比例（而比例那条判据正好会因此放过「根本没重出」）。
    const zi = zoomBefore.findIndex((b) => b.ink);
    H.check(results, 'pdf：放大之前纸口里已有一页出墨（比例的分母得有真出处）',
      zi >= 0, JSON.stringify({ inkPages: zoomBefore.filter((b) => b.ink).map((b) => b.no) }));
    const beforeCw = zoomBefore[zi >= 0 ? zi : 0].cw;
    await page.click('#fmZoomIn');
    // 等的不是「有宽度」而是「宽度真的变大了」：旧缓冲在重出之前一直留着，
    // 只等 cv.width>0 的话会在旧位图那一格就放行，量到 ratio=1 的假通过。
    // 超时不抛出去（抛了就把后面三条断言一起带走，台账分不清「判据红」与「没跑到」）：
    // 它落进下面那条判据里，红在判据上。
    let zoomWait = 'ok';
    try {
      await page.waitForFunction((a) => {
        const b = document.querySelectorAll('#fmFormatPaper .wp-pdf-page')[a.i];
        const cv = b && b.querySelector('canvas.wp-pdf-canvas');
        return !!cv && cv.width > a.cw;
      }, { i: zi >= 0 ? zi : 0, cw: beforeCw }, { timeout: 20000 });
    } catch (e) { zoomWait = String(e && e.message).slice(0, 40); }
    await page.waitForTimeout(200);
    const zoomAfter = await pageBoxes(page);
    const label = await page.evaluate(() => (document.getElementById('fmZoomVal') || {}).textContent || '');
    const k = zi >= 0 ? zi : 0;
    const ratioW = zoomAfter[k].w / zoomBefore[k].w;
    const ratioCv = zoomAfter[k].cw / zoomBefore[k].cw;
    H.check(results, `pdf：放大一档后读数写 ${Math.round(ZOOM_NEXT * 100)}%，纸与位图同步变大（${zoomBefore[k].cw} → ${zoomAfter[k].cw}）`,
      zoomWait === 'ok' && label === Math.round(ZOOM_NEXT * 100) + '%'
      && near(ratioW, ZOOM_NEXT, 0.02) && near(ratioCv, ZOOM_NEXT, 0.06)
      && zoomAfter[k].ink === true,
      JSON.stringify({ zoomWait, label, ratioW, ratioCv, k: k + 1 }));
    await page.click('#fmZoomVal'); // 点读数回 100%
    await page.waitForTimeout(300);

    // 换一份文件（关掉再重开）：上一份的文档对象与 worker 必须已经交还，纸面不叠第二份。
    await closeFile(page);
    await openPdf(page);
    const again = await page.evaluate(() => ({
      roots: document.querySelectorAll('#fmFormatPaper .wp-pdf-doc').length,
      pages: document.querySelectorAll('#fmFormatPaper .wp-pdf-page').length,
      nav: document.querySelectorAll('#fmOutlineBody .fm-outline-item').length,
    }));
    H.check(results, 'pdf：关掉重开还是同一份形状（旧一次读取的家当整块交还，没留下第二份纸）',
      again.roots === 1 && again.pages === NPAGES && again.nav === NPAGES,
      JSON.stringify(again));

    H.check(results, 'console.error = 0（PDF.js 只在 --scale-factor 与 viewport.scale 不一致时叫这一声）',
      h.errors.length === 0, JSON.stringify(h.errors.slice(0, 3)));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));
  } catch (e) {
    H.check(results, '脚本执行未抛异常', false, String(e && e.stack ? e.stack : e));
  } finally {
    await H.finish(results, browser);
  }
})();
