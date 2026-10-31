// 文档预览的「落地页」（roe-office 那张白底启动页）的真产品路径验收。
//
// 路径与用户点的一模一样：文件落进 worker 工作目录 → dock 文件面板双击 → openFile →
// openDocMarkdown 在发出任何 files/doc 之前先画白底页 → 点「打开文件...」（或「最近文件」）才取正文。
//
// 断言分四层，缺一层就有一类症状抓不住：
//   A 入口顺序：白底页显形时，这份文件的 files/doc **一次都没发**——它是入口，不是「先抓一遍再盖住」；
//     点卡片之后才发，且白底页与宿主类一起退场。
//   B 外观：标题/卡片/标签/空态的字号、色值、圆角、高度**在浏览器里量**，期望值照样板
//     （app.slint:5842）抄；Go 侧没有布局，CSS 单测只认字符串，量不出「卡片被压成 48px」。
//   C 最近文件：进过一次之后写进 localStorage（键带 worker id），再打开同一份时出现在白底页上，
//     点它**直接进正文**（不再盖一层白底页）——这是 openFile 的 enter 那一参唯一被踩到的路。
//   D 反面：.xls 与 .doc 不在这张页上。.xls 的正文那一格只有 files/doc 的「不支持」，
//     送上去就是把人送进那句错误；.doc 只有正文读者、没有版式读者，走原来那条 Markdown 预览。
//
// 为什么这一套不并进 run_doc_layout_three.sh：那边整条链的判据是「版式页签里的纸面」，
// 这一格对同一批文件只关心「打开之后第一眼落在哪」。混在一起时「落地页没出现」与
// 「网格画错了」会挤在同一份报告里，读不出哪一层塌了。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_doc_landing.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8375';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

// 夹具名与 run_doc_landing.sh 里那一段同名；xlsx/pptx 只借「有读者」这件事，不断言它们的内容。
const DOCX = 'landing_doc.docx';
const XLSX = 'landing_grid.xlsx';
const PPTX = 'landing_deck.pptx';
const XLS = 'layout_legacy.xls';
const DOC = 'legacy.doc';

const near = (a, b, tol) => typeof a === 'number' && Math.abs(a - b) <= tol;

/** 文件面板默认折叠：先展开，再确认 worker 真的选上（与 doc_layout_three 同一套判据）。 */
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
  await H.filePanelReady(page);
}

/** 双击文件名打开。 */
async function openFileRow(page, name) {
  await ensureFilePanel(page);
  await H.ctxFilePanel(page, 'reload'); // 刷新住在右键菜单里（2026-10-24 起）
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

/** 等白底页长出来（并且**整张弹窗**的动画结束，下面量尺寸不会被祖先的 transform 缩放）。
 *  只等 preview 子树不够：本机实测弹窗开合是挂在 #fileModal 上的 scale，动画中途量出的
 *  卡片高 62.78、标题距顶 23.54 全是 64/24 乘了 0.981——两条红看起来像样式算错，其实是时序。 */
async function waitLanding(page) {
  await page.waitForFunction(() => {
    const p = document.getElementById('fmBodyPreview');
    return !!p && p.classList.contains('fm-ro-start-body') && !!p.querySelector('.fm-ro-start');
  }, { timeout: 15000 });
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    const p = document.getElementById('fmBodyPreview');
    return (!m || m.getAnimations({ subtree: true }).length === 0)
      && (!p || p.getAnimations({ subtree: true }).length === 0);
  }, { timeout: 8000 });
  // 打开文件那一下的鼠标还停在上一次双击的位置，可能正好压在卡片上（量到底色会是悬停色
  // #f0f0f4 而不是 #f7f7fa）。先把指针挪开，图案那几条判据才量的是常态。
  await page.mouse.move(2, 2);
  await page.waitForTimeout(50);
}

