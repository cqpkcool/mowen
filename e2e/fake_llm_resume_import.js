// 「上传 HTML 文档 → 后台 agent 整理成模板」这条导入循环（internal/resume/tplimport）专用假模型。
//
// 它演的是这条链**唯一有意思的那一段**：一次强制工具调用 + 不合格就回贴重问。
// 剧本（按请求里已经出现过的东西推进，不靠全局计数——两次上传会共用同一个进程）：
//   · 会话里第一次被叫（请求里还没有 role=tool 的那条回贴）：交一份**不合格**的 data（`{}`，
//     于是通用校验 render.ValidateDocData 判「一个非空的值都没有」——2026-10-24 导入链通用化之后
//     不再拿「缺 basic.name」这类简历必填项当退回理由，见 tplimport/import.go 的 accept()）；
//   · 拿到回贴以后那一次：交合格的那一份。
// 一次就交对的话，这套 e2e 就量不到「不合格清单真的被回贴、模型真的被重问」这件事有没有牙
// （handler 侧那条 3 次调用的判据是替身模型，浏览器这一侧必须有一条真 HTTP 的）。
//
// 三档（convert / template / repair）由后端 Classify 定，假模型不自己猜：
// **读请求里下发的工具名**（save_resume_template 要交模板 + 数据，save_resume_data 只交数据），
// 名字取错了就按不合格回贴——这样「后端把档判错」在 e2e 里会露头，而不是被假模型顺手掩盖。
//
// 每次调用额外记两样，供断言侧核对（GET /__log）：
//   · reqSection：用户提示词里「## 用户的要求」那一段（面板那格 prompt 有没有真发出去，
//     只有在这儿量得出来；字段名对了但值是空的，界面上完全看不出来）；
//   · toolFeedback：上一条 role=tool 的正文（第二轮必须能在这儿看见回贴的那一句）。
//
// 延迟：每一跳都睡 1200ms。这不是模拟真模型的慢，而是给断言侧一个窗口去量
// 「同步等待期间面板上写着正在整理」那一句——不睡的话那一刻根本抓不到。
//
// 用法：node fake_llm_resume_import.js <port>
// 端点与 fake_llm_resume_tpl.js 同一套：GET /__hit · GET /__log · POST /__reset · POST /v1/chat/completions
const http = require('http');

const PORT = parseInt(process.argv[2] || '8450', 10);

// IMPORT_MARK 系统提示词里那句身份语里的四个字（tplimport/prompt.go 两处 SystemPrompt 都有它）。
// 认它而不是认 URL：这条链走的仍是 /v1/chat/completions，与画布执行期那两套假模型同一个入口。
// ⚠ 2026-10-25 泛化把整句里的「这套简历模板助手」改成「这套模板助手」，而旧那版认的是**整句**：
//    整句一漂，isImport 静默变 false ⇒ 假模型交一句文本、后端回「没有按要求调用 save_resume_data」，
//    看着像产品坏了。取「模板工程师」这四字：本链独有，且不随角色称呼改词。
const IMPORT_MARK = '模板工程师';

// IMPORT_NAME 配套数据里的姓名。**刻意不与面板那份写死样例（张三）同名**：
// 同名时分不出「数据格里是上传时整理出来的那份」还是「仍是出厂那份样例」，
// 而那一格正是这次改语义唯一对外可见的产物。
const IMPORT_NAME = '沈明月';

// PLAIN_ONLY / TEMPLATE_MARKER 两枚只属于一侧的串：
//   · PLAIN_ONLY 只出现在上传的那份成品文档里 → 盘上的模板若还带着它，说明原文被原样落盘、整理没生效；
//   · TEMPLATE_MARKER 只出现在假模型交回来的模板里 → 盘上的模板没有它，说明 convert 档没采用模型那份。
const PLAIN_ONLY = 'PLAIN-DOC-ONLY-5521';
const TEMPLATE_MARKER = 'AGENT-IMPORTED-TEMPLATE-7311';

