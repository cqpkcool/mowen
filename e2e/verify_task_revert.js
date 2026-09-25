// 任务级回退（任务行 ↩ → #taskRevertModal → 真的把文件换回开工前）的浏览器级验证。
//
// 为什么必须真进程 + 真浏览器 + 真 git + 真磁盘：这一族的每一条承诺都跨层，任何单层都测不出来 ——
//   ① 数据侧：按钮画不画 = 后端 canRevert，而它读的是 messages.snap_from + files_json（库里）；
//      单测能证判据对，证不了「前端真的按这个字段画出了那一枚」。
//   ② 处置侧：写回 / 删除由影子库里那张 tree 裁决，前端只是把回包的 action 画出来；
//      中间任何一处键名分家都是**静默**的（清单画空 = 「这个任务什么都没改」）。
//   ③ 结果侧：唯一算数的判据是**磁盘字节**。弹窗关掉、toast 报「已回退 N 个」而盘上没动，
//      是这一族最坏的缺陷，而它在前端与单测里都长得像成功。
// 所以本脚本两头都验：页内读 DOM（画了什么、点得动），页外用 fs 读磁盘（真的换回去了没）。
//
// 断言清单（R 前缀 = revert）：
//   R1 两轮真的按剧本跑完（假模型逐步计数），任务列表两行各自留下 ↩
//   R2 磁盘前提：任务 A 改过 pre、新建了 added；任务 B 又改了 pre（三条事实互不相同）
//   R3 刷新后（读数是库里重建的，不是内存）两行仍各有一枚 ↩ —— canRevert 确实落了库
//   R4 点开 A 行的 ↩：弹窗可见，pre 那一行是「↩ 写回」、added 那一行是「D 删掉」
//   R5 pre 带着「之后又被改过」的橙色标签与整段警告（B 动过它；藏起来就是替用户做决定）
//   R6 确认回退 A：弹窗关闭；**逐字节**回到任务 A 开工前那份；added 真的不在了；
//      keep.txt（用户自己的文件，不在任何清单里）分毫未动 —— 范围这一条只有磁盘能证
//   R7 回退后轮末收据芯片仍在（files_json 是历史事实，本功能不改写它 —— 文档口径 ④）
//   R8 回退 B：pre 回到**任务 B 开工前**那份（= A 改过的内容，不是最初的），
//      且 added 依旧不存在（它不在 B 的清单里）—— 「基准=该任务开工前」与「范围=该任务清单」同框
//   R9 全程零 console.error / 零 pageerror
//
// 用法：NODE_PATH=<managed node_modules> node e2e/verify_task_revert.js <WID>
// 环境：MOWEN_E2E_BASE 服务基址 · MOWEN_E2E_WS 该 worker 的工作目录（Windows 绝对路径）
//       MOWEN_FAKE_URL 假模型基址（读它的剧本计数）
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const path = require('path');
const fs = require('fs');
const http = require('http');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_FAKE_URL;
const WS = process.env.MOWEN_E2E_WS;
const WID = process.argv[2];

const PRE = path.join(WS, 'e2e-revert-pre.txt');
const ADDED = path.join(WS, 'e2e-revert-added.txt');
const KEEP = path.join(WS, 'e2e-revert-keep.txt');

const results = [];

function getJson(url) {
  return new Promise((resolve, reject) => {
    http.get(url, { agent: false }, res => {
      let s = '';
      res.setEncoding('utf8');
      res.on('data', d => (s += d));
      res.on('end', () => {
        try { resolve({ status: res.statusCode, json: JSON.parse(s) }); }
        catch (e) { reject(new Error(url + ' 非 JSON(' + res.statusCode + '): ' + s.slice(0, 200))); }
      });
    }).on('error', reject);
  });
}

async function answers() {
  try {
    const r = await getJson(FAKE + '/__log');
    return Number((r.json && r.json.answers) || 0);
  } catch (e) { return -1; }
}

async function waitFor(pred, timeoutMs, intervalMs) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await pred();
    if (last && last.ok) return last;
    await new Promise(r => setTimeout(r, intervalMs || 300));
  }
  return last || { ok: false };
}

// bytes 读磁盘原文。**用 Buffer 不用字符串**：回退的判据是「逐字节相同」，
// 读成字符串会先把 CRLF 归一化掉，那正是本功能要保护的东西。
function bytes(p) {
  try { return fs.readFileSync(p); } catch (e) { return null; }
}
function eq(a, b) {
  if (!a || !b) return false;
  return Buffer.compare(a, b) === 0;
}

