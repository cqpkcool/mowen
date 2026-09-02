/**
 * e2e：评审跑次明细弹窗「▶ 测试本次请求」专项验证
 *
 * 需求：在「请求端点 URL」那一行加一个测试按钮 → 弹出窗体 → 把「提交数据」以格式化
 *       JSON 呈现 → 允许修改参数内容 → 重新提交到模型端点 → 响应同样以格式化 JSON 返回。
 *
 * 断言：
 *   C0  后端存在 role=request 的跑次消息（前提）
 *   C1  「请求端点 URL」行内存在 .rt-cfg-btn（▶ 测试本次请求）
 *   C2  点击后 #testRunModal 变为 active
 *   C3  #trUrl 预填为跑次记录的 requestUrl
 *   C4  #trBodyText 是 pretty JSON（首字符 {，含 2+ 空格缩进）且含 model/messages 键
 *   C5  #trBodyMeta 显示「JSON 合法」
 *   C6  改 model 为 reviewer-A-EDITED → #trBodyMeta 仍合法
 *   C7  点「发送测试」→ #trResp 变成 .jv-area 且内部有 .jv-toggle（折叠 JSON 视图）
 *   C8  #trRespMeta 显示 HTTP 200 与耗时
 *   C9  响应里 model = reviewer-A-EDITED（证明改动真的被提交到服务端）
 *   C10 响应区右上角有「复制」按钮（复用 jv-copy）
 *   C11 「恢复原始」把请求体还原（含 reviewer-A 原始 model）
 *   C12 Esc 只关测试弹窗，底层 #reviewerRunModal 仍 active（不穿透）
 *   C13 无 JS 运行时错误
 *
 * 前置：run_test_run_modal.sh 已起假模型端点（放行 CORS）+ 服务实例。
 */
const { chromium } = require('playwright');

const PORT = process.env.PORT || '18163';
const FAKE = process.env.FAKE || 'http://127.0.0.1:18998';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const RUNID = Math.random().toString(36).slice(2, 8);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const results = [];
function rec(id, name, ok, detail) {
  results.push({ id, name, ok });
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  return ok;
}

