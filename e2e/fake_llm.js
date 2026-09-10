// 极简 OpenAI 兼容假模型：慢速吐 token，用于制造「worker 忙」窗口。
// 用法：node fake_llm.js <port> <delayMsPerToken> <tokens>
const http = require('http');
const PORT = parseInt(process.argv[2] || '8899', 10);
const DELAY = parseInt(process.argv[3] || '400', 10);
const TOKENS = parseInt(process.argv[4] || '8', 10);

const sleep = (ms) => new Promise(r => setTimeout(r, ms));

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* noop */ }
  const stream = !!j.stream;

  // 按最后一条 user 消息内容决定速度：含 SLOW → 慢（1.5s/token × 6）；否则快（200ms × 4）。
  let delay = parseInt(process.argv[3] || '400', 10);
  let tokens = parseInt(process.argv[4] || '8', 10);
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const lastUser = msgs.filter(m => m && m.role === 'user').pop();
  const lu = lastUser ? String(lastUser.content || '') : '';
  if (lu.indexOf('SLOW') >= 0) { delay = 1500; tokens = 6; }
  else { delay = 200; tokens = 4; }

  if (!stream) {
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
  // 每个请求用独立后缀，便于区分两条任务的输出
  const tag = (lu.indexOf("SLOW")>=0 ? "SLOW" : "FAST") + Math.random().toString(36).slice(2,5);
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
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm on ' + PORT + ' delay=' + DELAY + 'ms'));
