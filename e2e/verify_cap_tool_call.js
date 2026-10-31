// 验证【能力自检 · 第四页签「工具调用」】那一族的运行时形状。
//
// 用户口径逐字（AskUserQuestion 选定项）：「在 #capabilityTestModal 里加一个「工具调用」页签：
// 选模型配置 + 勾几枚工具 → 真发一轮 → 显示 finish_reason、模型给的 tool_calls、本仓执行结果，
// 以及「声明了 tool_calls 却没给可执行调用」那条提醒有没有触发」。
//
// 本套件量的是静态围栏（static_tool_call_tab_fence_test.go）量不到的那一半：
//   1) 真实入口：员工弹窗 →「能力」栏 →「工具测试…」→ 第四页签
//   1b) 左栏版式（2026-10-31）：四个页签照知识库管理面板 .kbmp-tab 那一套（活动页签填左栏底色 +
//      上圆角 + 无下划线、按内容定宽不裁字）；左栏与右栏之间那根 6px 拖动条真能改栏宽
//      （只写 --ct-rail-w）、往左拖过头停在下限而不是跟到 0
//   2) 三个窗体的互斥：进「工具调用」时 #ctCallPanel 显形、#ctEmpty/#ctDetail 收着；切回「工具」反过来
//   3) 左列是勾选：点两行 → ct-li-picked 两枚 + 页脚「已勾选 2 枚工具」；再点一行 → 1；切页签回来仍在
//   4) 出站声明的**线上**读数（假模型的 /__log）：parallel_tool_calls === false、tool_choice === "auto"、
//      tools 的名字与顺序就是勾的那两枚 —— 这是页面自己说的话之外的第二份证据
//   5) 两个调用：finish_reason=tool_calls、两枚 tool_calls、两枚执行结果，且执行顺序与模型给的顺序一致
//   6) ANNOUNCE 剧本（自报调工具却一枚不给）：结论与提醒行都显示「会触发」，执行 0 枚
//   7) CORRUPT 剧本（参数残缺）：丢弃 1 枚、执行 0 枚、提醒**不触发**（dropped==0 那道闸）
//   8) 这一页没引发任何失败请求；console.error = 0、pageerror = 0
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_cap_tool_call.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址 · MOWEN_E2E_FAKE_BASE 假模型基址 · MOWEN_E2E_MODEL_NAME 值表里那条配置名
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8490').replace(/\/+$/, '');
const FAKE = (process.env.MOWEN_E2E_FAKE_BASE || 'http://127.0.0.1:8491').replace(/\/+$/, '');
const MODEL_NAME = process.env.MOWEN_E2E_MODEL_NAME || '';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

// PREFERRED 优先挑这两枚：空参数（{}）时都秒回、不碰网络也不碰盘外的东西。
// 模型照 tools 顺序依次回调用，所以这里取到的顺序就是期望的执行顺序。
const PREFERRED = ['list_dir', 'recall_context', 'desktop_screen_size', 'read_file'];

async function json(url) {
  const r = await fetch(url);
  const t = await r.text();
  try { return { status: r.status, j: JSON.parse(t) }; } catch (e) { return { status: r.status, j: null, raw: t }; }
}

// pickTargets 从 /api/tools 的真实清单里挑两枚：优先 PREFERRED，不足则退到前两枚只读工具。
async function pickTargets() {
  const r = await json(BASE + '/api/tools');
  const all = (r.j && r.j.data && r.j.data.tools) || [];
  const names = all.map(t => t.name);
  let picked = PREFERRED.filter(n => names.indexOf(n) >= 0);
  if (picked.length < 2) {
    all.forEach(t => {
      if (picked.length >= 2) return;
      if (t.readOnly && picked.indexOf(t.name) < 0) picked.push(t.name);
    });
  }
  return picked.slice(0, 2);
}

// panelState 一屏读全三个窗体 + 页脚计数 + 勾选行数。
function panelState(page) {
  return page.evaluate(() => {
    const q = s => document.querySelector(s);
    const panel = q('#ctCallPanel'), empty = q('#ctEmpty'), detail = q('#ctDetail');
    return {
      panelHidden: !panel || panel.hidden,
      emptyHidden: !empty || empty.hidden,
      detailHidden: !detail || detail.hidden,
      picks: (q('#ctCallPicks') || {}).textContent || '',
      pickedRows: document.querySelectorAll('#ctList .ct-list-item.ct-li-picked').length,
      checkRows: document.querySelectorAll('#ctList .ct-list-item .ct-li-check').length,
      listPickMode: !!(q('#ctList') && q('#ctList').classList.contains('ct-list-pick'))
    };
  });
}

