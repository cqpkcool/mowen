  function cmVerdictClass(v) {
    if (v === 'pass') return 'assistant';
    if (v === 'fail' || v === 'revise_request') return 'tool';
    if (v === 'error') return 'tool'; // 模型/基础设施调用失败：红，区别于真实「不通过」
    return '';
  }
  function cmVerdictLabel(v) {
    if (v === 'pass') return '通过';
    if (v === 'fail') return '不通过';
    if (v === 'revise_request') return '修订';
    if (v === 'error') return '调用失败';
    return '待定';
  }

  // 委员会面板：与 dock 中其他面板（会话/文件/任务列表）共用同一套组件词汇。
  // 折叠外壳由 index.html 提供；此处只渲染内部 list / 工具条，默认直接展开委员列表。
  function renderCommittee(view) {
    var el = $('#committeeView');
    if (!el) return;
    var wid = S.worker && S.worker.id;
    var html = '';
    html += '<div class="members-toolbar">';
    html += '<button class="btn tiny" id="btnReviewerAdd">+ 添加评审员</button>';
    var autoBtnCls = 'btn tiny ghost' + (cmAutoGenerating ? ' btn-loading' : '');
    var autoBtnText = cmAutoGenerating ? '生成中…' : ICO_BOT_SVG + ' 自动生成';
    var autoBtnDisabled = cmAutoGenerating ? ' disabled' : '';
    html += '<button class="' + autoBtnCls + '" id="btnReviewerAuto" title="按当前员工人设让下游 LLM 推荐 3 个互补评审员"' + autoBtnDisabled + '>' + autoBtnText + '</button>';
    html += '<button class="btn tiny danger ghost" id="btnReviewerClear" title="清空本员工全部评审员（评审员本体删除，历史评审记录保留）">清空</button>';
    html += '<button class="btn tiny ghost" id="btnReviewerRefresh" title="手动刷新委员列表">刷新</button>';
    html += '<button class="btn tiny ghost" id="btnReviewHistory" title="弹出全屏历史评审记录（时间线）">' + ICO_HISTORY_SVG + ' 历史评审记录</button>';
    html += '</div>';
    html += '<div id="rvList" class="members"></div>';

    // 渲染前：保存列表滚动位置，避免手动刷新重写 DOM 后跳回顶部
    var rvListBefore = $('#rvList');
    _rvScrollTops['rvList'] = rvListBefore ? rvListBefore.scrollTop : 0;
    el.innerHTML = html;

    // 工具条：添加（弹窗）/ 自动生成 / 清空 / 手动刷新
    var addBtn = $('#btnReviewerAdd');
    if (addBtn) addBtn.addEventListener('click', function () {
      fetchGlobalDefaultModel().then(function (defaultMc) {
        cmOpenReviewerModal(null, defaultMc);
      });
    });
    // 自动生成 / 清空 / 刷新
    var autoBtn = $('#btnReviewerAuto');
    if (autoBtn) autoBtn.addEventListener('click', cmAutoGenerateReviewers);
    var clearBtn = $('#btnReviewerClear');
    if (clearBtn) clearBtn.addEventListener('click', cmClearReviewersConfirm);
    var refreshBtn = $('#btnReviewerRefresh');
    if (refreshBtn) refreshBtn.addEventListener('click', function () { loadCommittee().catch(function () {}); });
    // 全屏历史评审记录时间线
    var historyBtn = $('#btnReviewHistory');
    if (historyBtn) historyBtn.addEventListener('click', openReviewHistoryModal);
    // 列表点击委托：编辑 / 停用-启用 / 删除
    var rvList = $('#rvList');
    if (rvList) rvList.addEventListener('click', function (e) {
      var btn = e.target.closest ? e.target.closest('button[data-act]') : null;
      if (!btn) return;
      var id = btn.getAttribute('data-id');
      var act = btn.getAttribute('data-act');
      if (act === 'edit') {
        var r = (_rvCache || []).filter(function (x) { return x.id === id; })[0];
        cmOpenReviewerModal(r);
      } else if (act === 'del') {
        cmDeleteReviewer(id);
      } else if (act === 'toggle') {
        cmToggleReviewer(id, btn.getAttribute('data-enabled') === '1');
      }
    });
    // 渲染骨架后立刻加载评审员列表与其审批记录（按当前选中员工寻址）。
    cmLoadReviewers();
  }

  // ---------------------------------------------------------- 委员会「委员」列表：评审员管理（深抽：独立实体）
  var _rvCache = [];          // 当前工作室评审员列表缓存（编辑时按 id 取回完整对象）
  var _rvEditing = null;      // 正在编辑的评审员对象（null=新增）
  var _rvOriginalMc = null;   // 编辑模式原始 modelConfig 深拷贝（保存时作基座）
  var _rvOpenIn = null;       // 编辑器打开位置：'inline'（卡片编辑内联） | 'modal'（添加评审员弹窗）
  var _rvScrollTops = {};     // 委员会面板内独立滚动容器 scrollTop：{rvList:N}（手动刷新重写 DOM 前保存，渲染后恢复）

  function cmLoadReviewers(sid) {
    sid = sid || _committeeWorkerId;
    if (!sid) return;
    _committeeWorkerId = sid;
    // 委员列表 + 本工作室全部评审跑次（含决策）一次性拉取：把跑次按 reviewerId 分组后挂到各委员卡片下，
    // 点击某条审批记录复用现有 reviewerRunModal 弹窗看完整调用过程（诊断记录/历史 tab 已移除，数据改挂此处）。
    // 后端额外回传 currentTaskId（最近一次跑次归属的根任务）；内联审批记录只展示该任务的跑次，
    // 其余历史全部仍由全屏时间线（「历史评审记录」按钮）呈现。
    //
    // 注意：除了切换 worker / 手动刷新，其它数据刷新由 /status-stream 的 SSE 帧携带 payload 直接驱动，
    // 不再发 GET 轮询。cmApplyCommitteeData 复用同一段分组/渲染逻辑。
    Promise.all([
      api('GET', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers'),
      api('GET', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewer-runs').catch(function () { return { runs: [], decisions: [], currentTaskId: '' }; })
    ]).then(function (res) {
      cmApplyCommitteeData(res[0] || [], res[1] || {});
    }).catch(fail);
  }

  // 把「评审员列表 + 跑次视图」渲染到委员会面板；被 cmLoadReviewers 与 SSE payload 共用。
  function cmApplyCommitteeData(list, runsView) {
    var runs = (runsView && runsView.runs) || [];
    var decisions = (runsView && runsView.decisions) || [];
    var currentTaskId = (runsView && runsView.currentTaskId) || '';
    // 决策按 runId 建索引，便于每条跑次显示其裁决摘要
    var decByRun = {};
    decisions.forEach(function (d) { if (d && d.runId) decByRun[d.runId] = d; });
    // 仅保留「当前最新任务」关联的跑次用于内联展示（无 currentTaskId 时回退展示全部，避免空面板）。
    var curRuns = currentTaskId
      ? runs.filter(function (r) { return (r.rootTaskId || r.taskId) === currentTaskId; })
      : runs;
    var byRev = groupRunsByReviewer(curRuns);
    var byRevAll = groupRunsByReviewer(runs);
    cmRenderReviewers(list, byRev, decByRun, byRevAll, currentTaskId);
  }

  // 把评审跑次按 reviewerId 分组，并按 startedAt 倒序（最新在前）。
  function groupRunsByReviewer(runs) {
    var byRev = {};
    (runs || []).forEach(function (run) {
      var rid = run.reviewerId;
      if (!rid) return;
      (byRev[rid] = byRev[rid] || []).push(run);
    });
    Object.keys(byRev).forEach(function (rid) {
      byRev[rid].sort(function (a, b) { return (b.startedAt || 0) - (a.startedAt || 0); });
    });
    return byRev;
  }

  function cmModelLabel(mc) {
    if (typeof mc === 'string') { try { mc = JSON.parse(mc); } catch (e) { mc = null; } }
    mc = mc || {};
    return (mc.provider || mc.model) ? (esc(mc.provider || '') + (mc.model ? '/' + esc(mc.model) : '')) : '继承执行员工';
  }

  function cmRenderReviewers(list, byRev, decByRun, byRevAll, currentTaskId) {
    byRev = byRev || {};
    byRevAll = byRevAll || byRev;
    decByRun = decByRun || {};
    _rvCache = list;
    var box = $('#rvList');
    if (!box) return;
    if (list.length === 0) {
      box.innerHTML = '<div class="empty small">尚无评审员，点击「+ 添加评审员」创建。评审员与员工逻辑一致，可独立配置模型与工具。</div>';
      return;
    }
    var html = '<ul class="msg-list">';
    list.forEach(function (r) {
      html += '<li class="msg-item" data-rid="' + esc(r.id) + '">';
      html += '<div class="mtop">';
      html += '<span class="mrole ' + (r.enabled ? 'assistant' : 'tool') + '">' + (r.enabled ? '启用' : '停用') + '</span>';
      html += '<span class="mtime">#' + (r.orderNo || 0) + '</span>';
      html += '<span class="mtime">' + esc(r.name) + '</span>';
      html += '</div>';
      html += '<div class="tdesc">' + esc(r.role || r.name) + '</div>';
      // 工作目录已固定 = 绑定员工 workingDir，不再单独展示评审员自己的目录（避免歧义）。
      html += '<div class="mmeta smeta">' + cmModelLabel(r.modelConfig) + '</div>';
      html += '<div class="mmeta">';
      html += '<button class="btn tiny" data-act="edit" data-id="' + esc(r.id) + '">编辑</button> ';
      html += '<button class="btn tiny ghost" data-act="toggle" data-id="' + esc(r.id) + '" data-enabled="' + (r.enabled ? '1' : '0') + '">' + (r.enabled ? '停用' : '启用') + '</button> ';
      html += '<button class="btn tiny ghost" data-act="del" data-id="' + esc(r.id) + '">删除</button>';
      html += '</div>';
      // ── 审批记录：挂到该评审员下，按 runId 点击复用 reviewerRunModal 看完整调用过程 ──
      // 内联只展示「当前最新任务」关联的跑次（byRev）；byRevAll 为全量，用于显示「N 条历史」提示。
      var runsAll = byRevAll[r.id] || [];
      var runs = byRev[r.id] || [];
      html += '<div class="rv-records">';
      if (runsAll.length === 0) {
        html += '<div class="empty tiny">暂无审批记录</div>';
      } else {
        // 头部文案：仅在命中「最新任务」过滤（当前任务跑次数 < 全量）时标注，避免无历史时误导。
        var head = '审批记录（' + runs.length + '）';
        if (currentTaskId && runs.length !== runsAll.length) {
          head = '审批记录 · 最新任务（' + runs.length + '/' + runsAll.length + '）';
        } else if (currentTaskId) {
          head = '审批记录 · 最新任务（' + runs.length + '）';
        }
        html += '<div class="rv-records-head">' + head + '</div>';
        if (runs.length === 0) {
          // 当前任务还没有该评审员的跑次，但历史里存在 → 引导去全屏时间线查看全部。
          html += '<div class="empty tiny">当前任务暂无评审记录（共 ' + runsAll.length + ' 条历史，点「历史评审记录」查看）</div>';
        } else {
          html += '<ul class="rv-run-list">';
          runs.forEach(function (run) {
            var dec = decByRun[run.id] || {};
            var verdict = dec.decision || run.status || '—';
            var vcls = (verdict === 'pass') ? 'assistant' : (verdict === 'fail' || verdict === 'error') ? 'tool' : 'queue';
            var label = (verdict === 'pass') ? '通过' : (verdict === 'fail') ? '不通过' : (verdict === 'error') ? '调用失败' : esc(verdict);
            var when = run.endedAt || run.startedAt || 0;
            html += '<li class="rv-run-item" data-run="' + esc(run.id) + '" title="点击查看本次评审的完整调用过程">';
            html += '<span class="mrole ' + vcls + '">' + label + '</span>';
            if (run.round != null) html += '<span class="mtime">第' + esc(run.round) + '轮</span>';
            if (when) html += '<span class="mtime">' + esc(fmtTime(when)) + '</span>';
            html += '<span class="rv-run-go">查看 ›</span>';
            html += '</li>';
          });
          html += '</ul>';
        }
      }
      html += '</div>';
      html += '</li>';
    });
    html += '</ul>';
    box.innerHTML = html;
    // 恢复手动刷新前的滚动位置（renderCommittee 重写 DOM 时会丢失）
    box.scrollTop = _rvScrollTops['rvList'] || 0;
    // 审批记录点击 → 复用现有节点执行明细弹窗
    box.querySelectorAll('.rv-run-item[data-run]').forEach(function (it) {
      it.addEventListener('click', function (e) {
        e.stopPropagation();
        openReviewerRunModal(it.getAttribute('data-run'));
      });
    });
  }

  function cmField(id, label, val, type) {
    return '<div class="form-group"><label>' + esc(label) + '</label><input id="' + id + '" class="input" type="' + (type || 'text') + '" value="' + esc(val || '') + '"></div>';
  }

  // ---------------------------------------------------------- 评审员弹窗（添加 / 编辑共用，左侧分类导航 + 右侧表单，复用 .wm-* 词汇）
  // 拉取全局默认模型配置（评审员新建时预填 provider/model/baseUrl/apiKey 掩码值）
  function fetchGlobalDefaultModel() {
    return api('GET', '/api/ai/config/model').then(function (m) {
      return (m && typeof m === 'object') ? m : (S.model || {});
    }).catch(function () { return S.model || {}; });
  }

  // rev 有值 = 编辑模式（预填 + PUT），否则 = 添加模式（创建 + POST）
  // defaultMc: 新建模式下从全局默认配置复制的模型参数（含 apiKey 掩码值；保存时掩码不发送）
  function cmOpenReviewerModal(rev, defaultMc) {
    if (!_committeeWorkerId) return;
    _rvEditing = rev || null;
    // 保存原始 modelConfig 深拷贝（编辑模式保存时以此为基座，避免后端整字段覆盖丢失 apiKey 等字段）
    _rvOriginalMc = (rev && rev.modelConfig)
      ? (typeof rev.modelConfig === 'string' ? safeJson(rev.modelConfig) : rev.modelConfig)
      : null;
    _rvOpenIn = 'modal';
    var modal = $('#modalReviewerAdd'); if (!modal) return;
    var body = $('#rvmBody'); if (!body) return;
    body.innerHTML = '';
    // 宽弹窗走 sidebar 布局（参照 modalWorker）
    body.appendChild(_rvBuildEditorBody(rev, 'rvm', 'sidebar', defaultMc));
    // 给 rvmBody 加上 wm-two-col，让 sidebar + form 横排
    body.classList.add('wm-two-col');
    modal.hidden = false;
    // 标题 / 保存按钮文案随模式切换
    var titleEl = $('#rvmTitle'); if (titleEl) titleEl.textContent = rev ? '编辑评审员' : '添加评审员';
    var saveBtn = $('#rvmSave'); if (saveBtn) saveBtn.textContent = rev ? '保存' : '创建';
    // 保存 / 关闭 事件
    var close = function () { cmCloseReviewerModal(); };
    var save = function () { cmSaveReviewerModal(); };
    $('#rvmHeadClose').onclick = close;
    $('#rvmCancel').onclick = close;
    $('#rvmSave').onclick = save;
    // 初始化 cap-edit 并用 rvm 前缀渲染（编辑模式预填 rev.toolConfig）
    initReviewerCapEdit(rev && rev.toolConfig, 'rvm');
    if (_rvCapEdit) {
      var t = document.getElementById('rvm_tools_enabled'); if (t) t.checked = _rvCapEdit.tools.enabled;
      var sk = document.getElementById('rvm_skills_enabled'); if (sk) sk.checked = _rvCapEdit.skills.enabled;
      var mp = document.getElementById('rvm_mcp_enabled'); if (mp) mp.checked = _rvCapEdit.mcp.enabled;
    }
    // 左侧分类导航点击（限定在 rvmBody 范围内）
    var sidebar = body.querySelector('.rv-sidebar');
    if (sidebar) {
      sidebar.querySelectorAll('.wm-cat-item').forEach(function (it) {
        it.addEventListener('click', function () { switchReviewerCat(body, it.getAttribute('data-cat')); });
      });
    }
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = document.getElementById('rvm_' + key + '_enabled');
      if (cb) cb.addEventListener('change', function () { setReviewerCapMaster(key, this.checked, 'rvm'); });
    });
    // 关闭兜底：scrim / data-close / Esc 都走 cmCloseReviewerModal 统一清理
    modal._rvmClose = function (e) {
      if (e && e.target && (e.target === modal || (e.target.hasAttribute && e.target.hasAttribute('data-close')))) {
        cmCloseReviewerModal();
      }
    };
    modal.addEventListener('click', modal._rvmClose);
    // Esc：用 capture phase + stopImmediatePropagation 抢在 bindModals 全局 handler（直接 hidden=true，不清 class）之前
    modal._rvmEsc = function (e) {
      if (e.key === 'Escape' && !modal.hidden) {
        e.stopImmediatePropagation();
        cmCloseReviewerModal();
      }
    };
    document.addEventListener('keydown', modal._rvmEsc, true);
    setTimeout(function () { var n = $('#rvmName'); if (n) n.focus(); }, 30);
  }

  function cmCloseReviewerModal() {
    var modal = $('#modalReviewerAdd');
    if (modal) {
      modal.hidden = true;
      if (modal._rvmClose) modal.removeEventListener('click', modal._rvmClose);
      if (modal._rvmEsc) document.removeEventListener('keydown', modal._rvmEsc, true);
    }
    var body = $('#rvmBody'); if (body) { body.innerHTML = ''; body.classList.remove('wm-two-col'); }
    _rvEditing = null;
    _rvOriginalMc = null;
    _rvOpenIn = null;
    // 关闭弹窗后由用户手动刷新面板，不再自动轮询
  }

  // 共用编辑器构造：rev=null 表示新建（不读 review 字段）；prefix 决定 ID 前缀（rv=内联编辑 / rvm=添加弹窗）
  // layout='tabs'（默认）：顶部横向子导航（窄容器，例如 dock 内嵌编辑）
  // layout='sidebar'：左侧分类导航 + 右侧表单（参考 modalWorker，宽容器专用）
  function _rvBuildEditorBody(rev, prefix, layout, defaultMc) {
    layout = layout || 'tabs';
    var isRvm = prefix === 'rvm';
    var isSidebar = layout === 'sidebar';
    var frag = document.createDocumentFragment();
    if (isSidebar) {
      // 左：sidebar（参照 modalWorker 的 .wm-cats）
      var sidebar = document.createElement('nav');
      sidebar.className = 'wm-cats rv-sidebar';
      sidebar.setAttribute('id', prefix + 'Sidebar');
      sidebar.innerHTML =
        '<div class="wm-cats-title">配置分类</div>' +
        '<div class="wm-cat-list">' +
          '<div class="wm-cat-item active" data-cat="basic">基本信息</div>' +
          '<div class="wm-cat-item" data-cat="model">模型配置</div>' +
          '<div class="wm-cat-item" data-cat="params">运行参数</div>' +
          '<div class="wm-cat-item" data-cat="cap">能力</div>' +
        '</div>';
      frag.appendChild(sidebar);
    } else {
      // 顶部：横向子导航（保持旧行为）
      var nav = document.createElement('nav');
      nav.className = 'cap-sub-nav';
      nav.innerHTML =
        '<div class="cap-sub-item active" data-sub="basic">基本信息</div>' +
        '<div class="cap-sub-item" data-sub="model">模型配置</div>' +
        '<div class="cap-sub-item" data-sub="params">运行参数</div>' +
        '<div class="cap-sub-item" data-sub="cap">能力</div>';
      frag.appendChild(nav);
    }
    var body = document.createElement('div');
    body.className = isSidebar ? 'wm-form rv-form' : 'cap-sub-body';
    // 基本信息
    var basic = document.createElement('div');
    basic.className = isSidebar ? 'wm-pane active' : 'cap-sub-pane active';
    basic.setAttribute('data-panel', 'basic');
    basic.innerHTML =
      cmField(prefix + 'Name', '名称 *', rev && rev.name) +
      cmField(prefix + 'Role', '角色', rev && rev.role) +
      '<div class="form-group"><label>系统提示词</label><textarea id="' + prefix + 'Prompt" rows="4" class="input">' + esc(rev && rev.systemPrompt || '') + '</textarea></div>' +
      cmField(prefix + 'WorkDir', '工作目录', rev && rev.workingDir);
    body.appendChild(basic);
    // 模型配置：编辑模式读 rev.modelConfig；新建模式从 defaultMc（全局默认）复制。
    // apiKey 从 mc（全局默认或评审员自身配置）预填掩码值，让用户看到"已配置"状态；
    // 保存时若值为掩码（含 *）则视为未修改、不发送（后端 Merge 继承原值或默认 key）。
    var mc;
    if (rev) {
      mc = typeof rev.modelConfig === 'string' ? safeJson(rev.modelConfig) : (rev.modelConfig || {});
    } else {
      mc = (defaultMc && typeof defaultMc === 'object') ? defaultMc : {};
    }
    mc = mc || {};
    var apiKeyVal = (mc.apiKey && typeof mc.apiKey === 'string') ? mc.apiKey : '';
    var model = document.createElement('div');
    model.className = isSidebar ? 'wm-pane' : 'cap-sub-pane';
    model.setAttribute('data-panel', 'model');
    model.innerHTML =
      cmField(prefix + 'Provider', 'Provider', mc.provider) +
      cmField(prefix + 'Model', '模型', mc.model) +
      cmField(prefix + 'BaseUrl', 'Base URL', mc.baseUrl) +
      cmField(prefix + 'ApiKey', 'API Key', apiKeyVal, 'password');
    body.appendChild(model);
    // 运行参数
    var params = document.createElement('div');
    params.className = isSidebar ? 'wm-pane' : 'cap-sub-pane';
    params.setAttribute('data-panel', 'params');
    var initialOrder = rev && rev.orderNo != null ? rev.orderNo : 0;
    var initialEnabled = rev ? !!rev.enabled : true;
    // 超时参数：界面统一以「秒」为单位（后端按毫秒存储，保存时 ×1000、读取时 ÷1000）。
    // 此前评审员编辑界面根本没有这三个字段，模型端点慢/偶发 404 时报错却让用户去调
    // 一个无从下手的 timeoutMs——评审失败还会被误当「评审未通过」回写员工。
    var toSec = function (ms) { return (typeof ms === 'number' && ms > 0) ? Math.round(ms / 1000) : ''; };
    params.innerHTML =
      '<div class="form-group"><label>排序（越小越靠前）</label><input id="' + prefix + 'Order" class="input" type="number" value="' + initialOrder + '"></div>' +
      '<div class="form-group"><label>最大评审次数（0=默认3）</label><input id="' + prefix + 'MaxRev" class="input" type="number" min="0" max="20" value="' + (rev && rev.maxRevisions != null ? rev.maxRevisions : 3) + '" placeholder="0 表示使用默认 3 次"></div>' +
      '<div class="form-group"><label class="row"><input id="' + prefix + 'Enabled" type="checkbox" ' + (initialEnabled ? 'checked' : '') + '><span>启用该评审员</span></label></div>' +
      '<div class="form-group"><label>超时（秒）</label><input id="' + prefix + 'Timeout" class="input" type="number" min="1" step="1" value="' + toSec(mc.timeoutMs) + '" placeholder="留空继承全局默认"></div>' +
      '<div class="form-group"><label>连接超时（秒）</label><input id="' + prefix + 'Conn" class="input" type="number" min="1" step="1" value="' + toSec(mc.connectTimeoutMs) + '" placeholder="留空继承全局默认"></div>' +
      '<div class="form-group"><label>失败重试次数</label><input id="' + prefix + 'Retries" class="input" type="number" min="0" max="5" step="1" value="' + (mc.maxRetries != null ? mc.maxRetries : '') + '" placeholder="留空继承全局默认"></div>' +
      '<div class="form-group"><div class="worker-form-hint">模型端点响应慢或偶发超时可适当调大「超时（秒）」；留空则继承全局默认模型配置。</div></div>';
    body.appendChild(params);
    // 能力
    var cap = document.createElement('div');
    cap.className = isSidebar ? 'wm-pane' : 'cap-sub-pane';
    cap.setAttribute('data-panel', 'cap');
    cap.innerHTML =
      '<div class="form-group"><label class="row"><input type="checkbox" id="' + prefix + '_tools_enabled"><span>启用工具能力</span></label></div>' +
      '<div class="form-group"><label>可用工具（取消勾选可单独停用）</label>' +
        '<div class="cap-tools-bar">' +
          '<input type="text" class="cap-tools-search" placeholder="搜索工具…">' +
          '<button type="button" class="cap-tools-expand-all">全部展开</button>' +
        '</div>' +
        '<div id="' + prefix + 'ToolsList" class="cap-list" data-tools-list="1"></div>' +
      '</div>' +
      '<div class="form-group"><label class="row"><input type="checkbox" id="' + prefix + '_skills_enabled"><span>启用技能能力</span></label></div>' +
      '<div class="form-group"><label>可用技能（取消勾选可单独停用）</label><div id="' + prefix + 'SkillsList" class="cap-list"></div></div>' +
      '<div class="form-group"><label class="row"><input type="checkbox" id="' + prefix + '_mcp_enabled"><span>启用 MCP 能力</span></label></div>' +
      '<div class="form-group"><label>已注册 MCP（取消勾选可单独停用）</label><div id="' + prefix + 'McpList" class="cap-list"></div></div>';
    body.appendChild(cap);
    frag.appendChild(body);
    return frag;
  }

  /** 评审员编辑器左侧分类导航切换（在传入 root 范围内查找 .wm-cat-item / .wm-pane）。 */
  function switchReviewerCat(root, cat) {
    var r = root || document;
    $$('.wm-cat-item', r).forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-cat') === cat);
    });
    $$('.wm-pane', r).forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-panel') === cat);
    });
  }
  window.switchReviewerCat = switchReviewerCat;

  // 评审员弹窗保存：编辑模式（_rvEditing 有值）走 PUT，添加模式走 POST；读 rvm* 表单。
  // 编辑模式以评审员原始 modelConfig 为基座（后端是整字段覆盖非 Merge），只叠加表单中用户实际修改的字段；
  // apiKey 未改动（仍为掩码含 *）则保留原值，避免后端覆盖导致真 key 丢失。
  function cmSaveReviewerModal() {
    var studio = _committeeWorkerId;
    if (!studio) return;
    var name = $('#rvmName').value.trim();
    if (!name) { toast('评审员名称不能为空', 'err'); return; }
    // 编辑模式：从原始 modelConfig 深拷贝起步（后端直接覆盖，不是 Merge）；
    // 新建模式：从零构建（后续 POST 创建时后端会做 Merge 继承默认 key）。
    var mc = _rvOriginalMc
      ? JSON.parse(JSON.stringify(_rvOriginalMc))
      : {};
    var p = $('#rvmProvider').value.trim(), m = $('#rvmModel').value.trim(), b = $('#rvmBaseUrl').value.trim(), k = $('#rvmApiKey').value.trim();
    if (p) mc.provider = p;
    if (m) mc.model = m;
    if (b) mc.baseUrl = b;
    // apiKey 处理：
    //   - 含 * → 掩码值（预填未改），编辑模式保留 _rvOriginalMc.apiKey，新建模式不设（后端继承）
    //   - 不含 * 且非空 → 用户手动输入了新 key，显式覆盖
    //   - 空串 → 用户清空了字段，显式置空（后端按空串="未指定"处理）
    if (k && k.indexOf('*') < 0) {
      mc.apiKey = k; mc.apiKeySet = true;
    } else if (!k && _rvOriginalMc) {
      // 用户手动清空（删光 password 字段内容）：显式删除 apiKey 让后端回退默认
      delete mc.apiKey; mc.apiKeySet = false;
    }
    // else: 掩码值未改 → mc 已包含 _rvOriginalMc 的原 apiKey（深拷贝保留），无需操作
    // 超时参数：表单以「秒」为单位，落库统一毫秒。留空 = 不写入（后端继承全局默认）；
    // 显式清空（用户删光）则置 0，让 Merge 的 pickPositive 跳过、回退全局默认。
    var secToMs = function (sel, key) {
      var el = $(sel); if (!el) return;
      var raw = (el.value || '').trim();
      if (raw === '') { delete mc[key]; return; }
      var s = parseInt(raw, 10);
      if (isFinite(s) && s > 0) mc[key] = s * 1000;
    };
    secToMs('#rvmTimeout', 'timeoutMs');
    secToMs('#rvmConn', 'connectTimeoutMs');
    var rEl = $('#rvmRetries');
    if (rEl) {
      var rr = (rEl.value || '').trim();
      if (rr === '') delete mc.maxRetries;
      else { var rn = parseInt(rr, 10); if (isFinite(rn) && rn >= 0) mc.maxRetries = rn; }
    }
    var body = {
      name: name,
      role: $('#rvmRole').value.trim(),
      systemPrompt: $('#rvmPrompt').value,
      modelConfig: JSON.stringify(mc),
      toolConfig: reviewerCapToCfg(),
      workingDir: $('#rvmWorkDir').value.trim(),
      orderNo: parseInt($('#rvmOrder').value, 10) || 0,
      maxRevisions: parseInt($('#rvmMaxRev').value, 10) || 0,
      enabled: $('#rvmEnabled').checked
    };
    var req;
    if (_rvEditing) req = api('PUT', API_WORKER + '/' + encodeURIComponent(studio) + '/reviewers/' + encodeURIComponent(_rvEditing.id), body);
    else req = api('POST', API_WORKER + '/' + encodeURIComponent(studio) + '/reviewers', body);
    req.then(function () {
      toast(_rvEditing ? '评审员已更新' : '评审员已添加', 'ok');
      cmCloseReviewerModal();
      // 保存成功后服务端会下发 reviewers 事件并携带 payload 刷新面板，不再主动 GET。
    }).catch(function (e) { toast((e && e.message) || '保存失败', 'err'); });
  }

  function cmDeleteReviewer(id) {
    if (!_committeeWorkerId) return;
    if (!confirm('确定删除该评审员？其评审记录将一并删除。')) return;
    api('DELETE', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/reviewers/' + encodeURIComponent(id))
      .then(function () { toast('评审员已删除', 'ok'); cmLoadReviewers(); })
      .catch(fail);
  }

  function cmToggleReviewer(id, enabled) {
    if (!_committeeWorkerId) return;
    api('POST', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/reviewers/' + encodeURIComponent(id) + '/toggle', { enabled: !enabled })
      .then(function () { cmLoadReviewers(); })
      .catch(fail);
  }

  // 评审员能力编辑态（独立变量，避免与员工表单 S_capEdit 的 ID/状态冲突）
  var _rvCapEdit = null;
  // scope = 'rv' (inline 编辑，ID: rvToolsList / rv_tools_enabled …) | 'rvm' (添加弹窗，ID: rvmToolsList / rvm_tools_enabled …)
  function initReviewerCapEdit(toolConfig, scope) {
    var ov = (toolConfig && typeof toolConfig === 'string') ? safeJson(toolConfig) : (toolConfig || {});
    var wd = S.workerDefaults || normalizeWorkerDefaults();
    _rvCapEdit = {
      tools: capFromCfg(ov, 'tools', wd.tools),
      skills: capFromCfg(ov, 'skills', wd.skills),
      mcp: capFromCfg(ov, 'mcp', wd.mcp),
      __scope: scope || 'rv'
    };
    ensureCapCatalogs().then(function () { renderReviewerCapLists(_rvCapEdit.__scope); }).catch(function () { renderReviewerCapLists(_rvCapEdit.__scope); });
  }
  function _rvCapListId(scope, key) { return scope + key.charAt(0).toUpperCase() + key.slice(1) + 'List'; }
  function renderReviewerCapLists(scope) {
    if (!_rvCapEdit) return;
    var s = scope || _rvCapEdit.__scope || 'rv';
    renderCapList(_rvCapListId(s, 'tools'), 'tools', S.catTools || [], _rvCapEdit.tools);
    renderCapList(_rvCapListId(s, 'skills'), 'skills', S.catSkills || [], _rvCapEdit.skills);
    renderCapList(_rvCapListId(s, 'mcp'), 'mcp', S.catMcp || [], _rvCapEdit.mcp);
  }
  function setReviewerCapMaster(key, on, scope) {
    if (!_rvCapEdit) return;
    _rvCapEdit[key].enabled = on;
    var s = scope || _rvCapEdit.__scope || 'rv';
    var catalog = (key === 'tools') ? (S.catTools || []) : (key === 'skills') ? (S.catSkills || []) : (S.catMcp || []);
    renderCapList(_rvCapListId(s, key), key, catalog, _rvCapEdit[key]);
  }
  function reviewerCapToCfg() {
    var s = _rvCapEdit || {
      tools: { enabled: true, disabled: {} }, skills: { enabled: true, disabled: {} }, mcp: { enabled: true, disabled: {} }
    };
    return JSON.stringify({
      tools: capToSelectedCfg(s.tools, S.catTools),
      skills: capToSelectedCfg(s.skills, S.catSkills),
      mcp: capToSelectedCfg(s.mcp, S.catMcp)
    });
  }

  // ---------------------------------------------------------- 评审员节点明细弹窗（委员卡片「审批记录」点击触发）
  // 复用 worker 的 rt-/tl- 样式：模型构建参数卡 + 评审对话流时间线 + 最终决策卡。
  function rrRoleLabel(role) {
    switch (role) {
      case 'system': return '人设';
      case 'user': return '提交';
      case 'request': return '提交数据来源';
      case 'assistant': return '评审输出';
      case 'tool': return '工具结果';
      default: return role || '?';
    }
  }

  function openReviewerRunModal(runId) {
    if (!_committeeWorkerId) { toast('请先选择员工', 'warn'); return; }
    var title = $('#rrTitle');
    if (title) title.textContent = '评审员节点明细 · ' + (runId.length > 12 ? runId.slice(0, 12) + '…' : runId);
    var body = $('#rrBody');
    if (body) body.innerHTML = '<div class="rt-loading">加载评审明细…</div>';
    $('#reviewerRunModal').classList.add('active');
    api('GET', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/reviewer-runs/' + encodeURIComponent(runId))
      .then(function (d) { renderReviewerRunDetail(d || {}); })
      .catch(function (e) {
        var b = $('#rrBody');
        if (!b) return;
        // 404：跑次已不存在（可能清空评审历史 / 删评审员级联清理 / 跨会话遗留）。
        // 直接把面板里这条 stale 行摘掉，避免重复点击再次 404；同时刷新整列计数与决策状态。
        if (e && e.status === 404) {
          var stale = document.querySelector('.rv-run-item[data-run="' + runId + '"]');
          if (stale) {
            var ul = stale.parentElement;
            stale.remove();
            if (ul && ul.children.length === 0) {
              var headEl = ul.previousElementSibling;
              ul.remove();
              if (headEl && headEl.classList && headEl.classList.contains('rv-records-head')) headEl.remove();
              var holder = ul && ul.parentElement;
              if (holder) holder.innerHTML = '<div class="empty tiny">暂无审批记录</div>';
            }
          }
          toast('该评审跑次已被清理，已从审批记录移除', 'warn');
          b.innerHTML = '<div class="rt-empty">评审跑次不存在（可能已被清空或属于历史会话）。已从审批记录列表移除。</div>';
          loadCommittee().catch(function () {});
          return;
        }
        b.innerHTML = '<div class="rt-empty">加载失败：' + esc(e && e.message ? e.message : e) + '</div>';
      });
  }

  // 渲染单跑次明细：模型构建参数（脱敏）+ 评审对话流 + 最终决策。全部复用 rt-* 样式体系。
  function renderReviewerRunDetail(data) {
    var box = $('#rrBody');
    if (!box) return;
    if (!data || !data.run) { box.innerHTML = '<div class="rt-empty">无明细数据</div>'; return; }
    var run = data.run || {}, rev = data.reviewer || {}, msgs = data.messages || [], dec = data.decision || {}, task = data.task || {};
    var mc = run.modelConfig || {};
    var html = '';

    // —— 评审员 + 状态头 ——
    html += '<div class="rt-section">';
    html += '<div class="rt-section-head"><span class="rt-section-title">评审员 ' + esc(rev.name || run.reviewerId) + '</span>';
    html += '<span class="rt-section-sub">' + esc(rev.role || '') + ' · 第' + (run.round || 1) + '轮 · ' + esc(run.status || '') + '</span></div>';
    html += '<div class="rt-section-store">存放位置：DB 表 <code>reviewer_runs</code> / <code>reviewer_messages</code> / <code>reviewer_decisions</code>（独立存储，不混入员工对话）</div>';

    // —— 评审对象：被评审的任务/消息 ——
    html += '<div class="rt-sub">评审对象</div>';
    html += '<div class="rt-cfg">';
    html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">来源</span><span class="rt-cfg-v">' + esc(task.source === 'reviewer' ? '评审反馈' : (task.sourceName || '用户提交')) + '</span></span>';
    html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">模式</span><span class="rt-cfg-v">' + esc(task.mode || 'agent') + '</span></span>';
    html += '</div>';
    if (task.userText) {
      html += '<div class="rt-returned task-text">' + esc(task.userText) + '</div>';
    } else {
      html += '<div class="rt-empty tiny">未找到关联任务内容</div>';
    }

    // —— 模型构建参数卡 ——
    html += '<div class="rt-sub">模型构建参数</div>';
    // 请求端点 URL：每次提交给大模型的实际地址（<baseUrl>/chat/completions），「url」维度。
    if (run.requestUrl) {
      html += '<div class="rt-cfg">' +
        '<span class="rt-cfg-kv"><span class="rt-cfg-k">请求端点 URL</span>' +
        '<span class="rt-cfg-v mono">' + esc(run.requestUrl) + '</span></span>' +
        '<button type="button" class="rt-cfg-btn" data-act="tr-open" title="复用本跑次记录的请求体 + 可改参数 + 重提交到服务端">' + CARET_SVG + ' 测试本次请求</button>' +
        '</div>';
    }
    var cfgKeys = ['provider', 'model', 'baseUrl', 'temperature', 'maxTokens', 'thinking', 'reasoningEffort', 'imageUrlEnabled', 'timeoutMs', 'connectTimeoutMs', 'maxRetries'];
    html += '<div class="rt-cfg">';
    cfgKeys.forEach(function (k) {
      if (mc[k] === undefined || mc[k] === null || mc[k] === '') return;
      // 超时类字段落库是毫秒，展示统一换算成「秒」并标注单位（与配置界面口径一致）
      var showK = k, showV = String(mc[k]);
      if (k === 'timeoutMs' || k === 'connectTimeoutMs') {
        showK = (k === 'timeoutMs' ? '超时' : '连接超时') + '（秒）';
        showV = (typeof mc[k] === 'number' && mc[k] > 0) ? String(Math.round(mc[k] / 1000)) : showV;
      } else if (k === 'maxRetries') {
        showK = '失败重试次数';
      }
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">' + esc(showK) + '</span><span class="rt-cfg-v">' + esc(showV) + '</span></span>';
    });
    if (mc.apiKeySet) html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">apiKey</span><span class="rt-cfg-v">已配置（已脱敏）</span></span>';
    html += '</div>';

    // —— token 用量 ——
    var tu = run.tokenUsage || {};
    if (tu.promptTokens || tu.completionTokens || tu.totalTokens) {
      html += '<div class="rt-sub sub2">Token 用量</div><div class="rt-cfg">';
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">prompt</span><span class="rt-cfg-v">' + (tu.promptTokens || 0) + '</span></span>';
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">completion</span><span class="rt-cfg-v">' + (tu.completionTokens || 0) + '</span></span>';
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">total</span><span class="rt-cfg-v">' + (tu.totalTokens || 0) + '</span></span></div>';
    }

    // —— 下发的工具规格 ——
    var specs = [];
    try { specs = JSON.parse(run.toolSpecs || '[]'); } catch (e) {}
    if (specs.length) {
      html += '<div class="rt-sub sub2">下发的工具规格 (' + specs.length + ')</div><div class="rt-toolcalls">';
      specs.forEach(function (t) {
        html += '<div class="rt-toolcall"><span class="rt-tc-name">' + esc(t.name || '(匿名)') + '</span>' + (t.description ? '<div class="rt-tc-args">' + esc(t.description) + '</div>' : '') + '</div>';
      });
      html += '</div>';
    }
    html += '</div>'; // end 模型 section

    // —— 评审对话流时间线 ——
    html += '<div class="rt-section"><div class="rt-section-head"><span class="rt-section-title">评审对话流</span><span class="rt-section-sub">' + msgs.length + ' 条</span></div>';
    html += '<div class="round-trace-list">';
    if (!msgs.length) {
      html += '<div class="rt-empty">该跑次无独立对话记录</div>';
    } else {
      msgs.forEach(function (m, i) {
        html += '<div class="rt-card' + (i === msgs.length - 1 ? '' : ' collapsed') + '">';
        html += '<div class="rt-card-head"><span class="rt-round-no">#' + (m.seq || (i + 1)) + ' · ' + esc(rrRoleLabel(m.role)) + '</span>';
        html += '<span class="rt-round-meta"><span class="rt-chip">' + esc(m.role) + '</span></span></div>';
        html += '<div class="rt-card-body">';
        if (m.reasoning) html += '<div class="rt-sub sub2">推理</div><div class="rt-returned reasoning">' + esc(m.reasoning) + '</div>';
        var rawContent = m.content || '';
        var parsedAsJson = tryParseJsonText(rawContent) !== null;
        var bodyHtml = parsedAsJson ? renderJsonViewer(rawContent) : esc(rawContent);
        var contentCls = 'rt-returned' + (m.role === 'request' ? ' mono' : '') + (parsedAsJson ? ' jv-wrap' : '');
        html += '<div class="rt-sub sub2">内容</div><div class="' + contentCls + '">' + bodyHtml + '</div>';
        var tcs = [];
        try { tcs = JSON.parse(m.toolCalls || '[]'); } catch (e) {}
        if (tcs.length) {
          html += '<div class="rt-sub sub2">工具调用 (' + tcs.length + ')</div><div class="rt-toolcalls">';
          tcs.forEach(function (tc) {
            html += '<div class="rt-toolcall"><span class="rt-tc-name">' + esc(tc.name || '(匿名)') + '</span><div class="rt-tc-args">' + (tc.arguments ? esc(tc.arguments) : '') + '</div></div>';
          });
          html += '</div>';
        }
        html += '</div></div>';
      });
    }
    html += '</div></div>'; // end 对话流 section

    // —— 最终决策卡 ——
    html += '<div class="rt-section"><div class="rt-section-head"><span class="rt-section-title">最终决策</span></div>';
    if (dec && dec.decision) {
      html += '<div class="rt-card"><div class="rt-card-head"><span class="rt-round-no">';
      html += '<span class="mrole ' + cmVerdictClass(dec.decision) + '">' + esc(cmVerdictLabel(dec.decision)) + '</span> 评分 ' + (dec.score || 0) + '</span>';
      html += '<span class="rt-round-meta"><span class="rt-chip">' + esc(fmtTime(dec.createdAt)) + '</span></span></div>';
      html += '<div class="rt-card-body" style="display:block">';
      if (dec.comments) html += '<div class="rt-sub sub2">评审意见</div><div class="rt-returned">' + esc(dec.comments) + '</div>';
      var ev = dec.evidence || [];
      if (ev.length) {
        html += '<div class="rt-sub sub2">证据 (' + ev.length + ')</div><div class="rt-toolcalls">';
        ev.forEach(function (e) {
          html += '<div class="rt-toolcall"><span class="rt-tc-name">' + esc(e.file || '-') + (e.line ? ' :' + esc(String(e.line)) : '') + '</span>' + (e.issue ? '<div class="rt-tc-args">' + esc(e.issue) + '</div>' : '') + '</div>';
        });
        html += '</div>';
      }
      html += '</div></div>';
    } else {
      html += '<div class="rt-empty">无决策记录</div>';
    }
    html += '</div>'; // end 决策 section

    box.innerHTML = html;
    // 卡片展开/收起
    box.querySelectorAll('.rt-card-head').forEach(function (h) {
      h.addEventListener('click', function () { h.parentElement.classList.toggle('collapsed'); });
    });
    // JSON 视图：▸/▾ 折叠切换 + 「复制」按钮（与测试弹窗共用 bindJsonViewer）
    bindJsonViewer(box);
    // 「▶ 测试本次请求」按钮：打开 testRunModal，预填本跑次请求体 + 模型参数
    box.querySelectorAll('[data-act="tr-open"]').forEach(function (btn) {
      btn.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        openTestRunModal(data);
      });
    });
  }

  function initReviewerRunModal() {
    function close() { $('#reviewerRunModal').classList.remove('active'); }
    var c = $('#rrClose'); if (c) c.addEventListener('click', close);
    var m = $('#reviewerRunModal');
    if (m) m.addEventListener('click', function (e) { if (e.target.id === 'reviewerRunModal') close(); });
    document.addEventListener('keydown', function (e) {
      if (!m || !m.classList.contains('active')) return;
      // 测试弹窗叠在本弹窗之上时，Esc 只关测试弹窗
      var tr = $('#testRunModal');
      if (tr && tr.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); close(); }
    });
  }

  // ========================================================== 测试评审请求（#testRunModal）
  // 场景：评审跑次里存了当时真正发给大模型的请求体（role=request 那条消息）。这里把它原样
  // 摊开成可编辑的 pretty JSON，改完参数直接按原端点重发，响应同样以折叠 JSON 呈现。
  // 请求由浏览器直接发出（不经过 mowen 后端），因此不涉及服务端 SSRF；失败时给出 CORS 提示。

  // 强制展开某个容器内的所有 .jv-toggle（错误态：让结构一次可见，省去逐层点击）
  function trExpandAllJson(root) {
    if (!root) return;
    root.querySelectorAll('.jv-toggle').forEach(function (a) {
      a.classList.add('jv-open');
      var caret = a.querySelector('.jv-caret');
      if (caret) caret.textContent = '▾';
      var body = a.nextElementSibling;
      if (body && body.classList && body.classList.contains('jv-children')) {
        body.style.display = '';
      }
    });
  }

  // 绑定某个容器内所有 JSON 视图节点的交互（▸/▾ 折叠 + 复制），可重复调用。
  function bindJsonViewer(root) {
    if (!root) return;
    root.querySelectorAll('.jv-toggle').forEach(function (a) {
      if (a.getAttribute('data-jv-bound') === '1') return;
      a.setAttribute('data-jv-bound', '1');
      a.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        a.classList.toggle('jv-open');
        var caret = a.querySelector('.jv-caret');
        if (caret) caret.textContent = a.classList.contains('jv-open') ? '▾' : '▸';
        var body = a.nextElementSibling;
        if (body && body.classList && body.classList.contains('jv-children')) {
          body.style.display = a.classList.contains('jv-open') ? '' : 'none';
        }
      });
    });
    root.querySelectorAll('.jv-copy').forEach(function (b) {
      if (b.getAttribute('data-jv-bound') === '1') return;
      b.setAttribute('data-jv-bound', '1');
      b.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        // 复用全局 copyTextWithHint（navigator.clipboard + execCommand 降级 + 气泡提示）
        copyTextWithHint(b.getAttribute('data-text') || '', b);
      });
    });
  }

  var _trOriginalBody = '';  // 本次跑次重建出的完整请求体（pretty JSON），供「恢复原始」使用
  var _trSending = false;    // 发送中闸门，避免连点

  // 取跑次里最后一次真正下发给大模型的 messages（role === 'request'）。
  // 注意：库里只存了请求体的 messages 部分（cr.ToJSON().Arr("messages").JSON()），
  // 不含 model / tools / temperature。重发前必须按跑次配置把这些补齐，否则端点会报缺参。
  function trRequestBodyOf(data) {
    var msgs = (data && data.messages) || [];
    var last = '';
    for (var i = 0; i < msgs.length; i++) {
      if (msgs[i].role === 'request' && msgs[i].content) last = msgs[i].content;
    }
    return last;
  }

  // 依据跑次记录重建「完整请求体」，字段顺序与后端 ChatRequest.ToJSON 保持一致：
  // model → messages → tools/tool_choice → temperature → max_tokens → stream。
  function trBuildFullBody(data) {
    var run = (data && data.run) || {};
    var mc = run.modelConfig || {};
    var raw = trRequestBodyOf(data);
    var parsed = tryParseJsonText(raw);
    if (parsed === null) return trPretty(raw);   // 解析不了就原样摊开，交由用户自行修
    var messages = Array.isArray(parsed) ? parsed : [parsed];
    var body = { model: mc.model || '', messages: messages };
    var tools = null;
    try { tools = JSON.parse(run.toolSpecs || '[]'); } catch (e) { tools = null; }
    if (Array.isArray(tools) && tools.length) { body.tools = tools; body.tool_choice = 'auto'; }
    if (mc.temperature !== undefined && mc.temperature !== null && mc.temperature !== '') {
      var t = Number(mc.temperature);
      if (!isNaN(t)) body.temperature = t;
    }
    var mt = Number(mc.maxTokens);
    if (!isNaN(mt) && mt > 0) body.max_tokens = mt;
    body.stream = false;
    return trPretty(JSON.stringify(body));
  }

  // 能解析就 pretty 输出（2 空格缩进），否则原样返回
  function trPretty(text) {
    var p = tryParseJsonText(text);
    if (p === null) return text || '';
    try { return JSON.stringify(p, null, 2); } catch (e) { return text || ''; }
  }

  function trSetMeta(sel, text, cls) {
    var el = $(sel); if (!el) return;
    el.className = 'tr-meta' + (cls ? ' ' + cls : '');
    el.textContent = text;
  }

  function trByteLen(s) {
    try { return new Blob([s]).size; } catch (e) { return (s || '').length; }
  }

  // apiKey 脱敏：只留前 3 + 后 4 位（与后端 MaskModelConfigJSON 的脱敏口径一致）
  function trMaskKey(k) {
    var bare = String(k || '').trim().replace(/^bearer\s+/i, '').trim();
    if (!bare) return '';
    if (bare.length <= 8) return '****';
    return bare.slice(0, 3) + '****' + bare.slice(-4);
  }

  // 渲染「实际请求头」预览。apiKey 走 HTTP header（与后端 openai_compat 一致），
  // 不在 JSON body 里 —— 这里显式摆出来，避免用户以为填了没提交。
  function trHeadersText() {
    var url = (($('#trUrl') || {}).value || '').trim();
    var key = (($('#trApiKey') || {}).value || '').trim();
    var path = '(未填写)';
    try { var u = new URL(url); path = u.pathname + (u.search || ''); } catch (e) { path = url || '(未填写)'; }
    var lines = [
      'POST ' + path,
      'Content-Type: application/json',
      key ? ('Authorization: Bearer ' + trMaskKey(key)) : 'Authorization: （未填写，不发送）',
    ];
    return lines;
  }

