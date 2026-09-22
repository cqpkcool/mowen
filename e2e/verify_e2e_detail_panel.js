// 断言：E2E 测试节点的「工具活动 / 为什么没测」在**真浏览器**里看得见。
//
// 为什么必须有这一套（Go 侧已有两道围栏，仍然不够）：
//   · nodes/e2e_test.go 只证明 recordE2E* 把键写进了 NodeRun.ResponseJSON；
//   · static_contract_test.go:TestStaticE2EDetailKeysMatchRecord 只证明「落库键」与「app.js 读的键」两张表对得上。
//   两条都是源码级比对，证明不了 API 真把 responseJson 透出来、也证明不了面板真把那句话渲染成像素。
//   缺陷③ 的原始表征恰恰是「面板恒空」——用户据此断定「e2e 节点没调用工具」。所以验收必须在 DOM 上做。
//
// 跑的是最真实的一条路径：e2e-test 出厂画布 + 一轮纯对话任务（假模型不产 tool_calls）
//   ⇒ model → branch(toolcalls:none) → e2e 节点 A 闸门：
//        第 1 次命中「零可测产物」= fail 回炉（不发 LLM，把「先写文件再来测」投给下一次生成）
//        ⇒ branch2(fail) → model → branch(none) → e2e 第 2 次命中 = skipped → end
//   （2026-09-22 改判据前：第 1 次就直接 skip，于是「什么都没实现」被零成本吞掉、画布照样报完成。）
//
// 断言分三层：
//   A 组（API）：本轮真的回炉过一次 —— 两个 e2e nodeRun、中间夹着 model，
//               第 1 个 judge={pass:false, 非 skipped}+issues 带根因，第 2 个 judge.skipped=true；
//               两者的 responseJson 都带 {skippedBeforeModel,skipReason,artifacts}，且 requestJson 恒空
//               —— 闸门在发模型之前就 return，有请求体即说明「零成本」被写坏了。
//   D 组（DOM） ：逐轮明细弹窗里「待测产物清单」小节、空态文案、「未发起测试」一行的值
//               **逐字等于** API 的 skipReason；回炉那一轮的判定徽章是「✗ 不通过」+ issues 原文。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// 取最近一次画布运行里的 e2e 节点 nodeRun。
// 走 /agentloop/runs → /agentloop/runs/{rid}（运行详情自带 nodeRuns），**不走** /round-traces：
// 后者不带 sessionId 时按 worker 的「默认会话」查，而聊天轮的会话未必是那个，会静默查出空数组
// —— 空数组在这里既可能是「没跑到节点」也可能是「查错会话」，这种二义性不能当前置条件。
async function e2eRun(page) {
  // ⚠️ page.evaluate 只序列化函数本身：BASE / WID 这类 Node 侧常量在浏览器里是 undefined，必须走参数传入。
  return page.evaluate(async (a) => {
    const p = a.base + '/api/ai/workers/' + encodeURIComponent(a.wid);
    const runs = (await (await fetch(p + '/agentloop/runs')).json()).data || [];
    const list = Array.isArray(runs) ? runs : [];
    let best = null;
    list.forEach(r => { if (r && (!best || (r.startedAt || 0) >= (best.startedAt || 0)) && r.id) best = r; });
    if (!best) return { runs: list.length, runId: '', status: '', types: [], nr: null, first: null, e2eCount: 0 };
    const d = (await (await fetch(p + '/agentloop/runs/' + encodeURIComponent(best.id))).json()).data || {};
    const nrs = d.nodeRuns || [];
    // nodeRuns 按执行顺序返回：两个 e2e 依次是「第 1 次命中闸门（fail 回炉）」与「第 2 次（skip 收尾）」。
    const e2es = nrs.filter(x => x && x.nodeType === 'e2e');
    return {
      runs: list.length, runId: best.id, status: d.status || best.status || '',
      types: nrs.map(x => x.nodeType),
      first: e2es[0] || null, nr: e2es[e2es.length - 1] || null, e2eCount: e2es.length,
    };
  }, { base: BASE, wid: WID });
}

