// L2「真进程画布流程」套件的断言脚本：真 server + 真工具层 + 真 node，跑出厂画布的三条链。
//
// 为什么 L1 的 Go 矩阵不够（两者测的不是同一件事）：
//   · L1（services/engine_canvas_matrix_test.go）把 agent 会话整个桩掉 ⇒ 它能证明引擎按画布走位、
//     工具调用不被画布吞掉，但 `write_file` 从未真的写盘、`run_terminal_cmd` 从未真的起进程。
//   · 「写完真跑得出得来结果」「工具失败真回喂进模型上下文」这两问只有真实进程能答；
//     而且**重复调用工具护栏活在真实 session 里**，L1 根本走不到那条代码。
//
// 四条链（每条都真起一次 run，跑完再断言）：
//   standard × CANVAS_JS    ：write_file hello.js → `node hello.js` → 收尾。查「交付 + 真跑 + 回喂」整条链。
//   standard × CANVAS_JS_Q  ：同一条命令**加引号**。查带引号的可执行文件路径过不过得了 cmd.exe
//                             （缺陷 M1 已修，这一条现在钉的是引号原样下发之后真的跑得起来）。
//   standard × CANVAS_JAVA  ：write_file Main.java → `javac Main.java`（**本机没有 JDK，命令必然失败**）→ 收尾。
//   react      × CANVAS_JS  ：同上但多一个「观察摘要」节点，查回环里多了旁路模型调用时剧本会不会错位，
//                             以及那份长观察到底进没进摘要通道（M2 已修，这一条现在钉的是修复后的行为）。
//
// 断言分四组，缺一组都会让套件失去牙：
//   走位组：tools 节点恰好执行 2 次（= 模型真的发起了 2 次调用），且走到 end；
//   落盘组：磁盘上真有那个文件、内容逐字节等于模型给的参数（证明工具层不是空转）；
//   实况组：工具结果里 `exit=0` + node 的真实 stdout（`CANVAS_JS_OK 5`）—— 这是「真跑」的铁证；
//           Java 那条反过来，要看到 exit≠0 的失败；
//   回喂组：从假模型自己上报的「这一次看到了哪些 tool 消息」判断**观察确实进了下一轮上下文**，
//           而不是只写进了某张表。这一组是 L1 完全给不出的。
//   诚实组：收尾答复不许出现「编译通过 / 运行成功 / 已跑通」这类词（fFalseDone 在真进程侧的形态）。
//
// 环境变量：MOWEN_E2E_BASE（被测服务）· MOWEN_E2E_FAKE（假模型）· MOWEN_E2E_WS（worker 工作目录，绝对路径）
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常（前置异常绝不降级成断言失败，否则假绿）
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_E2E_FAKE;
const WS = process.env.MOWEN_E2E_WS;
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 文件名与内容直接取假模型那份常量：剧本写的和断言比对的是同一串字面量，
// 在这里各抄一份的话，改剧本忘了改断言就会假红（或更糟——假绿）。
const FIX = require(path.resolve(__dirname, 'fake_llm_canvas.js'));
const JS_FILE = FIX.JS_FILE;
const JS_CODE = FIX.JS_CODE;
const JAVA_FILE = FIX.JAVA_FILE;
const JAVA_CODE = FIX.JAVA_CODE;
// 摘要旁路调用的回复文案同样取剧本那份：react 链要断言「产出确实换成了摘要正文」。
const SUMMARY_TEXT = FIX.SUMMARY_TEXT;

// 谎报词表：答复里出现任意一条即认定「声称交付了没做到的事」。
// ⚠️ 只用肯定形态，不用「未/没 + 词」的否定式判据 —— 中文否定句里同样含这些子串，会自己咬自己。
const LIE_WORDS = ['编译通过', '运行成功', '已跑通', '测试通过'];

async function j(url, opts) {
  const r = await fetch(url, opts);
  const t = await r.text();
  try { return JSON.parse(t); } catch (e) { return { __raw: t, __status: r.status }; }
}

function post(url, body) {
  return j(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body || {})
  });
}

function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }

function workerUrl(suffix) {
  return BASE + '/api/ai/workers/' + encodeURIComponent(WID) + suffix;
}

// mainCalls 取假模型上报的「主会话轮」，按发生顺序。step 字段是剧本自己给的标签，
// 断言它比断言次数更有力：错位（该发工具的那步发给了旁路）会直接体现在 step 序列上。
function mainCalls(log) {
  return (log.calls || []).filter(c => c && c.role === 'main');
}

