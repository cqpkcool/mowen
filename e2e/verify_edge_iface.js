// 断言：画布连线的「输入/输出接口兼容」判据在前端真的生效，而且**说的**和**拦的**是同一句话。
//
// 为什么要有这个检查（用户视角的原始问题）：
// 连线过去是「拖上就接」——把「工具」直接接在「开始」后面，画布看着齐整，跑起来那一枚节点
// 一条通道都读不到，静悄悄什么都不干还占一轮迭代。所以判据必须变成**拖的那一刻**看得见的东西：
// 目标端口描红、松手给一句点名缺哪条通道的理由、并且一根线都不许落库。
//
// 判据只有一份真身：src/internal/loop/dao/node_iface.go，经 GET .../agentloop/node-interfaces
// 下发「逐类接口声明 + 预计算矩阵」。本套件一律拿这份 doc 当期望值——**绝不在测试里重写一遍
// 中文理由或兼容结论**（那会变成第三份表：dao 改了它就成了恒红的那条）。同理，凡能用类名、
// 元素个数、布尔表达的检查都不抄文案：连「接口不兼容的连线」那个标题都不抄，只认被点名的边 id。
//
// 跑真鼠标拖拽，量的都是真 DOM：
//   1) 清单形状：矩阵行列覆盖全部已登记类型、每格 ok 是布尔、被拒的格必带理由放行的格不带；
//      且**必须有被拒的格子**——整表放行时本套件其余各条会一起假绿，这一条是它们的前提
//   2) 称呼一致：doc 里的 label 与画布卡片自己渲染出的徽标逐字相同（分类、拒绝理由、卡片三处
//      读同一个名字，否则用户对着卡片上的「执行工具」读到理由里的「工具」）
//   3) 「接口」分类：画布上每一类节点都点得开，分类里表格的行数、「必需」标记数、芯片数与
//      服务端声明的条数逐格对齐；空表必须显式说「没有」，不许留一块空白
//   4) 被拒的拖拽：对画布上**每一对**不兼容组合各真拖一次 ⇒ 悬停时目标端口 .rf-hot-err、
//      临时线 .rf-err，松手后 toast 的理由与矩阵那一格逐字相同，
//      一次 POST /edges 都没发出去，连线数不变
//   5) 调色板灰态：把连线拖到画布空白处（父节点上下文成立）⇒ 名单里不兼容的条目带 .rf-cpal-off
//      且 title 以矩阵那句话开头，兼容的不带；点灰条目被拒——不建节点、面板不关（换一枚再点）
//   6) 正向对照：拖一对**兼容**且尚未相连的节点 ⇒ 端口 .rf-hot-ok、POST 真发出、连线 +1
//      （少了这一格，第 4 项的「连线数不变」可能只是「连线彻底坏了」）；随后删掉恢复
//   7) 存量不兼容连线只列出、不删（「只拦新建连线」那条裁定的可见出口）：把工具节点的类型改成
//      「开始」，等价于判据生效前就连好的那根线 ⇒ 侧栏点名它（del-edge 的 data-eid 对得上）、
//      理由逐字等于矩阵那一格、连线一根不少；类型改回去后提示消失
//   8) 收尾不变量：节点数、连线数与连线集合回到出厂，主页面全程无 pageerror / console.error
//   9) 断供兜底（另开一张页面，导航前就拦掉 node-interfaces）：分类画 .al-iface-warn 而不是空表；
//      此时前端查不到判据（如实如此：端口不描红），不兼容的线改由后端 createEdge 用同一段 dao
//      拒掉，理由含矩阵那句、连线数不变，且画布没被拉不到的清单画崩
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

const API = () => BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop';

// 读一次画布（裸 fetch 必须自己拆 {ok,data} 信封——页面里的 api() 才替调用方拆）。
async function graph(page) {
  return page.evaluate(async u => {
    const j = await (await fetch(u)).json();
    const d = j.data || {};
    return {
      nodes: (d.nodes || []).map(n => ({ id: n.id, type: n.type, desc: n.taskDesc || '' })),
      edges: (d.edges || []).map(e => ({ id: e.id, from: e.fromNode, to: e.toNode }))
    };
  }, API());
}

// 读一次接口清单（全部期望值的唯一出处）。
async function fetchDoc(page) {
  return page.evaluate(async u => {
    const j = await (await fetch(u)).json();
    return j.data || {};
  }, API() + '/node-interfaces');
}

async function openCanvas(page) {
  await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
  await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });
  await page.waitForTimeout(500);
  // 重置视图：出厂画布在 1400×900 下整幅可见，端口命中测试才不会被右下角那 170×110 的小地图搅进来。
  await page.click('.rf-canvas-modal [data-cv="reset"]').catch(() => {});
  await page.waitForTimeout(250);
}

async function closeCanvas(page) {
  const x = await page.$('.rf-canvas-modal [data-al-close]');
  if (x) await x.click().catch(() => {});
  await page.waitForTimeout(300);
}

