/**
 * e2e：能力自检（测试界面）默认折叠 + 全工具默认测试数据验证
 *
 * 需求：① 打开能力自检时所有分组默认折叠；② 任意 function calling 工具都有默认测试数据。
 *
 * 断言：
 *   B1  能力自检弹窗可打开
 *   B2  工具列表加载成功
 *   B3  默认所有分组 body 带 cap-group-body-collapsed（折叠态）
 *   B4  「全部展开」按钮文案为「全部展开」
 *   B5  点击「全部展开」后所有分组 body 不再折叠
 *   B6  read_file 预填：target_file="test_dir/input.txt"、offset=1、limit=100
 *   B7  run_terminal_cmd 预填：command="echo hello"、description="测试命令"、timeout=120、run_in_background=false
 *   B8  create_worker 预填：name="test_name"、role="assistant"、systemPrompt 非空、modelConfig.provider="openai"
 *   B9  todo_write 预填：todos 为数组且第 0 项 title="测试标题"、status="pending"
 *   B10 grep 预填：pattern="TODO|FIXME"、glob="**\/*.go"、path="test_dir/input.txt"
 *   B11 list_tasks 的 session_id 为下拉列表，且选项从数据库会话加载
 *   B13 video_to_gif 预填 input_path="test_dir/input.mp4"、output_path="test_dir/video_to_gif/out.gif"、fps=10、scale=480
 *   B14 image_compress 预填 input_path="test_dir/input.jpg"、output_path="test_dir/image_compress/out.png"、quality=82
 *   B18 image_stitch 预填 input_paths=["test_dir/input1.jpg","test_dir/input2.jpg"]、output_path="test_dir/image_stitch/out.png"
 *   B19 image_info 预填 path="test_dir/input.jpg"
 *   B20 create_dirs 预填 paths=["test_dir/sub1","test_dir/sub2"]（schema default）
 *   B22 create_files 预填 paths=["test_dir/a.txt","test_dir/b.txt"]（schema default）
 *   B21 write_file 预填 file_path="test_dir/input.txt"、content="Hello, World!"
 *   B15 pdf_merge 预填 input_paths=["test_dir/input1.pdf","test_dir/input2.pdf"]、output_path="test_dir/pdf_merge/out.pdf"
 *   B16 media 拆分为 视频/图片/文档，nuphus 拆分为 浏览器/桌面
 *   B17 标题栏按 topbar 样式（.ct-topbar、40px、关闭为 app-icon 按钮）
 *   B12 无 JS 运行时错误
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
  const RUNID = Math.random().toString(36).slice(2, 8);
  const worker = await api('POST', '/workers', {
    name: 'Cap折叠测试-' + RUNID, role: 'assistant', mode: 'agent',
    workingDir: 'D:/tmp/cap_test/ws',
    systemPrompt: '你是一名开发员工。',
    modelConfig: {
      provider: 'openai', model: 'noop', baseUrl: 'http://127.0.0.1:1/v1',
      apiKey: 'sk-fake', temperature: 0.1, maxTokens: 2048, timeoutMs: 30000, sseIdleMs: 20000, maxRetries: 0,
    },
  });
  const session = await api('POST', '/workers/' + worker.id + '/sessions', { title: 'Cap测试会话-' + RUNID });
  console.log('worker =', worker.id, 'session =', session.id);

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

  await page.evaluate((wid) => {
    const m = document.getElementById('modalWorker');
    if (m) m.setAttribute('data-id', wid);
    const b = document.getElementById('btnWorkerToolTest');
    if (b) b.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  }, worker.id);
  await sleep(1000);

  // B1
  const modalActive = await page.evaluate(() => document.getElementById('capabilityTestModal').classList.contains('active'));
  rec('B1', '能力自检弹窗可打开（active）', modalActive, 'active=' + modalActive);

  // B2
  let hasTools = false;
  for (let i = 0; i < 40; i++) {
    hasTools = await page.evaluate(() => !!document.querySelector('#ctList .ct-list-item'));
    if (hasTools) break;
    await sleep(300);
  }
  rec('B2', '工具列表加载成功', hasTools, 'listItems=' + hasTools);

  // B3 / B4
  const collapsedState = await page.evaluate(() => {
    const bodies = document.querySelectorAll('#ctList .cap-group-body');
    const collapsed = document.querySelectorAll('#ctList .cap-group-body.cap-group-body-collapsed');
    const btn = document.getElementById('ctExpandAll');
    return {
      total: bodies.length,
      collapsed: collapsed.length,
      btnText: btn ? btn.textContent.trim() : 'N/A',
    };
  });
  rec('B3', '默认所有分组折叠（body 带 cap-group-body-collapsed）',
    collapsedState.total > 0 && collapsedState.total === collapsedState.collapsed,
    JSON.stringify(collapsedState));
  rec('B4', '「全部展开」按钮初始文案为「全部展开」',
    collapsedState.btnText === '全部展开',
    'btnText=' + collapsedState.btnText);

  // B5：点击全部展开，验证所有 body 不再折叠
  await page.evaluate(() => {
    const btn = document.getElementById('ctExpandAll');
    if (btn) btn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  });
  await sleep(400);
  const expandedState = await page.evaluate(() => {
    const bodies = document.querySelectorAll('#ctList .cap-group-body');
    const collapsed = document.querySelectorAll('#ctList .cap-group-body.cap-group-body-collapsed');
    return { total: bodies.length, collapsed: collapsed.length };
  });
  rec('B5', '点击「全部展开」后所有分组展开',
    expandedState.total > 0 && expandedState.collapsed === 0,
    JSON.stringify(expandedState));

  // B17：标题栏按 topbar 样式（ct-topbar + 40px + 关闭为 app-icon 按钮）
  const headerInfo = await page.evaluate(() => {
    const h = document.querySelector('#capabilityTestModal .ct-topbar');
    const c = document.getElementById('ctClose');
    return {
      hasTopbar: !!h,
      height: h ? Math.round(h.getBoundingClientRect().height) : -1,
      closeTag: c ? c.tagName : 'N/A',
      closeIsAppIcon: !!(c && c.classList.contains('app-icon')),
    };
  });
  rec('B17', '能力自检标题栏为 topbar 形态（.ct-topbar、40px、关闭为 app-icon 按钮）',
    headerInfo.hasTopbar && headerInfo.height === 40 && headerInfo.closeTag === 'BUTTON' && headerInfo.closeIsAppIcon,
    JSON.stringify(headerInfo));

  // B16：media 组按 视频/图片/文档、nuphus 组按 浏览器/桌面 拆分展示
  const groupNames = await page.evaluate(() =>
    Array.from(document.querySelectorAll('#ctList .cap-group-name')).map((n) => n.textContent.trim()));
  rec('B16', 'media 拆分为 视频/图片/文档、nuphus 拆分为 浏览器/桌面（不再有 media/nuphus 组）',
    groupNames.includes('视频') && groupNames.includes('图片') && groupNames.includes('文档')
      && groupNames.includes('浏览器') && groupNames.includes('桌面')
      && !groupNames.includes('media') && !groupNames.includes('nuphus'),
    JSON.stringify(groupNames));

  async function selectTool(name) {
    await page.evaluate((n) => {
      const item = document.querySelector('#ctList .ct-list-item[data-name="' + n + '"]');
      if (!item) return;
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
      let parsed = null, err = '';
      try { parsed = JSON.parse(jsonText); } catch (e) { err = e.message; }
      return { jsonText, parsed, err };
    });
  }

  // B6：read_file
  await selectTool('read_file');
  const r = await readArgs();
  rec('B6', 'read_file 预填 target_file="test_dir/input.txt"、offset=1、limit=100',
    !r.err && r.parsed && r.parsed.target_file === 'test_dir/input.txt' && r.parsed.offset === 1 && r.parsed.limit === 100,
    r.err ? r.err : JSON.stringify(r.parsed));

  // B7：run_terminal_cmd
  await selectTool('run_terminal_cmd');
  const t = await readArgs();
  rec('B7', 'run_terminal_cmd 预填 command="echo hello"、description="测试命令"、timeout=120、run_in_background=false',
    !t.err && t.parsed && t.parsed.command === 'echo hello' && t.parsed.description === '测试命令'
      && t.parsed.timeout === 120 && t.parsed.run_in_background === false,
    t.err ? t.err : JSON.stringify(t.parsed));

  // B8：create_worker
  await selectTool('create_worker');
  const c = await readArgs();
  rec('B8', 'create_worker 预填 name="test_name"、role="assistant"、systemPrompt 非空、modelConfig.provider="openai"',
    !c.err && c.parsed && c.parsed.name === 'test_name' && c.parsed.role === 'assistant'
      && !!c.parsed.systemPrompt && c.parsed.modelConfig && c.parsed.modelConfig.provider === 'openai',
    c.err ? c.err : JSON.stringify(c.parsed));

  // B9：todo_write
  await selectTool('todo_write');
  const td = await readArgs();
  const todo0 = td.parsed && Array.isArray(td.parsed.todos) && td.parsed.todos[0];
  rec('B9', 'todo_write 预填 todos[0].title="测试标题"、status="pending"',
    !td.err && todo0 && todo0.title === '测试标题' && todo0.status === 'pending',
    td.err ? td.err : JSON.stringify(td.parsed));

  // B10：grep（截图中 pattern 为空导致失败，现在必须有 demo pattern）
  await selectTool('grep');
  const g = await readArgs();
  rec('B10', 'grep 预填 pattern="TODO|FIXME"、glob="**/*.go"、path="test_dir/input.txt"',
    !g.err && g.parsed && g.parsed.pattern === 'TODO|FIXME'
      && g.parsed.glob === '**/*.go' && g.parsed.path === 'test_dir/input.txt',
    g.err ? g.err : JSON.stringify(g.parsed));

  // B11：list_tasks 的 session_id 应从数据库加载为下拉列表
  await selectTool('list_tasks');
  const sessionSelectInfo = await page.evaluate(() => {
    const sel = document.querySelector('#ctFormMode select[data-key="session_id"]');
    const opts = sel ? Array.from(sel.options).map(function (o) { return { value: o.value, text: o.text }; }) : [];
    return {
      isSelect: !!sel,
      xsource: sel ? sel.getAttribute('data-x-source') : null,
      optionCount: opts.length,
      hasCreatedOption: opts.some(function (o) { return o.text.indexOf('Cap测试会话') !== -1; }),
    };
  });
  rec('B11', 'list_tasks 的 session_id 为下拉列表且从数据库加载会话',
    sessionSelectInfo.isSelect && sessionSelectInfo.xsource === 'sessions' && sessionSelectInfo.hasCreatedOption,
    JSON.stringify(sessionSelectInfo));

  // B13：video_to_gif（媒体工具上下文感知默认路径与数值）
  await selectTool('video_to_gif');
  const vg = await readArgs();
  rec('B13', 'video_to_gif 预填 input_path="test_dir/input.mp4"、output_path="test_dir/video_to_gif/out.gif"、fps=10、scale=480',
    !vg.err && vg.parsed && vg.parsed.input_path === 'test_dir/input.mp4'
      && vg.parsed.output_path === 'test_dir/video_to_gif/out.gif' && vg.parsed.fps === 10 && vg.parsed.scale === 480,
    vg.err ? vg.err : JSON.stringify(vg.parsed));

  // B14：image_compress
  await selectTool('image_compress');
  const ic = await readArgs();
  rec('B14', 'image_compress 预填 input_path="test_dir/input.jpg"、output_path="test_dir/image_compress/out.png"、quality=82',
    !ic.err && ic.parsed && ic.parsed.input_path === 'test_dir/input.jpg'
      && ic.parsed.output_path === 'test_dir/image_compress/out.png' && ic.parsed.quality === 82,
    ic.err ? ic.err : JSON.stringify(ic.parsed));

  // B18：image_stitch 批量输入与输出目录约定
  await selectTool('image_stitch');
  const is = await readArgs();
  rec('B18', 'image_stitch 预填 input_paths=["test_dir/input1.jpg","test_dir/input2.jpg"]、output_path="test_dir/image_stitch/out.png"',
    !is.err && is.parsed && Array.isArray(is.parsed.input_paths)
      && is.parsed.input_paths[0] === 'test_dir/input1.jpg' && is.parsed.input_paths[1] === 'test_dir/input2.jpg'
      && is.parsed.output_path === 'test_dir/image_stitch/out.png',
    is.err ? is.err : JSON.stringify(is.parsed));

  // B19：image_info 的 path 也走 test_dir/input.jpg
  await selectTool('image_info');
  const ii = await readArgs();
  rec('B19', 'image_info 预填 path="test_dir/input.jpg"',
    !ii.err && ii.parsed && ii.parsed.path === 'test_dir/input.jpg',
    ii.err ? ii.err : JSON.stringify(ii.parsed));

  // B20：create_dirs / create_files 的 paths 也走 test_dir 约定
  await selectTool('create_dirs');
  const cd = await readArgs();
  rec('B20', 'create_dirs 预填 paths=["test_dir/sub1","test_dir/sub2"]（schema default）',
    !cd.err && cd.parsed && Array.isArray(cd.parsed.paths) && cd.parsed.paths[0] === 'test_dir/sub1',
    cd.err ? cd.err : JSON.stringify(cd.parsed));

  await selectTool('create_files');
  const cf = await readArgs();
  rec('B22', 'create_files 预填 paths=["test_dir/a.txt","test_dir/b.txt"]（schema default）',
    !cf.err && cf.parsed && Array.isArray(cf.parsed.paths) && cf.parsed.paths[0] === 'test_dir/a.txt',
    cf.err ? cf.err : JSON.stringify(cf.parsed));

  // B21：write_file / edit_file 的路径与内容 demo
  await selectTool('write_file');
  const wf = await readArgs();
  rec('B21', 'write_file 预填 file_path="test_dir/input.txt"、content="Hello, World!"',
    !wf.err && wf.parsed && wf.parsed.file_path === 'test_dir/input.txt'
      && String(wf.parsed.content).indexOf('Hello, World!') === 0,
    wf.err ? wf.err : JSON.stringify(wf.parsed));

  // B15：pdf_merge（数组路径与上下文感知输出扩展名）
  await selectTool('pdf_merge');
  const pm = await readArgs();
  rec('B15', 'pdf_merge 预填 input_paths=["test_dir/input1.pdf","test_dir/input2.pdf"]、output_path="test_dir/pdf_merge/out.pdf"',
    !pm.err && pm.parsed && Array.isArray(pm.parsed.input_paths)
      && pm.parsed.input_paths.length === 2 && pm.parsed.input_paths[0] === 'test_dir/input1.pdf'
      && pm.parsed.output_path === 'test_dir/pdf_merge/out.pdf',
    pm.err ? pm.err : JSON.stringify(pm.parsed));

  await shot(page, 'cap_collapsed_and_defaults', { fullPage: false });
  rec('B12', '无 JS 运行时错误', errors.length === 0, JSON.stringify(errors));

  const failed = results.filter((r) => !r.ok);
  console.log('\nJS_ERRORS=' + JSON.stringify(errors));
  console.log(failed.length === 0
    ? 'CAP_COLLAPSED_DEFAULTS_OK  ' + results.length + ' PASS / 0 FAIL'
    : 'CAP_COLLAPSED_DEFAULTS_FAIL  ' + (results.length - failed.length) + ' PASS / ' + failed.length + ' FAIL：'
        + failed.map((f) => f.id).join(','));
  await browser.close();
  process.exit(failed.length === 0 ? 0 : 1);
})().catch((e) => { console.error('VERIFY_ERR', e); process.exit(1); });
