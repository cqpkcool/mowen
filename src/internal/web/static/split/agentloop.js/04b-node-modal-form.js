  function alOpenNodeModal(preset, pos, opts) {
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
    var commonTab = typeSel + alTextareaField('alNodeTask', '任务说明(taskDesc)', n.taskDesc || '', 2);

    var roleTab =
      '<div class="al-section-title">角色与提示词</div>' +
      '<div class="al-hint">模型 / 工具 / 技能 / MCP / 运行参数统一继承 worker 配置，不在节点单独配置。</div>' +
      alTextareaField('alWorkSystemPrompt', '系统提示词覆写(workSystemPrompt)', n.workSystemPrompt || '', 2) +
      alSelectField('alWorkMode', '工作模式(workMode)', AL_WORK_MODE_OPTIONS, n.workMode || '', '继承 worker 默认');

    var judgeTab =
      '<div class="al-section-title">判定阈值</div>' +
      alNumberField('alPassScore', '通过分数线(0-100)', n.passScore || 0, 0, 1) +
      '<div class="al-hint">0 表示完全听模型判定；>0 时模型虽判通过但分数不达标仍判不通过，驱动分支回环重生成。</div>' +
      '<div class="form-group"><label class="switch"><input type="checkbox" id="alEnableReflect" ' + (n.enableReflect ? 'checked' : '') + '> 启用二次校验（基于 worker 模型复核）</label></div>' +
      '<div class="al-hint">判定与模型 / 工具节点一样统一使用 worker 现行模型（原「反思模型」独立配置已移除）；勾选下面开关后，审查提示词取本节点的反思配置（创建时从 worker 拷贝的快照，之后不随 worker 漂移）。<br>本类型卡片刻意不给「角色」Tab：上面两处提示词来源（反思列 / 未勾选时的干活提示词列）在卡片上都没有输入格，只能由模板播种或导入写入——面板上能改的只有这一格分数线。</div>';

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
      { id: 'capability', label: '能力', html: capabilityTab },
      { id: 'judge', label: '判定', html: judgeTab },
      { id: 'branch', label: type === 'intent' ? '意图分流' : '分支', html: branchTab },
      { id: 'help', label: '帮助', html: '<div id="alNodeHelp"></div>' },
      { id: 'test', label: '测试', html: testTab }
    ];

    var body = alTabsHTML(tabs);
    var m = alMakeModal(editing ? '编辑节点' : '新建节点', body, '保存');
    m.overlay.classList.add('rf-node-modal');
    alBindTabs(m);
    alBindNumberSteppers(m);
    alBindBranchCond(m, allNodes, type);
    m._workConfigOriginal = workCfgObj;
    alBindWorkConfig(m, workCfgObj, 'param', null);
    alBindWorkConfig(m, workCfgObj, 'skill', 'skill');
    alBindWorkConfig(m, workCfgObj, 'mcp', 'mcp');

    function updateTabs() {
      var t = m.body.querySelector('#alNodeType').value;
      var show = { basic: true, help: true, test: true };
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
        var cfgEl = m.body.querySelector('#alNodeCfg');
        if (cfgEl) cfgEl.innerHTML = alNodeConfigTab(t, t === type ? workCfgObj : {}, nodeMeta);
      }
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
      m.body.querySelectorAll('.al-tab').forEach(function (tab) {
        var id = tab.getAttribute('data-tab');
        tab.classList.toggle('hidden', !show[id]);
      });
      // 帮助 Tab 随节点类型刷新内容。
      var helpEl = m.body.querySelector('#alNodeHelp');
      if (helpEl) { helpEl.innerHTML = renderNodeHelp(t); }
      var activeTab = m.body.querySelector('.al-tab.active');
      if (activeTab && activeTab.classList.contains('hidden')) {
        var firstVisible = m.body.querySelector('.al-tab:not(.hidden)');
        if (firstVisible) {
          var id2 = firstVisible.getAttribute('data-tab');
          m.body.querySelectorAll('.al-tab').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab') === id2); });
          m.body.querySelectorAll('.al-tab-content').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab-panel') === id2); });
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

    m.saveBtn.addEventListener('click', function () {
      var t = m.body.querySelector('#alNodeType').value;
      var payload = { type: t, taskDesc: val(m, 'alNodeTask') };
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
