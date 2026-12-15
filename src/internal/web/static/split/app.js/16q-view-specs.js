  // ═══════════════════════════════════════════════════════════════
  // 16q-view-specs.js — 命令表（OV_SPECS）与格式 / 剪贴板执行器
  //
  // OV_SPECS 是「外壳上每一枚 data-{dv,xv,pv}-a」的唯一出处：act → [族, 参数, 中文名]。
  // 静态围栏按「外壳 act 集合 ⇔ 本表 key 集合」双向核对，漏接一枚就红；这与参考项目
  // ribbon/mod.rs:191 的 dispatch 同一条链，只是命令落在只读预览语境里。
  // ═══════════════════════════════════════════════════════════════

  /** act → [族, 参数, 中文名]。族实现在 16o~16v；参数是 CSS 或族特定值。 */
  var OV_SPECS = {
    paste: ['clip', 'paste', '粘贴'], cut: ['clip', 'cut', '剪切'],
    copy: ['clip', 'copy', '复制'], brush: ['clip', 'brush', '格式刷'],
    grow: ['fmt', 'font-size:+2', '增大字号'], shrink: ['fmt', 'font-size:-2', '减小字号'],
    case: ['fmt', 'text-transform:uppercase', '更改大小写'], clear: ['fmt', 'clear', '清除所有格式'],
    bold: ['fmt', 'font-weight:700', '加粗'], italic: ['fmt', 'font-style:italic', '倾斜'],
    underline: ['fmt', 'text-decoration:underline', '下划线'],
    strike: ['fmt', 'text-decoration:line-through', '删除线'],
    sub: ['fmt', 'vertical-align:sub;font-size:.75em', '下标'],
    sup: ['fmt', 'vertical-align:super;font-size:.75em', '上标'],
    effect: ['fmt', 'text-shadow:1px 1px 2px #8aa', '文字效果'],
    highlight: ['fmt', 'background:#ff0', '文本高亮'],
    color: ['fmt', 'color:#c00', '字体颜色'],
    fill: ['fmt', 'background:#d9ead3', '填充颜色'],
    bullets: ['fmt', 'class:ov-list-bullet', '项目符号'],
    numbering: ['fmt', 'class:ov-list-number', '编号'],
    multilevel: ['fmt', 'class:ov-list-multi', '多级列表'],
    outdent: ['fmt', 'margin-left:-18px', '减少缩进'],
    indent: ['fmt', 'margin-left:18px', '增加缩进'],
    sort: ['sort', 'asc', '排序'],
    borders: ['fmt', 'outline:1px solid #888', '边框'],
    marks: ['chrome', 'ov-marks-on', '显示/隐藏编辑标记'],
    'align-left': ['fmt', 'text-align:left', '左对齐'],
    'align-center': ['fmt', 'text-align:center', '居中'],
    'align-right': ['fmt', 'text-align:right', '右对齐'],
    'align-justify': ['fmt', 'text-align:justify', '两端对齐'],
    'align-dist': ['fmt', 'text-align:justify;text-align-last:justify', '分散对齐'],
    'align-top': ['fmt', 'vertical-align:top', '顶端对齐'],
    'align-middle': ['fmt', 'vertical-align:middle', '垂直居中'],
    'align-bottom': ['fmt', 'vertical-align:bottom', '底端对齐'],
    linespace: ['fmt', 'line-height:1.9', '行距'],
    shading: ['fmt', 'background:#eef3fa', '底纹'],
    columns: ['fmt', 'column-count:2', '分栏'],
    direction: ['fmt', 'writing-mode:vertical-rl', '文字方向'],
    wrap: ['fmt', 'white-space:normal', '自动换行'],
    merge: ['merge', '', '合并后居中'],
    'style-normal': ['fmt', 'class:ov-style-normal', '正文'],
    'style-h1': ['fmt', 'class:ov-style-h1', '标题 1'],
    'style-h2': ['fmt', 'class:ov-style-h2', '标题 2'],
    'style-up': ['gallery', '-1', '样式上翻'], 'style-down': ['gallery', '1', '样式下翻'],
    'style-more': ['gallery', 'more', '更多样式'],
    find: ['find', 'find', '查找'], replace: ['find', 'replace', '替换'],
    select: ['find', 'select', '选择'],
    accounting: ['num', 'accounting', '会计数字格式'],
    percent: ['num', 'percent', '百分比样式'],
    comma: ['num', 'comma', '千位分隔样式'],
    'decimal-up': ['num', 'decimal-up', '增加小数位数'],
    'decimal-down': ['num', 'decimal-down', '减少小数位数'],
    conditional: ['fmt', 'background:#fff2cc', '条件格式'],
    'table-style': ['fmt', 'class:ov-table-style', '套用表格格式'],
    'cell-style': ['fmt', 'class:ov-cell-style', '单元格样式'],
    'insert-cell': ['grid', 'insert', '插入单元格'],
    'delete-cell': ['grid', 'delete', '删除单元格'],
    'format-cell': ['grid', 'format', '单元格格式'],
    sum: ['sum', '', '自动求和'],
    'new-slide': ['slide', 'new', '新建幻灯片'],
    layout: ['note', '预览内版式由后端读出，不能改写文件', '版式'],
    reset: ['slide', 'reset', '重置'],
    section: ['note', '节属于文件结构，预览只读', '节'],
    image: ['iimg', '', '图片'], shape: ['ishape', '', '形状'],
    textbox: ['itbox', '', '文本框'],
    size: ['slide', 'size', '幻灯片大小'],
    number: ['slide', 'number', '幻灯片编号'],
    hide: ['slide', 'hide', '隐藏幻灯片'],
    // 母版要读版式与占位符，预览读者只到放映页本身：给只读回执，不借用「幻灯片浏览」那屏。
    master: ['note', '幻灯片母版要读母版与版式定义，预览只读到放映页本身，屏上不改动', '幻灯片母版']
  };

  /** 需要互斥亮法的三组：对齐、垂直对齐、样式卡。 */
  var OV_EXCLUSIVE = {
    'align-left': 1, 'align-center': 1, 'align-right': 1, 'align-justify': 1, 'align-dist': 1,
    'align-top': 1, 'align-middle': 1, 'align-bottom': 1,
    'style-normal': 1, 'style-h1': 1, 'style-h2': 1
  };

  /** 把 CSS 声明或 class: 指令落到选区 / 焦点块上；返回是否真落到了东西。 */
  function ovApplyFmt(panel, kind, key, css) {
    if (css === 'font-size:+2' || css === 'font-size:-2') {
      var blk = ovFocusBlock(panel, ovState(key));
      var base = blk ? parseFloat(window.getComputedStyle(blk).fontSize) : 15;
      var px = Math.max(8, Math.min(72, base + (css.indexOf('+') > 0 ? 2 : -2)));
      return !!ovWrapSelection(panel, kind, key, 'font-size:' + px.toFixed(0) + 'px');
    }
    if (css.indexOf('class:') === 0) {
      var cls = css.slice(6);
      var r = ovRange(panel, kind);
      if (r && !r.collapsed) return !!ovWrapSelection(panel, kind, key, '', cls);
      var f = ovFocusBlock(panel, ovState(key));
      if (!f) return false;
      f.classList.add('ov-fmt'); f.classList.add(cls);
      return true;
    }
    return !!ovWrapSelection(panel, kind, key, css);
  }

  /** 整份文档的纯文本（复制 / 全选的主语退化值）：Word 是 N 张纸，逐张拼起来才是整本。 */
  function ovBodyText(panel, kind) {
    return ovBodies(panel, kind).map(function (h) { return h.textContent || ''; }).join('');
  }

  /** 剪贴板族：复制 / 剪切真写系统剪贴板，粘贴 / 格式刷改预览 DOM 并给回执。 */
  function ovClip(panel, kind, key, op) {
    var os = ovState(key);
    var txt = ovSelectedText(panel, kind, key);
    if (op === 'copy' || op === 'cut') {
      var body = txt || ovBodyText(panel, kind);
      ovClipWrite(body, '已复制 ' + body.length + ' 字');
      if (op === 'cut') {
        var f = ovFocusBlock(panel, os);
        if (f) f.textContent = '';
        ovNote(panel, kind, '预览内已剪切（不写入文件）');
      } else {
        ovNote(panel, kind, '已复制 ' + body.length + ' 字到剪贴板');
      }
      return true;
    }
    if (op === 'brush') {
      var b = ovFocusBlock(panel, os);
      os.brush = b ? (b.getAttribute('style') || '') : '';
      ovNote(panel, kind, os.brush ? '已取到格式，点目标块即可套用' : '请先点一处带格式的文字', !os.brush);
      return true;
    }
    if (op === 'paste') {
      var t = ovFocusBlock(panel, os);
      if (!t) { ovNote(panel, kind, '请先点一处要粘贴到的段落 / 单元格', true); return true; }
      if (navigator.clipboard && navigator.clipboard.readText) {
        navigator.clipboard.readText().then(function (s) {
          t.appendChild(document.createTextNode(s || ''));
          ovNote(panel, kind, '预览内已粘贴（不写入文件）');
        }, function () { ovNote(panel, kind, '浏览器未授予剪贴板读取权限；复制命令可用', true); });
      } else {
        ovNote(panel, kind, '浏览器不支持读取剪贴板；复制命令可用', true);
      }
      return true;
    }
    return false;
  }
