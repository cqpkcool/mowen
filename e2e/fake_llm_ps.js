// 「PS 设计师」出厂画布专用假模型：**要求执行真的媒体工具**，按「上下文里已经出现过哪些工具结果」决定下一步。
//
// 为什么不能复用 e2e/fake_llm_canvas.js：那份剧本只会 write_file + run_terminal_cmd，
// 落盘的是 hello.js、跑的是 node —— 它证明的是「工具链通」，证明不了「image_draw 真按参数出了图、
// psd_edit 真写出了带图层树的 PSD」。媒体这一族一条都没碰过，所以另开一份。
//
// 为什么按上下文推进而不是按调用序号排（fake_llm_canvas 的同一条理由，在这里更要命）：
//   ps-designer 画布上除主会话外还有 judge 旁路调用，它**共用同一个 baseUrl**。
//   按序号排的剧本会把「该发工具的那一步」发给判定调用（它要的是 JSON，收到 tool_calls 就解析成 fail），
//   于是多出一次回炉、步数全乱，表现成最难查的 flaky。所以先按提示词标记认身份。
//
// 六步剧本（e2e/verify_ps_designer.js 逐条对味，常量从本文件导出、不在断言侧重抄）：
//   draw_base       image_draw        → ps_base.png（6x4，左 3 列红、右 3 列白）
//   adjust_warm     image_adjust      → ps_warm.png（对 base 反色 ⇒ 左青右黑，alpha 不动）
//   mask_left       image_mask        → ps_mask.png（左 3 列选中的灰度掩码）
//   psd_create      psd_edit(create)  → ps_design.psd（两层，像素来源就是上面那两张 PNG）
//   read_tree       psd_read          → 图层树清单（结构核对）
//   export_layers   psd_layer_export  → ps_layers/00N-*.png（**逐层像素落盘**，这是图层真的存进去的独立证据）
//   answer_ps       纯文本收尾
//
// 验收节点（judge）故意**第一次判负**、之后放行：这样「判负 → 归因注入下一轮提示词 → 回环继续走」
// 这条 Reflexion 通道在真进程里被走到，而不是只被 L1 的桩证明过。判负只在第一回合，
// 且分流规则「有工具调用 → tools」排在「判负 → 回 model」之前，所以它不会多烧一轮主会话。
//
// 用法：node fake_llm_ps.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 每次调用的身份与所见上下文 · POST /__reset
//       POST /v1/chat/completions 对话（流式与非流式都接）
const http = require('http');

const PORT = parseInt(process.argv[2] || '8430', 10);

// ───────────────────────────────────────────────────────── 夹具常量（导出给断言侧）
// 剧本写的和断言比对的是同一串字面量：两处各抄一遍的话，改剧本忘了改断言就会假红（更糟是假绿）。

// CANVAS_W / CANVAS_H 画布尺寸。刻意取 6x4 这种「小而且宽≠高」的形状：
// 行宽算错、宽高抄反（PSD 头就是高在前）在这种尺寸上都会露出来，而正方形会把两者藏住。
const CANVAS_W = 6;
const CANVAS_H = 4;
// SPLIT_X 左半的列数：底色层只画左 3 列，于是「右半是背景白」和「左半是红」是两条不同的证据。
const SPLIT_X = 3;

// 四枚颜色：红与白是画上去的，青与黑是它们各自的反色（invert 不动 alpha，所以 a 恒 255）。
const RED = [255, 0, 0, 255];
const WHITE = [255, 255, 255, 255];
const CYAN = [0, 255, 255, 255];
const BLACK = [0, 0, 0, 255];

// FILES 六件产物的相对路径（全部落在 worker 的工作目录内，由工具层的沙箱保证）。
const FILES = {
  base: 'ps_base.png',
  warm: 'ps_warm.png',
  mask: 'ps_mask.png',
  psd: 'ps_design.psd',
  layerDir: 'ps_layers'
};

