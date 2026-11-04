// 第 31 轮 N-16：上一枚进程被杀留下的「生成中」行，重启之后必须自己收成「失败」并点名。
//
// 这一支分两种模式跑，中间那一下「杀进程 + 用同一份数据目录重开」由 run_workflow.sh 来做：
//
//   seed  —— 还在旧进程里：自己建一枚两节点画布（走界面那条「新建 → 内联画布 → 双击招聘源填四格 → 保存」的路，
//            2026-11-04 裁定后基本信息窗整族没了，与第 17 节逐字同宽），右击那一路的后台入口（POST …/generate）点一次生成
//            → 那一行当场变 generating → 把 (工作流 id, 节点 id) 写进 MOWEN_E2E_SEED_FILE。
//            脚本一退，shell 立刻按端口杀掉服务进程：那一轮生成还没跑完就被打断，
//            收尾那一步（finish）随进程一起没了 ⇒ 盘上就留下一枚没人认领的「生成中」。
//            这正是本要修的那个形状，不是模拟出来的。
//            为什么不拿第 17 节那份 ready 的来打断：它在自己的收尾里把画布删了（不给调度器留一条
//            enabled 的自动工作流），靶子早就不在盘上了；而这一节还要在新进程里点开那枚角标，
//            画布必须活过这一次重启。
//
//   check —— 新进程里：同一份数据目录重启之后，四件事都要成立（缺一条就是那句谎还在）：
//            1) 库里那一行读出来是 failed，病因点名「不是真的在生成」，步数为零（被打断的那一份不许冒充已验证）；
//            2) 服务日志里有那句「站点工作流启动清扫」——收了几份要说得出账（口径②：降级看得见）；
//            3) 「立即运行」那一轮的摘要说「上次生成没跑通」，绝不再说「还在生成」——
//               这一条是差分：旧形状在这里交出的是一句「跑完会自动把序列写回库里」的谎；
//            4) 真页面上角标「失败」（红档）、属性窗那行「上次没跑通：…」、右击输出接口那一条
//               菜单给的是「重新生成工作流（上次失败：…）」，不再是「别重复点」。
//            收尾把这一节建的画布删干净（不留一条 enabled 的工作流给下一次冷跑）。
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_workflow_restart.js seed  <WID2>
//         NODE_PATH=<managed node_modules> node e2e/verify_workflow_restart.js check <WID2>
// 环境： MOWEN_E2E_BASE         服务基址
//        MOWEN_E2E_SEED_FILE    两跑之间交接那份 (wfId, nodeId) 的文件（绝对路径）
//        MOWEN_E2E_SERVER_LOG   重启那份实例的产品日志（check 模式读它核对那句清扫账）
//        MOWEN_E2E_JOB_URL      假站那张真申请表单页（双击招聘源节点进属性窗填的「入口网址」那一格）
//        MOWEN_E2E_RESUME_NAME  简历夹具的文件名（与第 17 节、假模型剧本同一个字）
process.env.NO_PROXY = '*';
process.env.no_proxy = '*';
const fs = require('fs');
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8359';
const SEED_FILE = process.env.MOWEN_E2E_SEED_FILE || '';
const SERVER_LOG = process.env.MOWEN_E2E_SERVER_LOG || '';
const JOB_URL = process.env.MOWEN_E2E_JOB_URL || '';
const RESUME_NAME = process.env.MOWEN_E2E_RESUME_NAME || 'resume-e2e.txt';
const MODE = process.argv[2] || 'seed';
const WID = process.argv[3] || process.env.MOWEN_E2E_WID || '';
// 这一节自己建的那枚画布的名字：与第 17 节那条（e2e-siteflow，跑完即删）分开，
// 两节互不认领对方的靶子，改任何一节的收尾都不会把另一节变成空转。
const WF_NAME = 'e2e-siteflow-stale';
// 那句病因的三段，逐字取自 applypilot.SiteFlowSettleCause（单一出处）。这里只按「含住」判，
// 不整句比对：整句比对的围栏会在文案改一个逗号时红，而这一支要钉的是那三段话都在。
const CAUSE_DEAD = '不是真的在生成';
const CAUSE_WHY = '重启';
const CAUSE_WAY = '重新生成';
const results = [];

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const jf = async (url, opt) => {
  const r = await fetch(url, opt || {});
  let j = null;
  try { j = await r.json(); } catch (e) { j = null; }
  return { status: r.status, j: j || {}, data: (j && j.data) || {} };
};
const until = async (fn, timeoutMs, stepMs) => {
  const t0 = Date.now();
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() - t0 > (timeoutMs || 20000)) return null;
    await sleep(stepMs || 400);
  }
};
const long = (o) => JSON.stringify(o).slice(0, 900);

