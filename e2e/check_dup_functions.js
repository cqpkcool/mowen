// 静态检查：同一作用域内重复的函数声明。
//
// 为什么需要它：JS 的函数声明会被提升，同名声明【后者静默覆盖前者】——
// 不报错、不警告，只在调用处炸出「不是一个 Node」这类完全无关的异常。
// 2026-09-14 的 debug 弹窗事故正是如此：新写的 collapsibleSection(title, subtitle, bodyEl, opts)
// 被文件里旧有的 collapsibleSection(title, content, expanded) 覆盖，调用方取 .el 得到 undefined
// → appendChild 抛错 → 弹窗显示「加载失败」，看起来像接口问题。（见 docs R-11）
//
// 用法： node e2e/check_dup_functions.js [file|dir...]
//        缺省扫描 src/internal/web/static 下的全部交付单元（含 split/ 分片的拼接视图）
// 退出码：0=无重复 · 1=发现重复 · 2=脚本异常
const fs = require('fs');
const path = require('path');

const STATIC_DIR = path.resolve(__dirname, '../src/internal/web/static');

// 一个「交付单元」= 浏览器实际拿到的一个脚本作用域。
// 2026-09-22 前端改成 static/split/<目标>/NN-* 分片、由 webstatic.Read 按文件名字典序拼接下发，
// 于是同名声明可以横跨两个分片互相覆盖 —— 所以必须以【拼接后的整体】为单位扫描，
// 只看目录里的单个分片会漏掉这类覆盖（也是本脚本在拆分后一度只剩 trace.js 可扫的原因）。
function collect(targets) {
  const out = [];
  for (const t of targets) {
    const p = path.resolve(t);
    if (!fs.existsSync(p)) {
      console.error('跳过不存在的路径: ' + t);
      continue;
    }
    if (!fs.statSync(p).isDirectory()) {
      out.push({ label: p, parts: [p] });
      continue;
    }
    const splitRoot = path.join(p, 'split');
    if (fs.existsSync(splitRoot)) {
      for (const target of fs.readdirSync(splitRoot).sort()) {
        if (!target.endsWith('.js')) continue; // 只关心 JS 作用域：style.css / index.html 的分片里没有函数声明
        const dir = path.join(splitRoot, target);
        if (!fs.statSync(dir).isDirectory()) continue;
        const parts = fs.readdirSync(dir).filter(f => !f.endsWith('.map')).sort()
          .map(f => path.join(dir, f));
        if (parts.length) out.push({ label: path.join(p, target) + ' (拼接自 ' + parts.length + ' 片)', parts });
      }
    }
    for (const f of fs.readdirSync(p).filter(f => f.endsWith('.js'))) {
      out.push({ label: path.join(p, f), parts: [path.join(p, f)] });
    }
  }
  return out;
}

// 把分片按交付顺序接成一个字符串，并记录每一行来自哪个分片（报行号时要能定位回去）。
function joinUnit(unit) {
  const lines = [];
  const origin = [];
  for (const p of unit.parts) {
    for (const l of fs.readFileSync(p, 'utf8').split('\n')) {
      lines.push(l);
      origin.push(p);
    }
  }
  return { src: lines.join('\n'), origin };
}

// 去掉注释、字符串与正则字面量的内容，但【保留换行与列数】以维持行号/缩进不变。
//
// 为什么不是几条正则依次替换（旧实现如此）：顺序替换会互相污染 ——
// 行注释规则先跑，于是字符串里的 `//`（`'https://…'`、`joinUrl` 的 `'a//b'`）被当成注释抹掉，
// 留下一个【未闭合的引号】；随后的引号规则再从那儿一路吞到下一个引号，把中间的真实代码整段变成空白。
// app.js 实测有 95/480 个顶层 function 声明落在这类盲区内 —— 也就是说 2026-09-14 起这条守卫
// 对它们零设防，恰好是「同名覆盖」最贵的那批函数（openWorkerModal / saveWorker / renderSessions …）。
// 单遍扫描按状态机走，注释里的引号、字符串里的斜杠、正则字面量里的 `\/\/` 都各自有归属，不会互相造洞。
const REGEX_OK_AFTER = '(,=:[!&|?{};+-*%~^<>';
const REGEX_KEYWORD = /(?:^|[^\w$])(return|typeof|instanceof|in|of|new|delete|void|case|do|else|yield)$/;

