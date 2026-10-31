// 桌面壳（PWA 装成独立应用）的可安装性与「SW 接管后不打断流式」回归。
//
// 守护的硬指标（为什么每一格都必须真浏览器 + 真进程）：
//   P1-P5 资产真的发得出去：manifest / sw.js / 三枚图标走的是 StaticHandler 的兜底分支，
//         扩展名不在 mimeOf 表里就会拿到 octet-stream，浏览器照样能解析一阵子，坏在深处；
//   P6    SW 注册且**激活**：只 install 不 activate 等于没接管，判定与接管都无从谈起；
//   P7    Chromium 自己的安装判定错误清单为空 —— 这是「可安装」唯一的地面真值，
//         比任何按文档写的断言都硬（文档会过时，判定不会）；
//   P8    beforeinstallprompt 真的发出来：这一格量的是「这套东西还可不可安装」，与产品给不给入口无关；
//   P9    产品内**没有**安装入口：2026-10-12 用户裁定摘掉「更多」里那一行，这一格钉它在浏览器真收到的
//         那一页里不存在（Go 侧围栏读的是拼接后的源码，装配环节出岔子它看不见）；
//   P10   页面确实被 SW 接管（controller 非空）。不验这一条，P11 就是在测「没有 SW 时流式正常」，
//         那是本次改动之前的既有事实，证不了新引入的这层管道无害；
//   P11   **接管之后**产出仍逐段上屏：这是本批次唯一真正改变了请求路径的动作。
//         测量点是 #chatBody .trace-body，**不是助手气泡** —— 默认画布下模型节点的 content
//         delta 在 onDelta 里被归位到执行轨迹（app.js/06-send-streaming.js:648，nodeType==='model'
//         直接进 Trace 并 return），气泡只在建轮结束时一次性出现。拿气泡做判据会稳定看到
//         「一次到位 = 60 字」（首跑即踩），把渲染路由误当成 SW 攒块。
//         采样在页内 80ms 一次并带时间戳，断言两件事：不同长度 ≥4 档，且从首次非零到定稿
//         横跨 ≥3s（假模型 SLOW = 1.5s/token × 6）—— 只数档数会被「收尾重渲染补出来的几档」蒙过。
//   P12   全程零 console.error / pageerror。
//
// ⚠️ 必须用持久化 profile（H.launchPersistent）：playwright 默认起无痕上下文，
//    Chromium 对无痕站点直接判 in-incognito、永不发 beforeinstallprompt（实测），
//    于是 P7/P8 两格会在一个与产品无关的前提上恒红（P9 反过来：它只在下发的那一页真没有节点时才绿）。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');
const fs = require('fs');
const os = require('os');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
const PROFILE_DIR = process.argv[3];

const results = [];
function ck(name, pass, detail) { return H.check(results, name, pass, detail); }

async function fetchHead(page, url) {
  return page.evaluate(async u => {
    const r = await fetch(u);
    const buf = await r.arrayBuffer();
    return { status: r.status, ct: r.headers.get('content-type') || '', bytes: buf.byteLength };
  }, url);
}

