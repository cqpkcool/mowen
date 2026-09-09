/**
 * e2e：worker 编辑弹窗改为 tab 方式 + modal-box wide 样式验证。
 *
 * 流程：
 *   - 启动 server.exe
 *   - Playwright 打开 SPA → 点击「新建 worker」打开弹窗
 *   - 断言：弹窗出现、顶部横向 tab 栏可见、默认显示「基本信息」tab
 *   - 依次切换 用户信息/运行参数/模型配置/工具/技能/MCP tab，断言对应面板内容可见
 *   - 断言聊天头部「Agent Loop 画布」入口仅当选中 worker 时出现
 *   - 截图保存
 */
'use strict';
const http = require('http');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

const REPO = path.resolve(__dirname, '..');
const NODE = process.env.MOWEN_NODE || 'C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe';
const SERVER_EXE = path.join(REPO, 'server.exe');

const SRV_PORT = Number(process.env.SRV_PORT || 8248);
const SRV = 'http://127.0.0.1:' + SRV_PORT;
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';

const procs = [];
function shutdown(code) {
  for (const p of procs) { try { p.kill('SIGKILL'); } catch (e) {} }
  process.exit(code);
}

function req(method, url, body, headers) {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    const data = body == null ? null : (typeof body === 'string' ? body : JSON.stringify(body));
    const r = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname + u.search, method,
      headers: Object.assign({ 'Content-Type': 'application/json' }, headers || {}),
    }, (res) => {
      let buf = '';
      res.on('data', (c) => (buf += c));
      res.on('end', () => {
        let json = null;
        try { json = JSON.parse(buf); } catch (e) {}
        resolve({ status: res.statusCode, json, raw: buf });
      });
    });
    r.on('error', reject);
    if (data) r.write(data);
    r.end();
  });
}
const get = (u, h) => req('GET', u, null, h);

function sleep(ms) { return new Promise((r) => setTimeout(r, ms)); }

async function waitHealth() {
  for (let i = 0; i < 60; i++) {
    try { const r = await get(SRV + '/api/health'); if (r.status === 200) return true; } catch (e) {}
    await sleep(500);
  }
  throw new Error('server 未就绪');
}

function assert(cond, msg) {
  if (!cond) { console.error('  ✗ FAIL: ' + msg); throw new Error(msg); }
  console.log('  ✓ ' + msg);
}

