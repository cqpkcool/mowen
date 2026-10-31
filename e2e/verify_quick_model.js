// 验证：快捷模型选择器按 worker 配置的 LLM 端点请求 /v1/models，
// 子菜单正确显示下游返回的模型（而非「下游模型不可达」或空列表）。
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8383';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

(async () => {
  let browser = null;
  let rc = 0;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const a = await H.openApp(browser, BASE, WID);

    // 悬停快捷模型按钮展开 popover（2026-10-08 起入口是悬停，与 ctxGauge 同一套）
    await a.page.hover('#btnQuickModel');
    await a.page.waitForSelector('#quickModelPopover', { state: 'visible', timeout: 5000 });
    check('快捷模型 popover 悬停即展开', true);

    // 点击「模型」行，展开子菜单
    await a.page.click('#qmRowModel');
    await a.page.waitForSelector('#qmSubmenu:not([hidden])', { timeout: 5000 });

    // 展开态：被点那一行必须带上 .qm-open（高亮 + caret 转 90° 全靠它）——
    // 2026-10-08 美化时发现：JS 一直挂这个 class，但 CSS 里压根没有对应样式，
    // 等于「点了哪一行完全看不出来」。补样式的同时把这条钉住。
    const openedRow = await a.page.evaluate(() => {
      const r = document.querySelector('#qmRowModel');
      const all = Array.from(document.querySelectorAll('.qm-row.qm-open')).map(x => x.getAttribute('data-qm-row'));
      return { has: !!r && r.classList.contains('qm-open'), all: all };
    });
    check('展开态：被点那一行带 .qm-open（且只有它）',
      openedRow.has && openedRow.all.length === 1 && openedRow.all[0] === 'model',
      JSON.stringify(openedRow));

    // 等待探活完成并渲染选项（最多 10s，假模型本地几乎瞬时）
    await a.page.waitForSelector('#qmSubmenu .qm-sub-opt', { timeout: 10000 });

    const opts = await a.page.evaluate(() => {
      return Array.from(document.querySelectorAll('#qmSubmenu .qm-sub-opt')).map(el => ({
        name: el.querySelector('.qm-sub-name') ? el.querySelector('.qm-sub-name').textContent : el.textContent,
        sub: el.querySelector('.qm-sub-sub') ? el.querySelector('.qm-sub-sub').textContent : ''
      }));
    });
    const names = opts.map(o => o.name);
    check('子菜单显示下游模型选项', names.includes('fake-model-alpha') && names.includes('fake-model-beta'),
      'opts=' + JSON.stringify(names));
    check('未出现「下游模型不可达」空提示',
      (await a.page.$('#qmSubmenu .qm-sub-empty')) === null,
      JSON.stringify(opts));

    // ── 回归：指针「走到子菜单上」这一路不许把菜单走掉 ─────────────────────────────
    // 现场（用户 2026-10-08，两次报障）：「鼠标还没移上去子菜单就消失了」。
    // 根因是几何：旧法把子菜单浮在「模型」行**上方** 4px、右边又留 4px 缝 —— 指针要从行里往
    // **右上方**走，途中必穿过一段两个元素都不占的死区；那一段里 :hover 立刻掉，popover 一藏
    // （子菜单是它的子节点）整张菜单连子菜单一起没。
    // 修法（用户裁定）＝子菜单**下移**（底边与被点那一行底边齐平）＋**贴住** popover 右缘 —
    // 于是「同一高度上往右一步」就落到子菜单里，几何上不再有死缝。
    const popBox = await a.page.locator('#quickModelPopover').boundingBox();
    const subBox = await a.page.locator('#qmSubmenu').boundingBox();
    const rowBox = await a.page.locator('#qmRowModel').boundingBox();
    const rowMidY = rowBox.y + rowBox.height / 2;

    // ① 水平：子菜单贴住 popover 右缘（popover → 子菜单之间不再有死缝）
    check('【回归】子菜单贴着 popover 右缘（水平无死缝）',
      subBox.x <= popBox.x + popBox.width + 1,
      'subLeft=' + Math.round(subBox.x) + ' popRight=' + Math.round(popBox.x + popBox.width));

    // ② 竖直：子菜单的竖直区间盖住「模型」行（已下移到位）—— 指针同一高度就能横move 过去
    check('【回归】子菜单竖直盖住「模型」行（已下移，不必往右上找）',
      subBox.y <= rowMidY && subBox.y + subBox.height >= rowMidY,
      'subTop=' + Math.round(subBox.y) + ' subBottom=' + Math.round(subBox.y + subBox.height) +
      ' rowMidY=' + Math.round(rowMidY));

    // ③ 行为：从「模型」行**平着**往右走进子菜单第一项，全程不掉菜单
    //    （旧几何下这一步必然掉：那一高度的右侧是死区）
    await a.page.mouse.move(rowBox.x + rowBox.width - 6, rowMidY);
    await a.page.mouse.move(subBox.x + 20, rowMidY, { steps: 10 });
    // 刻意等过「赶路时间」（QM_LINGER_MS=500ms）再判：指针若真落在子菜单里，靠 :hover 撑住、
    // 一直都在；若只是被延时救回一命（旧几何：那一高度的右侧是死区），500ms 一过就现原形。
    await a.page.waitForTimeout(700);
    const aliveAfterWalk = await a.page.evaluate(() => {
      const s = document.querySelector('#qmSubmenu');
      return !!s && !s.hidden;
    });
    check('【回归】从「模型」行平移到子菜单项，停住后仍展开（靠几何，不靠延时）', aliveAfterWalk,
      'rowMidY=' + Math.round(rowMidY));

    await a.page.screenshot({ path: path.join(__dirname, '.run', 'verify_quick_model.png'), fullPage: false });

    // 再裁一张「popover ∪ 子菜单」特写：整页图里这两张卡片只有一两百像素，看不出圆角、
    // 展开行高亮、长模型名有没有被截。UI 改动目检认这一张。
    const zx = Math.min(popBox.x, subBox.x) - 16;
    const zy = Math.min(popBox.y, subBox.y) - 16;
    const zw = Math.max(popBox.x + popBox.width, subBox.x + subBox.width) + 16 - zx;
    const zh = Math.max(popBox.y + popBox.height, subBox.y + subBox.height) + 16 - zy;
    await a.page.screenshot({
      path: path.join(__dirname, '.run', 'verify_quick_model_zoom.png'),
      clip: { x: zx, y: zy, width: zw, height: zh }
    });

    // ③ 反向：指针走远并停住，菜单要按时收 —— 那条「赶路时间」是延时，不是永不收。
    //    没有这一条的话，把打开做成「粘住」也能让上面两条全绿。
    //    （截图刻意放在这一条之前：那时菜单还开着，产物里能看见子菜单。）
    await a.page.mouse.move(60, 120);
    await a.page.waitForTimeout(900);
    const goneAfterLeave = await a.page.evaluate(() => {
      const p = document.querySelector('#quickModelPopover');
      const s = document.querySelector('#qmSubmenu');
      return (!p || getComputedStyle(p).display === 'none') && (!s || s.hidden);
    });
    check('【回归】指针离开并停住后，菜单按时收起（延时不是永不收）', goneAfterLeave);

    // 反向：菜单收起时 .qm-open 必须一起摘掉。只藏子菜单而留着这个 class 的话，
    // 「模型」行会顶着高亮 + 转了 90° 的箭头，可右边列表已经没了。
    const qmOpenLeft = await a.page.evaluate(() =>
      document.querySelectorAll('.qm-row.qm-open').length);
    check('【回归】菜单收起后 .qm-open 已清除（高亮不残留）', qmOpenLeft === 0,
      '残留 ' + qmOpenLeft + ' 行');

    check('【硬指标】console.error = 0', a.h.errors.length === 0, a.h.errors.slice(0, 3).join(' | '));
    check('【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    await H.finish(results, browser, rc);
  }
})();
