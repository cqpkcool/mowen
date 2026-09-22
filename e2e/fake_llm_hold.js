// 假模型（滞留版）：非流式分支也会拖住若干秒，用于制造「画布上有在飞 run」的可观测窗口。
//
// 为什么不能复用 fake_llm.js：它的 SLOW 只作用于**流式**分支（1.5s × 6 token），
// 非流式请求瞬时返回。而手动画布运行与后台任务派发都是 stream=false，
// 于是 run 在 ~7ms 内就结束了，前端根本没机会看到「运行中」的中间态（实测踩过）。
//
// 用法：node fake_llm_hold.js <port> [holdMs]   （holdMs 默认 6000）
const http = require('http');

const PORT = parseInt(process.argv[2] || '8899', 10);
const HOLD = parseInt(process.argv[3] || '6000', 10);
const sleep = (ms) => new Promise(r => setTimeout(r, ms));

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* noop */ }
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const lastUser = msgs.filter(m => m && m.role === 'user').pop();
  const lu = lastUser ? String(lastUser.content || '') : '';
  const hold = lu.indexOf('SLOW') >= 0;

  if (!j.stream) {
    if (hold) await sleep(HOLD);
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, message: { role: 'assistant', content: 'DONE ' + Date.now() }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
    return;
  }

  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    'Connection': 'keep-alive'
  });
  const delay = hold ? 1500 : 200;
  const tokens = hold ? 6 : 4;
  const tag = (hold ? 'SLOW' : 'FAST') + Math.random().toString(36).slice(2, 5);
  for (let i = 0; i < tokens; i++) {
    const chunk = {
      id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, delta: { content: tag + '-' + i + ' ' }, finish_reason: null }]
    };
    res.write('data: ' + JSON.stringify(chunk) + '\n\n');
    await sleep(delay);
  }
  res.write('data: ' + JSON.stringify({
    id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
    choices: [{ index: 0, delta: {}, finish_reason: 'stop' }]
  }) + '\n\n');
  res.write('data: [DONE]\n\n');
  res.end();
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-hold on ' + PORT + ' hold=' + HOLD + 'ms'));