// 元素自己的屏幕坐标：默认取盒子中点，锚点用**分数**给（卡片要按 (48,8) 那种比例点，
// 而卡片尺寸归 CSS 管——抄像素进测试就变成第二套表，尺寸一改就给出一个假点位）。
// 当场用 elementFromPoint 证明「这一指点得到它」：被盖住的端口/卡片会让每条断言报成判据的假错，
// 而指针落在别人身上时「拖拽被拒」根本不是被测逻辑的功劳。连线那两层都是 pointer-events:none，
// 所以端口处量到的是端口本身，不是扎在上面的箭头。
async function probePoint(page, sel, anchor) {
  return page.evaluate(o => {
    const el = document.querySelector(o.sel);
    if (!el) return { err: '选择器落空：' + o.sel };
    const r = el.getBoundingClientRect();
    const fx = o.anchor ? o.anchor.x : 0.5, fy = o.anchor ? o.anchor.y : 0.5;
    const x = r.left + r.width * fx, y = r.top + r.height * fy;
    const top = document.elementFromPoint(x, y);
    return {
      x, y, hit: !!top && (top === el || el.contains(top)),
      w: Math.round(r.width), h: Math.round(r.height),
      blocker: top ? (top.getAttribute('class') || top.nodeName) : 'null'
    };
  }, { sel, anchor });
}

// 找一个「按下就会平移视野」的空白点（既不在卡片上也不在任何浮层上）。
function findBlankPoint() {
  const vp = document.querySelector('.rf-canvas-modal [data-cv="viewport"]').getBoundingClientRect();
  const cands = [];
  for (let gy = 40; gy < vp.height - 40; gy += 24) {
    for (let gx = 40; gx < vp.width - 40; gx += 24) {
      const c = document.elementFromPoint(vp.left + gx, vp.top + gy);
      if (c && (c.getAttribute('data-cv') === 'viewport' || c.classList.contains('rf-cv-world'))) {
        cands.push({ x: vp.left + gx, y: vp.top + gy });
      }
    }
  }
  return { vp: { left: vp.left, top: vp.top, width: vp.width, height: vp.height }, cands };
}

// 量到点却点不到 ⇒ 平移视野（背景左键拖，产品本来就有的动作）再量一次。
// 平移只挪视口，不动任何节点坐标，因此不参与任何断言的取值。
async function reachablePoint(page, sel, anchor) {
  let p = await probePoint(page, sel, anchor);
  if (p.err || p.hit) return p;
  const scan = await page.evaluate(findBlankPoint);
  if (!scan.cands.length) return { err: (p.err || '') + '端口 ' + sel + ' 被 ' + p.blocker + ' 盖住，且画布上找不到可按下平移的空白点' };
  const b = scan.cands[Math.floor(scan.cands.length / 2)];
  await page.mouse.move(b.x, b.y);
  await page.mouse.down();
  await page.mouse.move(b.x - 140, b.y - 100, { steps: 8 });
  await page.mouse.up();
  await page.waitForTimeout(240);
  p = await probePoint(page, sel, anchor);
  if (!p.hit) p.err = '端口 ' + sel + ' 平移一次后仍被 ' + p.blocker + ' 盖住';
  return p;
}

// 摘掉当前挂着的 toast：它 4.2 秒自己消失，留着旧条目会让「这次拖拽给了哪句理由」变成猜。
async function clearToasts(page) {
  await page.evaluate(() => { document.querySelectorAll('#toasts .toast').forEach(t => t.remove()); });
}

// 现在的 toast：{ kind, text }，kind 取 .toast 后面那枚类名（warn/err/ok）。
async function readToasts(page) {
  return page.evaluate(() => Array.prototype.slice.call(document.querySelectorAll('#toasts .toast')).map(el => ({
    kind: (el.className || '').replace('toast', '').trim(),
    text: (el.textContent || '').trim()
  })));
}

// 真鼠标从一个端口拖到另一个端口；中途停在目标上把「悬停态」读回来，再松手。
// 悬停态必须单独读：它证明前端在松手**之前**就查过表，而不只是落库时被后端挡了下来。
async function dragPorts(page, fromSel, toSel) {
  const a = await reachablePoint(page, fromSel);
  if (a.err) return { err: a.err };
  const b = await reachablePoint(page, toSel);
  if (b.err) return { err: b.err };
  await page.mouse.move(a.x, a.y);
  await page.mouse.down();
  for (let i = 1; i <= 10; i++) {
    await page.mouse.move(a.x + (b.x - a.x) * i / 10, a.y + (b.y - a.y) * i / 10);
    await page.waitForTimeout(20);
  }
  await page.mouse.move(b.x, b.y);
  await page.waitForTimeout(150);
  const hover = await page.evaluate(sel => {
    const pin = document.querySelector(sel);
    const tmp = document.querySelector('[data-cv="tmpedge"]');
    return { pinCls: pin ? pin.className : '', tmpCls: tmp ? (tmp.getAttribute('class') || '') : '' };
  }, toSel);
  await page.mouse.up();
  await page.waitForTimeout(340);
  return { hover, toasts: await readToasts(page) };
}

