// ============================================================ 能力自检 · 结果里的文字区域预览（弹出式）
//
// 为什么单独一个分片：13-capability-selftest.js 已经 919 行，贴着 1,000 行体量围栏
// （repo_size_fence_test.go），与 13c 同一个理由另放。
//
// 用户口径（2026-10-28 截图）：「增加一个预览按钮，点击能框出图片文字区域」。
// 2026-10-29 同一位用户改了形状：「预览改成弹出式窗体，标注位置错位估计图片被缩放了」——
// 于是 ① 从「就地画在结果格里」改成「宿主内部的弹出窗」，②③（按形状给入口、画不出来显形但禁用）
// 一字未动。框错位的**根因不在这一层**：远程视觉模型回的是 0..1000 归一化坐标，被当像素用了；
// 换算落在 engine/ocr_reply_rect.go（三处 OCR 消费者共用），这里只认「原图像素」这一种货币。
//
// 三条形状约束（改之前先看清自己会撞哪一条）：
// ① 层序零新增：弹层挂在这个宿主**内部**（#capabilityTestModal 是 .fullscreen-modal 9999 那一档），
//    绝对定位 + 排在 .modal-body 之后就能压住它，CSS 里一个 z-index 都不写。要是谁改成往 body 上
//    挂一层新遮罩，就得回 static_dialog_ceiling_fence_test.go 那条全称判据里登记。
// ② rect 是**原图像素**（top-left 原点 + 宽高为延伸量，见 engine.TextBlock），不是归一值也不是
//    显示像素。缩放只有一处算法（capOcrScale）：图按视口上限等比缩放，框跟着同一个数走。
// ③ 取图只走 GET /api/ai/workers/:id/files/raw?path= —— 它与工具层的 resolveInputFile 用的是
//    **同一个** ctx.Resolve，所以「测试时那个 path」与「预览取到的那张图」天然是同一个文件。
//    换任何别的通道（uploads、知识库 media）都会指到别处去。

// capOcrLast 最近一次**真画得出来**的结果：{workerId, path, blocks}；null＝这次没有可画的。
var capOcrLast = null;
// capLastRun 最近一次执行的入参（由 13 那条执行路写入）：预览要知道 path 与 workerId。
var capLastRun = null;
// capOcrResizeBound 只挂一次 window 的 resize 重画监听（第一次展开时才挂，收着不占）。
var capOcrResizeBound = false;
// capOcrPainted 上一次画出来的 {img, boxes}，resize 之后照原样重算四条边。
var capOcrPainted = null;

/** 认「可预览」那个形状：结果 JSON 里 blocks[] 每一块都带数字 rect{x,y,w,h} 才算。
 *  刻意不按工具名判（用户 2026-10-28 的裁定）—— 第二条产 rect 的工具进来时这里自动长得出入口。 */
function readCapOcrShape(resultText) {
  var d;
  try { d = JSON.parse(resultText); } catch (e) { return null; }
  if (!d || !Array.isArray(d.blocks) || !d.blocks.length) return null;
  var num = function (n) { return typeof n === 'number' && isFinite(n); };
  var all = d.blocks.every(function (b) {
    var r = b && b.rect;
    return !!r && num(r.x) && num(r.y) && num(r.w) && num(r.h);
  });
  return all ? { blocks: d.blocks } : null;
}

/** 原图像素 → 显示像素的唯一换算系数：图按视口上限等比缩放，所以只问「显示宽 ÷ 自然宽」。
 *  naturalWidth 为 0（图没出来）时回 1 —— 那一趟本来就不该画框，这里只求不炸出 NaN。 */
function capOcrScale(img) {
  var nat = img.naturalWidth || 0;
  return nat ? img.clientWidth / nat : 1;
}

/** 一条 rect → 绝对定位盒子的四条边（尺寸带 px，交给 capOcrScale 现算）。 */
function capOcrBoxStyle(r, scale) {
  return { left: r.x * scale, top: r.y * scale, width: r.w * scale, height: r.h * scale };
}

/** 标题条：左边是这次测的那张图的路径，右边是「几处 + 显示比例」。
 *  显示比例对「框为什么错位」是最直观的读数（100% 时框与字本来就必须逐像素重合）；
 *  图还没解码出来时 proportion 无从算起，只报枚数（clientWidth 当「图出来了没」的守卫用）。 */
function setCapOcrHead(img, blocks) {
  setText('#ctOcrName', capOcrLast ? capOcrLast.path : '');
  var pct = Math.round(capOcrScale(img) * 100);
  setText('#ctOcrMeta', img.clientWidth
    ? blocks.length + ' 处 · 显示 ' + pct + '%'
    : blocks.length + ' 处');
}

