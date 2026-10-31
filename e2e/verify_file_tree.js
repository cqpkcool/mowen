// 验证 dock「文件」面板那一列 = 就地开合的目录树（用户 2026-10-25 裁定「右边的树型改成图三那种」）。
//
// 为什么这一族要有自动化：裁定的几条全是**观感**（目录行带三角、子层就地长出来、逐层缩进、
// 行要平、图标 16、选中只让名字转蓝、功能钮全在右键菜单里），而观感最容易在后续改动里被
// 顺手改回去——CSS 里补一条 border-radius 就破了「平」，渲染换回「只列一层」就破了「树」，
// 这两种都不报错，只有量计算值才看得见。所以每条判据都取 getComputedStyle /
// getBoundingClientRect，不取类名（类名在不算证明）。
//
// 2026-10-25 由 verify_flat_rows.js 改名而来：那一版钉的是「一次只看一层 + `..` 行」，
// 与本轮裁定正好相反；导航那几格（进入/返回上级）换成开合那几格（三角/展开/折叠/刷新）。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_file_tree.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
// 夹具： run_file_tree.sh 在工作目录里备一枚目录 flat_rows_dir（内含 inner.txt）与三枚文件
//        （note.txt / app.js / index.html —— 后两枚是图标染色的分支夹具，见 ④″）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8460').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

/**
 * 页内取一行读数：行的边框/圆角/底色、图标尺寸、名字颜色，以及「同一元素上 --accent 到底是什么」。
 *
 * ⚠ accent 不能拿 :root 那份常量来比：画布那一片（style.css/06）在局部把 --accent 改成了橙色，
 *   所以判据必须在**被量的那个元素**上现解一次。做法是往它里面塞一枚只吃 var(--accent) 的探针，
 *   读它的计算色再摘掉——这样量到的就是行自己生效的那支蓝。
 */
const readRow = (name) => {
  const li = Array.from(document.querySelectorAll('#fileList .file-item'))
    .find((x) => ((x.querySelector('.fname span') || {}).textContent || '').trim() === name);
  if (!li) return { missing: true };
  const fname = li.querySelector('.fname');
  const svg = fname.querySelector('svg');
  const tw = li.querySelector('.ftw');
  const cs = getComputedStyle(li);
  const probe = (v) => {
    const s = document.createElement('span');
    s.style.color = 'var(' + v + ')';
    fname.appendChild(s);
    const c = getComputedStyle(s).color;
    s.remove();
    return c;
  };
  const r = svg ? svg.getBoundingClientRect() : null;
  return {
    radius: cs.borderRadius,
    borderW: cs.borderTopWidth + '/' + cs.borderLeftWidth,
    bg: cs.backgroundColor,
    shadow: cs.boxShadow,
    padLeft: cs.paddingLeft,
    sel: li.classList.contains('sel'),
    inlineBtns: li.querySelectorAll('button').length,
    nameColor: getComputedStyle(fname).color,
    iconColor: svg ? getComputedStyle(svg).color : '',
    iconOpacity: svg ? getComputedStyle(svg).opacity : '',
    iconCls: svg ? (svg.getAttribute('class') || '') : '',
    iconW: r ? Math.round(r.width) : -1,
    iconH: r ? Math.round(r.height) : -1,
    // 三角那一格：目录行有 svg、叶子只有同宽空位（.ftw-leaf）——两条一起才叫「竖线对齐」。
    twCls: tw ? (tw.getAttribute('class') || '') : '',
    twSvg: !!tw && !!tw.querySelector('svg'),
    twW: tw ? Math.round(tw.getBoundingClientRect().width) : -1,
    twDeg: (() => {
      const s = tw && tw.querySelector('svg');
      if (!s) return '';
      const tr = getComputedStyle(s).transform;
      return tr || 'none';
    })(),
    accent: probe('--accent'),
    listSel: probe('--list-sel'),
    // 2026-10-24「所有选中样式统一成 worker 那一档」：选中底色只认 --list-active-bg 这一枚，
    // 量计算值而不是比字面 rgba —— 字面值抄进测试就有第二份账，token 改档时测试会假红。
    listActiveBg: probe('--list-active-bg'),
    text: probe('--text')
  };
};

/**
 * 页内量一枚行图标 SVG 的**轮廓**（不是盒子）：把所有 <path> 的 getBBox 求并集，
 * 单位是 viewBox 的用户坐标，所以与 CSS 那 16px 无关——盒子恒等于 16，量盒子永远看不出画的是什么。
 */
