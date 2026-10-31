// 断言：「维护弹窗」族（角色预设维护 / 模型配置值表 / 全局默认配置）的几件事——
//   ① 工具分组展开后每条都可看见、够得着；② 组头 ✓N 跟着勾选走；③ 工具条按钮的形状契约。
//   ④ 三张窗体都是「图标条右侧、topbar 以下」那一整块覆盖区（2026-10-09 由居中卡片换成 Qdrant
//      面板同一种形状，判据见 style.css/05 的 .modal.region）。
//   ⑤ 模型配置值表的新建/编辑是**叠在值表之上**的弹式窗体，值表本体不再带底部操作条；
//      而窗体里的正文必须与卡片外壳留出四边内距（T9e/T9f，2026-10-12 用户截图报出来的那条）。
//      角色预设那两张（#modalRpCreate / #modalRpEdit）是同一天按同一个裁定换的同一形，
//      由 T2d~T2h 在同一把尺下覆盖：列表层的搜索框定宽 + 按钮不折行 + 六列定长 + 两张窗体四边内距。
//
// 为什么值得单独一套（四条都是「静态对得上、运行时不成立」那一类）：
//   ① .cap-list 是 max-height 的纵向 flex 容器，而 .cap-group 同时写了 overflow:hidden +
//      min-height:0。min-height:0 取消了 flex 子项「不得缩到内容以下」的自动下限，于是内容超出
//      容器时浏览器把分组**按比例压扁**再裁掉（实测 1644px 的内容压成 63px 的盒子），
//      并且容器 scrollHeight==clientHeight ⇒ 连滚动条都不出，条目永远够不着。
//      DOM 里条目是全的（rendered==count），所以任何"数一下有几个 li"的断言都会假通过 ——
//      只有量矩形才看得见。
//   ② 组头 ✓N 是渲染那一刻的快照，复选框 change 只改内存 state；底部「已勾 N 个」另有一条
//      委托监听所以是活的。两套计数同时存在，用户看到的就是"徽章说 2、眼前 0"。
//   ③ 工具条按钮没写 flex-shrink:0，空间一紧先牺牲它，「+ 新建配置」折成两行。
//   ⑤ 模型配置值表的编辑表单：key 小字行已按裁定删除（.mf-cell 网格里逐格长短不一，整表被顶得
//      不规整）；2026-10-12 又把它从「值表正文里的内嵌卡片」换成叠在值表之上的弹式窗体，
//      于是值表本体连底部操作条（含那枚「关闭」）一起没了，「返回列表」也没了读者。
//      开合的唯一出口是 mtFormOpen()（只管 #modalModelForm 这一张），T9 断言的就是这两半。
//   ⑥ 那张表单从内嵌卡片换成弹式窗体时，卡片自己的 12px 内距被清掉了，注释说「内距归 .modal-box
//      那层外壳」—— 而 .modal-box 从来没写过 padding，全族基线是 .modal-body{padding:3px}。
//      委托给了一个没有这项声明的层，四边就只剩那 3px：CSS 里读不出错，只有量正文对卡片的矩形才看得见。
//   ⑦ 全局默认配置 →「图像与 OCR」页的「工具测试…」入口（T14a~d，2026-10-29）：贴在「OCR 引擎」
//      标签那一行的右缘，点它开的是 worker 弹窗那枚同一张 #capabilityTestModal；关掉回原页。
//      位置、够不够得着、开的是哪张窗，三件都只能在真浏览器里量。
//
// 退出码：0=全通过 · 1=断言失败
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;

// 模型配置值表声明的列宽占比（CSS: #modalModelTable .maint-table th:nth-child(n)）
const COL_PCT = [17, 11, 21, 30, 8, 13];
// 角色预设声明的列宽占比（CSS: #modalRolePresets .maint-table th:nth-child(n)）：
// 六列里只有「角色」会写长句，所以它拿最大的一档，其余压到够放即可。
const RP_COL_PCT = [16, 36, 12, 14, 8, 14];
const COL_TOL = 4;          // 允许 ±4 个百分点
const ITEM_MIN_H = 40;      // 一条工具行的最小可信高度（两行文字 + 上下 padding）

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

async function openModal(page, entryId, modalId) {
  await page.click('#tsMenuBtn');
  await page.waitForTimeout(250);
  await page.click('#' + entryId);
  await page.waitForFunction(id => {
    const m = document.getElementById(id);
    return m && !m.hidden && m.querySelector('.modal-box').getBoundingClientRect().width > 100;
  }, modalId, { timeout: 15000 });
  await page.waitForTimeout(1200);
}

/** 量「可用工具」分组面板：逐条目的几何 + 容器是否真的可滚。 */
async function measureGroups(page, containerId) {
  return page.evaluate(id => {
    const c = document.getElementById(id);
    if (!c) return { missing: id };
    const groups = Array.prototype.slice.call(c.querySelectorAll('.cap-group')).map(g => {
      const b = g.querySelector('.cap-group-body');
      const gr = g.getBoundingClientRect();
      const items = Array.prototype.slice.call(b.querySelectorAll('.cap-item'));
      return {
        g: g.getAttribute('data-g'),
        n: items.length,
        collapsed: b.classList.contains('cap-group-body-collapsed'),
        gH: Math.round(gr.height),
        bodyScrollH: b.scrollHeight,
        // 越界 = 条目底边超出所属分组的底边（被 overflow:hidden 裁掉的那一类）
        clippedByGroup: items.filter(it => it.getBoundingClientRect().bottom > gr.bottom + 1).length,
        tooShort: items.filter(it => it.getBoundingClientRect().height < 40).length,
        badges: g.querySelector('.cap-group-on').textContent,
        checked: Array.prototype.filter.call(b.querySelectorAll('input[type=checkbox]'), cb => cb.checked).length
      };
    });
    return {
      groups,
      totalItems: c.querySelectorAll('.cap-item').length,
      clientH: c.clientHeight, scrollH: c.scrollHeight,
      scrolls: c.scrollHeight > c.clientHeight + 1
    };
  }, containerId);
}

/** 量一张「标签页面板」：它的盒子必须恰好等于「图标条右侧、顶栏以下」那一整块。
 *  四边都对着**现量出来的参照物**（.tool-strip 的右缘、.layout 的四缘），不写 42 这个数 ——
 *  图标条的宽度只住在 .layout 的 grid-template-columns 里，套件再抄一遍就成了第二份货币：
 *  两处一起改才对齐，而那时候这一格照样绿。
 *
 *  2026-10-29 起这三张以标签页打开：面板自带标题条与 ✕ 整条退场，标题与出口都在 .work-tabs 上；
 *  2026-10-30 起标签本身搬进顶栏，工作区只剩一行 —— 所以面板上沿对的是 .layout 顶（＝顶栏下沿），
 *  不再是「标签条下沿」（那时它还是工作区第一行）。
 *  这里量的是「标签是不是这一页、面板里有没有第二份标题」，而不是 .modal-head 的几何。 */
async function measureRegion(page, id, key) {
  return page.evaluate(([mid, wantKey]) => {
    const m = document.getElementById(mid);
    const box = m.querySelector('.modal-box');
    const b = box.getBoundingClientRect();
    const L = document.querySelector('.layout').getBoundingClientRect();
    const S = document.querySelector('.tool-strip').getBoundingClientRect();
    const T = document.getElementById('workTabs').getBoundingClientRect();
    const act = document.querySelector('#workTabs .wt-tab.active');
    const x = act ? act.querySelector('.wt-x') : null;
    const xr = x ? x.getBoundingClientRect() : null;
    const xs = x ? x.querySelector('svg').getBoundingClientRect() : null;
    return {
      id: mid,
      // 逐边差值：都应为 0（±1 容差吸收亚像素）
      dLeft: +(b.left - S.right).toFixed(1),
      dTop: +(b.top - L.top).toFixed(1),
      dRight: +(L.right - b.right).toFixed(1),
      dBottom: +(L.bottom - b.bottom).toFixed(1),
      w: Math.round(b.width), h: Math.round(b.height),
      stripW: Math.round(S.width), layoutW: Math.round(L.width), tabsH: Math.round(T.height),
      position: getComputedStyle(m).position,
      radius: getComputedStyle(box).borderRadius,
      shadow: getComputedStyle(box).boxShadow,
      // 面板自带的标题条与 ✕ 一件都不许在（出口只在标签上）。嵌套的录入窗体是兄弟节点，不会计进来。
      headCount: m.querySelectorAll('.modal-head').length,
      closeCount: m.querySelectorAll('.qp-close').length,
      tabKey: act ? act.getAttribute('data-wt') : '',
      tabWanted: wantKey,
      tabLabel: act ? ((act.querySelector('.wt-label') || {}).textContent || '').trim() : '',
      tabX: xr ? [Math.round(xr.width), Math.round(xr.height)] : [0, 0],
      tabSvg: xs ? [Math.round(xs.width), Math.round(xs.height)] : [0, 0],
      // 关闭钮只在指针移到这枚标签上时才显形（2026-10-30 用户裁定）：平时 display:none，不占位。
      tabXShown: x ? getComputedStyle(x).display !== 'none' : false
    };
  }, [id, key]);
}