/** 白底页的所有可量事实一次取回（少一次 evaluate 就少一次被别的动画插队的机会）。 */
const landingInfo = (page) => page.evaluate(() => {
  const preview = document.getElementById('fmBodyPreview');
  const root = preview && preview.querySelector('.fm-ro-start');
  const q = (s) => preview && preview.querySelector(s);
  const cs = (n) => (n ? getComputedStyle(n) : null);
  const rect = (n) => (n ? n.getBoundingClientRect() : null);
  const title = q('.fm-ro-title'), card = q('.fm-ro-open');
  const head = q('.fm-ro-recent-head'), empty = q('.fm-ro-recent-empty');
  const pcs = cs(preview), pr = rect(preview), rr = rect(root), cr = rect(card);
  const px = (v) => parseFloat(v) || 0;
  // 内容盒：clientWidth/Height 已扣掉滚动条与边框，这里再扣内距——root 的 width:100% 量的是内容盒。
  const contentW = preview ? preview.clientWidth - px(pcs.paddingLeft) - px(pcs.paddingRight) : 0;
  const contentH = preview ? preview.clientHeight - px(pcs.paddingTop) - px(pcs.paddingBottom) : 0;
  return {
    hasBodyClass: !!preview && preview.classList.contains('fm-ro-start-body'),
    hasRoot: !!root,
    title: title && title.textContent,
    titleStyle: cs(title) && {
      fontSize: cs(title).fontSize, fontWeight: cs(title).fontWeight, color: cs(title).color,
    },
    cardStyle: cs(card) && {
      height: cr.height,
      background: cs(card).backgroundColor,
      borderW: cs(card).borderTopWidth,
      borderColor: cs(card).borderTopColor,
      borderStyle: cs(card).borderTopStyle,
      radius: cs(card).borderRadius,
      paddingLeft: cs(card).paddingLeft,
      gap: cs(card).gap,
      label: (card.textContent || '').trim(),
    },
    headStyle: cs(head) && {
      fontSize: cs(head).fontSize, fontWeight: cs(head).fontWeight, color: cs(head).color,
    },
    headText: head && head.textContent,
    emptyText: empty && empty.textContent,
    // 样板把空态放在「剩余高度」的中间（app.slint 的 vertical-stretch: 1 + alignment: center）。
    emptyStyle: cs(empty) && {
      display: cs(empty).display, flexGrow: cs(empty).flexGrow,
      alignItems: cs(empty).alignItems, justifyContent: cs(empty).justifyContent,
    },
    recent: Array.from(preview ? preview.querySelectorAll('.fm-ro-recent-row') : [])
      .map((r) => ({ path: r.getAttribute('data-path'), text: (r.textContent || '').trim() })),
    host: cs(preview) && {
      background: cs(preview).backgroundColor,
      alignItems: cs(preview).alignItems,
      justifyContent: cs(preview).justifyContent,
    },
    geo: !!root && !!preview && {
      fillsWidth: Math.abs(rr.width - contentW) <= 1,
      fillsHeight: rr.height >= contentH - 1,
      titleTop: rect(title).top - rr.top,
      cardLeft: cr.left - rr.left,
      cardWidth: cr.width,
      rootWidth: rr.width,
      contentW,
      contentH,
      rootH: rr.height,
    },
    mdPreview: !!preview && !!preview.querySelector('.md-preview'),
  };
});

/** 点「打开文件...」（或最近文件那一行），等正文出现；返回白底页有没有跟着退场。 */
async function enterDoc(page, clickSel, wantSel) {
  await page.click(clickSel);
  await page.waitForFunction((sel) => {
    const p = document.getElementById('fmBodyPreview');
    return !!p && !!p.querySelector(sel);
  }, wantSel, { timeout: 25000 });
  // 给「退场」一拍：fmRoLandingLoad 是同步摘类、清格，但正文回来是异步的；
  // 同一条链上漏摘宿主类时，正文会顶着白底出来——这里的第二次读就是抓它的。
  await page.waitForTimeout(200);
  return page.evaluate(() => {
    const p = document.getElementById('fmBodyPreview');
    return {
      landingGone: !p.querySelector('.fm-ro-start'),
      bodyClassGone: !p.classList.contains('fm-ro-start-body'),
      md: !!p.querySelector('.md-preview'),
    };
  });
}

