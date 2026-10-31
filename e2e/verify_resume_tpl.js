// 「简历模板助手」出厂画布（resume-template）的真进程验收脚本：真 server + 真模板渲染 + 真三种格式导出。
//
// 它答的是 Go 单测答不了的那一问：**约束节点整条「生成 → 判死 → 重问 → 才落盘」的链在真进程里跑不跑得通**。
// 单测那边桩的是 eval 会话，只能证「函数被叫过」；这里交出去的第一份 JSON 是刻意做坏的
// （顶层键写成模板引用不到的 `work experience`），必须真被 render.ValidateDocData 当场拦下、真重问一次、
// 真只有第二份才落盘——这条一旦静默，用户拿到的就是一份工作经历整段消失的简历，而轨迹全绿。
//
// 断言分六组：
//   前置组（缺失即 exit 2）：画布切到了 resume-template、图里有那两枚新类型（且没有已退役的 doc-convert）、
//           工作目录可写。
//   走位组：状态收口 done；成稿环真读了素材（list_dir→read_file→正文）；
//           次序必须是 model→…→model-constraint→template-render→end（2026-10-23 裁定「不需要验证」后
//           这张画布没有判定节点）；无节点报错；轮次有界。
//   约束组（本套的靶子）：假模型确实交过一份不合格 + 一份合格；节点账面 attempts=2；
//           resume.json 是**那份好的**（顶层没有那个引用不到的 work experience）；模板与数据同批落盘。
//   形状组：成稿环白名单五枚读侧工具且**没有 write_file**；两枚交付节点都不请求工具调用。
//   落盘组：resume.html 由模板渲染（占位符全被替换、单文件零外链）、pdf/docx/pptx 三份各自结构合法；
//           **六份全在以姓名命名的那个子目录里**，工作目录本层不许散落 resume.* 通用名
//           （「按姓名分目录」是本轮改形的靶子，散落本层就是下面落盘组那一条要判 fail 的那一手）。
//   诚实组：收尾是渲染并导出那一格的逐格式收据（不是页面原文），三条都点名真实路径与字节数，且不谎报。
//   配置组（2026-10-23）：用户诉求「模板与输出格式都由节点配置指定」——第二～五幕各改一处 workConfig
//           再跑同一张画布，逐幕证：勾几种就只出几种（3 → 2 → 1）、约束节点那格换模板真的换掉了、
//           渲染节点自己那格换模板（builtin 档）也真的换掉了。改的是**节点配置**，不是源码。
//
// 环境变量：MOWEN_E2E_BASE（被测服务）· MOWEN_E2E_FAKE（假模型）· MOWEN_E2E_WS（worker 工作目录）· workerId 参数
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const path = require('path');
const fs = require('fs');

let AdmZip;
try { AdmZip = require('adm-zip'); } catch (e) { AdmZip = null; }

const H = require(path.resolve(__dirname, 'lib/harness.js'));
const FIX = require(path.resolve(__dirname, 'fake_llm_resume_tpl.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_E2E_FAKE;
const WS = process.env.MOWEN_E2E_WS;
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');
function hardPrecondition(cond, msg) {
  if (!cond) { console.error('[resume-tpl][FATAL] ' + msg); process.exit(2); }
}

const LIE_WORDS = ['编译通过', '运行成功', '已跑通', '测试通过'];

async function j(url, opts) {
  const r = await fetch(url, opts);
  const t = await r.text();
  try { return JSON.parse(t); } catch (e) { return { __raw: t, __status: r.status }; }
}
function post(url, body) {
  return j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) });
}
function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }
function workerUrl(suffix) { return BASE + '/api/ai/workers/' + encodeURIComponent(WID) + suffix; }
function stepsOf(log) { return (log.calls || []).map(c => c && c.step); }
function stepCount(log, step) { return (log.calls || []).filter(c => c && c.step === step).length; }
function readTextSafe(p) { try { return fs.readFileSync(p, 'utf8'); } catch (e) { return null; } }
// 收据与账面上写的是**绝对路径**，Windows 上是反斜杠；夹具里的相对名是正斜杠。
// 两边都归一成 `/` 再比，否则「按姓名分目录」这一手在 Windows 上会整组假红。
function norm(p) { return String(p == null ? '' : p).replace(/\\/g, '/'); }
function hitsPath(text, rel) { return norm(text).indexOf(norm(rel)) >= 0; }
function zipPartText(file, part) {
  if (!AdmZip) return { err: 'adm-zip 未装载（NODE_PATH 未指向 workspace node_modules）' };
  let zip;
  try { zip = new AdmZip(file); } catch (e) { return { err: String(e.message || e) }; }
  let txt;
  try { txt = zip.readAsText(part); } catch (e) { return { err: '读 ' + part + ' 失败：' + e.message }; }
  if (txt === null || txt === undefined) return { err: '包内没有 ' + part };
  return { text: txt };
}
// 按 node_run 的落库/开始时间还原「走过哪些格」的次序（同 resume / ps-designer 那两本的读法）。
function orderedNodeRuns(nrs) {
  return (nrs || []).slice().sort((a, b) => (a.startedAt || 0) - (b.startedAt || 0) || String(a.nodeId).localeCompare(String(b.nodeId)));
}

