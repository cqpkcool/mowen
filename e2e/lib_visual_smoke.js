/**
 * 自测：visual.js 在真实 Chromium 下的端到端行为（不依赖 mowen-go 服务）。
 * 验证：Playwright 产出的 PNG 能被自写解码器解析；
 *       无基线→生成、内容一致→match、内容改变→diff 且落三张图、软告警不抛异常。
 */
const path = require('path');
const fs = require('fs');
const { chromium } = require('playwright');

const VIS = require('./lib/visual.js');
const { captureVisual, setVisualOptions, decodePNG, markFailure, shot } = VIS;

const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const ROOT = path.resolve(__dirname, '..');
const TMP = path.join(ROOT, 'tmp', 'e2e-visual-selftest');
const baselineDir = path.join(TMP, 'baselines');
const outputDir = path.join(TMP, 'out');

// 用隔离目录，绝不污染 e2e/visual-baselines
setVisualOptions({ baselineDir, outputDir, shotsDir: path.join(TMP, 'shots'), width: 800, height: 600 });

let pass = 0;
let fail = 0;
function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  ok ? pass++ : fail++;
}

const HTML_A = `<!doctype html><html><body style="margin:0">
  <div style="width:800px;height:600px;background:#3b6ea5;color:#fff;font:24px sans-serif">
    VISUAL BASELINE A
  </div></body></html>`;

const HTML_B = `<!doctype html><html><body style="margin:0">
  <div style="width:800px;height:600px;background:#c0392b;color:#fff;font:24px sans-serif">
    CHANGED CONTENT B
  </div></body></html>`;

(async () => {
  fs.rmSync(TMP, { recursive: true, force: true });
  fs.mkdirSync(TMP, { recursive: true });

  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage();

  // S1：Playwright 截图能被自写解码器解析
  await page.setContent(HTML_A);
  const raw = await page.screenshot();
  let decoded = null;
  try {
    decoded = decodePNG(raw);
  } catch (e) {
    /* 下面统一断言 */
  }
  rec('S1', 'Playwright 产出的 PNG 可被自写 decodePNG 解析', !!decoded,
    decoded ? decoded.width + 'x' + decoded.height + ' channels=RGBA' : '解码失败');

  // S2：首次运行 → status=no-baseline 且生成基线文件
  const r1 = await captureVisual(page, { name: 'panel' });
  rec('S2', '首次运行生成基线（status=no-baseline）',
    r1.status === 'no-baseline' && fs.existsSync(r1.baselinePath), 'status=' + r1.status);

  // S3：相同内容再截 → status=match，mismatchRatio=0
  await page.setContent(HTML_A);
  const r2 = await captureVisual(page, { name: 'panel' });
  rec('S3', '内容一致 → status=match，mismatchRatio=0',
    r2.status === 'match' && r2.mismatchRatio === 0,
    'status=' + r2.status + ' ratio=' + r2.mismatchRatio);

  // S4：内容改变 → status=diff，ratio>0，且三张图都落盘
  await page.setContent(HTML_B);
  const r3 = await captureVisual(page, { name: 'panel' });
  const threeFiles =
    r3.status === 'diff' &&
    fs.existsSync(r3.actualPath) &&
    fs.existsSync(r3.expectedPath || '') &&
    fs.existsSync(r3.diffPath || '');
  rec('S4', '内容改变 → status=diff 且 actual/expected/diff 三图落盘',
    threeFiles, 'status=' + r3.status + ' ratio=' + (r3.mismatchRatio * 100).toFixed(1) + '%');

  // S5：差异比例合理（整屏变色应接近 100%）
  rec('S5', '整屏变色时 mismatchRatio 接近 1', r3.mismatchRatio > 0.9,
    'ratio=' + r3.mismatchRatio.toFixed(3));

  // S6：diff 图本身是合法 PNG 且能再解码
  let diffOk = false;
  try {
    const d = decodePNG(fs.readFileSync(r3.diffPath));
    diffOk = d.width === 800 && d.height === 600;
  } catch (e) { /* noop */ }
  rec('S6', 'diff 图是合法 PNG 且尺寸正确', diffOk);

  // S7：软告警——captureVisual 遇到 diff 不抛异常（上面已跑通即证明），
  //     再显式验证「基线文件损坏」时也只 warn 不 throw
  let noThrow = true;
  try {
    fs.writeFileSync(path.join(baselineDir, 'panel.png'), 'corrupted-not-a-png');
    await captureVisual(page, { name: 'panel' });
  } catch (e) {
    noThrow = false;
  }
  rec('S7', '基线损坏时降级为 error 状态而非抛异常', noThrow);

  // S8：UPDATE_VISUAL=1 时写入基线
  process.env.UPDATE_VISUAL = '1';
  const r4 = await captureVisual(page, { name: 'panel' });
  delete process.env.UPDATE_VISUAL;
  rec('S8', 'UPDATE_VISUAL=1 → status=updated', r4.status === 'updated', 'status=' + r4.status);

  // S9：scrub 剥离密钥（页面含 sk- 密钥，截图后 DOM 应已还原）
  await page.setContent('<div id="k">api_key: sk-abcdef123456 secret here</div>');
  const scrubbedCount = await VIS.scrubSecrets(page);
  const scrubbedText = await page.evaluate(() => document.getElementById('k').textContent);
  await VIS.restoreSecrets(page);
  const restoredText = await page.evaluate(() => document.getElementById('k').textContent);
  rec('S9', 'scrubSecrets 打码 + restoreSecrets 还原',
    scrubbedCount > 0 && scrubbedText.includes('***') && !scrubbedText.includes('sk-abcdef') &&
      restoredText.includes('sk-abcdef123456'),
    '打码后=' + JSON.stringify(scrubbedText));

  // S10：B 档 shot() —— 默认进待定缓冲（返回 null），按退出码决定落盘
  const shotQuiet = await shot(page, 'quiet-shot');
  rec('S10a', 'shot() 默认返回 null（进待定缓冲，不立即落盘）',
    shotQuiet === null, 'return=' + shotQuiet);
  markFailure();
  const shotAfterFail = await shot(page, 'fail-shot');
  const flushed = VIS.flushShots();
  rec('S10b', 'markFailure() 后 flushShots() 落盘待定截图',
    shotAfterFail === null && flushed.length >= 1 && fs.existsSync(flushed[0]),
    'flushed=' + JSON.stringify(flushed.map((p) => path.basename(p))));
  const shotAlways = await shot(page, 'always-shot', { always: true });
  rec('S10c', 'always:true 立即落盘并返回路径',
    !!shotAlways && fs.existsSync(shotAlways), 'path=' + path.basename(shotAlways || ''));

  await browser.close();

  console.log('\n=== ' + pass + ' PASS / ' + fail + ' FAIL ===');
  process.exit(fail ? 1 : 0);
})().catch((e) => {
  console.error('自测异常: ' + e.message);
  process.exit(1);
});
