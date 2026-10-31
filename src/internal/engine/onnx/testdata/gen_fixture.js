// 生成 OCR 管线的实测夹具：一枚 1920x1080 的「桌面应用截图」+ 逐行真值 JSON。
//
// 为什么用真浏览器渲染，而不是在 Go 里画假字：判据要能证明「这管线在真机上认得出人看得见的字」，
// 假字（竖条、色块）检不检得出来与模型没关系，钉它的数字等于钉一次运气（见 yolo_model_fence_test.go
// 那条「不钉检出多少个框」的同款理由）。这里每一行的文本与矩形都由 Chrome 按 CSS 真实排版算出来，
// 于是「第 12px 那行检不出来」是产品的事实，不是夹具的发明。
//
// 跑法（仓库根，Node 的 playwright-core 从 workspace/node_modules 解析）：
//   node src/internal/engine/onnx/testdata/gen_fixture.js
// 产物两份，都在同目录：desktop_1080.png（喂给引擎的图）与 desktop_1080.json（真值）。
// 两份必须一起提交：JSON 里的矩形是页面当场量的，不是手写的。
const { chromium } = require('playwright-core');

const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const OUT_DIR = __dirname;

// 每行一枚：字号（px，DPR=1 时即物理像素）与文本。字号从 11 起往下探检测的分辨率下限。
const LINES = [
  { size: 24, text: '数据分析工作台' },
  { size: 20, text: '今日新增任务 128 条' },
  { size: 16, text: 'The quick brown fox jumps over the lazy dog 1234567890' },
  { size: 14, text: '模型配置 · 推理引擎与并发度' },
  { size: 13, text: '识别结果将写入工作目录下的 output 文件夹' },
  { size: 12, text: '请确认数据根路径与端口占用情况后再启动服务' },
  { size: 12, text: '异常项：3 个节点缺少必填参数' },
  { size: 11, text: '版本号 v3.14.2 构建时间 2026-10-28 07:41' },
];

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
  // 行高取 1、文本套在 span 里：getBoundingClientRect 量到的才是**字形盒**。
  // 块级 div 的宽等于容器宽、高等于 line-height，量它会把真值写成 1060x43 那种假数。
  const rows = LINES.map((l, i) =>
    `<div style="font-size:${l.size}px;line-height:1;` +
    `margin:0 ${(i % 3) * 8}px ${(i % 3) * 8}px ${40 + (i % 3) * 26}px;` +
    `white-space:nowrap;color:#1f2328;"><span id="l${i}">${escapeHtml(l.text)}</span></div>`).join('\n');
  await page.setContent(`<!doctype html><meta charset="utf-8"><style>
    html,body{margin:0;padding:0;background:#ffffff;color:#1f2328;
      font-family:"Microsoft YaHei","Segoe UI",Arial,sans-serif;}
    .card{position:absolute;left:120px;top:120px;width:1100px;padding:26px 30px;
      background:#f6f8fa;border:1px solid #d0d7de;border-radius:8px;}
    .side{position:absolute;left:1400px;top:120px;width:420px;padding:20px;background:#fff;
      border:1px solid #d0d7de;}
  </style>
  <div class="card">${rows}</div>
  <div class="side"><div style="font-size:15px;line-height:1;"><span id="s0">侧栏：运行队列</span></div>
  <div style="font-size:12px;line-height:1;margin-top:16px;"><span id="s1">排队中 7 个任务，最长等待 42 秒</span></div>
  <div style="font-size:12px;line-height:1;margin-top:16px;"><span id="s2">已取消：手动停止的任务不会自动推送</span></div></div>`);
  await page.waitForTimeout(400);

  const boxes = await page.evaluate(() =>
    [...document.querySelectorAll('span[id]')]
      .map(el => {
        const r = el.getBoundingClientRect();
        return {
          text: el.textContent,
          size: parseFloat(getComputedStyle(el).fontSize),
          x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height),
        };
      }));
  const shot = await page.screenshot({ type: 'png' });
  require('fs').writeFileSync(OUT_DIR + '/desktop_1080.png', shot);
  require('fs').writeFileSync(OUT_DIR + '/desktop_1080.json',
    JSON.stringify({ width: 1920, height: 1080, lines: boxes }, null, 2), 'utf8');
  console.log('fixture lines=' + boxes.length + ' pngBytes=' + shot.length);
  await browser.close();
})().catch(e => { console.error(e); process.exit(1); });

// 只用于把夹具文本里的尖括号与 & 转义成 HTML；当前 LINES 没有这些字符，留着是给后人加行时用。
function escapeHtml(s) {
  return s.replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
}
