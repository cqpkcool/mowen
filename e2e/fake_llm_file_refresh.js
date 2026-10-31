// 「dock 文件面板自动追平工具写盘」套件专用假模型（真流式 SSE，含 tool_calls 增量）。
//
// 为什么单独一份：本套件要的是**两条互不相干的写盘路各来一次**，而且两条都得真的落盘。
// fake_llm_steps.js 只走 shell 那一条（它测的是影子 git 快照），fake_llm_canvas.js 走的是
// 「写完真跑 node」那条链，都不合用。
//
// 剧本（e2e/verify_file_tree_refresh.js 逐条对味）。每条一个任务前缀，files 按顺序写：
//   FT_R1：write_file written-by-tool.txt → run_terminal_cmd `echo …>written-by-shell.txt` → 纯文本收尾
//   FT_R2：write_file written-while-collapsed.txt → 纯文本收尾（这一轮面板是收着的）
//   FT_R3：两枚 write_file，**不等** → 量「两次工具收尾落进同一个合并窗」
//   FT_R4：一枚 write_file，**不等** → 这一轮的 /files 请求被 verify 掐掉，量「刷新失败不许把树清空」
//
// 为什么 R1 两条写盘路都要，一条不行：这一族的裁定是「刷新**不按工具名过滤**」。只发 write_file 的话，
// 「前端照 Go 那份 isArtifactTool 名单判一遍」这种实现照样全绿；shell 重定向那一枚名字上根本
// 看不出会写盘，它也能让树追平，才证明过滤真的没做。
//
// 为什么按「上下文里有没有出现过那条写盘」推进，而不是按调用序号排（fake_llm_canvas 同一条理由）：
// 出厂画布除主会话外还可能插入别的旁路模型调用，它们共用同一个 baseUrl，按序号排的剧本会把
// 「该发工具的那一步」发给旁路调用，表现成「芯片有时候不出来」那种最难查的 flaky。
// 按**文件名**判还有个好处：每轮各认各的文件，任何一轮都不必重置状态。
//
// 用法：node fake_llm_file_refresh.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取每步选择 · POST /v1/chat/completions 对话
const http = require('http');

const PORT = parseInt(process.argv[2] || '8462', 10);

// 探针文件名 = 剧本要写的，也是 verify 侧要等的。只在这里写一遍（两处各抄一遍迟早漂移）。
const BY_TOOL = 'written-by-tool.txt';
const BY_SHELL = 'written-by-shell.txt';
const BY_COLLAPSED = 'written-while-collapsed.txt';
const BY_FAST_A = 'written-fast-a.txt';
const BY_FAST_B = 'written-fast-b.txt';
const BY_BLANK = 'written-while-files-broken.txt';

const STEPS = [
  // R1 慢、两枚，且第二枚走 shell：一次工具收尾对应一枚探针文件，「write_file 那枚自己长出来」
  // 与「shell 那枚也自己长出来」才量得出先后（F3 还要求第一枚出现在本轮收尾**之前**）。
  { tag: 'FT_R1', fast: false, files: [{ f: BY_TOOL }, { f: BY_SHELL, shell: true }] },
  // R2 只写一枚：面板收着跑一整轮，「一条 /files 都不发」的期望值才是零，不用跟着工具数算两遍。
  { tag: 'FT_R2', fast: false, files: [{ f: BY_COLLAPSED }] },
  // R3 两枚且不等：两次收尾落进同一个合并窗 ⇒ 该刷一趟。去掉合并就是两趟，才数得出来。
  { tag: 'FT_R3', fast: true, files: [{ f: BY_FAST_A }, { f: BY_FAST_B }] },
  // R4 一枚且不等：这一轮的 /files 被 verify 掐掉，量的是「刷新失败时树原样留着」，不看落盘。
  { tag: 'FT_R4', fast: true, files: [{ f: BY_BLANK }] },
];

// 每步固定等待（只有慢轮用）。它同时管两件事——
//   1) 让 tool_end 帧之间跨过前端那 800ms 合并窗，于是「两次工具收尾刷两趟」是可观测的；
//   2) 给 verify 留出「轮次进行中就来读树」的窗口，否则测的是轮末重绘而不是自动追平。
// 快轮（fast:true）拿它反过来用：两次收尾挤进同一个窗口，合并才成为可数的事。
const STEP_DELAY_MS = parseInt(process.env.MOWEN_FAKE_FR_DELAY || '1200', 10);

