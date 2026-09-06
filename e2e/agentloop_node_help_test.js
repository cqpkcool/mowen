/**
 * e2e：worker agent loop 节点编辑弹窗「帮助 Tab + 测试 Tab」真机渲染验证。
 *
 * 复用 fake_llm_server + server.exe（MOWEN_MOCK_LOOP=1）真实 HTTP 栈：
 *   - 启动 fake（OpenAI 兼容）/ server（NO_PROXY 直连本地 fake）
 *   - 建 worker（默认画布 5 节点真实 loop），取 model 节点 id
 *   - Playwright 驱动系统 Chrome 加载 SPA → openAgentLoopCanvas(wid) 打开画布
 *   - 通过侧栏「编辑节点」打开 model 节点编辑弹窗
 *   - 断言：① help / test 两个 Tab 始终可见；② help Tab 渲染出接口函数/代码位置/回灌/产出/请求；
 *            ③ 切到 test Tab，填任务 → 运行 → 渲染出「路径 + 提交/返回/流入」三组 I/O 追踪
 * 全程直连 127.0.0.1（server 进程置 NO_PROXY，规避系统代理把本地请求导到代理导致 401）。
 */
'use strict';
const http = require('http');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

const REPO = path.resolve(__dirname, '..');
const NODE = process.env.MOWEN_NODE || 'C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe';
const SERVER_EXE = path.join(REPO, 'server.exe');
const FAKE_LLM = path.join(__dirname, 'fake_llm_server.js');

const FAKE_PORT = Number(process.env.FAKE_PORT || 18099);
const SRV_PORT = Number(process.env.SRV_PORT || 8246);
const FAKE_BASE = 'http://127.0.0.1:' + FAKE_PORT + '/v1';
const SRV = 'http://127.0.0.1:' + SRV_PORT;
const MODEL = 'worker-model';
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
const post = (u, b, h) => req('POST', u, b, h);

function sleep(ms) { return new Promise((r) => setTimeout(r, ms)); }

async function waitHealth() {
  for (let i = 0; i < 60; i++) {
    try { const r = await get(SRV + '/api/health'); if (r.status === 200) return true; } catch (e) {}
    await sleep(500);
  }
  throw new Error('server 未就绪');
}

async function scriptFake(responses) {
  const r = await post('http://127.0.0.1:' + FAKE_PORT + '/__script', { model: MODEL, responses });
  if (r.status !== 200) throw new Error('script 注入失败 status=' + r.status + ' ' + r.raw);
}

function assert(cond, msg) {
  if (!cond) { console.error('  ✗ FAIL: ' + msg); throw new Error(msg); }
  console.log('  ✓ ' + msg);
}

