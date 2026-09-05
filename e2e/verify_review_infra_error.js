// 验证「评审模型调用失败（模型配置/基础设施问题）」的终止策略（需求第十节）：
//   - 评审员模型端点返 500（REVIEW_SCRIPT=ERR）→ 评审调用失败；
//   - 闭环节点不把它伪装成 VERDICT:FAIL、不 ContinueTask 回写员工；
//   - cycle 进入 errored 终态，真实错误随裁决 opinionText 落库并在委员会面板以红字「调用失败」展示；
//   - 员工不收到任何 reviewer 来源的修订反馈任务。
// 前置：FAKE_PORT 的假模型端点以 REVIEW_SCRIPT_chain-reviewer=ERR 启动；MERGE_PORT 的服务实例已启动。
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');
const PORT = process.env.PORT || '18131';
const FAKE = 'http://127.0.0.1:' + (process.env.FAKE_PORT || '18999') + '/v1';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const sleep = ms => new Promise(r => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method, headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const j = await res.json();
  if (!res.ok || j.ok === false) throw new Error(method + ' ' + path + ' -> ' + res.status + ' ' + JSON.stringify(j).slice(0, 300));
  return j.data || {};
}
async function selectWorker(page, name) {
  for (let i = 0; i < 30; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) {
      const t = await it.textContent();
      if (t && t.includes(name)) { await it.click(); return true; }
    }
    await sleep(200);
  }
  return false;
}

(async () => {
  const MC = { provider: 'openai', model: 'chain-worker', baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048 };
  const MC_REV = { provider: 'openai', model: 'chain-reviewer', baseUrl: FAKE, apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048 };

  // worker-studio 合并后：直接建员工，并在员工名下建评审员（无需工作室）。
  const worker = await api('POST', '/workers', {
    name: '错误员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/rev_err/ws', modelConfig: MC,
  });
  const WID = worker.id;
  console.log('worker =', WID);
  await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审官', role: '评审', enabled: true, modelConfig: MC_REV, maxRevisions: 3,
  });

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
  await selectWorker(page, worker.name);
  await sleep(1200);

  // 发消息 → 员工完成 → 评审触发（评审员调用假端点返 500）
  await page.click('#chatInput');
  await page.fill('#chatInput', '请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');

  // 轮询委员会面板：等待 cycle 进入 errored 终态（或超时）
  let cycle = null, verdictErr = false, opinionText = '';
  for (let i = 0; i < 120; i++) {
    try {
      const view = await api('GET', '/workers/' + WID + '/committee');
      if (view && view.cycle && view.cycle.status) {
        cycle = view.cycle;
        const rounds = view.rounds || [];
        for (const r of rounds) {
          for (const v of (r.verdicts || [])) {
            if (v.verdict === 'error') { verdictErr = true; opinionText = v.opinionText || ''; }
          }
        }
        if (cycle.status === 'errored' || verdictErr) break;
      }
    } catch (e) { /* 中途接口可能还没就绪 */ }
    await sleep(1000);
  }

  // 后端证据：session 任务列表里不应出现 reviewer 来源的修订反馈任务
  let tasksJson = null, reviewerTaskCount = -1;
  try {
    const sessions = await api('GET', '/workers/' + WID + '/sessions');
    const list = sessions.sessions || sessions.list || (Array.isArray(sessions) ? sessions : []);
    const sid = list.length ? (list[0].id || list[0].sessionId) : null;
    if (sid) {
      tasksJson = await api('GET', '/workers/' + WID + '/session-tasks?sessionId=' + encodeURIComponent(sid));
      if (Array.isArray(tasksJson)) {
        reviewerTaskCount = tasksJson.filter(t => t.source === 'reviewer').length;
      }
    }
  } catch (e) { tasksJson = { error: String(e.message || e) }; }

  // 前端证据：委员会面板展示「调用失败」红字 + err-note
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(800);
  await selectWorker(page, worker.name);
  await sleep(1500);
  // 展开委员会面板
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await sleep(800);
  // 面板改造后：审批记录挂在**每个委员卡片**下（.rv-run-item），点某次跑次弹明细窗看完整调用过程。
  const dom = await page.evaluate(() => {
    const pills = [...document.querySelectorAll('.committee-view .mrole')].map(e => e.textContent.trim());
    const items = [...document.querySelectorAll('.committee-view .rv-run-item')];
    const fail = items.find(el => (el.textContent || '').includes('调用失败'));
    return {
      hasCallFailPill: pills.includes('调用失败'),
      runItems: items.length,
      hasFailRun: !!fail,
      runId: fail ? fail.getAttribute('data-run') : null,
      pills: pills.slice(0, 12),
      cycleStatusText: document.body.textContent.includes('errored'),
    };
  });
  // 点开「调用失败」那次跑次 → 明细弹窗里应能看到真实错误（HTTP 500 原文）
  let errNoteText = '';
  if (dom.runId) {
    await page.click('.rv-run-item[data-run="' + dom.runId + '"]').catch(() => {});
    await sleep(1800);
    errNoteText = await page.evaluate(() => {
      const b = document.querySelector('#rrBody');
      return b ? String(b.textContent || '').slice(0, 400) : '(no #rrBody)';
    });
  } else {
    errNoteText = '(no fail run item)';
  }
  dom.errNoteText = errNoteText;

  const pass = !!cycle && cycle.status === 'errored' && verdictErr &&
    reviewerTaskCount === 0 && dom.hasCallFailPill && /调用失败|HTTP 500|simulated config failure/.test(dom.errNoteText || '');

  const out = {
    cycleStatus: cycle ? cycle.status : null,
    verdictErr, opinionText,
    reviewerTaskCount,            // 期望 0：员工未收到评审修订反馈
    dom: { hasCallFailPill: dom.hasCallFailPill, runItems: dom.runItems, hasFailRun: dom.hasFailRun, runId: dom.runId, pills: dom.pills, errNoteText: dom.errNoteText },
    apiTasks: Array.isArray(tasksJson) ? tasksJson.map(t => ({ id: t.id, source: t.source })) : tasksJson,
    jsErrors: errors,
    pass,
  };
  console.log('REVIEW_INFRA_ERROR=' + JSON.stringify(out, null, 2));
  await shot(page, 'infra_error');
  await browser.close();
  process.exit(pass ? 0 : 1);
})().catch(e => { console.error('VERIFY_ERR', e); process.exit(1); });