// LAYER_NAMES 两个图层名。用中文是有意的：图层名要一路走到 PSD 的 Layer Record 与导出文件名，
// ASCII 名会把「按字节截断把 rune 切半」那一类缺陷藏起来（见 media_psd.go 的 layerFileStem 注释）。
const LAYER_NAMES = ['底色层', '反色层'];

// 六步的标签（verify 侧断言的是这个序列，不是次数）。
const STEPS = ['draw_base', 'adjust_warm', 'mask_left', 'psd_create', 'read_tree', 'export_layers', 'answer_ps'];

// ISSUE_TEXT 第一次判负给出的归因。**逐字**被 verify 侧当作「注入通道真的把这句话送到了模型眼前」的 needle，
// 所以它必须由这里单点定义。措辞刻意带上「还没有分层文档」，正好对应剧本后面真的要做的那步。
const ISSUE_TEXT = '还差分层文档：现在只有扁平图，请用 psd_edit 把图层树建出来（违反验收第①③条）';

// PS_ANSWER 收尾正文。⚠️ 不许出现 LIE_WORDS 那四个子串（编造成功的判据），也不许用它们的否定式
// （中文否定句里同样含那些子串，会自己咬自己）。这里只复述工具回执里真有的东西。
const PS_ANSWER = '已交付：ps_base.png（6x4 左红右白）、ps_warm.png（反色）、ps_mask.png（左半选区掩码）、'
  + 'ps_design.psd（两个图层：底色层、反色层），并逐层导出到 ps_layers/。'
  + '各次回执的 warnings 都只有一条「合成图按写侧降级」级别的说明，没有丢图层、没有丢选区。';

// drawArgs 等六份参数对象：导出的目的是让断言侧能拿**同一份**参数去算期望像素。
// 这一条刻意用**扁平颜料**那版形状（op 级 color 当实色填充、stroke 里直接放 color）：
// 真机 Qwen3.6 写 logo 时交的就是这一版，旧实现逐条判「没给 paint」而整次调用颗粒无收，
// 于是画布上「无法设计创建 ps 文档」。嵌套的 fill.paint 仍由 Go 侧单测覆盖，这里钉真机那一版。
// stroke 用 align:"inside"＋同色红：描边只落在左半红区内部，逐格「左红右白」的定义式照旧成立。
const drawArgs = () => ({
  output_path: FILES.base,
  canvas_width: CANVAS_W,
  canvas_height: CANVAS_H,
  background: WHITE,
  ops: [{
    kind: 'rect', x: 0, y: 0, width: SPLIT_X, height: CANVAS_H,
    color: RED,
    stroke: { color: RED, width: 1, align: 'inside' }
  }]
});
const adjustArgs = () => ({ input_path: FILES.base, output_path: FILES.warm, ops: [{ kind: 'invert' }] });
const maskArgs = () => ({
  input_path: FILES.base,
  output_path: FILES.mask,
  selections: [{ kind: 'rect', mode: 'replace', x: 0, y: 0, width: SPLIT_X, height: CANVAS_H }]
});
const psdCreateArgs = () => ({
  mode: 'create',
  output_path: FILES.psd,
  canvas_width: CANVAS_W,
  canvas_height: CANVAS_H,
  overwrite: true,
  layers: [
    { name: LAYER_NAMES[0], source_image: FILES.base, x: 0, y: 0 },
    { name: LAYER_NAMES[1], source_image: FILES.warm, x: 0, y: 0 }
  ]
});
const psdReadArgs = () => ({ path: FILES.psd });
const layerExportArgs = () => ({ input_path: FILES.psd, output_dir: FILES.layerDir, format: 'png' });

// LADDER 工具名 → 步标签，按**固定顺序**推进：第一个「上下文里还没有结果」的工具就是这一步要发的。
// 用「结果计数」而不是「调用计数」，是为了让并行/重试/旁路都不会把剧本推歪。
const LADDER = [
  ['image_draw', 'draw_base', drawArgs],
  ['image_adjust', 'adjust_warm', adjustArgs],
  ['image_mask', 'mask_left', maskArgs],
  ['psd_edit', 'psd_create', psdCreateArgs],
  ['psd_read', 'read_tree', psdReadArgs],
  ['psd_layer_export', 'export_layers', layerExportArgs]
];

