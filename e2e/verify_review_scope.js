/**
 * 验证「评审范围收敛」：员工只回一句 hello（纯对话、无任何文件产物），
 * 但工作目录里塞满了无关老文件（含明显缺陷的 legacy 代码）时，
 * 评审员不应遍历目录、不应被无关文件误判 FAIL。
 *
 * 关键断言（物理证据）：
 *   S1  纯对话任务评审周期正常结束（GREET 剧本下终态 approved）
 *   S2  reviewer_runs.tool_specs_json === "[]" 或空
 *       （PolicyNone 生效：评审员零文件工具，物理上无法 list_dir / read_file / grep）
 *   S3  评审员私审消息里不含 list_dir 调用痕迹、未提及 legacy/copied 文件
 *   S4  评审确实执行（含 VERDICT: 的私审消息 > 0）—— 排除「压根没评审所以不泄露」的假通过
 *
 * 【架构迁移 2026-08-31】原实现依赖已删除的独立工作室：
 *   - POST /api/ai/studios + /api/ai/studios/:id/reviewers  → 评审员直接挂员工
 *     POST /api/ai/workers/:workerId/reviewers
 *   - POST /api/ai/studios/:id/trigger（手动触发）→ **已不需要**：评审嵌在 agent loop 里，
 *     员工任务完成由 postDrain → ReviewAfterTask → runReviewCycle 自动拉起
 *   - GET /api/ai/studios/:id/committee → GET /api/ai/workers/:workerId/committee
 *   - gate: 'all-pass' → **已废除**（需求 11.3），全 PASS 即 approved
 *   - maxRevisions 由工作室级下放为每个评审员各自持有
 *   - reviewer_runs.studio_id 仍需反查：工作室实体内部还在用，
 *     故 SQL 走 `studio_id IN (SELECT id FROM studios WHERE executor_worker_id=?)`
 *
 * 前置：
 *   1) 假模型端点（默认 18993）已运行，且按 model 给剧本：
 *      env PORT=18993 'REVIEW_SCRIPT_scope-reviewer=GREET' node e2e/fake_llm_server.js
 *      （model 名含 "reviewer" 才会走评审剧本；变量名带连字符必须用 env 'K=V' 形式）
 *   2) 服务在 18173 运行，rootDir 指向干净临时库
 *
 * 用法：node e2e/verify_review_scope.js    （或用一键脚本 bash e2e/run_review_scope.sh）
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18173';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18993';
const DB = process.env.DB || 'D:/tmp/review_scope/worker.db';
const WDIR = process.env.WDIR || 'D:/tmp/review_scope/wd';
const { execFileSync } = require('child_process');
const PY = process.env.PY || 'F:/Program/anaconda3/python.exe';
const DBQ = require('path').join(__dirname, 'dbq.py');
const fs = require('fs');

function sql(query) {
  const out = execFileSync(PY, [DBQ, DB, query], { encoding: 'utf8', maxBuffer: 16 << 20 });
  return out.trim() ? JSON.parse(out) : [];
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) {}
  // 【坑】本项目所有 /api 响应都是 {ok, data} 信封。这里必须解包 data，
  // 且 ok===false 也要当失败（业务错误可能仍返回 HTTP 200）。
  // 不解包的话 `js.cycle` 恒为 undefined —— 表现为「评审周期一直等不到终态」的假超时。
  if (!res.ok || (json && json.ok === false)) {
    const msg = json && json.message ? json.message : text.slice(0, 300);
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + msg);
  }
  return json && json.data !== undefined ? json.data : json;
}
async function waitFor(fn, timeoutMs, label) {
  const t0 = Date.now();
  while (Date.now() - t0 < timeoutMs) {
    const r = await fn();
    if (r) return r;
    await sleep(500);
  }
  throw new Error('等待超时：' + label);
}

function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  return ok;
}

// 失败 / 异常时打印假模型录制的调试磁带路径，便于用 trace_replay 离线回放定位。
async function printCassetteHint() {
  try {
    const c = await fetch(FAKE + '/__cassette').then((r) => r.json()).catch(() => null);
    if (c && c.enabled && c.cassette) {
      console.error('  调试磁带: ' + c.cassette);
      console.error('  回放:     node e2e/lib/trace_replay.js --summary ' + c.cassette);
    }
  } catch (e) { /* 假模型未就绪时忽略 */ }
}
async function failExit(bad) {
  console.log('\n=== 存在未通过: ' + bad + ' ===');
  await printCassetteHint();
  process.exit(1);
}

