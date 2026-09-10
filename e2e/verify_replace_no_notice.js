// Replace 路径不发 busy notice 的回归（修「同 (worker,session) 连发两次 hello 时
// notice 气泡被反复渲染、看起来像死循环」）。
//
// 复现原理：
//   修复前 produceStream 在 busyAtSubmit=true 时无条件 publish 一条
//   「已收到你的信息，当前有任务正在执行…」NOTICE。replace 触发 Cancel(sid) 让
//   awaitTailEnd 退出 → SSE 断开 → 前端 tryAutoReconnect 重连 →
//   SubscribeAndReplayFrom 把缓冲里的 notice 重放给新订阅者 → 渲染一个气泡。
//   再加上 notice 文案让用户以为「上一条还没处理」而反复重试，每点一次就 +1 气泡。
//
//   修复后 produceStream 检测到 SubmitReplaced 码，跳过 notice publish，
//   SubscribeAndReplayFrom 无 notice 可重放 → 0 气泡。
//
// 断言：连续两次 POST /chat/stream（同文本）后，开消费流扫描 3 秒，
// 收到的 notice 事件中 busy 文案（"已收到你的信息"）的数量应为 0。
//
// 用法：PORT=18142 FAKE=http://127.0.0.1:18998 node e2e/verify_replace_no_notice.js

const PORT = process.env.PORT || '18142';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18998';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let pass = 0, fail = 0;
function check(cond, msg) {
  if (cond) { pass++; console.log('  PASS  ' + msg); }
  else { fail++; console.log('  FAIL  ' + msg); }
}

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  });
  const j = await res.json().catch(() => ({}));
  if (!res.ok || (j && j.ok === false)) throw new Error(method + ' ' + path + ' 失败: ' + (res.status + ' ') + JSON.stringify(j));
  return j.data !== undefined ? j.data : j;
}

(async () => {
  // 假模型配置：baseUrl 指假端点，model 名任意；DrainRun 用 workerDelayMs 控制响应延迟。
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 64,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: 'replace-no-notice-' + Date.now(),
    role: 'assistant', mode: 'assistant',
    systemPrompt: '你是助手。',
    modelConfig: mc('worker-model'),
  });
  if (!worker || !worker.id) throw new Error('员工创建失败');
  console.log('worker=' + worker.id);

  // —— 第一次提交：触发 in-flight 任务（假模型 DELAY_MS=10s 让响应延迟）——
  const r1 = await api('POST', '/workers/' + worker.id + '/chat/stream', { message: 'hello' });
  console.log('submit1 ->', JSON.stringify(r1));
  const sessionId = r1 && r1.sessionId;
  check(!!sessionId, '第一次提交返回 sessionId');
  check(r1 && r1.replaced !== true, '第一次提交不是 replace（replaced 应为 false/undefined）');

  // —— 第二次提交（同文本，触发 replace 路径）——
  // 间隔极短（100ms），确保第一次任务仍在 in-flight。
  await sleep(100);
  const r2 = await api('POST', '/workers/' + worker.id + '/chat/stream', { message: 'hello', sessionId });
  console.log('submit2 ->', JSON.stringify(r2));
  check(r2 && r2.replaced === true, '第二次提交（同文本）应返回 replaced:true（replace 路径生效）');

  // —— 开消费流，扫描事件 3 秒，统计 busy 文案的 notice 数量 ——
  // 注意：必须用 text/event-stream Accept；空 message = 仅订阅。
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), 3000);
  let busyNoticeCount = 0;
  let allNotices = [];
  try {
    const res = await fetch(API + '/workers/' + worker.id + '/chat/stream', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Accept': 'text/event-stream' },
      body: JSON.stringify({ sessionId }),
      signal: ctrl.signal,
    });
    if (!res.ok || !res.body) throw new Error('SSE 开启失败 ' + res.status);
    const reader = res.body.getReader();
    const dec = new TextDecoder('utf-8');
    let buf = '';
    while (true) {
      const r = await reader.read();
      if (r.done) break;
      buf += dec.decode(r.value, { stream: true });
      let idx;
      while ((idx = buf.indexOf('\n\n')) >= 0) {
        const frame = buf.slice(0, idx);
        buf = buf.slice(idx + 2);
        // 解析 SSE 帧
        let name = '';
        let dataLines = [];
        frame.split('\n').forEach((line) => {
          if (line.indexOf('event:') === 0) name = line.slice(6).trim();
          else if (line.indexOf('data:') === 0) dataLines.push(line.slice(5).trim());
        });
        if (name === 'event' && dataLines.length) {
          let payload = {};
          try { payload = JSON.parse(dataLines.join('\n')) || {}; } catch (e) {}
          if (payload.event === 'notice') {
            allNotices.push(payload);
            if (typeof payload.text === 'string' && payload.text.indexOf('已收到你的信息') >= 0) {
              busyNoticeCount++;
            }
          }
        }
      }
    }
  } catch (e) {
    if (!(e && e.name === 'AbortError')) throw e;
  } finally {
    clearTimeout(timer);
  }

  console.log('扫描期间收到的 notice 事件数=' + allNotices.length +
    '，其中 busy 文案=' + busyNoticeCount);
  if (allNotices.length > 0) {
    console.log('notice 内容:');
    allNotices.forEach((n, i) => console.log('  [' + i + ']', JSON.stringify(n)));
  }

  // —— 断言：0 条 busy 文案的 notice ——
  check(busyNoticeCount === 0,
    'replace 后 0 条 busy 文案的 notice 气泡（实际 ' + busyNoticeCount + '）');

  console.log('\nREPLACE_NO_NOTICE: PASS=' + pass + ' FAIL=' + fail);
  process.exit(fail ? 1 : 0);
})().catch((e) => { console.error('E2E 异常：', e && e.message); process.exit(2); });