async function api(method, path, body) {
  const res = await fetch(API + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let json = null;
  try { json = JSON.parse(text); } catch (e) {}
  if (!res.ok || (json && json.ok === false)) {
    throw new Error(method + ' ' + path + ' → HTTP ' + res.status + ': ' + text.slice(0, 300));
  }
  return json && json.data !== undefined ? json.data : json;
}

async function selectWorker(page, name) {
  for (let i = 0; i < 40; i++) {
    const items = await page.$$('#workerList .wx-item');
    for (const it of items) {
      const t = await it.textContent();
      if (t && t.includes(name)) { await it.click(); return true; }
    }
    await sleep(250);
  }
  return false;
}

(async () => {
  const mc = (model) => ({
    provider: 'openai', model,
    baseUrl: FAKE + '/v1',
    apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048,
    timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
  });

  const worker = await api('POST', '/workers', {
    name: 'TR测试员-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/tr_test/ws',
    systemPrompt: '你是一名开发员工，按用户要求完成任务。',
    modelConfig: mc('worker-model'),
  });
  const WID = worker.id;
  console.log('worker =', WID);

  await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员甲', role: '最终用户', enabled: true, modelConfig: mc('reviewer-A'), maxRevisions: 3,
  });
  await api('POST', '/workers/' + WID + '/reviewers', {
    name: '评审员乙', role: '质量验收人', enabled: true, modelConfig: mc('reviewer-B'), maxRevisions: 3,
  });

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const ctx = await browser.newContext({ permissions: ['clipboard-read', 'clipboard-write'] });
  const page = await ctx.newPage();
  // 记录浏览器发出的所有请求 URL，用于证明「请求走服务端代理」而非浏览器直连模型端点。
  // 后端调用假模型是 Go 进程发起的（服务端 → 服务端），不会被 page.on('request') 捕获；
  // 因此只要这里出现指向假模型端口的请求，就说明前端在浏览器里直连了。
  const reqLog = [];
  page.on('request', (r) => { reqLog.push(r.url()); });
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });
  await selectWorker(page, worker.name);
  await sleep(1200);

  await page.click('#chatInput');
  await page.fill('#chatInput', 'TR测试' + RUNID.toUpperCase() + ' 请写一个 demo.py 实现 add(a,b)');
  await page.click('#btnSend');

  // 等评审跑次产生
  let runs = [];
  for (let i = 0; i < 150; i++) {
    try { runs = ((await api('GET', '/workers/' + WID + '/reviewer-runs')) || {}).runs || []; } catch (e) {}
    if (runs.length >= 1) break;
    await sleep(1000);
  }
  console.log('runs =', runs.length);
  if (!runs.length) { console.log('TR_FAIL 没有产生跑次'); await browser.close(); process.exit(1); }

  // 找一条含 role=request 的 run
  let targetRun = null, requestMsg = null;
  outer: for (const r of runs) {
    const d = await api('GET', '/workers/' + WID + '/reviewer-runs/' + r.id);
    const msgs = (d && d.messages) || [];
    for (const m of msgs) {
      if (m && m.role === 'request' && typeof m.content === 'string' && m.content.trim()) {
        targetRun = d; requestMsg = m; break outer;
      }
    }
  }
  rec('C0', '后端存在 role=request 的跑次消息（前提）', !!(requestMsg && targetRun),
    targetRun ? 'runId=' + targetRun.run.id : '未找到');
  if (!targetRun) { await browser.close(); process.exit(1); }

  // 打开评审跑次明细弹窗
  await page.reload({ waitUntil: 'domcontentloaded' });
  await sleep(900);
  await selectWorker(page, worker.name);
  await sleep(1200);
  await page.click('.dock-acc-header[data-toggle="committee"]').catch(() => {});
  await page.waitForSelector('#committeeView .rv-run-item', { timeout: 20000 });
  await sleep(600);
  await page.click('.rv-run-item[data-run="' + targetRun.run.id + '"]');
  await page.waitForSelector('#reviewerRunModal', { state: 'visible', timeout: 10000 });
  await sleep(1000);

  // C1：URL 行内有测试按钮
  const btnProbe = await page.evaluate(() => {
    const rows = [...document.querySelectorAll('#rrBody .rt-cfg')];
    for (const row of rows) {
      const k = row.querySelector('.rt-cfg-k');
      if (k && k.textContent.trim() === '请求端点 URL') {
        const btn = row.querySelector('.rt-cfg-btn');
        if (!btn) return { ok: false, reason: 'URL 行内没有按钮' };
        const r = btn.getBoundingClientRect();
        return {
          ok: true, text: btn.textContent.replace(/\s+/g, ' ').trim(),
          title: btn.getAttribute('title'),
          w: r.width, h: r.height,
          urlValue: (row.querySelector('.rt-cfg-v') || {}).textContent || '',
        };
      }
    }
    return { ok: false, reason: '未找到「请求端点 URL」行' };
  });
  rec('C1', '「请求端点 URL」行内存在「▶ 测试本次请求」按钮',
    !!(btnProbe.ok && /测试/.test(btnProbe.text || '') && btnProbe.w > 0 && btnProbe.h > 0),
    JSON.stringify(btnProbe));

  // C2：点击后测试弹窗打开
  await page.evaluate(() => {
    const rows = [...document.querySelectorAll('#rrBody .rt-cfg')];
    for (const row of rows) {
      const k = row.querySelector('.rt-cfg-k');
      if (k && k.textContent.trim() === '请求端点 URL') {
        row.querySelector('.rt-cfg-btn').dispatchEvent(new MouseEvent('click', { bubbles: true }));
        return;
      }
    }
  });
  await sleep(500);
  const modalState = await page.evaluate(() => {
    const m = document.querySelector('#testRunModal');
    return { active: !!(m && m.classList.contains('active')), visible: m ? m.offsetWidth > 0 : false };
  });
  rec('C2', '点击后 #testRunModal 弹出（active 且可见）',
    modalState.active && modalState.visible, JSON.stringify(modalState));

  // C3 / C4 / C5：预填内容
  const prefill = await page.evaluate(() => ({
    url: (document.querySelector('#trUrl') || {}).value || '',
    key: (document.querySelector('#trApiKey') || {}).value || '',
    body: (document.querySelector('#trBodyText') || {}).value || '',
    meta: (document.querySelector('#trBodyMeta') || {}).textContent || '',
    metaCls: (document.querySelector('#trBodyMeta') || {}).className || '',
    sub: (document.querySelector('#trSub') || {}).textContent || '',
  }));
  rec('C3', '#trUrl 预填为跑次记录的 requestUrl',
    prefill.url === (targetRun.run.requestUrl || ''),
    'trUrl=' + prefill.url + ' 期望=' + (targetRun.run.requestUrl || ''));

  const bodyHead = prefill.body.trim().charAt(0);
  const pretty = /(?:\r\n|\r|\n) {2,}"[^"\\\n]+":/.test(prefill.body);
  const bodyObj = (() => { try { return JSON.parse(prefill.body); } catch (e) { return null; } })();
  rec('C4', '请求体是格式化的 pretty JSON（首字符 {、2+ 空格缩进、可解析）',
    bodyHead === '{' && pretty && !!bodyObj,
    'head=' + JSON.stringify(prefill.body.slice(0, 40)) + ' len=' + prefill.body.length);
  rec('C4b', '重建出的请求体含 model / messages（tools 缺则不要求）',
    !!(bodyObj && bodyObj.model && Array.isArray(bodyObj.messages) && bodyObj.messages.length > 0),
    bodyObj ? 'model=' + bodyObj.model + ' messages=' + (bodyObj.messages || []).length
      + ' tools=' + ((bodyObj.tools || []).length) + ' stream=' + bodyObj.stream : '解析失败');
  rec('C5', '#trBodyMeta 显示 JSON 合法（.ok）',
    /合法/.test(prefill.meta) && /ok/.test(prefill.metaCls),
    'meta="' + prefill.meta + '" cls=' + prefill.metaCls);
  rec('C5b', 'Authorization 默认为空（服务端不下发明文 key）',
    prefill.key === '', 'key=' + JSON.stringify(prefill.key));

  // C18 / C19 / C20：apiKey 走 HTTP header（不在 JSON body 里）→ 「实际请求头」预览必须显式呈现
  const hdrEmpty = await page.evaluate(() => {
    const el = document.querySelector('#trHeaders');
    if (!el) return { ok: false };
    return { ok: true, text: el.textContent, lines: el.querySelectorAll('.tr-h-line').length, html: el.innerHTML };
  });
  rec('C18', '存在「实际请求头」预览，列出 POST / Content-Type / Authorization 三行',
    !!(hdrEmpty.ok && hdrEmpty.lines === 3
      && /POST/.test(hdrEmpty.text) && /Content-Type/.test(hdrEmpty.text) && /Authorization/.test(hdrEmpty.text)),
    'lines=' + hdrEmpty.lines + ' text=' + JSON.stringify((hdrEmpty.text || '').slice(0, 90)));
  rec('C19', '未填 apiKey 时预览明确提示「未填写，不发送」',
    !!(hdrEmpty.ok && /未填写/.test(hdrEmpty.text) && /不发送/.test(hdrEmpty.text)),
    'text=' + JSON.stringify((hdrEmpty.text || '').slice(0, 120)));

  // 填一个假 key → 预览应显示脱敏值，且明文绝不能出现在 DOM 里
  const FAKE_KEY = 'sk-abcdefghijklmnopqrstuvwxyz1234';
  const hdrFilled = await page.evaluate((key) => {
    const input = document.querySelector('#trApiKey');
    input.value = key;
    input.dispatchEvent(new Event('input', { bubbles: true }));
    const el = document.querySelector('#trHeaders');
    return { ok: true, text: el.textContent, innerHTML: el.innerHTML };
  }, FAKE_KEY);
  await sleep(200);
  const hdrAfter = await page.evaluate(() => {
    const el = document.querySelector('#trHeaders');
    return { text: el.textContent, hasKeyCls: el.classList.contains('has-key') };
  });
  rec('C20', '填入 apiKey 后预览显示脱敏值（sk-****1234），明文不落 DOM',
    !!hdrAfter.text && /sk-\*{4}1234/.test(hdrAfter.text)
      && !hdrAfter.text.includes('abcdefghijklmnopqrstuvwxyz') && hdrAfter.hasKeyCls === true,
    'text=' + JSON.stringify((hdrAfter.text || '').slice(0, 130)) + ' hasKeyCls=' + hdrAfter.hasKeyCls);
  // 清空，恢复「未填写」态，避免影响后续发送断言
  await page.evaluate(() => {
    const input = document.querySelector('#trApiKey');
    input.value = '';
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await sleep(150);

  // C6：改 model
  const EDITED = (bodyObj && bodyObj.model ? bodyObj.model : 'reviewer-A') + '-EDITED';
  const editedBody = await page.evaluate((edited) => {
    const ta = document.querySelector('#trBodyText');
    ta.value = ta.value.replace(/"model":\s*"[^"]*"/, '"model": "' + edited + '"');
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    return ta.value;
  }, EDITED);
  await sleep(300);
  const afterEdit = await page.evaluate(() => ({
    meta: (document.querySelector('#trBodyMeta') || {}).textContent || '',
    metaCls: (document.querySelector('#trBodyMeta') || {}).className || '',
  }));
  rec('C6', '修改参数（model → ' + EDITED + '）后 JSON 仍合法',
    editedBody.includes(EDITED) && /合法/.test(afterEdit.meta) && /ok/.test(afterEdit.metaCls),
    'meta="' + afterEdit.meta + '"');

  // C7 / C8 / C9 / C10：发送测试
  await page.evaluate(() => {
    document.querySelector('#trSubmit').dispatchEvent(new MouseEvent('click', { bubbles: true }));
  });
  // 等响应落地
  let respState = null;
  for (let i = 0; i < 60; i++) {
    respState = await page.evaluate(() => {
      const r = document.querySelector('#trResp');
      const meta = document.querySelector('#trRespMeta');
      return {
        cls: r ? r.className : '',
        text: r ? r.textContent.slice(0, 400) : '',
        toggleCount: r ? r.querySelectorAll('.jv-toggle').length : 0,
        hasJvRoot: !!(r && r.querySelector('.jv')),
        hasCopy: !!(r && r.querySelector('.jv-copy')),
        meta: meta ? meta.textContent : '',
        metaCls: meta ? meta.className : '',
      };
    });
    if (respState.cls.includes('jv-area') && respState.toggleCount > 0) break;
    await sleep(500);
  }
  rec('C7', '响应以 .jv-area 折叠 JSON 视图呈现（含 .jv 根 + toggle）',
    respState.cls.includes('jv-area') && respState.hasJvRoot && respState.toggleCount > 0,
    'cls=' + respState.cls + ' toggles=' + respState.toggleCount + ' text头=' + JSON.stringify(respState.text.slice(0, 60)));
  rec('C8', '#trRespMeta 显示 HTTP 200 与耗时',
    /HTTP\s+200/.test(respState.meta) && /\d+\s*ms/.test(respState.meta) && /ok/.test(respState.metaCls),
    'meta="' + respState.meta + '"');
  rec('C9', '响应体里 model = 修改后的值（改动确实提交到服务端）',
    respState.text.includes(EDITED),
    '查找 ' + EDITED + ' → ' + (respState.text.includes(EDITED) ? '命中' : '未命中'));
  rec('C10', '响应区复用 .jv-copy 复制按钮',
    respState.hasCopy, 'hasCopy=' + respState.hasCopy);

  // C10b：复制按钮贴在响应区**底部**右下角，且不在整个 modal 顶部右上角（修复前 bug：飘到 ✕ 旁边）
  const copyPos = await page.evaluate(() => {
    const btn = document.querySelector('#trResp > .jv-copy');
    const resp = document.querySelector('#trResp');
    const modal = document.querySelector('#testRunModal');
    if (!btn || !resp || !modal) return { ok: false };
    const br = btn.getBoundingClientRect();
    const rr = resp.getBoundingClientRect();
    const mr = modal.getBoundingClientRect();
    return {
      ok: true,
      btnTop: br.top, btnBottom: br.bottom, btnRight: br.right,
      respTop: rr.top, respBottom: rr.bottom, respRight: rr.right,
      modalTop: mr.top, modalRight: mr.right,
      bottomGap: Math.abs(br.bottom - rr.bottom),
    };
  });
  rec('C10b', '复制按钮贴在响应区底部右下角（不再飘到 modal 顶部）',
    !!(copyPos.ok
      && copyPos.btnBottom > copyPos.respTop + (copyPos.respBottom - copyPos.respTop) / 2  // 在响应区下半部
      && copyPos.btnRight <= copyPos.respRight + 1   // 右边缘对齐
      && copyPos.btnTop < copyPos.respBottom          // 不超出响应区下沿
      && copyPos.btnTop > copyPos.modalTop + 60),     // 远离 modal 顶部（不再飘到 ✕ 旁边）
    'btn=' + Math.round(copyPos.btnTop) + ',' + Math.round(copyPos.btnBottom)
       + ',' + Math.round(copyPos.btnRight)
       + '  resp=' + Math.round(copyPos.respTop) + ',' + Math.round(copyPos.respBottom)
       + '  modal.top=' + Math.round(copyPos.modalTop));

  // 展开响应树，读完整文本确认是模型真实返回
  const respText = await page.evaluate(() => {
    const r = document.querySelector('#trResp');
    if (!r) return '';
    r.querySelectorAll('.jv-toggle').forEach((a) => {
      const body = a.nextElementSibling;
      if (body && body.classList.contains('jv-children') && !a.classList.contains('jv-open')) {
        a.classList.add('jv-open');
        const c = a.querySelector('.jv-caret'); if (c) c.textContent = '▾';
        body.style.display = '';
      }
    });
    return r.textContent;
  });
  const hasChoice = /choices/.test(respText) && /finish_reason/.test(respText);
  rec('C9b', '展开后能看到 choices / finish_reason 等完整响应结构',
    hasChoice, 'len=' + respText.length + ' head=' + JSON.stringify(respText.slice(0, 80)));

  await page.screenshot({ path: 'D:/tmp/tr_test/tr_modal.png', fullPage: false }).catch(() => {});

  // C11：恢复原始
  await page.evaluate(() => {
    document.querySelector('#trReset').dispatchEvent(new MouseEvent('click', { bubbles: true }));
  });
  await sleep(300);
  const afterReset = await page.evaluate(() => ({
    body: (document.querySelector('#trBodyText') || {}).value || '',
    meta: (document.querySelector('#trBodyMeta') || {}).textContent || '',
  }));
  rec('C11', '「恢复原始」把请求体还原为跑次原始参数',
    !afterReset.body.includes(EDITED) && afterReset.body === prefill.body,
    '含EDITED=' + afterReset.body.includes(EDITED) + ' 与原始一致=' + (afterReset.body === prefill.body));

  // C14 / C15 / C16：错误响应（401）应有红边 + 红 banner 抽出错误信息。
  // 把 URL 切到 /v1/chat/completions-err（假端点固定返 401 + {"error":"错误"}）。
  // 把 URL 切到 /v1/chat/completions-err（假端点固定返 401 + {"error":"错误"}），
  // 并把请求体重置成最小合法 JSON（避免上一轮 EDITED 残留干扰）。
  await page.evaluate((fakePort) => {
    document.querySelector('#trUrl').value = 'http://127.0.0.1:' + fakePort + '/v1/chat/completions-err';
    document.querySelector('#trBodyText').value = JSON.stringify(
      { model: 'reviewer-A', messages: [{ role: 'user', content: 'hi' }], stream: false }, null, 2);
    document.querySelector('#trBodyText').dispatchEvent(new Event('input', { bubbles: true }));
  }, FAKE.match(/:(\d+)$/)[1]);
  await page.evaluate(() => {
    document.querySelector('#trSubmit').dispatchEvent(new MouseEvent('click', { bubbles: true }));
  });
  let errState = null;
  for (let i = 0; i < 40; i++) {
    errState = await page.evaluate(() => {
      const r = document.querySelector('#trResp');
      const meta = document.querySelector('#trRespMeta');
      const banner = document.querySelector('#trResp .tr-resp-banner');
      return {
        cls: r ? r.className : '',
        meta: meta ? meta.textContent : '',
        metaCls: meta ? meta.className : '',
        bannerText: banner ? banner.textContent : '',
        bannerBg: banner ? getComputedStyle(banner).backgroundColor : '',
        borderColor: r ? getComputedStyle(r).borderColor || getComputedStyle(r).borderTopColor : '',
      };
    });
    if (/HTTP\s+401/.test(errState.meta)) break;
    await sleep(400);
  }
  rec('C14', '401 响应区加上 .tr-resp-err 红边样式',
    /tr-resp-err/.test(errState.cls),
    'cls=' + errState.cls);
  rec('C15', '错误响应顶部有红 banner 抽出错误信息（含「错误」）',
    !!errState.bannerText && /错误/.test(errState.bannerText),
    'banner="' + errState.bannerText + '" bg=' + errState.bannerBg);
  // C15b：banner 抽取的是 error.message（而不是 key 名 "error"），验证嵌套结构被正确展开
  rec('C15b', 'banner 内容来自 error.message，不是 key 名「error」',
    errState.bannerText && /API|错误|authentication/.test(errState.bannerText) && !/^⚠\s*error\s*$/i.test(errState.bannerText),
    'banner="' + errState.bannerText + '"');
  rec('C16', '#trRespMeta 在错误时呈 .err 红字 + 显 HTTP 401',
    /HTTP\s+401/.test(errState.meta) && /err/.test(errState.metaCls),
    'meta="' + errState.meta + '" cls=' + errState.metaCls);
  // C17：错误响应的 JSON 树默认全部展开（不必点击就能看到 message/type/code）
  const errExpanded = await page.evaluate(() => {
    const resp = document.querySelector('#trResp');
    if (!resp) return { ok: false };
    const toggles = [...resp.querySelectorAll('.jv-toggle')];
    const opens = toggles.filter((a) => a.classList.contains('jv-open'));
    const allBodyDisplay = toggles.map((a) => {
      const body = a.nextElementSibling;
      return body && body.classList?.contains('jv-children') ? getComputedStyle(body).display : null;
    });
    return {
      ok: toggles.length > 0,
      total: toggles.length, opened: opens.length,
      displays: allBodyDisplay,
    };
  });
  rec('C17', '错误响应的 JSON 树自动展开所有 toggle（不必手动点）',
    !!(errExpanded.ok && errExpanded.total > 0 && errExpanded.total === errExpanded.opened
      && errExpanded.displays.every((d) => d === null || d === 'block' || d === 'flex' || d === '')),
    'total=' + errExpanded.total + ' opened=' + errExpanded.opened + ' displays=' + JSON.stringify(errExpanded.displays));
  // 顺手存一张错误态截图
  await page.screenshot({ path: 'D:/tmp/tr_test/tr_modal_err.png', fullPage: false }).catch(() => {});

  // C12：Esc 只关测试弹窗
  await page.keyboard.press('Escape');
  await sleep(500);
  const escState = await page.evaluate(() => ({
    testActive: document.querySelector('#testRunModal')?.classList.contains('active') || false,
    runActive: document.querySelector('#reviewerRunModal')?.classList.contains('active') || false,
  }));
  rec('C12', 'Esc 只关测试弹窗，底层评审明细弹窗仍开着（不穿透）',
    escState.testActive === false && escState.runActive === true, JSON.stringify(escState));

  rec('C13', '无 JS 运行时错误', errors.length === 0, JSON.stringify(errors));

  // C21 / C22：请求必须由服务端代发（POST /api/ai/test-request），浏览器不能直连模型端点。
  // 直连会被目标服务的 CORS 策略拦掉 —— 这正是改用代理的原因。
  const viaProxy = reqLog.filter((u) => u.includes('/api/ai/test-request'));
  const fakePort = FAKE.match(/:(\d+)$/)[1];
  const directHits = reqLog.filter((u) => u.includes('127.0.0.1:' + fakePort) || u.includes('localhost:' + fakePort));
  rec('C21', '提交走服务端代理 POST /api/ai/test-request',
    viaProxy.length > 0, '命中 ' + viaProxy.length + ' 次 例=' + JSON.stringify((viaProxy[0] || '').slice(0, 80)));
  rec('C22', '浏览器未直连模型端点（无 CORS 风险）',
    directHits.length === 0,
    '直达命中 ' + directHits.length + ' 条' + (directHits.length ? '：' + JSON.stringify(directHits.slice(0, 3)) : ''));

  // C23：核心收益 —— 目标服务**不放行 CORS**时，经服务端代理仍能正常拿到 200 响应。
  // 浏览器直连同一地址必然被同源策略拦掉（这是当初放弃浏览器直连方案的原因）。
  await page.evaluate((fakePort) => {
    document.querySelector('#trUrl').value = 'http://127.0.0.1:' + fakePort + '/v1/chat/completions-nocors';
    document.querySelector('#trBodyText').value = JSON.stringify(
      { model: 'nocors-model', messages: [{ role: 'user', content: 'hi' }], stream: false }, null, 2);
    document.querySelector('#trBodyText').dispatchEvent(new Event('input', { bubbles: true }));
  }, FAKE.match(/:(\d+)$/)[1]);
  await page.evaluate(() => {
    document.querySelector('#trSubmit').dispatchEvent(new MouseEvent('click', { bubbles: true }));
  });
  let nocors = null;
  for (let i = 0; i < 40; i++) {
    nocors = await page.evaluate(() => {
      const r = document.querySelector('#trResp');
      const meta = document.querySelector('#trRespMeta');
      return { cls: r ? r.className : '', text: r ? r.textContent.slice(0, 300) : '', meta: meta ? meta.textContent : '' };
    });
    if (/HTTP\s+200/.test(nocors.meta) && /nocors-ok/.test(nocors.text)) break;
    await sleep(400);
  }
  rec('C23', '目标服务不放行 CORS 时，经服务端代理仍能拿到 200（浏览器直连必被拦）',
    /HTTP\s+200/.test(nocors.meta) && /nocors-ok/.test(nocors.text) && /jv-area/.test(nocors.cls),
    'meta="' + nocors.meta + '" cls=' + nocors.cls);

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'TR_MODAL_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'TR_MODAL_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
        + failed.map((f) => f.id).join(','));
  await browser.close();
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