function strip(src) {
  let out = '';
  let i = 0;
  const n = src.length;
  let prevSig = '';      // 上一个非空白记号
  while (i < n) {
    const c = src[i];
    const d = src[i + 1];
    if (c === '/' && d === '/') {                     // 行注释
      while (i < n && src[i] !== '\n') { out += ' '; i++; }
      continue;
    }
    if (c === '/' && d === '*') {                     // 块注释
      while (i < n && !(src[i] === '*' && src[i + 1] === '/')) { out += src[i] === '\n' ? '\n' : ' '; i++; }
      out += '  '; i += 2;
      continue;
    }
    if (c === '"' || c === "'" || c === '`') {        // 字符串 / 模板
      out += ' '; i++;
      while (i < n) {
        if (src[i] === '\\') { out += '  '; i += 2; continue; }
        if (src[i] === c) { out += ' '; i++; break; }
        out += src[i] === '\n' ? '\n' : ' '; i++;
      }
      prevSig = ')'; // 字符串整体相当于一个值
      continue;
    }
    if (c === '/' && (prevSig === '' || REGEX_OK_AFTER.indexOf(prevSig) >= 0 || REGEX_KEYWORD.test(out.replace(/\s+$/, '')))) {
      // 正则字面量：吃到匹配的 `/`，字符类 [ ] 内的 `/` 不算结束；行尾还没闭合就退回按除号处理
      let j = i + 1;
      let inClass = false;
      let closed = false;
      while (j < n && src[j] !== '\n') {
        if (src[j] === '\\') { j += 2; continue; }
        if (src[j] === '[') inClass = true;
        else if (src[j] === ']') inClass = false;
        else if (src[j] === '/' && !inClass) { closed = true; break; }
        j++;
      }
      if (closed) {
        for (let k = i; k <= j; k++) out += ' ';
        i = j + 1;
        while (i < n && /[a-z]/.test(src[i])) { out += ' '; i++; } //  flags
        prevSig = ')';
        continue;
      }
    }
    out += c;
    if (!/\s/.test(c)) prevSig = c;
    i++;
  }
  return out;
}

function scanUnit(unit) {
  const { src, origin } = joinUnit(unit);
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
    hits.push({
      name, indent, lines: ls,
      snippets: ls.map(n => path.basename(origin[n - 1] || '') + ':' + n + '  ' + (raw[n - 1] || '').trim()),
      crossFragment: new Set(ls.map(n => origin[n - 1])).size > 1,
    });
  }
  return hits;
}

// 允许被 require（run_harness_selfcheck.sh 的 --selftest 模式要在合成语料上自证真有牙齿）。
module.exports = { strip, collect, joinUnit, scanUnit, STATIC_DIR };

