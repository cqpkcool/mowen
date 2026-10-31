  // ============================================================ 维护：角色预设（列表 + 两张弹式录入窗体）
  //
  // 为什么从 13-capability-selftest.js 拆出来：那个分片装的是能力自检/工具测试，
  // 加上本弹窗就撞破 1,000 行体量围栏（repo_size_fence_test.go）。
  //
  // 形状（2026-10-12 裁定，与值表那张 #modalModelForm 同形）：覆盖区 #modalRolePresets 只剩列表，
  // 新建与编辑各是一张叠在它之上的居中窗体（#modalRpCreate / #modalRpEdit）。
  // 再往前一版是「三步同弹窗互斥显示」：点「新建」或「编辑」把整块覆盖区的正文换掉，
  // 于是两张只填几个字的小表单摊在 2300px 宽的地皮上，看着像没填完的表格。
  // 换形后旧那枚「← 返回列表」与覆盖区底部的「关闭」一起没了读者（收掉窗体就是回到列表）。
  //
  // 新建走 AI：用户只给角色名，role / systemPrompt / mode / defaultTools / loopType 由服务端一次
  // function calling（强制 create_role_preset）生成后直接落库（POST /auto-generate）。
  // 手工填整张表的路径在这里被取消，人工修正只出现在「编辑」。
  //
  // 建议画布（loopType）三态，与默认工具同一套口径：
  //   空串   → 不表态，套用它的员工沿用当前画布；
  //   字面值 → 新建员工时按这一类模板铺画布（只对「新建」生效，见 03 分片的 applyRolePreset）。
  // 清单文案只有一个出处：GET /api/ai/role-presets/loop-types（后端 LoopTemplateTypes 那份）。
  // 这里刻意不抄 13 类中文 label——抄了就有第二份文案，改一处另一处不会红。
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

  /** 两张窗体各只有一个开合出口（与值表的 mtFormOpen 同形）：谁都能改 hidden 的话，
   *  「收掉编辑却把新建也关了」这类错就没有第二个读者能发现。 */
  function rpCreateOpen(on) {
    $('#modalRpCreate').hidden = !on;
  }

  function rpEditOpen(on) {
    $('#modalRpEdit').hidden = !on;
    rpUpdateFootHint();
  }

  function showRolePresetList() {
    rpEditingId = null;
    $('#rpFormErr').textContent = '';
    rpEditOpen(false);
  }

  function openRolePresetsModal() {
    closeTsMenu();
    rpEditingId = null;
    S_rpCapEdit = rpCapEditNew(null);
    $('#rpFormErr').textContent = '';
    $('#rpCreateErr').textContent = '';
    $('#rpSearch').value = '';
    $('#rpFCapOn').checked = false;
    rpCreateOpen(false);
    rpEditOpen(false);
    loadRolePresetsTable().catch(fail);
    workTabOpen('rp');
  }

  function loadRolePresetsTable() {
    return api('GET', ROLE_PRESET_API).then(function (list) {
      S.rolePresets = list || [];
      renderRolePresetsTable($('#rpSearch').value);
      // 画布那一格显示中文 label，label 只有一份出处（后端 LoopTemplateTypes）。
      // 清单晚于列表到达也没关系：拿回来后整表重画一次，第一帧先落字面值。
      return ensureLoopTypes().then(function () {
        if (S.loopTypes && S.loopTypes.length) renderRolePresetsTable($('#rpSearch').value);
      });
    });
  }

  /** 画布类型清单（幂等）：/loop-types 是唯一出处，前端不抄 13 类文案。 */
  function ensureLoopTypes() {
    if (S.loopTypes && S.loopTypes.length) return Promise.resolve(S.loopTypes);
    return api('GET', ROLE_PRESET_API + '/loop-types').then(function (list) {
      S.loopTypes = list || [];
      return S.loopTypes;
    }).catch(function () { S.loopTypes = []; return []; });
  }

  /** rpLoopLabel 把类型字面值翻成面板上的中文；清单没到或值不认识时回字面值本身。
   *  不认识的值是库里存的存量脏值，宁可让它以原文显形，也不要显示成「不表态」骗人。 */
  function rpLoopLabel(type) {
    if (!type) return '不表态';
    var hit = (S.loopTypes || []).filter(function (m) { return m.type === type; })[0];
    return hit ? hit.label : type;
  }

  /** rpFillLoopTypeSelect 填「建议画布」下拉：首项是不表态，其余按后端顺序。 */
  function rpFillLoopTypeSelect(current) {
    var sel = $('#rpFLoopType'); if (!sel) return;
    sel.innerHTML = '';
    var opt0 = document.createElement('option');
    opt0.value = '';
    opt0.textContent = '不表态（沿用员工当前画布）';
    sel.appendChild(opt0);
    (S.loopTypes || []).forEach(function (m) {
      var o = document.createElement('option');
      o.value = m.type;
      o.textContent = m.label;
      o.title = m.description || '';
      sel.appendChild(o);
    });
    // 值不在清单里（存量脏值）也必须能显形：先按清单选，选不上就追加一项原文。
    sel.value = current || '';
    if (current && sel.value !== current) {
      var extra = document.createElement('option');
      extra.value = current;
      extra.textContent = current + '（不在当前支持的类型里）';
      sel.appendChild(extra);
      sel.value = current;
    }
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
        '<td class="cell-sub">' + escHtml(rpLoopLabel(p.loopType)) + '</td>' +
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

  /** 编辑窗体底部那行读数：实时显示这份预设会把工具收成什么样。
   *  它跟着表单搬进了 #modalRpEdit，所以判「表单在不在眼前」要问那张窗体而不是 #rpForm ——
   *  后者现在常驻显形，问它就等于读数永远不清零。 */
  function rpUpdateFootHint() {
    var hint = $('#rpFootHint'); if (!hint) return;
    if ($('#modalRpEdit').hidden) { hint.textContent = ''; return; }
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
    rpFillLoopTypeSelect(p.loopType || '');
    $('#rpFCapOn').checked = Array.isArray(p.defaultTools);
    S_rpCapEdit = rpCapEditNew(p.defaultTools);
    $('#rpFormErr').textContent = '';
    rpSyncPrompt();
    rpRenderTools();
    rpEditOpen(true);
    $('#rpFName').focus();
  }

  /** 「+ AI 新建预设」：开一张只问角色名的小窗。 */
  function openRolePresetCreate() {
    rpEditingId = null;
    $('#rpFormErr').textContent = '';
    $('#rpCreateErr').textContent = '';
    $('#rpCName').value = '';
    $('#rpCHint').value = '';
    rpCreateOpen(true);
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
        var added = (d && d.addedTools) || [];
        var unmet = (d && d.canvasUnmetTools) || [];
        var p = d && d.preset;
        // 生成结果里用户最关心的一栏是「默认工具」，就地读回来给他看：
        // 列表那一格也显示同一个值，两处口径必须一致，否则他会以为toast在骗人。
        var toolPart = Array.isArray(p && p.defaultTools)
          ? ('默认工具 ' + p.defaultTools.length + ' 项') : '默认工具不限制';
        var msg = '已生成角色预设「' + (p && p.name ? p.name : name) + '」，' + toolPart +
          '，建议画布 ' + rpLoopLabel(p && p.loopType);
        if (dropped.length) {
          msg += '\nAI 给的这些工具名不存在，已忽略：' + dropped.join('、');
        }
        // 下面四句是「AI 替用户改了什么/做不到什么」的逐格交代，不许合并成一句「已对齐」：
        // 补了哪几枚、缺哪个引擎、类型认不出、这张画布压根关着工具——四种后果各不相同。
        if (added.length) {
          msg += '\n按画布补齐了 ' + added.length + ' 枚工具：' + added.join('、');
        }
        if (unmet.length) {
          msg += '\n这张画布还要这些工具，但本机没注册（跑不起来）：' + unmet.join('、');
        }
        if (d && d.rejectedLoopType) {
          msg += '\nAI 给的画布类型「' + d.rejectedLoopType + '」不认识，已按不表态保存';
        }
        if (d && d.canvasDisabledTools) {
          msg += '\n这张画布关掉了工具调用，那 ' + d.canvasDisabledTools + ' 项勾选在这一轮不会生效';
        }
        if (d && d.model) msg += '\n（模型：' + d.model + '）';
        toast(msg, (dropped.length || unmet.length || (d && d.rejectedLoopType)) ? 'warn' : 'ok');
        return loadRolePresetsTable().then(function () { rpCreateOpen(false); });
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
      defaultTools: tools,
      // 空串是「不表态」这一态，必须原样发出去（缺键 = 后端保留原值，清不掉）。
      loopType: ($('#rpFLoopType') && $('#rpFLoopType').value) || ''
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
