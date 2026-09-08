/**
 * e2e 用「可控假模型端点」。
 *
 * 为什么不用 mock provider：mock 只会回声最后一条用户消息，产出不了可被
 * reviewerVerdictRe 解析的 `VERDICT:` 行 → 永远得不到 verdict round，
 * 表现为 cycle 直接 exhausted、rounds=[]，评审闭环根本跑不起来。
 *
 * 本端点按「调用序号 + model 名」返回脚本化内容：
 *   - model 含 "reviewer"：评审员，按脚本返回 VERDICT/REASON/FINDINGS（非流式）
 *   - 其它：执行员工，返回一段「完成任务」文本（流式 SSE 或普通 JSON）
 *
 * 脚本由环境变量控制（评审员按 **model 维度** 分别计数与取脚本，
 * 这样「串行阶段式评审」可以给委员 A/B 下发不同剧本，互不串号）：
 *   REVIEW_SCRIPT=FP      前 2 次 FAIL，之后 PASS（旧脚本：两名委员各审 1 轮的首轮全 FAIL）
 *   REVIEW_SCRIPT=F1P     第 1 次 FAIL，之后 PASS（串行场景：A 修订 1 次即通过）
 *   REVIEW_SCRIPT=P       始终 PASS
 *   REVIEW_SCRIPT=FF      始终 FAIL（验证「改到上限由人收尾」）
 *   REVIEW_SCRIPT=GREET   始终 PASS（纯对话场景）
 *   REVIEW_SCRIPT=ERR     评审员调用返 HTTP 500（验证「调用失败不回写员工」）
 * 可用 REVIEW_SCRIPT_<model名> 覆盖单个评审员（优先级高于全局 REVIEW_SCRIPT）。
 */
const http = require('http');
const fs = require('fs');
const path = require('path');
const PORT = Number(process.env.PORT || 18091);

// 调用计数：按 model 维度分别统计
const calls = Object.create(null);
// 请求流水（供断言回溯）
const log = [];

// ===== 最优方案追加：FIFO 剧本队列 + cassette 录制 + debug-context =====
// 灵感来源：grok-build MockInferenceServer（FIFO enqueue_response + golden trace replay）、
//          opencode http-recorder（VCR 磁带字节级回放）、codex response-debug-context。
// 设计约束：纯追加、零破坏 —— 队列默认空 → 落回原 env-var 计数剧本；录制/解析失败一律静默吞掉。
// 适用栈：mowen-go 是 Go 后端 + Node/Playwright e2e，不引入 Bazel/Effect/bun，保持现有 Node 假模型。

// FIFO 剧本队列：按 model 分别排队，测试经 POST /__script 注入确定性回合序列。
// 队列非空时该 model 的下一请求弹出队首作为 content（覆盖下方分支逻辑）；空则走原 env-var 剧本。
const scriptQueue = Object.create(null);

// cassette 录制：把每次模型调用录成 JSONL，失败可用 e2e/lib/trace_replay.js 回放/对比。
const CASSETTE_ON = process.env.CASSETTE !== '0';
// 默认磁带名按端口稳定命名（fake-<port>），让未显式设 CASSETTE_NAME 的 run 脚本也获得
// 可定位的稳定磁带（按端口区分套件）；需时间戳隔离时再显式传 CASSETTE_NAME。
const CASSETTE_NAME = process.env.CASSETTE_NAME || ('fake-' + PORT);
const CASSETTE_DIR = process.env.CASSETTE_DIR || path.join(__dirname, '..', 'tmp', 'cassettes');
let cassettePath = '';
let cassetteFH = null;
function ensureCassette() {
  if (!CASSETTE_ON || cassetteFH) return;
  try {
    fs.mkdirSync(CASSETTE_DIR, { recursive: true });
    cassettePath = path.join(CASSETTE_DIR, CASSETTE_NAME + '.jsonl');
    cassetteFH = fs.createWriteStream(cassettePath, { flags: 'w' });
  } catch (e) { cassetteFH = null; }
}
// 脱敏：apiKey / Authorization / sk- 密钥不进 cassette。
function redact(v) {
  try {
    const s = typeof v === 'string' ? v : JSON.stringify(v);
    return s
      .replace(/"apiKey"\s*:\s*"[^"]*"/g, '"apiKey":"***"')
      .replace(/"Authorization"\s*:\s*"[^"]*"/g, '"Authorization":"***"')
      .replace(/sk-[A-Za-z0-9]{8,}/g, 'sk-***');
  } catch (e) { return ''; }
}
let ridCounter = 0;
// 录一条交互；reqPreview/respPreview 为对象或字符串，统一脱敏后落盘。
function note(rid, method, url, model, stream, status, reqPreview, respPreview, isErr) {
  if (!CASSETTE_ON) return;
  ensureCassette();
  if (!cassetteFH) return;
  const rec = {
    ts: Date.now(), rid, method, url,
    model: model || '', stream: !!stream, status,
    req: redact(reqPreview), resp: redact(respPreview), err: !!isErr,
  };
  try { cassetteFH.write(JSON.stringify(rec) + '\n'); } catch (e) {}
}

