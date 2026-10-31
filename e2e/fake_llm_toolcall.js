// 「工具调用」自检页签专用假模型：按请求里下发的 tools 回 tool_calls（非流式 JSON，一次一包）。
//
// 为什么按 tools 下发顺序取名而不是写死工具名：这一套件要验的是「勾了哪几枚、模型就调哪几枚，
// 本仓再照序执行」这条链。写死工具名的话，页面勾选与出站 tools 之间的任何错位都验不出来
// （夹具自己就能让整条链看起来是通的）。
//
// 三套剧本由最后一条 user 消息里的标记词选（页面把提示词原样发出去，所以标记词只是提示词的一部分）：
//   含 ANNOUNCE → finish_reason=tool_calls 却一枚 tool_calls 都不给（主循环该补提醒的那一形）
//   含 CORRUPT  → 给一枚参数断在 JSON 中间的调用（撞 max_tokens 的那一形，应被丢弃且不补提醒）
//   其余        → 给前两枚工具各一条调用，参数都是 {}（跑成跑不成不重要，判的是顺序与枚数）
//
// 用法：node fake_llm_toolcall.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 每次请求的现场（tools 名单/parallel_tool_calls/剧本）·
//       POST /v1/chat/completions 对话
const http = require('http');

const PORT = parseInt(process.argv[2] || '8485', 10);

// hits 每次请求一行，供验证脚本在**线上**核出站声明（parallel_tool_calls=false 是真的发出去了）。
const hits = [];

function toolNamesOf(j) {
  const out = [];
  (Array.isArray(j.tools) ? j.tools : []).forEach(t => {
    const fn = (t && t.function) || {};
    if (fn.name) out.push(fn.name);
  });
  return out;
}

function lastUserText(j) {
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const last = msgs.filter(m => m && m.role === 'user').pop();
  if (!last) return '';
  return typeof last.content === 'string' ? last.content : JSON.stringify(last.content || '');
}

function reply(j) {
  const names = toolNamesOf(j);
  const text = lastUserText(j);
  const marker = text.indexOf('ANNOUNCE') >= 0 ? 'announce'
    : (text.indexOf('CORRUPT') >= 0 ? 'corrupt' : 'two');
  hits.push({
    marker,
    tools: names,
    parallel: j.parallel_tool_calls === undefined ? null : j.parallel_tool_calls,
    toolChoice: j.tool_choice === undefined ? null : j.tool_choice,
    stream: !!j.stream
  });

  const usage = { prompt_tokens: 11, completion_tokens: 7, total_tokens: 18 };
  if (marker === 'announce') {
    return {
      id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, message: { role: 'assistant', content: '马上调用工具。' }, finish_reason: 'tool_calls' }],
      usage
    };
  }
  if (marker === 'corrupt') {
    return {
      id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
      choices: [{
        index: 0,
        message: {
          role: 'assistant', content: '',
          tool_calls: [{ id: 'call_corrupt', type: 'function', function: { name: names[0] || 'noop', arguments: '{"n":' } }]
        },
        finish_reason: 'tool_calls'
      }],
      usage
    };
  }
  const picked = names.slice(0, 2);
  return {
    id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
    choices: [{
      index: 0,
      message: {
        role: 'assistant', content: '',
        tool_calls: picked.map((name, i) => ({
          id: 'call_' + (i + 1), type: 'function',
          function: { name, arguments: '{}' }
        }))
      },
      finish_reason: 'tool_calls'
    }],
    usage
  };
}

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (req.url === '/__log') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ hits }));
    return;
  }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* 故意不炸：坏包也要回一包可解析的响应 */ }
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(reply(j)));
}).listen(PORT, '127.0.0.1', () => console.log('fake-toolcall on ' + PORT));
