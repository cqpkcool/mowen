/**
 * e2e：P1-1 修复重连重复渲染 —— 切回正在生产的 worker 不出现重复气泡。
 *
 * 复现条件（R-1）：主任务已 done 并 finalized、评审反馈(user_msg, source=reviewer)已落库、
 * 评审修订子任务仍在生产窗口内（producing=true）时，把视图从 worker A 切到 worker B 再切回 A。
 * 服务端 consumeStream 在 producing 态下发 reset + history(截断到末条 user) + 缓冲重放：
 *   - 旧逻辑 SubscribeAndReplay 重放「已完成主任务」的 delta → 主任务助手气泡被重流一遍 → 重复气泡(2 个)。
 *   - 新逻辑 SubscribeAndReplayFrom 跳过已 finalized 任务的事件 → 仅历史帧含主任务 → 1 个。
 *
 * 注意：评审员反馈(user_msg)前端已按「同源+同内容」去重（onUserMsgFrame），无论新旧逻辑都只出现 1 个，
 * 故本用例的「重复」判别器是【主任务助手气泡数量】—— 2 = 旧逻辑有 bug，1 = 新逻辑已修复。
 *
 * 断言（真机 + 浏览器渲染）：
 *   S1  切回 worker A 后，主任务助手气泡（含"已完成初版实现"）恰好 1 个（无重复渲染）。
 *   S2  评审反馈气泡（含"首轮私审发现问题"）≥ 1 个（评审闭环正常产出反馈）。
 *   S3  评审周期最终 approved（闭环完整跑通）。
 *   S4  无前端 console / page 错误。
 *
 * 前置：假模型端点(WORKER_DELAY_MS 拉长修订窗口) + 服务实例已启动（见 run_review_switch_render.sh）。
 * 用法：PORT=18175 FAKE=http://127.0.0.1:18996 node e2e/verify_review_switch_render.js
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18175';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18996';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const MARKER = '重连渲染标记' + RUNID.toUpperCase();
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

// 计数：聊天区含某子串的气泡数量（按 .tmsg 节点）。
async function countBubblesWith(page, substr) {
  return page.evaluate((s) => {
    const nodes = [...document.querySelectorAll('#chatBody .tmsg')];
    return nodes.filter((n) => (n.textContent || '').includes(s)).length;
  }, substr);
}

// 是否出现「评审员反馈」气泡（reviewer round1 FAIL → 修订子任务已建、主任务已 finalized、生产窗口仍开）。
// 该气泡文本含首轮 findings 的 reason（"首轮私审发现问题"），是进入「重复渲染窗口」的精确信号。
// 注：round1 FAIL 的状态气泡 decision=fail（非 exhausted），前端渲染为"评审结束"，不出现"评审未通过"，
// 故不能直接用"评审未通过"判定；用评审员反馈气泡文本最稳。
async function sawFeedback(page) {
  return page.evaluate(() =>
    [...document.querySelectorAll('#chatBody .tmsg')].some((n) => /首轮私审发现问题/.test(n.textContent || '')));
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  // worker A：主任务 + 评审员（F1P → 首轮 FAIL、修订后 PASS）。
  const workerA = await api('POST', '/workers', {
    name: '重连员工A-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_switch_render/wsA',
    systemPrompt: '你是一名开发员工，按用户要求完成实现任务。',
    modelConfig: mc('worker-model'),
  });
  const WID_A = workerA.id;
  console.log('workerA =', WID_A);

  // worker B：仅作切换目标（不提交任务）。
  const workerB = await api('POST', '/workers', {
    name: '重连员工B-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/review_switch_render/wsB',
    systemPrompt: '你是一名开发员工。',
    modelConfig: mc('worker-model'),
  });
  const WID_B = workerB.id;
  console.log('workerB =', WID_B);

  const rev = await api('POST', '/workers/' + WID_A + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true,
    modelConfig: mc('ev-reviewer'), maxRevisions: 3,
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
  await selectWorker(page, workerA.name);
  await sleep(1200);

  await page.click('#chatInput');
  await page.fill('#chatInput', MARKER + ' 请写一个 demo.py，实现 sum_even(nums)');
  await page.click('#btnSend');
  console.log('已提交：', MARKER);

  // 轮询至「评审员反馈」气泡出现（reviewer round1 FAIL → 修订窗口即将打开，主任务已 finalized、生产窗口仍开）。
  let sawFail = false;
  for (let i = 0; i < 120; i++) {
    if (await sawFeedback(page)) { sawFail = true; break; }
    await sleep(500);
  }
  console.log('sawFeedback =', sawFail);
  if (!sawFail) {
    rec('S2', '评审反馈气泡出现（已进入修订/重复渲染窗口）', false, '未在窗口内捕获评审员反馈气泡');
  }

  // 切到 worker B 再切回 worker A —— 此时修订子任务仍在生产窗口内（WORKER_DELAY_MS 拉长）。
  console.log('→ 切到 worker B');
  await selectWorker(page, workerB.name);
  await sleep(600);
  console.log('→ 切回 worker A');
  await selectWorker(page, workerA.name);

  // 等 SSE reset+history+重放 冲刷进 DOM（修订窗口仍开，重复渲染若存在已落地）。
  await sleep(2500);

  const mainCount = await countBubblesWith(page, '已完成初版实现');
  const feedbackCount = await countBubblesWith(page, '首轮私审发现问题');
  console.log('切回后：主任务助手气泡数 =', mainCount, '| 评审反馈气泡数 =', feedbackCount);

  rec('S1', '切回正在生产的 worker A 后主任务助手气泡不重复（恰好 1 个）', mainCount === 1,
    '主任务助手气泡数 = ' + mainCount + '（期望 1；2 表示重连重复渲染未修复）');
  if (sawFail) {
    rec('S2', '评审反馈气泡出现（已进入修订/重复渲染窗口）', feedbackCount >= 1,
      '评审反馈气泡数 = ' + feedbackCount);
  }

  // 等评审周期结束（修订 + round2 PASS → approved）。
  let cycleStatus = null;
  for (let i = 0; i < 60; i++) {
    try {
      const view = await api('GET', '/workers/' + WID_A + '/committee');
      cycleStatus = view && view.cycle && view.cycle.status;
    } catch (e) { /* 未就绪 */ }
    if (cycleStatus === 'approved' || cycleStatus === 'exhausted' || cycleStatus === 'errored') break;
    await sleep(1000);
  }
  console.log('cycleStatus =', cycleStatus);
  rec('S3', '评审周期最终 approved（闭环完整跑通）', cycleStatus === 'approved',
    'cycle = ' + cycleStatus);

  await shot(page, 'review_switch_render');
  await browser.close();

  rec('S4', '无前端 console / page 错误', errors.length === 0,
    errors.length ? JSON.stringify(errors.slice(0, 5)) : 'no errors');

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'REVIEW_SWITCH_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'REVIEW_SWITCH_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
      + failed.map((f) => f.id).join(','));
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
