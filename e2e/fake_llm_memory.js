// 「用户记忆」套件专用假模型：把每次模型调用收到的**逐条消息**原样记下来，供 GET /__log 回读。
//
// 为什么单独一份（仓库里已有十二个假模型，都给不出本套件要的读数）：
//   · fake_llm_queue.js   只回「整包 dump 里含不含某句话」—— 包含判据证不出**位置**与**块数**；
//   · fake_llm_usage.js   只回请求体量 —— 与内容无关；
//   · 其余各按剧本回 tool_calls —— 本套件不要工具循环，只要「这一轮发出去的那份请求」。
// 这里的三条硬判据都必须按条取：
//   ① 位置：[用户记忆] 块要紧跟系统提示（下标 1）；落在历史之后就不算「常驻注入」；
//   ② 块数：一次请求里 [用户记忆 只能出现一次（两处注入 = 同一份约定被复制进上下文）；
//   ③ 原文：继承来的那份全局默认要逐字对上 —— 用整包 dump 判「含不含」会被系统提示词里的
//      同名字样冒充（这一栏的说明文字本身就写着「用户记忆」）。
// 所以每条消息按 {i, role, content} 全量扫（不截断：截断正是③要防的那种假判据），
// 内容以三类块首之一开头的那几条提出为 blocks：{i, role, kind, content}。
// 块首常量在本文件里独立抄了一份，判「顺序」时不读产品代码 —— 两边同源就量不出漂移。
//
// 每请求带一个 tag：脚本按「这一轮的用户原文」认领属于它的那几次调用，
// 而不是按全局序号 —— 本套件同时驱动四个 worker，序号会把它们串成一串错误的对应关系。
//
// 用法：node fake_llm_memory.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取记录 · GET /__reset 清空 · POST /v1/chat/completions
const http = require('http');

const PORT = parseInt(process.argv[2] || '8480', 10);

const state = { reqs: [] };

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// 三类常驻块的块首（与 src/internal/buildmessage/tokens.go 的三个常量同源）。这里刻意逐字抄一份、
// 不去读产品代码：判据若与被测实现同源，改名或换措辞时两边一起变，那条断言就永远量不出漂移。
const KINDS = { '[用户记忆': 'user', '[长期记忆': 'anchor', '[召回记忆': 'recall' };

http
  .createServer(async (req, res) => {
    if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
    if (req.url === '/__log') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(state));
      return;
    }
    if (req.url === '/__reset') { state.reqs = []; res.writeHead(200); res.end('ok'); return; }
    if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* noop */ }
    const msgs = Array.isArray(j.messages) ? j.messages : [];

    const blocks = [];
    const roles = [];
    msgs.forEach((m, i) => {
      const s = textOf(m);
      roles.push(m && m.role ? m.role : '?');
      for (const head in KINDS) {
        if (s.indexOf(head) === 0) blocks.push({ i: i, role: (m && m.role) || '?', kind: KINDS[head], content: s });
      }
    });
    const lastUser = textOf(msgs.filter(m => m && m.role === 'user').pop());

    state.reqs.push({
      n: state.reqs.length,
      roles: roles,
      nMsgs: msgs.length,
      // 首条消息只留前 60 字：判「块不是第 0 条」要的是位置，不是那份系统提示词的全文。
      first: { role: roles[0] || '', head: textOf(msgs[0]).slice(0, 60) },
      blocks: blocks,
      lastUser: lastUser,
      stream: !!j.stream
    });

    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: j.model || 'fake',
      choices: [{ index: 0, message: { role: 'assistant', content: '收到，已按设定处理。' }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 120, completion_tokens: 8, total_tokens: 128 }
    }));
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-memory on ' + PORT));
