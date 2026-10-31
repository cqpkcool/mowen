// 断言：Qdrant 管理这条链的每一格读数与每一次动作。两种脸分开跑：
//   · API 段（down / boot / started / ledger / second-start / stopped / foreign-get / foreign-post）
//     只打 HTTP，不碰屏幕 —— 这一层证的是「回包里那一格到底是什么」；
//     boot 那一段问的是**第二个服务**：那一次启动没有人按过任何钮，量的是开机那一句后台拉起。
//   · 浏览器段（ui-owned / ui-foreign）证的是「那一格画没画出来、按下之后发生什么」。
//
// 为什么这两层不能合并成一层（既有围栏与单测都到位了还缺什么）：
//   ① exePath 落在**这一次服务**的数据根里，证的正是装配那句 kbConf.DataRoot = config.RootDir()
//      有没有递到。单测里那份 DataRoot 是夹具直接递的，漏递在单测面永远绿；
//   ② 集合表那四列与「知识库在用」那枚旗子经过去掉 `config` 那一层的读取路径（§8.3 陷阱 2 的同族
//      第二次栽），假回包夹具只能证「代码认这个形状」，真 Qdrant 1.19.2 的回包才证「认对了」；
//   ③ 「只读不写」在浏览器里是数**实际发出的请求**：静态围栏能查到源码里 POST 只出现在按钮回调里，
//      查不到「某条路径上多了一次隐式写」（加载即写、刷新里写）。起停改的是这台机器上的进程，
//      这一条承诺必须有一次真发请求的取证；
//   ④ 覆盖几何（图标条右侧、topbar 以下、到窗口右缘）是量出来的，CSS 里那三行网格声明只是它的成因。
//
// 用法：MOWEN_E2E_BASE=http://127.0.0.1:8710 MOWEN_QDRANT_BASE=http://127.0.0.1:6333 \
//       MOWEN_QDRANT_DIR=<数据根>/qdrant MOWEN_QDRANT_COLLECTION=名字 \
//       node verify_qdrant_admin.js <mode> [workerId]
// 退出码：0=全通过 · 1=断言失败 · 2=环境异常
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const QBASE = process.env.MOWEN_QDRANT_BASE || 'http://127.0.0.1:6333';
const QDIR = process.env.MOWEN_QDRANT_DIR || '';
// 第二份数据根那一段（mode=boot）用：那一次启动有自己的 staged 部署，exePath 必须落在它自己名下。
const QDIR2 = process.env.MOWEN_QDRANT_DIR2 || '';
const COLL = process.env.MOWEN_QDRANT_COLLECTION || '';
const OTHER = 'mowen_kb_e2e_other';
// 第三家 = 唯一塞着真点的集合，跑「点集合名 → 展开载荷」那几格。它的名字与那两条点都产自
// run_qdrant_admin.sh 第 5 步（id 固定 ⇒ 重复跑是覆盖不是追加，计数恒为 2）。
const PTS = 'mowen_kb_e2e_pts';
const PTS_LONG_NAME = 'zephyr-with-a-deliberately-long-file-name-for-wrapping.md';
const MODE = process.argv[2] || '';
const WID = process.argv[3] || '';

const results = [];

// 裸 fetch：本仓那层信封是 {ok,data}，而失败时是 {ok:false,error:{code,message}}（与产品侧
// c.Ok / c.Fail 同一个形状）。两种都要拿到原始状态码，所以不写「成功才返回 data」的糖 ——
// 状态码本身就是这一族的判据（400 与 500 的区别是「用户换得起的」与「程序坏了」）。
async function call(method, path, base) {
  const res = await fetch((base || BASE) + path, { method });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) { /* 原样交给调用方判 */ }
  return { status: res.status, json, text };
}

const get = () => call('GET', '/api/ai/qdrant/status');
const post = (a) => call('POST', '/api/ai/qdrant/' + a);

// 回包里的 data（成功）或 code/message（失败）。两个都写成一行读数，红的时候点名是哪一格。
//
// ⚠️ 两种信封**不是**同一个形状（services/ctx.go:209 与 :224 实读）：
//   · Ok  → {ok:true, data:{...}}            —— 载荷嵌在 data 那一层下面；
//   · Fail→ {ok:false, code:"...", message:"...", timestamp:n} —— 拍平，没有 error 那一层。
// 按「失败也嵌一层」去写取值器，得到的就是空串与空码，而红看着像是产品没给码。
const dataOf = (r) => (r.json && r.json.data) || {};
const msgOf = (r) => (r.json && r.json.message) || r.text.slice(0, 200);
const codeOf = (r) => (r.json && r.json.code) || '';

// 收尾：summary 的退出码是真判据（fetch 的 keep-alive 套接管会吊住事件循环，
// 所以拿到 rc 之后立刻 process.exit —— 别让「跑完了但进程不退」变成一次超时红。
async function done(browser) {
  const rc = await H.finish(results, browser);
  process.exit(rc);
}

function has(hay, needle) {
  return String(hay || '').indexOf(needle) >= 0;
}

// 集合行按名字取；读不到就返回 null，让下面那条 check 报「这一行没出现」而不是抛错。
function row(info, name) {
  const cols = (info && info.collections) || [];
  for (const c of cols) if (c && c.name === name) return c;
  return null;
}

