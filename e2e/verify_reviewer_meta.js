/**
 * ⚠️ DEPRECATED（2026-08-31） —— 已随「工作室合并进员工模块」失效，现在跑必然失败，勿直接运行。
 *
 * 失效原因：
 *   - 依赖 `POST /api/ai/studios`（现 404）与 `/api/ai/studios/:id/reviewers`
 *   - 依赖 `/api/ai/studios/:id/committee`、`/api/ai/studios/:id/reviewer-runs/:runId`
 *
 * 本用例验的「评审员逐轮明细落库 + 明细接口脱敏」已被 e2e/verify_run_detail_task.js
 * （run_run_detail_task.sh，7 PASS）覆盖，可直接参照该用例重写或直接弃用。

 * 迁移到现行架构需要改的端点（评审员一律挂员工，不再有独立工作室）：
 *   评审员 CRUD：  GET/POST  /api/ai/workers/:workerId/reviewers
 *                  PUT/DELETE /api/ai/workers/:workerId/reviewers/:rid
 *                  POST       /api/ai/workers/:workerId/reviewers/:rid/toggle
 *   周期视图：      GET       /api/ai/workers/:workerId/committee
 *   跑次明细：      GET       /api/ai/workers/:workerId/reviewer-runs[/:runId]
 *   studio_id 仍需反查（工作室实体内部还在用）：
 *     studio_id IN (SELECT id FROM studios WHERE executor_worker_id=?)
 *   评审**无需手动 trigger**：员工任务完成后由 postDrain → ReviewAfterTask 自动拉起。
 *   假模型按 model 取剧本：REVIEW_SCRIPT_<model>=FP|F1P|P|FF|GREET|ERR
 *      （model 名含 "reviewer" 才走评审剧本；变量名带连字符须用 env 'K=V' 形式）
 *   【api() 约定】必须解包 {ok,data} 信封且 ok===false 视为失败，
 *     否则 `js.cycle` 恒 undefined，表现为「评审周期等不到终态」的假超时。
 *
 * 迁移完成后删掉本段告示，并补一个 e2e/run_<name>.sh 让它进回归电池。
 * 已迁移好的范例：e2e/verify_review_scope.js + e2e/run_review_scope.sh
 */
/**
 * 聚焦验证：评审员逐轮明细落库三列 + 明细接口脱敏。
 *
 * 前置（由外层 Bash 启动）：
 *   1) 假模型端点在 18095 运行（REVIEW_SCRIPT=FP）
 *   2) 服务在 18131 运行，rootDir 指向干净临时库
 *
 * 验证点：
 *   M1  reviewer_runs.model_config_json / tool_specs_json / token_usage_json 三列真实写入（非空）
 *   M2  GET /reviewer-runs/:runId 返回的 modelConfig.apiKey 已脱敏（apiKeySet=true 且不等于原文）
 *   M3  明细含 tokenUsage（totalTokens>0）、messages（>0 条）、decision（含 decision 字段）
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18131';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18095';
const DB = process.env.DB || 'D:/tmp/mw_meta/worker.db';
const { execFileSync } = require('child_process');
const PY = process.env.PY || 'F:/Program/anaconda3/python.exe';
const DBQ = require('path').join(__dirname, 'dbq.py');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) { /* 非 JSON */ }
  if (!res.ok) {
    const msg = json && json.message ? json.message : text.slice(0, 200);
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + msg);
  }
  return json;
}
function sql(query) {
  const out = execFileSync(PY, [DBQ, DB, query], { encoding: 'utf8', maxBuffer: 1 << 24 });
  return out.trim() ? JSON.parse(out) : [];
}
async function waitFor(fn, timeoutMs, label) {
  const t0 = Date.now();
  let last = null;
  while (Date.now() - t0 < timeoutMs) {
    last = await fn();
    if (last) return last;
    await sleep(500);
  }
  throw new Error('等待超时（' + timeoutMs + 'ms）：' + label + '；最后一次 = ' + JSON.stringify(last));
}