(async () => {
  let ctx = null;
  try {
    ctx = await H.launchPersistent(PROFILE_DIR);
    const page = await ctx.newPage();
    const h = H.watch(page);

    await page.addInitScript(() => {
      window.__bipFired = false;
      window.addEventListener('beforeinstallprompt', function (e) {
        window.__bipFired = true;
        e.preventDefault();
      });
    });

    // ── CDP 会话要在导航前建：安装判定错误是按帧累积的，导航后再挂就读不到
    const cdp = await ctx.newCDPSession(page);
    await page.goto(BASE + '/', { waitUntil: 'load' });

    // ── P1-P5 资产
    const mf = await fetchHead(page, '/manifest.webmanifest');
    ck('P1a manifest 200', mf.status === 200, 'status=' + mf.status);
    ck('P1b manifest 类型是 manifest+json', /application\/manifest\+json/.test(mf.ct), 'ct=' + mf.ct);
    const parsed = await page.evaluate(async () => {
      const r = await fetch('/manifest.webmanifest');
      return await r.json();
    });
    ck('P2 manifest 关键字段', parsed.start_url === '/' && parsed.scope === '/' && parsed.display === 'standalone'
      && Array.isArray(parsed.icons) && parsed.icons.length >= 3,
      JSON.stringify({ su: parsed.start_url, sc: parsed.scope, dp: parsed.display, icons: parsed.icons && parsed.icons.length }));
    let iconsOk = true, iconDetail = [];
    for (const ic of (parsed.icons || [])) {
      const u = ic.src.startsWith('/') ? ic.src : '/' + ic.src;
      const r = await fetchHead(page, u);
      if (r.status !== 200 || !/image\/png/.test(r.ct) || r.bytes < 500) {
        iconsOk = false;
        iconDetail.push(u + '=' + r.status + '/' + r.ct + '/' + r.bytes);
      }
    }
    ck('P3 manifest 引的图标逐个可取回且是 PNG', iconsOk, iconDetail.join(' '));
    const sw = await fetchHead(page, '/sw.js');
    ck('P4 sw.js 200 且是 JS', sw.status === 200 && /javascript/.test(sw.ct), 'status=' + sw.status + ' ct=' + sw.ct);
    const href = await page.evaluate(() => {
      const l = document.querySelector('link[rel=manifest]');
      return l ? l.getAttribute('href') : null;
    });
    ck('P5 页面挂了 rel=manifest', href === 'manifest.webmanifest', 'href=' + href);

    // ── P6 SW 注册并激活
    let reg = null;
    for (let i = 0; i < 20; i++) {
      reg = await page.evaluate(async () => {
        const r = await navigator.serviceWorker.getRegistration();
        if (!r) return null;
        const a = r.active;
        return { scope: r.scope, state: a ? a.state : 'no-active' };
      });
      if (reg && reg.state === 'activated') break;
      await page.waitForTimeout(500);
    }
    ck('P6 SW 已注册并激活', !!reg && reg.state === 'activated' && reg.scope === BASE + '/',
      JSON.stringify(reg));

    // ── P7 Chromium 自己的判定：错误清单必须为空
    let errs = null;
    try {
      const r = await cdp.send('Page.getInstallabilityErrors');
      errs = r.installabilityErrors || [];
    } catch (e) { errs = null; }
    ck('P7 安装判定错误清单为空', Array.isArray(errs) && errs.length === 0,
      JSON.stringify(errs));

    // ── P8 事件真的发
    let fired = false;
    for (let i = 0; i < 24; i++) {
      fired = await page.evaluate(() => window.__bipFired === true);
      if (fired) break;
      await page.waitForTimeout(500);
    }
    ck('P8 beforeinstallprompt 发出', fired);

    // ── P9 产品内没有安装入口（2026-10-12 用户裁定摘掉「更多」里那一行）
    //    静态围栏读的是拼接后的 index.html，这一格量的是**浏览器真收到那份**里有没有这个节点 ——
    //    分片是按文件名升序拼的，装配上出了岔子时源码里查得干干净净、页面上那行照旧在。
    const entry = await page.evaluate(() =>
      document.querySelector('#tsMenuPwaInstall') ? 'present' : 'absent');
    ck('P9 页面里没有安装菜单项（入口已摘）', entry === 'absent', 'entry=' + entry);

    // ── P10 重新加载一次，让 SW 真正接管本页（首次注册的 controller 可能为空）
    await page.reload({ waitUntil: 'load' });
    await page.waitForTimeout(2500);
    const controlled = await page.evaluate(() => !!navigator.serviceWorker.controller);
    ck('P10 页面被 SW 接管（controller 非空）', controlled, 'controller=' + controlled);

    // ── P11 接管之下，产出仍逐段上屏（测量点：执行轨迹里的模型产出）
    const hasSelect = await page.evaluate(() => typeof window.selectWorker === 'function');
    ck('P11a 前端初始化完成（selectWorker 在）', hasSelect);
    if (!hasSelect) throw new Error('selectWorker 未导出，后续断言无意义（R6 fail-fast）');
    await page.evaluate(id => window.selectWorker(id), WID);
    await page.waitForTimeout(2000);

    // 采样器在页内跑：轮询 evaluate 每次都要一次往返，本身就把 200ms 拉成 ~1s，
    // 「逐段」这种毫秒级形态必须由页面自己的 setInterval 记录，事后一次性读回。
    await page.evaluate(() => {
      window.__pwT0 = Date.now();
      window.__pwSamples = [];
      window.__pwTimer = setInterval(() => {
        let n = 0;
        // textContent 而非 innerText：折叠行不参与排版，innerText 会读成 0（读数假小 = 断言假红）
        document.querySelectorAll('#chatBody .trace-body').forEach(e => { n += (e.textContent || '').length; });
        window.__pwSamples.push([Date.now() - window.__pwT0, n]);
      }, 80);
    });
    await page.fill('#chatInput', 'SLOW 请慢慢说');
    await page.click('#btnSend');

    const isBusy = () => page.evaluate(() => {
      const b = document.querySelector('#btnSend');
      return !!(b && b.classList.contains('stop-mode'));
    });
    let idle = false;
    for (let i = 0; i < 150; i++) {
      if (!(await isBusy())) { idle = true; break; }
      await page.waitForTimeout(300);
    }
    const sampled = await page.evaluate(() => {
      clearInterval(window.__pwTimer);
      return { t0: window.__pwT0, samples: window.__pwSamples };
    });
    ck('P11b 本轮在超时内结束', idle, 'samples=' + sampled.samples.length);

    // 只取「定稿之前」的形态：终值最后一次上升之后就不该再有中间档，收尾重渲染补的那一档不算证据。
    const pts = sampled.samples.filter(s => s[1] > 0);
    const peak = pts.length ? Math.max.apply(null, pts.map(s => s[1])) : 0;
    const rises = [];
    let last = -1;
    for (const s of pts) {
      if (s[1] > last) { rises.push(s); last = s[1]; }
      if (s[1] >= peak) break;
    }
    const spread = rises.length >= 2 ? rises[rises.length - 1][0] - rises[0][0] : 0;
    ck('P11c SW 接管下模型产出逐段上屏（≥4 档且横跨 ≥3s，非一次到位）',
      rises.length >= 4 && spread >= 3000,
      '档数=' + rises.length + ' 横跨=' + spread + 'ms 序列=' + rises.map(r => r[1]).join(','));

    // 收尾气泡：逐段上屏不能以「最后气泡没内容」为代价——那说明我把测量点选错了而不是产品在流。
    const finalLen = await page.evaluate(() => {
      const bs = document.querySelectorAll('#chatBody .tmsg.assistant .bubble');
      return bs.length ? (bs[bs.length - 1].textContent || '').trim().length : 0;
    });
    ck('P11d 建轮结束后助手气泡拿到完整回复', finalLen >= 50, '气泡长度=' + finalLen);

    // ── P12 零前端错误
    const bad = h.errors.concat(h.pageErrors);
    ck('P12 console.error / pageerror 为 0', bad.length === 0, bad.slice(0, 3).join(' | ').slice(0, 300));
  } catch (e) {
    ck('P0 脚本未抛异常', false, String(e).slice(0, 300));
    process.exitCode = 2;
  } finally {
    if (ctx) await ctx.close().catch(() => {});
    process.exitCode = await H.finish(results, null, process.exitCode === 2 ? 2 : undefined);
  }
})();
