// 验证【围栏代码块右上角悬停出「复制 / 下载」】，两条面都要真跑：
//   A. 聊天气泡（流式回答里带 ``` 围栏，含「带语言」和「不带语言」两块 + 一块 mermaid）
//   B. md 文件全屏预览（FileModal → .fullscreen-modal .md-preview）
//
// 守护的硬指标：
//   1) md() 的结构不变量：.md-code 是包裹层，pre 与工具条是它的两个同级孩子
//      —— 参照点必须在 pre 之外，否则长代码行横向滚动时工具条会跟着滚走；
//   2) 工具条只属于代码块：mermaid 渲染成图，一个按钮都不许长；
//   3) 平时不可见（opacity 0 + pointer-events none），悬停才显形；
//   4) 复制落到系统剪贴板的内容【逐字等于围栏原文】：裸 & 与字面量 &amp; 都不许被
//      二次解码或二次转义（这是「textContent 还是 innerHTML」的判据）；
//   5) 下载文件名按 data-lang 取后缀，认不出的一律 .txt；文件内容逐字等于原文；
//   6) 气泡与全屏预览共用同一渲染器 ⇒ 两处一起有，不是只在一处挂控件；
//   7) console.error = 0、pageerror = 0。
//
// 用法： node e2e/verify_md_code_tools.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8442').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];
const MD_NAME = 'md_code_tools_e2e.md';

// ⚠️ 这两段必须与 fake_llm_code.js 里的逐字一致 —— 漂移了本套件会红（不是假通过）。
const HTML_CODE = [
  '<!DOCTYPE html>',
  '<html lang="zh-CN">',
  '  <head><title>A & B "q" <x></title></head>',
  '  <body>hello &nbsp; world</body>',
  '</html>'
].join('\n');
const PLAIN_CODE = [
  'first line',
  '  indented &amp; literal',
  'last line'
].join('\n');

