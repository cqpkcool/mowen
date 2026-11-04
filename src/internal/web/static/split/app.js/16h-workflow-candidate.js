  // ==================================================== 工作流面板 · 求职档案（AI 求职员工）
  //
  // 补的是这一族从头到尾缺的那一环：candidate.json 一直只有读者、没有写者，界面上那句
  // 「请在 <数据根>/applypilot/candidate.json 配置 AI 求职员工档案」等于是让用户手抄一份 JSON。
  // 现在的链路是：选一份简历 → 后端读正文并交一次模型出草稿 → 草稿填进这一格 → 人核对后保存落盘
  // → 下一轮自动投递现读它（workflow.CandidateSource，不必重启）。
  //
  // 三条出口的后端住在 handler/workflow_candidate_handler.go。这一片只把回包画上去，判定都不在这：
  // 失败要把服务端那句病因写在状态行、并清掉屏上的旧读数（与 16g 审核队列同一口径），
  // 绝不拿空对象把「没读出来」画成「这份档案是空的」——后者会诱导用户覆盖一份本来好好的档案。

  // 档案格的来历：id / created_at / status / resume_path / resume_text 都不在表单里（表单只管可编辑的那几格），
  // 但保存时必须原样带回去。换了 id 等于另建一个员工，而库里那些投递记录还挂在旧 id 上
  // （去重与「每家上限」都会当成新人从头再来）；丢了 resume_path 则定制与真投递再也发不出那份原件。
  // resume_text 更要带：「AI 生成档案」读出的那一份正文只活在草稿里（那条路由不写盘），
  // 保存是它落盘的唯一机会。漏带的话，第一次建档案时后端那条「留空沿用盘上那一份」无源可沿
  // （prev 还是 nil），于是定制步骤只能拿 docproc 重读原件——而注册表压根没有 .md/.txt 的读者
  // （extract 那一支是按纯文本特判读的），症状是每一轮「定制 0」加一句「简历原件读不出来」。
  var wfCandMeta = { id: '', createdAt: 0, status: '', updatedAt: 0, resumePath: '', resumeText: '' };
  var wfCandBusy = false;

  // 三枚钮在第一次进这一格时才绑（与 16f 的 wfBindRow 同一条路子）：12-bind.js 出厂就压着
  // 体量围栏的 1000 行上限，把绑定挪进来是零新增行数——这一格的钮只有切进来以后才可能被按。
  var wfCandBound = false;
  function wfBindCandidate() {
    if (wfCandBound) return;
    wfCandBound = true;
    var up = $('#wfCandExtract'); if (up) up.addEventListener('click', wfCandUpload);
    var sv = $('#wfCandSave'); if (sv) sv.addEventListener('click', wfCandSave);
    var rl = $('#wfCandReload'); if (rl) rl.addEventListener('click', wfLoadCandidate);
  }

  /** 页签切到「求职档案」时现读一次：这一格显示的是盘上那一份，不是内存快照。 */
  function wfLoadCandidate() {
    wfBindCandidate();
    var st = $('#wfCandStatus');
    if (st) st.textContent = '正在读取盘上的档案…';
    api('GET', '/api/ai/workflows/candidate').then(function (d) {
      if (!d || d.configured !== true) {
        // 真的没建过：清空表单给一张白表（这是正常空态，不是失败），并保留来历——
        // 上一格刚生成的草稿还没落盘，清掉来历就会在保存时凭空另建一份。
        wfFillCandForm(null, [], '还没建档案：上传一份简历让 AI 生成草稿，或直接在下方填好再保存。');
        return;
      }
      wfFillCandForm(d.candidate || {}, d.missing || [], '');
    }).catch(function (e) {
      // 500（文件在却读不出来）与 503（模块未装配）都走这一条：病因照原文上屏，表单清空。
      // 留着上一份读数的话，用户会以为「读不出来的那份」就是屏幕上这些字。
      wfFillCandForm(null, [], '档案读不出来：' + ((e && e.message) || '服务未响应'));
    });
  }

  /** 把一份档案（或服务端给的草稿）填进这一格；msg 非空时兼作状态行。null = 白表。 */
  function wfFillCandForm(c, missing, msg) {
    var v = c || {};
    var p = v.preferences || {};
    wfCandMeta.id = v.id || '';
    wfCandMeta.createdAt = v.created_at || 0;
    wfCandMeta.status = v.status || '';
    wfCandMeta.updatedAt = v.updated_at || 0;
    wfCandMeta.resumePath = v.resume_path || '';
    wfCandMeta.resumeText = v.resume_text || '';
    setCandInput('#wfCandName', v.name);
    setCandInput('#wfCandEmail', v.email);
    setCandInput('#wfCandPhone', v.phone);
    setCandInput('#wfCandLocation', v.location);
    setCandInput('#wfCandTitle', v.title);
    setCandInput('#wfCandYears', v.years_exp);
    setCandInput('#wfCandSkills', (v.skills || []).join(', '));
    setCandInput('#wfCandRoles', (p.target_roles || []).join(', '));
    setCandInput('#wfCandLocs', (p.locations || []).join(', '));
    setCandInput('#wfCandExclude', (p.exclude_words || []).join(', '));
    setCandInput('#wfCandMinSalary', p.min_salary);
    setCandInput('#wfCandMinScore', p.min_score);
    setCandInput('#wfCandMaxCompany', p.max_per_company);
    setCandInput('#wfCandMaxRound', p.max_per_round);
    var remote = $('#wfCandRemote');
    if (remote) remote.checked = p.remote_ok === true;
    wfRenderCandMissing(missing || []);
    wfRenderCandResumePath();
    if (msg) setCandStatus(msg, '');
    else setCandStatus(candSummary(v), 'ok');
  }

  function setCandInput(sel, val) {
    var e = $(sel);
    if (!e) return;
    e.value = (val === undefined || val === null) ? '' : String(val);
  }

  function setCandStatus(msg, kind) {
    var st = $('#wfCandStatus');
    if (!st) return;
    st.textContent = msg;
    st.className = 'wf-cand-status' + (kind ? ' ' + kind : '');
  }

  /** 状态行那句「已配置」：把档案名与更新时间带上，用户才分得清「刚存的」与「上次那一份」。 */
  function candSummary(v) {
    var who = (v.name || '') + (v.title ? ' · ' + v.title : '');
    var when = v.updated_at ? fmtTime(v.updated_at) : '';
    return '已配置：' + (who || '（这份档案没写姓名与头衔）') + (when ? '　更新于 ' + when : '') +
      '　下一轮自动投递会现读这一份';
  }

  /** 「还缺哪几项」：后端在草稿与保存两次都算好送来，这里只画，不在前端重算一套判定。 */
  function wfRenderCandMissing(list) {
    var box = $('#wfCandMissing');
    if (!box) return;
    if (!list || !list.length) { box.innerHTML = ''; box.hidden = true; return; }
    var html = '<span class="wf-cand-missing-lb">这几项空着，真投递会被站点表单拦下：</span>';
    list.forEach(function (m) { html += '<span class="wf-cand-chip">' + esc(m) + '</span>'; });
    box.innerHTML = html;
    box.hidden = false;
  }

  /** 简历原件那一行：路径只读（它由「上传」那一步定，不是让用户抄的）。 */
  function wfRenderCandResumePath() {
    var box = $('#wfCandPath');
    if (!box) return;
    if (!wfCandMeta.resumePath) {
      box.textContent = '还没上传过简历原件（只靠手填的这几格也能保存，但真投递时发不出附件）。';
      box.className = 'wf-cand-path dim';
      box.hidden = false;
      return;
    }
    box.textContent = '简历原件：' + wfCandMeta.resumePath;
    box.className = 'wf-cand-path';
    box.hidden = false;
  }

  /** 把这一格的表单读成 PUT 的 body（键名按 Candidate 的 json tag，别自创形状）。 */
  function wfCandBody() {
    return {
      id: wfCandMeta.id,
      created_at: wfCandMeta.createdAt,
      status: wfCandMeta.status || 'active',
      resume_path: wfCandMeta.resumePath,
      resume_text: wfCandMeta.resumeText,
      name: candVal('#wfCandName'),
      email: candVal('#wfCandEmail'),
      phone: candVal('#wfCandPhone'),
      location: candVal('#wfCandLocation'),
      title: candVal('#wfCandTitle'),
      years_exp: candNum('#wfCandYears'),
      skills: candList('#wfCandSkills'),
      preferences: {
        target_roles: candList('#wfCandRoles'),
        locations: candList('#wfCandLocs'),
        exclude_words: candList('#wfCandExclude'),
        remote_ok: (function () { var r = $('#wfCandRemote'); return !!(r && r.checked); })(),
        min_salary: candNum('#wfCandMinSalary'),
        min_score: candNum('#wfCandMinScore'),
        max_per_company: candNum('#wfCandMaxCompany'),
        max_per_round: candNum('#wfCandMaxRound')
      }
    };
  }

  function candVal(sel) {
    var e = $(sel);
    return e ? (e.value || '').trim() : '';
  }

  /** 数字格：空串按 0（后端的 0 = 不限）；填了非数字也按 0，但要把话说在状态行上。 */
  function candNum(sel) {
    var e = $(sel);
    if (!e) return 0;
    var s = (e.value || '').trim();
    if (s === '') return 0;
    var n = Number(s);
    if (!isFinite(n)) { setCandStatus('这一格不是数字：' + sel + ' 里是「' + s + '」，已按 0 处理', 'err'); return 0; }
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

  /**
   * 上传简历换一张草稿：multipart 必须用裸 fetch（api() 会 JSON.stringify 整个 body）。
   * 只生成、不落盘——这张草稿之后会被真投递填进别人家的表单，必须人在场核对过才配当档案。
   */
  function wfCandUpload() {
    if (wfCandBusy) return;
    var input = $('#wfCandFile');
    var f = input && input.files && input.files[0];
    if (!f) { setCandStatus('先选一份简历文件（pdf / docx / doc / pptx / xlsx / html / txt / md）', 'err'); return; }
    var btn = $('#wfCandExtract');
    wfCandBusy = true;
    if (btn) btn.disabled = true;
    setCandStatus('正在读「' + f.name + '」的正文并交给全局默认模型（一次调用，可能要等十几秒）…', '');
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
        // 草稿的来历继续沿用盘上那一份：模型给的 id 后端已经抹掉，这里也不许让新档案顶掉旧档案。
        c.id = wfCandMeta.id;
        c.created_at = wfCandMeta.createdAt;
        c.status = wfCandMeta.status;
        c.resume_path = (d && d.resumePath) || '';
        wfFillCandForm(c, (d && d.missing) || [], '');
        setCandStatus('已用模型「' + ((d && d.model) || '') + '」从 ' + ((d && d.chars) || 0) +
          ' 字正文生成草稿，请逐项核对后再保存' + (candHasName(c) ? '' : '（这份草稿连姓名都没有，先补上）'),
          candHasName(c) ? 'ok' : 'warn');
        toast('草稿已生成，核对后点「保存档案」', 'ok');
      })
      .catch(function (e) {
        // 服务端已经点名是哪一步坏的（格式不支持／正文读出来是空的／模型没配／回的是自然语言）。
        // 表单这时保持原样：失败不该把手上那份还能用的档案抹掉。
        setCandStatus('生成失败：' + ((e && e.message) || '服务未响应'), 'err');
      })
      .then(function () {
        wfCandBusy = false;
        if (btn) btn.disabled = false;
      });
  }

  function candHasName(c) {
    return !!(c && (c.name || '').trim());
  }

  /** 保存落盘：成功后用服务端回的那一份重画（id 与 updated_at 由它定，前端不许自己编时间）。 */
  function wfCandSave() {
    if (wfCandBusy) return;
    var btn = $('#wfCandSave');
    wfCandBusy = true;
    if (btn) btn.disabled = true;
    setCandStatus('正在保存…', '');
    api('PUT', '/api/ai/workflows/candidate', wfCandBody()).then(function (d) {
      var c = (d && d.candidate) || {};
      wfFillCandForm(c, (d && d.missing) || [], '');
      setCandStatus('已保存到盘上。' + candSummary(c), 'ok');
      toast('档案已保存，下一轮自动投递就现读它', 'ok');
    }).catch(function (e) {
      setCandStatus('保存失败：' + ((e && e.message) || '服务未响应'), 'err');
    }).then(function () {
      wfCandBusy = false;
      if (btn) btn.disabled = false;
    });
  }
