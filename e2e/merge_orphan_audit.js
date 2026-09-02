// 合并残留静态审计：孤儿函数 / 悬空 DOM id / 1:N 时代残留
// 用法: node build_tmp/audit_orphans.js
const fs = require('fs');
const path = require('path');

const ROOT = path.resolve(__dirname, '..');
const appJs = fs.readFileSync(path.join(ROOT, 'src/internal/web/static/app.js'), 'utf8');
const indexHtml = fs.readFileSync(path.join(ROOT, 'src/internal/web/static/index.html'), 'utf8');
const styleCss = fs.readFileSync(path.join(ROOT, 'src/internal/web/static/style.css'), 'utf8');

// ---------- 1. 孤儿函数：定义了但全库零调用点 ----------
// 收集所有函数定义名（function NAME / var NAME = function / NAME = function）
const defs = new Set();
for (const m of appJs.matchAll(/^\s*function\s+([A-Za-z_$][\w$]*)\s*\(/gm)) defs.add(m[1]);
for (const m of appJs.matchAll(/(?:^|\n)\s*(?:var|let|const)\s+([A-Za-z_$][\w$]*)\s*=\s*function\b/g)) defs.add(m[1]);

// 去掉定义行本身，统计标识符出现次数
const bodyWithoutDefs = appJs
  .replace(/^\s*function\s+[A-Za-z_$][\w$]*\s*\(/gm, 'function (')
  .replace(/(?:^|\n)\s*(?:var|let|const)\s+[A-Za-z_$][\w$]*\s*=\s*function\b/g, '\nvar = function');

const orphans = [];
for (const name of defs) {
  // 注意：纯符号函数名（如 $ / $$）不能用 \b 边界 —— \b 要求一侧是单词字符，
  // 而 `$(` 两侧都不是单词字符，\b\$\b 恒不成立，会把有 662 处调用的核心工具函数
  // 误报成"零调用点孤儿"。对这类名字改用「名字 + 可选空白 + (」的调用形态匹配。
  const isSymbolic = /^\$+$/.test(name);
  const pattern = isSymbolic
    ? name.replace(/\$/g, '\\$') + '\\s*\\('
    : '\\b' + name.replace(/\$/g, '\\$') + '\\b';
  const re = new RegExp(pattern, 'g');
  const inApp = (bodyWithoutDefs.match(re) || []).length;
  const inHtml = (indexHtml.match(re) || []).length;
  if (inApp === 0 && inHtml === 0) {
    const line = appJs.split('\n').findIndex(l =>
      new RegExp('function\\s+' + name.replace(/\$/g, '\\$') + '\\s*\\(').test(l) ||
      new RegExp('(var|let|const)\\s+' + name.replace(/\$/g, '\\$') + '\\s*=\\s*function').test(l));
    orphans.push({ name, line: line + 1 });
  }
}
orphans.sort((a, b) => a.line - b.line);

// ---------- 2. index.html 里的 id 是否被引用（悬空 DOM：渲染了但没人用/没人绑） ----------
const htmlIds = [...indexHtml.matchAll(/\bid="([^"]+)"/g)].map(m => m[1]);
// 「JS 里用到了这个 id」的判定要覆盖四种写法，只认 '#id' 会大量误报：
//   a) 选择器形式   $('#abc') / '#abc'
//   b) 无 # 取值    document.getElementById('abc')
//   c) 函数实参      renderCapList('gToolsList', ...)  —— id 作为字符串传入
//   d) 拼接         $('#cap_' + key + '_enabled')     —— key ∈ tools/skills/mcp
// 另加 id 相等比较（c.id === 'abc'）。
// 原则：宁可漏报（留着无害的死 id），不可误报（那会删掉还在用的活 DOM）。
const idEsc = s => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const CAP_KEYS = ['tools', 'skills', 'mcp'];
const concatSelectors = [];
for (const m of appJs.matchAll(/['"]#([A-Za-z_][\w-]*)['"]\s*\+\s*\w+\s*\+\s*['"]([\w-]*)['"]/g)) {
  concatSelectors.push([m[1], m[2]]);
}
const concatSelIds = new Set();
for (const [pre, suf] of concatSelectors) for (const k of CAP_KEYS) concatSelIds.add(pre + k + suf);

function jsUsesId(id) {
  if (new RegExp("['\"]#" + idEsc(id) + "['\"]").test(appJs)) return true;
  if (new RegExp("getElementById\\(\\s*['\"]" + idEsc(id) + "['\"]\\s*\\)").test(appJs)) return true;
  if (new RegExp("(?:\\.id|\\bid)\\s*===?\\s*['\"]" + idEsc(id) + "['\"]").test(appJs)) return true;
  if (concatSelIds.has(id)) return true;
  // 兜底宽松匹配：id 作为带引号字面量出现在 JS 任意位置（函数实参、配置表、映射键等）
  return new RegExp("['\"]" + idEsc(id) + "['\"]").test(appJs);
}

const danglingIds = [];
for (const id of new Set(htmlIds)) {
  const usedInJs = jsUsesId(id);
  const usedInCss = new RegExp('#' + idEsc(id) + '\\b').test(styleCss);
  const usedInHtml = (indexHtml.match(new RegExp('(?:for|aria-labelledby|aria-controls|data-target)="' + idEsc(id) + '"', 'g')) || []).length > 0;
  if (!usedInJs && !usedInCss && !usedInHtml) danglingIds.push(id);
}

// ---------- 3. app.js 取了但 index.html/动态 HTML 里没有的 id（会拿到 null） ----------
const staticIds = new Set(htmlIds);
// 动态 id：以下三类都算「运行时确实存在」，否则会把正常代码报成拿不到 null：
//   a) 字面量 id="xxx"
//   b) 字符串拼接 id="' + prefix + 'ToolsList'"  → 把拼接出的后缀与已知前缀组合展开
//   c) 运行时赋值 modal.id = 'xxx'
const dynIds = new Set();
for (const m of appJs.matchAll(/id=\\?["']([a-zA-Z][\w-]*)["']/g)) dynIds.add(m[1]);
for (const m of appJs.matchAll(/id="\s*\+\s*['"]([a-zA-Z][\w-]*)['"]/g)) dynIds.add(m[1]);
for (const m of appJs.matchAll(/\.id\s*=\s*['"]([a-zA-Z][\w-]*)['"]/g)) dynIds.add(m[1]);
// (b) 拼接形态：形如 prefix + '_tools_enabled' / prefix + 'ToolsList'，
//     prefix 的取值从调用点实参收集（如 _rvBuildEditorBody(rev, 'rvm', ...)）
const concatSuffixes = new Set();
// 后缀可能以下划线开头（如 prefix + '_tools_enabled'），字符集必须含 `_`
for (const m of appJs.matchAll(/\+\s*['"]([a-zA-Z_][\w-]*)['"]/g)) concatSuffixes.add(m[1]);
const prefixes = new Set();
for (const m of appJs.matchAll(/['"](rv|rvm|rvw|st|pc)['"]/g)) prefixes.add(m[1]);
for (const p of prefixes) for (const s of concatSuffixes) dynIds.add(p + s);

const missingIds = new Set();
for (const m of appJs.matchAll(/getElementById\(\s*['"]([^'"]+)['"]\s*\)/g)) {
  const id = m[1];
  if (!staticIds.has(id) && !dynIds.has(id)) missingIds.add(id);
}

// ---------- 4. 1:N 时代残留关键词 ----------
const legacyHints = [];
const patterns = [
  ['工作室 tab 残留', /tsStudiosBtn|module-studios|_module\s*===\s*['"]studios['"]/g],
  ['工作室侧栏残留', /#studioList|#studioEmpty|studioItemEl|renderStudiosList|loadStudios|renderStudios\b/g],
  ['执行者换绑残留', /stExecPickerChip|renderExecPicker|_rebindExecutor|refreshStudioWorkerOptions|#stFWorker/g],
  ['selectStudio 残留', /\bselectStudio\b/g],
  ['Reopen 残留(应为 InsertChild)', /\bReopen\b/g],
];
for (const [label, re] of patterns) {
  const hits = [];
  let m;
  const r = new RegExp(re.source, 'g');
  while ((m = r.exec(appJs)) !== null) {
    const line = appJs.slice(0, m.index).split('\n').length;
    hits.push(line);
  }
  if (hits.length) legacyHints.push({ label, lines: [...new Set(hits)].slice(0, 12), count: hits.length });
}

console.log('=== 1. 孤儿函数（定义但零调用点）===');
if (!orphans.length) console.log('(无)');
else orphans.forEach(o => console.log(`  L${o.line}  ${o.name}`));

console.log('\n=== 2. index.html 中悬空 id（未被 JS/CSS/HTML 引用）===');
if (!danglingIds.length) console.log('(无)');
else console.log('  ' + danglingIds.join(', '));

// ---------- 2b. 悬空 id 二次分类：哪些该留、哪些才是真死 DOM ----------
// 悬空 ≠ 可删。绝大多数是「布局容器 / 语义标记」，元素本身是活的：
//   - 有可见文案（删了丢内容）
//   - 靠 class 由 CSS 驱动，或靠 data-* 由 JS 驱动（id 只是装饰）
// 只有「纯空容器 + 无 class/data 驱动」才值得考虑清理。
console.log('\n=== 2b. 悬空 id 分类（判别可否清理）===');
if (!danglingIds.length) console.log('(无)');
else {
  const buckets = { keepText: [], keepClass: [], keepData: [], maybeDead: [] };
  for (const id of danglingIds) {
    const tagRe = new RegExp('<([a-zA-Z][\\w-]*)([^>]*\\bid="' + idEsc(id) + '"[^>]*)>([\\s\\S]*?)</\\1>');
    const m = indexHtml.match(tagRe);
    const attrs = m ? m[2] : '';
    const inner = m ? m[3] : '';
    const text = inner.replace(/<[^>]*>/g, '').trim();
    const classes = [...attrs.matchAll(/class="([^"]*)"/g)].flatMap(c => c[1].split(/\s+/)).filter(Boolean);
    const classDriven = classes.some(c => styleCss.includes('.' + c) || appJs.includes(c));
    const datas = [...attrs.matchAll(/\b(data-[\w-]+)/g)].map(d => d[1]);
    const dataDriven = datas.some(d => appJs.includes(d));
    if (text) buckets.keepText.push(id);
    else if (dataDriven) buckets.keepData.push(id);
    else if (classDriven) buckets.keepClass.push(id);
    else buckets.maybeDead.push(id);
  }
  const show = (label, arr, why) => {
    if (!arr.length) return;
    console.log(`  [保留] ${label} (${arr.length}): ${arr.join(', ')}`);
    console.log(`         理由: ${why}`);
  };
  show('有可见文案', buckets.keepText, '元素内含展示给用户的文字，删了丢内容');
  show('data-* 驱动', buckets.keepData, 'JS 通过 data 属性查询/驱动，id 只是装饰');
  show('class 驱动', buckets.keepClass, 'CSS/JS 通过 class 选中，元素本身在用');
  if (buckets.maybeDead.length) {
    console.log(`  [可评估] 纯空容器无 class/data 驱动 (${buckets.maybeDead.length}): ${buckets.maybeDead.join(', ')}`);
    console.log('         理由: 无内容无驱动，但仍需人工确认是否承担 flex/grid 布局占位');
  } else {
    console.log('  [可评估] 纯空容器无 class/data 驱动: (无)');
  }
}

console.log('\n=== 3. app.js 取了但不存在的 id（getElementById 会 null）===');
if (!missingIds.size) console.log('(无)');
else console.log('  ' + [...missingIds].join(', '));

console.log('\n=== 4. 1:N / 旧架构残留命中 ===');
if (!legacyHints.length) console.log('(无)');
else legacyHints.forEach(h => console.log(`  ${h.label}: ${h.count} 处, 行 ${h.lines.join(',')}`));
