// 断言：轮次进行中的「输入框上方进度条」+ 轮次收尾后的「脚部两枚芯片」（步骤 i / n、N 个文件已修改），
// 在真浏览器、真进程、真 SSE 流下的完整生命周期。
//
// 为什么必须真进程 + 真浏览器：这些承诺全都跨层，任何单层测不出来：
//   ① 数据源：文件清单来自 messages.files_json，而它由 RunChat 收尾的 defer 写入，
//      且 DONE 帧的 history 是发帧时才从库里重建 —— 「本轮结束就能看到芯片」是时序承诺，
//      只有真调度器能给（假通过的最爱就是手工塞 history）；
//   ② 覆盖面：这一轮的文件是 run_terminal_cmd 用 shell 重定向写的，**工具层根本看不到**，
//      进度条却在轮次进行中就报出来了，才证明影子快照真的在盯工作区而不是在数工具参数；
//   ③ 实时性：进度条必须在轮次进行中就挂着转圈，收尾后一个转圈都不留（残留 spinner =
//      被「停止」的运行永远显示「进行中」），并且收尾后整条 hidden —— 它是「此刻的仪表盘」；
//   ④ 单一呈现：同一份「步骤 i / n」在任一时刻只能有一处实时读数（进度条），
//      气泡脚部那枚只在轮次结束后作为收据出现。
//
// 断言清单：
//   C0 假模型剧本按序走完（不同步时后面全红，先钉住前提）
//   C1 轮次进行中：进度条给出「步骤 0 / 3」且转圈（in_progress 不算完成）
//   C2 轮次进行中：气泡区一枚步骤芯片都没有（实时读数不重复挂在气泡里）
//   C3 全程任一时刻「进度条 + 气泡」两处的步骤读数至多出现在一处
//   C3b 轮次进行中：进度条已报出「1 个文件已修改 +1 -0」（在飞影子快照，不等收尾）
//   C4 轮次收尾：收据「步骤 3 / 3」+ 聊天区零 .mk-run + 进度条整条 hidden 并清空
//   C5 转圈的动画真的挂在 .rp-spin 上（computed animation-name = chipSpin，防「有类无帧」）
//   C6 文件芯片「1 个文件已修改」，弹层那一行 A / chip-probe.txt / +1 / -0
//   C7 点击展开/收起：computed display 真的在 none↔block 之间切（防 CSS 选择器与类名脱钩）
//   C8 弹层逐行：3 行、全 ✓、标题文案与 todo 一致
//   C9 刷新后两枚芯片都在且不再有转圈（芯片来自库里，不是内存）；C9d 刷新后收据那一行还点得开
//      逐行改动 —— 这一格才证明两个快照哈希也真从库里回来（C18b 可能在读内存里的在飞读数）
//   C10 第二轮纯文本零改动：不新增任何芯片/脚部行（宁缺不假）
//   C11 二进制行的渲染口径：B 标记 + 不显示行数（真实套件造不出二进制文件，用渲染器直接验）
//   C12 口径纯函数：todo 清单解析 + 计数（整表覆盖、收尾结算）在真页面里成立
//   C14 工作区芯片：目录名常驻；分支那一枚按后端 repo 分三态 —— 不是仓库画「没有可用的本地分支」，
//      是仓库但读不出 / 没问到一律不画（不许把「不知道」说成「没有」），且说明芯片淡一档不混同
//   C15 输入框区结构：进度条 → 待发队列 → 输入框；明细弹层是本体的**兄弟**（做成子节点会被 overflow 裁掉）
//   C16 运行中悬停文件段展开明细：行 title 带完整路径、可点、指针样式；点一行真的开出 #fileDiffModal
//      的逐行改动，且没顺手把整份预览 #fileModal 拉开
//   C17 悬停着的明细活过轮询重绘：进度条每 4s 整段重建，正看着的明细不许被收掉（重绘次数用 MutationObserver 实证）
//   C18 轮末收据那枚同理：title 详情齐全（路径+类型+行数），点行开逐行改动后芯片仍保持展开（不冒泡收起）
//   C19 点不开的两类（非图片二进制 / 无路径）不挂点击、无指针样式且各自说明原因；本轮删除那一行
//      反过来钉成**可点**（C19c）：工作区里已经没有它了，diff 是被删内容的唯一出口
//   C20 进行中的「步骤」段悬停展开明细：一步一行，进行中那行真在转圈，
//      且弹层里只有步骤行（一个弹层两个入口，灌进去的必须是刚悬停的那一段）、行不挂点击。
//      触发器上**不许挂 title**（C20a 反着钉）：清单只有深色弹层一个出口
//   C21 步骤明细活过 4s 轮询重绘，且没被切成文件段（本体重建后 :hover 必须还认得指针下面的新触发器）
//   C16a2 悬停切段真的换内容：文件段悬停后弹层整层换成文件行（切段不重建 = 看到别的段的清单）
//   C8d/C12d 清单只在深色弹层里说一遍：收尾把残留的进行中结算成 ✓（C8d）；
//      明细行里 title 缺失退回 activeForm、再缺也占一行（C12d 直接量 stepPopRow 画出来的那一行）
//   C23 步骤段的历史兜底：重放环（后端有界 800 条）里没有 todo_write 帧时，清单从库里的消息现推；
//      尾组换成没有 todo_write 的新一轮 ⇒ 上一轮那份当场作废（宁缺不假，见该处注释为什么直接喂 history）
//   C13 应用侧 console.error / pageerror 为 0
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');
const http = require('http');

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_FAKE_URL;
const WID = process.argv[2];

const STEPS_LABEL = /^步骤 (\d+) \/ (\d+)$/;
const FILES_LABEL = /^(\d+) 个文件已修改$/;
const PROBE = 'chip-probe.txt';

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

async function fakeSteps() {
  const r = await getJson(FAKE + '/__log');
  return ((r.json && r.json.steps) || []).map(s => s.step);
}

async function waitFor(pred, timeoutMs, intervalMs) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await pred();
    if (last && last.ok) return last;
    await new Promise(r => setTimeout(r, intervalMs || 200));
  }
  return last || { ok: false };
}

// 芯片 + 进度条的联合帧快照。
//
// 为什么必须装进同一帧：C2/C3 断言的是「实时读数只有一处」，这是两处的**同时刻**关系。
// 两个观察器各记一条时间线就只能靠各自的推进顺序猜对齐，猜错就是偶发假绿/假红。
// 用 MutationObserver 全程记录，是为了把「什么时候出现什么」这件本质上拼时序的事
// 变成一次性的读数组 —— 靠轮询去抓「进行中那一枚」必然偶发漏帧（漏帧就成了假失败）。
function installTrail(page) {
  return page.evaluate(() => {
    window.__chipTrail = [];
    window.__chipObs && window.__chipObs.disconnect();
    window.__pillObs && window.__pillObs.disconnect();
    const body = document.querySelector('#chatBody');
    const pill = document.querySelector('#runPill');
    const snap = () => {
      const chips = Array.prototype.slice.call(body.querySelectorAll('.turn-chip')).map(c => {
        const lb = c.querySelector('.tc-label');
        const foot = c.closest('.msg-foot');
        return {
          label: lb ? String(lb.textContent) : '',
          run: !!c.querySelector('.mk-run'),
          foot: foot ? Array.prototype.slice.call(foot.querySelectorAll('.turn-chip')).length : 0
        };
      });
      const spin = pill.querySelector('.rp-spin');
      const txt = n => (n ? String(n.textContent) : '');
      const p = {
        hidden: !!pill.hidden,
        text: txt(pill),
        steps: txt(pill.querySelector('.rp-steps')),
        files: txt(pill.querySelector('.rp-files')),
        plus: txt(pill.querySelector('.tc-plus')),
        minus: txt(pill.querySelector('.tc-minus')),
        spin: !!spin,
        anim: spin ? getComputedStyle(spin).animationName : ''
      };
      const f = { chips: chips, pill: p };
      const prev = window.__chipTrail[window.__chipTrail.length - 1];
      if (JSON.stringify(prev) !== JSON.stringify(f)) window.__chipTrail.push(f);
    };
    const opt = { childList: true, subtree: true, characterData: true };
    window.__chipObs = new MutationObserver(snap);
    window.__chipObs.observe(body, opt);
    window.__pillObs = new MutationObserver(snap);
    window.__pillObs.observe(pill, opt);
    window.__snapChips = snap;
    snap();
    return window.__chipTrail.length;
  });
}

