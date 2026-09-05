// 截图：评审员编辑器「运行参数」tab 的秒单位字段（只读，不保存任何改动）
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const BASE = process.env.BASE || 'http://127.0.0.1:8080/';
const API = BASE.replace(/\/$/, '') + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(path) {
  const res = await fetch(API + path);
  return (await res.json()).data;
}
async function clickWhenReady(page, sel, tries = 60) {
  for (let i = 0; i < tries; i++) {
    const ok = await page.evaluate((s) => {
      const el = document.querySelector(s);
      if (el && el.offsetParent !== null) { el.click(); return true; }
      return false;
    }, sel);
    if (ok) return true;
    await sleep(120);
  }
  return false;
}

(async () => {
  const list = await api('/studios');
  const st = list[0];
  const workerId = st.executorWorkerId || st.executor_worker_id;

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 20000 });

  const items = await page.$$('#workerList .wx-item');
  for (const it of items) {
    if ((await it.getAttribute('data-id')) === workerId) { await it.click(); break; }
  }
  await sleep(1500);
  await clickWhenReady(page, '.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(600);
  await clickWhenReady(page, '.dock-tab[data-tab="reviewers"]');
  await sleep(1200);
  await clickWhenReady(page, '#rvList button[data-act="edit"]');
  await sleep(800);
  await clickWhenReady(page, '.wm-cat-item[data-cat="params"], .cap-sub-item[data-sub="params"]');
  await sleep(500);
  // 演示填值（不保存）
  await page.fill('#rvmTimeout', '300');
  await page.fill('#rvmConn', '15');
  await page.fill('#rvmRetries', '2');
  await sleep(300);
  const box = await page.$('#modalReviewerAdd .modal-box') || (await page.$('#modalReviewerAdd'));
  const shotPath = await shot(box, 'timeout_seconds_reviewer', { always: true });
  console.log('SHOT=' + (shotPath || ''));
  await browser.close();
})().catch((e) => { console.error('ERR ' + e.message); process.exit(2); });
