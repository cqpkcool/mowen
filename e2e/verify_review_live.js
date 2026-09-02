/**
 * ⚠️ DEPRECATED（2026-08-31） —— 已随「工作室合并进员工模块」失效，现在跑必然失败，勿直接运行。
 *
 * 失效原因：
 *   - 依赖 `POST /api/ai/studios/:id/trigger` 手动开审（评审已改为 agent loop 内自动拉起）
 *   - 依赖 `/api/ai/studios/:id/reviewer-runs`（现为员工维度端点）
 *
 * 本用例验的「所有评审员都拿到有效裁决、不再出现 Decision=error」已被
 * e2e/run_review_infra_error.sh（调用失败红线）+ e2e/run_serial_review.sh（20 PASS）覆盖。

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
// verify_review_live.js
// 真实评审闭环 e2e：用真实 LLM 端点驱动「员工完成任务 -> 引擎钩子自动开审 -> 7 评审员并行裁决」，
// 断言所有评审员都拿到有效裁决（pass/fail/revise_request），不再出现 Decision="error"（代理 404 的根因）。
//
// 稳健做法：
//   1) 给执行员工建会话并 chat/stream 入队（调度器建真实 task，完成后 OnWorkerTaskDone 自动开审）
//   2) 从 tasks 表取本会话刚建的 taskId（规避 reviewer_runs 在重叠 cycle 下 session 串号的 bookkeeping 噪声）
//   3) 轮询 /api/ai/studios/:id/reviewer-runs（结构 {ok,data:{runs,decisions}}），按 taskId 精确筛本任务的裁决
//   4) 断言 7 个启用评审员全部返回非 error 裁决
//
// 注意：若本工作室存在其它活跃评审（revising 后台修订等），会抢占同一 LLM 端点导致变慢，属既有闭环保留行为，非本脚本范畴。

const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const WORKER = 'w-mtd7p9vy10b8846';          // 数据分析助手（studio 执行员工）
const STUDIO = 'st-mtd7un7c3rd3956d';        // 前端开发工作室
const SQLITE = 'F:/Program/anaconda3/Library/bin/sqlite3.exe';
const DB = process.env.DB || 'D:/tmp/mowen_real_smoke2/worker.db';

const sleep = (ms) => new Promise(r => setTimeout(r, ms));

async function jget(path) {
  const r = await fetch(BASE + path, { headers: { 'Accept': 'application/json' } });
  const t = await r.text();
  if (!r.ok) throw new Error(`GET ${path} -> ${r.status}: ${t.slice(0,200)}`);
  return JSON.parse(t);
}
async function jpost(path, body) {
  const r = await fetch(BASE + path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : '{}',
  });
  const t = await r.text();
  if (!r.ok) return { _status: r.status, _raw: t };
  try { return { _status: r.status, ...JSON.parse(t) }; } catch { return { _status: r.status, _raw: t }; }
}
function dbQuery(sql) {
  const { execSync } = require('child_process');
  return execSync(`"${SQLITE}" "${DB}" "${sql}"`, { encoding: 'utf8' }).trim();
}

(async () => {
  console.log('[1] 创建会话 ...');
  const sres = await jpost(`/api/ai/workers/${WORKER}/sessions`, {});
  const sid = sres.data && sres.data.id;
  if (!sid) throw new Error('会话创建失败: ' + JSON.stringify(sres));
  console.log('    会话 =', sid);

  console.log('[2] chat/stream 入队（调度器建真实 task，完成后自动开审）...');
  const sub = await jpost(`/api/ai/workers/${WORKER}/chat/stream`, {
    sessionId: sid,
    message: '用一句话介绍你自己，并给出一个 1 到 5 的随机数。',
  });
  console.log('    submit =', JSON.stringify(sub.data || sub));

  // 取本会话刚建的 taskId（调度器入队后很快落库）
  let taskId = '';
  for (let i = 0; i < 20 && !taskId; i++) {
    await sleep(1000);
    try {
      const rows = dbQuery(`SELECT id FROM tasks WHERE session_id='${sid}' ORDER BY created_at DESC LIMIT 1;`);
      taskId = (rows.split('\n')[0] || '').trim();
    } catch {}
    if (i % 5 === 4 && !taskId) console.log(`    ... 等待 task 落库 ${i+1}s`);
  }
  if (!taskId) {
    // 同步 chat 不会建 task：造占位 taskId 仅用于驱动评审（仍验证代理修复）
    taskId = 'task-fallback-' + Date.now();
    console.log('    无 task 行，使用占位 taskId =', taskId);
  }
  console.log('    taskId =', taskId);

  // 轮询本 task 的裁决，直到 7 个评审员全部出裁决或出错
  let decisions = [], runs = [];
  const MAX = 150; // 150 * 3s = 450s，覆盖 LLM 端点争用导致的变慢
  for (let i = 0; i < MAX; i++) {
    await sleep(3000);
    try {
      const v = await jget(`/api/ai/studios/${STUDIO}/reviewer-runs`);
      const d = v.data || {};
      decisions = (d.decisions || []).filter(x => x.taskId === taskId);
      runs = (d.runs || []).filter(r => r.taskId === taskId);
      const errN = decisions.filter(x => x.decision === 'error').length;
      if (i % 5 === 4 || decisions.length >= 7)
        console.log(`[3] 第 ${i+1} 轮：跑次=${runs.length} 裁决=${decisions.length} error=${errN}`);
      if (decisions.length >= 7) break;
      if (errN > 0 && decisions.length >= 7) break;
    } catch (e) { console.log('    poll err:', e.message); }
  }

  // 兜底：若仍未开审（例如自动钩子未触发），手动触发一次（400=已在审则忽略）
  if (decisions.length === 0) {
    console.log('[4] 未见任何裁决，ManualTrigger 兜底 ...');
    const tr = await jpost(`/api/ai/studios/${STUDIO}/trigger`, { taskId, sessionId: sid, workerId: WORKER });
    console.log('    ManualTrigger ->', tr._status, tr._raw ? tr._raw.slice(0,80) : 'ok');
    for (let i = 0; i < MAX; i++) {
      await sleep(3000);
      try {
        const v = await jget(`/api/ai/studios/${STUDIO}/reviewer-runs`);
        const d = v.data || {};
        decisions = (d.decisions || []).filter(x => x.taskId === taskId);
        if (decisions.length >= 7) break;
      } catch {}
    }
  }

  // 汇总断言
  console.log('\n========== 评审闭环断言 ==========');
  const v = await jget(`/api/ai/studios/${STUDIO}/reviewer-runs`);
  const d = v.data || {};
  const myDecisions = (d.decisions || []).filter(x => x.taskId === taskId);
  let passN = 0, failN = 0, errN = 0, otherN = 0;
  const table = [];
  for (const x of myDecisions) {
    const k = x.decision;
    if (k === 'pass') passN++; else if (k === 'fail') failN++;
    else if (k === 'error') errN++; else otherN++;
    table.push(`${x.reviewerId}\t-> ${k}\t(score=${x.score})`);
  }
  console.log('本任务评审员裁决：');
  table.forEach(t => console.log('  ' + t));
  console.log(`\n汇总：pass=${passN} fail=${failN} error=${errN} 其它=${otherN} 总=${myDecisions.length}`);

  const ok = errN === 0 && myDecisions.length >= 7;
  if (ok) {
    console.log('\n✅ 评审闭环 e2e 通过：7 个评审员全部返回有效裁决，无 error（代理 404 根因已消除）。');
    process.exit(0);
  } else {
    console.log('\n❌ 评审闭环 e2e 未通过：');
    if (errN > 0) console.log('   - 存在 error 裁决（评审员模型调用失败，可能仍是代理 404）');
    if (myDecisions.length < 7) console.log(`   - 仅 ${myDecisions.length}/7 个评审员出裁决（可能评审未完成或超时）`);
    process.exit(1);
  }
})().catch(e => { console.error('FATAL', e); process.exit(2); });
