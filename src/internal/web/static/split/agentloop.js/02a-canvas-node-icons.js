  // ---------- 画布节点图标：形状常量表 ----------
  //
  // 从 02-canvas-modal.js 外提到这里，只有一个原因：那一片贴着 1,000 行体量闸
  //（internal/web/repo_size_fence_test.go）。搬的东西没有闭包依赖——十六枚常量与那张
  // switch 都是纯查表，而分片按文件名升序拼进同一个 IIFE、函数声明整体提升，
  // 弹窗真正被调用时（整个 IIFE 早已跑完）这些 var 早就赋好值了。
  //
  // 每类节点一枚，再加端口 ＋ 号那一枚（共十九枚）；卡片左上徽标与右侧栏「节点」列表读同一份，
  // 所以形状只会有一处主人。改形状就改这里，别回 02 里再抄一份。

  var icoPlus = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 5v14M5 12h14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
  var icoCapsule = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="7" width="18" height="10" rx="5" fill="none" stroke="currentColor" stroke-width="2"/><path d="M9 12h6" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
  var icoEllipse = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><ellipse cx="12" cy="12" rx="10" ry="7" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
  var icoRRect = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="4" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
  var icoRect = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
  var icoHex = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><polygon points="8,4 16,4 21,12 16,20 8,20 3,12" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
  var icoDiamond = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3 L21 12 L12 21 L3 12 Z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
  var icoParallelogram = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><polygon points="6,6 20,6 17,18 3,18" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
  var icoBrowser = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="14" rx="2" fill="none" stroke="currentColor" stroke-width="2"/><line x1="3" y1="9" x2="21" y2="9" stroke="currentColor" stroke-width="2"/><circle cx="7" cy="6.5" r="1" fill="currentColor"/><circle cx="10.5" cy="6.5" r="1" fill="currentColor"/></svg>';
  // 意图分流：一个入口扇出到多条分支（Router 架构的「分类 → 分派」）。
  var icoRouter = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="5" cy="12" r="2.4" fill="none" stroke="currentColor" stroke-width="2"/><path d="M7.6 12 L15 5.5 M7.6 12 L15 12 M7.6 12 L15 18.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/><path d="M18.5 5.5 h2.5 M18.5 12 h2.5 M18.5 18.5 h2.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
  // 规划：一列带勾选项的步骤清单（Plan-and-Execute 的队列）。
  var icoChecklist = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6l1.6 1.8L8 4.4M3 12l1.6 1.8L8 10.4M3 18l1.6 1.8L8 16.4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M11 6h10M11 12h10M11 18h7" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
  // 观察摘要：整页长文压成几行要点。
  var icoCompress = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 6h5M4 6V11M20 6h-5M20 6V11M12 2v4M9.5 4.5 12 2l2.5 2.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M6 16h12M8 20h8" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
  // 分层压缩：一只漏斗——上面散着多条来料，中间收成一段，下面出要点（切段→抽取→归并）。
  var icoFunnel = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M3 4h18M6 4v3.5l6 6.5 6-6.5V4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M12 14v4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/><path d="M8.5 21h7" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
  // 代码执行：终端提示符 + 光标块（CodeAct 常驻内核）。
  var icoTerminal = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2" fill="none" stroke="currentColor" stroke-width="2"/><path d="M7 10l3 2.4L7 15M12.5 15.5h4.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>';

  // 知识库检索：一页资料 + 一枚放大镜（「有一摞文档」和「去里面捞」是同一格的两件事，图标要一次讲完）。
  var icoKb = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 3h7l4 4v5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M5 3v13h5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M8 8h4M8 12h3" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/><circle cx="16.5" cy="16.5" r="4" fill="none" stroke="currentColor" stroke-width="2"/><path d="M19.4 19.4 22 22" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';

  // Word 样式加载：一页 .docx，里面是三行**粗细不同**的字（标题行画粗、正文行画细）。
  // 刻意与 icoKb 那枚「一页 + 放大镜」区分开：本节点捞的不是内容，是这份文档自己定义的那套格式，
  // 所以形状要说的是「同一页里几种样式」，而不是「去里面找一句话」。
  var icoWtTemplate = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 3h9l5 5v13H5z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/><path d="M14 3v5h5" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/><path d="M8 12h7" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round"/><path d="M8 16h6M8 19h8" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>';

  // 模型调用约束：一对花括号里一枚勾（「只交一份合模板的 JSON」说的就是这两件事：JSON 的形状 + 合格）。
  // 刻意与 icoChecklist（规划：一列勾项）分开——那枚是「多条步骤」，这枚是「一份对象合不合契约」。
  var icoJsonCheck = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 4C6.5 4 7 7 7 8c0 1.6-1 2.4-2.4 2.6C5.9 11.2 7 12 7 13.8c0 1 .1 3.2 2 3.2M15 4c2.5 0 2 3 2 4 0 1.6 1 2.4 2.4 2.6C16.1 11.2 15 12 15 13.8c0 1-.1 3.2-2 3.2" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M10.4 12.4l1.5 1.6 2.6-3" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>';

  // 模板渲染：一页纸上的**版式块**（一条通栏标题 + 左窄右宽两栏）。
  // 与 icoBrowser（E2E 那枚带地址栏的窗口）和 icoWtTemplate（Word 那枚三行粗细）都区分得开：
  // 本节点产出的是一份排版好的页面，既不是浏览器窗口，也不是一套样式定义。
  var icoPageLayout = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2" fill="none" stroke="currentColor" stroke-width="2"/><path d="M6 6.6h12" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round"/><path d="M6 10.5v7M10.5 10.5h7.5M10.5 13.5h7.5M10.5 16.5h5" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>';

  // 文档转换：一份来源向右散成三条出口（pdf / docx / pptx 逐格式独立成单）。
  // 三条短线各自带一个小方块端点，说的是「每一条自己成单、自己回执」，不是「打包成一个结果」。

  // 节点图标（n8n 风格卡片左侧徽标，复用调色板图标形状）。
  function alNodeIcon(t) {
    switch (t) {
      case 'start': return icoCapsule;
      case 'end': return icoEllipse;
      case 'model': return icoRRect;
      case 'tools': return icoRect;
      case 'judge': return icoHex;
      case 'branch': return icoDiamond;
      case 'intent': return icoRouter;
      case 'validate': return icoParallelogram;
      case 'plan': return icoChecklist;
      case 'summarize': return icoCompress;
      case 'compress': return icoFunnel;
      case 'knowledge': return icoKb;
      case 'word-template': return icoWtTemplate;
      case 'model-constraint': return icoJsonCheck;
      case 'template-render': return icoPageLayout;
      case 'repl': return icoTerminal;
      case 'e2e': return icoBrowser;
      default: return icoRRect;
    }
  }
