// 断言：上传格那四种文档（HTML / PDF / Word / PPT）在真服务 + 真磁盘 + 真模型替身上各走各的路，
// 每一份都真的产出一份**能渲染的 HTML 模板 + 配套数据 JSON**（2026-10-23 上传格扩格式后新增）。
//
// 与 verify_resume_tpl_upload.js 的分工：那一套量的是**面板那一层**（表单形状、同步等待、
// 传完即选中、删除、档位两分）；这一套量的是**文档类型那一层**——
// 同一个按钮接进来的四种字节，走的是四条不同的「转成 HTML」的路，而那四条路只有真进程跑得出结果：
//   · Go 侧的路由单测（tplimport/source_test.go）量的是「哪一枚扩展名走哪条路」，量不到
//     「这份真 PDF 转出来的图能不能进请求」「这份真 pptx 转出来的 HTML 会不会大到被整理那趟拒掉」；
//   · 跨语言围栏量的是键名与接线，量不到「传 PDF 时模型真的收到了几张图」——
//     那一格若漂成 0（退化成不带图发一次），界面上完全看不出来，而模型就只能凭文件名编一份 HTML。
//
// 每一类文档八条断言，四条公共牙：
//   1. HTTP 200 且回包 kind 对（这一趟认成了哪一类文档）；
//   2. kindDesc 念的是这一类该走的那条路（传 PDF 却念「原样采用」＝路由漂了）；
//   3. 替身那一侧：带图张数符合这一类该有的形状（只有 PDF > 0）；
//   4. 原文档那枚源串在模型输入里的**在/不在**符合这一类该有的形状
//      （HTML/Word/PPT 三条把文字排进了 HTML，所以搜得到；PDF 给的是图，搜不到）；
//   5. 盘上真的一对文件（<id>.html + <id>.json）落在全局模板库（<数据根>/template/）下；
//   6. 落盘的模板是一份**正常的 HTML 模板**：有 <html、有 {{. 引用、有替身那份标记串；
//   7. 落盘的模板**不是**原文档（不含源串、不含 base64）——原样落盘＝整理那一趟没生效；
//   8. 预览接口拿它渲染，输出里能找到配套数据那个人的姓名（模板真的渲得出内容，不是一副空壳）。
//
// 收尾一段进真浏览器：面板里四份都列得出来、逐一点选都能渲出同一个人，
// 这样「上传 → 生成模板」这一段才算接到用户真正会用的那条路上。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
const fs = require('fs');
const path = require('path');
const H = require('./lib/harness.js');
// 替身那份剧本的常量从它自己那儿取（标记串、姓名、还原那一趟的答复）：
// 两侧共用一份，抄第二份就会漂——「断言里换了个姓名，于是永远验不到真落盘的那一份」。
const FK = require('./fake_llm_resume_kinds.js');
// 夹具生成器也是现成的（make_pdf / make_docx / make_pptx）：
// 断言要的期望值（源串、页数）必须与文件内容同源，抄一份现成文件进仓库就成了第二把尺子。
const { makePdf } = require('./lib/make_pdf.js');
const { makeDocx } = require('./lib/make_docx.js');
const { makePptx } = require('./lib/make_pptx.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WS = process.env.MOWEN_E2E_WS;
// ROOT＝数据根。2026-10-24 起模板库不再按员工分家：新增模板落在 **<数据根>/template/**，
// 不再在该员工工作目录下（还指工作目录的那一次会把「改址成功」读成「盘上什么都没落」）。
const ROOT = process.env.MOWEN_E2E_ROOT;
const WID = process.argv[2];
const FAKE_BASE = 'http://127.0.0.1:' + (process.env.MOWEN_FAKE_PORT || '8452');

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

// ─────────────────────────────── 四类夹具 ───────────────────────────────
// 每一类带一枚只属于自己的源串：它出现在**原文档**里，用来认「整理那一趟有没有真的动手」
// （盘上若还带着它，说明原文被原样落盘）。PDF 那一枚特殊：它是画在页面上的字，
// 本地不抽文本层，所以它**搜不到**才是这一类该有的形状。
const DOCS = [
  {
    key: 'html', file: 'kinds-html.html', kind: 'html',
    srcMark: 'SOURCE-HTML-ONLY-7740',
    // 原样采用：模型看得见原文里那串字。
    srcInModelInput: true,
    // 源串**允许**留在盘上吗：HTML 那一趟是原样采用没错，但落盘的是整理出来的模板，
    // 原文被改写成模板语法 ⇒ 仍不许带着源串（这一条四类一致，是「整理有效」的公共牙）。
    bytes: Buffer.from('<!DOCTYPE html><html><head><meta charset="utf-8"></head><body>'
      + '<h1>周知远的简历</h1><p>后端工程师</p>'
      + '<p>' + 'SOURCE-HTML-ONLY-7740' + '</p></body></html>', 'utf8'),
    routeNeedle: '原样',
  },
  {
    key: 'pdf', file: 'kinds-pdf.pdf', kind: 'pdf',
    srcMark: 'SOURCE-PDF-ONLY-6639',
    // 走的是页面图：模型手上没有这一串字（它只有画），所以这一格期望 false，
    // 而**图**必须 >0 —— 两格合起来才是「PDF 真的按图走」这件事的全部证据。
    srcInModelInput: false,
    bytes: makePdf({ pages: [{ w: 595, h: 842, lines: [
      { text: 'SOURCE-PDF-ONLY-6639', x: 60, y: 90, size: 20 },
      { text: 'SENIOR FRONTEND ENGINEER', x: 60, y: 130, size: 12 },
    ] }] }),
    routeNeedle: '逐页转成图片',
  },
  {
    key: 'docx', file: 'kinds-word.docx', kind: 'docx',
    srcMark: 'SOURCE-DOCX-ONLY-4417',
    srcInModelInput: true,
    bytes: makeDocx([{ text: '周知远的简历', level: 0 }, { text: '后端工程师' },
      { text: 'SOURCE-DOCX-ONLY-4417' }]),
    routeNeedle: 'Word',
  },
  {
    key: 'pptx', file: 'kinds-deck.pptx', kind: 'pptx',
    srcMark: 'SOURCE-PPTX-ONLY-5528',
    srcInModelInput: true,
    bytes: makePptx({
      canvasPt: [960, 540],
      slides: [{ shapes: [
        { name: '标题', ph: 'title', x: 60, y: 40, w: 600, h: 80, geom: 'rect',
          fill: 'FFCC00', text: 'SOURCE-PPTX-ONLY-5528', sz: 28, bold: true },
        { name: '正文', x: 60, y: 160, w: 600, h: 120, geom: 'rect',
          fill: 'FFFFFF', text: '后端工程师', sz: 18 },
      ] }],
    }),
    routeNeedle: '演示文稿',
  },
];

// 模板库根：2026-10-27「work 一圈」之后是 <数据根>/work/template（真出处 render.go 那句
// filepath.Join(baseDir, common.WorkDirName, common.TemplateDirName)）。指回根层那一版不是红，
// 是假绿——读不到的文件照样「不存在」，落盘与删除那几格一起失去牙齿。
const diskDir = () => path.join(ROOT, 'work', 'template');
const readDisk = p => { try { return fs.readFileSync(p, 'utf8'); } catch (e) { return ''; } };
const exists = p => { try { fs.accessSync(p); return true; } catch (e) { return false; } };

// ─────────────────────────────── 替身账本 ───────────────────────────────
async function fakeCalls() {
  try {
    const r = await fetch(FAKE_BASE + '/__log');
    return ((await r.json()).calls) || [];
  } catch (e) {
    return [];
  }
}
async function fakeReset() {
  try { await fetch(FAKE_BASE + '/__reset', { method: 'POST' }); return true; } catch (e) { return false; }
}

// ─────────────────────────────── 上传 ───────────────────────────────
// 走真 multipart（不是 JSON）：这一格的入口就是 multipart，apeut 换编码就量不到
// 「Content-Type 解析」「单份限制」那两道闸。Node 的 fetch + FormData 是这一侧唯一能用的手。
async function upload(doc, name) {
  const fd = new FormData();
  fd.append('files', new Blob([doc.bytes]), doc.file);
  fd.append('prompt', '按这份文档的版式整理');
  // 模板名那一格（2026-10-24）：留空时不带这一字段，后端回落成文件名去扩展名。
  if (name) fd.append('name', name);
  const res = await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop/template-library/uploads', {
    method: 'POST', body: fd,
  });
  let j = null;
  try { j = await res.json(); } catch (e) { j = null; }
  return { status: res.status, j: j };
}

