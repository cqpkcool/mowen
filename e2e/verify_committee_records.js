// 验证委员会面板改造：审批记录挂到评审员下 + 诊断记录/历史 tab 已移除。
// 针对临时实例（默认 8099），断言 DOM 结构。
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const BASE = process.env.BASE || 'http://127.0.0.1:8099';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';

(async () => {
  const browser = await chromium.launch({
    executablePath: CHROME,
    headless: true,
    args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'],
  });
  const page = await browser.newPage();
  const fails = [];
  const ok = [];
  const skipped = [];
  const log = (c, m) => { (c ? ok : fails).push(m); console.log((c ? 'PASS ' : 'FAIL ') + m); };
  // skip：结构性前置条件不满足（如无跑次数据）时记为跳过，不计失败。
  const skip = (m) => { skipped.push(m); console.log('SKIP ' + m); };

  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  // 等待员工列表
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  // 点击「员工B-有团队」
  const clicked = await page.evaluate(() => {
    const items = Array.from(document.querySelectorAll('#workerList .wx-item'));
    const t = items.find(el => (el.textContent || '').includes('员工B-有团队'));
    if (!t) return false;
    t.click();
    return true;
  });
  log(clicked, '点击「员工B-有团队」员工卡片');

  // 展开「会诊/倾听」dock 折叠面板（委员会面板默认折叠，需手动展开）
  const expanded = await page.evaluate(() => {
    const header = document.querySelector('.dock-acc-header[data-toggle="committee"]');
    if (!header) return false;
    header.click();
    return true;
  });
  log(expanded, '展开「会诊/倾听」dock 面板');
  await page.waitForTimeout(600); // 等展开动画

  // 等待委员会面板渲染
  await page.waitForSelector('#committeeView #rvList', { state: 'attached', timeout: 15000 });
  await page.waitForTimeout(800); // 等取数

  // 断言 1：不存在 tab 切换条（委员列表默认直接展开）
  const tabs = await page.$$eval('#committeeView .dock-tab', els => els.map(e => e.textContent.trim()));
  log(tabs.length === 0, '委员列表默认展开，无 tab 切换条（实际 tab 数: ' + tabs.length + '）');

  // 断言 2：不存在 诊断记录/历史 pane
  const hasRecords = await page.$('#committeeView [data-pane="records"]');
  const hasHistory = await page.$('#committeeView [data-pane="history"]');
  log(!hasRecords && !hasHistory, '诊断记录/历史 pane 已移除');

  // 断言 3：评审员卡片下存在 rv-records 区块（即使空态也渲染）
  const hasRvRecords = await page.$('#committeeView .rv-records');
  log(!!hasRvRecords, '评审员卡片下存在「审批记录」区块 (.rv-records)');

  // 断言 4：该区块内有「暂无审批记录」空态 或 审批记录条目（二选一，证明渲染逻辑跑通）
  const recText = await page.$eval('#committeeView .rv-records', e => e.textContent.trim()).catch(() => '');
  log(/暂无审批记录|审批记录（/.test(recText), '审批记录区块渲染了空态或列表（文本: ' + recText.slice(0, 60) + '）');

  // 断言 5：点击审批记录条目 → 弹出 reviewerRunModal（复用历史 tab 的逐轮明细弹窗）
  const clickedRun = await page.evaluate(() => {
    const it = document.querySelector('#committeeView .rv-run-item[data-run]');
    if (!it) return false;
    it.click();
    return true;
  });
  if (clickedRun) {
    await page.waitForSelector('#reviewerRunModal.active', { state: 'attached', timeout: 8000 });
    await page.waitForTimeout(300);
    const hasModal = await page.$('#reviewerRunModal.active');
    const modalText = await page.$eval('#rrBody', e => e.textContent.trim()).catch(() => '');
    log(!!hasModal, '点击审批记录弹出 reviewerRunModal 弹窗');
    log(/模型|消息|角色|决策/.test(modalText), '弹窗内渲染了详细调用过程（文本含关键字: ' + modalText.slice(0, 60) + '）');
    await shot(page, 'verify_committee_records_modal', { fullPage: false });
    log(true, '弹窗截图已存 e2e/verify_committee_records_modal.png');
  } else {
    // 本脚本是**结构**验证（审批记录挂在委员卡片下 + 旧 tab 已移除），不驱动真实评审跑次，
    // 所以没有可点的 .rv-run-item 是预期内的「空态」。
    // 「点开跑次 → 明细弹窗」的链路由 e2e/verify_review_infra_error.js 用真实失败跑次覆盖，此处不重复扣分。
    skip('未找到可点击的审批记录条目（空态，属预期；点击链路由 verify_review_infra_error.js 覆盖）');
  }

  await shot(page, 'verify_committee_records', { fullPage: false });
  log(true, '截图已存 e2e/verify_committee_records.png');

  await browser.close();
  console.log('\n==== 结果: ' + ok.length + ' PASS / ' + fails.length + ' FAIL / ' + skipped.length + ' SKIP ====');
  process.exit(fails.length ? 1 : 0);
})().catch(e => { console.error('SCRIPT_ERR', e.message); process.exit(1); });
