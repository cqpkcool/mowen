// 桌面壳无边框形状的窗口把手：浏览器级验证（真进程 + headless Chromium，壳由假的桥冒充）。
//
// 这一族为什么值得单独起一次浏览器：判据住在**地址片段**里，而片段不出网络、不进服务端日志 ——
// Go 侧的单元测试只能证「shellMarker 拼出了那段字符串」，证不了「页面读到它并据此长了东西」。
// 中间那一环（换源以后 location.replace 到带片段的地址、app.js 在片段上认人）只有真浏览器能跑。
//
// 为什么可以不用 Wails 就跑：页面与壳之间唯一的通道是 window.chrome.webview.postMessage。
// 本脚本在导航前把它换成一个数组收集器，于是「投出去的那条消息」变成可断言的读数。
// ⚠️ 这套假桥证的是**页面这一侧接线对了**；「壳收到消息之后窗口真的动没动」是另一半，
//    那一半住在 scratch/frametest 那一轮的真机实测里（拖动/缩放/最小化/最大化/藏起，27 项）。
//    两边合起来才是这一族，任何一边单独绿都不算。
//
// 断言清单（C = chrome）：
//   C1 片段在 → html 挂上 sb-frameless（CSS 那一族窗框规则的唯一开关）
//   C2 三枚窗口钮真可见、各有可点的盒（不是 hidden 也没被 display:flex 盖过）
//   C3 八条边框带各有非零命中区，且**光标形状与它自己的边名相配**（CSS 与标记同源）
//   C4 点三枚钮分别投 Wm / Wt / WH —— 其中关闭那枚按片段里的 close=hide 走 WH
//   C5 顶部栏空白处按下投 drag；按在钮上不投（否则那一下把窗口拖走、click 永远等不到）
//   C6 双击顶部栏投 Wt（同一条消息：分发器上最大化/还原是同一个 toggle）
//   C7 每条带子按下投 resize:<自己的边名>
//   C8 界面贴到窗沿：body 四边零内衬，顶部栏仍贴着窗口顶沿（没有第二条栏）
//   C8a 四条带子同宽 4px，且 ✕ 的右余量大于带子（滚动条那一格 headless 量不到，见该格注释）
//   C8b 顶部那 4px 归 n-resize 而不是 drag：带子压在栏上面
//   C9 反面：同一份页面不带片段时把手整族不出现，且**假的桥仍在**（证明桥不是判据、片段才是）
//   C10 close=quit 时那枚关闭钮改投 Q（投错的一侧是「窗口藏了而进程还在」）
//   C11 全程零 console.error / 零 pageerror：多出来的这一族不该以抛错为代价
//   C12~C16/C19 「把地址交给系统浏览器」那两层代理（#43）：哪一次点击被接走、送出去的是绝对地址、
//        原来的导航有没有被掐掉、协议相对写法补全成了什么，以及三种**不该接**的形状（同源普通导航 / mailto: / 没有片段）
//   C18 这条路由真的挂在服务上，且**两道闸门放行自己的页面**（真 HTTP 从 127.0.0.1 进来、
//        Origin 是自己 ⇒ 最多走到白名单被拒成 400；403 = 把自己人挡在外面 = 一个全灰的开关）
//   C22 没开桌面脸的那个进程上 reveal 只能回 mode=none，且一次都不起进程（这条同时是本套件的保险栓）
//   C23 第三方 Origin 打 reveal 也被同源那一道拦住（403，不是 200 的 none）
//   C24 reveal 不读请求体：递进去一条外部地址，回话仍只能是自家形状（不许成为 open-url 的别名）
//   C20 「无 Origin = 本机脚本」那条刻意放行的口径在真 HTTP 上成立：一路走到白名单 = 400；
//        拦成 403 就等于把唯一的命令行调用方一并挡在外面
//   C21 第三方 Origin 被**同源**那一道拦成 403 NOT_SAME_ORIGIN（不是 NOT_LOCAL：对端确实是本机）——
//        两道闸门各指自己那一格，否则「删掉任意一道」在别的世界里读数一样
//
// ⚠️ C12~C16/C19 走的是一条**被截住**的 fetch：真发出去会在这台机器上起一个真浏览器（e2e 硬规矩），
//    而这几格要看的本来就只是页面这一侧「接不接、接的时候交的是什么」。
//    服务端那一半（白名单、同源、起进程）住在 src/internal/web/handler/desktop_open_handler_test.go。
//
// 用法：NODE_PATH=<managed node_modules> node e2e/verify_desktop_chrome.js <WID>
// 环境：MOWEN_E2E_BASE 服务基址
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const path = require('path');
const http = require('http');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
const results = [];

