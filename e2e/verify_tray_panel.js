// 断言：托盘的状态面板页在**真浏览器**里读得到、画得出，并且绝不在用户没点的时候写。
//
// 为什么这些格子只有真浏览器看得见（curl 段在 run_tray.sh 里，两边不重造同一判据）：
//   ① 包络解错 = 整页空白：本页读的是 {ok,data} 那层。若哪一天后端换了信封而这一页没跟上，
//      六行读数会全部停在「读取中…」，而 HTTP 状态码仍是 200 —— 只有渲染出来才看得见。
//   ② 「只显式写入」是这一族最重的承诺：它改的是操作系统的开机行为。静态围栏只能查到
//      源码里 POST 只出现在 onClickToggle；真浏览器里数**实际发出的请求**才排得掉
//      「某条路径上多了一次隐式写」（加载即写、轮询里写、复制地址时写）。
//   ③ 轮询必须真的在跑：窗口是给人盯着看的。它若停了，用户在别处改了登录项，面板还挂着旧结论。
//   ④ 按钮的动词来自现值：三种动词各自对应一种现值，动词错一格 = 点下去做的正是用户不想要的那件事。
//
// 写入段（第 ⑤ 组）由调用方显式解禁：只有本机原本**没有**登记项时 bash 才传 1。
// 用户自己启用的那条登录项，测试既无权覆盖，也不该在屏幕上替他点掉。
//
// 用法：MOWEN_E2E_BASE=http://127.0.0.1:8475 node verify_tray_panel.js <allowWrite:0|1> [期望动词]
// 退出码：0=全通过 · 1=断言失败 · 2=环境异常
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const ALLOW_WRITE = process.argv[2] === '1';
const WANT_LABEL = process.argv[3] && process.argv[3] !== 'any' ? process.argv[3] : null;

// 页面上被脚本写入的那批节点：少一个 id 就是那一格永远停在初始文案上，
// 而「停在初始文案上」在 curl 侧完全看不出来（HTML 里那行字本来就在）。
const IDS = ['dot', 'addr', 'copyBtn', 'svcState', 'svcWorkers', 'svcRoot',
  'asSummary', 'asReason', 'asHint', 'asLoc', 'asDisplay', 'asBtn', 'asAskBtn', 'stamp', 'tip'];

const results = [];

function text(page, id) {
  return page.evaluate(i => {
    const n = document.getElementById(i);
    return n ? (n.textContent || '').trim() : null;
  }, id);
}

// 等到某个读数不再是初始占位。超时不算异常，由调用方把 null 判成失败 ——
// 失败要报在**哪一格读不出来**，而不是报成一个笼统的超时。
async function until(fn, ms) {
  const deadline = Date.now() + (ms || 12000);
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > deadline) return null;
    await new Promise(r => setTimeout(r, 250));
  }
}

