/**
 * e2e：评审员生命周期（员工 → 添加 → 编辑 → 启停 → 删除 → 回空态）。
 *
 * 【架构对齐】本用例原测「工作室 CRUD」（#btnCreateReviewTeam → #modalStudios 建工作室 →
 * .cm-edit-studio / .cm-del-studio 编辑删除 → 委员会三个 tab）。工作室已合并进员工模块后
 * 这套 UI 全部移除，故改写为**现行架构下等价的生命周期**：评审员直接挂员工，委员会面板
 * 只有「委员」列表，增删改走 #btnReviewerAdd / #modalReviewerAdd。
 *
 * 断言：
 *   L1  选员工X → 委员会面板显示空态引导，「+ 添加评审员」按钮可见。
 *   L2  点添加 → #modalReviewerAdd 弹窗打开，标题为「添加评审员」。
 *   L3  填名称/角色 → 创建 → 委员卡片出现（角色做主显示 .tdesc，名称在 .mtime）。
 *   L4  点「编辑」→ 弹窗标题「编辑评审员」且名称字段预填原值。
 *   L5  改名保存 → 卡片同步更新为新名。
 *   L6  停用 → chip 变「停用」；再启用 → 回到「启用」。
 *   L7  删除（confirm 自动接受）→ 回到空态。
 *   L8  全程无 JS 错误。
 *
 * 前置：服务实例已启动，且已跑过 seed（需要「员工X」）。
 * 用法：MERGE_PORT=18120 node e2e/merge_lifecycle.js
 */
const { chromium } = require('playwright');
const PORT = process.env.MERGE_PORT || '18110';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 6);
const NAME1 = '委员L' + RUNID;
const NAME2 = '委员改' + RUNID;
const ROLE1 = '最终用户';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// 轮询等到选择器出现且可见即点击（规避委员会面板手动刷新重写 DOM 后元素被替换）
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
async function visible(page, sel) {
  return page.evaluate((s) => {
    const el = document.querySelector(s);
    return el ? (getComputedStyle(el).display !== 'none' && el.offsetWidth > 0) : false;
  }, sel);
}
async function text(page, sel) {
  return page.evaluate((s) => { const el = document.querySelector(s); return el ? el.textContent : null; }, sel);
}

/** 等委员会列表里出现/消失某个评审员名（手动刷新模型，需重试等待）。 */
async function waitName(page, name, wantPresent, timeoutMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < (timeoutMs || 15000)) {
    const has = await page.evaluate((n) => {
      const list = document.querySelector('#rvList');
      return !!list && list.textContent.indexOf(n) >= 0;
    }, name);
    if (has === wantPresent) return true;
    await sleep(300);
  }
  return false;
}

/** 读取第一个委员卡片的结构化信息。 */
async function firstCard(page) {
  return page.evaluate(() => {
    const li = document.querySelector('#rvList .msg-item[data-rid]');
    if (!li) return null;
    const chips = [...li.querySelectorAll('.mtime')].map((e) => e.textContent.trim());
    const role = li.querySelector('.tdesc');
    const state = li.querySelector('.mrole');
    return {
      rid: li.getAttribute('data-rid'),
      role: role ? role.textContent.trim() : null,
      state: state ? state.textContent.trim() : null,
      chips,
    };
  });
}

