// 断言：节点弹窗里那栏「模板」（简历模板库）在真浏览器 + 真服务 + 真磁盘 + 真模型替身上是完整一条闭环。
//
// 2026-10-23 这一颗钮改了语义：原来「上传新模板」＝原样落盘；现在「上传 HTML 文档」＝交后台 agent
// （internal/resume/tplimport）整理成「模板语法 + 配套数据 JSON」**两份**，同步等，不成功什么都不写。
// 为什么值得单独一套（Go 侧 handler 17 条 + 跨语言围栏若干都查不到这些）：
// 静态围栏量「键名/标签/接线在不在」，量不到下面这几件只有真进程才暴露的事——
//   1. 两份产物真的落到**全局模板库**（<数据根>/template/）下——不是进程 cwd，
//      也不是该员工的工作目录（2026-10-24 改址：新增模板与内置那 9 套一视同仁），
//      删模板时那份 JSON 跟着消失（留一枚孤儿，下次同名上传就会带上上一份的数据）；
//   2. 档判得对且两档产物不同：传「已经是模板」的那份 ⇒ 盘上仍是上传原文（模型交的模板被丢弃）、
//      只多出配套数据；传「成品文档」那份 ⇒ 盘上是 agent 整理出来的那一份（原文里的内容串不在）；
//   3. 面板上那句提示词真的到了模型（multipart 字段名对了但值是空的，界面上完全看不出来）；
//   4. 不合格那一轮真的被回贴重问（替身第一轮故意交一份空对象数据，
//      第二轮请求里必须看得见「一个非空的值都没有」那句回贴——2026-10-24 导入链通用化之后
//      不再拿「缺 basic.name」这类简历必填项当退回理由，回贴改由通用校验 ValidateDocData 产出，
//      而账面 attempts 也得是 2）；
//   5. 同步等待期间面板写着「正在整理「<文件名>」…」（2026-10-24 起那一句带文件名，
//      念的不是你选的那份时一眼看得见），跑完换成回执（模式 + 轮数）；
//      传完即选中、theme 跟着走——发出去就返回、界面一句不吭的那一套不算这条闭环；
//   6. 点中带配套数据的模板那一行，数据格里是 agent 整出来的那一份（不是面板那份写死样例）。
//   7. 那颗入口住在一张**铺满整片面板的录入表单**里（2026-10-23 用户两次截图裁定：先「不再常驻左栏底、
//      收进一张可关的浮层」，同日改判「不采用弹出窗，用 modal-box 样式录入框、覆盖整片右栏、提示词录入为
//      memo、这功能是**根据上传文档生成 HTML 模板**」；2026-10-25 第四条裁定「建界面要覆盖在一整块
//      区域上」＝整片 .rtp-body，左栏模板库那一列也一起盖住）。这一族量五件事：右键「新建模板」点开
//      （2026-10-24 第三条裁定：栏顶那枚常驻「+」整撤，入口只在这一族里出现一次）、✕ 与页脚
//      「取消」关掉、收起不清草稿、整理成功自动收起、**表单四边包住 .rtp-body（左栏模板库 + 页签 + 两格
//      内容都在里面）而那句 .rtp-notice 留在表单下沿之外**——最后这条只能按几何量，只数 DOM 里有没有
//      那张表单，「居中一小块」的旧形状与「铺满」是同一个读数。Go 那侧的跨语言围栏只能钉字符串接线
//      （少了 .rtp-upload-form[hidden] 那条样式它就查不出来）。
//   8. 提交只认页脚那颗「生成 HTML 模板」：选完文件那一刻替身的账必须是 0 次（界面此刻什么都没变，
//      这一条只能从替身侧量，DOM 上「选完即发」与「点钮才发」是同一个样子）。
//
// 另外两条反向断言钉的是 2026-10-21 用户裁定的另外两半：工具栏上那颗「简历模板」按钮、
// 以及「配置」栏里那枚手抄主题下拉——都被这栏覆盖掉了，顺手补回就会出现两个入口/两本账。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
const fs = require('fs');
const path = require('path');
const H = require('./lib/harness.js');
// 替身那份夹具从这里取（它同时是假模型剧本的输入）：两侧共用一份常量，
// 抄第二份就会漂——「断言里改成了另一个姓名，于是永远验不到真落盘的那一份」。
const FI = require('./fake_llm_resume_import.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WS = process.env.MOWEN_E2E_WS;
// ROOT＝数据根（--rootDir）。2026-10-24 起模板库不再按员工分家：新增模板落在全局模板库
// （与内置那 9 套一视同仁），不再在该员工工作目录下。
// 断言侧必须跟着指这一处——还指工作目录的那一次会把「改址成功」读成「盘上什么都没有」。
// 2026-10-27 数据根排一次「work 一圈」：那一族四口子（temp / template / uploads / tempagentloop）
// 一起搬进 <数据根>/work/ 下面，模板库因此是 **<数据根>/work/template/**。
// 唯一的真出处是 render.go 里那句 filepath.Join(baseDir, common.WorkDirName, common.TemplateDirName)，
// 这里跟着它指——指回根层那一版的后果不是红，是**假绿**：文件从来就不在，
// 「盘上那份随之消失」那两格会因为它读不到而一起通过（本轮实测：整套 6 格盘上判据静默失血）。
const ROOT = process.env.MOWEN_E2E_ROOT;
const WID = process.argv[2];
// FAKE_BASE 替身的旁路账本地址（run 脚本把它的端口传进来）：
// 「模型被叫了几次、收到的是哪颗工具名、回贴里点了什么名」只有它自己知道，服务端的日志里查不到。
const FAKE_BASE = 'http://127.0.0.1:' + (process.env.MOWEN_FAKE_PORT || '8450');

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 两枚夹具，各走一档：
//   · TPL 带 {{.Basic.Name}} 且解析得过 ⇒ Classify=template ⇒ 工具 save_resume_data，模板原样保留；
//   · DOC 是一份成品简历（内容写死在页面里、一处 {{}} 都没有）⇒ Classify=convert ⇒ 工具 save_resume_template。
// 两枚各带一只只属于它的串（MARKER / PLAIN_ONLY），盘上比对就靠它们认「落的是哪一份」。
const TPL_ID = 'e2e-my-tpl';
const DOC_ID = 'e2e-plain-doc';
const MARKER = 'MY-TEMPLATE-MARKER-8842';
const TPL_FILE = path.join(WS || '.', TPL_ID + '.html');
const DOC_FILE = path.join(WS || '.', DOC_ID + '.html');
const diskPath = id => (ROOT ? path.join(ROOT, 'work', 'template', id) : '');
// libraryRootAlive 这一族所有盘上判据的**正面控制**：模板库根若指漂了一级（2026-10-27 那次
// 「work 一圈」就是这么漂的），下面那十几格「文件不在」类断言会一起**静默通过**——
// 读不到的文件当然也删不掉。所以先按同一个 diskPath 认一次出厂那份真在盘上，
// 漂了就在这里红，而不是让整套盘上账变成假绿。
const libraryRootAlive = () => fs.existsSync(diskPath('内置' + path.sep + 'classic.html'));
const tplOnDisk = () => diskPath(TPL_ID + '.html');
const tplSchemaOnDisk = () => diskPath(TPL_ID + '.schema.json');
const docOnDisk = () => diskPath(DOC_ID + '.html');
const docSchemaOnDisk = () => diskPath(DOC_ID + '.schema.json');
const readDisk = p => { try { return fs.readFileSync(p, 'utf8'); } catch (e) { return ''; } };
// PROMPT_TEXT 面板上那句整理要求。断言侧只认其中一枚串（'双栏'）而不是整句相等：
// 提示词在用户消息里会被上下文包一层，逐字相等就把「包装格式变了」读成「没发出去」。
const PROMPT_TEXT = '保留双栏布局，联系方式放到右上角';

// 替身账本：一次上传该是「首轮不合格 + 二轮扶正」两笔 import。
async function fakeCalls() {
  try {
    const r = await fetch(FAKE_BASE + '/__log');
    const j = await r.json();
    return j.calls || [];
  } catch (e) {
    return [];
  }
}
async function fakeReset() {
  try { await fetch(FAKE_BASE + '/__reset', { method: 'POST' }); return true; } catch (e) { return false; }
}
// importOnly 只看这条链的调用：画布那两套替身若在这一轮里被叫起来，会记成 other 而不是被忽略。
const importOnly = calls => calls.filter(c => c.kind === 'import');
// 面板底部那一格 + 左栏行 ids（一次 evaluate 同时取，用来判「还没整理完就不许列出来」）。
const readNotice = page => page.evaluate(() => {
  const n = document.querySelector('#alRtpHost [data-rtp="notice"]');
  return {
    text: n ? (n.textContent || '') : 'NO-NOTICE',
    rows: Array.prototype.slice.call(document.querySelectorAll('#alRtpHost [data-rtp-list]'))
      .map(x => x.getAttribute('data-rtp-list'))
  };
});
// waitForNotice 轮询到那一格出现 needle 为止。
// 必须轮询而不是读一次：上传跑完后的回执会被紧随其后的预览请求短暂清掉
// （预览那趟也置 st.busy，而它没有 busyText），读到空串不是失败。
async function waitForNotice(page, needle, timeoutMs) {
  const until = Date.now() + (timeoutMs || 20000);
  let cur = { text: '', rows: [] };
  for (;;) {
    cur = await readNotice(page);
    if (cur.text.indexOf(needle) >= 0) return { hit: true, text: cur.text, rows: cur.rows };
    if (Date.now() > until) return { hit: false, text: cur.text, rows: cur.rows };
    await page.waitForTimeout(60);
  }
}
// waitForRow 等列表里出现这一行（整理真的跑完、两份都落了盘的界面侧信号）。
async function waitForRow(page, id, timeoutMs) {
  try {
    await page.waitForSelector('#alRtpHost [data-rtp-list="' + id + '"]', { timeout: timeoutMs || 30000 });
    return true;
  } catch (e) {
    return false;
  }
}

// 只负责打开某颗节点的编辑弹窗（不进任何一栏）。
// 先按卡片再点侧栏「编辑」：这与用户的手势同一条路（直接调 alOpenNodeModal 会绕过入口判据）。
async function openNodeModal(page, nid) {
  await page.evaluate(id => {
    const el = document.querySelector('.rf-canvas-modal .rf-cnode[data-nid="' + id + '"]');
    if (!el) return;
    const r = el.getBoundingClientRect();
    ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click'].forEach(t => {
      const E = t.indexOf('pointer') === 0 ? PointerEvent : MouseEvent;
      el.dispatchEvent(new E(t, { bubbles: true, cancelable: true, clientX: r.left + 48, clientY: r.top + 8, button: 0 }));
    });
  }, nid);
  await page.waitForTimeout(350);
  const clicked = await page.evaluate(id => {
    const btn = document.querySelector('.rf-cv-side [data-cv="edit-node"][data-nid="' + id + '"]');
    if (!btn) return false;
    btn.click();
    return true;
  }, nid);
  if (!clicked) return false;
  await page.waitForSelector('.rf-node-modal .wm-cat-item', { timeout: 10000 });
  await page.waitForTimeout(200);
  return true;
}

// 进到「模板」那一栏（分类项被 hidden 挡着的那类节点返回 false —— 这本身就是第 6 组要量的事实）。
async function enterTplCat(page) {
  const shown = await page.evaluate(() => {
    const cat = document.querySelector('.rf-node-modal .wm-cat-item[data-cat="resume-tpl"]');
    if (!cat || cat.classList.contains('hidden')) return false;
    cat.click();
    return true;
  });
  if (!shown) return false;
  await page.waitForSelector('#alRtpHost .resume-tpl-panel', { timeout: 10000 });
  await page.waitForTimeout(1200);
  return true;
}

// 那张上传录入表单的读数：开没开（hidden 属性 + 实量高度，两条都要——只认 class 会把「样式没生效」读成关着）、
// 铺没铺满用户圈的那一整片（页签 + 页签内容区，按**几何**量，不按「DOM 里找得到」量）。
// 2026-10-23 用户裁定：不采用弹出窗，用 modal-box 样式的录入框覆盖整片右栏内容区，提示词录入为 memo。
const readPop = () => {
  const host = document.querySelector('#alRtpHost');
  const p = host && host.querySelector('.rtp-upload-form');
  if (!p) return { has: false };
  const r = p.getBoundingClientRect();
  const prompt = p.querySelector('textarea[data-rtp="prompt"]');
  const rectOf = sel => { const e = host.querySelector(sel); return e ? e.getBoundingClientRect() : null; };
  const cr = rectOf('.rtp-cover'), tr = rectOf('.rtp-tabs'), sr = rectOf('.rtp-stage');
  const lr = rectOf('.rtp-list'), br = rectOf('.rtp-body');
  // 「盖住」只按四边算：表单的边界框包住目标才算，居中一小块（上一版那张卡）在这里必然露边。
  const covers = x => !!x && !!cr && r.left <= x.left + 1 && r.top <= x.top + 1 &&
    r.right >= x.right - 1 && r.bottom >= x.bottom - 1;
  const nr = rectOf('.rtp-notice');
  return {
    has: true, hidden: !!p.hidden, h: Math.round(r.height),
    // 表单里那几件内容必须真的在表单内（按 closest 认，不按「整页找得到」认——
    // 常驻在左栏底的那一份也找得到，却永远关不掉）。
    inPop: !!(prompt && prompt.closest('.rtp-upload-form')) &&
      !!p.querySelector('label.rtp-upload-btn') && !!p.querySelector('.rtp-upload-hint'),
    coversCover: covers(cr), coversTabs: covers(tr), coversStage: covers(sr),
    // 2026-10-25 用户裁定「建界面要覆盖在一整块区域上」：整片面板（左栏模板库 + 右栏内容区）
    // 都得在表单底下。只盖右栏时左栏那一列还露着、还能点还能右键，DOM 计数完全查不出来。
    coversList: covers(lr), coversBody: covers(br),
    // 那句同步等待的读数不能被自己的表单盖住：它得排在表单下沿之后（少 .rtp-cover 那一环时
    // 表单会锚到 .rtp-main 上、把它一起盖掉，DOM 计数查不出来）。
    noticeBelow: !nr || nr.top >= r.bottom - 1,
    memoTag: prompt ? prompt.tagName : '',
    picked: (p.querySelector('.rtp-upload-file') || {}).textContent || '',
    draft: prompt ? prompt.value : null
  };
};

// 在树上某一行（或列表空白处）呼出右键菜单，顺带把菜单条目读回来。
// 为什么走真事件而不是直接调 alRtpCtxShow：这一栏的操作件全住在这枚菜单里（2026-10-24 裁定），
// 直接调函数就把「contextmenu 有没有接上」「条目给没给这一行」两件事跳过了——那正是这一族
// 最容易静默失效的两处（少了 preventDefault 会呼出浏览器原生菜单，界面看着像没反应）。
async function ctxMenu(page, anchorSel) {
  const got = await page.evaluate((sel) => {
    const el = document.querySelector(sel);
    if (!el) return { anchor: false };
    const r = el.getBoundingClientRect();
    el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 6, clientY: r.top + r.height / 2 }));
    const items = Array.prototype.slice.call(document.querySelectorAll('.ui-ctx:not([hidden]) .ui-ctx-item'));
    return {
      anchor: true,
      labels: items.map((b) => b.textContent.trim()),
      acts: items.map((b) => b.getAttribute('data-ctx-act'))
    };
  }, anchorSel);
  await page.waitForTimeout(120);
  return got;
}

/** 点已呼出的菜单里那一条（菜单本体常驻 body，条目由上一次 contextmenu 画好）。 */
async function ctxClick(page, act) {
  const ok = await page.evaluate((a) => {
    const item = document.querySelector('.ui-ctx:not([hidden]) [data-ctx-act="' + a + '"]');
    if (!item) return false;
    item.click();
    return true;
  }, act);
  await page.waitForTimeout(150);
  return ok;
}

// 点开那张上传录入表单——入口只有右键空白处那一条「新建模板」（2026-10-24 用户裁定「那个按钮就不要了」，
// 栏顶那枚「+」整撤）。为什么必须真点而不是直接往格子里塞值：提示词那一格住在表单里，表单没开时
// page.fill 会因为「不可见」直接失败——那正是这一栏要的形状判据（入口只有一条腿，收起就是收得掉）。
async function openUploadPop(page) {
  const m = await ctxMenu(page, '#alRtpHost .rtp-items');
  if (!m.anchor || m.acts.indexOf('newtpl') < 0) return false;
  if (!await ctxClick(page, 'newtpl')) return false;
  const r = await page.evaluate(readPop);
  return r.has && !r.hidden && r.h > 0;
}

/** 右键某处 → 点「新建目录」→ 在页内那扇输入窗里填名并点确定（POST /dirs 由前端发，随后整树重拉）。
 *  返回 'ok' / 'nomenu'（那一行压根不给这条）/ 'nomodal'（点了却没开窗）/ 'nofield'（开了但没有名字格与确定）。
 *  ⚠ 这一扇是 promptDialog、头写着「输入」，上面那台确认框观察器只认「确认」开头的头，
 *    所以它不会被自动接受——必须在这里自己点确定（1a‴ 建夹具目录用的就是这一条腿）。 */
async function makeTplDir(page, anchorSel, nm) {
  const m = await ctxMenu(page, anchorSel);
  if (!m.anchor || m.acts.indexOf('newdir') < 0) return 'nomenu';
  if (!await ctxClick(page, 'newdir')) return 'nomenu';
  const filled = await page.evaluate((name) => {
    const boxes = Array.prototype.slice.call(document.querySelectorAll('.modal'))
      .filter((b) => b.getBoundingClientRect().height > 0 && !b.dataset.e2eConfirmed);
    const box = boxes[boxes.length - 1];
    if (!box) return 'nomodal';
    const input = box.querySelector('input[type="text"]');
    const ok = Array.prototype.slice.call(box.querySelectorAll('button'))
      .find((b) => b.textContent.trim() === '确定');
    if (!input || !ok) return 'nofield';
    input.value = name;
    ok.click();
    return 'ok';
  }, nm);
  await page.waitForTimeout(1200); // POST /dirs + 整树重拉
  return filled;
}

// ── 展开到哪一层：三枚导航 helper（2026-10-25 树形改判之后）──
// 2026-10-24 第九回合（用户裁定「内容模板挂内置目录下面」，落成真搬家）之后，出厂那 9 枚住在
// `template/内置/`。2026-10-25 起这一栏是**就地开合的树**：库根恒展开，其余每一层收着就不画，
// 所以「点出厂那一行」的手势要把 `内置` 那一层**展开**（不是「进到那一层」），`..` 那一行已退场。
// 这一片不自拼 st.open 而是真点行：开合只有「点目录行」这一条入口（04a 的 data-rtp=toggle），
// 直接改状态就把「这一行点下去真的展开了」这条判据跳过了。
const BUILTIN_DIR = '内置';

/** 把展开着的层全部收起（最多十二次，防选择器失效时的死循环）。返回收起的次数。 */
async function backToRoot(page) {
  let steps = 0;
  for (; steps < 12;) {
    // 每次重查 DOM：点一次就整栏重画，上一次抓到的行已经不在文档里了。
    const moved = await page.evaluate(() => {
      const rows = Array.prototype.slice.call(document.querySelectorAll('#alRtpHost .rtp-dir-row'))
        .filter((r) => r.querySelector('.ftw-open'));
      if (!rows.length) return false;
      rows[rows.length - 1].click(); // 从最深的一层往上收
      return true;
    });
    if (!moved) break;
    await page.waitForTimeout(200);
  }
  return steps;
}

/** 展开某一层（已经开着就不再点——再点是收起）。 */
async function intoDir(page, relPath) {
  const found = await page.evaluate((p) => {
    const row = document.querySelector('#alRtpHost .rtp-dir-row[data-path="' + p + '"]');
    if (!row) return false;
    if (!row.querySelector('.ftw-open')) row.click();
    return true;
  }, relPath);
  await page.waitForTimeout(300);
  return found;
}

