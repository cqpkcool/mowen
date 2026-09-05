/**
 * 自测：e2e/lib/dom-mock.js 在真实 Chromium 下的路由拦截行为。
 * 不启动任何后端 —— 整站 API 由浏览器内 mock 就地 fulfill。
 */
const { chromium } = require('playwright');
const { mockApi, unmock, json, text, sse, noContent } = require('./lib/dom-mock.js');

const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const ORIGIN = 'http://127.0.0.1:59998'; // 不存在的端口，全靠 mock 兜住

let pass = 0;
let fail = 0;
function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  ok ? pass++ : fail++;
}

const PAGE_HTML = `<!doctype html><html><body><div id="out">init</div>
<script>
  window.api = async (p, opts) => {
    const r = await fetch(p, opts);
    return { status: r.status, body: await r.text() };
  };
</script></body></html>`;

(async () => {
  const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage();

  const handle = await mockApi(page, {
    origin: ORIGIN,
    routes: [
      { match: '/', respond: () => text(PAGE_HTML, 200, {}, 'text/html') },
      { match: '/api/ai/workers', respond: () => json({ ok: true, data: [{ id: 'w1', name: '员工A' }] }) },
      { match: /^\/api\/ai\/sessions/, method: 'POST', respond: ({ body }) => json({ ok: true, data: { id: 's1', echo: body } }, 201) },
      { match: '/api/ai/ping', method: 'DELETE', respond: () => noContent() },
      { match: '/api/ai/events', respond: () => sse([{ type: 'connected' }, { type: 'content', text: 'hi' }]) },
      { match: '/api/ai/boom', respond: () => { throw new Error('mock 故意抛错'); } },
      { match: '/api/ai/pre/*', respond: () => json({ ok: true, data: 'prefix-hit' }) },
    ],
    unmatched: 'empty',
  });

  // S1：整站由 mock 兜住，goto 不连真网络也能成功
  await page.goto(ORIGIN + '/', { waitUntil: 'domcontentloaded' });
  const title = await page.evaluate(() => document.getElementById('out').textContent);
  rec('S1', 'mock 提供整站 HTML，goto 无需真实服务', title === 'init', 'text=' + title);

  // S2：GET 精确匹配返回 JSON
  const r1 = await page.evaluate(() => window.api('/api/ai/workers'));
  const d1 = JSON.parse(r1.body);
  rec('S2', 'GET 精确匹配 → JSON 数据正确',
    r1.status === 200 && d1.data[0].name === '员工A', 'status=' + r1.status + ' body=' + r1.body);

  // S3：正则匹配 + 方法限定 + POST 体解析
  const r2 = await page.evaluate(() =>
    window.api('/api/ai/sessions', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ title: 'T' }),
    }),
  );
  const d2 = JSON.parse(r2.body);
  rec('S3', '正则匹配 + POST 方法 + 请求体解析',
    r2.status === 201 && d2.data.echo && d2.data.echo.title === 'T',
    'status=' + r2.status + ' echo=' + JSON.stringify(d2.data.echo));

  // S4：方法不匹配时不应命中该路由（DELETE /api/ai/sessions → 落到 unmatched=empty）
  const r3 = await page.evaluate(() => window.api('/api/ai/sessions', { method: 'DELETE' }));
  rec('S4', '方法不匹配 → 落到 unmatched=empty',
    r3.status === 200 && r3.body.includes('"ok":true'), 'status=' + r3.status + ' body=' + r3.body);

  // S5：noContent 返回 204
  const r4 = await page.evaluate(() => window.api('/api/ai/ping', { method: 'DELETE' }));
  rec('S5', 'noContent → 204', r4.status === 204, 'status=' + r4.status);

  // S6：SSE 响应内容正确
  const r5 = await page.evaluate(() => window.api('/api/ai/events'));
  rec('S6', 'sse() 输出合法 event-stream',
    r5.body.includes('data: {"type":"connected"}') && r5.body.includes('"text":"hi"'),
    'body=' + JSON.stringify(r5.body.slice(0, 60)));

  // S7：mock 处理器抛错 → 500 且不挂死页面
  const r6 = await page.evaluate(() => window.api('/api/ai/boom'));
  rec('S7', 'mock 处理器抛错 → 500 + 错误信息（不挂死）',
    r6.status === 500 && r6.body.includes('mock handler error'), 'status=' + r6.status);

  // S7b：'*' 前缀匹配命中子路径；且不误伤精确匹配（'/' 不能吃掉 API）
  const r7 = await page.evaluate(() => window.api('/api/ai/pre/deep/path'));
  const d7 = JSON.parse(r7.body);
  rec('S7b', "'*' 前缀匹配命中深层子路径，且 '/' 不误吃 API",
    d7.data === 'prefix-hit', 'data=' + d7.data);

  // S8：请求观测 count / seen
  rec('S8', 'count()/seen() 正确记录已拦截请求',
    handle.count() >= 7 && handle.seen().some((s) => s.pathname === '/api/ai/workers'),
    'count=' + handle.count());

  // S9：dispose 后拦截失效（请求打到不存在的真端口 → 失败）
  await handle.dispose();
  let afterDispose = 'no-error';
  try {
    await page.evaluate(() => window.api('/api/ai/workers'));
  } catch (e) {
    afterDispose = 'error';
  }
  rec('S9', 'dispose() 卸载拦截生效', afterDispose === 'error', '结果=' + afterDispose);

  await browser.close();
  console.log('\n=== ' + pass + ' PASS / ' + fail + ' FAIL ===');
  process.exit(fail ? 1 : 0);
})().catch((e) => {
  console.error('自测异常: ' + e.message);
  process.exit(1);
});
