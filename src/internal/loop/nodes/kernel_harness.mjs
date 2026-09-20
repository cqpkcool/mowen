import * as vm from 'node:vm';
import * as readline from 'node:readline';
import { inspect } from 'node:util';

// agentloop repl 内核（Node 侧）：JSON-line 协议，一行请求一行响应。
// 请求: {"id":1,"code":"...","timeoutMs":30000}
// 响应: {"id":1,"ok":true,"logs":"...","value":"...","error":null,"durationMs":12}
//
// 一个常驻进程 + 一个持久 vm context：`var/let/const` 声明跨请求存活（REPL 语义），
// 这是 CodeAct「大数据留在运行时变量里、不进上下文」的前提。
//
// 隔离说明（诚实边界）：沙箱里没有 require / process / fetch，够挡误操作，
// 但 vm 模块官方明确「不是安全机制」——真正的强隔离需要容器/gVisor，见 docs §8 工程要点。

const logs = [];
const cap = (...args) => { logs.push(args.map(fmt).join(' ')); };
const fmt = (v) => (typeof v === 'string' ? v : inspect(v, { depth: 3, breakLength: 160 }));

const sandbox = {
  console: { log: cap, info: cap, warn: cap, error: cap, debug: cap, trace: cap },
  print: cap,
  inspect,
};
const ctx = vm.createContext(sandbox);

const respond = (obj) => {
  process.stdout.write(JSON.stringify(obj) + '\n');
};

const withDeadline = (p, ms) =>
  Promise.race([
    p,
    new Promise((_, rej) => setTimeout(() => rej(new Error('kernel-timeout')), ms).unref?.()),
  ]);

readline.createInterface({ input: process.stdin }).on('line', async (line) => {
  line = line.trim();
  if (!line) return;
  let req;
  try {
    req = JSON.parse(line);
  } catch (e) {
    respond({ id: null, ok: false, logs: '', value: null, error: 'bad request: ' + e.message });
    return;
  }
  const started = Date.now();
  const limit = Number(req.timeoutMs) > 0 ? Number(req.timeoutMs) : 30000;
  logs.length = 0;
  let value, error = null;
  try {
    value = new vm.Script(String(req.code ?? ''), { filename: 'repl.js' }).runInContext(ctx, { timeout: limit });
    if (value && typeof value.then === 'function') {
      value = await withDeadline(value, limit); // 顶层 await 表达式：REPL 语义等它落定
    }
  } catch (e) {
    error = (e && e.stack) || String(e);
  }
  respond({
    id: req.id,
    ok: error === null,
    logs: logs.join('\n'),
    value: value === undefined ? null : fmt(value),
    error,
    durationMs: Date.now() - started,
  });
});