/** 点中当前这一层里的模板行（按行键＝规范 id 认）。 */
async function clickRowHere(page, id) {
  const hit = await page.evaluate((i) => {
    const row = document.querySelector('#alRtpHost .rtp-item[data-rtp-list="' + i + '"]');
    if (!row) return false;
    row.click();
    return true;
  }, id);
  await page.waitForTimeout(300);
  return hit;
}

/** 点中一枚模板行：先回库根找，找不到再进「内置」那一层找（出厂那 9 枚现在住在那儿）。
 *  ⚠ 点完停在它所在的那一层——调用方接下来若还要量库根的形状，自己 backToRoot。 */
async function pickRow(page, id) {
  await backToRoot(page);
  if (await clickRowHere(page, id)) return true;
  if (!await intoDir(page, BUILTIN_DIR)) return false;
  return await clickRowHere(page, id);
}

// 面板读数：一次取齐「列表 / 选中 / 那一格的值 / 预览」四处，供多条断言共用。
// （rtp-main-head 连同删除钮已按 2026-10-22 裁定整块撤掉，delHidden 读数随之退场。）
const readPanel = (marker) => {
  const host = document.querySelector('#alRtpHost');
  const items = Array.prototype.slice.call(host.querySelectorAll('.rtp-item'))
    // 行尾那枚「内置/我的」胶囊 2026-10-24 随 IDEA 形状撤掉，分类改读 data-builtin（右键菜单的唯一类型判据）。
    .map(li => ({ id: li.getAttribute('data-rtp-list'), builtin: li.getAttribute('data-builtin') === '1' }));
  const on = host.querySelector('.rtp-item.on');
  const theme = document.querySelector('#alCfgMcTheme') || document.querySelector('#alCfgTrTheme');
  const frame = host.querySelector('.rtp-iframe');
  let doc = null;
  try { doc = frame && frame.contentDocument; } catch (e) { doc = null; }
  return {
    ids: items.map(x => x.id),
    mine: items.filter(x => !x.builtin).map(x => x.id),
    builtinCount: items.filter(x => x.builtin).length,
    on: on ? on.getAttribute('data-rtp-list') : '',
    themeId: theme ? theme.id : '',
    themeTag: theme ? theme.tagName : '',
    themeType: theme ? (theme.getAttribute('type') || '') : '',
    themeValue: theme ? theme.value : '',
    marker: doc && doc.body ? doc.body.innerText.indexOf(marker) >= 0 : false,
    srcdocLen: (frame && frame.getAttribute('srcdoc') || '').length
  };
};

let snap = null;

// 整库读数（现拉 GET /tree，与面板同源）：readPanel 量的是**当前那一层**的 DOM，第九回合之后库根
// 上没有模板行（出厂那 9 枚在 内置/ 那一层），所以「一共九套、我的那一族为空」这种整库账必须按整树算。
// 拿一屏的 DOM 充整库账就是假绿——库根那一屏此刻报 0 行，与「库被清空了」是同一个读数。
// 分类判据取 n.builtin（后端那枚＝路径落在 内置/ ∧ 名字在出厂名单里），行身份取 n.id（规范 id）。
async function libCounts(p) {
  return await p.evaluate(async u => {
    const d = (await (await fetch(u)).json()).data || {};
    const rows = [];
    (function walk(list) {
      (list || []).forEach(n => {
        if (n.type === 'dir') walk(n.children);
        else rows.push({ id: n.id || n.path, path: n.path, builtin: !!n.builtin });
      });
    })(d.tree || []);
    return {
      ids: rows.map(x => x.id),
      paths: rows.map(x => x.path),
      mine: rows.filter(x => !x.builtin).map(x => x.id),
      builtinCount: rows.filter(x => x.builtin).length,
      dirPaths: (function collect(list) {
        var out = [];
        (list || []).forEach(function (n) { if (n.type === 'dir') { out.push(n.path); out = out.concat(collect(n.children)); } });
        return out;
      })(d.tree || [])
    };
  }, BASE + '/api/ai/workers/' + WID + '/agentloop/template-library/tree');
}

