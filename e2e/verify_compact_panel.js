// 断言：调模型节点上的「上下文压缩」入口在真浏览器里的「点得到 → 配得明白 → 存得下去 → 回得来」。
//
// 形状经过两改（本套件 2026-09-25 按第二改重钉）：
//   ① 2026-09-24 裁定撤掉独立压缩节点，压缩并入「调 LLM 的节点」；
//   ② 同日改判把入口从「卡片左下角那枚 .rf-ccompact 芯片 + 双击」换成「卡片左侧的节点图标
//      .rf-cicon-cfg + 单击」，覆盖面从 model 一类扩到全部 7 类调 LLM 的节点。
// 守护的四类坑，每一条都只有真浏览器看得见：
//   ① 入口真的点得动：卡片正文 .rf-cbody 整块 pointer-events:none（让事件落到卡片上做选中/拖拽），
//      图标靠 .rf-cnode .rf-cicon{pointer-events:auto} 把事件开回来。这种「祖先关掉、后代开回来」
//      的链路静态比对完全看不见，只有真 click 打得动、且弹窗落在「配置」Tab 才算数。
//   ② 入口挂在**整类**上，不多不少：7 类都要有；repl（有配置页、却没有压缩段）与 branch/tools 等
//      一类都不能有。所以本套件现拖三种卡片当证据：model（裁定前的老宿主）、judge（新覆盖到的宿主）、
//      repl（假宿主的反证），最后再对画布上**所有**卡片做一次「有入口 ⟺ 类型在名单里」的双向核对。
//   ③ 旧芯片形状不得在真 DOM 里复活（.rf-ccompact 计数必须为 0）——复活就是屏幕上两个入口，
//      而分派只认图标，芯片那枚点了没反应。
//   ④ 存储：**留空的框必须整个键不发**。这是本需求最贵的一条——发 0 下去不是「没填」，
//      而是「把这道护栏关掉」（contextTokenBudget=0 在 Go 里 = 压缩总开关关闭）。于是断言方向
//      刻意反过来：先一个都不填，要求落库一个压缩键都没有；再填两项，要求恰好多出那两项；
//      最后把模式调回 auto，要求连 compressMode 这个键也消失（auto 是后端缺省，写下来只会让
//      每个新建节点都带一份「什么都没改」的配置，面板与迁移都难读）。
//
// 退出码：0=全通过 · 1=断言失败（harness.finish 设置）
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

// 与 agentloop.js 的 AL_COMPACT_FIELDS / 后端 nodes/compress_config.go 的 compactOverrideKeys 三方对齐。
// 这里再抄一份是刻意的「第三见证」：Go 契约测试比的是源码文本，本套件比的是真 DOM。
const COMPACT_FIELDS = [
  { key: 'contextTokenBudget', group: 'gate', ph: '0 = 按字符预算 ÷4 推导', min: '0', step: '1000' },
  { key: 'contextCharBudget', group: 'gate', ph: '留空 = 全局 48000 字符', min: '2000', step: '1000' },
  { key: 'contextCompactTriggerPercent', group: 'gate', ph: '留空 = 全局 0.85', min: '0.1', step: '0.05' },
  { key: 'contextHeadProtect', group: 'craft', ph: '留空 = 全局 3 条', min: '0', step: '1' },
  { key: 'contextTailRatio', group: 'craft', ph: '留空 = 全局 16 %', min: '0', step: '1' },
  { key: 'contextToolResultMaxChars', group: 'craft', ph: '留空 = 全局 4000 字符', min: '0', step: '500' }
];
const ALL_KEYS = COMPACT_FIELDS.map(f => f.key);
// 面板写进 workConfig 的模式键（= 后端 compressModeKey）。auto 不落键，所以它不在「全空」那一格里。
const MODE_KEY = 'compressMode';
const MODE_ID = 'alCfgCompressMode';
// id 规则来自 alCompactFieldId：'alCp' + 首字母大写的 key。
const fieldId = k => 'alCp' + k.charAt(0).toUpperCase() + k.slice(1);
const COMPACT_KEYS = [MODE_KEY].concat(ALL_KEYS);
const FIELD_IDS = ALL_KEYS.map(k => ({ key: k, id: fieldId(k) }));

// 挂入口的 7 类（= agentloop.js AL_COMPACT_TYPES = Go 侧接了 newNodeCompactionTrace 的执行器）。
// 第三见证同 COMPACT_FIELDS：Go 围栏比源码，这里比真 DOM。
const COMPACT_TYPES = ['model', 'e2e', 'intent', 'judge', 'validate', 'plan', 'summarize'];
// 有「配置」Tab 但**没有**压缩段的类型 —— 拿它当反证：入口挂上去就是假旋钮（repl 的内核/超时是真配置）。
const CONFIG_ONLY_TYPE = 'repl';

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 本套件全程盯着**自己拖出来的那一个**节点（按 data-nid 定位），不按「第一个某类型节点」定位。
// 原因：standard 画布出厂就自带一个模型节点（回喂环的终点），按「第一个」定位会测到出厂那个、
// 而断言里写的却是刚存进去的那个——DOM 顺序与接口顺序一旦不同就静默错配。
async function nidsByType(page, type) {
  return page.evaluate((t) => Array.from(document.querySelectorAll('.rf-canvas-modal .rf-cnode.rf-' + t))
    .map(el => el.getAttribute('data-nid')), type);
}
const modelNids = page => nidsByType(page, 'model');

