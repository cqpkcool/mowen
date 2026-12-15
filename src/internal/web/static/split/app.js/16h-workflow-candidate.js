  // ==================================================== 简历节点的属性窗（档案里的 resume_data）
  //
  // 这扇窗管的是「简历本身 + 这一份简历怎么投」：一份结构化正文（resume_data）的录入、预览与下载，
  // 外加投递引擎每轮现读的那几道闸门。宿主是画布上那枚「简历」节点**双击出来的属性窗**，
  // 不是编辑区的页签格（用户 2026-11-05 裁定：「把 tab 页都去了，录入用双击节点来录入对应数据」，
  // 批次 12 只把画布/人工审核/运行记录那三格读数换回页签，录入这一半一个字没动，
  // 版式照同一批给的那张「入职信息登记」：实心分节色块 + 整宽三列 + 带表头与序号的行表）。
  // 它补的是这一族从头到尾缺的那半环——candidate.json 一直只有读者、没有写者，界面上那句
  // 「请在 <数据根>/applypilot/candidate.json 配置 AI 求职员工档案」等于是让用户手抄一份 JSON。
  // 现在的链路是：按表顶那一枚「从文档导入 · AI 抽取」（文件口藏在它后面）选一份简历文档
  // → 选完当场上传、按钮转圈且不可点 → 后端读正文并交一次模型出草稿 → 草稿填进这张表
  // → 人核对后按顶栏「保存」才落盘 → 下一轮自动投递现读它（workflow.CandidateSource，不必重启）；
  // 同一份数据还能按版式渲染预览、导出 Word/PDF。手抄录入照旧，导入只是把表先填好。
  //
  // 字段集只收简历本身要的那几栏（身份证 / 婚姻 / 政治面貌一类登记表格字段一律不做，
  // 同一天的裁定「纯简历字段」）。投递那几键与简历同出一源（同一份 candidate），
  // 所以也住这扇窗、共用一枚保存钮：窗里没有「只存一半」的第二把出口。
  //
  // 出口分两处，这一片只把回包画上去，判定都不在这：
  //   - 读与写在 handler/workflow_candidate_handler.go（GET/PUT candidate、POST candidate/extract）；
  //   - 版式清单 / 预览 / 导出在 handler/workflow_candidate_resume.go（GET themes、POST preview、POST export）。
  // 失败要把服务端那句病因写在工具栏下方那一格（#wfSaveHint，整块面板唯一的读数落点）、并清掉屏上的
  // 旧读数（与 16g 审核队列同一口径）。2026-11-06 批次 13 起录入表顶上那条常驻状态行已经退役：
  // 缺哪几项由按「保存」与「立即运行」那一刻说，不再天天挂在表上。
  // 绝不拿空对象把「没读出来」画成「这份简历是空的」——后者会诱导用户覆盖一份本来还能救的档案。

  // 档案格的来历：id / created_at / status / resume_path / resume_text 都不在这张表里（表只管可编辑的那几格），
  // 但保存时必须原样带回去。换了 id 等于另建一个员工，而库里那些投递记录还挂在旧 id 上
  // （去重与「每家上限」都会当成新人从头再来）；丢了 resume_path 则定制与真投递再也发不出那份原件。
  // resume_text 更要带：它是定制步骤唯一的依据（无正文时只能拿 docproc 重读原件，而 .md/.txt 没读者），
  // 保存是它落盘的唯一机会。漏带的话，第一次建档案时后端那条「留空沿用盘上那一份」无源可沿
  // （prev 还是 nil），于是定制步骤只能拿 docproc 重读原件——而注册表压根没有 .md/.txt 的读者
  // （extract 那一支是按纯文本特判读的），症状是每一轮「定制 0」加一句「简历原件读不出来」。
  var wfCandMeta = { id: '', createdAt: 0, status: '', updatedAt: 0, resumePath: '', resumeText: '' };
  // wfRs 是盘上（或草稿）那份 resume_data 的原样副本：这一页只覆盖自己认的那四条路径
  // （basic / experience / customData['教育经历'] / selfEvaluationContent），其余键（项目经历、技能正文、
  // 版式自己的 globalSettings……）一个字都不动。前端另抄一份「完整简历形状」当唯一真相，
  // 就会与 render.ResumeRenderData 长成长成两把尺——模板那边以后加一栏，这里保存时先把它抹掉。
  var wfRs = {};
  // 两张行表的本地副本：列的键名只在这一片出现（title/subtitle/dateRange/description 与
  // company/position/date/details），它们必须与 render.go 里那两只结构体的 json tag 逐字相同。
  var wfRsEdu = [];
  var wfRsExp = [];
  var wfRsTheme = '';
  var wfCandBusy = false;

  // 窗里这几枚钮每次开窗都要重绑：#wfNodePopBody 每次双击整块重建，旧元素连同旧监听一起没了。
  // 留着「绑过一次就不再来」的守卫，第二次开窗得到的就是一窗没有监听的死控件（点了没反应）。
  function wfBindCandidate() {
    wfCandOn('#wfCandReload', wfLoadCandidate);
    wfCandOn('#wfCandExtract', wfCandPickFile);
    var fi = $('#wfCandFile');
    if (fi) fi.addEventListener('change', wfCandUpload);
    wfCandOn('#wfRsEduAdd', function () { wfRsAddRow('edu'); });
    wfCandOn('#wfRsExpAdd', function () { wfRsAddRow('exp'); });
    wfCandOn('#wfRsPreview', wfRsOpenPreview);
    wfCandOn('#wfRsDocx', function () { wfRsExport('docx'); });
    wfCandOn('#wfRsPdf', function () { wfRsExport('pdf'); });
    var th = $('#wfRsTheme');
    if (th) th.addEventListener('change', function () {
      wfRsTheme = th.value || '';
      // 换版式只在预览窗开着时重画：窗没开就不敲后端，更不会凭空弹一扇窗盖住这一格。
      if (wfRsFrameEl()) wfRsPreview();
    });
  }

  function wfCandOn(sel, fn) {
    var e = $(sel);
    if (e) e.addEventListener('click', fn);
  }

  /** 这扇窗的整张表单（含投递那几键与它们各自的闸门）。
   *
   *  版式照用户 2026-11-05 给的那张「入职信息登记」，而且是照它整屏铺开：
   *   - 分节是一枚实心色块 tab，坐在一条整宽下划线上，右侧三道斜纹补足那一条；
   *   - 字段一律三列等宽、标签在格子正上方；长说明从标签里挪到节标题下面那一行 hint
   *     （对照图里「从最高学历填起」那一行）——标签里塞括号会让三列各自长短不齐；
   *   - 两张行表带表头行与序号列，「＋ 添加」排在表格下方（参照图也是这个次序）。
   *  预览不再占右边那一栏：它改成点「预览成稿」弹出的一扇只读窗（同一天的裁定
   *  「点击弹出一个窗体来预览」）。这张表因此吃满录入区的宽度，三列各有一大截地皮，
   *  不必再把标签缩成一坨——那正是上一版「丑」的成因。
   *  投递那几节排在简历那几栏之后，同一扇窗、同一枚保存钮。
   *  行表里的行由 wfRenderRsRows 现画（经历条数来自回包），这里只给落点。 */
  function wfResumeFormHtml() {
    // 顶上那四条常驻读数（状态行 / 指向核对 / 缺哪几项 / 预览回执）已于 2026-11-06 批次 13 整族删除——
    // 用户框着它们说「这些内容都不要，在保存的时候提示，执行时提示」。话一句没丢，只是改在事件那一刻
    // 落到工具栏下方那一格（16f 的 wfShowHint）。工具钮的落点又改过一次：批次 13 跟着搬进顶栏，
    // 2026-11-07 用户框着那一排判「框起来的部分不要放工具栏调整到下面来」，于是它们回到录入区，
    // 坐在 .wf-rs 顶部这一行里——仍是同一枚构造器 wfResumeToolbarHtml、同一批 id，监听照旧按 id 接。
    return '<div class="wf-rs">' +
      '<div class="wf-rs-tools">' + wfResumeToolbarHtml() + '</div>' +
      '<div class="wf-rs-sec"><span class="wf-rs-tab">基本信息</span><span class="wf-rs-rule"></span></div>' +
      '<div class="wf-rs-grid">' +
      '<label class="wf-rs-field"><span>姓名</span><input id="wfRsName" type="text" maxlength="60" /></label>' +
      '<label class="wf-rs-field"><span>头衔</span><input id="wfRsTitle" type="text" maxlength="80" /></label>' +
      '<label class="wf-rs-field"><span>邮箱</span><input id="wfRsEmail" type="text" maxlength="120" /></label>' +
      '<label class="wf-rs-field"><span>电话</span><input id="wfRsPhone" type="text" maxlength="40" /></label>' +
      '<label class="wf-rs-field"><span>常居城市</span><input id="wfRsLocation" type="text" maxlength="60" /></label>' +
      '</div>' +
      '<div class="wf-rs-sec"><span class="wf-rs-tab">教育经历</span><span class="wf-rs-rule"></span></div>' +
      '<div class="wf-rs-hint">从最高学历填起，一条一行。</div>' +
      '<div class="wf-rs-table" id="wfRsEduRows"></div>' +
      '<button class="wf-rs-add" id="wfRsEduAdd" type="button">＋ 添加</button>' +
      '<div class="wf-rs-sec"><span class="wf-rs-tab">工作经历</span><span class="wf-rs-rule"></span></div>' +
      '<div class="wf-rs-hint">从最近的一份填起；每行下面那条长格写这一段干了什么，一行一条。</div>' +
      '<div class="wf-rs-table" id="wfRsExpRows"></div>' +
      '<button class="wf-rs-add" id="wfRsExpAdd" type="button">＋ 添加</button>' +
      '<div class="wf-rs-sec"><span class="wf-rs-tab">个人优势</span><span class="wf-rs-rule"></span></div>' +
      '<textarea class="wf-rs-text" id="wfRsSummary" rows="4" ' +
      'placeholder="一段话讲清你最硬的几条经验（简历上「个人优势 / 自我评价」那一栏）"></textarea>' +
      '<div class="wf-rs-sec"><span class="wf-rs-tab">找什么样的工作</span><span class="wf-rs-rule"></span></div>' +
      '<div class="wf-rs-hint">一格写多项就用逗号隔开（中英文逗号都收）；「排除词」是命中即跳过，' +
      '「目标职位」是抓取按它搜。</div>' +
      '<div class="wf-rs-grid">' +
      '<label class="wf-rs-field"><span>目标职位</span><input id="wfCandRoles" type="text" /></label>' +
      '<label class="wf-rs-field"><span>可接受城市</span><input id="wfCandLocs" type="text" /></label>' +
      '<label class="wf-rs-field"><span>排除词</span><input id="wfCandExclude" type="text" /></label>' +
      '<label class="wf-rs-field"><span>技能标签</span><input id="wfCandSkills" type="text" /></label>' +
      '<label class="wf-rs-field"><span>工作年限</span><input id="wfCandYears" type="number" min="0" max="60" step="1" /></label>' +
      '<label class="worker-check wf-cand-check"><input type="checkbox" id="wfCandRemote" /> <span>接受远程</span></label>' +
      '</div>' +
      '<div class="wf-rs-sec"><span class="wf-rs-tab">投到哪为止</span><span class="wf-rs-rule"></span></div>' +
      '<div class="wf-rs-hint">写 0 都按后台缺省；「自动投阈值」是匹配分到此为止才允许机器代发。</div>' +
      '<div class="wf-rs-grid">' +
      '<label class="wf-rs-field"><span>最低年薪（元）</span><input id="wfCandMinSalary" type="number" min="0" step="1000" /></label>' +
      '<label class="wf-rs-field"><span>自动投阈值（0~1）</span><input id="wfCandMinScore" type="number" min="0" max="1" step="0.05" /></label>' +
      '<label class="wf-rs-field"><span>每家上限（份）</span><input id="wfCandMaxCompany" type="number" min="0" step="1" /></label>' +
      '<label class="wf-rs-field"><span>单轮上限（条）</span><input id="wfCandMaxRound" type="number" min="0" step="1" /></label>' +
      '</div>' +
      '<div class="wf-cand-note">上面这两节改的是<b>怎么投</b>，与简历长什么样无关：' +
      '它们与简历共用这一枚「保存」——一次落盘，不存在「只存了一半、另一半被旧值盖掉」的那种中间态。</div>' +
      '<div class="wf-cand-path" id="wfCandPath" hidden></div>' +
      '</div>';
  }

  /** 简历窗自己那一排工具（由 wfResumeFormHtml 现填进录入区顶部那条 .wf-rs-tools）。
   *
   *  这一排的落点换过三版：原先住在录入表里，2026-11-06 批次 13 按「按钮都放到工具栏」搬进顶栏
   *  #wfToolbarNode，2026-11-07 用户框着那一整排判「框起来的部分不要放工具栏调整到下面来」，
   *  于是又回到表里——只是这次坐在表最上面、工具栏以下，不再是底带。名字沿用「Toolbar」是因为它
   *  本身仍是一条按钮带，宿主已经不是顶栏；分派那一步（16f 的 wfRenderToolbarActions）不再调它。
   *  批次 14 收一刀：这一族只剩顶栏那一枚「保存」，这里只留不落盘的那几枚。上一版这里挂着
   *  一枚「保存简历」，与它并排那枚又叫「保存」——两个钮抢一件事，用户看着就是懵逼（原话
   *  「这个不是一个简历，编辑保存吗？搞两个保存不管是业务逻辑还是用户来用都要懵逼」）。
   *  盘上那两份（candidate.json 与 graph_json 里那枚 candidateId 引用）是真的，但写法见 16f 的 wfSave：
   *  一次点击按顺序写完，不再要用户按两下。留下的这几枚都不落盘——「重新读取」反过来拿盘上那份盖掉表，
   *  「从文档导入 · AI 抽取」也只把服务端那份草稿填进表，落盘仍要再按顶栏「保存」。
   *  id 一个没改：wfBindCandidate 仍按 id 接监听，元素住在录入区里也一样找得到。 */
  function wfResumeToolbarHtml() {
    // 「选择文件」与「从文档导入 · AI 抽取」合并成后面那一枚按钮（用户 2026-11-07 裁定）：
    // 文件口藏在按钮背后，按按钮只负责把选择器点开；选完由 change 那一步当场上传、交给 AI 转数据。
    // 屏上因此只有一枚导入按钮，按钮在途期间转圈且 disabled，不会起第二条链。
    return '<input type="file" id="wfCandFile" class="wf-rs-file" hidden ' +
      'accept=".pdf,.docx,.doc,.pptx,.xlsx,.html,.htm,.txt,.md" aria-label="选择简历文档" />' +
      '<button class="btn ghost" id="wfCandExtract" type="button">从文档导入 · AI 抽取</button>' +
      '<label class="wf-rs-theme"><span>版式</span>' +
      '<select id="wfRsTheme" class="wf-rs-sel" aria-label="预览与下载用的版式"></select></label>' +
      '<button class="btn ghost" id="wfRsPreview" type="button">预览成稿</button>' +
      '<button class="btn ghost" id="wfRsDocx" type="button">下载 Word</button>' +
      '<button class="btn ghost" id="wfRsPdf" type="button">下载 PDF</button>' +
      '<button class="btn ghost" id="wfCandReload" type="button">重新读取</button>';
  }

  /** 按那一枚合并后的按钮：只把隐藏的文件口点开，真上传由 change 事件接走。
   *  在途时不再放行——连点会起两条 extract，后到的草稿盖掉先到的（wfCandBusy 也挡住保存/导出）。 */
  function wfCandPickFile() {
    if (wfCandBusy) return;
    var fi = $('#wfCandFile');
    if (fi) fi.click();
  }

  /** 选完文件即上传并交给 AI 转数据：按钮先转圈、禁点，直到后端那一趟（读正文 → 问模型出草稿）回来。
   *  multipart 必须走裸 fetch（api() 会 JSON.stringify 整个 body）；草稿只填表、不落盘——
   *  它会真被填进别人家的表单，必须人在场核对后按顶栏「保存」才配当档案。
   *  来历那几格沿用盘上那一份（后端刻意把模型给的 id 抹成空）：换了 id 等于另建一个人，
   *  库里那些投递记录还挂在旧 id 上；resume_text 与 resume_path 由草稿带回，保存时一并送回去。 */
  function wfCandUpload() {
    if (wfCandBusy) return;
    var fi = $('#wfCandFile');
    var f = fi && fi.files && fi.files[0];
    if (!f) return;
    var btn = $('#wfCandExtract');
    wfCandBusy = true;
    if (btn) { btn.disabled = true; btn.classList.add('btn-loading'); }
    wfCandSay('正在读「' + f.name + '」的正文并交给 AI 转成简历数据…', '');
    var fd = new FormData();
    fd.append('file', f);
    fetch('/api/ai/workflows/candidate/extract', { method: 'POST', body: fd })
      .then(function (res) {
        return res.text().then(function (txt) {
          var j = null;
          try { j = txt ? JSON.parse(txt) : null; } catch (e) { j = null; }
          if (!j) throw new ApiError('BAD_RESPONSE', 'HTTP ' + res.status + ' 响应不是合法 JSON', res.status);
          if (j.ok !== true) throw new ApiError(j.code || 'ERROR', j.message || ('HTTP ' + res.status), res.status);
          return j.data;
        });
      })
      .then(function (d) {
        var c = (d && d.candidate) || {};
        c.id = wfCandMeta.id;
        c.created_at = wfCandMeta.createdAt;
        c.status = wfCandMeta.status;
        c.resume_path = (d && d.resumePath) || '';
        wfFillCandForm(c);
        var gap = wfCandGapSentence((d && d.missing) || []);
        wfCandSay('已用模型「' + ((d && d.model) || '') + '」把 ' + ((d && d.chars) || 0) +
          ' 字正文转成草稿，请逐项核对后按顶栏「保存」' + (gap ? '。' + gap : ''), gap ? 'warn' : 'ok');
      })
      .catch(function (e) {
        // 服务端已经点名是哪一步坏的（格式不支持／正文是空的／模型没配／回的是自然语言）。
        // 表单保持原样：失败不该把手上那份还能用的档案抹掉。
        wfCandSay('导入失败：' + ((e && e.message) || '服务未响应') + '（表里那几格没动，可以重选一份）', 'err');
      })
      .then(function () {
        wfCandBusy = false;
        if (btn) { btn.disabled = false; btn.classList.remove('btn-loading'); }
        // 不清掉的话再选同一份文件不会再触发 change，看起来像「第二份导入按了没反应」。
        if (fi) fi.value = '';
      });
  }

  /** 开完窗以后调这一句：接监听（每次开窗一次）+ 现读盘上那一份。
   *  现读是承重的——窗里画的是盘上那一份，不是上一次开窗时留在内存里的那一份；
   *  「别处刚存过」与「窗里还画着上一次那一版」在屏上并存，用户就会照着旧的读数点运行。 */
  function wfResumeFormOpen() {
    wfBindCandidate();
    wfLoadCandidate();
  }

  /** 读盘上那一份并画进窗里。
   *
   *  开窗那一刻不说话（批次 13）：「已配置…」与「还缺这几项」都是常驻横幅，用户框掉了；
   *  白表本身就是「还没建」的证据，不必再挂一句。唯一必须留在屏上的是**读不出来**——
   *  它不是「盘上没有」，两者在表里长一个样（口径②），所以那一档照旧点名病因。 */
  function wfLoadCandidate() {
    wfCandSay('正在读取盘上的简历…', '');
    api('GET', '/api/ai/workflows/candidate').then(function (d) {
      if (!d || d.configured !== true) {
        // 真的没建过：给一张白表（这是正常空态，不是失败），来历那几格留着——
        // 刚生成的草稿还没落盘，清掉来历就会在保存时凭空另建一份。
        wfFillCandForm(null);
        wfClearHint();
        wfLoadThemes();
        return;
      }
      wfFillCandForm(d.candidate || {});
      wfClearHint();
      wfLoadThemes();
    }).catch(function (e) {
      // 500（文件在却读不出来）与 503（模块未装配）都走这一条：病因照原文上屏，表单清空。
      // 留着上一份读数的话，用户会以为「读不出来的那份」就是屏幕上这些字。
      wfFillCandForm(null);
      wfCandSay('简历读不出来：' + ((e && e.message) || '服务未响应') +
        '（表里这几格是空的因为那份压根没读到，别按「盘上没有档案」理解）', 'err');
    });
  }

  /** 把一份档案（或服务端给的草稿）画进窗里。
   *  批次 13 之后它只填表、不写话：msg / refText / missing 那三个参数各喂一条常驻读数，三条都退役了，
   *  话由调用点按事件那一刻说（wfCandSay / wfCandGapSentence）。 */
  function wfFillCandForm(c) {
    var v = c || {};
    var p = v.preferences || {};
    wfCandMeta.id = v.id || '';
    wfCandMeta.createdAt = v.created_at || 0;
    wfCandMeta.status = v.status || '';
    wfCandMeta.updatedAt = v.updated_at || 0;
    wfCandMeta.resumePath = v.resume_path || '';
    wfCandMeta.resumeText = v.resume_text || '';
    // 结构化正文：后端交回的是 JSON 对象（json.RawMessage 直接摊进回包），没建过时这一格压根不在。
    wfRs = (v.resume_data && typeof v.resume_data === 'object' && !Array.isArray(v.resume_data)) ? v.resume_data : {};
    var basic = rsChildObj(wfRs, 'basic');
    rsSet('#wfRsName', basic.name);
    rsSet('#wfRsTitle', basic.title);
    rsSet('#wfRsEmail', basic.email);
    rsSet('#wfRsPhone', basic.phone);
    rsSet('#wfRsLocation', basic.location);
    rsSet('#wfRsSummary', wfRs.selfEvaluationContent);
    // 教育经历落在 customData['教育经历']（模板里没有独立的 education 栏，那是 render 那一侧唯一的形状）；
    // 不是数组时按空表重画，绝不把对象/字符串当行画出一行「undefined」。
    wfRsEdu = rsChildArr(wfRs.customData, '教育经历');
    wfRsExp = rsArr(wfRs.experience);
    wfRenderRsRows();
    // 投递设置那一格与简历同出一处（同一份 candidate、同一枚「保存」），不存在第二份真身。
    rsSet('#wfCandYears', v.years_exp);
    rsSet('#wfCandSkills', (v.skills || []).join(', '));
    rsSet('#wfCandRoles', (p.target_roles || []).join(', '));
    rsSet('#wfCandLocs', (p.locations || []).join(', '));
    rsSet('#wfCandExclude', (p.exclude_words || []).join(', '));
    rsSet('#wfCandMinSalary', p.min_salary);
    rsSet('#wfCandMinScore', p.min_score);
    rsSet('#wfCandMaxCompany', p.max_per_company);
    rsSet('#wfCandMaxRound', p.max_per_round);
    var remote = $('#wfCandRemote');
    if (remote) remote.checked = p.remote_ok === true;
    // 版式：盘上选过的那一枚先记进状态；清单还没回时下拉是空的，真正落进哪一项由 wfLoadThemes 收尾。
    if (v.resume_theme) wfRsTheme = String(v.resume_theme);
    wfRenderCandResumePath();
    wfResumeNodePoint(v.id || '');
    // 这张表刚被整张换掉（载入 / 保存 / 导入三条路都走这里）：开着的预览窗渲的是换之前那一版，
    // 收掉它，下一次点「预览成稿」按现值重渲。这里不主动开窗也不敲后端——预览是点出来的。
    wfRsClosePreview();
  }

  /** 「还缺哪几项」那一句话：保存、执行、导入三个时刻共用它，落在同一个落点（批次 13）。
   *  判定不在前端重算——list 就是后端 MissingSubmitFields 交回的那一份，这里只把它拼成一句人话。
   *  空串＝齐，调用方据此什么都不写。 */
  function wfCandGapSentence(list) {
    if (!list || !list.length) return '';
    return '这几项空着，真投递会被站点表单拦下：' + list.join('、');
  }

  /** 执行前那一眼（16f 的 wfRunNow 只在画布上有「简历」节点时调）：现读档案，把上面那句话在运行之前说一遍。
   *
   *  与按「保存」那一刻同出处、同措辞，两处各编一份迟早分叉。它只提示、不拦，也不 reject——
   *  出厂画布回放的是那份在该站上真跑通过、参数按原文重放的序列（runner_siteflow.go），
   *  当前档案缺几格与这一步能不能跑通无关；拦下来反倒把「保证流程跑通」改成跑不通。
   *  三种坏法各说各话（口径②）：读不出来＝err，盘上真没档案＝warn，缺几格＝warn 逐格点名。
   *  都齐就什么都不写：没有话要说就别占那一格。 */
  function wfPreflightCandidate() {
    return api('GET', '/api/ai/workflows/candidate').then(function (d) {
      if (!d || d.configured !== true) {
        wfCandSay('这一轮照样跑了：盘上还没有简历档案，站点表单要的那几格没有出处。' +
          '双击那枚「简历」节点填一份。', 'warn');
        return;
      }
      var gap = wfCandGapSentence(d.missing || []);
      if (!gap) { wfClearHint(); return; }
      wfCandSay('这一轮照样跑了：' + gap + '（改它在「简历」那扇窗，改完按「保存」）', 'warn');
    }).catch(function (e) {
      wfCandSay('这一轮照样跑了，但简历档案读不出来：' + ((e && e.message) || '服务未响应') +
        '（这一轮实际投出去几家以「运行记录」那一行的摘要为准）', 'err');
    });
  }

  /** 简历原件那一行：路径只读（它标的是这份档案带着哪个附件，不是让用户抄的）。
   *  只在真的有原件时画——它是「这份档案带着哪个附件」的只读事实，不是缺口横幅。
   *  上一版在没有原件时把它涂成一句 warn（「还没上传过…真投递发不出附件」），那一档现在由
   *  MissingSubmitFields 里的「简历正文或原件」在保存／执行那一刻点名（批次 13）。 */
  function wfRenderCandResumePath() {
    var box = $('#wfCandPath');
    if (!box) return;
    if (!wfCandMeta.resumePath) { box.textContent = ''; box.hidden = true; return; }
    box.textContent = '简历原件：' + wfCandMeta.resumePath;
    box.className = 'wf-cand-path';
    box.hidden = false;
  }

  /** 把这枚正开着窗的简历节点指向刚读到／刚存好的档案 id。
   *  只写本地副本 wfEdit——画布上方那枚「保存」才把它落进 graph_json，与旧上传那条路同一个契约。
   *  不是简历节点（比如从别的窗里回调进来）时什么都不做，绝不替别人家的节点改指向。 */
  function wfResumeNodePoint(id) {
    if (!id || !wfEdit) return;
    var n = wfNodeById(wfSelectedNode);
    if (!n || n.type !== 'wf_resume') return;
    if (!n.config) n.config = {};
    n.config.candidateId = id;
  }

  /** 保存／导入之后那句人话：这份简历是谁、什么时候存的。
   *  旧形状里它是常驻状态行那句「已配置：…　下一轮自动投递会现读这一份」——用户 2026-11-06 框掉的那一条，
   *  现在只在按了保存之后出现在工具栏下方那一格。没写姓名与头衔时照说，不许省略：
   *  那正是下一句「缺哪几项」的病因，藏起来就等于把一次空档案洗成一次成功保存。 */
  function candSummary(v) {
    var who = (v.name || '') + (v.title ? ' · ' + v.title : '');
    var when = v.updated_at ? fmtTime(v.updated_at) : '';
    return '简历是' + (who ? '「' + who + '」' : '（没写姓名与头衔）') +
      (when ? '，存于 ' + when : '') + '，下一轮自动投递会现读这一份';
  }

  /** 简历这一族「此刻有话要说」的唯一出口：工具栏下方那一格（16f 的 wfShowHint，档位同一把尺）。
   *  改名是为了不再骗人——它早已不写那条状态行，只是那一句提示的写入口。 */
  function wfCandSay(msg, kind) { wfShowHint(msg, kind); }

  // ───────────────────────── 两张行表（教育经历 / 工作经历）
  //
  // 列定义只在这一处出现：渲染与收成走的是同一份 spec，加一栏就改这一处，
  // 不会出现「画得出来、存不进去」那半边静默缺口（与招聘源那张表同一条理由）。
  var WF_RS_EDU_COLS = [
    { key: 'title', lb: '学校', ph: '例：某大学' },
    { key: 'subtitle', lb: '专业与学历', ph: '例：本科 · 计算机科学与技术' },
    { key: 'dateRange', lb: '起止时间', ph: '例：2017.09 - 2021.06' }
  ];
  var WF_RS_EDU_LONG = { key: 'description', lb: '在校经历（奖学金 / 主修课程，可留空）', ph: '一行一条' };
  var WF_RS_EXP_COLS = [
    { key: 'company', lb: '公司', ph: '例：某某科技' },
    { key: 'position', lb: '职位', ph: '例：后端工程师' },
    { key: 'date', lb: '起止时间', ph: '例：2021.07 - 至今' }
  ];
  var WF_RS_EXP_LONG = { key: 'details', lb: '这一段的职责（每条一行）', ph: '一行一条，导出 Word/PDF 时按行排' };

  /** 渲两张行表：整表重建，所以只在「加/删一行」和填表时走；逐字输入不重建（否则丢焦点）。 */
  function wfRenderRsRows() {
    wfRenderRowHost($('#wfRsEduRows'), wfRsEdu, WF_RS_EDU_COLS, WF_RS_EDU_LONG,
      '一条教育经历都没有：简历里有学校就补一行，没有就留着——模板那一栏会整栏不出。');
    wfRenderRowHost($('#wfRsExpRows'), wfRsExp, WF_RS_EXP_COLS, WF_RS_EXP_LONG,
      '一条工作经历都没有：这份简历的正文就只剩姓名与一句优势了。');
  }

  /** 一张表：表头行 + 序号列 + 行 + 空态。列名只从 spec 来一次（表头与行共用同一份，
   *  加一栏就同表头一起长，不会画得出存不进，也不会把表头与行错开半格）。
   *  列数写进 --wf-rs-cols 让表头与行共用同一条 grid：CSS 里那份只认变量不认数字。 */
  function wfRenderRowHost(host, arr, cols, long, emptyText) {
    if (!host) return;
    host.innerHTML = '';
    host.style.setProperty('--wf-rs-cols', String(cols.length));
    var head = document.createElement('div');
    head.className = 'wf-rs-thead';
    head.appendChild(rsIdxEl('#'));
    cols.forEach(function (col) {
      var c = document.createElement('span');
      c.textContent = col.lb;
      head.appendChild(c);
    });
    head.appendChild(document.createElement('span'));
    host.appendChild(head);
    if (!arr.length) {
      var tip = document.createElement('div');
      tip.className = 'wf-rs-rows-empty';
      tip.textContent = emptyText;
      host.appendChild(tip);
    }
    arr.forEach(function (item, i) { host.appendChild(wfRsRowEl(item, i, cols, long, arr)); });
  }

  /** 一行：序号 + 几列短格（列名归表头，这里只给 title 与 aria-label）+ 行尾 × + 一条整宽长格。
   *  所有值都写回 arr[i]，那张数组就是这一页的真身。 */
  function wfRsRowEl(item, i, cols, long, arr) {
    var row = document.createElement('div');
    row.className = 'wf-rs-row';
    row.appendChild(rsIdxEl(String(i + 1)));
    cols.forEach(function (col) {
      var inp = document.createElement('input');
      inp.type = 'text';
      inp.placeholder = col.ph || '';
      inp.title = col.lb;
      inp.setAttribute('aria-label', col.lb + ' 第 ' + (i + 1) + ' 条');
      inp.value = item[col.key] || '';
      // 逐字写回本地副本、不重画整表：重画会把焦点从正在敲的那一格夺走。
      inp.addEventListener('input', function () { item[col.key] = inp.value; });
      row.appendChild(inp);
    });
    var del = document.createElement('button');
    del.type = 'button';
    del.className = 'wf-rs-del';
    del.title = '删除这一条';
    del.setAttribute('aria-label', '删除第 ' + (i + 1) + ' 条');
    del.textContent = '×';
    del.addEventListener('click', function () {
      // 按下标 splice：闭包里握的就是当前那一个下标，删完整表立刻重画，
      // 不留「屏上行序与数组序不一致」的窗口（否则第二次的删除会砍错行）。
      arr.splice(i, 1);
      wfRenderRsRows();
      setRsNotice('已删掉一条，还没保存：按「保存」才落盘。', 'warn');
    });
    row.appendChild(del);
    var wide = document.createElement('label');
    wide.className = 'wf-rs-field wf-rs-wide';
    var lb = document.createElement('span');
    lb.textContent = long.lb;
    var ta = document.createElement('textarea');
    ta.rows = 3;
    ta.placeholder = long.ph || '';
    ta.value = item[long.key] || '';
    ta.addEventListener('input', function () { item[long.key] = ta.value; });
    wide.appendChild(lb);
    wide.appendChild(ta);
    row.appendChild(wide);
    return row;
  }

  /** 序号那一列：表头给「#」，行里给行号。它由表头与行共用，所以单独一枚构造器。 */
  function rsIdxEl(text) {
    var s = document.createElement('span');
    s.className = 'wf-rs-idx';
    s.textContent = text;
    return s;
  }

  /** 「＋ 添加」：给一张空行。空行允许存在——不许凭空猜内容，也不许拦着用户先加行后填字。 */
  function wfRsAddRow(which) {
    var cols = which === 'edu' ? WF_RS_EDU_COLS : WF_RS_EXP_COLS;
    var long = which === 'edu' ? WF_RS_EDU_LONG : WF_RS_EXP_LONG;
    var item = {};
    cols.forEach(function (c) { item[c.key] = ''; });
    item[long.key] = '';
    (which === 'edu' ? wfRsEdu : wfRsExp).push(item);
    wfRenderRsRows();
  }

  // ───────────────────────── 收成一份完整简历：这一页只覆盖自己认的那四条路径

  /** 把表单收成完整 resume_data（其余键原样带着，见 wfRs 的注释）。 */
  function wfRsCollect() {
    var out = rsPick(wfRs, []);
    var basic = rsPick(wfRs.basic, []);
    basic.name = candVal('#wfRsName');
    basic.title = candVal('#wfRsTitle');
    basic.email = candVal('#wfRsEmail');
    basic.phone = candVal('#wfRsPhone');
    basic.location = candVal('#wfRsLocation');
    out.basic = basic;
    // customData 是「栏目名 → 条目数组」的一张表：这一页只有一栏（教育经历），
    // 其余栏目（荣誉奖项、语言……）必须原样留着，否则一次保存就把别人家的栏目抹了。
    var cd = rsPick(wfRs.customData, []);
    cd['教育经历'] = wfRsNormRows(wfRsEdu, WF_RS_EDU_COLS, WF_RS_EDU_LONG);
    out.customData = cd;
    out.experience = wfRsNormRows(wfRsExp, WF_RS_EXP_COLS, WF_RS_EXP_LONG);
    out.selfEvaluationContent = candVal('#wfRsSummary');
    return out;
  }

  /** 行表收成只有那几键的干净条目：不带屏上独有的东西，也不带没在 spec 里点名的键。 */
  function wfRsNormRows(rows, cols, long) {
    return rsArr(rows).map(function (item) {
      var o = {};
      var it = item || {};
      cols.forEach(function (c) { o[c.key] = it[c.key] === undefined || it[c.key] === null ? '' : String(it[c.key]); });
      o[long.key] = it[long.key] === undefined || it[long.key] === null ? '' : String(it[long.key]);
      return o;
    });
  }

  /** 浅拷一层顶层键（exclude 里给的键由调用方自己重建）：避免「改了屏上，盘上那份跟着变」。 */
  function rsPick(src, exclude) {
    var o = {};
    if (src && typeof src === 'object' && !Array.isArray(src)) {
      for (var k in src) {
        if (Object.prototype.hasOwnProperty.call(src, k) && exclude.indexOf(k) < 0) o[k] = src[k];
      }
    }
    return o;
  }

  function rsChildObj(src, key) {
    var v = src && src[key];
    return (v && typeof v === 'object' && !Array.isArray(v)) ? v : {};
  }

  function rsArr(v) { return Array.isArray(v) ? v : []; }

  /** src[key] 那一栏的条目数组（不是数组就当没有：宁给空表，也不把怪形状画成一行「undefined」）。 */
  function rsChildArr(src, key) { return rsArr(src && src[key]); }

  function candVal(sel) {
    var e = $(sel);
    return e ? (e.value || '').trim() : '';
  }

  function rsSet(sel, val) {
    var e = $(sel);
    if (!e) return;
    e.value = (val === undefined || val === null) ? '' : String(val);
  }

  /** 数字格：空串按 0（后端的 0 = 不限）；填了非数字也按 0，但要当场点名，不许静默变 0。 */
  function candNum(sel, report) {
    var e = $(sel);
    if (!e) return 0;
    var s = (e.value || '').trim();
    if (s === '') return 0;
    var n = Number(s);
    if (!isFinite(n)) {
      var msg = '这一格不是数字：' + sel + ' 里是「' + s + '」，已按 0 处理';
      if (report) report(msg); else wfCandSay(msg, 'warn');
      return 0;
    }
    return n;
  }

  /** 逗号（中英文都收）/分号/换行分隔的列表 → 去空去重后的数组。 */
  function candList(sel) {
    var seen = {}, out = [];
    candVal(sel).split(/[,，;；\n]+/).forEach(function (s) {
      var v = s.trim();
      if (v && !seen[v]) { seen[v] = 1; out.push(v); }
    });
    return out;
  }

  /** 档案的来历几格：两条保存出口都要带，谁都不许只发自己那一半就盖掉另一方的东西。 */
  function wfCandIdentity() {
    return {
      id: wfCandMeta.id,
      created_at: wfCandMeta.createdAt,
      status: wfCandMeta.status || 'active',
      resume_path: wfCandMeta.resumePath,
      resume_text: wfCandMeta.resumeText
    };
  }

  /** 这一窗唯一的写出口：一次 PUT 把简历（resume_data / resume_theme）与投递那几键一起发。
   *
   *  上一版是两格两条出口、各只发自己那一族键，另一半场靠后端 saveCandidate 那条
   *  「这一轮没带就沿用盘上那一份」的继承分支接住。窗里只剩一枚保存钮以后，两族键同一批交出，
   *  这条继承在本界面就没有读者了——它仍留给只发半份的别的客户端（extract 那一路的 PUT）。
   *  姓名/邮箱那几枚平铺格不单独发：后端由 basic 推（两处都能改＝会串台）。 */
  function wfResumeBody(report) {
    var body = wfCandIdentity();
    body.resume_data = wfRsCollect();
    body.resume_theme = wfRsTheme;
    body.years_exp = candNum('#wfCandYears', report);
    body.skills = candList('#wfCandSkills');
    body.preferences = {
      target_roles: candList('#wfCandRoles'),
      locations: candList('#wfCandLocs'),
      exclude_words: candList('#wfCandExclude'),
      remote_ok: (function () { var r = $('#wfCandRemote'); return !!(r && r.checked); })(),
      min_salary: candNum('#wfCandMinSalary', report),
      min_score: candNum('#wfCandMinScore', report),
      max_per_company: candNum('#wfCandMaxCompany', report),
      max_per_round: candNum('#wfCandMaxRound', report)
    };
    return body;
  }

  // ───────────────────────── 版式清单 / 预览 / 下载

  /** 拉版式清单：库里有什么只问后端，前端绝不抄一份出厂主题清单（加一套就得改这里，漏改是静默的）。 */
  function wfLoadThemes() {
    api('GET', '/api/ai/workflows/candidate/themes').then(function (d) {
      var sel = $('#wfRsTheme');
      if (!sel) return;
      var list = (d && d.themes) || [];
      var want = wfRsTheme || (d && d.current) || '';
      sel.innerHTML = '';
      list.forEach(function (t) {
        var o = document.createElement('option');
        o.value = t.id;
        o.textContent = t.builtin ? String(t.name || t.id) : String(t.name || t.id) + '（自定义）';
        sel.appendChild(o);
      });
      var known = list.some(function (t) { return t.id === want; });
      if (want && !known && list.length) {
        // 盘上选的那一版在库里读不到了（多半是被删了）：把它单独列出来并选中，
        // 而不是悄悄换成库里的第一枚——那样预览显示的是另一套版式，而用户以为还是自己那套。
        var miss = document.createElement('option');
        miss.value = want;
        miss.textContent = want + '（模板库里已读不到）';
        sel.appendChild(miss);
      }
      if (want) sel.value = want;
      wfRsTheme = sel.value || want;
      if (d && d.themeReadError) setRsNotice('版式那一格读不出来：' + d.themeReadError + '（现在显示的是缺省）', 'warn');
      else if (want && !known && list.length) {
        setRsNotice('盘上选的版式「' + want + '」在模板库里读不到了：换一套，或把那份模板放回库里。', 'warn');
      }
    }).catch(function (e) {
      // 清单拉不到不动当前选择：预览另有出口，别让一次清单失败把整格画成空的。
      setRsNotice('版式清单读不出来：' + ((e && e.message) || '服务未响应'), 'warn');
    });
  }

  /** 预览窗里那枚 iframe。整片 JS 与静态标记里 #wfRsFrame 只此一枚落点，
   *  它在不在这个文档里就是「有没有开着一扇预览窗」的唯一判据——不记句柄：
   *  wfDialog 的三条关窗路（标题带那枚 ×、点遮罩、Esc）各自 remove()，
   *  记了句柄就会留下一扇摘不掉的半窗，下一次点「预览」按到死元素上。 */
  function wfRsFrameEl() { return document.getElementById('wfRsFrame'); }

  /** 「预览成稿」那枚钮：没开窗就现建一扇，再按屏上这一版敲一次后端。
   *  预览是点出来的只读窗（用户 2026-11-05 裁定「点击弹出一个窗体来预览」）；
   *  批次 6 那句「不要弹出窗体」否的是录入——那扇宽窗会盖住编辑区，数据还住进浮层。
   *  这一扇不写任何东西，所以它可以浮在上一层。 */
  function wfRsOpenPreview() {
    if (!wfRsFrameEl()) wfRsBuildPreview();
    wfRsPreview();
  }

  /** 窗标题里那一版的名字：只回读版式下拉框当前那条文案，前端绝不另抄一份「id → 名字」。
   *  上一版这里写的是 wfRsTheme（那是 id），于是下拉框显示「经典」、窗标题写 classic，
   *  同一个东西在屏上两个名字。用户 2026-11-06 裁定统一成下拉框那一份。
   *  自定义那一档的文案本来就带后缀（「××（自定义）」），读下拉框就跟着它，不会自己编。 */
  function wfRsThemeLabel() {
    var sel = $('#wfRsTheme');
    var o = (sel && sel.selectedIndex >= 0) ? sel.options[sel.selectedIndex] : null;
    return (o && String(o.textContent || '')) || wfRsTheme || '缺省';
  }

  /** 建那一扇窗：正文只有「渲的是哪一版」一行 + 读数条 + 一枚沙箱 iframe，底部一枚关闭。
   *  iframe 必须带 sandbox：里面那份 HTML 是后端按用户数据现渲的，不给沙箱就等于让简历正文里
   *  的一段脚本能在主页面上下文里跑。写成 srcdoc（不是 src）：每次刷新预览换的是内容不是路由。 */
  function wfRsBuildPreview() {
    var d = wfDialog('简历预览 · 版式 ' + wfRsThemeLabel(), 900,
      '<div class="wf-rs-preview">' +
      '<div class="wf-rs-view-head">这一版按屏上现值渲染，含还没保存的改动；改完表再点一次「预览成稿」就是新的。</div>' +
      '<div class="wf-rs-notice" id="wfRsFrameNotice" hidden></div>' +
      '<iframe class="wf-rs-frame" id="wfRsFrame" title="简历预览" sandbox=""></iframe>' +
      // 第四枚参数是那扇窗的覆盖范围：只盖录入区这一块（2026-11-06 在两条里选的那一条），不吃整片视口。
      // 批次 10 之后录入区＝整块编辑面板，于是这扇窗跟着它一起铺满；画布、右栏节点面板与页签条
      // 此刻本来就整族退场，留在窗外照常点得到的是左侧工作流列表那一栏。
      '</div>', document.getElementById('wfNodePop'));
    var btn = document.createElement('button');
    btn.className = 'btn ghost';
    btn.type = 'button';
    btn.id = 'wfRsPreviewClose';
    btn.textContent = '关闭';
    btn.addEventListener('click', d.close);
    d.foot.appendChild(btn);
  }

  /** 收掉那一扇窗：只认 #wfRsFrame 自己那层遮罩，绝不碰别人家的 .dialog-overlay。
   *  载入 / 保存 / 导入三条路都会整张重画这张表，那张窗渲的还是重画之前的一版——留着就是
   *  一窗旧成稿对着新表，与「旧读数盖在坏读上」同一类坏法（口径②）。 */
  function wfRsClosePreview() {
    var fr = wfRsFrameEl();
    if (!fr) return;
    var ov = fr.closest('.dialog-overlay');
    if (ov) ov.remove();
  }

  /** 预览：把**屏上这一版**（含还没保存的改动）交给后端按数据渲染，落到窗里那枚沙箱 iframe。
   *  每次点都重新收、重新敲：这一扇窗承诺的是「按屏上现值渲染」，缓存上一次那一份
   *  就是让用户对着旧成稿改新表。 */
  function wfRsPreview() {
    var data = wfRsCollect();
    if (rsBlank(data)) {
      rsFrame('');
      setRsNotice('简历还是空的：先填姓名与经历，预览才有东西。', 'warn');
      return;
    }
    api('POST', '/api/ai/workflows/candidate/preview', { theme: wfRsTheme, data: data }).then(function (r) {
      rsFrame((r && r.html) || '');
      var used = (r && r.theme) || wfRsTheme || '';
      if (used) wfRsTheme = used;
      setRsNotice('预览按版式「' + used + '」现渲（含还没保存的改动）。', 'ok');
    }).catch(function (e) {
      rsFrame('');
      setRsNotice('预览失败：' + ((e && e.message) || '服务未响应'), 'err');
    });
  }

  /** 一份简历在「能不能渲」上的判空尺：这一页认的四条路径全空就当没内容，不去敲后端那扇门。 */
  function rsBlank(d) {
    if (!d || typeof d !== 'object') return true;
    var b = d.basic || {};
    if ((b.name || '').trim() || (b.title || '').trim() || (b.email || '').trim()) return false;
    if (rsArr(d.experience).length) return false;
    if ((d.selfEvaluationContent || '').trim()) return false;
    var cd = d.customData || {};
    for (var k in cd) {
      if (Object.prototype.hasOwnProperty.call(cd, k) && rsArr(cd[k]).length) return false;
    }
    return true;
  }


  /** 下载：导出由后端落 uploads，再由既有的 GET /uploads/:file 取文件（界面只按一次链接）。 */
  function wfRsExport(fmt) {
    if (wfCandBusy) return;
    var data = wfRsCollect();
    if (rsBlank(data)) { setRsNotice('简历还是空的，导不出东西：先填两栏再说。', 'warn'); return; }
    var btn = fmt === 'pdf' ? $('#wfRsPdf') : $('#wfRsDocx');
    wfCandBusy = true;
    if (btn) btn.disabled = true;
    setRsNotice('正在生成 ' + String(fmt).toUpperCase() + '（pdf 要起一次浏览器打印，可能要等十几秒）…', '');
    api('POST', '/api/ai/workflows/candidate/export', { theme: wfRsTheme, data: data, formats: [fmt] })
      .then(function (r) {
        var files = (r && r.files) || [];
        var ok = [], bad = [];
        files.forEach(function (f) {
          if (f && f.url) ok.push(f);
          else bad.push(((f && f.format) || fmt) + '：' + ((f && f.err) || '服务端没回原因'));
        });
        if (!files.length) bad.push(fmt + '：服务端一条回执都没回');
        ok.forEach(wfRsDownload);
        if (ok.length && !bad.length) {
          setRsNotice('已生成 ' + ok.map(function (f) { return f.name || f.url; }).join('、') +
            '，浏览器应已把它存进下载目录。', 'ok');
        } else if (ok.length) {
          setRsNotice('出了 ' + ok.length + ' 个，另有 ' + bad.length + ' 个没成：' + bad.join('；'), 'warn');
        } else {
          setRsNotice('没导出任何文件：' + bad.join('；'), 'err');
        }
      })
      .catch(function (e) {
        // 渲染那一步的失败（数据缺栏目 / 版式读不到）在这里点名：预览与导出共用同一把尺。
        setRsNotice('导出失败：' + ((e && e.message) || '服务未响应'), 'err');
      })
      .then(function () {
        wfCandBusy = false;
        if (btn) btn.disabled = false;
      });
  }

  /** 触发一次下载：临时挂一枚 <a download>，点完就摘（留在 DOM 里会攒一堆死节点）。 */
  function wfRsDownload(f) {
    var a = document.createElement('a');
    a.href = f.url;
    a.download = f.name || '';
    a.style.display = 'none';
    document.body.appendChild(a);
    a.click();
    setTimeout(function () { if (a.parentNode) a.parentNode.removeChild(a); }, 2000);
  }

  /** 预览与导出的回执，两处画同一句：预览窗里那条（#wfRsFrameNotice，窗开着才在）与工具栏下方
   *  那一格（#wfSaveHint，整块面板唯一的常驻落点）。只写一条会坏在两处——窗开着时录入表被它整片盖住，
   *  用户在眼前看到的就是一个按了没反应的钮；窗关了只留窗里那条，回执就跟着窗一起没了。
   *  录入表顶上原来那条 .wf-rs-notice 已于批次 13 退役，它说的那些话一句没丢。 */
  function setRsNotice(msg, kind) {
    rsNoticeTo('#wfRsFrameNotice', msg, kind);
    wfShowHint(msg, kind);
  }

  function rsNoticeTo(sel, msg, kind) {
    var box = $(sel);
    if (!box) return;
    if (!msg) { box.textContent = ''; box.hidden = true; return; }
    box.textContent = msg;
    box.className = 'wf-rs-notice' + (kind ? ' ' + kind : '');
    box.hidden = false;
  }

  /** 把渲好的那份写进窗里那枚 iframe：窗没开着就什么都不做（绝不为了塞内容凭空弹窗）。 */
  function rsFrame(html) {
    var fr = wfRsFrameEl();
    if (fr) fr.srcdoc = html;
  }

  // ───────────────────────── 写出口（简历 / 看板；「从文档导入 · AI 抽取」只填草稿、不写盘）

  /** 保存简历这一族那一份盘上档案——批次 14 起它不再是用户能按到的一枚钮：
   *  顶栏那枚「保存」先调它、那一步成了再 PUT 画布，一次点击写完两份。
   *  返回值是给 16f 的 wfSave 的：true＝这一半写成了，可以接着 PUT 画布；false＝这一半就没成，
   *  病因已经由这一族自己的出口上屏，画布那一半不许发出去（它会指向一份没落盘的档案）。
   *  成功后用服务端回的那一份重画——id、updated_at 与实际夹过的阈值都由它定，
   *  前端不许自己编时间，也不许把用户敲进去的原值当成最终落库值（min_score 会被服务端夹）。
   *  回执是一句话，三段拼出来，缺一段就少说一件事（批次 13 把「保存的时候提示」定成这一刻）：
   *  数字格被按 0 处理过的点名 → 存好了哪一份 → 还缺哪几项。后两段任一非空就整句降成 warn：
   *  一句「已保存」配着「其实投不出去」不许画成绿色。
   *  旧那第四段（那句叫用户再去顶栏按一次的说明）随批次 14 消失：那两步现在是一次点击，
   *  指向由 wfFillCandForm 顺手写进内存、由同一枚「保存」落进 graph_json。 */
  function wfCandSave() {
    if (wfCandBusy) return Promise.resolve(false);
    var warns = [];
    wfCandBusy = true;
    wfCandSay('正在保存…', '');
    return api('PUT', '/api/ai/workflows/candidate', wfResumeBody(function (m) { warns.push(m); })).then(function (d) {
      var c = (d && d.candidate) || {};
      wfFillCandForm(c);
      var gap = wfCandGapSentence((d && d.missing) || []);
      var said = (warns.length ? warns.join('；') + '　' : '') + '已保存到盘上：' + candSummary(c);
      if (gap) said += '。' + gap;
      if (c.id) said += '。这枚节点已指向档案 ' + c.id;
      wfCandSay(said, (gap || warns.length) ? 'warn' : 'ok');
      return true;
    }).catch(function (e) {
      wfCandSay('保存失败：' + ((e && e.message) || '服务未响应'), 'err');
      return false;
    }).then(function (ok) {
      wfCandBusy = false;
      return ok;
    });
  }
