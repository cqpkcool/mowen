  // ==================================================== 文档预览的「落地页」（roe-office 那一张白底页）
  //
  // 2026-10-31 用户拿 roe-desktop 的启动页当样板裁定：点开 docx / xlsx（含新版 Excel 的另外四形）/
  // pptx 时，预览那一格先落在这张白底页上（标题 roe-office、一条「打开文件...」卡片、下面一行
  // 「最近文件」），点卡片才进真正的预览。样板是 agent/doc/roe-desktop 的
  // crates/slint-shell/ui/app.slint:5842 那一节（启动页覆盖层），字号、色值、圆角逐一照抄，
  // 样式住在 style.css/29-rooffice-landing.css 顶部那条注释里。
  //
  // 四条口径：
  //   ① 面只盖在**既有正文读者、又有版式读者**的那一族上，判据借 08e 的 layoutReaderByName，
  //      不在这里再写一份扩展名清单（两份清单分叉时页签开得、落地页不开，两处都不报错）。
  //      三处刻意不在这张页上：PDF（openFile 走 openDocument，一进来就是版式那一格）、
  //      旧版 .doc（只有正文、没有版式读者，layoutReaderByName 本来就不认它）、
  //      旧版 .xls（只有版式那一格有读者，正文那一格是 files/doc 的「不支持」——
  //      把它送上这张页，点「打开文件...」只会把人送进那句错误里）。
  //   ② 进文档只有一条路：fmRoLandingEnter。正文那一跳仍走 08 的 fmDocMarkdownLoad，
  //      「点最近文件」也只是换一份再走同一条（openFile(path, true)），本片不复制取数逻辑。
  //   ③ 「最近文件」只存本机（localStorage，按 worker 分开、最多 8 条），后端不参与——
  //      它记的是「这台机器上这个人打开过什么」，不是会话产物。
  //   ④ 白底页那个宿主类只加在 #fmBodyPreview 上，离开时摘掉：摘晚了，下一份 Markdown 预览
  //      会顶着这张白底与居中盒子出来（进文档与关弹窗两处都摘，见 fmRoLandingExit）。

  /** 「最近文件」在 localStorage 里的键前缀；真正那把还带 worker id（两个工作区各有各的最近）。 */
  var RO_RECENT_KEY = 'mowen.rooffice.recent';
  /** 最多记几条：这一栏是白底页上的点缀，不是文件管理器——超出就从尾截掉。 */
  var RO_RECENT_MAX = 8;

  /** 这张落地页该不该盖在 path 这一份前面。
   *  契约：返回 08e 那张渲染器表里的那一条（调用方只用它判空），null＝这份文件直接进预览。
   *  .xls 由上面 ① 单列：layoutReaderByName 把它映射到 xlsx 那一行（LAYOUT_EXT_KIND 的别名），
   *  不在这里拦一下，它就会被当成「有正文读者」送上白底页。 */
  function roLandingKind(path) {
    var p = String(path || '');
    if (/\.xls$/i.test(p)) return null;
    var r = layoutReaderByName(p);
    if (!r || r === LAYOUT_RENDERERS.pdf) return null;
    return r;
  }

  /** 最近文件那把键：按 worker 分开——同一个浏览器里换工作区不该看到对方那份清单。 */
  function roRecentKey() {
    return RO_RECENT_KEY + '.' + ((S.worker && S.worker.id) || '');
  }

  /** 读最近文件清单。契约：永远返回数组（本地没记录 / JSON 坏了 / localStorage 关着都回空表），
   *  非字符串条目就地丢掉——输入全来自本机存储，坏一条不该让整张白底页打不开。 */
  function roRecentList() {
    try {
      var a = JSON.parse(localStorage.getItem(roRecentKey()) || '[]');
      if (!Array.isArray(a)) return [];
      var out = [];
      for (var i = 0; i < a.length; i++) {
        if (typeof a[i] === 'string' && a[i]) out.push(a[i]);
      }
      return out;
    } catch (e) { return []; }
  }

  /** 记一条：同一份挪到最前（不重复），超出 RO_RECENT_MAX 从尾截掉。
   *  写失败（隐私模式 / 配额满）只是这一条记不住，白底页照旧画——所以整段吞掉异常。 */
  function roRecentRemember(path) {
    var p = String(path || '');
    if (!p) return;
    var list = roRecentList();
    var out = [p];
    for (var i = 0; i < list.length && out.length < RO_RECENT_MAX; i++) {
      if (list[i] !== p) out.push(list[i]);
    }
    try { localStorage.setItem(roRecentKey(), JSON.stringify(out)); } catch (e) { /* 存不下就只活这一屏 */ }
  }

  /** 摘掉白底页那个宿主类。进文档与关弹窗都要走这一句：这一格是全屋共用的，
   *  留着它，下一份 Markdown 预览就顶着白底与居中盒子出来。 */
  function fmRoLandingExit() {
    var preview = $('#fmBodyPreview');
    if (preview) preview.classList.remove('fm-ro-start-body');
  }

  /** 把白底页画进 preview 这一格。契约：只画、不取数（点卡片才发请求，见 fmRoLandingEnter）；
   *  「最近文件」读的是本机那份清单，当前这一份不在里面——它记的是「打开过」，不是「正打开着」。 */
  function fmRoLandingMount(preview, path) {
    preview.innerHTML = '';
    preview.classList.remove('empty');
    preview.classList.add('fm-ro-start-body');
    var page = el('div', 'fm-ro-start');
    page.appendChild(el('div', 'fm-ro-title', 'roe-office'));
    // 卡片：「打开文件...」——样板里那一条。图标与文案都在按钮自己身上，整张卡片就是热区
    // （样板也是一整条可点，不是只有左边那几十像素）。
    var open = el('button', 'fm-ro-open');
    open.type = 'button';
    var ico = el('span', 'fm-ro-open-ico');
    ico.innerHTML = wpFolderSvg(); // 与目录选择器那一族同一枚文件夹轮廓（03b 的唯一出处）
    open.appendChild(ico);
    open.appendChild(el('span', 'fm-ro-open-label', '打开文件...'));
    open.addEventListener('click', function () { fmRoLandingEnter(path); });
    page.appendChild(open);
    page.appendChild(el('div', 'fm-ro-recent-head', '最近文件'));
    var list = el('div', 'fm-ro-recent');
    var recent = roRecentList();
    if (!recent.length) {
      list.appendChild(el('div', 'fm-ro-recent-empty', '暂无最近文件'));
    } else {
      for (var i = 0; i < recent.length; i++) list.appendChild(fmRoRecentRow(recent[i]));
    }
    page.appendChild(list);
    preview.appendChild(page);
  }

  /** 最近文件里的一行：图标 + 文件名 + 目录（灰色那一截让同名文件分得开）。
   *  点它就是打开那一份——与文件树里点文件同一件事，只是跳过白底页（openFile 的 enter 那一参）。 */
  function fmRoRecentRow(path) {
    var row = el('button', 'fm-ro-recent-row');
    row.type = 'button';
    row.setAttribute('data-path', path);
    var ico = el('span', 'fm-ro-recent-ico');
    ico.innerHTML = mowenRowIcon(path, false); // 与 dock 文件行同一枚轮廓、同一套染色（01c）
    row.appendChild(ico);
    row.appendChild(el('span', 'fm-ro-recent-name', String(path).split('/').pop()));
    var dir = String(path).indexOf('/') >= 0 ? String(path).slice(0, String(path).lastIndexOf('/')) : '';
    if (dir) row.appendChild(el('span', 'fm-ro-recent-dir', dir));
    row.addEventListener('click', function () { openFile(path, true); });
    return row;
  }

  /** 从白底页进文档：这是这张页上唯一的「进」。
   *  契约：path 必须还是当前这一份（弹窗里可能已经换过文件，这枚按钮是上一份画下的）；
   *  进之前先记一次最近文件、摘掉白底类，再走 08 那条取正文的路。
   *  docx / xlsx 五形 / pptx 都先落到正文——它们是这一族里正文读者与版式读者都在的那几形，
   *  而「点开一份文档先看字」是这三族共同的期望（要版式再点页签）。 */
  function fmRoLandingEnter(path) {
    var st = FileModal.state;
    if (!st || st.path !== path) return;
    roRecentRemember(path);
    fmRoLandingExit();
    fmDocMarkdownLoad(path);
  }
