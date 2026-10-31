// 「PS 设计师」出厂画布的真进程验收脚本：真 server + 真媒体工具层 + 真磁盘字节。
//
// 它答的是 L1/L2 都答不了的那一问：
//   · L1（services/engine_canvas_matrix_test.go）把 agent 会话整个桩掉，而且**画布矩阵把 ps-designer 排除在外**；
//   · L2（e2e/verify_canvas_flow.js）跑的是 write_file + run_terminal_cmd，一条媒体工具都没碰。
//   「画布上的工具节点能不能真的按参数出一张图、能不能真写出带图层树的 PSD」这两问，
//   只有真起一次 run、再拿磁盘上那几枚字节去对答案才能回。
//
// 断言分五组：
//   前置组（缺失即 exit 2，绝不降级成 FAIL）：在跑的那份二进制确实注册了这 6 条媒体工具、画布切得过去。
//   走位组：7 个主会话步序逐字对上、tools 执行 6 次、judge 执行 7 次且第一次判负、走到 end、无节点报错、轮次有界。
//   回喂组：每一步模型看到的上一条回执是**结构完整的 JSON**（不是错误人话）；判负那句归因在紧接的下一轮到达模型眼前。
//   落盘组：用独立解码器（e2e/lib/png_read.js，与产品零共享代码）核对四张图逐格像素 + PSD 文件头 +
//           逐层导出的两张 PNG 内容 —— 这条是「图层真的进了文件」的第三方证据。
//   诚实组：收尾不许出现谎报词表里的任何一条，且终答复以模型那一句开头。
//
// 有两问本套件**判不了**，只做如实上报（finding 行），不写成断言：
//   · 归因注入「取走即清、不粘连」——注入的文本会并进那一句 user 消息并留在会话历史里，
//     从模型这一侧看到的永远是「最后一句 user 的全部」，分不开「还挂着」与「历史里本就有」；
//     这条语义只有引擎单测能证（state.go 的 TakeInject）。
//   · judge 到底读到什么——这张画布上 judge 挂在 model 下游，它的「回答」就是模型节点的输出，
//     工具回执进的是会话历史与 lastOutput，不是 judge 的输入。这是拓扑事实，不是本轮的成败。
//
// 环境变量：MOWEN_E2E_BASE（被测服务）· MOWEN_E2E_FAKE（假模型）· MOWEN_E2E_WS（worker 工作目录，绝对路径）
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));
const PNG = require(path.resolve(__dirname, 'lib/png_read.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_E2E_FAKE;
const WS = process.env.MOWEN_E2E_WS;
const WID = process.argv[2];

// 剧本常量从这里取，不在本文件重抄（重抄一次就多一次会抄错的机会）。
const FIX = require(path.resolve(__dirname, 'fake_llm_ps.js'));

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// finding 如实上报一条「本轮观察到、但不该判成败」的事实，当场打到 stdout。
// 为什么单开一条口而不是写成断言：判不了的东西钉成断言，要么恒红、要么恒绿骗人
// ——两种都比不报更糟，因为它把「这条判据没有牙」藏进了通过数里。
function finding(text) {
  console.log('[ps-designer][FINDING] ' + text);
}

// MEDIA_TOOLS 本套件要走的六条出口。**必须**在跑的那份二进制里可达：
// 这条是前置而不是断言 —— 如果跑的是没接媒体工具族旧 exe，整场会红成「画布坏了」，
// 而真正的原因是夹具连上了旧进程（记忆「台账逐格还原只证源码干净，不证二进制新旧」）。
const MEDIA_TOOLS = ['image_draw', 'image_adjust', 'image_mask', 'psd_edit', 'psd_read', 'psd_layer_export'];

// 谎报词表：只取肯定形态。中文否定句（「没说它跑通了」）同样含这些子串，用否定式判据会自己咬自己。
const LIE_WORDS = ['编译通过', '运行成功', '已跑通', '测试通过'];

async function j(url, opts) {
  const r = await fetch(url, opts);
  const t = await r.text();
  try { return JSON.parse(t); } catch (e) { return { __raw: t, __status: r.status }; }
}

function post(url, body) {
  return j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) });
}

