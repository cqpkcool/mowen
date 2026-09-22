  // ==================== 自定义对话框（替代原生 confirm / prompt）====================

  /**
   * 自定义确认对话框。返回 Promise<boolean>，true=确定，false=取消/关闭。
   * 与现有 .modal 样式体系一致，不使用浏览器原生 window.confirm。
   */
  function confirmDialog(msg) {
    return new Promise(function (resolve) {
      var overlay = document.createElement('div');
      overlay.className = 'modal';
      var box = document.createElement('div');
      box.className = 'modal-box';
      box.style.width = '400px';

      var head = el('div', 'modal-head');
      head.appendChild(document.createTextNode('确认'));
      var closeBtn = document.createElement('button');
      closeBtn.className = 'x';
      closeBtn.textContent = '\u00d7';
      closeBtn.addEventListener('click', function () { overlay.remove(); resolve(false); });
      head.appendChild(closeBtn);

      var body = el('div', 'modal-body');
      body.style.padding = '20px 14px';
      body.style.fontSize = '14px';
      body.style.lineHeight = '1.6';
      body.style.color = 'var(--text)';
      body.textContent = msg;

      var foot = el('div', 'modal-foot');
      foot.style.justifyContent = 'flex-end';
      var btnOk = mkBtn('确定', 'btn primary', function () { overlay.remove(); resolve(true); });
      var btnCancel = mkBtn('取消', 'btn ghost', function () { overlay.remove(); resolve(false); });
      foot.appendChild(btnCancel);
      foot.appendChild(btnOk);

      box.appendChild(head);
      box.appendChild(body);
      box.appendChild(foot);
      overlay.appendChild(box);

      // 点击遮罩层关闭（视为取消）
      overlay.addEventListener('click', function (e) { if (e.target === overlay) { overlay.remove(); resolve(false); } });

      document.body.appendChild(overlay);
      // 聚焦确定按钮，支持 Enter 键
      btnOk.focus();
      overlay.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); btnOk.click(); }
        if (e.key === 'Escape') { e.preventDefault(); btnCancel.click(); }
      });
    });
  }

  /**
   * 自定义输入对话框。返回 Promise<string|null>，null=取消/关闭。
   * 与现有 .modal 样式体系一致，不使用浏览器原生 window.prompt。
   */
  function promptDialog(msg, defaultVal) {
    defaultVal = defaultVal || '';
    return new Promise(function (resolve) {
      var overlay = document.createElement('div');
      overlay.className = 'modal';
      var box = document.createElement('div');
      box.className = 'modal-box';
      box.style.width = '420px';

      var head = el('div', 'modal-head');
      head.appendChild(document.createTextNode('输入'));
      var closeBtn = document.createElement('button');
      closeBtn.className = 'x';
      closeBtn.textContent = '\u00d7';
      closeBtn.addEventListener('click', function () { overlay.remove(); resolve(null); });
      head.appendChild(closeBtn);

      var body = el('div', 'modal-body');
      var label = el('label', '', msg);
      var input = document.createElement('input');
      input.type = 'text';
      input.value = defaultVal;
      input.style.width = '100%';
      label.appendChild(input);
      body.appendChild(label);

      var foot = el('div', 'modal-foot');
      foot.style.justifyContent = 'flex-end';
      var btnOk = mkBtn('确定', 'btn primary', function () { overlay.remove(); resolve(input.value.trim() || null); });
      var btnCancel = mkBtn('取消', 'btn ghost', function () { overlay.remove(); resolve(null); });
      foot.appendChild(btnCancel);
      foot.appendChild(btnOk);

      box.appendChild(head);
      box.appendChild(body);
      box.appendChild(foot);
      overlay.appendChild(box);

      overlay.addEventListener('click', function (e) { if (e.target === overlay) { overlay.remove(); resolve(null); } });

      document.body.appendChild(overlay);
      // 自动聚焦输入框并全选
      input.focus();
      input.select();
      // Enter 确认、Escape 取消
      input.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); btnOk.click(); }
        if (e.key === 'Escape') { e.preventDefault(); btnCancel.click(); }
      });
    });
  }

  function closeCurrentChat() {
    // 主动断开旧流、清运行态，回到空态（中间 chat 区隐藏）
    resetChatState();
    S.worker = null;
    S.currentStudio = null; // 关闭主区同时退出工作室（col-mid 与工作室选择绑定）
    S.sessionId = '';
    localStorage.removeItem(LS_WORKER);
    localStorage.removeItem(LS_SESSION);
    clearAttachments();
    renderWorkers();
    // 工作室模块下退出工作室：清委员会面板 + 刷新列表 active 态
    clearCommitteePanel();
    renderChatHeader();
    setChatEnabled(false);
  }

  // ============================================================ 上下文用量（dock-accordion 内嵌面板）
  var S_ctxUsage = null; // 缓存最近一次数据
  var ctxLoaded = false;  // 是否已加载过（避免重复展开加载）
  var ctxBuildInfoEscHandler = null; // 「消息构建说明」弹窗的 ESC 关闭处理器（模块级，便于子窗体打开时判断是否拦截）
  var ctxCatPopupEscHandler = null;  // 「分类详情」弹窗的 ESC 关闭处理器（模块级，便于上层弹窗打开时拦截）

  /** 加载上下文用量数据并渲染到 dock 面板 */
  function loadCtxUsage() {
    var body = $('#ctxDockBody');
    if (body) body.innerHTML = '<div class="ctx-loading">加载中…</div>';
    return api('GET', API + '/' + S.worker.id + '/context-usage')
      .then(function (d) { S_ctxUsage = d; ctxLoaded = true; renderCtxUsage(d); })
      .catch(function () {
        // API 不存在时用本地估算兜底
        var est = estimateCtxUsage();
        ctxLoaded = true;
        renderCtxUsage(est);
      });
  }

  /**
   * 渲染上下文用量面板。
   * 数据格式：{ totalTokens, usedTokens, maxTokens, categories: [{ name, label, color, pct, chars, textPreview?, sub?: [] }] }
   * 点击分类项展开详情（公式 / 文本长度 / 文本预览 / 压缩按钮）。
   */
  function renderCtxUsage(d) {
    var body = $('#ctxDockBody');
    if (!d || !d.totalTokens) {
      body.innerHTML = '<div class="ctx-empty">暂无用量数据</div>';
      return;
    }

    var maxTok = d.maxTokens || d.totalTokens;
    var usedTok = d.usedTokens || 0;
    var sentTok = d.sentTokens || usedTok;  // 后端提供 sentTokens 时优先使用，否则 fallback 到 usedTokens
    var sentPct = maxTok > 0 ? ((sentTok / maxTok) * 100).toFixed(1) : '0.0';
    var level = sentPct < 60 ? 'low' : (sentPct < 85 ? 'mid' : 'high');
    var autoCompressed = d.autoCompressed;
    var cats = d.categories || [];
    var totalChars = d.totalChars || 0;
    var sentSource = d.sentSource || 'estimate';
    var comp = d.compression || {};

    // 压缩文案：有真实压缩次数时展示「自动压缩 N 次 · 本次折叠/丢弃明细 · 触发(原因分布)」，否则「未触发」。
    var compText = '自动压缩未触发';
    if (autoCompressed && comp.count) {
      compText = '自动压缩 ' + comp.count + ' 次';
      var parts = [];
      if (comp.lastCompacted) parts.push('摘要折叠 ' + comp.lastCompacted);
      if (comp.lastDropped) parts.push('丢弃 ' + comp.lastDropped);
      if (comp.lastShrunk) parts.push('工具折叠 ' + comp.lastShrunk);
      if (parts.length) compText += ' · 本次' + parts.join(' / ');
      // P5：触发原因分布（overBudget / periodic / overBudget+periodic）。
      if (comp.reasons && typeof comp.reasons === 'object') {
        var rs = [];
        for (var rk in comp.reasons) {
          if (Object.prototype.hasOwnProperty.call(comp.reasons, rk)) rs.push(rk + '×' + comp.reasons[rk]);
        }
        if (rs.length) compText += ' · 触发(' + rs.join(' / ') + ')';
      }
    }

    var html = '<div class="ctx-total">';
    html += '<div class="ctx-pct">' + sentPct + '%</div>';
    var srcLabel = sentSource === 'usage' ? '真实用量'
      : (sentSource === 'compression' ? '压缩后估算' : '未压缩估算（存储）');
    html += '<div class="ctx-pct-detail">实际发送 ' + fmtChars(sentTok) + '/' + fmtChars(maxTok) + ' tokens（' + srcLabel + '）</div>';
    html += '<div class="ctx-bar-wrap"><div class="ctx-bar-fill ' + level + '" style="width:' + Math.min(sentPct, 100) + '%"></div></div>';
    html += '<div class="ctx-sub-detail">已存储 ' + fmtChars(usedTok) + ' tokens · ' + compText + '</div>';
    html += '</div>';

    // 分类列表 —— 各分类 pct 统一与 maxTokens 容量上限比（分母 = maxTokens × 2.5 字符），
    // 合计 = 当前已用内容占容量上限的总比例（非 100%）
    if (cats.length) {
      var catSumPct = cats.reduce(function(s, c) { return s + (c.pct != null ? c.pct : 0); }, 0);
      var sumLabel = catSumPct > 0 ? catSumPct.toFixed(1) + '%' : '\u2014';
      html += '<div class="ctx-cat-section-label">内容占用（占 maxTokens ' + sumLabel + '）</div>';
      html += '<ul class="ctx-cat-list">';
      cats.forEach(function (c, ci) {
      html += '<li class="ctx-cat-item" data-cat-idx="' + ci + '" data-cat-name="' + escHtml(c.name || '') + '">';
      html += '<span class="ctx-cat-dot" style="background:' + (c.color || '#888') + '"></span>';
      html += '<span class="ctx-cat-name">' + escHtml(c.label || c.name) + '</span>';
      html += '<span class="ctx-cat-preq">' + (c.chars || 0).toLocaleString() + ' 字符</span>';
      html += '<span class="ctx-cat-pct">' + (c.pct != null ? c.pct.toFixed(1) : '-') + '%</span>';
      html += '</li>';
      });
      html += '</ul>';
    }

    // 消息构建说明 —— 点击弹出详情窗体
    html += '<div class="ctx-build-info-row" id="ctxBuildInfoRow">' + CARET_SVG + ' 消息构建说明</div>';

    body.innerHTML = html;

    // 绑定分类项点击 → 弹出详情窗体（公式 / 文本长度 / 文本来源 / 文本预览 / 参数来源）
    body.querySelectorAll('.ctx-cat-item').forEach(function (item) {
      item.addEventListener('click', function () {
        var idx = this.getAttribute('data-cat-idx');
        openCtxCatPopup(idx);
      });
    });

    // 绑定「消息构建说明」点击 → 弹出详情窗体
    var buildRow = document.getElementById('ctxBuildInfoRow');
    if (buildRow) {
      buildRow.addEventListener('click', function () { openCtxBuildInfoPopup(); });
    }
  }

  /**
   * 正式应用压缩（保存）：调用 compress-context?apply=true，成功后刷新面板并关闭当前对比窗体。
   * @param fromBuildInfo 是否从「消息构建说明」弹窗触发。
   *                       为 true 时：仅关闭对比窗体，保留「消息构建说明」弹窗（前一级窗体）可见，不返回主窗体。
   *                       为 false 时：对比窗体本身即最高级，关闭即返回主窗体。
   */
  function applyCtxCompress(catName, modalEl, fromBuildInfo) {
    if (!S.worker) return;
    var saveBtn = modalEl ? modalEl.querySelector('.ctx-btn-save') : null;
    if (saveBtn) { saveBtn.disabled = true; saveBtn.textContent = '保存中…'; }
    api('POST', API + '/' + S.worker.id + '/compress-context', { category: catName, apply: true })
      .then(function (res) {
        // 仅关闭当前对比窗体
        if (modalEl) modalEl.remove();
        if (fromBuildInfo) {
          // 来自「消息构建说明」：保留该弹窗（前一级窗体），让用户回到说明而非主窗体
          var bi = document.getElementById('ctxBuildInfoModal');
          if (bi) { bi.style.display = ''; bi.classList.add('active'); }
          // 将该分类的压缩按钮标记为「已压」（独立于其他分类）
          markCbiCompressed(catName);
        }
        loadCtxUsage();
        toast('已保存压缩：' + (res.detail || catName), 'ok');
      })
      .catch(function (e) {
        if (saveBtn) { saveBtn.disabled = false; saveBtn.textContent = '保存'; }
        toast('保存失败：' + (e && e.message || '未知错误'), 'err');
      });
  }

  /**
   * 将 build-info 弹窗中指定分类的压缩按钮标记为「已压」状态。
   * 每个分类独立维护，互不影响。
   */
  function markCbiCompressed(catName) {
    var bi = document.getElementById('ctxBuildInfoModal');
    if (!bi) return;
    bi.querySelectorAll('.cbi-compress-btn[data-cbi-cat="' + catName + '"]').forEach(function (btn) {
      btn.textContent = '已压';
      btn.classList.add('compressed');
      btn.disabled = false; // 内容可能再次增长，仍允许重新压缩
    });
  }

  /** 格式化数值（加千分位）—— 共用于 build-info 弹窗的压缩文本对比 */
  function fmtVal(n) { return (n || 0).toLocaleString(); }

  /**
   * 弹出分类详情窗体（仅展示：公式 / 文本长度 / 文本来源 / 文本预览 / 参数来源，不含压缩）。
   * 压缩功能已按需求移除，弹窗内不再渲染「压缩」按钮。
   */
  function openCtxCatPopup(idx) {
    if (!S_ctxUsage || !S_ctxUsage.categories) return;
    var c = S_ctxUsage.categories[parseInt(idx, 10)];
    if (!c) return;

    var totalChars = S_ctxUsage.totalChars || 0;
    var maxTok = S_ctxUsage.maxTokens || S_ctxUsage.totalTokens || 1;
    var usedTok = S_ctxUsage.usedTokens || 0;
    var cChars = c.chars || 0;

    // 公式：占比统一与 maxTokens 容量上限比（分母 = maxTokens × 2.5 字符，与后端 maxChars 一致）
    var maxChars = maxTok > 0 ? Math.round(maxTok * 2.5) : totalChars;
    var formulaHtml = '';
    if (maxChars > 0 && cChars > 0) {
      formulaHtml = cChars.toLocaleString() + ' chars / ' + maxChars.toLocaleString() + ' chars（= maxTokens × 2.5）× 100% = ' + c.pct.toFixed(1) + '%';
    } else if (maxTok > 0 && usedTok > 0) {
      var catTok = Math.round(usedTok * (c.pct || 0) / 100);
      formulaHtml = '~' + fmtChars(catTok) + ' tokens / ' + fmtChars(maxTok) + ' maxTokens ≈ ' + (c.pct || 0).toFixed(1) + '%';
    } else {
      formulaHtml = '数据不足，无法计算公式';
    }

    var html = '';
    html += '<div class="ctx-popup-head"><span class="ctx-popup-dot" style="background:' + (c.color || '#888') + '"></span>';
    html += '<span class="ctx-popup-title">' + escHtml(c.label || c.name) + '</span>';
    html += '<span class="ctx-popup-pct">' + (c.pct != null ? c.pct.toFixed(1) : '-') + '%</span>';
    html += '<button type="button" class="x ctx-popup-close" title="关闭 (ESC)">✕</button></div>';

    html += '<div class="ctx-popup-body">';
    html += '<div class="ctx-detail-formula"><span class="ctx-detail-label">计算公式</span><span class="ctx-detail-value">' + formulaHtml + '</span></div>';
    html += '<div class="ctx-detail-row"><span class="ctx-detail-label">文本长度</span><span class="ctx-detail-value ctx-detail-len">' + (cChars > 0 ? cChars.toLocaleString() + ' 字符' : '-') + '</span></div>';

    // 文本来源（后端 contextUsage 按分类返回 source 字段，标注 DB 表/列/字段语义）
    var source = c.source || '';
    if (source) {
      html += '<div class="ctx-detail-row ctx-detail-source"><span class="ctx-detail-label">文本来源</span>';
      html += '<span class="ctx-detail-value">' + formatSourceHtml(source) + '</span></div>';
    }

    var preview = c.textPreview || '';
    if (preview) {
      var truncated = preview.length > 600 ? preview.slice(0, 600) + '…' : preview;
      html += '<div class="ctx-detail-text-block"><span class="ctx-detail-label">文本预览</span>';
      html += '<pre class="ctx-text-preview">' + escHtml(truncated) + '</pre></div>';
    }

    if (c.sub && c.sub.length) {
      html += '<ul class="ctx-sub-list">';
      c.sub.forEach(function (s) {
        html += '<li class="ctx-sub-item">';
        html += '<span class="ctx-sub-name">' + escHtml(s.label || s.name) + '</span>';
        html += '<span class="ctx-sub-pct">' + (s.pct != null ? s.pct.toFixed(1) : '-') + '%</span>';
        if (s.chars) html += '<span class="ctx-sub-chars">' + s.chars.toLocaleString() + ' chars</span>';
        html += '</li>';
      });
      html += '</ul>';
    }
    html += '</div>'; // body

    // 参数来源说明
    html += '<div class="ctx-popup-params">';
    html += '<div class="ctx-params-title">参数来源</div>';
    html += '<table class="ctx-params-table"><tbody>';
    html += '<tr><td class="ctx-param-name">totalChars</td><td class="ctx-param-value">' + totalChars.toLocaleString() + '</td><td class="ctx-param-src">系统提示词长度 + 对话消息内容长度（含 tool_calls 双倍计重）</td></tr>';
    html += '<tr><td class="ctx-param-name">maxTokens</td><td class="ctx-param-value">' + maxTok.toLocaleString() + '</td><td class="ctx-param-src">配置项 ai.context.maxTokens（默认 128000，可在「全局配置 / 员工运行参数」修改）</td></tr>';
    html += '<tr><td class="ctx-param-name">charToToken</td><td class="ctx-param-value">2.5</td><td class="ctx-param-src">字符→Token 换算系数</td></tr>';
    html += '<tr><td class="ctx-param-name">usedTokens</td><td class="ctx-param-value">' + usedTok.toLocaleString() + '</td><td class="ctx-param-src">⌊ totalChars ÷ charToToken ⌋</td></tr>';
    html += '</tbody></table>';
    html += '</div>';

    // 创建/复用弹窗
    var popup = document.getElementById('ctxCatPopup');
    if (!popup) {
      popup = document.createElement('div');
      popup.id = 'ctxCatPopup';
      popup.className = 'ctx-popup-overlay';
      document.body.appendChild(popup);
      popup.addEventListener('click', function (e) { if (e.target === popup) closeCtxCatPopup(); });
    }
    html = '<div class="ctx-popup">' + html + '</div>';
    popup.innerHTML = html;
    popup.classList.add('active');

    // 绑定关闭按钮（✕）
    popup.querySelector('.ctx-popup-close').addEventListener('click', function () { closeCtxCatPopup(); });

    // ESC 关闭（若 build-info 弹窗已开则不拦截，交由它处理）
    ctxCatPopupEscHandler = function (e) {
      if (e.key !== 'Escape') return;
      if (document.getElementById('ctxBuildInfoModal')) return;
      closeCtxCatPopup();
    };
    document.addEventListener('keydown', ctxCatPopupEscHandler);
  }

  function closeCtxCatPopup() {
    var p = document.getElementById('ctxCatPopup');
    if (p) p.classList.remove('active');
    if (ctxCatPopupEscHandler) {
      document.removeEventListener('keydown', ctxCatPopupEscHandler);
      ctxCatPopupEscHandler = null;
    }
  }

  /** 弹出「消息构建说明」全屏详情窗体（fullscreen-modal 风格） */
  function openCtxBuildInfoPopup() {
    // 移除已有实例
    var existing = document.getElementById('ctxBuildInfoModal');
    if (existing) existing.remove();

    var modal = document.createElement('div');
    modal.id = 'ctxBuildInfoModal';
    modal.className = 'fullscreen-modal ctx-build-info-modal';
    modal.addEventListener('click', function (e) { if (e.target === modal) closeCtxBuildInfoPopup(); });

    // ══ header（close-btn 通过 JS 绑定，确保同时移除模块级 ESC 处理器）══

    // ---- header（dock-tabs 多 tab：4 个章节各对应一个 tab，点击切换 body） ----
    var hdr = '<div class="modal-header">';
    hdr += '<div class="header-left dock-tabs">';
    hdr += '<div class="dock-tab active" data-tab="data-source" id="cbiTabData">数据来源</div>';
    hdr += '<div class="dock-tab" data-tab="compress" id="cbiTabCompress">自动压缩</div>';
    hdr += '<div class="dock-tab" data-tab="trigger" id="cbiTabTrigger">触发与接口</div>';
    hdr += '<div class="dock-tab" data-tab="config" id="cbiTabConfig">配置文件路径</div>';
    hdr += '</div>';
    hdr += '<div class="header-actions"><span class="close-btn ctx-build-info-close" title="关闭 (ESC)">✕</span></div>';
    hdr += '</div>';

    // ---- body：4 个 modal-body 对应 4 个 tab（第一个默认 active） ----
    var bd = '';
    bd += '<div class="modal-body active" data-tab="data-source" style="flex-direction:column;overflow:auto;padding:20px 28px">';

    // ═══ Tab 1: 数据来源（5列：分类/来源/计算方式/全局配置保存位置/个人配置保存位置[含压缩]）═══
    bd += '<div class="cbi-section"><div class="cbi-section-title">一、数据来源</div>';
    bd += '<p class="cbi-desc">上下文用量面板中各分类的数据读取来源与字符计算方式。所有「已存储」值均从数据库 / 运行时内存实时读取。</p>';
    bd += '<div class="cbi-table-wrap"><table class="cbi-table"><thead><tr>';
    bd += '<th>分类</th><th>来源</th><th>计算方式</th><th>全局配置保存位置</th><th>个人配置保存位置</th>';
    bd += '</tr></thead><tbody>';
    // system — 可压缩
    bd += '<tr><td>系统提示词</td><td><code>worker.systemPrompt</code></td><td>字符串 <code>.length</code></td>';
    bd += '<td><code>ai-default-specs.properties</code><br><span class="cbi-path">classpath 配置层资源（随 jar 发布），运行时加载，非硬编码 Java 常量</span><br><code>&lt;rootDir&gt;/config.properties</code><br><span class="cbi-path">rootDir 默认 .mowen，即 &lt;项目根&gt;/.mowen/config.properties；首启由该资源 seed 生成，运行期可编辑</span><br><button type="button" class="cbi-compress-btn" data-cbi-cat="system" title="压缩系统提示词并查看前后文本对比">压缩</button></td>';
    bd += '<td><code>workers</code> 表 <code>system_prompt</code> 列<br><span class="cbi-path">per-worker 运行时编辑落库（员工级 systemPrompt 覆盖默认值）</span><br><button type="button" class="cbi-compress-btn" data-cbi-cat="system" title="压缩系统提示词并查看前后文本对比">压缩</button></td></tr>';
    // messages — 可压缩
    bd += '<tr><td>对话消息</td><td><code>messages</code> 表<br>(<code>IConversationDao.listByWorker</code>)</td><td>各条 <code>content.length</code> 累加；<br><code>tool_calls</code> 双倍计重（×2）</td>';
    bd += '<td>—（纯 DB 数据，无全局配置项）<br><button type="button" class="cbi-compress-btn" data-cbi-cat="messages" title="删除旧消息并查看前后文本对比">压缩</button></td>';
    bd += '<td><code>messages</code> 表 <code>content</code> / <code>tool_calls</code> 列<br><span class="cbi-path">经 worker_sessions.worker_id 关联当前 worker；按 seq 排序</span><br><button type="button" class="cbi-compress-btn" data-cbi-cat="messages" title="删除旧消息并查看前后文本对比">压缩</button></td></tr>';
    // tools — 不可压缩
    bd += '<tr><td>工具及子智能体</td><td>对话消息的估算子集</td><td><code>msgChars × 30%</code><br>（内置工具 60% + 子智能体 40%）</td>';
    bd += '<td><code>ai.worker.defaults.tools</code><br><span class="cbi-path">配置层资源内置 → &lt;rootDir&gt;/config.properties，JSON tools.enabled/disabled</span></td>';
    bd += '<td><code>workers</code> 表 <code>config</code> 列<br><span class="cbi-path">JSON: config.tools（员工级工具覆盖）</span><br><span class="cbi-na">估算值</span></td></tr>';
    // skills — 可压缩
    bd += '<tr><td>技能 (Skills)</td><td><code>worker.userMemory</code></td><td>字符串 <code>.length</code></td>';
    bd += '<td><code>ai.worker.defaults.skills</code><br><span class="cbi-path">配置层资源内置 → &lt;rootDir&gt;/config.properties，JSON skills.enabled/disabled</span><br><button type="button" class="cbi-compress-btn" data-cbi-cat="skills" title="清空技能内容并查看前后文本对比">压缩</button></td>';
    bd += '<td><code>workers</code> 表 <code>user_memory</code> 列<br><span class="cbi-path">per-worker 长期记忆（JSON: userMemory 原文），运行时编辑落库</span><br><button type="button" class="cbi-compress-btn" data-cbi-cat="skills" title="清空技能内容并查看前后文本对比">压缩</button></td></tr>';
    // connectors — 不可压缩
    bd += '<tr><td>连接器及 MCP</td><td>MCP 工具调用结果</td><td>已计入「工具及子智能体」分类<br>（不单独统计）</td>';
    bd += '<td><code>ai.worker.defaults.mcp</code><br><span class="cbi-path">配置层资源内置 → &lt;rootDir&gt;/config.properties，JSON mcp.enabled/disabled</span></td>';
    bd += '<td><code>workers</code> 表 <code>config</code> 列<br><span class="cbi-path">JSON: config.mcp（员工级 MCP 配置）</span><br><span class="cbi-na">无存储</span></td></tr>';
    bd += '</tbody></table></div></div>';
    bd += '</div>'; // end tab1

    // ═══ Tab 2: 自动压缩方式（MessageBuilder.buildDetailed）═══
    bd += '<div class="modal-body" data-tab="compress" style="flex-direction:column;overflow:auto;padding:20px 28px">';
    bd += '<div class="cbi-section"><div class="cbi-section-title">二、自动压缩方式（MessageBuilder.buildDetailed）</div>';
    bd += '<p class="cbi-desc">每轮对话调用 <code>DefaultAgent.prepareContext()</code> → <code>MessageBuilder.buildDetailed(messages, charBudget)</code> 时，当原始总字符数超过预算即自动执行以下策略链。压缩后实际发送量（sentTokens）远小于 DB 存储量（usedTokens）。</p>';
    bd += '<div class="cbi-table-wrap"><table class="cbi-table"><thead><tr><th>策略</th><th>说明</th><th>配置项</th><th>全局默认</th><th>保存位置</th></tr></thead><tbody>';
    bd += '<tr><td>Head 保护</td><td>系统提示 + 开头 N 条消息永远保留，不被丢弃</td><td><code>ai.context.headProtect</code></td><td><b>3</b> 条</td><td><code>config.properties</code></td></tr>';
    bd += '<tr><td>Tail 保护</td><td>按字符预算从最新往前保留最近窗口</td><td><code>ai.context.tailRatio</code></td><td><b>16%</b> of budget</td><td><code>config.properties</code></td></tr>';
    bd += '<tr><td>工具结果瘦身</td><td>旧区工具结果超阈值 → 折叠为单行摘要</td><td><code>ai.context.toolResultMaxChars</code></td><td><b>4000</b> 字符</td><td><code>config.properties</code></td></tr>';
    bd += '<tr><td>工具去重</td><td>同名+同内容的相邻工具结果 → 标注省略</td><td>内置逻辑</td><td>—</td><td>无独立配置</td></tr>';
    bd += '<tr><td>安全边界对齐</td><td>绝不拆散 assistant <code>tool_calls</code> 与其 <code>tool</code> 结果</td><td>OpenAI 兼容约束</td><td>—</td><td>硬编码</td></tr>';
    bd += '<tr><td>预算兜底丢弃</td><td>仍超预算时从最旧侧丢弃（tool 组原子移除）</td><td><code>ai.context.charBudget</code></td><td><b>48000</b> 字符</td><td><code>config.properties</code></td></tr>';
    bd += '</tbody></table></div></div>';
    bd += '</div>'; // end tab2

    // ═══ Tab 3: 触发条件 & 手动接口 ═══
    bd += '<div class="modal-body" data-tab="trigger" style="flex-direction:column;overflow:auto;padding:20px 28px">';
    bd += '<div class="cbi-section"><div class="cbi-section-title">三、触发条件 &amp; 手动接口</div>';
    bd += '<div class="cbi-text-block">';
    bd += '<div class="cbi-item"><b>自动压缩触发：</b>每轮对话调用 <code>MessageBuilder.buildDetailed()</code>，当原始消息总字符数 &gt; <code>charBudget</code>（默认 48000）时自动执行上述全部压缩策略。压缩后实际发送量（sentTokens）远小于 DB 存储量（usedTokens），面板同时展示两者以区分「存储用量」与「实际发送量」。</div>';
    bd += '<div class="cbi-item"><b>手动压缩接口：</b><code>POST /api/ai/workers/:id/compress-context</code><br>Body: <code>{"category":"messages"|"system"|"skills"|"tools"|"connectors"}</code><br>直接操作数据库删除/截断指定分类的存储内容，成功后自动刷新面板数据。</div>';
    bd += '<div class="cbi-item"><b>容量上限：</b><code>ai.context.maxTokens</code>（默认 <b>128000</b> tokens），用于面板占比计算和用量告警阈值。修改后即时生效，无需重启。</div>';
    bd += '<div class="cbi-item"><b>Token 换算：</b><code>usedTokens = ⌊ totalChars ÷ 2.5 ⌋</code>（中文字符约 1 token ≈ 2~3 chars，英文约 1 token ≈ 4 chars，取折中系数 2.5）。</div>';
    bd += '</div></div>';
    bd += '</div>'; // end tab3

    // ═══ Tab 4: 配置文件路径汇总 ═══
    bd += '<div class="modal-body" data-tab="config" style="flex-direction:column;overflow:auto;padding:20px 28px">';
    bd += '<div class="cbi-section"><div class="cbi-section-title">四、配置文件路径汇总</div>';
    bd += '<div class="cbi-table-wrap"><table class="cbi-table cbi-path-table"><thead><tr><th>层级</th><th>路径</th><th>说明</th><th>生效时机</th></tr></thead><tbody>';
    bd += '<tr><td>L0 内置默认</td><td><code>ai-default-specs.properties</code></td><td>classpath 配置层资源（随 jar 发布），含 key / 默认值 / 注释，运行时被 AiManagementConfig 加载</td><td>打包时固定，无需编译 Java 即可改</td></tr>';
    bd += '<tr><td>L1 本机全局</td><td><code>&lt;dataDir&gt;/config.properties</code></td><td>首次启动自动生成，由「基础信息维护」界面写入</td><td>host/port 需重启；其余热更新</td></tr>';
    bd += '<tr><td>L2 员工覆盖</td><td><code>SQLite workers 表</code></td><td>每个 worker 的 systemPrompt / userMemory / tools_config 等</td><td>运行时即时</td></tr>';
    bd += '<tr><td>L3 合并结果</td><td><code>MergedConfig</code></td><td>L2 有值用 L2，否则回落 L1，最终回落 L0</td><td>每次读取动态合并</td></tr>';
    bd += '</tbody></table></div></div>';
    bd += '</div>'; // end tab4

    modal.innerHTML = hdr + bd;
    document.body.appendChild(modal);
    requestAnimationFrame(function () { modal.classList.add('active'); });

    // 绑定 ✕ 关闭按钮（确保移除模块级 ESC 处理器）
    var closeBtn = modal.querySelector('.ctx-build-info-close');
    if (closeBtn) closeBtn.addEventListener('click', function () { closeCtxBuildInfoPopup(); });

    // 绑定「压缩」按钮 → 带文本对比的压缩
    modal.querySelectorAll('.cbi-compress-btn').forEach(function (btn) {
      btn.addEventListener('click', function (e) {
        e.stopPropagation();
        var catName = this.getAttribute('data-cbi-cat');
        cbiCompressAndShowText(catName, this);
      });
    });

    // 绑定 dock-tab 切换：点击 tab → active 切换 + 对应 body 显示
    modal.querySelectorAll('.dock-tab').forEach(function (tab) {
      tab.addEventListener('click', function () {
        var key = this.getAttribute('data-tab');
        // tab active 切换
        modal.querySelectorAll('.dock-tab').forEach(function (t) { t.classList.remove('active'); });
        this.classList.add('active');
        // body 切换（按 data-tab 匹配）
        modal.querySelectorAll('.modal-body').forEach(function (b) {
          if (b.getAttribute('data-tab') === key) b.classList.add('active');
          else b.classList.remove('active');
        });
      });
    });

    // ESC 关闭（模块级处理器，带子窗体拦截：若对比窗体仍打开，则 ESC 交给子窗体处理，不关闭本级）
    ctxBuildInfoEscHandler = function (e) {
      if (e.key !== 'Escape') return;
      if (document.getElementById('ctxTextCompareModal')) return;
      closeCtxBuildInfoPopup();
    };
    document.addEventListener('keydown', ctxBuildInfoEscHandler);
  }

  /** 关闭全屏构建说明窗体 */
  function closeCtxBuildInfoPopup() {
    if (ctxBuildInfoEscHandler) { document.removeEventListener('keydown', ctxBuildInfoEscHandler); ctxBuildInfoEscHandler = null; }
    var m = document.getElementById('ctxBuildInfoModal');
    if (m) m.remove();
  }

  /**
   * 从「消息构建说明」弹窗的压缩按钮触发：
   * 调用 compress-context 接口，获取 before/after 文本预览，弹出左右分栏文本对比窗体。
   */
  function cbiCompressAndShowText(catName, btnEl) {
    if (!S.worker || !S_ctxUsage) return;

    // 从当前面板数据取压缩前文本预览
    var cats = S_ctxUsage.categories || [];
    var catObj = null;
    for (var i = 0; i < cats.length; i++) {
      if (cats[i].name === catName) { catObj = cats[i]; break; }
    }
    var beforeText = (catObj && catObj.textPreview) || '';

    // 按钮状态（记住原始文字，完成后恢复）
    var prevLabel = btnEl.textContent || '压缩';
    btnEl.disabled = true;
    btnEl.textContent = '压缩中…';

    api('POST', API + '/' + S.worker.id + '/compress-context', { category: catName })
      .then(function (res) {
        btnEl.disabled = false;
        btnEl.textContent = prevLabel; // 恢复「压缩」或「已压」，不强制覆盖

        var afterText = (res.after && res.after.textPreview) || '';
        var detail = res.detail || '';

        // 弹出文本对比窗体（预览模式，未落库）
        openTextCompareModal(catName, catObj ? (catObj.label || catName) : catName, beforeText, afterText, res.before, res.after, detail, true);
      })
      .catch(function (e) {
        btnEl.disabled = false;
        btnEl.textContent = prevLabel; // 恢复原始状态
        toast('压缩预览失败：' + (e && e.message || '未知错误'), 'err');
      });
  }

  /**
   * 弹出文本对比全屏窗体（左右分栏：压缩前 | 压缩后）
   */
  function openTextCompareModal(catName, catLabel, beforeText, afterText, beforeStats, afterStats, detail, fromBuildInfo) {
    // 移除已有实例
    var existing = document.getElementById('ctxTextCompareModal');
    if (existing) existing.remove();

    var modal = document.createElement('div');
    modal.id = 'ctxTextCompareModal';
    modal.className = 'fullscreen-modal ctx-text-compare-modal';
    modal.addEventListener('click', function (e) { if (e.target === modal) modal.remove(); });

    // ---- header ----
    var hdr = '<div class="modal-header">';
    hdr += '<div class="header-left"><span class="fm-name">文本对比 · ' + escHtml(catLabel) + '</span></div>';
    hdr += '<div class="header-actions"><span class="close-btn" onclick="document.getElementById(\'ctxTextCompareModal\').remove()" title="关闭 (ESC)">✕</span></div>';
    hdr += '</div>';

    // ---- body ----
    var bd = '<div class="modal-body active ctc-body">';

    // 操作说明
    bd += '<div class="ctc-detail">' + escHtml(detail) + '</div>';

    // 统计摘要条
    var bChars = (beforeStats && beforeStats.catChars) || beforeText.length;
    var aChars = (afterStats && afterStats.catChars) || afterText.length;
    bd += '<div class="ctc-summary">';
    bd += '<span class="ctc-sum-before">压缩前: <b>' + fmtVal(bChars) + '</b> 字符</span>';
    bd += '<span class="ctc-sum-arrow">' + CARET_SVG + '</span>';
    bd += '<span class="ctc-sum-after">压缩后: <b>' + fmtVal(aChars) + '</b> 字符</span>';
    if (bChars > 0) {
      var reduced = bChars - aChars;
      var pct = Math.round(reduced / bChars * 100);
      bd += '<span class="ctc-sum-reduced">(减少 ' + fmtVal(reduced) + ' 字符, -' + pct + '%)</span>';
    }
    bd += '</div>';

    // 左右分栏
    bd += '<div class="ctc-panels">';
    // 左：压缩前
    bd += '<div class="ctc-panel ctc-panel-before"><div class="ctc-panel-head"><span class="ctc-panel-dot" style="background:#ef5350"></span>压缩前（原始）<span class="ctc-panel-chars">' + fmtVal(bChars) + ' chars</span></div>';
    bd += '<pre class="ctc-panel-content">' + (beforeText ? escHtml(beforeText) : '<span class="ctc-empty">（无内容）</span>') + '</pre></div>';
    // 右：压缩后
    bd += '<div class="ctc-panel ctc-panel-after"><div class="ctc-panel-head"><span class="ctc-panel-dot" style="background:#4caf50"></span>压缩后<span class="ctc-panel-chars">' + fmtVal(aChars) + ' chars</span></div>';
    bd += '<pre class="ctc-panel-content">' + (afterText ? escHtml(afterText) : '<span class="ctc-empty">（已清空）</span>') + '</pre></div>';
    bd += '</div>'; // end panels

    // 底部操作栏：返回 / 取消 / 保存
    bd += '<div class="modal-foot ctc-foot">';
    bd += '<button type="button" class="ctx-btn-return">返回</button>';
    bd += '<div class="ctx-foot-right">';
    bd += '<button type="button" class="ctx-btn-cancel">取消</button>';
    bd += '<button type="button" class="ctx-btn-save" data-cat="' + escHtml(catName) + '">保存</button>';
    bd += '</div></div>';

    bd += '</div>'; // end body

    modal.innerHTML = hdr + bd;
    document.body.appendChild(modal);
    requestAnimationFrame(function () { modal.classList.add('active'); });

    // 返回：关闭文本对比窗体（若来自「消息构建说明」，下方该弹窗仍可见）
    modal.querySelector('.ctx-btn-return').addEventListener('click', function () { modal.remove(); });
    // 取消：放弃压缩，仅关闭窗体（数据库未变动）
    modal.querySelector('.ctx-btn-cancel').addEventListener('click', function () { modal.remove(); });
    // 保存：正式应用压缩
    modal.querySelector('.ctx-btn-save').addEventListener('click', function () {
      applyCtxCompress(catName, modal, !!fromBuildInfo);
    });

    // ESC 关闭
    var escH = function (e) { if (e.key === 'Escape') { modal.remove(); document.removeEventListener('keydown', escH); } };
    document.addEventListener('keydown', escH);
  }

  /** 本地估算（API 不可用时兜底）：基于当前会话消息数和配置粗估。 */
  function estimateCtxUsage() {
    var msgs = S.messages || [];
    var sysPrompt = (S.worker && S.worker.systemPrompt) || '';
    var sysChars = (sysPrompt || '').length; // JS .length 已是字符数（非字节）
    var msgChars = 0;
    var msgTexts = [];
    msgs.forEach(function (m) {
      var c = m.content || '';
      msgChars += c.length;
      if (c) msgTexts.push((m.role || 'msg') + ': ' + c.slice(0, 120));
      if (m.tool_calls) { var tc = JSON.stringify(m.tool_calls); msgChars += tc.length * 2; msgTexts.push('tool_calls: ' + tc.slice(0, 120)); }
    });
    var toolChars = msgChars * 0.3;
    var msgCharsNet = msgChars - toolChars;
    var totalChars = Math.max(sysChars + msgChars, 1);
    var maxTokens = 192000;
    var charToToken = 2.5;
    var usedTokens = Math.round(totalChars / charToToken);
    // 占比统一与 maxTokens 容量上限比（分母 = maxTokens × charToToken 字符）
    var maxChars = Math.round(maxTokens * charToToken);

    var sysPreview = sysPrompt ? sysPrompt.slice(0, 300) : '';
    var msgPreview = msgTexts.join('\n---\n').slice(0, 300);
    var skillPreview = S.worker && S.worker.userMemory ? String(S.worker.userMemory).slice(0, 300) : '';

    // 当总字符极少时，百分比无意义，标记为 null 让前端显示 "—"
    var hasRealData = totalChars > 10;
    return {
      totalTokens: maxTokens,
      usedTokens: usedTokens,
      maxTokens: maxTokens,
      sentTokens: usedTokens,       // 与 usedTokens 一致（本地估算无压缩概念）
      autoCompressed: false,
      totalChars: totalChars,
      categories: [
        { name: 'system', label: '系统提示词', color: '#4FC3F7', pct: hasRealData ? (sysChars / maxChars * 100) : null, chars: sysChars, textPreview: sysPreview },
        { name: 'tools', label: '工具及子智能体', color: '#FFB74D', pct: hasRealData ? (toolChars / maxChars * 100) : null, chars: Math.round(toolChars),
          sub: [
            { name: 'builtin_tools', label: '内置工具', pct: hasRealData ? (toolChars * 0.6 / maxChars * 100) : null, chars: Math.round(toolChars * 0.6) },
            { name: 'sub_agents', label: '子智能体', pct: hasRealData ? (toolChars * 0.4 / maxChars * 100) : null, chars: Math.round(toolChars * 0.4) }
          ]},
        { name: 'messages', label: '对话消息', color: '#BA68C8', pct: hasRealData ? (msgCharsNet / maxChars * 100) : null, chars: Math.round(msgCharsNet), textPreview: msgPreview },
        { name: 'connectors', label: '连接器及MCP', color: '#4DD0E1', pct: 0, chars: 0 },
        { name: 'skills', label: '技能', color: '#7986CB', pct: hasRealData ? (sysChars * 0.05 / maxChars * 100) : null, chars: Math.round(sysChars * 0.05), textPreview: skillPreview }
      ]
    };
  }
  function fmtChars(n) {
    if (n >= 1000) return (n / 1000).toFixed(1) + 'K';
    return String(n);
  }

  /** 节流刷新：流式输出期间高频调用，最多每 1.5s 真正拉一次后端 */
  var ctxRefreshTimer = null;
  function requestCtxUsageRefresh() {
    if (ctxRefreshTimer) return;
    ctxRefreshTimer = setTimeout(function () {
      ctxRefreshTimer = null;
      if (S.worker) loadCtxUsage();
    }, 1500);
  }

  function selectWorker(id, opts) {
    // 切worker前：保存旧 worker 运行状态（防止 resetChatState 丢失）
    var prevId = S.worker ? S.worker.id : null;
    var prevBusy = S.busy;
    // 主动断开旧流、清运行态，让按钮立刻回到空闲
    resetChatState();
    // 恢复旧 worker 的运行状态到映射中（切换不丢失）
    if (prevId && prevBusy) _runningWorkerIds[prevId] = true;
    ctxLoaded = false; // 切 worker 后上下文需重新加载
    var db = $('#ctxDockBody'); if (db) db.innerHTML = '<div class="ctx-loading">展开后自动加载…</div>';
    return api('GET', API + '/' + id).then(function (w) {
      S.worker = w;
      // 合并后：切换员工先退出旧工作室态，再按新 worker 反查其评审委员会（by-worker 端点）
      S.currentStudio = null;
      // 切 worker 后同步快捷模型按钮（继承全局 / 独立配置）
      if (S.syncQuickModelState) S.syncQuickModelState();
      clearAttachments();
      localStorage.setItem(LS_WORKER, w.id);
      renderWorkers();
      renderChatHeader();
      setChatEnabled(true);
      S.fileDir = '.';
      var wantSession = localStorage.getItem(LS_SESSION) || '';
      // 【V8 修复】传 heavy:false 避免 loadSessions 内部副作用。
      // 原因：heavy=true 时 loadSessions 内部会自行调用 loadHistory()+resumeStream()，
      // 与 selectWorker 后续的显式调用形成重复+竞态（第二次 resumeStream 会 abortTail 第一次的连接）。
      // 改为 heavy:false：loadSessions 仅加载会话列表+设置 S.sessionId，不触发加载/续连。
      return loadSessions(wantSession, { heavy: false }).then(function () {
        // 加载完会话后尝试续连：若该 (worker,session) 真在跑，resumeStream 会把按钮切回 running
        // 【V9 修复】loadSessionTasks 返回任务列表，若有 running 任务则乐观设 busy（不等 SSE reset 帧）
        // 根因：resetChatState 先设 S.busy=false，SSE 的 reset 帧到达前按钮显示"空闲"，
        // 但任务列表已从 API 正确显示"执行中"，造成状态不一致。
        loadSessionTasks().then(function (list) {
          if (list && list.some(function (t) { return t.status === 'running'; })) {
            setBusy(true);
          }
        }).catch(function () {});
        // 切 worker 时同步刷新右侧所有 dock 面板（用已恢复的 S.fileDir，刷新不丢失）
        loadFiles(S.fileDir).catch(function () {});
        loadTodos().catch(function () {});
        loadBackgroundTasks().catch(function () {});
        // 委员会滚动同步监听只注册一次（非轮询）；面板数据刷新由服务端 SSE 事件驱动。
        ensureCommitteeScrollSync();
        if (ctxLoaded) loadCtxUsage().catch(function () {});
        // 无工作室化：选中任何员工都无条件加载其评审委员会（后端 /api/ai/workers/:wid/committee 已支持）。
        // 评审员直接归属员工，不再有「工作室」实体，因此不再把 S.currentStudio 同步为容器快照
        // （避免 chat-header 残留工作室名）；委员会面板渲染交由 renderCommittee 负责。
        loadCommittee().catch(function () { renderChatHeader(); });
        // 【绝对顺序】loadHistory 先于 resumeStream：
        // ① DOM 立即有 DB 历史（用户可见）② SSE 的 history 帧到达时原子替换（无缝）
        return loadHistory();
      }).then(function () {
        // loadHistory 渲染完 DB 历史后才打开 SSE（此时 DOM 必定非空）
        return resumeStream();
      }).then(function () {
        // 【终极安全网】仅当 loadHistory 已完成但 DOM 仍异常空白时重试。
        // 防空会话误报：若最近一次 loadHistory 返回了空列表（新会话无消息），
        // 则 DOM 空白是正常状态，不再重试。同时用 _histGen 世代守卫避免与
        // SSE history 帧等后续 loadHistory 竞态导致冗余重试。
        var snapGen = S._histGen;
        var hadData = !!S._historyHadData;  // loadHistory 是否返回过非空数据
        var retries = [500, 1500, 3000];
        retries.forEach(function(delay) {
          setTimeout(function () {
            // 世代已变或有新数据到达 → 更新路径已处理，跳过
            if (snapGen !== S._histGen) return;
            // 空会话（API 返回 []）→ DOM 空白属正常，不误报
            if (!hadData) return;
            var body = $('#chatBody');
            if (body && body.children.length === 0 && S.worker) {
              log('warn', 'render', '安全网(' + delay + 'ms): 聊天区空白(历史非空), 强制重试 loadHistory');
              safeLoadHistory('render');
            }
          }, delay);
        });
      });
    }).catch(function (e) {
      // 记住的 worker 可能已被删除：清掉记忆、刷新列表、提示用户
      if (e && e.code === 'NOT_FOUND') {
        localStorage.removeItem(LS_WORKER);
        localStorage.removeItem(LS_SESSION);
        var oldName = S.worker ? (S.worker.name || S.worker.id) : '未知';
        S.worker = null;
        renderChatHeader();
        setChatEnabled(false);
        toast('Worker「' + oldName + '」不存在，已从列表移除', 'err');
        // 异步刷新 worker 列表（让用户看到可用选项）
        loadWorkers().catch(function () {});
        return null;
      }
      throw e;
    });
  }

  /** 切换 worker 弹窗顶部 tab（横向标签）。 */
  function switchWorkerTab(tab) {
    document.querySelectorAll('#modalWorker .worker-tab').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-wtab') === tab);
    });
    document.querySelectorAll('#modalWorker .worker-tab-content').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-wtab-panel') === tab);
    });
  }

  /** 全局配置弹窗左侧分类导航切换。 */
  function switchGlobalCat(cat) {
    document.querySelectorAll('#biSidebar .wm-cat-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-cat') === cat);
    });
    document.querySelectorAll('#modalBasicInfo .wm-pane').forEach(function (p) {
      var isActive = p.getAttribute('data-panel') === cat;
      p.classList.toggle('active', isActive);
      if (isActive) {
        var header = p.querySelector('.wm-pane-header');
        var navItem = document.querySelector('#biSidebar .wm-cat-item[data-cat="' + cat + '"]');
        if (header && navItem) header.textContent = navItem.textContent;
      }
    });
  }

  /** 运行参数面板内部子分类切换（基本信息 / 调度连接 / 对话模式）。 */
  function switchRuntimeSub(sub) {
    document.querySelectorAll('#modalBasicInfo [data-panel="runtime"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalBasicInfo [data-panel="runtime"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
  }

  /** modalWorker「运行参数」面板子导航切换（调度与连接 / 对话模式 / 上下文与工具 / 护栏与安全）。 */
  function switchWorkerRuntimeSub(sub) {
    document.querySelectorAll('#modalWorker [data-wtab-panel="runtime"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalWorker [data-wtab-panel="runtime"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
  }

  /** 默认记忆与能力面板内部子分类切换（记忆 / 工具 / 技能 / MCP）。 */
  function switchDefaultsSub(sub) {
    document.querySelectorAll('#modalBasicInfo [data-panel="capabilities"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalBasicInfo [data-panel="capabilities"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
  }

  /** modalWorker「记忆与人设」面板子导航切换（记忆 / 人设 / 用户信息）。 */
  function switchMemorySub(sub) {
    document.querySelectorAll('#modalWorker [data-panel="memory"] .cap-sub-item').forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-sub') === sub);
    });
    document.querySelectorAll('#modalWorker [data-panel="memory"] .cap-sub-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-sub') === sub);
    });
  }

  // 暴露到 window 供 HTML inline onclick 使用
  window.switchWorkerTab = switchWorkerTab;
  window.switchGlobalCat = switchGlobalCat;
  window.switchRuntimeSub = switchRuntimeSub;
  // 调试 / 测试 / e2e 入口
  window.openModelModal = openModelModal;
  window.openModelTableModal = openModelTableModal;
  window.openGlobalConfigModal = openGlobalConfigModal;
  window.openWorkerModal = openWorkerModal;
  window.applyCfgKeyHints = applyCfgKeyHints;
  window.openReviewerRunModal = openReviewerRunModal;
  window.switchDefaultsSub = switchDefaultsSub;
  window.switchMemorySub = switchMemorySub;
  window.switchWorkerRuntimeSub = switchWorkerRuntimeSub;

  /** 读取模式选择下拉框当前选中值。 */
  function getSelectedMode() {
    var sel = document.getElementById('fMode');
    return sel ? (sel.value || 'assistant') : 'assistant';
  }

  // ============================================================ 角色预设

