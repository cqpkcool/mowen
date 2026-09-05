'use strict';
// cassette 工具库：载入 / 汇总 / 对比 假模型录制的 JSONL 通话磁带。
// 设计对齐 opencode http-recorder（VCR 磁带）+ grok-build trace_replay（golden 对比）。
const fs = require('fs');

// 载入 JSONL 磁带为记录数组；单行解析失败标记为 _parseError，不影响其余行。
function loadCassette(p) {
  if (!p || !fs.existsSync(p)) return [];
  return fs.readFileSync(p, 'utf8')
    .split('\n')
    .filter((l) => l.trim().length)
    .map((l, i) => {
      try { return JSON.parse(l); } catch (e) { return { _parseError: true, line: i }; }
    });
}

// 汇总：总数 / 错误数 / 流式数 / 按 model 分布。
function summarize(records) {
  const byModel = {};
  let errs = 0, sse = 0;
  for (const r of records) {
    const m = r.model || '(n/a)';
    byModel[m] = (byModel[m] || 0) + 1;
    if (r.err) errs++;
    if (r.stream) sse++;
  }
  return { total: records.length, errors: errs, sse, byModel };
}

// 对比两条磁带：按索引逐条比对「model|status|resp 前 80 字」。
// 返回差异数组（空 = 一致）。长度不一致也记为差异。
function diffCassette(a, b) {
  const n = Math.max(a.length, b.length);
  const diffs = [];
  const finger = (r) => (r && r.model ? r.model : '') + '|' + (r && r.status ? r.status : '') + '|' + String((r && r.resp) || '').slice(0, 80);
  for (let i = 0; i < n; i++) {
    const x = a[i], y = b[i];
    if (!x || !y) {
      diffs.push({ i, kind: 'length', a: x ? 'present' : 'missing', b: y ? 'present' : 'missing' });
      continue;
    }
    if (finger(x) !== finger(y)) diffs.push({ i, kind: 'content', a: finger(x), b: finger(y) });
  }
  return diffs;
}

module.exports = { loadCassette, summarize, diffCassette };