// 等最新一条 run 进终态。**在 Node 侧轮询，不用 page.waitForFunction**：
// 谓词跑在浏览器里，Playwright 何时判定「条件成立」不受我们控制（本轮就吃过亏：谓词提前为真
// ⇒ 脚本提前 close 浏览器 ⇒ 聊天 run 的客户端断连被取消 ⇒ 第二次模型调用报 wsarecv RST，
// 看上去像假模型被打挂，其实是自己把任务掐了）。Node 侧 while + 显式超时没有这个歧义。
async function waitRunSettled(page, base, wid, timeoutMs) {
  const deadline = Date.now() + (timeoutMs || 90000);
  let last = { runId: '', status: '' };
  while (Date.now() < deadline) {
    try {
      last = await page.evaluate(async (a) => {
        const p = a.base + '/api/ai/workers/' + encodeURIComponent(a.wid);
        const rs = (await (await fetch(p + '/agentloop/runs')).json()).data || [];
        const list = Array.isArray(rs) ? rs : [];
        let best = null;
        list.forEach(r => { if (r && r.id && (!best || (r.startedAt || 0) >= (best.startedAt || 0))) best = r; });
        if (!best) return { runId: '', status: '' };
        // 终态只认**运行详情**的 status：列表 row 不带这个键，按 row 判会恒真。
        const d = (await (await fetch(p + '/agentloop/runs/' + encodeURIComponent(best.id))).json()).data || {};
        return { runId: best.id, status: d.status || '' };
      }, { base, wid });
    } catch (e) { /* 页面瞬时不可用（SSE 重连等）不算失败，下一轮再读 */ }
    if (last.status && last.status !== 'running') return last;
    await page.waitForTimeout(300);
  }
  return last;
}

