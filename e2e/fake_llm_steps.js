// 步骤芯片 / 文件改动芯片套件专用假模型（真流式 SSE，含 tool_calls 增量）。
//
// 为什么按「上下文里已经出现过哪些工具调用」决定下一步，而不是按调用序号排：
// 默认画布除 model 节点外还会为摘要/判定等插入别的模型调用，按序号排的剧本会在那些调用上
// 错位（把该发工具的那一步发给摘要，或反过来），错位的表现是「芯片有时候不出来」这种最难查的flaky。
//
// 四步剧本（e2e/verify_turn_chips.js 逐条对味）：
//   1) todo_write v1 —— 3 项：第 1 项进行中、后 2 项待办  ⇒ 实时芯片出现且在转圈
//   2) run_terminal_cmd 用 shell 重定向写一个文件          ⇒ 只有影子 git 快照才量得到（工具层看不到写盘）
//   3) todo_write v2 —— 前 2 项已完成、第 3 项仍进行中     ⇒ 轮次收尾必须结算成「步骤 3 / 3」，不留转圈
//   4) 纯文本收尾（无 tool_calls ⇒ agent loop 结束）
//
// 用法：node fake_llm_steps.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取每步选择 · POST /v1/chat/completions 对话
const http = require('http');

const PORT = parseInt(process.argv[2] || '8416', 10);
const PROBE_FILE = 'chip-probe.txt';

const TODOS_V1 = [
  { title: '创建探针文件', status: 'in_progress' },
  { title: '写入一行内容', status: 'pending' },
  { title: '汇报结果', status: 'pending' }
];
const TODOS_V2 = [
  { title: '创建探针文件', status: 'completed' },
  { title: '写入一行内容', status: 'completed' },
  { title: '汇报结果', status: 'in_progress' }
];

// 每步回包前固定等待：整轮因此约 3~4s，实时芯片有足够窗口被 MutationObserver 抓到。
// 没有这段等待时「芯片一闪而过」会变成套件里最难复现的 flaky（测的是时序，不是渲染）。
//
// 可由 MOWEN_FAKE_STEP_DELAY 放大：输入框上方的进度条是 4s 一轮询（RUN_PILL_POLL_MS），
// 要断言「轮次进行中就报出文件改动数」，写盘之后到收尾之间必须至少跨过一个轮询点。
// 700ms 的整轮只有约 3s，轮询点必然落在写盘之前 —— 那条断言会稳定假失败，所以套件把它调到 4s。
const STEP_DELAY_MS = parseInt(process.env.MOWEN_FAKE_STEP_DELAY || '700', 10);

const state = { steps: [] };

function sleep(ms) {
  return new Promise(r => setTimeout(r, ms));
}

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// countTool 数上下文里某个工具被**调用**过几次。两种形态都认：
//   · assistant.tool_calls（{function:{name}} 与旧的平铺 {name} 都见过）；
//   · role:'tool' 的结果消息（OpenAI 形态在 mowen 里带 name，见 chat_message.go 的 ToAPI）。
// 认第二种是因为老轮次的 assistant 工具调用会被 tool_prune 收掉；只认第一种就会在长会话里
// 突然退回剧本开头，表现成「芯片又亮了一遍」这种查一下午的 flaky。
function countTool(msgs, name) {
  let calls = 0;
  let results = 0;
  (msgs || []).forEach(m => {
    if (!m) return;
    const tcs = Array.isArray(m.tool_calls) ? m.tool_calls : [];
    tcs.forEach(tc => {
      const fn = (tc && tc.function) || {};
      if ((fn.name || (tc && tc.name)) === name) calls++;
    });
    if (m.role === 'tool' && m.name === name) results++;
  });
  return Math.max(calls, results);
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
        id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake',
        choices: [{ index: 0, delta: delta, finish_reason: finish || null }]
      }) +
      '\n\n'
  );
}

// emitToolCall 一条工具调用：arguments 按 32 字符切片下发，顺带压一压「参数分片到达」这条真实路径。
function emitToolCall(res, id, name, argsObj) {
  const args = JSON.stringify(argsObj);
  chunk(res, { role: 'assistant', content: '' });
  const pieces = [];
  for (let i = 0; i < args.length; i += 32) pieces.push(args.slice(i, i + 32));
  if (!pieces.length) pieces.push('');
  pieces.forEach((p, i) => {
    const tc = { index: 0, function: { arguments: p } };
    if (i === 0) {
      tc.id = id;
      tc.type = 'function';
      tc.function.name = name;
    }
    chunk(res, { tool_calls: [tc] });
  });
  chunk(res, {}, 'tool_calls');
}

function emitText(res, text) {
  chunk(res, { role: 'assistant', content: '' });
  for (let i = 0; i < text.length; i += 24) {
    chunk(res, { content: text.slice(i, i + 24) });
  }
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

    const todo = countTool(msgs, 'todo_write');
    const term = countTool(msgs, 'run_terminal_cmd');
    let step;
    if (state.steps.length > 12) {
      step = 'bailout'; // 兜底：剧本没按预期推进时也要能收尾，别把套件挂到超时
    } else if (todo === 0) {
      step = 'todo_v1';
    } else if (term === 0) {
      step = 'shell_write';
    } else if (todo === 1) {
      step = 'todo_v2';
    } else {
      step = 'answer';
    }
    state.steps.push({
      step,
      stream: !!j.stream,
      lastUser: textOf(msgs.filter(m => m && m.role === 'user').pop()).slice(0, 120)
    });

    writeHead(res);
    await sleep(STEP_DELAY_MS);
    if (step === 'todo_v1') emitToolCall(res, 'call_todo_1', 'todo_write', { todos: TODOS_V1 });
    else if (step === 'shell_write') {
      // 刻意走 shell 重定向而不是 write_file：工具层根本看不到这次写盘，
      // 芯片却还是报出来 —— 这正是「影子 git 快照」相对「内存里的工具参数跟踪」多出来的那部分能力。
      emitToolCall(res, 'call_sh_1', 'run_terminal_cmd', {
        command: 'echo probe-line>' + PROBE_FILE,
        description: '用 shell 重定向写探针文件'
      });
    } else if (step === 'todo_v2') emitToolCall(res, 'call_todo_2', 'todo_write', { todos: TODOS_V2 });
    else emitText(res, '探针文件已写好，步骤也全部走完了，这一轮到此为止。');

    res.write('data: [DONE]\n\n');
    res.end();
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-steps on ' + PORT));