/** 点某一枚标签上的 ✕。那枚钮只在指针移到标签上时才显形（平时 display:none），
 *  真鼠标不先 hover 就等于点一个等不到的节点 —— Playwright 会一直等到超时。 */
async function closeWorkTab(page, key) {
  await page.hover('#workTabs [data-wt="' + key + '"]');
  await page.click('#workTabs [data-wt-close="' + key + '"]');
}

/** 把标签栏上所有可关的标签点掉（走产品的 ✕，不直接改 hidden —— 那会留下点了没反应的标签）。 */
async function closeAllWorkTabs(page) {
  const n = await page.evaluate(() => document.querySelectorAll('#workTabs [data-wt-close]').length);
  for (let i = 0; i < n; i++) {
    await page.evaluate(() => {
      const x = document.querySelector('#workTabs [data-wt-close]');
      if (x) x.click();
    });
    await page.waitForTimeout(120);
  }
}

/** 量一张居中窗体里「正文对卡片外壳」的四边留白。开窗由调用方自己触发（走产品自己的开法：
 *  点按钮 / 调它导出的 openXxx()），这里只等它显形再量。
 *  量的是 .modal-body 那批**子元素的矩形**，不是 computed padding：声明读得出 12px，
 *  内容被 flex 拉出卡片外照样看不见 —— 只有矩形是用户眼前那片东西。
 *  · 左右取所有子元素的最值：body 是纵向 flex，交叉轴被 stretch 拉满，这两条**结构上吃不到余量**，
 *    padding 一归零必然贴住 —— 它们才是这条判据的承重墙。
 *  · 上沿滚到顶量第一个子元素对标题条，下沿滚到底量最后一个子元素对底部操作条：
 *    内容超出时不滚就量不到 padding-bottom（只会量到一个负数），滚到位才量得着那层内距。 */
async function measureInsets(page, id) {
  await page.waitForFunction(mid => {
    const m = document.getElementById(mid);
    return m && !m.hidden && m.querySelector('.modal-box').getBoundingClientRect().width > 100;
  }, id, { timeout: 15000 });
  await page.waitForTimeout(300);
  const scrollTo = (mid, to) => page.evaluate(([m, t]) => {
    const b = document.getElementById(m).querySelector('.modal-body');
    b.scrollTop = t === 'end' ? b.scrollHeight : 0;
  }, [mid, to]);
  const shot = () => page.evaluate(mid => {
    const m = document.getElementById(mid);
    const box = m.querySelector('.modal-box').getBoundingClientRect();
    const head = m.querySelector('.modal-head').getBoundingClientRect();
    const foot = m.querySelector('.modal-foot');
    const body = m.querySelector('.modal-body');
    const kids = Array.prototype.slice.call(body.children);
    if (!kids.length) return { empty: mid };
    const rs = kids.map(k => k.getBoundingClientRect());
    return {
      left: +(Math.min.apply(null, rs.map(r => r.left)) - box.left).toFixed(1),
      right: +(box.right - Math.max.apply(null, rs.map(r => r.right))).toFixed(1),
      top: +(rs[0].top - head.bottom).toFixed(1),
      bottom: +((foot ? foot.getBoundingClientRect().top : box.bottom)
        - rs[rs.length - 1].bottom).toFixed(1),
      pad: getComputedStyle(body).padding,
      scrolls: body.scrollHeight > body.clientHeight + 1,
      n: kids.length
    };
  }, id);
  await scrollTo(id, 'start');
  const atTop = await shot();
  await scrollTo(id, 'end');
  const atEnd = await shot();
  return { left: atTop.left, right: atTop.right, top: atTop.top, bottom: atEnd.bottom,
    pad: atTop.pad, scrolls: atTop.scrolls, n: atTop.n };
}

