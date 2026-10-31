// 验证「凡是要录路径的地方，右边都有一颗选择按钮」这一族里**静态围栏量不到的那一半**。
//
// 用户口径逐字（2026-10-31）：「凡事涉及到要录入路径的地方，右边都需要增加一个选择按钮来选择
// 对应的目录或者文件，测试工具下根目录用工作目录。」
//
// 本套件量两处（开发环境那 5 条工具链由 run_devenv_paths.sh 自己那一本管，不在这里重复）：
//   A. 画布 → knowledge 节点 →「配置」栏 →「数据目录(kbRootPath)」：右侧按钮弹出选择器，
//      起根目录是**本 worker 的工作目录**，选中的值要能跟着「保存」落进 workConfig。
//   B. 员工弹窗 →「工具测试…」→ 工具表单：字符串键 target_file 挂「选择文件」、
//      target_directory / paths 挂「选择目录」；弹出的是同一枚选择器，根目录同样是 worker 工作目录；
//      数组键（create_dirs 的 paths）是**追加**而不是覆盖，且 form→json 同步照旧。
//
// 判据不读 class 名当证据：「弹出来了」一律用 #wpCurrent 的路径文本 + 中点 elementFromPoint
// 两处一起量——类名在、元素被压在下面时照样在（那条坑见 memory dom-visibility-predicates）。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_path_pickers.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址
const path = require('path');
const fs = require('fs');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = (process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8627').replace(/\/+$/, '');
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

const MARK_DIR = 'e2e-pick-dir';
const MARK_DIR2 = 'e2e-pick-dir2';
const MARK_FILE = 'e2e-pick-file.txt';

function api(suffix) { return BASE + '/api/ai/workers/' + encodeURIComponent(WID) + suffix; }

async function json(url, opts) {
  const r = await fetch(url, opts);
  const t = await r.text();
  try { return { status: r.status, j: JSON.parse(t) }; } catch (e) { return { status: r.status, j: null, raw: t }; }
}

/** 路径比较口径：盘符大小写与斜杠方向都不该让断言变红。 */
function norm(p) {
  return String(p || '').replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
}

/** 等选择器把 #wpCurrent 落到某个路径上（浏览请求是异步的）。 */
async function waitPickerRoot(page, want) {
  try {
    await page.waitForFunction((w) => {
      const el = document.getElementById('wpCurrent');
      if (!el) return false;
      const now = String(el.textContent || '').replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
      return now === w;
    }, norm(want), { timeout: 10000 });
    return true;
  } catch (e) {
    return false;
  }
}

/** 选择器是否真的露在最上层：遮罩显形 + 对话框中心点回问落在遮罩里。 */
function pickerVisible(page) {
  return page.evaluate(() => {
    const m = document.querySelector('.wp-mask');
    if (!m) return { shown: false };
    const d = m.querySelector('.wp-dialog');
    const r = d ? d.getBoundingClientRect() : null;
    const hit = r ? document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) : null;
    const cur = m.querySelector('#wpCurrent');
    return {
      shown: !!r && r.width > 100 && r.height > 100 && !!hit && (hit === d || d.contains(hit) || hit.contains(d)),
      path: cur ? String(cur.textContent || '') : '',
      title: (m.querySelector('.wp-head span') || {}).textContent || ''
    };
  });
}

/** 在选择器列表里点一枚条目（按名字找；目录会进下一层，文件只是选中）。 */
async function clickEntry(page, name) {
  return page.evaluate((n) => {
    const it = Array.from(document.querySelectorAll('#wpList .wp-item'))
      .find(el => (el.textContent || '').trim() === n);
    if (!it) return false;
    it.click();
    return true;
  }, name);
}