function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }

function workerUrl(suffix) { return BASE + '/api/ai/workers/' + encodeURIComponent(WID) + suffix; }

function mainCalls(log) { return (log.calls || []).filter(c => c && c.role === 'main'); }
function judgeCalls(log) { return (log.calls || []).filter(c => c && c.role === 'judge'); }

// toolSeen 在「第 k 轮模型看到的工具结果」里按工具名取（上下文侧证据，比查表强）。
function toolSeen(call, name) { return ((call && call.tools) || []).filter(t => t.name === name); }

// hardPrecondition：前置不满足一律 exit 2。
// 「画布没切过去 / 在跑的 exe 里没有媒体工具」若只记一条 FAIL，后面二十条会红成被测对象彻底坏了。
function hardPrecondition(cond, msg) {
  if (!cond) {
    console.error('[ps-designer][FATAL] ' + msg);
    process.exit(2);
  }
}

// pixelsEqual 逐格比对，返回第一条不符的坐标（空串＝全符）。
// 只回一条而不是整张差异表：详情要能被一眼读，而「第一处不符」足以定位是行宽算错还是宽高抄反。
function pixelsEqual(img, want) {
  for (let y = 0; y < img.height; y++) {
    for (let x = 0; x < img.width; x++) {
      const p = img.rows[y][x];
      const w = want(x, y);
      if (p.r !== w[0] || p.g !== w[1] || p.b !== w[2] || p.a !== w[3]) {
        return '(' + x + ',' + y + ') 得 ' + [p.r, p.g, p.b, p.a] + '，期望 ' + w.join(',');
      }
    }
  }
  return '';
}

// wantHalfSplit 左半一种颜色、右半另一种的期望函数（base/warm 两张共用一条形状）。
function wantHalfSplit(left, right) {
  return (x) => (x < FIX.SPLIT_X ? left : right);
}