function readTrail(page) {
  return page.evaluate(() => {
    window.__snapChips && window.__snapChips();
    return window.__chipTrail || [];
  });
}

// 工作区/分支芯片（#wsChips）的当前读数：几枚、各自的文案。
// branch/none 分开记：说明芯片（工作区不是仓库）也带分支图标，只有类名能把它和真分支名分开。
function wsChipState(page) {
  return page.evaluate(() => {
    const chips = Array.prototype.slice.call(document.querySelectorAll('#wsChips .ws-chip')).map(c => ({
      text: String((c.querySelector('.ws-text') || {}).textContent || ''),
      branch: c.classList.contains('ws-branch'),
      none: c.classList.contains('ws-branch-none'),
      svg: !!c.querySelector('svg'),
      title: String(c.title || '')
    }));
    return { chips: chips, hostEmpty: !(document.querySelector('#wsChips').textContent || '').trim() };
  });
}

// 分支芯片的三种状态直接喂 paintWorkspaceChips：本机工作区永远只是「不是仓库」，
// 「是仓库但 HEAD 读不出」那一格在真实页面上造不出来，而它恰恰是最容易写错的一格
// （判据一旦从 repo===false 退化成 !branch，读不出就会被画成「没有分支」）。
// 芯片临时挂到 body 上再摘掉：getComputedStyle 要真在文档里才作数，否则「淡一档」无从证明。
function branchChipStates(page) {
  return page.evaluate(() => {
    const paint = window.__chipFnsForTest.paintWorkspaceChips;
    const host = document.createElement('div');
    host.className = 'ws-chips';
    document.body.appendChild(host);
    const read = (d) => {
      host.innerHTML = '';
      paint(host, d);
      return Array.prototype.slice.call(host.querySelectorAll('.ws-chip')).map(c => ({
        text: String((c.querySelector('.ws-text') || {}).textContent || ''),
        branch: c.classList.contains('ws-branch'),
        none: c.classList.contains('ws-branch-none'),
        borderStyle: getComputedStyle(c).borderStyle
      }));
    };
    const out = {
      hasBranch: read({ name: 'W', branch: 'main', repo: true }),
      notARepo: read({ name: 'W', branch: '', repo: false }),
      repoButUnreadable: read({ name: 'W', branch: '', repo: true }),
      repoKeyMissing: read({ name: 'W', branch: '' }),
      repoTrueButNoBranchKey: read({ name: 'W', repo: true }),
      nothing: read({})
    };
    document.body.removeChild(host);
    return out;
  });
}

// 当前 DOM 上两枚芯片的结构化读数（含弹层逐行与 computed style）。
function chipState(page) {
  return page.evaluate(() => {
    const px = (node, prop) => getComputedStyle(node)[prop];
    const pill = document.querySelector('#runPill');
    const chips = Array.prototype.slice.call(document.querySelectorAll('#chatBody .turn-chip')).map(c => {
      const lb = c.querySelector('.tc-label');
      const sum = c.querySelector('.tc-sum');
      const pop = c.querySelector('.chip-pop');
      const rows = Array.prototype.slice.call(c.querySelectorAll('.pop-row')).map(r => ({
        kind: (function () { const k = r.querySelector('.pop-kind'); return k ? k.className + '|' + k.textContent : ''; })(),
        mark: (function () { const m = r.querySelector('.chip-mark'); return m ? m.className + '|' + m.textContent : ''; })(),
        text: (function () { const t = r.querySelector('.pop-text') || r.querySelector('.pop-path'); return t ? String(t.textContent) : ''; })(),
        plus: (function () { const p = r.querySelector('.tc-plus'); return p ? p.textContent : ''; })(),
        minus: (function () { const m = r.querySelector('.tc-minus'); return m ? m.textContent : ''; })()
      }));
      const run = c.querySelector('.mk-run');
      return {
        label: lb ? String(lb.textContent) : '',
        open: c.classList.contains('open'),
        popDisplay: pop ? px(pop, 'display') : '(无弹层)',
        sumText: sum ? String(sum.textContent) : '',
        title: String(c.title || ''),
        rows: rows,
        runCount: c.querySelectorAll('.mk-run').length,
        runAnim: run ? px(run, 'animationName') : ''
      };
    });
    return {
      chips: chips,
      foots: document.querySelectorAll('#chatBody .msg-foot').length,
      totalRun: document.querySelectorAll('#chatBody .mk-run').length,
      assistants: document.querySelectorAll('#chatBody .tmsg.assistant').length,
      // 进度条此刻的读数：与 chips 同一次 evaluate 取，才谈得上「同一时刻」。
      pill: {
        hidden: !!pill.hidden,
        text: String(pill.textContent || ''),
        spin: !!pill.querySelector('.rp-spin')
      }
    };
  });
}

function labelsOf(snap) {
  return snap.map(c => c.label).join(' || ');
}

// 当前那一段明细的弹层读数：可见性、逐行 title/可点判据，外加两条结构不变量。
// 行来源有两处（文件段走 pop-path、步骤段走 pop-text），所以 text 两取其一 —— 但保留 isPath，
// 「步骤明细里混进文件路径」这种接错线的情况只有靠列名才看得见。
// 可见性读 computed display（2026-10-08 起开合归 .run-pill-wrap:hover，没有 .open 类可读）。
// 结构那两条（弹层是本体的兄弟、进度条在待发队列之上）与忙不忙无关，所以顺手在这里一起读，
// 不必等一个特定的时序窗口 —— 静态围栏钉的是拼装后的文本，这里钉的是真 DOM。
function pillPopState(page) {
  return page.evaluate(() => {
    const wrap = document.querySelector('#runPillWrap');
    const pill = document.querySelector('#runPill');
    const pop = document.querySelector('#runPillPop');
    const queue = document.querySelector('#localQueue');
    const composer = document.querySelector('.composer-box');
    const FOLLOWING = Node.DOCUMENT_POSITION_FOLLOWING;
    const rows = Array.prototype.slice.call(pop.querySelectorAll('.pop-row')).map(r => {
      const path = r.querySelector('.pop-path');
      const mark = r.querySelector('.chip-mark');
      return {
        text: String((path || r.querySelector('.pop-text') || {}).textContent || ''),
        isPath: !!path,
        mark: mark ? mark.className + '|' + mark.textContent : '',
        markAnim: mark ? getComputedStyle(mark).animationName : '',
        title: String(r.title || ''),
        clickable: r.classList.contains('clickable'),
        cursor: getComputedStyle(r).cursor
      };
    });
    return {
      sibling: pop.parentNode === pill.parentNode && !pill.contains(pop),
      pillAboveQueue: !!(wrap.compareDocumentPosition(queue) & FOLLOWING),
      queueAboveComposer: !!(queue.compareDocumentPosition(composer) & FOLLOWING),
      display: getComputedStyle(pop).display,
      rows: rows
    };
  });
}