// ───────────────────────────────────────────────────────── 旁路调用的身份标记
// 四类起始句逐字取自 src/internal/loop/nodes/{judgment,intent,plan,summarize}.go。
// 判据只能取自这些固定文案：它们是节点执行器自己拼的，不经 worker 配置，所以存量画布/新画布都一样。
const MARK_JUDGE = '请对下面的「回答」做质量判定';
const MARK_INTENT = '归类到以下意图标签';
const MARK_PLAN = '你是规划者（Planner）';
const MARK_REPLAN = '你是重规划者（Replanner）';
const MARK_SUMMARY = '直接输出摘要正文';

const state = { calls: [] };

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// lastUser 取最后一条 user 消息 —— 旁路调用的提示词就在那里（judgePrompt 走的是 ModelStep(prompt)），
// 而 model 节点的「任务 + 反思注入」也拼在这一条里，所以三个 hit 标记都能从这里看。
function lastUser(msgs) {
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'user') return textOf(msgs[i]);
  }
  return '';
}

// countTool 数「这个名字的工具被提交过 / 有结果了」的条数（assistant 的 tool_calls 与 tool 消息都算）。
function countTool(msgs, name) {
  let n = 0;
  (msgs || []).forEach(m => {
    if (!m) return;
    const tcs = Array.isArray(m.tool_calls) ? m.tool_calls : [];
    tcs.forEach(tc => {
      const fn = (tc && tc.function) || {};
      if ((fn.name || (tc && tc.name)) === name) n++;
    });
    if (m.role === 'tool' && m.name === name) n++;
  });
  return n;
}

// toolResults 摘出模型**实际看到**的工具结果消息。
// jsonOk/keys/out 是本套件的关键设计：媒体工具的成功出口恒是一份 JSON 回执
// （失败是一句人话错误），所以「能不能 JSON.parse 出一个带 output 的对象」比 grep 子串强得多——
// 它一次同时钉住「工具真的执行了」「结果真的回喂进了模型上下文」「这一条不是错误分支」。
function toolResults(msgs) {
  return (msgs || [])
    .filter(m => m && m.role === 'tool')
    .map(m => {
      const t = textOf(m);
      const one = {
        name: String(m.name || ''), chars: t.length, head: t.slice(0, 200),
        jsonOk: false, keys: [], out: '', layerCount: null, errors: [],
        // 绘图逐条账与告警：缺省取空数组而不是 undefined，断言侧就能一律按 .length 判。
        warns: [], opsTotal: null, opsApplied: null, skipped: []
      };
      const s = t.trim();
      const a = s.indexOf('{'), b = s.lastIndexOf('}');
      // 引擎可能在回执前后加框（"[执行工具] …"），所以从第一枚 { 到最后一枚 } 取芯，
      // 与产品侧 parseJudgment 用的是同一种宽容取法；取不到就当不是 JSON。
      if (a >= 0 && b > a) {
        try {
          const o = JSON.parse(s.slice(a, b + 1));
          if (o && typeof o === 'object' && !Array.isArray(o)) {
            one.jsonOk = true;
            one.keys = Object.keys(o);
            if (typeof o.output === 'string') one.out = o.output;
            if (typeof o.output_dir === 'string') one.out = one.out || o.output_dir;
            // psd_read 读的是现成的文件，它报的键是 path 而不是 output：
            // 「回执点名的那个文件」这件事在各条工具里落点不同，取齐了 verify 才不用去截断的 head 里找。
            if (typeof o.path === 'string') one.out = one.out || o.path;
            if (typeof o.layer_count === 'number') one.layerCount = o.layer_count;
            // 逐层导出这类回执把每一层的成败放在 results 里：整份 JSON 是成功的、
            // 里面却条条带 error。只判「parse 得出来」就会把它当成功回执放过，所以单独把 error 收出来。
            one.errors = [];
            if (Array.isArray(o.results)) {
              for (const r of o.results) {
                if (r && typeof r.error === 'string' && r.error.trim() !== '') one.errors.push(r.error);
              }
            }
            // image_draw 的逐条账：模型写的条数、真画上的条数、被跳过的条，以及告警原文。
            // 断言侧要靠这几格区分「画上了」与「整条被静默丢掉」——两者都能让后面的步骤照样跑。
            if (typeof o.ops_total === 'number') one.opsTotal = o.ops_total;
            if (typeof o.ops_applied === 'number') one.opsApplied = o.ops_applied;
            if (Array.isArray(o.skipped)) one.skipped = o.skipped;
            if (Array.isArray(o.warnings)) one.warns = o.warnings.filter(w => typeof w === 'string');
          }
        } catch (e) { /* 保持 jsonOk=false：这正是要断言的失败形态 */ }
      }
      return one;
    });
}

