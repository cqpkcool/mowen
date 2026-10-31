// 验证【能力自检 · 结果里的文字区域预览】那一族的运行时形状。
//
// 用户口径逐字（2026-10-28 截图）：「增加一个预览按钮，点击能框出图片文字区域」。
// 2026-10-29 用户改了形状（「预览改成弹出式窗体，标注位置错位估计图片被缩放了」）：
// ① 弹出式（挂在能力自检弹窗**内部**的绝对定位层，不回 body）；② 入口按形状给（凡结果带 blocks[].rect）；
// ③ 画不出来时显形但禁用 + title 说明。
//
// 这本套件量的是**静态围栏量不到的那一半**（层序/唯一出处由 static_ocr_preview_fence_test.go 钉）：
//   · 走完真实路径：worker 弹窗 →「工具测试…」→ 选中 image_ocr → 填 path → 执行（真引擎、真图）
//   · 点预览后弹出窗真显形（遮罩不 hidden、窗与图都解码），且**图被 CSS 缩过**（scale<1，否则夹具退化，判红）
//   · 逐枚框的实际矩形 == rect × (clientWidth/naturalWidth)，误差 ≤1.5px —— 这是这条承诺的全部
//   · 「显形」一律用 elementFromPoint 中点回问（rect/clientHeight 量不到遮挡，见 memory 那两条）
//   · 这一族没往层序里插东西：overlay/frame/box 的 computed z-index 必须全是 auto
//   · 三条收口各一格：再点一次 / ✕ / 点遮罩；Esc 只收预览、第二下才收宿主；关宿主不顺带留一扇旧预览
//   · 失败结果与非矩形结果都不许弹出一扇能点的预览
//
// 引擎不在（模型没配）时，几何那几格判「不适用」而不是 FAIL（E2E 判定三态口径 R-21）：
// 判据不成立时走可见性那一档，别把本机环境当产品回归。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_cap_ocr_preview.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8482').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];
const IMG = 'cap_ocr_preview.png';   // 真桌面截图（含 8 行排版过的字）
const TXT = 'cap_ocr_preview.txt';   // 非图片：拿它造一次执行失败
const FIXTURE = path.resolve(__dirname, '..', 'src', 'internal', 'engine', 'onnx', 'testdata', 'desktop_1080.png');

function api(suffix) { return BASE + '/api/ai/workers/' + WID + suffix; }

async function json(url) {
  const r = await fetch(url);
  const t = await r.text();
  try { return { status: r.status, j: JSON.parse(t) }; } catch (e) { return { status: r.status, j: null, raw: t }; }
}

// readPopup 一屏读全：遮罩收着没、stage 里还剩多少内容、宿主窗体还开着没（Esc 两层靠 hostActive 判）。
function readPopup(page) {
  return page.evaluate(() => {
    const o = document.getElementById('ctOcrOverlay');
    const s = document.getElementById('ctOcrStage');
    const m = document.getElementById('capabilityTestModal');
    return {
      hidden: !!o && o.hidden,
      html: s ? s.innerHTML.length : -1,
      hostActive: !!m && m.classList.contains('active')
    };
  });
}

// openCapabilityModal 从员工弹窗再进一次「能力自检」（关窗那几格把宿主关了，要重新打开）。
async function openCapabilityModal(page) {
  await page.waitForFunction(() => {
    const w = document.getElementById('modalWorker');
    return w && !w.hidden;
  }, null, { timeout: 8000 });
  await page.click('#btnWorkerToolTest');
  await page.waitForSelector('#capabilityTestModal.active', { timeout: 8000 });
}

