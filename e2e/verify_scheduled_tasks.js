// 验证【定时任务面板：通用任务画布（cron 驱动）】
//
//   0) 更多菜单里有「定时任务」入口；worker 编辑窗已无微信出口（迁移 + 防复发）
//   1) 打开面板：空状态（#stEmpty 可见、#stEdit 隐藏、列表「还没有任务」）
//   2) 点「新建」：空画布（动态加节点）+ 未落库只有 保存（删除/立即运行隐藏）；空画布保存被校验拦截（内联红字）；
//      点标题带右端关闭 × 回空态；从右侧「节点」面板加 触发器+通知 成链（触发器限 1，加了条目即隐藏）；
//      卡片与节点面板必须复用 agentloop 那套 .rf-cnode / .rf-cpal-item（同构护栏）；
//      编辑区顶行是 42px 任务标题带（与左栏头部同高同色，带里只有关闭 ×）；
//      名称/启用/删除/立即运行/保存住带下那条表单行（名称=有底有框的 320×36 定宽输入框、行首
//      留 24px 空隙，占位「请输入任务名称（例：每日早报推送）」；启用=38×22 开关药丸，紧跟
//      名称框；保存=蓝底主钮、与输入框同高）——原「取消」已整颗删除，× 是唯一出口；
//      其下是「画布 / 运行记录」两页签，默认停在画布、互斥显形（2026-10-31 换形）
//   3) 双击触发器弹属性改 cron → 双击 notify 弹属性勾选承接 worker → 录入名称保存 POST：
//      落库生效，且 GET 详情的画布含 cron_trigger + notify 节点、notify.workerIds 含目标 worker
//   4) 启停护栏：停用保存 → GET enabled=false；再勾选保存 → enabled=true；×=回空态
//   5) 立即运行：点「立即运行」→ GET runs 至少一条、triggerReason=manual；面板渲染运行记录表
//   6) 删除：确认对话框 → DELETE → GET 列表不再含该任务；面板回到空状态
//   7) console.error = 0、pageerror = 0
//
// 与旧套件（微信自动回复监听启停）的差别：面板已从「全局微信配置 + 监听按钮」泛化为
// 「cron + 任务画布（触发器/微信读取/通知节点）」的通用 CRUD；本套只验通用画布这条主链路。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_scheduled_tasks.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
process.env.NO_PROXY = '*';
process.env.no_proxy = '*';
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8369';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