async function nodeCfg(page, nid) {
  return page.evaluate(async (arg) => {
    const d = (await (await fetch(arg.u)).json()).data || {};
    const n = (d.nodes || []).filter(x => x.id === arg.nid)[0];
    if (!n) return { count: (d.nodes || []).filter(x => x.type === 'model').length, missing: true, keys: [], cfg: {}, type: '' };
    let wc = n.workConfig;
    if (typeof wc === 'string') { try { wc = JSON.parse(wc || '{}'); } catch (e) { wc = {}; } }
    wc = wc && typeof wc === 'object' ? wc : {};
    return {
      count: (d.nodes || []).filter(x => x.type === 'model').length,
      id: n.id, type: n.type, keys: Object.keys(wc).sort(), cfg: wc
    };
  }, { u: BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop', nid: nid });
}

// 只挑压缩相关的键：model 的 workConfig 上还挂着 speaker/tools 等别的段，不参与本套件断言。
const compactOnly = keys => keys.filter(k => COMPACT_KEYS.indexOf(k) >= 0).sort();

// 卡片左侧那颗节点图标的「入口形状」：类名、悬停标题、事件可达性、几何。
// 芯片撤掉之后，压缩读数（模式 + 覆写几项）改挂在图标的 title 上——界面上不占一格，但必须读得到。
function iconInfo(page, nid) {
  return page.evaluate((id) => {
    const card = document.querySelector('.rf-canvas-modal .rf-cnode[data-nid="' + id + '"]');
    if (!card) return { missing: true };
    const dead = card.querySelectorAll('.rf-ccompact').length;
    const icons = card.querySelectorAll('.rf-cicon');
    const el = card.querySelector('.rf-cicon-cfg');
    const out = { deadChip: dead, icons: icons.length, has: !!el, cfgCount: card.querySelectorAll('.rf-cicon-cfg').length };
    if (!el) return out;
    const cs = getComputedStyle(el);
    const body = el.closest('.rf-cbody');
    const r = el.getBoundingClientRect(), cr = card.getBoundingClientRect();
    out.pe = cs.pointerEvents;
    // 祖先关掉、后代开回来：卡片正文整块 pointer-events:none，图标必须自己是 auto。
    out.bodyPe = body ? getComputedStyle(body).pointerEvents : '';
    out.cursor = cs.cursor;
    out.title = el.getAttribute('title') || '';
    out.hasIcon = !!el.querySelector('svg.rf-pal-ico');
    // 图标必须真的排在卡片里（0×0 或被推出界都算「看着有、点不到」）。
    out.sized = r.width > 8 && r.height > 8;
    out.inside = r.left >= cr.left - 1 && r.right <= cr.right + 1 && r.top >= cr.top - 1 && r.bottom <= cr.bottom + 1;
    out.gap = { l: Math.round(r.left - cr.left), t: Math.round(r.top - cr.top), w: Math.round(r.width), h: Math.round(r.height) };
    return out;
  }, nid);
}

// 指定卡片图标的悬停标题（= 芯片时代那行刻面文本的接班人）。
const iconTitle = (page, nid) => page.evaluate((id) => {
  const el = document.querySelector('.rf-canvas-modal .rf-cnode[data-nid="' + id + '"] .rf-cicon-cfg');
  return el ? (el.getAttribute('title') || '') : '';
}, nid);

// 等图标的 title 出现 needle（= 写回包之后那一次 GET + renderAll 真落地了）。超时不抛：让紧随的断言报红。
async function waitIconTitle(page, nid, needle, timeout) {
  try {
    await page.waitForFunction(a => {
      const el = document.querySelector('.rf-canvas-modal .rf-cnode[data-nid="' + a[0] + '"] .rf-cicon-cfg');
      return !!el && (el.getAttribute('title') || '').indexOf(a[1]) >= 0;
    }, [nid, needle], { timeout: timeout || 10000 });
  } catch (e) { /* 同上 */ }
}

// 点保存并等**写请求**回包。落库是异步的：不等回包就读接口，读到的是上一版 workConfig。
async function clickSave(page) {
  const written = page.waitForResponse(r => /\/agentloop\/nodes/.test(r.url())
    && r.request().method() !== 'GET');
  await page.click('.rf-node-modal [data-al-save]');
  await written;
}

// 等画布重绘到「某类型卡片数 >= atLeast」。
// ⚠️ 不能用 waitForSelector('.rf-cnode.rf-model')：出厂 standard 画布自带一个模型节点，
//    这个选择器在点保存**之前**就已被满足，等它等于没等 —— 于是读到重绘前的旧 DOM。
async function waitTypeCount(page, type, atLeast, timeout) {
  try {
    await page.waitForFunction(a => document.querySelectorAll('.rf-canvas-modal .rf-cnode.rf-' + a[0]).length >= a[1],
      [type, atLeast], { timeout: timeout || 10000 });
  } catch (e) { /* 超时不抛，让断言报真实计数 */ }
}

async function closeModal(page) {
  // 2026-10-22 起「保存」上移进标题条、底部 modal-foot 整条裁掉：关窗只剩标题条那枚 qp-close。
  const x = await page.$('.rf-node-modal .modal-head [data-al-close]');
  if (x) await x.click().catch(() => {});
  await page.waitForSelector('.rf-node-modal', { state: 'detached', timeout: 5000 }).catch(() => {});
}

// 真单击卡片左侧图标 → 弹窗必须直接落在「配置」分类（用户裁定的「就用点击 rf-cicon rf-b-model 进行配置」）。
// 这里刻意不借侧栏「编辑」按钮：那条路走的是通用编辑入口，测不到入口本身。
// 等的是「弹窗 + 当前激活分类」而不是压缩下拉：后者在别的分类里是隐藏的，等它就等于
// 「分类落错了只报超时」——归因全丢，红成一条脚本异常。分类对不对由紧随的断言说。
// （2026-10-21 两栏化：原 .al-tab/.al-tab-content 换成左栏 .wm-cat-item + 右栏 .wm-pane。）
async function openByIconClick(page, nid) {
  await closeModal(page);
  await page.click('.rf-canvas-modal .rf-cnode[data-nid="' + nid + '"] .rf-cicon-cfg');
  await page.waitForSelector('.rf-node-modal .wm-cat-item.active', { timeout: 10000 });
  await page.waitForTimeout(250);
  return page.evaluate(() => {
    const p = document.querySelector('.rf-node-modal .wm-pane.active');
    const t = document.querySelector('.rf-node-modal .wm-cat-item.active');
    const e = document.querySelector('.rf-node-modal #alNodeTask');
    return {
      panel: p ? p.getAttribute('data-panel') : '',
      tab: t ? t.getAttribute('data-cat') : '',
      task: e ? e.value : ''
    };
  });
}

// 从侧栏「节点」栏拖出一个新节点并保存。名单住在常驻侧栏里（2026-10-05 二次裁定：以前是盖在
// 画布上的滑出抽屉，藏在屏外、每次要先点「添加节点」滑出来）。现在仍先按一下：那一下会把
// 可能被标题栏开关收起来的侧栏放出来，并把 Tab 切回「节点」——不按就可能停在「信息」栏，
// 藏在 display:none 面板里的条目既不可见也拖不动，dragAndDrop 会直接报「outside viewport」。
// targetPosition 刻意逐次错开：同一处连投会叠成一张卡，
// 后面的「单击图标」会被上层卡片挡住命中目标，红得像是入口坏了。
async function openPalette(page) {
  await page.click('.rf-canvas-modal [data-cv="add-node"]');
  await page.waitForSelector('.rf-canvas-modal .rf-cpal-pane.rf-on .rf-cpal-item', { timeout: 10000 });
}

// 侧栏当前的真实显形状态。⚠️ 刻意**不**只读 `.rf-on` 那个类：类名只证明 JS 想过要切页，
// 证明不了切得到——面板挂着 rf-on 却被 max-height:0 压成零高、或者只有按钮亮而两块面板都藏在
// display:none 里，用户看到的都是「点了没反应」。所以这里同时量三件事：
//   · shownPanes —— 计算样式放行、**内容盒**真撑得起来、中点还回得了元素的那几块（应当恰好一块）；
//   · onPanes    —— 挂着 rf-on 的那几块（与上一行对照，多出来的那一块就是「有类无形」）；
//   · litTabs    —— 亮着的 Tab 按钮（高亮必须跟着面板走，否则下一次点击的语义就说不清）。
//
// 两条踩出来的硬事实，少一条判据就没牙（X07 那一刀连漏两次）：
//   1) clientHeight / clientWidth 是 **padding 盒**，getBoundingClientRect 还要再加 border；
//      `max-height: 0` 的面板内容盒为 0，可 10+10 的内边距照样让它量出 20px —— 两个尺子都判「显形」。
//      所以必须自己把 padding 减掉，内容盒 > 8 才叫真撑得起来。
//   2) 被祖先裁掉或被遮罩压住的元素**仍有自己的尺寸**，光量自己看不出来；要证「用户看得见」，
//      得拿它中点回问 document.elementFromPoint 是不是落回自己身上。
function sideTabStateIn(page) {
  return page.evaluate(() => {
    const box = function (el) {
      const cs = window.getComputedStyle(el);
      return {
        w: el.clientWidth - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0),
        h: el.clientHeight - (parseFloat(cs.paddingTop) || 0) - (parseFloat(cs.paddingBottom) || 0),
        cssHidden: cs.display === 'none' || cs.visibility === 'hidden' || cs.opacity === '0'
      };
    };
    // 面板这一级：内容盒为 0 就是真看不见，不管类名与 display 怎么写。
    const shown = function (el) {
      if (!el) return false;
      const b = box(el);
      return !b.cssHidden && !!el.offsetParent && b.w > 8 && b.h > 8;
    };
    // 控件这一级（「编辑」那颗）：除了自己有内容盒，还必须真能被命中——被压住的按钮不算看得见。
    const seen = function (el) {
      if (!shown(el)) return false;
      const r = el.getBoundingClientRect();
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return !!hit && (hit === el || el.contains(hit) || hit.contains(el));
    };
    const names = function (list) {
      return list.map(function (el) { return el.getAttribute('data-stab'); }).join(',');
    };
    const root = document.querySelector('.rf-canvas-modal');
    const panes = Array.from(root.querySelectorAll('[data-cv="side-pane"]'));
    const tabs = Array.from(root.querySelectorAll('[data-cv="side-tab"]'));
    const edit = root.querySelector('[data-cv="side-pane"][data-stab="info"] [data-cv="edit-node"]');
    return {
      shownPanes: names(panes.filter(shown)),
      onPanes: names(panes.filter(function (el) { return el.classList.contains('rf-on'); })),
      litTabs: names(tabs.filter(function (el) { return el.classList.contains('rf-on'); })),
      editShown: seen(edit)
    };
  });
}

async function dragNewNode(page, type, pos) {
  await closeModal(page);
  await openPalette(page);
  await page.dragAndDrop('.rf-canvas-modal .rf-cpal-item.rf-' + type, '[data-cv="viewport"]', { targetPosition: pos });
  await page.waitForSelector('.rf-node-modal #alNodeType', { timeout: 10000 });
  const got = await page.inputValue('.rf-node-modal #alNodeType');
  if (got !== type) throw new Error('前置条件不满足（R6）：拖 ' + type + ' 项建出的编辑器类型是 ' + got);
  await page.fill('.rf-node-modal #alNodeTask', 'e2e 压缩入口 · ' + type);
  await clickSave(page);
}

// 走侧栏「编辑」打开某节点的「配置」分类（用于 repl 这种**没有图标入口**的节点——不能靠入口进，
// 否则等于用被测对象自己证明自己有入口）。返回配置页里压缩段的可见性。
async function openConfigTabViaSide(page, nid) {
  const sel = '.rf-canvas-modal .rf-cv-side [data-cv="edit-node"][data-nid="' + nid + '"]';
  await closeModal(page);
  await page.click('.rf-canvas-modal .rf-cnode[data-nid="' + nid + '"]');
  await page.waitForTimeout(300);
  if (!(await page.$(sel))) throw new Error('选中节点后侧栏没有出现编辑入口（前置条件不满足，R6）');
  await page.click(sel);
  await page.waitForSelector('.rf-node-modal .wm-cat-item[data-cat="config"]', { timeout: 10000 });
  const hidden = await page.evaluate(() =>
    document.querySelector('.rf-node-modal .wm-cat-item[data-cat="config"]').classList.contains('hidden'));
  if (hidden) throw new Error('该节点的「配置」分类被隐藏了 —— AL_CONFIG_TAB_TYPES 与渲染处漂移');
  await page.click('.rf-node-modal .wm-cat-item[data-cat="config"]');
  await page.waitForTimeout(300);
  return page.evaluate((arg) => {
    const cfg = document.querySelector('.rf-node-modal .wm-pane[data-panel="config"]');
    return {
      mode: !!document.querySelector('#' + arg.modeId),
      grids: cfg ? cfg.querySelectorAll('.al-compact-grid').length : -1,
      fields: cfg ? cfg.querySelectorAll('input[type="number"]').length : -1
    };
  }, { modeId: MODE_ID });
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    // ── 1. 侧栏「节点」栏里已经没有压缩项（漏撤 = 能拖出一个引擎不执行的节点类型）
    await page.evaluate((id) => window.openAgentLoopCanvas(id), WID);
    await openPalette(page);
    const pal = await page.evaluate(() => {
      const all = Array.from(document.querySelectorAll('.rf-canvas-modal .rf-cpal-item'));
      const model = all.filter(function (x) { return x.classList.contains('rf-model'); });
      const one = model[0] || null;
      return {
        types: all.map(function (x) { return x.getAttribute('data-nodetype'); }),
        compact: all.filter(function (x) { return x.classList.contains('rf-compact'); }).length,
        modelCount: model.length,
        nodetype: one ? one.getAttribute('data-nodetype') : '',
        draggable: one ? one.getAttribute('draggable') : '',
        cats: Array.from(document.querySelectorAll('.rf-canvas-modal .rf-cpal-cat')).map(function (x) { return x.textContent; }),
        briefs: all.filter(function (x) { return !(x.querySelector('.rf-cpal-txt small') || {}).textContent; }).length
      };
    });
    // 默认停在「节点」：这一栏真显形、那一枚按钮真亮着，两者都得量（只量类名的话，
    // 「CSS 把面板压成零高」与「高亮没跟着切页」这两种形状会一路静默）。
    const palTab = await sideTabStateIn(page);
    check('开窗默认落在「节点」栏：真显形的是名单那块、亮着的也是那枚按钮',
      palTab.shownPanes === 'pal' && palTab.onPanes === 'pal' && palTab.litTabs === 'pal',
      JSON.stringify(palTab));
    await page.click('.rf-canvas-modal [data-cv="side-tab"][data-stab="info"]');
    check('侧栏名单不再提供 compact 项（压缩不是一种节点）', pal.compact === 0,
      'compact=' + pal.compact + ' types=' + pal.types.join(','));
    check('名单里 model 项有且只有一个（入口的宿主不得重复注册）',
      pal.modelCount === 1 && pal.types.filter(function (t) { return t === 'model'; }).length === 1,
      JSON.stringify(pal.types));
    check('model 项可拖拽', pal.nodetype === 'model' && pal.draggable === 'true',
      pal.nodetype + '/' + pal.draggable);
    check('名单按六分类分组且每格带短说明（分组或说明漏了就是名单与形状分叉）',
      pal.cats.length === 6 && pal.briefs === 0 && pal.types.length === 13,
      'cats=' + pal.cats.join('/') + ' 缺说明=' + pal.briefs + ' 条目=' + pal.types.length);
    // 切到「信息」栏之后，节点面板那块必须真的不显形（反过来：选中节点时要能自动切回来）。
    const tabState = await sideTabStateIn(page);
    check('点「信息」后真显形的只有信息那块（类名与内容盒一起量：挂着 rf-on 却零高也算坏）',
      tabState.shownPanes === 'info' && tabState.onPanes === 'info' && tabState.litTabs === 'info',
      JSON.stringify(tabState));
    // 行为半：静态围栏钉得住 alOpenPalette 的函数体里**写了** setSideTab('pal')，钉不住它切得对。
    // 此刻正停在「信息」栏、且没选中任何节点——点 ＋ 之后名单必须真的显形回来。
    // 少了这一句，「＋ 按下去什么也没发生」这种形状只在浏览器里存在，出厂时全绿。
    await page.click('.rf-canvas-modal [data-cv="add-node"]');
    await page.waitForTimeout(300);
    const palBack = await sideTabStateIn(page);
    check('停在「信息」栏时点「添加节点」，名单真的显形回来（静态钉的是调用在不在，这一条钉的是切没切到）',
      palBack.shownPanes === 'pal' && palBack.onPanes === 'pal' && palBack.litTabs === 'pal',
      JSON.stringify(palBack));
    // 单击一张卡片：选中必须把 Tab 自动带去「信息」——
    // 编辑入口、压线告警只住在那一块，留在节点栏里点卡片就等于什么都没看见。
    await page.click('.rf-canvas-modal .rf-cnode.rf-start', { position: { x: 48, y: 8 } });
    await page.waitForTimeout(300);
    const backTab = await sideTabStateIn(page);
    check('在「节点」栏里单击卡片选中后自动切回「信息」栏，编辑入口真的看得见（不是只有类名）',
      backTab.shownPanes === 'info' && backTab.onPanes === 'info' && backTab.litTabs === 'info' && backTab.editShown,
      JSON.stringify(backTab));
    await page.click('.rf-canvas-modal [data-cv="side-tab"][data-stab="pal"]');

    // ── 2. 出厂模型卡片左侧那颗图标就是入口，而且**点得动**
    const nidsBefore = await modelNids(page);
    check('出厂 standard 画布自带模型节点（差集定位的前提）', nidsBefore.length >= 1, JSON.stringify(nidsBefore));
    const seedNid = nidsBefore[0] || '';
    const chip = await iconInfo(page, seedNid);
    check('旧芯片形状未在真 DOM 里复活（.rf-ccompact 计数为 0）', chip.deadChip === 0, 'deadChip=' + chip.deadChip);
    check('每张卡片恰有一颗图标，入口类只挂一处（不重复注册、也不挂两颗）',
      !chip.missing && chip.icons === 1 && chip.cfgCount === 1, JSON.stringify(chip));
    check('入口声明了单击语义（悬停标题写明「单击图标配置本节点」+ 带压缩读数）',
      chip.hasIcon === true && chip.title.indexOf('单击图标配置本节点') >= 0
      && chip.title.indexOf('上下文压缩：') >= 0, chip.title);
    check('入口真的收得到事件（祖先 pointer-events:none 已被后代开回来，光标是手型）',
      chip.pe === 'auto' && chip.bodyPe === 'none' && chip.cursor === 'pointer',
      'icon=' + chip.pe + ' body=' + chip.bodyPe + ' cursor=' + chip.cursor);
    check('入口在卡片里有尺寸且没被拉出界（0×0 或越界都是看着有、点不到）',
      chip.sized === true && chip.inside === true, JSON.stringify(chip.gap));
    check('出厂图标的压缩读数显示「自动」+「参数全继承全局」而非静默省略',
      chip.title.indexOf('自动（超阈值才压）') >= 0 && chip.title.indexOf('参数全继承全局') >= 0, chip.title);

    const seedTab = await openByIconClick(page, seedNid);
    check('真单击图标即打开编辑器，且直接落在「配置」分类',
      seedTab.panel === 'config' && seedTab.tab === 'config', JSON.stringify(seedTab));
    // 光看分类名不够：分类对上了但压缩段没渲染出来（或整段被 hidden 挡住）也是白搭。
    // 用 isVisible 而不是 waitForSelector：不抛异常，红得有名有姓。
    check('落到的那一页里压缩下拉确实可见（不是只有分类标题对上了）',
      await page.isVisible('#' + MODE_ID) === true, 'modeId=' + MODE_ID);

    // ── 3. 拖一个 model 节点出来：配置段渲染六项参数
    await closeModal(page);
    await openPalette(page);
    await page.dragAndDrop('.rf-canvas-modal .rf-cpal-item.rf-model', '[data-cv="viewport"]',
      { targetPosition: { x: 320, y: 120 } });
    await page.waitForSelector('.rf-node-modal #alNodeType', { timeout: 10000 });
    const newType = await page.inputValue('.rf-node-modal #alNodeType');
    check('拖拽模型项即建出 model 节点编辑器', newType === 'model', 'type=' + newType);
    const typeOption = await page.evaluate(() => {
      const sel = document.querySelector('.rf-node-modal #alNodeType');
      return Array.from(sel.options).map(o => o.value).join(',');
    });
    check('节点类型下拉已无 compact、仍有 model（与侧栏名单同一份白名单）',
      typeOption.split(',').indexOf('compact') < 0 && typeOption.split(',').indexOf('model') >= 0, typeOption);

    // 任务说明留在「基础」分类里填（分类切走即隐藏）；配置段在下面切过去后逐项核对。
    await page.fill('.rf-node-modal #alNodeTask', 'e2e 压缩水位检测');
    await page.click('.rf-node-modal .wm-cat-item[data-cat="config"]');
    await page.waitForSelector('#' + MODE_ID, { timeout: 5000 });
    const panel = await page.evaluate((arg) => {
      const out = { fields: {}, grids: [], titles: [], mode: null, modeLabel: '' };
      const modal = document.querySelector('.rf-node-modal');
      const cfg = modal.querySelector('.wm-pane[data-panel="config"]');
      cfg.querySelectorAll('.al-section-title').forEach(function (t) {
        out.titles.push((t.textContent || '').trim());
      });
      cfg.querySelectorAll('.al-compact-grid').forEach(function (g) {
        const cs = getComputedStyle(g);
        out.grids.push({
          n: g.querySelectorAll('input[type="number"]').length,
          cols: cs.gridTemplateColumns === 'none' ? 1 : cs.gridTemplateColumns.trim().split(/\s+/).length
        });
      });
      arg.fields.forEach(function (f) {
        const el = modal.querySelector('#' + f.id);
        if (!el) { out.fields[f.key] = { missing: true }; return; }
        const g = el.closest('.form-group');
        out.fields[f.key] = {
          type: el.type, value: el.value, min: el.getAttribute('min'),
          step: el.getAttribute('step'), ph: el.getAttribute('placeholder'),
          label: g ? ((g.querySelector('label') || {}).textContent || '').trim() : ''
        };
      });
      const ms = modal.querySelector('#' + arg.modeId);
      if (ms) {
        out.mode = { value: ms.value, options: Array.from(ms.options).map(o => o.value) };
        const g = ms.closest('.form-group');
        out.modeLabel = g ? ((g.querySelector('label') || {}).textContent || '').trim() : '';
      }
      return out;
    }, { fields: FIELD_IDS, modeId: MODE_ID });

    const missing = ALL_KEYS.filter(k => !panel.fields[k] || panel.fields[k].missing);
    check('六个压缩参数全部渲染成输入框', missing.length === 0, missing.length ? '缺失: ' + missing.join(',') : 'ok');
    check('配置 Tab 分「触发条件 / 压缩口径」两组，各 3 项',
      panel.grids.length === 2 && panel.grids[0].n + panel.grids[1].n === 6
      && panel.grids[0].n === 3 && panel.grids[1].n === 3, JSON.stringify(panel.grids));
    check('两列栅格真的排成两列（.al-compact-grid 规则未被删）',
      panel.grids.every(g => g.cols === 2), JSON.stringify(panel.grids.map(g => g.cols)));
    check('组标题为中文且提到继承口径', panel.titles.length >= 2
      && panel.titles.some(t => t.indexOf('触发条件') >= 0) && panel.titles.some(t => t.indexOf('压缩口径') >= 0),
      JSON.stringify(panel.titles));

    const badKey = COMPACT_FIELDS.filter(f => {
      const d = panel.fields[f.key] || {};
      return d.label.indexOf('(' + f.key + ')') < 0;
    }).map(f => f.key);
    check('每个框的标签都写明对应的配置键名（面板↔后端同名）', badKey.length === 0, badKey.join(','));
    const badPh = COMPACT_FIELDS.filter(f => {
      const d = panel.fields[f.key] || {};
      return d.ph !== f.ph;
    }).map(f => f.key + '=' + (panel.fields[f.key] || {}).ph);
    check('占位符逐项等于全局默认值（「留空 = 全局 X」不得口惠）', badPh.length === 0, badPh.join(' | '));
    const badRange = COMPACT_FIELDS.filter(f => {
      const d = panel.fields[f.key] || {};
      return d.min !== f.min || d.step !== f.step;
    }).map(f => f.key + '(min=' + (panel.fields[f.key] || {}).min + ',step=' + (panel.fields[f.key] || {}).step + ')');
    check('量程与步长逐项对齐 worker 面板', badRange.length === 0, badRange.join(' | '));
    const dirty = ALL_KEYS.filter(k => (panel.fields[k] || {}).value !== '');
    check('新建时参数框全空（不得预填后冒充用户输入）', dirty.length === 0, dirty.join(','));
    check('压缩方式四选且默认 auto（off 是并入模型节点之后才有的第四态）',
      panel.mode && panel.mode.value === 'auto'
      && panel.mode.options.slice().sort().join(',') === 'auto,detect,force,off', JSON.stringify(panel.mode));
    check('模式下拉标签写明键名 compressMode',
      (panel.modeLabel || '').indexOf('(' + MODE_KEY + ')') >= 0, panel.modeLabel);

    // ── 4. 一个都不填就保存：落库必须一个压缩键都没有（留空 = 整个键不发）
    await clickSave(page);
    await waitTypeCount(page, 'model', nidsBefore.length + 1);
    const nidsAfter = await modelNids(page);
    const newNid = nidsAfter.filter(x => nidsBefore.indexOf(x) < 0)[0] || '';
    check('拖拽一次只多出一个模型节点（新建节点有 id，且不覆盖出厂那个）',
      !!newNid && nidsAfter.length === nidsBefore.length + 1,
      JSON.stringify({ before: nidsBefore.length, after: nidsAfter.length, newNid: newNid }));
    // 后续步骤全按 newNid 定位（单击图标要点它、title 要查它）。
    // 这里不 fail-fast 的话，后面会退化成「等 30s 超时 + 一堆读的是出厂节点」的假绿/假红。
    if (!newNid) throw new Error('前置条件不满足（R6）：保存后画布没出现新的 model 卡片，无法锁定刚建的那个节点');
    const stepA = await nodeCfg(page, newNid);
    check('接口与 DOM 的模型节点数一致（画布确实重绘过）',
      stepA.count === nidsAfter.length,
      JSON.stringify({ domCount: nidsAfter.length, apiCount: stepA.count }));
    check('全空保存 → workConfig 里一个压缩键都没有（含 compressMode：auto 不落键）',
      compactOnly(stepA.keys).length === 0, 'keys=' + stepA.keys.join(','));
    await waitIconTitle(page, newNid, '参数全继承全局');
    const subA = await iconTitle(page, newNid);
    check('新卡片图标读数显示「继承全局」而非静默省略',
      subA.indexOf('自动（超阈值才压）') >= 0 && subA.indexOf('参数全继承全局') >= 0, subA);

    // ── 5. 单击图标进配置段，填两项覆写：落库必须恰好多出这两项 + mode
    const newTab = await openByIconClick(page, newNid);
    check('新节点也靠单击图标进配置段（不是只有出厂节点走得通）',
      newTab.tab === 'config', JSON.stringify(newTab));
    await page.selectOption('#' + MODE_ID, 'force');
    await page.fill('#' + fieldId('contextCharBudget'), '30000');
    await page.fill('#' + fieldId('contextHeadProtect'), '5');
    await clickSave(page);
    const stepB = await nodeCfg(page, newNid);
    const wantB = [MODE_KEY, 'contextCharBudget', 'contextHeadProtect'].sort().join(',');
    check('填两项后 workConfig 恰为 compressMode + 这两项（其余四项仍不发）',
      compactOnly(stepB.keys).join(',') === wantB, 'keys=' + stepB.keys.join(','));
    check('覆写值以数字落库（字符串会被后端覆盖层当成没填）',
      stepB.cfg.contextCharBudget === 30000 && stepB.cfg.contextHeadProtect === 5
      && typeof stepB.cfg.contextCharBudget === 'number', JSON.stringify(stepB.cfg));
    check('compressMode 落库为 force', stepB.cfg[MODE_KEY] === 'force', String(stepB.cfg[MODE_KEY]));
    await waitIconTitle(page, newNid, '覆写 2 项参数');
    const subB = await iconTitle(page, newNid);
    check('图标读数改显「强制压一次 · 覆写 2 项参数」',
      subB.indexOf('强制压一次') >= 0 && subB.indexOf('覆写 2 项参数') >= 0, subB);

    // ── 6. 再单击图标：已存的覆写必须回显在框里
    await openByIconClick(page, newNid);
    const echoed = await page.evaluate((arg) => {
      const out = {};
      arg.fields.forEach(function (x) {
        const el = document.querySelector('#' + x.id);
        out[x.key] = el ? el.value : null;
      });
      const ms = document.querySelector('#' + arg.modeId);
      return { vals: out, mode: ms ? ms.value : null };
    }, { fields: FIELD_IDS, modeId: MODE_ID });
    check('单击图标回显已存覆写', echoed.vals.contextCharBudget === '30000'
      && echoed.vals.contextHeadProtect === '5' && echoed.mode === 'force', JSON.stringify(echoed));
    const stillBlank = ALL_KEYS.filter(k => k !== 'contextCharBudget' && k !== 'contextHeadProtect'
      && echoed.vals[k] !== '');
    check('未覆写的四项在编辑器里保持空（空白≠0）', stillBlank.length === 0, stillBlank.join(','));

    // ── 7. 清空其中一个 = 撤销该覆写，不得留下 0 把护栏关掉
    await page.fill('#' + fieldId('contextHeadProtect'), '');
    await clickSave(page);
    const stepC = await nodeCfg(page, newNid);
    check('清空一个框 → 该键从 workConfig 移除（撤销覆写，而不是写 0）',
      compactOnly(stepC.keys).join(',') === [MODE_KEY, 'contextCharBudget'].sort().join(',')
      && stepC.cfg.contextHeadProtect === undefined, 'keys=' + stepC.keys.join(','));
    check('撤销一项覆写不影响另一项', stepC.cfg.contextCharBudget === 30000, JSON.stringify(stepC.cfg));
    await waitIconTitle(page, newNid, '覆写 1 项参数');
    const subC = await iconTitle(page, newNid);
    check('图标读数同步为「覆写 1 项参数」', subC.indexOf('覆写 1 项参数') >= 0, subC);

    // ── 7a. 模式调回 auto：compressMode 这个键也必须消失（auto 是后端缺省，不落键）
    await openByIconClick(page, newNid);
    await page.selectOption('#' + MODE_ID, 'auto');
    await clickSave(page);
    const stepD = await nodeCfg(page, newNid);
    check('模式改回 auto → compressMode 键被删除（只剩其余覆写）',
      compactOnly(stepD.keys).join(',') === 'contextCharBudget' && stepD.cfg[MODE_KEY] === undefined,
      'keys=' + stepD.keys.join(','));
    await waitIconTitle(page, newNid, '自动（超阈值才压）');
    const subD = await iconTitle(page, newNid);
    check('图标读数改回「自动」且仍显示覆写 1 项',
      subD.indexOf('自动（超阈值才压）') >= 0 && subD.indexOf('覆写 1 项参数') >= 0, subD);

    // ── 7b. 反证：全程只动刚拖出来的那一个，出厂模型节点不得被顺带改写。
    //      （按「第一个模型节点」定位的写法会在这里静默改写出厂节点，而所有断言依旧全绿。）
    const stepSeed = seedNid ? await nodeCfg(page, seedNid) : { missing: true };
    check('出厂模型节点未被改写（压缩键一个都没有）',
      !!seedNid && !stepSeed.missing && compactOnly(stepSeed.keys).length === 0,
      JSON.stringify({ seedNid: seedNid, keys: stepSeed.keys }));

    // ── 8. 整类覆盖（2026-09-24 裁定「凡是调用 LLM 的节点都要能配压缩」）：
    //      只验 model 一类 = 覆盖口径没落地，别的 6 类漏挂也不会红。
    //      judge：名单里、出厂画布上没有 → 证明「新覆盖到的宿主真的长出来了」。
    await dragNewNode(page, 'judge', { x: 320, y: 330 });
    await waitTypeCount(page, 'judge', 1);
    const judgeNids = await nidsByType(page, 'judge');
    if (!judgeNids.length) throw new Error('前置条件不满足（R6）：judge 卡片没出现，整类覆盖无从核对');
    const judgeNid = judgeNids[0];
    const jInfo = await iconInfo(page, judgeNid);
    check('判定节点（新覆盖到的宿主）图标上挂了入口，且标题带压缩读数',
      jInfo.cfgCount === 1 && jInfo.title.indexOf('上下文压缩：') >= 0, JSON.stringify(jInfo));
    const jTab = await openByIconClick(page, judgeNid);
    check('单击判定节点图标同样直达「配置」Tab 的压缩段',
      jTab.tab === 'config' && (await page.isVisible('#' + MODE_ID)) === true, JSON.stringify(jTab));
    await closeModal(page);

    //      repl：有配置页（内核/超时是真配置）、但**不**在压缩名单里 → 挂入口就是假旋钮。
    await dragNewNode(page, CONFIG_ONLY_TYPE, { x: 320, y: 540 });
    await waitTypeCount(page, CONFIG_ONLY_TYPE, 1);
    const replNids = await nidsByType(page, CONFIG_ONLY_TYPE);
    if (!replNids.length) throw new Error('前置条件不满足（R6）：' + CONFIG_ONLY_TYPE + ' 卡片没出现，假宿主反证做不成');
    const replNid = replNids[0];
    const rInfo = await iconInfo(page, replNid);
    check('代码执行节点（有配置页、无压缩段）图标上**没有**入口（不给假旋钮）',
      rInfo.icons === 1 && rInfo.cfgCount === 0, JSON.stringify({ icons: rInfo.icons, cfgCount: rInfo.cfgCount }));
    const rCfg = await openConfigTabViaSide(page, replNid);
    check('反证成立：该节点确有「配置」Tab，只是里面没有压缩段（漏挂 ≠ 整页缺失）',
      rCfg.mode === false && rCfg.grids === 0, JSON.stringify(rCfg));
    await closeModal(page);

    //      画布上**所有**卡片做一次双向核对：有入口 ⟺ 类型在 7 类名单里。
    //      类型必须**拿侧栏名单白名单反查**，不能用「取最后一个 rf- 开头的类」：压线标记会给卡片追加
    //      rf-onedge（本套件这一跑就真的给 branch 卡片挂上了），后扫到的标记类会把类型盖掉 ⇒
    //      那张卡被当成名单外的某种、期望 0 个入口：名单内的类型一压线就是假红，
    //      名单外新增的标记类则永远核对不到。认不出类型的卡片直接记为异常，不许静默跳过。
    const cover = await page.evaluate((arg) => {
      const bad = [], seen = {};
      var total = 0;
      Array.prototype.forEach.call(document.querySelectorAll('.rf-canvas-modal .rf-cnode'), function (c) {
        total++;
        var t = '';
        arg.all.some(function (x) { if (c.classList.contains('rf-' + x)) { t = x; return true; } return false; });
        if (!t) { bad.push('认不出类型[' + c.className + ']'); return; }
        const has = c.querySelectorAll('.rf-cicon-cfg').length;
        seen[t] = (seen[t] || 0) + 1;
        const want = arg.types.indexOf(t) >= 0 ? 1 : 0;
        if (has !== want) bad.push(t + ':' + has + '(应为' + want + ')');
        if (c.querySelectorAll('.rf-ccompact').length) bad.push(t + ':旧芯片');
      });
      return { bad: bad, seen: seen, total: total, types: Object.keys(seen).length };
    }, { types: COMPACT_TYPES, all: pal.types });
    check('双向核对：入口 ⟺ 类型在 7 类名单里（漏挂、多挂、类名误判一起抓）',
      cover.bad.length === 0, cover.bad.join(','));
    const covered = ['model', 'judge', CONFIG_ONLY_TYPE].filter(function (t) {
      return (cover.seen[t] || 0) >= 1;
    });
    check('双向核对真的看过 model/judge/repl 三类（少一类就是本套件的证据没落地）',
      covered.length === 3 && cover.seen.model >= 2 && cover.seen.judge >= 1 && cover.seen.repl >= 1,
      JSON.stringify({ covered: covered, seen: cover.seen }));
    // 扫描真的覆盖了整张画布，而不是只看到我刚拖的那三张：卡片总数按**接口**节点数对账。
    // （不跟接口对、只跟自己的循环变量对，就是一条恒等式，抓不到任何东西。）
    const apiTotal = await page.evaluate(async (u) => {
      const d = (await (await fetch(u)).json()).data || {};
      return (d.nodes || []).length;
    }, BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop');
    check('双向核对扫过整张画布（卡片数 = 接口节点数，且见到的类型不止本套件拖的那三种）',
      cover.total === apiTotal && apiTotal > 3 && cover.types >= 4,
      JSON.stringify({ dom: cover.total, api: apiTotal, types: cover.types, seen: cover.seen }));

    // ── 9. 全程不得有前端报错
    check('console.error 为 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    check('pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));

    await page.screenshot({ path: path.join(__dirname, '.run', 'verify_compact_panel.png') });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
  } finally {
    await H.finish(results, browser);
  }
})();