// goodData 合格的那一份配套数据：过 tplimport accept() 那五道闸（通用校验有非空内容、
// 模板解析得过、渲染结果里看得见数据里的值；简历那一把业务尺已整族退役）。
const goodData = {
  basic: {
    name: IMPORT_NAME, title: '高级前端工程师', email: 'shenmingyue@example.com',
    phone: '13900000000', location: '杭州'
  },
  experience: [{
    company: '明镜科技', position: '高级前端工程师', date: '2019/03 - 至今',
    details: '主导组件库与构建链改造\n首屏渲染从 2.4s 压到 0.9s'
  }],
  projects: [{
    name: '可视化搭建平台', role: '技术负责人', date: '2021/01 - 2022/03',
    description: '把活动页搭建成本从三天压到两小时', link: ''
  }],
  customData: {
    // 一枚自定义栏目而不是空对象：中文键要能跟着配套数据走完「落盘 → 灌进数据格」这一趟
    // （面板写格前会 JSON.parse + 重排，中文键一旦被转义成 \uXXXX 就在这格里露出来）。
    '荣誉奖项': [{
      title: '年度技术突破奖', subtitle: '公司级', dateRange: '2023',
      description: '主导可视化搭建平台，把活动页搭建成本从三天压到两小时'
    }]
  },
  skillContent: 'TypeScript / React / Vite / 浏览器渲染',
  selfEvaluationContent: '擅长把复杂界面拆成可复用的部件。'
};

// badData 第一轮交出去的那一份：空对象 ⇒ render.ValidateDocData 判「一个非空的值都没有」
// （2026-10-24 通用化：导入链不再拿「缺 basic.name」这类简历必填项当退回理由，见 accept()）。
// 用空对象而不是「键名写错」，因为这条判据只在乎回路有没有牙，不在乎它模仿哪一种模型笔误。
const badData = {};

// agentTemplate convert 档交回来的那一份模板：一处 {{.Basic.Name}}（过 LooksLikeTemplate 与
// 「渲染出来找得到姓名」两道闸），样式内联、A4 尺寸，与内置那几套同形。
function agentTemplate() {
  return '<!DOCTYPE html><html><head><meta charset="utf-8"><style>'
    + '@page{size:A4;margin:0}.page{width:210mm;min-height:297mm;font-family:sans-serif}'
    + '</style></head><body><div class="page">'
    + '<h1>{{.Basic.Name}}</h1><p>{{.Basic.Title}} · {{.Basic.Location}}</p>'
    + '{{range .Experience}}<div><strong>{{.Company}}</strong> {{.Position}}<span>{{.Date}}</span></div>{{end}}'
    + '{{range .Projects}}<div>{{.Name}}：{{.Description}}</div>{{end}}'
    + '<div>{{.SkillContent}}</div>'
    + '<p>' + TEMPLATE_MARKER + '</p>'
    + '</div></body></html>';
}

const state = { calls: [] };

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

function systemText(msgs) {
  return (msgs || []).filter(m => m && m.role === 'system').map(textOf).join('\n');
}

function lastUser(msgs) {
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'user') return textOf(msgs[i]);
  }
  return '';
}

// sectionOf 取 markdown 小节的那一段正文（从这一条标题到下一条标题）。
// 断言侧要核对的是「面板那一格的值有没有被贴进提示词」，按小节取比整条 prompt 记账小两个数量级。
function sectionOf(prompt, title) {
  const i = prompt.indexOf(title);
  if (i < 0) return '';
  const rest = prompt.slice(i + title.length);
  const j = rest.indexOf('\n## ');
  return (j < 0 ? rest : rest.slice(0, j)).trim();
}

// toolFeedbackOf 上一条 role=tool 的正文：后端把不合格清单回贴给模型的那一句。
function toolFeedbackOf(msgs) {
  for (let i = (msgs || []).length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'tool') return textOf(msgs[i]);
  }
  return '';
}

// askedForToolName 请求里下发的那颗工具名（只有这一颗，见 ToolSpecs）。
function askedForToolName(j) {
  const t = (j.tools || [])[0];
  return (t && t.function && t.function.name) || '';
}

