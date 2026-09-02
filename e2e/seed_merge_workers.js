// 为 merge_* 系列 e2e 准备种子数据（幂等，可重复执行）。
//
// 背景：服务端没有任何 seeding 逻辑，而 merge_lifecycle / merge_smoke / merge_studio_crud
// 三个脚本依赖固定员工名（员工X / 员工A-无团队 / 员工B-有团队），此前因数据集里没有
// 这些 worker 而无法执行。本脚本通过公开 API 把这三个员工建出来，并给「员工B-有团队」
// 绑定一个名为「工作室B」的评审团队。
//
// 用法: MERGE_PORT=18120 node e2e/seed_merge_workers.js
const PORT = process.env.MERGE_PORT || '18120';
const BASE = 'http://127.0.0.1:' + PORT;

async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const txt = await res.text();
  let json = null;
  try { json = JSON.parse(txt); } catch (e) { /* 非 JSON 响应保留原文 */ }
  return { status: res.status, json, txt };
}

async function ensureWorker(name, role) {
  const list = await api('GET', '/api/ai/workers');
  if (!list.json || !list.json.ok) throw new Error('列员工失败: ' + list.txt.slice(0, 200));
  const exist = (list.json.data || []).find(w => w.name === name);
  if (exist) return { id: exist.id, created: false };
  const r = await api('POST', '/api/ai/workers', {
    name,
    role: role || '执行员工',
    systemPrompt: '你是用于 e2e 验证的执行员工。',
    workingDir: process.env.SEED_WORKING_DIR || 'D:/tmp/mowen_seed',
    mode: 'assistant',
  });
  if (!r.json || !r.json.ok) throw new Error('创建员工 ' + name + ' 失败: ' + r.txt.slice(0, 200));
  return { id: r.json.data.id, created: true };
}

/**
 * 给员工播种评审员（幂等：已有则跳过）。
 * worker-studio 合并后，评审员直接归属员工， endpoint 为 /api/ai/workers/:workerId/reviewers。
 *
 * 默认**不播种** —— merge_smoke / merge_visibility 等脚本断言的是「委员空态」，
 * 凭空多出委员会让它们的断言失真。只有需要「委员卡片 + 审批记录」结构的场景
 * （如 verify_committee_records.js）才通过 SEED_REVIEWERS=1 显式打开。
 */
async function ensureReviewers(workerId) {
  const list = await api('GET', '/api/ai/workers/' + encodeURIComponent(workerId) + '/reviewers');
  const exist = (list.json && list.json.data) || [];
  if (exist.length) return { count: exist.length, created: false };
  const made = [];
  for (const [name, role] of [['委员甲', '最终用户'], ['委员乙', '质量验收人']]) {
    const r = await api('POST', '/api/ai/workers/' + encodeURIComponent(workerId) + '/reviewers', {
      name,
      role,
      systemPrompt: '你是用于 e2e 验证的评审委员，只读取与试用，不修改任何文件。',
      modelConfig: { provider: 'openai', model: 'e2e-reviewer', baseUrl: 'http://127.0.0.1:1/v1', apiKey: 'seed', temperature: 0.1, maxTokens: 1024 },
      enabled: true,
    });
    if (!r.json || !r.json.ok) throw new Error('创建评审员 ' + name + ' 失败: ' + r.txt.slice(0, 200));
    made.push(r.json.data.id);
  }
  return { count: made.length, created: true };
}

(async () => {
  const out = {};
  const x = await ensureWorker('员工X', '执行员工');
  const a = await ensureWorker('员工A-无团队', '执行员工');
  const b = await ensureWorker('员工B-有团队', '执行员工');
  out.workers = { 员工X: x, 员工A: a, 员工B: b };
  if (process.env.SEED_REVIEWERS === '1') {
    out.reviewersB = await ensureReviewers(b.id);
  }

  const finalList = await api('GET', '/api/ai/workers');
  out.workerCount = (finalList.json.data || []).length;
  console.log('SEED_RESULT=' + JSON.stringify(out, null, 2));
  const ok = out.workers.员工X.id && out.workers.员工A.id && out.workers.员工B.id;
  console.log(ok ? 'SEED_OK' : 'SEED_FAIL');
  process.exit(ok ? 0 : 1);
})().catch(e => { console.error('SEED_ERR', e.message); process.exit(1); });
