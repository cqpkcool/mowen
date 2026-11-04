// 验证【工作流面板：无任值守的画布】
//
//   0) 更多菜单里有「工作流」入口
//   1) 打开面板：空状态（#wfEmpty 可见、#wfEdit 隐藏、列表树为空——未播种任何内置工作流）
//   2) 左栏头部 + 6px 拖动条 + 空提示居中（与工作台同款）
//   3) 点「新建」：不弹任何窗，右栏直接铺开内联两枚节点（简历→招聘源，一条连线）且不落库（2026-11-04 裁定：
//      类型 picker 与基本信息窗整族删除）+ 未落库只有 保存（删除/立即运行隐藏）；
//      卡片 × 摘掉两枚后从右侧「节点」面板加 开始+模型思考+结束 成链（开始限 1，加了即隐藏）；
//      卡片与节点面板复用 agentloop 那套 .rf-cnode / .rf-cpal-item（同构护栏）
//   4) 任务标题带 42px（与左栏头部同高同色，带里只有关闭 ×）；名称/启用/删除/立即运行/保存住表单行；
//      名称=320×36 定宽输入框、启用=38×22 开关药丸、「取消」已删除
//   5) 编辑区四页签：画布 / 求职档案 / 招聘源 / 运行记录，默认停在画布、互斥显形
//   6) 空名称直接保存 → 校验拦截（不出文字、名称框描红 + 焦点，不落库）；敲字即撤红框
//   7) 新建态点关闭 × 回空态；再点「＋」重新铺同一张两节点画布（不弹层、名称是空的），
//      摘掉两枚后由节点面板拼出通用画布（开始→模型思考→结束），再动态加一枚 wf_tailor 接在末节点后；
//      双击节点弹属性弹窗（只读展示角色/提示词/工具）
//   8) 保存：落库生效，GET 详情画布含 wf_start + wf_model + wf_end 节点
//   9) 启停护栏：取消启用保存 → enabled=false；再启用 → enabled=true
//  10) 立即运行：切到运行记录页签 → GET runs 至少一条、triggerReason=manual；面板渲染运行记录表
//  11) 删除：确认对话框 → DELETE → GET 列表不再含该工作流；面板回到空状态
//  13) 求职档案整链：空白数据根 → 上传 .md 让 mock 抽草稿 → 原件落 uploads → 保存出 id →
//      界面「求职档案」页签画得出来 → 带 wf_match 的画布立即运行不再回「无候选人配置」
//      （建的那张投递画布在本节内删干净，不动 11/12 的列表与空状态判据）
//  14) 招聘源整链：空白盘 GET configured:false → 空体／超上限／坏行各说各话且整批不落盘 →
//      PUT 一行指向假看板 → 试抓量出单看板上限（回 6 条只取 4）→ 第四页签画得出那一行与行内读数 →
//      给全档案后含 wf_match 的一轮真「抓取 4」并让审核队列长出待审记录 →
//      写坏 boards.json 后：GET 回 500 病因、界面说「读不出来」、那一轮说「招聘源不能用」而不是「未配置」
//  15) 端到端投递：浏览器点「通过并投递」→ 服务端真起 Chrome 填那张 greenhouse 形状的表 →
//      假看板的收件回执证明字段与简历真的进了站点（applied 只证明点到了确认页，不算终点）
//  16) 出厂链路的可见证据（第 18 轮 Q-1/Q-2/Q-3，2026-11-04 裁定后落点换成内联新建——类型 picker 与
//      基本信息窗整族没了）：「新建」只铺两枚节点（简历 → 招聘源，一条连线）且不落库，双击简历那枚走
//      节点级「读取并生成」上传落档（合并不是抹档），双击招聘源那枚填四格 + 触发策略三格就在节点上，
//      「每轮最多投几家」只剩档案一个写者，保存逐字落库；右击输出接口拿得到「生成工作流」，角标当场说「未生成」
//  17) 生成 → 落库 → 回放整链（第 18 轮 Q-6）：右击那枚输出接口 → 后台 agentloop 用真 browser_*
//      工具在本地假站上把投递真的走一遍（站点当场收到第一份）→ 库里那份序列与剧本逐字相等 →
//      「立即运行」按那份原文重放（站点收到第二份）→ 界面上「已验证 N 步、回放成功 1 次」看得见
//      这一节末尾（17n，第 26 轮 N-12b／N-12c）另打三种坏读的界面形状：整表读不出来→角标「读不出来」、
//      某一行步骤读不出来→角标「步骤读不出来」、轮询那一趟断了→角标「读数断了」，
//      三种各配一条摘掉注入后自己变回「已验证 N 步」的收回来（坏读不作废旧读数就会显成没出事）。
//  18) 两处「读不出来」要看得见病因（第 20 轮）：N-7 左栏那棵树、N-6 员工下拉。
//      注入一次加载失败 → 病因画上界面且旧读数整棵清掉 → 摘掉注入后自己活回来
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
// 第 17 节那一名：模型指向 fake_llm_browser（发 browser_* 调用的那一份），简历夹具落在他的工作目录里。
const WID2 = process.argv[3] || process.env.MOWEN_E2E_WID2 || '';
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

// 「＋ 新建」只铺投递那张两节点画布（2026-11-04 裁定：不再弹选择窗、也不给通用画布留界面入口）。
// 第 4~11 节要打的是通用画布（开始→模型思考→结束），只能先把两枚投递节点用卡片上的 × 摘掉，
// 再从右侧节点面板逐枚加。这两段动作在第 3、7 节各要走一次，各抽一处，免得两处走形。
async function dropApplyNodes(page) {
  await page.click('#wfCanvas .rf-cnode[data-node-type="wf_resume"] .wf-cnode-x');
  await page.click('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-cnode-x');
  await page.waitForTimeout(200);
}

