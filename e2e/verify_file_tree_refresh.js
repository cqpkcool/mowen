// 验证 dock「文件」那一列会**自己追平工具写盘**（用户 2026-10-26 报的缺陷：agent 用工具建了文件，
// 面板里什么都没有，只有右键「刷新」/收起再点开/切员工才看得见）。
//
// 为什么这一族要有自动化：修的是「没人通知就永远不刷新」这种**缺失**，而缺失不会报错——
// 把这一刀改回去（删掉 toolEnd 里那一句），页面照样跑、工具照样落盘、树照样一片旧，
// 只有真跑一轮工具再看树才看得见。所以每条判据都走真进程 + 真工具 + 真盘：
// 假模型发 write_file / run_terminal_cmd，出厂画布真的执行，浏览器里等那一行长出来。
//
// 判据分四段，缺一整段都算没测（正向只证明「会刷」，后面三段才证明「刷的是这一刀、不是那一刀」）：
//   F1~F5  面板开着跑慢轮：两次工具收尾之后两枚探针文件都自己冒出来；第一枚必须出现在**本轮收尾
//          之前**（否则「在工具结束时刷」与「在轮次结束时刷」这两种实现分不开）；用户展开过的那层没被收掉
//   F6     慢轮整轮里 /files 的 GET 次数有上界（不是每帧、每 token 刷一趟）
//   F7/F8  面板收着跑一轮：零条 /files；重新展开后那枚文件立刻在（后一条给前一条当前提自证）
//   F10    快轮（两次工具收尾挤进同一个合并窗）里只刷一趟：去掉 800ms 合并就是两趟，才数得出来
//   F11    刷新失败那一趟把原来的树原样放回去（不空列表、不静默坏掉）
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_file_tree_refresh.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]）
// 夹具： run_file_tree_refresh.sh 在工作目录里备 notes/inner.txt 与 note.txt 两枚旧东西
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8463').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

// 探针与假模型剧本同源（fake_llm_file_refresh.js 顶部那几个常量），旧夹具与 run 脚本同源。
const BY_TOOL = 'written-by-tool.txt';
const BY_SHELL = 'written-by-shell.txt';
const BY_COLLAPSED = 'written-while-collapsed.txt';
const BY_FAST_A = 'written-fast-a.txt';
const BY_FAST_B = 'written-fast-b.txt';
const BY_BLANK = 'written-while-files-broken.txt';
const OLD_DIR = 'notes';
const OLD_INNER = 'inner.txt';
const OLD_ROOT_FILE = 'note.txt';
// 四轮收尾都含这句：数它在聊天区出现几次，就知道第几轮真的跑完了（不看 DOM 里的卡片自报）。
const ROUND_END_TEXT = '这一轮到此为止';

/** 页内读当前树列出的行名：按 .fname span 的 textContent，不读类名（类名在不算证明）。 */
const readRows = () =>
  Array.from(document.querySelectorAll('#fileList .file-item')).map(
    (li) => ((li.querySelector('.fname span') || {}).textContent || '').trim()
  );

/** 某一行目录此刻的开合态：.ftw-open 是 fileRow 唯一那处开合标记（01c 的 mowenTreeTwisty）。 */
const readDirOpen = (name) => {
  const li = Array.from(document.querySelectorAll('#fileList .file-item')).find(
    (x) => ((x.querySelector('.fname span') || {}).textContent || '').trim() === name
  );
  if (!li) return 'missing';
  const tw = li.querySelector('.ftw');
  if (!tw) return 'no-twisty';
  return tw.classList.contains('ftw-open') ? 'open' : 'closed';
};

/** 「文件」那一节是否摊在屏上（读产品自己那枚 collapsed 类，与前端 filePanelVisible 同一把尺）。 */
const readSectionOpen = () => {
  const sec = document.querySelector('.dock-acc-section[data-acc="directory"]');
  return !!sec && !sec.classList.contains('collapsed');
};

async function clickRow(page, name, type) {
  await page.evaluate(({ n, t }) => {
    const li = Array.from(document.querySelectorAll('#fileList .file-item')).find(
      (x) => ((x.querySelector('.fname span') || {}).textContent || '').trim() === n
    );
    if (!li) throw new Error('fileList 里找不到那一行: ' + n);
    li.dispatchEvent(new MouseEvent(t, { bubbles: true }));
  }, { n: name, t: type });
}

