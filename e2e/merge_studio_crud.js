/**
 * e2e：评审员列表的批量操作 + 遗留工作室端点守卫。
 *
 * 【架构对齐】本用例原测「工作室编辑 / 删除」（.cm-edit-studio / .cm-del-studio /
 * #modalStudios）。工作室已合并进员工模块，独立工作室 CRUD 已无对应物。改写后覆盖
 * 两个 smoke / lifecycle 都没覆盖的点：
 *   1. **遗留端点守卫**：`/api/ai/studios` 必须 404（防止已删端点被误加回来）；
 *   2. **批量清空**：委员会「清空」按钮走 cmConfirm 自定义弹窗（不是 window.confirm），
 *      需点 #cmConfirmOk 才真正删除 —— 这是唯一会批量删评审员的入口，值得单独锁。
 *
 * 断言：
 *   C1  POST /api/ai/studios 与 GET /api/ai/studios 均返回 404（独立工作室端点已删）。
 *   C2  API 建 2 名评审员 → 列表按 orderNo 升序返回，字段（name/role/enabled/orderNo）齐全。
 *   C3  UI 面板按同一顺序渲染 2 张委员卡片。
 *   C4  点「清空」→ 弹出自定义确认框（#cmConfirm 可见，不是 window.confirm）→ 确认后清空。
 *   C5  清空后面板回到空态，且 API 列表为空。
 *   C6  全程无 JS 错误。
 *
 * 前置：服务实例已启动，且已跑过 seed（需要「员工B-有团队」）。
 * 用法：MERGE_PORT=18120 node e2e/merge_studio_crud.js
 */
const { chromium } = require('playwright');
const PORT = process.env.MERGE_PORT || '18110';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 6);
const N1 = '清空甲' + RUNID;
const N2 = '清空乙' + RUNID;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/** 原始 fetch：需要拿到非 2xx 的 HTTP 状态，不能被 api() 抛错吞掉。 */
async function raw(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const txt = await res.text();
  return { status: res.status, txt };
}
async function api(method, path, body) {
  const r = await raw(method, path, body);
  if (r.status < 200 || r.status >= 300) {
    throw new Error(method + ' ' + path + ' → HTTP ' + r.status + ': ' + r.txt.slice(0, 200));
  }
  return r.txt ? JSON.parse(r.txt).data : null;
}

async function visible(page, sel) {
  return page.evaluate((s) => {
    const el = document.querySelector(s);
    return el ? (getComputedStyle(el).display !== 'none' && el.offsetWidth > 0) : false;
  }, sel);
}
async function text(page, sel) {
  return page.evaluate((s) => { const el = document.querySelector(s); return el ? el.textContent : null; }, sel);
}
async function clickWhenReady(page, sel, tries) {
  for (let i = 0; i < (tries || 60); i++) {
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
/** 读委员卡片顺序（按 DOM 顺序取名称 chip）。 */
async function cardNames(page) {
  return page.evaluate(() => [...document.querySelectorAll('#rvList .msg-item[data-rid]')]
    .map((li) => {
      const chips = [...li.querySelectorAll('.mtime')].map((e) => e.textContent.trim());
      return chips[chips.length - 1] || null; // 最后一个 chip 是评审员名
    }));
}

(async () => {
  const out = {};

  // ---------- C1 遗留工作室端点必须 404 ----------
  const postSt = await raw('POST', '/studios', { name: '死端点探测' });
  const getSt = await raw('GET', '/studios');
  out.legacyEndpoints = { postStatus: postSt.status, getStatus: getSt.status };
  out.legacyGone = postSt.status === 404 && getSt.status === 404;

  // ---------- C2 API 建 2 名评审员 ----------
  const workers = await api('GET', '/workers');
  const wB = (workers || []).find((w) => w.name === '员工B-有团队');
  if (!wB) throw new Error('缺少种子员工：员工B-有团队');
  const base = '/workers/' + encodeURIComponent(wB.id) + '/reviewers';
  const MC = { provider: 'openai', model: 'e2e-reviewer', baseUrl: 'http://127.0.0.1:1/v1', apiKey: 'seed', temperature: 0.1, maxTokens: 1024 };
  // 先清空，保证 orderNo 从 1 开始、断言稳定
  await api('DELETE', base).catch(() => {});
  const r1 = await api('POST', base, { name: N1, role: '最终用户', enabled: true, modelConfig: MC });
  const r2 = await api('POST', base, { name: N2, role: '质量验收人', enabled: true, modelConfig: MC });
  const list = await api('GET', base);
  out.list = (list || []).map((r) => ({ name: r.name, role: r.role, orderNo: r.orderNo, enabled: r.enabled }));
  out.listOk = (list || []).length === 2
    && list[0].name === N1 && list[0].orderNo === 1 && list[0].enabled === true
    && list[1].name === N2 && list[1].orderNo === 2 && list[1].role === '质量验收人';

  // ---------- C3 / C4 UI：渲染顺序 + 批量清空 ----------
  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() !== 'error') return;
    const t = m.text();
    if (/Failed to load resource/i.test(t)) return; // 良性资源 404
    errors.push('CONSOLE: ' + t);
  });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); }); // 兜底：万一走了 window.confirm

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await page.click('#workerList .wx-item:has-text("员工B-有团队")');
  await sleep(1000);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(800);

  out.cardNames = await cardNames(page);
  out.cardsOk = out.cardNames.length === 2 && out.cardNames[0] === N1 && out.cardNames[1] === N2;

  // 点「清空」→ 自定义确认弹窗
  out.clearClicked = await clickWhenReady(page, '#btnReviewerClear');
  await sleep(700);
  out.confirm = await page.evaluate(() => {
    const m = document.getElementById('cmConfirm');
    const title = document.getElementById('cmConfirmTitle');
    return {
      visible: m ? (getComputedStyle(m).display !== 'none' && m.offsetWidth > 0) : false,
      title: title ? title.textContent.trim() : null,
    };
  });
  out.confirmOkClicked = await clickWhenReady(page, '#cmConfirmOk');

  // ---------- C5 清空后回空态 ----------
  let empty = false;
  for (let i = 0; i < 50; i++) {
    const t = ((await text(page, '#committeeView')) || '');
    if (/尚无评审员/.test(t)) { empty = true; break; }
    await sleep(250);
  }
  out.backToEmpty = empty;
  const after = await api('GET', base).catch(() => []);
  out.apiEmptyAfter = (after || []).length === 0;

  await page.screenshot({ path: 'D:/dev/gencode/workspace/agent/grok/mowen-go-v/merge-studio-crud.png' }).catch(() => {});
  out.jsErrors = errors;
  console.log('CRUD_RESULT=' + JSON.stringify(out, null, 2));
  await browser.close();

  const ok = out.legacyGone
    && out.listOk
    && out.cardsOk
    && out.clearClicked && out.confirm.visible && out.confirm.title === '确认清空评审员'
    && out.confirmOkClicked && out.backToEmpty && out.apiEmptyAfter
    && errors.length === 0;
  console.log(ok ? 'STUDIO_CRUD_OK' : 'STUDIO_CRUD_FAIL');
  process.exit(ok ? 0 : 2);
})().catch((e) => { console.error('STUDIO_CRUD_ERR', e); process.exit(1); });
