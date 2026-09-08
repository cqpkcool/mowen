// team 模块端到端回归：创建员工 → 创建团队 → 添加/编辑/设 manager/移除成员 → 删除团队
// 同时覆盖设计文档 §7 验收标准 3/4 的 manager 自动推举与继任。
const { chromium } = require('playwright');

const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const CHROME = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';

function assert(cond, msg) {
  if (!cond) throw new Error(msg || 'assertion failed');
}

const meta = {
  manager: () => document.getElementById('teamManager').textContent,
  rows: () => document.querySelectorAll('#teamMembers .team-member').length,
  badges: () => document.querySelectorAll('#teamMembers .tm-manager-badge').length,
  card: () => {
    const c = document.querySelector('#teamList .team-card.active');
    return c ? c.querySelector('.team-card-count').textContent : null;
  }
};

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1360, height: 820 } });
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', e => errors.push(e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(800);

  // 先创建两名员工（团队 member 必须引用真实 worker；第二名用于测 manager 夺权/继任）
  const workerName = 'team-e2e-worker-' + Date.now();
  const worker2Name = workerName + '-b';
  const mkWorker = (name) => page.evaluate(async (n) => {
    return await window.api('POST', '/api/ai/workers', {
      name: n, role: 'dev', systemPrompt: 'e2e worker', mode: 'ask'
    });
  }, name);
  const worker = await mkWorker(workerName);
  const worker2 = await mkWorker(worker2Name);
  assert(worker && worker.id, '员工1 创建失败');
  assert(worker2 && worker2.id, '员工2 创建失败');

  // 打开团队面板
  await page.click('#tsMenuBtn');
  await page.waitForTimeout(300);
  await page.click('#tsMenuTeams');
  await page.waitForTimeout(1200);

  // 创建团队
  const teamName = 'team-e2e-' + Date.now();
  await page.click('#teamNewBtn');
  await page.waitForTimeout(400);
  await page.fill('#teamNameInput', teamName);
  await page.click('#teamSaveBtn');
  await page.waitForTimeout(1000);

  const cardCount0 = await page.evaluate(meta.card);
  assert(cardCount0 === '0 成员', '新建团队卡片成员数应为 0 成员，实际: ' + cardCount0);
  const mgr0 = await page.evaluate(meta.manager);
  assert(mgr0 === '（未设置）', '新建团队 manager 应为（未设置），实际: ' + mgr0);

  // ---- 添加成员1：首个成员应自动成为 manager（验收标准 3）----
  await page.click('#teamAddMemberBtn');
  await page.waitForTimeout(400);
  await page.selectOption('#tmWorkerInput', worker.id);
  await page.fill('#tmRoleInput', 'lead');
  await page.fill('#tmPriorityInput', '10');
  await page.click('#tmSaveBtn');
  await page.waitForTimeout(700);

  assert((await page.evaluate(meta.rows)) === 1, '添加后成员行应为 1');
  await page.waitForFunction(() => {
    const c = document.querySelector('#teamList .team-card.active');
    return c && c.querySelector('.team-card-count').textContent === '1 成员';
  }, { timeout: 5000 });
  assert((await page.evaluate(meta.card)) === '1 成员', '添加成员后卡片应为 1 成员');

  const mgr1 = await page.evaluate(meta.manager);
  assert(mgr1 === workerName, '首个成员应自动成为 manager，实际: ' + mgr1);
  assert((await page.evaluate(meta.badges)) === 1, '自动 manager 后应出现 1 个 badge');

  // ---- 添加成员2：已有 manager 时不自动夺权 ----
  await page.click('#teamAddMemberBtn');
  await page.waitForTimeout(400);
  await page.selectOption('#tmWorkerInput', worker2.id);
  await page.fill('#tmRoleInput', 'dev');
  await page.fill('#tmPriorityInput', '5');
  await page.click('#tmSaveBtn');
  await page.waitForTimeout(700);

  assert((await page.evaluate(meta.rows)) === 2, '第二名成员添加后应有 2 行');
  await page.waitForFunction(() => {
    const c = document.querySelector('#teamList .team-card.active');
    return c && c.querySelector('.team-card-count').textContent === '2 成员';
  }, { timeout: 5000 });
  const mgr2 = await page.evaluate(meta.manager);
  assert(mgr2 === workerName, '已有 manager 时新增成员不应夺权，实际: ' + mgr2);

  // ---- 编辑成员2 ----
  await page.click('#teamMembers .team-member[data-worker-id="' + worker2.id + '"] .tm-action[title="编辑成员"]');
  await page.waitForTimeout(400);
  const editTitle = await page.evaluate(() => document.getElementById('teamMemberTitle').textContent);
  const workerDisabled = await page.evaluate(() => document.getElementById('tmWorkerInput').disabled);
  assert(editTitle === '编辑成员', '弹窗标题应为编辑成员，实际: ' + editTitle);
  assert(workerDisabled === true, '编辑模式下员工下拉应禁用');
  await page.fill('#tmRoleInput', 'senior');
  await page.fill('#tmPriorityInput', '8');
  await page.click('#tmSaveBtn');
  await page.waitForTimeout(700);
  const roleAfterEdit = await page.evaluate(
    (id) => document.querySelector('#teamMembers .team-member[data-worker-id="' + id + '"] .tm-role').textContent,
    worker2.id);
  assert(roleAfterEdit === 'senior', '编辑后角色应为 senior，实际: ' + roleAfterEdit);

  // ---- 手动设为 manager（成员2）----
  await page.click('#teamMembers .team-member[data-worker-id="' + worker2.id + '"] .tm-action[title="设为 Manager"]');
  await page.waitForTimeout(700);
  const mgr3 = await page.evaluate(meta.manager);
  assert(mgr3 === worker2Name, '手动设置后 manager 应为员工2，实际: ' + mgr3);
  assert((await page.evaluate(meta.badges)) === 1, '任意时刻只应有 1 个 manager badge');

  // ---- 与团队对话：关闭团队面板并切换到 manager worker ----
  await page.click('#teamChatBtn');
  await page.waitForTimeout(1200);
  const afterChat = await page.evaluate(() => {
    var m = document.getElementById('teamModal');
    return {
      modalActive: m ? m.classList.contains('active') : null,
      chatHeader: document.getElementById('chatHeaderText')
        ? document.getElementById('chatHeaderText').textContent
        : (document.querySelector('.chat-title') ? document.querySelector('.chat-title').textContent : '(none)')
    };
  });
  assert(afterChat.modalActive === false, '点击与团队对话后团队面板应关闭');
  assert(afterChat.chatHeader.indexOf(worker2Name) >= 0, '聊天标题应包含 manager 员工名，实际: ' + afterChat.chatHeader);

  // 重新打开团队面板继续后续清理
  await page.click('#tsMenuBtn');
  await page.waitForTimeout(300);
  await page.click('#tsMenuTeams');
  await page.waitForTimeout(1200);

  // ---- 移除 manager（成员2）：应自动继任给剩余 priority 最高者（成员1，验收标准 4）----
  await page.click('#teamMembers .team-member[data-worker-id="' + worker2.id + '"] .tm-remove');
  await page.waitForTimeout(800);
  assert((await page.evaluate(meta.rows)) === 1, '移除后成员行应为 1');
  const mgr4 = await page.evaluate(meta.manager);
  assert(mgr4 === workerName, '移除 manager 后应自动继任给剩余成员，实际: ' + mgr4);
  assert((await page.evaluate(meta.badges)) === 1, '继任后应有 1 个 manager badge');

  // ---- 移除最后一名成员：manager 应置空 ----
  await page.click('#teamMembers .team-member[data-worker-id="' + worker.id + '"] .tm-remove');
  await page.waitForTimeout(800);
  assert((await page.evaluate(meta.rows)) === 0, '移除后成员行应为 0');
  const mgr5 = await page.evaluate(meta.manager);
  assert(mgr5 === '（未设置）', '无成员时 manager 应置空，实际: ' + mgr5);

  // ---- 删除团队 ----
  await page.click('#teamDeleteBtn');
  await page.waitForTimeout(300);
  await page.evaluate(() => {
    const btns = document.querySelectorAll('.btn');
    for (const b of btns) if (b.textContent.indexOf('确定') >= 0) { b.click(); break; }
  });
  await page.waitForTimeout(800);
  const activeCard = await page.evaluate(() => document.querySelector('#teamList .team-card.active'));
  assert(!activeCard, '团队删除后 active 卡片应消失');

  // 清理员工（先清空成员引用后即可删除，RESTRICT 预检不再命中）
  await page.evaluate(async (ids) => {
    for (const id of ids) await window.api('DELETE', '/api/ai/workers/' + encodeURIComponent(id));
  }, [worker.id, worker2.id]);

  if (errors.length) {
    console.error('CONSOLE_ERRORS:', JSON.stringify(errors));
    throw new Error('页面出现控制台错误');
  }
  console.log('TEAM_E2E_OK');
  await browser.close();
})().catch(e => {
  console.error('TEAM_E2E_FAIL:', e.message);
  process.exit(1);
});
