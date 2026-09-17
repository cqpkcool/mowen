// 箭头样式对比截图：真实渲染「执行工具」轨迹行头 .trace-caret 与 极简工具行 .tool-expand 箭头。
// 复用 verify_trace 的合成注入方式（不落库、不影响其他套件）。WID 仅占位，workers 列表拦截为空。
const { chromium } = require('playwright-core');

const BASE = process.env.MOWEN_E2E_BASE || 'http://localhost:8393';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const OUT = process.env.MOWEN_E2E_OUT || 'caret_compare.png';

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage({ viewport: { width: 520, height: 420 }, deviceScaleFactor: 3 });
    await page.route('**/api/ai/workers', route =>
      route.fulfill({ status: 200, contentType: 'application/json', body: '{"ok":true,"data":[]}' }));
    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => !!window.Trace && !!document.getElementById('chatBody') && !!window.__mowen_test, null, { timeout: 15000 });

    await page.evaluate(() => {
      const bd = document.getElementById('chatBody');
      // 无 worker 选中时整个聊天栏位的祖先链是隐藏的：把 chatBody 摘出来挂到 body 下，仅供截图
      document.body.appendChild(bd);
      bd.style.cssText += 'position:fixed;left:0;top:0;width:520px;height:400px;z-index:9999;overflow:auto;';
      bd.style.background = '#2b2b2b';
      bd.style.padding = '16px';
      const wrap = document.createElement('div');
      wrap.className = 'tmsg assistant';
      wrap.appendChild(document.createElement('div')).className = 'who';
      wrap.appendChild(document.createElement('div')).className = 'bubble';
      bd.appendChild(wrap);
      window.Trace.bindLive(wrap);
      window.__shotWrap = wrap;

      const runId = 'caret-shot-run';
      window.Trace.onNodeRun({ runId, nodeId: 'n1', nodeType: 'model', taskDesc: '模型思考', status: 'done', step: 1, startedAt: 1, endedAt: 2, output: '你好，这是模型回复。' });
      window.Trace.onNodeRun({ runId, nodeId: 'n2', nodeType: 'branch', taskDesc: '是否调用工具', status: 'done', step: 2, startedAt: 3, endedAt: 4 });
      window.Trace.onNodeRun({ runId, nodeId: 'n3', nodeType: 'tools', taskDesc: '执行工具', status: 'running', step: 3, startedAt: 5 });
      window.__mowen_test.toolStart({ name: 'read_file', args: { path: 'main.go' }, id: 'tool-1' });
    });
    await page.waitForTimeout(400);

    // 诊断 + 对 chatBody 可视区域截图（wrap 可能因容器布局判定为不可见）
    const diag = await page.evaluate(() => {
      const wrap = window.__shotWrap;
      const bd = document.getElementById('chatBody');
      const rows = wrap ? wrap.querySelectorAll('.trace-row').length : 0;
      const minis = wrap ? wrap.querySelectorAll('.tool-inline').length : 0;
      const r = wrap ? wrap.getBoundingClientRect() : null;
      const b = bd.getBoundingClientRect();
      return { rows, minis, wrapRect: r ? { w: +r.width.toFixed(1), h: +r.height.toFixed(1) } : null, bdRect: { w: +b.width.toFixed(1), h: +b.height.toFixed(1) }, bdDisplay: getComputedStyle(bd).display };
    });
    console.log('DIAG ' + JSON.stringify(diag));

    await page.locator('#chatBody').screenshot({ path: OUT });

    // 量测：行头 caret 与 极简行 caret 的渲染尺寸/颜色是否一致
    const m = await page.evaluate(() => {
      const head = document.querySelector('.trace-row[data-row] .trace-row-head .trace-caret');
      const mini = document.querySelector('.tool-inline .tool-expand .trace-caret');
      if (!head || !mini) return { found: false };
      const hr = head.getBoundingClientRect(), nr = mini.getBoundingClientRect();
      const hs = getComputedStyle(head), ns = getComputedStyle(mini);
      return {
        found: true,
        head: { w: +hr.width.toFixed(2), h: +hr.height.toFixed(2), color: hs.color },
        mini: { w: +nr.width.toFixed(2), h: +nr.height.toFixed(2), color: ns.color },
        sameMarkup: head.isEqualNode(mini)
      };
    });
    console.log('CARET_METRICS ' + JSON.stringify(m));
  } finally {
    await browser.close();
  }
})().catch(e => { console.error(e); process.exit(2); });
