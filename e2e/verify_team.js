// team 模块端到端回归：创建员工 → 创建团队 → 添加/编辑/设 manager/移除成员 → 删除团队
const { chromium } = require('playwright');

const BASE = process.env.BASE || 'http://127.0.0.1:8080';
const CHROME = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';

function assert(cond, msg) {
  if (!cond) throw new Error(msg || 'assertion failed');
}

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1360, height: 820 } });
  const errors = [];
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', e => errors.push(e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(800);

  // 先创建一名员工（团队 member 必须引用真实 worker）
  const workerName = 'team-e2e-worker-' + Date.now();
  const worker = await page.evaluate(async (name) => {
    const res = await window.api('POST', '/api/ai/workers', {
      name: name,
      role: 'dev',
      systemPrompt: 'e2e worker',
      mode: 'ask'
    });
    return res;
  }, workerName);
  assert(worker && worker.id, '员工创建失败');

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

  const cardCount0 = await page.evaluate(() => {
    const c = document.querySelector('#teamList .team-card.active');
    return c ? c.querySelector('.team-card-count').textContent : null;
  });
  assert(cardCount0 === '0 成员', '新建团队卡片成员数应为 0 成员，实际: ' + cardCount0);

  // 添加成员
  await page.click('#teamAddMemberBtn');
  await page.waitForTimeout(400);
  await page.selectOption('#tmWorkerInput', { index: 0 });
  await page.fill('#tmRoleInput', 'lead');
  await page.fill('#tmPriorityInput', '10');
  await page.click('#tmSaveBtn');
  await page.waitForTimeout(700);

  const memberRows1 = await page.evaluate(() => document.querySelectorAll('#teamMembers .team-member').length);
  assert(memberRows1 === 1, '添加后成员行应为 1，实际: ' + memberRows1);

  // 等待列表卡片计数刷新（saveMember 会触发 loadTeams 异步重渲染）
  await page.waitForFunction(() => {
    const c = document.querySelector('#teamList .team-card.active');
    return c && c.querySelector('.team-card-count').textContent === '1 成员';
  }, { timeout: 5000 });
  const cardCount1 = await page.evaluate(() => {
    const c = document.querySelector('#teamList .team-card.active');
    return c ? c.querySelector('.team-card-count').textContent : null;
  });
  assert(cardCount1 === '1 成员', '添加成员后卡片成员数应为 1 成员，实际: ' + cardCount1);

  // 编辑成员
  await page.click('#teamMembers .tm-action[title="编辑成员"]');
  await page.waitForTimeout(400);
  const editTitle = await page.evaluate(() => document.getElementById('teamMemberTitle').textContent);
  const workerDisabled = await page.evaluate(() => document.getElementById('tmWorkerInput').disabled);
  assert(editTitle === '编辑成员', '弹窗标题应为编辑成员，实际: ' + editTitle);
  assert(workerDisabled === true, '编辑模式下员工下拉应禁用');
  await page.fill('#tmRoleInput', 'senior');
  await page.fill('#tmPriorityInput', '8');
  await page.click('#tmSaveBtn');
  await page.waitForTimeout(700);

  const roleAfterEdit = await page.evaluate(() => document.querySelector('#teamMembers .tm-role').textContent);
  assert(roleAfterEdit === 'senior', '编辑后角色应为 senior，实际: ' + roleAfterEdit);

  // 设为 manager
  await page.click('#teamMembers .tm-action[title="设为 Manager"]');
  await page.waitForTimeout(700);
  const managerMeta = await page.evaluate(() => document.getElementById('teamManager').textContent);
  const badgeCount = await page.evaluate(() => document.querySelectorAll('#teamMembers .tm-manager-badge').length);
  assert(managerMeta === workerName, 'manager meta 应更新为员工名，实际: ' + managerMeta);
  assert(badgeCount === 1, '设为 manager 后应出现 1 个 badge，实际: ' + badgeCount);

  // 与团队对话：关闭团队面板并切换到 manager worker
  await page.click('#teamChatBtn');
  await page.waitForTimeout(1200);
  const afterChat = await page.evaluate(() => {
    var m = document.getElementById('teamModal');
    return {
      modalActive: m ? m.classList.contains('active') : null,
      chatHeader: document.getElementById('chatHeaderText') ? document.getElementById('chatHeaderText').textContent : (document.querySelector('.chat-title') ? document.querySelector('.chat-title').textContent : '(none)')
    };
  });
  assert(afterChat.modalActive === false, '点击与团队对话后团队面板应关闭');
  assert(afterChat.chatHeader.indexOf(workerName) >= 0, '聊天标题应包含 manager 员工名，实际: ' + afterChat.chatHeader);

  // 重新打开团队面板继续后续清理
  await page.click('#tsMenuBtn');
  await page.waitForTimeout(300);
  await page.click('#tsMenuTeams');
  await page.waitForTimeout(1200);

  // 移除成员
  await page.click('#teamMembers .tm-remove');
  await page.waitForTimeout(700);
  const memberRows0 = await page.evaluate(() => document.querySelectorAll('#teamMembers .team-member').length);
  assert(memberRows0 === 0, '移除后成员行应为 0，实际: ' + memberRows0);

  // 删除团队
  await page.click('#teamDeleteBtn');
  await page.waitForTimeout(300);
  await page.evaluate(() => {
    const btns = document.querySelectorAll('.btn');
    for (const b of btns) if (b.textContent.indexOf('确定') >= 0) { b.click(); break; }
  });
  await page.waitForTimeout(800);
  const activeCard = await page.evaluate(() => document.querySelector('#teamList .team-card.active'));
  assert(!activeCard, '团队删除后 active 卡片应消失');

  // 清理员工
  await page.evaluate(async (id) => {
    await window.api('DELETE', '/api/ai/workers/' + encodeURIComponent(id));
  }, worker.id);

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
