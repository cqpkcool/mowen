// 本地待发队列套件专用假模型。
//
// 与 fake_llm.js 的分工：fake_llm.js 只制造「忙」窗口，回包内容是一串随机 tag，
// 看不出**这一次模型调用到底收到了哪句用户话**。而本套件的硬指标正是这两件事分开钉：
//   ① 排队期间服务端一个包都没收到（靠 HTTP 请求计数 + /session-tasks，不看这里）；
//   ② 本轮结束后排队的消息**真的作为用户文本进了模型**（必须回读收到的文本才行）。
// 所以这里把每次主请求收到的完整上下文记进 state，供 GET /__log 取：
//   · lastUser —— 最后一条 user 消息原文，用来看「哪一次调用对应用户刚说的哪句」；
//   · dump     —— 全部消息（含 tool_calls 参数）拼成的原文，用来判「这句话到底进了上下文」。
//     之所以两个都要：默认画布会在正文前注入台账/需求等块，那种时候最后一条 user 消息
//     未必是用户原文，只靠 lastUser 会误判。
//
// 用法：node fake_llm_queue.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取记录 · GET /__reset 清空 · POST /v1/chat/completions
const http = require('http');

const PORT = parseInt(process.argv[2] || '8414', 10);
const sleep = (ms) => new Promise(r => setTimeout(r, ms));

const state = { calls: [] };

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// dumpOf 整包上下文原文：断言「这句话真的进了模型上下文」要用它，而不是只看 lastUser。
// 上限放宽到 200k：一次调用的上下文本来就只有几 KB，真正可能撑爆的是工具输出，
// 截得太短会让「其实进了上下文」被判成没进（假失败比假通过更难查）。
function dumpOf(msgs) {
  return msgs
    .map(m => {
      let s = (m.role || '?') + ': ' + textOf(m);
      if (Array.isArray(m.tool_calls)) s += ' ' + JSON.stringify(m.tool_calls);
      return s;
    })
    .join('\n')
    .slice(0, 200000);
}

http
  .createServer(async (req, res) => {
    if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
    if (req.url === '/__log') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(state));
      return;
    }
    if (req.url === '/__reset') { state.calls = []; res.writeHead(200); res.end('ok'); return; }
    if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* noop */ }
    const msgs = Array.isArray(j.messages) ? j.messages : [];
    const lastUser = textOf(msgs.filter(m => m && m.role === 'user').pop());
    const dump = dumpOf(msgs);
    const i = state.calls.length;
    state.calls.push({ i, lastUser: lastUser, dump: dump, stream: !!j.stream });

    // 含 SLOW → 8 token × 1100ms ≈ 9s：够脚本完成「入队 + 点插话 + 断言没发包」。
    const slow = dump.indexOf('SLOW') >= 0;
    const delay = slow ? 1100 : 120;
    const tokens = slow ? 8 : 3;

    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      'Connection': 'keep-alive'
    });
    // 每个回答带 QACK<序号> 前缀：脚本可据此把「哪一轮的回复」对上「第几次模型调用」。
    for (let k = 0; k < tokens; k++) {
      res.write('data: ' + JSON.stringify({
        id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
        choices: [{ index: 0, delta: { content: 'QACK' + i + '-' + k + ' ' }, finish_reason: null }]
      }) + '\n\n');
      await sleep(delay);
    }
    res.write('data: ' + JSON.stringify({
      id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, delta: {}, finish_reason: 'stop' }]
    }) + '\n\n');
    res.write('data: [DONE]\n\n');
    res.end();
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-queue on ' + PORT));