// pickOcrTool 选中 image_ocr 并切到 JSON 模式：重开窗后列表会整体重渲染，选中态要重新给一遍。
async function pickOcrTool(page) {
  await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 0, null, { timeout: 15000 });
  let picked = false;
  for (let i = 0; i < 3 && !picked; i++) {
    picked = await page.evaluate((name) => {
      const it = Array.from(document.querySelectorAll('#ctList .ct-list-item'))
        .find(li => li.getAttribute('data-name') === name);
      if (!it) return false;
      it.click();
      return true;
    }, 'image_ocr');
    if (!picked) { await page.click('#ctExpandAll'); await page.waitForTimeout(250); }
  }
  if (!picked) throw new Error('重开窗体后列表里找不到 image_ocr');
  await page.waitForSelector('#ctDetailName', { timeout: 8000 });
  await page.click('.ct-mode-btn[data-mode="json"]');
  await page.waitForSelector('#ctArgs', { state: 'visible', timeout: 8000 });
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  if (!fs.existsSync(FIXTURE)) {
    console.error('缺夹具 ' + FIXTURE + '（先跑 node src/internal/engine/onnx/testdata/gen_fixture.js 生成）');
    process.exitCode = 2; return;
  }

  // ── 夹具进 worker 工作目录（与工具的 resolveInputFile 同一个根，所以 path 只写文件名）
  const dir = await json(api('/files?path=.'));
  const workingDir = dir.j && dir.j.data && dir.j.data.workingDir;
  if (!workingDir || !fs.existsSync(workingDir)) {
    console.error('拿不到 worker 工作目录: ' + JSON.stringify(dir).slice(0, 300));
    process.exitCode = 2; return;
  }
  fs.writeFileSync(path.join(workingDir, IMG), fs.readFileSync(FIXTURE));
  fs.writeFileSync(path.join(workingDir, TXT), Buffer.from('hello', 'utf8'));

  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 真实入口：员工弹窗 → 能力栏 →「工具测试…」
    await page.click('#btnEditEmployee');
    await page.waitForSelector('#modalWorker:not([hidden])', { timeout: 8000 });
    await page.click('#modalWorker .wm-cat-item[data-cat="capabilities"]');
    await page.waitForSelector('#btnWorkerToolTest', { state: 'visible', timeout: 8000 });
    await page.click('#btnWorkerToolTest');
    await page.waitForSelector('#capabilityTestModal.active', { timeout: 8000 });
    await page.click('#ctExpandAll');
    await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 10, null, { timeout: 10000 });

    // ── 选中 image_ocr，切 JSON 模式，填 path
    await page.evaluate((name) => {
      const it = Array.from(document.querySelectorAll('#ctList .ct-list-item'))
        .find(li => li.getAttribute('data-name') === name);
      if (!it) throw new Error('工具列表里没有 ' + name);
      it.click();
    }, 'image_ocr');
    await page.waitForSelector('#ctDetailName', { timeout: 8000 });
    await page.click('.ct-mode-btn[data-mode="json"]');
    await page.waitForSelector('#ctArgs', { state: 'visible', timeout: 8000 });

    async function runWith(argsText) {
      await page.evaluate((t) => {
        const ta = document.getElementById('ctArgs');
        ta.value = t;
        ta.dispatchEvent(new Event('input', { bubbles: true }));
      }, argsText);
      await page.evaluate(() => { document.getElementById('ctResult').hidden = true; });
      await page.click('#ctRunOne');
      await page.waitForSelector('#ctResult:not([hidden])', { timeout: 90000 });
      await page.waitForFunction(() => {
        const s = document.getElementById('ctResultStatus');
        return s && s.textContent.indexOf('执行中') < 0;
      }, null, { timeout: 90000 });
      return page.evaluate(() => ({
        status: (document.getElementById('ctResultStatus') || {}).textContent || '',
        ok: document.getElementById('ctResult').classList.contains('ok'),
        body: (document.getElementById('ctResultBody') || {}).textContent || ''
      }));
    }

    const run = await runWith(JSON.stringify({ path: IMG }));
    let parsed = null;
    try { parsed = JSON.parse(run.body); } catch (e) { parsed = null; }
    const blocks = parsed && Array.isArray(parsed.blocks) ? parsed.blocks : null;

    H.check(results, '真实路径跑通：执行成功且结果带 blocks[]',
      run.ok && !!blocks, 'status=' + run.status + ' blocks=' + (blocks ? blocks.length : '无') +
      ' 结果首 160 字=' + run.body.slice(0, 160));

    const engineIn = !!(parsed && parsed.available === true && blocks && blocks.length);
    if (!engineIn) {
      // 判据不成立（本机没配 OCR 模型 / 图上没认 out 字）：几何那几格走「不适用」，与 R-21 同口径。
      const why = !parsed ? '结果不是 JSON' : (parsed.available === false ? '引擎 available=false（模型没配）' : 'blocks 为空');
      H.check(results, '不适用：' + why + ' —— 几何那几格本轮没量（跑法见文件头）', true, why);
    }

    // ── 预览那枚钮：显形 + 真能点着（elementFromPoint 中点回问）
    const btn = await page.evaluate(() => {
      const b = document.getElementById('ctOcrPreview');
      if (!b) return { present: false };
      const r = b.getBoundingClientRect();
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return {
        present: true, hidden: b.hidden, disabled: b.disabled, title: b.title || '',
        text: b.textContent.trim(),
        hitSelf: hit === b, hitTag: hit ? (hit.className || '') + '/' + hit.tagName : 'null'
      };
    });
    H.check(results, '预览那枚钮显形且中点回问就是它自己（不是被谁盖住）',
      btn.present && !btn.hidden && btn.hitSelf, JSON.stringify(btn));
    H.check(results, '画得出来时那枚钮是 enabled 且不带 title（禁用才有理由）',
      btn.present && btn.disabled === false && btn.title === '', JSON.stringify(btn));

    // ── 展开预览（弹出窗）并量几何
    await page.click('#ctOcrPreview');
    await page.waitForFunction(() => {
      const o = document.getElementById('ctOcrOverlay');
      const s = document.getElementById('ctOcrStage');
      const i = s && s.querySelector('img');
      return !!o && !o.hidden && !!i && i.complete;
    }, null, { timeout: 30000 });
    await page.waitForTimeout(300);

    const geo = await page.evaluate(() => {
      const overlay = document.getElementById('ctOcrOverlay');
      const host = document.getElementById('capabilityTestModal');
      const card = document.getElementById('ctResult');
      const stage = document.getElementById('ctOcrStage');
      const frame = stage.querySelector('.ct-ocr-frame');
      const img = frame && frame.querySelector('img');
      if (!img) return { ok: false, reason: 'stage 里没有 img', stageText: (stage.textContent || '').slice(0, 200) };
      const ir = img.getBoundingClientRect(), fr = frame.getBoundingClientRect();
      const or = overlay.getBoundingClientRect(), cr = card.getBoundingClientRect();
      const scale = img.naturalWidth ? img.clientWidth / img.naturalWidth : 0;
      const cx = ir.left + ir.width / 2, cy = ir.top + ir.height / 2;
      const hit = document.elementFromPoint(cx, cy);
      const out = {
        ok: true,
        overlayHidden: overlay.hidden,
        inHost: !!host && host.contains(overlay),
        inCard: !!card && card.contains(overlay),
        overlayCoversCard: or.width >= cr.width - 1 && or.height >= cr.height - 1,
        natural: [img.naturalWidth, img.naturalHeight],
        client: [img.clientWidth, img.clientHeight],
        imgRect: [Math.round(ir.width), Math.round(ir.height)],
        src: img.getAttribute('src'),
        scale,
        hitInStage: !!hit && stage.contains(hit),
        hitTag: hit ? hit.tagName + '.' + (hit.className || '') : 'null',
        zs: { overlay: getComputedStyle(overlay).zIndex, frame: getComputedStyle(frame).zIndex },
        boxes: Array.from(frame.querySelectorAll('.ct-ocr-box')).map((b, i) => {
          const r = b.getBoundingClientRect();
          return {
            i, relLeft: r.left - fr.left, relTop: r.top - fr.top, w: r.width, h: r.height,
            tag: (b.querySelector('.ct-ocr-tag') || {}).textContent || '',
            title: b.getAttribute('title') || '', z: getComputedStyle(b).zIndex
          };
        })
      };
      return out;
    });

    if (!geo.ok) {
      H.check(results, '点预览后弹出窗里真有一张解码出来的图', false, geo.reason + ' stage 文案=' + geo.stageText);
    } else {
      H.check(results, '点预览后弹出窗显形、图真解码（naturalWidth>0）且中点回问落在窗内',
        !geo.overlayHidden && geo.natural[0] > 0 && geo.hitInStage, JSON.stringify(geo).slice(0, 260));
      H.check(results, '预览窗挂在能力自检弹窗内部（不是 body 那一层）、不在结果格里，且盖得住结果卡',
        geo.inHost && !geo.inCard && geo.overlayCoversCard,
        'inHost=' + geo.inHost + ' inCard=' + geo.inCard + ' coversCard=' + geo.overlayCoversCard);
      H.check(results, '取图走 files/raw 那条与工具同源的通道',
        !!geo.src && geo.src.indexOf('/files/raw?path=') > 0 && decodeURIComponent(geo.src).indexOf(IMG) > 0,
        String(geo.src).slice(0, 200));
      // 夹具退化守卫：图没被 CSS 缩小的话，这条量不出「缩放算法」，框与字本来就重合，判据是空的。
      H.check(results, '夹具不退化：图被 CSS 缩过（0.05<scale<0.99），否则这条量不到缩放',
        geo.scale > 0.05 && geo.scale < 0.99, 'scale=' + geo.scale.toFixed(4) +
        ' natural=' + geo.natural.join('x') + ' client=' + geo.client.join('x'));

      if (engineIn) {
        const worst = [];
        blocks.forEach((b, i) => {
          const got = geo.boxes[i];
          if (!got) { worst.push('#' + (i + 1) + ' 没画出来'); return; }
          const e = [
            Math.abs(got.relLeft - b.rect.x * geo.scale),
            Math.abs(got.relTop - b.rect.y * geo.scale),
            Math.abs(got.w - b.rect.w * geo.scale),
            Math.abs(got.h - b.rect.h * geo.scale)
          ];
          const mx = Math.max.apply(null, e);
          if (mx > 1.5) worst.push('#' + (i + 1) + ' 偏差 ' + mx.toFixed(2) + 'px（期望 ' +
            [b.rect.x, b.rect.y, b.rect.w, b.rect.h].map(v => (v * geo.scale).toFixed(1)).join('/') +
            ' 实测量 ' + [got.relLeft, got.relTop, got.w, got.h].map(v => v.toFixed(1)).join('/') + '）');
        });
        H.check(results, '逐枚框的矩形 == rect × 显示系数（≤1.5px，枚数 ' + blocks.length + '）',
          geo.boxes.length === blocks.length && worst.length === 0,
          worst.slice(0, 3).join(' | ') || '全部 ' + blocks.length + ' 枚对上');
        H.check(results, '每枚框带序号角标，且 title 里带上标号与那块文字',
          geo.boxes.every((g, i) => g.tag === String(i + 1) && g.title.indexOf('#' + (i + 1)) === 0 &&
            String(blocks[i].text || '').slice(0, 4).length > 0 && g.title.length > ('#' + (i + 1)).length),
          JSON.stringify(geo.boxes.slice(0, 2).map(g => [g.tag, g.title.slice(0, 28)])));
      }
      H.check(results, '这一族没往层序里插东西：overlay/frame/box 的 computed z-index 全是 auto',
        geo.zs.overlay === 'auto' && geo.zs.frame === 'auto' && geo.boxes.every(b => b.z === 'auto'),
        JSON.stringify(geo.zs) + ' box z=' + Array.from(new Set(geo.boxes.map(b => b.z))).join(','));

      // ── 收口一：窗开着时那枚钮被遮罩盖住（用户可达的收口是 ✕ / 遮罩 / Esc），程序化再点一次能开关
      const covered = await page.evaluate(() => {
        const o = document.getElementById('ctOcrOverlay');
        const b = document.getElementById('ctOcrPreview');
        const r = b.getBoundingClientRect();
        const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
        return { covered: !!hit && o.contains(hit), hitTag: hit ? hit.tagName + '.' + (hit.className || '') : 'null' };
      });
      H.check(results, '窗开着时预览钮被遮罩盖住（弹出式：收口走 ✕ / 遮罩 / Esc，不再靠再点同一枚钮）',
        covered.covered, JSON.stringify(covered));
      await page.evaluate(() => document.getElementById('ctOcrPreview').click());
      await page.waitForTimeout(200);
      let folded = await readPopup(page);
      H.check(results, '开关分支仍成立：程序化再点一次预览，遮罩收起并清空 stage（不留第二张图）',
        folded.hidden && folded.html === 0, JSON.stringify(folded));

      // ── 收口二：标题条那枚 ✕（svg 子节点，按下去 e.target 是 <line>）
      await page.click('#ctOcrPreview');
      await page.waitForFunction(() => !document.getElementById('ctOcrOverlay').hidden, null, { timeout: 8000 });
      await page.click('#ctOcrClose');
      await page.waitForTimeout(150);
      folded = await readPopup(page);
      H.check(results, '点 ✕ 收窗（按到的是 svg 里的线也能收）',
        folded.hidden && folded.html === 0, JSON.stringify(folded));

      // ── 收口三：点遮罩（窗外的黑边）
      await page.click('#ctOcrPreview');
      await page.waitForFunction(() => !document.getElementById('ctOcrOverlay').hidden, null, { timeout: 8000 });
      const pad = await page.evaluate(() => {
        const o = document.getElementById('ctOcrOverlay');
        const r = o.getBoundingClientRect();
        const x = r.left + 6, y = r.top + 6;
        const hit = document.elementFromPoint(x, y);
        return { x, y, self: hit === o, tag: hit ? hit.tagName + '.' + (hit.className || '') : 'null' };
      });
      await page.mouse.click(pad.x, pad.y);
      await page.waitForTimeout(150);
      folded = await readPopup(page);
      H.check(results, '点遮罩（窗外那圈黑边）收窗，且那块确实是遮罩自己',
        pad.self && folded.hidden && folded.html === 0, JSON.stringify({ pad, folded }));
    }

    // ── 执行失败的结果不许留一枚能点的预览（弹出窗同批收掉，stage 也要空）
    const bad = await runWith(JSON.stringify({ path: TXT }));
    const afterBad = await page.evaluate(() => {
      const b = document.getElementById('ctOcrPreview');
      const o = document.getElementById('ctOcrOverlay');
      return { hidden: b.hidden, disabled: b.disabled, popupHidden: o.hidden, stageHtml: document.getElementById('ctOcrStage').innerHTML.length };
    });
    H.check(results, '失败结果（非图片 path）：预览钮整枚收着、弹出窗也收着且已清空',
      !bad.ok && afterBad.hidden && afterBad.popupHidden && afterBad.stageHtml === 0,
      'status=' + bad.status + ' ' + JSON.stringify(afterBad));

    // ── 那条「禁用必须有理由」的不变量（本轮真机大概率走不到：见文件头）
    const inv = await page.evaluate(() => {
      const b = document.getElementById('ctOcrPreview');
      const reasons = [
        '这次没传 path（走的是屏幕截图），工作目录里没有源图可指路',
        '当前是还没保存的 worker：取图通道按 worker 认工作目录'
      ];
      if (!b.disabled) return { disabled: false, ok: true };
      return { disabled: true, ok: reasons.indexOf(b.title) >= 0, title: b.title };
    });
    H.check(results, '不变量：那枚钮一旦禁用，title 必须是两条理由之一（灰而无理由＝按钮坏了）',
      inv.ok, JSON.stringify(inv));

    // ── 收口四：宿主关窗时预览同批收掉（窗开着时 ✕ 被遮罩盖着，只能程序化走同一条点击链）
    await runWith(JSON.stringify({ path: IMG }));
    await page.click('#ctOcrPreview');
    await page.waitForFunction(() => !document.getElementById('ctOcrOverlay').hidden, null, { timeout: 8000 });
    await page.evaluate(() => document.getElementById('ctClose').click());
    await page.waitForTimeout(200);
    const closedByX = await readPopup(page);
    H.check(results, '宿主关窗时预览窗同批收起并清空（关宿主不许留一扇旧预览）',
      !closedByX.hostActive && closedByX.hidden && closedByX.html === 0, JSON.stringify(closedByX));

    // ── 收口五：Esc 两层（重开一次窗体再验；同一键一把全关就是坏的）
    await openCapabilityModal(page);
    await pickOcrTool(page);
    await runWith(JSON.stringify({ path: IMG }));
    await page.click('#ctOcrPreview');
    await page.waitForFunction(() => !document.getElementById('ctOcrOverlay').hidden, null, { timeout: 8000 });
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);
    const esc1 = await readPopup(page);
    H.check(results, 'Esc 第一下只收预览窗，宿主窗体还开着',
      esc1.hidden && esc1.hostActive, JSON.stringify(esc1));
    await page.keyboard.press('Escape');
    await page.waitForFunction(() => !document.getElementById('capabilityTestModal').classList.contains('active'), null, { timeout: 8000 });
    const esc2 = await readPopup(page);
    H.check(results, 'Esc 第二下才收宿主窗体，且预览窗仍是收着的',
      !esc2.hostActive && esc2.hidden, JSON.stringify(esc2));

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    for (const name of [IMG, TXT]) { try { fs.unlinkSync(path.join(workingDir, name)); } catch (e) {} }
    await H.finish(results, browser);
  }
})();