const state = { steps: [] };

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map((p) => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

function lastUser(msgs) {
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'user') return textOf(msgs[i]);
  }
  return '';
}

/** 上下文里是否已经出现过「参数中带着这个文件名」的工具调用（不分轮次，写过了就是写过了）。 */
function sawFile(msgs, file) {
  let hit = false;
  (msgs || []).forEach((m) => {
    const tcs = Array.isArray(m.tool_calls) ? m.tool_calls : [];
    tcs.forEach((tc) => {
      const fn = (tc && tc.function) || {};
      const args = typeof fn.arguments === 'string' ? fn.arguments : JSON.stringify(fn.arguments || {});
      if (args.indexOf(file) >= 0) hit = true;
    });
  });
  return hit;
}

function writeHead(res) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    Connection: 'keep-alive'
  });
}

function chunk(res, delta, finish) {
  res.write(
    'data: ' +
      JSON.stringify({
        id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake-file-refresh',
        choices: [{ index: 0, delta: delta, finish_reason: finish || null }]
      }) +
      '\n\n'
  );
}

/** 真流式地把一次工具调用分片吐出去（参数切成 32 字一段，与前端解析 tool_calls 增量的形状对齐）。 */
function emitToolCall(res, id, name, argsObj) {
  const args = JSON.stringify(argsObj);
  for (let p = 0; p < args.length; p += 32) {
    const one = { index: 0, function: { arguments: args.slice(p, p + 32) } };
    if (p === 0) {
      one.id = id;
      one.type = 'function';
      one.function.name = name;
    }
    chunk(res, { tool_calls: [one] });
  }
  chunk(res, {}, 'tool_calls');
}

function emitText(res, text) {
  chunk(res, { role: 'assistant', content: '' });
  for (let i = 0; i < text.length; i += 24) chunk(res, { content: text.slice(i, i + 24) });
  chunk(res, {}, 'stop');
}

http
  .createServer(async (req, res) => {
    if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
    if (req.url === '/__log') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(state));
      return;
    }
    if (req.url === '/__reset') { state.steps = []; res.writeHead(200); res.end('ok'); return; }
    if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* noop */ }
    const msgs = Array.isArray(j.messages) ? j.messages : [];
    const prompt = lastUser(msgs);

    // 每一轮只认自己任务文本里那个前缀（FT_R1…FT_R4）：前缀由 verify 拼在任务最前面，
    // 所以它一直在**最后一条** user 消息里，不会被上一轮的上下文带进来。
    const plan = STEPS.find((s) => prompt.indexOf(s.tag) >= 0) || STEPS[0];
    const pending = plan.files.filter((e) => !sawFile(msgs, e.f));

    let step;
    let target = null;
    if (state.steps.length > 16) {
      step = 'bailout';
    } else if (pending.length) {
      step = pending[0].shell ? 'write_shell' : 'write_file';
      target = pending[0];
    } else {
      step = 'answer';
    }
    state.steps.push({ step, tag: plan.tag, lastUser: prompt.slice(0, 120) });

    writeHead(res);
    // 快轮不等：两次工具收尾要挤进前端那 800ms 合并窗里，「合并真的在合并」才成为可数的事。
    await sleep(plan.fast ? 0 : STEP_DELAY_MS);
    if (step === 'bailout') {
      emitText(res, '剧本未按时推进，这一轮就此收住，不再调用工具。');
    } else if (step === 'write_shell') {
      // 刻意走 shell 重定向而不是第二枚 write_file：工具层从名字上看不出这次会写盘，
      // 而它照样得让树追平 —— 这正是「不按名字过滤」相对「复制一份名单」多出来的那部分能力。
      emitToolCall(res, 'call_fr_2', 'run_terminal_cmd', {
        command: 'echo written-by-shell>' + target.f,
        description: '用 shell 重定向写第二枚探针文件'
      });
    } else if (step === 'write_file') {
      // 调用 id 按「轮次+序号」编，四轮里不重复：前端认工具卡片用的就是这一个 key。
      emitToolCall(res, 'call_fr_' + plan.tag.slice(-1) + '_' + plan.files.indexOf(target), 'write_file',
        { file_path: target.f, content: 'written by ' + target.f + '\n' });
    } else {
      // 四轮共用这句收尾：verify 侧拿它当「这一轮真的跑完了」的锚点，按出现次数认第几轮。
      emitText(res, '探针文件已经写好，这一轮到此为止。');
    }

    res.write('data: [DONE]\n\n');
    res.end();
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-file-refresh on ' + PORT));
