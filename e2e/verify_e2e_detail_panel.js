// 断言：E2E 测试节点的「工具活动 / 为什么没测」，以及它下游「测试收敛」分支节点的
//       「为什么走这条边、其余规则为什么没走」，在**真浏览器**里看得见。
//
// 为什么必须有这一套（Go 侧已有两道围栏，仍然不够）：
//   · nodes/e2e_test.go 只证明 recordE2E* 把键写进了 NodeRun.ResponseJSON；
//   · static_contract_test.go:TestStaticE2EDetailKeysMatchRecord 只证明「落库键」与「app.js 读的键」两张表对得上。
//   两条都是源码级比对，证明不了 API 真把 responseJson 透出来、也证明不了面板真把那句话渲染成像素。
//   缺陷③ 的原始表征恰恰是「面板恒空」——用户据此断定「e2e 节点没调用工具」。所以验收必须在 DOM 上做。
//
// 跑的是最真实的一条路径：e2e-test 出厂画布 + 一轮纯对话任务（假模型不产 tool_calls）
//   ⇒ model → branch(toolcalls:none) → e2e 节点 A 闸门：
//        命中「零可测产物」= 三态里的 **不适用**（skipped，归一 pass=true）→ branch2(skip) → end
//        整轮只有 1 次模型执行、0 次工具执行——这是本套件守的工作量上界。
//   （2026-09-22 曾一度改成「首次 fail 回炉 model、第二次才 skip」，同日撤回：一句 hello 因回炉文案
//     被模型当成任务而烧掉 14 次模型执行 / 175.5s，且产物一旦出现闸门就永久不再命中。见 docs R-21。）
//
// 断言分三层：
//   A 组（API）：e2e 只执行 1 次、model 只执行 1 次；judge={skipped:true, pass:true}、无 issues；
//               responseJson 带 {skippedBeforeModel,skipReason,artifacts}，且 requestJson 恒空
//               —— 闸门在发模型之前就 return，有请求体即说明「零成本」被写坏了。
//   D 组（DOM） ：节点执行明细弹窗里「待测产物清单」小节、空态文案、「未发起测试」一行的值
//               **逐字等于** API 的 skipReason；判定徽章是「⚠ 不适用」而不是「✗ 不通过」。
//   B 组（API）：「测试收敛」分支节点落库的路由决策——走向带**节点名**（不是裸 ID）、整张规则清单
//               的求值状态（hit/miss/unreached）、输入信号快照，且理由不再写成 `e2e.pass=<bool>`
//               （那种写法会把「不适用」渲染成「测试通过」）。
//   E 组（DOM） ：分支节点行的「本节点不调用模型」自证一行、走向是节点名、「评估依据」小节把
//               skip 那条渲染成「· 未轮到」，快照里判定是「不适用」。
//               —— 这三条正是 2026-09-23 用户看截图问「分支节点是否调用模型，怎么没有提交信息 /
//                  模型参数」的根因：面板只给「命中那一条」，剩下的都是空白。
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
    if (!best) return { runs: list.length, runId: '', status: '', types: [], nr: null, first: null, e2eCount: 0, branches: [] };
    const d = (await (await fetch(p + '/agentloop/runs/' + encodeURIComponent(best.id))).json()).data || {};
    const nrs = d.nodeRuns || [];
    // nodeRuns 按执行顺序返回：零产物那一轮只应有一个 e2e 行（不适用直接收口，不回炉重测）。
    const e2es = nrs.filter(x => x && x.nodeType === 'e2e');
    return {
      runs: list.length, runId: best.id, status: d.status || best.status || '',
      types: nrs.map(x => x.nodeType),
      first: e2es[0] || null, nr: e2es[e2es.length - 1] || null, e2eCount: e2es.length,
      // 分支行按执行序带出（本轮有两个：[是否调用工具] 与 [测试收敛]）。谁是谁不靠下标猜——
      // 靠 responseJson.rules 里的标签认，只有测试收敛会配 e2e 规则。
      branches: nrs.filter(x => x && x.nodeType === 'branch'),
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
    // 同步点：等 run 进终态（落库是异步的，半程读会少节点，A7/A8 的次数断言必须在终态后读）。
    let found = { runs: 0, runId: '', status: '', types: [], nr: null, first: null, e2eCount: 0 };
    const settled = await waitRunSettled(page, BASE, WID, 90000);
    found = await e2eRun(page);
    const nr = found.nr;
    // 前置条件本身也要断言：run 必须**跑到终态且正常收尾**（error/limit 说明链条把任务打挂了；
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

    // ── 2b. 三态里的「不适用」：零产物首轮即收口，不回炉、不伪装失败（守的是**工作量上界**）
    const j = nr.judge || {};
    check('A7 一轮纯对话里 e2e 节点只执行 1 次（不适用直接收口，不再重测）',
      found.e2eCount === 1, 'e2eCount=' + found.e2eCount + ' types=' + found.types.join(','));
    // 上界的真正含义：没有 fail→model 那条回炉边被点着。回炉曾把一句 hello 烧成 14 次模型执行。
    check('A8 整轮 model 只执行 1 次（零产物问答不该触发任何修复回环）',
      found.types.filter(t => t === 'model').length === 1, found.types.join(','));
    check('A9 闸门判 skipped 且归一为 pass=true（不适用 ≠ 测试不通过，不该把画布推向 model）',
      j.skipped === true && j.pass === true, JSON.stringify(j));
    check('A10 判定里没有 issues（issues 是失败归因，会驱动修复回环；不适用没有归因）',
      !(j.issues && j.issues.length), JSON.stringify(j.issues));
    check('A11 节点产出如实写明「不适用」（该交付却零交付要被看见，而不是静默跳过）',
      String(nr.output || '').indexOf('不适用') >= 0, JSON.stringify(String(nr.output || '').slice(0, 160)));

    // ── 2c. B 组：下游「测试收敛」分支节点落库的路由决策。
    // 这一节是 2026-09-23 那张截图问出来的：面板只给「命中那一条」的 label + 理由 + 裸 ID 走向，
    // 剩下的空白被读成了「分支节点是不是也调了模型，怎么没有提交信息与模型参数」。
    const br = (found.branches || []).filter(b => {
      const rs = (b.responseJson || {}).rules || [];
      return rs.some(r => String((r && r.label) || '').indexOf('E2E') >= 0);
    }).pop() || null;
    const bdec = (br && br.responseJson) || {};
    check('B0 本轮有带规则清单的「测试收敛」分支 nodeRun',
      !!br && Array.isArray(bdec.rules) && bdec.rules.length > 0,
      'branches=' + (found.branches || []).length + ' keys=' + Object.keys(bdec).join(','));
    if (!br) throw new Error('前置条件不满足：没有带 rules 的分支 nodeRun（引擎未落库决策轨迹）');
    check('B1 分支节点自证「没调模型」（noModel=true）', bdec.noModel === true, String(bdec.noModel));
    // 截图里那条是「ln-mucty88y2576d5a节点（ln-mucty88y2576d5a）」——名字丢了，只剩裸 ID。
    check('B2 走向带目标节点名与类型（不是裸 ID）',
      typeof bdec.nextName === 'string' && bdec.nextName.length >= 2 && !/^ln-/.test(bdec.nextName) && !!bdec.nextType,
      'nextName=' + JSON.stringify(bdec.nextName) + ' nextType=' + bdec.nextType);
    const bstates = bdec.rules.map(r => r.state).join(',');
    const blabels = bdec.rules.map(r => r.label).join(',');
    check('B3 整张规则清单都在（4 条规则 + 默认，按出边 seq 求值序）',
      bdec.rules.length === 5 && blabels === '有工具,E2E 测试:fail,E2E 测试:pass,E2E 测试:skip,默认',
      'n=' + bdec.rules.length + ' labels=' + blabels);
    check('B4 求值状态如实：首条命中即停，命中项之后的 skip 是「未轮到」，default 不算走兜底',
      bstates === 'miss,miss,hit,unreached,miss', 'states=' + bstates);
    check('B5 每条规则都带目标名 + 目标类型（前端不必拿 ID 去猜文案）',
      bdec.rules.every(r => r.toName && r.toType),
      JSON.stringify(bdec.rules.map(r => [r.label, r.toName, r.toType])));
    const hitRule = bdec.rules.filter(r => r.state === 'hit')[0] || {};
    // 两套数据（「命中那一条」与「整张清单」）各说各话的话，面板就会自相矛盾——这里钉死同源。
    check('B6 命中的那条 == 实际走向（label 与 nextNode 对得上）',
      hitRule.label === bdec.label && hitRule.to === bdec.nextNode,
      'hit=' + JSON.stringify([hitRule.label, hitRule.to]) + ' dec=' + JSON.stringify([bdec.label, bdec.nextNode]));
    const sig = bdec.signals || {};
    check('B7 输入信号快照在：判定是三态的「不适用」，工具调用数 0',
      !!sig.judge && sig.judge.verdict === '不适用' && sig.toolCalls === 0, JSON.stringify(sig));
    check('B8 快照里的不适用原因 == 判定里的 skipReason（同一次判定，两处口径必须一致）',
      !!sig.judge.skipReason && sig.judge.skipReason === j.skipReason,
      'branch=' + JSON.stringify(sig.judge.skipReason) + ' judge=' + JSON.stringify(j.skipReason));
    check('B9 命中理由已三态化：写明「不适用」，且不出现 .pass=<bool> 那种老写法',
      String(bdec.reason).indexOf('不适用') >= 0 && !/\.pass=/.test(String(bdec.reason)),
      JSON.stringify(bdec.reason));

    // ── 3. D 组：真浏览器里打开「节点执行明细」弹窗，量像素级的文本
    const traceBtn = '#sessionTaskList .task-row .trace-btn';
    check('trace-btn 存在', (await page.locator(traceBtn).count()) === 1, 'count=' + await page.locator(traceBtn).count());
    await page.evaluate(sel => document.querySelector(sel).click(), traceBtn);
    // 2026-10-13 起这张是 .modal.region 覆盖区，开合看 hidden 属性，不再挂 .active 类。
    await page.waitForSelector('#traceModal:not([hidden])', { timeout: 10000 });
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

    // ── 4. 三态徽章在真浏览器里的样子：「⚠ 不适用」而不是「✗ 不通过」，原因逐字给到面板。
    // 不再二次 expandNode：本行 D1~D5 已展开，同一个头再点一次是**折叠**（会读出空文本，看着像断言失败）。
    check('D6 判定徽章是「⚠ 不适用」（不是「✗ 不通过」——把不适用报成失败就会触发回炉）',
      txt.indexOf('⚠ 不适用') >= 0 && txt.indexOf('✗ 不通过') < 0, txt.slice(0, 260));
    check('D7 不适用原因逐字等于 API 的 skipReason（Go 写什么，面板就给什么）',
      !!j.skipReason && txt.indexOf(j.skipReason) >= 0, 'api=' + JSON.stringify(j.skipReason));
    check('D8 没有「发现的问题」小节（不适用不该留下失败归因）',
      txt.indexOf('发现的问题') < 0, txt.slice(0, 260));

    // ── 5. E 组：分支节点那一行的真 DOM。截图里红框那块空白就在这里。
    const bexp = await expandNode(page, br.id);
    check('分支节点行可展开（data-nrid 与 API 一致）', bexp === 'ok', bexp);
    const btxt = await page.evaluate((id) => {
      const n = Array.from(document.querySelectorAll('#roundTraceList .rt-node-tree-node'))
        .filter(x => x.getAttribute('data-nrid') === id)[0];
      return n ? (n.innerText || '') : '';
    }, br.id);
    check('E1 「本节点不调用模型」的自证一行真的渲染出来了',
      btxt.indexOf('本节点不调用模型') >= 0 && btxt.indexOf('提交信息') >= 0, 'len=' + btxt.length);
    // 裸 ID 文案是 nodeTypeLabel(id) 兜底出来的（'ln-xxx节点（ln-xxx）'），修前正是这个样子。
    check('E2 走向显示目标节点名，不再出现「ln-…节点（ln-…）」裸 ID',
      btxt.indexOf(bdec.nextName + '（') >= 0 && btxt.indexOf('节点（ln-') < 0,
      'want=' + JSON.stringify(bdec.nextName + '（') + ' ' + btxt.slice(0, 300));
    check('E3 「评估依据」小节在（修前这一节整块不存在）',
      btxt.indexOf('评估依据') >= 0 && btxt.indexOf('求值时的输入快照') >= 0, btxt.slice(0, 260));
    check('E4 五条规则逐条列出，命中标 ✓、未轮到的 skip 标「· 未轮到」',
      btxt.indexOf('#3 E2E 测试:pass') >= 0 && btxt.indexOf('#4 E2E 测试:skip') >= 0 &&
      btxt.indexOf('✓ 命中') >= 0 && btxt.indexOf('· 未轮到') >= 0 && btxt.indexOf('— 未命中') >= 0,
      btxt.slice(0, 400));
    check('E5 快照把「不适用」给到面板（Go 的三态文案，前端不自己拼）',
      btxt.indexOf('不适用') >= 0 && btxt.indexOf('工具调用数') >= 0, btxt.slice(0, 400));
    check('E6 没有退化到「无路由决策记录」空态', btxt.indexOf('无路由决策记录') < 0, '');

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