const readGlyph = (name) => {
  const li = Array.from(document.querySelectorAll('#fileList .file-item'))
    .find((x) => ((x.querySelector('.fname span') || {}).textContent || '').trim() === name);
  if (!li) return { missing: true };
  const svg = li.querySelector('.fname svg');
  if (!svg) return { noSvg: true };
  const vb = svg.viewBox.baseVal;
  const bs = Array.from(svg.querySelectorAll('path')).map((p) => p.getBBox());
  if (!bs.length) return { noPath: true };
  const u = bs.reduce((a, b) => ({
    x: Math.min(a.x, b.x), y: Math.min(a.y, b.y),
    r: Math.max(a.r, b.x + b.width), b: Math.max(a.b, b.y + b.height)
  }), { x: bs[0].x, y: bs[0].y, r: bs[0].x + bs[0].width, b: bs[0].y + bs[0].height });
  return {
    w: +(u.r - u.x).toFixed(3), h: +(u.b - u.y).toFixed(3),
    ratio: +((u.r - u.x) / (u.b - u.y)).toFixed(3),
    overL: +u.x.toFixed(3), overT: +u.y.toFixed(3),
    overR: +(u.r - vb.width).toFixed(3), overB: +(u.b - vb.height).toFixed(3),
    d: Array.from(svg.querySelectorAll('path')).map((p) => p.getAttribute('d')).join('|')
  };
};

/** 页内列出当前画出来的那几行（名字 + 缩进 + 有没有三角）。 */
const readRows = () => Array.from(document.querySelectorAll('#fileList .file-item')).map((li) => ({
  name: ((li.querySelector('.fname span') || {}).textContent || '').trim(),
  pad: parseFloat(getComputedStyle(li).paddingLeft),
  dir: !!li.querySelector('.ftw:not(.ftw-leaf)'),
  sel: li.classList.contains('sel')
}));

/**
 * 在某一行的中心派一次 contextmenu（监听挂在常驻的 #fileList 上，事件冒泡上去）。
 * 名字→行的查找必须在页内做：Node 这一侧没有 document。
 */
async function menuOn(page, name) {
  const hit = await page.evaluate((n) => {
    const li = Array.from(document.querySelectorAll('#fileList .file-item'))
      .find((x) => ((x.querySelector('.fname span') || {}).textContent || '').trim() === n);
    if (!li) return false;
    const r = li.getBoundingClientRect();
    li.dispatchEvent(new MouseEvent('contextmenu', {
      bubbles: true, cancelable: true, clientX: r.left + r.width / 2, clientY: r.top + r.height / 2
    }));
    return true;
  }, name);
  if (!hit) throw new Error('fileList 里找不到那一行: ' + name);
  await page.waitForTimeout(150);
}

/** 单击 / 双击某一行（同样按名字在页内找，行序与目录内容都不必写死）。 */
async function clickRow(page, name, type) {
  await page.evaluate(({ n, t }) => {
    const li = Array.from(document.querySelectorAll('#fileList .file-item'))
      .find((x) => ((x.querySelector('.fname span') || {}).textContent || '').trim() === n);
    if (!li) throw new Error('fileList 里找不到那一行: ' + n);
    li.dispatchEvent(new MouseEvent(t, { bubbles: true }));
  }, { n: name, t: type });
}

