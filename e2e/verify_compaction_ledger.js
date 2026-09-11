// 验证：上下文压缩后，防失忆注入块（[历史摘要] / [原始需求] / [工作台账]）确实进入模型上下文。
//
// 这是 docs/agentloop-compaction-analysis.md §7.2 的集成验证，对应事故根因：
// 「压缩 → 丢掉『我已创建 X 文件』→ 模型从头重建整个交付物」。
// 断言的是**压缩器产物本身**，不是 UI，因此直接打后端 HTTP + 读调试日志，无需 Playwright。
//
// 用法：node verify_compaction_ledger.js <workerId>
// 环境变量：MOWEN_E2E_BASE（服务基址）· MOWEN_E2E_DEBUG（调试日志目录）
const fs = require('fs');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8399';
const DEBUG_DIR = process.env.MOWEN_E2E_DEBUG || '';
const WID = process.argv[2];
const SID = 'e2ecompact' + Date.now();
const ARTIFACT = 'compaction-ledger-artifact.md';

let pass = 0;
let fail = 0;
function check(name, ok, detail) {
  if (ok) {
    pass++;
    console.log('PASS ' + name);
  } else {
    fail++;
    console.log('FAIL ' + name + (detail ? ' :: ' + detail : ''));
  }
}

async function post(url, obj) {
  const r = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(obj)
  });
  const t = await r.text();
  try {
    return { status: r.status, json: JSON.parse(t), raw: t };
  } catch (e) {
    return { status: r.status, json: null, raw: t };
  }
}
async function get(url) {
  const r = await fetch(url);
  const t = await r.text();
  try {
    return JSON.parse(t);
  } catch (e) {
    return null;
  }
}

// readCompactEvents 从调试日志（JSONL）里挑出 context_compact 事件。
function readCompactEvents() {
  if (!DEBUG_DIR || !fs.existsSync(DEBUG_DIR)) return [];
  const out = [];
  for (const f of fs.readdirSync(DEBUG_DIR)) {
    if (!f.endsWith('.log')) continue;
    const full = path.join(DEBUG_DIR, f);
    for (const line of fs.readFileSync(full, 'utf8').split('\n')) {
      if (!line.trim()) continue;
      try {
        const o = JSON.parse(line);
        if (o.type === 'context_compact' || o.type === 'context_compact_skipped') out.push(o);
      } catch (e) {
        /* 半行忽略 */
      }
    }
  }
  return out;
}

(async () => {
  if (!WID) {
    console.log('FAIL 缺少 workerId 参数');
    process.exit(2);
  }

  // ── 1. 建 worker：把压缩预算压到极小，强制触发压缩
  // 说明：合成场景的上下文总量只有千级 token，而 [原始需求] 块会原样复制用户消息、
  // 摘要本身也有几百 token —— 固定开销占比远高于真实长任务。
  // 若沿用默认 0.8 收缩护栏，会被判「没压够」而放弃（该护栏由单测覆盖），
  // 因此这里显式放宽到 0.99，只验证「压完后留下了什么」。
  const cfg = {
    contextTokenBudget: 400, // 阈值 = 400 × 0.85 = 340
    contextCompactMinCompactableTokens: 100, // 默认 5000，合成场景达不到
    contextCompactMaxReductionRatio: 0.99,
    contextCompactMinNewTokens: 0, // 本次只按预算触发，不用周期门槛
    contextCompactEvery: 0
  };
  const wres = await fetch(BASE + '/api/ai/workers/' + WID, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ config: cfg })
  });
  check('worker 覆盖配置写入成功', wres.status < 400, 'HTTP ' + wres.status);

  // ── 2. 跑一轮同步对话：第 1 轮建文件，第 2 轮收尾
  const userText =
    '请创建一个交付物文件 ' + ARTIFACT + '，完成后汇报。' + '这是用于撑起上下文的补充说明文字。'.repeat(4);
  // 不预设 sessionId：服务端要求会话已存在，传新建的 id 会 404（会话不存在）。
  // 调试日志按 <sessionId>.log 落盘，验证脚本整目录扫描，无需提前知道 id。
  const chat = await post(BASE + '/api/ai/workers/' + WID + '/chat', { message: userText });
  check('同步对话返回 200', chat.status === 200, 'HTTP ' + chat.status + ' ' + chat.raw.slice(0, 200));

  // ── 3. 压缩是否真的发生
  const evs = readCompactEvents();
  const done = evs.filter(e => e.type === 'context_compact');
  const skipped = evs.filter(e => e.type === 'context_compact_skipped');
  if (done.length) {
    console.log(
      '     压缩事件：' +
        JSON.stringify({
          reason: done[0].reason,
          before: done[0].before,
          after: done[0].after,
          estBefore: done[0].estTokensBefore,
          estAfter: done[0].estTokensAfter,
          ledgerFiles: done[0].ledgerFiles,
          userQueriesKept: done[0].userQueriesKept,
          summaryChars: done[0].summaryChars
        })
    );
  }
  if (skipped.length) {
    console.log('     被护栏放弃：' + JSON.stringify(skipped.map(s => s.reason)));
  }
  check('至少发生 1 次压缩', done.length >= 1, 'done=' + done.length + ' skipped=' + skipped.length);

  // ── 4. 假模型侧：压缩后的请求里必须带着防失忆块
  const log = await get(process.env.MOWEN_FAKE_URL + '/__log');
  const main = (log && log.main) || [];
  check('假模型收到 ≥2 次主请求', main.length >= 2, 'main=' + main.length);
  check('摘要器确实被调用（走 fullReplace 摘要路径）', (log && log.summaryCalls) >= 1, 'summaryCalls=' + (log && log.summaryCalls));

  const last = main[main.length - 1];
  if (last) {
    console.log('     最后一次主请求：nMsgs=' + last.nMsgs + ' chars=' + last.chars + ' roles=' + last.roles);
    console.log('     markers=' + JSON.stringify(last.markers));
  }
  check('压缩后上下文含 [历史摘要]', !!(last && last.markers.summary), last && JSON.stringify(last.markers));
  check('压缩后上下文含 [原始需求]', !!(last && last.markers.queries), last && JSON.stringify(last.markers));
  check('压缩后上下文含 [工作台账]', !!(last && last.markers.ledger), last && JSON.stringify(last.markers));

  // 红线：压缩后必须仍有一条 role=user。
  // 历史事故：压缩产出「仅剩 system」的上下文 → OpenAI 兼容端直接
  // HTTP 400 "No user query found in messages." → 节点 error → 整轮判死。
  check(
    '压缩后仍存在 role=user（防 400 No user query）',
    !!(last && String(last.roles || '').split(',').indexOf('user') >= 0),
    last && last.roles
  );

  // ── 5. 台账里记的就是本轮建的这个文件（不是空台账 / 不是别的东西）
  check('台账包含本轮产出文件', !!(last && last.artifactSeen), last && JSON.stringify(last.markers));

  // ── 6. 未重复重建：write_file 只应被调用 1 次
  // 台账只是「提醒」，真正的验收是模型没再整份重写一次。
  const writeCalls = ((log && log.emitted) || []).filter(x => x === 'write_file').length;
  check('write_file 未被重复调用（整轮 ≤1 次）', writeCalls <= 1, 'writeCalls=' + writeCalls);

  console.log('\n[e2e] PASS=' + pass + ' FAIL=' + fail);
  process.exit(fail === 0 ? 0 : 1);
})().catch(e => {
  console.log('FAIL 异常：' + (e && e.message));
  process.exit(2);
});
