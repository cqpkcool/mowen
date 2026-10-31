// 断言：workers.user_memory 这一栏**真的进了发出去的模型请求**，并且四层继承链在运行期按口径生效。
//
// 为什么 Go 侧那一堆测试还不够、必须有这一层（docs/memory-system-optimization-plan.md 阶段3 最后一条）：
//   user_memory_test.go 直接调 buildMemoryMessages，喂的是自己构造的 cfg.ConfigService 与 *Worker 结构体；
//   worker_user_memory_crud_test.go 验的是「存得进去、读得出来」。两条链各自成立，中间那段却没有读者：
//     HTTP 请求体 → CRUD → worker 行 → resolveContextConfig(merged) → resolveUserMemory → 真 provider 请求。
//   本套件跑的就是这整段：真进程、真 SQLite、真磁盘配置文件、真 OpenAI 兼容序列化，
//   判据从**假模型那一侧**回读（它到底收到了什么），不看界面像不像、也不看我们自己的日志。
//
// 断言清单（每条只杀一个靶子，配对处已在注释里写明）：
//   PRE*  前置：默认开、配置写入成功、四轮对话真的到了假模型（没有这些，后面全是在空集合上判真）
//   UM1   员工自有值进了请求，且**不是**全局默认那份（worker 压过全局这一层只能在运行期分得开）
//   UM2   块的位置（有系统提示那一支）：下标 1、角色 system、conv[0] 仍是那份系统提示词、锚点块在其后
//   UM3   空值员工拿到的是全局默认（继承链④→②真的走通）
//   UM11  块的位置（没有系统提示那一支）：块落在下标 0，用户消息排在它之后
//         —— 本套件实机跑出来的第一条真缺陷：注入点原先写死索引 1，那一支会排成 [user, 记忆, 锚点]
//   UM4   员工级开关关掉 → 该员工没有块，而同批次另一员工仍有（成对判，防「整轮都没块」冒充通过）
//   UM5   全局开关关掉 → 没有块；恢复 → 又出现（关与开各一条，缺后者则「常量假开」也能蒙过前者）
//   UM6   块不写回会话历史：GET /messages 的原文里不含块首（注入是投影，不是落库）
//   UM7   同一会话第二轮仍有该块，且内容与第一轮逐字相同（常驻，不是只有首轮）
//   UM8   保存即生效：PUT 换一个值，下一轮请求里是新值、旧值消失
//   UM9   超出预算的长文本：块体量 ≤ 1500 token 且尾部留可见省略标记、原文前缀仍在（宁可半截不要整块消失）
//   UM10 全局默认清空后：继承者不再有块，而自有值员工不受影响（两个来源彼此独立，空值不留空占位块）
//
// 为什么不需要浏览器：这一层承诺的是「服务端发出去的那份请求」，DOM 上看不见它；
// 前端那一侧（界面值与继承文案一致）由 static_user_memory_contract_test.go 的跨语言围栏守。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_FAKE_URL;
const results = [];

function check(name, ok, detail) {
  return H.check(results, name, ok, detail);
}

async function req(method, url, body, timeoutMs) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs || 60000);
  try {
    const r = await fetch(url, {
      method,
      signal: ctrl.signal,
      headers: body ? { 'Content-Type': 'application/json' } : undefined,
      body: body ? JSON.stringify(body) : undefined
    });
    const text = await r.text();
    let json = null;
    try { json = JSON.parse(text); } catch (e) { /* 交给调用方看 status + 原文 */ }
    return { status: r.status, json, raw: text };
  } finally {
    clearTimeout(timer);
  }
}

async function fakeReqs() {
  const r = await req('GET', FAKE + '/__log', null, 10000);
  return (r.json && r.json.reqs) || [];
}

// cfgValues GET /api/ai/config 的回包是 c.Ok(AllConfig()) —— 外面那层信封是 {code,data}，
// AllConfig 自己才是 {values,schema}。少剥一层就得到 undefined，于是「默认是开」那条
// 会在一个空对象上判假（判据红得莫名其妙，实际是读错了深度）。
async function cfgValues() {
  const r = await req('GET', BASE + '/api/ai/config');
  const d = (r.json && r.json.data) || {};
  return d.values || {};
}