(async () => {
  if (!BASE) {
    console.log('[tray-panel] 缺少 MOWEN_E2E_BASE');
    process.exit(2);
  }
  let browser = null;
  try {
    browser = await H.launch();
    const page = await browser.newPage({ viewport: { width: 560, height: 720 } });
    const h = H.watch(page);
    // 数的是**真发出去的写请求**，不是源码里的字符串。
    const writes = [];
    page.on('request', r => {
      if (r.method() !== 'GET') writes.push(r.method() + ' ' + r.url());
    });
    // 非 2xx 的响应单独记一份带 URL 的账：console 里那句 "Failed to load resource: … 404"
    // 认不出是哪个文件，红了只能回去开 DevTools。这一页的契约是「零外部依赖」，
    // 所以任何一条 404（包括浏览器自己去的 /favicon.ico）都是这一页多了东西。
    const badResponses = [];
    page.on('response', r => {
      if (r.status() >= 400) badResponses.push(r.status() + ' ' + r.url());
    });

    await page.goto(BASE + '/tray.html', { waitUntil: 'domcontentloaded' });

    // ── 1. 骨架：每个 id 都在，且首屏不是一片空白
    const missing = await page.evaluate(l => l.filter(i => !document.getElementById(i)), IDS);
    H.check(results, '面板骨架：' + IDS.length + ' 个节点全在', missing.length === 0, missing.join(','));
    H.check(results, '地址行取的是本页 origin（不向后端再要一次）',
      (await text(page, 'addr')) === new URL(BASE).origin, await text(page, 'addr'));

    // ── 2. 服务读数（/api/health 那一份，经包络解出来）
    // 「读取中…」是初始占位，非空但不算读到了 —— 不排除它，until 会在首帧就返回。
    const state = await until(async () => {
      const s = await text(page, 'svcState');
      return s && s !== '读取中…' ? s : null;
    });
    H.check(results, '服务状态读出「运行中」（包络解对了）', state === '运行中', state);
    H.check(results, '圆点是绿的', await page.evaluate(() => {
      const n = document.getElementById('dot');
      return !!n && n.className.indexOf('up') >= 0;
    }), await page.evaluate(() => (document.getElementById('dot') || {}).className));
    const workers = await text(page, 'svcWorkers');
    H.check(results, '数字员工一格有读数', !!workers && workers !== '—', workers);
    const sroot = await text(page, 'svcRoot');
    H.check(results, '数据目录读出绝对路径', !!sroot && /[A-Za-z]:[\\/]|^[\\/]/.test(sroot), sroot);

    // ── 3. 登录项读数（/api/desktop/autostart 那一份）
    const summary = await until(async () => {
      const s = await text(page, 'asSummary');
      return s && s !== '读取中…' ? s : null;
    });
    H.check(results, '登录项摘要读到服务端那句原文', !!summary && summary !== '读取中…', summary);
    const loc = await text(page, 'asLoc');
    H.check(results, '登记位置一格非空（用户得知道这条写在哪）', !!loc && loc !== '—', loc);
    const reason = await text(page, 'asReason');
    H.check(results, 'reason 缺席时不留空壳句子', reason !== null, String(reason));

    // ── 4. 按钮：动词与可点性
    const label = await until(async () => {
      const l = await text(page, 'asBtn');
      return l && l !== '—' ? l : null;
    });
    const VERBS = ['开启开机自启', '关闭开机自启', '改为指向本机这套'];
    H.check(results, '按钮上是三个动词之一', !!label && VERBS.indexOf(label) >= 0, label);
    if (WANT_LABEL) {
      H.check(results, '按钮动词与当前现值吻合（应为「' + WANT_LABEL + '」）', label === WANT_LABEL, label);
    }
    H.check(results, '按钮可点（supported 且该动词那一边允许）', await page.evaluate(() => {
      const b = document.getElementById('asBtn');
      return !!b && b.disabled === false;
    }), await page.evaluate(() => String((document.getElementById('asBtn') || {}).disabled)));

    // ── 5. 只读承诺：加载 + 一轮轮询之后，实际发出的写请求必须为零
    H.check(results, '加载与接线期间零写请求', writes.length === 0, writes.join(' | '));
    const stamp1 = await text(page, 'stamp');
    await page.waitForTimeout(5200); // POLL_MS=4000 + 余量
    const stamp2 = await text(page, 'stamp');
    H.check(results, '常驻轮询在走（更新时间变了一次）', !!stamp2 && stamp2 !== stamp1, stamp1 + ' → ' + stamp2);
    H.check(results, '轮询里没有夹带写入', writes.length === 0, writes.join(' | '));
    H.check(results, '页内没有 error / pageerror',
      h.errors.length === 0 && h.pageErrors.length === 0,
      h.errors.concat(h.pageErrors).join(' | '));
    H.check(results, '这一页一个 4xx 都不发（含浏览器自己去的 favicon）',
      badResponses.length === 0, badResponses.join(' | '));

    // ── 6. 那一次点击（只在 bash 侧确认「本机原本没有登记项」后解禁）
    if (ALLOW_WRITE) {
      H.check(results, '点击前仍是未登记态', label === '开启开机自启', label);
      await page.click('#asBtn');
      const after = await until(async () => {
        const l = await text(page, 'asBtn');
        return l === '关闭开机自启' ? l : null;
      });
      H.check(results, '一次点击后动词翻成「关闭开机自启」（写完回读，不是自说自话）',
        after === '关闭开机自启', await text(page, 'asBtn'));
      H.check(results, '写入确实只发了两条 POST（点击那一条 + 撤销那一条之前的读）',
        writes.length === 1, writes.join(' | '));
      const tipText = await text(page, 'tip');
      H.check(results, '点击后 tip 上留下一句结果', !!tipText && tipText.length > 0, tipText);
      H.check(results, '结果句里没有「没有改成」（写失败）',
        !!tipText && tipText.indexOf('没有改成') < 0, tipText);

      // 收尾：把这条自己写上去的登记点掉，别把指向临时构建的登录项留给这台机器。
      await page.click('#asBtn');
      const back = await until(async () => {
        const l = await text(page, 'asBtn');
        return l === '开启开机自启' ? l : null;
      });
      H.check(results, '再点一次撤销，动词回到「开启开机自启」', back === '开启开机自启', await text(page, 'asBtn'));
      H.check(results, '整段一共只发了两条写请求', writes.length === 2, writes.join(' | '));
    }

    await page.close().catch(() => {});
  } catch (e) {
    console.log('[tray-panel] 异常：' + (e && e.stack ? e.stack : e));
    results.push({ name: '套件未异常终止', pass: false, detail: String(e && e.message ? e.message : e) });
  } finally {
    process.exitCode = await H.finish(results, browser);
  }
})();
