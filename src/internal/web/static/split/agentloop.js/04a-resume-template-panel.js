  // ---------- 节点弹窗里的「模板」那一栏（简历模板库：选、传、实时预览） ----------
  //
  // 2026-10-21 用户裁定「模板配置用独立的：把工具栏那块面板搬进节点弹窗，选中的就是本节点的模板」。
  // 于是这一片不再是画布上的浮层，而是节点弹窗里的一栏（分类名「模板」，宿主 #alRtpHost）：
  // 只有两类节点挂它——「模型调用约束」（它把选中的那份 HTML 模板与数据同批落盘）与
  // 「模板渲染」（templateMode=builtin 档读它）。面板里点中哪一行，本节点 workConfig 的 theme 就是哪一个 id。
  //
  // 这次搬家顺手消掉了旧面板那句谎：那会儿这里选主题与画布执行是两条路（面板只给人看，
  // 节点照旧读库里的值），用户在这里选完、下一轮跑出来还是 classic。现在选定即写进那一格，
  // 且与后端同一把尺——两枚节点都经 loop/nodes 的 resolveResumeTemplate 读这一份库
  // （出厂 9 套 ∪ <数据根>/template/ 里已上传的那些——两处同住一棵树，出厂那 9 枚住在库根的
  // 「内置」目录那一层，读口只有 render.TemplateBytes 一条）。
  //
  // 五条接线口径，改这一片前先读：
  //  1. theme 只有一枚 DOM（隐藏 input #alCfgMcTheme / #alCfgTrTheme，随节点类型二选一）：
  //     面板是它的编辑器，读回链 alReadNodeConfig 与跨语言契约测试照旧按 id 取值。
  //     留一格输入而不是再养一份状态，是为了不让「面板显示的」与「保存写入的」变成两笔账。
  //  2. 「配置」栏整块重绘之后必须重新接线（04b 的 updateTabs 里与知识库入库、Word 模板上传同一处）：
  //     重绘会把那枚隐藏 input 连值一起换回库里的原值，不重新推一次，用户刚选的那行会静默退回。
  //  3. 状态挂在弹窗实例 m 上（m._rtp），不在模块级养全局：节点弹窗可以叠着开，串台会把 theme 写进另一颗节点。
  //  4. 出厂那 9 套的 id 与中文名前端不再抄第二份：列表、名字、builtin 一律来自 GET …/template-library/tree
  //     （那份表与画布 render_resume 工具共用 internal/template/render 的 builtinNames）。
  //     旧版在「配置」栏里手抄过一枚主题下拉常量，后端加主题而下拉没跟着加，那一套就选不到、也没人报错。
  //  5. 那张录入表单只从**右键菜单那一条「新建模板」**点开（2026-10-23 两次截图裁定：先收进一张可关的
  //     浮层，同日再改判「不采用弹出窗，用 modal-box 样式录入框、覆盖整片右栏」；
  //     2026-10-24 第三次改判：栏顶那枚「+」整撤，入口与「新建目录」同走右键；
  //     2026-10-25 第四次改判：那一整块是**整片面板**（左栏模板库 + 右栏页签与两格内容），不是右栏那一块）。
  //     开关只有 st.upOpen 一枚、开只有一条腿、关掉有两条（卡头 ✕ 与页脚「取消」，同一个钩子）；那张表单常驻 DOM，
  //     收起只走 hidden——销毁就把用户刚选的文件与刚写的那一段备忘一起丢了。
  //     它锚在 .rtp-body（左栏模板库 + 右栏那一整块，2026-10-25 用户裁定「建界面要覆盖在一整块区域上」；
  //     2026-10-23 那一版锚的是只包右栏的 .rtp-cover，左栏那一列还露着），长相直接复用弹窗那一族
  //     .modal-box / .modal-head / .modal-body / .modal-foot，只是被拉到铺满那一片，不再是居中一张小卡。
  //     刻意不锚在 .rtp-main / .resume-tpl-panel：.rtp-notice 与 .rtp-warn 已搬到 .rtp-body 之后
  //     （.resume-tpl-panel 的直系子项），盖住它们就等于盖住「正在调用模型整理模板…」那一句同步等待的
  //     读数——那是这一族唯一交代「没卡住、在等模型」的地方。
  //  6. 传文件要**点页脚那颗「生成 HTML 模板」才发**（2026-10-23 改判）：这一趟要等模型跑完，代价远超一次
  //     点击，所以原来「选完文件即弹一扇确认窗」的闸门换成了表单自己的提交钮——同一条代价只问一次，
  //     点「生成」之后再问一遍就是两扇窗。文件格 change 只把已选的文件名写到 .rtp-upload-file 上。
  //
  // 后端这一族路由全在 loop_handler_resume_template.go（前缀 …/agentloop/template-library）：
  //   GET  /template-library            平表（只列库根那层，子目录里的不列）——面板不用它，留作向后兼容
  //   GET  /template-library/tree       整棵树（目录 + 模板），面板那一栏的读口；每行发**两条坐标**：
  //                                     path＝盘上真实相对路径（出厂那 9 枚是 `内置/classic`），
  //                                     id＝规范 id（出厂件是裸名 `classic`，其余与 path 同）。
  //                                     theme、选中态、删除/预览都按 id 走；数「这层下有几份」按 path 走。
  //   POST /template-library/preview    回模板**原有样式**（模板字节原样），回 {html}（iframe srcdoc）；
  //                                     不拿任何数据执行它（2026-10-26 用户裁定「不进行空数据预览渲染。
  //                                     预览模板原有样式」），data 那一格已经没有读者。
  //                                     模板语法解不解得开仍在这一趟验：坏模板当场报错。
  //   GET  /template-library/schema     这份模板**自己声明**的数据形状，回 {roots, schema, skeleton, hasShape}。
  //                                     schema 就是「数据规则」那一页显示的那一份（JSON Schema，只读），
  //                                     roots 是「必须写出内容的栏目」那一格的取值域——两样同一次回包，
  //                                     面板因此只有一次 GET、一笔账（见 alRtpLoadSchema）。
  //   POST /template-library/uploads    multipart {files:一份 HTML 文档, prompt:可选, name:可选} —— 不原样落盘：
  //                                     交后台 agent（internal/template/tplimport）整理成「模板语法 + 配套数据
  //                                     JSON」两份一起落进 <数据根>/template/（可带目录）。同步等，整理
  //                                     不成功（含模型没配）后端什么都不写，面板这边只回一句错。
  //   DELETE /template-library/templates?path=<id>  删模板（出厂那 9 套不可删——它在「内置」那一层里，删了下次启动会补回来；配套数据一并删）
