// 办公窗（docx / xlsx / pptx 三形整窗预览）走真产品路径验：
// 三份夹具落进 worker 工作目录 → 前端双击 → openFile 按 officeKindByName 分派 → OfficeView.open
// → 后端 doc-layout 那棵树画进 #ofPaper → 控件发 files/doc-format → 改完整窗重读一次。
//
// 断言分组，每一组抓的是不同源的坏法：
//   A 分派与"老预览整删"——Excel 族的另一后缀也进窗、一枚非三形仍进弹窗，三形一次都不落弹窗
//   B 窗口骨架——三形各自的横栏（公式栏 / 表签条 / 缩略图栏）该露的露、该藏的藏
//   C 每一页都不许画假旋钮——有真控件，或者有一句只读说明，二者恰居其一
//   D docx 写侧闭环——按下去之后重新读一遍，文件里那个字段真的换了值
//   E xlsx——点格回显地址与原文、改写真的落盘、缩放对格宽有效
//   F pptx——缩略图与放映，含"Esc 只收放映不带走整窗"那一条
//   G 视图与查找——收起大纲要四处同翻，查找读数是真的命中数
//   H 字数读数与 I 控制台零报错
//   K xlsx 样式写侧闭环——加粗那枚钮按下态跟着点着那一格、落盘到文件的开标签、再按取消
//   L xlsx 底色的"取消 ≠ 没给"——发空串归零（与 K 不同源：那一族发布尔，这一族发串）
//   M pptx 段落样式写侧闭环——读数烘焙的是**点着那一段**（夹具里两段各自不同）、色块递的是 #rrggbb、
//     加粗与对齐各有"按回去"那一条、越界那一串当场收回不发、符号那一路是整段插一个新元素、
//     增减缩进落 marL 并回零（M10）
//   N 那一排控件的版式——三形逐页量：横向零溢出、最右一组不出格、那句"这一页做不到"整句在屏内，
//     而且多出来那一行是**装不下才换的**（逐行现量，不抄行数——抄的数字到下一次加组就自己红了）
//     （M 组量的是值，这一组量的是看得见：2026-11-03 那次四组撑到 1662 > 视口 1400，
//      而 overflow-x:auto 让它不报错、不红、控制台干净）
//   X xlsx 数字格式写侧闭环——按千分位 C2 渲染变 1,234、按常规回 1234（判据读 textContent 不读 style）；
//     X3~X5 是参考项目那两枚「增加／减少小数位」：三格读数全从格子上与纸面上现读，
//     钉的是「减位那一枚要等写完加、重读文件之后才出现」——前端记着刚才那一串是抓不出来的那种坏法
//   Y xlsx 边框写侧闭环——四边各一条记录：一条边的取消整句消失（不留第二条）、所有框一次点齐四条、
//     无边框回到四条全无（这一族改的是 st.Border 那一条切片，与 K/L 那三份子结构不同源）
//   T docx 主题字体读数——样式表两层各写一枚记号（命名样式走 major、docDefaults 走 minor），
//     解出来的面名要一路走到纸面的 font-family、版式响应的 defaults.font 与设计页那一框；
//     反向对照用没有主题的那一份：解不出就不许编一个名字出来
//   S docx 底纹（w:shd）读数——段／run／表格格三处各写一枚互不相同的实色，判据量的是真浏览器的
//     **计算样式**（只看 HTML 子串分不清「没发射」与「发射了被皮盖住」）；反向对照三枚：
//     没写底纹的那一格、图案档 pct25、fill="auto"——三处都不许长出实心
//   V xlsx 行分组（分级显示）——折叠钮的区间与枚数取自夹具声明（那条算法本身由 Go 侧的 841 格
//     差分账钉，裁判是参考项目 calc_outline.rs 现编译的 exe）；这一组量的是读数有没有一路走到页面上：
//     钮画在汇总行、方向随 outlinePr@summaryBelow 翻、文件里就折着的那组不给钮、
//     展开外层不放内层折住的行、键盘 Space 同样折得动、几何照 main.rs:1869-1876 那一条
//
// 期望值全部由 e2e/lib/office_fixtures.js 那份 spec 现算（表数、张数、段文本、字数），
// 脚本里不复述产品输出的数字，也不拿一次运行结果回填——回填的那把尺子量不到下一次。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_office_view.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));
const FX = require(path.resolve(__dirname, 'lib/office_fixtures.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8641';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

// 与 15b-office-ribbon.js:37 那一张表同源：Word 那八页的名字。
// 这里写成字面量是有意的——围栏拿同一张表比后端字段，这一条比的是"屏上露出的是不是这八页"。
const DOCX_TABS = ['开始', '插入', '设计', '布局', '引用', '邮件', '审阅', '视图'];

const near = (a, b, tol) => typeof a === 'number' && Math.abs(a - b) <= tol;

/** 文件面板默认折叠：先展开，再确认 worker 真选上了（判据见 lib/harness.js 的 filePanelReady）。 */
async function ensureFilePanel(page) {
  await page.waitForFunction(
    () => !!document.querySelector('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]'),
    { timeout: 10000 });
  const collapsed = await page.evaluate(() => {
    const s = document.querySelector('.dock-acc-section[data-acc="directory"]');
    return !!s && s.classList.contains('collapsed');
  });
  if (collapsed) {
    await page.click('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]');
  }
  await H.filePanelReady(page);
}

/** 双击文件面板里那一行，等**指定那一窗**显形。
 *  host 传 'office' 或 'modal'：这一条判据量的是分派本身，所以等的是"这一窗 active"，
 *  而不是先等任意一窗再回头看是哪一窗——那样"A 窗没开"会变成"B 窗等超时"，
 *  报告就把一条分派错读成一次读侧超时。 */
async function dblclickHost(page, fileName, host) {
  await ensureFilePanel(page);
  await H.ctxFilePanel(page, 'reload');
  await page.waitForFunction(
    (n) => Array.from(document.querySelectorAll('#fileList li.file-item .fname span'))
      .some((s) => (s.textContent || '').trim() === n),
    fileName, { timeout: 10000 });
  const id = host === 'office' ? 'officeView' : 'fileModal';
  await page.locator('#fileList li.file-item', { hasText: fileName }).first().dblclick();
  await page.waitForFunction((i) => document.getElementById(i).classList.contains('active'),
    id, { timeout: 20000 });
}

/** 双击某个文件名，等办公窗显形。
 *  等的是"这一形该长出纸面"而不是"有没有节点"：读侧坏掉时报超时，报告就指着读侧那半，
 *  不会让后面每条都红在"读不到元素"上。 */
async function openOffice(page, fileName, paperSel) {
  await dblclickHost(page, fileName, 'office');
  await page.waitForFunction((sel) => {
    const p = document.getElementById('ofPaper');
    return !!p && !!p.querySelector(sel);
  }, paperSel, { timeout: 20000 });
}

/** 关掉此刻活着的那一窗（办公窗或文件弹窗）。 */
async function closeAny(page) {
  const which = await page.evaluate(() => {
    if (document.getElementById('officeView').classList.contains('active')) return 'ofClose';
    if (document.getElementById('fileModal').classList.contains('active')) return 'fmClose';
    return null;
  });
  if (!which) return;
  await page.click('#' + which);
  await page.waitForFunction(() => {
    const w = document.getElementById('officeView');
    const m = document.getElementById('fileModal');
    return !w.classList.contains('active') && !m.classList.contains('active');
  }, { timeout: 10000 });
}

/** 换一份文件：先关这一窗，再回文件面板双击下一份。 */
async function closeOffice(page) {
  await page.click('#ofClose');
  await page.waitForFunction(() => !document.getElementById('officeView').classList.contains('active'),
    { timeout: 10000 });
}

/** 等左边那一栏画完：docx 的名单是 08e 在"排完页之后"才交的（layoutDocPages 里等 fonts.ready
 *  与两帧），而 xlsx/pptx 是画完单位同拍就交——所以"纸面选择子有了"对后两形够用、对 docx 不够。
 *  等的是"那一栏里有东西"（条目或那句 empty），不是等一个我猜的毫秒数。 */
async function waitRail(page, ms) {
  await page.waitForFunction(() => {
    const b = document.getElementById('ofOutlineBody');
    return !!b && b.children.length > 0;
  }, { timeout: ms || 15000 });
}

/** 点 ribbon 上某一页（按页签名，不按第几枚——名单顺序是产品自己的读数，位置会漂）。 */
async function clickTab(page, name) {
  await page.evaluate((n) => {
    const b = Array.from(document.querySelectorAll('#ofRibbonTabs button'))
      .find((x) => (x.textContent || '').trim() === n);
    if (b) b.click();
  }, name);
  await page.waitForTimeout(320);
}

/** 逐页走一遍当前这一形的功能区，钉住"每一页恰有一样在屏上"这条不变量。
 *  正当形状两种，恰居其一：看得见的那一排里有真东西（带后端字段名门牌的控件／一格读数／
 *  一枚按得动且有字的钮），或者那句点名做不到的说明。空灰带与假旋钮都不合格。
 *  这一条是**三形通用**的尺：另两形今天只有"改一格 / 改一段"那一条定点通道，
 *  所以它们每一页都必须要么真按得动、要么说得出做不到的那半。
 *  页签名单从页签条现读，测试里不抄第二份——抄的那份与 15b 那张表分叉时，这一条会静默少走几页。
 *  尺子是看得见的那一排，不是 DOM 里存不存在：换页只翻根上的类，上一页造出来的控件仍留在
 *  #ofTabCtl 里只是藏着，数节点会把藏着的一排当成真控件。 */
async function auditTabHonesty(page, results, label, tag) {
  const names = await page.evaluate(() =>
    Array.from(document.querySelectorAll('#ofRibbonTabs button'))
      .map((b) => (b.textContent || '').trim()).filter((t) => t.length > 0));
  H.check(results, `${tag} ${label} 的页签条一枚都不空（名单现读自页面，抄不到就是这一栏没画）`,
    names.length >= 4, JSON.stringify(names));
  for (const name of names) {
    await clickTab(page, name);
    const per = await page.evaluate(() => {
      const shown = (el) => !!el && el.offsetParent !== null && !el.hidden;
      const ctl = document.getElementById('ofTabCtl');
      const body = document.getElementById('ofRibbonBody');
      const note = document.getElementById('ofTabNote');
      // 读数行有自己的那一格（#ofEcho，15b 的 officeEchoRefresh 只往这里画），
      // 与这一页现造的控件行 #ofTabCtl 是两处——只数后者的话，xlsx 点着一格的那一排读数
      // 会被看成"什么都没有"（第一次跑就是这么红的，别把它读成空灰带）。
      const echoBox = document.getElementById('ofEcho');
      // 看得见的这一排里有几样东西：带后端字段名门牌的控件（data-of-key＝15e 的节字段、
      // data-of-def＝15g 的文档默认值、data-fmt-key＝08f 共用工具栏的直接格式）、
      // 一格读数、或一枚按得动且有字的钮（另两形的视图开关与放映入口就是这第三种——
      // 它们不发后端字段，效果由 F 组与缩放那几条分别证明，这里只钉"不许亮一排空东西"）。
      const count = (el) => {
        if (!shown(el)) return 0;
        const gate = el.querySelectorAll('[data-fmt-key],[data-of-key],[data-of-def]').length;
        const echo = el.querySelectorAll('.of-echo-item').length;
        let named = 0;
        const btns = el.querySelectorAll('button,input,select');
        for (let i = 0; i < btns.length; i++) {
          const t = (btns[i].textContent || '').trim();
          if (t.length > 0 || btns[i].value) named++;
        }
        return gate + echo + named;
      };
      const echoCells = shown(echoBox) ? echoBox.querySelectorAll('.of-echo-item') : [];
      let echoFilled = 0;
      for (let i = 0; i < echoCells.length; i++) {
        const v = (echoCells[i].querySelector('.of-echo-v') || {}).textContent || '';
        if (v.trim() && v.trim() !== '—') echoFilled++;
      }
      return {
        ctlItems: count(ctl) + echoFilled,
        barItems: count(body),
        echoCells: echoCells.length,
        echoFilled,
        noteShown: shown(note) && (note.textContent || '').trim().length > 0,
        noteText: note ? (note.textContent || '').trim() : '',
        ctlShown: shown(ctl),
      };
    });
    const hasRow = per.ctlItems > 0 || per.barItems > 0;
    const kinds = [hasRow, per.noteShown].filter(Boolean).length;
    H.check(results, `${tag} ${label} 第 ${name} 页：看得见的那一排或者那句说明，两样里恰有一样在屏上`,
      kinds === 1, JSON.stringify(per));
    if (per.noteShown) {
      H.check(results, `${tag} ${label} 第 ${name} 页那句说明点名了做不到的东西（不许空着糊过去）`,
        per.noteText.length >= 6, per.noteText);
      H.check(results, `${tag} ${label} 第 ${name} 页说明亮着时，那一排控件确实收着（藏着的不算，但绝不能再亮一排）`,
        per.ctlItems === 0 && per.barItems === 0, JSON.stringify(per));
    }
    if (per.echoCells > 0) {
      H.check(results, `${tag} ${label} 第 ${name} 页那一排读数量得出至少两格真值（整排都是破折号就是空灰带）`,
        per.echoFilled >= 2, JSON.stringify(per));
    }
  }
}

/** 版式重画完没有：状态栏那句读数从"正在…"换成真数，是这一窗唯一一条"重排结束"的可见信号。 */
async function waitRelayout(page, ms) {
  await page.waitForFunction(() => {
    const t = (document.getElementById('ofStatusPage') || {}).textContent || '';
    return !/正在/.test(t);
  }, { timeout: ms || 15000 });
}

/** 从测试这一侧重新读一次版式（走后端那条 GET，不经任何前端缓存），拿回来比对。 */
async function relayout(page, fileName) {
  return page.evaluate(async (args) => {
    const r = await fetch(args.base + '/api/ai/workers/' + args.wid + '/files/doc-layout?path='
      + encodeURIComponent(args.name), { headers: { 'X-Worker-Id': args.wid } });
    const j = await r.json();
    return j && j.data ? j.data : j;
  }, { base: BASE, wid: WID, name: fileName });
}

(async () => {
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ══ A 分派与"老预览那一路对三形一个字都不剩" ══
    // 三条都不问函数（分片内部不是 window 全局，问了就是 ReferenceError），只双击、只看哪一窗开。
    await openOffice(page, FX.XLSM_NAME, 'section.ws-sheet');
    const xlsm = await page.evaluate(() => ({
      winOn: document.getElementById('officeView').classList.contains('active'),
      modalOn: document.getElementById('fileModal').classList.contains('active'),
      sheets: document.querySelectorAll('#ofPaper section.ws-sheet').length,
    }));
    H.check(results, 'A1 双击 .xlsm（Excel 族的另一后缀）进的是办公窗，且网格画得出',
      xlsm.winOn === true && xlsm.sheets >= 1, JSON.stringify(xlsm));
    H.check(results, 'A1 那一路的正文弹窗一次都没显形（三形不再经过文件弹窗那一格）',
      xlsm.modalOn === false, JSON.stringify(xlsm));
    await closeAny(page);

    await dblclickHost(page, FX.PLAIN_NAME, 'modal');
    const plain = await page.evaluate(() => ({
      modalOn: document.getElementById('fileModal').classList.contains('active'),
      winOn: document.getElementById('officeView').classList.contains('active'),
      layoutTabShown: (() => {
        const t = document.getElementById('fmTabLayout');
        return !!t && t.style.display !== 'none';
      })(),
      officePaperChildren: (document.getElementById('ofPaper') || { childElementCount: -1 }).childElementCount,
    }));
    H.check(results, 'A2 不属于三形的一份文本仍落进文件弹窗（办公窗没有把别的形状全吞掉）',
      plain.modalOn === true && plain.winOn === false, JSON.stringify(plain));
    H.check(results, 'A2 办公窗那张纸面此刻一次都没被画过（#ofPaper 空着，只有开过才该有节点）',
      plain.officePaperChildren === 0, JSON.stringify(plain));
    await closeAny(page);

    await openOffice(page, FX.DOCX_NAME, '.wp-sec');
    const routed = await page.evaluate(() => ({
      winOn: document.getElementById('officeView').classList.contains('active'),
      modalOn: document.getElementById('fileModal').classList.contains('active'),
      modalPaperChildren: (document.getElementById('fmFormatPaper') || { childElementCount: -1 }).childElementCount,
      modalLayoutTabShown: (() => {
        const t = document.getElementById('fmTabLayout');
        return !!t && t.offsetParent !== null;
      })(),
      officeSections: document.querySelectorAll('#ofPaper .wp-sec').length,
    }));
    H.check(results, 'A3 双击 docx 开的是办公窗，文件弹窗一次都没显形（老预览那条路走不到）',
      routed.winOn === true && routed.modalOn === false, JSON.stringify(routed));
    H.check(results, 'A3 老预览那格的纸面一个节点都没被画过（#fmFormatPaper 仍空，页签也没露）',
      routed.modalPaperChildren === 0 && routed.modalLayoutTabShown === false,
      JSON.stringify({ c: routed.modalPaperChildren, tab: routed.modalLayoutTabShown }));
    H.check(results, 'A4 三形的节画在办公窗那张纸面里（#ofPaper 有节 =  machinery 挂在办公面上）',
      routed.officeSections >= 1, JSON.stringify(routed));

    // ══ B 窗口骨架 ══
    const tabs = await page.evaluate(() => Array.from(document.querySelectorAll('#ofRibbonTabs button'))
      .map((b) => (b.textContent || '').trim()));
    H.check(results, 'B1 Word 那八页按 15b 那张表逐枚露出，没有给别形挂页',
      JSON.stringify(tabs) === JSON.stringify(DOCX_TABS), JSON.stringify(tabs));
    const docxChrome = await page.evaluate(() => ({
      formulaHidden: document.getElementById('ofFormula').hidden,
      sheetHidden: document.getElementById('ofSheetBar').hidden,
      outlineShown: document.getElementById('ofOutline').offsetParent !== null,
      zoom: (document.getElementById('ofZoomVal') || {}).textContent,
      words: (document.getElementById('ofStatusWords') || {}).textContent,
    }));
    // 大纲那两行在这里先量一次：G 组量的是"看过 pptx 再换回 docx"，两处分开才能断出
    // 是"办公窗里 docx 的大栏从来没画过"还是"换形之后没重挂"。
    await waitRail(page);
    const railFirst = await page.evaluate(() => ({
      items: document.querySelectorAll('#ofOutlineBody .fm-outline-item').length,
      any: document.querySelectorAll('#ofOutlineBody > *').length,
      paperHeadings: document.querySelectorAll('#ofPaper p[data-outline]').length,
      emptySaid: (document.querySelector('#ofOutlineBody .fm-outline-empty') || {}).textContent || '',
    }));
    H.check(results, 'B3 第一次开 docx：纸面里两枚标题就有一栏里两行（大纲不是空带）',
      railFirst.items === 2, JSON.stringify(railFirst));
    H.check(results, 'B2 docx 这一形里公式栏与表签条都藏着（那是 xlsx 独有的两条横栏）',
      docxChrome.formulaHidden === true && docxChrome.sheetHidden === true,
      JSON.stringify(docxChrome));
    H.check(results, 'B5 缩放读数开局是 100%（不是还没算的占位）',
      docxChrome.zoom === '100%', String(docxChrome.zoom));
    // 字数那一句是**挂完纸面之后另起一拍**算的（fmNavCountWords 数的是纸面上的行），
    // 所以刚等到 .wp-sec 就采会读到复位值 '—'——那是时序，不是产品没数。等到它换成读数为止，
    // 熬不过这一拍才判红（判红的话报告里那句读数就是真相，不会把我自己的 race 说成缺陷）。
    await page.waitForFunction(() => {
      const t = (document.getElementById('ofStatusWords') || {}).textContent || '';
      return t !== '—' && /\d/.test(t);
    }, { timeout: 10000 }).catch(() => { /* 由下面的判据报红 */ });
    const wordsText = await page.evaluate(() => (document.getElementById('ofStatusWords') || {}).textContent);
    H.check(results, 'B6 状态栏字数已换成真读数（还写着破折号就是 08g 那一路没跑起来）',
      /\d/.test(String(wordsText)), String(wordsText));

    // ══ H 字数：与夹具 spec 现算的那一个数比（放在任何写侧之前，改了正文就不比了） ══
    const expectWords = FX.officeExpectedWords(FX.DOCX_PARAS);
    const gotWords = parseInt(String(wordsText || '').replace(/[^0-9]/g, ''), 10);
    H.check(results, `H 字数读数＝夹具里四段按"中日韩逐字 + 其余非空白串各一"现算的 ${expectWords} 字`,
      gotWords === expectWords, JSON.stringify({ got: gotWords, want: expectWords, text: wordsText }));

    // ══ C 每一页都不许画假旋钮（Word 那八页；尺子与另两形共用同一个审计器）══
    await auditTabHonesty(page, results, 'Word', 'C');

    // ══ D docx 写侧闭环：设计页改默认字号 ══
    await clickTab(page, '设计');
    const defBefore = await relayout(page, FX.DOCX_NAME);
    const sizeChanged = await page.evaluate(() => {
      const sel = document.querySelector('#ofTabCtl select[data-of-def="size_pt"]');
      if (!sel) return 'no-select';
      const target = Array.from(sel.options).find((o) => /12/.test(o.value))
        || Array.from(sel.options).find((o) => o.value !== sel.value);
      if (!target) return 'no-option';
      sel.value = target.value;
      sel.dispatchEvent(new Event('change', { bubbles: true }));
      return target.value;
    });
    let defAfter = null;
    try {
      await page.waitForTimeout(1200);
      await waitRelayout(page, 15000);
      defAfter = await relayout(page, FX.DOCX_NAME);
    } catch (e) { /* 下面的判据会把它报成红 */ }
    H.check(results, 'D1 设计页改文档默认字号：选完控件不报错，且版式重排落定',
      /^[0-9.]+$/.test(String(sizeChanged)) && !!defAfter,
      JSON.stringify({ sizeChanged, after: !!defAfter }));
    H.check(results, 'D1 重新读一遍：文件里 w:docDefaults 的默认字号就是刚选的那一档',
      !!defAfter && defAfter.defaults && Math.abs(Number(defAfter.defaults.size_pt) - Number(sizeChanged)) < 0.01,
      JSON.stringify({ want: sizeChanged, got: defAfter && defAfter.defaults && defAfter.defaults.size_pt,
        before: defBefore && defBefore.defaults && defBefore.defaults.size_pt }));

    // ══ D2 布局页改纸张方向 ══
    await clickTab(page, '布局');
    const landSet = await page.evaluate(() => {
      const sel = document.querySelector('#ofTabCtl select[data-of-key="landscape"]');
      if (!sel) return 'no-select';
      sel.value = 'true';
      sel.dispatchEvent(new Event('change', { bubbles: true }));
      return 'true';
    });
    let pageAfter = null;
    try {
      await page.waitForTimeout(1200);
      await waitRelayout(page, 15000);
      pageAfter = await relayout(page, FX.DOCX_NAME);
    } catch (e) { /* 由判据报红 */ }
    const landEcho = pageAfter && pageAfter.pages && pageAfter.pages[0] && pageAfter.pages[0].landscape;
    H.check(results, 'D2 布局页把这一节改成横向：重新读一遍，pages[0].landscape 就是 true',
      landSet === 'true' && landEcho === true,
      JSON.stringify({ set: landSet, echo: landEcho, keys: pageAfter && pageAfter.pages && Object.keys(pageAfter.pages[0] || {}) }));

    // ══ T docx 主题字体：样式表两层各写一枚记号，解出来的面名要一路走到纸上 ══
    // 这一组量的是**读侧那一条链的落地**，与 Go 侧那八条单测的分工是：
    //   · 单测钉「记号怎么变成名字」（取层次序、只看前缀、扫包回退、EA 不接、hint 顶上、写侧不污染）；
    //   · 这一组钉「变出来的名字有没有进真包、有没有进 HTTP 那份读数、有没有画进真浏览器」。
    // 少了这一组，"impl 里解开了但 handler 递的是另一份"、"递到了但前端那一框没填"两种坏法全绿。
    await closeOffice(page);
    await openOffice(page, FX.THEME_NAME, '.wp-sec');
    const themeLayout = await relayout(page, FX.THEME_NAME);
    const themePaper = await page.evaluate(() => ({
      paras: Array.from(document.querySelectorAll('#ofPaper .wp-sec p')).map((p) => ({
        text: (p.textContent || '').trim().slice(0, 10),
        ff: Array.from(p.querySelectorAll('span[style]'))
          .map((sp) => sp.style.getPropertyValue('font-family')).filter(Boolean).join(' | '),
      })),
    }));
    const tPara = (want) => themePaper.paras.find((x) => (x.text || '').indexOf(want) === 0) || null;
    const majorPara = tPara('主题章标题');
    const minorPara = tPara('这一段吃默认值');
    H.check(results, 'T1 挂了命名样式那枚 majorHAnsi 的标题，纸面 font-family 就是主题的大标题面 ' + FX.THEME_FACES.major,
      !!majorPara && majorPara.ff.indexOf(FX.THEME_FACES.major) >= 0,
      JSON.stringify({ majorPara, paras: themePaper.paras }));
    H.check(results, 'T2 什么都没挂、只吃 w:docDefaults 那枚 minorHAnsi 的正文，纸面 font-family 就是主题的正文面 ' + FX.THEME_FACES.minor,
      !!minorPara && minorPara.ff.indexOf(FX.THEME_FACES.minor) >= 0,
      JSON.stringify({ minorPara, paras: themePaper.paras }));
    // 两层各钉一次是这一组的全部理由：只钉 docDefaults 时「命名样式那一层没接主题」照旧全绿，
    // 而那种坏法在屏幕上就是"标题跟正文一个字体"——中文模板最常见的正是标题吃 major 那一枚。
    const tDefaults = themeLayout && themeLayout.defaults ? themeLayout.defaults : null;
    H.check(results, 'T3 重新读一遍版式：defaults.font 递回来的是解出来的面名（不是记号 minorHAnsi，也不是空）',
      !!tDefaults && tDefaults.font === FX.THEME_FACES.minor,
      JSON.stringify({ defaults: tDefaults }));
    await clickTab(page, '设计');
    const tBox = await page.evaluate(() => {
      const i = document.querySelector('input[data-of-def="font"]');
      return i ? i.value : null;
    });
    H.check(results, 'T4 设计页「默认西文字体」那一框填的也是解出来的面名（读数到了 JSON 却没进控件，用户看不见）',
      tBox === FX.THEME_FACES.minor, JSON.stringify({ box: tBox, want: FX.THEME_FACES.minor }));

    // 反向对照：共用那一份既没有 theme part 也没有记号。这一条钉的是「解不出就不编」——
    // 哪天有人给主题加一条"读不到就落 Calibri"的兜底，单测里那份夹具没有 docDefaults，抓不住；
    // 这一条在真浏览器里抓住：纸面不许长出 E2E 面孔，defaults.font 也不许凭空出现。
    await closeOffice(page);
    await openOffice(page, FX.DOCX_NAME, '.wp-sec');
    const plainTheme = await relayout(page, FX.DOCX_NAME);
    const plainPaper = await page.evaluate(() => (document.getElementById('ofPaper') || {}).innerHTML || '');
    const plainBox = await page.evaluate(() => {
      const i = document.querySelector('input[data-of-def="font"]');
      return i ? i.value : null;
    });
    H.check(results, 'T5 没有主题的那一份照旧：纸面上一次都没出现主题面名，defaults.font 缺席，' +
      '而那一框要么没画要么空着（判据按这两取值给，缺省名不许编）',
      plainPaper.indexOf('E2E ') < 0 && !(plainTheme && plainTheme.defaults && plainTheme.defaults.font)
      && (!plainBox || plainBox === ''),
      JSON.stringify({ font: plainTheme && plainTheme.defaults && plainTheme.defaults.font, box: plainBox,
        hasE2E: plainPaper.indexOf('E2E ') >= 0 }));

    // ══ S docx 底纹（w:shd）：段／run／表格格三处的实色要一路画到真纸面上 ══
    // 分工与 T 组同一形状：Go 那七条单测钉「色号进不进读数、进不进 HTML 那段字符串」，
    // 这一组钉「HTML 里那一条 background-color 在真浏览器的**计算样式**里真的生效了」。
    // 纸面是 innerHTML 挂进自有节点的：皮里只要有一条带 !important 的底色规则，
    // 单测与 HTML 子串判据照旧全绿，屏幕上却什么都没有——那种坏法只有量计算值看得见。
    // 三枚色号由夹具那一份现取（FX.SHADE_*），不在这里复述。
    await closeOffice(page);
    await openOffice(page, FX.SHADE_NAME, '.wp-sec');
    const shadeWant = {
      para: FX.SHADE_PARA,
      run: FX.SHADE_RUN.runs[0],
      cell: FX.SHADE_TABLE.rows[0][0],
      plainCell: FX.SHADE_TABLE.rows[0][1],
      pattern: FX.SHADE_PATTERN,
      auto: FX.SHADE_AUTO,
    };
    // #RRGGBB → 计算样式的字面形状（CSSOM 序列化带空格，比较前把空白抹掉）。
    const hexToRgb = (hex) => 'rgb(' + [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16)).join(',') + ')';
    const shadeGot = await page.evaluate((want) => {
      const norm = (s) => String(s || '').replace(/\s+/g, '');
      const bgOf = (el) => (el ? norm(getComputedStyle(el).backgroundColor) : null);
      const first = (list, t) => list.filter((x) => (x.textContent || '').trim().indexOf(t) === 0)[0] || null;
      const paras = Array.from(document.querySelectorAll('#ofPaper .wp-sec p'));
      const tds = Array.from(document.querySelectorAll('#ofPaper .wp-sec td'));
      const runPara = first(paras, want.run.text);
      return {
        counts: { paras: paras.length, tds: tds.length },
        found: { para: !!first(paras, want.para.text), run: !!runPara,
                 cell: !!first(tds, want.cell.text), plain: !!first(tds, want.plainCell.text) },
        paraBg: bgOf(first(paras, want.para.text)),
        runBg: bgOf(runPara ? runPara.querySelector('span[style]') : null),
        cellBg: bgOf(first(tds, want.cell.text)),
        plainBg: bgOf(first(tds, want.plainCell.text)),
        patternBg: bgOf(first(paras, want.pattern.text)),
        autoBg: bgOf(first(paras, want.auto.text)),
      };
    }, shadeWant);
    H.check(results, 'S1 夹具那四处（段／run／两格）都在纸上，缺一处下面的底色判据就是空转',
      shadeGot.counts.tds === 2 && shadeGot.found.para && shadeGot.found.run
      && shadeGot.found.cell && shadeGot.found.plain,
      JSON.stringify(shadeGot));
    H.check(results, 'S2 段落自己写的 w:shd 计算出来就是那枚实色 ' + FX.SHADE_PARA.shade,
      shadeGot.paraBg === hexToRgb(FX.SHADE_PARA.shade), JSON.stringify({ got: shadeGot.paraBg }));
    H.check(results, 'S3 run 自己写的 w:shd 计算出来就是那枚实色 ' + FX.SHADE_RUN.runs[0].shade +
      '（字底纹住在 span 上，段上那一条盖不住它）',
      shadeGot.runBg === hexToRgb(FX.SHADE_RUN.runs[0].shade), JSON.stringify({ got: shadeGot.runBg }));
    H.check(results, 'S4 表格格写的 w:shd 计算出来就是那枚实色 ' + FX.SHADE_TABLE.rows[0][0].shade +
      '——中文模板最常见的一枚底纹正是表头那一格',
      shadeGot.cellBg === hexToRgb(FX.SHADE_TABLE.rows[0][0].shade), JSON.stringify({ got: shadeGot.cellBg }));
    // 反向对照两枚，各钉一条不同的坏法：
    //   S5 钉「没写底纹的格子不许凭空长底色」（发射器被改成无条件 add 就红）；
    //   S6~S7 钉「图案档与 auto 不许冒充实色」（把 w:val 一并忽略的改动会画出一整块实心，
    //   看着像更准了，实际是替作者改了版式——CSS 的 background-color 只能表达实心）。
    H.check(results, 'S5 同一行里没写底纹的那一格仍然是透明底（不许把邻格的色漏过来）',
      shadeGot.plainBg === 'rgba(0,0,0,0)', JSON.stringify({ got: shadeGot.plainBg }));
    H.check(results, 'S6 图案档（w:val="pct25"）不画成一整块实心 ' + FX.SHADE_PATTERN.shade,
      shadeGot.patternBg !== hexToRgb(FX.SHADE_PATTERN.shade), JSON.stringify({ got: shadeGot.patternBg }));
    // auto 那一档连"实心"都无从比较（文件里根本没有色号），所以判据只能量「到底画没画」：
    // 计算样式必须是透明底。写成「不等于某枚色」的那一条判据在这档上是空话。
    H.check(results, 'S7 w:fill="auto" 整条不画（那是 Word 自己的配色算法，我们算不出同一枚色）',
      shadeGot.autoBg === 'rgba(0,0,0,0)', JSON.stringify({ got: shadeGot.autoBg }));

    // ══ U docx 列表编号（w:numPr + word/numbering.xml）：标记要真的坐在正文之前，段要真的被推位 ══
    // 分工与 T/S 两组同一形状：Go 那二十一读侧用例钉「这一套数数得对不对、缺口报不报」，
    // 这一组钉「纸面上有没有那枚字，以及段有没有落到 w:ind 写的那个位置」。
    // 只有真浏览器看得见的一族坏法：读数算出了标记、emission 侧却接错了地方——
    // Go 那边「HTML 里含不含这串」的判据照旧全绿，屏幕上列表仍是一片空白（标记被拼到段末、
    // 或整段被 <span> 包了一层没挂出来）。另一族是样式皮里冒出一条 .wp-num{display:none}
    // 或 .wp-sec p{margin-left:0!important}：内联读数被作者侧的规则盖掉，只有计算样式量得出来，
    // 与 S 组那把尺子同一族（所以这里一律量 getComputedStyle，不量 style 属性）。
    await closeOffice(page);
    await openOffice(page, FX.NUM_NAME, '.wp-sec');
    // 期望值全部现算，这一片不复述任何数：
    //   · 标记那十一枚 = 夹具导出的 NUM_MARKERS（由独立 oracle 现量，复算命令在那一串的头注释里）；
    //   · 缩进 = 当枚 w:lvl 的 w:ind 现推。twips→px 只有 96/1440 这一条换算（720→48px、360→24px），
    //     而 Go 那边发的是 pt（36pt/18pt），浏览器换算同为 /72*96，两币制落到屏幕上同一个 px，
    //     所以判据按 px 比——这也是「量计算值」比「读内联串」多钉住的一层（皮的规则也在里面生效）。
    const numWant = (() => {
      const abs = {};
      FX.NUM_DEFS.abstracts.forEach((a) => { abs[String(a.id)] = a.levels; });
      const inst = {};
      FX.NUM_DEFS.nums.forEach((n) => { inst[String(n.id)] = n; });
      return FX.NUM_PARAS.map((p) => {
        if (!p.num || String(p.num.numId) === '0') return null;
        const lvl = abs[String(inst[String(p.num.numId)].abstractId)][p.num.ilvl || 0];
        return {
          leftPx: (lvl.indLeft === undefined ? 0 : lvl.indLeft) / 15,
          hangPx: (lvl.indHanging === undefined ? 0 : lvl.indHanging) / 15,
          hasInd: lvl.indLeft !== undefined,
          suff: lvl.suff || 'tab',
          lvlText: lvl.lvlText,
        };
      });
    })();
    const numGot = await page.evaluate(() => {
      const paras = Array.from(document.querySelectorAll('#ofPaper .wp-sec p'));
      return {
        spans: document.querySelectorAll('#ofPaper .wp-sec .wp-num').length,
        rows: paras.map((p) => {
          const cs = getComputedStyle(p);
          const mk = p.querySelector(':scope > .wp-num');
          const mcs = mk ? getComputedStyle(mk) : null;
          // 正文那一串按「跳过 .wp-num 子节点」再拼——与 08g 的 fmNavTextOf 同一条规则，
          // 于是「段的字」与「标记」是两枚各自可点名的读数，不会互相冒充。
          const body = Array.from(p.childNodes)
            .filter((c) => !(c.nodeType === 1 && c.classList && c.classList.contains('wp-num')))
            .map((c) => c.textContent || '').join('');
          return {
            body,
            marker: mk ? String(mk.textContent) : null,
            display: mcs ? mcs.display : null,
            width: mcs ? mcs.width : null,
            inline: mk ? (mk.getAttribute('style') || '') : null,
            marginLeft: cs.marginLeft,
            textIndent: cs.textIndent,
          };
        }),
      };
    });
    // 位置类判据的退化守卫（老规矩）：夹具的十三条段与十一枚标记必须先对上，
    // 否则下面每一格都会「什么都不比」而全绿。
    const numberedIdx = numWant.map((w, i) => (w ? i : -1)).filter((i) => i >= 0);
    H.check(results, 'U1 夹具十三条段全在纸上、其中十一段真有标记，且纸面 .wp-num 的枚数与 golden 串等长' +
      '（对不上就是夹具退化或标记整族没画，后面的逐枚判据全不成立）',
      numGot.rows.length === FX.NUM_PARAS.length
      && numberedIdx.length === FX.NUM_MARKERS.length && numGot.spans === FX.NUM_MARKERS.length,
      JSON.stringify({ rows: numGot.rows.length, wantRows: FX.NUM_PARAS.length,
        numbered: numberedIdx.length, wantMarks: FX.NUM_MARKERS.length, spans: numGot.spans }));
    H.check(results, 'U2 纸面上那十一枚标记按文档顺序逐枚＝夹具的 golden 串（含 a) 那枚字母档、' +
      '• 那枚字面圆点、5./6. 那两枚被 startOverride 改过起点的）',
      JSON.stringify(numberedIdx.map((i) => String(numGot.rows[i].marker || '').replace(/\s+$/, '')))
      === JSON.stringify(FX.NUM_MARKERS),
      JSON.stringify({ got: numberedIdx.map((i) => numGot.rows[i].marker), want: FX.NUM_MARKERS }));
    const indentBad = numberedIdx.filter((i) => {
      const w = numWant[i], r = numGot.rows[i];
      if (!w.hasInd) return false;
      return r.marginLeft !== w.leftPx + 'px' || r.textIndent !== '-' + w.hangPx + 'px';
    }).map((i) => ({ i, want: { ml: numWant[i].leftPx + 'px', ti: '-' + numWant[i].hangPx + 'px' },
      got: { ml: numGot.rows[i].marginLeft, ti: numGot.rows[i].textIndent } }));
    H.check(results, 'U3 三枚层级的段被推到 w:ind 写的位置：margin-left 逐枚＝当级 w:left（48/96/144px），' +
      'text-indent 逐枚＝负的 w:hanging（-24px）——缩进只能逐枚现读，常量在这儿会错位',
      indentBad.length === 0, JSON.stringify({ checked: numberedIdx.filter((i) => numWant[i].hasInd).length, bad: indentBad }));
    const unnumIdx = numWant.map((w, i) => (w ? -1 : i)).filter((i) => i >= 0);
    H.check(results, 'U4 反向对照两段：numId=0 那一行（§17.3.1.14 的「取消编号」，不是指向一枚叫 0 的列表）' +
      '与没挂 numPr 那一行，纸上都没有 .wp-num，正文一个字不少',
      unnumIdx.length === 2 && unnumIdx.every((i) => numGot.rows[i].marker === null
        && numGot.rows[i].body === FX.NUM_PARAS[i].text),
      JSON.stringify({ unnum: unnumIdx.map((i) => ({ i, marker: numGot.rows[i].marker, body: numGot.rows[i].body })) }));
    // startOverride 那一枚单独点名：U2 那一条只看整串，改坏 override 的读取（比如把 w:num 那一层的
    // 覆盖丢掉、退回 w:start=1）会让这一串的第 7/8 枚变成 1./2.，U2 红而说不出凶手，这一格点名。
    const ovNum = FX.NUM_DEFS.nums.filter((n) => Array.isArray(n.overrides) && n.overrides.length)[0];
    const ovLvl = FX.NUM_DEFS.abstracts.filter((a) => String(a.id) === String(ovNum.abstractId))[0]
      .levels[ovNum.overrides[0].ilvl || 0];
    const ovStart = ovNum.overrides[0].start;
    // 那一枚 w:lvl 没写 w:start，而缺省是 ECMA-376 §17.3.2.24 的 1（不是替文件编的数）；
    // 文案里要用的就是这个缺省，所以现算，不许把 undefined 打给用户。
    const ovLvlStart = ovLvl.start === undefined ? 1 : ovLvl.start;
    const ovRows = numberedIdx.filter((i) => String(FX.NUM_PARAS[i].num.numId) === String(ovNum.id));
    H.check(results, 'U5 w:num 那一层的 w:startOverride 真的换了起点：' + ovNum.id + ' 号列表的头两枚是 `' +
      String(ovLvl.lvlText).replace('%1', String(ovStart)) + '` 与 `' +
      String(ovLvl.lvlText).replace('%1', String(ovStart + 1)) + '`（而该级 w:lvl 没写 w:start，缺省 ' + ovLvlStart + '）',
      ovRows.length === 2
      && String(numGot.rows[ovRows[0]].marker || '').replace(/\s+$/, '') === String(ovLvl.lvlText).replace('%1', String(ovStart))
      && String(numGot.rows[ovRows[1]].marker || '').replace(/\s+$/, '') === String(ovLvl.lvlText).replace('%1', String(ovStart + 1)),
      JSON.stringify({ rows: ovRows, got: ovRows.map((i) => numGot.rows[i].marker),
        wantStart: ovStart, lvlText: ovLvl.lvlText, lvlStart: ovLvlStart }));
    // w:suff 的三档在屏幕上是三种形状（口径见 numMarkerHTML 那段）：
    //   tab＋悬挂 → 定宽 inline-block（宽度＝当级 hanging，是文件里写的数而非量出来的）；
    //   space → 行内一枚普通 span，标记尾巴带一颗真空格（white-space:pre 保住它）；
    //   nothing → 普通 span，正文贴着标记；
    //   第四档：tab 而该级没有 w:ind → 标记照出，但**不许**有盒子（那时制表位表没位可落，编宽度就是编数）。
    const suffTab = numGot.rows[numberedIdx.filter((i) => numWant[i].suff === 'tab' && numWant[i].hasInd)[0]];
    const suffSpace = numGot.rows[numberedIdx.filter((i) => numWant[i].suff === 'space')[0]];
    const suffNone = numGot.rows[numberedIdx.filter((i) => numWant[i].suff === 'nothing')[0]];
    const suffBare = numGot.rows[numberedIdx.filter((i) => numWant[i].suff === 'tab' && !numWant[i].hasInd)[0]];
    const hangPxOf = (i) => numWant[i].hangPx;
    const suffRowIdx = (r) => numGot.rows.indexOf(r);
    // 某一行的 golden 标记（有号段才有序号）：纸面行号 → NUM_MARKERS 下标。
    const markOf = (ri) => FX.NUM_MARKERS[numberedIdx.indexOf(ri)];
    H.check(results, 'U6 w:suff 四档各按其形状落地：tab+悬挂那枚是定宽 inline-block（宽＝当级 hanging 换算的 px），' +
      'space 那枚尾部一颗空格且不定宽，nothing 那枚无空格且无 style，tab 无缩进那枚照出但不许长盒子',
      suffTab && suffTab.display === 'inline-block'
      && suffTab.width === hangPxOf(suffRowIdx(suffTab)) + 'px' && /display:inline-block/.test(suffTab.inline)
      && suffSpace && suffSpace.marker === markOf(suffRowIdx(suffSpace)) + ' '
      && suffSpace.display !== 'inline-block' && /white-space:pre/.test(suffSpace.inline)
      && suffNone && suffNone.marker === '1.' && suffNone.inline === ''
      && suffBare && suffBare.marker === '1.' && !/width/.test(suffBare.inline) && suffBare.display === 'inline',
      JSON.stringify({ tab: suffTab, space: suffSpace, nothing: suffNone, bare: suffBare }));
    // 字数：标记不吃进「字数」。这一族与页眉页脚（.wp-hf）、跳位占位（.wp-tab）同一条豁免，
    // 少那一条豁免的话这里会多出一串数——而屏幕上用户看到的就是「字数比 Word 多」。
    await page.waitForFunction(() => {
      const t = (document.getElementById('ofStatusWords') || {}).textContent || '';
      return t !== '—' && /\d/.test(t);
    }, { timeout: 10000 }).catch(() => { /* 由下面的判据报红 */ });
    const numWordsText = await page.evaluate(() => (document.getElementById('ofStatusWords') || {}).textContent);
    const numWordsWant = FX.officeExpectedWords(FX.NUM_PARAS);
    H.check(results, 'U7 状态栏字数＝十三条正文按「中日韩逐字 + 其余非空白串各一」现算的 ' + numWordsWant +
      ' 字，十一枚标记一个都没吃进去',
      parseInt(String(numWordsText || '').replace(/[^0-9]/g, ''), 10) === numWordsWant,
      JSON.stringify({ got: numWordsText, want: numWordsWant }));
    // 大纲那一栏：它挂的文字与纸面正文必须是同一串（不带标记）。
    await waitRail(page);
    const railNum = await page.evaluate(() => Array.from(document.querySelectorAll('#ofOutlineBody .fm-outline-item'))
      .map((n) => (n.textContent || '').replace(/\s+/g, ' ').trim()));
    const headIdx = FX.NUM_PARAS.map((p, i) => (p.level === undefined ? -1 : i)).filter((i) => i >= 0);
    H.check(results, 'U8 大纲那一栏有两行、逐行文字＝那两段的正文而不带标记' +
      '（带标记就成「大纲写 1. 第一行，按第一行去搜命中的是同一段」两把尺子各说一套）',
      railNum.length === headIdx.length
      && headIdx.every((i, k) => railNum[k] === FX.NUM_PARAS[i].text
        && String(numGot.rows[i].marker || '').replace(/\s+$/, '') !== ''
        && railNum[k].indexOf(String(numGot.rows[i].marker || '').trim()) < 0),
      JSON.stringify({ rail: railNum, want: headIdx.map((i) => FX.NUM_PARAS[i].text),
        marks: headIdx.map((i) => numGot.rows[i].marker) }));

    // ══ E xlsx ══
    await closeOffice(page);
    await openOffice(page, FX.XLSX_NAME, '.ws-sheet');
    const xlsxChrome = await page.evaluate(() => ({
      formulaHidden: document.getElementById('ofFormula').hidden,
      sheetHidden: document.getElementById('ofSheetBar').hidden,
      tabs: Array.from(document.querySelectorAll('#ofSheetBar *')).filter((n) => n.children.length === 0)
        .map((n) => (n.textContent || '').trim()).filter(Boolean),
      sheets: document.querySelectorAll('#ofPaper section.ws-sheet').length,
    }));
    // 名单的尺子是**文件里的表清单**：三张就三枚，那张 state=hidden 也在（参考项目
    // session.rs:3243 get_all_sheet_names 就是 0..count 全收，不按可见性筛）。
    const wantSheets = FX.GRID_FIXTURE.map((s) => s.name);
    const hiddenName = (FX.GRID_FIXTURE.filter((s) => s.state === 'hidden')[0] || {}).name || '';
    H.check(results, 'E1 xlsx 这一形里公式栏与表签条同时显形（图上就是那两条横栏）',
      xlsxChrome.formulaHidden === false && xlsxChrome.sheetHidden === false,
      JSON.stringify(xlsxChrome));
    H.check(results, `E1 表签条一枚对文件里的一张表（夹具 ${wantSheets.length} 张，含那张被隐藏的）`,
      xlsxChrome.tabs.length === wantSheets.length && xlsxChrome.sheets === wantSheets.length,
      JSON.stringify({ tabs: xlsxChrome.tabs, sheets: xlsxChrome.sheets, want: wantSheets }));
    // 收了进来就得说清状态：一枚看不出"它在文件里是隐藏的"的页签会让人点了才知道改不动。
    const hiddenTab = xlsxChrome.tabs.find((t) => hiddenName && t.indexOf(hiddenName) === 0);
    H.check(results, 'E2 被隐藏那张的页签在名字后面点名它被隐藏（不许画一枚看不出状态的页签）',
      !!hiddenTab && hiddenTab !== hiddenName && /隐藏/.test(hiddenTab.slice(hiddenName.length)),
      JSON.stringify({ hiddenName, hiddenTab, tabs: xlsxChrome.tabs }));

    const cellEcho = await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      if (!td) return { err: 'no-A2-cell' };
      td.click();
      return {
        text: (td.textContent || '').trim(),
        name: (document.getElementById('ofFormulaName') || {}).textContent,
        value: (document.getElementById('ofFormulaText') || {}).value,
        readonly: (document.getElementById('ofFormulaText') || {}).readOnly,
      };
    });
    await page.waitForTimeout(250);
    const echo2 = await page.evaluate(() => ({
      name: (document.getElementById('ofFormulaName') || {}).textContent,
      value: (document.getElementById('ofFormulaText') || {}).value,
      readonly: (document.getElementById('ofFormulaText') || {}).readOnly,
    }));
    H.check(results, 'E3 点一格：公式栏那格写出它的地址，正文槽填文件里读到的原文',
      echo2.name === 'A2' && echo2.value === cellEcho.text,
      JSON.stringify({ want: cellEcho.text, got: echo2 }));
    H.check(results, 'E3 这一份有引擎、点着一格、是单行——三条闸都过，正文槽放开可打字',
      echo2.readonly === false, JSON.stringify(echo2));

    // 采 before 之前先确认读数停在 100%、且刚才那次改写引起的重排已经落定：
    // 在过渡中途量到的那一格宽度会把比值压低一档（实测 61 对 62.6），那条红量的是时序不是缩放。
    await page.waitForFunction(() => {
      const v = (document.getElementById('ofZoomVal') || {}).textContent || '';
      return v.trim() === '100%' && !!document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
    }, { timeout: 10000 });
    await page.waitForTimeout(400);
    // 等比的尺子要落在**文件里写了死值的那一段几何**上，不能落在文字排版上：
    // 实测同一串 14 个字符的 Range 宽 256 → 310（比值 1.211），因为非整数 zoom 下浏览器把每一枚
    // 字距各自贴到像素，误差随行数累积——那条红量的是排版舍入，不是缩放。
    // 第一行在夹具里写死 30 磅（=40 像素），它跟着 zoom 走 40 → 50 是算数，没有字距可舍。
    const zoomProbe = () => page.evaluate(() => {
      const paper = document.getElementById('ofPaper');
      const layer = paper.querySelector('.fm-doc-pages');
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      const tr = document.querySelector('#ofPaper tr');
      let textW = -1;
      if (td) {
        const rg = document.createRange();
        rg.selectNodeContents(td);
        textW = rg.getBoundingClientRect().width;
      }
      return {
        w: td ? td.getBoundingClientRect().width : -1,
        textW: textW,
        rowH: tr ? tr.getBoundingClientRect().height : -1,
        layerZoom: layer ? parseFloat(getComputedStyle(layer).zoom) : -1,
        varZoom: parseFloat(getComputedStyle(paper).getPropertyValue('--doc-zoom')) || 1,
        label: ((document.getElementById('ofZoomVal') || {}).textContent || '').trim(),
      };
    });
    const zoomBefore = await zoomProbe();
    await page.click('#ofZoomIn');
    await page.waitForTimeout(500);
    const zoomAfter = await zoomProbe();
    // 缩放只写一枚自定义属性（08g 顶部口径③），消费它的是 style.css/23 那一条
    // `.fm-doc-pages { zoom: var(--doc-zoom,1) }`。三处必须同判：状态栏那一串读数、纸面上的
    // --doc-zoom、以及**那一层真按这个倍数画大了**。手抄一个 1.25 在这里不是尺子——
    // 步长是产品自己的 FM_ZOOM_STEPS，改步长时这一条不该跟着红。
    const claimed = Number(zoomAfter.label.replace('%', '')) / 100;
    H.check(results, 'E5 放大一档：状态栏读数与纸面上的 --doc-zoom 是同一个数',
      zoomAfter.label !== zoomBefore.label && near(zoomAfter.varZoom, claimed, 0.001),
      JSON.stringify({ before: zoomBefore, after: zoomAfter }));
    // 尺子不能用格宽，也不能用计算字号：CSS `zoom` 不改计算值（那一句仍是文件里写的 11pt），
    // 而格宽里那两条 1px 边线不跟着放大（实测 78.25 ＝ 1.25×61 ＋ 2）。用行高：它是文件里
    // 写死的长度，除了 zoom 之外没有第二样东西能挪它，textW 与 w 一并报出来供对照。
    // 夹具里第一行若没写死行高（rowH 变 0 或两档相同），这一条自己报红，不许读成"缩放坏了"。
    H.check(results, 'E5 那一档真落到纸上：缩放层按声称的倍数走，文件里写死的行高同倍数变高',
      zoomAfter.layerZoom === claimed
      && zoomBefore.rowH > 0 && zoomAfter.rowH > 0
      && near(zoomAfter.rowH / zoomBefore.rowH, claimed, 0.02),
      JSON.stringify({ before: zoomBefore, after: zoomAfter, claimed }));
    await page.click('#ofZoomVal');
    await page.waitForTimeout(400);

    const wrote = await page.evaluate(async (args) => {
      const t = document.getElementById('ofFormulaText');
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      const old = (td.textContent || '').trim();
      t.focus();
      t.value = '已改写成新值';
      t.dispatchEvent(new Event('input', { bubbles: true }));
      t.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', bubbles: true }));
      await new Promise((r) => setTimeout(r, 1500));
      const fresh = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return { old, now: fresh ? (fresh.textContent || '').trim() : 'gone' };
    }, {});
    H.check(results, 'E4 公式栏改写那一格：回车之后纸面上那格换成新值，旧值一处不剩',
      wrote.now === '已改写成新值' && wrote.now !== wrote.old, JSON.stringify(wrote));

    // ══ X xlsx 数字格式写侧闭环（15h 第三组四枚钮）════════════════════════════
    //   取 C2（夹具里 num=1234 的唯一数值格）。数字格式改的是渲染文本而非 style 属性，
    //   所以判据读 textContent 而不是 style。
    await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      if (td) td.click();
    });
    await page.waitForTimeout(250);
    await clickTab(page, '开始');
    const nfBefore = await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td ? td.textContent.trim() : '';
    });
    H.check(results, 'X0 C2 初始渲染的是文件里的原始数值（1234，没格式化）',
      nfBefore === '1234', JSON.stringify({ text: nfBefore }));
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-nf-1"]');
      if (b) b.click();
    });
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td && td.textContent.includes('1,234');
    }, { timeout: 8000 });
    const nfAfter = await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td ? td.textContent.trim() : '';
    });
    H.check(results, 'X1 按千分位钮后 C2 渲染成 1,234（写侧真的落盘）',
      nfAfter === '1,234', JSON.stringify({ text: nfAfter }));
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-nf-0"]');
      if (b) b.click();
    });
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td && td.textContent.trim() === '1234';
    }, { timeout: 8000 });
    const nfRevert = await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td ? td.textContent.trim() : '';
    });
    H.check(results, 'X2 按常规钮后 C2 回原始 1234（取消＝归零不是没给）',
      nfRevert === '1234', JSON.stringify({ text: nfRevert }));

    //   增减小数位那两枚（X3~X5）判的是「引擎现算的那一串成品码按下去真换出一个样子，且两枚各自
    //   只在该有的时候出现」：X3 看常规格式的 C2 只挂加、不挂减（没有小数位可减），X4 按加之后
    //   纸面多一位而数值仍是 1234、格子上这才挂出减，X5 按减回到 X2 那一串而减又消失。
    //   这一组不抄任何期望码——三位读数（plus/minus/text）全从格子上与纸面上现读，
    //   「减位这一枚在写完加之后才出现」正是「码是落盘重读现算的，不是前端记着刚才那一串」。
    const stepAttrs = await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return { plus: td.getAttribute('data-nf-plus') || '', minus: td.getAttribute('data-nf-minus') || '' };
    });
    H.check(results, 'X3 常规格式的 C2 挂着 data-nf-plus，却没有 data-nf-minus（没有小数位可减，引擎就不挂那枚）',
      stepAttrs.plus !== '' && stepAttrs.minus === '', JSON.stringify(stepAttrs));

    const beforeInc = nfRevert;
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-nf-inc"]');
      if (b) b.click();
    });
    await page.waitForFunction((old) => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td && td.textContent.trim() !== old;
    }, beforeInc, { timeout: 8000 });
    const inc = await page.evaluate((old) => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      const text = td.textContent.trim();
      return { text, num: Number(text.replace(/,/g, '')), minus: td.getAttribute('data-nf-minus') || '', same: text === old };
    }, beforeInc);
    H.check(results, 'X4 按增加小数位：C2 换出一个样子而数值仍是 1234，且这一格现在挂了 data-nf-minus（减位是写完重读现算的）',
      !inc.same && inc.num === 1234 && inc.minus !== '', JSON.stringify(inc));

    // 重画一遍才拿到新码：控件行那三枚读数读的是格子上此刻的 attribute（15h 口径①，没有第二趟回填），
    // 所以这一记点击是「按新落盘的那一串重建减位那枚钮」的证据，不是给按钮续命。
    await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      if (td) td.click();
    });
    await page.waitForTimeout(250);
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-nf-dec"]');
      if (b) b.click();
    });
    await page.waitForFunction((back) => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return td && td.textContent.trim() === back;
    }, beforeInc, { timeout: 8000 });
    const dec = await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="C2"]');
      return { text: td.textContent.trim(), plus: td.getAttribute('data-nf-plus') || '', minus: td.getAttribute('data-nf-minus') || '' };
    });
    H.check(results, 'X5 按减少小数位：C2 回到增加之前那一串读数，而那一枚减又不再挂出（一圈回到起点，两位各在其位）',
      dec.text === beforeInc && dec.plus !== '' && dec.minus === '', JSON.stringify(dec));

    // ══ J Excel 八页逐页审一遍：这一形今天只有"改格子里已有的值"那一条通道，
    //    其余各页要么按得动（视图那一页），要么把做不到说清楚（15b 那张表里的每一句）。
    await auditTabHonesty(page, results, 'Excel', 'J');

    // ══ K xlsx 样式写侧闭环（15h 那一排钮）════════════════════════════════════
    // J 那一条只证"这一排看得见"，这一组证它**按得动且说的是真话**，四条腿各钉一种坏法：
    //   K1 按下态跟着点着那一格走（值在建行当场烘焙，读的是那一格自己的 inline 声明）——
    //       builder 若把某一项写死，这一条先红在"钮与纸面不同判"，而不是红在我抄的期望值上。
    //   K2 按下去真的一趟往返：纸面上那格换了档。重画走的是 doc-layout（08f 那句"文件才是真相，
    //      不做乐观更新"），所以这一条同时钉住"发了请求"与"发完重读"。
    //   K3 字节级：从测试这一侧重新 GET 一次版式，那枚 <td> 的开标签里带着这一档。
    //      K2 只量 DOM，坏在"前端画了新样子但没落盘"时它会跟着一起绿——那一格刷新就没了。
    //   K4 再按一次回原档：取消发的是 bold=false 而不是"没给"（handler 那句"在场 ≠ 非空"）。
    //      这一条是唯一能抓到"取消被写成没给"的腿：那种实现下 K2/K3 照绿，第二次按下去没反应。
    // 取 A2：它没被合并、不在冻结行，是这一形里最单纯的一格。
    await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      if (td) td.click();
    });
    await page.waitForTimeout(250);
    await clickTab(page, '开始');
    // 开标签的切法：<td class="ws-cell" data-ref="A2" ...>，style 就在这一枚里（sheetproc/html.go
    //  那句 fmt.Fprintf 先写 data-ref 再写 style），所以一枚切出来就是"文件里这一格写了什么"。
    const tdOpen = (html, ref) => {
      const m = new RegExp('<td class="ws-cell" data-ref="' + ref + '"[^>]*>').exec(html || '');
      return m ? m[0] : '';
    };
    // 属性的锚子**不带 `(^|;)` 的前界**：style 属性值在文件的开标签里以 `style="` 起头，
    // 要求"串首或分号"会让第一条属性永远匹配不上（实测那条红看着像"没落盘"，
    // 而同一份文件的 K3 明细里明明写着 font-weight:bold——红的是锚子，不是产品）。
    // 属性名之间不会互相包含（font-weight / background 都不是任何另一枚名的子串），所以不必再加界。
    const hasBold = (s) => /font-weight:\s*bold/.test(s || '');

    const k1 = await page.evaluate(() => {
      const win = document.getElementById('officeView');
      const ctl = document.getElementById('ofTabCtl');
      const bold = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-bold"]');
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return {
        homeOn: win.classList.contains('of-home-ctl'),
        ctlShown: !!ctl && ctl.offsetParent !== null && !ctl.hidden,
        found: !!bold,
        on: !!bold && bold.classList.contains('on'),
        inline: !!td && /font-weight:\s*bold/.test(td.getAttribute('style') || ''),
        // 说明那一行这时候必须收起：控件行已经在了，同一页同时说"这是读数"和"这是控件"是两句假话。
        noteShown: (() => { const n = document.getElementById('ofTabNote'); return !!n && n.offsetParent !== null && !n.hidden; })(),
      };
    });
    H.check(results, 'K1 点着一格：「开始」那一页挂的是样式控件行（看得见，且那句只读说明收起）',
      k1.homeOn === true && k1.ctlShown === true && k1.found === true && k1.noteShown === false,
      JSON.stringify(k1));
    H.check(results, 'K1 那枚加粗钮的按下态＝纸面上那一格自己写的档（烘焙的是那一格，不是常量）',
      k1.on === k1.inline, JSON.stringify(k1));

    const styleOf = (ref) => page.evaluate((r) => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="' + r + '"]');
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-bold"]');
      return { style: td ? td.getAttribute('style') : null, on: !!b && b.classList.contains('on') };
    }, ref);
    const boldTagBefore = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-bold"]');
      if (b) b.click();
    });
    // 等的对象是**这一档真的写进那一格**（不是"钮与格子同判"）：后者在改之前也成立
    // （没落盘时两个都是假，`on === inline` 当场为真），于是这条 wait 会立刻返回，
    // 把一次正常的落盘-重画跑成"读早了"的红——判据要等的是变化本身，不是变化前后的同判关系。
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && /font-weight:\s*bold/.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const k2 = await styleOf('A2');
    H.check(results, 'K2 按下加粗：重读重画之后那一格写着 font-weight:bold，那一排的钮跟着变成按下态',
      hasBold(k2.style) === true && k2.on === true,
      JSON.stringify({ before: hasBold(boldTagBefore), after: k2 }));
    const boldTagAfter = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'K3 重新读一遍文件：那枚 <td> 的开标签里真的写了这一档（不是前端画了个样子）',
      hasBold(boldTagAfter) === true, JSON.stringify({ before: boldTagBefore, after: boldTagAfter }));

    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-bold"]');
      if (b) b.click();
    });
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && !/font-weight:\s*bold/.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const k4 = await styleOf('A2');
    const boldTagOff = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'K4 再按一次：那一档从文件的开标签里整条消失（取消发的是 bold=false，不是「没给」）',
      hasBold(boldTagOff) === false && hasBold(boldTagAfter) === true && k4.on === false,
      JSON.stringify({ after: boldTagAfter, off: boldTagOff, dom: k4 }));

    // ══ L 底色那一路的"取消 ≠ 没给"：填一层色、再用「无填充」归零。
    //    这一条与 K4 不同源：K4 走的是开关（bold 是布尔），这一条走的是串（fill 发空串）。
    //    空串如果被 handler 读成"这一项没点名"，症状是"点了无填充，底色还在"，
    //    而 K4 全绿也抓不到——两枚钮在链上发的根本不是同一种值。
    const fillTagStart = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    // 按门牌文字找那一枚，不按第几枚：这一排里有两枚 input.of-st-color（字色在前、底色在后），
    // querySelector 拿到的是**字色**——按序取就把"改底色"这条腿测成了"改字色"，
    // 而两条腿的判据不同源（一条看 color:，一条看 background:），错的那一条会稳定地红在错误的原因上。
    const fillSwatch = () => page.evaluate(() => {
      const wraps = Array.from(document.querySelectorAll('#ofTabCtl .of-ctl-num'));
      const wrap = wraps.find((w) => {
        const k = w.querySelector('.of-ctl-k');
        return k && (k.textContent || '').trim() === '底色';
      });
      const sw = wrap && wrap.querySelector('input.of-st-color');
      if (!sw) return 'no-swatch';
      sw.value = '#ff0000';
      sw.dispatchEvent(new Event('change', { bubbles: true }));
      return 'sent';
    });
    const swatchSet = await fillSwatch();
    H.check(results, 'L1 底色那一枚（按门牌文字定位，不是按第几枚）在屏上、且发得出去',
      swatchSet === 'sent', String(swatchSet));
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && /background:|#ff0000/i.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const fillTagSet = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'L1 底色色块选一个色：文件里那一格开了 background 这一档',
      /background:#ff0000/i.test(fillTagStart) === false
      && /background:#ff0000/i.test(fillTagSet) === true,
      JSON.stringify({ before: fillTagStart, after: fillTagSet }));
    await page.evaluate(() => {
      const off = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-fill-off"]');
      if (off) off.click();
    });
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && !/background/i.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const fillTagOff = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'L2「无填充」发的是空串＝取消：那一档从文件的开标签里没了（不是刷一层白）',
      /background/i.test(fillTagSet) === true && /background/i.test(fillTagOff) === false,
      JSON.stringify({ set: fillTagSet, off: fillTagOff }));

    // ══ Y xlsx 边框写侧闭环（15h 第四组六枚钮）════════════════════════════════
    //   判据的形状抄 K/L，钉的却是**另一条链**：那两族改的是 Font/Fill/Alignment 三份子结构，
    //   这一族改的是 st.Border 那一条**切片**。它独有的两种坏法子结构那一族抓不到：
    //     · 同一条边挂两条记录（Excel 与渲染各挑一条，症状是"点了粗线、纸上还是细线"）——Y3 抓；
    //     · 改一条边顺手抹掉没点名的其余三条——Y4 抓（四条全在才算并档成功）。
    //   线型这一版固定 thin、线色固定黑，所以期望串是一句死的 1px solid #000000（不是猜的：
    //   这一档在 sheetproc 的 borderCSS 里就是那一行，Y2 比的是文件的字节而不是前端的样式）。
    const bdSide = (s, side) => new RegExp('border-' + side + ':\\s*1px solid #000000', 'i').test(s || '');
    const bdCount = (s) => ['top', 'bottom', 'left', 'right'].filter((x) => bdSide(s, x)).length;
    const bdBtn = (word) => page.evaluate((w) => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-bd-' + w + '"]');
      if (!b) return 'no-button';
      b.click();
      return 'sent';
    }, word);

    const yStart = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'Y0 起始那一格四条边都没写（这一组的前提，也是「无边框」要回到的样子）',
      bdCount(yStart) === 0, JSON.stringify({ tag: yStart.slice(0, 220) }));
    const yState = await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-bd-bottom"]');
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return {
        found: !!b,
        on: !!b && b.classList.contains('on'),
        inline: /border-bottom/i.test((td && td.getAttribute('style')) || ''),
      };
    });
    H.check(results, 'Y1「下框」那枚的按下态＝那一格自己写着 border-bottom（烘焙的是那一格，不是常量）',
      yState.found === true && yState.on === yState.inline, JSON.stringify(yState));

    await bdBtn('bottom');
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && /border-bottom/i.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const yOneTag = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'Y2 按下「下框」：文件的开标签里真的多出细实线黑那一句（重画之外还落了盘）',
      bdSide(yOneTag, 'bottom') === true && bdCount(yOneTag) === 1,
      JSON.stringify({ tag: yOneTag.slice(0, 220) }));

    await bdBtn('bottom');
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && !/border-bottom/i.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const yOffTag = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'Y3 再按一次「下框」：那一句从开标签里整条消失，而不是留下第二条（取消＝空串）',
      bdSide(yOffTag, 'bottom') === false && bdSide(yOneTag, 'bottom') === true,
      JSON.stringify({ on: yOneTag.slice(0, 220), off: yOffTag.slice(0, 220) }));

    await bdBtn('all');
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && ['top', 'bottom', 'left', 'right']
        .every((x) => new RegExp('border-' + x, 'i').test(td.getAttribute('style') || ''));
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const yAllTag = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'Y4「所有框」一次点齐四条边：没点名的那三条也在（一次改动并档不是整套盖新）',
      bdCount(yAllTag) === 4, JSON.stringify({ tag: yAllTag.slice(0, 260) }));

    await bdBtn('none');
    await page.waitForFunction(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      return !!td && !/border-(top|bottom|left|right)/i.test(td.getAttribute('style') || '');
    }, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const yNoneTag = tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, 'A2');
    H.check(results, 'Y5「无边框」把四条全清：那一格回到 Y0 那个样子（对角线那一族不在本夹具里，另由 Go 侧钉）',
      bdCount(yNoneTag) === 0, JSON.stringify({ tag: yNoneTag.slice(0, 220) }));

    // ══ W xlsx 合并／拆合写侧闭环（#32 第一片：15h 第五组那两枚钮）════════════════
    //   判据形状抄 K/L/Y（纸面与「重新读一遍文件」各量一遍），钉的却是**另一条链**：
    //   那三族改的是一枚 <td> 的 style，这一族改的是 xl/worksheets 里那条 <mergeCell> 记录
    //   ——整片区域的形状。它独有的两种坏法 style 那一族抓不到：
    //     · 前端把锚点发歪一格（请求成功、纸面也重画了，只是并到别处去）——W3 把期望串钉在
    //       选区自己算出来的那片 A5:B5 上，而不是抄响应里的 applied；
    //     · 「区里除左上角有内容就整批拒」被写成静默盖过（Excel 会先弹确认框，这一窗没有那枚框）
    //       ——W5 抓：拒发必须一个字节都不动（整页 HTML 逐字比），还要在页面上点名是哪几格。
    //   夹具的三个位置各有各的用途：A4:B4 是读侧准备好的既成区（W0 要的形状就是它，也是合并之后
    //   该有的样子），A5:B5 是这一张表里唯一的干净区（整行只有 C5 有值），A2:B2 里 B2 写着原文
    //   （W5 那条拒发的主语）。
    //   拆合那一路为什么选 A5+A6 而不是 A5+B5：被合并盖住的那几格在纸上**不存在**
    //   （sheetproc/html.go 那句 `if c.covered { continue }`），拉不出正好盖住旧区的选区；
    //   而引擎与库都按「与旧区相交即拆」办（excelize v2.11 merge.go:120-127 那圈 isOverlap），
    //   所以竖着多带一格就够——verifyMerge 量的也正是这一条口径，不假装我们只动了一片。
    /** 从文件这一侧取一枚格子的开标签（落盘与否只看这一份，纸面 DOM 会跟着前端一起骗人）。 */
    const paperTag = async (ref) => tdOpen((await relayout(page, FX.XLSX_NAME) || {}).html, ref);
    /** 打一次真点选（Shift 那一路是选中区，与键盘无关，所以派发 MouseEvent 就走到那条分支）。 */
    const clickCell = (ref, shift) => page.evaluate(([r, s]) => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="' + r + '"]');
      if (!td) return 'no-cell';
      td.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, shiftKey: !!s }));
      return 'clicked';
    }, [ref, !!shift]);
    /** 读「合并」那一组此刻的样子：那组在不在、里面是灰字还是两枚钮、选区高亮挂了几枚、
     *  钮的 title 里带着哪一片锚点（发出去的就是那一片，所以这一句同时钉住「主语」与「跨度」）。 */
    const mergeCtl = () => page.evaluate(() => {
      const group = Array.from(document.querySelectorAll('#ofTabCtl .fm-fmt-group'))
        .find((g) => {
          const cap = g.querySelector(':scope > .fm-fmt-gname');
          return !!cap && (cap.textContent || '').trim() === '合并';
        });
      const hint = group ? group.querySelector('.of-ctl-hint') : null;
      const btn = (k) => document.querySelector('#ofTabCtl [data-fmt-key="' + k + '"]');
      const m = btn('of-xs-merge');
      return {
        group: !!group,
        hint: hint ? (hint.textContent || '').trim() : '',
        merge: !!m,
        unmerge: !!btn('of-xs-unmerge'),
        title: m ? (m.getAttribute('title') || '') : '',
        sel: document.querySelectorAll('#ofPaper td.ws-cell.of-cell-sel').length,
      };
    });
    /** 按下那两枚钮之一（合并／取消合并）。找不到钮回 no-button，由判据报红。 */
    const pressMerge = (word) => page.evaluate((w) => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-xs-' + w + '"]');
      if (!b) return 'no-button';
      b.click();
      return 'sent';
    }, word);
    /** 页面上那几条红色报错（400 走的是 fail→toast(msg,'err)，不是响应里的 skipped）。 */
    const toastErr = () => page.evaluate(() => Array.from(document.querySelectorAll('#toasts .toast.err'))
      .map((t) => (t.textContent || '')).join(' || '));
    /** 从拒绝语里切出「除左上角还有内容：」之后、破折号之前那一段＝被点名的格子清单。
     *  为什么不只判 /B2/：锚点串自己就写着 A2:B2，整句里含 B2 是废话，点名必须点在清单那一段上。 */
    const namedCells = (s) => {
      const head = '还有内容：';
      const i = (s || '').indexOf(head);
      return i < 0 ? '' : (s.slice(i + head.length).split('——')[0] || '').trim();
    };

    await clickTab(page, '开始');
    const wRead = await relayout(page, FX.XLSX_NAME);
    const wA4 = tdOpen((wRead || {}).html, 'A4');
    H.check(results, 'W0 夹具那条既成合并区在纸上是「A4 跨两列 + B4 整枚不上纸」——这就是合并之后该有的样子，也是拆合要回到的样子',
      /colspan="2"/.test(wA4) && tdOpen((wRead || {}).html, 'B4') === '',
      JSON.stringify({ a4: wA4 }));

    const w1pick = await clickCell('A5', false);
    await page.waitForTimeout(220);
    const w1 = await mergeCtl();
    H.check(results, 'W1 只点着一格：「合并」那一组只有那句怎么选区的灰字，两枚钮一枚都不挂（挂一枚按不动的钮就是假旋钮）',
      w1pick === 'clicked' && w1.group === true && w1.merge === false && w1.unmerge === false
      && w1.sel === 0 && /Shift/.test(w1.hint), JSON.stringify(w1));

    const w2pick = await clickCell('B5', true);
    await page.waitForTimeout(220);
    const w2 = await mergeCtl();
    H.check(results, 'W2 按住 Shift 点第二格：高亮正好落在两枚格子上、那两枚钮显形，且 title 里带着的就是选区自己算出的那片 A5:B5',
      w2pick === 'clicked' && w2.sel === 2 && w2.merge === true && w2.unmerge === true
      && /A5:B5/.test(w2.title), JSON.stringify({ merge: w2.merge, unmerge: w2.unmerge, sel: w2.sel, title: w2.title }));

    const w3sent = await pressMerge('merge');
    await page.waitForFunction(() => !document.querySelector('#ofPaper td.ws-cell[data-ref="B5"]'),
      { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const w3Dom = await page.evaluate(() => {
      const a = document.querySelector('#ofPaper td.ws-cell[data-ref="A5"]');
      return { colspan: a ? (a.getAttribute('colspan') || '') : 'a5-gone', b5: !!document.querySelector('#ofPaper td.ws-cell[data-ref="B5"]') };
    });
    const w3A5 = await paperTag('A5');
    H.check(results, 'W3 按下「合并」：纸面上 A5 跨两列、B5 整枚下去，重新读一遍文件那枚开标签里真的写着 colspan="2"（重画之外还落了盘）',
      w3sent === 'sent' && w3Dom.colspan === '2' && w3Dom.b5 === false && /colspan="2"/.test(w3A5),
      JSON.stringify({ dom: w3Dom, tag: w3A5 }));

    // 拆合的选区竖着多带一格（A5:A6）：见本节顶部那句「与旧区相交即拆」。
    const w4a = await clickCell('A5', false);
    await page.waitForTimeout(160);
    const w4b = await clickCell('A6', true);
    await page.waitForTimeout(220);
    const w4ctl = await mergeCtl();
    const w4sent = await pressMerge('unmerge');
    await page.waitForFunction(() => !!document.querySelector('#ofPaper td.ws-cell[data-ref="B5"]'),
      { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const w4A5 = await paperTag('A5');
    const w4B5 = await paperTag('B5');
    const w4A4 = await paperTag('A4');
    H.check(results, 'W4 按下「取消合并」：B5 重新上纸、A5 不再跨列，而夹具原本那条 A4:B4 一个字没被顺手拆掉（只拆点到的那一片）',
      w4a === 'clicked' && w4b === 'clicked' && /A5:A6/.test(w4ctl.title) && w4sent === 'sent'
      && /colspan/.test(w4A5) === false && w4B5 !== '' && /colspan="2"/.test(w4A4),
      JSON.stringify({ a5: w4A5, b5: w4B5, a4: w4A4, title: w4ctl.title }));

    // 拒发那一路：整页 HTML 逐字比（比 sha 弱一档，但它同时钉住「纸上没变」与「文件没变」两件事，
    // 而这一族坏法恰恰是「响应 200、applied 报了这片、文件却没动」或反过来「动了别处」。
    const w5Before = await relayout(page, FX.XLSX_NAME);
    await clickCell('A2', false);
    await page.waitForTimeout(160);
    await clickCell('B2', true);
    await page.waitForTimeout(220);
    const w5ctl = await mergeCtl();
    const w5sent = await pressMerge('merge');
    await page.waitForFunction((head) => Array.from(document.querySelectorAll('#toasts .toast.err'))
      .some((t) => ((t.textContent || '').indexOf(head) >= 0)), '还有内容：',
      { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const w5Toast = await toastErr();
    /** W5 这一趟是不是**真的**被后端拒了一次（就是那句点名 B2 的红话）。
     *  它同时是下面那把 console 尺子的预算来源：拒发挨几次，`Failed to load resource` 才许响几次。 */
    const w5Refused = namedCells(w5Toast) === 'B2';
    const w5After = await relayout(page, FX.XLSX_NAME);
    H.check(results, 'W5 区里除左上角还有原文（B2 写着字）：整批拒发——那句红话点名的是清单里的 B2、B2 还在纸上、整页 HTML 与拒发前逐字一致',
      w5sent === 'sent' && w5ctl.merge === true && w5Refused === true
      && tdOpen((w5After || {}).html, 'B2') !== ''
      && (w5After || {}).html === (w5Before || {}).html,
      JSON.stringify({ named: namedCells(w5Toast), toast: (w5Toast || '').slice(0, 160),
        same: (w5After || {}).html === (w5Before || {}).html }));

    const w6a = await clickCell('A5', false);
    await page.waitForTimeout(160);
    const w6b = await clickCell('B5', true);
    await page.waitForTimeout(220);
    const w6Range = await mergeCtl();
    await clickCell('A2', false);
    await page.waitForTimeout(220);
    const w6After = await mergeCtl();
    H.check(results, 'W6 之后普通点一格＝丢掉上一片选区：高亮一枚不剩、那一组回到只有灰字（留着上一片的框是句假话，钮发的还是旧锚点）',
      w6a === 'clicked' && w6b === 'clicked' && w6Range.sel === 2 && w6Range.merge === true
      && w6After.sel === 0 && w6After.merge === false && w6After.unmerge === false
      && /Shift/.test(w6After.hint),
      JSON.stringify({ range: { sel: w6Range.sel, merge: w6Range.merge },
        after: { sel: w6After.sel, merge: w6After.merge, hint: (w6After.hint || '').slice(0, 30) } }));

    // ══ F pptx ══
    await closeOffice(page);
    await openOffice(page, FX.PPTX_NAME, '.ws-slide');
    const deck = await page.evaluate(() => ({
      thumbs: document.querySelectorAll('#ofOutlineBody > *').length,
      slides: document.querySelectorAll('#ofPaper .ws-slide').length,
      status: (document.getElementById('ofStatusPage') || {}).textContent,
      formulaHidden: document.getElementById('ofFormula').hidden,
    }));
    H.check(results, `F1 缩略图栏一枚对文件里的一张（夹具 ${FX.DECK_FIXTURE.slides.length} 张）`,
      deck.thumbs === FX.DECK_FIXTURE.slides.length && deck.slides === FX.DECK_FIXTURE.slides.length,
      JSON.stringify(deck));
    H.check(results, 'F1 pptx 这一形没有公式栏（那是 xlsx 独有的一条横栏）',
      deck.formulaHidden === true, JSON.stringify(deck));

    await page.evaluate(() => {
      const t = document.querySelectorAll('#ofOutlineBody > *')[1];
      if (t) t.click();
    });
    await page.waitForTimeout(600);
    const afterSel = await page.evaluate(() => (document.getElementById('ofStatusPage') || {}).textContent);
    H.check(results, 'F2 点第二张缩略图：状态栏"第几张"跟到第二张（读的是名单里那一张的编号）',
      /2/.test(String(afterSel)), String(afterSel));

    await clickTab(page, '幻灯片放映');
    const showStart = await page.evaluate(() => {
      const b = Array.from(document.querySelectorAll('#ofTabCtl button'))
        .find((x) => /从头开始/.test(x.textContent || ''));
      if (!b) return 'no-button';
      b.click();
      return 'clicked';
    });
    await page.waitForTimeout(700);
    const showOn = await page.evaluate(() => ({
      hidden: document.getElementById('ofShow').hidden,
      no: (document.getElementById('ofShowNo') || {}).textContent,
      slides: document.querySelectorAll('#ofShowStage .ws-slide').length,
    }));
    H.check(results, 'F3 按"从头开始"：放映层显形，HUD 报的是第一张',
      showStart === 'clicked' && showOn.hidden === false && /1/.test(String(showOn.no)),
      JSON.stringify({ showStart, showOn }));
    H.check(results, 'F4 文件里 p:sldId@show="0" 那张不进放映（屏上只画得出该被看到的那些）',
      showOn.slides === FX.DECK_FIXTURE.slides.filter((s) => !s.skipInShow).length,
      JSON.stringify(showOn));

    await page.keyboard.press('Escape');
    await page.waitForTimeout(500);
    const afterEsc = await page.evaluate(() => ({
      showHidden: document.getElementById('ofShow').hidden,
      winOn: document.getElementById('officeView').classList.contains('active'),
      // hidden 会不会被作者侧 display 顶掉：顶掉了就是关掉的那层还在吃点击
      showPainted: getComputedStyle(document.getElementById('ofShow')).display !== 'none',
    }));
    H.check(results, 'F5 放映里按一次 Esc：只收放映层，整张办公窗还在（不带走窗）',
      afterEsc.showHidden === true && afterEsc.winOn === true, JSON.stringify(afterEsc));
    H.check(results, 'F5 关掉的那一层确实不显形（.of-show[hidden] 那条配对还在，没被作者侧 display 顶掉）',
      afterEsc.showPainted === false, JSON.stringify(afterEsc));

    await closeOffice(page);
    await openOffice(page, FX.PPTX_NAME, '.ws-slide');
    const reopen = await page.evaluate(() => ({
      showHidden: document.getElementById('ofShow').hidden,
      stage: document.querySelectorAll('#ofShowStage .ws-slide').length,
    }));
    H.check(results, 'F6 关窗重开不留上一场：放映层仍是收着的、槽里没有上一份的画',
      reopen.showHidden === true && reopen.stage === 0, JSON.stringify(reopen));

    // ══ R pptx 版面框旋转（a:xfrm@rot）：五种画法都要被浏览器真的转过去 ══
    // 这一组只量 getComputedStyle 的 transform 矩阵**旋转部**（a,b,c,d），不量 left/top：
    // 旋转后的外接框会随角度胀开，拿外框位置当尺子会把「画对了」读成「位置错了」。
    // 角度一律从 FX.DECK_ROT 现取，不在这里复述；期望矩阵由 cos/sin 现算。
    await closeOffice(page);
    await openOffice(page, FX.ROT_NAME, '.ws-slide');
    const rotGot = await page.evaluate((spec) => {
      const paper = document.querySelector('#ofPaper');
      const all = (sel) => Array.from(paper.querySelectorAll(sel));
      const rotOf = (node) => {
        if (!node) return null;
        const t = getComputedStyle(node).transform;
        if (!t || t === 'none') return { none: true, raw: t };
        const m = /matrix\(([^)]+)\)/.exec(t);
        if (!m) return { raw: t };
        const v = m[1].split(',').map((x) => parseFloat(x));
        return { a: v[0], b: v[1], c: v[2], d: v[3], raw: t };
      };
      // 画法与枚数：kind → 类名，逐枚按 spec 里的次序取（rot 的那枚在前、没写的在后当对照）。
      const cls = { pic: '.ws-sh-pic', tbl: '.ws-tbl', hole: '.ws-hole', line: '.ws-sh-line' };
      const byKind = {};
      Object.keys(cls).forEach((kind) => { byKind[kind] = all(cls[kind]); });
      const want = {};
      (spec.slides[0].shapes || []).forEach((sh) => {
        const kind = sh.kind || 'sp';
        if (!cls[kind]) return;
        want[kind] = (want[kind] || 0) + 1;
      });
      // 逐枚读数：类名下的第 n 枚对应 spec 里同 kind 的第 n 条，rot 从 spec 递进来。
      const read = {};
      Object.keys(cls).forEach((kind) => {
        let n = 0;
        (spec.slides[0].shapes || []).forEach((sh) => {
          if ((sh.kind || 'sp') !== kind) return;
          read[kind + '#' + n] = { rot: sh.rot || 0, m: rotOf(byKind[kind][n]),
                                   inline: byKind[kind][n] ? byKind[kind][n].getAttribute('style') : null };
          n += 1;
        });
      });
      return { counts: Object.keys(cls).reduce((o, kind) => {
        o[kind] = { got: byKind[kind].length, want: want[kind] || 0 }; return o; }, {}), read };
    }, FX.DECK_ROT);

    // R1 枚数先对账：少一枚的话后面每一条都是空转（类名一换、判据全绿的旧病）。
    const rotCounts = ['pic', 'tbl', 'hole', 'line'];
    H.check(results, 'R1 夹具那六种画法都真的画到了纸上（图／表／占位框／线各按 kind 数得出枚数）',
      rotCounts.every((kind) => rotGot.counts[kind].got === rotGot.counts[kind].want),
      JSON.stringify(rotGot.counts));

    // 旋转部对账：rotate(θ) 的矩阵是 [cosθ, sinθ, −sinθ, cosθ]，逐枚现算再比。
    const rotMat = (deg) => {
      const th = deg * Math.PI / 180;
      return [Math.cos(th), Math.sin(th), -Math.sin(th), Math.cos(th)];
    };
    const matClose = (r, want) => !!r && ['a', 'b', 'c', 'd'].every((kk, i) =>
      Math.abs(r[kk] - want[i]) < 1e-4);
    ['pic#0', 'tbl#0', 'hole#0'].forEach((key) => {
      const rec = rotGot.read[key];
      H.check(results, `R2 ${key} 计算样式的旋转部＝rot ${rec.rot} 度（a:xfrm 的角真的过河到了浏览器）`,
        matClose(rec.m, rotMat(rec.rot)), JSON.stringify(rec));
    });

    // 线那一支不吃 CSS 的 rot：角度住在端点里，等于「外接框对角 + rot」。
    // 这里把两条都钉住：角度对，且整条 style 里只有一枚 rotate(——两枚就是转了两遍。
    const lineRec = rotGot.read['line#0'];
    const lineBox = FX.DECK_ROT.slides[0].shapes.filter((s) => (s.kind || 'sp') === 'line')[0];
    const lineWant = Math.atan2(lineBox.h, lineBox.w) * 180 / Math.PI + lineBox.rot;
    H.check(results, `R3 线那根的角度＝对角 ${lineBox.w}×${lineBox.h} 磅的 atan2 再加 rot ${lineBox.rot} 度`,
      matClose(lineRec.m, rotMat(lineWant)), JSON.stringify({ want: lineWant, got: lineRec.m }));
    H.check(results, 'R3 线那根只转一遍（style 里 rotate( 恰一枚；端点算过之后 CSS 不许再来一次）',
      (String(lineRec.inline || '').match(/rotate\(/g) || []).length === 1,
      JSON.stringify({ inline: lineRec.inline }));

    // 反向对照两枚：rot 没写时不许凭空长出一条 transform。
    // 这一条钉的是「恒写 transform」那种改法——它会让上面 R2 三条判据一起变成空话。
    ['pic#1', 'tbl#1'].forEach((key) => {
      const rec = rotGot.read[key];
      H.check(results, `R4 ${key} 文件里没写 rot：计算样式的 transform 必须是 none`,
        !!rec.m && rec.m.none === true, JSON.stringify(rec));
    });
    // R5 占位框那一支不经 shapeHTML 那枚 style：它没被画出来的话，R2 那三条里少一条能对上，
    // 而页面上只是「少一格」——所以额外问一次它里面那句点名文字还在（画了框也说了画不出什么）。
    const holeNamed = await page.evaluate(() => {
      const h = document.querySelector('#ofPaper .ws-hole');
      return h ? (h.textContent || '').trim() : null;
    });
    H.check(results, 'R5 占位框带着 rot 也照常点名（转了框不能把那句「画不出什么」一起转没了）',
      !!holeNamed && holeNamed.length > 0, String(holeNamed));
    // ══ K PPT 八页逐页审一遍（同一把尺；放映那一页的三枚钮由 F3 单独证明按得动）══
    await auditTabHonesty(page, results, 'PPT', 'K');

    // ══ M pptx 段落样式写侧闭环（15i 那一排钮）═════════════════════════════
    // 与 K/L 那两组同一形状、同一把尺，但多钉三件 pptx 特有的坏法：
    //   主语是**一段**而不是一枚形状 —— 夹具里那一枚「两段正文」两段各自不同（14 磅不粗深蓝行距 120%
    //     / 20 磅加粗居中），所以 builder 若把读数写死成"这枚形状的第一段"，M2 那三条对照当场红；
    //   色块递出去的必须是 #rrggbb —— 第一段文件里写着 1F4E79，而 CSSOM 把颜色序列化成 rgb(31,78,121)，
    //     原生色块收到不认的串会**静默停在黑色**（不报错、不留痕迹），M2 那一格量的就是这一条；
    //   取消那一路 —— 加粗发 false、对齐发空串，两种"明确没有"。写成"没给"的症状是第二次按下去不动，
    //     而 M3/M4 那两条全绿（都只证"改得动"），所以各留一条按回去的腿。
    // 落盘的证据一律重新 GET 一次版式（M3b/M5b）：只看 DOM 分不清"前端画了个样子"与"文件真的换了"。
    await closeOffice(page);
    await openOffice(page, FX.PPTX_NAME, '.ws-slide');
    await clickTab(page, '开始');

    // 按**段文本**定位、不按第几枚：锚点串（s:张.p:段）由后端按整张排号，夹具多一枚形状就会整体挪位，
    // 手抄 's:1.p:2' 的那一天这条腿红在编号上而不是它想问的那件事上。锚点从 DOM 现读，后面全用它。
    const pickPara = (needle) => page.evaluate((txt) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p.ws-p[data-anchor]'));
      const p = ps.find((x) => (x.textContent || '').indexOf(txt) >= 0);
      if (!p) return { err: 'no-para', anchors: ps.map((x) => x.getAttribute('data-anchor')) };
      p.click();
      return { anchor: p.getAttribute('data-anchor') };
    }, needle);

    /** 屏上那一排控件的读数（值都是建行当场烘焙的，所以问这一排就是问文件）。
     *  按门牌文字取输入框：这一排里有四枚 input（字体／字号／行距／段前后），按序取会把"字号"
     *  读成"字体"——与 L 组那枚底色同一理由。 */
    const ctlProbe = () => page.evaluate(() => {
      const win = document.getElementById('officeView');
      const ctl = document.getElementById('ofTabCtl');
      const note = document.getElementById('ofTabNote');
      const shown = (el) => !!el && el.offsetParent !== null && !el.hidden;
      const field = (label) => {
        const wraps = Array.from(document.querySelectorAll('#ofTabCtl .of-ctl-num'));
        const w = wraps.find((x) => {
          const k = x.querySelector('.of-ctl-k');
          return k && (k.textContent || '').trim() === label;
        });
        const i = w && w.querySelector('input');
        return i ? { value: i.value, type: i.type } : null;
      };
      const isOn = (key) => {
        const b = document.querySelector('#ofTabCtl [data-fmt-key="' + key + '"]');
        return !!b && b.classList.contains('on');
      };
      return {
        homeOn: win.classList.contains('of-home-ctl'),
        ctlShown: shown(ctl),
        noteShown: shown(note),
        family: field('字体'), size: field('字号'), line: field('行距%'),
        color: field('字色'),
        bold: isOn('of-ds-bold'), center: isOn('of-ds-al-center'), bullet: isOn('of-ds-bullet'),
      };
    });

    /** 那一段现在按什么渲染（只看它自己的 inline 声明，与页面上那把尺同源）。
     *  runFirst=true 取段里第一枚 run（字号/粗/色住在 run 上），否则取 <p>（对齐/行距住在段上）。 */
    const paraState = (anchor) => page.evaluate((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      if (!p) return { gone: true };
      const run = p.querySelector('span:not(.ws-bu)');
      const s = (el, prop) => (el && el.style ? (el.style.getPropertyValue(prop) || '') : '');
      const size = s(run, 'font-size') || s(p, 'font-size');
      return {
        size, color: s(run, 'color'), bold: s(run, 'font-weight'),
        align: s(p, 'text-align'), line: s(p, 'line-height'),
        bullet: !!p.querySelector('.ws-bu'),
      };
    }, anchor);

    /** 重新 GET 一次版式，取那一段所在的那张幻灯里**这一段的开标签 + run 的开标签**（字节级证据）。
     *  切法按锚点找 <p …>，再从那一段截到下一个 </p>：段与段在同一条 html 串里，按锚点切才不会把
     *  隔壁那一段的 font-weight 算在这一段头上（夹具里两段现在一个粗一个不粗，正是为了切开）。 */
    const paraTag = (anchor) => page.evaluate(async (args) => {
      const r = await fetch(args.base + '/api/ai/workers/' + args.wid + '/files/doc-layout?path='
        + encodeURIComponent(args.name), { headers: { 'X-Worker-Id': args.wid } });
      const j = await r.json();
      const html = (j && j.data && j.data.html) || '';
      const at = html.indexOf('data-anchor="' + args.anchor + '"');
      if (at < 0) return '';
      const end = html.indexOf('</p>', at);
      return html.slice(html.lastIndexOf('<p', at), end < 0 ? html.length : end);
    }, { base: BASE, wid: WID, name: FX.PPTX_NAME, anchor: anchor });

    // M1 还没点着任何一段：这一页不许亮一排空控件（交空数组 → paint 回假 → 退回那句说明）。
    const m1 = await ctlProbe();
    H.check(results, 'M1 没点着任何一段：「开始」那一页不挂控件行，那句只读说明在屏上',
      m1.homeOn === false && m1.ctlShown === false && m1.noteShown === true, JSON.stringify(m1));

    const p1 = await pickPara('第一段');
    const m2a = await ctlProbe();
    H.check(results, 'M2 点第一段：控件行挂上、那句说明收起（一排真东西与一句"这是读数"不同时在）',
      !p1.err && m2a.ctlShown === true && m2a.noteShown === false,
      JSON.stringify({ pick: p1, ctl: m2a }));
    const s1 = await paraState(p1.anchor);
    // 色块那一格必须是 #rrggbb：rgb(31, 78, 121) 递进 input[type=color] 会被静默丢掉、停在黑色，
    // 于是"文件里写着深蓝"这一格读出来是 #000000——⑳ 那一格钉的就是这条链。
    H.check(results, 'M2 控件行烘焙的是**点着那一段**：字号 14／色 #1f4e79／不加粗／行距 120',
      m2a.size && m2a.size.value === '14'
      && m2a.color && m2a.color.type === 'color' && m2a.color.value === '#1f4e79'
      && m2a.bold === false && m2a.line && m2a.line.value === '120',
      JSON.stringify({ ctl: m2a, para: s1 }));

    const p2 = await pickPara('第二段');
    const m2b = await ctlProbe();
    H.check(results, 'M2 换点第二段：同一排钮跟着换成 20 磅／加粗／居中（不是"读第一段读到底"）',
      !p2.err && p2.anchor !== p1.anchor
      && m2b.size && m2b.size.value === '20'
      && m2b.bold === true && m2b.center === true
      && m2b.line && m2b.line.value === '',
      JSON.stringify({ first: p1.anchor, second: p2.anchor, ctl: m2b }));

    // 回到第一段做写侧闭环：这一枚的锚点后面每条都用现读的那一串。
    await pickPara('第一段');
    const tagStart = await paraTag(p1.anchor);
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-bold"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      const run = p && p.querySelector('span:not(.ws-bu)');
      return !!run && run.style.getPropertyValue('font-weight') === '700';
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const m3ctl = await ctlProbe();
    const tagBold = await paraTag(p1.anchor);
    H.check(results, 'M3 按加粗：重读重画之后那一段的 run 写着 font-weight:700，钮跟着变成按下态',
      /font-weight:700/.test(tagBold) === true && m3ctl.bold === true,
      JSON.stringify({ before: tagStart, after: tagBold, ctl: m3ctl }));

    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-bold"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      const run = p && p.querySelector('span:not(.ws-bu)');
      return !!p && (!run || run.style.getPropertyValue('font-weight') !== '700');
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const tagNoBold = await paraTag(p1.anchor);
    const m4ctl = await ctlProbe();
    H.check(results, 'M4 再按一次：那一段的 700 整条没了（发的是 bold=false＝明写不粗，不是"没给"）',
      /font-weight:700/.test(tagBold) === true && /font-weight:700/.test(tagNoBold) === false
      && m4ctl.bold === false, JSON.stringify({ bold: tagBold, off: tagNoBold, ctl: m4ctl }));

    // 对齐走的是串那一路，且取消发的是**空串**（删掉 algn）——与 M4 那条布尔不同源：
    // 空串若被读成"这一项没点名"，症状是"点了中又点一次，还居中"，而 M3/M4 照绿。
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-al-center"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && p.style.getPropertyValue('text-align') === 'center';
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const tagCenter = await paraTag(p1.anchor);
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-al-center"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && p.style.getPropertyValue('text-align') !== 'center';
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const tagAlignOff = await paraTag(p1.anchor);
    H.check(results, 'M5 居中再取消：algn 先落 ctr 再从文件里整条消失（空串＝删属性，交回继承链）',
      /text-align:center/.test(tagCenter) === true && /text-align:center/.test(tagAlignOff) === false,
      JSON.stringify({ center: tagCenter, off: tagAlignOff }));

    // 输入框走的是 change 那一路（不是点钮），且值要过 parse：这两件各有一种坏法。
    const setSize = (raw) => page.evaluate((v) => {
      const wraps = Array.from(document.querySelectorAll('#ofTabCtl .of-ctl-num'));
      const w = wraps.find((x) => {
        const k = x.querySelector('.of-ctl-k');
        return k && (k.textContent || '').trim() === '字号';
      });
      const i = w && w.querySelector('input');
      if (!i) return 'no-input';
      i.value = v;
      i.dispatchEvent(new Event('change', { bubbles: true }));
      return i.value;
    }, raw);
    const sent26 = await setSize('26');
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      const run = p && p.querySelector('span:not(.ws-bu)');
      const got = (run && run.style.getPropertyValue('font-size')) || (p && p.style.getPropertyValue('font-size'));
      return /^26pt$/.test(String(got || ''));
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const m6size = await paraState(p1.anchor);
    const m6ctl = await ctlProbe();
    H.check(results, 'M6 字号框打 26 并 change：那一段按 26pt 渲染（输入框那一路发得出去、也读得回来）',
      sent26 === '26' && /^26pt$/.test(m6size.size || '') && m6ctl.size.value === '26',
      JSON.stringify({ sent: sent26, para: m6size, ctl: m6ctl }));

    // 越界那一串必须**当场收回、不发**：后端会回一句"字号要在 1 到 409"，而症状是请求发出去了、
    // 文件没动、框里还留着 5000 —— 用户读成"我打了但它不认"。这一条钉的是前端那一档取值域。
    const beforeGhost = await paraState(p1.anchor);
    const reverted = await setSize('5000');
    await page.waitForTimeout(900);
    const afterGhost = await paraState(p1.anchor);
    H.check(results, 'M6b 字号框打 5000（越界）：框收回原来那一串，那一段的字号一点没动（不发零改动）',
      reverted === '26' && afterGhost.size === beforeGhost.size,
      JSON.stringify({ reverted, before: beforeGhost, after: afterGhost }));

    // 行距与符号各占一条链：行距改的是 a:lnSpc 里那一枚 spcPct（还会顺手删掉同族的 spcPts），
    // 符号是**整段插入一个新元素**（a:buFont+a:buChar），与改属性不同源。
    await page.evaluate(() => {
      const wraps = Array.from(document.querySelectorAll('#ofTabCtl .of-ctl-num'));
      const w = wraps.find((x) => {
        const k = x.querySelector('.of-ctl-k');
        return k && (k.textContent || '').trim() === '行距%';
      });
      const i = w && w.querySelector('input');
      if (i) { i.value = '150'; i.dispatchEvent(new Event('change', { bubbles: true })); }
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && /^150%$/.test(String(p.style.getPropertyValue('line-height') || ''));
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const tagLine = await paraTag(p1.anchor);
    H.check(results, 'M7 行距框打 150：那一段的行高按 150% 渲染（文件里落的是 a:spcPct＝150000）',
      /line-height:150%/.test(tagLine) === true, JSON.stringify({ tag: tagLine.slice(0, 220) }));

    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-bullet"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && !!p.querySelector('.ws-bu');
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const tagBuOn = await paraTag(p1.anchor);
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-bullet"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && !p.querySelector('.ws-bu');
    }, p1.anchor, { timeout: 20000 }).catch(() => { /* 由下面的判据报红 */ });
    const tagBuOff = await paraTag(p1.anchor);
    const m8ctl = await ctlProbe();
    H.check(results, 'M8 项目符号按两次：先出现圆点那一枚（新元素整段插入）、再整条收回（落 a:buNone）',
      /ws-bu/.test(tagBuOn) === true && /ws-bu/.test(tagBuOff) === false && m8ctl.bullet === false,
      JSON.stringify({ on: tagBuOn.slice(0, 220), off: tagBuOff.slice(0, 220), ctl: m8ctl }));

    // M9 改了一整轮样式，文字仍是文件里那一串（期望值从夹具 spec 现取，不在此复述）：
    // 样式那一路只做字节级 splice，重写整段文字的那条通道住在'插入'那一页。症状若是
    // 改个字号顺手把文字换成占位串，这一条先红，而 M3~M8 全绿（它们量的都是样式那几项）。
    const wantText = (FX.DECK_FIXTURE.slides[0].shapes
      .find((s) => s.paras && s.paras.length) || { paras: [{}] }).paras[0].text;
    const m9 = await page.evaluate((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      if (!p) return { gone: true };
      const run = p.querySelector('span:not(.ws-bu)');
      return {
        text: (p.textContent || '').trim(),
        size: run ? run.style.getPropertyValue('font-size') : '',
      };
    }, p1.anchor);
    H.check(results, 'M9 这一整轮只改样式：那一段的文字仍是文件里那一串（没顺手重写文字层）',
      !m9.gone && m9.text === wantText && m9.size === '26pt',
      JSON.stringify({ want: wantText, got: m9 }));

    // M10 增加缩进那一路闭环：点增加 → padding-left:18pt 出现 → 点减少 → 回到零（声明消失）。
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-indent-inc"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && p.style.getPropertyValue('padding-left') === '18pt';
    }, p1.anchor, { timeout: 20000 }).catch(() => {});
    const tagIndentOn = await paraTag(p1.anchor);
    await page.evaluate(() => {
      const b = document.querySelector('#ofTabCtl [data-fmt-key="of-ds-indent-dec"]');
      if (b) b.click();
    });
    await page.waitForFunction((a) => {
      const ps = Array.from(document.querySelectorAll('#ofPaper p[data-anchor]'));
      const p = ps.find((x) => x.getAttribute('data-anchor') === a);
      return !!p && p.style.getPropertyValue('padding-left') !== '18pt';
    }, p1.anchor, { timeout: 20000 }).catch(() => {});
    const tagIndentOff = await paraTag(p1.anchor);
    H.check(results, 'M10 增减缩进闭环：增加落 padding-left:18pt（marL=228600）、减少回到零（声明消失）',
      /padding-left:18pt/.test(tagIndentOn) === true && /padding-left/.test(tagIndentOff) === false,
      JSON.stringify({ on: tagIndentOn.slice(0, 220), off: tagIndentOff.slice(0, 220) }));

    // ══ G 视图页：收起大纲要四处同翻 ══
    await closeOffice(page);
    await openOffice(page, FX.DOCX_NAME, '.wp-sec');
    await waitRail(page);
    const navBefore = await page.evaluate(() => ({
      exp: document.getElementById('ofOutlineHead').getAttribute('aria-expanded'),
      chev: (document.getElementById('ofOutlineChev') || {}).textContent,
      collapsed: document.getElementById('ofOutline').classList.contains('collapsed'),
      bodyShown: document.getElementById('ofOutlineBody').offsetParent !== null,
      items: document.querySelectorAll('#ofOutlineBody .fm-outline-item').length,
      // 红的时候要说得出断在哪半：纸面没有 data-outline 是读侧（wordproc），
      // 纸面有而名单没有才是 08g 那一路的收集/渲染。
      paperHeadings: document.querySelectorAll('#ofPaper p[data-outline]').length,
      emptySaid: (document.querySelector('#ofOutlineBody .fm-outline-empty') || {}).textContent || '',
    }));
    H.check(results, 'G1 大纲栏里两枚标题各占一行（夹具里那两枚层级）',
      navBefore.items === 2, JSON.stringify(navBefore));
    await page.click('#ofOutlineHead');
    await page.waitForTimeout(450);
    const navAfter = await page.evaluate(() => ({
      exp: document.getElementById('ofOutlineHead').getAttribute('aria-expanded'),
      chev: (document.getElementById('ofOutlineChev') || {}).textContent,
      collapsed: document.getElementById('ofOutline').classList.contains('collapsed'),
      bodyShown: document.getElementById('ofOutlineBody').offsetParent !== null,
    }));
    H.check(results, 'G1 点栏头之后四处同翻：aria-expanded、那枚三角字符、折叠类、名单可见性一起换',
      navAfter.exp === 'false' && navAfter.chev !== navBefore.chev
      && navAfter.collapsed === true && navAfter.bodyShown === false,
      JSON.stringify({ before: navBefore, after: navAfter }));

    const findState = await page.evaluate(async () => {
      const box = document.getElementById('ofFindBox');
      const input = box && (box.matches('input') ? box : box.querySelector('input'));
      if (!input) return { err: 'no-find-input' };
      input.value = '正文';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      await new Promise((r) => setTimeout(r, 700));
      const c = (document.getElementById('ofFindCount') || {}).textContent || '';
      return { count: c, marks: document.querySelectorAll('#ofPaper .fm-find-on, #ofPaper .fm-hl').length };
    });
    H.check(results, 'G2 页内查找：读数是量出来的命中数，不是"无匹配"或空着',
      !findState.err && /[1-9]/.test(findState.count), JSON.stringify(findState));

    // ══ N 那一排控件的版式：装不下要折行，不许把最后一组推进横向滚动区 ══
    //
    // 为什么这一组值得进套件、而不是留在一次性探针里：上面 A~M 二十几条量的都是"值"
    // （发得出哪些字段、读回来是多少、落不落得盘），而 2026-11-03 那次真坏掉的是"看得见"——
    // pptx 的'开始'一屏挂四组（字体／段落／形状读数／本版做不到），四组的右边缘实测 1662
    // 而视口 1400，最右那一组整句被推出可视区。那一格吃的是 21 片给 .fm-fmt-bar 的
    // overflow-x:auto，所以**不报错、不红、控制台干净**，只有图看得出来；而它推出去的正好是
    // 「这一页其余那几组本版做不到」那一句——页面上少一句真话，与多一枚假旋钮是同一类东西。
    // 29 片那条 `#ofRibbon #ofTabCtl{flex-wrap:wrap}` 是补这一刀的，补没补上、
    // 会不会被后来的改动悄悄改回去，只有量矩形才知道。
    //
    // 四条判据（逐页点名，红了说得出是哪一形的哪一页）：
    //   ① 横向溢出为 0（scrollWidth − clientWidth）：这一格的内容总宽不许超过可视宽；
    //   ② 最右那一组的右边缘不越过这一格的可视右边缘：折行之后每一行都装得下；
    //   ③ 那一句灰字（.of-ctl-hint）整句落在这一格的可视框里——它是这一页唯一一句"做不到"，
    //      看不见就等于这一页什么都没说。
    //   ④ 多出来的那一行是被逼的：每次换行都问一句"上一行零间隙也放不下这一枚吗"（见 ribbonOverflow
    //      里那圈 byRow）。这一条替掉了从前逐形抄死的行数——抄来的数字只到上一次运行有效，
    //      给 xlsx 的'开始'加到第四组那天，那条 rows===1 就自己变红了而版式没错。
    // 页签名单从 #ofRibbonTabs 现读，不手抄：新增一页自动进这一族（抄清单的那天它就比代码旧）。

    /** 当前这一格 #ofTabCtl 的版式读数。回 null＝这一页根本没挂控件行（那几页由 of-tab-alt
     *  给一句话，不在这一族的判据里——那一句话住在 #ofTabNote，本来就占满整格宽度）。 */
    function ribbonOverflow() {
      const bar = document.getElementById('ofTabCtl');
      if (!bar || bar.offsetParent === null) return null;
      const br = bar.getBoundingClientRect();
      const gs = Array.from(bar.querySelectorAll('.fm-fmt-group'));
      const rects = gs.map((g) => g.getBoundingClientRect());
      const hint = bar.querySelector('.of-ctl-hint');
      const hr = hint ? hint.getBoundingClientRect() : null;
      // 折行是不是**被逼出来的**：按 DOM 次序分组到各行，每次换行都问一句"上一行放得下这一枚吗"。
      // 这一问替代了此前逐形抄死的行数（xlsx 曾写 rows===1、pptx 写 rows>=2）——抄的那一行
      // 只到上一次运行有效：给 xlsx 加到第四组那天，rows===1 就自己变红了，而版式没错。
      // 取值刻意保守（零间隙也不许塞进才算该折），所以它抓的是"多一行是没必要的"那种改法
      // （把某一枚的 order 推到后一行、或把 bar 切成两条定高行），放过"差几像素"的临界。
      // 容差因此只许吃浮点抖动（0.01 像素），不许吃整像素：实测 docx 布局页 2026-11-04 那一格
      // 上一行右沿 1218、余量 182、下一组宽 183——差 1 像素真塞不下，旧的那句 `+ 1` 会把这种
      // "被逼到边上的折"读成"多折了一行"（症状：全绿的一族里凭空一条 N3 红，而屏上一切正常）。
      // 同一天的两个实测例子（旧注释那两个都是猜的，故换成现量的）：
      //   会红＝给第二枚挂 order:9（它被推到后一行而前一行还剩 1258 的余量，宽才 276）⇒ N1/N2/N3 同批红；
      //   不红＝给每组挂 flex-basis:50%（696+gap4+696 正好铺满 1400，第三枚真放不下＝该折）。
      const byRow = [];
      let unjust = null;
      rects.forEach((r) => {
        const y = Math.round(r.y);
        let row = null;
        for (const k of byRow) if (k.y === y) { row = k; break; }
        if (!row) {
          if (byRow.length > 0) {
            const prev = byRow[byRow.length - 1];
            const lastRight = prev.items[prev.items.length - 1].right;
            if (lastRight + r.width <= br.right + 0.01) {
              unjust = { row: byRow.length + 1, width: Math.round(r.width),
                room: Math.round(br.right - lastRight) };
            }
          }
          row = { y: y, items: [] };
          byRow.push(row);
        }
        row.items.push(r);
      });
      return {
        groups: gs.length,
        rows: byRow.length,
        scroll: Math.round(bar.scrollWidth - bar.clientWidth),
        pastEdge: rects.length
          ? Math.round(Math.max.apply(null, rects.map((r) => r.right)) - br.right) : 0,
        hintChars: hint ? (hint.textContent || '').trim().length : 0,
        hintInside: hr ? (hr.height > 0 && hr.left >= br.left - 1 && hr.right <= br.right + 1
          && hr.bottom <= br.bottom + 1) : true,
        unjust: unjust,
      };
    }

    /** 把当前这一形的每一页签点一遍，逐页量。回 {pages:读数, bad:不合格那几页}。 */
    async function sweepRibbon(tag) {
      const names = await page.evaluate(() => Array.from(document.querySelectorAll('#ofRibbonTabs button'))
        .map((b) => (b.textContent || '').trim()).filter((t) => !!t));
      const pages = {};
      const bad = [];
      for (const n of names) {
        await clickTab(page, n);
        const o = await page.evaluate(ribbonOverflow);
        if (!o) continue;
        pages[n] = o;
        if (o.scroll > 1 || o.pastEdge > 1 || o.unjust || (o.hintChars > 0 && !o.hintInside)) {
          bad.push(Object.assign({ page: n }, o));
        }
      }
      return { tag: tag, tabs: names.length, pages: pages, bad: bad };
    }

    // pptx：那一排要有主语才挂得起来（没点着一段时 builder 交空数组，这一格根本不显形），
    // 所以先点第一段——那正是把四组撑到 1662 的那一次点击。
    await closeOffice(page);
    await openOffice(page, FX.PPTX_NAME, '.ws-slide');
    await pickPara('第一段');
    await page.waitForTimeout(500);
    const nDeck = await sweepRibbon('pptx');
    H.check(results, 'N1 pptx 每一页的控件行都装得下：横向零溢出、最右一组不出格、那句"做不到"整句在屏内，且折的那一行是被逼的',
      nDeck.bad.length === 0 && Object.keys(nDeck.pages).length > 0
      && !!nDeck.pages['开始'],
      JSON.stringify({ tabs: nDeck.tabs, pages: nDeck.pages, bad: nDeck.bad }));

    // xlsx：'开始'那一排在第四组（边框）加上来之后实测两行——这一条要抓的不是"几行"，
    // 而是"每一行都是装不下了才换的"，那一判据在 sweepRibbon 的 ④ 里逐页量。
    await closeOffice(page);
    await openOffice(page, FX.XLSX_NAME, 'td.ws-cell');
    await page.evaluate(() => {
      const td = document.querySelector('#ofPaper td.ws-cell[data-ref="A2"]');
      if (td) td.click();
    });
    await page.waitForTimeout(500);
    const nSheet = await sweepRibbon('xlsx');
    H.check(results, 'N2 xlsx 每一页同样零溢出、最右一组不出格、那句"做不到"在屏内，且折的那一行是被逼的',
      nSheet.bad.length === 0 && !!nSheet.pages['开始'],
      JSON.stringify({ tabs: nSheet.tabs, pages: nSheet.pages, bad: nSheet.bad }));

    // docx：这一族的'开始'是**两排并存**（08f 那条工具栏 + 15e 那条补充排），补充排里那几组
    // 比 pptx 还多；它此前同样靠横向滚动。2026-11-04 按参照项目图2 删掉了补充排末尾
    // 那句说明，这一页只剩六组——这一族量的还是「每页装得下、灰字在屏内」，
    // 别读成「开始页必须有一句说明」。
    await closeOffice(page);
    await openOffice(page, FX.DOCX_NAME, '.wp-sec');
    const nDoc = await sweepRibbon('docx');
    H.check(results, 'N3 docx 每一页同样零溢出，各页那句灰字说明整句在屏内（「开始」那一排已按图2 只剩六组，没有说明带）',
      nDoc.bad.length === 0 && !!nDoc.pages['开始'] && !!nDoc.pages['插入'] && !!nDoc.pages['布局'],
      JSON.stringify({ tabs: nDoc.tabs, pages: nDoc.pages, bad: nDoc.bad }));

    // ══ Z docx 批注（word/comments.xml + commentsExtended.xml）：气泡坐在右侧、避让排得开、缺口如实说 ══
    //
    // 这一族为什么必须进套件（Go 侧那二十八条读侧用例与那条跨语言围栏各钉不住的那半）：
    //   读侧用例吃的是 HTML 子串——钉得住「发没发出这一枚 span、字段值对不对」，钉不住
    //   「这枚 span 在屏幕上落在哪」；围栏钉得住「JS 里没写死 8 与 260」，钉不住
    //   「08e 那一趟避让到底跑没跑」。批注这一族坏得最狠的三种恰好全在屏幕上：
    //   ① 气泡压住正文（left:100% 被改成 left:0、或 margin-left 被删）——一份带批注的文档在
    //      预览里就读不下去了，而字数、大纲、警告照旧，控制台干净；
    //   ② 同页多枚气泡叠成一叠（避让那一趟被摘掉）——三条批注看着像一条；
    //   ③ 右侧那一栏压根没让出来（08e 那一趟整条没跑）——260pt 的气泡压在正文上或超出可视区，
    //      症状是「批注看不见」，而字数、大纲、警告照旧，控制台干净。
    //   另两条只有浏览器给得出：08g 那两处豁免（气泡里的字不是正文，而描了底色的正文必须是
    //   正文——两半都要量，少一半就是「数据没显示」与「字数比 Word 多」），
    //   以及「回复折进父串那一枚气泡、不另起一枚」。
    //
    // 判据一律量矩形与文本，不复述几何数：8pt/260pt 的唯一出处是 Go 的常量
    //   （docx_comments_html.go 的 cmtGapRightPt / cmtWidthPt）。让开的那一枚数是拿气泡自己的
    //   margin-left 现量回来的，这里再抄一遍 8 就是第二把尺子——后端改了数而这里没跟着改时，
    //   画面上只是「气泡离纸面远了一点」，没有任何一条判据会红。
    await closeOffice(page);
    await openOffice(page, FX.CMT_NAME, '.wp-sec');
    // 排页与气泡落位都在 08e 那条 `document.fonts.ready` + 双 rAF 之后才落定，
    // 而 fmNavBuild（大纲栏）挂在它们 resolve 之后：栏里有东西＝这一趟坐标已经量完。
    // 不等就直接量的坏法很难查：纸面先画出来（后端的那棵 .wp-sec 就在）、
    // 而气泡还停在后端发的 top:0 上，报出来的是「避让没跑」这样一条假红。
    await waitRail(page);
    const cmtWant = {
      paras: FX.CMT_PARAS.map((p) => p.text),
      bubbles: FX.CMT_BUBBLES,
      rootsPerPara: FX.CMT_ROOTS_PER_PARAS,
      threads: FX.CMT_THREADS.map((t) => ({
        id: String(t.id), author: t.author, initials: t.initials, date: t.date,
        text: [].concat(t.text), done: !!t.done, replyOf: t.replyOf ? String(t.replyOf) : '',
      })),
    };
    const cmtGot = await page.evaluate(() => {
      const norm = (s) => String(s || '').replace(/\s+/g, '');
      const txt = (el) => (el ? String(el.textContent || '').trim() : '');
      const paras = Array.from(document.querySelectorAll('#ofPaper .wp-sec p'));
      const secs = Array.from(document.querySelectorAll('#ofPaper .wp-sec'));
      const doc = document.querySelector('#ofPaper .wp-doc');
      // 一段名下那层描了底色的正文（被批注的字）：读数＝盖住它的批注清单 + 算出来的底色。
      const tintOf = (p) => {
        const t = p.querySelector('.wp-cmt');
        return t ? { cid: t.getAttribute('data-cid') || '', bg: norm(getComputedStyle(t).backgroundColor) }
          : { cid: '', bg: '' };
      };
      const boxes = Array.from(document.querySelectorAll('#ofPaper .wp-cmt-box')).map((b) => {
        const sec = b.closest('.wp-sec');
        const sr = sec.getBoundingClientRect();
        const br = b.getBoundingClientRect();
        const host = b.parentElement;
        const hr = host.getBoundingClientRect();
        const head = b.querySelector('.wp-cmt-head');
        const reply = b.querySelector('.wp-cmt-reply');
        const borderRight = parseFloat(getComputedStyle(sec).borderRightWidth) || 0;
        return {
          cid: b.getAttribute('data-cid') || '',
          styleTop: b.style.top || '',
          anchor: b.getAttribute('data-anchor') || '',
          hostIdx: paras.indexOf(host),
          secIdx: secs.indexOf(sec),
          // 气泡左缘在这张纸的右缘之外多远（纸面右缘＝border box 的右边，减掉那一圈边框）。
          pastPaper: Math.round(br.left - (sr.right - borderRight)),
          ownGap: Math.round(parseFloat(getComputedStyle(b).marginLeft) * 100) / 100,
          width: Math.round(br.width),
          top: Math.round(br.top),
          bottom: Math.round(br.top + br.height),
          hostTop: Math.round(hr.top),
          borderLeft: norm(getComputedStyle(b).borderLeftColor),
          borderLeftWidth: getComputedStyle(b).borderLeftWidth,
          done: !!(head && head.querySelector('.wp-cmt-done')),
          author: txt(head && head.querySelector('.wp-cmt-author')),
          avatar: txt(head && head.querySelector('.wp-cmt-avatar')),
          date: txt(head && head.querySelector('.wp-cmt-date')),
          body: Array.from(b.querySelectorAll('.wp-cmt-body')).map(txt),
          replyCid: reply ? (reply.getAttribute('data-cid') || '') : '',
          replyAuthor: txt(reply && reply.querySelector('.wp-cmt-author')),
          replyText: txt(reply),
        };
      });
      const perPara = paras.map((p) => ({
        head: txt(p).slice(0, 4),
        bubbles: Array.from(p.querySelectorAll('.wp-cmt-box')).map((b) => b.getAttribute('data-cid') || ''),
        tint: tintOf(p),
      }));
      const w = document.getElementById('ofLayoutWarn');
      return {
        paras: paras.length,
        secs: secs.length,
        diag: {
          boxTops: boxes.map((b) => b.cid + '=' + b.styleTop),
          secPos: secs[0] ? secs[0].style.position : '',
          secPadVar: secs[0] ? secs[0].style.getPropertyValue('--pad-r') : '',
          docPadInline: doc ? doc.style.paddingRight : '',
          docTop: doc ? Math.round(doc.getBoundingClientRect().top) : null,
          secTop: secs[0] ? Math.round(secs[0].getBoundingClientRect().top) : null,
        },
        boxes: boxes,
        perPara: perPara,
        docPadRight: doc ? getComputedStyle(doc).paddingRight : null,
        warn: w ? { shown: w.offsetParent !== null, chars: norm(w.textContent).length, text: norm(w.textContent) } : null,
      };
    });
    H.check(results, 'Z1 夹具那五段正文与三枚气泡都在纸上（缺一枚，下面十三条就在空转）',
      cmtGot.paras === cmtWant.paras.length && cmtGot.perPara.length === cmtWant.paras.length
      && cmtGot.boxes.length === cmtWant.bubbles,
      JSON.stringify({ paras: cmtGot.paras, secs: cmtGot.secs, boxes: cmtGot.boxes.length,
        wantParas: cmtWant.paras.length, wantBubbles: cmtWant.bubbles, diag: cmtGot.diag }));

    // 左缘那一判是两半：pastPaper ≥ 0（不许压住纸面）与「让开的距离＝它自己写的那枚
    // margin-left」。把 left:100% 改成 left:0 时前一半红；只删 margin-left 时后一半红
    // （气泡正好贴着纸边）。两半合起来才是参考侧那句 rx=doc_w+8 在屏幕上的形状。
    const z2bad = cmtGot.boxes.filter((b) => !(b.pastPaper >= 0 && Math.abs(b.pastPaper - b.ownGap) <= 1));
    H.check(results, 'Z2 每一枚气泡都坐在这张纸的右缘之外，且让开的那一枚数量回来就是它自己的 margin-left（这里没有第二把尺子）',
      z2bad.length === 0, JSON.stringify({
        bad: z2bad,
        all: cmtGot.boxes.map((b) => ({ cid: b.cid, pastPaper: b.pastPaper, ownGap: b.ownGap, width: b.width })),
      }));

    // 同页逐枚比下一枚的上沿与上一枚的下沿；再比每一枚的上沿与它所锚那一段的上沿。
    // 摘掉 08e 那一趟避让的坏法是「三枚全停在 top:0」——后端发的就是 top:0，于是两条同红：
    // 它们互相重叠，且第 2、3 段那两枚浮在正文之上。
    const z3bySec = {};
    cmtGot.boxes.forEach((b) => { (z3bySec[b.secIdx] = z3bySec[b.secIdx] || []).push(b); });
    const z3overlap = [];
    Object.keys(z3bySec).forEach((k) => {
      const list = z3bySec[k];
      for (let i = 1; i < list.length; i++) {
        if (list[i].top < list[i - 1].bottom) {
          z3overlap.push({ cid: list[i].cid, top: list[i].top, prevCid: list[i - 1].cid, prevBottom: list[i - 1].bottom });
        }
      }
    });
    const z3above = cmtGot.boxes.filter((b) => b.top < b.hostTop - 1);
    H.check(results, 'Z3 同页相邻两枚不重叠、也没有一枚浮在自己那一段的上沿之上——08e 那一趟避让真的跑了',
      z3overlap.length === 0 && z3above.length === 0, JSON.stringify({
        overlap: z3overlap, above: z3above,
        rows: cmtGot.boxes.map((b) => ({ cid: b.cid, sec: b.secIdx, top: b.top, bottom: b.bottom, hostTop: b.hostTop })),
      }));

    const z4got = cmtGot.perPara.map((p) => p.bubbles.join(' '));
    const z4want = cmtWant.rootsPerPara.map((a) => a.join(' '));
    H.check(results, 'Z4 逐段名下该画的气泡与夹具那份清单逐段同判：第 4 段两枚完全重叠的区间只挂父串一枚，第 5 段那条悬空引用一枚不挂',
      JSON.stringify(z4got) === JSON.stringify(z4want), JSON.stringify({ got: z4got, want: z4want }));

    const z5want = ['', '1', '2', '3', '9'];
    const z5got = cmtGot.perPara.map((p) => p.tint.cid);
    H.check(results, 'Z5 底色只描被批注的那四段（第 1 段根本没有那一层），第 4 段按 root 去重成一枚——不是 3 与 4 两枚',
      JSON.stringify(z5got) === JSON.stringify(z5want)
      && cmtGot.perPara[0].tint.bg === ''
      && cmtGot.perPara.slice(1).every((p) => !!p.tint.bg && p.tint.bg !== 'rgba(0,0,0,0)'),
      JSON.stringify({ got: z5got, bg: cmtGot.perPara.map((p) => p.tint.bg) }));

    // 字数：气泡里那几段批注文字一个都不许吃进去。这一条与 U7（列表标记）是同一条豁免的两半：
    // 标记是界面上加的，气泡里的字是别人写的，两者都不是这份文档的正文；
    // 而段上那层描了底色的正文照旧要算（Z5 已钉它真的在纸上）。
    await page.waitForFunction(() => {
      const t = (document.getElementById('ofStatusWords') || {}).textContent || '';
      return t !== '—' && /\d/.test(t);
    }, { timeout: 10000 }).catch(() => { /* 由下面的判据报红 */ });
    const cmtWordsText = await page.evaluate(() => (document.getElementById('ofStatusWords') || {}).textContent);
    const cmtWordsWant = FX.officeExpectedWords(FX.CMT_PARAS);
    H.check(results, 'Z6 状态栏字数＝五段正文按同一把尺子现算的 ' + cmtWordsWant +
      ' 字，三枚气泡里的批注文字一个都没吃进去',
      parseInt(String(cmtWordsText || '').replace(/[^0-9]/g, ''), 10) === cmtWordsWant,
      JSON.stringify({ got: cmtWordsText, want: cmtWordsWant }));

    // 查找那两半必须一起量：只搜气泡里的字会红在「豁免过头」那一侧（正文搜不到），
    // 只搜正文会放过「豁免整条没了」（界面上多出一串不属于文档的命中）。
    const cmtFind = await page.evaluate(async () => {
      const run = async (q) => {
        const box = document.getElementById('ofFindBox');
        const input = box && (box.matches('input') ? box : box.querySelector('input'));
        if (!input) return { err: 'no-find-input' };
        input.value = q;
        input.dispatchEvent(new Event('input', { bubbles: true }));
        await new Promise((r) => setTimeout(r, 700));
        return {
          count: (document.getElementById('ofFindCount') || {}).textContent || '',
          marks: document.querySelectorAll('#ofPaper mark.fm-find-hit').length,
        };
      };
      const bubbleWord = await run('批注甲');
      const tintedWord = await run('盖住');
      await run('');
      return { bubbleWord: bubbleWord, tintedWord: tintedWord };
    });
    H.check(results, 'Z7 页内查找：气泡里的「批注甲」回无匹配，描了底色的正文里「盖住」照旧命中——豁免只剔气泡，不剔被批注的字',
      !cmtFind.bubbleWord.err && cmtFind.bubbleWord.count === '无匹配' && cmtFind.bubbleWord.marks === 0
      && /[1-9]/.test(cmtFind.tintedWord.count) && cmtFind.tintedWord.marks > 0,
      JSON.stringify(cmtFind));

    const z8got = cmtGot.boxes.map((b) => b.cid + (b.done ? '1' : '0')).sort();
    const z8want = cmtWant.threads.filter((t) => !t.replyOf)
      .map((t) => t.id + (t.done ? '1' : '0')).sort();
    H.check(results, 'Z8「已解决」只出现在 commentsExtended 里那条 done=1 的批注头上（夹具里是 cid 2），另两枚不跟着亮',
      JSON.stringify(z8got) === JSON.stringify(z8want), JSON.stringify({ got: z8got, want: z8want }));

    const cmtParent = cmtGot.boxes.filter((b) => b.cid === '3')[0] || {};
    const cmtReplyThread = cmtWant.threads.filter((t) => t.replyOf === '3')[0] || {};
    H.check(results, 'Z9 回复折进父串那一枚气泡（作者与正文都在它名下），纸面上不再为它多画一枚 cid 4 的气泡',
      !!cmtReplyThread.id && cmtParent.replyCid === cmtReplyThread.id
      && cmtParent.replyAuthor === cmtReplyThread.author
      && String(cmtParent.replyText || '').indexOf(cmtReplyThread.text[0]) >= 0
      && cmtGot.boxes.filter((b) => b.cid === '4').length === 0,
      JSON.stringify({ parent: cmtParent, reply: cmtReplyThread,
        cids: cmtGot.boxes.map((b) => b.cid) }));

    // 日期那串是从文件里的 w:date 现推的尺子：截到分、T 换成空格、末尾那枚 Z 明写成 UTC。
    // 刻意不用 Date 解析——一旦解析，本机时区就会参与换算，而那条变异（把 UTC 换成本地）
    // 正好会跟着一起换，判据就永远绿。参考侧同样原样显示那串（main.rs:2652 的 date）。
    const cmtFirstBox = cmtGot.boxes.filter((b) => b.cid === cmtWant.threads[0].id)[0] || {};
    const cmtT1 = cmtWant.threads[0];
    const cmtDateWant = cmtT1.date.slice(0, 10) + ' ' + cmtT1.date.slice(11, 16)
      + (/Z$/.test(cmtT1.date) ? ' UTC' : '');
    H.check(results, 'Z10 气泡头上那三枚读数逐字来自文件（作者、头像缩写、日期），日期没有被换算成本机时区',
      cmtFirstBox.author === cmtT1.author && cmtFirstBox.avatar === cmtT1.initials
      && cmtFirstBox.date === cmtDateWant,
      JSON.stringify({ got: { author: cmtFirstBox.author, avatar: cmtFirstBox.avatar, date: cmtFirstBox.date },
        want: { author: cmtT1.author, avatar: cmtT1.initials, date: cmtDateWant } }));

    const cmtTwoBox = cmtGot.boxes.filter((b) => b.cid === '2')[0] || {};
    const cmtT2 = cmtWant.threads.filter((t) => t.id === '2')[0] || {};
    H.check(results, 'Z11 两条正文段的那条批注，在气泡里逐段各占一行（作者敲的那次回车不许在画面上消失）',
      cmtT2.text.length === 2 && (cmtTwoBox.body || []).length === cmtT2.text.length
      && (cmtTwoBox.body || []).join('|') === cmtT2.text.join('|'),
      JSON.stringify({ got: cmtTwoBox.body, want: cmtT2.text }));

    // 缺口那句要在页面上看得见：夹具第 5 段引了一条部件里不存在的批注（描底色、不画气泡），
    // 而「为什么这里少一枚气泡」只有那句解释得了。判据刻意只认「提示条显形、且提到了批注」
    // 加上那枚悬空 cid 的结构读数——不复述产品那句文案，改了措辞不会假红。
    H.check(results, 'Z12 那条悬空引用在页面上有交代：版式提示条显形并点到批注，而纸上没有为它画一枚空气泡',
      !!cmtGot.warn && cmtGot.warn.shown === true && cmtGot.warn.chars > 0
      && cmtGot.warn.text.indexOf('批注') >= 0
      && cmtGot.perPara[4].bubbles.length === 0 && cmtGot.perPara[4].tint.cid === '9',
      JSON.stringify({ warn: cmtGot.warn, last: cmtGot.perPara[4] }));

    // 右侧那条留白：带批注这一份必须真的让出来（否则 260pt 的气泡压到纸上或切出可视区），
    // 换一份没有批注的文档要收回 0——08e 那句 paddingRight='' 就是这一条，漏了的坏法是
    // 「上一份文档的空白留在这一份纸上」，而它只在同一宿主的第二次打开时才现形。
    await closeOffice(page);
    await openOffice(page, FX.DOCX_NAME, '.wp-sec');
    // 排页与气泡落位都在 08e 那条 `document.fonts.ready` + 双 rAF 之后才落定，
    // 而 fmNavBuild（大纲栏）挂在它们 resolve 之后：栏里有东西＝这一趟坐标已经量完。
    // 不等就直接量的坏法很难查：纸面先画出来（后端的那棵 .wp-sec 就在）、
    // 而气泡还停在后端发的 top:0 上，报出来的是「避让没跑」这样一条假红。
    await waitRail(page);
    const cmtPlainPadAfter = await page.evaluate(() => {
      const d = document.querySelector('#ofPaper .wp-doc');
      return d ? { pad: getComputedStyle(d).paddingRight, inline: d.style.paddingRight,
        boxes: document.querySelectorAll('#ofPaper .wp-cmt-box').length } : null;
    });
    // 这一条量的是用户看得见的那句承诺：没有批注的文档，不为上一份让出半栏白。
    // 判据刻意写成「比带批注那份窄」而不是「等于 0」：.wp-doc 自己有一条缺省内距
    // （20 片那条 padding），换完文件之后算出来的就是它——写 === 0 会把这份文档自己的
    // 缺省一起判红，那是尺子的错不是产品的错。
    // 至于 08e 里那句 paddingRight='' 的复位：一次换文件会重建整棵 .wp-doc
    // （fmLayoutShell 先 pane.innerHTML=''），屏幕上不可能留着旧内距，所以那条复位归围栏
    // 静态钉（数它在这一片里），不在这里充数。
    H.check(results, 'Z13 右侧留白随批注走：带批注那份真的让出一栏，换回没有批注那份就回到这份文档自己的缺省（inline 一条不剩）',
      parseFloat(cmtGot.docPadRight) > 0
      && !!cmtPlainPadAfter && cmtPlainPadAfter.boxes === 0
      && cmtPlainPadAfter.inline === ''
      && parseFloat(cmtPlainPadAfter.pad) < parseFloat(cmtGot.docPadRight),
      JSON.stringify({ withCmt: cmtGot.docPadRight, plain: cmtPlainPadAfter }));

    // 配色档位按文件里顶层串的次序给（Go 侧那条围栏钉住「不许按作者 hash」）。
    // 屏幕上量得出的是「三枚气泡的左边线两两不同、被三条已知串盖住的那三段底色也两两不同」
    // ——恒同一档的坏法（colorOf 忽略 id）在子串判据里看不出来：串还在，只是色全成了一枚。
    // 第 5 段那枚悬空引用刻意不在底色这一族里数：它没有顶层位次（部件里没这条），
    // 落的是色板第 0 档，与 cid 1 同色——那是「未知 id」那一档的既成形状，不是串序的证据。
    const z14colors = cmtGot.boxes.map((b) => b.borderLeft);
    const z14tints = [1, 2, 3].map((i) => cmtGot.perPara[i].tint.bg);
    H.check(results, 'Z14 三枚气泡的左边线色两两不同、被三条已知批注盖住的那三段底色也两两不同（档位随串序走，不是恒同一档），左边线不是 0 宽',
      z14colors.length === 3 && new Set(z14colors).size === 3
      && z14tints.length === 3 && new Set(z14tints).size === 3
      && cmtGot.boxes.every((b) => b.borderLeftWidth && b.borderLeftWidth !== '0px'),
      JSON.stringify({ lines: z14colors, tints: z14tints,
        widths: cmtGot.boxes.map((b) => b.borderLeftWidth) }));

    // ══ V xlsx 行分组（分级显示）：折叠钮 ══
    // 分组区间那条算法**不在这里当尺子**：它由 Go 侧那本差分账钉着（src/internal/sheetproc/
    // testdata/outline_golden.txt，841 格，裁判是把参考项目那份 calc_outline.rs 现编译成的 exe）。
    // 这一组判据量的是那条算法的读数有没有一路走到页面上，以及点下去动的是不是它声明的那几行。
    // 「钮画在明细行上」「展开外层时把内层刚折住的明细放出来」这两种坏法，后端单测全绿也照样能在
    // 用户眼前成立——只有真页面上看得见。
    await closeOffice(page);
    await openOffice(page, FX.OL_NAME, 'span.ws-ol-btn');

    /** 现读一张表的折叠状态：每一枚钮的区间／字形／那句 aria-label／它的几何，逐行的层级与 hidden 与归属，
     *  以及左边那条版式提示条的文字与高度。一切从页面上量，夹具只在脚本这一侧算期望。 */
    const readOl = (name) => page.evaluate((n) => {
      const sec = document.querySelector('section.ws-sheet[data-sheet="' + n + '"]');
      if (!sec) return { err: 'no-sheet:' + n };
      const btns = Array.from(sec.querySelectorAll('span.ws-ol-btn')).map((s) => {
        const r = s.getBoundingClientRect();
        const q = s.closest('th').getBoundingClientRect();
        return {
          row: Number(s.closest('tr').getAttribute('data-row')),
          sum: Number(s.getAttribute('data-ol-sum')),
          start: Number(s.getAttribute('data-ol-start')),
          end: Number(s.getAttribute('data-ol-end')),
          glyph: (s.textContent || '').trim(),
          label: s.getAttribute('aria-label'),
          collapsed: s.getAttribute('data-ol-collapsed'),
          moved: s.getAttribute('data-ol-rows'),
          w: r.width, h: r.height,
          gapRight: q.right - r.right,
          thBorderRight: parseFloat(getComputedStyle(s.closest('th')).borderRightWidth) || 0,
          dy: (r.top + r.height / 2) - (q.top + q.height / 2),
          shown: r.height > 0 && r.width > 0,
        };
      });
      const rows = Array.from(sec.querySelectorAll('tr[data-row]')).map((tr) => {
        const th = tr.querySelector('th.ws-row-head');
        return {
          r: Number(tr.getAttribute('data-row')),
          lv: th ? Number(th.getAttribute('data-ol-level')) : -1,
          hidden: tr.hasAttribute('hidden'),
          by: tr.getAttribute('data-ol-by'),
        };
      });
      const warn = document.getElementById('ofLayoutWarn');
      return {
        btns: btns, rows: rows,
        warnText: warn ? (warn.textContent || '').replace(/\s+/g, ' ') : '',
        warnH: warn ? warn.getBoundingClientRect().height : 0,
      };
    }, name);

    /** 按汇总行号点那一枚钮：真 click 事件，走 #ofPaper 上那一条常驻监听（不是直接调函数）。 */
    const olFire = (sheet, sum, kind) => page.evaluate((a) => {
      const sel = 'section.ws-sheet[data-sheet="' + a.s + '"] span.ws-ol-btn[data-ol-sum="' + a.n + '"]';
      const b = document.querySelector(sel);
      if (!b) return { err: 'no-btn:' + a.n };
      if (a.k === 'key') {
        b.focus();
        b.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true, cancelable: true }));
      } else {
        b.click();
      }
      return {
        moved: b.getAttribute('data-ol-rows'),
        glyph: (b.textContent || '').trim(),
        label: b.getAttribute('aria-label'),
        collapsed: b.getAttribute('data-ol-collapsed'),
        focused: document.activeElement === b,
      };
    }, { s: sheet, n: sum, k: kind });

    const between = (x, a, b) => x.rows.filter((k) => k.r >= a && k.r <= b);
    const hiddenAll = (x, a, b) => between(x, a, b).length === b - a + 1
      && between(x, a, b).every((k) => k.hidden);
    const hiddenNone = (x, a, b) => between(x, a, b).every((k) => !k.hidden);
    const hiddenRows = (x) => x.rows.filter((k) => k.hidden).map((k) => k.r).join(',');
    const claimedBy = (x, a, b, who) => between(x, a, b).every((k) => k.by === String(who));
    const strayBy = (x) => x.rows.filter((k) => k.by).map((k) => k.r + ':' + k.by).join(',');
    const key = (g) => [g.sum, g.start, g.end].join('-');
    const span = (g) => g.end - g.start + 1;
    const rangeJoin = (a, b) => { const out = []; for (let r = a; r <= b; r++) out.push(r); return out.join(','); };

    const below = await readOl(FX.OL_SHEET_BELOW);
    H.check(results, 'V1 「汇总在明细下方」那张表：钮的枚数与逐枚区间＝夹具声明的那几组，且每一枚都画在汇总行上' +
      '（不是明细行上——参考那条判据是「本行层级 < 下一行层级」，方向读反钮就落到明细头上）',
      below.btns.map(key).join(',') === FX.OL_GROUPS_BELOW.map(key).join(',')
      && below.btns.every((b) => b.row === b.sum && b.sum > b.end),
      JSON.stringify({ want: FX.OL_GROUPS_BELOW.map(key), got: below.btns.map((b) => key(b) + '@row' + b.row) }));

    const drawnBelow = FX.OL_LEVELS_BELOW.map((lv, i) => [i + 1, lv])
      .filter((x) => FX.OL_HIDDEN_ROWS.indexOf(x[0]) < 0);
    H.check(results, 'V2 行号格上的 data-ol-level 逐行＝文件里那一行写的 outlineLevel' +
      '（画出来的行一行不差，含层级 0 的那些；隐藏行不上纸是既有口径，所以比的是可见的那几行）',
      below.rows.length === drawnBelow.length
      && drawnBelow.every((x, k) => !!below.rows[k] && below.rows[k].r === x[0] && below.rows[k].lv === x[1]),
      JSON.stringify({ want: drawnBelow, got: below.rows.map((x) => [x.r, x.lv]) }));

    const cGone = FX.OL_COLLAPSED_BELOW[0];
    H.check(results, 'V5 文件里就整组藏着的那一组（明细 ' + cGone.start + '-' + cGone.end + ' 行带 hidden="1"）一枚钮都不许有，' +
      '而提示条要把「有几组是文件里就折着的」说出来且量得见（画一枚点开变不出内容的钮就是假旋钮）',
      below.btns.every((b) => b.sum !== cGone.sum) && !below.err
      && below.warnText.indexOf('另有 ' + FX.OL_COLLAPSED_BELOW.length + ' 组在文件里就是折叠状态') >= 0
      && below.warnH > 0,
      JSON.stringify({ sums: below.btns.map((b) => b.sum), warnH: below.warnH, warn: below.warnText.slice(0, 220) }));

    const gGeom = below.btns[0];
    H.check(results, 'V7 钮的几何照参考项目画它的那一条：方形、贴在行号格那条格线以内 1px、垂直居中' +
      '（源: slint-shell/src/main.rs:1869-1876 的 btn_margin=1 与 bx=cw-btn-margin、by=(ch-btn)/2）。' +
      '外沿差量的是「行号格自己那条右边框 + 1px 外边距」两枚相加——边框宽当场现量，不抄一个数',
      !!gGeom && gGeom.shown && Math.abs(gGeom.w - gGeom.h) < 0.5
      && near(gGeom.gapRight, gGeom.thBorderRight + 1, 0.6) && Math.abs(gGeom.dy) <= 1,
      JSON.stringify(gGeom));

    const g0 = FX.OL_GROUPS_BELOW[0];
    const fold0 = await olFire(FX.OL_SHEET_BELOW, g0.sum, 'click');
    const af0 = await readOl(FX.OL_SHEET_BELOW);
    H.check(results, 'V3 折下去：只动这一组声明的那几行（别的行一枚不许被折），钮报得出动了几行、字形换成 + 、那句话说的是展开',
      fold0.moved === String(span(g0)) && fold0.glyph === '+' && fold0.collapsed === '1'
      && /^展开/.test(fold0.label || '')
      && hiddenAll(af0, g0.start, g0.end) && hiddenRows(af0) === rangeJoin(g0.start, g0.end),
      JSON.stringify({ btn: fold0, hidden: hiddenRows(af0), want: rangeJoin(g0.start, g0.end),
        by: strayBy(af0) }));

    const unfold0 = await olFire(FX.OL_SHEET_BELOW, g0.sum, 'click');
    const au0 = await readOl(FX.OL_SHEET_BELOW);
    H.check(results, 'V3 点回来：那几行一行不少地回来、归属记号清干净、字形与那句 aria-label 换回折叠',
      unfold0.moved === String(span(g0)) && unfold0.glyph === '\u2212' && unfold0.collapsed === '0'
      && /^折叠/.test(unfold0.label || '')
      && hiddenNone(au0, g0.start, g0.end) && strayBy(au0) === '',
      JSON.stringify({ btn: unfold0, hidden: hiddenRows(au0), stray: strayBy(au0) }));

    // 嵌套那一组：外层区间罩得住内层（连内层的汇总行一起）。两本账的口径是「折叠只隐此刻可见的行、
    // 展开只放自己记上的那几行」——少一句，外层折一次再展一次，内层刚折的明细就全冒出来了。
    const inner = FX.OL_GROUPS_BELOW[1];
    const outer = FX.OL_GROUPS_BELOW[2];
    await olFire(FX.OL_SHEET_BELOW, inner.sum, 'click');
    const foldOuter = await olFire(FX.OL_SHEET_BELOW, outer.sum, 'click');
    const afo = await readOl(FX.OL_SHEET_BELOW);
    const outerOnly = outer.end - inner.end; // 内层折过之后，外层这一趟真的能动的只有内层区间之外那几行
    H.check(results, 'V4 内层先折、外层再折：外层只隐「此刻还看得见」的那几行，汇总行自己留在原地——' +
      '内层折住的那几行既不重写归属、也不计进这一趟（照 collapse_group 递 currently_hidden_fn 那一条）',
      foldOuter.moved === String(outerOnly) && hiddenAll(afo, outer.start, outer.end)
      && claimedBy(afo, inner.start, inner.end, inner.sum)
      && claimedBy(afo, inner.end + 1, outer.end, outer.sum)
      && hiddenNone(afo, outer.sum, outer.sum), // 汇总行自己不许被自己这一枚折掉
      JSON.stringify({ moved: foldOuter.moved, want: outerOnly, by: strayBy(afo),
        hidden: hiddenRows(afo) }));

    const unfoldOuter = await olFire(FX.OL_SHEET_BELOW, outer.sum, 'click');
    const auo = await readOl(FX.OL_SHEET_BELOW);
    H.check(results, 'V4 展开外层：只放外层自己记上的那一行，内层折住的那几行必须**还藏着**' +
      '（参考那边为此留了两本账 hidden_rows / collapsed_groups，展开一组不许把别的原因藏着的行放出来）',
      unfoldOuter.moved === String(outerOnly) && hiddenNone(auo, inner.end + 1, outer.end)
      && hiddenAll(auo, inner.start, inner.end) && claimedBy(auo, inner.start, inner.end, inner.sum),
      JSON.stringify({ moved: unfoldOuter.moved, hidden: hiddenRows(auo), by: strayBy(auo) }));

    const unfoldInner = await olFire(FX.OL_SHEET_BELOW, inner.sum, 'click');
    const aui = await readOl(FX.OL_SHEET_BELOW);
    H.check(results, 'V4 再展开内层：两本账都归零，整张表回到刚打开那一页的样子（一行不留 hidden、一行不留归属）',
      unfoldInner.moved === String(span(inner)) && hiddenRows(aui) === '' && strayBy(aui) === '',
      JSON.stringify({ btn: unfoldInner, hidden: hiddenRows(aui), by: strayBy(aui) }));

    const above = await readOl(FX.OL_SHEET_ABOVE);
    H.check(results, 'V6 outlinePr@summaryBelow="0" 那张表：区间照声明、每一枚钮都画在明细**上方**的汇总行上' +
      '（折叠方向是从文件里读的，两条方向各画一枚钮才对得上 Excel 自己那两排加减号）',
      above.btns.map(key).join(',') === FX.OL_GROUPS_ABOVE.map(key).join(',')
      && above.btns.every((b) => b.row === b.sum && b.sum < b.start),
      JSON.stringify({ want: FX.OL_GROUPS_ABOVE.map(key), got: above.btns.map((b) => key(b) + '@row' + b.row) }));

    const keyFold = await olFire(FX.OL_SHEET_BELOW, g0.sum, 'key');
    const afk = await readOl(FX.OL_SHEET_BELOW);
    H.check(results, 'V8 键盘那一趟：Tab 走得到焦点，Space 落在钮上同样折得动（role=button 不是一句装饰）',
      keyFold.focused === true && keyFold.moved === String(span(g0)) && keyFold.glyph === '+'
      && hiddenRows(afk) === rangeJoin(g0.start, g0.end),
      JSON.stringify({ btn: keyFold, hidden: hiddenRows(afk) }));
    await olFire(FX.OL_SHEET_BELOW, g0.sum, 'key');

    // console 那一条尺子唯一的例外就是 W5：那次 400 **是判据本身**（后端按设计拒发），
    // 而浏览器对任何 4xx 都替页面叫一声 Failed to load resource。预算按「真被拒了几次」给，
    // 并要求用完——没用完＝W5 其实没打到服务器，多吃＝有一条没解释的错。两边都不许静默。
    let errBudget = w5Refused ? 1 : 0;
    const strayErrors = [];
    for (const t of h.errors) {
      if (errBudget > 0 && /Failed to load resource.*400/i.test(t)) { errBudget--; continue; }
      strayErrors.push(t);
    }
    H.check(results, 'console.error = 0（办公窗那一路除 W5 故意挨的那一次 400 之外一次都没叫过，且那次预算必须用完）',
      strayErrors.length === 0 && errBudget === 0,
      JSON.stringify({ stray: strayErrors.slice(0, 3), budget: errBudget, w5Refused }));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, JSON.stringify(h.pageErrors.slice(0, 3)));
  } catch (e) {
    H.check(results, '脚本执行未抛异常', false, String(e && e.stack ? e.stack : e));
  } finally {
    await H.finish(results, browser);
  }
})();
