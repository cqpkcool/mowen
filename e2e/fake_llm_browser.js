// 第 18 轮 Q-6：只服务「生成站点工作流」那一路的假模型。
//
// 与 fake_llm_steps.js 同一套 SSE 形状（delta.tool_calls 分片 + finish_reason），区别在两件事：
//   1) 发的是 browser_* 一族——真的经 tool/nuphus 那 19 个工具落到常驻 Chrome 上，
//      在本地假 BOSS 站（fake_board.js 的 /jobs/:id 那张申请表单）把投递流程走一遍；
//   2) 收尾交出一份 JSON 数组，正是 workflow.site_flow_gen.go 的 parseSiteFlowSteps 要读的形状。
//
// 为什么按「上下文里已经出现过几次工具调用」决定下一步（而不是按请求序号）：
// 一轮里除主步骤外还可能插入别的模型调用，按序号排的剧本会错位（fake_llm_steps.js 顶部记过同一件事）。
//
// 剧本刻意与「这个站真长什么样」逐字对上：fake_board 的表单字段 id 只有 #first_name / #last_name /
// #email / #phone / input[type=file] / #submit_app，回执页只多一枚 #apply_thanks；
// 选错一枚的话真 Chrome 会点不到东西，于是这条链在生成那一步就红，而不是等到回放才发现。
//
// 第 29 轮 N-13：剧本里那枚入口网址改成从提示词现读（planFor / jobUrlFromMsgs），不再钉死 9001。
// 需求那句是「一个招聘源适配一份工作流」，画布上长第二枚招聘源（同一个站、另一个职位页）之后，
// 假模型要是照旧只回 9001，两枚节点存下来的序列就会是同一份——那正是这一族最像成功的假法：
// 库里两行、界面两枚绿角标，回放出来却投的是同一个职位。于是网址跟着提示词走，
// 「一个招聘源一份」才有外部证据（e2e 第 17 节 17o 那两支各逐字比对自己那一枚的剧本）。
//
// 用法：node fake_llm_browser.js <port>
// 端点：GET /__hit 就绪闸 · GET /__plan 那份剧本（?url= 指定入口网址，缺省回落到 9001；
//       e2e 拿它逐字比对库里存下来的序列）· GET /__log 每步的选择 ·
//       GET /__skip_upload?on=1|0 抽掉/装回「上传简历」那一步 · POST /v1/chat/completions 对话
// 环境变量（一律 ASCII，走进程环境不进命令行）：
//   MOWEN_FAKE_BOARD_BASE   假站基址（默认 http://127.0.0.1:8360）
//   MOWEN_FAKE_RESUME_NAME  简历文件名（相对绑定员工的工作目录，默认 resume-e2e.txt）
//   MOWEN_FAKE_BROWSER_DELAY 每步回包前的等待毫秒（默认 300，给 Chrome 留出导航时间）
const http = require('http');

const PORT = parseInt(process.argv[2] || '8417', 10);
const BOARD = process.env.MOWEN_FAKE_BOARD_BASE || 'http://127.0.0.1:8360';
// 提示词里「入口网址」那一格空着时的回落值。正常生成轮永远走现读那一条，这一枚只兜底
// （比如界面那条聊天没带任务文本就进来问一句话）。
const JOB_URL = BOARD + '/jobs/9001';
const RESUME = process.env.MOWEN_FAKE_RESUME_NAME || 'resume-e2e.txt';
const STEP_DELAY_MS = parseInt(process.env.MOWEN_FAKE_BROWSER_DELAY || '300', 10);

