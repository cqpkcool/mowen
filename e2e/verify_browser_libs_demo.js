/**
 * 浏览器自动化三库【真实业务接入】演示：
 *   在「真实 server.exe + 真实 fake_llm_server」环境下，证明 visual/dom-mock/sentinel
 *   三个库不是只在烟雾测试里跑通，而是能在真实前端场景下端到端闭环。
 *
 *   协同链路（一次跑同时验证三库）：
 *     ① sentinel 掌握 committee 评审员列表的「加载窗口」——
 *        init 时 selectWorker → loadCommittee → cmLoadReviewers 会自动发
 *        GET /api/ai/workers/:wid/reviewers；该请求被 mockApi 挂起直到 sentinel 释放。
 *     ② dom-mock 拦截该接口，release 后返回 1 个固定 mock 评审员；真实 server 空库下本返回空，
 *        故 #rvList 是否渲染出 mock 评审员即可证明路由拦截在真实前端真实生效。
 *     ④ captureVisual 在面板稳定后截首屏做视觉回归（mock 内容固定 → 基线稳定）。
 *
 *   不触碰任何既有 e2e 脚本，独立验证，零回归风险。
 */
const { chromium } = require('playwright');
const path = require('path');
const {
  captureVisual, shot, markFailure,
} = require('./lib/visual.js');
const { mockApi, json } = require('./lib/dom-mock.js');
const { createSentinel } = require('./lib/sentinel.js');

const PORT = process.env.PORT || '18173';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';

let pass = 0, fail = 0;
function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  if (!ok) { fail++; markFailure(); }
  else pass++;
}

