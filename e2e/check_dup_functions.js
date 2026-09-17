// 静态检查：同一作用域内重复的函数声明。
//
// 为什么需要它：JS 的函数声明会被提升，同名声明【后者静默覆盖前者】——
// 不报错、不警告，只在调用处炸出「不是一个 Node」这类完全无关的异常。
// 2026-09-14 的 debug 弹窗事故正是如此：新写的 collapsibleSection(title, subtitle, bodyEl, opts)
// 被文件里旧有的 collapsibleSection(title, content, expanded) 覆盖，调用方取 .el 得到 undefined
// → appendChild 抛错 → 弹窗显示「加载失败」，看起来像接口问题。（见 docs R-11）
//
// 用法： node e2e/check_dup_functions.js [file...]
//        缺省扫描 src/internal/web/static/*.js
// 退出码：0=无重复 · 1=发现重复 · 2=脚本异常
const fs = require('fs');
const path = require('path');

const STATIC_DIR = path.resolve(__dirname, '../src/internal/web/static');

function collect(targets) {
  const out = [];
  for (const t of targets) {
    const p = path.resolve(t);
    if (fs.existsSync(p) && fs.statSync(p).isDirectory()) {
      fs.readdirSync(p).filter(f => f.endsWith('.js')).forEach(f => out.push(path.join(p, f)));
    } else if (fs.existsSync(p)) {
      out.push(p);
    } else {
      console.error('跳过不存在的路径: ' + t);
    }
  }
  return out;
}

// 去掉注释与字符串字面量，但【保留换行】以维持行号不变。
const blank = (s) => s.replace(/[^\n]/g, ' ');
function strip(src) {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, (m) => blank(m))
    .replace(/(^|[^:\\])\/\/[^\n]*/gm, (m, p) => p + blank(m.slice(p.length)))
    .replace(/'(?:[^'\\\n]|\\.)*'/g, (m) => blank(m))
    .replace(/"(?:[^"\\\n]|\\.)*"/g, (m) => blank(m))
    .replace(/`(?:[^`\\]|\\.)*`/g, (m) => blank(m));
}

function scanFile(file) {
  const src = fs.readFileSync(file, 'utf8');
  const lines = strip(src).split('\n');
  // 用缩进近似作用域：同一缩进的同名 function 声明必然互相覆盖。
  // （对象字面量里的 function close(){} 也会落在同一桶里，属已知误报 —— 见下方输出标注。）
  const buckets = new Map();
  for (let i = 0; i < lines.length; i++) {
    const m = /^(\s*)function\s+([A-Za-z_$][\w$]*)\s*\(/.exec(lines[i]);
    if (!m) continue;
    const key = m[1].length + ':' + m[2];
    if (!buckets.has(key)) buckets.set(key, []);
    buckets.get(key).push(i + 1);
  }
  const raw = src.split('\n');
  const hits = [];
  for (const [key, ls] of buckets) {
    if (ls.length < 2) continue;
    const indent = key.split(':')[0];
    const name = key.split(':')[1];
    // 若同一缩进的同名声明里，存在「被不同对象包裹」的情况则可能误报，此处仅输出证据供人工判读。
    hits.push({ name, indent, lines: ls, snippets: ls.map(n => (raw[n - 1] || '').trim()) });
  }
  return hits;
}

const targets = process.argv.slice(2);
const files = collect(targets.length ? targets : [STATIC_DIR]);
let bad = 0;
for (const f of files) {
  const hits = scanFile(f);
  if (!hits.length) continue;
  for (const h of hits) {
    // 过滤已知良性形态：三处以上、且都是 `function close() { ... }` 这类单行对象方法
    const allSingleLine = h.snippets.every(s => /^function \w+\(\)\s*\{.*\}$/.test(s));
    if (allSingleLine) continue;
    bad++;
    console.log('DUPLICATE  ' + path.relative(process.cwd(), f) + '  function ' + h.name + '()  @ lines ' + h.lines.join(', '));
    h.snippets.forEach(s => console.log('    ' + s));
  }
}
console.log(bad ? ('\n发现 ' + bad + ' 处可疑的重复函数声明') : 'ok: 无重复函数声明');
process.exitCode = bad ? 1 : 0;
