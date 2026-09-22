// 断言：节点编辑弹窗的底部操作条（含「保存」）永远完整可见。
//
// 为什么值得单独一套（Go 侧已有一道静态围栏 TestStaticAlTabsClosesItsOwnContainer）：
// 这条缺陷的成因是 alTabsHTML 少关一个 </div>。HTML 不会报错，浏览器只是把紧跟其后的
// .modal-foot 解析成 .modal-body 的子孙 —— foot 从此不参与 .modal-box 的三行 flex，
// 而是排在整列内容尾部被 overflow:hidden 裁掉。表现：**内容越高的 Tab 越容易中招**
// （压缩节点的 10 个参数框、e2e 的工具清单、规则多的分支），3 个字段的模型配置则一切正常，
// 所以「只看一个节点」的验证会假通过。
//
// 因此本套件刻意做**全量扫描**：画布上每种节点 × 每个可见 Tab × 两档视口，逐格量几何。
// 退出码：0=全通过 · 1=断言失败
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 两档视口：1400×900 是常用档，1280×720 是「矮屏更容易撞出来」的那一档
// （.modal-box 高度是 min(84vh,820px)，720 档下只有 604px，留给内容的空间更少）。
const VIEWPORTS = [
  { width: 1400, height: 900 },
  { width: 1280, height: 720 }
];

// 一次量齐：弹窗结构 + 保存按钮与弹窗盒子的几何关系。
// 只读 DOM，不改状态，因此可以在任意 Tab 上重复调用。
function measure() {
  const box = document.querySelector('.rf-node-modal .modal-box');
  if (!box) return { missing: 'modal-box' };
  const foot = box.querySelector('.modal-foot') || document.querySelector('.rf-node-modal .modal-foot');
  const tabs = document.querySelector('.rf-node-modal .al-tabs');
  const save = document.querySelector('.rf-node-modal [data-al-save]');
  const head = document.querySelector('.rf-node-modal .modal-head');
  const body = document.querySelector('.rf-node-modal .modal-body');
  const panel = document.querySelector('.rf-node-modal .al-tab-panels');
  const active = document.querySelector('.rf-node-modal .al-tab-content.active');
  const rect = el => {
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { top: Math.round(r.top), bottom: Math.round(r.bottom), left: Math.round(r.left), right: Math.round(r.right), w: Math.round(r.width), h: Math.round(r.height) };
  };
  const rBox = rect(box);
  return {
    // box.children 的顺序就是 HTML 里三行的顺序：这是本次断言的核心结构证据。
    boxChildren: Array.prototype.map.call(box.children, c => c.className).join(','),
    footParent: foot ? foot.parentElement.className : '',
    bodyChildren: body ? Array.prototype.map.call(body.children, c => c.className).join(',') : '',
    tabsChildren: tabs ? Array.prototype.map.call(tabs.children, c => c.className).join(',') : '',
    tabsParent: tabs ? tabs.parentElement.className : '',
    box: rBox,
    head: rect(head),
    body: rect(body),
    foot: rect(foot),
    save: rect(save),
    panel: rect(panel),
    // 当前 Tab 的内容高度 vs 滚动容器可视高度：内容确实被撑高过，才证明这一格不是空跑。
    panelScroll: panel ? { sh: panel.scrollHeight, ch: panel.clientHeight } : null,
    activeTab: active ? active.getAttribute('data-tab-panel') : '',
    innerH: window.innerHeight,
    innerW: window.innerWidth
  };
}

async function visibleTabs(page) {
  return page.evaluate(() => Array.prototype.slice.call(document.querySelectorAll('.rf-node-modal .al-tab'))
    .filter(el => !el.classList.contains('hidden'))
    .map(el => el.getAttribute('data-tab')));
}

