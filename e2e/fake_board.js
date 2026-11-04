// 极简 Greenhouse 形状假看板：钉住第 15 轮「招聘源」整链的那一门外部依赖，
// 并在第 17 轮补上「雇主这一侧」——一张真申请表单与一份收件回执，使端到端能验到「站点真的收到了」。
//
// 用法：node fake_board.js <port>
// 路由（抓取器拼出来的是 base_url + "/jobs?content=true"，所以只认路径尾，不看 query）：
//   GET /__hit              → 200 ok         就绪闸，与 fake_llm 同一形状（harness 靠它判起没起来）
//   GET /acme/jobs          → 200 + 6 条职位  真数据形状
//   GET /dead/jobs          → 404            token 拼错／站点换了接口的真实回话
//   GET /jobs/:id           → 200 HTML       职位页＝申请表单页（greenhouse 就是这个形状）
//   POST /jobs/:id/apply    → 200 HTML       收下 multipart，回一页带「Thank you for applying」
//   GET /__applied          → 200 JSON       本站收到过哪几份申请（字段 + 简历文件名与字节数）
//
// 为什么回 6 条而清单里那行 limit 填 4：试抓与每轮抓取都按 BoardSpec.Limit 截断，
// 「回包有 6 条、我们只取 4 条」是被量出来的，不是被注释说的——单看板上限这一格从此有了外部判据。
//
// 形状照 2026-11-01 的真实响应钉（见 applypilot/boards.go 顶部契约）：id 是**数字**、
// 公司字段叫 company_name、content 是 HTML 实体转义过的富文本、没有 application_url
// （投递入口就是 absolute_url）。写成字符串 id 会让整个看板 unmarshal 失败，那正是旧实现踩过的坑。
const http = require('http');

const PORT = parseInt(process.argv[2] || '8898', 10);
const BASE = 'http://127.0.0.1:' + PORT;

// 六条职位：三家在 Shanghai、一家 Remote、两家别处，Go/PostgreSQL 都写在正文里。
// 公司名逐条不同，免得「每家上限」那一格把本轮吃掉几条变成说不清的数。
const TITLES = [
  ['Go Backend Engineer', 'Acme Robotics', 'Shanghai, China'],
  ['Senior Go Backend Engineer', 'Beta Labs', 'Shanghai, China'],
  ['Go Backend Engineer', 'Gamma Health', 'Remote'],
  ['Staff Backend Engineer (Go)', 'Delta Freight', 'Hangzhou, China'],
  ['Go Backend Intern', 'Epsilon AI', 'Shanghai, China'],
  ['Backend Engineer, Go', 'Zeta Games', 'Beijing, China']
];

// 正文里刻意带上 &amp;：cleanHTML 要把它还原成 &，简历里也有同一个词，相似度才算得出。
const CONTENT = '<p>Build &amp; operate backend services in Go on PostgreSQL. ' +
  'You will own the deploy pipeline, write tests, and review code. ' +
  'Six years of production Go is welcome but not required.</p>';

const jobs = TITLES.map(function (t, i) {
  return {
    id: 9001 + i,
    title: t[0],
    company_name: t[1],
    location: { name: t[2] },
    absolute_url: BASE + '/jobs/' + (9001 + i),
    content: CONTENT,
    first_published: '2026-11-0' + (i % 3 + 1) + 'T08:00:00Z',
    updated_at: '2026-11-03T08:00:00Z',
    metadata: [{ name: 'Location Type', value: t[2] === 'Remote' ? 'Remote' : 'Hybrid' }]
  };
});

// received：本站真的收下过的每一份申请。端到端那一节要问的就是这一份——
// 「审核队列写着 applied」只证明我们点了提交并读到了确认文案，回执才证明字段与简历进了站点的表单。
const received = [];

function json(res, code, obj) {
  res.writeHead(code, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(obj));
}

