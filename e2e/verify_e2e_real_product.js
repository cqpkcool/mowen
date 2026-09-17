'use strict';
// verify_e2e_real_product.js —— 用「真实前端产物」跑通 e2erun 脚本化验证管道。
//
// 背景：e2erun 包（Go）驱动真实 Chrome 执行模型写出的 spec，判据是执行结果而非模型自述。
// 既有单测 TestRunSpec_PassingDataURLSpec 只用 data:URL 验证管道；本脚本补上「真实文件产物」
// 这一环：自己写一个仿真产出 HTML（模拟上游节点的页面产物），起静态服务拿到 baseURL，
// 再跑两份 spec（一份全过、一份故意失败），校验 runner 的输出能正确区分 pass / fail。
//
// 运行：node e2e/verify_e2e_real_product.js
// 依赖：本机需有 Chrome（系统安装即可）与 playwright-core（托管 node 的 node_modules 已自带）；
//       浏览器缺失时脚本直接以非零码退出并给出原因（与 E2E 节点「环境闸门 skipped」一致）。
//
// 这等价于把 e2e_test.go 里「LLM 写 spec」这一步用确定性脚本替代，端到端验证
// e2erun.RunSpec 对真实页面产物的执行能力（ServeDir 起服务 → runner 跑断言 → 结构化结果）。

const fs = require('fs');
const os = require('os');
const path = require('path');
const http = require('http');
const { spawn } = require('child_process');

const REPO = path.resolve(__dirname, '..');
const RUNNER = path.join(REPO, 'src', 'internal', 'loop', 'e2erun', 'resources', 'mowen_e2e_runner.js');

function fail(msg) { console.error('[FAIL] ' + msg); process.exit(1); }
if (!fs.existsSync(RUNNER)) fail('找不到内嵌 runner：' + RUNNER);

