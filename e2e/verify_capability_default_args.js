/**
 * e2e：能力自检（测试界面）对 create_dirs / create_files 预填 demo 参数验证
 *
 * 需求：在能力自检弹窗里选择 create_dirs / create_files 时，参数（paths 数组）应当
 *       默认预填示例值，用户只需改路径 / 加一个测试目录即可，无需从空数组开始填。
 *
 * 断言：
 *   A1  capabilityTestModal 可打开
 *   A2  工具列表加载成功，包含 create_dirs / create_files
 *   A3  选择 create_dirs → #ctArgs(JSON) 预填含 "test_dir/sub1" 与 "test_dir/sub2"
 *   A4  表单模式 textarea 同样预填了示例路径
 *   A5  选择 create_files → #ctArgs 预填含 "test_dir/a.txt" 与 "test_dir/b.txt"
 *   A6  预填 JSON 可解析且 paths 为长度为 2 的数组
 *   A7  无 JS 运行时错误
 *
 * 前置：run_capability_default_args.sh 已起服务实例（本验证不实际执行工具，无需假模型）。
 */
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

const PORT = process.env.PORT || '18199';
const BASE = 'http://127.0.0.1:' + PORT + '/';
const API = 'http://127.0.0.1:' + PORT + '/api/ai';
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const results = [];
function rec(id, name, ok, detail) {
  results.push({ id, name, ok });
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  if (!ok) markFailure();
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

(async () => {
  // 仅用于让能力自检能绑定一个 worker 工作目录（不影响预填断言）。
  const RUNID = Math.random().toString(36).slice(2, 8);
  const worker = await api('POST', '/workers', {
    name: 'Cap测试员-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/cap_test/ws',
    systemPrompt: '你是一名开发员工。',
    modelConfig: {
      provider: 'openai', model: 'noop', baseUrl: 'http://127.0.0.1:1/v1',
      apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
    },
  });
  console.log('worker =', worker.id);

  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--no-proxy-server'], proxy: { server: 'direct://' },
  });
  const ctx = await browser.newContext({ permissions: ['clipboard-read', 'clipboard-write'] });
  const page = await ctx.newPage();
  const errors = [];
  page.on('console', (m) => { if (m.type() === 'error') { const t = m.text(); if (!/Failed to load resource/i.test(t)) errors.push('CONSOLE: ' + t); } });
  page.on('pageerror', (e) => errors.push('PAGEERROR: ' + e.message));
  page.on('dialog', async (d) => { await d.accept(); });

  await page.goto(BASE, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('#workerList .wx-item', { timeout: 15000 });

  // 打开能力自检弹窗：点击 worker 弹窗里的「工具测试…」按钮（其监听器调用
  // openCapabilityTestModal → loadCapabilityTools，才会真正拉取工具列表并预填）。
  // openCapabilityTestModal 是闭包函数，无法从 window 直接调，必须走按钮事件。
  await page.evaluate((wid) => {
    const m = document.getElementById('modalWorker');
    if (m) m.setAttribute('data-id', wid); // 让自检以该 worker 工作目录执行
    const b = document.getElementById('btnWorkerToolTest');
    if (b) b.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  }, worker.id);
  await sleep(1000);

  // A1
  const modalActive = await page.evaluate(() => document.getElementById('capabilityTestModal').classList.contains('active'));
  rec('A1', '能力自检弹窗可打开（active）', modalActive, 'active=' + modalActive);

  // 等工具列表加载
  let hasTools = false;
  for (let i = 0; i < 40; i++) {
    hasTools = await page.evaluate(() => !!document.querySelector('#ctList .ct-list-item'));
    if (hasTools) break;
    await sleep(300);
  }
  rec('A2', '工具列表加载成功', hasTools, 'listItems=' + hasTools);

  async function selectTool(name) {
    await page.evaluate((n) => {
      const item = document.querySelector('#ctList .ct-list-item[data-name="' + n + '"]');
      if (!item) return;
      // 确保父分组已展开
      const grpBody = item.closest('.cap-group-body');
      if (grpBody && grpBody.classList.contains('cap-group-body-collapsed')) {
        grpBody.classList.remove('cap-group-body-collapsed');
      }
      item.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    }, name);
    await sleep(400);
  }

  async function readArgs() {
    return await page.evaluate(() => {
      const ta = document.getElementById('ctArgs');
      const jsonText = ta ? ta.value : '';
      const formBox = document.getElementById('ctFormMode');
      // 表单模式把数组/对象渲染成 textarea，其内容是 value 而非 innerText，
      // 必须显式收集控件 value 才能验证「表单也预填了示例路径」。
      let formText = '';
      if (formBox) {
        formBox.querySelectorAll('textarea, input').forEach((el) => { formText += ' ' + (el.value || ''); });
      }
      let parsed = null, err = '';
      try { parsed = JSON.parse(jsonText); } catch (e) { err = e.message; }
      return { jsonText, formText, parsed, err };
    });
  }

  // A3 / A4 / A6 —— create_dirs
  await selectTool('create_dirs');
  const d = await readArgs();
  rec('A3', 'create_dirs：JSON 预填含 test_dir/sub1 与 test_dir/sub2',
    d.jsonText.includes('test_dir/sub1') && d.jsonText.includes('test_dir/sub2'),
    'json=' + JSON.stringify(d.jsonText).slice(0, 160));
  rec('A4', 'create_dirs：表单模式同样预填示例路径',
    d.formText.includes('test_dir/sub1') && d.formText.includes('test_dir/sub2'),
    'form含sub1=' + d.formText.includes('test_dir/sub1') + ' sub2=' + d.formText.includes('test_dir/sub2'));
  rec('A6', 'create_dirs：预填 JSON 可解析且 paths 为长度 2 的数组',
    !d.err && d.parsed && Array.isArray(d.parsed.paths) && d.parsed.paths.length === 2
      && d.parsed.paths[0] === 'test_dir/sub1' && d.parsed.paths[1] === 'test_dir/sub2',
    d.err ? ('解析失败:' + d.err) : 'paths=' + JSON.stringify(d.parsed.paths));

  // A5 —— create_files
  await selectTool('create_files');
  const f = await readArgs();
  rec('A5', 'create_files：JSON 预填含 test_dir/a.txt 与 test_dir/b.txt',
    f.jsonText.includes('test_dir/a.txt') && f.jsonText.includes('test_dir/b.txt')
      && !f.err && f.parsed && Array.isArray(f.parsed.paths) && f.parsed.paths.length === 2,
    'json=' + JSON.stringify(f.jsonText).slice(0, 160));

  await shot(page, 'cap_default_args', { fullPage: false });
  rec('A7', '无 JS 运行时错误', errors.length === 0, JSON.stringify(errors));

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'CAP_DEFAULT_ARGS_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'CAP_DEFAULT_ARGS_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
        + failed.map((f) => f.id).join(','));
  await browser.close();
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
