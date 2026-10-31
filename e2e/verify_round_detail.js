// 验证【任务行 📊 trace-btn → 节点执行明细弹窗（#traceModal）】模型节点能对照「提交了什么 ↔ 产出了什么」：
//
//  背景（2026-10-07 更正这一段的口径）：画布路径**也写** round_traces——画布模型节点走的仍是
//        loopSessionState，recordRoundTrace 与落 request_json 的 onModelSubmit 两条都写。
//        真正的问题是这两份记的不是同一件事：rt.submitted_messages 存 s.messages（会话内存历史），
//        request_json 存组装完真发出去那份；而两份列表之间没有共享键，前端只能按数组序配，
//        一条中断留下的 status=running 节点就会把整条尾巴推歪一轮。
//  修复：① 游标只被 status==='done' 的模型节点推进；②「提交消息」只认 request_json（rt 退回作兜底）。
//
//  断言：
//   A1 API 层：/round-traces 的 nodeRuns 中 model 节点带 requestJson.messages（≥1 条）
//   A2 弹窗渲染出「流入数据（提交消息）」section，且「提交消息（N 条）」N 与 API 一致
//   A3 「节点配置（模型/温度/工具）」渲染出 model 键值（来自 request_json 回退）
//   A4 「流出数据（本节点产出）」渲染出模型产出
//   A5 不再出现「上一节点输出」错位子块（本节点产出已在流出数据展示）
//   A6 console.error = 0、pageerror = 0
//   A9 逐模型节点核对：渲染的「提交消息」条数 == 该节点 request_json.messages 条数（rt 优先的旧写法会红）
//   A10 合成夹具（done / running / done + 两条 trace）：running 节点不占游标，第三个节点仍配到第二条 trace
//   A11 合成夹具（两份刻意不同名的 rt vs request_json）：渲染只认 request_json 那份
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
    // 注意信封：handler 统一包 {ok,data:{nodeRuns,roundTraces}}，面板走 api() 会拆 data，
    // 这里裸 fetch 必须自己拆，否则诊断恒报 nodeRuns=0（A9 第一次就是这么假的）。
    const diag = await page.evaluate(async () => {
      const wid = window.S ? S.worker.id : (window.__wid || '');
      const r = await fetch('/api/ai/workers/' + wid + '/round-traces?limit=50');
      const w = await r.json();
      const j = (w && w.data) || w || {};
      const nrs = j.nodeRuns || [];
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

    // ── 打开节点执行明细弹窗（任务行 📊 trace-btn）──
    const traceBtn = '#sessionTaskList .task-row .trace-btn';
    H.check(results, 'trace-btn 存在', (await page.locator(traceBtn).count()) === 1);
    await page.evaluate(sel => document.querySelector(sel).click(), traceBtn);
    // 2026-10-13 起这张是 .modal.region 覆盖区，开合看 hidden 属性，不再挂 .active 类。
    await page.waitForSelector('#traceModal:not([hidden])', { timeout: 10000 });
    await page.waitForSelector('#roundTraceList .rt-node-tree-node', { timeout: 10000 });
    await page.waitForTimeout(400);

    // 模型节点可能不在首位 → 展开它（renderNodeTree：仅 idx===0 默认展开）。
    // ⚠ 选择器只认**标题**，不认整格 innerText：开始节点的 ⑤ 小节标题是
    //   「流出数据（初始消息列表 → 流向模型节点）」，含「模型节点」四字，
    //   拿 innerText 子串匹配会永远选中第一个节点=开始节点，A1~A4 于是一致恒红
    //   （本机基线 HEAD 也红，已核对失败集合逐字相同）。
    // 标题两条路径：轨迹重建=「模型思考」；engine 路径无 name → nodeTypeLabel('model')=「模型节点」。
    const MODEL_TITLE_JS = `
      const titleOf = n => ((n.querySelector('.rt-node-tree-title') || {}).innerText || '').trim();
      const isModel = n => titleOf(n) === '模型思考' || titleOf(n) === '模型节点';
      const pick = () => Array.from(document.querySelectorAll('#roundTraceList .rt-node-tree-node')).find(isModel);`;

    await page.evaluate(`(() => {${MODEL_TITLE_JS}
      const n = pick();
      if (!n) return;
      const body = n.querySelector('.rt-node-tree-body');
      if (body && getComputedStyle(body).display === 'none') {
        const head = n.querySelector('.rt-node-tree-head');
        if (head) head.click();
      }
    })()`);
    await page.waitForTimeout(300);

    // 展开模型节点下所有子折叠区，确保提交消息 / 节点配置可见
    await page.evaluate(`(() => {${MODEL_TITLE_JS}
      const n = pick();
      if (!n) return;
      n.querySelectorAll('.rt-node-section-head, .rt-node-subsection-head').forEach(hd => {
        const body = hd.parentElement.querySelector('.rt-node-section-body, .rt-node-subsection-body');
        if (body && getComputedStyle(body).display === 'none') hd.click();
      });
    })()`);
    await page.waitForTimeout(300);

    const modelNode = await page.evaluate(`(() => {${MODEL_TITLE_JS}
      const n = pick();
      return n ? (n.innerText || '') : '';
    })()`);
    const modalTxt = await page.evaluate(() => (document.querySelector('#traceModal') || {}).innerText || '');

    // 诊断：打印模型节点的真实渲染文本，定位 A1-A4 为何为空
    const diagModel = await page.evaluate(`(() => {${MODEL_TITLE_JS}
      const n = pick();
      return n ? (n.innerText || '').slice(0, 900) : 'NO_MODEL_NODE';
    })()`);
    console.log('[diag-model] ' + diagModel);
    const diagAll = await page.evaluate(() => {
      const nodes = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      return Array.from(nodes).map(n => ((n.querySelector('.rt-node-tree-title')||{}).innerText||''));
    });
    console.log('[diag-nodes] ' + JSON.stringify(diagAll));

    // ── A12 换成覆盖区形状之后，长明细必须仍然**用户自己**滚得动 ──
    // 旧那版 .fullscreen-modal 的正文自己滚（05 那条 overflow:auto），换进 .modal.region 之后
    // 这一族的 body 改成 overflow:hidden、滚动改由正文里的 .mowen-content 接。两种写法都能看全，
    // 但接错了就是静默裁切：DOM 每行都在、innerText 照样读得到，屏幕上最后一行永远滚不出来。
    // ⚠ 这里第一次写成了「JS 把 scrollTop 写到底再量」——变异验证当场放过：overflow:hidden 的容器
    //   **用脚本写 scrollTop 照样会动**，那条尺子量的是「能不能被脚本滚」，不是「用户滚得动吗」。
    //   所以位移只许由一次真滚轮提供：滚轮没动 = 红。判显形仍按那把尺子（量矩形 + elementFromPoint 回问）。
    const wheelTarget = await page.evaluate(() => {
      const box = document.querySelector('#traceModal .modal-box');
      const body = document.querySelector('#traceModal .modal-body');
      const sc = document.querySelector('#traceModal .mowen-content');
      const rows = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
      const last = rows[rows.length - 1];
      if (!box || !body || !sc || !last) return null;
      sc.scrollTop = 0;
      const b = box.getBoundingClientRect();
      return {
        rows: rows.length,
        resetTop: sc.scrollTop,
        scOverflowY: getComputedStyle(sc).overflowY,
        bodyOverflowY: getComputedStyle(body).overflowY,
        scrollable: sc.scrollHeight > sc.clientHeight + 1,
        x: Math.round(b.left + b.width / 2),
        y: Math.round(b.bottom - 40)
      };
    });
    if (wheelTarget) {
      await page.mouse.move(wheelTarget.x, wheelTarget.y);
      await page.mouse.wheel(0, 6000);
      await page.waitForTimeout(200);
    }
    const lastRowSeen = await page.evaluate(() => {
      const box = document.querySelector('#traceModal .modal-box');
      const sc = document.querySelector('#traceModal .mowen-content');
      const last = document.querySelectorAll('#roundTraceList .rt-node-tree-node')[
        document.querySelectorAll('#roundTraceList .rt-node-tree-node').length - 1];
      if (!box || !sc || !last) return null;
      const r = last.getBoundingClientRect(), b = box.getBoundingClientRect();
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return {
        movedByWheel: sc.scrollTop > 0,
        atBottom: sc.scrollTop + sc.clientHeight >= sc.scrollHeight - 1,
        insideBox: r.top >= b.top - 1 && r.bottom <= b.bottom + 1,
        hitInsideModal: !!hit && !!hit.closest && !!hit.closest('#traceModal'),
        hitInLastRow: !!hit && last.contains(hit)
      };
    });
    H.check(results, 'A12 一次真滚轮能把明细滚到底，最后一行显形在卡片内（滚动归 .mowen-content、body 不参与）',
      !!wheelTarget && !!lastRowSeen
      && wheelTarget.rows > 0 && wheelTarget.scrollable
      && wheelTarget.scOverflowY !== 'hidden' && wheelTarget.bodyOverflowY === 'hidden'
      && lastRowSeen.movedByWheel && lastRowSeen.atBottom
      && lastRowSeen.insideBox && lastRowSeen.hitInsideModal && lastRowSeen.hitInLastRow,
      JSON.stringify({ before: wheelTarget, after: lastRowSeen }));

    // ── A1 模型节点渲染出 ≥1 条提交消息（来自 request_json.messages 回退）──
    const msgCount = await page.evaluate(`(() => {${MODEL_TITLE_JS}
      const n = pick();
      return n ? n.querySelectorAll('.rt-msg').length : 0;
    })()`);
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

    // ── A9「提交消息」这一格必须等于 request_json 那份（2026-10-07 修正的取数优先序）──
    // 为什么要单钉这一条：round_traces.submitted_messages 记的是会话内存里的历史（s.messages），
    // 不是组装完真发出去那份——实测同一轮差 1~2 条、压缩那几轮 rt 反而多 10~22 条。
    // 旧代码让 rt 优先，于是面板可以安静地显示一份从没发出去的请求；现在逐节点核对渲染条数。
    const pairData = await page.evaluate(async () => {
      // 必须复用弹窗自己那次请求的 URL：handler 按 sessionId/taskId 过滤，
      // 只带 limit 的裸查会返回空 nodeRuns（实测本套件第一次就这样红）。
      // 从 performance 里取最近一条 /round-traces，等价于「面板渲染时读的那一份」。
      const hits = performance.getEntriesByType('resource')
        .map(e => e.name).filter(n => n.indexOf('/round-traces') >= 0);
      if (!hits.length) return { rows: [], rtCount: -1, url: '' };
      const r = await fetch(hits[hits.length - 1]);
      const w = await r.json();
      const j = (w && w.data) || w || {};
      const nrs = j.nodeRuns || [];
      const models = nrs.filter(n => (n.nodeType || n.node_type) === 'model' && n.status !== 'pending');
      const rows = models.map(n => {
        const rq = n.requestJson || n.request_json || {};
        const reqN = Array.isArray(rq.messages) ? rq.messages.length : 0;
        const dom = document.querySelector('#roundTraceList .rt-node-tree-node[data-nrid="' + n.id + '"]');
        return { id: n.id, reqN: reqN, domN: dom ? dom.querySelectorAll('.rt-msg').length : -1 };
      });
      return { rows: rows, rtCount: ((j && j.roundTraces) || []).length, url: hits[hits.length - 1] };
    });
    const comparable = pairData.rows.filter(r => r.reqN > 0 && r.domN >= 0);
    const mismatched = comparable.filter(r => r.domN !== r.reqN);
    H.check(results, 'A9 每个模型节点渲染的「提交消息」条数 == 该节点 request_json.messages 条数',
      comparable.length > 0 && mismatched.length === 0,
      '可比格=' + comparable.length + ' 不符=' + mismatched.length +
      ' 样本=' + JSON.stringify((mismatched.length ? mismatched : comparable).slice(0, 3)) +
      ' roundTraces=' + pairData.rtCount + ' url=' + pairData.url);

    // ── A11「提交消息」这一格取的是 request_json 那份，不是 round_traces 那份（合成夹具）──
    // A9 在这台机器上量不到差异：假模型只回 2 条消息，rt 与 request_json 恰好同形同数，
    // 条数比对对「优先序」完全失明。这里让两份内容刻意不同名，谁被渲染出来一眼可判。
    // 旧优先序（rt 优先）会把 TRACE-* 显示成「本次提交了什么」——那是一份没发出去的请求。
    const precedence = await page.evaluate(() => {
      const mk = (id, round, req) => ({
        id: id, nodeType: 'model', status: 'done', round: round,
        startedAt: 1, endedAt: 2, requestJson: req, responseJson: { content: 'x' }
      });
      const nodeRuns = [
        mk('pre-1', 1, { messages: [{ role: 'system', content: 'REQ-A-SYS' }, { role: 'user', content: 'REQ-A-USER' }] }),
        mk('pre-2', 2, { messages: [{ role: 'system', content: 'REQ-B-SYS' }, { role: 'user', content: 'REQ-B-USER' }, { role: 'tool', content: 'REQ-B-TOOL' }] })
      ];
      const roundTraces = [
        { submittedMessages: [{ role: 'user', content: 'TRACE-A-ONLY' }] },
        { submittedMessages: [{ role: 'user', content: 'TRACE-B-1' }, { role: 'user', content: 'TRACE-B-2' }, { role: 'user', content: 'TRACE-B-3' }, { role: 'user', content: 'TRACE-B-4' }] }
      ];
      renderRoundTraces(roundTraces, nodeRuns);
      const read = id => {
        const n = document.querySelector('#roundTraceList .rt-node-tree-node[data-nrid="' + id + '"]');
        return n ? { rows: n.querySelectorAll('.rt-msg').length,
                     texts: Array.from(n.querySelectorAll('.rt-msg-content')).map(e => e.textContent) }
                  : { rows: -1, texts: [] };
      };
      return { one: read('pre-1'), two: read('pre-2') };
    });
    H.check(results, 'A11 提交消息取自 request_json（rt 那份 1/4 条不得出现）',
      precedence.one.rows === 2 && precedence.one.texts.join('|').indexOf('REQ-A') >= 0 &&
      precedence.one.texts.join('|').indexOf('TRACE') < 0 &&
      precedence.two.rows === 3 && precedence.two.texts.join('|').indexOf('REQ-B-TOOL') >= 0 &&
      precedence.two.texts.join('|').indexOf('TRACE') < 0,
      'pre-1=' + JSON.stringify(precedence.one) + ' pre-2=' + JSON.stringify(precedence.two));


    // ── A10 没有 trace 的模型节点不许占游标（合成夹具，真库里造不出确定性的中断）──
    // 病灶形状：一次中断在 agentloop_node_runs 里留下一条 status=running、request_json 为空的模型节点。
    // trace 行只在模型返回后落库，所以它没有 trace 可配；旧代码仍让它推进游标，
    // 于是**它后面每一个**模型节点都往后错一位（实测 114 节点 / 112 条 trace 的会话里只有前 82 位对得上）。
    // 夹具：① done（有 trace）② running（没 trace）③ done（有 trace，但故意不给 request_json，
    // 逼它走 rt 兜底）——配对正确时 ③ 拿到第二条 trace 的 2 条消息；游标被 ② 吃掉时 ③ 拿不到 trace，
    // 那一格退化成「无提交消息记录」。
    const synth = await page.evaluate(() => {
      const mk = (st, round, req) => ({
        id: 'syn-' + round, nodeType: 'model', status: st, round: round,
        startedAt: 1, endedAt: 2, requestJson: req || {}, responseJson: { content: 'x' }
      });
      const nodeRuns = [mk('done', 1, { messages: [{ role: 'user', content: 'REQ-1' }] }),
                        mk('running', 2, null),
                        mk('done', 3, {})];
      const roundTraces = [
        { submittedMessages: [{ role: 'user', content: 'TRACE-A' }] },
        { submittedMessages: [{ role: 'user', content: 'TRACE-B' }, { role: 'assistant', content: 'TRACE-B2' }] }
      ];
      renderRoundTraces(roundTraces, nodeRuns);
      const third = document.querySelector('#roundTraceList .rt-node-tree-node[data-nrid="syn-3"]');
      return {
        thirdText: third ? third.innerText : 'NO_THIRD_NODE',
        thirdMsgs: third ? Array.from(third.querySelectorAll('.rt-msg-content')).map(e => e.textContent) : []
      };
    });
    H.check(results, 'A10 running 节点不占游标：第三个模型节点仍配到第二条 trace（2 条、含 TRACE-B）',
      synth.thirdMsgs.length === 2 && synth.thirdMsgs[0].indexOf('TRACE-B') >= 0,
      'thirdMsgs=' + JSON.stringify(synth.thirdMsgs) +
      ' 那一格文本=' + JSON.stringify((synth.thirdText || '').slice(0, 120)));

    await page.reload({ waitUntil: 'domcontentloaded' });

    H.check(results, 'A6 console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'A6 pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