function reviewContent(n, script) {
  if (script === 'P') {
    return [
      'VERDICT: PASS',
      'REASON: 复验达标，无遗留问题。',
      'FINDINGS:',
      '',
    ].join('\n');
  }
  // F1P：第 1 次 FAIL，之后 PASS —— 串行阶段式下「该评审员要求修订 1 次即通过」。
  if (script === 'F1P') {
    if (n <= 1) {
      return [
        'VERDICT: FAIL',
        'REASON: 首轮私审发现问题，未达标。',
        'FINDINGS:',
        '- src/main.go:12 空指针未判空，输入为空时会崩溃',
        '- src/main.go:47 错误被忽略，失败时静默返回',
        '',
      ].join('\n');
    }
    return [
      'VERDICT: PASS',
      'REASON: 已按意见修订，复验通过。',
      'FINDINGS:',
      '',
    ].join('\n');
  }
  if (script === 'GREET') {
    // 纯对话（如问候）场景：员工回复既无文件产物、也无业务缺陷，直接判通过。
    // 配合「产物清单为空 → PolicyNone」的修复，验证「hello 不再被目录无关文件误判」。
    return [
      'VERDICT: PASS',
      'REASON: 员工回复为正常的问候，无文件产出、无业务缺陷，达标。',
      'FINDINGS:',
      '',
    ].join('\n');
  }
  if (script === 'FF') {
    return [
      'VERDICT: FAIL',
      'REASON: 首轮私审发现问题，未达标。',
      'FINDINGS:',
      '- src/main.go:12 空指针未判空，输入为空时会崩溃',
      '- src/main.go:47 错误被忽略，失败时静默返回',
      '- README.md:3 使用说明与实际参数不一致',
      '',
    ].join('\n');
  }
  // 默认 FP：前 2 次调用 FAIL（覆盖「2 名评审委员各审 1 次」的首轮），之后 PASS。
  // 这样 round 1 两名委员都判 FAIL → 员工必须修订；round 2 两名都 PASS → all-pass 通过。
  // （全局按 model 计数的折中：本 e2e 固定 2 名委员，故 2 次 FAIL 正好覆盖首轮。）
  if (n <= 2) {
    return [
      'VERDICT: FAIL',
      'REASON: 首轮私审发现问题，未达标。',
      'FINDINGS:',
      '- src/main.go:12 空指针未判空，输入为空时会崩溃',
      '- src/main.go:47 错误被忽略，失败时静默返回',
      '- README.md:3 使用说明与实际参数不一致',
      '',
    ].join('\n');
  }
  return [
    'VERDICT: PASS',
    'REASON: 已按意见修订，复验通过。',
    'FINDINGS:',
    '',
  ].join('\n');
}

function workerContent(n) {
  if (n <= 1) {
    return '已完成初版实现：新增 src/main.go（含入参校验与错误返回），并更新 README.md 的使用说明。';
  }
  return '已按评审意见修订：src/main.go 补了空指针判空与错误返回，README.md 同步了参数说明。';
}

// 反思智能路径（R-51/R-55）：从请求里抽取 system 消息正文，用于区分
// 「草稿生成（你是反思流架构师）」与「开工前裁剪（你是反思调度判断器）」。
function extractSystemText(payload) {
  const msgs = Array.isArray(payload.messages) ? payload.messages : [];
  for (const m of msgs) {
    if (m && (m.role === 'system' || m.role === 'system') && typeof m.content === 'string') {
      return m.content;
    }
  }
  return '';
}