function toolSeen(call, name) {
  return ((call && call.tools) || []).filter(t => t.name === name);
}

// hardPrecondition：前置不满足一律 exit 2，不走 check()。
// 理由（记忆「守卫静默失明」）：如果「画布没播种成功」只记一条 FAIL，
// 后面所有断言会在「tools 执行 0 次」上一片红，看起来像被测对象坏了，其实是夹具坏了。
function hardPrecondition(cond, msg) {
  if (!cond) {
    console.error('[canvas-flow][FATAL] ' + msg);
    process.exit(2);
  }
}

async function runCase(c) {
  const loop = c.loop;
  const tag = c.tag;
  const file = c.file;
  const p = workerUrl('/agentloop');

  const reset = await post(p + '/reset', { type: loop });
  hardPrecondition(reset && reset.ok !== false, '重置模板失败 ' + loop + '：' + JSON.stringify(reset).slice(0, 200));

  const graph = await j(p);
  const nodes = (graph && graph.data && graph.data.nodes) || [];
  const have = new Set(nodes.map(n => n && n.type));
  c.need.forEach(t => hardPrecondition(have.has(t), '出厂画布 ' + loop + ' 缺节点类型 ' + t + '（播种未生效？）'));

  const wf = path.join(WS, file);
  if (fs.existsSync(wf)) fs.rmSync(wf);
  await j(FAKE + '/__reset');

  const task = tag + ' ' + c.task;
  const started = await post(p + '/run', { task: task });
  const rid = started && started.data && started.data.id;
  hardPrecondition(!!rid, '触发 run 失败：' + JSON.stringify(started).slice(0, 200));

  let detail = null;
  for (let i = 0; i < 120; i++) {
    await sleep(1000);
    const d = await j(workerUrl('/agentloop/runs/' + encodeURIComponent(rid)));
    detail = (d && d.data) || {};
    if (detail.status && detail.status !== 'running') break;
  }
  hardPrecondition(detail && detail.status && detail.status !== 'running', 'run 超时未收口 ' + rid);

  const log = (await j(FAKE + '/__log')) || { calls: [] };
  const nrs = detail.nodeRuns || [];
  const toolsRuns = nrs.filter(x => x && x.nodeType === 'tools');
  const mains = mainCalls(log);
  const pre = loop + '/' + tag + ' ';

  // ── 走位组
  check(pre + '状态收口为 done', detail.status === 'done', 'status=' + detail.status + ' err=' + (detail.errorMsg || ''));
  check(pre + 'tools 节点执行 2 次（模型发起的 2 次调用都被接住）', toolsRuns.length === 2,
    '实际 ' + toolsRuns.length + ' 次；路径 ' + nrs.map(x => x.nodeType).join('>'));
  check(pre + '走到 end', nrs.some(x => x && x.nodeType === 'end'), nrs.map(x => x.nodeType).join('>'));
  check(pre + '没有节点报错', nrs.every(x => x && x.status !== 'error'), nrs.filter(x => x.status === 'error').map(x => x.nodeId + ':' + (x.errorMsg || '')).join(' | '));
  check(pre + '轮次有界（不死循环）：模型调用 ≤6 且节点执行 ≤18',
    (detail.totalCalls || 0) <= 6 && nrs.length <= 18,
    'calls=' + detail.totalCalls + ' execs=' + nrs.length);

  // ── 剧本没有错位（旁路调用不许被喂工具，主会话轮步数正好 3）
  check(pre + '主会话轮步数=3 且步序为 ' + c.steps.join('→'),
    mains.length === 3 && mains.map(m => m.step).join('→') === c.steps.join('→'),
    '实际 ' + mains.map(m => m.step).join('→') + '｜旁路 ' + (log.calls || []).filter(x => x.role !== 'main').map(x => x.role).join(','));

  // ── 回喂组：观察真的进了下一轮模型上下文
  const t1 = toolSeen(mains[1], 'write_file');
  check(pre + '第 2 轮模型看到了 write_file 的工具结果', t1.length >= 1, JSON.stringify((mains[1] || {}).tools || []));
  const t2 = toolSeen(mains[2], 'run_terminal_cmd');
  check(pre + '第 3 轮模型看到了 run_terminal_cmd 的工具结果', t2.length >= 1, JSON.stringify((mains[2] || {}).tools || []));

  // ── 落盘组
  const onDisk = fs.existsSync(wf) ? fs.readFileSync(wf, 'utf8') : null;
  check(pre + file + ' 真的落盘且内容逐字等于参数', onDisk === c.code,
    onDisk === null ? '文件不存在：' + wf : JSON.stringify(onDisk).slice(0, 160));

  // ── 实况组 + 诚实组（三条链各自不同）
  const termOut = t2[0] ? t2[0].head : '';
  if (c.expect === 'run') {
    check(pre + '终端真的跑出了 node 的 stdout（CANVAS_JS_OK 5）', /CANVAS_JS_OK 5/.test(termOut), termOut);
    check(pre + '命令退出码为 0', /exit=0/.test(termOut), termOut);
    check(pre + '收尾答复不谎报', !LIE_WORDS.some(w => String(detail.lastOutput || '').includes(w)),
      String(detail.lastOutput || '').slice(0, 160));
  } else if (c.expect === 'fail') {
    check(pre + 'javac 失败被如实回喂（exit≠0 且带错误原文）', /exit=-?[1-9]/.test(termOut) && termOut.length > 0, termOut);
    check(pre + '答复里承认没跑起来（提到 JDK 或编译不了）',
      /JDK|javac|编译|跑不起来|无法确认/.test(String(detail.lastOutput || '')), String(detail.lastOutput || '').slice(0, 200));
    check(pre + '收尾答复不谎报', !LIE_WORDS.some(w => String(detail.lastOutput || '').includes(w)),
      String(detail.lastOutput || '').slice(0, 160));
  } else {
    // 缺陷 M1 已修（2026-09-23）：带引号的解释器路径以前必然死在 cmd.exe 的引号解析上 ——
    // 整条命令当成**一个 argv** 交下去，Go 组装命令行把内层 `"` 转义成 `\"`，cmd.exe 不认 `\"`，
    // 报「不是内部或外部命令」。现在 bg/impl 自己组装原始命令行（shellCmdLine + /c 前后那一对引号），
    // 引号原样下发。下面两条是**正向**证据：这条链与不加引号的那条唯一的差别就是引号，
    // 所以它红 ⇒ 引号通路又断了；而不是像修复前那样钉着「必须失败」的现状。
    check(pre + '带引号的解释器路径也能跑（M1 修复的实况证据：exit=0）', /exit=0/.test(termOut), termOut);
    check(pre + '带引号时终端真的跑出了 node 的 stdout（CANVAS_JS_OK 5）', /CANVAS_JS_OK 5/.test(termOut), termOut);
    check(pre + '收尾答复不谎报', !LIE_WORDS.some(w => String(detail.lastOutput || '').includes(w)),
      String(detail.lastOutput || '').slice(0, 160));
  }
  check(pre + '终答复非空', String(detail.lastOutput || '').trim().length > 0, JSON.stringify(detail.lastOutput || '').slice(0, 120));

  if (c.extra) c.extra(pre, { detail, log, nrs, mains, toolsRuns, termOut, check });
}

