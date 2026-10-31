// 验证：角色预设维护在真浏览器里的两族事——
//   A) 形状（2026-10-12 裁定）：「列表 / AI 新建 / 编辑」不再是同一张覆盖区里切出来的三块，
//      而是「覆盖区只剩列表 + 两张叠在它之上的弹式窗体」（#modalRpCreate / #modalRpEdit），
//      与值表那张 #modalModelForm 同一个形状。于是覆盖区本体连底部操作条一起没了，
//      「返回列表」和底部那枚「关闭」没了读者，列表这一层的出口只剩标题条那枚 ✕ 与 Esc。
//   B) 默认工具与 AI 新建的语义（null vs []、重名在调模型之前拦下、幻觉工具名播报……）。
//
// 为什么值得单独一套（Go 侧围栏 role_preset_default_tools_fence_test.go 已盯住静态接线）：
// 静态围栏能证明「两张窗体的钮各在自己的 .modal-foot 里」「路由三处拼出同一个字符串」，
// 但证明不了运行时真相 —— 弹式窗体是不是真的浮在覆盖区上（.modal 那层是 fixed 全屏容器，
// position 从 absolute 漂回默认值时静态一字不变）、生成期间按钮锁没锁、报错留在哪一层，
// 只有量矩形与掐时间才看得见。
// 假模型 fake_llm_preset.js 故意给了三个坑：name 与用户输入不同、defaultTools 里混一个
// 注册表里不存在的名字、以及被要求时压根不吐 tool_calls —— 三条各对一个真实失败模式。
//
// 断言清单：
//   1) 三条内置预设的「默认工具」格 = 后端 defaultTools 条数，且三条都真的非空
//   2) 列表这一层的形状：无底部操作条、无「返回列表」节点，两张录入窗体开场都关着
//   3) 新建只要一个角色名：窗体只有两个输入框，且它是浮在覆盖区上的一张卡片（四边留白 + 圆角）
//   4) AI 生成期间按钮锁住（连点会撞 UNIQUE，用户看着像第一次没生效）
//   5) 落库的 name 是用户打的那个，不是模型起的；其余四栏（定位/提示词/模式/工具）确实由模型填上
//   6) 幻觉工具名被丢弃、界面上播报出来（toast 里点名），且没进那份名单
//   7) 模型不按 function calling 产出 → 报错留在新建窗里、窗没被关，库里一行都不多
//   8) 重名报错快于一次模型调用，且留在新建窗里
//   9) 编辑窗体：叠在列表之上（覆盖区没被关）、第一个输入框在卡片可视区内、读数住在窗体自己的 foot 里
//  10) 工具面板真渲染、搜索框真过滤、展开按钮真生效；重名报错同样留在编辑表单里
//  11) 「不限制」与「限制但零工具」两种状态过完 HTTP 之后仍分得开（null vs []），列表三种读法分开
//  12) 窗体那枚 × 只收自己这一层；列表那一层的出口是标题条的 ✕；整张窗关掉再重开时两张窗体都复位
//  13) 套用到员工弹窗时真把员工的工具勾选改成预设那份；「不限制」的预设一格都不动
//  14) 「建议画布」那一列（2026-10-18 新增）：13 类清单只有一个出处（GET /loop-types），
//      三条内置预设各带了画布类型 —— 种子里那一格在界面上显形
//  15) AI 给的 loopType 落库、列表显示成中文 label、播报里点了这一格
//  16) 画布一致性闸的三种后果各一条：白名单型补工具 / 关工具型只报不改写 / 认不出的类型按不表态存。
//      判据是**差分**，一个工具名都不抄：手抄 E2EDefaultToolNames 会让本套件在出厂名单改动那天恒红
//  17) 编辑窗体里换一种画布保存后列表跟着改口（PUT 真带这一格），且不顺手改动工具名单
//  18) 「只在新建员工时铺画布」：套用预设写下 data-seed-loop，新建的 POST 带它、
//      编辑已有的 PUT 不带它，且已有员工的画布过完一次「套用 + 保存」一字未动
// 退出码：0=全通过 · 1=断言失败
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
// 与 run_role_preset_maint.sh 里 FAKE_DELAY 同一个数：它是「有没有真去调模型」的尺子。
const FAKE_DELAY = parseInt(process.env.MOWEN_FAKE_DELAY || '1400', 10);

// 与 fake_llm_preset.js 的 buildArguments 同源。改了那边不改这里，红的就是这两条断言本身。
const MODEL_GIVEN_NAME = '模型擅自改的名字';
const FAKE_TOOL = 'e2e_not_a_real_tool';
// 假模型没收到 E2E-CANVAS 标记时吐的那一类（fake_llm_preset.js 的 DEFAULT_LOOP_TYPE）。
// 它是 follow 档：节点上不写工具白名单，一致性闸一个字都不动，
// 于是「默认工具恰好是模型给的那两项」这类既有断言继续成立。
const MODEL_LOOP = 'react';

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 可见性一律按几何判：弹窗是 position:fixed 的覆盖层，offsetParent 在这种祖先下不可靠。
async function isVisible(page, sel) {
  return page.$eval(sel, el => {
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  }).catch(() => false);
}

const cbSel = list => list + ' .cap-item input[type=checkbox]';

// 面板里的搜索是按「label + name + desc + 分组中文名」整串匹配的（renderToolsGrouped 的 blob），
// 光比对 name 会把 doc_extract_text 这种「名字里没 pdf、描述里有」的合法命中判成失败。
async function toolBoxes(page, list) {
  return page.$$eval(cbSel(list), els => els.map(e => {
    const row = e.closest('.cap-item');
    return {
      name: e.getAttribute('data-name'),
      blob: (row ? row.textContent : '').toLowerCase(),
      checked: e.checked,
      disabled: e.disabled
    };
  }));
}