//   POST   /template-library/move     {path,dir} 把一份用户模板连同配套数据移到某个目录（盘上真 rename）

  // 预览不执行任何数据（2026-10-26 用户裁定，截图批注「预览效果保证与这个一样。不进行空数据
  // 预览渲染。预览模板原有样式」）：后端把模板字节**原样**交回，iframe 里看到的就是这份 HTML
  // 在浏览器里的长相——`{{.姓名}}` 那族占位引用按字面显示，`{{if .栏目}}` 那族指令也是普通文字，
  // 与文件弹窗点开同一枚 .html 逐字相同。
  // 旧形状是按空数据执行：`{{if .栏目}}` 整段消失、占位符抹成空串，拿到的是「栏目在、内容空」的
  // 骨架而不是模板自己那张纸。预览格顶上那一句说明由 .rtp-pane-note 念。
  // 这一格剩下的价值：模板语法写坏了（{{ 没配对、range 括错）在这里当场报错，
  // 不用等画布跑一轮才知道。

  // 预览那一层的「桌面 + 一张纸」（2026-10-23 用户截图裁定）：这一格原来是整片刷白、简历那张 A4
  // 贴着左边界站着，右边一大块白——看着像「预览没画出来」。改成纸摆在桌面上：深色桌面、纸居中、
  // 带一道影。样式只进 iframe 的 srcdoc，**不进任何落盘的简历**（/preview 回的就是盘上那份模板字节，
  // 导出件以它为底，在后台注入等于把界面诉求烙进交付件）。三条各管一件事：
  //  - body 撤掉自己的白底、留出上下空隙：模板那份 body{background:#fff} 是整片刷白的来源，
  //    它把宿主页给的那层桌面色整个盖住；
  //  - 居中按「body 的直接子元素」取，不按 .page 那条类名：用户上传的那一份由模型生成，类名
  //    没有任何约定（内置 9 套恰好都叫 .page，是巧合不是契约）；
  //  - 那道阴影是「纸」的身份，缺了它白页与深底之间只剩一条硬边。
  //  - （2026-10-27 加）排版引擎直出那一版是 `div.wp-doc > section.wp-sec` 的形状：整份文档只有
  //    一节、而那一节自己会长到几十页高（min-height 是地板不是天花板），于是正文拉成一条
  //    没有纸面的长页面。这里给每张纸补白底与影，并把 .wp-doc 那层外壳的影剥掉——
  //    不剥就是两层影（壳一张、里面又是整张 A4 宽的纸），看着像纸外面还套着一张纸。
  //    两条都同时命 `body > section`：wordproc 遇分节符会把后来的节直接排在 body 下，
  //    那种形状同样是一张纸，不该漏在外头。
  // 两条 !important 是承重的：模板自带 *{margin:0;padding:0} 与 body{background:#fff}，而用户模板
  // 里模型爱写什么写什么，这一层必须压得住。
  var _rtpPreviewDesk = '<style id="rtp-preview-desk">'
    + 'html{background:transparent}'
    + 'body{background:transparent!important;padding:24px 16px 40px!important}'
    + 'body>*{margin-left:auto!important;margin-right:auto!important;box-shadow:0 2px 10px rgba(0,0,0,.35)}'
    + 'body>div.wp-doc{background:transparent!important;box-shadow:none!important}'
    + 'div.wp-doc>section.wp-sec,body>section.wp-sec{'
    + 'background:#fff!important;box-shadow:0 2px 10px rgba(0,0,0,.35);'
    + 'margin:0 auto 20px!important}'
    + '</style>';

  /** 把桌面那一层插进 </head> 之前（排在模板自己的样式之后，同权重靠后取胜）；没有 head 就压在最前。 */
  function alRtpPreviewDoc(html) {
    var s = html || '';
    var at = s.toLowerCase().lastIndexOf('</head>');
    // 顺带把深色滚条那一段一起塞进去（2026-10-24）：iframe 是另一份文档，宿主页那条全局
    // 滚条规则管不到它，不塞就是一条白轨道的系统滚条横在深色预览区边上。定义只有 app.js/01
    // 那一处（window 上取的，两个 bundle 各是一个 IIFE），这里是调用方。
    var ins = _rtpPreviewDesk +
      (typeof mowenIframeScrollbarCss === 'function' ? mowenIframeScrollbarCss() : '');
    if (at < 0) return ins + s;
    return s.slice(0, at) + ins + s.slice(at);
  }

  // 翻页（2026-10-27 用户裁定「给预览接上分页」）：wordproc 排出来的那一版只有**一节**，
  // 节高靠 min-height 撑到一张 A4，而 min-height 是地板不是天花板——内容一多它自己就长到几十页高，
  // 于是预览是一条没有纸边的长页面：文档开头那几枚用来把封面标题顶到页面中部的空段落，
  // 在长页面里看上去就是「顶部一大块白、正文从下半页才开始」。切成一张张纸之后，
  // 那些空段落只是封面那张纸的页芯留白——正是它们在这份文档里本来扮演的角色。
  //
  // 算法住在 app.js/08e（`paginateDocSection`，经 window 出口取），这里不复制一份塞进 srcdoc：
  // 那一份已经带着「页眉页脚要跟着走、页首块不能搬」这些踩过的坑，复制出去就是两份算法，改一边必漂。
  //
  // ⚠ 只对 .wp-sec 生效：内置九套与模型写的模板本身就算一张纸（它们自带 .page），
  //    不存在「长到几十页的一节」，硬切只会把它们劈开。
  function alRtpPaginate(frame) {
    var doc = frame && frame.contentDocument;
    if (!doc || typeof window.mowenPaginateDocSection !== 'function') return;
    var secs = doc.querySelectorAll('div.wp-doc > section.wp-sec, body > section.wp-sec');
    // 先快照成数组再走：翻页会往同一个父节点里 insertBefore 新纸，而 NodeList 是活的——
    // 边造边遍历等于把刚造出来的纸再喂回去翻一遍。
    var list = [];
    for (var i = 0; i < secs.length; i++) list.push(secs[i]);
    for (var k = 0; k < list.length; k++) window.mowenPaginateDocSection(list[k]);
  }

  /** 一次弹窗一份面板状态（挂在 m._rtp 上）。loaded＝模板库已经拉回来过一次。 */
  function alRtpState() {
    // tab／sub：右栏两级页签当前停在哪一格（2026-10-26 用户裁定「改成两个 tab：html模板
    // （下面两个 tab：模板预览，模板代码），数据规则（json schema）」）。
    //   tab ＝一级：'tpl'（HTML 模板：预览与代码）或 'rule'（数据规则／JSON Schema）；
    //   sub ＝二级，只在 tab==='tpl' 时作数：'preview'（渲染出来的那一页）或 'code'（模板源码）。
    // 两枚分开记而不是合成一枚 'preview'/'code'/'rule'：一级与二级是**两层开关**，
    // 合成一枚就得靠「切回 tpl 时猜上一次看的是哪一格」——那是一份看不见的隐式状态，
    // 而这一栏的规矩是「账只有一笔、写在看得见的地方」。
    // busyText：busy 期间 .rtp-notice 要念的那一句；只有「同步等后台 agent 整理」那一趟要占它，
    // 列表与预览那两处是毫秒级请求，不挂号（免得回执闪一句「处理中」）。
    // receipt：上一笔整理的回执（模式、轮数、agent 留下的话）。它与 error 共用那一格，
    // 报错优先——成功回执被下一次动作冲掉不算丢东西，报错被冲掉才是。
    // upOpen：那张上传表单开不开（2026-10-23 裁定「点开才铺满内容区」，2026-10-24 再裁定
    // 入口只剩右键菜单那一条「新建模板」，栏顶那枚「+」撤掉；2026-10-25 再裁定铺满的是整片面板）。
    // 它是那张表单**唯一**的显隐判据：骨架常驻 DOM（文件格与提示词备忘不能一收就丢草稿），
    // 收起只走 hidden，别再按 class 养第二套开关。
    // 2026-10-24「模板代码」那一页（当年叫「改模板」）多出来的三格：code/codeFor＝代码格里那一版源码与它是**哪一份**
    // 模板的（只记 code 不记归属，换一行后一保存就写串了）；codeDirty＝人改过没。
    // （原来还有一枚 edAs＝「另存为」那一格，2026-10-24 用户裁定「去掉下面另存功能」后连格带状态一起撤。）
    // ⚠ edBusy 与 busy 是两枚：busy 挡上传那一趟，edBusy 只管这一页自己的等待（两趟可各跑各的）。
    // 2026-10-24「模板库改树」之后新增的两格：tree＝列出来的那一棵树（目录 + 模板，可多层嵌套）；
    // list 仍保留为树里全部模板的扁平索引（id＝path、builtin、hasData），供选中/预览/删除按 path
    // 反查，与树是同一份账。
    // open＝**展开着的那几层**（相对库根的路径集合，库根恒展开、不在集合里）。
    // 2026-10-25 用户裁定「右边的树型改成图三那种」：这一栏换回**就地开合的树**——目录行行首一枚
    // 三角（▸ 收起 / ▾ 展开），展开的子层长在它下面、按层缩进，与 dock「文件」面板同一套形状
    // （三角、行图标、缩进那一步三样都出自 app.js/01c，并经 window.* 取）。
    // 于是 2026-10-24 那套「一次只看一层 + 行首一枚 `..`」的下钻整条退场：
    // 树的根就是库根，没有上一级可退，也就没有 `..` 这一行。
    // ⚠ st.sel 与「看不看得到」彻底分家：它是节点配置里那个 theme 值（会写进 workConfig），
    //    它指着的那一层收着也照样保住——只是那一枚 .on 不在当前可见的行里而已。
    // （原来还有一枚 dir＝「导入到哪个目录」，2026-10-24 用户裁定撤掉栏顶那行读数后连状态一起撤：
    //  落哪一层现在只由表单里「模板名称」那一格的前缀说，不留第二份账。）
    // 2026-10-25 用户裁定「把这个提示词默认显示到这个页面上。可手动修改」新增的四格（说明书那一格）：
    // spec＝页面上显示着的那一份正文（发出去的就是它，逐字相同）；specLoaded/specLoading＝那次 GET 的账，
    // 只拉一次、拉的时候不许转圈（那是上传的闸门 st.busy，借它会把提交钮画成按不动）；
    // specDirty＝人在那一格里改过没有：改过之后任何一次重画都不许拿拉回来的那份盖掉他敲的字
    // （与代码格同一个理由——那一格是用户的地盘，覆盖过一次就是没有回执的丢稿）。
    // 留空不发：后端 specText 会把空白回落成缺省说明书，界面上那一句「留空＝用缺省那一份」说的就是它。
    return { panel: null, list: [], sel: '', loaded: false, busy: false, error: '', tab: 'tpl', sub: 'preview', busyText: '', receipt: '', upOpen: false,
      code: '', codeFor: '', codeDirty: false, edBusy: false,
      spec: '', specLoaded: false, specLoading: false, specDirty: false,
      // 「数据规则」那一页与「必须写出内容的栏目」那组勾选框共用**一次** GET（2026-10-26）：
      // schema＝那份 JSON Schema 的正文（面板**可改可存**，逐字显示后端交回来的字节）；
      //   ⚠ schemaDirty＝人在那一格里改过没有（与 spec 那一格同一条理由：那一格是用户的地盘，
      //     覆盖过一次就是没有回执的丢稿；换选中必须作废，否则就是「改 A、存到 B 上」的串台）；
      //   schemaSaving＝保存那一趟在跑（占这一页自己的等待，不占 st.busy 那道上传闸门）；
      //   schemaFrom＝显示的这份是**盘上那一枚文件**还是按模板现推的（界面上那一句来源说明按它换话）；
      //   schemaFile＝那枚文件的名字（顶部念它，让人知道改的是盘上哪一份）；
      // roots＝同一份回包里的顶层栏目名（勾选框那一格的取值域）；
      // schemaFor＝这一套是**哪一份**模板的（只记内容不记归属，换一份模板后一勾就串台，与 codeFor 同一理由）；
      // schemaBusy/schemaFailed＝那次 GET 的两枚账：读着、读过但没读到。失败也要把 schemaFor 落下来，
      // 否则「重画 → 再读 → 失败 → 再重画」会在页面上无限重试发请求。
      // ⚠ 这两件事以前各发一次 GET（roots 那一趟是 2026-10-25 为勾选框加的）：
      //   同一份回包两次读取＝两笔账，改一处另一处就开始漂；合成一次之后，
      //   「面板上列的栏目」与「这一页显示的规则」必然是同一次推导的两个样子。
      schema: '', schemaFor: '', schemaBusy: false, schemaFailed: false, roots: [],
      schemaDirty: false, schemaSaving: false, schemaFrom: false, schemaFile: '',
      // movedArgs＝那一格上一次是按哪个类型＋哪份配置画的（栏目读回来要**原地重画**那一格，不必整个弹窗重来）。
      movedArgs: null,
      // 2026-10-27 用户裁定「可以设置需要调用那些工具」新增的四格（这一趟的工具那一维）：
      // toolList＝后端交回来的**只读**工具清单（name/description/group，取自 GET /api/tools，
      //   当场滤掉 readOnly=false 的那些——后端 newResumeTplTools 的基座是 PolicyReadOnly，
      //   把可写那颗列进界面等于挂一颗按下去什么也不会发生的钮）；
      // toolSel＝勾中的那些（{名字:true}，不勾就是空对象 ⇒ 那一维不开）；
      // toolsLoaded/toolsLoading＝那次 GET 的账，与说明书那一格同一手：只拉一次、拉的时候不占 st.busy
      //   （那是上传的闸门，借它会把提交钮画成按不动、把等待读数换成「正在整理」）。
      toolList: [], toolSel: {}, toolsLoaded: false, toolsLoading: false,
      tree: [], open: {} };
  }

  function alResumeTemplateEl(m, name) {
    var st = m && m._rtp;
    return st && st.panel ? st.panel.querySelector('[data-rtp="' + name + '"]') : null;
  }

  /**
   * 提交钮里面那两枚（转圈 / 文案）的取法。
   *
   * ⚠ 刻意按 data-rtpgo 找、不按 data-rtp 找：这一片的点击委托是 closest('[data-rtp]')，
   * 里面那两枚一旦也叫 data-rtp，点到按钮文字上的那一次就会被 closest 认成它们
   * （act 拿到 'text' 这种没人认的值），按钮就变成「点了完全没反应」——
   * 而按钮的 padding 区还点得动，于是同一个按钮一半能点一半不能点，这种错最难查。
   */
  function alRtpGoEl(m, which) {
    var st = m && m._rtp;
    return st && st.panel ? st.panel.querySelector('[data-rtpgo="' + which + '"]') : null;
  }

  // 端点拼接的唯一出处：API_WORKER + 员工 id + /agentloop/template-library。
  function alResumeTemplateUrl(kind) {
    return API_WORKER + '/' + encodeURIComponent(alWid()) + '/agentloop/template-library' + (kind || '');
  }

  // theme 那一格的两枚 DOM：约束节点与渲染节点各一枚，同一弹窗里只会存在其中一枚
  // （哪一类节点挂「模板」这一栏，判据就是这个格子在不在）。
  function alRtpThemeField(m) {
    if (!m || !m.body) return null;
    return m.body.querySelector('#alCfgMcTheme') || m.body.querySelector('#alCfgTrTheme');
  }

  /** 把面板当前选中推进 theme 那一格；没选中时不动格子（不把库里已存的值抹成空）。 */
  function alRtpPushTheme(m) {
    var st = m._rtp, f = alRtpThemeField(m);
    if (!f || !st || !st.sel) return;
    f.value = st.sel;
  }

  /** 骨架：第一次进这一栏才建；同一弹窗里切来切去复用同一份 DOM（切类型会重绘「配置」栏，不会重绘这里）。 */
  function alResumeTemplateBuild(m) {
    var st = m._rtp;
    if (st.panel && m.body.contains(st.panel)) return st.panel;
    // 渲染节点（template-render）编辑时不需要模板预览（用户 2026-10-23 裁定：这一格只读上游
    // JSON + 模板、不在这里看渲染结果，预览格只会把 A4 往下挤）。预览格的有无按「配置」栏里
    // 有没有 #alCfgTrTheme 判（只有渲染节点才有那一枚隐藏格）。
    var isRender = !!(m.body && m.body.querySelector('#alCfgTrTheme'));
    // 渲染节点没有预览格 ⇒ 二级页签落在「模板代码」上（它的预览格根本不存在，停在预览那一格
    // 就等于停在一条看不见的页签上——与 2026-10-23 那一版「停在数据格」同一手）。
    if (isRender && st) st.sub = 'code';
    var host = m.body.querySelector('#alRtpHost');
    if (!host) return null;
    var p = document.createElement('div');
    p.className = 'resume-tpl-panel';
    p.innerHTML = ''
      + '<div class="rtp-body">'
      + '  <div class="rtp-list">'
      // 栏顶只剩一行标题（2026-10-24 用户裁定「那个按钮就不要了」）：原来这枚「＋导入」是唯一入口，
      // 现在导入与建目录一样只从右键菜单呼出（见 alRtpCtxShow 的「新建模板」）。
      // 上一批同一条裁定已经撤掉了「＋目录」那枚——栏顶常驻操作件这一族到此清零，
      // 再往这一行挂钮就是违反「操作件不常驻、走右键」那条裁定（见 docs 与记忆里的 IDEA 形状裁定）。
      + '    <div class="rtp-list-head"><span>模板库</span></div>'
      // 栏顶那行「导入到：___ ✕」已按 2026-10-24 用户裁定（截图圈的就是它，「这里面的东西没用，去掉」）整块撤掉：
      // 它管的那件事（这一份上传落到哪个目录）改由表单里「模板名称」那一格自己说——写成 `目录/名字` 就落进
      // 那一层，右键某目录「新建模板」时这一格预填成 `目录/`。读数长在动作所在的地方，栏顶不再常驻一行状态。
      // ⚠ 这个 <ul> **不许带 data-rtp 钩子**（曾为右键「根层」检测给它挂过 data-rtp="list"，
      // 结果 click 委托里 closest('[data-rtp]') 先从行祖先命中它，act='list' 不匹配任何分支、
      // 又落在无条件 return 上，点任何一行都选不中——真 Chrome 量到：点 classic 选中态不动）。
      // 根层右键改用下面 contextmenu 里的 closest('.rtp-items') 认，类它本来就有。
      + '    <ul class="rtp-items"></ul>'
      + '  </div>'
      + '  <div class="rtp-main">'
      // rtp-main-head（选中名 + 预览钮 + 删除钮）已按 2026-10-22 用户裁定整块撤掉：
      // 页签里本来就有「预览」，选中态在左栏列表上看得到，不再要这条头。
      // rtp-cover：两条页签 + 它们的内容区（2026-10-23 那一版它是上传表单的定位锚，
      // 2026-10-25 用户裁定「建界面要覆盖在一整块区域上」之后锚上移到 .rtp-body，这一环只剩flex 链一环）。
      // 那张表单为什么不再锚在这一环：它只包右栏，左边「模板库」那一列还露着——
      // 一张铺满的表单旁边留着一列能点能右键的模板行，是「这一块还没盖住」的长相。
      + '    <div class="rtp-cover">'
      // 两级页签（2026-10-26 用户裁定「改成两个 tab：html模板（下面两个 tab：模板预览，模板代码），
      // 数据规则（json schema）」）。形状照知识库管理面板那一排（页签从正文里长出来、
      // active 用正文底 + 上圆角），类名按本族「一族一处一套」另起 .rtp-tab，不复用 18 的。
      // 三格内容都常驻 DOM：iframe 一销毁 srcdoc 就丢、代码格一销毁草稿就丢，切页签只改 .active。
      //
      // 一级：HTML模板 / 数据规则。这两件事正是模板库里**仅有的两样资产**
      // （用户裁定「原来的数据 json 与 json 预览没有用不需要，这里只有模板及模板约束」）：
      // 「HTML模板」管模板长什么样，「数据规则」管这份模板要什么数据。
      + '      <div class="rtp-tabs">'
      + '        <button class="rtp-tab active" type="button" data-rtp-tab="tpl">HTML模板</button>'
      + '        <button class="rtp-tab" type="button" data-rtp-tab="rule">数据规则</button>'
      + '      </div>'
      // 二级：模板预览 / 模板代码（只在一级停在「HTML模板」时露出来，见 alResumeTemplatePaint）。
      // 这一排自带 hidden 而不跟着一级页签重建 DOM：它要保住 iframe 那一份 srcdoc 与代码格那一份草稿，
      // 销毁重建＝切一次页签就丢一次。
      // ⚠ 二级页签走 **data-rtp-sub** 而不是 data-rtp-tab：这一片 click 委托的第一条分支是
      //   closest('[data-rtp-tab]')，两级页签若共用一枚钩子，点二级那一下会被当成「切一级页签」，
      //   一级页签上根本没有 'preview'/'code' 这一档，于是点了完全没反应。
      + '      <div class="rtp-tabs rtp-tabs-sub" data-rtp="subtabs">'
      + (isRender ? '' : '        <button class="rtp-sub" type="button" data-rtp-sub="preview">模板预览</button>')
      + '        <button class="rtp-sub" type="button" data-rtp-sub="code">模板代码</button>'
      + '      </div>'
      + '      <div class="rtp-stage">'
      // 「模板代码」那一格（2026-10-24 那一版叫「改模板」，2026-10-26 随页签改成两级后收进
      // 「HTML模板」下面）：上半「一句提示词 → 后台 agent 改」，下半「手改代码 → 保存」。
      // 两条路改同一份、共用代码格里那一版字节（提示词那趟改的就是代码格当前内容），
      // 所以两颗钮必须挨着同一格代码。逻辑全在 04c 分片。
      // 2026-10-25 版面改版（用户截图「优化这个界面布局」）：三条形状各动一处——
      //  ① 提示词从 62px 高的 textarea 收成一行 input：一句「要怎么改」用不着三行的框，
      //     那 30px 是从下面那格代码身上挪来的（这一页的主角是代码，不是提示词）；
      //  ② 代码格与它顶上那条（标题 + 来源说明 + 两颗钮）合成**一张带描边的卡**：
      //     原来标题行浮在框外面，看着像两个互不相干的表单；
      //  ③ 底部那三行 11px 说明压成一行（两条路与「改坏了怎么收场」各留一句）。
      + '        <div class="rtp-pane" data-rtp-pane="code">'
      + '          <div class="rtp-edit-bar">'
      + '            <input class="rtp-edit-prompt" type="text" data-rtp="edprompt" spellcheck="false"'
      + '              placeholder="用一句话说要怎么改，例如「左侧栏改成深色」" />'
      + '            <button class="rtp-btn rtp-go rtp-edit-go" type="button" data-rtp="edgo">'
      + '              <span class="rtp-spin" data-rtpgo="edspin" hidden></span>'
      + '              <span data-rtpgo="edtext">按提示词改</span>'
      + '            </button>'
      + '          </div>'
      + '          <div class="rtp-edit-box">'
      + '            <div class="rtp-edit-code-head">'
      + '              <span class="rtp-edit-title">模板代码</span>'
      + '              <span class="rtp-edit-src" data-rtp="edsrc"></span>'
      + '              <button class="rtp-btn" type="button" data-rtp="edrevert" title="读回库里那一版，丢掉这里的改动">放弃改动</button>'
      + '              <button class="rtp-btn" type="button" data-rtp="edsave">保存代码</button>'
      + '            </div>'
      + '            <textarea class="rtp-edit-code" data-rtp="edcode" spellcheck="false" placeholder="提示词只改你点名的地方（数据规则不动）；这格代码可以直接改，「保存代码」即覆盖当前选中的那一份，改坏了用「放弃改动」读回原来那份"></textarea>'
      + '          </div>'
      // 「另存为」那一行已按 2026-10-24 用户裁定整块撤掉：这一页只有一条出路——改当前选中的那一份。
      // 想留一份原样的人不必再在这里填名字（后端那条 as 腿因此不再被这一页走到）。
      // 原来底部那行说明（2026-10-31）已压进代码格的占位符：有内容时提示按占位符规则自然隐去。
      + '        </div>'
      // 预览格顶上那一句（2026-10-26 用户裁定「预览示例不需要，砍掉」之后**必须**有）：
      // 这一格不执行任何数据，画的是模板自己那张纸——不念这一句，页面上那些按字面显示的
      // `{{.占位}}` 会被读成「预览坏了、把代码画出来了」（记忆里「空白的版式与预览没画出来
      // 是同一个长相」那条老坑的新变体）。
      + (isRender ? '' : '    <div class="rtp-pane active" data-rtp-pane="preview">'
      + '      <div class="rtp-pane-note">预览的是模板原有样式：不执行任何数据，数据引用按字面显示'
      + '（与浏览器直接打开这份 HTML 相同，真跑画布时数据由上游节点生成）；模板语法写坏了会在这里当场报错。</div>'
      + '      <iframe class="rtp-iframe" data-rtp="iframe" title="模板预览"></iframe>'
      + '    </div>')
      // 「数据规则」那一格（2026-10-26 新增，顶掉原来那格「数据 JSON」）：
      // 这份模板的数据规则（JSON Schema）——它要哪些栏目、每一栏是文字还是列表、哪几栏必写。
      // ⚠ **可改可存**（2026-10-26 用户裁定「数据规则可修改，数据规则需要每个模板对应一个文件」）：
      //   第一次打开时显示的是后端按模板字节推导出来、并在新建/上传那一趟落盘的那一版
      //   （盘上 `<名>.schema.json`）；人在这一格改完点「保存规则」，写的就是那枚文件。
      //   盘上有文件⇒以后都显示文件那一版（不再被模板重推冲掉），没有⇒显示现推的那一版。
      //   想改**模板要什么**仍去改模板（「模板代码」那一页）；这一页改的是**规则怎么说**。
      + '        <div class="rtp-pane" data-rtp-pane="rule">'
      + '          <div class="rtp-rule-head">'
      + '            <span class="rtp-rule-title">数据规则（JSON Schema）</span>'
      // 那一行小字的**内容住在 alResumeTemplatePaint**（它要按「在读／读到／读失败／模板没引用／
      // 盘上那一版／现推那一版」几种状态换话），骨架这里只留空壳：写死一句会变成第二份账。
      + '            <span class="rtp-rule-src" data-rtp="rulesrc"></span>'
      // 保存钮带一枚转圈（与上传那一颗同一手：转圈与文案各住一枚 span，不整个换掉按钮的 innerHTML，
      // 换掉它就把正在点它的那一次点击一起换没了；两枚 span 的属性叫 data-rtpgo 不叫 data-rtp，
      // 否则 click 委托 closest('[data-rtp]') 会先认到里面那枚 span，按钮变成「点了完全没反应」）。
      + '            <button class="rtp-btn rtp-go" type="button" data-rtp="rulesave">'
      + '              <span class="rtp-spin" data-rtpgo="rulespin" hidden></span>'
      + '              <span data-rtpgo="ruletext">保存规则</span>'
      + '            </button>'
      + '          </div>'
      + '          <textarea class="rtp-rule" data-rtp="rule" spellcheck="false" placeholder="JSON Schema；改完点「保存规则」写进这份模板自己的规则文件（与模板同目录同住，删模板／搬模板都跟着走）；想改模板要哪些栏目，去「模板代码」那一页改模板"></textarea>'
      + '          <div class="rtp-rule-hint">规则文件：<span data-rtp="rulefile"></span></div>'
      // 从「配置」栏搬过来的那组多选框（2026-10-22 第一刀「放进模板栏」，第二刀「放进数据 JSON 页」；
      // 2026-10-26「数据 JSON」页撤掉之后随那一份搬进「数据规则」页——它勾的是「这份数据必须写出
      // 哪几栏」，与这一页说的是同一件事：模板的数据约束）。
      // 「导出的格式(formats)」那一组已在 2026-10-23 改判搬回「配置」栏，由 `04` 的 alTrFormatsField 画，
      // 这一栏不再碰它；读回链仍按 [data-mc-sec]:checked 取，一个字没动。
      // 槽仍是同一个 `data-rtp="moved"`，由 04b 的 updateTabs 在每次重绘后按节点类型灌。
      // ⚠ 槽必须留在 .rtp-pane[data-rtp-pane="rule"] **里面**：pane 非 active 时整格 display:none，
      // 这才是「只在数据规则页出现」的唯一判据；只把槽挪到 pane 后面再按 tab 手动 hidden 是第二套判据。
      + '          <div class="rtp-moved" data-rtp="moved" hidden></div>'
      + '        </div>'
      + '      </div>'   // /rtp-stage
      + '    </div>'     // /rtp-cover
      + '  </div>'       // /rtp-main
      // 上传表单（2026-10-23 用户截图裁定「不采用弹出窗，用 modal-box 样式录入框」；
      // 2026-10-25 再裁定「建界面要覆盖在一整块区域上」= 整片 .rtp-body：左栏模板库 + 右栏页签与两格内容
      // 一起盖住，不是当年那片只包右栏的 .rtp-cover）。
      // 右键「新建模板」点开（原来那是栏顶一枚常驻「+」，2026-10-24 裁定撤掉）、卡头那枚 ✕ 与页脚那枚「取消」关掉，开关只有 st.upOpen 一枚。
      // ⚠ 它是 .rtp-body 的子项、不是 .rtp-main 的：那两格底下还挂着 .rtp-notice 与 .rtp-warn，
      //   盖住它们就等于把「正在调用模型整理模板…」那一句同步等待的读数藏起来——那是这一族唯一
      //   交代「没卡住、在等模型」的地方（e2e 的 flying 断言量的就是它）。
      //   换锚的同时把那两格从 .rtp-main 里搬到 .rtp-body 之后（.resume-tpl-panel 的直系子项），
      //   它们才留在表单下沿之外（形状与搬之前一致：贴着面板底、只从右栏宽换成整栏宽）。
      // 长相直接吃弹窗那一族的 .modal-box / .modal-head / .modal-body / .modal-foot（内距、分隔线、
      // 页脚那两枚钮的配色都由 style.css/04 给），这一族只加一条「铺满被盖的那一片」。
      // 提交是页脚那颗「生成 HTML 模板」，不是选完文件即发（见文件头口径 6）。
      // ⚠ 提示词那一格必须留在 </label> **之后**：label 套着的任何控件都是那颗文件钮的替身，
      //   在里面打字会变成「一点就弹文件选择框」（跨语言围栏按 label 与 prompt 的先后取形）。
      + '      <div class="rtp-upload-form modal-box" data-rtp="upop-pop" hidden>'
      + '        <div class="modal-head"><span>根据上传文档生成 HTML 模板</span>'
      + '          <button class="x" type="button" data-rtp="upclose" title="关闭">✕</button>'
      + '        </div>'
      + '        <div class="modal-body">'
      // 2026-10-23 用户裁定：这一格不再只收 HTML，四种文档各走各的路**先转成 HTML**
      // （PDF 逐页转图交给视觉模型还原、Word 由本地排版引擎排、PPT 由本地排版引擎画、HTML 原样采用），
      // 再由后台 agent 整理成「模板语法 + 配套数据 JSON」——见 tplimport/source.go 那四条路的理由。
      // 文件框的 accept 就是这条路的外沿：列在里面的才是后端认的（handler 的 resumeTplExts 同一张表）。
      // 虚线框现在是**一个容器**（2026-10-25 用户截图裁定「上传文档应该调整到选中框内」）：
      // 原来框只套着那颗文件钮，选完文件那一行落在框**下面**，于是框里空着一条、框外多出一行——
      // 看着像「没选上」，而那一行恰恰是唯一回话「选中的是哪一份」的地方。
      // ⚠ 容器必须是 div 而不是把那一行塞进 label：label 套着的任何控件都是那颗文件钮的替身，
      //   而这一行自带一枚「✕ 去掉这份 / 中止」钮——塞进去之后点中止会连带弹一次文件选择框。
      + '          <div class="rtp-upload-drop">'
      + '          <label class="rtp-upload-btn" title="选一份 HTML / PDF / Word / PPT 文档，由它生成模板（一次一份）">'
      + '            + 选择文档（HTML / PDF / Word / PPT）'
      + '            <input type="file" accept=".html,.htm,.pdf,.docx,.pptx,.ppt" data-rtp="files" hidden />'
      + '          </label>'
      // 已选文件名那一行：提交改成按钮之后，选完文件不再自动发，界面得回个话「选中的是哪一份」。
      // ⚠ 这一行的**内容由 alRtpShowPicked 填**（它要按「有没有选中、在不在跑」长成两种样子：
      // 选中时带一枚 ✕「去掉这份重选」，跑起来时那一枚变「中止」），这里只留空壳。
      + '          <div class="rtp-upload-file" data-rtp="picked"></div>'
      + '          </div>'   // /rtp-upload-drop（框：文件钮 + 已选那一行）
      // 模板名那一格（2026-10-24 用户新增）：落盘那一对（<名>.html + <名>.json）就叫这个名字，
      // 也就是面板列表上那一行的名字。留空时**选完文件替他填文件名（去扩展名）**——
      // 见 alRtpFillNameFromFile；他自己敲过的名字不许被下一份文件的名字盖掉。
      // 2026-10-24 第二处改判：这一格同时是「落到哪一层」的唯一读数——写成 `目录/名字` 就落进那个目录
      // （右键某目录「新建模板」时预填目录前缀），栏顶那行「导入到」因此整撤。
      // ⚠ 用 div 不用 label：label 只属于上面那颗文件钮，套进去打字会变成「一点就弹文件选择框」。
      + '          <div class="rtp-name-row">'
      + '            <span class="rtp-name-tag">模板名称</span>'
      + '            <input class="rtp-name" type="text" data-rtp="tplname" spellcheck="false"'
      + '              placeholder="可留空＝用文件名；写成 目录/名字 就落进那一层目录" />'
      + '          </div>'
      // 说明书那一格（2026-10-25 用户裁定「把这个提示词默认显示到这个页面上。可手动修改」）：
      // 里面显示的**就是发出去的那一份正文**（读口 GET /template-library/upload-spec，它回的是
      // 后端那份 DefaultSpec()，不是前端另抄的一句概括），整格可改，留空＝后端回落缺省那一份。
      // ⚠ 它同样必须排在 </label> **之后**：label 套着的任何控件都是那颗文件钮的替身，
      //   在里面打字会变成「一点就弹文件选择框」（与下面提示词那一格同一条跨语言围栏）。
      + '          <div class="rtp-spec-row">'
      + '            <span class="rtp-spec-tag">发给模型的说明</span>'
      // 那一行小字的**内容住在 alResumeTemplatePaint**（它要按「在读／读到／读失败／人已改」四种状态换话），
      // 骨架这里只留空壳：写死一句会变成第二份账——界面上那句与真实状态可以各说一半。
      + '            <span class="rtp-spec-sub"></span>'
      + '          </div>'
      + '          <textarea class="rtp-spec" data-rtp="spec" spellcheck="false"></textarea>'
      + '          <textarea class="rtp-prompt" data-rtp="prompt" spellcheck="false" placeholder="整理要求（可留空），例如「只留最近三段经历」「姓名那一行放到右上角」"></textarea>'
      // 工具那一格（2026-10-27 用户裁定「可以设置需要调用那些工具」「有相应的临时工作目录」）：
      // 勾中的那几颗会随这一趟一起交（后端 newResumeTplTools 按只读基座再做一次减法），
      // 而它们读的文件、看的目录就是这一趟自己的会话目录（`<数据根>/work/tempagentloop/<名>-<id>/`，
      // 里面有转出来的底稿 draft.html）。
      // ⚠ 里面那些 chip 由 alResumeTemplatePaint 画（它要按「在读／读到／读失败／已勾哪几颗」换话），
      //   骨架这里只留空壳——写死一份就是第二套账。
      // ⚠ 那一枚容器带 data-rtp="tools" 只为让 paint 找得到它：它套着每一颗 chip，
      //   而 click 委托 closest('[data-rtp]') 会先从祖先认到它（act='tools' 没人认，直接 return）。
      //   勾选走下面的 change 委托，不吃这一下点击，所以这一处不影响勾选本身。
      + '          <div class="rtp-tools-head">'
      + '            <span class="rtp-tools-tag">这一趟允许调用的工具</span>'
      + '            <span class="rtp-tools-sub"></span>'
      + '          </div>'
      + '          <div class="rtp-tools" data-rtp="tools"></div>'
      // 说明句必须念到两件事：① 这一趟要**先转 HTML**（PDF 那一趟还得多等一次视觉模型）；
      // ② 不成功不落地。少了 ①，用户传一份 PDF 却看见「正在整理」会以为卡在整理那一步，
      // 而那一刻真正跑的是「页面图 → HTML」那一趟。
      // 2026-10-26 用户裁定「新建模板是生成 html 模板以及 json schema」，且「数据规则需要每个模板
      // 对应一个文件」：这一句要点明**两份产物**各自的来路与落点——
      //  · `<名>.html`        由后台 agent 整理出来，落进全局模板库；
      //  · `<名>.schema.json` 由后端按刚落盘那一份模板推导后**立即写盘**（同目录同主干）。
      // 两份都写到盘上，所以这里可以说「生成两份文件」；不写清第二份，
      // 用户会以为「数据规则」页那一格只是界面上的一次计算，改了不落地。
      + '          <div class="rtp-upload-hint">先把这份文档转成 HTML（PDF 逐页转图交给视觉模型还原，Word / PPT 由本地排版引擎转），再由后台 agent 生成 Go 模板语法的 HTML 模板，存进全局模板库（数据根下的 template/，全体员工共享）；随后按这份模板生成它的数据规则（JSON Schema），存成同名的 &lt;名&gt;.schema.json。一次一份，点「生成 HTML 模板」后要等模型跑完（PDF 要等两趟），不成功不落地。上面那颗颗工具一个都不勾时，这一趟模型只看这份文档；勾上的那些每真调用一次就多等一轮模型，而它读到的是这一趟自己的临时目录（数据根下的 work/tempagentloop/）</div>'
      + '        </div>'
      + '        <div class="modal-foot">'
      + '          <button class="btn ghost" type="button" data-rtp="upclose">取消</button>'
      // 提交钮带一枚转圈（2026-10-24 用户截图裁定「改成按钮正确旋转动画」）：这一趟同步等模型，
      // 短则一两秒、PDF 那趟要等两趟模型，光靠底下那句 .rtp-notice 说「在跑」是不够的——
      // 手按在的那颗钮自己得有动静，否则就是「点了没反应」那一族的老长相。
      // 转圈与文案各住一枚 span（不整个换掉按钮的 innerHTML）：按钮是事件委托的目标，
      // 换掉它就把正在点它的那一次点击一起换没了。
      // ⚠ 转圈那枚靠 hidden 开关，而它自带 display:inline-block —— 27 号样式片里
      //   必须配一条 .rtp-spin[hidden]{display:none}，否则它一直是转的（全局没有 [hidden] 兜底）。
      // ⚠⚠ 这两枚 span 的属性**必须叫 data-rtpgo，不能叫 data-rtp**：这一片的委托是
      //   closest('[data-rtp]')，而用户点按钮时点在的是**文字**上（e.target 是里面那枚 span）——
      //   用了 data-rtp，closest 先认到里面的 span、拿到 act='gotext'，于是没人认得这一下点击，
      //   按钮就此变成「点了完全没反应」（真 Chrome 里量到：上传压根没发出去）。
      //   取这两枚走 alRtpGoEl（按 data-rtpgo 找），与 alResumeTemplateEl 那套分开。
      + '          <button class="btn primary rtp-go" type="button" data-rtp="upgo">'
      + '            <span class="rtp-spin" data-rtpgo="spin" hidden></span>'
      + '            <span data-rtpgo="text">生成 HTML 模板</span>'
      + '          </button>'
      + '        </div>'
      + '      </div>'   // /rtp-upload-form（.rtp-body 的直系子项：整片面板归它盖）
      + '</div>'         // /rtp-body（上传表单盖的就是这一整块：左栏模板库 + 右栏页签与两格内容）
      + '<div class="rtp-notice" data-rtp="notice"></div>'
      // 「模板来源不是 builtin」那句现场提示（2026-10-23）：渲染节点在 upstream 档压根不读 theme
      // 那一格，而这一栏正是那一格的编辑器——不点破就是「选了 swiss、出来 classic」，
      // 且没有任何报错。它与 .rtp-notice（错误/提示）分开住：那一格会被下一次动作清掉，
      // 这一句只要档位没改就该一直在。
      + '<div class="rtp-warn" data-rtp="warn" hidden></div>';
      // 槽不在这一层：它 0 0 auto 的宽度若进了 .rtp-body 就成了行内第三列，
                     //   会把 .rtp-main 挤成 0——真机量到 data 只剩 22px 宽）
                     // 2026-10-23 用户截图裁定：面板底部那句 al-hint（点中哪一行/保存才落库/upstream 不读）
                     // 整段去掉——「保存」在弹窗右上角一直看得见，upstream 不读 theme 由 .rtp-warn 现场点破。
    host.appendChild(p);
    st.panel = p;
    // 事件委托：选行 / 各功能钮共用一套生命周期，比逐个绑省心（上传那枚是 label 套 input，
    // 点它由浏览器代劳，只有 change 要单独接）。
    // ⚠ 行与钮是**两套钩子**：行挂 `data-rtp-list`（li 上没有 data-rtp），其余钮挂 `data-rtp`。
    // 只 closest('[data-rtp]') 再从结果上认 data-rtp-list 的话，认到的是套着行的容器 `<ul>`，
    // 那一行永远选不中——面板看着在、点了完全没反应（真 Chrome 里量到：点 swiss 后选中态仍是 classic）。
    // 所以容器（.rtp-items）**一律不许带 data-rtp**：见上面 ul 那段的注释。
    p.addEventListener('click', function (e) {
      // 2026-10-24 起：树上的目录/模板操作（新建/删除目录、移入模板、删模板）全改走右键菜单
      // （见下面 contextmenu 与 alRtpCtxShow），行内不再有操作钮。于是这套 click 委托只剩四类：
      // ① data-rtp-tab：一级页签，必须第一，否则下面 closest('[data-rtp]') 一个都认不到。
      // ② data-rtp-sub：二级页签（2026-10-26 两级页签），必须紧跟一级——它同样长在一枚 button 上，
      //    落在 closest('[data-rtp]') 之前，否则二级那两颗钮会被认成「没挂钩子的普通按钮」。
      // ③ data-rtp：目录行的「展开/折叠」（左键点目录名）、上传表单的关闭与提交、模板代码页那几颗。
      // ④ data-rtp-list：模板行本身（点中即选中该模板）。行上没有 data-rtp，只能单认。
      var tabBtn = e.target.closest ? e.target.closest('[data-rtp-tab]') : null;
      if (tabBtn) { alResumeTemplateSwitchTab(m, tabBtn.getAttribute('data-rtp-tab')); return; }
      var subBtn = e.target.closest ? e.target.closest('[data-rtp-sub]') : null;
      if (subBtn) { alResumeTemplateSwitchTab(m, 'tpl', subBtn.getAttribute('data-rtp-sub')); return; }
      var t = e.target.closest ? e.target.closest('[data-rtp]') : null;
      if (t) {
        var act = t.getAttribute('data-rtp');
        var pa = t.getAttribute('data-path');
        // 上传表单的关与提交：开只从右键菜单那一条「新建模板」走（见 alRtpCtxRun），卡头那枚 ✕ 与
        // 页脚那枚「取消」只关（同一个钩子 data-rtp="upclose"，两枚钮一处落账）。收起不动文件格与
        // 提示词备忘里的草稿——那张表单常驻 DOM，收起来只是 hidden，重新点开还是他刚才填的那一份。
        if (act === 'upclose') { st.upOpen = false; alResumeTemplatePaint(m); }
        if (act === 'upgo') alResumeTemplateUpload(m);
        // 「已选那一行」上那颗钮（去掉这份 / 中止这一趟）：它长在 .rtp-upload-file 里，
        // 与上面那几颗同走一次委托，只是名字不同。
        if (act === 'upclear') alResumeTemplateClearPick(m);
        // 「模板代码」那一页三颗钮（2026-10-24 那一版叫「改模板」）：逻辑都在 04c 分片，这里只做转发。
        if (act === 'edgo') alResumeTemplateRevise(m);
        if (act === 'edsave') alResumeTemplateSaveCode(m);
        if (act === 'edrevert') alRtpEditRevert(m);
        // 「数据规则」那一页那颗「保存规则」（2026-10-26：规则可改、每模板一份文件）。
        if (act === 'rulesave') alRtpSaveSchema(m);
        // 开合：左键点目录行＝展开/收起它自己那一层（data-rtp=toggle，路径从 data-path 读）。
        // 纯换视图，不重拉（整棵树本来就在 st.tree 里；为「看一眼里面」发一次 GET 是把视觉账记到网络上）。
        // 新建/删除目录、把选中的模板移进来、删模板都改走右键菜单（见下面 contextmenu）。
        if (act === 'toggle') {
          if (!pa) return;
          if (st.open[pa]) delete st.open[pa]; else st.open[pa] = true;
          alResumeTemplatePaint(m);
          return;
        }
        return;
      }
      var row = e.target.closest ? e.target.closest('[data-rtp-list]') : null;
      if (row) { alResumeTemplateSelect(m, row.getAttribute('data-rtp-list')); return; }
    });
    // 右键菜单（2026-10-24 用户裁定）：树上不再放行内操作钮，右键在树这一片呼出菜单，
    // 面板别处（预览/表单）右键仍走浏览器默认。条目与分发见 alRtpCtxShow / alRtpCtxRun。
    p.addEventListener('contextmenu', function (e) {
      var dirRow = e.target.closest ? e.target.closest('.rtp-dir-row') : null;
      var item = e.target.closest ? e.target.closest('.rtp-item') : null;
      // 根层（列表空白处）用 .rtp-items 认，**不能**用 data-rtp="list"：那个钩子会占住
      // click 委托里 closest('[data-rtp]') 的命中位，把每一行的选中都吃成「什么都没发生」。
      var list = e.target.closest ? e.target.closest('.rtp-items') : null;
      var tg = null;
      // 2026-10-25 起这一栏是就地开合的树：目录行全是**真目录**（`..` 那一行已随下钻整条退场），
      // 所以不再需要「按钩子把 `..` 挡在外面」那一支。
      if (dirRow) {
        var nm = dirRow.querySelector('.rtp-name');
        tg = {
          kind: 'dir',
          path: dirRow.getAttribute('data-path'),
          name: nm ? nm.textContent : ''
        };
      } else if (item) {
        // 两条坐标各归各位（2026-10-26 起模板行的右键菜单同时要用这两条）：
        //  · id ＝ data-rtp-list（规范 id，出厂件是裸名），删除与选中认它；
        //  · path ＝ data-path（盘上那条真路径，出厂件是 `内置/classic`），凡是把行当「位置」算的都认它
        //    ——「它所在的那一层」、后端 TemplateRevealDir，都是按这一条量的。
        // 出厂件那两条差着一层，混着用的下场是「在此新建…」把东西建到库根去（界面却说在这一层里）。
        tg = { kind: 'tpl', id: item.getAttribute('data-rtp-list'),
          path: item.getAttribute('data-path') || item.getAttribute('data-rtp-list'),
          builtin: item.getAttribute('data-builtin') === '1' };
      } else if (list) {
        tg = { kind: 'root' };
      }
      if (!tg) return;
      e.preventDefault();
      // 出厂那 9 份**也给菜单**（2026-10-26 用户裁定「右击文件也需要弹出右击菜单」），
      // 只从条目里收走删除那一条（见 alRtpCtxShow）：后端 DeleteUserTemplate 按 IsBuiltinSlot 报死，
      // 给它挂一条必然失败的红东西就是装饰。理由写进回执，不许静默少一条——
      // 静默读起来就是「这一行坏了」，而 2026-10-24 之前这里确实是整片不给菜单。
      // 「目录那几条」出厂件也照给：它们落在这份模板所在的「内置」那一层，与这一份能不能删无关，
      // 而在那里新生成的是用户模板（不是出厂件），能删也能移。
      if (tg.kind === 'tpl' && tg.builtin) {
        m._rtp.receipt = '出厂模板「' + tg.path + '」可以在「HTML模板 › 模板代码」那一页直接改，但不能删除或移动：'
          + '它住在模板库的「内置」目录里，动走之后下次启动会按出厂那份在那里再补一枚同名的。'
          + '菜单里那几条「在此…」作用在它所在的「内置」这一层——想有一份归自己、能删能移的版式，'
          + '在别的目录或直接在这里用「在此新建模板」上传一份文档生成的就是用户模板。';
        alResumeTemplatePaint(m);
      }
      alRtpCtxShow(m, e.clientX, e.clientY, tg);
    });
    // file input 的 change 不走 click 委托：选文件得单独接一次。
    // ⚠ 它只把「选中的是哪一份」写到表单里那一行，**不发请求**（2026-10-23 改判）：这一趟要等模型
    //   跑完，提交权归页脚那颗「生成 HTML 模板」。选完即发＝表单里那颗「取消」永远来不及按。
    p.addEventListener('change', function (e) {
      var t = e.target;
      if (!t || !t.getAttribute) return;
      // 工具那一格（2026-10-27）：勾选只改这一份账，然后只重画**这一格**。
      // 为什么敢重画：chip 整片重写的判据是「名单签名」，勾选态刻意不在签名里
      //   （见 alRtpToolsPaint）——所以这一次重画换不掉用户刚点中的那枚 checkbox，
      //   却能让上面那一句「勾中 N 颗」当场跟上。不重画的账是那句读数会停在旧数字上，
      //   用户分不清自己到底点没点上（与「加了旋钮必须同批看得见」同一条理由）。
      // 两条分支各认各的属性（chip 带 data-rtp-tool、文件格带 data-rtp=files），
      // 所以这里先认 chip、认到了就不再走文件格那一条。
      var tn = t.getAttribute('data-rtp-tool');
      if (tn) {
        if (t.checked) m._rtp.toolSel[tn] = true; else delete m._rtp.toolSel[tn];
        alRtpToolsPaint(m);
        return;
      }
      if (t.getAttribute('data-rtp') === 'files') {
        // 选完文件顺手把模板名补上（留空才补）：这一格与「选中的是哪一份」同批落账，
        // 用户接着点「生成」时看到的就是最终会落到盘上的那个名字。
        alRtpFillNameFromFile(m);
        alResumeTemplatePaint(m);
      }
    });
    p.addEventListener('input', function (e) {
      if (!e.target || !e.target.getAttribute) return;
      var k = e.target.getAttribute('data-rtp');
      // 代码格：人敲过就标脏（「另存为」那一格已随 2026-10-24 的裁定撤掉，这里不再记它）。
      if (k === 'edcode') { st.code = e.target.value; st.codeDirty = true; }
      // 说明书那一格同一条道理：人敲过之后那次 GET 的回包（以及任何一次重画）都不许盖它。
      if (k === 'spec') { st.spec = e.target.value; st.specDirty = true; }
      // 数据规则那一格（2026-10-26 起可改）：同一条道理之外还多一条——标脏才让「保存规则」
      // 那颗钮亮起来（未改时不亮：没改动却让人按一次保存，是一次没有意义的写盘）。
      if (k === 'rule') { st.schema = e.target.value; st.schemaDirty = true; alRtpRulePaint(m); }
    });
    return p;
  }

  /**
   * 表单里「已选的是哪一份」那一行的唯一出口（2026-10-23 提交改成按钮之后新增；
   * 2026-10-24 起这一行还兼着「去掉这份 / 中止这一趟」那一枚钮）。
   *
   * 只**读**文件格、不写：清空文件格的是上传那条收尾链与 alResumeTemplateClearPick，
   * 它们清完会再走一次重画，这一行跟着回落到缺省句。
   *
   * 那枚钮两种样子：
   *  · 没在跑 —— 「✕ 去掉这份，重新选」：这一格选完不发，选错了必须能退回去，
   *    否则用户只能靠「再选一次覆盖」来改，而一旦他手滑选错又点了生成，那一趟模型的钱已经花出去了。
   *  · 正在跑 —— 「中止」：请求在飞的时候清文件格是没用的（这一份已经跟着请求发出去了），
   *    真正该做的是把那一趟停掉，所以同一颗钮换成中止，让 abort 落到 alResumeTemplateClearPick 里。
   *
   * ⚠ 文件名走 textContent 不走 innerHTML：它来自用户挑的文件，是外部输入。
   */
  function alRtpShowPicked(m) {
    var st = m._rtp;
    var line = alResumeTemplateEl(m, 'picked');
    if (!line) return;
    var box = alResumeTemplateEl(m, 'files');
    var f = box && box.files && box.files.length ? box.files[0] : null;
    // 一次只收一份（2026-10-25 用户裁定「已经选择了文件上面的选择文件就不要显示」）：
    // 选了文件就把那颗「+ 选择文档」藏起来，不给「再选第二份」的把手；去掉这份（✕、或中止后清掉）
    // 才再露出来。开关落在 label 的 hidden 上（27 号片配了 [hidden] 兜底，它自带 display:block）。
    var btn = box ? box.closest('.rtp-upload-btn') : null;
    if (btn) btn.hidden = !!f;
    line.textContent = '';
    if (!f) { line.classList.remove('on'); line.textContent = '还没选文件'; return; }
    line.classList.add('on');
    var tag = document.createElement('span');
    tag.className = 'rtp-up-tag';
    tag.textContent = st.busy ? '正在处理：' : '已选：';
    var nm = document.createElement('span');
    nm.className = 'rtp-up-name';
    nm.textContent = f.name;
    var x = document.createElement('button');
    x.type = 'button';
    x.className = 'rtp-up-clear';
    // 钩子走 data-rtp（与其余钮同一套委托）；它长在这一行里，closest 先认到的是它自己，
    // 不会被外层那一行抢走——这一行没有 data-rtp，只有 data-rtp="picked" 那枚容器。
    x.setAttribute('data-rtp', 'upclear');
    if (st.busy) {
      x.textContent = '中止';
      x.title = '中止这一趟（已经发出去的上传会被停掉，不会生成模板）';
      x.classList.add('busy');
    } else {
      x.textContent = '✕';
      x.title = '去掉这份，重新选';
    }
    line.appendChild(tag);
    line.appendChild(nm);
    line.appendChild(x);
  }

  /**
   * 文件名 → 模板名：只去掉最后一枚扩展名（2026-10-24）。
   * 与后端 handler 的 resumeTplIDOf 同一个算法，改一处要改两处（跨语言围栏按字面比对）。
   */
  function alRtpBaseName(fname) {
    var s = String(fname || '');
    var i = s.lastIndexOf('.');
    // 点在最前面（.gitignore 那一族）不算扩展名：整个砍掉就剩个空名字。
    return i > 0 ? s.slice(0, i) : s;
  }

  /** 名字那一格里「最后一段之前」的全部（含结尾那道 `/`）；没有目录前缀时是空串。
   *  2026-10-24 起这一格同时是「这一份落到哪一层」的唯一读数（栏顶那行「导入到」已撤）。 */
  function alRtpNameDir(v) {
    var s = String(v || '');
    var i = s.lastIndexOf('/');
    return i < 0 ? '' : s.slice(0, i + 1);
  }

  /** 名字那一格里最后那一段（不含目录前缀）。 */
  function alRtpNameLeaf(v) {
    var s = String(v || '');
    var i = s.lastIndexOf('/');
    return i < 0 ? s : s.slice(i + 1);
  }

  /**
   * 选完文件替他把模板名填上（2026-10-24 用户裁定「没录入模板名就把选中的文件名作为模板名」）。
   *
   * ⚠ 只在**最后那一段还是空的**时候填：他已经敲过名字时再拿文件名盖上去，
   * 是把用户写的东西无声换掉（换一份文件就丢一次名字），属于没有回执的丢稿。
   * 目录前缀不参与这个判断，也**照旧留着**（右键某目录「新建模板」预填的那一层，不该被选文件这一下冲掉）。
   */
  function alRtpFillNameFromFile(m) {
    var box = alResumeTemplateEl(m, 'files');
    var inp = alResumeTemplateEl(m, 'tplname');
    if (!box || !inp) return;
    var f = box.files && box.files.length ? box.files[0] : null;
    if (!f) return;
    if (alRtpNameLeaf(inp.value).trim()) return;
    inp.value = alRtpNameDir(inp.value) + alRtpBaseName(f.name);
  }

  /**
   * 「已选那一行」上那枚钮：没在跑时是**去掉这份**，正在跑时是**中止这一趟**（2026-10-24 新增）。
   *
   * 中断靠 AbortController：这一趟同步等在 fetch 上，PDF 那一条要等两趟模型（转图还原 + 整理），
   * 十几秒过去用户想改主意，界面上却只有一句「正在…」能看、没有任何把手——
   * 那与「点了完全没反应」是同一种观感。
   *
   * ⚠ 中止之后**不许**再走上传那条收尾链：那一链会把文件格清掉、把回执洗成空串，
   * 用户点中止换来的就变成「什么都没说」。由 st.aborted 这一枚标记把两条路分开。
   */
  function alResumeTemplateClearPick(m) {
    var st = m._rtp;
    if (!st) return;
    var box = alResumeTemplateEl(m, 'files');
    if (st.busy) {
      st.aborted = true;
      if (st.ctl) { try { st.ctl.abort(); } catch (e) { /* 已经结束的请求再 abort 是无害的 */ } }
      st.ctl = null;
      st.busy = false; st.busyText = '';
      st.error = '';
      st.receipt = '已中止这一趟：没有生成任何模板，也没改动你选的这份文档';
      alResumeTemplatePaint(m);
      return;
    }
    var name = box && box.files && box.files.length ? box.files[0].name : '';
    // 模板名那一格：**只有它最后那一段还等于刚被去掉的这份文件的名字时才清**（2026-10-24 用户裁定）。
    // 那是面板替他填的（文件都没了，那个名字也就没了着落）；他自己敲过的名字要留着——
    // 去文件多半是为了换一份、沿用同一个名字，整格清掉等于让他重写一遍。
    // ⚠ 清的是那一段，**目录前缀留着**：那一层是他右键某目录「新建模板」时点定的目标，
    // 与手里这份文件无关，一起清掉就等于把「要落到哪一层」这件事悄悄改回了根层。
    var inp = alResumeTemplateEl(m, 'tplname');
    var clearedName = false;
    if (inp && name && alRtpNameLeaf(inp.value) === alRtpBaseName(name)) {
      inp.value = alRtpNameDir(inp.value); clearedName = true;
    }
    if (box) box.value = '';
    st.error = '';
    st.receipt = name ? ('已去掉「' + name + '」，可以再选一份' + (clearedName ? '；模板名也一并清空了' : '；模板名留着没动')) : '';
    alResumeTemplatePaint(m);
  }

  /**
   * 按扩展名判这份文档走哪条路（与后端 handler 的 resumeTplExts 同一张表，改一处要改两处）。
   * 只有「PDF 要等两趟」这件事用得上它：HTML 直接被采用、Word / PPT 由本地排版引擎转，
   * 都不额外调模型，等待时念的那一句不一样——见 alResumeTemplateUpload 里那三分支。
   */
  function alRtpFileKind(name) {
    var s = String(name || '').toLowerCase();
    var i = s.lastIndexOf('.');
    var ext = i >= 0 ? s.slice(i) : '';
    if (ext === '.pdf') return 'pdf';
    if (ext === '.docx') return 'docx';
    if (ext === '.pptx' || ext === '.ppt') return 'pptx';
    return 'html';
  }

  /**
   * 「模板」这一栏的接线入口：04b 在弹窗打开时与「配置」栏整块重绘后各调一次（口径 2）。
   *
   * 幂等靠两件事：骨架只在宿主里没建过时建（建的时候才绑事件），列表只在没拉过时拉。
   * 只有本弹窗存在 theme 那一格（＝这一类节点挂得起这一栏）时才动手，否则一颗 plan 节点
   * 打开弹窗也会去 GET 一次模板库，那是白发的请求。
   */
  function alBindResumeTemplatePanel(m) {
    if (!m || !m.body) return;
    var field = alRtpThemeField(m);
    if (!field) return;
    if (!m.body.querySelector('#alRtpHost')) return;
    if (!m._rtp) m._rtp = alRtpState();
    var st = m._rtp;
    if (!alResumeTemplateBuild(m)) return;
    // 「模板来源」下拉（#alCfgTrMode）住在「配置」栏：切档位不会重绘这一栏，但也必须让上面那句
    // 「本轮读不读 theme」的提示跟着变——否则切回 builtin 之后那句红字还挂在那儿，说的是假话。
    // 标记挂在 st 上（跟着弹窗实例），同一颗弹窗重绘「配置」栏后不会重复挂第二层。
    if (!st.modeBound) {
      var modeSel = m.body.querySelector('#alCfgTrMode');
      if (modeSel) {
        modeSel.addEventListener('change', function () {
          if (m._rtp && m._rtp.panel) alResumeTemplatePaint(m);
        });
        st.modeBound = true;
      }
    }
    // 第一次进这一栏：格子里存的是什么就选中什么（那是库里的真值）。
    // 之后重绘会把格子换回原值，所以反过来把 st.sel 推回去——两边都只做「这一次该信谁」那一半。
    if (!st.sel && field.value) st.sel = field.value;
    alRtpPushTheme(m);
    alResumeTemplatePaint(m);
    if (st.loaded || st.busy) return;
    alResumeTemplateAskList(m).then(function () {
      if (!st.list.length) { alResumeTemplatePaint(m); return; }
      // 格子里存的那一行不在库里（配置漂移：上传的模板被删了）→ 改选第一套并立刻写回格子。
      // 不这么办就是「面板显示选中一套、保存写入另一个悬空 id」，而后端对悬空 id 只回落不判死——
      // 用户在面板上看到的与实际用的会分叉整整一轮。
      var hit = st.list.filter(function (x) { return x.id === st.sel; }).length > 0;
      if (hit) { alResumeTemplatePreview(m); return; }
      var want = st.sel;
      alResumeTemplateSelect(m, st.list[0].id);
      if (want) {
        st.error = '存的模板「' + want + '」已不在模板库里（多半被删了），已改选「' + st.list[0].name + '」——保存才会落库';
        alResumeTemplatePaint(m);
      }
    });
  }

  /**
   * GET 列模板库成一棵树（目录 + 模板，可多层嵌套）：2026-10-24 起这一栏是树形，
   * 真正的读口是 /template-library/tree。落两份账——st.tree（树，渲染用）与 st.list
   * （树里全部模板的扁平索引，选中/预览/删除按 path 反查用），两者同源。
   */
  function alResumeTemplateAskList(m) {
    var st = m._rtp;
    st.busy = true; alResumeTemplatePaint(m);
    return api('GET', alResumeTemplateUrl('/tree')).then(function (d) {
      st.tree = (d && d.tree) || [];
      st.list = alRtpFlattenTemplates(st.tree);
      st.loaded = true;
      st.error = '';
      // 整树重拉是唯一一处能知道「展开着的那一批还在不在」的时刻（删它、或删它的父层都会让它没了），
      // 所以收敛只挂在这里，不在每个删除动作里各写一遍。
      alRtpPruneOpen(m);
    }, function (e) {
      st.tree = []; st.list = [];
      st.error = (e && e.message) || '读取模板库失败';
    }).then(function () { st.busy = false; alResumeTemplatePaint(m); });
  }

  /**
   * 把一棵树压成「全部模板」的扁平数组（目录不要）：每个元素是 {id, path, name, builtin, hasData}。
   * **两枚坐标各干各的**（后端 tree.go 口径 4 那条 ⚠ 的前端这一半）：
   *  · id＝规范 id（出厂件是裸名 classic，其余与 path 同）——theme、选中态、预览与删除按它反查，
   *    存量画布里存的正是裸名，这里换成带层的 path 就会判定「存的模板已不在库里」。
   *  · path＝盘上真实相对路径（内置/classic）——只有按前缀算的算术认它（见 alRtpCountUnderPath）。
   * 后端没发 id 时（旧路由/旧测试夹具）回落 path，这一片才不会整栏选不中。
   */
  function alRtpFlattenTemplates(ns) {
    var out = [];
    (function walk(list) {
      (list || []).forEach(function (n) {
        if (n.type === 'dir') walk(n.children);
        else out.push({ id: n.id || n.path, path: n.path, name: n.name, builtin: !!n.builtin,
          hasData: !!n.hasData, hasSchema: !!n.hasSchema });
      });
    })(ns);
    return out;
  }

  /** 数一个目录路径下挂了多少份模板（含子目录，不含目录本身）；删目录前那句确认用。
   *  ⚠ 这里**必须**按 x.path 算而不是 x.id：出厂那 9 枚的 id 是裸名（classic），与「内置/」这个前缀
   *  拼不上，按 id 数就报「它下面没有模板」，而点下去真删掉 9 份——一句没有回执的谎。 */
  function alRtpCountUnderPath(tree, path) {
    var prefix = path + '/';
    var n = 0;
    (function walk(list) {
      (list || []).forEach(function (x) {
        if (x.type === 'dir') walk(x.children);
        else if (x.path && x.path.indexOf(prefix) === 0) n++;
      });
    })(tree || []);
    return n;
  }

  /** 整树重拉之后把「展开着但已经不在树里」的那几层剔掉：那一层被人删了，或它的父层被连锅端。
   *  留着的后果是列表上凭空多出一枚收着的行（树里没有它，界面上却占着一个开着的分支位置），
   *  而右键它的「新建目录」会把东西建进一个不存在的父层里，后端当场报错。 */
  function alRtpPruneOpen(m) {
    var st = m._rtp;
    Object.keys(st.open || {}).forEach(function (p) {
      if (!alRtpDirLive(st.tree, p)) delete st.open[p];
    });
  }

  /** 把某一层（连同它的祖先）记成展开：新建之后那一层若还收着，东西就建在看不见的地方。 */
  function alRtpOpenDir(st, dir) {
    if (!dir) return;
    st.open[dir] = true;
    alRtpOpenDir(st, alRtpParentDir(dir));
  }

  /** 上一层：'a/b' → 'a'，'a' → ''（库根）。 */
  function alRtpParentDir(dir) {
    if (!dir) return '';
    var i = dir.lastIndexOf('/');
    return i < 0 ? '' : dir.slice(0, i);
  }

  /**
   * 渲染**整棵树**（2026-10-25 用户裁定「右边的树型改成图三那种」）：与 dock「文件」面板同一套——
   * 目录行行首一枚三角（▸ 收起 / ▾ 展开），展开着的那一层就地长在它下面、按层缩进，
   * 收着的只画它自己一行。同一层内目录在前、模板在后；行内不放任何操作钮、
   * 不挂「内置/我的」标签（沿用上一轮裁定）。
   */
  function alRtpRenderTree(m) {
    var st = m._rtp;
    if (!st.loaded) return '<li class="rtp-empty">模板库读取中…</li>';
    var out = [];
    (function walk(list, depth) {
      var dirs = [], tpls = [];
      (list || []).forEach(function (n) { (n.type === 'dir' ? dirs : tpls).push(n); });
      dirs.forEach(function (n) {
        out.push(alRtpRenderDirRow(st, n, depth));
        if (st.open[n.path]) walk(n.children, depth + 1);
      });
      tpls.forEach(function (n) { out.push(alRtpRenderNode(m, n, depth)); });
    })(st.tree, 0);
    if (!out.length) {
      out = ['<li class="rtp-empty">' + (st.tree && st.tree.length
        ? '这一层还是空的：右键空白处可以新建目录，或「新建模板」上传一份文档'
        : '模板库里只有出厂那 9 套，还没有你自己传的') + '</li>'];
    }
    return out.join('');
  }

  /** 目录行：左键开合（三角长在行里，点它同一条路）。这一栏没有「选中一个目录」这件事
   *  （落到哪一层写在表单的「模板名称」那格里），所以单击就是开合——多看一层不该要多点一下。
   *  右键仍给全套动作（见 alRtpCtxShow）。 */
  function alRtpRenderDirRow(st, n, depth) {
    return '<li class="rtp-dir-row" data-rtp="toggle" data-path="' + esc(n.path) + '"'
      + ' style="padding-left:' + (6 + depth * window.mowenTreeIndent) + 'px"'
      + ' title="' + esc(n.name) + '（左键开合，右键更多操作）">'
      + window.mowenTreeTwisty(true, !!st.open[n.path])
      + '<span class="rtp-ico">' + window.mowenRowIcon(n.name, true) + '</span>'
      + '<span class="rtp-name">' + esc(n.name) + '</span>'
      + '</li>';
  }

  /** 模板行：只有 [图标 + 名字]。data-builtin 是右键那一段的类型判据：出厂那一行不给删除，
   *  其余照给（2026-10-26 用户裁定「右击文件也需要弹出右击菜单」）。胶囊撤掉之后这份信息只能挂在地上，
   *  不能靠标签文本现推。
   *  data-path 是**盘上那条真路径**（出厂件＝`内置/classic`），与 data-rtp-list（规范 id，出厂件＝裸名）
   *  是两回事：右键那几条「目录属性」的动作（在此新建…、把选中的模板移进来、算它所在的那一层）
   *  只能按前者算——按后者算，出厂件的父层会算成库根，库根里新建的东西与眼睛看着的那一层无关。
   *  ⚠ 行键与选中态都按**规范 id**（n.id）算，不是盘上那条 path：这一枚要写进 workConfig.theme，
   *  存量画布里存的就是裸名 classic；按 path 比对会让每一台升级过的机器都看着「没选中」，
   *  并在整树重拉那一刻把用户选好的版式悄悄改选成第一枚。 */
  function alRtpRenderNode(m, n, depth) {
    var st = m._rtp;
    // 选中态只在它所在的那一层画：st.sel 是节点配置里的 theme 值（要写进 workConfig），
    // 那一层收着也不许清它，所以别指望「看不见＝没选中」。
    var key = n.id || n.path;
    var on = (key === st.sel) ? ' on' : '';
    return '<li class="rtp-item' + on + '" data-rtp-list="' + esc(key) + '" data-path="' + esc(n.path) + '"'
      + ' data-builtin="' + (n.builtin ? '1' : '0') + '"'
      + ' style="padding-left:' + (6 + (depth || 0) * window.mowenTreeIndent) + 'px"'
      + ' title="' + esc(n.name) + '（右键更多操作）">'
      // 叶子也要那枚**同宽**的空位（mowenTreeTwisty 给的就是 .ftw-leaf）：
      // 没有它，模板行的图标比目录行左移一格，两行的竖线对不齐。
      + window.mowenTreeTwisty(false, false)
      + '<span class="rtp-ico">' + window.mowenRowIcon(n.name, false, 'html') + '</span>'
      + '<span class="rtp-name">' + esc(n.name) + '</span>'
      + '</li>';
  }

  /** 树里还活着的目录（按 path 精确找，含任意一层）；不存在时返回 false。
   *  2026-10-24 起它是名字格那串前缀的生死判据：栏顶那行「导入到」读数撤掉之后，
   *  「这一份要落到哪一层」只写在名字格里，那一层被删掉时界面上没有第二处会说破。 */
  function alRtpDirLive(tree, path) {
    var live = false;
    (function walk(list) {
      (list || []).forEach(function (x) {
        if (x.type === 'dir') {
          if (x.path === path) live = true;
          walk(x.children);
        }
      });
    })(tree || []);
    return live;
  }

  /** 整树重拉之后调：名字格里那串「目录/」若已指向盘上没有了的那一层（它被删了，或它的父层被连锅端了），
   *  就把前缀撤掉、**只留名字那一段**。留下的那一段是他自己敲的，与目录无关。
   *  不撤的后果是表单里写着一个已经不存在的落点，提交时后端报「目标目录不存在」——
   *  用户看见的是「我刚填的东西自己变了」，而真正的原因（那一层没了）在界面上没有任何地方交代过。 */
  function alRtpDropDeadNamePrefix(m) {
    var st = m._rtp;
    var inp = alResumeTemplateEl(m, 'tplname');
    if (!inp || !st || !st.loaded) return;
    var d = alRtpNameDir(inp.value);
    if (!d) return;
    if (!alRtpDirLive(st.tree, d.replace(/\/+$/, ''))) inp.value = alRtpNameLeaf(inp.value);
  }

  /** 新建目录：promptDialog 取目录名（根层或某目录下的子目录），POST /dirs 后整树重拉。 */
  function alRtpCreateDir(m, parentPath) {
    var st = m._rtp;
    var label = parentPath
      ? '请输入要建在「' + parentPath + '」下的子目录名称：'
      : '请输入新目录名称（将建在模板库根层）：';
    promptDialog(label).then(function (name) {
      name = (name || '').trim();
      if (!name) return;
      var full = parentPath ? parentPath + '/' + name : name;
      st.busy = true; st.error = ''; alResumeTemplatePaint(m);
      api('POST', alResumeTemplateUrl('/dirs'), { path: full })
        .then(function () {
          st.receipt = '已创建目录「' + full + '」';
          // 建完就把它展开（连同祖先）：树一次列全之后，收着的那一层＝建了却看不见，
          // 回执说「已创建」而列表上找不到它，读起来就是「建丢了」。
          alRtpOpenDir(st, full);
          st.loaded = false;
          return alResumeTemplateAskList(m);
        }, function (e) {
          st.error = (e && e.message) || '创建目录失败';
        })
        .then(function () { st.busy = false; alResumeTemplatePaint(m); });
    });
  }

  /** 删除目录：client 先数出含多少模板写进确认句，DELETE /dirs?path= 后整树重拉。 */
  function alRtpDeleteDir(m, path) {
    var st = m._rtp;
    if (!path) return;
    var count = alRtpCountUnderPath(st.tree, path);
    var msg = '删除目录「' + path + '」？\n'
      + (count ? '它下面有 ' + count + ' 份模板，会一并被删除。' : '它下面没有模板。')
      + '此操作不可恢复。';
    confirmDialog(msg).then(function (ok) {
      if (!ok) return;
      st.busy = true; st.error = ''; alResumeTemplatePaint(m);
      api('DELETE', alResumeTemplateUrl('/dirs') + '?path=' + encodeURIComponent(path))
        .then(function (d) {
          var c = (d && typeof d.count === 'number') ? d.count : count;
          st.receipt = '已删除目录「' + path + '」' + (c ? '，一并移除 ' + c + ' 份模板' : '');
          st.loaded = false;
          return alResumeTemplateAskList(m).then(function () { alRtpDropDeadNamePrefix(m); });
        }, function (e) {
          st.error = (e && e.message) || '删除目录失败';
          st.busy = false; alResumeTemplatePaint(m);
        });
    });
  }

  /** 把一份用户模板移到目录 to 之下（连同配套数据，后端在盘上真 rename 一次）。
   *
   *  2026-10-24 顶替 alRtpMoveBuiltin：那一路是给「盘上没有位置」的内置模板记 .layout.json 台账用的，
   *  出厂件现在自己就住在这棵树里，台账与虚拟的「内置」组一起退场，移动只剩一次真改名。
   *  目标目录由**右键的那一行目录**给（原来是先右键「设为导入目标」存进 st.dir、再右键模板点移动，
   *  两跳且中间那一步只在栏顶那一行读数上看得见——读数一撤它就变成没有读数的隐式状态，整条撤掉）。
   *  ⚠ 移完必须把选中态改到新的 id 上：id 就是「相对库根的路径」，路径变了而 theme 还指着旧那一条，
   *  保存下去就是一条悬空引用——后端对悬空 id 只回落不判死，于是实际用的与面板选中的分叉整整一轮。 */
  function alRtpMoveTpl(m, id, to) {
    var st = m._rtp;
    if (!id) return;
    if (!to) {
      st.error = '先在左边那一份上选它要去的目录，再在那一行目录上右键「把选中的模板移进来」';
      alResumeTemplatePaint(m);
      return;
    }
    st.busy = true; st.error = ''; alResumeTemplatePaint(m);
    api('POST', alResumeTemplateUrl('/move'), { path: id, dir: to })
      .then(function (d) {
        var newID = (d && d.template) || id;
        st.receipt = '已把模板「' + id + '」移到目录「' + to + '」';
        st.loaded = false;
        return alResumeTemplateAskList(m).then(function () {
          if (st.sel === id && alRtpRow(m, newID)) { alResumeTemplateSelect(m, newID); return; }
          alResumeTemplatePaint(m);
        });
      }, function (e) {
        st.error = (e && e.message) || '移动模板失败';
      })
      .then(function () { st.busy = false; alResumeTemplatePaint(m); });
  }

  // ── 右键菜单（2026-10-24 用户裁定：树上不再放行内操作钮，全走右键）──────────
  // 菜单本体（挂在 body 下的那枚 position:fixed + 「什么时候收起」那四条腿）住在
  // app.js/01b 的 mowenCtxOpen / mowenCtxClose，与 dock「文件」面板共用一份；这一片只管两件事：
  // ①这一行给哪几条 ②点了之后干什么。
  // 为什么菜单必须挂 body：.resume-tpl-panel 不许有 position/inset/z-index（跨语言围栏），左栏
  // .rtp-list 也没有定位，菜单若在面板里就会被列表的 overflow 裁掉、也盖不到节点弹窗之上。
  // 目标是哪一行/哪个目录，留在 alRtpCtxShow 的闭包里递给 alRtpCtxRun——菜单那一层不认识业务。

  /** 左栏当前选中的那一份能不能搬进目录 dir：得选着东西、不是出厂件、且还没在那一层（含其子层）里。
   *  这一枚是给右键菜单判「把选中的模板移进来」那条给不给的——一条点了必然报错的条目就是装饰。
   *  ⚠ 「还没在这一层里」按 row.path 算（盘上那条），不按 st.sel：后者是规范 id，出厂件那一个是裸名，
   *  与「内置/」这枚目录拼不上前缀。出厂件本来就在上一行被挡掉了，这一句是把尺子放对位置，不是补漏洞。 */
  function alRtpSelMovableInto(m, dir) {
    var st = m._rtp;
    if (!st || !st.sel || !dir) return false;
    var row = alRtpRow(m, st.sel);
    if (!row || row.builtin) return false;
    var at = row.path || row.id;
    return at !== dir && at.indexOf(dir + '/') !== 0;
  }

  /** 右键那一行交给系统文件管理器打开：目录开它自己，模板开**它所在的那一层**，空白处开模板库根。
   *  2026-10-26 用户点名补这一条，与 dock「文件」面板那条同名动作（act 都叫 explorer）共用一份形状；
   *  「路径 → 该打开哪一层」那一步在后端 render.TemplateRevealDir 里算（穿越段报死、落点须仍在库内、
   *  模板按列举那把尺找真名），前端只递树上那一行的 path。
   *  ⚠ 成功时不写回执：文件管理器开在应用外面，页面里说「已打开」没有用户看得见的事实可核对；
   *  只有后端报错才递进 st.error（多半是别的窗口把那一行删了，那里头点名让他先刷新）。 */
  function alRtpReveal(m, tg) {
    var st = m._rtp;
    if (!st) return;
    st.error = '';
    api('POST', alResumeTemplateUrl('/reveal'), { path: tg.kind === 'root' ? '' : (tg.path || '') })
      .then(null, function (e) {
        st.error = (e && e.message) || '打不开文件管理器';
        alResumeTemplatePaint(m);
      });
  }

  /** 呼出目标节点（目录 / 模板 / 根层空白）的右键菜单；条目按类型给，动作走 alRtpCtxRun。
   *  三类目标都呼得出菜单（2026-10-26 用户裁定「右击文件也需要弹出右击菜单」）；
   *  出厂那一行只按 target.builtin 收走删除那一条（后端挡死），其余照给。 */
  function alRtpCtxShow(m, x, y, target) {
    var st = m._rtp;
    var items;
    if (target.kind === 'dir') {
      items = [
        { act: 'toggle', label: st.open[target.path] ? '折叠' : '展开' },
        { act: 'newdir', label: '新建子目录' },
        { act: 'newtpl', label: '新建模板' }
      ];
      // 「把选中的模板移进来」排在删除前面，且只在左栏确实选着一份搬得动的模板时给
      // （2026-10-24 改判：移动的方向由**右键的这一行目录**定，不再先设一枚看不见的「导入目标」）。
      if (alRtpSelMovableInto(m, target.path)) items.push({ act: 'movein', label: '把选中的模板移进来' });
      items.push({ sep: true });
      // 「在资源管理器中打开」排在刷新前面（2026-10-26 用户点名补这一条），位置与 dock 文件面板同一条：
      // 创建类动作 → 分隔线 → 打开目录 → 刷新 → 删除。两处各排一队，以后改一处另一处就对不上。
      items.push({ act: 'explorer', label: '在资源管理器中打开' });
      items.push({ act: 'reload', label: '刷新' });
      items.push({ act: 'deldir', label: '删除目录', del: true });
    } else if (target.kind === 'tpl') {
      // 「目录那几条」（在此新建… / 把选中的模板移进来）落在**这份模板所在的那一层**
      // （2026-10-26 用户裁定「如果是目录的属性，那么把文件所在的上级目录作为操作对象」）：
      // 落在文件自己身上没有意义（往一个文件里建目录），落在库根又与他眼睛看着的那一层无关。
      // 与 dock「文件」面板那一行同一口径（07a 的 fileCtxDir 也是「目录＝自己、文件＝它的父层」），
      // 落点由 alRtpCtxRun 里那枚 dir 算，条目这一层只负责「给不给」。
      var home = alRtpParentDir(target.path || '');
      // 「刷新」三类目标都给（2026-10-25）：模板库是全员共享的，别人删了什么只能靠这一条要回来。
      // 「在资源管理器中打开」这一行开的是**它所在的那一层**（模板文件本身没有「打开它」这一说）。
      items = [
        { act: 'newtpl', label: '在此新建模板' },
        { act: 'newdir', label: '在此新建目录' }
      ];
      if (alRtpSelMovableInto(m, home)) items.push({ act: 'movein', label: '把选中的模板移进来' });
      items.push({ sep: true });
      items.push({ act: 'explorer', label: '在资源管理器中打开' });
      items.push({ act: 'reload', label: '刷新' });
      // 出厂那一行不给删除：后端 DeleteUserTemplate 按 IsBuiltinSlot 挡死，
      // 菜单里留一条点了必然报错的条目就是装饰（理由回执在 contextmenu 那一段按 tg.builtin 写）。
      if (!target.builtin) items.push({ act: 'del', label: '删除这份模板', del: true });
    } else {
      // 空白处＝库根（树一次列全，不再有「当前那一层」这回事）：在这里新建的东西就落在库根。
      items = [
        { act: 'newdir', label: '新建目录' },
        { act: 'newtpl', label: '新建模板' },
        { act: 'explorer', label: '在资源管理器中打开' },
        { act: 'reload', label: '刷新' }
      ];
    }
    window.mowenCtxOpen(x, y, items, function (act) { alRtpCtxRun(m, act, target); });
  }

  function alRtpCtxRun(m, act, tg) {
    // 空白处那一条的目标层＝库根（''）；右键点在某一枚目录行上时＝那一行（原有口径，不动）。
    var at = tg.kind === 'root' ? '' : (tg.path || '');
    // 目录那几条（新建 / 移进来）的落点（2026-10-26 用户裁定）：模板行 ⇒ **它所在的那一层，
    // 其余目标仍是它自己。少这一枚，右键一份模板「在此新建模板」会把东西建进这一份里面
    // （id 变成 `mbs/Magic Resume/新模板`）——界面说「在这里建」，盘上落的却在绝无此处的路径上。
    var dir = tg.kind === 'tpl' ? alRtpParentDir(at) : at;
    if (act === 'toggle') {
      if (m._rtp.open[at]) delete m._rtp.open[at]; else m._rtp.open[at] = true;
      alResumeTemplatePaint(m);
    } else if (act === 'reload') alResumeTemplateAskList(m);
    else if (act === 'explorer') alRtpReveal(m, tg);
    else if (act === 'newdir') alRtpCreateDir(m, dir);
    else if (act === 'deldir') alRtpDeleteDir(m, at);
    else if (act === 'movein') alRtpMoveTpl(m, m._rtp.sel, dir);
    // 删除认**规范 id**（st.list 里那一格），不认盘上路径：这两条只有出厂件不同，
    // 而按 path 去找会在 hit 那一格落空（回执上的名字就变成一串路径而不是「经典」）。
    else if (act === 'del') alResumeTemplateDelete(m, tg.kind === 'tpl' ? (tg.id || '') : (tg.path || ''));
    // 「新建模板」就是原来那枚「＋导入」点开的那张录入表单（2026-10-24 用户裁定：那颗钮撤掉，
    // 导入只从右键走）。在哪一层上呼的，这一份就落到哪：当场把那一层写进表单里
    // 「模板名称」那一格的前缀（`目录/`，可改可清），库根的空白处＝不写前缀、落根层。
    // ⚠ 前缀跟着 **dir** 走而不是 at：右键一份模板时这一层是它所在的那一层（at 是那份模板自己）。
    else if (act === 'newtpl') {
      m._rtp.upOpen = true;
      // 说明书那一格的正文只在表单打开这一刻要（2026-10-25）：进这一栏不预拉——它只服务于上传那一条腿。
      alRtpLoadSpec(m);
      // 工具清单同一条腿、同这一刻（2026-10-27）：那一格列的就是「这一趟允许勾哪几颗」，
      // 不打开表单没人需要它，也不必在进这一栏时白拉一次全仓清单。
      alRtpLoadTools(m);
      if (dir) {
        var inp = alResumeTemplateEl(m, 'tplname');
        // 只换前缀、留着他已经敲过的那一段名字：换一层目录不该把名字也一起清掉。
        if (inp) inp.value = dir + '/' + alRtpNameLeaf(inp.value);
      }
      alResumeTemplatePaint(m);
    }
  }

  /**
   * 切两级页签：一级（tab＝'tpl' / 'rule'）与二级（sub＝'preview' / 'code'，只在 tpl 下作数）。
   *
   * 只改状态与 .active，三格内容都常驻 DOM（见骨架里那几行注释）。两个参数各管一层、
   * 不合成一枚 key：一级页签上点了哪一颗就改哪一层，二级那一份**留在状态里不动**
   * （切到「数据规则」再切回来，看的还是上一次那一格——那正是两级页签该有的样子）。
   *
   * 切到「模板代码」时顺手把源码读一次（那一页没有源码就是一格空框，看不出是没加载还是模板是空的）；
   * 切到「数据规则」时顺手把 schema 读一次（同一条理由：一个空框会被读成「这一页没做」）。
   */
  function alResumeTemplateSwitchTab(m, key, sub) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    // 一级页签两档：tpl（HTML 模板）/ rule（数据规则）。
    if (key !== 'tpl' && key !== 'rule') return;
    if (sub !== undefined && sub !== null && sub !== 'preview' && sub !== 'code') return;
    st.tab = key;
    if (sub) st.sub = sub;
    // ⚠ 两趟懒加载**排在重画之前**：它们会把 schemaBusy / edBusy 当场置上，
    // 先重画会让这一格先念一句「模板里没有任何引用」（还没读就说结论），
    // 下一帧才换成「正在推导…」——一句假话闪一下，正是这一族最忌讳的那种读数。
    if (st.tab === 'tpl' && st.sub === 'code') alRtpEditEnsure(m);
    if (st.tab === 'rule') alRtpLoadSchema(m);
    alResumeTemplatePaint(m);
  }

  // 「必须写出内容的栏目」这一组多选框从「配置」栏搬到了「模板」栏（2026-10-22 用户裁定
  // 「把多选框放到模板 tab 页」），随后按同日第二刀搬进那一栏的「数据 JSON」页里，
  // 2026-10-26 那一页撤掉（用户裁定「这里只有模板及模板约束」）之后随同一条理由搬进「数据规则」页
  // ——它勾的是「这份数据必须写出哪几栏」，与这一页显示的 JSON Schema 是同一件事的两面：
  // schema 说模板能读什么，这一组说你要求它必须写出什么。
  // 渲染仍然只有这一处：本片的 alRtpMovedRender 只给约束节点灌进那个槽，「配置」栏不再留第二份
  //（两处各画一份，改一处另一处就开始漂）。
  // 「导出的格式(formats)」这一组已在 2026-10-23 改判**搬回「配置」栏**（渲染节点编辑不需要模板预览，
  // 导出格式作配置项更顺手），由 `04` 的 alTrFormatsField 画；这一栏不再碰它，读回链一个字没改：
  // 两组勾选框都仍住在 m.body 里，alReadNodeConfig 仍按 [data-mc-sec]:checked / [data-dc-format]:checked 取。
  function alResumeSectionsField(cfg, st) {
    // requireSections 的存法是逗号分隔的字符串（后端 splitSectionList 认逗号/顿号/分号/换行），
    // 面板把它摊成勾选框：自由文本里手打一个错名字就是一条静默失效的要求，
    // 而后端对表外名字只点名不判死——面板不该提供一条「填了但没人执行」的入口。
    //
    // 2026-10-25 用户裁定「基本信息 / 教育经历 / 工作经历 / 项目 / 证书 这种信息默认从文档结构中抽取，
    // 不要写死」：这一串的取值域**不再是前端手抄的那份清单**，而是选中那份模板自己声明的顶层栏目
    // （GET /template-library/schema 的 roots，出处是 render.DocSchemaOf 从模板文本反推）。
    // 于是这一格跟着模板长：选内置 classic 是 basic/experience/…，选一份上传的接口文档就是它自己的章节名。
    var need = {};
    String((cfg && cfg.requireSections) || '').split(/[,，、;；\s]+/).forEach(function (k) { if (k) need[k] = true; });
    var roots = (st && st.roots) || [];
    var one = function (k, tail) {
      return '<label class="switch"><input type="checkbox" data-mc-sec="' + k + '" value="' + k + '"' +
        (need[k] ? ' checked' : '') + '> ' + k + (tail || '') + '</label>';
    };
    // 模板里没有、节点配置里却已经勾着的那些**照样列出来**，并当场点明它不在模板里：
    // 读回链按 [data-mc-sec]:checked 取值，不列出来就是「一保存就把用户原来勾的那几栏抹掉」，
    // 而那正是没有任何回执的那种丢配置。
    var extra = Object.keys(need).filter(function (k) { return roots.indexOf(k) < 0; }).sort();
    var boxes = roots.map(function (k) { return one(k); })
      .concat(extra.map(function (k) { return one(k, '（这份模板里没有这一栏）'); })).join('');
    return '<div class="form-group rtp-fg"><label>必须写出内容的栏目(requireSections)</label>' +
      '<div class="al-cap-section al-cap-chk-row">' + boxes + '</div>' +
      '<div class="al-hint">' + alRtpSectionsHint(st, roots.length, extra.length) + '</div></div>';
  }

  /**
   * 那一格下面的小字：说清这一串栏目是**从哪儿来的**、以及此刻为什么列不出东西。
   *
   * 四种等待/空态都必须有话说（记忆里的老坑：一个空框会被读成「这功能没做」）：
   * 还没选中模板、正在读、读失败、模板本身没有 {{.栏}} 引用。
   */
  function alRtpSectionsHint(st, rootCount, extraCount) {
    if (st && st.schemaBusy) return '正在读取这份模板自己声明的栏目…';
    if (st && st.schemaFailed) return '没读到这份模板的形状（关掉弹窗重开可再读一次）。下面只列着节点原来已勾的那几栏。';
    if (!st || !st.sel) return '先在左边选中一份模板：这一串就是那份模板自己声明的栏目，换一份跟着换。';
    if (rootCount === 0 && extraCount === 0) return '这份模板里没有任何 {{.栏目}} 引用，这一格没有可勾的栏目。';
    if (rootCount === 0) return '这份模板里没有任何 {{.栏目}} 引用；下面那几栏是节点原来已勾的，模板里没有它们。';
    return '这一串来自选中的那份模板（按模板里的引用现推），不是出厂那套固定栏目名。';
  }

  /**
   * 读一次选中模板的数据规则：**「数据规则」那一页与「必须写出内容的栏目」那一格的唯一出处**
   * （2026-10-26 把原来只为勾选框服务的 alRtpLoadRoots 扩成这一枚）。
   *
   * 一份回包喂两个读者：schema 进那一页（只读展示），roots 进勾选框那一格（取值域）。
   * 合成一次 GET 而不是各读一次：两处各拿一份就是两笔账，而它们本来就是同一次推导的两个样子。
   *
   * 只对**同一份模板**读一次（st.schemaFor 记着归属；失败也要把它落下来，
   * 否则「重画 → 再读 → 失败 → 再重画」会在页面上无限重试发请求）。
   * 换模板由 alResumeTemplateSelect 触发（那一处必发，因为 id 变了）；
   * 切到「数据规则」那一页由 alResumeTemplateSwitchTab 触发（切回来时若已经是这一份就直接返回）。
   *
   * ⚠ 不再按 movedArgs（＝只有约束节点才读）放行：schema 是**模板**的属性，
   *   渲染节点同样要能在这一页上看它——那一格勾选框才只属于约束节点。
   */
  function alRtpLoadSchema(m) {
    var st = m._rtp;
    if (!st) return;
    var id = st.sel || '';
    if (!id) {
      st.roots = []; st.schema = ''; st.schemaFor = ''; st.schemaFailed = false;
      st.schemaDirty = false; st.schemaFrom = false; st.schemaFile = '';
      alRtpMovedRepaint(m); return;
    }
    if (st.schemaFor === id) return;
    if (st.schemaBusy) return;
    st.schemaBusy = true;
    api('GET', alResumeTemplateUrl('/schema') + '?template=' + encodeURIComponent(id)).then(function (d) {
      st.schemaBusy = false;
      st.roots = (d && d.roots) || [];
      st.schema = (d && d.schema) || '';
      st.schemaFor = id;
      // 显示着的这份是盘上那一枚文件（fromFile）还是按模板现推的：那一句来源说明按它换话，
      // 「保存规则」写的是哪一枚文件也按它念（file）。两格同一次回包，与 schema 同一笔账。
      st.schemaFrom = !!(d && d.fromFile);
      st.schemaFile = (d && d.file) || '';
      st.schemaFailed = false;
      alRtpMovedRepaint(m);
      alResumeTemplatePaint(m);
    }, function () {
      st.schemaBusy = false;
      st.roots = [];
      st.schema = '';
      st.schemaFor = id;
      st.schemaFrom = false;
      st.schemaFile = '';
      st.schemaFailed = true;
      alRtpMovedRepaint(m);
      alResumeTemplatePaint(m);
    });
  }

  /**
   * 「保存规则」：把数据规则那一格里这一版写进这份模板自己的 `<名>.schema.json`。
   *
   * 三个要点：
   *  · 只覆盖**当前选中的那一份**（与保存模板代码同一条出路），写的是「数据规则」页顶部念的
   *    那枚文件——改完之后这一页就从「现推的那一版」变成「盘上那一版」（fromFile 翻真）。
   *  · 不占 st.busy（那是上传的闸门），等待由 .rtp-notice 念一句「正在保存数据规则…」。
   *  · 存完把 dirty 落回 false：那一格从此是干净的盘上那一版，再重画也不许盖掉它。
   */
  function alRtpSaveSchema(m) {
    var st = m._rtp;
    if (!st || !st.sel) { st.error = '先在左边选中一份模板，再保存它的数据规则'; alResumeTemplatePaint(m); return; }
    if (st.schemaSaving) return;
    var box = alResumeTemplateEl(m, 'rule');
    var text = box ? box.value : st.schema;
    if (!String(text).trim()) { st.error = '数据规则是空的，没有保存'; alResumeTemplatePaint(m); return; }
    st.error = '';
    st.schemaSaving = true;
    st.busyText = '正在保存数据规则…';
    alResumeTemplatePaint(m);
    api('POST', alResumeTemplateUrl('/schema'), { template: st.sel, schema: text }).then(function () {
      st.schemaSaving = false;
      st.schema = text;
      st.schemaDirty = false;
      st.schemaFrom = true;
      st.schemaFor = st.sel;
      st.receipt = '数据规则已保存进「' + (st.schemaFile || (st.sel + '.schema.json')) + '」'
        + '（与模板同目录同住，删模板／搬模板都跟着走）';
      alResumeTemplatePaint(m);
    }, function (e) {
      st.schemaSaving = false;
      st.error = (e && e.message) || '保存数据规则失败';
      alResumeTemplatePaint(m);
    });
  }

  /**
   * 栏目读回来之后**原地重画**那一格。
   *
   * 重画前先把页面上当前勾着的那几栏并进配置：读回来的这一趟可能落在人刚点完一格之后，
   * 直接拿上一次那一份 cfg 重画会把刚勾的取消掉（没有任何回执的那种丢动作）。
   */
  function alRtpMovedRepaint(m) {
    var st = m._rtp, a = st && st.movedArgs;
    if (!a) return;
    var box = alResumeTemplateEl(m, 'moved');
    var checked = [];
    if (box) {
      Array.prototype.forEach.call(box.querySelectorAll('[data-mc-sec]:checked'), function (i) { checked.push(i.value); });
    }
    var cfg = {};
    Object.keys(a.cfg || {}).forEach(function (k) { cfg[k] = a.cfg[k]; });
    var merged = {}, list = [];
    String(cfg.requireSections || '').split(/[,，、;；\s]+/).concat(checked).forEach(function (k) {
      if (k && !merged[k]) { merged[k] = true; list.push(k); }
    });
    cfg.requireSections = list.join(',');
    alRtpMovedRender(m, a.t, cfg);
  }

  /**
   * 把「配置」栏里搬过来的那组多选框灌进「模板」栏的「数据规则」页（2026-10-22 用户裁定
   * 「把多选框放到模板 tab 页」→ 同日再定「放到数据 JSON 页」→ 2026-10-26 那一页撤掉后随它
   * 搬进「数据规则」页：它勾的就是这份数据必须写出哪几栏，与那一页的 schema 是同一件事）。
   * 现在只剩约束节点这一组：必须写出内容的栏目(requireSections)。「导出的格式(formats)」
   * 已于 2026-10-23 改判搬回「配置」栏，由 `04` 的 alTrFormatsField 画，这里不再二选一。
   * 两组都仍在 m.body 里，读回链还按 [data-mc-sec]:checked / [data-dc-format]:checked 取，一个字没改。
   */
  function alRtpMovedRender(m, t, cfg) {
    var box = alResumeTemplateEl(m, 'moved');
    if (!box) return;
    // 记下这一格是按谁画的，栏目形状读回来时要原地重画同一格（见 alRtpMovedRepaint）。
    if (m._rtp) m._rtp.movedArgs = { t: t, cfg: cfg || {} };
    var html = '';
    // 约束节点＝必须写出内容的栏目(requireSections)；渲染节点的「导出的格式(formats)」已在
    // 2026-10-23 用户裁定里搬回「配置」栏（渲染节点编辑不需要模板预览，导出格式作配置项更顺手），
    // 这一栏不再画它，否则与「配置」栏里的那份重复、改一处另一处就漂。
    if (t === 'model-constraint') {
      html = alResumeSectionsField(cfg || {}, m._rtp);
    }
    box.innerHTML = html;
    box.hidden = !html;
    // 取值域（与「数据规则」页那份 schema）**在这一格之外**单独读一次：它服务两个读者，
    // 不能只因为这个槽存在才去读（渲染节点的槽是空的，但那一页照样要显示 schema）。
    if (m._rtp) alRtpLoadSchema(m);
  }

  /** 选一套模板：写进 theme 那一格、更新选中态、显隐删除钮（仅用户模板可删），并立刻按当前数据预览。 */
  function alResumeTemplateSelect(m, id) {
    var st = m._rtp;
    var changed = st.sel !== id;
    st.sel = id;
    st.error = '';
    // 换了一份就作废代码格里那一版（留着就是「改 A、存到 B 上」这条串台）。
    if (changed) { st.code = ''; st.codeFor = ''; st.codeDirty = false; }
    // 换了一份模板＝换了一整份数据规则：那一页与勾选框那一格必须跟着重新去读
    // （schemaFor 与 sel 不同才会真发请求，没换选中时这一句直接返回，不重复发 GET）。
    // ⚠ 草稿一并作废（2026-10-26 规则可改之后新增的第三处草稿）：人改过 A 的规则没保存、
    // 再点中 B，那一格若还留着 A 的字，「保存规则」就把 A 的规则写进 B 的文件里——
    // 与代码格那条串台是同一个形状的错，只是这一回没有回执可查（两份模板的规则长得都像 JSON）。
    if (changed) { st.schemaDirty = false; st.schemaFrom = false; st.schemaFile = ''; }
    if (changed) alRtpLoadSchema(m);
    alRtpPushTheme(m);
    alResumeTemplatePaint(m);
    alResumeTemplatePreview(m);
    if (st.tab === 'tpl' && st.sub === 'code') alRtpEditEnsure(m);
  }

  /** 库里那一行的回执（含 hasData）；没拉到列表或那一行不存在时返回 null。 */
  function alRtpRow(m, id) {
    var st = m._rtp;
    if (!st || !id) return null;
    return st.list.filter(function (x) { return x.id === id; })[0] || null;
  }

  /** POST 预览：取所选模板的**原有样式**（后端不执行任何数据），回包 html 灌进 iframe srcdoc。 */
  function alResumeTemplatePreview(m) {
    var st = m._rtp;
    // 渲染节点不挂预览格（这一栏没有 iframe）：选模板/切档位时直接跳过，不发无用的 /preview 请求。
    // 它也没有数据可看——真数据由上游节点交，不为一个不显示的渲染去发一次请求。
    if (!alResumeTemplateEl(m, 'iframe')) return;
    if (!st || !st.sel) return;
    // 只发 {template}：data 那一格已经没有读者（2026-10-26 用户裁定「预览示例不需要，砍掉」，
    // 同日截图批注再裁定「不进行空数据预览渲染。预览模板原有样式」——后端连空数据执行都不做，
    // 原样回模板字节）。
    st.busy = true; st.error = ''; alResumeTemplatePaint(m);
    api('POST', alResumeTemplateUrl('/preview'), { template: st.sel })
      .then(function (d) {
        var frame = alResumeTemplateEl(m, 'iframe');
        if (frame) {
          // 翻页要等 srcdoc 那一份文档真的排完再动手：算法读的是 offsetTop/scrollHeight，
          // 内容还没进去时量出来的全是 0，判据会认为「全都装得下」而一张纸都不切。
          // 每次赋值 srcdoc 都会再触发一次 load，所以这里不用先注销——换一份模板仍是同一只钩。
          frame.onload = function () { alRtpPaginate(frame); };
          frame.srcdoc = alRtpPreviewDoc((d && d.html) || '');
        }
        st.error = '';
      }, function (e) {
        st.error = (e && e.message) || '预览失败';
      }).then(function () { st.busy = false; alResumeTemplatePaint(m); });
  }

  /**
   * 打开表单那一刻拉一次「发给模型的说明」（2026-10-25 用户裁定：这一份要在页面上看得见、可手动改）。
   *
   * 只在这里读、不在别处拼：页面上那一份与发出去的那一份必须**逐字相同**，所以正文只能有后端一个出处
   * （GET /template-library/upload-spec 回的就是 tplimport.DefaultSpec()）。前端若自己写一段概括，
   * 用户改的就是他看不见的那一版。
   * 拉一次就够（specLoaded）：那张表单常驻 DOM，重复点开不必再发一次 GET，
   * 而失败时把 specLoaded 留着 false——下次点开还有机会拿到，且界面上那一格是空的（不是假的缺省文案）。
   * ⚠ 不占 st.busy：那枚是上传的闸门，借它会把提交钮画成按不动、把下面那句等待读数换成「正在整理」。
   * 人已经改过那一格（specDirty）时拉回来的那份**不覆盖**他敲的字（那是没有回执的丢稿）。
   */
  function alRtpLoadSpec(m) {
    var st = m._rtp;
    if (st.specLoaded || st.specLoading) return;
    st.specLoading = true;
    api('GET', alResumeTemplateUrl('/upload-spec')).then(function (d) {
      st.specLoaded = true; st.specLoading = false;
      if (!st.specDirty) st.spec = (d && d.spec) || '';
      alResumeTemplatePaint(m);
    }, function () {
      st.specLoading = false;
      alResumeTemplatePaint(m);
    });
  }

  /**
   * 打开表单那一刻拉一次「全仓有哪些工具」（2026-10-27 用户裁定「可以设置需要调用那些工具」）。
   *
   * 清单只由后端一处给（GET /api/tools，与全屏能力自检那同一枚读口），前端**不另抄一份工具名**：
   * 抄一份就又多一处在代码里写死的名单，而注册表会长工具。
   * 当场只留 readOnly=true 的那些——后端 newResumeTplTools 的基座是 PolicyReadOnly，
   * 可写那颗勾上去也永远开不出来；把它们列进界面等于挂一颗按下去什么也不会发生的钮
   * （与「加了旋钮必须真生效」同一条理由）。
   * 只拉一次（toolsLoaded），失败把账留着 false：那一格会明说「没读到」，不假装有清单。
   * ⚠ 不占 st.busy（那是上传的闸门），与说明书那一格同一条理由。
   */
  function alRtpLoadTools(m) {
    var st = m._rtp;
    if (st.toolsLoaded || st.toolsLoading) return;
    st.toolsLoading = true;
    alResumeTemplatePaint(m);
    api('GET', '/api/tools').then(function (d) {
      st.toolsLoading = false; st.toolsLoaded = true;
      var all = (d && d.tools) || [];
      var keep = [];
      for (var i = 0; i < all.length; i++) {
        var one = all[i];
        if (one && one.name && one.readOnly === true) keep.push(one);
      }
      st.toolList = keep;
      // 勾中却不再存在的名字一律收回：后端名单外那颗压根不会进下发清单，
      // 页面上留着一颗勾着的 chip 就是「看着生效、其实没生效」。
      for (var n in st.toolSel) {
        if (!Object.prototype.hasOwnProperty.call(st.toolSel, n)) continue;
        var found = false;
        for (var j = 0; j < keep.length; j++) if (keep[j].name === n) found = true;
        if (!found) delete st.toolSel[n];
      }
      alResumeTemplatePaint(m);
    }, function () {
      st.toolsLoading = false;
      alResumeTemplatePaint(m);
    });
  }

  /**
   * 工具那一格的同步点（2026-10-27）：清单读回来只有 st.toolList 这一笔账，落进界面在这里做。
   *
   * ⚠ chip 只在**清单本身**变了时才整片重写（按签认名单，不按签认勾选）：
   *   用户刚点中的那枚 checkbox 一旦被 innerHTML 换掉，他看到的就是一闪而过的勾选态，
   *   而那一闪根本分不清是「没勾上」还是「重画把刚勾上的换掉了」——这种错最难查。
   *   勾选态由 change 委托直接记进 st.toolSel，这里只在重写那一次按账回显。
   * 名字与说明一律走 textContent / title：它们来自后端的注册表，是外部输入。
   */
  function alRtpToolsPaint(m) {
    var st = m._rtp;
    if (!st.panel) return;
    var box = alResumeTemplateEl(m, 'tools');
    var sub = st.panel.querySelector('.rtp-tools-sub');
    if (!box) return;
    var list = st.toolList || [];
    var picked = 0;
    for (var i = 0; i < list.length; i++) if (st.toolSel[list[i].name]) picked++;
    if (sub) {
      sub.textContent = st.toolsLoading ? '正在读全仓的工具清单…'
        : (!st.toolsLoaded ? '还没读到工具清单（关掉重开可再读一次）；现在交出去的那一趟不会带任何工具'
          : (!list.length ? '这一趟没有任何只读工具可以开放（可写的那几颗后端一律不放）'
            : ('只读的那几颗才列得出来；勾中 ' + picked + ' 颗这一趟才真能调用，一颗都不勾＝模型只看这份文档')));
    }
    var sig = list.map(function (one) { return one.name; }).join(',');
    if (box.dataset.rtpToolsSig !== sig) {
      box.dataset.rtpToolsSig = sig;
      while (box.firstChild) box.removeChild(box.firstChild);
      list.forEach(function (one) {
        var lab = document.createElement('label');
        lab.className = 'rtp-tool';
        var cb = document.createElement('input');
        cb.type = 'checkbox';
        cb.setAttribute('data-rtp-tool', one.name);
        cb.checked = !!st.toolSel[one.name];
        lab.appendChild(cb);
        var tx = document.createElement('span');
        tx.textContent = one.name;
        tx.title = one.description || '';
        lab.appendChild(tx);
        box.appendChild(lab);
      });
    }
    // 禁用态每次都同步（它不参与签名）：这一趟在跑的时候不许改这一趟的名单——
    // 改了也不会生效（请求已经发出去了），但界面上会留下一堆「勾着却没生效」的格子。
    Array.prototype.forEach.call(box.querySelectorAll('input[data-rtp-tool]'), function (cb) {
      cb.disabled = !!st.busy;
    });
  }

  /**
   * 上传一份 HTML 文档，交后台 agent 整理成一份 HTML 模板（数据规则由后端按模板推导）。
   *
   * multipart 只能裸 fetch（api() 只发 JSON），所以信封在这里自己拆。
   * 这一趟是**同步**的（2026-10-23 用户裁定「同步等，面板显示正在整理」）：请求发出去后要等模型
   * 跑完，短则几秒长则几十秒，所以发出去那一刻就把 .rtp-notice 挂上那句「正在调用模型整理…」，
   * 并挡住第二份并发（两趟同时在跑＝两条回执乱序落地，面板会选中后跑完的那一份却说不清）。
   * 后端整趟不成功什么都不写（含模型没配），这边只回一句错——不假装「原样存下来了」。
   */
  function alResumeTemplateUpload(m) {
    var st = m._rtp;
    var box = alResumeTemplateEl(m, 'files');
    if (!box || !box.files || !box.files.length) {
      // 那颗提交钮在没选文件时按得下去（它不像原来那样由「选完文件」触发），必须回个话，
      // 否则就是「点了完全没反应」这一族的老长相。
      st.error = '先选一份文档（HTML / PDF / Word / PPT），再点「生成 HTML 模板」';
      alResumeTemplatePaint(m);
      return;
    }
    if (st.busy) {
      st.error = '上一份还在整理中，等它回话再传下一份';
      box.value = '';
      alResumeTemplatePaint(m);
      return;
    }
    // 不再另问一扇确认窗（2026-10-23 改判）：这一趟的代价由那张铺满右栏的录入表单承担，
    // 页脚那颗「生成 HTML 模板」就是同意本身，表单里那句「要等模型跑完」已经把原来问句里的
    // 信息写在界面上面了。再弹一扇窗等于同一件事问两遍、还要用户多点一次。
    var promptBox = alResumeTemplateEl(m, 'prompt');
    var nameBox = alResumeTemplateEl(m, 'tplname');
    var specBox = alResumeTemplateEl(m, 'spec');
    var fname = box.files[0].name;
    var kind = alRtpFileKind(fname);
    var fd = new FormData();
    fd.append('files', box.files[0]);
    if (promptBox && promptBox.value.trim()) fd.append('prompt', promptBox.value.trim());
    // 模板名随这一趟一起交（2026-10-24）：留空时后端回落成文件名（去扩展名），
    // 与前端 alRtpBaseName 同一个算法。交了它，盘上那一对就按用户起的名字落。
    // 2026-10-24 改判：名字里那一段目录（`杂志/我的模板`）就是「落到哪一层」的唯一出处——
    // 原来另有一枚「当前浏览层」状态在交出去之前拼到名前，栏顶那行读数一撤它就成了看不见的
    // 隐式状态，整撤（那一层本身也随 2026-10-25 的树形改判退场：树一次列全，没有「当前层」）。
    // 逐段净化（去 .html 扩展名、剔非法字符）由后端 safeUserTemplateID 兜底，净化后的真名随回包念给界面。
    if (nameBox && nameBox.value.trim()) fd.append('name', nameBox.value.trim());
    // 说明书随这一趟一起交（2026-10-25 用户裁定「把这个提示词默认显示到这个页面上。可手动修改」）：
    // 交出去的就是那一格里**正显示着的那一份**，逐字，不拼不补——所以用户改哪一句，生效的就是那一句。
    // 留空不交：后端那句回落把空白换成缺省说明书（清空多半是误操作，而不是「我要模型没规矩地干活」），
    // 界面上那一行小字已经把「留空＝用缺省那一份」说破了。
    if (specBox && specBox.value.trim()) fd.append('spec', specBox.value.trim());
    // 工具那一格随这一趟一起交（2026-10-27 用户裁定「可以设置需要调用那些工具」）：
    // 一颗名字一格、**重复发**（后端 resumeTplToolsOf 认重复格也认逗号串，两种算出同一份名单）。
    // 一颗都不勾＝整格不发 ⇒ 后端交出 nil 工具集，那一趟的下发清单与轮数形状与加这一维之前逐字节相同。
    // 名单以 st.toolSel 为唯一出处（不是「页面上现在勾着哪几颗」）：chip 只在名单变化时才重写，
    // 勾与不勾都由 change 委托当场记进这一份账，两边不会各说一半。
    var toolNames = Object.keys(st.toolSel || {});
    for (var ti = 0; ti < toolNames.length; ti++) {
      if (st.toolSel[toolNames[ti]]) fd.append('tools', toolNames[ti]);
    }
    // 中断的把手（2026-10-24）：这一趟同步等在 fetch 上，PDF 那条要等两趟模型，
    // 没有 signal 就等于「发出去只能干等到底」。
    var ctl = (typeof AbortController === 'function') ? new AbortController() : null;
    st.ctl = ctl; st.aborted = false;
    st.busy = true; st.error = ''; st.receipt = ''; st.busyText = '正在整理「' + fname + '」…';
    // 四类文档的第一步不一样，等待时念的那一句也该不一样（2026-10-23 起这一步不再是 HTML 独有）：
    // PDF 要**先**跑一趟「逐页转图 → 视觉模型还原 HTML」才轮到整理，那一趟比整理还慢，
    // 只念「正在整理」会让用户在真正耗时的那一段上以为卡住了；Word / PPT 那一步是本地排版引擎，
    // 不调模型，念「正在把这份文档转成 HTML」才说的是正在发生的事。
    // ⚠ 两句都**带文件名**：2026-10-24 用户截图里选的是一份 .pptx，底下却念着 PDF 那一句——
    //   这种「念的不是你选的那份」从界面上根本无从分辨，把名字写进句子里，念错了用户一眼看得见。
    if (kind === 'pdf') st.busyText = '正在把「' + fname + '」逐页转成图片、交给视觉模型还原成 HTML…';
    else if (kind === 'docx' || kind === 'pptx') st.busyText = '正在把「' + fname + '」转成 HTML…';
    alResumeTemplatePaint(m);
    var savedId = '';
    var receipt = '';
    // imported 这份回包的 data，**跨 .then 用**：下面第三段收尾要用它拿 savedId / receipt，
    // 而回包只活在中段那个 then 里。⚠ 别再写成 `(d && ...)`——`var d` 是那段闭包的局部量，
    // 出了那一段就是一个 ReferenceError，而它抛在收尾那一段里：传完即选中、写 theme、回执、
    // 重画**一起**哑掉，界面上只剩一句「正在整理…」停在那儿（2026-10-26 修）。
    var imported = {};
    fetch(alResumeTemplateUrl('/uploads'), { method: 'POST', body: fd, signal: ctl ? ctl.signal : undefined })
      .then(function (res) {
        return res.text().then(function (txt) { return { status: res.status, txt: txt }; });
      })
      .then(function (r) {
        var j = null;
        try { j = JSON.parse(r.txt); } catch (err) { throw new Error('回包不是 JSON（HTTP ' + r.status + '）'); }
        if (!j || j.ok !== true) throw new Error((j && j.message) || '整理失败');
        var d = j.data || {};
        imported = d;
        var saved = d.templates || [];
        if (saved.length) savedId = saved[0].id || '';
        // 回执念两截：先念「这份文档被怎么变成 HTML 的」，再念「整理那一档」、跑了几轮、agent 有没有留下话。
        // 只说「保存成功」是不够的——用户要看清「他传的这份文档被改写成模板了」还是「原样留着、只补了数据」；
        // 而 2026-10-23 起还得看清前一半：传的是 PDF 却只念「整理成模板语法」，
        // 他会以为自己那份被当成 HTML 直接读了（那一趟根本没走图，模板是从页面图里认出来的）。
        // 点名落盘那个名字：用户填的名字可能被后端净化（非法字符被剔、超长被截），
        // 也撞上重名覆盖——不念出来，他就只知道「成功了」，不知道成功成了哪一个。
        // 2026-10-26 用户裁定「新建模板是生成 html 模板以及 json schema」：回执点名**两份产物**，
        // 且两份都是真落在盘上的文件（第二份是同一次裁定里补的「数据规则需要每个模板对应一个文件」）：
        //  · `<名>.html`        模板本身，由模型整理出来落盘；
        //  · `<名>.schema.json` 数据规则，由后端按刚落盘那一份模板字节推导后立即写盘。
        // 两份都念到文件名：用户填的名字可能被净化或撞上重名，不念出来他就只知道「成功了」。
        receipt = (savedId ? '已整理成模板「' + savedId + '」' : '已整理成模板') +
          '（' + (d.kindDesc ? d.kindDesc + '，' : '') + (d.modeDesc || '') + '）' +
          (d.attempts ? '，模型跑了 ' + d.attempts + ' 轮' : '') +
          '；数据规则（JSON Schema）已按这份模板生成并存在「' +
          (savedId ? savedId + '.schema.json' : '同名 .schema.json') + '」里，在「数据规则」页可改可存' +
          (d.notes && d.notes.length ? '；agent 的话：' + d.notes.join('；') : '');
        return true;
      })
      .catch(function (e) {
        // 中止不是失败：那一句「已中止」在点中止那一刻已经给过，这里再盖一句
        // 「The user aborted a request」就是把交代换成了噪声（而且它是英文）。
        if (st.aborted || (e && e.name === 'AbortError')) return;
        st.error = (e && e.message) || '整理失败';
      })
      .then(function () {
        st.ctl = null;
        // 中止过的那一趟整条收尾都跳过：文件格与提示词都留着（用户改主意多半是要换一份或改一句要求），
        // 回执也不许被洗掉（那一句是这一趟唯一的交代）。
        if (st.aborted) { st.aborted = false; st.busy = false; st.busyText = ''; alResumeTemplatePaint(m); return; }
        box.value = '';
        if (promptBox) promptBox.value = '';
        // 模板名那一格也跟着清：留着的话下一趟会沿用上一份的名字，
        // 于是「传第二份文档」变成「把第二份存成第一份的名字」（重名覆盖，且毫无提示）。
        if (nameBox) nameBox.value = '';
        st.busy = false; st.busyText = '';
        if (!savedId) { st.receipt = receipt; alResumeTemplatePaint(m); return; }
        // 整理成功就把那张表单收起：它盖着的正是刚渲出来的那一份预览，不收起用户看不到
        // 「传完长什么样」。失败时留着不关（那句报错在表单底下的 .rtp-notice 里，表单开着方便重选文件）。
        st.upOpen = false;
        // 传完即选中：这一栏的契约是「点中哪一行就是本节点的模板」，传进来却选不中等于多一步猜。
        st.loaded = false;
        return alResumeTemplateAskList(m).then(function () {
          st.receipt = receipt;
          // 传进来的那一份落在哪一层，就把那层展开：收着＝传完了却看不见它（与建目录同一条理由）。
          alRtpOpenDir(st, alRtpParentDir(savedId));
          if (alRtpRow(m, savedId)) { alResumeTemplateSelect(m, savedId); return; }
          alResumeTemplatePaint(m);
        });
      });
  }

  /**
   * 删一份模板（出厂那 9 套在右键那一段就没有这条动作，后端也按同一把尺挡回来）。
   *
   * ⚠ 删掉的正是本节点选中的那一份时必须改选：面板上还高亮着一个已经不存在的 id，
   * 保存下去就是一个悬空 theme——后端对悬空 id 只回落不判死，用户看到的与实际用的会分叉整整一轮。
   * 删除成功后整份重拉列表（st.loaded=false）：「面板列得出的」与「工作目录里真有的」必须是同一份账。
   */
  function alResumeTemplateDelete(m, id) {
    var st = m._rtp;
    if (!st || !id) return;
    var hit = st.list.filter(function (x) { return x.id === id; })[0];
    var name = (hit && hit.name) || id;
    // 两份陪同文件都是同一笔账的一部分（后端删模板时一起删），回执里要按**盘上真有的**点名：
    //  · <名>.schema.json（数据规则）——新模板恒有；
    //  · <名>.json（配套数据）——2026-10-26 起不再新写，但早先传过的那些盘上还留着一份。
    // 只说「模板被移除」会让人以为那两份还在，重新传同名模板时才发现被带走的不止一条。
    var withData = '';
    if (hit && (hit.hasSchema || hit.hasData)) {
      var twins = [];
      if (hit.hasSchema) twins.push('数据规则 ' + id + '.schema.json');
      if (hit.hasData) twins.push('旧的那份配套数据 ' + id + '.json');
      withData = '（连同它的 ' + twins.join(' 与 ') + '）';
    }
    confirmDialog('删除模板「' + name + '」' + withData + '？它会被从模板库（数据根下的 template/）里移除；' +
      '用它配置的节点下一轮会改用 classic（并在产出里点名原值）。').then(function (ok) {
      if (!ok) return;
      var wasSel = st.sel === id;
      st.busy = true; st.error = ''; alResumeTemplatePaint(m);
      // 模板库改树之后模板 id 是相对路径（可含 /，如 a/b/我的模板），不能塞进 :id 单段路径参数，
      // 必须走 query：DELETE /template-library/templates?path=<id>（后端同此处理）。
      api('DELETE', alResumeTemplateUrl('/templates') + '?path=' + encodeURIComponent(id))
        .then(function () {
          st.loaded = false;
          return alResumeTemplateAskList(m);
        }, function (e) {
          st.error = (e && e.message) || '删除失败';
        })
        .then(function () {
          st.busy = false;
          if (wasSel && st.list.length) { alResumeTemplateSelect(m, st.list[0].id); return; }
          if (wasSel) st.sel = '';
          alResumeTemplatePaint(m);
        });
    });
  }

  /**
   * 「模板来源」不是 builtin 时那一句现场提示：渲染节点在 upstream 档不读 theme 那一格，
   * 而这一栏正是那一格的编辑器。约束节点无条件读（它落盘的那份模板就是下游 upstream 的来源），
   * 所以这一句只在渲染节点上出现。
   */
  function alRtpPaintModeWarn(m) {
    var warn = alResumeTemplateEl(m, 'warn');
    if (!warn || !m.body) return;
    var isRender = !!m.body.querySelector('#alCfgTrTheme');
    var sel = isRender ? m.body.querySelector('#alCfgTrMode') : null;
    if (!sel) { warn.hidden = true; warn.textContent = ''; return; }
    var mode = sel.value || 'upstream';
    warn.hidden = (mode === 'builtin');
    warn.textContent = warn.hidden ? '' : '本节点的「模板来源(templateMode)」现在是 ' + mode +
      '：这一栏选中的模板**本轮不会被读**，用的是上游落盘的那份。要让它生效，请到「配置」栏把模板来源改成 builtin。';
  }

  /**
   * 「数据规则」那一页的同步点：schema 正文 + 那一句来源说明 + 保存钮的三样状态 + 文件名。
   *
   * 正文**逐字显示后端交回来的那一份**（不在这里重新排版、不加键、不折叠），
   * 理由与上传表单里「说明书」那一格同源：这一页显示的就是这份模板真实的数据规则，
   * 前端排一遍版就等于养第二份写法，改一处另一处开始漂。
   * ⚠ 人改过（schemaDirty）之后任何一次重画都**不许**再写回格子里（与代码格、说明书同一条红线）。
   */
  function alRtpRulePaint(m) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    var box = alResumeTemplateEl(m, 'rule');
    if (box && !st.schemaDirty && box.value !== st.schema) box.value = st.schema;
    var src = alResumeTemplateEl(m, 'rulesrc');
    if (src) src.textContent = alRtpRuleSrc(st);
    var file = alResumeTemplateEl(m, 'rulefile');
    if (file) file.textContent = st.schemaFile || (st.sel ? st.sel + '.schema.json' : '（还没选中模板）');
    // 保存钮：没改动就禁用（没改动却让人按一次保存＝一次没有意义的写盘），
    // 存的过程中也禁用（连点两下就是两次写同一枚文件）。转圈与文案各住一枚 span，
    // 换掉按钮 innerHTML 会把正在点它的那一次点击一起换没（与上传那一颗同一个理由）。
    var go = alResumeTemplateEl(m, 'rulesave');
    if (go) go.disabled = !!st.schemaSaving || (!st.schemaDirty && !st.schemaSaving);
    var spin = alRtpGoEl(m, 'rulespin');
    if (spin) spin.hidden = !st.schemaSaving;
    var gotext = alRtpGoEl(m, 'ruletext');
    if (gotext) gotext.textContent = st.schemaSaving ? '正在保存…' : '保存规则';
  }

  /**
   * 那一句来源说明：等待/空态/两种出处都必须有话说
   * （记忆里的老坑：一个空框会被读成「这功能没做」，而一句「模板不要数据」与「没读到」
   * 在界面上是同一个长相，必须在这里分清楚）。
   *
   * 2026-10-26 起多说一件事：**显示的是盘上那一版还是现推的那一版**——
   * 规则改成可以手存之后，这两版可能不一样，而界面上它们长得一模一样。
   */
  function alRtpRuleSrc(st) {
    if (!st || !st.sel) return '先在左边选中一份模板：这一页就是那份模板的数据规则';
    if (st.schemaSaving) return '正在把这一版写进「' + (st.schemaFile || st.sel + '.schema.json') + '」…';
    if (st.schemaBusy) return '正在读这份模板的数据规则…';
    if (st.schemaFailed) return '没读到这份模板的数据规则（关掉弹窗重开可再读一次）';
    if (!st.schema || st.schema === '{}') return '这份模板里没有任何 {{.栏目}} 引用：它不读数据，也就没有数据规则';
    if (st.schemaDirty) return '已改成自己写的这一版，点「保存规则」写进「' + (st.schemaFile || st.sel + '.schema.json') + '」';
    if (st.schemaFrom) return '盘上那一版（' + (st.schemaFile || st.sel + '.schema.json') + '）：可以改，改完点「保存规则」';
    return '按这份模板推导的那一版（还没存过文件）：可以改，改完点「保存规则」就写成它自己的规则文件';
  }

  /** 重画：列表 + 选中态 + 两级页签的选中态 + 数据规则那一页 + 提示。 */
  function alResumeTemplatePaint(m) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    // 页签与三格：重画是唯一的同步点（切 tab、选模板、上传回执都走这里），
    // 所以两边都按 st.tab / st.sub 重算，不靠「上一次点了谁」那种记账。
    // 两级 → 一格：一级停在 'rule' 就是数据规则那一格；停在 'tpl' 时看二级是预览还是代码。
    // ⚠ 渲染节点没有预览格（骨架里就没建），此时二级页签落在代码上——
    //   停在一条不存在的页签上＝面板看着在、格子里什么都没有。
    var want = st.tab === 'rule' ? 'rule'
      : (st.sub === 'code' ? 'code' : 'preview');
    if (want === 'preview' && !st.panel.querySelector('[data-rtp-pane="preview"]')) want = 'code';
    Array.prototype.forEach.call(st.panel.querySelectorAll('[data-rtp-tab]'), function (b) {
      b.classList.toggle('active', b.getAttribute('data-rtp-tab') === st.tab);
    });
    Array.prototype.forEach.call(st.panel.querySelectorAll('[data-rtp-pane]'), function (pn) {
      pn.classList.toggle('active', pn.getAttribute('data-rtp-pane') === want);
    });
    // 二级页签那一排只在「HTML模板」下露出来（落在 hidden 上，与上传表单同一手：
    // 它要保住 iframe 那份 srcdoc 与代码格那份草稿，销毁重建＝切一次页签丢一次）。
    // ⚠ 它自带 display:flex，27 号样式片里必须配一条 .rtp-tabs-sub[hidden]{display:none}。
    var subs = alResumeTemplateEl(m, 'subtabs');
    if (subs) {
      subs.hidden = (st.tab !== 'tpl');
      Array.prototype.forEach.call(subs.querySelectorAll('[data-rtp-sub]'), function (b) {
        b.classList.toggle('active', b.getAttribute('data-rtp-sub') === (want === 'code' ? 'code' : 'preview'));
      });
    }
    // 「数据规则」那一页：schema 正文 + 那一句来源说明（2026-10-26）。
    alRtpRulePaint(m);
    // 上传表单的显隐（2026-10-23）：重画是唯一的同步点，所以开关也在这里落，委托里只改 st.upOpen。
    // 走 hidden 不走 class：那张表单常驻 DOM，销毁就把用户刚选的文件与刚写的那一段备忘一起丢了。
    var pop = alResumeTemplateEl(m, 'upop-pop');
    if (pop) pop.hidden = !st.upOpen;
    alRtpShowPicked(m);
    // 提交钮的三样同步状态（2026-10-24）：跑起来时**禁用**（这一趟一次只接一份，
    // 连点两下就是两趟模型钱、两份同名模板）+ 转圈露出来 + 文案换成「正在生成…」。
    // ⚠ 没选文件时**不禁用**：那一颗按下去正是「先选一份文档」那句提示的出处，
    //   禁用它等于把唯一的报错口也堵上（用户只会看到一颗灰钮，不知道为什么按不动）。
    var go = alResumeTemplateEl(m, 'upgo');
    if (go) go.disabled = !!st.busy;
    var spin = alRtpGoEl(m, 'spin');
    if (spin) spin.hidden = !st.busy;
    var gotext = alRtpGoEl(m, 'text');
    if (gotext) gotext.textContent = st.busy ? '正在生成…' : '生成 HTML 模板';
    // 说明书那一格的同步点（2026-10-25）：GET 回来只有 st.spec 这一笔账，落进格子在这里做
    // （重画是这一栏唯一的同步点，与上面那三样同一个道理）。
    // 只在**没人改过**时写，且值没变就不动 DOM——在光标底下换 value 会把用户正在敲的那一段跳回末尾。
    var specBox = alResumeTemplateEl(m, 'spec');
    if (specBox && !st.specDirty && specBox.value !== st.spec) specBox.value = st.spec;
    // 那一格上方的小字：没拉回来之前说「正在读」，读失败说「留空就按缺省那份」——
    // 不许让一个空框长成「这一栏没有说明可改」（用户会以为这功能没做）。
    var specSub = st.panel.querySelector('.rtp-spec-sub');
    if (specSub) {
      specSub.textContent = st.specLoading ? '正在读取那一份说明…'
        : (st.specDirty ? '已改成自己写的那一份（留空＝用缺省那一份）'
          : (st.specLoaded ? '它就是发出去的那一份，可整份改写；留空＝用缺省那一份'
            : '还没读到那一份说明（关掉重开可再读一次）；现在留空＝按缺省那一份发'));
    }
    alRtpToolsPaint(m);
    // 「模板代码」那一页自己的同步点（2026-10-24 那一版叫「改模板」）。
    alRtpEditPaint(m);
    // 列表容器按 .rtp-items 类取，**不走** data-rtp="list"（那个钩子已被撤：它占着
    // click 委托 closest('[data-rtp]') 的命中位，会让每一点行都选不中，见上面 ul 那段）。
    var list = st.panel.querySelector('.rtp-items');
    if (list) {
      // 2026-10-24 起列表是一棵树（目录 + 模板，可多层嵌套），渲染交给 alRtpRenderTree，
      // 选中态与那一行的 data-builtin（右键菜单给哪几条、出厂行只给回执的唯一判据）都在那里一并画好。
      list.innerHTML = alRtpRenderTree(m);
    }
    // 那一行「导入到」的读数随 2026-10-24 的裁定整撤（目标目录改由表单里那一格名字的前缀说），这里不再画。
    var notice = alResumeTemplateEl(m, 'notice');
    if (notice) {
      // 这一格三个来源，顺序按「谁最该被看见」：报错 > 正在等什么 > 上一笔整理回执。
      // 只在报错时挂 .err（红）：整理中那句与回执是中性信息，用红字会让人以为又坏了。
      // ⚠ 等待那一道要连 st.edBusy 一起判：「按提示词改」那趟刻意不占 st.busy（那是上传的闸门）。
      // 改模板那趟不占 st.busy（那是上传的闸门），它的等待语单独接后面（那趟开头已把 receipt 清空）。
      var txt = st.error || (st.busy ? st.busyText : st.receipt) || (st.edBusy ? st.busyText : '') || '';
      notice.textContent = txt;
      notice.classList.toggle('err', !!st.error);
    }
    alRtpPaintModeWarn(m);
  }