const readMenu = () => {
  const host = document.querySelector('.ui-ctx');
  if (!host) return { none: true };
  const cs = getComputedStyle(host);
  return {
    count: document.querySelectorAll('.ui-ctx').length,
    hidden: host.hidden,
    pos: cs.position,
    acts: Array.from(host.querySelectorAll('.ui-ctx-item')).map((b) => b.getAttribute('data-ctx-act')),
    labels: Array.from(host.querySelectorAll('.ui-ctx-item')).map((b) => (b.textContent || '').trim()),
    seps: host.querySelectorAll('.ui-ctx-sep').length,
    delActs: Array.from(host.querySelectorAll('.ui-ctx-item.ui-ctx-del')).map((b) => b.getAttribute('data-ctx-act'))
  };
};

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // 面板默认收起，展开后再谈形状；这一步也是「面板可用」的前置（炸在这里比后面假失败清楚）。
    await page.evaluate(() => {
      const sec = document.querySelector('.dock-acc-section[data-acc="directory"]');
      if (sec && sec.classList.contains('collapsed')) {
        const hd = sec.querySelector('[data-toggle="directory"]');
        if (hd) hd.click();
      }
    });
    await H.filePanelReady(page);
    await page.waitForFunction(
      () => Array.from(document.querySelectorAll('#fileList .file-item .fname span'))
        .some((s) => (s.textContent || '').trim() === 'note.txt'),
      { timeout: 10000 }
    );
    // 鼠标移出面板：.file-item:hover 是有底色的，停在行上会把「行无底色」量成假失败。
    await page.mouse.move(2, 2);

    // ── ① 栏顶那排功能钮整排不存在（动作只剩右键菜单一条入口）──
    const gone = await page.evaluate(() => {
      const ids = ['btnNewFile', 'btnNewDir', 'btnOpenDir', 'btnReloadFiles', 'btnSwitchDir'];
      return { left: ids.filter((i) => document.getElementById(i)), listBtns: document.querySelectorAll('#fileList button').length };
    });
    H.check(results, '栏顶那五枚功能钮都不在了', gone.left.length === 0, JSON.stringify(gone));
    H.check(results, '列表里不嵌任何按钮（旧的行内删除 ✕ 随两行布局一起撤了）', gone.listBtns === 0, JSON.stringify(gone));

    // ── ② 未选中的行是平的 + ③ 图标 16×16 + ④ 未选中是正文色 ──
    const dir0 = await page.evaluate(readRow, 'flat_rows_dir');
    const txt0 = await page.evaluate(readRow, 'note.txt');
    H.check(results, '目录行没底色 / 无边框 / 无阴影（行内那套方块效果已撤）',
      dir0.borderW === '0px/0px' && dir0.bg === 'rgba(0, 0, 0, 0)' && dir0.shadow === 'none',
      JSON.stringify(dir0));
    H.check(results, '文件行同样没有底色',
      txt0.bg === 'rgba(0, 0, 0, 0)' && txt0.borderW === '0px/0px' && txt0.shadow === 'none',
      JSON.stringify(txt0));
    H.check(results, '图标量出来是 16×16（IDEA 默认档，两类行都要）',
      dir0.iconW === 16 && dir0.iconH === 16 && txt0.iconW === 16 && txt0.iconH === 16,
      JSON.stringify({ dir: [dir0.iconW, dir0.iconH], file: [txt0.iconW, txt0.iconH] }));
    H.check(results, '没选中时名字念的是正文色（不是 accent）',
      txt0.nameColor === txt0.text && txt0.nameColor !== txt0.accent,
      JSON.stringify({ name: txt0.nameColor, text: txt0.text, accent: txt0.accent }));

    // ── ④′ 图标**画的是什么**：量轮廓长宽比，不量盒子 ──
    const gDir = await page.evaluate(readGlyph, 'flat_rows_dir');
    const gFile = await page.evaluate(readGlyph, 'note.txt');
    H.check(results, '目录图标是文件夹形（轮廓宽 > 高）', gDir.ratio > 1, JSON.stringify(gDir));
    H.check(results, '文件图标是竖页形（轮廓高 > 宽，与目录形必须反着）', gFile.ratio < 1, JSON.stringify(gFile));
    H.check(results, '两枚图标不是同一条 d', !!gDir.d && !!gFile.d && gDir.d !== gFile.d,
      JSON.stringify({ dir: gDir.d, file: gFile.d }));
    H.check(results, '轮廓整体落在 16 格内',
      [gDir, gFile].every((g) => g.overL >= 0 && g.overT >= 0 && g.overR <= 0 && g.overB <= 0),
      JSON.stringify({ dir: [gDir.overL, gDir.overT, gDir.overR, gDir.overB], file: [gFile.overL, gFile.overT, gFile.overR, gFile.overB] }));

    // ── ④″ 图标类型色（三支色号逐枚采自用户给的那张 IDEA 截图）──
    const gJs = await page.evaluate(readRow, 'app.js');
    const gHtml = await page.evaluate(readRow, 'index.html');
    H.check(results, '目录图标是采样蓝 rgb(84,138,247)',
      dir0.iconColor === 'rgb(84, 138, 247)' && /ic-tint-blue/.test(dir0.iconCls),
      JSON.stringify({ c: dir0.iconColor, cls: dir0.iconCls }));
    H.check(results, '脚本类图标是采样黄 rgb(242,197,92)',
      gJs.iconColor === 'rgb(242, 197, 92)' && /ic-tint-yellow/.test(gJs.iconCls),
      JSON.stringify({ c: gJs.iconColor, cls: gJs.iconCls }));
    H.check(results, '网页类图标是采样绿 rgb(87,150,92)',
      gHtml.iconColor === 'rgb(87, 150, 92)' && /ic-tint-green/.test(gHtml.iconCls),
      JSON.stringify({ c: gHtml.iconColor, cls: gHtml.iconCls }));
    H.check(results, '表外的扩展名（note.txt）走 plain 那一档',
      txt0.iconColor === txt0.text && /ic-tint-plain/.test(txt0.iconCls),
      JSON.stringify({ c: txt0.iconColor, cls: txt0.iconCls, text: txt0.text }));

    // ── ⑤ 选中态：整行铺 worker 那一档淡白底，名字另转那一支蓝 ──
    await clickRow(page, 'note.txt', 'click');
    await page.waitForTimeout(200);
    const sel1 = await page.evaluate(readRow, 'note.txt');
    const st1 = await page.evaluate(() => ({ fileSel: window.__mowen_test.getS().fileSel }));
    H.check(results, '点中一行：行有 sel，且记住的就是这条的路径',
      sel1.sel === true && st1.fileSel === 'note.txt', JSON.stringify({ sel: sel1.sel, fileSel: st1.fileSel }));
    H.check(results, '选中那一行：底色 = --list-active-bg、6px 圆角、无边框无阴影；名字仍是 --list-sel 那支蓝',
      sel1.bg === sel1.listActiveBg && sel1.bg !== 'rgba(0, 0, 0, 0)' &&
      sel1.radius === '6px' && sel1.borderW === '0px/0px' && sel1.shadow === 'none' &&
      sel1.nameColor === sel1.listSel && sel1.nameColor === 'rgb(74, 134, 232)',
      JSON.stringify({ bg: sel1.bg, tok: sel1.listActiveBg, radius: sel1.radius, name: sel1.nameColor }));
    H.check(results, '选中时图标保持本色、只提亮（opacity .75→1）',
      sel1.iconColor === sel1.text && sel1.iconOpacity === '1' && txt0.iconOpacity === '0.75',
      JSON.stringify({ before: [txt0.iconColor, txt0.iconOpacity], after: [sel1.iconColor, sel1.iconOpacity] }));

    // ── ⑥ 树形：三角 / 缩进 / 懒拉 / 没有 `..` 那一行 ──
    const rows0 = await page.evaluate(readRows);
    H.check(results, '开局只列根层那四行，目录的子层**没**跟着拉回来（懒拉）',
      rows0.length === 4 && !rows0.some((r) => r.name === 'inner.txt') && !rows0.some((r) => r.name === '..'),
      JSON.stringify(rows0));
    H.check(results, '目录行带三角（.ftw 里有一枚 svg），文件行是同宽空位（.ftw-leaf，没有 svg）',
      dir0.twSvg === true && /ftw/.test(dir0.twCls) && !/ftw-leaf/.test(dir0.twCls) &&
      txt0.twSvg === false && /ftw-leaf/.test(txt0.twCls) && txt0.twW === dir0.twW && txt0.twW === 14,
      JSON.stringify({ dir: [dir0.twCls, dir0.twSvg, dir0.twW], file: [txt0.twCls, txt0.twSvg, txt0.twW] }));

    await clickRow(page, 'flat_rows_dir', 'click');
    await page.waitForFunction(
      () => Array.from(document.querySelectorAll('#fileList .file-item .fname span'))
        .some((s) => (s.textContent || '').trim() === 'inner.txt'),
      { timeout: 10000 });
    const rows1 = await page.evaluate(readRows);
    const inner = rows1.filter((r) => r.name === 'inner.txt')[0] || {};
    const dir1 = await page.evaluate(readRow, 'flat_rows_dir');
    H.check(results, '点目录行：子层就地长在它下面（多出一行，不换视图、没有 `..`）',
      rows1.length === 5 && !rows1.some((r) => r.name === '..'), JSON.stringify(rows1));
    H.check(results, '子层比父层右进一步（缩进 +14px，不是靠嵌套容器的 margin）',
      inner.pad > 0 && Math.round(parseFloat(inner.pad) - parseFloat(dir1.padLeft)) === 14,
      JSON.stringify({ parent: dir0.padLeft, child: inner.pad }));
    // 三角转 90°（matrix(0,1,-1,0,0,0)）＝展开；收起时是 none。
    H.check(results, '展开后那枚三角转了 90°（开合不换图标，只转角度）',
      /matrix\(0,1,-1,0/.test(String(dir1.twDeg).replace(/\s/g, '')),
      JSON.stringify({ deg: dir1.twDeg }));

    // ── ⑦ 右键目录行：七条动作（含「刷新」）──
    await menuOn(page, 'flat_rows_dir');
    const mDir = await page.evaluate(readMenu);
    const wantDir = JSON.stringify(['折叠', '在此新建文件', '在此新建目录', '在资源管理器中打开', '刷新', '删除目录']);
    H.check(results, '右键目录行呼出菜单，六条动作逐字对上（首条按当前状态念「折叠」）',
      mDir.labels && JSON.stringify(mDir.labels) === wantDir, JSON.stringify(mDir));
    H.check(results, '「在资源管理器中打开」前有一条分组线（分组线是 div，不算条目）',
      mDir.seps === 1, JSON.stringify(mDir));
    H.check(results, '菜单是脱流的固定层，且全页只有一枚', mDir.pos === 'fixed' && mDir.count === 1,
      JSON.stringify({ pos: mDir.pos, count: mDir.count }));
    H.check(results, '「删除目录」标了危险那族', JSON.stringify(mDir.delActs) === JSON.stringify(['del']),
      JSON.stringify(mDir.delActs));
    // 点菜单里那条「折叠」＝真的收起（走的是 fileCtxRun 那唯一分发处）。
    await page.click('.ui-ctx-item[data-ctx-act="toggle"]');
    await page.waitForFunction(() => !Array.from(document.querySelectorAll('#fileList .file-item .fname span'))
      .some((s) => (s.textContent || '').trim() === 'inner.txt'), { timeout: 10000 });
    const rows2 = await page.evaluate(readRows);
    H.check(results, '点菜单那条「折叠」：子层收回去（菜单真接到分发处）',
      rows2.length === 4 && !rows2.some((r) => r.name === 'inner.txt'), JSON.stringify(rows2));

    // ── ⑧ 右键文件行：七条（含三条「在此…」与「刷新」，路径按它所在那一层算）──
    await menuOn(page, 'note.txt');
    const mFile = await page.evaluate(readMenu);
    const wantFile = JSON.stringify(['打开', '在此新建文件', '在此新建目录', '在资源管理器中打开', '刷新', '删除文件']);
    H.check(results, '右键文件行给的是六条：「在此新建…」与「在资源管理器中打开」都补上了，另有「刷新」',
      mFile.labels && JSON.stringify(mFile.labels) === wantFile &&
      JSON.stringify(mFile.acts) === JSON.stringify(['open', 'newfile', 'newdir', 'explorer', 'reload', 'del']),
      JSON.stringify(mFile));
    H.check(results, '文件行那三条「在此…」落在**它所在那一层**（note.txt 在根层 ⇒ 落点就是根）',
      await page.evaluate(() => window.__mowen_test.getS().fileDir === '.'), 'fileDir=.');
    H.check(results, '「删除文件」标了危险那族', JSON.stringify(mFile.delActs) === JSON.stringify(['del']),
      JSON.stringify(mFile.delActs));
    // 「刷新」真重拉：先在盘上（经产品 API）多放一枚文件，点刷新后它要冒出来。
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);
    const made = await page.evaluate(async (wid) => {
      const r = await fetch('/api/ai/workers/' + wid + '/files', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: 'refreshed_by_menu.txt', isDir: false, content: 'x' })
      });
      return r.ok;
    }, WID);
    H.check(results, '夹具：经产品接口在工作目录里新建一枚文件', made === true, String(made));
    await menuOn(page, 'note.txt');
    await page.click('.ui-ctx-item[data-ctx-act="reload"]');
    await page.waitForFunction(
      () => Array.from(document.querySelectorAll('#fileList .file-item .fname span'))
        .some((s) => (s.textContent || '').trim() === 'refreshed_by_menu.txt'),
      { timeout: 10000 });
    H.check(results, '点菜单那条「刷新」：盘上新来的那一行冒出来了（刷新真重拉，不是只收菜单）', true, 'ok');
    // 刷新之后展开态要保住：刚才收起的目录不该因为刷新又被撑开，也不该凭空展开。
    const rows3 = await page.evaluate(readRows);
    H.check(results, '刷新不改动展开集合（收着的那一层照旧收着）',
      rows3.length === 5 && !rows3.some((r) => r.name === 'inner.txt'), JSON.stringify(rows3));

    // ── ⑨ 右键空白处＝目录级五条照旧；Escape 收起 ──
    await page.evaluate(() => {
      const ul = document.getElementById('fileList');
      const r = ul.getBoundingClientRect();
      ul.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 4, clientY: r.bottom - 4 }));
    });
    await page.waitForTimeout(150);
    const mBlank = await page.evaluate(readMenu);
    const wantBlank = JSON.stringify(['新建文件', '新建目录', '在资源管理器中打开', '刷新', '切换工作目录']);
    H.check(results, '右键空白处给的是目录级五条（含「刷新」「切换工作目录」）',
      JSON.stringify(mBlank.labels) === wantBlank, JSON.stringify(mBlank));
    await page.keyboard.press('Escape');
    await page.waitForTimeout(200);
    const esc = await page.evaluate(() => {
      const m = document.querySelector('.ui-ctx');
      return { hidden: !m || m.hidden, visible: !!m && !m.hidden && m.offsetParent !== null };
    });
    H.check(results, 'Escape 收起菜单', esc.hidden === true && esc.visible === false, JSON.stringify(esc));

    // ── ⑩ 键盘驱动：选中态必须承重 ──
    const kbProbe = () => {
      const rows = Array.from(document.querySelectorAll('#fileList .file-item'));
      const at = rows.findIndex((x) => x.classList.contains('sel'));
      return { at: at, name: at >= 0 ? ((rows[at].querySelector('.fname span') || {}).textContent || '').trim() : '',
        total: rows.length, fileSel: window.__mowen_test.getS().fileSel };
    };
    await page.evaluate(() => document.getElementById('fileList').focus());
    await clickRow(page, 'note.txt', 'click');
    await page.evaluate(() => document.getElementById('fileList').focus());
    const k0 = await page.evaluate(kbProbe);
    await page.keyboard.press('ArrowDown');
    await page.waitForTimeout(150);
    const k1 = await page.evaluate(kbProbe);
    await page.keyboard.press('ArrowUp');
    await page.waitForTimeout(150);
    const k2 = await page.evaluate(kbProbe);
    H.check(results, '↓/↑ 换选中，S.fileSel 跟着那一行的路径',
      k0.name === 'note.txt' && k1.at === k0.at + 1 && k2.at === k0.at && k2.fileSel === 'note.txt',
      JSON.stringify({ k0: k0, k1: k1, k2: k2 }));
    await page.keyboard.press('Enter');
    await page.waitForFunction(() => {
      const m = document.getElementById('fileModal');
      return !!m && m.classList.contains('active');
    }, { timeout: 10000 });
    const kbOpen = await page.evaluate(() => ({ name: (document.getElementById('fmName') || {}).textContent || '' }));
    H.check(results, 'Enter 打开的是**选中那一行**（键盘与菜单同一条分发路）',
      kbOpen.name === 'note.txt', JSON.stringify(kbOpen));
    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);
    await page.evaluate(() => document.getElementById('fileList').focus());
    await page.keyboard.press('Delete');
    await page.waitForTimeout(300);
    const kbDel = await page.evaluate(() => {
      const shown = (m) => !m.hidden && m.getBoundingClientRect().height > 0;
      const box = Array.from(document.querySelectorAll('.modal')).find((m) => {
        const hd = m.querySelector('.modal-head');
        return shown(m) && hd && hd.textContent.indexOf('确认') >= 0 && m.querySelector('.modal-foot .btn.primary');
      });
      if (!box) return { shown: false };
      const body = box.querySelector('.modal-body');
      const cancel = Array.from(box.querySelectorAll('.modal-foot .btn')).find((b) => b.textContent.trim() === '取消');
      if (cancel) cancel.click();
      return { shown: true, txt: body ? body.textContent : '' };
    });
    await page.waitForTimeout(300);
    const afterDel = await page.evaluate(kbProbe);
    H.check(results, 'Delete 问的是选中的那一份（取消之后一条没少）',
      kbDel.shown === true && /删除文件\s+note\.txt/.test(kbDel.txt || '') && afterDel.total === k0.total,
      JSON.stringify({ del: kbDel, rows: afterDel.total }));

    H.check(results, 'console.error = 0', h.errors.length === 0, JSON.stringify(h.errors.slice(0, 3)));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));

    process.exitCode = await H.finish(results, browser);
  } catch (e) {
    console.error('[file_tree] 异常：', e && e.message ? e.message : e);
    process.exitCode = await H.finish(results, browser, 2);
  }
})();
