// 「简历模板助手」出厂画布（resume-template）专用假模型：它演的是**这一张画布存在的理由**。
//
// 剧本两幕，按上下文里已经出现过的东西推进（与 fake_llm_resume.js 同一套机制）：
//   · 成稿环 [思考（整理简历素材）]：只发读侧调用（list_dir → read_file），第三轮换成语句正文
//     ——这一格的白名单**没有 write_file**，盘上 resume.json 的唯一写者是下一格；
//   · 约束格 [约束生成（合模板 JSON）]：第一次交一份「顶层键名模板引用不到」的 JSON
//     （`experience` 写成带空格的 `work experience`），被 render.ValidateDocData 当场判死；
//     重问那一次才交合规的那一份，而且**裹在 ```json 围栏里、前后各带一句说明**——这正是要验的两种「对但歪」；
//   2026-10-23 裁定「不需要验证」后这张画布**没有验收格**（出厂种子 7 节点 / 7 边），
//   判定语义的回炉那条由 Go 单测 TestSeedResumeTemplateCanvas 钉，本套不靠失败多烧一轮。
//
// 渲染并导出那一格一次模型都不调（吃上游 JSON + 上游模板，转 pdf/docx/pptx 走 export 那三条出口），
// 所以这一轮里假模型只被叫 5 次：三次成稿 + 两次约束。
//
// 两枚会调模型的节点靠什么区分：**约束那两轮的判据在 user 正文里**（提示词由 constraintPrompt
// 现搭，「严格照给定的 JSON 格式输出」/「上一轮输出的 JSON 不合格」两句互斥），
// 成稿环靠 system 里那句「只做素材的收拢与整理」（节点系统提示词的固定文案）。
//
// 用法：node fake_llm_resume_tpl.js <port>
// 端点同 fake_llm_resume.js：GET /__hit · GET /__log · POST /__reset · POST /v1/chat/completions
const http = require('http');
// 整理（tplimport）那条链的剧本住在隔壁那套件里，这里只借不抄：本套最后一幕要上传一份自己的模板，
// 而两各抄一份的后果是先在假模型里认不出这条链、再由后端报一句「没有按要求调用工具」，看着像产品坏了。
const IMP = require('./fake_llm_resume_import.js');

const PORT = parseInt(process.argv[2] || '8448', 10);

// ───────────────────────────────────────────────────────── 夹具常量（导出给断言侧）
const RESUME_NAME = '张三';
const RESUME_TITLE = '高级后端工程师';
// 素材里出现的那家公司：断言侧拿它验「内容与素材一致、没编造」。
const RESUME_COMPANY = '某科技有限公司';

// 产物文件名。**交付物一律落在以文件名主干命名的子目录里**（落盘名写 `{__fileStem__}`，取值就是模型
// 在那份数据顶层起好的 `__fileStem__`；2026-10-26 裁定：不再跟「数据里必须有一条姓名」走），
// 夹具里那一枚起的正是 张三，所以除素材以外的六份都带 `张三/` 前缀：
//   · json / template：约束那一格按 jsonName / templateName 落盘；
//   · html：渲染并导出那一格按 htmlName 落盘；
//   · pdf / docx / pptx：同一格转出来，与网页简历**同目录、同主干**（主干 = htmlName 去扩展名）。
// 断言侧另外逐条核对「工作目录本层不许散落 resume.* 那几个通用名」——散落本层就是分目录根本没生效。
const RESUME_DIR = RESUME_NAME;
const FILES = {
  material: 'material.md',
  dir: RESUME_DIR,
  json: RESUME_DIR + '/' + RESUME_DIR + '.json',
  template: RESUME_DIR + '/' + RESUME_DIR + '-template.html',
  html: RESUME_DIR + '/' + RESUME_DIR + '.html',
  pdf: RESUME_DIR + '/' + RESUME_DIR + '.pdf',
  docx: RESUME_DIR + '/' + RESUME_DIR + '.docx',
  pptx: RESUME_DIR + '/' + RESUME_DIR + '.pptx'
};
// 旧形状（渲染与转换分两格时）落在本层的那几个通用名：断言侧拿它验「没有回头路」。
const FLAT_FILES = ['resume.json', 'resume-template.html', 'resume.html', 'resume.pdf', 'resume.docx', 'resume.pptx'];

// 成稿环出厂白名单（与 dao.ResumeTplDraftToolNames 同一份，断言侧逐枚核对）。
// pdf_to_markdown 仍保留：附件上传的 PDF 已自动内联正文，此工具用于读取工作区路径下的 PDF。
const DRAFT_TOOLS = ['list_dir', 'read_file', 'doc_read', 'doc_extract_text', 'pdf_to_markdown'];