// 按「这一轮的用户原文」认领属于它的模型调用，不按全局序号：本套件同时驱动四个员工，
// 序号会把不同员工的调用串成一条错误的对应关系（与 fake_llm_queue.js 同一坑）。
function reqsWithTag(all, tag) {
  return all.filter(x => String(x.lastUser || '').indexOf(tag) >= 0);
}

// estTokens 是 Go 侧 EstimateTokens 的**独立复刻**（ASCII 0.25/字、CJK 1.0/字、其余 0.5/字，向下取整）。
// 刻意不读产品代码里的常量：拿被测实现当尺子，实现自己算错时这条判据永远量不出来。
function isCJKish(c) {
  return (c >= 0x3000 && c <= 0x9fff) || (c >= 0xac00 && c <= 0xd7af) ||
    (c >= 0x3040 && c <= 0x30ff) || (c >= 0xff00 && c <= 0xffef);
}
function estTokens(s) {
  let t = 0;
  for (const ch of String(s || '')) {
    const c = ch.codePointAt(0);
    if (c < 0x80) t += 0.25;
    else if (isCJKish(c)) t += 1.0;
    else t += 0.5;
  }
  return Math.floor(t);
}

const USER_HEAD = '[用户记忆';
const TRIM_MARK = '…[其余内容因预算省略]';
const BLOCK_BUDGET = 1500;

async function chat(wid, text) {
  return req('POST', BASE + '/api/ai/workers/' + encodeURIComponent(wid) + '/chat', { message: text }, 180000);
}

// createWorker 走与 harness 里 e2e_create_worker 同一份模型配置（baseUrl 指向本套件的假模型），
// 差别只有这两栏：userMemory 是本套件的靶子，systemPrompt 决定注入位置该落在下标 1 还是 0
// （有系统提示 → 块紧随其后；没有系统提示 → 块就是第 0 条，见 UM2/UM11 那两条）。
async function createWorker(name, userMemory, config, systemPrompt) {
  const body = {
    name,
    role: 'assistant',
    modelConfig: {
      provider: 'openai', model: 'fake-1', baseUrl: FAKE + '/v1', apiKey: 'sk-test',
      thinking: false, maxRetries: 0, timeoutMs: 120000, temperature: 0.7
    }
  };
  if (userMemory !== undefined) body.userMemory = userMemory;
  if (systemPrompt !== undefined) body.systemPrompt = systemPrompt;
  if (config) body.config = config;
  const r = await req('POST', BASE + '/api/ai/workers', body);
  const d = r.json && r.json.data;
  return { id: d && d.id, status: r.status, raw: r.raw.slice(0, 200), echoed: d && d.userMemory };
}

