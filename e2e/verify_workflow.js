// 验证【工作流面板：无任值守的画布】
//
//   0) 更多菜单里有「工作流」入口
//   1) 打开面板：空状态（#wfEmpty 可见、#wfEdit 隐藏、列表树为空——未播种任何内置工作流）
//   2) 左栏头部 + 6px 拖动条 + 空提示居中（与工作台同款）
//   3) 点「新建」：弹出默认画布（开始→模型思考→是否调用工具→执行工具→结束）+ 未落库只有 保存（删除/立即运行隐藏）；
//      点标题带右端关闭 × 回空态；从右侧「节点」面板加 开始+模型思考+结束 成链（开始限 1，加了即隐藏）；
//      卡片与节点面板复用 agentloop 那套 .rf-cnode / .rf-cpal-item（同构护栏）
//   4) 任务标题带 42px（与左栏头部同高同色，带里只有关闭 ×）；名称/启用/删除/立即运行/保存住表单行；
//      名称=320×36 定宽输入框、启用=38×22 开关药丸、「取消」已删除
//   5) 编辑区两页签：画布 / 运行记录，默认停在画布、互斥显形
//   6) 空名称直接保存 → 校验拦截（不出文字、名称框描红 + 焦点，不落库）；敲字即撤红框
//   7) 双击节点弹属性弹窗（只读展示角色/提示词/工具）
//   8) 保存：落库生效，GET 详情画布含 wf_start + wf_model + wf_end 节点
//   9) 启停护栏：取消启用保存 → enabled=false；再启用 → enabled=true
//  10) 立即运行：切到运行记录页签 → GET runs 至少一条、triggerReason=manual；面板渲染运行记录表
//  11) 删除：确认对话框 → DELETE → GET 列表不再含该工作流；面板回到空状态
//  12) console.error = 0、pageerror = 0
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_workflow.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
process.env.NO_PROXY = '*';
process.env.no_proxy = '*';
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8359';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