// 把某枚出端口拖到画布空白处松手 ⇒ 侧栏进入「接在这一节点之后」的名单（产品口径：
// 既没落到输入端口、也没被规则拒，就是「这一步之后要接什么」）。
async function dragToBlank(page, fromSel) {
  const a = await reachablePoint(page, fromSel);
  if (a.err) return { err: a.err };
  const scan = await page.evaluate(findBlankPoint);
  if (!scan.cands.length) return { err: '画布上找不到空白落点' };
  // 挑离按下点最远的那一处：位移越大，越不可能被当成「原地松手」（那条走的是别的分支）。
  let dst = scan.cands[0], bd = -1;
  scan.cands.forEach(p => { const d = Math.hypot(p.x - a.x, p.y - a.y); if (d > bd) { bd = d; dst = p; } });
  await page.mouse.move(a.x, a.y);
  await page.mouse.down();
  for (let i = 1; i <= 10; i++) {
    await page.mouse.move(a.x + (dst.x - a.x) * i / 10, a.y + (dst.y - a.y) * i / 10);
    await page.waitForTimeout(18);
  }
  await page.mouse.up();
  await page.waitForTimeout(320);
  return { ok: true, dst };
}

// 打开某节点的编辑弹窗：先选中卡片（点盒子上沿那一枚点：在画出的形状内、图标之外、两个端口之外，
// 缘由同 verify_node_modal_foot.js），再点侧栏「编辑」。
async function openNodeModal(page, nid) {
  const cardSel = '.rf-canvas-modal .rf-cnode[data-nid="' + nid + '"]';
  const p = await reachablePoint(page, cardSel, { x: 0.5, y: 0.1 });
  if (p.err) return { ok: false, why: p.err };
  await page.mouse.click(p.x, p.y);
  await page.waitForTimeout(280);
  const editSel = '.rf-cv-side [data-cv="edit-node"][data-nid="' + nid + '"]';
  if (!(await page.$(editSel))) {
    const modalOpen = await page.evaluate(() => !!document.querySelector('.rf-node-modal'));
    if (modalOpen) await closeNodeModal(page);
    return { ok: false, why: '选中后侧栏没出现「编辑」（卡片没点到，或被浮层盖住）' };
  }
  await page.click(editSel);
  await page.waitForSelector('.rf-node-modal .wm-cat-item', { timeout: 10000 });
  await page.waitForTimeout(200);
  return { ok: true };
}

async function closeNodeModal(page) {
  const x = await page.$('.rf-node-modal .modal-head [data-al-close]');
  if (x) await x.click().catch(() => {});
  await page.waitForTimeout(180);
}

