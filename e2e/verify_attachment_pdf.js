// 附件 PDF 到达模型的链路验收。
//
// 契约在 2026-10-23 改过一次：PDF 不再把抽好的正文折进提示词（<file_contents>），而是与图片同一条路
// ——每次发请求时现读盘转 base64，挂成 file 块让模型自己读原文件。
// 换路的原因是一个真实故障：折进 Content 的那一段属于**消息文本**，会随历史一起被压缩器摘要掉，
// 画布跑到第 8、10 轮时模型手上已经没有素材，只能凭记忆重写——
// 用户看到的就是「中间那份完整简历，最后被覆盖成只剩几栏的残缺版」。文件块不占历史文本，压不掉。
//
// 为什么整条链量到这里：用户早前的截图里看到，PDF 被 doc_read 当文件读失败、模型答「无法读取这份 PDF」。
// 根因是「附件正文从未到达模型」——上传侧抽出了正文，却只以引用形式交给模型，模型手上没有能读到它的路。
// 本套件量的是端到端：上传取正文 → tasks 落库 → 挂成 file 块 → 假模型亲手收到的那份请求体里有原文件字节。
//
// 环境变量：MOWEN_E2E_BASE（被测服务）、MOWEN_REC_FILE（假模型记录的那份请求体）、
//          MOWEN_E2E_WS（worker 工作目录）、MOWEN_REC_PORT（假模型端口）、MOWEN_E2E_TMP（临时目录）
const fs = require('fs');
const path = require('path');
const H = require('./lib/harness.js');

const base = process.env.MOWEN_E2E_BASE;
const recFile = process.env.MOWEN_REC_FILE;
const recPort = process.env.MOWEN_REC_PORT;
const ws = process.env.MOWEN_E2E_WS;
const tmp = process.env.MOWEN_E2E_TMP || require('os').tmpdir();
const results = [];

const QUESTION = '请用一句话概括这份简历的岗位与经验';
const PDF_WORD = 'Frontend Engineer';

// 造一份带文本层的单页 PDF。
// 现造而不是塞一份样本进 fixtures：xref 偏移必须逐字节算准，而 CRLF 转换在 Windows 检出里是常态
// ——移一次行就整体错位，那时红掉的是夹具、不是被测逻辑（与 Go 侧 pdf_test.go 同一条理由）。
function minimalPDF(text) {
  const stream = 'BT /F1 12 Tf 72 720 Td (' + text.replace(/\)/g, '\\)') + ') Tj ET';
  const objs = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
    '<< /Length ' + Buffer.byteLength(stream, 'latin1') + ' >>\nstream\n' + stream + '\nendstream',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>'
  ];
  let out = '%PDF-1.4\n';
  const offsets = [0];
  objs.forEach((o, i) => { offsets.push(Buffer.byteLength(out, 'latin1')); out += (i + 1) + ' 0 obj\n' + o + '\nendobj\n'; });
  const xref = Buffer.byteLength(out, 'latin1');
  out += 'xref\n0 ' + (objs.length + 1) + '\n0000000000 65535 f \n';
  for (let i = 1; i <= objs.length; i++) out += String(offsets[i]).padStart(10, '0') + ' 00000 n \n';
  out += 'trailer\n<< /Size ' + (objs.length + 1) + ' /Root 1 0 R >>\nstartxref\n' + xref + '\n%%EOF\n';
  return Buffer.from(out, 'latin1');
}

const post = (p, body) => fetch(base + p, {
  method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {})
});