// 跑一轮并等它走完：等假模型累计给出第 n 个文本回答，再留 3.5s 让 DONE 帧、
// 收尾影子快照（写 files_json / snap_from）与前端历史重建全部落地。
// 少了这段等待，「这一轮留下了可回退的凭据」会被读成一个还没写完的中间态 —— 假失败。
async function runRoundAndWait(page, msg, n) {
  await page.fill('#chatInput', msg);
  await page.click('#btnSend');
  const w = await waitFor(async () => ({ ok: (await answers()) >= n }), 90000, 500);
  await page.waitForTimeout(3500);
  return w.ok;
}

// 任务行读数：每行的 taskId、有没有 ↩、以及 ↩ 的 title。
function taskRows(page) {
  return page.evaluate(() =>
    Array.prototype.slice.call(document.querySelectorAll('#sessionTaskList .task-row')).map(r => ({
      id: r.getAttribute('data-task-id') || '',
      revert: !!r.querySelector('.revert-btn'),
      title: r.querySelector('.revert-btn') ? String(r.querySelector('.revert-btn').title) : '',
      // 状态药丸的文案：判定「这一行是哪一轮」用得到货的口径，不靠行序猜
      preview: (r.querySelector('.mpreview') || {}).textContent || ''
    })));
}

// 回退弹窗的当前读数：可见性 + 汇总句 + 每一行的（字母, 路径, 标签）。
function modalState(page) {
  return page.evaluate(() => {
    const m = document.getElementById('taskRevertModal');
    if (!m) return { missing: true };
    const vis = !m.hidden && getComputedStyle(m).display !== 'none';
    return {
      vis: vis,
      hint: Array.prototype.slice.call(m.querySelectorAll('.bp-hint')).map(e => String(e.textContent)).join(' || '),
      later: Array.prototype.slice.call(m.querySelectorAll('.tr-later')).map(e => String(e.textContent)).join(' || '),
      rows: Array.prototype.slice.call(m.querySelectorAll('.tr-row')).map(r => ({
        letter: (r.querySelector('.pop-kind') || {}).textContent || '',
        path: (r.querySelector('.pop-path') || {}).textContent || '',
        size: (r.querySelector('.tr-size') || {}).textContent || '',
        tag: (r.querySelector('.tr-tag') || {}).textContent || '',
        why: (r.querySelector('.tr-why') || {}).textContent || '',
        clickable: r.classList.contains('clickable')
      })),
      go: !!m.querySelector('.tr-go'),
      goDisabled: !!(m.querySelector('.tr-go') && m.querySelector('.tr-go').disabled),
      bodyErr: Array.prototype.slice.call(m.querySelectorAll('.bp-err')).map(e => String(e.textContent)).join(' || ')
    };
  });
}