const MC = { provider: 'openai', model: 'reviewer-model', baseUrl: FAKE + '/v1', apiKey: 'e2e-fake-key-1234567890', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, maxRetries: 0 };

(async () => {
  console.log('=== 评审员逐轮明细验证 ===');
  console.log('BASE=' + BASE + '  FAKE=' + FAKE + '  DB=' + DB);

  const w = (await api('POST', '/api/ai/workers', {
    name: 'meta员工', role: 'assistant', mode: 'agent',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: { ...MC, model: 'worker-model' },
  })).data;
  const st = (await api('POST', '/api/ai/studios', {
    name: 'meta工作室', executorWorkerId: w.id, gate: 'all-pass', maxRevisions: 3,
  })).data;
  await api('POST', '/api/ai/studios/' + st.id + '/reviewers', {
    name: '委员甲', role: '最终用户', systemPrompt: '你是评审委员，只读取与试用，不修改任何文件。',
    modelConfig: MC, enabled: true,
  });

  await api('POST', '/api/ai/workers/' + w.id + '/chat/stream', { text: '请实现一个命令行小工具，并写 README。' });

  const cyc = await waitFor(async () => {
    const js = (await api('GET', '/api/ai/studios/' + st.id + '/committee')).data || {};
    const c = js.cycle;
    if (c && c.status === 'approved') return c;
    return null;
  }, 150000, '评审周期达到 approved');
  console.log('✓ 评审周期 approved，round=' + cyc.round);

  // M1：三列真实写入
  const rows = sql("SELECT id, model_config_json, tool_specs_json, token_usage_json FROM reviewer_runs WHERE studio_id='" + st.id + "'");
  if (!rows.length) { console.error('✗ 无 reviewer_runs 行'); process.exit(1); }
  let m1 = true;
  rows.forEach((rw) => {
    const okMC = rw.model_config_json && rw.model_config_json !== '{}';
    const okTS = rw.tool_specs_json && rw.tool_specs_json !== '[]';
    const okTU = rw.token_usage_json && rw.token_usage_json !== '{}';
    console.log('  run ' + rw.id.slice(0, 8) + '  modelConfig=' + (okMC ? 'OK' : 'EMPTY') + '  toolSpecs=' + (okTS ? 'OK' : 'EMPTY') + '  tokenUsage=' + (okTU ? 'OK' : 'EMPTY'));
    if (!(okMC && okTS && okTU)) m1 = false;
  });
  console.log((m1 ? '✓' : '✗') + ' M1 三列真实写入');

  // M2 + M3：明细接口
  const runId = rows[0].id;
  const det = (await api('GET', '/api/ai/studios/' + st.id + '/reviewer-runs/' + runId)).data;
  const mc = det.run.modelConfig || {};
  const m2 = mc.apiKey !== 'e2e-fake-key-1234567890' && mc.apiKeySet === true;
  console.log((m2 ? '✓' : '✗') + ' M2 apiKey 脱敏：apiKey=' + mc.apiKey + ' apiKeySet=' + mc.apiKeySet + ' model=' + mc.model);
  const m3 = det.run.tokenUsage && det.run.tokenUsage.totalTokens > 0
    && Array.isArray(det.messages) && det.messages.length > 0
    && det.decision && !!det.decision.decision;
  console.log((m3 ? '✓' : '✗') + ' M3 明细完整：tokenUsage=' + JSON.stringify(det.run.tokenUsage) + ' messages=' + (det.messages || []).length + ' decision=' + (det.decision && det.decision.decision));
  // 额外：消息里应含评审员原始输出（VERDICT 原文），证明对话流真的落了
  const hasVerdict = (det.messages || []).some((m) => /VERDICT:/.test(String(m.content || '')));
  console.log((hasVerdict ? '✓' : '✗') + ' M4 消息流含评审员原始裁决（VERDICT）');

  const pass = m1 && m2 && m3 && hasVerdict;
  console.log('\n=== ' + (pass ? 'VERIFY_PASS' : 'VERIFY_FAIL') + ' ===');
  process.exit(pass ? 0 : 1);
})().catch((e) => { console.error('ERR ' + e.message); process.exit(2); });