// 预览：回的是模板**原有样式**（模板字节原样，不执行任何数据，2026-10-26 用户裁定）。
async function preview(id) {
  const res = await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop/template-library/preview', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ template: id, data: '' }),
  });
  let j = null;
  try { j = await res.json(); } catch (e) { j = null; }
  const d = (j && j.data) || {};
  return { status: res.status, html: String(d.html || ''), dataUsed: String(d.dataUsed || '') };
}

// ─────────────────────────────── 面板（真浏览器） ───────────────────────────────
async function openNodeModal(page, nid) {
  await page.evaluate(id => {
    const el = document.querySelector('.rf-canvas-modal .rf-cnode[data-nid="' + id + '"]');
    if (!el) return;
    const r = el.getBoundingClientRect();
    ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click'].forEach(t => {
      const E = t.indexOf('pointer') === 0 ? PointerEvent : MouseEvent;
      el.dispatchEvent(new E(t, { bubbles: true, cancelable: true, clientX: r.left + 48, clientY: r.top + 8, button: 0 }));
    });
  }, nid);
  await page.waitForTimeout(350);
  const clicked = await page.evaluate(id => {
    const btn = document.querySelector('.rf-cv-side [data-cv="edit-node"][data-nid="' + id + '"]');
    if (!btn) return false;
    btn.click();
    return true;
  }, nid);
  if (!clicked) return false;
  await page.waitForSelector('.rf-node-modal .wm-cat-item', { timeout: 10000 });
  await page.waitForTimeout(200);
  return true;
}

