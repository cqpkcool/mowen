// 上下文压缩场景专用假模型（非流式）。
//
// 与 fake_llm.js 的分工：fake_llm.js 只制造「忙」窗口用于 UI 渲染验证；
// 本文件要验证的是**压缩后上下文里到底留下了什么**，因此必须：
//   1. 能识别「摘要请求」并回一份达标的结构化摘要（否则摘要器判定退化 → fullReplace 退化为结构压缩，
//      测的就不是 P0-2 的摘要路径了）；
//   2. 记录每个主请求收到的标记块（[历史摘要]/[原始需求]/[工作台账]/[任务进度]/[已读文件]）供断言。
//
// 用法：node fake_llm_compaction.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取记录 · POST /v1/chat/completions 对话
const http = require('http');
const PORT = parseInt(process.argv[2] || '8397', 10);

// 与工作区约定一致：台账里应出现的产出文件名（见 verify_compaction_ledger.js 的断言）
const ARTIFACT = 'compaction-ledger-artifact.md';

// 五个「防失忆注入块」前缀，必须与 Go 侧常量保持一致：
//   buildmessage/{compactor,work_ledger,todo_ledger,user_queries}.go
const MARKERS = {
  summary: '[历史摘要]',
  queries: '[原始需求]',
  ledger: '[工作台账]',
  todo: '[任务进度]',
  reads: '[已读文件]'
};

const state = { main: [], summaryCalls: 0, emitted: [] };

function dump(msgs) {
  return (msgs || [])
    .map(m => {
      let s = '';
      if (m && typeof m.content === 'string') s += m.content;
      if (m && Array.isArray(m.tool_calls)) s += JSON.stringify(m.tool_calls);
      return s;
    })
    .join('\n');
}

// isSummaryRequest 摘要器会用独立的 system 提示词（含 "context-compression engine"）发起一次同步调用。
function isSummaryRequest(msgs) {
  return (msgs || []).some(
    m => m && m.role === 'system' && String(m.content || '').indexOf('context-compression engine') >= 0
  );
}

// makeSummary 结构化摘要：必须 ≥ summaryMinChars(200) 字符，否则被判「退化」而重试后弃用。
// 内容刻意覆盖 9 段骨架中的关键段（§3 文件 / §7 待办 / §8 当前工作 / §9 下一步），
// 以便断言「摘要确实按结构化模板产出」。
function makeSummary() {
  return [
    '## 1. Primary Request and Intent',
    '用户要求创建一个交付物文件并确认上下文压缩后仍记得它。',
    '## 2. Key Technical Concepts',
    '上下文压缩、工作台账、结构化摘要。',
    '## 3. Files and Code Sections',
    '- ' + ARTIFACT + '：已创建的产出文件，内容为一段占位文本。',
    '## 4. Errors and Fixes',
    '无。',
    '## 5. Problem Solving',
    '通过 write_file 建文件，随后需要让模型记住该文件已存在。',
    '## 6. All User Messages',
    '- 创建一个交付物文件并汇报。',
    '## 7. Pending Tasks',
    '向用户汇报最终结论。',
    '## 8. Current Work',
    '刚刚用 write_file 创建了 ' + ARTIFACT + '，工具已返回成功。',
    '## 9. Optional Next Step',
    '直接汇报完成，不得再次创建同名文件。'
  ].join('\n');
}

function reply(res, message, finish) {
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(
    JSON.stringify({
      id: 'x',
      object: 'chat.completion',
      created: Date.now(),
      model: 'fake',
      choices: [{ index: 0, message: message, finish_reason: finish || 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    })
  );
}

http
  .createServer(async (req, res) => {
    if (req.url === '/__hit') {
      res.writeHead(200);
      res.end('ok');
      return;
    }
    if (req.url === '/__log') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(state));
      return;
    }
    if (req.url === '/__reset') {
      state.main = [];
      state.summaryCalls = 0;
      state.emitted = [];
      res.writeHead(200);
      res.end('ok');
      return;
    }
    if (!req.url.endsWith('/chat/completions')) {
      res.writeHead(404);
      res.end('nf');
      return;
    }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try {
      j = JSON.parse(body);
    } catch (e) {
      /* noop */
    }
    const msgs = Array.isArray(j.messages) ? j.messages : [];

    // ── 摘要请求：不记录为「主请求」，单独计数
    if (isSummaryRequest(msgs)) {
      state.summaryCalls++;
      return reply(res, { role: 'assistant', content: makeSummary() });
    }

    // ── 主请求：记录标记块
    const all = dump(msgs);
    const n = state.main.length;
    state.main.push({
      i: n,
      nMsgs: msgs.length,
      roles: msgs.map(m => m.role).join(','),
      chars: all.length,
      markers: Object.fromEntries(
        Object.entries(MARKERS).map(([k, v]) => [k, all.indexOf(v) >= 0])
      ),
      artifactSeen: all.indexOf(ARTIFACT) >= 0
    });

    // 第 1 轮：建文件（产生副作用 → 进入台账）。
    // 内容用中文而非 x*N：token 估算对 CJK 按 1.0/字、ASCII 只按 0.25/字，
    // 用中文才能用小体积稳定撑过压缩阈值。
    if (n === 0) {
      state.emitted.push('write_file');
      return reply(
        res,
        {
          role: 'assistant',
          content: '',
          tool_calls: [
            {
              id: 'call_1',
              type: 'function',
              function: {
                name: 'write_file',
                arguments: JSON.stringify({
                  file_path: ARTIFACT,
                  // 刻意写大：合成场景里 [原始需求] 块会原样复制用户消息、摘要本身也有数百 token，
                  // 若上下文总量不够大，固定注入块占比过高会被收缩护栏判为「没压够」而放弃压缩。
                  content: '这是压缩场景的产出文件。' + '占位内容'.repeat(1500)
                })
              }
            }
          ]
        },
        'tool_calls'
      );
    }

    // 第 2 轮起：纯文本收尾（无 tool_calls → agent loop 结束）
    return reply(res, {
      role: 'assistant',
      content: '已按你的要求创建了交付物文件 ' + ARTIFACT + '，任务完成，不再重复创建。'
    });
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-compaction on ' + PORT));
