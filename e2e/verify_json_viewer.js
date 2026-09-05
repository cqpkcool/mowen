/**
 * e2e：评审跑次明细弹窗「可折叠 JSON 视图」专项验证
 *
 * 背景：评审员弹窗里 #1 提交数据快照那张卡片的「内容」一坨巨型 JSON 字符串，
 *       直接渲染成 escaped mono 文本时根本读不了。本轮改为：能解析就折叠树（▸/▾ +
 *       键值颜色），不能解析回退原文本。
 *
 * 断言：
 *   B1  存在 role='request' 的消息卡片
 *   B2  该卡片「内容」容器带 .jv-wrap 类（即触发 JSON 视图分支）
 *   B3  内部是 .jv 根，里面有至少 1 个 .jv-toggle
 *   B4  顶级 toggle 文字形如「▾ [ N 项 ]」或「▾ { N 键 }」
 *   B5  点 ▸ 后 jv-children display:none（children 收起）
 *   B6  再点 ▾ 复原展开
 *   B7  JSON 键颜色（.jv-key 文本存在），数字 / 字符串 / null 各染色（任一命中即可）
 *
 * 前置：run_json_viewer.sh 已起假模型端点 + 服务实例。
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18162';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18997';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = 'JV测试' + RUNID.toUpperCase();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const results = [];
function rec(id, name, ok, detail) {
  results.push({ id, name, ok });
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  if (!ok) markFailure();
  return ok;
}

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) {}
  if (!res.ok || (json && json.ok === false)) {
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + text.slice(0, 300));
  }
  return json && json.data !== undefined ? json.data : json;
}

async function selectWorker(page, name) {
  for (let i = 0; i < 40; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) {
      const t = await it.textContent();
      if (t && t.includes(name)) { await it.click(); return true; }
    }
    await sleep(250);
  }
  return false;
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: 'JV测试员-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/jv_view/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true, modelConfig: mc('reviewer-A'), maxRevisions: 3,
  });
  await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员乙', role: '质量验收人', enabled: true, modelConfig: mc('reviewer-B'), maxRevisions: 3,
  });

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
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await selectWorker(page, worker.name);
  await sleep(1200);

  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py 实现 add(a,b)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 等待评审跑次产生（甲 F1P 至少 2 个 run：首轮 FAIL + 复审 PASS；乙 P 至少 1 个）
  let runs = [];
  for (let i = 0; i < 150; i++) {
    try { runs = ((await api('GET', '/workers/' + WID + '/reviewer-runs')) || {}).runs || []; } catch (e) {}
    if (runs.length >= 1) break;
    await sleep(1000);
  }
  console.log('runs =', runs.length);
  if (!runs.length) { console.log('JV_VIEW_FAIL 没有产生跑次'); await browser.close(); process.exit(1); }

  // ---------- 后端断言：原始数据形态 ----------
  // 找到一条 run，里面的 request 消息确实携带 JSON 字符串
  let targetRun = null, requestMsg = null;
  outer: for (const r of runs) {
    const d = await api('GET', '/workers/' + WID + '/reviewer-runs/' + r.id);
    const msgs = (d && d.messages) || [];
    for (const m of msgs) {
      if (m && m.role === 'request' && typeof m.content === 'string' && m.content.trim().charCodeAt(0) === 91 /* [ */) {
        targetRun = d; requestMsg = m; break outer;
      }
    }
  }
  rec('B0', '后端存在 role=request 且 content 为 JSON 的消息', !!(requestMsg && targetRun),
    requestMsg ? 'runId=' + targetRun.run.id + ' content 头=' + JSON.stringify(requestMsg.content.slice(0, 50)) : '未找到');

  // ---------- 前端断言：弹窗里看 JSON 视图 ----------
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1200);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await page.waitForSelector('#committeeView .rv-run-item', { timeout: 20000 });
  await sleep(600);

  if (!targetRun) {
    console.log('跳过前端断言：无 request 消息可测');
  } else {
    // 关掉已有弹窗
    const opened = await page.evaluate(() => {
      const m = document.querySelector('#reviewerRunModal');
      return !!(m && m.classList.contains('active'));
    });
    if (opened) { await page.keyboard.press('Escape'); await sleep(600); }
    await page.click('.rv-run-item[data-run="' + targetRun.run.id + '"]');
    await page.waitForSelector('#reviewerRunModal', { state: 'visible', timeout: 10000 });
    await sleep(1200);

    // 找到该 run 的 #1 提交数据快照卡片里的 rt-returned.jv-wrap
    const probe = await page.evaluate(() => {
      // 锁定「内容」小标题后紧随的容器
      const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
      let jvWrap = null;
      for (const s of subs) {
        if (s.textContent.trim() === '内容' && s.nextElementSibling) {
          const nb = s.nextElementSibling;
          // request role 时显示成 .rt-returned.mono.jv-wrap；其它角色可能无 .jv-wrap
          if (nb.classList && nb.classList.contains('jv-wrap')) { jvWrap = nb; break; }
        }
      }
      if (!jvWrap) return { ok: false };
      const root = jvWrap.querySelector('.jv');
      const toggles = jvWrap.querySelectorAll('.jv-toggle');
      const firstHead = toggles[0];
      const firstCaret = firstHead ? firstHead.querySelector('.jv-caret') : null;
      const firstBody = firstHead ? firstHead.nextElementSibling : null;
      const keys = jvWrap.querySelectorAll('.jv-key');
      const nums = jvWrap.querySelectorAll('.jv-num');
      const strs = jvWrap.querySelectorAll('.jv-str');
      const nulls = jvWrap.querySelectorAll('.jv-null');
      const headText = firstHead ? firstHead.textContent.replace(/\s+/g, ' ').trim() : '';
      const bodyDisplay = firstBody ? getComputedStyle(firstBody).display : '';
      return {
        ok: true,
        jvFound: !!root,
        toggleCount: toggles.length,
        firstHeadText: headText,
        firstCaretText: firstCaret ? firstCaret.textContent.trim() : null,
        firstBodyInitialDisplay: bodyDisplay,
        keyCount: keys.length,
        numCount: nums.length,
        strCount: strs.length,
        nullCount: nulls.length,
      };
    });
    rec('B1', '弹窗内有 request 卡片，且定位到 .jv-wrap 容器',
      !!probe.ok, probe.ok ? 'toggle=' + probe.toggleCount : '未定位');
    rec('B2', '容器内有 .jv 根节点', !!(probe.ok && probe.jvFound),
      probe.ok ? 'found=' + probe.jvFound : 'n/a');
    rec('B3', '至少 1 个 .jv-toggle',
      !!(probe.ok && probe.toggleCount >= 1),
      probe.ok ? 'count=' + probe.toggleCount : 'n/a');
    rec('B4', '顶级 toggle 文字形如 [ N 项 ] / { N 键 }（▾ 开头）',
      !!(probe.ok && /\[\s*\d+\s*项\s*\]|\{\s*\d+\s*键\s*\}/.test(probe.firstHeadText || '')
        && (probe.firstCaretText === '▾' || probe.firstCaretText === '▸')),
      probe.ok ? 'head="' + probe.firstHeadText + '" caret=' + probe.firstCaretText : 'n/a');
    rec('B4b', '顶级 .jv-children 初始可见',
      !!(probe.ok && probe.firstBodyInitialDisplay !== 'none'),
      probe.ok ? 'display=' + probe.firstBodyInitialDisplay : 'n/a');

    // 折叠交互：点顶级 toggle 后 children 应为 display:none，再点复原
    const toggleState = await page.evaluate(async () => {
      const wrap = (() => {
        for (const s of document.querySelectorAll('#rrBody .rt-sub')) {
          if (s.textContent.trim() === '内容' && s.nextElementSibling
              && s.nextElementSibling.classList.contains('jv-wrap')) return s.nextElementSibling;
        }
        return null;
      })();
      if (!wrap) return { ok: false };
      const a = wrap.querySelector('.jv-toggle');
      const body = a.nextElementSibling;
      a.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await new Promise((r) => setTimeout(r, 50));
      const c1 = a.classList.contains('jv-open');
      const d1 = body.style.display;
      a.dispatchEvent(new MouseEvent('click', { bubbles: true }));
      await new Promise((r) => setTimeout(r, 50));
      const c2 = a.classList.contains('jv-open');
      const d2 = body.style.display;
      return { ok: true, c1, d1, c2, d2 };
    });
    rec('B5', '点 ▸ 后 children 收起 (display:none + 失 jv-open)',
      !!(toggleState.ok && toggleState.d1 === 'none' && toggleState.c1 === false),
      toggleState.ok ? JSON.stringify(toggleState) : '未触发');
    rec('B6', '再点 ▾ 复原 (jv-open + display 空)',
      !!(toggleState.ok && toggleState.c2 === true && (toggleState.d2 === '' || toggleState.d2 === 'block')),
      toggleState.ok ? JSON.stringify(toggleState) : 'n/a');

    rec('B7', 'JSON 视图里有键 / 标量（任意命中即过）',
      !!(probe.ok && (probe.keyCount > 0) && (probe.strCount + probe.numCount + probe.nullCount > 0)),
      probe.ok ? 'key=' + probe.keyCount + ' str=' + probe.strCount + ' num=' + probe.numCount + ' null=' + probe.nullCount : 'n/a');

    // 额外：把每一个 jv-toggle 的 raw text 拉出来，证明对象项走 { N 键 } 而非 [ N 项 ]
    const allToggles = await page.evaluate(() => {
      const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
      for (const s of subs) {
        if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
          const wrap = s.nextElementSibling;
          return [...wrap.querySelectorAll('.jv-toggle')].map((a) => a.textContent.replace(/\s+/g, ' ').trim());
        }
      }
      return [];
    });
    const hasObjBrace = allToggles.some((t) => /\u007B\s*\d+\s*\u952e\s*\u007D/.test(t));
    const hasArrBracket = allToggles.some((t) => /\u005B\s*\d+\s+\u9879\s*\u005D/.test(t));
    rec('B8', '对象项 toggle 用 { N 键 }，数组项 toggle 用 [ N 项 ]（类型符号正确）',
      allToggles.length >= 2 && hasObjBrace && hasArrBracket,
      'toggles=' + JSON.stringify(allToggles));

    // ── 复制按钮 ──
    // 升级到带 clipboard 权限的 context（以便 readText 验证）
    await browser.close();
    const browser2 = await chromium.launch({
      executablePath: CHROME, headless: true,
      args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
    });
    const ctx = await browser2.newContext({ permissions: ['clipboard-read', 'clipboard-write'] });
    const page2 = await ctx.newPage();
    const err2 = [];
    page2.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) err2.push('CONSOLE: ' + t); } });
    page2.on('pageerror', (e) => err2.push('PAGEERROR: ' + e.message));
    page2.on('dialog', async (d) => { await d.accept(); });
    await page2.goto(BASE, { waitUntil: 'domcontentloaded' });
    await page2.waitForSelector('#workerList .wx-item', { timeout: 15000 });
    for (let i = 0; i < 30; i++) {
      const items = await page2.$$('#workerList .wx-item');
      for (const it of items) { const t = await it.textContent(); if (t && t.includes(worker.name)) { await it.click(); break; } }
      await sleep(250);
    }
    await sleep(1200);
    await page2.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
    await page2.waitForSelector('#committeeView .rv-run-item', { timeout: 20000 });
    await sleep(500);
    const opened2 = await page2.evaluate(() => document.querySelector('#reviewerRunModal')?.classList.contains('active'));
    if (opened2) { await page2.keyboard.press('Escape'); await sleep(500); }
    await page2.click('.rv-run-item[data-run="' + targetRun.run.id + '"]');
    await page2.waitForSelector('#reviewerRunModal', { state: 'visible', timeout: 10000 });
    await sleep(1200);

    // 「复制」按钮在折叠态父 .rt-card-body 是 display:none → 几何尺寸为 0、不可点。
    // 先把 #1 卡片展开再断言按钮位置/复制/落盘。
    await page2.evaluate(() => {
      const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
      for (const s of subs) {
        if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
          const card = s.closest('.rt-card'); if (card) card.classList.remove('collapsed');
          return;
        }
      }
    });
    await sleep(200);

    const btnProbe = await page2.evaluate(() => {
      const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
      for (const s of subs) {
        if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
          const wrap = s.nextElementSibling;
          const btn = wrap.querySelector('.jv-copy');
          if (!btn) return { ok: false };
          const r = btn.getBoundingClientRect();
          const wr = wrap.getBoundingClientRect();
          return {
            ok: true,
            text: btn.textContent.replace(/\s+/g, ' ').trim(),
            title: btn.getAttribute('title'),
            dataLen: (btn.getAttribute('data-text') || '').length,
            btnTop: r.top, btnRight: r.right, btnW: r.width, btnH: r.height,
            wrapRight: wr.right, wrapTop: wr.top,
          };
        }
      }
      return { ok: false };
    });
    rec('B9', '可折叠 JSON 容器右上角有「复制」按钮（展开后）',
      !!(btnProbe.ok && btnProbe.text.includes('复制') && btnProbe.btnW > 0 && btnProbe.btnH > 0),
      btnProbe.ok ? 'text="' + btnProbe.text + '" dataLen=' + btnProbe.dataLen + ' size=' + btnProbe.btnW + 'x' + btnProbe.btnH : '未找到按钮');
    rec('B9b', '复制按钮位于容器右上角（top 偏小、right 偏大）',
      !!(btnProbe.ok && btnProbe.btnTop < btnProbe.wrapTop + 30
        && btnProbe.btnRight > btnProbe.wrapRight - 30),
      btnProbe.ok ? 'btnTop=' + Math.round(btnProbe.btnTop) + ' btnRight=' + Math.round(btnProbe.btnRight) + ' wrapRight=' + Math.round(btnProbe.wrapRight) : 'n/a');

    // 点击后：剪贴板内容 = pretty JSON（首尾是 [ 或 {，且每行两个空格的缩进）；出现 .copy-tip「已复制」气泡
    const clickRes = await page2.evaluate(async () => {
      const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
      for (const s of subs) {
        if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
          const btn = s.nextElementSibling.querySelector('.jv-copy');
          if (!btn) return { ok: false };
          btn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
          await new Promise((r) => setTimeout(r, 250));
          const tip = btn.querySelector('.copy-tip');
          return {
            ok: true,
            tipText: tip ? tip.textContent : null,
            tipVisible: tip ? getComputedStyle(tip).visibility !== 'hidden' : false,
          };
        }
      }
      return { ok: false };
    });
    rec('B10', '点复制按钮后出现「已复制」气泡',
      !!(clickRes.ok && clickRes.tipText && /已复制/.test(clickRes.tipText)),
      clickRes.ok ? 'tip="' + clickRes.tipText + '"' : 'n/a');

    const clipText = await page2.evaluate(() => navigator.clipboard.readText().catch(() => ''));
    let clipPretty = false, clipHasRoot = false, clipHasRole = false;
    if (clipText) {
      // JSON.stringify 在 Windows 下输出 \r\n；断言正则兼容三种换行。
      // 缩进按层级累加（顶层 2 空格 + 子层 4 空格 + 子子层 6 空格…），用 {2,} 兼容。
      clipPretty = /(?:\r\n|\r|\n) {2,}"[^"\\\n]+":/.test(clipText);
      clipHasRoot = /^[\s]*[\[{]/.test(clipText);
      clipHasRole = clipText.includes('"role"');
    }
    rec('B11', '剪贴板内容是 pretty JSON（首尾 [ 或 {、2+ 空格缩进、含原 "role" 等键）',
      clipPretty && clipHasRoot && clipHasRole,
      'len=' + clipText.length + ' head=' + JSON.stringify(clipText.slice(0, 60)));

    await page2.evaluate(() => {
      const subs = [...document.querySelectorAll('#rrBody .rt-sub')];
      for (const s of subs) {
        if (s.textContent.trim() === '内容' && s.nextElementSibling?.classList?.contains('jv-wrap')) {
          const card = s.closest('.rt-card'); if (card) card.classList.remove('collapsed');
          const wrap = s.nextElementSibling;
          wrap.querySelectorAll('.jv-toggle').forEach((a) => {
            const body = a.nextElementSibling;
            if (body?.classList?.contains('jv-children') && !a.classList.contains('jv-open')) {
              a.classList.add('jv-open');
              const caret = a.querySelector('.jv-caret'); if (caret) caret.textContent = '▾';
              body.style.display = '';
            }
          });
          card?.scrollIntoView({ block: 'start' });
          return;
        }
      }
    });
    await sleep(400);
    await shot(page2, 'jv_view_open', { fullPage: false });
    await browser2.close();
  }

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'JV_VIEW_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'JV_VIEW_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
