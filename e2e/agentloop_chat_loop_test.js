/**
 * e2e：worker agent loop 画布「真机闭环」验证。
 *
 * 目标：证明「每个 worker 按自己的画布流程执行」——而非被 DefaultAgent 内部硬编码循环主导。
 * 通过真实 HTTP 栈（server.exe → WorkerHandler.RunChat → DefaultAgent.NewLoopSession → loop 引擎 → 真实模型调用）
 * 驱动默认画布，并断言：
 *   场景 A（模型首轮产出工具调用）：节点序出现 model → tools → model 的子序列（画布真正回环）。
 *   场景 B（模型首轮直接给结论，无工具调用）：节点序为 model → end（branch 控制流正确路由，不进入 tools）。
 *
 * 复用既有 fake_llm_server.js（OpenAI 兼容、支持 /__script FIFO 剧本；本次扩展了 object 剧本的 tool_calls）。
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

const FAKE_PORT = Number(process.env.FAKE_PORT || 18097);
const SRV_PORT = Number(process.env.SRV_PORT || 8242);
const FAKE_BASE = 'http://127.0.0.1:' + FAKE_PORT + '/v1';
const SRV = 'http://127.0.0.1:' + SRV_PORT;
const MODEL = 'worker-model';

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
const put = (u, b, h) => req('PUT', u, b, h);

function sleep(ms) { return new Promise((r) => setTimeout(r, ms)); }

async function waitHealth() {
  for (let i = 0; i < 60; i++) {
    try { const r = await get(SRV + '/api/health'); if (r.status === 200) return true; } catch (e) {}
    await sleep(500);
  }
  throw new Error('server 未就绪');
}

// 向 fake 注入「指定 model」的回合剧本；每个元素可为 string 或 {content, tool_calls}。
async function scriptFake(responses) {
  const r = await post('http://127.0.0.1:' + FAKE_PORT + '/__script', { model: MODEL, responses });
  if (r.status !== 200) throw new Error('script 注入失败 status=' + r.status + ' ' + r.raw);
}

function assert(cond, msg) {
  if (!cond) { console.error('  ✗ FAIL: ' + msg); throw new Error(msg); }
  console.log('  ✓ ' + msg);
}

async function main() {
  console.log('== agent loop 画布真机闭环 e2e ==');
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

  // 2) 启动 server（NO_PROXY 直连本地 fake；MOWEN_MOCK_LOOP 暴露 mock_echo 工具）
  const rootDir = path.join(REPO, 'tmp', 'agentloop_e2e_' + Date.now());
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

  // 3) 创建 worker，modelConfig 指向 fake
  const mc = { baseUrl: FAKE_BASE, model: MODEL, apiKey: 'x', provider: 'openai' };
  const cw = await post(SRV + '/api/ai/workers', { name: 'e2e-loop', system_prompt: '你是助手', modelConfig: mc });
  if (cw.status !== 200) throw new Error('建 worker 失败 status=' + cw.status + ' ' + cw.raw);
  const WID = cw.json.data.id;
  console.log('worker=' + WID);
  assert(WID && WID.length > 0, '创建 worker 成功');

  // 4) 默认画布结构断言：5 节点真实 loop（start→model→branch{tools/end}→tools→model）
  const gl = await get(SRV + '/api/ai/workers/' + WID + '/agentloop');
  assert(gl.status === 200, 'GET agentloop 200');
  const g = gl.json.data;
  const types = g.nodes.map((n) => n.type);
  assert(g.enabled === true, '默认画布 enabled');
  assert(g.nodes.length === 5, '默认画布 5 节点（实际 ' + g.nodes.length + '）');
  // 真实 agent loop：start→model→branch{tools/end}→tools→model(回环)。model 只有 1 个节点，回环时重复访问。
  assert(types.filter((t) => t === 'model').length === 1, '含 1 个 model 节点（回环复用同一节点）');
  const hasBranch = g.nodes.some((n) => n.type === 'branch' && (n.branchCond || n.branch_cond));
  assert(hasBranch, '含 branch 节点且 branchCond 已落库');
  const nm = {};
  g.nodes.forEach((n) => (nm[n.id] = n.type));
  const edges = g.edges.map((e) => nm[e.fromNode] + '->' + nm[e.toNode]);
  assert(edges.includes('branch->tools') && edges.includes('branch->end'), 'branch 有 tools / end 两条出边');
  assert(edges.includes('tools->model'), 'tools→model 回环边存在（画布控制循环）');

  // 5) 场景 A：模型首轮产出工具调用 → 应回环 model→tools→model
  console.log('--- 场景 A：首轮工具调用（预期 model→tools→model 回环）---');
  await scriptFake([
    { content: '我需要查一下。', tool_calls: [{ id: 'c1', type: 'function', function: { name: 'mock_echo', arguments: '{"text":"probe"}' } }] },
    { content: '根据工具结果，最终答案是：已闭环完成。' },
  ]);
  const chatA = await post(SRV + '/api/ai/workers/' + WID + '/chat', { message: '请执行任务' });
  assert(chatA.status === 200, '场景A /chat 200');
  const runIdA = chatA.json.data && chatA.json.data.agentLoopRunId;
  assert(!!runIdA, '场景A 响应带回 agentLoopRunId=' + runIdA);

  // 轮询 run 直到完成
  let runA = null;
  for (let i = 0; i < 40; i++) {
    const rd = await get(SRV + '/api/ai/workers/' + WID + '/agentloop/runs/' + runIdA);
    runA = rd.json.data;
    if (runA && runA.status !== 'running') break;
    await sleep(300);
  }
  assert(runA && runA.status === 'done', '场景A 运行 status=done（实际 ' + (runA && runA.status) + '）');
  const seqA = (runA.nodeRuns || []).map((n) => n.nodeType);
  console.log('  节点序 A: ' + seqA.join(' '));
  const sA = seqA.join(',');
  assert(/model.*tools.*model/.test(sA), '场景A 节点序出现 model→tools→model 子序列（画布真正驱动回环）');
  assert(seqA.filter((t) => t === 'tools').length >= 1, '场景A 至少 1 个 tools 节点被真正执行');

  // 6) 场景 B：模型首轮直接给结论（无工具调用）→ branch 应路由到 end，不进 tools
  console.log('--- 场景 B：首轮直接结论（预期 model→end，不进 tools）---');
  // 清掉上次 chat 的会话上下文影响：新建 worker 用一个干净 worker 更稳，但同 worker 重聊也可。
  await scriptFake([
    { content: '结论：无需工具，直接回答完毕。' },
  ]);
  const chatB = await post(SRV + '/api/ai/workers/' + WID + '/chat', { message: '简单问一句' });
  assert(chatB.status === 200, '场景B /chat 200');
  const runIdB = chatB.json.data && chatB.json.data.agentLoopRunId;
  assert(!!runIdB, '场景B 响应带回 agentLoopRunId=' + runIdB);
  let runB = null;
  for (let i = 0; i < 40; i++) {
    const rd = await get(SRV + '/api/ai/workers/' + WID + '/agentloop/runs/' + runIdB);
    runB = rd.json.data;
    if (runB && runB.status !== 'running') break;
    await sleep(300);
  }
  assert(runB && runB.status === 'done', '场景B 运行 status=done（实际 ' + (runB && runB.status) + '）');
  const seqB = (runB.nodeRuns || []).map((n) => n.nodeType);
  console.log('  节点序 B: ' + seqB.join(' '));
  assert(seqB.filter((t) => t === 'tools').length === 0, '场景B 未进入 tools 节点（branch 控制流正确）');
  assert(/model.*end/.test(seqB.join(',')), '场景B 节点序为 model→end（画布控制流生效）');

  console.log('\n== e2e PASS ==');
  shutdown(0);
}

main().catch((e) => {
  console.error('\n== e2e FAIL ==');
  console.error(e && e.stack ? e.stack : e);
  shutdown(1);
});
