// 假模型：流式吐一段「markdown + mermaid 代码块」的回答，用于验证气泡侧的 mermaid 渲染。
// 与 fake_llm.js 的区别只在于内容固定且含 ```mermaid 围栏 —— 布局升级/深色作用域两条
// 契约都需要一段真实会走 md() 的流式文本，而不是 'FAST-0 FAST-1 …' 这种占位串。
// 用法：node fake_llm_mermaid.js <port> [chunkSize] [delayMs]
const http = require('http');
const PORT = parseInt(process.argv[2] || '8402', 10);
const CHUNK = parseInt(process.argv[3] || '37', 10);
const DELAY = parseInt(process.argv[4] || '35', 10);

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const DIAGRAM = [
  'flowchart TD',
  '  U[用户任务] --> T[Thought 推理]',
  '  T --> A[Action 工具调用]',
  '  A --> O[Observation 观察结果]',
  '  O -->|继续| T',
  '  O --> R{够用?}',
  '  R -->|否| T',
  '  R -->|是| E([最终答案])',
  '  O --> DB[(记忆存储)]'
].join('\n');

const ANSWER = '## 架构\n\n```mermaid\n' + DIAGRAM + '\n```\n\n以上就是这轮的流程。\n';

function chunks(s, n) {
  const out = [];
  for (let i = 0; i < s.length; i += n) out.push(s.slice(i, i + n));
  return out;
}

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* noop */ }

  if (!j.stream) {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, message: { role: 'assistant', content: ANSWER }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
    return;
  }

  res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
  for (const c of chunks(ANSWER, CHUNK)) {
    res.write('data: ' + JSON.stringify({
      id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, delta: { content: c }, finish_reason: null }]
    }) + '\n\n');
    await sleep(DELAY);
  }
  res.write('data: ' + JSON.stringify({
    id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
    choices: [{ index: 0, delta: {}, finish_reason: 'stop' }]
  }) + '\n\n');
  res.write('data: [DONE]\n\n');
  res.end();
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-mermaid on ' + PORT + ' chunk=' + CHUNK + ' delay=' + DELAY + 'ms'));