(async () => {
  console.log('=== 评审范围收敛验证（纯对话 hello + 目录含无关老文件）===');
  console.log('BASE=' + BASE + '  FAKE=' + FAKE + '  DB=' + DB + '  WDIR=' + WDIR);

  // 连通性自检（假模型按 model 分别取剧本，这里统一走一个端口）
  if (!await fetch(FAKE + '/v1/models').then((r) => r.ok).catch(() => false)) {
    console.error('假模型端点未就绪: ' + FAKE); process.exit(1);
  }
  await fetch(FAKE + '/__reset');

  // 1) 在工作目录塞一堆「无关老文件」（模拟用户说的老项目/别人拷贝的文件，含明显「缺陷」）
  fs.mkdirSync(WDIR, { recursive: true });
  fs.writeFileSync(WDIR + '/legacy_main.go',
    'package main\nfunc main(){ var p *int; println(*p) }\n');
  fs.writeFileSync(WDIR + '/copied_from_others.go',
    'package main\nfunc init(){ panic("forgotten debug") }\n');
  fs.writeFileSync(WDIR + '/README.md', '# 别人的 README\n这是历史项目，与本次对话无关。\n');

  // 2) 创建员工（workingDir 指向含无关文件的目录）+ 直接挂评审员（不再建工作室）
  const wc = {
    provider: 'openai', model: 'scope-worker', baseUrl: FAKE + '/v1',
    apiKey: 'k', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, maxRetries: 0,
  };
  const rc = {
    provider: 'openai', model: 'scope-reviewer', baseUrl: FAKE + '/v1',
    apiKey: 'k', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, maxRetries: 0,
  };
  const w = await api('POST', '/api/ai/workers', {
    name: 'scope员工', role: 'assistant', mode: 'agent', workingDir: WDIR,
    systemPrompt: '你是员工。', modelConfig: wc,
  });
  const r = await api('POST', '/api/ai/workers/' + w.id + '/reviewers', {
    name: '委员', role: '评审', systemPrompt: '你是评审委员。', modelConfig: rc, enabled: true,
  });
  console.log('  worker=' + w.id + '  reviewer=' + r.id);

  // 3) 发「hello」—— 纯对话，不写任何文件。评审由 agent loop 自动拉起，无需手动 trigger。
  await api('POST', '/api/ai/workers/' + w.id + '/chat/stream', { text: 'hello' });

  // 4) 等评审周期终态（approved / exhausted / errored）
  const cyc = await waitFor(async () => {
    const js = (await api('GET', '/api/ai/workers/' + w.id + '/committee')) || {};
    const c = js.cycle;
    if (c && (c.status === 'approved' || c.status === 'exhausted' || c.status === 'errored')) return c;
    return null;
  }, 120000, '评审周期终态');

  rec('S1', '纯对话任务评审周期正常结束（终态 approved）',
    cyc.status === 'approved', 'status=' + cyc.status);

  // 5) 物理证据：reviewer_runs 的工具规格应为空数组（PolicyNone，无文件工具）
  //    【schema 迁移 2026-08-31】工作室已合并进员工模块，reviewer_runs 直接带 worker_id，
  //    不再经 studios.executor_worker_id 反查（studios 表已移除）。
  const runs = sql(
    "SELECT id, tool_specs_json FROM reviewer_runs WHERE worker_id='" + w.id + "'"
  );
  const specsOk = runs.length > 0 && runs.every((x) => {
    const s = String(x.tool_specs_json || '').trim();
    return s === '[]' || s === '';
  });
  rec('S2', '纯对话 task → reviewer 工具规格为空（PolicyNone，物理上无法遍历目录）',
    specsOk, 'runs=' + runs.length + (runs[0] ? ' tool_specs_json=' + runs[0].tool_specs_json : ''));

  // 6) 反向证据：reviewer 私审消息里不应出现「翻看目录/读无关文件」的痕迹
  //    【schema 迁移 2026-08-31】reviewer_runs 直接带 worker_id（studios 表已移除）。
  const revMsgRows = sql(
    "SELECT m.content FROM reviewer_messages m JOIN reviewer_runs rr ON m.run_id=rr.id " +
    "WHERE rr.worker_id='" + w.id + "'"
  );
  const leaked = revMsgRows.filter((x) => /list_dir|已创建 legacy|legacy_main|copied_from_others/.test(String(x.content || '')));
  rec('S3', '评审员私审流未翻看无关老文件（无 list_dir 调用、未读 legacy/copied 文件）',
    leaked.length === 0, leaked.length ? JSON.stringify(leaked.slice(0, 2)) : '0 条泄露');

  // 7) 评审员确实跑了（reviewer_messages 有 VERDICT 产出）—— 防「压根没评审」的假通过
  const withVerdict = revMsgRows.filter((x) => String(x.content || '').includes('VERDICT:')).length;
  rec('S4', '评审确实执行（含 VERDICT 的私审消息 > 0）', withVerdict > 0, '含 VERDICT 消息=' + withVerdict);

  const bad = [
    cyc.status !== 'approved' && 'S1',
    !specsOk && 'S2',
    leaked.length && 'S3',
    !(withVerdict > 0) && 'S4',
  ].filter(Boolean);
  if (bad.length) {
    await failExit(bad.join(','));
  }
  console.log('\n=== 全部通过（4/4）===');
  console.log('REVIEW_SCOPE_OK');
  process.exit(0);
})().catch(async (e) => {
  console.error('验证异常: ' + e.message);
  await printCassetteHint();
  process.exit(1);
});