// 九步剧本：[工具名, 这一布一句话说明, 参数]。
// 第一步必须是 browser_navigate（judgeSiteFlowRun 第四道闸要认它），最后一步是读回执。
//
// browser_click 之后为什么必须插一步 browser_wait_for：提交那张表单会换一份页面文档，
// 紧跟着的 browser_extract 有落在「旧文档已废、新文档还没挂上来」那道缝里的风险。
// 实测过一次拿 list_tabs 当节拍：它确实不碰执行上下文，但完全不等待——
// 那一趟 extract 读回来的是表单页那段「First name / Email / Apply now」，站点明明收了件，
// 摘要里那句「站点最后一步给的文本」却不是回执。所以这里等 #apply_thanks（只有回执页有），
// 等它挂上来再读：判据「摘要带上站点原话」这才不靠运气。
//
// planFor 只有第一步的 url 由提示词决定，其余八步是这一族表单的形状。参数仍交数字
// （timeout_ms）：parseSiteFlowSteps 的 stringifyArgs 会把 JSON 里的数字转成文本，
// 剧本这边先转反而会绕开那条被验的行为。
function planFor(url) {
  return [
    ['browser_navigate', '打开职位投递页', { url: url || JOB_URL }],
    ['browser_type', '填名', { selector: '#first_name', text: 'zhang' }],
    ['browser_type', '填姓', { selector: '#last_name', text: 'san' }],
    ['browser_type', '填邮箱', { selector: '#email', text: 'zs@example.com' }],
    ['browser_type', '填电话', { selector: '#phone', text: '13800000000' }],
    ['browser_upload', '上传简历', { selector: 'input[type=file]', file_path: RESUME }],
    ['browser_click', '把表单提交出去', { selector: '#submit_app' }],
    ['browser_wait_for', '等回执页挂上来', { selector: '#apply_thanks', timeout_ms: 8000 }],
    ['browser_extract', '读站点给的回执', {}]
  ];
}

// flowSteps 摊成收尾那句 JSON 数组（键名 tool/summary/args 就是 parseSiteFlowSteps 认的那三个）。
function flowSteps(url) {
  return JSON.stringify(curPlan(url).map(function (p) {
    return { tool: p[0], summary: p[1], args: p[2] };
  }));
}

const state = { steps: [] };

// SKIP_UPLOAD 第 23 轮 N-10 的开关：抽掉剧本里「上传简历」那一步，其余八步照旧真的执行。
// 这一档只为差分那一条判据服务——「钉住了简历、序列却没带附件」得能在没有模型的出厂跑里量出来。
let SKIP_UPLOAD = false;

// curPlan 当前这一趟照哪份剧本走（发工具调用与收尾那份 JSON 数组必须同源，两边不许各滤一次）。
function curPlan(url) {
  const p = planFor(url);
  return SKIP_UPLOAD ? p.filter(function (s) { return s[0] !== 'browser_upload'; }) : p;
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

// jobUrlFromMsgs 从这一轮的上下文里现读「入口网址」那一格（workflow.site_flow_gen.go 的
// siteFlowTask 把它写成一行 `入口网址：<url>`）。取最后一次命中：任务文本每轮都在末尾，
// 而历史消息里可能出现别的节点的那一句。content 两种形态都认（字符串 / [{type,text}] 分片）。
function jobUrlFromMsgs(msgs) {
  let hit = '';
  (msgs || []).forEach((m) => {
    if (!m) return;
    let text = '';
    if (typeof m.content === 'string') text = m.content;
    else if (Array.isArray(m.content)) {
      text = m.content.map((p) => (p && typeof p.text === 'string' ? p.text : '')).join('');
    }
    const re = /入口网址：([^\s\n]+)/g;
    let mm;
    while ((mm = re.exec(text)) !== null) hit = mm[1];
  });
  return hit;
}

// countToolCalls 数上下文里出现过的工具调用次数：assistant.tool_calls 与 role:'tool' 的结果
// 两种形态都认（与 fake_llm_steps.js 同一理由：老轮次的调用会被 tool_prune 收掉）。
function countToolCalls(msgs) {
  let calls = 0;
  let results = 0;
  (msgs || []).forEach((m) => {
    if (!m) return;
    if (Array.isArray(m.tool_calls)) calls += m.tool_calls.length;
    if (m.role === 'tool') results += 1;
  });
  return Math.max(calls, results);
}

function writeHead(res) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    Connection: 'keep-alive'
  });
}

function chunk(res, delta, finish) {
  res.write(
    'data: ' +
      JSON.stringify({
        id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake-browser',
        choices: [{ index: 0, delta: delta, finish_reason: finish || null }]
      }) +
      '\n\n'
  );
}