(async () => {
  if (!WID || !BASE || !WS) {
    console.error('缺少 workerId / MOWEN_E2E_BASE / MOWEN_E2E_WS');
    process.exitCode = 2;
    return;
  }
  if (!bytes(PRE)) {
    console.error('夹具文件不在工作目录里（' + PRE + '）—— 前提不成立，后面的断言全是假的');
    process.exitCode = 2;
    return;
  }

  // 三份开工前的事实：pre 的原始字节是 R6 的比对基准，keep 的是「范围」的对照物。
  const preOrig = bytes(PRE);
  const keepOrig = bytes(KEEP);

  const browser = await H.launch();
  let preAfterA = null;
  try {
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 2000 });

    // ── 轮 1（任务 A）：改 pre + 新建 added ─────────────────────────────
    const a1 = await runRoundAndWait(page, '回退套件轮 A：改 pre 文件并新建一个文件', 1);
    preAfterA = bytes(PRE);
    const addedAfterA = bytes(ADDED);

    // ── 轮 2（任务 B）：只改 pre ───────────────────────────────────────
    const a2 = await runRoundAndWait(page, '回退套件轮 B：只改 pre 文件', 2);
    const preAfterB = bytes(PRE);

    H.check(results, 'R1a 两轮都按剧本走完（假模型给出两个文本回答）', a1 && a2,
      'answers=' + (await answers()));
    H.check(results, 'R2a 三轮之间的 pre 内容互不相同（开工前 / A 之后 / B 之后）',
      !!preOrig && !!preAfterA && !!preAfterB && !eq(preOrig, preAfterA) && !eq(preAfterA, preAfterB),
      JSON.stringify({ orig: String(preOrig), a: String(preAfterA), b: String(preAfterB) }));
    H.check(results, 'R2b added 由任务 A 新建出来（B 之前不存在，B 也没动它）',
      !!addedAfterA && Buffer.compare(addedAfterA, addedAfterA) === 0 && !!bytes(ADDED),
      'added=' + String(bytes(ADDED) || ''));

    // 刷新一次：之后的所有点击都跑在「由库里重建」的那份界面上。
    // 不刷新的话 R3 读的可以是内存里的在飞数据，canRevert 少写一列也照样绿。
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(4000);
    const rows = await waitFor(async () => {
      const r = await taskRows(page);
      return { ok: r.length >= 2 && r.every(x => x.revert), r: r };
    }, 20000, 500);
    const rr = rows.r || await taskRows(page);
    H.check(results, 'R3 刷新后两行任务各自仍有一枚 ↩（canRevert 由库里重建，不是内存读数）',
      rr.length >= 2 && rr.every(x => x.revert), JSON.stringify(rr));
    H.check(results, 'R3b ↩ 的 title 说清「回退到开工之前」与链范围（按钮上读得出会撤掉哪一段）',
      rr.every(x => /开工之前/.test(x.title) && /评审修订/.test(x.title)),
      JSON.stringify(rr.map(x => x.title)));

    // ── 点开任务 A 那一行（列表按 seq 排：首行 = 轮 A）─────────────────
    const idA = rr[0].id;
    await page.evaluate(id => {
      const b = document.querySelector('#sessionTaskList .task-row[data-task-id="' + id + '"] .revert-btn');
      if (b) b.click();
    }, idA);
    const m1 = await waitFor(async () => {
      const s = await modalState(page);
      return { ok: s.vis === true && s.rows.length > 0, s: s };
    }, 15000, 400);
    const ms1 = m1.s || await modalState(page);
    const rowPre = (ms1.rows || []).filter(x => /e2e-revert-pre\.txt$/.test(x.path))[0];
    const rowAdded = (ms1.rows || []).filter(x => /e2e-revert-added\.txt$/.test(x.path))[0];

    H.check(results, 'R4a 点 ↩ 真的弹出可见的确认弹窗（hidden 与 computed display 一起验）',
      ms1.vis === true && !!ms1.go, JSON.stringify({ vis: ms1.vis, go: ms1.go, hint: ms1.hint }));
    H.check(results, 'R4b 清单里 pre 那一行是「↩ 写回」、added 那一行是「D 删掉」（处置由基准 tree 裁决）',
      !!rowPre && rowPre.letter === '\u21a9' && !!rowAdded && rowAdded.letter === 'D',
      JSON.stringify(ms1.rows));
    H.check(results, 'R4c 每行带体积读数（要写回多少字节是决定「等不等」的依据，不是装饰）',
      !!rowPre && /\S/.test(rowPre.size) && !!rowAdded && /\S/.test(rowAdded.size),
      JSON.stringify(ms1.rows.map(x => [x.path, x.size])));
    H.check(results, 'R4d 明细行不挂点击（这是回退清单，不是逐行 diff 的入口；点错了会关掉弹窗）',
      (ms1.rows || []).every(x => x.clickable === false), JSON.stringify(ms1.rows.map(x => x.clickable)));
    H.check(results, 'R5 pre 那一行标着「之后又被改过」，且弹窗里有整段橙色警告（B 动过它）',
      !!rowPre && /之后又被改过/.test(rowPre.tag) && /无法撤销/.test(ms1.later || ''),
      JSON.stringify({ tag: rowPre && rowPre.tag, later: ms1.later }));
    H.check(results, 'R5b 汇总句把「写回几个 / 删除几个」说清楚（用户点确认前读的就是这一句）',
      /写回 1 个/.test(ms1.hint) && /删除 1 个/.test(ms1.hint), JSON.stringify(ms1.hint));

    // ── 确认回退 A ─────────────────────────────────────────────────────
    await page.evaluate(() => {
      const b = document.querySelector('#taskRevertModal .tr-go');
      if (b) b.click();
    });
    const done = await waitFor(async () => {
      const s = await modalState(page);
      return { ok: s.vis === false, s: s };
    }, 25000, 400);
    const ms2 = done.s || await modalState(page);

    H.check(results, 'R6a 确认回退后弹窗关闭（没关 = 请求还在飞或失败了，界面必须区分）',
      ms2.vis === false, JSON.stringify(ms2));
    H.check(results, 'R6b pre 逐字节回到任务 A 开工前那份（读磁盘，不信任何前端读数）',
      eq(bytes(PRE), preOrig),
      JSON.stringify({ want: String(preOrig), got: String(bytes(PRE) || '') }));
    H.check(results, 'R6c added 真的从磁盘上消失了（开工前没有它，回退就该删掉）',
      bytes(ADDED) === null, 'exists=' + fs.existsSync(ADDED));
    H.check(results, 'R6d keep.txt 分毫未动（范围只到任务点名的那些路径，用户自己的文件不沾）',
      eq(bytes(KEEP), keepOrig),
      JSON.stringify({ want: String(keepOrig), got: String(bytes(KEEP) || '') }));
    H.check(results, 'R6e 磁盘真的动过：回退后的 pre 既不是 B 之后那份，也不是 A 之后那份',
      !eq(bytes(PRE), preAfterB) && !eq(bytes(PRE), preAfterA),
      JSON.stringify({ now: String(bytes(PRE) || ''), a: String(preAfterA), b: String(preAfterB) }));

    // ── R7 收据不改写：回退了盘，历史事实仍在 ──────────────────────────
    const chip = await page.evaluate(() => {
      const cs = Array.prototype.slice.call(document.querySelectorAll('#chatBody .turn-chip'));
      return cs.map(c => {
        const lb = c.querySelector('.tc-label');
        return lb ? String(lb.textContent) : '';
      });
    });
    H.check(results, 'R7 回退后聊天区的轮末收据芯片仍在（files_json 是历史事实，本功能不改写它）',
      chip.some(x => /个文件已修改/.test(x)), JSON.stringify(chip));

    // ── R8 回退任务 B：基准是 B 开工前（= A 改过那份），且撤不到 added ──
    const idB = rr[1].id;
    await page.evaluate(id => {
      const b = document.querySelector('#sessionTaskList .task-row[data-task-id="' + id + '"] .revert-btn');
      if (b) b.click();
    }, idB);
    const mb = await waitFor(async () => {
      const s = await modalState(page);
      return { ok: s.vis === true && s.rows.length > 0, s: s };
    }, 15000, 400);
    const ms3 = mb.s || await modalState(page);
    const bPre = (ms3.rows || []).filter(x => /e2e-revert-pre\.txt$/.test(x.path))[0];
    const bAdded = (ms3.rows || []).filter(x => /e2e-revert-added\.txt$/.test(x.path))[0];
    H.check(results, 'R8a 任务 B 的清单里只有 pre（added 不在它的链上，就不该出现在它的清单里）',
      !!bPre && bPre.letter === '\u21a9' && !bAdded, JSON.stringify(ms3.rows));
    H.check(results, 'R8b B 的 pre 那一行没有「之后又被改过」（它就是这个会话最后一条链）',
      !!bPre && bPre.tag === '', JSON.stringify(bPre));

    await page.evaluate(() => {
      const b = document.querySelector('#taskRevertModal .tr-go');
      if (b) b.click();
    });
    const doneB = await waitFor(async () => {
      const s = await modalState(page);
      return { ok: s.vis === false, s: s };
    }, 25000, 400);
    H.check(results, 'R8c 回退 B 之后弹窗关闭', !!doneB.ok, JSON.stringify(doneB.s || {}));
    H.check(results, 'R8d pre 回到**任务 B 开工前**那份（= A 改过的内容，不是最初的）—— 基准取的是这一条链最早那张快照',
      eq(bytes(PRE), preAfterA),
      JSON.stringify({ want: String(preAfterA), got: String(bytes(PRE) || '') }));
    H.check(results, 'R8e added 依旧不存在（B 的清单里没有它，回退不新增也不补删）',
      bytes(ADDED) === null, 'exists=' + fs.existsSync(ADDED));

    H.check(results, 'R9 零 console.error / 零 pageerror',
      h.errors.length === 0 && h.pageErrors.length === 0,
      JSON.stringify({ errors: h.errors.slice(0, 5), pageErrors: h.pageErrors.slice(0, 5) }));

    await H.finish(results, browser);
  } catch (e) {
    console.error('[e2e] 脚本异常：' + (e && e.stack ? e.stack : e));
    if (!results.some(r => !r.pass)) {
      H.check(results, '脚本未异常中断', false, String(e && e.message));
    }
    await H.finish(results, browser, 2);
  }
})();
