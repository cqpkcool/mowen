// 验证【mermaid 走 vendor dagre 布局 + 深色预览配色】，两条轨都要真跑起来：
//   A. md 文件全屏预览（FileModal → .fullscreen-modal .md-preview）
//   B. 聊天气泡（流式回答里带 ```mermaid 围栏）
//
// 守护的硬指标：
//   1) /vendor/mermaid.min.js 能被 embed 出去（200 + js + gzip），路径变更时这里先红
//   2) 占位（内置手写 SVG）一定存在，随后被 mermaid 的 dagre 产物整块替换
//      —— 有 g.edgePaths / path.flowchart-link，且 .mm-box 手画图已消失（不是叠加）
//   3) 深色卡片上的配色真的落到 mermaid 的节点/文字/边/箭头/边标签底衬上，
//      并且逐元素扫过整张卡：mermaid 原生浅紫（#f4ddff）一处都不许残留
//      （边标签的文字落在无 class 的 <p> 上，只点测 .edgeLabel/.labelBkg 会漏）
//   4) 同一张图在气泡里也走 dagre，但不被深色规则污染（作用域没有越界）
//   5) console.error = 0、pageerror = 0
//
// 用法： node e2e/verify_mermaid_preview.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8403').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const MD_NAME = 'mermaid_e2e.md';
const results = [];

const DIAGRAM = [
  'flowchart TD',
  '  U[用户任务] --> T[Thought 推理]',
  '  T --> A[Action 工具调用]',
  '  A --> O[Observation 观察结果]',
  '  O -->|继续| T',
  '  O --> R{够用?}',
  '  R -->|否| T',
  '  R -->|是| E([最终答案])',
  '  O --> DB[(记忆存储)]'
].join('\n');
const MD = '# 图\n\n```mermaid\n' + DIAGRAM + '\n```\n';

// 取第一个匹配元素的计算样式；没有该元素返回 null（区别于「有元素但值是初始值」）
function probe(scope) {
  const q = (sel, prop) => {
    const el = document.querySelector(scope + ' ' + sel);
    return el ? getComputedStyle(el)[prop] : null;
  };
  const n = (sel) => document.querySelectorAll(scope + ' ' + sel).length;
  return {
    cardBg: q('.md-mermaid', 'backgroundColor'),
    nodeFill: q('.node .basic, .node rect, .node path', 'fill'),
    nodeStroke: q('.node .basic, .node rect, .node path', 'stroke'),
    labelText: q('.nodeLabel', 'color'),
    linkStroke: q('path.flowchart-link', 'stroke'),
    labelBkg: q('.labelBkg', 'backgroundColor'),
    // 边标签文字其实落在 span.edgeLabel 里那个**没有 class** 的 p 上：mermaid 用
    // 「#渲染id .edgeLabel p」给它铺浅紫底，类选择器整不到它，所以单独测它本体。
    labelP: q('.edgeLabel p', 'backgroundColor'),
    labelPInk: q('.edgeLabel p', 'color'),
    arrowFill: q('marker path', 'fill'),
    nodes: n('.node'),
    links: n('path.flowchart-link'),
    edgePaths: n('g.edgePaths'),
    labelBkgs: n('.labelBkg'),
    dagre: n('svg[aria-roledescription="flowchart-v2"]'),
    handDrawn: n('.mm-box'),
    pending: n('.md-mermaid[data-mm]:not([data-mm-done])')
  };
}