// 展开指定 nodeRun 的那棵一级节点（renderNodeTree 只默认展开第 0 个；折叠态的 innerText 是空串）。
// 一级展开还不够：小节自身也是折叠的，得连 .rt-node-section-head 一起点开，否则读不到像素文本。
async function expandNode(page, nrid) {
  const ok = await page.evaluate((id) => {
    const nodes = Array.from(document.querySelectorAll('#roundTraceList .rt-node-tree-node'));
    const n = nodes.filter(x => x.getAttribute('data-nrid') === id)[0];
    if (!n) return 'NO_NODE:' + id + ' of ' + nodes.map(x => x.getAttribute('data-nrid')).join(',');
    const head = n.querySelector('.rt-node-tree-head');
    if (head) head.click();
    n.querySelectorAll('.rt-node-section-head, .rt-node-subsection-head').forEach(hd => hd.click());
    const body = n.querySelector('.rt-node-tree-body');
    return body && getComputedStyle(body).display !== 'none' ? 'ok' : 'STILL_COLLAPSED';
  }, nrid);
  await page.waitForTimeout(250);
  return ok;
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    // ── 1. 跑一轮纯对话：假模型不回 tool_calls ⇒ 画布必然走到 e2e 节点的 A 闸门
    await H.runRound(page, '帮我写一个 react 登录页面', 800);
    // 同步点：等 run 进终态（落库是异步的，且回炉后还有第二次模型调用，半程读必然少一个 e2e 节点）。
    let found = { runs: 0, runId: '', status: '', types: [], nr: null, first: null, e2eCount: 0 };
    const settled = await waitRunSettled(page, BASE, WID, 90000);
    found = await e2eRun(page);
    const nr = found.nr;
    // 前置条件本身也要断言：run 必须**跑到终态且正常收尾**（error/limit 说明回炉链条把任务打挂了；
    // running = 90s 都没收尾）。没有 A0，后面整段会在无对象状态下报红，看不出根因。
    check('A0 本轮画布 run 已进终态且正常收尾', settled.status === 'done',
      'status=' + settled.status + ' run=' + settled.runId);
    check('A1 画布真的走到了 e2e 节点（有 nodeRun 落库）', !!nr,
      'runs=' + found.runs + ' run=' + found.runId + ' status=' + found.status + ' types=' + found.types.join(','));
    if (!nr) throw new Error('前置条件不满足（R6）：没有 e2e nodeRun，后面全是无对象可断言');

    // ── 2. A 组：落库 + API 透出的 responseJson（缺陷③ 修的就在这，修前恒为空对象）
    const resp = nr.responseJson || {};
    const req = nr.requestJson || {};
    check('A2 e2e 节点已落库 requestJson/responseJson（面板有数据可读）',
      Object.keys(resp).length > 0, 'respKeys=' + Object.keys(resp).join(','));
    check('A3 responseJson.skippedBeforeModel = true（闸门在发模型之前就结束了）',
      resp.skippedBeforeModel === true, String(resp.skippedBeforeModel));
    check('A4 skipReason 是一句能看懂的原因（不是空串）',
      typeof resp.skipReason === 'string' && resp.skipReason.length >= 8, JSON.stringify(resp.skipReason));
    check('A5 artifacts 是数组且本轮为空（纯对话确实无可测产物）',
      Array.isArray(resp.artifacts) && resp.artifacts.length === 0, JSON.stringify(resp.artifacts));
    check('A6 闸门路径**没有**请求体（零成本跳过 = 一次 LLM 调用都没发）',
      Object.keys(req).length === 0, 'reqKeys=' + Object.keys(req).join(','));

    // ── 2b. 回炉：本轮真的因为「什么都没实现」被退回 model 补做了一次
    const first = found.first || {};
    const fj = first.judge || {};
    check('A7 一轮纯对话里 e2e 节点被执行 2 次（第 1 次 fail 回炉、第 2 次 skip 收尾）',
      found.e2eCount === 2, 'e2eCount=' + found.e2eCount + ' types=' + found.types.join(','));
    // fail 边指 model：两个 e2e 之间必须又跑过一次 model，否则回炉只是画布上的装饰线。
    check('A8 fail→model 回炉边真的被走过（两个 e2e 之间有 model）',
      found.types.lastIndexOf('model') > found.types.indexOf('e2e'), found.types.join(','));
    check('A9 第 1 次闸门判 fail 且不是 skipped（无产物不再被零成本吞掉）',
      fj.pass === false && !fj.skipped, JSON.stringify(fj));
    check('A10 fail 的 issues 给出根因与动作（让模型知道该去写文件）',
      (fj.issues || []).join(' ').indexOf('可测产物') >= 0
      && (fj.issues || []).join(' ').indexOf('write_file') >= 0, JSON.stringify(fj.issues));
    const sj = (found.nr && found.nr.judge) || {};
    // 必须带上 e2eCount===2：只有 1 个 nodeRun 时 first 与 nr 是同一行，「第 2 次 skipped」会被同一行
    // 的 skipped 判定蒙对（变异验证里 A11 就是这样假绿的）。
    check('A11 第 2 次闸门仍是 skipped 收尾（纯问答任务最多被回炉一次）',
      found.e2eCount === 2 && sj.skipped === true && sj.pass === true, JSON.stringify(sj));

    // ── 3. D 组：真浏览器里打开「逐轮明细」弹窗，量像素级的文本
    const traceBtn = '#sessionTaskList .task-row .trace-btn';
    check('trace-btn 存在', (await page.locator(traceBtn).count()) === 1, 'count=' + await page.locator(traceBtn).count());
    await page.evaluate(sel => document.querySelector(sel).click(), traceBtn);
    await page.waitForSelector('#traceModal.active', { timeout: 10000 });
    await page.waitForSelector('#roundTraceList .rt-node-tree-node', { timeout: 10000 });
    await page.waitForTimeout(400);

    const expand = await expandNode(page, nr.id);
    check('e2e 节点行可展开（data-nrid 与 API 一致）', expand === 'ok', expand);
    const txt = await page.evaluate((id) => {
      const n = Array.from(document.querySelectorAll('#roundTraceList .rt-node-tree-node'))
        .filter(x => x.getAttribute('data-nrid') === id)[0];
      return n ? (n.innerText || '') : '';
    }, nr.id);

    check('D1 渲染出「待测产物清单」小节（修前这一节根本没数据，恒不出现）',
      txt.indexOf('待测产物清单') >= 0, 'len=' + txt.length);
    check('D2 空清单有明确空态文案，而不是留白让用户以为「没调工具」',
      txt.indexOf('本轮无待测产物') >= 0, txt.slice(0, 260));
    check('D3 「未发起测试」一行出现，且值逐字等于 API 的 skipReason',
      txt.indexOf('未发起测试') >= 0 && txt.indexOf(resp.skipReason) >= 0,
      'api=' + JSON.stringify(resp.skipReason) + ' domHas=' + (txt.indexOf(resp.skipReason) >= 0));
    check('D4 没有退化到「（未给出原因）」兜底串', txt.indexOf('（未给出原因）') < 0, '');
    // 闸门既没请求也没响应：这一节若出现，就是前端凭不存在的数据渲染出来的。
    check('D5 闸门路径不渲染「模型请求 / 响应」小节（无数据即无小节）',
      txt.indexOf('模型请求 / 响应') < 0, txt.slice(0, 260));

    // ── 4. 回炉那一轮在真浏览器里的样子：✗ 不通过 + 逐字 issues（否则用户只看到两个一样的跳过节点）
    const expand1 = await expandNode(page, first.id);
    check('D6 回炉轮的 e2e 行可展开（data-nrid 与 API 一致）', expand1 === 'ok', expand1);
    const txt1 = await page.evaluate((id) => {
      const n = Array.from(document.querySelectorAll('#roundTraceList .rt-node-tree-node'))
        .filter(x => x.getAttribute('data-nrid') === id)[0];
      return n ? (n.innerText || '') : '';
    }, first.id);
    const issues1 = (fj.issues || []).map(s => String(s));
    check('D7 回炉轮判定徽章是「✗ 不通过」（不是「不适用」）',
      txt1.indexOf('✗ 不通过') >= 0 && txt1.indexOf('不适用') < 0, txt1.slice(0, 260));
    check('D8 回炉轮的 issues 原文逐字渲染（Go 写什么，面板就给什么）',
      issues1.length > 0 && issues1.every(s => txt1.indexOf(s) >= 0),
      'issues=' + JSON.stringify(issues1) + ' domLen=' + txt1.length);

    check('console.error 为 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    check('pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));

    await page.screenshot({ path: path.join(__dirname, '.run', 'verify_e2e_detail_panel.png') });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
  } finally {
    await H.finish(results, browser);
  }
})();
