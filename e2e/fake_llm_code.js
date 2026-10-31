// 假模型：流式吐一段「含围栏代码块 + mermaid 围栏」的 markdown 回答，供代码块工具条套件用。
//
// 为什么内容要刻意挑刺：
//   · html 围栏里带裸 & 和 <x>、还有一个字面量 &nbsp; —— 复制出来的文本必须逐字等于**围栏原文**，
//     若哪天有人把 textContent 换成 innerHTML（或反过来对原文再转义），这一格会立刻分叉；
//   · 第二块围栏【不写语言】→ 下载文件名必须回落成 code.txt，盯 CODE_EXT 的兜底分支；
//   · 第三块是 mermaid → 它渲染成图，不该长出工具条，盯「工具条只属于代码块」这条边界。
// 用法：node fake_llm_code.js <port> [chunkSize] [delayMs]
const http = require('http');
const PORT = parseInt(process.argv[2] || '8441', 10);
const CHUNK = parseInt(process.argv[3] || '37', 10);
const DELAY = parseInt(process.argv[4] || '20', 10);

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const HTML_CODE = [
  '<!DOCTYPE html>',
  '<html lang="zh-CN">',
  '  <head><title>A & B "q" <x></title></head>',
  '  <body>hello &nbsp; world</body>',
  '</html>'
].join('\n');

const PLAIN_CODE = [
  'first line',
  '  indented &amp; literal',
  'last line'
].join('\n');

const DIAGRAM = ['flowchart LR', '  A[开始] --> B[结束]'].join('\n');

const ANSWER = '## 带语言\n\n```html\n' + HTML_CODE + '\n```\n\n## 没写语言\n\n```\n' +
  PLAIN_CODE + '\n```\n\n## 图\n\n```mermaid\n' + DIAGRAM + '\n```\n\n以上就是这轮的内容。\n';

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
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-code on ' + PORT + ' chunk=' + CHUNK + ' delay=' + DELAY + 'ms'));
