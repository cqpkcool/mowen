  // ============================================================ 维护：角色预设（列表 / AI 新建 / 编辑 三步）
  //
  // 为什么从 13-capability-selftest.js 拆出来：那个分片装的是能力自检/工具测试，
  // 加上本弹窗就撞破 1,000 行体量围栏（repo_size_fence_test.go）。
  //
  // 三步互斥显示（#rpListView ↔ #rpCreateView ↔ #rpForm）取代「表单内嵌在长列表下方」：
  // 旧版点「编辑」只是把 #rpForm 的 hidden 置 false，表单出现在 320px 列表之后的折叠线以下，
  // 界面看着像没反应，用户会再点一次「新建」把表单叠成第二层。
  //
  // 新建走 AI：用户只给角色名，role / systemPrompt / mode / defaultTools 由服务端一次
  // function calling（强制 create_role_preset）生成后直接落库（POST /auto-generate）。
  // 手工填整张表的路径在这里被取消，人工修正只出现在「编辑」。
  //
  // 默认工具口径（与后端 role_presets.default_tools 一一对应，两者不能合并）：
  //   不勾选「限制默认工具」→ 下发 null：该预设不表态，套用它的员工保持原有勾选；
  //   勾选但一项没勾        → 下发 []：该角色零工具。
  // 把 null 误写成 [] 会让「没设置」变成「什么都不给」，表现是员工突然一个工具都调不动。
  var S_rpCapEdit = null;
  // S_rpGenerating：生成中标志。一次模型调用是十秒级，期间按钮必须锁住，
  // 否则连点会建出两条同名预设（第二条撞 UNIQUE 报错，用户看着像第一次没生效）。
  var S_rpGenerating = false;

  function rpCapEditNew(tools) {
    var restricted = Array.isArray(tools);
    return {
      master: restricted,
      tools: { enabled: restricted, selected: restricted ? tools.slice() : null, disabled: {} }
    };
  }

  /** 三步互斥切换（'list' | 'create' | 'edit'）；footer 按钮随视图换，避免「关闭」和「返回列表」同时可点。 */
  function rpSetView(mode) {
    $('#rpListView').hidden = mode !== 'list';
    $('#rpCreateView').hidden = mode !== 'create';
    $('#rpForm').hidden = mode !== 'edit';
    $('#rpSave').hidden = mode !== 'edit';
    $('#rpBack').hidden = mode === 'list';
    $('#rpCancel').hidden = mode !== 'list';
    rpUpdateFootHint();
  }

  function showRolePresetList() {
    rpEditingId = null;
    $('#rpFormErr').textContent = '';
    rpSetView('list');
  }

  function openRolePresetsModal() {
    closeTsMenu();
    rpEditingId = null;
    S_rpCapEdit = rpCapEditNew(null);
    $('#rpFormErr').textContent = '';
    $('#rpCreateErr').textContent = '';
    $('#rpSearch').value = '';
    $('#rpFCapOn').checked = false;
    rpSetView('list');
    loadRolePresetsTable().catch(fail);
    show('#modalRolePresets');
  }

  function loadRolePresetsTable() {
    return api('GET', ROLE_PRESET_API).then(function (list) {
      S.rolePresets = list || [];
      renderRolePresetsTable($('#rpSearch').value);
    });
  }

  /** 列表里的「默认工具」格：不限制 / 零工具 / N 个（悬停看全名单）。 */
  function rpToolsCell(p) {
    if (!Array.isArray(p.defaultTools)) return '不限制';
    if (!p.defaultTools.length) return '零工具';
    return p.defaultTools.length + ' 个';
  }

  function renderRolePresetsTable(filter) {
    var box = $('#rpRows'); if (!box) return;
    filter = (filter || '').toLowerCase();
    var items = S.rolePresets.filter(function (p) {
      return !filter || (p.name || '').toLowerCase().indexOf(filter) >= 0 || (p.role || '').toLowerCase().indexOf(filter) >= 0;
    });
    box.innerHTML = '';
    $('#rpEmpty').style.display = items.length ? 'none' : 'block';
    items.forEach(function (p) {
      var tr = document.createElement('tr');
      var cell = rpToolsCell(p);
      var tip = Array.isArray(p.defaultTools) && p.defaultTools.length ? ' title="' + escHtml(p.defaultTools.join('、')) + '"' : '';
      tr.innerHTML =
        '<td class="cell-name">' + escHtml(p.name) + '</td>' +
        '<td class="cell-sub">' + escHtml(p.role || '—') + '</td>' +
        '<td>' + escHtml(p.mode || 'assistant') + '</td>' +
        '<td class="cell-sub"' + tip + '>' + escHtml(cell) + '</td>' +
        '<td>' + (p.builtIn ? '<span class="tag tag-builtin">内置</span>' : '') + '</td>' +
        '<td class="col-act"><span class="row-act">' +
          '<button class="btn link" data-act="edit">编辑</button>' +
          (p.builtIn ? '' : '<button class="btn link danger" data-act="del">删除</button>') +
        '</span></td>';
      tr.querySelector('[data-act="edit"]').addEventListener('click', function () { editRolePreset(p); });
      var del = tr.querySelector('[data-act="del"]');
      if (del) del.addEventListener('click', function () { deleteRolePreset(p.id, p.name); });
      box.appendChild(tr);
    });
  }

  /** 底部读数：编辑态下实时显示这份预设会把工具收成什么样。 */
  function rpUpdateFootHint() {
    var hint = $('#rpFootHint'); if (!hint) return;
    if (!$('#rpForm') || $('#rpForm').hidden) { hint.textContent = ''; return; }
    if (!$('#rpFCapOn').checked || !S_rpCapEdit) { hint.textContent = '默认工具：不限制'; return; }
    var sel = S_rpCapEdit.tools.selected;
    hint.textContent = '默认工具：已勾 ' + (Array.isArray(sel) ? sel.length : 0) + ' 个';
  }

  /** 提示词计数 + 随内容增高：内置预设的提示词是 6~8 行多段文本，固定 4 行小框要在里面滚。 */
  function rpSyncPrompt() {
    var ta = $('#rpFPrompt'); if (!ta) return;
    setText('#rpFPromptCount', ta.value.length + ' 字');
    ta.style.height = 'auto';
    ta.style.height = Math.max(ta.scrollHeight, 220) + 'px';
  }

  function rpFillForm(p) {
    $('#rpFName').value = p.name || '';
    $('#rpFRole').value = p.role || '';
    $('#rpFPrompt').value = p.systemPrompt || '';
    setModePick('#rpFModeRow', p.mode || 'assistant');
    $('#rpFCapOn').checked = Array.isArray(p.defaultTools);
    S_rpCapEdit = rpCapEditNew(p.defaultTools);
    $('#rpFormErr').textContent = '';
    rpSyncPrompt();
    rpRenderTools();
    rpSetView('edit');
    $('#rpFName').focus();
  }

  /** 「+ AI 新建预设」：进极简录入步，只要一个角色名。 */
  function openRolePresetCreate() {
    rpEditingId = null;
    $('#rpFormErr').textContent = '';
    $('#rpCreateErr').textContent = '';
    $('#rpCName').value = '';
    $('#rpCHint').value = '';
    rpSetView('create');
    $('#rpCName').focus();
  }

  function rpSetGenerating(on) {
    S_rpGenerating = on;
    var btn = $('#rpCGo');
    if (!btn) return;
    btn.disabled = on;
    btn.classList.toggle('btn-loading', on);
    btn.textContent = on ? '生成中…' : 'AI 生成并保存';
  }

  /**
   * 让 AI 把这张角色卡补全并直接落库。
   * 错误一律留在 #rpCreateErr 里（不弹会自己消失的 toast）：一次生成是十秒级，
   * 用户等完看到一条 4 秒就没了的提示，等于不知道成没成。
   */
  function rpAutoGenerate() {
    if (S_rpGenerating) return;
    var name = $('#rpCName').value.trim();
    var err = $('#rpCreateErr');
    if (!name) {
      err.textContent = '请先填写角色名称：AI 需要它作为这个角色的名字';
      $('#rpCName').focus();
      return;
    }
    err.textContent = '';
    rpSetGenerating(true);
    api('POST', ROLE_PRESET_API + '/auto-generate', { name: name, hint: $('#rpCHint').value.trim() })
      .then(function (d) {
        var dropped = (d && d.droppedTools) || [];
        var p = d && d.preset;
        // 生成结果里用户最关心的一栏是「默认工具」，就地读回来给他看：
        // 列表那一格也显示同一个值，两处口径必须一致，否则他会以为toast在骗人。
        var toolPart = Array.isArray(p && p.defaultTools)
          ? ('默认工具 ' + p.defaultTools.length + ' 项') : '默认工具不限制';
        var msg = '已生成角色预设「' + (p && p.name ? p.name : name) + '」，' + toolPart;
        if (dropped.length) {
          msg += '\nAI 给的这些工具名不存在，已忽略：' + dropped.join('、') + '（要改的话去「编辑」）';
        }
        if (d && d.model) msg += '\n（模型：' + d.model + '）';
        toast(msg, dropped.length ? 'warn' : 'ok');
        return loadRolePresetsTable().then(function () { rpSetView('list'); });
      })
      .catch(function (e) {
        if (e && e.code === 'DUPLICATE_NAME') {
          err.textContent = '名称「' + name + '」已被占用，换一个再生成';
        } else {
          err.textContent = (e && e.message) ? e.message : '生成失败，请稍后再试';
        }
        $('#rpCName').focus();
      })
      .then(function () { rpSetGenerating(false); });
  }

  function editRolePreset(p) {
    rpEditingId = p.id;
    $('#rpFormTitle').textContent = '编辑预设 · ' + (p.name || p.id);
    rpFillForm(p);
  }

  function setModePick(sel, mode) {
    $$(sel + ' .mode-pick').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-mode') === mode);
    });
  }

  /** 渲染预设弹窗的工具清单：与员工弹窗同一套分组/搜索/展开渲染器。 */
  function rpRenderTools() {
    var draw = function () {
      if (!S_rpCapEdit) return;
      renderCapList('rpToolsList', 'tools', S.catTools || [], S_rpCapEdit.tools);
      rpUpdateFootHint();
    };
    ensureCapCatalogs().then(draw).catch(draw);
  }

  /** 「限制默认工具」主开关：打开即进入白名单态（一开始零工具，由用户勾出该角色用得上的）。 */
  function rpSetCapOn(on) {
    if (!S_rpCapEdit) S_rpCapEdit = rpCapEditNew(on ? [] : null);
    S_rpCapEdit.tools.enabled = on;
    if (on && !Array.isArray(S_rpCapEdit.tools.selected)) S_rpCapEdit.tools.selected = [];
    if (!on) S_rpCapEdit.tools.selected = null;
    renderCapList('rpToolsList', 'tools', S.catTools || [], S_rpCapEdit.tools);
    rpUpdateFootHint();
  }

  function saveRolePreset() {
    var name = $('#rpFName').value.trim();
    if (!name) { $('#rpFormErr').textContent = '名称不能为空'; return; }
    var act = $('#rpFModeRow .mode-pick.active');
    var mode = act ? act.getAttribute('data-mode') : 'assistant';
    var tools = null;
    if ($('#rpFCapOn').checked && S_rpCapEdit) {
      tools = capToSelectedCfg(S_rpCapEdit.tools, S.catTools).selected;
    }
    var body = {
      name: name,
      role: $('#rpFRole').value.trim(),
      systemPrompt: $('#rpFPrompt').value,
      mode: mode,
      defaultTools: tools
    };
    var p = rpEditingId
      ? api('PUT', ROLE_PRESET_API + '/' + rpEditingId, body)
      : api('POST', ROLE_PRESET_API, body);
    p.then(function () {
      toast(rpEditingId ? '已更新预设' : '已新建预设', 'ok');
      showRolePresetList();
      return loadRolePresetsTable();
    }).catch(function (e) {
      // 重名必须落在表单里：走统一 fail() 只有一条会自己消失的 toast，
      // 用户看不出是没保存还是没点到，会在原地再改一遍。
      if (e && e.code === 'DUPLICATE_NAME') {
        $('#rpFormErr').textContent = '名称「' + name + '」已被占用，换一个再保存';
        $('#rpFName').focus();
        return;
      }
      fail(e);
    });
  }

  function deleteRolePreset(id, name) {
    confirmDialog('删除角色预设「' + (name || id) + '」？').then(function (ok) {
      if (!ok) return;
      api('DELETE', ROLE_PRESET_API + '/' + id).then(function () {
        toast('已删除', 'ok');
        return loadRolePresetsTable();
      }).catch(fail);
    });
  }