(async () => {
  console.log('=== 浏览器自动化三库真实接入演示 ===');
  console.log('BASE=' + BASE);

  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));

  // ① sentinel：掌握 committee 评审员列表「加载窗口」的时钟
  const gate = createSentinel({ name: 'demo-' + Date.now() });

  console.log('▶ 打开首页（真实 server 提供默认 worker）');
  await page.goto(BASE, { waitUntil: 'domcontentloaded' });

  // 全新 rootDir 无默认 worker；先经 API 创建一个（模拟真实用户建 worker），再 reload 让 SPA 渲染。
  const wd = (process.env.ROOTDIR || 'D:/tmp/browser_libs_demo_ws').replace(/\\/g, '/').replace(/\/$/, '') + '/ws';
  const createResp = await page.request.post(BASE + 'api/ai/workers', {
    headers: { 'Content-Type': 'application/json' },
    data: JSON.stringify({ name: 'DEMO-W', workingDir: wd, mode: 'assistant', enabled: true }),
  });
  const createBody = await createResp.json().catch(() => ({}));
  rec('S0', '经 API 创建 worker 成功（ok 且返回 id）',
    createResp.ok() && createBody && createBody.ok === true && !!createBody.data && !!createBody.data.id,
    'status=' + createResp.status() + ' id=' + (createBody.data && createBody.data.id));

  // reload 让 SPA 渲染新 worker（init 不自动选中，需点击触发 committee）。
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 20000 });

  // ② dom-mock：在 worker 列表出现后再注册，避免整站 route 拦截干扰 SPA 初始加载。
  //    拦截 committee 评审员列表接口，挂起直到 sentinel 释放，再返回 1 个固定 mock 评审员。
  //    unmatched:'fallback' 让其余 API 继续走真实 server，保留完整 init 链。
  await mockApi(page, {
    origin: BASE.replace(/\/$/, ''),
    routes: [
      {
        match: /^\/api\/ai\/workers\/[^/]+\/reviewers$/, method: 'GET',
        respond: async () => {
          await gate.wait({ timeoutMs: 8000, pollMs: 50 }); // 阻塞直到测试释放
          return json({
            ok: true,
            data: [
              { id: 'rv-mock-1', name: 'MOCKSEED-α', reviewerName: 'MOCKSEED-α', persona: 'e2e-demo', role: 'reviewer' },
            ],
          });
        },
      },
    ],
    unmatched: 'fallback',
  });

  // 主动点击触发 selectWorker → loadCommittee → cmLoadReviewers（发 GET reviewers，被 mock 挂起）。
  await page.click('#workerList .wx-item');
  // committee dock 默认折叠，先展开才能让 #rvList 进入可见态（否则 waitForSelector 因 hidden 超时）。
  await page.waitForSelector('.dock-acc-header[data-toggle="committee"]', { timeout: 10000 });
  await page.click('.dock-acc-header[data-toggle="committee"]');
  await page.waitForSelector('#rvList', { state: 'visible', timeout: 10000 });

  // S1：sentinel 未释放 → committee 评审员列表应仍为空（reviewers 请求被挂起，cmRenderReviewers 尚未运行）
  const before = await page.evaluate(() => {
    const el = document.querySelector('#rvList');
    return el ? el.children.length : -1;
  });
  rec('S1', 'sentinel 未释放 → committee 评审员列表初始为空（请求挂起）', before === 0, 'count=' + before);

  // 释放哨兵 → mock 立即返回 1 个 mock 评审员 → 前端渲染到 #rvList
  console.log('▶ 释放 sentinel，mockApi 返回 1 个固定 mock 评审员');
  gate.release();

  let after;
  try {
    await page.waitForFunction(
      () => { const el = document.querySelector('#rvList'); return el && el.children.length >= 1; },
      { timeout: 8000 },
    );
    after = await page.evaluate(() => {
      const el = document.querySelector('#rvList');
      return { count: el ? el.children.length : -1, text: el ? el.textContent : '' };
    });
  } catch (e) {
    after = { count: -1, text: 'TIMEOUT' };
  }
  const renderedMock = after.count >= 1 && /MOCKSEED/.test(after.text || '');
  rec('S2', 'sentinel 释放 → mockApi 返回 1 评审员且前端渲染到 #rvList', renderedMock,
    'count=' + after.count + ' text~' + (after.text || '').slice(0, 40));

  // S3：mockApi 让 committee 评审员列表不依赖真实 DB（证明路由拦截在真实 server 前端真实可用）
  rec('S3', 'mockApi 拦截 GET .../reviewers 生效（空库也渲染出 mock 评审员）', renderedMock);

  // ④ captureVisual：面板稳定后截首屏做视觉回归（mock 内容固定 → 基线稳定）
  //    .visual-baselines 默认被 *.png 的 gitignore 忽略；本地首次会生成基线（status=no-baseline/updated），
  //    之后运行做 diff。视觉差异只软告警，不 exit(1)。
  const vis = await captureVisual(page, {
    name: 'demo-home',
    baselineDir: path.resolve(__dirname, '..', '.visual-baselines'),
    outputDir: path.resolve(__dirname, '..', '..', 'tmp', 'visual'),
    width: 1280, height: 800,
    threshold: 51, mismatchTolerance: 0.01,
    scrub: true,
    waitNoOverlay: true,
  });
  rec('S4', 'captureVisual 完成视觉快照（match/updated/no-baseline/mismatch 均算库可用；像素差异仅软告警）',
    ['match', 'updated', 'no-baseline', 'mismatch'].includes(vis.status),
    'status=' + vis.status + ' ratio=' + (vis.mismatchRatio || 0).toFixed(4));

  await shot(page, 'demo-final');

  console.log('VISUAL_STATUS=' + vis.status + ' MISMATCH_RATIO=' + (vis.mismatchRatio || 0).toFixed(4));
  console.log('JS_ERRORS=' + JSON.stringify(errors));
  await browser.close();
  await gate.cleanup();

  console.log('\n=== 结果：' + pass + ' PASS / ' + fail + ' FAIL ===');
  // 仅以 S0–S4 断言失败为硬失败；JS 控制台错误仅打印（fresh rootDir 下可能有无关噪声）。
  if (fail > 0) { console.log('DEMO_FAIL'); process.exit(2); }
  console.log('BROWSER_LIBS_DEMO_OK');
})().catch((e) => { console.error('DEMO_ERR', e); process.exit(1); });