/** 点「文件」那一节的栏头（展开与收起都走这一条，与用户的手同一条路）。 */
async function clickDirectoryHeader(page) {
  await page.evaluate(() => {
    const hd = document.querySelector('.dock-acc-header[data-toggle="directory"]');
    if (!hd) throw new Error('找不到「文件」栏头');
    hd.click();
  });
}

/** 等到树里出现某一行；超时不抛，交给紧随的 check 报具名红，别把整套停在半路。 */
async function waitRow(page, name, ms) {
  try {
    await page.waitForFunction(
      (n) =>
        Array.from(document.querySelectorAll('#fileList .file-item')).some(
          (li) => ((li.querySelector('.fname span') || {}).textContent || '').trim() === n
        ),
      name,
      { timeout: ms }
    );
    return true;
  } catch (e) {
    return false;
  }
}

/** 等到第 n 轮收尾话术落进聊天区（第二轮的上下文里带着第一轮那句，所以只能数次数）。 */
async function waitRoundEnd(page, n, ms) {
  try {
    await page.waitForFunction(
      ({ k, t }) => {
        const body = document.querySelector('#chatBody') || document.body;
        return ((body.innerText || '').split(t).length - 1) >= k;
      },
      { k: n, t: ROUND_END_TEXT },
      { timeout: ms }
    );
    return true;
  } catch (e) {
    return false;
  }
}

/** 此刻聊天区里有几句收尾话术（拿它当场判「这句话出现时，本轮是否已经收尾」）。 */
async function roundEndCount(page) {
  return page.evaluate(({ t }) => {
    const body = document.querySelector('#chatBody') || document.body;
    return (body.innerText || '').split(t).length - 1;
  }, { t: ROUND_END_TEXT });
}

