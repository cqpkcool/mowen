// 断言：节点编辑弹窗的「保存」按钮（住在标题条里，2026-10-22 用户裁定上移）在
// 两档视口、全部节点 × 全部分类下都完整可见、可点，且排在 qp-close 左边。
//
// 为什么值得单独一套（Go 侧已有一道静态围栏 TestStaticNodeCatsClosesItsOwnContainer）：
// 这条缺陷的成因是 alNodeCatsHTML 少关一个 </div>。HTML 不会报错，浏览器只是把
// 紧跟其后的内容认作 .modal-body 的子孙 —— 弹窗的行结构从此错位，保存按钮在内容高的
// 分类上（模型节点「配置」的压缩段——一个下拉 + 六个参数框 + 三段说明、e2e 的工具清单、
// 规则多的分支）被 overflow:hidden 整条裁掉。表现：**内容越高的分类越容易中招**
// 只有 3 个字段的配置则一切正常，所以「只看一个节点」的验证会假通过。
//
// 2026-10-21 弹窗从顶部横页签（.al-tabs/.al-tab）改成「全局默认配置」两栏样式
// （.modal-body.wm-two-col.wm-config：左 .wm-cats 分类 + .col-resizer + 右 .wm-form），
// 滚动容器从 .al-tab-panels 换成 .wm-form。
// 2026-10-22 「保存」从底部 .modal-foot 上移进 .modal-head（qp-close 左边），
// 底部操作条连同「关闭」btn ghost 整条去掉——盒子只剩 head/body 两行，
// 结构断言从「三行俱在」改成「两行俱在 + foot 不许残留 + 保存与 qp-close 同排且在其左」。
//
// 因此本套件刻意做**全量扫描**：画布上每种节点 × 每个可见分类 × 两档视口，逐格量几何。
// 退出码：0=全通过 · 1=断言失败
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 两档视口：1400×900 是常用档，1280×720 是「矮屏更容易撞出来」的那一档
// （.modal-box 高度是 min(86vh,860px)，720 档下只有 619px，留给内容的空间更少）。
const VIEWPORTS = [
  { width: 1400, height: 900 },
  { width: 1280, height: 720 }
];

// 左栏「配置分类」那一档宽的裁定值（2026-10-24 用户截图圈住这一栏说「宽度调小」，从全局那档 256
// 收到这里）。钉死一个数而不是「比 256 小就行」：换主题、改内距都会让「小一点」重新变大，
// 而这一栏的账只有一个出处（style.css/06 那条 --wm-rail-w），钉得住。
const RAIL_W = 160;
// 拖动条的下限（agentloop.js/04 的 alBindRailResizer 里那个 MIN）。这一格钉的是「新缺省不是地板」：
// 只把缺省调小、地板还留在原地的话，用户往左拖一格就顶死了，等于没裁。
const RAIL_MIN = 120;