async function enterTplCat(page) {
  const shown = await page.evaluate(() => {
    const cat = document.querySelector('.rf-node-modal .wm-cat-item[data-cat="resume-tpl"]');
    if (!cat || cat.classList.contains('hidden')) return false;
    cat.click();
    return true;
  });
  if (!shown) return false;
  await page.waitForSelector('#alRtpHost .resume-tpl-panel', { timeout: 10000 });
  await page.waitForTimeout(1200);
  return true;
}

// 面板那一格：列表 + 选中 + 预览 iframe 里有没有那个人。
const readPanel = (name) => {
  const host = document.querySelector('#alRtpHost');
  const items = Array.prototype.slice.call(host.querySelectorAll('.rtp-item'))
    // 行尾那枚「内置/我的」胶囊 2026-10-24 随 IDEA 形状撤掉，分类改读 data-builtin（右键菜单的唯一类型判据）。
    .map(li => ({ id: li.getAttribute('data-rtp-list'), builtin: li.getAttribute('data-builtin') === '1' }));
  const on = host.querySelector('.rtp-item.on');
  const frame = host.querySelector('.rtp-iframe');
  let txt = '';
  try { txt = frame && frame.contentDocument && frame.contentDocument.body ? frame.contentDocument.body.innerText : ''; } catch (e) { txt = ''; }
  return {
    ids: items.map(x => x.id),
    mine: items.filter(x => !x.builtin).map(x => x.id),
    on: on ? on.getAttribute('data-rtp-list') : '',
    hasName: txt.indexOf(name) >= 0,
    // 字面占位引用在不在——「预览回模板原有样式（不执行）」的身份（2026-10-26 用户裁定）。
    // 量 srcdoc 属性而不是渲染后的 textContent：浏览器会把未配对的 {{if}} 指令当裸标签吞掉，
    // 属性里那份才是后端交回的字节。
    hasLiteralRef: (((frame && frame.getAttribute('srcdoc')) || '').indexOf('{{.') >= 0),
    srcdocLen: ((frame && frame.getAttribute('srcdoc')) || '').length,
  };
};

// 那张上传表单的读数：已选那一行（写了什么、有没有那枚把手、把手现在念什么）、
// 提交钮（禁用不禁用、转圈露没露、文案是什么）、底下那句回执。
// ⚠ 转圈那两格按 getComputedStyle 量、不按 hidden 属性量：这一族的老错就是
//   「元素自带 display，把 hidden 顶掉了」，只查属性量不出来（本项目没有全局 [hidden] 兜底）。
const readForm = () => {
  const host = document.querySelector('#alRtpHost');
  const q = s => host.querySelector(s);
  const line = q('[data-rtp="picked"]');
  const x = q('[data-rtp="upclear"]');
  const go = q('[data-rtp="upgo"]');
  // ⚠ 转圈与文案挂的是 data-rtpgo（不是 data-rtp）：这一片的点击委托靠 closest('[data-rtp]')，
  //   里面那两枚若也叫 data-rtp，点在按钮文字上的那一下就被它们截住，按钮变成「点了没反应」。
  const spin = q('[data-rtpgo="spin"]');
  const gotext = q('[data-rtpgo="text"]');
  const notice = q('[data-rtp="notice"]');
  const nm = q('input[data-rtp="tplname"]');
  return {
    picked: line ? line.textContent : '',
    name: nm ? nm.value : null,
    hasClear: !!x,
    clearText: x ? x.textContent : '',
    goDisabled: go ? !!go.disabled : null,
    goText: gotext ? gotext.textContent : '',
    spinShown: !!(spin && !spin.hidden && getComputedStyle(spin).display !== 'none'),
    notice: notice ? notice.textContent : '',
  };
};

// 点开那张上传录入表单。入口 2026-10-24 起只有列表空白处的右键「新建模板」一条
// （栏顶那枚常驻「+」按同一批裁定整撤）。走真 contextmenu 事件而不是直接改状态：
// 这一栏的操作件全住在这枚共用菜单里，直接调函数就把「事件有没有接上」「条目给没给」跳过了。
async function openUploadPop(page) {
  const opened = await page.evaluate(() => {
    const el = document.querySelector('#alRtpHost .rtp-items');
    if (!el) return false;
    const r = el.getBoundingClientRect();
    el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: r.left + 6, clientY: r.top + r.height / 2 }));
    const item = document.querySelector('.ui-ctx:not([hidden]) [data-ctx-act="newtpl"]');
    if (!item) return false;
    item.click();
    const form = document.querySelector('#alRtpHost .rtp-upload-form');
    return !!form && !form.hidden && form.getBoundingClientRect().height > 0;
  });
  await page.waitForTimeout(150);
  return opened;
}