(async () => {
  const pdfPath = path.join(tmp, 'resume-probe.pdf');
  fs.writeFileSync(pdfPath, minimalPDF('Song Hana - ' + PDF_WORD));

  // ── 1. 上传：回执必须带正文（content 为 docproc 提取的 Markdown），不带 convertible 引用
  const fd = new FormData();
  fd.append('file', new Blob([fs.readFileSync(pdfPath)], { type: 'application/pdf' }), 'resume.pdf');
  const upRes = await fetch(base + '/api/ai/uploads', { method: 'POST', body: fd });
  const up = await upRes.json();
  const item = ((up.data || {}).items || [])[0] || {};
  H.check(results, '1. 上传回执 HTTP 200', upRes.status === 200, 'status=' + upRes.status);
  H.check(results, '2. 附件被当成文件（kind=file）', item.kind === 'file', 'kind=' + item.kind);
  // 新契约核心：上传侧已抽正文进 content（与 docx 同路，与 omlx 一致）
  H.check(results, '3. 回执带正文（content 含 PDF 文本 ' + PDF_WORD + '）',
    !!item.content && item.content.indexOf(PDF_WORD) >= 0, 'content=' + JSON.stringify((item.content || '').slice(0, 60)));
  H.check(results, '4. 回执不带 convertible 引用', !item.convertible, 'convertible=' + item.convertible);
  H.check(results, '5. 回执带附件 id', /^up_[0-9a-z]+\.pdf$/.test(item.id || ''), 'id=' + item.id);

  // 原件仍可取回（附件 chip 点开是它；工具也是按 id 到这个目录取文件）
  const back = await fetch(base + item.url);
  const backLen = (await back.arrayBuffer()).byteLength;
  H.check(results, '6. 原件可取回且字节一致', back.status === 200 && backLen === fs.statSync(pdfPath).size,
    'status=' + back.status + ' bytes=' + backLen);

  // ── 2. 建 worker + 播种默认画布（流式那条链要有模型节点才跑得起来）
  const w = await post('/api/ai/workers', {
    name: 'attachment-pdf-' + Date.now(), role: 'assistant', workingDir: ws,
    modelConfig: {
      provider: 'openai', model: 'rec', baseUrl: 'http://127.0.0.1:' + recPort + '/v1',
      apiKey: 'sk-test', thinking: false, maxRetries: 0, timeoutMs: 180000, temperature: 0.7
    }
  }).then(r => r.json());
  const wid = (w.data || {}).id;
  if (!wid) { H.check(results, '7. 建 worker', false, JSON.stringify(w).slice(0, 200)); return finish(); }
  const rs = await post('/api/ai/workers/' + wid + '/agentloop/reset', {}).then(r => r.json());
  H.check(results, '7. 建 worker 并播种默认画布', !!wid && !!rs.ok, 'wid=' + wid);

  // ── 3. 提交（走真实流式链路，附件与前端 buildPayload 同形：PDF 带 content 内联）
  const streamRes = await post('/api/ai/workers/' + wid + '/chat/stream', {
    message: QUESTION, sessionId: '',
    attachments: [{
      id: item.id, url: item.url, name: item.name, mime: item.mime, size: item.size,
      kind: item.kind, content: item.content
    }]
  });
  const submitted = await streamRes.json();
  const sub = submitted.data || {};
  const sid = sub.sessionId || '';
  H.check(results, '8. 提交被受理（拿到 taskId 与 sessionId）',
    streamRes.status === 200 && !!sub.taskId && !!sid, 'taskId=' + sub.taskId + ' sid=' + sid);

  // ── 4. 等这一轮真跑完（假模型那份请求体出现即证明跑到了模型节点）
  let req = null;
  for (let i = 0; i < 60; i++) {
    if (fs.existsSync(recFile)) {
      try { req = JSON.parse(fs.readFileSync(recFile, 'utf8')); } catch (e) { req = null; }
      if (req) break;
    }
    await new Promise(r => setTimeout(r, 500));
  }
  if (!req) {
    H.check(results, '9. 模型收到请求', false, '等了 30s，假模型一次都没被调用（画布没跑到模型节点）');
    return finish();
  }
  H.check(results, '9. 模型收到请求', true, '');

  // 落库与气泡必须是干净的原文：<file_contents> 只许出现在请求里。
  const hist = await (await fetch(base + '/api/ai/workers/' + wid + '/chat-history?sessionId=' + encodeURIComponent(sid))).text();
  H.check(results, '10. 会话历史里没有 <file_contents（气泡与落库都干净）',
    hist.indexOf('<file_contents') < 0 && hist.indexOf(QUESTION) >= 0,
    '命中提问=' + (hist.indexOf(QUESTION) >= 0) + ' 命中块=' + (hist.indexOf('<file_contents') >= 0));

  const users = (req.messages || []).filter(m => m && m.role === 'user');
  const last = users[users.length - 1] || {};
  const body = typeof last.content === 'string' ? last.content : JSON.stringify(last.content);
  H.check(results, '11. 请求里有本轮提问', body.indexOf(QUESTION) >= 0, '正文长度=' + body.length);

  // ── 契约核心：PDF 走 file 块（模型自己读原文件），不再走 <file_contents> 正文内联
  const parts = Array.isArray(last.content) ? last.content : [];
  const filePart = parts.find(p => p && p.type === 'file') || null;
  const fileData = (filePart && filePart.file && filePart.file.file_data) || '';
  H.check(results, '12. 请求里带 file 块（PDF 与图片同一条路）', !!filePart,
    'content 是数组=' + Array.isArray(last.content) + ' 块类型=' + parts.map(p => p && p.type).join(','));
  H.check(results, '13. 块上带原始文件名（能对上是谁）',
    !!(filePart && filePart.file && /resume\.pdf$/.test(filePart.file.filename || '')),
    'filename=' + (filePart && filePart.file && filePart.file.filename));
  H.check(results, '14. 块里是 PDF 的 base64（不是 URL 引用）',
    /^data:application\/pdf;base64,/.test(fileData), firstOf(fileData, 'data:'));
  // 真读到原文件字节才算数：只挂个空壳或挂错文件，上面三条照样全绿。
  let decoded = '';
  try { decoded = Buffer.from(fileData.split(',').pop() || '', 'base64').toString('latin1'); } catch (e) { decoded = ''; }
  H.check(results, '15. 块里是原文件字节（解出来是 %PDF 头，含正文 ' + PDF_WORD + '）',
    decoded.indexOf('%PDF') === 0 && decoded.indexOf(PDF_WORD) >= 0,
    '头部=' + decoded.slice(0, 8) + ' 命中正文=' + (decoded.indexOf(PDF_WORD) >= 0));
  H.check(results, '16. 块里没有「调用 pdf_to_markdown」提示', body.indexOf('pdf_to_markdown') < 0, firstOf(body, 'pdf_to_markdown'));
  // 反向钉：既已把原文件交给模型，就不该再把正文折一遍（同一份素材出现两遍会让模型以为是两份文件）。
  H.check(results, '17. PDF 不再重复内联正文（无 <file_contents>）', body.indexOf('<file_contents') < 0,
    '命中块=' + (body.indexOf('<file_contents') >= 0));

  finish();
})().catch(e => {
  H.check(results, '套件异常', false, e && e.message);
  finish();
});

function firstOf(s, needle) {
  const i = String(s).indexOf(needle);
  if (i < 0) return '（没有 ' + needle + '）';
  return JSON.stringify(String(s).slice(Math.max(0, i - 20), i + 60));
}

function finish() {
  const rc = H.summary(results);
  process.exitCode = rc;
}