async function canvasNodes(page) {
  return page.evaluate(async u => {
    const d = (await (await fetch(u)).json()).data || {};
    return (d.nodes || []).map(n => ({ id: n.id, type: n.type }));
  }, BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop');
}

// 真点击打开某节点的编辑弹窗：先选中刻面，再点侧栏「编辑」（与用户路径一致）。
async function openNodeModal(page, nid) {
  const sel = '.rf-cv-side [data-cv="edit-node"][data-nid="' + nid + '"]';
  await page.click('.rf-cnode[data-nid="' + nid + '"]');
  await page.waitForTimeout(250);
  if (!(await page.$(sel))) return false;
  await page.click(sel);
  await page.waitForSelector('.rf-node-modal .al-tab', { timeout: 10000 });
  await page.waitForTimeout(150);
  return true;
}

async function closeNodeModal(page) {
  const x = await page.$('.rf-node-modal .modal-head [data-al-close]');
  if (x) await x.click().catch(() => {});
  await page.waitForTimeout(150);
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });

    // 每种节点类型只测一个代表刻面（同类型的 Tab 结构相同），但**每类必测**。
    const all = await canvasNodes(page);
    const seen = {};
    const targets = [];
    for (const n of all) {
      if (!seen[n.type]) { seen[n.type] = 1; targets.push(n); }
    }
    console.log('  画布节点类型：' + Object.keys(seen).sort().join(','));
    check('画布上至少有一种节点可测（否则整轮扫描会假通过）', targets.length >= 3, 'types=' + Object.keys(seen).length);

    const cells = [];      // 每一格 = {vp,type,tab,m}
    const bad = { children: [], footParent: [], bodyChildren: [], tabsChildren: [], outside: [], tiny: [], noSpace: [] };

    for (const vp of VIEWPORTS) {
      await page.setViewportSize({ width: vp.width, height: vp.height });
      await page.waitForTimeout(250);
      const vpTag = vp.width + '×' + vp.height;
      for (const t of targets) {
        let opened = false;
        try { opened = await openNodeModal(page, t.id); } catch (e) { opened = false; }
        if (!opened) { check(vpTag + ' ' + t.type + '：能打开编辑弹窗', false, '侧栏未出现编辑按钮'); continue; }
        const tabs = await visibleTabs(page);
        check(vpTag + ' ' + t.type + '：有可见 Tab', tabs.length > 0, '可见 Tab=' + tabs.join('/'));
        for (const tab of tabs) {
          await page.click('.rf-node-modal .al-tab[data-tab="' + tab + '"]');
          await page.waitForTimeout(180);
          const m = await page.evaluate(measure);
          if (m.missing) { check(vpTag + ' ' + t.type + '/' + tab + '：弹窗结构可读', false, m.missing); continue; }
          cells.push({ vp: vpTag, type: t.type, tab, m });
          const label = vpTag + ' ' + t.type + '/' + tab;
          if (m.boxChildren !== 'modal-head,modal-body,modal-foot') bad.children.push(label + '[' + m.boxChildren + ']');
          if (String(m.footParent).indexOf('modal-box') < 0) bad.footParent.push(label + '[' + m.footParent + ']');
          if (m.bodyChildren !== 'al-tabs') bad.bodyChildren.push(label + '[' + m.bodyChildren + ']');
          if (m.tabsChildren !== 'al-tab-bar,al-tab-panels') bad.tabsChildren.push(label + '[' + m.tabsChildren + ']');
          if (!m.save) { bad.outside.push(label + '[无保存按钮]'); continue; }
          // 保存按钮必须整只落在弹窗盒子内：上下左右四条边都不能越界（1px 容差）。
          if (m.save.top < m.box.top - 1 || m.save.bottom > m.box.bottom + 1 ||
              m.save.left < m.box.left - 1 || m.save.right > m.box.right + 1) {
            bad.outside.push(label + '[btn ' + m.save.top + '~' + m.save.bottom + ' vs box ' + m.box.top + '~' + m.box.bottom + ']');
          }
          if (m.save.h < 24 || m.save.w < 40) bad.tiny.push(label + '[btn ' + m.save.w + '×' + m.save.h + ']');
          // 视口内也要完整：盒子固定 84vh，按钮掉到视口外同样点不到。
          if (m.save.bottom > m.innerH) bad.noSpace.push(label + '[btn bottom ' + m.save.bottom + ' > 视口 ' + m.innerH + ']');
        }
        await closeNodeModal(page);
      }
    }

    const fmt = a => a.length + ' 格：' + a.slice(0, 6).join(' | ') + (a.length > 6 ? ' …' : '');
    console.log('  扫描格数：' + cells.length);

    // ── 结构：.modal-box 的三个子元素恰为 head/body/foot，顺序一致
    check('弹窗盒子只有 head/body/foot 三行（foot 未被塞进 body）',
      bad.children.length === 0, fmt(bad.children));
    check('.modal-foot 的直接父级是 .modal-box',
      bad.footParent.length === 0, fmt(bad.footParent));
    // ── 弹窗盒子只有三行：al-tabs 必须是 .modal-body 的**唯一**子元素。
    // 少关 </div> 时浏览器的实际解析是：body 的收尾标签被 .al-tabs 抢走 ⇒ foot 落进 body，
    // 于是 body.children 从 [al-tabs] 变成 [al-tabs, modal-foot]，这一条与上一条同时变红。
    check('.modal-body 只有一个子元素 .al-tabs',
      bad.bodyChildren.length === 0, fmt(bad.bodyChildren));
    // ── alTabsHTML 自己关干净：.al-tabs 只剩 bar + panels 两个子节点
    //（这一条守的是弹窗内部的栅格：CSS 里 .al-tab-panels 靠 flex:1 吃满剩余高度，
    // 多一个游离节点就会把滚动区挤掉。它不是本次故障的检测器，是同一份结构的第二道锁。）
    check('.al-tabs 容器内含 bar 与 panels 两项且无游离节点',
      bad.tabsChildren.length === 0, fmt(bad.tabsChildren));
    // ── 几何：保存按钮完整可见
    check('「保存」按钮完整落在弹窗盒子内',
      bad.outside.length === 0, fmt(bad.outside));
    check('「保存」按钮尺寸可用（≥40×24）',
      bad.tiny.length === 0, fmt(bad.tiny));
    check('「保存」按钮落在视口内',
      bad.noSpace.length === 0, fmt(bad.noSpace));

    // 扫描覆盖度：漏掉最贵的那一格就等于没测。
    const kinds = {};
    cells.forEach(c => { kinds[c.type + '/' + c.tab] = 1; });
    check('覆盖到压缩节点的「配置」Tab（本次故障的触发场景）', !!kinds['compact/config'],
      Object.keys(kinds).join(','));
    check('覆盖到模型节点的「配置」Tab（矮内容对照组）', !!kinds['model/config'], '');
    check('两档视口都跑到了', cells.some(c => c.vp === '1400×900') && cells.some(c => c.vp === '1280×720'),
      Array.from(new Set(cells.map(c => c.vp))).join(','));

    // 逐元素兜底：把每一格量到的余量打出来，回归时能直接看出是哪一格变紧。
    cells.forEach(c => {
      const slack = c.m.box.bottom - c.m.save.bottom;
      console.log('    ' + (c.vp + ' ').padEnd(11) + (c.type + '/' + c.tab).padEnd(18) +
        ' 内容 ' + (c.m.panelScroll ? c.m.panelScroll.sh : '-') + '/' + (c.m.panelScroll ? c.m.panelScroll.ch : '-') +
        '  按钮底距盒底 +' + slack);
    });

    await H.finish(results, browser);
    process.exit(results.some(r => !r.pass) ? 1 : 0);
  } catch (e) {
    console.error('FATAL:', e.message);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  }
})();
