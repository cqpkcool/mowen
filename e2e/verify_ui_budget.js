// 「工作量上界」套件：证明前端热路径的开销不随 token 数线性增长。
//
// 对应待修项（已批准的 J 组）：
//   J② onReasoning：每收到一个推理 token 就把整条推理文本读出+重写若干遍 → O(n²)
//   J③ ChatScroll：每收到一个 token 就现读 scrollHeight/clientHeight/scrollTop 强制同步布局
//   J⑤ 画布拖拽：每一次 mousemove 都 renderEdges()→markEdgeOverlaps()，对每个节点查一遍 DOM
//
// 为什么必须有这一套断言（本项目的硬教训）：
//   功能断言对性能改动天然免疫 —— 把 O(n²) 改成 O(1)，「气泡出现了」「告警对了」一句都不会红。
//   于是「优化」可以只是改了个注释，甚至可以反向劣化，测试照样 PASS。
//   所以这里量的不是结果，而是**为拿到结果干了多少活**，且上界一律写成「修好后应当是什么样」。
//   因此本套件在未修代码上必须是红的；它红了，这条通道才算立起来。
//
// 分母为什么是「浏览器实际收到的 SSE 帧数」，而不是帧数、也不是时间（两条实机结论）：
//   · 无头 Chrome 的 rAF 不限帧：实测一轮 1.6s 跑了 479 帧（≈300fps），比 token 到达还快。
//     所以「改成每帧合并一次」在这里不构成任何节省，以帧数为分母的上界会把「每 token 一次」
//     和「每帧一次」判成同形 —— 假绿。
//   · 时间/longtask 同样不能当硬上界：PerformanceObserver('longtask') 在无头里恒不产出条目
//     （实测 count 一直是 0）。时间只做旁证与阳性对照（见 C4：注入 400ms 忙等，帧间隔必须迟到）。
//   分母由包住 TextDecoder.prototype.decode 得到（产品代码上游，与被测实现无关），
//   并与假模型 /__stats 的发送数逐帧对齐 —— 两边对不上就说明有帧没到渲染层，整套读数作废。
//
// 归因为什么必需：ChatScroll 的被动 scroll 回调每帧读一次几何是它的本职工作（发生在帧生命
//   周期内，不触发强制同步布局）。所以只把「每 token 热路径入口直接造成的读取」计入预算，
//   按调用栈函数名分桶；同时断言没有任何一次读取归因失败（chain 里不许出现 '?'），
//   否则「热路径读取 = 0」可能只是归因瞎了。
//
// 退出码：0=全通过 · 1=断言失败（含「上界被超出」）· 2=环境/脚本异常
const H = require('./lib/harness.js');
const UB = require('./lib/ui_budget.js');
const http = require('http');

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_E2E_FAKE;
const WID = process.argv[2];

// ── 上界（写成「修好后应当是什么样」；系数 <1 就是在说「不许每 token 一次」）
const PER_TOKEN_REWRITE = 0.3, REWRITE_SLACK = 25;   // J②：整段读/写次数
const REWRITE_CHARS = 3, CHARS_SLACK = 2000;         // J②：整段重写累计字符 ~ 最终长度
const PER_TOKEN_APPEND = 1.0, APPEND_SLACK = 25;     // J②：增量追加次数（1.0 = 每 token 一次是允许的）
const APPEND_CHARS = 1.5;                            // J②：追加字符总量 ~ 最终长度（O(n)，不是 O(n²)）
const PER_TOKEN_REFLOW = 0.5, REFLOW_SLACK = 25;     // J③：热路径里的几何现读次数
const NODE_LOOKUP_SLACK = 4;                         // J⑤：拖拽全程允许的节点查找次数

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

const API = () => BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop';

/** 假模型如实上报的已推帧数（分母的独立校验源）。 */
function fakeStats() {
  return new Promise((resolve, reject) => {
    http.get(FAKE + '/__stats', r => {
      let s = '';
      r.on('data', d => { s += d; });
      r.on('end', () => { try { resolve(JSON.parse(s)); } catch (e) { reject(e); } });
    }).on('error', reject);
  });
}

