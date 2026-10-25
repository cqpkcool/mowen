// 「四种文档 → 先转成 HTML → 再整理成模板」这条链专用假模型（2026-10-23 上传格扩格式后新增）。
//
// 与 fake_llm_resume_import.js 的分工：那一颗只演**整理**那一趟（convert/template/repair 三档、
// 不合格回贴重问）；这一颗要演的还有它前面那一段——PDF 逐页转图之后**视觉模型还原 HTML**那一趟。
// 于是它认两种请求，各回各的：
//   · pdf-restore：系统提示词是「你是 PDF → HTML 的还原工程师」，且用户消息里带着 image_url 块。
//     回一份**带 ```html 围栏**的完整 HTML（顺带把 tplimport 里那道剥围栏的口径端到端量一遍：
//     不剥的话下一步 Run 拿到的是带围栏的一坨，Classify 会把它判成成品文档之外的东西）。
//   · import：与那一颗同一套剧本（首轮交不合格数据被回贴、第二轮交合格那份），
//     工具名仍照后端下发的那一颗取，不自己猜档。
//
// 每一笔额外记两样只有它自己知道的事（断言侧的牙全在这儿）：
//   · images：这条用户消息里带了几张图。四类文档在这一格上的期望值不同——
//     **只有 PDF 该 >0**，HTML/Word/PPT 三条路都不许调模型带图（那三条是本地排版引擎转的）。
//     这一格若漂了（比如 PDF 那条路退化成「不带图发一次」），界面上完全看不出来。
//   · lastUserHead：用户消息的前若干字。断言侧用它认「这份文档的内容真的到了模型手上」
//     （docx/pptx/html 三趟要能搜到各自那枚源串；PDF 那一趟**搜不到**——它给的是图，不是字）。
//
// 用法：node fake_llm_resume_kinds.js <port>
// 端点与其余假模型同一套：GET /__hit · GET /__log · POST /__reset · POST /v1/chat/completions
const http = require('http');

const PORT = parseInt(process.argv[2] || '8452', 10);

// IMPORT_MARK 整理那一趟的身份语里那四个字（tplimport/prompt.go 两处 SystemPrompt 都有）。
// 只认「模板工程师」不认整句：2026-10-25 泛化把那句里的「这套简历模板助手」改成「这套模板助手」，
// 整句一漂这套装假模型就静默认不出自己该演哪条链（症状是后端报「没调用工具」，看着像产品坏了）。
const IMPORT_MARK = '模板工程师';
// RESTORE_MARK PDF 还原那一趟的身份语（tplimport/source.go 的 pdfSystemPrompt 开头）。
const RESTORE_MARK = '你是 PDF → HTML 的还原工程师';

// IMPORT_NAME 配套数据里的姓名。不与面板那份写死样例（张三）同名：
// 同名时分不出「数据格里是整理出来的那份」还是「仍是出厂那份样例」。
const IMPORT_NAME = '沈明月';

// RESTORED_MARK 只出现在「PDF 还原那一趟」交回来的 HTML 里。
// 它**不该**出现在最终落盘的模板上——落盘的那份是下面这一趟整理出来的 agentTemplate()，
// 而它若出现在盘上，说明「还原出来的 HTML 被原样落盘、整理那一趟根本没生效」。
const RESTORED_MARK = 'PDF-RESTORED-BY-VISION-9071';

// TEMPLATE_MARKER 只出现在整理那一趟交回来的模板里：盘上没有它 ⇒ convert 档没采用模型那份。
const TEMPLATE_MARKER = 'AGENT-IMPORTED-TEMPLATE-7311';

// goodData 合格的那一份配套数据（过 render.ValidateDocData 与 accept 那五道闸：basic.name 有值、experience 每条有 company/position）。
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
  customData: {},
  skillContent: 'TypeScript / React / Vite / 浏览器渲染',
  selfEvaluationContent: '擅长把复杂界面拆成可复用的部件。'
};

// badData 首轮交出去的那一份：没有 basic.name → Validate 判死并点名 basic.name。
const badData = {};

// agentTemplate convert 档交回来的模板：一处 {{.Basic.Name}}（过 LooksLikeTemplate 与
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

