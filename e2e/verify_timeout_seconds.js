/**
 * 验证：超时参数在「评审员编辑器 / 员工编辑弹窗 / 全局默认弹窗」三处统一以「秒」为单位，
 * 且保存时正确 ×1000 落库为毫秒；留空 = 继承全局默认。
 *
 * 前置：服务已在 BASE 运行（默认 http://127.0.0.1:8080），且至少有一个工作室 + 一名委员。
 *
 * 验证点：
 *   T1 评审员编辑器「运行参数」tab 出现三个秒单位字段，初值 = round(ms/1000)，未配置则留空
 *   T2 UI 填 300 → 保存 → 后端 modelConfig.timeoutMs === 300000
 *   T3 重新打开编辑器 → 回显 300（毫秒→秒往返正确）
 *   T4 清空 → 保存 → 后端该键被删除/置 0（回退全局默认）
 *   T5 员工编辑弹窗 / 全局默认弹窗同样存在秒单位字段
 *   T6 无 JS 运行时报错
 */
const { chromium } = require('playwright');
const BASE = process.env.BASE || 'http://127.0.0.1:8080/';
const API = (process.env.BASE || 'http://127.0.0.1:8080/').replace(/\/$/, '') + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const STUDIO = process.env.STUDIO || '';
const WORKER = process.env.WORKER || '';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const j = await res.json().catch(() => null);
  if (!res.ok || (j && j.ok === false)) {
    throw new Error(method + ' ' + path + ' -> ' + res.status + ' ' + JSON.stringify(j).slice(0, 300));
  }
  return j && j.data !== undefined ? j.data : j;
}
async function visible(page, sel) {
  return page.evaluate((s) => {
    const el = document.querySelector(s);
    return el ? (getComputedStyle(el).display !== 'none' && el.offsetWidth > 0) : false;
  }, sel);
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
// 按文本点击（用于中文 label 定位不了 id 的场景）
async function clickByText(page, sel, txt, tries = 60) {
  for (let i = 0; i < tries; i++) {
    const ok = await page.evaluate(([s, t]) => {
      const els = Array.from(document.querySelectorAll(s));
      const el = els.find((e) => (e.textContent || '').includes(t) && e.offsetParent !== null);
      if (el) { el.click(); return true; }
      return false;
    }, [sel, txt]);
    if (ok) return true;
    await sleep(120);
  }
  return false;
}

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok, detail });
  console.log((ok ? '✓' : '✗') + ' ' + name + (detail ? '  ' + detail : ''));
}