/** 发一条消息（不走 harness.runRound：它固定 sleep 6s，这里的等待全在下面的判据上）。 */
async function send(page, text) {
  await page.fill('#chatInput', text);
  await page.click('#btnSend');
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 前置：面板展开、树可用、根那一层已经列出东西（炸在这里比后面假失败清楚，R6）
    if (!(await page.evaluate(readSectionOpen))) await clickDirectoryHeader(page);
    await H.filePanelReady(page);
    const gotRoot = await waitRow(page, OLD_ROOT_FILE, 10000);
    if (!gotRoot) throw new Error('前置不成立：展开「文件」之后根那一层连旧夹具都没列出来');

    // 整棵树的 GET 都数进来：判「刷了几趟」要的是这一列的总开销，不是某一层的开销。
    const gets = [];
    page.on('request', (r) => {
      if (r.method() === 'GET' && /\/files\?/.test(r.url())) gets.push(r.url());
    });

    const rows0 = await page.evaluate(readRows);
    H.check(results, 'F1a 起手树里有旧夹具那两行',
      rows0.indexOf(OLD_ROOT_FILE) >= 0 && rows0.indexOf(OLD_DIR) >= 0, JSON.stringify(rows0));
    H.check(results, 'F1b 起手六枚探针都还没有（前提：它们只由这些轮的工具写出）',
      rows0.indexOf(BY_TOOL) < 0 && rows0.indexOf(BY_SHELL) < 0 && rows0.indexOf(BY_COLLAPSED) < 0 &&
        rows0.indexOf(BY_FAST_A) < 0 && rows0.indexOf(BY_FAST_B) < 0 && rows0.indexOf(BY_BLANK) < 0,
      JSON.stringify(rows0));

    // 展开一层旧目录并等它懒拉到东西：后面拿它量「自动刷新不许把用户展开的那层收回去」。
    await clickRow(page, OLD_DIR, 'click');
    await page.waitForTimeout(800);
    const rowsAfterOpen = await page.evaluate(readRows);
    H.check(results, 'F2 用户展开过 ' + OLD_DIR + '/ 那一层，里面的 ' + OLD_INNER + ' 看得见',
      (await page.evaluate(readDirOpen, OLD_DIR)) === 'open' && rowsAfterOpen.indexOf(OLD_INNER) >= 0,
      JSON.stringify({ open: await page.evaluate(readDirOpen, OLD_DIR), rows: rowsAfterOpen }));

    // ── 第一轮：write_file + shell 重定向各写一枚文件，全程不再碰面板一下
    const mark1 = gets.length;
    await send(page, 'FT_R1 请依次用 write_file 和终端命令各写一枚探针文件');
    const gotTool = await waitRow(page, BY_TOOL, 15000);
    // 它出现的那一刻本轮还没收尾，才说明这一趟是**工具收尾**叫起来的，而不是整轮跑完顺手补的。
    const endsAtTool = gotTool ? await roundEndCount(page) : -1;
    const gotShell = await waitRow(page, BY_SHELL, 15000);
    H.check(results, 'F3 工具写完文件后树里自己长出 ' + BY_TOOL + '（一次手动动作都没做）', gotTool,
      '等 15s 没出现＝这条链又退回「只能右键刷新」');
    H.check(results, 'F3b ' + BY_TOOL + ' 是本轮收尾**之前**就长出来的（钉的是 toolEnd，不是轮末补刷）',
      gotTool && endsAtTool === 0, '出现时聊天区里已有 ' + endsAtTool + ' 句收尾话术');
    H.check(results, 'F4 shell 重定向写的 ' + BY_SHELL + ' 也自己长出来（刷新不按工具名过滤）', gotShell,
      '只有 write_file 那枚出现＝前端偷偷复制了一份按名字判的名单，run_terminal_cmd 那类漏网');
    const rows1 = await page.evaluate(readRows);
    H.check(results, 'F5 自动刷新没把用户展开的 ' + OLD_DIR + '/ 收回去，里面的 ' + OLD_INNER + ' 还在',
      (await page.evaluate(readDirOpen, OLD_DIR)) === 'open' && rows1.indexOf(OLD_INNER) >= 0,
      JSON.stringify({ open: await page.evaluate(readDirOpen, OLD_DIR), rows: rows1 }));

    // 等这一轮真的收尾，再留 2.5s 让最后一个合并窗落地——上界要数的是「整轮」的开销。
    const ended1 = await waitRoundEnd(page, 1, 30000);
    await page.waitForTimeout(2500);
    const n1 = gets.length - mark1;
    // 上界 6 = 两次工具收尾 × 每趟两个请求（根 + 展开过的 notes/）= 4，再留两趟余量。
    // 下界 1 是这一族的正身：一次都不拉＝根本没修。
    H.check(results, 'F6 整轮里 /files 只刷了几趟（≥1 且 ≤6，不是每帧每 token 一趟）',
      ended1 && n1 >= 1 && n1 <= 6, 'GET 次数 = ' + n1 + '，第一轮收尾 = ' + ended1);

    // ── 第二轮：面板收起着跑，全程一条 /files 都不该发
    await clickDirectoryHeader(page);
    H.check(results, 'F7a 「文件」那一节已经收起', (await page.evaluate(readSectionOpen)) === false);
    const mark2 = gets.length;
    await send(page, 'FT_R2 请用 write_file 再写一枚探针文件');
    const ended2 = await waitRoundEnd(page, 2, 30000);
    await page.waitForTimeout(2500);
    const n2 = gets.length - mark2;
    H.check(results, 'F7b 收起着跑完一整轮，一条 /files 都没发（看不见的东西不花钱）',
      ended2 && n2 === 0,
      'GET 次数 = ' + n2 + '，第二轮收尾 = ' + ended2 + '，URL：' + JSON.stringify(gets.slice(mark2)));

    // F8 是 F7b 的前提自证：文件确实落了盘，「没请求」才不是「这轮根本没写东西」。
    await clickDirectoryHeader(page);
    await page.waitForTimeout(1500);
    const rows2 = await page.evaluate(readRows);
    H.check(results, 'F8 重新展开后 ' + BY_COLLAPSED + ' 立刻在（第二轮真写了盘 ⇒ F7b 不是空转）',
      rows2.indexOf(BY_COLLAPSED) >= 0, JSON.stringify(rows2));

    // ── 第三轮（快轮）：剧本这一步不睡，两次工具收尾挤进前端那 800ms 合并窗。
    // 慢轮那格（F6 ≤6）量不出合并：4 次 GET 本来就在界内，把合并整条删掉它照样绿。
    // 界取 3 而不是 2：合并不成（两趟 = 4 次）必须红，多一趟的余量留给「根 + notes/」这一层的抖动。
    // 前提由 F8b 现钉：一趟刷新的 GET 数 = 根 + 展开过的层数，一层都没展开时合并与否都是 1 次，上界失去区分力。
    if (!(await waitRow(page, OLD_DIR, 8000))) throw new Error('前置不成立：重展开后树里没有 ' + OLD_DIR + '/ 那一行');
    // 收起着再展开那一趟重列了整棵树（loadFiles 重建结点），notes/ 大概率已经合上 —— 按当前态决定点不点，
    // 否则「已经开着」时这一刀会把它点合，F8b 变成自己造的红。
    if ((await page.evaluate(readDirOpen, OLD_DIR)) !== 'open') await clickRow(page, OLD_DIR, 'click');
    const reopened = await waitRow(page, OLD_INNER, 8000);
    const openNow = await page.evaluate(readDirOpen, OLD_DIR);
    H.check(results, 'F8b notes/ 这一层是摊开的（F10 的界按「一趟刷几层」算，少一层就没牙）',
      reopened && openNow === 'open',
      JSON.stringify({ open: openNow, rows: await page.evaluate(readRows) }));

    const mark3 = gets.length;
    await send(page, 'FT_R3 请用 write_file 连着写两枚探针文件');
    const gotFastA = await waitRow(page, BY_FAST_A, 15000);
    const gotFastB = await waitRow(page, BY_FAST_B, 15000);
    const ended3 = await waitRoundEnd(page, 3, 30000);
    await page.waitForTimeout(2500);
    const n3 = gets.length - mark3;
    H.check(results, 'F10 快轮里两次工具收尾并成一趟（合并窗真的在合并：≤3 次 GET）',
      gotFastA && gotFastB && ended3 && n3 >= 1 && n3 <= 3,
      'GET 次数 = ' + n3 + '（合并=2，各刷一趟=4），两枚都长出 = ' + (gotFastA && gotFastB) +
        '，第三轮收尾 = ' + ended3);

    // ── 第四轮：把这一轮的 /files 整条掐掉，量「刷新失败时不许把树清空」。
    // loadFiles 的失败分支会先清树、重画空列表再抛；自动那条得把原来那一版放回去
    // （它没有配 toast，看不见原因又看不见内容就是纯坏了）。
    const probeBase = { errs: h.errors.length, perrs: h.pageErrors.length };
    await page.route(/\/files\?/, (route) => route.abort());
    const mark4 = gets.length;
    await send(page, 'FT_R4 请用 write_file 再写一枚探针文件');
    const ended4 = await waitRoundEnd(page, 4, 30000);
    await page.waitForTimeout(2500);
    await page.unroute(/\/files\?/);
    const n4 = gets.length - mark4;
    const rows4 = await page.evaluate(readRows);
    // 这一格的前提：真的 attempted 过一次刷新（一条 GET 都没发就谈不上失败）。
    H.check(results, 'F11 刷新失败的那一趟把原来的树原样放回去（不是空列表）',
      ended4 && n4 >= 1 && rows4.indexOf(OLD_ROOT_FILE) >= 0 && rows4.indexOf(OLD_INNER) >= 0 &&
        rows4.indexOf(BY_TOOL) >= 0,
      'GET 尝试 = ' + n4 + '，第四轮收尾 = ' + ended4 + '，失败后树里还剩：' + JSON.stringify(rows4));

    // F12 单独看探针这一段新增的行：故意掐掉的请求会让 Chrome 自己记一条 ERR_FAILED，
    // 那是探针造的噪音；但 Uncaught / TypeError 之类必须照旧判红（否则 F11 那条恢复链自己坏了就没人说）。
    const probeLines = h.errors.slice(probeBase.errs).concat(h.pageErrors.slice(probeBase.perrs));
    const probeBad = probeLines.filter((e) => !/Failed to load resource|net::ERR_FAILED/.test(String(e)));
    H.check(results, 'F12 掐请求这段里除探针自己造的 ERR_FAILED 之外，没有新的报错',
      probeBad.length === 0, JSON.stringify(probeBad.slice(0, 3)));

    // F9 只管探针之前那三轮（一路都是真请求、真回包）：那三轮里一条 console.error 都不该有。
    const errs = h.errors.slice(0, probeBase.errs).concat(h.pageErrors.slice(0, probeBase.perrs));
    H.check(results, 'F9 前三轮（开着刷、收着不刷、重展开、快轮）零 console.error / 零未捕获异常',
      errs.length === 0, JSON.stringify(errs.slice(0, 3)));
  } catch (e) {
    results.push({ name: 'SCRIPT ERROR', pass: false, detail: String((e && e.stack) || e) });
    console.error('[e2e] 脚本异常：', e);
  } finally {
    process.exitCode = await H.finish(results, browser);
  }
})();