// 进度条上两段入口的读数：指针样式长在**触发器**上，
// 长在内层文案 span 上照样看得见，但哪天重构掉那一层就没了 —— 这里按真 DOM 钉住。
// title 也照样读：2026-09-30 裁定「整条进度条上的 title 全删」，于是这一格读的是**反证**
// （必须恒空）。删掉读它反而糟：那等于没人看着气泡会不会被重新挂回来。
function pillSegState(page) {
  return page.evaluate(() => {
    const pill = document.querySelector('#runPill');
    const one = sel => {
      const n = pill.querySelector(sel);
      if (!n) return null;
      return {
        text: String((n.querySelector('span') || {}).textContent || ''),
        title: String(n.title || ''),
        cursor: getComputedStyle(n).cursor
      };
    };
    return { steps: one('.rp-steps-btn'), files: one('.rp-files-btn') };
  });
}

// 点一行明细 → 等逐行改动弹窗真的亮起来 → 读回标题、副标题与那些行 → 关掉。
// 读的是 .fd-row 而不是整块正文：一条 diff 行有「旧行号 / 新行号 / 符号 / 原文」四格，
// 只看 textContent 会把行号一起吞进来，分不出「显示了内容」和「按行号显示了内容」。
// 返回 ok=false 而不是抛：让调用处的断言把「没打开」如实报成一条红。
async function openProbeDiff(page, clicked) {
  if (!clicked) return { ok: false, why: '明细里没有可点的行' };
  try {
    await page.waitForSelector('#fileDiffModal:not([hidden])', { timeout: 12000 });
    // 壳子是点下去就同步亮起来的，内容要等一次 GET 才灌进来。只等「亮了」读到的是
    // 「正在读取…」+ 零行，那条红会报成「点不开」，而实际只是快了一拍 —— 等内容落地才算点开。
    await page.waitForFunction(() => {
      const m = document.querySelector('#fileDiffModal:not([hidden])');
      if (!m) return true;   // 已经关掉：交给下面的读数如实报缺位，不在这里空等
      if (m.querySelector('.fd-row, .fd-note')) return true;
      const sub = m.querySelector('.fd-sub');
      return !!sub && sub.textContent !== '正在读取…';
    }, { timeout: 12000 });
  } catch (e) {
    return { ok: false, why: '#fileDiffModal 没亮起，或亮了但内容始终没落地（看 fd-note 的文案）' };
  }
  const fd = await page.evaluate(() => {
    const rows = Array.prototype.slice.call(document.querySelectorAll('#fileDiffModal .fd-row')).map(r => ({
      k: String(r.className).replace('fd-row fd-', ''),
      nos: Array.prototype.slice.call(r.querySelectorAll('.fd-no')).map(n => String(n.textContent)),
      sign: String((r.querySelector('.fd-sign') || {}).textContent || ''),
      text: String((r.querySelector('.fd-text') || {}).textContent || '')
    }));
    return {
      title: String(document.querySelector('#fileDiffModal .fd-title').textContent || ''),
      sub: String(document.querySelector('#fileDiffModal .fd-sub').textContent || ''),
      note: String((document.querySelector('#fileDiffModal .fd-note') || {}).textContent || ''),
      // 预览窗体必须仍然是关着的：这一行改开 diff 之后，谁再顺手把 FileModal 拉开，
      // 用户看到的就是「当前整份内容」，与「这一轮改了哪几行」是两件事。
      previewOpen: (document.querySelector('#fileModal') || { classList: { contains: () => false } }).classList.contains('active'),
      rows: rows
    };
  });
  await page.evaluate(() => document.querySelector('#fileDiffModal .x').click());
  const add = fd.rows.filter(r => r.k === 'add');
  return {
    ok: fd.title.indexOf(PROBE) >= 0 && fd.previewOpen === false && fd.note === '' &&
      add.length === 1 && add[0].text === 'probe-line' && add[0].sign === '+' &&
      /新增 1 行/.test(fd.sub),
    fd: fd
  };
}