// 三枚各点一次；点完 wf_start 之后面板里那枚自己收起（开始节点全画布限 1），所以这一串只有第一下有副作用。
async function addGenericChain(page) {
  await page.click('#wfPalette .rf-cpal-item[data-wtype="wf_start"]');
  await page.click('#wfPalette .rf-cpal-item[data-wtype="wf_model"]');
  await page.click('#wfPalette .rf-cpal-item[data-wtype="wf_end"]');
  await page.waitForTimeout(200);
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);
    let boards500Base = -1; // 第 14 节把 boards.json 写坏之前 console 已有几条（那一次 500 是浏览器噪音）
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
    // 菜单按能力分组（2026-11-02 用户裁定）：.ctx-sub 默认收起，父行点一下才展开。
    // 「工作流」那一行住在 #tsMenuGroupService 里，直接等它显形必然超时——先展开那一组。
    await page.waitForSelector('#tsMenuGroupService > .ctx-parent-row', { state: 'visible', timeout: 5000 });
    await page.click('#tsMenuGroupService > .ctx-parent-row');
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
    H.check(results, '启动即空列表：不播种任何内置工作流（无「默认工作流/自动投简历」），左栏是一棵空目录树加一句落点提示',
      empty0.listText.indexOf('默认工作流') < 0 && empty0.listText.indexOf('自动投简历') < 0
        && empty0.listText.indexOf('右键空白处可新建') >= 0,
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

    // ── 3) 新建工作流：不弹窗，右栏直接铺那张两节点画布（2026-11-04 裁定）──
    // 旧形状是「＋」弹一张选择窗（默认画布 / 自动投递简历两枚卡）再点一张；现在新建只有一条路：
    // 直接铺「简历 + 招聘源」。这一节要钉的是三件事——
    //   a) 页面上没有多出任何一层浮窗（旧窗若只是被隐藏没被删，残留样式迟早还会显形）；
    //   b) 铺出来的是两枚节点与一条连线，且此刻还没落库（新建不该顺手 POST 一条半成品进库）；
    //   c) 未落库时只有「保存」这一枚动作钮（删除 / 立即运行必须还藏着，否则点了就是对不存在的行操作）。
    const wfCountBefore3 = ((await wfList()).workflows || []).length;
    await page.click('#wfNewWf');
    await page.waitForTimeout(300);
    const fresh = await page.evaluate(() => {
      const cards = Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type'));
      return {
        overlays: document.querySelectorAll('body > .modal.dialog-overlay').length,
        editShown: !document.getElementById('wfEdit').hidden,
        emptyHidden: document.getElementById('wfEmpty').hidden,
        name: document.getElementById('wfName').value,
        enabled: document.getElementById('wfEnabled').checked,
        popHidden: document.getElementById('wfNodePop').hidden,
        cards: cards,
        edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length,
        hasWorker: !!document.getElementById('wfWorker'),
        // 画布上没有「开始」，所以面板里那枚 wf_start 必须还露着（限 1 的隐藏只在已存在开始节点时生效）
        startPaletteHidden: document.querySelector('#wfPalette .rf-cpal-item[data-wtype="wf_start"]').hidden,
        palItems: Array.from(document.querySelectorAll('#wfPalette .rf-cpal-item')).map((n) => n.getAttribute('data-wtype')),
        delDisplay: getComputedStyle(document.getElementById('wfDelete')).display,
        runDisplay: getComputedStyle(document.getElementById('wfRunNow')).display,
        saveDisplay: getComputedStyle(document.getElementById('wfSave')).display
      };
    });
    const wfCountAfter3 = ((await wfList()).workflows || []).length;
    H.check(results, '「＋ 新建」不弹任何浮窗，右栏直接铺开编辑器（旧的选择窗 / 基本信息窗整族没了）',
      fresh.overlays === 0 && fresh.editShown && fresh.emptyHidden && fresh.popHidden && fresh.hasWorker,
      JSON.stringify(fresh));
    H.check(results, '新建铺出来的是两枚节点（简历 → 招聘源）加一条连线',
      fresh.cards.join(',') === 'wf_resume,wf_source' && fresh.edges === 1,
      JSON.stringify({ cards: fresh.cards, edges: fresh.edges }));
    H.check(results, '新建只铺画布不落库：库里一条都没多',
      wfCountAfter3 === wfCountBefore3, 'count ' + wfCountBefore3 + '→' + wfCountAfter3);
    H.check(results, '新建默认：名称空、启用勾上',
      fresh.name === '' && fresh.enabled === true, JSON.stringify({ name: fresh.name, enabled: fresh.enabled }));
    H.check(results, '未落库只有 保存（删除/立即运行隐藏）',
      fresh.delDisplay === 'none' && fresh.runDisplay === 'none' && fresh.saveDisplay !== 'none',
      JSON.stringify(fresh));
    H.check(results, '画布上没有开始节点，所以节点面板里 wf_start 还露着（限 1 的隐藏只在已有开始节点时生效）',
      fresh.startPaletteHidden === false, JSON.stringify({ startPaletteHidden: fresh.startPaletteHidden }));
    H.check(results, '加节点方式与 agentloop 同构：右侧节点面板渲染 .rf-cpal-item 12 类（含简历 / 招聘源）',
      fresh.palItems.join(',') ===
        'wf_start,wf_model,wf_classify,wf_discover,wf_match,wf_tailor,wf_review,wf_apply,wf_followup,wf_end,wf_resume,wf_source',
      JSON.stringify(fresh.palItems));

    // 3b) 这一条画布是投递那张（没有开始节点），后面第 4~11 节要打的通用画布（开始→模型思考→结束）
    // 只能由节点面板拼出来：先把两枚投递节点摘掉，再逐枚加 开始 / 模型思考 / 结束。
    // 「摘掉」走的是卡片上那枚 × （.wf-cnode-x），这也是全套件唯一一处覆盖脱节点删除的地方。
    await dropApplyNodes(page);
    const emptied = await page.evaluate(() => ({
      cards: document.querySelectorAll('#wfCanvas .rf-cnode').length,
      edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length,
      canvasEmpty: !!document.querySelector('#wfCanvas .wf-cv-empty')
    }));
    H.check(results, '卡片上那枚 × 真的脱节点：两枚都摘完画布空、连线跟着没、空态提示显形',
      emptied.cards === 0 && emptied.edges === 0 && emptied.canvasEmpty, JSON.stringify(emptied));
    await addGenericChain(page);
    const chained = await page.evaluate(() => ({
      cards: Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type')),
      edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length,
      ports: document.querySelectorAll('#wfCanvas .rf-cnode .rf-cport').length,
      w: getComputedStyle(document.querySelector('#wfCanvas .rf-cnode')).width,
      h: getComputedStyle(document.querySelector('#wfCanvas .rf-cnode')).height,
      hasBody: !!document.querySelector('#wfCanvas .rf-cnode .rf-cbody .rf-cicon'),
      startPaletteHidden: document.querySelector('#wfPalette .rf-cpal-item[data-wtype="wf_start"]').hidden
    }));
    H.check(results, '面板逐枚加出通用画布：开始→模型思考→结束 三枚两线（每加一枚自动接在上一枚后）',
      chained.cards.join(',') === 'wf_start,wf_model,wf_end' && chained.edges === 2,
      JSON.stringify(chained));
    H.check(results, '卡片与 agentloop 同构：.rf-cnode 96×80 + .rf-cbody>.rf-cicon + 三枚共 6 端口',
      chained.w === '96px' && chained.h === '80px' && chained.hasBody && chained.ports === 6,
      JSON.stringify(chained));
    H.check(results, '加完开始节点后限 1 生效：面板里那枚 wf_start 自己收起（点第二下也加不出第二个）',
      chained.startPaletteHidden === true, JSON.stringify({ startPaletteHidden: chained.startPaletteHidden }));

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
        profilePane: d('.wf-pane[data-wfpane="profile"]'),
        boardsPane: d('.wf-pane[data-wfpane="boards"]'),
        runsPane: d('.wf-pane[data-wfpane="runs"]')
      };
    });
    H.check(results, '编辑区四页签：画布 / 求职档案 / 招聘源 / 运行记录，默认停在画布（另三格隐藏）',
      tabInit.labels === '画布,求职档案,招聘源,运行记录' && tabInit.activeKey === 'canvas'
        && tabInit.canvasPane === 'flex' && tabInit.profilePane === 'none'
        && tabInit.boardsPane === 'none' && tabInit.runsPane === 'none', JSON.stringify(tabInit));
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
        itemCount: document.querySelectorAll('#wfWfList .wf-tleaf').length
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

    // ── 7) 新建态点关闭 × = 丢弃新建，回空态；再点「＋」能重新铺出同一张画布 ──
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
    const reopened = await page.evaluate(() => ({
      overlays: document.querySelectorAll('body > .modal.dialog-overlay').length,
      cards: Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type')),
      name: document.getElementById('wfName').value
    }));
    H.check(results, '关闭之后再点「＋」：还是那两枚投递节点，不弹层、名称栏是空的（新建态不残留上一次输入）',
      reopened.overlays === 0 && reopened.cards.join(',') === 'wf_resume,wf_source' && reopened.name === '',
      JSON.stringify(reopened));

    // 界面入口只铺投递那张，第 8~11 节要打的通用画布仍然只能由面板拼（同 3b）；
    // 拼完在它之上动态加一个节点（点右侧面板条目 wf_tailor），验证自动接在末节点之后。
    await dropApplyNodes(page);
    await addGenericChain(page);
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
    H.check(results, '重铺的画布含 3 节点（开始→模型思考→结束）',
      baseCanvas.cards.join(',') === 'wf_start,wf_model,wf_end',
      JSON.stringify(baseCanvas));
    H.check(results, '卡片与 agentloop 同构：.rf-cnode 96×80 + .rf-cbody>.rf-cicon + 3 节点共 6 端口',
      baseCanvas.w === '96px' && baseCanvas.h === '80px' && baseCanvas.hasBody && baseCanvas.ports === 6,
      JSON.stringify(baseCanvas));
    H.check(results, '画布自动成链：3 节点 2 条连线',
      baseCanvas.edges === 2, JSON.stringify(baseCanvas));

    await page.click('#wfPalette .rf-cpal-item[data-wtype="wf_tailor"]');
    await page.waitForTimeout(200);
    const added = await page.evaluate(() => ({
      cards: Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type')),
      edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length
    }));
    H.check(results, '在画布上动态加节点：wf_tailor 入画布并自动接在上一次落的末节点后',
      added.cards.join(',') === 'wf_start,wf_model,wf_end,wf_tailor' && added.edges === 3,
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
      return t && t.querySelector('.wf-tleaf');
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


      // ── 13) 求职档案整链（第 14 轮：candidate.json 从此有了写侧，且下一轮真读得到）──
      const fs = require('fs');
      const CAND = BASE + '/api/ai/workflows/candidate';
      const JH = { 'Content-Type': 'application/json' };
      const jf = async (url, opt) => {
        const r = await fetch(url, opt || {});
        let j = null;
        try { j = await r.json(); } catch (e) { j = null; }
        return { status: r.status, j: j || {} };
      };
      const brief = (o) => JSON.stringify(o).slice(0, 160);

      // 13a) 全局默认模型换成 mock 供应商（baseUrl 只为过「填得完整」那一判，真不发请求）。
      const setModel = await jf(BASE + '/api/ai/config/model', {
        method: 'PUT', headers: JH,
        body: JSON.stringify({ provider: 'mock', model: 'e2e-mock', baseUrl: 'http://127.0.0.1:9' })
      });
      H.check(results, '设全局默认模型为 mock 供应商（档案这一支的模型出处）',
        setModel.status === 200 && setModel.j.ok === true, 'http=' + setModel.status + ' ' + brief(setModel.j));

      const cand0 = await jf(CAND);
      H.check(results, '空白数据根 GET /candidate 回 configured:false（正常空态，不是报错）',
        cand0.status === 200 && cand0.j.data && cand0.j.data.configured === false, brief(cand0.j));

      const badPut = await jf(CAND, { method: 'PUT', headers: JH, body: '' });
      H.check(results, 'PUT 空体回 400 CANDIDATE_BAD_BODY（坏请求不许洗成一次「已保存」）',
        badPut.status === 400 && badPut.j.code === 'CANDIDATE_BAD_BODY', 'http=' + badPut.status + ' ' + brief(badPut.j));

      const zipFd = new FormData();
      zipFd.append('file', new Blob([new Uint8Array([0x50, 0x4b, 0x03, 0x04]), ' fake'],
        { type: 'application/octet-stream' }), 'resume.zip');
      const zipOut = await jf(CAND + '/extract', { method: 'POST', body: zipFd });
      H.check(results, '没有正文读者的格式回 400 且拒绝语列出能读的格式',
        zipOut.status === 400 && zipOut.j.code === 'CANDIDATE_UNSUPPORTED_EXT' &&
        String(zipOut.j.message || '').indexOf('docx') >= 0, 'http=' + zipOut.status + ' ' + brief(zipOut.j));

      // 13b) 上传一份文本简历：正文由我们读、id 由服务端定、缺项由域侧现算。
      const mdText = '# zhang san\nGo engineer, 6 years. Email zs@example.com, phone 13800000000.\n';
      const upFd = new FormData();
      upFd.append('file', new Blob([mdText], { type: 'text/markdown' }), 'resume.md');
      const ext = await jf(CAND + '/extract', { method: 'POST', body: upFd });
      const ed = ext.j.data || {};
      H.check(results, '上传 .md 简历 → 模型抽出草稿并点名花在哪枚模型上',
        ext.status === 200 && ed.model === 'e2e-mock' && ed.candidate &&
        ed.candidate.name === 'zhang san', 'http=' + ext.status + ' ' + brief(ext.j));
      H.check(results, '回执的正文字数与上传那份同尺',
        ed.chars === Array.from(mdText).length, 'chars=' + ed.chars + ' 实际=' + Array.from(mdText).length);
      H.check(results, '五项齐的草稿不报缺项（missing 是空数组）',
        Array.isArray(ed.missing) && ed.missing.length === 0, brief(ed.missing));
      H.check(results, '草稿不带 id（身份由保存那一步定，不信模型抄的）',
        !ed.candidate || !ed.candidate.id, 'id=' + (ed.candidate && ed.candidate.id));
      const upName = ed.resumePath ? path.basename(String(ed.resumePath)) : '';
      H.check(results, '原件真落进 uploads 且由我们改名（up_*）',
        !!ed.resumePath && ed.resumePath.indexOf('uploads') >= 0 && upName.indexOf('up_') === 0 &&
        fs.existsSync(ed.resumePath), 'resumePath=' + ed.resumePath);

      const put1 = await jf(CAND, { method: 'PUT', headers: JH, body: JSON.stringify(ed.candidate) });
      const pd = put1.j.data || {};
      H.check(results, '保存草稿 → 200 且服务端补出 id',
        put1.status === 200 && /^cand-/.test(String((pd.candidate || {}).id || '')), 'http=' + put1.status + ' ' + brief(put1.j));
      const got1 = await jf(CAND);
      const gd = got1.j.data || {};
      H.check(results, '保存后 GET 读得到那一份（configured:true + 邮箱落盘）',
        gd.configured === true && gd.candidate && gd.candidate.email === 'zs@example.com', brief(got1.j));

      // 再存一次：这份 body 就是界面上那张表单真发得出来的那些格子（草稿逐格搬过来，只改头衔）。
      // 表单压根没有的那几格（id/建档时间/状态/简历正文/原件路径）一格都不许被抹掉，而表单里有的
      // 那格（头衔）必须真的按 body 改掉——一存一覆盖，是同一份契约的两半。
      const formBody = Object.assign({}, ed.candidate, { title: 'Staff engineer' });
      ['id', 'created_at', 'updated_at', 'status', 'resume_text', 'resume_path']
        .forEach(function (k) { delete formBody[k]; });
      const put2 = await jf(CAND, { method: 'PUT', headers: JH, body: JSON.stringify(formBody) });
      const got2 = await jf(CAND);
      const g2 = got2.j.data || {};
      H.check(results, '第二次保存沿用 id、不抹简历正文与原件路径，头衔那格按 body 改掉',
        put2.status === 200 && (g2.candidate || {}).id === (pd.candidate || {}).id &&
        !!String((g2.candidate || {}).resume_text || '') && (g2.candidate || {}).resume_path === ed.resumePath &&
        (g2.candidate || {}).title === 'Staff engineer',
        'id=' + (g2.candidate || {}).id + ' title=' + String((g2.candidate || {}).title || '') +
        ' resume_text_len=' + String((g2.candidate || {}).resume_text || '').length);

      // 13c) 界面那半条：页签点得开、盘上那份画进输入框、齐的档案不报缺。
      await page.click('#modalWorkflow .wf-tab[data-wftab="profile"]');
      const paneShown = await page.evaluate(() => {
        const p = document.querySelector('.wf-pane[data-wfpane="profile"]');
        return !!p && getComputedStyle(p).display !== 'none';
      });
      await page.click('#wfCandReload');
      const ui = await until(async () => {
        const v = await page.evaluate(() => {
          const el = (id) => document.getElementById(id) || {};
          const miss = document.getElementById('wfCandMissing');
          const pth = document.getElementById('wfCandPath');
          return {
            name: el('wfCandName').value || '',
            email: el('wfCandEmail').value || '',
            status: (el('wfCandStatus').textContent || '').trim(),
            missHidden: !miss || miss.hidden === true || (miss.innerText || '').trim() === '',
            pathText: (pth && pth.innerText) || ''
          };
        });
        return v.name === 'zhang san' ? v : null;
      }, 8000);
      H.check(results, '「求职档案」页签打得开（画布/运行记录之外第三格）', paneShown, 'paneShown=' + paneShown);
      H.check(results, '页签里画出盘上那份（姓名与邮箱来自 candidate.json）',
        !!ui && ui.email === 'zs@example.com', brief(ui || { timeout: true }));
      H.check(results, '盘上那份五项齐 → 界面不报缺项（缺项横幅照服务端 missing 画）',
        !!ui && ui.missHidden === true, brief(ui));
      H.check(results, '界面上看得见那份原件的落点（发得出的是文件，不只是正文）',
        !!ui && String(ui.pathText).indexOf('uploads') >= 0, 'pathText=' + ((ui && ui.pathText) || '').slice(0, 90));
      // 回到画布页签，把面板留给下面那两条「删除 / 回到空状态」的既有判据。
      await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');

      // 13d) 终点：带 wf_match 的画布立即运行——用户报的那句「无候选人配置」必须不再出现。
      const mk = await jf(BASE + '/api/ai/workflows', {
        method: 'POST', headers: JH,
        body: JSON.stringify({ name: 'e2e-applypilot', trigger: 'manual',
          graph: { nodes: [{ id: 'n_match', type: 'wf_match', name: '匹配评分' }], edges: [] } })
      });
      const mkWf = mk.j.data || {};
      H.check(results, '建一张含 wf_match 的投递画布（走 applypilot 那一条执行路径）',
        mk.status === 200 && !!mkWf.id, 'http=' + mk.status + ' ' + brief(mk.j));
      if (mkWf.id) {
        await jf(BASE + '/api/ai/workflows/' + mkWf.id + '/run', { method: 'POST', headers: JH, body: '{}' });
        const run = await until(async () => {
          const r = await wfRuns(mkWf.id);
          const arr = r.runs || [];
          const x = arr[0];
          if (!x || !x.summary) return null;
          return String(x.summary).indexOf('无候选人配置') < 0 ? x : null;
        }, 20000);
        H.check(results, '存好档案后不重启，立即运行就过了「无候选人配置」那一关',
          !!run, run ? ('status=' + run.status + ' summary=' + String(run.summary).slice(0, 90)) : 'summary 仍是「无候选人配置」（每轮现读没接上）');
        H.check(results, '下一句缺什么照样点名（招聘源没配 → skipped，不假装投出去了）',
          !!run && String(run.summary || '').indexOf('招聘源') >= 0 && run.status === 'skipped',
          run ? brief(run) : 'n/a');
        const del = await jf(BASE + '/api/ai/workflows/' + mkWf.id, { method: 'DELETE' });
        H.check(results, '本节建的投递画布已删干净（不动既有那两条空状态判据）',
          del.status === 200, 'http=' + del.status + ' ' + brief(del.j));
      }


      // 13e) 缺键那半份契约留在最后验：PUT 的 body 里没有「姓名」这一格时，姓名照空覆盖（表单 owns
      // 自己那些格子），但下一次 GET 的缺项必须点名「姓名」——被抹掉的东西要看得见，不是静默毁档。
      const put3 = await jf(CAND, { method: 'PUT', headers: JH, body: JSON.stringify({ title: 'No name' }) });
      const got3 = await jf(CAND);
      const g3 = got3.j.data || {};
      const miss3 = g3.missing || [];
      H.check(results, 'body 缺姓名那一格 → 姓名按空覆盖，且 GET 缺项点名「姓名」',
        put3.status === 200 && String((g3.candidate || {}).name || '') === '' &&
        miss3.indexOf('姓名') >= 0, 'name=' + JSON.stringify((g3.candidate || {}).name) + ' missing=' + brief(miss3));
      // 补一次全的保存：缺项横幅必须跟着清空（它不是单向门）。
      const put4 = await jf(CAND, { method: 'PUT', headers: JH, body: JSON.stringify({ name: 'zhang san' }) });
      const got4 = await jf(CAND);
      const g4 = got4.j.data || {};
      H.check(results, '补回姓名后再读，缺项里的「姓名」撤掉',
        put4.status === 200 && (g4.candidate || {}).name === 'zhang san' &&
        (g4.missing || []).indexOf('姓名') < 0,
        'name=' + String((g4.candidate || {}).name) + ' missing=' + brief(g4.missing || []));


      // ── 14) 招聘源整链（第 15 轮 B 族：boards.json 从此有了写侧，且这条链第一次真跑到审核队列）──
      //
      // 这一段要证的不是「接口回 200」，而是用户那句：配好一家公开看板之后，这一轮真的抓到职位、
      // 审核队列里真的长出待审记录。四件事各钉一面：
      //   · 三句话互不串门：文件不在（configured:false）／提交里有条不行（400 点名第几条，且整批一条都没落盘）／
      //     文件在却读不出来（500 + 病因，界面上也不是那句「没配」）；
      //   · 「单看板上限」是被量出来的：假看板回 6 条，那一行填 4，试抓与本轮抓取都只认 4；
      //   · 试抓不通时上屏的是站点自己的原话（GET … -> 404），不是「失败」两个字；
      //   · 界面上那一行与那一列读数，和 GET 回包、和盘上那份是同一份数据。
      const BOARD_BASE = process.env.MOWEN_E2E_BOARD_BASE || '';
      const DATA_ROOT = process.env.MOWEN_E2E_ROOT || '';
      const BOARDS = BASE + '/api/ai/workflows/boards';
      // boards.json 的落点是 <数据根>/applypilot/boards.json（web/factory.go 那一格，被
      // common/rootlayout.go 的一级清单围栏钉着）。这里按同一形状拼路径，只为最后那一刀。
      const BOARDS_PATH = DATA_ROOT ? path.join(DATA_ROOT, 'applypilot', 'boards.json') : '';
      const brdRow = { type: 'greenhouse', token: 'acme', base_url: BOARD_BASE + '/acme', limit: 4 };

      const bd0 = await jf(BOARDS);
      H.check(results, '空白数据根 GET /boards 回 configured:false（真的没配，不是报错）',
        bd0.status === 200 && bd0.j.data && bd0.j.data.configured === false, brief(bd0.j));

      const bdEmpty = await jf(BOARDS, { method: 'PUT', headers: JH, body: '' });
      H.check(results, 'PUT 空体回 400 BOARDS_BAD_BODY（空体不等于「关掉所有源」，那要显式发 []）',
        bdEmpty.status === 400 && bdEmpty.j.code === 'BOARDS_BAD_BODY',
        'http=' + bdEmpty.status + ' ' + brief(bdEmpty.j));

      const bdMany = await jf(BOARDS, { method: 'PUT', headers: JH, body: JSON.stringify(new Array(21).fill(brdRow)) });
      H.check(results, 'PUT 21 条回 400 BOARDS_TOO_MANY 并把上限说出来',
        bdMany.status === 400 && bdMany.j.code === 'BOARDS_TOO_MANY' &&
        String(bdMany.j.message || '').indexOf('20') >= 0, 'http=' + bdMany.status + ' ' + brief(bdMany.j));

      const bdBadRow = await jf(BOARDS, {
        method: 'PUT', headers: JH,
        body: JSON.stringify([brdRow, { type: 'workday', token: 'x', base_url: '', limit: 0 }])
      });
      H.check(results, '提交里第二条类型不认识 → 400 点名「第 2 条」并列出那三家',
        bdBadRow.status === 400 && bdBadRow.j.code === 'BOARDS_BAD_ROW' &&
        String(bdBadRow.j.message || '').indexOf('第 2 条') >= 0 &&
        String(bdBadRow.j.message || '').indexOf('greenhouse') >= 0,
        'http=' + bdBadRow.status + ' ' + brief(bdBadRow.j));
      const bdStill = await jf(BOARDS);
      H.check(results, '坏行那一批一条都没落盘（GET 照旧 configured:false，那句「整批不落盘」是真话）',
        bdStill.status === 200 && bdStill.j.data && bdStill.j.data.configured === false, brief(bdStill.j));

      const bdPut = await jf(BOARDS, { method: 'PUT', headers: JH, body: JSON.stringify([brdRow]) });
      const bpd = bdPut.j.data || {};
      H.check(results, 'PUT 一行指向假看板 → 200、configured:true、usable:1',
        bdPut.status === 200 && bpd.configured === true && bpd.usable === 1,
        'http=' + bdPut.status + ' ' + brief(bdPut.j));
      const hasBrdFile = !!BOARDS_PATH && fs.existsSync(BOARDS_PATH);
      H.check(results, '保存的那一行真落在 <数据根>/applypilot/boards.json（路径只有 factory 那一个出处）',
        hasBrdFile, 'path=' + BOARDS_PATH);
      const bdGet = await jf(BOARDS);
      const bgd = bdGet.j.data || {};
      const gRow = (bgd.boards || [])[0] || {};
      H.check(results, '不重启就 GET 得到那一行：四格逐字回来，limit 是 4 而不是被补成 50',
        bdGet.status === 200 && gRow.type === 'greenhouse' && gRow.token === 'acme' &&
        gRow.base_url === brdRow.base_url && gRow.limit === 4, brief(gRow));

      const pbGood = await jf(BOARDS + '/probe', { method: 'POST', headers: JH, body: JSON.stringify(brdRow) });
      H.check(results, '试抓真看板 → 取回 4 条（假看板给 6 条，上限那一格真把尾巴裁掉了）',
        pbGood.status === 200 && pbGood.j.data && pbGood.j.data.jobs === 4,
        'http=' + pbGood.status + ' ' + brief(pbGood.j));
      const pbDead = await jf(BOARDS + '/probe', {
        method: 'POST', headers: JH,
        body: JSON.stringify({ type: 'greenhouse', token: 'dead', base_url: BOARD_BASE + '/dead', limit: 5 })
      });
      H.check(results, '试抓敲到 404 → 502 且把站点原话与「已经取回 0 条」一起带回',
        pbDead.status === 502 && pbDead.j.code === 'BOARDS_PROBE_FAILED' &&
        String(pbDead.j.message || '').indexOf('404') >= 0 &&
        String(pbDead.j.message || '').indexOf('已经取回 0 条') >= 0,
        'http=' + pbDead.status + ' ' + brief(pbDead.j));
      const pbBad = await jf(BOARDS + '/probe', {
        method: 'POST', headers: JH, body: JSON.stringify({ type: 'workday', token: 'x' })
      });
      H.check(results, '试抓一条根本没法用的 → 400 点名那三家，一次请求都不许发出去',
        pbBad.status === 400 && pbBad.j.code === 'BOARDS_BAD_ROW' &&
        String(pbBad.j.message || '').indexOf('类型不认识') >= 0,
        'http=' + pbBad.status + ' ' + brief(pbBad.j));

      // 14b) 界面那半条：页签打得开、盘上那一行画得出来、行内「试抓」的读数落在同一行右侧。
      await page.click('#modalWorkflow .wf-tab[data-wftab="boards"]');
      const brdPane = await page.evaluate(() => {
        const p = document.querySelector('.wf-pane[data-wfpane="boards"]');
        return !!p && getComputedStyle(p).display !== 'none';
      });
      await page.click('#wfBoardsReload');
      const uiB = await until(async () => {
        const v = await page.evaluate(() => {
          const rows = document.querySelectorAll('#wfBoardsRows .wf-brd-row');
          const r = rows[0];
          const iss = document.getElementById('wfBoardsIssues');
          const g = (sel) => { const e = r && r.querySelector(sel); return e ? String(e.value || '') : ''; };
          return {
            n: rows.length,
            type: g('select'),
            token: g('.wf-brd-token'),
            limit: g('.wf-brd-limit'),
            base: g('.wf-brd-base'),
            status: (document.getElementById('wfBoardsStatus').textContent || '').trim(),
            issHidden: !iss || iss.hidden === true || (iss.innerText || '').trim() === ''
          };
        });
        // 「正在读取…」是按下重新读取那一刻同步写上去的，而上一轮画好的那一行还挂在屏上：
        // 只等「行画出来了」会读到那句中间态。这里等的是这一次读已经落了页，判定仍归下面那条。
        return v.n === 1 && v.token === 'acme' && v.status.indexOf('正在读取') < 0 ? v : null;
      }, 8000);
      H.check(results, '「招聘源」页签打得开（画布/求职档案/运行记录之外的第四格）',
        brdPane === true, 'brdPane=' + brdPane);
      H.check(results, '页签把盘上那一行画出来：类型/标识/上限/基址四格都来自 GET 回包',
        !!uiB && uiB.type === 'greenhouse' && uiB.limit === '4' && uiB.base === brdRow.base_url,
        brief(uiB || { timeout: true }));
      H.check(results, '状态行说得出真实形状（1 行、其中 1 行接得上），接不上横幅不显形',
        !!uiB && uiB.status.indexOf('1 行') >= 0 && uiB.status.indexOf('1 行接得上') >= 0 &&
        uiB.issHidden === true, brief(uiB || { timeout: true }));
      await page.click('#wfBoardsRows .wf-brd-row .wf-brd-probe-btn');
      const brdRead = await until(async () => {
        const t = await page.evaluate(() => {
          const e = document.querySelector('#wfBoardsRows .wf-brd-row .wf-brd-read');
          return e ? String(e.textContent || '') : '';
        });
        return t.indexOf('取回') >= 0 ? t : null;
      }, 8000);
      H.check(results, '行内那枚「试抓」把读数画在同一行右侧（取回 4 条）',
        !!brdRead && brdRead.indexOf('4') >= 0, 'read=' + brdRead);

      // 14c) 终点：档案给全 → 含 wf_match 的画布跑一轮 → 摘要出现「抓取 4」，审核队列长出待审记录。
      // 阈值刻意压到 0.05：greenhouse 那份形状不带硬性技能也不带薪资（见 boards.go 顶部的契约注释），
      // 分数只能靠地点/标题/薪资三档加关键词相似度，实测在 0.15 上下。按 0.6 卡会把「链没跑通」
      // 与「分数不够」混成同一句红，而这一节要证的是前者。
      const candFull = {
        name: 'zhang san', email: 'zs@example.com', phone: '13800000000', location: 'Shanghai',
        title: 'Go engineer', years_exp: 6, skills: ['Go', 'PostgreSQL'],
        preferences: {
          target_roles: ['Go backend'], locations: ['Shanghai'], exclude_words: [],
          remote_ok: true, min_salary: 0, min_score: 0.05, max_per_company: 0, max_per_round: 0
        }
      };
      const putFull = await jf(CAND, { method: 'PUT', headers: JH, body: JSON.stringify(candFull) });
      const fullId = ((putFull.j.data || {}).candidate || {}).id || '';
      H.check(results, '给全档案且沿用同一个 id（换 id 等于另建一个人，库里那些投递记录会挂在旧人身上）',
        putFull.status === 200 && !!fullId && fullId === (pd.candidate || {}).id,
        'id=' + fullId + ' want=' + ((pd.candidate || {}).id || ''));

      const mk2 = await jf(BASE + '/api/ai/workflows', {
        method: 'POST', headers: JH,
        body: JSON.stringify({ name: 'e2e-boards', trigger: 'manual',
          graph: { nodes: [{ id: 'n_match2', type: 'wf_match', name: '匹配评分' }], edges: [] } })
      });
      const wf2 = mk2.j.data || {};
      H.check(results, '建第二张含 wf_match 的画布（这一次招聘源是配好的）',
        mk2.status === 200 && !!wf2.id, 'http=' + mk2.status + ' ' + brief(mk2.j));
      if (wf2.id) {
        await jf(BASE + '/api/ai/workflows/' + wf2.id + '/run', { method: 'POST', headers: JH, body: '{}' });
        const run2 = await until(async () => {
          const r = await wfRuns(wf2.id);
          const x = (r.runs || [])[0];
          return x && String(x.summary || '').indexOf('抓取') >= 0 ? x : null;
        }, 25000);
        H.check(results, '这一轮真的抓到职位：摘要出现「抓取 4」且整轮不是 skipped',
          !!run2 && String(run2.summary).indexOf('抓取 4') >= 0 && run2.status === 'ok',
          run2 ? brief(run2) : '没等到含「抓取」的摘要');
        const q = await jf(BASE + '/api/ai/workflows/applications?status=pending&limit=50');
        const qd = q.j.data || {};
        const recs = qd.applications || [];
        const one = recs[0] || {};
        H.check(results, '整条链第一次跑到终点：审核队列长出待审记录（而不是「投递成功」那句假话）',
          q.status === 200 && (qd.total || 0) >= 1 && recs.length >= 1, brief(qd));
        H.check(results, '那条待审记录挂得住：属于这份档案、带职位快照、理由写的是「待人工确认」',
          one.candidateId === fullId && !!one.job &&
          String(one.notes || '').indexOf('待人工确认') >= 0,
          JSON.stringify({ cid: one.candidateId, want: fullId, job: !!one.job,
            notes: String(one.notes || '').slice(0, 60) }));

        // 14d) 最后一刀：把盘上那份写坏。这一档必须与前两档各说各话——「文件在、读不出来」
        // 不是「未配置招聘源」，否则用户的下一步是新建一份，而该修的是那一行字。
        if (hasBrdFile) {
          fs.writeFileSync(BOARDS_PATH, '{ 这一行不是合法的 boards.json', 'utf8');
          const bd500 = await jf(BOARDS);
          H.check(results, '文件在却读不出来 → GET 500 BOARDS_LOAD_FAILED + 病因（不并回那句「没配」）',
            bd500.status === 500 && bd500.j.code === 'BOARDS_LOAD_FAILED' &&
            String(bd500.j.message || '').indexOf('boards.json') >= 0,
            'http=' + bd500.status + ' ' + brief(bd500.j));
          boards500Base = h.errors.length;
          await page.click('#wfBoardsReload');
          const uiBad = await until(async () => {
            const v = await page.evaluate(() => ({
              status: (document.getElementById('wfBoardsStatus').textContent || '').trim(),
              n: document.querySelectorAll('#wfBoardsRows .wf-brd-row').length
            }));
            return v.status.indexOf('读不出来') >= 0 ? v : null;
          }, 8000);
          H.check(results, '界面上那一格也说「读不出来」而不是「没配」，并把屏上旧读数清空',
            !!uiBad && uiBad.n === 0 && uiBad.status.indexOf('没配') < 0, brief(uiBad || { timeout: true }));
          await jf(BASE + '/api/ai/workflows/' + wf2.id + '/run', { method: 'POST', headers: JH, body: '{}' });
          const run3 = await until(async () => {
            const r = await wfRuns(wf2.id);
            const x = (r.runs || [])[0];
            return x && String(x.summary || '').indexOf('招聘源不能用') >= 0 ? x : null;
          }, 25000);
          H.check(results, '坏文件那一轮说的是「招聘源不能用」，且整轮跳过不假装投出去了',
            !!run3 && run3.status === 'skipped' && String(run3.summary).indexOf('未配置招聘源') < 0,
            run3 ? brief(run3) : '没等到那句「招聘源不能用」');
          // 收尾：这份坏文件只属于本节，删掉它，别让后面那两条「列表为空」的判读到一份坏配置。
          fs.unlinkSync(BOARDS_PATH);
        }

        const del2 = await jf(BASE + '/api/ai/workflows/' + wf2.id, { method: 'DELETE' });
        H.check(results, '本节建的投递画布已删干净（不动末尾那两条列表/空状态判据）',
          del2.status === 200, 'http=' + del2.status + ' ' + brief(del2.j));
      }


      // ── 15) 端到端投递（第 17 轮 P-3：第一次跑到「站点真的收到了」）──
      //
      // 前面十四节到「审核队列长出 pending」就断了——批准那一步、以及批准之后真起浏览器填表单，
      // 全仓库一条外部判据都没有（历史事实：grep 整目录没有一处调过 /applications/:id/approve）。
      // 这一段补最后两环，并且刻意不拿 applied 当终点：applied 只证明我们点到了确认页，
      // 假看板那份收件回执才证明字段与简历真的进了站点表单。回执按字节数比，
      // 因为「带了个文件名、正文是空的」在页面上同样能读到一句 Thank you。
      const RESUME_FILE = ed.resumePath ? String(ed.resumePath) : '';
      const resSize = (RESUME_FILE && fs.existsSync(RESUME_FILE)) ? fs.statSync(RESUME_FILE).size : -1;
      H.check(results, '档案里那份原件此刻还在盘上（批准轮上传的就是它，不是正文抄本）',
        resSize > 0, 'resumePath=' + RESUME_FILE + ' size=' + resSize);

      const atsApplied = async () => {
        const r = await fetch(BOARD_BASE + '/__applied');
        const j = await r.json();
        return j.received || [];
      };
      const appById = async (id) => {
        const q = await jf(BASE + '/api/ai/workflows/applications?status=all&limit=200');
        const arr = (q.j.data || {}).applications || [];
        return arr.find((x) => x.id === id) || null;
      };

      await page.click('#modalWorkflow .wf-tab[data-wftab="runs"]');
      // 页签那一条只切显形、不重读（wfSwitchTab 只给 profile/boards 现读），所以按用户那一枚「刷新」：
      // 它走 wfLoadRuns → wfLoadReviews，队列这才吃到 14c 那一轮长出来的待审记录。
      await page.click('#wfRefreshRuns');
      const pendingRows = await until(async () => {
        const ids = await page.evaluate(() => Array.from(
          document.querySelectorAll('#wfReviews .wf-review-item'))
          .filter((r) => !!r.querySelector('[data-wfact="approve"]'))
          .map((r) => r.getAttribute('data-appid')));
        return ids.length ? ids : null;
      }, 15000);
      const APP_ID = (pendingRows || [''])[0];
      H.check(results, '「运行记录」页签把待操作的记录连同「通过并投递」一起画出来',
        !!pendingRows && pendingRows.length >= 1, JSON.stringify(pendingRows || { timeout: true }));

      // 15a) 反证先走：确认框里点「取消」，一条申请都不许发出去（这一刀先把「弹层=已提交」钉死）。
      await page.click('#wfReviews .wf-review-item[data-appid="' + APP_ID + '"] [data-wfact="approve"]');
      await page.waitForSelector('body > .modal.dialog-overlay .modal-foot .btn.ghost',
        { state: 'visible', timeout: 5000 });
      await page.click('body > .modal.dialog-overlay .modal-foot .btn.ghost');
      // 弹层撤掉后那一行必须原样还在、按钮还能点：动作键被 disabled 顶掉过（点下去没弹层也算丢单）。
      const stillThere = await page.evaluate((id) => {
        const r = document.querySelector('#wfReviews .wf-review-item[data-appid="' + id + '"]');
        const b = r && r.querySelector('[data-wfact="approve"]');
        return !!b && b.disabled === false;
      }, APP_ID);
      const afterCancel = await atsApplied();
      const stCancel = await appById(APP_ID);
      H.check(results, '确认框点「取消」→ 一行没弹掉、按钮还能点、状态没动、站点一条都没收到',
        stillThere === true && afterCancel.length === 0 && !!stCancel && stCancel.status === 'pending',
        'stillThere=' + stillThere + ' received=' + afterCancel.length +
        ' status=' + ((stCancel || {}).status || 'n/a'));

      // 15b) 终点：这一次点「确定」——服务端起真浏览器填那张表，站点回执与库里的读数必须同时到位。
      await page.click('#wfReviews .wf-review-item[data-appid="' + APP_ID + '"] [data-wfact="approve"]');
      await page.waitForSelector('body > .modal.dialog-overlay .modal-foot .btn.primary',
        { state: 'visible', timeout: 5000 });
      await page.click('body > .modal.dialog-overlay .modal-foot .btn.primary');
      // 真投递 = 起一枚 headless Chrome + 打开表单 + 填四格 + 传简历 + 提交并读确认页，
      // 慢在浏览器启动那几秒，给 90s；到点还读不到 applied 就是真失败，不是等待不够。
      const got = await until(async () => {
        const x = await appById(APP_ID);
        return x && x.status !== 'pending' ? x : null;
      }, 90000);
      H.check(results, '点「确定」之后这一条真的走到 applied（不是停在 needs_human 那句「浏览器没装配」）',
        !!got && got.status === 'applied',
        got ? ('status=' + got.status + ' notes=' + String(got.notes || '').slice(0, 120)) : '90s 内状态没离开 pending');

      const recs = await until(async () => {
        const a = await atsApplied();
        return a.length ? a : null;
      }, 10000);
      const rec = (recs || [])[0] || {};
      const f = rec.fields || {};
      const up = (rec.files || {}).resume || {};
      H.check(results, '站点真的收到了一份申请（回执 1 条，落在被批准的那个职位上）',
        !!recs && recs.length === 1 && rec.jobId >= 9001,
        'n=' + ((recs || []).length) + ' jobId=' + rec.jobId);
      H.check(results, '填进去的四格逐字到了站点手里（姓名拆两格、邮箱、电话）',
        f.first_name === 'zhang' && f.last_name === 'san' &&
        f.email === 'zs@example.com' && f.phone === '13800000000', JSON.stringify(f));
      H.check(results, '上传的是档案里那份原件：文件名与字节数都对得上（正文抄本不算）',
        String(up.filename || '').indexOf('up_') === 0 && up.bytes === resSize,
        'filename=' + up.filename + ' bytes=' + up.bytes + ' want=' + resSize);
      H.check(results, '上传内容就是那份简历的开头（不是只挂了个文件名）',
        String(up.head || '').indexOf('zhang san') >= 0, 'head=' + String(up.head || '').slice(0, 60));

      // 15c) 另一条走「跳过」：只转 rejected，一次投递都不许发出去（跳过与通过是两条腿，别并成一条）。
      const restRows = await until(async () => {
        const ids = await page.evaluate(() => Array.from(
          document.querySelectorAll('#wfReviews .wf-review-item'))
          .filter((r) => !!r.querySelector('[data-wfact="skip"]'))
          .map((r) => r.getAttribute('data-appid')));
        return ids.length ? ids : null;
      }, 15000);
      const SKIP_ID = (restRows || [''])[0];
      if (SKIP_ID) {
        await page.click('#wfReviews .wf-review-item[data-appid="' + SKIP_ID + '"] [data-wfact="skip"]');
        await page.waitForSelector('body > .modal.dialog-overlay .modal-foot .btn.primary',
          { state: 'visible', timeout: 5000 });
        await page.click('body > .modal.dialog-overlay .modal-foot .btn.primary');
        const skipped = await until(async () => {
          const x = await appById(SKIP_ID);
          return x && x.status === 'rejected' ? x : null;
        }, 15000);
        const recsAfterSkip = await atsApplied();
        H.check(results, '「跳过」只转 rejected，站点那侧一条都没多（跳过与通过不许并成一条腿）',
          !!skipped && recsAfterSkip.length === 1,
          'status=' + ((skipped || {}).status || 'n/a') + ' received=' + recsAfterSkip.length);
      } else {
        H.check(results, '「跳过」只转 rejected，站点那侧一条都没多（跳过与通过不许并成一条腿）',
          false, '队列里没有第二行可跳：前面那几节的记录被吞了');
      }

      // ── 12) 删除 ──
      await page.click('#wfDelete');
      // 删除走页内确认框（confirmDialog 造的 .modal.dialog-overlay），不是原生 confirm ⇒ 只 accept
      // 原生对话框不够，必须再点那一枚「确定」，DELETE 才真的发出。
      await page.waitForSelector('body > .modal.dialog-overlay .modal-foot .btn.primary',
        { state: 'visible', timeout: 5000 });
      await page.click('body > .modal.dialog-overlay .modal-foot .btn.primary');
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

    // ── 16) 「自动投递简历」那一支走完界面侧三步（第 18 轮 Q-1/Q-2/Q-3 的可见证据）──
    //
    // 钉的还是用户需求原话的前三段，但落点换了形：「新建先问类型 → 一张 12 格基本信息窗 → 确定后铺画布」
    // 整族没了，「＋ 新建」直接把「简历 + 招聘源」铺在右栏（2026-11-04 裁定）。于是这一节判的是——
    //   a) 铺出来就是两枚节点、一条连线，招聘源那枚带输出接口，角标当场说「未生成」，且此刻还没落库；
    //   b) 双击各能填 / 能上传（简历那枚给文件口，招聘源那枚给四格录入 + 触发策略三格）；
    //   c) 招聘源那枚的输出接口右击拿得到「生成工作流」。
    // 旧窗里「名字空着点确定不许落库」那一条腿挪到第 6 节（现在拦它的是「保存」，不是窗体的确定）。
    // 刻意不真点那一枚去起生成：那要把这一轮派给员工的 agentloop 跑十几秒，且成败取决于模型回话，
    // 「生成 → 落库 → 回放 → 站点收到」整条链归第 17 节（带假 BOSS 站那一支）。
    const btBefore = ((await wfList()).workflows || []).length;
    await page.click('#wfNewWf');
    await page.waitForTimeout(300);
    const btCanvas = await page.evaluate(() => {
      const cards = Array.from(document.querySelectorAll('#wfCanvas .rf-cnode'));
      const src = cards.filter((c) => c.getAttribute('data-node-type') === 'wf_source')[0];
      return {
        overlays: document.querySelectorAll('body > .modal.dialog-overlay').length,
        types: cards.map((c) => c.getAttribute('data-node-type')).join(','),
        edges: document.querySelectorAll('#wfCanvas .wf-cv-edge').length,
        ports: src ? src.querySelectorAll('.rf-cport').length : -1,
        outPort: !!src && !!src.querySelector('.rf-cport.rf-out'),
        badge: src ? ((src.querySelector('.wf-flow-badge') || {}).textContent || '').trim() : '',
        badgeCls: src ? ((src.querySelector('.wf-flow-badge') || {}).className || '') : '',
        name: (document.getElementById('wfName') || {}).value || '',
        editShown: !document.getElementById('wfEdit').hidden
      };
    });
    const btAfterNew = ((await wfList()).workflows || []).length;
    H.check(results, '「＋ 新建」当场铺两枚节点：简历 → 招聘源一条连线，不弹浮窗、不落库、编辑器已开',
      btCanvas.overlays === 0 && btCanvas.editShown && btCanvas.types === 'wf_resume,wf_source'
        && btCanvas.edges === 1 && btCanvas.name === '' && btAfterNew === btBefore,
      JSON.stringify(btCanvas) + ' 列表 ' + btBefore + '→' + btAfterNew);
    H.check(results, '招聘源那枚卡片带右侧那枚输出接口（.rf-cport.rf-out），角标当场画「未生成」',
      btCanvas.outPort && btCanvas.ports === 2 && btCanvas.badge === '未生成'
        && btCanvas.badgeCls.indexOf('none') >= 0, JSON.stringify(btCanvas));

    // 档案基线：这一节两个落点都照它比对——节点级上传要证「合并不是抹档」，收尾要把 max_per_round
    // 复原成本节开始盘上那个数（§17 的投递闸门读的就是档案里这一格，别替它改题）。
    const CAND16 = BASE + '/api/ai/workflows/candidate';
    const btArc0 = ((await getJson(CAND16)).candidate) || {};
    const CAP16 = Number((btArc0.preferences || {}).max_per_round) || 0;

    // 双击两枚节点：简历那枚给上传口——基本信息窗删掉后（2026-11-04 裁定），节点级「读取并生成」
    // 是画布上唯一的档案写入路径，此前整条链零覆盖，这一节把它接回真链路；
    // 招聘源那枚给四格录入 + 触发策略三格（口径②：「还没生成」要说得出下一步）。
    await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_resume"]');
    const btResumePop = await page.evaluate(() => ({
      file: !!document.getElementById('wfNodeResumeFile'),
      go: !!document.getElementById('wfNodeResumeGo'),
      cand: (document.getElementById('wfNodeCandRow') || {}).textContent || ''
    }));
    H.check(results, '双击「简历」：属性窗里就是那枚上传口，且盘上那份档案现读上来',
      btResumePop.file && btResumePop.go && btResumePop.cand.length > 0, JSON.stringify(btResumePop));
    // 上传的是 node 自己写进临时目录的一份 .md（只有脚本自己读得到绝对路径；界面上那枚文件口
    // 收的是浏览器给出的同一份文件）。判据取盘上那份档案：换掉的只许是原件那一格——
    // wfBootPutCandidate 在窗格全空（#wfBt* 整族没了）时逐格回带 base.*，id 与姓名与上限都得原样在。
    const fsB5 = require('fs');
    const osB5 = require('os');
    const RES16 = path.join(osB5.tmpdir(), 'e2e-node-resume-16.md');
    fsB5.writeFileSync(RES16, '# zhang san\nGo engineer, 6 years. Email zs@example.com, phone 13800000000.\n', 'utf8');
    await page.setInputFiles('#wfNodeResumeFile', RES16);
    await page.click('#wfNodeResumeGo');
    const btArcUp = await until(async () => {
      const c = ((await getJson(CAND16)).candidate) || {};
      return (c.resume_path && c.resume_path !== (btArc0.resume_path || '')) ? c : null;
    }, 60000);
    H.check(results, '节点级「读取并生成」真的落盘：换掉的那一格是简历原件，id、姓名与单轮上限一格没被抹掉（合并不是直发覆盖）',
      !!btArcUp && btArcUp.id === btArc0.id && btArcUp.name === 'zhang san' &&
      Number((btArcUp.preferences || {}).max_per_round) === CAP16 &&
      String(btArcUp.resume_path || '').indexOf('uploads') >= 0,
      btArcUp ? ('换后 resume_path=' + String(btArcUp.resume_path).slice(0, 90) + ' id=' + btArcUp.id)
        : '60s 内盘上那份的原件没换过（提取或合并 PUT 没走通）');
    await page.click('#wfNodePopCancel');
    await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
    const btSourcePop = await page.evaluate(() => {
      const q = (id) => (document.getElementById(id) || {}).value;
      const line = document.querySelector('.wf-flow-line');
      return {
        site: q('wfNodeSite'), url: q('wfNodeUrl'), key: q('wfNodeKey'), city: q('wfNodeCity'),
        line: line ? (line.textContent || '').trim() : '',
        lineCls: line ? line.className : '',
        hasSel: !!document.getElementById('wfTrigSel'), hasCron: !!document.getElementById('wfCron'),
        trig: (document.getElementById('wfTrigSel') || {}).value,
        iv: q('wfIntervalSec'),
        wrapShown: !!document.getElementById('wfAutoWrap') && document.getElementById('wfAutoWrap').style.display !== 'none'
      };
    });
    H.check(results, '双击「招聘源」：四格录入全是空的——内联新建没有基本信息窗可回填（2026-11-04 裁定整窗删除），节点 config 那份空串才是真相',
      btSourcePop.site === '' && btSourcePop.url === '' && btSourcePop.key === '' && btSourcePop.city === '',
      JSON.stringify(btSourcePop));
    H.check(results, '属性窗那一行状态读数说的是「还没生成」并给出下一步（右击输出接口）',
      btSourcePop.line.indexOf('还没生成') >= 0 && btSourcePop.line.indexOf('输出接口') >= 0
        && btSourcePop.lineCls.indexOf('none') >= 0, JSON.stringify(btSourcePop));
    H.check(results, '双击「招聘源」：触发策略那三格就在这枚节点上看得见，新建起点是 manual、间隔格摆着 300 而自动那一格收起（旧窗顺手交的 auto + 3600 没了）',
      btSourcePop.hasSel && btSourcePop.hasCron && btSourcePop.trig === 'manual'
        && btSourcePop.iv === '300' && btSourcePop.wrapShown === false,
      JSON.stringify(btSourcePop));
    // 「改得了」要真接上监听：切到自动，间隔区必须自己展开（只画框不接监听会得到一个不动的空框）；
    // 切回手动再收起。新建的起点与旧窗相反（manual 而非 auto），所以这一腿的方向跟着反过来。
    // 这一段只动内存里的 wfEdit，页面没有 PUT，库里那一行不会被这次点击改掉。
    const btTrigToggle = await page.evaluate(() => {
      const sel = document.getElementById('wfTrigSel');
      const wrap = document.getElementById('wfAutoWrap');
      if (!sel || !wrap) return { shown: false, iv: '', back: false };
      sel.value = 'auto';
      sel.dispatchEvent(new Event('change'));
      const shown = wrap.style.display !== 'none';
      const iv = (document.getElementById('wfIntervalSec') || {}).value;
      sel.value = 'manual';
      sel.dispatchEvent(new Event('change'));
      return { shown: shown, iv: iv, back: wrap.style.display === 'none' };
    });
    H.check(results, '切「自动触发」间隔区真的展开、那格摆着 300，切回手动又收起（监听接上了，不是空框）',
      btTrigToggle.shown === true && btTrigToggle.iv === '300' && btTrigToggle.back === true,
      JSON.stringify(btTrigToggle));
    // 四格逐字打进节点——故意带 www：产品没有任何域名规整（FlowInputFromNode 把这串逐字抄进
    // 序列行、漂移比对也逐字比），旧窗那句「www 已去掉」在新链路只能是「打进去什么样就什么样」。
    await page.fill('#wfNodeSite', 'www.zhipin.com');
    await page.fill('#wfNodeUrl', 'https://www.zhipin.com/web/geek/job?query=Go&city=101280600');
    await page.fill('#wfNodeKey', 'Go');
    await page.fill('#wfNodeCity', 'Shenzhen');
    await page.click('#wfNodePopCancel');

    // 右击的落点是截图里那枚输出接口本身（不是卡片任意处），所以指针放在 .rf-cport.rf-out 的中心。
    // 「每轮最多投几家」在新链路上只认档案那一份：闸门读 max_per_round（workflow/runner_siteflow.go），
    // 画布上那份 config.limit 全仓没有读者——属性窗再挂一枚输入框就是装饰品。两半都要钉：
    // 新建 + 节点上传这一路不许顺手写档案那一格（旧窗会：它把窗里的 7 直接落进 max_per_round，
    // 窗删掉后「这一格的唯一写者是档案页」才是当前形状）；属性窗那一行的数跟着档案走
    // （这里把档案改成 3、那一行必须变成 3）。
    const btCapArc = ((await getJson(CAND16)).candidate) || {};
    H.check(results, '「每轮最多投几家」只剩档案一个写者：新建到节点上传这一路一格没碰它（盘上照旧是第 14c 节留下的那个数）',
      Number((btCapArc.preferences || {}).max_per_round) === CAP16, JSON.stringify(btCapArc.preferences || {}));
    const btCapPut = (prefs) => fetch(CAND16, {
      method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({}, btCapArc, { preferences: prefs }))
    });
    await btCapPut(Object.assign({}, btCapArc.preferences || {}, { max_per_round: 3 }));
    await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
    const btCapPop = await until(async () => {
      const v = await page.evaluate(() => {
        const row = document.getElementById('wfNodeRoundCap');
        return {
          text: row ? (row.textContent || '').trim() : '',
          hasInput: !!document.getElementById('wfNodeLimit')
        };
      });
      return (v.text && v.text.indexOf('正在读') < 0) ? v : null;
    }, 8000);
    H.check(results, '双击「招聘源」：每轮上限那一行现读档案（档案改成 3 它就变 3），且没有第二枚没人读的输入框',
      !!btCapPop && !btCapPop.hasInput && btCapPop.text.indexOf('本轮上限：3 条') >= 0,
      JSON.stringify(btCapPop || { timeout: true }));
    await page.click('#wfNodePopCancel');
    // 收尾复原成本节开始盘上那个数（不是抄旧窗的 7）——§17 的闸门与逐枚点名读的都是档案这一格。
    await btCapPut(Object.assign({}, btCapArc.preferences || {}, { max_per_round: CAP16 }));

    // 新形状里「保存」才是落库那一步（窗没了，窗体的「确定」也随之没了）：名称填 #wfName、
    // 员工走绑定行 #wfWorker、点 #wfSave。空名称被拦那一腿已由第 6 节钉着，这里不重复打。
    await page.fill('#wfName', 'e2e-boot');
    const btOpt = await until(async () => {
      return page.evaluate((w) => Array.from(document.querySelectorAll('#wfWorker option'))
        .some((o) => o.value === w), WID);
    }, 15000);
    await page.selectOption('#wfWorker', WID);
    await page.click('#wfSave');
    const btWf = (await until(async () => {
      const arr = ((await wfList()).workflows || []).filter((t) => t.name === 'e2e-boot');
      return arr.length ? arr[0] : null;
    }, 15000)) || {};
    const btDetail = btWf && btWf.id ? await getJson(BASE + '/api/ai/workflows/' + btWf.id) : {};
    const btNodes = btDetail.nodes || [];
    const btRc = ((btNodes.filter((n) => n.type === 'wf_resume')[0] || {}).config) || {};
    const btSc = ((btNodes.filter((n) => n.type === 'wf_source')[0] || {}).config) || {};
    H.check(results, '保存把四格逐字落库（产品没有任何域名规整：打进去带 www，存下来就带 www——同一个站的两种写法各算两份，这正是漂移比对逐字比的依据）',
      btSc.site === 'www.zhipin.com'
        && btSc.url === 'https://www.zhipin.com/web/geek/job?query=Go&city=101280600'
        && btSc.keywords === 'Go' && btSc.city === 'Shenzhen', JSON.stringify(btSc));
    H.check(results, '简历节点只存档案引用（不存路径）：那份简历的单一真住在 candidate.json，引用正是上面节点级上传写进去的那一个',
      btOpt === true && !!btRc.candidateId && btRc.candidateId === ((btArcUp || {}).id || '') && !btRc.resumePath,
      JSON.stringify({ cfg: btRc, want: (btArcUp || {}).id, opt: btOpt }));
    H.check(results, '绑定行选的那个员工就是这条工作流绑定的员工（生成与回放都派给它）；新建默认 enabled + manual（旧窗交的那份 auto 没了）',
      btDetail.workerId === WID && btDetail.enabled === true && btDetail.trigger === 'manual',
      'worker=' + btDetail.workerId + ' enabled=' + btDetail.enabled + ' trigger=' + btDetail.trigger);

    const btPort = await page.evaluate(() => {
      const p = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .rf-cport.rf-out');
      if (!p) return null;
      const r = p.getBoundingClientRect();
      return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
    });
    if (btPort) await page.mouse.click(btPort.x, btPort.y, { button: 'right' });
    const btMenu = await page.evaluate(() => Array.from(document.querySelectorAll('.ui-ctx-item'))
      .map((i) => (i.getAttribute('data-ctx-act') || '') + '=' + (i.textContent || '').trim()).join(','));
    H.check(results, '右击那枚输出接口弹菜单：「生成工作流」+「查看这一份站点工作流」两条，第一条就是它',
      btMenu.indexOf('gen=生成工作流') >= 0 && btMenu.indexOf('detail=查看这一份站点工作流') >= 0, 'menu=' + btMenu);
    await page.evaluate(() => document.body.dispatchEvent(new MouseEvent('click', { bubbles: true })));

    // 收尾：这一节建的那条画布删掉，别留一条启用中的行给调度器（也留给最后那两条零噪音判据一个干净列表）。
    if (btWf.id) {
      const rm = await fetch(BASE + '/api/ai/workflows/' + btWf.id, { method: 'DELETE' });
      H.check(results, '本节建的两节点画布已删干净（不留一条启用中的行给调度器）',
        rm.status === 200, 'http=' + rm.status);
    } else {
      H.check(results, '本节建的两节点画布已删干净（不留一条启用中的行给调度器）',
        false, '按名字 e2e-boot 没找到那条：#wfSave 那一步没落库');
    }

    // ── 17) 生成 → 落库 → 回放 → 站点两次收到（第 18 轮 Q-6：这条链第一次端到端跑通）──
    //
    // 钉的是需求里那两句：「右击图标点击生成工作流，此时后台调用 agentloop 根据具体网站生成自动化
    // 工作流」与「一个招聘源适配一个该操作成功的工作流」。两半都要外部判据，不看日志：
    //   · 生成那一路：假模型（e2e/fake_llm_browser.js）发的是真 browser_* 工具调用，经 tool/nuphus
    //     那 19 个工具落到常驻 Chrome 上，在本地假站（fake_board.js 的 /jobs/9001 那张申请表单）
    //     真的把投递走了一遍 ——「真的驱动了浏览器」的证据是站点当场多出一份收件回执；
    //   · 回放那一路：库里那份序列按原文重跑，站点再收到一份，且界面上「回放成功」的数当场涨 1。
    // 剧本是钉死的（不让模型自由发挥），于是这一节判的是「这条链通不通」，不是「模型聪不聪明」；
    // 后者要在真站上另测，本来就不属于出厂判据。
    {
      const fsx = require('fs');
      const BOARD17 = process.env.MOWEN_E2E_BOARD_BASE || '';
      const SB17 = 'http://127.0.0.1:' + (process.env.MOWEN_E2E_SBPORT || '8361');
      const RESUME17 = process.env.MOWEN_E2E_RESUME_NAME || 'resume-e2e.txt';
      const JOB17 = BOARD17 + '/jobs/9001';
      const jf17 = async (url, opt) => {
        const r = await fetch(url, opt || {});
        let j = null;
        try { j = await r.json(); } catch (e) { j = null; }
        return { status: r.status, j: j || {} };
      };
      const long = (o) => JSON.stringify(o).slice(0, 900);
      // applied17 直接问假站「收到过哪几份」：这是本节唯一的站外证据，与库里那行读数分两头对。
      const applied17 = async () => {
        const r = await fetch(BOARD17 + '/__applied');
        const j = await r.json();
        return j.received || [];
      };

      // 17a) 夹具：简历写进第二名员工的工作目录。
      // browser_upload 的 file_path 是相对「该员工的工作目录」解析的
      // （web/applypilot_step_runner.go 的 stepContext → resolveToolExecuteWorkdir），
      // 生成与回放两条路都按这一枚目录算，所以夹具只写这一处、剧本里只写这一个文件名。
      const dir17 = await jf17(BASE + '/api/ai/workers/' + WID2 + '/files?path=.');
      const wd2 = (dir17.j.data || {}).workingDir || '';
      if (!wd2 || !fsx.existsSync(wd2)) {
        console.error('第 17 节拿不到第二名员工的工作目录，整节无法进行：' + long(dir17.j));
        process.exitCode = 2;
        return;
      }
      const RESUME_TEXT17 = 'zhang san\nGo engineer, 6 years. Email zs@example.com, phone 13800000000.\n';
      fsx.writeFileSync(path.join(wd2, RESUME17), RESUME_TEXT17, 'utf8');
      const resumeBytes17 = Buffer.byteLength(RESUME_TEXT17, 'utf8');

      // 17b) 按新形状走界面建这条画布（2026-11-04 裁定：类型 picker 与基本信息窗都删了，
      // 「新建」直接落两节点内联画布）——入口网址这格改由双击招聘源节点进属性窗填。
      // site 打进 '127.0.0.1'（假站主机）：产品对这四格逐字存逐字比——FlowInputFromNode
      // （site_flow_gen.go）把节点 config 原样抄进序列行，SiteFlowTargetDrift（runner_siteflow.go）
      // 拿节点与库里那行比同一串的 site/url——填什么存什么，绝不会被规整成别的写法；
      // 17o 那段「同一站两枚」的比对基准就是这里存下的 config.site（SITE17o），非空即可。
      await page.click('#wfNewWf');
      await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_source"]',
        { state: 'visible', timeout: 5000 });
      await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
      await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
      await page.fill('#wfNodeSite', '127.0.0.1');
      await page.fill('#wfNodeUrl', JOB17);
      await page.fill('#wfNodeKey', 'Go');
      await page.fill('#wfNodeCity', 'Shanghai');
      await page.click('#wfNodePopCancel');
      await page.fill('#wfName', 'e2e-siteflow');
      const opt17 = await until(async () => {
        return page.evaluate((w) => Array.from(document.querySelectorAll('#wfWorker option'))
          .some((o) => o.value === w), WID2);
      }, 15000);
      await page.selectOption('#wfWorker', WID2);
      await page.click('#wfSave');
      const wf17 = await until(async () => {
        const arr = ((await wfList()).workflows || []).filter((t) => t.name === 'e2e-siteflow');
        return arr.length ? arr[0] : null;
      }, 20000);
      H.check(results, '两节点画布经界面建好并落库（本节后面按这条 id 生成与回放）',
        !!wf17 && !!wf17.id && opt17 === true, long(wf17 || { timeout: true }));
      const d17 = wf17 && wf17.id ? await wfDetail(wf17.id) : {};
      const src17 = (d17.nodes || []).filter((n) => n.type === 'wf_source')[0] || {};
      const nid17 = src17.id || '';
      H.check(results, '招聘源节点存下的入口网址就是假站那张表单页，绑的员工是这一节新建的那名（生成轮派给他）',
        nid17 !== '' && (src17.config || {}).url === JOB17 && d17.workerId === WID2,
        'node=' + nid17 + ' cfg=' + long(src17.config) + ' worker=' + d17.workerId);

      // 起点：站点此刻只该有第 15 节那一份收件。本节的两份必须是自己挣出来的，不是盘上带来的。
      const n0 = (await applied17()).length;
      H.check(results, '进入本节时站点只有第 15 节那一份收件（后面两份要靠自己挣）',
        n0 === 1, 'received=' + n0);

      // 17c) 右击那枚输出接口 → 点「生成工作流」。落点仍按截图里那枚接口本身，不是卡片任意处。
      const port17 = await page.evaluate(() => {
        const p = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .rf-cport.rf-out');
        if (!p) return null;
        const r = p.getBoundingClientRect();
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
      });
      H.check(results, '右击的落点（招聘源卡片右侧那枚输出接口）在这一节还画得出来', !!port17, JSON.stringify(port17));
      if (port17) await page.mouse.click(port17.x, port17.y, { button: 'right' });
      await page.waitForSelector('.ui-ctx-item[data-ctx-act="gen"]', { state: 'visible', timeout: 5000 });
      await page.click('.ui-ctx-item[data-ctx-act="gen"]');

      // 17d) 等生成收尾：真 Chrome 冷启动那几十秒要容得下，落不成 ready 就把库里那句病因原样贴出来。
      const FLOW17 = BASE + '/api/ai/workflows/' + (wf17 || {}).id + '/nodes/' + nid17 + '/site-flow';
      const gen17 = await until(async () => {
        const q = await jf17(FLOW17);
        const f = q.j.data || {};
        return (f.status === 'ready' || f.status === 'failed') ? f : null;
      }, 180000, 2000);
      H.check(results, '右击「生成工作流」之后 agentloop 那一轮真的跑完并置成 ready（不是 failed、也不是一直 generating）',
        !!gen17 && gen17.status === 'ready',
        gen17 ? ('status=' + gen17.status + ' cause=' + String(gen17.cause || '').slice(0, 300))
          : '180s 内那一行没落定（多半是 Chrome 没起来或生成轮没收尾）');

      // 17e) 库里那份序列逐字对味。args 是 map，Go 侧序列化出来的键序不保证，所以按「键=值」排序后再比
      // （比的仍是同一份契约：工具名、这一步说明、参数三样）。
      const norm17 = (arr) => (arr || []).map((s) => ({
        tool: s.tool,
        summary: s.summary,
        args: Object.keys(s.args || {}).sort().map((k) => k + '=' + String(s.args[k])).join('&')
      }));
      const plan17 = await (await fetch(SB17 + '/__plan')).json();
      const steps17 = (gen17 || {}).steps || [];
      H.check(results, '存进库里的那一份序列与剧本逐字相等（工具名/这一步/参数都不许在落库时变形）',
        JSON.stringify(norm17(steps17)) === JSON.stringify(norm17(plan17)),
        '存=' + long(steps17) + ' || 剧本=' + long(plan17));
      H.check(results, '那一份带着职位入口（jobUrl 取序列里最后一次 browser_navigate 的 url），且此刻还没回放（runCount=0）',
        (gen17 || {}).jobUrl === JOB17 && Number((gen17 || {}).runCount) === 0 &&
        Number((gen17 || {}).stepCount) === plan17.length,
        'jobUrl=' + (gen17 || {}).jobUrl + ' runCount=' + (gen17 || {}).runCount +
        ' stepCount=' + (gen17 || {}).stepCount + ' 剧本=' + plan17.length);

      // 17f) 生成那一次留下的回执：这一条判据把「模型只说了话、编了一份 JSON」和
      // 「真的用浏览器在站上走了一遍」分开——后者才会让站点多收一份。
      const afterGen = await until(async () => {
        const a = await applied17();
        return a.length >= n0 + 1 ? a : null;
      }, 20000);
      const g1 = (afterGen || [])[n0] || {};
      const g1f = g1.fields || {};
      const g1u = (g1.files || {}).resume || {};
      H.check(results, '「生成」这一路不是只说了话：站点在生成之后就多收到一份，且落在职位 9001 上',
        !!afterGen && afterGen.length === n0 + 1 && g1.jobId === 9001,
        'received=' + ((afterGen || []).length) + ' 起点=' + n0 + ' jobId=' + g1.jobId);
      H.check(results, '生成那一趟的表单是真填过的（四格逐字 + 简历按字节数算，不是只挂了个文件名）',
        g1f.first_name === 'zhang' && g1f.last_name === 'san' && g1f.email === 'zs@example.com' &&
        g1f.phone === '13800000000' && g1u.filename === RESUME17 && g1u.bytes === resumeBytes17,
        'fields=' + long(g1f) + ' resume=' + long(g1u) + ' want=' + resumeBytes17);

      // 17g) 界面上这一枚节点此刻该画「已验证 9 步」（生成轮结束后前端自己那 3 秒一轮的轮询会把它换上）。
      const badge17 = await until(async () => {
        const t = await page.evaluate(() => {
          const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
          return b ? { txt: (b.textContent || '').trim(), cls: b.className } : null;
        });
        return t && /已验证/.test(t.txt) ? t : null;
      }, 20000);
      H.check(results, '卡片角标从「未生成」换成「已验证 N 步」（用户看得见这一枚已经适配好了）',
        !!badge17 && badge17.txt === '已验证 ' + plan17.length + ' 步' && badge17.cls.indexOf(' ok') >= 0,
        long(badge17 || { timeout: true }));

      // 17h) 立即运行：这一轮不问模型、不抓职位列表，只把库里那份序列交给同一批工具重放。
      await page.click('#wfRunNow');
      const run17 = await until(async () => {
        const r = await wfRuns(wf17.id);
        const x = (r.runs || [])[0];
        return x && x.status !== 'running' ? x : null;
      }, 120000);
      const sum17 = String((run17 || {}).summary || '');
      H.check(results, '回放这一轮判 ok，摘要报「交出去 1 / 回放中途坏 0 / 本轮没轮到 0」',
        !!run17 && run17.status === 'ok' && run17.triggerReason === 'manual' &&
        sum17.indexOf('交出去 1 / 回放中途坏 0 / 本轮没轮到 0') >= 0,
        run17 ? ('status=' + run17.status + ' trig=' + run17.triggerReason + ' sum=' + sum17.slice(0, 300))
          : '120s 内没有这一轮的运行行');
      H.check(results, '摘要里带上站点最后一步给的回执原文（Thank you for applying 是站点说的，不是我们替它说的）',
        sum17.indexOf('Thank you for applying') >= 0, 'sum=' + sum17.slice(0, 400));

      // 17i) 终点：站点又收到一份，且这一份与生成那一份同形（同一枚序列重放出来的结果必须可复现）。
      const afterRun = await until(async () => {
        const a = await applied17();
        return a.length >= n0 + 2 ? a : null;
      }, 20000);
      const r2 = (afterRun || [])[n0 + 1] || {};
      const r2f = r2.fields || {};
      const r2u = (r2.files || {}).resume || {};
      H.check(results, '回放真的又投出去一份：站点收到第 ' + (n0 + 2) + ' 份，落在同一枚职位上',
        !!afterRun && afterRun.length === n0 + 2 && r2.jobId === 9001,
        'received=' + ((afterRun || []).length) + ' jobId=' + r2.jobId);
      H.check(results, '重放出来的那份与生成那一份逐字同形（四格、简历文件名与字节数都一样）',
        r2f.first_name === g1f.first_name && r2f.last_name === g1f.last_name &&
        r2f.email === g1f.email && r2f.phone === g1f.phone &&
        r2u.filename === g1u.filename && r2u.bytes === g1u.bytes &&
        String(r2u.head || '').indexOf('zhang san') >= 0,
        'fields=' + long(r2f) + ' resume=' + long(r2u));

      // 17j) 记账看得见：重新选中这条工作流（左树那一下会现读 site-flows），属性窗那一行要报「回放成功 1 次」。
      await page.click('#wfWfList .wf-tleaf[data-id="' + wf17.id + '"]');
      await page.waitForFunction(() => {
        const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
        return !!b && /已验证/.test(b.textContent || '');
      }, { timeout: 15000 });
      await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
      const line17 = await page.evaluate(() => {
        const l = document.querySelector('.wf-flow-line');
        return l ? { txt: (l.textContent || '').trim(), cls: l.className } : null;
      });
      H.check(results, '属性窗那一行报出「回放成功 1 次」（这份序列又被真跑通一次的账，界面看得见）',
        !!line17 && line17.txt.indexOf('已验证 ' + plan17.length + ' 步') >= 0 &&
        line17.txt.indexOf('回放成功 1 次') >= 0 && line17.cls.indexOf(' ok') >= 0,
        long(line17 || { timeout: true }));
      await page.click('#wfNodePopCancel');

      // 17l) 第 22 轮 N-9：改过指向的那一份旧序列不许再回放（差分两头各证一次）。
      //
      // 库里那一行照旧是 ready、界面上照旧显「已验证 N 步」——这一族唯一的坏法就是看不见，
      // 而它交出去的是用户没选的那枚申请。这一支走用户那条路（双击改网址 → 保存 → 立即运行），
      // 判据一头取站外那本账（假站收到的份数），一头取界面三处读数，不看日志。
      const DRIFT17 = JOB17 + '?e2e=drift';
      await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
      await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
      await page.fill('#wfNodeUrl', DRIFT17);
      await page.click('#wfNodePopCancel');
      await page.click('#wfSave');
      const badgeDrift = await until(async () => {
        const t = await page.evaluate(() => {
          const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
          if (!b) return null;
          return { txt: (b.textContent || '').trim(), cls: b.className, tip: b.getAttribute('title') || '' };
        });
        return t && t.txt.indexOf('指向待核对') >= 0 ? t : null;
      }, 20000);
      H.check(results, '保存之后角标立刻换档成「指向待核对」（不是继续显「已验证 N 步」）',
        !!badgeDrift && badgeDrift.cls.indexOf(' stale') >= 0 && badgeDrift.cls.indexOf(' ok') < 0,
        long(badgeDrift || { timeout: true }));
      H.check(results, '悬浮那一句点名是「入口网址」改的，并把新旧两个网址都摆出来（不是只说「待核对」）',
        !!badgeDrift && badgeDrift.tip.indexOf('入口网址') >= 0 &&
        badgeDrift.tip.indexOf(JOB17) >= 0 && badgeDrift.tip.indexOf(DRIFT17) >= 0,
        'tip=' + String((badgeDrift || {}).tip || '').slice(0, 400));

      // 属性窗那一行：三个读数（已验证 / 回放成功 / 职位入口）此刻必须一个都不报。
      await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
      const lineDrift = await page.evaluate(() => {
        const l = document.querySelector('.wf-flow-line');
        return l ? { txt: (l.textContent || '').trim(), cls: l.className } : null;
      });
      await page.click('#wfNodePopCancel');
      H.check(results, '属性窗那一行换成「指向已改」那一档，且不再报「已验证 ' + plan17.length + ' 步」那串读数',
        !!lineDrift && lineDrift.cls.indexOf(' stale') >= 0 &&
        lineDrift.txt.indexOf('指向已改') >= 0 && lineDrift.txt.indexOf('一步都不会回放') >= 0 &&
        lineDrift.txt.indexOf('已验证 ' + plan17.length + ' 步') < 0 &&
        lineDrift.txt.indexOf('回放成功') < 0,
        long(lineDrift || { timeout: true }));

      // 立即运行：这一轮一步都不该落到站上。判据取站外那本账，不取我们自己的摘要措辞。
      const beforeDriftRun = (await applied17()).length;
      await page.click('#wfRunNow');
      const runDrift = await until(async () => {
        const r = await wfRuns(wf17.id);
        const x = (r.runs || [])[0];
        return x && x.status !== 'running' && String(x.id) !== String((run17 || {}).id) ? x : null;
      }, 120000);
      const sumDrift = String((runDrift || {}).summary || '');
      H.check(results, '改过指向之后这一轮判 skipped：摘要点名「指向已改待重新生成 1」与「交出去 0」',
        !!runDrift && runDrift.status === 'skipped' &&
        sumDrift.indexOf('交出去 0') >= 0 && sumDrift.indexOf('指向已改待重新生成 1') >= 0 &&
        sumDrift.indexOf('入口网址') >= 0,
        runDrift ? ('status=' + runDrift.status + ' sum=' + sumDrift.slice(0, 400)) : '120s 内没有新的一行运行记录');
      const afterDriftRun = (await applied17()).length;
      H.check(results, '站外那本账对上：这一轮站点一份都没多收（旧序列确确实实一步都没回放）',
        afterDriftRun === beforeDriftRun, 'before=' + beforeDriftRun + ' after=' + afterDriftRun);

      // 「立即运行」自己会把编辑区切到「运行记录」页签（16f 的 wfRunNow → wfSwitchTab('runs')），
      // 画布那一片整个隐掉，所以下面每次双击前都要先按页签切回去——这是这一节走的 UI 路径，
      // 不是产品坏（用户要再改那一格，同样得点回「画布」）。
      // 切回来顺手多读一眼角标：那句点名是读时派生的常驻读数，换一次页签不许把它换没。
      await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
      await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_source"]',
        { state: 'visible', timeout: 10000 });
      const badgeKept = await until(async () => {
        const t = await page.evaluate(() => {
          const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
          return b ? { txt: (b.textContent || '').trim(), cls: b.className } : null;
        });
        return t && t.txt.indexOf('指向待核对') >= 0 ? t : null;
      }, 20000);
      H.check(results, '切回「画布」页签后那句「指向待核对」照旧在（读时派生，不是保存那一下的临时字）',
        !!badgeKept && badgeKept.cls.indexOf(' stale') >= 0, long(badgeKept || { timeout: true }));

      // 「收回来」那一半（口径②的配对项）：把网址改回去，那句话必须自己消失，这一枚重新放得出去。
      await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
      await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
      await page.fill('#wfNodeUrl', JOB17);
      await page.click('#wfNodePopCancel');
      await page.click('#wfSave');
      const badgeBack = await until(async () => {
        const t = await page.evaluate(() => {
          const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
          if (!b) return null;
          return { txt: (b.textContent || '').trim(), cls: b.className };
        });
        return t && t.txt.indexOf('已验证') >= 0 ? t : null;
      }, 20000);
      H.check(results, '改回原网址之后角标自己变回「已验证 N 步」：那句点名不是永久烙印',
        !!badgeBack && badgeBack.cls.indexOf(' ok') >= 0 && badgeBack.cls.indexOf(' stale') < 0,
        long(badgeBack || { timeout: true }));
      await page.click('#wfRunNow');
      const runBack = await until(async () => {
        const r = await wfRuns(wf17.id);
        const x = (r.runs || [])[0];
        return x && x.status !== 'running' && String(x.id) !== String((runDrift || {}).id) ? x : null;
      }, 120000);
      const afterBack = (await applied17()).length;
      H.check(results, '核对通过之后这一枚又放得出去：站点多收一份，摘要报「交出去 1」',
        !!runBack && runBack.status === 'ok' &&
        String(runBack.summary || '').indexOf('交出去 1') >= 0 && afterBack === beforeDriftRun + 1,
        'status=' + (runBack || {}).status + ' received=' + afterBack + ' want=' + (beforeDriftRun + 1) +
        ' sum=' + String((runBack || {}).summary || '').slice(0, 300));

      const BADGE17M = '失败';
      const LINE17M = '上次没跑通';
      // 17m) 第 23 轮 N-10：钉住了简历、序列里却没有一步真上传——那一行不能算已验证。
      //
      // 需求那句是「投简历」：一份每一步都成、唯独没把文件传上去的序列，交出去的是
      // 一份没有简历的申请，而摘要照旧报「交出去 N」。生成那一路的剧本是假模型给的，出厂跑里
      // 没法让它「自己忘了传」，所以这一支给假模型加一枚开关（GET SB17/__skip_upload?on=1 把
      // browser_upload 那一步抽掉）：其余八步照旧在真 Chrome 里真的执行，站点当场照旧收一份——
      // 只是那一份没有附件。于是「红」只可能来自生成闸，不来自浏览器。两头各证一次：
      // 抽掉→failed 且病因点名，装回→ready 且那一份带着简历。
      const CAND17M = BASE + '/api/ai/workflows/candidate';
      const arc17m = ((await jf17(CAND17M)).j.data || {}).candidate || {};
      const PIN17 = String(arc17m.resume_path || '');
      // CAUSE17M 是产品写进库里的半句病因（由本文件的补丁脚本现证它在那份 Go 源码里），
      // clipPin17 是 Go 侧 clip(pinnedResume,48) 的同一把尺：按码点裁，超了补一个省略号。
      const CAUSE17M = '没把简历传上去';
      const clipPin17 = (() => {
        const r = Array.from(PIN17);
        return r.length <= 48 ? PIN17 : r.slice(0, 48).join('') + '…';
      })();
      H.check(results, '差分的前置条件：档案里那份原件路径非空且读得到（第五道闸只在钉住不为空时才判）',
        PIN17 !== '' && fsx.existsSync(PIN17), 'resume_path=' + PIN17);

      // 假模型那四个控制端点回的是裸对象（处理函数自己 end(JSON.stringify({…}))），
      // 没有产品路由那层 {ok,data} 信封——取数只能直接点属性，走 .j.data 会读到 undefined。
      const swOn = await jf17(SB17 + '/__skip_upload?on=1');
      const planNoUp17 = await (await fetch(SB17 + '/__plan')).json();
      H.check(results, '开关只抽掉「上传简历」那一步（假模型自报步数少 1，那份收尾 JSON 里再无 browser_upload）',
        swOn.status === 200 && swOn.j.skip_upload === true &&
        Number(swOn.j.steps) === plan17.length - 1 &&
        planNoUp17.length === plan17.length - 1 &&
        planNoUp17.filter((s) => s.tool === 'browser_upload').length === 0,
        'sw=' + long(swOn.j) + ' plan=' + long(planNoUp17));

      const beforeNoUp = (await applied17()).length;
      // 上一支的「立即运行」把编辑区切走了，右击之前先按页签切回画布（17l 记过同一条 UI 路径）。
      await page.click('#wfWfList .wf-tleaf[data-id="' + wf17.id + '"]');
      await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
      await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_source"]',
        { state: 'visible', timeout: 10000 });
      const port17m = await page.evaluate(() => {
        const p = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .rf-cport.rf-out');
        if (!p) return null;
        const r = p.getBoundingClientRect();
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
      });
      H.check(results, '重新生成仍走用户那条路：右击落点（那枚输出接口）此刻还画得出来',
        !!port17m, JSON.stringify(port17m));
      if (port17m) await page.mouse.click(port17m.x, port17m.y, { button: 'right' });
      await page.waitForSelector('.ui-ctx-item[data-ctx-act="gen"]', { state: 'visible', timeout: 5000 });
      await page.click('.ui-ctx-item[data-ctx-act="gen"]');
      await sleep(400);
      let sawGen17m = false;
      const fail17m = await until(async () => {
        const q = await jf17(FLOW17);
        const f = q.j.data || {};
        if (f.status === 'generating') { sawGen17m = true; return null; }
        return (f.status === 'ready' || f.status === 'failed') ? f : null;
      }, 180000, 300);
      // 这两条是「这一支到底测了什么」的门：先证库里旧读数被换掉过，再证它落成了 failed。
      H.check(results, '点下「生成工作流」之后先落 generating（上一份「已验证」不许留在库里）再落定',
        sawGen17m, 'saw_generating=' + sawGen17m + ' final=' + String((fail17m || {}).status || 'timeout'));
      H.check(results, '抽掉上传那一步之后重新生成落成 failed：一份不带简历的序列不算已验证',
        !!fail17m && fail17m.status === 'failed',
        fail17m ? ('status=' + fail17m.status + ' cause=' + String(fail17m.cause || '').slice(0, 300))
          : '180s 内那一行没落定');
      const cause17m = String((fail17m || {}).cause || '');
      H.check(results, '病因三样都点名：这一族坏法、被抽掉的那个工具名、钉住的那份原件路径',
        cause17m.indexOf(CAUSE17M) >= 0 && cause17m.indexOf('browser_upload') >= 0 &&
        cause17m.indexOf(clipPin17) >= 0,
        'cause=' + cause17m.slice(0, 400) + ' || pin(裁过)=' + clipPin17);
      const stepsNoUp17 = (fail17m || {}).steps || [];
      H.check(results, '库里存的就是那份八步、里面确实没有 browser_upload（判的是形状，不是猜的）',
        JSON.stringify(norm17(stepsNoUp17)) === JSON.stringify(norm17(planNoUp17)) &&
        stepsNoUp17.filter((s) => s.tool === 'browser_upload').length === 0,
        'steps=' + long(stepsNoUp17));

      // 站外那本账：这一趟浏览器真跑了、只有闸把它拦下来——少了附件的那一份照样送到了站上。
      const afterNoUp = await until(async () => {
        const a = await applied17();
        return a.length >= beforeNoUp + 1 ? a : null;
      }, 20000);
      const g3 = (afterNoUp || [])[beforeNoUp] || {};
      const g3f = g3.fields || {};
      H.check(results, '这一趟是真跑过的（不然红得没道理）：站点又收一份、四格照旧填齐、落在同一枚职位上',
        !!afterNoUp && g3.jobId === 9001 && g3f.first_name === 'zhang' && g3f.last_name === 'san' &&
        g3f.email === 'zs@example.com' && g3f.phone === '13800000000',
        'received=' + ((afterNoUp || []).length) + ' 起点=' + beforeNoUp + ' rec=' + long(g3));
      H.check(results, '那一份确实不带简历：文件那一格到了站上却是空的（filename 空、0 字节）——这就是「投出去却没简历」的现场',
        // 尺子要数「filename 非空」，不是数 keys：表单里没选中的 file input，提交时浏览器照旧发
        // 一格 name="resume"; filename="" 且正文 0 字节（2026-11-04 实测站点回执就是这么记的）。
        // 数 keys 会把这一格读成「附件带来了」，正好放过这一族最坏的那种坏法。
        Object.keys(g3.files || {}).length === 1 && !!g3.files.resume &&
        String(g3.files.resume.filename) === '' && Number(g3.files.resume.bytes) === 0,
        'files=' + long(g3.files || {}));

      // 界面上这一枚不再是「已验证」那一档。
      await page.click('#wfWfList .wf-tleaf[data-id="' + wf17.id + '"]');
      await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
      const badgeNoUp = await until(async () => {
        const t = await page.evaluate(() => {
          const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
          return b ? { txt: (b.textContent || '').trim(), cls: b.className } : null;
        });
        return t && t.txt === BADGE17M ? t : null;
      }, 20000);
      H.check(results, '角标换成「失败」（bad 那一档）：库里改判了界面上看得见，不再替它担保',
        !!badgeNoUp && badgeNoUp.cls.indexOf(' bad') >= 0 && badgeNoUp.cls.indexOf(' ok') < 0,
        long(badgeNoUp || { timeout: true }));
      await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
      const lineNoUp = await page.evaluate(() => {
        const l = document.querySelector('.wf-flow-line');
        return l ? { txt: (l.textContent || '').trim(), cls: l.className } : null;
      });
      await page.click('#wfNodePopCancel');
      H.check(results, '属性窗那一行说得出「上次没跑通」并把病因原话带出来（不是只写一句失败）',
        !!lineNoUp && lineNoUp.cls.indexOf(' bad') >= 0 &&
        lineNoUp.txt.indexOf(LINE17M) >= 0 && lineNoUp.txt.indexOf(CAUSE17M) >= 0,
        long(lineNoUp || { timeout: true }));

      // 「收回来」那一半（口径②的配对项）：开关装回去，同一枚节点重新生成必须又落成 ready，
      // 而且这一次站点收到的那份带着简历——那句点名不是永久烙印。
      const swOff = await jf17(SB17 + '/__skip_upload?on=0');
      const planBack17 = await (await fetch(SB17 + '/__plan')).json();
      H.check(results, '开关装回去：那份剧本又是完整九步（前面那一片红是开关造的，不是站或浏览器坏了）',
        swOff.status === 200 && swOff.j.skip_upload === false &&
        planBack17.length === plan17.length,
        'sw=' + long(swOff.j) + ' plan=' + planBack17.length);
      const beforeBack17m = (await applied17()).length;
      await page.click('#wfWfList .wf-tleaf[data-id="' + wf17.id + '"]');
      await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
      await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_source"]',
        { state: 'visible', timeout: 10000 });
      const portBack17m = await page.evaluate(() => {
        const p = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .rf-cport.rf-out');
        if (!p) return null;
        const r = p.getBoundingClientRect();
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
      });
      if (portBack17m) await page.mouse.click(portBack17m.x, portBack17m.y, { button: 'right' });
      await page.waitForSelector('.ui-ctx-item[data-ctx-act="gen"]', { state: 'visible', timeout: 5000 });
      await page.click('.ui-ctx-item[data-ctx-act="gen"]');
      const readyBack17m = await until(async () => {
        const q = await jf17(FLOW17);
        const f = q.j.data || {};
        return (f.status === 'ready' || f.status === 'failed') ? f : null;
      }, 180000, 2000);
      const stepsBack17m = (readyBack17m || {}).steps || [];
      H.check(results, '装回上传那一步再重新生成，这一枚又落成 ready 且九步齐全（含 browser_upload）',
        !!readyBack17m && readyBack17m.status === 'ready' &&
        JSON.stringify(norm17(stepsBack17m)) === JSON.stringify(norm17(planBack17)) &&
        stepsBack17m.filter((s) => s.tool === 'browser_upload').length === 1,
        readyBack17m ? ('status=' + readyBack17m.status + ' cause=' + String(readyBack17m.cause || '').slice(0, 300) +
          ' steps=' + long(stepsBack17m)) : '180s 内那一行没落定');
      const afterBack17m = await until(async () => {
        const a = await applied17();
        return a.length >= beforeBack17m + 1 ? a : null;
      }, 20000);
      const g4 = (afterBack17m || [])[beforeBack17m] || {};
      const g4u = (g4.files || {}).resume || {};
      H.check(results, '收回来的那一份带着简历：站点收到的文件格里有它，且字节数与夹具同尺',
        !!afterBack17m && g4u.filename === RESUME17 && g4u.bytes === resumeBytes17,
        'received=' + ((afterBack17m || []).length) + ' 起点=' + beforeBack17m + ' resume=' + long(g4u));
      const badgeBack17m = await until(async () => {
        const t = await page.evaluate(() => {
          const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
          return b ? { txt: (b.textContent || '').trim(), cls: b.className } : null;
        });
        return t && t.txt.indexOf('已验证') >= 0 ? t : null;
      }, 20000);
      H.check(results, '角标自己变回「已验证 9 步」：这一枚重新经得起回放',
        !!badgeBack17m && badgeBack17m.txt === '已验证 ' + plan17.length + ' 步' &&
        badgeBack17m.cls.indexOf(' ok') >= 0, long(badgeBack17m || { timeout: true }));

      // ── 17n) 第 26 轮 N-12b／N-12c 的界面形状：三种「读不出来」各自长得不一样 ──
      //
      // 这三格打的是产品那三支坏读出口在页面上的形状，不重复打后台（后台那一半由
      // ./internal/web 的 TestSiteFlow_* 与 16j 的判据钉着）。为什么能在 e2e 里造：
      // 页面读的是 HTTP 回包，回包能用 page.route 换成任意形状，所以「整表读不出来」
      // 「某一行步骤读不出来」「轮询那一趟断了」三种都能在真页面上画出来。
      // 仍然造不出来的只有「库里那一列真的是半截 JSON」——那要人工写坏 steps_json，
      // 由 Go 侧那几枚判据负责，本节不假装覆盖它。
      // 信封一律 200 + {ok:false}：api() 判的是信封里的 ok，真 500 会让 Chrome 往控制台
      // 记一条 Failed to load resource，撞上整节末尾那条 console.error 零容忍护栏（第 8 轮实测）。
      const LIST_PATH17n = '/api/ai/workflows/' + wf17.id + '/site-flows';
      const POLL_PATH17n = '/api/ai/workflows/' + wf17.id + '/nodes/' + nid17 + '/site-flow';
      const GEN_PATH17n = '/api/ai/workflows/' + wf17.id + '/nodes/' + nid17 + '/generate';
      const isList17n = (u) => u.pathname === LIST_PATH17n;
      const isPoll17n = (u) => u.pathname === POLL_PATH17n;
      const isGen17n = (u) => u.pathname === GEN_PATH17n;

      // 角标三件（文字 / 色档 / 悬停那句话）现读，尺子全部取自 16j 盘上那些文案，不从记忆抄。
      const badge17n = () => page.evaluate(() => {
        const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
        if (!b) return null;
        return { txt: (b.textContent || '').trim(), cls: b.className, title: b.title || '' };
      });
      // 重新点左树那一条：wfSelectWf 没有「同一条就跳过」的短路，所以它会照着再读一次 site-flows，
      // 这一趟既是「收回来」的起点，也是旧读数作废的唯一检验点（缓存不清就会一直挂着上一轮的绿）。
      const reselect17n = async () => {
        await page.click('#wfWfList .wf-tleaf[data-id="' + wf17.id + '"]');
        await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_source"]',
          { state: 'visible', timeout: 10000 });
      };
      const backToOk17n = async (which) => {
        const t = await until(async () => {
          const b = await badge17n();
          return b && b.txt.indexOf('已验证') >= 0 ? b : null;
        }, 20000);
        H.check(results, which + '：摘掉注入再点同一条，角标自己变回「已验证 ' + plan17.length + ' 步」',
          !!t && t.txt === '已验证 ' + plan17.length + ' 步' && t.cls.indexOf(' ok') >= 0,
          long(t || { timeout: true }));
      };
      // 摊一行回包：键名照 handler 的 siteFlowJSON，缺一个就会静默走到「没这毛病」那一支。
      const row17n = (over) => {
        const base = {
          id: 'e2e-synthetic-row', workflowId: wf17.id, nodeId: nid17,
          site: 'e2e-fake-board', url: JOB17, keywords: '', city: '',
          status: 'ready', cause: '', jobUrl: JOB17, resumePath: RESUME17,
          stepCount: plan17.length, runCount: 0, driftCause: '',
          createdAt: new Date().toISOString(), provenAt: new Date().toISOString()
        };
        Object.keys(over || {}).forEach((k) => { base[k] = over[k]; });
        return base;
      };

      // 17n-A) 整表读不出来：角标说「读不出来」，并且不许继续挂着上一轮那枚绿的「已验证」。
      const LIST_MSG17n = 'e2e-siteflows-read-failure';
      await page.route(isList17n, (route) => route.fulfill({
        status: 200, contentType: 'application/json',
        body: JSON.stringify({ ok: false, code: 'SITE_FLOW_LIST_FAILED', message: LIST_MSG17n })
      }));
      await reselect17n();
      const badList17n = await until(async () => {
        const b = await badge17n();
        return b && b.txt.indexOf('读不出来') >= 0 ? b : null;
      }, 20000);
      H.check(results, '整表读不出来：角标是「读不出来」这一种形状，不是绿色的「已验证」，也不是「未生成」',
        !!badList17n && badList17n.txt === '读不出来' &&
        badList17n.cls.indexOf(' ok') < 0 && badList17n.title.indexOf(LIST_MSG17n) >= 0 &&
        badList17n.title.indexOf('还没生成') >= 0, long(badList17n || { timeout: true }));
      await page.unroute(isList17n);
      await reselect17n();
      await backToOk17n('整表读那一刀');

      // 17n-B) 某一行步骤读不出来：角标「步骤读不出来」吃红档，绝不显成「已验证 0 步」。
      const STEPS_CAUSE17n = '库里这一行的步骤读不出来（e2e-synthetic-steps-cause）：这一份序列一步都不能回放';
      await page.route(isList17n, (route) => route.fulfill({
        status: 200, contentType: 'application/json',
        body: JSON.stringify({ ok: true, data: { siteFlows: [
          row17n({ stepCount: 0, stepsCause: STEPS_CAUSE17n })
        ] } })
      }));
      await reselect17n();
      const badSteps17n = await until(async () => {
        const b = await badge17n();
        return b && b.txt.indexOf('步骤读不出来') >= 0 ? b : null;
      }, 20000);
      H.check(results, '某一行步骤读不出来：角标「步骤读不出来」并吃 bad 那一档（库里那行仍写着 ready，也不许显成已验证）',
        !!badSteps17n && badSteps17n.txt === '步骤读不出来' &&
        badSteps17n.cls.indexOf('bad') >= 0 && badSteps17n.title.indexOf('e2e-synthetic-steps-cause') >= 0 &&
        badSteps17n.title.indexOf('0 步') >= 0, long(badSteps17n || { timeout: true }));
      await page.unroute(isList17n);
      await reselect17n();
      await backToOk17n('步骤坏读那一刀');

      // 17n-C) 本轮读数断了（轮询那一趟失败）：缓存的旧读数作废，角标说「读数断了」。
      // 这一刀不碰后台：POST 那一下被 route 截住，服务端压根没收到，库里那份 ready 原样不动；
      // 界面却照着「已提交、开始轮询」那条真链路走，3 秒后那一趟 GET 吃到 ok:false。
      const POLL_MSG17n = 'e2e-siteflow-poll-failure';
      await page.route(isGen17n, (route) => route.fulfill({
        status: 200, contentType: 'application/json',
        body: JSON.stringify({ ok: true, data: row17n({ status: 'generating', stepCount: 0, cause: '' }) })
      }));
      await page.route(isPoll17n, (route) => route.fulfill({
        status: 200, contentType: 'application/json',
        body: JSON.stringify({ ok: false, code: 'SITE_FLOW_GET_FAILED', message: POLL_MSG17n })
      }));
      const port17n = await page.evaluate(() => {
        const p = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .rf-cport.rf-out');
        if (!p) return null;
        const r = p.getBoundingClientRect();
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
      });
      if (port17n) await page.mouse.click(port17n.x, port17n.y, { button: 'right' });
      await page.waitForSelector('.ui-ctx-item[data-ctx-act="gen"]', { state: 'visible', timeout: 5000 });
      await page.click('.ui-ctx-item[data-ctx-act="gen"]');
      // 「生成中」这一档也要在页面上露一次脸：POST 那一下被截住之后、3 秒后那趟轮询之前，角标就该是
      // busy 那一档。八档角标里其余七档（未生成／已验证／失败／指向待核对／步骤读不出来／读数断了／读不出来）
      // 都已经由真页面画出来过，只有这一档没有——少了这一步，「提交之后界面立刻说清是谁在跑」这句话没人验。
      const busy17n = await until(async () => {
        const b = await badge17n();
        return b && b.txt.indexOf('生成中') >= 0 ? b : null;
      }, 3000, 200);
      H.check(results, '刚提交那一瞬角标是「生成中」并吃 busy 那一档（不是继续挂着上一轮的「已验证」）',
        !!busy17n && busy17n.txt === '生成中' && busy17n.cls.indexOf('busy') >= 0,
        long(busy17n || { timeout: true }));
      const badPoll17n = await until(async () => {
        const b = await badge17n();
        return b && b.txt.indexOf('读数断了') >= 0 ? b : null;
      }, 20000, 1000);
      H.check(results, '轮询那一趟断了：角标换成「读数断了」并吃 bad，上一轮那枚绿的「已验证」整枚作废',
        !!badPoll17n && badPoll17n.txt === '读数断了' &&
        badPoll17n.cls.indexOf('bad') >= 0 && badPoll17n.cls.indexOf(' ok') < 0 &&
        badPoll17n.title.indexOf(POLL_MSG17n) >= 0 && badPoll17n.title.indexOf('落库不受影响') >= 0,
        long(badPoll17n || { timeout: true }));
      await page.unroute(isGen17n);
      await page.unroute(isPoll17n);
      await reselect17n();
      await backToOk17n('轮询断读那一刀');

      // ── 17o) 第 29 轮 N-13：画布上长出第二枚招聘源，「一个招聘源一份」第一次有外部证据 ──
      //
      // 需求那两句是「一个招聘源对应一个输出接口」与「一个招聘源适配一个该操作成功的工作流」。
      // 17a~17n 全程只有一枚招聘源：键 (workflow_id, node_id) 只在 N=1 上验过，第二枚节点这件事
      // 一次都没被外部证据碰过——这正是这一族最危险的假法（库里两行、两枚绿角标，投出去却是同一个职位）。
      // 这一支加第二枚（同一个站、另一张真表单页，站点那一格照抄第一枚的读数），判四件事：
      //   · 两枚的角标与库里那行各归各的：第二枚生成不许覆盖第一枚那一份；
      //   · 一轮回放真的投出两份、落在两枚不同职位上（判据只取假站那本收件账，不取我们自己的摘要）；
      //   · 摘要「逐枚点名」两句不许同名：站点字符串相同时只有入口网址能把它们分开（siteFlowNodeLabel）；
      //   · max_per_round=1 那道闸门第一次同时卡两枚——「本轮没轮到」必须点名到具体那一枚。
      // 坏读那一档（17n）与上传闸那一档（17m）不在这一支重复打。
      const SITE17o = String((src17.config || {}).site || '');
      const JOB217o = BOARD17 + '/jobs/9002';
      const CAND17o = BASE + '/api/ai/workflows/candidate';

      H.check(results, '第二枚的前置条件：第一枚那格「站点域名」不是空的（同站两枚才构得出「两句一样的开头」）',
        SITE17o !== '', 'site=' + SITE17o);

      // 面板上那一点走的是用户加节点那条路（wfAddNode 落在最右侧一枚的右边），加完按 id 把它认出来：
      // 这一节后面每一次定位都按 data-nid，data-node-type 那把尺在两枚面前只会回第一枚。
      await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
      await page.click('#wfPalette .rf-cpal-item[data-wtype="wf_source"]');
      const nid217o = await page.evaluate((old) => {
        const ids = Array.from(document.querySelectorAll('#wfCanvas .rf-cnode[data-node-type="wf_source"]'))
          .map((e) => e.getAttribute('data-nid'));
        const extra = ids.filter((i) => i !== old);
        return extra.length === 1 ? extra[0] : '';
      }, nid17);
      H.check(results, '面板上那一点真的加出第二枚招聘源卡片（画布上多出一枚、id 与第一枚不同）',
        nid217o !== '' && nid217o !== nid17, 'nid2=' + nid217o + ' nid1=' + nid17);

      const W2 = '#wfCanvas .rf-cnode[data-nid="' + nid217o + '"]';
      const badgeOf17o = (nid) => page.evaluate((id) => {
        const b = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + id + '"] .wf-flow-badge');
        if (!b) return null;
        return { txt: (b.textContent || '').trim(), cls: b.className, title: b.title || '' };
      }, nid);
      const rows17o = async () => {
        const q = await jf17(BASE + '/api/ai/workflows/' + wf17.id + '/site-flows');
        return (q.j.data || {}).siteFlows || [];
      };
      const rowOf17o = (nid, rows) => (rows || []).filter((r) => r.nodeId === nid)[0] || {};
      const flowUrl17o = (nid) => BASE + '/api/ai/workflows/' + wf17.id + '/nodes/' + nid + '/site-flow';
      const waitFlow17o = (nid) => until(async () => {
        const f = ((await jf17(flowUrl17o(nid))).j || {}).data || {};
        return (f.status === 'ready' || f.status === 'failed') ? f : null;
      }, 180000, 2000);
      // 每一次「立即运行」都把编辑区切到运行记录页签（17l 记过这条 UI 路径），读角标之前先按回画布；
      // 顺带重选左树那一条：wfSelectWf 会现读一次 site-flows，旧缓存跟着作废。
      const show17o = async () => {
        await page.click('#wfWfList .wf-tleaf[data-id="' + wf17.id + '"]');
        await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
        await page.waitForSelector(W2, { state: 'visible', timeout: 10000 });
      };
      // 新节点落在画布右侧，那枚输出接口可能在视口外——先把卡片滚进视口再量落点（鼠标点的是视口坐标）。
      const genByRightClick17o = async (nid) => {
        const pt = await page.evaluate((id) => {
          const p = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + id + '"] .rf-cport.rf-out');
          if (!p) return null;
          p.scrollIntoView({ block: 'center', inline: 'center' });
          const r = p.getBoundingClientRect();
          return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
        }, nid);
        if (pt) await page.mouse.click(pt.x, pt.y, { button: 'right' });
        // 右键菜单全站只复用一枚 .ui-ctx（收起只切 hidden，元素不销毁），所以「解析到一枚隐藏的
        // 生成按钮」既可能是压根没呼出菜单、也可能是落点被别的东西接走——光看 TimeoutError 分不出来。
        // 这一格不猜：真没显形时把落点、命中的是谁、两枚卡片各自的位置、菜单本体的状态一次打全。
        try {
          await page.waitForSelector('.ui-ctx-item[data-ctx-act="gen"]', { state: 'visible', timeout: 5000 });
        } catch (e0) {
          const dg17o = await page.evaluate((a) => {
            const rc = (el) => { const r = el.getBoundingClientRect(); return { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) }; };
            const out = { nid: a.nid, pt: a.pt, vw: window.innerWidth, vh: window.innerHeight };
            const card = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + a.nid + '"]');
            out.card = card ? rc(card) : null;
            const p = card ? card.querySelector('.rf-cport.rf-out') : null;
            out.port = p ? rc(p) : null;
            out.portCls = p ? p.className : '';
            out.cards = Array.from(document.querySelectorAll('#wfCanvas .rf-cnode')).map((el) => {
              return { nid: el.getAttribute('data-nid'), t: el.getAttribute('data-node-type'), r: rc(el) };
            });
            const hit = a.pt ? document.elementFromPoint(a.pt.x, a.pt.y) : null;
            out.hit = hit ? (hit.tagName + '|' + String(hit.className)) : null;
            const hc = hit && hit.closest ? hit.closest('.rf-cnode') : null;
            out.hitCard = hc ? hc.getAttribute('data-nid') : null;
            const m = document.querySelector('.ui-ctx');
            out.menu = m ? { hidden: m.hidden, left: m.style.left, top: m.style.top, r: rc(m), html: (m.innerHTML || '').slice(0, 120) } : null;
            return out;
          }, { nid: nid, pt: pt });
          throw new Error('gen 菜单没显形 nid=' + nid + ' diag=' + JSON.stringify(dg17o));
        }
        await page.click('.ui-ctx-item[data-ctx-act="gen"]');
        return pt;
      };
      const topRun17o = async () => ((await wfRuns(wf17.id)).runs || [])[0] || {};
      // 运行行是累加的：取第 0 行还得排除点下去之前那一行，否则读的是上一轮的旧摘要。
      const runOnce17o = async () => {
        const prev = (await topRun17o()).id;
        await page.click('#wfRunNow');
        const x = await until(async () => {
          const y = await topRun17o();
          return (y.id && String(y.id) !== String(prev) && y.status !== 'running') ? y : null;
        }, 120000);
        return { run: x, sum: String((x || {}).summary || '') };
      };
      const pair17o = (pick) => until(async () => {
        const a = await badgeOf17o(nid17);
        const b = await badgeOf17o(nid217o);
        return (a && b && pick(a, b)) ? { a: a, b: b } : null;
      }, 20000);
      const jobIds17o = (arr) => (arr || []).map((x) => String(x.jobId)).join(',');
      // 改档案那一格要原样 PUT 回去（整条工作流共用盘上那一份档案，闸门每轮现读它）。
      const capArc17o = ((await jf17(CAND17o)).j.data || {}).candidate || {};
      const putCap17o = (prefs) => fetch(CAND17o, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(Object.assign({}, capArc17o, { preferences: prefs }))
      });
      // 收回来那一半要交回的是这一支开始之前那个数，不是抄来的 20（数从盘上现读）。
      const CAPBACK17o = Number((capArc17o.preferences || {}).max_per_round) || 0;

      await page.dblclick(W2);
      await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
      await page.fill('#wfNodeSite', SITE17o);
      await page.fill('#wfNodeUrl', JOB217o);
      await page.click('#wfNodePopCancel');
      await page.click('#wfSave');
      const d217o = await wfDetail(wf17.id);
      const src217o = (d217o.nodes || []).filter((n) => n.type === 'wf_source');
      const c217o = (src217o.filter((n) => n.id === nid217o)[0] || {}).config || {};
      H.check(results, '保存之后库里是两枚招聘源节点：第二枚站点字符串与第一枚逐字相同、入口网址指另一张表单页',
        src217o.length === 2 && c217o.site === SITE17o && c217o.url === JOB217o,
        '枚数=' + src217o.length + ' cfg2=' + long(c217o) + ' site1=' + SITE17o);

      const pairFresh17o = await pair17o((a, b) => a.txt.indexOf('已验证') >= 0 && b.txt === '未生成');
      H.check(results, '角标各归各的：第一枚照旧「已验证 ' + plan17.length + ' 步」，刚加的第二枚是「未生成」',
        !!pairFresh17o && pairFresh17o.a.txt === '已验证 ' + plan17.length + ' 步' &&
        pairFresh17o.b.txt === '未生成' && pairFresh17o.b.cls.indexOf('none') >= 0,
        long(pairFresh17o || { timeout: true }));

      // 生成第二枚之前先把第一枚那行拍下来：第二枚跑完之后必须一格都没动。
      const rowsPre17o = await rows17o();
      const runPre17o = Number(rowOf17o(nid17, rowsPre17o).runCount);
      const pt217o = await genByRightClick17o(nid217o);
      H.check(results, '右击第二枚卡片上那枚输出接口也走得通（这一枚的落点画得出来，菜单第一条就是生成）',
        !!pt217o, JSON.stringify(pt217o));
      const gen217o = await waitFlow17o(nid217o);
      H.check(results, '第二枚那一轮落成 ready，且库里那一行的职位入口是它自己那一枚（9002，不是第一枚的 9001）',
        !!gen217o && gen217o.status === 'ready' && gen217o.jobUrl === JOB217o,
        gen217o ? ('status=' + gen217o.status + ' jobUrl=' + gen217o.jobUrl +
          ' cause=' + String(gen217o.cause || '').slice(0, 240)) : '180s 内那一行没落定');

      // 剧本按第二枚的入口网址现读（假模型第 29 轮那一处改动）：这一条同时是「生成那一轮真的把节点上
      // 那格网址交给了模型、模型真按它导航」的证据——网址若还钉死在 9001，这里存的就是第一枚那一份。
      const plan217o = await (await fetch(SB17 + '/__plan?url=' + encodeURIComponent(JOB217o))).json();
      const steps217o = (gen217o || {}).steps || [];
      H.check(results, '第二枚那份序列与「按第二枚网址现读的剧本」逐字相等，第一步导航的就是 9002',
        JSON.stringify(norm17(steps217o)) === JSON.stringify(norm17(plan217o)) &&
        String(((steps217o[0] || {}).args || {}).url || '') === JOB217o,
        '存=' + long(steps217o) + ' || 剧本=' + long(plan217o));
      H.check(results, '两份序列确实不是同一份（第一枚那份指 9001）：一个招聘源一份，不是同一份存两行',
        JSON.stringify(norm17(steps217o)) !== JSON.stringify(norm17(planBack17)),
        '两份=' + long(steps217o) + ' || 第一枚=' + long(planBack17));

      const rowsPost17o = await rows17o();
      const flow1Again = ((await jf17(flowUrl17o(nid17))).j || {}).data || {};
      H.check(results, '第二枚的生成没覆盖第一枚：列表两行两个 nodeId 各一行，第一枚那一份仍是它自己的剧本、回放计数没被改动',
        rowsPost17o.length === 2 && !!rowOf17o(nid17, rowsPost17o).nodeId &&
        !!rowOf17o(nid217o, rowsPost17o).nodeId &&
        rowOf17o(nid17, rowsPost17o).jobUrl === JOB17 &&
        Number(rowOf17o(nid17, rowsPost17o).runCount) === runPre17o &&
        JSON.stringify(norm17(flow1Again.steps)) === JSON.stringify(norm17(planBack17)),
        '行数=' + rowsPost17o.length + ' 行1=' + long(rowOf17o(nid17, rowsPost17o)) +
        ' 行2=' + long(rowOf17o(nid217o, rowsPost17o)) + ' steps1=' + long(flow1Again.steps));

      await show17o();
      const pairBoth17o = await pair17o((a, b) => a.txt.indexOf('已验证') >= 0 && b.txt.indexOf('已验证') >= 0);
      H.check(results, '两枚角标同时是绿的「已验证 ' + plan17.length + ' 步」：适配结果按节点各算各的',
        !!pairBoth17o && pairBoth17o.a.txt === '已验证 ' + plan17.length + ' 步' &&
        pairBoth17o.b.txt === '已验证 ' + plan17.length + ' 步' &&
        pairBoth17o.b.cls.indexOf(' ok') >= 0, long(pairBoth17o || { timeout: true }));

      // R1：两枚都已验证 → 一轮投出两份。假站那本收件账是唯一的证人。
      const base17o = (await applied17()).length;
      const o1 = await runOnce17o();
      H.check(results, '一轮回放投出两份：摘要「交出去 2 / 回放中途坏 0 / 本轮没轮到 0 / 指向已改待重新生成 0」，抬头报「招聘源 2 枚」',
        !!o1.run && o1.run.status === 'ok' &&
        o1.sum.indexOf('交出去 2 / 回放中途坏 0 / 本轮没轮到 0 / 指向已改待重新生成 0') >= 0 &&
        o1.sum.indexOf('招聘源 2 枚') >= 0,
        o1.run ? ('status=' + o1.run.status + ' sum=' + o1.sum.slice(0, 420)) : '120s 内没有新的一行运行记录');
      const got17o = await until(async () => {
        const a = await applied17();
        return a.length >= base17o + 2 ? a.slice(base17o) : null;
      }, 20000);
      H.check(results, '站外那本账对上：站点这一轮多收两份，一枚在 9001、一枚在 9002（两个不同职位，不是一份投两次）',
        !!got17o && got17o.length === 2 && got17o[0].jobId !== got17o[1].jobId &&
        jobIds17o(got17o).indexOf('9001') >= 0 && jobIds17o(got17o).indexOf('9002') >= 0,
        'jobIds=' + jobIds17o(got17o || []) + ' 起点=' + base17o);
      H.check(results, '两份都真的带着简历（各按自己那一枚的序列把钉住的那一份传了上去）',
        !!got17o && got17o.every((x) => Number(((x.files || {}).resume || {}).bytes) === resumeBytes17),
        'resume=' + long((got17o || []).map((x) => x.files || {})));
      H.check(results, '摘要里两句回执各自点名自己那一枚：开头同串站点、只有入口网址能把两句分开（N-13 那把尺）',
        o1.sum.indexOf(SITE17o + '「' + JOB17 + '」') >= 0 &&
        o1.sum.indexOf(SITE17o + '「' + JOB217o + '」') >= 0 &&
        o1.sum.split('Thank you for applying').length - 1 >= 2,
        'sum=' + o1.sum.slice(0, 500) + ' || site=' + SITE17o);

      // R2：只改第二枚的指向 → 第一枚照投、第二枚一步都不回放，且那句点名指得到第二枚。
      const DRIFT217o = JOB217o + '?e2e=drift2';
      await show17o();
      await page.dblclick(W2);
      await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
      await page.fill('#wfNodeUrl', DRIFT217o);
      await page.click('#wfNodePopCancel');
      await page.click('#wfSave');
      await show17o();
      const pairDrift17o = await pair17o((a, b) => a.txt.indexOf('已验证') >= 0 && b.txt.indexOf('指向待核对') >= 0);
      H.check(results, '改过指向只连坐那一枚：第二枚换档「指向待核对」，第一枚照旧「已验证 ' + plan17.length + ' 步」',
        !!pairDrift17o && pairDrift17o.b.cls.indexOf(' stale') >= 0 &&
        pairDrift17o.a.txt === '已验证 ' + plan17.length + ' 步', long(pairDrift17o || { timeout: true }));
      const base217o = (await applied17()).length;
      const o2 = await runOnce17o();
      H.check(results, '这一轮「交出去 1 / 指向已改待重新生成 1」：改过的那一枚没被放出去，另一枚照投',
        !!o2.run && o2.run.status === 'ok' &&
        o2.sum.indexOf('交出去 1 / 回放中途坏 0 / 本轮没轮到 0 / 指向已改待重新生成 1') >= 0,
        o2.run ? ('status=' + o2.run.status + ' sum=' + o2.sum.slice(0, 420)) : '120s 内没有新的一行运行记录');
      const got217o = await until(async () => {
        const a = await applied17();
        return a.length >= base217o + 1 ? a.slice(base217o) : null;
      }, 20000);
      H.check(results, '站点这一轮只多收一份、落在第一枚的 9001 上（改过指向的第二枚一步都没投）',
        !!got217o && got217o.length === 1 && got217o[0].jobId === 9001,
        'jobIds=' + jobIds17o(got217o || []) + ' 起点=' + base217o);
      H.check(results, '那句「逐枚点名」带的是第二枚的入口网址（两枚站点串相同，只有网址能指到那一枚）；同款点名整条摘要里只出现一次',
        o2.sum.indexOf(SITE17o + '「' + DRIFT217o + '」') >= 0 &&
        o2.sum.split('一步都没回放').length - 1 === 1, 'sum=' + o2.sum.slice(0, 520));

      // R3：把第二枚的指向改回去（那句点名不许是烙印），同时把档案的单轮上限压到 1，
      // 让闸门第一次同时卡两枚——本轮没轮到的那一枚必须点名到具体那一枚。
      await show17o();
      await page.dblclick(W2);
      await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
      await page.fill('#wfNodeUrl', JOB217o);
      await page.click('#wfNodePopCancel');
      await page.click('#wfSave');
      await show17o();
      const pairReady217o = await pair17o((a, b) => a.txt.indexOf('已验证') >= 0 && b.txt.indexOf('已验证') >= 0);
      H.check(results, '改回原网址之后第二枚自己变回「已验证 ' + plan17.length + ' 步」（那句「指向待核对」不是永久烙印）',
        !!pairReady217o && pairReady217o.b.cls.indexOf(' ok') >= 0 &&
        pairReady217o.b.txt === '已验证 ' + plan17.length + ' 步', long(pairReady217o || { timeout: true }));
      await putCap17o(Object.assign({}, capArc17o.preferences || {}, { max_per_round: 1 }));
      const base317o = (await applied17()).length;
      const o3 = await runOnce17o();
      H.check(results, '单轮上限 1 卡在两枚上：「交出去 1 / 本轮没轮到 1」，抬头那句「招聘源 2 枚」照旧对',
        !!o3.run && o3.sum.indexOf('交出去 1 / 回放中途坏 0 / 本轮没轮到 1 / 指向已改待重新生成 0') >= 0 &&
        o3.sum.indexOf('招聘源 2 枚') >= 0, o3.run ? ('sum=' + o3.sum.slice(0, 420)) : '120s 内没有新的一行运行记录');
      const got317o = await until(async () => {
        const a = await applied17();
        return a.length >= base317o + 1 ? a.slice(base317o) : null;
      }, 20000);
      H.check(results, '这一轮站点只多收一份（上限 1 是真限住了，不是摘要写着玩的）',
        !!got317o && got317o.length === 1 && got317o[0].jobId === 9001,
        'jobIds=' + jobIds17o(got317o || []));
      H.check(results, '没轮到的那一枚点名到第二枚的入口网址，并带上档案里那个数（不是只说一句「本轮没轮到」）',
        o3.sum.indexOf(SITE17o + '「' + JOB217o + '」：本轮没轮到它') >= 0 &&
        o3.sum.indexOf('max_per_round=1') >= 0, 'sum=' + o3.sum.slice(0, 520));

      // R4：上限改回这一支开始之前那个数 → 两枚又都放得出去（口径②：退化必须配一句收回来）。
      await putCap17o(Object.assign({}, capArc17o.preferences || {}, { max_per_round: CAPBACK17o }));
      const base417o = (await applied17()).length;
      const o4 = await runOnce17o();
      H.check(results, '上限改回去之后两枚又都投得出去：「交出去 2 / 本轮没轮到 0」，那句点名自己消失',
        !!o4.run && o4.sum.indexOf('交出去 2 / 回放中途坏 0 / 本轮没轮到 0 / 指向已改待重新生成 0') >= 0 &&
        o4.sum.indexOf('本轮没轮到它') < 0, o4.run ? ('sum=' + o4.sum.slice(0, 420)) : '120s 内没有新的一行运行记录');
      const got417o = await until(async () => {
        const a = await applied17();
        return a.length >= base417o + 2 ? a.slice(base417o) : null;
      }, 20000);
      H.check(results, '收回来的这一轮站点又收两份、两枚职位各一份（两枚各自那一份序列真重放到位）',
        !!got417o && got417o.length === 2 && got417o[0].jobId !== got417o[1].jobId &&
        jobIds17o(got417o).indexOf('9001') >= 0 && jobIds17o(got417o).indexOf('9002') >= 0,
        'jobIds=' + jobIds17o(got417o || []) + ' 起点=' + base417o);
      H.check(results, '这一支投出去的份数与四轮回放对得上（2+1+1+2=6 份，站点那本账一份都不许多）',
        (await applied17()).length === base17o + 6, 'received=' + (await applied17()).length + ' 起点=' + base17o);


      // ── 17p) 第 30 轮 N-14：两枚招聘源各占一条轮询，后点的掐不掉先点的 ──
      //
      // 旧形状：轮询句柄是全局一枚 var。A 还在「生成中」时右击 B，wfPollFlow 开头先把全局句柄
      // clearInterval 掉、B 接过同一个名字，A 那一格从此再没人去读它——后台照样落库，界面上那一格
      // 却永久挂着「生成中」，只有重新选中这条工作流（wfLoadSiteFlows 现读整表）才现形。
      // 所以这一支的差分压在两处，两处都不许重新选中：
      //   ① B 开始之后 A 的轮询必须还在发请求（趟数由 route 自己数，不取自界面上的字）；
      //   ② A 变回真读数必须是它自己那条轮询读回来的。
      //
      // A 那一枚走的是界面侧真链路：POST 被 route 截住，服务端压根没收到，库里那一行原样不动。
      // 为什么不真让两枚生成同时在后台跑：只有一枚常驻 Chrome、一套标签页（tool/nuphus/manager.go 的
      // tabs/current），两枚一起生成抢的是浏览器会话那一层，与轮询句柄是不是各占一格无关——
      // 「生成侧要不要按节点分会话」是另一件事，本轮只登记不改（见代码文档 §22 末「报了没动」）。
      //
      // 剧本把 A 的假读数写成 N+3 步（与库里真读数 N 步刻意不同），两个方向才各自可判：
      // 轮询活着 ⇒ 「已验证 N+3 步」，整表收+现读 ⇒ 「已验证 N 步」。两值相同的话，
      // 「整表没收回、旧轮询又画了一遍假读数」那种坏法会被一枚绿的角标盖掉（口径②那一刀的老账）。
      const GEN_PATH17p = '/api/ai/workflows/' + wf17.id + '/nodes/' + nid17 + '/generate';
      const POLL_PATH17p = '/api/ai/workflows/' + wf17.id + '/nodes/' + nid17 + '/site-flow';
      const isGen17p = (u) => u.pathname === GEN_PATH17p;
      const isPoll17p = (u) => u.pathname === POLL_PATH17p;
      const PHANTOM17p = plan17.length + 3;
      let hits17p = 0;
      let flipAt17p = 6;   // 第几趟把 A 那一行翻成 ready；第二阶拧成天文数字＝「后台一直还没跑完」
      const body17p = (over) => JSON.stringify({ ok: true, data: row17n(over) });
      await page.route(isGen17p, (route) => route.fulfill({
        status: 200, contentType: 'application/json',
        body: body17p({ status: 'generating', stepCount: 0, cause: '' })
      }));
      await page.route(isPoll17p, (route) => {
        hits17p += 1;
        const done = hits17p >= flipAt17p;
        route.fulfill({
          status: 200, contentType: 'application/json',
          body: body17p(done ? { status: 'ready', stepCount: PHANTOM17p }
                             : { status: 'generating', stepCount: 0, cause: '' })
        });
      });
      // 趟数就是「这一格还有没有人去读」的直接证人：它只由 route 自己数，界面写什么都不算。
      const waitHits17p = (n) => until(async () => (hits17p >= n ? hits17p : null), 20000, 500);
      const rowsPre17p = await rows17o();
      const runPre17p = Number(rowOf17o(nid17, rowsPre17p).runCount);

      await show17o();
      await genByRightClick17o(nid17);
      const busyA17p = await until(async () => {
        const b = await badgeOf17o(nid17);
        return b && b.txt === '生成中' ? b : null;
      }, 5000, 200);
      const firstTick17p = busyA17p ? await waitHits17p(1) : null;
      H.check(results, 'A 右击之后角标先显「生成中」吃 busy，它自己那条轮询真的在发请求（route 数到第 1 趟）',
        !!busyA17p && busyA17p.cls.indexOf('busy') >= 0 && !!firstTick17p,
        long(Object.assign(busyA17p || { timeout: true }, { hits: hits17p })));

      // 这一刀是整支的靶心：A 还在生成时右击 B。旧形状在这一刻把 A 的轮询掐了，往后 A 的趟数冻结。
      await genByRightClick17o(nid217o);
      const hitsAtB17p = hits17p;
      const survived17p = await waitHits17p(hitsAtB17p + 2);
      H.check(results, 'B 紧接着开始生成之后 A 的轮询照旧往下发（趟数还在涨）：一枚节点一格句柄，不是全局那枚互抢',
        !!survived17p, 'B 起步时趟数=' + hitsAtB17p + ' 现在=' + hits17p + '（旧形状在这里就冻结不动）');

      // A 自己把「后台跑完」读回来——全程不重新选中，所以这一格只能由 A 那条轮询画出来。
      const flipA17p = await until(async () => {
        const b = await badgeOf17o(nid17);
        return b && b.txt === '已验证 ' + PHANTOM17p + ' 步' ? b : null;
      }, 30000, 1000);
      H.check(results, 'A 不等重选就自己从「生成中」变回「已验证 ' + PHANTOM17p + ' 步」吃 ok（那一趟是真由 A 的轮询读回来的）',
        !!flipA17p && flipA17p.cls.indexOf(' ok') >= 0 && flipA17p.cls.indexOf('busy') < 0,
        long(flipA17p || { timeout: true, hits: hits17p }));

      // B 那一枚是真生成：它也得自己落定，落的还是它自己那一份（不许被 A 的假读数盖过来）。
      const genB17p = await waitFlow17o(nid217o);
      const wantB17p = genB17p && genB17p.status === 'ready'
        ? '已验证 ' + genB17p.stepCount + ' 步' : '失败';
      const landB17p = await until(async () => {
        const b = await badgeOf17o(nid217o);
        return b && b.txt === wantB17p ? b : null;
      }, 30000, 1000);
      H.check(results, '同一时刻 B 那条真生成也自己落定成它自己的读数（' + wantB17p + '），两枚各画各的',
        !!landB17p, long(landB17p || { timeout: true, db: genB17p ? genB17p.status : 'timeout' }));

      // 被截住的那一下压根没进后台：A 库里那一行逐字没动（假读数只活在界面上）。
      const flowA17p = ((await jf17(flowUrl17o(nid17))).j || {}).data || {};
      const rowsMid17p = await rows17o();
      H.check(results, 'A 那一行没被假读数改动：步骤与本轮之前逐字相等、回放计数没动（库里仍是 ' + plan17.length + ' 步那一份）',
        JSON.stringify(norm17(flowA17p.steps)) === JSON.stringify(norm17(planBack17)) &&
        Number(rowOf17o(nid17, rowsMid17p).runCount) === runPre17p,
        '存=' + long(flowA17p.steps) + ' || 期望=' + long(planBack17) +
        ' runCount=' + rowOf17o(nid17, rowsMid17p).runCount + ' 起点=' + runPre17p);

      // ── 17p 第二阶：整表收。重新选中这一条必须把还在跑的轮询一次收干，旧轮询不许继续吃请求 ──
      // 方向与第一阶相反：此刻 A 的轮询应当还活着（flipAt17p 拧到收不到头），重选之后它立刻死掉——
      // 趟数不再往上涨，角标换回库里那份真读数（N 步，不是 N+3）。
      // 少了 wfLoadSiteFlows 里那一句 wfPollStopAll（台账 M8）就在这一格现形：句柄还挂在表里，
      // 三秒后又被画一次 N+3，而那一枚绿角标看着完全正常。
      flipAt17p = 100000000;
      await genByRightClick17o(nid17);
      const busyAgain17p = await until(async () => {
        const b = await badgeOf17o(nid17);
        return b && b.txt === '生成中' ? b : null;
      }, 5000, 200);
      const ticking17p = busyAgain17p ? await waitHits17p(hits17p + 2) : null;
      // 只容许一趟在途（重选那一刻已经排好的那一次）：真收干了就到此为止，没收回则八秒里至少涨两趟。
      const atReselect17p = hits17p;
      await show17o();
      const realAgain17p = await until(async () => {
        const b = await badgeOf17o(nid17);
        return b && b.txt === '已验证 ' + plan17.length + ' 步' ? b : null;
      }, 10000, 500);
      const grew17p = await until(async () => (hits17p >= atReselect17p + 2 ? hits17p : null), 8000, 500);
      H.check(results, '重新选中这条工作流：A 立刻换回库里那份真读数「已验证 ' + plan17.length + ' 步」（界面上那句假的不留）',
        !!busyAgain17p && !!ticking17p && !!realAgain17p && realAgain17p.cls.indexOf(' ok') >= 0,
        long(realAgain17p || { timeout: true, hits: hits17p, busy: !!busyAgain17p }));
      H.check(results, '同一趟重选把还在跑的轮询整表收干：八秒内 A 的趟数最多只涨了在途那一趟（旧轮询不许继续吃请求）',
        !grew17p, '重选时趟数=' + atReselect17p + ' 八秒后=' + hits17p + '（涨两趟以上就是没收回）');
      await page.unroute(isGen17p);
      await page.unroute(isPoll17p);
      await show17o();
      const clean17p = await badgeOf17o(nid17);
      H.check(results, '摘掉注入再点同一条，A 的角标停在真读数上（这一支没在库面上留任何痕迹）',
        !!clean17p && clean17p.txt === '已验证 ' + plan17.length + ' 步' &&
        clean17p.cls.indexOf(' ok') >= 0, long(clean17p || { timeout: true }));
      // ── 17q) 第 30 轮 N-15：连线命中层落在卡片之下，输出接口那一下归端口自己 ──
      //
      // 画布上此时是三枚一条链（简历 → A → B），A 既有入边也有出边。旧形状只有一棵连线 svg
      // （z-index 5，压在卡片 z3 之上），里面那条 14px 宽的透明命中带就是「点线断连线」那一层；
      // 而出边的起点正是端口圆心 ⇒ 命中带把 12px 的端口整个盖住，两件事跟着坏：
      //   ① 右击输出接口：事件落在 path 上、认不出卡片，「生成工作流」呼不出来（17p 第一条腿就是被它炸的）；
      //   ② 在端口上按下再松开（一次左键 click）：算成点中了连线，wfRemoveEdge 当场把这条连线点没，
      //      界面一句没说，下一次保存就把这条链在库里删了。
      // 改法照 agentloop 画布（style.css/06 的 .rf-cv-edges-hit z1 / .rf-cv-edges z5）：命中层单独一棵 svg
      // 落到卡片之下，可见线与箭头仍留在卡片之上。这四腿把两头都钉住——端口归端口、线仍点得断。
      const graph17q = (await wfDetail(wf17.id)) || {};
      const edgeRows17q = (graph17q.edges) || [];
      const hitCount17q = () => page.evaluate(() => document.querySelectorAll('#wfCanvas .wf-cv-hit').length);
      // 端口正中的那一点（视口坐标，鼠标与 elementFromPoint 都按这一把尺说话）。
      const portPt17q = () => page.evaluate((id) => {
        const p = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + id + '"] .rf-cport.rf-out');
        if (!p) return null;
        const r = p.getBoundingClientRect();
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
      }, nid17);
      // 「这一点归谁」只问页面自己：命中带 / 端口 / 卡片三样分开报，别再靠错误信息猜。
      const whoGets17q = (pt) => page.evaluate((a) => {
        const el = a ? document.elementFromPoint(a.x, a.y) : null;
        if (!el) return null;
        return {
          tag: el.tagName, cls: String(el.getAttribute('class') || ''),
          port: !!(el.closest && el.closest('.rf-cport')),
          card: !!(el.closest && el.closest('.rf-cnode'))
        };
      }, pt);
      // 线上离端口足够远的那一点：按「哪条命中带的包围盒盖住了 A 的端口」认出 A 的那条出边，取包围盒正中。
      const linePt17q = () => page.evaluate((id) => {
        const port = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + id + '"] .rf-cport.rf-out');
        if (!port) return null;
        const pr = port.getBoundingClientRect();
        const cx = pr.x + pr.width / 2, cy = pr.y + pr.height / 2;
        const ps = Array.from(document.querySelectorAll('#wfCanvas .wf-cv-hit'));
        for (const p of ps) {
          const r = p.getBoundingClientRect();
          if (r.left <= cx && r.right >= cx && r.top <= cy && r.bottom >= cy) {
            return { x: Math.round((r.left + r.right) / 2), y: Math.round((r.top + r.bottom) / 2) };
          }
        }
        return null;
      }, nid17);

      const hits017q = await hitCount17q();
      H.check(results, '前置：A 那枚招聘源在库里确实带一条出边，画布上命中带的条数与全图边数对得上（这一枚的端口正是被自己那条出边压住的一枚）',
        edgeRows17q.filter((e) => e.from === nid17).length === 1 && hits017q === edgeRows17q.length,
        'A 的出边=' + edgeRows17q.filter((e) => e.from === nid17).length + ' 全图边=' + edgeRows17q.length +
        ' 命中带=' + hits017q);

      const ptA17q = await portPt17q();
      const whoA17q = await whoGets17q(ptA17q);
      H.check(results, 'A 那枚输出接口正中那一下归端口自己：elementFromPoint 回的是 .rf-cport，不再是被连线命中带接走',
        !!whoA17q && whoA17q.port === true && whoA17q.cls.indexOf('wf-cv-hit') < 0,
        long(Object.assign(whoA17q || { none: true }, { pt: ptA17q })));

      // 这一腿是那一刀 destructive 半边：旧形状在这里把连线点没，界面一句没说。
      await page.mouse.click(ptA17q.x, ptA17q.y);
      const hits117q = await hitCount17q();
      H.check(results, '在端口上按下再松开（不拖动）不会把这条连线点没：画布上连线条数一条不少',
        hits117q === hits017q, '点前=' + hits017q + ' 点后=' + hits117q + '（旧形状这里就少一条）');

      // 收回来那一半：命中层落到卡片之下，不许顺手把「点线断连线」这个功能废掉。
      const lpt17q = await linePt17q();
      const whoLine17q = await whoGets17q(lpt17q);
      await page.mouse.click(lpt17q.x, lpt17q.y);
      const hits217q = await hitCount17q();
      H.check(results, '线上离端口足够远的那一点照旧点得断：命中层落到卡片之下没把「点线断开连线」一起废掉',
        !!whoLine17q && whoLine17q.cls.indexOf('wf-cv-hit') >= 0 && hits217q === hits017q - 1,
        long(Object.assign(whoLine17q || { none: true }, { before: hits017q, after: hits217q, pt: lpt17q })));

      // 那一下断掉的只在这一窗的内存里：重新选中就照原样画回来，库里那条边没动。
      await show17o();
      const hits317q = await hitCount17q();
      const graph317q = (await wfDetail(wf17.id)) || {};
      H.check(results, '断掉的那条只在这一窗的内存里：重新选中之后画布照旧两条连线、库里那条边原样还在（不保存就不落库）',
        hits317q === hits017q && ((graph317q.edges) || []).length === hits017q,
        '画布=' + hits317q + ' 库里=' + ((graph317q.edges) || []).length + ' 起点=' + hits017q);

      // ── 17r) 第 32 轮 N-18：整表没读到的那一轮，右击「查看这一份站点工作流」照旧交出真步骤 ──
      //
      // 旧形状：详情那一路进门第一句读的是本地缓存 wfSiteFlows[nid]，读不到就当「这一枚还没生成」，
      // 一句「这一份还没生成，没有可看的步骤」把人挡在门外。而 wfLoadSiteFlows 每次现读之前先把那张表
      // 清空，整表断一次（超时、服务重启、那一轮读坏）留在手上的就是一份空表——角标、属性窗、轮询三处
      // 第 25 轮就改吃「当轮读数 + 病因」了，只剩详情还在拿「缓存里没有」当「库里没有」。
      // 单节点那一路接口本来分得清三档：交出整份／found:false 点名「还没生成」／那一行步骤坏了自己上 500。
      //
      // 这一支只截列表那一枪，详情接口照旧真跑，两条判据都是页面上看得见的差分：
      //   ① 弹层真的显形，逐格交出库里那一份（与同一时刻现问接口的读数逐格比，不拿缓存也不拿注入回包）；
      //   ② 全页不许出现那句「没有可看的步骤」——旧形状在这一格只会弹一句 toast，压根没有弹层。
      // 收回来那一半由最后一格钉：摘掉注入重选一次，同一枚角标自己回到「已验证 N 步」。
      const detailRows17r = () => page.evaluate(() => {
        const box = document.querySelector('.wf-flow-steps');
        if (!box) return null;
        return Array.from(box.querySelectorAll('tbody tr')).map((tr) =>
          Array.from(tr.querySelectorAll('td')).map((td) => (td.textContent || '').trim()));
      });
      const openDetail17r = async () => {
        const pt = await page.evaluate((id) => {
          const p = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + id + '"] .rf-cport.rf-out');
          if (!p) return null;
          p.scrollIntoView({ block: 'center', inline: 'center' });
          const r = p.getBoundingClientRect();
          return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
        }, nid17);
        if (pt) await page.mouse.click(pt.x, pt.y, { button: 'right' });
        await page.waitForSelector('.ui-ctx-item[data-ctx-act="detail"]', { state: 'visible', timeout: 5000 });
        await page.click('.ui-ctx-item[data-ctx-act="detail"]');
      };

      await page.route(isList17n, (route) => route.fulfill({
        status: 200, contentType: 'application/json',
        body: JSON.stringify({ ok: false, code: 'SITE_FLOW_LIST_FAILED', message: LIST_MSG17n })
      }));
      await reselect17n();
      const badgeBad17r = await until(async () => {
        const b = await badgeOf17o(nid17);
        return b && b.txt === '读不出来' ? b : null;
      }, 20000);
      H.check(results, '前置：整表这一轮确实没读到（A 的角标是「读不出来」，不是绿的「已验证」）',
        !!badgeBad17r && badgeBad17r.cls.indexOf(' ok') < 0, long(badgeBad17r || { timeout: true }));

      await openDetail17r();
      const rows17r = await until(async () => {
        const x = await detailRows17r();
        return x && x.length ? x : null;
      }, 10000);
      const flowNow17r = ((await jf17(flowUrl17o(nid17))).j || {}).data || {};
      const want17r = (flowNow17r.steps || []).map((s, i) => [String(i + 1), String(s.tool), String(s.summary || '')]);
      const got17r = (rows17r || []).map((r) => [r[0], r[1], r[2]]);
      H.check(results, '整表没读到的那一轮右击「查看这一份站点工作流」：弹层照旧显形，逐格交出库里那 ' + want17r.length + ' 步',
        !!rows17r && want17r.length === plan17.length &&
        JSON.stringify(got17r) === JSON.stringify(want17r),
        '弹层=' + long(got17r) + ' || 现问=' + long(want17r));
      const lie17r = await page.evaluate(() => (document.body.innerText || '').indexOf('没有可看的步骤') >= 0);
      H.check(results, '全页没有「这一份还没生成，没有可看的步骤」那一句：一次坏读不许被说成「库里没有这一份」',
        lie17r === false, '命中=' + lie17r + ' 弹层行数=' + (rows17r || []).length);
      H.check(results, '第一格参数列带得出那一枪的入口网址：详情交出的是能逐步核对的步，不是只有名字',
        (rows17r || []).length > 0 && String((rows17r[0] || [])[3] || '').indexOf(JOB17) >= 0,
        'args=' + long((rows17r || [])[0] || []));

      await page.evaluate(() => {
        const box = document.querySelector('.wf-flow-steps');
        const ov = box && box.closest ? box.closest('.dialog-overlay') : null;
        const x = ov ? ov.querySelector('.modal-head button.x') : null;
        if (x) x.click();
      });
      await page.unroute(isList17n);
      await reselect17n();
      const okBack17r = await until(async () => {
        const b = await badgeOf17o(nid17);
        return b && b.txt === '已验证 ' + plan17.length + ' 步' ? b : null;
      }, 20000);
      H.check(results, '摘掉注入再点同一条：A 自己回到「已验证 ' + plan17.length + ' 步」，那一次坏读没在页面上留读数',
        !!okBack17r && okBack17r.cls.indexOf(' ok') >= 0, long(okBack17r || { timeout: true }));

      // 17k) 收尾：删画布、摘夹具。留下的收件回执归假看板那个进程，进程一退就没了，不必清。
      const del17 = await jf17(BASE + '/api/ai/workflows/' + wf17.id, { method: 'DELETE' });
      H.check(results, '本节建的画布已删干净（不给调度器留一条 enabled 的自动工作流）',
        del17.status === 200, 'http=' + del17.status);
      try { fsx.unlinkSync(path.join(wd2, RESUME17)); } catch (e) { /* 夹具是本节的，摘不掉也只影响下一次冷跑 */ }
    }

    // ── 18) 第 20 轮 N-7／N-6：两处「读不出来」要说得出病因，且不许留着上一轮的读数 ──
    //
    // 这两支在健康服务上永远走不到，所以整节靠 page.route 造一次加载失败。
    // 信封是 200 + {ok:false}：api() 判的是信封里的 ok，HTTP 状态只进 ApiError.status，
    // 两者走的是同一条 ApiError；而真 500 会让 Chrome 自己往控制台记一条 Failed to load
    // resource，撞上本节末尾那条 console.error 零容忍护栏（第 8 轮实测）。真 500 的形状由 Go 侧钉。
    // 下面断言的那几句中文是产品自己写进页面的话，由生成脚本从 16f 现切后拼进来（不从记忆抄）。
    {
      // fetch 小工具在本节自己带：第 13 节那三件（jf/JH/brief／住在它那个 {}
      // 块里，按作用域取不到（实测 ReferenceError: jf is not defined）。
      const JH18 = { 'Content-Type': 'application/json' };
      const jf18 = async (url, opt) => {
        const r = await fetch(url, opt || {});
        let j = null;
        try { j = await r.json(); } catch (e) { j = null; }
        return { status: r.status, j: j || {} };
      };
      const brief18 = (o) => JSON.stringify(o).slice(0, 160);

      const mkN7 = await jf18(BASE + '/api/ai/workflows', {
        method: 'POST', headers: JH18,
        body: JSON.stringify({ name: 'e2e-stale-read', trigger: 'manual',
          graph: { nodes: [{ id: 'n_model18', type: 'wf_model', name: '模型思考' }], edges: [] } })
      });
      const wfN7 = mkN7.j.data || {};
      H.check(results, '本节自建一条工作流：左栏要先有一棵读得出数的树，清没清掉才看得出来',
        mkN7.status === 200 && !!wfN7.id, 'http=' + mkN7.status + ' ' + brief18(mkN7.j));

      const TREE_CAUSE = '工作流列表读不出来：';
      const TREE_EMPTY = '（空）';
      const WORKER_CAUSE = '（员工列表加载失败：';
      const LIST_MSG = 'e2e-list-read-failure';
      const WORKER_MSG = 'e2e-workers-read-failure';

      const treeText = () => page.evaluate(() => {
        const b = document.getElementById('wfWfList');
        return b ? (b.innerText || '') : '';
      });
      const isListUrl = (u) => u.pathname === '/api/ai/workflows';
      const isWorkersUrl = (u) => u.pathname === '/api/ai/workers';

      if (wfN7.id) {
        // 18a) N-7：读列表失败那一趟，左栏必须换成长相，而不是继续画着上一轮那棵树。
        await page.click('#wfReloadWfs');
        await page.waitForSelector('#wfWfList .wf-tleaf[data-id="' + wfN7.id + '"]', { timeout: 10000 });
        const beforeN7 = await treeText();
        await page.route(isListUrl, (route) => route.fulfill({
          status: 200, contentType: 'application/json',
          body: JSON.stringify({ ok: false, code: 'WORKFLOWS_LOAD_FAILED', message: LIST_MSG })
        }));
        await page.click('#wfReloadWfs');
        await page.waitForFunction((want) => {
          const b = document.getElementById('wfWfList');
          return !!b && (b.innerText || '').indexOf(want) >= 0;
        }, TREE_CAUSE, { timeout: 10000 }).catch(() => {});
        const badN7 = await treeText();
        await page.unroute(isListUrl);
        H.check(results, '读失败那一趟：左栏画的是后端点名的病因原文，不是「（空）」也不是「还没有工作流」',
          badN7.indexOf(TREE_CAUSE) >= 0 && badN7.indexOf(LIST_MSG) >= 0 &&
          badN7.indexOf(TREE_EMPTY) < 0, 'tree=' + badN7.slice(0, 140));
        H.check(results, '读失败那一趟：上一轮那棵树整棵清掉（还画着名字就会照着一条读不出数的去点）',
          beforeN7.indexOf('e2e-stale-read') >= 0 && badN7.indexOf('e2e-stale-read') < 0,
          'before=' + beforeN7.slice(0, 60) + ' after=' + badN7.slice(0, 60));

        // 18b) 摘掉注入后同一棵树要自己长回来：证明上面那次清零不是把左栏写死在病因文案上。
        await page.click('#wfReloadWfs');
        await page.waitForSelector('#wfWfList .wf-tleaf[data-id="' + wfN7.id + '"]', { timeout: 10000 });
        H.check(results, '摘掉注入后同一棵树又长回那条工作流（病因态不是一锤子把左栏清光）',
          (await treeText()).indexOf('e2e-stale-read') >= 0);
      }

      if (wfN7.id) {
        // 18c) N-6：员工列表读不出来时，那枚下拉要点名病因并禁用。
        // 先清空全局 S.workers：wfLoadWorkers 优先复用那份缓存，不清就永远不会真发这一枪。
        await page.evaluate(() => { if (window.S) S.workers = []; });
        await page.route(isWorkersUrl, (route) => route.fulfill({
          status: 200, contentType: 'application/json',
          body: JSON.stringify({ ok: false, code: 'WORKERS_LOAD_FAILED', message: WORKER_MSG })
        }));
        await page.click('#wfReloadWfs');
        await page.click('#wfWfList .wf-tleaf[data-id="' + wfN7.id + '"]');
        await page.waitForFunction(() => {
          const s = document.getElementById('wfWorker');
          return !!s && s.disabled === true;
        }, { timeout: 10000 }).catch(() => {});
        const dd = await page.evaluate(() => {
          const s = document.getElementById('wfWorker');
          return { disabled: !!(s && s.disabled), opts: s ? s.options.length : -1,
            txt: s && s.options[0] ? s.options[0].text : '' };
        });
        H.check(results, '员工列表读不出来：下拉点名病因并禁用，不是只剩「（未绑定）」装成一个员工也没有',
          dd.disabled === true && dd.opts === 1 &&
          dd.txt.indexOf(WORKER_CAUSE) >= 0 && dd.txt.indexOf(WORKER_MSG) >= 0, JSON.stringify(dd));

        // 18d) 摘掉注入后同一枚下拉装满真实员工：旧缺陷里那个 catch 从没跑到过，这里必须是活的。
        await page.unroute(isWorkersUrl);
        await page.evaluate(() => { if (window.S) S.workers = []; });
        await page.click('#wfReloadWfs');
        await page.click('#wfWfList .wf-tleaf[data-id="' + wfN7.id + '"]');
        await page.waitForFunction(() => {
          const s = document.getElementById('wfWorker');
          return !!s && s.disabled === false && s.options.length > 1;
        }, { timeout: 10000 }).catch(() => {});
        const back = await page.evaluate(() => {
          const s = document.getElementById('wfWorker');
          return { disabled: !!(s && s.disabled), opts: s ? s.options.length : -1,
            txt: s ? Array.prototype.map.call(s.options, (o) => o.text).join('|') : '' };
        });
        H.check(results, '摘掉注入后同一枚下拉装满真实员工（失败态不许是钉死在错误文案上的那一枚 option）',
          back.disabled === false && back.txt.indexOf('e2e-workflow') >= 0, JSON.stringify(back));

        const delN7 = await jf18(BASE + '/api/ai/workflows/' + wfN7.id, { method: 'DELETE' });
        H.check(results, '本节建的那条已删干净（不给下一次冷跑留下一棵会被误读成旧数的树）',
          delN7.status === 200, 'http=' + delN7.status);
      }
    }

    // —— 第 19 节（N-5）：cron 写法合法、日历上却找不到那一天（0 0 30 2 * = 2 月 30 日）——
    // 这一条链断在任何一处的外观都一样：填了表达式、界面什么都没说、后台一次没跑，
    // 用户只能读成「还没到点」。本节要钉的是两种读数长得不一样：
    //   排不出点 → 一句病因点名是哪一格填的那条表达式，且示警色真的算得出（不是只挂了 class）
    //   改好之后 → 病因行自己收回去、下次触发画出真实时刻（口径②：退化必须配「收回来」那一半）
    // 断言针脚以 ASCII 为准：表达式原文、间隔数字、--warning 换算出的 rgb。唯独「配上间隔」那一格两句病因只差中文，反向针脚只能拿产品那句（从 scheduler.go 现量切出，不手抄）。
    {
      const JH19 = { 'Content-Type': 'application/json' };
      const jf19 = async (url, opt) => {
        const r = await fetch(url, opt || {});
        let j = null;
        try { j = await r.json(); } catch (e) { j = null; }
        return { status: r.status, j: j || {} };
      };
      const brief19 = (o) => JSON.stringify(o).slice(0, 200);
      const DEAD_CRON = '0 0 30 2 *';   // 语法合法，但那一天不存在
      const GOOD_CRON = '0 9 * * *';    // 语法合法且每天命中一次
      const WF19 = BASE + '/api/ai/workflows';

      // #RRGGBB → 计算样式那种 rgb(...)：比较色值不比较文案，也不把色号抄进本节。
      const toRgb = (hex) => {
        const m = /#?([0-9a-fA-F]{6})/.exec(hex || '');
        if (!m) return '';
        const n = parseInt(m[1], 16);
        return 'rgb(' + ((n >> 16) & 255) + ', ' + ((n >> 8) & 255) + ', ' + (n & 255) + ')';
      };
      const pop19 = () => page.evaluate(() => {
        const txt = (id) => {
          const el = document.getElementById(id);
          return el ? (el.innerText || '').trim() : '';
        };
        const col = (id) => {
          const el = document.getElementById(id);
          return el ? getComputedStyle(el).color : '';
        };
        const vis = (id) => {
          const el = document.getElementById(id);
          return !!el && el.offsetParent !== null;
        };
        const plain = document.querySelector('#wfNodePopBody .wf-nc-note:not(.wf-trig-cause)');
        return {
          readback: txt('wfTrigReadback'), cause: txt('wfTrigCause'),
          causeColor: col('wfTrigCause'), readbackColor: col('wfTrigReadback'),
          plainColor: plain ? getComputedStyle(plain).color : '',
          warning: getComputedStyle(document.documentElement).getPropertyValue('--warning').trim(),
          readbackVisible: vis('wfTrigReadback'), causeVisible: vis('wfTrigCause')
        };
      });
      // 打开这条工作流并双击「开始」节点：触发策略那三格就挂在这枚节点上（判据见 wfCarriesTriggerPolicy）。
      const open19 = async (id) => {
        await page.click('#wfReloadWfs');
        await page.waitForSelector('#wfWfList .wf-tleaf[data-id="' + id + '"]', { timeout: 10000 });
        await page.click('#wfWfList .wf-tleaf[data-id="' + id + '"]');
        await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_start"]', { timeout: 10000 });
        await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_start"]');
        await page.waitForSelector('#wfTrigSel', { timeout: 10000 });
      };

      const mk19 = await jf19(WF19, {
        method: 'POST', headers: JH19,
        body: JSON.stringify({ name: 'e2e-cron-dead', trigger: 'auto', cron: DEAD_CRON, intervalSec: 0,
          graph: { nodes: [{ id: 'n19_start', type: 'wf_start', name: '开始' }], edges: [] } })
      });
      const wf19 = mk19.j.data || {};
      H.check(results, '合法却永不命中的 cron：保存不拒绝（语法确实没错，拦它等于把用户推去猜哪一段写坏了）',
        mk19.status === 200 && !!wf19.id, 'http=' + mk19.status + ' ' + brief19(mk19.j));

      if (wf19.id) {
        const dead = (await jf19(WF19 + '/' + wf19.id)).j.data || {};
        H.check(results, '详情信封带着病因，且点名说的就是那一格填进去的表达式（不是泛指「配置有误」）',
          (dead.nextRunCause || '').indexOf(DEAD_CRON) >= 0, brief19({ cause: dead.nextRunCause }));
        H.check(results, '这条此刻确实没被排上任何触发点（病因与 next_run_at=0 必须同时成立，缺一边就是假话）',
          (Number(dead.nextRunAt) || 0) === 0, 'nextRunAt=' + dead.nextRunAt);

        await open19(wf19.id);
        const p1 = await pop19();
        H.check(results, '属性窗里那句病因画到页上了，且带着那条表达式原文（后端发了、前端也得接得住）',
          p1.cause.indexOf(DEAD_CRON) >= 0, brief19(p1));
        H.check(results, '病因行与下次触发读数行长得不一样：一条有警示色、一条没有（只挂 class 不算看得见）',
          !!p1.warning && toRgb(p1.warning) === p1.causeColor && p1.plainColor !== p1.causeColor,
          brief19({ warning: p1.warning, causeColor: p1.causeColor, plainColor: p1.plainColor }));
        H.check(results, '排不出点时读数行不许画一串裸毫秒（那不是人读得出的时刻）',
          !!p1.readback && !/\d{12,}/.test(p1.readback), brief19({ readback: p1.readback }));

        // 切到「手动触发」：整格自动配置（含那两行读数）必须收起。挂在 #wfAutoWrap 外面会得到一条
        // 常驻文本——手动触发的工作流照样写着「下次自动触发」。
        await page.evaluate(() => {
          const s = document.getElementById('wfTrigSel');
          s.value = 'manual';
          s.dispatchEvent(new Event('change'));
        });
        const p2 = await pop19();
        H.check(results, '切到手动触发，两行读数一起收起（回带画在自动那一格里，不是常驻行）',
          p2.readbackVisible === false && p2.causeVisible === false, brief19(p2));
        await page.evaluate(() => {
          const s = document.getElementById('wfTrigSel');
          s.value = 'auto';
          s.dispatchEvent(new Event('change'));
        });

        // 退化要配「收回来」那一半：给它一个已设的间隔，病因必须改成「按这个间隔跑」，
        // 而不是继续写着不会自动触发（旧形状连 IntervalSec 都不看，那条工作流静默永不触发）。
        const put19 = (body) => jf19(WF19 + '/' + wf19.id, { method: 'PUT', headers: JH19, body: JSON.stringify(body) });
        const graph19 = { nodes: [{ id: 'n19_start', type: 'wf_start', name: '开始' }], edges: [] };
        await put19({ name: 'e2e-cron-dead', enabled: true, trigger: 'auto', cron: DEAD_CRON, intervalSec: 600, graph: graph19 });
        await open19(wf19.id);
        const p3 = await pop19();
        H.check(results, '配上间隔后病因改口按间隔跑（点名那个数），不再说这条不会自动触发',
          p3.cause.indexOf('600') >= 0 && p3.cause.indexOf('这一条不会自动触发') < 0, brief19({ cause: p3.cause }));
        const iv3 = (await jf19(WF19 + '/' + wf19.id)).j.data || {};
        H.check(results, '回落不是嘴上说说：库里真的排上了下次触发时刻（有间隔就按间隔跑，不再静默）',
          (Number(iv3.nextRunAt) || 0) > 0, 'nextRunAt=' + iv3.nextRunAt);

        // 换成一条会命中的 cron：病因行必须自己消失，读数行画出真实时刻。
        await put19({ name: 'e2e-cron-dead', enabled: true, trigger: 'auto', cron: GOOD_CRON, intervalSec: 0, graph: graph19 });
        const healthy = await until(async () => {
          const d = (await jf19(WF19 + '/' + wf19.id)).j.data || {};
          return (!d.nextRunCause && (Number(d.nextRunAt) || 0) > 0) ? d : null;
        }, 20000);
        H.check(results, '改成会命中的 cron 之后病因清空、下次触发排上（读时派生跟着当前两格走，不留旧账）',
          !!healthy, brief19(healthy || { timeout: true }));
        await open19(wf19.id);
        const p4 = await pop19();
        H.check(results, '健康那支页面上没有病因行（每一次健康读都带橙色警告就是把没退化画成退化）',
          p4.cause === '', brief19({ cause: p4.cause }));
        H.check(results, '读数行画出的是格式化时刻（含数字、含分隔符），不是空串也不是裸毫秒',
          /\d/.test(p4.readback) && /\d{2}/.test(p4.readback) && !/\d{12,}/.test(p4.readback),
          brief19({ readback: p4.readback }));

        // 收尾：停用再删干净，不给下一次冷跑留一条会自己按 cron 跑的工作流。
        await jf19(WF19 + '/' + wf19.id + '/toggle', { method: 'POST', headers: JH19, body: JSON.stringify({ enabled: false }) });
        const del19 = await jf19(WF19 + '/' + wf19.id, { method: 'DELETE' });
        H.check(results, '本节建的那条已停用并删干净（自动触发的存量行不该留下一次冷跑的变量）',
          del19.status === 200, 'http=' + del19.status);
      }
    }

    // 第 14 节故意把盘上那份 boards.json 写坏，页面因此真吃到一次 500。Chrome 对任何非 2xx
    // 资源都会自记一条 "Failed to load resource"，那是浏览器噪音、不是应用异常（与 verify_local_queue
    // 的 409、verify_file_tree_refresh 的 ERR_FAILED 同一口径）：所以只放行那一刀之后这一段里的这一类，
    // 一刀之前零容忍，Uncaught / TypeError 一律判红。boards500Base 还是 -1（那一刀没落下去）时不放行任何一条。
    const brdNoiseFrom = boards500Base < 0 ? h.errors.length : boards500Base;
    const brdNoise = h.errors.slice(brdNoiseFrom).filter((e) => !/Failed to load resource/.test(String(e)));
    const restErrs = h.errors.slice(0, brdNoiseFrom).concat(brdNoise);
    H.check(results, 'console.error = 0（第 14 节故意吃的那一次 500 除外，其余零容忍）',
      restErrs.length === 0, restErrs.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
