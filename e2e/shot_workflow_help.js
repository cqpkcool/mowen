// 给《简历自动投递 · 使用指南》拍成套的真浏览器截图（画布 / 求职档案 / 招聘源 / 审核队列 /
// 确认框 / 已投递 / 引擎没装配那一格）。
//
// 调用方：e2e/shot_workflow_help.sh（负责起假模型 + 假看板 + 被测服务 + 建 worker）。
// 与 verify_workflow.js 的分工：那一本判据是闸门（只看通过/不通过），这一份是相机——
// 所以每一步都按界面上真的那几枚钮点下去，绝不用 HTTP 抄近路：文档教的和图里画的必须是同一条路径。
//
// 退出码：0=该拍的都拍到 · 1=流程没走到该到的终态（文档不许配假图）· 2=环境/前置异常
//
// 控制台只打 ASCII：Git Bash 给原生 exe 的中文按 GBK 重编码；逐字中文留给报告文件。
const H = require('./lib/harness.js');
const fs = require('fs');
const os = require('os');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const BOARD = process.env.MOWEN_E2E_BOARD_BASE;
const WID = process.argv[2];
const OUT_DIR = process.env.MOWEN_SHOT_DIR || path.join(__dirname, '..', 'docs', 'workflow', 'images');
const REPORT = process.env.MOWEN_SHOT_REPORT || path.join(__dirname, '.run', 'shot_workflow_help.json');
// NO_ENGINE=1：这一遍故意不装配投递引擎，拍「需人工 + 点名原因」那一格（第 07 张）。
const NO_ENGINE = process.env.MOWEN_SHOT_NO_ENGINE === '1';

const report = { noEngine: NO_ENGINE, steps: [], shots: [], fail: [] };

function step(name, ok, detail) {
  report.steps.push({ name: name, ok: !!ok, detail: detail === undefined ? null : detail });
  console.log((ok ? '  OK   ' : '  MISS ') + name + ' :: ' +
    String(JSON.stringify(detail === undefined ? '' : detail)).replace(/[^\x20-\x7e]/g, '?').slice(0, 160));
  if (!ok) report.fail.push(name);
}

async function api(method, url, body) {
  const opt = { method: method, headers: {} };
  if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const r = await fetch(url, opt);
  let j = null;
  try { j = await r.json(); } catch (e) { j = null; }
  return { status: r.status, j: j || {} };
}

async function until(fn, ms) {
  const deadline = Date.now() + (ms || 20000);
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > deadline) return null;
    await new Promise((r) => setTimeout(r, 300));
  }
}

// shot 整页截：面板是居中大弹层，只截元素会把外层遮罩与上下文一起裁掉，读者看不出这是在哪个界面里。
// 真正的滚动容器是页签里那一层（.wf-cand / .wf-brd / .wf-pane[runs]），不是 .wf-body——
// 只归零外层时，截图会停在表单中段，第一屏看不到「上传原件」那一格。
// to='top'（缺省）拍第一屏；'bottom' 把表单滚到底，拍到「阈值 + 简历原件 + 保存档案」那一段。
async function shot(page, name, to) {
  await page.evaluate((where) => {
    document.querySelectorAll(
      '#modalWorkflow .wf-edit-pane, #modalWorkflow .wf-pane, #modalWorkflow .wf-cand, ' +
      '#modalWorkflow .wf-brd, #modalWorkflow .wf-body'
    ).forEach((el) => { el.scrollTop = where === 'bottom' ? el.scrollHeight : 0; });
  }, to || 'top');
  await page.waitForTimeout(200);
  try {
    await page.screenshot({ path: path.join(OUT_DIR, name) });
    report.shots.push(name);
  } catch (e) {
    step('截图 ' + name, false, String(e.message).slice(0, 120));
  }
}