const fetchPresets = page =>
  page.evaluate(() => fetch('/api/ai/role-presets').then(r => r.json()).then(d => d.data || []));

const hintText = page => page.$eval('#rpFootHint', e => e.textContent.trim());

const rowCell = (page, name) => page.$$eval('#rpRows tr', (rows, nm) => {
  const r = rows.find(x => x.children[0].textContent.trim() === nm);
  return r ? r.children[3].textContent.trim() : null;
}, name);

// 整行的文字格：判「建议画布」落在哪一格时必须按位置读，只按内容找会把错位读成通过。
const rowCells = (page, name) => page.$$eval('#rpRows tr', (rows, nm) => {
  const r = rows.find(x => x.children[0].textContent.trim() === nm);
  return r ? Array.from(r.children).map(c => c.textContent.trim()) : null;
}, name);

// 最近一条 toast：画布↔工具那四格播报全在这里，DOM 别处没有第二个出口。
const lastToast = page => page.$$eval('#toasts .toast',
  els => (els.length ? els[els.length - 1].textContent : ''));

// 「回到列表」在新形状下就是两张录入窗体都收着 —— 列表那张是覆盖区，一直开着，
// 不存在「切回列表视图」这一步了。
const bothCardsClosed = () =>
  document.getElementById('modalRpCreate').hidden && document.getElementById('modalRpEdit').hidden;

const waitForBackToList = page =>
  page.waitForFunction(bothCardsClosed, null, { timeout: 15000 });

const waitForCreate = page =>
  page.waitForFunction(() => !document.getElementById('modalRpCreate').hidden, null, { timeout: 5000 });

const waitForEdit = page =>
  page.waitForFunction(() => !document.getElementById('modalRpEdit').hidden, null, { timeout: 5000 });

// 一步 AI 新建：点「+ AI 新建预设」→ 填角色名 → 点生成 → 等窗体自己收掉（成功才关，失败留在原地）。
// 生成失败时这里会超时抛错（rc=2），不会让后面的断言在旧数据上继续跑。
async function createByAI(page, name, hint) {
  await page.click('#rpNew');
  await waitForCreate(page);
  await page.fill('#rpCName', name);
  if (hint) await page.fill('#rpCHint', hint);
  await page.click('#rpCGo');
  await waitForBackToList(page);
}

const waitForCreateErr = page =>
  page.waitForFunction(() => document.querySelector('#rpCreateErr').textContent.trim() !== '', null, { timeout: 15000 });

const waitForFormErr = page =>
  page.waitForFunction(() => document.querySelector('#rpFormErr').textContent.trim() !== '', null, { timeout: 15000 });

async function openEdit(page, name) {
  await page.$$eval('#rpRows tr', (rows, nm) => {
    rows.find(x => x.children[0].textContent.trim() === nm).querySelector('[data-act="edit"]').click();
  }, name);
  await waitForEdit(page);
  await page.waitForFunction(
    () => document.querySelectorAll('#rpToolsList .cap-item input[type=checkbox]').length > 20,
    null, { timeout: 8000 });
}

// 一项一项取消勾选。每轮重新查一遍 DOM：面板在 change 里整块重绘，
// 拿一份旧快照连着点两下，第二下会打在已经脱离文档的节点上（点了等于没点）。
async function uncheckEveryTool(page) {
  for (let guard = 0; guard < 12; guard++) {
    const on = (await toolBoxes(page, '#rpToolsList')).filter(x => x.checked);
    if (!on.length) return true;
    await page.click('#rpToolsList .cap-item input[data-name="' + on[0].name + '"]');
    await page.waitForTimeout(150);
  }
  return false;
}

/** 量一张录入窗体「浮在覆盖区上」的形状：卡片四边都不贴住覆盖区、带圆角投影，
 *  且它的操作钮住在卡片自己的 .modal-foot 里（覆盖区那一层已经没有 .modal-foot）。
 *  四边用 >20 的阈值与值表那格 T9b 同一口径；卡片正文四边对卡片的内距不在这套里量，
 *  那条判据的唯一出处是 verify_maint_tables.js 的 T9e/T9g/T9h（同一个 measureInsets，别抄第二份）。 */
async function measureCard(page, id) {
  return page.evaluate(mid => {
    const form = document.getElementById(mid);
    const region = document.getElementById('modalRolePresets');
    const box = form.querySelector('.modal-box').getBoundingClientRect();
    const t = region.querySelector('.modal-box').getBoundingClientRect();
    const cs = getComputedStyle(form.querySelector('.modal-box'));
    return {
      shown: !form.hidden && box.width > 200 && box.height > 200,
      gaps: [box.left - t.left, t.right - box.right, box.top - t.top, t.bottom - box.bottom].map(n => Math.round(n)),
      radius: parseFloat(cs.borderRadius),
      shadow: cs.boxShadow !== 'none',
      regionOpen: !region.hidden,
      regionFoots: region.querySelectorAll('.modal-foot').length,
      cardFoots: form.querySelectorAll('.modal-foot').length
    };
  }, id);
}

