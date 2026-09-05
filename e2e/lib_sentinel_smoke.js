/**
 * 自测：e2e/lib/sentinel.js
 * 覆盖：句柄生命周期、wait 超时不挂死、waitForFileGone、bash 等待片段的真实阻塞/释放。
 */
const { spawn } = require('child_process');
const {
  createSentinel,
  waitForFile,
  waitForFileGone,
  bashWaitCommand,
  powershellWaitCommand,
} = require('./lib/sentinel.js');

let pass = 0;
let fail = 0;
function rec(id, name, ok, detail) {
  console.log((ok ? '  PASS  ' : '  FAIL  ') + id + ' ' + name + (detail ? '\n          → ' + detail : ''));
  ok ? pass++ : fail++;
}

(async () => {
  console.log('=== sentinel.js 自测 ===');

  // S1：创建后哨兵不存在
  const gate = createSentinel({ name: 'selftest' });
  rec('S1', 'createSentinel 创建后哨兵不存在', gate.exists() === false, 'path=' + gate.path);

  // S2：wait 超时返回 false 且不挂死（用 300ms 超时）
  const t0 = Date.now();
  const waited = await gate.wait({ timeoutMs: 300, pollMs: 50 });
  const elapsed = Date.now() - t0;
  rec('S2', 'wait 未释放时超时返回 false 且不挂死',
    waited === false && elapsed >= 250 && elapsed < 3000, '耗时=' + elapsed + 'ms');

  // S3：release 后 exists + wait 立刻为真
  const released = gate.release();
  const waited2 = await gate.wait({ timeoutMs: 2000, pollMs: 30 });
  rec('S3', 'release() 后 wait() 立即为真',
    released === true && gate.exists() === true && waited2 === true);

  // S4：cleanup 后文件消失，且可重复调用不抛
  const cleaned = gate.cleanup();
  const cleanedTwice = gate.cleanup();
  rec('S4', 'cleanup() 删除哨兵且可重复调用',
    cleaned === true && cleanedTwice === true && gate.exists() === false);

  // S5：waitForFileGone
  const g2 = createSentinel({ name: 'gone' });
  g2.release();
  const goneBefore = await waitForFileGone(g2.path, { timeoutMs: 300, pollMs: 30 });
  g2.cleanup();
  const goneAfter = await waitForFileGone(g2.path, { timeoutMs: 2000, pollMs: 30 });
  rec('S5', 'waitForFileGone 正确区分存在/消失',
    goneBefore === false && goneAfter === true);

  // S6：bash 等待片段 —— 真实子进程应先阻塞，release 后才退出
  const g3 = createSentinel({ name: 'bashwait' });
  const cmd = bashWaitCommand(g3.path, 20, 0.1) + '; echo RELEASED';
  let exited = false;
  let stdout = '';
  const child = spawn('bash', ['-c', cmd], { stdio: ['ignore', 'pipe', 'pipe'] });
  child.stdout.on('data', (d) => { stdout += d.toString(); });
  const exitedPromise = new Promise((res) => child.on('exit', () => { exited = true; res(); }));

  await new Promise((r) => setTimeout(r, 600));
  const blockedBeforeRelease = !exited;
  const blockedStdoutEmpty = stdout.trim() === '';

  g3.release(); // 现在才释放
  const startedAt = Date.now();
  await Promise.race([
    exitedPromise,
    new Promise((r) => setTimeout(r, 8000)),
  ]);
  const releaseElapsed = Date.now() - startedAt;

  rec('S6', 'bash 等待片段：释放前阻塞、释放后退出并输出',
    blockedBeforeRelease && blockedStdoutEmpty && exited && stdout.includes('RELEASED'),
    '释放前阻塞=' + blockedBeforeRelease + ' 已退出=' + exited +
      ' stdout=' + JSON.stringify(stdout.trim()) + ' 释放后耗时=' + releaseElapsed + 'ms');
  g3.cleanup();

  // S7：bashWaitCommand 上限保护 —— 永不释放时也要在 max 秒内退出
  const g4 = createSentinel({ name: 'bounded' });
  const boundedCmd = bashWaitCommand(g4.path, 1, 0.1); // 最多等 1 秒
  const bStart = Date.now();
  await new Promise((res) => {
    const c = spawn('bash', ['-c', boundedCmd]);
    c.on('exit', res);
    c.on('error', res);
  });
  const boundedElapsed = Date.now() - bStart;
  rec('S7', 'bashWaitCommand 上限保护：永不释放也会退出',
    boundedElapsed >= 700 && boundedElapsed < 5000, '耗时=' + boundedElapsed + 'ms（上限 1s）');
  g4.cleanup();

  // S8：PowerShell 片段格式正确
  const ps = powershellWaitCommand('C:\\tmp\\gate.txt', 5, 100);
  rec('S8', 'powershellWaitCommand 生成合法片段',
    ps.includes('Test-Path') && ps.includes('Start-Sleep') && ps.includes('C:\\tmp\\gate.txt'),
    ps.slice(0, 70) + '...');

  console.log('\n=== ' + pass + ' PASS / ' + fail + ' FAIL ===');
  process.exit(fail ? 1 : 0);
})().catch((e) => {
  console.error('自测异常: ' + e.message);
  process.exit(1);
});