(async () => {
  // ---------- 0. 定位工作室与执行员工 ----------
  let studioId = STUDIO, workerId = WORKER;
  if (!studioId) {
    const list = await api('GET', '/studios');
    if (!list || !list.length) throw new Error('无工作室，无法验证');
    studioId = list[0].id;
    workerId = list[0].executorWorkerId || list[0].executor_worker_id;
  } else if (!workerId) {
    const st = await api('GET', '/studios/' + studioId);
    workerId = st.executorWorkerId || st.executor_worker_id;
  }
  let revs = await api('GET', '/studios/' + studioId + '/reviewers');
  revs = Array.isArray(revs) ? revs : (revs && revs.reviewers) || [];
  if (!revs.length) throw new Error('工作室无委员，无法验证');
  const rev0 = revs[0];
  console.log('studio=' + studioId + '  worker=' + workerId + '  reviewer=' + rev0.id + ' (' + rev0.name + ')');
  // 记录原始 modelConfig，测试结束还原
  const origMcRaw = typeof rev0.modelConfig === 'string' ? rev0.modelConfig : JSON.stringify(rev0.modelConfig || {});
  const origMc = JSON.parse(origMcRaw || '{}');
  console.log('原始 modelConfig = ' + origMcRaw.slice(0, 300));

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 20000 });

  // ---------- 1. 选中执行员工 → 展开委员会面板的「委员」tab ----------
  const items = await page.$$('#workerList .wx-item');
  let picked = false;
  for (const it of items) {
    const id = await it.getAttribute('data-id');
    if (id === workerId) { await it.click(); picked = true; break; }
  }
  if (!picked) {
    // 退化为按第一个员工点击（委员会面板按当前员工取）
    await items[0].click();
    const wid = await items[0].getAttribute('data-id');
    console.log('（未按 id 命中执行员工，退化为点第一个员工 ' + wid + '）');
  }
  await sleep(1500);
  await clickWhenReady(page, '.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(600);
  await clickWhenReady(page, '.dock-tab[data-tab="reviewers"]');
  await sleep(1200);

  // ---------- T1 打开委员编辑器 → 运行参数 tab ----------
  const opened = await clickWhenReady(page, '#rvList button[data-act="edit"]');
  check('T1-a 委员编辑弹窗可打开', opened);
  if (!opened) { await browser.close(); process.exit(1); }
  await sleep(800);
  // 切到「运行参数」
  await clickWhenReady(page, '.wm-cat-item[data-cat="params"], .cap-sub-item[data-sub="params"]');
  await sleep(400);

  const hasFields = await page.evaluate(() => {
    const g = (id) => { const e = document.getElementById(id); return e ? { val: e.value, ph: e.getAttribute('placeholder') || '' } : null; };
    return { timeout: g('rvmTimeout'), conn: g('rvmConn'), retries: g('rvmRetries') };
  });
  check('T1-b 委员编辑器存在 超时/连接超时/重试次数 三字段',
    !!(hasFields.timeout && hasFields.conn && hasFields.retries),
    JSON.stringify(hasFields));

  // 秒单位断言：初值应等于 round(origMs/1000)，未配置则为空
  const expectSec = origMc && origMc.timeoutMs > 0 ? Math.round(origMc.timeoutMs / 1000) : '';
  check('T1-c 初值以秒回显（期望 ' + (expectSec === '' ? '空' : expectSec) + 's）',
    String(hasFields.timeout ? hasFields.timeout.val : 'NULL') === String(expectSec),
    '实际=' + (hasFields.timeout ? hasFields.timeout.val : 'NULL'));

  const labelTxt = await page.evaluate(() => {
    const el = document.getElementById('rvmTimeout');
    if (!el) return null;
    const fg = el.closest('.form-group');
    return fg ? (fg.querySelector('label') || {}).textContent : null;
  });
  check('T1-d 标签为「超时（秒）」而非毫秒', labelTxt === '超时（秒）', '实际标签=' + labelTxt);

  // ---------- T2 填 300 秒 → 保存 → 后端应得 300000ms ----------
  await page.fill('#rvmTimeout', '300');
  await page.fill('#rvmConn', '15');
  await page.fill('#rvmRetries', '2');
  const saved = await clickWhenReady(page, '#rvmSave');
  check('T2-a 保存按钮可点击', saved);
  await sleep(1800);

  let after = await api('GET', '/studios/' + studioId + '/reviewers');
  after = Array.isArray(after) ? after : (after && after.reviewers) || [];
  let cur = after.filter((r) => r.id === rev0.id)[0] || {};
  let curMc = typeof cur.modelConfig === 'string' ? JSON.parse(cur.modelConfig || '{}') : (cur.modelConfig || {});
  check('T2-b 300s → timeoutMs=300000', curMc.timeoutMs === 300000, '实际 timeoutMs=' + curMc.timeoutMs);
  check('T2-c 15s → connectTimeoutMs=15000', curMc.connectTimeoutMs === 15000, '实际 connectTimeoutMs=' + curMc.connectTimeoutMs);
  check('T2-d 重试次数=2', curMc.maxRetries === 2, '实际 maxRetries=' + curMc.maxRetries);

  // ---------- T3 重开编辑器 → 回显 300 ----------
  await sleep(600);
  await clickWhenReady(page, '#rvList button[data-act="edit"]');
  await sleep(800);
  await clickWhenReady(page, '.wm-cat-item[data-cat="params"], .cap-sub-item[data-sub="params"]');
  await sleep(400);
  const again = await page.evaluate(() => {
    const g = (id) => { const e = document.getElementById(id); return e ? e.value : null; };
    return { timeout: g('rvmTimeout'), conn: g('rvmConn'), retries: g('rvmRetries') };
  });
  check('T3 重新打开回显 300/15/2 秒', again.timeout === '300' && again.conn === '15' && again.retries === '2', JSON.stringify(again));

  // ---------- T4 清空 → 保存 → 该键删除（继承全局默认） ----------
  await page.fill('#rvmTimeout', '');
  await clickWhenReady(page, '#rvmSave');
  await sleep(1800);
  after = await api('GET', '/studios/' + studioId + '/reviewers');
  after = Array.isArray(after) ? after : (after && after.reviewers) || [];
  cur = after.filter((r) => r.id === rev0.id)[0] || {};
  curMc = typeof cur.modelConfig === 'string' ? JSON.parse(cur.modelConfig || '{}') : (cur.modelConfig || {});
  check('T4 清空 → timeoutMs 被删除（继承全局默认）',
    curMc.timeoutMs === undefined || curMc.timeoutMs === 0 || curMc.timeoutMs === null,
    '实际 timeoutMs=' + curMc.timeoutMs);

  // ---------- T5 员工弹窗 / 全局默认弹窗也有秒字段 ----------
  const workerFields = await page.evaluate(() => {
    const e = document.getElementById('fTimeout');
    const c = document.getElementById('fConn');
    const r = document.getElementById('fRetries');
    return { timeout: !!e, conn: !!c, retries: !!r, timeoutLabel: e && e.closest('.form-group') ? (e.closest('.form-group').querySelector('label') || {}).textContent : null };
  });
  check('T5-a 员工编辑弹窗含 fTimeout/fConn/fRetries', workerFields.timeout && workerFields.conn && workerFields.retries, JSON.stringify(workerFields));
  check('T5-b 员工弹窗标签为「超时（秒）」', workerFields.timeoutLabel === '超时（秒）', '实际=' + workerFields.timeoutLabel);

  const globalFields = await page.evaluate(() => {
    const e = document.getElementById('mTimeout');
    const c = document.getElementById('mConn');
    const r = document.getElementById('mRetries');
    return { timeout: !!e, conn: !!c, retries: !!r };
  });
  check('T5-c 全局默认弹窗含 mTimeout/mConn/mRetries', globalFields.timeout && globalFields.conn && globalFields.retries, JSON.stringify(globalFields));

  const mtFields = await page.evaluate(() => {
    const e = document.getElementById('mtFTimeoutMs');
    if (!e) return null;
    // 值表用 .mf-cell 包裹（不是 .form-group）
    const fg = e.closest('.mf-cell') || e.closest('.form-group');
    return { val: e.value, label: fg ? (fg.querySelector('label') || {}).textContent : null };
  });
  check('T5-d 模型配置值表标签改为「超时（秒）」且值为 120',
    !!mtFields && mtFields.label === '超时（秒）' && String(mtFields.val) === '120', JSON.stringify(mtFields));

  const mtConn = await page.evaluate(() => {
    const e = document.getElementById('mtFConnMs');
    if (!e) return null;
    const fg = e.closest('.mf-cell') || e.closest('.form-group');
    return { val: e.value, label: fg ? (fg.querySelector('label') || {}).textContent : null };
  });
  check('T5-e 值表「连接超时（秒）」= 8',
    !!mtConn && mtConn.label === '连接超时（秒）' && String(mtConn.val) === '8', JSON.stringify(mtConn));

  // ---------- T7 员工编辑弹窗：45 秒 → 45000ms 往返 ----------
  // 先关闭委员弹窗（避免遮挡），再点顶部「编辑员工配置」
  await page.evaluate(() => { const m = document.getElementById('modalReviewerAdd'); if (m) m.hidden = true; });
  await sleep(300);
  const wBefore = await api('GET', '/workers/' + workerId);
  const wMcBefore = typeof wBefore.modelConfig === 'string' ? JSON.parse(wBefore.modelConfig || '{}') : (wBefore.modelConfig || {});
  const wOpened = await clickWhenReady(page, '#btnEditEmployee');
  check('T7-a 员工编辑弹窗可打开', wOpened);
  await sleep(800);
  // fTimeout 位于「模型配置」tab 内，需先切过去（默认停在「基本信息」）
  const wCatOk = await clickWhenReady(page, '#modalWorker .worker-tab[data-wtab="model"]');
  check('T7-a2 切到「模型配置」tab', wCatOk);
  await sleep(400);
  const wInit = await page.evaluate(() => {
    const e = document.getElementById('fTimeout');
    return e ? e.value : null;
  });
  const wExpect = wMcBefore && wMcBefore.timeoutMs > 0 ? String(Math.round(wMcBefore.timeoutMs / 1000)) : '';
  check('T7-b 员工弹窗初值以秒回显（期望 ' + (wExpect === '' ? '空' : wExpect + 's') + '）',
    String(wInit) === wExpect, '实际=' + wInit);
  await page.fill('#fTimeout', '45');
  await clickWhenReady(page, '#createOk');
  await sleep(1800);
  const wAfter = await api('GET', '/workers/' + workerId);
  const wMcAfter = typeof wAfter.modelConfig === 'string' ? JSON.parse(wAfter.modelConfig || '{}') : (wAfter.modelConfig || {});
  check('T7-c 45s → 员工 modelConfig.timeoutMs=45000', wMcAfter.timeoutMs === 45000, '实际 timeoutMs=' + wMcAfter.timeoutMs);
  // 还原
  try {
    await api('PUT', '/workers/' + workerId, {
      name: wBefore.name, role: wBefore.role, systemPrompt: wBefore.systemPrompt,
      modelConfig: JSON.stringify(wMcBefore), workingDir: wBefore.workingDir,
      enabled: wBefore.enabled !== false,
    });
    console.log('（已还原员工 ' + wBefore.name + ' 的原始 modelConfig）');
  } catch (e) { console.log('（员工配置还原失败：' + e.message + '）'); }

  // ---------- T6 无 JS 报错 ----------
  check('T6 无 JS 运行时报错', errors.length === 0, errors.slice(0, 3).join(' | '));

  // ---------- 还原原始 modelConfig ----------
  try {
    await api('PUT', '/studios/' + studioId + '/reviewers/' + rev0.id, {
      name: rev0.name, role: rev0.role, systemPrompt: rev0.systemPrompt,
      modelConfig: origMcRaw, toolConfig: rev0.toolConfig,
      workingDir: rev0.workingDir, orderNo: rev0.orderNo, enabled: rev0.enabled,
    });
    console.log('（已还原委员 ' + rev0.name + ' 的原始 modelConfig）');
  } catch (e) {
    console.log('（还原失败，请手工核对：' + e.message + '）');
  }

  await browser.close();
  const pass = results.every((r) => r.ok);
  console.log('\n通过 ' + results.filter((r) => r.ok).length + '/' + results.length);
  console.log('=== ' + (pass ? 'TIMEOUT_SECONDS_OK' : 'TIMEOUT_SECONDS_FAIL') + ' ===');
  process.exit(pass ? 0 : 1);
})().catch((e) => { console.error('ERR ' + e.message); process.exit(2); });
