// 验证【文件 dock → 图片预览】：
//   1) 双击 png → FileModal 打开，预览区渲染 img.fm-img-preview，走 /files/raw 原始字节端点
//   2) 图片真实解码成功（naturalWidth > 0），不是"该文件类型不支持预览"
//   3) 双击 svg → 同样可预览
//   4) /files/raw 对非图片扩展名返回 400（服务端白名单护栏）
//   5) /files/raw 对越权路径（../ 逃逸）返回 400
//   6) 源码 tab 对二进制图片为只读占位、保存按钮隐藏
//   7) console.error = 0、pageerror = 0
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_image_preview.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]、BASE 走环境变量）
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8381').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

// 1x1 红 PNG / 10x10 蓝 SVG
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8AAAwAB/wD9oAAAAABJRU5ErkJggg==', 'base64');
const SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10" fill="blue"/></svg>';

function apiBase(base, wid, suffix) { return base + '/api/ai/workers/' + wid + suffix; }

async function getJson(url) {
  const r = await fetch(url);
  const t = await r.text();
  try { return { status: r.status, j: JSON.parse(t) }; } catch (e) { return { status: r.status, j: null, raw: t }; }
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }

  // ── 准备测试图片：写入 worker 工作目录（服务端沙箱根） ──
  const dir = await getJson(apiBase(BASE, WID, '/files?path=.'));
  const workingDir = dir.j && dir.j.data && dir.j.data.workingDir;
  if (!workingDir || !fs.existsSync(workingDir)) {
    console.error('拿不到 worker 工作目录: ' + JSON.stringify(dir).slice(0, 300));
    process.exitCode = 2; return;
  }
  const files = { 'preview_e2e.png': PNG, 'preview_e2e.svg': Buffer.from(SVG, 'utf8'), 'preview_e2e.txt': Buffer.from('hello', 'utf8') };
  for (const [name, buf] of Object.entries(files)) fs.writeFileSync(path.join(workingDir, name), buf);

  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // 打开文件面板（收起态则先展开）
    await page.evaluate(() => {
      const sec = document.querySelector('.dock-acc-section[data-acc="directory"]');
      if (sec && sec.classList.contains('collapsed')) {
        const hd = sec.querySelector('.dock-acc-header[data-toggle="directory"]');
        if (hd) hd.click();
      }
    });
    await page.waitForFunction(() => document.querySelectorAll('#fileList .file-item').length > 0, { timeout: 15000 });

    // ── 双击 png ──
    await page.evaluate(() => {
      const items = Array.from(document.querySelectorAll('#fileList .file-item'));
      const hit = items.find(li => (li.innerText || '').indexOf('preview_e2e.png') >= 0);
      if (!hit) throw new Error('fileList 中找不到 preview_e2e.png');
      hit.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    });
    await page.waitForSelector('#fileModal.active', { timeout: 10000 });
    await page.waitForTimeout(600);

    const pngState = await page.evaluate(() => {
      const img = document.querySelector('#fmBodyPreview img.fm-img-preview');
      return {
        active: document.querySelector('#fileModal').classList.contains('active'),
        name: document.querySelector('#fmName') ? document.querySelector('#fmName').textContent : '',
        hasImg: !!img,
        src: img ? img.getAttribute('src') : '',
        loaded: img ? (img.complete && img.naturalWidth > 0) : false,
        naturalWidth: img ? img.naturalWidth : 0,
        empty: document.querySelector('#fmBodyPreview').classList.contains('empty'),
        saveHidden: document.querySelector('#fmSave').style.display === 'none',
        taReadonly: document.querySelector('#fmTextarea').readOnly
      };
    });
    H.check(results, 'png: 弹窗打开且文件名正确', pngState.active && pngState.name === 'preview_e2e.png', JSON.stringify(pngState));
    H.check(results, 'png: 预览区渲染 img 且走 files/raw 端点', pngState.hasImg && pngState.src.indexOf('/files/raw?path=') >= 0, pngState.src.slice(0, 120));
    H.check(results, 'png: 图片真实解码（naturalWidth>0）', pngState.loaded, 'naturalWidth=' + pngState.naturalWidth);
    H.check(results, 'png: 未落入"不支持预览"空态', !pngState.empty);
    H.check(results, 'png: 保存按钮隐藏 + 源码只读占位', pngState.saveHidden && pngState.taReadonly);

    // 关闭（Escape）
    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);

    // ── 双击 svg ──
    await page.evaluate(() => {
      const items = Array.from(document.querySelectorAll('#fileList .file-item'));
      const hit = items.find(li => (li.innerText || '').indexOf('preview_e2e.svg') >= 0);
      if (!hit) throw new Error('fileList 中找不到 preview_e2e.svg');
      hit.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
    });
    await page.waitForSelector('#fileModal.active', { timeout: 10000 });
    await page.waitForTimeout(600);
    const svgState = await page.evaluate(() => {
      const img = document.querySelector('#fmBodyPreview img.fm-img-preview');
      return { hasImg: !!img, loaded: img ? (img.complete && img.naturalWidth > 0) : false };
    });
    H.check(results, 'svg: 可预览且解码成功', svgState.hasImg && svgState.loaded, JSON.stringify(svgState));
    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);

    // ── 服务端护栏：非图片 / 越权路径（Node 侧直打端点，不污染浏览器 console） ──
    const mk = p => apiBase(BASE, WID, '/files/raw?path=') + encodeURIComponent(p);
    const r1 = await fetch(mk('preview_e2e.txt'));
    const r2 = await fetch(mk('../../config.properties'));
    H.check(results, 'raw: 非图片扩展名 400', r1.status === 400, 'status=' + r1.status);
    H.check(results, 'raw: 越权路径 400', r2.status === 400, 'status=' + r2.status);

    // ── console / pageerror 检查 ──
    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    // 清理测试文件
    for (const name of Object.keys(files)) { try { fs.unlinkSync(path.join(workingDir, name)); } catch (e) {} }
    await H.finish(results, browser);
  }
})();
