#!/usr/bin/env node
'use strict';
// trace_replay：e2e 通话磁带回放 / 对比 CLI。
// 对齐 grok-build trace_replay.rs（golden JSON 回放）+ opencode recorded-golden（磁带断言）。
//
// 用法：
//   node e2e/lib/trace_replay.js --summary <cassette.jsonl>
//       → 打印按 model 统计 + 逐条交互明细（rid / method / url / status）
//   node e2e/lib/trace_replay.js --diff <a.jsonl> [--golden <b.jsonl>]
//       → 逐条对比帧序与内容；有差异退出码 1，否则 0（可接进回归判定）
//
// 磁带由 e2e/fake_llm_server.js 在 CASSETTE!=0 时自动写入 tmp/cassettes/<name>.jsonl，
// 路径可经 fake 的 GET /__cassette 取得。

const { loadCassette, summarize, diffCassette } = require('./cassette');

const args = process.argv.slice(2);
function arg(name) {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
}

const sub = args[0];
if (sub === '--summary' || sub === '-s') {
  const p = arg('--summary') || arg('-s');
  if (!p) { console.error('usage: trace_replay.js --summary <cassette.jsonl>'); process.exit(2); }
  const recs = loadCassette(p);
  const s = summarize(recs);
  console.log('cassette : ' + p);
  console.log(JSON.stringify(s, null, 2));
  console.log('\n--- 交互明细 ---');
  recs.forEach((r, i) => {
    if (r._parseError) { console.log(`#${i} [parse-error] line=${r.line}`); return; }
    console.log(`#${i} [${r.rid}] ${r.method} ${r.url} model=${r.model || '-'} stream=${!!r.stream} status=${r.status}${r.err ? ' ERR' : ''}`);
  });
  process.exit(0);
} else if (sub === '--diff' || sub === '-d') {
  const a = arg('--diff') || arg('-d');
  if (!a) { console.error('usage: trace_replay.js --diff <a.jsonl> [--golden <b.jsonl>]'); process.exit(2); }
  const b = arg('--golden') || arg('-g');
  const ra = loadCassette(a);
  const rb = b ? loadCassette(b) : [];
  const d = diffCassette(ra, rb);
  console.log('diff : ' + a + (b ? ' vs ' + b : ' (empty golden)'));
  console.log('total A=' + ra.length + ' B=' + rb.length + ' diffs=' + d.length);
  d.slice(0, 50).forEach((x) => console.log('  ' + JSON.stringify(x)));
  process.exit(d.length ? 1 : 0);
} else {
  console.log('e2e 通话回放 / 对比工具');
  console.log('  node e2e/lib/trace_replay.js --summary <cassette.jsonl>');
  console.log('  node e2e/lib/trace_replay.js --diff   <a.jsonl> [--golden <b.jsonl>]');
  process.exit(0);
}