// 一次量齐：弹窗结构 + 保存按钮与弹窗盒子/关闭钮的几何关系。
// 只读 DOM，不改状态，因此可以在任意分类上重复调用。
function measure() {
  const box = document.querySelector('.rf-node-modal .modal-box');
  if (!box) return { missing: 'modal-box' };
  // 2026-10-22 起 foot 应当不存在：量到它就说明旧底部条残留了。
  const foot = document.querySelector('.rf-node-modal .modal-foot');
  const cats = document.querySelector('.rf-node-modal .wm-cats');
  const save = document.querySelector('.rf-node-modal [data-al-save]');
  const closeBtn = document.querySelector('.rf-node-modal .modal-head .qp-close');
  const head = document.querySelector('.rf-node-modal .modal-head');
  const body = document.querySelector('.rf-node-modal .modal-body');
  const form = document.querySelector('.rf-node-modal .wm-form');
  const active = document.querySelector('.rf-node-modal .wm-pane.active');
  const rect = el => {
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { top: Math.round(r.top), bottom: Math.round(r.bottom), left: Math.round(r.left), right: Math.round(r.right), w: Math.round(r.width), h: Math.round(r.height) };
  };
  const rBox = rect(box);
  // 每行只取「模态行名」：头部/正文各自可能再带皮肤类（qp-head、wm-two-col wm-config，
  // 2026-10-21 两栏化之后 body 就带着两个），结构断言认行名、不认皮肤——
  // 否则哪天加个类就误红，而这条要守的是「两行俱在且后面的内容没被塞进 body」。
  const rowName = el => ['modal-head', 'modal-body', 'modal-foot'].find(c => el.classList.contains(c)) || el.className;
  return {
    // box.children 的顺序就是 HTML 里两行的顺序：这是本次断言的核心结构证据。
    boxChildren: Array.prototype.map.call(box.children, rowName).join(','),
    // 2026-10-22 起应为 0：底部操作条连「关闭」一起裁掉后不许有任何残留。
    footCount: document.querySelectorAll('.rf-node-modal .modal-foot').length + (foot && foot.parentElement !== box ? 1 : 0),
    // 保存必须住在头部：上移错了地方（比如掉回 body 尾部）在这条上现形。
    saveInHead: save ? !!save.closest('.modal-head') : false,
    // 头部的直接子元素顺序：标题 → spacer → 保存 → 关闭。保存被挤掉或换序在这里现形。
    headChildren: head ? Array.prototype.map.call(head.children, el => el.className).join(',') : '',
    // 两栏外壳的三个直接子元素：左分类栏 / 拖动条 / 右表单栏，一个都不能少、不能多。
    bodyChildren: body ? Array.prototype.map.call(body.children, c => c.className).join(',') : '',
    catsChildren: cats ? Array.prototype.map.call(cats.children, c => c.className).join(',') : '',
    // 左栏那一档宽（2026-10-24 用户截图裁定「宽度调小」）：rect 实量与 body 上那枚 --wm-rail-w
    // 必须同时等于裁定值。两读数一起量是因为栏宽只有变量一个出处——哪天有人把宽度另抄一份
    // （写死在 .wm-cats 上），rect 会先和变量分叉，这一条就红了。
    railW: cats ? Math.round(cats.getBoundingClientRect().width) : -1,
    railVar: body ? Math.round(parseFloat(getComputedStyle(body).getPropertyValue('--wm-rail-w')) || -1) : -1,
    box: rBox,
    head: rect(head),
    body: rect(body),
    // 头部这一行的高度：保存与关闭挤进去之后若折行（标题条变成两排），它就会明显变高。
    headH: head ? Math.round(head.getBoundingClientRect().height) : 0,
    // 正文行底与盒底的距离：foot 整条裁掉后 body 就是最后一行，这里留空档说明盒子还有一行没被吃掉。
    tailGap: rBox && body ? rBox.bottom - Math.round(body.getBoundingClientRect().bottom) : -1,
    save: rect(save),
    close: rect(closeBtn),
    form: rect(form),
    // 当前分类的内容高度 vs 滚动容器可视高度：内容确实被撑高过，才证明这一格不是空跑。
    formScroll: form ? { sh: form.scrollHeight, ch: form.clientHeight } : null,
    activeCat: active ? active.getAttribute('data-panel') : '',
    innerH: window.innerHeight,
    innerW: window.innerWidth
  };
}

async function visibleCats(page) {
  return page.evaluate(() => Array.prototype.slice.call(document.querySelectorAll('.rf-node-modal .wm-cat-item'))
    .filter(el => !el.classList.contains('hidden'))
    .map(el => el.getAttribute('data-cat')));
}