async function getJson(url) {
  const r = await fetch(url);
  const t = await r.text();
  try { return { status: r.status, j: JSON.parse(t) }; } catch (e) { return { status: r.status, raw: t }; }
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }

  const dir = await getJson(BASE + '/api/ai/workers/' + WID + '/files?path=.');
  const workingDir = dir.j && dir.j.data && dir.j.data.workingDir;
  if (!workingDir || !fs.existsSync(workingDir)) {
    console.error('拿不到 worker 工作目录: ' + JSON.stringify(dir).slice(0, 300));
    process.exitCode = 2; return;
  }
  fs.writeFileSync(path.join(workingDir, MD_NAME),
    '# 代码块\n\n```python\n' + PLAIN_CODE + '\n```\n', 'utf8');

  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 1. md() 纯函数层：结构不变量（唯一生产者，两处共用，所以这里先钉死形状）
    const shape = await page.evaluate(() => {
      const wrap = document.createElement('div');
      wrap.innerHTML = window.MD(
        '```html\nA & B\n```\n\n```mermaid\nflowchart LR\n  A[开始] --> B[结束]\n```\n');
      const codes = wrap.querySelectorAll('div.md-code');
      const one = codes[0] || null;
      return {
        codes: codes.length,
        preIsOnlyPre: !!(one && one.querySelectorAll('pre.md-pre').length === 1),
        toolsSameLevel: !!(one && one.querySelectorAll(':scope > .md-code-tools').length === 1),
        btns: one ? Array.prototype.map.call(one.querySelectorAll('.md-code-btn'),
          b => b.textContent + ':' + b.getAttribute('data-code-act') + ':' + b.type) : [],
        btnsInMermaid: wrap.querySelectorAll('.md-mermaid .md-code-btn').length,
        btnsTotal: wrap.querySelectorAll('.md-code-btn').length
      };
    });
    H.check(results, 'md(): 围栏被 .md-code 包裹且工具条与 pre 同级',
      shape.codes === 1 && shape.preIsOnlyPre && shape.toolsSameLevel, JSON.stringify(shape));
    H.check(results, 'md(): 两个按钮 = 复制 + 下载，都是 type=button（不套 form 也不提交）',
      shape.btns.join(' , ') === '复制:copy:button , 下载:download:button', shape.btns.join(' , '));
    H.check(results, 'md(): mermaid 图卡不加工具条（按钮总数只等于代码块数 ×2）',
      shape.btnsInMermaid === 0 && shape.btnsTotal === 2, JSON.stringify(shape));

    // ── 2. 跑一轮：气泡里出现两块代码 + 一张图
    await H.runRound(page, '给我两段代码和一张图', 3000);
    await page.waitForFunction(() => {
      const S = window.__mowen_test && window.__mowen_test.getS();
      return !!S && !S.busy && document.querySelectorAll('#chatBody .md-code').length >= 2;
    }, { timeout: 45000 });

    const dom = await page.evaluate(() => {
      const boxes = Array.prototype.slice.call(document.querySelectorAll('#chatBody .md-code'));
      return {
        boxes: boxes.length,
        langs: boxes.map(b => {
          const p = b.querySelector('pre.md-pre');
          return p && p.hasAttribute('data-lang') ? p.getAttribute('data-lang') : '';
        }),
        btns: document.querySelectorAll('#chatBody .md-code-btn').length,
        btnsInMermaid: document.querySelectorAll('#chatBody .md-mermaid .md-code-btn').length
      };
    });
    H.check(results, '气泡: 两块围栏各出一条工具条（12 个按钮里的 4 个）',
      dom.boxes === 2 && dom.btns === 4, JSON.stringify(dom));
    H.check(results, '气泡: 第二块确实没有 data-lang（下载兜底分支被真跑到）',
      dom.langs[0] === 'html' && dom.langs[1] === '', JSON.stringify(dom.langs));
    H.check(results, '气泡: 图卡里没有按钮', dom.btnsInMermaid === 0, String(dom.btnsInMermaid));

    // ── 3. 显隐：平时不可见，悬停才显形（pointer-events 一起翻，否则隐形按钮会吃掉点击）
    const probeTools = (sel) => page.evaluate(s => {
      const el = document.querySelector(s);
      if (!el) return null;
      const cs = getComputedStyle(el);
      return { opacity: cs.opacity, pe: cs.pointerEvents };
    }, sel);

    await page.mouse.move(2, 2);
    await page.waitForTimeout(350);
    const idle = await probeTools('#chatBody .md-code .md-code-tools');
    H.check(results, '未悬停: 工具条不可见且不接收点击',
      !!idle && idle.opacity === '0' && idle.pe === 'none', JSON.stringify(idle));

    const box0 = page.locator('#chatBody .md-code').nth(0);
    await box0.hover();
    await page.waitForTimeout(350);
    const hot = await probeTools('#chatBody .md-code .md-code-tools');
    H.check(results, '悬停代码块: 工具条显形并可点',
      !!hot && hot.opacity === '1' && hot.pe === 'auto', JSON.stringify(hot));

    // ── 4. 复制：走系统剪贴板回读，逐字比对围栏原文
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
    await page.evaluate(() => navigator.clipboard.writeText('__SENTINEL__'));
    const copyBtn0 = box0.locator('[data-code-act="copy"]');
    await copyBtn0.hover();
    await copyBtn0.click();
    await page.waitForTimeout(200);
    const clip = await page.evaluate(() => navigator.clipboard.readText());
    // Windows 剪贴板的文本格式本身用 CRLF：Chrome 的 writeText 会按平台归一化换行，
    // 所以回读比的是「归一后逐字相等」。内容正确性由这条承担，换行符形态不是产品缺陷
    // （粘进编辑器拿到的是本机惯用换行，正是用户要的）。
    H.check(results, '复制: 剪贴板内容逐字等于围栏原文（实体不被二次解码；换行按平台归一）',
      clip.replace(/\r\n/g, '\n') === HTML_CODE, 'got=' + JSON.stringify(clip).slice(0, 220));
    const tip0 = await page.evaluate(() => {
      const b = document.querySelectorAll('#chatBody .md-code')[0].querySelector('[data-code-act="copy"]');
      const t = b && b.querySelector('.copy-tip');
      return t ? t.textContent : '(no tip)';
    });
    H.check(results, '复制: 按钮上给出「已复制」回执', tip0 === '已复制', tip0);

    // ── 5. 下载：文件名按语言取后缀，内容逐字等于原文
    // 先悬停整块、再悬停按钮：按钮平时 pointer-events:none，Playwright 的滚动定位会让
    // 鼠标一度离开这块（离开就收起工具条），直接 hover 按钮会被判定「被 pre 拦截」。
    async function grabDownload(box, label) {
      const btn = box.locator('[data-code-act="download"]');
      await box.hover();
      await page.waitForTimeout(250);
      await btn.hover();
      const wait = page.waitForEvent('download', { timeout: 15000 });
      await btn.click();
      const dl = await wait;
      const p = await dl.path();
      return {
        name: dl.suggestedFilename(),
        text: p ? fs.readFileSync(p, 'utf8') : '(no file)',
        label: label
      };
    }
    const d1 = await grabDownload(box0, 'html');
    H.check(results, '下载: data-lang=html → code.html', d1.name === 'code.html', d1.name);
    H.check(results, '下载: 文件内容逐字等于围栏原文', d1.text === HTML_CODE,
      'got=' + JSON.stringify(d1.text).slice(0, 220));

    const box1 = page.locator('#chatBody .md-code').nth(1);
    const d2 = await grabDownload(box1, 'plain');
    H.check(results, '下载: 没有 data-lang → 回落 code.txt', d2.name === 'code.txt', d2.name);
    H.check(results, '下载: 无语言块内容同样逐字相等（含字面量 &amp;）', d2.text === PLAIN_CODE,
      'got=' + JSON.stringify(d2.text).slice(0, 220));

    // ── 6. 第二处显示面：md 文件全屏预览（共用渲染器 ⇒ 控件必须一起有）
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
    const fm = await page.evaluate(() => {
      const box = document.querySelector('#fmBodyPreview .md-code');
      const tools = box && box.querySelector('.md-code-tools');
      return {
        boxes: document.querySelectorAll('#fmBodyPreview .md-code').length,
        btns: document.querySelectorAll('#fmBodyPreview .md-code-btn').length,
        opacity: tools ? getComputedStyle(tools).opacity : '(none)'
      };
    });
    H.check(results, '全屏预览: 同一渲染器 ⇒ 代码块也带工具条',
      fm.boxes === 1 && fm.btns === 2, JSON.stringify(fm));
    const fmBox = page.locator('#fmBodyPreview .md-code').nth(0);
    await fmBox.hover();
    await page.waitForTimeout(350);
    const fmHot = await page.evaluate(() => {
      const t = document.querySelector('#fmBodyPreview .md-code .md-code-tools');
      return t ? getComputedStyle(t).opacity : '(none)';
    });
    H.check(results, '全屏预览: 悬停后显形', fmHot === '1', String(fmHot));
    const fmDl = await grabDownload(fmBox, 'md');
    H.check(results, '全屏预览: 下载按 data-lang 取后缀（python → code.py）',
      fmDl.name === 'code.py', fmDl.name);

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    try { fs.unlinkSync(path.join(workingDir, MD_NAME)); } catch (e) { /* noop */ }
    await H.finish(results, browser);
  }
})();