(async () => {
  const results = [];
  let browser = null;
  try {
    if (!BASE || !FAKE) throw new Error('缺少 MOWEN_E2E_BASE / MOWEN_FAKE_URL（由 run_turn_chips.sh 注入）');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 2000 });

    await installTrail(page);

    // ── 第一轮：走完整剧本（见 C0）
    const MSG1 = '芯片套件第一轮：请分步骤创建探针文件';
    await page.fill('#chatInput', MSG1);
    await page.click('#btnSend');

    const live = await waitFor(async () => {
      const trail = await readTrail(page);
      const hit = trail.find(f => STEPS_LABEL.test(f.pill.steps));
      return { ok: !!hit, trail: trail };
    }, 60000);
    const liveTrail = live.trail || [];
    const pillLive = (liveTrail.find(f => STEPS_LABEL.test(f.pill.steps)) || { pill: {} }).pill;

    // ── C1 进行中就有实时进度，且 in_progress 不计入完成数
    H.check(results, 'C1 轮次进行中进度条给出「步骤 0 / 3」并带 spinner（in_progress 不算完成）',
      pillLive.steps === '步骤 0 / 3' && pillLive.spin === true && pillLive.hidden === false,
      JSON.stringify(pillLive));

    // ── C2 同一帧里气泡区一枚芯片都没有：实时读数只挂进度条，收据要等收尾
    const liveFrame = liveTrail.find(f => STEPS_LABEL.test(f.pill.steps));
    H.check(results, 'C2 进度条亮着的同一帧，气泡区没有步骤/文件收据芯片（收据只在轮次收尾后建行）',
      !!liveFrame && liveFrame.chips.every(c => !STEPS_LABEL.test(c.label) && !FILES_LABEL.test(c.label)),
      liveFrame ? 'chips=' + labelsOf(liveFrame.chips) : '未抓到进度条步骤帧');

    // ── C5 转圈的那一枚真的在动：动画名必须挂在 .rp-spin 上（只有类名、没有 keyframes 也一样不转）。
    const spinFrame = liveTrail.find(f => f.pill.spin) || {};
    H.check(results, 'C5 进行中的 spinner 真的绑定 chipSpin 动画',
      /chipSpin/.test(spinFrame.pill ? spinFrame.pill.anim : ''),
      'anim=' + ((spinFrame.pill || {}).anim || '') + ' text=' + ((spinFrame.pill || {}).text || ''));

    // ── C20 进行中的「步骤」段点开出明细（触发器上不挂 title，见 C20a/C22）
    // 这一串必须落在「todo_v1 已到、shell 还没写盘」的窗口里：那时进度条上只有步骤段，
    // 弹层里若混进文件行就是接错了线；等文件段出来后两段并存，反而看不出接错。
    //
    // 重绘计数器挂在这里而不是 C16 那段：点一下触发器**本身就会同步重绘整条**，
    // 在点击的同一只 evaluate 里清零，抓到的就是这一下点击而不是 4s 的轮询 —— C21/C17
    // 会变成「点得开就算活过重绘」的假绿。所以清零一律放在点击之后、且隔开一次往返。
    await page.evaluate(() => {
      window.__repaints = 0;
      window.__repaintObs && window.__repaintObs.disconnect();
      window.__repaintObs = new MutationObserver(() => { window.__repaints++; });
      window.__repaintObs.observe(document.querySelector('#runPill'),
        { childList: true, subtree: true, characterData: true });
    });
    const segLive = await waitFor(async () => {
      const s = await pillSegState(page);
      return { ok: STEPS_LABEL.test((s.steps || {}).text || ''), s: s };
    }, 8000, 200);
    const sg = ((segLive.s || {}).steps) || {};
    // title 这一格是**反证**：那枚白色系统气泡画的整张清单，与悬停出来的那张深色弹层一字不差，
    // 只是长相完全不同（2026-09-30 用户裁定去掉）。逐行三态（▶/○）由 C20b 在弹层里钉。
    H.check(results, 'C20a 步骤段触发器上不许挂 title（清单只剩深色弹层一个出口），指针样式仍挂在触发器上',
      sg.title === '' && sg.cursor === 'pointer' &&
      sg.text === '步骤 0 / 3',
      JSON.stringify(segLive.s || {}));

    // 悬停步骤段展开明细（2026-10-08 起入口交互是悬停，与 ctxGauge 同一套）：
    // 真指针移上去，CSS :hover 展开，mouseenter 把弹层切成步骤段那份清单。
    // 重绘计数器挂在这里而不是 C16 那段：悬停切换**本身就会同步重建弹层行**，
    // 在悬停的同一只 evaluate 里清零，抓到的就是这一下切换而不是 4s 的轮询 —— C21/C17
    // 会变成「悬停得上就算活过重绘」的假绿。所以清零一律放在悬停之后、且隔开一次往返。
    await page.evaluate(() => {
      window.__repaints = 0;
      window.__repaintObs && window.__repaintObs.disconnect();
      window.__repaintObs = new MutationObserver(() => { window.__repaints++; });
      window.__repaintObs.observe(document.querySelector('#runPill'),
        { childList: true, subtree: true, characterData: true });
    });
    const stepsHover = await page.hover('#runPill .rp-steps-btn').then(() => true, () => false);
    const popSteps0 = await waitFor(async () => {
      const s = await pillPopState(page);
      return { ok: s.display !== 'none' && s.rows.length === 3, s: s };
    }, 6000, 200);
    const ps0 = popSteps0.s || {};
    const pRows = ps0.rows || [];
    H.check(results, 'C20b 悬停步骤段真的展开明细：一步一行、文案即 todo 标题，进行中那行真在转圈，待办两行是 ○',
      stepsHover === true && pRows.length === 3 &&
      pRows.map(r => r.text).join(',') === '创建探针文件,写入一行内容,汇报结果' &&
      /mk-run/.test(pRows[0].mark) && /chipSpin/.test(pRows[0].markAnim) &&
      /mk-wait/.test(pRows[1].mark) && pRows[1].mark.indexOf('○') > 0 &&
      /mk-wait/.test(pRows[2].mark) && pRows[2].mark.indexOf('○') > 0,
      'hover=' + stepsHover + ' state=' + JSON.stringify(ps0));
    H.check(results, 'C20c 弹层里只有步骤行、没有文件路径行（一个弹层两个入口，灌进去的必须是悬停的那一段）',
      pRows.every(r => r.isPath === false),
      JSON.stringify({ rows: pRows.map(r => r.isPath) }));
    H.check(results, 'C20d 步骤行不挂点击也不给指针样式（没有路径可定位改动，装得能点比点不开更糟）',
      pRows.length === 3 && pRows.every(r => r.clickable === false && r.cursor !== 'pointer'),
      JSON.stringify(pRows.map(r => ({ c: r.clickable, u: r.cursor }))));

    await page.evaluate(() => { window.__repaints = 0; });
    const repaintsSteps = await waitFor(async () => {
      const n = await page.evaluate(() => window.__repaints || 0);
      return { ok: n >= 1, n: n };
    }, 6500, 200);
    const popSteps1 = await pillPopState(page);
    H.check(results, 'C21 悬停着的步骤明细活过轮询重绘，且没被切成文件段（本体整段重建后 ：hover 必须还认得出指针下面的新触发器）',
      repaintsSteps.ok && popSteps1.display !== 'none' &&
      popSteps1.rows.length === 3 && popSteps1.rows.every(r => r.isPath === false),
      'repaints=' + repaintsSteps.n + ' state=' + JSON.stringify(popSteps1));

    // 指针移开 → 弹层收起：开合归 :hover 的另一半承诺（离开即收，不残留、不需要第二次点击）。
    await page.mouse.move(8, 8);
    const popSteps2 = await waitFor(async () => {
      const s = await pillPopState(page);
      return { ok: s.display === 'none', s: s };
    }, 3000, 150);
    H.check(results, 'C20e 指针移开后弹层收起（悬停展开的关闭不需要任何点击）',
      popSteps2.ok, JSON.stringify(popSteps2.s || {}));

    // ── C3b 在飞改动数：轮次进行中就要报出「1 个文件已修改 +1 -0」，不等收尾。
    // 这条是「/workspace-diff 拿开工快照 vs 此刻现拍」这条读路的端到端证据：
    // 轮询按 RUN_PILL_POLL_MS=4s 走，所以假模型每步固定等到 4s（见 run_turn_chips.sh 的说明）。
    const liveFiles = await waitFor(async () => {
      const trail = await readTrail(page);
      const hit = trail.find(f => FILES_LABEL.test(f.pill.files));
      return { ok: !!hit, frame: hit };
    }, 45000);
    const pf = (liveFiles.frame || { pill: {} }).pill;
    H.check(results, 'C3b 轮次进行中进度条已报出「1 个文件已修改 +1 -0」（在飞影子快照，工具层看不见这次写盘）',
      pf.files === '1 个文件已修改' && pf.plus === '+1' && pf.minus === '-0',
      JSON.stringify(pf));

    // ── C15 输入框区的结构与上下顺序（此刻顺手读：与忙不忙无关）
    const struct0 = await pillPopState(page);
    H.check(results, 'C15a 明细弹层是进度条本体的兄弟节点（做成子节点会被 .run-pill 的 overflow:hidden 裁掉半截）',
      struct0.sibling === true, JSON.stringify(struct0));
    H.check(results, 'C15b 输入框区顺序：进度条 → 待发队列 → 输入框（错回去不报错，只在任务跑起来时把队列整块顶下去）',
      struct0.pillAboveQueue === true && struct0.queueAboveComposer === true, JSON.stringify(struct0));

    // ── C16 进行中的明细：悬停文件段弹开、行 title 读得全、点一行真的开出本轮逐行改动
    // 重绘计数器在 C20 那段就挂好了（见那里的说明：清零必须隔开悬停自身引起的那次重绘）。
    // 悬停文件段同时是「切段」动作：弹层要从步骤那份换成文件这份（一个弹层两个入口）。
    const pillHover = await page.hover('#runPill .rp-files-btn').then(() => true, () => false);
    const popLive = await waitFor(async () => {
      const s = await pillPopState(page);
      return { ok: s.display !== 'none' && s.rows.length >= 1 && s.rows.every(r => r.isPath === true), s: s };
    }, 8000, 200);
    const plr = ((popLive.s || {}).rows || [])[0] || {};
    H.check(results, 'C16a 运行中悬停文件段展开明细：行 title 带完整路径、标着可点、指针样式',
      pillHover === true && popLive.ok && plr.text === PROBE && plr.title.indexOf(PROBE) >= 0 &&
      /点击查看本轮逐行改动/.test(plr.title) && plr.clickable === true && plr.cursor === 'pointer',
      'hover=' + pillHover + ' state=' + JSON.stringify(popLive.s || {}));
    // 一个弹层两个入口 ⇒ 悬停哪一段灌的就是哪一段的清单：C20b 悬停的是步骤段（全非路径行），
    // 现在悬停文件段必须整层换成路径行 —— 切段不重建 = 用户悬停「文件」看到的却是「步骤」。
    const pls = popLive.s || {};
    H.check(results, 'C16a2 悬停切段真的换内容：文件段悬停后弹层整层是文件行（步骤段那份已被换掉）',
      pls.display !== 'none' && pls.rows.length >= 1 && pls.rows.every(r => r.isPath === true),
      JSON.stringify({ display: pls.display, rows: (pls.rows || []).map(r => r.isPath) }));

    // ── C22 整条进度条上的 title 全部缺席（2026-09-30 用户裁定「整条进度条上的 title 全删」）。
    // 三处各钉一遍，漏任何一处都会画回那枚白色系统气泡：本体那句「本轮进度…」、文件段那句「点击查看…」、
    // 步骤段那一份整张清单。深色弹层里的**逐行** title 不在这一格内（C16a/C18a 钉着它必须在）——
    // 那一行的路径列会被 ellipsis 截断，title 是全文的唯一出口。
    const noBubble = await page.evaluate(() => {
      const pill = document.querySelector('#runPill');
      const seg = (s) => { const n = pill.querySelector(s); return n ? String(n.title || '') : '(缺触发器)'; };
      return { host: String(pill.title || ''), steps: seg('.rp-steps-btn'), files: seg('.rp-files-btn') };
    });
    H.check(results, 'C22 进度条本体与两段触发器都不挂 title（清单与说明只有深色弹层一个出口）',
      noBubble.host === '' && noBubble.steps === '' && noBubble.files === '',
      JSON.stringify(noBubble));

    await page.evaluate(() => { window.__repaints = 0; });
    const repaints = await waitFor(async () => {
      const n = await page.evaluate(() => window.__repaints || 0);
      return { ok: n >= 1, n: n };
    }, 9000, 200);
    const popAfter = await pillPopState(page);
    H.check(results, 'C17 悬停着的文件明细活过轮询重绘（本体整段重建后仍展开、还是文件段、行还在；显示归 :hover，不记在任何状态变量上）',
      repaints.ok && popAfter.display !== 'none' &&
      popAfter.rows.length >= 1 && popAfter.rows.every(r => r.isPath === true),
      'repaints=' + repaints.n + ' state=' + JSON.stringify(popAfter));

    const fromPill = await page.evaluate(() => {
      const r = document.querySelector('#runPillPop .pop-row.clickable');
      if (!r) return false;
      r.click();
      return true;
    });
    const mv = await openProbeDiff(page, fromPill);
    H.check(results, 'C16b 运行中那一枚点一行真的开出逐行改动（在飞基准：新增那一行带新行号，且没顺手拉开整份预览）',
      fromPill === true && mv.ok === true, JSON.stringify({ clicked: fromPill, diff: mv.fd || mv }));

    // ── C4 轮次收尾：收据结算 + 聊天区零转圈 + 进度条整条收掉
    const settled = await waitFor(async () => {
      const s = await chipState(page);
      const step = s.chips.find(c => STEPS_LABEL.test(c.label));
      return {
        ok: !!step && step.label === '步骤 3 / 3' && s.totalRun === 0 &&
          s.chips.length >= 2 && s.pill.hidden === true,
        s: s
      };
    }, 90000);
    const st = settled.s || await chipState(page);
    H.check(results, 'C4 收尾后步骤芯片为「步骤 3 / 3」、聊天区零转圈、进度条已 hidden',
      settled.ok, labelsOf(st.chips) + ' totalRun=' + st.totalRun + ' pillHidden=' + st.pill.hidden);
    // 进度条是「此刻的仪表盘」：轮次结束后不许留下任何残留文本（留着 = 上一轮的数挂在下一轮前面）。
    H.check(results, 'C4b 收尾后进度条内容清空（不留上一轮读数）', st.pill.text === '',
      'pillText=' + JSON.stringify(st.pill.text));
    // 弹层是本体的兄弟节点 ⇒ 收条时 host.innerHTML='' 碰不到它，只有空闲分支里那句 syncRunPillPop 收得掉。
    const popIdle = await pillPopState(page);
    H.check(results, 'C4c 收尾后明细弹层一并收起并清空（上一轮的「哪些文件」不许挂在下一轮前面）',
      popIdle.display === 'none' && popIdle.rows.length === 0,
      JSON.stringify(popIdle));

    // 剧本按序走完 —— 在轮次收尾后读，此时 4 次调用都已落进假模型日志。
    const seq0 = await fakeSteps();
    H.check(results, 'C0 假模型四步剧本按序走完（不同步时上面各条必红，先钉前提）',
      seq0.slice(0, 4).join(',') === 'todo_v1,shell_write,todo_v2,answer', seq0.join(','));

    // ── C3 全程同一时刻至多一处步骤读数（进度条与气泡收据不并存）
    const dupFrame = (await readTrail(page)).find(f =>
      STEPS_LABEL.test(f.pill.steps) && f.chips.some(c => STEPS_LABEL.test(c.label)));
    H.check(results, 'C3 任一时刻步骤读数至多出现在一处（进度条与气泡收据不并存）', !dupFrame,
      dupFrame ? JSON.stringify({ pill: dupFrame.pill, chips: labelsOf(dupFrame.chips) }) : 'ok');

    // ── C6 文件芯片：计数、汇总行数、弹层那一行的 A/路径/+1/-0
    const filesChip = st.chips.find(c => FILES_LABEL.test(c.label));
    H.check(results, 'C6a 文件芯片为「1 个文件已修改」', !!filesChip && filesChip.label === '1 个文件已修改',
      filesChip ? filesChip.label : labelsOf(st.chips));
    const row = filesChip ? filesChip.rows[0] : null;
    H.check(results, 'C6b shell 重定向写的文件也在清单里（影子快照的直接证据）',
      !!row && row.text === PROBE && /pk-add/.test(row.kind) && row.kind.endsWith('A') &&
      row.plus === '+1' && row.minus === '-0', JSON.stringify(row || {}));
    H.check(results, 'C6c 芯片汇总行数 +1 -0',
      !!filesChip && filesChip.sumText.replace(/\s/g, '') === '+1-0',
      filesChip ? filesChip.sumText : '');
    H.check(results, 'C6d 两枚芯片同属一行脚部（每轮一行，不各起一行）',
      st.foots === 1 && st.chips.length === 2, 'foots=' + st.foots + ' chips=' + st.chips.length);

    // ── C7 点击真的切换可见性（类名与 CSS 选择器脱钩时 display 会纹丝不动）
    const stepsIdx = st.chips.findIndex(c => STEPS_LABEL.test(c.label));
    const popOf = async (i) => {
      const only = await page.evaluate(a => {
        const c = document.querySelectorAll('#chatBody .turn-chip')[a.i];
        const pop = c.querySelector('.chip-pop');
        return { open: c.classList.contains('open'), display: getComputedStyle(pop).display, rows: c.querySelectorAll('.pop-row').length };
      }, { i: i });
      return only;
    };
    const before = await popOf(stepsIdx);
    H.check(results, 'C7a 未点击时弹层不可见（display:none）',
      before.open === false && before.display === 'none', JSON.stringify(before));
    await page.evaluate(i => document.querySelectorAll('#chatBody .turn-chip')[i].click(), stepsIdx);
    const opened = await popOf(stepsIdx);
    H.check(results, 'C7b 点击后展开：.open 且弹层真的可见',
      opened.open === true && opened.display !== 'none', JSON.stringify(opened));

    // ── C8 弹层逐行：三行、全部 ✓、标题逐字对齐 todo 清单
    const stepChip = st.chips[stepsIdx];
    const texts = stepChip.rows.map(r => r.text).join(',');
    const marks = stepChip.rows.map(r => r.mark).join(',');
    H.check(results, 'C8a 步骤弹层恰好 3 行', stepChip.rows.length === 3, 'rows=' + stepChip.rows.length);
    H.check(results, 'C8b 收尾后三行全为已完成 ✓',
      stepChip.rows.every(r => /mk-done/.test(r.mark) && r.mark.indexOf('✓') > 0), marks);
    H.check(results, 'C8c 三行标题与模型自报清单逐字一致',
      texts === '创建探针文件,写入一行内容,汇报结果', texts);
    // 收据那枚也不挂 title（与进度条同一条口径：同一份清单不许说两遍，且两种长相早晚分叉）。
    // 「收尾把残留的进行中结算成 ✓」由 C8b 在同一份 rows 上钉，这里不重复读那份判据。
    H.check(results, 'C8d 收据步骤芯片不挂 title：清单唯一的出口就是点开那张深色弹层',
      stepChip.title === '' && stepChip.rows.length === 3,
      JSON.stringify({ title: stepChip.title, rows: stepChip.rows.length }));

    await page.evaluate(i => document.querySelectorAll('#chatBody .turn-chip')[i].click(), stepsIdx);
    const closed = await popOf(stepsIdx);
    H.check(results, 'C7c 再点一下收起', closed.open === false && closed.display === 'none', JSON.stringify(closed));

    // ── C18 轮末收据那枚的同一条路：title 详情齐全 → 点行开逐行改动 → 芯片不许被这次点击收起
    // 三处 evaluate 都按「拿不到就返回缺位读数」写：芯片不在时 C6a 已经红了，这里再抛异常会把
    // 整只套件变成「脚本异常」退出，后面 C9..C19 的读数一起丢掉。
    const filesIdx = st.chips.findIndex(c => FILES_LABEL.test(c.label));
    await page.evaluate(i => {
      const c = document.querySelectorAll('#chatBody .turn-chip')[i];
      if (c) c.click();
    }, filesIdx);
    const chipRow = await page.evaluate(i => {
      const c = document.querySelectorAll('#chatBody .turn-chip')[i];
      const r = c && c.querySelector('.pop-row');
      if (!r) return { missing: true };
      return {
        open: c.classList.contains('open'),
        title: String(r.title || ''),
        clickable: r.classList.contains('clickable'),
        cursor: getComputedStyle(r).cursor,
        // title 存在的理由是路径列会被 ellipsis 截断；这里读样式真的挂着，
        // 免得哪天列宽改了、文案变短，这条断言悄悄变成「反正路径本来就短」。
        pathClip: getComputedStyle(r.querySelector('.pop-path')).textOverflow
      };
    }, filesIdx);
    H.check(results, 'C18a 收据明细行的 title 带全路径 + 变更类型 + 行数 + 「点击查看本轮逐行改动」（路径列确实是省略号截断的）',
      chipRow.clickable === true && chipRow.cursor === 'pointer' && chipRow.pathClip === 'ellipsis' &&
      chipRow.title.indexOf(PROBE) >= 0 && chipRow.title.indexOf('新增') >= 0 &&
      chipRow.title.indexOf('+1') >= 0 && chipRow.title.indexOf('−0') >= 0 &&
      /点击查看本轮逐行改动/.test(chipRow.title), JSON.stringify(chipRow));
    const fromChip = await page.evaluate(i => {
      const r = document.querySelectorAll('#chatBody .turn-chip')[i].querySelector('.pop-row.clickable');
      if (!r) return false;
      r.click();
      return true;
    }, filesIdx);
    const mc = await openProbeDiff(page, fromChip);
    H.check(results, 'C18b 收据明细行点得开逐行改动（与运行中那枚同一份行构造，行为也要一样）',
      fromChip === true && mc.ok === true, JSON.stringify({ clicked: fromChip, diff: mc.fd || mc }));
    const chipStill = await page.evaluate(i => {
      const c = document.querySelectorAll('#chatBody .turn-chip')[i];
      return { open: c.classList.contains('open'), display: getComputedStyle(c.querySelector('.chip-pop')).display };
    }, filesIdx);
    H.check(results, 'C18c 点明细行不会顺手把芯片收起（stopPropagation 挡的就是这个）',
      chipStill.open === true && chipStill.display !== 'none', JSON.stringify(chipStill));
    await page.evaluate(i => document.querySelectorAll('#chatBody .turn-chip')[i].click(), filesIdx);

    // ── C9 刷新后从库里重建：芯片还在、还在同一行、不再有转圈
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(4000);
    const after = await waitFor(async () => {
      const s = await chipState(page);
      return { ok: s.chips.length === 2, s: s };
    }, 15000);
    const st2 = after.s || await chipState(page);
    H.check(results, 'C9a 刷新后两枚芯片由历史重建（不再依赖内存）',
      st2.chips.length === 2 && st2.foots === 1, labelsOf(st2.chips) + ' foots=' + st2.foots);
    H.check(results, 'C9b 刷新后标签与文案不变（步骤 3 / 3 · 1 个文件已修改）',
      labelsOf(st2.chips) === '步骤 3 / 3 || 1 个文件已修改', labelsOf(st2.chips));
    H.check(results, 'C9c 刷新后不再有任何转圈', st2.totalRun === 0, 'mk-run=' + st2.totalRun);

    // ── C9d 刷新后收据那一行还要点得开逐行改动：证明这一轮的开工/收尾两张快照真的落了库。
    // C18b 在同一只浏览器里点开时，后端也可能靠内存里的在飞读数应答；reload 之后前端只剩库里
    // 重建的 history，那一行只剩 messageId 一条路 —— snap_from/snap_to 少写一列，这里必红而
    // C9a..c 全绿（芯片在、数字在，只是点开没有内容）。
    const filesIdx2 = st2.chips.findIndex(c => FILES_LABEL.test(c.label));
    await page.evaluate(i => {
      const c = document.querySelectorAll('#chatBody .turn-chip')[i];
      if (c && !c.classList.contains('open')) c.click();
    }, filesIdx2);
    const fromDb = await page.evaluate(i => {
      const c = document.querySelectorAll('#chatBody .turn-chip')[i];
      const r = c && c.querySelector('.pop-row.clickable');
      if (!r) return false;
      r.click();
      return true;
    }, filesIdx2);
    const md = await openProbeDiff(page, fromDb);
    H.check(results, 'C9d 刷新后收据行仍点得开逐行改动（两个快照哈希确实由库里重建）',
      fromDb === true && md.ok === true, JSON.stringify({ idx: filesIdx2, clicked: fromDb, diff: md.fd || md }));

    // ── C10 第二轮：零工具、零文件改动 ⇒ 绝不新增芯片（无数据就不建行）
    const assistantsBefore = st2.assistants;
    const MSG2 = '芯片套件第二轮：只回一句话，不要调用任何工具';
    await installTrail(page);
    await page.fill('#chatInput', MSG2);
    await page.click('#btnSend');
    // 等假模型收到第五步（= 第二轮的纯文本回答），再留 3s 让 done 帧与历史重建落地：
    // 否则「芯片没变多」可能只是因为第二轮还没跑完，那是假通过。
    const r2 = await waitFor(async () => ({ ok: (await fakeSteps()).length >= 5 }), 60000, 500);
    H.check(results, 'C10a 第二轮真的走完（假模型按剧本直接文本收尾）', r2.ok,
      'steps=' + (await fakeSteps()).join(','));
    await page.waitForTimeout(3500);
    const st3 = await chipState(page);
    H.check(results, 'C10b 第二轮确实新画出了助手气泡（前提成立，不是没跑）',
      st3.assistants > assistantsBefore, 'assistants=' + st3.assistants + ' before=' + assistantsBefore);
    H.check(results, 'C10c 零 todo / 零改动的轮次不新增芯片也不多出脚部行',
      st3.chips.length === 2 && st3.foots === 1, labelsOf(st3.chips) + ' foots=' + st3.foots);

    // ── C11 二进制行渲染口径（真实套件里造不出二进制文件，直接驱动渲染器画进 detached 节点）
    const binRow = await page.evaluate(() => {
      const fns = window.__chipFnsForTest;
      const box = document.createElement('div');
      box.appendChild(fns.filePopRow({ path: 'a/b.bin', binary: true, additions: 0, deletions: 0, kind: 'added' }));
      box.appendChild(fns.filePopRow({ path: 'c.txt', binary: false, additions: 3, deletions: 2, kind: 'modified' }));
      const rows = Array.prototype.slice.call(box.querySelectorAll('.pop-row'));
      return rows.map(r => ({
        kind: r.querySelector('.pop-kind').className + '|' + r.querySelector('.pop-kind').textContent,
        path: r.querySelector('.pop-path').textContent,
        plus: (r.querySelector('.tc-plus') || {}).textContent || '',
        minus: (r.querySelector('.tc-minus') || {}).textContent || ''
      }));
    });
    H.check(results, 'C11a 二进制行画成 B 标记且不显示行数（行数本来就是假的）',
      binRow[0] && /pk-bin/.test(binRow[0].kind) && binRow[0].kind.endsWith('B') &&
      binRow[0].plus === '' && binRow[0].minus === '' && binRow[0].path === 'a/b.bin',
      JSON.stringify(binRow[0] || {}));
    H.check(results, 'C11b 修改行画成 M 标记并带 +3 -2',
      binRow[1] && /pk-mod/.test(binRow[1].kind) && binRow[1].plus === '+3' && binRow[1].minus === '-2',
      JSON.stringify(binRow[1] || {}));

    // ── C19 点不开的那两类行：不挂点击、不给指针样式，且各自把原因说在 title 里。
    // 挂到 body 上再读：computed style 要真在文档里才作数（与 C14 的分支芯片同一个手法）。
    // 刻意只留两类：本轮删除的文件现在**能**点开（工作区里已经没有它了，全文预览永远打不开，
    // diff 是被删内容的唯一出口，2026-09-26 裁定）。这里只钉渲染形状：假造的行没有后端数据，
    // 点下去只会 404，证明不了任何东西 —— 删除行真读出内容的那条在后端 TestFileDiffShowsDeletedFileContent。
    const noClick = await page.evaluate(() => {
      const fns = window.__chipFnsForTest;
      const host = document.createElement('div');
      document.body.appendChild(host);
      const mk = (f) => { host.appendChild(fns.filePopRow(f)); return host.lastChild; };
      const made = {
        deleted: mk({ path: 'gone.txt', binary: false, additions: 0, deletions: 4, kind: 'deleted' }),
        binary: mk({ path: 'a/b.bin', binary: true, additions: 0, deletions: 0, kind: 'added' }),
        noPath: mk({ path: '', binary: false, additions: 1, deletions: 0, kind: 'added' })
      };
      const out = {};
      Object.keys(made).forEach(k => {
        out[k] = {
          clickable: made[k].classList.contains('clickable'),
          cursor: getComputedStyle(made[k]).cursor,
          title: String(made[k].title || '')
        };
      });
      document.body.removeChild(host);
      return out;
    });
    const unopenable = [noClick.binary, noClick.noPath];
    H.check(results, 'C19a 非图片二进制 / 无路径两类行都不挂点击、也不给指针样式',
      unopenable.length === 2 && unopenable.every(r => r.clickable === false && r.cursor !== 'pointer'),
      JSON.stringify(noClick));
    H.check(results, 'C19b 每一行都把「为什么这一行点不开」写进 title（四行里两行没反应 = 用户眼里的界面坏了）',
      /二进制文件，没有逐行改动可看/.test(noClick.binary.title) &&
      /后端没给出路径/.test(noClick.noPath.title) &&
      noClick.noPath.title.indexOf('（路径未知）') >= 0, JSON.stringify(noClick));
    // 反向一格：防的是「改回去」。删除行一旦重新被排除在可点之外，界面照样能用、
    // 不报错，只是那一类文件的改动内容再也读不到 —— 所以必须正面钉住，不能只靠上面两条。
    H.check(results, 'C19c 本轮删除的行是**可点**的，且文案给的是逐行改动而不是「点不开」',
      noClick.deleted.clickable === true && noClick.deleted.cursor === 'pointer' &&
      /点击查看本轮逐行改动/.test(noClick.deleted.title) &&
      !/点不开|无法/.test(noClick.deleted.title), JSON.stringify(noClick.deleted));

    // ── C12 口径纯函数在真页面里成立（整表覆盖 + 收尾结算）
    const pure = await page.evaluate(() => {
      const fns = window.__chipFnsForTest;
      const mk = (todos) => [{ role: 'assistant', tool_calls: [{ id: 'a', function: { name: 'todo_write', arguments: JSON.stringify({ todos: todos }) } }] }];
      const a = fns.stepStats([{ status: 'completed' }, { status: 'in_progress' }, { status: 'pending' }], false);
      const b = fns.stepStats([{ status: 'completed' }, { status: 'in_progress' }, { status: 'pending' }], true);
      return {
        a: a.done + '/' + a.total,
        b: b.done + '/' + b.total,
        // 后写的清单整表覆盖先写的（todo_write 语义 = 全量提交，与后端 todo_ledger 同判据）
        last: fns.lastTurnTodos(mk([{ status: 'completed' }]).concat(mk([{ status: 'pending' }, { status: 'pending' }]))).length,
        // 解析不出清单时必须返回 null：解析失败 ≠ 0 步
        junk: fns.todosFromToolArgs('not json'),
        other: fns.lastTurnTodos([{ role: 'assistant', tool_calls: [{ id: 'b', function: { name: 'read_file', arguments: '{}' } }] }]),
        // 明细行的兜底：模型偶尔只给 activeForm（todo 的 schema 允许），两个都没有也得占一行 ——
        // 清单比步数少一行，用户就会以为这一步被吞了。删掉悬停摘要后这是唯一读数出口，只能直接量行。
        rows: (function () {
          const box = document.createElement('div');
          [{ title: '甲', status: 'completed' }, { activeForm: '乙', status: 'in_progress' }, {}]
            .forEach(function (t) { box.appendChild(fns.stepPopRow(t, false)); });
          return Array.prototype.slice.call(box.querySelectorAll('.pop-row')).map(function (r) {
            const m = r.querySelector('.chip-mark');
            return {
              mark: (m ? m.className + '|' + m.textContent : '(无符号)'),
              text: (r.querySelector('.pop-text') || {}).textContent || ''
            };
          });
        })()
      };
    });
    H.check(results, 'C12a 进行中不结算=1/3，收尾结算=2/3',
      pure.a === '1/3' && pure.b === '2/3', pure.a + ' vs ' + pure.b);
    H.check(results, 'C12b 最后一次 todo_write 覆盖前面的清单', pure.last === 2, 'len=' + pure.last);
    H.check(results, 'C12c 解析不出清单返回 null（宁缺不假，不画 0 步芯片）',
      pure.junk === null && pure.other === null, JSON.stringify(pure));
    const pr = pure.rows || [];
    H.check(results, 'C12d 明细行逐行带状态符号（✓/转圈/○），title 缺失退回 activeForm，再缺也占一行',
      pr.length === 3 && /mk-done/.test(pr[0].mark) && /✓/.test(pr[0].mark) && pr[0].text === '甲' &&
      /mk-run/.test(pr[1].mark) && pr[1].text === '乙' &&
      /mk-wait/.test(pr[2].mark) && /○/.test(pr[2].mark) && pr[2].text === '（无标题）',
      JSON.stringify(pr));

    // ── C14 工作区芯片：目录名常驻输入框下方；分支那一枚按后端 repo 分三种走法
    // （后端 Branch() 只读 <worktree>/.git，不向上找，所以 e2e 工作目录永远不是仓库 ⇒ 画说明芯片；
    //   「是仓库但 HEAD 读不出」「压根没问到」两格不许画成「没有分支」，见 C14c）。
    const ws = await wsChipState(page);
    H.check(results, 'C14a 工作区芯片显示目录名（非空、带图标、title 是完整路径）',
      ws.chips.length >= 1 && ws.chips[0].text.length > 0 && ws.chips[0].svg === true &&
      ws.chips[0].title.length >= ws.chips[0].text.length,
      JSON.stringify(ws.chips));
    const liveNone = ws.chips.filter(c => c.none);
    H.check(results, 'C14b 工作区不是 git 仓库：留一枚说明芯片「没有可用的本地分支」，且不冒充真分支',
      liveNone.length === 1 && liveNone[0].text === '没有可用的本地分支' &&
      liveNone[0].branch === false && ws.chips.every(c => c.branch === false),
      JSON.stringify(ws.chips));

    const bs = await branchChipStates(page);
    const br = (list) => list.filter(c => c.branch || c.none);
    const mute = ['repoButUnreadable', 'repoKeyMissing', 'repoTrueButNoBranchKey', 'nothing']
      .filter(k => br(bs[k]).length === 0);
    H.check(results, 'C14c 三态分流：有分支只画分支名，不是仓库只画说明，读不出/缺键/空回包一律不画（不知道 ≠ 没有）',
      br(bs.hasBranch).length === 1 && br(bs.hasBranch)[0].branch === true && br(bs.hasBranch)[0].text === 'main' &&
      br(bs.notARepo).length === 1 && br(bs.notARepo)[0].none === true && mute.length === 4,
      JSON.stringify(bs));
    H.check(results, 'C14d 说明芯片淡一档（虚线边框），不会与真分支芯片混同（真分支为实线）',
      (br(bs.notARepo)[0] || {}).borderStyle === 'dashed' && (br(bs.hasBranch)[0] || {}).borderStyle === 'solid',
      JSON.stringify({ none: br(bs.notARepo), real: br(bs.hasBranch) }));

    // ── C23 进度条步骤段的历史兜底：长任务刷新后，重放环里已经没有 todo_write 帧了
    //
    // 为什么这一格只能直接喂 history 而不是「真跑一个长任务再刷新」：后端的出站总线是
    // 800 条的有界环（session_output_bus.go maxBuffer），要把它冲过去得在一轮里灌 800+ 条事件，
    // 剧本时长与日志量都不划算；而真正会漏的那一层是「清单只剩内存里那一份」——把历史里带着
    // tool_calls 的消息帧灌进 renderHistory，量的就是同一条派生链（stampTurnSteps → 兜底读数）。
    // 此刻是空闲态：实时那一份（liveStepsTodos）为 null，读数只能来自历史。
    //
    // 两半都要钉：尾组有清单 ⇒ 读得出（否则长任务刷新后那一段整段消失）；
    // 尾组换成了没有 todo_write 的新一轮 ⇒ 必须立刻读不出（否则上一轮的 3/11 挂在新一轮的进度条上，
    // 那是「猜出来的值」，比不显示更糟）。
    // 放在全部芯片用例之后：这一格会整段重写 #chatBody，不能留给别的读数。
    const fb = await page.evaluate(() => {
      const fns = window.__chipFnsForTest;
      const todos = [{ title: '甲', status: 'completed' }, { title: '乙', status: 'completed' }, { title: '丙', status: 'pending' }];
      const turnWithTodos = [
        { role: 'user', content: '做三件事' },
        { role: 'assistant', content: '', tool_calls: [{ id: 't1', function: { name: 'todo_write', arguments: JSON.stringify({ todos: todos }) } }] }
      ];
      const idle = fns.pillStepTodos();                     // 前提：内存与历史此刻都没有清单
      window.__renderHistoryForTest(turnWithTodos);         // 刷新重放不到工具帧，只有库里的消息
      const derived = fns.pillStepTodos();
      // 新一轮已经开了口，但还没有自己的 todo_write
      window.__renderHistoryForTest(turnWithTodos.concat([{ role: 'user', content: '换一件事' }, { role: 'assistant', content: '好', tool_calls: [] }]));
      const nextTurn = fns.pillStepTodos();
      window.__renderHistoryForTest([]);                    // 收尾：作废这一格留下的派生清单
      const cleared = fns.pillStepTodos();
      return { idle: idle && idle.length, derived: derived && derived.length, nextTurn: nextTurn && nextTurn.length, cleared: cleared && cleared.length };
    });
    H.check(results, 'C23a 空闲态前提：进度条那一段在灌历史之前读不出任何清单',
      fb.idle === null, 'idle=' + JSON.stringify(fb.idle));
    H.check(results, 'C23b 重放不到 todo_write 时由历史现推出 3 步（长任务刷新后那一段不再整段消失）',
      fb.derived === 3, 'derived=' + JSON.stringify(fb.derived));
    H.check(results, 'C23c 尾组换成无 todo_write 的新一轮 ⇒ 上一轮的清单当场作废（宁缺不假）',
      fb.nextTurn === null, 'nextTurn=' + JSON.stringify(fb.nextTurn));
    // 空清单走的是与 resetChatState 同一条作废路径（setHistorySteps(null)）：这里顺手证明这条链
    // 真的能被外部灌进来的空 history 触到，否则「切会话即作废」那一句只有静态围栏在钉。
    H.check(results, 'C23d 空历史同样作废（与切会话/新一轮同一个写入口）',
      fb.cleared === null, 'cleared=' + JSON.stringify(fb.cleared));

    H.check(results, 'C13a 应用侧 console.error 为 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'C13b pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('[e2e] 异常：' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
    if (browser) await H.finish(results, browser, 2);
    return;
  }
  await H.finish(results, browser);
})();