// R-55 智能生成草稿：返回一份通过 GV-1~GV-7 的合法草稿 JSON（start→middle(反思)→end）。
// 注意：必须是「纯 JSON、无 markdown 围栏、无解释」，与 generate.go 的 prompt 约束一致，
// 否则 parseDraft 抽不出、会回落 fallbackDraft，就测不出真实生成路径了。
function reflectDraftJSON() {
  const draft = {
    name: '智能生成的反思图',
    nodes: [
      { tempId: 'n1', type: 'start', taskDesc: '按任务完成实现', workRole: '实现者',
        reflectRole: '实现者自检', reflectPrompt: '实现后先自查逻辑自洽', enableReflect: true,
        maxReviews: 3, passScore: 80, exhaustAction: 'continue' },
      { tempId: 'n2', type: 'middle', taskDesc: '换一双眼睛复审', workRole: '实现者',
        reflectRole: '严谨的复审者', reflectPrompt: '检查逻辑漏洞、遗漏边界与规范偏离',
        enableReflect: true, maxReviews: 3, passScore: 80, exhaustAction: 'continue' },
      { tempId: 'n3', type: 'end', taskDesc: '收尾整理与交付', enableReflect: false },
    ],
    edges: [ { from: 'n1', to: 'n2', seq: 1 }, { from: 'n2', to: 'n3', seq: 1 } ],
  };
  return JSON.stringify(draft);
}

// R-51/52/53/54 开工前裁剪：从请求的「节点清单」里挑一个中间节点跳过。
// 必须回显真实节点 id（LLM 看到的就是 briefs 里的 id），否则 skip 落不到真实节点上。
function reflectSkipJSON(payload) {
  const msgs = Array.isArray(payload.messages) ? payload.messages : [];
  let nodeList = [];
  for (const m of msgs) {
    if (m && m.role === 'user' && typeof m.content === 'string') {
      const idx = m.content.indexOf('节点清单：');
      if (idx >= 0) {
        const frag = m.content.slice(idx + '节点清单：'.length);
        const b = frag.indexOf('[');
        const e = frag.lastIndexOf(']');
        if (b >= 0 && e > b) {
          try { nodeList = JSON.parse(frag.slice(b, e + 1)); } catch (_) {}
        }
      }
    }
  }
  const mid = nodeList.find((x) => x && x.type === 'middle');
  const cand = mid || nodeList.find((x) => x && x.type !== 'start' && x.type !== 'end');
  const skipId = cand && cand.id ? cand.id : '';
  return JSON.stringify({
    skipAll: false,
    skip: skipId ? [skipId] : [],
    reasons: skipId ? { [skipId]: '智能判断：本节点与本次任务不相关，跳过省算力' } : {},
  });
}

// 反思节点运行期的「判定调用」识别。
//
// v6 起判定提示词以「【判定】」开头（engine.go 的 judgeMarker），这是跨版本最稳定的锚点；
// 旧判定提示词的措辞是 '明确写「通过」或「不通过」'，这里一并兼容。
// 若不识别，返回的只是普通任务文本而非合法 judgment → ParseJudgment 失败 → 整图按 E2 中止。
function isReflectionCall(payload) {
  const msgs = Array.isArray(payload.messages) ? payload.messages : [];
  for (const m of msgs) {
    if (m && m.role === 'user' && typeof m.content === 'string') {
      if (m.content.indexOf('【判定】') >= 0) return true;
      if (m.content.indexOf('不通过」') >= 0) return true;
    }
  }
  return false;
}

// 反思判定调用的返回。v6 判定用语为「够好 / 不够好」（R-25），旧用语「通过」仍被兼容。
//
// 注意：结论必须写在第一行（judgePrompt 要求），且不要带子弹头条目——R-25 以
// 「有没有具体待改进点」为准，带了条目即使结论是「够好」也会被裁成不够好。
// REFLECT_JUDGMENT=FAIL 可脚本化返回「不够好 + 待改进点」，用于验证
// 「修订 → 判定不够好 → 再修订 → 轮次用尽 → 带病交付」这条路径。
function reflectJudgment() {
  if (process.env.REFLECT_JUDGMENT === 'FAIL') {
    return '不够好\n- 边界情况未覆盖：缺少异常分支处理\n- 表达不够精炼：存在重复表述\n分数：55';
  }
  return '够好\n本轮修订已达预期，无待改进点。\n分数：92';
}