/**
 * 每 token 热路径造成的几何现读总数。
 * 口径：#chatBody 的几何读取里，**排除**掉两条「按帧/按点击本来就要读」的路径
 *（被动的 onScroll 回调、用户点「回到底部」的 forceBottom），其余全部计入预算。
 *
 * 为什么不再按「调用栈里必须出现 scroll 这个函数名」来筛：那样一改函数名（scroll→apply）
 * 就能让上界空洞地通过 —— 归因条件本身成了可被绕过的漏洞。改成「除白名单外全算」，
 * 于是重命名不减分、只有真的少读才减分。
 */
function hotReflowReads(s) {
  const props = ['scrollHeight', 'clientHeight', 'clientWidth', 'scrollWidth', 'scrollTop'];
  return props.reduce((a, p) => a + UB.chainSum(s, p, /.*/, /(^|<)(onScroll|forceBottom)(<|$)/), 0);
}
/** 归因失败的读取数（这些既没算进预算也没算进 onScroll，等于通道失明）。 */
function unattributedReads(s) {
  const props = ['scrollHeight', 'clientHeight', 'clientWidth', 'scrollWidth', 'scrollTop'];
  return props.reduce((a, p) => a + UB.chainSum(s, p, /(^|<)\?(<|$)/), 0);
}
/** 归因到被动 scroll 回调（每帧一次，属于本职工作）的读取数。 */
function onScrollReads(s) {
  const props = ['scrollHeight', 'clientHeight', 'clientWidth', 'scrollWidth'];
  return props.reduce((a, p) => a + UB.chainSum(s, p, /onScroll/), 0);
}

const isBusy = page => page.evaluate(() => {
  const b = document.querySelector('#btnSend');
  return !!(b && b.classList.contains('stop-mode'));
});

async function waitIdle(page, ms) {
  const t0 = Date.now();
  while (Date.now() - t0 < ms) {
    if (!(await isBusy(page))) return true;
    await page.waitForTimeout(150);
  }
  return false;
}