(async () => {
  if (!BASE || !BOARD || !WID) {
    console.log('usage: node shot_workflow_help.js <workerId>');
    process.exitCode = 2; return;
  }
  fs.mkdirSync(OUT_DIR, { recursive: true });
  fs.mkdirSync(path.dirname(REPORT), { recursive: true });

  let browser = null;
  try {
    // ── 前置：全局默认模型 + 那张投递画布（画布由出厂预设整份取来，与界面「投」同一出处）──
    const model = await api('PUT', BASE + '/api/ai/config/model',
      { provider: 'mock', model: 'e2e-mock', baseUrl: 'http://127.0.0.1:9' });
    step('put global default model (mock)', model.status === 200, model.status);

    const pre = await api('GET', BASE + '/api/ai/workflows/presets/auto-apply');
    const nodes = (pre.j.data || {}).nodes || [];
    step('load auto-apply preset canvas', pre.status === 200 && nodes.length > 0,
      { nodes: nodes.length, edges: ((pre.j.data || {}).edges || []).length, hasTailor: nodes.some((n) => n.type === 'wf_tailor') });
    const mk = await api('POST', BASE + '/api/ai/workflows',
      { name: '自动投简历（示例）', cron: '', intervalSec: 0, enabled: true,
        graph: { nodes: nodes, edges: (pre.j.data || {}).edges || [] } });
    const wf = (mk.j.data || {});
    step('create delivery workflow from preset', mk.status === 200 && !!wf.id, wf.id);
    if (!wf.id) throw new Error('no workflow id');

    // 简历原件：界面上的上传框要一个真文件，内容刻意与假看板的职位对不上（分数只有 5%）。
    const resumeFile = path.join(os.tmpdir(), 'shot_resume.md');
    fs.writeFileSync(resumeFile,
      '# zhang san\nGo engineer, 6 years. Email zs@example.com, phone 13800000000.\n', 'utf8');

    // ── 界面：按用户真的会点的那几枚钮走 ──
    browser = await H.launch();
    const page = (await H.openApp(browser, BASE, WID)).page;
    // 界面自己没报错才算这几张图可信：拍到的读数如果是异常分支渲染的，文档就配了假图。
    const pageErrors = [];
    page.on('pageerror', (e) => pageErrors.push(String(e && e.message)));

    await page.click('#tsMenuBtn');
    await page.click('#tsMenuGroupService > .ctx-parent-row');
    await page.click('#tsMenuWorkflow');
    await page.waitForSelector('#modalWorkflow:not([hidden])', { timeout: 10000 });
    await page.waitForTimeout(400);
    await page.evaluate(() => {
      // 左树叶子那枚类的实名是 .wf-tleaf（2026-11-05 收尾扫到的陈旧选择器：
      // .wf-task-item 只剩 CSS 围栏里的死样式，DOM 里早就不存在了）。
      const it = document.querySelector('#wfWfList .wf-tleaf');
      if (it) it.click();
    });
    await page.waitForTimeout(600);

    await page.click('#modalWorkflow .wf-tab[data-wftab="canvas"]');
    await page.waitForTimeout(500);
    await shot(page, '01-canvas.png');

    // 01b：触发策略住在「开始」节点的属性弹窗里（双击那枚节点）——面板上没有别的地方能把它从
    // 「手动」切到「无任值守」，所以这一格必须拍得到，否则文档只能靠文字描述一个看不见的入口。
    await page.dblclick('[data-nid="n_start"]');
    const popShown = await until(() => page.evaluate(() => {
      const p = document.getElementById('wfNodePop');
      return p && !p.hidden && document.getElementById('wfTrigSel') ? p : null;
    }), 8000);
    step('the start-node popup with the trigger field opens', !!popShown, !!popShown);
    await shot(page, '01b-trigger.png');
    await page.evaluate(() => {
      const c = document.getElementById('wfNodePopClose');
      if (c) c.click();
    });
    await page.waitForTimeout(200);

    // ① 求职档案：上传 → AI 生成档案 → 把阈值那一格改低 → 保存
    await page.click('#modalWorkflow .wf-tab[data-wftab="profile"]');
    await page.waitForTimeout(500);
    await page.setInputFiles('#wfCandFile', resumeFile);
    await page.click('#wfCandExtract');
    const filled = await until(() => page.evaluate(() => {
      const n = document.getElementById('wfCandName');
      return n && n.value === 'zhang san';
    }), 60000);
    step('upload + AI extract filled the form', filled, filled);
    await shot(page, '02a-profile-upload.png');
    // 演示用的低门槛：假看板的职位与这份示例简历实测只有 5% 匹配，按缺省那条 0.8 会全部
    // 落进「已失效」，队列一行都没有，图也就没法拍。文档里这一格会如实写成演示值。
    await page.fill('#wfCandMinScore', '0.05');
    await page.click('#wfCandSave');
    const saved = await until(() => page.evaluate(() => {
      const s = document.getElementById('wfCandStatus');
      return s && s.textContent.indexOf('已配置') >= 0;
    }), 20000);
    step('profile saved and status line reads configured', saved, saved);
    await shot(page, '02b-profile-gate.png', 'bottom');

    // ② 招聘源：加一行 → 试抓（当场敲一次，读数画在这一行右侧）→ 保存全部
    await page.click('#modalWorkflow .wf-tab[data-wftab="boards"]');
    await page.waitForTimeout(500);
    await page.click('#wfBoardsAdd');
    await page.waitForTimeout(300);
    await page.selectOption('.wf-brd-row select', 'greenhouse');
    await page.fill('.wf-brd-row .wf-brd-token', 'acme');
    await page.fill('.wf-brd-row .wf-brd-limit', '4');
    await page.fill('.wf-brd-row .wf-brd-base', BOARD + '/acme');
    await page.click('.wf-brd-row .wf-brd-probe-btn');
    const probed = await until(() => page.evaluate(() => {
      const el = document.querySelector('.wf-brd-row .wf-brd-read.filled');
      if (!el || !el.textContent) return null;
      // 「正在敲这一家…」也带 .filled：只等非空会把在途读数当成结论拍进图里（实测第一次就抓到这句）。
      return el.textContent === '正在敲这一家…' ? null : el.textContent;
    }), 20000);
    step('probe on that row came back', !!probed && probed.indexOf('取回') >= 0, probed);
    // 先拍「试抓读数」：保存后服务端回的那一份会把 probe 归零（wfBrdNorm），这一格只有此刻在。
    await shot(page, '03-boards-probe.png');
    await page.click('#wfBoardsSave');
    const brdSaved = await until(() => page.evaluate(() => {
      const s = document.getElementById('wfBoardsStatus');
      return s && s.textContent.indexOf('接得上') >= 0;
    }), 20000);
    step('boards saved and status line names the usable count', brdSaved, brdSaved);
    await shot(page, '03-boards-saved.png');

    // ③ 立即运行这一轮（顶栏那枚「立即运行」，与调度器走同一条执行链）
    await page.click('#wfRunNow');
    // 先等「这一轮跑完」那条轮次记录落定（轮末才写 summary），再读投递记录：
    // 反过来先读记录会把在途的那几行当成整轮，图里少一行、断言也会踩到空 summary（实测抓到过 n=3）。
    const run0 = await until(async () => {
      const runs = await api('GET', BASE + '/api/ai/workflows/' + wf.id + '/runs');
      const r = ((runs.j.data || {}).runs || [])[0];
      return r && r.summary ? r : null;
    }, 120000) || {};
    const apps = await until(async () => {
      const q = await api('GET', BASE + '/api/ai/workflows/applications?status=all&limit=50');
      const list = (q.j.data && q.j.data.applications) || [];
      return list.length ? list : null;
    }, 30000);
    report.round = { status: run0.status, summary: run0.summary, count: (apps || []).length };
    step('one round produced application rows', !!apps && apps.length > 0, { n: apps ? apps.length : 0, runStatus: run0.status });

    // 「定制 N」必须大于 0：这一张图配的是「按界面走一遍就能定制简历」的承诺。
    // 它抓到的是一条真缺陷——保存那一支只带 resume_path 不带 resume_text，
    // 于是定制步骤回头用 docproc 读原件，而注册表没有 .md/.txt 的读者，每一轮都是「定制 0」。
    const tailored = /定制\s*(\d+)/.exec(run0.summary || '');
    report.tailored = tailored ? Number(tailored[1]) : -1;
    step('the round tailored resumes from the profile saved through the UI',
      !!tailored && Number(tailored[1]) > 0, { summary: run0.summary });

    report.statuses = {};
    (apps || []).forEach((a) => { report.statuses[a.status] = (report.statuses[a.status] || 0) + 1; });
    const first = (apps || [])[0] || {};
    report.first = { id: first.id, status: first.status, notes: first.notes, jobTitle: first.job && first.job.title };

    // ④ 运行记录：审核队列（待操作那一档）
    await page.click('#modalWorkflow .wf-tab[data-wftab="runs"]');
    await page.click('#wfRefreshRuns');
    await page.waitForTimeout(1500);
    await shot(page, '04-review-queue.png');

    const actionable = await page.evaluate(() => {
      const b = document.querySelector('.wf-review-item [data-wfact="approve"]');
      return !!b && !b.disabled;
    });
    step('approve button rendered in the queue', actionable, actionable);
    if (!actionable) throw new Error('queue has no actionable row: ' + JSON.stringify(report.statuses));

    // ⑤ 通过并投递 → 页内确认框（先拍确认框：文档里那张「点确定才会真投递」的图）
    await page.click('.wf-review-item [data-wfact="approve"]');
    await page.waitForSelector('body > .modal.dialog-overlay', { state: 'visible', timeout: 5000 });
    await page.waitForTimeout(300);
    await shot(page, '05-confirm.png');
    await page.click('body > .modal.dialog-overlay .modal-foot .btn.primary');

    // 两种装配各自要落到的终态：装了引擎 = applied；没装 = needs_human 且备注点名「浏览器没装配」。
    // 后者是这份文档最重要的一张图——降级必须看得见，而不是停在「投递成功」那句假话上。
    const want = NO_ENGINE ? 'needs_human' : 'applied';
    const settled = await until(async () => {
      const q = await api('GET', BASE + '/api/ai/workflows/applications?status=all&limit=50');
      return ((q.j.data || {}).applications || []).find((a) => a.status === want) || null;
    }, 90000);
    report.settled = settled ? { id: settled.id, status: settled.status, notes: settled.notes } : null;
    step('row settled as ' + want + ' after approve', !!settled,
      settled ? { status: settled.status, notes: settled.notes } : null);

    // ⑥ 站点那侧到底收没收到：装了引擎必须正好 1 份，没装必须 0 份（两边都不许假）
    const got = await fetch(BOARD + '/__applied').then((r) => r.json()).catch(() => null);
    const receipts = (got && got.received) || [];
    report.receipt = receipts[0] || null;
    step(NO_ENGINE ? 'no receipt reaches the employer without an engine'
      : 'the fake employer actually received one application',
      receipts.length === (NO_ENGINE ? 0 : 1),
      { n: receipts.length, jobId: receipts[0] && receipts[0].jobId,
        file: receipts[0] && receipts[0].files && Object.keys(receipts[0].files)[0] });

    await page.click('#wfRefreshRuns');
    await page.waitForTimeout(1500);
    if (NO_ENGINE) {
      await shot(page, '07-needs-human.png');
    } else {
      await page.evaluate(() => {
        const b = document.querySelector('#wfReviewBar [data-wffilter="all"]');
        if (b) b.click();
      });
      await page.waitForTimeout(1500);
      await shot(page, '06-applied.png');
    }

    step('no page errors while shooting', pageErrors.length === 0, pageErrors.slice(0, 2));
  } catch (e) {
    step('flow aborted', false, String(e && e.message).slice(0, 200));
  } finally {
    if (browser) await browser.close().catch(() => {});
    fs.writeFileSync(REPORT, JSON.stringify(report, null, 1), 'utf8');
    console.log('REPORT ' + REPORT + ' shots=' + report.shots.length + ' fail=' + report.fail.length);
    if (report.fail.length) process.exitCode = 1;
  }
})();