// 逐元素扫整张深色图卡，揪出任何还带着 mermaid 原生浅色（#f4ddff 系）的底色。
// 不能只点测 .edgeLabel / .labelBkg：漏网的永远是没预料到的那一层（这次是无 class 的 p）。
// 这个函数会被整颗丢进浏览器执行，所以内部不得引用 Node 侧闭包变量。
function sweepLight(scope) {
  const LIGHT_CHIP = /^rgba?\(\s*244,\s*221,\s*255/;
  const bad = [];
  const root = document.querySelector(scope + ' .md-mermaid');
  if (!root) return ['(图卡不存在)'];
  const els = [root].concat(Array.from(root.querySelectorAll('*')));
  for (const el of els) {
    const cs = getComputedStyle(el);
    for (const prop of ['backgroundColor', 'fill']) {
      if (!LIGHT_CHIP.test(cs[prop] || '')) continue;
      let path = el.tagName.toLowerCase();
      if (el.id) path += '#' + el.id;
      const cls = (el.getAttribute('class') || '').trim();
      if (cls) path += '.' + cls.split(/\s+/).join('.');
      bad.push(path + '{' + prop + ':' + cs[prop] + '}');
    }
  }
  return bad;
}

async function getJson(url) {
  const r = await fetch(url);
  const t = await r.text();
  try { return { status: r.status, j: JSON.parse(t) }; } catch (e) { return { status: r.status, raw: t }; }
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }

  // ── 1. vendor 资源可达（前端只认这个 URL，改路径 / 漏 embed 都会在这里暴露） ──
  const vend = await fetch(BASE + '/vendor/mermaid.min.js');
  const ct = vend.headers.get('content-type') || '';
  H.check(results, 'vendor: /vendor/mermaid.min.js 200', vend.status === 200, 'status=' + vend.status);
  H.check(results, 'vendor: 以 JS 类型下发', ct.indexOf('javascript') >= 0, ct);
  const gz = await fetch(BASE + '/vendor/mermaid.min.js', { headers: { 'Accept-Encoding': 'gzip' } });
  H.check(results, 'vendor: 支持 gzip 传输（3.5MB 不能裸发）',
    (gz.headers.get('content-encoding') || '') === 'gzip', gz.headers.get('content-encoding') || '(none)');

  // ── 2. 写一个含 mermaid 围栏的 md 到 worker 工作目录 ──
  const dir = await getJson(BASE + '/api/ai/workers/' + WID + '/files?path=.');
  const workingDir = dir.j && dir.j.data && dir.j.data.workingDir;
  if (!workingDir || !fs.existsSync(workingDir)) {
    console.error('拿不到 worker 工作目录: ' + JSON.stringify(dir).slice(0, 300));
    process.exitCode = 2; return;
  }
  fs.writeFileSync(path.join(workingDir, MD_NAME), MD, 'utf8');

  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 3-A. md 全屏预览 ──
    await page.evaluate(() => {
      const sec = document.querySelector('.dock-acc-section[data-acc="directory"]');
      if (sec && sec.classList.contains('collapsed')) {
        const hd = sec.querySelector('.dock-acc-header[data-toggle="directory"]');
        if (hd) hd.click();
      }
    });
    await page.waitForFunction(() => document.querySelectorAll('#fileList .file-item').length > 0, { timeout: 15000 });
    await page.evaluate((name) => {
      const hit = Array.from(document.querySelectorAll('#fileList .file-item'))
        .find(li => (li.innerText || '').indexOf(name) >= 0);
      if (!hit) throw new Error('fileList 中找不到 ' + name);
      hit.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    }, MD_NAME);
    await page.waitForSelector('#fileModal.active', { timeout: 10000 });

    // 占位必须立刻在（vendor 还没到货时也不能塌成空白 / 退回代码块）。
    // 静默期 400ms + 文件读取一次往返，这里稳能抓到兜底态；抓不到就是兜底被拆了。
    await page.waitForSelector('#fmBodyPreview .md-mermaid .mm-box', { timeout: 5000 });
    const before = await page.evaluate(probe, '#fmBodyPreview');
    H.check(results, '预览: 升级前先有内置手写布局兜底', before.handDrawn > 0 && before.dagre === 0, JSON.stringify(before));

    // 等 vendor 到货 + 静默期后整块换成 dagre 产物
    await page.waitForFunction(
      () => !!document.querySelector('#fmBodyPreview .md-mermaid[data-mm-done="1"] svg[aria-roledescription="flowchart-v2"]'),
      { timeout: 25000 }
    );
    const dark = await page.evaluate(probe, '#fmBodyPreview');
    H.check(results, '预览: mermaid(dagre) 产物已就位', dark.dagre === 1 && dark.nodes === 7 && dark.links === 8,
      JSON.stringify({ dagre: dark.dagre, nodes: dark.nodes, links: dark.links }));
    // 每条边都带一个 .labelBkg 底衬 div（无标签的那些实测宽高为 0，不会在图上留黑块）
    H.check(results, '预览: dagre 的边集中在 g.edgePaths、边标签底衬逐边存在',
      dark.edgePaths === 1 && dark.labelBkgs === dark.links,
      JSON.stringify({ edgePaths: dark.edgePaths, labelBkgs: dark.labelBkgs, links: dark.links }));
    H.check(results, '预览: 手画占位被整体替换而不是叠一层', dark.handDrawn === 0 && dark.pending === 0,
      JSON.stringify({ handDrawn: dark.handDrawn, pending: dark.pending }));
    H.check(results, '预览: 图卡是深色底', dark.cardBg === 'rgb(22, 22, 22)', String(dark.cardBg));
    H.check(results, '预览: 节点深色填充 + 蓝灰描边',
      dark.nodeFill === 'rgb(35, 43, 54)' && dark.nodeStroke === 'rgb(93, 113, 137)',
      dark.nodeFill + ' / ' + dark.nodeStroke);
    H.check(results, '预览: 节点文字为亮色', dark.labelText === 'rgb(223, 230, 238)', String(dark.labelText));
    H.check(results, '预览: 连线与箭头整色',
      dark.linkStroke === 'rgb(127, 139, 153)' && dark.arrowFill === 'rgb(127, 139, 153)',
      dark.linkStroke + ' / ' + dark.arrowFill);
    H.check(results, '预览: 边标签底衬不再透浅色（labelBkg）', dark.labelBkg === 'rgb(27, 31, 36)', String(dark.labelBkg));
    // 边标签的文字落在无 class 的 p 上，浅紫底是 mermaid 用 ID 作用域画在它本体的：
    // 这一条专门盯那一层，挂了就是「深色卡上出现浅紫底 + 亮字，标签文字看不见」。
    H.check(results, '预览: 边标签文字本体（.edgeLabel p）为深底亮字',
      dark.labelP === 'rgb(27, 31, 36)' && dark.labelPInk === 'rgb(223, 230, 238)',
      dark.labelP + ' / ' + dark.labelPInk);
    const lights = await page.evaluate(sweepLight, '#fmBodyPreview');
    H.check(results, '预览: 图卡内不留任何 mermaid 原生浅紫底（逐元素扫）', lights.length === 0,
      lights.slice(0, 6).join(' , '));

    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);

    // ── 4-B. 气泡共用同一渲染器，但不吃深色作用域 ──
    await H.runRound(page, '画一张流程图', 9000);
    await page.waitForFunction(
      () => !!document.querySelector('#chatBody .md-mermaid[data-mm-done="1"] svg[aria-roledescription="flowchart-v2"]'),
      { timeout: 25000 }
    );
    const light = await page.evaluate(probe, '#chatBody');
    H.check(results, '气泡: 同一段 mermaid 也走 dagre 渲染', light.dagre >= 1 && light.nodes >= 7,
      JSON.stringify({ dagre: light.dagre, nodes: light.nodes }));
    H.check(results, '气泡: 未被深色作用域污染（仍是 mermaid 原生浅色）',
      light.nodeFill !== 'rgb(35, 43, 54)' && light.labelBkg !== 'rgb(27, 31, 36)' &&
      light.labelP !== 'rgb(27, 31, 36)',
      JSON.stringify({ nodeFill: light.nodeFill, labelBkg: light.labelBkg, labelP: light.labelP }));
    H.check(results, '气泡: 图卡底仍是白底（.md-mermaid 全局规则）', light.cardBg === 'rgb(255, 255, 255)', String(light.cardBg));

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    try { fs.unlinkSync(path.join(workingDir, MD_NAME)); } catch (e) { /* noop */ }
    await H.finish(results, browser);
  }
})();