(async () => {
  let browser = null;
  try {
    if (!BASE || !WID || !WS) {
      console.error('[FATAL] 缺 MOWEN_E2E_BASE / MOWEN_E2E_WS / argv[2]（worker id）');
      process.exit(2);
    }
    // 两枚夹具文件：一份已经是模板（走 template 档），一份是成品简历文档（走 convert 档）。
    fs.writeFileSync(TPL_FILE,
      '<!DOCTYPE html><html><head><style>@page{size:A4}</style></head><body>'
      + '<h1>{{.Basic.Name}}</h1><p>' + MARKER + '</p></body></html>', 'utf8');
    // 这一份一处 {{}} 都没有、内容写死在页面里 —— 正是 Classify 认「成品文档」的那两个判据。
    fs.writeFileSync(DOC_FILE,
      '<!DOCTYPE html><html><head><style>@page{size:A4}</style></head><body>'
      + '<h1>周知远</h1><p>后端工程师</p><div>某云计算公司 · 资深工程师（2019/07 - 至今）</div>'
      + '<p>' + FI.PLAIN_ONLY + '</p></body></html>', 'utf8');

    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });
    snap = () => page.evaluate(readPanel, MARKER);
    // 确认框一律接受，但**话要记下来**：确认句是唯一说清「这一趟会动哪两个文件」的地方，
    // 只验「点了没报错」量不到它说的是不是真话（改语义时最容易留下一句旧的）。
    // 2026-10-23：那扇窗从浏览器原生 `confirm` 换成了页面里的 `confirmDialog`（一枚 `.modal` + 确定/取消），
    // 原生 `page.on('dialog')` 从此一条也收不到——症状不是断言红，而是那一趟**卡在确认框上根本不发请求**，
    // 于是「列表里出现了这一行」之类全变成超时。改在页内挂 MutationObserver：认「`.modal-head` 写着『确认』
    // 且脚上有『确定』钮」那一张（节点弹窗本身就是 `.modal`，只认类名会把弹窗当确认框点掉），
    // 先记正文再点确定——「一律接受 + 记账」与换窗前一致，只是窗换了。
    // ⚠ 同日第三刀之后，这一族**只剩删除**还走确认框：上传改由那张铺满右栏的录入表单页脚那颗
    //   「生成 HTML 模板」提交（表单本身就是同意，再问一遍是同一件事问两遍）。所以这里记到的账
    //   必须只含「删除模板」那一句——上传那一趟若又冒出一扇确认窗，下面那条反向断言会红。
    //   另：那张表单自己带 .modal-box/.modal-head/.modal-body，但它不在 `.modal` 这一层里，
    //   观察器按 `.modal` 取，不会把表单当确认框点掉（也不会被表单自己的「取消」钮误伤）。
    await page.evaluate(() => {
      window.__confirms = [];
      var take = function () {
        document.querySelectorAll('.modal').forEach(function (box) {
          if (box.dataset.e2eConfirmed) return;
          // 只认「此刻真在屏上的那一张」：这一页常驻挂着十几枚 .modal（各弹窗的骨架，display:none），
          // 其中一枚的头写着「请确认」——不按可见性筛，装观察器的那一拍就会把它当确认框点掉。
          // 头的 textContent 连卡头那枚 ✕ 一起读（实测是「确认×」），所以只做「以『确认』开头」的比对。
          if (box.getBoundingClientRect().height <= 0) return;
          var head = box.querySelector('.modal-head');
          var body = box.querySelector('.modal-body');
          var ok = Array.prototype.slice.call(box.querySelectorAll('button'))
            .find(function (b) { return b.textContent.trim() === '确定'; });
          if (!head || head.textContent.trim().indexOf('确认') !== 0 || !body || !ok) return;
          box.dataset.e2eConfirmed = '1';
          window.__confirms.push(body.textContent);
          ok.click();
        });
      };
      new MutationObserver(take).observe(document.body, { childList: true, subtree: true });
      take();
    });
    const readConfirms = () => page.evaluate(() => (window.__confirms || []).slice());
    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });

    // 前置：把画布切到出厂那张 resume-template（这一栏只挂在那张图的约束/渲染两枚节点上）。
    const reset = await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop/reset', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ type: 'resume-template' })
    });
    if (!reset.ok) { console.error('FATAL: 画布切不到 resume-template，HTTP ' + reset.status); process.exit(2); }
    // 替身必须活着：这一颗钮现在是同步等模型的，替身不在就只能得到 400，整套断言会一起红且看不出根因。
    const fakeAlive = await fakeReset();
    if (!fakeAlive) { console.error('FATAL: 读不到模板导入替身（' + FAKE_BASE + '/__reset）'); process.exit(2); }

    const nodes = await page.evaluate(async u => {
      const d = (await (await fetch(u)).json()).data || {};
      return (d.nodes || []).map(n => ({ id: n.id, type: n.type, cfg: n.workConfig || {} }));
    }, BASE + '/api/ai/workers/' + WID + '/agentloop');
    const mc = nodes.find(n => n.type === 'model-constraint');
    const tr = nodes.find(n => n.type === 'template-render');
    const other = nodes.find(n => n.type === 'branch' || n.type === 'tools' || n.type === 'end');
    check('出厂画布上有约束与渲染两枚节点（这一栏只挂这两类）', !!mc && !!tr,
      (mc ? 'mc' : '缺mc') + '/' + (tr ? 'tr' : '缺tr'));
    if (!mc || !tr) { await H.finish(results, browser); process.exit(1); }

    // ── 1. 约束节点这一栏：列表、上传、选中、预览 ──
    check('约束节点弹窗能进「模板」这一栏', await openNodeModal(page, mc.id) && await enterTplCat(page), mc.id);

    // ── 1a. 两处「去掉」（2026-10-23 用户同张截图裁定）──
    // ① 栏顶那枚 .wm-pane-header 标题：左边「配置分类」导航已高亮「模板」，同名标题是重复的。
    //    判据取 computed display + 实量 rect 双保险（只改类不改样式的假 hide 会在这里露头），
    //    并顺带证「只杀这一格」——「配置」栏那枚标题头的 display 必须还在。
    // ② 面板底部那句 al-hint（点中哪一行/保存才落库/upstream 不读 theme）：整段撤掉，
    //    upstream 不读 theme 由 .rtp-warn 现场点破（5b 组量的就是它）。
    const chrome = await page.evaluate(() => {
      const q = sel => document.querySelector('.rf-node-modal ' + sel);
      const own = q('.wm-pane[data-panel="resume-tpl"] > .wm-pane-header');
      const other = q('.wm-pane[data-panel="config"] > .wm-pane-header');
      return {
        ownDisplay: own ? getComputedStyle(own).display : 'MISSING',
        ownH: own ? Math.round(own.getBoundingClientRect().height) : -1,
        otherDisplay: other ? getComputedStyle(other).display : 'MISSING',
        hints: Array.prototype.slice.call(document.querySelectorAll('#alRtpHost .al-hint'))
          .map(e => (e.textContent || '').trim())
      };
    });
    check('「模板」栏顶的 wm-pane-header 标题已去掉（其余栏位的标题头照旧）',
      chrome.ownDisplay === 'none' && chrome.ownH === 0 &&
      chrome.otherDisplay !== 'none' && chrome.otherDisplay !== 'MISSING',
      JSON.stringify(chrome));
    // 底部那句（点中哪一行/保存才落库/upstream 不读 theme）整段撤掉以后，这一栏里**只许剩一句**
    // al-hint：2026-10-25 泛化后「必须写出内容的栏目」那一格下面那条出处说明（它讲这串栏目是从
    // 哪一份模板现推的，五种状态各有话说）。按句子数判而不是按总数判 0：那样会把这条正确的说明
    // 当成被撤掉的那一句钉红，下一轮改的人只会去删提示而不是去看句子。
    check('面板里那句被撤的底部 al-hint 没有长回来（只剩栏目出处那一句，且它在说模板）',
      chrome.hints.length === 1 && chrome.hints[0].indexOf('模板') >= 0 &&
      !/保存才落库|点中哪一行/.test(chrome.hints[0]),
      'al-hint=' + JSON.stringify(chrome.hints));

    // ── 1a″. 列表那一列的形状（2026-10-24 用户裁定：对齐 IDEA 项目视图）──
    // 四条各挡一种静默失效，全都只能量：
    //  · 行又长出方框（CSS 补一条 border/border-radius 就破了「平」，界面一声不响）；
    //  · 「内置/我的」那枚胶囊被顺手加回来（分类的唯一判据是 data-builtin，标签只是它的旧外衣）；
    //  · 选中态又刷一整块底色（裁定是「选择项只要字体图标高亮」，底色属于被去掉的那一半）；
    //  · 图标尺寸漂回 14（SVG 上的 width/height 属性是硬尺寸，只改 CSS 盒子量不出真尺寸）。
    // 目录行（.rtp-dir-row）现在**有实例**了：库根那枚「内置」就是枚真目录（2026-10-24 第九回合真搬家），
    // 它那一格的「平」在 1a‴ 里连着名字格一起量，不再由 dock 那一面（e2e/verify_flat_rows.js）代验。
    // ⚠ accent 必须在被量的元素上现解：画布那一片（style.css/06）在局部把 --accent 改成了橙色，
    //   拿 :root 那支蓝去比会在错误的坐标系里绿。
    // 出厂那 9 枚现在住在 内置/ 那一层，模板行只在它自己那一层画 ⇒ 量形状之前先进那一层。
    check('库根那枚「内置」目录行点得开（下面这一批量形状的格子都站在这一层里）',
      await intoDir(page, BUILTIN_DIR), 'into=' + BUILTIN_DIR);
    await page.mouse.move(2, 2); // .rtp-item:hover 有底色，指针停在行上会把「行无底色」量成假失败
    await page.evaluate(() => {
      const li = document.querySelector('#alRtpHost .rtp-item');
      li.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    await page.waitForTimeout(400);
    const tplShape = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const probe = (el, v) => {
        const s = document.createElement('span');
        s.style.color = 'var(' + v + ')';
        el.appendChild(s);
        const c = getComputedStyle(s).color;
        s.remove();
        return c;
      };
      const shapeOf = (el) => {
        const cs = getComputedStyle(el);
        return { radius: cs.borderRadius, border: cs.borderTopWidth + '/' + cs.borderLeftWidth, bg: cs.backgroundColor };
      };
      const all = Array.prototype.slice.call(host.querySelectorAll('.rtp-item'));
      const on = host.querySelector('.rtp-item.on');
      const off = all.find((x) => x !== on);
      const glyph = (svg) => {
        if (!svg) return null;
        const bs = Array.prototype.slice.call(svg.querySelectorAll('path')).map((p) => p.getBBox());
        if (!bs.length) return null;
        const u = bs.reduce((a, b) => ({
          x: Math.min(a.x, b.x), y: Math.min(a.y, b.y),
          r: Math.max(a.r, b.x + b.width), b: Math.max(a.b, b.y + b.height)
        }), { x: bs[0].x, y: bs[0].y, r: bs[0].x + bs[0].width, b: bs[0].y + bs[0].height });
        return { ratio: +((u.r - u.x) / (u.b - u.y)).toFixed(3), color: getComputedStyle(svg).color,
                 opacity: getComputedStyle(svg).opacity, cls: svg.getAttribute('class') || '' };
      };
      const ico = on ? on.querySelector('.rtp-ico') : null;
      const ir = ico ? ico.getBoundingClientRect() : null;
      return {
        rows: all.length,
        tags: host.querySelectorAll('.rtp-item-tag').length,
        // 每一行都要平（除当前选中那一条）：只量第一行会放过后面那些被 :nth-child 之类单独加过框的。
        // 2026-10-24 起选中那一行是**故意**有底色的（worker 那一档），所以清单按 on/off 分两半，
        // 不许把 on 也塞进「平」的判据里——那会让「选中铺底」这一刀永远量不到。
        offShapes: all.filter((x) => x !== on).map(shapeOf),
        onShape: on ? shapeOf(on) : null,
        // 行**内那一格名字**（.rtp-name 那枚 span）单独量一遍：2026-10-24 用户截图指出的「条状背景」
        // 不是长在行上，而是长在名字上——表单里「模板名称」那格用的是同一个类名，输入框那身皮
        // （28px 高 + 边框 + --input-bg 底）把九行名字全刷成了小条。上面那组 offShapes 量的是 li 本身，
        // 它当时照旧全绿——**那一组格子对这一刀是瞎的**，所以这里补一组量 span 的。
        offNameShapes: all.filter((x) => x !== on).map((x) => shapeOf(x.querySelector('.rtp-name'))),
        onNameShape: on ? shapeOf(on.querySelector('.rtp-name')) : null,
        // 修法是把选择器收紧到 `input.rtp-name`，**不是**把那条规则删掉：名字格还得吃那身输入框的皮。
        // 这张表单收起时只走 hidden（不销毁 DOM），所以量得到计算值。
        formInputBorder: (function () {
          const inp = host.querySelector('input.rtp-name');
          return inp ? getComputedStyle(inp).borderTopWidth : 'MISSING';
        })(),
        formNameIsInput: host.querySelectorAll('input.rtp-name').length,
        nameSpanCount: host.querySelectorAll('span.rtp-name').length,
        iconW: ir ? Math.round(ir.width) : -1,
        iconH: ir ? Math.round(ir.height) : -1,
        onName: on ? getComputedStyle(on.querySelector('.rtp-name')).color : '',
        onGlyph: on ? glyph(on.querySelector('.rtp-ico svg')) : null,
        offName: off ? getComputedStyle(off.querySelector('.rtp-name')).color : '',
        accent: on ? probe(on, '--accent') : '',
        listSel: on ? probe(on, '--list-sel') : '',
        activeBg: on ? probe(on, '--list-active-bg') : '',
        text: on ? probe(on, '--text') : ''
      };
    });
    // 「平」判的是 paint：底色与边框一律不许有。圆角 6px 是 base 上常驻的那一枚（选中那一刻铺的
    // 那层淡白底要它），未选中时底色透明、量得出值却看不见，所以这里钉 6px 而不是 0px。
    const flat = (s) => s.radius === '6px' && s.border === '0px/0px' && s.bg === 'rgba(0, 0, 0, 0)';
    check('行尾没有「内置/我的」那枚胶囊（分类只剩 data-builtin 一个判据）',
      tplShape.tags === 0 && tplShape.rows > 0, JSON.stringify(tplShape));
    check('未选中的每一行都是平的（无底色 / 无边框）',
      tplShape.offShapes.length > 0 && tplShape.offShapes.every(flat), JSON.stringify(tplShape.offShapes));
    // 名字那一格也必须平（含**选中**那一行）：底色归行本身，行内的 span 永远不该有皮。
    // 这一格是 2026-10-24 那条截图的钉子——把选择器从 `input.rtp-name` 改回裸 `.rtp-name` 它必红。
    const flatName = (s) => !!s && s.radius === '0px' && s.border === '0px/0px' && s.bg === 'rgba(0, 0, 0, 0)';
    check('行内名字那一格没有条状背景（输入框的皮不许套到 span 上）',
      tplShape.nameSpanCount > 0 && tplShape.offNameShapes.length > 0 &&
      tplShape.offNameShapes.every(flatName) && flatName(tplShape.onNameShape),
      JSON.stringify({ spans: tplShape.nameSpanCount, off: tplShape.offNameShapes, on: tplShape.onNameShape }));
    // 反向那一半：收紧选择器不等于删规则——名字格那枚 input 必须还带着 1px 边框。
    // 少了这一格，「整条规则删掉」也会让上面那一格绿（而模板名那一格会塌成没有轮廓的一行字）。
    check('模板名称那一格仍是输入框的皮（收紧选择器，不是删掉那条规则）',
      tplShape.formNameIsInput === 1 && tplShape.formInputBorder !== 'MISSING' &&
      tplShape.formInputBorder !== '0px',
      JSON.stringify({ inputs: tplShape.formNameIsInput, border: tplShape.formInputBorder }));
    // 2026-10-24 用户裁定「所有选中样式统一成 worker 列表那一档」：这一格钉的就是这一刀落在模板树上。
    // 底色与 --list-active-bg 的计算值比（不抄字面 rgba，抄了就成第二份账），且必须非透明——
    // 「规则整条没了」与「规则在但被后面的同特异度规则盖掉」都会让 bg 落回 rgba(0,0,0,0)。
    check('选中那一行铺 --list-active-bg 那一层淡白（不再是只高亮字体）',
      !!tplShape.onShape && tplShape.onShape.bg === tplShape.activeBg &&
      tplShape.onShape.bg !== 'rgba(0, 0, 0, 0)' && tplShape.onShape.border === '0px/0px',
      JSON.stringify({ bg: tplShape.onShape && tplShape.onShape.bg, tok: tplShape.activeBg }));
    check('图标格子量出来是 16×16（IDEA 默认档）',
      tplShape.iconW === 16 && tplShape.iconH === 16, JSON.stringify({ w: tplShape.iconW, h: tplShape.iconH }));
    // 两处共用一枚构造器（app.js/01c）：模板树这一面画出来的必须与 dock 那面同形同色。
    // 轮廓比是「画的是什么」那把尺子（盒子量不出，上一轮两枚 d 互换时盒子照旧 16×16 全绿）。
    // ⚠ 目录那一枚的量放在 1a‴：库根那一屏现在常驻一枚真目录（「内置」），夹具建的那枚只是第二枚实例。
    check('模板叶子是竖页形 + 网页绿（原来那枚行内文字 &lt;&gt; 已经并进同一枚构造器）',
      !!tplShape.onGlyph && tplShape.onGlyph.ratio < 1 &&
      tplShape.onGlyph.color === 'rgb(87, 150, 92)' && /ic-tint-green/.test(tplShape.onGlyph.cls),
      JSON.stringify(tplShape.onGlyph));
    // 这一格钉的是「两处同一支蓝」：模板树住在节点弹窗里，弹窗在局部把 --accent 定成橙
    // （style.css/06:367），选中色若还吃 var(--accent) 就会在这里变橙。
    // 判据两头都量：名色要等于 --list-sel（根上就固化好的那支蓝），且必须**不等于**同一元素上的 --accent。
    check('选中那一行的名字是根蓝、不是弹窗里那支橙 accent',
      tplShape.onName === 'rgb(74, 134, 232)' && tplShape.onName === tplShape.listSel &&
      tplShape.onName !== tplShape.accent && tplShape.accent === 'rgb(255, 122, 69)',
      JSON.stringify(tplShape));
    check('未选中的名字是正文色（类型信息归图标，名字不再刷绿——第二轮改的分工）',
      tplShape.offName === tplShape.text && tplShape.offName !== tplShape.onName,
      JSON.stringify({ off: tplShape.offName, text: tplShape.text, on: tplShape.onName }));
    check('选中只把图标提亮到 opacity 1，类型色一律不动（图标带着类型信息，不许被选中刷平）',
      !!tplShape.onGlyph && tplShape.onGlyph.opacity === '1' && tplShape.onGlyph.color === 'rgb(87, 150, 92)',
      JSON.stringify(tplShape.onGlyph));

    // 右键出厂那一行：**菜单照给，只收走「删除」那一条**（2026-10-26 用户裁定「右击文件也需要弹出右击菜单」）。
    // 2026-10-24 那一版的形状是「一条都不给 + 回执点名理由」：理由当时成立（那次退场把能给它做的事
    // 差不多退空了），代价却是这一类目标从此没有菜单——包括那几条**它真执行得动**的
    // （在此新建… / 刷新 / 打开它所在的那一层）。少给永远是静默的那一半（读起来像这一行坏了），
    // 所以现在的判据是「给得出 + 删不了的那一条不在 + 理由照旧写在栏底」。
    // 类型判据取自 data-builtin（胶囊撤掉后菜单只能认它），所以这一格同时钉住「出厂那族删不掉、也移不走」。
    await page.evaluate(() => {
      const li = document.querySelector('#alRtpHost .rtp-item[data-builtin="1"]');
      const r = li.getBoundingClientRect();
      li.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 30, clientY: r.top + r.height / 2 }));
    });
    await page.waitForTimeout(200);
    const tplCtx = await page.evaluate(() => {
      const n = document.querySelector('#alRtpHost [data-rtp="notice"]');
      const items = Array.prototype.slice.call(document.querySelectorAll('.ui-ctx:not([hidden]) .ui-ctx-item'));
      return {
        open: items.length,
        acts: items.map((b) => b.getAttribute('data-ctx-act')),
        notice: n ? (n.textContent || '') : 'NO-NOTICE'
      };
    });
    check('右键出厂那一行：菜单照给（在此新建…/打开/刷新都在），只少了删不掉的那一条',
      tplCtx.open > 0 && tplCtx.acts.indexOf('del') < 0 &&
      tplCtx.acts.indexOf('newtpl') >= 0 && tplCtx.acts.indexOf('newdir') >= 0 &&
      tplCtx.acts.indexOf('explorer') >= 0 && tplCtx.acts.indexOf('reload') >= 0,
      JSON.stringify(tplCtx));
    // 2026-10-26 两级页签之后，那句回执指路的是「HTML模板 › 模板代码」那一页（当年叫「改模板」）。
    check('右键出厂那一行把理由写进栏底：能改、但不能删除或移动，并指回「新建模板」',
      tplCtx.notice.indexOf('模板代码') >= 0 && tplCtx.notice.indexOf('不能删除或移动') >= 0 &&
      tplCtx.notice.indexOf('新建模板') >= 0, tplCtx.notice);

    // ── 1a‴. 出厂那 9 枚挂在「内置」目录下 + 右键建目录/建模板两条腿（2026-10-24 第九回合：真搬家）──
    // 五条各挡一种静默，全都只能量：
    //  · 搬家没搬（出厂件还躺在库根，用户每建一枚目录就要跟它们错层、且混在同一屏里）；
    //  · 「内置」只是枚虚拟行（列得出、点不进、右键没有动作）——用户裁定它是枚**真目录**，
    //    能进能退、右键全套都真执行得动，且树上只列盘上真有的行；
    //  · 出厂那一行的行键退化成套着层的 path（`内置/classic`）：workConfig.theme 存的是裸名 classic，
    //    键一换，存量画布就判定「存的模板已不在库里」，并在整树重拉那刻被悄悄改选成第一枚；
    //  · 库根又长出 [data-system] 钩子或虚拟「内置」组（同一件事两处定义）；
    //  · 目录行自己长出皮（它与模板行同一档形状，名字那一格也必须平——第九回合之前这一格由 dock 代验，
    //    现在库根就有一枚真目录，不再借那一面）。
    await backToRoot(page);
    const rootShape = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const shapeOf = (el) => {
        if (!el) return null;
        const cs = getComputedStyle(el);
        return { radius: cs.borderRadius, border: cs.borderTopWidth + '/' + cs.borderLeftWidth, bg: cs.backgroundColor };
      };
      const dirs = Array.prototype.slice.call(host.querySelectorAll('.rtp-items > li.rtp-dir-row'));
      const builtinDir = host.querySelector('.rtp-dir-row[data-path="内置"]');
      return {
        topCount: host.querySelectorAll('.rtp-items > li').length,
        dirPaths: dirs.map((r) => r.getAttribute('data-path')),
        upRow: host.querySelectorAll('.rtp-items > li[data-rtp="up"]').length,
        // 库根这一屏上的模板行（出厂身份与非出厂都算）：搬家之后应当是零。
        tplRows: host.querySelectorAll('.rtp-items > li.rtp-item').length,
        builtinRows: host.querySelectorAll('.rtp-items > li.rtp-item[data-builtin="1"]').length,
        // 「内置」必须是个**模板行之外**的真目录行：带 data-path、左键挂开合（toggle）。
        builtinDirInto: !!builtinDir && builtinDir.getAttribute('data-rtp') === 'toggle',
        builtinDirRow: !!builtinDir && builtinDir.classList.contains('rtp-dir-row'),
        builtinDirName: builtinDir ? shapeOf(builtinDir) : null,
        builtinDirNameCell: builtinDir ? shapeOf(builtinDir.querySelector('.rtp-name')) : null,
        sysRows: host.querySelectorAll('[data-system]').length
      };
    });
    check('库根不再有出厂模板行，只剩一枚「内置」目录行（真搬家，不是列举时现拼一层）',
      rootShape.upRow === 0 && rootShape.tplRows === 0 && rootShape.builtinRows === 0 &&
      rootShape.builtinDirInto === true && rootShape.builtinDirRow === true &&
      JSON.stringify(rootShape.dirPaths) === JSON.stringify(['内置']) && rootShape.topCount === 1,
      JSON.stringify(rootShape));
    // 这一格钉的是 tree.go 口径 4 那条 ⚠ 的前端那一半：行键取 ID（裸名），不取 Path（带层）。
    // 后端 handler 少 Put("id") 那一句时 n.id 为空、前端回落 path ⇒ 这一格立刻红。
    await page.evaluate(() => {
      const row = document.querySelector('#alRtpHost .rtp-dir-row[data-path="内置"]');
      if (row) row.click();
    });
    await page.waitForTimeout(400);
    const grp = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const shapeOf = (el) => {
        const cs = getComputedStyle(el);
        return { radius: cs.borderRadius, border: cs.borderTopWidth + '/' + cs.borderLeftWidth, bg: cs.backgroundColor };
      };
      const rows = Array.prototype.slice.call(host.querySelectorAll('.rtp-items > li.rtp-item'));
      return {
        topCount: host.querySelectorAll('.rtp-items > li').length,
        rows: rows.length,
        keys: rows.map((li) => li.getAttribute('data-rtp-list')),
        allBuiltin: rows.every((li) => li.getAttribute('data-builtin') === '1'),
        // 树形之后：这一层里没有第二枚目录行（只有「内置」自己），也没有 `..` 那一行。
        dirRows: host.querySelectorAll('.rtp-items > li.rtp-dir-row').length,
        upRow: host.querySelectorAll('.rtp-items > li[data-rtp="up"]').length,
        // 名字那一格在**每一行**上都要平（含选中那一条）：第九回合那把「条状背景」的刀量的是这一格。
        nameShapes: rows.map((li) => shapeOf(li.querySelector('.rtp-name'))),
        sysRows: host.querySelectorAll('[data-system]').length
      };
    });
    check('「内置」是枚真目录：展开给 9 行出厂模板（行首不再有 `..`，这一层里没有子目录行）',
      grp.rows === 9 && grp.allBuiltin === true && grp.upRow === 0 && grp.dirRows === 1 &&
      grp.topCount === 10, JSON.stringify(grp));
    check('出厂那一行的行键是规范 id（裸名 classic），不是盘上那条 内置/classic',
      grp.keys.indexOf('classic') >= 0 && grp.keys.every((k) => k.indexOf('/') < 0),
      JSON.stringify(grp.keys));
    check('内置目录下每一行的名字格都是平的（没有那条「条状背景」——含选中那一行）',
      grp.nameShapes.length === 9 && grp.nameShapes.every((s) =>
        !!s && s.radius === '0px' && s.border === '0px/0px' && s.bg === 'rgba(0, 0, 0, 0)'),
      JSON.stringify(grp.nameShapes.slice(0, 3)));
    check('库根那枚「内置」目录行与模板行同一档形状（行平、名字格也平）',
      !!rootShape.builtinDirName && rootShape.builtinDirName.radius === '6px' &&
      rootShape.builtinDirName.border === '0px/0px' &&
      rootShape.builtinDirName.bg === 'rgba(0, 0, 0, 0)' &&
      !!rootShape.builtinDirNameCell && rootShape.builtinDirNameCell.border === '0px/0px' &&
      rootShape.builtinDirNameCell.bg === 'rgba(0, 0, 0, 0)',
      JSON.stringify({ row: rootShape.builtinDirName, name: rootShape.builtinDirNameCell }));
    check('整棵树不再有任何 [data-system] 钩子（归位台账与虚拟组一起退场，树上只剩真目录）',
      grp.sysRows === 0 && rootShape.sysRows === 0, JSON.stringify({ inDir: grp.sysRows, root: rootShape.sysRows }));
    // 右键「内置」那一行：给的必须与一枚普通真目录**完全相同**的那几条
    // （展开或折叠 / 新建子目录 / 新建模板 / 在资源管理器中打开 / 刷新 / 删除目录）。
    // 这一格钉的是「没有为它单开一条特判」——上一批的形状里它是枚虚拟组，右键一条动作都不该给；
    // 现在它是盘上真存在的一层，动作少了就是「看着是目录、点下去不是」。
    // ⚠ 这里只呼菜单、读条目，**绝不点「删除目录」**：页内那台确认框观察器会替这一点按确定，
    //   按下去就真的删掉 9 份出厂件（同进程只惰性补 1 份），后面每一格的读数全废。
    await backToRoot(page);
    const bdirMenu = await ctxMenu(page, '#alRtpHost .rtp-dir-row[data-path="内置"]');
    await page.keyboard.press('Escape');
    await page.waitForTimeout(200);
    check('右键「内置」给的是与真目录同一套（它是枚真目录，不是虚拟组），且带「刷新」',
      JSON.stringify(bdirMenu.labels) === JSON.stringify(['展开', '新建子目录', '新建模板', '在资源管理器中打开', '刷新', '删除目录']) &&
      JSON.stringify(bdirMenu.acts) === JSON.stringify(['toggle', 'newdir', 'newtpl', 'explorer', 'reload', 'deldir']),
      JSON.stringify(bdirMenu));
    // 下面两条右键菜单判据站在库根量（这一层的空白处＝落点是库根）：上面那一格刚把菜单收掉、也退了吧。
    const blankMenu = await ctxMenu(page, '#alRtpHost .rtp-items');
    check('右键列表空白处给的是四条（建档两条 + 打开目录 + 刷新），一条删除都不带',
      JSON.stringify(blankMenu.labels) === JSON.stringify(['新建目录', '新建模板', '在资源管理器中打开', '刷新']) &&
      JSON.stringify(blankMenu.acts) === JSON.stringify(['newdir', 'newtpl', 'explorer', 'reload']),
      JSON.stringify(blankMenu));

    // ──「在资源管理器中打开」只验前端那半（2026-10-26 新增这一条动作）──
    // 为什么拦下这条 POST 而不让它走到后端：后端那一腿是 exec 起一个真文件管理器窗口，
    // 在这台会话里既量不到「窗开没开」，又会真弹出几扇窗盖住后面的格子。
    // 这里要证的只有两件事：① 点了真发得出请求（不是菜单上一条没有接线死的条目）；
    // ② 带上去的就是**右键那一行**的 path，空白处那一条带空串（后端据此开模板库根）。
    // 落点尺（目录→自己、模板→它所在那一层、穿越段→报死）在 render.TemplateRevealDir 的 Go 用例里逐枚点名。
    const revealBodies = [];
    await page.route('**/template-library/reveal', (r) => {
      try { revealBodies.push(JSON.parse(r.request().postData() || '{}')); } catch (e) { revealBodies.push({ parse: 'fail' }); }
      return r.fulfill({ status: 200, contentType: 'application/json', body: '{"dir":"x"}' });
    });
    await ctxMenu(page, '#alRtpHost .rtp-dir-row[data-path="内置"]');
    const clickedDirRow = await ctxClick(page, 'explorer');
    await page.waitForTimeout(200);
    await ctxMenu(page, '#alRtpHost .rtp-items');
    const clickedBlank = await ctxClick(page, 'explorer');
    await page.waitForTimeout(200);
    await page.unroute('**/template-library/reveal');
    check('两枚「在资源管理器中打开」都真发出请求，且带的是右键那一行（目录行带 path，空白处带空串＝库根）',
      clickedDirRow && clickedBlank &&
      revealBodies.length === 2 &&
      revealBodies[0].path === '内置' && revealBodies[1].path === '',
      JSON.stringify(revealBodies));

    // 真建一枚目录：右键空白处「新建目录」→ 页内 promptDialog 填名 → 确定。
    // promptDialog 的头写着「输入」，上面那台确认框观察器只认「确认」开头的头，不会替这一点确定。
    const dirName = 'e2e目录' + Date.now();
    await ctxMenu(page, '#alRtpHost .rtp-items');
    const prompted = await page.evaluate((nm) => {
      const item = document.querySelector('.ui-ctx:not([hidden]) [data-ctx-act="newdir"]');
      if (!item) return 'nomenu';
      item.click();
      const boxes = Array.prototype.slice.call(document.querySelectorAll('.modal'))
        .filter((b) => b.getBoundingClientRect().height > 0 && !b.dataset.e2eConfirmed);
      const box = boxes[boxes.length - 1];
      if (!box) return 'nomodal';
      const input = box.querySelector('input[type="text"]');
      const ok = Array.prototype.slice.call(box.querySelectorAll('button'))
        .find((b) => b.textContent.trim() === '确定');
      if (!input || !ok) return 'nofield';
      input.value = nm;
      ok.click();
      return 'ok';
    }, dirName);
    await page.waitForTimeout(1200); // POST /dirs + 整树重拉
    const madeDir = await page.evaluate((nm) => {
      const host = document.querySelector('#alRtpHost');
      const rows = Array.prototype.slice.call(host.querySelectorAll('.rtp-dir-row'));
      const hit = rows.find((r) => (r.querySelector('.rtp-name') || {}).textContent === nm);
      return {
        made: !!hit,
        path: hit ? hit.getAttribute('data-path') : null,
        system: hit ? hit.getAttribute('data-system') : 'no-row',
        // 新建的目录落在库根，与「内置」同一层：树上顶层 = 内置目录行 + 这一枚（库根没有模板行）。
        topCount: host.querySelectorAll('.rtp-items > li').length
      };
    }, dirName);
    check('右键空白处「新建目录」真建出一枚目录（树上有这一行、data-path 就是它，且它与「内置」同在库根）',
      prompted === 'ok' && madeDir.made === true && madeDir.path === dirName &&
      madeDir.system === null && madeDir.topCount === 2,
      JSON.stringify({ prompted, made: madeDir }));
    // 目录那一枚图标：库根现在常驻两枚真目录（「内置」与这一枚夹具），量的还是同一件事
    // （轮廓比 >1 的宽盒 + 那支写死的采样蓝，见上面 1a″ 那句「两处共用一枚构造器」）。
    const dirGlyph = await page.evaluate(() => {
      const svg = document.querySelector('#alRtpHost .rtp-dir-row .rtp-ico svg');
      if (!svg) return null;
      const bs = Array.prototype.slice.call(svg.querySelectorAll('path')).map((p) => p.getBBox());
      if (!bs.length) return null;
      const u = bs.reduce((a, b) => ({
        x: Math.min(a.x, b.x), y: Math.min(a.y, b.y),
        r: Math.max(a.r, b.x + b.width), b: Math.max(a.b, b.y + b.height)
      }), { x: bs[0].x, y: bs[0].y, r: bs[0].x + bs[0].width, b: bs[0].y + bs[0].height });
      return { ratio: +((u.r - u.x) / (u.b - u.y)).toFixed(3), color: getComputedStyle(svg).color,
               opacity: getComputedStyle(svg).opacity, cls: svg.getAttribute('class') || '' };
    });
    check('树上的目录图标与 dock 同一枚宽盒、同一支采样蓝（两处不再各画一份）',
      !!dirGlyph && dirGlyph.ratio > 1 && dirGlyph.color === 'rgb(84, 138, 247)' &&
      /ic-tint-blue/.test(dirGlyph.cls), JSON.stringify(dirGlyph));

    // ── 1aᐤ. 就地开合（2026-10-25 用户裁定「右边的树型改成图三那种」）──
    // 这一格量的是**导航**，Go 侧那道围栏只钉得住源码形状，量不到「点下去真的展开了」。四条各挡一种静默：
    //  · 点目录行没开合——这一栏开合只有这一条入口，点了什么都没发生就是这一族反复中招的那一类；
    //  · 换视图（旧的「一层层进」）：库根那几行若在这一屏消失，开合就变成了「换一层」；
    //  · 旧的折叠痕迹（.rtp-children / .rtp-toggle）长出任何一枚：两套导航互相盖；
    //  · `..` 那一行长回来——树的根就是库根，没有上一级可退，那一行是一条没有目标的动作。
    // 选中态的读数取 theme 那一格（`#alCfgMcTheme`），不取树上的 `.rtp-item.on`：
    // 收着的一层里的那一行本就画不在眼前，行不在眼前不等于没选中。
    const rootSel = (await snap()).themeValue;
    // 展开走 intoDir（幂等：已经开着就不点，再点是收起）——上一格刚建出它时它已经开着了。
    await intoDir(page, dirName);
    const level = await page.evaluate((nm) => {
      const host = document.querySelector('#alRtpHost');
      const row = host.querySelector('.rtp-dir-row[data-path="' + nm + '"]');
      return {
        open: !!row && !!row.querySelector('.ftw-open'),
        rows: host.querySelectorAll('.rtp-items > li').length,
        dirRows: host.querySelectorAll('.rtp-items > li.rtp-dir-row').length,
        upRow: host.querySelectorAll('.rtp-items > li[data-rtp="up"]').length,
        builtinRows: host.querySelectorAll('.rtp-item[data-builtin="1"]').length,
        // 库根那几行不许消失：树不换视图，开合只是在它下面插进一层。
        rootStill: !!host.querySelector('.rtp-dir-row[data-path="内置"]'),
        empty: (host.querySelector('.rtp-empty') || {}).textContent || '',
        nested: host.querySelectorAll('.rtp-children, .rtp-toggle').length
      };
    }, dirName);
    // 空目录展开就是空的（这一栏不再为它单画一行空态：空态只在整棵树都空时才给），
    // 所以「展开」这件事只能由三角那一枚 .ftw-open 与「库根那几行一个都没少」来证明。
    check('点目录行就地展开：三角转成开、库根那几行不消失、`..` 与折叠树那半列一根都不剩',
      level.open === true && level.upRow === 0 && level.rootStill === true && level.builtinRows === 0 &&
      level.nested === 0 && level.dirRows === 2 && level.rows === 2, JSON.stringify(level));
    // 再点一次＝收起：那一层在屏上不留任何痕迹（空态那一行也跟着走）。
    await page.evaluate((nm) => {
      const row = document.querySelector('#alRtpHost .rtp-dir-row[data-path="' + nm + '"]');
      if (row) row.click(); // 这一次是**收起**（上一格刚把它展开）
    }, dirName);
    await page.waitForTimeout(300);
    const backRoot = await page.evaluate((nm) => {
      const host = document.querySelector('#alRtpHost');
      const row = host.querySelector('.rtp-dir-row[data-path="' + nm + '"]');
      return {
        open: !!row && !!row.querySelector('.ftw-open'),
        emptyRows: host.querySelectorAll('.rtp-items > li.rtp-empty').length,
        upRow: host.querySelectorAll('.rtp-items > li[data-rtp="up"]').length,
        dirRows: host.querySelectorAll('.rtp-items > li.rtp-dir-row').length,
        tplRows: host.querySelectorAll('.rtp-items > li.rtp-item').length,
        rows: host.querySelectorAll('.rtp-items > li').length,
        dirRow: !!row,
        builtinDir: !!host.querySelector('.rtp-dir-row[data-path="内置"]')
      };
    }, dirName);
    check('再点一次收起：那一层在屏上不留痕迹，两枚目录行照旧列着、模板行仍为零',
      backRoot.open === false && backRoot.emptyRows === 0 && backRoot.upRow === 0 &&
      backRoot.dirRows === 2 && backRoot.tplRows === 0 &&
      backRoot.dirRow === true && backRoot.builtinDir === true, JSON.stringify(backRoot));
    // dock 那面换目录会清选中（它记的是「当前目录内某一条」），这一栏**刻意不清**：
    // st.sel 是节点配置里那个 theme 值，会写进 workConfig，展开一层看一眼就把它弄丢是丢配置。
    const selAfterBack = (await snap()).themeValue;
    check('开合来回都不动选中那一行（这一栏与 dock 相反：sel 是会写进 workConfig 的那个值）',
      rootSel !== '' && selAfterBack === rootSel, JSON.stringify({ rootSel, selAfterBack }));

    const dirMenu = await ctxMenu(page, '#alRtpHost .rtp-dir-row[data-path="' + dirName + '"]');
    check('右键一枚真目录给的是六条：展开或折叠 / 新建子目录 / 新建模板 / 在资源管理器中打开 / 刷新 / 删除目录（开合排第一）',
      (dirMenu.labels[0] === '展开' || dirMenu.labels[0] === '折叠') &&
      JSON.stringify(dirMenu.labels.slice(1)) === JSON.stringify(['新建子目录', '新建模板', '在资源管理器中打开', '刷新', '删除目录']) &&
      JSON.stringify(dirMenu.acts) === JSON.stringify(['toggle', 'newdir', 'newtpl', 'explorer', 'reload', 'deldir']),
      JSON.stringify(dirMenu));
    // 这一格钉的是「菜单里不许有点了必报错的条目」：此刻选中的还是出厂那一枚 classic（1a″ 起点进的是
    // 「内置」那一层、点的就是里面第一枚），它搬不动，所以「把选中的模板移进来」这时**不该**出现。
    // 同时钉住「设为导入目标」那条不再回来——它存的是 st.dir 那一枚隐式状态，读数（栏顶那行
    // 「导入到」）已按 2026-10-24 用户裁定整撤，只剩状态没有读数比没有入口更糟。
    // 真移动那条的正腿在 4b 末尾（选中的是刚上传的用户模板时）。
    check('没选着搬得动的模板时，目录那一行不给「把选中的模板移进来」，也再不提「设为导入目标」',
      dirMenu.acts.indexOf('movein') < 0 && dirMenu.acts.indexOf('importdir') < 0,
      JSON.stringify(dirMenu));
    await ctxClick(page, 'newtpl');
    // 局部名不能叫 intoDir——它和文件顶部那枚「进某一层」的 helper 同名，const 会把整个块作用域里的
    // helper 遮住（1a″ 那一格会当场 ReferenceError: Cannot access 'intoDir' before initialization）。
    const dirNewTplProbe = await page.evaluate((nm) => {
      const host = document.querySelector('#alRtpHost');
      const pop = host.querySelector('.rtp-upload-form');
      const inp = host.querySelector('input[data-rtp="tplname"]');
      return {
        formOpen: !!pop && pop.hidden === false && pop.getBoundingClientRect().height > 0,
        // 「导入到：___ ✕」那一行连同它的 ✕ 整族退场（用户那句「导入到这里面的东西没用去掉」）。
        dirtargetRows: host.querySelectorAll('[data-rtp="dirtarget"], .rtp-dirtarget, [data-rtp="cleardir"]').length,
        // 落点改由名字格那一串「目录/」表达：右键哪一行目录，前缀就是哪一行。
        nameValue: inp ? inp.value : 'NO-INPUT'
      };
    }, dirName);
    check('右键那枚目录点「新建模板」：表单开了、栏顶那行读数没了、落点当场写进名字格（前缀＝右键那一行）',
      dirNewTplProbe.formOpen === true && dirNewTplProbe.dirtargetRows === 0 &&
      dirNewTplProbe.nameValue === dirName + '/', JSON.stringify(dirNewTplProbe));
    // 收尾：只收表单（别把 1b 那句「进这一栏时表单收着」的起点弄脏），那串 `目录/` 前缀**故意留着**
    // ——它下面紧挨着的那格「删除目录」就是 product 侧唯一的撤前缀腿（alRtpDropDeadNamePrefix）。
    // ⚠ 这里绝不许顺手 `inp.value=''`：测试自己擦干净，产品那条腿就永远不会被量到，
    //   而后面上那两趟真上传的落点正是靠那条腿才没落进一枚已经删掉的目录。
    await page.evaluate(() => {
      const b = document.querySelector('#alRtpHost [data-rtp="upclose"]');
      if (b) b.click();
    });
    await page.waitForTimeout(200);
    // ⚠ 这一格是抓到过真缺陷的：Escape 只该收菜单。第一版没抢 capture，
    //   节点弹窗那条 document keydown（按最上层收起）与菜单那条**同时**收到这一下，
    //   整扇弹窗一起没了（表单填到一半被一键清空）。所以这里两头都要量。
    //   2026-10-24 改址后它原来挂在「右键出厂那一行」之后——出厂行现在整条菜单都不呼出，
    //   Escape 走的是宿主弹窗那条腿，这条判据在那儿变成恒真；改挂在真目录的菜单上，量的还是同一件事。
    await ctxMenu(page, '#alRtpHost .rtp-dir-row[data-path="' + dirName + '"]');
    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);
    const escKeeps = await page.evaluate(() => {
      const m = document.querySelector('.ui-ctx');
      const nm = document.querySelector('.rf-node-modal');
      return {
        menuHidden: !m || m.hidden,
        modalOpen: !!nm && nm.getBoundingClientRect().height > 0,
        // 库根没有模板行（出厂那 9 枚在 内置/ 那一层），所以这里数的是**这一层的行**，不是 .rtp-item。
        rowsStill: document.querySelectorAll('#alRtpHost .rtp-items > li').length
      };
    });
    check('Escape 只收起菜单，节点弹窗照旧开着（菜单那条 Esc 腿不许把宿主一起关了）',
      escKeeps.menuHidden === true && escKeeps.modalOpen === true && escKeeps.rowsStill > 0,
      JSON.stringify(escKeeps));
    const delDir = await page.evaluate((nm) => {
      const sel = '#alRtpHost .rtp-dir-row[data-path="' + nm + '"]';
      const row = document.querySelector(sel);
      if (!row) return 'norow';
      const r = row.getBoundingClientRect();
      row.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 6, clientY: r.top + r.height / 2 }));
      const item = document.querySelector('.ui-ctx [data-ctx-act="deldir"]');
      if (!item) return 'nomenu';
      item.click(); // 那扇确认窗由页内观察器统一接受
      return 'ok';
    }, dirName);
    await page.waitForTimeout(1200);
    const afterDel = await page.evaluate((nm) => {
      const host = document.querySelector('#alRtpHost');
      const inp = host.querySelector('input[data-rtp="tplname"]');
      return {
        gone: !host.querySelector('.rtp-dir-row[data-path="' + nm + '"]'),
        topCount: host.querySelectorAll('.rtp-items > li').length,
        // 那一串前缀指向的就是刚被删掉的这枚目录：产品侧必须自己撤掉（名字那一段留着）。
        nameValue: inp ? inp.value : 'NO-INPUT'
      };
    }, dirName);
    check('右键那枚目录点「删除目录」：确认之后树上不再有你这一行，库根退回只剩「内置」一枚（夹具自己收干净）',
      delDir === 'ok' && afterDel.gone === true && afterDel.topCount === 1,
      JSON.stringify({ delDir, afterDel }));
    check('删掉那枚目录时名字格里指向它的落点跟着撤（读数只剩名字格这一处，不留一个已经不存在的落点）',
      afterDel.nameValue === '', JSON.stringify(afterDel));

    // ── 1a′. 预览那一格是「桌面 + 一张纸」（2026-10-23 用户截图裁定）──
    // 旧形状：iframe 自己刷白、那张 A4 贴着左边界站着，右边一整块白——看着像「预览没画出来」。
    // 四条各挡一种静默：
    //  · 桌面色没落地（宿主那一格仍是弹窗底，或 iframe 又刷回白底把桌面整个盖住）；
    //  · 纸没居中（只在宽屏上碰巧好看，窄一格就贴边）；
    //  · 纸没有那道影（白页与深底之间只剩一条硬边，读不出「这是一张纸」）；
    //  · 那一层注入漏到后端（/preview 的回包会一路进导出件，界面诉求烙进了交付的简历里）。
    // ⚠ 纸的位置只在 iframe 自己的坐标系里量（contentDocument 的 rect 与父页的 rect 不是同一把尺，
    //   拿父页的 fr.left 去比里面的 pr.left 会偏出整个弹窗的偏移量）。
    const desk = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const pane = host.querySelector('[data-rtp-pane="preview"]');
      const frame = host.querySelector('.rtp-iframe');
      const out = {
        paneBg: getComputedStyle(pane).backgroundColor,
        frameBg: getComputedStyle(frame).backgroundColor,
        frameBorder: getComputedStyle(frame).borderTopWidth,
        bodyBg: 'NO-DOC', paperW: -1, offCenter: -9999, gutter: -1, shadow: 'NO-PAPER', style: false
      };
      let d = null;
      try { d = frame.contentDocument; } catch (e) { return out; }
      if (!d || !d.body) return out;
      const paper = d.body.firstElementChild;
      const view = d.documentElement.clientWidth;
      out.bodyBg = getComputedStyle(d.body).backgroundColor;
      out.style = !!d.getElementById('rtp-preview-desk');
      if (paper) {
        const r = paper.getBoundingClientRect();
        out.paperW = Math.round(r.width);
        out.offCenter = Math.round((r.left + r.width / 2) - view / 2);
        out.gutter = Math.round(view - r.width);
        out.shadow = getComputedStyle(paper).boxShadow;
      }
      return out;
    });
    check('预览那一格是深色桌面，iframe 自己不再刷白（桌面归宿主那一格）',
      desk.paneBg === 'rgb(30, 30, 30)' && desk.frameBg === 'rgba(0, 0, 0, 0)' &&
      desk.frameBorder === '0px' && desk.bodyBg === 'rgba(0, 0, 0, 0)',
      JSON.stringify({ paneBg: desk.paneBg, frameBg: desk.frameBg, frameBorder: desk.frameBorder, bodyBg: desk.bodyBg }));
    check('那张 A4 摆在桌面正中、两侧留出台面',
      desk.paperW > 700 && Math.abs(desk.offCenter) <= 2 && desk.gutter >= 24,
      JSON.stringify({ paperW: desk.paperW, offCenter: desk.offCenter, gutter: desk.gutter }));
    check('纸有一道影（缺了它白页与深底只剩一条硬边）',
      !!desk.shadow && desk.shadow !== 'none' && desk.shadow !== 'NO-PAPER', String(desk.shadow));
    const leak = await page.evaluate(async u => {
      // 预览现在回的是模板字节原样（2026-10-26 用户裁定「不进行空数据预览渲染。预览模板原有样式」）：
      // 这一趟同时量三件事——① 那一层桌面样式不烙进后端回包，② 回的是原有样式（字面 {{. 引用在场），
      // ③ 给的 data 不被执行（PROBE-DESK 一旦出现在回包里，就是「预览又拿数据渲了」的现行犯）。
      try {
        const r = await fetch(u + '/preview', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ template: 'classic', data: JSON.stringify({ basic: { name: 'PROBE-DESK' } }) })
        });
        const j = await r.json();
        const h = String((j.data || {}).html || '');
        return { status: r.status, has: h.includes('rtp-preview-desk'), probe: h.indexOf('PROBE-DESK') >= 0,
          literal: h.indexOf('{{.') >= 0 };
      } catch (e) { return { status: -1, has: true, probe: true, literal: false }; }
    }, BASE + '/api/ai/workers/' + WID + '/agentloop/template-library');
    check('那一层桌面样式只在界面，后端回包干净且不执行数据（回的是模板原有样式）',
      leak.status === 200 && leak.literal && !leak.has && !leak.probe, JSON.stringify(leak));

    const before = await snap();
    // 整库账按整树算（见 libCounts 那句）：库根那一屏此刻报 0 行，与「库被清空了」是同一个读数。
    const beforeLib = await libCounts(page);
    check('上传前库里只有内置那 9 套，且它们全挂在「内置」那一层下（「我的」一族为空）',
      beforeLib.mine.length === 0 && beforeLib.builtinCount === 9 && beforeLib.ids.length === 9 &&
      beforeLib.dirPaths.indexOf(BUILTIN_DIR) >= 0 &&
      beforeLib.paths.every(p => String(p).indexOf(BUILTIN_DIR + '/') === 0),
      JSON.stringify({ mine: beforeLib.mine, builtin: beforeLib.builtinCount, paths: beforeLib.paths }));
    check('theme 的真身是一枚隐藏 input（配置栏那枚手抄下拉已随裁定退场）',
      before.themeId === 'alCfgMcTheme' && before.themeTag === 'INPUT' && before.themeType === 'hidden',
      JSON.stringify({ id: before.themeId, tag: before.themeTag, type: before.themeType }));

    // ── 1b. 那张铺满右栏内容区的上传录入表单（2026-10-23 用户截图裁定：不采用弹出窗，用 modal-box
    //        样式的录入框覆盖整片右栏，提示词录入为 memo）──
    // 四条各挡一种静默：收不起来（少了 [hidden] 那条样式，.modal-box 的 display:flex 盖掉它）、
    // 入口长回两处（栏底常驻那一份没搬干净 ⇒ 两份 data-rtp="files"，上传只认第一枚）、
    // 看着开了其实没显形（只认 class 不认实量高度，会把「压成 0 高」读成开着）、
    // 只盖了一半（锚回 .rtp-stage 时页签留在表单外面；锚到 .rtp-main 时那句「正在调用模型整理模板…」
    // 被自己的表单盖住——两种都按几何露头，不按 DOM 计数）。
    const popClosed = await page.evaluate(readPop);
    check('进这一栏时那张上传表单收着（hidden 且实量高度 0）',
      popClosed.has && popClosed.hidden === true && popClosed.h === 0, JSON.stringify(popClosed));
    const entry = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      return {
        // 栏顶不许再有任何钮（2026-10-24 裁定「那个按钮就不要了」：那颗「＋导入」整撤，
        // 上一批同一条裁定撤掉了「＋目录」）。只数 .rtp-plus 判不出「换了个类名长回来」。
        headBtns: host.querySelectorAll('.rtp-list-head button').length,
        // 那颗文件钮全栏只此一枚：常驻栏底那一份若长回来就是两份 data-rtp="files"，上传只认第一枚。
        btns: host.querySelectorAll('label.rtp-upload-btn').length
      };
    });
    check('栏顶不再有常驻钮，且那颗文件钮全栏只此一枚（入口搬进右键菜单，栏底那一份没留下）',
      entry.headBtns === 0 && entry.btns === 1, JSON.stringify(entry));
    // 右键列表空白处：四条条目逐字点名——「新建目录」「新建模板」「在资源管理器中打开」「刷新」
    // （2026-10-24 同批裁定给每份菜单补了「刷新」，2026-10-26 又补「在资源管理器中打开」）。
    // 少一条就是那次裁定丢了一半（撤了常驻钮却没给出口，等于这一栏再也传不了模板）。
    // 这一条只钉条目清单，**不去点 explorer**：真点了会弹出文件管理器窗口（前面那一节已按「拦住请求」验过）。
    const rootMenu = await ctxMenu(page, '#alRtpHost .rtp-items');
    check('右键空白处给的是「新建目录 / 新建模板 / 在资源管理器中打开 / 刷新」四条（导入的入口就住在这条菜单里）',
      JSON.stringify(rootMenu.labels) === JSON.stringify(['新建目录', '新建模板', '在资源管理器中打开', '刷新']) &&
      JSON.stringify(rootMenu.acts) === JSON.stringify(['newdir', 'newtpl', 'explorer', 'reload']), JSON.stringify(rootMenu));
    check('点菜单里那条「新建模板」之后那张表单真的显形（量得到高度）',
      await ctxClick(page, 'newtpl') && (await page.evaluate(readPop)).h > 0);
    const popOpen = await page.evaluate(readPop);
    check('表单里那几件内容（文件钮 / 已选行 / 提示词 memo / 说明句）都住在这张表单内',
      popOpen.inPop === true, JSON.stringify({ inPop: popOpen.inPop }));
    // 「覆盖整图二」+ 2026-10-25「覆盖在一整块区域上」这两条裁定只能按几何量：表单的四边要包住
    // .rtp-body（左栏模板库 + 右栏页签与两格内容整块）。
    // 上一版那张居中 360px 小卡在 coversTabs/coversCover 两条上都会露边——只数 DOM 里有没有那张卡，
    // 判不出「铺满」与「居中一小块」这两种完全不同的形状；
    // 只铺右栏那一版（锚在 .rtp-cover）在 coversList 上露边，DOM 计数同样查不出来。
    check('那张表单铺满整片面板（四边包住 .rtp-body：左栏模板库、右栏页签与两格内容都在它下面）',
      popOpen.coversBody === true && popOpen.coversList === true &&
      popOpen.coversCover === true && popOpen.coversTabs === true && popOpen.coversStage === true,
      JSON.stringify({ body: popOpen.coversBody, list: popOpen.coversList, cover: popOpen.coversCover, tabs: popOpen.coversTabs, stage: popOpen.coversStage }));
    check('那句同步等待的读数（.rtp-notice）留在表单外面、排在表单下沿之后（没被自己盖住）',
      popOpen.noticeBelow === true, JSON.stringify({ noticeBelow: popOpen.noticeBelow }));

    // ── 1c. 那张表单的形状（2026-10-23 三条裁定：功能名「根据上传文档生成 HTML 模板」+ 一次一份 + memo）──
    // multiple 故意不带：一次一份的闸住在 handler（收到两份直接 400），前端多这一枚就是
    // 让人一次选三份再被拒一次；提示词那一格必须排在 </label> 外面，套在里面打字就成了点文件选择框。
    const shape = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const form = host.querySelector('.rtp-upload-form');
      const btn = host.querySelector('.rtp-upload-btn');
      const files = host.querySelector('input[data-rtp="files"]');
      const prompt = host.querySelector('[data-rtp="prompt"]');
      return {
        head: (form && form.querySelector('.modal-head') ? form.querySelector('.modal-head').textContent : '').trim(),
        btnText: btn ? btn.textContent.replace(/\s+/g, '') : '',
        multiple: files ? !!files.multiple : null,
        accept: files ? (files.getAttribute('accept') || '') : '',
        hasPrompt: !!prompt,
        promptTag: prompt ? prompt.tagName : '',
        promptInLabel: prompt ? !!(prompt.closest && prompt.closest('label')) : null,
        promptH: prompt ? Math.round(prompt.getBoundingClientRect().height) : 0,
        // 页脚那两枚钮：一张录入表单没有提交出口就是「填得再满也发不出去」。
        foot: form ? Array.prototype.slice.call(form.querySelectorAll('.modal-foot button'))
          .map(b => ({ t: b.textContent.trim(), up: b.getAttribute('data-rtp') })) : [],
        hint: (host.querySelector('.rtp-upload-hint') || {}).textContent || ''
      };
    });
    check('那张表单的头写着「根据上传文档生成 HTML 模板」（用户给的功能名，旧那句「上传新模板」不再出现）',
      shape.head.indexOf('根据上传文档生成') >= 0 && shape.head.indexOf('上传新模板') < 0, shape.head);
    check('文件格不带 multiple、只收 .html/.htm（一次一份的闸在 handler 那一侧）',
      shape.multiple === false && shape.accept.indexOf('.html') >= 0, JSON.stringify(shape));
    check('提示词那一格是 memo（textarea 且量得到高度，不再是一行 input）',
      shape.hasPrompt && shape.promptTag === 'TEXTAREA' && shape.promptH >= 60,
      JSON.stringify({ tag: shape.promptTag, h: shape.promptH }));
    check('提示词那一格不在 label 里（套进去打字就变成弹文件框）',
      shape.promptInLabel === false, JSON.stringify({ promptInLabel: shape.promptInLabel }));
    check('页脚两枚钮齐了：「取消」关这张表单、「生成 HTML 模板」提交（表单没有出口就是死旋钮）',
      shape.foot.length === 2 && shape.foot[0].up === 'upclose' && shape.foot[1].up === 'upgo',
      JSON.stringify(shape.foot));
    check('说明句写着「不成功不落地」（硬失败那条裁定在界面上看得见，不是只写在注释里）',
      shape.hint.indexOf('不成功不落地') >= 0, shape.hint);

    // ── 1c'. 「这一趟允许调用的工具」那一格（2026-10-27 批次3 的那枚旋钮）──
    // 为什么只能在这里量：Go 侧的静态围栏钉得到接线（chip 带 data-rtp-tool、fd.append('tools', …)、
    // handler 认这一维），钉不到「清单读回来以后页面上真列得出几颗、勾上去那一下有没有留下」。
    // 三个只有真进程/真浏览器才暴露的坑：
    //   · 清单是从 GET /api/tools 现读的——一次没读到，那一格只能是一句「没读到」，不许是空白格；
    //   · 「勾中 N 颗」那句读数若不在勾选时跟上，用户分不清自己点没点上（这一格刻意不整片重画）；
    //   · 容器不定高的话，几十颗 chip 会把页脚那颗「生成 HTML 模板」顶出表单——钮按不到，这趟发不出去。
    const toolsBox = await page.evaluate(async () => {
      const host = document.querySelector('#alRtpHost');
      const box = host.querySelector('.rtp-tools');
      const sub = host.querySelector('.rtp-tools-sub');
      const chips = box ? Array.prototype.slice.call(box.querySelectorAll('input[data-rtp-tool]')) : [];
      const j = await fetch('/api/tools').then(x => x.json()).catch(() => null);
      const all = (j && j.data && j.data.tools) || (j && j.tools) || [];
      const ro = all.filter(t => t && t.readOnly === true).map(t => t.name);
      const names = chips.map(cb => cb.getAttribute('data-rtp-tool'));
      // 拿第一颗量几何：这一族 2026-10-26 中招过（表单皮肤把裸 input 撑成 78×36 的白块）。
      const q = chips.length ? chips[0].getBoundingClientRect() : null;
      const lab = chips.length ? chips[0].closest('label') : null;
      const tx = lab ? lab.querySelector('span') : null;
      const form = host.querySelector('.rtp-upload-form');
      const go = host.querySelector('[data-rtp="upgo"]');
      const fr = form.getBoundingClientRect(), gr = go.getBoundingClientRect();
      return {
        n: chips.length,
        roCount: ro.length,
        // 列出来的必须**全是**只读那一族：可写的那几颗后端按 PolicyReadOnly 基座一律不放，
        // 把它们列进界面就是挂一颗「按下去什么也不会发生」的钮。
        roOnly: names.length > 0 && names.every(nm => ro.indexOf(nm) >= 0),
        subText: sub ? sub.textContent : '',
        chipW: q ? Math.round(q.width) : 0,
        chipH: q ? Math.round(q.height) : 0,
        nameShown: tx ? tx.textContent : '',
        // 名字格与勾选框是兄弟（不是把名字塞进 value/innerHTML）：它来自后端注册表，是外部输入。
        nameIsText: !!tx && tx.textContent === (chips.length ? chips[0].getAttribute('data-rtp-tool') : ''),
        goInside: gr.bottom <= fr.bottom + 1 && gr.top >= fr.top - 1,
        firstName: chips.length ? chips[0].getAttribute('data-rtp-tool') : ''
      };
    });
    check('那一格真列出了只读工具，颗数与 GET /api/tools 里 readOnly 那一族一样多、一颗可写的都没混进来',
      toolsBox.n > 0 && toolsBox.roOnly && toolsBox.n === toolsBox.roCount,
      JSON.stringify({ n: toolsBox.n, roCount: toolsBox.roCount, roOnly: toolsBox.roOnly }));
    check('那句读数写着「勾中 0 颗…一颗都不勾＝模型只看这份文档」（清单读回来了，不是空白格）',
      toolsBox.subText.indexOf('勾中 0 颗') >= 0 && toolsBox.subText.indexOf('只看这份文档') >= 0,
      toolsBox.subText);
    check('chip 没被表单皮肤撑成白条（勾选框量出来还是方框，名字写在旁边）',
      toolsBox.chipW <= 24 && toolsBox.chipH <= 24 && toolsBox.nameIsText && toolsBox.nameShown === toolsBox.firstName,
      JSON.stringify({ w: toolsBox.chipW, h: toolsBox.chipH, nameShown: toolsBox.nameShown }));
    check('几十颗 chip 没有把页脚那颗「生成 HTML 模板」顶出表单（容器定高、内部滚）',
      toolsBox.goInside === true, JSON.stringify({ goInside: toolsBox.goInside }));

    await page.click('#alRtpHost .rtp-tools input[data-rtp-tool]');
    const ticked = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const chips = Array.prototype.slice.call(host.querySelectorAll('.rtp-tools input[data-rtp-tool]'));
      return {
        checked: chips.filter(c => c.checked).map(c => c.getAttribute('data-rtp-tool')),
        subText: (host.querySelector('.rtp-tools-sub') || {}).textContent || ''
      };
    });
    check('点第一颗就勾上了，且那句读数当场改成「勾中 1 颗」（这一格不整片重画也能同步）',
      ticked.checked.length === 1 && ticked.checked[0] === toolsBox.firstName &&
      ticked.subText.indexOf('勾中 1 颗') >= 0, JSON.stringify(ticked));

    // 再点一次必须撤得掉：这一维不是单向开关（「勾中 0 颗＝模型只看这份文档」那一档是真档，
    // 后端 newResumeTplTools 在名单为空时交出的是 nil 接口，下发清单就只剩那颗输出工具）。
    // 撤完立刻再点回来，让下面那一趟带着一颗工具发出去。
    await page.click('#alRtpHost .rtp-tools input[data-rtp-tool]');
    const offAgain = await page.evaluate(() => ({
      n: Array.prototype.slice.call(document.querySelectorAll('#alRtpHost .rtp-tools input[data-rtp-tool]'))
        .filter(c => c.checked).length,
      sub: (document.querySelector('#alRtpHost .rtp-tools-sub') || {}).textContent || ''
    }));
    check('再点一次取消勾选（读数退回「勾中 0 颗」——那一档是真档，不是只能加不能减）',
      offAgain.n === 0 && offAgain.sub.indexOf('勾中 0 颗') >= 0, JSON.stringify(offAgain));
    await page.click('#alRtpHost .rtp-tools input[data-rtp-tool]');

    await page.fill('#alRtpHost textarea[data-rtp="prompt"]', PROMPT_TEXT);
    // 关掉再点开：那张表单收起只走 hidden，销毁就把用户刚填的那一段备忘一起丢了（文件格同一个道理）。
    await page.evaluate(() => {
      const b = document.querySelector('#alRtpHost [data-rtp="upclose"]');
      if (b) b.click();
    });
    await page.waitForTimeout(150);
    const popHided = await page.evaluate(readPop);
    check('✕ 收得掉这张表单（hidden 且实量高度 0，不是只改了个 class）',
      popHided.hidden === true && popHided.h === 0, JSON.stringify(popHided));
    const reopened = await openUploadPop(page);
    const popDraft = await page.evaluate(readPop);
    check('再点开还是他刚写的那一段（表单常驻 DOM，收起不清草稿）',
      reopened && popDraft.draft === PROMPT_TEXT, JSON.stringify({ reopened, draft: popDraft.draft }));
    await fakeReset();
    // 这一趟的「没再问确认窗」只数本趟新出现的：1a‴ 那一段删夹具目录时**就该**问一次
    // （危险动作要确认），拿整页累计计数判会把那条合法确认算成这趟的第二道闸。
    const confirmMark = (await readConfirms()).length;
    await page.setInputFiles('#alRtpHost input[data-rtp="files"]', TPL_FILE);
    // 选完文件**不发请求**（2026-10-23 改判：提交权归页脚那颗钮）。这一条只能从替身那侧量：
    // 界面此刻什么都没变，选完即发与点钮才发在 DOM 上是同一个样子。
    const pickedOnly = await page.evaluate(readPop);
    const sentOnPick = importOnly(await fakeCalls()).length;
    check('选完文件只回显「已选：<文件名>」，一趟模型都没发（提交只认页脚那颗钮）',
      pickedOnly.picked.indexOf(TPL_ID) >= 0 && sentOnPick === 0,
      JSON.stringify({ picked: pickedOnly.picked, sent: sentOnPick }));

    // 选完文件会重画整片面板（change 委托那条腿）——刚勾上的那颗必须留着。
    // chip 整片重写的判据刻意是「名单签名」而不是「名单+勾选」：把勾选放进签名，
    // 每一次重画都会 innerHTML 换掉用户点中的那枚，界面上一闪，谁也说不清是没勾上还是被换掉。
    const keepTick = await page.evaluate(() => Array.prototype.slice.call(
      document.querySelectorAll('#alRtpHost .rtp-tools input[data-rtp-tool]'))
      .filter(c => c.checked).map(c => c.getAttribute('data-rtp-tool')));
    check('选完文件那次重画没把刚勾上的那颗换掉（留下的正是那一颗）',
      JSON.stringify(keepTick) === JSON.stringify([toolsBox.firstName]),
      JSON.stringify({ keep: keepTick, want: toolsBox.firstName }));

    // ── 1c‖ 此刻量几何：已选那一行必须**在虚线框里面**（2026-10-25 用户截图裁定「上传文档应该调整到选中框内」）──
    // 为什么还要真量一次：Go 那侧的静态围栏只钉得到**先后**（那一行排在 </label> 之后、drop 收尾之前），
    // 量不到屏幕上的包含关系——虚线若没跟着搬到那件容器身上（样式漏改），DOM 位置全对、屏幕上那一行照旧在框外。
    // 四边都比（含 1.5px 边框与 9/10px 内距，留 1px 取整容差）；只比 top 会放过「横向溢出框外」那种形状。
    const boxed = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const drop = host.querySelector('.rtp-upload-drop');
      const line = host.querySelector('.rtp-upload-file');
      const btn = host.querySelector('.rtp-upload-btn');
      if (!drop || !line || !btn) return { ok: false, why: 'missing-node' };
      const r = drop.getBoundingClientRect(), q = line.getBoundingClientRect();
      return {
        ok: true,
        inside: q.left >= r.left - 1 && q.right <= r.right + 1 && q.top >= r.top - 1 && q.bottom <= r.bottom + 1,
        dropBorder: getComputedStyle(drop).borderTopStyle,
        btnBorder: getComputedStyle(btn).borderTopStyle,
        inLabel: !!(line.closest && line.closest('label')),
        text: line.textContent.trim(),
        drop: [Math.round(r.left), Math.round(r.top), Math.round(r.width), Math.round(r.height)],
        line: [Math.round(q.left), Math.round(q.top), Math.round(q.width), Math.round(q.height)]
      };
    });
    check('已选那一行量在虚线框里面，且那一圈 dashed 长在容器上、那颗文件钮不再自己一圈',
      boxed.ok && boxed.inside === true && boxed.dropBorder === 'dashed' &&
      boxed.btnBorder !== 'dashed' && boxed.inLabel === false, JSON.stringify(boxed));

    // 那颗 ✕ 的行为面：它必须**只**去掉这一份。这一条是上面那件容器存在的理由——
    // 「那一行排在 </label> 之后」看着像排版偏好，其实是：label 套着的控件都是那颗文件钮的替身，
    // 塞进 label 之后点 ✕ 会连带弹一次文件选择框（用户想撤掉这份，结果被塞了一份新的进去）。
    // 判据取 playwright 的 filechooser 事件：真弹窗在 headless 里出不来，但那一下请求一定看得见。
    let chooserFired = 0;
    const onChooser = () => { chooserFired++; };
    page.on('filechooser', onChooser);
    await page.click('#alRtpHost [data-rtp="upclear"]');
    await page.waitForTimeout(200);
    page.off('filechooser', onChooser);
    const cleared = await page.evaluate(readPop);
    check('点「✕ 去掉这份」只清这一份、不弹文件选择框',
      chooserFired === 0 && cleared.picked.indexOf('还没选文件') >= 0,
      JSON.stringify({ chooserFired, picked: cleared.picked }));
    await page.setInputFiles('#alRtpHost input[data-rtp="files"]', TPL_FILE);
    const repick = await page.evaluate(readPop);
    check('去掉之后还能重新选同一份（那颗 ✕ 不是把入口一起拆了）',
      repick.picked.indexOf(TPL_ID) >= 0, JSON.stringify(repick.picked));

    await page.click('#alRtpHost [data-rtp="upgo"]');

    // 同步等待期间那一句必须看得见（假模型每一跳睡 1200ms，这一窗是留给断言侧量的）。
    // 那一句 2026-10-24 起带文件名：念的与选的是不是同一份，界面上从此说得出话。
    const flying = await waitForNotice(page, '正在整理「', 6000);
    check('整理期间面板写着「正在整理「<这份文档的名字>」…」（同步等待看得见，不是发出去就没影）',
      flying.hit, JSON.stringify({ text: flying.text }));
    check('整理没跑完时列表里还没有这一行（盘上无 = 界面上无，两处同一本账）',
      flying.hit && flying.rows.indexOf(TPL_ID) < 0, JSON.stringify(flying.rows));

    const landed = await waitForRow(page, TPL_ID, 40000);
    const done = await waitForNotice(page, '已整理成模板', 15000);
    const after = await snap();
    check('上传后面板列出这一份并算成「我的」一族', landed && after.mine.indexOf(TPL_ID) >= 0, JSON.stringify(after.mine));
    check('回执点名了档位与轮数（「上传的已经是一份模板，模板原样保留」+「跑了 2 轮」）',
      done.hit && done.text.indexOf('模板原样保留') >= 0 && done.text.indexOf('2 轮') >= 0, done.text);

    // 勾选那颗旋钮的**终点**判据：勾中的那颗只读工具必须出现在发给模型的下发清单里。
    // 上面那几格量的都是界面（列得出来、点得上、重画不换掉），只有替身这一侧能证「真发出去了」——
    // fd.append('tools', …) 写成别的字段名、handler 那维没接上、后端把勾中的那颗筛没了，
    // 在页面上都是同一个样子（chip 照旧勾着、回执照旧成功）。
    // ⚠ 第一位仍是那颗输出工具（withTools 把白名单 append 在后面），所以这里比的是「包含 + 不止一颗」。
    const sentTools = importOnly(await fakeCalls()).map(c => (c.toolNames || []).join(','));
    check('勾中的那颗只读工具真进了发给模型的下发清单（两跳都带着它，不只是界面勾着）',
      sentTools.length >= 2 && sentTools.every(s => s.split(',').indexOf(toolsBox.firstName) >= 0) &&
      sentTools.every(s => s.split(',').length >= 2),
      JSON.stringify({ picked: toolsBox.firstName, sent: sentTools }));
    // 勾中的那一份**不撤**：整理成功那一刻表单自己就收了（st.upOpen=false，见 04a 那一路），
    // 表单收起后那些 chip 不在屏上，page.click 会因「不可见」直接报错——为了撤一次勾选去重开那张表单，
    // 等于把后面每一格的起点都换掉。留着它的后果是清楚的：后面那趟多下发一颗只读工具，
    // 而假模型从不点它（下发清单只认第一位那颗输出工具），跑的轮数与盘上落件一概不变。
    // 反向钉「不采用弹出窗」（2026-10-23 用户裁定）：这一趟的代价由那张铺满右栏的表单自己交代
    // （头写着功能名、说明句写着「点『生成 HTML 模板』后要等模型跑完」），页脚那颗钮就是同意本身。
    // 从这一趟起点到此刻，页面上不该再多出任何确认框——出现即说明表单之外又长了一扇窗，同一件事问了两遍。
    const confirmsThisRun = (await readConfirms()).slice(confirmMark);
    check('上传那一趟没有再问一扇确认窗（提交即同意；页脚那颗钮之外不许再有第二道闸）',
      confirmsThisRun.length === 0, JSON.stringify(confirmsThisRun));
    const promptAfter = await page.evaluate(() => {
      const p = document.querySelector('#alRtpHost textarea[data-rtp="prompt"]');
      const f = document.querySelector('#alRtpHost input[data-rtp="files"]');
      const l = document.querySelector('#alRtpHost .rtp-upload-file');
      return {
        prompt: p ? p.value : null, files: f ? f.value : null,
        picked: l ? l.textContent : null
      };
    });
    check('跑完那一段备忘、文件格与「已选」那一行都清空（留着下一趟会把上一份的要求再发一遍）',
      promptAfter.prompt === '' && promptAfter.files === '' && (promptAfter.picked || '').indexOf('还没选文件') >= 0,
      JSON.stringify(promptAfter));
    check('正面控制：按同一个 diskPath 认得到出厂那份（模板库根这一级漂了，下面那十几格「文件不在」会一起假绿）',
      libraryRootAlive(), diskPath('内置' + path.sep + 'classic.html'));
    check('盘上真的落到全局模板库（<数据根>/work/template/）下',
      !!tplOnDisk() && fs.existsSync(tplOnDisk()), tplOnDisk() || '未给 MOWEN_E2E_WS');
    check('传完即选中，并推回 theme 那一格（面板显示的就是保存要写的那个）',
      after.on === TPL_ID && after.themeValue === TPL_ID,
      JSON.stringify({ on: after.on, themeValue: after.themeValue }));
    check('预览 iframe 渲染的就是刚上传那一份（自制的标记串在页面里）',
      after.marker && after.srcdocLen > 100, JSON.stringify({ marker: after.marker, srcdocLen: after.srcdocLen }));
    // 整理成功后必须自动收起：那张表单盖着的正是右栏内容区里刚渲出来的那一份预览，
    // 不收起就是「传完了却看不见传完长什么样」。
    const popAfter = await page.evaluate(readPop);
    check('整理成功后那张表单自动收起（刚渲出来的预览就在它底下，别拿表单盖着自己的成果）',
      popAfter.hidden === true && popAfter.h === 0, JSON.stringify(popAfter));

    // ── 1d. 后台那一趟的账（替身自报）：几次、哪颗工具、收到没收到那句提示词、回贴有没有牙 ──
    const hops1 = importOnly(await fakeCalls());
    check('这一趟真的跑了两次模型调用（首轮故意不合格、二轮才扶正）',
      hops1.length === 2 && hops1[0].firstRound === true && hops1[1].firstRound === false,
      JSON.stringify(hops1.map(c => ({ n: c.n, tool: c.toolName, first: c.firstRound }))));
    check('已经是模板的那一份下发的是 save_resume_data（只交数据，连改模板的工具都不给）',
      hops1.length > 0 && hops1.every(c => c.toolName === 'save_resume_data'),
      JSON.stringify(hops1.map(c => c.toolName)));
    check('面板上那句提示词真的到了模型（字段名对了但值是空的，界面上完全看不出来）',
      hops1.length > 0 && hops1.every(c => String(c.reqSection || '').indexOf('双栏') >= 0),
      JSON.stringify(hops1.map(c => c.reqSection)));
    check('不合格那一轮被原话回贴（第二轮请求里看得见「一个非空的值都没有」那句）',
      hops1.length >= 2 && String(hops1[1].feedbackHead || '').indexOf('一个非空的值都没有') >= 0,
      JSON.stringify(hops1[1] ? hops1[1].feedbackHead : '没有第二轮'));

    // 两份产物：模板 = 上传原文（口径「已是模板就不改它」），数据 = agent 交回来的那一份。
    const tplBytes = readDisk(tplOnDisk());
    check('盘上模板仍是**上传那一份原文**（标记串在、替身交回的那份没被采用）',
      tplBytes.indexOf(MARKER) >= 0 && tplBytes.indexOf(FI.TEMPLATE_MARKER) < 0, tplBytes.slice(0, 90));
    // 2026-10-26 用户裁定「新建模板是生成 html 模板以及 json schema」「数据规则需要每个模板对应一个文件」：
    // 盘上那一对从 <id>.html + <id>.json（配套演示数据）换成 <id>.html + <id>.schema.json（数据规则）；
    // 配套数据那一族整族撤掉（同日裁定「预览示例不需要，砍掉」）。
    const schemaBytes = readDisk(tplSchemaOnDisk());
    check('数据规则 JSON Schema 与模板同主干落在同一个目录（<id>.html 旁边一份 <id>.schema.json）',
      !!tplSchemaOnDisk() && fs.existsSync(tplSchemaOnDisk()) && schemaBytes.indexOf('properties') >= 0,
      (tplSchemaOnDisk() || '未给 MOWEN_E2E_WS') + ' | ' + schemaBytes.slice(0, 60));
    check('不再落那份配套数据 <id>.json（示例数据整族撤掉，留着就是一份没有读者的演示数据）',
      !!diskPath(TPL_ID + '.json') && !fs.existsSync(diskPath(TPL_ID + '.json')), diskPath(TPL_ID + '.json'));
    // 界面上也不再有可编辑的「数据 JSON」格。改判之后要量的是另一件事：
    // 回执里点名了「两份产物」（模板 + 数据规则）以及规则文件落在哪。
    const receipt1 = await page.evaluate(() => {
      const n = document.querySelector('#alRtpHost .rtp-notice');
      return n ? n.textContent.trim() : '';
    });
    check('回执点名了两份产物（模板已落盘 + 数据规则已生成并存成 <id>.schema.json）',
      receipt1.indexOf('已整理成模板') >= 0 &&
      receipt1.indexOf('数据规则（JSON Schema）已按这份模板生成并存在「' + TPL_ID + '.schema.json」里') >= 0,
      receipt1.slice(0, 160));

    // ── 1b. 右栏两级页签（2026-10-26 用户裁定「改成两个 tab：html模板（下面两个 tab：模板预览，
    //    模板代码），数据规则（json schema）」）──
    // 断言四件事：一级两枚与二级两枚的名字与顺序、默认停在「HTML模板 › 模板预览」、
    // 切过去只切 .active（三格常驻 DOM，iframe 与代码格都不许被重建）、
    // 二级那一排在切到「数据规则」时收起（它只属于 HTML模板 那一层）。
    const tabState = () => page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const tabs = Array.prototype.slice.call(host.querySelectorAll('[data-rtp-tab]'))
        .map(b => ({ key: b.getAttribute('data-rtp-tab'), label: b.textContent.trim(), on: b.classList.contains('active') }));
      const subs = Array.prototype.slice.call(host.querySelectorAll('[data-rtp-sub]'))
        .map(b => ({ key: b.getAttribute('data-rtp-sub'), label: b.textContent.trim(), on: b.classList.contains('active') }));
      const panes = Array.prototype.slice.call(host.querySelectorAll('[data-rtp-pane]'))
        .map(p => ({ key: p.getAttribute('data-rtp-pane'), on: p.classList.contains('active'),
                     shown: getComputedStyle(p).display !== 'none' }));
      const subRow = host.querySelector('.rtp-tabs-sub');
      const rule = host.querySelector('.rtp-rule');
      const frame = host.querySelector('.rtp-iframe');
      return {
        tabs, subs, panes,
        subRowShown: subRow ? getComputedStyle(subRow).display !== 'none' : null,
        ruleLen: rule ? rule.value.length : 0,
        ruleReadOnly: rule ? !!rule.readOnly : null,
        ruleSaveBtn: !!host.querySelector('[data-rtp="rulesave"]'),
        srcdocLen: frame ? (frame.getAttribute('srcdoc') || '').length : 0
      };
    });
    // 取当前显形那一格：on 与 shown 必须指同一格（只改类不生效的 CSS 会在这里露头）
    const shownPane = s => s.panes.filter(p => p.on).map(p => p.key).join(',');
    const shownOk = s => s.panes.every(p => p.shown === p.on);

    const t0 = await tabState();
    check('一级是两个页签「HTML模板 / 数据规则」，默认停在 HTML模板',
      // 2026-10-26 晚「大纲」「数据范围」两枚被去掉（那两份工件只为喂这两格面板、面板删了就是死代码，
      // 已从 tplimport 一并剥离）：现在一级只有「HTML模板 / 数据规则」两枚。
      // 默认仍停在 HTML模板：这一栏的约定是「开栏先看渲出来什么样」，传完不许把人甩到别的页。
      t0.tabs.length === 2 && t0.tabs[0].label === 'HTML模板' && t0.tabs[1].label === '数据规则' &&
      t0.tabs[0].on && !t0.tabs[1].on,
      JSON.stringify(t0.tabs));
    check('二级是「模板预览 / 模板代码」，默认停在预览（开栏要看的是渲出来什么样，不是源码）',
      t0.subs.length === 2 && t0.subs[0].label === '模板预览' && t0.subs[1].label === '模板代码' &&
      t0.subs[0].on && !t0.subs[1].on,
      JSON.stringify(t0.subs));
    check('默认只显预览那一格，代码格与数据规则格常驻 DOM 但收起',
      shownPane(t0) === 'preview' && shownOk(t0) && t0.panes.some(p => p.key === 'code') &&
      t0.panes.some(p => p.key === 'rule'),
      JSON.stringify({ pane: shownPane(t0), shownOk: shownOk(t0), panes: t0.panes }));
    check('二级那一排在「HTML模板」下露着',
      t0.subRowShown === true, JSON.stringify({ subRowShown: t0.subRowShown }));

    // ── 「大纲」「数据范围」两格已在 2026-10-26 晚被去掉（面板删了，后端那两份工件是死代码，
    //    一并从 tplimport 剥掉）：一级现在只有「HTML模板 / 数据规则」，下面直接验证「数据规则」一格 ──

    // 切到「数据规则」：二级那一排必须收起，且 schema 真的读回来了（空框＝没读到，与模板没引用长得一样）。
    await page.evaluate(() => document.querySelector('#alRtpHost [data-rtp-tab="rule"]').click());
    await page.waitForTimeout(600);
    const t1 = await tabState();
    check('点「数据规则」后该格显形、预览格收起，iframe 不被销毁（srcdoc 还在）',
      shownPane(t1) === 'rule' && shownOk(t1) && t1.srcdocLen > 100,
      JSON.stringify({ pane: shownPane(t1), shownOk: shownOk(t1), srcdocLen: t1.srcdocLen }));
    check('切到「数据规则」后二级那一排收起（它只属于 HTML模板 那一层）',
      t1.subRowShown === false, JSON.stringify({ subRowShown: t1.subRowShown }));
    // 这份 schema 由模板推导而来（2026-10-26 用户裁定）：它列的顶层栏目必须与**同一份回包里那串
    // roots 逐枚相同**——两个出口是同一次推导的两个样子，差一枚就等于这一页说的与勾选框那一格
    // 说的不是同一份模板（而这份夹具是哪一份模板、它引用了哪几栏，本文件不该写死）。
    const shownId = await page.evaluate(() => {
      const row = document.querySelector('#alRtpHost .rtp-item.on');
      return row ? row.getAttribute('data-rtp-list') : '';
    });
    const rootsNow = await (async () => {
      const d = await (await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) +
        '/agentloop/template-library/schema?template=' + encodeURIComponent(shownId))).json();
      return (d && d.data && d.data.roots) || [];
    })();
    const schemaProps = await page.evaluate(() => {
      const v = document.querySelector('#alRtpHost .rtp-rule').value;
      try { const j = JSON.parse(v); return { keys: Object.keys(j.properties || {}).sort(), type: j.type }; }
      catch (e) { return null; }
    });
    check('数据规则那一格读回的 JSON Schema＝这份模板自己声明的那些栏目（同一次推导的两个样子）',
      !!schemaProps && schemaProps.type === 'object' && schemaProps.keys.length > 0 &&
      schemaProps.keys.join(',') === rootsNow.slice().sort().join(','),
      JSON.stringify({ id: shownId, props: schemaProps, roots: rootsNow, ruleLen: t1.ruleLen }));
    // 2026-10-26 用户裁定「数据规则可修改」：那一格不再是只读的派生视图，而是这一份模板
    // 规则文件的编辑框（改完点「保存规则」写回 <id>.schema.json）。
    check('数据规则那一格可改（不是只读的派生视图），旁边有「保存规则」钮',
      t1.ruleReadOnly === false && t1.ruleSaveBtn === true,
      JSON.stringify({ ruleReadOnly: t1.ruleReadOnly, ruleSaveBtn: t1.ruleSaveBtn }));
    // 真的改一版存回去：盘上那一枚文件必须变成人写的这一版，且再读回来还是它
    // （「存了但读回来还是推导那一版」在界面上看不出来，只有真盘 + 真请求量得出）。
    const ruleSaved = await page.evaluate(async (a) => {
      const host = document.querySelector('#alRtpHost');
      const box = host.querySelector('.rtp-rule');
      box.value = a.mine;
      box.dispatchEvent(new Event('input', { bubbles: true }));
      host.querySelector('[data-rtp="rulesave"]').click();
      for (let t = 0; t < 60; t++) {
        const n = host.querySelector('.rtp-notice');
        if (n && n.textContent.indexOf('数据规则已保存进') >= 0) return n.textContent.trim();
        await new Promise(r => setTimeout(r, 100));
      }
      return (host.querySelector('.rtp-notice') || {}).textContent || '';
    }, { mine: '{"type":"object","properties":{"e2eExtra":{"type":"string"}},"required":["e2eExtra"]}' });
    check('点「保存规则」后回执点名了写进的那枚文件',
      ruleSaved.indexOf('数据规则已保存进') >= 0 && ruleSaved.indexOf(TPL_ID + '.schema.json') >= 0,
      ruleSaved.slice(0, 120));

    // 切回「HTML模板 › 模板预览」：iframe 那份 srcdoc 必须还在（格常驻 DOM，切页签不该重建它）。
    await page.evaluate(() => {
      document.querySelector('#alRtpHost [data-rtp-tab="tpl"]').click();
      document.querySelector('#alRtpHost [data-rtp-sub="preview"]').click();
    });
    await page.waitForTimeout(300);
    const t2 = await tabState();
    check('切回「HTML模板 › 模板预览」后预览格还在（两格都没被重建）',
      shownPane(t2) === 'preview' && shownOk(t2) && t2.srcdocLen > 100 && t2.subRowShown === true,
      JSON.stringify({ pane: shownPane(t2), srcdocLen: t2.srcdocLen, subRowShown: t2.subRowShown }));

    // ── 1c. 切到「HTML模板 › 模板代码」那一页：源码懒加载进代码格，并把「这一份改不改得动」说破 ──
    // 三条：① 切过去那一次真的去读了源码（空框＝没加载，与「模板本身是空的」长得一样）；
    //      ② 代码格能打字（人改过之后 st.code 跟着走，保存交的就是这一版）；
    //      ③ 内置行与「我的」行那句来源说明不一样（内置＝改的是「内置」目录里那一份、重启不冲回出厂值）。
    // 2026-10-26：这一页从一级页签「改模板」收成二级页签「模板代码」（两级页签那一刀）。
    await page.evaluate(() => document.querySelector('#alRtpHost [data-rtp-sub="code"]').click());
    await page.waitForTimeout(1200);
    const editState = () => page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const code = host.querySelector('.rtp-edit-code');
      const src = host.querySelector('.rtp-edit-src');
      const v = code ? code.value : '';
      return {
        pane: Array.prototype.slice.call(host.querySelectorAll('[data-rtp-pane]'))
          .filter(p => p.classList.contains('active')).map(p => p.getAttribute('data-rtp-pane')).join(','),
        codeLen: v.length,
        // 代码格里的行数：读出口过 htmlfmt.Format（2026-10-24 用户裁定「显示的 html 必须规范、格式化」），
        // 出厂那一份在盘上是一整行，格式化后必然上百行——量这一格只在这套 e2e 里有牙。
        codeLines: v ? v.split('\n').length : 0,
        // 「另存为」那一格与该行的骨架（同批裁定撤掉）：两枚都判「不在」才算干净。
        footRow: !!host.querySelector('.rtp-edit-foot'),
        asInput: !!host.querySelector('[data-rtp="edas"]'),
        src: src ? src.textContent : '',
        // ── 2026-10-25 版面改版那三条形状（用户截图「优化这个界面布局」）──────────────
        // 三条都是**几何**，不是「字在不在」：改版的靶子正是「提示词那一格占几行高」
        // 与「底部说明占几行」，只有真浏览器量得到（Go 侧围栏钉得住文案，钉不住高度）。
        //  ① 提示词是一行 <input>（≤36px）：一句话的事不该占三行的框，那 30px 归代码格；
        //  ② 底部说明只有一行（按行高算，不数字符）：三行灰字贴底边既没层级又挡代码；
        //  ③ 标题条与代码格同住一张 .rtp-edit-box：两颗钮管的是框里那一格，得看得出来。
        promptTag: (host.querySelector('.rtp-edit-prompt') || {}).tagName || '',
        promptH: Math.round((host.querySelector('.rtp-edit-prompt') || { getBoundingClientRect: () => ({ height: 0 }) }).getBoundingClientRect().height),
        // 2026-10-31：底部那行静态说明已移进代码格占位符（用户要求「备注说明一律进录入框」），
        // 这一格改成读占位符：两条路与「改坏了怎么收场」都还在，只是有内容时随占位符一起隐去。
        codePlaceholder: code ? code.placeholder : '',
        boxHasBoth: (() => {
          const b = host.querySelector('.rtp-edit-box');
          return !!b && !!b.querySelector('.rtp-edit-code-head') && !!b.querySelector('.rtp-edit-code');
        })()
      };
    });
    const e0 = await editState();
    // 2026-10-26：这一页从一级页签「改模板」收成二级页签「模板代码」（pane 键随之改成 'code'）。
    check('切到「HTML模板 › 模板代码」那页后源码真读进来了（不是一格空框）',
      e0.pane === 'code' && e0.codeLen > 50, JSON.stringify(e0));
    check('「我的」模板那一行点破「保存就直接覆盖这一份」',
      e0.src.indexOf('覆盖') >= 0, e0.src);
    // 这一格只钉「代码格交出来的是多行、不是盘上那一整坨」：格式化那件事的真牙在下面 e1 那一格
    // （出厂那份盘上一整行 → 回包上百行，量的是同一条读出口）。
    // 为什么这里不卡 20 行：这枚夹具是套件自己写的一份极短模板（五个标签），
    // 格式化之后就是十几行——拿 20 去卡它，量到的是夹具长度，不是「读出口有没有格式化」。
    check('代码格里是格式化过的多行源码（不是盘上那一整行），且「另存为」那一格已撤',
      e0.codeLines > 1 && !e0.footRow && !e0.asInput,
      JSON.stringify({ lines: e0.codeLines, foot: e0.footRow, as: e0.asInput }));
    // 2026-10-25 版面改版：三条几何形状（理由见 editState 里那三格）。
    // 为什么钉在这里而不另开套件：这三条与上面几条量的是同一页、同一时刻的同一棵 DOM，
    // 分两套就是「各起一份服务各量一半」，改一处另一处漂了也没人知道。
    check('提示词那一格是一行（≤36px），不是原来那枚三行高的框',
      e0.promptTag === 'INPUT' && e0.promptH > 0 && e0.promptH <= 36,
      JSON.stringify({ tag: e0.promptTag, h: e0.promptH }));
    check('代码格占位符交代了两条路与「改坏了怎么收场」（原底部那行说明已移入框内）',
      e0.codePlaceholder.indexOf('提示词只改你点名的地方') >= 0 &&
      e0.codePlaceholder.indexOf('放弃改动') >= 0,
      e0.codePlaceholder);
    check('标题条与代码格同住一张卡（两颗钮管的就是框里那一格）',
      e0.boxHasBoth, String(e0.boxHasBoth));
    const typed = await page.evaluate(() => {
      const box = document.querySelector('#alRtpHost .rtp-edit-code');
      box.value = box.value + '<!--RT-E2E-->';
      box.dispatchEvent(new Event('input', { bubbles: true }));
      return box.value.indexOf('RT-E2E') >= 0;
    });
    check('代码格能改（改完那一版就是「保存代码」要交上去的字节）', typed, String(typed));
    // 换到内置那一行：源码跟着换，那句来源说明也要跟着换成「改的是『内置』目录里那一份、重启不冲回」。
    // 出厂那一行现在住在 内置/ 那一层（第九回合），pickRow 会先退库根、再进那一层去点。
    check('点得到「内置」目录里那一枚 classic 行（先退库根再进那一层）',
      await pickRow(page, 'classic'), 'pick=classic');
    await page.waitForTimeout(1200);
    const e1 = await editState();
    check('换到内置那一行后代码格换成它的源码（同样是多行），并点破「保存就改『内置』目录里那一份」',
      e1.codeLen > 50 && e1.codeLen !== e0.codeLen && e1.codeLines > 20 &&
      e1.src.indexOf('出厂模板') >= 0 && e1.src.indexOf('内置') >= 0,
      JSON.stringify({ len: e1.codeLen, lines: e1.codeLines, src: e1.src }));

    // 内置那一行点过去后格子必须跟着改：删除钮随 rtp-main-head 一起撤了，这里只量选中与格子同步。
    // 这一格同时钉住行键：data-rtp-list 用的是规范 id（裸名 classic），不是带层的 内置/classic。
    await clickRowHere(page, 'classic');
    await page.waitForTimeout(1200);
    const onBuiltin = await snap();
    check('点内置那一行后选中态与格子都改成内置的 id',
      onBuiltin.on === 'classic' && onBuiltin.themeValue === 'classic',
      JSON.stringify({ on: onBuiltin.on, themeValue: onBuiltin.themeValue }));

    // ── 2. 保存 → 库里就是刚上传那一份 ──
    // 上一格停在「内置」那一层，而刚上传那枚落在库根：pickRow 先退库根再点。
    check('点得到库根那枚刚上传的用户模板行', await pickRow(page, TPL_ID), 'pick=' + TPL_ID);
    await page.waitForTimeout(800);
    await page.evaluate(() => { document.querySelector('.rf-node-modal [data-al-save]').click(); });
    await page.waitForTimeout(1500);
    const savedCfg = await page.evaluate(async a => {
      const d = (await (await fetch(a.u)).json()).data || {};
      const n = (d.nodes || []).find(x => x.id === a.id);
      return n ? (n.workConfig || {}) : { missingNode: true };
    }, { u: BASE + '/api/ai/workers/' + WID + '/agentloop', id: mc.id });
    check('保存后库里的 workConfig.theme 就是那份上传件', savedCfg.theme === TPL_ID, JSON.stringify(savedCfg));

    // ── 3. 重开弹窗：认的还是库里那份（面板不是只在第一次填充才接线） ──
    check('重开约束节点弹窗，格子读回的还是库里那份',
      (await openNodeModal(page, mc.id)) && (await enterTplCat(page)) && (await snap()).themeValue === TPL_ID,
      JSON.stringify(await snap()));

    // 3a. 「点中即用」那条链：重开弹窗后选中的还是那一份，预览 iframe 的 srcdoc 里应当有**这份模板
    //     自己的字面占位引用**——它证明的是「画的是我选中的这一份的原有样式」。
    //     2026-10-26 用户裁定（同日两道）：先「预览示例不需要，砍掉」，再「不进行空数据预览渲染。
    //     预览模板原有样式」——后端原样回模板字节，不执行任何数据。
    //     ⚠ 量 srcdoc 属性而不是渲染后的 textContent：浏览器会把未配对的 {{if}} 指令当裸标签吞掉，
    //     属性里那一份才是后端交回的字节。
    const previewAfterReopen = await page.evaluate(async name => {
      const host = document.querySelector('#alRtpHost');
      const read = () => {
        const frame = host.querySelector('.rtp-iframe');
        return frame ? String(frame.getAttribute('srcdoc') || '') : '';
      };
      // 轮询到「非空」为止：重开这一栏要等列表回来才发预览，读一次会读到过渡态（空文档）。
      for (let t = 0; t < 100; t++) {
        const v = read();
        if (v && v.trim().length > 0) return v;
        await new Promise(r => setTimeout(r, 100));
      }
      return read();
    }, FI.IMPORT_NAME);
    check('重开弹窗后点中这一行，预览画的就是这一份的原有样式（字面占位引用在场，没有任何示例数据）',
      previewAfterReopen.indexOf('{{.') >= 0 &&
      previewAfterReopen.indexOf(FI.IMPORT_NAME) < 0 && previewAfterReopen.indexOf('张三') < 0,
      previewAfterReopen.slice(0, 70));

    // ── 4. 删除：删的正是选中行 → 必须改选并推回格子，别留悬空 id ──
    // 2026-10-24 删除改走右键菜单（用户裁定：树上不再放行内操作钮）。右键「我的」那一行呼出菜单，
    // 再点「删除这份模板」。那扇确认窗由上面页内的观察器统一接受。
    await backToRoot(page); // 这一枚夹具在库根，先把展开着的层收起再点（收起不影响库根那一行）
    const delShown = await page.evaluate(id => {
      const row = document.querySelector('#alRtpHost .rtp-item[data-rtp-list="' + id + '"]');
      if (!row) return 'norow';
      const r = row.getBoundingClientRect();
      row.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 40, clientY: r.top + r.height / 2, button: 2 }));
      const item = document.querySelector('.ui-ctx [data-ctx-act="del"]');
      if (!item) return 'nomenu';
      item.click();
      return 'ok';
    }, TPL_ID);
    check('右键「我的」那一行能呼出删除菜单项（内置那 9 套没有删除项）', delShown === 'ok', String(delShown));
    await page.waitForTimeout(2500);
    const gone = await snap();
    const delConfirms = (await readConfirms()).filter(m => m.indexOf('删除模板') >= 0);
    check('删除后面板不再列它', gone.mine.indexOf(TPL_ID) < 0, JSON.stringify(gone.mine));
    // 整库那一账也要现拉一次：库根这一屏「不列它」与「它还在别的层里」是同一个读数。
    check('整棵树里都不再有这一份（不是只从当前那一屏撤了行）',
      (await libCounts(page)).ids.indexOf(TPL_ID) < 0, JSON.stringify(gone.ids));
    check('盘上那份也随之消失', !!tplOnDisk() && !fs.existsSync(tplOnDisk()), tplOnDisk());
    // 数据规则必须跟着走：留下一枚 <id>.schema.json 孤儿，下次同名模板传进来就会挂上上一份的规则
    // （HasUserSchema 只看文件在不在），而界面上照旧显示着按模板现推的那一版，账面全绿。
    check('那份数据规则 JSON Schema 也跟着消失（不留孤儿，否则下次同名上传会带上上一份的规则）',
      !!tplSchemaOnDisk() && !fs.existsSync(tplSchemaOnDisk()), tplSchemaOnDisk());
    check('删除确认句里点名了「连同它的数据规则文件」（带走的是两条就得说两条）',
      delConfirms.some(m => m.indexOf('数据规则') >= 0),
      JSON.stringify(delConfirms));
    // 删掉选中行后那一路改选的是**整库清单**里的第一枚（alResumeTemplateAskList → st.list[0]），
    // 出厂那 9 枚住在 内置/ 那一层、库根这一屏画不出它的行 ⇒ 「推回格子」的读数取 theme 那一格，
    // 不取树上的 `.rtp-item.on`。这不是放松判据：悬空 id 恰恰只有 theme 那一格会说真话
    // （后端对悬空只回落不判死，界面上看不见）。
    const goneLib = await libCounts(page);
    check('删掉选中行后立刻改选并把新值推回格子（不留悬空 id：新值必须是库里真有的一枚）',
      !!gone.themeValue && gone.themeValue !== TPL_ID && goneLib.ids.indexOf(gone.themeValue) >= 0,
      JSON.stringify({ themeValue: gone.themeValue, ids: goneLib.ids }));
    // 再补一次「改选那一枚在自己那一层真的画成了选中行」：进 内置 量。
    // ⚠ 量完必须退回库根——下一趟上传的落点是**当前那一层**，停在 内置 里会把夹具写进出厂那一层。
    await intoDir(page, BUILTIN_DIR);
    const goneSelRow = await page.evaluate(() => {
      const on = document.querySelector('#alRtpHost .rtp-item.on');
      return on ? on.getAttribute('data-rtp-list') : '';
    });
    await backToRoot(page);
    check('改选那一枚在自己那一层画成了选中行（选中态与 theme 是同一枚，不是两套账）',
      goneSelRow === gone.themeValue, JSON.stringify({ goneSelRow, themeValue: gone.themeValue }));

    // ── 4b. 第二枚夹具：一份**成品 HTML 文档**（没有一处模板引用）⇒ convert 档 ──
    // 这一趟才是用户那句「上传 html 内容整理成模板语法 + 对应 json」的正脸：
    // 落盘的必须是 agent 整理出来的那一份（原文里的内容串不能留在模板上，内容改由数据交），
    // 而工具名也必须换成 save_resume_template（要给模板那一格）——档判错时后端会直接 400。
    await fakeReset();
    // 上一趟成功后那张表单已经收起了：这一趟从库根的右键「新建模板」重新开（顺带证入口不是一次性的）。
    const reopen2 = await openUploadPop(page);
    check('第二趟之前右键「新建模板」还能再开一张表单（成功后收起不是把入口一起用掉了）', reopen2, 'reopen=' + reopen2);
    await page.setInputFiles('#alRtpHost input[data-rtp="files"]', DOC_FILE);
    await page.click('#alRtpHost [data-rtp="upgo"]');
    const flying2 = await waitForNotice(page, '正在整理「', 6000);
    const landed2 = await waitForRow(page, DOC_ID, 40000);
    const done2 = await waitForNotice(page, '已整理成模板', 15000);
    check('成品文档那一趟同样有「正在整理」这一段（两档共用同一颗钮、同一条等待）',
      flying2.hit && flying2.rows.indexOf(DOC_ID) < 0, JSON.stringify(flying2));
    const docBytes = readDisk(docOnDisk());
    const docSchema = readDisk(docSchemaOnDisk());
    check('convert 档落盘的是 agent 整理出来的那一份（含模板引用与它自己的标记串）',
      landed2 && docBytes.indexOf(FI.TEMPLATE_MARKER) >= 0 && docBytes.indexOf('{{.Basic.Name}}') >= 0,
      docBytes.slice(0, 90));
    check('原文里那句内容串没留在模板上（真实内容换成 {{.字段}}）',
      docBytes.indexOf(FI.PLAIN_ONLY) < 0,
      JSON.stringify({ tplHasPlain: docBytes.indexOf(FI.PLAIN_ONLY) >= 0 }));
    check('convert 档同样落了它的数据规则（<id>.schema.json，按刚落盘那一份模板推导）',
      !!docSchemaOnDisk() && fs.existsSync(docSchemaOnDisk()) && docSchema.indexOf('properties') >= 0,
      (docSchemaOnDisk() || '未给 MOWEN_E2E_WS') + ' | ' + docSchema.slice(0, 60));
    check('回执念的是「整理成模板语法」这一档（不是上一趟那句「模板原样保留」）',
      done2.hit && done2.text.indexOf('整理成模板语法') >= 0 && done2.text.indexOf('模板原样保留') < 0,
      done2.text);
    const hops2 = importOnly(await fakeCalls());
    check('成品文档那一趟下发的是 save_resume_template（要交模板 + 数据两样）',
      hops2.length === 2 && hops2.every(c => c.toolName === 'save_resume_template'),
      JSON.stringify(hops2.map(c => c.toolName)));
    const docPanel = await snap();
    check('上传成品文档后同样传完即选中、theme 跟着走',
      docPanel.on === DOC_ID && docPanel.themeValue === DOC_ID,
      JSON.stringify({ on: docPanel.on, themeValue: docPanel.themeValue }));
    check('预览渲的就是刚整理那一份（替身的标记串在页面里）',
      docPanel.srcdocLen > 100 && (await page.evaluate(() => {
        const f = document.querySelector('#alRtpHost .rtp-iframe');
        try { return (f.contentDocument.body.innerText || '').indexOf('AGENT-IMPORTED') >= 0; } catch (e) { return false; }
      })), JSON.stringify({ srcdocLen: docPanel.srcdocLen }));
    // ── 「大纲」页已在 2026-10-26 晚删除（后端 Outline 工件一并剥离），这条针对大纲原文明细的断言不再适用 ──
    // ── 4c. 「把选中的模板移进来」那一趟（2026-10-24 改判：落点由**右键的那一行目录**给）──
    // 撤掉栏顶那行「导入到」读数之后，这一族只剩一条腿：右键目录行 → 那一条。若前端还留着 st.dir
    // 那枚隐式状态（读数没了、状态还在），界面就变成「点了移动，东西落进上一轮设过的某个目录」。
    // 这只有真盘 + 真树量得出：Go 侧 render.MoveTemplate 有自己的单测，但它不知道前端把目标取成什么。
    // 四条各挡一种静默：
    //  · 那条压根没接线（菜单里一条文案，点了什么都没改）；
    //  · 目标取错（取成选中模板自己那一层 ⇒ 后端算出 newID==id，直接返回不动盘，看着像成功）；
    //  · 盘上只搬 html 漏了数据规则（下次同名模板挂的是上一份规则）；
    //  · 移完选中态还指着旧 id（theme 悬空，后端对悬空只回落不判死 ⇒ 实际用的与面板选中的分叉一轮）。
    const moveDir = 'e2e移入' + Date.now();
    const nestedId = moveDir + '/' + DOC_ID;
    const madeMoveDir = await makeTplDir(page, '#alRtpHost .rtp-items', moveDir);
    const moveMenu = await ctxMenu(page, '#alRtpHost .rtp-dir-row[data-path="' + moveDir + '"]');
    const moveinAt = moveMenu.acts.indexOf('movein');
    check('此刻选着刚上传的那份用户模板，目录那一行就多给「把选中的模板移进来」（排在删除之前）',
      madeMoveDir === 'ok' && moveinAt >= 0 &&
      moveMenu.labels[moveinAt] === '把选中的模板移进来' &&
      moveMenu.acts[moveMenu.acts.length - 1] === 'deldir',
      JSON.stringify({ made: madeMoveDir, acts: moveMenu.acts, labels: moveMenu.labels }));
    const clickedMovein = await ctxClick(page, 'movein');
    await page.waitForTimeout(1800); // POST /move + 整树重拉
    // 下钻之后「搬进去了」这件事要分两趟量：此刻人站在库根，看到的应当是**这一行没了**；
    // 进到那枚目录里，才应当看到它（旧形状是整棵树摊在一屏，一句 querySelector 就同时量了两件事）。
    const atRootAfterMove = await page.evaluate((a) => {
      const host = document.querySelector('#alRtpHost');
      return {
        rootStill: !!host.querySelector('.rtp-items > li[data-rtp-list="' + a.root + '"]'),
        dirRow: !!host.querySelector('.rtp-dir-row[data-path="' + a.dir + '"]'),
        nestedAtRoot: !!host.querySelector('.rtp-item[data-rtp-list="' + a.nid + '"]')
      };
    }, { nid: nestedId, root: DOC_ID, dir: moveDir });
    // 树形之后「进那一层」＝把它展开（幂等）；收着的那一层里的行本来就不画在屏上，
    // 所以「看得见这一行」必须先展开它——这与上面那条「根层不再留底」是同一件事的两半。
    await intoDir(page, moveDir);
    const insideAfterMove = await page.evaluate((a) => {
      const host = document.querySelector('#alRtpHost');
      const row = host.querySelector('.rtp-item[data-rtp-list="' + a.nid + '"]');
      return {
        listed: !!row,
        // 行必须挂在**当前这一层**的列表里（旧形状那枚 <ul class="rtp-children"> 已整撤），
        // 且根层那一份不再留底——同一份模板在两处各列一行就是移动没真的发生。
        inLevel: !!row && !!row.closest('.rtp-items'),
        on: !!host.querySelector('.rtp-item.on[data-rtp-list="' + a.nid + '"]')
      };
    }, { nid: nestedId });
    const movedPanel = await snap();
    check('点「把选中的模板移进来」后旧那一行不在了，展开那枚目录就看得见搬进去的这一行',
      clickedMovein && atRootAfterMove.rootStill === false && atRootAfterMove.dirRow === true &&
      insideAfterMove.listed === true && insideAfterMove.inLevel === true,
      JSON.stringify({ clicked: clickedMovein, root: atRootAfterMove, inside: insideAfterMove }));
    check('盘上两份一起跟着走（html 与数据规则同主干，根层那一对不再留底）',
      fs.existsSync(diskPath(nestedId + '.html')) && fs.existsSync(diskPath(nestedId + '.schema.json')) &&
      !fs.existsSync(docOnDisk()) && !fs.existsSync(docSchemaOnDisk()),
      JSON.stringify({
        nestedHtml: fs.existsSync(diskPath(nestedId + '.html')),
        nestedSchema: fs.existsSync(diskPath(nestedId + '.schema.json')),
        rootHtml: fs.existsSync(docOnDisk()), rootSchema: fs.existsSync(docSchemaOnDisk())
      }));
    check('移完选中态与 theme 那一格都改到新 id（旧 id 悬空就是「用的与选中的分叉」）',
      insideAfterMove.on && movedPanel.on === nestedId && movedPanel.themeValue === nestedId,
      JSON.stringify({ on: movedPanel.on, themeValue: movedPanel.themeValue, inside: insideAfterMove }));
    // ── 4d. 右键**模板行**也给菜单，且那几条「目录属性」的动作落在它所在的那一层 ──
    // 2026-10-26 用户裁定两句：「右击文件也需要弹出右击菜单」「如果是目录的属性，那么把文件所在的
    // 上级目录作为操作对象」。此刻 `moveDir/DOC_ID` 这一枚就在（刚搬进来的）那层目录里，
    // 是真树里唯一一处「文件不在库根」的实例，所以这一组只有放在这里才是真的：
    //  · 落在文件自己身上 ⇒ 前缀会变成 `moveDir/DOC_ID/`（界面说「在此」，盘上落进一枚文件里面）；
    //  · 落在库根 ⇒ 前缀是空串（建的这一份与眼睛看着的那一层无关）。
    // 两种漂法在 Go 侧围栏里都看不到（那里只能量「有没有那一行分销代码」），只能真点真读出来。
    const fileMenu = await ctxMenu(page, '#alRtpHost .rtp-item[data-rtp-list="' + nestedId + '"]');
    check('右键一份模板行呼得出菜单：在此新建模板 / 在此新建目录 / 在资源管理器中打开 / 刷新 / 删除这份模板',
      fileMenu.anchor && JSON.stringify(fileMenu.labels) ===
        JSON.stringify(['在此新建模板', '在此新建目录', '在资源管理器中打开', '刷新', '删除这份模板']),
      JSON.stringify(fileMenu));
    // 此刻选着的就是这一枚 ⇒ 目标＝它自己那一层，那条 movein 按「还没在这一层里」该收着不给。
    check('选着的就是这一枚时，「把选中的模板移进来」按判据不给（点了不动盘、看着还像成功）',
      fileMenu.acts.indexOf('movein') < 0, JSON.stringify(fileMenu.acts));
    const prefixAfterFileRow = await page.evaluate(async (dir) => {
      const host = document.querySelector('#alRtpHost');
      const item = document.querySelector('.ui-ctx:not([hidden]) [data-ctx-act="newtpl"]');
      if (!item) return 'nomenu';
      item.click();
      for (let t = 0; t < 40; t++) {
        const box = host.querySelector('input[data-rtp="tplname"]');
        if (box) return box.value;
        await new Promise(r => setTimeout(r, 50));
      }
      return 'nobox';
    }, moveDir);
    // 这张表单替完之后当场收起：后面的 5 / 5b 两组要读的是节点弹窗那一格，留一张铺满的表单会把它们全盖住。
    await page.evaluate(() => {
      const x = document.querySelector('#alRtpHost [data-rtp="upclose"]');
      if (x) x.click();
    });
    await page.waitForTimeout(300);
    check('右键一份模板行点「在此新建模板」：名字格前缀是它**所在的那一层**（不是它自己、也不是库根）',
      prefixAfterFileRow === moveDir + '/', JSON.stringify({ got: prefixAfterFileRow, want: moveDir + '/' }));

    // 收掉这一份，别把测试产物留给下一组（也顺手再验一次两份一起删、嵌套那层删得掉）。
    // 删除同样走右键菜单：右键的是树上那一行嵌套行，data-rtp-list 里带着那道 `/`。
    const delNested = await page.evaluate((nid) => {
      const row = document.querySelector('#alRtpHost .rtp-item[data-rtp-list="' + nid + '"]');
      if (!row) return 'norow';
      const r = row.getBoundingClientRect();
      row.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 40, clientY: r.top + r.height / 2, button: 2 }));
      const item = document.querySelector('.ui-ctx [data-ctx-act="del"]');
      if (!item) return 'nomenu';
      item.click(); // 那扇确认窗由页内观察器统一接受
      return 'ok';
    }, nestedId);
    await page.waitForTimeout(2500);
    check('嵌套那一层里的那份也能删干净（两份一起走，界面与盘上同步）',
      delNested === 'ok' && !fs.existsSync(diskPath(nestedId + '.html')) &&
      !fs.existsSync(diskPath(nestedId + '.json')),
      JSON.stringify({ leg: delNested, html: fs.existsSync(diskPath(nestedId + '.html')), json: fs.existsSync(diskPath(nestedId + '.json')) }));
    // 夹具目录跟着收掉：上一格删的是目录里的模板，空目录照旧留在树上（删模板不清父目录），
    // 不还回去就会污染后面每一格的「树顶行序」读数。
    // 树形之后这一手不再需要「退出去」：库根那几行恒在屏上，moveDir 那一枚随时查得到
    // （`..` 那一行已随下钻退场，原来那一手是先把视图换回库根）。
    await ctxMenu(page, '#alRtpHost .rtp-dir-row[data-path="' + moveDir + '"]');
    const delMoveDir = await ctxClick(page, 'deldir');
    await page.waitForTimeout(1500);
    check('夹具目录自己收干净（右键它点「删除目录」后树上不再有这一行）',
      delMoveDir && !(await page.evaluate((nm) =>
        !!document.querySelector('#alRtpHost .rtp-dir-row[data-path="' + nm + '"]'), moveDir)),
      JSON.stringify({ leg: delMoveDir }));

    // ── 5. 渲染节点也挂这一栏，且写的是它自己那一格 ──
    await page.keyboard.press('Escape');
    await page.waitForTimeout(400);
    // 渲染节点这一栏同样是树：那一枚 swiss 住在 内置/ 里，得先把那一层展开。
    // （原来那一手写的是 `if (row) row.click(); return true;`——找不到也返回 true，这一格等于没牙。）
    check('渲染节点弹窗也进得了「模板」栏，选行写的是 #alCfgTrTheme',
      (await openNodeModal(page, tr.id)) && (await enterTplCat(page)) &&
      await pickRow(page, 'swiss') &&
      (await snap()).themeValue === 'swiss' &&
      (await snap()).themeId === 'alCfgTrTheme',
      tr.id);
    // 2026-10-26 两级页签之后，渲染节点那一侧要盯的是二级：它没有预览格（骨架里就没建），
    // 二级于是只有「模板代码」一枚，且默认停在它上面——停在一条不存在的页签上，
    // 面板看着在、格子里什么都没有（与「预览没画出来」同一个长相）。
    const trSubs = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const subs = Array.prototype.slice.call(host.querySelectorAll('[data-rtp-sub]'))
        .map(b => ({ key: b.getAttribute('data-rtp-sub'), label: b.textContent.trim(), on: b.classList.contains('active') }));
      const pane = Array.prototype.slice.call(host.querySelectorAll('[data-rtp-pane]'))
        .filter(p => p.classList.contains('active')).map(p => p.getAttribute('data-rtp-pane')).join(',');
      return { subs: subs, pane: pane, hasPreviewPane: !!host.querySelector('[data-rtp-pane="preview"]') };
    });
    check('渲染节点没有预览格 ⇒ 二级只剩「模板代码」一枚，且默认停在它上面',
      trSubs.subs.length === 1 && trSubs.subs[0].key === 'code' && trSubs.subs[0].on &&
      !trSubs.hasPreviewPane && trSubs.pane === 'code',
      JSON.stringify(trSubs));

    // 2026-10-23 用户裁定「把导出格式搬回配置栏」：渲染节点的「导出的格式」三枚勾选框现在住在
    // 「配置」栏（data-dc-format + 标题「导出的格式」），模板栏里一个不剩，约束节点的「栏目」也不跟过来
    // （切类型串台就是最坏的一种：勾了没人读的键）。
    const trMoved = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const cfg = document.querySelector('#alNodeCfg');
      const cnt = (root, sel) => root ? root.querySelectorAll(sel).length : -1;
      return { formats: cnt(host, '[data-dc-format]'), sections: cnt(host, '[data-mc-sec]'),
               formatsInCfg: cnt(cfg, '[data-dc-format]'), cfgIds: cfg ? cfg.innerText.indexOf('导出的格式') : -2 };
    });
    check('渲染节点的「导出的格式」三枚勾选框已搬进「配置」栏（模板栏里一个不剩、配置栏里 3 枚且含标题），栏目那组不跟过来',
      trMoved.formats === 0 && trMoved.sections === 0 && trMoved.formatsInCfg === 3 && trMoved.cfgIds >= 0,
      JSON.stringify(trMoved));

    // ── 5b. 「选了到底用不用得上」必须当场看得见（2026-10-23） ──
    // 渲染节点只有 templateMode=builtin 档才读 theme 那一格，出厂是 upstream。
    // 不点破就是「在模板栏选了 swiss、跑出来还是 classic」——而那一句在**编辑这一刻**看不到
    // （后端那条 note 写在节点产出里）。切档位之后这句必须立刻消失，否则它说的就是假话。
    const warnState = () => page.evaluate(() => {
      const w = document.querySelector('#alRtpHost .rtp-warn');
      const sel = document.querySelector('#alCfgTrMode');
      return {
        has: !!w,
        hidden: w ? w.hidden : null,
        // 有没有真的显形：没有全局 [hidden] 兜底时，hidden 属性也会被 display 覆盖掉。
        visibleH: w ? Math.round(w.getBoundingClientRect().height) : 0,
        text: w ? (w.textContent || '').slice(0, 120) : '',
        mode: sel ? sel.value : ''
      };
    });
    const wUpstream = await warnState();
    check('渲染节点默认 upstream 档：模板栏当场写着「本轮不会被读」',
      wUpstream.has && wUpstream.hidden === false && wUpstream.visibleH > 0 &&
      wUpstream.mode === 'upstream' && wUpstream.text.indexOf('本轮不会被读') >= 0,
      JSON.stringify(wUpstream));
    await page.evaluate(() => {
      const sel = document.querySelector('#alCfgTrMode');
      if (!sel) return;
      sel.value = 'builtin';
      sel.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await page.waitForTimeout(600);
    const wBuiltin = await warnState();
    check('把模板来源切成 builtin 后那句提示立刻收起（不再说假话）',
      wBuiltin.mode === 'builtin' && wBuiltin.visibleH === 0 && wBuiltin.text === '',
      JSON.stringify(wBuiltin));
    // 约束节点无条件读 theme，不该被这句提示误伤（挂上去就是一句假的免责声明）。
    await page.keyboard.press('Escape');
    await page.waitForTimeout(400);
    const mcWarn = await (async () => {
      await openNodeModal(page, mc.id);
      await enterTplCat(page);
      return page.evaluate(() => {
        const w = document.querySelector('#alRtpHost .rtp-warn');
        return { has: !!w, h: w ? Math.round(w.getBoundingClientRect().height) : 0 };
      });
    })();
    check('约束节点上不挂这句提示（它无条件读 theme，挂了就是假免责）',
      mcWarn.has && mcWarn.h === 0, JSON.stringify(mcWarn));

    // ── 6. 反向：不挂这一栏的节点 + 工具栏上那颗已删的按钮 ──
    if (other) {
      // 上面那颗弹窗还开着，这里先关掉再按另一类节点开一次。
      await page.keyboard.press('Escape');
      await page.waitForTimeout(400);
      const opened = await openNodeModal(page, other.id);
      const catShown = await enterTplCat(page);
      const stillHidden = await page.evaluate(() => {
        const cat = document.querySelector('.rf-node-modal .wm-cat-item[data-cat="resume-tpl"]');
        return !cat || cat.classList.contains('hidden');
      });
      check('不调模型、也不读 theme 的那类节点不挂这一栏（挂上去就是一栏没人读的编辑器）',
        opened && !catShown && stillHidden,
        JSON.stringify({ type: other.type, opened: opened, catShown: catShown, stillHidden: stillHidden }));
    }
    const toolsText = await page.evaluate(() => {
      const t = document.querySelector('.rf-canvas-modal .rf-cv-tools');
      return t ? t.innerText.replace(/\s+/g, '') : 'no-tools';
    });
    check('画布工具栏上没有「简历模板」那颗按钮（入口只有节点弹窗这一处）',
      toolsText.indexOf('简历模板') < 0, toolsText.slice(0, 60));

    // ── 7. 约束节点：模板栏里的栏目勾选框 + 数据格动态加项（2026-10-22 用户裁定）──
    await page.keyboard.press('Escape');
    await page.waitForTimeout(400);
    check('重开约束节点弹窗并进「模板」栏', await openNodeModal(page, mc.id) && await enterTplCat(page), mc.id);
    const mv = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const cfg = document.querySelector('#alNodeCfg');
      const cnt = (root, sel) => root ? root.querySelectorAll(sel).length : -1;
      const moved = document.querySelector('#alRtpHost [data-rtp="moved"]');
      return {
        sections: cnt(host, '[data-mc-sec]'), formats: cnt(host, '[data-dc-format]'),
        sectionsInCfg: cnt(cfg, '[data-mc-sec]'), movedHidden: moved ? !!moved.hidden : null,
        secKeys: Array.prototype.slice.call((host || document).querySelectorAll('[data-mc-sec]'))
          .map(e => e.getAttribute('data-mc-sec')),
        // 判「配置栏里还有没有那一格」要认**标签整句**（栏目(requireSections)），不能只认
        // 「必须写出内容的栏目」五个字——「配置」栏那条说明里也写着这句话（「那组勾选框已搬到模板栏」），
        // 按短句判会把一句正确的提示读成「没搬走」。
        cfgHasSections: cfg ? cfg.innerText.indexOf('栏目(requireSections)') >= 0 : null
      };
    });
    // 勾选框的取值域**不许再有第二份手抄清单**（2026-10-25 用户裁定「基本信息/教育经历…默认从文档结构中抽取，
    // 不要写死」）：判据直接问后端那张口 GET /template-library/schema——它与执行那一刻的约束节点
    // 同源（render.DocSchemaOf 从模板文本现推），面板只是把同一串画出来。
    // 于是这一条量的不是「几枚」这个数，而是**面板列的与节点能收的是不是同一串**（逐枚点名、次序也钉）。
    // 问哪一份：取库里的 theme（执行那一刻节点读的就是它；出厂没写过就是 classic）。
    // 它可能已被前面某一幕删掉（这一族的库是真磁盘）：那种情况下面板按本族铁律回落缺省主题，
    // 节点在执行那一刻也是同一只手回落，所以期望值跟着换成 classic 那份——两条都出自 schema 口，
    // 本文件仍然没有第二份清单。
    const schemaRootsOf = async (id) => {
      const d = await (await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) +
        '/agentloop/template-library/schema?template=' + encodeURIComponent(id))).json();
      return (d && d.data && d.data.roots) || null;
    };
    const cfgNow = await (await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop')).json();
    const mcNode = (((cfgNow || {}).data || {}).nodes || []).find(x => x && x.id === mc.id) || {};
    const themeId = (mcNode.workConfig || {}).theme || 'classic';
    let want = await schemaRootsOf(themeId);
    let wantFrom = themeId;
    if (!want) { want = await schemaRootsOf('classic'); wantFrom = themeId + '→classic（库里已没这份，按本族缺省回落）'; }
    check('约束节点的模板栏里那组勾选框＝选中那份模板自己声明的栏目（逐枚同名同序，配置栏里一个不剩）',
      !!want && want.length > 0 &&
      mv.secKeys.join(',') === want.join(',') &&
      mv.sectionsInCfg === 0 && mv.movedHidden === false && mv.cfgHasSections === false,
      JSON.stringify({ wantFrom: wantFrom, panel: mv.secKeys, schema: want,
        sectionsInCfg: mv.sectionsInCfg, movedHidden: mv.movedHidden, cfgHasSections: mv.cfgHasSections }));
    check('约束节点不挂「导出的格式」（那是渲染节点的事）', mv.formats === 0, mv.formats);

    // 2026-10-22 第二刀「把这组勾选框搬进数据 JSON 页」、2026-10-26「数据 JSON 页撤掉，随它搬进
    // 数据规则页」：判据不能只数 DOM——它本来就在模板栏里、在预览页也常驻，光数出几枚什么也证明不了
    // （枚数已由上面那条对着 schema 口逐枚点名）。这里量的是**几何**：预览页里那一块尺寸为 0
    // （pane display:none 时子元素的 computed display 仍报它自己的值，只有 rect 会是零），
    // 切到「数据规则」页后才显形，且排在 schema 正文下面而不是与它并列。
    const mvGeo = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const moved = host.querySelector('[data-rtp="moved"]');
      const box = host.querySelector('.rtp-rule');
      const rect = el => { const r = el.getBoundingClientRect(); return { top: Math.round(r.top), h: Math.round(r.height), w: Math.round(r.width) }; };
      const boxR = box ? rect(box) : null;
      const before = moved ? rect(moved) : null;
      const wasTab = host.querySelector('.rtp-pane.active');
      host.querySelector('[data-rtp-tab="rule"]').click();
      const after = moved ? rect(moved) : null;
      // 切到数据规则页、那一格显形后再量正文框：此时 .rtp-rule 不是 0 尺寸，才能证明勾选框「排在它下面」
      // 而不是与它并列（preview 态时两个都是 0，比不出高低）。
      const boxInData = box ? rect(box) : null;
      const nowTab = host.querySelector('.rtp-pane.active');
      return {
        before: before, after: after, boxBefore: boxR, box: boxInData,
        wasPane: wasTab ? wasTab.getAttribute('data-rtp-pane') : '',
        pane: nowTab ? nowTab.getAttribute('data-rtp-pane') : ''
      };
    });
    check('「必须写出内容的栏目」只在「数据规则」页显形（预览页里那一块尺寸为 0）',
      mvGeo.wasPane === 'preview' && mvGeo.pane === 'rule' && mvGeo.before && mvGeo.before.h === 0 &&
      mvGeo.after && mvGeo.after.h > 0 && mvGeo.after.w > 200,
      JSON.stringify(mvGeo));
    check('它排在 schema 正文下面（不与那一块并列，也没被挤成零宽）',
      !!mvGeo.box && mvGeo.box.h > 0 && mvGeo.after && mvGeo.after.top >= mvGeo.box.top + mvGeo.box.h - 1,
      JSON.stringify({ after: mvGeo.after, boxInData: mvGeo.box }));

    // 数据格顶上那排「栏目下拉 + + 添加一项」2026-10-24 用户截图裁定整删：要加一条经历，
    // 直接照着现有那条复制一份改字段就行，那一排只是把同一件事包了一层皮
    // （那一格数据本身也随 2026-10-26 的裁定撤了，这一排更没有长回来的理由）。
    // 同批那条**排版**判据改量「数据规则」那一格：schema 要逐层换行缩进才读得动。
    // 它现在由后端 json.MarshalIndent 现排（面板逐字显示，不自己排一遍），
    // 所以这一条量的其实是「后端那份缩进字节原样到了页面上」。
    const fmt = await page.evaluate(() => {
      const host = document.querySelector('#alRtpHost');
      const box = host.querySelector('.rtp-rule');
      const lines = (box ? box.value : '').split('\n');
      let parses = false;
      try { JSON.parse(box.value); parses = true; } catch (e) { /* 不合法就判红，别让它静默原样显示 */ }
      return {
        addGone: !host.querySelector('[data-rtp="additem"]') && !host.querySelector('[data-rtp="addsec"]') &&
          !host.querySelector('.rtp-add'),
        parses: parses,
        // 嵌套那一层的成员：行首 4 个以上空格 + 一个键（properties 里那几栏）
        deep: lines.filter(s => /^ {4,}"[^"]+":/.test(s)).length,
        braces: lines[0] === '{' && lines[lines.length - 1] === '}',
        // 方言与顶层类型必须写在文档里：这一份是要能被拿去外部校验器直接用的
        draft: lines.some(s => s.indexOf('"$schema"') >= 0 && s.indexOf('json-schema.org') >= 0) &&
          lines.some(s => s.indexOf('"type": "object"') >= 0)
      };
    });
    check('「+ 添加一项」那一排整删（钮、栏目下拉、容器都不在页面上）', fmt.addGone, JSON.stringify(fmt));
    check('数据规则那一格里的 JSON Schema 是逐层缩进排版（嵌套各占一行、仍能解析）',
      fmt.parses && fmt.braces && fmt.deep > 0, JSON.stringify(fmt));
    check('那份 schema 自带方言与顶层类型（能被外部校验器直接拿去用，不是内部口头约定）',
      fmt.draft, JSON.stringify(fmt));

    // 勾一个栏目 → 保存 → 库里就是它（这组勾选框搬了家，读回链必须还是同一条）
    await page.evaluate(() => {
      const b = document.querySelector('#alRtpHost [data-mc-sec="projects"]');
      b.checked = true;
    });
    await page.evaluate(() => { document.querySelector('.rf-node-modal [data-al-save]').click(); });
    await page.waitForTimeout(1500);
    const cfgSec = await page.evaluate(async a => {
      const d = (await (await fetch(a.u)).json()).data || {};
      const n = (d.nodes || []).find(x => x.id === a.id);
      return n ? (n.workConfig || {}) : { missingNode: true };
    }, { u: BASE + '/api/ai/workers/' + WID + '/agentloop', id: mc.id });
    check('模板栏里勾的栏目真的落库（workConfig.requireSections）',
      cfgSec.requireSections === 'projects', JSON.stringify(cfgSec));

    if (h.pageErrors && h.pageErrors.length) check('整轮没有页面脚本报错', false, h.pageErrors.slice(0, 3).join(' | '));
    else check('整轮没有页面脚本报错', true, '');

    await H.finish(results, browser);
    process.exit(results.some(r => !r.pass) ? 1 : 0);
  } catch (e) {
    console.error('FATAL:', (e && e.stack) || e);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  } finally {
    try {
      [TPL_FILE, DOC_FILE].forEach(p => { if (p && fs.existsSync(p)) fs.rmSync(p, { force: true }); });
    } catch (e) { /* 临时件删不掉不影响结论 */ }
  }
})();
