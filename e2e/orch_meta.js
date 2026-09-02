/**
 * 评审员逐轮明细验证编排器。
 * 在单个前台 Node 进程里拉起 fake LLM + mowen 服务，跑 verify_reviewer_meta.js，
 * 退出前 kill 两个子进程。规避 Bash `&` 后台在沙箱里被提前回收导致输出丢失的问题。
 */
const { spawn } = require('child_process');
const fs = require('fs');

const ROOT = __dirname + '/..';
const DB_DIR = 'D:/tmp/mw_meta_' + Date.now();
const PORT = 18131;
const FAKE_PORT = 18095;
const BASE = 'http://127.0.0.1:' + PORT;
const FAKE = 'http://127.0.0.1:' + FAKE_PORT;

fs.mkdirSync(DB_DIR, { recursive: true });

const fake = spawn('node', ['e2e/fake_llm_server.js'], {
  cwd: ROOT, env: { ...process.env, PORT: String(FAKE_PORT), REVIEW_SCRIPT: 'FP' }, stdio: 'ignore',
});
const srv = spawn('mowen-go.exe', ['--rootDir=' + DB_DIR, '--port=' + PORT], {
  cwd: ROOT, env: process.env, stdio: 'ignore',
});

function cleanup() {
  try { fake.kill('SIGKILL'); } catch (e) {}
  try { srv.kill('SIGKILL'); } catch (e) {}
}
process.on('exit', cleanup);
process.on('SIGINT', () => { cleanup(); process.exit(1); });
process.on('uncaughtException', (e) => { console.error('ORCH ERR', e.message); cleanup(); process.exit(2); });

function waitServer() {
  return new Promise((resolve, reject) => {
    const start = Date.now();
    const tick = async () => {
      try {
        const r = await fetch(BASE + '/api/ai/workers');
        if (r.ok) return resolve();
      } catch (e) {}
      if (Date.now() - start > 40000) return reject(new Error('server start timeout'));
      setTimeout(tick, 500);
    };
    tick();
  });
}

(async () => {
  console.log('[orch] 启动 fake LLM(' + FAKE_PORT + ') + mowen(' + PORT + ')...');
  await waitServer();
  console.log('[orch] 服务就绪，开始验证');
  const v = spawn('node', ['e2e/verify_reviewer_meta.js'], {
    cwd: ROOT,
    env: { ...process.env, BASE, FAKE, DB: DB_DIR + '/worker.db', PY: 'F:/Program/anaconda3/python.exe' },
    stdio: 'inherit',
  });
  v.on('exit', (code) => { cleanup(); process.exit(code || 0); });
})().catch((e) => { console.error('[orch] ERR', e.message); cleanup(); process.exit(2); });