// CORS：前端「▶ 测试本次请求」弹窗由浏览器直连本端点（跨端口 = 跨域），
// 不放行的话 preflight（Authorization + application/json）会被浏览器拦掉。
const CORS = {
  'Access-Control-Allow-Origin': '*',
  'Access-Control-Allow-Methods': 'GET,POST,OPTIONS',
  'Access-Control-Allow-Headers': 'Content-Type,Authorization',
  'Access-Control-Max-Age': '600',
};

const server = http.createServer((req, res) => {
  if (req.method === 'OPTIONS') {
    res.writeHead(204, CORS);
    res.end();
    return;
  }
  const chunks = [];
  req.on('data', (c) => chunks.push(c));
  req.on('end', async () => {
    const body = Buffer.concat(chunks).toString('utf8');
    const rid = 'r' + (++ridCounter);
    res.setHeader('x-request-id', rid); // debug-context：每条响应带 request-id，便于定位失败请求

    if (req.url === '/__calls') {
      res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ calls, log, cassette: CASSETTE_ON ? cassettePath : '' }, null, 2));
      return;
    }
    if (req.url === '/__reset') {
      for (const k of Object.keys(calls)) delete calls[k];
      log.length = 0;
      // 同时清空 FIFO 剧本队列，保证每轮用例从干净状态开始
      for (const k of Object.keys(scriptQueue)) delete scriptQueue[k];
      res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.url === '/__script') {
      let p = {}; try { p = JSON.parse(body || '{}'); } catch (e) {}
      const m = String(p.model || '');
      if (!m) {
        res.writeHead(400, { 'Content-Type': 'application/json', ...CORS });
        res.end(JSON.stringify({ error: 'model required' }));
        return;
      }
      const arr = Array.isArray(p.responses) ? p.responses : (p.response !== undefined ? [p.response] : []);
      scriptQueue[m] = (scriptQueue[m] || []).concat(arr);
      res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ ok: true, model: m, queued: scriptQueue[m].length }));
      return;
    }
    if (req.url === '/__script_clear') {
      for (const k of Object.keys(scriptQueue)) delete scriptQueue[k];
      res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ ok: true }));
      return;
    }
    if (req.url === '/__cassette') {
      ensureCassette();
      res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ enabled: CASSETTE_ON, cassette: CASSETTE_ON ? cassettePath : '' }));
      return;
    }
    if (req.url.startsWith('/v1/models') || req.url === '/models') {
      res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ object: 'list', data: [{ id: 'reviewer-model' }, { id: 'worker-model' }] }));
      return;
    }
    if (!req.url.includes('/chat/completions')) {
      note(rid, req.method, req.url, '', false, 404, { url: req.url }, { error: 'not found' }, false);
      res.writeHead(404, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ error: { message: 'not found: ' + req.url } }));
      return;
    }
