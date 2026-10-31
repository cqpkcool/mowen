// 验证：knowledge 节点在**真产品链路**上把资料递到了模型，且「向量库不可用」真的挡住生成。
//
// 为什么必须有这一本（对应 docs/knowledge-base-embeddinggemma-qdrant.md 的 A4 e2e 那一半）：
// `internal/loop/nodes/knowledge_recall_test.go` 那 11 条走的是替身引擎 + 替身向量库，
// 而 `internal/kb/a3_recall_test.go` 走的是直接调 Service——两者都不碰 HTTP、不碰装配、
// 也不碰「Inject 出去的那一段文字到底进没进模型请求」。中间这三段是这条链最容易断的地方，
// 而且断点症状全是静默的：画布上知识节点照旧绿、输出照旧写着「检索到 3 条」，
// 模型却一个字都没收到（或反过来：资料没召回到也照样答）。
//
// 于是判据的证据面故意取两处：
//   ① 后端运行记录（/agentloop/runs/{rid} 的 nodeRuns）——节点自己怎么说；
//   ② 假模型落下的那份请求（fake_llm_kb.js 的 JSONL dump）——模型真的收到什么。
// 只有 ② 能证 ①。两处一起断言，才排掉「节点自说自话」这一族假绿。
//
// 2026-10-10 加了「面板上传文档入库」这一族，于是本书多出两个 MODE：
//   upload —— 真 multipart 打真服务、落真盘、进真 Qdrant，再把新灌的那一篇检索出来递进模型请求；
//   ui     —— 真浏览器里量那颗「入库」钮的显形、面板的覆盖几何、Esc 归属，以及面板**不回写**节点。
// upload 段为什么不能由既有两本测试代劳：`internal/kb/upload_test.go` 走的是替身嵌入引擎 + 替身向量库
// （它证的是「三道顺序」与逐枚点名），`handler/knowledge_handler_test.go` 走的是替身 face（它证的是
// 参数与状态码映射）。两段都不碰真盘与真库，于是这条链最要命的那一断——「面板灌进去的篇数与节点检索
// 到的篇数静默对不上」——恰好落在两本的缝里。upload 段因此把证据面取到**三处**：HTTP 回执、盘上文件、
// Qdrant 点数，最后再用一次真运行把它们与模型请求对上。
//
// 用法：node verify_knowledge_node.js <workerId> ready|down|upload|chunks|ui
// 环境变量：
//   MOWEN_E2E_BASE   被测服务基址
//   MOWEN_KB_CORPUS  语料目录（绝对路径，Windows 反斜杠会在 JSON 里转义，故由本脚本自己拼）
//   MOWEN_KB_DUMP    假模型的请求 dump 路径
//   MOWEN_KB_QDRANT  Qdrant 基址（点数核对用；down 模式不读）
//   MOWEN_KB_WORKSPACE 被测服务那份数据根下的工作区（缺省目录落点的判据用；ready 与 upload 段读）
//   MOWEN_KB_DEAD_URL 一台故意没人听的向量库地址（upload 段用它证「Ready 排在写盘之前」）
//   MOWEN_KB_CHUNKS_CORPUS chunks 段专属的空语料目录（块级写全在这条「e2e块库」台账上跑，与 ready/upload 分账）
//   MOWEN_KB_UIFILES upload/ui 段共用的夹具目录：本脚本往里写两枚 .md 与一枚 .doc，
//                    ui 段拿它喂 setInputFiles（浏览器不接受内存里的 File，只认盘上的）
const fs = require('fs');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8700';
const CORPUS = process.env.MOWEN_KB_CORPUS || '';
const DUMP = process.env.MOWEN_KB_DUMP || '';
const QDRANT = process.env.MOWEN_KB_QDRANT || 'http://127.0.0.1:6333';
const COLLECTION = process.env.MOWEN_KB_COLLECTION || 'mowen_kb_e2e_c600_o80';
const WORKSPACE = process.env.MOWEN_KB_WORKSPACE || '';
const WID = process.argv[2];
const MODE = process.argv[3] || 'ready';

if (!WID) {
  console.log('FAIL 缺少 workerId 参数');
  console.log('SUMMARY pass=0 fail=1');
  process.exit(1);
}

const API = BASE + '/api/ai/workers/' + encodeURIComponent(WID);
// 语料里三篇各埋一枚只有它才有的数字。判据认的就是这几枚字面：
// 命中与否、注入与否、串库与否，全都能用一枚数字判死，不需要语义判断。
const ZEPHYR = '7143';   // 紫鸢号那篇
const ORION = '8290';    // 猎户座那篇
const HATTER = '5501';   // 茶会那篇（干扰项，也是「零召回」那一格的靶子所在篇）
const QUERY = '紫鸢号的应急代码是多少';
const OFF_TOPIC = '潜水艇的舷窗型号是哪种';

// ───────────────────────────── 上传段（upload / ui）的靶子
// 每枚文档正文里埋一枚只有它才有的数字，与上面那三篇同一手法：
// 「面板灌进去的那一份，节点到底检索得到吗」这种问题不需要语义判断，认一枚数字就判得死。
const UP_NAME = 'e2e手册';   // 与 ready 段同名＝同一条台账（库按 员工+库名 寻址），面板与节点必须读同一本账
const UP = {
  alpha: { file: 'kb-up-alpha.md', num: '9011', label: '甲种校验码' },
  beta: { file: 'kb-up-beta.md', num: '9012', label: '乙种校验码' },
  gamma: { file: 'kb-up-gamma.md', num: '9013', label: '丙种校验码' },  // 混批退回那一格里合法的那枚：必须**不**落盘
  delta: { file: 'kb-up-delta.md', num: '9014', label: '丁种校验码' },  // 地址没人听那一格里的那枚：同样必须不落盘
  epsilon: { file: 'kb-up-epsilon.md', num: '9015', label: '戊种校验码' },
  zeta: { file: 'kb-up-zeta.md', num: '9016', label: '己种校验码' }
};
const LEGACY_DOC = 'kb-old-format.doc';   // 旧版 Office 二进制：唯一一枚注定被格式挡在门外的靶子
const UIFILES = process.env.MOWEN_KB_UIFILES || '';
// ui 段专属的**空**语料目录（由 run_knowledge_node.sh 现清现建后经 env 递进来）。
// 刻意不复用 CORPUS：upload 段已把 alpha/beta/epsilon 落进 CORPUS/kb-uploads，而入库按整目录递归扫——
// 若 ui 段也用 CORPUS，它「面板上传 2 枚 ⇒ 台账 +2」会被 upload 段的残留顶成 +N，红的样子像产品算错了账。
const UI_CORPUS = process.env.MOWEN_KB_UI_CORPUS || '';
const DEAD_URL = process.env.MOWEN_KB_DEAD_URL || '';

function upText(doc) {
  return '# ' + doc.label + '\n\n' + doc.label + '只在夜航班次里核对，值班表上不印。\n\n'
    + doc.label + '是 ' + doc.num + '，核对完要在台账上手签时间。\n';
}

/** 页内探针：按选择器量几何 + 中点回问 elementFromPoint，顺带取样例面板的标题/读数/卡数。
 *  「这一层到底露没露脸」只有几何答得了：读 textContent 在 display:none 时照样读得出，
 *  量子节点的 computed display 在父层被藏时仍是子节点自己那份 flex。
 *  必须自包含——playwright 只序列化函数源码，闭包里的外部变量在页内一律取不到。 */

/** 等「某个几何条件成立」，超时不抛：把「没等到」当成一个返回值往下递。
 *  原来这几处裸 await page.waitForFunction 一超时就把整段 ui 打断（变异台账里那次：
 *  一条断言没落下，后面 98 条判决一起没了影）。断言自己会红，不需要靠抛出来报错。 */
async function softWait(page, fn, ms) {
  try { await page.waitForFunction(fn, { timeout: ms || 8000 }); return true; } catch (e) { return false; }
}

/** 点一枚钮，走元素自己的 click()（不是 page.click 那套「先等显形再打」）：
 *  黑屏那一类回归里目标元素就在 DOM 里、只是被父层藏了，page.click 会抛 ⇒ 又是一次整段打断。
 *  点没点着、点的那一枚存不存在，都当事实返回给下面的 check 去判。 */
async function softClick(page, sel) {
  try {
    const el = await page.$(sel);
    if (!el) return false;
    await el.evaluate((n) => { n.click(); });
    return true;
  } catch (e) {
    return false;
  }
}

