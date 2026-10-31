// 给「Word 版式预览」那一格拍真浏览器截图，落到 tmp/。
//
// 为什么要有这一枚脚本：这一族的验收有半数是**观感**（大纲栏是不是贴着左边界、
// 状态栏是不是压在底边、纸是不是居中），断言量得出数字，但「看着像不像 Word 网页版」
// 只能人眼判。改观感的那几处，先跑它出图，再对着目标图比。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/shot_doc_layout.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址；MOWEN_SHOT_DIR 输出目录（默认 <repo>/tmp）
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8367';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const OUT = process.env.MOWEN_SHOT_DIR || path.resolve(__dirname, '..', 'tmp');
const DOCX = 'doc_edit_fixture.docx';

/** 文件面板默认是折叠的，先展开再谈双击（与 verify_doc_edit.js 同一条路）。 */
async function openFileRow(page, name) {
  await page.waitForFunction(
    () => !!document.querySelector('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]'),
    { timeout: 10000 }
  );
  const collapsed = await page.evaluate(() => {
    const s = document.querySelector('.dock-acc-section[data-acc="directory"]');
    return !!s && s.classList.contains('collapsed');
  });
  if (collapsed) await page.click('.dock-acc-section[data-acc="directory"] [data-toggle="directory"]');
  // 栏顶那排按钮 2026-10-24 撤了，判据换成「worker 选上了」（见 lib/harness.js 的 filePanelReady）。
  await H.filePanelReady(page);
  await H.ctxFilePanel(page, 'reload');  // 刷新现在住在右键菜单里
  await page.waitForFunction(
    (n) => Array.from(document.querySelectorAll('#fileList li.file-item .fname span'))
      .some((s) => (s.textContent || '').trim() === n),
    name,
    { timeout: 10000 }
  );
  await page.locator('#fileList li.file-item', { hasText: name }).first().dblclick();
  await page.waitForFunction(() => {
    const m = document.getElementById('fileModal');
    return !!m && m.classList.contains('active');
  }, { timeout: 10000 });
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  fs.mkdirSync(OUT, { recursive: true });
  const browser = await H.launch();
  try {
    const { page } = await H.openApp(browser, BASE, WID);
    await page.setViewportSize({ width: 1440, height: 900 });
    await openFileRow(page, DOCX);
    await page.click('#fmTabLayout');
    await page.waitForFunction(
      () => !!document.querySelector('#fmFormatPaper p[data-anchor="p:2"]'),
      { timeout: 15000 }
    );
    // 分页是异步的：「段落进 DOM」≠「排完页」。不等排完就截图，图上只有一页、
    // 状态栏还印着「正在分页…」——那张图对着目标图比，比的其实是没画完的半成品。
    await page.waitForFunction(() => {
      const m = /共\s*(\d+)\s*页/.exec((document.getElementById('fmDocPage') || {}).textContent || '');
      return !!m && Number(m[1]) >= 2;
    }, { timeout: 15000 });
    await page.waitForTimeout(400);

    const shot = path.join(OUT, 'doc-layout-100.png');
    await page.screenshot({ path: shot });
    console.log('[shot] ' + shot);

    // 再来一张放大的：缩放不该把状态栏顶出屏幕，这一条只有图上才看得出来。
    await page.click('#fmZoomIn');
    await page.waitForTimeout(400);
    const shot2 = path.join(OUT, 'doc-layout-125.png');
    await page.screenshot({ path: shot2 });
    console.log('[shot] ' + shot2);
  } catch (e) {
    console.error('[shot] 失败：' + (e && e.stack || e));
    process.exitCode = 1;
  } finally {
    await browser.close();
  }
})();
