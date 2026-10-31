// 验证：E2E 浏览器测试默认模板加载后，canvas 弹窗正确打开且 API 返回 7 节点/9 边。
// （2026-09-15 改版：e2e 自环收敛，移除「执行测试」与「测试结果分支」节点，新增「测试收敛」branch → 7/8。
//  2026-09-22 回喂口接入出厂「上下文压缩」节点：tools→compact→model，插在既有回环的线性段上 → 8/9。
//  同日拆掉 e2e 节点内循环：「测试收敛」新增 toolcalls:any→tools 边（e2e 要来的写 spec 调用交画布执行）→ 8/10。
//  2026-09-24 撤掉独立压缩节点（入口并入模型节点）：回喂那一圈少一站，tools→model 直连 → 7/9。）
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8399';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page } = await H.openApp(browser, BASE, WID);

    // 打开画布弹窗
    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForTimeout(1500);

    // 画布弹窗应出现
    const hasModal = await page.evaluate(() => !!document.querySelector('.rf-canvas-modal'));
    check('画布弹窗已打开', hasModal);

    // 通过 API 拿到精确数据
    const apiUrl = `${BASE}/api/ai/workers/${encodeURIComponent(WID)}/agentloop`;
    const loop = await page.evaluate(u => fetch(u).then(r => r.json()).then(j => j.data), apiUrl);
    console.log('  API 画布：nodes=' + (loop && loop.nodes ? loop.nodes.length : 0) +
                ' edges=' + (loop && loop.edges ? loop.edges.length : 0));

    check('E2E 模板节点数=7', !!(loop && loop.nodes && loop.nodes.length === 7));
    check('E2E 模板边数=9', !!(loop && loop.edges && loop.edges.length === 9));
    check('loop_type=e2e-test', !!(loop && loop.loop_type === 'e2e-test'));

    // 节点类型分布
    const types = {};
    if (loop && loop.nodes) {
      for (const n of loop.nodes) types[n.type] = (types[n.type] || 0) + 1;
    }
    console.log('  节点类型分布：', JSON.stringify(types));
    check('含 start/model/branch/tools/e2e/end',
      !!types.start && !!types.model && !!types.branch && !!types.tools && !!types.e2e && !!types.end);
    check('分支节点数=2（是否调用工具 + 测试收敛）', types.branch === 2);
    check('工具节点数=1（执行工具，构建回环）', types.tools === 1);
    // 真进程里读到的出厂画布也**不能**再带压缩节点（Go 侧 templates_test.go 比的是内存图，
    // 这条比的是「HTTP + 前端一整套链路把它原样吐回来」。漏撤 = 画布上有个引擎不执行的节点）。
    check('回喂口上已无独立压缩节点（入口并入模型节点）', !types.compact, JSON.stringify(types));

    // 收敛分支（测试收敛）按 e2e verdict 路由：toolcalls:any→tools（交回 e2e 要来的写 spec 调用）、
    // fail→model（真实测试跑挂 → 回握着主会话与全量工具的生成方去修）、pass/skip→end。
    // （fail 边不接回 e2e 自环：自环里没人能改产出文件，只会撞满迭代上限。
    //  注意「本轮零可测产物」**不走** fail——它是 skipped（不适用），与 pass 同归 end。
    //  同日拆掉节点内循环：e2e 节点不再自己执行工具，ask 阶段要来的工具调用必须由
    //  「测试收敛」的首条 toolcalls:any 边交给 [执行工具] 节点落盘。）
    // 后端 API 以 branchCond / branch_cond 暴露「已解析的条件对象」（而非 branch_cond_json 原始列）。
    // 节点顺序不唯一，故用 type+task_desc 定位「测试收敛」分支，再按 rules 验证收敛路由。
    const byType = t => (loop && loop.nodes || []).find(n => n.type === t);
    const convBranch = (loop && loop.nodes || []).find(n => n.type === 'branch' && n.task_desc === '测试收敛');
    let verdictTo = {};
    let convRules = [];
    if (convBranch) {
      const condRaw = convBranch.branchCond || convBranch.branch_cond;
      let cond = condRaw;
      if (typeof condRaw === 'string') {
        try { cond = JSON.parse(condRaw); } catch (e) { cond = {}; }
      }
      convRules = (cond && cond.rules) || [];
      for (const r of convRules) {
        if (r.type === 'e2e') verdictTo[r.verdict] = r.to;
      }
    }
    const e2eNode = byType('e2e'), modelNode = byType('model'), endNode = byType('end');
    const toolsNode = byType('tools');
    check('测试收敛按 verdict 路由（fail→model / pass→end / skip→end）',
      verdictTo.fail === modelNode.id && verdictTo.pass === endNode.id && verdictTo.skip === endNode.id,
      JSON.stringify(verdictTo));

    // 规则顺序 = 画布上给人看的顺序：ask 那一轮 toolcalls:any 与 e2e:fail 同时命中，
    // 两者必须与真实的选边先后一致，否则用户读到的规则和走到的边对不上。
    const anyIdx = convRules.findIndex(r => r.type === 'toolcalls' && r.when === 'any');
    const failIdx = convRules.findIndex(r => r.type === 'e2e' && r.verdict === 'fail');
    check('「测试收敛」规则列表把 e2e 要来的工具调用交给 [执行工具]，且呈现顺序先于 fail',
      anyIdx === 0 && failIdx > 0 && convRules[anyIdx].to === toolsNode.id,
      'anyIdx=' + anyIdx + ' failIdx=' + failIdx + ' rules=' + JSON.stringify(convRules.map(r => r.type + ':' + (r.when || r.verdict))));

    // 规则说了话，画布上还得真有那条边：branchCond 的 to 没有对应连线，回炉就跑不出去。
    const edges = (loop && loop.edges || []).map(e => ({ from: e.fromNode, to: e.toNode, seq: e.seq }));
    const hasEdge = (from, to) => edges.some(e => e.from === from && e.to === to);
    check('存在「测试收敛」→tools 落盘 spec 边', hasEdge(convBranch && convBranch.id, toolsNode.id));
    check('存在「测试收敛」→model 修复边（真实测试跑挂才走，零产物不走）', hasEdge(convBranch && convBranch.id, modelNode.id));
    check('不再存在「测试收敛」→e2e 自环边', !hasEdge(convBranch && convBranch.id, e2eNode.id));
    // 真正决定去哪条边的是**出边 seq**（引擎 routeNextNode 取按 seq 升序的第一条命中边）。
    // 这条断言只能在这里做：Go 侧 templates_test 读的是内存图，这里读的是「HTTP + 落库」后的真实 seq。
    const seqOf = (from, to) => { const e = edges.find(x => x.from === from && x.to === to); return e ? e.seq : -1; };
    const cb = convBranch && convBranch.id;
    check('「测试收敛」出边 seq：tools 先于 model 先于 end（选边按 seq 取首条命中）',
      seqOf(cb, toolsNode.id) >= 0 && seqOf(cb, toolsNode.id) < seqOf(cb, modelNode.id) &&
      seqOf(cb, modelNode.id) < seqOf(cb, endNode.id),
      'tools=' + seqOf(cb, toolsNode.id) + ' model=' + seqOf(cb, modelNode.id) + ' end=' + seqOf(cb, endNode.id));
    // 工具节点执行完**直连**回 model：压缩不再是回环上的一站，而是长在 model 节点入口上
    // （进模型前先看水位）。回不到 model 的话，spec 落盘这件事下一轮的生成完全读不到。
    check('tools 直连回 model（回喂口上已无压缩节点这一站，也不直连 e2e）',
      hasEdge(toolsNode.id, modelNode.id) && !hasEdge(toolsNode.id, e2eNode.id) && !types.compact,
      JSON.stringify(edges.filter(e => e.from === toolsNode.id)));

    // 截图保存
    const shotPath = `tmp/e2e-canvas-topology-${Date.now()}.png`;
    await page.screenshot({ path: shotPath, fullPage: false });
    console.log('  截图已保存：' + shotPath);

    await H.finish(results, browser);
    process.exit(results.some(r => !r.pass) ? 2 : 0);
  } catch (e) {
    console.error('FATAL:', e.message);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  }
})();
