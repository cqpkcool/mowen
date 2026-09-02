/**
 * 验证：worker 主任务完成后，DONE 事件被 hold 到「含串行评审的整段 agent loop」最终完成后才下发。
 *
 * 关键修正（相对初版脚本的 bug）：
 *   1) /chat/stream 带文本 = 生产者，只返回 {queued:true} JSON 并立即关闭，不流式下发事件；
 *      真正的事件流需「先」以无文本方式打开一条 SSE 消费连接（consumeStream），再单独 POST 生产请求。
 *   2) SSE 双层 framing：对 user_msg/tool 等事件，外层 event: 恒为字面量 "event"，
 *     真实类型在 data 的 data.event 字段里；只有 done/delta/reasoning/error 用真实类型作外层 event。
 *
 * 断言（对应需求「只当 agentloop 审核结束后才算完成」）：
 *   - 整段链路只下发恰好 1 个 done（主任务 + 评审修订子任务合并为一次完成），
 *     旧实现会下发 2 个 done（主任务完成即下发，修订子任务完成再下发）→ 前端会提前 idle。
 *   - 若存在评审反馈气泡（source=reviewer 的 user_msg），它必须出现在 done 之前。
 *
 * 前置：
 *   1) fake_llm_server.js 已在 18091 运行（REVIEW_SCRIPT=F1P）
 *   2) mowen-go 已在 18100 运行且 rootDir 为干净临时库
 * 用法：node e2e/verify_done_hold.js
 */
const BASE = process.env.BASE || 'http://127.0.0.1:18100';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18091';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) {}
  if (!res.ok) {
    const msg = json && json.message ? json.message : text.slice(0, 200);
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + msg);
  }
  return json;
}

// 把一条 SSE 帧（外层 event + data JSON）归一成 {type, data}。
function normalize(outer, dataStr) {
  let data = null;
  try { data = JSON.parse(dataStr); } catch (e) { data = {}; }
  let type;
  if (outer === 'done') type = 'done';
  else if (outer === 'delta' || outer === 'reasoning' || outer === 'error') type = outer;
  else if (outer === 'event') type = (data && data.event) ? data.event : 'event';
  else type = outer;
  return { type, data };
}

// 打开一条「消费」SSE 连接（无文本），把事件持续写入 events，连接关闭时 resolve。
function consumeEvents(workerId, sid, events) {
  return new Promise(async (resolve, reject) => {
    const res = await fetch(BASE + '/api/ai/workers/' + workerId + '/chat/stream', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Accept': 'text/event-stream' },
      body: JSON.stringify({ sessionId: sid }), // 无文本 → consumeStream
    });
    if (!res.ok || !res.body) { reject(new Error('consume SSE 打开失败')); return; }
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buf = '';
    let curOuter = '';
    let curData = '';
    const flushFrame = () => {
      if (curOuter || curData) {
        events.push(normalize(curOuter, curData));
        curOuter = ''; curData = '';
      }
    };
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        const lines = buf.split('\n');
        buf = lines.pop();
        for (const line of lines) {
          if (line === '') { flushFrame(); continue; }
          if (line.startsWith('event:')) curOuter = line.slice(6).trim();
          else if (line.startsWith('data:')) curData += (curData ? '\n' : '') + line.slice(5).trim();
        }
      }
      flushFrame();
      resolve();
    } catch (e) { reject(e); }
  });
}

function findFeedbackIdx(events) {
  // 评审反馈气泡：source=reviewer 的 user_msg（含「修订」等关键词）。
  return events.findIndex((e) =>
    e.type === 'user_msg' &&
    e.data && e.data.message &&
    (e.data.message.source === 'reviewer' ||
     (typeof e.data.message.content === 'string' && /评审|修订|未通过|revise/i.test(e.data.message.content)))
  );
}

(async () => {
  // 1) 创建执行员工
  const worker = (await api('POST', '/api/ai/workers', {
    name: 'done-hold-员工',
    role: 'assistant',
    mode: 'agent',
    systemPrompt: '按用户要求完成任务。',
    modelConfig: {
      provider: 'openai',
      model: 'worker-model',
      baseUrl: FAKE + '/v1',
      apiKey: 'e2e',
      temperature: 0.1,
      maxTokens: 2048,
      timeoutMs: 30000,
      maxRetries: 0,
    },
  })).data;

  // 2) 创建评审员（F1P：首轮 FAIL，修订后 PASS）
  await api('POST', '/api/ai/workers/' + worker.id + '/reviewers', {
    name: '严格评审员',
    role: '代码质量',
    systemPrompt: '严格评审代码质量。',
    modelConfig: {
      provider: 'openai',
      model: 'reviewer-model',
      baseUrl: FAKE + '/v1',
      apiKey: 'e2e',
      temperature: 0.1,
      maxTokens: 2048,
      timeoutMs: 30000,
      maxRetries: 0,
    },
    enabled: true,
    maxRevisions: 3,
  });

  // 3) 建会话
  const sess = (await api('POST', '/api/ai/workers/' + worker.id + '/sessions', { title: 'e2e-done-hold' })).data;
  const sid = sess.id;
  console.log('worker=' + worker.id + ' session=' + sid);

  // 4) 先打开消费 SSE 连接（无文本），再单独 POST 生产请求
  const events = [];
  const consumeP = consumeEvents(worker.id, sid, events);

  console.log('发送生产请求并监听 SSE（等待整段 agent loop 含评审结束）...');
  const submit = await api('POST', '/api/ai/workers/' + worker.id + '/chat/stream', {
    sessionId: sid,
    message: '实现一个 hello world 工具。',
  });
  console.log('  submit =', JSON.stringify(submit.data || submit));

  // 5) 等待消费连接关闭（producing 窗口结束后由服务端 idle 超时关闭）
  const timeout = new Promise((_, rej) => setTimeout(() => rej(new Error('SSE 超时（120s 未结束）')), 120000));
  try {
    await Promise.race([consumeP, timeout]);
  } catch (e) {
    console.error('  [warn]', e.message);
  }

  const types = events.map((e) => e.type);
  console.log('SSE 事件序列:', types.join(' '));
  console.log('事件总数 =', events.length);

  const doneIdxs = types.map((t, i) => (t === 'done' ? i : -1)).filter((i) => i >= 0);
  const doneCount = doneIdxs.length;
  const feedbackIdx = findFeedbackIdx(events);

  let ok = true;
  const fail = (m) => { ok = false; console.error('FAIL：' + m); };

  if (doneCount === 0) fail('未收到任何 done 事件');
  else if (doneCount !== 1) fail('done 事件数应为 1（主任务+评审合并为一次完成），实际=' + doneCount + '；旧实现会下发 2 个导致前端提前 idle');
  else console.log('PASS：恰好 1 个 done（整段 agent loop 含评审结束后才下发）');

  if (feedbackIdx === -1) {
    console.log('INFO：未检测到评审反馈气泡（可能首轮即 PASS），跳过顺序断言');
  } else {
    if (doneIdxs[0] < feedbackIdx) fail('done 出现在评审反馈之前，说明主任务完成后就提前恢复了空闲');
    else console.log('PASS：done 出现在评审反馈气泡之后（idx done=' + doneIdxs[0] + ' > feedback=' + feedbackIdx + '）');
  }

  if (ok) {
    console.log('\n✅ 验证通过：前端会在「agent loop + 串行评审」全部结束前保持处理中，按钮不会提前恢复空闲。');
    process.exit(0);
  } else {
    console.error('\n❌ 验证未通过。');
    process.exit(1);
  }
})().catch((e) => { console.error(e); process.exit(2); });