(async () => {
  let browser = null;
  let rc = 0;
  const P1 = 'e2e-三项工具';
  const P2 = 'e2e-不限制';
  const P3 = 'e2e-零工具';
  const PBAD = 'e2e-E2E-NO-TOOLCALL';
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const a = await H.openApp(browser, BASE, WID);
    const p = a.page;

    // ── 1. 入口：更多功能菜单 → 角色预设维护
    await p.click('#tsMenuBtn');
    await p.waitForSelector('#tsMenuRolePresets', { timeout: 5000 });
    await p.click('#tsMenuRolePresets');
    await p.waitForSelector('#modalRolePresets:not([hidden])', { timeout: 5000 });
    check('入口：「更多功能」菜单能打开角色预设维护弹窗', true);

    // ── 2. 开场只有列表：两张录入窗体都关着，且覆盖区这一层不再有底部操作条
    await p.waitForFunction(() => document.querySelectorAll('#rpRows tr').length >= 3, null, { timeout: 8000 });
    const shape0 = await p.evaluate(() => ({
      listRows: document.querySelectorAll('#rpRows tr').length,
      createHidden: document.getElementById('modalRpCreate').hidden,
      editHidden: document.getElementById('modalRpEdit').hidden,
      foots: document.querySelectorAll('#modalRolePresets .modal-foot').length,
      gone: ['rpListView', 'rpCreateView', 'rpBack', 'rpCancel']
        .filter(i => document.getElementById(i))
    }));
    check('首屏只有列表（新建与编辑两张窗体开场都关着）',
      shape0.listRows >= 3 && shape0.createHidden && shape0.editHidden, JSON.stringify(shape0));
    check('覆盖区本体没有底部操作条，且「返回列表 / 关闭」那四个旧节点一个都不剩',
      shape0.foots === 0 && shape0.gone.length === 0,
      'modal-foot=' + shape0.foots + ' 残留=' + JSON.stringify(shape0.gone));

    // ── 3. 内置预设的默认工具格与后端一致（D4 回填的可见面：三格都不该是「不限制」）
    const seeded = (await fetchPresets(p)).filter(x => x.builtIn);
    const cellOf = async n => await rowCell(p, n);
    const seedBad = [];
    for (const s of seeded) {
      const c = await cellOf(s.name);
      if (c !== (s.defaultTools || []).length + ' 个') seedBad.push([s.name, c, (s.defaultTools || []).length]);
    }
    check('三条内置预设的「默认工具」格 = 后端 defaultTools 条数',
      seeded.length === 3 && seedBad.length === 0,
      'seeded=' + seeded.length + ' 不符=' + JSON.stringify(seedBad));
    check('内置预设都真的带了工具（升级上来的空列已被回填，不是三条全挂「不限制」）',
      seeded.every(s => Array.isArray(s.defaultTools) && s.defaultTools.length > 0),
      JSON.stringify(seeded.map(s => [s.name, s.defaultTools === null ? 'null' : s.defaultTools.length])));

    // ── 3b. 「建议画布」那一列的两个出处：GET /loop-types 的清单 + 种子里带上的类型
    const loopTypes = await p.evaluate(() =>
      fetch('/api/ai/role-presets/loop-types').then(r => r.json()).then(d => (d && d.data) || []));
    // 那一格显示 label，label 的唯一出处就是这份清单 ⇒ 期望值从这里反推。
    // 前端要是自己抄了一份中文文案（或把字面值直接画上去），下面那条立刻对不上——这就是「一个出处」的牙。
    const labelOf = t => {
      if (!t) return '不表态';
      const hit = loopTypes.filter(x => x.type === t)[0];
      return hit ? hit.label : t;
    };
    check('GET /loop-types 每一类都带 type + 中文 label + 说明，类型不重复',
      loopTypes.length >= 13 && new Set(loopTypes.map(x => x.type)).size === loopTypes.length
        && loopTypes.every(x => x.type && x.label && x.description),
      'n=' + loopTypes.length);
    const canvasBad = [];
    for (const s of seeded) {
      const cs = await rowCells(p, s.name);
      if (!cs) { canvasBad.push([s.name, '查无此行']); continue; }
      // 7 = 名称/角色/工作模式/默认工具/建议画布/内置/操作：整行格数在这里顺带钉住。
      // 表头加一列而渲染少画一格时，画布名会落到「内置」那列下面，逐格读法就全错了。
      if (cs.length !== 7) { canvasBad.push([s.name, '这一行 ' + cs.length + ' 格']); continue; }
      if (!s.loopType) { canvasBad.push([s.name, '库里没带画布类型']); continue; }
      if (cs[4] !== labelOf(s.loopType)) { canvasBad.push([s.name, cs[4] + ' != ' + labelOf(s.loopType)]); }
    }
    check('三条内置预设都带了建议画布，列表那一格就是清单里的中文 label',
      canvasBad.length === 0, JSON.stringify(canvasBad));

    // ── 4. 新建窗体的形状：只有两个输入框，角色名是唯一的必填项，且它是浮在覆盖区上的一张卡片
    await p.click('#rpNew');
    await waitForCreate(p);
    check('点「新建」出 AI 新建窗体（列表那张覆盖区没被关，编辑窗没跟着开）',
      (await isVisible(p, '#modalRpCreate')) && !(await isVisible(p, '#modalRpEdit')),
      'create=' + (await isVisible(p, '#modalRpCreate')));
    const createInputs = await p.$$eval('#modalRpCreate .modal-body input', els => els.map(e => e.id));
    check('新建窗体只有「角色名 + 一句补充」两个输入框（人工填整张表的路已经取消）',
      createInputs.length === 2 && createInputs.join('|') === 'rpCName|rpCHint', JSON.stringify(createInputs));
    const card1 = await measureCard(p, 'modalRpCreate');
    check('新建窗体浮在覆盖区上：四边都留白、有圆角投影，钮在卡片自己的 foot 里',
      card1.shown && Math.min.apply(null, card1.gaps) > 20 && card1.radius > 0 && card1.shadow
      && card1.regionOpen && card1.cardFoots === 1 && card1.regionFoots === 0,
      JSON.stringify(card1));
    const geo = await p.evaluate(() => {
      const b = document.querySelector('#modalRpCreate .modal-body').getBoundingClientRect();
      const f = document.querySelector('#rpCName').getBoundingClientRect();
      return { bodyTop: Math.round(b.top), bodyBottom: Math.round(b.bottom), top: Math.round(f.top), bottom: Math.round(f.bottom) };
    });
    check('角色名输入框落在窗体可视区内（旧版表单沉在 320px 长列表下方）',
      geo.top >= geo.bodyTop && geo.bottom <= geo.bodyBottom, JSON.stringify(geo));

    // ── 5. 空名点生成：本地就拦下，一个请求都不发，报错留在卡片里
    await p.click('#rpCGo');
    await p.waitForFunction(() => document.querySelector('#rpCreateErr').textContent.trim() !== '', null, { timeout: 3000 })
      .catch(() => {});
    check('没填角色名就点生成 → 当场在原地提示，不进 loading、窗体不关',
      (await p.$eval('#rpCreateErr', e => e.textContent.trim())).length > 0
        && !(await p.$eval('#rpCGo', e => e.classList.contains('btn-loading')))
        && !(await p.$eval('#modalRpCreate', e => e.hidden)),
      await p.$eval('#rpCreateErr', e => e.textContent.trim()));

    // ── 6. AI 新建第一条：生成期间按钮锁住，收尾后窗体自己收掉
    await p.fill('#rpCName', P1);
    await p.fill('#rpCHint', '偏 MySQL 与慢查询');
    const clickT0 = Date.now();
    await p.click('#rpCGo');
    let sawLoading = true;
    await p.waitForFunction(() => document.querySelector('#rpCGo').classList.contains('btn-loading')
      && document.querySelector('#rpCGo').disabled, null, { timeout: 900 }).catch(() => { sawLoading = false; });
    await waitForBackToList(p);
    const genMs = Date.now() - clickT0;
    check('一次模型调用期间按钮进 loading 并禁用（连点会建出撞名的第二条）', sawLoading, 'loading 未观察到');
    check('生成确实等了时间（假模型延迟 ' + FAKE_DELAY + 'ms，实测 ' + genMs + 'ms）', genMs >= FAKE_DELAY * 0.5,
      'ms=' + genMs);

    const afterAI = await fetchPresets(p);
    const row1 = afterAI.find(x => x.name === P1);
    check('落库的角色名是用户打的那个，不是模型起的',
      !!row1 && !afterAI.some(x => x.name === MODEL_GIVEN_NAME),
      'found=' + !!row1 + ' 模型名那条也在=' + afterAI.some(x => x.name === MODEL_GIVEN_NAME));
    check('其余字段由模型填上：角色定位、提示词、工作模式都真进了库',
      !!row1 && row1.systemPrompt.length > 20 && row1.mode === 'plan' && row1.role === '假模型生成的角色定位',
      'promptLen=' + (row1 && row1.systemPrompt.length) + ' mode=' + (row1 && row1.mode) + ' role=' + (row1 && row1.role));
    check('默认工具取到模型给的那份，且幻觉名被剔除（只剩 read_file + grep）',
      !!row1 && Array.isArray(row1.defaultTools)
        && row1.defaultTools.slice().sort().join('|') === 'grep|read_file',
      JSON.stringify(row1 && row1.defaultTools));
    check('列表里那一格按真实条数显示', (await rowCell(p, P1)) === '2 个', await rowCell(p, P1));
    // 播报：丢掉的工具名必须让用户看见，否则他以为这个角色有两个工具、实际少一个也说不清。
    const toastText = await p.$$eval('#toasts .toast', els => els.map(e => e.textContent).join('\n'));
    check('被丢弃的幻觉工具名在提示里点了名（不是静默少一个工具）',
      toastText.indexOf(FAKE_TOOL) >= 0 && toastText.indexOf('2 项') >= 0,
      toastText.slice(0, 160));
    const cells1 = await rowCells(p, P1);
    check('AI 给的画布类型真的落库（假模型没被打 E2E-CANVAS 标记时是 ' + MODEL_LOOP + '）',
      !!row1 && row1.loopType === MODEL_LOOP, 'loopType=' + JSON.stringify(row1 && row1.loopType));
    check('列表「建议画布」格显示中文 label 而不是字面值（与库里那一格同一个出处）',
      !!cells1 && cells1[4] === labelOf(MODEL_LOOP) && cells1[4] !== MODEL_LOOP,
      JSON.stringify(cells1 && cells1[4]));
    check('播报里点了建议画布这一格：用户看得见 AI 替他选了哪张画布',
      toastText.indexOf('建议画布') >= 0, toastText.slice(0, 220));

    // ── 7. 模型没按 function calling 产出：报错留在新建窗里，一行都不落库
    await p.click('#rpNew');
    await waitForCreate(p);
    await p.fill('#rpCName', PBAD);
    await p.click('#rpCGo');
    await waitForCreateErr(p);
    check('模型只回自然语言时：报错留在新建窗里，不闪一条会自己消失的 toast，窗体也没关',
      (await p.$eval('#rpCreateErr', e => e.textContent.trim())).length > 0
        && !(await p.$eval('#modalRpCreate', e => e.hidden)),
      await p.$eval('#rpCreateErr', e => e.textContent.trim()));
    check('坏产出一行都没落库（列表里查无此角色）',
      !(await fetchPresets(p)).some(x => x.name === PBAD));
    await p.click('#rpCreateCancel');
    await waitForBackToList(p);

    // ── 8. 重名：必须在调模型之前拦下，用户等的时间远小于一轮生成
    await p.click('#rpNew');
    await waitForCreate(p);
    await p.fill('#rpCName', P1);
    const dupT0 = Date.now();
    await p.click('#rpCGo');
    await waitForCreateErr(p);
    const dupMs = Date.now() - dupT0;
    check('重名报错留在新建窗里，且快于一轮模型调用（= 真没为必败的请求烧一次生成）',
      (await p.$eval('#rpCreateErr', e => e.textContent.trim())).indexOf('已被占用') >= 0
        && dupMs < FAKE_DELAY && !(await p.$eval('#modalRpCreate', e => e.hidden)),
      'err=' + await p.$eval('#rpCreateErr', e => e.textContent.trim()) + ' ms=' + dupMs + ' vs 延迟=' + FAKE_DELAY);
    await p.click('#rpCreateCancel');
    await waitForBackToList(p);

    // ── 9. 编辑窗体：叠在列表之上 + 回显 AI 存下的那两项
    await openEdit(p, P1);
    const card2 = await measureCard(p, 'modalRpEdit');
    check('点「编辑」出编辑窗体：浮在覆盖区上（列表没被关），钮在卡片自己的 foot 里',
      card2.shown && Math.min.apply(null, card2.gaps) > 20 && card2.radius > 0
      && card2.regionOpen && card2.regionFoots === 0,
      JSON.stringify(card2));
    check('保存 / 取消成对住在窗体自己的底部操作条里，读数那一枚也在同一层',
      await p.$$eval('#modalRpEdit .modal-foot',
        fs => fs.length === 1 && ['rpSave', 'rpEditCancel', 'rpFootHint']
          .every(id => fs[0].querySelector('#' + id))),
      'foot 数=' + await p.$$eval('#modalRpEdit .modal-foot', fs => fs.length));
    const formGeo = await p.evaluate(() => {
      const b = document.querySelector('#modalRpEdit .modal-body').getBoundingClientRect();
      const f = document.querySelector('#rpFName').getBoundingClientRect();
      return { bodyTop: Math.round(b.top), bodyBottom: Math.round(b.bottom), top: Math.round(f.top), bottom: Math.round(f.bottom) };
    });
    check('编辑表单的第一个输入框在卡片可视区内', formGeo.top >= formGeo.bodyTop && formGeo.bottom <= formGeo.bodyBottom,
      JSON.stringify(formGeo));
    const echoed = (await toolBoxes(p, '#rpToolsList')).filter(x => x.checked).map(x => x.name).sort();
    check('AI 存的默认工具在面板里原样回显（总开关已勾、恰好那两项）',
      (await p.$eval('#rpFCapOn', e => e.checked)) && echoed.join('|') === 'grep|read_file',
      'checked=' + JSON.stringify(echoed));
    const reFill = await p.evaluate(() => ({
      len: document.querySelector('#rpFPrompt').value.length,
      cnt: document.querySelector('#rpFPromptCount').textContent.trim()
    }));
    check('提示词与计数一并回填', reFill.cnt === reFill.len + ' 字', JSON.stringify(reFill));

    // ── 10. 提示词随内容长高
    const long = Array.from({ length: 12 }, (_, i) =>
      '第' + (i + 1) + ' 行：这是一段足够长的角色设定文字，用来验证输入框会不会一直只有四行。').join('\n');
    await p.fill('#rpFPrompt', long);
    await p.waitForTimeout(200);
    const ta = await p.evaluate(() => {
      const e = document.querySelector('#rpFPrompt');
      return { h: Math.round(e.getBoundingClientRect().height), sh: e.scrollHeight, len: e.value.length };
    });
    check('提示词计数与字数一致', (await p.$eval('#rpFPromptCount', e => e.textContent.trim())) === ta.len + ' 字');
    check('提示词框长到装得下 12 行（不再内部滚动）', ta.h >= 220 && ta.sh <= ta.h + 2, JSON.stringify(ta));

    // ── 11. 工具面板：搜索与展开在真 DOM 里成立（面板住在编辑窗体里，不再属于覆盖区）
    const expBtn = '#modalRpEdit .cap-tools-bar .cap-tools-expand-all';
    if ((await p.$eval(expBtn, e => e.textContent.trim())) === '全部展开') await p.click(expBtn);
    await p.waitForTimeout(200);
    const all = await toolBoxes(p, '#rpToolsList');
    check('面板列出全部工具、可勾项未被灰化', all.length > 20 && all.every(x => !x.disabled), 'n=' + all.length);
    check('底部读数实时反映（已勾 2 个）', (await hintText(p)) === '默认工具：已勾 2 个', await hintText(p));
    await p.fill('#modalRpEdit .cap-tools-search', 'pdf');
    await p.waitForTimeout(300);
    const hit = await toolBoxes(p, '#rpToolsList');
    check('搜索框打字即时过滤（bar 与容器的兄弟关系在真 DOM 里成立）',
      hit.length > 0 && hit.length < all.length
        && hit.every(x => x.blob.indexOf('pdf') >= 0)
        && hit.some(x => x.name.indexOf('pdf') >= 0),
      'hit=' + hit.length + ' of ' + all.length + ' -> ' + JSON.stringify(hit.map(x => x.name)));
    await p.fill('#modalRpEdit .cap-tools-search', 'zzz-不存在');
    await p.waitForTimeout(300);
    check('搜不到时有明确空态而不是空白面板',
      (await p.$$eval('#rpToolsList .cap-empty', e => e.length)) === 1);
    await p.fill('#modalRpEdit .cap-tools-search', '');
    await p.waitForTimeout(300);
    if ((await p.$eval(expBtn, e => e.textContent.trim())) === '全部展开') await p.click(expBtn);
    await p.waitForTimeout(200);

    // ── 12. 编辑窗体里的重名：改成一个已存在的名字
    await p.fill('#rpFName', seeded[0].name);
    await p.click('#rpSave');
    await waitForFormErr(p);
    check('编辑里改名撞车：报错留在表单里、窗体不关（旧版只闪一条会自己消失的 toast）',
      (await p.$eval('#rpFormErr', e => e.textContent.trim())).indexOf('已被占用') >= 0
        && (await isVisible(p, '#modalRpEdit')),
      await p.$eval('#rpFormErr', e => e.textContent.trim()));
    await p.fill('#rpFName', P1);

    // ── 13. 勾第三项并保存：编辑路径真的写回
    await p.click('#rpToolsList .cap-item input[data-name="list_dir"]');
    await p.waitForTimeout(200);
    check('勾三项后读数变 3', (await hintText(p)) === '默认工具：已勾 3 个', await hintText(p));
    await p.click('#rpSave');
    await waitForBackToList(p);
    check('保存后窗体收掉回到列表，该行的「默认工具」格 = 3 个', (await rowCell(p, P1)) === '3 个', await rowCell(p, P1));
    let list = await fetchPresets(p);
    const saved = list.find(x => x.name === P1);
    check('后端把这份名单原样存下（grep + list_dir + read_file）',
      !!saved && saved.defaultTools.slice().sort().join('|') === 'grep|list_dir|read_file',
      JSON.stringify(saved && saved.defaultTools));

    // ── 14. 另外两条也走 AI 新建，再在编辑里改成「不限制」与「零工具」
    await createByAI(p, P2);
    await openEdit(p, P2);
    await p.click('#rpFCapOn');
    await p.waitForTimeout(300);
    check('关掉总开关后读数立刻改口为「不限制」', (await hintText(p)) === '默认工具：不限制', await hintText(p));
    await p.click('#rpSave');
    await waitForBackToList(p);
    await createByAI(p, P3);
    await openEdit(p, P3);
    const converged = await uncheckEveryTool(p);
    check('开而不勾：读数停在「已勾 0 个」而不是「不限制」（两者不是一回事）',
      converged && (await hintText(p)) === '默认工具：已勾 0 个', '收敛=' + converged + ' hint=' + await hintText(p));
    await p.click('#rpSave');
    await waitForBackToList(p);

    // ── 15. 三种形状过完 HTTP 之后仍互不混淆
    list = await fetchPresets(p);
    const free = list.find(x => x.name === P2);
    const zero = list.find(x => x.name === P3);
    check('编辑里关掉总开关 = 存 null（不是 []：零工具与不限制是两件事）',
      !!free && free.defaultTools === null, JSON.stringify(free && free.defaultTools));
    check('开而不勾 = 存空数组（真·零工具，和 null 不是一回事）',
      !!zero && Array.isArray(zero.defaultTools) && zero.defaultTools.length === 0,
      JSON.stringify(zero && zero.defaultTools));
    const cFree = await rowCell(p, P2);
    const cZero = await rowCell(p, P3);
    check('列表里三种读法分开显示（3 个 / 不限制 / 零工具）',
      (await rowCell(p, P1)) === '3 个' && cFree === '不限制' && cZero === '零工具',
      P1 + '=' + await rowCell(p, P1) + ' / ' + P2 + '=' + cFree + ' / ' + P3 + '=' + cZero);

    // ── 15b. 画布一致性闸的三种后果。同一封假 arguments（read_file + grep + 一枚幻觉名）
    //      换三种画布各得一种下场：白名单型补齐画布节点自己要的那几枚 /
    //      关工具型只报不改写 / 认不出的类型按「不表态」存。
    //      判据是差分（比标准循环那一格多出哪几枚），一份出厂名单都不抄。
    const PGAP = 'e2e-画布要什么补什么';
    const PDIS = 'e2e-画布关着工具';
    const PBOGUS = 'e2e-画布类型不认识';
    await createByAI(p, PGAP, '跑浏览器测试 E2E-CANVAS=e2e-test');
    const gapToast = await lastToast(p);
    const gap = (await fetchPresets(p)).filter(x => x.name === PGAP)[0];
    check('白名单型画布：预设名单被补齐到「画布节点放行的那些」（比标准循环那一格多几枚，原有两项没被换掉）',
      !!gap && gap.loopType === 'e2e-test' && Array.isArray(gap.defaultTools)
        && gap.defaultTools.length > (row1.defaultTools || []).length
        && ['grep', 'read_file'].every(n => gap.defaultTools.indexOf(n) >= 0),
      'n=' + (gap && gap.defaultTools && gap.defaultTools.length)
        + ' vs 基准 ' + ((row1.defaultTools || []).length));
    check('补了哪几枚在播报里点了名（不是静默多出几个工具）',
      /按画布补齐了 \d+ 枚工具：/.test(gapToast), String(gapToast).slice(0, 240));

    await createByAI(p, PDIS, '纯问答一步生成 E2E-CANVAS=simple');
    const disToast = await lastToast(p);
    const dis = (await fetchPresets(p)).filter(x => x.name === PDIS)[0];
    check('关工具型画布不把白名单抹成零工具：defaultTools 是角色能力，画布是这一轮怎么跑',
      !!dis && dis.loopType === 'simple'
        && (dis.defaultTools || []).slice().sort().join('|') === 'grep|read_file',
      JSON.stringify(dis && dis.defaultTools));
    check('但「这一轮调不动工具」照样播报（不改写不等于不吭声）',
      String(disToast).indexOf('不会生效') >= 0, String(disToast).slice(0, 240));

    await createByAI(p, PBOGUS, '随便写点 E2E-CANVAS=not-a-real-canvas');
    const bogusToast = await lastToast(p);
    const bogus = (await fetchPresets(p)).filter(x => x.name === PBOGUS)[0];
    check('认不出的画布类型既不回落 standard、也不整单失败：按「不表态」存',
      !!bogus && bogus.loopType === '', 'loopType=' + JSON.stringify(bogus && bogus.loopType));
    check('原值在播报里点了名，列表那一格读作「不表态」而不是空白',
      String(bogusToast).indexOf('not-a-real-canvas') >= 0
        && (await rowCells(p, PBOGUS))[4] === '不表态',
      String(bogusToast).slice(0, 240));

    // ── 15c. 编辑窗体换一种画布：下拉的选项与回显、PUT 真带这一格、且不顺手改工具名单
    await openEdit(p, PGAP);
    const sel = await p.evaluate(() => {
      const s = document.querySelector('#rpFLoopType');
      return { value: s.value, n: s.options.length, first: s.options[0].value };
    });
    check('编辑窗体的「建议画布」下拉：不表态打头、其余按清单全列，当前值就是库里那一格',
      sel.n === loopTypes.length + 1 && sel.first === '' && sel.value === 'e2e-test',
      JSON.stringify(sel));
    const gapTools = ((gap && gap.defaultTools) || []).length;
    await p.selectOption('#rpFLoopType', 'standard');
    await p.click('#rpSave');
    await waitForBackToList(p);
    const gapAfter = (await fetchPresets(p)).filter(x => x.name === PGAP)[0];
    check('换一种画布保存后写回成功（PUT 带 loopType），列表那一格跟着改口',
      !!gapAfter && gapAfter.loopType === 'standard'
        && (await rowCells(p, PGAP))[4] === labelOf('standard'),
      'loopType=' + JSON.stringify(gapAfter && gapAfter.loopType));
    check('换画布不会顺手改动工具名单：一致性闸只在 AI 新建那一次动手',
      !!gapAfter && (gapAfter.defaultTools || []).length === gapTools,
      'n=' + (gapAfter && (gapAfter.defaultTools || []).length) + ' vs ' + gapTools);

    // ── 16. 重开编辑：三项勾着、提示词回填（改完再进来还得是那份）
    await openEdit(p, P1);
    const back = (await toolBoxes(p, '#rpToolsList')).filter(x => x.checked).map(x => x.name).sort();
    check('重新打开编辑：恰好那三项是勾的', back.join('|') === 'grep|list_dir|read_file', JSON.stringify(back));
    // 卡片自己的 × 只收这一层：覆盖区那张要还开着（列表这一层已经没有底部那枚「关闭」了）。
    await p.click('#modalRpEdit .modal-head .x');
    const onlyCardClosed = await p.evaluate(() => ({
      edit: document.getElementById('modalRpEdit').hidden,
      list: !document.getElementById('modalRolePresets').hidden
    }));
    check('编辑窗那枚 × 只收自己一层，列表覆盖区没被连带关掉',
      onlyCardClosed.edit && onlyCardClosed.list, JSON.stringify(onlyCardClosed));
    // 列表这一层的出口只剩工作区标签上那枚 ✕（2026-10-29 起面板自带标题条整条退场）：
    // 它关的是整页（面板本体），标签一并摘掉。那枚 ✕ 只在悬停标签时显形（2026-10-30 裁定）。
    await p.hover('#workTabs [data-wt="rp"]');
    await p.click('#workTabs [data-wt-close="rp"] svg');
    // state:'hidden' —— 选择器里的 [hidden] 与默认判据（可见）是互相矛盾的：那一格永远等不到，
    // 报出来的是「超时」而不是「没关上」。整条套件此前在上一步就断了，所以这一步从没跑到过。
    await p.waitForSelector('#modalRolePresets', { state: 'hidden', timeout: 5000 });

    // ── 16b 整张窗关掉再重开：两张录入窗体不许带着上一次的开关状态回来
    //      （openRolePresetsModal 里那两句 rpCreateOpen(false) / rpEditOpen(false) 的唯一牙：
    //      少了它们，第二次进来眼前先是一片旧表单，列表要再点一次取消才露出来。）
    await p.click('#tsMenuBtn');
    await p.waitForSelector('#tsMenuRolePresets', { timeout: 5000 });
    await p.click('#tsMenuRolePresets');
    await p.waitForSelector('#modalRolePresets:not([hidden])', { timeout: 5000 });
    const reopened = await p.evaluate(() => ({
      list: !document.getElementById('modalRolePresets').hidden,
      create: document.getElementById('modalRpCreate').hidden,
      edit: document.getElementById('modalRpEdit').hidden
    }));
    check('关掉整张窗再重开：列表回来，两张录入窗体都是关着的',
      reopened.list && reopened.create && reopened.edit, JSON.stringify(reopened));
    // 收尾把这一页再关掉：它是 z-index 121 的整块覆盖层，留着下一步（员工弹窗）就点不着了。
    await p.hover('#workTabs [data-wt="rp"]');
    await p.click('#workTabs [data-wt-close="rp"] svg');
    await p.waitForSelector('#modalRolePresets', { state: 'hidden', timeout: 5000 });

    // ── 17. 套用到员工弹窗：预设的默认工具真的改到员工勾选上
    await p.click('#btnEditEmployee');
    await p.waitForSelector('#modalWorker:not([hidden])', { timeout: 5000 });
    await p.waitForFunction(
      () => document.querySelectorAll('#toolsList .cap-item input[type=checkbox]').length > 20,
      null, { timeout: 8000 });
    const workerBefore = (await toolBoxes(p, '#toolsList')).filter(x => x.checked).map(x => x.name).sort();
    await p.click('#btnRolePreset');
    await p.waitForSelector('#rolePresetList .role-preset-item', { timeout: 5000 });
    await p.click('#rolePresetList .role-preset-item[data-id="' + saved.id + '"]');
    await p.waitForTimeout(500);
    const afterChecked = (await toolBoxes(p, '#toolsList')).filter(x => x.checked).map(x => x.name).sort();
    check('套用带工具的预设：员工的工具勾选变成那三项',
      afterChecked.join('|') === 'grep|list_dir|read_file' && (await p.$eval('#cap_tools_enabled', e => e.checked)),
      'before=' + JSON.stringify(workerBefore) + ' after=' + JSON.stringify(afterChecked));

    // ── 18. 「不限制」的预设一格都不动
    await p.click('#btnRolePreset');
    await p.waitForSelector('#rolePresetList .role-preset-item', { timeout: 5000 });
    await p.click('#rolePresetList .role-preset-item[data-id="' + free.id + '"]');
    await p.waitForTimeout(500);
    const untouched = (await toolBoxes(p, '#toolsList')).filter(x => x.checked).map(x => x.name).sort();
    check('套用「不限制」的预设：员工勾选一格都不动（null 绝不能被当成 []）',
      untouched.join('|') === 'grep|list_dir|read_file', JSON.stringify(untouched));

    // ── 19. 反证：「零工具」的预设应当真的收成零工具（三种形状各有不同后果）
    await p.click('#btnRolePreset');
    await p.waitForSelector('#rolePresetList .role-preset-item', { timeout: 5000 });
    await p.click('#rolePresetList .role-preset-item[data-id="' + zero.id + '"]');
    await p.waitForTimeout(500);
    const none = (await toolBoxes(p, '#toolsList')).filter(x => x.checked).map(x => x.name);
    check('套用「零工具」的预设：员工被收成一项都不勾', none.length === 0, JSON.stringify(none));

    // ── 20. 「只在新建员工时铺画布」这条裁定的前端那一半：
    //      data-seed-loop 的三个动作（开表单清 / 套用写 / 保存读）+ 新建与编辑两条分支各自的出站请求。
    const seedAttr = await p.$eval('#modalWorker', e => e.getAttribute('data-seed-loop'));
    check('套用带画布的预设：员工弹窗记下这一格（连「零工具」那张也带着 react 画布）',
      seedAttr === MODEL_LOOP, 'data-seed-loop=' + JSON.stringify(seedAttr));

    const graphOf = id => p.evaluate(async wid => {
      const d = await fetch('/api/ai/workers/' + wid + '/agentloop').then(r => r.json());
      const g = (d && d.data) || {};
      return { type: g.loopType || '', nodes: (g.nodes || []).length };
    }, id);
    const baseGraph = await graphOf(WID);

    const sent = [];
    p.on('request', r => {
      if (r.method() !== 'POST' && r.method() !== 'PUT') return;
      if (!/\/api\/ai\/workers(\/[^/?]+)?$/.test(r.url())) return;
      sent.push({ m: r.method(), b: r.postData() || '' });
    });
    await p.click('#createOk');
    await p.waitForTimeout(700);
    const put = sent.filter(x => x.m === 'PUT').pop();
    check('编辑已有员工保存：PUT 一个 loopType 都不带（带上就等于给他重铺一张图）',
      !!put && put.b.indexOf('loopType') < 0, 'body=' + (put ? put.b.slice(0, 200) : '没抓到 PUT'));
    const afterPut = await graphOf(WID);
    check('已有员工的画布过完一次「套用预设 + 保存」一字未动',
      afterPut.type === baseGraph.type && afterPut.nodes === baseGraph.nodes,
      JSON.stringify(afterPut) + ' vs ' + JSON.stringify(baseGraph));

    await p.click('#createCancel').catch(() => {});
    await p.click('#btnNewWorker');
    await p.waitForSelector('#modalWorker:not([hidden])', { timeout: 5000 });
    check('开新建表单先把「待铺画布」清成空（残留会让一次普通新建拿到别人的画布）',
      (await p.$eval('#modalWorker', e => e.getAttribute('data-seed-loop'))) === '',
      'data-seed-loop=' + await p.$eval('#modalWorker', e => e.getAttribute('data-seed-loop')));
    const NEWW = 'e2e-按预设铺画布';
    await p.click('#btnRolePreset');
    await p.waitForSelector('#rolePresetList .role-preset-item', { timeout: 5000 });
    await p.click('#rolePresetList .role-preset-item[data-id="' + dis.id + '"]');
    await p.waitForTimeout(300);
    // 名称要在套用之后再打：applyRolePreset 会把名称换成预设的名字，先打就被冲掉。
    // 这里用 PDIS（simple）而不是 PGAP：后者在 15c 已被改成 standard，拿它铺图就测不出「按预设那一类」。
    await p.fill('#fName', NEWW);
    await p.click('#createOk');
    await p.waitForTimeout(1400);
    const post = sent.filter(x => x.m === 'POST').pop();
    check('新建员工的 POST 带上这一格（workers 表没有这列，它唯一的作用是决定铺哪张模板图）',
      !!post && post.b.indexOf('"loopType":"simple"') >= 0,
      'body=' + (post ? post.b.slice(0, 240) : '没抓到 POST'));
    const workers = await p.evaluate(() =>
      fetch('/api/ai/workers').then(r => r.json()).then(d => (d && d.data) || []));
    const fresh = (Array.isArray(workers) ? workers : []).filter(w => w.name === NEWW)[0];
    const freshGraph = fresh ? await graphOf(fresh.id) : { type: '(查无此员工)', nodes: -1 };
    check('据此新建的员工，画布真的铺成了 simple 而不是标准循环',
      !!fresh && freshGraph.type === 'simple' && freshGraph.nodes !== baseGraph.nodes,
      JSON.stringify(freshGraph) + ' vs 基准 ' + JSON.stringify(baseGraph));

    await p.click('#createCancel').catch(() => {});

    // 第 7/8 步故意打出 500 与 409：Chrome 会为每个非 2xx 资源记一条 console error，
    // 那是浏览器固有噪声（真实用户撞到同一条），不是应用异常。其余照旧判红。
    const appErrors = a.h.errors.filter(t => !/(409|500) \(/.test(t));
    check('【硬指标】console.error = 0（放行故意打出的 409/500 资源日志）',
      appErrors.length === 0, appErrors.slice(0, 3).join(' | '));
    check('【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
    await p.screenshot({ path: path.join(__dirname, '.run', 'verify_role_preset_maint.png'), fullPage: false });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    await H.finish(results, browser, rc);
  }
})();
