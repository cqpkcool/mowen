  // ==================================================== 分支管理弹层（#branchPop）
  //
  // 点输入框下方的分支芯片弹出，两种模式按芯片状态分流：
  //   · manage —— 仓库：搜索框 + 本地分支列表（当前打勾）+ 新建分支（建完即切）。
  //     列表读 /workspace/branches：后端直读 refs + packed-refs，零 spawn，没装 git 也列得出；
  //     检出/新建必须 git 二进制，git=false 时操作行整排禁用并说明原因（演一次「成功」不行）。
  //   · init —— 非仓库（那颗「没有可用的本地分支」说明芯片）：两步流，
  //     plan（LLM 生成 .gitignore 预览，一个字节都不写）→ 用户可编辑 → apply（init + 追加/写入
  //     .gitignore + 首次提交）。N 组四条裁定的落地：预览可编辑才落盘、已有 .gitignore 只追加、
  //     量级闸门（3000 文件 / 200MB）越线时显式警告后仍由用户拍板。
  //   · dir —— 目录芯片：当前工作目录全路径 +「在资源管理器中打开」+「切换到其他目录」
  //     （复用 DirPicker，落 POST workspace/workdir-switch）。切目录与检出分支同闸：忙时禁用。
  //
  // 三支共用一个弹层节点：branchPopMode 决定灌哪一支，谁都不另开一个常驻浮层。
  //
  // 三条既有不变量的延续：
  //   · 弹层是 #wsChips 的兄弟（在 #wsChipsWrap 里）—— host 每次刷新整段重建，子节点会被抹掉；
  //   · 「问不出来就不显示」：/workspace 端点失败时芯片本来就缺席，弹层无从打开；
  //     弹层内的错误一律就地说明，不 toast 后装作没事；
  //   · 检出会重写工作区文件：忙时（S.busy）前端禁用只是体验，后端 409 才是判据。

  var branchPopMode = '';        // '' | 'manage' | 'init' | 'dir'：弹层当前装载哪一支，'' = 收起
  var branchPopData = null;      // manage：最近一次 /workspace/branches 回包
  var branchPopErr = '';         // 最近一次就地错误（渲染在弹层底部）
  var branchPopFilter = '';      // manage：搜索框现值（重绘后要回填，否则打字被吞）
  var branchNewOpen = false;     // manage：「新建分支」那一行是否已展开成输入框
  var branchInitStage = 'idle';  // init：idle → planning → preview →(apply)→ applying
  var branchInitPlan = null;     // init：最近一次 init-plan 回包（含可编辑的预览文本）
  var branchPopBusy = false;     // 在飞请求标记：同一弹层不叠第二个请求

  function openBranchPop(mode) {
    // 整类拦在入口，而不是只靠「芯片没画所以点不到」：manage / init 两支都是 git 功能，本机没有
    // 二进制时弹出它们，用户只会看到一句报错。目录那一支（dir）不是 git 功能，照旧能开。
    // 这一道也是给以后别处新加的入口留的 —— 少一处判断就是少一个点开报错的地方。
    if (mode !== 'dir' && !gitUiOn()) return;
    if (branchPopMode === mode) { closeBranchPop(); return; }
    branchPopMode = mode;
    branchPopErr = '';
    branchPopFilter = '';
    branchNewOpen = false;
    if (mode === 'manage') {
      branchPopData = null;
      refreshBranchList();
    } else if (mode === 'init') {
      branchInitStage = 'idle';
      branchInitPlan = null;
    }
    renderBranchPop();
  }

  function closeBranchPop() {
    branchPopMode = '';
    branchPopErr = '';
    var pop = $('#branchPop');
    if (pop) { pop.classList.remove('open'); pop.innerHTML = ''; }
  }

  /** refreshBranchList 重问一次分支清单（打开弹层、检出/新建成功之后各问一次）。 */
  function refreshBranchList() {
    if (!S.worker) return;
    branchPopBusy = true;
    api('GET', API + '/' + S.worker.id + '/workspace/branches').then(function (d) {
      branchPopBusy = false;
      if (branchPopMode !== 'manage') return;   // 回包路上弹层已收起/换支：丢弃
      branchPopData = d || null;
      renderBranchPop();
    }, function (e) {
      branchPopBusy = false;
      if (branchPopMode !== 'manage') return;
      branchPopErr = (e && e.message) || '读取分支失败';
      renderBranchPop();
    });
  }

  function renderBranchPop() {
    var pop = $('#branchPop');
    if (!pop) return;
    if (!branchPopMode) { pop.classList.remove('open'); return; }
    pop.classList.add('open');
    pop.innerHTML = '';
    if (branchPopMode === 'manage') renderBranchManage(pop);
    else if (branchPopMode === 'dir') renderBranchDir(pop);
    else renderBranchInit(pop);
    if (branchPopErr) pop.appendChild(el('div', 'bp-err', branchPopErr));
  }

  // ------------------------------------------------ 分支管理一支

  function renderBranchManage(pop) {
    pop.appendChild(el('div', 'bp-title', '分支管理'));
    var d = branchPopData;
    if (!d) {
      pop.appendChild(el('div', 'bp-hint', branchPopBusy ? '正在读取分支…' : '（无数据）'));
      return;
    }
    var search = document.createElement('input');
    search.type = 'text';
    search.className = 'bp-search';
    search.placeholder = '搜索分支';
    search.value = branchPopFilter;
    search.addEventListener('input', function () {
      branchPopFilter = search.value;
      paintBranchRows(pop);
    });
    pop.appendChild(search);
    var list = el('div', 'bp-list');
    list.id = 'bpList';
    pop.appendChild(list);
    paintBranchRows(pop);
    if (!d.git) {
      // 没装 git：清单照样给（读 refs 不依赖二进制），但写操作整排禁用并说清真原因。
      pop.appendChild(el('div', 'bp-hint', '本机没有可用的 git，无法新建或切换分支；下面是只读清单。'));
      return;
    }
    var createRow = el('div', 'bp-new');
    createRow.appendChild(el('span', 'bp-new-plus', '＋'));
    createRow.appendChild(el('span', '', branchNewOpen ? '取消' : '新建分支'));
    createRow.addEventListener('click', function () {
      branchNewOpen = !branchNewOpen;
      branchPopErr = '';
      renderBranchPop();
    });
    pop.appendChild(createRow);
    // 零提交的半截仓库（上次初始化死在 init 之后、首次提交之前）：分支列表必空，而芯片上的
    // 分支名来自 HEAD 文本——用户看得见「main」却一条分支也没有。这里给回路：init 一支的
    // plan/apply 已放行零提交仓库（apply 会跳过 git init 只补清单与提交），不用删 .git 重来。
    if (!(d.branches || []).length) {
      var mend = el('button', 'bp-init-ghost', '仓库还没有提交：点这里补齐首次提交');
      mend.type = 'button';
      mend.addEventListener('click', function () {
        branchPopMode = 'init';
        branchInitStage = 'idle';
        branchInitPlan = null;
        branchPopErr = '';
        renderBranchPop();
      });
      pop.appendChild(mend);
    }
    if (branchNewOpen) {
      var row = el('div', 'bp-create-row');
      var name = document.createElement('input');
      name.type = 'text';
      name.className = 'bp-create-input';
      name.placeholder = '分支名（字母数字开头，可用 / . _ -）';
      var btn = el('button', 'bp-create-btn', '创建并切换');
      btn.type = 'button';
      btn.addEventListener('click', function () {
        var v = (name.value || '').trim();
        if (!v) { branchPopErr = '分支名不能为空'; renderBranchPop(); return; }
        submitBranchCreate(v);
      });
      row.appendChild(name);
      row.appendChild(btn);
      pop.appendChild(row);
    }
  }

  /** paintBranchRows 只重建列表段（搜索打字时不连带重画输入框，否则焦点每敲一个字符丢一次）。 */
  function paintBranchRows(pop) {
    var list = pop.querySelector('#bpList') || $('#bpList');
    if (!list) { renderBranchPop(); return; }
    var d = branchPopData;
    list.innerHTML = '';
    list.appendChild(el('div', 'bp-group', '本地分支'));
    var all = (d && d.branches) || [];
    var q = branchPopFilter.trim().toLowerCase();
    var shown = 0;
    all.forEach(function (b) {
      if (q && b.name.toLowerCase().indexOf(q) < 0) return;
      shown++;
      var r = el('div', 'bp-row' + (b.current ? ' bp-row-cur' : ''));
      r.appendChild(el('span', 'bp-row-name', b.name));
      if (b.current) r.appendChild(el('span', 'bp-check', '✓'));
      if (!b.current) {
        if (S.busy) {
          r.classList.add('bp-row-off');
          r.title = '任务运行中，切换分支会改动它正在读写的文件；等本轮结束或先停止任务。';
        } else if (d.git) {
          r.title = '点击检出到 ' + b.name;
          r.addEventListener('click', function () { submitCheckout(b.name); });
        } else {
          r.classList.add('bp-row-off');
          r.title = '本机没有可用的 git。';
        }
      } else {
        r.title = '当前分支';
      }
      list.appendChild(r);
    });
    if (!shown) list.appendChild(el('div', 'bp-hint', all.length ? '没有匹配的分支' : '没有可用的本地分支'));
  }

  function submitCheckout(name) {
    if (branchPopBusy || !S.worker) return;
    branchPopBusy = true;
    branchPopErr = '';
    api('POST', API + '/' + S.worker.id + '/workspace/checkout', { branch: name }).then(function () {
      branchPopBusy = false;
      toast('已切换到分支 ' + name, 'ok');
      loadWorkspaceChips();
      if (branchPopMode === 'manage') refreshBranchList();
    }, function (e) {
      branchPopBusy = false;
      branchPopErr = (e && e.message) || '检出失败';
      renderBranchPop();
    });
  }

  function submitBranchCreate(name) {
    if (branchPopBusy || !S.worker) return;
    branchPopBusy = true;
    branchPopErr = '';
    api('POST', API + '/' + S.worker.id + '/workspace/branch-create', { branch: name }).then(function () {
      branchPopBusy = false;
      branchNewOpen = false;
      toast('已创建并切换到 ' + name, 'ok');
      loadWorkspaceChips();
      if (branchPopMode === 'manage') refreshBranchList();
    }, function (e) {
      branchPopBusy = false;
      branchPopErr = (e && e.message) || '新建分支失败';
      renderBranchPop();
    });
  }

  // ------------------------------------------------ 初始化仓库一支（N 组四条裁定）

  function renderBranchInit(pop) {
    pop.appendChild(el('div', 'bp-title', '初始化本地仓库'));
    pop.appendChild(el('div', 'bp-hint',
      '这个工作区还不是一个有提交的 git 仓库。初始化 = git init + 生成 .gitignore + 首次提交；'
      + '忽略清单先给你过目（可编辑），确认后才写入。'));
    if (branchInitStage === 'idle') {
      var go = el('button', 'bp-init-btn', '让 AI 生成忽略清单');
      go.type = 'button';
      go.addEventListener('click', requestInitPlan);
      pop.appendChild(go);
      return;
    }
    if (branchInitStage === 'planning') {
      pop.appendChild(el('div', 'bp-hint', '正在调用模型生成忽略清单…（不写入任何文件）'));
      return;
    }
    var p = branchInitPlan;
    if (!p) { pop.appendChild(el('div', 'bp-hint', '（预览数据已失效，重新生成）')); return; }
    var stat = el('div', 'bp-stat', '目录共 ' + p.fileCount + ' 个文件、约 ' + fmtBytes(p.totalBytes)
      + (p.truncated ? '（更多未计）' : ''));
    pop.appendChild(stat);
    if (p.overGate) {
      pop.appendChild(el('div', 'bp-warn',
        '量级超过自动提议的闸门（' + p.gateFiles + ' 文件 / ' + fmtBytes(p.gateBytes)
        + '）。首次提交会把整个目录入库，确认这确实是你的项目再继续。'));
    }
    if (p.hasIgnoreFile) {
      pop.appendChild(el('div', 'bp-warn', '目录里已有 .gitignore：确认后只会在文末追加新规则，原文一字不动。'));
    }
    var ta = document.createElement('textarea');
    ta.className = 'bp-ignore-edit';
    ta.rows = 8;
    ta.value = p.gitignore;
    ta.addEventListener('input', function () { p.gitignore = ta.value; });
    pop.appendChild(ta);
    var acts = el('div', 'bp-acts');
    var again = el('button', 'bp-init-ghost', '重新生成');
    again.type = 'button';
    again.addEventListener('click', requestInitPlan);
    var apply = el('button', 'bp-init-btn', branchInitStage === 'applying' ? '正在初始化…' : '确认初始化');
    apply.type = 'button';
    if (branchInitStage === 'applying') apply.disabled = true;
    apply.addEventListener('click', requestInitApply);
    acts.appendChild(again);
    acts.appendChild(apply);
    pop.appendChild(acts);
  }

  function requestInitPlan() {
    if (branchPopBusy || !S.worker) return;
    branchPopBusy = true;
    branchPopErr = '';
    branchInitStage = 'planning';
    renderBranchPop();
    api('POST', API + '/' + S.worker.id + '/workspace/init-plan', {}).then(function (d) {
      branchPopBusy = false;
      branchInitPlan = d || null;
      branchInitStage = 'preview';
      renderBranchPop();
    }, function (e) {
      branchPopBusy = false;
      branchInitStage = 'idle';
      branchPopErr = (e && e.message) || '生成忽略清单失败';
      renderBranchPop();
    });
  }

  function requestInitApply() {
    if (branchPopBusy || !S.worker || !branchInitPlan) return;
    branchPopBusy = true;
    branchPopErr = '';
    branchInitStage = 'applying';
    renderBranchPop();
    api('POST', API + '/' + S.worker.id + '/workspace/init-apply', { gitignore: branchInitPlan.gitignore }).then(function (d) {
      branchPopBusy = false;
      closeBranchPop();
      toast('仓库已初始化并完成首次提交' + (d && d.branch ? '（分支 ' + d.branch + '）' : ''), 'ok');
      loadWorkspaceChips();
    }, function (e) {
      branchPopBusy = false;
      branchInitStage = 'preview';
      branchPopErr = (e && e.message) || '初始化失败';
      renderBranchPop();
    });
  }

  // ------------------------------------------------ 工作目录一支（打开 / 切换）

  /** renderBranchDir 目录芯片那一支。路径取自 wsChipInfo —— 与芯片同源，绝不在这儿再问一次后端。 */
  function renderBranchDir(pop) {
    var info = wsChipInfo;
    pop.appendChild(el('div', 'bp-title', '工作目录'));
    pop.appendChild(el('div', 'bp-dir-path', (info && info.dir) || '（还没问到目录）'));
    var open = el('button', 'bp-dir-btn', '在资源管理器中打开');
    open.type = 'button';
    open.title = '在本机的文件管理器里打开这个目录（服务端执行，只开不写）';
    open.addEventListener('click', openWorkspaceDir);
    pop.appendChild(open);

    var sw = el('button', 'bp-dir-btn', '切换到其他目录…');
    sw.type = 'button';
    if (S.busy) {
      // 与检出分支同一条闸：在飞轮次的读写会跟着新目录一起换了地方。
      // 前端禁用只是体验，后端 409 才是判据。
      sw.classList.add('bp-dir-off');
      sw.title = '任务运行中，切换目录会把它正在读写的文件挪走；等本轮结束或先停止任务。';
    } else {
      sw.title = '换到这个员工的工作目录；目录不存在时会先建出来';
      sw.addEventListener('click', requestWorkdirSwitch);
    }
    pop.appendChild(sw);
    pop.appendChild(el('div', 'bp-hint', '切换只影响这个员工后续任务读写的位置，不会移动或删除任何文件。'));
  }

  function openWorkspaceDir() {
    if (branchPopBusy || !S.worker) return;
    branchPopBusy = true;
    branchPopErr = '';
    api('POST', API + '/' + S.worker.id + '/files/open', { path: '.' }).then(function () {
      branchPopBusy = false;
      toast('已在资源管理器中打开', 'ok');
    }, function (e) {
      branchPopBusy = false;
      branchPopErr = (e && e.message) || '打开目录失败';
      renderBranchPop();
    });
  }

  function requestWorkdirSwitch() {
    if (branchPopBusy || !S.worker) return;
    DirPicker.open((wsChipInfo && wsChipInfo.dir) || '', function (absPath) {
      DirPicker.close();
      if (!absPath) return;
      branchPopBusy = true;
      branchPopErr = '';
      api('POST', API + '/' + S.worker.id + '/workspace/workdir-switch', { dir: absPath }).then(function (d) {
        branchPopBusy = false;
        if (S.worker) S.worker.workingDir = (d && d.dir) || absPath;
        S.fileDir = '.';
        closeBranchPop();
        toast('已切换工作目录' + (d && d.created ? '（目录是新建的）' : ''), 'ok');
        loadWorkspaceChips();
        loadFiles('.').catch(function () {});
      }, function (e) {
        branchPopBusy = false;
        branchPopErr = (e && e.message) || '切换工作目录失败';
        renderBranchPop();
      });
    });
  }

  /** fmtBytes 芯片/弹层共用的字节数人话（后端提示词里同口径的数在 Go 侧 fmtHumanBytes）。 */
  function fmtBytes(n) {
    n = Number(n) || 0;
    if (n >= 1073741824) return (n / 1073741824).toFixed(1) + ' GB';
    if (n >= 1048576) return (n / 1048576).toFixed(1) + ' MB';
    if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
    return n + ' B';
  }

  // 点弹层外任意处收起：弹层里有输入框，不能靠 blur（每敲一下都可能碰焦点）。
  document.addEventListener('click', function (ev) {
    if (!branchPopMode) return;
    var pop = $('#branchPop');
    var t = ev.target;
    // 内层处理器可能刚刚整段重画了弹层：点中的那个节点此刻已脱离文档，
    // pop.contains(游离节点) 一律为 false —— 不先排除这种情况，「＋新建分支」
    // 会在同一次派发里先展开、再被自己触发的「点外面收起」立刻关掉。
    if (t && t.nodeType === 1 && !t.isConnected) return;
    if (pop && pop.contains(t)) return;
    var chips = $('#wsChips');
    if (chips && chips.contains(t)) return;   // 点芯片自身：由芯片的 toggle 处理
    closeBranchPop();
  });
