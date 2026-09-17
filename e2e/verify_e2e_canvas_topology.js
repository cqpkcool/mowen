// 验证：E2E 浏览器测试默认模板加载后，canvas 弹窗正确打开且 API 返回 7 节点/8 边（2026-09-15 改版：
// e2e 自环收敛，移除「执行测试」与「测试结果分支」节点，新增「测试收敛」branch）。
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
    check('E2E 模板边数=8', !!(loop && loop.edges && loop.edges.length === 8));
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

    // 收敛分支（测试收敛）的路由规则应为「工具调用收敛」：any→e2e（自环）、none→end（结束）。
    // 后端 API 以 branchCond / branch_cond 暴露「已解析的条件对象」（而非 branch_cond_json 原始列）。
    // 节点顺序不唯一，故用 type+task_desc 定位「测试收敛」分支，再按 rules 验证收敛路由。
    const convBranch = (loop && loop.nodes || []).find(n => n.type === 'branch' && n.task_desc === '测试收敛');
    let convOK = false;
    if (convBranch) {
      const condRaw = convBranch.branchCond || convBranch.branch_cond;
      let cond = condRaw;
      if (typeof condRaw === 'string') {
        try { cond = JSON.parse(condRaw); } catch (e) { cond = {}; }
      }
      const rules = (cond && cond.rules) || [];
      const anyToE2E = rules.some(r => r.type === 'toolcalls' && r.when === 'any' && (() => {
        const e2e = (loop.nodes || []).find(n => n.type === 'e2e');
        return e2e && r.to === e2e.id;
      })());
      const noneToEnd = rules.some(r => r.type === 'toolcalls' && r.when === 'none' && (() => {
        const end = (loop.nodes || []).find(n => n.type === 'end');
        return end && r.to === end.id;
      })());
      convOK = anyToE2E && noneToEnd;
    }
    check('测试收敛分支按工具调用路由（any→e2e 自环 / none→end 结束）', convOK);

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