async function canvasNodes(page) {
  return page.evaluate(async u => {
    const d = (await (await fetch(u)).json()).data || {};
    return (d.nodes || []).map(n => ({ id: n.id, type: n.type }));
  }, BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop');
}

// 把某张卡片平移到「点得到」的位置：命中测试认这张卡片自己（或它的子孙）才算数。
// 为什么要这一步：右下角小地图是浮层（position:absolute + z-index:8），画布缩小到 1280×720 这一档时
// 出厂画布右下角那张卡整张压在它下面 —— 看得见、点不到，Playwright 只会干等到超时。
// 平移是产品本来就有的用户路径（背景左键拖 = startPan），这里只是代用户挪一下视野，不动任何节点坐标。
// 判据一律用浏览器自己的 elementFromPoint，不在测试里复制一份小地图矩形（那种抄写一改样式就失效）。
async function revealCard(page, nid, attempt) {
  const st = await page.evaluate(o => {
    const el = document.querySelector('.rf-cnode[data-nid="' + o.id + '"]');
    if (!el) return { err: '卡片不在 DOM 里' };
    const vp = document.querySelector('[data-cv="viewport"]').getBoundingClientRect();
    const r = el.getBoundingClientRect();
    const px = r.left + 48, py = r.top + 8;
    const top = document.elementFromPoint(px, py);
    if (top && (top === el || el.contains(top))) return { ok: true };
    let hx = 0, hy = 0;
    for (let gy = 20; !hx && gy < vp.height - 20; gy += 40) {
      for (let gx = 20; gx < vp.width - 20; gx += 40) {
        const c = document.elementFromPoint(vp.left + gx, vp.top + gy);
        if (c && (c.getAttribute('data-cv') === 'viewport' || c.classList.contains('rf-cv-world'))) { hx = vp.left + gx; hy = vp.top + gy; break; }
      }
    }
    if (!hx) return { err: '找不到可按下平移的空白画布点' };
    return { handle: { x: hx, y: hy },
             dest: { x: vp.left + 120 + o.attempt * 30, y: vp.top + 90 + o.attempt * 30 },
             now: { x: px, y: py },
             blocker: top ? (top.getAttribute('class') || top.nodeName) : 'null' };
  }, { id: nid, attempt });
  if (st.ok) return { ok: true };
  if (st.err) return { ok: false, why: st.err };
  await page.mouse.move(st.handle.x, st.handle.y);
  await page.mouse.down();
  await page.mouse.move(st.dest.x, st.dest.y, { steps: 8 });
  await page.mouse.up();
  await page.waitForTimeout(200);
  return { ok: false, why: '被 ' + st.blocker + ' 盖住，已平移一次' };
}

// 真点击打开某节点的编辑弹窗：先选中刻面，再点侧栏「编辑」（与用户路径一致）。
// 点击点刻意挑 (48,8)：
//   · 正中不行 —— 卡片收成 96×80 后 34×34 的图标正落在正中，而带压缩旋钮的那七类图标本身就是
//     「单击直达配置」的入口（见 03 分片「卡片本体双击 / 图标单击」口径）。按正中点 ⇒ 弹窗在选中
//     之前就开了，紧接着去点压在遮罩下的侧栏「编辑」必然超时，还会把没关掉的弹窗留给后面每种节点。
//   · 左上角也不行 —— 开始/结束两张卡是 40px 圆角，角上那一点在**画出来的形状之外**，
//     命中测试落到卡片背后，同样点不着。
//   · (48,8) 在画出的盒子内、图标之上、两个端口之外。
// 失败一律带原因回去：这个 catch 原先把「点击抛错」也报成「侧栏未出现编辑按钮」，
// 一句假原因连着五种节点，排查得从 145 秒的日志里倒着猜。
async function openNodeModal(page, nid) {
  const sel = '.rf-cv-side [data-cv="edit-node"][data-nid="' + nid + '"]';
  let last = '';
  for (let i = 0; i < 4; i++) {
    const rv = await revealCard(page, nid, i);
    if (rv.ok) break;
    last = rv.why;
    if (rv.why.indexOf('找不到') === 0) return { ok: false, why: rv.why };
  }
  try {
    await page.click('.rf-cnode[data-nid="' + nid + '"]', { position: { x: 48, y: 8 }, timeout: 6000 });
  } catch (e) {
    return { ok: false, why: '点卡片本身就没落到底（' + last + '）：' + String(e.message).split('\n')[0] };
  }
  await page.waitForTimeout(250);
  if (!(await page.$(sel))) {
    const st = await page.evaluate(o => {
      const el = document.querySelector('.rf-cnode[data-nid="' + o + '"]');
      return { cls: el ? el.className : 'gone', modal: !!document.querySelector('.rf-node-modal') };
    }, nid);
    if (st.modal) await closeNodeModal(page);
    return { ok: false, why: '侧栏未出现编辑按钮 · 卡片 class=' + st.cls + ' · 弹窗已开=' + (st.modal ? 'Y' : 'N') };
  }
  await page.click(sel);
  await page.waitForSelector('.rf-node-modal .wm-cat-item', { timeout: 10000 });
  await page.waitForTimeout(150);
  return { ok: true };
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

    // 每种节点类型只测一个代表刻面（同类型的分类结构相同），但**每类必测**。
    const all = await canvasNodes(page);
    const seen = {};
    const targets = [];
    for (const n of all) {
      if (!seen[n.type]) { seen[n.type] = 1; targets.push(n); }
    }
    console.log('  画布节点类型：' + Object.keys(seen).sort().join(','));
    check('画布上至少有一种节点可测（否则整轮扫描会假通过）', targets.length >= 3, 'types=' + Object.keys(seen).length);

    const cells = [];      // 每一格 = {vp,type,cat,m}
    const bad = { children: [], footLeft: [], notInHead: [], headChildren: [], bodyChildren: [], catsChildren: [], outside: [], tiny: [], noSpace: [], order: [], headTall: [], tailGap: [], railW: [] };

    for (const vp of VIEWPORTS) {
      await page.setViewportSize({ width: vp.width, height: vp.height });
      await page.waitForTimeout(250);
      const vpTag = vp.width + '×' + vp.height;
      for (const t of targets) {
        let opened = { ok: false, why: 'openNodeModal 抛出异常' };
        try { opened = await openNodeModal(page, t.id); } catch (e) { opened.why = '驱动异常：' + String(e.message).split('\n')[0]; }
        if (!opened.ok) { check(vpTag + ' ' + t.type + '：能打开编辑弹窗', false, opened.why); continue; }
        const cats = await visibleCats(page);
        check(vpTag + ' ' + t.type + '：有可见分类', cats.length > 0, '可见分类=' + cats.join('/'));
        for (const cat of cats) {
          await page.click('.rf-node-modal .wm-cat-item[data-cat="' + cat + '"]');
          await page.waitForTimeout(180);
          const m = await page.evaluate(measure);
          if (m.missing) { check(vpTag + ' ' + t.type + '/' + cat + '：弹窗结构可读', false, m.missing); continue; }
          cells.push({ vp: vpTag, type: t.type, cat, m });
          const label = vpTag + ' ' + t.type + '/' + cat;
          // 2026-10-22 起 foot 整条裁掉：盒子只剩两行，任何残留（含被塞进 body 的）都算红。
          if (m.boxChildren !== 'modal-head,modal-body') bad.children.push(label + '[' + m.boxChildren + ']');
          if (m.footCount !== 0) bad.footLeft.push(label + '[modal-foot×' + m.footCount + ']');
          if (!m.saveInHead) bad.notInHead.push(label);
          if (m.headChildren !== 'qp-title,spacer,btn primary,qp-close') bad.headChildren.push(label + '[' + m.headChildren + ']');
          if (m.bodyChildren !== 'wm-cats,col-resizer,wm-form') bad.bodyChildren.push(label + '[' + m.bodyChildren + ']');
          if (m.catsChildren !== 'wm-cats-title,wm-cat-list') bad.catsChildren.push(label + '[' + m.catsChildren + ']');
          // 左栏宽：每一格都量（弹窗是按节点类型重建的，某一种节点重建时把内联宽度丢了，
          // 只在第一格量的话永远看不出来）。
          if (m.railW !== RAIL_W || m.railVar !== RAIL_W) bad.railW.push(label + '[实量 ' + m.railW + ' / 变量 ' + m.railVar + ']');
          if (!m.save) { bad.outside.push(label + '[无保存按钮]'); continue; }
          // 保存按钮必须整只落在弹窗盒子内：上下左右四条边都不能越界（1px 容差）。
          if (m.save.top < m.box.top - 1 || m.save.bottom > m.box.bottom + 1 ||
              m.save.left < m.box.left - 1 || m.save.right > m.box.right + 1) {
            bad.outside.push(label + '[btn ' + m.save.top + '~' + m.save.bottom + ' vs box ' + m.box.top + '~' + m.box.bottom + ']');
          }
          if (m.save.h < 24 || m.save.w < 40) bad.tiny.push(label + '[btn ' + m.save.w + '×' + m.save.h + ']');
          // 视口内也要完整：盒子固定 86vh，按钮掉到视口外同样点不到。
          if (m.save.bottom > m.innerH) bad.noSpace.push(label + '[btn bottom ' + m.save.bottom + ' > 视口 ' + m.innerH + ']');
          // 与 qp-close 同排且在其左边（用户裁定的「保存放到 qp-close 左边」）。
          if (m.close && m.save) {
            const sameRow = m.save.top < m.close.bottom && m.close.top < m.save.bottom;
            if (!sameRow || m.save.right > m.close.left + 1) {
              bad.order.push(label + '[save ' + m.save.left + '~' + m.save.right + ' vs close ' + m.close.left + '~' + m.close.right + ']');
            }
          } else bad.order.push(label + '[保存或关闭钮量不到]');
          // 标题条单行：保存挤进去之后不许把标题条撑成两排。真机实测单行 = 48px
          // （内距 10+10 + 主按钮 28），折行会立刻变成 ~76px；阈值取 56，给主题字号留 8px 余量。
          if (m.headH <= 0 || m.headH > 56) bad.headTall.push(label + '[head ' + m.headH + 'px]');
          // 正文吃满盒底：foot 裁掉后 body 是最后一行，底边与盒底差 ≤2px（留空档＝盒子多出一行）。
          if (m.tailGap < 0 || m.tailGap > 2) bad.tailGap.push(label + '[body 底距盒底 ' + m.tailGap + 'px]');
        }
        await closeNodeModal(page);
      }
    }

    const fmt = a => a.length + ' 格：' + a.slice(0, 6).join(' | ') + (a.length > 6 ? ' …' : '');
    console.log('  扫描格数：' + cells.length);

    // ── 结构：.modal-box 的两个子元素恰为 head/body，foot 零残留（2026-10-22 裁定）
    check('弹窗盒子只有 head/body 两行（foot 整条裁掉）',
      bad.children.length === 0, fmt(bad.children));
    check('.modal-foot 在节点弹窗里零残留',
      bad.footLeft.length === 0, fmt(bad.footLeft));
    // ── 保存上移：必须住在标题条里，头部子元素顺序为 标题→spacer→保存→关闭
    check('「保存」按钮住在 .modal-head 里',
      bad.notInHead.length === 0, fmt(bad.notInHead));
    check('头部子元素顺序为 标题→spacer→保存→qp-close',
      bad.headChildren.length === 0, fmt(bad.headChildren));
    check('「保存」与 qp-close 同排且在其左边',
      bad.order.length === 0, fmt(bad.order));
    // ── 换形后的两条几何：标题条不许被保存撑成两排、正文行要吃满盒底
    check('标题条仍是单行（高度 ≤56px，保存没把它挤折行）',
      bad.headTall.length === 0, fmt(bad.headTall));
    check('正文行吃满盒底（foot 裁掉后不留空档，差 ≤2px）',
      bad.tailGap.length === 0, fmt(bad.tailGap));
    // ── 两栏外壳：.modal-body 的三个子元素恰为 分类栏/拖动条/表单栏。
    // 少关 </div> 时浏览器的实际解析是：body 的收尾标签被 .wm-cats 抢走 ⇒ 后面的行落进 body，
    // 这一条与上一条同时变红。
    check('.modal-body 只有 wm-cats/col-resizer/wm-form 三个子元素',
      bad.bodyChildren.length === 0, fmt(bad.bodyChildren));
    // ── alNodeCatsHTML 自己关干净：.wm-cats 只剩标题 + 分类列表两个子节点
    //（这一条守的是弹窗内部的栅格：CSS 里 .wm-form 靠 stretch 吃满剩余高度，
    // 多一个游离节点就会把右栏挤变形。它不是本次故障的检测器，是同一份结构的第二道锁。）
    check('.wm-cats 容器内含标题与分类列表两项且无游离节点',
      bad.catsChildren.length === 0, fmt(bad.catsChildren));
    // ── 左栏那一档宽（2026-10-24 裁定「宽度调小」）：每一格都必须是裁定值。
    check('左栏「配置分类」宽 = ' + RAIL_W + 'px（实量与 --wm-rail-w 同值，全局那档 256 不连坐）',
      bad.railW.length === 0, fmt(bad.railW));
    // ── 几何：保存按钮完整可见
    check('「保存」按钮完整落在弹窗盒子内',
      bad.outside.length === 0, fmt(bad.outside));
    check('「保存」按钮尺寸可用（≥40×24）',
      bad.tiny.length === 0, fmt(bad.tiny));
    check('「保存」按钮落在视口内',
      bad.noSpace.length === 0, fmt(bad.noSpace));

    // 扫描覆盖度：漏掉最贵的那一格就等于没测。
    const kinds = {};
    cells.forEach(c => { kinds[c.type + '/' + c.cat] = 1; });
    const mc = cells.filter(c => c.type === 'model' && c.cat === 'config');
    check('覆盖到模型节点的「配置」分类（压缩段并入后最贵的一格，本次故障的触发场景搬到了这里）',
      mc.length === VIEWPORTS.length, (mc.map(c => c.vp).join(',') || '一格都没扫到') + ' · 全部=' + Object.keys(kinds).join(','));
    // 压缩段被误删的话，这一格会「存在但很矮」——那等于没测：结构错位只在内容把弹窗撑到底时发生。
    // 所以再要求至少一档视口里它的内容确实高过滚动区（真把弹窗撑到底过）。
    const overflowed = mc.filter(c => c.m.formScroll && c.m.formScroll.sh > c.m.formScroll.ch);
    check('模型/config 这一格真的被撑高过（内容高于滚动区，否则这一轮是空跑）',
      overflowed.length >= 1,
      '各档 内容/可视：' + mc.map(c => c.vp + '=' + (c.m.formScroll ? c.m.formScroll.sh + '/' + c.m.formScroll.ch : '-')).join(' · '));
    check('两档视口都跑到了', cells.some(c => c.vp === '1400×900') && cells.some(c => c.vp === '1280×720'),
      Array.from(new Set(cells.map(c => c.vp))).join(','));

    // ── 拖动条那一路（2026-10-24 同批）：真往左拖到裁定值以下，量到的必须就是拖过去的那个数。
    // 这一格守的是「新缺省不许成为地板」：MIN 还留在旧缺省那一档时，用户拖到 160 就顶死，
    // 「宽度调小」只兑现了一半。放在扫描之后跑，拖完的内联宽度不会污染上面每一格的 160 判定。
    await page.setViewportSize({ width: VIEWPORTS[0].width, height: VIEWPORTS[0].height });
    await page.waitForTimeout(250);
    const dragOpen = await openNodeModal(page, targets[0].id);
    check('拖动这一格有节点能开弹窗（否则下面两格是空跑）', dragOpen.ok, dragOpen.why || '');
    if (dragOpen.ok) {
      const dragTo = RAIL_MIN + 10;
      const geo = await page.evaluate(o => {
        const bar = document.querySelector('.rf-node-modal .col-resizer[data-al-rail]');
        const body = document.querySelector('.rf-node-modal .modal-body');
        if (!bar || !body) return { err: '找不到拖动条或正文行' };
        const b = bar.getBoundingClientRect();
        return { x: b.left + b.width / 2, y: b.top + 40, left: Math.round(body.getBoundingClientRect().left) };
      }, null);
      check('拖动条在弹窗里可量（.col-resizer[data-al-rail]）', !geo.err, geo.err || '');
      if (!geo.err) {
        await page.mouse.move(geo.x, geo.y);
        await page.mouse.down();
        await page.mouse.move(geo.left + dragTo, geo.y, { steps: 8 });
        await page.mouse.up();
        await page.waitForTimeout(120);
        const after = await page.evaluate(measure);
        check('往左拖到 ' + dragTo + 'px（旧地板那一档以下）真的落到了 ' + dragTo,
          Math.abs(after.railW - dragTo) <= 2 && after.railVar === dragTo,
          '实量=' + after.railW + ' · --wm-rail-w=' + after.railVar);
      }
      await closeNodeModal(page);
    }

    // 逐元素兜底：把每一格量到的余量打出来，回归时能直接看出是哪一格变紧。
    cells.forEach(c => {
      const gap = c.m.close ? c.m.close.left - c.m.save.right : -1;
      console.log('    ' + (c.vp + ' ').padEnd(11) + (c.type + '/' + c.cat).padEnd(18) +
        ' 内容 ' + (c.m.formScroll ? c.m.formScroll.sh : '-') + '/' + (c.m.formScroll ? c.m.formScroll.ch : '-') +
        '  保存右缘→关闭左缘 ' + gap + '  标题条高 ' + c.m.headH + '  正文底距盒底 ' + c.m.tailGap);
    });

    await H.finish(results, browser);
    process.exit(results.some(r => !r.pass) ? 1 : 0);
  } catch (e) {
    console.error('FATAL:', e.message);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  }
})();