const getJson = async (url) => {
  const r = await fetch(url);
  const j = await r.json();
  return (j && j.data) || {};
};
const taskList = () => getJson(BASE + '/api/ai/scheduled-tasks');
const taskDetail = (id) => getJson(BASE + '/api/ai/scheduled-tasks/' + id);
const taskRuns = (id) => getJson(BASE + '/api/ai/scheduled-tasks/' + id + '/runs');

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// 轮询直到条件满足或超时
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

    // ── 0) 入口存在 + worker 编辑窗已无微信出口 ──
    const menuEntry = await page.evaluate(() => {
      const it = document.getElementById('tsMenuTasks');
      return it ? { exists: true, txt: (it.innerText || '').trim() } : { exists: false, txt: '' };
    });
    H.check(results, '更多菜单里有「定时任务」入口(#tsMenuTasks)',
      menuEntry.exists && menuEntry.txt.indexOf('定时任务') >= 0, JSON.stringify(menuEntry));

    const removed = await page.evaluate(() => {
      const q = (s) => !!document.querySelector(s);
      const cats = Array.from(document.querySelectorAll('#modalWorker .wm-cat-item'))
        .map((n) => (n.innerText || '').trim());
      return {
        tab: q('#modalWorker .wm-cat-item[data-cat="wechat"]'),
        panel: q('#modalWorker .wm-pane[data-panel="wechat"]'),
        wechatCat: cats.some((t) => t.indexOf('微信') >= 0)
      };
    });
    H.check(results, 'worker 编辑窗已删除微信页签/面板/分类（迁移 + 防复发）',
      !removed.tab && !removed.panel && !removed.wechatCat, JSON.stringify(removed));

    // 等 worker 列表进入全局 S.workers（notify 节点多选依赖它）
    await page.waitForFunction(() => window.S && Array.isArray(S.workers) && S.workers.length > 0,
      { timeout: 10000 }).catch(() => {});

    // ── 1) 打开面板：空状态 ──
    await page.click('#tsMenuBtn');
    await page.waitForSelector('#tsMenuTasks', { state: 'visible', timeout: 5000 });
    await page.click('#tsMenuTasks');
    await page.waitForFunction(() => {
      const m = document.getElementById('modalScheduledTasks');
      return !!m && m.hidden === false && getComputedStyle(m).display !== 'none';
    }, { timeout: 8000 });
    // 等左栏首帧渲染完成：stLoadTasks 是异步 GET，面板一显示就读 #stTaskList 会读到空串
    // （空列表的「还没有任务」也一样要等这次回包才画出来）。
    await page.waitForFunction(() => {
      const l = document.getElementById('stTaskList');
      return !!l && l.children.length > 0;
    }, { timeout: 5000 }).catch(() => {});

    const empty0 = await page.evaluate(() => {
      const m = document.getElementById('modalScheduledTasks');
      return {
        emptyShown: !document.getElementById('stEmpty').hidden,
        editHidden: document.getElementById('stEdit').hidden,
        listNote: (document.getElementById('stTaskList').innerText || '').indexOf('还没有任务') >= 0,
        // 计算样式回归护栏（2026-10-14 版式乱根因：.modal-body 的 column 泄漏 + hidden 被 display 压过）
        editComputedDisplay: getComputedStyle(document.getElementById('stEdit')).display,
        bodyFlexDir: getComputedStyle(document.querySelector('.st-body')).flexDirection
      };
    });
    H.check(results, '初始空状态：#stEmpty 可见、#stEdit 隐藏',
      empty0.emptyShown && empty0.editHidden, JSON.stringify(empty0));
    H.check(results, '版式护栏：#stEdit 隐藏时计算 display=none、.st-body 为 row',
      empty0.editComputedDisplay === 'none' && empty0.bodyFlexDir === 'row', JSON.stringify(empty0));
    H.check(results, '空态不挂操作按钮：保存/删除都在隐藏的编辑器内（#stEdit display=none）',
      empty0.editComputedDisplay === 'none', 'editDisplay=' + empty0.editComputedDisplay);
    H.check(results, '初始列表显示「还没有任务」', empty0.listNote, JSON.stringify(empty0));

    // ── 1b) 左栏头部 + 拖动条 + 空提示（2026-10-31 换形成工作台员工栏同款）──
    // 头部的形状复用工作台的 .session-header（42px 标题栏 + 标题 + 搜索 + 两枚 26px 图标钮），
    // 左栏与编辑器之间是 6px col-resize 拖动条（宽度写 .st-body 上的 --st-rail-w），
    // 空提示居中、背景换成 --panel(#2B2B2B)。三件都没有编译期信号，钉成契约防回退。
    const rail = await page.evaluate(() => {
      const q = (s) => document.querySelector(s);
      const body = q('.st-body');
      const pane = q('.st-list-pane');
      const bar = q('#stRailResizer');
      const head = q('.st-list-pane .session-header');
      const empty = q('#stEmpty');
      const edit = q('.st-edit-pane');
      const er = empty.getBoundingClientRect();
      const ir = edit.getBoundingClientRect();
      // 编辑器的内距左右不对称（左 0：画布贴拖动条；右 18），居中判据按**内容盒**算，
      // 否则量的是边框盒中心，会把 9px 的固有偏移读成「没居中」。
      const ics = getComputedStyle(edit);
      const contentCx = (ir.left + parseFloat(ics.paddingLeft) + ir.right - parseFloat(ics.paddingRight)) / 2;
      const contentCy = (ir.top + parseFloat(ics.paddingTop) + ir.bottom - parseFloat(ics.paddingBottom)) / 2;
      const title = q('.st-list-pane .session-header-title');
      return {
        headH: getComputedStyle(head).height,
        headBg: getComputedStyle(head).backgroundColor,
        title: ((title && title.textContent) || '').trim(),
        search: !!q('#stTaskSearch'),
        newBtn: !!q('#stNewTask'),
        reloadBtn: !!q('#stReloadTasks'),
        barW: bar.getBoundingClientRect().width,
        barCursor: getComputedStyle(bar).cursor,
        barBg: getComputedStyle(bar).backgroundColor,
        paneBg: getComputedStyle(pane).backgroundColor,
        paneW: Math.round(pane.getBoundingClientRect().width),
        railVar: body.style.getPropertyValue('--st-rail-w'),
        emptyCenteredX: Math.abs((er.left + er.right) / 2 - contentCx) < 2,
        emptyCenteredY: Math.abs((er.top + er.bottom) / 2 - contentCy) < 2
      };
    });
    H.check(results, '左栏头部与工作台同款：42px 标题栏 + 标题「任务」+ 搜索 + 两枚图标钮',
      rail.headH === '42px' && rail.headBg === 'rgb(60, 63, 65)' && rail.title === '任务'
        && rail.search && rail.newBtn && rail.reloadBtn, JSON.stringify(rail));
    H.check(results, '左右分栏：左栏 --panel 底 + 6px col-resize 拖动条 + 空提示水平/垂直居中',
      rail.paneBg === 'rgb(43, 43, 43)' && rail.barW === 6 && rail.barCursor === 'col-resize'
        && rail.barBg === 'rgb(60, 63, 65)' && rail.emptyCenteredX && rail.emptyCenteredY,
      JSON.stringify(rail));
    // 拖动条真的能改左栏宽度（写 --st-rail-w，窄栏上限内以指针位移换算）
    const barBox = await page.evaluate(() => {
      const r = document.getElementById('stRailResizer').getBoundingClientRect();
      return { x: r.x, y: r.y, w: r.width, h: r.height };
    });
    await page.mouse.move(barBox.x + barBox.w / 2, barBox.y + barBox.h / 2);
    await page.mouse.down();
    await page.mouse.move(barBox.x + barBox.w / 2 + 60, barBox.y + barBox.h / 2, { steps: 6 });
    await page.mouse.up();
    await page.waitForTimeout(200);
    const dragged = await page.evaluate(() => {
      const body = document.querySelector('.st-body');
      const pane = document.querySelector('.st-list-pane');
      return {
        railVar: body.style.getPropertyValue('--st-rail-w'),
        paneW: Math.round(pane.getBoundingClientRect().width)
      };
    });
    H.check(results, '拖动分隔条：左栏宽度按 --st-rail-w 变宽（+60px 量级）',
      parseInt(dragged.railVar, 10) >= rail.paneW + 55 && dragged.paneW === parseInt(dragged.railVar, 10),
      JSON.stringify(dragged) + ' 起始=' + rail.paneW);

    // ── 2) 新建任务：空画布（动态加节点） ──
    await page.click('#stNewTask');
    await page.waitForTimeout(300);
    const newDefaults = await page.evaluate(() => ({
      editShown: !document.getElementById('stEdit').hidden,
      emptyHidden: document.getElementById('stEmpty').hidden,
      name: document.getElementById('stName').value,
      enabled: document.getElementById('stEnabled').checked,
      popHidden: document.getElementById('stNodePop').hidden,
      canvasEmpty: !!document.querySelector('#stCanvas .st-cv-empty'),
      addTriggerShown: document.getElementById('stAddTrigger').hidden === false,
      // 同构护栏：加节点必须走 agentloop 的「节点面板条目」，不是一排按钮
      palItems: Array.from(document.querySelectorAll('#stPalette .rf-cpal-item')).map((n) => n.getAttribute('data-stype')),
      delDisplay: getComputedStyle(document.getElementById('stDelete')).display,
      runDisplay: getComputedStyle(document.getElementById('stRunNow')).display,
      saveDisplay: getComputedStyle(document.getElementById('stSave')).display
    }));
    H.check(results, '新建后编辑器可见、空状态隐藏',
      newDefaults.editShown && newDefaults.emptyHidden, JSON.stringify(newDefaults));
    H.check(results, '新建默认：空画布引导 + 可加触发器 + 未落库只有 保存（删除/立即运行隐藏）',
      newDefaults.canvasEmpty && newDefaults.addTriggerShown
        && newDefaults.delDisplay === 'none' && newDefaults.runDisplay === 'none'
        && newDefaults.saveDisplay !== 'none',
      JSON.stringify(newDefaults));
    H.check(results, '加节点方式与 agentloop 同构：右侧节点面板渲染 .rf-cpal-item 三条',
      newDefaults.palItems.join(',') === 'cron_trigger,wechat_read,notify', JSON.stringify(newDefaults.palItems));

    // ── 2a) 任务标题带 + 表单行（2026-10-31 方案 B/C：带里只留关闭 ×，录入行是真输入框 + 开关）──
    // 标题带与左栏 .session-header 同高同色 → 窗顶两条横带连成一条；带里只有右端一枚 26px 关闭 ×；
    // 名称/启用/删除/立即运行/保存全住 .st-form 那一行，夹在标题带与页签之间；
    // 名称是有底有框的输入框（基准 320、可长到吃满中段空档 / 36px / --input-bg / --border-strong），
    // 启用是开关药丸（38×22）。
    // 这几件都是纯视觉承诺、没有编译期信号，钉成契约防回退。
    const band = await page.evaluate(() => {
      const q = (s) => document.querySelector(s);
      const tb = q('#modalScheduledTasks .st-toolbar');
      const form = q('#modalScheduledTasks .st-form');
      const tabs = q('#modalScheduledTasks .st-tabs');
      const name = q('#stName');
      const close = q('#stClose');
      const sw = q('#stEnabled');
      const lh = q('.st-list-pane .session-header');
      const cs = getComputedStyle(name);
      const scs = getComputedStyle(sw);
      const knob = getComputedStyle(sw, '::after');
      const tbR = tb.getBoundingClientRect(), fR = form.getBoundingClientRect();
      const tR = tabs.getBoundingClientRect(), cR = close.getBoundingClientRect();
      const nR = name.getBoundingClientRect(), sR = sw.getBoundingClientRect();
      const swLabelR = sw.closest('.st-enabled-chk').getBoundingClientRect();
      const save = q('#stSave');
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
        saveLast: form.lastElementChild === q('#stSave'),
        nameW: Math.round(nR.width),
        nameH: Math.round(nR.height),
        // 2026-10-31 用户裁定（照截图）：名称框定宽 320、行首留 24px 空隙，启用与保存紧跟其后。
        // .spacer 不许回来；名称框→开关、开关→保存两处空档都不超过 20px（14 = 6 间距 + 标签左内距）。
        formPadLeft: fcs.paddingLeft,
        nameLeftInRow: Math.round(nR.left - fR.left),
        gapNameToSwitch: Math.round(swLabelR.left - nR.right),
        gapSwitchToSave: Math.round(svR.left - swLabelR.right),
        hasSpacer: !!form.querySelector('.spacer'),
        hasCancel: !!form.querySelector('#stCancel'),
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
    H.check(results, '任务标题带与左栏头部同高同色（42px / --titlebar），带里只有关闭 ×',
      band.h === '42px' && band.bg === 'rgb(60, 63, 65)'
        && band.leftHeadH === band.h && band.leftHeadBg === band.bg
        && band.bandKids === 'stClose', JSON.stringify(band));
    H.check(results, '关闭 × 是 26px 图标钮、落在标题带右端（距右沿 ≤12px，同左栏那两枚）',
      band.closeW === 26 && band.closeH === 26
        && band.closeGapToRight >= 0 && band.closeGapToRight <= 12, JSON.stringify(band));
    H.check(results, '名称与操作下移到表单行：夹在标题带之下、页签之上，名称首、保存末',
      band.formTop >= band.bandBottom && band.formBottom <= band.tabsTop
        && band.nameInForm && band.saveLast, JSON.stringify(band));
    H.check(results, '名称是真输入框：320×36 + --input-bg 底 + 1px --border-strong + 6px 圆角 + 占位提示',
      band.nameW === 320 && band.nameH === 36
        && band.nameBg === 'rgb(60, 63, 65)' && band.nameBorder === 'rgb(78, 82, 84)'
        && band.nameRadius === '6px' && band.nameFontSize === '13px'
        && band.placeholder === '请输入任务名称（例：每日早报推送）', JSON.stringify(band));
    // 2026-10-31 用户裁定（照截图再改一版）：名称框收回定宽 320、行首留 24px 空隙，启用与保存
    // 紧跟在名称框后（右侧余下的空区就是留白）；弹性空档 .spacer 不许回来，两处空档都 ≤20px。
    H.check(results, '行的版式：名称框定宽 320、行首留 24px 空隙，启用与保存紧跟其后（空档 ≤20px、没有 .spacer）',
      band.nameW === 320 && band.formPadLeft === '24px' && band.nameLeftInRow === 24
        && band.gapNameToSwitch <= 20 && band.gapSwitchToSave <= 20
        && band.hasSpacer === false,
      JSON.stringify({ nameW: band.nameW, padLeft: band.formPadLeft, nameLeft: band.nameLeftInRow,
        gap1: band.gapNameToSwitch, gap2: band.gapSwitchToSave, spacer: band.hasSpacer }));
    H.check(results, '启用是开关药丸不是勾选框：38×22、选中填 --accent、18px 白点',
      band.switchW === 38 && band.switchH === 22
        && band.switchBg === 'rgb(74, 134, 232)' && band.switchRadius === '999px'
        && band.knobW === '18px' && band.knobBg === 'rgb(255, 255, 255)', JSON.stringify(band));
    H.check(results, '保存：与输入框同高 36（蓝底主钮）；「取消」已整颗删除，行内没有 #stCancel',
      band.saveH === 36 && band.saveBg === 'rgb(74, 134, 232)' && band.hasCancel === false,
      JSON.stringify({ saveH: band.saveH, saveBg: band.saveBg, hasCancel: band.hasCancel }));

    // ── 2b) 编辑区页签：画布 / 运行记录（2026-10-31 用户裁定：运行记录换成页签，
    //        形状照知识库管理面板的 .kbmp-tab 那套）──
    // 两格互斥、默认停在「画布」；活动页签用 --editor-bg 填充，与内容格同底连成一片，
    // 条底是面板灰 --panel。这三件都没有编译期信号，钉成契约防回退。
    const tabInit = await page.evaluate(() => {
      const tabs = Array.from(document.querySelectorAll('#modalScheduledTasks .st-tab'));
      const strip = document.querySelector('#modalScheduledTasks .st-tabs');
      const active = document.querySelector('#modalScheduledTasks .st-tab.active');
      const d = (s) => getComputedStyle(document.querySelector(s)).display;
      return {
        labels: tabs.map((t) => (t.textContent || '').trim()).join(','),
        activeKey: active ? active.getAttribute('data-sttab') : '',
        stripBg: getComputedStyle(strip).backgroundColor,
        activeBg: active ? getComputedStyle(active).backgroundColor : '',
        canvasPane: d('.st-pane[data-stpane="canvas"]'),
        runsPane: d('.st-pane[data-stpane="runs"]')
      };
    });
    H.check(results, '编辑区两页签：画布 / 运行记录，默认停在画布（运行记录格隐藏）',
      tabInit.labels === '画布,运行记录' && tabInit.activeKey === 'canvas'
        && tabInit.canvasPane === 'flex' && tabInit.runsPane === 'none', JSON.stringify(tabInit));
    H.check(results, '页签形状与知识库管理面板一致：条底 --panel、活动页签 --editor-bg',
      tabInit.stripBg === 'rgb(43, 43, 43)' && tabInit.activeBg === 'rgb(30, 30, 30)',
      JSON.stringify(tabInit));

    // 点「运行记录」→ 两格互换
    await page.click('#modalScheduledTasks .st-tab[data-sttab="runs"]');
    await page.waitForTimeout(150);
    const tabRuns = await page.evaluate(() => {
      const d = (s) => getComputedStyle(document.querySelector(s)).display;
      return {
        activeKey: document.querySelector('#modalScheduledTasks .st-tab.active').getAttribute('data-sttab'),
        canvasPane: d('.st-pane[data-stpane="canvas"]'),
        runsPane: d('.st-pane[data-stpane="runs"]'),
        refreshShown: d('#stRefreshRuns') !== 'none'
      };
    });
    H.check(results, '点「运行记录」：画布格隐藏、运行记录格显形且刷新钮可点、页签高亮跟手',
      tabRuns.activeKey === 'runs' && tabRuns.canvasPane === 'none' && tabRuns.runsPane === 'flex'
        && tabRuns.refreshShown, JSON.stringify(tabRuns));
    // 切回「画布」：后面双击节点 / 量连线都要求画布显形
    await page.click('#modalScheduledTasks .st-tab[data-sttab="canvas"]');
    await page.waitForTimeout(150);

    // 空名称直接保存 → 校验拦截（不落库、**不出文字**）：名称框描红 + 焦点回到名称框
    // （2026-10-31 用户裁定：这类错误不再写「请先录入任务名称」；红边 = #stName 上的 .err，
    //  --cv-err #f0524f 现算成 rgb(240, 82, 79)，且要压过刚聚焦的蓝框）
    await page.click('#stSave');
    await page.waitForTimeout(400);
    const blocked = await page.evaluate(() => {
      const h = document.getElementById('stSaveHint');
      const n = document.getElementById('stName');
      return {
        hintTxt: (h ? h.textContent : '').trim(),
        hintShown: h ? getComputedStyle(h).display !== 'none' : true,
        errCls: n.classList.contains('err'),
        borderTop: getComputedStyle(n).borderTopColor,
        focused: document.activeElement === n,
        listEmpty: (document.getElementById('stTaskList').innerText || '').indexOf('还没有任务') >= 0
      };
    });
    H.check(results, '保存校验：名称为空 → 不出文字，名称框描红（rgb(240, 82, 79)）+ 焦点回到名称框，且不落库',
      blocked.hintTxt === '' && blocked.hintShown === false && blocked.errCls
        && blocked.borderTop === 'rgb(240, 82, 79)' && blocked.focused && blocked.listEmpty,
      JSON.stringify(blocked));
    // 一敲键盘红框就撤（回到常态描边），否则用户改了名字还以为自己没改。
    // 必须等 150ms 的 border-color 过渡走完再量：120ms 时读到的是中间的 rgb(75,134,231)。
    await page.type('#stName', 'x');
    await page.waitForTimeout(400);
    const errCleared = await page.evaluate(() => {
      const n = document.getElementById('stName');
      return { errCls: n.classList.contains('err'), borderTop: getComputedStyle(n).borderTopColor };
    });
    H.check(results, '敲字即撤红框：.err 摘掉、描边回到聚焦蓝（rgb(74, 134, 232)）',
      !errCleared.errCls && errCleared.borderTop === 'rgb(74, 134, 232)', JSON.stringify(errCleared));
    await page.fill('#stName', '');

    // ── 2b) 新建态点标题带右端的关闭 × = 丢弃新建，回空态 ──
    await page.click('#stClose');
    await page.waitForTimeout(200);
    const afterClose = await page.evaluate(() => ({
      emptyShown: !document.getElementById('stEmpty').hidden,
      editHidden: document.getElementById('stEdit').hidden
    }));
    H.check(results, '新建态点关闭 ×：回空态',
      afterClose.emptyShown && afterClose.editHidden, JSON.stringify(afterClose));
    await page.click('#stNewTask');
    await page.waitForTimeout(200);

    // 动态加节点（点右侧节点面板条目）：触发器（限 1，加了条目即隐藏）+ 通知
    await page.click('#stAddTrigger');
    await page.click('#stAddNotify');
    await page.waitForTimeout(200);
    const added = await page.evaluate(() => {
      const c = document.querySelector('#stCanvas .rf-cnode');
      const cs = c ? getComputedStyle(c) : null;
      return {
        triggerHidden: document.getElementById('stAddTrigger').hidden,
        cards: Array.from(document.querySelectorAll('#stCanvas .rf-cnode')).map((n) => n.getAttribute('data-node-type')),
        // 卡片样式与 agentloop 同构：类名 rf-cnode + 盒 96×80 + 内有 .rf-cbody>.rf-cicon
        cardCls: c ? c.className : '',
        w: cs ? cs.width : '', h: cs ? cs.height : '',
        hasBody: !!document.querySelector('#stCanvas .rf-cnode .rf-cbody .rf-cicon'),
        ports: document.querySelectorAll('#stCanvas .rf-cnode .rf-cport').length,
        edges: document.querySelectorAll('#stCanvas .st-cv-edge').length
      };
    });
    H.check(results, '动态加节点：触发器+通知成链，触发器条目随之隐藏',
      added.triggerHidden && added.cards.join(',') === 'cron_trigger,notify', JSON.stringify(added));
    H.check(results, '卡片与 agentloop 同构：.rf-cnode 96×80 + .rf-cbody>.rf-cicon + 每节点两端口',
      added.w === '96px' && added.h === '80px' && added.hasBody && added.ports === 4,
      JSON.stringify(added));
    H.check(results, '自动成链：加第二个节点后画布出现 1 条连线',
      added.edges === 1, JSON.stringify(added));

    // ── 3) 双击触发器 → 属性弹窗改 cron；双击 notify → 勾 worker；保存 ──
    await page.dblclick('#stCanvas .rf-cnode[data-node-type="cron_trigger"]');
    await page.waitForSelector('#stNodePop:not([hidden])', { timeout: 5000 });
    const popMeta = await page.evaluate(() => ({
      title: document.getElementById('stNodePopTitle').textContent,
      cron: document.getElementById('stCron').value,
      strategy: document.getElementById('stStrategy').value
    }));
    H.check(results, '双击触发器弹出属性弹窗（标题/cron 默认值/会话策略=new）',
      popMeta.title.indexOf('触发器') >= 0 && popMeta.cron === '0 9 * * *' && popMeta.strategy === 'new',
      JSON.stringify(popMeta));
    await page.fill('#stCron', '*/5 * * * *');
    await page.click('#stNodePopCancel');
    await page.waitForTimeout(200);

    // 双击 notify 节点弹出 worker 多选 + 提示词
    await page.dblclick('#stCanvas .rf-cnode[data-node-type="notify"]');
    await page.waitForSelector('#stNodePop:not([hidden])', { timeout: 5000 });
    const hasWorkerChk = await page.evaluate((wid) => {
      const cb = document.querySelector('#stNodePopBody input[data-wid="' + wid + '"]');
      return !!cb;
    }, WID);
    H.check(results, '双击 notify 弹出属性弹窗并渲染出承接 worker 勾选项',
      hasWorkerChk, 'wid=' + WID);
    if (hasWorkerChk) {
      await page.click('#stNodePopBody input[data-wid="' + WID + '"]');
    }
    // checkbox 宽度必须在弹窗【打开】时量（关掉后 display:none → offsetWidth 恒 0）
    const cbWidth = await page.evaluate(() => {
      const cb = document.querySelector('#stNodePopBody input[data-wid]');
      return cb ? getComputedStyle(cb).width : 'NO-CB';
    });
    await page.fill('#stPrompt', '请执行任务：{{task}}（触发于 {{time}}）');
    await page.click('#stNodePopCancel');
    await page.waitForTimeout(200);
    // 计算样式护栏：弹窗关掉必须真藏住（hidden 被 display:flex 压过是本次回归根因之一）。
    const popGuard = await page.evaluate(() =>
      getComputedStyle(document.getElementById('stNodePop')).display);
    H.check(results, '版式护栏：属性弹窗关闭后计算 display=none；checkbox=16px',
      popGuard === 'none' && cbWidth === '16px', 'pop=' + popGuard + ' cb=' + cbWidth);

    await page.fill('#stName', 'e2e-cron-task');
    await page.click('#stSave');
    const listReady = await page.waitForFunction(() => {
      const t = document.getElementById('stTaskList');
      return t && t.querySelector('.st-task-item');
    }, { timeout: 10000 }).then(() => true).catch(() => false);
    H.check(results, '保存后左侧任务列表出现条目', listReady, 'listReady=' + listReady);

    const created = await until(async () => {
      const list = await taskList();
      const arr = list.tasks || [];
      return arr.find((t) => t.name === 'e2e-cron-task') || null;
    });
    H.check(results, 'GET /scheduled-tasks 含刚建的任务', !!created,
      created ? ('id=' + created.id) : '未找到');
    if (created) {
      const det = await taskDetail(created.id);
      const nodes = det.nodes || [];
      const types = nodes.map((n) => n.type);
      const notify = nodes.find((n) => n.type === 'notify');
      const wk = (notify && notify.config && notify.config.workerIds) || [];
      H.check(results, '详情画布含 cron_trigger 节点', types.indexOf('cron_trigger') >= 0,
        JSON.stringify(types));
      H.check(results, '详情画布含 notify 节点', types.indexOf('notify') >= 0,
        JSON.stringify(types));
      H.check(results, 'notify.workerIds 含目标 worker', wk.indexOf(WID) >= 0,
        JSON.stringify(wk) + ' wid=' + WID);
      H.check(results, '保存后返回 nextRunAt（调度器已算）', !!det.nextRunAt,
        'nextRunAt=' + det.nextRunAt);

      // ── 4) 启停护栏：先停用 ──
      await page.uncheck('#stEnabled');
      await page.click('#stSave');
      const disabled = await until(async () => {
        const d = await taskDetail(created.id);
        return d.enabled === false ? d : null;
      });
      H.check(results, '取消启用保存后 GET enabled=false', !!disabled,
        disabled ? ('enabled=' + disabled.enabled) : '未生效');
      // 再启用
      await page.check('#stEnabled');
      await page.click('#stSave');
      const enabled2 = await until(async () => {
        const d = await taskDetail(created.id);
        return d.enabled === true ? d : null;
      });
      H.check(results, '重新启用保存后 GET enabled=true', !!enabled2,
        enabled2 ? ('enabled=' + enabled2.enabled) : '未生效');

      // ── 4b) 已落库任务的操作栏形态 + 关闭 ×=回空态（「取消」已删除，这是唯一出口）──
      const savedState = await page.evaluate(() => {
        const x = (id) => Math.round(document.getElementById(id).getBoundingClientRect().x);
        return {
          delDisplay: getComputedStyle(document.getElementById('stDelete')).display,
          runDisplay: getComputedStyle(document.getElementById('stRunNow')).display,
          // 从左到右：删除 → 立即运行 → 保存（危险操作离主操作最远）
          xOrder: ['stDelete', 'stRunNow', 'stSave'].map(x)
        };
      });
      H.check(results, '已落库任务：删除/立即运行 出现在表单行',
        savedState.delDisplay !== 'none' && savedState.runDisplay !== 'none', JSON.stringify(savedState));
      H.check(results, '表单行从左到右：删除 → 立即运行 → 保存',
        savedState.xOrder.every((v, i) => i === 0 || v > savedState.xOrder[i - 1]),
        JSON.stringify(savedState.xOrder));
      // 关闭 ×：丢改动、直接回空态
      await page.fill('#stName', '被丢弃的改动');
      await page.click('#stClose');
      await page.waitForTimeout(300);
      const closed = await page.evaluate(() => ({
        emptyShown: !document.getElementById('stEmpty').hidden,
        editHidden: document.getElementById('stEdit').hidden
      }));
      H.check(results, '已落库任务点关闭 ×：丢掉未保存改动、回空态',
        closed.emptyShown && closed.editHidden, JSON.stringify(closed));
      // 重新点回该任务：名称仍是服务端已保存值（× 只丢本地副本，不回写）
      await page.click('.st-task-item[data-id="' + created.id + '"]');
      await page.waitForTimeout(500);
      const reopened = await page.evaluate(() => document.getElementById('stName').value);
      H.check(results, '重新打开任务：名称仍是服务端已保存值（关闭 × 不回写）',
        reopened === 'e2e-cron-task', 'name=' + reopened);

      // ── 5) 立即运行 ──
      await page.click('#stRunNow');
      // 「立即运行」会把编辑区切到「运行记录」页签：结果就在眼前，也保证刷新钮可点
      await page.waitForTimeout(300);
      const tabAfterRun = await page.evaluate(() => {
        const d = (s) => getComputedStyle(document.querySelector(s)).display;
        return {
          activeKey: document.querySelector('#modalScheduledTasks .st-tab.active').getAttribute('data-sttab'),
          canvasPane: d('.st-pane[data-stpane="canvas"]'),
          runsPane: d('.st-pane[data-stpane="runs"]')
        };
      });
      H.check(results, '「立即运行」自动切到运行记录页签',
        tabAfterRun.activeKey === 'runs' && tabAfterRun.canvasPane === 'none' && tabAfterRun.runsPane === 'flex',
        JSON.stringify(tabAfterRun));
      const ran = await until(async () => {
        const r = await taskRuns(created.id);
        const arr = r.runs || [];
        if (!arr.length) return null;
        return arr[0]; // 最新一条
      }, 20000);
      H.check(results, '立即运行后 GET runs 至少一条记录', !!ran,
        ran ? ('status=' + ran.status) : '无记录');
      if (ran) {
        H.check(results, '运行记录 triggerReason=manual',
          ran.triggerReason === 'manual', 'triggerReason=' + ran.triggerReason);
        H.check(results, '运行记录状态合法(ok/skipped/fail)',
          ['ok', 'skipped', 'fail'].indexOf(ran.status) >= 0, 'status=' + ran.status);
      }
      // 面板渲染运行记录表（轮询 + 借「刷新」按钮重拉：立即运行的记录可能比接口返回晚一拍落库）
      const tableShown = await until(async () => {
        const has = await page.evaluate(() =>
          !!document.querySelector('#stRuns .st-runs-table tbody tr'));
        if (has) return true;
        await page.click('#stRefreshRuns').catch(() => {});
        return false;
      }, 15000);
      H.check(results, '面板渲染运行记录表（.st-runs-table 有行）', tableShown,
        'tableShown=' + tableShown);

      // ── 6) 删除 ──
      await page.click('#stDelete');
      const gone = await until(async () => {
        const list = await taskList();
        const arr = list.tasks || [];
        return !arr.find((t) => t.id === created.id);
      }, 10000);
      H.check(results, '删除后 GET 列表不再含该任务', !!gone, 'gone=' + gone);
      const backEmpty = await page.evaluate(() => ({
        emptyShown: !document.getElementById('stEmpty').hidden,
        editHidden: document.getElementById('stEdit').hidden
      }));
      H.check(results, '删除后面板回到空状态', backEmpty.emptyShown && backEmpty.editHidden,
        JSON.stringify(backEmpty));
    }

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
