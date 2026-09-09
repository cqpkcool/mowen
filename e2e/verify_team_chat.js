// team Phase 2 编排 E2E：创建 2 名员工（假模型）→ 建团队 → 派发需求 → 校验成员产出与 manager 汇总。
// 用法：PORT=18131 FAKE=http://127.0.0.1:18996 node e2e/verify_team_chat.js
const { chromium } = require('playwright');

const PORT = process.env.PORT || '18131';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18996';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function assert(cond, msg) {
  if (!cond) throw new Error(msg || 'assertion failed');
}

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const j = await res.json().catch(() => ({}));
  if (!j.ok) throw new Error(method + ' ' + path + ' 失败: ' + JSON.stringify(j));
  return j.data;
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  // 1) 建两名员工（假模型，各自独立模型配置）
  const w1 = await api('POST', '/workers', {
    name: 'tc-mgr-' + Date.now(), role: 'assistant', mode: 'assistant',
    systemPrompt: '你是团队 Manager。', modelConfig: mc('worker-model'),
  });
  const w2 = await api('POST', '/workers', {
    name: 'tc-dev-' + Date.now(), role: 'dev', mode: 'assistant',
    systemPrompt: '你是开发成员。', modelConfig: mc('worker-model'),
  });
  assert(w1 && w1.id && w2 && w2.id, '员工创建失败');

  // 2) 建团队 + 加成员（首个成员 w1 自动成为 manager）
  const team = await api('POST', '/teams', { name: 'tc-team-' + Date.now(), description: '编排 e2e' });
  assert(team && team.id, '团队创建失败');
  await api('POST', '/teams/' + team.id + '/members', { workerId: w1.id, roleInTeam: 'lead', priority: 10 });
  await api('POST', '/teams/' + team.id + '/members', { workerId: w2.id, roleInTeam: 'dev', priority: 5 });
  const detail = await api('GET', '/teams/' + team.id);
  assert(detail.managerWorkerId === w1.id, '首个成员应自动成为 manager');

  // 3) 无成员团队应被拒绝（用第二个空团队验证 400）
  const emptyTeam = await api('POST', '/teams', { name: 'tc-empty-' + Date.now() });
  const badRes = await fetch(API + '/teams/' + emptyTeam.id + '/chat', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hi' }),
  });
  const badJson = await badRes.json().catch(() => ({}));
  assert(badJson.ok === false, '无 manager 的团队派发应被拒绝');
  assert(String(badJson.message || '').indexOf('Manager') >= 0, '拒绝原因应提示 Manager，实际: ' + badJson.message);

  // 4) UI 流程
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1360, height: 820 } });
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', e => errors.push(e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(800);

  await page.click('#tsMenuBtn');
  await page.waitForTimeout(300);
  await page.click('#tsMenuTeams');
  await page.waitForTimeout(1200);

  // 选中目标团队
  await page.evaluate((id) => {
    const cards = document.querySelectorAll('#teamList .team-card');
    for (const c of cards) if (c.getAttribute('data-id') === id || c.dataset.id === id) { c.click(); return; }
  }, team.id);
  // 卡片可能没有 data-id，退化为按名称点击
  const selected = await page.evaluate((id) => {
    return document.querySelector('#teamDetail') && !document.querySelector('#teamDetail').hidden;
  }, team.id);
  if (!selected) {
    await page.evaluate((name) => {
      const cards = document.querySelectorAll('#teamList .team-card');
      for (const c of cards) if ((c.textContent || '').indexOf(name) >= 0) { c.click(); return; }
    }, team.name);
  }
  await page.waitForTimeout(800);

  // 打开团队对话弹窗
  await page.click('#teamChatBtn');
  await page.waitForTimeout(500);
  const modalOpen = await page.evaluate(() => {
    const m = document.getElementById('teamChatModal');
    return m ? m.classList.contains('active') : false;
  });
  assert(modalOpen === true, '点击「与团队对话」应打开团队对话弹窗');
  const meta = await page.evaluate(() => document.getElementById('tcTeamMeta').textContent);
  assert(meta.indexOf('Manager') >= 0, '弹窗应显示 Manager 信息，实际: ' + meta);

  // 派发
  await page.fill('#tcInput', '实现登录页');
  await page.click('#tcSendBtn');
  await page.waitForFunction(() => {
    const s = document.getElementById('tcStatus');
    return s && /已完成|失败|已取消/.test(s.textContent || '');
  }, { timeout: 60000 });
  await page.waitForTimeout(500);

  const result = await page.evaluate(() => ({
    status: document.getElementById('tcStatus').textContent,
    items: [...document.querySelectorAll('#tcItems .tc-item')].map(e => ({
      name: String(e.querySelector('.tc-item-name')?.textContent || '').trim(),
      badge: String(e.querySelector('.tc-badge')?.textContent || '').trim(),
      out: String(e.querySelector('.tc-item-out')?.textContent || '').trim(),
    })),
    summaryShown: !document.getElementById('tcSummaryWrap').hidden,
    summary: String(document.getElementById('tcSummary').textContent || '').trim(),
  }));

  assert(result.items.length === 2, '应派发给 2 名成员，实际 ' + result.items.length);
  assert(result.items.every(i => i.badge === '已完成'), '成员应全部完成，实际: ' + JSON.stringify(result.items.map(i => i.badge)));
  assert(result.items.every(i => i.out.length > 0), '成员应有产出，实际: ' + JSON.stringify(result.items));
  assert(result.summaryShown === true, '应显示 Manager 汇总区');
  assert(result.summary.length > 0, 'Manager 汇总不应为空');
  console.log('  items =', JSON.stringify(result.items.map(i => ({ name: i.name, badge: i.badge, outLen: i.out.length }))));

  // 关闭弹窗
  await page.click('#tcCloseBtn');
  await page.waitForTimeout(400);
  const closed = await page.evaluate(() => {
    const m = document.getElementById('teamChatModal');
    return m ? !m.classList.contains('active') : true;
  });
  assert(closed === true, '关闭按钮应关闭团队对话弹窗');

  // 5) 历史 API 可回查
  const runs = await api('GET', '/teams/' + team.id + '/runs');
  assert(Array.isArray(runs) && runs.length === 1, '应有 1 条派发历史，实际 ' + (runs && runs.length));
  assert(runs[0].status === 'done', '派发状态应为 done，实际 ' + runs[0].status);
  assert(runs[0].itemCount === 2, 'itemCount 应为 2，实际 ' + runs[0].itemCount);
  const one = await api('GET', '/teams/runs/' + runs[0].id);
  assert(one.items && one.items.length === 2, '详情应含 2 条派发项');

  // 清理
  await api('DELETE', '/teams/' + emptyTeam.id);
  await api('DELETE', '/teams/' + team.id);
  await api('DELETE', '/workers/' + encodeURIComponent(w1.id));
  await api('DELETE', '/workers/' + encodeURIComponent(w2.id));

  if (errors.length) {
    console.error('CONSOLE_ERRORS:', JSON.stringify(errors.slice(0, 5)));
    throw new Error('页面出现控制台错误');
  }
  console.log('TEAM_CHAT_E2E_OK');
  await browser.close();
})().catch(e => {
  console.error('TEAM_CHAT_E2E_FAIL:', e.message);
  process.exit(1);
});