function emitToolCall(res, id, name, argsObj) {
  const args = JSON.stringify(argsObj);
  chunk(res, { role: 'assistant', content: '' });
  const pieces = [];
  for (let i = 0; i < args.length; i += 32) pieces.push(args.slice(i, i + 32));
  if (!pieces.length) pieces.push('');
  pieces.forEach((p, i) => {
    const tc = { index: 0, function: { arguments: p } };
    if (i === 0) {
      tc.id = id;
      tc.type = 'function';
      tc.function.name = name;
    }
    chunk(res, { tool_calls: [tc] });
  });
  chunk(res, {}, 'tool_calls');
}

/** fullCompletion 非流式那一份回包：一次交齐，形状与 OpenAI 的 chat.completion 一致。
 *  带工具调用时 finish_reason 必须是 tool_calls（客户端据此续下一轮），收尾那一次才是 stop + 正文。
 *  arguments 仍按字符串交（真服务就是这么发的），别让两种形态各自演化。
 */
function fullCompletion(step, k, url) {
  const msg = { role: 'assistant' };
  let finish = 'stop';
  if (step) {
    msg.content = null;
    msg.tool_calls = [{
      id: 'call_sf_' + k,
      type: 'function',
      function: { name: step[0], arguments: JSON.stringify(step[2]) }
    }];
    finish = 'tool_calls';
  } else {
    msg.content = flowSteps(url);
  }
  return {
    id: 'x', object: 'chat.completion', created: Date.now(), model: 'fake-browser',
    choices: [{ index: 0, message: msg, finish_reason: finish }],
    usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
  };
}

function emitText(res, text) {
  chunk(res, { role: 'assistant', content: '' });
  for (let i = 0; i < text.length; i += 24) {
    chunk(res, { content: text.slice(i, i + 24) });
  }
  chunk(res, {}, 'stop');
}

function planUrlParam(rawUrl) {
  const q = String(rawUrl || '').split('?')[1] || '';
  const parts = q.split('&');
  for (let i = 0; i < parts.length; i++) {
    const kv = parts[i].split('=');
    if (kv[0] === 'url' && kv[1]) return decodeURIComponent(kv[1]);
  }
  return '';
}

http
  .createServer(async (req, res) => {
    const path = String(req.url || '').split('?')[0];
    if (path === '/__hit') { res.writeHead(200); res.end('ok'); return; }
    if (path === '/__plan') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(flowSteps(planUrlParam(req.url)));
      return;
    }
    if (path === '/__log') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(state));
      return;
    }
    if (path === '/__reset') { state.steps = []; res.writeHead(200); res.end('ok'); return; }
    if (path === '/__skip_upload') {
      SKIP_UPLOAD = String(req.url || '').indexOf('on=1') >= 0;
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ skip_upload: SKIP_UPLOAD, steps: curPlan(JOB_URL).length }));
      return;
    }
    if (!path.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* 解不出来也照旧走剧本，别把这一轮卡死 */ }
    const msgs = Array.isArray(j.messages) ? j.messages : [];
    const url = jobUrlFromMsgs(msgs);

    const k = countToolCalls(msgs);
    const plan = curPlan(url);
    const step = k < plan.length ? plan[k] : null;
    state.steps.push({ at: k, tool: step ? step[0] : 'final_text', url: url });

    // 两种形态都得答：界面那条聊天走 SSE，后台那一整轮（RunForWorkerAsync → loop 引擎）走的是客户端
    // Chat()，它把 req.Stream 强制置 false（client/impl/openai_compat.go 的 Chat），响应要能被 parseFull
    // 一次读完。只发 SSE 的话 parseFull 会把整串 data: {...} 当 JSON 解，生成那一路当场 error
    // 「响应不是合法 JSON」，一个浏览器工具都落不了地。
    if (!j.stream) {
      await sleep(STEP_DELAY_MS);
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(fullCompletion(step, k, url)));
      return;
    }

    writeHead(res);
    await sleep(STEP_DELAY_MS);
    if (step) {
      emitToolCall(res, 'call_sf_' + k, step[0], step[2]);
    } else {
      // 收尾只交那一份 JSON 数组：agentloop 看到没有 tool_calls 就结束这一轮，
      // run.LastOutput 就是这句话原文（parseSiteFlowSteps 把它存成序列）。
      emitText(res, flowSteps(url));
    }
    res.write('data: [DONE]\n\n');
    res.end();
  })
  .listen(PORT, '127.0.0.1', () => console.log('fake-llm-browser on ' + PORT + ' default_job=' + JOB_URL));
