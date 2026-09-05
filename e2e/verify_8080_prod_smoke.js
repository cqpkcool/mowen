/**
 * ⚠️ DEPRECATED（2026-08-31） —— 已随「工作室合并进员工模块」失效，现在跑必然失败，勿直接运行。
 *
 * 失效原因：
 *   - 依赖已删除的工作室 UI 标记 `#btnCreateReviewTeam`（index.html 已移除）
 *   - 面向 8080 生产实例做只读冒烟，该实例的静态资源未必含最新 bundle（go:embed）
 *
 * 死 UI 守卫的正确写法见 e2e/merge_smoke.js 的 S5：断言 #modalStudios / #chatStudioName /
 * .studio-only-head / #btnCreateReviewTeam 均**不存在**；不要再去点它们。
 * 也不要依赖生产实例，改用临时库 + 指定端口（其它 run_*.sh 都是这个套路）。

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
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const PORT = process.env.MERGE_PORT || '8080';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = ms => new Promise(r => setTimeout(r, ms));

// 只读生产冒烟：选第一个员工 → 展开委员会面板 → 断言合并后 UI 真实可用（不创建/不删除任何数据）
(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' } });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push(t); } });
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  const out = {};
  out.workerCount = await page.$$eval('#workerList .wx-item', els => els.length);
  out.studiosTabRemoved = await page.evaluate(() => !document.getElementById('tsStudiosBtn'));

  // 选第一个员工
  await page.click('#workerList .wx-item:first-child');
  await sleep(900);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(500);

  out.committee = await page.evaluate(() => {
    const wb = document.querySelector('.workbench');
    const sec = document.querySelector('.dock-acc-section[data-acc="committee"]');
    const view = document.querySelector('#committeeView');
    const create = document.getElementById('btnCreateReviewTeam');
    const ed = document.querySelector('.cm-edit-studio');
    const del = document.querySelector('.cm-del-studio');
    const vis = el => el ? (getComputedStyle(el).display !== 'none' && el.offsetWidth > 0) : false;
    return {
      hasReviewTeam: wb ? wb.classList.contains('has-review-team') : null,
      committeeVisible: sec ? getComputedStyle(sec).display !== 'none' : null,
      viewText: view ? view.textContent.trim().slice(0, 50) : null,
      createBtnVisible: create ? vis(create) : false,
      editBtnVisible: ed ? vis(ed) : false,
      delBtnVisible: del ? vis(del) : false,
    };
  });

  await shot(page, 'verify_8080_prod');
  out.jsErrors = errors;
  console.log('PROD_RESULT=' + JSON.stringify(out, null, 2));
  await browser.close();

  const ok = out.studiosTabRemoved && out.workerCount >= 1 &&
    out.committee.committeeVisible === true &&
    (out.committee.createBtnVisible || out.committee.editBtnVisible) &&
    out.committee.delBtnVisible === out.committee.editBtnVisible && // 编辑/删除成对出现（有工作室才有）
    errors.length === 0;
  console.log(ok ? 'PROD_SMOKE_OK' : 'PROD_SMOKE_FAIL');
  process.exit(ok ? 0 : 2);
})().catch(e => { console.error('PROD_SMOKE_ERR', e); process.exit(1); });
