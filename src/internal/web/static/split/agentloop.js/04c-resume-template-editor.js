  // ---------- 「模板」栏「改模板」那一页：一句提示词改模板 + 手改模板代码 ----------
  //
  // 2026-10-24 用户裁定「增加 tab，第一 tab 用来通过提示词修改选中的模板页面，也可手动调整模板代码」。
  // 骨架（页签钮 + 那一格 pane）在 04a，事件委托也在 04a（那里那套钩子是全局的），
  // 这一片只住**这一页自己的三趟动作**：读源码、按提示词改、保存代码。
  // 拆出来而不是塞进 04a：那一一片已经顶在 1000 行体量围栏上，且这三趟各自的回执写法都不短。
  //
  // 三条口径，改这一片前先读：
  //  1. **改的是代码格里那一版字节**，不是盘上那份：用户在代码格改了一处、再写一句「把标题放大」，
  //     拿盘上那份去改就等于把他刚改的那一处悄悄丢掉（没有回执的丢稿）。所以 revise 那趟把
  //     html 一起交上去，后端只在 html 为空时才回落到盘上。
  //  2. **出厂那 9 套也改得动**：它们不再是二进制里的字节，而是模板库里「内置」那一层的真文件
  //     （启动时从 go:embed 释放出来，只补缺失、已存在一律不动），所以改完重启还是改过那一版。
  //     这一页**只有一条出路＝覆盖当前选中的那一份**：2026-10-24 用户裁定「去掉下面另存功能」，
  //     「另存为」那一格连同请求里的 `as` 字段一起撤掉（后端那条腿还在，只是这一页不再走到）。
  //     界面上那一枚 .rtp-edit-src 照旧在动手之前点破后果（覆盖哪一份、重启会不会被冲掉）。
  //  3. **code 与 codeFor 成对记**：代码格里的字节属于哪一份模板，必须跟着它一起记账。
  //     只记 code 不记它是谁的，换一行之后代码格里还留着上一份的字节，一保存就写到别的模板上——
  //     这正是 alResumeTemplateSelect 里换选中就作废代码格那一句的理由。
  //
  // 三条后端出口（全在 loop_handler_resume_template.go）：
  //   GET  /resume-templates/source?template=<id>  取源码（格式化过的那一版，出厂那 9 套同样读得到、改得动）
  //   POST /resume-templates/source               {template, html} 手改代码写回
  //   POST /resume-templates/revise               {template, prompt, html} 交后台 agent 改

  /**
   * 读当前选中那份模板的源码（懒加载：选中换过才读，切页签来回切不重复发）。
   *
   * 返回 Promise 只是为了「改完/存完」那两处能接着做事；读失败不落 code、留一格空框并报错——
   * 用一份空字符串当源码是更糟的：它长得跟「这份模板本来就是空的」一模一样，
   * 而保存下去会把那一份真模板整个清成空文件。
   */
  function alRtpEditEnsure(m) {
    var st = m._rtp;
    if (!st || !st.panel) return Promise.resolve();
    if (!st.sel) return Promise.resolve();
    if (st.codeFor === st.sel && st.code) return Promise.resolve();
    if (st.edBusy) return Promise.resolve();
    st.edBusy = true; alResumeTemplatePaint(m);
    return api('GET', alResumeTemplateUrl('/source?template=' + encodeURIComponent(st.sel)))
      .then(function (d) {
        st.code = (d && d.html) || '';
        st.codeFor = st.sel;
        st.codeDirty = false;
        st.error = '';
      }, function (e) {
        st.code = '';
        st.codeFor = '';
        st.error = (e && e.message) || '读取模板源码失败';
      }).then(function () {
        st.edBusy = false;
        alResumeTemplatePaint(m);
      });
  }

  /** 「改模板」那一页的重画：代码格 / 那句来源说明 / 那颗钮的三样同步状态。 */
  function alRtpEditPaint(m) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    // 代码格只在「内容与状态里那份不一样」时才写：人正在打字时两边是一致的（input 那条监听
    // 每次都把 DOM 写回 st.code），重画便不再打断他（跳光标、吞字符都是这种写法惹的）。
    var box = alResumeTemplateEl(m, 'edcode');
    if (box && box.value !== st.code) box.value = st.code;
    // 那句来源说明：出厂 ⇒ 点破「改的就是 内置/ 那一层那一份，重启不会被冲回出厂值」；我的 ⇒ 点破「保存即覆盖」。
    // 两条都是把后果说在动手之前——出厂那一条曾经说的是「改不动」，2026-10-24 落盘之后它不成立了。
    var src = alResumeTemplateEl(m, 'edsrc');
    if (src) {
      var row = alRtpRow(m, st.sel);
      if (!st.sel) src.textContent = '';
      else if (row && row.builtin) src.textContent = '出厂模板：保存就改「内置」目录里那一份，下次启动不会把它冲回出厂值';
      else src.textContent = '我的模板：保存就直接覆盖这一份';
    }
    // 那颗钮自己得有动静（与上传那颗同一手）：这一趟同步等模型，短则几秒长则几十秒。
    // ⚠ 没写提示词时**不禁用**：那颗按下去正是「先写一句要怎么改」那句提示的出处，
    //   禁用它等于把唯一的报错口也堵上。
    var go = alResumeTemplateEl(m, 'edgo');
    if (go) go.disabled = !!st.edBusy;
    var spin = alRtpGoEl(m, 'edspin');
    if (spin) spin.hidden = !st.edBusy;
    var txt = alRtpGoEl(m, 'edtext');
    if (txt) txt.textContent = st.edBusy ? '正在改…' : '按提示词改';
  }

  /** 「放弃改动」：把代码格读回库里那一版（作废本地那份）。 */
  function alRtpEditRevert(m) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    if (!st.sel) { st.error = '先在左边选一份模板'; alResumeTemplatePaint(m); return; }
    st.codeFor = '';   // 作废 ⇒ alRtpEditEnsure 会真的再去读一次
    st.codeDirty = false;
    st.error = '';
    st.receipt = '';
    alRtpEditEnsure(m);
  }

  /**
   * 保存手改的代码（只覆盖当前选中的那一份，2026-10-24 裁定撤掉了「另存为」）。
   *
   * 存完把列表整份重拉并选中它：列表上那一行就是刚写回去的那一份，
   * 「存了但列表里没有」与「没存」对用户是同一件事，而下一轮画布用的是列表里那一行。
   */
  function alResumeTemplateSaveCode(m) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    if (!st.sel) { st.error = '先在左边选一份模板'; alResumeTemplatePaint(m); return; }
    var box = alResumeTemplateEl(m, 'edcode');
    var html = box ? box.value : st.code;
    if (!String(html || '').trim()) {
      st.error = '模板代码是空的，没有保存——改坏了请用「放弃改动」读回原来那份';
      alResumeTemplatePaint(m);
      return;
    }
    if (st.edBusy) return;
    st.edBusy = true; st.error = ''; st.receipt = '';
    alResumeTemplatePaint(m);
    api('POST', alResumeTemplateUrl('/source'), { template: st.sel, html: html })
      .then(function (d) {
        var id = (d && d.template) || st.sel;
        // 落盘的字节就是刚交上去的这一版：codeFor 记成**后端净化后的 id**（撞名时它可能与 st.sel 不同），
        // 不写回就成了「改完了但改的是哪一份说不清」。
        st.code = html;
        st.codeDirty = false;
        st.receipt = '已保存模板「' + id + '」';
        st.loaded = false;
        return alResumeTemplateAskList(m).then(function () {
          st.codeFor = id;
          if (alRtpRow(m, id)) { alResumeTemplateSelect(m, id); return; }
          alResumeTemplatePaint(m);
        });
      }, function (e) {
        st.error = (e && e.message) || '保存模板代码失败';
      })
      .then(function () { st.edBusy = false; alResumeTemplatePaint(m); });
  }

  /**
   * 按提示词改当前这份模板（后台 agent 那一趟，同步等）。
   *
   * 等待期间占 .rtp-notice 那一句（st.busyText），并且**不占 st.busy**——
   * 那一枚是上传那一趟的闸门（占了会让「上传」误报「上一份还在整理中」），
   * 两趟可以同时各跑各的，所以重画那一行按 (st.busy || st.edBusy) 判。
   */
  function alResumeTemplateRevise(m) {
    var st = m._rtp;
    if (!st || !st.panel) return;
    if (!st.sel) { st.error = '先在左边选一份模板，再写要怎么改它'; alResumeTemplatePaint(m); return; }
    var promptBox = alResumeTemplateEl(m, 'edprompt');
    var prompt = promptBox ? String(promptBox.value || '').trim() : '';
    if (!prompt) {
      st.error = '先写一句要怎么改（例如「左侧栏改成深色」），再点「按提示词改」';
      alResumeTemplatePaint(m);
      return;
    }
    if (st.edBusy) return;
    var box = alResumeTemplateEl(m, 'edcode');
    var html = box ? box.value : st.code;
    var row = alRtpRow(m, st.sel);
    var name = (row && row.name) || st.sel;
    st.edBusy = true; st.error = ''; st.receipt = '';
    st.busyText = '正在按你的要求改「' + name + '」…';
    alResumeTemplatePaint(m);
    var newID = '';
    var receipt = '';
    api('POST', alResumeTemplateUrl('/revise'), { template: st.sel, prompt: prompt, html: html })
      .then(function (d) {
        newID = (d && d.template) || st.sel;
        // 代码格换成 agent 改完的那一版（后端格式化过的那一版，见 getResumeTemplateSource）：
        // 它与盘上那份只差空白，所以这一格照旧是能直接接着手改、点保存就写回去的起点。
        st.code = (d && d.html) || html;
        st.codeDirty = false;
        if (promptBox) promptBox.value = '';
        // 回执点名改到了哪一份 + 烧了几轮模型：只说「改好了」是不够的，
        // 左栏上哪一行变了，用户得能在这一句里读出来。
        receipt = '已按提示词改成「' + newID + '」' +
          (d && d.attempts ? '，模型跑了 ' + d.attempts + ' 轮' : '');
        st.loaded = false;
        return alResumeTemplateAskList(m).then(function () {
          st.receipt = receipt;
          st.codeFor = newID;
          if (alRtpRow(m, newID)) { alResumeTemplateSelect(m, newID); return; }
          alResumeTemplatePaint(m);
        });
      }, function (e) {
        // 改失败时代码格**原样留着**：那一格是他自己可能刚改过的字节，
        // 而这一趟本来就没落盘（后端不成功一个字节都不写），把它清成空就是二次损失。
        st.error = (e && e.message) || '按提示词改模板失败';
      })
      .then(function () {
        st.edBusy = false;
        st.busyText = '';
        alResumeTemplatePaint(m);
      });
  }
