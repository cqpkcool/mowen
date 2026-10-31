// 「上下文用量」面板套件专用假模型（非流式）。
//
// 与 fake_llm_compaction.js 的分工只有两处：
//   1. usage.prompt_tokens 必须报一个**与本次请求规模成比例**的数。仓库里其余十一个假模型
//      全都回 1，于是面板顶部永远显示 0.0%、「估算误差」永远是一个荒谬的大数 ——
//      「百分比算错了分母」「误差行拿旧值凑」这两类回归在 1 面前根本看不出来。
//      这份假模型报的数与 Go 侧估算同源不同式（CJK 1.0/字、其余 0.28/字），
//      所以误差会是几个百分点这种量级，误差那一行才有牙。
//   2. 剧本按「本会话里是否已出现过 tool 结果」决定这一轮是建文件还是收尾，
//      不按全局请求序号 —— 本套件同时驱动多个 worker，序号会把第二个 worker 当成第二轮。
//
// 用法：node fake_llm_usage.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 取记录 · POST /v1/chat/completions 对话
const http = require('http');
const PORT = parseInt(process.argv[2] || '8422', 10);

// 面板套件自建的产出文件名（与 verify_ctx_usage_panel.js 一致）
const ARTIFACT = 'ctx-usage-artifact.md';

const state = { main: [], summaryCalls: 0 };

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

// promptTokensOf 按字符类型给一个「像真的」用量：与 Go 估算器同一量级但不同实现，
// 这样面板上的「估算误差」是真的两把尺子之差，不是同一个数自减为 0。
//
// ⚠️ 必须连 `tools` 声明一起数：真实 provider 报的 prompt_tokens 含工具声明，
// 而 80 个工具的声明比整段对话还大一个量级。过去只数 messages，实测读数比水位小二十倍，
// 「估算误差」被这个缺口支配 —— 那既不是被测行为，也会让任何拿误差做的判据都失去意义。
function promptTokensOf(payload) {
  const s = JSON.stringify(payload.messages || []) + JSON.stringify(payload.tools || []);
  let cjk = 0;
  for (const ch of s) if (ch.charCodeAt(0) > 0x2e80) cjk++;
  return Math.max(64, Math.round(cjk + (s.length - cjk) * 0.28));
}

// isSummaryRequest 摘要器用自己的 system 提示词另发一次同步调用；不计入主请求。
function isSummaryRequest(msgs) {
  return (msgs || []).some(
    m => m && m.role === 'system' && String(m.content || '').indexOf('context-compression engine') >= 0
  );
}

// alreadyWorked 这一轮的活是不是已经干过了。两个痕迹任一成立即算干过：
//   · 请求里带 tool 结果 —— 正常路径；
//   · 请求里带 [历史摘要] —— **压缩过的那一轮就没有 tool 消息了**（模型节点上的压缩入口把
//     整段历史折进那份摘要，而摘要里点名了 ARTIFACT）。
// 只认第一条会踩这个坑：小预算那个员工第二轮请求里已经没有 tool 消息，于是假模型认为
// 「还没建文件」→ 再发一次 write_file → 工具结果再被折走 → 无限循环（本套件实机跑红过一次，
// 30 多秒内刷出几十次 write_file）。这条判据同时就是「压缩确实改变了被发出的那份请求」的证据。
function alreadyWorked(msgs, all) {
  return msgs.some(m => m && m.role === 'tool') || all.indexOf('[历史摘要]') >= 0;
}

// makeSummary ≥ summaryMinChars(200)，否则被判「退化」→ 走不到 fullReplace 摘要路径。
function makeSummary() {
  return [
    '## 1. Primary Request and Intent',
    '用户要求创建交付物文件并汇报完成情况。',
    '## 3. Files and Code Sections',
    '- ' + ARTIFACT + '：已创建的产出文件，内容是占位文本。',
    '## 8. Current Work',
    '刚刚用 write_file 创建了 ' + ARTIFACT + '，工具已返回成功。',
    '## 9. Optional Next Step',
    '直接汇报完成，不再重复创建同名文件。'
  ].join('\n');
}

function reply(res, message, usage, finish) {
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(
    JSON.stringify({
      id: 'x',
      object: 'chat.completion',
      created: Date.now(),
      model: 'fake',
      choices: [{ index: 0, message: message, finish_reason: finish || 'stop' }],
      usage: usage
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
    const pt = promptTokensOf(j);

    if (isSummaryRequest(msgs)) {
      state.summaryCalls++;
      return reply(res, { role: 'assistant', content: makeSummary() }, { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 });
    }

    state.main.push({ nMsgs: msgs.length, chars: dump(msgs).length, promptTokens: pt });

    const all = dump(msgs);
    // 收尾（无 tool_calls → agent loop 结束）的两种触发：干过活了，或这份假模型已经发过
    // 两次建文件调用（兜底闸，绝不让一个假剧本把套件拖成几十分钟的自转）。
    const wrote = state.main.filter(x => x.toolCall).length;
    if (alreadyWorked(msgs, all) || wrote >= 2) {
      return reply(
        res,
        { role: 'assistant', content: '交付物 ' + ARTIFACT + ' 已创建并完成核对。' },
        { prompt_tokens: pt, completion_tokens: 12, total_tokens: pt + 12 }
      );
    }

    // 首轮：写一个大文件（中文为主 —— token 估算对 CJK 按 1.0/字，小体积就能撑过 400 预算）。
    state.main[state.main.length - 1].toolCall = 'write_file';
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
                content: '这是上下文用量面板套件的产出文件。' + '占位内容'.repeat(1500)
              })
            }
          }
        ],
      },
      { prompt_tokens: pt, completion_tokens: 40, total_tokens: pt + 40 },
      'tool_calls'
    );
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-usage on ' + PORT));