(async () => {
  // ── 1. 仿真「上游节点产出的真实前端页面」（自包含，无需外部资源即可加载）。
  const productDir = fs.mkdtempSync(path.join(os.tmpdir(), 'mowen-e2e-real-'));
  const html = `<!doctype html><html lang="zh"><head><meta charset="utf-8">
<title>登录页</title><style>
 body{font-family:system-ui;margin:0;background:#f3f4f6}
 .card{width:320px;margin:80px auto;padding:28px;background:#fff;border-radius:12px;box-shadow:0 6px 24px rgba(0,0,0,.1)}
 h1{font-size:20px;margin:0 0 16px}
 input{width:100%;padding:10px;box-sizing:border-box;border:1px solid #cbd5e1;border-radius:8px;margin-bottom:12px}
 button{width:100%;padding:10px;border:0;border-radius:8px;background:#2563eb;color:#fff;cursor:pointer}
 button:hover{background:#1d4ed8}
</style></head><body><div class="card">
 <h1 id="title">欢迎登录</h1>
 <input id="user" placeholder="用户名" />
 <input id="pass" type="password" placeholder="密码" />
 <button id="submit">登录</button>
 <p id="msg" style="color:#059669;min-height:18px"></p>
</div>
<script>
 document.getElementById('submit').addEventListener('click', function(){
   var u=document.getElementById('user').value, p=document.getElementById('pass').value;
   document.getElementById('msg').textContent = (u&&p) ? ('登录成功：'+u) : '请输入用户名和密码';
 });
</script></body></html>`;
  fs.writeFileSync(path.join(productDir, 'index.html'), html, 'utf8');

  // ── 2. 起静态服务（与 e2erun.ServeDir 同语义），拿到 baseURL。
  const server = http.createServer((req, res) => {
    let rel = decodeURIComponent(req.url.split('?')[0]);
    if (rel === '/favicon.ico') { res.writeHead(204); res.end(); return; }
    if (rel === '/') rel = '/index.html';
    const fp = path.join(productDir, rel);
    if (!fp.startsWith(productDir) || !fs.existsSync(fp) || fs.statSync(fp).isDirectory()) {
      res.writeHead(404); res.end('not found'); return;
    }
    const ext = path.extname(fp);
    const ct = ext === '.html' ? 'text/html' : ext === '.js' ? 'text/javascript' : 'application/octet-stream';
    res.writeHead(200, { 'Content-Type': ct });
    res.end(fs.readFileSync(fp));
  });
  const baseURL = await new Promise((resolve, reject) => {
    server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}/`));
    server.on('error', reject);
  });
  console.log('[info] 静态服务已起：' + baseURL + '  (产物目录 ' + productDir + ')');

  // ── 3. 写 spec（模拟模型对真实产物写出的确定性测试脚本）。
  const passSpec = path.join(productDir, 'e2e.pass.spec.js');
  fs.writeFileSync(passSpec, `
module.exports = async function ({ page, baseURL, assert, goto }) {
  await goto(baseURL + 'index.html');
  const title = await page.title();
  assert('页面标题正确', title === '登录页', 'title=' + title);
  const h1 = await page.$eval('#title', e => e.textContent.trim());
  assert('主标题文案正确', h1 === '欢迎登录', 'h1=' + h1);
  await page.fill('#user', 'alice');
  await page.fill('#pass', 'secret');
  await page.click('#submit');
  const msg = await page.$eval('#msg', e => e.textContent.trim());
  assert('登录交互生效', msg === '登录成功：alice', 'msg=' + msg);
};
`);
  const failSpec = path.join(productDir, 'e2e.fail.spec.js');
  fs.writeFileSync(failSpec, `
module.exports = async function ({ page, baseURL, assert, goto }) {
  await goto(baseURL + 'index.html');
  const title = await page.title();
  assert('页面标题应为「首页」(故意写错以验证失败捕获)', title === '首页', 'title=' + title);
};
`);

  // ── 4. 跑 runner（NODE_PATH 指向托管 node_modules，使 require('playwright-core') 可解析）。
  // 注意：必须用异步 spawn 并 await，绝不能用 spawnSync —— spawnSync 会阻塞父进程事件循环，
  // 导致同进程的静态服务无法响应 Chrome 的请求（与 Go 侧 e2erun.ServeDir 靠 goroutine 持续服务不同）。
  function runSpec(specPath) {
    return new Promise((resolve) => {
      const out = specPath + '.result.json';
      const pwMod = path.join(os.homedir(), '.workbuddy', 'binaries', 'node', 'workspace', 'node_modules');
      const env = Object.assign({}, process.env);
      if (fs.existsSync(path.join(pwMod, 'playwright-core'))) {
        env.NODE_PATH = (env.NODE_PATH ? env.NODE_PATH + path.delimiter : '') + pwMod;
      }
      const child = spawn(process.execPath, [
        RUNNER, '--spec', specPath, '--base-url', baseURL, '--out', out, '--timeout', '60000'
      ], { env, encoding: 'utf8' });
      child.on('error', () => resolve(null));
      child.on('close', () => {
        try { resolve(JSON.parse(fs.readFileSync(out, 'utf8'))); } catch (e) { resolve(null); }
      });
    });
  }

  let allOK = true;
  function check(name, res) {
    if (!res) { console.error('[FAIL] ' + name + '：runner 无结构化输出'); allOK = false; return; }
    if (!res.ok) { console.error(`[FAIL] ${name}：runner 自身出错 -> ${res.error}`); allOK = false; return; }
    console.log(`[info] ${name}：passed=${res.passed} failed=${res.failed} total=${res.total} consoleErrors=${res.consoleErrors.length} pageErrors=${res.pageErrors.length}`);
    for (const f of (res.failures || [])) {
      console.error(`        - ${f.name}: ${f.error}${f.stack ? '\n          ' + f.stack.split('\n').slice(0, 4).join('\n          ') : ''}`);
    }
    if (res.consoleErrors.length) console.error('        consoleErrors: ' + res.consoleErrors.join(' | '));
  }

  const rPass = await runSpec(passSpec);
  check('pass-spec(真实页面全过)', rPass);
  if (rPass && rPass.ok && (rPass.failed !== 0 || rPass.passed < 1)) {
    console.error('[FAIL] pass-spec 应全部通过，却 failed=' + rPass.failed); allOK = false;
  }

  const rFail = await runSpec(failSpec);
  check('fail-spec(故意失败)', rFail);
  if (rFail && rFail.ok && rFail.failed === 0) {
    console.error('[FAIL] fail-spec 应捕获到断言失败，却 reported failed=0（管道在误报通过！）'); allOK = false;
  }
  if (rFail && !rFail.ok) {
    console.error('[FAIL] fail-spec：runner 自身出错而非测试失败 -> ' + rFail.error); allOK = false;
  }

  // ── 5. 清理
  try { server.close(); } catch (e) {}
  try { fs.rmSync(productDir, { recursive: true, force: true }); } catch (e) {}

  if (allOK) {
    console.log('\n[PASS] 真实前端产物 e2e 验证通过：runner 对真实页面产物的 pass/fail 判定均正确。');
    process.exit(0);
  } else {
    console.error('\n[FAIL] 真实前端产物 e2e 验证未通过。');
    process.exit(1);
  }
})().catch(e => { console.error('[ERROR] ' + (e && e.stack ? e.stack : e)); process.exit(2); });