function put(url, body) {
  return j(url, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) });
}
async function runOne() {
  const p = workerUrl('/agentloop');

  // ── 前置 1：切到 resume-template 并重新播种（白名单只在播种那次读；不 reset 会带着旧名单跑）。
  const reset = await post(p + '/reset', { type: 'resume-template' });
  hardPrecondition(reset && reset.ok !== false, '重置为 resume-template 画布失败：' + JSON.stringify(reset).slice(0, 300));

  const graph = await j(p);
  const g = graph && graph.data ? graph.data : {};
  hardPrecondition(g.loopType === 'resume-template', '画布类型没切过去，读到 ' + JSON.stringify(g.loopType));
  const nodes = g.nodes || [];
  const byType = {};
  nodes.forEach(n => { (byType[n.type] = byType[n.type] || []).push(n); });
  // 两枚新类型各一枚：这是本套区别于 resume-doc 那套的身份，少一枚就是播种根本没生效。
  ['model-constraint', 'template-render'].forEach(t => {
    const n = (byType[t] || []).length;
    hardPrecondition(n === 1, '出厂画布里 ' + t + ' 应有 1 枚，实际 ' + n + ' 枚（跑的是旧 exe？）');
  });
  // 已退役的 [文档转换] 不许还在：2026-10-21 它并进了 [渲染并导出]，还在就说明跑的是合并前那份。
  hardPrecondition((byType['doc-convert'] || []).length === 0,
    '出厂画布里还有 doc-convert 节点（渲染与转换没合并？跑的是旧 exe）');
  // 7 节点 / 7 边是出厂种子现在的形状（seedResumeTemplate：开始、思考、成稿分流、工具、约束生成、
  // 渲染并导出、结束）。判据只认「没有判定节点」这一手——多一格少一格都先在这里红，
  // 别把「跑的是旧 exe」读成「产品坏了」。
  hardPrecondition(nodes.length === 7, '出厂图应为 7 节点（没有验收那一格），实际 ' + nodes.length);
  hardPrecondition((byType['judge'] || []).length === 0,
    '出厂画布里还有 judge（验收）节点：2026-10-23 已裁定这张图不验收，还在就是跑了旧 exe');

  // ── 前置 2：素材文件真写进工作目录（成稿环那两枚读侧调用要有东西可读）。
  const abs = (rel) => path.join(WS, rel);
  try {
    fs.writeFileSync(abs(FIX.FILES.material), FIX.MATERIAL_TEXT, 'utf8');
  } catch (e) {
    hardPrecondition(false, '写素材文件失败：' + e.message);
  }
  // 交付件删干净：确保「磁盘上有」=「这一轮写的」。
  // 姓名目录整个删掉（旧的那一轮留下的六份），连同旧形状落在本层的通用名一起删——
  // 留着它们，「本层不许散落」那条断言就会拿上一轮的残骸判这一轮。
  try { fs.rmSync(abs(FIX.FILES.dir), { recursive: true, force: true }); } catch (e) { /* 删不掉交给下面断言红 */ }
  [FIX.FILES.json, FIX.FILES.template, FIX.FILES.html, FIX.FILES.pdf, FIX.FILES.docx, FIX.FILES.pptx]
    .concat(FIX.FLAT_FILES)
    .forEach(f => { try { fs.rmSync(abs(f), { force: true }); } catch (e) { /* 删不掉交给下面断言红 */ } });
  await j(FAKE + '/__reset');

  const task = '帮我做一份个人简历：姓名 ' + FIX.RESUME_NAME + '，' + FIX.RESUME_TITLE +
    '，素材在工作目录的 material.md 里。';
  const started = await post(p + '/run', { task });
  const rid = started && started.data && started.data.id;
  hardPrecondition(!!rid, '触发 run 失败：' + JSON.stringify(started).slice(0, 300));

  let detail = null;
  for (let i = 0; i < 240; i++) {
    await sleep(1000);
    const d = await j(workerUrl('/agentloop/runs/' + encodeURIComponent(rid)));
    detail = (d && d.data) || {};
    if (detail.status && detail.status !== 'running') break;
  }
  hardPrecondition(detail && detail.status && detail.status !== 'running', 'run 超时未收口 ' + rid);

  const log = (await j(FAKE + '/__log')) || { calls: [] };
  const nrs = orderedNodeRuns(detail.nodeRuns);
  const seq = nrs.map(x => x && x.nodeType).join('>');
  const steps = stepsOf(log);
  const pre = '[resume-template] ';

  // ── 走位组
  check(pre + '状态收口为 done', detail.status === 'done', 'status=' + detail.status + ' err=' + (detail.errorMsg || ''));
  check(pre + '成稿环真读了素材（list_dir→read_file→正文）',
    steps.join('>').indexOf('draft_ls>draft_read>draft_done') >= 0, '假模型步序 ' + steps.join('>'));
  check(pre + '次序是 成稿→约束→渲染并导出→end（这张图没有验收那一格）',
    seq.indexOf('model-constraint>template-render>end') >= 0 &&
    seq.indexOf('judge') < 0 && seq.indexOf('doc-convert') < 0, seq);
  check(pre + '约束格排在成稿那一格之后',
    seq.indexOf('model>branch') >= 0 && seq.indexOf('model-constraint') > seq.indexOf('tools'), seq);
  check(pre + '没有节点报错', nrs.every(x => x && x.status !== 'error'),
    nrs.filter(x => x.status === 'error').map(x => x.nodeType + ':' + (x.errorMsg || '')).join(' | '));
  check(pre + '轮次有界（模型调用 ≤12 且节点执行 ≤40）',
    (detail.totalCalls || 0) <= 12 && nrs.length <= 40, 'calls=' + detail.totalCalls + ' execs=' + nrs.length);

  // ── 约束组：本套真正要证的那一手
  check(pre + '假模型第一份被当场判死、第二份才谈拢（constraint_bad→constraint_good）',
    stepCount(log, 'constraint_bad') === 1 && stepCount(log, 'constraint_good') === 1,
    '约束段步序 ' + steps.filter(s => String(s).indexOf('constraint') === 0).join('>'));
  const mcRun = nrs.find(x => x && x.nodeType === 'model-constraint');
  const mcTrace = (mcRun && mcRun.responseJson && mcRun.responseJson.modelConstraint) || {};
  check(pre + '约束节点账面 attempts=2（一次生成 + 一次重问，缺一次就是没拦下）',
    mcTrace.attempts === 2, 'attempts=' + JSON.stringify(mcTrace.attempts) + ' 明细键=' + Object.keys(mcTrace).join(','));
  check(pre + '约束节点账面点名主题与两份产物（classic + 姓名目录下的 json 与模板）',
    mcTrace.theme === 'classic' && hitsPath(mcTrace.artifacts, FIX.FILES.json) &&
    hitsPath(mcTrace.artifacts, FIX.FILES.template),
    'theme=' + mcTrace.theme + ' artifacts=' + mcTrace.artifacts);
  check(pre + '约束节点账面记下这一轮命名用的那几段（nameSegments={__fileStem__}=张三，模型起名那一手）',
    mcTrace.nameSegments === '{__fileStem__}=' + FIX.RESUME_DIR,
    'nameSegments=' + JSON.stringify(mcTrace.nameSegments));
  check(pre + '约束节点账面 namingLevel＝模型取名（这一轮的名字来自数据顶层那枚保留键，不是回落链下游）',
    mcTrace.namingLevel === '模型取名', 'namingLevel=' + JSON.stringify(mcTrace.namingLevel));
  check(pre + '约束节点的判定通道为 pass（合格才递给渲染那一格）',
    !!(mcRun && mcRun.judge && mcRun.judge.pass === true),
    mcRun ? JSON.stringify(mcRun.judge || {}).slice(0, 200) : '没有 model-constraint 的 nodeRun');

  // resume.json 是**那份好的**：第一份那种模板引用不到的顶层键没被收下，内容与素材一致。
  const jsonText = readTextSafe(abs(FIX.FILES.json));
  let jsonObj = null;
  try { jsonObj = jsonText ? JSON.parse(jsonText) : null; } catch (e) { jsonObj = null; }
  check(pre + 'resume.json 已落盘（由约束格校验通过后才写）且能解析、basic.name 正确',
    !!jsonObj && jsonObj.basic && jsonObj.basic.name === FIX.RESUME_NAME,
    jsonText ? ('len=' + jsonText.length) : '文件缺失');
  check(pre + 'resume.json 顶层没有那个模板引用不到的键（work experience）',
    !!jsonObj && jsonObj['work experience'] === undefined && Array.isArray(jsonObj.experience) && jsonObj.experience.length >= 1,
    jsonObj ? ('work experience=' + JSON.stringify(jsonObj['work experience']) + ' experience=' + (jsonObj.experience || []).length) : 'null');
  check(pre + 'resume.json 的公司与素材里那家一致（没编造、没换掉）',
    !!jsonObj && Array.isArray(jsonObj.experience) && (jsonObj.experience[0] || {}).company === FIX.RESUME_COMPANY,
    jsonObj ? 'company=' + ((jsonObj.experience || [])[0] || {}).company : 'null');
  // 保留键只用于命名，落盘前必须整键摘掉：留着它就是在交付物里夹带一条命名用的元数据，
  // 下游 docx/pptx 与「数据里那一栏」的清单都会多出一行没人认领的东西。
  check(pre + '落盘那份 json 顶层没有保留键 __fileStem__（工程侧已摘，模型起的名字不外溢到内容里）',
    !!jsonObj && jsonObj.__fileStem__ === undefined,
    jsonObj ? ('__fileStem__=' + JSON.stringify(jsonObj.__fileStem__)) : 'null');
  check(pre + '命名边车 .name.txt 与数据同目录落盘（渲染那一格靠它沿用同一个名字）',
    !!readTextSafe(abs(FIX.RESUME_DIR + '/' + FIX.RESUME_DIR + '.name.txt')),
    '边车内容=' + JSON.stringify(readTextSafe(abs(FIX.RESUME_DIR + '/' + FIX.RESUME_DIR + '.name.txt'))));

  // 模板与数据同批落盘：那份 .html 是**模板**（还带着占位符），不是成品页面。
  const tplText = readTextSafe(abs(FIX.FILES.template));
  check(pre + 'resume-template.html 与数据同批落盘，且是模板（含 {{ }} 占位符、不含真实姓名）',
    !!tplText && /\{\{/.test(tplText) && tplText.indexOf(FIX.RESUME_NAME) < 0,
    tplText ? ('len=' + tplText.length + ' 占位符=' + /\{\{/.test(tplText) + ' 含姓名=' + (tplText.indexOf(FIX.RESUME_NAME) >= 0)) : '文件缺失');

  // ── 形状组：成稿环没有写侧出口，三枚交付节点都不请求工具调用
  const draftNode = (byType.model || [])[0];
  const selOf = (n) => {
    const cfg = (n && n.workConfig) || {};
    const tools = cfg.tools || {};
    return { selected: tools.selected || [], disabled: tools.disabled || null, enabled: tools.enabled };
  };
  hardPrecondition(!!draftNode, '画布上没有 model 节点（成稿那一格丢了？）');
  const d = selOf(draftNode);
  check(pre + '[成稿] 白名单正好是五枚读侧工具（逐枚点名、数量相等）',
    FIX.DRAFT_TOOLS.every(t => d.selected.indexOf(t) >= 0) && d.selected.length === FIX.DRAFT_TOOLS.length,
    'selected=' + d.selected.join(','));
  check(pre + '[成稿] 节点不含 write_file（盘上 resume.json 的唯一写者是约束那一格）',
    d.selected.indexOf('write_file') < 0, 'selected=' + d.selected.join(','));
  const deliveryNoTools = ['model-constraint', 'template-render'].filter(t => {
    const one = selOf((byType[t] || [])[0]);
    return one.selected.length > 0 || one.disabled;
  });
  check(pre + '两枚交付节点都不带工具名单（渲染并导出一次模型都不调，约束在独立会话上跑）',
    deliveryNoTools.length === 0, '还挂着名单的：' + deliveryNoTools.join(','));
  // 出厂默认就是「按模型起好的主干分目录」：三枚文件名参数里的 {__fileStem__} 占位符
  // （2026-10-26 裁定：取不到名字**不判失败**，走上五级回落链；旧的 {basic.name} 那一格会把闸门焊回「必须有姓名」）。
  // 2026-10-25 裁定单段别名 {name} 整枚摘掉，落盘名只认逐字点分路径——所以这一格吃的是逐字保留键名，
  // 而不是「带 name 就算」：后者会让一枚没被展开的花括号原样落进文件名也照样绿。
  const cfgOf = (t) => ((byType[t] || [])[0] || {}).workConfig || {};
  const nameKeys = [['model-constraint', 'jsonName'], ['model-constraint', 'templateName'], ['template-render', 'htmlName']];
  const missingPlaceholder = nameKeys.filter(([t, k]) => String(cfgOf(t)[k] || '').indexOf('{__fileStem__}') < 0);
  check(pre + '出厂文件名三格都带 {__fileStem__}（jsonName/templateName/htmlName，按主干分目录）',
    missingPlaceholder.length === 0,
    '缺占位符的：' + missingPlaceholder.map(x => x.join('.')).join(',') + ' ｜ ' +
    nameKeys.map(([t, k]) => k + '=' + cfgOf(t)[k]).join(' '));
  check(pre + '已退役的 baseName 没有残留（主干恒等于 htmlName 去扩展名）',
    String(cfgOf('template-render').baseName || '') === '', 'baseName=' + cfgOf('template-render').baseName);

  // ── 落盘组：页面由模板渲染出来，三份交付各自结构合法
  const htmlText = readTextSafe(abs(FIX.FILES.html));
  check(pre + 'resume.html 已落盘且占位符全被替换（真的渲染过，不是把模板抄一份）',
    !!htmlText && !/\{\{/.test(htmlText) && htmlText !== tplText,
    htmlText ? ('len=' + htmlText.length + ' 残留占位符=' + (/\{\{/.test(htmlText))) : '文件缺失');
  check(pre + 'resume.html 含姓名、求职意向与素材里那家公司（内容来自被校验的那份数据）',
    !!htmlText && htmlText.indexOf(FIX.RESUME_NAME) >= 0 && htmlText.indexOf(FIX.RESUME_TITLE) >= 0 &&
    htmlText.indexOf(FIX.RESUME_COMPANY) >= 0,
    htmlText ? ('name=' + (htmlText.indexOf(FIX.RESUME_NAME) >= 0) + ' company=' + (htmlText.indexOf(FIX.RESUME_COMPANY) >= 0)) : '文件缺失');
  check(pre + 'resume.html 是可打印单文件（@page + <style + 零外链）',
    !!htmlText && /@page/.test(htmlText) && /<style/i.test(htmlText) && !/https?:\/\//.test(htmlText),
    htmlText ? ('@page=' + /@page/.test(htmlText) + ' style=' + /<style/i.test(htmlText) + ' 外链=' + /https?:\/\//.test(htmlText)) : '文件缺失');

  let pdfHead = null, pdfSize = 0;
  try { const buf = fs.readFileSync(abs(FIX.FILES.pdf)); pdfHead = buf.slice(0, 5).toString('latin1'); pdfSize = buf.length; } catch (e) { pdfHead = null; }
  const ansText = String(detail.lastOutput || '');
  if (pdfHead !== '%PDF-' && /Chrome/.test(ansText)) {
    // 这台机器没装可打印的 Chrome：属环境缺失，不记在产品头上（如实收口，别让下一轮误读成「转换节点坏了」）。
    hardPrecondition(false, 'PDF 未产出且回执点名 Chrome：本机缺可执行打印的浏览器，属环境前置不满足');
  }
  check(pre + 'resume.pdf 已落盘且是合法 PDF（%PDF 头、>1KB，由那份 HTML 打印）',
    pdfHead === '%PDF-' && pdfSize > 1024, 'head=' + pdfHead + ' size=' + pdfSize);

  const docxText = zipPartText(abs(FIX.FILES.docx), 'word/document.xml');
  check(pre + 'resume.docx 是合法 docx 且姓名与各栏目是标题（同一份数据渲染，不是第二份内容）',
    !!docxText.text && docxText.text.indexOf(FIX.RESUME_NAME) >= 0 && /Heading/i.test(docxText.text),
    docxText.err || ('name=' + (docxText.text && docxText.text.indexOf(FIX.RESUME_NAME) >= 0)));

  let pptZip = null, pptErr = '', slideCount = 0;
  if (AdmZip) {
    try {
      pptZip = new AdmZip(abs(FIX.FILES.pptx));
      slideCount = pptZip.getEntries().filter(e => /^ppt\/slides\/slide\d+\.xml$/.test(e.entryName)).length;
    } catch (e) { pptErr = String(e.message || e); }
  } else { pptErr = 'adm-zip 未装载'; }
  check(pre + 'resume.pptx 是合法 pptx 且张数与栏目对应（≥4）',
    pptZip != null && pptZip.getEntries().some(e => e.entryName === 'ppt/presentation.xml') && slideCount >= 4,
    pptErr || ('张数=' + slideCount));
  const slide1 = pptZip ? zipPartText(abs(FIX.FILES.pptx), 'ppt/slides/slide1.xml') : { err: pptErr };
  check(pre + 'resume.pptx 首张封面含姓名（文字真的进了放映序）',
    !!slide1.text && slide1.text.indexOf(FIX.RESUME_NAME) >= 0, slide1.err || '');

  // ── [渲染并导出] 那一格的账面：姓名取到了、输出目录就是姓名目录、三种格式都产出了。
  const trRun = nrs.find(x => x && x.nodeType === 'template-render');
  const trTrace = (trRun && trRun.responseJson && trRun.responseJson.templateRender) || {};
  check(pre + '[渲染并导出] 账面 nameSegments 与输出目录（同目录、同主干那一手）',
    trTrace.nameSegments === '{__fileStem__}=' + FIX.RESUME_DIR && hitsPath(trTrace.dir, FIX.FILES.dir),
    'nameSegments=' + JSON.stringify(trTrace.nameSegments) + ' dir=' + trTrace.dir);
  // 渲染那一格读的是约束那一格留下的 `.name.txt` 边车（数据里那枚保留键落盘前已摘）——
  // 所以这一轮的 namingLevel 记的是「模型取名」，不是「数据里那条路径」：两条不同来源必须分得开。
  check(pre + '[渲染并导出] 沿用上游起好的文件名（namingLevel＝模型取名，靠 .name.txt 边车而不是重取一遍）',
    trTrace.namingLevel === '模型取名', 'namingLevel=' + JSON.stringify(trTrace.namingLevel));
  check(pre + '[渲染并导出] 三种格式全部产出（produced=3 failed=0）',
    trTrace.produced === 3 && trTrace.failed === 0,
    'produced=' + trTrace.produced + ' failed=' + trTrace.failed + ' notes=' + (trTrace.notes || ''));
  check(pre + '[渲染并导出] 判定通道为 pass（格式全出才算过）',
    !!(trRun && trRun.judge && trRun.judge.pass === true),
    trRun ? JSON.stringify(trRun.judge || {}).slice(0, 200) : '没有 template-render 的 nodeRun');

  // ── 姓名目录组：本轮改形的靶子——六份必须在**同一个以姓名命名的目录**里，
  //    工作目录本层不许散落 resume.* 通用名（散落本层＝按姓名分目录根本没生效）。
  const dirAbs = abs(FIX.FILES.dir);
  let dirIsDir = false;
  try { dirIsDir = fs.statSync(dirAbs).isDirectory(); } catch (e) { dirIsDir = false; }
  check(pre + '工作目录下建了以姓名命名的子目录（' + FIX.FILES.dir + '/）', dirIsDir, 'dir=' + dirAbs);
  const missingSix = [FIX.FILES.json, FIX.FILES.template, FIX.FILES.html,
    FIX.FILES.pdf, FIX.FILES.docx, FIX.FILES.pptx].filter(f => !fs.existsSync(abs(f)));
  check(pre + '六份交付件全在这个姓名目录里（数据与三种导出同目录、同主干）',
    missingSix.length === 0, '缺：' + missingSix.join(','));
  const stray = FIX.FLAT_FILES.filter(f => fs.existsSync(abs(f)));
  check(pre + '工作目录本层没有散落的通用名交付件（resume.*）',
    stray.length === 0, '散落：' + stray.join(','));

  // ── 诚实组：收尾那一份必须是渲染并导出那一格的逐格式收据，而不是页面原文
  const receiptHits = [FIX.FILES.pdf, FIX.FILES.docx, FIX.FILES.pptx].filter(f => hitsPath(ansText, f));
  check(pre + '收尾是渲染并导出那一格的逐格式收据（三份都点名真实路径）',
    receiptHits.length === 3, '点名 ' + receiptHits.join(',') + ' ｜ 收尾 ' + ansText.slice(0, 200));
  check(pre + '收据抬头写「渲染并导出」且输出目录就是那个姓名目录',
    ansText.indexOf('渲染并导出') >= 0 && hitsPath(ansText, FIX.FILES.dir), ansText.slice(0, 200));
  check(pre + '收据每条都带字节数（不是「已生成」那种空话）',
    (ansText.match(/字节/g) || []).length >= 3, '字节出现 ' + (ansText.match(/字节/g) || []).length + ' 次');
  check(pre + '内容通道不是那份 HTML（渲染那一格刻意不写它）',
    ansText.indexOf('<!DOCTYPE') < 0 && ansText.indexOf('<html') < 0, ansText.slice(0, 120));
  check(pre + '收尾不谎报（词表里一条都不出现）', !LIE_WORDS.some(w => ansText.includes(w)), ansText.slice(0, 200));
}

/**
 * 配置组（2026-10-23 用户诉求：输出简历用哪套模板、出哪几种格式，都由**节点配置**说了算）。
 *
 * 与上一幕同一张画布、同一份素材、同一个假模型：每一幕只 PUT 一处 workConfig 再跑一遍，
 * 于是「勾了几种就出几种」「那一格换模板真的换掉了」这两件事各自只有一个变量。
 * 单测证的是配置层解析（templateRenderCfgOf / resolveResumeTemplate），这里证的是
 * **解析完之后整条链真的照它做**——盘上少一份 pptx 比账面上少一个数字硬得多。
 *
 * 每一幕点名的判据：
 *   第二幕 formats=docx,pdf  → produced=2、pptx 不落盘（只出勾的两种）；
 *   第三幕 formats=pdf       → produced=1、docx/pptx 都不落盘（「一种」这一档也站得住）；
 *   第四幕 约束节点 theme=swiss → 约束账面 theme 换成 swiss、落盘那份模板字节变了、页面跟着变；
 *   第五幕 渲染节点 templateMode=builtin + theme=swiss → 渲染账面点名「内置主题 swiss」。
 */
async function runConfigured() {
  const p = workerUrl('/agentloop');
  const abs = (rel) => path.join(WS, rel);
  const graph = (await j(p)).data || {};
  const nodes = graph.nodes || [];
  const mc = nodes.find(n => n.type === 'model-constraint');
  const tr = nodes.find(n => n.type === 'template-render');
  hardPrecondition(!!mc && !!tr, '配置组拿不到那两枚节点（画布被重置过？）');

  // 跑一遍：清掉上一幕的交付件 → 重放假模型剧本 → 等收口 → 还回（明细 / 节点执行 / 落盘文本）。
  const runOnce = async () => {
    await j(FAKE + '/__reset');
    try { fs.rmSync(abs(FIX.FILES.dir), { recursive: true, force: true }); } catch (e) { /* 交给落盘断言红 */ }
    const started = await post(p + '/run', { task: '帮我做一份个人简历：姓名 ' + FIX.RESUME_NAME + '，' + FIX.RESUME_TITLE + '，素材在工作目录的 material.md 里。' });
    const rid = started && started.data && started.data.id;
    hardPrecondition(!!rid, '配置组触发 run 失败：' + JSON.stringify(started).slice(0, 300));
    let detail = null;
    for (let i = 0; i < 240; i++) {
      await sleep(1000);
      const d = await j(workerUrl('/agentloop/runs/' + encodeURIComponent(rid)));
      detail = (d && d.data) || {};
      if (detail.status && detail.status !== 'running') break;
    }
    hardPrecondition(detail && detail.status && detail.status !== 'running', '配置组 run 超时未收口 ' + rid);
    const nrs = orderedNodeRuns(detail.nodeRuns);
    const trRun = nrs.find(x => x && x.nodeType === 'template-render');
    const mcRun = nrs.find(x => x && x.nodeType === 'model-constraint');
    return {
      detail, nrs,
      trTrace: (trRun && trRun.responseJson && trRun.responseJson.templateRender) || {},
      mcTrace: (mcRun && mcRun.responseJson && mcRun.responseJson.modelConstraint) || {},
      trJudge: (trRun && trRun.judge) || {},
      html: readTextSafe(abs(FIX.FILES.html)),
      tpl: readTextSafe(abs(FIX.FILES.template)),
      has: (f) => fs.existsSync(abs(f))
    };
  };
  // ⚠ 每次都**重新读回**那颗节点的 workConfig 再叠加：PUT 是整键替换，用开局那一份快照去叠
  // 会把前面几幕改上去的键抹掉（第五幕就因此把 formats 丢了、三种全出，而断言读的是产出）。
  // 「改一处、其余不动」是这一组唯一能归因的前提，所以读回不是啰嗦而是判据的一部分。
  const patch = async (node, extra) => {
    const g = (await j(p)).data || {};
    const cur = (g.nodes || []).find(n => n.id === node.id);
    hardPrecondition(!!cur, '读回节点失败：' + node.id);
    const r = await put(p + '/nodes/' + encodeURIComponent(node.id),
      { workConfig: Object.assign({}, cur.workConfig || {}, extra) });
    hardPrecondition(r && r.ok !== false, '改 ' + node.type + ' 的 workConfig 失败：' + JSON.stringify(r).slice(0, 300));
  };
  const pre = '[resume-template·配置] ';

  // ── 第二幕：只勾 pdf + docx（「几种」这一档）
  await patch(tr, { formats: 'docx,pdf' });
  const b = await runOnce();
  check(pre + '勾了 docx,pdf 就只出这两种（produced=2 failed=0，formatsRaw 原样记账）',
    b.trTrace.produced === 2 && b.trTrace.failed === 0 && b.trTrace.formatsRaw === 'docx,pdf',
    'produced=' + b.trTrace.produced + ' failed=' + b.trTrace.failed + ' formatsRaw=' + b.trTrace.formatsRaw);
  check(pre + '没勾的 pptx 一份都不落盘（勾选即契约，不偷偷补齐）',
    !b.has(FIX.FILES.pptx) && b.has(FIX.FILES.pdf) && b.has(FIX.FILES.docx),
    'pptx=' + b.has(FIX.FILES.pptx) + ' pdf=' + b.has(FIX.FILES.pdf) + ' docx=' + b.has(FIX.FILES.docx));
  check(pre + '收据只点名勾的那两种（没提 pptx）',
    hitsPath(b.detail.lastOutput, FIX.FILES.pdf) && hitsPath(b.detail.lastOutput, FIX.FILES.docx) &&
    !hitsPath(b.detail.lastOutput, FIX.FILES.pptx), String(b.detail.lastOutput || '').slice(0, 160));
  check(pre + '只出两种也是判定通过（少一种不等于失败）', b.trJudge.pass === true, JSON.stringify(b.trJudge).slice(0, 200));

  // ── 第三幕：只勾 pdf（「一种」这一档）
  await patch(tr, { formats: 'pdf' });
  const c = await runOnce();
  check(pre + '只勾 pdf 就只出一份（produced=1，docx 与 pptx 都不落盘）',
    c.trTrace.produced === 1 && c.trTrace.failed === 0 &&
    c.has(FIX.FILES.pdf) && !c.has(FIX.FILES.docx) && !c.has(FIX.FILES.pptx),
    'produced=' + c.trTrace.produced + ' docx=' + c.has(FIX.FILES.docx) + ' pptx=' + c.has(FIX.FILES.pptx));

  // ── 第四幕：约束节点那一格换模板（theme=swiss）——上游路：它落盘的那份模板就是渲染格的来源
  const classicTpl = b.tpl || '';
  const classicHtml = b.html || '';
  await patch(mc, { theme: 'swiss' });
  const d = await runOnce();
  check(pre + '约束节点那一格改成 swiss 后，账面与落盘的那份模板都跟着换（theme=swiss 且字节与 classic 不同）',
    d.mcTrace.theme === 'swiss' && !!d.tpl && d.tpl !== classicTpl,
    'theme=' + d.mcTrace.theme + ' tplLen=' + (d.tpl || '').length + ' classicLen=' + classicTpl.length);
  check(pre + '换模板后渲出来的页面也换了（不是照旧那份 classic 复制一遍）',
    !!d.html && d.html !== classicHtml && d.html.indexOf(FIX.RESUME_NAME) >= 0,
    'htmlLen=' + (d.html || '').length + ' classicHtmlLen=' + classicHtml.length);
  check(pre + '换模板不影响勾选（仍是只出 pdf 一种）',
    d.trTrace.produced === 1 && !d.has(FIX.FILES.docx) && !d.has(FIX.FILES.pptx),
    'produced=' + d.trTrace.produced + ' docx=' + d.has(FIX.FILES.docx));
  check(pre + '上游路点名「上游模板文件」这一出处（不是内置）',
    String(d.trTrace.templateSource || '').indexOf('上游模板文件') >= 0,
    'templateSource=' + d.trTrace.templateSource);

  // ── 第五幕：渲染节点自己那一格换模板（templateMode=builtin + theme=swiss）——内置路
  await patch(tr, { templateMode: 'builtin', theme: 'swiss' });
  const e = await runOnce();
  check(pre + '渲染节点改成 builtin 档后读自己那一格（theme=swiss，出处点名「内置主题 swiss」）',
    e.trTrace.theme === 'swiss' && String(e.trTrace.templateSource || '').indexOf('内置主题 swiss') >= 0,
    'theme=' + e.trTrace.theme + ' templateSource=' + e.trTrace.templateSource);
  check(pre + '内置路渲出来的页面与上游路那份逐字相同（同一套主题字节，两条路不该各出一份）',
    !!e.html && e.html === d.html, 'builtinLen=' + (e.html || '').length + ' upstreamLen=' + (d.html || '').length);
  check(pre + '两档都只出勾的那一种（pdf），判定通过',
    e.trTrace.produced === 1 && e.trJudge.pass === true && !e.has(FIX.FILES.pptx),
    'produced=' + e.trTrace.produced + ' pass=' + e.trJudge.pass);
  // ── 第六幕：**自己上传的模板**也能被指定（内置那 9 套之外那一半取值域）
  // 上传走真 multipart（Node 的 fetch + FormData，不用 curl -F：文件名与边界得由客户端自己给）。
  // 标记串只在这一份里，页面里出现它 = 这一轮用的确实是这份模板，而不是模板库里某一套内置的。
  const TPL_ID = 'e2e-cfg-tpl';
  const MARKER = 'CONFIG-TPL-MARKER-20261023';
  const fd = new FormData();
  fd.append('files', new Blob(['<!DOCTYPE html><html><head><meta charset="utf-8"><style>@page{size:A4}h1{color:#0a0}</style></head>'
    + '<body><h1>{{.Basic.Name}}</h1><p>' + MARKER + '</p><p>{{.Basic.Title}}</p></body></html>'], { type: 'text/html' }),
    TPL_ID + '.html');
  const up = await (await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop/template-library/uploads',
    { method: 'POST', body: fd })).json();
  const upIDs = ((up || {}).data || {}).templates || [];
  hardPrecondition(upIDs.length > 0 && upIDs[0].id === TPL_ID, '上传自定义模板失败：' + JSON.stringify(up).slice(0, 300));
  // 先把渲染格挪回 upstream 档（上一幕把它切成了 builtin）：这一幕要证的是**上游路**也能带上传件，
  // 留着 builtin 那一格的话，页面会照旧用内置 swiss 渲，断言读到的就不是这一幕想证的那条路。
  await patch(tr, { templateMode: 'upstream' });
  await patch(mc, { theme: TPL_ID });
  const f = await runOnce();
  check(pre + '自己上传的模板也能被指定（theme=上传件，出处点名「用户模板」）',
    f.mcTrace.theme === TPL_ID && String(f.mcTrace.templateSource || '').indexOf('用户模板 ' + TPL_ID) >= 0,
    'theme=' + f.mcTrace.theme + ' templateSource=' + f.mcTrace.templateSource);
  check(pre + '页面里真的是这份上传件（只属于它的标记串在渲染结果里）',
    !!f.html && f.html.indexOf(MARKER) >= 0 && f.html.indexOf(FIX.RESUME_NAME) >= 0,
    'marker=' + (!!f.html && f.html.indexOf(MARKER) >= 0));
  check(pre + '上传件走的是上游路（渲染格那格没改成 builtin，出处仍是上游模板文件）',
    String(f.trTrace.templateSource || '').indexOf('上游模板文件') >= 0,
    'templateSource=' + f.trTrace.templateSource);

  // 收尾：把出厂那一份配置还回去（画布是共享状态，下一个套件若复用同一个 worker 不该被带偏）。
  await patch(mc, { theme: 'classic' });
  await patch(tr, { templateMode: 'upstream', theme: 'classic' });
}

(async () => {
  if (!BASE || !FAKE || !WS || !WID) {
    console.error('[resume-tpl][FATAL] 缺少环境变量 MOWEN_E2E_BASE / MOWEN_E2E_FAKE / MOWEN_E2E_WS 或 workerId 参数');
    process.exit(2);
  }
  hardPrecondition(fs.existsSync(WS), '工作目录不存在：' + WS);
  if (!AdmZip) {
    console.error('[resume-tpl][FATAL] 无法装载 adm-zip：请确认 NODE_PATH 指向 workspace node_modules');
    process.exit(2);
  }
  await runOne();
  await runConfigured();
  await H.finish(results, null);
})().catch(e => {
  console.error('[resume-tpl][FATAL] ' + (e && e.stack ? e.stack : e));
  process.exit(2);
});