// ── --selftest：用合成语料自证本脚本【能证伪】。
// 为什么必须有：2026-09-22 复盘时发现，本脚本对 app.js 里 95/480 个顶层 function 声明是看不见的
// （旧的 strip 用顺序正则：字符串里的 `//` 被当注释抹掉 → 留下未闭合引号 → 引号规则把后面真代码整段吞白）。
// 一条静默失明的守卫比没有守卫更糟 —— 它让所有人以为 R-6 被守着。所以牙齿要常驻断言，不能靠人肉复查。
function selftest() {
  const os = require('os');
  const fails = [];
  const ok = (name, pass, detail) => {
    console.log((pass ? '  PASS  ' : '  FAIL  ') + name + (detail ? '  :: ' + detail : ''));
    if (!pass) fails.push(name);
  };
  // 声明在噪声之后仍要被看见（返回该声明在 strip 后是否存在）
  const visible = (noise, name) => {
    const s = strip(noise + '\n  function ' + name + '(a) {\n    return 1;\n  }\n');
    return new RegExp('^\\s*function\\s+' + name + '\\b', 'm').test(s);
  };
  ok('R-6 自证：字符串里的 `//` 之后声明不得被吞', visible("var probeUrl = 'https://api.example.com/v1';", 'probeAfterUrl'),
    '这是旧实现真实失明的形态');
  ok('R-6 自证：行注释里的撇号不得开启字符串', visible("// don't touch this", 'probeAfterApostrophe'));
  ok('R-6 自证：正则字面量里的引号不得开启字符串', visible('var re = /[\'"]/;', 'probeAfterRegexQuote'));
  ok('R-6 自证：含转义斜杠的正则不得吞掉后文', visible("var h = u.replace(/https?:\\\\//, '');", 'probeAfterEscapedSlash'));
  ok('R-6 自证：块注释里的撇号不得开启字符串', visible("/* it's fine */", 'probeAfterBlock'));
  ok('R-6 自证：除号不得被当成正则起点', visible('var w = total / count / 2;', 'probeAfterDivision'));
  // 反向：字符串【内部】的 function 字样不算声明（否则整条规则会因误报被关掉）
  const fake = scanUnit({ label: 'x', parts: [writeFixture()] });
  ok('R-6 自证：字符串内部的 `function` 不算声明（不得误报）',
    !fake.some(h => h.name === 'probeInsideString'), JSON.stringify(fake.map(h => h.name)));
  // 跨分片同名必须报
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'dupself-'));
  fs.writeFileSync(path.join(dir, '01-a.js'), '  function probeDup(a) {\n    return 1;\n  }\n');
  fs.writeFileSync(path.join(dir, '02-b.js'), '  function probeDup(a) {\n    return 2;\n  }\n');
  const hits = scanUnit({ label: path.join(dir, 'probe.js'), parts: fs.readdirSync(dir).sort().map(f => path.join(dir, f)) });
  ok('R-6 自证：跨分片同名声明必须报，并标注跨分片',
    hits.length === 1 && hits[0].name === 'probeDup' && hits[0].crossFragment === true, JSON.stringify(hits[0] || null));
  // ── 语料级不变量：真实交付单元里【一个 function 声明都不许被抹成空白】。
  // 合成夹具证不了这一条（旧实现能过全部单行夹具，却在真实 app.js 上吞掉 95/480 个声明），
  // 所以必须拿真语料当反例的靶子 —— 这也是本脚本对 split/ 分片的覆盖率证明：单元数为 0 就是自己在空跑。
  const units = collect([STATIC_DIR]).filter(u => u.label.indexOf('.js') >= 0);
  let vis = 0, blind = 0;
  const blindSample = [];
  for (const u of units) {
    const r = joinUnit(u).src.split('\n');
    const s = strip(r.join('\n')).split('\n');
    for (let k = 0; k < r.length; k++) {
      const m = /^\s*function\s+([A-Za-z_$][\w$]*)/.exec(r[k]);
      if (!m) continue;
      if (/function\s+[A-Za-z_$]/.test(s[k])) vis++;
      else { blind++; if (blindSample.length < 5) blindSample.push(m[1]); }
    }
  }
  ok('R-6 自证：真实语料确实被读到（交付单元 > 0）', units.length > 0, units.length + ' 个单元');
  ok('R-6 自证：真实语料里 0 个 function 声明被抹成空白', blind === 0,
    '可见 ' + vis + ' · 被吞 ' + blind + (blindSample.length ? ' · 样本 ' + blindSample.join(',') : ''));
  console.log(fails.length ? '\nSELFTEST FAIL: ' + fails.length + ' 项' : '\nSELFTEST OK');
  return fails.length ? 1 : 0;
}

// 一个只含「字符串里写着 function」的临时夹具（用于误报反向断言）
function writeFixture() {
  const os = require('os');
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'dupself-neg-'));
  const p = path.join(dir, '01-a.js');
  fs.writeFileSync(p, "  var probeTpl = 'function probeInsideString(){}';\n  function probeReal(a) {\n    return 1;\n  }\n");
  return p;
}

if (require.main === module) {
  if (process.argv.slice(2).includes('--selftest')) {
    process.exitCode = selftest();
  } else {
    const targets = process.argv.filter(a => a !== process.argv[0] && a !== process.argv[1]);
    const units = collect(targets.length ? targets : [STATIC_DIR]);
    if (!units.length) {
      console.error('没有可扫描的交付单元（检查 ' + STATIC_DIR + '）');
      process.exitCode = 2;
    } else {
      let bad = 0;
      for (const u of units) {
        for (const h of scanUnit(u)) {
          // 过滤已知良性形态：三处以上、且都是 `function close() { ... }` 这类单行对象方法
          const allSingleLine = h.snippets.every(s => /^\S+:\d+\s+function \w+\(\)\s*\{.*\}$/.test(s));
          if (allSingleLine) continue;
          bad++;
          console.log('DUPLICATE  ' + path.relative(process.cwd(), u.label) + '  function ' + h.name +
            '()  @ ' + h.lines.join(', ') + (h.crossFragment ? '  【跨分片覆盖】' : ''));
          h.snippets.forEach(s => console.log('    ' + s));
        }
      }
      console.log(bad ? ('\n发现 ' + bad + ' 处可疑的重复函数声明') : 'ok: 无重复函数声明（' + units.length + ' 个交付单元）');
      process.exitCode = bad ? 1 : 0;
    }
  }
}