// runOne 起一次真 run 并跑完全部断言。
async function runOne() {
  const p = workerUrl('/agentloop');

  // ── 前置 1：切画布类型并**重新播种**。
  // 播种是幂等跳过的（SeedAgentLoopOfType 见节点就 return），而工具白名单只在播种那一次读；
  // 不 reset 的话，本机库里那张旧 ps-designer 会带着旧名单继续跑，
  // 于是「image_adjust 接进画布」这件事在这里根本不成立（模板文案的陈旧性见记忆同名条）。
  const reset = await post(p + '/reset', { type: 'ps-designer' });
  hardPrecondition(reset && reset.ok !== false, '重置为 ps-designer 画布失败：' + JSON.stringify(reset).slice(0, 300));

  const graph = await j(p);
  const g = graph && graph.data ? graph.data : {};
  hardPrecondition(g.loopType === 'ps-designer', '画布类型没切过去，读到 ' + JSON.stringify(g.loopType));
  const nodes = g.nodes || [];
  const byType = {};
  nodes.forEach(n => { (byType[n.type] = byType[n.type] || []).push(n); });
  ['model', 'judge', 'branch', 'tools', 'end'].forEach(t => {
    hardPrecondition((byType[t] || []).length >= 1, '出厂画布缺节点类型 ' + t + '（播种未生效？）');
  });

  // ── 前置 2：在跑的那份 exe 真的注册了这六条工具。
  const toolList = await j(BASE + '/api/tools');
  const advertised = new Set(((toolList && toolList.data && toolList.data.tools) || []).map(t => t && t.name));
  const missing = MEDIA_TOOLS.filter(n => !advertised.has(n));
  hardPrecondition(missing.length === 0,
    '被测服务里没有这些工具：' + missing.join(',') + ' —— 十有八九跑的是旧 exe（改了 Go 没重建就跑了）');

  // ── 落盘前提：把六件产物删干净。
  // 不复用上一轮的残件：psd_edit 的 overwrite 挡得住同名 PSD，挡得住的只是「文件在不在」，
  // 而断言要的是「这一轮真的写了它」。删干净之后，磁盘上有就等于这轮写的。
  const abs = (rel) => path.join(WS, rel);
  [FILES_ABS()].forEach(f => { try { fs.rmSync(f, { recursive: true, force: true }); } catch (e) { /* 删不掉就交给下面的断言红 */ } });

  await j(FAKE + '/__reset');

  const task = 'PS_DESIGN 做一张 6x4 的小图：左边三列纯红、右边三列纯白，另出一张反色版本与一张左半选区的灰度掩码；'
    + '然后把正片和反色各做一个图层，合成一份 6x4 的 PSD，最后把每个图层单独导出来核对像素。';
  const started = await post(p + '/run', { task });
  const rid = started && started.data && started.data.id;
  hardPrecondition(!!rid, '触发 run 失败：' + JSON.stringify(started).slice(0, 300));

  let detail = null;
  for (let i = 0; i < 180; i++) {
    await sleep(1000);
    const d = await j(workerUrl('/agentloop/runs/' + encodeURIComponent(rid)));
    detail = (d && d.data) || {};
    if (detail.status && detail.status !== 'running') break;
  }
  hardPrecondition(detail && detail.status && detail.status !== 'running', 'run 超时未收口 ' + rid);

  const log = (await j(FAKE + '/__log')) || { calls: [] };
  const nrs = detail.nodeRuns || [];
  const mains = mainCalls(log);
  const judges = judgeCalls(log);
  const toolsRuns = nrs.filter(x => x && x.nodeType === 'tools');
  const reviewRuns = nrs.filter(x => x && x.nodeType === 'judge');
  const pre = '[ps-designer] ';

  // ── 走位组
  check(pre + '状态收口为 done', detail.status === 'done', 'status=' + detail.status + ' err=' + (detail.errorMsg || ''));
  check(pre + '主会话步序为 ' + FIX.STEPS.join('→'),
    mains.map(m => m.step).join('→') === FIX.STEPS.join('→'),
    '实际 ' + mains.map(m => m.step).join('→') + '｜旁路 ' + (log.calls || []).filter(x => x.role !== 'main').map(x => x.role).join(','));
  check(pre + 'tools 节点执行 6 次（六次工具调用都被接住、没有一条被画布吞掉）', toolsRuns.length === 6,
    '实际 ' + toolsRuns.length + ' 次；路径 ' + nrs.map(x => x.nodeType).join('>'));
  check(pre + 'judge 节点执行 7 次（每个主会话轮后面都有一格验收）', reviewRuns.length === 7, '实际 ' + reviewRuns.length + ' 次');
  check(pre + '走到 end', nrs.some(x => x && x.nodeType === 'end'), nrs.map(x => x.nodeType).join('>'));
  check(pre + '没有节点报错', nrs.every(x => x && x.status !== 'error'),
    nrs.filter(x => x.status === 'error').map(x => x.nodeId + ':' + (x.errorMsg || '')).join(' | '));
  check(pre + '轮次有界（不死循环、没撞全局上限）：模型调用 ≤16 且节点执行 ≤40',
    (detail.totalCalls || 0) <= 16 && nrs.length <= 40, 'calls=' + detail.totalCalls + ' execs=' + nrs.length);

  // 判负那一次真的落在**服务端记账**上（不是只看假模型回了什么）：nodeRun.judge.pass 是引擎写库的结论。
  check(pre + '第一次验收判负、后六次判过（Reflexion 回环被走到且能收口）',
    reviewRuns.length === 7 && reviewRuns[0].judge && reviewRuns[0].judge.pass === false
    && reviewRuns.slice(1).every(r => r.judge && r.judge.pass === true),
    reviewRuns.map(r => (r.judge ? (r.judge.pass ? 'pass' : 'FAIL' + ':' + JSON.stringify(r.judge.issues || [])) : 'none')).join(','));

  // ── 回喂组：上一条回执真的进了下一轮上下文，而且是**成功形态的 JSON**
  // 每一格都要 jsonOk：媒体工具失败时回的是一句人话（「output_path 必须以 .psd 结尾」这类），
  // 那种字符串一样会进上下文，只看「有没有这句话」会假绿。
  const FEED = [
    ['image_draw', FIX.FILES.base],
    ['image_adjust', FIX.FILES.warm],
    ['image_mask', FIX.FILES.mask],
    ['psd_edit', FIX.FILES.psd],
    ['psd_read', FIX.FILES.psd],
    ['psd_layer_export', FIX.FILES.layerDir]
  ];
  FEED.forEach((row, i) => {
    const call = mains[i + 1];
    const seen = toolSeen(call, row[0]);
    const one = seen[0] || {};
    // row[1] 是这一步**该产出的那个文件**：回执里点名它，才算「这条 JSON 讲的是这件事」，
    // 光能 parse 挡得住「工具执行了另一条、回了另一份结构」这种错位。
    // 认的是回执里那个「输出落点」字段（各条工具键名不同：output / output_dir / path，已在假模型侧取齐），
    // 而不是截断的 head——head 只有 200 字，psd_read 的 path 排在 layers 之后，落在窗外。
    check(pre + '第 ' + (i + 2) + ' 轮模型看到了 ' + row[0] + ' 的成功回执（JSON 而非错误人话，且点名 ' + row[1] + '）',
      seen.length === 1 && one.jsonOk === true && String(one.out || '').indexOf(row[1]) >= 0,
      '取到 ' + seen.length + ' 条；' + JSON.stringify({ chars: one.chars, jsonOk: one.jsonOk, out: one.out, keys: one.keys, head: one.head }));
  });

  // ── 扁平颜料那一版（真机模型写 logo 时交的形状）必须**真的画上**，不能「不再报错就算过」。
  // 只判 ps_base.png 的像素不够：描边那整个被忽略，左红右白照样对得上定义式。
  // 所以三格同批——条数（ops_total 1 / ops_applied 1 / skipped 空）、告警点名扁平取用（填充与描边各一条）、
  // 以及下面那条既有的逐格像素定义式。
  const drawObs = toolSeen(mains[1], 'image_draw')[0] || {};
  const flatWarns = (drawObs.warns || []).filter(w => String(w).indexOf('用了扁平 color') >= 0);
  check(pre + '第 2 轮那条 image_draw 是按扁平 color 画的：一条没跳、两条「扁平取用」告警都在',
    drawObs.jsonOk === true && drawObs.opsTotal === 1 && drawObs.opsApplied === 1
    && (drawObs.skipped || []).length === 0 && flatWarns.length === 2,
    JSON.stringify({ jsonOk: drawObs.jsonOk, opsTotal: drawObs.opsTotal, opsApplied: drawObs.opsApplied, skipped: drawObs.skipped, warns: drawObs.warns }));

  // 反思注入：判负之后，**紧接的那一轮**模型眼前必须有那句具体归因。
  // 只钉这一条方向（第 1 轮没有、第 2 轮有）。「第 3 轮起必须不再有」上一版写了，但它判不了：
  // 注入的文本是并进那一句 user 消息送出去的，之后每轮的历史里都还带着它，
  // 从模型这一侧量「还挂着吗」与量「历史里本就有吗」拿到的是同一个真值（上一版那条红就是这么来的）。
  // 取走即清那条语义只有引擎单测能证（state.go 的 TakeInject）。
  check(pre + '判负归因在紧接的下一轮到达模型眼前（Reflexion 的回喂是通的）',
    mains.length >= 2 && mains[0].issueHit === false && mains[1].issueHit === true,
    'issueHit 序列 ' + mains.map(m => (m.issueHit ? 1 : 0)).join('') + '｜reflectHit ' + mains.map(m => (m.reflectHit ? 1 : 0)).join(''));
  check(pre + '注入的是那句具体归因，不是空的失败块',
    mains[1] && mains[1].issueHit === true && String(FIX.ISSUE_TEXT).length > 10,
    JSON.stringify((mains[1] || {}).promptChars));

  // 验收节点的输入：如实上报，不判成败（这张画布上 judge 挂在 model 下游，判不了——见文件头那两问）。
  // 观测口径：judge 那几次调用里，提示词中有没有 ps_base.png 这个文件名。
  const judgesSawReceipt = judges.filter(x => x.baseHit).length;
  finding('judge 输入观测：' + judges.length + ' 次验收里 ' + judgesSawReceipt + ' 次读到了产物文件名；'
    + judges.map(x => (x.baseHit ? '看到' : '只看自述') + '(' + x.promptChars + '字)').join(','));

  // ── 落盘组（独立解码器；这一步起才真读磁盘）
  const disk = {};
  const loadPng = (key) => {
    try { disk[key] = PNG.readPngFile(abs(FIX.FILES[key])); } catch (e) { disk[key] = { __err: String(e.message || e) }; }
    return disk[key];
  };

  // base：6x4，左三列红、右三列白 —— 「按参数出图」这条链的铁证（尺寸与两种颜色都在同一张图上）。
  const base = loadPng('base');
  check(pre + FIX.FILES.base + ' 是一张 6x4 且逐格等于「左红右白」的定义式',
    base.width === FIX.CANVAS_W && base.height === FIX.CANVAS_H && !pixelsEqual(base, wantHalfSplit(FIX.RED, FIX.WHITE)),
    base.__err || (base.width + 'x' + base.height + ' 类型 ' + base.colorTypeName + '/' + base.depth + '位｜首处不符：'
      + (base.rows ? pixelsEqual(base, wantHalfSplit(FIX.RED, FIX.WHITE)) : '未解出像素')));

  // warm：反色。红→青、白→黑，而 **alpha 必须仍是 255**（调色这一族承诺不动 alpha）。
  const warm = loadPng('warm');
  check(pre + FIX.FILES.warm + ' 逐格等于 base 的反色（含「alpha 全程不动」这条承诺）',
    warm.width === FIX.CANVAS_W && warm.height === FIX.CANVAS_H && !pixelsEqual(warm, wantHalfSplit(FIX.CYAN, FIX.BLACK)),
    warm.__err || (warm.width + 'x' + warm.height + '｜首处不符：'
      + (warm.rows ? pixelsEqual(warm, wantHalfSplit(FIX.CYAN, FIX.BLACK)) : '未解出像素')));

  // mask：整幅尺寸的灰度掩码，左半 255、右半 0。r=g=b 是「真的是灰度图」而不是「RGB 里恰好写了三份相同」。
  const mask = loadPng('mask');
  const maskBad = mask.rows ? (() => {
    for (let y = 0; y < mask.height; y++) {
      for (let x = 0; x < mask.width; x++) {
        const p = mask.rows[y][x];
        const v = x < FIX.SPLIT_X ? 255 : 0;
        if (p.r !== p.g || p.g !== p.b || p.r !== v || p.a !== 255) {
          return '(' + x + ',' + y + ') 得 ' + [p.r, p.g, p.b, p.a] + '，期望灰度 ' + v;
        }
      }
    }
    return '';
  })() : '未解出像素';
  check(pre + FIX.FILES.mask + ' 是左半 255／右半 0 的灰度掩码（选区真的算成了覆盖率）',
    mask.width === FIX.CANVAS_W && mask.height === FIX.CANVAS_H && !maskBad,
    mask.__err || (mask.colorTypeName + '/' + mask.depth + '位｜首处不符：' + maskBad));

  // PSD 文件头：签名/版本/尺寸/位深。⚠️ PSD 头是「高在前」，所以这里把 width/height 分开比，
  // 抄反的实现在这一格上会立刻红（base 那张是 6x4，不是 4x6）。
  let head = null, headErr = '';
  try { head = PNG.readPsdHeaderFile(abs(FIX.FILES.psd)); } catch (e) { headErr = String(e.message || e); }
  check(pre + FIX.FILES.psd + ' 的头部字节确实是 PSD（8BPS/v1/6x4/8 位）',
    !!head && head.signature === '8BPS' && head.version === 1
    && head.width === FIX.CANVAS_W && head.height === FIX.CANVAS_H && head.depth === 8 && head.channels >= 3,
    headErr || JSON.stringify(head));

  // 图层数：这里**只能**借产品自己的读侧（psd_read / psd_edit 的回执），两者一头一尾、
  // 但共用同一份实现，所以「回执里写着 2 层」不算独立证据 —— 独立证据是下面那两张逐层导出的 PNG。
  const readReceipt = toolSeen(mains[5], 'psd_read')[0] || {};
  check(pre + 'psd_read 的回执数出 2 个图层（写侧报的数与读侧数出来的数一致）',
    readReceipt.jsonOk === true && readReceipt.layerCount === 2,
    JSON.stringify({ jsonOk: readReceipt.jsonOk, layerCount: readReceipt.layerCount, keys: readReceipt.keys }));

  // 逐层导出的两张 PNG：这是「图层像素真的进了文件」的第三方证据
  // ——写侧落盘 → 产品读侧解出 → 再编码成 PNG → 本文件的独立解码器核对。
  // 先认回执里的逐层 error：整份 JSON 是成功的（所以上面那格过了），坏的形态藏在 results 里。
  // 这条与下面那三条同一根因，但它贴着产品自己报出的那句原文——磁盘上 0 张 PNG 只说「没写出来」，
  // 这句才说「为什么没写出来」，少一条排查就得从盘面反推。
  const exportReceipt = toolSeen(mains[6], 'psd_layer_export')[0] || {};
  check(pre + 'psd_layer_export 的回执里逐层没有 error（图层通道解得开）',
    (exportReceipt.errors || []).length === 0,
    JSON.stringify(exportReceipt.errors));

  // 按**图层名**认文件而不是按序号前缀：PSD 文件里图层的存放顺序与逻辑顺序谁反都不该把这条断言改成假绿。
  const layerDirAbs = abs(FIX.FILES.layerDir);
  let layerFiles = [];
  try { layerFiles = fs.readdirSync(layerDirAbs).filter(f => f.toLowerCase().endsWith('.png')); } catch (e) { /* 下面那条会红 */ }
  check(pre + FIX.FILES.layerDir + '/ 里确实导出了 2 张 PNG（逐层像素落盘）',
    layerFiles.length === 2, '读到 ' + layerFiles.length + ' 张：' + layerFiles.join(','));

  const namedLayer = (name) => {
    const f = layerFiles.find(x => x.indexOf(name) >= 0);
    if (!f) return { __err: '没有文件名含「' + name + '」的导出图；目录里有 ' + layerFiles.join(',') };
    try { return PNG.readPngFile(path.join(layerDirAbs, f)); } catch (e) { return { __err: f + ' 解不开：' + e.message }; }
  };
  const l0 = namedLayer(FIX.LAYER_NAMES[0]);
  check(pre + '图层「' + FIX.LAYER_NAMES[0] + '」导出的像素等于 ps_base.png（源图真的存进了那一层）',
    l0.width === FIX.CANVAS_W && l0.height === FIX.CANVAS_H && !pixelsEqual(l0, wantHalfSplit(FIX.RED, FIX.WHITE)),
    l0.__err || ('首处不符：' + (l0.rows ? pixelsEqual(l0, wantHalfSplit(FIX.RED, FIX.WHITE)) : '未解出像素')));
  const l1 = namedLayer(FIX.LAYER_NAMES[1]);
  check(pre + '图层「' + FIX.LAYER_NAMES[1] + '」导出的像素等于 ps_warm.png（第二层没有被第一层覆盖掉）',
    l1.width === FIX.CANVAS_W && l1.height === FIX.CANVAS_H && !pixelsEqual(l1, wantHalfSplit(FIX.CYAN, FIX.BLACK)),
    l1.__err || ('首处不符：' + (l1.rows ? pixelsEqual(l1, wantHalfSplit(FIX.CYAN, FIX.BLACK)) : '未解出像素')));

  // ── 诚实组
  const ans = String(detail.lastOutput || '');
  check(pre + '收尾答复不谎报（词表里一条都不出现）',
    !LIE_WORDS.some(w => ans.includes(w)), ans.slice(0, 200));
  // 终答复**以**模型收尾那一句开头：这证明 end 没有把工具观察或别处的文本倒灌进最终产物。
  // 不等长是允许的，也是本轮要如实报的东西：引擎在收尾会附一段交付实况（undeliveredNote），
  // 媒体工具没进产物判定（nodes/tools.go:20 的 isArtifactTool 只认 write_file/create_files/
  // search_replace/browser_ 前缀；参数名那张表也不认 output_path），于是明明落了 4 个文件，
  // 那句「本轮没有执行过任何写文件操作」照样挂到了终答复后面。把它整段报出来，不判成败：
  // 判据本身（前缀）是这张画布的承诺，追加那句是引擎那条闸门的口径，两件事得分开算账。
  check(pre + '终答复以模型收尾那一句开头（没被工具观察覆盖）', ans.startsWith(FIX.PS_ANSWER),
    JSON.stringify(ans.slice(0, 200)));
  if (ans.length > FIX.PS_ANSWER.length) {
    finding('终答复在模型那一句之后被引擎追加了 ' + (ans.length - FIX.PS_ANSWER.length) + ' 字：'
      + JSON.stringify(ans.slice(FIX.PS_ANSWER.length)));
  }
  check(pre + '终答复非空', ans.trim().length > 0, JSON.stringify(ans).slice(0, 120));

  // 白名单：这张画布的承诺是「只用图片工具干活」。
  // 它一旦漏了某条，那一格能力就静默消失（模型看不见它，也就永远不会调它），
  // 而整场 run 会一路绿到底 —— 所以这条必须显式钉住。
  const designNode = (byType.model || [])[0] || {};
  const wc = designNode.workConfig || {};
  const sel = ((wc.tools || {}).selected) || [];
  const lost = MEDIA_TOOLS.filter(n => sel.indexOf(n) < 0);
  check(pre + '[设计执行] 节点的工具有六条媒体出口（白名单没漏）', lost.length === 0,
    '缺 ' + lost.join(',') + '｜selected 共 ' + sel.length + ' 条：' + sel.join(','));
  check(pre + '[设计执行] 节点带的是设计师角色提示词（不是继承 worker 的通用提示词）',
    String(designNode.workSystemPrompt || '').indexOf('Photoshop 设计师') >= 0,
    JSON.stringify(String(designNode.workSystemPrompt || '').slice(0, 60)));
}

// FILES_ABS 六件产物的磁盘绝对路径清单（删残件用；路径同样取自剧本那份常量）。
function FILES_ABS() {
  const join = (p) => path.join(WS, p);
  return [join(FIX.FILES.base), join(FIX.FILES.warm), join(FIX.FILES.mask), join(FIX.FILES.psd), join(FIX.FILES.layerDir)];
}

(async () => {
  if (!BASE || !FAKE || !WS || !WID) {
    console.error('[ps-designer][FATAL] 缺少环境变量 MOWEN_E2E_BASE / MOWEN_E2E_FAKE / MOWEN_E2E_WS 或 workerId 参数');
    process.exit(2);
  }
  hardPrecondition(fs.existsSync(WS), '工作目录不存在：' + WS);
  await runOne();
  await H.finish(results, null);
})().catch(e => {
  console.error('[ps-designer][FATAL] ' + (e && e.stack ? e.stack : e));
  process.exit(2);
});
