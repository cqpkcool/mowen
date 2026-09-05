// 验证 openReviewerRunModal 对 404 的处理（用户截图 bug 回归）：
//   - 创建员工 + 评审员（使委员会面板有评审员卡片）
//   - 向评审员卡片「审批记录」区块人为注入一条 stale 的 li（data-run=不存在的 rr-id）
//   - 点击该行：弹窗应显示「评审跑次不存在…」；stale 行应从 DOM 移除；toast 应提示已清理
//   - 回归原行为对比 200/非 404：弹窗应显示后端原始错误信息，不动 DOM
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const BASE = process.env.BASE || 'http://127.0.0.1:18161';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';

(async () => {
  const browser = await chromium.launch({
    executablePath: CHROME,
    headless: true,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  const fails = [], oks = [];
  const log = (c, m) => { (c ? oks : fails).push(m); console.log((c ? 'PASS ' : 'FAIL ') + m); };

  // ---- 1) 播种员工 + 评审员 ----
  async function api(method, path, body) {
    const r = await page.request.fetch(BASE + path, {
      method,
      headers: { 'Accept': 'application/json', 'Content-Type': 'application/json' },
      data: body ? JSON.stringify(body) : undefined,
    });
    const t = await r.text();
    let j; try { j = t ? JSON.parse(t) : null; } catch (_) { j = null; }
    return { status: r.status(), body: j };
  }

  const workerName = 'cm-stale-' + Date.now();
  const wk = await api('POST', '/api/ai/workers', {
    name: workerName,
    systemPrompt: 'you are a test worker',
    modelConfig: { provider: 'openai', model: 'gpt-4o-mini', baseUrl: 'http://127.0.0.1:1/v1', apiKey: 'k', temperature: 0.1, maxTokens: 512 },
  });
  if (wk.status !== 200 || !wk.body || !wk.body.ok || !wk.body.data || !wk.body.data.id) {
    console.log('FAIL 创建员工失败：', JSON.stringify(wk));
    await browser.close();
    process.exit(1);
  }
  const wid = wk.body.data.id;
  log(true, '创建员工 ' + workerName + ' id=' + wid);

  const rev = await api('POST', '/api/ai/workers/' + encodeURIComponent(wid) + '/reviewers', {
    name: 'stale-rv',
    role: 'system',
    systemPrompt: 'r',
    orderNo: 1,
    enabled: true,
    modelConfig: { provider: 'openai', model: 'gpt-4o-mini', baseUrl: 'http://127.0.0.1:1/v1', apiKey: 'k', temperature: 0.1, maxTokens: 512 },
  });
  if (rev.status !== 200 || !rev.body || !rev.body.ok) {
    console.log('FAIL 创建评审员失败：', JSON.stringify(rev));
    await browser.close();
    process.exit(1);
  }
  log(true, '创建评审员 id=' + rev.body.data.id);

  // ---- 2) 打开 UI → 选员工 → 展开委员会面板 ----
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  const sel = await page.evaluate((name) => {
    const items = Array.from(document.querySelectorAll('#workerList .wx-item'));
    const t = items.find(el => (el.textContent || '').includes(name));
    if (!t) return false;
    t.click();
    return true;
  }, workerName);
  log(sel, '点击员工卡片');
  if (!sel) { await browser.close(); process.exit(1); }
  // 展开委员会 dock
  await page.evaluate(() => {
    const h = document.querySelector('.dock-acc-header[data-toggle="committee"]');
    if (h) h.click();
  });
  // 等展开动画 + 评审员列表附件
  await page.waitForTimeout(600);
  await page.waitForSelector('#committeeView #rvList', { state: 'attached', timeout: 15000 });
  await page.waitForTimeout(500);
  // 显式触发一次刷新（确保评审员列表取到刚 POST 的那个）
  await page.evaluate(() => { if (typeof loadCommittee === 'function') loadCommittee().catch(function () {}); });
  try {
    await page.waitForSelector('#committeeView #rvList .msg-item', { timeout: 8000 });
    log(true, '委员会面板展开 + 评审员卡片渲染');
  } catch (e) {
    const dump = await page.evaluate(() => ({
      rvListHTML: (document.querySelector('#committeeView #rvList') || {}).innerHTML || '',
      workerId: (window.S && window.S.worker && window.S.worker.id) || (typeof _committeeWorkerId !== 'undefined' ? _committeeWorkerId : null),
    }));
    console.log('DEBUG dump:', JSON.stringify(dump).slice(0, 1500));
    throw e;
  }

  // ---- 3) 注入 stale 审批记录行 ----
  const injectedRunId = 'rr-stalenotexist-9999aaa';
  const injected = await page.evaluate((rid) => {
    const card = document.querySelector('#committeeView #rvList .msg-item');
    if (!card) return { ok: false, reason: 'no card' };
    let rec = card.querySelector('.rv-records');
    if (!rec) {
      rec = document.createElement('div');
      rec.className = 'rv-records';
      card.appendChild(rec);
    }
    // 头 + 一条 stale li（模拟历史跑次残留）
    rec.innerHTML = '<div class="rv-records-head">审批记录（1）</div>' +
      '<ul class="rv-run-list">' +
      '<li class="rv-run-item" data-run="' + rid + '" title="stale">' +
      '<span class="mrole queue">通过</span>' +
      '<span class="mtime">stale</span>' +
      '<span class="rv-run-go">查看 ›</span>' +
      '</li></ul>';
    return { ok: true };
  }, injectedRunId);
  log(injected.ok, '注入 stale 审批记录行（data-run=' + injectedRunId + '）');
  if (!injected.ok) { await browser.close(); process.exit(1); }

  // ---- 4) 监听网络请求，触发点击 ----
  let gotReq = false;
  page.on('request', (req) => {
    const u = req.url();
    if (u.indexOf('/reviewer-runs/' + injectedRunId) >= 0) gotReq = true;
  });

  // 直接调 openReviewerRunModal（更稳定，避免 dock 折叠导致 click 被吞）
  await page.evaluate((rid) => {
    if (typeof openReviewerRunModal === 'function') openReviewerRunModal(rid);
  }, injectedRunId);

  // ---- 5) 等待弹窗 + 404 响应 ----
  await page.waitForSelector('#reviewerRunModal.active', { timeout: 4000 });
  log(true, '评审员跑次明细弹窗已 active');
  // 等 404 响应 + catch 处理完成
  await page.waitForFunction(() => {
    const b = document.querySelector('#rrBody');
    return b && b.textContent && b.textContent.indexOf('评审跑次不存在') >= 0;
  }, { timeout: 6000 }).then(() => log(true, '弹窗正文包含「评审跑次不存在」')).catch(() => {
    log(false, '弹窗正文未包含「评审跑次不存在」');
  });
  log(gotReq, '已发请求 GET /reviewer-runs/' + injectedRunId);

  // ---- 6) 断言 stale 行已从 DOM 移除 ----
  const removed = await page.evaluate((rid) => {
    return !document.querySelector('.rv-run-item[data-run="' + rid + '"]');
  }, injectedRunId);
  log(removed, 'stale 行已从 DOM 移除');

  // ---- 7) 断言 toast 提示 ----
  const toastShown = await page.evaluate(() => {
    const ts = Array.from(document.querySelectorAll('.toast, [class*="toast"]'));
    const hit = ts.find(t => (t.textContent || '').indexOf('已被清理') >= 0);
    return !!hit;
  });
  log(toastShown, 'toast 提示「已被清理」');

  // ---- 8) 截图存档 ----
  await shot(page, 'stale_review_run_modal', { fullPage: false });

  // ---- 9) 反向：非 404 错误应保持原行为（显示后端 message，不动 DOM） ----
  // 把注入的行换成「指向会触发 500 的端点」需要 mock，这里用 page.route 拦截
  await page.route('**/reviewer-runs/rr-server-fail-xxxx', (route) => {
    route.fulfill({ status: 500, contentType: 'application/json',
      body: JSON.stringify({ ok: false, code: 'INTERNAL', message: '自定义后端错误' }) });
  });
  // 重新注入一行（前面的已被删）
  await page.evaluate(() => {
    const card = document.querySelector('#committeeView #rvList .msg-item');
    if (!card) return;
    let rec = card.querySelector('.rv-records');
    if (!rec) {
      rec = document.createElement('div');
      rec.className = 'rv-records';
      card.appendChild(rec);
    }
    rec.innerHTML = '<div class="rv-records-head">审批记录（1）</div>' +
      '<ul class="rv-run-list">' +
      '<li class="rv-run-item" data-run="rr-server-fail-xxxx">' +
      '<span class="mrole queue">fail</span><span class="rv-run-go">查看 ›</span>' +
      '</li></ul>';
  });
  await page.evaluate(() => { if (typeof openReviewerRunModal === 'function') openReviewerRunModal('rr-server-fail-xxxx'); });
  await page.waitForFunction(() => {
    const b = document.querySelector('#rrBody');
    return b && b.textContent && b.textContent.indexOf('自定义后端错误') >= 0;
  }, { timeout: 6000 }).then(() => log(true, '非 404 错误回落到原行为（显示后端 message）'))
    .catch(() => log(false, '非 404 错误回落异常'));
  const stillThere = await page.evaluate(() => !!document.querySelector('.rv-run-item[data-run="rr-server-fail-xxxx"]'));
  log(stillThere, '非 404 错误时 stale 行未被移除（保留原 DOM）');

  await browser.close();
  console.log('--- 汇总 ---');
  console.log('PASS: ' + oks.length + ' / FAIL: ' + fails.length);
  if (fails.length) { fails.forEach(f => console.log('  - ' + f)); process.exit(1); }
  process.exit(0);
})().catch(e => { console.error('FATAL:', e); process.exit(1); });