/** 收起预览窗并清空里面那张图；回 false＝此刻本来就是收着的（Esc 靠它决定要不要退到下一层）。 */
function foldCapOcrPreview() {
  var overlay = $('#ctOcrOverlay');
  var stage = $('#ctOcrStage');
  var wasOpen = !!(overlay && !overlay.hidden);
  if (overlay) overlay.hidden = true;
  if (stage) stage.innerHTML = '';
  capOcrPainted = null;
  return wasOpen;
}

/** 同步「预览」那枚钮：显形按形状给；画不出来的两种理由（没传 path / 无 worker id）要能看见。 */
function syncCapOcrPreview(ok, resultText) {
  var btn = $('#ctOcrPreview');
  foldCapOcrPreview();
  capOcrLast = null;
  if (!btn) return;
  var shape = ok ? readCapOcrShape(resultText) : null;
  btn.hidden = !shape;
  btn.disabled = false;
  btn.removeAttribute('title');
  if (!shape) return;
  var run = capLastRun || {};
  var path = String((run.args && run.args.path) || '').trim();
  var why = '';
  if (!path) why = '这次没传 path（走的是屏幕截图），工作目录里没有源图可指路';
  else if (!run.workerId) why = '当前是还没保存的 worker：取图通道按 worker 认工作目录';
  if (why) { btn.disabled = true; btn.title = why; return; }
  capOcrLast = { workerId: run.workerId, path: path, blocks: shape.blocks };
}

/** 点预览：弹出那扇窗；已经开着就收起（✕ / 点遮罩 / Esc 走同一个收口）。 */
function toggleCapOcrPreview() {
  var overlay = $('#ctOcrOverlay');
  var stage = $('#ctOcrStage');
  if (!overlay || !stage || !capOcrLast) return;
  if (foldCapOcrPreview()) return;
  var frame = document.createElement('div');
  frame.className = 'ct-ocr-frame';
  var img = document.createElement('img');
  img.alt = capOcrLast.path;
  setCapOcrHead(img, capOcrLast.blocks);
  img.addEventListener('error', function () {
    // 用户已经把这扇窗收起了就别再弹回来（图是异步的，失败可能晚到）。
    if (overlay.hidden) return;
    // 取不到图要说人话：这一条通道只放行图片扩展名、30MB 以内，且 path 按 worker 工作目录解析。
    stage.innerHTML = '';
    setText('#ctOcrStage', '图取不到：' + capOcrLast.path + '（files/raw 只放行图片扩展名、上限 30MB，路径按当前 worker 的工作目录解析）');
    setText('#ctOcrMeta', '');
  });
  img.addEventListener('load', function () {
    if (overlay.hidden) return;
    setCapOcrHead(img, capOcrLast.blocks);
    paintCapOcrBoxes(frame, img, capOcrLast.blocks);
  });
  frame.appendChild(img);
  stage.appendChild(frame);
  overlay.hidden = false;
  img.src = API + '/' + encodeURIComponent(capOcrLast.workerId)
    + '/files/raw?path=' + encodeURIComponent(capOcrLast.path);
  if (!capOcrResizeBound) {
    capOcrResizeBound = true;
    window.addEventListener('resize', relayoutCapOcrBoxes);
  }
}

/** 逐枚点名画框：序号角标常驻，文字与置信度挂在 title 上（hover 才要，不占地方）。 */
function paintCapOcrBoxes(frame, img, blocks) {
  var scale = capOcrScale(img);
  frame.querySelectorAll('.ct-ocr-box').forEach(function (n) { n.remove(); });
  blocks.forEach(function (b, i) {
    var s = capOcrBoxStyle(b.rect, scale);
    var box = document.createElement('div');
    box.className = 'ct-ocr-box';
    box.style.left = s.left + 'px';
    box.style.top = s.top + 'px';
    box.style.width = s.width + 'px';
    box.style.height = s.height + 'px';
    box.title = '#' + (i + 1) + (b.confidence == null ? '' : ' 置信 ' + b.confidence)
      + ' · ' + String(b.text || '');
    var tag = document.createElement('span');
    tag.className = 'ct-ocr-tag';
    tag.textContent = String(i + 1);
    box.appendChild(tag);
    frame.appendChild(box);
  });
  capOcrPainted = { frame: frame, img: img, blocks: blocks };
}

/** 视口变了（窗口缩放、壳层切换全屏）图会重新等比缩放，框与标题里的比例都要跟着重算。 */
function relayoutCapOcrBoxes() {
  var p = capOcrPainted;
  if (p && p.img.clientWidth) {
    paintCapOcrBoxes(p.frame, p.img, p.blocks);
    setCapOcrHead(p.img, p.blocks);
  }
}