/** 读节点列表里的 knowledge 节点（保存后回读 workConfig 用）。 */
async function knowledgeNode(nodeId) {
  const r = await json(api('/agentloop'));
  // 信封是 {ok, data:{nodes,edges}}：写成 r.j.nodes 只会恒回 null，A7 就永远量不到存了什么。
  const nodes = (r.j && r.j.data && r.j.data.nodes) || [];
  return nodes.find(n => n && n.id === nodeId) || null;
}

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }

  // ── 1. 工作目录 + 夹具：目录/文件都建在 worker 工作目录里，选择器的根也就该落在这儿
  const ws = await json(api('/workspace'));
  const workingDir = ws.j && ws.j.data && ws.j.data.dir;
  if (!workingDir || !fs.existsSync(workingDir)) {
    console.error('拿不到 worker 工作目录: ' + JSON.stringify(ws).slice(0, 300));
    process.exitCode = 2;
    return;
  }
  const dirA = path.join(workingDir, MARK_DIR);
  const dirB = path.join(workingDir, MARK_DIR2);
  fs.mkdirSync(dirA, { recursive: true });
  fs.mkdirSync(dirB, { recursive: true });
  const fileA = path.join(workingDir, MARK_FILE);
  fs.writeFileSync(fileA, 'path picker fixture\n', 'utf8');

  let browser = null;
  let exitOverride = 0;
  try {
    // ── 2. 建一颗 knowledge 节点（默认画布里没有这一型，面板才量得到「配置」栏那一格）
    const created = await json(api('/agentloop/nodes'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        type: 'knowledge', orderNo: 900, taskDesc: 'e2e-path-picker',
        workConfig: { kbRootPath: '' }, posX: 80, posY: 80
      })
    });
    const nid = created.j && created.j.data && created.j.data.id;
    if (!nid) {
      // 建不出节点＝环境/夹具没搭起来，不是产品判据失败；但仍然记一格红，别让「零检查」冒充 PASS。
      H.check(results, '夹具：建得出 knowledge 节点', false, JSON.stringify(created).slice(0, 300));
      exitOverride = 2;
      return;
    }

    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ═════════════════════════════════════════════ A. knowledge 节点「数据目录」
    await page.evaluate((id) => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode.rf-knowledge', { timeout: 15000 });
    await page.click('.rf-canvas-modal .rf-cnode.rf-knowledge');
    await page.waitForTimeout(400);
    await page.click('.rf-canvas-modal [data-cv="edit-node"]');
    await page.waitForSelector('.rf-node-modal', { timeout: 8000 });
    await page.click('.rf-node-modal .wm-cat-item[data-cat="config"]');
    await page.waitForSelector('.rf-node-modal #alCfgKbRoot', { state: 'visible', timeout: 8000 });

    const kbRow = await page.evaluate(() => {
      const input = document.querySelector('.rf-node-modal #alCfgKbRoot');
      const row = input ? input.parentElement : null;
      const btn = row ? row.querySelector('[data-kb="pick-root"]') : null;
      const r = btn ? btn.getBoundingClientRect() : null;
      const hit = r ? document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) : null;
      return {
        input: !!input,
        rowClass: row ? row.className : '',
        btnText: btn ? btn.textContent.trim() : '',
        btnSeen: !!r && !!hit && (hit === btn || btn.contains(hit))
      };
    });
    H.check(results, 'A1 knowledge 节点「数据目录」右侧有一颗「选择目录」，且真点得到',
      kbRow.input && /\bpath-row\b/.test(kbRow.rowClass) && kbRow.btnText === '选择目录' && kbRow.btnSeen,
      JSON.stringify(kbRow));

    await page.click('.rf-node-modal [data-kb="pick-root"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    const okRoot = await waitPickerRoot(page, workingDir);
    const shownA = await pickerVisible(page);
    const listA = await page.evaluate(() => Array.from(document.querySelectorAll('#wpList .wp-item')).map(e => (e.textContent || '').trim()));
    H.check(results, 'A2 选择器起根目录 = 本 worker 的工作目录（不是全局工作区）',
      okRoot && norm(shownA.path) === norm(workingDir),
      JSON.stringify({ want: workingDir, got: shownA.path }));
    H.check(results, 'A3 选择器叠在节点弹窗之上（中心点回问落在遮罩里），不是被压在下面',
      shownA.shown, JSON.stringify(shownA));
    H.check(results, 'A4 工作目录里的夹具目录出现在列表里', listA.indexOf(MARK_DIR) >= 0,
      JSON.stringify(listA.slice(0, 8)));

    // 进夹具目录 → 确定：值应回填成这个目录的绝对路径
    await clickEntry(page, MARK_DIR);
    await page.waitForTimeout(600);
    await page.click('.wp-mask #wpOk');
    const kbVal = await page.evaluate(() => String((document.querySelector('.rf-node-modal #alCfgKbRoot') || {}).value || ''));
    H.check(results, 'A5 选中的目录回填进「数据目录」输入框', norm(kbVal) === norm(dirA), kbVal);

    // 再打开一次：初值是绝对目录 ⇒ 选择器直接落在它上面（不是退回根目录）
    await page.click('.rf-node-modal [data-kb="pick-root"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    const reopen = await waitPickerRoot(page, dirA);
    H.check(results, 'A6 再打开时以当前值为起点（绝对目录直接落上去）', reopen,
      JSON.stringify(await pickerVisible(page)));
    await page.click('.wp-mask #wpCancel');

    // 保存 → 回读 workConfig：这才证明「填的值」就是「存的值」
    await page.click('.rf-node-modal [data-al-save]');
    await page.waitForFunction(() => !document.querySelector('.rf-node-modal'), null, { timeout: 8000 });
    const saved = await knowledgeNode(nid);
    let savedCfg = saved && saved.workConfig;
    if (typeof savedCfg === 'string') { try { savedCfg = JSON.parse(savedCfg); } catch (e) { savedCfg = null; } }
    const savedRoot = savedCfg ? savedCfg.kbRootPath : undefined;
    H.check(results, 'A7 保存后 workConfig.kbRootPath = 选中的目录', norm(savedRoot) === norm(dirA),
      JSON.stringify({ got: savedRoot }));

    // ═════════════════════════════════════════════ B. 工具测试表单的路径键
    await page.evaluate(() => {
      const m = document.querySelector('.rf-canvas-modal');
      if (m) { const x = m.querySelector('[data-al-close]'); if (x) x.click(); }
    });
    await page.waitForTimeout(400);
    await page.click('#btnEditEmployee');
    await page.waitForSelector('#modalWorker:not([hidden])', { timeout: 8000 });
    await page.click('#modalWorker .wm-cat-item[data-cat="capabilities"]');
    await page.waitForSelector('#btnWorkerToolTest', { state: 'visible', timeout: 8000 });
    await page.click('#btnWorkerToolTest');
    await page.waitForSelector('#capabilityTestModal.active', { timeout: 8000 });
    await page.click('#ctExpandAll');
    await page.waitForFunction(() => document.querySelectorAll('#ctList .ct-list-item').length > 10, null, { timeout: 15000 });

    /** 选中一枚工具，等它的表单出来。 */
    async function pickTool(name) {
      const ok = await page.evaluate((n) => {
        const it = Array.from(document.querySelectorAll('#ctList .ct-list-item'))
          .find(li => li.getAttribute('data-name') === n);
        if (!it) return false;
        it.click();
        return true;
      }, name);
      if (!ok) throw new Error('工具列表里找不到 ' + name);
      await page.waitForFunction((n) => {
        const t = document.getElementById('ctDetailName');
        return t && (t.textContent || '').indexOf(n) >= 0;
      }, name, { timeout: 8000 });
      // 上一枚工具若停在 JSON 模式，切工具不会自己切回来（表单整块 hidden）：显式点一下表单模式。
      const formBtn = await page.$('.ct-mode-btn[data-mode="form"]');
      if (formBtn) await formBtn.click();
    }

    /** 读当前表单里某个键的「控件 + 按钮」形状。 */
    function fieldShape(key) {
      return page.evaluate((k) => {
        const ctrl = document.querySelector('#ctFormMode [data-key="' + k + '"]');
        const row = ctrl ? ctrl.closest('.ct-field-row') : null;
        const btn = row ? row.querySelector('[data-path-pick="' + k + '"]') : null;
        return {
          ctrl: !!ctrl,
          row: !!row,
          rowsClass: row ? row.classList.contains('rows') : false,
          btnText: btn ? btn.textContent.trim() : ''
        };
      }, key);
    }

    // ── B1 read_file 的 target_file：文件
    await pickTool('read_file');
    await page.waitForSelector('#ctFormMode [data-key="target_file"]', { timeout: 8000 });
    const f1 = await fieldShape('target_file');
    H.check(results, 'B1 read_file 的 target_file 右侧是「选择文件」', f1.ctrl && f1.row && f1.btnText === '选择文件', JSON.stringify(f1));

    await page.click('#ctFormMode [data-path-pick="target_file"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    const rootB = await waitPickerRoot(page, workingDir);
    H.check(results, 'B2 工具测试的选择器起根目录 = worker 工作目录', rootB,
      JSON.stringify({ want: workingDir, got: (await pickerVisible(page)).path }));
    await clickEntry(page, MARK_FILE);
    await page.waitForTimeout(300);
    await page.click('.wp-mask #wpOk');
    const fileVal = await page.evaluate(() => String((document.querySelector('#ctFormMode [data-key="target_file"]') || {}).value || ''));
    H.check(results, 'B3 选中的文件回填进 target_file', norm(fileVal) === norm(fileA), fileVal);

    await page.click('.ct-mode-btn[data-mode="json"]');
    await page.waitForSelector('#ctArgs', { state: 'visible', timeout: 8000 });
    const args1 = await page.evaluate(() => { try { return JSON.parse(document.getElementById('ctArgs').value || '{}'); } catch (e) { return null; } });
    H.check(results, 'B4 回填的值同步进了 JSON 参数（form→json 没被包装层截断）',
      !!args1 && norm(args1.target_file) === norm(fileA), JSON.stringify(args1));

    // ── B5 list_dir 的 target_directory：目录
    await pickTool('list_dir');
    await page.waitForSelector('#ctFormMode [data-key="target_directory"]', { timeout: 8000 });
    const f2 = await fieldShape('target_directory');
    H.check(results, 'B5 list_dir 的 target_directory 右侧是「选择目录」', f2.ctrl && f2.row && f2.btnText === '选择目录', JSON.stringify(f2));

    // 取消那一格：值不许被改
    const beforeCancel = await page.evaluate(() => String((document.querySelector('#ctFormMode [data-key="target_directory"]') || {}).value || ''));
    await page.click('#ctFormMode [data-path-pick="target_directory"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    await waitPickerRoot(page, workingDir);
    await page.click('.wp-mask #wpCancel');
    const afterCancel = await page.evaluate(() => String((document.querySelector('#ctFormMode [data-key="target_directory"]') || {}).value || ''));
    H.check(results, 'B6 取消选择不改已有值', beforeCancel === afterCancel, JSON.stringify({ beforeCancel, afterCancel }));

    // 真正选一枚目录
    await page.click('#ctFormMode [data-path-pick="target_directory"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    await waitPickerRoot(page, workingDir);
    await clickEntry(page, MARK_DIR2);
    await page.waitForTimeout(600);
    await page.click('.wp-mask #wpOk');
    const dirVal = await page.evaluate(() => String((document.querySelector('#ctFormMode [data-key="target_directory"]') || {}).value || ''));
    H.check(results, 'B7 选中的目录回填进 target_directory', norm(dirVal) === norm(dirB), dirVal);

    // ── B8 create_dirs 的 paths：目录数组，追加而不是覆盖
    await pickTool('create_dirs');
    await page.waitForSelector('#ctFormMode [data-key="paths"]', { timeout: 8000 });
    const f3 = await fieldShape('paths');
    H.check(results, 'B8 create_dirs 的 paths 是「数组 + 选择目录」', f3.ctrl && f3.row && f3.rowsClass && f3.btnText === '选择目录', JSON.stringify(f3));

    // 表单初值自带 demo 项（heuristicDefault 给的 test_dir/subN）——「追加」要保住它们，只往后长。
    const arrBefore = await page.evaluate(() => {
      try { return JSON.parse((document.querySelector('#ctFormMode [data-key="paths"]') || {}).value || '[]'); } catch (e) { return null; }
    });
    const baseLen = Array.isArray(arrBefore) ? arrBefore.length : -1;
    await page.click('#ctFormMode [data-path-pick="paths"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    await waitPickerRoot(page, workingDir);
    await clickEntry(page, MARK_DIR);
    await page.waitForTimeout(600);
    await page.click('.wp-mask #wpOk');
    // 再追加一次，验证是 append 而非覆盖
    await page.click('#ctFormMode [data-path-pick="paths"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    await waitPickerRoot(page, workingDir);
    await clickEntry(page, MARK_DIR2);
    await page.waitForTimeout(600);
    await page.click('.wp-mask #wpOk');
    const arr = await page.evaluate(() => {
      try { return JSON.parse((document.querySelector('#ctFormMode [data-key="paths"]') || {}).value || '[]'); } catch (e) { return null; }
    });
    H.check(results, 'B9 两次选择是追加：原 demo 项保留，两枚目录按选择顺序接在后面',
      Array.isArray(arr) && baseLen >= 0 && arr.length === baseLen + 2 &&
      norm(arr[baseLen]) === norm(dirA) && norm(arr[baseLen + 1]) === norm(dirB) &&
      JSON.stringify(arr.slice(0, baseLen)) === JSON.stringify(arrBefore),
      JSON.stringify({ baseLen, arr }));

    // ── B10 新键族：按词元判（2026-10-31 真机反馈点名：image_path 一族此前一格按钮都没有）
    const CASES = [
      ['yolo_detect', 'image_path', '选择文件', false],
      ['yolo_dataset', 'images_dir', '选择目录', false],
      ['browser_drag_files', 'file_paths', '选择文件', true],
      ['yolo_train', 'data_yaml', '选择文件', false],
      ['html_to_pdf', 'out', '选择文件', false],
      ['create_worker', 'workingDir', '选择目录', false]
    ];
    const bad = [];
    for (const c of CASES) {
      await pickTool(c[0]);
      await page.waitForSelector('#ctFormMode [data-key="' + c[1] + '"]', { timeout: 8000 });
      const sh = await fieldShape(c[1]);
      if (!sh.ctrl || !sh.row || sh.btnText !== c[2] || sh.rowsClass !== c[3]) {
        bad.push({ tool: c[0], key: c[1], want: c[2], rows: c[3], got: sh });
      }
    }
    H.check(results, 'B10 img_path / images_dir / file_paths / data_yaml / out / workingDir 都按词元挂上了按钮',
      bad.length === 0, JSON.stringify(bad));

    // 同键不同义与「非路径键别误挂」三格：render_resume.template 是模板 id、grep.output_mode 是枚举。
    await pickTool('render_resume');
    await page.waitForSelector('#ctFormMode [data-key="template"]', { timeout: 8000 });
    const tplNeg = await fieldShape('template');
    const outPos = await fieldShape('out');
    H.check(results, 'B11 render_resume.template 是模板 id（不挂按钮），同工具的 out 仍挂「选择文件」',
      tplNeg.btnText === '' && outPos.btnText === '选择文件', JSON.stringify({ tplNeg, outPos }));

    await pickTool('grep');
    await page.waitForSelector('#ctFormMode [data-key="output_mode"]', { timeout: 8000 });
    const grepNeg = await fieldShape('output_mode');
    const grepPath = await fieldShape('path');
    H.check(results, 'B12 grep.output_mode 是枚举（不挂按钮），grep.path 仍是「选择目录」',
      grepNeg.btnText === '' && grepPath.btnText === '选择目录', JSON.stringify({ grepNeg, grepPath }));

    // 真机点名的 img_path 一族实跑一次：按钮 → 选择器根 = 工作目录 → 选中文件回填
    await pickTool('yolo_detect');
    await page.waitForSelector('#ctFormMode [data-key="image_path"]', { timeout: 8000 });
    await page.click('#ctFormMode [data-path-pick="image_path"]');
    await page.waitForSelector('.wp-mask', { timeout: 8000 });
    const rootImg = await waitPickerRoot(page, workingDir);
    await clickEntry(page, MARK_FILE);
    await page.waitForTimeout(300);
    await page.click('.wp-mask #wpOk');
    const imgVal = await page.evaluate(() => String((document.querySelector('#ctFormMode [data-key="image_path"]') || {}).value || ''));
    H.check(results, 'B13 image_path 的选择器同样起在 worker 工作目录，选中文件回填',
      rootImg && norm(imgVal) === norm(fileA), JSON.stringify({ rootImg, imgVal }));

    // 硬指标
    const appErrors = h.errors.filter(t => !/(400|404|409|500) \(/.test(t));
    H.check(results, 'B10 【硬指标】console.error = 0（放行故意打的 4xx/5xx 资源日志）',
      appErrors.length === 0, appErrors.slice(0, 3).join(' | '));
    H.check(results, 'B11 【硬指标】pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    H.check(results, '套件跑完（异常点见 detail）', false, (e && e.stack ? e.stack : String(e)).slice(0, 600));
  } finally {
    try { fs.rmSync(dirA, { recursive: true, force: true }); } catch (e) { /* 夹具清理失败不影响判决 */ }
    try { fs.rmSync(dirB, { recursive: true, force: true }); } catch (e) { /* 同上 */ }
    try { fs.rmSync(fileA, { force: true }); } catch (e) { /* 同上 */ }
    await H.finish(results, browser, exitOverride);
  }
})();
