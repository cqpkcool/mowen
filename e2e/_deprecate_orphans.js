/**
 * 一次性工具：给「工作室合并进员工模块」后失效的孤立 e2e 用例加上 DEPRECATED 头部告示。
 * 只做前置插入，不改任何逻辑；重复执行会跳过已带告示的文件。
 *
 * 用法：node e2e/_deprecate_orphans.js
 */
const fs = require('fs');
const path = require('path');

const MARK = '⚠️ DEPRECATED（2026-08-31）';

const COMMON = [
  '',
  ' * 迁移到现行架构需要改的端点（评审员一律挂员工，不再有独立工作室）：',
  ' *   评审员 CRUD：  GET/POST  /api/ai/workers/:workerId/reviewers',
  ' *                  PUT/DELETE /api/ai/workers/:workerId/reviewers/:rid',
  ' *                  POST       /api/ai/workers/:workerId/reviewers/:rid/toggle',
  ' *   周期视图：      GET       /api/ai/workers/:workerId/committee',
  ' *   跑次明细：      GET       /api/ai/workers/:workerId/reviewer-runs[/:runId]',
  ' *   studio_id 仍需反查（工作室实体内部还在用）：',
  ' *     studio_id IN (SELECT id FROM studios WHERE executor_worker_id=?)',
  ' *   评审**无需手动 trigger**：员工任务完成后由 postDrain → ReviewAfterTask 自动拉起。',
  ' *   假模型按 model 取剧本：REVIEW_SCRIPT_<model>=FP|F1P|P|FF|GREET|ERR',
  ' *      （model 名含 "reviewer" 才走评审剧本；变量名带连字符须用 env \'K=V\' 形式）',
  ' *   【api() 约定】必须解包 {ok,data} 信封且 ok===false 视为失败，',
  ' *     否则 `js.cycle` 恒 undefined，表现为「评审周期等不到终态」的假超时。',
  ' *',
  ' * 迁移完成后删掉本段告示，并补一个 e2e/run_<name>.sh 让它进回归电池。',
  ' * 已迁移好的范例：e2e/verify_review_scope.js + e2e/run_review_scope.sh',
  ' */',
  '',
].join('\n');

const ITEMS = [
  {
    file: 'verify_8080_prod_smoke.js',
    why: [
      ' *   - 依赖已删除的工作室 UI 标记 `#btnCreateReviewTeam`（index.html 已移除）',
      ' *   - 面向 8080 生产实例做只读冒烟，该实例的静态资源未必含最新 bundle（go:embed）',
      ' *',
      ' * 死 UI 守卫的正确写法见 e2e/merge_smoke.js 的 S5：断言 #modalStudios / #chatStudioName /',
      ' * .studio-only-head / #btnCreateReviewTeam 均**不存在**；不要再去点它们。',
      ' * 也不要依赖生产实例，改用临时库 + 指定端口（其它 run_*.sh 都是这个套路）。',
    ],
  },
  {
    // 【注意】verify_tasklist_labels.js 已于 2026-08-31 迁移完成（e2e/run_tasklist_labels.sh，7 PASS），
    // 故**不在**本列表内。本工具靠 MARK 做幂等，但「迁移=整文件重写」会把告示一并抹掉，
    // 若把它留在列表里，下次跑本工具会把已迁移的用例重新标记成过期 —— 已踩过一次。
    file: 'run_review_e2e.js',
    why: [
      ' *   - 依赖 `POST /api/ai/studios`（现 404）建工作室，以及',
      ' *     /api/ai/studios/:id/{reviewers,committee,reviewer-runs,cycles} 全系列端点',
      ' *   - 且本用例从未被任何 e2e/run_*.sh 调用（孤儿用例），失效后一直无人发现',
      ' *',
      ' * 各组断言的现行归属（均已覆盖，故不迁移而是直接废弃）：',
      ' *   A 组 反馈文案（简明结论/≤3 条/无模板抬头/无私审原文）→ verify_feedback_text.js（B1–B7）',
      ' *   C 组 循环终止与 maxRevisions 上限                → verify_serial_review.js（S/E/G/R 组）',
      ' *   D 组 私审数据不渗进员工会话/落库                 → verify_review_isolation.js（I1–I6）',
      ' *   M 组 跑次明细落库与脱敏                          → verify_run_detail_task.js（A1–A6）',
      ' *   CL 组 一键清空历史 —— 对应 UI（历史 tab）已随委员会面板改版删除，',
      ' *        DELETE /api/ai/workers/:workerId/{cycles,reviewer-runs} 仍注册但前端无调用，',
      ' *        属「已注册未调用」的遗留路由，见 build_tmp/audit_routes.js 的反向报告。',
    ],
  },
  {
    file: 'verify_reviewer_meta.js',
    why: [
      ' *   - 依赖 `POST /api/ai/studios`（现 404）与 `/api/ai/studios/:id/reviewers`',
      ' *   - 依赖 `/api/ai/studios/:id/committee`、`/api/ai/studios/:id/reviewer-runs/:runId`',
      ' *',
      ' * 本用例验的「评审员逐轮明细落库 + 明细接口脱敏」已被 e2e/verify_run_detail_task.js',
      ' * （run_run_detail_task.sh，7 PASS）覆盖，可直接参照该用例重写或直接弃用。',
    ],
  },
  {
    file: 'verify_review_live.js',
    why: [
      ' *   - 依赖 `POST /api/ai/studios/:id/trigger` 手动开审（评审已改为 agent loop 内自动拉起）',
      ' *   - 依赖 `/api/ai/studios/:id/reviewer-runs`（现为员工维度端点）',
      ' *',
      ' * 本用例验的「所有评审员都拿到有效裁决、不再出现 Decision=error」已被',
      ' * e2e/run_review_infra_error.sh（调用失败红线）+ e2e/run_serial_review.sh（20 PASS）覆盖。',
    ],
  },
  {
    file: 'orch_meta_browser.js',
    why: [
      ' *   - 依赖 `POST /api/ai/studios` 且传 `gate:\'all-pass\'`（端点 404，gate 也已废除）',
      ' *   - 前端流程走「选工作室 → 历史 tab」，而独立工作室 tab 与历史 tab 均已删除',
      ' *     （委员会面板现在无 tab，委员列表默认展开；明细入口是评审员卡片下的 .rv-records）',
      ' *   - maxRevisions 已由工作室级下放为每个评审员各自持有',
      ' *',
      ' * 需求 11.3 起无 gate：全 PASS → approved；任一评审员打到自己的 maxRevisions 仍 FAIL → exhausted。',
    ],
  },
];

let changed = 0;
for (const it of ITEMS) {
  const p = path.join(__dirname, it.file);
  if (!fs.existsSync(p)) { console.log('跳过（不存在）：' + it.file); continue; }
  const src = fs.readFileSync(p, 'utf8');
  if (src.includes(MARK)) { console.log('跳过（已带告示）：' + it.file); continue; }

  const banner = [
    '/**',
    ' * ' + MARK + ' —— 已随「工作室合并进员工模块」失效，现在跑必然失败，勿直接运行。',
    ' *',
    ' * 失效原因：',
    ...it.why,
    COMMON,
  ].join('\n');

  fs.writeFileSync(p, banner + src, 'utf8');
  console.log('已标记：' + it.file);
  changed++;
}
console.log('\n完成，本次标记 ' + changed + ' 个文件。');