// revealRaw 打的是兄弟那条口 /api/desktop/reveal（第二个实例唤醒对面用的）。
// 成功响应裹信封，mode 在 data 里 —— 顶层解会得到空串，三种回话就此分不开（Go 侧那条用例同款坑）。
function revealRaw(origin, bodyObj) {
  const payload = bodyObj === null ? '' : JSON.stringify(bodyObj);
  return new Promise((resolve) => {
    const u = new URL(BASE);
    const headers = { 'Content-Type': 'application/json' };
    if (origin) headers.Origin = origin;
    const req = http.request({
      host: u.hostname, port: u.port, path: '/api/desktop/reveal', method: 'POST', headers,
    }, (res) => {
      let body = '';
      res.setEncoding('utf8');
      res.on('data', (d) => { body += d; });
      res.on('end', () => {
        let code = '', mode = '';
        try {
          const j = JSON.parse(body);
          code = j.code || '';
          mode = (j.data && j.data.mode) || '';
        } catch (e) { code = 'not-json'; }
        resolve({ status: res.statusCode, code, mode, bytes: payload.length });
      });
    });
    req.on('error', (e) => resolve({ status: 0, code: 'err:' + e.code, mode: '' }));
    if (payload) req.write(payload);
    req.end();
  });
}

// 用 node 直接向真服务发一条 POST（不走浏览器，所以 Origin 这一项由我们决定）。
// 送出去的一定是**非法地址**：两条闸门任何一道生效都到不了起进程那一步，绿的时候恰好
// 证明闸门没有多咬 —— e2e 的硬规矩是「绝不在本机起真浏览器」。
function openRaw(origin, url) {
  return new Promise((resolve) => {
    const u = new URL(BASE);
    const headers = { 'Content-Type': 'application/json' };
    if (origin) headers.Origin = origin;
    const req = http.request({
      host: u.hostname, port: u.port, path: '/api/desktop/open-url', method: 'POST', headers,
    }, (res) => {
      let body = '';
      res.setEncoding('utf8');
      res.on('data', (d) => { body += d; });
      res.on('end', () => {
        let code = '';
        try { code = JSON.parse(body).code || ''; } catch (e) { code = 'not-json'; }
        resolve({ status: res.statusCode, code });
      });
    });
    req.on('error', (e) => resolve({ status: 0, code: 'err:' + e.code }));
    req.end(JSON.stringify({ url }));
  });
}

// 导航前把壳的桥换成收集器。三个要点：
//   - addInitScript 在文档任何脚本之前跑，所以 app.js 看到的一直是假的这一个；
//   - 保留 window.chrome 本体（Chromium 自己就有），只替换 webview 那一格 —— 反过来整块造
//     一个假 chrome 会让「桥在不在」这道判据变得比真的更宽，C9 就证不出它想证的事；
//   - 收集器不抛错也不回调：页面这一侧投完就不管了（真壳也是这样）。
function installFakeBridge(page) {
  return page.addInitScript(() => {
    window.__posted = [];
    window.__opened = [];
    window.chrome = window.chrome || {};
    window.chrome.webview = { postMessage: m => window.__posted.push(String(m)) };
    // 把「交给系统浏览器」那一条请求截下来：真发就会在这台机器上起一个真浏览器。
    // 只认页面里 api() 发出的那条**一字不差**的路径，带查询串的（C18 那一格）照原样放行到真服务，
    // 否则这一格就退化成「自己截自己」的恒绿。
    var real = window.fetch;
    window.fetch = function (url, opt) {
      if (String(url) === '/api/desktop/open-url') {
        window.__opened.push({ body: opt && opt.body ? String(opt.body) : '' });
        return Promise.resolve(new Response('{"ok":true,"data":{}}', {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }));
      }
      return real.apply(window, arguments);
    };
  });
}

/** 在页面里挂一只探针链接点一下，返回「拦截器掐没掐默认行为」与「自此后送出去几条 open-url」。
 *  顺序是关键：分片里那条捕获监听先注册、先跑，rec 因此读到的就是拦截器的裁决；
 *  blk 后注册、无条件掐掉真实导航（否则同源那一格会把这一页换掉）。
 *  同节点的同类监听器不受 stopPropagation 影响 —— 拦截器那一路调了它，这三只监听器照跑。 */
