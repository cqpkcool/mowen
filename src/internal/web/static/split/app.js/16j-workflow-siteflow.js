  // ==================================================== 招聘源的站点工作流（第 18 轮 Q-1~Q-3）
  //
  // 这一片管三件事：
  //   1. 新建工作流已改为内联（16k 的右键菜单「新建工作流」直接在右栏铺简历 + 招聘源两节点画布，
  //      不弹窗）；这一片只负责这两枚节点的卡片元数据与双击属性格（上传简历、录站点信息）+ 右击生成工作流。
  //   2. 简历 / 招聘源这两枚节点的卡片元数据与双击属性格（上传简历、录站点信息）。
  //   3. 右击招聘源节点 →「生成工作流」：后台让 agentloop 在那个站上真跑一遍，跑通的步骤序列
  //      按 (workflow_id, node_id) 存进 ap_site_flows；界面上用角标显示 未生成 / 生成中 / 已验证 N 步 / 失败，
  //      并把病因原样挂在 title 上（口径②：降级必须点名，这里连「还没生成」与「读不出来」都不许混）。
  //
  // 为什么单开一片而不是塞进 16f：这两枚节点连窗体带轮询要两百多行，而 16f 受仓库那条 1000 行围栏
  // （web/repo_size_fence_test.go）约束——余量由 `TestDocFrontendFenceMarginIsLive` 现量现钉，别在这里抄一份行数。
  // 分片是拼接进同一个 IIFE 的（webstatic.Read 按文件名
  // 升序拼），所以函数声明会提前提升，16f 与各分片之间能直接互调。
  //
  // 不许在这里再造第二份档案真相：简历那一格写的是 PUT /api/ai/workflows/candidate 那一份 candidate.json
  // （键名按 Candidate 的 json tag），画布上的 wf_resume 节点只存 candidateId 引用。

  // 两枚新节点的卡片分类。rf 只能取 style.css/06 里 .rf-cnode.rf-* 已有的类名（自己发明会让 --nc 失效、
  // 图标变透明）：简历借「定制简历」那枚 word-template，招聘源借「投递」那枚 e2e。
  WF_NODE_META.wf_resume = { rf: 'word-template', cat: 'chat', label: '简历', brief: '投递用的那一份简历档案' };
  WF_NODE_META.wf_source = { rf: 'e2e', cat: 'action', label: '招聘源', brief: '一个站点一份真跑通过的操作序列' };

  // 当前编辑器那条工作流的站点序列读数：node_id → siteFlowJSON 那一份对象。
  var wfSiteFlows = {};
  // 整表读不出来的病因（与「某个节点没生成过」是两件事，必须分开显示）。
  var wfFlowCause = '';
  // 本轮读数不作数的病因：node_id → 那句话。轮询超时或读数断了时缓存里那份旧读数一律作废——
  // 「重新生成」一落库就把上一份好序列覆盖成 0 步，缓存还留着「已验证 9 步」的绿色角标，
  // 那是一次「收回来」的缺半句（口径②：降级看得见，旧读数不许盖在坏读上）。
  var wfFlowStale = {};
  // 轮询句柄：一枚节点一格（node_id → setInterval 句柄），不是全局只留一枚。
  // 全局那一枚会被后点的节点抢走：第一枚还在「生成中」时右击第二枚的输出口，它的轮询当场被
  // clearInterval 掐掉，从此没人再读它的状态，角标就一直挂在「生成中」直到重新选中这条工作流——
  // 那既不是「还没生成」也不是「生成失败」，是一句没人认领的谎话（口径②：坏读必须当场收回来）。
  var wfFlowTimers = {};

  /** 一条覆盖在工作台之上的窗。用 .modal.dialog-overlay 那一档（z 10002）不是装饰：
   *  工作台本身是 .modal（z 50），少那一档就把这张窗画在它底下，点了没反应。
   *  Escape 必须 stopPropagation：bindModals 在 document 上挂了「Esc 关掉所有 .modal」，
   *  不拦的话一次 Esc 把这张窗和它背后的工作台整层一起关掉（confirmDialog 同因）。
   *  返回 { body, foot, close }；close 只收这一张。 */
  function wfDialog(title, width, bodyHtml) {
    var overlay = document.createElement('div');
    overlay.className = 'modal dialog-overlay';
    overlay.hidden = false;
    var box = document.createElement('div');
    box.className = 'modal-box';
    box.style.width = width + 'px';

    var head = el('div', 'modal-head');
    head.appendChild(document.createTextNode(title));
    var x = document.createElement('button');
    x.className = 'x';
    x.textContent = '×';
    x.addEventListener('click', function () { overlay.remove(); });
    head.appendChild(x);

    var body = el('div', 'modal-body wf-boot-body');
    body.innerHTML = bodyHtml;
    var foot = el('div', 'modal-foot wf-boot-foot');

    box.appendChild(head);
    box.appendChild(body);
    box.appendChild(foot);
    overlay.appendChild(box);
    overlay.addEventListener('click', function (e) { if (e.target === overlay) overlay.remove(); });
    overlay.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); overlay.remove(); }
    });
    document.body.appendChild(overlay);
    return { body: body, foot: foot, close: function () { overlay.remove(); } };
  }

  /** 上传简历 → 草稿（multipart，与档案页同一条路由；api() 只发 JSON，所以这里走 fetch）。 */
  function wfBootExtract(file) {
    var fd = new FormData();
    fd.append('file', file);
    return fetch('/api/ai/workflows/candidate/extract', { method: 'POST', body: fd })
      .then(function (res) {
        return res.text().then(function (txt) {
          var j = null;
          try { j = txt ? JSON.parse(txt) : null; } catch (e) { j = null; }
          if (!j) throw new Error('HTTP ' + res.status + ' 响应不是合法 JSON');
          if (j.ok !== true) throw new Error(j.message || ('HTTP ' + res.status));
          return j.data;
        });
      });
  }

  // 窗体读到的草稿 + 盘上那份的来历，拼成 PUT 的 body 用。
  var wfBootDraft = null;

  /** 把窗体这几格并进盘上那份档案再落盘。键名按 Candidate 的 json tag，别自创形状。 */
  function wfBootPutCandidate(ex, limit) {
    var base = (wfBootDraft && wfBootDraft.candidate) || {};
    var p = base.preferences || {};
    var body = {
      id: base.id || '',
      created_at: base.created_at || 0,
      status: base.status || 'active',
      updated_at: base.updated_at || 0,
      resume_path: (ex && ex.resumePath) || base.resume_path || '',
      resume_text: base.resume_text || '',
      name: wfBootVal('#wfBtReal') || base.name || '',
      email: wfBootVal('#wfBtMail') || base.email || '',
      phone: wfBootVal('#wfBtPhone') || base.phone || '',
      location: wfBootVal('#wfBtCity') || base.location || '',
      title: wfBootVal('#wfBtRole') || base.title || '',
      years_exp: base.years_exp || 0,
      skills: base.skills || [],
      preferences: {
        target_roles: p.target_roles || [],
        locations: p.locations || [],
        exclude_words: p.exclude_words || [],
        remote_ok: !!p.remote_ok,
        min_salary: p.min_salary || 0,
        min_score: p.min_score || 0,
        max_per_company: p.max_per_company || 0,
        max_per_round: p.max_per_round || 0
      }
    };
    if (ex && ex.candidate) wfBootMergeDraft(body, ex.candidate);
    var role = wfBootVal('#wfBtRole');
    if (role && body.preferences.target_roles.indexOf(role) < 0) body.preferences.target_roles.push(role);
    var city = wfBootVal('#wfBtCity');
    if (city && body.preferences.locations.indexOf(city) < 0) body.preferences.locations.push(city);
    // max_per_round 就是「每轮最多投几家」这一格的答案：投递闸门只读档案，不读画布上的 limit，
    // 两边不同值会让用户以为设了 5 结果投了 20（裁定③：旋钮加了就要真生效）。
    if (limit > 0) body.preferences.max_per_round = limit;
    return api('PUT', '/api/ai/workflows/candidate', body);
  }

  /** 模型读出的那一份填进没被用户点名的格：姓名列都填了才以用户为准，其余沿用草稿。 */
  function wfBootMergeDraft(body, c) {
    var keys = ['email', 'phone', 'location', 'title', 'name'];
    keys.forEach(function (k) { if (!body[k] && c[k]) body[k] = c[k]; });
    if (!body.resume_text && c.resume_text) body.resume_text = c.resume_text;
    if (!body.resume_path && c.resume_path) body.resume_path = c.resume_path;
    if ((!body.skills || !body.skills.length) && c.skills) body.skills = c.skills;
    if (c.years_exp && !body.years_exp) body.years_exp = c.years_exp;
    var cp = c.preferences || {};
    var pr = body.preferences;
    if ((!pr.target_roles || !pr.target_roles.length) && cp.target_roles) pr.target_roles = cp.target_roles;
    if ((!pr.locations || !pr.locations.length) && cp.locations) pr.locations = cp.locations;
    if ((!pr.exclude_words || !pr.exclude_words.length) && cp.exclude_words) pr.exclude_words = cp.exclude_words;
  }

  function wfBootVal(sel) {
    var e = document.querySelector(sel);
    return e ? (e.value || '').trim() : '';
  }

  // ------------------------------------------------ 双击属性弹窗里的那两格（16f 各调一行）

  /** 简历 / 招聘源两枚节点的属性正文；其它类型返回空串，16f 那句拼接就不改变旧画布。 */
  function wfNodePopExtraHtml(node) {
    if (node.type === 'wf_resume') {
      var cid = (node.config && node.config.candidateId) || '';
      var here = wfCandRowHtml();
      return '<div class="form-group"><label>简历档案</label>' + (cid ? ('<div class="wf-nc-body">' + esc(cid) + '</div>') :
        '<div class="wf-nc-note">还没选档案：上传一份简历就地生成，或到「求职档案」页签逐项填好再回来保存。</div>') + here + '</div>' +
        '<div class="form-group"><label>上传简历并生成档案</label>' +
        '<input id="wfNodeResumeFile" type="file" accept=".pdf,.docx,.doc,.pptx,.xlsx,.html,.htm,.txt,.md" />' +
        '<button class="btn ghost" id="wfNodeResumeGo" type="button" style="margin-top:6px">读取并生成</button>' +
        '<div class="wf-nc-note">读正文要调一次模型（十几秒）。成功后这份节点就指向那条档案，投递时发的是刚存下的那份原件。</div></div>' +
        '<button class="btn ghost" id="wfNodeResumeTab" type="button">去「求职档案」页签修改</button>';
    }
    if (node.type === 'wf_source') {
      var cfg = node.config || {};
      var f = wfSiteFlows[node.id];
      var line = wfFlowLineText(node, f);
      return '<div class="wf-boot-grid">' +
        '<div class="form-group"><label>站点域名</label><input id="wfNodeSite" type="text" value="' + esc(cfg.site || '') + '" placeholder="zhipin.com" /></div>' +
        '<div class="form-group"><label>入口网址</label><input id="wfNodeUrl" type="text" value="' + esc(cfg.url || '') + '" placeholder="https://…"' + ' /></div>' +
        '<div class="form-group"><label>搜索关键词</label><input id="wfNodeKey" type="text" value="' + esc(cfg.keywords || '') + '" /></div>' +
        '<div class="form-group"><label>城市</label><input id="wfNodeCity" type="text" value="' + esc(cfg.city || '') + '" /></div>' +
        '</div>' +
        '<div class="wf-nc-note" id="wfNodeRoundCap">正在读盘上那份档案的「单轮上限」…</div>' +
        '<button class="btn ghost" id="wfNodeProfileTab" type="button" style="margin-bottom:6px">去「求职档案」页签改「单轮上限」</button>' +
        '<div class="wf-flow-line ' + wfFlowKind(f) + '">' + esc(line) + '</div>' +
        '<div class="wf-nc-note">这一格存的是「投哪个站」；那份在该站上真跑通过的操作序列存在后台的站点工作流表里，一个招聘源一份。' +
        '右击卡片上的输出接口选「生成工作流」去让它跑一遍。</div>';
    }
    return '';
  }

  /** 简历那格附带的盘上档案摘要（只读，来自「求职档案」那条 GET）。 */
  function wfCandRowHtml() {
    return '<div class="wf-nc-note" id="wfNodeCandRow">正在读盘上的档案…</div>';
  }

  /** 属性正文里的控件接监听；必须在 16f 那句 box.innerHTML 之后调，否则元素还不存在。 */
  function wfNodePopExtraBind(node) {
    if (node.type === 'wf_resume') {
      var tab = document.querySelector('#wfNodeResumeTab');
      if (tab) tab.addEventListener('click', function () { wfCloseNodePop(); wfSwitchTab('profile'); wfLoadCandidate(); });
      var go = document.querySelector('#wfNodeResumeGo');
      if (go) go.addEventListener('click', function () { wfNodeResumeUpload(node, go); });
      api('GET', '/api/ai/workflows/candidate').then(function (d) {
        var row = document.querySelector('#wfNodeCandRow');
        if (!row) return;
        var c = (d && d.candidate) || {};
        row.textContent = d && d.configured === true
          ? ('盘上那份：' + (c.name || '（没名字）') + ' · ' + (c.title || '（没岗位）') + ' · ' + (c.resume_path ? '有原件' : '没有原件') + ' · id ' + (c.id || ''))
          : '盘上还没有档案：先上传或到「求职档案」页签建一份。';
      }).catch(function (e) {
        var row = document.querySelector('#wfNodeCandRow');
        if (row) row.textContent = '档案读不出来：' + ((e && e.message) || '服务未响应');
      });
      return;
    }
    if (node.type !== 'wf_source') return;
    var fields = [['wfNodeSite', 'site'], ['wfNodeUrl', 'url'], ['wfNodeKey', 'keywords'], ['wfNodeCity', 'city']];
    fields.forEach(function (pair) {
      var e = document.querySelector('#' + pair[0]);
      if (!e) return;
      e.addEventListener('input', function () {
        if (!node.config) node.config = {};
        node.config[pair[1]] = (e.value || '').trim();
      });
    });
    var tab2 = document.querySelector('#wfNodeProfileTab');
    if (tab2) tab2.addEventListener('click', function () { wfCloseNodePop(); wfSwitchTab('profile'); wfLoadCandidate(); });
    // 这一格限的是「整条工作流一轮投几家」，闸门只读档案那一份（runner_siteflow 里那条裁定）：
    // 画布上再挂一个没人读的输入框就是骗人，所以这里现读档案里的数，并把改它的落点给出来。
    api('GET', '/api/ai/workflows/candidate').then(function (d) {
      var row = document.querySelector('#wfNodeRoundCap');
      if (!row) return;
      var c = (d && d.candidate) || {};
      var n = (c.preferences && c.preferences.max_per_round) || 0;
      row.textContent = d && d.configured === true
        ? ('本轮上限：' + (n > 0 ? (n + ' 条') : '档案里没填，闸门按缺省 20 条') + '（限的是这一整条工作流一轮投几家，不是这一枚节点）')
        : '本轮上限：盘上还没有档案，闸门按缺省 20 条走（右击「招聘源」生成前先在「求职档案」建一份）。';
    }).catch(function (e) {
      var row = document.querySelector('#wfNodeRoundCap');
      if (row) row.textContent = '档案读不出来：' + ((e && e.message) || '服务未响应') + '（这一格因此没有数，别按缺省 20 条理解）';
    });
  }

  /** 节点上直接上传简历：读草稿 → 与盘上那份合并落盘 → 把 candidateId 写进这一枚节点，并重画属性窗。
   *  必须合并而不是直发草稿：extract 那条路由抹掉了草稿的 id（后端不许模型编身份），
   *  直接 PUT 就等于另建一个人，库里那些投递记录还挂在旧 id 上（去重与每家上限会从头再来）。 */
  function wfNodeResumeUpload(node, btn) {
    var input = document.querySelector('#wfNodeResumeFile');
    var f = input && input.files && input.files[0];
    if (!f) { toast('先选一份简历文件', 'err'); return; }
    btn.disabled = true;
    api('GET', '/api/ai/workflows/candidate')
      .then(function (d) { wfBootDraft = d || {}; return wfBootExtract(f); })
      .then(function (got) { return wfBootPutCandidate(got, 0); })
      .then(function (saved) {
        var sc = (saved && saved.candidate) || saved || {};
        if (!node.config) node.config = {};
        node.config.candidateId = sc.id || '';
        wfOpenNodePop(node.id);
        toast('档案已生成，节点已指向它', 'ok');
      })
      .catch(function (e) {
        // 后端点名了坏在哪一环（格式不支持 / 正文是空的 / 模型没配）。这里只转述，不猜。
        toast('生成失败：' + ((e && e.message) || '服务未响应'), 'err');
      })
      .then(function () { btn.disabled = false; });
  }

  // ------------------------------------------------ 右击输出接口：生成 / 轮询 / 角标

  /** 给画布挂右键菜单。只有简历 / 招聘源两枚节点有条目，其余类型保持「右键没菜单」。 */
  function wfBindNodeMenu(box) {
    box.oncontextmenu = function (e) {
      var card = e.target.closest ? e.target.closest('.rf-cnode') : null;
      if (!card) return;
      var n = wfNodeById(card.getAttribute('data-nid'));
      if (!n) return;
      var items = [];
      if (n.type === 'wf_source') items = [{ act: 'gen', label: wfGenLabel(n) }, { act: 'detail', label: '查看这一份站点工作流' }];
      if (n.type === 'wf_resume') items = [{ act: 'profile', label: '去「求职档案」页签修改' }];
      if (!items.length) return;
      e.preventDefault();
      e.stopPropagation();
      mowenCtxOpen(e.clientX, e.clientY, items, function (act) {
        if (act === 'gen') wfGenerateFlow(n.id);
        if (act === 'detail') wfShowFlowDetail(n.id);
        if (act === 'profile') { wfSwitchTab('profile'); wfLoadCandidate(); }
      });
    };
  }

  /** 菜单第一行的文案：生成中不许说成「生成」（点了也不会重跑，要说清是谁在跑）。 */
  function wfGenLabel(n) {
    var f = wfSiteFlows[n.id];
    if (f && f.status === 'generating') return '正在生成（已提交给员工跑，别重复点）';
    if (f && f.driftCause) return '重新生成工作流（' + clipText(f.driftCause, 30) + '）';
    if (f && f.status === 'ready') return '重新生成工作流（已验证 ' + f.stepCount + ' 步）';
    if (f && f.status === 'failed') return '重新生成工作流（上次失败：' + clipText(f.cause, 24) + '）';
    return '生成工作流';
  }

  function clipText(s, n) {
    s = s || '';
    return s.length > n ? s.slice(0, n) + '…' : s;
  }

  /** 右击「生成工作流」：把这一枚节点的入口网址 + 关键词 + 那份简历交给后台，由 agentloop 在那个站上真跑一遍。 */
  function wfGenerateFlow(nid) {
    if (!wfEdit || !wfEdit.id) { toast('先保存这条工作流，才能给它生成站点操作序列（后台按工作流 id 存那一份序列）', 'err'); return; }
    var n = wfNodeById(nid);
    if (!n) return;
    api('POST', '/api/ai/workflows/' + wfEdit.id + '/nodes/' + nid + '/generate', {}).then(function (f) {
      wfSiteFlows[nid] = f;
      wfFlowLineSet(nid, f);
      wfPaintFlowBadges();
      wfPollFlow(nid, wfEdit.id);
      toast('已交给员工 ' + (wfEdit.workerId || '（未绑定）') + ' 去「' + (f.site || '') + '」跑一遍，跑通的步骤会存成这一份序列', 'ok');
    }).catch(function (e) {
      // SITE_FLOW_UNAVAILABLE（表没建成）与 400（网址没填 / 不是招聘源节点）都照原文点名，绝不写成「生成失败请重试」。
      toast('没开始生成：' + ((e && e.message) || '服务未响应'), 'err');
    });
  }

  /** 收掉某一枚节点自己的轮询：只动 wfFlowTimers[nid] 那一格，别的节点正在生成的一律不碰。
   *  句柄一收就顺手删键：留着旧句柄，同一枚节点下次重新生成会把两个 interval 叠在一起跑。 */
  function wfPollStop(nid) {
    var t = wfFlowTimers[nid];
    if (t) { clearInterval(t); }
    delete wfFlowTimers[nid];
  }

  /** 整表收：切工作流（或关掉编辑器）时把所有在跑的轮询一次清干净。
   *  这一步不能省：轮询打的是旧 wfId 的接口，工作流都换了还在后台一轮一轮吃请求。 */
  function wfPollStopAll() {
    Object.keys(wfFlowTimers).forEach(function (k) { clearInterval(wfFlowTimers[k]); });
    wfFlowTimers = {};
  }

  /** 轮询那一条：状态离开 generating 就收；每 3 秒一次，最多 200 次（十分钟）。
   *  每枚节点各占一格句柄（wfFlowTimers[nid]），所以同一条工作流上可以有两枚招聘源同时在生成。
   *  守卫写在闭包里：切到别的工作流或关掉编辑器时 wfEdit 变了，旧轮询必须自己停，不许继续吃请求。 */
  function wfPollFlow(nid, wfId) {
    wfPollStop(nid);
    delete wfFlowStale[nid];
    var left = 200;
    wfFlowTimers[nid] = setInterval(function () {
      if (!wfEdit || wfEdit.id !== wfId) { wfPollStop(nid); return; }
      if (--left < 0) {
        wfPollStop(nid);
        wfFlowStale[nid] = '生成还没结束（等了十分钟，界面不再轮询；后台若还能写库会照样落库，若落库失败重开本工作流会显示为失败并点名病因，不会谎称在生成）';
        delete wfSiteFlows[nid];
        wfFlowLineSet(nid, null, wfFlowStale[nid]); wfPaintFlowBadges(); return;
      }
      api('GET', '/api/ai/workflows/' + wfId + '/nodes/' + nid + '/site-flow').then(function (f) {
        if (f && f.found === false) {
          // 库里那一行真没了：旧缓存必须跟着清，不然角标会一直挂着一份已经不存在的「已验证」。
          delete wfSiteFlows[nid];
          wfFlowLineSet(nid, null, f.cause || '还没生成出来'); wfPaintFlowBadges(); return;
        }
        wfSiteFlows[nid] = f;
        wfFlowLineSet(nid, f);
        wfPaintFlowBadges();
        if (f.status !== 'generating') {
          wfPollStop(nid);
          if (f.status === 'ready') toast('这份序列已验证：' + f.stepCount + ' 步（站点 ' + (f.site || '') + '）', 'ok');
          else toast('这一轮没跑通：' + (f.cause || '后台没给原因'), 'err');
        }
      }).catch(function (e) {
        wfPollStop(nid);
        wfFlowStale[nid] = '读数断了：' + ((e && e.message) || '服务未响应') + '（后台那一轮还在跑，落库不受影响）';
        delete wfSiteFlows[nid];
        wfFlowLineSet(nid, null, wfFlowStale[nid]); wfPaintFlowBadges();
      });
    }, 3000);
  }
  /** 现读这条工作流上所有招聘源的适配结果。整表读不出来时记病因，节点上显示的那行字要能说「不是还没生成」。 */
  function wfLoadSiteFlows(wfId) {
    wfSiteFlows = {};
    wfFlowStale = {};
    wfFlowCause = '';
    wfPollStopAll();
    if (!wfId) return Promise.resolve(null);
    return api('GET', '/api/ai/workflows/' + wfId + '/site-flows').then(function (d) {
      (d && d.siteFlows || []).forEach(function (f) { wfSiteFlows[f.nodeId] = f; });
      wfFlowCause = (d && d.cause) || '';
      wfPaintFlowBadges();
      return d;
    }).catch(function (e) {
      wfFlowCause = '站点工作流读不出来：' + ((e && e.message) || '服务未响应');
      wfPaintFlowBadges();
      return null;
    });
  }

  /** 卡片角标：只在招聘源节点上加，未生成也显出来（用户得知道这一枚还没适配）。 */
  function wfPaintFlowBadges() {
    var box = document.querySelector('#wfCanvas');
    if (!box) return;
    box.querySelectorAll('.rf-cnode[data-node-type="wf_source"]').forEach(function (card) {
      var nid = card.getAttribute('data-nid');
      var f = wfSiteFlows[nid];
      // 本轮读数断了（超时 / 读数失败）时缓存那份旧读数不作数，红档顶上并写清是哪一种断法。
      var st = wfFlowStale[nid];
      var old = card.querySelector('.wf-flow-badge');
      if (old) old.remove();
      var b = document.createElement('span');
      b.className = 'wf-flow-badge ' + (st ? 'bad' : wfFlowKind(f));
      b.textContent = st ? '读数断了' : wfFlowBadgeText(f);
      if (wfFlowCause && !f && !st) b.textContent = '读不出来';
      b.title = st || wfFlowBadgeTitle(nid, f);
      card.appendChild(b);
    });
  }
  function wfFlowBadgeText(f) {
    if (!f) return '未生成';
    // 步骤读不出来排在最前：库里那一行照旧写着 ready，可这一枚的序列此刻一步都读不出，
    // 让它走到下面那一支就会显成绿色的「已验证 0 步」。
    if (f.stepsCause) return '步骤读不出来';
    if (f.driftCause) return '指向待核对';
    if (f.status === 'generating') return '生成中';
    if (f.status === 'ready') return '已验证 ' + f.stepCount + ' 步';
    if (f.status === 'failed') return '失败';
    return f.status;
  }
  function wfFlowBadgeTitle(nid, f) {
    if (wfFlowCause && !f) return wfFlowCause + '（这不是「还没生成」，是现在读不出来）';
    if (f && f.stepsCause) return f.stepsCause + '（这不是「没生成」，也不是「只有 0 步」：重新生成一份才能用）';
    if (!f) return '这个招聘源还没生成工作流：右击卡片上的输出接口选「生成工作流」';
    if (f.cause) return f.cause;
    // 鼠标停上去要能读出到底改了哪一格（新旧两个值都在后台那句话里），不是只说一句「待核对」。
    if (f.driftCause) return f.driftCause + '（这一轮这一枚一步都不会回放）';
    if (f.status === 'ready') return '入口 ' + (f.url || '') + '；跑通于 ' + new Date(f.provenAt).toLocaleString() + '，回放成功 ' + (f.runCount || 0) + ' 次';
    return '正在让 agentloop 在这个站上跑一遍';
  }
  function wfFlowKind(f) {
    if (!f) return 'none';
    // 坏读那一行不许吃 ok 那一档：红色与「失败」同形，但绝不与「已验证」同形。
    if (f.stepsCause) return 'bad';
    // 指向核对不过一律是 stale：库里那一行照旧写着 ready，界面上却不许再显「已验证」那一档。
    if (f.driftCause) return 'stale';
    if (f.status === 'ready') return 'ok';
    if (f.status === 'failed') return 'bad';
    if (f.status === 'generating') return 'busy';
    return 'none';
  }
  /** 属性弹窗里那一行状态读数（弹窗已开着时轮询直接更新它，不重开窗，免得用户正在打字被刷掉）。 */
  function wfFlowLineText(node, f) {
    if (wfFlowCause && !f) return wfFlowCause;
    if (!f) return '这一份还没生成：右击卡片上的输出接口选「生成工作流」。';
    if (f.status === 'generating') return '正在生成：agentloop 正在这个站上真跑一遍（不动它，跑完自动更新）。';
    if (f.status === 'failed') return '上次没跑通：' + (f.cause || '后台没给原因');
    // 坏读那一行排在「已验证」之前：属性窗那三个读数（步数 / 回放次数 / 职位入口）此刻全是 0 或空，
    // 报出来就是把一次坏读说成一份「很短但已验证」的序列。
    if (f.stepsCause) return f.stepsCause + '——这一轮的步数、回放次数都报不出来；右击那枚输出接口重新生成一份才能用。';
    // 这一句排在「已验证」之前：库里那行还是 ready，属性窗却不能再报那三个读数（口径②：退化看得见）。
    if (f.driftCause) return f.driftCause + '——这一轮这一枚一步都不会回放；右击它右侧那枚输出接口重新生成，跑通后这行自己变回「已验证 N 步」。';
    return '已验证 ' + f.stepCount + ' 步，回放成功 ' + (f.runCount || 0) + ' 次（职位入口 ' + (f.jobUrl || '—') + '）';
  }
  function wfFlowLineSet(nid, f, forceText) {
    var line = document.querySelector('.wf-flow-line');
    if (!line) return;
    var n = wfNodeById(nid);
    if (!n) return;
    line.textContent = forceText || wfFlowLineText(n, f);
    line.className = 'wf-flow-line ' + wfFlowKind(f);
  }

  /** 查看那一份序列：逐步列出（工具 + 干什么 + 参数），让用户能核对它到底在这个站上点了什么。
   *  存在性一律现问接口，不拿 wfSiteFlows 当判据：那张表空着只说明「这一轮整表没读到」，不说明
   *  「这一份不存在」——短路就把一次坏读说成「还没生成」。
   *  这一路只有三档：交出整份／found:false 说「还没生成」／单行读坏了自己上 500（落到下面那句 catch）。
   *  列表回包才带得出的 stepsCause 不在这里冒出来：那一行的步骤解析不出来时，单行压根不交出这一行，
   *  在这儿补一支分支就是拿一条永远走不到的路冒充覆盖（真坏读的形状由角标与属性窗那一族钉）。 */
  function wfShowFlowDetail(nid) {
    api('GET', '/api/ai/workflows/' + wfEdit.id + '/nodes/' + nid + '/site-flow').then(function (d) {
      if (d && d.found === false) { toast(d.cause || '这个招聘源还没生成过工作流（右击节点上的输出接口选「生成工作流」）', 'err'); return; }
      var steps = d.steps || [];
      var rows = steps.map(function (s, i) {
        var args = s.args ? Object.keys(s.args).map(function (k) { return k + '=' + clipText(String(s.args[k]), 40); }).join(' ') : '';
        return '<tr><td>' + (i + 1) + '</td><td>' + esc(s.tool) + '</td><td>' + esc(s.summary || '') + '</td><td class="wf-flow-args">' + esc(args) + '</td></tr>';
      }).join('');
      var dd = wfDialog('站点工作流 · ' + (d.site || '') + '（' + d.status + '）', 720,
        '<div class="wf-nc-note">' + esc(d.cause || ('入口 ' + (d.url || '') + ' · 职位 ' + (d.jobUrl || '—') + ' · 简历 ' + (d.resumePath || '—'))) + '</div>' +
        // 步骤表里那几步的 url / 选择器是那次跑通时记下的原值；这一句要说清它已不对应节点现在指的站。
        (d.driftCause ? ('<div class="wf-flow-line stale">' + esc(d.driftCause) + '（这一轮这一枚一步都不会回放）</div>') : '') +
        '<table class="wf-flow-steps"><thead><tr><th>#</th><th>工具</th><th>这一步</th><th>参数</th></tr></thead><tbody>' +
        (rows || '<tr><td colspan="4">（这份序列一步都没记下来）</td></tr>') + '</tbody></table>');
      dd.foot.appendChild(mkBtn('关闭', 'btn ghost', function () { dd.close(); }));
    }).catch(function (e) {
      toast('读不出来：' + ((e && e.message) || '服务未响应'), 'err');
    });
  }
