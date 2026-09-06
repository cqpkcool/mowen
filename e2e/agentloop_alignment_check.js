/**
 * e2e：Agent Loop 画布「节点形状 / 端口 / 连线」对齐精度真机测量。
 *
 * 复用 fake_llm_server + server.exe（MOWEN_MOCK_LOOP=1）真实 HTTP 栈：
 *   - 建 worker（默认画布）→ openAgentLoopCanvas(wid) 打开画布
 *   - 在浏览器内逐一测量每条连线：
 *       * SVG path 的 M 起点（世界坐标） vs 源节点 out 端口中心（posX+224, posY+44）
 *       * SVG path 终点（世界坐标） vs 目标节点 in 端口中心前 18px 退让点
 *       * 端口 DOM 中心（getBoundingClientRect）反算回世界坐标，与节点 posX/posY+44 比对
 *   - 截图（整画布 + 单节点裁切）留存证据
 * 判定：所有连线起止点与端口中心偏差 < 1.5px 视为对齐。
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

const FAKE_PORT = Number(process.env.FAKE_PORT || 18101);
const SRV_PORT = Number(process.env.SRV_PORT || 8247);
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
function assert(cond, msg) {
  if (!cond) { console.error('  ✗ FAIL: ' + msg); throw new Error(msg); }
  console.log('  ✓ ' + msg);
}

// 在浏览器内测量每条连线端点（世界坐标）vs 端口中心（世界坐标）。
// 返回每条边的偏差数组。W/H/PORTY 必须与前端 RF_CV_W/RF_CV_H/RF_CV_PORT_Y 一致。
async function runMeasurement(page, g) {
  return await page.evaluate((args) => {
    const edges = args.edges, nodes = args.nodes, W = args.W, H = args.H, PORTY = args.PORTY;
    const nm = {}; nodes.forEach((n) => (nm[n.id] = n));
    const out = [];
    document.querySelectorAll('.rf-cv-edges .rf-cv-edge-group').forEach((grp) => {
      const eid = grp.getAttribute('data-eid');
      const edge = edges.find((e) => e.id === eid);
      if (!edge) return;
      const from = nm[edge.fromNode], to = nm[edge.toNode];
      if (!from || !to) return;
      const path = grp.querySelector('.rf-cv-edge');
      const d = path.getAttribute('d');
      const mm = d.match(/^M([-\d.]+),([-\d.]+)/);
      const x1 = parseFloat(mm[1]), y1 = parseFloat(mm[2]);
      const expStartX = from.posX + W, expStartY = from.posY + PORTY;
      const dx = to.posX - (from.posX + W), dy = (to.posY + PORTY) - (from.posY + PORTY);
      const len = Math.hypot(dx, dy) || 1;
      const ux = dx / len, uy = dy / len;
      const expEndX = to.posX - ux * 18, expEndY = to.posY + PORTY - uy * 18;
      const endM = d.match(/([-\d.]+),([-\d.]+)\s*$/);
      const x2 = parseFloat(endM[1].replace(/.*\s/, '')), y2 = parseFloat(endM[2]);
      const nodeEl = document.querySelector('.rf-cnode[data-nid="' + from.id + '"]');
      const outPort = nodeEl.querySelector('.rf-cport.rf-out');
      const toEl = document.querySelector('.rf-cnode[data-nid="' + to.id + '"]');
      const inPortOfTo = toEl.querySelector('.rf-cport.rf-in');
      const nb = nodeEl.getBoundingClientRect();
      const ob = outPort.getBoundingClientRect();
      const ib = inPortOfTo.getBoundingClientRect();
      const tb = toEl.getBoundingClientRect();
      const scale = nb.width / W;
      const outOffX = (ob.left + ob.width / 2 - nb.left) / scale;
      const outOffY = (ob.top + ob.height / 2 - nb.top) / scale;
      const inOffX = (ib.left + ib.width / 2 - tb.left) / scale;
      const inOffY = (ib.top + ib.height / 2 - tb.top) / scale;
      out.push({
        eid, from: from.type, to: to.type,
        startDx: x1 - expStartX, startDy: y1 - expStartY,
        endDx: x2 - expEndX, endDy: y2 - expEndY,
        outPortDx: (from.posX + outOffX) - expStartX, outPortDy: (from.posY + outOffY) - expStartY,
        inPortDx: (to.posX + inOffX) - to.posX, inPortDy: (to.posY + inOffY) - (to.posY + PORTY),
      });
    });
    return out;
  }, { edges: g.edges, nodes: g.nodes, W: 224, H: 88, PORTY: 44 });
}

function summarize(label, measure) {
  let maxDelta = 0;
  console.log('\n[' + label + '] 测量结果（偏差单位 px，世界坐标）：');
  measure.forEach((r) => {
    const d = Math.max(Math.abs(r.startDx), Math.abs(r.startDy), Math.abs(r.endDx), Math.abs(r.endDy),
      Math.abs(r.outPortDx), Math.abs(r.outPortDy), Math.abs(r.inPortDx), Math.abs(r.inPortDy));
    maxDelta = Math.max(maxDelta, d);
    console.log('  边 ' + r.eid + ' [' + r.from + '→' + r.to + '] 起Δ(' + r.startDx.toFixed(2) + ',' + r.startDy.toFixed(2) + ') 止Δ(' + r.endDx.toFixed(2) + ',' + r.endDy.toFixed(2) + ') 出端口Δ(' + r.outPortDx.toFixed(2) + ',' + r.outPortDy.toFixed(2) + ') 入端口Δ(' + r.inPortDx.toFixed(2) + ',' + r.inPortDy.toFixed(2) + ')');
  });
  return maxDelta;
}

async function main() {
  console.log('== Agent Loop 画布对齐精度测量 e2e ==');
  console.log('fake_llm=' + FAKE_PORT + '  server=' + SRV_PORT + '  node=' + NODE);

  const fake = spawn(NODE, [FAKE_LLM], {
    env: Object.assign({}, process.env, { PORT: String(FAKE_PORT), CASSETTE: '0' }),
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  procs.push(fake);
  fake.stdout.on('data', () => {});
  fake.stderr.on('data', (d) => process.stderr.write('[fake] ' + d));
  await sleep(800);

  const rootDir = path.join(REPO, 'tmp', 'align_e2e_' + Date.now());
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

  const mc = { baseUrl: FAKE_BASE, model: MODEL, apiKey: 'x', provider: 'openai' };
  const cw = await post(SRV + '/api/ai/workers', { name: 'e2e-align', system_prompt: '你是助手', modelConfig: mc });
  if (cw.status !== 200) throw new Error('建 worker 失败 status=' + cw.status + ' ' + cw.raw);
  const WID = cw.json.data.id;
  console.log('worker=' + WID);

  const gl = await get(SRV + '/api/ai/workers/' + WID + '/agentloop');
  assert(gl.status === 200, 'GET agentloop 200');
  const g = gl.json.data;
  console.log('节点 ' + g.nodes.length + ' · 连线 ' + g.edges.length);

  const { chromium } = require('playwright-core');
  const browser = await chromium.launch({ executablePath: CHROME, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1500, height: 950 } });
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('pageerror', (e) => errors.push(String(e)));

  await page.goto(SRV + '/', { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('body', { timeout: 10000 });
  await sleep(800);
  await page.evaluate((wid) => window.openAgentLoopCanvas(wid), WID);
  await page.waitForSelector('.rf-canvas-modal', { timeout: 10000 });
  await page.waitForSelector('.rf-cnode', { timeout: 10000 });
  await sleep(600);

  // 第一遍测量：初始画布（GET 时由 ApplyLoopDefaultPositions 填充，复用同一算法）
  const measureInit = await runMeasurement(page, g);
  const maxInit = summarize('初始画布（GET 填充）', measureInit);
  assert(measureInit.length === g.edges.length, '所有连线均已测量（' + measureInit.length + '/' + g.edges.length + '）');
  assert(maxInit < 1.5, '连线起止点与端口中心最大偏差 < 1.5px（实际最大=' + maxInit.toFixed(3) + 'px）');

  // 第二遍测量：点击「自动布局」按钮（后端 /relayout 持久化重算），验证自动布局算法也对齐
  await page.click('.rf-cv-toolbar [data-cv="auto-layout"]');
  await page.waitForTimeout(600);
  const gl2 = await get(SRV + '/api/ai/workers/' + WID + '/agentloop');
  assert(gl2.status === 200, '自动布局后 GET agentloop 200');
  const g2 = gl2.json.data;
  // autoLayout 已在原画布内 renderAll() 重渲染，无需重开；直接用持久化坐标 g2 复测
  await page.waitForSelector('.rf-cnode', { timeout: 10000 });
  await page.waitForTimeout(400);
  const measureRelayout = await runMeasurement(page, g2);
  const maxRelayout = summarize('自动布局（/relayout 持久化）', measureRelayout);
  assert(measureRelayout.length === g2.edges.length, '自动布局后所有连线均已测量（' + measureRelayout.length + '/' + g2.edges.length + '）');
  assert(maxRelayout < 1.5, '自动布局后连线起止点与端口中心最大偏差 < 1.5px（实际最大=' + maxRelayout.toFixed(3) + 'px）');

  // 截图：整画布 + 单节点裁切
  const shotFull = path.join(REPO, 'tmp', 'align_e2e_full.png');
  await page.screenshot({ path: shotFull, fullPage: false });
  console.log('  截图(整画布): ' + shotFull);
  const modelNode = g.nodes.find((n) => n.type === 'model');
  const nodeEl = await page.$('.rf-cnode[data-nid="' + modelNode.id + '"]');
  if (nodeEl) {
    const clip = await nodeEl.boundingBox();
    const shotNode = path.join(REPO, 'tmp', 'align_e2e_node.png');
    await page.screenshot({ path: shotNode, clip: { x: clip.x - 40, y: clip.y - 30, width: clip.width + 200, height: clip.height + 60 } });
    console.log('  截图(节点+连线): ' + shotNode);
  }

  assert(errors.length === 0, '无 JS 控制台错误' + (errors.length ? '：' + errors.join(' | ') : ''));

  await browser.close();
  console.log('\n对齐测量完成。');
  shutdown(0);
}

main().catch((e) => { console.error('ERROR', e); shutdown(1); });