(async () => {
  if (!BASE || !FAKE) {
    console.log('[e2e] 用法：MOWEN_E2E_BASE / MOWEN_FAKE_URL 必须给');
    process.exitCode = 2;
    return;
  }

  const R = 'u' + Date.now().toString(36) + Math.floor(Math.random() * 1e4);
  const GLOBAL = 'G-DEFAULT-' + R + '：所有回答先给结论，再给理由。';
  const A_OWN = 'A-OWN-' + R + '：改代码之前必须先跑相关测试。';
  const A_NEW = 'A-NEW-' + R + '：接口签名一变就要同步改文档。';
  const C_OWN = 'C-OFF-' + R + '：只在 main 分支提交。';
  const LONG = 'E-LONG-' + R + '：' + '长约定'.repeat(600) + ' E-LONG-TAIL-MUST-NOT-SHOW';

  // ── 前置：默认值 + 写入 + 建员工 ──────────────────────────────────
  const v0 = await cfgValues();
  check('PRE1 用户记忆注入开关默认就是开（values.contextUserMemoryEnabled=true）',
    v0.contextUserMemoryEnabled === true, JSON.stringify({ got: v0.contextUserMemoryEnabled }));

  const putG = await req('PUT', BASE + '/api/ai/config', { workerDefaults: { userMemory: GLOBAL } });
  const backG = (await cfgValues()).workerDefaults || {};
  check('PRE2 全局默认用户记忆写入并读回（workerDefaults.userMemory）',
    putG.status < 400 && backG.userMemory === GLOBAL, JSON.stringify({ status: putG.status, got: backG.userMemory }));

  // A 带系统提示（注入该落在下标 1）、B 不带（该落在下标 0）—— 两种形状各覆盖一次，见 UM2/UM11。
  const WA = await createWorker('e2e-um-a-' + R, A_OWN, null, '你是 e2e 助理，回答要短。');
  const WB = await createWorker('e2e-um-b-' + R, undefined);
  const WC = await createWorker('e2e-um-c-' + R, C_OWN, { contextUserMemoryEnabled: false });
  const WE = await createWorker('e2e-um-e-' + R, LONG);
  const allWid = [WA, WB, WC, WE].every(w => w.id);
  check('PRE3 四个员工创建成功（A 自有值 / B 继承 / C 员工级关 / E 超长）', allWid,
    JSON.stringify({ a: WA.status, b: WB.status, c: WC.status, e: WE.status, raw: WA.raw }));
  if (!allWid) { await H.finish(results, null, 2); return; }

  // ── 第一轮：四个员工各一次 ────────────────────────────────────────
  const rounds = [
    { tag: '#R1#', wid: WA.id, key: 'A' },
    { tag: '#R2#', wid: WB.id, key: 'B' },
    { tag: '#R3#', wid: WC.id, key: 'C' },
    { tag: '#R4#', wid: WE.id, key: 'E' }
  ];
  const httpBad = [];
  for (const r of rounds) {
    const res = await chat(r.wid, r.tag + ' 请只回一句确认，不要调用工具。');
    if (res.status !== 200) httpBad.push(r.key + ':' + res.status + ':' + res.raw.slice(0, 120));
  }
  let log = await fakeReqs();
  check('PRE4 四轮同步对话全部 200，且假模型确实各收到一次（后续判据的样本非空）',
    httpBad.length === 0 && rounds.every(r => reqsWithTag(log, r.tag).length >= 1),
    JSON.stringify({ bad: httpBad, got: rounds.map(r => ({ k: r.key, n: reqsWithTag(log, r.tag).length })) }));
  if (httpBad.length > 0 || rounds.some(r => reqsWithTag(log, r.tag).length === 0)) {
    console.log('  前置未通过：请求没到假模型，跳过逐条比对（原因见上面 PRE*）');
    await H.finish(results, null, 2);
    return;
  }

  const one = key => {
    const r = rounds.find(x => x.key === key);
    return reqsWithTag(log, r.tag)[0];
  };
  const memOf = q => (q.blocks || []).filter(b => b.kind === 'user');

  const qa = one('A'), qb = one('B'), qc = one('C'), qe = one('E');

  // ── UM1 自有值进了请求，且压过全局默认 ─────────────────────────────
  const ma = memOf(qa);
  check('UM1 A 的请求里恰好一块用户记忆，含自有原文、不含全局默认原文',
    ma.length === 1 && ma[0].content.indexOf(A_OWN) >= 0 && ma[0].content.indexOf(GLOBAL) < 0,
    JSON.stringify({ count: ma.length, body: ma[0] && ma[0].content.slice(0, 160) }));

  // ── UM2 位置与角色（有系统提示那一支） ─────────────────────────────
  const ancA = (qa.blocks || []).filter(b => b.kind === 'anchor');
  check('UM2 有系统提示时：块在下标 1、角色 system，第 0 条还是那份系统提示词，锚点块排在其后',
    !!ma[0] && ma[0].i === 1 && ma[0].role === 'system' && qa.first.role === 'system' &&
      qa.first.head.indexOf(USER_HEAD) !== 0 && qa.first.head === '你是 e2e 助理，回答要短。' &&
      ancA.length === 1 && ancA[0].i > ma[0].i,
    JSON.stringify({ i: ma[0] && ma[0].i, role: ma[0] && ma[0].role, first: qa.first, anc: ancA[0] && ancA[0].i, roles: qa.roles }));

  // ── UM3 继承 ──────────────────────────────────────────────────────
  const mb = memOf(qb);
  check('UM3 未填该栏的员工，请求里排的是全局默认那份原文（继承真的走通）',
    mb.length === 1 && mb[0].content.indexOf(GLOBAL) >= 0 && mb[0].content.indexOf(A_OWN) < 0,
    JSON.stringify({ count: mb.length, body: mb[0] && mb[0].content.slice(0, 160) }));

  // ── UM11 没有系统提示那一支（B 没填 systemPrompt） ──────────────────
  // 这一条抓的是本套件跑出来的第一个真缺陷：注入点原先写死「索引 1」，而本轮没有系统提示时
  // 索引 0 就是用户消息 —— 于是请求形状是 [user, 用户记忆, 长期记忆]，模型先读到提问、
  // 再读到「必须遵守的设定」。判据成对给：块必须在最前，且用户消息必须排在块之后。
  check('UM11 本轮没有系统提示时，块落在下标 0（用户消息排在它之后，不是之前）',
    mb.length === 1 && mb[0].i === 0 && mb[0].role === 'system' &&
      qb.roles.indexOf('user') > 0 && qb.first.role === 'system',
    JSON.stringify({ i: mb[0] && mb[0].i, roles: qb.roles, first: qb.first }));

  // ── UM4 员工级开关（成对判） ───────────────────────────────────────
  check('UM4 员工级关掉后 C 没有该块，而同一批次的 A 仍有（关掉的是这一栏，不是整轮注入）',
    memOf(qc).length === 0 && memOf(qa).length === 1,
    JSON.stringify({ c: memOf(qc).length, a: memOf(qa).length, cKinds: (qc.blocks || []).map(b => b.kind) }));

  // ── UM9 超长截断（用 E 那一轮，样本已在手上） ──────────────────────
  const me = memOf(qe);
  const eBody = me[0] ? me[0].content : '';
  check('UM9 超长用户记忆被裁到预算内、尾部留可见省略标记、前缀仍在（半截胜过整块消失）',
    me.length === 1 && estTokens(eBody) <= BLOCK_BUDGET && eBody.indexOf(TRIM_MARK) >= 0 &&
      eBody.indexOf('E-LONG-' + R) >= 0 && eBody.indexOf('E-LONG-TAIL-MUST-NOT-SHOW') < 0,
    JSON.stringify({ tokens: estTokens(eBody), chars: eBody.length, head: eBody.slice(0, 60), tail: eBody.slice(-40) }));

  // ── UM6 不写回历史 ────────────────────────────────────────────────
  // 两半必须一起判：只判「历史里没有块」会在端点返回空数组时长绿（空集合上什么都判得真），
  // 所以先要求第一轮那句原文（#R1#）确实在历史里 —— 历史真的有内容，这条否定判据才有牙。
  const hist = await req('GET', BASE + '/api/ai/workers/' + encodeURIComponent(WA.id) + '/messages');
  check('UM6 会话历史里有本轮原文、却没有这块（注入是「本轮投影」，不落库）',
    hist.status < 400 && hist.raw.indexOf('#R1#') >= 0 && hist.raw.indexOf(USER_HEAD) < 0,
    JSON.stringify({ status: hist.status, hasRound: hist.raw.indexOf('#R1#'), hit: hist.raw.indexOf(USER_HEAD), len: hist.raw.length, raw: hist.raw.slice(0, 220) }));

  // ── UM7 第二轮仍在，且逐字相同 ────────────────────────────────────
  const c7 = await chat(WA.id, '#R5# 第二轮，同一个会话。');
  log = await fakeReqs();
  const q5 = reqsWithTag(log, '#R5#')[0];
  const m5 = q5 ? memOf(q5) : [];
  check('UM7 同会话第二轮仍有该块且与第一轮逐字相同（常驻注入，不是只喂首轮）',
    c7.status === 200 && m5.length === 1 && !!q5 && q5.nMsgs > qa.nMsgs && m5[0].content === ma[0].content,
    JSON.stringify({ status: c7.status, count: m5.length, n1: qa.nMsgs, n2: q5 && q5.nMsgs, same: m5[0] && m5[0].content === ma[0].content }));

  // ── UM8 保存即生效（PUT 换新值 → 下一轮是新值、旧值消失） ──────────
  const put8 = await req('PUT', BASE + '/api/ai/workers/' + encodeURIComponent(WA.id), { userMemory: A_NEW });
  await chat(WA.id, '#R6# 换了设定之后再问一次。');
  log = await fakeReqs();
  const q6 = reqsWithTag(log, '#R6#')[0];
  const m6 = q6 ? memOf(q6) : [];
  check('UM8 PUT 之后的那一轮排的是新值、旧值不再出现（写缓存确实被失效了）',
    put8.status < 400 && m6.length === 1 && m6[0].content.indexOf(A_NEW) >= 0 && m6[0].content.indexOf(A_OWN) < 0,
    JSON.stringify({ put: put8.status, count: m6.length, body: m6[0] && m6[0].content.slice(0, 140) }));

  // ── UM5 全局开关：关 → 无，恢复 → 有 ──────────────────────────────
  const off = await req('PUT', BASE + '/api/ai/config', { contextUserMemoryEnabled: false });
  await chat(WA.id, '#R7# 开关关掉后再问一次。');
  log = await fakeReqs();
  const q7 = reqsWithTag(log, '#R7#')[0];
  const m7 = q7 ? memOf(q7) : [];
  check('UM5a 全局关掉后请求里没有用户记忆块（这一栏退回纯备注）',
    off.status < 400 && !!q7 && m7.length === 0,
    JSON.stringify({ put: off.status, count: m7.length, kinds: q7 && (q7.blocks || []).map(b => b.kind) }));

  const on = await req('PUT', BASE + '/api/ai/config', { contextUserMemoryEnabled: true });
  await chat(WA.id, '#R8# 开关恢复后再问一次。');
  log = await fakeReqs();
  const q8 = reqsWithTag(log, '#R8#')[0];
  const m8 = q8 ? memOf(q8) : [];
  check('UM5b 恢复开关后块又回来，内容仍是自有值（UM5a 不是「常量假开」蒙过去的）',
    on.status < 400 && m8.length === 1 && m8[0].content.indexOf(A_NEW) >= 0,
    JSON.stringify({ put: on.status, count: m8.length, body: m8[0] && m8[0].content.slice(0, 120) }));

  // ── UM10 清空全局默认：继承者失去，自有值不受影响 ──────────────────
  const clear = await req('PUT', BASE + '/api/ai/config', { workerDefaults: { userMemory: '' } });
  await chat(WB.id, '#R9# 全局默认清空后再问一次。');
  await chat(WA.id, '#R10# 全局默认清空后问有自有值的员工。');
  log = await fakeReqs();
  const q9 = reqsWithTag(log, '#R9#')[0];
  const q10 = reqsWithTag(log, '#R10#')[0];
  check('UM10 全局默认清空后：继承者不再有块，自有值员工照旧（两个来源彼此独立，空值不留空占位块）',
    clear.status < 400 && q9 && q10 && memOf(q9).length === 0 &&
      memOf(q10).length === 1 && memOf(q10)[0].content.indexOf(A_NEW) >= 0,
    JSON.stringify({ clear: clear.status, inherit: q9 && memOf(q9).length, own: q10 && memOf(q10).length }));

  // 块序（用户记忆 → 长期记忆 → 召回记忆）不再只是打印：UM2 钉了「锚点块排在记忆块之后」，
  // UM11 钉了「没有系统提示时记忆块自己就是第 0 条」。两支合起来才把绝对位置钉住 ——
  // 只比相对顺序的判据对「整叠块被挪到历史之后」是瞎的（Go 侧 TestUserMemoryPosition 就是这样）。
  console.log('     块序观测 A：' + JSON.stringify((qa.blocks || []).map(b => b.kind + '@' + b.i)) +
    ' / B：' + JSON.stringify((qb.blocks || []).map(b => b.kind + '@' + b.i)));

  await H.finish(results, null);
})().catch(e => {
  console.log('  FAIL  脚本异常：' + (e && e.stack ? e.stack : e));
  results.push({ name: '脚本异常退出', pass: false, detail: String((e && e.message) || e) });
  return H.finish(results, null, 1);
});