function kbColGeoProbe(spec) {
  var vis = function (sel) {
    var e = document.querySelector('.kbup-panel ' + sel);
    if (!e) return { present: false, w: -1, h: -1, hit: false };
    var r = e.getBoundingClientRect();
    var mid = document.elementFromPoint(Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
    return {
      present: true, w: Math.round(r.width), h: Math.round(r.height),
      hit: !!(mid && (mid === e || e.contains(mid)))
    };
  };
  var geo = {};
  spec.sels.forEach(function (s) { geo[s] = vis(s); });
  var t = document.querySelector('.kbup-panel ' + spec.titleSel);
  var n = document.querySelector('.kbup-panel ' + spec.noteSel);
  var panel = document.querySelector('.kbup-panel [data-kbup-info="colpanel"]');
  return {
    geo: geo,
    title: t ? (t.textContent || '').trim() : '',
    note: n ? (n.textContent || '').trim() : '',
    cards: panel ? panel.querySelectorAll(spec.cardSel).length : -1
  };
}

/* 集合面那一屏的整屏读数（2026-10-12）：上面一半是集合详情那张格，下面一半是翻页/勾选条 + 点列表。
 * 一律量「页面真画出来的字与控件状态」，不去读 _kbup 里的 JS 状态——状态对而没画，用户看到的仍是空白。
 * 同样必须自包含。 */
function kbColFaceProbe() {
  var q = function (s) { return document.querySelector('.kbup-panel ' + s); };
  var txt = function (s) { var e = q(s); return e ? (e.textContent || '').trim() : ''; };
  var detail = {};
  Array.prototype.forEach.call(
    document.querySelectorAll('.kbup-panel [data-kbup-info="col-detail"] .kbmp-drow'),
    function (row) {
      var k = row.querySelector('.kbmp-dk'), v = row.querySelector('.kbmp-dv');
      detail[(k ? k.textContent : '').trim()] = (v ? v.textContent : '').trim();
    });
  var list = q('[data-kbup-info="col-list"]');
  var cards = list ? list.querySelectorAll('.kbmp-scard').length : -1;
  var ids = [];
  if (list) {
    Array.prototype.forEach.call(list.querySelectorAll('.kbmp-scard-id'), function (e) {
      ids.push((e.textContent || '').trim());
    });
  }
  var size = q('[data-kbup-csize="size"]');
  var all = q('[data-kbup="col-all"]');
  var payload = document.querySelectorAll('.kbup-panel .kbmp-scard-payload');
  var pb = q('[data-kbup="col-payload"]');
  return {
    detail: detail,
    fieldsNone: txt('.kbmp-dfields-none'),
    fieldsRows: document.querySelectorAll('.kbup-panel .kbmp-dfields tbody tr').length,
    page: txt('[data-kbup-info="col-page"]'),
    sel: txt('[data-kbup-info="col-sel"]'),
    prevDisabled: q('[data-kbup="col-prev"]') ? q('[data-kbup="col-prev"]').disabled : null,
    nextDisabled: q('[data-kbup="col-next"]') ? q('[data-kbup="col-next"]').disabled : null,
    delDisabled: q('[data-kbup="col-delpts"]') ? q('[data-kbup="col-delpts"]').disabled : null,
    allChecked: all ? !!all.checked : null,
    allDisabled: all ? !!all.disabled : null,
    sizeOpts: size ? Array.prototype.map.call(size.options, function (o) { return o.getAttribute('value'); }) : [],
    sizeNow: size ? size.value : '',
    cards: cards,
    ids: ids,
    pickedCards: document.querySelectorAll('.kbup-panel .kbmp-scard-picked').length,
    copyBtns: document.querySelectorAll('.kbup-panel [data-kbup="col-copyid"]').length,
    payloadBtns: document.querySelectorAll('.kbup-panel [data-kbup="col-payload"]').length,
    payloadBtnText: pb ? (pb.textContent || '').trim() : '',
    payloadOpen: payload.length,
    payloadText: payload.length ? (payload[0].textContent || '') : ''
  };
}

/* 「库信息」那一整格的读数：四枚统计卡片 + 集合表逐行 + 新建/清空/探测三格的一次性回执。
 * 集合表只从 [data-kbup-info="cols"] 里取——详情那一格里也有一张 .kbmp-qtable（载荷字段索引表），
 * 全局选择器会把两张混成一张。 */
function kbInfoFaceProbe(coll) {
  var q = function (s) { return document.querySelector('.kbup-panel ' + s); };
  var txt = function (s) { var e = q(s); return e ? (e.textContent || '').trim() : ''; };
  var box = function (s) { var e = q(s); return { present: !!e, hidden: e ? !!e.hidden : null }; };
  var wrap = q('[data-kbup-info="cols"]');
  var rows = [];
  if (wrap) {
    Array.prototype.forEach.call(wrap.querySelectorAll('tbody tr'), function (tr) {
      var cells = Array.prototype.map.call(tr.cells, function (td) { return (td.textContent || '').trim(); });
      var del = tr.querySelector('[data-kbup="qd-delcol"]');
      var clr = tr.querySelector('[data-kbup="qd-clear"]');
      rows.push({
        name: cells[0] || '', cells: cells,
        hasDel: !!del, hasClear: !!clr,
        delCol: del ? del.getAttribute('data-kbup-col') : '',
        clearCol: clr ? clr.getAttribute('data-kbup-col') : ''
      });
    });
  }
  var fix = q('.kbmp-newcol-fix');
  var head = wrap ? wrap.querySelectorAll('.kbmp-qtable thead th').length : 0;
  var sum = 0;
  rows.forEach(function (r) { var n = Number((r.cells[3] || '').replace(/[^\d]/g, '')); if (!isNaN(n)) sum += n; });
  return {
    tileCount: document.querySelectorAll('.kbup-panel .kbmp-tile').length,
    tileSvc: txt('[data-kbup-info="tile-svc"]'),
    tileCols: txt('[data-kbup-info="tile-cols"]'),
    tilePoints: txt('[data-kbup-info="tile-points"]'),
    tileActive: txt('[data-kbup-info="tile-active"]'),
    probeNote: txt('[data-kbup-info="probe-note"]'),
    createNote: txt('[data-kbup-info="create-note"]'),
    clearNote: txt('[data-kbup-info="clear-note"]'),
    clearTip: txt('[data-kbup-info="clear-tip"]'),
    newcol: box('[data-kbup-info="newcol"]'),
    clearBox: box('[data-kbup-info="clear"]'),
    headCols: head,
    fixText: fix ? (fix.textContent || '').trim() : '',
    fixHasControl: !!q('[data-kbup-info="newcol"] select') || !!q('[data-kbup-info="newcol"] input[type="radio"]'),
    rows: rows,
    rowsHaveColl: rows.some(function (r) { return r.name.indexOf(coll) >= 0; }),
    tableSum: sum,
    serverNow: txt('[data-kbup-info="server"]')
  };
}

let pass = 0;
let fail = 0;
function check(name, ok, detail) {
  if (ok) {
    pass++;
    console.log('PASS ' + name);
  } else {
    fail++;
    console.log('FAIL ' + name + (detail ? ' :: ' + String(detail).slice(0, 400) : ''));
  }
}

async function req(method, url, obj) {
  const init = { method, headers: {} };
  if (obj !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(obj);
  }
  const r = await fetch(url, init);
  const t = await r.text();
  let j = null;
  try { j = JSON.parse(t); } catch (e) { /* 原样带回，判据自己红 */ }
  return { status: r.status, json: j, raw: t };
}
// 裸 fetch 要自己拆 {ok,data} 信封（本仓 e2e 的老坑：直接取 j.id 拿到 undefined）。
async function api(method, path, obj) {
  const r = await req(method, API + path, obj);
  if (!r.json || r.json.ok === false) {
    throw new Error(method + ' ' + path + ' 失败：HTTP ' + r.status + ' :: ' + r.raw.slice(0, 300));
  }
  return r.json.data;
}

function dumpLines() {
  if (!DUMP || !fs.existsSync(DUMP)) return [];
  return fs.readFileSync(DUMP, 'utf8').split('\n').filter((l) => l.trim() !== '').map((l) => {
    try { return JSON.parse(l); } catch (e) { return { messages: [] }; }
  });
}
// lastDumpText 把最后一次请求的全部 messages 拼成一坨文本——注入是否真到了模型那边，
// 比的是这一坨里有没有那段只存在于语料里的数字。
function lastDumpText(lines) {
  if (!lines.length) return '';
  const last = lines[lines.length - 1];
  return (last.messages || []).map((m) => String(m && m.content ? m.content : '')).join('\n');
}

// 画布节点与节点运行记录用的是**两个不同的键名**（entities.go：LoopNode 序列化叫 `type`，
// LoopNodeRun 叫 `nodeType`）。照一个键名通吃两处，另一处就永远是空数组——
// 而「空数组」在这条链上的表现是「没有知识节点」，看起来像产品坏了，其实是选择器坏了。
async function knowledgeNode() {
  const g = await api('GET', '/agentloop');
  const nodes = (g && g.nodes) || [];
  const kn = nodes.filter((n) => n && n.type === 'knowledge');
  return { all: nodes, kn: kn[0] || null, count: kn.length };
}

async function setWorkConfig(nid, cfg) {
  return api('PUT', '/agentloop/nodes/' + encodeURIComponent(nid), { workConfig: cfg });
}

async function runTask(task) {
  const d = await api('POST', '/agentloop/run', { task });
  return (d && (d.id || (d.run && d.run.id))) || '';
}

// waitSettled 在 Node 侧轮询到终态。不用 waitForFunction 那一类「条件何时成立由别人决定」的写法：
// 本套件会把 run 判成 done/error/aborted 三种终态，提前收工就是假绿。
// 这三个字面来自 loop/dao/entities.go 的 LoopStatus* 常量——节点运行与整轮运行共用同一套取值，
// 「成功」在这一层叫 done，不叫 ok（照 ok 写断言会得到一条恒红，且红得很像产品坏了）。
async function waitSettled(rid, timeoutMs) {
  const terminal = ['done', 'error', 'aborted', 'cancelled', 'canceled'];
  const deadline = Date.now() + (timeoutMs || 120000);
  let d = null;
  while (Date.now() < deadline) {
    d = await api('GET', '/agentloop/runs/' + encodeURIComponent(rid));
    const st = (d && (d.status || (d.run && d.run.status))) || '';
    if (terminal.indexOf(st) >= 0) return d;
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error('运行 ' + rid + ' 在 ' + timeoutMs + 'ms 内没进终态（最后状态 ' + ((d && d.status) || '?') + '）');
}

function nodeRuns(detail) {
  return (detail && (detail.nodeRuns || detail.node_runs)) || [];
}
function runOf(detail, type) {
  const list = nodeRuns(detail).filter((x) => x && x.nodeType === type);
  return list.length ? list[list.length - 1] : null;
}

// countPoints 直接问 Qdrant 要精确点数。ready 段用它证幂等，upload 段用它证「面板灌进去的那两篇
// 真的生成了向量、同名重传没有堆出第二份」。
// 集合不存在时 Qdrant 回 404 且没有 result，这里如实回 -1（不拿 0 冒充「空集合」——
// 「读不出字段」与「读出来是 0」是两件不同的事，后者会把人引向「入库没跑成」的错误自救方向）。
async function countPoints() {
  const r = await req('POST', QDRANT + '/collections/' + COLLECTION + '/points/count', { exact: true });
  if (!r.json || !r.json.result) return -1;
  return r.json.result.count;
}
// readyQdrant 只问「本机向量库在不应答」。开跑前集合还没建，能问的只有这一件。
// 判的是 HTTP 200——/readyz 回的是纯文本 "ok"，不是 JSON（产品那侧 rest.probe 同样只看状态码）。
async function readyQdrant() {
  const r = await req('GET', QDRANT + '/readyz');
  return r.status === 200;
}

// ───────────────────────────── 上传段的取证原语（只有真机能用）
// 这一段整套判据的牙都在「直接量盘」上：上传是同机、同源、同一个进程写的文件，
// 所以本脚本可以绕过 HTTP 去问文件系统——两本替身测试（kb 的替身向量库、handler 的替身 face）
// 都给不出这个证据面，它们各自只看得见自己那一层的账面。
const norm = (p) => String(p || '').replace(/[\\/]+/g, '/').replace(/\/+$/, '');
function isFile(p) {
  try { return fs.statSync(p).isFile(); } catch (e) { return false; }
}
function readIf(p) {
  try { return fs.readFileSync(p, 'utf8'); } catch (e) { return ''; }
}
function lsNames(dir) {
  try { return fs.readdirSync(dir).sort().join(','); } catch (e) { return ''; }
}
// 台账行按库名找（库按 员工+库名 寻址；同名重灌只会覆盖那一条，不会另起一条）。
function baseNamed(list, name) {
  const hit = (list || []).filter((b) => b && b.name === name);
  return hit.length ? hit[hit.length - 1] : null;
}

// postUpload 发一枚真 multipart。字段名 'files' 与 handler 的 kbUploadField、面板 append 的那枚
// 三方同源（web 包 static_kb_upload_fence_test.go 钉的是源码字面，这里钉的是真请求形状）。
// 返回 {status, json, raw}：判据要拿状态码与 message 原文判死，不能只比 ok。
async function postUpload(fields, files) {
  const fd = new FormData();
  (files || []).forEach((f) => {
    fd.append('files', new Blob([f.data], { type: 'text/markdown' }), f.name);
  });
  Object.keys(fields || {}).forEach((k) => fd.append(k, fields[k]));
  const r = await fetch(API + '/knowledge/uploads', { method: 'POST', body: fd });
  const t = await r.text();
  let j = null;
  try { j = JSON.parse(t); } catch (e) { /* 原样带回 */ }
  return { status: r.status, json: j, raw: t };
}
// 失败信封是拍平的 {ok:false, code, message}，没有 data —— 取 message 只能从顶层取。
function failMsg(res) {
  return String((res.json && res.json.message) || res.raw || '');
}
function okData(res) {
  return res.status === 200 && res.json && res.json.ok === true ? (res.json.data || {}) : null;
}

// ───────────────────────────── ui 段：真浏览器里那颗「入库」钮与那张覆盖面板
//
// 为什么这一段非浏览器不可（HTTP 段与 static_kb_upload_fence_test.go 都代劳不了）：
//   · 入口挂在侧栏「选中」那一行，而那一行只在**选中知识域卡片**时才长出来，跑起来时整排动作钮撤掉。
//     这种「按状态与类型分叉出来的 DOM」，静态比对只看得见源码里写了没写，看不见切得对不对。
//   · 面板的覆盖几何承重：.rf-cv-body 是 flex 行，面板若在流里就成第三根 flex 项，把视口与侧栏
//     一起挤窄——症状是「面板只盖住半屏、画布还露着一截」，只有量 rect 才看得见。
//   · Esc 归谁：画布弹窗、节点弹窗、这张面板三层共用一个键，抢错的那一态在 HTTP 面上不存在。
//
// ⚠️ harness.js 里 require 的是 playwright-core，所以这份 require 必须**延迟到这里**才做：
//    ready/down/upload 三段一行浏览器代码都不碰，把它们的可用性挂在「装没装 playwright」上是错的。
async function runUiMode() {
  const H = require('./lib/harness.js');
  const UI_NAME = 'e2e手册-ui';
  const UI = {
    eta: { file: 'kb-ui-eta.md', num: '9031', label: '庚种校验码' },
    theta: { file: 'kb-ui-theta.md', num: '9032', label: '辛种校验码' },
    iota: { file: 'kb-ui-iota.md', num: '9033', label: '壬种校验码' }
  };
  if (!UIFILES) throw new Error('缺 MOWEN_KB_UIFILES（ui 段的文件夹具目录；浏览器只认盘上的文件）');
  if (!UI_CORPUS) throw new Error('缺 MOWEN_KB_UI_CORPUS（ui 段专属的空语料目录；与 upload 段共用 CORPUS 会把「+2」顶成「+8」）');
  fs.rmSync(UI_CORPUS, { recursive: true, force: true });
  fs.mkdirSync(UI_CORPUS, { recursive: true });
  fs.mkdirSync(UIFILES, { recursive: true });
  const uiPaths = {};
  Object.keys(UI).forEach((k) => {
    fs.writeFileSync(path.join(UIFILES, UI[k].file), upText(UI[k]), 'utf8');
    uiPaths[k] = path.join(UIFILES, UI[k].file);
  });
  const docPath = path.join(UIFILES, LEGACY_DOC);
  fs.writeFileSync(docPath, '旧版二进制的假字节', 'utf8');

  // 面板三格的初值取自**节点现值**：要判得开，就得把节点填成一份与「台账」「缺省工作目录」都不同的值。
  const { kn } = await knowledgeNode();
  check('ui 段画布里确有 knowledge 节点', !!kn, kn ? '' : '节点缺失');
  if (!kn) return;
  await setWorkConfig(kn.id, {
    kbName: UI_NAME, kbRootPath: UI_CORPUS, topK: 3, minScore: 0.01, queryFrom: 'task'
  });
  const cfgNow = ((await knowledgeNode()).kn || {}).workConfig || {};
  // 开面板那份口径先在 Node 侧取一次：浏览器里的 accept 与两行提示必须与它同值。两处各抄一份
  // 就是「改了配置、界面还按旧清单拦人」那一坑的第二个出处。
  const pol = (await api('GET', '/knowledge/bases')).upload || {};
  const upDir = path.join(UI_CORPUS, 'kb-uploads');

  // ui 段的账面读数按 UI_NAME 那条台账找（这一趟灌的是另一条账，与 upload 段那条分开记）。
  const ledgerUI = async () => {
    const i = await api('GET', '/knowledge/bases');
    const b = baseNamed((i && i.bases) || [], UI_NAME);
    return { docs: b ? Number(b.docCount) : 0, points: await countPoints() };
  };

  let browser = null;
  try {
    try {
      browser = await H.launch();
    } catch (e) {
      // 起不来浏览器＝环境不配合（没有 Chrome，或没装 playwright-core），不是面板坏了。
      // run_knowledge_node.sh 在跑这一段之前会先问一次，所以走到这里已经是少数派形状；
      // 红字仍要说清是哪一件，否则下一位会把「找不到 Chromium」读成「入库入口不存在」。
      check('ui 段起得来浏览器（缺 Chrome 或 playwright-core 都是环境件，不是产品件）', false,
        (e && e.message ? e.message : e) || '');
      return;
    }
    const { page } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });
    await page.evaluate((id) => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode.rf-knowledge', { timeout: 15000 });

    // 量「真的看得见」的那把尺子在这里再实现一份（同一条硬事实的出处在 verify_compact_panel.js 的
    // sideTabStateIn）：clientHeight 含 padding，被裁与被压住的元素照样有尺寸，所以内容盒要自己减掉
    // padding，并拿中点回问 elementFromPoint。两处量的对象不同（那边是侧栏面板，这里是按钮与覆盖层），
    // 所以各留一份：抽成公共库会让两边都想改窄它，而窄掉的那半边没人看得见。
    await page.evaluate(() => {
      const box = function (el) {
        const cs = window.getComputedStyle(el);
        return {
          w: el.clientWidth - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0),
          h: el.clientHeight - (parseFloat(cs.paddingTop) || 0) - (parseFloat(cs.paddingBottom) || 0),
          cssHidden: cs.display === 'none' || cs.visibility === 'hidden' || cs.opacity === '0'
        };
      };
      const shown = function (el) {
        if (!el) return false;
        const b = box(el);
        return !b.cssHidden && !!el.offsetParent && b.w > 8 && b.h > 8;
      };
      window.__seen = function (el) {
        if (!shown(el)) return false;
        const r = el.getBoundingClientRect();
        const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
        return !!hit && (hit === el || el.contains(hit) || hit.contains(el));
      };
      window.__box = function (el) {
        if (!el) return null;
        const r = el.getBoundingClientRect();
        return { w: Math.round(r.width), h: Math.round(r.height), l: Math.round(r.left), t: Math.round(r.top) };
      };
    });

    // ── 1. 入口：只在知识域那一行，而且真点得到
    await page.click('.rf-canvas-modal .rf-cnode.rf-knowledge');
    await page.waitForTimeout(400);
    const entry = await page.evaluate((nid) => {
      const root = document.querySelector('.rf-canvas-modal');
      const btn = root.querySelector('[data-cv="kb-upload"]');
      const edit = root.querySelector('[data-cv="edit-node"]');
      return {
        count: root.querySelectorAll('[data-cv="kb-upload"]').length,
        nid: btn ? btn.getAttribute('data-nid') : '',
        label: btn ? btn.textContent.trim() : '',
        btnSeen: window.__seen(btn),
        editSeen: window.__seen(edit)
      };
    }, kn.id);
    check('选中知识域卡片后「管理」恰有一枚，且挂在**这颗**节点上（挂错卡片就是按下去不知打开谁的面板）',
      entry.count === 1 && entry.nid === kn.id, JSON.stringify(entry));
    check('「管理」那枚真看得见也点得到（内容盒与中点回问一起量；只有类名不算）',
      entry.btnSeen && entry.label === '管理', JSON.stringify(entry));
    check('它与「编辑」并排住在同一行（用户指的位置就是那一行右侧那一格）',
      entry.editSeen, JSON.stringify(entry));

    // 反证：别的类型不许长出入口。挑画布里既有那枚模型卡片——入口挂上去就是一枚假旋钮
    // （面板开得了，但那颗节点根本没有知识域台账，三格初值全是空的）。
    //
    // 单击模型卡片会命中它那枚 .rf-cicon-cfg 图标——该图标的既定语义是「打开本节点的配置弹窗」
    // （见 verify_compact_panel.js 钉的那条入口），于是点卡片顺带把弹窗叠了上来，正压在侧栏那一行
    // 「编辑」之上：元素在、尺寸也量得到（40×21），可中点回问命中的却是弹窗，__seen 判它不可见。
    // 这一步要量的是「选中模型卡片后侧栏那一行没有入库钮、编辑照旧在」，与配置弹窗无关，
    // 所以先把弹窗关掉（关掉只移除遮罩，选中态留在 cv.selNodes 里），再量侧栏那一行。
    await page.click('.rf-canvas-modal .rf-cnode.rf-model');
    await page.waitForSelector('.rf-node-modal', { timeout: 8000 });
    await page.click('.rf-node-modal .modal-head [data-al-close]');
    await page.waitForTimeout(400);
    const wrong = await page.evaluate(() => {
      const root = document.querySelector('.rf-canvas-modal');
      return {
        count: root.querySelectorAll('[data-cv="kb-upload"]').length,
        editShown: window.__seen(root.querySelector('[data-cv="edit-node"]'))
      };
    });
    check('选中模型节点那一行没有「入库」钮，而「编辑」照旧在（缺的是这一类，不是整排钮坏了）',
      wrong.count === 0 && wrong.editShown === true, JSON.stringify(wrong));
    await page.click('.rf-canvas-modal .rf-cnode.rf-knowledge');
    await page.waitForTimeout(300);

    // ── 2. 点开面板：覆盖几何 + 三格初值 + 口径与 HTTP 同源
    const before = await page.evaluate(() => ({
      vp: window.__box(document.querySelector('.rf-canvas-modal [data-cv="viewport"]')),
      side: window.__box(document.querySelector('.rf-canvas-modal .rf-cv-side'))
    }));
    await page.click('.rf-canvas-modal [data-cv="kb-upload"]');
    await page.waitForSelector('.kbup-panel.active', { timeout: 15000 });
    await page.waitForTimeout(1200);   // 面板开起来现读一次 GET（状态与口径），等它落进那两行提示
    // 默认 Tab（2026-10-10 用户裁定「默认选择文档page」）：开面板就落在「文档块」格——
    // 钉的是 tab 与 pane 两头的 .active，单头对了就是「Tab 亮了但格子没跟上」的半截状态。
    const defTab = await page.evaluate(() => ({
      tabActive: (() => { const t = document.querySelector('.kbup-panel [data-kbup-tab="docs"]'); return !!t && t.classList.contains('active'); })(),
      paneActive: (() => { const p = document.querySelector('.kbup-panel [data-kbup-pane="docs"]'); return !!p && p.classList.contains('active'); })()
    }));
    check('面板默认落在「文档块」格（Tab 与 pane 两头都亮，不用先点一次 Tab）',
      defTab.tabActive && defTab.paneActive, JSON.stringify(defTab));
    // 主框架同款页签（2026-10-10）：active Tab 用正文那档深底（--editor-bg）填充——
    // 「页签从正文里长出来」是几何事实，量 computed bg 相等才算数；各写各的色就是漂了。
    const tabFill = await page.evaluate(() => {
      const t = document.querySelector('.kbup-panel [data-kbup-tab="docs"].active');
      const m = document.querySelector('.kbup-panel .kbmp-main');
      return {
        tabBg: t ? window.getComputedStyle(t).backgroundColor : '',
        mainBg: m ? window.getComputedStyle(m).backgroundColor : ''
      };
    });
    check('active 页签底色与正文区同档（dock-tab 那种「长出来」的形状，不是两种灰各画各的）',
      tabFill.tabBg !== '' && tabFill.tabBg === tabFill.mainBg, JSON.stringify(tabFill));
    // 三格内容的内距（2026-10-11 用户指定 8px 16px）：规则挂在 .active 上，display:none 的那两格
    // 级联里根本没有这条 padding——必须逐格切过去、等它显形再量，量完回到默认的文档块格。
    const panePadSeq = [];
    for (const tabName of ['docs', 'upload', 'search']) {
      await page.click('.kbup-panel [data-kbup-tab="' + tabName + '"]');
      await page.waitForSelector('.kbup-panel [data-kbup-pane="' + tabName + '"].active', { timeout: 5000 });
      panePadSeq.push(await page.evaluate((name) => {
        const p = document.querySelector('.kbup-panel [data-kbup-pane="' + name + '"]');
        return p ? window.getComputedStyle(p).padding : '';
      }, tabName));
    }
    await page.click('.kbup-panel [data-kbup-tab="docs"]');
    await page.waitForSelector('.kbup-panel [data-kbup-pane="docs"].active', { timeout: 5000 });
    await page.waitForTimeout(200);
    check('三格内容都有 8px 16px 内距（逐格切过去量；文档块格那条是用户先加的，两格表单随后补齐）',
      panePadSeq.join(',') === '8px 16px,8px 16px,8px 16px', JSON.stringify(panePadSeq));
    // 头部＝主框架 .chat-head 形状（2026-10-11 用户裁定）：6px 内距 + --titlebar 那档底——
    // 量的是这两样，类名挂着但仍是 Qdrant 那档（8px 12px + --panel-bg）时这里就红。
    const headShape = await page.evaluate(() => {
      const h = document.querySelector('.kbup-panel .qp-head');
      if (!h) return { pad: '', bg: '' };
      const cs = window.getComputedStyle(h);
      return { pad: cs.padding, bg: cs.backgroundColor };
    });
    check('面板头部是 chat-head 那一条（6px 内距 + --titlebar 底，不再是 Qdrant 那档深底）',
      headShape.pad === '6px' && headShape.bg === 'rgb(60, 63, 65)', JSON.stringify(headShape));
    // 左栏拖动条（col-resizer）：存在的判据不是「DOM 里有那枚 div」，是拖一次左栏真的变宽。
    const railBefore = await page.evaluate(() => {
      const r = document.querySelector('.kbup-panel .kbmp-doc-rail');
      return r ? Math.round(r.getBoundingClientRect().width) : 0;
    });
    const barBox = await page.locator('.kbup-panel [data-kbup="rail-resizer"]').boundingBox();
    const barCursor = await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="rail-resizer"]');
      return b ? window.getComputedStyle(b).cursor : '';
    });
    if (barBox) {
      await page.mouse.move(barBox.x + barBox.width / 2, barBox.y + 200);
      await page.mouse.down();
      await page.mouse.move(barBox.x + barBox.width / 2 + 90, barBox.y + 200, { steps: 6 });
      await page.mouse.up();
      await page.waitForTimeout(150);
    }
    const railAfter = await page.evaluate(() => {
      const r = document.querySelector('.kbup-panel .kbmp-doc-rail');
      return r ? Math.round(r.getBoundingClientRect().width) : 0;
    });
    check('左栏右侧那枚 col-resizer 真能拖动改宽（cursor:col-resize + 拖一次左栏变宽，不是摆设）',
      barCursor === 'col-resize' && railBefore > 0 && railAfter > railBefore,
      JSON.stringify({ barCursor, railBefore, railAfter, hasBar: !!barBox }));
    // 2026-10-11 二次裁定（用户对照主框架截图）：拖动条要与主框架那枚外观一致——
    // 通顶通底（topGap/bottomGap 均为 0）、方角（无 border-radius）。
    // 当日晚间用户再裁定「框架布局照全局默认配置弹窗」：左栏改成 .wm-cats 那张描边卡片，
    // 旧裁定「左栏不许画边线」作废——railBorder 改钉 1px solid；拖动条仍与壳同顶同底。
    const barGeo = await page.evaluate(() => {
      const shell = document.querySelector('.kbup-panel .kbmp-shell');
      const b = document.querySelector('.kbup-panel [data-kbup="rail-resizer"]');
      const rail = document.querySelector('.kbup-panel .kbmp-doc-rail');
      if (!shell || !b || !rail) return { ok: false };
      const s = shell.getBoundingClientRect(), r = b.getBoundingClientRect();
      const cs = window.getComputedStyle(rail);
      const bcs = window.getComputedStyle(b);
      return {
        ok: true,
        topGap: Math.round(r.top - s.top),
        bottomGap: Math.round(s.bottom - r.bottom),
        radius: bcs.borderRadius,
        railBorder: cs.borderTopWidth + ' ' + cs.borderTopStyle
      };
    });
    check('拖动条与壳通顶通底（0 间隙）、方角；左栏照全局配置弹窗是 1px 描边卡片',
      barGeo.ok && barGeo.topGap === 0 && barGeo.bottomGap === 0 && barGeo.radius === '0px' && barGeo.railBorder === '1px solid',
      JSON.stringify(barGeo));
    // 框架三钉（2026-10-11 用户裁定删除正文内缩，让左侧文档列表一屏显示更多）：
    // ① 正文不再内缩（padding 0px）；
    // ② 左栏卡片皮：描边 + --bg 底（2026-10-11 再裁定：底色与主框架 worker 列表同档，不再是 --titlebar）；
    // ③ 面板底部一条通栏底栏（.kbmp-foot，旧 .qp-foot 仍禁——gone.foot 那条钉子在下面守着）。
    const frameGeo = await page.evaluate(() => {
      const body = document.querySelector('.kbup-panel .qp-body');
      const rail = document.querySelector('.kbup-panel .kbmp-doc-rail');
      const foot = document.querySelector('.kbup-panel .kbmp-foot');
      const panel = document.querySelector('.kbup-panel');
      if (!body || !rail || !foot || !panel) return { ok: false };
      const bcs = window.getComputedStyle(body), rcs = window.getComputedStyle(rail);
      const fr = foot.getBoundingClientRect(), pr = panel.getBoundingClientRect();
      return {
        ok: true,
        bodyPad: bcs.padding,
        railBorder: rcs.borderTopWidth + ' ' + rcs.borderTopStyle,
        railBg: rcs.backgroundColor,
        footH: Math.round(fr.height),
        footFullW: Math.round(fr.left) === Math.round(pr.left) && Math.round(fr.right) === Math.round(pr.right)
      };
    });
    check('框架：正文贴边 0px、左栏 --bg 底描边卡片、底部通栏底栏',
      frameGeo.ok && frameGeo.bodyPad === '0px' &&
      frameGeo.railBorder === '1px solid' && frameGeo.railBg === 'rgb(43, 43, 43)' &&
      frameGeo.footH > 0 && frameGeo.footFullW, JSON.stringify(frameGeo));
    const geo = await page.evaluate(() => {
      const p = document.querySelector('.kbup-panel');
      const host = document.querySelector('.rf-canvas-modal .modal-box');
      const cs = window.getComputedStyle(p);
      const pr = p.getBoundingClientRect(), hr = host.getBoundingClientRect();
      const mid = document.elementFromPoint(pr.left + pr.width / 2, pr.top + pr.height / 2);
      // 真正的回归尺子：面板必须盖住标题栏（旧缺陷只盖 .rf-cv-body，标题栏露在外面）。
      // 2026-10-19 四轮起工具组（原 .rf-cv-toolbar 那一行）已并进 .modal-head，所以 Chrome 只剩标题栏一片；
      // 顺带钉「那一行确实没了」——按钮若又在标题栏下面单独起一行，就是回退。
      // 用 elementFromPoint 回问「那一片最上面是谁」——被盖住时命中面板，露着时命中标题栏。
      const hitsPanel = (x, y) => { const e = document.elementFromPoint(x, y); return !!e && (e === p || p.contains(e)); };
      const headHit = hitsPanel(hr.left + hr.width / 2, hr.top + 8);
      const tb = document.querySelector('.rf-canvas-modal .rf-cv-toolbar');
      const txt = (n) => { const e = p.querySelector('[data-kbup="' + n + '"]'); return e ? (e.textContent || '') : ''; };
      return {
        inHost: !!p.parentElement && p.parentElement.classList.contains('modal-box'),
        pos: cs.position, display: cs.display,
        cover: {
          dl: Math.round(pr.left - hr.left), dt: Math.round(pr.top - hr.top),
          dr: Math.round(hr.right - pr.right), db: Math.round(hr.bottom - hr.bottom)
        },
        coversHost: Math.abs(pr.left - hr.left) <= 2 && Math.abs(pr.top - hr.top) <= 2 &&
          Math.abs(hr.right - pr.right) <= 2 && Math.abs(hr.bottom - pr.bottom) <= 2,
        coversChrome: headHit && !tb, headHit, toolbarGone: !tb,
        onTop: !!mid && (mid === p || p.contains(mid)),
        vpNow: window.__box(document.querySelector('.rf-canvas-modal [data-cv="viewport"]')),
        sideNow: window.__box(document.querySelector('.rf-canvas-modal .rf-cv-side')),
        state: txt('state'), notice: txt('notice'),
        // 2026-10-11 用户裁定：头部 state 徽 / 右端读数 / 刷新按钮 整组从面板摘掉（信息沉进各格）。
        // 这里改钉「它们确实不在」——和尾注那条同范式。
        refreshPresent: !!p.querySelector('[data-kbup="refresh"]'),
        statsPresent: !!p.querySelector('[data-kbup="stats"]'),
        collPresent: !!p.querySelector('.kbmp-coll'),
        // 尾注自 2026-10-10 末轮起整块摘掉（用户红框圈掉那三行）：这里改钉「它确实不在」。
        footPresent: !!p.querySelector('.qp-foot'),
        footText: (p.querySelector('.qp-foot') || {}).textContent || ''
      };
    });
    check('面板宿主是整张弹窗的 .modal-box 而不是画布那一格（挂错宿主就盖不住标题栏与工具条）',
      geo.inHost, geo.inHost ? '' : JSON.stringify(geo));
    check('面板是 absolute 出流（回到流里就是 .modal-box 那根 flex 列里多出来的一项）',
      geo.pos === 'absolute' && geo.display === 'flex', geo.pos + '/' + geo.display);
    check('面板铺满整张弹窗（四边各差 ≤2px；只盖半屏就是当年那个缺陷复活）',
      geo.coversHost, JSON.stringify(geo.cover));
    check('面板真的盖住标题栏，且旧工具条那一行已不在（回问最上面是它，不是「Worker Agent Loop 画布」标题；工具组 2026-10-19 四轮起并进标题栏）',
      geo.coversChrome, '标题栏命中=' + geo.headHit + ' 工具条已删=' + geo.toolbarGone);
    check('面板中点回问命中的是它自己（视口、侧栏与小地图全被压住，用户看得见的只有它）',
      geo.onTop, '—');
    check('面板开着时视口与侧栏一字未被挤窄（几何之外还要量兄弟：absolute 承诺的是这一件事）',
      JSON.stringify(geo.vpNow) === JSON.stringify(before.vp) &&
      JSON.stringify(geo.sideNow) === JSON.stringify(before.side),
      '视口 ' + JSON.stringify(before.vp) + '→' + JSON.stringify(geo.vpNow) +
      ' / 侧栏 ' + JSON.stringify(before.side) + '→' + JSON.stringify(geo.sideNow));
    // 2026-10-11 用户裁定：头部 state 徽（「嵌入=… 向量库=…」那一句）/ 右端读数 / 刷新按钮整组摘掉。
    // 它们不再出现在面板头部——环境就绪与否由各格内部提示与上传口径文案承载，不再养第二套状态行。
    check('面板头部不再挂状态徽/读数/刷新按钮（与节点输出同源那句状态，已从面板摘除）',
      geo.refreshPresent === false && geo.statsPresent === false && geo.collPresent === false && geo.state === '',
      'refresh=' + geo.refreshPresent + ' stats=' + geo.statsPresent + ' coll=' + geo.collPresent + ' state=' + JSON.stringify(geo.state));
    // 2026-10-10 末轮用户裁定：尾注那三行（写进上传子目录 / 不改节点配置 / 首次建索引要几分钟）
    // 不再显示。它原本要防的「改了这里就等于改了节点」那种误解，已由三格整体收起这件事本身消除——
    // 面板没有一格能填「灌进哪儿」，留一句指着「上面几格」的话反而是句已经不成立的话。
    check('面板不再挂尾注（那三行与「不改画布上那颗节点的配置」一起摘掉）',
      geo.footPresent === false && geo.footText === '',
      '存在=' + geo.footPresent + ' :: ' + geo.footText.slice(0, 200));
    // ── 2b. 「库信息」Tab（2026-10-11 新增）：只读展示向量服务器地址端口 + 数据目录(kbRootPath)。
    // 切过去显形后量那两枚值的文本——隐藏格 h=0、文本取不到，所以必须先点过去 active 再读。
    await page.click('.kbup-panel [data-kbup-tab="info"]');
    await page.waitForSelector('.kbup-panel [data-kbup-pane="info"].active', { timeout: 5000 });
    await page.waitForTimeout(300);
    const infoRead = await page.evaluate(() => {
      const q = (n) => { const e = document.querySelector('.kbup-panel [data-kbup-info="' + n + '"]'); return e ? (e.textContent || '').trim() : ''; };
      return {
        tabPresent: !!document.querySelector('.kbup-panel [data-kbup-tab="info"]'),
        server: q('server'),
        dir: q('dir'),
        note: q('note')
      };
    });
    check('「库信息」Tab 存在且切过去后显示向量服务器地址与数据目录（两项均非空）',
      infoRead.tabPresent && infoRead.server !== '' && infoRead.dir !== '',
      JSON.stringify(infoRead));
    // ── 2b2. 「库信息」格的向量服务行（2026-10-11 用户红框：这一格缺了主框架 Qdrant 面板那份
    // 信息）：状态一句话 + 启动/停止一枚钮（按 reachable 换面）+ 集合清单表。切 Tab 那一下已经
    // 触发了一次 GET /api/ai/qdrant/status，这里等那张表真的画出来再量——真库在应答，钮面必须是
    // 「停止」（服务启动时可用点击停止），集合表必须列出本套件那个集合（维度 768、挂着「知识库在用」旗）。
    // 刻意**不点**那枚钮：这台真库不是本服务拉起的，点下去后端会按 409 原话拒掉——
    // 「拒绝路径」由 handler 与 Local 的替身测试钉，ui 段只钉「钮面方向没错」。
    await page.waitForFunction(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-toggle"]');
      return b && b.textContent.trim() !== '启动' && b.textContent.trim() !== '';
    }, { timeout: 8000 });
    const qdRead = await page.evaluate((coll) => {
      const q = (n) => { const e = document.querySelector('.kbup-panel [data-kbup-info="' + n + '"]'); return e ? (e.textContent || '').trim() : ''; };
      const btn = document.querySelector('.kbup-panel [data-kbup="qd-toggle"]');
      const rows = Array.from(document.querySelectorAll('.kbup-panel .kbmp-qtable tbody tr'))
        .map((tr) => Array.from(tr.cells).map((td) => td.textContent.trim()));
      return {
        svc: q('svc'), svcNote: q('svc-note'),
        btn: btn ? btn.textContent.trim() : '', btnDisabled: btn ? btn.disabled : null,
        rows,
        hasColl: rows.some((r) => (r[0] || '').indexOf(coll) >= 0),
        flagOnColl: rows.some((r) => (r[0] || '').indexOf(coll) >= 0 && (r[0] || '').indexOf('知识库在用') >= 0),
        dim768: rows.some((r) => r.indexOf('768') >= 0)
      };
    }, COLLECTION);
    check('「库信息」格亮出向量服务状态行：真库在应答 ⇒ 状态是「运行中」、钮面是「停止」且可点',
      qdRead.svc.indexOf('运行中') >= 0 && qdRead.btn === '停止' && qdRead.btnDisabled === false,
      JSON.stringify(qdRead));
    check('「库信息」格的集合表列出本套件集合：768 维、挂着「知识库在用」旗（与 ready 段灌进去的那份同源）',
      qdRead.hasColl && qdRead.dim768 && qdRead.flagOnColl,
      'rows=' + JSON.stringify(qdRead.rows) + ' svcNote=' + qdRead.svcNote);
    // ── 2b3. 点集合名 → 样例面板（2026-10-11 用户截图：点进去整格全黑，「← 返回」也摸不到）。
    // 样例面板与 .kbmp-info 是同层互斥的两枚，换面靠给 .kbmp-info 挂 hidden——它一旦成了面板的
    // 父节点，面板（连返回钮）就被连坐藏掉，而这一层没有任何编译期/文本层信号。
    // 所以判「显形」只量几何 + 中点回问 elementFromPoint：读 textContent、或量子节点的
    // computed display，在父层 display:none 时全都照样给得出（原来那句「切走再切回」的
    // check(..., true, '') 就是这种恒真断言，本轮一并换成真判据）。
    const QCOL = '.kbmp-qname[data-kbup-qcol="' + COLLECTION + '"]';
    const clicked = await page.evaluate((sel) => {
      const el = document.querySelector('.kbup-panel ' + sel);
      if (!el) return false;
      el.click();
      return true;
    }, QCOL);
    check('集合表里本套件那一行的集合名是可点的那一枚（data-kbup-qcol 挂着集合名）', clicked === true, QCOL);
    const colOpenSeen = await softWait(page, () => {
      const p = document.querySelector('.kbup-panel [data-kbup-info="colpanel"]');
      return !!p && p.getBoundingClientRect().height > 0;
    });
    const colOpen = await page.evaluate(kbColGeoProbe, {
      sels: ['.kbmp-info', '[data-kbup-info="colpanel"]', '[data-kbup="col-back"]', '[data-kbup="col-search"]'],
      titleSel: '[data-kbup-info="col-title"]',
      noteSel: '[data-kbup-info="col-note"]',
      cardSel: '.kbmp-scard'
    });
    const gInfo = colOpen.geo['.kbmp-info'], gPanel = colOpen.geo['[data-kbup-info="colpanel"]'];
    const gBack = colOpen.geo['[data-kbup="col-back"]'];
    // 面板本体只量尺寸（它可能比视口高，中点回问会落到视口外 ⇒ 那一档交给下面那枚「← 返回」的 hit 证）。
    // 等显形的结果一起写进 detail：等到没等到都是这一格的事实，不许被下面那条 check 吞掉。
    check('点集合名后样例面板真的显形（有尺寸），库信息格本体收起（尺寸归零＝那一层真被藏了）',
      gPanel.present && gPanel.h > 40 && gInfo.present && gInfo.w === 0 && gInfo.h === 0,
      'waitSeen=' + colOpenSeen + ' ' + JSON.stringify(colOpen.geo));
    check('「← 返回」与「搜索」跟着露脸（黑屏那次它们正是被父层一起藏掉的，用户当时没有任何出口）',
      gBack.present && gBack.h > 0 && gBack.hit
      && colOpen.geo['[data-kbup="col-search"]'].h > 0,
      'waitSeen=' + colOpenSeen + ' ' + JSON.stringify(colOpen.geo));
    check('样例面板真读到了这个集合里的向量点（≥1 张卡，标题点名刚点的那一个集合）',
      colOpen.cards >= 1 && colOpen.title.indexOf(COLLECTION) >= 0,
      'cards=' + colOpen.cards + ' title=' + JSON.stringify(colOpen.title) + ' note=' + JSON.stringify(colOpen.note));
    // ── 2b4. 集合面这一屏的两半（2026-10-12 用户按同一张红框改的形状）：上半是**集合详情**
    // （状态 / 维度 / 度量 / 点数 / 已建索引的向量 / 段数 / 优化器 / 载荷落盘 / 知识库在用 + 载荷字段索引），
    // 下半是**向量点的游标翻页浏览器**（全选 / 已选 / 删选中 / 上一页·读数·下一页 / 每页条数）。
    // 判据一律量页面上的字与控件状态：详情那一路是**第二次**往返（点集合名会同时发 detail + points 两读），
    // 路由掉一处、或投影少一格，在这里都会红而不是留一片空白。
    const detailSeen = await softWait(page, () => {
      const b = document.querySelector('.kbup-panel [data-kbup-info="col-detail"] .kbmp-dgrid');
      return !!b;
    });
    // 详情与点列表是**两发**并发请求：只等详情画出来就量的话，勾选条上量到的是「读取中」那一档的灰态。
    const listSettled = await softWait(page, () => {
      const n = document.querySelector('.kbup-panel [data-kbup-info="col-note"]');
      return !!n && (n.textContent || '').indexOf('读取中') < 0;
    });
    const face = await page.evaluate(kbColFaceProbe);
    const DETAIL_KEYS = ['状态', '向量维度', '距离度量', '点数', '已建索引的向量', '段数', '优化器', '载荷落盘', '知识库在用'];
    check('集合详情九格全画出来（格名逐一点名，缺哪一格都会在这里红，而不是少一行字）',
      detailSeen && listSettled && DETAIL_KEYS.every((k) => Object.prototype.hasOwnProperty.call(face.detail, k))
      && Object.keys(face.detail).length === DETAIL_KEYS.length,
      'detailSeen=' + detailSeen + ' listSettled=' + listSettled + ' keys=' + JSON.stringify(Object.keys(face.detail)));
    check('详情里维度与度量是本套件那一份真值（768 维 · Cosine，与 ready 段建库时同源）',
      face.detail['向量维度'] === '768' && face.detail['距离度量'] === 'Cosine',
      JSON.stringify({ dim: face.detail['向量维度'], dist: face.detail['距离度量'] }));
    check('状态/点数/段数三格读到的是数不是「—」（读失败时界面必须说人话，不许留占位符糊过去）',
      !!face.detail['状态'] && face.detail['状态'] !== '—'
      && face.detail['点数'] !== '' && face.detail['点数'] !== '—'
      && face.detail['段数'] !== '' && face.detail['段数'] !== '—',
      JSON.stringify(face.detail));
    check('「知识库在用」对这一个是「是」、载荷落盘给得出是或否（两枚旗子都来自回包，不是界面猜的）',
      face.detail['知识库在用'].indexOf('是') === 0 && ['是', '否'].indexOf(face.detail['载荷落盘']) >= 0,
      JSON.stringify({ active: face.detail['知识库在用'], payload: face.detail['载荷落盘'] }));
    check('载荷字段索引那一栏要么点名、要么明说没有（两条出口必居其一，空白在这一族里读不出意思）',
      (face.fieldsNone.length > 0 && face.fieldsRows === 0) || (face.fieldsNone === '' && face.fieldsRows >= 1),
      JSON.stringify({ none: face.fieldsNone, rows: face.fieldsRows }));
    const pageRe = /^\d+ 页 · 扫过 \d+ 行 · (已到末尾|库里还有)$/;
    check('翻页读数那一格是真句形状「N 页 · 扫过 M 行 · 已到末尾/库里还有」',
      pageRe.test(face.page), JSON.stringify(face.page));
    check('游标到底了才 disable「下一页」：禁用态与那句读数互证（第一页的「上一页」必须是灰的）',
      face.prevDisabled === true && face.nextDisabled === /已到末尾$/.test(face.page),
      JSON.stringify({ page: face.page, prevDisabled: face.prevDisabled, nextDisabled: face.nextDisabled }));
    check('每页条数只给 10/20/50 三档、初值 20（后端把 limit 夹在 1..50，给到 100 那一档就是骗人）',
      JSON.stringify(face.sizeOpts) === JSON.stringify(['10', '20', '50']) && face.sizeNow === '20',
      JSON.stringify({ opts: face.sizeOpts, now: face.sizeNow }));
    check('一条都没勾时：全选可点、「删除选中」是灰的、那一格说「没选条目」（不是空白也不是「已选 0 条」）',
      face.allDisabled === false && face.delDisabled === true && face.sel === '没选条目',
      JSON.stringify({ allDisabled: face.allDisabled, delDisabled: face.delDisabled, sel: face.sel }));
    check('复制ID 与看载荷两枚钮的张数＝卡片张数（每条点都能单独复制与展开，不是只给第一条）',
      face.cards >= 1 && face.copyBtns === face.cards && face.payloadBtns === face.cards,
      JSON.stringify({ cards: face.cards, copy: face.copyBtns, payload: face.payloadBtns }));
    // 删的是**真向量**，所以这道闸要站在发请求之前。程序化的 click() 打在 disabled 的钮上根本不出事件
    // （Chromium 对禁用表单元素不派发 click）⇒ 这里数到的请求为 0，证的正是「灰＝真不发」。
    let deleteReqs = [];
    const countDelete = (r) => { if (r.url().indexOf('/api/ai/qdrant/points-delete') >= 0) deleteReqs.push(r.url()); };
    page.on('request', countDelete);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="col-delpts"]');
      if (b) b.click();
    });
    await page.waitForTimeout(200);
    const afterDelClick = await page.evaluate(kbColFaceProbe);
    page.off('request', countDelete);
    check('没勾任何一条就点「删除选中」：一发 /points-delete 都没出去（灰态不是装饰）',
      deleteReqs.length === 0 && afterDelClick.sel === '没选条目',
      'reqs=' + JSON.stringify(deleteReqs) + ' sel=' + JSON.stringify(afterDelClick.sel));
    // 展开载荷 + 勾选那两下都只改这一片 DOM：载荷本来就随这一页一起回来了，再发一次请求就是多余的往返。
    const localReqs = [];
    const countLocal = (r) => { if (r.url().indexOf('/api/ai/qdrant/') >= 0) localReqs.push(r.url()); };
    page.on('request', countLocal);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="col-payload"]');
      if (b) b.click();
    });
    await page.waitForTimeout(200);
    const openedPayload = await page.evaluate(kbColFaceProbe);
    let payloadObj = null;
    let payloadParseErr = '';
    try { payloadObj = JSON.parse(openedPayload.payloadText); } catch (e) { payloadParseErr = String((e && e.message) || e); }
    check('「看载荷」是纯前端开关：展开那一下一个字段的请求都没发（载荷随这一页一起回来了）',
      openedPayload.payloadOpen === 1 && localReqs.length === 0,
      'open=' + openedPayload.payloadOpen + ' reqs=' + JSON.stringify(localReqs));
    check('展开出来的是能 JSON.parse 的整份载荷、带着真字段名（不是截断的正文，也不是 [object Object]）',
      payloadObj !== null && Object.prototype.hasOwnProperty.call(payloadObj, 'source_name'),
      'err=' + payloadParseErr + ' text=' + openedPayload.payloadText.slice(0, 160));
    check('展开后那枚钮面翻成「收起载荷」（开关必须有下文，否则第二次点下去用户不知道自己在干嘛）',
      openedPayload.payloadBtnText === '收起载荷', JSON.stringify(openedPayload.payloadBtnText));
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="col-payload"]');
      if (b) b.click();
    });
    await page.waitForTimeout(120);
    await page.evaluate(() => {
      const c = document.querySelector('.kbup-panel .kbmp-scard-pick');
      if (c) c.click();
    });
    await page.waitForTimeout(150);
    const pickedOne = await page.evaluate(kbColFaceProbe);
    check('勾上第一条：卡片挂上高亮类、「已选 1 条」递到明处、「删除选中」由灰变可点（三处读者同一份状态）',
      pickedOne.pickedCards === 1 && pickedOne.sel === '已选 1 条' && pickedOne.delDisabled === false,
      JSON.stringify({ picked: pickedOne.pickedCards, sel: pickedOne.sel, del: pickedOne.delDisabled }));
    await page.evaluate(() => {
      const c = document.querySelector('.kbup-panel .kbmp-scard-pick');
      if (c) c.click();
    });
    await page.waitForTimeout(120);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="col-all"]');
      if (b) b.click();
    });
    await page.waitForTimeout(250);
    const pickedAll = await page.evaluate(kbColFaceProbe);
    check('「全选本页」勾的是这一整页（已选条数＝卡片数），再点一次整页取消',
      pickedAll.cards >= 1 && pickedAll.allChecked === true
      && pickedAll.sel === '已选 ' + pickedAll.cards + ' 条'
      && pickedAll.pickedCards === pickedAll.cards,
      JSON.stringify({ cards: pickedAll.cards, checked: pickedAll.allChecked, sel: pickedAll.sel, hi: pickedAll.pickedCards }));
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="col-all"]');
      if (b) b.click();
    });
    await page.waitForTimeout(200);
    const backToNone = await page.evaluate(kbColFaceProbe);
    check('取消全选：勾选状态整份丢掉（留着旧 id 会把「已经不在屏幕上的那几条」再删一遍）',
      backToNone.allChecked === false && backToNone.sel === '没选条目' && backToNone.delDisabled === true,
      JSON.stringify({ checked: backToNone.allChecked, sel: backToNone.sel, del: backToNone.delDisabled }));
    page.off('request', countLocal);
    // 换每页条数必须退回第一页重扫：同一枚游标配不同的 limit 指向的是不同的位置，
    // 拿旧游标续新档，用户看到的「第二页」根本不是第二页。
    await page.evaluate(() => {
      const s = document.querySelector('.kbup-panel [data-kbup-csize="size"]');
      if (!s) return;
      s.value = '10';
      s.dispatchEvent(new Event('change', { bubbles: true }));
    });
    const sizeSettled = await softWait(page, () => {
      const n = document.querySelector('.kbup-panel [data-kbup-info="col-note"]');
      return !!n && (n.textContent || '').indexOf('读取中') < 0;
    });
    const size10 = await page.evaluate(kbColFaceProbe);
    check('换档之后：每页条数真的按下去（当前 10）且回到第 1 页重扫（游标栈复位，不是从旧那一页继续）',
      sizeSettled && size10.sizeNow === '10' && /^1 页 · /.test(size10.page),
      'settled=' + sizeSettled + ' ' + JSON.stringify({ now: size10.sizeNow, page: size10.page }));
    // 第二页只在**库里真的还有**时才存在：点数不足 10 的这台机器上，硬造一次「下一页」只会拿到
    // 一句空读数。所以这里按页面自己的读数分支——两个分支都各有牙（一边量真往返，一边量禁用态）。
    const hasMore = size10.nextDisabled === false && /库里还有$/.test(size10.page);
    let cursorTrip = { ok: true, reason: '库里不足一页：这一格判的是「下一页确实灰着」（与上一条同一份读数的另一面）' };
    if (hasMore) {
      await page.evaluate(() => {
        const b = document.querySelector('.kbup-panel [data-kbup="col-next"]');
        if (b) b.click();
      });
      const p2Settled = await softWait(page, () => {
        const n = document.querySelector('.kbup-panel [data-kbup-info="col-page"]');
        return !!n && /^2 页 · /.test((n.textContent || '').trim());
      });
      const p2 = await page.evaluate(kbColFaceProbe);
      const overlap = p2.ids.filter((id) => size10.ids.indexOf(id) >= 0);
      await page.evaluate(() => {
        const b = document.querySelector('.kbup-panel [data-kbup="col-prev"]');
        if (b) b.click();
      });
      const p1Settled = await softWait(page, () => {
        const n = document.querySelector('.kbup-panel [data-kbup-info="col-page"]');
        return !!n && /^1 页 · /.test((n.textContent || '').trim());
      });
      const p1 = await page.evaluate(kbColFaceProbe);
      cursorTrip = {
        ok: p2Settled === true && p1Settled === true
          && overlap.length === 0 && p2.prevDisabled === false && p2.cards >= 1
          && JSON.stringify(p1.ids) === JSON.stringify(size10.ids),
        reason: '下一页后=' + JSON.stringify(p2.page) + ' 两页重复的点=' + JSON.stringify(overlap)
          + ' 第2页的「上一页」灰=' + p2.prevDisabled + ' 第2页卡片=' + p2.cards
          + ' 回到来后=' + JSON.stringify(p1.page)
          + ' 第一页那一批点原样回来了=' + (JSON.stringify(p1.ids) === JSON.stringify(size10.ids))
      };
    }
    check('游标翻页真走得通：下一页拿到第 2 页、与第 1 页不重复、「上一页」不再是灰，点回来第 1 页原样'
      + '（这一页就装完时，这一格判的是「下一页确实灰着」）',
      cursorTrip.ok && (hasMore || size10.nextDisabled === true),
      'hasMore=' + hasMore + ' ' + cursorTrip.reason);
    // 点「← 返回」：换面必须换回去，集合表重新显形。
    const backClicked = await softClick(page, '.kbup-panel [data-kbup="col-back"]');
    const backSeen = await softWait(page, () => {
      const e = document.querySelector('.kbup-panel .kbmp-info');
      return !!e && e.getBoundingClientRect().height > 0;
    });
    const colBack = await page.evaluate(kbColGeoProbe, {
      sels: ['.kbmp-info', '[data-kbup-info="colpanel"]', '.kbmp-qtable'],
      titleSel: '[data-kbup-info="col-title"]',
      noteSel: '[data-kbup-info="col-note"]',
      cardSel: '.kbmp-scard'
    });
    check('点「← 返回」回库信息格：集合表重新显形、样例面板整块收起',
      backClicked === true && backSeen
      && colBack.geo['.kbmp-info'].h > 0 && colBack.geo['.kbmp-qtable'].h > 0
      && colBack.geo['[data-kbup-info="colpanel"]'].h === 0,
      'clicked=' + backClicked + ' waitSeen=' + backSeen + ' ' + JSON.stringify(colBack.geo));
    // ── 2b5. 库信息格这一屏的写侧三件套（2026-10-12 用户按同一张红框改的形状）：四枚统计卡片、
    // 只读连通性探测、新建 / 清空 / 删除集合。
    // **这一段会真的动那台 Qdrant**，所以只用一枚一次性集合名（SCRATCH），建完当场删掉；
    // 本套件那个在用集合一个字都不碰——它是后面 down 段真检索要用的语料，清空它等于拆自己的靶子。
    const SCRATCH = 'mowen_kb_e2e_scratch';
    const tilesSettled = await softWait(page, () => {
      const e = document.querySelector('.kbup-panel [data-kbup-info="tile-cols"]');
      return !!e && /^\d+$/.test((e.textContent || '').trim());
    });
    const info0 = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    const activeRow = info0.rows.filter((r) => r.name.indexOf('知识库在用') >= 0)[0] || null;
    check('四枚统计卡片都在，且「集合数 / 向量点总数」就是集合表那一张的逐行汇总（同一份读数两个出口不许各算各的）',
      tilesSettled && info0.tileCount === 4 && info0.tileSvc === '运行中'
      && info0.tileCols === String(info0.rows.length)
      && info0.tilePoints === String(info0.tableSum),
      JSON.stringify({ tiles: info0.tileCount, svc: info0.tileSvc, cols: info0.tileCols,
        rows: info0.rows.length, points: info0.tilePoints, sum: info0.tableSum }));
    check('「知识库在用」那一格点名的是配置里那一个集合（后端按 ai.kb.collection 标好的 active 旗，界面只照抄）',
      info0.tileActive.indexOf(COLLECTION) >= 0, JSON.stringify(info0.tileActive));
    check('集合表是五列形状（集合/状态/维度/点数/操作），每一行都挂着「清空」',
      info0.headCols === 5 && info0.rows.length >= 1 && info0.rows.every((r) => r.hasClear === true),
      JSON.stringify({ head: info0.headCols, rows: info0.rows.map((r) => ({ n: r.name, c: r.hasClear })) }));
    check('在用的那一个不给「删除」入口（后端 DeleteCollection 也闸着，前端少给一次点下去一脸 400）',
      activeRow !== null && activeRow.hasDel === false && activeRow.hasClear === true
      && info0.rows.filter((r) => r.hasDel === true).every((r) => r.delCol !== COLLECTION),
      JSON.stringify(activeRow));
    // 只读探测：它一个字都不写，也不改配置。这一格最容易被读成「填地址的地方」，
    // 因为它的上面一行就是地址——所以那句「不会写进任何配置」必须真出现在回执里。
    const probeReqs = [];
    const countProbe = (r) => { if (r.url().indexOf('/api/ai/qdrant/') >= 0) probeReqs.push(r.method() + ' ' + r.url()); };
    page.on('request', countProbe);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-probe"]');
      if (b) b.click();
    });
    const probeSeen = await softWait(page, () => {
      const e = document.querySelector('.kbup-panel [data-kbup-info="probe-note"]');
      return !!e && (e.textContent || '').length > 0 && (e.textContent || '').indexOf('测试中') < 0;
    });
    const infoProbe = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    page.off('request', countProbe);
    check('「测试连接」拿到的是连通回执，且那句「不会写进任何配置」说在明处（地址这一格唯一的可写出处是节点配置）',
      probeSeen && infoProbe.serverNow.indexOf('http') === 0
      && infoProbe.probeNote.indexOf('连通') === 0
      && infoProbe.probeNote.indexOf('只读探测，不会写进任何配置') >= 0,
      'probeSeen=' + probeSeen + ' server=' + JSON.stringify(infoProbe.serverNow) + ' note=' + JSON.stringify(infoProbe.probeNote));
    check('探测这一趟只发了 probe 一条出口（一次「测一下」不许顺手 stop/start/写配置）',
      probeReqs.length === 1 && /POST .*\/api\/ai\/qdrant\/probe$/.test(probeReqs[0]),
      JSON.stringify(probeReqs));
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-newcol"]');
      if (b) b.click();
    });
    await page.waitForTimeout(250);
    const formOpen = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    check('「新建集合」展开的是两格输入 + 一句写死的度量（Cosine 与知识库打分口径同源，这里不给选）',
      formOpen.newcol.present && formOpen.newcol.hidden === false
      && formOpen.fixText.indexOf('Cosine') >= 0 && formOpen.fixHasControl === false,
      JSON.stringify({ newcol: formOpen.newcol, fix: formOpen.fixText, ctl: formOpen.fixHasControl }));
    const fillNew = async (name, dim) => {
      await page.evaluate((v) => {
        const n = document.querySelector('.kbup-panel [data-kbup-newcol="name"]');
        const d = document.querySelector('.kbup-panel [data-kbup-newcol="dim"]');
        if (n) n.value = v.name;
        if (d) d.value = String(v.dim);
      }, { name: name, dim: dim });
    };
    await fillNew('bad name!', 768);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-create"]');
      if (b) b.click();
    });
    const rejectedSeen = await softWait(page, () => {
      const e = document.querySelector('.kbup-panel [data-kbup-info="create-note"]');
      return !!e && (e.textContent || '').length > 0;
    });
    const infoBad = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    check('非法集合名被闸住：回执有原话、表里没有它、集合数一格没涨（名字会拼进 REST 路径，闸在核心层）',
      rejectedSeen && infoBad.createNote.length > 0
      && !infoBad.rows.some((r) => r.name.indexOf('bad name') >= 0)
      && infoBad.tileCols === info0.tileCols,
      JSON.stringify({ note: infoBad.createNote, cols: infoBad.tileCols, was: info0.tileCols }));
    await fillNew(SCRATCH, 768);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-create"]');
      if (b) b.click();
    });
    const createdSeen = await softWait(page, () => {
      const wrap = document.querySelector('.kbup-panel [data-kbup-info="cols"]');
      return !!wrap && Array.prototype.some.call(wrap.querySelectorAll('tbody tr'),
        (tr) => ((tr.cells[0] || {}).textContent || '').indexOf('mowen_kb_e2e_scratch') >= 0);
    });
    const infoNew = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    const scratchRow = infoNew.rows.filter((r) => r.name.indexOf(SCRATCH) >= 0)[0] || null;
    check('建得出集合：表里真多出那一行（768 维、没挂「知识库在用」旗、带删除入口），表单自己收起',
      createdSeen && scratchRow !== null && (scratchRow.cells[2] || '') === '768'
      && scratchRow.name.indexOf('知识库在用') < 0 && scratchRow.hasDel === true
      && infoNew.newcol.hidden === true,
      JSON.stringify({ row: scratchRow, form: infoNew.newcol, note: infoNew.createNote }));
    check('新建之后统计卡片那两格跟着动（集合数 +1，用的还是同一份 /status 回包，不是界面自己加的）',
      infoNew.tileCols === String(Number(info0.tileCols) + 1),
      JSON.stringify({ before: info0.tileCols, after: infoNew.tileCols }));
    // 清空那一道双闸：界面先比一次（当场说人话，省一发往返拿 400），handler 再比一次（真闸）。
    await page.evaluate((nm) => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-clear"][data-kbup-col="' + nm + '"]');
      if (b) b.click();
    }, SCRATCH);
    await page.waitForTimeout(250);
    const clearOpen = await page.evaluate(kbInfoFaceProbe, SCRATCH);
    check('点「清空」开的是逐字输入那一格，提示句里点名要清的集合',
      clearOpen.clearBox.present && clearOpen.clearBox.hidden === false
      && clearOpen.clearTip.indexOf(SCRATCH) >= 0 && clearOpen.clearTip.indexOf('逐字') >= 0,
      JSON.stringify({ box: clearOpen.clearBox, tip: clearOpen.clearTip.slice(0, 120) }));
    let clearReqs = [];
    const countClear = (r) => { if (r.url().indexOf('/api/ai/qdrant/collection-clear') >= 0) clearReqs.push(r.url()); };
    page.on('request', countClear);
    await page.evaluate(() => {
      const e = document.querySelector('.kbup-panel [data-kbup-clear="name"]');
      if (e) e.value = 'wrong-name';
    });
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-clear-yes"]');
      if (b) b.click();
    });
    await page.waitForTimeout(250);
    const clearWrong = await page.evaluate(kbInfoFaceProbe, SCRATCH);
    check('名字打错时这一发根本不发出去（界面那道闸先拦住），回执说的是「不一致」',
      clearReqs.length === 0 && clearWrong.clearNote.indexOf('不一致') >= 0,
      'reqs=' + JSON.stringify(clearReqs) + ' note=' + JSON.stringify(clearWrong.clearNote));
    await page.evaluate((nm) => {
      const e = document.querySelector('.kbup-panel [data-kbup-clear="name"]');
      if (e) e.value = nm;
    }, SCRATCH);
    await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-clear-yes"]');
      if (b) b.click();
    });
    const clearDone = await softWait(page, () => {
      const e = document.querySelector('.kbup-panel [data-kbup-info="clear"]');
      return !!e && e.hidden === true;
    });
    page.off('request', countClear);
    const infoAfterClear = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    const scratchAfterClear = infoAfterClear.rows.filter((r) => r.name.indexOf(SCRATCH) >= 0)[0] || null;
    check('名字打对才发得出：清完之后集合本身留着（按原维度重建、点数归 0），确认格自己收起',
      clearReqs.length === 1 && clearDone && scratchAfterClear !== null
      && (scratchAfterClear.cells[3] || '') === '0',
      'reqs=' + JSON.stringify(clearReqs) + ' closed=' + clearDone + ' row=' + JSON.stringify(scratchAfterClear));
    const accepted = [];
    const acceptKbDialog = async (dialog) => { accepted.push(dialog.message()); await dialog.accept(); };
    page.on('dialog', acceptKbDialog);
    await page.evaluate((nm) => {
      const b = document.querySelector('.kbup-panel [data-kbup="qd-delcol"][data-kbup-col="' + nm + '"]');
      if (b) b.click();
    }, SCRATCH);
    const deletedSeen = await softWait(page, () => {
      const wrap = document.querySelector('.kbup-panel [data-kbup-info="cols"]');
      return !!wrap && !Array.prototype.some.call(wrap.querySelectorAll('tbody tr'),
        (tr) => ((tr.cells[0] || {}).textContent || '').indexOf('mowen_kb_e2e_scratch') >= 0);
    });
    page.off('dialog', acceptKbDialog);
    const infoFinal = await page.evaluate(kbInfoFaceProbe, COLLECTION);
    check('删掉的是刚建的那一个（confirm 原文递到钮上、表里那行没了、集合数回到起点的数）——本套件的语料一字未动',
      deletedSeen && accepted.length === 1 && accepted[0].indexOf(SCRATCH) >= 0
      && !infoFinal.rows.some((r) => r.name.indexOf(SCRATCH) >= 0)
      && infoFinal.tileCols === info0.tileCols
      && infoFinal.rowsHaveColl === true,
      'accepted=' + JSON.stringify(accepted) + ' cols=' + infoFinal.tileCols
      + ' 起点=' + info0.tileCols + ' rows=' + JSON.stringify(infoFinal.rows.map((r) => r.name)));
    // 这次全黑最狠的一档：面板 DOM 是复用的，hidden 与 qcol 都不复位的话，切走 Tab 再切回来
    // 库信息格仍是黑的（用户当时只能刷新页面）。所以这里再点开一次，然后**带着它**切走再切回。
    await page.evaluate((sel) => {
      const el = document.querySelector('.kbup-panel ' + sel);
      if (el) el.click();
    }, QCOL);
    await softWait(page, () => {
      const p = document.querySelector('.kbup-panel [data-kbup-info="colpanel"]');
      return !!p && p.getBoundingClientRect().height > 0;
    });
    await softClick(page, '.kbup-panel [data-kbup-tab="docs"]');
    await softClick(page, '.kbup-panel [data-kbup-tab="info"]');
    const svcSeen = await softWait(page, () => {
      const e = document.querySelector('.kbup-panel [data-kbup-info="svc"]');
      return e && (e.textContent || '').indexOf('运行中') >= 0;
    });
    const colAfterTab = await page.evaluate(kbColGeoProbe, {
      sels: ['.kbmp-info', '[data-kbup-info="colpanel"]', '.kbmp-qtable', '[data-kbup-info="svc"]'],
      titleSel: '[data-kbup-info="col-title"]',
      noteSel: '[data-kbup-info="col-note"]',
      cardSel: '.kbmp-scard'
    });
    check('样例面板开着时切走再切回：库信息格恢复显形（hidden 不许留在复用的 DOM 上），状态行重新读出',
      svcSeen
      && colAfterTab.geo['.kbmp-info'].h > 0 && colAfterTab.geo['.kbmp-qtable'].h > 0
      && colAfterTab.geo['[data-kbup-info="colpanel"]'].h === 0
      && colAfterTab.geo['[data-kbup-info="svc"]'].h > 0,
      'svcSeen=' + svcSeen + ' ' + JSON.stringify(colAfterTab.geo));
    // 切回默认文档块格，不干扰后续段落
    await page.click('.kbup-panel [data-kbup-tab="docs"]');
    await page.waitForSelector('.kbup-panel [data-kbup-pane="docs"].active', { timeout: 5000 });
    const seed = await page.evaluate(() => {
      const el = (n) => document.querySelector('.kbup-panel [data-kbup="' + n + '"]');
      const val = (n) => { const e = el(n); return e ? e.value : null; };
      const at = (n, a) => { const e = el(n); return e ? e.getAttribute(a) : null; };
      const txt = (n) => { const e = el(n); return e ? (e.textContent || '') : ''; };
      return {
        path: val('path'), name: val('name'), url: val('url'),
        pathPh: at('path', 'placeholder'), urlPh: at('url', 'placeholder'),
        accept: at('files', 'accept'), multiple: el('files') ? el('files').multiple : false,
        pathHint: txt('path-hint'), fileHint: txt('file-hint')
      };
    });
    const seedPath = String(seed.path || '').replace(/[\\/]+/g, '/');
    check('「数据目录」初值取的是这颗节点的 kbRootPath（不是台账那条、也不是缺省工作目录）',
      seedPath === norm(UI_CORPUS) && seedPath !== norm(pol.defaultSourcePath),
      seedPath + ' vs 节点 ' + cfgNow.kbRootPath + ' vs 缺省 ' + pol.defaultSourcePath);
    check('「库名」初值取的是这颗节点的 kbName', String(seed.name) === String(cfgNow.kbName),
      seed.name + ' vs ' + cfgNow.kbName);
    check('「向量库地址」初值为空，且 placeholder 说清留空是谁（第七格在面板上的那一句读数）',
      String(seed.url) === '' && /留空/.test(String(seed.urlPh)), String(seed.url) + ' / ' + seed.urlPh);
    check('「数据目录」placeholder 明说留空＝这个员工的工作目录',
      /留空/.test(String(seed.pathPh)) && String(seed.pathPh).indexOf('工作目录') >= 0, String(seed.pathPh));
    check('路径提示行写着留空时灌进哪一个目录，且与回包 defaultSourcePath 同值（两行都得取自服务）',
      seed.pathHint.indexOf(String(pol.defaultSourcePath)) >= 0, seed.pathHint);
    check('文件提示行照抄回包口径（exts、单篇上限、落点子目录三样都在）',
      seed.fileHint.indexOf('.md') >= 0 && /MB/.test(seed.fileHint) &&
      seed.fileHint.indexOf(String(pol.subDir)) >= 0, seed.fileHint);
    check('accept 属性就是回包那份 exts（抄成字面清单时，改了配置界面还按旧清单拦人）',
      String(seed.accept) === (pol.exts || []).join(','),
      seed.accept + ' vs ' + (pol.exts || []).join(','));
    check('文件框允许多选（整批退回那条判据挂在一次选多枚上）',
      seed.multiple === true, String(seed.multiple));

    // ── 3. 在面板里选两枚 → 点「上传并入库」→ 回执、台账、盘上三处一起对得上
    // 面板默认已落「文档块」格（上面的 defTab），上传这一段显式点过去——靠默认 Tab 兜着，
    // 哪天默认再改一次这段就会像今天一样在暗格里点按钮。
    await page.click('.kbup-panel [data-kbup-tab="upload"]');
    await page.waitForSelector('.kbup-panel [data-kbup-pane="upload"].active', { timeout: 5000 });

    // ── 2b. dropzone（2026-10-11 n8n 深色款）：原生 file input 隐了，明面上这枚虚线框得
    // 真的会说话——虚线观感、两行文案、点它弹出文件选择框、选完回显选了什么。
    // dropzone 的显隐判据挂 .active，藏在 display:none 格里量高度全拿 0（与三格 padding
    // 那条同坑）：必须先切到 upload 格显形再量，别在暗格里点按钮。
    const dz = await page.evaluate(() => {
      const z = document.querySelector('.kbup-panel [data-kbup="dropzone"]');
      if (!z) return { ok: false };
      const cs = window.getComputedStyle(z);
      const r = z.getBoundingClientRect();
      const box = document.querySelector('.kbup-panel [data-kbup="files"]');
      return {
        ok: true,
        title: z.querySelector('.kbup-dz-title') ? z.querySelector('.kbup-dz-title').textContent : '',
        sub: z.querySelector('.kbup-dz-sub') ? z.querySelector('.kbup-dz-sub').textContent : '',
        dashed: cs.borderTopStyle === 'dashed' && cs.borderTopWidth !== '0px',
        h: Math.round(r.height),
        inputHidden: !box || window.getComputedStyle(box).display === 'none'
      };
    });
    check('「选择文档」是 n8n 款 dropzone：虚线框 + 「把文件拖到这里/或点击选择，可多选」两行，原生 input 已隐',
      dz.ok && dz.title === '把文件拖到这里' && dz.sub.indexOf('或点击选择，可多选') >= 0 &&
      dz.dashed && dz.h >= 64 && dz.inputHidden, JSON.stringify(dz));
    // click 与 waitForEvent 互相等：click 挂短超时且必须被 await 完（留一个还在跑的 click，
    // 等下格显形它会补一枪、在没人听的时候弹 chooser，后面全乱）；两头都落地再下结论。
    const dzClick = page.click('.kbup-panel [data-kbup="dropzone"]', { timeout: 3000 }).catch(() => 'click-failed');
    const chooser = await page.waitForEvent('filechooser', { timeout: 3000 }).catch(() => null);
    const clickOutcome = await dzClick;
    const chooserShown = !!chooser && chooser.isMultiple() && clickOutcome !== 'click-failed';
    check('点 dropzone 真的弹出文件选择框且允许多选（不是只画了个框）', chooserShown,
      'chooser=' + !!chooser + ' multi=' + (chooser ? chooser.isMultiple() : '-') + ' click=' + clickOutcome);

    // ── 2b-2. 来源二选一（2026-10-11）：两档互斥，选中哪档只显示哪档的字段，主按钮面文案跟着变。
    // 这一组钉的是**消掉四处错位**那件事本身：文档标题与预览只在「粘贴正文」档出现（原来它们
    // 摊平在一排字段里，标题在选文件时被静默丢弃、预览只吃正文却与上传钮并肩）。
    const readSrc = () => page.evaluate(() => {
      const vis = (sel) => {
        const el = document.querySelector('.kbup-panel ' + sel);
        return !!el && el.getBoundingClientRect().height > 0;
      };
      const act = document.querySelector('.kbup-panel [data-kbup-src].active');
      const sub = document.querySelector('.kbup-panel [data-kbup="submit"]');
      const pv = document.querySelector('.kbup-panel [data-kbup="preview"]');
      const pg = document.querySelector('.kbup-panel [data-kbup-grp="paste"]');
      return {
        activeSrc: act ? act.getAttribute('data-kbup-src') : '',
        fileGrp: vis('[data-kbup-grp="file"]'),
        pasteGrp: vis('[data-kbup-grp="paste"]'),
        previewInPaste: !!(pv && pg && pg.contains(pv)),
        submitText: sub ? (sub.textContent || '') : ''
      };
    });
    const segA = await readSrc();
    check('默认落在「上传文件」档：只有选择文档那一组在场，标题/正文那一组收着',
      segA.activeSrc === 'file' && segA.fileGrp === true && segA.pasteGrp === false, JSON.stringify(segA));
    check('默认档主按钮写「上传并入库」', segA.submitText === '上传并入库', segA.submitText);
    await page.click('.kbup-panel [data-kbup-src="paste"]');
    await page.waitForSelector('.kbup-panel [data-kbup="text"]', { state: 'visible', timeout: 5000 });
    const segB = await readSrc();
    check('切到「粘贴正文」档：换成标题+正文那一组，选择文档那一组收起',
      segB.activeSrc === 'paste' && segB.pasteGrp === true && segB.fileGrp === false, JSON.stringify(segB));
    check('「预览切块」住在「粘贴正文」那一组里（它只切正文这件事由位置说出去了）',
      segB.previewInPaste === true, JSON.stringify(segB));
    check('切档后主按钮面文案跟着变「粘贴并入库」', segB.submitText === '粘贴并入库', segB.submitText);
    await page.click('.kbup-panel [data-kbup-src="file"]');
    await page.waitForSelector('.kbup-panel [data-kbup="dropzone"]', { state: 'visible', timeout: 5000 });

    await page.setInputFiles('.kbup-panel [data-kbup="files"]', [uiPaths.eta, uiPaths.theta]);
    const pickedTxt = await page.evaluate(() => {
      const n = document.querySelector('.kbup-panel [data-kbup="file-picked"]');
      const dz = document.querySelector('.kbup-panel [data-kbup="dropzone"]');
      return {
        txt: n ? (n.textContent || '') : '',
        inDz: !!(dz && n && dz.contains(n)),
        hasFiles: !!(dz && dz.classList.contains('has-files'))
      };
    });
    check('选完文件 dropzone 里面回显「已选 2 个」并逐枚点名（原生 input 隐了，选了什么必须有人说）',
      pickedTxt.txt.indexOf('已选 2 个') >= 0 && pickedTxt.txt.indexOf(UI.eta.file) >= 0
        && pickedTxt.inDz && pickedTxt.hasFiles, JSON.stringify(pickedTxt));

    // ── 2b-2b. 已选文档列表（2026-10-11 用户裁定：列表住进 dropzone 里面，「已选 N 个：逐枚
    // 点名」那行摘要删掉）：选完即逐枚列出，可移除/清空，再选可累加。
    // 这一组钉的是「显示在上文档里面且能删掉、清空、增加其它文档」那一句话本身——列表/移除钮/清空钮
    // 与「再选会累加而不是替换」都是用户明确要的，界面不说出来用户就不知道能这么干。
    const listA = await page.evaluate(() => {
      const items = document.querySelectorAll('.kbup-panel .kbup-fileitem');
      const rms = document.querySelectorAll('.kbup-panel [data-kbup-file-rm]');
      const clr = document.querySelector('.kbup-panel [data-kbup="files-clear"]');
      const hint = document.querySelector('.kbup-panel .kbup-picked-hint');
      const names = document.querySelector('.kbup-panel .kbup-picked-head');
      return { n: items.length, rms: rms.length, hasClear: !!clr, hint: hint ? hint.textContent : '', headNames: names ? names.textContent.indexOf('：') >= 0 : false };
    });
    check('选完文件后列出「已选文档」列表：2 枚条目 + 各带一枚「移除」+ 顶部一枚「清空」，且不再逐枚点名文件名',
      listA.n === 2 && listA.rms === 2 && listA.hasClear && !listA.headNames, JSON.stringify(listA));
    // 移除一枚：列表剩 1 枚、计数改为「已选 1 个」
    await page.click('.kbup-panel [data-kbup-file-rm="0"]');
    const listB = await page.evaluate(() => {
      const items = document.querySelectorAll('.kbup-panel .kbup-fileitem');
      const hint = document.querySelector('.kbup-panel .kbup-picked-hint');
      return { n: items.length, hint: hint ? hint.textContent : '' };
    });
    check('点「移除」后列表减到 1 枚、计数改为「已选 1 个」（逐枚删掉）',
      listB.n === 1 && listB.hint.indexOf('已选 1 个') >= 0, JSON.stringify(listB));
    // 清空：列表空、提示行消失、dropzone 回到大图标态
    await page.click('.kbup-panel [data-kbup="files-clear"]');
    const listC = await page.evaluate(() => {
      const items = document.querySelectorAll('.kbup-panel .kbup-fileitem');
      const hint = document.querySelector('.kbup-panel .kbup-picked-hint');
      const dz = document.querySelector('.kbup-panel [data-kbup="dropzone"]');
      return { n: items.length, hint: !!hint, hasFiles: !!(dz && dz.classList.contains('has-files')) };
    });
    check('点「清空」后列表空掉、dropzone 回到大图标态（删掉全部已选）',
      listC.n === 0 && !listC.hint && !listC.hasFiles, JSON.stringify(listC));
    // 再选可累加（增加其它文档）：重新选回两枚，列表回到 2 枚——恢复后续断言所需的「2 枚已选」状态
    await page.setInputFiles('.kbup-panel [data-kbup="files"]', [uiPaths.eta, uiPaths.theta]);
    const listD = await page.evaluate(() => document.querySelectorAll('.kbup-panel .kbup-fileitem').length);
    check('重新选回两枚后列表回到 2 枚（增加其它文档 = 累加而非替换）', listD === 2, 'n=' + listD);

    // ── 2b-3. 另一档有内容没提交时，圆点要点在**那一枚**分段钮上。
    // 「填了却没生效」与「压根没填」在界面上完全同形，而前者是静默丢数据——必须有东西说出来。
    await page.click('.kbup-panel [data-kbup-src="paste"]');
    await page.waitForSelector('.kbup-panel [data-kbup="text"]', { state: 'visible', timeout: 5000 });
    const dotState = await page.evaluate(() => {
      const f = document.querySelector('.kbup-panel [data-kbup-srcdot="file"]');
      const p = document.querySelector('.kbup-panel [data-kbup-srcdot="paste"]');
      return { file: !!(f && !f.hidden), paste: !!(p && !p.hidden) };
    });
    check('切到「粘贴正文」后，「上传文件」钮上点出圆点（那边还有 2 枚已选文件，这次不带它）',
      dotState.file === true && dotState.paste === false, JSON.stringify(dotState));
    await page.click('.kbup-panel [data-kbup-src="file"]');
    await page.waitForSelector('.kbup-panel [data-kbup="dropzone"]', { state: 'visible', timeout: 5000 });

    const L0 = await ledgerUI();
    await page.setInputFiles('.kbup-panel [data-kbup="files"]', [uiPaths.eta, uiPaths.theta]);
    const written = page.waitForResponse((r) => /\/knowledge\/uploads/.test(r.url()) &&
      r.request().method() === 'POST');
    await page.click('.kbup-panel [data-kbup="submit"]');
    const resp = await written;
    const body = await resp.json().catch(() => ({}));
    check('浏览器发出的那一次 POST 回 200', resp.status() === 200,
      resp.status() + ' :: ' + JSON.stringify(body).slice(0, 300));
    const wr = (body && body.data && body.data.written) || [];
    check('回包逐枚点名两枚（面板那行「这次写下 2 份」的字数就来自它）',
      wr.length === 2, JSON.stringify(wr));
    try {
      await page.waitForFunction(() => {
        const o = document.querySelector('.kbup-panel [data-kbup="out"]');
        return !!o && (o.innerText || '').indexOf('这次写下 2 份') >= 0;
      }, { timeout: 15000 });
    } catch (e) { /* 超时不抛：让紧随的断言报真实文本 */ }
    const out1 = await page.evaluate(() => {
      const o = document.querySelector('.kbup-panel [data-kbup="out"]');
      return o ? (o.innerText || '') : '';
    });
    check('面板念出「这次写下 2 份」并逐枚点名两枚文件（只报个数的话，用户不知道落成了哪两份）',
      out1.indexOf('这次写下 2 份') >= 0 && out1.indexOf(UI.eta.file) >= 0 &&
      out1.indexOf(UI.theta.file) >= 0, out1.slice(0, 400));
    check('面板同时念出向量写到了哪台（与回包 base.serverUrl 同值——换机之后这是唯一对得上的地方）',
      out1.indexOf('向量写到了') >= 0 &&
      out1.indexOf(String(((body.data || {}).base || {}).serverUrl)) >= 0, out1.slice(0, 400));
    check('盘上两枚真落在上传子目录里（浏览器这条路走的是同一个核心层，不是第二个账本）',
      isFile(path.join(upDir, UI.eta.file)) && isFile(path.join(upDir, UI.theta.file)), lsNames(upDir));
    const L1 = await ledgerUI();
    check('台账 +2 篇、Qdrant 点数 +2（面板灌进去的量与节点检索到的量对得上）',
      L1.docs === L0.docs + 2 && L1.points === L0.points + 2,
      'docs ' + L0.docs + '→' + L1.docs + ' / points ' + L0.points + '→' + L1.points);
    // 台账明细表（库名/目录/文档/块数/向量库地址）与顶部「灌进这颗节点绑定的库」摘要行自 2026-10-10
    // 末轮起按用户红框要求不再显示；同一轮里连它们那两枚占位 DOM 也一并摘掉（藏起来的话
    // textContent 还能读到，测试面就分不清「写了承诺」与「承诺成立」）。这里钉的是「DOM 里真没有」。
    const gone = await page.evaluate(() => ({
      list: !!document.querySelector('.kbup-panel [data-kbup="list"]'),
      targetLine: !!document.querySelector('.kbup-panel [data-kbup="target-line"]'),
      foot: !!document.querySelector('.kbup-panel .qp-foot'),
      // 三格本身仍在（值被提交/检索 override/块级写侧照读），只是整包不露脸。
      targetBox: !!document.querySelector('.kbup-panel [data-kbup="kb-target"]'),
      targetShown: (() => {
        const t = document.querySelector('.kbup-panel [data-kbup="kb-target"]');
        if (!t) return null;
        return getComputedStyle(t).display !== 'none' && t.getBoundingClientRect().height > 0;
      })()
    }));
    check('台账明细表那枚占位格已从面板 DOM 摘掉（不再渲染库名/目录/文档/块数/向量库地址那张表）',
      gone.list === false && gone.foot === false, JSON.stringify(gone));
    check('顶部「灌进这颗节点绑定的库」摘要行已从面板 DOM 摘掉',
      gone.targetLine === false, JSON.stringify(gone));
    check('目标三格仍在 DOM（提交链路照旧读它们）但整包不显示（面板没有第二个「灌进哪儿」的出处）',
      gone.targetBox === true && gone.targetShown === false, JSON.stringify(gone));

    // ── 4. Esc 只收这张面板，画布弹窗不许跟着一起关
    await page.keyboard.press('Escape');
    await page.waitForTimeout(500);
    const afterEsc = await page.evaluate(() => ({
      panelActive: !!document.querySelector('.kbup-panel.active'),
      panelInDoc: !!document.querySelector('.kbup-panel'),
      canvasOpen: !!document.querySelector('.rf-canvas-modal')
    }));
    check('按下 Esc 收掉的是这张面板（active 撤了、DOM 留着复用）',
      afterEsc.panelActive === false && afterEsc.panelInDoc === true, JSON.stringify(afterEsc));
    check('Esc 没有把底下的画布弹窗一起关掉（不截断冒泡就是一次按下关两层）',
      afterEsc.canvasOpen === true, JSON.stringify(afterEsc));

    // ── 5. 面板不回写节点：这一趟灌完，节点上那三格一字未动
    const cfgAfter = ((await knowledgeNode()).kn || {}).workConfig || {};
    check('上传之后节点的 workConfig 一字未动（面板只管这一次灌进哪儿，改那颗节点要另点「编辑」）',
      String(cfgAfter.kbName) === String(cfgNow.kbName) &&
      norm(cfgAfter.kbRootPath) === norm(cfgNow.kbRootPath) &&
      Number(cfgAfter.topK) === Number(cfgNow.topK),
      JSON.stringify(cfgAfter) + ' vs ' + JSON.stringify(cfgNow));

    // ── 6. 批里混一枚不收的格式：界面上必须看得见「整批退回」，且合法那枚不落盘
    await page.click('.rf-canvas-modal [data-cv="kb-upload"]');
    await page.waitForSelector('.kbup-panel.active', { timeout: 10000 });
    await page.waitForTimeout(800);
    await page.click('.kbup-panel [data-kbup-tab="upload"]');   // 默认落「文档块」，上传先点过去
    await page.waitForSelector('.kbup-panel [data-kbup-pane="upload"].active', { timeout: 5000 });
    await page.setInputFiles('.kbup-panel [data-kbup="files"]', [uiPaths.iota, docPath]);
    const badResp = page.waitForResponse((r) => /\/knowledge\/uploads/.test(r.url()) &&
      r.request().method() === 'POST');
    await page.click('.kbup-panel [data-kbup="submit"]');
    const bad = await badResp;
    try {
      await page.waitForFunction(() => {
        const n = document.querySelector('.kbup-panel [data-kbup="notice"]');
        return !!n && (n.textContent || '').indexOf('整批退回') >= 0;
      }, { timeout: 8000 });
    } catch (e) { /* 同上：让断言报真实文本 */ }
    const notice = await page.evaluate(() => {
      const n = document.querySelector('.kbup-panel [data-kbup="notice"]');
      return n ? (n.textContent || '') : '';
    });
    check('混批被拒回 400（不是 500：那是用户自己改得好的那一档）', bad.status() === 400,
      String(bad.status()));
    check('面板把「整批退回（一份都没有写盘）」原话递到用户眼前，还点名另存为 .docx',
      notice.indexOf('整批退回（一份都没有写盘）') >= 0 && notice.indexOf('.docx') >= 0, notice);
    check('同批那枚合法的 .md：界面上报退回、盘上也确实没有（两处各说一套就是第二个账本）',
      !isFile(path.join(upDir, UI.iota.file)), lsNames(upDir));
    check('退回后面板还开着、选择框没被当成成功（改完文件名还能点第二下）',
      (await page.evaluate(() => !!document.querySelector('.kbup-panel.active'))) === true, '—');
    const L2 = await ledgerUI();
    check('退回那一趟台账与点数一字未动', L2.docs === L1.docs && L2.points === L1.points,
      'docs ' + L1.docs + '→' + L2.docs + ' / points ' + L1.points + '→' + L2.points);
    await page.keyboard.press('Escape');
    await page.waitForTimeout(400);

    // 滑块只能用真事件铺：写 el.value 不触发 input ⇒ data-touched 上不了旗，随后的 paint 会把它抄回
    // 配置现值，「拉了滑块而请求里仍是旧尺子」正是那种界面看着动了、请求没动的坑。抽一枚公共函数，
    // 三格共用同一条「设值 + 派发 input」，别在各段各写一遍（写了就会有一段漏掉 dispatch）。
    await page.evaluate(() => {
      window.__setRange = function (sel, val) {
        const el = document.querySelector('.kbup-panel ' + sel);
        if (!el) return false;
        el.value = String(val);
        el.dispatchEvent(new Event('input', { bubbles: true }));
        return true;
      };
      return true;
    });

    // 面板挑库的两格（文档块 / 检索测试）认的是下拉的 value＝台账 id，不是库名。id 从这里一次取准，
    // 递进浏览器——两处各推各的（一处按名字、一处按 id）就会出现「面板能选、脚本选不中」。
    const uiBaseForPanel = baseNamed(((await api('GET', '/knowledge/bases')) || {}).bases || [], UI_NAME);
    const uiKbId = uiBaseForPanel ? uiBaseForPanel.id : '';

    // ── 7. 「预览切块」随「每块最大字数」变块数，且一个字都不写（纯 CPU 那一档）
    //
    // 为什么上真机：静态围栏只钉 handler 把 maxChars 往下递（H14），递的值对不对、预览块数随没随滑块
    // 变、预览顺手写盘没有——这三样都活在「点一下看屏幕」这一层。「预览不落盘」是面板对用户的承诺，
    // 替身测试里没有任何一双眼盯着它。
    await page.click('.rf-canvas-modal [data-cv="kb-upload"]');
    await page.waitForSelector('.kbup-panel.active', { timeout: 10000 });
    await page.waitForTimeout(900);
    await page.click('.kbup-panel [data-kbup-tab="upload"]');   // 默认落「文档块」，预览在导入文档格
    await page.waitForSelector('.kbup-panel [data-kbup-pane="upload"].active', { timeout: 5000 });
    // 来源二选一（2026-10-11）：正文那一格住在「粘贴正文」档里，默认档是「上传文件」——
    // 不切过去就在暗格里 fill，Playwright 会一直等它可编辑到超时，报的错还看不出是没切档。
    await page.click('.kbup-panel [data-kbup-src="paste"]');
    await page.waitForSelector('.kbup-panel [data-kbup="text"]', { state: 'visible', timeout: 5000 });
    // 一段足够长的正文：maxChars=2000 一块装得下（1 块），=100 就切成十几块，两档之差一眼看得出。
    const longBody = '知识库面板预览段的取证正文，逐块切来量滑块。'.repeat(45);
    await page.fill('.kbup-panel [data-kbup="text"]', longBody);
    const readPreviewTotal = () => page.evaluate(() => {
      const n = document.querySelector('.kbup-panel [data-kbup="preview-out"] b');
      return n ? Number((n.textContent || '').trim()) : -1;
    });
    await page.evaluate(() => window.__setRange('[data-kbup="max"]', 2000));
    await page.click('.kbup-panel [data-kbup="preview"]');
    await page.waitForFunction(() => {
      const n = document.querySelector('.kbup-panel [data-kbup="preview-out"] b');
      return !!n && (n.textContent || '').trim() !== '';
    }, { timeout: 8000 });
    const pvBig = await readPreviewTotal();
    await page.evaluate(() => window.__setRange('[data-kbup="max"]', 100));
    await page.click('.kbup-panel [data-kbup="preview"]');
    // 等待条件必须自己读 DOM：readPreviewTotal 住在 Node 这一侧，浏览器上下文里没有它，
    // 把它写进 waitForFunction 的谓词里会当场 ReferenceError（predicate 里 undefined is not a function）。
    await page.waitForFunction((prev) => {
      const n = document.querySelector('.kbup-panel [data-kbup="preview-out"] b');
      return !!n && Number((n.textContent || '').trim()) !== prev;
    }, pvBig, { timeout: 8000 });
    const pvSmall = await readPreviewTotal();
    check('预览真的把「每块最大字数」往下递：拉小滑块块数变多（不是账面改了、预览仍按配置那份切）',
      pvBig > 0 && pvSmall > pvBig, 'max=2000→' + pvBig + ' 块 / max=100→' + pvSmall + ' 块');
    const pvText = await page.evaluate(() => {
      const o = document.querySelector('.kbup-panel [data-kbup="preview-out"]');
      return o ? (o.innerText || '') : '';
    });
    check('预览那一行明说这只是滑块下的形状、不写盘不嵌入（这句承诺只在代码里说一次）',
      pvText.indexOf('不写盘') >= 0, pvText.slice(0, 160));
    const L3 = await ledgerUI();
    check('预览两趟之后台账与点数一字未涨（面板说「不落盘」，盘上与账上就得都对得上）',
      L3.docs === L1.docs && L3.points === L1.points,
      'docs ' + L1.docs + '→' + L3.docs + ' / points ' + L1.points + '→' + L3.points);

    // ── 8. 「检索测试」把「最低相似度」拉高 ⇒ 命中变少到归零，那句「调低门槛」得递到眼前
    //
    // 静态围栏（H17）钉的是 handler 里「没拖」与「拖到 0」分两档；而「拖高门槛→命中真的少了」这一步
    // 只有真 gemma 真 Qdrant 才量得到：门槛没往下递、或往下递了但 SearchFloor 用反，屏幕上都一样。
    await page.keyboard.press('Escape');
    await page.waitForTimeout(400);
    await page.click('.rf-canvas-modal [data-cv="kb-upload"]');
    await page.waitForSelector('.kbup-panel.active', { timeout: 10000 });
    await page.waitForTimeout(900);
    await page.click('.kbup-panel [data-kbup-tab="search"]');
    await page.waitForTimeout(600);
    await page.evaluate((id) => {
      const el = document.querySelector('.kbup-panel [data-kbup-searchk="kb"]');
      if (!el) return false;
      el.value = id; el.dispatchEvent(new Event('change', { bubbles: true })); return true;
    }, uiKbId);
    // 2026-10-11 用户指定：检索按钮从滑块下面那行搬进「检索语句」格、贴输入框右端同一行。
    const qRow = await page.evaluate(() => {
      const row = document.querySelector('.kbup-panel .kbmp-qrow');
      const i = row ? row.querySelector('[data-kbup-search="query"]') : null;
      const b = row ? row.querySelector('[data-kbup="search-ask"]') : null;
      if (!row || !i || !b) return { ok: false };
      const ir = i.getBoundingClientRect(), br = b.getBoundingClientRect();
      return {
        ok: true,
        sameRow: Math.abs((ir.top + ir.height / 2) - (br.top + br.height / 2)) < 8,
        rightOf: br.left >= ir.right - 2,
        alone: !row.nextElementSibling || !row.nextElementSibling.querySelector('[data-kbup="search-ask"]')
      };
    });
    check('检索按钮贴在检索语句输入框右端同一行（2026-10-11 搬家，旧的那行独占位已摘）',
      qRow.ok && qRow.sameRow && qRow.rightOf && qRow.alone, JSON.stringify(qRow));
    await page.fill('.kbup-panel [data-kbup-search="query"]', UI.eta.label);
    const readSearchCount = () => page.evaluate(() => {
      const h = document.querySelector('.kbup-panel [data-kbup-search="out"] .al-hint');
      const m = h ? (h.textContent || '').match(/共\s*(\d+)/) : null;
      return m ? Number(m[1]) : 0;
    });
    await page.evaluate(() => window.__setRange('[data-kbup-search="floor"]', 0.05));
    const sAskLow = page.waitForResponse((r) => /\/knowledge\/search/.test(r.url()) &&
      r.request().method() === 'POST');
    await page.click('.kbup-panel [data-kbup="search-ask"]');
    await sAskLow;
    await page.waitForFunction(() => {
      const o = document.querySelector('.kbup-panel [data-kbup-search="out"]');
      return !!o && (o.innerText || '').indexOf('条命中') >= 0;
    }, { timeout: 15000 });
    const nLow = await readSearchCount();
    await page.evaluate(() => window.__setRange('[data-kbup-search="floor"]', 0.9));
    const sAskHigh = page.waitForResponse((r) => /\/knowledge\/search/.test(r.url()) &&
      r.request().method() === 'POST');
    await page.click('.kbup-panel [data-kbup="search-ask"]');
    await sAskHigh;
    // A3 实测真命中分数落在 0.63~0.88（量程顶 0.9 就在天花板之上）⇒ 拉到顶必归零，那句提示必出现。
    await page.waitForFunction(() => {
      const o = document.querySelector('.kbup-panel [data-kbup-search="out"]');
      return !!o && (o.innerText || '').indexOf('没有命中') >= 0;
    }, { timeout: 15000 }).catch(() => { /* 让断言报真实文本 */ });
    const nHigh = await readSearchCount();
    const zeroText = await page.evaluate(() => {
      const o = document.querySelector('.kbup-panel [data-kbup-search="out"]');
      return o ? (o.innerText || '') : '';
    });
    check('检索测试把「最低相似度」真的往下递：0.05 有 ' + nLow + ' 条、拉到 0.9 归零（门槛没往下递就会两档一样多）',
      nLow > 0 && nHigh === 0, 'low=' + nLow + ' / high=' + nHigh);
    check('归零那句如实给的是「调低门槛或换一句说法」，不报死也不空着',
      zeroText.indexOf('没有命中') >= 0 && zeroText.indexOf('调低') >= 0, zeroText.slice(0, 160));

    // ── 8b. 图片命中的缩略图与大图查看器（2026-10-11 用户裁定：检索出来是图片，右端要有预览、点击可放大）。
    //
    // 语料全是 .md，真图片命中要视觉权重真跑一遍才灌得进去——这一段把「检索回包」与「图片字节」
    // 两跳都用替身拦下（page.route），只验前端那半：命中卡右端真出了 <img>、地址真打着 GET media、
    // 点击真开了大图、Esc 真的先收大图不连面板。端点那半的门（manual 豁免/目录包含/只收图片/盘上真在）
    // 由 kb 层 TestPreviewableMediaPathGates（manage_test.go）钉，两头合起来才是整条链。
    const IMG_DOC_ID = 'kb-ui-img-doc';
    const TINY_PNG = Buffer.from(
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
      'base64');
    await page.route('**/knowledge/media*', (route) => route.fulfill({
      status: 200,
      contentType: 'image/png',
      body: TINY_PNG,
    }));
    await page.route('**/knowledge/search', (route) => {
      if (route.request().method() !== 'POST') return route.continue();
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ ok: true, data: { total: 1, hits: [{
          score: 0.912, idx: 0, docId: IMG_DOC_ID, docName: 'kb-ui-photo.png',
          sourcePath: 'X:/stub/kb-ui-photo.png', chars: 24, media: 'image',
          text: '[图片] kb-ui-photo.png',
        }] } }),
      });
    });
    await page.evaluate(() => window.__setRange('[data-kbup-search="floor"]', 0.05));
    await page.click('.kbup-panel [data-kbup="search-ask"]');
    await page.waitForSelector('.kbup-panel .kbmp-hit.kbmp-hit-media', { timeout: 10000 });
    // 缩略图是 route 替身的一枚 1x1 PNG：卡片出现时 src 已设好，但浏览器还没 fetch+解码完，
    // 同步读 naturalWidth 会拿到 0。这里等它真正 load 再读——读太早是测试时序不是产品 bug
    // （下面那枚点开大图后读就过了，正好证明图会加载）。
    await page.waitForFunction(() => {
      const img = document.querySelector('.kbup-panel .kbmp-hit-thumb');
      return !!img && img.complete && img.naturalWidth > 0;
    }, null, { timeout: 8000 }).catch(() => {});
    const thumbRead = await page.evaluate((docId) => {
      const img = document.querySelector('.kbup-panel .kbmp-hit-thumb');
      if (!img) return { ok: false };
      const card = img.closest('.kbmp-hit');
      const body = card ? card.querySelector('.kbmp-hit-body') : null;
      return {
        ok: true,
        docId: img.getAttribute('data-kbup-thumb'),
        srcOk: /\/knowledge\/media\?kbId=[^&]+&docId=/.test(img.src || ''),
        loaded: img.complete && img.naturalWidth > 0,
        cardFlex: card ? getComputedStyle(card).display : '',
        bodyW: body ? Math.round(body.getBoundingClientRect().width) : 0,
        thumbW: Math.round(img.getBoundingClientRect().width),
      };
    }, IMG_DOC_ID);
    check('图片命中卡右端真出缩略图：地址打的是 GET media（kbId+docId 寻址）、字节真加载成功',
      thumbRead.ok && thumbRead.docId === IMG_DOC_ID && thumbRead.srcOk && thumbRead.loaded,
      JSON.stringify(thumbRead));
    check('缩略图钉在右端 72px、正文不吃亏（两栏布局只挂在图片命中上）',
      thumbRead.cardFlex === 'flex' && thumbRead.thumbW === 72 && thumbRead.bodyW > 200,
      JSON.stringify(thumbRead));
    await page.click('.kbup-panel .kbmp-hit-thumb');
    await page.waitForSelector('.kbup-panel .kbmp-lightbox img', { timeout: 5000 });
    const lbRead = await page.evaluate(() => {
      const ov = document.querySelector('.kbup-panel .kbmp-lightbox');
      const img = ov ? ov.querySelector('img') : null;
      if (!ov || !img) return { ok: false };
      const o = ov.getBoundingClientRect();
      return {
        ok: true,
        covers: o.width > 800 && o.height > 500,
        srcOk: /\/knowledge\/media\?/.test(img.src || ''),
        loaded: img.complete && img.naturalWidth > 0,
      };
    });
    check('点缩略图开大图：覆盖层盖住面板、图走同一枚 GET media 且真加载',
      lbRead.ok && lbRead.covers && lbRead.srcOk && lbRead.loaded, JSON.stringify(lbRead));
    await page.keyboard.press('Escape');
    const lbGone = await page.evaluate(() =>
      !document.querySelector('.kbup-panel .kbmp-lightbox') &&
      !!document.querySelector('.kbup-panel.active'));
    check('Esc 先收大图查看器、面板还开着（一次按下只收最上面那层，不连面板一起关）',
      lbGone === true, 'lightboxGoneAndPanelAlive=' + lbGone);
    await page.unrouteAll({ behavior: 'ignoreErrors' });

    // ── 8c. 音频/视频命中可播放（2026-10-11 用户裁定：图片能预览，音频、视频要可播放）。
    //
    // 与 8b 同思路：语料全是 .md，真音频/视频命中要模型真跑一遍才灌得进去，这里用 route 替身
    // 只验前端那半：命中卡底部通栏出现 <audio controls> / <video controls>，src 真打着 GET media。
    // 音频给一枚最小 WAV 让 load 成功；视频给 video/mp4 空壳只验 DOM（解码能力不是本段要证的）。
    const AUDIO_DOC_ID = 'kb-ui-audio-doc';
    const VIDEO_DOC_ID = 'kb-ui-video-doc';
    // 最小 PCM WAV：1 样本、16bit、单声道、44.1kHz
    const TINY_WAV = Buffer.from([
      0x52, 0x49, 0x46, 0x46, 0x26, 0x00, 0x00, 0x00, 0x57, 0x41, 0x56, 0x45,
      0x66, 0x6d, 0x74, 0x20, 0x10, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00,
      0x44, 0xac, 0x00, 0x00, 0x88, 0x58, 0x01, 0x00, 0x02, 0x00, 0x10, 0x00,
      0x64, 0x61, 0x74, 0x61, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00
    ]);
    await page.route('**/knowledge/media*', (route) => {
      const url = route.request().url();
      if (url.indexOf(AUDIO_DOC_ID) >= 0) {
        return route.fulfill({ status: 200, contentType: 'audio/wav', body: TINY_WAV });
      }
      return route.fulfill({ status: 200, contentType: 'video/mp4', body: Buffer.from('ftypmp42') });
    });
    await page.route('**/knowledge/search', (route) => {
      if (route.request().method() !== 'POST') return route.continue();
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ ok: true, data: { total: 2, hits: [
          {
            score: 0.88, idx: 0, docId: AUDIO_DOC_ID, docName: 'kb-ui-audio.wav',
            sourcePath: 'X:/stub/kb-ui-audio.wav', chars: 24, media: 'audio',
            text: '[音频] kb-ui-audio.wav',
          },
          {
            score: 0.87, idx: 0, docId: VIDEO_DOC_ID, docName: 'kb-ui-video.mp4',
            sourcePath: 'X:/stub/kb-ui-video.mp4', chars: 24, media: 'video',
            text: '[视频] kb-ui-video.mp4',
          },
        ] } }),
      });
    });
    await page.click('.kbup-panel [data-kbup="search-ask"]');
    await page.waitForSelector('.kbup-panel .kbmp-hit-media', { timeout: 10000 });
    const avRead = await page.evaluate(({ audioId, videoId }) => {
      const hits = Array.from(document.querySelectorAll('.kbup-panel .kbmp-hit-media'));
      const audioHit = hits.find((h) => h.textContent.indexOf(audioId) >= 0 ||
        (h.querySelector('audio') && (h.querySelector('audio').src || '').indexOf(audioId) >= 0));
      const videoHit = hits.find((h) => h.textContent.indexOf(videoId) >= 0 ||
        (h.querySelector('video') && (h.querySelector('video').src || '').indexOf(videoId) >= 0));
      const audio = audioHit ? audioHit.querySelector('audio.kbmp-hit-player') : null;
      const video = videoHit ? videoHit.querySelector('video.kbmp-hit-player') : null;
      const audioWrap = audio ? audio.closest('.kbmp-hit-playerwrap') : null;
      const videoWrap = video ? video.closest('.kbmp-hit-playerwrap') : null;
      return {
        nMediaHits: hits.length,
        audioOk: !!audio && audio.hasAttribute('controls') && audio.hasAttribute('src') && /\/knowledge\/media\?/.test(audio.src),
        videoOk: !!video && video.hasAttribute('controls') && video.hasAttribute('src') && /\/knowledge\/media\?/.test(video.src),
        audioInWrap: !!audioWrap,
        videoInWrap: !!videoWrap,
        audioSrcHasDocId: audio ? (audio.src || '').indexOf(audioId) >= 0 : false,
        videoSrcHasDocId: video ? (video.src || '').indexOf(videoId) >= 0 : false,
      };
    }, { audioId: AUDIO_DOC_ID, videoId: VIDEO_DOC_ID });
    check('音频命中卡底部通栏出现 <audio controls>，地址打的是 GET media（kbId+docId 寻址）',
      avRead.audioOk && avRead.audioInWrap && avRead.audioSrcHasDocId, JSON.stringify(avRead));
    check('视频命中卡底部通栏出现 <video controls>，地址打的是 GET media（kbId+docId 寻址）',
      avRead.videoOk && avRead.videoInWrap && avRead.videoSrcHasDocId, JSON.stringify(avRead));
    // 音频/视频命中不能触发 lightbox（只有图片点放大）。
    const noThumb = await page.evaluate(() => {
      const hits = Array.from(document.querySelectorAll('.kbup-panel .kbmp-hit-media'));
      return hits.every((h) => {
        const audio = h.querySelector('audio');
        const video = h.querySelector('video');
        if (audio || video) return !h.querySelector('.kbmp-hit-thumb');
        return true;
      });
    });
    check('音频/视频命中不出缩略图（不放右栏 72px 图位）', noThumb === true, 'noThumb=' + noThumb);
    await page.unrouteAll({ behavior: 'ignoreErrors' });

    // ── 9. 「文档块」删一篇：左侧栏计数掉下来，且删完那句「会被扫回」必须真留在屏幕上
    //
    // 这一格是本轮唯一能在真机上抓到「字符串写进了代码、却没活到用户眼前」的地方。静态围栏（W48/H18）
    // 钉的是 alKbManageDocsDelete 里那句 rescanWillRestore 文案，可它紧接着调用 alKbManageDocsAsk()，
    // 而 ask 起手就把 _kbup.docs.error 清成空——刷完列表那一次 paint 把刚要说的那句抹掉了。
    // 只有点一次删除、等列表刷完、再读那一格文本，才知道用户究竟看不看得见。
    await page.keyboard.press('Escape');
    await page.waitForTimeout(400);
    // 灌一篇长正文的文档：密度判据的靶子——ui 段那两枚短夹具压不出「展开」那一档。
    // 走 API 而不是面板，是为了不碰「面板上传 N 枚 ⇒ 台账 +N」那几条判据的账面。
    const LONG_DOC = 'kb-ui-long.md';
    await postUpload({ path: seed.path, name: seed.name, url: '' }, [{
      name: LONG_DOC,
      data: '# 长正文取证\n\n' + '这一段用于把单块正文撑过两行，好量默认收起与点开展开这两档。'.repeat(30) + '\n'
    }]);
    await page.click('.rf-canvas-modal [data-cv="kb-upload"]');
    await page.waitForSelector('.kbup-panel.active', { timeout: 10000 });
    await page.waitForTimeout(900);
    await page.click('.kbup-panel [data-kbup-tab="docs"]');
    await page.waitForTimeout(600);
    await page.evaluate((id) => {
      const el = document.querySelector('.kbup-panel [data-kbup-docsk="kb"]');
      if (!el) return false;
      el.value = id; el.dispatchEvent(new Event('change', { bubbles: true })); return true;
    }, uiKbId);
    await page.waitForFunction(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc').length > 0,
      null, { timeout: 12000 });
    // ── 文档块那一格按图一布局重排（2026-10-10，用户原话「文档这一块按图一布局来实现」）
    // 静态全绿只证得了类名与文案在不在，证不了「选中一篇后右栏真把块卡铺出来了」——
    // 那一片只有在这台真服务、这一份真台账上跑到才算数（块正文只从向量库读，替身面量不到）。
    await page.waitForFunction(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length > 0,
      null, { timeout: 12000 });
    const docLayout = await page.evaluate(() => {
      const q = (s) => document.querySelector('.kbup-panel ' + s);
      const txt = (s) => { const e = q(s); return e ? (e.textContent || '') : ''; };
      const ph = (s) => { const e = q(s); return e ? (e.getAttribute('placeholder') || '') : ''; };
      const rows = document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc');
      const cards = document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk');
      const first = cards[0];
      return {
        hasFilter: !!q('[data-kbup-docs="filter"]'),
        filterPh: ph('[data-kbup-docs="filter"]'),
        sum: txt('[data-kbup-docs="sum"]'),
        hasChunkQuery: !!q('[data-kbup-docs="chunkq"]'),
        chunkQueryPh: ph('[data-kbup-docs="chunkq"]'),
        detailTitle: txt('[data-kbup-docs="dtitle"]'),
        rowCount: rows.length,
        cardCount: cards.length,
        activeRow: (() => { const a = q('[data-kbup-docs="list"] .kbmp-doc.active'); return !!a; })(),
        badge: first ? (first.querySelector('.kbmp-chunk-badge') || {}).textContent : '',
        chunkName: first ? (first.querySelector('.kbmp-chunk-name') || {}).textContent : '',
        chunkMeta: first ? (first.querySelector('.kbmp-chunk-meta') || {}).textContent : '',
        barShown: (() => { const b = q('[data-kbup-docs="bar"]'); return !!b && b.style.display !== 'none'; })()
      };
    });
    check('左栏是一枚标题「文档」+ 一枚筛标题的输入 + 「全部文档块 / N 块」汇总（图一那一竖条的形状）',
      docLayout.hasFilter && docLayout.filterPh === '筛选文档标题' &&
      /^全部文档块 \/ \d+ 块$/.test(docLayout.sum.trim()),
      JSON.stringify({ filter: docLayout.hasFilter, ph: docLayout.filterPh, sum: docLayout.sum }));
    check('右栏抬头点名选中那一篇并写「共 N 块」，条头一枚「在已加载的文档块中查找关键词」（措辞钉住「已加载」这一档作用域）',
      docLayout.barShown && /共\s*\d+\s*块/.test(docLayout.detailTitle) &&
      docLayout.hasChunkQuery && docLayout.chunkQueryPh === '在已加载的文档块中查找关键词',
      JSON.stringify({ bar: docLayout.barShown, title: docLayout.detailTitle, ph: docLayout.chunkQueryPh }));
    check('块卡片逐枚铺开且左栏当前那一篇带选中高亮（不是只画了个列表头）',
      docLayout.cardCount > 0 && docLayout.activeRow,
      '卡片 ' + docLayout.cardCount + ' / active ' + docLayout.activeRow);
    check('每枚卡片带编号徽章、篇名与「N 字 · 更新于 …」那一行读数（图一卡片头的三样）',
      /^\d+$/.test((docLayout.badge || '').trim()) && (docLayout.chunkName || '').length > 0 &&
      /字/.test(docLayout.chunkMeta || ''),
      JSON.stringify({ badge: docLayout.badge, name: docLayout.chunkName, meta: docLayout.chunkMeta }));
    // 分页条（2026-10-11 用户裁定左侧文档列表加分页）：条在、有「第 1 / N 页（共 M 篇）」读数、
    // 上一页禁用、下一页按总数决定。
    const pager = await page.evaluate(() => {
      const p = document.querySelector('.kbup-panel .kbmp-pager');
      const prev = p ? p.querySelector('[data-kbup-page]') : null;
      const info = p ? (p.querySelector('.kbmp-pager-info') || {}).textContent : '';
      return {
        present: !!p,
        info: info || '',
        prevDisabled: prev ? prev.disabled : null
      };
    });
    check('左栏文档列表底部有分页条，且显示「第 1 / N 页（共 M 篇）」',
      pager.present && /第 1 \/ \d+ 页（共 \d+ 篇）/.test(pager.info),
      JSON.stringify(pager));
    check('分页条「上一页」在第 1 页被禁用',
      pager.prevDisabled === true, 'prevDisabled=' + pager.prevDisabled);
    // 左栏文档行照主框架 worker 列表（wx-item/wx-avatar）：彩色首字方块 + 名称两行结构——
    // 量的是「方块在、底色是真彩色、字取的是篇名首字」，不是类名在不在。
    const docRow = await page.evaluate(() => {
      const row = document.querySelector('.kbup-panel [data-kbup-docs="list"] .kbmp-doc');
      const av = row ? row.querySelector('.kbmp-doc-avatar') : null;
      const nm = row ? row.querySelector('.kbmp-doc-name') : null;
      const bg = av ? window.getComputedStyle(av).backgroundColor : '';
      const ch = av ? (av.textContent || '').trim() : '';
      const isRgb = /^rgb\(\d+, \d+, \d+\)$/.test(bg) && bg !== 'rgba(0, 0, 0, 0)';
      const nameHead = ((nm ? nm.textContent : '') || '').trim().charAt(0).toUpperCase();
      return { hasAvatar: !!av, bg, isRgb, ch, nameHead };
    });
    check('左栏文档行带彩色首字方块（主框架列表那款：底色是真彩色、字＝篇名首字）',
      docRow.hasAvatar && docRow.isRgb && docRow.ch !== '' && docRow.ch === docRow.nameHead,
      JSON.stringify(docRow));
    // 标题筛子（2026-10-11 改走后端 LIKE 过滤，输入即发请求）；块正文筛子仍是纯前端。
    const firstDocName = await page.evaluate(() => {
      const a = document.querySelector('.kbup-panel [data-kbup-docs="list"] .kbmp-doc.active .kbmp-doc-name');
      return a ? (a.textContent || '') : '';
    });
    const filterReq = page.waitForResponse((r) => /\/knowledge\/docs\?/.test(r.url()) &&
      r.request().method() === 'GET' && (r.url().indexOf('q=') >= 0));
    await page.evaluate((needle) => {
      const el = document.querySelector('.kbup-panel [data-kbup-docs="filter"]');
      el.value = needle; el.dispatchEvent(new Event('input', { bubbles: true }));
    }, firstDocName.slice(0, 3));
    await filterReq;
    await page.waitForTimeout(150);
    const filteredRows = await page.evaluate(() => ({
      rows: document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc').length,
      sum: (document.querySelector('.kbup-panel [data-kbup-docs="sum"]') || {}).textContent || ''
    }));
    check('标题筛子真的收窄左栏（筛后至少不比筛前多），且汇总那一句仍写整库块数、没跟着筛子改（两处各算就漂）',
      filteredRows.rows >= 1 && filteredRows.rows <= docLayout.rowCount &&
      filteredRows.sum.trim() === docLayout.sum.trim(),
      JSON.stringify({ before: docLayout.rowCount, after: filteredRows.rows, sum: filteredRows.sum }));
    // 块正文里取一个真出现过的词，验筛子命中；再塞一个绝无的串，验筛子归零（不空摆一枚假框）。
    const oneWord = await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk .kbmp-preview-text');
      const t = (b ? (b.textContent || '') : '').trim();
      return t ? t.slice(0, 4) : '『绝不可能出现的串zzz』';
    });
    await page.evaluate((needle) => {
      const el = document.querySelector('.kbup-panel [data-kbup-docs="chunkq"]');
      el.value = needle; el.dispatchEvent(new Event('input', { bubbles: true }));
    }, oneWord);
    const hitCards = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length);
    await page.evaluate(() => {
      const el = document.querySelector('.kbup-panel [data-kbup-docs="chunkq"]');
      el.value = 'zzz绝不可能出现zzz'; el.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const missState = await page.evaluate(() => ({
      cards: document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length,
      empty: !!document.querySelector('.kbup-panel [data-kbup-docs="detail"] .qp-empty')
    }));
    // 收尾把两把筛子清空并重画，让后面那段删除看到的是整栏（筛子不该留下状态尾巴）。
    await page.evaluate(() => {
      ['[data-kbup-docs="filter"]', '[data-kbup-docs="chunkq"]'].forEach((s) => {
        const el = document.querySelector('.kbup-panel ' + s);
        if (el) { el.value = ''; el.dispatchEvent(new Event('input', { bubbles: true })); }
      });
    });
    check('关键词筛子在「已加载的块」里真命中（有词的块数 ≥1），换个绝无的串就归零并给空态（不是摆一枚不生效的框）',
      hitCards >= 1 && missState.cards === 0 && missState.empty,
      JSON.stringify({ hit: hitCards, missCards: missState.cards, missEmpty: missState.empty }));
    // ── 密度与收口（2026-10-10 末轮用户选的档：两行摘要 + 点开展开、右栏收口 860px）。
    // 实测改的那一轮：通栏铺满时正文 884px≈70 汉字/行、单卡 254px，一屏只有两三块。
    // 这三条钉的是**量出来的数**，不是类名在不在——类名在而高度没收住就是下一轮的白改。
    // 上面那段刚把标题筛子清空：2026-10-11 起筛子改成后端 LIKE 过滤，清空要等一次 GET docs
    // 落盘才把整栏还回来。先等长正文那篇真的回到左栏，再取它的 id——否则会在「还停在筛后子集」
    // 那一帧上找，命中空（这是把 filter 改成异步后端过滤后暴露的时序窗，与产品行为无关）。
    try {
      await page.waitForFunction((name) =>
        Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc'))
          .some((r) => (r.textContent || '').indexOf(name) >= 0),
        LONG_DOC, { timeout: 12000 });
    } catch (e) { /* 落到下面的 fail，不让它再拖出二次超时 */ }
    const longId = await page.evaluate((name) => {
      const rows = Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc'));
      const hit = rows.filter((r) => (r.textContent || '').indexOf(name) >= 0)[0];
      return hit ? hit.getAttribute('data-kbup-doc') : '';
    }, LONG_DOC);
    check('长正文那篇真进了左栏（密度判据的靶子；没进就是夹具没灌进去，后两条都成了空转）',
      !!longId, LONG_DOC + ' → ' + longId);
    if (!longId) return; // 没进就别往下点空选择器，避免二次超时拖垮整段
    await page.click('.kbup-panel [data-kbup-doc="' + longId + '"]');
    await page.waitForFunction(() => {
      const c = document.querySelector('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk .kbmp-preview-text');
      return !!c && (c.textContent || '').length > 60;
    }, null, { timeout: 12000 });
    const dens = await page.evaluate(() => {
      const card = document.querySelector('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk');
      const body = card.querySelector('.kbmp-preview-text');
      const more = card.querySelector('.kbmp-more');
      const pane = document.querySelector('.kbup-panel [data-kbup-pane="docs"]');
      return {
        clamped: body.classList.contains('kbmp-clamp2'),
        h: Math.round(body.getBoundingClientRect().height),
        bodyW: Math.round(body.getBoundingClientRect().width),
        more: more ? more.textContent.trim() : '',
        paneW: pane ? Math.round(pane.getBoundingClientRect().width) : 0
      };
    });
    check('块正文默认收成两行并带一枚「展开」（整段铺开时 46 块一屏放不下两三块）',
      dens.clamped && dens.more === '展开' && dens.h <= 48, JSON.stringify(dens));
    // 2026-10-11 用户手改 18：docs 格的 max-width:860 帽子已摘（导入/检索两格本就通栏，
    // 三格统一）。钉「无帽」这个事实本身——比量某个宽度稳：窗口宽窄都不误伤。
    const capState = await page.evaluate(() => {
      const pane = document.querySelector('.kbup-panel [data-kbup-pane="docs"]');
      return { cap: pane ? window.getComputedStyle(pane).maxWidth : '' };
    });
    check('docs 格通栏不收口（2026-10-11 用户摘掉 860 帽子：三格与右栏同宽）',
      dens.paneW > 0 && capState.cap === 'none', 'paneW=' + dens.paneW + ' maxWidth=' + capState.cap);
    await page.click('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk .kbmp-more');
    const opened = await page.evaluate(() => {
      const card = document.querySelector('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk');
      const body = card.querySelector('.kbmp-preview-text');
      const more = card.querySelector('.kbmp-more');
      return {
        clamped: body.classList.contains('kbmp-clamp2'),
        h: Math.round(body.getBoundingClientRect().height),
        more: more ? more.textContent.trim() : ''
      };
    });
    check('点「展开」后同一块画出全文、那枚钮改口「收起」（是就地展开，不是换一块重画）',
      !opened.clamped && opened.more === '收起' && opened.h > dens.h,
      JSON.stringify({ before: dens, after: opened }));

    // ── 9b. 左栏逐篇删除（2026-10-11 用户裁定「删除时需要删除对应向量数据及目录下的文档」）：
    // 向量块、台账行与盘上源文件三处同走——源文件不删，下一次整目录扫描把它灌回来，删除等于白删。
    // 面板那头只钉「原话递出」；三处成账由 kb 层 TestDeleteDocRemovesSourceFileOnDisk 与这条 fs 判据一起钉。
    // 删除靶子是一枚专用的一次性文档：LONG_DOC 要留给段 10 的块级交互当活动篇（删它会把
    // 活动篇换成只有 1 块的 eta，段 10「单选=全选」的翻转判据跟着遭殃——54s 那一轮真翻过）。
    const DEL_DOC = 'kb-ui-del.md';
    await postUpload({ path: seed.path, name: seed.name, url: '' }, [{
      name: DEL_DOC,
      data: '# 逐篇删除取证\n\n这一篇只为逐篇删除而灌，删完源文件应当一并消失。\n'
    }]);
    // 面板此刻已开着：外部灌进去的一篇不会自己冒出来，点一枚「刷新文档列表」再等它进左栏。
    await page.click('.kbup-panel [data-kbup="docs-ask"]');
    await page.waitForFunction((name) =>
      Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc-name'))
        .some((n) => (n.textContent || '').indexOf(name) >= 0), DEL_DOC, { timeout: 12000 });
    const delId = await page.evaluate((name) => {
      const rows = Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc'));
      const hit = rows.filter((r) => (r.textContent || '').indexOf(name) >= 0)[0];
      return hit ? hit.getAttribute('data-kbup-doc') : '';
    }, DEL_DOC);
    check('一次性删除靶子真进了左栏（没进就是夹具没灌进去，后面几条都成了空转）', !!delId, DEL_DOC + ' → ' + delId);
    const delResp = page.waitForResponse((r) => /\/knowledge\/docs\?/.test(r.url()) &&
      r.request().method() === 'DELETE');
    // 删除现在先弹 confirm；Playwright 默认 dismiss 会取消删除，所以显式接受。
    page.once('dialog', (dialog) => { if (dialog.type() === 'confirm') dialog.accept(); });
    await page.click('.kbup-panel [data-kbup-doc="' + delId + '"] [data-kbup-del]');
    const delRes = await delResp;
    await page.waitForFunction((id) =>
      !document.querySelector('.kbup-panel [data-kbup-doc="' + id + '"]'), delId, { timeout: 10000 });
    const delFile = path.join(upDir, DEL_DOC);
    const delMsg = await page.evaluate(() => {
      const n = document.querySelector('.kbup-panel [data-kbup-docs="notice"]');
      return n ? (n.textContent || '') : '';
    });
    check('左栏「删除」打的是 DELETE /docs 且回了 200（不是摆设）',
      delRes.status() === 200, String(delRes.status()));
    const delBody = await delRes.json().catch(() => null);
    const delData = delBody && delBody.ok === true ? (delBody.data || {}) : {};
    const rowGone = await page.evaluate((id) =>
      !document.querySelector('.kbup-panel [data-kbup-doc="' + id + '"]'), delId);
    check('回包说三处同走：fileDeleted=true 且点名这一篇（fileDeleted 由后端删前删后各判一次 DocOnDisk）',
      delData.fileDeleted === true && String(delData.docName || '').indexOf(DEL_DOC) >= 0,
      JSON.stringify(delData));
    check('删完台账行真没了（左栏那一行从 DOM 消失，不是只把计数改小）',
      rowGone === true, 'rowGone=' + rowGone);
    check('删完盘上那份源文件真没了（' + delFile + '）——重扫不会再灌回来',
      !isFile(delFile), lsNames(upDir));
    check('提示行原话说「一并清掉」并点名源文件路径（三处同走要说全，不能只报块数）',
      delMsg.indexOf('一并清掉') >= 0 && delMsg.indexOf(DEL_DOC) >= 0, delMsg);

    // ── 10. 截图上「文档块」那一格的块级交互：复选、全选、新增、编辑、单块删除
    // 这些控件都是图上可见的；只量类名在不在不够，要逐一点过去并看后台响应。
    const activeDocName = await page.evaluate(() => {
      const a = document.querySelector('.kbup-panel [data-kbup-docs="list"] .kbmp-doc.active .kbmp-doc-name');
      return a ? (a.textContent || '') : '';
    });
    const firstChunkIdx = await page.evaluate(() => {
      const box = document.querySelector('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk [data-kbup-pick]');
      return box ? box.getAttribute('data-kbup-pick') : '';
    });
    check('当前选中篇有名字，且每枚块卡片带复选框（data-kbup-pick）',
      activeDocName !== '' && /^\d+$/.test(firstChunkIdx), 'doc=' + activeDocName + ' idx=' + firstChunkIdx);

    // 单选第一块 → 批量删除钮出现且数量=1
    await page.click('.kbup-panel [data-kbup-pick="' + firstChunkIdx + '"]');
    await page.waitForTimeout(150);
    const singlePick = await page.evaluate(() => {
      const batch = document.querySelector('.kbup-panel [data-kbup="docs-batch"]');
      const first = document.querySelector('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk [data-kbup-pick]');
      return {
        batchHidden: batch ? batch.hidden : true,
        batchText: batch ? (batch.textContent || '') : '',
        firstChecked: first ? first.checked : false
      };
    });
    check('单选一块后 checkbox 被勾选、批量删除钮出现并显示「删除所选（1）」',
      singlePick.firstChecked && !singlePick.batchHidden && singlePick.batchText === '删除所选（1）',
      JSON.stringify(singlePick));

    // 点「全选」→ 所有 checkbox 被勾选、批量钮显示总块数
    await page.click('.kbup-panel [data-kbup="docs-all"]');
    await page.waitForTimeout(150);
    const allPick = await page.evaluate(() => {
      const checks = Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk [data-kbup-pick]'));
      const batch = document.querySelector('.kbup-panel [data-kbup="docs-batch"]');
      return {
        allChecked: checks.every(c => c.checked),
        batchText: batch ? (batch.textContent || '') : '',
        total: checks.length
      };
    });
    check('点「全选」后所有块 checkbox 被勾选、批量删除钮显示总块数',
      allPick.total > 0 && allPick.allChecked && allPick.batchText === '删除所选（' + allPick.total + '）',
      JSON.stringify(allPick));

    // 再点「全选」取消 → 批量钮隐藏
    await page.click('.kbup-panel [data-kbup="docs-all"]');
    await page.waitForTimeout(150);
    const nonePick = await page.evaluate(() => {
      const checks = Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk [data-kbup-pick]'));
      const batch = document.querySelector('.kbup-panel [data-kbup="docs-batch"]');
      return {
        anyChecked: checks.some(c => c.checked),
        batchHidden: batch ? batch.hidden : true
      };
    });
    check('再点「全选」取消所有选择，批量删除钮隐藏',
      !nonePick.anyChecked && nonePick.batchHidden, JSON.stringify(nonePick));

    // 新增文档块：打开抽屉、验证三态提示、真保存并看列表 +1
    await page.click('.kbup-panel [data-kbup="docs-add"]');
    await page.waitForFunction(() => {
      const d = document.querySelector('.kbup-panel [data-kbup-drawer="root"]');
      return d && d.classList.contains('open');
    }, null, { timeout: 5000 });
    const addDrawer = await page.evaluate(() => {
      const title = document.querySelector('.kbup-panel [data-kbup-drawer="title"]');
      const doc = document.querySelector('.kbup-panel [data-kbup-drawer="doc"]');
      const text = document.querySelector('.kbup-panel [data-kbup-drawer="text"]');
      const tags = document.querySelector('.kbup-panel [data-kbup-drawer="tags"]');
      const hint = document.querySelector('.kbup-panel [data-kbup-drawer="hint"]');
      const save = document.querySelector('.kbup-panel [data-kbup="kbdr-save"]');
      return {
        title: title ? (title.textContent || '') : '',
        docVal: doc ? (doc.value || '') : '',
        docDisabled: doc ? doc.disabled : false,
        textEmpty: text ? text.value === '' : false,
        tagsEmpty: tags ? tags.value === '' : false,
        hint: hint ? (hint.textContent || '') : '',
        save: save ? (save.textContent || '') : ''
      };
    });
    check('「新增文档块」打开抽屉，标题为「新增文档块」，所属文档预填当前篇名且可编辑，正文/标签为空，提示说明会生成向量，保存钮为「添加并向量化」',
      addDrawer.title === '新增文档块' && addDrawer.docVal === activeDocName && !addDrawer.docDisabled &&
      addDrawer.textEmpty && addDrawer.tagsEmpty &&
      addDrawer.hint.indexOf('生成向量') >= 0 && addDrawer.save === '添加并向量化',
      JSON.stringify(addDrawer));
    const chunkCountBeforeAdd = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length);
    const addText = '这是 UI 段新增的一块正文，编号 9099。';
    await page.evaluate((txt) => {
      const el = document.querySelector('.kbup-panel [data-kbup-drawer="text"]');
      if (el) { el.value = txt; el.dispatchEvent(new Event('input', { bubbles: true })); }
    }, addText);
    await page.click('.kbup-panel [data-kbup="kbdr-save"]');
    await page.waitForFunction((n) =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length === n + 1,
    chunkCountBeforeAdd, { timeout: 20000 });
    const addSaved = await page.evaluate((txt) => {
      const d = document.querySelector('.kbup-panel [data-kbup-drawer="root"]');
      const cards = Array.from(document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk'));
      const found = cards.some(c => (c.textContent || '').indexOf(txt) >= 0);
      return { drawerClosed: !(d && d.classList.contains('open')), found, count: cards.length };
    }, addText);
    check('新增文档块保存后抽屉关闭、块列表多一枚且正文真的出现',
      addSaved.drawerClosed && addSaved.found && addSaved.count === chunkCountBeforeAdd + 1,
      JSON.stringify(addSaved));
    const rowMetaAfterAdd = await page.evaluate(() => {
      const a = document.querySelector('.kbup-panel [data-kbup-docs="list"] .kbmp-doc.active .kbmp-doc-meta');
      return a ? (a.textContent || '') : '';
    });
    const mAdd = rowMetaAfterAdd.match(/(\d+) 块/);
    check('新增文档块后左栏 active 文档行的块计数同步 +1',
      !!mAdd && Number(mAdd[1]) === allPick.total + 1, rowMetaAfterAdd);

    // 编辑块：打开抽屉并验证预填与三态提示（用刚新增的那一块，不动前面展开判据）
    const editIdx = await page.evaluate(() => {
      const boxes = document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk [data-kbup-edit]');
      const last = boxes[boxes.length - 1];
      return last ? (last.getAttribute('data-kbup-edit') || '') : '';
    });
    check('新增后至少有一块可编辑', /^\d+$/.test(editIdx), editIdx);
    await page.click('.kbup-panel [data-kbup-edit="' + editIdx + '"]');
    await page.waitForFunction(() => {
      const t = document.querySelector('.kbup-panel [data-kbup-drawer="title"]');
      return t && /编辑第 \d+ 块/.test(t.textContent || '');
    }, null, { timeout: 5000 });
    const editDrawer = await page.evaluate((idx) => {
      const title = document.querySelector('.kbup-panel [data-kbup-drawer="title"]');
      const doc = document.querySelector('.kbup-panel [data-kbup-drawer="doc"]');
      const text = document.querySelector('.kbup-panel [data-kbup-drawer="text"]');
      const tags = document.querySelector('.kbup-panel [data-kbup-drawer="tags"]');
      const hint = document.querySelector('.kbup-panel [data-kbup-drawer="hint"]');
      const save = document.querySelector('.kbup-panel [data-kbup="kbdr-save"]');
      return {
        title: title ? (title.textContent || '') : '',
        docVal: doc ? (doc.value || '') : '',
        docDisabled: doc ? doc.disabled : false,
        text: text ? (text.value || '') : '',
        tags: tags ? (tags.value || '') : '',
        hint: hint ? (hint.textContent || '') : '',
        save: save ? (save.textContent || '') : ''
      };
    }, editIdx);
    check('「编辑」块打开抽屉，标题为「编辑第 N 块」，所属文档锁死，正文与标签预填当前块数据，提示说明只改标签不重嵌，保存钮为「保存」',
      /编辑第 \d+ 块/.test(editDrawer.title) && editDrawer.docVal === activeDocName && editDrawer.docDisabled &&
      editDrawer.text === addText && editDrawer.tags === '' &&
      editDrawer.hint.indexOf('只改标签') >= 0 && editDrawer.save === '保存',
      JSON.stringify(editDrawer));
    await page.click('.kbup-panel [data-kbup="kbdr-cancel"]');
    await page.waitForFunction(() => {
      const d = document.querySelector('.kbup-panel [data-kbup-drawer="root"]');
      return d && !d.classList.contains('open');
    }, null, { timeout: 5000 });

    // 单块删除：删除刚新增的那一块，验证列表与计数都 -1
    const chunkCountBeforeDel = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length);
    page.on('dialog', async (dialog) => await dialog.accept());
    await page.click('.kbup-panel [data-kbup-delchunk="' + editIdx + '"]');
    await page.waitForFunction((n) =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length === n - 1,
    chunkCountBeforeDel, { timeout: 20000 });
    const chunkCountAfterDel = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length);
    const delTextGone = await page.evaluate((txt) => {
      const d = document.querySelector('.kbup-panel [data-kbup-docs="detail"]');
      return !d || (d.textContent || '').indexOf(txt) < 0;
    }, addText);
    check('单块删除后右栏块数减 1 且新增那块正文不再出现在列表中',
      chunkCountAfterDel === chunkCountBeforeDel - 1 && delTextGone,
      chunkCountBeforeDel + '→' + chunkCountAfterDel + ' / gone=' + delTextGone);

    // 批量删除：再新增一块、选中它、点「删除所选」，验证批量删链路也通
    const addText2 = '这是 UI 段第二批删除目标的正文，编号 9098。';
    await page.click('.kbup-panel [data-kbup="docs-add"]');
    await page.waitForFunction(() => {
      const d = document.querySelector('.kbup-panel [data-kbup-drawer="root"]');
      return d && d.classList.contains('open');
    }, null, { timeout: 5000 });
    await page.evaluate((txt) => {
      const el = document.querySelector('.kbup-panel [data-kbup-drawer="text"]');
      if (el) { el.value = txt; el.dispatchEvent(new Event('input', { bubbles: true })); }
    }, addText2);
    await page.click('.kbup-panel [data-kbup="kbdr-save"]');
    await page.waitForFunction((n) =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length === n + 1,
    chunkCountAfterDel, { timeout: 20000 });
    const batchIdx = await page.evaluate(() => {
      const boxes = document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk [data-kbup-pick]');
      const last = boxes[boxes.length - 1];
      return last ? (last.getAttribute('data-kbup-pick') || '') : '';
    });
    check('批量删除前置：新增第二块成功且能拿到其复选框 idx', /^\d+$/.test(batchIdx), batchIdx);
    await page.click('.kbup-panel [data-kbup-pick="' + batchIdx + '"]');
    await page.waitForTimeout(150);
    await page.click('.kbup-panel [data-kbup="docs-batch"]');
    await page.waitForFunction((n) =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length === n - 1,
    chunkCountAfterDel + 1, { timeout: 20000 });
    const chunkCountAfterBatch = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="detail"] .kbmp-chunk').length);
    const batchTextGone = await page.evaluate((txt) => {
      const d = document.querySelector('.kbup-panel [data-kbup-docs="detail"]');
      return !d || (d.textContent || '').indexOf(txt) < 0;
    }, addText2);
    check('批量删除（选中一块后点「删除所选」）成功，块列表少一枚且目标正文消失',
      chunkCountAfterBatch === chunkCountAfterDel && batchTextGone,
      chunkCountAfterDel + '→' + chunkCountAfterBatch);

    const docCountBefore = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc').length);
    const lastDelResp = page.waitForResponse((r) => /\/knowledge\/docs\?/.test(r.url()) &&
      r.request().method() === 'DELETE');
    const firstDel = await page.evaluate(() => {
      const b = document.querySelector('.kbup-panel [data-kbup-docs="list"] [data-kbup-del]');
      return b ? b.getAttribute('data-kbup-del') : '';
    });
    await page.click('.kbup-panel [data-kbup-del="' + firstDel + '"]');
    // 删完会紧跟一次 GET docs 刷新；等到列表少一枚为止（这句 wait 就是那个抹掉文案的 paint 的时机）。
    await page.waitForFunction((n) =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc').length === n - 1,
      docCountBefore, { timeout: 12000 });
    const docCountAfter = await page.evaluate(() =>
      document.querySelectorAll('.kbup-panel [data-kbup-docs="list"] .kbmp-doc').length);
    const delNotice = await page.evaluate(() => {
      const n = document.querySelector('.kbup-panel [data-kbup-docs="notice"]');
      return n ? (n.textContent || '') : '';
    });
    const lastDelData = await (await lastDelResp).json().catch(() => null);
    check('文档块删一篇后左侧那一栏的篇目真的少一枚（台账行确实被删、不是只画了个动画）',
      docCountAfter === docCountBefore - 1, docCountBefore + '→' + docCountAfter);
    // 2026-10-11 用户裁定后，删除连盘上源文件一起清：回包 fileDeleted=true，屏上那句是「一并清掉」
    // （旧的那句「会被扫回」只剩源文件删不掉时才出现，由 9b 的 rescanWillRestore 分支与围栏钉着）。
    check('删完那句「一并清掉」真的留在屏上（写进代码≠用户看得见：刷新列表那次 paint 会抹掉它）',
      delNotice.indexOf('一并清掉') >= 0 &&
      (lastDelData && lastDelData.ok === true && (lastDelData.data || {}).fileDeleted === true),
      JSON.stringify(delNotice) + ' / resp=' + JSON.stringify(lastDelData));
    const L4 = await ledgerUI();
    check('删一篇后台账篇数降一枚、Qdrant 点数也降（向量块与台账行一起清，不是只删账面）',
      L4.docs === L1.docs - 1 && L4.points < L1.points,
      'docs ' + L1.docs + '→' + L4.docs + ' / points ' + L1.points + '→' + L4.points);

    // ── 知识点整理预览（2026-10-22 用户裁定「上传 PDF 要以大模型整理出的知识点入库」的查看口）
    //
    // 为什么这一格挡三条**只读**端点（docs/chunks/refined）而不是灌一篇真 PDF：真 PDF 那条路要先让
    // 全局默认模型答一次「整理」，那是入库链的判点（kb/refine_test.go 与 upload 段各钉一头）；
    // 这一格只证界面这三件事——选中 .pdf 时真的去拉了那一份、真把全文画在块正文**之上**、
    // 默认压两行且点「展开」就地放开。后端读口的形状由 handler 用例钉着
    // （TestKnowledgeHandlerRefinedPassesThroughAndGuards），两边合起来才是一条完整链。
    // 挡在 route 上也顺带证了「非 PDF 不发这一跳」：stub 的清单里只有一篇 .pdf，若 JS 换了判据乱发请求，这里看不出来——
    // 那一条由静态围栏钉（static_kb_upload_fence_test.go 的末段双向对齐 + 02c 里 alKbIsPdfName 那一道）。
    const REFINED_TEXT = '- 知识点甲：第一条要记住的事。\n' + '- 知识点乙：第二条要记住的事。\n'.repeat(14);
    const routeDocs = /\/knowledge\/docs\?/;
    const routeChunks = /\/knowledge\/chunks\?/;
    const routeRefined = /\/knowledge\/refined\?/;
    const kbJSON = (data) => ({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true, data }) });
    let refinedAsked = 0;
    await page.route(routeDocs, (r) => r.fulfill(kbJSON({
      docs: [{ id: 'doc-pdf-audit', name: '验收规范.pdf', chunkCount: 1, onDisk: true, ingestedAt: 0 }],
      base: { chunkCount: 1 }, totalDocs: 1, page: 1, pageSize: 8
    })));
    await page.route(routeChunks, (r) => r.fulfill(kbJSON({
      total: 1, chunks: [{ idx: 0, text: '这一篇的块正文（整理后的知识点切块）', chars: 18, updatedAt: 0 }]
    })));
    await page.route(routeRefined, (r) => { refinedAsked++; r.fulfill(kbJSON({ text: REFINED_TEXT })); });
    // 重读一次列表（change 一下库下拉就走 alKbManageDocsAsk）：自动选中唯一那篇 .pdf，串行拉 chunks 再拉 refined。
    await page.evaluate(() => {
      const el = document.querySelector('.kbup-panel [data-kbup-docsk="kb"]');
      if (el) el.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await page.waitForSelector('.kbup-panel .kbmp-refined', { timeout: 12000 });
    const refinedUi = await page.evaluate(() => {
      const box = document.querySelector('.kbup-panel .kbmp-refined');
      const txt = box ? box.querySelector('.kbmp-preview-text') : null;
      const cs = txt ? getComputedStyle(txt) : null;
      const detail = document.querySelector('.kbup-panel [data-kbup-docs="detail"]');
      return {
        present: !!box,
        // 位置：它必须是 detail 的第一个子元素（摆在块正文之上——入库的是这一份，先看它）
        isFirst: !!(box && detail && detail.firstElementChild === box),
        title: box ? ((box.querySelector('.kbmp-refined-title') || {}).textContent || '') : '',
        meta: box ? ((box.querySelector('.kbmp-refined-meta') || {}).textContent || '') : '',
        text: txt ? (txt.textContent || '') : '',
        clamp: cs ? (cs.webkitLineClamp || '') : '',
        h: txt ? Math.round(txt.getBoundingClientRect().height) : 0,
        fullH: txt ? Math.round(txt.scrollHeight) : 0,
        hasToggle: !!(box && box.querySelector('[data-kbup-refined]'))
      };
    });
    check('选中一篇 .pdf 时面板真去拉了整理结果（refined 一跳），并把「知识点整理」画在块正文之上',
      refinedAsked === 1 && refinedUi.present && refinedUi.isFirst && refinedUi.title === '知识点整理',
      'asked=' + refinedAsked + ' ' + JSON.stringify({ present: refinedUi.present, first: refinedUi.isFirst, title: refinedUi.title }));
    check('知识点全文原样铺出来，读数那一格写「N 字 · …这一份才是入库内容」',
      refinedUi.text.indexOf('- 知识点甲') === 0 && /^\d+ 字 · .*才是入库内容$/.test(refinedUi.meta),
      JSON.stringify({ head: refinedUi.text.slice(0, 20), meta: refinedUi.meta }));
    check('默认压成两行（-webkit-line-clamp=2）且那枚「展开」在（整篇几百字一屏铺不开）',
      refinedUi.clamp === '2' && refinedUi.h < refinedUi.fullH && refinedUi.hasToggle,
      JSON.stringify({ clamp: refinedUi.clamp, h: refinedUi.h, fullH: refinedUi.fullH, toggle: refinedUi.hasToggle }));
    await page.click('.kbup-panel [data-kbup-refined]');
    const refinedOpen = await page.evaluate(() => {
      const box = document.querySelector('.kbup-panel .kbmp-refined');
      const txt = box ? box.querySelector('.kbmp-preview-text') : null;
      const cs = txt ? getComputedStyle(txt) : null;
      const btn = box ? box.querySelector('[data-kbup-refined]') : null;
      return {
        clamp: cs ? (cs.webkitLineClamp || '') : '',
        h: txt ? Math.round(txt.getBoundingClientRect().height) : 0,
        fullH: txt ? Math.round(txt.scrollHeight) : 0,
        btn: btn ? (btn.textContent || '') : '',
        stillFirst: !!(box && document.querySelector('.kbup-panel [data-kbup-docs="detail"]').firstElementChild === box)
      };
    });
    check('点「展开」就地放开全文、钮改口「收起」，且这一块没被重画到块正文下面去',
      refinedOpen.clamp !== '2' && refinedOpen.h >= refinedOpen.fullH - 2 && refinedOpen.btn === '收起' && refinedOpen.stillFirst,
      JSON.stringify(refinedOpen));
    // 挡回真的三条：后面还有段落要打真服务（不清掉 route 就是「后面全在打替身」——最安静的一种假绿）。
    await page.unroute(routeDocs);
    await page.unroute(routeChunks);
    await page.unroute(routeRefined);

    await page.keyboard.press('Escape');
    await browser.close();
    browser = null;
  } finally {
    if (browser) await browser.close().catch(() => {});
  }
}

