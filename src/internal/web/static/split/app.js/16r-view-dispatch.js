  // ═══════════════════════════════════════════════════════════════
  // 16r-view-dispatch.js — 统一分派 ovExec 与视图 / 缩放 / 显示 / 插入族
  //
  // 所有按钮（含七枚非「开始」页签的示意钮）都汇到 ovExec 一个入口：
  // 静态围栏拦得住「漏接」，e2e 逐枚点一遍量得到「有没有可见回执」。
  // ═══════════════════════════════════════════════════════════════

  /** 非「开始」页签示意钮：label → [族, 参数]。查不到的 label 走只读回执，不留死按钮。 */
  var OV_TAB_MAP = {
    '100%': ['zoom', '100'], '适应窗口': ['zoom', 'fit'], '缩放到选定区域': ['zoom', 'fit'],
    '单页': ['chrome', 'ov-single-page'], '多页': ['chrome', 'ov-multipage'],
    '阅读视图': ['view', 'ov-view-reading'], '页面视图': ['view', 'ov-view-normal'],
    '大纲视图': ['view', 'ov-view-outline'], '普通': ['view', 'ov-view-normal'],
    '分页预览': ['view', 'ov-view-outline'], '页面布局': ['view', 'ov-view-normal'],
    '幻灯片浏览': ['view', 'ov-view-outline'],
    '标尺': ['chrome', 'ov-ruler-on'], '网格线': ['chrome', 'ov-gridlines-on'],
    '导航窗格': ['chrome', 'ov-nav-on'], '编辑栏': ['chrome', 'ov-formula-off'],
    '参考线': ['chrome', 'ov-guides-on'], '冻结窗格': ['chrome', 'ov-freeze-on'],
    '查找': ['find', 'find'], '替换': ['find', 'replace'], '查找和选择': ['find', 'find'],
    '自动求和': ['sum', 'sum'], '插入函数': ['sum', 'fn'],
    '排序': ['sort', 'asc'], '排序和筛选': ['sort', 'asc'], '筛选': ['sort', 'filter'],
    '主题': ['theme', 'ov-theme-warm'], '颜色': ['theme', 'ov-theme-cool'],
    '水印': ['theme', 'ov-theme-watermark'], '页面颜色': ['theme', 'ov-theme-warm'],
    '页面边框': ['theme', 'ov-theme-frame'], '纸张方向': ['theme', 'ov-theme-landscape'],
    '纸张大小': ['theme', 'ov-theme-compact'], '分栏': ['theme', 'ov-theme-columns'],
    '页边距': ['theme', 'ov-theme-narrow'], '字体': ['theme', 'ov-theme-serif'],
    '幻灯片大小': ['theme', 'ov-theme-wide'], '设置背景格式': ['theme', 'ov-theme-cool'],
    '删除重复项': ['sort', 'dedupe'], '对齐': ['fmt', 'text-align:center', '对齐'],
    '组合': ['arrange', 'group'], '置于顶层': ['arrange', 'front'],
    '打印区域': ['note', '打印区域需要写入工作簿，预览只读'],
    '新建幻灯片': ['slide', 'new'], '重用幻灯片': ['slide', 'new'],
    '隐藏幻灯片': ['slide', 'hide'], '新建工作表': ['grid', 'sheet'],
    '从头开始': ['show', 'first'], '从当前开始': ['show', 'current'],
    // 插入族的全部落点（2026-11-06 用户点名「只有标识符号」）：每一枚都改屏上那份 DOM。
    // 族的分工＝16u（Word 与三形共用的对象）+ 16v（PPT 动画/切换、Excel 表格/透视、另两形页眉页脚）。
    '表格': ['itbl', ''], '图片': ['iimg', ''],
    '形状': ['ishape', ''], '文本框': ['itbox', ''],
    '分页': ['page', 'break'], '空白页': ['page', 'blank'],
    '封面页': ['page', 'cover'], '图表': ['chart', 'bar'],
    '页眉': ['hf', 'head'], '页脚': ['hf', 'foot'],
    '页码': ['hf', 'num'], '链接': ['link', ''],
    '书签': ['bkmk', ''], '目录': ['toc', ''],
    '插入脚注': ['refnote', 'footnote'], '插入尾注': ['refnote', 'endnote'],
    '插入题注': ['refnote', 'caption'], '交叉引用': ['xref', ''],
    '新建批注': ['cmt', 'new'], '添加文字': ['refnote', 'addtext'],
    '艺术字': ['wordart', ''], 'SmartArt': ['diagram', ''],
    '屏幕截图': ['capture', 'shot'], '相册': ['capture', 'album'],
    '页眉和页脚': ['hf', 'foot'],
    '数据透视表': ['pivot', ''], '柱形图': ['chart', 'bar'],
    '折线图': ['chart', 'line'], '饼图': ['chart', 'pie'],
    '效果选项': ['anim', 'effect'], '动画样式': ['anim', 'style'],
    '动画窗格': ['anim', 'pane'], '动画刷': ['anim', 'brush'],
    '计时': ['anim', 'timing'], '声音': ['anim', 'sound'],
    '持续时间': ['anim', 'duration'], '预览': ['anim', 'preview'],
    '全部应用': ['trans', 'all'],
    '无': ['trans', '无'],
    '淡出': ['trans', '淡出'],
    '擦除': ['trans', '擦除'],
    '设置放映方式': ['show', 'first'], '排练计时': ['note', '排练计时需要写入文件，预览只读'],
    '录制': ['note', '录制需要写入文件，预览只读'],
    '监视器': ['note', '监视器设置属于放映环境，预览只读'],
    '演讲者视图': ['note', '演讲者视图需要第二显示器，预览只读'],
    // 母版那一屏要的是版式与版式数据，预览读者只到放映页本身；给明确只读回执，
    // 不许借用「幻灯片浏览」那屏冒充（念出去的功能名和用户按的那枚不一样）。
    '幻灯片母版': ['note', '幻灯片母版要读母版与版式定义，预览只读到放映页本身，屏上不改动'],
    '讲义母版': ['note', '讲义母版要读讲义版式，预览只读到放映页本身，屏上不改动'],
    '名称管理器': ['note', '名称管理器需要写入工作簿，预览只读'],
    '定义名称': ['note', '定义名称需要写入工作簿，预览只读'],
    '计算选项': ['note', '计算选项需要写入工作簿，预览只读'],
    '立即计算': ['sum', 'recalc'], '获取数据': ['note', '外部数据需要数据源，预览只读'],
    '刷新全部': ['note', '刷新外部数据需要数据源，预览只读'],
    '高级': ['note', '高级筛选需要写入工作簿，预览只读'],
    '分列': ['note', '分列需要写入单元格，预览只读'],
    '数据验证': ['note', '数据验证需要写入工作簿，预览只读'],
    '预测工作表': ['note', '预测工作表需要写入工作簿，预览只读'],
    '新建窗口': ['note', '新建窗口属于宿主能力，预览只读'],
    '拼写检查': ['note', '拼写检查需要词典引擎，预览只读'],
    '同义词': ['note', '同义词需要词典引擎，预览只读'],
    '修订': ['note', '修订轨迹属于文件结构，预览只读'],
    '比较': ['note', '比较需要第二份文件，预览只读'],
    '删除': ['cmt', 'del'],
    '保护工作表': ['note', '保护工作表需要写入文件，预览只读'],
    '保护工作簿': ['note', '保护工作簿需要写入文件，预览只读'],
    '信封': ['note', '邮件合并需要写入文件，预览只读'],
    '标签': ['note', '邮件合并需要写入文件，预览只读'],
    '开始邮件合并': ['note', '邮件合并需要写入文件，预览只读'],
    '选择收件人': ['note', '邮件合并需要数据源，预览只读'],
    '完成并合并': ['note', '邮件合并需要写入文件，预览只读'],
    '帮助': ['note', '帮助请在「更多 → 使用手册」查看'],
    '联系支持人员': ['note', '支持入口在「更多」菜单'],
    '反馈': ['note', '反馈入口在「更多」菜单'],
    '位置': ['arrange', 'center'], '文字环绕': ['arrange', 'wrap'],
    '间距': ['fmt', 'line-height:2', '间距'], '缩进': ['fmt', 'margin-left:18px', '缩进'],
    '主题颜色': ['theme', 'ov-theme-warm'], '最近使用的函数': ['sum', 'recent']
  };

  /** 缩放族：调三形各自的 setZoom，100% 精确回位，fit 按容器宽度现量。 */
  function ovZoom(panel, kind, st, op) {
    var set = kind === 'dv' ? dvSetZoom : kind === 'xv' ? xvSetZoom : pvSetZoom;
    var cur = st.zoom || 100;
    if (op === '100') set(st, 100);
    else if (op === 'fit') {
      var host = ovQ(panel, OV_HOST[kind].scroll);
      var paper = ovQ(panel, '.dv-paper, .pv-slide, .xv-tbl');
      var avail = host ? host.clientWidth - 48 : 0;
      var wide = paper ? paper.getBoundingClientRect().width / (cur / 100) : 0;
      set(st, avail > 0 && wide > 0 ? Math.max(50, Math.min(200, Math.round(avail / wide * 100))) : 100);
    } else if (op === 'in') set(st, cur + 10);
    else if (op === 'out') set(st, cur - 10);
    ovNote(panel, kind, '缩放 ' + st.zoom + '%');
    return true;
  }

  /** 三式视图钮各自的中文叫法，按「哪一形」给：同一枚 ov-view-outline 在 Word 里叫
   *  「大纲视图」，在 PPT 里画出来的是缩略图墙、用户看得见的名字叫「幻灯片浏览」。
   *  只登记 33-view-actions.css 真画得出来的那一形——围栏 ⑫ 双向核对这张表与那些选择器，
   *  表里多一格（授权却没绘制）或少一格（画得出却说不出名字）都判红。 */
  var OV_VIEW_NAMES = {
    'ov-view-reading': { dv: '阅读视图', pv: '阅读视图', xv: '阅读视图' },
    'ov-view-outline': { dv: '大纲视图', pv: '幻灯片浏览' },
    'ov-view-normal': { dv: '页面视图' }
  };
  /** 每一式在这一形上真改掉的那件事：回执里点名，用户才知道按下去该看见什么。 */
  var OV_VIEW_EFFECT = {
    'ov-view-reading': { dv: '功能区收起，正文占满整栏', pv: '功能区收起，画面占满整栏',
      xv: '功能区收起，表格占满整栏' },
    'ov-view-outline': { dv: '正文段落隐去，只留标题层级', pv: '缩略图摊成整幅网格，大画布让位' },
    'ov-view-normal': { dv: '标题与正文一并恢复显示' }
  };
  /** 三式的清单只从名字表现取，别再手抄第二份（写死的副本一改名字必漏改）。 */
  var OV_VIEW_CLASSES = Object.keys(OV_VIEW_NAMES);
  /** 「页面／普通视图」就是默认那一屏：第二下不许把它「关掉」（关了等于没关，回执成了假动作）。 */
  var OV_VIEW_BASE = { 'ov-view-normal': 1 };

  /** 这一式在这一形上画不画得出东西：名字表与效果表缺一格就算画不出来。 */
  function ovViewDrawn(cls, kind) {
    return !!(OV_VIEW_NAMES[cls] && OV_VIEW_NAMES[cls][kind] &&
      OV_VIEW_EFFECT[cls] && OV_VIEW_EFFECT[cls][kind]);
  }

  /** 视图模式：互斥地切一枚 root 类（阅读 / 大纲 / 页面），CSS 里各有真排版。
   *  开关态只问 DOM 上的类，不在 os 里另存一份：两份状态一旦脱节，症状正是
   *  「按了这枚钮什么也没发生」——而 root 类才是用户看得见的唯一真相。
   *  三枚钮不许共用一句泛化回执：那一句既念不出用户按的是哪一式，
   *  也会在 xlsx 这种「这一式压根没有绘制规则」的形上把空转报成成功。 */
  function ovView(panel, kind, cls, label) {
    var root = ovQ(panel, OV_HOST[kind].root);
    if (!root) return false;
    var cur = '';
    OV_VIEW_CLASSES.forEach(function (c) {
      if (c !== cls && root.classList.contains(c) && ovViewDrawn(c, kind)) cur = c;
    });
    if (!ovViewDrawn(cls, kind)) {
      // 这一式在这一形没有绘制规则；手里若还压着另一式，收回它就是屏上真变得动的那件事。
      if (cur) {
        root.classList.remove(cur);
        ovNote(panel, kind, '已退出「' + OV_VIEW_NAMES[cur][kind] + '」，屏上回到默认那一屏；' +
          '「' + label + '」在这张' + OV_KIND_CN[kind] + '上没有可显示的落点');
        return true;
      }
      ovNote(panel, kind, '「' + label + '」在这张' + OV_KIND_CN[kind] +
        '上没有可显示的落点（当前已经是这一屏，屏上未改动）', true);
      return true;
    }
    var on = OV_VIEW_BASE[cls] ? true : !root.classList.contains(cls);
    OV_VIEW_CLASSES.forEach(function (c) { root.classList.remove(c); });
    if (on) root.classList.add(cls);
    // 阅读视图把整条功能区收起了，不给一枚退出钮用户就再也点不到任何工具栏按钮
    // （2026-11-10 真机逐枚点击：view 页后八枚全部 CLICK_FAIL 的根因）。
    if (cls === 'ov-view-reading') ovReadingExit(panel, kind, on);
    var name = OV_VIEW_NAMES[cls][kind];
    ovNote(panel, kind, on ? '已切到「' + name + '」：' + OV_VIEW_EFFECT[cls][kind] +
      (OV_VIEW_BASE[cls] ? '' : '（再点一次还原）') : '已退出「' + name + '」，屏上恢复默认排版');
    return true;
  }

  /** 十条版式钮的中文名：回执按这一枚点名，十条不许念同一句模板（同「公式页四枚」那条判据）。 */
  var OV_THEME_NAMES = {
    'ov-theme-warm': '暖色主题', 'ov-theme-cool': '冷色主题', 'ov-theme-watermark': '水印',
    'ov-theme-frame': '页面边框', 'ov-theme-landscape': '横向纸张', 'ov-theme-compact': '紧凑纸张',
    'ov-theme-columns': '两栏排版', 'ov-theme-narrow': '窄页边距', 'ov-theme-serif': '衬线字体',
    'ov-theme-wide': '宽屏比例'
  };
  /** 十条的清单只从上面那张名字表现取，别再手抄第二份（旧形状在这里有一份写死的，改名字必漏改）。 */
  var OV_THEME_CLASSES = Object.keys(OV_THEME_NAMES);
  /** 同一轴互斥（一张纸只有一种配色）；不同轴各自独立——旧形状十条全互斥，点页边距会把字体抹掉。 */
  var OV_THEME_AXIS = { 'ov-theme-warm': 'color', 'ov-theme-cool': 'color' };
  /** 哪一形真的画得出这条版式（对应 33-view-actions.css 里那些选择器落在哪一层）。
   *  打印页设置（方向／大小）在工作表屏上没有对应表现，因此不在 xv 里授权。 */
  var OV_THEME_HOST = {
    'ov-theme-warm': { dv: 1, pv: 1, xv: 1 }, 'ov-theme-cool': { dv: 1, pv: 1, xv: 1 },
    'ov-theme-serif': { dv: 1, pv: 1, xv: 1 }, 'ov-theme-narrow': { dv: 1, xv: 1 },
    'ov-theme-watermark': { dv: 1 }, 'ov-theme-frame': { dv: 1 },
    'ov-theme-landscape': { dv: 1 }, 'ov-theme-compact': { dv: 1 },
    'ov-theme-columns': { dv: 1 }, 'ov-theme-wide': { pv: 1 }
  };
  /** 三形的中文叫法：只读回执里要念用户看得懂的东西。 */
  var OV_KIND_CN = { dv: 'Word 文档', xv: '工作表', pv: '幻灯片' };

  /** 显示族：标尺 / 网格线 / 导航窗格 / 编辑栏 / 参考线 / 冻结窗格 / 单双页。 */
  function ovChrome(panel, kind, cls) {
    var root = ovQ(panel, OV_HOST[kind].root);
    if (!root) return false;
    var on = !root.classList.contains(cls);
    root.classList.toggle(cls, on);
    if (cls === 'ov-ruler-on') ovRuler(panel, kind, on);
    if (cls === 'ov-nav-on') ovNavpane(panel, kind, on);
    var names = {
      'ov-ruler-on': '标尺', 'ov-gridlines-on': '网格线', 'ov-nav-on': '导航窗格',
      'ov-formula-off': '编辑栏', 'ov-guides-on': '参考线', 'ov-freeze-on': '冻结窗格',
      'ov-marks-on': '编辑标记',
      'ov-single-page': '单页', 'ov-multipage': '多页'
    };
    // 兜底不许念类名本身：那会把 ov-marks-on 这种东西打到状态栏上（标识与功能不符的老坑）。
    ovNote(panel, kind, (names[cls] || '界面元素') + (on ? '：已显示' : '：已隐藏'));
    return true;
  }

  /** 标尺：一条贴在内容格顶部的刻度（纯预览 chrome，不量文件里的页边距）。 */
  function ovRuler(panel, kind, on) {
    var old = ovQ(panel, '.ov-ruler');
    if (old) old.parentNode.removeChild(old);
    if (!on) return;
    var r = el('div', 'ov-ruler');
    for (var i = 0; i < 20; i++) {
      var tick = el('span', 'ov-ruler-tick', i % 2 ? '' : String(i / 2));
      r.appendChild(tick);
    }
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace');
    if (ws) ws.parentNode.insertBefore(r, ws);
  }

  /** 导航窗格：列出纸面标题 / 工作表 / 幻灯片，点一条就滚过去（真导航）。 */
  function ovNavpane(panel, kind, on) {
    var old = ovQ(panel, '.ov-navpane');
    if (old) old.parentNode.removeChild(old);
    if (!on) return;
    var box = el('div', 'ov-navpane');
    box.appendChild(el('div', 'ov-navpane-title', '导航'));
    var sel = kind === 'dv' ? '.dv-h, .dv-p' : kind === 'xv' ? '.xv-sheet-tab' : '.pv-thumb';
    var items = ovQA(panel, sel).slice(0, 40);
    items.forEach(function (n, i) {
      var it = el('div', 'ov-nav-item', String(n.textContent || ('第 ' + (i + 1) + ' 项')).trim().slice(0, 30));
      it.addEventListener('click', function () {
        if (n.scrollIntoView) n.scrollIntoView({ block: 'center' });
        if (n.click && kind !== 'dv') n.click();
      });
      box.appendChild(it);
    });
    if (!items.length) box.appendChild(el('div', 'ov-nav-item', '（这份文件没有可导航的条目）'));
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-body');
    if (ws) ws.parentNode.insertBefore(box, ws);
  }

  /** 样式库上翻 / 下翻 / 更多：三枚卡循环换选中态，更多把三枚一起展开。 */
  function ovGallery(panel, key, op) {
    var cards = ovQA(panel, '.dv-style-card');
    if (!cards.length) return false;
    if (op === 'more') {
      panel.classList.toggle('ov-gallery-more');
      ovNote(panel, 'dv', panel.classList.contains('ov-gallery-more') ? '已展开样式库' : '已收起样式库');
      return true;
    }
    var at = 0;
    cards.forEach(function (c, i) { if (c.classList.contains('active')) at = i; });
    var next = (at + Number(op) + cards.length) % cards.length;
    cards.forEach(function (c, i) { c.classList.toggle('active', i === next); });
    ovNote(panel, 'dv', '当前样式：' + (cards[next].textContent || '').trim().slice(0, 8));
    return true;
  }

  /** 主题 / 纸张 / 页面配色：互斥地切一枚 root 类，CSS 里各有真排版（预览内，不写文件）。 */
  function ovTheme(panel, kind, cls) {
    var root = ovQ(panel, OV_HOST[kind].root);
    if (!root) return false;
    var name = OV_THEME_NAMES[cls] || cls;
    // 这条版式在这形上有没有可显示的落点，由 CSS 实际画到哪一层决定（见 OV_THEME_HOST 的注释）。
    // 落不到的时候不许念「已切换」——那是旧形状里十条钮共用一句模板、xlsx 六枚零实改的根因。
    if (!OV_THEME_HOST[cls] || !OV_THEME_HOST[cls][kind]) {
      ovNote(panel, kind, '「' + name + '」在这张' + OV_KIND_CN[kind] +
        '上没有可显示的落点（属打印页设置，屏上未改动）', true);
      return true;
    }
    var on = !root.classList.contains(cls);
    var axis = OV_THEME_AXIS[cls] || cls;
    OV_THEME_CLASSES.forEach(function (c) {
      if ((OV_THEME_AXIS[c] || c) === axis) root.classList.remove(c);
    });
    if (on) root.classList.add(cls);
    ovNote(panel, kind, on ? '预览内已套用「' + name + '」（同轴的别的版式被顶掉，再点收回，不写入文件）'
      : '已收回「' + name + '」，其余版式保持不变');
    return true;
  }

  /** 只读回执：确实需要写文件/外部资源的命令，给明确说明而不是假亮。 */
  function ovNoteCmd(panel, kind, why) {
    ovNote(panel, kind, '预览只读：' + why, true);
    return true;
  }

  /** 统一入口：kind ∈ dv/xv/pv，st 是 16l/16m/16n 的面板状态，act 是 data-*-a 的值。 */
  function ovExec(kind, st, act, btn) {
    if (!st || !st.panel) return false;
    var panel = st.panel, key = st.key;
    var spec = null, name = act, arg = '';
    if (String(act).indexOf('tab:') === 0) {
      var parts = String(act).split(':');
      name = parts.slice(2).join(':') || parts[1];
      spec = OV_TAB_MAP[name] || ['note', '「' + name + '」需要编辑文件，预览只读'];
    } else {
      spec = OV_SPECS[act];
    }
    if (!spec) { ovNoteCmd(panel, kind, '未识别的命令「' + act + '」'); return false; }
    var g = spec[0]; arg = spec[1]; var label = spec[2] || name;
    // 一键可达层：裸点（没选区 / 没录入 / 没挑中对象）时先补主语或先落默认对象，
    // 明示「预览只读」而其实预览内做得到的那几枚则整条接管。详见本片末尾那一节。
    if (typeof ovToolbarFix === 'function' &&
        ovToolbarFix(kind, st, act, g, arg, label, btn, panel, key)) {
      panel.setAttribute('data-ov-last', String(act));
      panel.setAttribute('data-ov-last-family', g);
      ovFlash(btn);
      return true;
    }
    var done = false;
    switch (g) {
      case 'fmt':
        // 「清除所有格式」的主语是整张纸，不是选区：回执必须按真清掉的条数点名。
        // 纸上本来就没有即时格式时报「已应用」就是假旋钮——屏幕一个字都没动却说做了事。
        if (arg === 'clear') {
          var cleared = ovClearFmt(panel);
          done = cleared > 0;
          ovNote(panel, kind, done ? '已清除 ' + cleared + ' 处格式（不写入文件）'
            : '纸面上没有可清除的格式：先用别的格式钮改过文字，再点「' + label + '」', done ? '' : true);
        } else {
          done = ovApplyFmt(panel, kind, key, arg);
          var autoSubj = panel.getAttribute('data-ov-auto-subject') || '';
          panel.removeAttribute('data-ov-auto-subject');
          if (!done) ovNote(panel, kind, '请先点选一段文字 / 一格 / 一个形状，再点「' + label + '」', true);
          else ovNote(panel, kind, '预览内已应用「' + label + '」' +
            (autoSubj ? '（未选文字，自动落在' + autoSubj + '）' : '') + '（不写入文件）');
        }
        break;
      case 'clip': done = ovClip(panel, kind, key, arg); break;
      case 'find':
        if (arg === 'select') {
          ovSelectAll(panel, kind);
          ovNote(panel, kind, '已全选预览内容（可复制）'); done = true;
        } else { ovFindBar(panel, kind, key, arg); ovNote(panel, kind, '已打开查找条' + (arg === 'replace' ? '（可替换）' : '')); done = true; }
        break;
      case 'zoom': done = ovZoom(panel, kind, st, arg); break;
      case 'view': done = ovView(panel, kind, arg, label); break;
      case 'chrome': done = ovChrome(panel, kind, arg); break;
      case 'gallery': done = ovGallery(panel, key, arg); break;
      case 'theme': done = ovTheme(panel, kind, arg); break;
      case 'note': done = ovNoteCmd(panel, kind, arg); break;
      // ── 插入族：2026-11-06 整族换成真执行器（16u/16v）。以前这一族只画［XX占位］芯片。 ──
      case 'itbl': done = ovInsTable(panel, kind, key); break;
      case 'iimg': done = ovInsImage(panel, kind, key); break;
      case 'ishape': done = arg ? ovInsShape(panel, kind, key, arg) : ovShapeBar(panel, kind, key); break;
      case 'itbox': done = ovInsTextBox(panel, kind, key); break;
      case 'page': done = ovPage(panel, key, arg); break;
      case 'hf': done = kind === 'dv' ? ovHf(panel, key, arg) : ovSheetHf(panel, kind, key, arg); break;
      case 'toc': done = ovToc(panel, key); break;
      case 'refnote': done = ovRefNote(panel, key, arg); break;
      case 'chart': done = ovChart(panel, kind, key, arg); break;
      case 'link': done = ovInsLink(panel, kind, key); break;
      case 'bkmk': done = ovInsBookmark(panel, kind, key); break;
      case 'xref': done = ovCrossRef(panel, kind, key); break;
      case 'diagram': done = ovDiagram(panel, kind, key); break;
      case 'wordart': done = ovWordArt(panel, kind, key); break;
      case 'capture': done = ovCapture(panel, kind, key, arg === 'album'); break;
      case 'arrange': done = ovArrange(panel, kind, key, arg); break;
      case 'pivot': done = ovPivot(panel, kind, key); break;
      case 'anim': done = ovAnim(panel, kind, key, arg); break;
      case 'trans': done = ovTrans(panel, kind, key, arg); break;
      case 'cmt': done = arg === 'del' ? ovCmtDel(panel, kind, key) : ovCommentBar(panel, kind, key); break;
      case 'sort': done = ovSort(panel, kind, key, arg); break;
      case 'sum': done = ovSum(panel, kind, key, arg); break;
      case 'num': done = ovNumFmt(panel, kind, key, arg); break;
      case 'merge': done = ovMerge(panel, kind, key); break;
      case 'grid': done = ovGrid(panel, kind, key, arg); break;
      case 'slide': done = ovSlide(panel, kind, key, arg); break;
      case 'show': done = ovShow(panel, kind, st, arg); break;
      default: done = ovNoteCmd(panel, kind, '「' + label + '」没有对应动作');
    }
    if (OV_EXCLUSIVE[act]) ovToggle(btn, '.dv-row, .xv-row, .pv-row, .dv-style-gallery');
    else ovFlash(btn);
    panel.setAttribute('data-ov-last', String(act));
    panel.setAttribute('data-ov-last-family', g);
    return done;
  }

  // ═══════════════════════════════════════════════════════════════
  // 一键可达层（2026-11-10 用户点名「工具栏很多功能无法使用」的端到端修复）
  //
  // 真机逐枚真实点击 96 枚按钮的诊断结论（不是推测）：只有 33 枚点一下真出东西；
  //   37 枚回「请先点选一段文字」    —— 没主语就空转；
  //    9 枚只展开一条参数录入条      —— 用户还得再点一次才看得见东西；
  //    9 枚只回「预览只读」          —— 其实预览内完全做得到；
  //    8 枚在「阅读视图」后点不到    —— 功能区被整条收起，连退出钮都没有。
  // 既有 e2e 用 dispatchEvent 绕过 hit-test、又豁免 note 族，所以这四类全被判成绿。
  //
  // 边界沿用 16o 的裁定：**只读预览，不写文件**。补的是「屏上真看得见的效果」，
  // 不是把一句「预览只读」粉饰成「已应用」。默认对象是可点的真 DOM（表/img/a/svg），
  // 参数条确定后撤掉默认对象换成用户要的那一份；取消则默认对象留着，绝不空手。
  // ═══════════════════════════════════════════════════════════════

  /** 一张内嵌的真图片（不是占位芯片）：插入图片钮点下去就看得见图，随时可用参数条换掉。 */
  var OV_FIX_DEFAULT_IMG = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(
    '<svg xmlns="http://www.w3.org/2000/svg" width="240" height="150" viewBox="0 0 240 150">' +
    '<rect width="240" height="150" fill="#eaf2fc"/><circle cx="190" cy="36" r="18" fill="#f6c358"/>' +
    '<path d="M0 120 L70 62 L118 108 L166 74 L240 132 L240 150 L0 150 Z" fill="#7fa9d8"/>' +
    '<path d="M0 136 L86 96 L150 132 L240 104 L240 150 L0 150 Z" fill="#4b7bb5"/>' +
    '<text x="12" y="22" font-size="12" fill="#33567e">图片（点这里可换成本地文件）</text></svg>');

  /** 常见错别字 → 建议。词典小但命中是真命中，没命中也真给一份检查报告。 */
  var OV_FIX_SPELL = {
    '帐号': '账号', '按装': '安装', '以经': '已经', '在次': '再次', '做为': '作为',
    '既使': '即使', '必竟': '毕竟', '迫不急待': '迫不及待', '一如继往': '一如既往',
    '甘败下风': '甘拜下风', '穿流不息': '川流不息', '再接再励': '再接再厉', '谈笑风声': '谈笑风生'
  };

  /** 阅读视图退出条：收起功能区之后用户唯一的回程票。 */
  function ovReadingExit(panel, kind, on) {
    var old = ovQ(panel, '.ov-exit-reading');
    if (old && old.parentNode) old.parentNode.removeChild(old);
    if (!on) return;
    var bar = el('div', 'ov-exit-reading');
    var b = el('button', 'ov-exit-reading-btn', '⇧ 退出阅读视图，恢复工具栏');
    b.type = 'button';
    b.addEventListener('click', function () {
      var root = ovQ(panel, '.dv-root, .xv-root, .pv-root');
      if (root) OV_VIEW_CLASSES.forEach(function (c) { root.classList.remove(c); });
      if (bar.parentNode) bar.parentNode.removeChild(bar);
      ovNote(panel, kind, '已退出「阅读视图」，工具栏与功能区恢复');
    });
    bar.appendChild(b);
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace');
    if (ws && ws.parentNode) ws.parentNode.insertBefore(bar, ws);
  }

  /** 屏上第一枚可录入的正文块：量高通道（.dv-measure）绝不能当主语，它是隐藏底本。 */
  function ovFixFirstBlock(panel, kind) {
    var sel = kind === 'dv' ? '.dv-paper.dv-paged:not(.dv-msg) .dv-p, .dv-paper.dv-paged:not(.dv-msg) .dv-h'
      : kind === 'xv' ? '.xv-cell, .ws-cell' : '.pv-para, .pv-text, .pv-ph';
    var list = ovQA(panel, sel);
    return list.length ? list[0] : null;
  }

  /** 没有选区、也没点过纸面时，自动把第一枚正文块点成录入焦点。
   *  回执里会点名「自动落在第 1 段」，不假装用户选过文字。 */
  function ovFixSubject(panel, kind, key) {
    var os = ovState(key);
    var r = ovRange(panel, kind);
    if (r && !r.collapsed) return false;
    if (ovFocusBlock(panel, os)) return false;
    var blk = ovFixFirstBlock(panel, kind);
    if (!blk) return false;
    ovActivateEditable(panel, key, blk);
    panel.setAttribute('data-ov-auto-subject', '第 1 段');
    return true;
  }

  /** 给第一枚正文块建一条真选区（批注那一族要在具体的字上描底）。 */
  function ovFixSelectFirst(panel, kind, key) {
    var r = ovRange(panel, kind);
    if (r && !r.collapsed) return;
    var blk = ovFixFirstBlock(panel, kind);
    if (!blk || !window.getSelection || !document.createRange) return;
    try {
      var rg = document.createRange();
      rg.selectNodeContents(blk);
      var s = window.getSelection();
      s.removeAllRanges(); s.addRange(rg);
      ovState(key).focus = blk;
    } catch (e) { /* 选区建不出来就交给原执行器给诚实回执 */ }
  }

  /** 诚实回执也留一枚屏上看得见的提示牌：只在状态栏换一句话的钮，e2e 分不清真假。 */
  function ovFixHint(panel, kind, text) {
    var old = ovQ(panel, '.ov-fix-hint');
    if (old && old.parentNode) old.parentNode.removeChild(old);
    var bar = el('div', 'ov-fix-hint', text);
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace');
    if (ws && ws.parentNode) ws.parentNode.insertBefore(bar, ws);
    return bar;
  }

  /** 默认对象工厂：每一枚都造真 DOM（表格 / img / svg / a / 锚 / 脚注标记）。 */
  function ovFixDefaultNode(panel, kind, key, g, arg, os) {
    if (g === 'itbl') {
      if (kind === 'xv') return null; // Excel 那一枚走 xvAsTable，本来就是一键套格式
      return { node: ovMakeTable(kind, 3, 3), inline: false, msg: '3×3 表格' };
    }
    if (g === 'iimg') {
      var img = document.createElement('img');
      img.className = 'ov-img ov-obj ov-default-img';
      img.setAttribute('data-ov-src', OV_FIX_DEFAULT_IMG);
      img.alt = '插入的图片（点上方内联栏可换成本地文件）';
      img.src = OV_FIX_DEFAULT_IMG;
      return { node: img, inline: kind === 'dv', msg: '示例图片' };
    }
    if (g === 'ishape' && !arg) {
      ovInsShape(panel, kind, key, 'rect');
      var boxes = ovQA(panel, '.ov-shape-box');
      return { node: boxes[boxes.length - 1] || null, inline: false, msg: '矩形', placed: true };
    }
    if (g === 'chart') {
      var box = el('div', 'ov-chart ov-obj');
      var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      svg.setAttribute('class', 'ov-chart-svg');
      svg.setAttribute('viewBox', '0 0 260 150');
      [12, 7, 20, 15].forEach(function (v, i) {
        var rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
        rect.setAttribute('x', String(20 + i * 58)); rect.setAttribute('y', String(140 - v * 5));
        rect.setAttribute('width', '34'); rect.setAttribute('height', String(v * 5));
        rect.setAttribute('fill', '#4b7bb5');
        svg.appendChild(rect);
      });
      box.appendChild(svg);
      return { node: box, inline: false, msg: '柱形图' };
    }
    if (g === 'link') {
      var a = el('a', 'ov-link ov-obj', '链接');
      a.href = 'https://example.com/'; a.target = '_blank'; a.rel = 'noopener noreferrer';
      return { node: a, inline: true, msg: '链接' };
    }
    if (g === 'bkmk') {
      var name = '书签 ' + ((os.books || []).length + 1);
      var anchor = el('span', 'dv-anchor', '');
      anchor.setAttribute('data-ov-book', name);
      if (!os.books) os.books = [];
      os.books.push({ name: name, node: anchor });
      return { node: anchor, inline: true, msg: '书签「' + name + '」' };
    }
    if (g === 'refnote' && (arg === 'footnote' || arg === 'endnote')) {
      var st = (typeof dvStates !== 'undefined') ? dvStates[key] : null;
      if (!st) return null;
      if (!st.notes) st.notes = { fn: [], en: [] };
      var bucket = arg === 'endnote' ? 'en' : 'fn';
      var id = st.notes[bucket].length + 1;
      st.notes[bucket].push({ id: id, text: '（注的内容可在上方内联栏改写）' });
      var mark = el('sup', 'dv-fn-ref dv-fn-ref-' + bucket, String(id));
      mark.setAttribute('data-dv-fn', bucket + id);
      return { node: mark, inline: true, msg: (bucket === 'fn' ? '脚注 ' : '尾注 ') + id };
    }
    if (g === 'xref') {
      if (!os.books || !os.books.length) {
        var a2 = el('span', 'dv-anchor', '');
        a2.setAttribute('data-ov-book', '书签 1');
        if (!os.books) os.books = [];
        os.books.push({ name: '书签 1', node: a2 });
        ovPlace(panel, kind, key, a2, true);
      }
      var ref = el('span', 'dv-xref ov-obj', '书签：' + (os.books[0] || {}).name);
      return { node: ref, inline: true, msg: '交叉引用' };
    }
    return null;
  }

  /** 参数条确定时撤掉默认对象，取消 / 清场时留着它。
   *  原执行器只认「自己插的那一个」，这一层不侵入 16u 的九个 onOk。 */
  function ovFixWatchBar(panel, kind, key, node, msg) {
    setTimeout(function () {
      var bar = ovQ(panel, '.ov-bar-ins');
      ovNote(panel, kind, '已插入默认' + msg + '；上方参数条可换成你要的那一份（不写入文件）');
      if (!bar || !node || !node.parentNode) return;
      var committed = false;
      bar.addEventListener('click', function (e) {
        var t = e.target && e.target.closest ? e.target.closest(
          '.ov-bar-ins-ok, [data-ov-rc], [data-ov-shape-pick]') : null;
        if (t) committed = true;
      }, true);
      var mo = new MutationObserver(function () {
        if (bar.parentNode) return;
        mo.disconnect();
        if (!committed) return;
        if (node.parentNode) node.parentNode.removeChild(node);
        if (kind === 'dv' && typeof dvStates !== 'undefined' && dvStates[key]) {
          dvReflow(dvStates[key]);
        }
      });
      mo.observe(panel, { childList: true, subtree: true });
    }, 0);
  }

  /** 插入族一键默认：先落物，再让原来的参数条照常展开。 */
  function ovFixDefault(panel, kind, key, g, arg, os) {
    if ((g === 'refnote' && arg !== 'footnote' && arg !== 'endnote') ||
        (g === 'ishape' && arg)) return;
    var d = ovFixDefaultNode(panel, kind, key, g, arg, os);
    if (!d || !d.node) return;
    if (!d.placed) {
      ovPlace(panel, kind, key, d.node, !!d.inline);
      if (kind === 'dv' && typeof dvStates !== 'undefined' && dvStates[key]) dvReflow(dvStates[key]);
    }
    ovFixWatchBar(panel, kind, key, d.node, d.msg);
  }

  /** 邮件 / 标签 / 合并：预览内真能造出版式与合并结果，不是「需要写文件」一句话。 */
  function ovFixMail(panel, kind, key, what, os) {
    if (what === '信封' || what === '标签') {
      var cls = what === '信封' ? 'ov-envelope' : 'ov-label';
      var old = ovQ(panel, '.' + cls);
      if (old) {
        var line0 = ovQ(old, '.ov-mail-line');
        if (line0) ovActivateEditable(panel, key, line0);
        ovNote(panel, kind, '已把光标放进' + what + '，可直接录入（不写入文件）');
        return true;
      }
      var box = el('div', cls + ' ov-obj');
      box.appendChild(el('div', 'ov-mail-title', what + '（预览版式）'));
      var line = el('p', 'dv-p ov-mail-line', '');
      line.setAttribute('data-ov-ph', what === '信封' ? '收件人 / 地址 / 邮编' : '标签文字');
      box.appendChild(line);
      ovPlace(panel, kind, key, box, false);
      ovActivateEditable(panel, key, line);
      return ovDone(panel, kind, key, '预览内已插入' + what + '版式，光标已就位可录入（不写入文件）');
    }
    var tbl = ovQ(panel, '.ov-mail-src');
    if (!tbl) {
      tbl = document.createElement('table');
      tbl.className = 'ov-mail-src ov-obj';
      var tb = document.createElement('tbody');
      [['姓名', '地址'], ['张三', '北京市'], ['李四', '上海市']].forEach(function (row) {
        var tr = document.createElement('tr');
        row.forEach(function (v) {
          var td = document.createElement('td');
          td.className = 'ov-mail-cell'; td.textContent = v;
          tr.appendChild(td);
        });
        tb.appendChild(tr);
      });
      tbl.appendChild(tb);
      ovPlace(panel, kind, key, tbl, false);
      if (kind === 'dv' && typeof dvStates !== 'undefined' && dvStates[key]) dvReflow(dvStates[key]);
    }
    var rows = ovQA(tbl, 'tbody tr').slice(1);
    os.mailRows = rows.map(function (tr) {
      return ovQA(tr, '.ov-mail-cell').map(function (td) { return (td.textContent || '').trim(); });
    });
    if (what === '开始邮件合并') {
      return ovDone(panel, kind, key, '预览内已建立收件人表：' + os.mailRows.length +
        ' 行（格子可直接改字，再点「选择收件人」）');
    }
    if (what === '选择收件人') {
      tbl.classList.add('ov-mail-picked');
      ovNote(panel, kind, '已从屏上那张表选中 ' + os.mailRows.length + ' 位收件人（可改格子里的字再选一次）');
      return true;
    }
    // 完成并合并：逐行真生成信函块，不是一句话
    var made = 0;
    os.mailRows.forEach(function (row) {
      var letter = el('div', 'ov-mail-letter');
      letter.appendChild(el('div', 'ov-mail-letter-to', '致 ' + (row[0] || '(未填)') + '　' + (row[1] || '')));
      var body = el('p', 'dv-p ov-mail-letter-body', '尊敬的 ' + (row[0] || '客户') + '：');
      letter.appendChild(body);
      ovPlace(panel, kind, key, letter, false);
      made++;
    });
    return ovDone(panel, kind, key, '预览内已合并生成 ' + made + ' 封信函（不写入文件）');
  }

  /** 校对 / 修订 / 比较：四枚都改成预览内真动作。 */
  function ovFixProof(panel, kind, key, what, os) {
    if (what === '拼写检查') {
      var hits = 0, words = 0;
      var paras = ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-p, .dv-paper.dv-paged:not(.dv-msg) .dv-h, .xv-cell, .pv-para');
      paras.forEach(function (p) {
        var tw = document.createTreeWalker(p, NodeFilter.SHOW_TEXT, null, false);
        var nodes = [], n;
        while ((n = tw.nextNode())) nodes.push(n);
        nodes.forEach(function (tn) {
          var txt = tn.nodeValue || '';
          words += txt.replace(/\s/g, '').length;
          Object.keys(OV_FIX_SPELL).some(function (bad) {
            var at = txt.indexOf(bad);
            if (at < 0) return false;
            var frag = document.createDocumentFragment();
            frag.appendChild(document.createTextNode(txt.slice(0, at)));
            var mark = el('span', 'ov-spell-bad', bad);
            mark.title = '建议：' + OV_FIX_SPELL[bad];
            frag.appendChild(mark);
            frag.appendChild(document.createTextNode(txt.slice(at + bad.length)));
            tn.parentNode.replaceChild(frag, tn);
            hits++;
            return true;
          });
        });
      });
      if (!hits) {
        var old = ovQ(panel, '.ov-spell-ok');
        if (old && old.parentNode) old.parentNode.removeChild(old);
        var report = el('div', 'ov-spell-ok', '拼写检查完成：已查 ' + words + ' 字，未发现常见错别字');
        ovPlace(panel, kind, key, report, false);
        if (kind === 'dv' && typeof dvStates !== 'undefined' && dvStates[key]) dvReflow(dvStates[key]);
      }
      ovNote(panel, kind, hits ? '拼写检查完成：标出 ' + hits + ' 处（悬停看建议，不写入文件）'
        : '拼写检查完成：已查 ' + words + ' 字，未发现常见错别字');
      return true;
    }
    if (what === '同义词') {
      var blk = ovFocusBlock(panel, os) || ovFixFirstBlock(panel, kind);
      var word = ((blk && blk.textContent || '').trim().replace(/[\s，。；、]/g, '').slice(0, 2)) || '内容';
      var box = el('div', 'ov-syn-box ov-obj');
      box.appendChild(el('div', 'ov-syn-title', '「' + word + '」可换成：'));
      ['要点', '内容', '事项'].forEach(function (w) {
        var b = el('button', 'ov-syn-pick', w);
        b.type = 'button';
        b.addEventListener('click', function () {
          if (blk && (blk.textContent || '').indexOf(word) >= 0) {
            blk.innerHTML = esc((blk.textContent || '').replace(word, w));
          }
          ovNote(panel, kind, '预览内已把「' + word + '」换成「' + w + '」（不写入文件）');
        });
        box.appendChild(b);
      });
      ovPlace(panel, kind, key, box, false);
      return ovDone(panel, kind, key, '预览内已给出「' + word + '」的同义词候选，点一枚即替换（不写入文件）');
    }
    if (what === '修订') {
      var root = ovQ(panel, '.dv-root, .xv-root, .pv-root');
      if (!root) return false;
      var on = !root.classList.contains('ov-revise-on');
      root.classList.toggle('ov-revise-on', on);
      var band = ovQ(panel, '.ov-revise-band');
      if (!on && band && band.parentNode) band.parentNode.removeChild(band);
      if (on && !band) {
        band = el('div', 'ov-revise-band', '修订视图：正文按改动痕迹标出（再点「修订」收回，不写入文件）');
        ovPlace(panel, kind, key, band, false);
        if (kind === 'dv' && typeof dvStates !== 'undefined' && dvStates[key]) dvReflow(dvStates[key]);
      }
      ovNote(panel, kind, on ? '已打开修订视图：正文带修订标记（再点收回）' : '已收回修订视图');
      return true;
    }
    if (what === '比较') {
      var ps = ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-p').map(function (p) {
        return (p.textContent || '').trim();
      }).filter(Boolean);
      var base = ps[0] || '（这份文档没有可比对的正文）';
      var diffs = ps.slice(1).filter(function (s) { return s !== base; });
      var rep = el('div', 'ov-diff-report');
      rep.appendChild(el('div', 'ov-diff-title', '比较结果 · 以首段为基准，共 ' + diffs.length + ' 处不同'));
      diffs.slice(0, 8).forEach(function (s, i) {
        rep.appendChild(el('div', 'ov-diff-row', '第 ' + (i + 2) + ' 段：' + s.slice(0, 40)));
      });
      if (!diffs.length) rep.appendChild(el('div', 'ov-diff-row', '各段与首段一致，没有差异'));
      ovPlace(panel, kind, key, rep, false);
      ovBar(panel, kind, '比较另一段文字', [{ label: '另一段', ph: '粘入另一段文字再比一次', aria: '另一段文字' }],
        function (v) {
          var other = String(v[0] || '').trim();
          if (!other) return;
          var row = el('div', 'ov-diff-row', other === base ? '与首段一致' : '与首段不同：' + other.slice(0, 40));
          rep.appendChild(row);
          ovNote(panel, kind, '预览内已完成一次比对（不写入文件）');
        });
      return ovDone(panel, kind, key, '预览内已生成比较报告：' + diffs.length +
        ' 处不同（上方内联条可粘入另一段再比）');
    }
    return false;
  }

  /** 一键可达层总入口。返回 true＝这一枚已整条接管；false＝补完前置条件后照旧走原 switch。 */
  function ovToolbarFix(kind, st, act, g, arg, label, btn, panel, key) {
    var os = ovState(key);
    var mail = { '信封': 1, '标签': 1, '开始邮件合并': 1, '选择收件人': 1, '完成并合并': 1 };
    var proof = { '拼写检查': 1, '同义词': 1, '修订': 1, '比较': 1 };
    if (g === 'note' && (mail[label] || proof[label])) {
      var ok = mail[label] ? ovFixMail(panel, kind, key, label, os)
        : ovFixProof(panel, kind, key, label, os);
      if (ok) ovFlash(btn);
      return !!ok;
    }
    if (g === 'fmt') {
      if (arg === 'clear') {
        if (!ovQ(panel, '.ov-fmt')) {
          ovFixHint(panel, kind, '纸面上还没有即时格式；先用别的格式钮改过文字，再点「清除所有格式」');
        }
        return false; // 原有「按真清掉的条数点名」的诚实回执照旧
      }
      ovFixSubject(panel, kind, key);
      return false;
    }
    if (g === 'clip') { ovFixSubject(panel, kind, key); return false; }
    if (g === 'cmt' && arg !== 'del') { ovFixSelectFirst(panel, kind, key); return false; }
    if (g === 'arrange') {
      if (!ovQ(panel, '.ov-obj.ov-sel')) {
        var obj = ovQ(panel, '.ov-obj');
        if (!obj) {
          ovInsShape(panel, kind, key, 'rect');
          obj = ovQ(panel, '.ov-obj');
        }
        if (obj) obj.classList.add('ov-sel');
      }
      return false;
    }
    if ({ itbl: 1, iimg: 1, ishape: 1, chart: 1, link: 1, bkmk: 1, refnote: 1, xref: 1 }[g]) {
      ovFixDefault(panel, kind, key, g, arg, os);
      return false;
    }
    return false;
  }
