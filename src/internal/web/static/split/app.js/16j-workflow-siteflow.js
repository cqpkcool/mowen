  // ==================================================== 招聘源的站点工作流（第 18 轮 Q-1~Q-3）
  //
  // 这一片管三件事：
  //   1. 新建工作流已改为内联（16k 的右键菜单「新建工作流」直接在右栏铺简历 + 招聘源两节点画布，
  //      不弹窗）；这一片负责这两枚节点的卡片元数据、双击属性窗的拼接与右击生成工作流。
  //   2. 简历 / 招聘源这两枚节点的**双击属性窗就是录入的地方**（用户 2026-11-05 裁定：
  //      录入走双击节点、不住页签；批次 12 回来的那三枚页签只管画布/人工审核/运行记录三格读数）。窗里的表单本体不在这片：
  //      简历那一整张表在 16h、看板那张表在 16i，这里只按节点类型把它们拼进窗体并叫各自的现读。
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

  /** 一条窗：不给 host 就盖在整个工作台之上，给 host 就只盖 host 那一块（.wf-dialog-scoped）。
   *  第四枚参数 host 是 2026-11-06 那条裁定「预览那扇窗只盖录入区」的落点：窗的尺寸跟着 host 走，
   *  不吃视口。批次 10（同日）之后录入区就是整块编辑面板，所以这扇窗外面只剩左侧工作流列表那一栏
   *  ——画布、右栏节点面板与页签条在录入区展开时本就整族退场，不是被这扇窗盖住的。
   *  用 .modal.dialog-overlay 那一档（z 10002）不是装饰：
   *  工作台本身是 .modal（z 50），少那一档就把这张窗画在它底下，点了没反应。
   *  Escape 必须 stopPropagation：bindModals 在 document 上挂了「Esc 关掉所有 .modal」，
   *  不拦的话一次 Esc 把这张窗和它背后的工作台整层一起关掉（confirmDialog 同因）。
   *  返回 { body, foot, close }；close 只收这一张。 */
  function wfDialog(title, width, bodyHtml, host) {
    var overlay = document.createElement('div');
    overlay.className = 'modal dialog-overlay' + (host ? ' wf-dialog-scoped' : '');
    overlay.hidden = false;
    var box = document.createElement('div');
    box.className = 'modal-box';
    // 有定位父级时宽度交给样式（见 23-workflow.css 那三条 scoped 规则）：这一扇窗吃的是它盖住的
    // 那一块，写死像素会在窄窗口里从父级两侧撑出去。
    if (!host) box.style.width = width + 'px';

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
    (host || document.body).appendChild(overlay);
    return { body: body, foot: foot, close: function () { overlay.remove(); } };
  }

  // ------------------------------------------------ 双击属性弹窗里的那两格（16f 各调一行）

  /** 简历 / 招聘源两枚节点的属性正文；其它类型返回空串，16f 那句拼接就不改变旧画布。
   *
   *  这两扇窗是各自那份数据的唯一录入入口：旧形状里窗上另挂一枚「上传简历并生成档案」、
   *  页签格里再挂一枚「从文档导入」，同一件事两把入口、两种落盘写法（一把带来历、一把靠继承），
   *  上一批已经收敛成一把——就是窗里那一张表。 */
  /** 这一枚节点的窗里有没有自己的录入本体（简历那张表 / 招聘源那四格加看板表）。
   *  三处都问它，判据只留一份：画不画那行重复标题、工具栏给不给那一排钮、正文分不分派。
   *  分成三处各写一遍的话，改一处就长成「标题省下了、钮还是没跟着换」那种半截形状。 */
  function wfNodePopOwnsForm(node) {
    return !!node && (node.type === 'wf_resume' || node.type === 'wf_source');
  }

  // 2026-11-07 裁定「框起来的部分不要放工具栏调整到下面来」：简历窗那一排工具钮回到录入本体里，
  // 由 16h 的 wfResumeFormHtml 拼在表最上面那条 .wf-rs-tools；这里不另挂一条拼接，免得屏上出现两排。
  // 招聘源那两枚仍在顶栏，由 16f 的 wfRenderToolbarActions 现填。
  function wfNodePopExtraHtml(node) {
    if (node.type === 'wf_resume') {
      return wfResumeFormHtml();
    }
    if (node.type === 'wf_source') {
      var cfg = node.config || {};
      var f = wfSiteFlows[node.id];
      var line = wfFlowLineText(node, f);
      return '<div class="form-group"><label>常用招聘网站</label>' +
        '<select id="wfNodeSitePreset" class="wf-boot-sel"><option value="">正在读后端那份站点清单…</option></select></div>' +
        '<div class="wf-nc-note" id="wfNodeSitePresetNote">选一家会把它的站点域名与首页网址写进下面两格，' +
        '两格照旧可以自己改；具体职位页请自己粘到「入口网址」那一格。</div>' +
        '<div class="wf-boot-grid">' +
        '<div class="form-group"><label>站点域名</label><input id="wfNodeSite" type="text" value="' + esc(cfg.site || '') + '" placeholder="zhipin.com" /></div>' +
        '<div class="form-group"><label>入口网址</label><input id="wfNodeUrl" type="text" value="' + esc(cfg.url || '') + '" placeholder="https://…"' + ' /></div>' +
        '<div class="form-group"><label>搜索关键词</label><input id="wfNodeKey" type="text" value="' + esc(cfg.keywords || '') + '" /></div>' +
        '<div class="form-group"><label>城市</label><input id="wfNodeCity" type="text" value="' + esc(cfg.city || '') + '" /></div>' +
        '</div>' +
        '<div class="wf-nc-note" id="wfNodeRoundCap">正在读盘上那份档案的「单轮上限」…</div>' +
        '<div class="wf-flow-line ' + wfFlowKind(f) + '">' + esc(line) + '</div>' +
        '<div class="wf-nc-note">这一格存的是「投哪个站」；那份在该站上真跑通过的操作序列存在后台的站点工作流表里，一个招聘源一份。' +
        '右击卡片上的输出接口选「生成工作流」去让它跑一遍。</div>' +
        // 公开职位看板那张表（boards.json）与上面这四格管的不是一件事：四格说的是「去哪个站跑序列」，
        // 这张表说的是「哪几块看板提供职位列表」。两处都住在这一枚节点的窗里，各存各的文件。
        wfBoardsFormHtml();
    }
    return '';
  }

  /** 属性正文里的控件接监听；必须在 16f 那句 box.innerHTML 之后调，否则元素还不存在。
   *  两扇窗各自的「接监听 + 现读盘上那一份」都交给宿主那一片（16h / 16i）：
   *  窗体每次重建，监听必须跟着重绑一次，现读也必须每开一次敲一次。 */
  function wfNodePopExtraBind(node) {
    if (node.type === 'wf_resume') { wfResumeFormOpen(); return; }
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
    // 看板那张表（boards.json）也住在这扇窗里：监听与现读交给 16i，窗体每次重建都要重来一遍。
    wfBoardsFormOpen();
    // 常用招聘网站那枚下拉：清单每开一次窗现读一次，窗体重建后监听要跟着重绑。
    wfSitePresetOpen(node);
    // 这一格限的是「整条工作流一轮投几家」，闸门只读档案那一份（runner_siteflow 里那条裁定）：
    // 画布上再挂一个没人读的输入框就是骗人，所以这里现读档案里的数，并把改它的那扇窗点名。
    api('GET', '/api/ai/workflows/candidate').then(function (d) {
      var row = document.querySelector('#wfNodeRoundCap');
      if (!row) return;
      var c = (d && d.candidate) || {};
      var n = (c.preferences && c.preferences.max_per_round) || 0;
      row.textContent = d && d.configured === true
        ? ('本轮上限：' + (n > 0 ? (n + ' 条') : '档案里没填，闸门按缺省 20 条') +
          '（限的是这一整条工作流一轮投几家，不是这一枚节点；改它在「简历」节点那扇窗的「投到哪为止」那一节）')
        : '本轮上限：盘上还没有档案，闸门按缺省 20 条走（双击那枚「简历」节点建一份，右击生成就用得上）。';
    }).catch(function (e) {
      var row = document.querySelector('#wfNodeRoundCap');
      if (row) row.textContent = '档案读不出来：' + ((e && e.message) || '服务未响应') + '（这一格因此没有数，别按缺省 20 条理解）';
    });
  }

  // ------------------------------------------------ 常用招聘网站的下拉（清单在后端，这里只现读）

  /** 那枚「常用招聘网站」下拉：选项整份来自 GET /api/ai/workflows/site-presets。
   *  前端绝不抄第二份站点清单——加一家只改后端 applypilot.SitePresets 一处，手抄的第二份
   *  会静默漂（16h 那条版式清单同一条理由）。
   *  选中一家把「站点域名」「入口网址」两格写成它的域名与首页，并同步进 node.config
   *  （那两格的 input 监听不会因为程序改值而触发，所以这里必须自己写一遍）。
   *  下拉只是个动作，不是那两格的镜像：随后手改域名就把下拉退回「（自己填）」——
   *  挂着某一家名字、格子里填的却是别家，那是一次谎（口径②）。 */
  function wfSitePresetOpen(node) {
    if (!document.querySelector('#wfNodeSitePreset')) return;
    var want = ((node.config || {}).site || '').trim();
    api('GET', '/api/ai/workflows/site-presets').then(function (d) {
      var row = document.querySelector('#wfNodeSitePreset');
      var note = document.querySelector('#wfNodeSitePresetNote');
      if (!row) return;
      var list = (d && d.sites) || [];
      row.innerHTML = '';
      var custom = document.createElement('option');
      custom.value = '';
      custom.textContent = '（自己填）';
      row.appendChild(custom);
      list.forEach(function (s) {
        var o = document.createElement('option');
        o.value = s.domain;
        o.textContent = s.name + ' · ' + s.domain;
        row.appendChild(o);
      });
      var hit = null;
      list.forEach(function (s) { if (s.domain === want) hit = s; });
      row.value = hit ? want : '';
      if (note) {
        if (!list.length) {
          note.textContent = '后端那份站点清单是空的（一家都没交回来），只能用「自己填」。';
        } else if (want && !hit) {
          note.textContent = '这一枚存的站点域名「' + want + '」不在常用清单里，所以显示「（自己填）」，下面两格照旧原样。';
        } else {
          note.textContent = '选一家会把它的站点域名与首页网址写进下面两格，两格照旧可以自己改；' +
            '具体职位页请自己粘到「入口网址」那一格。';
        }
      }
      row.addEventListener('change', function () {
        var picked = null;
        var v = (row.value || '').trim();
        list.forEach(function (s) { if (s.domain === v) picked = s; });
        if (!picked) return;
        if (!node.config) node.config = {};
        node.config.site = picked.domain;
        node.config.url = picked.homeUrl;
        var site = document.querySelector('#wfNodeSite');
        var url = document.querySelector('#wfNodeUrl');
        if (site) site.value = picked.domain;
        if (url) url.value = picked.homeUrl;
      });
      var siteInput = document.querySelector('#wfNodeSite');
      if (siteInput) {
        siteInput.addEventListener('input', function () {
          var cur = document.querySelector('#wfNodeSitePreset');
          if (cur) cur.value = '';
        });
      }
    }).catch(function (e) {
      // 清单读不出来不等于「没有常用网站」：那一句必须说得出病因（口径②），
      // 同时留下「自己填」这条路——下面两格本来就不依赖这份清单。
      var row = document.querySelector('#wfNodeSitePreset');
      if (row) row.innerHTML = '<option value="">（自己填）</option>';
      var note = document.querySelector('#wfNodeSitePresetNote');
      if (note) note.textContent = '站点清单读不出来：' + ((e && e.message) || '服务未响应') +
        '（这不是「没有常用网站」，是那一份没读到；下面两格照旧可以自己填）';
    });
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
      if (n.type === 'wf_resume') items = [{ act: 'profile', label: '修改简历与投递设置（双击这枚节点也是它）' }];
      if (!items.length) return;
      e.preventDefault();
      e.stopPropagation();
      mowenCtxOpen(e.clientX, e.clientY, items, function (act) {
        if (act === 'gen') wfGenerateFlow(n.id);
        if (act === 'detail') wfShowFlowDetail(n.id);
        // 录入不住页签：这枚节点的双击属性窗就是录入的地方，菜单只做「把那扇窗打开」这一件事。
        if (act === 'profile') wfOpenNodePop(n.id);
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