(async () => {
  let rc = 0;
  try {
    if (!CORPUS) throw new Error('缺 MOWEN_KB_CORPUS（语料目录）');
    if (MODE === 'ui') {
      await runUiMode();
    } else if (MODE === 'down') {
      // ───────────────────────── down：向量库地址指向一个没人听的端口
      const { kn } = await knowledgeNode();
      check('down 模式画布里确有 knowledge 节点', !!kn, kn ? '' : '节点缺失');
      if (!kn) throw new Error('无 knowledge 节点');
      // 这两格如今都有缺省（目录留空＝这个员工的工作目录），down 段填与不填都能走到向量库那一步；
      // 这里照旧显式填上语料目录，是为了让报错原因**只可能是**「连不上向量库」，
      // 不混进半句与目录推导有关的话——那一句在 ready 段的缺省格里有自己的靶子。
      await setWorkConfig(kn.id, {
        kbName: 'e2e手册-坏库', kbRootPath: CORPUS, topK: 1, minScore: 0.01, queryFrom: 'task'
      });
      const linesBefore = dumpLines().length;
      const rid = await runTask(QUERY);
      check('down 模式任务能起来（run id 非空）', !!rid);
      const d = await waitSettled(rid, 60000);
      const kr = runOf(d, 'knowledge');
      const mr = runOf(d, 'model');
      check('向量库连不上时知识节点判 error', !!kr && kr.status === 'error', kr ? kr.status : '没有 nodeRun');      const why = (kr && kr.errorMsg) || '';
      // 报错必须是「教用户怎么启动」那一句，而不是一串 winsock 码：R8 的对策就是这么写的。
      check('报错文案点出连不上向量库', why.indexOf('连不上向量库') >= 0, why);
      // 2026-10-11 rest.go 文案人话化后「未启动」改说「没在运行」（端口没人听/主机名错/超时
      // 三种人话各归各档），断言跟着认两种说法——自救方向（启动钮 + 文档指路）必须仍在。
      check('报错文案给出自救方向（没在运行/未启动 + 文档指路）',
        (why.indexOf('没在运行') >= 0 || why.indexOf('未启动') >= 0)
          && why.indexOf('knowledge-base-embeddinggemma-qdrant.md') >= 0, why);
      check('整条 run 也判 error（不是「跑完了但结果是空的」）',
        (d && d.status) === 'error', (d && d.status) || '');
      const linesAfter = dumpLines().length;
      check('报错之后一次模型都没叫（绝不带着空召回继续生成）',
        linesAfter === linesBefore, '前 ' + linesBefore + ' 后 ' + linesAfter);
      check('model 节点没有跑出成功记录', !mr || mr.status !== 'done', mr ? mr.status : '未执行');
    } else if (MODE === 'upload') {
      // ───────────────────────── upload：面板那条写侧在真服务上走一遍
      //
      // 证据面取四处，缺一面就有一条刀活不下来：
      //   ① HTTP 回执（written/ingest/base）——节点自己怎么报这次上传；
      //   ② 盘上文件（直接 fs 量，同机才做得到）——「一份都没写盘」与「越界名收进了子目录」只有量盘能判；
      //   ③ Qdrant 点数——回执说写了 2 篇而库里点数不涨，就是替身测试永远绿、真机不进向量那一族；
      //   ④ 假模型的请求 dump——面板灌进去的那一篇到底递没递到模型那边（①②③ 三处都还看不见这一段）。
      const { kn } = await knowledgeNode();
      check('上传段画布里确有 knowledge 节点（面板三格初值与台账都从它身上取）', !!kn, kn ? '' : '节点缺失');
      if (!kn) throw new Error('无 knowledge 节点');

      // 每一格写完就地复算一次账面，不拿上一步的数往下推：这一段有意让点数与篇数随步骤累加，
      // 手抄的增量一旦有一格记错，后面每一条都跟着错，而红出来的样子像产品坏了。
      async function ledger() {
        const i = await api('GET', '/knowledge/bases');
        const b = baseNamed((i && i.bases) || [], UP_NAME);
        return { info: i, base: b, docs: b ? Number(b.docCount) : 0, points: await countPoints() };
      }

      const L0 = await ledger();
      const pol = (L0.info && L0.info.upload) || {};
      const SUB = 'kb-uploads';
      const upDir = path.join(CORPUS, SUB);
      // 环境没就位的话，下面每一条都会红成「产品坏了」，而真正缺的是那三件前置之一——先钉死这一格。
      check('上传段开跑前环境就绪（ready 递的是真原因）', L0.info && L0.info.ready === true,
        (L0.info && L0.info.reason) || '');
      check('开面板读数四格齐（exts/maxBytes/subDir/defaultSourcePath，少一格面板就只能抄一份）',
        Array.isArray(pol.exts) && Number(pol.maxBytes) > 0 && !!pol.subDir && !!pol.defaultSourcePath,
        JSON.stringify(pol));
      check('上传口径认 .md（本段靶子全是 .md，不认就一格也走不到入库）',
        (pol.exts || []).indexOf('.md') >= 0, JSON.stringify(pol.exts));
      check('落点子目录名与核心层同源（「文件提示行」那句「写进 …/」靠它）', pol.subDir === SUB, pol.subDir);
      // 缺省目录那两格与 ready 段同一套判据（前缀 + 段数），差别只在证据取自 HTTP 回包而不是节点输出：
      // 同一个缺省的两个出口必须报同一个地方，否则「按钮灌进 A、节点读 B」在两个面上各自都看着对。
      const wsPrefix = norm(WORKSPACE) + '/';
      const defPath = norm(pol.defaultSourcePath);
      const defTail = defPath.indexOf(wsPrefix) === 0 ? defPath.slice(wsPrefix.length) : '';
      check('缺省数据目录落在这一张服务的数据根工作区之下（装配点把数据根递到了 handler）',
        !!WORKSPACE && defPath.indexOf(wsPrefix) === 0, defPath);
      check('缺省目录是工作区的直接子目录一段（不是工作区根本身，也没多套一层）',
        defTail !== '' && defTail.indexOf('/') < 0, 'tail=' + defTail + ' :: ' + defPath);

      // ── 1. 正例：两枚 .md → 回执逐枚点名 → 盘上真有 → 台账 +2 → 点数 +2
      const r1 = await postUpload({ name: UP_NAME, sourcePath: CORPUS, serverUrl: '' },
        [{ name: UP.alpha.file, data: upText(UP.alpha) }, { name: UP.beta.file, data: upText(UP.beta) }]);
      const d1 = okData(r1);
      check('两枚 .md 上传入库回 200', !!d1, r1.status + ' :: ' + String(r1.raw).slice(0, 300));
      const w1 = (d1 && d1.written) || [];
      check('回执逐枚点名两枚，且都落在上传子目录下（面板那行「这次写下 N 份」靠的就是它）',
        w1.length === 2 && w1[0] === SUB + '/' + UP.alpha.file && w1[1] === SUB + '/' + UP.beta.file,
        JSON.stringify(w1));
      const L1 = await ledger();
      const ing1 = (d1 && d1.ingest) || {};
      check('回执说新增两篇（added=2）', Number(ing1.added) === 2, JSON.stringify(ing1));
      check('台账 docCount 真的 +2（回执与台账对得上，不是回执自说自话）',
        L1.docs === L0.docs + 2, '前 ' + L0.docs + ' 后 ' + L1.docs);
      check('Qdrant 点数真的 +2（向量落到了盘上那台库——替身向量库那本测不到这一格）',
        L1.points === L0.points + 2, '前 ' + L0.points + ' 后 ' + L1.points);
      check('盘上两枚都在上传子目录里（扫描器递归得进子目录，否则「写下 2 份」而台账 0 篇）',
        isFile(path.join(upDir, UP.alpha.file)) && isFile(path.join(upDir, UP.beta.file)), lsNames(upDir));
      check('落盘字节与送来的一字不差（内容一致才谈得上「同一篇再传只覆盖」）',
        readIf(path.join(upDir, UP.alpha.file)) === upText(UP.alpha),
        JSON.stringify(readIf(path.join(upDir, UP.alpha.file)).slice(0, 120)));
      check('回执把向量此刻落在哪台一并报出（base.serverUrl 是这件事唯一的读数）',
        !!((d1 && d1.base) || {}).serverUrl, JSON.stringify((d1 && d1.base) || {}).slice(0, 200));

      // ── 2. 同名再传 = 覆盖那一版，不堆第二份账
      const alphaV2 = upText(UP.alpha) + '\n第二次传的那一版，核对完记得回来。\n';
      const r2 = await postUpload({ name: UP_NAME, sourcePath: CORPUS, serverUrl: '' },
        [{ name: UP.alpha.file, data: alphaV2 }]);
      const d2 = okData(r2);
      const ing2 = (d2 && d2.ingest) || {};
      check('同名再传回 200', !!d2, r2.status + ' :: ' + String(r2.raw).slice(0, 300));
      check('同名再传算覆盖不算新增（added=0 且 updated=1）',
        Number(ing2.added) === 0 && Number(ing2.updated) === 1, JSON.stringify(ing2));
      const L2 = await ledger();
      check('同名再传没多出一篇台账', L2.docs === L1.docs, '前 ' + L1.docs + ' 后 ' + L2.docs);
      check('同名再传没堆出第二份向量（点数一字不动）', L2.points === L1.points,
        '前 ' + L1.points + ' 后 ' + L2.points);
      check('上传子目录里仍是那两枚文件',
        lsNames(upDir) === [UP.alpha.file, UP.beta.file].sort().join(','), lsNames(upDir));
      check('盘上内容换成了第二版（覆盖落到文件本身，不只是台账改了个数）',
        readIf(path.join(upDir, UP.alpha.file)) === alphaV2, '—');

      // ── 3. 面板灌进去的那一份，节点检索得到吗
      //
      // 这一格才是「一个账本」那句话的证词：前两本替身测试各自只看得见自己那一层的账面，
      // 「上传写进 kb-uploads/ 而节点检索的是同一份台账」这条链在库里从来没被合上过。
      // topK 给到 5 是刻意的：此刻台账上正好 5 篇，全部注入 ⇒ 这一格只问「进没进模型请求」，
      // 不把「排得进前几名」混进来——那是 A3 检索质量测量管的另一件事。
      await setWorkConfig(kn.id, {
        kbName: UP_NAME, kbRootPath: CORPUS, topK: 5, minScore: 0.01, queryFrom: 'task'
      });
      const linesBefore = dumpLines().length;
      const ridU = await runTask(UP.alpha.label + '是多少');
      const dU = await waitSettled(ridU, 180000);
      const kU = runOf(dU, 'knowledge');
      check('检索这一轮知识节点判 done', !!kU && kU.status === 'done',
        kU ? (kU.status + ' ' + (kU.errorMsg || '')) : '无 nodeRun');
      const outU = (kU && kU.output) || '';
      check('节点输出点名了刚上传的那一篇（台账里真有它，回执只是临时拼的字面就红）',
        outU.indexOf(UP.alpha.file) >= 0, outU.slice(0, 400));
      const txtU = lastDumpText(dumpLines());
      check('模型请求里出现 9011（面板上传的那一份真递到了模型，与节点自己灌的三篇同一条链）',
        txtU.indexOf(UP.alpha.num) >= 0, txtU.slice(0, 600));
      check('模型请求里同时带着 7143 与 9012（一份台账两种来源；各有一半就是两个账本的形状）',
        txtU.indexOf(ZEPHYR) >= 0 && txtU.indexOf(UP.beta.num) >= 0, txtU.slice(0, 600));
      check('这一轮新增了一次模型调用', dumpLines().length > linesBefore,
        '前 ' + linesBefore + ' 后 ' + dumpLines().length);

      // ── 4. 整批退回：批里有一枚不收的格式，那合法的这一枚也不许落盘
      const r3 = await postUpload({ name: UP_NAME, sourcePath: CORPUS, serverUrl: '' },
        [{ name: UP.gamma.file, data: upText(UP.gamma) }, { name: LEGACY_DOC, data: '旧版二进制的假字节' }]);
      const m3 = failMsg(r3);
      check('.doc 混在批里 → 400（不是 500：那是用户自己改得好的那一档）',
        r3.status === 400, r3.status + ' :: ' + m3.slice(0, 300));
      check('报错原话点名「1 枚不能入库」与「已整批退回（一份都没有写盘）」',
        m3.indexOf('1 枚不能入库') >= 0 && m3.indexOf('已整批退回（一份都没有写盘）') >= 0, m3);
      check('报错给出自救方向（旧版 Office 另存为 .docx）', m3.indexOf('.docx') >= 0, m3);
      check('同批那枚合法的 .md 也没落盘（量盘是「一份都没写」唯一的尺子）',
        !isFile(path.join(upDir, UP.gamma.file)), lsNames(upDir));
      const L3 = await ledger();
      check('退回真的什么都没发生：台账与点数一字未动',
        L3.docs === L2.docs && L3.points === L2.points,
        'docs 前 ' + L2.docs + ' 后 ' + L3.docs + ' / points 前 ' + L2.points + ' 后 ' + L3.points);

      // ── 5. 空批次
      const r4 = await postUpload({ name: UP_NAME, sourcePath: CORPUS, serverUrl: '' }, []);
      check('零文件提交 → 400 且点名「没有收到任何文件」',
        r4.status === 400 && failMsg(r4).indexOf('没有收到任何文件') >= 0,
        r4.status + ' :: ' + failMsg(r4).slice(0, 200));

      // ── 6. 越界文件名：客户端递的是 ..\..\ 那一串，落点必须仍在上传子目录里
      //
      // 这一格只有真机能证：Go 的 multipart 解析与 SafeUploadName 各收一层，替身用例递的是
      // 已经构造好的 UploadedFile，绕过了「接线处到底收到什么形状的名字」这件事。
      const r5 = await postUpload({ name: UP_NAME, sourcePath: CORPUS, serverUrl: '' },
        [{ name: '..\\..\\' + UP.epsilon.file, data: upText(UP.epsilon) }]);
      const d5 = okData(r5);
      check('带 .. 的文件名不整批退回（它可救：收掉路径就能落盘，没必要让用户改名重传）',
        !!d5, r5.status + ' :: ' + failMsg(r5).slice(0, 300));
      const w5 = (d5 && d5.written) || [];
      check('净化后的落点仍在上传子目录里（written 就写着那一条相对路径）',
        w5.length === 1 && w5[0] === SUB + '/' + UP.epsilon.file, JSON.stringify(w5));
      check('语料目录根上没被写出那一枚', !isFile(path.join(CORPUS, UP.epsilon.file)), lsNames(CORPUS));
      check('再上一级（本轮作业面）也没有',
        !isFile(path.join(path.dirname(CORPUS), UP.epsilon.file)), '—');
      check('那一枚确实收进了上传子目录（收名不等于丢掉）',
        isFile(path.join(upDir, UP.epsilon.file)), lsNames(upDir));
      const L4 = await ledger();
      check('越界名那一枚正常进了台账与库（+1 篇 / +1 点）',
        L4.docs === L3.docs + 1 && L4.points === L3.points + 1,
        'docs ' + L3.docs + '→' + L4.docs + ' / points ' + L3.points + '→' + L4.points);

      // ── 7. 地址覆写成一台没人听的：必须一个字都没写盘（Ready 排在 MkdirAll 之前）
      //
      // 放在越界名之后、缺省那格之前：这一格什么都不写，所以不动任何计数。
      const r6 = await postUpload({ name: UP_NAME, sourcePath: CORPUS, serverUrl: DEAD_URL },
        [{ name: UP.delta.file, data: upText(UP.delta) }]);
      check('向量库换到没人听的那台 → 400 且带「知识库当前不可用」（报 500 等于让用户去重启服务器）',
        r6.status === 400 && failMsg(r6).indexOf('知识库当前不可用') >= 0,
        r6.status + ' :: ' + failMsg(r6).slice(0, 300));
      check('那一枚没落盘（环境没就位时先把文件写进去，用户重试一次就叠一份）',
        !isFile(path.join(upDir, UP.delta.file)), lsNames(upDir));
      const L5 = await ledger();
      check('失败那一趟台账与点数一字未动',
        L5.docs === L4.docs && L5.points === L4.points,
        'docs ' + L4.docs + '→' + L5.docs + ' / points ' + L4.points + '→' + L5.points);

      // ── 8. 两格留空：走 handler 那条缺省链，另起一条**跟着目录走**的台账
      const r7 = await postUpload({ sourcePath: '', name: '', serverUrl: '' },
        [{ name: UP.zeta.file, data: upText(UP.zeta) }]);
      const d7 = okData(r7);
      check('两格留空也回 200（缺省链补上了这两格，而不是报「推不出工作目录」）',
        !!d7, r7.status + ' :: ' + failMsg(r7).slice(0, 300));
      const b7 = (d7 && d7.base) || {};
      check('缺省数据目录就是开面板读到的那一个 defaultSourcePath（同一个缺省只有一个出处）',
        norm(b7.sourcePath) === defPath, norm(b7.sourcePath) + ' vs ' + defPath);
      // 库名的缺省是**那份目录本身**（kb.DefaultBaseName 收成 ToSlash(Clean(abs))），不是最后一段——
      // 照「最后一段」写会得到一条恒红，而它红出来的样子很像产品坏了。
      check('缺省库名就是那份目录（库名跟着目录走，两张画布才不共用一条台账）',
        String(b7.name) === defPath, String(b7.name));
      check('它另起了一条台账，没有并到「e2e手册」上（混一本之后剪枝会剪掉别人的文档）',
        Number(b7.docCount) === 1 && L5.docs === L4.docs,
        '新台账 ' + b7.docCount + ' 篇 / 原台账仍 ' + L5.docs + ' 篇');
      check('文件落在缺省目录下的上传子目录里，而不是本轮那份语料目录',
        isFile(path.join(String(b7.sourcePath), SUB, UP.zeta.file)) &&
        !isFile(path.join(upDir, UP.zeta.file)), lsNames(upDir));
      const L6 = await ledger();
      check('全机默认那台上多出 1 个点（留空＝用全机默认地址，不是另猜一台）',
        L6.points === L5.points + 1, '前 ' + L5.points + ' 后 ' + L6.points);
    } else if (MODE === 'chunks') {
      // ───────────────────────── chunks：块级写侧（新增 / 编辑 / 删块 / 批量 / 标签 / manual 免剪枝）
      //
      // 这一段专补 #48 那本变异台账够不到的那一层：台账里 C/I 格用的是替身向量库 + 替身嵌入引擎，
      // 于是三件最要命的事只有把「真 gemma + 真 Qdrant + 真台账」串起来才量得到：
      //   ① Payload.Tags 到底有没有真的写进那台 Qdrant、再原样读回来（替身只记调用序列）；
      //   ② 编辑第 N 块在真库里有没有把 PointID 钉死成同一枚（点数不涨、邻居那块一字不动）；
      //   ③ manual 篇在真·整目录重扫后有没有被 prune 静默抹掉（台账行 + 那一块一起活下来）。
      // 判据取三处对齐：HTTP 回执（写侧自述）、另发一次 GET chunks（payload 真落地）、
      // Qdrant 全局点数 + 台账 doc/chunkCount（增量对不对）。每一格写完就地复算，不拿上一步的数往下推。
      const CH_CHUNKS = process.env.MOWEN_KB_CHUNKS_CORPUS || '';
      if (!CH_CHUNKS) throw new Error('缺 MOWEN_KB_CHUNKS_CORPUS（块级写段专属的空语料目录，与 ready/upload 的账分开）');
      fs.rmSync(CH_CHUNKS, { recursive: true, force: true });
      fs.mkdirSync(CH_CHUNKS, { recursive: true });
      const CH_NAME = 'e2e块库';
      const CH = '/knowledge/chunks';
      const APP1 = '追加的第一块，校验码 9501。';
      const EDIT = '改成后的正文，校验码 9502。';
      const APP2 = '追加的第二块，校验码 9503。';
      const MANUAL = '手建篇正文，校验码 9509。';
      // chunkJSON 的 chars = utf8.RuneCountInString（码点），Array.from 逐符号数＝同一把尺（本段靶子全在 BMP）。
      const rch = (s) => Array.from(String(s == null ? '' : s)).length;
      const chOk = (r) => (r.status === 200 && r.json && r.json.ok === true) ? (r.json.data || {}) : null;
      const chMsg = (r) => String((r.json && r.json.message) || r.raw || '');
      const eqArr = (a, b) => Array.isArray(a) && a.length === b.length && a.every((x, i) => x === b[i]);
      const kb = async () => {
        const i = await api('GET', '/knowledge/bases');
        return baseNamed((i && i.bases) || [], CH_NAME);
      };
      const docsOf = async () => (await api('GET', '/knowledge/docs?kbId=' + encodeURIComponent((await kb()).id))).docs || [];
      const chunksOf = async (dId) => {
        const b = await kb();
        const d = await api('GET', CH + '?kbId=' + encodeURIComponent(b.id) + '&docId=' + encodeURIComponent(dId));
        return { total: Number(d.total), list: d.chunks || [] };
      };
      const docRow = async (dId) => (await docsOf()).filter((x) => x && x.id === dId)[0] || null;

      // ── 0. 先灌一篇源文档进一条**专用**台账（块级写全在这一条上跑，不碰 ready/upload 那条「e2e手册」）
      const seedFile = 'kb-ch-src.md';
      const seedBody = '# 源篇\n\n第一段，含种子数字 9400。\n\n第二段，含种子数字 9401。\n';
      const r0 = await postUpload({ name: CH_NAME, sourcePath: CH_CHUNKS, serverUrl: '' },
        [{ name: seedFile, data: seedBody }]);
      check('块级写段：先灌一篇源文档进专用台账（回 200）', !!chOk(r0), r0.status + ' :: ' + chMsg(r0));
      if (!chOk(r0)) throw new Error('源文档没灌进去，后面每一条都无从定位');
      const b0 = await kb();
      check('专用台账点得到（块级写的 kbId 就从这条取，与 ready/upload 那条分账）', !!b0, '台账里没有「' + CH_NAME + '」');
      const kbId = b0.id;
      const docs0 = await docsOf();
      const srcDoc = docs0.filter((x) => x && norm(x.sourcePath).endsWith('/' + seedFile))[0]
        || docs0.filter((x) => x && x.name === seedFile)[0] || docs0[0];
      check('源文档在台账里点得到（docId 拿它定位，增删改全指着这一篇）', !!srcDoc, JSON.stringify(docs0).slice(0, 300));
      const docId = srcDoc.id;
      const C0 = await chunksOf(docId);
      check('逐块读回：GET chunks 的 total == 台账 chunkCount（块为真相，两处一个数）',
        C0.total === Number(srcDoc.chunkCount), 'total=' + C0.total + ' chunkCount=' + srcDoc.chunkCount);
      check('源文档至少有一块（没有源块就证不了「编辑没牵连邻居」）', C0.total >= 1, 'total=' + C0.total);
      const srcTexts = C0.list.map((c) => c.text);
      const T = C0.total;   // 现有块序号 0..T-1，追加那一枚应为 T（max+1）

      // ── 1. 追加一块（新 idx = max+1；tags 落进真 payload）
      const P1 = await countPoints();
      const ra = await req('POST', API + CH, { kbId, docId, text: APP1, tags: ['e2e', '追加'] });
      const da = chOk(ra);
      check('追加一块回 200', !!da, ra.status + ' :: ' + chMsg(ra));
      const ca = (da && da.chunk) || {};
      check('追加回执 idx == 现有块数（确定性 max+1，删过中间块才显出它与「拿 len 猜」的差别）',
        ca.idx === T, '回执 idx=' + ca.idx + '，期望 ' + T);
      check('追加回执把 tags 原样带出（面板就地更新那张卡靠它，不必再发 GET）',
        eqArr(ca.tags, ['e2e', '追加']), JSON.stringify(ca.tags));
      check('追加回执字数＝正文码点数（chunkJSON 的 chars 用 utf8.RuneCountInString）',
        ca.chars === rch(APP1), 'chars=' + ca.chars + '，期望 ' + rch(APP1));
      const C1 = await chunksOf(docId);
      check('追加后读回 total +1（真向量库里真的多了一块）', C1.total === T + 1, 'total=' + C1.total);
      const blk1 = C1.list.filter((c) => c.idx === T)[0] || {};
      check('追加那块从向量库读回：正文逐字一致', blk1.text === APP1, JSON.stringify(blk1.text));
      check('追加那块的 tags 真写进了 payload 并读得回来（替身台账证不到这一层）',
        eqArr(blk1.tags, ['e2e', '追加']), JSON.stringify(blk1.tags));
      const dr1 = await docRow(docId);
      check('台账 doc.chunkCount +1（写完刷新这一篇的计数）', Number(dr1.chunkCount) === T + 1, 'chunkCount=' + (dr1 && dr1.chunkCount));
      const P1b = await countPoints();
      check('Qdrant 全局点数 +1（新块真生成了向量、落进那台库）', P1b === P1 + 1, '前 ' + P1 + ' 后 ' + P1b);

      // ── 2. 编辑那一块（换正文 → reembedded=true；同一枚确定性 PointID → 点数不涨、邻居不动）
      const re = await req('PUT', API + CH, { kbId, docId, idx: T, text: EDIT, tags: ['e2e', '改过'] });
      const dre = chOk(re);
      check('编辑那块回 200', !!dre, re.status + ' :: ' + chMsg(re));
      check('改了正文 → reembedded=true（界面那句「会重新生成向量」的唯一出处）',
        dre && dre.reembedded === true, JSON.stringify(dre));
      check('编辑回执的 idx 还是那一枚（编辑第 N 块＝第 N 块，不重排、不换号）', ((dre && dre.chunk) || {}).idx === T, 'idx=' + ((dre && dre.chunk) || {}).idx);
      const P2 = await countPoints();
      check('编辑换了正文但点数不涨（确定性 PointID 就地覆盖，没另生一枚点）', P2 === P1b, '前 ' + P1b + ' 后 ' + P2);
      const C2 = await chunksOf(docId);
      check('读回那块已是改后正文（真库里那块被覆盖，不是又加了一块）', (((C2.list.filter((c) => c.idx === T))[0]) || {}).text === EDIT, 'total=' + C2.total);
      check('total 没变（覆盖不是追加）', C2.total === T + 1, 'total=' + C2.total);
      const nb2 = (C2.list.filter((c) => c.idx === T - 1)[0]) || {};
      check('邻居那块一字未动（只 Upsert 这一枚＝没把整篇重嵌/删重建）',
        nb2.text === srcTexts[T - 1], 'idx' + (T - 1) + ' 期望 ' + JSON.stringify(srcTexts[T - 1]) + ' 实得 ' + JSON.stringify(nb2.text));

      // ── 3. 只改标签（正文逐字相同 → reembedded=false；走 SetPointPayload，不动向量）
      const rt = await req('PUT', API + CH, { kbId, docId, idx: T, text: EDIT, tags: ['e2e', '只改标签'] });
      const drt = chOk(rt);
      check('只改标签回 200', !!drt, rt.status + ' :: ' + chMsg(rt));
      check('正文没改只换标签 → reembedded=false（界面据此显式说「不会重新生成向量」）',
        drt && drt.reembedded === false, JSON.stringify(drt));
      const P3 = await countPoints();
      check('只改标签不重嵌、点数不涨', P3 === P2, '前 ' + P2 + ' 后 ' + P3);
      const C3 = await chunksOf(docId);
      const blk3 = (C3.list.filter((c) => c.idx === T)[0]) || {};
      check('只改标签那步把新标签写进了 payload（读回是新标签）', eqArr(blk3.tags, ['e2e', '只改标签']), JSON.stringify(blk3.tags));
      check('只改标签那步正文原样保住（set-payload 没把正文清空）', blk3.text === EDIT, JSON.stringify(blk3.text));

      // ── 4. 追加第二块，凑两枚给批量删
      const rb = await req('POST', API + CH, { kbId, docId, text: APP2, tags: [] });
      check('追加第二块回 200', !!chOk(rb), rb.status + ' :: ' + chMsg(rb));
      check('第二块 idx == 现有块数（第一块已在，仍走 max+1）', ((chOk(rb) || {}).chunk || {}).idx === T + 1, 'idx=' + ((chOk(rb) || {}).chunk || {}).idx);
      const P4 = await countPoints();

      // ── 5. 批量删（[T,T,T+1] 去重后只删 2 枚；源块逐枚保住）
      const rd = await req('DELETE', API + CH, { kbId, docId, idxs: [T, T, T + 1] });
      const dd = chOk(rd);
      check('批量删回 200', !!dd, rd.status + ' :: ' + chMsg(rd));
      check('重复序号去重后只算 2 枚（[T,T,T+1]→deleted=2，不是 3）', dd && dd.deleted === 2, JSON.stringify(dd));
      const C5 = await chunksOf(docId);
      check('删后 total 回到源块数（两枚追加的都摘掉了）', C5.total === T, 'total=' + C5.total);
      const P5 = await countPoints();
      check('点数 −2（真删连向量库那两枚一起摘）', P5 === P4 - 2, '前 ' + P4 + ' 后 ' + P5);
      check('源块逐枚保住（批量删只删点名的两枚，没顺手带走别的）',
        srcTexts.every((tx, i) => { const c = C5.list.filter((x) => x.idx === i)[0]; return !!c && c.text === tx; }),
        JSON.stringify(C5.list.map((c) => c.idx)));

      // ── 6. 新建一篇 manual 文档（只给 docName → EnsureManualDoc：磁盘上没有文件的一篇）
      const P6 = await countPoints();
      const bA6 = await kb();
      const rm = await req('POST', API + CH, { kbId, docName: 'e2e手建一篇', text: MANUAL, tags: ['手建'] });
      check('只给新标题追加一块回 200', !!chOk(rm), rm.status + ' :: ' + chMsg(rm));
      check('新建那一篇的首块 idx=0', ((chOk(rm) || {}).chunk || {}).idx === 0, 'idx=' + ((chOk(rm) || {}).chunk || {}).idx);
      const manualDoc = (await docsOf()).filter((x) => x && x.manual === true && x.name === 'e2e手建一篇')[0];
      check('manual 篇落进台账且带 manual 旗（Doc.Manual 的唯一生产者就是这一路）', !!manualDoc,
        JSON.stringify((await docsOf()).map((x) => ({ n: x.name, m: x.manual }))));
      const bA7 = await kb();
      check('docCount +1（另起了一篇）', Number(bA7.docCount) === Number(bA6.docCount) + 1, '前 ' + bA6.docCount + ' 后 ' + bA7.docCount);
      const P6b = await countPoints();
      check('manual 篇那一块真进了向量库（点数 +1）', P6b === P6 + 1, '前 ' + P6 + ' 后 ' + P6b);
      const CM = await chunksOf(manualDoc.id);
      check('manual 篇那块的 tags 也读得回来（手建篇一样走 payload）', CM.total === 1 && eqArr((CM.list[0] || {}).tags, ['手建']), JSON.stringify(CM.list));

      // ── 7. manual 免剪枝：再灌一枚源文件触发整目录重扫，手建篇必须连块一起活下来
      const r7 = await postUpload({ name: CH_NAME, sourcePath: CH_CHUNKS, serverUrl: '' },
        [{ name: 'kb-ch-src2.md', data: '# 源篇二\n\n重扫触发用，校验码 9402。\n' }]);
      check('再灌一枚源文件回 200（这一次扫描会 prune 掉「台账有、盘上没有」的篇）', !!chOk(r7), r7.status + ' :: ' + chMsg(r7));
      const manualAfter = (await docsOf()).filter((x) => x && x.id === manualDoc.id)[0];
      check('重扫后手建篇仍在台账（manual 免剪枝——否则用户刚加的那块会被下次扫描静默抹掉）',
        !!manualAfter && manualAfter.manual === true, JSON.stringify((await docsOf()).map((x) => ({ n: x.name, m: x.manual }))));
      const CM2 = await chunksOf(manualDoc.id);
      check('手建篇那块也还在向量库（免剪枝不只是留台账行，连块一起留）', CM2.total === 1 && (CM2.list[0] || {}).text === MANUAL, JSON.stringify(CM2));

      // ── 8. 参数/归属闸（接线掉了的几种形状都在 handler 报死；越界块序号在核心层是 Unavailable→400 不是 500）
      const g1 = await req('POST', API + CH, { kbId, docId, text: '   ' });
      check('空正文追加 → 400 且点名那一格', g1.status === 400 && chMsg(g1).indexOf('新增文档块要填正文') >= 0, g1.status + ' :: ' + chMsg(g1));
      const g2 = await req('POST', API + CH, { kbId, text: '没有归属的一篇' });
      check('既不挑篇也不给新标题 → 400「指定归属的文档」（绝不拿一枚野 docId 往下写）', g2.status === 400 && chMsg(g2).indexOf('指定归属的文档') >= 0, g2.status + ' :: ' + chMsg(g2));
      const g3 = await req('PUT', API + CH, { kbId, docId, text: EDIT });
      check('编辑不给 idx → 400「块序号 idx」', g3.status === 400 && chMsg(g3).indexOf('块序号 idx') >= 0, g3.status + ' :: ' + chMsg(g3));
      const g4 = await req('PUT', API + CH, { kbId, docId, idx: -1, text: EDIT });
      check('编辑 idx 为负 → 400「非负整数」', g4.status === 400 && chMsg(g4).indexOf('非负整数') >= 0, g4.status + ' :: ' + chMsg(g4));
      const g5 = await req('DELETE', API + CH, { kbId, docId, idxs: [] });
      check('删块空清单 → 400「块序号列表 idxs」（把「接线掉了」读成「用户什么都没选」会盖住真因）', g5.status === 400 && chMsg(g5).indexOf('块序号列表 idxs') >= 0, g5.status + ' :: ' + chMsg(g5));
      const g6 = await req('PUT', API + CH, { kbId, docId: 'doc-typo-不存在', idx: 0, text: EDIT });
      check('编辑台账里点名不到的一篇 → 404「台账里没有这一篇」', g6.status === 404 && chMsg(g6).indexOf('台账里没有这一篇') >= 0, g6.status + ' :: ' + chMsg(g6));
      const g7 = await req('PUT', API + CH, { kbId, docId, idx: 9999, text: EDIT });
      check('编辑一篇里越界的块序号 → 400（核心层判「这篇没有第 N 块」，Unavailable→400 而非 500）', g7.status === 400, g7.status + ' :: ' + chMsg(g7));
    } else {
      // ───────────────────────── ready：真引擎 + 真 Qdrant + 真 HTTP 链路
      const g = await knowledgeNode();
      check('出厂 knowledge-qa 画布恰有一个 knowledge 节点', g.count === 1, '实得 ' + g.count);
      check('画布共 4 个节点（start→knowledge→model→end）', g.all.length === 4, '实得 ' + g.all.length);
      if (!g.kn) throw new Error('无 knowledge 节点');

      await setWorkConfig(g.kn.id, {
        kbName: 'e2e手册', kbRootPath: CORPUS, topK: 1, minScore: 0.01, queryFrom: 'task'
      });
      const back = await knowledgeNode();
      const wc = (back.kn && back.kn.workConfig) || {};
      // 旋钮必须读得回来：写进去读不回＝面板那格是摆设（本仓对假旋钮的既定口径）。
      check('workConfig 回读带得上 kbRootPath', String(wc.kbRootPath || '').replace(/[\\/]/g, '/').length > 0, JSON.stringify(wc));
      check('workConfig 回读 topK=1（写 1 读 5 ＝旋钮没接线上）', Number(wc.topK) === 1, JSON.stringify(wc));

      check('开跑前本机 Qdrant 在应答（/readyz 200）', await readyQdrant(), QDRANT + '/readyz');

      // ── 1. 正例：真入库 + 真召回 + 真注入
      const rid = await runTask(QUERY);
      check('第一次运行任务起来了', !!rid);
      const d1 = await waitSettled(rid, 180000);   // 首跑含模型加载 + 真入库，给足预算
      const k1 = runOf(d1, 'knowledge');
      const m1 = runOf(d1, 'model');
      check('整轮跑完判 done', (d1 && d1.status) === 'done', (d1 && d1.status) || '');
      check('知识节点状态 done', !!k1 && k1.status === 'done', k1 ? (k1.status + ' ' + k1.errorMsg) : '无 nodeRun');
      const out1 = (k1 && k1.output) || '';
      // 抬头文案的出处是 nodes/knowledge.go 的 knowledgeHeadline：「检索「…」→ 命中 N 条，注入 M 条」。
      check('知识节点输出里有命中条数', /命中\s*\d+\s*条/.test(out1), out1);
      check('知识节点输出点名了命中的那一篇', out1.indexOf('zephyr.md') >= 0, out1);
      check('知识节点输出带出 7143（命中的确实是紫鸢号那块）', out1.indexOf(ZEPHYR) >= 0, out1);
      check('首跑输出写明「本轮索引」（懒索引真的动过手）', out1.indexOf('本轮索引') >= 0, out1);
      // 地址那一行是这颗节点唯一的「连到哪台」读数：旋钮留空时必须报出生效地址、并说清它来自全机默认。
      // 只查「出现了这个地址」不够——节点填过同样出现它，所以两句一起查，缺一即红。
      check('抬头报出生效地址（就是本套件用的那台 Qdrant）', out1.indexOf('向量库 ' + QDRANT) >= 0, out1);
      check('抬头同时说明这地址来自全机默认（节点那格是空的）',
        out1.indexOf('全机默认') >= 0 && out1.indexOf('节点填写') < 0, out1);
      check('model 节点跑成功（链路走到了作答）', !!m1 && m1.status === 'done', m1 ? m1.status : '无 nodeRun');

      const lines = dumpLines();
      check('假模型确实被叫过一次', lines.length >= 1, 'dump 行数 ' + lines.length);
      const t1 = lastDumpText(lines);
      check('模型请求里出现 7143（检索块真的注入了，不是只在节点输出里自说自话）',
        t1.indexOf(ZEPHYR) >= 0, t1.slice(0, 600));
      // 这一条原本查的是 `[#1]`，结果 E03（把注入块的编号词汇换成 `[1]`）杀不掉它：
      // 出厂提示词里那句「在該句句末标注其编号（如 [#1]）」自己就带着 `[#1]`，
      // 于是断言被**提示词的示例**满足了，而不是被拼装出来的资料块。改查整句抬头
      // 「[#1] 来源：」——那个形状只有 nodes/knowledge.go:196 的拼装会产出（截断时来源行照写，见 :208）。
      check('注入块抬头「[#1] 来源：」进了模型请求（编号词汇由拼装产出，不是提示词示例）',
        t1.indexOf('[#1] 来源：') >= 0, t1.slice(0, 600));
      check('topK=1 时模型请求不带另一篇的数字 8290（过滤器按 kb_id 收窄、不是全库倒出）',
        t1.indexOf(ORION) < 0, '混进了猎户座那块');
      check('模型请求不带干扰篇的 5501', t1.indexOf(HATTER) < 0, '混进了茶会那块');

      // ── 2. 幂等：第二次同问不该再走一遍全量入库（懒索引只在台账没 ok 时跑）
      const rid2 = await runTask(QUERY);
      const d2 = await waitSettled(rid2, 120000);
      const k2 = runOf(d2, 'knowledge');
      const out2 = (k2 && k2.output) || '';
      check('第二次运行知识节点仍 done', !!k2 && k2.status === 'done', k2 ? k2.status : '无 nodeRun');
      // 懒索引的口径是「台账 ready 且向量就在这台」才跳过（knowledgeEnsureIndexed）。第二次如果重灌，
      // 它自己的输出里就会出现「本轮索引」那句——所以拿**本轮**输出判，不用猜上轮。
      check('第二次不再重新入库（本轮输出里没有「本轮索引」那句）',
        out2.indexOf('本轮索引') < 0, out2);
      const t2 = lastDumpText(dumpLines());
      check('第二次模型请求照旧带 7143（幂等没有把召回一起抹掉）', t2.indexOf(ZEPHYR) >= 0, t2.slice(0, 400));

      // ── 3. 点数与台账一致：库里点数 == 语料块数，且抬头报的篇数与盘上文件数同源
      const n1 = await countPoints();
      check('集合点数正好等于 3 块（重复入库没有翻倍）', n1 === 3, 'count=' + n1);
      check('台账账面写着 3 篇（节点输出的篇数取自台账，不是随手写的字面）',
        out2.indexOf('3 篇') >= 0, out2);

      // ── 4. 零召回不是错误（A3 的正常结果，绝不能变成 fatal，也不能继续瞎答）
      //
      // 这一格刻意**不靠**「问一句离题话就一定 0 条」：EmbeddingGemma 的相似度地板很高
      // （A3 实测命中分数 0.63~0.88，不相关的一对也能爬到 0.3 以上），拿 0.01 的阈值去赌
      // 「零召回」会得到一条随机绿的断言。改成把 minScore 顶到 0.95 强制命中为空——
      // 判的是 hits==0 那一支的行为（不报死、且把那句提示递给模型），与靠哪句话让它为空无关。
      await setWorkConfig(g.kn.id, {
        kbName: 'e2e手册', kbRootPath: CORPUS, topK: 1, minScore: 0.95, queryFrom: 'task'
      });
      const before4 = dumpLines().length;
      const rid3 = await runTask(OFF_TOPIC);
      const d3 = await waitSettled(rid3, 120000);
      const k3 = runOf(d3, 'knowledge');
      check('零召回那一轮知识节点仍是 done（召回为空不是错误）', !!k3 && k3.status === 'done',
        k3 ? (k3.status + ' ' + k3.errorMsg) : '无 nodeRun');
      const out3 = (k3 && k3.output) || '';
      check('零召回那一轮输出了「未召回到」那句', out3.indexOf('未召回到') >= 0, out3);
      check('零召回那一轮也照样把那句提示递给模型（不许静默继续）',
        lastDumpText(dumpLines()).indexOf('未召回到') >= 0, '模型侧看不到这句话');
      check('零召回轮次确实新增了一次模型调用', dumpLines().length > before4, before4);

      // ── 5. 两格留空走缺省：这一格只有真机能证
      //
      // 单元用例（nodes/knowledge_recall_test.go）里那份 WorkspaceRoot 是夹具直接递进 Config 的，
      // 于是「装配点漏递」（app/impl.go 那句 kbConf.WorkspaceRoot = config.Workspace()）在单测面上
      // 永远绿。而漏递的症状不是崩，是缺省整条失效：节点报「连工作目录都推不出来」，
      // 用户照面板那句去手工填目录，永远不知道真正没接上的是装配。
      // 判点取推导落点：必须在**这一张服务**的数据根工作区之下——落回进程 cwd 或空串都会红。
      await setWorkConfig(g.kn.id, { topK: 1, minScore: 0.01, queryFrom: 'task' });
      const defBack = await knowledgeNode();
      const defWc = (defBack.kn && defBack.kn.workConfig) || {};
      check('两格不发键时落库的 workConfig 里就没有这两枚键（留空＝走缺省，不是存了一个空串）',
        defWc.kbRootPath === undefined && defWc.kbName === undefined, JSON.stringify(defWc));
      const rid4 = await runTask(QUERY);
      const d4 = await waitSettled(rid4, 120000);
      const k4 = runOf(d4, 'knowledge');
      const out4 = (k4 && k4.output) || '';
      check('两格留空那一轮知识节点判 done（缺省链补上了这两格，而不是报「推不出工作目录」）',
        !!k4 && k4.status === 'done', k4 ? (k4.status + ' ' + (k4.errorMsg || '')) : '无 nodeRun');
      // 抬头那半句「知识库「<库名>」：」抄的就是推出来的库名，而缺省库名＝那份目录本身，
      // 所以同一格同时证两件事：目录推到数据根工作区之下，且库名跟着它走（不是复用一把固定词，
      // 那样两张画布会共用一条台账、后灌那次剪掉先灌的文档）。
      // 取「工作区下的那**一段**」而不是整条路径：落点必须是 <workspace>/<这个员工>，
      // 停在 workspace 根（tail 推空）或更深一层都该红——前缀比对放行这两种，段数比对才拦得住。
      const derived = String((out4.match(/知识库「([^」]*)」/) || [])[1] || '').replace(/[\\/]+/g, '/');
      const wsPrefix = String(WORKSPACE).replace(/[\\/]/g, '/').replace(/\/+$/, '') + '/';
      const tail = derived.indexOf(wsPrefix) === 0 ? derived.slice(wsPrefix.length) : '';
      check('缺省库名就是那份目录，且它落在被测服务的工作区之下（装配点真的递了数据根）',
        !!WORKSPACE && !!derived && derived.indexOf(wsPrefix) === 0, derived || out4.slice(0, 300));
      check('推导落点是工作区的直接子目录一段（不是工作区根本身，也没多套一层）',
        tail !== '' && tail.indexOf('/') < 0, 'tail=' + tail + ' :: ' + derived);
      // 缺省那份目录是空的（语料夹具在另一条路上），所以这一轮必须走「零召回」那一支而不是报死：
      // 它把「缺省生效」与「空资料库不是错误」两件事钉在同一轮里。
      check('缺省那一轮按零篇空库走到 done（抬头写着 0 篇，且没把空库当错误）',
        out4.indexOf('0 篇') >= 0, out4.slice(0, 300));
    }
  } catch (e) {
    fail++;
    console.log('FAIL 套件异常 :: ' + (e && e.message ? e.message : e));
  }
  console.log('SUMMARY pass=' + pass + ' fail=' + fail);
  rc = fail > 0 ? 1 : 0;
  process.exit(rc);
})();
