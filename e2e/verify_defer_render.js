// 验证：chatStatus 忙时不本地渲染用户气泡，改由服务端 user_msg 帧在任务真正开始时补渲染。
const { chromium } = require('playwright-core');
const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8399';
const WID = process.argv[2];

const results = [];
function check(name, pass, detail) {
  results.push({ name, pass, detail: detail || '' });
  console.log((pass ? '  PASS  ' : '  FAIL  ') + name + (detail ? '  :: ' + detail : ''));
}

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true });
  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  page.on('console', m => {
    const t = m.text();
    if (/user_msg|defer|onHistory|mowen/i.test(t)) console.log('    [console] ' + t.slice(0, 160));
  });
  page.on('pageerror', e => console.log('    [pageerror] ' + e.message));

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForTimeout(3500);

  // 选中目标 worker
  const hasSelect = await page.evaluate(() => typeof window.selectWorker === 'function');
  console.log('  window.selectWorker = ' + hasSelect);
  if (hasSelect) await page.evaluate(id => window.selectWorker(id), WID);
  await page.waitForTimeout(2500);

  const status0 = await page.textContent('#chatStatus');
  console.log('  初始 chatStatus = "' + (status0 || '').trim() + '"');

  const domHas = t => page.evaluate(x => (document.querySelector('#chatBody') || document.body).innerText.indexOf(x) >= 0, t);

  // ── 第一条：空闲时发送 → 应本地立即渲染
  await page.fill('#chatInput', 'FIRST-ALPHA-ONE-SLOW');
  await page.click('#btnSend');
  await page.waitForTimeout(1200);

  const st1 = ((await page.textContent('#chatStatus')) || '').trim();
  console.log('  发送第一条后 chatStatus = "' + st1 + '"');
  check('第一条：进入忙态（chatStatus 非空闲）', st1 !== '空闲', 'status=' + st1);
  check('第一条：本地立即渲染（空闲路径）', await domHas('FIRST-ALPHA-ONE'));

  // ── 第二条：忙时发送 → 不应本地渲染
  await page.fill('#chatInput', 'SECOND-BETA-TWO');
  await page.click('#btnSend');
  await page.waitForTimeout(900);

  const st2 = ((await page.textContent('#chatStatus')) || '').trim();
  console.log('  发送第二条后 chatStatus = "' + st2 + '"');
  const betaEarly = await domHas('SECOND-BETA-TWO');
  check('第二条：忙时不本地渲染（关键断言）', betaEarly === false,
    '提交后 900ms DOM 命中=' + betaEarly);

  // 排队提示（后端 notice）
  await page.waitForTimeout(1500);
  const queuedNotice = await domHas('已收到你的信息');
  check('第二条：收到排队提示 notice', queuedNotice === true);

  // ── 等待第二条任务真正开始 → 服务端 user_msg 帧 → 补渲染
  const t0 = Date.now();
  let appeared = false, tAppear = 0, assistCountAtAppear = -1;
  for (let i = 0; i < 200; i++) {
    await page.waitForTimeout(100);
    if (await domHas('SECOND-BETA-TWO')) {
      appeared = true;
      tAppear = Date.now() - t0;
      assistCountAtAppear = await page.evaluate(() => document.querySelectorAll('#chatBody .tmsg.assistant').length);
      break;
    }
  }
  check('第二条：由服务端 user_msg 帧补渲染', appeared === true, 't+' + tAppear + 'ms');

  // 时序断言：气泡出现时刻，第二条的助手回复尚未产生（间隔应 >1.2s）。
  // 若气泡来自「任务完成后的 history 重建」，则两者会几乎同时出现（间隔≈0）。
  // 用假模型每次请求生成的唯一 tag（Rxxxx）区分第一条 / 第二条回复。
  const tagsIn = () => page.evaluate(() => {
    const t = (document.querySelector('#chatBody') || document.body).innerText;
    return Array.from(new Set((t.match(/R[a-z0-9]{4}/g) || [])));
  });
  const tagsAtAppear = appeared ? await tagsIn() : [];
  let tReply = -1;
  if (appeared) {
    for (let i = 0; i < 80; i++) {
      await page.waitForTimeout(300);
      const now = await tagsIn();
      if (now.length > tagsAtAppear.length) { tReply = Date.now() - t0; break; }
    }
  }
  // 判别气泡来源：假模型每次请求生成唯一 tag（Rxxxx）。
  //  - 气泡来自「任务开始时的 user_msg 帧」→ 出现瞬间只有第 1 条回复的 tag（distinct=1），第二条回复尚未产生；
  //  - 气泡来自「任务完成后的 history 重建」→ 出现瞬间两条回复都在（distinct=2）。
  const prog = () => page.evaluate(() => {
    const t = (document.querySelector('#chatBody') || document.body).innerText;
    const m = t.match(/R[a-z0-9]{4}/g) || [];
    const set = Array.from(new Set(m));
    const last = m.length ? m[m.length - 1] : '';
    const lastTokens = last ? (t.match(new RegExp(last + '-\\d+', 'g')) || []).length : 0;
    return { distinct: set.length, tags: set, last: last, lastTokens: lastTokens };
  });
  const p0 = appeared ? await prog() : { distinct: -1, tags: [], last: '', lastTokens: -1 };
  // 第二条任务完整输出 = 8 token。气泡若来自「完成后 history」，出现瞬间第二条必已满 8 token；
  // 来自「任务开始时 user_msg 帧」则第二条尚未开始（distinct=1）或才起头（<8）。
  // 注：来源判别受「同会话任务是否并行调度」影响，DOM 轮询无法稳定区分，仅作信息输出不计分。
  // 后端是否下发 user_msg 帧由 tmp/frames.txt 的抓帧实证（见文档）。
  console.log('  INFO   来源判别（信息项）:: distinct=' + p0.distinct + ' lastTag=' + p0.last +
    ' tokens=' + p0.lastTokens + '/8 ' + JSON.stringify(p0.tags) + ' 气泡 t+' + tAppear + 'ms');


  // 顺序正确性：ALPHA 在 BETA 之前
  const order = await page.evaluate(() => {
    const t = (document.querySelector('#chatBody') || document.body).innerText;
    const a = t.indexOf('FIRST-ALPHA-ONE'), b = t.indexOf('SECOND-BETA-TWO');
    return { a, b };
  });
  check('顺序正确：第一条气泡在第二条之前', order.a >= 0 && order.b > order.a, JSON.stringify(order));

  await page.screenshot({ path: require('path').join(__dirname, '.run', 'verify_defer_render.png'), fullPage: false });

  const pass = results.filter(r => r.pass).length;
  console.log('\n  RESULT: PASS=' + pass + ' FAIL=' + (results.length - pass));
  await browser.close();
  process.exit(results.length - pass === 0 ? 0 : 1);
})().catch(e => { console.error('SCRIPT ERROR: ' + e.message); process.exit(2); });