(async () => {
  let browser = null;
  try {
    if (!BASE || !WID || !WS) {
      console.error('[FATAL] 缺 MOWEN_E2E_BASE / MOWEN_E2E_WS / argv[2]（worker id）');
      process.exit(2);
    }
    if (!(await fakeReset())) {
      console.error('[FATAL] 读不到替身（' + FAKE_BASE + '/__reset）');
      process.exit(2);
    }

    // ── 1. 四类文档各传一次 ──────────────────────────────────────────────
    const landed = {};
    for (const doc of DOCS) {
      await fakeReset();
      const before = (await fakeCalls()).length;
      const up = await upload(doc);
      const j = (up.j && up.j.data) || {};
      const id = ((j.templates || [])[0] || {}).id || '';
      landed[doc.key] = id;

      check('上传 ' + doc.key + ' 成功（HTTP 200，不是被判据挡回的 400）',
        up.status === 200 && up.j && up.j.ok === true,
        JSON.stringify({ status: up.status, msg: up.j && up.j.message }));
      check('回包 kind 认成了 ' + doc.kind, j.kind === doc.kind,
        JSON.stringify({ kind: j.kind, desc: j.kindDesc }));
      check('回执念的是这一类该走的那条路（含「' + doc.routeNeedle + '」）',
        String(j.kindDesc || '').indexOf(doc.routeNeedle) >= 0, String(j.kindDesc));

      // 替身账本：这一趟带了几张图、模型输入里搜不搜得到源串。
      const calls = (await fakeCalls()).slice(before);
      const restore = calls.filter(c => c.kind === 'pdf-restore');
      const imports = calls.filter(c => c.kind === 'import');
      const imgTotal = calls.reduce((n, c) => n + (c.images || 0), 0);
      const wantImg = doc.key === 'pdf';
      check(doc.key + '：模型手上带的图张数 = ' + (wantImg ? '>0' : '0') +
        '（' + (wantImg ? 'PDF 按页面图走' : '这一条不调视觉模型') + '）',
        wantImg ? imgTotal > 0 : imgTotal === 0,
        JSON.stringify({ images: imgTotal, restore: restore.length, imports: imports.length }));
      if (wantImg) {
        check('pdf：图是挂在「还原 HTML」那一趟上的（整理那一趟不挂图）',
          restore.length >= 1 && restore.every(c => (c.images || 0) > 0) &&
          imports.every(c => (c.images || 0) === 0),
          JSON.stringify(calls.map(c => ({ k: c.kind, i: c.images }))));
      }
      const modelInput = calls.map(c => c.userHead || '').join('\n');
      check(doc.key + '：源串在模型输入里' + (doc.srcInModelInput ? '搜得到' : '搜不到') +
        '（' + (doc.srcInModelInput ? '文字排进了 HTML' : '给的是页面图，不是字') + '）',
        modelInput.indexOf(doc.srcMark) >= 0 === doc.srcInModelInput,
        JSON.stringify({ hit: modelInput.indexOf(doc.srcMark) >= 0, head: modelInput.slice(0, 120) }));

      // 盘上那一对。
      const tplP = path.join(diskDir(), id + '.html');
      const schP = path.join(diskDir(), id + '.schema.json');
      // 2026-10-26 起盘上那一对是「模板 + 数据规则」：配套数据那一族随「预览示例不需要，砍掉」整族撤掉。
      check(doc.key + '：盘上那一对都落在全局模板库（<数据根>/template/）下',
        !!id && exists(tplP) && exists(schP), JSON.stringify({ id: id, tpl: exists(tplP), schema: exists(schP) }));
      check(doc.key + '：模板 id 不带上传那一枚扩展名（面板上不该有一行「xxx.' +
        (doc.file.split('.').pop()) + '」的 HTML 模板）',
        !!id && id.indexOf('.' + doc.file.split('.').pop()) < 0, String(id));

      const tpl = readDisk(tplP);
      check(doc.key + '：落盘的是一份**正常的 HTML 模板**（有 <html、有 {{. 引用、有整理那一趟的标记串）',
        tpl.indexOf('<html') >= 0 && tpl.indexOf('{{.') >= 0 &&
        tpl.indexOf(FK.TEMPLATE_MARKER) >= 0,
        JSON.stringify({ chars: tpl.length, html: tpl.indexOf('<html') >= 0, ref: tpl.indexOf('{{.') >= 0 }));
      check(doc.key + '：模板不是原文档（源串不在、也没有内联 base64）',
        tpl.indexOf(doc.srcMark) < 0 && tpl.indexOf('base64,') < 0 &&
        tpl.indexOf(FK.RESTORED_MARK) < 0,
        JSON.stringify({ src: tpl.indexOf(doc.srcMark) >= 0, b64: tpl.indexOf('base64,') >= 0,
          restored: tpl.indexOf(FK.RESTORED_MARK) >= 0 }));
      check(doc.key + '：数据规则是个能解析的 JSON Schema（每份模板一枚文件）',
        (() => { try { const j = JSON.parse(readDisk(schP)); return j.type === 'object' && !!j.properties; } catch (e) { return false; } })(),
        readDisk(schP).slice(0, 120));
      check(doc.key + '：不再落那份配套数据 <id>.json（示例数据整族撤掉）',
        !exists(path.join(diskDir(), id + '.json')), path.join(diskDir(), id + '.json'));

      // 预览：回的是模板**原有样式**——模板字节原样、占位引用按字面在场，不执行任何数据
      // （2026-10-26 用户裁定「不进行空数据预览渲染。预览模板原有样式」；旧形状按空数据渲，
      // `{{if .栏目}}` 整段会被吃掉）。语法解不解得开仍在这一趟验：坏模板这里直接 400。
      const pv = await preview(id);
      check(doc.key + '：预览回的是这一份模板的原有样式（字面占位引用在场，没有示例数据那个人）',
        pv.status === 200 && pv.html.length > 100 && pv.html.indexOf('{{.') >= 0 &&
        pv.html.indexOf(FK.IMPORT_NAME) < 0,
        JSON.stringify({ status: pv.status, chars: pv.html.length,
          literal: pv.html.indexOf('{{.') >= 0, hit: pv.html.indexOf(FK.IMPORT_NAME) >= 0 }));
    }

    // ── 1.5 模板名那一格（2026-10-24 新增）：填了就按他填的落盘 ──────────────
    // 这一条量的是「前端那一格 → 后端 name 字段 → 盘上那一对」这条链：
    // 任一侧没接上，用户填的名字被静默忽略（落成文件名），而界面上只回一句「已整理成模板」。
    const NAMED = '我的季度汇报';
    await fakeReset();
    const upNamed = await upload(DOCS[0], NAMED);
    const jn = (upNamed.j && upNamed.j.data) || {};
    const namedId = ((jn.templates || [])[0] || {}).id || '';
    check('模板名填了就按它落盘（回包 id 是他填的那个，不是文件名）',
      upNamed.status === 200 && namedId === NAMED,
      JSON.stringify({ status: upNamed.status, id: namedId, want: NAMED }));
    check('盘上那一对用的就是他起的名字（<名>.html + <名>.schema.json）',
      exists(path.join(diskDir(), NAMED + '.html')) && exists(path.join(diskDir(), NAMED + '.schema.json')),
      path.join(diskDir(), NAMED + '.html'));
    const namedTpl = readDisk(path.join(diskDir(), NAMED + '.html'));
    check('按他起的名字落的那份也是一份正常模板（有 <html 与 {{. 引用）',
      namedTpl.indexOf('<html') >= 0 && namedTpl.indexOf('{{.') >= 0,
      JSON.stringify({ chars: namedTpl.length }));
    landed.named = namedId;

    // ── 2. 进真浏览器：面板里四份都在，点谁渲的都是同一个人 ──────────────────
    browser = await H.launch();
    const { page } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });
    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });
    const reset = await fetch(BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop/reset', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ type: 'resume-template' }),
    });
    if (!reset.ok) { console.error('FATAL: 画布切不到 resume-template，HTTP ' + reset.status); process.exit(2); }
    const nodes = await page.evaluate(u => (async () => {
      const d = ((await (await fetch(u)).json()).data) || {};
      return (d.nodes || []).map(n => ({ id: n.id, type: n.type }));
    })(), BASE + '/api/ai/workers/' + WID + '/agentloop');
    const target = nodes.find(n => n.type === 'model-constraint') || nodes.find(n => n.type === 'template-render');
    if (!target) { console.error('FATAL: 画布上没有可挂模板栏的节点'); process.exit(2); }
    if (!(await openNodeModal(page, target.id)) || !(await enterTplCat(page))) {
      console.error('FATAL: 进不了「模板」栏'); process.exit(2);
    }

    const first = await page.evaluate(readPanel, FK.IMPORT_NAME);
    const ids = Object.keys(landed).map(k => landed[k]).filter(Boolean);
    check('面板里四份上传的模板都列得出来（算「我的」一族，判据 data-builtin）',
      ids.every(id => first.mine.indexOf(id) >= 0),
      JSON.stringify({ want: ids, mine: first.mine }));

    for (const doc of DOCS) {
      const id = landed[doc.key];
      const ok = await page.evaluate(i => {
        const li = document.querySelector('#alRtpHost [data-rtp-list="' + i + '"]');
        if (!li) return false;
        li.click();
        return true;
      }, id);
      if (!ok) { check('点中 ' + doc.key + ' 那一行', false, id); continue; }
      // 预览是异步的（选中 → 发预览 → 写 srcdoc），轮询等它出内容。
      // 2026-10-26 起预览回模板原有样式：等的是「srcdoc 有内容」，且那一份里字面占位引用必须在场。
      let snap = null;
      for (let i = 0; i < 60; i++) {
        snap = await page.evaluate(readPanel, FK.IMPORT_NAME);
        if (snap.on === id && snap.srcdocLen > 200) break;
        await page.waitForTimeout(120);
      }
      check('选中 ' + doc.key + ' 那份模板，预览画的就是它的原有样式（字面 {{.引用}} 在场，不带任何示例数据）',
        !!snap && snap.on === id && snap.srcdocLen > 200 && !snap.hasName && snap.hasLiteralRef,
        JSON.stringify({ on: snap && snap.on, want: id, hasName: snap && snap.hasName,
          literal: snap && snap.hasLiteralRef, len: snap && snap.srcdocLen }));
    }

    // ── 2.5 预览 iframe 里的滚动条（2026-10-24 用户截图「滚动条风格与页面不一致」）────────
    // 宿主页那套深色滚条是 CSS，而 CSS 跨不过 iframe 那道墙：srcdoc 那份文档不自带一份，
    // 浏览器就按默认浅色画一条白轨道 + 灰滑块的系统滚条，深底界面里横着这么一条最扎眼。
    // 只有真浏览器量得到「滚条画成什么颜色」——Go 侧钉得住那段文字，钉不住绘制结果，
    // 所以这一条与跨语言围栏那条是两把不同的尺子，缺一把就会「字在、色不对」地假绿。
    // ⚠ srcdoc 是**异步**解析的：刚写完 srcdoc 属性那一刻，contentDocument 还是一份
    //   readyState=loading 的空文档（有 srcdoc 属性、没有 documentElement）——照着它量，
    //   三条断言会一起假绿/假红，而看上去像是「iframe 里没有滚条」。先等它真的有根元素。
    await page.waitForFunction(() => {
      const fr = document.querySelector('#alRtpHost .rtp-iframe');
      const d = fr && fr.contentDocument;
      return !!d && !!d.documentElement && d.readyState !== 'loading';
    }, { timeout: 10000, polling: 100 });
    const sb = await page.evaluate(() => {
      const fr = document.querySelector('#alRtpHost .rtp-iframe');
      if (!fr) return { err: 'no iframe' };
      const d = fr.contentDocument;
      if (!d) return { err: 'no doc' };
      const de = d.documentElement;
      if (!de) return { err: 'no root', ready: d.readyState };
      const win = fr.contentWindow || window;
      const cs = win.getComputedStyle(de);
      const host = getComputedStyle(document.documentElement);
      return {
        hasStyle: !!d.getElementById('mowen-iframe-scrollbar'),
        scrollable: de.scrollHeight - de.clientHeight > 2,
        w: cs.scrollbarWidth, c: cs.scrollbarColor,
        hostW: host.scrollbarWidth, hostC: host.scrollbarColor,
      };
    });
    check('预览 iframe 真的在滚（这一条是下面两条的前提：不滚就没有那条滚条可量）',
      !!sb && !sb.err && sb.scrollable, JSON.stringify(sb));
    check('预览那份文档自带深色滚条那一段样式（CSS 跨不过 iframe，只能由文档自己带）',
      !!sb && !sb.err && sb.hasStyle, JSON.stringify(sb));
    // 与宿主页逐个字段比（不是只判「不是 auto」）：auto 之外还有无数种深色，
    // 判据松一格，将来有人改了宿主页那一套，iframe 这边的旧值照样绿。
    check('iframe 里的滚条与宿主页是**同一套**（粗细与配色逐字相同，不是各深各的）',
      !!sb && !sb.err && sb.w === sb.hostW && sb.c === sb.hostC && sb.w !== 'auto',
      JSON.stringify(sb));

    // ── 3. 那张上传表单自己：已选那一行（显示 + 能去掉）+ 提交钮的转圈 + 中止 ──────────
    // 这一段量的是 2026-10-24 用户截图上那两条批注。它们全是**观感**，Go 侧单测与跨语言围栏
    // 只能钉住「接线在不在」，钉不住「圈真的在转」「点了 ✕ 真的退回去」——只有真浏览器量得到。
    await fakeReset();
    const pickDoc = DOCS.filter(d => d.key === 'pptx')[0];
    // 落盘那一份叫 kinds-pick.pptx（与上面四类那份 kinds-deck.pptx 分开：
    // 这一段要的是「面板上念的名字＝手里这一份」，名字撞了就分不出谁是谁）。
    const pickName = 'kinds-pick.pptx';
    const pickPath = path.resolve(__dirname, '.run', pickName);
    fs.writeFileSync(pickPath, pickDoc.bytes);

    const popShown = await openUploadPop(page);
    check('列表空白处右键「新建模板」点开的就是那张上传表单',
      popShown, 'popShown=' + popShown);

    const fileInput = await page.$('#alRtpHost input[data-rtp="files"]');
    if (!fileInput) {
      check('表单里有那枚文件格', false, 'input[data-rtp="files"] 不在');
    } else {
      await fileInput.setInputFiles(pickPath);
      await page.waitForTimeout(250);
      let f = await page.evaluate(readForm);
      // ① 选完文件，界面得回话「选中的是哪一份」——那一行还要带着一枚能点的把手。
      check('选完文件，表单里那一行写的就是这份文档的名字',
        f.picked.indexOf(pickName) >= 0, JSON.stringify(f.picked));
      check('已选那一行带着「去掉这份」那枚钮（选错了有退路）',
        f.hasClear && f.clearText === '✕', JSON.stringify({ has: f.hasClear, txt: f.clearText }));
      // 几何（这一族的老错是「名字长时把那枚钮挤没了 / 挤到行外」）：
      // 只查属性与文本量不出来，得真机量矩形——钮要有自己的尺寸，且落在那一行里面。
      const geo = await page.evaluate(() => {
        const h = document.querySelector('#alRtpHost');
        const box = s => {
          const e = h.querySelector(s);
          if (!e) return null;
          const b = e.getBoundingClientRect();
          return { w: Math.round(b.width), h: Math.round(b.height), top: Math.round(b.top), bottom: Math.round(b.bottom) };
        };
        return { line: box('[data-rtp="picked"]'), x: box('[data-rtp="upclear"]'), go: box('[data-rtp="upgo"]') };
      });
      check('那枚把手没被文件名挤走（它有自己的尺寸，且落在这那一行里）',
        !!geo.x && geo.x.w >= 16 && geo.x.h >= 14
          && geo.x.top >= geo.line.top - 2 && geo.x.bottom <= geo.line.bottom + 2,
        JSON.stringify(geo));
      check('提交钮那一行没被转圈挤变形（高度仍在 26~46px 那一档）',
        !!geo.go && geo.go.h >= 26 && geo.go.h <= 46, JSON.stringify(geo.go));

      check('选完文件，模板名那一格替他填上了文件名（去扩展名）',
        f.name === 'kinds-pick', JSON.stringify({ name: f.name }));

      // ②-1 他自己起了名字：去掉文件时那名字必须留着（去文件多半是要换一份、沿用同一个名字）。
      await page.fill('#alRtpHost input[data-rtp="tplname"]', '我自己起的名字');
      await page.evaluate(() => document.querySelector('#alRtpHost [data-rtp="upclear"]').click());
      await page.waitForTimeout(200);
      f = await page.evaluate(readForm);
      check('去掉文件时，他自己起的模板名留着不动',
        f.name === '我自己起的名字' && f.picked.indexOf('还没选文件') >= 0,
        JSON.stringify({ name: f.name, picked: f.picked }));
      // 再选一份：名字已经有值，不许被这一份的文件名盖掉。
      await fileInput.setInputFiles(pickPath);
      await page.waitForTimeout(200);
      f = await page.evaluate(readForm);
      check('再选一份文件，已填的模板名不被文件名盖掉',
        f.name === '我自己起的名字', JSON.stringify(f.name));
      // ②-2 名字与文件名相同时（也就是面板替他填的那种）：去掉文件时它要跟着清。
      await page.fill('#alRtpHost input[data-rtp="tplname"]', 'kinds-pick');
      await page.evaluate(() => document.querySelector('#alRtpHost [data-rtp="upclear"]').click());
      await page.waitForTimeout(200);
      f = await page.evaluate(readForm);
      check('名字与文件名一样时，去掉文件就把模板名一并清空',
        f.name === '', JSON.stringify(f.name));
      await fileInput.setInputFiles(pickPath);
      await page.waitForTimeout(200);
      f = await page.evaluate(readForm);

      // ② 点它：这份被放掉，那一行回落，且**没有**发出任何请求。
      const callsBefore = (await fakeCalls()).length;
      await page.evaluate(() => document.querySelector('#alRtpHost [data-rtp="upclear"]').click());
      await page.waitForTimeout(200);
      f = await page.evaluate(readForm);
      check('点那枚 ✕，这份文档就被放掉了（那一行回落到「还没选文件」）',
        f.picked.indexOf('还没选文件') >= 0 && f.picked.indexOf(pickName) < 0, JSON.stringify(f.picked));
      check('去掉这一下不碰模型（它只是把手里的文件放掉）',
        (await fakeCalls()).length === callsBefore,
        JSON.stringify({ before: callsBefore, after: (await fakeCalls()).length }));
      check('去掉之后界面有回话（不是「点了什么都没发生」）',
        f.notice.indexOf('已去掉') >= 0, JSON.stringify(f.notice));

      // ③ 再选一份、真提交：抓 busy 那一瞬——按钮禁用 + 转圈在转 + 等待句念的是这一份。
      await fileInput.setInputFiles(pickPath);
      await page.waitForTimeout(200);
      // ⚠ 必须**真点**（page.click 落在按钮中心，而中心正是里面那枚文案 span），不能用 DOM 的
      //   el.click()：DOM click 的 target 是按钮自己，量不到「点在文字上被里面那枚 span 截住」
      //   这一族错——那是 2026-10-24 加转圈时踩到的真坑（按钮一半能点一半不能点）。
      await page.click('#alRtpHost [data-rtp="upgo"]');
      let busy = null;
      try {
        await page.waitForFunction(
          () => {
            const s = document.querySelector('#alRtpHost [data-rtpgo="spin"]');
            return !!s && !s.hidden && getComputedStyle(s).display !== 'none';
          },
          { timeout: 5000, polling: 50 },
        );
        busy = await page.evaluate(readForm);
        // 「真的在转」的硬证据：隔 200ms 抓两次 transform，同一个环上读出来的矩阵得不一样。
        const moving = await page.evaluate(async () => {
          const s = document.querySelector('#alRtpHost [data-rtpgo="spin"]');
          if (!s) return { moved: false, name: '' };
          const a = getComputedStyle(s).transform;
          await new Promise(r => setTimeout(r, 220));
          const b = getComputedStyle(s).transform;
          const cs = getComputedStyle(s);
          return { moved: a !== b, name: cs.animationName, dur: cs.animationDuration };
        });
        check('提交钮在跑起来时是禁用的（一次只接一份，连点两下就是两趟模型钱）',
          busy.goDisabled === true, JSON.stringify({ disabled: busy.goDisabled }));
        check('提交钮上那枚圈真的在转（隔 220ms 两次矩阵不同，不是一枚静态的环）',
          busy.spinShown && moving.moved && moving.name === 'rtp-spin' && moving.dur !== '0s',
          JSON.stringify({ shown: busy.spinShown, moving: moving }));
        check('按钮文案在跑起来时换成「正在生成…」',
          busy.goText === '正在生成…', JSON.stringify(busy.goText));
        // 2026-10-24 用户截图那条真 bug：选的是 .pptx，念的却是 PDF 那句。带文件名之后念错一眼看得见。
        check('等待那一句念的是**这一份**文档（名字在句子里，且念的是 PPT 该走的那条路）',
          busy.notice.indexOf(pickName) >= 0 && busy.notice.indexOf('转成 HTML') >= 0
            && busy.notice.indexOf('PDF') < 0,
          JSON.stringify(busy.notice));
        check('跑起来时那枚把手换成「中止」（请求在飞，清文件格没用）',
          busy.clearText === '中止', JSON.stringify(busy.clearText));

        // ④ 真中止：请求在飞也能停，且停完不许把用户选的那份一起清掉。
        const callsAtAbort = (await fakeCalls()).length;
        await page.evaluate(() => document.querySelector('#alRtpHost [data-rtp="upclear"]').click());
        await page.waitForTimeout(600);
        const after = await page.evaluate(readForm);
        check('点「中止」之后界面有回话，且说的是「没有生成任何模板」',
          after.notice.indexOf('已中止') >= 0, JSON.stringify(after.notice));
        check('中止之后转圈收起、按钮回到可按（这一趟真的停了，不是按钮卡死）',
          after.spinShown === false && after.goDisabled === false, JSON.stringify(after));
        check('中止之后用户选的那份文档还在手上（改主意多半是要换一份，不该被清空）',
          after.picked.indexOf(pickName) >= 0, JSON.stringify(after.picked));
        // 停了之后不该再来新的模型调用（替身那一侧再涨就是「停了个寂寞」）。
        await page.waitForTimeout(1500);
        const callsAfter = (await fakeCalls()).length;
        check('中止之后不再有新的模型调用',
          callsAfter <= callsAtAbort + 1,
          JSON.stringify({ atAbort: callsAtAbort, after: callsAfter }));
      } catch (e) {
        check('抓得到提交那一瞬的 busy 中间态（替身那一趟要够慢才量得到）', false, String(e && e.message || e));
      }
    }
  } catch (e) {
    console.error('[FATAL] ' + (e && e.stack ? e.stack : e));
    if (browser) { try { await browser.close(); } catch (x) { /* ignore */ } }
    process.exit(2);
  }

  if (browser) { try { await browser.close(); } catch (e) { /* ignore */ } }
  H.summary(results);
  process.exit(results.some(r => !r.pass) ? 1 : 0);
})();