// escAttr 只用于把职位标题塞进 HTML：本站的标题来自上面那张表，不含尖括号，
// 但这一列一旦被人改过（后续加新岗位）就必须仍然只会当文本渲染。
function escAttr(s) {
  return String(s == null ? '' : s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

// jobPage 是一张 greenhouse 形状的申请表单：字段 id 与提交按钮 id 逐格对上
// applypilot/plans.go 的 greenhousePlan（#first_name / #last_name / #email / #phone / #submit_app /
// input[type=file]）。成功确认的那几句**只出现在 POST 之后**：表单页上任何一处印着 thank you，
// 一张空表也能换到一个 applied，而这一节的意义正是「没收到不许算收到」。
function jobPage(id) {
  const j = jobs.find(function (x) { return x.id === id; });
  if (!j) return null;
  return '<!doctype html><html><head><meta charset="utf-8"><title>' + escAttr(j.title) + '</title></head>' +
    '<body><h1>' + escAttr(j.title) + '</h1><p>' + escAttr(j.company_name) + ' · ' + escAttr(j.location.name) + '</p>' +
    '<form method="post" enctype="multipart/form-data" action="/jobs/' + id + '/apply">' +
    '<label>First name</label><input id="first_name" name="first_name" type="text">' +
    '<label>Last name</label><input id="last_name" name="last_name" type="text">' +
    '<label>Email</label><input id="email" name="email" type="email">' +
    '<label>Phone</label><input id="phone" name="phone" type="tel">' +
    '<label>Resume</label><input type="file" name="resume">' +
    '<button id="submit_app" type="submit">Apply now</button>' +
    '</form></body></html>';
}

// thankYou 只带一句成功确认（greenhouse 计划的第一档文案），并把收到的字段回显出来：
// 回显是给我们自己看的——页面上出现 zhang / san 才算「填进去的那几格真被站点读走了」。
//
// h1 上那枚 id 是给「生成的那份序列」用的：browser 这一族没有「等页面加载完」这种原语
// （只有 navigate 自带等待），提交后要稳稳读到回执，就得等一枚只有回执页才有的选择器。
// 真站的确认页同样带这种稳定钩子（greenhouse 用的是 data-qa 一族），所以这不是为测试开后门。
function thankYou(id, rec) {
  const f = rec.fields || {};
  const file = (rec.files || {}).resume || {};
  return '<!doctype html><html><head><meta charset="utf-8"><title>Thanks</title></head>' +
    '<body><h1 id="apply_thanks">Thank you for applying</h1>' +
    '<p>Job ' + id + '. Name ' + escAttr(f.first_name || '') + ' ' + escAttr(f.last_name || '') +
    '. Email ' + escAttr(f.email || '') + '. Phone ' + escAttr(f.phone || '') +
    '. Resume ' + escAttr(file.filename || '(none)') + '</p></body></html>';
}

// parseMultipart 按 boundary 切 body，文本格进 fields、带 filename 的那格进 files。
//
// 只用标准库手写这一小段：一站点的收件证据要能算字节数（简历有没有真被传上来，不是只带了个文件名），
// 引第三方解析器会把「假看板」变成另一个被测依赖。
function parseMultipart(buf, ctype) {
  const fields = {}, files = {};
  const m = /boundary=(?:"([^"]+)"|([^;\s]+))/i.exec(String(ctype || ''));
  if (!m) return { fields: fields, files: files };
  const delim = Buffer.from('--' + (m[1] || m[2]));
  let pos = buf.indexOf(delim);
  if (pos < 0) return { fields: fields, files: files };
  pos += delim.length;
  while (pos < buf.length) {
    if (buf.slice(pos, pos + 2).toString() === '--') break; // 收尾的 --boundary--
    if (buf[pos] === 13 && buf[pos + 1] === 10) pos += 2;   // 跳过分隔符后的 CRLF
    const headEnd = buf.indexOf('\r\n\r\n', pos);
    if (headEnd < 0) break;
    const head = buf.slice(pos, headEnd).toString('utf8');
    const next = buf.indexOf(delim, headEnd + 4);
    if (next < 0) break;
    let body = buf.slice(headEnd + 4, next);
    if (body.length >= 2 && body[body.length - 2] === 13 && body[body.length - 1] === 10) {
      body = body.slice(0, body.length - 2); // 每段末尾那对 CRLF 属于分隔符，不属于内容
    }
    const nameM = /name="([^"]*)"/i.exec(head);
    const fileM = /filename="([^"]*)"/i.exec(head);
    if (nameM && nameM[1]) {
      if (fileM) {
        files[nameM[1]] = { filename: fileM[1], bytes: body.length, text: body.toString('utf8') };
      } else {
        fields[nameM[1]] = body.toString('utf8');
      }
    }
    pos = next + delim.length;
  }
  return { fields: fields, files: files };
}

function readBody(req) {
  return new Promise(function (resolve) {
    const chunks = [];
    req.on('data', function (c) { chunks.push(c); });
    req.on('end', function () { resolve(Buffer.concat(chunks)); });
    req.on('error', function () { resolve(Buffer.concat(chunks)); });
  });
}

http.createServer(function (req, res) {
  const path = String(req.url || '').split('?')[0];
  if (path === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (path === '/dead/jobs') { json(res, 404, { error: 'board not found' }); return; }
  if (path === '/acme/jobs') { json(res, 200, { jobs: jobs }); return; }
  if (path === '/__applied') { json(res, 200, { received: received }); return; }

  const mJob = /^\/jobs\/(\d+)$/.exec(path);
  if (mJob && req.method === 'GET') {
    const html = jobPage(parseInt(mJob[1], 10));
    if (!html) { json(res, 404, { error: 'no such job' }); return; }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end(html);
    return;
  }

  const mApply = /^\/jobs\/(\d+)\/apply$/.exec(path);
  if (mApply && req.method === 'POST') {
    const id = parseInt(mApply[1], 10);
    readBody(req).then(function (buf) {
      const parsed = parseMultipart(buf, req.headers['content-type']);
      const rec = {
        jobId: id,
        at: new Date().toISOString(),
        fields: parsed.fields,
        // 文件名与字节数进回执；正文只留前 400 字（够核对是不是那一份简历，不至于把整本 JSON 撑爆）。
        files: Object.keys(parsed.files).reduce(function (o, k) {
          const f = parsed.files[k];
          o[k] = { filename: f.filename, bytes: f.bytes, head: f.text.slice(0, 400) };
          return o;
        }, {})
      };
      received.push(rec);
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(thankYou(id, rec));
    });
    return;
  }

  json(res, 404, { error: 'no such route: ' + path });
}).listen(PORT, '127.0.0.1', () => console.log('fake-board on ' + PORT));