async function clickProbe(page, href, target) {
  const before = await page.evaluate(() => window.__opened.length);
  const prevented = await page.evaluate(async ({ href, target }) => {
    const a = document.createElement('a');
    a.href = href;
    if (target) a.target = target;
    a.textContent = 'probe';
    document.body.appendChild(a);
    const seen = [];
    const rec = e => { if (e.target === a) seen.push(e.defaultPrevented); };
    const blk = e => { if (e.target === a) e.preventDefault(); };
    document.addEventListener('click', rec, true);
    document.addEventListener('click', blk, true);
    a.click();
    document.removeEventListener('click', rec, true);
    document.removeEventListener('click', blk, true);
    a.remove();
    return seen;
  }, { href, target });
  const calls = await page.evaluate(n => window.__opened.slice(n).map(o => {
    try { return JSON.parse(o.body).url; } catch (e) { return '<非 JSON：' + o.body + '>'; }
  }), before);
  return { prevented, calls };
}

/** 开一页并读到把手这一族长完（片段可空 —— 空时验的是反面）。 */
async function openWithFragment(browser, base, fragment) {
  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  await installFakeBridge(page);
  const h = H.watch(page);
  await page.goto(base + fragment, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(2500);
  const ok = await page.evaluate(() => typeof window.selectWorker === 'function');
  if (!ok) {
    await page.close().catch(() => {});
    throw new Error('前端初始化失败（window.selectWorker 不在）—— 后面的断言没有落点，按 R6 fail-fast');
  }
  await page.evaluate(id => window.selectWorker(id), WID);
  await page.waitForTimeout(2000);
  return { page, h };
}

/** 清空收集器，返回一个「读出自此之后投了什么」的函数。 */
async function arm(page) {
  await page.evaluate(() => { window.__posted.length = 0; });
  return () => page.evaluate(() => window.__posted.slice());
}

/** 投一条之后期望恰好是这一条（多一条也算失败：drag 混进 resize 就是双击失灵的那种错）。 */
async function expectOne(read, want, name) {
  const got = await read();
  H.check(results, name, got.length === 1 && got[0] === want, '投出 ' + JSON.stringify(got) + '，期望 [' + want + ']');
}

(async () => {
  if (!WID || !BASE) {
    console.error('缺少 workerId / MOWEN_E2E_BASE');
    process.exitCode = 2;
    return;
  }

  const browser = await H.launch();
  try {
    // ── 正面：起了托盘的形状（close=hide）
    const opened = await openWithFragment(browser, BASE, '/#mowen-shell=1&close=hide');
    const page = opened.page;

    const cls = await page.evaluate(() => document.documentElement.classList.contains('sb-frameless'));
    H.check(results, 'C1 片段让页面挂上 sb-frameless', cls, 'html 上没有这个 class，CSS 那一族规则全部空转');

    const btns = await page.evaluate(() => {
      const ids = ['sbMinBtn', 'sbMaxBtn', 'sbCloseBtn'];
      return ids.map(id => {
        const el = document.getElementById(id);
        const r = el ? el.getBoundingClientRect() : null;
        return { id, exists: !!el, w: r ? Math.round(r.width) : 0, h: r ? Math.round(r.height) : 0 };
      });
    });
    H.check(results, 'C2 三枚窗口钮可见且有可点盒',
      btns.length === 3 && btns.every(b => b.exists && b.w >= 20 && b.h >= 16),
      JSON.stringify(btns));

    const bands = await page.evaluate(() => Array.prototype.slice.call(document.querySelectorAll('.sb-edge'))
      .map(el => {
        const r = el.getBoundingClientRect();
        return {
          edge: el.getAttribute('data-edge'),
          cursor: getComputedStyle(el).cursor,
          w: Math.round(r.width),
          h: Math.round(r.height),
        };
      }));
    // 光标形状表住在 CSS、边名住在标记，两边各写一份 —— 配错的那一条按下去缩错方向。
    const cursorOf = { 'n-resize': 'ns-resize', 's-resize': 'ns-resize', 'e-resize': 'ew-resize', 'w-resize': 'ew-resize', 'ne-resize': 'nesw-resize', 'sw-resize': 'nesw-resize', 'nw-resize': 'nwse-resize', 'se-resize': 'nwse-resize' };
    const badBands = [];
    if (bands.length !== 8) badBands.push('只有 ' + bands.length + ' 条带子（应为 8）');
    bands.forEach(b => {
      if (b.w <= 0 || b.h <= 0) badBands.push(b.edge + ' 的命中区是 ' + b.w + 'x' + b.h);
      if (b.cursor !== cursorOf[b.edge]) badBands.push(b.edge + ' 的光标是 ' + b.cursor + '，应为 ' + cursorOf[b.edge]);
    });
    H.check(results, 'C3 八条边框带齐备、命中区非零、光标与边名相配', badBands.length === 0, badBands.join(' · '));

    const readMin = await arm(page);
    await page.click('#sbMinBtn');
    await expectOne(readMin, 'Wm', 'C4a 最小化那枚投 Wm');
    const readMax = await arm(page);
    await page.click('#sbMaxBtn');
    await expectOne(readMax, 'Wt', 'C4b 最大化那枚投 Wt（同一个 toggle）');
    const readHide = await arm(page);
    await page.click('#sbCloseBtn');
    await expectOne(readHide, 'WH', 'C4c close=hide 时关闭那枚投 WH（藏起来，托盘还能带回前台）');

    // 顶部栏空白处：1400 宽的视口里 x=700 落在品牌与右侧之间，y=15 又避开顶部那 4px 的缩放带
    const readDrag = await arm(page);
    await page.mouse.click(700, 15);
    await expectOne(readDrag, 'drag', 'C5a 顶部栏空白处按下投 drag');

    const readNoDrag = await arm(page);
    await page.mouse.click(await page.evaluate(() => {
      const r = document.getElementById('sbMinBtn').getBoundingClientRect();
      return Math.round(r.left + r.width / 2);
    }), 15);
    const noDrag = await readNoDrag();
    H.check(results, 'C5b 按在窗口钮上不投 drag（但 click 照旧投出 Wm）',
      !noDrag.includes('drag') && noDrag.length === 1 && noDrag[0] === 'Wm',
      JSON.stringify(noDrag));

    // 双击那一串期望是 drag、Wt 两条，而不是只有 Wt：第一下按下本来就是一次真实的按下
    // （原生标题栏也是这样，先动一下再判双击），要防的是**第二下又投一次 drag** ——
    // 那样系统移动循环会吞掉 dblclick，双击最大化在桌面上永远不生效。
    const readDbl = await arm(page);
    await page.mouse.dblclick(700, 15);
    const dbl = await readDbl();
    H.check(results, 'C6 双击顶部栏 = 一次 drag + 一次 Wt（第二下不再抢 drag）',
      dbl.length === 2 && dbl[0] === 'drag' && dbl[1] === 'Wt', JSON.stringify(dbl));

    const edges = ['n-resize', 'ne-resize', 'e-resize', 'se-resize', 's-resize', 'sw-resize', 'w-resize', 'nw-resize'];
    const badResize = [];
    for (const name of edges) {
      const before = await arm(page);
      // 每条带子按自己的盒中心去点：位置也住在 CSS，命中不了说明那一条根本没铺到窗口边上。
      await page.evaluate(n => {
        const el = document.querySelector('.sb-edge[data-edge="' + n + '"]');
        const r = el.getBoundingClientRect();
        window.__clickAt = { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
      }, name);
      const at = await page.evaluate(() => window.__clickAt);
      await page.mouse.click(at.x, at.y);
      const got = await before();
      const want = 'resize:' + name;
      if (!(got.length === 1 && got[0] === want)) badResize.push(name + ' → ' + JSON.stringify(got));
    }
    H.check(results, 'C7 八条带子各自投 resize:<自己的边名>', badResize.length === 0, badResize.join(' · '));

    const layout = await page.evaluate(() => {
      const cs = getComputedStyle(document.body);
      const bar = document.querySelector('.topbar').getBoundingClientRect();
      const close = document.getElementById('sbCloseBtn').getBoundingClientRect();
      const band = (n) => {
        const r = document.querySelector('.sb-edge[data-edge="' + n + '"]').getBoundingClientRect();
        return { w: Math.round(r.width), h: Math.round(r.height) };
      };
      // 轨道厚度只能现量：`::-webkit-scrollbar{width}` 给的是**作者写的**那一个数，而
      // `scrollbar-width: thin` 在同一条链上覆盖它，最终像素是浏览器定的。抄一个数进断言
      // 就是把判据钉在别人的实现上。
      // ⚠️ 但它在这里量不出来：headless Chromium 给的是覆盖式（overlay）滚动条，
      // offsetWidth-clientWidth 恒为 0，而真机上的 WebView2 是经典滚动条。
      // 所以这一格只作**读数**，不进判据 —— 「贴边之后滚动条还剩几像素可抓」这一格
      // 挪到真机那一列（scratch/wailsdep/drive*.py，与 #69 那六格同批）。
      const probe = document.createElement('div');
      probe.style.cssText = 'width:40px;height:40px;overflow-y:scroll;position:fixed;left:-9999px;top:0';
      document.body.appendChild(probe);
      const track = probe.offsetWidth - probe.clientWidth;
      probe.remove();
      return {
        pt: cs.paddingTop, pr: cs.paddingRight, pb: cs.paddingBottom, pl: cs.paddingLeft,
        barTop: Math.round(bar.top), barH: Math.round(bar.height),
        // 最右那枚钮的右沿到窗口右沿的距离：带子宽必须**小于**它，否则 ✕ 的外侧会变成死像素。
        closeGap: Math.round(window.innerWidth - close.right),
        ew: band('e-resize'), ns: band('n-resize'),
        track: Math.round(track),
      };
    });
    const bandW = layout.ew.w, bandH = layout.ns.h;
    H.check(results, 'C8 界面贴到窗沿（四边不留内衬），顶部栏仍贴着顶沿',
      layout.pt === '0px' && layout.pr === '0px' && layout.pb === '0px' && layout.pl === '0px' &&
      layout.barTop === 0 && layout.barH > 30,
      JSON.stringify(layout));
    // 这一格是「贴边」这笔账的付款方：贴边之所以站得住，是因为 4px 落在各条边本来就有的空白里。
    // 两条各管一种失效：带子宽（收窄过头就点不着）、钮的余量（被带子盖住＝按 ✕ 缩窗口）。
    // 第三条「滚动条还剩几像素可抓」在这里判不了（见上面那段：headless 是覆盖式，恒 0），
    // 所以它只进读数、不进判据，真机那一格另计。
    H.check(results, 'C8a 四条带子同宽，且贴边的东西没被带子吃掉（✕ 的余量）',
      bandW === 4 && bandH === 4 && layout.closeGap > bandW,
      '带子=' + bandW + 'x' + bandH + ' ✕余量=' + layout.closeGap +
      ' 轨道=' + layout.track + (layout.track === 0 ? '(headless 覆盖式，量不到 → 真机那格)' : ' 可抓=' + (layout.track - bandW)));

    // 最上面那几条带子属于缩放带：它压在栏上面才有「从顶边往上缩」这件事，
    // 而拖动区因此少 4px 无所谓（原生标题栏也是这个样子）。
    const readTopBand = await arm(page);
    await page.mouse.click(700, 2);
    await expectOne(readTopBand, 'resize:n-resize', 'C8b 顶边那 4px 归 n-resize，不是 drag');

    // ── C25（#80）：铺满整屏的那一族必须让开这条栏。
    // 为什么这一格住在这里、而不是满屏弹窗自己的套件里：有后果的那句话是「这条栏还归不归这张窗」——
    // 它是唯一的拖动区、又是三枚窗口钮的宿主，被哪一层拿走都是同一件事没做到。
    // 判据用 hit-test 而不是量 40px：.modal 那一层是**透明**的，几何上让开了却仍然吃点击的写法
    // 完全存在（比如只把盒子挪下来、容器留着 inset:0），按下去才知道归谁。
    // 四个取样点：拖动区（栏的横向中点）+ 三枚钮各自的盒中心 —— 钮贴右排在一条 8px 内衬的栏里，
    // 是最容易被「差一点就盖住」的那一侧。
    const barHits = () => page.evaluate(() => {
      const bar = document.querySelector('.topbar').getBoundingClientRect();
      const inBar = (el) => { let n = el; while (n) { if (n.classList && n.classList.contains('topbar')) return true; n = n.parentElement; } return false; };
      const out = [];
      const add = (label, x, y) => {
        const el = document.elementFromPoint(x, y);
        out.push({ label, who: el ? (el.id ? '#' + el.id : String(el.className).split(' ')[0] || el.tagName) : 'null', mine: inBar(el) });
      };
      add('drag', Math.round(bar.left + bar.width / 2), Math.round(bar.top + bar.height / 2));
      ['sbMinBtn', 'sbMaxBtn', 'sbCloseBtn'].forEach((id) => {
        const r = document.getElementById(id).getBoundingClientRect();
        add(id, Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
      });
      return { barBottom: Math.round(bar.bottom), out };
    });
    // 每层各开各的、各关各的：一次只叠一层，否则红出来分不清是谁（同一条道理见 C7）。
    // 后四层的类名与产品里那几条一字不差，而它们是 JS 现造的（要真数据才点得开）——
    // 这一格判的是 CSS 给的几何，不是那条业务链路，链路由各自套件的格子负责。
    const LAYERS = [
      ['.modal 容器（全局配置）',
        () => page.evaluate(() => { document.getElementById('modalBasicInfo').hidden = false; }),
        () => page.evaluate(() => { document.getElementById('modalBasicInfo').hidden = true; })],
      ['.fullscreen-modal（文件编辑）',
        () => page.evaluate(() => { document.getElementById('fileModal').classList.add('active'); }),
        () => page.evaluate(() => { document.getElementById('fileModal').classList.remove('active'); })],
      ['.worker-config-modal（员工编辑）',
        () => page.evaluate(() => { document.getElementById('modalWorker').hidden = false; }),
        () => page.evaluate(() => { document.getElementById('modalWorker').hidden = true; })],
      ['.ctx-popup-overlay / .wp-mask / 两种满屏 box（类名夹具）',
        () => page.evaluate(() => {
          const mk = (id, cls, inner) => {
            const d = document.createElement('div');
            d.id = id; d.className = cls; d.innerHTML = inner;
            document.body.appendChild(d);
          };
          mk('t80Canvas', 'modal rf-modal rf-canvas-modal', '<div class="modal-box"><div class="modal-body"></div></div>');
          mk('t80Debug', 'modal rf-modal rf-canvas-modal n8n-debug-modal', '<div class="modal-box n8n-debug-box"><div class="n8n-debug-head"></div><div class="n8n-debug-body"></div></div>');
          mk('t80Ctx', 'ctx-popup-overlay active', '');
          mk('t80Wp', 'wp-mask', '');
        }),
        () => page.evaluate(() => { ['t80Canvas', 't80Debug', 't80Ctx', 't80Wp'].forEach(i => { const e = document.getElementById(i); if (e) e.remove(); }); })],
    ];
    const barBad = [];
    const base0 = await barHits();
    base0.out.forEach(p => { if (!p.mine) barBad.push('基线/' + p.label + ' → ' + p.who); });
    for (const [name, open, close] of LAYERS) {
      await open();
      await page.waitForTimeout(200);
      const got = await barHits();
      got.out.forEach(p => { if (!p.mine) barBad.push(name + '/' + p.label + ' → ' + p.who); });
      await close();
      await page.waitForTimeout(120);
    }
    H.check(results, 'C25 全屏族四层各自开着时，栏上那四个点仍归这条栏', barBad.length === 0, barBad.join(' · '));
    // 这一格只作读数、不进判据：headless 的视口高与真机无关，而 C8b 已经钉过顶边那 4px 归缩放带
    // （带子压在上面是刻意的，所以「栏底 = 40」这一格真正的用途是漂移时的眼动线索）。
    console.log('  [读数] 栏底 = ' + base0.barBottom + 'px');

    // ── #43：原生窗口里没有「新窗口」这件事，页面这两层代理要把地址交给系统浏览器。
    // 这几格各守一种形状，因为**弄坏的方式互不覆盖**：多拦（把唯一活着的同源导航也掐了）、
    // 少拦（外链照旧静默失效）、送原始地址（协议相对那一条到服务侧没有 scheme，白名单直接拒）、
    // 以及把不该代做的协议也代做（mailto: 交给默认浏览器是一个真开起来的邮件客户端，
    // 比点了没反应更糟）。
    // clickProbe 返回的 calls 已经是**解过包**的地址（送出去的那一条 url 字段），不是请求体。
    const extBlank = await clickProbe(page, 'https://example.com/a.png', '_blank');
    H.check(results, 'C12 跨源 + target=_blank 被接走，送出去的是**绝对地址**',
      extBlank.prevented.length === 1 && extBlank.prevented[0] === true &&
      extBlank.calls.length === 1 && extBlank.calls[0] === 'https://example.com/a.png',
      JSON.stringify(extBlank));

    // 协议相对写法（`//host/path`，页面里外链模板真会拼出这种）：DOM 的 a.href 会把它补全，
    // 而分片读的是 getAttribute —— 也就是**原始那一条**。送原始的那一条去服务侧，
    // url.Parse 认不出 scheme，当场 400，表现又是「点了没反应」。这一格专吃这个分叉。
    const protoRel = await clickProbe(page, '//example.com/d.png');
    H.check(results, 'C19 协议相对地址送出的是**补全后**的那一条（不是 getAttribute 的原文）',
      protoRel.prevented.length === 1 && protoRel.prevented[0] === true &&
      protoRel.calls.length === 1 && protoRel.calls[0] === 'http://example.com/d.png',
      JSON.stringify(protoRel));

    const extSame = await clickProbe(page, 'https://example.com/b.png');
    H.check(results, 'C13 跨源、不带 target 也被接走（放任它会把**当前这一页**换成别人的网站）',
      extSame.prevented.length === 1 && extSame.prevented[0] === true && extSame.calls.length === 1,
      JSON.stringify(extSame));

    const sameOrigin = await clickProbe(page, '/api/health');
    H.check(results, 'C14 同源、不带 target 的普通导航**不动**（对照实测它在壳里是活的）',
      sameOrigin.prevented.length === 1 && sameOrigin.prevented[0] === false && sameOrigin.calls.length === 0,
      JSON.stringify(sameOrigin));

    const mailed = await clickProbe(page, 'mailto:someone@example.com');
    H.check(results, 'C15 mailto: 不代做（表里没有就交给原生那条路）',
      mailed.prevented.length === 1 && mailed.prevented[0] === false && mailed.calls.length === 0,
      JSON.stringify(mailed));

    const openedWin = await page.evaluate(async () => {
      const n = window.__opened.length;
      const ret = window.open('https://example.com/c.png');
      await new Promise(r => setTimeout(r, 120));
      return { ret: ret === null ? 'null' : (ret ? 'object' : String(ret)), n, calls: window.__opened.slice(n) };
    });
    H.check(results, 'C16 window.open 在壳页里被换成「交出去 + 返回 null」（不再交出幽灵句柄）',
      openedWin.ret === 'null' && openedWin.calls.length === 1 &&
      JSON.parse(openedWin.calls[0].body).url === 'https://example.com/c.png',
      JSON.stringify(openedWin));

    // C18 走的是**真**请求，单独一开一页（见下面那一格）：这一页自己会造一条 400，
    // 而浏览器一定为它打一条 console.error —— 别把它混进 C11 那三页的读数里。
    await page.close().catch(() => {});

    // ── 反面 ①：同样的桥、没有片段 —— 桥在不在不是判据，片段才是
    const plain = await openWithFragment(browser, BASE, '/');
    const plainState = await plain.page.evaluate(() => ({
      cls: document.documentElement.classList.contains('sb-frameless'),
      btnsShown: !document.getElementById('sbBtns').hidden,
      edgesShown: !document.getElementById('sbEdges').hidden,
      hasBridge: !!(window.chrome && window.chrome.webview && window.chrome.webview.postMessage),
      // 代理装没装，看 window.open 还是不是原生那一只。这一格防的是反过来的过度拦截：
      // 用户在浏览器里打开这一页时 window.open 本来是**好的**，换掉它就是堵掉唯一能用的一条路。
      nativeOpen: /\[native code\]/.test(Function.prototype.toString.call(window.open)),
      // 反面这一格原来读的是 body 的 paddingRight（有片段 5px / 没片段 0px）。#71 之后两面都是 0，
      // 那个读数就此失去分辨力 —— 换成「左上角那一点归谁」：带子真没装上时，那里应该是页面自己的元素。
      // 读 className 而不是读「是不是 null」，因为 null 会被一个根本没渲染的空白页蒙过去。
      topLeftOwner: (() => {
        const el = document.elementFromPoint(2, 2);
        return el ? (el.className || el.tagName) : 'NO ELEMENT';
      })(),
    }));
    const plainRead = await arm(plain.page);
    await plain.page.mouse.click(700, 15);
    const plainPosts = await plainRead();
    H.check(results, 'C9 没有片段时把手整族不出现、也不投任何消息（桥仍在也没用）',
      !plainState.cls && !plainState.btnsShown && !plainState.edgesShown && plainState.hasBridge &&
      !/sb-e-/.test(String(plainState.topLeftOwner)) && plainPosts.length === 0,
      JSON.stringify(plainState) + ' 投出 ' + JSON.stringify(plainPosts));

    H.check(results, 'C17 没有片段时 window.open 仍是原生那一只（代理整族没装：桥在也没装）',
      plainState.nativeOpen === true && plainState.hasBridge === true, JSON.stringify(plainState));
    await plain.page.close().catch(() => {});

    // ── 反面 ②：没起托盘的形状（close=quit）—— 同一枚钮该改投 Q
    const quitting = await openWithFragment(browser, BASE, '/#mowen-shell=1&close=quit');
    const quitRead = await arm(quitting.page);
    await quitting.page.click('#sbCloseBtn');
    await expectOne(quitRead, 'Q', 'C10 close=quit 时关闭那枚投 Q（让 wails.Run 返回，进程收尾）');
    await quitting.page.close().catch(() => {});

    // C18 这一格要的是「这条路由真的挂在服务上、且同源闸门认得自己人的页面」。
    // 三种错各有一个读数：404 = 路由没装配，403 = 闸门把自己的页面挡在外面（那就是一个全灰的开关），
    // 200/ok:true = 服务真的收下了这条 mailto:（白名单漏了）。
    // 地址带查询串是**必须的**：不带就会被上面那只截流器截住，这一格当场退化成恒绿。
    // 单独一页、且不挂 H.watch —— 这一页自己造的这条 400 一定带一条 console.error，
    // 把它塞进 C11 等于给以后所有 4xx 开口子（C11 那句说的是应用自己的页面）。
    const probe = await browser.newPage({ viewport: { width: 1200, height: 800 } });
    await probe.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    const wired = await probe.evaluate(async () => {
      const res = await fetch('/api/desktop/open-url?probe=1', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url: 'mailto:someone@example.com' }),
      });
      let code = '';
      try { code = (await res.json()).code || ''; } catch (e) { code = 'not-json'; }
      return { status: res.status, code };
    });
    H.check(results, 'C18 路由挂在服务上，且同源闸门放行自己的页面（400 BAD_URL，不是 403/404）',
      wired.code === 'BAD_URL' && wired.status === 400, JSON.stringify(wired));
    await probe.close().catch(() => {});

    // C20/C21 那两道闸门的**真 TCP 那一半**：Go 包测试走的是 httptest 的合成请求，
    // 对端地址与头都是手填的；这里过一遍真 net.Listen、真中间件链。
    // C20 无 Origin（命令行/本机脚本的特征）必须一路走到白名单 = 400：把它拦成 403 的话，
    //      --window 那条真机验证与任何非浏览器调用都没法用这条口（Go 侧同一形状见 L13 的反证）。
    // C21 带别人的 Origin 必须被第二道拦成 403 NOT_SAME_ORIGIN（不是 NOT_LOCAL —— 对端确实是本机）。
    // 两条送的地址都不在白名单里：这样「闸门被删掉」的最坏后果是拿到 400，而不是在测试机上真的
    // 起一个浏览器（e2e 的硬规矩）。
    const noOrigin = await openRaw('', 'mailto:someone@example.com');
    H.check(results, 'C20 真 HTTP 上「无 Origin 放行」这条口径成立（到白名单为止，400 不是 403）',
      noOrigin.code === 'BAD_URL' && noOrigin.status === 400, JSON.stringify(noOrigin));

    const foreign = await openRaw('http://evil.example', 'https://example.com/x.png');
    H.check(results, 'C21 真 HTTP 上第三方 Origin 被同源那一道拦住（403 NOT_SAME_ORIGIN，且不是 NOT_LOCAL）',
      foreign.code === 'NOT_SAME_ORIGIN' && foreign.status === 403, JSON.stringify(foreign));

    // C22~C24 是 #46 那条新接口（/api/desktop/reveal）在真 TCP 上的三格。
    // 这台测试服务是**明确关掉托盘**起来的：harness 除了 --rootDir/--port 还固定递一条
    // --no-tray（#68 之后托盘是不写就开着的默认，不摘掉它，一轮套件会在通知区域挂几十枚图标）。
    // 于是这一格真的在判东西：它的桌面脸数为零，但「登录项偏离清单」里有一条 ——
    // 拿那份清单的长度当「开没开桌面脸」用（#68 当时就是这么漏的）会从这里开始绿不了。
    // 「一次进程都不起」在这里既是判据也是保险栓：真机上被叫起来的是对面那个进程，
    // 而这里没有任何桌面脸可退，任何一次 spawn 都只能是这条口自己读错了东西。
    const noneHere = await revealRaw('', null);
    H.check(results, 'C22 没开桌面脸的服务上 reveal 回 mode=none（200，一次都不起进程）',
      noneHere.status === 200 && noneHere.mode === 'none', JSON.stringify(noneHere));

    const foreignReveal = await revealRaw('http://evil.example', null);
    H.check(results, 'C23 第三方 Origin 打 reveal 也被同源那一道拦住（403，不是 200 的 none）',
      foreignReveal.status === 403 && foreignReveal.code === 'NOT_SAME_ORIGIN' && !foreignReveal.mode,
      JSON.stringify(foreignReveal));

    // 这条口一个请求体字段都不读。递一条外部地址进去，回话仍然只能是自家形状 ——
    // 读它的那一格实现（把 reveal 做成 open-url 的别名）在这条口上就绕过了白名单。
    const withUrl = await revealRaw('', { url: 'http://evil.example/', mode: 'window' });
    H.check(results, 'C24 reveal 不读请求体：递进去的地址既没被打开也没被回显',
      withUrl.status === 200 && withUrl.mode === 'none', JSON.stringify(withUrl));

    const errs = opened.h.errors.concat(opened.h.pageErrors)
      .concat(plain.h.errors, plain.h.pageErrors)
      .concat(quitting.h.errors, quitting.h.pageErrors);
    H.check(results, 'C11 三页全程零 console.error / 零 pageerror', errs.length === 0, errs.slice(0, 5).join(' | '));

    await H.finish(results, browser);
  } catch (e) {
    console.error('[e2e] 异常：', e && e.message);
    console.error(e && e.stack);
    await H.finish(results, browser, 2);
  }
})();
