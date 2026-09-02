const { chromium } = require('playwright');

const PORT = process.env.BG_PORT || '18077';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', e => errors.push('PAGEERROR: ' + e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });

  // 等待 worker 列表渲染
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  // 选中第一个 worker（触发 selectWorker → loadBackgroundTasks → renderBackgroundTasks）
  await page.click('#workerList .wx-item');
  await page.waitForFunction(() => {
    const b = document.querySelector('#btnBgTasksRefresh');
    return b && !b.disabled;
  }, { timeout: 10000 });

  // 展开「后台任务」dock 面板
  await page.click('.dock-acc-header[data-toggle="background-tasks"]');
  await page.waitForSelector('#bgTaskList', { timeout: 5000 });

  const result = await page.evaluate(() => {
    const sec = document.querySelector('.dock-acc-section[data-acc="background-tasks"]');
    const list = document.querySelector('#bgTaskList');
    const empty = document.querySelector('#bgTaskEmpty');
    return {
      sectionExists: !!sec,
      sectionTitle: sec ? sec.querySelector('.dah-title') && sec.querySelector('.dah-title').textContent : null,
      listExists: !!list,
      emptyVisible: empty ? (getComputedStyle(empty).display !== 'none') : false,
      emptyText: empty ? empty.textContent.trim() : null,
      listItems: list ? list.children.length : -1,
    };
  });

  await page.screenshot({ path: 'D:/dev/gencode/workspace/agent/grok/mowen-go-v/bg-panel-smoke.png', fullPage: false });

  console.log('PANEL_RESULT=' + JSON.stringify(result));
  console.log('JS_ERRORS=' + JSON.stringify(errors));
  await browser.close();
  // 退出码：面板渲染且无 JS 错误才算通过
  if (!result.sectionExists || !result.listExists) { console.log('FAIL: 面板未渲染'); process.exit(2); }
  if (errors.length) { console.log('FAIL: 存在 JS 错误'); process.exit(3); }
  console.log('SMOKE_OK');
})().catch(e => { console.error('SMOKE_ERR', e); process.exit(1); });