// restoredHtml PDF 还原那一趟的答复。**刻意带 ```html 围栏**（真模型十有八九这么回）：
// 不剥围栏，下一步 Run 拿到的正文以 "```html" 开头，Classify 与提示词都会认错，
// 而界面上那句回执看不出根因在哪一趟。
function restoredHtml() {
  return '```html\n<!DOCTYPE html><html><head><meta charset="utf-8">'
    + '<style>@page{size:A4;margin:0}body{font-family:sans-serif}</style></head><body>'
    + '<section><h1>' + RESTORED_MARK + '</h1><p>从页面图里认出来的那一行</p></section>'
    + '</body></html>\n```';
}

const CALLS = [];

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// imageCountOf 一条消息里 image_url 块的个数（PDF 那一趟的图走这儿）。
function imageCountOf(m) {
  if (!m || !Array.isArray(m.content)) return 0;
  return m.content.filter(p => p && p.type === 'image_url').length;
}

function systemText(msgs) {
  return (msgs || []).filter(m => m && m.role === 'system').map(textOf).join('\n');
}

function lastUserMsg(msgs) {
  for (let i = (msgs || []).length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'user') return msgs[i];
  }
  return null;
}

function toolFeedbackOf(msgs) {
  for (let i = (msgs || []).length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'tool') return textOf(msgs[i]);
  }
  return '';
}

function askedForToolName(j) {
  const t = (j.tools || [])[0];
  return (t && t.function && t.function.name) || '';
}

function toolCall(name, args) {
  return {
    role: 'assistant', content: '',
    tool_calls: [{ id: 'call_kinds_1', type: 'function', function: { name: name, arguments: JSON.stringify(args) } }]
  };
}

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
  const sys = systemText(msgs);
  const isImport = sys.indexOf(IMPORT_MARK) >= 0;
  const isRestore = sys.indexOf(RESTORE_MARK) >= 0;
  const um = lastUserMsg(msgs);
  const prompt = textOf(um);
  const images = imageCountOf(um);
  const toolName = askedForToolName(j);
  const feedback = toolFeedbackOf(msgs);

  let message;
  let kind = 'other';
  if (isRestore) {
    kind = 'pdf-restore';
    // 睡一会儿：断言侧要一个窗口确认「这一趟真的在跑」（面板那句 busyText 也是这个道理），
    // 更重要的是它给了 verify 侧一个能抓到中间态的时机。
    await new Promise(r => setTimeout(r, 900));
    message = { role: 'assistant', content: restoredHtml() };
  } else if (isImport) {
    kind = 'import';
    await new Promise(r => setTimeout(r, 1200));
    const firstRound = feedback === '';
    // 交不交模板按**后端下发的工具名**定（不自己猜档）：档判错时这里就交错，
    // 后端那句「工具名不对/没有交 template」把它接住，最终 400 —— 假模型不替后端掩盖错误。
    const wantTpl = toolName !== 'save_resume_data';
    const data = firstRound ? badData : goodData;
    message = toolCall(toolName, wantTpl ? { template: agentTemplate(), data: data } : { data: data });
  } else {
    message = { role: 'assistant', content: '（这一套假模型只演模板导入与 PDF 还原。）' };
  }

  CALLS.push({
    n: CALLS.length + 1,
    kind: kind,
    toolName: kind === 'import' ? toolName : '',
    firstRound: kind === 'import' ? (feedback === '') : null,
    // 图只对 PDF 那一趟有意义，但四类都要记：0 与「压根没记」在断言侧是两件事。
    images: images,
    // 只留前 4000 字：整条提示词里装着整份文档，记全了 /__log 会有几 MB。
    // ⚠ 4000 而不是 600：整理那一趟的提示词是「说明在前、文档在后」——
    // 光前面那段说明就有一千多字，600 会把整份文档切在窗外，于是「源串在不在模型输入里」
    // 这条断言对所有四类都搜不到（假绿/假红都出在这一格上，量不出东西）。
    userHead: prompt.slice(0, 4000),
    promptChars: prompt.length
  });

  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify({
    id: 'x', object: 'chat.completion', created: Date.now(), model: 'fake-resume-kinds',
    choices: [{ index: 0, message, finish_reason: message.tool_calls ? 'tool_calls' : 'stop' }],
    usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
  }));
}

if (require.main === module) {
  http.createServer(handle).listen(PORT, '127.0.0.1', () => console.log('fake-llm-resume-kinds on ' + PORT));
}

module.exports = {
  IMPORT_NAME, RESTORED_MARK, TEMPLATE_MARKER, goodData, agentTemplate, restoredHtml
};
