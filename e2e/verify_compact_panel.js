// 断言：上下文压缩节点在真浏览器里的「拖得出来 → 配得明白 → 存得下去 → 回得来」。
//
// 为什么值得单独一套（Go 侧已有 4 道静态契约围栏，见 web/static_contract_test.go）：
// 静态比对只证明「源码里两张表长得一样」，证明不了 DOM 真按表渲染出来。
// 本套件用真 DOM 数元素，覆盖静态比对看不见的三类坑：
//   ① 拖拽：drop 处理器要过 AL_PALETTE 白名单才建节点，漏一项 = 画布上根本拖不出这类节点；
//   ② 渲染：十个参数框、量程 min、步长、两列栅格（CSS 被死码清理误删就退成一列）；
//   ③ 存储：**留空的框必须整个键不发**。这是本需求最贵的一条——发 0 下去不是「没填」，
//      而是「把这道护栏关掉」（contextTokenBudget=0 在 Go 里 = 压缩总开关关闭）。
//      于是断言方向刻意反过来：先一个都不填，要求落库只剩 mode；再填两项，要求恰好多出两项。
//
// 退出码：0=全通过 · 1=断言失败（harness.finish 设置）
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

// 与 agentloop.js 的 AL_COMPACT_FIELDS / 后端 nodes/compact.go 的 compactOverrideKeys 三方对齐。
// 这里再抄一份是刻意的「第三见证」：Go 契约测试比的是源码文本，本套件比的是真 DOM。
const COMPACT_FIELDS = [
  { key: 'contextTokenBudget', group: 'gate', ph: '0 = 按字符预算 ÷4 推导', min: '0', step: '1000' },
  { key: 'contextCharBudget', group: 'gate', ph: '留空 = 全局 48000 字符', min: '2000', step: '1000' },
  { key: 'contextCompactTriggerPercent', group: 'gate', ph: '留空 = 全局 0.85', min: '0.1', step: '0.05' },
  { key: 'contextCompactEvery', group: 'gate', ph: '留空 = 全局 8 轮', min: '0', step: '1' },
  { key: 'contextCompactMinNewTokens', group: 'gate', ph: '留空 = 全局 4000 token', min: '0', step: '500' },
  { key: 'contextCompactMinCompactableTokens', group: 'gate', ph: '留空 = 全局 5000 token', min: '0', step: '500' },
  { key: 'contextHeadProtect', group: 'craft', ph: '留空 = 全局 3 条', min: '0', step: '1' },
  { key: 'contextTailRatio', group: 'craft', ph: '留空 = 全局 16 %', min: '0', step: '1' },
  { key: 'contextToolResultMaxChars', group: 'craft', ph: '留空 = 全局 4000 字符', min: '0', step: '500' },
  { key: 'contextCompactMaxReductionRatio', group: 'craft', ph: '留空 = 全局 0.8', min: '0.1', step: '0.05' }
];
const ALL_KEYS = COMPACT_FIELDS.map(f => f.key);
// id 规则来自 alCompactFieldId：'alCp' + 首字母大写的 key。
const fieldId = k => 'alCp' + k.charAt(0).toUpperCase() + k.slice(1);

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 本套件全程盯着**自己拖出来的那一个**节点（按 data-nid 定位），不按「第一个 compact 节点」定位。
// 原因：出厂 standard 画布的回喂口本身就挂着一个 compact 节点，用「第一个」会测到出厂那个、
// 而断言里写的却是刚存进去的那个——DOM 顺序与接口顺序一旦不同就静默错配。
async function compactNids(page) {
  return page.evaluate(() => Array.from(document.querySelectorAll('.rf-cnode.rf-compact'))
    .map(el => el.getAttribute('data-nid')));
}

