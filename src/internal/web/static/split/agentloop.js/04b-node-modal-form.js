  function alOpenNodeModal(preset, pos, opts) {
    // 每次打开节点弹窗都重置 Word 模板的暂存（待保存的快照 / 清除意向），避免上一个节点上传过没保存、
    // 被带进下一个节点的库（这是 2026-10-20 改判后「上传只暂存、保存才落库」的配套边界）。
    // 重置放这里、不放 alBindWtTemplateUpload：后者也会被「切类型到别类」触发，若在那里清零、
    // 再把类型切回本类，已上传未保存的快照会被静默抹掉。
    // 注意：暂存改绑在弹窗实例 m 上（m._wtPendingStyles / m._wtClearEmbed），故清零语句在 m 创建之后，
    // 见下方 var m = alMakeModal 那一行的紧邻处。
    var editing = !!(preset && preset.id);
    var n = preset || {};
    var w = (typeof S !== 'undefined' && S && S.worker) ? S.worker : null;
    var workerConfig = alSafeObj((w && (w.config || w.worker_config)) || {});
    if (!editing) {
      // 新建节点：模型/工具/技能/MCP/运行参数、以及判定的审查模型统一继承 worker 配置；
      // 仅保留系统提示词/工作模式作为可选覆写。
      if (w) {
        if (!n.workSystemPrompt) n.workSystemPrompt = w.systemPrompt || '';
        if (!n.workMode) n.workMode = w.mode || '';
      }
    }
    var type = n.type || 'model';
    var workCfgObj = alSafeObj(n.workConfig);
    // E2E 测试节点默认使用工具白名单：首次编辑/新建且未配置 tools 时，自动选中 E2E 默认工具集。
    if (type === 'e2e' && (!workCfgObj.tools || Object.keys(workCfgObj.tools).length === 0)) {
      workCfgObj.tools = { enabled: true, selected: AL_E2E_DEFAULT_TOOLS.slice() };
    }
    var branchCondObj = alSafeObj(n.branchCond);
    var allNodes = (_alLoop && _alLoop.nodes) || [];

    var typeSel = '<div class="form-group"><label>节点类型</label><select id="alNodeType" class="input">';
    AL_PALETTE.forEach(function (t) { typeSel += '<option value="' + t + '"' + (t === type ? ' selected' : '') + '>' + alNodeLabel(t) + '</option>'; });
    typeSel += '</select></div>';
    // 任务说明(taskDesc)：Word 模板是纯逻辑节点、不调模型、执行也一处都不读（见 01 的 word-template 说明书），
    // 这一格对它纯属假旋钮——留在面板上只会让人误以为「填了会影响产出」。故 word-template 不渲染它。
    // 其余类型照旧保留：taskDesc 仍用于画布上的节点命名/标签（见 02-canvas-modal.js），那不是节点功能、不能砍。
    var taskDescField = (type === 'word-template')
      ? ''
      : alTextareaField('alNodeTask', '任务说明(taskDesc)', n.taskDesc || '', 2);
    var commonTab = typeSel + taskDescField;

    var roleTab =
      '<div class="al-section-title">角色与提示词</div>' +
      alTextareaField('alWorkSystemPrompt', '系统提示词覆写(workSystemPrompt)', n.workSystemPrompt || '', 2,
        '留空继承 worker 系统提示词（模型 / 工具 / 技能 / MCP / 运行参数也统一继承 worker）') +
      alSelectField('alWorkMode', '工作模式(workMode)', AL_WORK_MODE_OPTIONS, n.workMode || '', '继承 worker 默认');

    var judgeTab =
      '<div class="al-section-title">判定阈值</div>' +
      alNumberField('alPassScore', '通过分数线(0-100)', n.passScore || 0, 0, 1,
        '0 = 完全听模型判定；>0 时分数不达标仍判不通过并驱动回环') +
      '<div class="form-group"><label class="switch"><input type="checkbox" id="alEnableReflect" ' + (n.enableReflect ? 'checked' : '') + '> 启用二次校验（基于 worker 模型复核）</label></div>' +
      '<div class="al-hint">二次校验统一用 worker 现行模型；勾选后审查提示词取本节点的反思配置快照（不随 worker 漂移），本类型不提供「角色」Tab。</div>';

    var branchTab = alBranchCondFields(branchCondObj, allNodes, type);
    // 节点专属 workConfig（切类型时由 updateTabs 重绘，见 #alNodeCfg）。
    // meta 带 passScore：它不在 workConfig 里而是节点的独立列，e2e 的「配置」Tab 要回显它。
    var nodeMeta = { passScore: n.passScore || 0 };
    var configTab = '<div id="alNodeCfg">' + alNodeConfigTab(type, workCfgObj, nodeMeta) + '</div>';

    // 能力标签页：E2E 测试节点支持节点级工具 / 技能 / MCP 筛选。
    var capabilityTab =
      '<div class="al-section-title">节点级能力配置</div>' +
      '<div class="al-hint">以下工具 / 技能 / MCP 仅对本 E2E 测试节点生效；未声明的能力继承 worker 配置。</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">工具</div>' + alWorkConfigFields('param', null) + '</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">技能</div>' + alWorkConfigFields('skill', 'skill') + '</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">MCP</div>' + alWorkConfigFields('mcp', 'mcp') + '</div>';

    // 测试面板：已保存的节点可直接运行单节点测试，查看「提交了什么 / 返回了什么 / 流入下个节点什么」。
    var testTab =
      '<div class="al-test-box">' +
      (editing
        ? '<div class="form-group"><label>测试任务（task）</label>' +
          '<textarea id="alTestTask" class="input" rows="2" placeholder="输入一段测试任务，点击运行后从画布入口沿真实路由跑到本节点（不落库）"></textarea></div>' +
          '<button class="btn primary" id="alTestRun" type="button">运行测试</button>'
        : '<div class="al-test-hint">请先保存节点后再测试（测试需要节点已落库）。</div>') +
      '<div id="alTestResult" class="al-test-result"></div>' +
      '</div>';

    // opts.tab：从节点图标单击进来时直接落在「配置」Tab（用户裁定：入口要能独立配压缩）。
    var wantTab = (opts && opts.tab) || 'basic';
    var tabs = [
      { id: 'basic', label: '基础', html: commonTab, active: wantTab === 'basic' },
      { id: 'role', label: '角色', html: roleTab },
      { id: 'config', label: '配置', html: configTab, active: wantTab === 'config' },
      // 「模板」栏（2026-10-21 用户裁定「模板配置用独立的」）：简历模板库 + 上传 + 实时预览，
      // 点中哪一行就是本节点的 theme。只有两枚读它的节点挂得起（判据见 updateTabs 那处 show 表），
      // 整套面板住在 04a，这一栏只给一个宿主 div——它是 theme 那一格的编辑器，不是第二份状态。
      { id: 'resume-tpl', label: '模板', html: '<div id="alRtpHost"></div>' },
      { id: 'capability', label: '能力', html: capabilityTab },
      { id: 'judge', label: '判定', html: judgeTab },
      { id: 'branch', label: type === 'intent' ? '意图分流' : '分支', html: branchTab },
      // 「接口」Tab：只读说明本节点类型读/写哪些通道，内容整份来自服务端 dao/node_iface.go
      // 的那份声明（渲染器在 01b-node-ifaces.js），前端不重述判据。
      { id: 'iface', label: '接口', html: '<div id="alNodeIface"></div>' },
      { id: 'help', label: '帮助', html: '<div id="alNodeHelp"></div>' },
      { id: 'test', label: '测试', html: testTab }
    ];

    // 2026-10-21 用户裁定「编辑节点弹窗框样式改成全局配置那种样式」：身体从顶部横页签
    // （.al-tabs）换成左栏分类导航 + 右栏面板（.modal-body.wm-two-col.wm-config，与
    // #modalBasicInfo 同族），头部同步换成 .modal-head.qp-head。两个 opts 都在 alMakeModal。
    // 2026-10-22 用户裁定：「保存」上移进标题条（qp-close 左边），底部那条 modal-foot
    // 连同「关闭」btn ghost 整条去掉——出口只剩标题条的 ✕、Esc 与点遮罩。
    var body = alNodeCatsHTML(tabs);
    var m = alMakeModal(editing ? '编辑节点' : '新建节点', body, '保存', { bodyClass: 'wm-two-col wm-config', qpHead: true });
    // 重置绑在弹窗实例 m 上的 Word 模板暂存（见函数头注释）：每开一颗弹窗都拿到全新 m，跨弹窗不串台。
    m._wtPendingStyles = '';
    m._wtPendingBytes = 0;
    m._wtClearEmbed = false;
    // 选中即上传之后，「还在飞的那一次读取」也要从零起算：保存时要靠它拦一下
    //（否则保存与回执赛跑，落库的 templateStyles 可能是空的——用户看到的正是「存了却没有模板」）。
    m._wtBusy = false;
    m._wtSeq = 0;
    m.overlay.classList.add('rf-node-modal');
    alBindNodeCats(m);
    alBindRailResizer(m);
    alBindNumberSteppers(m);
    alBindBranchCond(m, allNodes, type);
    m._workConfigOriginal = workCfgObj;
    alBindWorkConfig(m, workCfgObj, 'param', null);
    alBindWorkConfig(m, workCfgObj, 'skill', 'skill');
    alBindWorkConfig(m, workCfgObj, 'mcp', 'mcp');

    function updateTabs() {
      var t = m.body.querySelector('#alNodeType').value;
      // 每一类节点都有输入/输出接口，所以「接口」Tab 对全部 14 类都常驻（不像 role/config 那样按类型开关）。
      var show = { basic: true, iface: true, help: true, test: true };
      // 模型/E2E/意图分流节点保留「角色」Tab（系统提示词/工作模式可选覆写）；
      // E2E 测试节点额外保留「能力」Tab，可单独配置本节点可见的工具 / 技能 / MCP。
      // 工具节点刻意**不给**这一格：它全程不调模型（只执行上一 model 节点请求的调用），
      // 而 ApplyNodeOverride 在下一个 model 节点会被它自己的配置整体重置（空值回落 worker 基线，
      // 不继承上一节点），所以这里填了系统提示词既不改变本节点、也不泄漏给下游——是一格假旋钮。
      if (t === 'model' || t === 'e2e' || t === 'intent') {
        show.role = true;
      }
      // 「配置」Tab：见 AL_CONFIG_TAB_TYPES（名单与保存路径共用同一份，漏一项 = 面板填了不落库）。
      if (AL_CONFIG_TAB_TYPES.indexOf(t) >= 0) {
        show.config = true;
        // 重绘之后必须重新接线：这三处控件都住在「配置」Tab 的 HTML 里（或由它内部的格子驱动）、
        // 又都没有对应的 workConfig 键，原先只在弹窗打开那一刻绑过一次——
        // 整块 innerHTML 换掉之后旧监听跟着旧 DOM 一起没了，按钮看着在、点了完全没反应
        // （静默失败，连一句报错都没有：真 Chrome 里量到「切类型 → 上传」回执恒为空）。
        // 三个绑定函数自己带「同一枚按钮只绑一次」的标记，所以这里多调几次不会变成点一次发两遍。
        // ⚠ 这三行必须**紧跟**重绘那一句：围栏按「重绘句之后一窗之内有没有重新接线」取判据。
        // 简历模板面板的 DOM 住在「模板」栏（不在 #alNodeCfg 里、不会被重绘），但它编辑的那枚隐藏
        // input 刚被重绘换回库里的原值——不重新推一次选中项，用户刚点的那一行会静默退回。
        var cfgEl = m.body.querySelector('#alNodeCfg');
        if (cfgEl) cfgEl.innerHTML = alNodeConfigTab(t, t === type ? workCfgObj : {}, nodeMeta);
        alBindKbIngest(m);
        alBindWtTemplateUpload(m);
        alBindResumeTemplatePanel(m);
        // 从「配置」栏搬到「模板 → 数据规则」页的那组多选框（2026-10-22 用户裁定；
        // 2026-10-26「数据 JSON」页撤掉后随它搬进「数据规则」页）：它按节点类型二选一
        // （约束＝栏目 / 渲染＝格式），所以必须跟着 t 重灌一次——切类型后槽里还留着上一类的
        // 勾选框，就是最坏的一种串台：把「导出的格式」勾进了约束节点，保存下来是一串没人读的键。
        alRtpMovedRender(m, t, t === type ? workCfgObj : {});
      }
      // 「模板」栏只对真读 theme 的两类节点开（约束节点无条件读，渲染节点在 templateMode=builtin 档读）：
      // 其余类型连 theme 这一格都没有，挂上去就是一栏没人读的编辑器，还会白发一次 GET /resume-templates。
      show['resume-tpl'] = (t === 'model-constraint' || t === 'template-render');
      if (t === 'e2e') {
        show.capability = true;
      }
      if (t === 'judge' || t === 'validate') {
        show.judge = true;
      } else if (t === 'branch' || t === 'intent') {
        show.branch = true;
      }
      // 切换类型时同步规则区的标题与提示（intent 节点按「意图规则」口径说明）。
      var isIntent = (t === 'intent');
      var rTitle = m.body.querySelector('#alRulesTitle');
      if (rTitle) rTitle.textContent = isIntent ? '意图规则（按连线顺序取首条命中）' : '分支规则（按连线顺序取首条命中）';
      var rHint = m.body.querySelector('#alRulesHint');
      if (rHint) rHint.textContent = isIntent ? AL_RULE_HINT_INTENT : AL_RULE_HINT_BRANCH;
      // 左栏分类按类型开关（.wm-cat-item），右栏面板（.wm-pane）跟着 active 走。
      m.body.querySelectorAll('.wm-cat-item').forEach(function (cat) {
        cat.classList.toggle('hidden', !show[cat.getAttribute('data-cat')]);
      });
      // 帮助 Tab 随节点类型刷新内容。
      var helpEl = m.body.querySelector('#alNodeHelp');
      if (helpEl) { helpEl.innerHTML = renderNodeHelp(t); }
      // 「接口」Tab 同样随类型刷新；清单还没到时渲染器自己会异步重画（见 alRenderNodeIface）。
      var ifaceEl = m.body.querySelector('#alNodeIface');
      if (ifaceEl) alRenderNodeIface(ifaceEl, t);
      var activeCat = m.body.querySelector('.wm-cat-item.active');
      if (activeCat && activeCat.classList.contains('hidden')) {
        var firstVisible = m.body.querySelector('.wm-cat-item:not(.hidden)');
        if (firstVisible) {
          var id2 = firstVisible.getAttribute('data-cat');
          m.body.querySelectorAll('.wm-cat-item').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-cat') === id2); });
          m.body.querySelectorAll('.wm-pane').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-panel') === id2); });
        }
      }
    }
    m.body.querySelector('#alNodeType').addEventListener('change', updateTabs);
    updateTabs();

    // 测试 Tab：运行单节点测试，查看「提交/返回/流入」三组 I/O。仅编辑已落库节点时按钮存在。
    var testRunBtn = m.body.querySelector('#alTestRun');
    if (testRunBtn) {
      testRunBtn.addEventListener('click', function () {
        var taskEl = m.body.querySelector('#alTestTask');
        var task = taskEl ? taskEl.value.trim() : '';
        if (!task) { toast('请先填写测试任务', 'warn'); return; }
        var resultEl = m.body.querySelector('#alTestResult');
        resultEl.innerHTML = '<div class="al-test-loading">测试运行中（不落库，仅追踪 I/O）…</div>';
        testRunBtn.disabled = true;
        api('POST', alBase() + '/nodes/' + encodeURIComponent(n.id) + '/test', { task: task })
          .then(function (res) {
            resultEl.innerHTML = renderTestResult(res);
          })
          .catch(function (e) {
            resultEl.innerHTML = '<div class="al-test-err">' + esc((e && e.message) || '测试失败') + '</div>';
          })
          .finally(function () { testRunBtn.disabled = false; });
      });
    }

    // 知识库那颗「扫描这个目录并入库」（按钮 HTML 与接线函数都在 01：04 已满 993 行，体量闸在 1000）。
    alBindKbIngest(m);
    // Word 模板那一格的 dropzone（选中即读样式）与「清除内嵌模板」：同一住处、同一原因
    // （无 workConfig 键的控件不进 04 的配对围栏）；暂存的重置在 alOpenNodeModal 开头那一次做。
    alBindWtTemplateUpload(m);

    m.saveBtn.addEventListener('click', function () {
      var t = m.body.querySelector('#alNodeType').value;
      // Word 模板：选中即上传之后，保存与那次读取是两条并发的路。正在读样式时点保存，
      // 暂存还是空的 ⇒ 落库出来就是「点了保存却没有模板」（用户报的就是这一长相，只是当时的起因是漏点按钮）。
      // 这里只耽误这一次点击，不自动重试：读样式是秒级的事，让他看着回执行出现「已读出 N 条样式」再点。
      if (t === 'word-template' && m._wtBusy) {
        toast('模板还在读样式，等这一下读完再保存', 'warn');
        return;
      }
      // Word 模板不渲染「任务说明」框（纯逻辑节点、执行不消费 taskDesc），保存时沿用原值，
      // 否则打开一个已命名的 word-template 节点再保存会把画布命名静默抹掉。
      var taskDescVal = (t === 'word-template') ? (n.taskDesc || '') : val(m, 'alNodeTask');
      var payload = { type: t, taskDesc: taskDescVal };
      if (pos) { payload.posX = pos.posX; payload.posY = pos.posY; }
      // 仅发送本节点类型实际消费过的字段。
      // 模型/E2E/意图分流节点：系统提示词/工作模式可选覆写，能力统一继承 worker。
      // 工具节点不发：它不调模型，这两份覆写没有任何读取者（见 updateTabs 里同一处的说明）。
      // E2E 测试节点：额外支持节点级能力配置（tools/skills/mcp 白名单/黑名单）。
      if (t === 'model' || t === 'e2e' || t === 'intent') {
        payload.workSystemPrompt = val(m, 'alWorkSystemPrompt');
        payload.workMode = val(m, 'alWorkMode');
      }
      // e2e 的 workConfig 有两个来源：「能力」Tab（工具/技能/MCP 白名单）与「配置」Tab（压缩段）。
      // 后者必须以两者合并为底——写成两条先后赋值就是谁在后谁赢，前一个 Tab 填的东西静默消失。
      if (t === 'e2e') {
        payload.workConfig = alReadNodeConfig(m, t, alReadWorkConfig(m));
      } else if (AL_CONFIG_TAB_TYPES.indexOf(t) >= 0) {
        payload.workConfig = alReadNodeConfig(m, t, workCfgObj);
      }
      if (t === 'judge' || t === 'validate') {
        payload.passScore = parseInt(val(m, 'alPassScore'), 10) || 0;
        var enableReflectEl = m.body.querySelector('#alEnableReflect');
        payload.enableReflect = enableReflectEl ? enableReflectEl.checked : false;
      } else if (t === 'e2e') {
        // passScore 与判定节点同一列（applyPassScore 在 e2e 的两条判定路径上都会读它）。
        payload.passScore = parseInt(val(m, 'alCfgE2EPassScore'), 10) || 0;
      } else if (t === 'branch' || t === 'intent') {
        payload.branchCond = JSON.stringify(alReadBranchCond(m));
      }
      var req;
      if (editing) req = api('PUT', alBase() + '/nodes/' + encodeURIComponent(n.id), payload);
      else req = api('POST', alBase() + '/nodes', payload);
      // onCreated 只挂在「新建」那一路：端口 ＋ / 侧栏「接在此节点之后」时，建完要把新节点
      // 接到那个父节点的出边上。编辑那一路没有新 id，回调必须跳过（否则会连出一条自环）。
      req.then(function (r) {
        m.close(); reloadAfterEdit();
        if (!editing && opts && typeof opts.onCreated === 'function' && r && r.id) opts.onCreated(r.id);
      }).catch(function (e) { toast((e && e.message) || '保存节点失败', 'err'); });
    });
    setTimeout(function () { var el = m.body.querySelector('#alNodeTask'); if (el) el.focus(); }, 30);
  }

  function reloadAfterEdit() {
    // 画布若开着，立即重载重绘（否则新建/编辑节点后画布不刷新，要重开才能看到）。
    if (typeof _alCanvasReload === 'function') { _alCanvasReload(); }
    loadAgentLoopRuns().catch(function () {});
  }

  // ---------- 运行 ----------
  // 注意：alRunLoop/alPollRun 是顶层函数（window.openAgentLoopRun 也会调用），
  // 但运行时高亮/状态都依赖画布弹窗内的闭包函数。通过 _alCtx 桥接，避免直接引用闭包作用域。
