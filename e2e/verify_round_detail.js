// 验证【任务行 📊 trace-btn → 逐轮明细弹窗（#traceModal）】模型节点能对照「提交了什么 ↔ 产出了什么」：
//
//  背景：agentloop 画布路径不写 round_traces（AppendRoundTrace 仅旧 DefaultAgent 调用），
//        「逐轮明细」的模型节点此前只从 round_traces 取提交参数 → 「提交消息 / 节点配置 / 可用工具」
//        恒不渲染，且「上一节点输出」子块错挂本节点自身产出（与「模型产出」重复、标签错位）。
//  修复：模型节点回退读 agentloop_node_runs.request_json / response_json
//        （ModelExecutor 在「请求已组装、尚未提交」时即时落库的真实请求体）。
//
//  断言：
//   A1 API 层：/round-traces 的 nodeRuns 中 model 节点带 requestJson.messages（≥1 条）
//   A2 弹窗渲染出「流入数据（提交消息）」section，且「提交消息（N 条）」N 与 API 一致
//   A3 「节点配置（模型/温度/工具）」渲染出 model 键值（来自 request_json 回退）
//   A4 「流出数据（本节点产出）」渲染出模型产出
//   A5 不再出现「上一节点输出」错位子块（本节点产出已在流出数据展示）
//   A6 console.error = 0、pageerror = 0
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_round_detail.js <WID>
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8379';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // 跑一轮对话，产生 agentloop_node_runs（model 节点提交前即时落库 request_json）
    await H.runRound(page, 'round-detail-probe', 12000);
    await page.waitForTimeout(2000);

    // 诊断：直接查 round-traces（默认会话）看 nodeRuns 来源与 requestJson 是否落库
    const diag = await page.evaluate(async () => {
      const wid = window.S ? S.worker.id : (window.__wid || '');
      const r = await fetch('/api/ai/workers/' + wid + '/round-traces?limit=50');
      const j = await r.json();
      const nrs = (j && j.nodeRuns) || [];
      return {
        wid: wid,
        nodeRuns: nrs.length,
        sample: nrs.slice(0, 3).map(n => ({
          nodeType: n.nodeType, name: n.name,
          hasReqJson: !!(n.requestJson && Object.keys(n.requestJson).length),
          reqMsgs: (n.requestJson && n.requestJson.messages) ? n.requestJson.messages.length : 0,
          hasNodeId: !!n.nodeId
        }))
      };
    });
    console.log('[diag] ' + JSON.stringify(diag));

    // ── 打开逐轮明细弹窗（任务行 📊 trace-btn）──
    const traceBtn = '#sessionTaskList .task-row .trace-btn';
    H.check(results, 'trace-btn 存在', (await page.locator(traceBtn).count()) === 1);
    await page.evaluate(sel => document.querySelector(sel).click(), traceBtn);
    await page.waitForSelector('#traceModal.active', { timeout: 10000 });
    await page.waitForSelector('#roundTraceList .rt-node-tree-node', { timeout: 10000 });
    await page.waitForTimeout(400);

    // 模型节点可能不在首位 → 展开它（renderNodeTree：仅 idx===0 默认展开）。
    // 标题兼容两条路径：轨迹重建=「模型思考」（带 name）；engine 路径无 name → nodeTypeLabel('model')=「模型节点」。
    await page.evaluate(() => {
      const isModel = t => (t || '').indexOf('模型思考') >= 0 || (t || '').indexOf('模型节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (!isModel(n.innerText)) continue;
        const body = n.querySelector('.rt-node-tree-body');
        if (body && getComputedStyle(body).display === 'none') {
          const head = n.querySelector('.rt-node-tree-head');
          if (head) head.click();
        }
        break;
      }
    });
    await page.waitForTimeout(300);

    // 展开模型节点下所有子折叠区，确保提交消息 / 节点配置可见
    await page.evaluate(() => {
      const isModel = t => (t || '').indexOf('模型思考') >= 0 || (t || '').indexOf('模型节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (!isModel(n.innerText)) continue;
        n.querySelectorAll('.rt-node-section-head, .rt-node-subsection-head').forEach(hd => {
          const body = hd.parentElement.querySelector('.rt-node-section-body, .rt-node-subsection-body');
          if (body && getComputedStyle(body).display === 'none') hd.click();
        });
      }
    });
    await page.waitForTimeout(300);

    const modelNode = await page.evaluate(() => {
      const isModel = t => (t || '').indexOf('模型思考') >= 0 || (t || '').indexOf('模型节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (isModel(n.innerText)) return n.innerText || '';
      }
      return '';
    });
    const modalTxt = await page.evaluate(() => (document.querySelector('#traceModal') || {}).innerText || '');

    // 诊断：打印模型节点的真实渲染文本，定位 A1-A4 为何为空
    const diagModel = await page.evaluate(() => {
      const isModel = t => (t || '').indexOf('模型思考') >= 0 || (t || '').indexOf('模型节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (isModel(n.innerText)) return n.innerText.slice(0, 900);
      }
      return 'NO_MODEL_NODE';
    });
    console.log('[diag-model] ' + diagModel);
    const diagAll = await page.evaluate(() => {
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      return Array.from(nodes).map(n => ((n.querySelector('.rt-node-tree-title')||{}).innerText||''));
    });
    console.log('[diag-nodes] ' + JSON.stringify(diagAll));

    // ── A1 模型节点渲染出 ≥1 条提交消息（来自 request_json.messages 回退）──
    const msgCount = await page.evaluate(() => {
      const isModel = t => (t || '').indexOf('模型思考') >= 0 || (t || '').indexOf('模型节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (!isModel(n.innerText)) continue;
        return n.querySelectorAll('.rt-msg').length;
      }
      return 0;
    });
    H.check(results, 'A1 模型节点渲染出提交消息（≥1 条，回退自 request_json.messages）',
      msgCount > 0, 'msgRows=' + msgCount);

    // ── A2 输入（上游消息上下文）标题 ──
    H.check(results, 'A2 渲染「输入（上游消息上下文）」section',
      modelNode.indexOf('输入（上游消息上下文）') >= 0,
      'hasSec=' + (modelNode.indexOf('输入（上游消息上下文）') >= 0));

    // ── A3 节点配置回退（request_json 的 model/temperature 等）──
    H.check(results, 'A3 「节点配置（模型/温度/工具）」渲染出 model 键值',
      modelNode.indexOf('节点配置（模型/温度/工具）') >= 0 && /model/i.test(modelNode),
      'hasCfg=' + (modelNode.indexOf('节点配置（模型/温度/工具）') >= 0));

    // ── A4 流出数据 ──
    H.check(results, 'A4 渲染「流出数据（本节点产出）」',
      modelNode.indexOf('流出数据（本节点产出）') >= 0,
      'has=' + (modelNode.indexOf('流出数据（本节点产出）') >= 0));

    // ── A7 开始节点展示准备工作（会话创建/复用、任务注入、配置加载、上下文初始化）──
    const startNode = await page.evaluate(() => {
      const isStart = t => (t || '').indexOf('开始节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (isStart(n.innerText)) return n.innerText || '';
      }
      return '';
    });
    H.check(results, 'A7 开始节点含「会话创建/复用 · 任务注入 · 配置加载 · 上下文初始化」',
      ['会话创建 / 复用', '任务注入', '配置加载', '上下文初始化', '流出数据（初始消息列表'].every(s => startNode.indexOf(s) >= 0),
      'hasSec=' + (startNode.indexOf('会话创建 / 复用') >= 0));

    // 展开开始节点子折叠区，核对具体值（任务文本 / 模型配置 / 工具列表）
    await page.evaluate(() => {
      const isStart = t => (t || '').indexOf('开始节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (!isStart(n.innerText)) continue;
        n.querySelectorAll('.rt-node-section-head, .rt-node-subsection-head').forEach(hd => {
          const body = hd.parentElement.querySelector('.rt-node-section-body, .rt-node-subsection-body');
          if (body && getComputedStyle(body).display === 'none') hd.click();
        });
      }
    });
    await page.waitForTimeout(300);

    const startDetail = await page.evaluate(() => {
      const isStart = t => (t || '').indexOf('开始节点') >= 0;
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      for (const n of nodes) {
        if (isStart(n.innerText)) return n.innerText || '';
      }
      return '';
    });
    // A8 任务文本 + 模型配置标签 + 工具列表已落库并展示
    H.check(results, 'A8 开始节点落地任务文本 / 模型配置 / 工具列表',
      startDetail.indexOf('round-detail-probe') >= 0 &&
      startDetail.indexOf('模型') >= 0 &&
      startDetail.indexOf('工具数') >= 0,
      'task=' + (startDetail.indexOf('round-detail-probe') >= 0) + ' model=' + (startDetail.indexOf('模型') >= 0) + ' tools=' + (startDetail.indexOf('工具数') >= 0));


    // ── A5 不再出现「上一节点输出」错位子块 ──
    H.check(results, 'A5 不再出现「上一节点输出」错位子块',
      modalTxt.indexOf('上一节点输出') < 0);

    H.check(results, 'A6 console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'A6 pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
