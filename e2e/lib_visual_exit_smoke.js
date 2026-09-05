/**
 * 自测：shot() 的「按退出码决定落盘」机制（B 档核心）。
 * 该机制依赖进程退出码，因此必须在**子进程**里验证，不能在自测进程内测。
 *
 * 期望：
 *   退出码 0        → 待定截图被丢弃（不写盘）
 *   退出码 非 0     → 待定截图落盘（失败证据）
 *   FULL_SHOTS=1    → 即便退出码 0 也落盘
 */
const fs = require('fs');
const path = require('path');
const { spawn } = require('child_process');

const NODE = process.execPath;
const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const ROOT = path.resolve(__dirname, '..');
const VISUAL = path.join(ROOT, 'e2e', 'lib', 'visual.js').replace(/\\/g, '/');
const TMP = path.join(ROOT, 'tmp', 'e2e-shot-exitcode');

let pass = 0;
let fail = 0;
function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  ok ? pass++ : fail++;
}

/** 生成一个会调用 shot() 并以指定退出码退出的子脚本。 */
function childScript(shotsDir, shotName, exitCode) {
  return `
const { chromium } = require('playwright');
const { shot, setVisualOptions } = require('${VISUAL}');
setVisualOptions({ shotsDir: ${JSON.stringify(shotsDir)} });
(async () => {
  const b = await chromium.launch({ executablePath: ${JSON.stringify(CHROME)}, headless: true, args: ['--no-sandbox'] });
  const p = await b.newPage();
  await p.setContent('<h1 style="font:40px sans-serif">exit code test</h1>');
  await shot(p, ${JSON.stringify(shotName)});
  await b.close();
  process.exit(${exitCode});
})().catch((e) => { console.error(e.message); process.exit(9); });
`;
}

function runCase(caseName, exitCode, env) {
  const shotsDir = path.join(TMP, caseName);
  fs.mkdirSync(shotsDir, { recursive: true });
  const scriptPath = path.join(TMP, caseName + '.js');
  fs.writeFileSync(scriptPath, childScript(shotsDir, caseName, exitCode));
  const expectedFile = path.join(shotsDir, caseName + '.png');

  return new Promise((resolve) => {
    const child = spawn(NODE, [scriptPath], {
      env: Object.assign({}, process.env, env || {}),
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let out = '';
    child.stdout.on('data', (d) => { out += d.toString(); });
    child.stderr.on('data', (d) => { out += d.toString(); });
    child.on('exit', (code) => {
      resolve({ code, exists: fs.existsSync(expectedFile), out: out.trim(), expectedFile });
    });
  });
}

(async () => {
  fs.rmSync(TMP, { recursive: true, force: true });
  fs.mkdirSync(TMP, { recursive: true });

  // C1：退出码 0 → 不落盘
  const c1 = await runCase('exit0', 0);
  rec('C1', '退出码 0 → 待定截图被丢弃（不写盘）',
    c1.code === 0 && c1.exists === false,
    'exit=' + c1.code + ' 文件存在=' + c1.exists + (c1.out ? ' out=' + c1.out.slice(0, 80) : ''));

  // C2：退出码 1 → 落盘
  const c2 = await runCase('exit1', 1);
  rec('C2', '退出码非 0 → 待定截图落盘（失败证据）',
    c2.code === 1 && c2.exists === true,
    'exit=' + c2.code + ' 文件存在=' + c2.exists + (c2.out ? ' out=' + c2.out.slice(0, 80) : ''));

  // C3：FULL_SHOTS=1 + 退出码 0 → 也落盘
  const c3 = await runCase('fullshots', 0, { FULL_SHOTS: '1' });
  rec('C3', 'FULL_SHOTS=1 时即便退出码 0 也落盘',
    c3.code === 0 && c3.exists === true,
    'exit=' + c3.code + ' 文件存在=' + c3.exists);

  // C4：落盘的确实是合法 PNG（不是空文件）
  let pngOk = false;
  try {
    const buf = fs.readFileSync(c2.expectedFile);
    pngOk = buf.length > 1000 && buf.subarray(1, 4).toString('ascii') === 'PNG';
  } catch (e) { /* noop */ }
  rec('C4', '落盘文件是合法 PNG', pngOk);

  console.log('\n=== ' + pass + ' PASS / ' + fail + ' FAIL ===');
  process.exit(fail ? 1 : 0);
})().catch((e) => {
  console.error('自测异常: ' + e.message);
  process.exit(1);
});
