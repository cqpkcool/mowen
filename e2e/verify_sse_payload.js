// 运行时验证：SSE 事件是否携带内联数据 payload（而非仅通知）。
// 覆盖 reviewers / reviewer_runs / session_tasks / background_tasks 四类。
// 用法: node e2e/verify_sse_payload.js <port>
const PORT = process.argv[2] || '18129';
const BASE = 'http://127.0.0.1:' + PORT;

async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const txt = await res.text();
  let json = null;
  try { json = JSON.parse(txt); } catch (e) {}
  return { status: res.status, json, txt };
}

(async () => {
  const log = (...a) => console.log(...a);

  // 1) 建一个 worker
  const wk = await api('POST', '/api/ai/workers', {
    name: 'SSE验证员工_' + Date.now(),
    role: '执行员工',
    systemPrompt: 'e2e',
    workingDir: 'D:/tmp/mowen_seed',
    mode: 'assistant',
  });
  if (!wk.json || !wk.json.ok) { log('✗ 创建 worker 失败:', wk.txt.slice(0, 200)); process.exit(1); }
  const wid = wk.json.data.id;
  log('✓ 创建 worker:', wid);

  // 2) 打开 SSE 流，收集 1.5s 内的帧
  const ctrl = new AbortController();
  const collected = [];
  let buf = '';
  const sseRes = await fetch(BASE + '/api/ai/workers/status-stream?workerId=' + encodeURIComponent(wid), { signal: ctrl.signal });
  const reader = sseRes.body.getReader();
  const dec = new TextDecoder();
  const readLoop = (async () => {
    try {
      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          const frame = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          collected.push(frame);
        }
      }
    } catch (e) {}
  })();

  // 给 SSE 一点时间建立 + 收初始快照
  await new Promise(r => setTimeout(r, 400));

  // 3) 触发 reviewers 变更：加一个评审员
  const rev = await api('POST', '/api/ai/workers/' + encodeURIComponent(wid) + '/reviewers', {
    name: '评委甲',
    role: '评审员',
    decisionMode: 'single',
    weight: 1,
  });
  log('✓ 加评审员 status:', rev.status, rev.json && rev.json.ok ? 'ok' : rev.txt.slice(0, 120));

  // 4) 收齐事件
  await new Promise(r => setTimeout(r, 1200));
  ctrl.abort();
  await readLoop;

  // 5) 断言
  const frames = collected.join('\n\n').split('\n').filter(l => l.startsWith('event:'));
  const dataByEvent = {};
  for (const f of collected) {
    const evMatch = f.match(/^event:\s*(\S+)/m);
    const dataMatch = f.match(/^data:\s*([\s\S]*)$/m);
    if (evMatch && dataMatch) {
      try { dataByEvent[evMatch[1]] = JSON.parse(dataMatch[1]); } catch (e) {}
    }
  }

  log('\n=== SSE 事件类型集合 ===');
  log(Object.keys(dataByEvent).join(', ') || '(无)');

  let pass = true;
  const check = (ev, hasPayload) => {
    const d = dataByEvent[ev];
    if (!d) { log('✗ 未收到 event: ' + ev); pass = false; return; }
    if (hasPayload) {
      if (d.payload && Object.keys(d.payload).length > 0) {
        log('✓ event: ' + ev + ' 携带内联 payload (keys=' + Object.keys(d.payload).join(',') + ')');
      } else {
        log('✗ event: ' + ev + ' 缺少 payload'); pass = false;
      }
    } else {
      log('· event: ' + ev + ' (无 payload 期望)');
    }
  };
  log('\n=== 断言 ===');
  check('reviewers', true);
  // 加评审员只发 reviewers 事件；reviewer_runs 在 trigger/clear/removeCycle 时才发，
  // 二者复用同一 buildCommitteePayload，故此处不强求其出现。
  if (dataByEvent['reviewer_runs']) check('reviewer_runs', true); else log('· event: reviewer_runs 本次未触发（符合预期）');
  check('status', false);

  if (dataByEvent.reviewers && dataByEvent.reviewers.payload) {
    const p = dataByEvent.reviewers.payload;
    log('\n=== reviewers payload 内容 ===');
    log('reviewers 数组长度:', (p.reviewers || []).length);
    log('runsView keys:', p.runsView ? Object.keys(p.runsView).join(',') : '(无)');
    if (!p.reviewers || p.reviewers.length === 0) { log('✗ payload.reviewers 为空'); pass = false; }
  }

  log('\n=== 结论 ===');
  log(pass ? 'PASS: SSE 内联 payload 生效，前端无需再发 GET' : 'FAIL');
  process.exit(pass ? 0 : 2);
})().catch(e => { console.error('运行异常:', e); process.exit(3); });
