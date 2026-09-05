/**
 * e2e/lib/sentinel.js — 测试可控的「哨兵文件」等待句柄。
 *
 * 【平移来源】hermes-agent 的 createBackgroundReleaseHandle
 *   (apps/desktop/e2e/mock-server.ts)。它解决的是一个真实且极难查的 flake：
 *
 *   要测「主流程已结束，但后台任务仍在跑」这个状态，就得让后台进程活着。
 *   用固定的 `sleep 5` 会让三个互相独立的时钟赛跑：
 *     (a) sleep 的时长
 *     (b) 主流程耗时（多轮模型往返 + 真实子代理）
 *     (c) 任务完成后自动消失前的停留时间
 *   CI 一慢，(b) 超过 (a)，进程提前退出，断言采样到空状态 → 偶发假红。
 *
 *   哨兵方案：让被测端**阻塞等一个文件出现**，由测试决定何时释放。
 *   于是只剩一个时钟，而且这个时钟握在测试手里。
 *
 * 典型用法：
 *   const { createSentinel } = require('./lib/sentinel');
 *
 *   const gate = createSentinel({ name: 'bg-task' });
 *   // 把 gate.path 交给被测端（例如让假模型返回「等哨兵」的命令）
 *   await startSomethingThatWaitsOn(gate.path);
 *
 *   // 断言「后台仍在跑」——它不可能自己消失
 *   assert(await isBackgroundDotVisible());
 *
 *   gate.release();   // 现在，且仅现在，后台任务才继续并退出
 *   await gate.wait(); // 等被测端确认收到（可选）
 *   gate.cleanup();
 */

const fs = require('fs');
const os = require('os');
const path = require('path');

/**
 * 创建一个哨兵句柄。
 *
 * @param {object} [opts]
 * @param {string} [opts.name]  语义名，便于在 tmp 目录里辨认
 * @param {string} [opts.dir]   哨兵目录（默认 os.tmpdir()/mowen-e2e-sentinels）
 * @returns {{path:string, exists:()=>boolean, release:(content?:string)=>boolean,
 *            cleanup:()=>boolean, wait:(o?:{timeoutMs?:number,pollMs?:number,
 *            throwOnTimeout?:boolean})=>Promise<boolean>}}
 */
function createSentinel(opts) {
  const o = opts || {};
  const dir = o.dir || path.join(os.tmpdir(), 'mowen-e2e-sentinels');
  try {
    fs.mkdirSync(dir, { recursive: true });
  } catch (e) {
    /* 并发创建时忽略 */
  }

  const sentinelPath = path.join(
    dir,
    (o.name || 'sentinel') + '-' + process.pid + '-' + Date.now() + '-' + Math.random().toString(36).slice(2, 8),
  );

  return {
    /** 哨兵文件绝对路径 —— 交给被测端去等。 */
    path: sentinelPath,

    /** 哨兵是否已出现。 */
    exists() {
      return fs.existsSync(sentinelPath);
    },

    /**
     * 释放：创建哨兵文件，被测端看到后即继续。
     * 写失败不抛异常（返回 false），避免掩盖测试真正的断言。
     */
    release(content) {
      try {
        fs.writeFileSync(sentinelPath, content === undefined ? 'release' : content);
        return true;
      } catch (e) {
        return false;
      }
    },

    /** 删除哨兵。可重复调用。 */
    cleanup() {
      try {
        fs.rmSync(sentinelPath, { force: true });
        return true;
      } catch (e) {
        return false;
      }
    },

    /**
     * 等哨兵出现。
     * @param {object} [o2]
     * @param {number} [o2.timeoutMs=30000]   超时
     * @param {number} [o2.pollMs=50]         轮询间隔
     * @param {boolean} [o2.throwOnTimeout]   超时是否抛错（默认返回 false）
     */
    async wait(o2) {
      return waitForFile(sentinelPath, o2);
    },
  };
}