(async () => {
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);
    // 每一份文件的 files/doc 请求计数：A 层的判据是「白底页显眼时它必须是 0」。
    const docReqs = [];
    const badReplies = [];
    page.on('request', (r) => {
      const u = decodeURIComponent(r.url());
      if (u.indexOf('/files/doc?path=') >= 0) docReqs.push(u);
    });
    page.on('response', (r) => {
      if (r.status() >= 400) badReplies.push(r.status() + ' ' + decodeURIComponent(r.url()));
    });
    const reqsFor = (name) => docReqs.filter((u) => u.indexOf(name) >= 0).length;

    // ───────────── 1) docx：白底页先到，且这一下不发 files/doc
    await openFileRow(page, DOCX);
    await waitLanding(page);
    let info = await landingInfo(page);
    H.check(results, 'docx：点开后先落在白底页上（.fm-ro-start + 宿主类都在）',
      info.hasRoot && info.hasBodyClass, JSON.stringify({ hasRoot: info.hasRoot, hasBodyClass: info.hasBodyClass }));
    H.check(results, 'docx：白底页显形时一次 files/doc 都没发（入口不是「先抓一遍再盖住」）',
      reqsFor(DOCX) === 0, 'requests=' + JSON.stringify(docReqs));
    H.check(results, 'docx：白底页上还没有正文（.md-preview 不存在）', info.mdPreview === false, JSON.stringify(info.mdPreview));
    H.check(results, 'docx：标题是 roe-office，24px/700/#333333',
      info.title === 'roe-office' && info.titleStyle.fontSize === '24px'
      && info.titleStyle.fontWeight === '700' && info.titleStyle.color === 'rgb(51, 51, 51)',
      JSON.stringify({ title: info.title, style: info.titleStyle }));
    H.check(results, 'docx：「打开文件...」卡片 64px 高、#f7f7fa 底、1px #e5e7eb 描边、6px 圆角、内距 14px、图标间距 12px',
      info.cardStyle.label.indexOf('打开文件...') >= 0
      && near(info.cardStyle.height, 64, 0.5)
      && info.cardStyle.background === 'rgb(247, 247, 250)'
      && info.cardStyle.borderW === '1px' && info.cardStyle.borderStyle === 'solid'
      && info.cardStyle.borderColor === 'rgb(229, 231, 235)'
      && info.cardStyle.radius === '6px'
      && info.cardStyle.paddingLeft === '14px'
      && info.cardStyle.gap === '12px',
      JSON.stringify(info.cardStyle));
    H.check(results, 'docx：「最近文件」是 13px/600/#6b7280，空态写「暂无最近文件」并落在剩余空间的中间（板样的 vertical-stretch）',
      info.headText === '最近文件' && info.headStyle.fontSize === '13px'
      && info.headStyle.fontWeight === '600' && info.headStyle.color === 'rgb(107, 114, 128)'
      && info.emptyText === '暂无最近文件'
      && info.emptyStyle.display === 'flex' && info.emptyStyle.flexGrow === '1'
      && info.emptyStyle.alignItems === 'center' && info.emptyStyle.justifyContent === 'center',
      JSON.stringify({ head: info.headText, style: info.headStyle, empty: info.emptyText, emptyStyle: info.emptyStyle }));
    H.check(results, 'docx：宿主那格是白底、内容从左上角铺满（stretch / flex-start，不居中）',
      info.host.background === 'rgb(255, 255, 255)'
      && info.host.alignItems === 'stretch' && info.host.justifyContent === 'flex-start',
      JSON.stringify(info.host));
    H.check(results, 'docx：内容列铺满整格（宽=内容盒宽、高≥内容盒高），标题距顶 24px、卡片距左 32px',
      info.geo.fillsWidth && info.geo.fillsHeight
      && near(info.geo.titleTop, 24, 1) && near(info.geo.cardLeft, 32, 1),
      JSON.stringify(info.geo));

    // 悬停：样板是 #f0f0f4（只悬停时改底色，不改尺寸）。
    await page.hover('.fm-ro-open');
    const hoverBg = await page.evaluate(() => getComputedStyle(document.querySelector('.fm-ro-open')).backgroundColor);
    H.check(results, 'docx：卡片悬停底色是 #f0f0f4', hoverBg === 'rgb(240, 240, 244)', hoverBg);

    // ───────────── 2) 点卡片才进正文，且宿主类跟着摘
    let entered = await enterDoc(page, '.fm-ro-open', '.md-preview');
    H.check(results, 'docx：点卡片后正文出现，白底页与宿主类一起退场',
      entered.landingGone && entered.bodyClassGone && entered.md, JSON.stringify(entered));
    H.check(results, 'docx：正文是在点卡片之后才请求的（files/doc 恰好一条）',
      reqsFor(DOCX) === 1, 'requests=' + JSON.stringify(docReqs));

    // 最近文件写在本机、按 worker 分开。
    const recents = await page.evaluate(() => {
      const keys = Object.keys(localStorage).filter((k) => k.indexOf('mowen.rooffice.recent.') === 0);
      return keys.map((k) => ({ k, v: localStorage.getItem(k) }));
    });
    let recOk = recents.length === 1 && recents[0].k === 'mowen.rooffice.recent.' + WID;
    let recList = [];
    try { recList = JSON.parse(recents[0].v); } catch (e) { recOk = false; }
    H.check(results, 'docx：最近文件写进 localStorage（键带 worker id、只一条、就是这一份）',
      recOk && Array.isArray(recList) && recList.length === 1 && recList[0] === DOCX,
      JSON.stringify(recents));
    await closeFile(page);

    // ───────────── 3) 再打开同一份：点「最近文件」直接进正文，不再盖一层白底页
    await openFileRow(page, DOCX);
    await waitLanding(page);
    info = await landingInfo(page);
    H.check(results, 'docx 再开：白底页的「最近文件」里有这一份（文件名 + data-path 都对）',
      info.recent.length === 1 && info.recent[0].path === DOCX
      && info.recent[0].text.indexOf(DOCX) >= 0,
      JSON.stringify(info.recent));
    entered = await enterDoc(page, '.fm-ro-recent-row', '.md-preview');
    H.check(results, 'docx 再开：点最近文件直接进正文（不再出现白底页、宿主类也摘掉）',
      entered.landingGone && entered.bodyClassGone && entered.md, JSON.stringify(entered));
    H.check(results, 'docx 再开：又发了一次 files/doc（总共两条：点卡片与点最近文件各一）',
      reqsFor(DOCX) === 2, 'requests=' + JSON.stringify(docReqs));
    await closeFile(page);

    // ───────────── 4) xlsx / pptx 同形（门借 08e 那张渲染器表）
    for (const name of [XLSX, PPTX]) {
      await openFileRow(page, name);
      await waitLanding(page);
      info = await landingInfo(page);
      H.check(results, name + '：同样先落白底页，且这一下不发 files/doc',
        info.hasRoot && info.hasBodyClass && info.mdPreview === false && reqsFor(name) === 0,
        JSON.stringify({ hasRoot: info.hasRoot, md: info.mdPreview, reqs: reqsFor(name) }));
      entered = await enterDoc(page, '.fm-ro-open', '.md-preview');
      H.check(results, name + '：点卡片后进正文，白底页退场',
        entered.landingGone && entered.bodyClassGone && entered.md, JSON.stringify(entered));
      await closeFile(page);
    }

    // ───────────── 5) 反面：.xls 不在这张页上（正文那一格只有「不支持」）
    await openFileRow(page, XLS);
    await page.waitForFunction(() => {
      const p = document.getElementById('fmBodyPreview');
      const e = p && p.querySelector('.fm-pdf-err');
      return !!e && (e.textContent || '').indexOf('不支持') >= 0;
    }, { timeout: 15000 });
    info = await landingInfo(page);
    H.check(results, '.xls：不经过白底页，直接是 files/doc 的「不支持」（点卡片只会把人送进这句错）',
      info.hasRoot === false && info.hasBodyClass === false, JSON.stringify({ hasRoot: info.hasRoot, body: info.hasBodyClass }));
    await closeFile(page);

    // ───────────── 6) 反面：.doc 走原来那条 Markdown 预览（只有正文读者、没有版式读者）
    await openFileRow(page, DOC);
    await page.waitForFunction(() => {
      const p = document.getElementById('fmBodyPreview');
      return !!p && !!p.querySelector('.md-preview');
    }, { timeout: 25000 });
    info = await landingInfo(page);
    H.check(results, '.doc：不经过白底页，直接是 Markdown 正文（旧版只有正文读者）',
      info.hasRoot === false && info.hasBodyClass === false && info.mdPreview === true,
      JSON.stringify({ hasRoot: info.hasRoot, body: info.hasBodyClass, md: info.mdPreview }));
    await closeFile(page);

    // ───────────── 收尾：非 2xx 只许 .xls 那一条（docx/xlsx/pptx/doc 都不许回错）
    const onlyRefusal = badReplies.length === 1 && badReplies[0].indexOf('400 ') === 0
      && badReplies[0].indexOf('/files/doc?path=') >= 0 && badReplies[0].indexOf(XLS) >= 0;
    H.check(results, '非 2xx 只有 .xls 那一条（docx/xlsx/pptx/doc 一条都没有）',
      onlyRefusal, JSON.stringify(badReplies));
    H.check(results, 'console.error 只许那一条（正文对 .xls 的 400 回绝）',
      h.errors.length === 1 && h.errors[0].indexOf('400') >= 0,
      JSON.stringify(h.errors.slice(0, 3)));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));
  } catch (e) {
    H.check(results, '脚本执行未抛异常', false, String(e && e.stack ? e.stack : e));
  } finally {
    await H.finish(results, browser);
  }
})();