// askedToolNames 请求里下发的**全部**工具名，按下发次序。
// 为什么要单独记这一笔：面板上那枚「这一趟允许调用的工具」旋钮（2026-10-27）把用户勾中的
// 只读工具并进下发清单，而这件事在界面上完全看不见——字段名写对了、值却是空的，
// 页面上那几颗 chip 照样是勾着的。只有替身这一侧数得出「真下发了几颗」。
// ⚠ 第一位仍是那颗输出工具（withTools 把白名单 append 在后面），所以上面那一函数不受影响。
function askedToolNames(j) {
  return (j.tools || []).map(function (t) { return (t && t.function && t.function.name) || ''; })
    .filter(function (n) { return n !== ''; });
}

function toolCall(name, args) {
  return {
    role: 'assistant', content: '',
    tool_calls: [{ id: 'call_import_1', type: 'function', function: { name: name, arguments: JSON.stringify(args) } }]
  };
}

// importReply 整理那一趟的应答：交不交模板按**后端下发的工具名**定（而不是自己猜一档）——
// 档判错时这里就会交错，后端那句「工具名不对/没有交 template」把它接住，最终 400，假模型不替后端把错掩盖掉。
// 第一轮交那份空的（过不了通用校验），收到回贴的第二轮才交合规的那一份。
//
// 导出给 fake_llm_resume_tpl.js 复用：那一套管「跑画布」，可它最后一幕要上传一份自己的模板。
// 这条剧本只许有一份——抄第二份就会漂，而漂了以后先在假模型里认不出这条链，
// 落到现场是后端那句「没有按要求调用 save_resume_data 工具」，看着像产品坏了。
function importReply(j) {
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const toolName = askedForToolName(j);
  const firstRound = toolFeedbackOf(msgs) === '';
  const wantTpl = toolName !== 'save_resume_data';
  const data = firstRound ? badData : goodData;
  const args = wantTpl ? { template: agentTemplate(), data: data } : { data: data };
  return toolCall(toolName, args);
}

const CALLS = [];

async function handle(req, res) {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (req.url === '/__log') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ calls: CALLS }));
    return;
  }
  if (req.url === '/__reset') { CALLS.length = 0; res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* 坏请求不记账 */ }
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const prompt = lastUser(msgs);
  const isImport = systemText(msgs).indexOf(IMPORT_MARK) >= 0;
  const toolName = askedForToolName(j);
  const feedback = toolFeedbackOf(msgs);

  let message;
  if (!isImport) {
    // 不是这条链的调用：这套件里不该出现，交一句文本并记成 other，让断言侧看得见。
    message = { content: '（这一套假模型只演模板导入。）' };
  } else {
    await new Promise(r => setTimeout(r, 1200));
    message = importReply(j);
  }

  CALLS.push({
    n: CALLS.length + 1,
    kind: isImport ? 'import' : 'other',
    toolName: toolName,
    // 下发清单的全貌（见 askedToolNames）：勾选那颗旋钮唯一的可见证据。
    toolNames: isImport ? askedToolNames(j) : [],
    firstRound: isImport ? (feedback === '') : null,
    reqSection: isImport ? sectionOf(prompt, '## 用户的要求') : '',
    // 回贴正文只留前 400 字：断言侧要在这儿核对「回贴真的把不合格清单原话带回来了」，
    // 记整段会把 /__log 撑成几十 KB（那一趟提示词里装着用户整份文档）。
    feedbackHead: feedback.slice(0, 400),
    feedbackChars: feedback.length,
    promptChars: prompt.length
  });

  if (req.method === 'POST' && j.stream) {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
    res.write('data: [DONE]\n\n');
    res.end();
    return;
  }
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify({
    id: 'x', object: 'chat.completion', created: Date.now(), model: 'fake-resume-import',
    choices: [{ index: 0, message, finish_reason: message.tool_calls ? 'tool_calls' : 'stop' }],
    usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
  }));
}

if (require.main === module) {
  http.createServer(handle).listen(PORT, '127.0.0.1', () => console.log('fake-llm-resume-import on ' + PORT));
}

// importReply 一并导出：画布那一套假模型（fake_llm_resume_tpl.js）最后一幕要上传一份自己的模板，
// 整理的剧本只许有这一份（理由见函数上面那段）。
module.exports = { IMPORT_MARK, IMPORT_NAME, PLAIN_ONLY, TEMPLATE_MARKER, goodData, agentTemplate, importReply };