/**
 * 等某个文件出现（不依赖哨兵对象，可单独用）。
 * @param {string} filePath
 * @param {{timeoutMs?:number,pollMs?:number,throwOnTimeout?:boolean}} [opts]
 */
async function waitForFile(filePath, opts) {
  const o = opts || {};
  const timeoutMs = o.timeoutMs === undefined ? 30000 : o.timeoutMs;
  const pollMs = o.pollMs === undefined ? 50 : o.pollMs;
  const deadline = Date.now() + timeoutMs;

  for (;;) {
    if (fs.existsSync(filePath)) return true;
    if (Date.now() >= deadline) {
      if (o.throwOnTimeout) {
        throw new Error('等待文件超时(' + timeoutMs + 'ms): ' + filePath);
      }
      return false;
    }
    await new Promise((r) => setTimeout(r, pollMs));
  }
}

/** 等某个文件消失（用于「任务结束后清理」类断言）。 */
async function waitForFileGone(filePath, opts) {
  const o = opts || {};
  const timeoutMs = o.timeoutMs === undefined ? 30000 : o.timeoutMs;
  const pollMs = o.pollMs === undefined ? 50 : o.pollMs;
  const deadline = Date.now() + timeoutMs;

  for (;;) {
    if (!fs.existsSync(filePath)) return true;
    if (Date.now() >= deadline) {
      if (o.throwOnTimeout) {
        throw new Error('等待文件消失超时(' + timeoutMs + 'ms): ' + filePath);
      }
      return false;
    }
    await new Promise((r) => setTimeout(r, pollMs));
  }
}

/**
 * 生成一段 **bash** 等待片段：轮询直到哨兵出现（或达到上限后自行退出）。
 *
 * 给上限是刻意的：万一测试忘了释放/中途崩溃，进程仍会退出，
 * 不会把 worker 一直挂到套件超时。
 *
 * @param {string} sentinelPath 哨兵绝对路径
 * @param {number} [maxSeconds=60]  最长等待秒数
 * @param {number} [pollSeconds=0.1] 轮询间隔秒数
 * @returns {string} 可直接拼进 `sh -c "..."` 的 shell 片段
 */
function bashWaitCommand(sentinelPath, maxSeconds, pollSeconds) {
  const max = maxSeconds === undefined ? 60 : maxSeconds;
  const poll = pollSeconds === undefined ? 0.1 : pollSeconds;
  // 用 JSON.stringify 产生带双引号的字面量：Windows 路径里的反斜杠在 bash 双引号内
  // 仍会被当作转义符，所以先把 \ 统一成正斜杠（bash 认），再引号包裹。
  const safePath = String(sentinelPath).replace(/\\/g, '/');
  const ticks = Math.max(1, Math.ceil(max / poll));
  return (
    'i=0; while [ $i -lt ' + ticks + ' ]; do ' +
    '[ -e "' + safePath + '" ] && break; ' +
    'sleep ' + poll + '; i=$((i+1)); done'
  );
}

/**
 * 生成一段 **Windows cmd/PowerShell** 等待片段（mowen-go 的 e2e 跑在 Windows，
 * 若被测端走的是 cmd 而不是 Git Bash，用这个）。
 */
function powershellWaitCommand(sentinelPath, maxSeconds, pollMs) {
  const max = maxSeconds === undefined ? 60 : maxSeconds;
  const poll = pollMs === undefined ? 100 : pollMs;
  const safePath = String(sentinelPath).replace(/'/g, "''");
  const ticks = Math.max(1, Math.ceil((max * 1000) / poll));
  return (
    '$i=0; while ($i -lt ' + ticks + ') { ' +
    "if (Test-Path -LiteralPath '" + safePath + "') { break }; " +
    'Start-Sleep -Milliseconds ' + poll + '; $i++ }'
  );
}

module.exports = {
  createSentinel,
  waitForFile,
  waitForFileGone,
  bashWaitCommand,
  powershellWaitCommand,
};