// resume.json 的内容：字段名照 render.ResumeRenderData 那份数据契约，一个字母都不改。
//
// 顶层那枚 `__fileStem__` 是 2026-10-26 裁定的那一手：输出文件名主干由模型在整理成稿这一刻起好，
// 写成一份保留键（约束节点的提示词点名要它）。工程侧落盘前整键摘掉，所以断言侧验的是
// 「盘上那份 .json 里没有这一枚键」而不是「数据里有它」。
const resumeData = {
  __fileStem__: RESUME_NAME,
  basic: {
    name: RESUME_NAME, title: RESUME_TITLE,
    email: 'zhangsan@example.com', phone: '138-0000-0000',
    location: '上海', birthDate: '1995/03', employementStatus: '在职',
    githubKey: '', githubUseName: 'zhangsan-dev', photo: ''
  },
  experience: [{
    company: RESUME_COMPANY, position: '高级后端工程师', date: '2020/07 - 至今',
    details: '主导订单交易系统重构，单机 QPS 从 2k 提升至 15k\n推动核心服务容器化与 Kubernetes 落地，发布效率提升 60%'
  }],
  projects: [{
    name: '高并发支付网关', role: '技术负责人', date: '2022/01 - 2023/06',
    description: '设计低延迟支付清结算链路，平均端到端时延小于 50ms', link: ''
  }],
  certificates: [],
  publications: [],
  customData: {},
  skillContent: 'Go、Java、Kubernetes、MySQL、Redis、Kafka、分布式系统、高并发架构',
  selfEvaluationContent: '八年后端研发经验，擅长高并发、稳定性建设与团队技术规划。',
  menuSections: [],
  globalSettings: {
    themeColor: '#2563eb', fontFamily: 'Microsoft YaHei', baseFontSize: '12pt',
    pagePadding: '12mm', paragraphSpacing: '6pt', lineHeight: 1.5,
    sectionSpacing: '10pt', headerSize: '16pt', subheaderSize: '13pt',
    useIconMode: false, centerSubtitle: false, autoOnePage: false, dateFormat: 'YYYY/MM'
  }
};

// 第一次交出去的那一份：把顶层键 `experience` 写成带空格的 `work experience`。
// 泛化之后闸门只剩结构级判据（2026-10-25 用户裁定）：模板没引用的键**照收**、引用到而没写的栏目
// **只提醒不拦路**——所以旧那一手（写成 `experiences`）现在过得了闸门，拦不住任何东西。
// 仍然拦得住的那一手是「顶层键名模板引用不到」（docKeyOK：不许空格/点/括号/数字开头）：
// 收下它，模板里那句 {{.experience}} 永远取不到值，盘上是一份工作经历整段消失的简历，而每一步回执都是绿的。
const badData = (() => {
  const d = Object.assign({}, resumeData);
  d['work experience'] = d.experience;
  delete d.experience;
  return d;
})();

// 重问那一次的正文：**合规的 JSON 裹在围栏里、前后各带一句说明**。
// 校验前要先过 extractJSONObject，所以这一份同时验了「剥围栏」那一手（两种「对但歪」一起演）。
const goodPayload = '好的，这是按模板整理后的简历数据：\n```json\n' + JSON.stringify(resumeData, null, 2) +
  '\n```\n如果还要补充经历，把内容发我即可。';

// 成稿环第三轮的正文：把素材按栏目列全（下一格 constraintPrompt 的「输入」就是这段）。
const draftText = [
  'basic：姓名 ' + RESUME_NAME + '，职位 ' + RESUME_TITLE + '，所在地 上海，电话 138-0000-0000，邮箱 zhangsan@example.com，求职状态 在职',
  'experience：' + RESUME_COMPANY + ' · 高级后端工程师（2020/07 - 至今）',
  '  - 主导订单交易系统重构，单机 QPS 从 2k 提升至 15k',
  '  - 推动核心服务容器化与 Kubernetes 落地，发布效率提升 60%',
  'projects：高并发支付网关 · 技术负责人（2022/01 - 2023/06），设计低延迟支付清结算链路，平均端到端时延小于 50ms',
  'skillContent：Go、Java、Kubernetes、MySQL、Redis、Kafka、分布式系统、高并发架构',
  'selfEvaluationContent：八年后端研发经验，擅长高并发、稳定性建设与团队技术规划。'
].join('\n');

// 素材文件的内容：断言侧用它写进工作目录，再验「产物里出现的公司 = 素材里的公司」。
const MATERIAL_TEXT = '# 口述素材\n\n' + draftText + '\n';

// ───────────────────────────────────────────────────────── 旁路调用的身份标记
// 约束格首次生成与重问的那两句判据（互斥，见文件头那段说明）。
const MARK_CONSTRAINT = '严格照给定的 JSON 格式输出';
const MARK_REPAIR = '上一轮输出的 JSON 不合格';
// 成稿环那枚思考节点系统提示词里的固定文案。
const MARK_DRAFT_SYSTEM = '只做素材的收拢与整理';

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

function countTool(msgs, name) {
  let n = 0;
  (msgs || []).forEach(m => {
    if (!m) return;
    const tcs = Array.isArray(m.tool_calls) ? m.tool_calls : [];
    tcs.forEach(tc => {
      const fn = (tc && tc.function) || {};
      if ((fn.name || (tc && tc.name)) === name) n++;
    });
    if (m.role === 'tool' && m.name === name) n++;
  });
  return n;
}

