// 验证：E2E 测试节点（e2e）的「能力」Tab 与默认工具白名单勾选。
//
// 守护的硬指标（对应需求：测试节点可对工具单独筛选配置，且默认选中测试节点应使用工具）：
//   ① 打开 e2e 节点编辑弹窗时，「能力」Tab 可见；
//   ② 能力 Tab 的工具清单里，E2E 默认工具（browser_* / 文件 / 命令 / 搜索 / 计划）默认勾选；
//   ③ 工具清单里，凡勾选的必然是 E2E 默认工具、凡 E2E 默认工具（且已注册）必然勾选
//      —— 即节点以 selected 白名单语义生效，而非把 worker 全量工具塞给测试模型。
//
// 注意：本套件依赖系统 Chrome + Playwright，必须在真实 Git Bash 下跑：
//   bash e2e/run_e2e_node_capability.sh
// （本仓库的 e2e 红线 R1/R3/R11 由 lib/harness.sh 统一处理。）
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8391';
const WID = process.argv[2];

// 与后端 loop/dao/templates.go 的 E2EDefaultToolNames、前端 agentloop.js 的 AL_E2E_DEFAULT_TOOLS 保持一致。
const E2E_DEFAULT_TOOLS = [
  'browser_navigate', 'browser_snapshot', 'browser_exec', 'browser_click',
  'browser_type', 'browser_press', 'browser_scroll', 'browser_extract',
  'browser_screenshot', 'browser_close', 'browser_evaluate', 'browser_back',
  'browser_forward', 'browser_wait_for', 'browser_cookies_get', 'browser_cookies_set',
  'browser_import_cookies', 'browser_upload', 'browser_drag_files',
  'browser_list_downloads', 'browser_new_tab', 'browser_list_tabs', 'browser_switch_tab',
  'read_file', 'write_file', 'list_dir', 'create_dirs', 'create_files',
  'run_terminal_cmd', 'grep', 'search_replace', 'todo_write'
];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

(async () => {
  let browser = null;
  let rc = 0;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();

    // ① 打开 worker 应用 → 点开 Agent Loop 画布入口。
    const a = await H.openApp(browser, BASE, WID);

    const openBtn = await a.page.$('#btnOpenAgentLoopChatHead');
    check('聊天头部存在「Agent Loop 画布」入口', !!openBtn);
    if (openBtn) { await openBtn.click(); }

    // 等待画布渲染出 e2e 节点。
    await a.page.waitForSelector('.rf-cnode.rf-e2e', { timeout: 15000 });
    check('画布中存在 e2e 测试节点', true);

    // ② 打开 e2e 节点的编辑弹窗。
    // 编辑入口有两个：① 选中节点后侧栏出现 [data-cv="edit-node"]；② 双击节点本体。
    // 侧栏按钮仅在「节点被选中」时才渲染，故先点选节点，找不到再退化为双击。
    const nid = await a.page.getAttribute('.rf-cnode.rf-e2e', 'data-nid');
    const editSel = '.rf-cv-side [data-cv="edit-node"][data-nid="' + nid + '"]';
    let editBtn = await a.page.$(editSel);
    let via = '侧栏「编辑」按钮';
    // 点卡片必须挑图标之外的那一圈（(48,8)：盒内、图标之上、端口之外）。e2e 在
    // AL_COMPACT_TYPES 里 ⇒ 它的图标带 rf-cicon-cfg，而新形状下 34×34 的图标正好落在 96×80
    // 卡片的正中 —— 按正中点会把「选中」直接变成「打开配置弹窗」，紧接着去点压在遮罩下的
    // 侧栏「编辑」必然超时（node_modal_foot 同一处，两处同因）。
    if (!editBtn) {
      await a.page.click('.rf-cnode.rf-e2e', { position: { x: 48, y: 8 } });
      await a.page.waitForTimeout(400);
      editBtn = await a.page.$(editSel);
    }
    if (!editBtn) via = '双击节点本体';
    check('e2e 节点存在编辑入口', true, via);
    if (editBtn) await editBtn.click();
    else await a.page.dblclick('.rf-cnode.rf-e2e');

    await a.page.waitForSelector('.wm-cat-item[data-cat="capability"]', { timeout: 15000 });
    check('节点编辑弹窗包含「能力」分类', true);

    // 切到「能力」分类（验证其可见且可激活）。
    await a.page.click('.wm-cat-item[data-cat="capability"]');
    const capActive = await a.page.evaluate(() => {
      const cat = document.querySelector('.wm-cat-item[data-cat="capability"]');
      const panel = document.querySelector('.wm-pane[data-panel="capability"]');
      const catVisible = cat && !cat.classList.contains('hidden');
      const panelActive = panel && panel.classList.contains('active');
      return catVisible && panelActive;
    });
    check('「能力」分类可见且可激活', capActive);

    // ③ 等待工具清单异步渲染（alLoadTools 拉取工具注册表后再渲染复选框）。
    await a.page.waitForSelector('#alWorkToolsList_param .al-tool-checkbox-input', { timeout: 15000 });

    const toolState = await a.page.evaluate(() => {
      const boxes = Array.from(document.querySelectorAll('#alWorkToolsList_param .al-tool-checkbox-input'));
      return boxes.map(b => ({
        name: b.getAttribute('data-tool-name') || b.value,
        checked: b.checked
      }));
    });
    check('能力分类渲染出工具复选框', toolState.length > 0, '渲染工具数=' + toolState.length);

    // 精确不变量：勾选 ⇔ 属于 E2E 默认工具集（且已注册）。
    const want = new Set(E2E_DEFAULT_TOOLS);
    let mismatch = [];
    toolState.forEach(t => {
      const should = want.has(t.name);
      if (t.checked !== should) mismatch.push(t.name + (should ? '(应勾选却未勾)' : '(不应勾选却被勾)'));
    });
    check('勾选项与 E2E 默认工具白名单完全一致（selected 白名单语义）', mismatch.length === 0,
      mismatch.length ? '冲突: ' + mismatch.slice(0, 8).join(', ') : '全部一致');

    // 关键样本：浏览器自动化与文件工具默认勾选。
    const sample = ['browser_navigate', 'read_file', 'run_terminal_cmd'];
    const sampleMissing = sample.filter(s => {
      const t = toolState.find(x => x.name === s);
      return !t || !t.checked;
    });
    check('默认样本工具（browser_navigate / read_file / run_terminal_cmd）已勾选', sampleMissing.length === 0,
      sampleMissing.length ? '未勾选: ' + sampleMissing.join(', ') : 'ok');

    // 反向证据：若工具注册表存在非默认工具，它们应处于未勾选（证明不是全量继承）。
    const nonDefaultChecked = toolState.filter(t => !want.has(t.name) && t.checked).map(t => t.name);
    check('非 E2E 默认工具未被默认勾选（非全量继承）',
      nonDefaultChecked.length === 0,
      nonDefaultChecked.length ? '误勾: ' + nonDefaultChecked.slice(0, 8).join(', ') : 'ok');

    await a.page.screenshot({ path: path.join(__dirname, '.run', 'verify_e2e_node_capability.png'), fullPage: false });
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    await H.finish(results, browser, rc);
  }
})();
