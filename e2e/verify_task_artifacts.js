/**
 * 验证「任务产物查看」API + 前端按钮功能：
 *   1) GET /session-tasks/:taskId/artifacts 返回正确 JSON
 *   2) 无产物 task → artifacts=[] count=0
 *   3) 有产物 task（chat_log 含 tool 结果）→ 解析出文件路径
 *   4) 归属校验：非法 taskId → 404
 *
 * 前置：
 *   1) 假模型端点 18091 已运行（REVIEW_SCRIPT=GREET 或任意）
 *   2) 服务在 18100 运行，rootDir 指向干净临时库
 *
 * 用法：node e2e/verify_task_artifacts.js
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18100';
const FAKE_W = process.env.FAKE_W || 'http://127.0.0.1:18091';
const DB = process.env.DB || 'D:/tmp/mw_art/root/worker.db';
const WDIR = process.env.WDIR || 'D:/tmp/mw_art/wd';
const { execFileSync } = require('child_process');
const fs = require('fs');
const path = require('path');

const PY = process.env.PY || 'F:/Program/anaconda3/python.exe';
const DBQ = path.join(__dirname, 'dbq.py');
function sql(q) {
  const out = execFileSync(PY, [DBQ, DB, q], { encoding: 'utf8', maxBuffer: 16 << 20 });
  return out.trim() ? JSON.parse(out) : [];
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, p, body) {
  const res = await fetch(BASE + p, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let j = null;
  try { j = JSON.parse(text); } catch(e) {}
  return { status: res.status, json: j, text };
}

let passed = 0, failed = 0;
function assert(label, ok) {
  if (ok) { passed++; console.log('  ✓ ' + label); }
  else { failed++; console.log('  ✗ ' + label); }
}

(async () => {
  console.log('=== 验证任务产物 API ===\n');

  // 准备临时目录
  const rootDir = 'D:/tmp/mw_art/root';
  const wdir = path.join(rootDir, 'wd');
  if (!fs.existsSync(wdir)) fs.mkdirSync(wdir, { recursive: true });

  // 创建 worker（用时间戳避免名冲突）
  const ts = Date.now().toString(36);
  const wRes = await api('POST', '/api/ai/workers', {
    name: 'art-' + ts, role: 'data-analyst',
    workingDir: wdir, provider: 'fake', model: 'test', baseUrl: FAKE_W,
  });
  assert('创建 worker', wRes.json && wRes.json.data && wRes.json.data.id);
  const wid = wRes.json.data.id;
  console.log('  worker=' + wid);

  // 创建 session
  const sRes = await api('POST', '/api/ai/workers/' + wid + '/sessions', {});
  assert('创建 session', sRes.json && sRes.json.data && sRes.json.data.id);
  const sid = sRes.json.data.id;
  console.log('  session=' + sid);

  // 发送 "hello"（纯对话，无产物）
  await api('POST', '/api/ai/workers/' + wid + '/chat/stream', {
    message: 'hello', sessionId: sid, mode: 'assistant',
  });
  await sleep(3000);

  // 获取 task 列表
  const tRes = await api('GET', '/api/ai/workers/' + wid + '/session-tasks?sessionId=' + sid);
  assert('获取任务列表', Array.isArray(tRes.json && tRes.json.data));
  const tasks = tRes.json.data || [];
  assert('有 >=1 个 task', tasks.length >= 1);
  const tid = tasks[0].id;
  console.log('  task=' + tid);

  // ---- S1: 无产物的 task ----
  const a1 = await api('GET', '/api/ai/workers/' + wid + '/session-tasks/' + tid + '/artifacts?sessionId=' + sid);
  assert('S1: artifacts API 返回 200', a1.status === 200);
  assert('S1: data.artifacts 是数组', Array.isArray(a1.json && a1.json.data && a1.json.data.artifacts));
  assert('S1: 无产物时 count=0', (a1.json.data && a1.json.data.count) === 0);
  assert('S1: 无产物时 artifacts 为空', (a1.json.data && a1.json.data.artifacts).length === 0);

  // ---- S2: 非法 taskId → 404 ----
  const a2 = await api('GET', '/api/ai/workers/' + wid + '/session-tasks/nonexistent-id/artifacts?sessionId=' + sid);
  assert('S2: 非法 taskId 返回 404', a2.status === 404);

  // ---- S3: 有产物的 task（手动往 chat_log 插一条 tool 结果）----
  // 模拟 worker 写了文件：直接插 chat_log role=tool 含「已创建 src/main.go，共 42 行 / 1024 字符。」
  const dbPath = path.join(rootDir, 'worker.db');
  if (fs.existsSync(dbPath)) {
    const nowMs = Date.now();
    const id1 = 'cl-art-' + ts + '-1';
    const id2 = 'cl-art-' + ts + '-2';
    const insertTool = `INSERT INTO chat_log (id, session_id, task_id, role, content, created_at) VALUES ('${id1}', '${sid}', '${tid}', 'tool', '已创建 src/main.go，共 42 行 / 1024 字符。', ${nowMs})`;
    // 注意：dbq.py 不 commit，INSERT 会被回滚！必须用内联 Python 显式 commit
    const pyCode = [
      "import sqlite3",
      "conn=sqlite3.connect(r'" + dbPath.replace(/\\/g, '/') + "')",
      "c=conn.cursor()",
      "c.execute(\"INSERT INTO chat_log (id,session_id,task_id,role,content,created_at) VALUES ('" + id1 + "','" + sid + "','" + tid + "','tool','\u5DF2\u521B\u5EFA src/main.go\uFF0C\u5171 42 \u884C / 1024 \u5B57\u7B26\u3002'," + nowMs + ')\")',
      "c.execute(\"INSERT INTO chat_log (id,session_id,task_id,role,content,created_at) VALUES ('" + id2 + "','" + sid + "','" + tid + "','tool','\u5DF2\u4FEE\u6539 utils/helper.go\uFF0C\u66FF\u6362 3 \u5904\u3002'," + (nowMs+1) + ')\")',
      'conn.commit()',
      'conn.close()',
      'print("OK")'
    ].join(';');
    try {
      const pyOut = execFileSync(PY, ['-c', pyCode], { encoding: 'utf8', maxBuffer: 1 << 20 }).trim();
      if (pyOut !== 'OK') console.log('  S3 INSERT err: ' + pyOut);
    } catch(e) {
      console.log('  S3 INSERT fail: ' + e.message);
    }

    const a3 = await api('GET', '/api/ai/workers/' + wid + '/session-tasks/' + tid + '/artifacts?sessionId=' + sid);
    assert('S3: 有产物 API 返回 200', a3.status === 200);
    assert('S3: count=2', (a3.json.data && a3.json.data.count) === 2);
    const arts = a3.json.data.artifacts || [];
    assert('S3: 包含 src/main.go', arts.includes('src/main.go'));
    assert('S3: 包含 utils/helper.go', arts.includes('utils/helper.go'));
    console.log('  S3 artifacts:', JSON.stringify(arts));
  } else {
    console.log('  ⚠ DB 不存在，跳过 S3 有产物测试');
  }

  // ---- S4: 缺少参数 ----
  const a4 = await api('GET', '/api/ai/workers/' + wid + '/session-tasks/' + tid + '/artifacts');
  assert('S4: 缺少 sessionId 返回 400', a4.status === 400);

  // 清理
  try { await api('DELETE', '/api/ai/workers/' + wid); } catch(e) {}

  console.log('\n=== 结果: ' + passed + '/' + (passed+failed) + ' PASS' + (failed ? ' , ' + failed + ' FAIL' : '') + ' ===');
  process.exit(failed > 0 ? 1 : 0);
})().catch(function(e) {
  console.error('未捕获异常:', e.message || e);
  process.exit(2);
});