// ───────────────────────────────────────────── API 段
(async () => {
  if (!BASE) { console.log('[qdrant-admin] 缺少 MOWEN_E2E_BASE'); process.exit(2); }

  if (MODE === 'down') {
    const r = await get();
    const d = dataOf(r);
    H.check(results, '状态读 200（哪怕库没起：这是一次纯读，坏消息以字段的形式说话）', r.status === 200, 'HTTP ' + r.status);
    H.check(results, 'baseUrl 与配置同源', d.baseUrl === QBASE, String(d.baseUrl));
    // 这一格是本套件承重的那一根：exePath 落在**这一次服务**的数据根下，才证明装配那句
    // kbConf.DataRoot = config.RootDir() 真递到了 Local。漏递时面板说的是「没接上数据根」。
    H.check(results, 'exePath 落在本套件那份数据根下（DataRoot 真递到了实现类）',
      !!QDIR && has(String(d.exePath || '').replace(/\\/g, '/'), String(QDIR).replace(/\\/g, '/')), String(d.exePath));
    H.check(results, 'exePresent=true（本机程序在盘上，是这一族真的 staged 过的那一份）', d.exePresent === true, String(d.exePresent));
    H.check(results, 'reachable=false（此刻没人应答那个地址）', d.reachable === false, String(d.reachable));
    H.check(results, 'owned=false 且没有 PID（从没起过就没有归属）', !d.owned && !d.pid, 'owned=' + d.owned + ' pid=' + d.pid);
    // 旋钮关掉的那一眼，必须在真二进制上量到「false 一路透到了回包」。这一格同时兜住两处静默：
    // 键没登记进 config 的 userFileKeys ⇒ renderUserFile 把它抹掉；getter 没配 ⇒ 读出来恒是出厂的 true。
    // 两种都让「自动拉起」在界面上说反话，而下面 boot 段（那份配置里根本没有这把键）恰好是它的对照。
    H.check(results, 'autoStart=false（这一份数据根在 config.properties 里显式关了它，值一路透到回包）',
      d.autoStart === false, String(d.autoStart));
    // 三枚 needle 逐字对到 qdrant/rest.go 拼出来的那一句（「端口上没有人在听」是 connWhy
    // 对「拒绝连接」那一类的归类）。这里曾有第四枚「可能未启动」——产品早就不说这四个字，
    // 而 rest_test.go 还专门有一格禁止它出现在 reason 里，于是这一格恒红，并且把
    // run_qdrant_admin.sh 后面 ledger/ui-owned/second-start/stopped 四段全级联跳掉。
    H.check(results, 'reason 给的是那句人话（连不上 + 归类成人话 + 文档指路）',
      has(d.reason, '连不上向量库') && has(d.reason, '端口上没有人在听') && has(d.reason, 'knowledge-base-embeddinggemma'), String(d.reason));
    H.check(results, '没应答时集合那一格是空数组或 null（不是缺键）',
      d.collections === null || d.collections === undefined || d.collections.length === 0, JSON.stringify(d.collections));
    await done(null);
  }

  if (MODE === 'boot') {
    // 启动那一次的「检测 → 自动拉起」（2026-10-12 用户裁定）。这一发之前**一次都没有人按过按钮**：
    // 这个数据根下的服务从进程起来到此刻只跑过 Build() 里那一句后台拉起。
    // 所以它量的不是「能不能起」，而是「开机那条路自己走没走到」——静态围栏钉得了
    // 「impl.go 里有那一行」，单测钉得了「三条闸判得对不对」，唯独「装配点真调了它、
    // 且调得到那一份 86MB 的程序」只有第二次启动算数（与本套件文件头第 1 条同一个理由）。
    const r = await get();
    const d = dataOf(r);
    H.check(results, 'GET status 回 200', r.status === 200, 'HTTP ' + r.status);
    H.check(results, 'autoStart=true（这一份数据根里根本没有那把键，读到的就是出厂默认）',
      d.autoStart === true, String(d.autoStart));
    H.check(results, 'reachable=true（没人按过启动，是启动那一次自己起来的）', d.reachable === true, String(d.reachable));
    H.check(results, 'owned=true 且 PID>0（应答那一个就是本程序拉起的那一个）',
      d.owned === true && Number(d.pid) > 0, 'owned=' + d.owned + ' pid=' + d.pid);
    H.check(results, 'version 读得回来（应答的确实是那份 Qdrant，不是别的东西）', !!d.version, String(d.version));
    H.check(results, 'reason 空（自动拉起成功那一路不许带半句解释）', !d.reason, String(d.reason));
    // 第二份部署那一句：exePath 必须落在**这一次服务**的数据根下，而不是第一段那一份。
    // 两段共用一个地址，漏了这条就分不清「boot 段量到的是自己那个孩子」还是「第一段残留的那一个」。
    H.check(results, 'exePath 落在第二份数据根下（那一次启动用的是自己名下的那份程序）',
      !!QDIR2 && has(String(d.exePath || '').replace(/\\/g, '/'), String(QDIR2).replace(/\\/g, '/')), String(d.exePath));
    await done(null);
  }

  if (MODE === 'started' || MODE === 'ledger') {
    const r = MODE === 'started' ? await post('start') : await get();
    const d = dataOf(r);
    H.check(results, (MODE === 'started' ? 'POST start' : 'GET status') + ' 回 200', r.status === 200, 'HTTP ' + r.status);
    H.check(results, 'reachable=true（真起的那个实例应答了）', d.reachable === true, String(d.reachable));
    H.check(results, 'owned=true 且 PID>0（归属判据用的是手里那个句柄，不是端口反查）',
      d.owned === true && Number(d.pid) > 0, 'owned=' + d.owned + ' pid=' + d.pid);
    H.check(results, 'version 读得回来（应答的确实是 Qdrant）', !!d.version, String(d.version));
    H.check(results, 'startedAtMs 有值（面板那行「拉起时刻」的唯一来源）', Number(d.startedAtMs) > 0, String(d.startedAtMs));
    H.check(results, 'reason 空（成功路径不许带半句解释）', !d.reason, String(d.reason));
    if (MODE === 'started') await done(null);

    // 夹具已在真库上建了三个集合（768 维那个是配置里在用的名字，另两家不是），
    // 并往第三家塞了两条真点 —— 前两家恒为 0 点，所以「点数」这一格只有在第三家身上才量得到值。
    // 维度这一格是 §8.3 陷阱 2 的同族第二次栽：少一层 config 时解析不报错、维度安静留零值。
    const a = row(d, COLL), b = row(d, OTHER), c = row(d, PTS);
    H.check(results, '集合清单恰好三行（N+1 次读取都回来了）', ((d.collections || []).length) === 3, JSON.stringify((d.collections || []).map(x => x && x.name)));
    H.check(results, '在用的那个集合：维度 768、点数 0、active=true',
      !!a && a.vectorSize === 768 && a.pointsCount === 0 && a.active === true, JSON.stringify(a));
    H.check(results, '另一个集合：维度 4、active=false（旗子只认配置名，不认「第一个」）',
      !!b && b.vectorSize === 4 && b.active === false, JSON.stringify(b));
    // 这一格是「点数」那一列唯一的非 0 见证：没有它，实现里把 pointsCount 写死成 0 也全绿。
    H.check(results, '塞过点的那一个：点数读得回 2（不是 0、不是缺格 —— 点数那一列的真值只在非 0 上量过）',
      !!c && c.pointsCount === 2 && c.active === false, JSON.stringify(c));
    H.check(results, 'exitReason 这一格在回包里（值可以空，键不许缺）',
      Object.prototype.hasOwnProperty.call(d, 'exitReason'), JSON.stringify(Object.keys(d)));
    await done(null);
  }

  if (MODE === 'second-start') {
    const r = await post('start');
    const m = msgOf(r);
    // 「已经由本程序起了」走的是 500 而不是 400：那不是环境没就位，是一次被拒的命令。
    // 这一格刻意只验「看得见」——状态码 5xx 与那句原话都在，用户就知道为什么第二下没动。
    H.check(results, '重复启动被拒时不是 200', r.status !== 200, 'HTTP ' + r.status);
    H.check(results, '拒的那句话点名「已由本程序启动」并带上 PID（不是沉默失败）',
      has(m, '已由本程序启动') && /PID \d+/.test(m), m);
    const g = await get();
    H.check(results, '被拒之后读数仍是同一个owned进程（没把在跑的那个判成停了）',
      dataOf(g).owned === true && dataOf(g).reachable === true, JSON.stringify({ o: dataOf(g).owned, r: dataOf(g).reachable }));
    await done(null);
  }

  if (MODE === 'stopped') {
    const r = await post('stop');
    const d = dataOf(r);
    H.check(results, 'POST stop 回 200（停的是我们自己那一个，所以有回包）', r.status === 200, 'HTTP ' + r.status);
    H.check(results, '停完 owned=false（同一次回包里就是动作之后的读数，不再补一次 GET）',
      d.owned === false && !d.pid, 'owned=' + d.owned + ' pid=' + d.pid);
    H.check(results, '停完 reachable=false（端口真的不再应答，不是「以为停了」）',
      d.reachable === false, String(d.reachable));
    H.check(results, 'exitReason 键在（被 Kill 那一次的退出原因落这一格，面板把它并进服务那一行下面）',
      Object.prototype.hasOwnProperty.call(d, 'exitReason'), JSON.stringify(Object.keys(d)));
    await done(null);
  }

  if (MODE === 'foreign-get' || MODE === 'foreign-post') {
    const g = await get();
    const d = dataOf(g);
    H.check(results, '别人占着那个地址时读数仍是 200（可读性不因归属而变）', g.status === 200, 'HTTP ' + g.status);
    H.check(results, 'owned=false（那不是本程序拉起的）', d.owned === false, String(d.owned));
    H.check(results, 'reason 说的是「应答了但不是就绪的 Qdrant」——decoy 回 503，就点名 503',
      has(d.reason, '连不上向量库') && has(d.reason, '503'), String(d.reason));
    if (MODE === 'foreign-get') await done(null);

    const s = await post('start');
    H.check(results, '端口被占时启动被拒（不是 200，也不是静默成功）', s.status !== 200, 'HTTP ' + s.status);
    H.check(results, '拒的那句同时说清「已有进程在监听」与「不是本程序起的」',
      has(msgOf(s), '已经有进程在监听') && has(msgOf(s), '不是本程序'), msgOf(s));
    const t = await post('stop');
    H.check(results, '代停别人 → 409', t.status === 409, 'HTTP ' + t.status);
    H.check(results, '409 的码是 NOT_OURS 且那句含「不是本程序」',
      codeOf(t) === 'NOT_OURS' && has(msgOf(t), '不是本程序'), codeOf(t) + ' / ' + msgOf(t));
    await done(null);
  }

  // ───────────────────────────────────────────── 浏览器段
  if (MODE === 'ui-owned' || MODE === 'ui-foreign') {
    if (!WID) { console.log('[qdrant-admin] 浏览器段要 workerId'); process.exit(2); }
    let browser = null;
    try {
      browser = await H.launch();
      const { page, h } = await H.openApp(browser, BASE, WID, {
        init: async (p) => {
          // 数**真发出去的请求**：这是「状态是纯读 + 动作只由用户发起」在浏览器里的取证面。
          // ⚠️ 必须用 addInitScript 而不是 evaluate：harness 的 openApp 在 page.goto **之前**调
          // init，evaluate 打的是导航前那张空页，一 goto 就全丢 —— 表现是窗口静悄悄变成 null，
          // 于是「一次 POST 都没发」这格会把「钩子没装上」读成「真的没发」。
          // addInitScript 登记在文档创建时执行，且每条补丁都包在 try 里，钩子自身出错也不许改判页面。
          await p.addInitScript(() => {
            try {
              window.__qreq = { get: 0, post: 0, urls: [] };
              const o = window.fetch;
              window.fetch = function (u, opt) {
                try {
                  const url = typeof u === 'string' ? u : (u && u.url) || '';
                  if (url.indexOf('/api/ai/qdrant/') >= 0) {
                    const m = ((opt && opt.method) || 'GET').toUpperCase();
                    if (m === 'GET') window.__qreq.get++; else if (m === 'POST') window.__qreq.post++;
                    window.__qreq.urls.push(m + ' ' + url);
                  }
                } catch (e) { /* 计数不许影响页面本身 */ }
                return o.apply(this, arguments);
              };
            } catch (e) { /* 钩子装不上时由下面那格「计数器已就位」红出来，不许静默 */ }
          });
        }
      });

      // 展开「更多」菜单：菜单项只有画出来了才谈得上点它
      await page.click('#tsMenuBtn');
      await page.waitForTimeout(1200);
      const menu = await page.evaluate(() => {
        const n = document.getElementById('tsMenuQdrant');
        if (!n) return null;
        const r = n.getBoundingClientRect();
        const cs = getComputedStyle(n);
        return { text: (n.innerText || '').trim(), w: r.width, h: r.height, display: cs.display, visibility: cs.visibility };
      });
      H.check(results, '菜单里有「Qdrant 管理」那一行，且真的画着（不是 display:none）',
        !!menu && menu.w > 40 && menu.h > 8 && menu.display !== 'none' && menu.visibility !== 'hidden', JSON.stringify(menu));

      // 整张菜单必须**在视口里**（2026-10-12 用户截图：第一次点开时最后一行掉出下沿，第二次才正常）。
      // 上面那格判的是「那一行画没画」——它 display 从头到尾都是 flex，那一格对这一族缺陷恒绿；
      // 这一格判的是它画在**哪儿**：「开机自动启动」那一行要等状态读数回来才摘掉 display:none，
      // 点开那一刻它不占位 ⇒ 按当时高度夹出来的 top 偏下，读数一落地弹层往下长高 ⇒ 越出下沿。
      // 尺子用这族已经认的那一把：量下沿 + 拿最后一行的中点回问 elementFromPoint（读 textContent
      // 或子节点的 computed 都判不出「掉到视口外」）。
      const place = await page.evaluate(() => {
        const p = document.getElementById('tsMenuPopup');
        const last = document.getElementById('tsMenuQdrant');
        if (!p || !last) return { missing: true };
        const pr = p.getBoundingClientRect();
        const lr = last.getBoundingClientRect();
        const cx = Math.round(lr.left + lr.width / 2), cy = Math.round(lr.top + lr.height / 2);
        const hit = document.elementFromPoint(cx, cy);
        const shown = Array.prototype.filter.call(p.children, function (c) {
          return getComputedStyle(c).display !== 'none';
        }).length;
        return {
          innerH: Math.round(window.innerHeight), popBottom: Math.round(pr.bottom),
          popH: Math.round(pr.height), lastTop: Math.round(lr.top), lastBottom: Math.round(lr.bottom),
          hit: !!(hit && (hit === last || last.contains(hit))), rows: shown
        };
      });
      H.check(results, '第一次点开：整张「更多」菜单在视口内、最后一行中点回问命中（异步显隐的行不许把它顶出下沿）',
        !!place && !place.missing && place.popBottom <= place.innerH
        && place.lastBottom <= place.innerH && place.hit === true, JSON.stringify(place));

      const info = await page.evaluate(() => window.__qreq ? { get: window.__qreq.get, post: window.__qreq.post } : null);
      // 先证计数器在：null 时后面那格会把「钩子没装上」误读成「真的没发过写请求」。
      H.check(results, '请求计数器已就位（addInitScript 活过了导航）', info !== null, JSON.stringify(info));
      H.check(results, '只是加载与展开菜单 → 一次 POST 都没发（起停必须由用户动作发起）',
        !!info && info.post === 0, JSON.stringify(info));

      // 同一块地皮上先开一页维护面板（角色预设，2026-10-29 起它也是工作区里的一页标签），
      // 再点「Qdrant 管理」：两页同时在栏上，但屏幕上一次只画一页 ——
      // 起 Qdrant 那一页必须把前一面板收下去，它的标签要还留在栏上（点回去还能回来）。
      await page.click('#tsMenuRolePresets');
      await page.waitForTimeout(900);
      const rpBeforeQ = await page.evaluate(() => ({
        panel: !document.getElementById('modalRolePresets').hidden,
        tab: !!document.querySelector('#workTabs [data-wt="rp"]')
      }));
      H.check(results, '开场前提：角色预设已作为一页标签开着',
        rpBeforeQ.panel === true && rpBeforeQ.tab === true, JSON.stringify(rpBeforeQ));
      await page.click('#tsMenuBtn');
      await page.waitForTimeout(400);
      await page.click('#tsMenuQdrant');
      await page.waitForTimeout(2500);

      const geo = await page.evaluate(() => {
        const p = document.getElementById('qdrantPanel');
        if (!p) return { missing: true };
        const r = p.getBoundingClientRect();
        // 图标条那一条的真实节点是 nav.tool-strip（42px 那一列的宽度只住在 .layout 的
        // grid-template-columns 里，这里量的是它画出来的右边界，不是再抄一遍 42）。
        const rail = document.querySelector('nav.tool-strip');
        // 面板现在铺满整个工作区：它的上沿对着顶栏下沿（＝.layout 顶）。
        // 2026-10-30 之前标签还是工作区第一行，那时这里量的是「标签条下沿」。
        const bar = document.querySelector('header.topbar');
        const railRight = rail ? rail.getBoundingClientRect().right : -1;
        const barBottom = bar ? bar.getBoundingClientRect().bottom : -1;
        const cx = Math.round(r.left + r.width / 2), cy = Math.round(r.top + r.height / 2);
        const hit = document.elementFromPoint(cx, cy);
        // 图标条与 .layout 自己的竖向读数：面板显形时它们不许变矮。
        // 这一格盯的是「面板是不是一个在流网格项」——在流时它会抢走第 1 行第 2 列到末列那整片格子，
        // 左栏与中栏被自动摆放推进隐式行，覆盖就只剩上半屏（首轮实测：图标条 583/860）。
        const lb = document.querySelector('section.layout').getBoundingClientRect();
        const railBox = rail ? rail.getBoundingClientRect() : null;
        const leftBox = document.getElementById('colLeft');
        return {
          active: p.classList.contains('active'),
          display: getComputedStyle(p).display,
          left: Math.round(r.left), right: Math.round(r.right), top: Math.round(r.top), bottom: Math.round(r.bottom),
          width: Math.round(r.width), height: Math.round(r.height),
          railRight: Math.round(railRight), barBottom: Math.round(barBottom),
          railH: railBox ? Math.round(railBox.height) : -1,
          layoutH: Math.round(lb.height),
          // 左栏此刻被面板盖住，但它的格子还在原处 —— 用几何而不是可见性判「有没有被推下去」
          leftTop: leftBox ? Math.round(leftBox.getBoundingClientRect().top) : -1,
          innerW: window.innerWidth, innerH: window.innerHeight,
          hitInside: !!hit && (p === hit || p.contains(hit)),
          hitTag: hit ? (hit.id || hit.className || hit.tagName) : 'null',
          // 点面板之前摆上去的那张维护窗体必须已经不显形（同一时刻只画一页），
          // 但它的标签还留在栏上 —— 加 * 的是当前那一页。
          regionsOpen: Array.prototype.slice.call(document.querySelectorAll('.modal.region'))
            .filter(m => !m.hidden).map(m => m.id),
          tabs: Array.prototype.slice.call(document.querySelectorAll('#workTabs .wt-tab'))
            .map(t => t.getAttribute('data-wt') + (t.classList.contains('active') ? '*' : ''))
        };
      });
      H.check(results, '起 Qdrant 这页时前一面板收下去（.modal.region 一张都不留）',
        JSON.stringify(geo.regionsOpen) === '[]', JSON.stringify(geo.regionsOpen));
      H.check(results, '两页标签同时在栏上，当前那一页是 Qdrant（角色预设的标签没被摘掉，点回去还能回来）',
        JSON.stringify(geo.tabs) === JSON.stringify(['home', 'rp', 'qdrant*']), JSON.stringify(geo.tabs));
      // 关掉一页**不在前台**的标签：只摘它自己，前台这一页一像素都不许动
      //（这里也是后面那条 Esc 判据的前提：栏上只剩 home 与 qdrant，Esc 收掉 qdrant 之后
      // 没有「左边的邻居」可落，量到的画面变化就只可能是 Esc 自己干的）。
      // 关闭钮只在指针移到标签上时才显形（2026-10-30 裁定），所以先 hover 那枚标签。
      await page.hover('#workTabs [data-wt="rp"]');
      await page.click('#workTabs [data-wt-close="rp"]');
      await page.waitForTimeout(300);
      const closedInactive = await page.evaluate(() => ({
        tabs: Array.prototype.map.call(document.querySelectorAll('#workTabs .wt-tab'), t => t.getAttribute('data-wt')),
        qdrantActive: document.getElementById('qdrantPanel').classList.contains('active'),
        rpHidden: document.getElementById('modalRolePresets').hidden
      }));
      H.check(results, '关掉非前台那页：只摘它自己的标签，Qdrant 这页仍在前台、角色预设仍收着',
        JSON.stringify(closedInactive.tabs) === JSON.stringify(['home', 'qdrant'])
        && closedInactive.qdrantActive === true && closedInactive.rpHidden === true,
        JSON.stringify(closedInactive));
      H.check(results, '面板 .active 且 display 不是 none（画出来了才算覆盖）',
        geo.active === true && geo.display !== 'none', JSON.stringify({ a: geo.active, d: geo.display }));
      H.check(results, '左缘贴住图标条右侧（覆盖从 42px 那条栏的右边界开始，不压住它）',
        geo.railRight >= 0 && Math.abs(geo.left - geo.railRight) <= 2, 'left=' + geo.left + ' railRight=' + geo.railRight);
      H.check(results, '顶边贴住工作区顶（＝顶栏下沿，标签在顶栏里）',
        geo.barBottom >= 0 && Math.abs(geo.top - geo.barBottom) <= 2,
        'top=' + geo.top + ' barBottom=' + geo.barBottom);
      H.check(results, '右缘到窗口右缘（含右侧 dock 那一整块都被盖住）',
        geo.innerW - geo.right <= 2, 'right=' + geo.right + ' innerW=' + geo.innerW);
      H.check(results, '面板中心那一像素命中面板自己（中间没隔着旧界面）', geo.hitInside === true, '命中=' + geo.hitTag);
      // 竖向覆盖用「底边贴窗口底边」表达，而不是裸尺寸闸：写死的高度阈值两头都不诚实 ——
      // 首轮它把 375 判成红，而那个 375 恰恰就是缺陷本身（面板占第 1 行、旧界面掉到下面几行），
      // 换成几何之后同一格既说得清「铺到窗口下缘」，也不必猜视口多高。
      H.check(results, '底边贴住窗口底边（覆盖一直铺到窗口下缘，不是半截的一块）',
        Math.abs(geo.bottom - geo.innerH) <= 2 && geo.height > 80,
        'bottom=' + geo.bottom + ' innerH=' + geo.innerH + ' h=' + geo.height);
      // 面板显形不许动到旧界面的那一套格子：图标条与左栏都还从标签条下方一直铺到窗口底。
      // 这一格与上一格是一对 —— 只看面板自己的话，「它占第 1 行、别人被挤下去」那种形状照样能过。
      H.check(results, '面板显形没把旧界面推下去：图标条仍是整条高',
        geo.railH >= geo.layoutH - 2, 'railH=' + geo.railH + ' layoutH=' + geo.layoutH);
      H.check(results, '面板显形没把旧界面推下去：左栏的顶还在工作区顶（顶栏下沿）',
        geo.leftTop >= 0 && Math.abs(geo.leftTop - geo.barBottom) <= 2,
        'leftTop=' + geo.leftTop + ' barBottom=' + geo.barBottom);

      // 2026-10-12 第二次改判：header 那条状态行与三枚钮整条退场，读数改挂在「向量服务」那一行自己身上，
      // 所以这一眼量的不再是四个 id，而是三行读数 + 那一枚起停合一的钮的面文。
      // 按 data-qp-info 取而不是按 nth-child：行序是排版，行名才是契约（与上面那四枚卡片同一把尺）。
      const head = await page.evaluate(() => {
        const g = (a) => {
          const n = document.querySelector('#qdrantPanel [data-qp-info="' + a + '"]');
          return n ? (n.textContent || '').trim() : null;
        };
        const b = (a) => {
          const n = document.querySelector('#qdrantPanel [data-qp="' + a + '"]');
          return n ? { disabled: !!n.disabled, text: (n.textContent || '').trim() } : null;
        };
        return {
          server: g('server'), svc: g('svc'), svcNote: g('svc-note'), auto: g('auto-start'),
          toggle: b('qd-toggle'), refresh: b('qd-refresh'),
        };
      });
      if (MODE === 'ui-owned') {
        H.check(results, '服务那一行说「本程序拉起」并带 PID（归属与「在不在应答」分开说，版本并在这句里）',
          has(head.svc, '运行中') && has(head.svc, '本程序拉起') && has(head.svc, 'PID'), String(head.svc));
        H.check(results, '地址那一行有值（回包里有 baseUrl 就该画出来，不许停在「—」）',
          !!head.server && head.server.indexOf('—') < 0, String(head.server));
        H.check(results, '服务那行下面空着（成功路径没有一句解释可写）', head.svcNote === '', String(head.svcNote));
        // 自动拉起那一行（ai.kb.autoStart）：这一段那份数据根在 config.properties 里显式写了 false，
        // 屏幕上就必须出现「关」那一句，而不是停在出厂的「—」。
        // 这里判「有字且不是 —」而不是逐字比那半句文案：措辞会随口径改，而「回包里有这一格 ⇒
        // 那一格真的被画了」这条契约不会。「开」那一臂由下面 boot 段在 HTTP 侧量，两臂的字面本身
        // 归 static_qdrant_admin_fence_test.go 那把三态闸。
        H.check(results, '自动拉起那一行画的是「关」（回包给了 false，那一行不许停在「—」）',
          has(head.auto, '关') && head.auto.indexOf('—') < 0, String(head.auto));
        // 那一枚钮此刻的面文必须是「停止」——它按 reachable 换面，而「按下去发哪一发」读的是同一枚旗子。
        // 这一格是那条同源契约在界面上的唯一证据（另一半天生在下面 ui-foreign 那一格：foreign 时它按下去
        // 发的是 stop，被映像名闸拒掉）。
        H.check(results, '在应答且属于本程序时，那一枚钮的面文是「停止」（不是永远写着「启动」的那一枚）',
          head.toggle && head.toggle.text === '停止' && head.toggle.disabled === false, JSON.stringify(head.toggle));
        const tbl = await page.evaluate(() => {
          const ths = [].map.call(document.querySelectorAll('#qpList th'), (n) => (n.textContent || '').trim());
          const rows = [].map.call(document.querySelectorAll('#qpList tbody tr'), (tr) => ({
            cells: [].map.call(tr.querySelectorAll('td'), (td) => (td.textContent || '').trim()),
            flag: !!tr.querySelector('.qp-flag'),
            acts: [].map.call(tr.querySelectorAll('[data-qp]'), (b) => b.getAttribute('data-qp')),
          }));
          const empty = document.querySelector('#qpList .qp-empty');
          // 四枚统计卡片：按 data-qp-info 取，不按 nth-child —— 卡片顺序是排版，格子名才是契约。
          const tiles = {};
          [].forEach.call(document.querySelectorAll('#qpInfo [data-qp-info]'), (n) => {
            if (n.getAttribute('data-qp-info').indexOf('tile-') === 0) tiles[n.getAttribute('data-qp-info')] = (n.textContent || '').trim();
          });
          return { ths, rows, empty: empty ? empty.textContent.trim() : null, tiles };
        });
        H.check(results, '表头五列齐（集合/状态/向量维度/点数/操作）',
          tbl.ths.join('|') === '集合|状态|向量维度|点数|操作', tbl.ths.join('|'));
        const ra = tbl.rows.find((r) => has(r.cells[0], COLL));
        const rb = tbl.rows.find((r) => has(r.cells[0], OTHER));
        H.check(results, '在用的集合画成一行：维度 768、点数 0、旗子「知识库在用」',
          !!ra && ra.flag === true && has(ra.cells[0], '知识库在用') && ra.cells[2] === '768' && ra.cells[3] === '0', JSON.stringify(ra));
        H.check(results, '另一个集合没有旗子（旗子由配置名决定，不是「第一行」）',
          !!rb && rb.flag === false, JSON.stringify(rb));
        H.check(results, '没有「读不到集合清单」那句空态（应答了就不该出现）', tbl.empty === null, String(tbl.empty));
        // 「操作」那一列的两枚钮各有各的闸：清空对**在用**的那一个也开放（那是重灌前清库的入口），
        // 删除却偏不能 —— 后端 DeleteCollection 闸着它，前端画一枚钮就是骗人挨一发 400。
        H.check(results, '在用的那一行只有「清空」、没有「删除」（不给入口比给了一发被拒的入口诚实）',
          !!ra && ra.acts.indexOf('clear') >= 0 && ra.acts.indexOf('delcol') < 0, JSON.stringify(ra && ra.acts));
        H.check(results, '没在用的那一行两枚都有（清空 + 删除）',
          !!rb && rb.acts.indexOf('clear') >= 0 && rb.acts.indexOf('delcol') >= 0, JSON.stringify(rb && rb.acts));
        // 四枚卡片读的是同一次 /status：任何一格停在「—」都说明那一半的漏斗没接上
        //（集合数与总点数各读各的时，删一个集合就会画成「4 个集合 / 80 点」那种半新半旧）。
        H.check(results, '统计卡片四格都有字（没有一格停在出厂的「—」）',
          ['tile-svc', 'tile-cols', 'tile-points', 'tile-active'].every((k) => !!tbl.tiles[k] && tbl.tiles[k] !== '—'),
          JSON.stringify(tbl.tiles));
        H.check(results, '统计卡片说的是这一次读数的真值：运行中 / 3 个集合 / 2 个点 / 在用的是 COLL',
          tbl.tiles['tile-svc'] === '运行中' && tbl.tiles['tile-cols'] === '3'
          && tbl.tiles['tile-points'] === '2' && has(tbl.tiles['tile-active'], COLL),
          JSON.stringify(tbl.tiles));
        const addr = await page.evaluate(() => {
          const g = (a) => document.querySelector('#qdrantPanel [data-qp="' + a + '"]');
          const note = document.querySelector('#qpInfo [data-qp-info="probe-note"]');
          return {
            copyServer: !!g('copy-server'), probe: !!g('probe'),
            toggle: !!g('qd-toggle'), refresh: !!g('qd-refresh'),
            // 退场那一批：动作改挂到读数行之后，「复制」只剩地址这一处（copy-base/copy-exe），
            // header 那三枚钮整条不在（qpStartBtn/qpStopBtn/qpRefreshBtn，连同那条状态行 qpState）。
            stale: ['copy-base', 'copy-exe'].filter((a) => !!g(a))
              .concat(['qpStartBtn', 'qpStopBtn', 'qpRefreshBtn', 'qpState', 'qpNotice']
                .filter((i) => !!document.getElementById(i))),
            probeEmpty: !!note && (note.textContent || '').trim() === ''
          };
        });
        H.check(results, '地址那一行挂着「复制」与「测试连接」，服务那一行挂着起停与刷新（四枚都在）',
          addr.copyServer === true && addr.probe === true && addr.toggle === true && addr.refresh === true,
          JSON.stringify(addr));
        H.check(results, 'header 那三枚钮与「复制本机程序」那两枚都已退场（面板里点名找它们，一枚都不许在）',
          addr.stale.length === 0, JSON.stringify(addr.stale));
        H.check(results, '探测回执那一格此刻还空着（没按过的格子不许先有一句话）',
          addr.probeEmpty === true, JSON.stringify(addr));
      } else {
        // 别人那份真在应答时，服务那一行必须把「在应答」与「不是我起的」两件事分开说。
        // owned 与 reachable 在回包里是两格（handler 只翻译，不再拼判据），画成一句话时也不许合并。
        H.check(results, '服务那一行两半都说：运行中 + 不是本程序拉起',
          has(head.svc, '运行中') && has(head.svc, '不是本程序'), String(head.svc));
        // 反向那一格盯的是「别替别人的进程认领」：owned=false 时那一行不许出现 PID。
        // ⚠️ 判据不能写成「不含『本程序拉起』」——「不**是**本程序拉起的」里就含着那一串，
        // 那种写法会把正确的读数判成红（本行注释就是那次红留下的形状）。
        H.check(results, '服务那一行没有报 PID（那个进程不属于本程序，报出来就是替它认领）',
          head.svc.indexOf('PID') < 0, String(head.svc));
        // 同一份旗子在这一侧把钮换成「停止」：它按下去就是下面那一发被映像名闸拒掉的 stop。
        H.check(results, '别人在应答时那一枚钮的面文仍是「停止」（它认的是 reachable，不是 owned）',
          head.toggle && head.toggle.text === '停止', JSON.stringify(head.toggle));
      }

      // 按动作：每一次点击都必须真的发一次 POST，且拒的那句话说得出来。
      // 两种脸各点各的，而这一族在 2026-10-12 只剩一枚钮，于是两侧能点的不是同一臂：
      // · ui-owned 面文是「停止」，按下去会**真的**收掉本程序拥有的那一个进程，后面每一段都跟着倒
      //   ——所以这一侧不点它，只量面文（上面那格）与「刷新」那一发 GET；
      // · ui-foreign 面文也是「停止」，但按下去发的那一发会被映像名闸拒掉（不代停别人的进程），
      //   状态一点不变 ⇒ 这一侧才量得起起停那两发的 POST 出口。
      // 代价如实登记：这一枚钮「启动」那一臂在浏览器里没有格（它只在 boot 段以 HTTP 侧被量过）。
      const clicks = MODE === 'ui-owned'
        ? []
        : [['#qdrantPanel [data-qp="qd-toggle"]', '不是本程序', '不代停']];
      if (MODE === 'ui-owned') {
        const b0 = await page.evaluate(() => ({ get: (window.__qreq || {}).get, post: (window.__qreq || {}).post }));
        await page.click('#qdrantPanel [data-qp="qd-refresh"]');
        await page.waitForTimeout(1800);
        const b1 = await page.evaluate(() => ({ get: (window.__qreq || {}).get, post: (window.__qreq || {}).post }));
        H.check(results, '按「刷新」真的重发了一次状态读（恰好一发 GET），且一发都没写成',
          b1.get === b0.get + 1 && b1.post === b0.post, JSON.stringify({ b0, b1 }));
      }
      for (const [sel, needle, also] of clicks) {
        const before = await page.evaluate(() => (window.__qreq || {}).post);
        await page.click(sel);
        await page.waitForTimeout(2500);
        const mid = await page.evaluate(() => (window.__qreq || {}).post);
        H.check(results, '按下 ' + sel + ' 真的发出了一次 POST',
          mid === before + 1, 'before=' + before + ' after=' + mid);
        const toast = await page.evaluate(() => {
          const all = document.querySelectorAll('#toasts .toast');
          const n = all.length ? all[all.length - 1] : null;   // 最近那一条：一次会话里可能已经有别的 toast
          return n ? (n.textContent || '').trim() : null;
        });
        H.check(results, '那一次被拒的提示看得见（toast 带「' + needle + '」）',
          !!toast && has(toast, needle), String(toast));
        if (also) {
          H.check(results, '同一句里还带得上「' + also + '」（拒绝的理由不止一半）',
            !!toast && has(toast, also), String(toast));
        }
      }
      // 动作之后读数不许翻面：ui-foreign 那一发被拒（进程仍属于别人），ui-owned 那一发只是重读
      //（同一份归属，一句都不该变）。两种脸在这一格都不许看见「归属换了」。
      const after = await page.evaluate(() => {
        const n = document.querySelector('#qdrantPanel [data-qp-info="svc"]');
        return n ? (n.textContent || '').trim() : null;
      });
      H.check(results, '按完那几下之后服务那一行没有说谎（仍是同一个归属读数）',
        after === head.svc || (MODE === 'ui-owned' ? has(after, '本程序拉起') : has(after, '不是本程序')),
        'before=' + head.svc + ' after=' + after);

      // ── 「库信息」那一格补进来的五个动作（2026-10-12 第二次改判）──────────────────
      //
      // 计数口径沿用上面那一条：每一次点击要么恰好发出一发 POST，要么**当场一发都不发**。
      // 后者才是这一族的承重墙——「清空要把名字逐字打一遍」那道闸若只在后端，界面会先把
      // 那一发删库请求发出去再吃一发 400，而用户输入框里打的明明是另一个名字。
      // 整场 POST 的总数由下面那格统一收口，所以这里每加一次真写就要 want++。
      let want = clicks.length;
      const dialogs = [];
      page.on('dialog', (d) => { dialogs.push(d.message()); d.dismiss().catch(() => { }); });
      const postCount = () => page.evaluate(() => (window.__qreq || {}).post);

      if (MODE === 'ui-owned') {
        // ① 只读探测：按下去真发一发，回执要当场说清「这只是探一下，没改任何配置」。
        const p0 = await postCount();
        await page.click('#qdrantPanel [data-qp="probe"]');
        await page.waitForTimeout(2000);
        want++;
        const p1 = await postCount();
        H.check(results, '按下「测试连接」真的发出了一次 POST', p1 === p0 + 1, 'before=' + p0 + ' after=' + p1);
        const probeNote = await page.evaluate(() => {
          const n = document.querySelector('#qpInfo [data-qp-info="probe-note"]');
          return n ? (n.textContent || '').trim() : null;
        });
        H.check(results, '探测回执看得见，且当场说明它是只读的（左边就是地址，用户会以为点一下就改了它）',
          !!probeNote && (has(probeNote, '连通') || has(probeNote, '不通')) && has(probeNote, '只读探测'), String(probeNote));

        // ② 新建集合：开合一次请求都不发；空名字提交由后端拒，那句原话必须递进 create-note，
        //    界面不许自己编一句「请填写集合名」。
        const c0 = await postCount();
        await page.click('#qdrantPanel [data-qp="newcol"]');
        await page.waitForTimeout(500);
        const formOpen = await page.evaluate(() => {
          const box = document.querySelector('#qpInfo [data-qp-info="newcol"]');
          return !!box && !box.hidden && box.getBoundingClientRect().height > 10;
        });
        H.check(results, '按「新建集合」把表单画出来了，且一发请求都没发',
          formOpen === true && (await postCount()) === c0, 'open=' + formOpen);
        await page.click('#qdrantPanel [data-qp="create"]');
        await page.waitForTimeout(2000);
        want++;
        const createNote = await page.evaluate(() => {
          const n = document.querySelector('#qpInfo [data-qp-info="create-note"]');
          return n ? (n.textContent || '').trim() : null;
        });
        H.check(results, '空名字建集合被后端拒时，那句原话原样画在表单下面（界面不另编一句）',
          has(createNote, '集合名为空'), String(createNote));
        await page.click('#qdrantPanel [data-qp="create-cancel"]');
        await page.waitForTimeout(400);
        const formClosed = await page.evaluate(() => {
          const box = document.querySelector('#qpInfo [data-qp-info="newcol"]');
          return !!box && box.hidden === true;
        });
        H.check(results, '「取消」收得掉表单，且取消本身一发都不发',
          formClosed === true && (await postCount()) === c0 + 1, 'closed=' + formClosed + ' post=' + (await postCount()));

        // ③ 清空：名字逐字闸在界面这一半就得拦下来 —— 打错名字时**一发都不许发出去**。
        const rowIdx = await page.evaluate((name) => {
          const rows = [].slice.call(document.querySelectorAll('#qpList tbody tr'));
          return rows.findIndex((tr) => {
            const q = tr.querySelector('[data-qp-qcol]');
            return q && q.getAttribute('data-qp-qcol') === name;
          }) + 1;
        }, COLL);
        const CLR = '#qpList tbody tr:nth-child(' + rowIdx + ') [data-qp="clear"]';
        const k0 = await postCount();
        await page.click(CLR);
        await page.waitForTimeout(500);
        await page.fill('#qdrantPanel [data-qp-clear="name"]', '名字打错的那一个');
        await page.click('#qdrantPanel [data-qp="clear-yes"]');
        await page.waitForTimeout(900);
        const gate = await page.evaluate(() => ({
          hidden: document.querySelector('#qpInfo [data-qp-info="clear"]').hidden,
          note: (document.querySelector('#qpInfo [data-qp-info="clear-note"]') || {}).textContent
        }));
        H.check(results, '名字逐字对不上时，那一发清空当场就没发出去（不是发给后端再吃 400）',
          (await postCount()) === k0, '期望 ' + k0 + ' 实得 ' + (await postCount()));
        H.check(results, '拦下来那一句说得清「要逐字打一遍」，确认框还开着（用户得能接着改）',
          gate.hidden === false && has(String(gate.note), '逐字'), JSON.stringify(gate));
        // 名字打对了才真的发那一发：这是「闸是逐字比对，不是永远说不匹配」的正对照。
        await page.fill('#qdrantPanel [data-qp-clear="name"]', COLL);
        await page.click('#qdrantPanel [data-qp="clear-yes"]');
        await page.waitForTimeout(2500);
        want++;
        const k1 = await postCount();
        H.check(results, '名字逐字打对时，清空真的发了一发 POST 并收掉了确认框',
          k1 === k0 + 1 && gate.hidden === false, 'post=' + k1);

        // ④ 删除：二次确认被驳回时一发都不发（后端那道闸也在，但界面这层先拦才算看得见）。
        const d0 = await postCount();
        const dialogBefore = dialogs.length;
        await page.click('#qdrantPanel [data-qp="delcol"]');
        await page.waitForTimeout(800);
        H.check(results, '按下「删除」先问一句确认（window.confirm 带得上那个集合名）',
          dialogs.length > dialogBefore && has(dialogs[dialogs.length - 1], OTHER), JSON.stringify(dialogs.slice(-1)));
        H.check(results, '确认被驳回时一发 POST 都不发（不确认就删不掉任何东西）',
          (await postCount()) === d0, 'before=' + d0 + ' after=' + (await postCount()));

        // ⑤ 集合面：点集合名换到详情 + 向量点那一面。两读都走 GET，所以整场 POST 计数不许动。
        const f0 = await postCount();
        await page.click('#qpList [data-qp-qcol="' + COLL + '"]');
        await page.waitForTimeout(2500);
        const face = await page.evaluate(() => {
          const info = document.getElementById('qpInfo');
          const col = document.querySelector('#qdrantPanel [data-qp-info="colpanel"]');
          const g = (a) => { const n = document.querySelector('#qdrantPanel [data-qp-info="' + a + '"]'); return n ? (n.textContent || '').trim() : null; };
          const b = (a) => { const n = document.querySelector('#qdrantPanel [data-qp="' + a + '"]'); return n ? { disabled: !!n.disabled, text: (n.textContent || '').trim() } : null; };
          return {
            infoHidden: !!info.hidden,
            colShown: !!col && !col.hidden && col.getBoundingClientRect().height > 40,
            title: g('col-title'),
            drows: document.querySelectorAll('[data-qp-info="col-detail"] .kbmp-drow').length,
            note: g('col-note'), page: g('col-page'),
            prev: b('col-prev'), next: b('col-next'), del: b('col-delpts'),
            cards: document.querySelectorAll('[data-qp-info="col-list"] .kbmp-scard').length,
            sizeOpts: [].map.call(document.querySelectorAll('#qdrantPanel [data-qp-csize] option'), (o) => o.value),
          };
        });
        H.check(results, '点集合名换到集合面：信息面整层隐掉，集合面真画出来（不是叠在上面）',
          face.infoHidden === true && face.colShown === true, JSON.stringify({ h: face.infoHidden, c: face.colShown }));
        H.check(results, '集合面标题点名的是这个集合（不是上一个开过的、也不是空串）',
          has(face.title, COLL), String(face.title));
        H.check(results, '详情九格都画出来了（真 Qdrant 的段数/索引/度量走得到界面）',
          face.drows === 9, 'rows=' + face.drows);
        H.check(results, '空集合那句说实话（还没有向量点），翻页条说「已到末尾」',
          has(face.note, '还没有向量点') && has(face.page, '已到末尾') && face.cards === 0,
          JSON.stringify({ n: face.note, p: face.page, c: face.cards }));
        H.check(results, '第一页上一页灰着、没游标时下一页也灰着、一条没勾时「删除选中」灰着',
          face.prev.disabled === true && face.next.disabled === true && face.del.disabled === true,
          JSON.stringify({ prev: face.prev, next: face.next, del: face.del }));
        H.check(results, '每页条数只给 10/20/50 三档（给到 100 就是骗人：后端夹顶 50）',
          face.sizeOpts.join(',') === '10,20,50', face.sizeOpts.join(','));
        H.check(results, '换面那一趟只发 GET，一发 POST 都没多', (await postCount()) === f0,
          'before=' + f0 + ' after=' + (await postCount()));
        await page.click('#qdrantPanel [data-qp="col-back"]');
        await page.waitForTimeout(1500);
        const back = await page.evaluate(() => ({
          infoHidden: !!document.getElementById('qpInfo').hidden,
          colHidden: !!document.querySelector('#qdrantPanel [data-qp-info="colpanel"]').hidden,
        }));
        H.check(results, '「← 返回」换回信息面（两面各就各位，不是一起隐掉）',
          back.infoHidden === false && back.colHidden === true, JSON.stringify(back));

        // ⑥ 载荷那一格的**显示质量**（2026-10-12 用户截图：「json显示不够友好」——一根横向滚动条，
        //    读一条 Windows 长路径要左右拖）。上面 ⑤ 量的是空集合，从来没有一条真载荷上过屏，
        //    所以这一族的「看载荷」在这面压根没有格（判据只住在画布那面的 verify_knowledge_node.js）。
        //    尺子刻意不读类名：多行与「不横向溢出」都是量出来的，CSS 里那两行声明只是成因。
        await page.click('#qpList [data-qp-qcol="' + PTS + '"]');
        await page.waitForTimeout(2500);
        const ptsFace = await page.evaluate(() => {
          const g = (a) => { const n = document.querySelector('#qdrantPanel [data-qp-info="' + a + '"]'); return n ? (n.textContent || '').trim() : null; };
          return {
            title: g('col-title'), note: g('col-note'), page: g('col-page'),
            cards: document.querySelectorAll('[data-qp-info="col-list"] .kbmp-scard').length,
          };
        });
        H.check(results, '点第二个集合名换到它的点面：两条真点画出两张卡（同一枚开关第二次可用）',
          has(ptsFace.title, PTS) && ptsFace.cards === 2 && has(ptsFace.page, '扫过 2 行'),
          JSON.stringify(ptsFace));
        // ⚠️ 两枚计数器必须在**换面之后**才取基线：换面那一趟自己发两发 GET（详情 + 点页），
        //    把 g0 提到点集合名之前，这一格量的就成了「换面 + 展开」两趟，永远红（实测 6→8）。
        const pre0 = await postCount();
        const g0 = await page.evaluate(() => (window.__qreq || {}).get);
        await page.click('#qdrantPanel [data-qp-info="col-list"] [data-qp="col-payload"]');
        await page.waitForTimeout(400);
        const shot = await page.evaluate(() => {
          const n = document.querySelector('#qdrantPanel [data-qp-info="col-list"] .kbmp-scard-payload');
          if (!n) return { missing: true };
          const cs = getComputedStyle(n);
          const text = n.textContent || '';
          return {
            text,
            lines: text.split('\n').length,
            whiteSpace: cs.whiteSpace,
            h: Math.round(n.getBoundingClientRect().height),
            scrollW: Math.round(n.scrollWidth), clientW: Math.round(n.clientWidth),
            btn: (document.querySelector('#qdrantPanel [data-qp-info="col-list"] [data-qp="col-payload"]') || {}).textContent,
          };
        });
        const pre1 = await postCount();
        const g1 = await page.evaluate(() => (window.__qreq || {}).get);
        H.check(results, '展开载荷是纯前端开关：那一下 GET 与 POST 一个都没多发（载荷随这一页一起回来）',
          pre0 === pre1 && g1 === g0, JSON.stringify({ p0: pre0, p1: pre1, g0, g1 }));
        H.check(results, '载荷排成多行（每个键一行），且那一格不是不许折行的 white-space: pre',
          !shot.missing && shot.h > 20 && shot.lines >= 6 && shot.whiteSpace !== 'pre',
          JSON.stringify({ lines: shot.lines, ws: shot.whiteSpace, h: shot.h }));
        // 这一格就是截图里那根滚动条：折行失效时 scrollWidth 会顶到那条长路径的全宽。
        H.check(results, '那一格没有横向溢出（scrollWidth 不超 clientWidth —— 读路径不许左右拖）',
          !shot.missing && shot.scrollW <= shot.clientW + 1,
          JSON.stringify({ scrollW: shot.scrollW, clientW: shot.clientW }));
        let ptsObj = null, ptsErr = '';
        try { ptsObj = JSON.parse(shot.text); } catch (e) { ptsErr = String((e && e.message) || e); }
        H.check(results, '折行只是排版：那一份仍然能 JSON.parse、字段一个没少（长路径整条读得回来）',
          ptsObj !== null && has(String(ptsObj.source_name || ''), PTS_LONG_NAME)
          && has(String(ptsObj.source_path || ''), PTS_LONG_NAME),
          'err=' + ptsErr + ' text=' + String(shot.text).slice(0, 200));
        H.check(results, '展开后那枚钮面翻成「收起载荷」，再点一次真的收掉',
          has(String(shot.btn), '收起载荷'), String(shot.btn));
        await page.click('#qdrantPanel [data-qp-info="col-list"] [data-qp="col-payload"]');
        await page.waitForTimeout(300);
        const collapsed = await page.evaluate(() => document.querySelectorAll(
          '#qdrantPanel [data-qp-info="col-list"] .kbmp-scard-payload').length);
        H.check(results, '第二次点下去载荷退场（开关有下文，不是一枚只进不退的钮）',
          collapsed === 0, 'still open=' + collapsed);
        await page.click('#qdrantPanel [data-qp="col-back"]');
        await page.waitForTimeout(1200);
      }

      // 关闭两条路：标签上那枚 ✕ 与 Esc。只收这一页，不许连着把别的层一起关掉。
      // ✕ 平时不显形（只在悬停那枚标签时出现），先 hover。
      await page.hover('#workTabs [data-wt="qdrant"]');
      await page.click('#workTabs [data-wt-close="qdrant"]');
      await page.waitForTimeout(400);
      const closedByBtn = await page.evaluate(() => {
        const p = document.getElementById('qdrantPanel');
        return { active: p.classList.contains('active'), display: getComputedStyle(p).display,
          tabGone: !document.querySelector('#workTabs [data-wt="qdrant"]') };
      });
      H.check(results, '按标签上的 ✕ 收得掉这一页（.active 撤了、display 回到 none、标签一并摘掉）',
        closedByBtn.active === false && closedByBtn.display === 'none' && closedByBtn.tabGone === true,
        JSON.stringify(closedByBtn));

      await page.click('#tsMenuBtn');
      await page.waitForTimeout(900);
      await page.click('#tsMenuQdrant');
      await page.waitForTimeout(1600);
      const reopened = await page.evaluate(() => document.getElementById('qdrantPanel').classList.contains('active'));
      H.check(results, '再点开仍然显形（收起不是「一次性的」）', reopened === true, String(reopened));
      // 收起必须把集合面那份状态袋一起丢掉：面板 DOM 是常驻复用的，不重置的话
      // 下一次点菜单里那句「Qdrant 管理」会直接落进上一次那个集合的翻页面上。
      const reopenedFace = await page.evaluate(() => ({
        infoHidden: !!document.getElementById('qpInfo').hidden,
        colHidden: !!document.querySelector('#qdrantPanel [data-qp-info="colpanel"]').hidden
      }));
      H.check(results, '收起再开时落在信息面（上一次的集合面状态没有被留在屏上）',
        reopenedFace.infoHidden === false && reopenedFace.colHidden === true, JSON.stringify(reopenedFace));

      const layers = await page.evaluate(() => {
        const modals = [].filter.call(document.querySelectorAll('.modal'), (n) => n.offsetParent !== null).map((n) => n.id || n.className);
        return { modals, panel: document.getElementById('qdrantPanel').classList.contains('active') };
      });
      await page.keyboard.press('Escape');
      await page.waitForTimeout(500);
      const afterEsc = await page.evaluate(() => ({
        panel: document.getElementById('qdrantPanel').classList.contains('active'),
        still: [].filter.call(document.querySelectorAll('.modal'), (n) => n.offsetParent !== null).map((n) => n.id || n.className),
      }));
      H.check(results, 'Esc 收掉这一块面板', afterEsc.panel === false, String(afterEsc.panel));
      H.check(results, 'Esc 只收这一层（没有连带关掉别的弹窗层）',
        JSON.stringify(afterEsc.still) === JSON.stringify(layers.modals), '开面板前=' + JSON.stringify(layers.modals) + ' 按完之后=' + JSON.stringify(afterEsc.still));

      // 整场 POST 次数从 urls 数（不是读 .post 旗子）：这一格要的是「哪几次写请求真的发出去了」。
      // null 保护是必需的：计数器没就位时这里要报「null」，不能让 TypeError 把整段判据带走。
      const wreq = await page.evaluate(() => {
        const q = window.__qreq;
        if (!q || !Array.isArray(q.urls)) return null;
        return q.urls.filter((u) => u.indexOf('POST') === 0).length;
      });
      // 次数按模式给死（owned：探测 + 空名字建集合 + 逐字打对的那次清空，共三发；
      // foreign：只有那一枚被映像名闸拒掉的起停，共一发），而不是「大概就那几发」：
      // 放宽到这里就等于把「多出来的一次隐式写」放过去，而那一发正是这一族最贵的缺陷形状。
      // 2026-10-12 第二次改判后 owned 那一列少了「起停那一次」——header 那三枚钮退场后，
      // 这一面唯一安全可点的起停臂在 foreign 侧，owned 侧那一按会真收掉自己的进程。
      // want 在上面那五个动作里逐次 ++，所以新增一发真写时忘了登记，这一格会当场报数不对。
      H.check(results, '整场只有那几次按钮点击发过 POST（展开菜单/刷新/开合面板/换面/被拦下的动作一次都没写）',
        wreq === want, 'POST 次数=' + wreq + ' 期望=' + want);

      H.check(results, '页面没有 JS 报错（面板这条链一次都没抛）',
        (h.pageErrors || []).length === 0, (h.pageErrors || []).slice(0, 2).join(' / '));

      await page.close().catch(() => {});
      await done(browser);
    } catch (e) {
      console.log('[qdrant-admin][异常] ' + (e && e.message));
      if (browser) await browser.close().catch(() => {});
      process.exit(2);
    }
  }

  console.log('[qdrant-admin] 未知 mode: ' + MODE);
  process.exit(2);
})();