/** 把工作流面板打开（与第 3 节那一段逐字同宽：更多菜单 → 服务 → 工作流）。 */
async function openWfModal(page) {
  await page.click('#tsMenuBtn');
  await page.waitForSelector('#tsMenuGroupService > .ctx-parent-row', { state: 'visible', timeout: 5000 });
  await page.click('#tsMenuGroupService > .ctx-parent-row');
  await page.waitForSelector('#tsMenuWorkflow', { state: 'visible', timeout: 5000 });
  await page.click('#tsMenuWorkflow');
  await page.waitForFunction(() => {
    const m = document.getElementById('modalWorkflow');
    return !!m && m.hidden === false && getComputedStyle(m).display !== 'none';
  }, { timeout: 8000 });
}

/** 按名字现读这一节那条画布（界面建完落库有一截延迟，until 到出现为止）。 */
const wfByName = async () => {
  const list = (await jf(BASE + '/api/ai/workflows')).data.workflows || [];
  const hit = list.filter((t) => t.name === WF_NAME)[0] || null;
  return hit;
};
/** 同名那几条：一次多余的新建会让「按名字取第一条」读到没绑人的那行，这里能数出有几行。 */
const wfRows = async () => {
  const list = (await jf(BASE + '/api/ai/workflows')).data.workflows || [];
  return list.filter((t) => t.name === WF_NAME);
};
/** 编辑区那一格保存提示的当前文字（前端校验拦下时病因只活在这里）。 */
const saveHint = async (page) => page.evaluate(() => {
  const h = document.getElementById('wfSaveHint');
  return h ? (h.textContent || '').trim() : '(没有提示格)';
});
/** 那条画布上「招聘源」节点的 id（生成与后面每一格都按这一枚点名）。 */
const srcNodeId = async (wfId) => {
  const d = (await jf(BASE + '/api/ai/workflows/' + wfId)).data;
  const n = (d.nodes || []).filter((x) => x.type === 'wf_source')[0] || {};
  return n.id || '';
};

