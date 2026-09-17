// OpenAI 兼容假模型：额外提供 /v1/models，用于验证「按 worker 端点拉实时模型列表」。
const http = require('http');
const PORT = parseInt(process.argv[2] || '8899', 10);

const MODELS = {
  object: 'list',
  data: [
    { id: 'fake-model-alpha', owned_by: 'e2e' },
    { id: 'fake-model-beta', owned_by: 'e2e' }
  ]
};

http.createServer((req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (req.url === '/v1/models') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(MODELS));
    return;
  }
  if (req.url.endsWith('/chat/completions')) {
    let body = '';
    req.on('data', c => body += c);
    req.on('end', () => {
      let j = {};
      try { j = JSON.parse(body); } catch (e) { /* noop */ }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({
        id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
        choices: [{ index: 0, message: { role: 'assistant', content: 'OK' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
      }));
    });
    return;
  }
  res.writeHead(404); res.end('nf');
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-with-models on ' + PORT));