function toolCall(id, name, args) {
  return { id: id, type: 'function', function: { name: name, arguments: JSON.stringify(args) } };
}

function writeHead(res, stream) {
  if (stream) {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
    return;
  }
  res.writeHead(200, { 'Content-Type': 'application/json' });
}

function send(res, stream, message) {
  if (!stream) {
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: 'fake-resume-tpl',
      choices: [{ index: 0, message, finish_reason: message.tool_calls ? 'tool_calls' : 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
    return;
  }
  const chunk = (delta, finish) => {
    res.write('data: ' + JSON.stringify({
      id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake-resume-tpl',
      choices: [{ index: 0, delta: delta, finish_reason: finish || null }]
    }) + '\n\n');
  };
  if (message.tool_calls) {
    message.tool_calls.forEach((tc, i) => {
      const args = JSON.stringify(tc.function.arguments ? JSON.parse(tc.function.arguments) : {});
      chunk({ role: 'assistant', content: '' });
      for (let p = 0; p < args.length; p += 32) {
        const one = { index: i, function: { arguments: args.slice(p, p + 32) } };
        if (p === 0) { one.id = tc.id; one.type = 'function'; one.function.name = tc.function.name; }
        chunk({ tool_calls: [one] });
      }
    });
    chunk({}, 'tool_calls');
  } else {
    const content = String(message.content || '');
    chunk({ role: 'assistant', content: '' });
    for (let p = 0; p < content.length; p += 24) chunk({ content: content.slice(p, p + 24) });
    chunk({}, 'stop');
  }
  res.write('data: [DONE]\n\n');
  res.end();
}

async function handle(req, res) {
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
  try { j = JSON.parse(body); } catch (e) { /* 坏请求不记账 */ }
  const msgs = Array.isArray(j.messages) ? j.messages : [];
  const stream = !!j.stream;
  const prompt = lastUser(msgs);

  let message;
  let role = 'main';
  let step = 'main';
  if (systemText(msgs).indexOf(IMP.IMPORT_MARK) >= 0) {
    // 上传整理那一趟：面板上「上传模板」/本套第六幕走的是 tplimport 那条链，同一个 baseUrl、同一个假模型。
    // 认system 里的身份语（不是 URL），应答整份借隔壁那套件的 importReply——剧本只许有一份。
    role = 'import';
    step = 'import';
    message = IMP.importReply(j);
  } else if (prompt.indexOf(MARK_REPAIR) >= 0) {
    step = 'constraint_good';
    message = { content: goodPayload };
  } else if (prompt.indexOf(MARK_CONSTRAINT) >= 0) {
    step = 'constraint_bad';
    // 故意交那份「键名自己发明」的：裸 JSON、不带围栏（第一次连围栏都省了，最贴近真实漏法）。
    message = { content: JSON.stringify(badData, null, 2) };
  } else if (systemText(msgs).indexOf(MARK_DRAFT_SYSTEM) >= 0) {
    const mainSoFar = state.calls.filter(c => c.role === 'main').length;
    if (mainSoFar > 8) {
      step = 'bailout';
      message = { content: '剧本未按时推进，收住，不再调用工具。' };
    } else if (countTool(msgs, 'list_dir') === 0) {
      step = 'draft_ls';
      message = {
        role: 'assistant', content: '先看看工作目录里有哪些素材。',
        tool_calls: [toolCall('call_ls', 'list_dir', { target_directory: '' })]
      };
    } else if (countTool(msgs, 'read_file') === 0) {
      step = 'draft_read';
      message = {
        role: 'assistant', content: '把工作目录里那份素材读出来。',
        tool_calls: [toolCall('call_read', 'read_file', { target_file: FILES.material })]
      };
    } else {
      step = 'draft_done';
      // 只把整理结果写在正文里：这一格没有 write_file，也不该有（resume.json 的唯一写者是下一格）。
      message = { content: draftText };
    }
  } else {
    // 认不出阶段：兜底发一句文本，不让整轮卡死（真出这种说明系统提示词被改了）。
    step = 'unknown';
    message = { content: '（无法识别当前阶段，交出当前结果。）' };
  }

  state.calls.push({ n: state.calls.length + 1, role, step, stream: !!stream, promptChars: prompt.length });

  writeHead(res, stream);
  send(res, stream, message);
}

if (require.main === module) {
  http.createServer(handle).listen(PORT, '127.0.0.1', () => console.log('fake-llm-resume-tpl on ' + PORT));
}

module.exports = {
  RESUME_NAME, RESUME_TITLE, RESUME_COMPANY, RESUME_DIR, FILES, FLAT_FILES, DRAFT_TOOLS,
  resumeData, badData, goodPayload, draftText, MATERIAL_TEXT,
  MARK_CONSTRAINT, MARK_REPAIR, MARK_DRAFT_SYSTEM
};
