// 记录型假模型：把每一次 /chat/completions 收到的 messages 逐条落成 JSONL。
//
// 为什么要有这一份而不是复用 fake_llm.js：知识库那半条链路的承诺是「检索到的资料块真的进了
// 模型请求」，而画布上能看见的只有知识节点自己的输出。只看节点输出，「拼装好了但 Inject 没人读」
// 「注入进的是上一轮」这两类故障都是绿的。唯一的证据面就是模型侧真正收到的那份 messages，
// 所以需要一个会把请求留下来的假模型。
//
// 用法：node fake_llm_kb.js <port> <dumpPath>
const fs = require('fs');
const http = require('http');

const PORT = parseInt(process.argv[2] || '8701', 10);
const DUMP = process.argv[3] || '';

http.createServer((req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  req.on('data', (c) => { body += c; });
  req.on('end', () => {
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* 坏请求也照样回 200，别把链路掐在假模型上 */ }
    if (DUMP) {
      // 一行一次请求：判据按行读，不靠下标猜「这是第几轮」。
      fs.appendFileSync(DUMP, JSON.stringify({ at: Date.now(), messages: j.messages || [] }) + '\n');
    }
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      id: 'kb-fake', object: 'chat.completion', created: Date.now(), model: j.model || 'fake-kb',
      choices: [{ index: 0, message: { role: 'assistant', content: 'KB-FAKE-ANSWER' }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
  });
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-kb on ' + PORT + ' dump=' + DUMP));