/** 推理正文累计字符数（用 innerText：它不在计量范围内，读数本身不污染断言）。 */
const rtextChars = page => page.evaluate(() => Array.prototype.slice
  .call(document.querySelectorAll('#chatBody .rtext'))
  .reduce((a, e) => a + (e.innerText || '').trim().length, 0));

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    if (!FAKE) throw new Error('缺少 MOWEN_E2E_FAKE（分母要拿假模型的发送数做独立校验）');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID,
      { settleMs: 3000, selectMs: 1500, init: p => UB.install(p) });   // 采集器须早于 app.js
    await UB.trackChatBody(page);

    // ════════════════════════════ C 组：先自证每一把尺子都没失灵
    // 记录过的教训：守卫自己静默失明时，所有断言会集体「绿得干净」。
    const c0 = await UB.snapshot(page);
    check('C0 采集器与传输层计数器安装无异常', !c0.initErr && !c0.sseErr,
      'initErr=' + c0.initErr + ' sseErr=' + c0.sseErr);

    await UB.reset(page);
    await page.evaluate(() => {
      const probe = document.createElement('div');
      probe.className = 'rtext';
      document.body.appendChild(probe);
      probe.textContent = new Array(501).join('x');   // 正好 500 字
      void probe.textContent;
      void probe.textContent;
      probe.innerHTML = '<b>ok</b>';
      document.body.removeChild(probe);
    });
    const c1 = await UB.snapshot(page);
    check('C1 人为整段写 500 字 → 写入桶如实计数（写路径未失明）',
      c1.dom['rtext.textContent'].calls === 1 && c1.dom['rtext.textContent'].chars === 500
      && c1.dom['rtext.innerHTML'].calls === 1, JSON.stringify(c1.dom));
    check('C2 人为读 2 次整段文本 → 读取桶如实计数（读路径未失明）',
      UB.readCount(c1, 'rtext.textContent') === 2, JSON.stringify(c1.read));

    await UB.reset(page);
    await page.evaluate(() => {
      const el = document.querySelector('#chatBody');
      for (let i = 0; i < 12; i++) { void el.scrollHeight; void el.clientHeight; }
      el.scrollTop = el.scrollTop + 1;
    });
    const c2 = await UB.snapshot(page);
    check('C3 人为读几何 24 次 + 写 scrollTop → 回流计数如实跟上（几何通道未失明）',
      c2.geom['chatBody.scrollHeight'] === 12 && c2.geom['chatBody.clientHeight'] === 12
      && c2.geom['chatBody.scrollTopSet'] >= 1, JSON.stringify(c2.geom));

    await UB.reset(page);
    const gap0 = (await UB.snapshot(page)).maxGap;
    await page.evaluate(() => { const t = Date.now() + 400; while (Date.now() < t) { /* 故意忙等 400ms */ } });
    await page.waitForTimeout(500);
    const c3 = await UB.snapshot(page);
    check('C4 注入 400ms 忙等 → 帧间隔必须迟到（时间通道未失明）',
      c3.maxGap >= 200, 'maxGap=' + c3.maxGap + 'ms（忙等前 ' + gap0 + 'ms）longtask 在无头不可用，故用帧间隔');

    await UB.reset(page);
    await page.evaluate(() => {
      const w = document.createElement('div');
      w.innerHTML = '<div class="rf-cnode" data-nid="x"></div>';
      document.body.appendChild(w);
      void w.querySelector('.rf-cnode[data-nid="x"]');
      void w.querySelectorAll('.rf-cnode[data-nid="x"]');
      document.body.removeChild(w);
    });
    const c4 = await UB.snapshot(page);
    check('C5 节点查找分桶计数未失明（querySelector/querySelectorAll 都算）',
      UB.qsTotal(c4, '.rf-cnode[data-nid=') === 2, JSON.stringify(c4.qs));

    // C6：追加式写入的桶必须有牙。没有它，「改成增量追加」会让上面那条整段重写上界
    //     因为「一次整段写都没发生」而空洞通过 —— 那是假绿，不是优化成功。
    await UB.reset(page);
    await page.evaluate(() => {
      const probe = document.createElement('div');
      probe.className = 'rtext';
      document.body.appendChild(probe);
      probe.appendChild(document.createTextNode(new Array(201).join('y')));   // 200 字
      probe.appendChild(document.createTextNode(new Array(101).join('z')));   // 100 字
      document.body.removeChild(probe);
    });
    const c5 = await UB.snapshot(page);
    const c6e = UB.appEntry(c5, 'rtext.appendChild');
    check('C6 人为追加 2 个文本节点（300 字）→ 追加桶如实计数（增量写入通道未失明）',
      c6e.calls === 2 && c6e.chars === 300, JSON.stringify(c5.app));

    // C7：流式峰值采样必须有牙。它替 R2 兜住「收尾整帧重渲染」这条假绿路径 —— M7 变异（删掉
    //     每 token 上屏那一行）实测过：只看轮末 DOM 时 R2 照样绿，因为 done 之后 renderHistory
    //     会把推理正文补画出来。峰值只统计 done 帧到达**之前**的增量，那条路就堵死了。
    await UB.reset(page);
    await UB.startPeak(page);
    const c7 = await page.evaluate(async () => {
      const body = document.getElementById('chatBody');
      const probe = document.createElement('div');
      probe.className = 'rtext';
      body.appendChild(probe);
      probe.appendChild(document.createTextNode(new Array(301).join('p')));   // 300 字
      await new Promise(r => setTimeout(r, 120));                              // 跨过 4~5 个采样周期
      body.removeChild(probe);
      return window.__UBSNAP();
    });
    check('C7 流式峰值采样未失明（往 #chatBody .rtext 追加 300 字，峰值如实跟上）',
      c7.peak >= 300, '峰值=' + c7.peak + ' 字（done@' + c7.doneAt + '）');

    // ════════════════════════════ R 场景：J② 推理重写 + J③ 每 token 强制回流
    // 选推理链作为测量点是有依据的：默认画布下 content delta 归位到执行轨迹节点（onDelta 里
    // nodeType==='model' 直接进 Trace 并 return），不走气泡也不走 ChatScroll；真正每 token
    // 打满 ChatScroll.scroll() 的是 onReasoning。修好后两处共用同一套滚动实现，故一并受管。
    await page.evaluate(() => { /* 占位：保持函数体结构一致 */ });
    const before = await fakeStats();
    await UB.reset(page);
    await UB.startPeak(page);
    await page.fill('#chatInput', 'BURST_R 请逐步推理');
    await page.click('#btnSend');
    await page.waitForTimeout(300);
    const done = await waitIdle(page, 60000);
    const s = await UB.snapshot(page);
    const sent = await fakeStats();
    const rl = await rtextChars(page);

    const tReason = UB.sseCount(s, 'reasoning');
    const sentReason = sent.reasoning - before.reasoning;
    check('R0 本轮在超时内结束', done, '');
    check('R1 分母可信：浏览器收到的 reasoning 帧 == 假模型推出去的帧（逐帧对齐）',
      tReason === sentReason && tReason >= 100,
      '收到 ' + tReason + ' / 发出 ' + sentReason);
    check('R2 推理链真的在流式过程中落到了界面（否则 J② 的读数全是假的）',
      s.peak >= sentReason * 6,
      '流式期间上屏峰值 ' + s.peak + ' 字（本轮 ' + rl + ' 字，期望 ≥' + (sentReason * 6) +
      '）；峰值只统计 done 帧之前的采样，收尾重渲染补出来的不算');
    check('R3 归因通道未失明：本轮没有任何一次几何读取归因失败',
      unattributedReads(s) === 0, '未归因 ' + unattributedReads(s) + ' 次；chain=' + JSON.stringify(s.chain));

    const cap = PER_TOKEN_REWRITE * tReason + REWRITE_SLACK;
    const rw = UB.domEntry(s, 'rtext.textContent');
    const rr = UB.readCount(s, 'rtext.textContent');
    check('J② 上界：推理正文的整段重写次数不随 token 线性增长（≤0.3×token+25）',
      rw.calls <= cap, '实测 ' + rw.calls + ' 次 / ' + tReason + ' 帧（=' +
      (rw.calls / Math.max(1, tReason)).toFixed(2) + ' 次每帧），上界 ' + Math.round(cap));
    check('J② 上界：推理正文的整段读取次数不随 token 线性增长',
      rr <= cap, '实测 ' + rr + ' 次（=' + (rr / Math.max(1, tReason)).toFixed(2) +
      ' 次每帧），上界 ' + Math.round(cap));
    const charCap = REWRITE_CHARS * rl + CHARS_SLACK;
    check('J② 上界：推理正文被重写的字符总量 ~ 最终长度（禁止 O(n²) 全量重写）',
      rw.chars <= charCap, '实测 ' + rw.chars + ' 字，最终正文 ' + rl +
      ' 字（=全文的 ' + (rw.chars / Math.max(1, rl)).toFixed(1) + ' 倍），上界 ' + Math.round(charCap));
    check('J② 上界：推理折叠行标题不随 token 线性重写',
      UB.domEntry(s, 'rlabel.textContent').calls <= cap,
      'rlabel 写 ' + UB.domEntry(s, 'rlabel.textContent').calls + ' 次，上界 ' + Math.round(cap));
    // 配套（不是上界，且**只有上侧**）：防「同一轮里把正文重复追加」——比如每 token 追两遍、
    // 或合并逻辑写错导致文本翻倍。M8（故意双追加）验证过它会红。
    // 注意别把它当成「防根本不渲染」的闸门：追加次数=0 仍满足 ≤，那条 cheat 归 R2 管
    //（R2 断言推理正文累计字数落到了界面，M7 删掉上屏那一行即验证 R2 有牙）。
    const apCap = PER_TOKEN_APPEND * tReason + APPEND_SLACK;
    const ap = UB.appEntry(s, 'rtext.appendChild');
    check('J② 配套：推理正文的增量追加次数与字符量都线性（每 token 一次是允许的正确算法）',
      ap.calls <= apCap && ap.chars <= APPEND_CHARS * rl + CHARS_SLACK,
      '追加 ' + ap.calls + ' 次 / ' + ap.chars + ' 字（最终正文 ' + rl + ' 字），次数上界 '
      + Math.round(apCap) + '、字符上界 ' + Math.round(APPEND_CHARS * rl + CHARS_SLACK));

    const reflowCap = PER_TOKEN_REFLOW * tReason + REFLOW_SLACK;
    const hot = hotReflowReads(s);
    check('J③ 上界：每 token 热路径入口不现读几何（≤0.5×token+25 次强制同步布局）',
      hot <= reflowCap, '实测热路径读取 ' + hot + ' 次（=' + (hot / Math.max(1, tReason)).toFixed(2) +
      ' 次每帧），上界 ' + Math.round(reflowCap) + '；onScroll 按帧本职读取 ' + onScrollReads(s) + ' 次不计');
    check('J③ 旁证：几何确实被读过（不是靠「整轮没滚动」蒙过上界）',
      UB.geomTotal(s, 'chatBody') > 0 || hot === 0,
      'chatBody 几何读数合计 ' + UB.geomTotal(s, 'chatBody') + '，明细 ' + JSON.stringify(s.geom));

    // ════════════════════════════ G 场景：J⑤ 画布拖拽期不做全量压线检测
    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });
    await page.waitForTimeout(600);

    const nodes = await page.evaluate(() => document.querySelectorAll('.rf-cnode').length);
    check('G0 画布已打开且有多个节点', nodes >= 3, 'nodes=' + nodes);

    // 选一个「拖过去会压到无关连线」的落点：既造出真实拖拽，也让 G4 有明确期望态。
    // world→screen 读 .rf-cv-world 的真实 transform，落点取真实渲染出的 path，
    // 不在测试里重抄一遍贝塞尔公式 —— 口径与被测代码一致，缩放/平移怎么变都跟得上。
    const pick = await page.evaluate(async u => {
      const d = (await (await fetch(u)).json()).data || {};
      const pos = {};
      (d.nodes || []).forEach(n => { pos[n.id] = { x: n.posX, y: n.posY }; });
      const world = document.querySelector('.rf-cv-world');
      const vp = document.querySelector('[data-cv="viewport"]');
      const tm = /translate\(([-\d.]+)px\s*,\s*([-\d.]+)px\)\s*scale\(([-\d.]+)\)/.exec(world.style.transform || '');
      if (!tm) return { err: '读不到 world transform：' + world.style.transform };
      const tx = parseFloat(tm[1]), ty = parseFloat(tm[2]), sc = parseFloat(tm[3]);
      const vr = vp.getBoundingClientRect();
      const card = document.querySelector('.rf-cnode').getBoundingClientRect();
      const cardW = card.width / sc, cardH = card.height / sc;
      const cands = [];
      Array.prototype.slice.call(document.querySelectorAll('.rf-cv-edges path.rf-cv-edge')).forEach(p => {
        if (!p.getPointAtLength) return;
        const mid = p.getPointAtLength(p.getTotalLength() / 2);
        Array.prototype.slice.call(document.querySelectorAll('.rf-cnode')).forEach(el => {
          const nid = el.getAttribute('data-nid');
          const cur = pos[nid];
          if (!cur) return;
          // 本来就已经压在这条线上的，拖过去不算一次状态变化
          if (mid.x > cur.x + 8 && mid.x < cur.x + cardW - 8 && mid.y > cur.y + 8 && mid.y < cur.y + cardH - 8) return;
          const cx = mid.x - cardW / 2, cy = mid.y - cardH / 2;
          const grab = { x: vr.left + tx + (cur.x + cardW * 0.5) * sc, y: vr.top + ty + (cur.y + cardH * 0.25) * sc };
          const dst = { x: vr.left + tx + (cx + cardW * 0.5) * sc, y: vr.top + ty + (cy + cardH * 0.25) * sc };
          if (dst.x < vr.left + 60 || dst.x > vr.right - 60 || dst.y < vr.top + 60 || dst.y > vr.bottom - 60) return;
          cands.push({ nid, grab, dst, dist: Math.hypot(cur.x - cx, cur.y - cy) });
        });
      });
      if (!cands.length) return { err: '没有可用的「节点 × 无关连线」组合' };
      cands.sort((a, b) => b.dist - a.dist);
      return cands[0];
    }, API());
    check('G1 能选出一次真实的「拖到无关连线上」落点', !pick.err, pick.err || (pick && pick.nid) || '');

    if (!pick.err) {
      const MOVES = 30;
      await UB.reset(page);
      await page.mouse.move(pick.grab.x, pick.grab.y);
      await page.mouse.down();
      for (let i = 1; i <= MOVES; i++) {
        await page.mouse.move(pick.grab.x + (pick.dst.x - pick.grab.x) * i / MOVES,
          pick.grab.y + (pick.dst.y - pick.grab.y) * i / MOVES);
        await page.waitForTimeout(16);
      }
      const mid = await UB.snapshot(page);
      const midLookups = UB.qsTotal(mid, '.rf-cnode[data-nid=');
      check('J⑤ 上界：按住拖动全程不逐节点查 DOM 做压线检测（每帧一次也不行）',
        midLookups <= NODE_LOOKUP_SLACK,
        '实测 ' + midLookups + ' 次（' + MOVES + ' 次 mousemove × ' + nodes + ' 节点 = 未修应有 '
        + (MOVES * nodes) + ' 次），上界 ' + NODE_LOOKUP_SLACK);
      check('J⑤ 配套：拖拽期间连线仍随节点重画（没有把整条渲染关掉来凑数）',
        mid.frames >= 5, 'frames=' + mid.frames);

      await page.mouse.up();
      await page.waitForTimeout(600);
      const after = await UB.snapshot(page);
      const upLookups = UB.qsTotal(after, '.rf-cnode[data-nid=') - midLookups;
      check('J⑤ 上界：松手后补做一遍全量压线检测（检测没被删掉，只是不再逐帧跑）',
        upLookups >= nodes && upLookups <= nodes * 2 + NODE_LOOKUP_SLACK,
        '松手后查了 ' + upLookups + ' 次，节点数 ' + nodes + '，允许区间 [' + nodes + ','
        + (nodes * 2 + NODE_LOOKUP_SLACK) + ']');
      const warned = await page.evaluate(nid => {
        const el = document.querySelector('.rf-cnode[data-nid="' + nid + '"]');
        return el ? { on: el.classList.contains('rf-onedge'), names: el.getAttribute('data-onedge') || '' } : null;
      }, pick.nid);
      check('J⑤ 配套：松手后被拖卡片有明确压线结论，且亮着时必须点名是哪条边',
        !!warned && typeof warned.on === 'boolean' && (warned.on ? warned.names.length > 0 : true),
        JSON.stringify(warned));

      console.log('  G 拖拽中 ' + UB.fmt(mid));
    }

    check('全程无 pageerror', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));

    console.log('\n  ── 读数（供回归对比，不是断言）──');
    console.log('  R 场景 ' + UB.fmt(s));

    await H.finish(results, browser, results.some(x => !x.pass) ? 1 : 0);
  } catch (e) {
    console.error('FATAL:', e.message);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  }
})();