// 「接口」分类里数出来的形状：段落数、各表行数、「必需」标记数、芯片数、空表说明数、告警条数。
// 全是**个数**，不比文案——文案的唯一主人是 dao。
function readIfacePane() {
  const root = document.querySelector('#alNodeIface');
  if (!root) return { missing: true };
  return {
    hasPane: !!root.querySelector('.al-iface'),
    secCount: root.querySelectorAll('.al-help-sec').length,
    tableRows: Array.prototype.slice.call(root.querySelectorAll('.al-iface-table'))
      .map(t => t.querySelectorAll('tbody tr').length),
    reqMarks: root.querySelectorAll('.al-iface-req').length,
    chips: root.querySelectorAll('.al-iface-chip').length,
    noneMarks: root.querySelectorAll('.al-iface-none').length,
    warns: root.querySelectorAll('.al-iface-warn').length
  };
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    const errs = [];
    page.on('pageerror', e => errs.push('pageerror: ' + e.message));
    page.on('console', m => { if (m.type() === 'error') errs.push('console.error: ' + m.text()); });
    // 请求侧的硬证据：只看 toast 文案分不出「前端拦下」与「后端 400 之后回滚」，
    // 而那正是这条判据要区分开的两件事（前端拦 = 用户不会先看见一根线冒出来再消失）。
    const edgePosts = [];
    page.on('request', r => { if (r.method() === 'POST' && r.url().indexOf('/agentloop/edges') >= 0) edgePosts.push(r.url()); });

    // ── 1. 清单形状
    const doc = await fetchDoc(page);
    const types = (doc.types || []).map(t => t.type);
    check('接口清单到货：types 与 matrix 都非空',
      types.length >= 4 && doc.matrix && Object.keys(doc.matrix).length >= 4,
      'types=' + types.length + ' matrixRows=' + Object.keys(doc.matrix || {}).length);

    const shapeBad = [];
    const reasonBad = [];
    const rejected = [];
    Object.keys(doc.matrix || {}).forEach(from => {
      const row = doc.matrix[from] || {};
      if (Object.keys(row).length !== types.length) {
        shapeBad.push(from + ' 行列数 ' + Object.keys(row).length + ' ≠ 类型数 ' + types.length);
      }
      types.forEach(to => {
        const v = row[to];
        if (!v || typeof v.ok !== 'boolean') { shapeBad.push(from + '→' + to + ' 不是 {ok:布尔}：' + JSON.stringify(v)); return; }
        if (v.ok) { if (v.reason) reasonBad.push(from + '→' + to + ' 放行却带了理由'); return; }
        if (!v.reason) reasonBad.push(from + '→' + to + ' 被拒却没有理由');
        rejected.push({ from, to, reason: v.reason || '' });
      });
    });
    check('矩阵每格都是 {ok:布尔}，行列覆盖全部已登记类型',
      shapeBad.length === 0, shapeBad.slice(0, 4).join(' | '));
    check('被拒的格子都带理由、放行的格子都不带',
      reasonBad.length === 0, reasonBad.slice(0, 4).join(' | '));
    // 夹具退化守卫：这一条红了，后面每一条的「绿」都不作数。
    check('矩阵里确实存在被拒的组合（判据不是整表放行）',
      rejected.length > 0, '被拒 ' + rejected.length + ' 格 / 共 ' + (types.length * types.length) + ' 格');

    // ── 2. 开画布：清单里的称呼必须就是卡片上画出来的那几个字
    await openCanvas(page);
    const g0 = await graph(page);
    check('出厂画布够大（≥4 节点、≥3 连线，否则拖拽用例是空跑）',
      g0.nodes.length >= 4 && g0.edges.length >= 3,
      'nodes=' + g0.nodes.length + ' edges=' + g0.edges.length);

    const domLabels = await page.evaluate(() => {
      const out = {};
      document.querySelectorAll('.rf-canvas-modal .rf-cnode').forEach(el => {
        const b = el.querySelector('.rf-badge');
        out[el.getAttribute('data-nid')] = b ? (b.textContent || '').trim() : '';
      });
      return out;
    });
    const labelOf = {};
    (doc.types || []).forEach(t => { labelOf[t.type] = t.label; });
    const specOf = {};
    (doc.types || []).forEach(t => { specOf[t.type] = t; });
    const nameDrift = [];
    g0.nodes.forEach(n => {
      if (!(n.type in labelOf)) { nameDrift.push(n.type + ' 没在清单里登记（卡片上却画得出来）'); return; }
      const dom = domLabels[n.id] || '';
      if (dom !== labelOf[n.type]) nameDrift.push(n.type + '：卡片画「' + dom + '」而清单说「' + labelOf[n.type] + '」');
    });
    check('清单 label 与画布卡片自己渲染的徽标逐字相同（分类/理由/卡片同一称呼）',
      nameDrift.length === 0, nameDrift.slice(0, 4).join(' | '));

    // ── 3. 「接口」分类：画布上每一类节点各开一次弹窗
    const byType = {};
    g0.nodes.forEach(n => { (byType[n.type] = byType[n.type] || []).push(n.id); });
    const ifaceBad = [];
    const scanned = [];
    for (const t of Object.keys(byType)) {
      const opened = await openNodeModal(page, byType[t][0]);
      if (!opened.ok) { ifaceBad.push(t + '：打不开编辑弹窗（' + opened.why + '）'); continue; }
      const cat = await page.evaluate(() => {
        const el = document.querySelector('.rf-node-modal .wm-cat-item[data-cat="iface"]');
        return el ? { exists: true, hidden: el.classList.contains('hidden') } : { exists: false };
      });
      if (!cat.exists) { ifaceBad.push(t + '：弹窗里没有「接口」分类'); await closeNodeModal(page); continue; }
      if (cat.hidden) { ifaceBad.push(t + '：「接口」分类被隐藏（每类节点都有输入/输出，不该有例外）'); await closeNodeModal(page); continue; }
      await page.click('.rf-node-modal .wm-cat-item[data-cat="iface"]');
      // 清单是异步到货的：到货后渲染器要自己补画一次，否则第一次打开弹窗会永久停在「未加载」。
      await page.waitForTimeout(500);
      const got = await page.evaluate(readIfacePane);
      await closeNodeModal(page);
      const spec = specOf[t] || { inputs: [], outputs: [], upstreamOk: [], downstreamOk: [] };
      const wantRows = [];
      if ((spec.inputs || []).length) wantRows.push(spec.inputs.length);
      if ((spec.outputs || []).length) wantRows.push(spec.outputs.length);
      // 「没有」的说明在渲染处有五个出口：输入表空、输出表空、可接上游空、可接下游空，
      // 再加输入表里「没有任何节点写入」那一格（透传者不算写入方，所以这条通道谁都没写）。
      // 五个出口全从 doc 现算——不在测试里数某类节点该有几个，dao 改了这里跟着改。
      const wantNone = ((spec.inputs || []).length ? 0 : 1)
        + ((spec.outputs || []).length ? 0 : 1)
        + ((spec.upstreamOk || []).length ? 0 : 1)
        + ((spec.downstreamOk || []).length ? 0 : 1)
        + (spec.inputs || []).filter(s => !(s.producers || []).length).length;
      const wantChips = (spec.upstreamOk || []).length + (spec.downstreamOk || []).length;
      const wantReq = (spec.inputs || []).filter(s => s.mode === '必需').length;
      scanned.push({ type: t, got, wantRows, wantNone, wantChips, wantReq });
      if (got.missing) { ifaceBad.push(t + '：分类里没有 #alNodeIface 容器'); continue; }
      if (got.warns) ifaceBad.push(t + '：清单已到货却画了告警条（「未加载」态串进了正常渲染）');
      if (!got.hasPane) ifaceBad.push(t + '：分类正文没有 .al-iface 外壳');
      if (got.secCount !== 4) ifaceBad.push(t + '：段落数 ' + got.secCount + ' ≠ 输入表/输出表/可接上游/可接下游 4 段');
      if (JSON.stringify(got.tableRows) !== JSON.stringify(wantRows)) {
        ifaceBad.push(t + '：表格行数 ' + JSON.stringify(got.tableRows) + ' ≠ 声明条数 ' + JSON.stringify(wantRows));
      }
      if (got.noneMarks !== wantNone) ifaceBad.push(t + '：空表说明数 ' + got.noneMarks + ' ≠ ' + wantNone);
      if (got.reqMarks !== wantReq) ifaceBad.push(t + '：「必需」标记数 ' + got.reqMarks + ' ≠ 声明里必需的条数 ' + wantReq);
      if (got.chips !== wantChips) ifaceBad.push(t + '：上下游芯片数 ' + got.chips + ' ≠ ' + wantChips);
    }
    check('画布上每一类节点都有「接口」分类，且分类里的条数与服务端声明逐格对齐',
      ifaceBad.length === 0, ifaceBad.slice(0, 4).join(' | '));
    check('分类扫描覆盖画布上的全部类型（不是只挑一枚好开的）',
      scanned.length === Object.keys(byType).length && scanned.length >= 3,
      '扫到=' + scanned.map(s => s.type).join(',') + ' / 画布=' + Object.keys(byType).join(','));

    // ── 4. 被拒的拖拽：画布上每一对不兼容组合各真拖一次
    const rejPairs = rejected.filter(c => byType[c.from] && byType[c.to])
      .filter(c => c.from !== c.to || byType[c.from].length >= 2)
      .map(c => ({
        from: c.from, to: c.to, reason: c.reason,
        fromId: byType[c.from][0],
        // 同类型两枚时目标取第二枚（出厂画布没有这种情况；留着是为了这条筛选不变成哑判断）
        toId: c.from === c.to ? byType[c.to][1] : byType[c.to][0]
      }));
    check('画布上找得到至少一对不兼容组合（判据在出厂类型之间真的拦得住东西）',
      rejPairs.length > 0, '矩阵被拒 ' + rejected.length + ' 格，两端都播种在画布上的 ' + rejPairs.length +
        ' 对 ⇒ ' + rejPairs.map(p => p.from + '→' + p.to).join(' '));

    const rejFail = [];
    for (const pr of rejPairs) {
      await clearToasts(page);
      const before = edgePosts.length;
      const r = await dragPorts(page,
        '.rf-canvas-modal .rf-cport.rf-out[data-nid="' + pr.fromId + '"]',
        '.rf-canvas-modal .rf-cport.rf-in[data-nid="' + pr.toId + '"]');
      if (r.err) { rejFail.push(pr.from + '→' + pr.to + '：' + r.err); continue; }
      if (!/rf-hot-err/.test(r.hover.pinCls)) {
        rejFail.push(pr.from + '→' + pr.to + '：悬停时目标端口没描成错误色（class=' + r.hover.pinCls + '）');
      }
      if (!/(^|\s)rf-err(\s|$)/.test(r.hover.tmpCls)) {
        rejFail.push(pr.from + '→' + pr.to + '：悬停时临时连线没变错误色（class=' + r.hover.tmpCls + '）');
      }
      const texts = (r.toasts || []).map(t => t.text);
      if (!texts.some(x => x === pr.reason)) {
        rejFail.push(pr.from + '→' + pr.to + '：松手后没有那句逐字相同的理由 · 实测=' + JSON.stringify(texts).slice(0, 220));
      }
      if (edgePosts.length !== before) {
        rejFail.push(pr.from + '→' + pr.to + '：被拒的拖拽仍然发出了 POST /edges（等于前端没拦，靠后端回滚）');
      }
    }
    check('每一对被拒组合：悬停端口与连线都描红 + 逐字相同的理由 + 一次 POST 都不发',
      rejPairs.length > 0 && rejFail.length === 0, rejFail.slice(0, 4).join(' | '));

    const gRej = await graph(page);
    check('被拒的拖拽没有落库任何连线（连线数与出厂一致）',
      gRej.edges.length === g0.edges.length, g0.edges.length + ' → ' + gRej.edges.length);

    // ── 5. 调色板灰态 + 点灰条目被拒（父节点上下文：把连线拖到空白处松手）
    // 父类型要「有的能接、有的不能接」，两栏都非空才分得出灰与不灰（全灰或全亮都判不出东西）。
    const dimPick = (() => {
      for (const f of Object.keys(byType)) {
        let off = 0, on = 0;
        types.forEach(t => {
          if (t === f) return;
          const v = (doc.matrix[f] || {})[t];
          if (!v) return;
          if (v.ok) on++; else off++;
        });
        if (off > 0 && on > 0) return { from: f, off, on };
      }
      return null;
    })();
    check('能选出一枚「有的能接、有的不能接」的父类型（否则灰态断言是空跑）',
      !!dimPick, dimPick ? '' : '画布上每枚类型对全部类型的结论都一致');

    const palFail = [];
    if (dimPick) {
      const r = await dragToBlank(page, '.rf-canvas-modal .rf-cport.rf-out[data-nid="' + byType[dimPick.from][0] + '"]');
      if (r.err) palFail.push(r.err);
      else {
        const pal = await page.evaluate(() => {
          const title = document.querySelector('.rf-cv-side [data-cv="pal-title"]');
          const pane = document.querySelector('.rf-cv-side [data-cv="side-pane"][data-stab="pal"]');
          return {
            ctx: !!title && title.classList.contains('rf-ctx'),
            palOn: !!pane && pane.classList.contains('rf-on'),
            items: Array.prototype.slice.call(document.querySelectorAll('.rf-cv-side .rf-cpal-item'))
              .map(el => ({
                type: el.getAttribute('data-nodetype'),
                off: el.classList.contains('rf-cpal-off'),
                title: el.getAttribute('title') || ''
              }))
          };
        });
        if (!pal.ctx) palFail.push('拖到空白处松手后侧栏没进入「接在某节点之后」上下文（.rf-ctx 缺席）');
        if (!pal.palOn) palFail.push('松手后侧栏没停在「节点」那一栏');
        // 逐枚点名：灰态必须**恰好**等于矩阵里被拒的那些格（多一枚少一枚都算串改）。
        const wantOff = {};
        pal.items.forEach(it => {
          const v = (doc.matrix[dimPick.from] || {})[it.type];
          if (v && !v.ok) wantOff[it.type] = v.reason;
        });
        const gotOff = pal.items.filter(it => it.off).map(it => it.type).sort();
        const wantKeys = Object.keys(wantOff).sort();
        if (JSON.stringify(gotOff) !== JSON.stringify(wantKeys)) {
          palFail.push('灰条目清单 ≠ 矩阵被拒清单 · 期望=' + wantKeys.join(',') + ' 实测=' + gotOff.join(','));
        }
        gotOff.forEach(t => {
          const it = pal.items.find(x => x.type === t);
          const reason = wantOff[t];
          if (!reason) palFail.push(t + ' 被压成灰态，但矩阵那一格是放行的');
          else if (it.title.indexOf(reason) !== 0) {
            palFail.push(t + ' 的 title 不是以矩阵那句话开头：' + it.title.slice(0, 60));
          }
        });
        // 点一枚灰条目 ⇒ 拒绝、不建节点、面板不关（用户要的就是「换一枚再点」）
        const dimmed = gotOff[0];
        if (dimmed) {
          const nodesBefore = (await graph(page)).nodes.length;
          await clearToasts(page);
          await page.click('.rf-cv-side .rf-cpal-item[data-nodetype="' + dimmed + '"]');
          await page.waitForTimeout(420);
          const t2 = (await readToasts(page)).map(x => x.text);
          if (!t2.some(x => x === wantOff[dimmed])) {
            palFail.push('点灰条目 ' + dimmed + ' 没给出矩阵那句理由 · 实测=' + JSON.stringify(t2).slice(0, 220));
          }
          const after = await graph(page);
          if (after.nodes.length !== nodesBefore) {
            palFail.push('点灰条目 ' + dimmed + ' 竟然建出了节点（' + nodesBefore + ' → ' + after.nodes.length + '）');
          }
          const stillCtx = await page.evaluate(() => {
            const title = document.querySelector('.rf-cv-side [data-cv="pal-title"]');
            return !!title && title.classList.contains('rf-ctx');
          });
          if (!stillCtx) palFail.push('点灰条目被拒后面板关掉了（应当留着让人换一枚再点）');
        }
      }
    }
    check('空白处开出的名单里，灰态恰好等于矩阵被拒的那些格；点灰条目被拒、不建节点、面板不关',
      palFail.length === 0, palFail.slice(0, 4).join(' | '));
    // 面板上下文要清掉：灰态名单留着不影响判据，但会影响后面「侧栏停在信息栏」那几条的读数。
    await closeCanvas(page);
    await openCanvas(page);

    // ── 6. 正向对照：拖一对兼容且尚未相连的节点 ⇒ 真建出来，再删掉恢复
    const hasEdge = (g, a, b) => g.edges.some(e => e.from === a && e.to === b);
    let pos = null;
    for (const f of Object.keys(byType)) {
      for (const t of types) {
        if (t === f || !byType[t]) continue; // 只看真播种在画布上的类型
        const v = (doc.matrix[f] || {})[t];
        if (!v || !v.ok) continue;
        if (hasEdge(g0, byType[f][0], byType[t][0])) continue;
        pos = { from: f, to: t, fromId: byType[f][0], toId: byType[t][0] };
        break;
      }
      if (pos) break;
    }
    check('找得到一对「兼容且尚未相连」的组合（正向对照不是空跑）', !!pos,
      pos ? pos.from + '→' + pos.to : '画布上的类型两两之间要么已连、要么全被拒');

    let posOk = false, posWhy = '';
    if (pos) {
      await clearToasts(page);
      const postsBefore = edgePosts.length;
      const r = await dragPorts(page,
        '.rf-canvas-modal .rf-cport.rf-out[data-nid="' + pos.fromId + '"]',
        '.rf-canvas-modal .rf-cport.rf-in[data-nid="' + pos.toId + '"]');
      if (r.err) posWhy = r.err;
      else {
        const hotOk = /rf-hot-ok/.test(r.hover.pinCls);
        const sent = edgePosts.length > postsBefore;
        const gNew = await graph(page);
        const created = gNew.edges.length === g0.edges.length + 1 && hasEdge(gNew, pos.fromId, pos.toId);
        const quiet = (r.toasts || []).every(t => t.kind.indexOf('err') < 0);
        posOk = hotOk && sent && created && quiet;
        posWhy = '端口描绿=' + hotOk + ' 发出POST=' + sent + ' 落库=' + created + ' 无报错toast=' + quiet +
          ' · toast=' + JSON.stringify((r.toasts || []).map(t => t.text)).slice(0, 200);
        // 恢复出厂连线：走产品自己的删除接口，与侧栏那枚删除钮同一条路。
        const eid = (gNew.edges.find(e => e.from === pos.fromId && e.to === pos.toId) || {}).id;
        if (eid) {
          await page.evaluate(o => fetch(o.api + '/edges/' + encodeURIComponent(o.eid), { method: 'DELETE' })
            .then(x => x.json()).then(j => j.ok), { api: API(), eid });
          await page.waitForTimeout(500);
        }
      }
    }
    check('兼容的组合拖得起来：端口描绿、POST 发出、连线真落库（第 4 项的红不是「连线全坏了」）',
      posOk, posWhy);

    // ── 7. 存量不兼容连线：只列出、不删（裁定「只拦新建连线」那一面的唯一可见出口）
    // 造一条「判据生效前就连好的线」：把工具节点的类型改成「开始」。建线那道闸当时不在，
    // 于是「分支→这一枚」按今天的判据就是不兼容的存量线；改回原类型即恢复出厂。
    const flipType = 'tools';
    if (!byType[flipType]) throw new Error('出厂画布里没有 tools 节点，第 7 项无从下手（types=' + Object.keys(byType).join(',') + '）');
    const flipId = byType[flipType][0];
    const g7 = await graph(page);
    const incoming = g7.edges.filter(e => e.to === flipId);
    if (!incoming.length) throw new Error('tools 节点没有入边，第 7 项造不出存量不兼容线');
    const staleEdgeId = incoming[0].id;
    const staleSrcType = (g7.nodes.find(n => n.id === incoming[0].from) || {}).type;

    await page.evaluate(o => fetch(o.api + '/nodes/' + encodeURIComponent(o.nid), {
      method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ type: o.type })
    }).then(x => x.json()).then(j => j.ok), { api: API(), nid: flipId, type: 'start' });
    await page.waitForTimeout(500);
    await closeCanvas(page);
    await openCanvas(page);
    await page.click('.rf-cv-side [data-cv="side-tab"][data-stab="info"]');
    await page.waitForTimeout(300);

    const wantReason = ((doc.matrix[staleSrcType] || {})['start'] || {}).reason || '';
    // 按「那根线的 id + 矩阵那句理由」定点数，而不是数整栏的行数：选中态那一段也吃
    // .rf-onedge-text（压线提示）与 del-edge（选中连线时的那枚删除钮），只认这一条线才不会被别的段落污染。
    const readDiag = o => {
      const side = document.querySelector('.rf-cv-side');
      if (!side) return { missing: true };
      const texts = Array.prototype.slice.call(side.querySelectorAll('.rf-onedge-text')).map(el => (el.textContent || '').trim());
      return {
        del: side.querySelectorAll('[data-cv="del-edge"][data-eid="' + o.eid + '"]').length,
        named: texts.filter(t => t === o.want).length,
        texts
      };
    };
    const diag = await page.evaluate(readDiag, { eid: String(staleEdgeId), want: wantReason });
    check('存量不兼容连线被侧栏点名：恰一条提示，删除钮带的正是那根线的 id',
      !diag.missing && diag.named === 1 && diag.del === 1,
      '点名次数=' + diag.named + ' 删除钮=' + diag.del + ' 期望 eid=' + staleEdgeId + ' · 侧栏文案=' + JSON.stringify(diag.texts).slice(0, 240));
    check('提示里那句理由与矩阵那一格逐字相同（分类说的与实际拦的是同一句话）',
      !!wantReason && diag.named === 1,
      '矩阵=' + wantReason + ' · 侧栏=' + JSON.stringify(diag.texts).slice(0, 240));
    const g7b = await graph(page);
    check('存量不兼容连线只列出、没有被自动删掉（连线数一根不少）',
      g7b.edges.length === g7.edges.length, g7.edges.length + ' → ' + g7b.edges.length);

    await page.evaluate(o => fetch(o.api + '/nodes/' + encodeURIComponent(o.nid), {
      method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ type: o.type })
    }).then(x => x.json()).then(j => j.ok), { api: API(), nid: flipId, type: flipType });
    await page.waitForTimeout(500);
    await closeCanvas(page);
    await openCanvas(page);
    await page.click('.rf-cv-side [data-cv="side-tab"][data-stab="info"]');
    await page.waitForTimeout(300);
    const diag2 = await page.evaluate(readDiag, { eid: String(staleEdgeId), want: wantReason });
    check('类型改回去后不兼容提示随之消失（诊断是现算的，不是拖出来的一张死表）',
      !diag2.missing && diag2.named === 0 && diag2.del === 0, JSON.stringify(diag2).slice(0, 240));

    // ── 8. 收尾不变量（必须在断供那一轮之前量：换页后 console 里必然留着被拦的那一发请求）
    const gEnd = await graph(page);
    const keySet = g => g.edges.map(e => e.from + '>' + e.to).sort().join(',');
    check('全程没有增删节点', gEnd.nodes.length === g0.nodes.length, g0.nodes.length + ' → ' + gEnd.nodes.length);
    check('连线集合回到出厂（被拒的没进来、正向对照那根已删掉）',
      keySet(gEnd) === keySet(g0), '出厂=[' + keySet(g0) + '] 现在=[' + keySet(gEnd) + ']');
    check('主页面全程无 pageerror / console.error', errs.length === 0, errs.slice(0, 5).join(' | '));

    // ── 9. 断供兜底：另开一张页面，导航前就拦掉 node-interfaces
    // 为什么换页面：清单缓存在模块闭包里（_alIfaceDoc），同一张页面重开弹窗读的是缓存，
    // 造不出「从来没到货」这个真实起点。
    let deg = null;
    try {
      deg = await H.openApp(browser, BASE, WID, {
        settleMs: 2500, selectMs: 1200,
        init: p => p.route('**/node-interfaces', r => r.abort())
      });
      const degErrs = [];
      deg.page.on('pageerror', e => degErrs.push('pageerror: ' + e.message));
      await openCanvas(deg.page);
      const gd = await graph(deg.page);
      const dt = (gd.nodes.find(n => n.type === 'model') || gd.nodes[0] || {}).id;
      const opened = await openNodeModal(deg.page, dt);
      const pane = opened.ok ? await deg.page.evaluate(readIfacePane) : { err: opened.why };
      if (opened.ok) await closeNodeModal(deg.page);
      check('清单断供时「接口」分类画的是告警条，不是空表也不是假绿',
        !pane.missing && !pane.err && pane.warns === 1 && pane.tableRows.length === 0 && pane.chips === 0,
        JSON.stringify(pane));

      // 断供时前端查不到判据（如实如此），但后端 createEdge 用同一段 dao 兜底 ⇒ 线仍进不去。
      const here = rejected.filter(c => {
        const a = gd.nodes.find(n => n.type === c.from);
        const b = gd.nodes.find(n => n.type === c.to);
        return !!a && !!b && (c.from !== c.to || gd.nodes.filter(n => n.type === c.from).length >= 2);
      })[0];
      if (!here) check('断供页面上也能找到一对不兼容组合', false, 'gd types=' + gd.nodes.map(n => n.type).join(','));
      else {
        const a = gd.nodes.find(n => n.type === here.from);
        const b = gd.nodes.find(n => n.type === here.to);
        await clearToasts(deg.page);
        const postsBefore = edgePosts.length;
        const r = await dragPorts(deg.page,
          '.rf-canvas-modal .rf-cport.rf-out[data-nid="' + a.id + '"]',
          '.rf-canvas-modal .rf-cport.rf-in[data-nid="' + b.id + '"]');
        const texts = (r.toasts || []).map(t => t.text);
        const gDeg = await graph(deg.page);
        check('断供时不兼容的线仍被拒：后端给的理由含矩阵那句、连线数不变',
          !r.err && texts.some(x => x.indexOf(here.reason) >= 0) && gDeg.edges.length === gd.edges.length,
          JSON.stringify(r.err || { toast: texts, 连线不变: gDeg.edges.length === gd.edges.length }).slice(0, 260));
        // 断供这一发是**故意**被 abort 的，浏览器一定会在 console 里留一条 ERR_FAILED；
        // 这里只要求页面自己不抛异常（判据缺失不该把画布画崩）。
        check('断供页面没有 JS 异常（清单拉不到不影响画布本身）',
          degErrs.length === 0, degErrs.slice(0, 3).join(' | '));
      }
    } finally {
      if (deg && deg.page) await deg.page.close().catch(() => {});
    }

    await H.finish(results, browser);
    process.exit(results.some(r => !r.pass) ? 1 : 0);
  } catch (e) {
    console.error('FATAL:', e.message);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  }
})();
