// 记录式假模型：把每一次 /chat/completions 的请求体落盘（最近一次 + 带序号的历史），
// 让套件能回头查「模型到底收到了什么」。
//
// 与 fake_llm.js 的分工：那一族只按最后一条 user 的内容决定节奏（快/慢），从来看不见请求体；
// 附件这条链的判据恰恰是**请求体里的内容**（PDF 正文有没有折进用户消息），
// 所以这里把 body 原文留下来，别在假模型侧做任何解析或裁剪。
// 用法：node fake_llm_record.js <port> <outFile>
const http = require('http');
const fs = require('fs');

const PORT = parseInt(process.argv[2] || '8624', 10);
const OUT = process.argv[3];
let n = 0;

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  for await (const c of req) body += c;
  n++;
  try {
    fs.writeFileSync(OUT + '.' + n + '.json', body);
    fs.writeFileSync(OUT, body);
  } catch (e) { console.error('记录失败', e && e.message); }
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* noop */ }
  const say = '已读到附件。';
  if (j.stream) {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', 'Connection': 'keep-alive' });
    res.write('data: ' + JSON.stringify({ id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake', choices: [{ index: 0, delta: { content: say }, finish_reason: null }] }) + '\n\n');
    res.write('data: ' + JSON.stringify({ id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] }) + '\n\n');
    res.write('data: [DONE]\n\n');
    res.end();
    return;
  }
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify({
    id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
    choices: [{ index: 0, message: { role: 'assistant', content: say }, finish_reason: 'stop' }],
    usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
  }));
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-record on ' + PORT));