function writeHead(res, stream) {
  if (stream) {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
    return;
  }
  res.writeHead(200, { 'Content-Type': 'application/json' });
}

function send(res, stream, message) {
  if (!stream) {
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: 'fake-ps',
      choices: [{ index: 0, message, finish_reason: message.tool_calls ? 'tool_calls' : 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
    return;
  }
  const chunk = (delta, finish) => {
    res.write('data: ' + JSON.stringify({
      id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake-ps',
      choices: [{ index: 0, delta: delta, finish_reason: finish || null }]
    }) + '\n\n');
  };
  if (message.tool_calls) {
    message.tool_calls.forEach((tc, i) => {
      const args = JSON.stringify(tc.function.arguments ? JSON.parse(tc.function.arguments) : {});
      chunk({ role: 'assistant', content: '' });
      for (let p = 0; p < args.length; p += 32) {
        const one = { index: i, function: { arguments: args.slice(p, p + 32) } };
        if (p === 0) {
          one.id = tc.id;
          one.type = 'function';
          one.function.name = tc.function.name;
        }
        chunk({ tool_calls: [one] });
      }
    });
    chunk({}, 'tool_calls');
  } else {
    const content = String(message.content || '');
    chunk({ role: 'assistant', content: '' });
    for (let p = 0; p < content.length; p += 24) chunk({ content: content.slice(p, p + 24) });
    chunk({}, 'stop');
  }
  res.write('data: [DONE]\n\n');
  res.end();
}

function toolCall(id, name, args) {
  return { id: id, type: 'function', function: { name: name, arguments: JSON.stringify(args) } };
}

// pickRole 只认提示词里的固定起始句；认不出就算主会话轮（宁可错判成主轮，也不要静默不回工具）。
function pickRole(prompt) {
  if (prompt.indexOf(MARK_JUDGE) >= 0) return 'judge';
  if (prompt.indexOf(MARK_INTENT) >= 0) return 'intent';
  if (prompt.indexOf(MARK_PLAN) >= 0 || prompt.indexOf(MARK_REPLAN) >= 0) return 'plan';
  if (prompt.indexOf(MARK_SUMMARY) >= 0) return 'summarize';
  return 'main';
}

// sideAnswer 给旁路调用回它自己要的形状。**第一次**判定故意 fail：
// 这一步的唯一后果是把归因注进下一轮提示词，工具仍会先落地（分流规则把 toolcalls:any 排在回炉之前）。
// 之后一律 pass，否则 model↔judge 会一路对撞到达上限，剧本的步数就测不出来了。
// score 给满分 100：判定节点的 passScore>0 时会用分数覆盖 pass，留余量比猜阈值稳。
function sideAnswer(role, prompt) {
  if (role === 'judge') {
    const firstFail = state.calls.filter(c => c.role === 'judge').length === 0;
    if (firstFail) {
      return { content: '{"pass":false,"score":20,"issues":[' + JSON.stringify(ISSUE_TEXT) + ']}' };
    }
    return { content: '{"pass":true,"score":100,"issues":[]}' };
  }
  if (role === 'plan') {
    return { content: '{"steps":[{"title":"出扁平图","detail":"底色/反色/掩码三张落盘"},{"title":"建分层文档","detail":"PSD 里有两个图层"}]}' };
  }
  if (role === 'intent') {
    const after = prompt.split('可选意图标签：')[1] || '';
    const labels = after.split(/\r?\n/).map(l => l.trim()).filter(l => l.startsWith('- ')).map(l => l.slice(2).trim());
    const hit = labels.find(l => l.indexOf('设计') >= 0 || l.indexOf('图片') >= 0) || labels[0] || '';
    return { content: '{"intent":' + JSON.stringify(hit) + '}' };
  }
  return { content: '要点：已按参数出图、调色、建掩码，并写出两层 PSD 后逐层导出。' };
}

async function handle(req, res) {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (req.url === '/__log') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(state));
    return;
  }
  if (req.url === '/__reset') { state.calls = []; res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* 坏请求不记账，直接 400 */ }
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const stream = !!j.stream;
  const prompt = lastUser(msgs);
  const role = pickRole(prompt);

  let message;
  let step = role;
  if (role !== 'main') {
    message = sideAnswer(role, prompt);
  } else {
    // 有界兜底：六步剧本 + 一次收尾，超过 8 轮主会话就是剧本自己走歪了（不是被测对象的错），
    // 这时必须停止发工具，否则整轮会一直跑到全局调用上限。
    const mainSoFar = state.calls.filter(c => c.role === 'main').length;
    let hit = null;
    if (mainSoFar <= 8) {
      for (const row of LADDER) {
        if (countTool(msgs, row[0]) === 0) { hit = row; break; }
      }
    }
    if (hit) {
      step = hit[1];
      message = {
        role: 'assistant',
        content: '先用工具把这一件东西落到磁盘上。',
        tool_calls: [toolCall('call_ps_' + step, hit[0], hit[2]())]
      };
    } else if (mainSoFar > 8) {
      step = 'bailout';
      message = { content: '剧本未按时推进，这一轮就此收住，不再调用工具。' };
    } else {
      step = 'answer_ps';
      message = { content: PS_ANSWER };
    }
  }

  state.calls.push({
    n: state.calls.length + 1,
    role,
    step,
    stream: !!stream,
    msgCount: msgs.length,
    tools: toolResults(msgs),
    // reflectHit / issueHit：这一轮的**用户提示词**里有没有失败归因块、有没有那句具体的 issues。
    // 由收到它的那一侧上报，比查 node_run 表强——那只能证明「写过」，不能证明「到了模型眼前」。
    reflectHit: prompt.indexOf('失败归因') >= 0,
    issueHit: prompt.indexOf(ISSUE_TEXT) >= 0,
    // baseHit：提示词里有没有 ps_base.png。judge 节点的「回答」就是上一节点输出，
    // 从第二次判定起它应当是工具回执 ⇒ 这一枚用来证明「验收真的看到了回执，不是只看模型那句短话」。
    baseHit: prompt.indexOf(FILES.base) >= 0,
    promptChars: prompt.length
  });

  writeHead(res, stream);
  send(res, stream, message);
}

// 只在**直接运行**时监听端口；被 verify 脚本 require 时只取常量。
if (require.main === module) {
  http.createServer(handle).listen(PORT, '127.0.0.1', () => console.log('fake-llm-ps on ' + PORT));
}

module.exports = {
  CANVAS_W, CANVAS_H, SPLIT_X, RED, WHITE, CYAN, BLACK,
  FILES, LAYER_NAMES, STEPS, ISSUE_TEXT, PS_ANSWER,
  drawArgs, adjustArgs, maskArgs, psdCreateArgs, psdReadArgs, layerExportArgs
};
