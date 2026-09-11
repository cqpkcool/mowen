// 基座自检：用【合成 DOM】验证 harness 的原语真的能抓到目标缺陷。
//
// 为什么需要它：一条永远 PASS 的断言等于没有断言。
// R7 的核心主张是「用 DOM 计数替代 indexOf 才能发现重复气泡」——
// 这个主张必须在没有真实后端的情况下自证：同一个页面里放 2 个相同文案的用户气泡，
// countUserBubbles 必须返回 2（若返回 1，说明计数逻辑失效，P0-3 的防线形同虚设）。
//
// 无需服务端，单独运行：MOWEN_CHROME=... node e2e/verify_harness_selfcheck.js
const H = require('./lib/harness.js');

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

// 合成页面：一个 [#chatBody]，内含 2 条相同文案的用户气泡 + 1 条助手气泡 + 1 条不同文案的用户气泡
const HTML = `<!doctype html><html><body><div id="chatBody">
  <div class="tmsg user"><div class="bubble">DUPMSG target-text-alpha</div></div>
  <div class="tmsg user"><div class="bubble">DUPMSG target-text-alpha</div></div>
  <div class="tmsg assistant"><div class="bubble">target-text-alpha（助手回复里也有这段文案）</div></div>
  <div class="tmsg user"><div class="bubble">other-text-beta</div></div>
  <div class="tmsg notice"><div class="bubble">target-text-alpha（notice 里也有）</div></div>
</div></body></html>`;

(async () => {
  let browser = null;
  let rc = 0;
  try {
    browser = await H.launch();
    const page = await browser.newPage();
    await page.setContent(HTML, { waitUntil: 'domcontentloaded' });

    // ── R7：重复气泡必须被数成 2（这正是 indexOf 永远发现不了的缺陷）
    const cnt = await H.countUserBubbles(page, 'target-text-alpha');
    check('R7 计数：重复的用户气泡被数成 2 个', cnt === 2, 'count=' + cnt);

    // ── R7：只数 .tmsg.user —— 助手气泡 / notice 里的相同文案不得计入
    check('R7 计数：只数用户气泡（助手/notice 中的同文案不计）', cnt === 2,
      '若把 assistant/notice 也算进来会是 4');

    // ── 单条文案计数为 1
    const cntBeta = await H.countUserBubbles(page, 'other-text-beta');
    check('R7 计数：唯一文案计数为 1', cntBeta === 1, 'count=' + cntBeta);

    // ── 不存在的文案计数为 0
    const cntNone = await H.countUserBubbles(page, 'no-such-text');
    check('R7 计数：不存在文案计数为 0', cntNone === 0, 'count=' + cntNone);

    // ── hasText 仍是布尔语义（保留「有没有」的用法）
    check('hasText：同文案存在时返回 true', (await H.hasText(page, 'target-text-alpha')) === true);
    check('hasText：文案不存在时返回 false', (await H.hasText(page, 'no-such-text')) === false);

    // ── B-2：URL 拼接不得产生双斜杠 / 丢路径
    check('joinUrl：无尾斜杠', H.joinUrl('http://127.0.0.1:8399', '/?debug=1') === 'http://127.0.0.1:8399/?debug=1');
    check('joinUrl：有尾斜杠时不得拼成 //', H.joinUrl('http://127.0.0.1:8399/', '/?debug=1') === 'http://127.0.0.1:8399/?debug=1');
    check('joinUrl：深路径', H.joinUrl('http://127.0.0.1:8399/app', 'x') === 'http://127.0.0.1:8399/app/x');

    // ── B-1：Chrome 解析必须命中真实存在的文件
    const chrome = H.resolveChrome();
    check('Chrome 可执行文件已解析且真实存在',
      !!chrome && require('fs').existsSync(chrome), chrome);
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    await H.finish(results, browser, rc);
  }
})();