const getJson = async (url) => {
  const r = await fetch(url);
  const j = await r.json();
  return (j && j.data) || {};
};
const wfList = () => getJson(BASE + '/api/ai/workflows');
const wfDetail = (id) => getJson(BASE + '/api/ai/workflows/' + id);
const wfRuns = (id) => getJson(BASE + '/api/ai/workflows/' + id + '/runs');

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const until = async (fn, timeoutMs = 12000, stepMs = 400) => {
  const t0 = Date.now();
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() - t0 > timeoutMs) return null;
    await sleep(stepMs);
  }
};

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);
    page.on('dialog', (d) => d.accept()); // 删除 / 确认对话框一律接受

    // ── 0) 入口存在 ──
    const menuEntry = await page.evaluate(() => {
      const it = document.getElementById('tsMenuWorkflow');
      return it ? { exists: true, txt: (it.innerText || '').trim() } : { exists: false, txt: '' };
    });
    H.check(results, '更多菜单里有「工作流」入口(#tsMenuWorkflow)',
      menuEntry.exists && menuEntry.txt.indexOf('工作流') >= 0, JSON.stringify(menuEntry));

    // 等 worker 列表进入全局 S.workers（节点面板同构护栏依赖全局 CSS，不依赖它，但保险）
    await page.waitForFunction(() => window.S && Array.isArray(S.workers) && S.workers.length > 0,
      { timeout: 10000 }).catch(() => {});

    // ── 1) 打开面板：空状态 ──
    await page.click('#tsMenuBtn');
    await page.waitForSelector('#tsMenuWorkflow', { state: 'visible', timeout: 5000 });
    await page.click('#tsMenuWorkflow');
    await page.waitForFunction(() => {
      const m = document.getElementById('modalWorkflow');
      return !!m && m.hidden === false && getComputedStyle(m).display !== 'none';
    }, { timeout: 8000 });
    await page.waitForFunction(() => {
      const l = document.getElementById('wfWfList');
      return !!l && l.children.length > 0;
    }, { timeout: 5000 }).catch(() => {});

    const empty0 = await page.evaluate(() => {
      const m = document.getElementById('modalWorkflow');
      return {
        emptyShown: !document.getElementById('wfEmpty').hidden,
        editHidden: document.getElementById('wfEdit').hidden,
        listText: (document.getElementById('wfWfList').innerText || '').trim(),
        editComputedDisplay: getComputedStyle(document.getElementById('wfEdit')).display,
        bodyFlexDir: getComputedStyle(document.querySelector('.wf-body')).flexDirection
      };
    });
    H.check(results, '初始空状态：#wfEmpty 可见、#wfEdit 隐藏',
      empty0.emptyShown && empty0.editHidden, JSON.stringify(empty0));
    H.check(results, '版式护栏：#wfEdit 隐藏时计算 display=none、.wf-body 为 row',
      empty0.editComputedDisplay === 'none' && empty0.bodyFlexDir === 'row', JSON.stringify(empty0));
    H.check(results, '启动即空列表：不播种任何内置工作流（无「默认工作流/自动投简历」），树按触发方式分两类且均为空',
      empty0.listText.indexOf('默认工作流') < 0 && empty0.listText.indexOf('自动投简历') < 0
        && empty0.listText.indexOf('手动触发') >= 0 && empty0.listText.indexOf('自动触发') >= 0
        && empty0.listText.indexOf('（空）') >= 0,
      JSON.stringify(empty0));

    // ── 2) 左栏头部 + 拖动条 + 空提示 ──
    const rail = await page.evaluate(() => {
      const q = (s) => document.querySelector(s);
      const body = q('.wf-body');
      const pane = q('.wf-list-pane');
      const bar = q('#wfRailResizer');
      const head = q('.wf-list-pane .session-header');
      const empty = q('#wfEmpty');
      const edit = q('.wf-edit-pane');
      const er = empty.getBoundingClientRect();
      const ir = edit.getBoundingClientRect();
      const ics = getComputedStyle(edit);
      const contentCx = (ir.left + parseFloat(ics.paddingLeft) + ir.right - parseFloat(ics.paddingRight)) / 2;
      const contentCy = (ir.top + parseFloat(ics.paddingTop) + ir.bottom - parseFloat(ics.paddingBottom)) / 2;
      const title = q('.wf-list-pane .session-header-title');
      return {
        headH: getComputedStyle(head).height,
        headBg: getComputedStyle(head).backgroundColor,
        title: ((title && title.textContent) || '').trim(),
        search: !!q('#wfWfSearch'),
        newBtn: !!q('#wfNewWf'),
        reloadBtn: !!q('#wfReloadWfs'),
        barW: bar.getBoundingClientRect().width,
        barCursor: getComputedStyle(bar).cursor,
        barBg: getComputedStyle(bar).backgroundColor,
        paneBg: getComputedStyle(pane).backgroundColor,
        paneW: Math.round(pane.getBoundingClientRect().width),
        railVar: body.style.getPropertyValue('--wf-rail-w'),
        emptyCenteredX: Math.abs((er.left + er.right) / 2 - contentCx) < 2,
        emptyCenteredY: Math.abs((er.top + er.bottom) / 2 - contentCy) < 2
      };
    });
    H.check(results, '左栏头部与工作台同款：42px 标题栏 + 标题「工作流」+ 搜索 + 两枚图标钮',
      rail.headH === '42px' && rail.headBg === 'rgb(60, 63, 65)' && rail.title === '工作流'
        && rail.search && rail.newBtn && rail.reloadBtn, JSON.stringify(rail));
    H.check(results, '左右分栏：左栏 --panel 底 + 6px col-resize 拖动条 + 空提示居中',
      rail.paneBg === 'rgb(43, 43, 43)' && rail.barW === 6 && rail.barCursor === 'col-resize'
        && rail.barBg === 'rgb(60, 63, 65)' && rail.emptyCenteredX && rail.emptyCenteredY,
      JSON.stringify(rail));
    const barBox = await page.evaluate(() => {
      const r = document.getElementById('wfRailResizer').getBoundingClientRect();
      return { x: r.x, y: r.y, w: r.width, h: r.height };
    });
    await page.mouse.move(barBox.x + barBox.w / 2, barBox.y + barBox.h / 2);
    await page.mouse.down();
    await page.mouse.move(barBox.x + barBox.w / 2 + 60, barBox.y + barBox.h / 2, { steps: 6 });
    await page.mouse.up();
    await page.waitForTimeout(200);
    const dragged = await page.evaluate(() => {
      const body = document.querySelector('.wf-body');
      const pane = document.querySelector('.wf-list-pane');
      return {
        railVar: body.style.getPropertyValue('--wf-rail-w'),
        paneW: Math.round(pane.getBoundingClientRect().width)
      };
    });
    H.check(results, '拖动分隔条：左栏宽度按 --wf-rail-w 变宽（+60px 量级）',
      parseInt(dragged.railVar, 10) >= rail.paneW + 55 && dragged.paneW === parseInt(dragged.railVar, 10),
      JSON.stringify(dragged) + ' 起始=' + rail.paneW);

    // ── 3) 新建工作流：弹出默认画布（与 agentloop 加载默认画布同一模式） ──
    await page.click('#wfNewWf');
    await page.waitForTimeout(300);
    const newDefaults = await page.evaluate(() => {
      const cards = Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type'));
      return {
        editShown: !document.getElementById('wfEdit').hidden,
        emptyHidden: document.getElementById('wfEmpty').hidden,
        name: document.getElementById('wfName').value,
        enabled: document.getElementById('wfEnabled').checked,
        popHidden: document.getElementById('wfNodePop').hidden,
        canvasEmpty: !!document.querySelector('#wfCanvas .wf-cv-empty'),
        cardTypes: cards,
        edgeCount: document.querySelectorAll('#wfCanvas .wf-cv-edge').length,
        startPaletteHidden: document.querySelector('#wfPalette .rf-cpal-item[data-wtype="wf_start"]').hidden,
        // 同构护栏：加节点必须走 agentloop 的「节点面板条目」
        palItems: Array.from(document.querySelectorAll('#wfPalette .rf-cpal-item')).map((n) => n.getAttribute('data-wtype')),
        delDisplay: getComputedStyle(document.getElementById('wfDelete')).display,
        runDisplay: getComputedStyle(document.getElementById('wfRunNow')).display,
        saveDisplay: getComputedStyle(document.getElementById('wfSave')).display
      };
    });
    H.check(results, '新建后编辑器可见、空状态隐藏',
      newDefaults.editShown && newDefaults.emptyHidden, JSON.stringify(newDefaults));
    H.check(results, '新建弹出默认画布（与 agentloop 默认画布同模式）：开始→模型思考→是否调用工具→执行工具→结束，5 节点 + 4 边',
      !newDefaults.canvasEmpty
        && newDefaults.cardTypes.join(',') === 'wf_start,wf_model,wf_classify,wf_discover,wf_end'
        && newDefaults.edgeCount === 4,
      JSON.stringify(newDefaults));
    H.check(results, '已开始节点限 1：默认画布的「开始」在面板里被隐藏（避免重复添加）',
      newDefaults.startPaletteHidden, JSON.stringify(newDefaults));
    H.check(results, '新建默认：未落库只有 保存（删除/立即运行隐藏）',
      newDefaults.delDisplay === 'none' && newDefaults.runDisplay === 'none'
        && newDefaults.saveDisplay !== 'none',
      JSON.stringify(newDefaults));
    H.check(results, '加节点方式与 agentloop 同构：右侧节点面板渲染 .rf-cpal-item 10 类',
      newDefaults.palItems.join(',') ===
        'wf_start,wf_model,wf_classify,wf_discover,wf_match,wf_tailor,wf_review,wf_apply,wf_followup,wf_end',
      JSON.stringify(newDefaults.palItems));

    // ── 4) 工作流标题带 + 表单行 ──
    const band = await page.evaluate(() => {
      const q = (s) => document.querySelector(s);
      const tb = q('#modalWorkflow .wf-toolbar');
      const form = q('#modalWorkflow .wf-form');
      const tabs = q('#modalWorkflow .wf-tabs');
      const name = q('#wfName');
      const close = q('#wfClose');
      const sw = q('#wfEnabled');
      const lh = q('.wf-list-pane .session-header');
      const cs = getComputedStyle(name);
      const scs = getComputedStyle(sw);
      const knob = getComputedStyle(sw, '::after');
      const tbR = tb.getBoundingClientRect(), fR = form.getBoundingClientRect();
      const tR = tabs.getBoundingClientRect(), cR = close.getBoundingClientRect();
      const nR = name.getBoundingClientRect(), sR = sw.getBoundingClientRect();
      const swLabelR = sw.closest('.wf-enabled-chk').getBoundingClientRect();
      const save = q('#wfSave');
      const svcs = getComputedStyle(save);
      const svR = save.getBoundingClientRect();
      const fcs = getComputedStyle(form);
      return {
        h: getComputedStyle(tb).height,
        bg: getComputedStyle(tb).backgroundColor,
        leftHeadH: getComputedStyle(lh).height,
        leftHeadBg: getComputedStyle(lh).backgroundColor,
        bandKids: Array.from(tb.children).map((n) => n.id || n.className).join(','),
        closeW: Math.round(cR.width),
        closeH: Math.round(cR.height),
        closeGapToRight: Math.round(tbR.right - cR.right),
        bandBottom: Math.round(tbR.bottom),
        formTop: Math.round(fR.top),
        formBottom: Math.round(fR.bottom),
        tabsTop: Math.round(tR.top),
        nameInForm: form.contains(name) && form.firstElementChild === name,
        saveLast: form.lastElementChild === q('#wfSave'),
        nameW: Math.round(nR.width),
        nameH: Math.round(nR.height),
        formPadLeft: fcs.paddingLeft,
        nameLeftInRow: Math.round(nR.left - fR.left),
        gapNameToSwitch: Math.round(swLabelR.left - nR.right),
        gapSwitchToSave: Math.round(svR.left - swLabelR.right),
        hasSpacer: !!form.querySelector('.spacer'),
        hasCancel: !!form.querySelector('#wfCancel'),
        nameBg: cs.backgroundColor,
        nameBorder: cs.borderTopColor,
        nameRadius: cs.borderRadius,
        nameFontSize: cs.fontSize,
        nameWeight: cs.fontWeight,
        placeholder: name.placeholder,
        switchW: Math.round(sR.width),
        switchH: Math.round(sR.height),
        switchBg: scs.backgroundColor,
        switchRadius: scs.borderRadius,
        knobW: knob.width,
        knobBg: knob.backgroundColor,
        saveW: Math.round(svR.width),
        saveH: Math.round(svR.height),
        saveBg: svcs.backgroundColor
      };
    });
    H.check(results, '工作流标题带与左栏头部同高同色（42px / --titlebar），带里只有关闭 ×',
      band.h === '42px' && band.bg === 'rgb(60, 63, 65)'
        && band.leftHeadH === band.h && band.leftHeadBg === band.bg
        && band.bandKids === 'wfClose', JSON.stringify(band));
    H.check(results, '关闭 × 是 26px 图标钮、落在标题带右端（距右沿 ≤12px）',
      band.closeW === 26 && band.closeH === 26
        && band.closeGapToRight >= 0 && band.closeGapToRight <= 12, JSON.stringify(band));
    H.check(results, '名称与操作下移到表单行：夹在标题带之下、页签之上，名称首、保存末',
      band.formTop >= band.bandBottom && band.formBottom <= band.tabsTop
        && band.nameInForm && band.saveLast, JSON.stringify(band));
    H.check(results, '名称是真输入框：320×36 + --input-bg 底 + 1px --border-strong + 6px 圆角 + 占位提示',
      band.nameW === 320 && band.nameH === 36
        && band.nameBg === 'rgb(60, 63, 65)' && band.nameBorder === 'rgb(78, 82, 84)'
        && band.nameRadius === '6px' && band.nameFontSize === '13px'
        && band.placeholder === '请输入工作流名称（例：每日早报推送）', JSON.stringify(band));
    H.check(results, '行的版式：名称框定宽 320、行首留 24px 空隙，启用与保存紧跟其后（空档 ≤20px、无 .spacer）',
      band.nameW === 320 && band.formPadLeft === '24px' && band.nameLeftInRow === 24
        && band.gapNameToSwitch <= 20 && band.gapSwitchToSave <= 20 && band.hasSpacer === false,
      JSON.stringify({ nameW: band.nameW, padLeft: band.formPadLeft, nameLeft: band.nameLeftInRow,
        gap1: band.gapNameToSwitch, gap2: band.gapSwitchToSave, spacer: band.hasSpacer }));
    H.check(results, '启用是开关药丸不是勾选框：38×22、选中填 --accent、18px 白点',
      band.switchW === 38 && band.switchH === 22
        && band.switchBg === 'rgb(74, 134, 232)' && band.switchRadius === '999px'
        && band.knobW === '18px' && band.knobBg === 'rgb(255, 255, 255)', JSON.stringify(band));
    H.check(results, '保存：与输入框同高 36（蓝底主钮）；「取消」已整颗删除，行内没有 #wfCancel',
      band.saveH === 36 && band.saveBg === 'rgb(74, 134, 232)' && band.hasCancel === false,
      JSON.stringify({ saveH: band.saveH, saveBg: band.saveBg, hasCancel: band.hasCancel }));

    // ── 5) 编辑区页签：画布 / 运行记录 ──
    const tabInit = await page.evaluate(() => {
      const tabs = Array.from(document.querySelectorAll('#modalWorkflow .wf-tab'));
      const strip = document.querySelector('#modalWorkflow .wf-tabs');
      const active = document.querySelector('#modalWorkflow .wf-tab.active');
      const d = (s) => getComputedStyle(document.querySelector(s)).display;
      return {
        labels: tabs.map((t) => (t.textContent || '').trim()).join(','),
        activeKey: active ? active.getAttribute('data-wftab') : '',
        stripBg: getComputedStyle(strip).backgroundColor,
        activeBg: active ? getComputedStyle(active).backgroundColor : '',
        canvasPane: d('.wf-pane[data-wfpane="canvas"]'),
        runsPane: d('.wf-pane[data-wfpane="runs"]')
      };
    });
    H.check(results, '编辑区两页签：画布 / 运行记录，默认停在画布（运行记录格隐藏）',
      tabInit.labels === '画布,运行记录' && tabInit.activeKey === 'canvas'
        && tabInit.canvasPane === 'flex' && tabInit.runsPane === 'none', JSON.stringify(tabInit));
    H.check(results, '页签形状：条底 --panel、活动页签 --editor-bg',
      tabInit.stripBg === 'rgb(43, 43, 43)' && tabInit.activeBg === 'rgb(30, 30, 30)',
      JSON.stringify(tabInit));

    await page.click('#modalWorkflow .wf-tab[data-wftab="runs"]');
    await page.waitForTimeout(150);
    const tabRuns = await page.evaluate(() => {
      const d = (s) => getComputedStyle(document.querySelector(s)).display;
      return {
        activeKey: document.querySelector('#modalWorkflow .wf-tab.active').getAttribute('data-wftab'),
        canvasPane: d('.wf-pane[data-wfpane="canvas"]'),
        runsPane: d('.wf-pane[data-wfpane="runs"]'),
        refreshShown: d('#wfRefreshRuns') !== 'none'
      };
    });
    H.check(results, '点「运行记录」：画布格隐藏、运行记录格显形且刷新钮可点、页签高亮跟手',
      tabRuns.activeKey === 'runs' && tabRuns.canvasPane === 'none' && tabRuns.runsPane === 'flex'
        && tabRuns.refreshShown, JSON.stringify(tabRuns));
    await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
    await page.waitForTimeout(150);

    // ── 6) 空名称保存被拦截 ──
    await page.click('#wfSave');
    await page.waitForTimeout(400);
    const blocked = await page.evaluate(() => {
      const h = document.getElementById('wfSaveHint');
      const n = document.getElementById('wfName');
      return {
        hintTxt: (h ? h.textContent : '').trim(),
        hintShown: h ? getComputedStyle(h).display !== 'none' : true,
        errCls: n.classList.contains('err'),
        borderTop: getComputedStyle(n).borderTopColor,
        focused: document.activeElement === n,
        itemCount: document.querySelectorAll('#wfWfList .wf-task-item').length
      };
    });
    H.check(results, '保存校验：名称为空 → 不出文字，名称框描红（rgb(240,82,79)）+ 焦点回到名称框，不落库',
      blocked.hintTxt === '' && blocked.hintShown === false && blocked.errCls
        && blocked.borderTop === 'rgb(240, 82, 79)' && blocked.focused,
      JSON.stringify(blocked));
    // 未落库：列表仍是空、不出现第三个（空名保存被前端拦截，根本没发请求）
    H.check(results, '保存校验：空名称不落库（列表仍为空，无新增叶子）',
      blocked.itemCount === 0, 'itemCount=' + blocked.itemCount);
    await page.type('#wfName', 'x');
    await page.waitForTimeout(400);
    const errCleared = await page.evaluate(() => {
      const n = document.getElementById('wfName');
      return { errCls: n.classList.contains('err'), borderTop: getComputedStyle(n).borderTopColor };
    });
    H.check(results, '敲字即撤红框：.err 摘掉、描边回到聚焦蓝（rgb(74,134,232)）',
      !errCleared.errCls && errCleared.borderTop === 'rgb(74, 134, 232)', JSON.stringify(errCleared));
    await page.fill('#wfName', '');

    // ── 7) 新建态点关闭 × = 丢弃新建，回空态 ──
    await page.click('#wfClose');
    await page.waitForTimeout(200);
    const afterClose = await page.evaluate(() => ({
      emptyShown: !document.getElementById('wfEmpty').hidden,
      editHidden: document.getElementById('wfEdit').hidden
    }));
    H.check(results, '新建态点关闭 ×：回空态',
      afterClose.emptyShown && afterClose.editHidden, JSON.stringify(afterClose));
    await page.click('#wfNewWf');
    await page.waitForTimeout(200);

    // 默认画布已铺 5 节点；先核验结构，再在它之上动态加一个节点（点右侧面板条目 wf_tailor），验证成链。
    const baseCanvas = await page.evaluate(() => {
      const c = document.querySelector('#wfCanvas .rf-cnode');
      const cs = c ? getComputedStyle(c) : null;
      return {
        cards: Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type')),
        edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length,
        w: cs ? cs.width : '', h: cs ? cs.height : '',
        hasBody: !!document.querySelector('#wfCanvas .rf-cnode .rf-cbody .rf-cicon'),
        ports: document.querySelectorAll('#wfCanvas .rf-cnode .rf-cport').length
      };
    });
    H.check(results, '默认画布含 5 节点（开始→模型思考→是否调用工具→执行工具→结束）',
      baseCanvas.cards.join(',') === 'wf_start,wf_model,wf_classify,wf_discover,wf_end',
      JSON.stringify(baseCanvas));
    H.check(results, '卡片与 agentloop 同构：.rf-cnode 96×80 + .rf-cbody>.rf-cicon + 5 节点共 10 端口',
      baseCanvas.w === '96px' && baseCanvas.h === '80px' && baseCanvas.hasBody && baseCanvas.ports === 10,
      JSON.stringify(baseCanvas));
    H.check(results, '默认画布自动成链：5 节点 4 条连线',
      baseCanvas.edges === 4, JSON.stringify(baseCanvas));

    await page.click('#wfPalette .rf-cpal-item[data-wtype="wf_tailor"]');
    await page.waitForTimeout(200);
    const added = await page.evaluate(() => ({
      cards: Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type')),
      edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length
    }));
    H.check(results, '在默认画布上动态加节点：wf_tailor 入画布并自动接在末节点后',
      added.cards.indexOf('wf_tailor') >= 0 && added.cards.length === 6 && added.edges === 5,
      JSON.stringify(added));

    // ── 8) 双击节点弹属性弹窗（只读展示） ──
    await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_model"]');
    await page.waitForSelector('#wfNodePop:not([hidden])', { timeout: 5000 });
    const popMeta = await page.evaluate(() => ({
      title: document.getElementById('wfNodePopTitle').textContent,
      body: (document.getElementById('wfNodePopBody').innerText || '').trim()
    }));
    H.check(results, '双击节点弹出属性弹窗（标题含节点语义）',
      popMeta.title.indexOf('模型思考') >= 0, JSON.stringify(popMeta));
    await page.click('#wfNodePopCancel');
    await page.waitForTimeout(200);
    const popGuard = await page.evaluate(() =>
      getComputedStyle(document.getElementById('wfNodePop')).display);
    H.check(results, '版式护栏：属性弹窗关闭后计算 display=none',
      popGuard === 'none', 'pop=' + popGuard);

    // ── 9) 保存 ──
    await page.fill('#wfName', 'e2e-workflow');
    await page.click('#wfSave');
    const listReady = await page.waitForFunction(() => {
      const t = document.getElementById('wfWfList');
      return t && t.querySelector('.wf-task-item');
    }, { timeout: 10000 }).then(() => true).catch(() => false);
    H.check(results, '保存后左侧工作流列表出现条目', listReady, 'listReady=' + listReady);

    const created = await until(async () => {
      const list = await wfList();
      const arr = list.workflows || [];
      return arr.find((t) => t.name === 'e2e-workflow') || null;
    });
    H.check(results, 'GET /workflows 含刚建的工作流', !!created,
      created ? ('id=' + created.id) : '未找到');
    if (created) {
      const det = await wfDetail(created.id);
      const nodes = det.nodes || [];
      const types = nodes.map((n) => n.type);
      H.check(results, '详情画布含 wf_start 节点', types.indexOf('wf_start') >= 0, JSON.stringify(types));
      H.check(results, '详情画布含 wf_model 节点', types.indexOf('wf_model') >= 0, JSON.stringify(types));
      H.check(results, '详情画布含 wf_end 节点', types.indexOf('wf_end') >= 0, JSON.stringify(types));

      // ── 10) 启停护栏 ──
      await page.uncheck('#wfEnabled');
      await page.click('#wfSave');
      const disabled = await until(async () => {
        const d = await wfDetail(created.id);
        return d.enabled === false ? d : null;
      });
      H.check(results, '取消启用保存后 GET enabled=false', !!disabled,
        disabled ? ('enabled=' + disabled.enabled) : '未生效');
      await page.check('#wfEnabled');
      await page.click('#wfSave');
      const enabled2 = await until(async () => {
        const d = await wfDetail(created.id);
        return d.enabled === true ? d : null;
      });
      H.check(results, '重新启用保存后 GET enabled=true', !!enabled2,
        enabled2 ? ('enabled=' + enabled2.enabled) : '未生效');

      const savedState = await page.evaluate(() => {
        const x = (id) => Math.round(document.getElementById(id).getBoundingClientRect().x);
        return {
          delDisplay: getComputedStyle(document.getElementById('wfDelete')).display,
          runDisplay: getComputedStyle(document.getElementById('wfRunNow')).display,
          xOrder: ['wfDelete', 'wfRunNow', 'wfSave'].map(x)
        };
      });
      H.check(results, '已落库工作流：删除/立即运行 出现在表单行',
        savedState.delDisplay !== 'none' && savedState.runDisplay !== 'none', JSON.stringify(savedState));
      H.check(results, '表单行从左到右：删除 → 立即运行 → 保存',
        savedState.xOrder.every((v, i) => i === 0 || v > savedState.xOrder[i - 1]),
        JSON.stringify(savedState.xOrder));

      // ── 11) 立即运行 ──
      await page.click('#wfRunNow');
      await page.waitForTimeout(300);
      const tabAfterRun = await page.evaluate(() => {
        const d = (s) => getComputedStyle(document.querySelector(s)).display;
        return {
          activeKey: document.querySelector('#modalWorkflow .wf-tab.active').getAttribute('data-wftab'),
          canvasPane: d('.wf-pane[data-wfpane="canvas"]'),
          runsPane: d('.wf-pane[data-wfpane="runs"]')
        };
      });
      H.check(results, '「立即运行」自动切到运行记录页签',
        tabAfterRun.activeKey === 'runs' && tabAfterRun.canvasPane === 'none' && tabAfterRun.runsPane === 'flex',
        JSON.stringify(tabAfterRun));
      const ran = await until(async () => {
        const r = await wfRuns(created.id);
        const arr = r.runs || [];
        if (!arr.length) return null;
        return arr[0];
      }, 20000);
      H.check(results, '立即运行后 GET runs 至少一条记录', !!ran,
        ran ? ('status=' + ran.status) : '无记录');
      if (ran) {
        H.check(results, '运行记录 triggerReason=manual',
          ran.triggerReason === 'manual', 'triggerReason=' + ran.triggerReason);
        H.check(results, '运行记录状态合法(ok/skipped/fail)',
          ['ok', 'skipped', 'fail'].indexOf(ran.status) >= 0, 'status=' + ran.status);
      }
      const tableShown = await until(async () => {
        const has = await page.evaluate(() =>
          !!document.querySelector('#wfRuns .wf-runs-table tbody tr'));
        if (has) return true;
        await page.click('#wfRefreshRuns').catch(() => {});
        return false;
      }, 15000);
      H.check(results, '面板渲染运行记录表（.wf-runs-table 有行）', tableShown, 'tableShown=' + tableShown);

      // ── 12) 删除 ──
      await page.click('#wfDelete');
      const gone = await until(async () => {
        const list = await wfList();
        const arr = list.workflows || [];
        return !arr.find((t) => t.id === created.id);
      }, 10000);
      H.check(results, '删除后 GET 列表不再含该工作流', !!gone, 'gone=' + gone);
      const backEmpty = await until(async () => {
        const st = await page.evaluate(() => ({
          emptyShown: !document.getElementById('wfEmpty').hidden,
          editHidden: document.getElementById('wfEdit').hidden
        }));
        return (st.emptyShown && st.editHidden) ? st : null;
      }, 8000);
      H.check(results, '删除后面板回到空状态', !!backEmpty,
        JSON.stringify(backEmpty || { timeout: true }));
    }

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
