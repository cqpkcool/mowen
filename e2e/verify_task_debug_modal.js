// 验证【任务行 🐛 debug-btn → 下游 LLM 请求详情弹窗】：
//   1) 点击后不再抛 appendChild 异常（曾因与旧 collapsibleSection 重名而静默覆盖，见 docs R-11）
//   2) 三个大区（提交配置 / 提交工具 / 提交数据·消息）默认全部收缩
//   3) 展开后可渲染出配置 pill / 工具列表 / 消息角色标签
//   4) 单条消息卡片与工具调用子项默认收缩
//   5) 弹窗为满屏窗体（rf-modal / rf-canvas-modal 规范，见 docs R-14）
//   6) 工具栏 测试/复杂/复制 三按钮可用：测试重拉、复杂切原始 JSON、复制写剪贴板
//   7) console.error = 0、pageerror = 0
//   8) 任务行不再有「📈 运行统计」入口、页面不再有 #taskStatsModal（2026-09-26 用户裁定移除）；
//      本弹窗数据源 = /round-traces?taskId= 的 nodeRuns（/run-stats 已整删，404 有断言）；
//      取的是【本任务】最新一次带 model 的 requestJson —— 链上派生任务的请求不得串台
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_task_debug_modal.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（与其它 verify_*.js 一致：WID 走 argv[2]、BASE 走环境变量）
//        MOWEN_DEBUG_TASK_ID 可指定目标任务；缺省时取任务列表首行；
//        若列表为空则自动跑一轮对话（需配合假模型）以产生任务。
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8389';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const WANT_TASK = process.env.MOWEN_DEBUG_TASK_ID || '';
const results = [];

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 准备一个可调试的任务 ────────────────────────────────
    // R6：这里不静默跳过 —— 没有任务就自己造一个，保证后续断言跑在真实数据上。
    let rows = await page.evaluate(() =>
      Array.from(document.querySelectorAll('#sessionTaskList .task-row')).map(e => e.getAttribute('data-task-id')));
    if (rows.filter(Boolean).length === 0) {
      console.log('  [info] 任务列表为空，跑一轮对话以产生任务');
      await H.runRound(page, 'debug-panel-probe', 12000);
      await page.waitForTimeout(2000);
      rows = await page.evaluate(() =>
        Array.from(document.querySelectorAll('#sessionTaskList .task-row')).map(e => e.getAttribute('data-task-id')));
    }
    const ids = rows.filter(Boolean);
    H.check(results, '存在可调试任务', ids.length > 0, 'ids=' + ids.join(','));
    if (ids.length === 0) { await H.finish(results, browser); return; }

    const pick = (WANT_TASK && ids.indexOf(WANT_TASK) >= 0) ? WANT_TASK : ids[0];
    const btn = '#sessionTaskList .task-row[data-task-id="' + pick + '"] .debug-btn';
    H.check(results, 'debug-btn 存在', (await page.locator(btn).count()) === 1, pick);

    // ── 「运行统计」入口已整删（2026-09-26 用户裁定：与节点执行明细 + 调试弹窗重叠、无用）──
    H.check(results, '📈 stats-btn 已移除',
      (await page.locator('#sessionTaskList .task-row .stats-btn').count()) === 0);
    H.check(results, '#taskStatsModal 已移除',
      (await page.locator('#taskStatsModal').count()) === 0);

    // 弹窗的数据源已迁到 /round-traces（🐛 是它现在唯一的消费者），/run-stats 整删。
    // 走 Node 侧 fetch 而不是页内 fetch：故意打的 404 会落进 console.error，
    // 把本套件「console.error = 0」那条不变量弄成假红。
    const gone = (await fetch(BASE + '/api/ai/workers/' + WID + '/tasks/' + pick + '/run-stats')).status;
    H.check(results, '/run-stats 接口已删（404）', gone === 404, 'status=' + gone);

    // 新数据源的接线：/round-traces 的 nodeRuns 必须带 taskId（后端按 run→task 回填），
    // 否则前端的「只认本任务」过滤会把一切筛掉 ⇒ 弹窗只会显示空态。
    const rtJson = await (await fetch(BASE + '/api/ai/workers/' + WID + '/round-traces?taskId=' + pick)).json();
    const rtRuns = ((rtJson && rtJson.data) || rtJson || {}).nodeRuns || [];
    const rtMine = rtRuns.filter(x => x && x.taskId === pick);
    const rtReq = rtMine.filter(x => (x.nodeType || x.node_type) === 'model' &&
      x.requestJson && x.requestJson.model).length;
    H.check(results, 'nodeRuns 带 taskId 且含带 requestJson 的 model 行',
      rtMine.length > 0 && rtReq >= 1,
      JSON.stringify({ total: rtRuns.length, tagged: rtMine.length, withReq: rtReq }));

    // 会话任务面板可能处于收起态 → 直接派发点击，避免可见性前置条件干扰断言
    await page.evaluate(sel => document.querySelector(sel).click(), btn);
    await page.waitForSelector('#taskDebugModal', { timeout: 10000 });
    await page.waitForFunction(
      () => !document.querySelector('#taskDebugModal .n8n-debug-hint'),
      { timeout: 20000 });
    await page.waitForTimeout(400);

    const txt = await page.evaluate(() => document.querySelector('#taskDebugModal').innerText);
    H.check(results, '无「加载失败」', txt.indexOf('加载失败') < 0, txt.slice(0, 100).replace(/\n/g, ' '));
    H.check(results, '无「渲染失败」', txt.indexOf('渲染失败') < 0);
    H.check(results, '无 appendChild 异常', txt.indexOf('appendChild') < 0);

    // ── 满屏窗体（R-14）：必须复用画布弹窗的 rf-modal / rf-canvas-modal 规范 ──
    // 只断言「类名挂上了」是不够的：真正要防的是样式被画布规范里的
    // `.rf-canvas-modal .modal-body{padding:0;overflow:hidden}` 反向清零，
    // 因此这里把窗体尺寸、圆角、边框、正文内边距与滚动一并锁住。
    const fsBox = await page.evaluate(() => {
      const ov = document.querySelector('#taskDebugModal');
      const box = ov.querySelector('.modal-box');
      const body = ov.querySelector('.n8n-debug-body');
      const bar = document.querySelector('.topbar').getBoundingClientRect();
      const r = box.getBoundingClientRect();
      const cs = getComputedStyle(box), bs = getComputedStyle(body);
      return {
        cls: ov.className || '',
        w: Math.round(r.width), h: Math.round(r.height),
        boxTop: Math.round(r.top), barBottom: Math.round(bar.bottom), barH: Math.round(bar.height),
        vw: window.innerWidth, vh: window.innerHeight,
        radius: cs.borderTopLeftRadius, bw: cs.borderTopWidth, shadow: cs.boxShadow,
        bodyPad: parseFloat(bs.paddingTop) || 0,
        bodyOy: bs.overflowY,
        docOverflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth
      };
    });
    const clsOk = /(^|\s)rf-modal(\s|$)/.test(fsBox.cls) && /(^|\s)rf-canvas-modal(\s|$)/.test(fsBox.cls);
    H.check(results, '满屏窗体类名齐全', clsOk, fsBox.cls);
    // 口径在 #80 换过一次：原来是「铺满视口」，而那一句在无边框壳里正好是要禁掉的东西 ——
    // 铺满整屏就把顶部那条栏（唯一的拖动区 + 三枚窗口钮）盖住了。现在的分母是「那条栏以下那一块」，
    // 两条各挡一种失效：吃不满 = 凭空留一条空隙，上沿越过栏底 = 又把它盖回去了。
    H.check(results, '窗体铺满那条栏以下那一块（且不盖住栏）',
      fsBox.w >= fsBox.vw - 2 && fsBox.h >= fsBox.vh - fsBox.barH - 2 && fsBox.boxTop >= fsBox.barBottom,
      fsBox.w + 'x' + fsBox.h + ' vs ' + fsBox.vw + 'x' + (fsBox.vh - fsBox.barH) +
      ' 上沿=' + fsBox.boxTop + ' 栏底=' + fsBox.barBottom);
    H.check(results, '窗体去圆角/去边框/去阴影',
      fsBox.radius === '0px' && fsBox.bw === '0px' && fsBox.shadow === 'none',
      fsBox.radius + ' / ' + fsBox.bw + ' / ' + fsBox.shadow);
    H.check(results, '正文内边距未被画布规范清零', fsBox.bodyPad >= 8, 'padding-top=' + fsBox.bodyPad);
    H.check(results, '正文可纵向滚动', fsBox.bodyOy === 'auto' || fsBox.bodyOy === 'scroll', 'overflow-y=' + fsBox.bodyOy);
    H.check(results, '满屏窗体无横向溢出', fsBox.docOverflowX <= 0, 'overflowX=' + fsBox.docOverflowX);

    const heads = await page.evaluate(() =>
      Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-sec-head')).map(e => e.innerText.replace(/\s+/g, ' ').trim()));
    H.check(results, '三个折叠区块已渲染', heads.length === 3, JSON.stringify(heads));

    // 默认收缩：大区 body 计算样式必须 display:none
    const bigCol = await page.evaluate(() => {
      const secs = document.querySelectorAll('#taskDebugModal .n8n-debug-sec-collapsible');
      let ok = 0;
      secs.forEach(s => {
        const b = s.querySelector('.n8n-debug-sec-body');
        if (b && getComputedStyle(b).display === 'none') ok++;
      });
      return { total: secs.length, collapsed: ok };
    });
    H.check(results, '大区默认收缩', bigCol.total === 3 && bigCol.collapsed === 3, JSON.stringify(bigCol));

    const msgCol = await page.evaluate(() => {
      const cards = document.querySelectorAll('#taskDebugModal .n8n-debug-msg');
      let ok = 0;
      cards.forEach(c => {
        const b = c.querySelector('.n8n-debug-msg-body');
        if (b && getComputedStyle(b).display === 'none') ok++;
      });
      return { total: cards.length, collapsed: ok };
    });
    H.check(results, '消息卡片默认收缩', msgCol.total > 0 && msgCol.total === msgCol.collapsed, JSON.stringify(msgCol));

    // 展开配置区 → pill
    await page.evaluate(() => document.querySelectorAll('#taskDebugModal .n8n-debug-sec-head')[0].click());
    await page.waitForTimeout(200);
    const pills = await page.evaluate(() => document.querySelectorAll('#taskDebugModal .n8n-debug-pill').length);
    H.check(results, '展开配置区渲染出 pill', pills >= 4, 'pills=' + pills);

    // 展开工具区 → 工具条目
    await page.evaluate(() => document.querySelectorAll('#taskDebugModal .n8n-debug-sec-head')[1].click());
    await page.waitForTimeout(200);
    const tools = await page.evaluate(() => document.querySelectorAll('#taskDebugModal .n8n-debug-tool-name').length);
    H.check(results, '展开工具区渲染出工具列表', tools > 0, 'tools=' + tools);

    // 展开消息区 → 角色标签
    await page.evaluate(() => document.querySelectorAll('#taskDebugModal .n8n-debug-sec-head')[2].click());
    await page.waitForTimeout(200);
    const roles = await page.evaluate(() =>
      Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-role')).map(e => e.innerText));
    H.check(results, '展开消息区渲染出角色标签', roles.length > 0, JSON.stringify(roles));

    // 展开单条消息
    await page.evaluate(() => document.querySelector('#taskDebugModal .n8n-debug-msg-head').click());
    await page.waitForTimeout(200);
    const msgLen = await page.evaluate(() => {
      const b = document.querySelector('#taskDebugModal .n8n-debug-msg-body');
      return b && getComputedStyle(b).display !== 'none' ? b.innerText.length : 0;
    });
    H.check(results, '单条消息可展开且非空', msgLen > 0, 'len=' + msgLen);

    // ── 工具栏按钮（R-15）：测试 / 复杂 / 复制 ────────────────
    // 先授权剪贴板，供「复制」断言可读回内容
    try { await page.context().grantPermissions(['clipboard-read-write'], { origin: new URL(BASE).origin }); } catch (e) {}

    const btns = await page.evaluate(() =>
      Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn'))
        .map(b => (b.innerText || '').trim()));
    H.check(results, '工具栏含 测试/复杂/复制 三按钮',
      btns.length === 3 && btns.indexOf('测试') >= 0 && btns.indexOf('复杂') >= 0 && btns.indexOf('复制') >= 0,
      JSON.stringify(btns));

    // 测试：重新清空并拉取 —— 点击后先出现「加载中…」，再渲染回正常视图
    await page.evaluate(() =>
      document.querySelector('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn').click());
    await page.waitForFunction(() => !!document.querySelector('#taskDebugModal .n8n-debug-hint'), { timeout: 5000 }).catch(() => {});
    await page.waitForFunction(() => !document.querySelector('#taskDebugModal .n8n-debug-hint'), { timeout: 20000 });
    await page.waitForTimeout(200);
    const afterTest = await page.evaluate(() => document.querySelector('#taskDebugModal').innerText);
    H.check(results, '测试按钮重拉后无「加载失败」', afterTest.indexOf('加载失败') < 0, afterTest.slice(0, 80).replace(/\n/g, ' '));
    H.check(results, '测试按钮重拉后仍渲染大区',
      (await page.evaluate(() => document.querySelectorAll('#taskDebugModal .n8n-debug-sec-collapsible').length)) === 3);

    // 复杂：切换到原始 JSON 完整视图（按钮文案变「简洁」、加 .active、出现 .n8n-debug-raw）
    await page.evaluate(() => {
      const b = Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn'))
        .find(x => (x.innerText || '').trim() === '复杂');
      b && b.click();
    });
    await page.waitForTimeout(200);
    const rawOn = await page.evaluate(() => {
      const b = Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn'))
        .find(x => (x.innerText || '').trim() === '简洁');
      const pre = document.querySelector('#taskDebugModal .n8n-debug-raw');
      return { active: !!(b && b.classList.contains('active')), text: b ? (b.innerText || '').trim() : '', hasRaw: !!pre, rawLen: pre ? pre.textContent.length : 0 };
    });
    H.check(results, '复杂按钮切到原始 JSON 视图', rawOn.hasRaw && rawOn.active && rawOn.text === '简洁', JSON.stringify(rawOn));

    // 切回简洁
    await page.evaluate(() => {
      const b = Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn'))
        .find(x => (x.innerText || '').trim() === '简洁');
      b && b.click();
    });
    await page.waitForTimeout(200);
    const backSimple = await page.evaluate(() => {
      const b = Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn'))
        .find(x => (x.innerText || '').trim() === '复杂');
      return { active: b ? b.classList.contains('active') : false, hasRaw: !!document.querySelector('#taskDebugModal .n8n-debug-raw') };
    });
    H.check(results, '复杂按钮可切回简洁视图', !backSimple.active && !backSimple.hasRaw, JSON.stringify(backSimple));

    // 复制：输出格式 JSON 写入剪贴板（复用全局 copyTextWithHint）。
    //  headless 下真实剪贴板权限不可靠，故点击前 hook navigator.clipboard.writeText 捕获实参，
    //  再 JSON.parse 校验内容，避免依赖 readText 权限。
    const captured = await page.evaluate(() => new Promise(resolve => {
      let got = null;
      try {
        Object.defineProperty(navigator, 'clipboard', {
          configurable: true,
          value: { writeText: (t) => { got = t; return Promise.resolve(); } }
        });
      } catch (e) {}
      const b = Array.from(document.querySelectorAll('#taskDebugModal .n8n-debug-toolbar .n8n-debug-btn'))
        .find(x => (x.innerText || '').trim() === '复制');
      b && b.click();
      setTimeout(() => resolve(got), 400);
    }));
    let clipObj = null; try { clipObj = JSON.parse(captured || ''); } catch (e) {}
    H.check(results, '复制按钮写入剪贴板的是合法 JSON', !!clipObj, 'clipLen=' + (captured ? captured.length : 0));
    H.check(results, '复制的 JSON 含 model 字段', !!(clipObj && clipObj.model), (captured || '').slice(0, 60).replace(/\n/g, ' '));

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
