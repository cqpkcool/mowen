  // ═══════════════════════════════════════════════════════════════
  // 16s-view-data.js — 下拉 / 数字格式 / 求和 / 排序 / 合并 / 网格族
  //
  // 语义抄参考项目 calc_home.rs:331/344/753（num_format）、calc_data.rs:257（自动求和）、
  // calc_home.rs:209（合并）、calc_home.rs:243（插删行列）、writer_home.rs:846（对齐）。
  // 落在只读预览里：改的是屏上那一份 DOM，回执明说不写入文件。
  // ═══════════════════════════════════════════════════════════════

  /** 当前选中的那一格（OOXML 的 xv-cell / 旧 .xls 的 ws-cell）。 */
  function ovCell(panel, key) {
    var sel = ovQ(panel, '.xv-cell.xv-sel, .ws-cell.xv-sel');
    if (sel) return sel;
    return ovFocusBlock(panel, ovState(key));
  }

  /** 把一串显示值折成数（去掉千分位、货币符、百分号、空格）。 */
  function ovNum(s) {
    var v = parseFloat(String(s || '').replace(/[,，\s¥$%]/g, ''));
    return isFinite(v) ? v : null;
  }

  /** 数字格式五枚的中文名：回执念这个，不念命令表里的英文键（键是实现细节，用户看得懂的是名字）。 */
  var OV_NUM_LABEL = { accounting: '会计专用', percent: '百分比', comma: '千位分隔',
    'decimal-up': '增加小数位数', 'decimal-down': '减少小数位数', numfmt: '常规数字' };

  /** 数字格式：对选中格的显示值重排（不写文件），与参考项目 calc_apply_format_str 同义。 */
  function ovNumFmt(panel, kind, key, op) {
    var c = ovCell(panel, key);
    if (!c || !/xv-cell|ws-cell/.test(c.className)) {
      ovNote(panel, kind, '请先点一个数字单元格，再点数字格式', true); return true;
    }
    var raw = String(c.textContent || '').trim();
    var n = ovNum(raw);
    if (n === null) { ovNote(panel, kind, '「' + raw + '」不是数字，无法套用数字格式', true); return true; }
    var out = String(n);
    if (op === 'percent') out = (n * 100).toFixed(0) + '%';
    else if (op === 'comma' || op === 'accounting') {
      out = n.toLocaleString('en-US', { minimumFractionDigits: op === 'accounting' ? 2 : 0,
        maximumFractionDigits: 2 });
      if (op === 'accounting') out = '¥ ' + out;
    } else if (op === 'decimal-up' || op === 'decimal-down') {
      var digits = (String(n).split('.')[1] || '').length;
      digits = Math.max(0, Math.min(6, digits + (op === 'decimal-up' ? 1 : -1)));
      out = n.toFixed(digits);
    } else if (op === 'numfmt') out = n.toLocaleString('en-US');
    c.textContent = out;
    c.setAttribute('data-ov-numfmt', op);
    // 写法本来就是这样时不许念「已重排」：屏上一个字没变就是没做事（与「清除所有格式」同一条口径）。
    if (out === raw) {
      ovNote(panel, kind, '「' + raw + '」已经是「' + (OV_NUM_LABEL[op] || op) + '」的写法，屏上没有可重排的东西', true);
      return true;
    }
    ovNote(panel, kind, '预览内已套用「' + (OV_NUM_LABEL[op] || op) + '」：' + raw + ' → ' + out + '（不写入文件）');
    return true;
  }

  /** 列字母 ⇔ 序号（'A'→1、'AB'→28），求范围首尾要用。 */
  function ovColNum(c) { var n = 0; for (var i = 0; i < c.length; i++) n = n * 26 + (c.charCodeAt(i) - 64); return n; }
  function ovColName(n) { var s = ''; while (n > 0) { var m = (n - 1) % 26; s = String.fromCharCode(65 + m) + s; n = Math.floor((n - 1) / 26); } return s; }

  /** 格名拆成列与行（'C12' → {c:'C', r:12}）；不像格名给 null。 */
  function ovRef(ref) {
    var m = /^([A-Za-z]+)(\d+)$/.exec(String(ref || '').trim());
    return m ? { c: m[1].toUpperCase(), r: Number(m[2]) } : null;
  }

  /** 一张表里格名到格子的对照。两张表各量自己那张：隐藏表也画在屏上，别跨表拿同名格。 */
  function ovCellMap(table) {
    var map = {};
    ovQA(table, '.xv-cell, .ws-cell').forEach(function (c) {
      var ref = (c.getAttribute('data-xv-ref') || c.getAttribute('data-ref') || '').toUpperCase();
      if (ref) map[ref] = c;
    });
    return map;
  }

  /** 格名范围（'C2:C4'）展开成格子清单；屏上没有的格跳过。 */
  function ovRangeCells(map, range) {
    var m = /^([A-Z]+)(\d+):([A-Z]+)(\d+)$/.exec(String(range || '').toUpperCase());
    if (!m) return [];
    var out = [];
    for (var col = ovColNum(m[1]); col <= ovColNum(m[3]); col++) {
      for (var row = Number(m[2]); row <= Number(m[4]); row++) {
        var c = map[ovColName(col) + row];
        if (c) out.push(c);
      }
    }
    return out;
  }

  /** 从本格往上／往左数连续带数值的一段，走到断处为止（Excel 自动求和的落点口径）。
   *  返回 {nums, range}：range 是这段首尾格名，结果格把它记在 data-ov-sum 上，「立即计算」按它现取数。 */
  function ovFnRun(map, selfRef, dCol, dRow) {
    var me = ovRef(selfRef);
    if (!me) return null;
    var taken = [], col = ovColNum(me.c), row = me.r;
    for (var guard = 0; guard < 4096; guard++) {
      col += dCol; row += dRow;
      if (col < 1) break;
      var ref = ovColName(col) + row;
      var c = map[ref];
      if (!c) break;
      var v = ovNum(c.textContent);
      if (v === null) break;
      taken.push({ ref: ref, v: v });
    }
    if (!taken.length) return null;
    taken.reverse();
    return { nums: taken.map(function (t) { return t.v; }),
      range: taken[0].ref + ':' + taken[taken.length - 1].ref };
  }

  /** 五枚函数按名求值；名字不在清单里给 null（回执要当场点名）。 */
  function ovFnValue(fn, nums) {
    if (!nums || !nums.length) return null;
    var t = 0;
    nums.forEach(function (v) { t += v; });
    if (fn === 'SUM') return t;
    if (fn === 'AVERAGE') return t / nums.length;
    if (fn === 'COUNT') return nums.length;
    if (fn === 'MAX') return Math.max.apply(null, nums);
    if (fn === 'MIN') return Math.min.apply(null, nums);
    return null;
  }

  /** 选项文字（'SUM 求和'）折回函数名：只认开头那串大写字母。 */
  function ovFnName(s) {
    var m = /^([A-Za-z_]+)/.exec(String(s || '').trim());
    return m ? m[1].toUpperCase() : '';
  }

  /** 函数名回到带中文注释的那串选项（'SUM' → 'SUM 求和'），最近使用那一栏就念这个。 */
  function ovFnChoiceText(fn) {
    var hit = OV_FN_CHOICES.filter(function (x) { return ovFnName(x) === fn; })[0];
    return hit || fn;
  }

  // 「插入函数」那一栏的候选清单，与 ovFnValue 认的名字一一对应。
  var OV_FN_CHOICES = ['SUM 求和', 'AVERAGE 平均值', 'COUNT 计数', 'MAX 最大值', 'MIN 最小值'];
  // 四条出口的中文名：回执和前提说明都念这个，act 参数（sum/fn/recent/recalc）到名字的对照。
  var OV_SUM_LABEL = { sum: '自动求和', fn: '插入函数', recent: '最近使用的函数', recalc: '立即计算' };

  /** 把一段数的函数结果写进本格，并记下吃的是哪一段（data-ov-fn + data-ov-sum）。
   *  这两个属性就是「立即计算」重算的依据：公式原文读侧拿不到，预览里自己写的结果只能自己重算。 */
  function ovFnPut(map, cell, fn, range) {
    var nums = ovRangeCells(map, range).map(function (c) { return ovNum(c.textContent); })
      .filter(function (v) { return v !== null; });
    var val = ovFnValue(fn, nums);
    if (val === null) return '';
    var out = String(Math.round(val * 100) / 100);
    cell.textContent = out;
    cell.setAttribute('data-ov-fn', fn);
    cell.setAttribute('data-ov-sum', fn + '(' + range + ')');
    return out;
  }

  /** 求和／函数族四条出口，一枚钮一条语义（以前四枚共用一条「自动求和：合计 X」回执）：
   *  sum＝本格上方／左方连续数值求和后落进本格；fn＝内联栏挑函数再落同一格；
   *  recent＝把这阵子用过的函数列进内联栏；recalc＝按屏幕上现在的字重算预览里写过的结果格。 */
  function ovSum(panel, kind, key, arg) {
    var os = ovState(key), name = OV_SUM_LABEL[arg] || '函数';
    if (arg === 'recalc') return ovRecalc(panel, kind, name);
    var c = ovCell(panel, key);
    if (!c || !/xv-cell|ws-cell/.test(String(c.className))) {
      ovNote(panel, kind, '请先点一个单元格，再点「' + name + '」', true);
      return true;
    }
    var map = ovCellMap(c.closest('table') || panel);
    var ref = (c.getAttribute('data-xv-ref') || c.getAttribute('data-ref') || '').toUpperCase();
    if (arg === 'fn' || arg === 'recent') {
      var opts = arg === 'fn' ? OV_FN_CHOICES : (os.fnRecent || []).slice();
      if (arg === 'recent' && !opts.length) {
        ovNote(panel, kind, '这阵子还没用过函数，先用「插入函数」或「自动求和」', true);
        return true;
      }
      ovBar(panel, kind, name, [{ label: '函数', options: opts, aria: '函数名' }], function (v) {
        var fn = ovFnName(v[0]);
        if (!fn) { ovNote(panel, kind, '没有认出函数名「' + String(v[0] || '') + '」，这一格没动', true); return; }
        ovApplyFn(panel, kind, key, map, c, ref, fn, name);
      });
      return true;
    }
    // 自动求和：Excel 那一下是 SUM 本格上方（上方不成段就本行左方）那一段连续数值。
    var run = ovFnRun(map, ref, 0, -1) || ovFnRun(map, ref, -1, 0);
    if (!run) {
      ovNote(panel, kind, '「' + name + '」这一格的上方和左方没有连续的数值，不写结果', true);
      return true;
    }
    ovApplyFn(panel, kind, key, map, c, ref, 'SUM', name, run.range);
    return true;
  }

  /** 一条函数的落地：求值、写格、记进「最近使用的函数」。range 缺省时现取本格上方／左方那段。 */
  function ovApplyFn(panel, kind, key, map, cell, ref, fn, name, range) {
    var use = range || (function () {
      var r = ovFnRun(map, ref, 0, -1) || ovFnRun(map, ref, -1, 0);
      return r ? r.range : '';
    })();
    if (!use) { ovNote(panel, kind, '「' + name + '」没有可取的连续数值格，这一格没动', true); return; }
    var out = ovFnPut(map, cell, fn, use);
    if (out === '') { ovNote(panel, kind, fn + ' 在这一段里算不出数（' + use + '）', true); return; }
    var os = ovState(key);
    os.fnRecent = (os.fnRecent || []).filter(function (x) { return ovFnName(x) !== fn; });
    os.fnRecent.unshift(ovFnChoiceText(fn));
    os.fnRecent = os.fnRecent.slice(0, 5);
    ovNote(panel, kind, '预览内已把 ' + fn + '(' + use + ') = ' + out + ' 写进 ' + ref + '（不写入文件）');
  }

  /** 立即计算：把预览里写过的结果格按屏幕上现在的字重算一遍。
   *  读侧只发文件里的缓存值、没有公式原文（xlsxview 不发 <f>），所以能重算的只有这一族自己写的格。 */
  function ovRecalc(panel, kind, name) {
    var cells = ovQA(panel, '.xv-cell[data-ov-fn], .ws-cell[data-ov-fn]');
    if (!cells.length) {
      ovNote(panel, kind, '屏上没有预览里写过的结果格，「' + name + '」无账可重算' +
        '（先用「自动求和」或「插入函数」填一格）', true);
      return true;
    }
    var done = [];
    cells.forEach(function (c) {
      var map = ovCellMap(c.closest('table') || panel);
      var fn = c.getAttribute('data-ov-fn');
      var m = /\(([^)]+)\)/.exec(c.getAttribute('data-ov-sum') || '');
      var out = m ? ovFnPut(map, c, fn, m[1]) : '';
      if (out !== '') done.push((c.getAttribute('data-xv-ref') || c.getAttribute('data-ref') || '?') + '=' + out);
    });
    ovNote(panel, kind, '预览内已重算 ' + done.length + ' 格：' +
      (done.slice(0, 4).join('、') || '数值没变') + '（不写入文件）');
    return true;
  }

  /** 表头那一行的格子（筛选记号就挂在它们身上）；没有表头的表给空清单。
   *  要去掉两样：工作表左上那枚空白角格（它不属于任何一列），以及整格空着的表头
   *  ——给它们挂 ▾ 就是画出一枚根本不存在的下拉。 */
  function ovHeadCells(table) {
    var head = table ? ovQA(table, 'thead th, thead td') : [];
    return head.filter(function (h) {
      return !h.classList.contains('ws-corner') && !h.classList.contains('xv-corner') &&
        String(h.textContent || '').trim() !== '';
    });
  }

  /** 筛选：在每一列表头挂上（或收回）那枚下拉记号——预览不真过滤，但标记必须看得见。 */
  function ovFilterMark(panel, kind, key, table) {
    var old = ovQA(panel, '.ov-filter-caret');
    if (old.length) {
      old.forEach(function (n) { if (n.parentNode) n.parentNode.removeChild(n); });
      ovNote(panel, kind, '已收回 ' + old.length + ' 列表头的筛选记号（预览内，不写入文件）');
      return true;
    }
    var heads = ovHeadCells(table);
    if (!heads.length) {
      ovNote(panel, kind, '这张表没有表头行，挂不出筛选记号（筛选要有第一行做列名）', true);
      return true;
    }
    heads.forEach(function (h) {
      var caret = el('span', 'ov-filter-caret', '▾');
      caret.title = '筛选：预览内只作标记，不真过滤';
      h.appendChild(caret);
    });
    ovNote(panel, kind, '已在 ' + heads.length + ' 列表头挂上筛选记号（预览内不真过滤，再点收回）');
    return true;
  }

  /** 排序族三条出口：升序（方向定死）／筛选（表头标记）／删除重复项（真删重复行）。
   *  旧形状是三枚都走「按首列重排」，且方向随点击奇偶翻转——于是「筛选」不过滤、
   *  「删除重复项」不删重，同一枚钮两次点出的回执还不一样。三条各做各的事才是功能对得上标识。 */
  function ovSort(panel, kind, key, op) {
    var table = ovQ(panel, '.xv-stage .xv-sheet:not([hidden]) .xv-tbl, .xv-tbl, .ws-tbl');
    var blocks = table ? ovQA(table, 'tbody tr') : [];
    var isTable = blocks.length > 0;
    if (!isTable) blocks = ovQA(panel, '.dv-body .dv-p');
    if (op === 'filter') return ovFilterMark(panel, kind, key, table);
    if (blocks.length < 2) { ovNote(panel, kind, '没有可排序的多行 / 多段', true); return true; }
    var body = blocks[0].parentNode;
    var firstText = function (r) {
      // 首列要落在数据格上：工作表每一行开头那枚 <th> 是 Excel 的行号坐标，不是数据。
      // 拿它当首列的话，排序永远「已经有序」、去重永远查不出重复——这两枚又空转了。
      var c = isTable ? (r.querySelector('td') || r.querySelector('th')) : r;
      return String((c && c.textContent) || '').trim();
    };
    /** 升序的比较器：两边都是数就按数排（1200 不该排在 9 前面），否则按文本。 */
    var cmpRow = function (a, b) {
      var x = firstText(a), y = firstText(b);
      var nx = ovNum(x), ny = ovNum(y);
      if (nx !== null && ny !== null && x !== '' && y !== '') return nx - ny;
      return x < y ? -1 : x > y ? 1 : 0;
    };
    if (op === 'dedupe') {
      if (!isTable) {
        ovNote(panel, kind, '删除重复项要有一张表：按首列文本认重复，段落里没有这一说', true);
        return true;
      }
      var seen = {}, dup = 0;
      blocks.forEach(function (r) {
        var t = firstText(r);
        if (seen[t]) { dup++; if (r.parentNode) r.parentNode.removeChild(r); } else seen[t] = 1;
      });
      if (!dup) {
        ovNote(panel, kind, '没有重复行：' + blocks.length + ' 行的首列各不相同（屏上没东西可删）', true);
        return true;
      }
      ovNote(panel, kind, '预览内删除了 ' + dup + ' 行重复项，留下 ' + Object.keys(seen).length +
        ' 行（按首列文本认，不写入文件）');
      return true;
    }
    blocks.slice().sort(cmpRow).forEach(function (r) { body.appendChild(r); });
    ovNote(panel, kind, '预览内已按首列升序重排 ' + blocks.length + ' 行（不写入文件）');
    return true;
  }

  /** 合并后居中：把选中格与右边一格合成一格（colspan），再按回去拆开。 */
  function ovMerge(panel, kind, key) {
    var c = ovCell(panel, key);
    if (!c || !c.parentNode) { ovNote(panel, kind, '请先点一个单元格', true); return true; }
    if (c.colSpan > 1) {
      c.colSpan = 1; c.classList.remove('ov-merged');
      ovNote(panel, kind, '预览内已拆分单元格（不写入文件）');
      return true;
    }
    var next = c.nextElementSibling;
    if (!next || !/xv-cell|ws-cell|TD/.test(next.tagName)) {
      ovNote(panel, kind, '右边没有可合并的单元格', true); return true;
    }
    c.colSpan = 2; c.classList.add('ov-merged');
    c.style.textAlign = 'center';
    next.parentNode.removeChild(next);
    ovNote(panel, kind, '预览内已合并并居中（不写入文件）');
    return true;
  }

  /** 网格族：新建工作表 / 插入 / 删除 / 格式单元格。 */
  function ovGrid(panel, kind, key, op) {
    if (op === 'sheet') {
      var stage = ovQ(panel, '.xv-stage');
      var tabs = ovQ(panel, '.xv-sheet-tabs');
      if (!stage || !tabs) { ovNote(panel, kind, '当前没有工作表', true); return true; }
      var n = ovQA(panel, '.xv-sheet-tab').length + 1;
      var sec = el('div', 'xv-sheet');
      sec.setAttribute('data-xv-sheet', 'Sheet' + n);
      sec.hidden = true;
      sec.appendChild(el('div', 'xv-empty', '（预览内新建的空白工作表，不写入文件）'));
      stage.appendChild(sec);
      var b = el('button', 'xv-sheet-tab', 'Sheet' + n);
      b.type = 'button'; b.setAttribute('data-xv-sheet-go', String(n));
      tabs.appendChild(b);
      var xst = (typeof xvStates !== 'undefined') ? xvStates[key] : null;
      if (xst) { xst.sheets = n; xvSelectSheet(xst, n); }
      ovNote(panel, kind, '预览内新建 Sheet' + n + '（不写入文件）');
      return true;
    }
    var c = ovCell(panel, key);
    if (!c) { ovNote(panel, kind, '请先点一个单元格', true); return true; }
    if (op === 'insert') {
      var td = document.createElement('td');
      td.className = 'xv-cell'; td.setAttribute('data-xv-ref', '');
      c.parentNode.insertBefore(td, c);
      ovNote(panel, kind, '预览内插入了一格（不写入文件）');
    } else if (op === 'delete') {
      c.textContent = ''; c.classList.add('ov-cleared');
      ovNote(panel, kind, '预览内清空了这一格（不写入文件）');
    } else {
      c.classList.add('ov-fmt'); c.style.fontWeight = '700'; c.style.background = '#eaf3ee';
      ovNote(panel, kind, '预览内套用了单元格格式（不写入文件）');
    }
    return true;
  }

  /** 下拉（字体 / 字号 / 数字格式）与编辑栏回车：把值真作用到预览上。 */
  function ovSelectChanged(kind, st, which, val) {
    if (!st || !st.panel) return false;
    var panel = st.panel;
    if (which === 'font-family') {
      panel.style.setProperty(kind === 'dv' ? '--dv-ff' : kind === 'xv' ? '--xv-ff' : '--pv-ff',
        '"' + val + '", "Microsoft YaHei", Calibri, sans-serif');
      ovNote(panel, kind, '预览字体切换为 ' + val + '（不写入文件）');
    } else if (which === 'font-size') {
      var px = (parseFloat(val) || 11) * 4 / 3;
      panel.style.setProperty(kind === 'dv' ? '--dv-fs' : kind === 'xv' ? '--xv-fs' : '--pv-fs', px + 'px');
      ovNote(panel, kind, '预览字号切换为 ' + val + '（不写入文件）');
    } else if (which === 'numfmt') {
      ovNumFmt(panel, kind, st.key, 'numfmt');
      ovNote(panel, kind, '数字格式切换为 ' + val + '（预览内）');
    } else if (which === 'formula') {
      var c = ovCell(panel, st.key);
      if (c) c.textContent = val;
      ovNote(panel, kind, '预览内改写了这一格（不写入文件）');
    }
    panel.setAttribute('data-ov-last', 'select:' + which);
    return true;
  }