// 故意返回 401 + 嵌套错误对象，供 e2e 验证「响应区错误态样式」（红 banner + 红边 + 自动展开整棵树）。
    // 嵌套结构确保「外层 + error 子层」两个 toggle 都被自动打开（外层默认就开，
    // 子层才是 trExpandAllJson 的真正作用点）。
    if (req.url.includes('/chat/completions-err')) {
      note(rid, req.method, req.url, '', false, 401, { url: req.url }, { error: 'authentication_error' }, true);
      res.setHeader('x-cassette-path', cassettePath); // debug-context：错误响应附磁带路径
      res.writeHead(401, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({
        error: { message: '错误', type: 'authentication_error', param: null, code: null }
      }));
      return;
    }
    // 故意**不**返回任何 CORS 头：验证「经服务端代理后，目标服务不放行跨域也能正常请求」。
    // 这是改用代理的核心收益 —— 浏览器直连这个路径必然被同源策略拦成 Failed to fetch。
    if (req.url.includes('/chat/completions-nocors')) {
      note(rid, req.method, req.url, 'nocors-model', false, 200, { url: req.url }, { content: 'nocors-ok' }, false);
      res.writeHead(200, { 'Content-Type': 'application/json' }); // 无 Access-Control-Allow-*
      res.end(JSON.stringify({
        id: 'nocors-ok', object: 'chat.completion', created: Math.floor(Date.now() / 1000),
        model: 'nocors-model', choices: [{ index: 0, message: { role: 'assistant', content: 'nocors-ok' }, finish_reason: 'stop' }],
      }));
      return;
    }

    // 可选「员工模型延时」：e2e 验证评审范围时用，让 marker 插入先落地、评审后读 chat_log。
    if (process.env.DELAY_MS) {
      await new Promise((r) => setTimeout(r, Number(process.env.DELAY_MS) || 0));
    }

    let payload = {};
    try { payload = JSON.parse(body || '{}'); } catch (e) { payload = {}; }
    const model = String(payload.model || '');
    const isReviewer = model.includes('reviewer');
    // 反思智能路径（R-51/R-55）：按 system prompt 区分「草稿生成」与「开工前裁剪」。
    const systemText = extractSystemText(payload);
    const isReflectGen = systemText.includes('反思流架构师');
    const isReflectSmart = systemText.includes('反思调度判断器');
    // 计数 key：评审员按 model；反思按类型；反思判定调用单独记；其余归 worker。
    let key, n = 0, script = 'FP';
    if (isReviewer) {
      key = model; calls[key] = (calls[key] || 0) + 1; n = calls[key];
      script = (process.env['REVIEW_SCRIPT_' + model]) || process.env.REVIEW_SCRIPT || 'FP';
    } else if (isReflectGen || isReflectSmart) {
      key = isReflectGen ? 'reflect-gen' : 'reflect-smart';
      calls[key] = (calls[key] || 0) + 1; n = calls[key];
    } else if (isReflectionCall(payload)) {
      key = 'reflect-call'; calls[key] = (calls[key] || 0) + 1; n = calls[key];
    } else {
      key = 'worker'; calls[key] = (calls[key] || 0) + 1; n = calls[key];
    }
    log.push({ ts: Date.now(), model, n, stream: !!payload.stream, hasTools: Array.isArray(payload.tools) && payload.tools.length > 0, refl: isReflectGen ? 'gen' : isReflectSmart ? 'smart' : '' });

    // 可选「评审员模型延时」：e2e 验证「连接假死看门狗」时用 —— 让评审阶段静默窗口 > 看门狗阈值，
    // 模拟「评审进行中连接假死、看门狗自动重连后仍能实时收到评审员 user_msg 反馈」的端到端恢复。
    // 仅首轮评审员调用延时（n<=1），避免整轮被拉长、复审也跟着慢。
    const reviewerDelayMs = (isReviewer && n <= 1) ? Number(process.env.REVIEWER_DELAY_MS || 0) : 0;
    if (reviewerDelayMs) {
      await new Promise((r) => setTimeout(r, reviewerDelayMs));
    }

    // 可选「修订轮员工模型延时」：e2e 验证「重连重复渲染修复(P1-1)」时用 —— 让「主任务已 done 并 finalized、
    // 评审反馈已落库、但评审修订子任务仍在生产窗口内」的「重复渲染窗口」拉长，便于在窗口内切回并断言无重复气泡。
    // 仅修订轮（员工模型、n>=2）延时，主任务(n=1)与首轮评审不受影响。
    const workerDelayMs = (!isReviewer && n >= 2) ? Number(process.env.WORKER_DELAY_MS || 0) : 0;
    if (workerDelayMs) {
      await new Promise((r) => setTimeout(r, workerDelayMs));
    }

    // 可选「评审员每轮延时」：e2e 验证「评审过程实时可见(P1-2)」时用 —— 让评审员每轮调用都睡一会，
    // 拉长评审进行中的「直播窗口」，便于在窗口内断言前端实时收到 review_round 并渲染「评审过程」气泡。
    // 所有评审轮次(n>=1)都延时（评审无修订子任务嵌套，简单逐轮即可）。
    const reviewRoundDelayMs = (isReviewer) ? Number(process.env.REVIEW_ROUND_DELAY_MS || 0) : 0;
    if (reviewRoundDelayMs) {
      await new Promise((r) => setTimeout(r, reviewRoundDelayMs));
    }

    // REVIEW_SCRIPT=ERR：模拟「评审员模型调用失败」（如模型端点 5xx / 配置错误）。
    // 只让评审员（model 含 reviewer）的调用返 500，员工（worker）调用仍正常返回，
    // 这样能验证「员工正常完成 → 评审调用失败 → 评审终止、不回写员工」的闭环。
    if (isReviewer && script === 'ERR') {
      note(rid, req.method, req.url, model, !!payload.stream, 500, { model, n, reviewer: true }, { error: 'simulated 500' }, true);
      res.setHeader('x-cassette-path', cassettePath); // debug-context：错误响应附磁带路径
      res.writeHead(500, { 'Content-Type': 'application/json', ...CORS });
      res.end(JSON.stringify({ error: { message: 'model endpoint internal error: simulated config failure (HTTP 500)' } }));
      return;
    }

    // FIFO 剧本优先：队列非空则弹出队首作为 content（覆盖下方的分支逻辑）。
    // 队列空时回落到原 env-var 计数剧本，保证现有 137/137 基线完全不变。
    // 剧本项向后兼容：可为 string（仅 content），或 object{content,tool_calls}（含工具调用以驱动 agent loop 回环）。
    let fifoContent = null;
    let fifoToolCalls = undefined;
    if (scriptQueue[model] && scriptQueue[model].length) {
      const item = scriptQueue[model].shift();
      if (item == null) {
        fifoContent = '';
      } else if (typeof item === 'string') {
        fifoContent = item;
      } else if (typeof item === 'object') {
        fifoContent = item.content != null ? String(item.content) : '';
        if (Array.isArray(item.tool_calls) && item.tool_calls.length) fifoToolCalls = item.tool_calls;
      } else {
        fifoContent = String(item);
      }
    }

    const content = fifoContent != null ? fifoContent
      : isReflectGen
        ? reflectDraftJSON()            // R-55 智能生成草稿
        : isReflectSmart
          ? reflectSkipJSON(payload)    // R-51/52/53/54 开工前裁剪
          : isReviewer
            ? reviewContent(n, script)
            : isReflectionCall(payload)
              ? reflectJudgment()       // 反思节点运行期判定调用 → 通过
              : workerContent(n);

    // cassette 录制：把本次模型调用（请求摘要 + 返回内容）落盘，供 trace_replay 回放/对比。
    const reqPreview = {
      model,
      stream: !!payload.stream,
      tools: Array.isArray(payload.tools) ? payload.tools.map((t) => t.function && t.function.name).filter(Boolean) : undefined,
      lastUser: (() => {
        const ms = Array.isArray(payload.messages) ? payload.messages : [];
        for (let i = ms.length - 1; i >= 0; i--) {
          if (ms[i] && ms[i].role === 'user') return String(ms[i].content || '').slice(0, 200);
        }
        return '';
      })(),
    };
    note(rid, req.method, req.url, model, !!payload.stream, 200, reqPreview, { content: String(content).slice(0, 400) }, false);

    // 流式：返回 SSE 分片（员工路径走 ChatStream）
    if (payload.stream) {
      res.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-cache',
        'Connection': 'keep-alive',
        ...CORS,
      });
      const id = 'chatcmpl-e2e-' + Date.now();
      const assitMsg = { role: 'assistant', content };
      if (fifoToolCalls) assitMsg.tool_calls = fifoToolCalls;
      const first = {
        id, object: 'chat.completion.chunk', created: Math.floor(Date.now() / 1000), model,
        choices: [{ index: 0, delta: assitMsg, finish_reason: null }],
      };
      res.write('data: ' + JSON.stringify(first) + '\n\n');
      const last = {
        id, object: 'chat.completion.chunk', created: Math.floor(Date.now() / 1000), model,
        choices: [{ index: 0, delta: {}, finish_reason: fifoToolCalls ? 'tool_calls' : 'stop' }],
        usage: { prompt_tokens: 10, completion_tokens: 20, total_tokens: 30 },
      };
      res.write('data: ' + JSON.stringify(last) + '\n\n');
      res.write('data: [DONE]\n\n');
      res.end();
      return;
    }

    // 非流式：评审员路径走 client.Chat
    const msg = { role: 'assistant', content };
    if (fifoToolCalls) msg.tool_calls = fifoToolCalls;
    res.writeHead(200, { 'Content-Type': 'application/json', ...CORS });
    res.end(JSON.stringify({
      id: 'chatcmpl-e2e-' + Date.now(),
      object: 'chat.completion',
      created: Math.floor(Date.now() / 1000),
      model,
      choices: [{ index: 0, message: msg, finish_reason: fifoToolCalls ? 'tool_calls' : 'stop' }],
      usage: { prompt_tokens: 10, completion_tokens: 20, total_tokens: 30 },
    }));
  });
});

server.listen(PORT, '127.0.0.1', () => {
  console.log('[fake-llm] listening on http://127.0.0.1:' + PORT + '  REVIEW_SCRIPT=' + (process.env.REVIEW_SCRIPT || 'FP'));
});
