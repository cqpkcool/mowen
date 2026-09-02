// 边界审计：多员工切换时，工作室/委员会状态是否正确随员工切换（合并后 S.currentStudio 同步）
// 前提：已有 员工A(有工作室) / 员工B(无工作室)
const { chromium } = require('playwright');
const PORT = process.env.PORT || '18902';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = ms => new Promise(r => setTimeout(r, ms));

const A = process.env.WORKER_A || ''; // 有工作室
const B = process.env.WORKER_B || ''; // 无工作室

async function state(page) {
  return page.evaluate(() => {
    const wb = document.querySelector('.workbench');
    const view = document.getElementById('committeeView');
    const name = document.querySelector('.studio-name');
    return {
      hasReviewTeam: wb ? wb.classList.contains('has-review-team') : null,
      studioName: name ? name.textContent : null,
      viewText: view ? view.textContent.replace(/\s+/g, ' ').slice(0, 60) : null,
      createBtn: !!document.querySelector('#btnCreateReviewTeam'),
      editBtn: !!document.querySelector('.cm-edit-studio'),
    };
  });
}
async function selectWorker(page, id) {
  const items = await page.$$('#workerList .wx-item');
  for (const it of items) {
    const t = await it.textContent();
    if (t && t.includes(id)) { await it.click(); return true; }
  }
  return false;
}

(async () => {
  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async d => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  const out = {};
  out.selectA1 = await selectWorker(page, A);
  await sleep(1500);
  out.A_first = await state(page);

  out.selectB = await selectWorker(page, B);
  await sleep(1500);
  out.B = await state(page);

  out.selectA2 = await selectWorker(page, A);
  await sleep(1500);
  out.A_second = await state(page);

  // 关闭聊天视图后，工作室状态是否清干净
  const closeBtn = await page.$('#btnCloseChat');
  if (closeBtn) { await closeBtn.click().catch(() => {}); await sleep(1200); }
  out.afterClose = await state(page);

  out.jsErrors = errors;
  console.log('SWITCH_AUDIT=' + JSON.stringify(out, null, 2));
  await browser.close();
  process.exit(0);
})().catch(e => { console.error('SWITCH_ERR', e); process.exit(1); });