async function nodeCfg(page, nid) {
  return page.evaluate(async (arg) => {
    const d = (await (await fetch(arg.u)).json()).data || {};
    const all = (d.nodes || []).filter(n => n.type === 'compact');
    const n = arg.nid ? all.filter(x => x.id === arg.nid)[0] : all[0];
    if (!n) return { count: all.length, missing: true, keys: [], cfg: {} };
    const wc = n.workConfig && typeof n.workConfig === 'object' ? n.workConfig : {};
    return { count: all.length, id: n.id, keys: Object.keys(wc).sort(), cfg: wc };
  }, { u: BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop', nid: nid });
}

// 卡片刻面文本（限定在指定节点内，否则会读到出厂那个节点的刻面）
function cardText(page, nid) {
  return page.evaluate((id) => {
    const el = document.querySelector('.rf-cnode.rf-compact[data-nid="' + id + '"] .rf-ccompact');
    return el ? (el.textContent || '').trim() : '';
  }, nid);
}

// 点保存并等**写请求**回包。落库是异步的：不等回包就读接口，读到的是上一版 workConfig。
async function clickSave(page) {
  const written = page.waitForResponse(r => /\/agentloop\/nodes/.test(r.url())
    && r.request().method() !== 'GET');
  await page.click('.rf-node-modal [data-al-save]');
  await written;
}

// 等画布重绘到「compact 卡片数 >= atLeast」。
// ⚠️ 不能用 waitForSelector('.rf-cnode.rf-compact')：出厂 standard 画布自带一个压缩节点，
//    这个选择器在点保存**之前**就已被满足，等它等于没等 —— 于是读到重绘前的旧 DOM，
//    表现为「接口有 2 个节点、页面只画了 1 张卡」，newNid 恒为空。
async function waitCompactCount(page, atLeast, timeout) {
  try {
    await page.waitForFunction(n => document.querySelectorAll('.rf-canvas-modal .rf-cnode.rf-compact').length >= n,
      atLeast, { timeout: timeout || 10000 });
  } catch (e) { /* 超时不抛：让紧随的断言按原样报红并给出真实计数 */ }
}

// 等指定卡片刻面出现 needle 文本（= 写回包之后那一次 GET + renderAll 真落地了）。超时同样不抛。
async function waitCard(page, nid, needle, timeout) {
  try {
    await page.waitForFunction(a => {
      const el = document.querySelector('.rf-cnode.rf-compact[data-nid="' + a[0] + '"] .rf-ccompact');
      return !!el && (el.textContent || '').indexOf(a[1]) >= 0;
    }, [nid, needle], { timeout: timeout || 10000 });
  } catch (e) { /* 同上 */ }
}

// 打开已落库 compact 节点的编辑弹窗并切到「配置」Tab（真点击：先选节点，再点侧栏「编辑」）。
async function openCompactNodeModal(page, nid) {
  const sel = '.rf-cv-side [data-cv="edit-node"][data-nid="' + nid + '"]';
  await page.click('.rf-cnode.rf-compact[data-nid="' + nid + '"]');
  await page.waitForTimeout(300);
  if (!(await page.$(sel))) throw new Error('选中 compact 节点后侧栏没有出现编辑入口（前置条件不满足，R6）');
  await page.click(sel);
  await page.waitForSelector('.rf-node-modal .al-tab[data-tab="config"]', { timeout: 10000 });
  const hidden = await page.evaluate(() =>
    document.querySelector('.rf-node-modal .al-tab[data-tab="config"]').classList.contains('hidden'));
  if (hidden) throw new Error('compact 节点的「配置」Tab 被隐藏了 —— AL_CONFIG_TAB_TYPES 与渲染处漂移');
  await page.click('.rf-node-modal .al-tab[data-tab="config"]');
  await page.waitForSelector('#alCfgCompactMode', { timeout: 5000 });
  return nid;
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    // ── 1. 调色板里有且只有一个压缩项
    await page.evaluate((id) => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cv-pal-item', { timeout: 15000 });
    const pal = await page.evaluate(() => {
      const items = Array.from(document.querySelectorAll('.rf-canvas-modal .rf-cv-pal-item.rf-compact'));
      const one = items[0] || null;
      return {
        count: items.length,
        nodetype: one ? one.getAttribute('data-nodetype') : '',
        draggable: one ? one.getAttribute('draggable') : '',
        title: one ? (one.getAttribute('title') || '') : ''
      };
    });
    check('调色板恰好一个压缩项（DOM 计数，不得重复注册）', pal.count === 1, JSON.stringify(pal));
    check('压缩项声明的类型与拖拽语义正确', pal.nodetype === 'compact' && pal.draggable === 'true'
      && pal.title.indexOf('上下文压缩') >= 0, pal.nodetype + '/' + pal.draggable + '/' + pal.title);

    // ── 2. 真拖拽到画布：drop 处理器要认这个类型，之后弹出「新建节点」
    //    先记下已有的 compact 节点 id，保存后用差集锁定「刚拖出来的那一个」。
    //    （出厂 standard 画布自带一个压缩节点，按「第一个」定位会测错对象。）
    const nidsBefore = await compactNids(page);
    const before = await page.evaluate(() => document.querySelectorAll('.rf-cnode').length);
    await page.dragAndDrop('.rf-canvas-modal .rf-cv-pal-item.rf-compact', '[data-cv="viewport"]');
    await page.waitForSelector('.rf-node-modal #alNodeType', { timeout: 10000 });
    const newType = await page.inputValue('.rf-node-modal #alNodeType');
    check('拖拽压缩项即建出 compact 节点编辑器', newType === 'compact', 'type=' + newType);
    const typeOption = await page.evaluate(() => {
      const sel = document.querySelector('.rf-node-modal #alNodeType');
      return Array.from(sel.options).map(o => o.value).join(',');
    });
    check('节点类型下拉含 compact（与调色板同一份白名单）', typeOption.split(',').indexOf('compact') >= 0, typeOption);

    // ── 3. 「配置」Tab 渲染十项参数（任务说明留在「基础」Tab 里填，Tab 切走即隐藏）
    await page.fill('.rf-node-modal #alNodeTask', 'e2e 压缩水位检测');
    await page.click('.rf-node-modal .al-tab[data-tab="config"]');
    await page.waitForSelector('#alCfgCompactMode', { timeout: 5000 });
    const panel = await page.evaluate((fields) => {
      const out = { fields: {}, grids: [], titles: [], mode: null };
      const modal = document.querySelector('.rf-node-modal');
      modal.querySelectorAll('.al-tab-content[data-tab-panel="config"] .al-section-title').forEach(function (t) {
        out.titles.push((t.textContent || '').trim());
      });
      modal.querySelectorAll('.al-tab-content[data-tab-panel="config"] .al-compact-grid').forEach(function (g) {
        const cs = getComputedStyle(g);
        out.grids.push({
          n: g.querySelectorAll('input[type="number"]').length,
          cols: cs.gridTemplateColumns === 'none' ? 1 : cs.gridTemplateColumns.trim().split(/\s+/).length
        });
      });
      fields.forEach(function (f) {
        const el = modal.querySelector('#' + f.id);
        if (!el) { out.fields[f.key] = { missing: true }; return; }
        const label = el.closest('.form-group') ? (el.closest('.form-group').querySelector('label') || {}).textContent : '';
        out.fields[f.key] = {
          type: el.type, value: el.value, min: el.getAttribute('min'),
          step: el.getAttribute('step'), ph: el.getAttribute('placeholder'), label: (label || '').trim()
        };
      });
      const ms = modal.querySelector('#alCfgCompactMode');
      if (ms) out.mode = { value: ms.value, options: Array.from(ms.options).map(o => o.value) };
      return out;
    }, ALL_KEYS.map(k => ({ key: k, id: fieldId(k) })));

    const missing = ALL_KEYS.filter(k => !panel.fields[k] || panel.fields[k].missing);
    check('十个压缩参数全部渲染成输入框', missing.length === 0, missing.length ? '缺失: ' + missing.join(',') : 'ok');
    check('配置 Tab 分「触发条件 / 压缩口径与护栏」两组，各 6 与 4 项',
      panel.grids.length === 2 && panel.grids[0].n + panel.grids[1].n === 10
      && Math.max(panel.grids[0].n, panel.grids[1].n) === 6, JSON.stringify(panel.grids));
    check('两列栅格真的排成两列（.al-compact-grid 规则未被删）',
      panel.grids.every(g => g.cols === 2), JSON.stringify(panel.grids.map(g => g.cols)));
    check('组标题为中文且提到继承口径', panel.titles.length >= 2
      && panel.titles.some(t => t.indexOf('触发条件') >= 0) && panel.titles.some(t => t.indexOf('护栏') >= 0),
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
    check('压缩方式三选且默认 auto',
      panel.mode && panel.mode.value === 'auto'
      && panel.mode.options.slice().sort().join(',') === 'auto,detect,force', JSON.stringify(panel.mode));

    // ── 4. 一个都不填就保存：落库必须只剩 mode（留空 = 整个键不发）
    await clickSave(page);
    await waitCompactCount(page, nidsBefore.length + 1);
    const nidsAfter = await compactNids(page);
    const newNid = nidsAfter.filter(x => nidsBefore.indexOf(x) < 0)[0] || '';
    check('拖拽一次只多出一个压缩节点（新建节点有 id，且不覆盖出厂那个）',
      newNid && nidsAfter.length === nidsBefore.length + 1,
      JSON.stringify({ before: nidsBefore.length, after: nidsAfter.length, newNid: newNid }));
    // 后续步骤全按 newNid 定位（openCompactNodeModal 要点它、cardText 要查它）。
    // 这里不 fail-fast 的话，后面会退化成「等 30s 超时 + 一堆读的是出厂节点」的假绿/假红。
    if (!newNid) throw new Error('前置条件不满足（R6）：保存后画布没出现新的 compact 卡片，无法锁定刚建的那个节点');
    const stepA = await nodeCfg(page, newNid);
    check('接口与 DOM 的压缩节点数一致（画布确实重绘过）',
      stepA.count === nidsAfter.length,
      JSON.stringify({ domCount: nidsAfter.length, apiCount: stepA.count }));
    check('全空保存 → workConfig 只有 mode，十个键一个都没发',
      stepA.keys.join(',') === 'mode', 'keys=' + stepA.keys.join(','));
    await waitCard(page, newNid, '参数全继承全局');
    const subA = await cardText(page, newNid);
    check('卡片刻面显示「继承全局」而非静默省略',
      subA.indexOf('自动') >= 0 && subA.indexOf('参数全继承全局') >= 0, subA);

    // ── 5. 填两项覆写：落库必须恰好多出这两项，且是数字不是字符串
    await openCompactNodeModal(page, newNid);
    await page.selectOption('#alCfgCompactMode', 'force');
    await page.fill('#' + fieldId('contextCharBudget'), '30000');
    await page.fill('#' + fieldId('contextHeadProtect'), '5');
    await clickSave(page);
    const stepB = await nodeCfg(page, newNid);
    check('填两项后 workConfig 恰好为 mode + 这两项（其余八项仍不发）',
      stepB.keys.join(',') === ['contextCharBudget', 'contextHeadProtect', 'mode'].sort().join(','),
      'keys=' + stepB.keys.join(','));
    check('覆写值以数字落库（字符串会被后端覆盖层当成没填）',
      stepB.cfg.contextCharBudget === 30000 && stepB.cfg.contextHeadProtect === 5
      && typeof stepB.cfg.contextCharBudget === 'number', JSON.stringify(stepB.cfg));
    check('mode 落库为 force', stepB.cfg.mode === 'force', String(stepB.cfg.mode));
    await waitCard(page, newNid, '覆写 2 项参数');
    const subB = await cardText(page, newNid);
    check('卡片刻面改显「强制压一次 · 覆写 2 项参数」',
      subB.indexOf('强制压一次') >= 0 && subB.indexOf('覆写 2 项参数') >= 0, subB);

    // ── 6. 重开编辑器：已存的覆写必须回显在框里
    await openCompactNodeModal(page, newNid);
    const echoed = await page.evaluate((ids) => {
      const out = {};
      ids.forEach(function (x) { const el = document.querySelector('#' + x.id); out[x.key] = el ? el.value : null; });
      const ms = document.querySelector('#alCfgCompactMode');
      return { vals: out, mode: ms ? ms.value : null };
    }, ALL_KEYS.map(k => ({ key: k, id: fieldId(k) })));
    check('重开编辑器回显已存覆写', echoed.vals.contextCharBudget === '30000'
      && echoed.vals.contextHeadProtect === '5' && echoed.mode === 'force', JSON.stringify(echoed));
    const stillBlank = ALL_KEYS.filter(k => k !== 'contextCharBudget' && k !== 'contextHeadProtect'
      && echoed.vals[k] !== '');
    check('未覆写的八项在编辑器里保持空（空白≠0）', stillBlank.length === 0, stillBlank.join(','));

    // ── 7. 清空其中一个 = 撤销该覆写，不得留下 0 把护栏关掉
    await page.fill('#' + fieldId('contextHeadProtect'), '');
    await clickSave(page);
    const stepC = await nodeCfg(page, newNid);
    check('清空一个框 → 该键从 workConfig 移除（撤销覆写，而不是写 0）',
      stepC.keys.join(',') === 'contextCharBudget,mode'
      && stepC.cfg.contextHeadProtect === undefined, 'keys=' + stepC.keys.join(','));
    check('撤销一项覆写不影响另一项', stepC.cfg.contextCharBudget === 30000, JSON.stringify(stepC.cfg));
    await waitCard(page, newNid, '覆写 1 项参数');
    const subC = await cardText(page, newNid);
    check('卡片刻面同步为「覆写 1 项参数」', subC.indexOf('覆写 1 项参数') >= 0, subC);

    // ── 7b. 反证：全程只动刚拖出来的那一个，出厂回喂口上的压缩节点不得被顺带改写。
    //      （按「第一个节点」定位的旧写法在这里会静默改写出厂节点，而所有断言依旧全绿。）
    const seeded = nidsBefore[0] || '';
    const stepSeed = seeded ? await nodeCfg(page, seeded) : { missing: true };
    check('出厂压缩节点未被改写（仍只有 mode:auto）',
      seeded && !stepSeed.missing && stepSeed.keys.join(',') === 'mode' && stepSeed.cfg.mode === 'auto',
      JSON.stringify({ seeded: seeded, keys: stepSeed.keys, cfg: stepSeed.cfg }));

    // ── 8. 全程不得有前端报错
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