// clickRow 点左列里名为 name 的那一行（真派发 click，走产品那条「点一行」的分支）。
function clickRow(page, name) {
  return page.evaluate(n => {
    const it = Array.from(document.querySelectorAll('#ctList .ct-list-item'))
      .find(li => li.getAttribute('data-name') === n);
    if (!it) return false;
    it.click();
    return true;
  }, name);
}

// runRound 填提示词 → 点「发起一轮」→ 等这一轮落定 → 返回结果区正文。
//
// 等待闸只问「正文变了 + 状态离开推理中」，不拿期望文本当等待条件：那会把「页面答错」
// 拖成 60s 超时（套件 exit 2），判决就变成了「环境坏」而不是「答错」，变异扫描也分不清两者。
// 超时同样收成一条判红，不往上抛——一格的页面不落定不该让后面几格连结果都拿不到。
async function runRound(page, prompt, expectText) {
  await page.evaluate(() => {
    const b = document.getElementById('ctCallBody');
    if (b) b.textContent = '__PENDING__';
  });
  await page.fill('#ctCallPrompt', prompt);
  await page.click('#ctCallRun');
  let settled = true;
  try {
    await page.waitForFunction(() => {
      const b = document.getElementById('ctCallBody');
      const s = document.getElementById('ctCallStatus');
      return !!b && !!s && !document.getElementById('ctCallResult').hidden &&
        s.textContent.indexOf('推理中') < 0 && (b.textContent || '') !== '__PENDING__';
    }, null, { timeout: 60000 });
  } catch (e) {
    settled = false;
  }
  const out = await page.evaluate(() => ({
    body: document.getElementById('ctCallBody').textContent || '',
    meta: document.getElementById('ctCallMeta').textContent || '',
    status: document.getElementById('ctCallStatus').textContent || '',
    hidden: document.getElementById('ctCallResult').hidden
  }));
  H.check(results, '这一轮在 60s 内落定到结果区',
    settled && out.hidden === false && out.body.indexOf('__PENDING__') < 0,
    'settled=' + settled + ' hidden=' + out.hidden + ' status=' + out.status);
  if (expectText) {
    H.check(results, '结果区出现「' + expectText + '」', out.body.indexOf(expectText) >= 0, out.body.slice(0, 240));
  }
  return out;
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }

  const targets = await pickTargets();
  if (targets.length < 2) { console.error('拿不到两枚可勾选的工具: ' + JSON.stringify(targets)); process.exitCode = 2; return; }

  const browser = await H.launch();
  try {
    const badReq = [];
    const { page, h } = await H.openApp(browser, BASE, WID, {
      init: p => { p.on('response', r => { if (r.status() >= 400) badReq.push(r.url()); }); }
    });

    // ── 1. 真实入口
    await page.click('#btnEditEmployee');
    await page.waitForSelector('#modalWorker:not([hidden])', { timeout: 8000 });
    await page.click('#modalWorker .wm-cat-item[data-cat="capabilities"]');
    await page.waitForSelector('#btnWorkerToolTest', { state: 'visible', timeout: 8000 });
    await page.click('#btnWorkerToolTest');
    await page.waitForSelector('#capabilityTestModal.active', { timeout: 8000 });
    H.check(results, '从员工弹窗的「能力」栏进得了能力自检', true, '');

    // ── 1b. 页签形状与左栏拖动条（2026-10-31 用户裁定：页签统一成知识库管理面板 .kbmp-tab
    //    那一套；左栏与右侧测试窗之间加一根可拖动的 6px 分隔条）。
    //    静态那一半钉在 style.css/23 的规则里，这里量的是「真的连成一块」与「拖得动、拖到头停住」。
    await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 5, null, { timeout: 15000 }).catch(() => {});
    // 全屏窗进场有一段 0.2s 的 scale(.98) 淡入：动画没走完就量，300px 的栏会量成 294px，
    // 拖动的像素增量也会按 0.98 折算 —— 先等它落定。
    await page.waitForTimeout(400);
    const capSkin = await page.evaluate(() => {
      const q = (s) => document.querySelector(s);
      const layout = q('#capabilityTestModal .ct-layout');
      const side = q('#capabilityTestModal .ct-sidebar');
      const bar = document.getElementById('ctRailResizer');
      const panel = q('#capabilityTestModal .ct-panel');
      const active = q('#capabilityTestModal .ct-tab.active');
      const cs = getComputedStyle(active);
      const strip = q('#capabilityTestModal .ct-tabs');
      const tabs = Array.prototype.slice.call(document.querySelectorAll('#capabilityTestModal .ct-tab'));
      return {
        layoutDisplay: layout ? getComputedStyle(layout).display : '',
        order: layout ? Array.prototype.slice.call(layout.children).map((e) => (e.id || '') + '.' + (e.className || '')) : [],
        barW: bar ? Math.round(bar.getBoundingClientRect().width) : -1,
        barCursor: bar ? getComputedStyle(bar).cursor : '',
        sideW: Math.round(side.getBoundingClientRect().width),
        sideBg: getComputedStyle(side).backgroundColor,
        gapSideToPanel: panel ? Math.round(panel.getBoundingClientRect().left - side.getBoundingClientRect().right) : -1,
        activeBg: cs.backgroundColor,
        radius: cs.borderTopLeftRadius,
        underline: cs.borderBottomWidth,
        stripOverflow: strip.scrollWidth - strip.clientWidth,
        clipped: tabs.reduce((n, b) => n + (b.scrollWidth - b.clientWidth), 0)
      };
    });
    H.check(results, '左栏三列：栏 / 6px 拖动条 / 右栏，条就夹在两者之间',
      capSkin.layoutDisplay === 'grid' && capSkin.order.length === 3 &&
      String(capSkin.order[0]).indexOf('ct-sidebar') >= 0 &&
      String(capSkin.order[1]).indexOf('col-resizer') >= 0 &&
      String(capSkin.order[2]).indexOf('ct-panel') >= 0 &&
      capSkin.barW === 6 && capSkin.barCursor === 'col-resize' && capSkin.gapSideToPanel === 6,
      JSON.stringify(capSkin));
    H.check(results, '页签照 .kbmp-tab：活动页签填左栏底色 + 上圆角 6px + 无下划线，四枚都不裁字',
      capSkin.activeBg === capSkin.sideBg && capSkin.radius === '6px' && capSkin.underline === '0px' &&
      capSkin.stripOverflow <= 0 && capSkin.clipped <= 0,
      JSON.stringify(capSkin));
    const capBefore = capSkin.sideW;
    const barPt = await page.evaluate(() => {
      const pane = document.querySelector('#capabilityTestModal .ct-sidebar');
      const b = document.getElementById('ctRailResizer').getBoundingClientRect();
      return { x: b.left + b.width / 2, y: b.top + 200, sideLeft: pane.getBoundingClientRect().left };
    });
    await page.mouse.move(barPt.x, barPt.y);
    await page.mouse.down();
    await page.mouse.move(barPt.x + 90, barPt.y, { steps: 4 });
    await page.mouse.up();
    await page.waitForTimeout(200);
    // 契约照实现：栏宽 = round(指针 x - 左栏左缘)，指针起点在条心（比右缘多 3px），所以增量是 93 不是 90
    const capWant = Math.round(barPt.x + 90 - barPt.sideLeft);
    const capAfter = await page.evaluate(() => ({
      w: Math.round(document.querySelector('#capabilityTestModal .ct-sidebar').getBoundingClientRect().width),
      v: document.querySelector('#capabilityTestModal .ct-layout').style.getPropertyValue('--ct-rail-w')
    }));
    H.check(results, '拖动条真改栏宽：拖动后左栏宽 = 指针位置（宽度由 --ct-rail-w 一个变量说了算）',
      capAfter.w === capWant && capAfter.v === capAfter.w + 'px' && capAfter.w > capBefore,
      JSON.stringify({ capBefore, capWant, capAfter }));
    // 往左拖过头：不许跟着指针收到 0，要停在「四枚页签还排得下」的那一档
    const barPt2 = await page.evaluate(() => {
      const b = document.getElementById('ctRailResizer').getBoundingClientRect();
      return { x: b.left + b.width / 2, y: b.top + 200 };
    });
    await page.mouse.move(barPt2.x, barPt2.y);
    await page.mouse.down();
    await page.mouse.move(barPt2.x - 400, barPt2.y, { steps: 6 });
    await page.mouse.up();
    await page.waitForTimeout(200);
    const capClamped = await page.evaluate(() => {
      const strip = document.querySelector('#capabilityTestModal .ct-tabs');
      const tabs = Array.prototype.slice.call(document.querySelectorAll('#capabilityTestModal .ct-tab'));
      return {
        w: Math.round(document.querySelector('#capabilityTestModal .ct-sidebar').getBoundingClientRect().width),
        stripOverflow: strip.scrollWidth - strip.clientWidth,
        clipped: tabs.reduce((n, b) => n + (b.scrollWidth - b.clientWidth), 0)
      };
    });
    H.check(results, '往左拖到头：停在左栏下限（不跟到 0）且四枚页签仍不裁字',
      capClamped.w > 250 && capClamped.w < 340 &&
      capClamped.stripOverflow <= 0 && capClamped.clipped <= 0,
      JSON.stringify(capClamped));

    // ── 2. 第四页签的窗体互斥
    await page.click('.ct-tab[data-cattab="call"]');
    await page.waitForSelector('#ctCallPanel:not([hidden])', { timeout: 8000 });
    await page.click('#ctExpandAll');
    await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 10, null, { timeout: 15000 });
    let st = await panelState(page);
    H.check(results, '进「工具调用」后固定窗体显形、空态/详情收着',
      st.panelHidden === false && st.emptyHidden === true && st.detailHidden === true, JSON.stringify(st));
    H.check(results, '左列切进勾选形态（每行有勾选框）',
      st.listPickMode === true && st.checkRows > 10, 'checkRows=' + st.checkRows);

    // ── 3. 勾选两枚 → 计数；再点一枚 → 1；再点回来 → 2
    const ok1 = await clickRow(page, targets[0]);
    const ok2 = await clickRow(page, targets[1]);
    st = await panelState(page);
    H.check(results, '点两行即勾选两枚（页脚计数同数）',
      ok1 && ok2 && st.pickedRows === 2 && st.picks.indexOf('已勾选 2 枚工具') >= 0,
      'ok=' + ok1 + '/' + ok2 + ' picks=' + st.picks + ' rows=' + st.pickedRows);
    await clickRow(page, targets[1]);
    st = await panelState(page);
    H.check(results, '再点同一行是取消勾选（2 → 1）', st.pickedRows === 1 && st.picks.indexOf('已勾选 1 枚工具') >= 0,
      'picks=' + st.picks + ' rows=' + st.pickedRows);
    await clickRow(page, targets[1]);
    st = await panelState(page);
    H.check(results, '再点回来恢复两枚', st.pickedRows === 2, 'rows=' + st.pickedRows);

    // ── 4. 选模型配置（值表里那条指向假模型的）
    await page.waitForFunction(() => document.querySelectorAll('#ctCallModel option').length > 1, null, { timeout: 10000 });
    const modelChosen = await page.evaluate(name => {
      const sel = document.getElementById('ctCallModel');
      const opt = Array.from(sel.options).find(o => (o.textContent || '').indexOf(name) >= 0);
      if (!opt) return '';
      sel.value = opt.value;
      return opt.textContent;
    }, MODEL_NAME);
    H.check(results, '模型下拉能选到值表里那条配置', !!modelChosen, 'selected=' + modelChosen);

    // ── 5. 第一轮：两条调用
    let r = await runRound(page, '请调用工具看看当前目录，然后告诉我结果。', '【本仓执行结果】2 枚');
    H.check(results, '结果区出现 finish_reason=tool_calls', r.body.indexOf('finish_reason：tool_calls') >= 0, r.body.slice(0, 200));
    H.check(results, '结果区列出两枚模型给的 tool_calls', r.body.indexOf('【模型给的 tool_calls】2 枚') >= 0, '');
    H.check(results, '结果区列出两枚本仓执行结果', r.body.indexOf('【本仓执行结果】2 枚') >= 0, '');
    H.check(results, '串行声明读数取自出站体（parallel_tool_calls=false）',
      r.body.indexOf('并行声明：已声明 parallel_tool_calls=false') >= 0, '');
    H.check(results, '有可执行调用时那条提醒显示不触发', r.body.indexOf('提醒：不触发') >= 0, '');
    H.check(results, '有调用时那句话不写「没声明 tool_calls」（措辞与现场一致）',
      r.body.indexOf('模型已经给出可执行调用') >= 0, r.body.slice(0, 240));

    // ── 6. 线上证据：假模型记下的出站请求。
    //    出站顺序以**线上那一份**为准：页面按自己的工具清单（/api/tools 的先后）组 tools 数组，
    //    不保证等于点击顺序——把点击顺序当出站顺序，清单顺序一变这条就假红（本机实测过）。
    //    假模型按收到的 tools 顺序造调用，所以「执行顺序」的期望值也从它取。
    const log = await json(FAKE + '/__log');
    const hits = (log.j && log.j.hits) || [];
    const last = hits[hits.length - 1] || {};
    const sentTools = Array.isArray(last.tools) ? last.tools : [];
    H.check(results, '线上：出站体真的带 parallel_tool_calls=false',
      last.parallel === false, JSON.stringify(last));
    H.check(results, '线上：tool_choice=auto 且 tools 就是勾的那两枚',
      last.toolChoice === 'auto' && sentTools.length === 2 &&
      sentTools.slice().sort().join(',') === targets.slice().sort().join(','),
      JSON.stringify(last));
    const i0 = r.body.indexOf('. ' + sentTools[0]);
    const i1 = r.body.indexOf('. ' + sentTools[1]);
    H.check(results, '执行顺序与模型给的顺序一致',
      sentTools.length === 2 && i0 >= 0 && i1 >= 0 && i0 < i1,
      'sent=' + sentTools.join(',') + ' idx0=' + i0 + ' idx1=' + i1);

    // ── 7. ANNOUNCE 剧本：自报 tool_calls 却一枚不给
    r = await runRound(page, 'ANNOUNCE 请调用工具。', '提醒：会触发');
    H.check(results, '自报调工具却一枚不给：结论与提醒都显示会触发',
      r.body.indexOf('提醒：会触发') >= 0 && r.body.indexOf('【模型给的 tool_calls】0 枚') >= 0, r.body.slice(0, 240));
    H.check(results, '自报调工具却一枚不给：执行 0 枚', r.body.indexOf('【本仓执行结果】0 枚') >= 0, '');

    // ── 8. CORRUPT 剧本：参数残缺
    r = await runRound(page, 'CORRUPT 请调用工具。', '参数残缺被丢弃：1 枚');
    H.check(results, '参数残缺：结果区报出丢弃 1 枚、执行 0 枚',
      r.body.indexOf('参数残缺被丢弃：1 枚') >= 0 && r.body.indexOf('【本仓执行结果】0 枚') >= 0, r.body.slice(0, 240));
    H.check(results, '参数残缺：那条提醒显示不触发（dropped==0 那道闸）',
      r.body.indexOf('提醒：不触发') >= 0, '');

    // ── 9. 切回「工具」页签：窗体互斥反过来，勾选跨页签保留
    await page.click('.ct-tab[data-cattab="tools"]');
    await page.waitForFunction(() => {
      const d = document.getElementById('ctDetail');
      const p = document.getElementById('ctCallPanel');
      return !!d && d.hidden && !!p && p.hidden;
    }, null, { timeout: 8000 });
    st = await panelState(page);
    H.check(results, '切回「工具」页签后固定窗体收起、空态显形',
      st.panelHidden === true && st.emptyHidden === false, JSON.stringify(st));
    await page.click('.ct-tab[data-cattab="call"]');
    await page.waitForSelector('#ctCallPanel:not([hidden])', { timeout: 8000 });
    st = await panelState(page);
    H.check(results, '切走再回：勾选集仍在（两枚）', st.pickedRows === 2 && st.picks.indexOf('已勾选 2 枚工具') >= 0,
      'picks=' + st.picks + ' rows=' + st.pickedRows);

    // ── 10. 控制台干净
    H.check(results, '这一页没引发任何失败请求', badReq.length === 0, badReq.slice(0, 3).join(' | '));
    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})().catch(e => {
  console.error('[verify] 异常：' + (e && e.stack || e));
  process.exitCode = 2;
});
