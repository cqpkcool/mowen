// 任务级回退套件专用假模型：两轮真写盘，剧本按「上下文里出现过哪些工具调用」推进。
//
// 为什么单独一个假模型：本套件要的不是「改了一个文件」，而是一组**互相区分得开**的磁盘事实 ——
//   轮 1（任务 A）：改 pre.txt + 新建 added.txt
//   轮 2（任务 B）：只改 pre.txt
// 有了这两轮，才能把「回退的是哪一条链的基准」这件事钉成可观察的差别：
//   · 回退 A ⇒ pre.txt 回到**任务 A 开工前**（不是回到 B 之前），added.txt 被删掉，
//     且 pre.txt 带着「本任务之后又被改过」的橙色提醒（B 动过它）；
//   · 回退 B ⇒ 只回到 A 结束那一份，added.txt 不受影响（它不在 B 的清单里）。
// 一个假模型同时演出这两轮，靠的是轮次计数 + 上下文里已有的工具调用数，见下面的状态机。
//
// 刻意走 run_terminal_cmd 的 shell 重定向而不是 write_file（与 fake_llm_steps.js 同口径）：
// 工具层根本看不见这次写盘，影子快照却量得到 —— 回退的清单正是从那份快照来的，
// 用 write_file 会退化成「验了工具参数跟踪」，看不见真实写盘。
//
// 用法：node fake_llm_revert.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取每步选择 · POST /v1/chat/completions 对话
const http = require('http');

const PORT = parseInt(process.argv[2] || '8436', 10);
const PRE = 'e2e-revert-pre.txt';
const ADDED = 'e2e-revert-added.txt';

const STEP_DELAY_MS = parseInt(process.env.MOWEN_FAKE_STEP_DELAY || '600', 10);

const state = { steps: [], answers: 0 };

function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// countTool 与 fake_llm_steps.js 同口径：assistant.tool_calls 与 role:'tool' 结果两种形态都认
// （长会话里旧的 assistant 工具调用会被裁掉，只认第一种会让剧本退回开头重发一遍工具）。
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

// countToolThisRound 只数**本轮**的调用：切到最后一条 user 消息之后。
// 这是本假模型的关键一处 —— 直接数整段上下文的话，轮 B 一进来就看见轮 A 留下的两次
// run_terminal_cmd，于是判定「这一步该收尾」，那一轮一个字节都不写。表现不是假模型报错，
// 而是「任务 B 没有文件改动 ⇒ canRevert=false ⇒ ↩ 不画」，看起来完全像产品缺陷。
function countToolThisRound(msgs, name) {
  let lastUser = -1;
  (msgs || []).forEach((m, i) => {
    if (m && m.role === 'user') lastUser = i;
  });
  return countTool((msgs || []).slice(lastUser + 1), name);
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
    if (req.url === '/__reset') { state.steps = []; state.answers = 0; res.writeHead(200); res.end('ok'); return; }
    if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* noop */ }
    const msgs = Array.isArray(j.messages) ? j.messages : [];

    const term = countToolThisRound(msgs, 'run_terminal_cmd');
    let step;
    if (state.answers > 3) {
      step = 'bailout';                  // 兜底：剧本错位也要能收尾，别把套件挂到超时
    } else if (state.answers === 0) {    // 轮 1 = 任务 A
      if (term === 0) step = 'a_edit';
      else if (term === 1) step = 'a_create';
      else step = 'answer_1';
    } else if (state.answers === 1) {    // 轮 2 = 任务 B：只动 pre
      if (term === 0) step = 'b_edit';
      else step = 'answer_2';
    } else {
      step = 'answer_idle';              // 之后的轮次不再写盘
    }
    state.steps.push({ step, term, lastUser: textOf(msgs.filter(m => m && m.role === 'user').pop()).slice(0, 80) });

    writeHead(res);
    await sleep(STEP_DELAY_MS);
    switch (step) {
      case 'a_edit':
        emitToolCall(res, 'call_a_edit', 'run_terminal_cmd', { command: 'echo A-changed>' + PRE });
        break;
      case 'a_create':
        emitToolCall(res, 'call_a_create', 'run_terminal_cmd', { command: 'echo A-created>' + ADDED });
        break;
      case 'b_edit':
        emitToolCall(res, 'call_b_edit', 'run_terminal_cmd', { command: 'echo B-changed>' + PRE });
        break;
      case 'answer_1':
        state.answers = 1;
        emitText(res, '任务 A 完成：改了 pre，新建了 added。');
        break;
      case 'answer_2':
        state.answers = 2;
        emitText(res, '任务 B 完成：只改了 pre。');
        break;
      case 'answer_idle':
        state.answers = 3;
        emitText(res, '这一轮不写盘。');
        break;
      default:
        emitText(res, '收工。');
    }
    // 必须自己收尾：SSE 不写 [DONE] 也不 end()，客户端就永远等不到这轮结束，
    // 表现成「工具调用发出去了但整轮卡死到 timeoutMs」——不是功能缺陷，是假模型欠的一次封口。
    res.write('data: [DONE]\n\n');
    res.end();
  })
  .listen(PORT, '127.0.0.1', () => {
    console.log('fake_llm_revert listening on ' + PORT);
  });
