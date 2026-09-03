// 反思模块前端：图列表 / 节点·连线编辑 / 运行触发与详情。
// 复用 app.js 的全局 api / esc / toast / fail / cmField / S.worker / API_WORKER，
// 以及 app.js 已注册的 SSE 监听（onStatusDataEvent 已处理 'reflections' 事件）。
// 路由前缀：/api/ai/workers/:wid/reflections/...（图挂在员工下，X-5）。

(function () {
  'use strict';

  // ---------- 状态 ----------
  var _rfWorkerId = '';
  var _rfGraphs = [];
  var _rfRuns = [];
  var _rfTab = 'graphs';
  var _rfPollTimer = null;

  // ---------- 小工具 ----------
  function rfWid() { return (typeof S !== 'undefined' && S && S.worker) ? S.worker.id : ''; }
  function rfG(gid) { return API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/graphs/' + encodeURIComponent(gid); }
  function rfFindGraph(gid) { for (var i = 0; i < _rfGraphs.length; i++) { if (_rfGraphs[i].id === gid) return _rfGraphs[i]; } return null; }
  function rfFindNode(gid, nid) { var g = rfFindGraph(gid); if (!g || !g.nodes) return null; for (var i = 0; i < g.nodes.length; i++) { if (g.nodes[i].id === nid) return g.nodes[i]; } return null; }
  function rfNodeName(g, id) { var n = rfFindNode(g.id, id); if (!n) return id; var t = n.type === 'start' ? '开始' : n.type === 'end' ? '结束' : '中间'; return t + (n.taskDesc ? '·' + n.taskDesc : ''); }

  var RF_STATUS_LABELS = { idle: '空闲', running: '运行中', done: '完成', aborted: '已取消', error: '出错', exhausted: '带病交付', limit: '超限停止', skipped: '整图跳过', rejected: '校验拒绝' };
  var RF_STATUS_CLASS = { running: 'st-run', done: 'st-ok', error: 'st-err', aborted: 'st-warn', exhausted: 'st-warn', limit: 'st-warn', skipped: 'st-warn', rejected: 'st-err', idle: '' };
  function rfStatusBadge(s) { var lbl = RF_STATUS_LABELS[s] || s; return '<span class="rf-badge ' + (RF_STATUS_CLASS[s] || '') + '">' + esc(lbl) + '</span>'; }
  function rfModeLabel(m) { return m === 'smart' ? '智能' : m === 'closed' ? '关闭' : '严格'; }
  function rfModeClass(m) { return m === 'smart' ? 'queue' : m === 'closed' ? 'tool' : 'assistant'; }
  function rfNodeLabel(t) { return t === 'start' ? '开始' : t === 'end' ? '结束' : '中间'; }

  // ---------- 加载 + 渲染 ----------
  function loadReflections() {
    var view = document.getElementById('reflectionView');
    var wid = rfWid();
    if (!view) return Promise.resolve();
    if (!wid) { view.innerHTML = '<div class="empty small">请先在左侧选择一个员工</div>'; return Promise.resolve(); }
    _rfWorkerId = wid;
    return Promise.all([
      api('GET', API_WORKER + '/' + encodeURIComponent(wid) + '/reflections/graphs'),
      api('GET', API_WORKER + '/' + encodeURIComponent(wid) + '/reflections/runs')
    ]).then(function (res) {
      _rfGraphs = res[0] || [];
      _rfRuns = res[1] || [];
      rfRender();
      return { graphs: _rfGraphs, runs: _rfRuns };
    }).catch(function (e) {
      if (view) view.innerHTML = '<div class="empty small">加载失败：' + esc((e && e.message) || e) + '</div>';
      throw e;
    });
  }

  function rfRender() {
    var view = document.getElementById('reflectionView');
    if (!view) return;
    var html = '';
    html += '<div class="members-toolbar">';
    html += '<button class="btn tiny" data-rf-act="new-graph">+ 新建图</button>';
    html += '<button class="btn tiny primary" data-rf-act="gen-draft">✦ 智能生成</button>';
    html += '<button class="btn tiny ' + (_rfTab === 'graphs' ? 'primary' : 'ghost') + '" data-rf-tab="graphs">图 (' + (_rfGraphs ? _rfGraphs.length : 0) + ')</button>';
    html += '<button class="btn tiny ' + (_rfTab === 'runs' ? 'primary' : 'ghost') + '" data-rf-tab="runs">运行 (' + (_rfRuns ? _rfRuns.length : 0) + ')</button>';
    html += '<span class="spacer"></span><button class="btn tiny ghost" data-rf-act="refresh">刷新</button>';
    html += '</div>';
    html += _rfTab === 'graphs' ? rfRenderGraphs() : rfRenderRuns();
    view.innerHTML = html;
  }

  function rfRenderGraphs() {
    if (!_rfGraphs || _rfGraphs.length === 0) return '<div class="empty small">尚无反思图。点击「新建图」开始。</div>';
    var html = '<ul class="msg-list">';
    _rfGraphs.forEach(function (g) {
      html += '<li class="msg-item" data-gid="' + esc(g.id) + '">';
      html += '<div class="mtop">';
      html += '<span class="mrole ' + (g.enabled ? 'assistant' : 'tool') + '">' + (g.enabled ? '启用' : '停用') + '</span>';
      if (g.isDefault) html += '<span class="mrole queue">默认</span>';
      html += '<span class="mrole ' + rfModeClass(g.mode) + '">' + esc(rfModeLabel(g.mode)) + '</span>';
      html += '<span class="mtime">' + esc(g.name) + '</span>';
      html += '</div>';
      html += '<div class="mmeta">状态：' + (g.status ? rfStatusBadge(g.status) : '—') + (g.lastRunStatus ? ' · 上次：' + rfStatusBadge(g.lastRunStatus) : '') + '</div>';
      html += '<div class="mmeta">';
      html += '<button class="btn tiny" data-rf-act="run" data-gid="' + esc(g.id) + '">运行</button> ';
      if (g.mode === 'smart') html += '<button class="btn tiny ghost" data-rf-act="smart-preview" data-gid="' + esc(g.id) + '">智能预览</button> ';
      html += '<button class="btn tiny ghost" data-rf-act="toggle" data-gid="' + esc(g.id) + '" data-enabled="' + (g.enabled ? '1' : '0') + '">' + (g.enabled ? '停用' : '启用') + '</button> ';
      if (!g.isDefault) html += '<button class="btn tiny ghost" data-rf-act="default" data-gid="' + esc(g.id) + '">设为默认</button> ';
      html += '<button class="btn tiny ghost" data-rf-act="edit-graph" data-gid="' + esc(g.id) + '">编辑</button> ';
      html += '<button class="btn tiny ghost" data-rf-act="copy-graph" data-gid="' + esc(g.id) + '">复制</button> ';
      html += '<button class="btn tiny ghost" data-rf-act="open-canvas" data-gid="' + esc(g.id) + '">画布</button> ';
      html += '<button class="btn tiny danger ghost" data-rf-act="del-graph" data-gid="' + esc(g.id) + '">删除</button>';
      html += '</div>';
      html += '<div class="rf-sub">';
      html += '<div class="rf-sub-head"><a data-rf-act="toggle-sub" data-gid="' + esc(g.id) + '">节点 (' + (g.nodes ? g.nodes.length : 0) + ') / 连线 (' + (g.edges ? g.edges.length : 0) + ') ▾</a></div>';
      html += '<div class="rf-sub-body" id="rf-sub-' + esc(g.id) + '" style="display:none"></div>';
      html += '</div>';
      html += '</li>';
    });
    html += '</ul>';
    return html;
  }

  function rfRenderGraphSubBody(g) {
    var html = '';
    html += '<div class="rf-sub-sec"><div class="rf-sub-title">节点</div>';
    if (g.nodes && g.nodes.length) {
      g.nodes.forEach(function (n) {
        html += '<div class="rf-node">';
        html += '<span class="rf-badge rf-b-' + esc(n.type) + '">' + rfNodeLabel(n.type) + '</span> ';
        html += '<span class="rf-ndesc">' + esc(n.taskDesc || '(无任务说明)') + '</span> ';
        if (n.enableReflect) html += '<span class="rf-badge rf-b-ref">反思</span>';
        html += '<span class="rf-node-acts">';
        html += '<button class="btn tiny ghost" data-rf-act="edit-node" data-gid="' + esc(g.id) + '" data-nid="' + esc(n.id) + '">编辑</button> ';
        html += '<button class="btn tiny danger ghost" data-rf-act="del-node" data-gid="' + esc(g.id) + '" data-nid="' + esc(n.id) + '">删除</button>';
        html += '</span></div>';
      });
    } else { html += '<div class="rf-empty">无节点</div>'; }
    html += '<button class="btn tiny" data-rf-act="new-node" data-gid="' + esc(g.id) + '">+ 节点</button>';
    html += '</div>';
    html += '<div class="rf-sub-sec"><div class="rf-sub-title">连线</div>';
    if (g.edges && g.edges.length) {
      g.edges.forEach(function (e) {
        html += '<div class="rf-edge"><span class="rf-badge">' + esc(rfNodeName(g, e.fromNode)) + ' → ' + esc(rfNodeName(g, e.toNode)) + '</span> <span class="rf-meta">seq ' + esc(e.seq) + '</span>';
        html += ' <button class="btn tiny danger ghost" data-rf-act="del-edge" data-gid="' + esc(g.id) + '" data-eid="' + esc(e.id) + '">删除</button></div>';
      });
    } else { html += '<div class="rf-empty">无连线</div>'; }
    html += '<button class="btn tiny" data-rf-act="new-edge" data-gid="' + esc(g.id) + '">+ 连线</button>';
    html += '</div>';
    return html;
  }

  function rfRenderRuns() {
    var html = '<div class="members-toolbar"><button class="btn tiny danger ghost" data-rf-act="clear-runs">清空运行</button></div>';
    if (!_rfRuns || !_rfRuns.length) { html += '<div class="empty small">尚无运行记录。</div>'; return html; }
    html += '<ul class="msg-list">';
    _rfRuns.forEach(function (r) {
      html += '<li class="msg-item" data-rid="' + esc(r.id) + '">';
      html += '<div class="mtop"><span class="mtime">' + esc(r.id) + '</span> ' + rfStatusBadge(r.status) + '</div>';
      html += '<div class="tdesc">' + esc(r.task || '') + '</div>';
      html += '<div class="mmeta">' + rfRunMarkers(r) + '</div>';
      html += '<div class="mmeta"><button class="btn tiny" data-rf-act="open-run" data-rid="' + esc(r.id) + '">查看</button> ';
      html += '<button class="btn tiny danger ghost" data-rf-act="del-run" data-rid="' + esc(r.id) + '">删除</button></div>';
      html += '</li>';
    });
    html += '</ul>';
    return html;
  }

  function rfRunMarkers(d) {
    var mk = d.markers || {}; var out = '';
    if (mk.bad) out += '<span class="rf-badge st-warn">带病交付</span>';
    if (mk.skip) out += '<span class="rf-badge st-warn">已跳过</span>';
    if (mk.novision) out += '<span class="rf-badge st-warn">未换眼光</span>';
    if (mk.crossdir) out += '<span class="rf-badge st-warn">跨目录借用</span>';
    if (mk.limit) out += '<span class="rf-badge st-warn">超限停止</span>';
    return out || '<span class="rf-meta">无标记</span>';
  }
  function rfNodeRunMarkers(nr) {
    var mk = nr.markers || {}; var out = '';
    if (mk.bad) out += '<span class="rf-badge st-warn">带病交付</span>';
    if (mk.skip) out += '<span class="rf-badge st-warn">已跳过</span>';
    if (mk.novision) out += '<span class="rf-badge st-warn">未换眼光</span>';
    if (mk.crossdir) out += '<span class="rf-badge st-warn">跨目录借用</span>';
    return out;
  }

  // ---------- 点击分发（委托在 #reflectionView）----------
  function rfOnClick(e) {
    var t = e.target.closest ? e.target.closest('[data-rf-act]') : null;
    if (!t) return;
    var act = t.getAttribute('data-rf-act');
    var gid = t.getAttribute('data-gid');
    var nid = t.getAttribute('data-nid');
    var eid = t.getAttribute('data-eid');
    var rid = t.getAttribute('data-rid');
    if (act === 'new-graph') { rfOpenGraphModal(null); }
    else if (act === 'gen-draft') { rfOpenGenModal(); }
    else if (act === 'refresh') { loadReflections().catch(fail); }
    else if (act === 'run' || act === 'smart-preview') { var g = rfFindGraph(gid); if (g) rfOpenRunModal(g); }
    else if (act === 'toggle') { rfToggleGraph(gid, t.getAttribute('data-enabled') === '1'); }
    else if (act === 'default') { rfSetDefault(gid); }
    else if (act === 'copy-graph') { rfCopyGraph(gid); }
    else if (act === 'edit-graph') { rfOpenGraphModal(rfFindGraph(gid)); }
    else if (act === 'del-graph') { rfDelGraph(gid); }
    else if (act === 'toggle-sub') { rfToggleSub(gid); }
    else if (act === 'new-node') { rfOpenNodeModal(gid, null); }
    else if (act === 'edit-node') { rfOpenNodeModal(gid, rfFindNode(gid, nid)); }
    else if (act === 'del-node') { rfDelNode(gid, nid); }
    else if (act === 'new-edge') { rfOpenEdgeModal(rfFindGraph(gid)); }
    else if (act === 'del-edge') { rfDelEdge(gid, eid); }
    else if (act === 'open-canvas') { rfOpenCanvasModal(rfFindGraph(gid)); }
    else if (act === 'open-run') { rfFetchRun(rid); }
    else if (act === 'del-run') { rfDelRun(rid); }
    else if (act === 'clear-runs') { rfClearRuns(); }
    else if (act === 'rf-tab') { _rfTab = t.getAttribute('data-rf-tab'); rfRender(); }
  }

  function rfToggleSub(gid) {
    var el = document.getElementById('rf-sub-' + gid);
    if (!el) return;
    if (el.style.display === 'none' || !el.style.display) {
      if (!el.innerHTML) { var g = rfFindGraph(gid); if (g) el.innerHTML = rfRenderGraphSubBody(g); }
      el.style.display = 'block';
    } else { el.style.display = 'none'; }
  }

  // ---------- 图 CRUD ----------
  function rfOpenGraphModal(g) {
    var editing = !!g;
    var body = ''
      + cmField('rfGName', '名称', g ? g.name : '')
      + '<div class="form-group"><label>模式</label><select id="rfGMode" class="input">'
      + '<option value="strict">严格</option><option value="smart">智能</option><option value="closed">关闭</option></select></div>'
      + '<div class="form-group"><label><input type="checkbox" id="rfGEnabled" ' + (g && g.enabled ? 'checked' : '') + '> 启用（自动挂载）</label></div>'
      + '<div class="form-group"><label><input type="checkbox" id="rfGDefault" ' + (g && g.isDefault ? 'checked' : '') + '> 设为默认图</label></div>';
    var m = rfMakeModal(editing ? '编辑图' : '新建图', body, '保存');
    if (g) { var sel = m.body.querySelector('#rfGMode'); if (sel) sel.value = g.mode; }
    m.saveBtn.addEventListener('click', function () {
      var payload = {
        name: m.body.querySelector('#rfGName').value.trim(),
        mode: m.body.querySelector('#rfGMode').value,
        enabled: m.body.querySelector('#rfGEnabled').checked,
        isDefault: m.body.querySelector('#rfGDefault').checked
      };
      if (!payload.name) { toast('请填写名称', 'warn'); return; }
      var p = editing ? api('PUT', rfG(g.id), payload) : api('POST', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/graphs', payload);
      p.then(function () { m.close(); loadReflections().catch(function () {}); }).catch(function (e) { toast((e && e.message) || '保存失败', 'err'); });
    });
  }

  function rfToggleGraph(gid, enabled) {
    api('PUT', rfG(gid), { enabled: !enabled }).then(function () { loadReflections().catch(function () {}); }).catch(fail);
  }
  function rfSetDefault(gid) {
    api('POST', rfG(gid) + '/default').then(function () { toast('已设为默认图', 'ok'); loadReflections().catch(function () {}); }).catch(fail);
  }
  // 复制图（另存副本，R-6 / A-3）。
  // 复制的是图配置 + 全部节点（含画布坐标与配置档）+ 全部连线；副本不继承默认图资格。
  // 复制成功后自动展开副本的节点区，让"另存副本"这一步看得见结果。
  function rfCopyGraph(gid) {
    var g = rfFindGraph(gid);
    if (!g) { toast('未找到该反思图', 'warn'); return; }
    api('POST', rfG(gid) + '/copy', { name: g.name + ' 副本' })
      .then(function (ng) {
        toast('已复制为「' + (ng && ng.name ? ng.name : '副本') + '」', 'ok');
        loadReflections().then(function () {
          if (ng && ng.id) rfToggleSub(ng.id); // 副本节点区默认收起，toggle 即展开
        }).catch(function () {});
      })
      .catch(fail);
  }
  function rfDelGraph(gid) {
    if (!confirm('确定删除该反思图？其节点与连线一并删除，历史运行记录保留。')) return;
    api('DELETE', rfG(gid)).then(function () { toast('已删除', 'ok'); loadReflections().catch(function () {}); }).catch(fail);
  }

  // ---------- 智能生成（R-55）：调 LLM 出草稿 → 回填建图 ----------
  // 流程：填描述 → 调 /graphs/generate 拿草稿（name/nodes/edges/valid）→
  // 「创建为图」先把草稿建为图，再逐节点 createNode（记 tempId→真实id 映射），
  // 最后按映射重映射 tempId 逐连线 createEdge。整段失败只 toast，不碎面板。
  function rfOpenGenModal() {
    var body = ''
      + '<div class="form-group"><label>一句话描述这条反思流水线</label>'
      + '<textarea id="rfGenDesc" class="input" rows="3" placeholder="例如：帮我写一段 Python 数据清洗脚本，并做质量自检"></textarea></div>'
      + '<div class="form-group"><label>模式</label><select id="rfGenMode" class="input">'
      + '<option value="smart" selected>智能</option>'
      + '<option value="strict">严格</option>'
      + '<option value="closed">关闭</option></select></div>'
      + '<div id="rfGenPreview" class="rf-preview"></div>';
    var m = rfMakeModal('智能生成反思图', body, '');
    var foot = m.overlay.querySelector('.modal-foot');
    var closeBtn = foot.querySelector('[data-rf-close]');
    var genBtn = document.createElement('button');
    genBtn.className = 'btn primary'; genBtn.type = 'button'; genBtn.textContent = '生成草稿';
    genBtn.setAttribute('data-rf-gen', 'draft');
    var createBtn = document.createElement('button');
    createBtn.className = 'btn primary'; createBtn.type = 'button'; createBtn.textContent = '创建为图';
    createBtn.setAttribute('data-rf-gen', 'create');
    createBtn.style.display = 'none';
    foot.insertBefore(genBtn, closeBtn);
    foot.insertBefore(createBtn, closeBtn);

    var draft = null;
    genBtn.addEventListener('click', function () {
      var desc = m.body.querySelector('#rfGenDesc').value.trim();
      if (!desc) { toast('请先填写描述', 'warn'); return; }
      genBtn.disabled = true; genBtn.textContent = '生成中…';
      api('POST', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/graphs/generate', { description: desc })
        .then(function (d) {
          draft = d || {};
          var out = m.body.querySelector('#rfGenPreview');
          var viol = (draft.violations && draft.violations.length)
            ? draft.violations.map(function (v) { return esc(v.message || v.code || ''); }).join('；') : '';
          var nodeN = (draft.nodes || []).length, edgeN = (draft.edges || []).length;
          out.innerHTML = '<div class="rf-meta">草稿：' + esc(draft.name || '') + '</div>'
            + '<div class="rf-meta">节点 ' + nodeN + ' · 连线 ' + edgeN + ' · '
            + (draft.valid ? '<span class="rf-badge st-ok">校验通过</span>' : '<span class="rf-badge st-err">校验未通过</span>') + '</div>'
            + (viol ? '<div class="rf-err">问题：' + viol + '</div>' : '');
          createBtn.style.display = '';
          genBtn.disabled = false; genBtn.textContent = '重新生成';
        })
        .catch(function (e) {
          genBtn.disabled = false; genBtn.textContent = '生成草稿';
          toast((e && e.message) || '生成失败', 'err');
        });
    });

    createBtn.addEventListener('click', function () {
      if (!draft || !draft.nodes || !draft.nodes.length) { toast('请先生成草稿', 'warn'); return; }
      var mode = m.body.querySelector('#rfGenMode').value;
      var name = draft.name || '智能生成的反思图';
      createBtn.disabled = true; createBtn.textContent = '创建中…';
      api('POST', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/graphs',
        { name: name, mode: mode, enabled: true, isDefault: false })
        .then(function (g) {
          var gid = g && g.id;
          if (!gid) throw new Error('创建图未返回 id');
          var map = {};
          var chain = Promise.resolve();
          (draft.nodes || []).forEach(function (dn) {
            chain = chain.then(function () {
              var p = { type: dn.type, taskDesc: dn.taskDesc || '', enableReflect: !!dn.enableReflect };
              if (dn.workRole) p.workRole = dn.workRole;
              if (dn.workSystemPrompt) p.workSystemPrompt = dn.workSystemPrompt;
              if (dn.reflectRole) p.reflectRole = dn.reflectRole;
              if (dn.reflectPrompt) p.reflectPrompt = dn.reflectPrompt;
              if (dn.reflectModel) p.reflectModel = dn.reflectModel;
              if (dn.maxReviews) p.maxReviews = dn.maxReviews;
              if (dn.passScore) p.passScore = dn.passScore;
              if (dn.exhaustAction) p.exhaustAction = dn.exhaustAction;
              return api('POST', rfG(gid) + '/nodes', p).then(function (n) { map[dn.tempId] = n.id; });
            });
          });
          chain = chain.then(function () {
            var ec = Promise.resolve();
            (draft.edges || []).forEach(function (de) {
              var from = map[de.from], to = map[de.to];
              if (!from || !to) return;
              ec = ec.then(function () {
                return api('POST', rfG(gid) + '/edges', { fromNode: from, toNode: to }).catch(function () {});
              });
            });
            return ec;
          });
          return chain.then(function () {
            m.close();
            toast('已创建反思图：' + name, 'ok');
            loadReflections().catch(function () {});
          });
        })
        .catch(function (e) {
          createBtn.disabled = false; createBtn.textContent = '创建为图';
          toast((e && e.message) || '创建失败', 'err');
        });
    });
  }

  // ---------- 节点 CRUD ----------
  function objToText(v) { if (v == null) return ''; if (typeof v === 'string') return v; try { return JSON.stringify(v); } catch (e) { return ''; } }

  // ---------- 节点配置（按 worker 编辑分类组织）----------
  // 复用 worker 编辑器的分类结构：基本信息 / 模型配置(结构化) / 系统提示词 /
  // 运行参数(CONFIG_SCHEMA 分组) / 能力(tools·skills·mcp) / 客户端配置与记忆 / 判定与借用。
  // 模型覆盖用结构化表单替代裸 JSON（与 workerModelConfig 同字段）；并补齐引擎消费的全部覆盖字段
  // （workUserMemory / workClientConfig / workMemoryConfig / workConfig / workMode 此前在 UI 缺失）。

  function rfSafeJson(x) { try { return typeof x === 'string' ? JSON.parse(x) : (x || {}); } catch (e) { return {}; } }

  // 节点命名空间下的字段 id，避免与 worker 弹窗的全局 cfg_<name> 冲突。
  function rfCfgId(prefix, name) { return 'rfcfg_' + prefix + '_' + name; }
  function rfModelId(prefix, suffix) { return 'rfm_' + prefix + '_' + suffix; }

  // 当前选中员工的有效基座：config（合并全局默认）与模型。节点覆盖叠在其上。
  function rfNodeBase() {
    var w = (typeof S !== 'undefined' && S && S.worker) ? S.worker : null;
    var cfg = (w && w.config) ? (typeof w.config === 'string' ? rfSafeJson(w.config) : (w.config || {})) : {};
    var model = (w && (w.modelConfig || w.model)) ? (w.modelConfig || w.model) : {};
    if (typeof model === 'string') model = rfSafeJson(model);
    return { config: cfg || {}, model: model || {}, mode: (w && w.mode) || 'assistant' };
  }

  // 渲染一组 CONFIG_SCHEMA 字段（形态与 worker 编辑器一致，附 key 提示）。
  function rfCfgFieldsHtml(fields, values, prefix) {
    var modeLabels = { assistant: '助理（直接干）', ask: '问答（只回答）', plan: '计划（先规划）', agent: '智能体模式' };
    var html = '';
    fields.forEach(function (f) {
      var id = rfCfgId(prefix, f.name);
      var val = (values[f.name] != null) ? values[f.name] : (f.def != null ? f.def : '');
      var inner = '';
      if (f.type === 'bool') {
        var ck = (val === true || val === 'true' || val === 1 || val === '1') ? ' checked' : '';
        inner = '<div class="cfg-check-row"><input type="checkbox" id="' + id + '"' + ck + '>'
          + '<label class="cfg-check-label" for="' + id + '">' + esc(f.label) + '</label></div>';
      } else if (f.type === 'select' || f.type === 'enum') {
        var opts = (f.options || []).map(function (o) {
          var sel = (String(val) === String(o)) ? ' selected' : '';
          var lbl = (f.type === 'enum' && modeLabels[o]) ? modeLabels[o] : o;
          return '<option value="' + esc(o) + '"' + sel + '>' + esc(lbl) + '</option>';
        }).join('');
        inner = '<label for="' + id + '">' + esc(f.label + (f.unit ? '（' + f.unit + '）' : '')) + '</label>'
          + '<select id="' + id + '" class="input">' + opts + '</select>';
      } else {
        var step = (f.type === 'float') ? ' step="any"' : ' step="1"';
        var min = (f.min != null) ? ' min="' + f.min + '"' : '';
        var max = (f.max != null) ? ' max="' + f.max + '"' : '';
        inner = '<label for="' + id + '">' + esc(f.label) + '</label>'
          + '<input type="number" id="' + id + '" class="input"' + step + min + max + ' value="' + esc(val) + '">';
      }
      html += '<div class="form-group">' + inner
        + '<div class="cfg-key">key: workers.config["' + esc(f.name) + '"]</div></div>';
    });
    return html;
  }

  // 收集一组 CONFIG_SCHEMA 字段（全量：引擎以 workConfig 整体替换 worker.config）。
  function rfCollectCfgFields(body, fields, prefix) {
    var out = {};
    fields.forEach(function (f) {
      var el = body.querySelector('#' + rfCfgId(prefix, f.name));
      if (!el) return;
      if (f.type === 'select' || f.type === 'enum') out[f.name] = el.value;
      else if (f.type === 'bool') out[f.name] = el.checked;
      else out[f.name] = Number(el.value);
    });
    return out;
  }

  // 结构化模型表单（与 workerModelConfig 同字段；空字段不发送 → 由引擎 Merge 继承基座）。
  function rfModelFormHtml(prefix, title, model) {
    model = model || {};
    var p = rfModelId(prefix, '');
    var num = function (v) { return (v != null && v !== '') ? v : ''; };
    return ''
      + '<div class="rf-form-sep">' + esc(title) + '</div>'
      + '<div class="rf-grid-2">'
      + cmField(p + 'provider', '供应方(provider)', model.provider || '')
      + cmField(p + 'model', '模型(model)', model.model || '')
      + '</div>'
      + cmField(p + 'baseUrl', 'Base URL', model.baseUrl || '')
      + cmField(p + 'apiKey', 'API Key', model.apiKey || '')
      + '<div class="rf-grid-2">'
      + cmField(p + 'reasoning', '推理强度(reasoningEffort)', model.reasoningEffort || '')
      + cmField(p + 'temp', '温度(temperature)', num(model.temperature))
      + '</div>'
      + '<div class="rf-grid-3">'
      + cmField(p + 'maxTokens', '最大Token(maxTokens)', num(model.maxTokens))
      + cmField(p + 'timeout', '超时秒(timeout)', num(model.timeoutMs ? Math.round(model.timeoutMs / 1000) : ''))
      + cmField(p + 'conn', '连接超时秒', num(model.connectTimeoutMs ? Math.round(model.connectTimeoutMs / 1000) : ''))
      + '</div>'
      + '<div class="rf-grid-2">'
      + cmField(p + 'retries', '重试次数(maxRetries)', num(model.maxRetries))
      + '</div>'
      + '<div class="form-group"><label><input type="checkbox" id="' + p + 'thinking"' + (model.thinking ? ' checked' : '') + '> 启用思考(thinking)</label></div>'
      + '<div class="form-group"><label><input type="checkbox" id="' + p + 'vision"' + (model.imageUrlEnabled ? ' checked' : '') + '> 启用视觉(imageUrlEnabled)</label></div>';
  }

  function rfCollectModel(body, prefix) {
    var p = rfModelId(prefix, '');
    function v(s) { var el = body.querySelector('#' + p + s); return el ? el.value.trim() : ''; }
    function chk(s) { var el = body.querySelector('#' + p + s); return el ? el.checked : false; }
    var temp = parseFloat(v('temp')), maxT = parseInt(v('maxTokens'), 10);
    var o = {};
    if (v('provider')) o.provider = v('provider');
    if (v('model')) o.model = v('model');
    if (v('baseUrl')) o.baseUrl = v('baseUrl');
    if (v('apiKey')) o.apiKey = v('apiKey');
    if (v('reasoning')) o.reasoningEffort = v('reasoning');
    if (isFinite(temp)) o.temperature = temp;
    if (isFinite(maxT)) o.maxTokens = maxT;
    var t = parseInt(v('timeout'), 10); if (isFinite(t) && t > 0) o.timeoutMs = t * 1000;
    var c = parseInt(v('conn'), 10); if (isFinite(c) && c > 0) o.connectTimeoutMs = c * 1000;
    var r = parseInt(v('retries'), 10); if (isFinite(r) && r >= 0) o.maxRetries = r;
    if (chk('thinking')) o.thinking = true;
    if (chk('vision')) o.imageUrlEnabled = true;
    return o;
  }

  // 能力面板（tools/skills/mcp）：与 worker 编辑器同形态，节点命名空间避免 id 冲突。
  function rfCapStateFromCfg(cfg, key) {
    var s = (cfg && cfg[key]) || {};
    var disabled = {};
    (Array.isArray(s.disabled) ? s.disabled : []).forEach(function (n) { disabled[n] = true; });
    return { enabled: s.enabled !== false, disabled: disabled };
  }
  function rfCapToCfg(state) {
    var disabled = [];
    Object.keys(state.disabled || {}).forEach(function (n) { disabled.push(n); });
    return { enabled: state.enabled !== false, disabled: disabled };
  }
  function rfCapSectionHtml(prefix, key, title, items, state) {
    var labels = (window.rfWorkerCtl && window.rfWorkerCtl.groupLabels) || {};
    var rows = (items || []).map(function (it) {
      var id = 'rfcap_' + prefix + '_' + key + '_' + it.name;
      var checked = (state.enabled && !state.disabled[it.name]) ? ' checked' : '';
      var dis = state.enabled ? '' : ' disabled';
      var gLabel = labels[it.group] || it.group || '';
      return '<label class="cap-item"><input type="checkbox" id="' + id + '"' + checked + dis + '>'
        + '<div class="cap-item-txt"><div class="cap-item-head"><span class="cap-item-name">' + esc(it.label || it.name) + '</span>'
        + (it.group ? '<span class="cap-badge cap-badge-' + esc(it.group) + '">' + esc(gLabel) + '</span>' : '')
        + (it.ro ? '<span class="cap-badge cap-badge-ro">只读</span>' : '')
        + '</div>' + (it.desc ? '<span class="cap-item-desc">' + esc(it.desc) + '</span>' : '') + '</div></label>';
    }).join('');
    return '<div class="rf-form-sep">' + esc(title) + '</div>'
      + '<div class="form-group"><label><input type="checkbox" id="rfcap_' + prefix + '_' + key + '_enabled"' + (state.enabled ? ' checked' : '') + '> 启用' + esc(title) + '</label></div>'
      + '<div class="cap-list">' + (rows || '<div class="cap-empty">暂无可选项</div>') + '</div>';
  }
  function rfCollectCap(body, prefix, key, items) {
    var enabledEl = body.querySelector('#rfcap_' + prefix + '_' + key + '_enabled');
    var enabled = enabledEl ? enabledEl.checked : true;
    var disabled = {};
    (items || []).forEach(function (it) {
      var el = body.querySelector('#rfcap_' + prefix + '_' + key + '_' + it.name);
      if (el && !el.checked) disabled[it.name] = true;
    });
    return { enabled: enabled, disabled: disabled };
  }

  // 组装节点表单（左侧分类导航 + 右侧表单，布局对齐 worker 编辑器）。n：已有节点对象（ToJSON），可能为空。
  // 新建节点：模型/配置默认从员工基座拷贝，用户只改需要的部分。
  function rfNodeForm(n) {
    n = n || {};
    var ctl = window.rfWorkerCtl;
    var schema = (ctl && ctl.getSchema()) || [];
    var base = rfNodeBase();
    var globalDefaults = (ctl && ctl.getValues()) || {};
    var workerEffective = Object.assign({}, globalDefaults, base.config); // 员工有效完整 config
    var nodeWorkCfg = (n.workConfig && typeof n.workConfig === 'object' && Object.keys(n.workConfig).length) ? n.workConfig : null;
    var cfgValues = nodeWorkCfg ? nodeWorkCfg : workerEffective;
    // 运行参数：按 group 聚合，渲染为 CONFIG_SCHEMA 分组。
    var groups = {};
    schema.forEach(function (f) { (groups[f.group] = groups[f.group] || []).push(f); });
    var runParamHtml = '';
    Object.keys(groups).forEach(function (g) {
      runParamHtml += '<div class="cfg-group-title">' + esc(g) + '</div>' + rfCfgFieldsHtml(groups[g], cfgValues, 'work');
    });
    // 能力默认值：节点已存 workConfig 优先，否则员工 config。
    var capCfg = nodeWorkCfg ? nodeWorkCfg : base.config;
    var capTools = rfCapStateFromCfg(capCfg, 'tools');
    var capSkills = rfCapStateFromCfg(capCfg, 'skills');
    var capMcp = rfCapStateFromCfg(capCfg, 'mcp');
    var t = n.type || 'middle';
    var wmode = n.workMode || base.mode;
    // 新建节点（无 id）：模型/配置默认从全局默认（员工基座）拷贝，用户只改需要的部分。
    var isNew = !n.id;
    var workModelInit = n.workModel || (isNew ? (base.model || {}) : null);
    var reflectModelInit = n.reflectModel || (isNew ? (base.model || {}) : null);
    var html = '';
    var typeSel = '<div class="form-group"><label>节点类型</label><select id="rfNodeType" class="input">'
      + '<option value="start"' + (t === 'start' ? ' selected' : '') + '>开始</option>'
      + '<option value="middle"' + (t === 'middle' ? ' selected' : '') + '>中间</option>'
      + '<option value="end"' + (t === 'end' ? ' selected' : '') + '>结束</option></select></div>';
    var basicBody = typeSel
      + cmField('rfNodeTask', '任务说明(taskDesc)', n.taskDesc || '')
      + '<div class="form-group"><label><input type="checkbox" id="rfNodeReflect" ' + (n.enableReflect ? 'checked' : '') + '> 启用反思</label></div>';

    var workCore = cmField('rfWorkRole', '角色(workRole)', n.workRole || '')
      + '<div class="form-group"><label>系统提示词(workSystemPrompt)</label><textarea id="rfWorkPrompt" class="input" rows="2">' + esc(n.workSystemPrompt || '') + '</textarea></div>'
      + '<div class="form-group"><label>模式(workMode)</label><select id="rfWorkMode" class="input">'
        + '<option value="assistant"' + (wmode === 'assistant' ? ' selected' : '') + '>助理（直接干）</option>'
        + '<option value="ask"' + (wmode === 'ask' ? ' selected' : '') + '>问答（只回答）</option>'
        + '<option value="plan"' + (wmode === 'plan' ? ' selected' : '') + '>计划（先规划）</option>'
        + '<option value="agent"' + (wmode === 'agent' ? ' selected' : '') + '>智能体模式</option></select></div>'
      + rfModelFormHtml('work', '模型配置（覆盖员工模型，留空继承；新建默认拷贝全局配置）', workModelInit);

    var capsHtml = rfCapSectionHtml('work', 'tools', '工具', S.catTools, capTools)
      + rfCapSectionHtml('work', 'skills', '技能', S.catSkills, capSkills)
      + rfCapSectionHtml('work', 'mcp', 'MCP', S.catMcp, capMcp);
    var clientHtml = '<div class="form-group"><label>用户记忆(workUserMemory)</label><textarea id="rfWorkUserMem" class="input" rows="2">' + esc(n.workUserMemory || '') + '</textarea></div>'
      + '<div class="form-group"><label>客户端配置(workClientConfig, JSON)</label><textarea id="rfWorkClientCfg" class="input" rows="2">' + esc(objToText(n.workClientConfig)) + '</textarea></div>'
      + '<div class="form-group"><label>记忆配置(workMemoryConfig, JSON)</label><textarea id="rfWorkMemCfg" class="input" rows="2">' + esc(objToText(n.workMemoryConfig)) + '</textarea></div>';

    var reflectBody = cmField('rfReflectRole', '反思角色(reflectRole)', n.reflectRole || '')
      + '<div class="form-group"><label>反思提示词(reflectPrompt)</label><textarea id="rfReflectPrompt" class="input" rows="2">' + esc(n.reflectPrompt || '') + '</textarea></div>'
      + rfModelFormHtml('reflect', '反思模型配置（留空继承；新建默认拷贝全局配置）', reflectModelInit);

    var judgeBody = cmField('rfMaxReviews', '最大反思轮数(maxReviews)', (n.maxReviews || ''))
      + cmField('rfPassScore', '通过分数线(passScore)', (n.passScore || ''))
      + '<div class="form-group"><label>用尽动作(exhaustAction)</label><select id="rfExhaust" class="input">'
        + '<option value="continue"' + (!n.exhaustAction || n.exhaustAction === 'continue' ? ' selected' : '') + '>continue（带病交付继续）</option>'
        + '<option value="stop"' + (n.exhaustAction === 'stop' ? ' selected' : '') + '>stop（整图停止）</option></select></div>'
      + cmField('rfBorrow', '借用员工ID(borrowWorkerId)', n.borrowWorkerId || '');

    // 左侧分类 + 右侧表单（与 worker 编辑器同一套 wm-cats/wm-pane 布局）：
    // 每类一个 pane，一次只显示一个，替代旧的 <details> 折叠分区。
    var cats = [
      { key: 'basic', label: '基本信息', html: basicBody },
      { key: 'work', label: '干活阶段配置', html: workCore },
      { key: 'run', label: '运行参数', html: runParamHtml },
      { key: 'caps', label: '能力', html: capsHtml },
      { key: 'client', label: '客户端与记忆', html: clientHtml },
      { key: 'reflect', label: '反思阶段配置', html: reflectBody },
      { key: 'judge', label: '判定与借用', html: judgeBody }
    ];
    var nav = '<nav class="wm-cats rf-node-cats" data-rf-nav><div class="wm-cats-title">配置分类</div><div class="wm-cat-list">'
      + cats.map(function (c, i) {
        return '<div class="wm-cat-item' + (i === 0 ? ' active' : '') + '" data-cat="' + c.key + '">' + esc(c.label) + '</div>';
      }).join('')
      + '</div></nav>';
    var form = '<div class="wm-form rf-node-form">'
      + cats.map(function (c, i) {
        return '<div class="wm-pane' + (i === 0 ? ' active' : '') + '" data-panel="' + c.key + '">'
          + '<div class="wm-pane-header">' + esc(c.label) + '</div>' + c.html + '</div>';
      }).join('')
      + '</div>';
    return nav + form;
  }

  function rfReadNodeForm(body) {
    function val(id) { var el = body.querySelector('#' + id); return el ? el.value.trim() : ''; }
    function chk(id) { var el = body.querySelector('#' + id); return el ? el.checked : false; }
    function jsonObj(id) {
      var raw = val(id); if (!raw) return {};
      try { return JSON.parse(raw); } catch (e) { toast('[' + id + '] 不是合法 JSON', 'err'); return undefined; }
    }
    var type = val('rfNodeType');
    if (!type) { toast('请选择节点类型', 'warn'); return null; }
    // 运行参数：全量收集（引擎以 workConfig 整体替换 worker.config）。
    var ctl = window.rfWorkerCtl;
    var schema = (ctl && ctl.getSchema()) || [];
    var workConfig = rfCollectCfgFields(body, schema, 'work');
    workConfig.tools = rfCapToCfg(rfCollectCap(body, 'work', 'tools', S.catTools));
    workConfig.skills = rfCapToCfg(rfCollectCap(body, 'work', 'skills', S.catSkills));
    workConfig.mcp = rfCapToCfg(rfCollectCap(body, 'work', 'mcp', S.catMcp));
    var clientCfg = jsonObj('rfWorkClientCfg'); if (clientCfg === undefined) return null;
    var memCfg = jsonObj('rfWorkMemCfg'); if (memCfg === undefined) return null;
    return {
      type: type,
      taskDesc: val('rfNodeTask'),
      enableReflect: chk('rfNodeReflect'),
      workRole: val('rfWorkRole'),
      workSystemPrompt: val('rfWorkPrompt'),
      workMode: val('rfWorkMode'),
      workModel: rfCollectModel(body, 'work'),
      workConfig: workConfig,
      workUserMemory: val('rfWorkUserMem'),
      workClientConfig: clientCfg,
      workMemoryConfig: memCfg,
      reflectRole: val('rfReflectRole'),
      reflectPrompt: val('rfReflectPrompt'),
      reflectModel: rfCollectModel(body, 'reflect'),
      maxReviews: parseInt(val('rfMaxReviews'), 10) || 0,
      passScore: parseInt(val('rfPassScore'), 10) || 0,
      exhaustAction: val('rfExhaust'),
      borrowWorkerId: val('rfBorrow')
    };
  }

  function rfOpenNodeModal(gid, n, onDone, dropPos) {
    var editing = !!(n && n.id);
    var ensure = (window.rfWorkerCtl && window.rfWorkerCtl.ensureCaps) ? window.rfWorkerCtl.ensureCaps() : Promise.resolve();
    ensure.then(function () {
      var m = rfMakeModal(editing ? '编辑节点' : '新建节点', rfNodeForm(n || {}), '保存');
      // 左分类右表单布局：body 走 wm-two-col 栅格，弹窗加 rf-node-modal 定宽高。
      m.body.classList.add('wm-two-col');
      m.overlay.classList.add('rf-node-modal');
      // 分类切换：点左侧 wm-cat-item → 高亮 + 切换右侧 wm-pane。
      function rfShowCat(cat) {
        m.body.querySelectorAll('.rf-node-cats .wm-cat-item').forEach(function (x) {
          x.classList.toggle('active', x.getAttribute('data-cat') === cat);
        });
        m.body.querySelectorAll('.rf-node-form .wm-pane').forEach(function (p) {
          p.classList.toggle('active', p.getAttribute('data-panel') === cat);
        });
      }
      m.body.addEventListener('click', function (e) {
        var it = e.target.closest('.rf-node-cats .wm-cat-item');
        if (it) rfShowCat(it.getAttribute('data-cat'));
      });
      // 录入方便性：打开即聚焦「任务说明」，拖拽建节点时可立即输入。
      setTimeout(function () { var el = m.body.querySelector('#rfNodeTask'); if (el) el.focus(); }, 30);
      // 回车快捷保存（单行输入/下拉；多行 textarea 与勾选框不拦截，保留原生行为）。
      m.body.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' && !e.shiftKey) {
          var t = e.target;
          if (t && ((t.tagName === 'INPUT' && t.type === 'text') || t.tagName === 'SELECT')) {
            e.preventDefault();
            if (m.saveBtn) m.saveBtn.click();
          }
        }
      });
      // 勾选「启用反思」时自动跳到「反思阶段配置」分类，减少手动查找。
      var reflChk = m.body.querySelector('#rfNodeReflect');
      if (reflChk) reflChk.addEventListener('change', function () {
        if (reflChk.checked) rfShowCat('reflect');
      });
      m.saveBtn.addEventListener('click', function () {
        var payload = rfReadNodeForm(m.body);
        if (!payload) return;
        if (dropPos) {
          if (dropPos.posX != null) payload.posX = dropPos.posX;
          if (dropPos.posY != null) payload.posY = dropPos.posY;
        }
        var p = editing ? api('PUT', rfG(gid) + '/nodes/' + encodeURIComponent(n.id), payload)
          : api('POST', rfG(gid) + '/nodes', payload);
        p.then(function () {
          m.close();
          if (onDone) onDone(); else loadReflections().catch(function () {});
        }).catch(function (e) { toast((e && e.message) || '保存失败', 'err'); });
      });
    }).catch(function () { toast('加载能力清单失败', 'err'); });
  }

  function rfDelNode(gid, nid) {
    if (!confirm('确定删除该节点？')) return;
    api('DELETE', rfG(gid) + '/nodes/' + encodeURIComponent(nid)).then(function () { toast('已删除', 'ok'); loadReflections().catch(function () {}); }).catch(fail);
  }

  // ---------- 连线 CRUD ----------
  function rfOpenEdgeModal(g, onDone) {
    var opts = (g.nodes || []).map(function (n) { return '<option value="' + esc(n.id) + '">' + esc(rfNodeName(g, n.id)) + '</option>'; }).join('');
    if (!opts) { toast('请先添加节点', 'warn'); return; }
    var body = '<div class="form-group"><label>从</label><select id="rfEdgeFrom" class="input">' + opts + '</select></div>'
      + '<div class="form-group"><label>到</label><select id="rfEdgeTo" class="input">' + opts + '</select></div>';
    var m = rfMakeModal('新建连线', body, '保存');
    m.saveBtn.addEventListener('click', function () {
      var from = m.body.querySelector('#rfEdgeFrom').value, to = m.body.querySelector('#rfEdgeTo').value;
      if (from === to) { toast('起点与终点不能相同', 'warn'); return; }
      api('POST', rfG(g.id) + '/edges', { fromNode: from, toNode: to })
        .then(function () { m.close(); if (onDone) onDone(); else loadReflections().catch(function () {}); })
        .catch(function (e) { toast((e && e.message) || '创建连线失败', 'err'); });
    });
  }
  function rfDelEdge(gid, eid) {
    if (!confirm('确定删除该连线？')) return;
    api('DELETE', rfG(gid) + '/edges/' + encodeURIComponent(eid)).then(function () { toast('已删除', 'ok'); loadReflections().catch(function () {}); }).catch(fail);
  }

  // ---------- 画布视图（R-75~R-78）----------
  // 画布只是表单视图的另一种呈现：不改数据模型、不改执行语义（R-75）。
  // 坐标只影响呈现，执行顺序永远由 R-4 连线序号定（R-76）。
  // 运行中只读：禁结构编辑，但可平移/缩放/查看（R-6）。
  var RF_CV_W = 220, RF_CV_H = 90, RF_CV_PORT_Y = 45, RF_CV_MIN = 0.2, RF_CV_MAX = 2.0, RF_CV_GRID = 20;

  function rfOpenCanvasModal(g) {
    if (!g) return;
    g = rfFindGraph(g.id) || g; // 用列表里的最新引用，避免陈旧的本地副本。
    var running = g.status === 'running';
    var m = rfMakeModal('反思图画布：' + g.name, '', '');
    m.overlay.classList.add('rf-canvas-modal');

    var cv = {
      g: g, scale: 1, tx: 20, ty: 20, mode: 'pan', view: 'canvas',
      selNodes: {}, selEdges: {}, groups: [],
      drag: null, pan: null, edge: null, marquee: null
    };

    m.body.innerHTML = ''
      + '<div class="rf-cv-toolbar">'
      + '<button class="btn tiny ' + (cv.view === 'canvas' ? 'primary' : 'ghost') + '" data-cv="view-canvas">画布</button>'
      + '<button class="btn tiny ' + (cv.view === 'list' ? 'primary' : 'ghost') + '" data-cv="view-list">列表</button>'
      + '<span class="rf-sep"></span>'
      + '<button class="btn tiny" data-cv="zoom-out">−</button>'
      + '<span class="rf-cv-zoom" data-cv="zoomlabel">100%</span>'
      + '<button class="btn tiny" data-cv="zoom-in">＋</button>'
      + '<button class="btn tiny ghost" data-cv="reset">重置视图</button>'
      + '<span class="rf-sep"></span>'
      + '<button class="btn tiny ' + (cv.mode === 'pan' ? 'primary' : 'ghost') + '" data-cv="mode-pan">平移</button>'
      + '<button class="btn tiny ' + (cv.mode === 'select' ? 'primary' : 'ghost') + '" data-cv="mode-select">框选</button>'
      + '<span class="spacer"></span>'
      + (running ? '' : '<button class="btn tiny" data-cv="new-node">+ 节点</button>'
        + '<button class="btn tiny" data-cv="new-edge">+ 连线</button>'
        + '<button class="btn tiny ghost" data-cv="group">分组</button>'
        + '<button class="btn tiny danger ghost" data-cv="del">删除选中</button>')
      + '</div>'
      + (running ? '<div class="rf-cv-readonly">⚠ 运行中：只读，结构不可编辑（可平移 / 缩放 / 查看）</div>' : '')
      + '<div class="rf-cv-body" data-cv="pane-canvas">'
      + '  <div class="rf-cv-palette">'
      + '    <div class="rf-cv-palette-title">节点工具栏</div>'
      + '    <div class="rf-cv-palette-sub">拖拽到画布建节点</div>'
      + '    <div class="rf-cv-pal-item rf-start" draggable="true" data-nodetype="start"><span class="rf-badge rf-b-start">开始</span></div>'
      + '    <div class="rf-cv-pal-item rf-middle" draggable="true" data-nodetype="middle"><span class="rf-badge rf-b-middle">中间</span></div>'
      + '    <div class="rf-cv-pal-item rf-end" draggable="true" data-nodetype="end"><span class="rf-badge rf-b-end">结束</span></div>'
      + '  </div>'
      + '  <div class="rf-cv-viewport" data-cv="viewport">'
      + '    <div class="rf-cv-world" data-cv="world">'
      + '      <svg class="rf-cv-edges" data-cv="edges" width="8000" height="8000"></svg>'
      + '    </div>'
      + '    <div class="rf-cv-marquee" data-cv="marquee" style="display:none"></div>'
      + '    <div class="rf-cv-grid" data-cv="grid">缩放 100%</div>'
      + '  </div>'
      + '  <div class="rf-cv-side" data-cv="side"></div>'
      + '</div>'
      + '<div class="rf-cv-formview" data-cv="pane-list" style="display:none"></div>';

    var viewport = m.body.querySelector('[data-cv="viewport"]');
    var world = m.body.querySelector('[data-cv="world"]');
    var svg = m.body.querySelector('[data-cv="edges"]');
    var marqueeEl = m.body.querySelector('[data-cv="marquee"]');
    var side = m.body.querySelector('[data-cv="side"]');
    var paneList = m.body.querySelector('[data-cv="pane-list"]');
    var paneCanvas = m.body.querySelector('[data-cv="pane-canvas"]');

    // 与后端自动布局一致的尺寸常量。
    function findNodeIn(nid) { var ns = cv.g.nodes || []; for (var i = 0; i < ns.length; i++) if (ns[i].id === nid) return ns[i]; return null; }
    function nodeNameIn(nid) { var n = findNodeIn(nid); if (!n) return nid; return rfNodeLabel(n.type) + (n.taskDesc ? '·' + n.taskDesc : ''); }
    function nodeOut(n) { return { x: n.posX + RF_CV_W, y: n.posY + RF_CV_PORT_Y }; }
    function nodeIn(n) { return { x: n.posX, y: n.posY + RF_CV_PORT_Y }; }
    function edgePath(x1, y1, x2, y2) {
      var dx = Math.max(40, Math.abs(x2 - x1) / 2);
      return 'M' + x1 + ',' + y1 + ' C' + (x1 + dx) + ',' + y1 + ' ' + (x2 - dx) + ',' + y2 + ' ' + x2 + ',' + y2;
    }
    function snap(v) { return Math.round(v / RF_CV_GRID) * RF_CV_GRID; }
    function isHidden(nid) { for (var i = 0; i < cv.groups.length; i++) { var grp = cv.groups[i]; if (grp.folded && grp.ids.indexOf(nid) >= 0) return true; } return false; }
    function groupBox(grp) {
      var xs = [], ys = [], ok = false;
      grp.ids.forEach(function (id) {
        var n = findNodeIn(id); if (!n) return; ok = true;
        xs.push(n.posX); xs.push(n.posX + RF_CV_W); ys.push(n.posY); ys.push(n.posY + RF_CV_H);
      });
      if (!ok) return null;
      var pad = 16;
      var minx = Math.min.apply(null, xs) - pad, miny = Math.min.apply(null, ys) - pad;
      return { x: minx, y: miny, w: (Math.max.apply(null, xs) - minx) + pad, h: (Math.max.apply(null, ys) - miny) + pad };
    }

    function applyTransform() {
      world.style.transform = 'translate(' + cv.tx + 'px,' + cv.ty + 'px) scale(' + cv.scale + ')';
      // 网格随画布平移/缩放：细线 20px（=RF_CV_GRID 吸附距）、粗线每 100px
      var s = cv.scale, minor = 20 * s, major = 100 * s;
      viewport.style.backgroundPosition = cv.tx + 'px ' + cv.ty + 'px';
      viewport.style.backgroundSize = major + 'px ' + major + 'px,' + major + 'px ' + major + 'px,' + minor + 'px ' + minor + 'px,' + minor + 'px ' + minor + 'px, auto';
      var pct = Math.round(cv.scale * 100);
      var z = m.body.querySelector('[data-cv="zoomlabel"]'); if (z) z.textContent = pct + '%';
      var grid = m.body.querySelector('[data-cv="grid"]'); if (grid) grid.textContent = '缩放 ' + pct + '%';
    }
    function screenToWorldX(cx) { var r = viewport.getBoundingClientRect(); return (cx - r.left - cv.tx) / cv.scale; }
    function screenToWorldY(cy) { var r = viewport.getBoundingClientRect(); return (cy - r.top - cv.ty) / cv.scale; }

    function renderEdges() {
      while (svg.firstChild) svg.removeChild(svg.firstChild);
      (cv.g.edges || []).forEach(function (e) {
        var a = findNodeIn(e.fromNode), b = findNodeIn(e.toNode);
        if (!a || !b) return;
        if (isHidden(a.id) || isHidden(b.id)) return;
        var p1 = nodeOut(a), p2 = nodeIn(b);
        var p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        p.setAttribute('d', edgePath(p1.x, p1.y, p2.x, p2.y));
        p.setAttribute('class', 'rf-cv-edge' + (cv.selEdges[e.id] ? ' rf-sel' : ''));
        p.setAttribute('data-eid', e.id);
        svg.appendChild(p);
      });
    }
    function renderNodes() {
      Array.prototype.slice.call(world.querySelectorAll('.rf-cnode,.rf-cv-group')).forEach(function (el) { el.parentNode.removeChild(el); });
      cv.groups.forEach(function (grp) {
        if (grp.folded) return;
        var box = groupBox(grp); if (!box) return;
        var gd = document.createElement('div'); gd.className = 'rf-cv-group';
        gd.style.left = box.x + 'px'; gd.style.top = box.y + 'px'; gd.style.width = box.w + 'px'; gd.style.height = box.h + 'px';
        var lbl = document.createElement('div'); lbl.className = 'rf-cv-group-label';
        lbl.style.pointerEvents = 'auto'; lbl.style.cursor = 'pointer';
        lbl.textContent = grp.label + '（点击折叠）';
        lbl.addEventListener('click', function () { grp.folded = true; renderNodes(); renderEdges(); updateSide(); });
        gd.appendChild(lbl); world.appendChild(gd);
      });
      (cv.g.nodes || []).forEach(function (n) {
        if (isHidden(n.id)) return;
        var el = document.createElement('div');
        el.className = 'rf-cnode rf-' + n.type + (cv.selNodes[n.id] ? ' rf-sel' : '');
        el.style.left = n.posX + 'px'; el.style.top = n.posY + 'px';
        el.setAttribute('data-nid', n.id);
        el.innerHTML = '<div class="rf-ctitle"><span class="rf-badge rf-b-' + esc(n.type) + '">' + rfNodeLabel(n.type) + '</span> <span class="rf-meta">' + esc(n.taskDesc || '') + '</span></div>'
          + '<div class="rf-cdesc">' + esc(n.taskDesc || '(无任务说明)') + '</div>'
          + (n.enableReflect ? '<div class="rf-cref">反思已启用</div>' : '');
        var pin = document.createElement('div'); pin.className = 'rf-cport rf-in'; pin.setAttribute('data-nid', n.id);
        var pout = document.createElement('div'); pout.className = 'rf-cport rf-out'; pout.setAttribute('data-nid', n.id);
        el.appendChild(pin); el.appendChild(pout);
        world.appendChild(el);
      });
    }
    function renderAll() { renderNodes(); renderEdges(); applyTransform(); updateSide(); }

    function updateSide() {
      var h = '<h4>视图</h4><div class="rf-meta">节点 ' + (cv.g.nodes ? cv.g.nodes.length : 0) + ' · 连线 ' + (cv.g.edges ? cv.g.edges.length : 0) + '</div>';
      var sn = Object.keys(cv.selNodes), se = Object.keys(cv.selEdges);
      h += '<h4 style="margin-top:10px">选中</h4>';
      if (!sn.length && !se.length) h += '<div class="rf-meta">未选中（点节点选中，Shift/Ctrl 多选）</div>';
      sn.forEach(function (id) {
        var n = findNodeIn(id); if (!n) return;
        h += '<div class="rf-node" data-nid="' + esc(id) + '">'
          + '<span class="rf-badge rf-b-' + esc(n.type) + '">' + rfNodeLabel(n.type) + '</span> '
          + '<span class="rf-ndesc">' + esc(n.taskDesc || '(无任务说明)') + '</span>'
          + (running ? '' : ' <button class="btn tiny ghost" data-cv="edit-node" data-nid="' + esc(id) + '">编辑</button>')
          + '</div>';
      });
      se.forEach(function (id) {
        var e = null; (cv.g.edges || []).forEach(function (x) { if (x.id === id) e = x; });
        if (!e) return;
        h += '<div class="rf-edge"><span class="rf-badge">' + esc(nodeNameIn(e.fromNode)) + ' → ' + esc(nodeNameIn(e.toNode)) + '</span>'
          + (running ? '' : ' <button class="btn tiny danger ghost" data-cv="del-edge" data-eid="' + esc(id) + '">删除</button>') + '</div>';
      });
      if (cv.groups.length) {
        h += '<h4 style="margin-top:10px">分组</h4>';
        cv.groups.forEach(function (grp, i) {
          h += '<div class="rf-meta">' + esc(grp.label) + '：' + grp.ids.length + ' 个节点'
            + ' <button class="btn tiny ghost" data-cv="toggle-group" data-gi="' + i + '">' + (grp.folded ? '展开' : '折叠') + '</button>'
            + (running ? '' : ' <button class="btn tiny danger ghost" data-cv="ungroup" data-gi="' + i + '">解组</button>') + '</div>';
        });
      }
      side.innerHTML = h;
    }

    function updateSelVisual() {
      world.querySelectorAll('.rf-cnode').forEach(function (el) {
        var id = el.getAttribute('data-nid');
        if (cv.selNodes[id]) el.classList.add('rf-sel'); else el.classList.remove('rf-sel');
      });
      svg.querySelectorAll('.rf-cv-edge').forEach(function (el) {
        var id = el.getAttribute('data-eid');
        if (cv.selEdges[id]) el.classList.add('rf-sel'); else el.classList.remove('rf-sel');
      });
      updateSide();
    }
    function selectNode(nid, additive) {
      if (!additive) { cv.selNodes = {}; cv.selEdges = {}; }
      cv.selNodes[nid] = true; updateSelVisual();
    }

    function reloadCanvas() {
      api('GET', rfG(cv.g.id)).then(function (g) {
        cv.g = g; renderAll(); loadReflections().catch(function () {});
      }).catch(function (e) { toast((e && e.message) || '刷新画布失败', 'err'); });
    }
    function delEdgeLocal(eid) {
      api('DELETE', rfG(cv.g.id) + '/edges/' + encodeURIComponent(eid)).then(function () { delete cv.selEdges[eid]; reloadCanvas(); }).catch(function (e) { toast((e && e.message) || '删除连线失败', 'err'); });
    }
    function delNodeLocal(nid) {
      api('DELETE', rfG(cv.g.id) + '/nodes/' + encodeURIComponent(nid)).then(function () { delete cv.selNodes[nid]; reloadCanvas(); }).catch(function (e) { toast((e && e.message) || '删除节点失败', 'err'); });
    }
    function createEdgeLocal(from, to) {
      api('POST', rfG(cv.g.id) + '/edges', { fromNode: from, toNode: to })
        .then(function () { reloadCanvas(); })
        .catch(function (e) { toast((e && e.message) || '创建连线失败（可能被结构规则拒绝）', 'err'); });
    }
    function persistPositions(ids) {
      ids.forEach(function (nid) {
        var n = findNodeIn(nid); if (!n) return;
        api('PUT', rfG(cv.g.id) + '/nodes/' + encodeURIComponent(nid), { posX: n.posX, posY: n.posY })
          .catch(function (e) { toast((e && e.message) || '保存坐标失败', 'err'); });
      });
    }
    function groupSelected() {
      var ids = Object.keys(cv.selNodes);
      if (ids.length < 2) { toast('请先选中至少 2 个节点再分组', 'warn'); return; }
      cv.groups.push({ label: '分组' + (cv.groups.length + 1), ids: ids.slice(), folded: false });
      renderNodes(); renderEdges(); updateSide();
    }
    function deleteSelected() {
      var se = Object.keys(cv.selEdges), sn = Object.keys(cv.selNodes);
      if (!se.length && !sn.length) { toast('未选中任何节点或连线', 'warn'); return; }
      var chain = Promise.resolve();
      var conn = (cv.g.edges || []).filter(function (e) { return sn.indexOf(e.fromNode) >= 0 || sn.indexOf(e.toNode) >= 0; });
      conn.forEach(function (e) { if (se.indexOf(e.id) < 0) se.push(e.id); });
      se.forEach(function (eid) { chain = chain.then(function () { return api('DELETE', rfG(cv.g.id) + '/edges/' + encodeURIComponent(eid)).catch(function () {}); }); });
      sn.forEach(function (nid) { chain = chain.then(function () { return api('DELETE', rfG(cv.g.id) + '/nodes/' + encodeURIComponent(nid)).catch(function () {}); }); });
      chain.then(function () { cv.selNodes = {}; cv.selEdges = {}; reloadCanvas(); }).catch(function () { reloadCanvas(); });
    }

    // ---- 视图切换（R-78 双视图并存）----
    function renderView() {
      if (cv.view === 'list') {
        paneCanvas.style.display = 'none'; paneList.style.display = 'block';
        paneList.innerHTML = rfRenderGraphSubBody(cv.g);
      } else {
        paneList.style.display = 'none'; paneCanvas.style.display = 'flex';
      }
      m.body.querySelector('[data-cv="view-canvas"]').className = 'btn tiny ' + (cv.view === 'canvas' ? 'primary' : 'ghost');
      m.body.querySelector('[data-cv="view-list"]').className = 'btn tiny ' + (cv.view === 'list' ? 'primary' : 'ghost');
    }
    function updateModeBtns() {
      m.body.querySelector('[data-cv="mode-pan"]').className = 'btn tiny ' + (cv.mode === 'pan' ? 'primary' : 'ghost');
      m.body.querySelector('[data-cv="mode-select"]').className = 'btn tiny ' + (cv.mode === 'select' ? 'primary' : 'ghost');
    }
    function zoomBy(factor, cx, cy) {
      var r = viewport.getBoundingClientRect();
      if (cx == null) { cx = r.left + r.width / 2; cy = r.top + r.height / 2; }
      var wx = (cx - r.left - cv.tx) / cv.scale, wy = (cy - r.top - cv.ty) / cv.scale;
      var ns = cv.scale * factor;
      if (ns < RF_CV_MIN) ns = RF_CV_MIN; if (ns > RF_CV_MAX) ns = RF_CV_MAX;
      cv.scale = ns; cv.tx = cx - r.left - wx * ns; cv.ty = cy - r.top - wy * ns;
      applyTransform();
    }

    // ---- 交互 ----
    function onDown(e) {
      if (e.button !== 0) return;
      var t = e.target;
      var portOut = t.closest ? t.closest('.rf-cport.rf-out') : null;
      var node = t.closest ? t.closest('.rf-cnode') : null;
      if (!running && portOut) { startEdge(portOut.getAttribute('data-nid'), e); return; }
      if (node) {
        if (running) { selectNode(node.getAttribute('data-nid'), e.ctrlKey || e.metaKey); return; }
        startNodeDrag(node.getAttribute('data-nid'), e); return;
      }
      if (cv.mode === 'select') { startMarquee(e); }
      else { if (!e.ctrlKey && !e.metaKey) { cv.selNodes = {}; cv.selEdges = {}; updateSelVisual(); } startPan(e); }
    }
    function startNodeDrag(nid, e) {
      var additive = e.ctrlKey || e.metaKey;
      if (!cv.selNodes[nid]) { if (!additive) { cv.selNodes = {}; cv.selEdges = {}; } cv.selNodes[nid] = true; }
      updateSelVisual();
      var swx = screenToWorldX(e.clientX), swy = screenToWorldY(e.clientY);
      var base = {};
      Object.keys(cv.selNodes).forEach(function (id) { var n = findNodeIn(id); if (n) base[id] = { x: n.posX, y: n.posY }; });
      cv.drag = { swx: swx, swy: swy, base: base, moved: false };
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
      e.preventDefault();
    }
    function startPan(e) {
      cv.pan = { sx: e.clientX, sy: e.clientY, tx: cv.tx, ty: cv.ty };
      viewport.classList.add('rf-panning');
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
    }
    function startEdge(nid, e) {
      var n = findNodeIn(nid); if (!n) return;
      var p = nodeOut(n);
      cv.edge = { from: nid, x1: p.x, y1: p.y, x2: p.x, y2: p.y, target: null };
      viewport.classList.add('rf-edging');
      var tp = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      tp.setAttribute('class', 'rf-cv-tmpedge'); tp.setAttribute('data-cv', 'tmpedge');
      svg.appendChild(tp); cv.edge.el = tp;
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
      e.preventDefault();
    }
    function startMarquee(e) {
      var r = viewport.getBoundingClientRect();
      cv.marquee = { x0: e.clientX - r.left, y0: e.clientY - r.top, x1: e.clientX - r.left, y1: e.clientY - r.top };
      marqueeEl.style.display = 'block';
      marqueeEl.style.left = cv.marquee.x0 + 'px'; marqueeEl.style.top = cv.marquee.y0 + 'px';
      marqueeEl.style.width = '0px'; marqueeEl.style.height = '0px';
      if (!e.ctrlKey && !e.metaKey) { cv.selNodes = {}; cv.selEdges = {}; updateSelVisual(); }
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
    }
    function onMove(e) {
      if (cv.drag) {
        var wx = screenToWorldX(e.clientX), wy = screenToWorldY(e.clientY);
        var dx = wx - cv.drag.swx, dy = wy - cv.drag.swy;
        if (Math.abs(dx) > 2 || Math.abs(dy) > 2) cv.drag.moved = true;
        Object.keys(cv.drag.base).forEach(function (nid) {
          var b = cv.drag.base[nid]; var n = findNodeIn(nid); if (!n) return;
          n.posX = snap(b.x + dx); n.posY = snap(b.y + dy);
          var el = world.querySelector('.rf-cnode[data-nid="' + nid + '"]');
          if (el) { el.style.left = n.posX + 'px'; el.style.top = n.posY + 'px'; }
        });
        renderEdges();
      } else if (cv.pan) {
        cv.tx = cv.pan.tx + (e.clientX - cv.pan.sx); cv.ty = cv.pan.ty + (e.clientY - cv.pan.sy); applyTransform();
      } else if (cv.edge) {
        cv.edge.x2 = screenToWorldX(e.clientX); cv.edge.y2 = screenToWorldY(e.clientY);
        cv.edge.el.setAttribute('d', edgePath(cv.edge.x1, cv.edge.y1, cv.edge.x2, cv.edge.y2));
        var el = document.elementFromPoint(e.clientX, e.clientY);
        var pin = el && el.closest ? el.closest('.rf-cport.rf-in') : null;
        cv.edge.target = pin ? pin.getAttribute('data-nid') : null;
        world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot'); });
        if (pin) pin.classList.add('rf-hot');
      } else if (cv.marquee) {
        var r = viewport.getBoundingClientRect();
        cv.marquee.x1 = e.clientX - r.left; cv.marquee.y1 = e.clientY - r.top;
        var x = Math.min(cv.marquee.x0, cv.marquee.x1), y = Math.min(cv.marquee.y0, cv.marquee.y1);
        marqueeEl.style.left = x + 'px'; marqueeEl.style.top = y + 'px';
        marqueeEl.style.width = Math.abs(cv.marquee.x1 - cv.marquee.x0) + 'px';
        marqueeEl.style.height = Math.abs(cv.marquee.y1 - cv.marquee.y0) + 'px';
      }
    }
    function onUp() {
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      viewport.classList.remove('rf-panning', 'rf-edging');
      world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot'); });
      if (cv.drag) {
        if (cv.drag.moved) persistPositions(Object.keys(cv.drag.base));
        cv.drag = null;
      } else if (cv.edge) {
        var tgt = cv.edge.target;
        if (cv.edge.el && cv.edge.el.parentNode) cv.edge.el.parentNode.removeChild(cv.edge.el);
        if (tgt && tgt !== cv.edge.from) createEdgeLocal(cv.edge.from, tgt);
        cv.edge = null;
      } else if (cv.marquee) {
        finalizeMarquee(); marqueeEl.style.display = 'none'; cv.marquee = null;
      } else if (cv.pan) { cv.pan = null; }
    }
    function finalizeMarquee() {
      var x0 = Math.min(cv.marquee.x0, cv.marquee.x1), y0 = Math.min(cv.marquee.y0, cv.marquee.y1);
      var x1 = Math.max(cv.marquee.x0, cv.marquee.x1), y1 = Math.max(cv.marquee.y0, cv.marquee.y1);
      (cv.g.nodes || []).forEach(function (n) {
        if (isHidden(n.id)) return;
        var cx = n.posX + RF_CV_W / 2, cy = n.posY + RF_CV_H / 2;
        if (cx >= x0 && cx <= x1 && cy >= y0 && cy <= y1) cv.selNodes[n.id] = true;
      });
      updateSelVisual();
    }

    // ---- DOM 事件绑定 ----
    viewport.addEventListener('mousedown', onDown);
    viewport.addEventListener('wheel', function (e) { e.preventDefault(); zoomBy(e.deltaY < 0 ? 1.1 : 1 / 1.1, e.clientX, e.clientY); }, { passive: false });
    m.body.querySelector('.rf-cv-toolbar').addEventListener('click', function (e) {
      var t = e.target.closest('[data-cv]'); if (!t) return;
      var act = t.getAttribute('data-cv');
      if (act === 'view-canvas' || act === 'view-list') { cv.view = act === 'view-canvas' ? 'canvas' : 'list'; renderView(); }
      else if (act === 'zoom-in') zoomBy(1.2);
      else if (act === 'zoom-out') zoomBy(1 / 1.2);
      else if (act === 'reset') { cv.scale = 1; cv.tx = 20; cv.ty = 20; applyTransform(); }
      else if (act === 'mode-pan') { cv.mode = 'pan'; updateModeBtns(); }
      else if (act === 'mode-select') { cv.mode = 'select'; updateModeBtns(); }
      else if (act === 'new-node') rfOpenNodeModal(cv.g.id, null, reloadCanvas);
      else if (act === 'new-edge') rfOpenEdgeModal(cv.g, reloadCanvas);
      else if (act === 'group') groupSelected();
      else if (act === 'del') deleteSelected();
    });
    // 工具栏拖拽建节点：从调色板拖节点类型到画布视口，落到光标处并打开分类表单（模型/配置默认拷贝全局）。
    m.body.querySelectorAll('.rf-cv-pal-item').forEach(function (item) {
      item.addEventListener('dragstart', function (e) {
        e.dataTransfer.setData('text/plain', item.getAttribute('data-nodetype'));
        e.dataTransfer.effectAllowed = 'copy';
      });
    });
    viewport.addEventListener('dragover', function (e) {
      if (running) return;
      e.preventDefault(); e.dataTransfer.dropEffect = 'copy';
      viewport.classList.add('rf-dropping');
    });
    viewport.addEventListener('dragleave', function () { viewport.classList.remove('rf-dropping'); });
    viewport.addEventListener('drop', function (e) {
      viewport.classList.remove('rf-dropping');
      if (running) return;
      e.preventDefault();
      var type = e.dataTransfer.getData('text/plain');
      if (!type || (type !== 'start' && type !== 'middle' && type !== 'end')) return;
      var wx = screenToWorldX(e.clientX), wy = screenToWorldY(e.clientY);
      var posX = snap(wx - RF_CV_W / 2), posY = snap(wy - RF_CV_H / 2);
      rfOpenNodeModal(cv.g.id, { type: type }, reloadCanvas, { posX: posX, posY: posY });
    });
    side.addEventListener('click', function (e) {
      var t = e.target.closest('[data-cv]'); if (!t) return;
      var act = t.getAttribute('data-cv');
      if (act === 'edit-node') rfOpenNodeModal(cv.g.id, findNodeIn(t.getAttribute('data-nid')), reloadCanvas);
      else if (act === 'del-edge') delEdgeLocal(t.getAttribute('data-eid'));
      else if (act === 'toggle-group') { var gi = +t.getAttribute('data-gi'); cv.groups[gi].folded = !cv.groups[gi].folded; renderNodes(); renderEdges(); updateSide(); }
      else if (act === 'ungroup') { cv.groups.splice(+t.getAttribute('data-gi'), 1); renderNodes(); renderEdges(); updateSide(); }
    });
    paneList.addEventListener('click', function (e) {
      var t = e.target.closest('[data-rf-act]'); if (!t) return;
      var act = t.getAttribute('data-rf-act');
      var nid = t.getAttribute('data-nid'), eid = t.getAttribute('data-eid');
      if (act === 'edit-node') rfOpenNodeModal(cv.g.id, findNodeIn(nid), reloadCanvas);
      else if (act === 'del-node') delNodeLocal(nid);
      else if (act === 'new-node') rfOpenNodeModal(cv.g.id, null, reloadCanvas);
      else if (act === 'new-edge') rfOpenEdgeModal(cv.g, reloadCanvas);
      else if (act === 'del-edge') delEdgeLocal(eid);
    });

    // 用「按图单独 GET」拉最新数据：后端会对此图做拓扑自动布局（ApplyDefaultPositions），
    // 保证存量无坐标图首次打开即按布局铺开（R-78），且不依赖列表缓存里可能全为 0 的坐标。
    reloadCanvas();
  }

  // ---------- 运行 ----------
  function rfOpenRunModal(g) {
    var body = '<div class="form-group"><label>任务（task）</label><textarea id="rfRunTask" class="input" rows="3" placeholder="描述本次要做的任务…"></textarea></div>';
    if (g.mode === 'smart') body += '<div id="rfPreviewOut" class="rf-preview"></div>';
    var m = rfMakeModal('运行图：' + g.name, body, '运行');
    if (g.mode === 'smart') {
      var prevBtn = document.createElement('button');
      prevBtn.className = 'btn ghost'; prevBtn.type = 'button'; prevBtn.textContent = '智能预览';
      prevBtn.addEventListener('click', function () {
        var task = m.body.querySelector('#rfRunTask').value.trim();
        if (!task) { toast('请先填写任务', 'warn'); return; }
        api('POST', rfG(g.id) + '/smart-preview', { task: task }).then(function (d) {
          var out = m.body.querySelector('#rfPreviewOut');
          if (d.skipAll) out.innerHTML = '<span class="rf-badge st-warn">智能判断：整图跳过</span>';
          else if (d.skip && Object.keys(d.skip).length) {
            out.innerHTML = '<div class="rf-meta">将跳过以下中间节点：</div>' + Object.keys(d.skip).map(function (k) { return esc(rfNodeName(g, k)) + '：' + esc(d.skip[k]); }).join('<br>');
          } else out.innerHTML = '<span class="rf-badge st-ok">智能判断：无跳过</span>';
        }).catch(function (e) { toast((e && e.message) || '预览失败', 'err'); });
      });
      m.overlay.querySelector('.modal-foot').insertBefore(prevBtn, m.saveBtn);
    }
    m.saveBtn.addEventListener('click', function () {
      var task = m.body.querySelector('#rfRunTask').value.trim();
      if (!task) { toast('请先填写任务', 'warn'); return; }
      m.close();
      rfRunGraph(g.id, task);
    });
  }

  function rfRunGraph(gid, task) {
    api('POST', rfG(gid) + '/run', { task: task }).then(function (run) {
      toast('已触发运行', 'ok');
      rfPollRun(run.id);
    }).catch(fail);
  }

  function rfPollRun(rid) {
    if (_rfPollTimer) clearInterval(_rfPollTimer);
    _rfPollTimer = setInterval(function () {
      api('GET', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(rid))
        .then(function (d) {
          if (d.status === 'running') return;
          clearInterval(_rfPollTimer); _rfPollTimer = null;
          rfOpenRunDetail(d);
          loadReflections().catch(function () {});
        }).catch(function () {
          clearInterval(_rfPollTimer); _rfPollTimer = null;
        });
    }, 1200);
  }

  function rfFetchRun(rid) {
    api('GET', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(rid))
      .then(function (d) { rfOpenRunDetail(d); }).catch(fail);
  }

  function rfOpenRunDetail(d) {
    var html = '';
    html += '<div class="rf-run-head">';
    html += '<div>任务：' + esc(d.task || '') + '</div>';
    html += '<div>状态：' + rfStatusBadge(d.status) + ' · 模式：' + esc(d.mode || '') + '</div>';
    if (d.errorMsg) html += '<div class="rf-err">错误：' + esc(d.errorMsg) + '</div>';
    html += '<div class="rf-markers">' + rfRunMarkers(d) + '</div>';
    html += '</div>';
    html += rfFeedbackBlock(d);
    html += rfBranchChoiceBlock(d);
    html += rfSkipChoiceBlock(d);
    if (d.lastOutput) html += '<details class="rf-detail"><summary>最终产出' + (d.chosenBranch ? '（已指定分支）' : '') + '</summary><pre>' + esc(d.lastOutput) + '</pre></details>';
    html += '<div class="rf-sub-title">节点运行</div>';
    var nrs = d.nodeRuns || [];
    if (nrs.length) {
      html += '<ul class="msg-list">';
      nrs.forEach(function (nr) {
        html += '<li class="msg-item">';
        html += '<div class="mtop"><span class="rf-badge rf-b-' + esc(nr.nodeType) + '">' + rfNodeLabel(nr.nodeType) + '</span> ' + rfStatusBadge(nr.status);
        if (nr.round) html += ' <span class="mtime">第' + esc(nr.round) + '轮</span>';
        html += '</div>';
        if (nr.reflectRole) html += '<div class="mmeta">反思角色：' + esc(nr.reflectRole) + ' · 模型：' + esc(nr.reflectModel || '') + '</div>';
        var nm = rfNodeRunMarkers(nr); if (nm) html += '<div class="rf-markers-sm">' + nm + '</div>';
        if (nr.output) html += '<details class="rf-detail"><summary>输出</summary><pre>' + esc(nr.output) + '</pre></details>';
        if (nr.errorMsg) html += '<div class="rf-err">' + esc(nr.errorMsg) + '</div>';
        html += '</li>';
      });
      html += '</ul>';
    } else html += '<div class="rf-empty">无节点运行</div>';
    var rfs = d.reflections || [];
    if (rfs.length) {
      html += '<div class="rf-sub-title">反思记录</div><ul class="msg-list">';
      rfs.forEach(function (rf) {
        html += '<li class="msg-item"><div class="mtop"><span class="mrole ' + (rf.pass ? 'assistant' : 'tool') + '">' + (rf.pass ? '通过' : '不通过') + '</span> ';
        html += '<span class="mtime">第' + esc(rf.round) + '轮</span> <span class="rf-meta">' + esc(rf.role || '') + ' · ' + esc(rf.model || '') + ' · 分' + esc(rf.score || 0) + '</span></div>';
        if (rf.issues && rf.issues.length) html += '<div class="mmeta">问题：' + rf.issues.map(function (i) { return esc(i); }).join('；') + '</div>';
        if (rf.content) html += '<details class="rf-detail"><summary>原文</summary><pre>' + esc(rf.content) + '</pre></details>';
        html += '</li>';
      });
      html += '</ul>';
    }
    var m = rfMakeModal('运行详情', html, '');
    // M-5 人工反馈（赞/踩）：提交后仅刷新按钮高亮，不重开弹窗。
    m.overlay.addEventListener('click', function (e) {
      var fbBtn = e.target.closest ? e.target.closest('[data-rf-fb]') : null;
      if (fbBtn) {
        var fb = fbBtn.getAttribute('data-rf-fb');
        api('POST', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(d.id) + '/feedback', { feedback: fb })
          .then(function (r) {
            m.body.querySelectorAll('[data-rf-fb]').forEach(function (b) {
              b.classList.toggle('on', b.getAttribute('data-rf-fb') === (r.feedback || ''));
            });
            toast('已记录反馈', 'ok');
            loadReflections().catch(function () {});
          }).catch(fail);
        return;
      }
      var brBtn = e.target.closest ? e.target.closest('[data-rf-branch]') : null;
      if (brBtn) {
        var bid = brBtn.getAttribute('data-rf-branch');
        api('POST', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(d.id) + '/choose-branch', { branchNodeRunId: bid })
          .then(function () {
            toast('已指定该分支为最终产出', 'ok');
            m.close();
            api('GET', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(d.id))
              .then(function (nd) { rfOpenRunDetail(nd); }).catch(fail);
          }).catch(fail);
        return;
      }
      var skBtn = e.target.closest ? e.target.closest('[data-rf-skip]') : null;
      if (skBtn) {
        var nid = skBtn.getAttribute('data-rf-skip');
        var reason = window.prompt('跳过原因（可留空，默认「运行途中人工指定跳过」）：', '');
        if (reason === null) return; // 取消
        api('POST', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(d.id) + '/skip-node', { nodeId: nid, reason: reason })
          .then(function () {
            toast('已指定跳过，引擎到达该节点时将空跑通过', 'ok');
            m.close();
            api('GET', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(d.id))
              .then(function (nd) { rfOpenRunDetail(nd); }).catch(fail);
          }).catch(fail);
        return;
      }
    });
  }

  // M-5 人工反馈（赞/踩）区块：运行详情页轻量采纳率入口。feedback ∈ ""/up/down。
  function rfFeedbackBlock(d) {
    var fb = d.feedback || '';
    var up = fb === 'up' ? ' on' : '';
    var down = fb === 'down' ? ' on' : '';
    return '<div class="rf-feedback">' +
      '<span class="rf-fb-label">这次反思有价值吗？</span> ' +
      '<button type="button" class="btn tiny rf-fb' + up + '" data-rf-fb="up">有价值</button> ' +
      '<button type="button" class="btn tiny rf-fb' + down + '" data-rf-fb="down">无价值</button>' +
      '</div>';
  }

  // 分支人工择优（R-79）：运行存在多个「结束节点且有产出」的分支时，允许指定其一为最终产出。
  // 指定后 chosenBranch 记录被选中的 NodeRun id，运行 record 的 lastOutput 同步取该分支产出。
  function rfBranchChoiceBlock(d) {
    var nrs = (d.nodeRuns || []).filter(function (nr) { return nr.nodeType === 'end' && nr.output; });
    if (nrs.length < 2) return '';
    var chosen = d.chosenBranch || '';
    var html = '<div class="rf-branch-choice"><span class="rf-fb-label">多分支产出 · 指定一个作为最终产出：</span><span class="rf-branch-list">';
    nrs.forEach(function (nr, i) {
      var on = nr.id === chosen ? ' on' : '';
      var mark = nr.id === chosen ? ' ✓' : '';
      html += '<button type="button" class="btn tiny rf-branch' + on + '" data-rf-branch="' + esc(nr.id) + '">分支 ' + (i + 1) + mark + '</button>';
    });
    html += '</span></div>';
    return html;
  }

  // 运行中途动态调跳过（R-80）：运行进行中，对尚未开始执行且非开始/结束节点的节点，
  // 提供「跳过」入口；已动态指定跳过的节点高亮为「已指定跳过」（引擎到达时按 R-53 直通）。
  // 开始/结束节点与已开始（或已产生 NodeRun）的节点不提供入口。
  function rfSkipChoiceBlock(d) {
    if (d.status !== 'running') return '';
    var nodes = d.nodes || [];
    if (!nodes.length) return '';
    var started = {};
    (d.nodeRuns || []).forEach(function (nr) { started[nr.nodeId] = true; });
    var dyn = {};
    try { dyn = JSON.parse(d.dynamicSkips || '{}'); } catch (e) { dyn = {}; }
    var html = '<div class="rf-skip-choice"><span class="rf-fb-label">运行途中可跳过未开始的节点：</span><span class="rf-skip-list">';
    var any = false;
    nodes.forEach(function (n) {
      if (n.type === 'start' || n.type === 'end') return;
      if (started[n.id]) return; // 已开始/已跳过：引擎已处理或正在处理
      any = true;
      var on = dyn[n.id] ? ' on' : '';
      var label = dyn[n.id] ? '已指定跳过' : '跳过';
      html += '<button type="button" class="btn tiny rf-skip' + on + '" data-rf-skip="' + esc(n.id) + '">' + esc(n.taskDesc || n.name || n.id) + ' · ' + label + '</button>';
    });
    html += '</span></div>';
    return any ? html : '';
  }

  function rfDelRun(rid) {
    if (!confirm('确定删除该运行记录？')) return;
    api('DELETE', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs/' + encodeURIComponent(rid))
      .then(function () { toast('已删除', 'ok'); loadReflections().catch(function () {}); }).catch(fail);
  }
  function rfClearRuns() {
    if (!confirm('确定清空全部运行记录？')) return;
    api('DELETE', API_WORKER + '/' + encodeURIComponent(rfWid()) + '/reflections/runs')
      .then(function () { toast('已清空', 'ok'); loadReflections().catch(function () {}); }).catch(fail);
  }

  // ---------- 通用模态框（复用 .modal / .modal-box 样式）----------
  function rfMakeModal(title, bodyHtml, saveLabel) {
    var overlay = document.createElement('div');
    overlay.className = 'modal rf-modal';
    overlay.innerHTML =
      '<div class="modal-box wide">' +
      '<div class="modal-head"><span class="rf-mtitle">' + esc(title) + '</span>' +
      '<button class="x" type="button" data-rf-close aria-label="关闭">×</button></div>' +
      '<div class="modal-body">' + bodyHtml + '</div>' +
      '<div class="modal-foot"><span class="spacer"></span>' +
      (saveLabel ? '<button class="btn primary" data-rf-save type="button">' + esc(saveLabel) + '</button>' : '') +
      '<button class="btn ghost" data-rf-close type="button">关闭</button></div>' +
      '</div>';
    document.body.appendChild(overlay);
    function isTopModal(el) {
      var nodes = document.body.children;
      for (var i = nodes.length - 1; i >= 0; i--) {
        if (nodes[i] && nodes[i].classList && nodes[i].classList.contains('modal')) return nodes[i] === el;
      }
      return false;
    }
    function close() {
      if (overlay && overlay.parentNode) overlay.parentNode.removeChild(overlay);
      document.removeEventListener('keydown', onKey);
    }
    function onKey(e) { if (e.key === 'Escape' && isTopModal(overlay)) close(); }
    document.addEventListener('keydown', onKey);
    overlay.addEventListener('click', function (e) { if (e.target === overlay && isTopModal(overlay)) close(); });
    overlay.querySelectorAll('[data-rf-close]').forEach(function (b) { b.addEventListener('click', close); });
    return {
      overlay: overlay,
      body: overlay.querySelector('.modal-body'),
      close: close,
      saveBtn: overlay.querySelector('[data-rf-save]')
    };
  }

  // ---------- 初始化 ----------
  function rfInit() {
    var view = document.getElementById('reflectionView');
    if (view && !view._rfBound) { view.addEventListener('click', rfOnClick); view._rfBound = true; }
    var header = document.querySelector('.dock-acc-header[data-toggle="reflections"]');
    if (header && !header._rfBound) {
      header.addEventListener('click', function () {
        setTimeout(function () { if (rfWid()) loadReflections().catch(function () {}); }, 0);
      });
      header._rfBound = true;
    }
    // 选中员工时同步加载（包裹已存在的 window.selectWorker）。
    // 注意时序：selectWorker 内部先 resetChatState() 把 S.worker 置空，再异步 api(GET) 后才设 S.worker。
    // 因此必须在 selectWorker 返回的 Promise settle 之后（S.worker 已就绪）再 loadReflections，
    // 在同步点检查 rfWid() 永远为 null，会导致面板永远停在「请先选择员工」。
    // 另：app.js 整体包在 IIFE 内，selectWorker 是闭包局部变量，本脚本拿不到裸 selectWorker，
    // 故 app.js 已显式暴露 window.selectWorker，这里包裹的是 window 上的版本（app.js 调用点也已改走 window）。
    try {
      if (typeof window.selectWorker === 'function') {
        var _rfOrigSW = window.selectWorker;
        window.selectWorker = function () {
          var a = arguments; var r = _rfOrigSW.apply(this, a);
          function _rfTryLoad() { try { if (rfWid()) loadReflections().catch(function () {}); } catch (e) {} }
          if (r && typeof r.then === 'function') r.then(_rfTryLoad).catch(function () {});
          else _rfTryLoad();
          return r;
        };
      }
    } catch (e) {}
  }

  rfInit();
})();
