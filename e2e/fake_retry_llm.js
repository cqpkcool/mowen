// 可控制失败次数的 OpenAI 兼容假模型：前 failCount 次请求直接断开连接，
// 第 failCount+1 次起正常返回流式响应，用于验证模型调用失败重试次数配置。
// 用法：node fake_retry_llm.js <port> <failCount>
const http = require('http');
const PORT = parseInt(process.argv[2] || '8899', 10);
const FAIL_COUNT = parseInt(process.argv[3] || '2', 10);

let count = 0;

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

  // 消费完请求体，避免客户端 ECONNRESET 掩盖我们期望的 EOF 语义。
  for await (const c of req) { /* noop */ }

  count++;
  if (count <= FAIL_COUNT) {
    // 直接销毁响应 socket：对端读到的是 unexpected EOF / connection reset，
    // 属于 loop_session.go 中 isRetryableModelError 判定的可重试瞬时错误。
    res.destroy();
    return;
  }

  // 第 FAIL_COUNT+1 次起正常返回流式响应，让重试最终成功。
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    'Connection': 'keep-alive'
  });
  const chunk = {
    id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake',
    choices: [{ index: 0, delta: { content: 'RETRY-OK ' }, finish_reason: null }]
  };
  res.write('data: ' + JSON.stringify(chunk) + '\n\n');
  res.write('data: ' + JSON.stringify({
    id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake',
    choices: [{ index: 0, delta: {}, finish_reason: 'stop' }]
  }) + '\n\n');
  res.write('data: [DONE]\n\n');
  res.end();
}).listen(PORT, '127.0.0.1', () => console.log('fake-retry-llm on ' + PORT + ' failCount=' + FAIL_COUNT));