async function seed() {
  const browser = await H.launch();
  const { page, h } = await H.openApp(browser, BASE, WID);
  try {
    // 1) 夹具：简历写进这名员工的工作目录（与 17a 同一处、同一个字）。
    //    生成那一路要拿档案里那份原件路径去拼 browser_upload，路径不存在这一轮就停在病因上，
    //    而不是真的在跑——那一枚「生成中」就成了假的靶子。
    const dir = (await jf(BASE + '/api/ai/workers/' + WID + '/files?path=.')).data;
    const wd = dir.workingDir || '';
    H.check(results, 'seed 拿得到这名员工的工作目录，简历夹具写得下去',
      !!wd && fs.existsSync(wd), 'workingDir=' + wd);
    if (!wd || !fs.existsSync(wd)) return;
    fs.writeFileSync(path.join(wd, RESUME_NAME),
      'zhang san\nGo engineer, 6 years. Email zs@example.com, phone 13800000000.\n', 'utf8');

    // 2) 按新形状走界面建这条画布（2026-11-04 裁定：类型 picker 与基本信息窗整族删除，
    //    「新建」直接铺内联两节点画布；入口网址这类四格改双击招聘源节点进属性窗填）。
    await openWfModal(page);
    await page.click('#wfNewWf');
    await page.waitForSelector('#wfCanvas .rf-cnode[data-node-type="wf_source"]',
      { state: 'visible', timeout: 5000 });
    await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
    await page.waitForSelector('#wfNodeUrl', { state: 'visible', timeout: 5000 });
    // site 打假站主机：config.site 逐字存逐字比（FlowInputFromNode / SiteFlowTargetDrift），
    // 这一节的靶子只要非空、与库里那行自洽即可。
    await page.fill('#wfNodeSite', '127.0.0.1');
    await page.fill('#wfNodeUrl', JOB_URL);
    await page.fill('#wfNodeKey', 'Go');
    await page.fill('#wfNodeCity', 'Shanghai');
    await page.click('#wfNodePopCancel');
    await page.fill('#wfName', WF_NAME);
    // 绑定行 #wfWorker 的选项是面板打开后才拉回来的。不等就直接 selectOption 会撞在 30s 超时上，
    // 而超时那句话只说「did not find some options」——读的人分不清是没加载还是这名员工没了。
    const optsReady = await until(async () => {
      const has = await page.evaluate((w) => Array.from(document.querySelectorAll('#wfWorker option'))
        .some((o) => o.value === w), WID);
      return has ? true : null;
    }, 12000);
    const seen = await page.evaluate(() => Array.from(document.querySelectorAll('#wfWorker option'))
      .map((o) => o.value + '|' + (o.textContent || '').trim()).join(','));
    H.check(results, '绑定行「由哪个员工去跑」确实列出了这一节那名员工（下拉与旧基本信息窗复用同一份选项来源，不是第二条通道）',
      !!optsReady, 'options=' + seen);
    if (!optsReady) return;
    // 反面对照（冷启动这一族的下半）：旧形状是窗里没选员工就点「确定」被状态行拦下；
    // 窗删掉后 wfSave 不管员工（handler.go 的 POST 也不在创建时设闸），空绑定画布照样落库——
    // 闸门整个搬到了生成那一头：POST …/generate 必须 400 点名「工作流没绑定员工」，
    // 且绝不先落一行跑不了的「生成中」再报错（handler 契约：输入不合法一律 400 带原话）。
    // 这一腿钉的是当前真相：少绑了人会在主链上听见看得见的错，而不是静默生成。
    await page.click('#wfSave');
    const wfTmp = await until(wfByName, 20000);
    const nidTmp = wfTmp && wfTmp.id ? await srcNodeId(wfTmp.id) : '';
    const gen400 = wfTmp && wfTmp.id && nidTmp ? await jf(
      BASE + '/api/ai/workflows/' + wfTmp.id + '/nodes/' + nidTmp + '/generate',
      { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }) : null;
    const row400 = gen400 ? (await jf(BASE + '/api/ai/workflows/' + wfTmp.id +
      '/nodes/' + nidTmp + '/site-flow')).data : {};
    H.check(results, '没选员工就去生成：400 点名「工作流没绑定员工」，且不先落一行跑不了的「生成中」（差分：旧形状窗关了才发现少绑了人）',
      !!gen400 && gen400.status === 400 && String((gen400.j || {}).message || '').indexOf('没绑定员工') >= 0 && !row400.id,
      gen400 ? ('http=' + gen400.status + ' msg=' + String((gen400.j || {}).message || '') +
        ' row=' + long(row400)) : '没绑员工的空壳画布没能落库，生成无从问起：wfTmp=' + long(wfTmp || {}));
    // POST 成功之后前端还有一段「重读列表 + 把那一行接管过来」的链（wfSave 的 .then 里
    // wfLoadWfs().then(wfSelectWf)）。库里的行比那一段先落定，所以按名字轮询到行就动手会抢跑：
    // 接管那一步是拿服务端那份重建 wfEdit 的（workerId 空），刚在下拉里选的人会被抹回「（未绑定）」，
    // 第二次保存于是 PUT 出一条没绑员工的行——看着像「界面存不进员工」，其实是脚本抢跑。
    // 等的是接管那一步自己的可见信号：删除与立即运行只在 wfEdit 有 id 时显形。
    const taken = await until(async () => page.evaluate(() =>
      getComputedStyle(document.getElementById('wfDelete')).display !== 'none'), 20000);
    H.check(results, '新建那一次保存之后编辑器接管了那一行的 id（删除钮显形，改天再改绑定才是 PUT）',
      taken === true, 'taken=' + taken);
    if (!taken) return;
    await page.selectOption('#wfWorker', WID);
    await page.click('#wfSave');
    // 第二次保存应当走 PUT（POST 成功后 wfSave 里那句 wfSelectWf(t.id) 已把那一行的 id 接管过来）。
    // 判据刻意按「同名几条 + 各自绑了谁 + 提示格」点名，而不是只说「找不到」：只说找不到时，
    // 红得看不出是这两种里的哪一种——第二次保存被前端校验拦下（病因只活在 #wfSaveHint 那格），
    // 或 id 压根没被接管、又 POST 出一条同名空壳（同名两行，绑了人的那行不是第一行）。
    const wf = await until(async () => {
      const hit = (await wfRows()).filter((t) => String(t.workerId || '') === WID)[0] || null;
      return hit;
    }, 20000);
    const rowsNow = await wfRows();
    H.check(results, '这一节自己的两节点画布经界面建好并落库（重启之后还要靠它画那一枚角标）',
      !!wf && !!wf.id,
      '同名 ' + rowsNow.length + ' 行[' + rowsNow.map((t) => t.id + ':worker=' + (t.workerId || '空')).join(' , ') +
        '] 提示格=' + await saveHint(page) + ' 期望=' + WF_NAME + ' 绑 ' + WID);
    if (!wf || !wf.id) return;
    // 第二次保存必须是 PUT：同名只该有一行。多出一行就是 wfEdit.id 没被接管（第二次又走 POST），
    // 那条空壳会带着同一个名字活到重启之后，让后面每一格都在两张画布之间猜。
    H.check(results, '改绑定那一次保存落在原来那一行上（同名只有一条，没有第二条空壳）',
      rowsNow.length === 1, '同名 ' + rowsNow.length + ' 行[' +
        rowsNow.map((t) => t.id + ':' + (t.workerId || '空')).join(' , ') + ']');
    const nid = await srcNodeId(wf.id);
    H.check(results, '画布上那枚「招聘源」节点的 id 读得到（生成的靶子就是它）', nid !== '', 'nodeId=' + nid);
    if (!nid) return;

    // 3) 后台入口点一次生成：POST 立刻回那一行，状态 generating（跑完与否由那条异步链决定）。
    const gen = await jf(BASE + '/api/ai/workflows/' + wf.id + '/nodes/' + nid + '/generate',
      { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
    H.check(results, '点「生成工作流」：后台立刻回那一行，状态是 generating',
      gen.status === 200 && gen.data.status === 'generating',
      'http=' + gen.status + ' status=' + gen.data.status + ' cause=' + String(gen.data.cause || '').slice(0, 160));

    // 4) 杀之前现场再读一次：那一行此刻确实还挂在 generating（这就是要被收走的那枚谎）。
    //    回包形状：命中时只有那一份序列的字段（判「有没有这一行」认 id）；found=false 只出现在没命中那一支。
    const back = await jf(BASE + '/api/ai/workflows/' + wf.id + '/nodes/' + nid + '/site-flow');
    const stuck = !!back.data.id && back.data.status === 'generating';
    H.check(results, '杀进程之前现场再读一次：那一行确实还挂在 generating（谎此刻在盘上）',
      stuck, long(back.data));
    if (!stuck) return;

    fs.writeFileSync(SEED_FILE, wf.id + '\n' + nid + '\n', 'utf8');
    H.check(results, '交接文件写好，shell 这就去杀那枚还在跑生成的进程',
      fs.existsSync(SEED_FILE) && fs.readFileSync(SEED_FILE, 'utf8').split('\n')[0] === wf.id, SEED_FILE);
  } finally {
    await H.finish(results, browser);
  }
}

async function check() {
  if (!SEED_FILE || !fs.existsSync(SEED_FILE)) {
    H.check(results, 'check 模式读得到 seed 那一步交接的工作流与节点', false, SEED_FILE || 'MOWEN_E2E_SEED_FILE 为空');
    return;
  }
  const parts = fs.readFileSync(SEED_FILE, 'utf8').split('\n');
  const wfId = (parts[0] || '').trim();
  const nodeId = (parts[1] || '').trim();
  const DETAIL = BASE + '/api/ai/workflows/' + wfId + '/nodes/' + nodeId + '/site-flow';

  const d = (await jf(DETAIL)).data;
  H.check(results, '重启之后那一行不再是「生成中」：状态收成 failed',
    !!d.id && d.status === 'failed', long(d));
  H.check(results, '那句病因三段齐：说它没在生成、说得出为什么（重启）、给得出退路（重新生成）',
    String(d.cause || '').indexOf(CAUSE_DEAD) >= 0 &&
    String(d.cause || '').indexOf(CAUSE_WHY) >= 0 &&
    String(d.cause || '').indexOf(CAUSE_WAY) >= 0, 'cause=' + String(d.cause || '').slice(0, 240));
  H.check(results, '被打断那一行的步数为零：半截序列不许冒充「已验证 N 步」',
    (d.stepCount || 0) === 0, 'stepCount=' + d.stepCount);

  if (SERVER_LOG && fs.existsSync(SERVER_LOG)) {
    const log = fs.readFileSync(SERVER_LOG, 'utf8');
    H.check(results, '启动清扫那句账落在服务日志里（收了几份要说得出）',
      log.indexOf('站点工作流启动清扫') >= 0, 'log=' + String(log).slice(-260).replace(/\n/g, ' | '));
  } else {
    H.check(results, '启动清扫那句账落在服务日志里（收了几份要说得出）', false,
      '读不到服务日志：' + (SERVER_LOG || 'MOWEN_E2E_SERVER_LOG 为空'));
  }

  const RUN = BASE + '/api/ai/workflows/' + wfId + '/run';
  await jf(RUN, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' });
  const run = await until(async () => {
    const rows = (await jf(BASE + '/api/ai/workflows/' + wfId + '/runs')).data.runs || [];
    const x = rows[0] || {};
    const s = String(x.summary || '');
    return s.indexOf('上次生成没跑通') >= 0 ? x : null;
  }, 40000, 800);
  const sum = String((run || {}).summary || '');
  H.check(results, '这一轮的摘要说「上次生成没跑通」而不是「还在生成」（差分：旧形状交出的是一句谎）',
    !!run && sum.indexOf('还在生成') < 0, run ? 'sum=' + sum.slice(0, 300) : '摘要里始终没有那句失败点名');

  const browser = await H.launch();
  const { page, h } = await H.openApp(browser, BASE, WID);
  try {
    await openWfModal(page);
    await page.click('#wfWfList .wf-tleaf[data-id="' + wfId + '"]');
    await page.waitForSelector('#wfCanvas .rf-cnode[data-nid="' + nodeId + '"] .wf-flow-badge',
      { state: 'visible', timeout: 10000 });

    const badge = await page.evaluate(() => {
      const b = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .wf-flow-badge');
      if (!b) return null;
      return { txt: (b.textContent || '').trim(), cls: b.className, title: b.title || '' };
    });
    H.check(results, '角标画的是红档「失败」，悬停那句话就是那句病因（不是「生成中」、也不是「已验证」）',
      !!badge && badge.txt === '失败' && badge.cls.indexOf('bad') >= 0 &&
      badge.title.indexOf(CAUSE_DEAD) >= 0, long(badge || {}));

    await page.dblclick('#wfCanvas .rf-cnode[data-node-type="wf_source"]');
    await page.waitForSelector('#wfNodePop:not([hidden])', { timeout: 5000 });
    const line = await page.evaluate(() => {
      const l = document.querySelector('.wf-flow-line');
      return l ? { txt: (l.textContent || '').trim(), cls: l.className } : null;
    });
    H.check(results, '属性窗那一行说「上次没跑通：」并带上那句病因（旧形状在这里说的是「跑完自动更新」）',
      !!line && line.txt.indexOf('上次没跑通') >= 0 && line.txt.indexOf(CAUSE_DEAD) >= 0 &&
      line.txt.indexOf('跑完自动更新') < 0, long(line || {}));
    await page.click('#wfNodePopCancel');

    const port = await page.evaluate(() => {
      const p = document.querySelector('#wfCanvas .rf-cnode[data-node-type="wf_source"] .rf-cport.rf-out');
      if (!p) return null;
      const r = p.getBoundingClientRect();
      return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
    });
    if (port) await page.mouse.click(port.x, port.y, { button: 'right' });
    const menu = await page.evaluate(() => Array.from(document.querySelectorAll('.ui-ctx-item'))
      .map((i) => (i.getAttribute('data-ctx-act') || '') + '=' + (i.textContent || '').trim()).join(','));
    H.check(results, '右击输出接口给的是「重新生成工作流（上次失败：…）」，退路在菜单上（不再是「别重复点」）',
      menu.indexOf('gen=重新生成工作流（上次失败：') >= 0 && menu.indexOf('别重复点') < 0, 'menu=' + menu);
    await page.evaluate(() => document.body.dispatchEvent(new MouseEvent('click', { bubbles: true })));

    // 收尾：这一节建的画布删干净（那枚 generating 已经收成 failed，留着等于给下一次冷跑
    // 留一条 enabled 的工作流，而调度器会在没人看着的时候再跑它一轮）。
    const del = await jf(BASE + '/api/ai/workflows/' + wfId, { method: 'DELETE' });
    H.check(results, '本节建的画布已删干净（不留一条 enabled 的工作流给下一次冷跑）',
      del.status === 200, 'http=' + del.status);

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
}

(async () => {
  try {
    if (MODE === 'seed') await seed();
    else await check();
  } catch (e) {
    H.check(results, MODE + ' 模式没有炸在脚本自己手里', false, String((e && e.stack) || e));
    process.exitCode = 1;
  }
})();