async function main() {
  console.log('== agent loop 节点帮助/测试 Tab 真机渲染 e2e ==');
  console.log('fake_llm=' + FAKE_PORT + '  server=' + SRV_PORT + '  node=' + NODE);

  // 1) 启动 fake_llm_server
  const fake = spawn(NODE, [FAKE_LLM], {
    env: Object.assign({}, process.env, { PORT: String(FAKE_PORT), CASSETTE: '0' }),
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  procs.push(fake);
  fake.stdout.on('data', () => {});
  fake.stderr.on('data', (d) => process.stderr.write('[fake] ' + d));
  await sleep(800);

  // 2) 启动 server
  const rootDir = path.join(REPO, 'tmp', 'node_help_e2e_' + Date.now());
  fs.mkdirSync(rootDir, { recursive: true });
  const srv = spawn(SERVER_EXE, ['--rootDir', rootDir, '--port', String(SRV_PORT)], {
    env: Object.assign({}, process.env, {
      NO_PROXY: '127.0.0.1,localhost', no_proxy: '127.0.0.1,localhost',
      HTTP_PROXY: '', HTTPS_PROXY: '', http_proxy: '', https_proxy: '',
      MOWEN_MOCK_LOOP: '1',
    }),
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  procs.push(srv);
  srv.stdout.on('data', () => {});
  srv.stderr.on('data', (d) => process.stderr.write('[srv] ' + d));
  await waitHealth();

  // 3) 建 worker（modelConfig 指向 fake）
  const mc = { baseUrl: FAKE_BASE, model: MODEL, apiKey: 'x', provider: 'openai' };
  const cw = await post(SRV + '/api/ai/workers', { name: 'e2e-node-help', system_prompt: '你是助手', modelConfig: mc });
  if (cw.status !== 200) throw new Error('建 worker 失败 status=' + cw.status + ' ' + cw.raw);
  const WID = cw.json.data.id;
  console.log('worker=' + WID);
  assert(WID && WID.length > 0, '创建 worker 成功');

  // 4) 取默认画布，定位 model 节点 id
  const gl = await get(SRV + '/api/ai/workers/' + WID + '/agentloop');
  assert(gl.status === 200, 'GET agentloop 200');
  const g = gl.json.data;
  const modelNode = g.nodes.find((n) => n.type === 'model');
  assert(modelNode, '默认画布含 model 节点');
  const MODEL_ID = modelNode.id;
  console.log('modelNode=' + MODEL_ID);

  // 5) 给 fake 注入 model 节点测试用的剧本（带工具调用，便于观察 flowing.toolCalls）。
  await scriptFake([
    { content: '我先查一下资料。', tool_calls: [{ id: 'c1', type: 'function', function: { name: 'mock_echo', arguments: '{"text":"probe"}' } }] },
    { content: '根据工具结果，最终答复：已闭环完成。' },
  ]);

  // 6) Playwright 驱动系统 Chrome
  const { chromium } = require('playwright-core');
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox', '--disable-gpu'] });
  const page = await browser.newPage();
  page.on('console', (m) => { if (m.type() === 'error') console.log('   [browser error] ' + m.text()); });
  page.on('pageerror', (e) => console.log('   [page error] ' + e.message));

  await page.goto(SRV + '/', { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(() => typeof window.openAgentLoopCanvas === 'function', { timeout: 15000 });
  assert(true, 'SPA 加载且 window.openAgentLoopCanvas 已就绪');

  // 打开画布
  await page.evaluate((wid) => window.openAgentLoopCanvas(wid), WID);
  await page.waitForSelector('.rf-canvas-modal', { timeout: 10000 });
  assert(true, '画布弹窗已打开');

  // 验证：显示/隐藏图标位于工具栏最右侧（推到右边缘），不再在标题栏
  const sideTogglePos = await page.evaluate(() => {
    const toolbar = document.querySelector('.rf-cv-toolbar');
    const btn = document.querySelector('.rf-cv-toolbar [data-cv="side-toggle"]');
    if (!toolbar || !btn) return null;
    const tr = toolbar.getBoundingClientRect();
    const br = btn.getBoundingClientRect();
    return {
      toolbarRight: tr.right,
      btnRight: br.right,
      gap: tr.right - br.right,
      inHead: !!document.querySelector('.rf-canvas-modal .modal-head .rf-side-toggle')
    };
  });
  assert(sideTogglePos, '显示/隐藏信息栏图标存在');
  assert(!sideTogglePos.inHead, '显示/隐藏信息栏图标不再位于标题栏');
  assert(sideTogglePos.gap <= 12, '显示/隐藏信息栏图标贴到工具栏最右端（gap=' + sideTogglePos.gap + 'px）');

  // 截图：画布标题栏 + 校验结果面板样式
  const canvasShot = path.join(REPO, 'tmp', 'node_help_e2e_canvas.png');
  await page.screenshot({ path: canvasShot, fullPage: false });
  console.log('  截图(canvas): ' + canvasShot);

  // 验证：校验结果面板使用深色主样式，不再是浅灰半透明
  await page.click('.rf-cv-toolbar [data-cv="validate"]');
  await page.waitForSelector('.rf-cv-side [data-cv="validate-result"]', { timeout: 5000 });
  const validateStyle = await page.evaluate(() => {
    const el = document.querySelector('.rf-cv-side [data-cv="validate-result"]');
    if (!el) return null;
    const s = getComputedStyle(el);
    return { bg: s.backgroundColor, hasOk: /画布结构校验通过/.test(el.innerText) };
  });
  assert(!!validateStyle, '校验后右侧信息栏出现校验结果面板');
  assert(validateStyle.hasOk, '默认画布校验通过');
  assert(!/rgba\(255, 255, 255, 0\.4\)/.test(validateStyle.bg), '校验结果面板背景不再是浅灰 rgba(255,255,255,.4)，实际=' + validateStyle.bg);

  // 验证 n8n 风格画布节点：卡片化 + 左侧图标徽标 + 旧形状 SVG 隐藏
  const n8nStyle = await page.evaluate(() => {
    const node = document.querySelector('.rf-cnode.rf-model');
    const shape = document.querySelector('.rf-cnode.rf-model .rf-cshape');
    const icon = document.querySelector('.rf-cnode.rf-model .rf-cicon');
    const card = document.querySelector('.rf-cnode.rf-start');
    return {
      nodeBg: node ? getComputedStyle(node).backgroundColor : null,
      shapeDisplay: shape ? getComputedStyle(shape).display : null,
      iconExists: !!icon,
      iconBg: icon ? getComputedStyle(icon).backgroundColor : null,
      borderRadius: card ? getComputedStyle(card).borderRadius : null,
    };
  });
  assert(n8nStyle.nodeBg && n8nStyle.nodeBg.startsWith('rgb(43'), 'model 节点卡片背景为 n8n 深色 rgb(43,43,43)，实际=' + n8nStyle.nodeBg);
  assert(n8nStyle.shapeDisplay === null, '旧 PowerDesigner 形状 SVG 已不存在于节点内，实际 display=' + n8nStyle.shapeDisplay);
  assert(n8nStyle.iconExists, 'model 节点卡片包含左侧图标徽标 .rf-cicon');
  assert(n8nStyle.borderRadius && n8nStyle.borderRadius.startsWith('12'), 'model 节点卡片圆角为 12px，实际=' + n8nStyle.borderRadius);

  // 验证 n8n 风格连线：分支边为虚线，普通边为平滑贝塞尔（含 C 控制点）
  const edgeStyle = await page.evaluate(() => {
    const branchEdge = document.querySelector('.rf-cv-edge-group.rf-branch .rf-cv-edge');
    const normalEdge = document.querySelector('.rf-cv-edge-group:not(.rf-branch) .rf-cv-edge');
    return {
      branchDash: branchEdge ? getComputedStyle(branchEdge).strokeDasharray : null,
      normalHasCubic: normalEdge ? /C[\d.\-,\s]+/.test(normalEdge.getAttribute('d') || '') : false,
      normalStroke: normalEdge ? getComputedStyle(normalEdge).stroke : null,
    };
  });
  assert(!!edgeStyle.branchDash, '分支节点出边存在');
  assert(edgeStyle.branchDash !== 'none', '分支连线为虚线（stroke-dasharray=' + edgeStyle.branchDash + '）');
  assert(edgeStyle.normalHasCubic, '普通连线为贝塞尔曲线（含 C 控制点）');
  assert(edgeStyle.normalStroke && edgeStyle.normalStroke.includes('138'), '普通连线为 n8n 灰（#8a8f98 ≈ rgb(138,143,152)），实际=' + edgeStyle.normalStroke);

  // 验证连线上存在显式箭头：箭头为多边形、数量不少于边数、不被节点遮挡（tip 在目标节点左侧外部）
  const arrowCheck = await page.evaluate(() => {
    const arrows = document.querySelectorAll('.rf-cv-arrow');
    const edges = document.querySelectorAll('.rf-cv-edge');
    const first = arrows[0];
    const pts = first ? first.getAttribute('points') : '';
    // 取第一个点作为 arrow tip（代码里第一个 point 是 tip）
    const m = pts.match(/^([\d.]+),([\d.]+)/);
    return { arrowCount: arrows.length, edgeCount: edges.length, tipX: m ? parseFloat(m[1]) : null };
  });
  assert(arrowCheck.arrowCount > 0, '画布中至少存在 1 个显式箭头 polygon');
  assert(arrowCheck.arrowCount >= arrowCheck.edgeCount, '箭头数量不少于连线数量，实际 arrows=' + arrowCheck.arrowCount + ' edges=' + arrowCheck.edgeCount);
  assert(arrowCheck.tipX !== null && arrowCheck.tipX > 0, '箭头 tip 解析成功且位于正坐标，实际 tipX=' + arrowCheck.tipX);

  // 验证：双 SVG 分层正确——hit SVG(1) < 节点(3) < visible SVG(5)，
  // 保证节点可交互、可见连线/箭头不被节点背景遮挡。
  const zCheck = await page.evaluate(() => {
    const hit = document.querySelector('.rf-cv-edges-hit');
    const svg = document.querySelector('.rf-cv-edges');
    const node = document.querySelector('.rf-cnode');
    return {
      hitZ: hit ? getComputedStyle(hit).zIndex : null,
      svgZ: svg ? getComputedStyle(svg).zIndex : null,
      nodeZ: node ? getComputedStyle(node).zIndex : null,
    };
  });
  assert(zCheck.hitZ === '1' || zCheck.hitZ === '1px', '命中 SVG z-index 为 1，实际=' + zCheck.hitZ);
  assert(zCheck.nodeZ === '3' || zCheck.nodeZ === '3px', '节点卡片 z-index 为 3，实际=' + zCheck.nodeZ);
  assert(zCheck.svgZ === '5' || zCheck.svgZ === '5px', '可见 SVG z-index 为 5，实际=' + zCheck.svgZ);

  // 7) 额外 start 节点可删除（后端保留最后一个 start/end，其余允许删除）
  const extraStart = await post(SRV + '/api/ai/workers/' + WID + '/agentloop/nodes', { type: 'start', posX: 520, posY: 80, taskDesc: '多余开始' });
  assert(extraStart.status === 200, '通过 API 创建第二个 start 节点成功');
  const EXTRA_START_ID = extraStart.json.data.id;
  assert(EXTRA_START_ID && EXTRA_START_ID.length > 0, '第二个 start 节点返回 id');
  // 重新打开画布以加载新节点
  await page.evaluate(() => { const m = document.querySelector('.rf-canvas-modal'); if (m && m.querySelector && m.querySelector('.x')) m.querySelector('.x').click(); });
  await sleep(300);
  await page.evaluate((wid) => window.openAgentLoopCanvas(wid), WID);
  await page.waitForSelector('.rf-canvas-modal', { timeout: 10000 });
  await page.waitForSelector('.rf-cnode[data-nid="' + EXTRA_START_ID + '"]', { timeout: 5000 });
  await page.click('.rf-cnode[data-nid="' + EXTRA_START_ID + '"]');
  await page.click('.rf-cv-toolbar [data-cv="del"]');
  // 删除后 reloadCanvas，节点应消失
  await page.waitForSelector('.rf-cnode[data-nid="' + EXTRA_START_ID + '"]', { timeout: 5000, state: 'detached' });
  assert(true, '多余的 start 节点可被删除');

  // 侧栏「编辑节点」按钮打开 model 节点弹窗（优先）；否则双击画布节点兜底
  const editSel = '[data-cv="edit-node"][data-nid="' + MODEL_ID + '"]';
  let opened = false;
  if (await page.$(editSel)) {
    await page.click(editSel);
    opened = true;
  } else {
    const nodeSel = '.rf-cnode[data-nid="' + MODEL_ID + '"]';
    if (await page.$(nodeSel)) {
      await page.dblclick(nodeSel);
      opened = true;
    }
  }
  await page.waitForSelector('.rf-node-modal', { timeout: 10000 });
  assert(opened, '通过侧栏编辑按钮（或双击）打开 model 节点编辑弹窗');

  // 基础 Tab 不应再展示「节点功能描述」（已迁至帮助 Tab）。
  const hasBasicDesc = await page.evaluate(() => !!document.querySelector('.rf-node-modal #alNodeDesc'));
  assert(!hasBasicDesc, '基础 Tab 已移除节点功能描述框 #alNodeDesc');

  // 断言 help / test Tab 始终可见
  const tabVisible = await page.evaluate(() => {
    const tabs = Array.from(document.querySelectorAll('.rf-node-modal .al-tab'));
    const map = {};
    tabs.forEach((t) => { map[t.getAttribute('data-tab')] = !t.classList.contains('hidden'); });
    return map;
  });
  assert(tabVisible.help === true, 'help Tab 始终可见');
  assert(tabVisible.test === true, 'test Tab 始终可见');

  // model 节点仅保留「角色」Tab（系统提示词/工作模式可选覆写）；
  // 模型/工具/技能/MCP/运行参数统一使用 worker 配置，不在节点独立配置。
  assert(tabVisible.role === true, 'model 节点显示「角色」Tab');
  assert(tabVisible.model !== true, 'model 节点不显示「模型」Tab（使用 worker 模型配置）');
  assert(tabVisible.param !== true, 'model 节点不显示「工具」Tab（使用 worker 工具配置）');
  assert(tabVisible.skill !== true, 'model 节点不显示「技能」Tab（使用 worker 技能配置）');
  assert(tabVisible.mcp !== true, 'model 节点不显示「MCP」Tab（使用 worker MCP 配置）');
  assert(tabVisible.params !== true, 'model 节点不显示「参数」Tab（使用 worker 运行参数）');
  assert(tabVisible.judge !== true, 'model 节点不显示「判定」Tab');
  assert(tabVisible.branch !== true, 'model 节点不显示「分支」Tab');

  // 切换到 judge 类型，验证判定节点只保留「判定」Tab（统一使用 worker 模型与提示词，不再有独立审查模型配置）
  await page.evaluate(() => {
    const sel = document.querySelector('.rf-node-modal #alNodeType');
    sel.value = 'judge';
    sel.dispatchEvent(new Event('change', { bubbles: true }));
  });
  const judgeTabVisible = await page.evaluate(() => {
    const tabs = Array.from(document.querySelectorAll('.rf-node-modal .al-tab'));
    const map = {};
    tabs.forEach((t) => { map[t.getAttribute('data-tab')] = !t.classList.contains('hidden'); });
    return map;
  });
  assert(judgeTabVisible.judge === true, 'judge 节点显示「判定」Tab');
  assert(judgeTabVisible.model !== true, 'judge 节点不显示「模型」Tab（不调用主模型）');
  assert(judgeTabVisible.role !== true, 'judge 节点不显示「角色」Tab');
  assert(judgeTabVisible.param !== true, 'judge 节点不显示「工具」Tab');
  assert(judgeTabVisible.skill !== true, 'judge 节点不显示「技能」Tab');
  assert(judgeTabVisible.mcp !== true, 'judge 节点不显示「MCP」Tab');
  assert(judgeTabVisible.params !== true, 'judge 节点不显示「参数」Tab');
  assert(judgeTabVisible.branch !== true, 'judge 节点不显示「分支」Tab');
  assert(judgeTabVisible.reflect !== true, 'judge 节点不再有「反思」Tab（已并入「判定」）');

  // 断言判定 Tab 内不再存在独立审查模型配置字段（角色 / 提示词 / 模型 provider）
  const judgeNoReflectCfg = await page.evaluate(() => {
    const tab = document.querySelector('.rf-node-modal .al-tab-content[data-tab-panel="judge"]');
    if (!tab) return { found: false, hasReflectRole: false, hasReflectPrompt: false, hasReflectModel: false };
    const html = tab.innerHTML;
    return {
      found: true,
      hasPassScore: !!tab.querySelector('#alPassScore'),
      hasEnableReflect: !!tab.querySelector('#alEnableReflect'),
      hasReflectRole: /alReflectRole/.test(html),
      hasReflectPrompt: /alReflectPrompt/.test(html),
      hasReflectModel: /alReflectProvider|alReflectModel/.test(html),
      hintWorkerModel: /worker/i.test(html) && /模型/.test(html),
    };
  });
  assert(judgeNoReflectCfg.found, 'judge 节点的「判定」Tab 面板存在');
  assert(judgeNoReflectCfg.hasPassScore, '判定 Tab 含「通过分数线」字段 #alPassScore');
  assert(judgeNoReflectCfg.hasEnableReflect, '判定 Tab 含「启用二次校验」开关 #alEnableReflect');
  assert(!judgeNoReflectCfg.hasReflectRole, '判定 Tab 不再含独立「反思角色」字段');
  assert(!judgeNoReflectCfg.hasReflectPrompt, '判定 Tab 不再含独立「反思提示词」字段');
  assert(!judgeNoReflectCfg.hasReflectModel, '判定 Tab 不再含独立「审查模型 provider」字段');
  assert(judgeNoReflectCfg.hintWorkerModel, '判定 Tab 提示统一使用 worker 模型与提示词');
  const judgeShot = path.join(REPO, 'tmp', 'node_help_e2e_judge.png');
  await page.screenshot({ path: judgeShot, fullPage: false });
  console.log('  截图(judge): ' + judgeShot);

  // 切回 model 继续后续测试
  await page.evaluate(() => {
    const sel = document.querySelector('.rf-node-modal #alNodeType');
    sel.value = 'model';
    sel.dispatchEvent(new Event('change', { bubbles: true }));
  });

  // 断言 help 内容渲染
  const helpText = await page.evaluate(() => {
    const el = document.querySelector('.rf-node-modal #alNodeHelp');
    return el ? el.innerText : '';
  });
  assert(/接口函数/.test(helpText), 'help：渲染出「接口函数」');
  assert(/代码位置/.test(helpText), 'help：渲染出「代码位置」');
  assert(/回灌/.test(helpText), 'help：渲染出「怎么回灌数据」');
  assert(/产出/.test(helpText), 'help：渲染出「怎么产出数据」');
  assert(/下游 LLM/.test(helpText), 'help：渲染出「怎么组织数据请求调用下游 LLM」');

  // 先截取 help Tab 证据图，再切到 test Tab 运行
  await page.click('.rf-node-modal .al-tab[data-tab="help"]');
  const helpShot = path.join(REPO, 'tmp', 'node_help_e2e_help.png');
  await page.screenshot({ path: helpShot, fullPage: false });
  console.log('  截图(help): ' + helpShot);

  // 切到 test Tab，填任务 → 运行 → 断言 I/O 追踪渲染
  await page.click('.rf-node-modal .al-tab[data-tab="test"]');
  await page.fill('.rf-node-modal #alTestTask', '请做一次测试任务');
  await page.click('.rf-node-modal #alTestRun');
  await page.waitForSelector('.rf-node-modal #alTestResult .al-test-pre', { timeout: 15000 });
  assert(true, 'test：运行后渲染出 I/O 追踪（首个 .al-test-pre 出现）');

  const testText = await page.evaluate(() => {
    const el = document.querySelector('.rf-node-modal #alTestResult');
    return el ? el.innerText : '';
  });
  assert(/路径/.test(testText), 'test：渲染出路径（入口 → 本节点）');
  assert(/提交了什么数据/.test(testText), 'test：渲染出「① 提交了什么数据」');
  assert(/返回了什么数据/.test(testText), 'test：渲染出「② 返回了什么数据」');
  assert(/流入下个节点/.test(testText), 'test：渲染出「③ 流入下个节点的数据」');

  // 截图留存证据
  const shot = path.join(REPO, 'tmp', 'node_help_e2e_test.png');
  await page.screenshot({ path: shot, fullPage: false });
  console.log('  截图(test): ' + shot);

  // 保存回归：在基础 Tab 修改 taskDesc 并保存，验证落库正常且没有误删节点类型相关字段。
  await page.click('.rf-node-modal .al-tab[data-tab="basic"]');
  const testTaskDesc = 'e2e-save-' + Date.now();
  await page.fill('.rf-node-modal #alNodeTask', testTaskDesc);
  await page.click('.rf-node-modal [data-al-save]');
  await page.waitForFunction(() => !document.querySelector('.rf-node-modal'), { timeout: 10000 });
  const loopAfterSave = await get(SRV + '/api/ai/workers/' + WID + '/agentloop');
  assert(loopAfterSave.status === 200, '保存后 GET agentloop 200');
  const savedNode = (loopAfterSave.json.data.nodes || []).find((n) => n.id === MODEL_ID);
  assert(savedNode && savedNode.taskDesc === testTaskDesc && savedNode.type === 'model', '保存后 taskDesc 与 type 落库正确');

  await browser.close();
  console.log('\n== e2e PASS ==');
  shutdown(0);
}

main().catch((e) => {
  console.error('\n== e2e FAIL ==');
  console.error(e && e.stack ? e.stack : e);
  shutdown(1);
});
