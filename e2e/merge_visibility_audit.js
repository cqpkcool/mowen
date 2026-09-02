// 精确可见性审计：有工作室时「创建评审团队」按钮是否仍可见（1:1 漏洞的直接入口）
const { chromium } = require('playwright');
const PORT = process.env.PORT || '18902';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = ms => new Promise(r => setTimeout(r, ms));
const A = process.env.WORKER_A || '1v1员工';

async function probe(page) {
  return page.evaluate(() => {
    const info = sel => {
      const el = document.querySelector(sel);
      if (!el) return { exists: false };
      const cs = getComputedStyle(el);
      return {
        exists: true,
        display: cs.display,
        visibility: cs.visibility,
        offsetWidth: el.offsetWidth,
        offsetHeight: el.offsetHeight,
        offsetParent: el.offsetParent !== null,
        hidden: el.hidden,
        // 关键：真正能被用户点到
        clickable: el.offsetParent !== null && cs.display !== 'none' && el.offsetWidth > 0,
      };
    };
    return {
      createBtn: info('#btnCreateReviewTeam'),
      editBtn: info('.cm-edit-studio'),
      delBtn: info('.cm-del-studio'),
    };
  });
}
async function selectWorker(page, name) {
  const items = await page.$$('#workerList .wx-item');
  for (const it of items) {
    const t = await it.textContent();
    if (t && t.includes(name)) { await it.click(); return true; }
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
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async d => { await d.accept(); });
  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  const out = {};
  await selectWorker(page, A);
  await sleep(1800);
  out.withStudio = await probe(page);

  // 关闭聊天后面板文案
  const closeBtn = await page.$('#btnCloseChat');
  if (closeBtn) { await closeBtn.click().catch(() => {}); await sleep(1200); }
  out.afterCloseText = await page.evaluate(() => {
    const v = document.getElementById('committeeView');
    return v ? v.textContent.replace(/\s+/g, ' ').trim() : null;
  });
  out.afterCloseCommitteeVisible = await page.evaluate(() => {
    const v = document.getElementById('committeeView');
    return v ? (v.offsetParent !== null && v.offsetWidth > 0) : false;
  });

  out.jsErrors = errors;
  console.log('VIS_AUDIT=' + JSON.stringify(out, null, 2));
  await browser.close();
  process.exit(0);
})().catch(e => { console.error('VIS_ERR', e); process.exit(1); });
