/**
 * 全量 e2e 编排器：一次性拉起两个假模型端点 + 真实服务，跑完
 * run_review_e2e.js（场景 1~5，含新增的「评审员逐轮明细」场景 5），
 * 结束后清理所有子进程。
 *
 * 设计要点（规避沙箱后台进程被回收丢输出）：
 *   - 单 Node 进程 spawn 三个长驻子进程（fake1/fake2/service），前台等待 e2e 子进程结束；
 *   - 用时间戳临时库，避免 safe-delete 拦截 fs.rmSync；
 *   - 所有子进程在 exit('SIGINT')/exit 时统一 kill，不留孤儿。
 *
 * 用法：
 *   node e2e/orch_full_e2e.js           跑全部场景
 *   node e2e/orch_full_e2e.js --json    额外输出结构化结果
 */
const { spawn } = require('child_process');
const fs = require('fs');

const ROOT = process.cwd();
const STAMP = Date.now();
const ROOTDIR = 'D:/tmp/mw_e2e_' + STAMP;
const DB = ROOTDIR + '/worker.db';
const PORT = 18100;
const FAKE1 = 18091;
const FAKE2 = 18092;

fs.mkdirSync(ROOTDIR, { recursive: true });

const children = [];
function spawnProc(cmd, args, env, name) {
  const p = spawn(cmd, args, { env: { ...process.env, ...env }, stdio: ['ignore', 'pipe', 'pipe'] });
  p.stdout.on('data', (d) => process.stdout.write('[' + name + '] ' + d));
  p.stderr.on('data', (d) => process.stderr.write('[' + name + '] ' + d));
  p.on('exit', (code, sig) => { if (code !== 0 && sig !== 'SIGKILL') console.error('[' + name + '] exited code=' + code + ' sig=' + sig); });
  children.push(p);
  return p;
}

const node = process.execPath;
const fake1 = spawnProc(node, ['e2e/fake_llm_server.js'], { PORT: String(FAKE1), REVIEW_SCRIPT: 'FP' }, 'fake1');
const fake2 = spawnProc(node, ['e2e/fake_llm_server.js'], { PORT: String(FAKE2), REVIEW_SCRIPT: 'FF' }, 'fake2');
const srv = spawnProc('./mowen-go.exe', ['--rootDir=' + ROOTDIR, '--port=' + PORT], {}, 'srv');

function killAll() {
  children.forEach((c) => { try { c.kill('SIGKILL'); } catch (e) { /* noop */ } });
}
process.on('exit', killAll);
process.on('SIGINT', () => { killAll(); process.exit(1); });

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function waitReady() {
  for (let i = 0; i < 60; i++) {
    try {
      const r = await fetch('http://127.0.0.1:' + PORT + '/api/ai/workers');
      if (r.ok) return true;
    } catch (e) { /* not ready */ }
    await sleep(1000);
  }
  return false;
}

(async () => {
  const ok = await waitReady();
  if (!ok) {
    console.error('[orch] 服务未在 60s 内就绪，放弃');
    killAll();
    process.exit(2);
  }
  console.log('[orch] 服务就绪，开始跑 run_review_e2e.js（场景 1~5）');
  const e2e = spawnProc(
    node,
    ['e2e/run_review_e2e.js'].concat(process.argv.slice(2)),
    {
      BASE: 'http://127.0.0.1:' + PORT,
      FAKE: 'http://127.0.0.1:' + FAKE1,
      FAKE2: 'http://127.0.0.1:' + FAKE2,
      DB,
    },
    'e2e'
  );
  e2e.on('exit', (code) => {
    console.log('\n[e2e] exit code = ' + code);
    killAll();
    process.exit(code || 0);
  });
})();
