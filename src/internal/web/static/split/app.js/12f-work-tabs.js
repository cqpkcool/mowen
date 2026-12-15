  // ============================================================ 工作区标签页（顶栏 / brand 右侧）
  //
  // 2026-10-29 用户裁定：「更多」菜单里那几个维护入口不再各开一张整屏覆盖区，统一开在标签栏里。
  // 2026-10-30 用户裁定：标签栏搬进顶栏、挂在副标题右边，缩成药丸（形状同聊天头的 Agent Loop 钮）；
  // 关闭钮只在指针移到那枚标签上时才出现（CSS 的 .wt-tab:hover .wt-x）。员工是常驻首页（不可关）；
  // 其余按点开的顺序追加，可切换、可关闭；再点同一个菜单项 = 切回已经开着的那一枚，不叠第二张。
  //
  // 面板节点一个都没换：角色预设 / 值表 / 全局配置 / 定时任务仍是 .modal.region.tabbed，
  // Qdrant 仍是 .qdrant-panel。这里只换它们的开合与互斥 —— 同一时刻最多一张在台上。
  // 它们自带的 .modal-head（标题 + ✕）随这次换形退场：标题与出口都在标签上，
  // 所以 .tabbed 那几张与 Qdrant 一样铺满工作区（style.css/05 的 .modal.region），标签永远露在顶栏里。
  //
  // 为什么开合必须收口到这里、而不是各处继续 show()/hidden：标签栏是「开着哪些面板」的唯一读者，
  // 谁绕过它直接改 hidden，栏上就会留下一枚点了没反应的标签（或反过来，标签没了而面板还在）。
  // 外部入口只剩三处已收口：菜单打开（12-bind）、值表选择器（12-bind/13d 那一对）、Qdrant（12e）；
  // 面板被别的路径藏掉时（bindModals 的 Esc 全关），由 workTabsSyncFromPanels 回读一次。

  // 面板清单按「标签出现的位置」排；key 同时是 data-wt 与 workTabOpenKeys 里的值。
  //   sel     —— 面板节点。打开 = .modal 那几张摘 hidden / Qdrant 那张加 .active；
  //   closable—— 只有首页吃 false（它没有面板，关掉它等于关掉整个工作区）；
  //   onShow  —— 每次切到这一页都跑（Qdrant 要重拉读数：面板 DOM 常驻，读数会过期）；
  //   onClose —— 关标签时的收尾（Qdrant 要把集合面收回到整面，否则下次点开落在上次那页）。
  var WORK_TABS = [
    { key: 'home', label: '员工', closable: false },
    { key: 'rp', label: '角色预设维护', sel: '#modalRolePresets' },
    { key: 'mt', label: '模型配置值表', sel: '#modalModelTable' },
    { key: 'cfg', label: '全局默认配置', sel: '#modalBasicInfo' },
    { key: 'tasks', label: '定时任务', sel: '#modalScheduledTasks' },
    { key: 'workflow', label: '工作流', sel: '#modalWorkflow' },
    // 员工群聊：左下角「更多 → 服务 → 群聊」，面板 #modalGroupChat/01k；
    // 每次切回来重拉群列表与账本（服务端轮次是异步的，DOM 常驻但读数会过期）。
    { key: 'chat', label: '群聊', sel: '#modalGroupChat', onShow: function () { gcOnShow(); } },
    // Function Graph：与工作流并列挂在「更多 → 自动化」下的模块（面板 #modalFunctionGraph/01i）。
    // onShow 每次切回来重拉一次工具清单，能力自检那边新挂的工具不用手动刷新就能看见。
    { key: 'fgraph', label: 'Function Graph', sel: '#modalFunctionGraph', onShow: function () { fgOnShow(); } },
    // 技能编辑器：与 Function Graph 同组（面板 #modalSkillEditor/01j）。onShow 每次切回来重拉目录树，
    // 外部改动（命令行/其它标签写的 SKILL.md）不用手动刷新就能看见。
    { key: 'sk', label: '技能编辑器', sel: '#modalSkillEditor', onShow: function () { skOnShow(); } },
    {
      key: 'cap', label: '能力自检', sel: '#capabilityTestModal',
      onShow: function () { capSelfTestOnShow(); }
    },
    {
      key: 'qdrant', label: 'Qdrant 管理', sel: '#qdrantPanel', qdrant: true,
      onShow: function () { qdrantPaint(); qdrantAsk(); },
      onClose: function () { qpColReset(); qpPaintFace(); }
    }
  ];

  // 开着的那几枚（有序，渲染顺序就是它；home 永远在第一位）与当前在台上的那一枚。
  var workTabOpenKeys = ['home'];
  var workTabCur = 'home';
  // 标签文案覆盖：只有「从预设表选择」那一态要换个名字（值表那张临时成了选择器）。
  // 关标签时一并清掉 —— 下一次从菜单点开必须回到它自己的名字。
  var workTabLabelOverride = {};

  function workTabDef(key) {
    for (var i = 0; i < WORK_TABS.length; i++) {
      if (WORK_TABS[i].key === key) return WORK_TABS[i];
    }
    // 首页文件标签（16l 的 docxview / 16m 的 pptxview 预览）是运行时按文件追加的，
    // 不在这张静态表里。var 提升保证这一句在两片尚未执行时也只是读到 undefined，不会炸掉第一帧。
    if (typeof docxTabDefs !== 'undefined' && docxTabDefs[key]) return docxTabDefs[key];
    if (typeof pptxTabDefs !== 'undefined' && pptxTabDefs[key]) return pptxTabDefs[key];
    if (typeof xlsxTabDefs !== 'undefined' && xlsxTabDefs[key]) return xlsxTabDefs[key];
    return null;
  }

  /** 面板现在是否看得见：两种开合方式（hidden / .active）在这里归一，别处不许各自判断。 */
  function workTabVisible(def) {
    var el = def.sel ? $(def.sel) : null;
    if (!el) return false;
    return def.qdrant ? el.classList.contains('active') : !el.hidden;
  }

  function workTabShowPanel(def, on) {
    var el = def.sel ? $(def.sel) : null;
    if (!el) return;
    if (def.qdrant) el.classList.toggle('active', on);
    else el.hidden = !on;
  }

  function workTabRender() {
    var bar = $('#workTabs');
    if (!bar) return;
    bar.innerHTML = '';
    workTabOpenKeys.forEach(function (key) {
      var def = workTabDef(key);
      if (!def) return;
      var on = key === workTabCur;
      var tab = document.createElement('div');
      tab.className = 'wt-tab' + (on ? ' active' : '');
      tab.setAttribute('data-wt', key);
      tab.setAttribute('role', 'tab');
      tab.setAttribute('aria-selected', on ? 'true' : 'false');
      var label = document.createElement('span');
      label.className = 'wt-label';
      label.textContent = workTabLabelOverride[key] || def.label;
      tab.appendChild(label);
      if (def.closable !== false) {
        var x = document.createElement('button');
        x.type = 'button';
        x.className = 'wt-x';
        x.setAttribute('data-wt-close', key);
        x.title = '关闭';
        x.setAttribute('aria-label', '关闭' + label.textContent);
        // 字形只有一处出处（01 的 QP_CLOSE_SVG），这里不再抄一份：那对本是「重复 y1 就少一条腿」的病根。
        x.innerHTML = QP_CLOSE_SVG;
        tab.appendChild(x);
      }
      bar.appendChild(tab);
    });
  }

  /** 标签文案覆盖。text 传空 = 回到面板自己的名字（菜单点开时用这一支）。 */
  function workTabSetLabel(key, text) {
    if (text) workTabLabelOverride[key] = text;
    else delete workTabLabelOverride[key];
    if (workTabOpenKeys.indexOf(key) >= 0) workTabRender();
  }

  /** 切到某一页：其余面板一律收起（含 Qdrant），这一张显形。 */
  function workTabActivate(key) {
    var def = workTabDef(key);
    if (!def || workTabOpenKeys.indexOf(key) < 0) return;
    WORK_TABS.forEach(function (d) {
      if (d.key !== 'home') workTabShowPanel(d, d.key === key);
    });
    // 动态文件标签各挂一张自己的面板；静态表循环盖不到它们，换页时由这两句统一互斥。
    if (typeof docxTabApply === 'function') docxTabApply(key);
    if (typeof pptxTabApply === 'function') pptxTabApply(key);
    if (typeof xlsxTabApply === 'function') xlsxTabApply(key);
    workTabCur = key;
    workTabRender();
    if (def.onShow) def.onShow();
  }

  /** 打开 = 「没有就追加、有就切过去」。菜单入口只该走这一支。 */
  function workTabOpen(key) {
    var def = workTabDef(key);
    if (!def) return;
    if (workTabOpenKeys.indexOf(key) < 0) workTabOpenKeys.push(key);
    workTabActivate(key);
  }

  /** 关标签：收起面板、跑收尾，若关的正是台上那枚就退回左边最近的一枚（再没有就是首页）。 */
  function workTabClose(key) {
    var def = workTabDef(key);
    if (!def || def.closable === false) return;
    var idx = workTabOpenKeys.indexOf(key);
    if (idx < 0) return;
    workTabOpenKeys.splice(idx, 1);
    delete workTabLabelOverride[key];
    workTabShowPanel(def, false);
    if (def.onClose) def.onClose();
    if (workTabCur === key) {
      // 左边那枚就是打开它之前站着的那一枚（预设选择器关掉后回到全局配置，靠的就是这一条）。
      var next = workTabOpenKeys[idx - 1] || workTabOpenKeys[idx] || 'home';
      workTabCur = next;
      workTabActivate(next);
      return;
    }
    workTabRender();
  }

  /** 回读：面板已经不在了（bindModals 的 Esc 把 .modal 全藏了），栏上那枚标签就一并撤掉。
   *  只由「整族被藏」那一路调用 —— 单张面板的隐藏都是 workTabShowPanel 干的，不需要反推。 */
  function workTabsSyncFromPanels() {
    var dropped = false;
    workTabOpenKeys = workTabOpenKeys.filter(function (key) {
      var def = workTabDef(key);
      if (!def || def.closable === false) return true;
      if (workTabVisible(def)) return true;
      dropped = true;
      delete workTabLabelOverride[key];
      if (def.onClose) def.onClose();
      return false;
    });
    if (workTabOpenKeys.indexOf(workTabCur) < 0) workTabCur = 'home';
    if (dropped) workTabActivate(workTabCur);
    else workTabRender();
  }

  // 点击委托：✕ 先判（那一下也落在 .wt-tab 里，先问标签就会把「关闭」当成「切换」）。
  var workTabsBar = $('#workTabs');
  if (workTabsBar) {
    workTabsBar.addEventListener('click', function (e) {
      var x = e.target.closest ? e.target.closest('[data-wt-close]') : null;
      if (x) {
        e.stopPropagation();
        workTabClose(x.getAttribute('data-wt-close'));
        return;
      }
      var tab = e.target.closest ? e.target.closest('.wt-tab') : null;
      if (tab) workTabActivate(tab.getAttribute('data-wt'));
    });
  }