(async () => {
  const { chromium } = require('playwright-core');

  if (!fs.existsSync(SERVER_EXE)) throw new Error('server.exe 不存在，请先 go build');

  const server = spawn(SERVER_EXE, ['--port=' + SRV_PORT], {
    cwd: REPO,
    env: Object.assign({}, process.env, { NO_PROXY: '127.0.0.1,localhost', no_proxy: '127.0.0.1,localhost' }),
    stdio: 'pipe',
  });
  procs.push(server);
  server.stdout.on('data', (d) => process.stdout.write(d.toString()));
  server.stderr.on('data', (d) => process.stderr.write(d.toString()));

  await waitHealth();
  console.log('server 就绪');

  const browser = await chromium.launch({
    executablePath: CHROME,
    headless: true,
    args: ['--no-sandbox', '--no-proxy-server'],
    proxy: { server: 'direct://' },
  });
  const page = await browser.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') errors.push('CONSOLE: ' + m.text()); });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));

  await page.goto(SRV, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList', { timeout: 20000 });

  // 打开新建 worker 弹窗
  await page.click('#btnNewWorker');
  await page.waitForSelector('#modalWorker:not([hidden])', { timeout: 10000 });
  assert(await page.evaluate(() => {
    const m = document.getElementById('modalWorker');
    return m && !m.hidden && getComputedStyle(m).display !== 'none';
  }), 'worker 编辑弹窗可见');

  // 断言 tab 栏存在且包含 7 个 tab（Agent Loop 画布入口已迁移到聊天头部）
  const tabs = await page.evaluate(() => {
    return Array.from(document.querySelectorAll('#modalWorker .worker-tab')).map((t) => ({
      key: t.getAttribute('data-wtab'),
      text: t.textContent.trim(),
      active: t.classList.contains('active'),
    }));
  });
  assert(tabs.length === 7, '顶部 tab 栏包含 7 个 tab，实际=' + tabs.length);
  assert(tabs.find((t) => t.key === 'basic' && t.text === '基本信息'), '存在「基本信息」tab');
  assert(tabs.find((t) => t.key === 'memory' && t.text === '用户信息'), '存在「用户信息」tab');
  assert(tabs.find((t) => t.key === 'runtime' && t.text === '运行参数'), '存在「运行参数」tab');
  assert(tabs.find((t) => t.key === 'model' && t.text === '模型配置'), '存在「模型配置」tab');
  assert(tabs.find((t) => t.key === 'tools' && t.text === '工具'), '存在「工具」tab');
  assert(tabs.find((t) => t.key === 'skills' && t.text === '技能'), '存在「技能」tab');
  assert(tabs.find((t) => t.key === 'mcp' && t.text === 'MCP'), '存在「MCP」tab');
  assert(!tabs.find((t) => t.key === 'capability'), '不再存在「能力」聚合 tab');
  assert(!tabs.find((t) => t.key === 'agentloop'), '不再存在「Agent Loop 画布」tab');
  assert(tabs.some((t) => t.active && t.key === 'basic'), '默认激活「基本信息」tab');

  // 断言基本信息面板可见，其它不可见
  const basicVisible = await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="basic"]');
    return p && p.classList.contains('active') && p.offsetParent !== null;
  });
  assert(basicVisible, '「基本信息」面板可见');

  // 切换到模型配置 tab，断言 fProvider/fTimeout 出现
  await page.click('#modalWorker .worker-tab[data-wtab="model"]');
  await sleep(200);
  const modelVisible = await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="model"]');
    return p && p.classList.contains('active') && !!p.querySelector('#fProvider') && !!p.querySelector('#fTimeout');
  });
  assert(modelVisible, '切换到「模型配置」tab 后，Provider / 超时（秒）字段可见');

  // 切换到工具 tab，断言工具面板出现
  await page.click('#modalWorker .worker-tab[data-wtab="tools"]');
  await sleep(200);
  const toolsVisible = await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="tools"]');
    return p && p.classList.contains('active') && !!p.querySelector('#toolsList') && !!p.querySelector('#cap_tools_enabled');
  });
  assert(toolsVisible, '切换到「工具」tab 后，工具列表面板可见');

  // 展开前两个分组并断言工具项正常占满宽度（布局回归）
  await page.evaluate(() => {
    const groups = document.querySelectorAll('#toolsList .cap-group-head');
    groups.forEach((h) => {
      const body = h.parentElement.querySelector('.cap-group-body');
      if (body && body.classList.contains('cap-group-body-collapsed')) h.click();
    });
  });
  await sleep(200);
  const toolItemFullWidth = await page.evaluate(() => {
    const list = document.querySelector('#toolsList');
    const firstItem = list && list.querySelector('.cap-item');
    if (!list || !firstItem) return false;
    return firstItem.offsetWidth >= list.clientWidth * 0.85;
  });
  assert(toolItemFullWidth, '展开后工具项宽度应占列表宽度的 85% 以上');
  const noInnerScrollbar = await page.evaluate(() => {
    const list = document.querySelector('#toolsList');
    if (!list) return false;
    const style = getComputedStyle(list);
    // 独立 tab 中能力列表应随内容自然展开，由外层 worker-tab-panels 滚动，
    // 不应再出现内部嵌套滚动条导致展开项被截断。
    return (style.overflowY === 'visible' || style.overflowY === 'clip') && (list.scrollHeight - list.clientHeight <= 1);
  });
  assert(noInnerScrollbar, '工具列表不应产生内部嵌套滚动条');
  const toolsShot = path.join(REPO, 'tmp', 'worker_modal_tools.png');
  await page.screenshot({ path: toolsShot, fullPage: false });
  console.log('  截图(工具): ' + toolsShot);

  // 工具测试入口已从左侧「更多」菜单移入「工具」页签（启用工具复选框之后）
  assert(await page.evaluate(() => !document.getElementById('tsMenuFullScreenTest')), '左侧「更多」菜单不再有「工具」自检入口');
  const toolTestEntry = await page.evaluate(() => {
    const panel = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="tools"]');
    const btn = panel && panel.querySelector('#btnWorkerToolTest');
    if (!btn) return null;
    const cb = panel.querySelector('#cap_tools_enabled');
    // DOM 顺序：按钮必须位于「启用工具」复选框之后
    return !!(cb && (cb.compareDocumentPosition(btn) & Node.DOCUMENT_POSITION_FOLLOWING));
  });
  assert(toolTestEntry, '「工具」页签中工具测试入口位于「启用工具」复选框之后');
  await page.click('#btnWorkerToolTest');
  await page.waitForSelector('#capabilityTestModal.active', { timeout: 10000 });
  assert(await page.evaluate(() => document.getElementById('capabilityTestModal').classList.contains('active')), '点击工具测试入口可打开能力自检弹窗');
  await page.click('#ctClose');
  await sleep(200);
  assert(await page.evaluate(() => !document.getElementById('capabilityTestModal').classList.contains('active')), '关闭能力自检弹窗正常');

  // 切换到技能 tab，断言技能面板出现
  await page.click('#modalWorker .worker-tab[data-wtab="skills"]');
  await sleep(200);
  const skillsVisible = await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="skills"]');
    return p && p.classList.contains('active') && !!p.querySelector('#skillsList') && !!p.querySelector('#cap_skills_enabled');
  });
  assert(skillsVisible, '切换到「技能」tab 后，技能列表面板可见');
  const skillsShot = path.join(REPO, 'tmp', 'worker_modal_skills.png');
  await page.screenshot({ path: skillsShot, fullPage: false });
  console.log('  截图(技能): ' + skillsShot);

  // 切换到 MCP tab，断言 MCP 面板出现
  await page.click('#modalWorker .worker-tab[data-wtab="mcp"]');
  await sleep(200);
  const mcpVisible = await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="mcp"]');
    return p && p.classList.contains('active') && !!p.querySelector('#mcpList') && !!p.querySelector('#cap_mcp_enabled');
  });
  assert(mcpVisible, '切换到「MCP」tab 后，MCP 列表面板可见');
  const mcpShot = path.join(REPO, 'tmp', 'worker_modal_mcp.png');
  await page.screenshot({ path: mcpShot, fullPage: false });
  console.log('  截图(MCP): ' + mcpShot);

  // 切换到运行参数 tab，断言子 tab 可切换
  await page.click('#modalWorker .worker-tab[data-wtab="runtime"]');
  await sleep(200);
  const runtimeVisible = await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="runtime"]');
    return p && p.classList.contains('active') && !!p.querySelector('#workerCfgFieldsSchedule');
  });
  assert(runtimeVisible, '切换到「运行参数」tab 后，调度与连接子面板可见');

  // 关闭弹窗，新建并选中一个 worker，再断言入口出现且可打开画布
  await page.click('#workerClose');
  await sleep(200);
  const createRes = await req('POST', SRV + '/api/ai/workers', { name: 'tab-test-' + Date.now() });
  if (createRes.status !== 200 && createRes.status !== 201) {
    console.log('  create worker status=' + createRes.status + ' raw=' + createRes.raw);
  }
  assert(createRes.status === 200 || createRes.status === 201, '创建 worker 成功');
  const wid = createRes.json && createRes.json.data && createRes.json.data.id;
  assert(!!wid, '创建 worker 返回 id');
  // 刷新页面以加载新 worker 列表（SSE 在 headless 下可能延迟）
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList', { timeout: 10000 });
  // 通过 UI 选中该 worker（点击左侧 worker 列表中对应项）
  await page.waitForFunction((id) => {
    const el = document.querySelector('#workerList .wx-item[data-id="' + id + '"]');
    return !!el;
  }, wid, { timeout: 10000 });
  await page.click('#workerList .wx-item[data-id="' + wid + '"]');
  await sleep(400);
  assert(await page.evaluate(() => {
    const b = document.getElementById('btnOpenAgentLoopChatHead');
    return b && !b.hidden && b.textContent.includes('Agent Loop');
  }), '选中 worker 后，聊天头部「Agent Loop 画布」入口可见且文本正确');

  // 点击入口打开画布
  await page.click('#btnOpenAgentLoopChatHead');
  await page.waitForSelector('.rf-canvas-modal', { timeout: 10000 });
  assert(await page.evaluate(() => {
    return !!document.querySelector('.rf-canvas-modal');
  }), '点击聊天头部入口可打开 Agent Loop 画布');

  // 关闭画布，切换回 worker 弹窗的基本信息（重新打开弹窗并切回 basic 用于截图）
  await page.click('.rf-canvas-modal .x');
  await sleep(200);
  await page.click('#btnEditEmployee');
  await page.waitForSelector('#modalWorker:not([hidden])', { timeout: 10000 });
  await page.click('#modalWorker .worker-tab[data-wtab="basic"]');
  await sleep(200);
  await page.click('#modalWorker .worker-tab[data-wtab="basic"]');
  await sleep(200);
  assert(await page.evaluate(() => {
    const p = document.querySelector('#modalWorker .worker-tab-content[data-wtab-panel="basic"]');
    return p && p.classList.contains('active');
  }), '切换回「基本信息」tab 后面板可见');

  // 工具测试执行须携带当前 worker id（后端按 worker 工作目录执行）
  await page.click('#modalWorker .worker-tab[data-wtab="tools"]');
  await sleep(200);
  let execPayload = null;
  page.on('request', (r) => {
    if (r.url().includes('/api/tools/execute')) execPayload = r.postData();
  });
  await page.click('#btnWorkerToolTest');
  await page.waitForSelector('#capabilityTestModal.active', { timeout: 10000 });
  await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 0, { timeout: 15000 });
  // 选一个只读核心工具（list_dir）实测，避免 demo 参数触发写副作用
  await page.fill('#ctSearch', 'list_dir');
  await sleep(300);
  await page.click('#ctList .ct-list-item');
  await page.click('#ctRunOne');
  for (let i = 0; i < 20 && !execPayload; i++) await sleep(200);
  assert(!!execPayload, '点击测试后发出了 /api/tools/execute 请求');
  const payloadObj = JSON.parse(execPayload || '{}');
  assert(payloadObj.name === 'list_dir', '实测工具为 list_dir，实际=' + payloadObj.name);
  assert(payloadObj.workerId === wid, 'execute 请求携带当前 worker id，实际=' + payloadObj.workerId);
  await page.click('#ctClose');
  await sleep(200);

  // 截图保存
  const shot = path.join(REPO, 'tmp', 'worker_modal_tabs.png');
  await page.screenshot({ path: shot, fullPage: false });
  console.log('  截图: ' + shot);

  assert(errors.length === 0, '无 JS 报错: ' + errors.slice(0, 3).join(' | '));

  await browser.close();
  shutdown(0);
})().catch((e) => {
  console.error('ERR ' + e.message);
  shutdown(1);
});