(async () => {
  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() !== 'error') return;
    const t = m.text();
    if (/Failed to load resource/i.test(t)) return; // 良性资源 404（favicon 等）
    errors.push('CONSOLE: ' + t);
  });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); }); // 删除 confirm 自动接受

  const out = {};
  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  // 选种子员工「员工X」（seed 已建）
  await page.click('#workerList .wx-item:has-text("员工X")');
  await sleep(900);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(600);

  // ---------- L1 空态 + 创建入口 ----------
  out.emptyState = ((await text(page, '#committeeView')) || '').trim().slice(0, 80);
  out.addBtnVisible = await visible(page, '#btnReviewerAdd');
  out.emptyHasGuide = /尚无评审员/.test(out.emptyState);

  // ---------- L2 打开添加弹窗 ----------
  out.addClicked = await clickWhenReady(page, '#btnReviewerAdd');
  await sleep(500);
  out.addModal = await page.evaluate(() => {
    const m = document.getElementById('modalReviewerAdd');
    const t = document.getElementById('rvmTitle');
    return {
      visible: m ? !m.hidden : false,
      title: t ? t.textContent.trim() : null,
      hasName: !!document.getElementById('rvmName'),
      hasRole: !!document.getElementById('rvmRole'),
    };
  });

  // ---------- L3 填表创建 ----------
  await page.fill('#rvmName', NAME1);
  await page.fill('#rvmRole', ROLE1);
  await page.click('#rvmSave');
  out.created = await waitName(page, NAME1, true);
  out.card1 = await firstCard(page);

  // ---------- L4 编辑：预填 ----------
  out.editClicked = await clickWhenReady(page, '#rvList .msg-item[data-rid] button[data-act="edit"]');
  await sleep(500);
  out.editModal = await page.evaluate(() => {
    const m = document.getElementById('modalReviewerAdd');
    const t = document.getElementById('rvmTitle');
    const n = document.getElementById('rvmName');
    return {
      visible: m ? !m.hidden : false,
      title: t ? t.textContent.trim() : null,
      nameValue: n ? n.value : null,
    };
  });

  // ---------- L5 改名保存 ----------
  if (out.editModal.visible) {
    await page.fill('#rvmName', NAME2);
    await page.click('#rvmSave');
    out.renamed = await waitName(page, NAME2, true);
  } else {
    out.renamed = false;
  }
  out.card2 = await firstCard(page);

  // ---------- L6 停用 / 启用 ----------
  out.toggleOffClicked = await clickWhenReady(page, '#rvList .msg-item[data-rid] button[data-act="toggle"]');
  await sleep(900);
  out.cardOff = await firstCard(page);
  out.toggleOnClicked = await clickWhenReady(page, '#rvList .msg-item[data-rid] button[data-act="toggle"]');
  await sleep(900);
  out.cardOn = await firstCard(page);

  // ---------- L7 删除 → 回空态 ----------
  out.delClicked = await clickWhenReady(page, '#rvList .msg-item[data-rid] button[data-act="del"]');
  out.removed = await waitName(page, NAME2, false);
  out.finalEmpty = ((await text(page, '#committeeView')) || '').trim().slice(0, 80);

  out.jsErrors = errors;
  await page.screenshot({ path: 'D:/dev/gencode/workspace/agent/grok/mowen-go-v/merge-lifecycle.png' }).catch(() => {});
  console.log('LIFECYCLE_RESULT=' + JSON.stringify(out, null, 2));
  await browser.close();

  const ok = out.emptyHasGuide
    && out.addBtnVisible
    && out.addClicked && out.addModal.visible && out.addModal.title === '添加评审员'
    && out.addModal.hasName && out.addModal.hasRole
    && out.created && out.card1 && out.card1.role === ROLE1 && out.card1.chips.indexOf(NAME1) >= 0
    && out.editClicked && out.editModal.visible && out.editModal.title === '编辑评审员'
    && out.editModal.nameValue === NAME1
    && out.renamed && out.card2 && out.card2.chips.indexOf(NAME2) >= 0
    && out.toggleOffClicked && out.cardOff && out.cardOff.state === '停用'
    && out.toggleOnClicked && out.cardOn && out.cardOn.state === '启用'
    && out.delClicked && out.removed && /尚无评审员/.test(out.finalEmpty)
    && errors.length === 0;
  console.log(ok ? 'LIFECYCLE_OK' : 'LIFECYCLE_FAIL');
  process.exit(ok ? 0 : 2);
})().catch((e) => { console.error('LIFECYCLE_ERR', e); process.exit(1); });
