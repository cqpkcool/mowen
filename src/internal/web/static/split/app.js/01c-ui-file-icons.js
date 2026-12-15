  // ============================================================ 目录浏览的行图标（两处共用一枚构造器）
  //
  // 为什么只许有一枚：dock「文件」面板与节点弹窗里的模板库目录树是**同一个形状的两处出口**
  // （2026-10-24 裁定「两处都改」）。上一轮两处各画各的，画出了两种目录盒（dock 13.33×12、模板树 12.4×9.2），
  // 模板那枚干脆是行内文字 `<>`。而这一族最容易坏恰恰坏在「画的是什么」上——上一轮那两枚 SVG 的 d
  // 整对互换了（目录画成一页纸、文件画成宽盒），量盒子的判据照旧全绿，屏幕上却是两行文件。
  // 所以轮廓、分类、颜色三处各自只留一个出处，两处宿主都从这里取。
  //
  // 尺寸的分工是硬的：盒子归 CSS（style.css/03 的 `.file-item .fname .ic-svg`、style.css/27 的
  // `.rtp-ico svg`），SVG 上不写 width/height——两处都写就是两把尺子，改一处就会量出 16 而画出 14。

  /** 目录轮廓：带左上提手的宽盒。getBBox 量出来 13.33×12（比 1.111，宽大于高），按 24 格标准图标 ÷1.5 画进 16 格。 */
  var MOWEN_ICON_DIR_BODY = '<path d="M14.667 12.667a1.333 1.333 0 0 1-1.333 1.333H2.667a1.333 1.333 0 0 1-1.333-1.333V3.333a1.333 1.333 0 0 1 1.333-1.333h3.333l1.333 2h6a1.333 1.333 0 0 1 1.333 1.333z"/>';

  /** 文件轮廓：右上角折角的竖页。getBBox 量出来 10.67×13.33（比 0.8，高大于宽）；折痕单独一条 path，与页身共用一次描边。 */
  var MOWEN_ICON_FILE_BODY = '<path d="M8.667 1.333H4a1.333 1.333 0 0 0-1.333 1.333v10.667A1.333 1.333 0 0 0 4 14.667h8a1.333 1.333 0 0 0 1.333-1.333V6z"/>'
    + '<path d="M8.667 1.333V6h4.667"/>';

  // 染色只出类名，色值住在 style.css/03 那四条 .ic-tint-* 规则里——这里再抄一份十六进制就是第二个出处
  // （围栏 `src/internal/web/static_ui_icon_fence_test.go` 判据④量的就是「app.js 里一支色号都不许出现」）。
  // 三支色**逐枚采自用户 2026-10-24 给的那张 IDEA 截图**（296×363，取饱和像素的色值直方图，
  // 平涂芯才是图标本体：蓝 n=557、黄 n=271、绿 n=16；n 越大越接近整枚图标）。
  // 截图里没有第四支有依据的色，所以表外一律 ic-tint-plain（念 --text），不做没有来源的配色。
  /** 脚本类 → 黄（IDEA 的 JS 徽标那一档）。 */
  var MOWEN_ICON_TINT_SCRIPT_RE = /\.(m?js|cjs|jsx|ts|tsx|go|py|java|kt|rs|c|h|cpp)$/i;
  /** 网页/标记类 → 绿（IDEA 那个绿色 `<>` 那一档）。 */
  var MOWEN_ICON_TINT_WEB_RE = /\.(html?|xml|vue|svelte|md)$/i;
  /** 样式类 → 与目录同一支蓝：截图里 CSS 徽标与文件夹落在同一个蓝簇，靠形状（页 vs 盒）区分，不靠再编一支蓝。 */
  var MOWEN_ICON_TINT_STYLE_RE = /\.(css|scss|less|sass)$/i;

  /**
   * 名字 → 染色类名。
   * 契约：isDir 优先（目录一律蓝，扩展名不参与）；文件按扩展名查那三张表，落表外给 ic-tint-plain。
   * extHint 只给「名字本身没有扩展名、但类型是确定的」那一处用——模板库的叶子是 HTML 模板，
   * 行上念的是模板标题（「简历模板A」这种没有后缀的名字），调用方补一句 'html' 才染得上绿。
   */
  function mowenIconTintClass(name, isDir, extHint) {
    if (isDir) return 'ic-tint-blue';
    var n = String(name || '');
    if (extHint && !/\.[A-Za-z0-9]+$/.test(n)) n = n + '.' + extHint;
    if (MOWEN_ICON_TINT_SCRIPT_RE.test(n)) return 'ic-tint-yellow';
    if (MOWEN_ICON_TINT_WEB_RE.test(n)) return 'ic-tint-green';
    if (MOWEN_ICON_TINT_STYLE_RE.test(n)) return 'ic-tint-blue';
    return 'ic-tint-plain';
  }

  /**
   * 造一行条目的图标 markup（目录或文件），两处宿主共用。
   * 契约：返回的是 `<svg>` 整枚，宿主只管把它塞进名字前面；盒子尺寸与透明度由宿主那条 CSS 定。
   * 图标**不吃选中色**：染色类把 color 钉在 svg 自己身上，所以 `.sel` 那一条改的是名字，
   * 图标只把 opacity 从 .75 提到 1（IDEA 就是这个行为——选中时类型色不丢，否则一选中所有类型信息全没）。
   */
  function mowenRowIcon(name, isDir, extHint) {
    return '<svg class="i-svg ic-svg ' + mowenIconTintClass(name, isDir, extHint) +
      '" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">' +
      (isDir ? MOWEN_ICON_DIR_BODY : MOWEN_ICON_FILE_BODY) + '</svg>';
  }

  /** 树缩进一步的宽度（px）：indent 的步长只此一处（模板库那棵树经 window.mowenTreeIndent 取同一个数，
   *  两处各写一份＝同一个形状在两张脸上又长出两种缩进）。 */
  var MOWEN_TREE_INDENT = 14;

  // ── 树那枚三角（2026-10-25 用户裁定「右边的树型改成图三那种」）──
  // 与上面那两枚行图标同一条理由：dock「文件」面板（app.js/07a）与节点弹窗里的模板库树
  // （agentloop.js/04a）是同一个形状的两处出口，三角只能有一枚出处。
  // 「开合」不换 d、只换外层那一枚类（.ftw-open 转 90°）：两条 d 各画一枚的话，
  // 「收起」与「展开」就成了两个图标，改一处另一处照旧，屏幕上是两种三角。
  /** 目录行的三角；文件（叶子）给一枚**同宽**的空位——没有它，文件行的图标就比目录行左移一格。 */
  function mowenTreeTwisty(isDir, open) {
    if (!isDir) return '<span class="ftw ftw-leaf"></span>';
    return '<span class="ftw' + (open ? ' ftw-open' : '') + '">' +
      '<svg class="ft-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">' +
      '<path d="M6 3.5L10.5 8L6 12.5"/></svg></span>';
  }

  // ── 工具树那一族的行图标（2026-10-30：四处三级树换成 dock 文件树那种扁行）──
  // 与上面目录/文件那两枚同一条规矩：**形状与类名只在这里出，尺寸归 CSS**（style.css/01 的
  // .cap-ico / .cap-ico-sm）。四处宿主里 13（能力自检）与 14c（配置/角色预设/全局默认）各画一遍的话，
  // 同一个「文档与办公」会在两张窗上长出两个字形——这正是上一轮目录图标对调过一次的那种坏。
  // 键与 TOOL_TREE 的 key 一一对应（doc/design/av/browser/desktop/perceive/ops/wechat/other），
  // 表里没有的键落 other：运行时分组可能来自插件扩展，漏一个就可能整类无图标。
  var MOWEN_TOOL_CAT_BODIES = {
    doc: '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M8 13h8"/><path d="M8 17h5"/>',
    design: '<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="M21 15l-5-5L5 21"/>',
    av: '<rect x="2" y="4" width="20" height="16" rx="2"/><path d="M10 9.5v5l4.5-2.5z"/>',
    browser: '<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a13 13 0 0 1 0 18a13 13 0 0 1 0-18z"/>',
    desktop: '<rect x="2" y="4" width="20" height="13" rx="2"/><path d="M8 21h8"/><path d="M12 17v4"/>',
    perceive: '<circle cx="11" cy="11" r="7"/><path d="M20 20l-3.6-3.6"/>',
    ops: '<rect x="2" y="4" width="20" height="16" rx="2"/><path d="M7 9l3 3-3 3"/><path d="M13 15h4"/>',
    wechat: '<path d="M21 11.5a8.5 8.5 0 0 1-12.3 7.6L3 21l1.9-5.4A8.5 8.5 0 1 1 21 11.5z"/>',
    other: '<path d="M12 3l9 5-9 5-9-5z"/><path d="M3 13l9 5 9-5"/>',
    // Function Graph 左栏独有的四个顶层（配置/能力/工具/模板）不是工具大类，
    // 但行的形状必须和 8 大类同款 —— 形状也只在这里登记一次，别在 17 分片里另画一套。
    fg_cfg: '<path d="M4 7h16"/><path d="M4 17h16"/><circle cx="9" cy="7" r="2"/><circle cx="15" cy="17" r="2"/>',
    fg_cap: '<path d="M12 3l2.4 5.6L20 11l-5.6 2.4L12 19l-2.4-5.6L4 11l5.6-2.4z"/>',
    fg_tool: '<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.7-3.7a6 6 0 0 1-7.9 7.9l-6.9 6.9a2.1 2.1 0 0 1-3-3l6.9-6.9a6 6 0 0 1 7.9-7.9z"/>',
    fg_preset: '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M8 13h8"/>'
  };

  // 分类着色只出类名，色值仍住在 style.css/03 那四条 .ic-tint-* 规则里。四支色是原来那三支采样色
  // （蓝/黄/绿）+ 表外正文色，不新增色号：工具分类没有第四支有依据的颜色。
  var MOWEN_TOOL_CAT_TINTS = {
    doc: 'ic-tint-blue', design: 'ic-tint-yellow', av: 'ic-tint-yellow',
    browser: 'ic-tint-green', desktop: 'ic-tint-blue', perceive: 'ic-tint-yellow',
    ops: 'ic-tint-green', wechat: 'ic-tint-green', other: 'ic-tint-plain',
    fg_cfg: 'ic-tint-blue', fg_cap: 'ic-tint-yellow', fg_tool: 'ic-tint-plain', fg_preset: 'ic-tint-green'
  };

  /**
   * 大类键 → 一枚行图标。契约：键不在表里一律落「其它」（不许出现无图标行）；
   * small=true 是分组那一级用的小一号（同一枚字形，只差尺寸）。
   */
  function mowenToolCatIcon(catKey, small) {
    var body = MOWEN_TOOL_CAT_BODIES[catKey] || MOWEN_TOOL_CAT_BODIES.other;
    var tint = MOWEN_TOOL_CAT_TINTS[catKey] || MOWEN_TOOL_CAT_TINTS.other;
    return '<svg class="i-svg ic-svg cap-ico' + (small ? ' cap-ico-sm' : '') + ' ' + tint +
      '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' +
      body + '</svg>';
  }

  /** 工具叶子那枚通用图标：树的第三级不是文件，是一枚可执行工具（四处宿主共用这一枚）。 */
  function mowenToolLeafIcon() {
    return '<svg class="i-svg ic-svg cap-ico ic-tint-plain" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' +
      '<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.7-3.7a6 6 0 0 1-7.9 7.9l-6.9 6.9a2.1 2.1 0 0 1-3-3l6.9-6.9a6 6 0 0 1 7.9-7.9z"/>' +
      '</svg>';
  }
