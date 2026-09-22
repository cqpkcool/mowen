// 专供「工作量上界」套件的假模型：把推理链一帧帧推到界面上。
//
// 为什么要单独一个假模型（仓库里现有的那几个不够用）：
//   J② 要优化的是【推理链】的流式渲染路径（onReasoning），而所有既有假模型都只发
//   content delta、从不发 reasoning_content —— 那条路径在本项目的 e2e 里根本没被跑过，
//   改它自然也就无从证明。这里必须真的把 reasoning_content 一帧帧推下来。
//
// 口令（按最后一条 user 消息内容匹配）：
//   BURST_R → 推 R_TOKENS 帧 reasoning_content，再补几帧 content
//   其它     → 快回一句（热身轮、标题轮等旁路调用都走这里，不参与计量）
//
// 三个刻意的取值：
//   1) 所有 delta 在同一个同步循环里写进 socket，中途不 await —— 真实的高速流式就是这个形状
//      （一秒几百 token，快过任何帧率）。若逐帧 await，浏览器就有空把 token 摊到各帧上，
//      「每 token 一次」和「每帧一次」两种实现的开销落在同一量级，上界失去区分力。
//   2) 文本只含字母/数字/空格 —— 既不含 markdown 标记（避免走 hasMd 慢路径把读数混进
//      md 重解析），也让乱码检测（有意义字符占比 <10% 才触发）绝不介入。
//   3) 推完再挂 HOLD 毫秒才收尾：给页面留出把这一串 token 处理完的时间，测量窗口才稳定。
//
// /__stats 如实上报「已推出多少帧」。上界的分母必须是这个发送侧真值：
// 用前端自己的计数器当分母不行（那正是被测对象），用帧数也不行（见 1）。
const http = require('http');

const PORT = parseInt(process.argv[2] || '8416', 10);
const R_TOKENS = parseInt(process.argv[3] || '160', 10);
const HOLD = parseInt(process.argv[4] || '700', 10);

const sleep = ms => new Promise(r => setTimeout(r, ms));

const emitted = { reasoning: 0, content: 0 };

// 每帧约 10 个字符；带帧号，便于确认「第 i 帧确实到了」而不是被吞了。
function piece(i) { return 'seg' + i + 'aaaa '; }

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (req.url === '/__stats') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(emitted));
    return;
  }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* 留空对象，走快回分支 */ }

  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const lastUser = msgs.filter(m => m && m.role === 'user').pop();
  const lu = lastUser ? String(lastUser.content || '') : '';
  const burst = lu.indexOf('BURST_R') >= 0;

  if (!j.stream || !burst) {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, message: { role: 'assistant', content: burst ? 'ACK' : 'ACK-quick' },
        finish_reason: 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
    return;
  }

  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    'Connection': 'keep-alive'
  });
  const send = delta => res.write('data: ' + JSON.stringify({
    id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
    choices: [{ index: 0, delta, finish_reason: null }]
  }) + '\n\n');

  for (let i = 0; i < R_TOKENS; i++) { send({ reasoning_content: piece(i) }); emitted.reasoning++; }
  await sleep(HOLD);
  for (let i = 0; i < 6; i++) { send({ content: piece(i) }); emitted.content++; }

  res.write('data: ' + JSON.stringify({
    id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
    choices: [{ index: 0, delta: {}, finish_reason: 'stop' }]
  }) + '\n\n');
  res.write('data: [DONE]\n\n');
  res.end();
}).listen(PORT, '127.0.0.1', () => {
  console.log('fake-llm-burst on ' + PORT + ' R=' + R_TOKENS + ' hold=' + HOLD + 'ms');
});
