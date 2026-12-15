  function bind() {
    $('#btnNewWorker').addEventListener('click', function () {
      openWorkerModal(null);
    });
    // 顶部工具栏：编辑员工配置
    $('#btnEditEmployee').addEventListener('click', function () {
      if (!S.worker) { toast('请先从左侧选择一个 worker', 'warn'); return; }
      openWorkerModal(S.worker);
    });
    // 新建worker弹窗：保存 / 取消 / 关闭（×）
    $('#createOk').addEventListener('click', saveWorker);
    $('#createCancel').addEventListener('click', function () { $('#modalWorker').hidden = true; hideRolePresetDropdown(); });
    $('#workerClose').addEventListener('click', function () { $('#modalWorker').hidden = true; hideRolePresetDropdown(); });
    // 一键继承全局：清空本 worker 全部运行参数 / 能力覆盖（运行参数输入框回落全局默认，能力回落全局默认）。
    $('#btnWorkerResetGlobal').addEventListener('click', function () {
      resetWorkerToGlobal();
      toast('已重置为继承全局默认（保存后生效）', 'ok');
    });
    // 工作目录选择器
    $('#btnPickWorkingDir').addEventListener('click', function () {
      DirPicker.open($('#fWorkingDir').value.trim(), function (path) { setWorkingDir(path); });
    });
    $('#btnClearWorkingDir').addEventListener('click', function () { setWorkingDir(''); });
    // 角色预设选择器（弹窗模式）
    $('#btnRolePreset').addEventListener('click', function (e) {
      e.stopPropagation();
      openRolePickerModal();
    });
    $('#rolePresetSearch').addEventListener('input', function () {
      renderRolePresetDropdown(this.value);
    });
    $('#rolePresetSearch').addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { closeRolePickerModal(); $('#fName').focus(); }
    });
    // 弹窗关闭按钮 / 取消按钮
    $('#rpPickClose').addEventListener('click', function () { closeRolePickerModal(); });
    $('#rpPickCancel').addEventListener('click', function () { closeRolePickerModal(); });
    // 能力面板（工具 / 技能 / MCP）主开关：联动列表显隐与禁用态
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.addEventListener('change', function () { setCapMaster(key, this.checked); });
    });
    // 模式下拉框（助理 / 计划 / 问答）：原生 select 自管理选中态，无需额外点击绑定
    var fModeInit = document.getElementById('fMode');
    if (fModeInit && !fModeInit.value) fModeInit.value = 'assistant';
    // 模型配置不再有「继承全局」开关：每个 worker 独立保存（见 openWorkerModal / workerModelConfig）。
    $('#btnReloadWorkers').addEventListener('click', function () {
      loadWorkers().catch(fail);
    });
    // 模型配置：从预设表选择按钮
    var btnPick = $('#btnPickModelPreset');
    if (btnPick) btnPick.addEventListener('click', function () {
      mtPickMode = true;
      mtPickTarget = 'worker';
      closeTsMenu();
      mtEditingId = null;
      mtFormOpen(false);
      $('#mtNew').style.display = 'none';
      // 值表这一趟是当选择器用的：标签改成「选择模型预设」，关掉标签就回到它自己的名字（12f）。
      workTabSetLabel('mt', '选择模型预设');
      $('#mtSearch').value = '';
      loadModelTable().then(function () { workTabOpen('mt'); }).catch(fail);
    });
    // 全局配置：从预设表选择按钮
    var btnPickG = $('#btnPickGlobalModelPreset');
    if (btnPickG) btnPickG.addEventListener('click', function () {
      mtPickMode = true;
      mtPickTarget = 'global';
      closeTsMenu();
      mtEditingId = null;
      mtFormOpen(false);
      $('#mtNew').style.display = 'none';
      workTabSetLabel('mt', '选择模型预设');
      $('#mtSearch').value = '';
      loadModelTable().then(function () { workTabOpen('mt'); }).catch(fail);
    });

    // 左缘图标导航 + 分组侧边栏交互
    $('#tsWorkersBtn').addEventListener('click', function () {
      // 员工图标同时也是首页标签的入口：维护页开着时点它，就是切回「员工」那一页。
      workTabActivate('home');
      var c = $('#workerList'); if (c) c.scrollTop = 0;
      var s = $('#workerSearch'); if (s) { s.focus(); s.select(); }
    });
    // 工具条最上方：仅控制左侧员工栏 <aside id="colLeft" class="col col-left tool-window"> 的显示/隐藏
    $('#tsToggleLeft').addEventListener('click', function () {
      var left = $('#colLeft');
      if (!left) return;
      var hidden = left.classList.toggle('hidden');
      this.classList.toggle('active', !hidden);
      this.title = hidden ? '显示员工栏' : '隐藏员工栏';
    });
    /** 把「更多」菜单摆在按钮下方、且下沿不越出视口。**这张弹层的位置只有这一个出口**。
     *  2026-10-10 裁定「从按钮下方展开」，同一天现场复现过两头的错法：只写 r.bottom+6 不加夹取
     *  ⇒ 按钮贴底时整张掉出视口＝「点了没反应」；旧版那条「下方不够就抬到按钮头顶」
     *  ⇒ 菜单整个掀到视口顶上、和按钮空出一大截。所以这里只留「往下摆 + 按整张高度往回夹」。
     *  量的是 offsetHeight（含边框内边距）——换成 clientHeight 会少算那圈边框，夹出来的下沿照样越界。 */
    function placeTsMenu() {
      var p = $('#tsMenuPopup');
      var b = $('#tsMenuBtn');
      if (!p || !b || p.style.display !== 'block') return;
      var r = b.getBoundingClientRect();
      p.style.left = (r.right + 6) + 'px';
      p.style.bottom = 'auto';
      p.style.transform = 'none';
      var top = r.bottom + 6;
      var maxTop = window.innerHeight - p.offsetHeight - 8;
      if (top > maxTop) top = Math.max(8, maxTop);
      p.style.top = top + 'px';
    }
    // 第一次点开必然被裁半张（2026-10-12 用户截图）：这张菜单里有**异步显隐**的行——开机自启那一行
    // （12c 要读到 supported===true 才摘 display:none；「安装为桌面应用」那一行同族，已按用户裁定整行摘除），
    // 点开那一刻它还不占位 ⇒ 按当时的高度夹出来的 top 偏下；读数一落地行长出来，弹层**往下**高，
    // 最后一行就掉出视口下沿（第二次点才正常：那时高度已经是最终值）。
    // 修法不是让每个异步入口记着补一次接线（那正是「接一处漏一处」的形状），而是让弹层自己
    // 盯着尺寸：开着的时候高度一变，就用上面那同一个出口重算。
    var tsMenuRo = typeof ResizeObserver === 'function' ? new ResizeObserver(placeTsMenu) : null;
    if (tsMenuRo && $('#tsMenuPopup')) tsMenuRo.observe($('#tsMenuPopup'));
    $('#tsMenuBtn').addEventListener('click', function (e) {
      e.stopPropagation();
      var p = $('#tsMenuPopup');
      if (p.style.display === 'block') { p.style.display = 'none'; this.classList.remove('active'); return; }
      // 2026-11-02：每次展开都从「全部收起」开始。子菜单的 .open 若是上次留下的，用户（与 e2e）
      // 点父行那一下会把它 toggle 关掉，看着像「点了没反应」。
      $$('#tsMenuPopup .ctx-parent').forEach(function (par) { par.classList.remove('open'); });
      p.style.display = 'block';
      placeTsMenu();
      this.classList.add('active');
    });
    document.addEventListener('click', function (e) {
      var p = $('#tsMenuPopup');
      if (p && p.style.display === 'block' && !e.target.closest('#tsMenuPopup') && !e.target.closest('#tsMenuBtn')) {
        p.style.display = 'none';
        var b = $('#tsMenuBtn'); if (b) b.classList.remove('active');
      }
    });
    // 更多功能：维护入口（工具自检入口已移入 worker 编辑弹窗「工具」页签）
    $('#tsMenuRolePresets').addEventListener('click', openRolePresetsModal);
    $('#tsMenuModelTable').addEventListener('click', openModelTableModal);
    $('#tsMenuBasicInfo').addEventListener('click', openGlobalConfigModal);
    // 定时任务面板（通用任务画布，逻辑在 16e 分片）
    $('#tsMenuTasks').addEventListener('click', openScheduledTasksModal);
    // 工作流面板（无任值守的画布，逻辑在 16f 分片）：菜单入口与定时任务同一位置
    $('#tsMenuWorkflow').addEventListener('click', openWorkflowModal);
    // 能力自检（工具 / 技能 / MCP 实测，逻辑在 13 分片）：菜单入口与定时任务同一位置，
    // 无 worker 上下文时按全局工作区测试（openCapabilityTestModal 内部以 modalWorker 判 wid）。
    $('#tsMenuCapSelftest').addEventListener('click', openCapabilityTestModal);
    // 菜单分类（2026-11-02 用户裁定）：点父行展开/收起它下面的 .ctx-sub（默认收起）。
    // 点在子菜单里（叶子）就 return，交给叶子自己的 handler —— 否则点叶子的那一下会把刚点开的组又收回。
    // 父行那一下只切 .open，不改任何入口接线；展开长高由既有 ResizeObserver(placeTsMenu) 重摆。
    $$('#tsMenuPopup .ctx-parent').forEach(function (par) {
      par.addEventListener('click', function (e) {
        if (e.target.closest('.ctx-sub')) return;
        e.stopPropagation();
        // 手风琴：同时只开一个子菜单（多开会把弹层撑得过高）。
        var willOpen = !par.classList.contains('open');
        $$('#tsMenuPopup .ctx-parent').forEach(function (p) { p.classList.remove('open'); });
        if (willOpen) par.classList.add('open');
      });
    });
    $('#wfNewWf').addEventListener('click', function () { wfNewWf(''); });
    $('#wfReloadWfs').addEventListener('click', function () { wfLoadWfs(); });
    $('#wfWfSearch').addEventListener('input', function () { wfFilterList(this.value); });
    bindWfRailResizer();
    // 编辑区三页签（画布 / 人工审核 / 运行记录）：2026-11-06 批次 12 用户裁定「还是做成以前 tab 样式」，
    // 那条常驻带退役后审核与运行各成一格。按钮常驻 DOM，直接绑（切换逻辑在 16f 的 wfSwitchTab）。
    // 页签不是录入入口：录入仍走双击节点，那两扇窗的监听各自的宿主开窗时现绑（见 16h / 16i）。
    document.querySelectorAll('#modalWorkflow .wf-tab').forEach(function (b) {
      b.addEventListener('click', function () { wfSwitchTab(b.getAttribute('data-wftab')); });
    });
    $('#wfSave').addEventListener('click', wfSave);
    // 「基本信息」= 给已经存在的那一条换执行员工 / 启用停用，开的是与「新建」同一扇窗（16k 的 wfInfoDialog）。
    // 名称行与员工行整族删除（批次 11）之后这里不再有 #wfName 可绑：窗是现造的，
    // 它的描红、撤红与读数格都归窗自己，全局绑一枚不常驻的控件就是绑空。
    $('#wfBasicInfo').addEventListener('click', wfBasicInfoDialog);
    $('#wfDelete').addEventListener('click', wfDelete);
    $('#wfRunNow').addEventListener('click', wfRunNow);
    $('#wfRefreshRuns').addEventListener('click', function () { if (wfEdit && wfEdit.id) wfLoadRuns(wfEdit.id); else wfLoadReviews(); });
    $('#wfClearRuns').addEventListener('click', wfClearRuns);
    // 录入区的关闭出口只有窗头这一枚 ×（底部那条带 2026-11-06 起交给自己那枚保存，不再放第二枚关闭）
    $('#wfNodePopClose').addEventListener('click', wfCloseNodePop);
    $('#wfClose').addEventListener('click', wfCloseEditor);
    $('#stNewTask').addEventListener('click', stNewTask);
    // 左栏头部（2026-10-31 换形成工作台员工栏那一套）：搜索按名称/cron 过滤、「↻」重拉列表、
    // 中间那根 6px 拖动条改栏宽。
    $('#stTaskSearch').addEventListener('input', function () { stFilterList(this.value); });
    $('#stReloadTasks').addEventListener('click', function () { stLoadTasks(); });
    bindStRailResizer();
    // 编辑区页签（画布 / 运行记录）：按钮常驻 DOM，直接绑（切换逻辑在 16e 的 stSwitchTab）。
    document.querySelectorAll('#modalScheduledTasks .st-tab').forEach(function (b) {
      b.addEventListener('click', function () { stSwitchTab(b.getAttribute('data-sttab')); });
    });
    $('#stSave').addEventListener('click', stSave);
    // 名称缺失的报错不出文字、只描红 + 聚焦（2026-10-31 用户裁定，见 16e 的 stFlagNameError）；
    // 一敲键盘就把红框撤掉 —— 再点保存时会重新判一次。
    $('#stName').addEventListener('input', stClearNameError);
    $('#stDelete').addEventListener('click', stDelete);
    $('#stRunNow').addEventListener('click', stRunNow);
    $('#stRefreshRuns').addEventListener('click', function () { if (stEdit && stEdit.id) stLoadRuns(stEdit.id); });
    // 节点属性弹窗（双击节点弹出）的关闭按钮；编辑区标题带右端的 × = 关掉编辑器回空态
    // （表单行里已没有「取消」，× 是唯一出口，见 16e 的 stCloseEditor）
    $('#stNodePopClose').addEventListener('click', stCloseNodePop);
    $('#stNodePopCancel').addEventListener('click', stCloseNodePop);
    $('#stClose').addEventListener('click', stCloseEditor);
    // 加节点：面板条目（#stAddTrigger/#stAddWechat/#stAddNotify）由 stRenderPalette 每次重绘并
    // 就地绑定点击与 dragstart —— 这里不能绑：条目是动态节点，初始化时还不存在（$() 为 null）。
    // 弹窗内左侧分类导航：点击切换右侧面板（worker 弹窗已改为标题栏折叠，无需此绑定）
    document.querySelectorAll('#biSidebar .wm-cat-item').forEach(function (it) {
      it.addEventListener('click', function () { switchGlobalCat(it.getAttribute('data-cat')); });
    });
    // 全局默认配置 / worker 编辑窗：分类栏与正文之间那根 6px 拖动条（同族各绑各的）
    bindBasicInfoRailResizer();
    bindWorkerRailResizer();
    // 角色预设维护：覆盖区 #modalRolePresets 只剩列表，AI 新建与编辑各是一张叠在其上的窗体
    // （#modalRpCreate / #modalRpEdit）。两枚「取消」只收自己那一层，列表那张留在原地。
    $('#rpSearch').addEventListener('input', function () { renderRolePresetsTable(this.value); });
    $('#rpNew').addEventListener('click', openRolePresetCreate);
    $('#rpCGo').addEventListener('click', rpAutoGenerate);
    // 角色名录入完直接回车生成：这一步只有一个必填项，不该还逼用户去够按钮。
    ['#rpCName', '#rpCHint'].forEach(function (sel) {
      $(sel).addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); rpAutoGenerate(); }
      });
    });
    $('#rpSave').addEventListener('click', saveRolePreset);
    $('#rpCreateCancel').addEventListener('click', function () { rpCreateOpen(false); });
    $('#rpEditCancel').addEventListener('click', showRolePresetList);
    $('#rpFCapOn').addEventListener('change', function () { rpSetCapOn(this.checked); });
    $('#rpFPrompt').addEventListener('input', rpSyncPrompt);
    // 逐项勾选工具后刷新底部计数：change 会从 input 冒泡到容器，不必改 buildCapItem
    $('#rpToolsList').addEventListener('change', rpUpdateFootHint);
    document.querySelectorAll('#rpFModeRow .mode-pick').forEach(function (btn) {
      btn.addEventListener('click', function () {
        $$('#rpFModeRow .mode-pick').forEach(function (b) { b.classList.remove('active'); });
        btn.classList.add('active');
      });
    });
    // 模型配置值表维护表单（弹式窗体 #modalModelForm，叠在值表那张之上）
    $('#mtSearch').addEventListener('input', function () { renderModelTable(this.value); });
    $('#mtNew').addEventListener('click', newModelRow);
    $('#mtSave').addEventListener('click', saveModelRow);
    // 「取消」只收这一层窗体，值表那张留在原地；窗体上那枚 × 与点遮罩走 bindModals 的 data-close，
    // 下一次 newModelRow/editModelRow 会自己重置编辑态与错误行，这里不必再清一遍。
    $('#mtCancel').addEventListener('click', function () { mtFormOpen(false); });
    // 基础信息维护表单
    $('#biSave').addEventListener('click', saveGlobalConfig);
    // 开发环境：一键探测本机工具链并填充（保存才落库）
    var dd = $('#devEnvDetect');
    if (dd) dd.addEventListener('click', detectDevEnv);
    $('#workerSearch').addEventListener('input', function () { filterWorkers(this.value); });

    // 压制 Chrome 自动补全下拉框：先设 readonly（Chrome 不对 readonly 弹历史列表），
    // 聚焦时再移除 readonly 恢复可输入。
    var es = $('#workerSearch');
    if (es) {
      es.setAttribute('readonly', '');
      es.addEventListener('focus', function () { this.removeAttribute('readonly'); });
      es.addEventListener('blur', function () { this.setAttribute('readonly', ''); });
    }

    // 新建worker表单：拦截 Enter 隐式提交（避免页面刷新），统一走保存按钮
    var ef = $('#workerForm');
    if (ef) ef.addEventListener('submit', function (e) { e.preventDefault(); saveWorker(); });

    $('#btnSaveModel').addEventListener('click', saveModel);
    $('#btnProbe').addEventListener('click', probeModel);
    var btnProbeGlobal = $('#btnProbeGlobal');
    if (btnProbeGlobal) btnProbeGlobal.addEventListener('click', probeGlobalModel);
    $('#gmPreset').addEventListener('change', function () { applyPreset($('#gmPreset').value); });

    // 单按钮二合一：忙且无文本 → 停止；有文本 → 发送（忙时只入本地队列，不碰服务端）
    // 发送前会先删除当前会话所有非运行中任务，避免旧任务/旧消息干扰重发（需求：先调用 tdel-btn 删除逻辑再重新发送）。
    $('#btnSend').addEventListener('click', function () {
      var ta = $('#chatInput');
      var hasText = ta && (ta.value || '').trim().length > 0;
      if (S.busy && !hasText) { stopChat(); return; }
      // 忙时 send() 只会写本地队列，一个请求都不发 —— 也就没理由顺手删服务端的积压任务。
      if (S.busy) { send(); return; }
      deleteNonRunningSessionTasks().then(send).catch(send);
    });
    $('#btnAttach').addEventListener('click', function () {
      var fi = $('#fileAttach');
      if (fi && !fi.disabled) fi.click();
    });
    $('#btnClearInput').addEventListener('click', function () {
      var input = $('#chatInput');
      input.value = '';
      S._fitInput && S._fitInput();
      refreshComposerButtons();
      clearAttachments();
    });
    $('#fileAttach').addEventListener('change', function () {
      var files = Array.prototype.slice.call(this.files || []);
      var self = this;
      if (!files.length) return;
      var vision = !!(S.worker && S.worker.visionEnabled);
      // 非视觉模型：过滤掉图片（用户需求：不支持视觉的模型不发送图片）
      var picked = [], skippedImg = 0, skippedNames = [];
      files.forEach(function (f) {
        var isImg = (f.type && f.type.indexOf('image/') === 0);
        if (isImg && !vision) { skippedImg++; skippedNames.push(f.name); return; }
        picked.push(f);
      });
      if (skippedImg) {
        toast('当前模型不支持图片，已跳过 ' + skippedImg + ' 个图片文件', 'warn');
        S.skippedImages = S.skippedImages || [];
        skippedNames.forEach(function (n) { if (S.skippedImages.indexOf(n) < 0) S.skippedImages.push(n); });
        renderSkippedImages();
      }
      if (!picked.length) { self.value = ''; return; }
      // 先并行读取文本类文件内容（发送时随附件注入模型正文），读完再上传
      var reads = picked.map(function (f) {
        if (!isTextFile(f)) return Promise.resolve(null);
        return readFileText(f).then(function (txt) { return { key: f.name + '\u0000' + f.size, txt: txt }; });
      });
      Promise.all(reads).then(function (resList) {
        var textMap = {};
        resList.forEach(function (r) { if (r) textMap[r.key] = r.txt; });
        return uploadFiles(picked).then(function (items) {
          items.forEach(function (it) {
            var mime = it.mime || '';
            var isImg = mime.indexOf('image/') === 0;
            var key = it.name + '\u0000' + it.size;
            // 优先使用客户端读取的内容，其次用服务端返回的 content（后端对文本/文档/PDF 已注入正文）
            var content = textMap[key] != null ? textMap[key] : (it.content || null);
            // PDF 与 doc/docx/pptx/xlsx 一样：上传时后端已抽取正文进 content，提交时随附件内联进模型提示词
            // （与 omlx「附加文档」一致），模型直接读到，无需再带 convertible 引用。
            S.attachments.push({
              id: it.id, url: it.url, name: it.name, mime: mime, size: it.size,
              kind: isImg ? 'image' : (it.kind || 'file'), content: content
            });
          });
          renderAttachPreview();
        });
      }).catch(function (e) {
        toast('文件上传失败：' + (e && e.message ? e.message : '未知错误'), 'err');
      }).then(function () { self.value = ''; });
    });
    $('#btnClearChat').addEventListener('click', clearChat);
    // 快捷模型设置（⚙ 按钮）：两行 + 子菜单 + 存储位置提示
    //   模型行：选项取自 /api/ai/config/models（即 model_configs 表），不再硬编码温度档。
    //   推理强度：固定 enum（暂无 API 暴露），仅写入 reasoningEffort 字段。
    //   读写端点：始终写入当前 worker 自身的 modelConfig（详见 persistQuickModel）。
    initQuickModelSettings();
    function initQuickModelSettings() {
      var pop = $('#quickModelPopover');
      var sub = $('#qmSubmenu');
      if (!pop || !sub) return;
      // 推理强度 enum（与全局默认配置 → 模型配置 → 推理强度下拉完全对齐：
      //   (不指定)/最小/低/中/高/最高；最高档 v='maximum' 在 DeepSeek 端归一化为 'max'）
      var QM_REASONING_OPTS = [
        { v: '',         label: '(不指定)' },
        { v: 'minimal',  label: '最小' },
        { v: 'low',      label: '低' },
        { v: 'medium',   label: '中' },
        { v: 'high',     label: '高' },
        { v: 'maximum',  label: '最高' },
      ];
      function reasoningText(v) {
        var o = QM_REASONING_OPTS.find(function (x) { return x.v === v; });
        return o ? o.label : String(v || '');
      }
      // 当前选中模型对象（优先 liveModels，其次 modelConfigs）
      function pickModelById(id) {
        if (!id) return null;
        var live = (S.liveModels || []).find(function (m) { return m.id === id; });
        if (live) return { id: live.id, label: live.id, provider: live.provider, baseUrl: live.baseUrl, _source: 'live' };
        var row = (S.modelConfigs || []).find(function (m) { return m.id === id; });
        if (row) return row;
        return { id: id, label: id, _source: 'unknown' };
      }
      function modelLabel(m) {
        if (!m) return '—';
        // 优先展示真实模型名：model_configs 预设行的 name 是「预设别名」（如「内网 MLX」），
        // 折叠态按钮应显示实际模型名（如 Qwen3.6-35B-A3B-8bit）而非别名；live 模型无 model 字段则回落 id。
        return m.model || m.label || m.name || m.id || '—';
      }
      function truncate(s, n) {
        s = String(s || '');
        return s.length > n ? s.slice(0, n - 1) + '…' : s;
      }
      function renderRowTexts() {
        var rt = $('#qmReasoningText'); if (rt) rt.textContent = reasoningText(S.quickReasoningEffort);
        var mt = $('#qmModelText'); if (mt) mt.textContent = modelLabel(pickModelById(S.quickModelId));
        renderQuickModelLabel();
      }
      function renderQuickModelLabel() {
        var main = $('#qmMainLabel'); var sub = $('#qmSubLabel');
        if (!main || !sub) return;
        var m = pickModelById(S.quickModelId);
        main.textContent = truncate(modelLabel(m), 18);
        sub.textContent = reasoningText(S.quickReasoningEffort);
      }
      // 根据当前生效配置（worker 独立配置或默认配置）同步快捷按钮状态，不触发远端探活。
      // 远端模型列表仍延迟到 popover 打开时拉取（loadCurrentModelConfig）。
      function syncQuickModelState() {
        var cfg = null;
        if (S.worker && S.worker.modelConfig && Object.keys(S.worker.modelConfig).length &&
            S.worker.modelConfig.inherit !== true) {
          cfg = S.worker.modelConfig;
        } else {
          cfg = S.model || {};
        }
        S.quickReasoningEffort = (cfg && cfg.reasoningEffort) || '';
        var modelName = (cfg && cfg.model) || '';
        S.quickModelId = modelName;
        if (S.modelConfigs && modelName) {
          var match = S.modelConfigs.find(function (m) { return m.model === modelName; });
          if (match) S.quickModelId = match.id;
        }
        renderQuickModelLabel();
      }
      S.syncQuickModelState = syncQuickModelState;
      // 初始化默认值（boot 完成 / worker 切换 / loadModel 后会由 syncQuickModelState 覆盖为真实值）
      S.quickModelId = '';
      S.quickReasoningEffort = '';
      S.liveModels = [];        // 当前 worker 远端 /v1/models 返回的实时模型列表 [{id, owned_by, provider, baseUrl}]
      S.liveModelsKey = '';     // 缓存键：provider + '|' + baseUrl
      S.liveModelsLoading = false;     // 探活进行中（子菜单显示「正在获取…」而非基础表兜底）
      S.liveModelsUnreachable = false; // 下游不可达（探活失败）：子菜单显示空，不回退基础表
      S._liveModelsPromise = null;     // 进行中的探活 promise（子菜单打开时用于完成后重渲染）
      S._qmLiveCfg = null;             // 最近一次探活的 {provider, baseUrl}
      renderRowTexts();

      /**
       * 按当前 worker 配置（provider+baseUrl）走「后端代理」调 /v1/models 拿实时模型列表。
       * 不从基础表 model_configs 取（那些是预置的 DeepSeek 官方 / 内网 MLX 等少数几条，跟实际 worker
       * 连接的下游服务器能提供的模型清单不一致，例如 MLX 上面有 Qwen3.6-27B / Qwen3.6-35B-A3B-6bit /
       * Qwen3.6-35B-A3B-8bit / Qwen3.8-27B 等 7 个 Qwen 系列）。
       *
       * 用 POST /api/ai/config/probe：body 只传 {provider, baseUrl}（不传 apiKey，
       * 让后端用该 worker 落库的 model_config（含独立 apiKey）调用远端，避免前端持有/传输密钥）。
       *
       * 缓存：相同 workerId+provider+baseUrl 60s 内复用；切换 worker / 改 baseUrl 后重新拉。
       */
      function loadLiveModels(cfg) {
        if (!cfg || !cfg.baseUrl) {
          S.liveModels = [];
          S.liveModelsKey = '';
          S.liveModelsLoading = false;
          S.liveModelsUnreachable = false;
          return Promise.resolve([]);
        }
        var key = (cfg.workerId || '') + '|' + (cfg.provider || '') + '|' + cfg.baseUrl;
        var now = Date.now();
        if (key === S.liveModelsKey && S.liveModels && S.liveModels._ts && (now - S.liveModels._ts) < 60000) {
          return Promise.resolve(S.liveModels);
        }
        S.liveModelsLoading = true;
        var p = api('POST', '/api/ai/config/probe', { workerId: cfg.workerId, provider: cfg.provider, baseUrl: cfg.baseUrl })
          .then(function (d) {
            S.liveModelsLoading = false;
            var data = (d && d.data) ? d.data : d;
            if (!data || !data.ok) {
              // 下游不可达：显示空，不缓存（下次打开重试），也不回退基础表预置列表
              S.liveModels = [];
              S.liveModelsKey = '';
              S.liveModelsUnreachable = true;
              return [];
            }
            S.liveModelsUnreachable = false;
            var list = [];
            if (data.models) {
              // OpenAI standard: {object:'list', data:[{id, owned_by, ...}]}
              var arr = data.models;
              if (arr && arr.data && Array.isArray(arr.data)) arr = arr.data;
              if (Array.isArray(arr)) {
                arr.forEach(function (it) {
                  if (!it) return;
                  var id = it.id || it.model || it.name;
                  if (!id) return;
                  list.push({
                    id: id,
                    owned_by: it.owned_by || it.owner || '',
                    provider: cfg.provider,
                    baseUrl: cfg.baseUrl,
                  });
                });
              }
            }
            list._ts = now;
            list._key = key;
            S.liveModels = list;
            S.liveModelsKey = key;
            return list;
          })
          .catch(function (e) {
            // 探活异常（网络失败/接口报错）＝下游不可达：显示空，不缓存（下次打开重试），不回退基础表
            S.liveModelsLoading = false;
            S.liveModels = [];
            S.liveModelsKey = '';
            S.liveModelsUnreachable = true;
            return [];
          });
        S._liveModelsPromise = p;
        return p;
      }

      function buildModelOptions() {
        // 下游不可达（探活失败）：显示空，绝不回退 modelConfigs（基础表预置列表会误导用户以为模型可用）
        if (S.liveModelsUnreachable) return [];
        // 优先 liveModels（远端实时），仅「无可探活端点（无 baseUrl）」才 fallback modelConfigs
        var live = S.liveModels || [];
        if (live.length) {
          return live.map(function (m) {
            return {
              id: m.id,
              label: m.id,
              sub: m.owned_by ? ' ' + m.owned_by : (' ' + (m.provider || '') + ' · 实时'),
            };
          });
        }
        var list = S.modelConfigs || [];
        return list.map(function (m) {
          return {
            id: m.id,
            label: modelLabel(m),
            sub: m.provider ? (' ' + m.provider + '/' + (m.model || m.id)) : '',
          };
        });
      }
      function openSubmenu(rowEl) {
        var key = rowEl.getAttribute('data-qm-row');
        sub.dataset.key = key;
        pop.querySelectorAll('.qm-row.qm-open').forEach(function (r) { r.classList.remove('qm-open'); });
        rowEl.classList.add('qm-open');
        var html = '';
        if (key === 'model') {
          if (S.liveModelsLoading) {
            // 探活进行中：显示加载态，完成后若子菜单仍开着则原地重渲染
            html = '<div class="qm-sub-empty">正在获取模型列表…</div>';
            var pLive = S._liveModelsPromise;
            if (pLive) pLive.then(function () {
              if (!sub.hidden && sub.dataset.key === 'model') openSubmenu(rowEl);
            });
          } else {
            // 无缓存（首次/已过期）且已知探活端点：现场补一次探活，完成后原地重渲染
            if (!S.liveModelsKey && !S.liveModelsUnreachable && S._qmLiveCfg && S._qmLiveCfg.baseUrl) {
              var p2 = loadLiveModels(S._qmLiveCfg);
              if (p2) p2.then(function () {
                if (!sub.hidden && sub.dataset.key === 'model') openSubmenu(rowEl);
              });
              if (S.liveModelsLoading) html = '<div class="qm-sub-empty">正在获取模型列表…</div>';
            }
            if (!html) {
              var opts = buildModelOptions();
              if (!opts.length) {
                html = '<div class="qm-sub-empty">' + (S.liveModelsUnreachable
                  ? '下游模型不可达，暂无可用模型'
                  : '暂无模型（请去「更多 → 模型配置值表」添加）') + '</div>';
              } else {
                opts.forEach(function (o) {
                  var sel = o.id === S.quickModelId;
                  html += '<div class="qm-sub-opt' + (sel ? ' selected' : '') + '" data-qm-sub-value="' + escHtml(o.id) + '">' +
                    '<span class="qm-sub-name">' + escHtml(o.label) + '</span>' +
                    '<span class="qm-sub-sub">' + escHtml(o.sub) + '</span>' +
                    '</div>';
                });
              }
            }
          }
        } else if (key === 'reasoning') {
          QM_REASONING_OPTS.forEach(function (o) {
            var sel = o.v === S.quickReasoningEffort;
            html += '<div class="qm-sub-opt' + (sel ? ' selected' : '') + '" data-qm-sub-value="' + escHtml(o.v) + '">' + escHtml(o.label) + '</div>';
          });
        }
        sub.innerHTML = html;
        sub.hidden = false;
        // 子菜单定位（2026-10-08 第二次修：**下移 + 贴边**，几何上取消「死缝」）
        //   ① left = popover.right - 2 → **贴着** popover 右缘（重叠 2px 吃掉亚像素缝）：
        //      指针从行里平着往右走，每一步都落在 popover ∪ 子菜单里，中间不留死像素。
        //   ② bottom = vh - row.bottom → 子菜单**底边**与被点那一行的**底边**齐平（相对旧法
        //      「底边浮在行上方 4px」整张往下挪了一行高）——于是子菜单的竖直区间盖住这一行，
        //      指针在**同一高度**上直接横move 过去就落到子菜单里，不必再往右上找。
        //   ③ max-height = 子菜单底边到视口顶的可用高（仍是向上展开，越顶才钳）。
        //   旧法（left = popover.right + 4、bottom = row.top - 4）要求指针往**右上方**走，
        //   必然穿过一段既不在 popover、也不在子菜单里的空隙；人还没碰到子菜单 :hover 先掉，
        //   popover 一藏（子菜单是它的子节点）整张菜单连子菜单一起没 —— 用户两次报障的根因。
        var MENU_PAD = 6;
        var vh = window.innerHeight || document.documentElement.clientHeight;
        var vw = window.innerWidth || document.documentElement.clientWidth;
        var popR = pop.getBoundingClientRect();
        var rowR0 = rowEl.getBoundingClientRect();
        sub.style.top = 'auto';
        sub.style.left = (popR.right - 2) + 'px';
        sub.style.bottom = (vh - rowR0.bottom) + 'px';
        sub.style.maxHeight = Math.max(60, rowR0.bottom - MENU_PAD) + 'px';
        var subR = sub.getBoundingClientRect();
        // 左/右越界（只钳子菜单自己，不碰 popover 的 CSS 锚定）
        if (subR.left < MENU_PAD) sub.style.left = MENU_PAD + 'px';
        if (subR.right > vw - MENU_PAD) sub.style.left = Math.max(MENU_PAD, vw - subR.width - MENU_PAD) + 'px';
      }
      // closeSubmenu 要把「哪一行展开了子菜单」这个状态一起清掉 —— 只藏 sub 而留着 .qm-open，
      // 那一行会顶着高亮 + 转了 90° 的箭头，可右边的列表已经没了（选完模型、或赶路时间到了
      // 都会走这里）。.qm-open 的样式见 style.css/03-dock-files-lists.css。
      function closeSubmenu() {
        sub.hidden = true;
        pop.querySelectorAll('.qm-row.qm-open').forEach(function (r) { r.classList.remove('qm-open'); });
      }
      // 悬停展开（2026-10-08 用户裁定，与 #ctxGaugeWrap 同一套机制）：显示与否归
      // CSS :hover（.qm-wrap:hover .quick-popover），JS 只管内容与状态复位 ——
      // 移入时拉一次当前生效配置（与原点击打开同一份动作），离开时把子菜单归零，
      // 下一次进来回到主两行，不会残留上次展开的选项列表。
      //
      // 【几何已修 + 时间兜底】2026-10-08 用户两次报「鼠标还没移上去子菜单就消失了」。
      // 根因是几何（子菜单浮在行**上方** 4px、右边又留 4px 缝，指针要往**右上方**走，必穿一段
      // 死区，:hover 一掉整张菜单连子菜单一起没）→ 已按用户要求把子菜单**下移**并**贴住**
      // popover 右缘（见 openSubmenu 里的定位注释① ②），从行到子菜单平着走一步就到，几何上
      // 已无死缝。这里再留一段「赶路时间」兜住斜着甩出去 / 手抖走过头的那一下：
      // 离开 wrap 不立刻收，挂 .qm-linger 留 QM_LINGER_MS；指针只要还在「popover ∪ 子菜单」
      // 附近（外扩 QM_NEAR_PAD）动，就把收起重新起算；真的走远或停住才收、才把子菜单归零。
      //
      // 为什么不照页面另外两处（#ctxGaugePop / .run-pill-pop）的老办法「拿伪元素把缝隙铺掉」：
      // 那两处的弹层与触发器同宽同向、缝只有十几像素高；这里子菜单能高到半屏、还整张偏出
      // popover 右缘，铺出来的命中区是一块看不见的墙 —— 鼠标从输入框上方路过也要被它留着菜单。
      // 按时间留、按「指针还在不在附近」续，才是这一格的正确形状。
      var QM_LINGER_MS = 500;
      var QM_NEAR_PAD = 24;
      var qmLinger = 0; // setTimeout 的号；0 = 没有待收的延时
      // 指针此刻还在不在菜单附近（弹层本身 + 已展开的子菜单，各外扩 QM_NEAR_PAD）。
      function nearMenu(x, y) {
        var boxes = [pop.getBoundingClientRect()];
        if (!sub.hidden) boxes.push(sub.getBoundingClientRect());
        for (var i = 0; i < boxes.length; i++) {
          var b = boxes[i];
          if (x >= b.left - QM_NEAR_PAD && x <= b.right + QM_NEAR_PAD &&
              y >= b.top - QM_NEAR_PAD && y <= b.bottom + QM_NEAR_PAD) return true;
        }
        return false;
      }
      // holdPopover 撤回待收的延时（指针又回到菜单上/还在附近）。
      function holdPopover() {
        if (qmLinger) { clearTimeout(qmLinger); qmLinger = 0; }
        pop.classList.add('qm-linger');
      }
      // releasePopoverAfterLinger 起一格新的收起延时；已在计时里就重新起算（这就是「续上」）。
      function releasePopoverAfterLinger() {
        if (qmLinger) clearTimeout(qmLinger);
        qmLinger = setTimeout(function () {
          qmLinger = 0;
          pop.classList.remove('qm-linger');
          closeSubmenu();
        }, QM_LINGER_MS);
      }
      // 赶路途中指针一直在动：只在「待收且还在菜单附近」时把收起再推后一格。
      // 不判 nearMenu 的话，鼠标往聊天区一挪菜单就永远不收了。
      document.addEventListener('mousemove', function (e) {
        if (qmLinger && nearMenu(e.clientX, e.clientY)) releasePopoverAfterLinger();
      });
      var wrap = $('#qmWrap');
      if (wrap) {
        wrap.addEventListener('mouseenter', function () {
          holdPopover();
          loadCurrentModelConfig().then(renderRowTexts);
        });
        wrap.addEventListener('mouseleave', releasePopoverAfterLinger);
      }
      // 行 click：打开子菜单
      pop.querySelectorAll('.qm-row[data-qm-row]').forEach(function (row) {
        row.addEventListener('click', function (e) {
          e.stopPropagation();
          openSubmenu(row);
        });
      });
      // 子菜单选项 click：更新 state + 写入后端（按 inherit 选端点）+ 渲染 + 关闭子菜单
      sub.addEventListener('click', function (e) {
        e.stopPropagation();
        var opt = e.target.closest('.qm-sub-opt');
        if (!opt) return;
        var v = opt.getAttribute('data-qm-sub-value');
        var key = sub.dataset.key;
        if (!key) return;
        if (key === 'model') S.quickModelId = v;
        else if (key === 'reasoning') S.quickReasoningEffort = v;
        renderRowTexts();
        // 持久化到后端（按 inherit 选全局或独立端点）
        persistQuickModel(key);
        closeSubmenu();
      });

      /**
       * 若 worker edit dialog 当前正打开且编辑的就是 S.worker，
       * 重新填充「继承全局 / 模型 / 推理强度 / temperature / thinking / vision / maxTokens」
       * 等所有派生自 S.model 或 S.worker.modelConfig 的字段。
       * 不重置 fApiKey（保留用户已输入但未保存的 key 草稿）。
       */
      function refreshWorkerModalIfOpen() {
        var modal = document.getElementById('modalWorker');
        if (!modal || modal.hidden) return;
        if (modal.getAttribute('data-id') !== (S.worker && S.worker.id)) return;
        var w = S.worker;
        var wm = (w && w.modelConfig) || {};
        var gm = S.model || {};
        // 新建、或历史数据仍为继承壳（无实际字段 / 显式 inherit:true）时回退默认配置。
        var useDefault = !wm || Object.keys(wm).length === 0 || wm.inherit === true;
        var src = useDefault ? gm : wm;
        fillProviderSelect($('#fProvider'), src.provider || '');
        $('#fModel').value = src.model || '';
        $('#fBaseUrl').value = src.baseUrl || '';
        // fApiKey 不动（用户可能正在输入）
        $('#fTemp').value = (src.temperature !== undefined && src.temperature !== null) ? src.temperature : 0.7;
        $('#fMaxTokens').value = src.maxTokens || 100000;
        $('#fThinking').checked = (src.thinking !== undefined) ? !!src.thinking : true;
        $('#fVision').checked = (src.imageUrlEnabled !== undefined) ? !!src.imageUrlEnabled : false;
        $('#fReasoning').value = src.reasoningEffort || '';
      }

      /**
       * 持久化当前选择：
       *   - model 行：写 provider + model + temperature（来自被选 model_configs 行）+ 当前 reasoningEffort
       *   - reasoning 行：只更新 reasoningEffort，不动 model 相关字段
       *
       * 端点：始终写入当前 worker 自身（workers.model_config_json JSON 列）。
       * 每个 worker 拥有独立模型配置，与默认配置无继承关系。
       * 失败 toast，成功静默。
       */
      function persistQuickModel(changedKey) {
        if (!S.worker) return;
        var wm = (S.worker.modelConfig) || {};
        var picked = pickModelById(S.quickModelId);
        var reasoningEffort = S.quickReasoningEffort || '';
        // 以 worker 自身配置为基座（独立副本），叠加本次选择。
        // 关键：apiKey 绝对不能回传。S.worker.modelConfig 来自 API 出口脱敏对象，
        // 若回传会把掩码串写回 DB；即使后端 mergeModelConfig 会识别 ****，
        // 前端也不应承担此风险。快速选择器只改 model/reasoning，不应带 apiKey。
        var newMc = Object.assign({}, wm, { reasoningEffort: reasoningEffort });
        delete newMc.apiKey;
        delete newMc.api_key;
        delete newMc.apikey;
        if (changedKey === 'model' || (changedKey === undefined && picked)) {
          // 兼容两种来源：
          //   modelConfigs 行: {id, name, provider, model, baseUrl, temperature, ...}
          //   liveModels 项:   {id, provider, baseUrl, _source:'live'}  （同一 baseUrl 共享）
          //   切换 model 时只换 model 名字，baseUrl/provider 保留当前 worker 的；temperature 来自 wm 默认
          var pickedModelName = picked ? (picked.model || picked.id) : '';
          var pickedProvider = picked ? (picked.provider || '') : '';
          var pickedBaseUrl = picked ? (picked.baseUrl || '') : '';
          newMc.model = pickedModelName;
          if (pickedProvider) newMc.provider = pickedProvider;
          if (pickedBaseUrl) newMc.baseUrl = pickedBaseUrl;
          newMc.temperature = (typeof picked.temperature === 'number') ? picked.temperature : (wm.temperature || 0.7);
        }
        // 写 worker 自身：本地缓存同步 + 刷新行文字 + 若 dialog 开着也重渲染
        api('PUT', '/api/ai/workers/' + S.worker.id, { modelConfig: newMc })
          .then(function () {
            S.worker.modelConfig = newMc;
            if (Array.isArray(S.workers)) {
              var i2 = S.workers.findIndex(function (x) { return x.id === S.worker.id; });
              if (i2 >= 0) S.workers[i2].modelConfig = newMc;
            }
            renderRowTexts();
            renderQuickModelLabel();
            refreshWorkerModalIfOpen();
          })
          .catch(function (e) {
            toast('保存 worker 设置失败：' + (e && e.message || '未知'), 'err');
          });
      }

      /**
       * 打开 popover 时拉取当前实际生效配置：worker 独立配置直接取自身；
       * 仅历史数据显式 inherit:true 才回退全局默认。
       * 拉完后再走「远端 /v1/models」实时拉当前 worker 端点可用的模型列表（写入 S.liveModels），
       * 优先按 provider+model 命中 liveModels 项，回填到 S.quickModelId。
       */
      function loadCurrentModelConfig() {
        if (!S.worker) return Promise.resolve();
        var wm = (S.worker.modelConfig) || {};
        var inherit = wm.inherit === true; // 仅历史数据显式 inherit:true 才回退全局
        var cfgP = inherit
          ? api('GET', '/api/ai/config/model').catch(function () { return null; })
          : Promise.resolve(wm);
        return cfgP.then(function (cfg) {
          if (!cfg) return;
          // 推理强度
          var re = (typeof cfg.reasoningEffort !== 'undefined')
            ? cfg.reasoningEffort
            : (typeof cfg.reasoning_effort !== 'undefined' ? cfg.reasoning_effort : '');
          S.quickReasoningEffort = re || '';
          // 实时拉当前 worker 端点的模型列表
          S._qmLiveCfg = { provider: cfg.provider, baseUrl: cfg.baseUrl, workerId: S.worker && S.worker.id };
          return loadLiveModels({ provider: cfg.provider, baseUrl: cfg.baseUrl, workerId: S.worker && S.worker.id }).then(function (live) {
            if (!cfg.model) return;
            // 优先按 liveModels 命中：相同 baseUrl 下找同名 model
            var match = null;
            if (live && live.length) {
              match = live.find(function (m) { return m.id === cfg.model; }) || null;
            }
            if (!match && S.modelConfigs && S.modelConfigs.length) {
              // 退化：基础表里按 provider+model 命中
              match = (S.modelConfigs || []).find(function (m) {
                return m.provider === cfg.provider && m.model === cfg.model;
              }) || null;
              if (!match) match = (S.modelConfigs || []).find(function (m) { return m.model === cfg.model; }) || null;
              if (match) match = { id: match.id };
            }
            if (!match && cfg.model) {
              // 最后兜底：直接把 model 名作为 id（用户在远端新加的模型）
              match = { id: cfg.model };
            }
            S.quickModelId = match ? match.id : '';
          });
        });
      }
      // 收尾：显示归 :hover 之后，原来的「全局点击 / ESC 关闭」不再需要 ——
      // 指针离开 wrap 就是关闭，子菜单由 mouseleave 统一归零。
    }
    $('#btnToggleDock').addEventListener('click', function () {
      var right = $('#colRight');
      var hidden = right.classList.toggle('dock-hidden');
      var rs = $('#rightResizer');
      if (rs) rs.classList.toggle('hidden', hidden);
      this.classList.toggle('off', hidden);
      this.title = hidden ? '显示右侧面板' : '隐藏右侧面板';
    });
    $('#btnCloseChat').addEventListener('click', closeCurrentChat);
    // 上下文用量：进度条这一格是唯一的读面（dock 那份面板已删，「刷新」按钮随之消失）。
    // · 悬停第一次进来才拉数据 —— 常驻在输入框上方的东西不该在每次进会话时就先发一次请求；
    //   此后每轮收尾与流式期 1.5s 节流照旧推给它（见 07/06 那两个触发点，面板早就有）。
    // · 点击进度条本体 = 立刻重拉一次，原 dock 面板上那枚「刷新」的语义搬到这里。
    //   绑在 #ctxGauge 而不是外层 wrap：窗体里那一格分类详情的点击也在 wrap 内冒泡，
    //   挂外层会变成「点一下分类详情，顺带把整份读数重画一遍」。
    //   监听只绑一次就够：paintCtxGauge 每次重建的是它里面的内容，本体元素从头到尾是那一个。
    var ctxGaugeWrap = $('#ctxGaugeWrap');
    var ctxGauge = $('#ctxGauge');
    if (ctxGaugeWrap) {
      ctxGaugeWrap.addEventListener('mouseenter', function () { if (S.worker && !ctxLoaded) loadCtxUsage(); });
    }
    if (ctxGauge) {
      ctxGauge.addEventListener('click', function () { if (S.worker) loadCtxUsage(); });
    }
    $('#chatInput').addEventListener('keydown', function (e) {
      if (S_slash.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); slashMove(1); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); slashMove(-1); return; }
        if (e.key === 'Enter' || e.key === 'Tab') {
          if (S_slash.items.length) { e.preventDefault(); applySlash(S_slash.items[S_slash.index]); }
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); closeSlashMenu(); return; }
      } else if (S_at.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); atMove(1); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); atMove(-1); return; }
        if (e.key === 'Enter' || e.key === 'Tab') {
          if (S_at.items.length) { e.preventDefault(); applyAtRef(S_at.items[S_at.index]); }
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); closeAtMenu(); return; }
      }
      // 输入法组词期间的回车是在「确认候选词」，不是发送 —— 中文输入下少这一道就会误发。
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(); }
    });

    // 本地待发队列：整张列表只绑一次点击委托
    bindChatQueue();

    /* textarea 自动撑高：随内容行数动态调整高度 */
    (function () {
      var ta = $('#chatInput');
      function fit() {
        ta.style.height = 'auto';
        ta.style.height = Math.min(ta.scrollHeight, 200) + 'px';
        refreshComposerButtons();
      }
      ta.addEventListener('input', fit);
      // 初始适配 + 窗口 resize 后也重新计算（防极端情况）
      fit();
      window.addEventListener('resize', fit);
      // 暴露给 send() 清空后调用
      S._fitInput = fit;
      // 斜杠指令 / @文件引用 面板：输入时分别根据 caret 处 / 或 @ 开头的词触发与过滤
      ta.addEventListener('input', function () { updateSlashMenu(); updateAtMenu(); });
      // 事件委托：面板只绑定一次，避免每次渲染重复 addEventListener
      attachPaletteDelegation('#slashMenu', S_slash, applySlash);
      attachPaletteDelegation('#atMenu', S_at, applyAtRef);
    })();

    // 点击面板外部（非输入框、非面板）时关闭斜杠 / @ 菜单
    document.addEventListener('click', function (e) {
      var sbox = $('#slashMenu');
      if (sbox && !sbox.hidden && !sbox.contains(e.target) && e.target !== $('#chatInput')) closeSlashMenu();
      var abox = $('#atMenu');
      if (abox && !abox.hidden && !abox.contains(e.target) && e.target !== $('#chatInput')) closeAtMenu();
    });

    // 输入框粘贴图片：剪贴板里 image/* → 上传到 /api/ai/uploads → 加为附件
    // 兜底：若剪贴板无 image 但与 S._lastCopy 缓存的文本一致且在 60s 内，从内存补回图片
    $('#chatInput').addEventListener('paste', function (e) {
      var cd = e.clipboardData;
      if (!cd) return;
      var files = [];
      for (var i = 0; i < cd.items.length; i++) {
        var it = cd.items[i];
        if (it.kind === 'file' && it.type && it.type.indexOf('image/') === 0) {
          var f = it.getAsFile();
          if (f) files.push(f);
        }
      }
      // 兜底：clipboardData 里的图片丢了 → 查 S._lastCopy 内存缓存
      if (!files.length && S._lastCopy && (Date.now() - S._lastCopy.ts) < 60000) {
        var pastedText = cd.getData && cd.getData('text/plain') || '';
        if (pastedText.trim() && pastedText.trim() === S._lastCopy.text.trim()) {
          files = S._lastCopy.blobs.map(function (b) {
            return new File([b.blob], b.name, { type: b.mime });
          });
        }
      }
      if (!files.length) return; // 让浏览器默认处理纯文本粘贴
      e.preventDefault();
      // 把剪贴板里的文本手动插入到 input（替代被 preventDefault 阻止的默认行为）
      var pastedText2 = cd.getData && cd.getData('text/plain') || '';
      if (pastedText2) {
        var input = $('#chatInput');
        if (input) {
          if (document.queryCommandSupported && document.queryCommandSupported('insertText')) {
            document.execCommand('insertText', false, pastedText2);
          } else {
            var start = input.selectionStart || input.value.length;
            var end = input.selectionEnd || input.value.length;
            input.value = input.value.slice(0, start) + pastedText2 + input.value.slice(end);
            input.selectionStart = input.selectionEnd = start + pastedText2.length;
            input.dispatchEvent(new Event('input', { bubbles: true }));
          }
        }
      }
      uploadFiles(files).then(function (items) {
        items.forEach(function (it) {
          S.attachments.push({
            id: it.id, url: it.url, name: it.name, mime: it.mime || '', size: it.size,
            kind: 'image', content: it.content || null
          });
        });
        renderAttachPreview();
        toast('已粘贴 ' + files.length + ' 张图片', 'ok');
      }).catch(function (err) {
        toast('粘贴图片失败：' + (err && err.message || '未知错误'), 'err');
      });
    });

    $('#btnNewSession').addEventListener('click', newSession);
    $('#btnReloadSessions').addEventListener('click', function () { loadSessions(S.sessionId).catch(fail); });

    // 用户记忆 / 客户配置已合并进 worker 编辑弹窗的「记忆」面板（不再作为独立 tab），不再需要独立按钮绑定

    // dock「文件」面板那五颗钮（刷新/切换目录/新建文件/新建目录/打开）2026-10-24 整排撤掉：
    // 形状对齐 IDEA 项目视图，动作全走列表右键菜单。那五条逻辑没有消失，只是换了入口——
    // 新建与删除住 app.js/07a 的 fileCtxRun，「切换工作目录」与「在资源管理器中打开」是它调的
    // switchWorkingDir / openInExplorer（原来就写在这几条绑定里）。
    FileModal.bind();
    initTraceModal();
    initCapabilityTestModal();
    ChatScroll.init();

    bindModals();
    bindDock();
    // 刷新按钮：排队消息已并入 sessionTaskList，统一刷新该列表
    $('#btnReloadPending').addEventListener('click', function () { loadSessionTasks().catch(fail); });
    // 后台任务面板：刷新按钮 + 列表事件委托（输出 / 停止）
    var btnBgRefresh = $('#btnBgTasksRefresh');
    if (btnBgRefresh) btnBgRefresh.addEventListener('click', function () { loadBackgroundTasks().catch(fail); });
    var bgList = $('#bgTaskList');
    if (bgList) bgList.addEventListener('click', function (e) {
      var tgt = e.target.closest ? e.target.closest('button[data-task]') : null;
      if (!tgt) return;
      var tid = tgt.getAttribute('data-task');
      if (tgt.classList.contains('bgt-output')) bgShowOutput(tid);
      else if (tgt.classList.contains('bgt-kill')) bgKillTask(tid);
    });
  }

  // ============================================================ 维护：角色预设
  var rpEditingId = null;
  var mtRows = [];
  var mtEditingId = null;
  var mtPickMode = false;
  var mtPickTarget = 'worker'; // 'worker' | 'global'

  function closeTsMenu() {
    var p = $('#tsMenuPopup'); if (p) p.style.display = 'none';
    var b = $('#tsMenuBtn'); if (b) b.classList.remove('active');
  }

  // ---------------------------------------------------------- 能力自检（function calling / MCP / Skill）
  // 2026-11-02 重构：从「全屏浮层」改为「主页面标签页」（WORK_TABS 的 cap 一项，见 12f）。
  // 这里只做入口收口：关掉更多菜单、按标签页打开；面板显隐与互斥全交给 workTabs。
  function openCapabilityTestModal() {
    closeTsMenu();
    workTabOpen('cap');
  }

  // 标签页形态下没有 worker 上下文：始终按全局工作区实测（路径选择器落全局工作区）。
  function capSelfTestOnShow() {
    capWorkerId = '';
    setText('#ctSub', '点击左侧 工具 / 技能 / MCP 项，右侧弹出测试窗体（功能描述 + demo 参数 + 测试按钮），点击测试执行实际功能');
    capDynamicOptions = {};
    loadCapabilityTools();
  }

  function closeCapabilityTestModal() {
    // 预览窗叠在这张窗体内部（13d），关宿主时同批收掉：留着它下次开窗就带一扇陈旧预览。
    foldCapOcrPreview();
    workTabClose('cap');
  }

  // 加载能力自检所需的动态下拉数据（如 session_id 下拉列表）。
  function loadCapDynamicOptions(wid) {
    if (!wid) return;
    api('GET', API + '/' + encodeURIComponent(wid) + '/sessions')
      .then(function (data) {
        if (Array.isArray(data)) {
          capDynamicOptions.sessions = data;
          // 若当前已渲染的表单包含 session_id 下拉，刷新之
          if (capCurrentTool) renderSchemaForm(capCurrentTool.parameters, collectFormArgs());
        }
      })
      .catch(function (e) { log('warn', 'cap', 'loadCapDynamicOptions 失败:', e && e.message); });
  }

