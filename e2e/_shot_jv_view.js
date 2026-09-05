/**
 * 抓一张「提交数据快照卡片展开后」的 JSON 视图截图，作为视觉证据。
 * 假设已有 mowen-go 服务 + 假模型在跑（端口与 run_json_viewer.sh 一致）。会复用最近一次
 * 跑出来的员工（按 #workerList 第一项），直接打开其某条带 role=request 的跑次。
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const PORT = process.env.PORT || '18162';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method, headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null; try { json = JSON.parse(text); } catch (e) {}
  if (!res.ok || (json && json.ok === false)) throw new Error(method + ' ' + path + ' HTTP ' + res.status);
  return json && json.data !== undefined ? json.data : json;
}

(async () => {
  // 找一个有 request 消息的 run（任一员工）
  const workers = await api('GET', '/workers');
  let target = null;
  for (const w of (workers || [])) {
    const runs = (await api('GET', '/workers/' + w.id + '/reviewer-runs') || {}).runs || [];
    for (const r of runs) {
      const d = await api('GET', '/workers/' + w.id + '/reviewer-runs/' + r.id);
      const has = (d.messages || []).some((m) => m.role === 'request' && typeof m.content === 'string'
        && m.content.trim().charCodeAt(0) === 91);
      if (has) { target = { wid: w.id, wname: w.name, runId: r.id }; break; }
    }
    if (target) break;
  }
  if (!target) { console.log('NO_TARGET_RUN'); process.exit(1); }
  console.log('using', target);

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  for (let i = 0; i < 30; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) { const t = await it.textContent(); if (t && t.includes(target.wname)) { await it.click(); goto: break; } }
    if (true) break;
    await sleep(250);
  }
  await sleep(1200);

  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await page.waitForSelector('#committeeView .rv-run-item', { timeout: 20000 });

  // 关掉已有弹窗
  const open = await page.evaluate(() => document.querySelector('#reviewerRunModal')?.classList.contains('active'));
  if (open) { await page.keyboard.press('Escape'); await sleep(600); }
  await page.click('.rv-run-item[data-run="' + target.runId + '"]');
  await page.waitForSelector('#reviewerRunModal', { state: 'visible', timeout: 10000 });
  await sleep(1200);

  // 把第一条带内容+jv-wrap 的卡也点开；如果该卡片是折叠态（messagesLength>1时默认折叠）
  const expanded = await page.evaluate(() => {
    const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
    for (const s of subs) {
      if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
        const card = s.closest('.rt-card');
        card?.classList.remove('collapsed');
        // 顺手把所有 jv-toggle 也展开到二级（depth<=1）
        const wrap = s.nextElementSibling;
        let opened = 0;
        wrap.querySelectorAll('.jv-toggle').forEach((a) => {
          const body = a.nextElementSibling;
          if (body?.classList?.contains('jv-children') && !a.classList.contains('jv-open')) {
            a.classList.add('jv-open');
            const caret = a.querySelector('.jv-caret'); if (caret) caret.textContent = '▾';
            body.style.display = '';
            opened++;
          }
        });
        return { ok: true, opened };
      }
    }
    return { ok: false };
  });
  console.log('expand', JSON.stringify(expanded));
  await sleep(400);
  // 滚动到该卡片
  await page.evaluate(() => {
    const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
    for (const s of subs) {
      if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
        s.closest('.rt-card')?.scrollIntoView({ block: 'start' });
        return;
      }
    }
  });
  await sleep(300);
  await shot(page, 'jv_view_open', { fullPage: false, always: true });
  await browser.close();
  console.log('SHOT_OK');
})().catch((e) => { console.error('SHOT_ERR', e); process.exit(1); });
