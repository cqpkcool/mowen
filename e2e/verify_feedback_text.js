/**
 * e2e：评审反馈文案 —— 像人发消息，不带任何系统/模板抬头。
 *
 * 背景：评审 FAIL 后回给员工的修订反馈原先长这样：
 *       评审未通过，请修订：首轮私审发现问题，未达标。
 *       具体问题：
 *       - src/main.go:12 空指针未判空…
 *       「评审未通过，请修订：」「具体问题：」这两行是系统模板抬头（见用户截图红框），
 *       读起来像机器通知而不是人发的消息，需要去掉。
 *
 * 新形态（composeSingleFeedback）：
 *       <评审员的一句结论>
 *
 *       - file:line issue
 *       - file:line issue   （≤3 条）
 *
 * 断言：
 *   B1  确实产生了评审反馈（source=reviewer 的续改任务带 userText）。
 *   B2  不含任何模板抬头（评审未通过 / 请修订 / 具体问题 / 评审反馈 / 暂无具体定位）。
 *   B3  首行即评审员的一句结论（非空、不是系统话术、不以列表符开头）。
 *   B4  结论与意见之间空一行；意见 ≤3 条且每条都是「- file:line issue」。
 *   B5  不含评审员私审原文（VERDICT / FINDINGS / REASON）。
 *   B6  浏览器聊天区把它渲染成**用户气泡**（.tmsg.user .bubble），且内容以结论开头。
 *   B7  长度精简（< 600 字符）。
 *
 * 前置：假模型端点（REVIEW_SCRIPT_fb-reviewer=F1P）+ 服务实例已启动。
 * 用法：node e2e/verify_feedback_text.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18171';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18998';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '反馈标记' + RUNID.toUpperCase();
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
  try { json = JSON.parse(text); } catch (e) { /* 非 JSON */ }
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
    name: '反馈员工-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/feedback_text/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  // F1P：首轮 FAIL（带 2 条 file:line 意见）→ 员工续改 → 复审 PASS。
  // 于是必然产生一条「评审反馈」消息，正是本次要校验文案的对象。
  const rev = await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true,
    modelConfig: mc('fb-reviewer'), maxRevisions: 3,
  });
  console.log('reviewer =', rev.id);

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
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 等评审闭环收口（至少 2 个跑次：审原提交 + 审修订子任务）
  let runs = [], cycleStatus = null, feedback = null;
  for (let i = 0; i < 150; i++) {
    try {
      const rv = await api('GET', '/workers/' + WID + '/reviewer-runs');
      runs = (rv && rv.runs) || [];
      const view = await api('GET', '/workers/' + WID + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
      if (runs.length >= 2) {
        for (const r of runs) {
          const d = await api('GET', '/workers/' + WID + '/reviewer-runs/' + r.id);
          if (d && d.task && d.task.source === 'reviewer' && String(d.task.userText || '').trim()) {
            feedback = String(d.task.userText);
            break;
          }
        }
      }
      if (feedback && (cycleStatus === 'approved' || cycleStatus === 'rejected'
        || cycleStatus === 'exhausted' || cycleStatus === 'errored')) break;
    } catch (e) { /* 接口未就绪 */ }
    await sleep(1000);
  }
  console.log('cycle =', cycleStatus, 'runs =', runs.length);
  console.log('feedback =\n-----8<-----\n' + String(feedback) + '\n-----8<-----');

  if (!feedback) {
    rec('B1', '产生评审反馈（source=reviewer 的续改任务带 userText）', false, '未捕获到任何评审反馈');
    await browser.close();
    console.log('\nFEEDBACK_TEXT_FAIL  ' + '0 PASS / 1 FAIL');
    process.exit(1);
  }
  rec('B1', '产生评审反馈（source=reviewer 的续改任务带 userText）', true, '长度 ' + feedback.length);

  // B2：不含任何模板抬头（用户截图里框掉的两行）
  const BANNED = ['评审未通过', '请修订', '具体问题', '评审反馈', '暂无具体定位', '以下问题需要修改'];
  const hitBanned = BANNED.filter((w) => feedback.includes(w));
  rec('B2', '不含「评审未通过，请修订：/具体问题：」等模板抬头',
    hitBanned.length === 0, hitBanned.length ? '命中禁用词：' + hitBanned.join(',') : '（无）');

  // B3：首行即评审员的一句结论
  const lines = feedback.split('\n');
  const first = (lines[0] || '').trim();
  rec('B3', '首行即评审员的一句结论（非空、不以列表符/系统话术开头）',
    first.length > 0 && !/^[-•*]/.test(first) && !BANNED.some((w) => first.includes(w)),
    '首行 = ' + JSON.stringify(first));

  // B4：结论后空一行接「- file:line issue」清单，≤3 条
  const opLines = lines.filter((l) => /^\s*-\s+/.test(l));
  rec('B4a', '结论与意见之间空一行', /\S.*\n\s*\n\s*- /.test(feedback),
    JSON.stringify(feedback.slice(0, 120)));
  rec('B4b', '意见条数 1..3（需求：最多 3 条）',
    opLines.length >= 1 && opLines.length <= 3, '条数 = ' + opLines.length);
  rec('B4c', '每条意见都是「- file:line issue」定位',
    opLines.length > 0 && opLines.every((l) => /^\s*-\s+\S+:\d+\s+\S/.test(l)),
    JSON.stringify(opLines));

  // B5：不含评审员私审原文
  rec('B5', '不含评审员私审原文（VERDICT / FINDINGS / REASON）',
    !/VERDICT|FINDINGS|REASON/.test(feedback),
    '命中 = ' + ((feedback.match(/VERDICT|FINDINGS|REASON/g) || []).join(',') || '（无）'));

  // B7：长度精简
  rec('B7', '反馈简短（< 600 字符）', feedback.length < 600, '长度 = ' + feedback.length);

  // B6：浏览器里渲染成用户气泡，且内容以结论开头（像人发的一条消息）
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1500);
  const bubbles = await page.evaluate(() =>
    [...document.querySelectorAll('.tmsg.user .bubble')].map((e) => String(e.textContent || '').trim()));
  const match = bubbles.find((b) => b.includes(first));
  rec('B6a', '聊天区把反馈渲染成用户气泡（.tmsg.user .bubble）', !!match,
    match ? '命中气泡首 60 字 = ' + JSON.stringify(match.slice(0, 60)) : '气泡 = ' + JSON.stringify(bubbles));
  // 注意：气泡按行拆成独立行元素渲染，textContent 拼接后不含 '\n'，
  // 故这里只能校验「以结论开头」，不能按 '\n' 切首行。
  rec('B6b', '气泡内容以结论开头（不是系统通知口吻）',
    !!match && match.indexOf(first) === 0,
    match ? '气泡全文 = ' + JSON.stringify(match) : '无命中');

  await shot(page, 'feedback_text');
  await browser.close();

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'FEEDBACK_TEXT_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'FEEDBACK_TEXT_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
