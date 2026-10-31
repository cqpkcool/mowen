// 给「导入文档」那一格拍真浏览器截图（2026-10-11 来源二选一改版后的肉眼验收）。
//
// 为什么要有这一本：e2e 那 6 条结构断言钉的是「哪一组在场、按钮写什么」，钉不住观感——
// 分段控件好不好认、dropzone 有没有被挤扁、说明行与主按钮有没有叠在一起，都只在图上看得出。
// 按本仓的规矩（界面观感一律先真机实测再改），这三张图就是那一双眼睛。
// 产物落 tmp/：kb_upload_file_shot.png（上传文件档）/ kb_upload_paste_shot.png（粘贴正文档）
//             / kb_upload_preview_shot.png（预览态）。
//
// 调用方：e2e/shot_kb_upload.sh（负责起假模型 + 被测服务 + 建 worker）。
// 退出码：0=三张都拍到 · 2=环境/前置异常
const H = require('./lib/harness.js');
const fs = require('fs');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
const OUT_DIR = process.env.MOWEN_SHOT_DIR || path.join(__dirname, '..', 'tmp');

function rects(page, map) {
  return page.evaluate((m) => {
    const out = {};
    Object.keys(m).forEach((k) => {
      const el = document.querySelector(m[k]);
      if (!el) { out[k] = null; return; }
      const r = el.getBoundingClientRect();
      out[k] = { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) };
    });
    return out;
  }, map);
}

(async () => {
  if (!BASE || !WID) {
    console.log('[shot] 用法：node shot_kb_upload.js <workerId>');
    process.exitCode = 2; return;
  }
  try { fs.mkdirSync(OUT_DIR, { recursive: true }); } catch (e) { /* 已存在 */ }

  let browser = null;
  try {
    browser = await H.launch();
    const { page } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });
    await page.evaluate((id) => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode.rf-knowledge', { timeout: 15000 });
    // 「导入文档」那一格的入口只在知识域那颗节点上（与 verify_knowledge_node.js 同一条路）。
    await page.click('.rf-canvas-modal .rf-cnode.rf-knowledge');
    await page.waitForTimeout(400);
    await page.click('.rf-canvas-modal [data-cv="kb-upload"]');
    await page.waitForSelector('.kbup-panel.active', { timeout: 10000 });
    await page.click('.kbup-panel [data-kbup-tab="upload"]');
    await page.waitForSelector('.kbup-panel [data-kbup-pane="upload"].active', { timeout: 5000 });
    await page.waitForTimeout(700);

    // ── 一、「上传文件」档（默认档）：分段控件 + dropzone，标题/正文那一组不在场
    const g1 = await rects(page, {
      seg: '.kbup-panel .kbmp-srcseg',
      btnFile: '.kbup-panel [data-kbup-src="file"]',
      btnPaste: '.kbup-panel [data-kbup-src="paste"]',
      note: '.kbup-panel .kbmp-srcnote',
      dz: '.kbup-panel [data-kbup="dropzone"]',
      submitRow: '.kbup-panel .kbmp-submit-row',
      submit: '.kbup-panel [data-kbup="submit"]'
    });
    console.log('[shot] 上传文件档几何：' + JSON.stringify(g1));
    const p1 = path.join(OUT_DIR, 'kb_upload_file_shot.png');
    await page.screenshot({ path: p1, fullPage: false });
    console.log('[shot] 上传文件档截图 → ' + p1);

    // ── 一·五、已选文档列表（2026-10-11 后续优化新增）：选两枚后，dropzone 下方出现
    // 「可逐枚移除 / 一键清空」的列表。这是本轮改动的观感核心，单张截图最直观。
    const fsMod = require('fs');
    const pathMod = require('path');
    const f1 = pathMod.join(OUT_DIR, 'shot_alpha.md');
    const f2 = pathMod.join(OUT_DIR, 'shot_beta.md');
    fsMod.writeFileSync(f1, '# Shot Alpha\n\n用于截图验收的示例文档一。\n');
    fsMod.writeFileSync(f2, '# Shot Beta\n\n用于截图验收的示例文档二。\n');
    await page.setInputFiles('.kbup-panel [data-kbup="files"]', [f1, f2]);
    await page.waitForSelector('.kbup-panel .kbup-fileitem', { timeout: 5000 });
    await page.waitForTimeout(300);
    const g4 = await rects(page, {
      list: '.kbup-panel .kbup-picked',
      head: '.kbup-panel .kbup-picked-head',
      items: '.kbup-panel .kbup-filelist',
      clear: '.kbup-panel [data-kbup="files-clear"]'
    });
    console.log('[shot] 已选文档列表几何：' + JSON.stringify(g4));
    const p4 = path.join(OUT_DIR, 'kb_upload_filelist_shot.png');
    await page.screenshot({ path: p4, fullPage: false });
    console.log('[shot] 已选文档列表截图 → ' + p4);

    // ── 二、「粘贴正文」档：标题 + 正文 + 预览钮，dropzone 收起
    await page.click('.kbup-panel [data-kbup-src="paste"]');
    await page.waitForSelector('.kbup-panel [data-kbup="text"]', { state: 'visible', timeout: 5000 });
    await page.fill('.kbup-panel [data-kbup="title"]', '产品手册');
    await page.fill('.kbup-panel [data-kbup="text"]',
      '知识库面板的真机验收正文，用来看来源二选一那一档的形状与预览落位。'.repeat(6));
    await page.waitForTimeout(400);
    const g2 = await rects(page, {
      title: '.kbup-panel [data-kbup="title"]',
      titleHint: '.kbup-panel [data-kbup="title-hint"]',
      text: '.kbup-panel [data-kbup="text"]',
      preview: '.kbup-panel [data-kbup="preview"]',
      submit: '.kbup-panel [data-kbup="submit"]'
    });
    console.log('[shot] 粘贴正文档几何：' + JSON.stringify(g2));
    const p2 = path.join(OUT_DIR, 'kb_upload_paste_shot.png');
    await page.screenshot({ path: p2, fullPage: false });
    console.log('[shot] 粘贴正文档截图 → ' + p2);

    // ── 三、预览态：块列表出现在正文下方（而不是面板最底下与上传钮并列）
    await page.click('.kbup-panel [data-kbup="preview"]');
    await page.waitForFunction(() => {
      const n = document.querySelector('.kbup-panel [data-kbup="preview-out"] b');
      return !!n && (n.textContent || '').trim() !== '';
    }, null, { timeout: 10000 });
    await page.waitForTimeout(300);
    const p3 = path.join(OUT_DIR, 'kb_upload_preview_shot.png');
    await page.screenshot({ path: p3, fullPage: false });
    console.log('[shot] 预览态截图 → ' + p3);

    console.log('[shot] OK');
  } catch (e) {
    console.log('  FAIL  截图异常：' + (e && e.stack ? e.stack : e));
    process.exitCode = 2;
  } finally {
    if (browser) await browser.close().catch(() => {});
  }
})();