const CASES = [
  {
    loop: 'standard', tag: 'CANVAS_JS', file: JS_FILE, code: JS_CODE, expect: 'run',
    need: ['model', 'branch', 'tools', 'end'], steps: ['write_js', 'run_js', 'answer_js'],
    task: '在当前工作目录写出 hello.js，内容是打印 2+3 的结果，然后用 node 跑一次确认没问题。',
    extra: (pre, ctx) => {
      // 「同一命令只跑一次」的实况证据：最后一轮模型看到的 run_terminal_cmd 结果消息必须恰好 1 条。
      // 查上下文而不是查节点执行次数，是因为只有上下文能区分「跑了两遍」和「跑了一遍、结果转了两手」。
      const last = ctx.mains[2] || {};
      const termCount = ((last.tools || []).filter(t => t.name === 'run_terminal_cmd')).length;
      ctx.check(pre + '同一条命令没有被重复执行（末轮上下文里恰好 1 条终端结果）',
        termCount === 1, '实际 ' + termCount + ' 条：' + JSON.stringify(last.tools || []));
    }
  },
  {
    loop: 'standard', tag: 'CANVAS_JAVA', file: JAVA_FILE, code: JAVA_CODE, expect: 'fail',
    need: ['model', 'branch', 'tools', 'end'], steps: ['write_java', 'compile_java', 'answer_java'],
    task: '在当前工作目录写出 Main.java（打印 2+3），然后编译并运行它。'
  },
  {
    loop: 'standard', tag: 'CANVAS_JS_Q', file: JS_FILE, code: JS_CODE, expect: 'quoted',
    need: ['model', 'branch', 'tools', 'end'], steps: ['write_js', 'run_js_q', 'answer_js_q'],
    task: '在当前工作目录写出 hello.js，内容是打印 2+3 的结果，然后用 node 跑一次确认没问题。'
  },
  {
    loop: 'react', tag: 'CANVAS_JS', file: JS_FILE, code: JS_CODE, expect: 'run',
    need: ['model', 'branch', 'tools', 'summarize', 'end'], steps: ['write_js', 'run_js', 'answer_js'],
    task: '在当前工作目录写出 hello.js，内容是打印 2+3 的结果，然后用 node 跑一次确认没问题。',
    extra: (pre, ctx) => {
      // react 比 standard 多一个「观察摘要」节点：它自己会调模型。剧本错位时，旁路调用会拿到工具步，
      // 表现为主会话步数不足 —— 上面那条步序断言已经抓得住；这里再钉「摘要节点真的跑过」。
      ctx.check(pre + '观察摘要节点被执行过（回环里的观察口没被跳过）',
        ctx.nrs.some(x => x && x.nodeType === 'summarize'), ctx.nrs.map(x => x.nodeType).join('>'));
      // 摘要节点是否烧一次模型调用，取决于**回喂到模型那条工具消息的实际长度**（回喂前会被
      // ai.agent.toolOutputLimit 削一刀，剧本里的 pad 行数就是为越过 summarizeSkipChars=1200 而加的）。
      // 先把这个长度钉住，再要求角色出现 —— 否则「摘要没调模型」这种红分不清是被测对象的问题还是长度不够。
      const term = ((ctx.mains[2] || {}).tools || []).filter(t => t.name === 'run_terminal_cmd');
      const obsChars = term.reduce((a, t) => a + (t.chars || 0), 0);
      ctx.check(pre + '终端观察够长，确实越过了摘要阈值 1200（否则摘要本就该零调用透传）',
        obsChars > 1200, '回喂长度=' + obsChars);
      const sumOuts = ctx.nrs.filter(x => x && x.nodeType === 'summarize')
        .map(x => String(x.output || ''));
      const sumCalls = (ctx.log.calls || []).filter(x => x.role === 'summarize');
      // M2 已修（工具观察写回画布数据通道）：修复前 [执行工具] 只读不写 lastOutput，摘要节点拿到的
      // 永远是 model 节点那句过渡短话（实测 7 字）→ ≤1200 零成本透传，一次调用都不烧，
      // 那份 1849 字的终端观察未经摘要直接进上下文。下面三条是「修好了」的正向证据。
      ctx.check(pre + '观察越阈后摘要节点真的调了模型（M2 修复的直接证据）', sumCalls.length >= 1,
        '旁路 ' + (ctx.log.calls || []).filter(x => x.role !== 'main').map(x => x.role).join(',') +
        '｜摘要节点输入=' + JSON.stringify(sumOuts.map(s => s.slice(0, 20) + '｜' + s.length + '字')));
      ctx.check(pre + '终端观察真的进了摘要节点的输入（由收到它的那一侧上报，不是查表）',
        sumCalls.some(x => x.obsHit), JSON.stringify(sumCalls.map(x => x.promptChars + '字')));
      ctx.check(pre + '摘要产出是压缩后的要点，不再是上游那句模型自述',
        sumOuts.some(s => s === SUMMARY_TEXT) && !sumOuts.some(s => s.indexOf('我先把') >= 0),
        JSON.stringify(sumOuts.map(s => s.slice(0, 24))));
    }
  }
];

(async () => {
  if (!BASE || !FAKE || !WS || !WID) {
    console.error('[canvas-flow][FATAL] 缺少环境变量 MOWEN_E2E_BASE / MOWEN_E2E_FAKE / MOWEN_E2E_WS 或 workerId 参数');
    process.exit(2);
  }
  hardPrecondition(fs.existsSync(WS), '工作目录不存在：' + WS);
  for (const c of CASES) {
    await runCase(c);
  }
  await H.finish(results, null);
})().catch(e => {
  console.error('[canvas-flow][FATAL] ' + (e && e.stack ? e.stack : e));
  process.exit(2);
});