(async () => {
  const WID = process.argv[2];
  let browser = null;
  try {
    browser = await H.launch();
    const a = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });
    const page = a.page;

    // ── T1 工具分组展开后：条目全部可见、容器真的可滚
    await openModal(page, 'tsMenuRolePresets', 'modalRolePresets');
    const firstRow = await page.evaluate(() => {
      const tr = Array.prototype.slice.call(document.querySelectorAll('#modalRolePresets tbody tr'))[0];
      return tr ? (tr.innerText || '').replace(/\s+/g, ' ').trim() : '';
    });
    check('T0 前提：预设列表非空（否则后面全是空跑）', !!firstRow, firstRow.slice(0, 60));
    await page.evaluate(() => {
      const tr = Array.prototype.slice.call(document.querySelectorAll('#modalRolePresets tbody tr')).filter(x => /内置/.test(x.innerText))[0];
      Array.prototype.slice.call(tr.querySelectorAll('button')).find(b => b.innerText.trim() === '编辑').click();
    });
    await page.waitForFunction(() => {
      const c = document.getElementById('rpToolsList');
      return c && c.querySelectorAll('.cap-group').length > 0;
    }, null, { timeout: 15000 });
    await page.evaluate(() => {
      const c = document.getElementById('rpToolsList');
      const btn = c.previousElementSibling.querySelector('.cap-tools-expand-all');
      btn.click();
    });
    await page.waitForTimeout(600);
    const m1 = await measureGroups(page, 'rpToolsList');
    check('T1a 前提：面板里条目数 > 50（少于 50 条时"压扁"根本露头不了）', m1.totalItems > 50, String(m1.totalItems));
    const bad = m1.groups.filter(g => g.collapsed || g.clippedByGroup > 0 || g.tooShort > 0);
    check('T1b 每个分组展开后：无一条被裁、无一条矮于 ' + ITEM_MIN_H + 'px',
      bad.length === 0, JSON.stringify(bad.slice(0, 3)));
    check('T1c 列表容器可滚（scrollHeight > clientHeight，证明不是"全部压扁"蒙过去的）',
      m1.scrolls, 'client=' + m1.clientH + ' scroll=' + m1.scrollH);
    const worst = m1.groups.map(g => ({ g: g.g, gH: g.gH, need: g.bodyScrollH }))
      .sort((x, y) => (y.need - y.gH) - (x.need - x.gH))[0];
    check('T1d 最高的那个分组：盒高 ≥ 内容高', worst.gH >= worst.need - 1, JSON.stringify(worst));

    // ── T2 组头 ✓N 随勾选双向变化，并与底部计数同步
    const t2 = await page.evaluate(() => {
      const c = document.getElementById('rpToolsList');
      const foot = () => (document.getElementById('modalRpEdit').innerText.match(/默认工具：已勾 (\d+) 个/) || [])[1];
      const g = Array.prototype.slice.call(c.querySelectorAll('.cap-group'))
        .filter(x => x.querySelectorAll('.cap-group-body input:checked').length >= 2)[0];
      if (!g) return { noTarget: true };
      const boxes = Array.prototype.slice.call(g.querySelectorAll('.cap-group-body input[type=checkbox]'));
      const on = boxes.filter(b => b.checked);
      const read = () => ({ badge: g.querySelector('.cap-group-on').textContent,
        real: boxes.filter(b => b.checked).length, foot: Number(foot()) });
      const before = read();
      on[0].click();
      const afterOff = read();
      on[1].click();
      const afterTwo = read();
      on[0].click(); on[1].click();
      const restored = read();
      return { g: g.getAttribute('data-g'), before, afterOff, afterTwo, restored };
    });
    check('T2a 前提：存在勾选数 ≥2 的分组', !t2.noTarget, JSON.stringify(t2).slice(0, 80));
    const seqOk = t2.before &&
      t2.afterOff.badge === '✓' + (t2.before.real - 1) && t2.afterOff.foot === t2.before.foot - 1 &&
      t2.afterTwo.badge === '✓' + (t2.before.real - 2) && t2.afterTwo.foot === t2.before.foot - 2 &&
      t2.restored.badge === t2.before.badge && t2.restored.foot === t2.before.foot;
    check('T2b 取消两项：组头 ✓N 与底部计数同步递减、勾回后复原', seqOk, JSON.stringify(t2));

    // ── T12 多级树：父类（大类）复选框统管整棵子树
    //   面板从「分组平铺」换成「大类 → 分组 → 工具」之后，父类那枚复选框是唯一的批量入口：
    //   勾上=子树全选、取消=子树全不选、只勾了一部分=半选（indeterminate）。三条都在真 DOM 里点。
    //   T1/T2 只覆盖到分组那一级，父级漏了不会有任何信号（组头 ✓N 照样跟着走）。
    const t12 = await page.evaluate(() => {
      const c = document.getElementById('rpToolsList');
      const foot = () => Number((document.getElementById('modalRpEdit').innerText.match(/默认工具：已勾 (\d+) 个/) || [])[1]);
      const p = Array.prototype.slice.call(c.querySelectorAll('.cap-parent'))
        .filter(x => x.querySelectorAll('.cap-group-body input[type=checkbox]').length >= 3)[0];
      if (!p) return { noTarget: true };
      const leaves = () => Array.prototype.slice.call(p.querySelectorAll('.cap-group-body input[type=checkbox]'));
      const cb = p.querySelector('.cap-parent-cb');
      const read = () => ({
        n: leaves().filter(b => b.checked).length,
        total: leaves().length,
        badge: p.querySelector('.cap-parent-on').textContent,
        groupsOn: Array.prototype.every.call(p.querySelectorAll('.cap-group-cb'), b => b.checked),
        self: cb.checked, indet: cb.indeterminate, foot: foot()
      });
      const before = read();
      cb.click();
      const allOn = read();
      cb.click();
      const allOff = read();
      leaves()[0].click();
      const oneOn = read();
      leaves()[0].click();
      const restored = read();
      return { key: p.getAttribute('data-p'), depth: p.querySelectorAll('.cap-parent').length,
        before, allOn, allOff, oneOn, restored };
    });
    check('T12a 前提：存在带 ≥3 枚工具的大类（父类那枚复选框才有子树可管）', !t12.noTarget, JSON.stringify(t12).slice(0, 80));
    check('T12b 勾上父类：子树全选、各分组框一起打勾、父类 ✓N 与底部计数同步 +（总数−原勾数）',
      !t12.noTarget && t12.allOn.n === t12.allOn.total && t12.allOn.groupsOn && t12.allOn.self
      && t12.allOn.badge === '✓' + t12.allOn.total && !t12.allOn.indet
      && t12.allOn.foot === t12.before.foot + (t12.before.total - t12.before.n),
      JSON.stringify({ key: t12.key, before: t12.before, allOn: t12.allOn }));
    check('T12c 取消父类：子树全不选、分组框一起打掉、读数回到原值',
      !t12.noTarget && t12.allOff.n === 0 && !t12.allOff.groupsOn && !t12.allOff.self
      && t12.allOff.badge === '✓0' && t12.allOff.foot === t12.before.foot - t12.before.n,
      JSON.stringify({ allOff: t12.allOff, before: t12.before }));
    check('T12d 只勾一枚叶子：父类转半选（indeterminate，不是"没勾"也不是"全勾"），勾回后复原',
      // 复原的基准是 T12c 之后的「全不选」而不是开场那份勾选 —— 上一格刚把整个大类清空过，
      // 拿 before 当基准会让这条断言在父级真的工作时反而判红（它把「清空」当成失败）。
      !t12.noTarget && t12.oneOn.indet && !t12.oneOn.self && t12.oneOn.badge === '✓1'
      && t12.oneOn.foot === t12.allOff.foot + 1
      && t12.restored.badge === t12.allOff.badge && t12.restored.foot === t12.allOff.foot
      && t12.restored.indet === t12.allOff.indet && !t12.restored.self,
      JSON.stringify({ oneOn: t12.oneOn, restored: t12.restored }));

    // ── T3/T4/T5 模型配置值表
    //    回列表这一步 2026-10-12 换了形：覆盖区底部那枚「返回列表」连同「关闭」一起删了
    //    （见 13b-role-preset-maint.js 开头那段），收掉叠在上面的编辑窗体就是回到列表。
    //    旧写法 find(b=>b.innerText==='返回列表') 拿到 undefined，整条链在 T3 之前抛异常，
    //    T3~T11 全都没跑过——所以这里改成点窗体自己的关闭钮，并钉住「它真的收掉了」。
    await page.evaluate(() => {
      document.querySelector('#modalRpEdit .modal-head [data-close]').click();
    });
    await page.waitForTimeout(300);
    const editClosed = await page.evaluate(() => ({
      edit: document.getElementById('modalRpEdit').hidden,
      list: !document.getElementById('modalRolePresets').hidden
    }));
    check('T2c 收掉编辑窗体即回到列表：编辑窗 hidden、覆盖区那张还在',
      editClosed.edit && editClosed.list, JSON.stringify(editClosed));
    // ── T2d~T2f 列表这一层的几何（2026-10-12 用户截图报的那一条「布局有问题」）：
    //      ① 搜索框不再吃满整行 —— 卡片时代那句 flex:1 1 auto 在覆盖区（宽可达 2300px）里
    //        会把一枚搜索框拉成整屏宽，右边的按钮被顶到窗口角上；
    //      ② 「+ AI 新建预设」单行不折行（工具条上的按钮必须占住自己的自然宽度）；
    //      ③ 六列按声明定长分配 —— 自适应布局下长句所在的「角色」列把其余五列顶散。
    //      三条都是静态读得出、运行时才成立：CSS 少一条声明，DOM 与类名一模一样。
    const rpList = await page.evaluate(() => {
      const m = document.getElementById('modalRolePresets');
      const search = document.getElementById('rpSearch');
      const nb = document.getElementById('rpNew');
      const cs = getComputedStyle(nb);
      const nr = nb.getBoundingClientRect();
      const tbl = m.querySelector('.maint-table');
      const tw = tbl.getBoundingClientRect().width;
      const ths = Array.prototype.slice.call(m.querySelectorAll('thead th')).map(th => th.getBoundingClientRect().width);
      return {
        searchW: Math.round(search.getBoundingClientRect().width),
        boxW: Math.round(m.querySelector('.modal-box').getBoundingClientRect().width),
        btn: { h: Math.round(nr.height), sw: nb.scrollWidth, cw: nb.clientWidth,
          ws: cs.whiteSpace, shrink: cs.flexShrink },
        pct: ths.map(w => +(w / tw * 100).toFixed(1)),
        rows: m.querySelectorAll('tbody tr').length
      };
    });
    check('T2d 搜索框是定宽不是撑满（≤380px 且远窄于覆盖区，右边不再空一整条）',
      rpList.searchW <= 380 && rpList.searchW < rpList.boxW / 2,
      'search=' + rpList.searchW + ' 覆盖区=' + rpList.boxW);
    check('T2e 「+ AI 新建预设」单行不折行（高度 < 34、内容未被横向挤爆、flex-shrink:0）',
      rpList.btn.h < 34 && rpList.btn.sw <= rpList.btn.cw + 1
      && rpList.btn.ws === 'nowrap' && rpList.btn.shrink === '0',
      JSON.stringify(rpList.btn));
    const rpPctOk = rpList.pct.every((p, i) => Math.abs(p - RP_COL_PCT[i]) <= COL_TOL);
    check('T2f 角色预设六列按声明定长分配（±' + COL_TOL + 'pp）：' + RP_COL_PCT.join('/'),
      rpPctOk && rpList.rows > 0, '实际 ' + rpList.pct.join('/'));

    // ── T2g/T2h 两张录入窗体的正文四边内距：与 T9e/T9f 同一个病、同一把尺（measureInsets 只有一份）。
    //      它们 2026-10-12 也从覆盖区里的内嵌块换成弹式窗体，卡片自己的内距同样归 .modal-body 这一层。
    await page.evaluate(() => { document.getElementById('rpNew').click(); });
    const rpCreateInsets = await measureInsets(page, 'modalRpCreate');
    check('T2g AI 新建窗体正文四边对卡片留白（左右 ≥8px，承重墙在左右两条）',
      rpCreateInsets.left >= 8 && rpCreateInsets.right >= 8
      && rpCreateInsets.top >= 8 && rpCreateInsets.bottom >= 8, JSON.stringify(rpCreateInsets));
    await page.click('#modalRpCreate .modal-head .x');
    await page.waitForTimeout(200);
    await page.evaluate(() => {
      document.querySelector('#rpRows tr [data-act="edit"]').click();
    });
    const rpEditInsets = await measureInsets(page, 'modalRpEdit');
    check('T2h 编辑窗体正文四边对卡片留白（左人设/右工具那两列都不贴卡片）',
      rpEditInsets.left >= 8 && rpEditInsets.right >= 8
      && rpEditInsets.top >= 8 && rpEditInsets.bottom >= 8, JSON.stringify(rpEditInsets));
    await page.click('#modalRpEdit .modal-head .x');
    await page.waitForTimeout(200);
    // 2026-10-29 起收掉这一页走标签上那枚 ✕：直接改 hidden 会把标签留在栏上（一枚点了没反应的死标签）。
    await closeWorkTab(page, 'rp');
    await openModal(page, 'tsMenuModelTable', 'modalModelTable');
    const mt = await page.evaluate(() => {
      const m = document.getElementById('modalModelTable');
      const nb = document.getElementById('mtNew');
      const cs = getComputedStyle(nb);
      const nr = nb.getBoundingClientRect();
      const tbl = m.querySelector('.maint-table');
      const tw = tbl.getBoundingClientRect().width;
      const ths = Array.prototype.slice.call(m.querySelectorAll('thead th')).map(th => th.getBoundingClientRect().width);
      return {
        btn: { w: Math.round(nr.width), h: Math.round(nr.height), sw: nb.scrollWidth, cw: nb.clientWidth,
          ws: cs.whiteSpace, shrink: cs.flexShrink },
        rows: m.querySelectorAll('tbody tr').length,
        tblW: Math.round(tw),
        pct: ths.map(w => +(w / tw * 100).toFixed(1))
      };
    });
    check('T3 「+ 新建配置」单行不折行（高度 < 34 且内容未被横向挤爆）',
      mt.btn.h < 34 && mt.btn.sw <= mt.btn.cw + 1 && mt.btn.ws === 'nowrap' && mt.btn.shrink === '0',
      JSON.stringify(mt.btn));
    const pctOk = mt.pct.every((p, i) => Math.abs(p - COL_PCT[i]) <= COL_TOL);
    check('T5 六列按声明定长分配（±' + COL_TOL + 'pp）：' + COL_PCT.join('/'),
      pctOk && mt.rows > 0, '实际 ' + mt.pct.join('/') + ' 行数 ' + mt.rows);

    // ── T9 模型配置值表：新建/编辑是**叠在值表之上的弹式窗体**，值表本体不再有底部操作条
    //    （2026-10-12 裁定）。这一格量的正是「弹式」那两个字的形状：卡片四边都不贴住覆盖区、
    //    带圆角投影，而保存/取消住在卡片自己的 foot 里 —— 内嵌卡片那年代的「返回列表」已经没了。
    const t9 = await page.evaluate(() => {
      const modal = document.getElementById('modalModelTable');
      const form = document.getElementById('modalModelForm');
      const before = {
        tableFoots: modal.querySelectorAll('.modal-foot').length,
        backNode: !!document.getElementById('mtBack'),
        formHidden: form.hidden
      };
      document.getElementById('mtNew').click();
      const box = form.querySelector('.modal-box');
      const t = modal.querySelector('.modal-box').getBoundingClientRect();
      const r = box.getBoundingClientRect();
      const cs = getComputedStyle(box);
      const gaps = [r.left - t.left, t.right - r.right, r.top - t.top, t.bottom - r.bottom].map(n => Math.round(n));
      const opened = {
        shown: !form.hidden && r.width > 200 && r.height > 200,
        // 四边都留白 ⇒ 它是浮在覆盖区上的一张卡片，不是第四张覆盖区
        floating: Math.min.apply(null, gaps) > 20,
        radius: parseFloat(cs.borderRadius),
        keyHints: document.getElementById('mtForm').querySelectorAll('.cfg-key').length,
        actsInCard: !!box.querySelector('#mtSave') && !!box.querySelector('#mtCancel'),
        saveVisible: box.querySelector('#mtSave').getBoundingClientRect().width > 0,
        tableStillOpen: !modal.hidden
      };
      box.querySelector('#mtCancel').click();
      return { before, opened, gaps, closed: {
        formHidden: form.hidden,
        tableStillOpen: !modal.hidden && modal.getBoundingClientRect().width > 0
      } };
    });
    check('T9a 值表本体无底部操作条、无「返回列表」节点，表单窗体开场是关的',
      t9.before.tableFoots === 0 && !t9.before.backNode && t9.before.formHidden, JSON.stringify(t9.before));
    check('T9b 点「+ 新建配置」出弹式窗体：卡片四边留白且有圆角、保存/取消在卡片内、无 key 小字行、值表没被关',
      t9.opened.shown && t9.opened.floating && t9.opened.radius > 0 && t9.opened.actsInCard
      && t9.opened.saveVisible && t9.opened.keyHints === 0 && t9.opened.tableStillOpen,
      JSON.stringify(t9.opened) + ' 四边留白 ' + JSON.stringify(t9.gaps));
    check('T9c 点取消：表单窗体收掉，值表那张仍开着',
      t9.closed.formHidden && t9.closed.tableStillOpen, JSON.stringify(t9.closed));

    // ── T9d 另一条入口（行内「编辑」）必须开同一张弹式窗体；卡片自己的那枚 × 只收这一层
    //      （值表本体已经没有了底部那枚「关闭」，所以 ✕ / Esc / 点遮罩是它全部的出口，得量一条真的）
    const t9d = await page.evaluate(() => {
      const modal = document.getElementById('modalModelTable');
      const form = document.getElementById('modalModelForm');
      // 自带前提：上一格刚点过「取消」，值表这一页仍在标签栏里开着（T9c 量过 tableStillOpen）。
      // 2026-10-29 起开合只走标签管理器，这里不再直接改 hidden —— 那样绕过去会留下死标签。
      const tr = modal.querySelector('tbody tr');
      Array.prototype.slice.call(tr.querySelectorAll('button'))
        .find(b => b.innerText.trim() === '编辑').click();
      const box = form.querySelector('.modal-box');
      const opened = {
        shown: !form.hidden && box.getBoundingClientRect().width > 200,
        title: document.getElementById('mtFormTitle').textContent,
        nameFilled: document.getElementById('mtFName').value !== '',
        tableStillOpen: !modal.hidden
      };
      box.querySelector('.modal-head .x').click();
      return { opened, closed: {
        formHidden: form.hidden,
        tableStillOpen: !modal.hidden && modal.getBoundingClientRect().width > 0
      } };
    });
    check('T9d 行内「编辑」开同一张弹式窗体（标题带行名、字段已回填），卡片那枚 × 只收窗体不连带值表',
      t9d.opened.shown && /^编辑配置 · /.test(t9d.opened.title) && t9d.opened.nameFilled
      && t9d.opened.tableStillOpen && t9d.closed.formHidden && t9d.closed.tableStillOpen,
      JSON.stringify(t9d));

    // ── T9e 卡片**正文**四边对卡片留白（2026-10-12 用户截图报「弹出窗体缺少 padding」）
    //    T9b 那句「四边留白」量的是卡片对值表覆盖区 —— 它证明这是浮层，证明不了内容有内距。
    //    判据的承重墙在左右两条（见 measureInsets 为什么只能这么量）。
    await page.evaluate(() => { document.getElementById('mtNew').click(); });
    const t9e = await measureInsets(page, 'modalModelForm');
    check('T9e 表单正文四边对卡片留白（左右 ≥8px，且左右不是靠纵向余量蒙过的）',
      t9e.left >= 8 && t9e.right >= 8 && t9e.top >= 8 && t9e.bottom >= 8, JSON.stringify(t9e));
    await page.click('#modalModelForm .modal-head .x');
    await page.waitForTimeout(200);

    // ── T9f 同一族里另一张表单小窗 #modalModel（全局默认模型）：正文同样直接住在 .modal-body 里，
    //    所以同一条 3px 基线在它身上是同一个病。它已经没有菜单入口（唯一入口是 MODEL_NOT_CONFIGURED
    //    那条 toast 路径里调 window.openModelModal()），所以这一格走产品自己导出的那个开法，
    //    开合与字段回填都是真代码，没有 mock。
    //    先摘掉值表那一页：这张小窗只有 .modal 基线的 50，压不过 122 那档，
    //    不摘则它的 × 会被覆盖区吃掉（真鼠标点不到，实测在重试 60 多次后超时）。走标签上的 ✕。
    await closeWorkTab(page, 'mt');
    await page.evaluate(() => { window.openModelModal(); });
    const t9f = await measureInsets(page, 'modalModel');
    check('T9f 模型设置小窗正文四边对卡片留白',
      t9f.left >= 8 && t9f.right >= 8 && t9f.top >= 8 && t9f.bottom >= 8, JSON.stringify(t9f));
    await page.click('#modalModel .modal-head .x');
    await page.waitForTimeout(200);

    // ── T13 确认框的层叠天花板（2026-10-28 用户截图报「删除功能不起作用」）
    //    病形态不在后端：值表里那枚「删除」按下去，confirmDialog 建出来了却画在值表这张覆盖区
    //    （#modalModelTable z 122）底下 —— 看不见也点不着，DELETE 从不发出；而且每点一次就在
    //    DOM 里攒一张幽灵遮罩（实测点 3 下多 3 张，Esc 关掉宿主也不清它们）。
    //    判据一律 elementFromPoint 回问：遮挡这件事 rect 与 clientHeight 全量不到，
    //    「这个点被谁接住」才是证据（口径见 memory 里「判『显形』的尺子」那两条）。
    const delReqs = [];
    page.on('request', r => { if (r.method() === 'DELETE') delReqs.push(r.url()); });

    /** 量此刻最上面那张确认框：卡片几何中点与「确定」中点各被谁接住。 */
    const probeDel = () => page.evaluate(() => {
      const list = document.querySelectorAll('body > .modal.dialog-overlay');
      const dlg = list[list.length - 1];
      const out = { ghosts: list.length, tableOpen: !document.getElementById('modalModelTable').hidden };
      if (!dlg) return Object.assign({ created: false }, out);
      const box = dlg.querySelector('.modal-box');
      const hit = n => {
        const r = n.getBoundingClientRect();
        const h = document.elementFromPoint(Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
        return { mine: dlg.contains(h), who: h ? h.tagName.toLowerCase() +
          (typeof h.className === 'string' && h.className ? '.' + h.className.trim().split(/\s+/).join('.') : '') : 'null' };
      };
      return Object.assign(out, {
        created: true, text: dlg.querySelector('.modal-body').textContent,
        dialogZ: +getComputedStyle(dlg).zIndex,
        hostZ: +getComputedStyle(document.getElementById('modalModelTable')).zIndex,
        center: hit(box), ok: hit(box.querySelector('.modal-foot .btn.primary')),
      });
    });

    // 现造一条可删的行：出厂那三档都是内置的（表里没有 [data-act="del"]），不补这一枚下面全是空跑。
    // 走产品自己的 api() 与 openModelTableModal()，不碰 DAO、不 mock 渲染。
    //
    // 名字必须每次现造一个唯一的：这一族的夹具住在 e2e/.run 那份数据根里，跑挂了（上一轮 R1 那格
    // 就是）不会自清。表里的行只靠「名称那一格的文字」认，留下两枚同名行的话 T13e 会删掉一枚、
    // 另一枚还在，waitForFunction 永远不满足——那是夹具的陈旧，不是产品的坏。
    // 所以开场先把同名前缀的旧行删干净，再立这一轮那一枚。
    const FX = 'e2e-层序探针';
    const fxName = FX + '·' + Date.now();
    const fx = await page.evaluate(async (name) => {
      const all = await window.api('GET', '/api/ai/config/models');
      const stale = (all || []).filter(m => (m.name || '').indexOf('e2e-层序探针') === 0);
      for (const m of stale) await window.api('DELETE', '/api/ai/config/models/' + m.id);
      const created = await window.api('POST', '/api/ai/config/models',
        { name, provider: 'openai', model: 'probe', baseUrl: 'http://127.0.0.1:1/v1' });
      window.openModelTableModal();
      return { created, purged: stale.length };
    }, fxName);
    // 上面那几枚清理用的 DELETE 也算进 delReqs 的话，T13c/T13e 的「只发了一条」就量的是别的东西了。
    delReqs.length = 0;
    await page.waitForSelector('#mtRows [data-act="del"]', { timeout: 15000 });
    const t13a = await probeDel();
    check('T13a 前提：值表里有一枚现造的「删除」，且开场 body 上不残留幽灵确认框',
      t13a.ghosts === 0 && !!fx.created && !!fx.created.id, JSON.stringify({ ghosts: t13a.ghosts, purged: fx.purged, id: fx.created.id }));

    await page.click('#mtRows [data-act="del"]');
    await page.waitForTimeout(150);
    const t13b = await probeDel();
    check('T13b 点「删除」出确认框且它显形：卡片中点与「确定」中点都回问到自己',
      t13b.created && t13b.ghosts === 1 && (t13b.text || '').indexOf(fxName) >= 0
      && !!t13b.center && t13b.center.mine && !!t13b.ok && t13b.ok.mine, JSON.stringify(t13b));

    // 真鼠标点「取消」：playwright 的可操作性判定自己会做命中测试，压在底下会直接超时。
    await page.click('body > .modal.dialog-overlay .modal-foot .btn.ghost', { timeout: 5000 });
    const t13c = await probeDel();
    check('T13c 真鼠标点得到「取消」：只收这一张、值表还开着，且整条取消路没发出 DELETE',
      t13c.ghosts === 0 && t13c.tableOpen && delReqs.length === 0, JSON.stringify({ ...t13c, delReqs }));

    await page.click('#mtRows [data-act="del"]');
    await page.keyboard.press('Escape');
    const t13d = await page.evaluate(() => ({
      ghosts: document.querySelectorAll('body > .modal.dialog-overlay').length,
      tableOpen: !document.getElementById('modalModelTable').hidden,
    }));
    check('T13d Esc 也只收这一张：值表还开着、收完不残留幽灵遮罩（旧形状下留 1 张、值表被一起关掉）',
      t13d.ghosts === 0 && t13d.tableOpen, JSON.stringify(t13d));

    await page.click('#mtRows [data-act="del"]');
    await page.click('body > .modal.dialog-overlay .modal-foot .btn.primary');
    // 按这一轮那一枚的名字等它消失，不按前缀：前缀会把上一轮跑挂留下的同名行也算成「还在」。
    await page.waitForFunction((nm) => !Array.prototype.slice.call(document.querySelectorAll('#mtRows tr'))
      .some(tr => tr.innerText.indexOf(nm) >= 0), fxName, { timeout: 15000 });
    const t13e = await page.evaluate(() => ({
      ghosts: document.querySelectorAll('body > .modal.dialog-overlay').length,
    }));
    // URL 是 playwright 给的绝对形式（http://127.0.0.1:端口/api/...），所以只钉路径尾巴不钉开头。
    check('T13e 点「确定」整条链真通：DELETE 发出、那一行从表里消失、不留遮罩（夹具顺手自清）',
      t13e.ghosts === 0 && delReqs.length === 1 && /\/api\/ai\/config\/models\/[^/]+$/.test(delReqs[0] || ''),
      JSON.stringify({ ...t13e, delReqs }));

    // T13f 另两档宿主同一条尺子：值表的表单窗体（123）与角色预设那张（.modal.region.tabbed 121）。
    // 这两档上刻意走 window.confirmDialog（产品导出的同一枚，agentloop.js 也用它）而不是等业务里的
    // 删除钮：要量的是「层序」这一件事，不是某个入口有没有删除动作。
    const probeHost = (hostId) => page.evaluate(id => {
      window.confirmDialog('层序探针 · ' + id);
      const list = document.querySelectorAll('body > .modal.dialog-overlay');
      const dlg = list[list.length - 1];
      const box = dlg.querySelector('.modal-box');
      const r = box.getBoundingClientRect();
      const h = document.elementFromPoint(Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
      const out = { hostZ: +getComputedStyle(document.getElementById(id)).zIndex,
        dialogZ: +getComputedStyle(dlg).zIndex, mine: dlg.contains(h), ghosts: list.length };
      dlg.remove();
      return out;
    }, hostId);
    await page.evaluate(() => { document.getElementById('mtNew').click(); });
    const t13f123 = await probeHost('modalModelForm');
    await page.click('#modalModelForm .modal-head .x');
    // 先摘掉值表那一页：角色预设（121）天生压在 122 底下，不摘则它的 × 会被值表吃掉
    // （真鼠标点不到，实测重试 60 多次后超时）—— 与 T9f 那条同一个理由。
    // 2026-10-29 起「摘掉」走标签上那枚 ✕（直接改 hidden 会留下一个点了没反应的死标签）。
    await closeWorkTab(page, 'mt');
    await openModal(page, 'tsMenuRolePresets', 'modalRolePresets');
    const t13f121 = await probeHost('modalRolePresets');
    await closeWorkTab(page, 'rp');
    check('T13f 另两档宿主（表单窗体 123 / 覆盖区 121）里同一把尺子也显形，且探针不留残留',
      t13f123.mine && t13f121.mine && t13f123.dialogZ > t13f123.hostZ
      && t13f121.dialogZ > t13f121.hostZ && t13f123.ghosts === 1 && t13f121.ghosts === 1,
      JSON.stringify({ f123: t13f123, f121: t13f121 }));
    await page.waitForTimeout(200);

    // ── T4 形状契约：三张窗体都换成 Qdrant 面板那一种覆盖区（图标条右侧、标签条以下一整块）。
    //    2026-10-29 起这三张以**标签页**打开：面板本体整块铺进标签条以下那片格子，标题与出口
    //    全搬到 #workTabs 上（自带的 .modal-head / ✕ 整条退场）。
    //    排在 T9 之后跑：这一段会把三张轮流开合，而上面那些步骤还要用「模型配置值表」正开着的状态。
    const sweep = [['tsMenuRolePresets', 'modalRolePresets', 'rp', '角色预设维护'],
      ['tsMenuModelTable', 'modalModelTable', 'mt', '模型配置值表'],
      ['tsMenuBasicInfo', 'modalBasicInfo', 'cfg', '全局默认配置']];
    for (const [entry, id, key, label] of sweep) {
      await closeAllWorkTabs(page);
      await openModal(page, entry, id);
      // 指针先离开标签：关闭钮默认不显形，这是下面 T4d0 的前提（悬停着量就把「必须悬停」这条判据量没了）。
      await page.mouse.move(1, 1);
      const rIdle = await measureRegion(page, id, key);
      check('T4d0 ' + id + '：指针不在标签上时 ✕ 不显形也不占位',
        rIdle.tabXShown === false && rIdle.tabX.join('×') === '0×0',
        JSON.stringify({ shown: rIdle.tabXShown, x: rIdle.tabX }));
      await page.hover('#workTabs .wt-tab.active');
      const r = await measureRegion(page, id, key);
      check('T4a ' + id + '：四边贴住覆盖区（左＝图标条右缘、上＝工作区顶（顶栏下沿），其余＝.layout 四缘）',
        [r.dLeft, r.dTop, r.dRight, r.dBottom].every(d => Math.abs(d) <= 1),
        '差值 左' + r.dLeft + ' 上' + r.dTop + ' 右' + r.dRight + ' 下' + r.dBottom +
        ' | 条宽' + r.stripW + ' 区宽' + r.w + ' layout宽' + r.layoutW + ' 标签条高' + r.tabsH);
      // position:absolute 是结构不是风格：在流时这张会占下第 1 行第 2~末列那整片格子，
      // 同容器的左栏与中栏被自动摆放推进隐式行 —— 覆盖就只剩上半屏。
      check('T4b ' + id + '：出流的网格项（computed position = absolute）',
        r.position === 'absolute', r.position);
      // 标签化之后外壳仍然是「无圆角无投影的那一整块」；自带标题条与 ✕ 必须一件都不剩 ——
      // 留一件就是两套出口（用户面前出现两个关闭钮），而 .modal-head 的几何量不出来这件事。
      check('T4c ' + id + '：卡片外壳已拆（无圆角无投影）、自带标题条与 ✕ 清零、标签是这一页',
        r.radius === '0px' && r.shadow === 'none' && r.headCount === 0 && r.closeCount === 0
        && r.tabKey === r.tabWanted && r.tabLabel === label,
        JSON.stringify({ radius: r.radius, shadow: r.shadow, head: r.headCount, close: r.closeCount,
          tabKey: r.tabKey, want: r.tabWanted, label: r.tabLabel, wantLabel: label }));
      // .wt-x 本体是 16×16，里面的 ✕ 图标 10×10 —— 两处都由 CSS 给，缺一处就退回 SVG 默认盒
      // 300×150（图标盒比标签还高，看不见的那片还会吃掉点击）。指针此刻停在这枚标签上（上面 hover 过），
      // 所以这枚钮是显形的那一态。
      check('T4d ' + id + '：标签 ✕ 16×16，里面的图标不大于它',
        r.tabXShown === true && r.tabX.join('×') === '16×16' && r.tabSvg[0] > 0 && r.tabSvg[0] <= 16 && r.tabSvg[1] <= 16,
        'x=' + r.tabX.join('×') + ' svg=' + r.tabSvg.join('×'));
    }
    // 命中的是 <svg> 不是 <button>：data-wt-close 挂在钮上，所以这句判断必须走 closest 那条路。
    // 这一格盯的是「✕ 真的能关掉这一页」，而不是「点一下有没有反应」。
    await page.hover('#workTabs [data-wt="cfg"]');
    await page.click('#workTabs [data-wt-close="cfg"] svg');
    await page.waitForTimeout(250);
    const closedByIcon = await page.evaluate(() => ({
      hidden: document.getElementById('modalBasicInfo').hidden,
      tabGone: !document.querySelector('#workTabs [data-wt="cfg"]'),
      homeActive: !!document.querySelector('#workTabs .wt-tab.active[data-wt="home"]')
    }));
    check('T4e 点标签 ✕ 里的图标（事件目标是 svg）：这一页关得掉、标签摘掉、焦点回「员工」',
      closedByIcon.hidden === true && closedByIcon.tabGone && closedByIcon.homeActive,
      JSON.stringify(closedByIcon));

    // ── T10 全局默认配置的内部形状（2026-10-12 用户对照「知识库管理」面板裁定）：
    //    左栏底色换到 chrome 那一档 --bg、栏间那条缝换成真的 .col-resizer 一列、
    //    面板内部子分类从竖排导航换成顶栏页签。四条都是「静态读得出、运行时才成立」：
    //    拖动条的 position:static 要抵消 01 那条 absolute，而 #colLeft.hidden 时
    //    `.layout:has(...) .col-resizer` 会把 visibility 一起收走 —— 只有量得着才看得见。
    await openModal(page, 'tsMenuBasicInfo', 'modalBasicInfo');
    const t10 = await page.evaluate(() => {
      const cs = el => getComputedStyle(el);
      const box = el => el.getBoundingClientRect();
      const rail = document.getElementById('biSidebar');
      const bar = document.getElementById('biRailResizer');
      const form = document.getElementById('biConfigMain');
      return {
        railBg: cs(rail).backgroundColor,
        formBg: cs(form).backgroundColor,
        barW: Math.round(box(bar).width),
        barCursor: cs(bar).cursor,
        // grid 里的一列，不是压在 .layout 上的浮条
        barPosition: cs(bar).position,
        // 三列各就各位：条带正好夹在栏与正文之间，两边无缝
        dBarLeft: Math.round(box(bar).left - box(rail).right),
        dBarRight: Math.round(box(form).left - box(bar).right),
        dBarHeight: Math.round(box(form).height - box(bar).height),
        railW: Math.round(box(rail).width)
      };
    });
    check('T10a 左栏底色是 chrome 那一档 --bg(#2B2B2B)，正文仍是 --editor-bg(#1E1E1E)',
      t10.railBg === 'rgb(43, 43, 43)' && t10.formBg === 'rgb(30, 30, 30)',
      'rail=' + t10.railBg + ' form=' + t10.formBg);
    check('T10b 栏间是一枚 6px .col-resizer（grid 里的一列，不是浮条），左右无缝、与正文同高',
      t10.barW === 6 && t10.barPosition === 'static' && t10.dBarLeft === 0 &&
      t10.dBarRight === 0 && Math.abs(t10.dBarHeight) <= 1 && t10.barCursor === 'col-resize',
      JSON.stringify({ w: t10.barW, pos: t10.barPosition, dl: t10.dBarLeft,
        dr: t10.dBarRight, dh: t10.dBarHeight, cursor: t10.barCursor }));

    // 真拖一次：栏宽与 grid 那一列都只读 --wm-rail-w，拖完量到的必须是它写进去的那个数。
    const barBox = await page.locator('#biRailResizer').boundingBox();
    const before = t10.railW;
    await page.mouse.move(barBox.x + barBox.width / 2, barBox.y + barBox.height / 2);
    await page.mouse.down();
    await page.mouse.move(barBox.x + 100, barBox.y + barBox.height / 2, { steps: 6 });
    await page.mouse.up();
    const after = await page.evaluate(() => ({
      w: Math.round(document.getElementById('biSidebar').getBoundingClientRect().width),
      varW: document.querySelector('#modalBasicInfo .modal-body.wm-two-col').style
        .getPropertyValue('--wm-rail-w'),
      dragging: document.getElementById('biRailResizer').classList.contains('dragging')
    }));
    check('T10c 拖动这根条：栏宽跟着变，且变的正是 --wm-rail-w 写进去的那个数',
      after.w > before + 50 && after.varW === after.w + 'px',
      'before=' + before + ' after=' + JSON.stringify(after));
    check('T10d 松手即解绑：dragging 那一档不留在条上', after.dragging === false,
      JSON.stringify(after));

    // 员工栏收起时 01 那条 `.layout:has(#colLeft.hidden) .col-resizer` 会连坐到这张窗里那枚
    // （:has() 把 #colLeft.hidden 计进特异性，压过只写一个类的选择器）——这里必须还拖得动。
    const hiddenProbe = await page.evaluate(() => {
      const left = document.getElementById('colLeft');
      left.classList.add('hidden');
      const cs = getComputedStyle(document.getElementById('biRailResizer'));
      const r = { vis: cs.visibility, pe: cs.pointerEvents };
      left.classList.remove('hidden');
      return r;
    });
    check('T10e 员工栏收起态：这张窗里的拖动条不跟着消失（visibility 与命中都还在）',
      hiddenProbe.vis === 'visible' && hiddenProbe.pe === 'auto', JSON.stringify(hiddenProbe));

    // 子分类页签：两格（运行参数 / 能力）共用 .cap-sub-* 那一套皮，只换一格就是第二种形状。
    // 隐藏那一格是 display:none，量不到——必须先切过去显形再量（与知识面板 e2e 同一口径）。
    const readTabs = pane => page.evaluate(sel => {
      const cs = el => getComputedStyle(el);
      const box = el => el.getBoundingClientRect();
      const p = document.querySelector(sel);
      const nav = p.querySelector('.cap-sub-nav');
      const items = Array.prototype.slice.call(p.querySelectorAll('.cap-sub-item'));
      const act = p.querySelector('.cap-sub-item.active');
      const form = document.getElementById('biConfigMain');
      return {
        horizontal: box(nav).width > box(nav).height,
        // 通栏：条带左缘贴右栏左缘（负 margin 抵掉 .wm-pane 那 16px 内缩）
        bleedLeft: Math.round(box(nav).left - box(form).left),
        // 页签坐在条带下边框那条线上：margin-bottom:-1px 让它正好压住那 1px，差 0
        onLine: Math.round(box(nav).bottom - box(items[0]).bottom),
        itemX: items.map(it => Math.round(box(it).left)),
        stripBg: cs(nav).backgroundColor,
        borderBottom: cs(nav).borderBottomWidth,
        activeBg: cs(act).backgroundColor,
        activeBorderTop: cs(act).borderTopWidth,
        radius: cs(act).borderTopLeftRadius,
        n: items.length
      };
    }, '#modalBasicInfo .wm-pane[data-panel="' + pane + '"]');
    for (const [label, pane] of [['T10f 运行参数', 'runtime'], ['T10g 能力', 'capabilities']]) {
      await page.click('#biSidebar .wm-cat-item[data-cat="' + pane + '"]');
      await page.waitForTimeout(150);
      const t = await readTabs(pane);
      const asc = t.itemX.every((x, i) => i === 0 || x > t.itemX[i - 1]);
      check(label + '：子分类是横排页签（条带横躺、逐枚自左向右、都坐在下边框那条线上）',
        t.horizontal && asc && t.onLine === 0 && t.n >= 3,
        JSON.stringify({ h: t.horizontal, x: t.itemX, onLine: t.onLine, n: t.n }));
      check(label + '：页签条通栏贴到右栏左缘，active 那枚与正文同底色（上圆角 + 三边描边）',
        Math.abs(t.bleedLeft) <= 1 && t.stripBg === 'rgb(43, 43, 43)' && t.borderBottom === '1px' &&
        t.activeBg === t10.formBg && t.activeBorderTop === '1px' && t.radius === '6px',
        JSON.stringify({ bleed: t.bleedLeft, strip: t.stripBg, bb: t.borderBottom,
          abg: t.activeBg, bt: t.activeBorderTop, r: t.radius }));
    }

    // ── T11 那张工具列表必须铺到覆盖区底边（2026-10-12 用户裁定「不要留那么多空位置」）。
    //    五段链（.wm-pane 长满 → 这一格 min-height:0 → .cap-sub-pane → 末格 .form-group →
    //    .cap-list 摘掉 max-height）缺一环，量到的都是列表下面那条空带；只补前段、留着 360px
    //    那道顶，空带照旧。少掉那条 min-height:0 则是另一种翻车：面板缩不下去，列表 652px 直接
    //    顶穿右栏（右栏自己出滚动条）——所以三条各钉一种翻车形状。
    //    ⚠ 只有「内容比框高」这一份夹具时，摘掉长满那一环（.wm-pane / .cap-sub-pane / .cap-list
    //    的 flex-grow）三处变异全部存活：内容 650px > 可视 506px，缩得下去和长得满量出来是同一个
    //    盒子。所以 T11d 另配一份**有剩余空间**的夹具（搜索框过滤到零命中），同一把尺子再量一次。
    //    「还剩多少空」一律现量参照物（面板内缩、行距、底部那行错误提示的高），套件里不写 32 这
    //    个数：那三样各有自己的出处，抄一遍就成了第二份货币，一起改的时候这一格照样绿。
    const bandNow = () => page.evaluate(() => {
      const form = document.getElementById('biConfigMain');
      const pane = document.querySelector('#modalBasicInfo .wm-pane[data-panel="capabilities"]');
      const list = pane.querySelector('.cap-sub-pane.active .cap-list');
      const err = form.querySelector('.maint-form-err');
      const f = form.getBoundingClientRect();
      const l = list.getBoundingClientRect();
      // 盒子里那几枚子节点的最低边：scrollHeight 拿不到「内容比框矮」（它被 clientHeight 夹住，
      // 内容再少也报成满格），所以「有没有剩余空间」只能量子节点自己。
      const kids = Array.prototype.slice.call(list.children);
      const kidBottom = kids.length ? Math.max.apply(null, kids.map(k => k.getBoundingClientRect().bottom)) : l.top;
      // 列表底边之下**本来就该有的**那几层：面板内缩 + 右栏的行距 + 底部那行错误提示
      const owed = parseFloat(getComputedStyle(pane).paddingBottom)
        + parseFloat(getComputedStyle(form).rowGap) + err.getBoundingClientRect().height;
      return {
        band: +(f.bottom - l.bottom - owed).toFixed(1),
        owed: Math.round(owed),
        gapToForm: Math.round(f.bottom - l.bottom),
        listH: Math.round(l.height),
        // 盒子内还剩多少没被内容占掉（>0 才是「有剩余空间」那份夹具）
        slack: Math.round(l.bottom - parseFloat(getComputedStyle(list).paddingBottom) - kidBottom),
        items: list.querySelectorAll('.cap-item').length,
        formScrolls: form.scrollHeight > form.clientHeight + 1,
        listScrolls: list.scrollHeight > list.clientHeight + 1,
        cap: getComputedStyle(list).maxHeight
      };
    });
    //    2026-10-30 起工具树首帧两级全收起（用户裁定「刚打开页面时默认树形为收缩状态」），
    //    「内容比框高」这份夹具的前提跟着变了：先点一次「全部展开」把内容撑出来再量。
    const expandAll = '#modalBasicInfo .cap-sub-pane.active .cap-tools-expand-all';
    if ((await page.$eval(expandAll, e => e.textContent.trim())) === '全部展开') {
      await page.click(expandAll);
      await page.waitForTimeout(400);
    }
    const full = await bandNow();
    check('T11a 列表下面没有空带：右栏底边到列表底边之间只剩现量的那几层内距（±2px）',
      Math.abs(full.band) <= 2, JSON.stringify(full));
    check('T11b 列表盒确实长过了旧那道 360px 顶（不是靠窗口矮蒙过去的）',
      full.listH > 360, JSON.stringify(full));
    check('T11c 铺满靠的是列表变长，不是把它撑出框外：右栏不需要滚动，列表内部仍可滚、顶已摘掉',
      !full.formScrolls && full.listScrolls && full.cap === 'none', JSON.stringify(full));

    // T11d 有剩余空间那份夹具：过滤到零命中 ⇒ 内容只剩那一行「无匹配」，框必须仍然铺到底。
    // 先自证夹具真的走到了「有剩余空间」那一侧（contentH 远小于框高），否则这一格是空跑。
    const search = '#modalBasicInfo .cap-sub-pane.active .cap-tools-search';
    await page.fill(search, 'zzz-不存在的工具名');
    await page.waitForTimeout(400);
    const empty = await bandNow();
    check('T11d 前提：过滤后盒子里没有条目、且下方确实空着一大截（这份夹具真有剩余空间）',
      empty.items === 0 && empty.slack > 200, JSON.stringify(empty));
    check('T11e 过滤到零命中时列表盒仍铺到右栏底边（长满那一环没被 shrink-to-fit 蒙过去）',
      Math.abs(empty.band) <= 2 && !empty.formScrolls, JSON.stringify(empty));
    await page.fill(search, '');
    await page.waitForTimeout(300);

    // ── T14「图像与 OCR」页的「工具测试…」入口（2026-10-29 用户裁定：贴「OCR 引擎」标签那一行，
    //    与 worker 弹窗「工具」页签那枚开的是同一张 #capabilityTestModal）。
    //    三件都只能在真浏览器里判：位置（同一行、在标签右缘之后）、够不够得着（elementFromPoint
    //    中点回问 —— rect 与 clientHeight 量不到遮挡，同 T13 那把尺子）、点开后是不是那张窗，
    //    关掉之后配置页还在不在原地。静态那一半在 static_ocr_tool_test_entry_fence_test.go。
    await page.click('#biSidebar .wm-cat-item[data-cat="ocr"]');
    await page.waitForTimeout(200);
    const ocrEntry = await page.evaluate(() => {
      const btn = document.getElementById('ocrToolTestBtn');
      if (!btn) return { missing: true };
      const b = btn.getBoundingClientRect();
      const lab = btn.parentElement.querySelector('label');
      const lb = lab ? lab.getBoundingClientRect() : { top: 0, bottom: 0, right: 0 };
      const hit = document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2);
      return {
        w: Math.round(b.width), h: Math.round(b.height),
        text: (btn.textContent || '').trim(),
        btnTop: Math.round(b.top), labTop: Math.round(lb.top),
        // 同一行：钮比标签那行字高（21 vs 16），所以判「竖直中心重合 ≤2px」而不是判包含关系。
        sameLine: Math.abs((b.top + b.bottom) / 2 - (lb.top + lb.bottom) / 2) <= 2,
        afterLabel: b.left >= lb.right - 1,
        hitSelf: !!(hit && (hit === btn || btn.contains(hit)))
      };
    });
    check('T14a 入口在位：与「OCR 引擎」标签同一行、在标签右缘之后，且点到的是它自己',
      !ocrEntry.missing && ocrEntry.w >= 40 && ocrEntry.h >= 16 &&
      ocrEntry.sameLine && ocrEntry.afterLabel && ocrEntry.hitSelf,
      JSON.stringify(ocrEntry));
    await page.click('#ocrToolTestBtn');
    await page.waitForTimeout(300);
    const capOpen = await page.evaluate(() => {
      const m = document.getElementById('capabilityTestModal');
      return { active: m.classList.contains('active'), display: getComputedStyle(m).display };
    });
    check('T14b 点它开的是那张能力自检全屏窗（不是被别的层压在下面）',
      capOpen.active && capOpen.display === 'flex', JSON.stringify(capOpen));
    // 列表要真拉回来：加载失败时这里是那行错误文案、条目数恒 0（不判 /api/tools 回包内容，只判真渲染）
    let capItems = 0;
    try {
      await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 0, null, { timeout: 15000 });
      capItems = await page.evaluate(() => document.querySelectorAll('#ctList .ct-list-item').length);
    } catch (e) { capItems = 0; }
    check('T14c 列表按 /api/tools 真渲染出条目（不是那行「加载失败」）', capItems > 0, 'items=' + capItems);
    await page.click('#ctClose');
    await page.waitForTimeout(200);
    const capBack = await page.evaluate(() => ({
      capActive: document.getElementById('capabilityTestModal').classList.contains('active'),
      cfgOpen: !document.getElementById('modalBasicInfo').hidden,
      paneVisible: document.querySelector('#modalBasicInfo .wm-pane[data-panel="ocr"]').offsetHeight > 0
    }));
    check('T14d 关掉测试窗回到原处：能力自检收起、配置页仍在、OCR 页签还开着',
      !capBack.capActive && capBack.cfgOpen && capBack.paneVisible, JSON.stringify(capBack));

    // ── T6 收尾：没点保存 ⇒ 列表那一格没变（值表若还开着就走它标签上的 ✕ 收掉，不留死标签）
    await page.evaluate(() => {
      const x = document.querySelector('#workTabs [data-wt-close="mt"]');
      if (x) x.click();
    });
    await openModal(page, 'tsMenuRolePresets', 'modalRolePresets');
    const afterRow = await page.evaluate(() => {
      const tr = Array.prototype.slice.call(document.querySelectorAll('#modalRolePresets tbody tr'))[0];
      return tr ? (tr.innerText || '').replace(/\s+/g, ' ').trim() : '';
    });
    check('T6 全程未保存：预设列表第一行文本与开场一致', afterRow === firstRow, afterRow.slice(0, 60));

    const appErrors = a.h.errors.filter(t => !/(400|404|409|500) \(/.test(t));
    check('T7 【硬指标】console.error = 0（放行故意打的 4xx/5xx 资源日志）',
      appErrors.length === 0, appErrors.slice(0, 3).join(' | '));
    check('T8 【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('[e2e] 异常：' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
    if (browser) await H.finish(results, browser, 2);
    process.exitCode = 2;
    return;
  }
  process.exitCode = await H.finish(results, browser);
})();

