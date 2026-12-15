  // ==================================================== 工作流面板 · 人工审核队列
  //
  // 从 16f-workflow.js 拆出：审核队列的读法（待操作 / 全部记录）、翻页与「通过并投递 /
  // 跳过」两个动作。整块仍住同一个 IIFE，靠函数提升与 wfLoadRuns / 12-bind.js 互相引用；
  // 拆片只为压住体量围栏（单片 1000 行），运行时与拆分前逐字节等价。
  //
  // 后端契约：GET /api/ai/workflows/applications?status=&limit=&offset= 回 applications + total，
  // 过滤、排序、分页都在服务端做完（handler.applications + repo.ListApplicationPage）。客户端只带
  // 查询参数、不再自己切页——否则会把「这一页」当成「全部」再切一遍，读数与档数都对不上。

  // 审核队列的读法状态：一档「待操作」（缺省，服务端只回 pending/needs_human/approved）、
  // 一档「全部记录」（含已投递/已跳过/已失效，只作审计）；翻页偏移按条数走。
  // 过滤与总数都在服务端算——客户端过滤在翻页时会把「这一页」当「全部」再切一遍。
  var WF_REVIEW_PAGE = 20;
  var wfReviewFilter = '';
  var wfReviewOffset = 0;

  /** 人工审核队列：读法（待操作 / 全部记录）与翻页都在服务端算，这里只发查询参数。
   *  通过 = 真正调一次浏览器投递（后端 Approve），失败会如实回错并留在 needs_human。 */
  function wfLoadReviews() {
    var box = $('#wfReviews'); if (!box) return;
    var url = '/api/ai/workflows/applications?status=' + encodeURIComponent(wfReviewFilter) +
      '&limit=' + WF_REVIEW_PAGE + '&offset=' + wfReviewOffset;
    api('GET', url).then(function (d) {
      var list = (d && d.applications) || [];
      var total = (d && typeof d.total === 'number') ? d.total : list.length;
      // 部分读数：后端交出了这一页已读到的条目，但同时点名「这一页不完整」（坏行被跳过，或总数那条查询坏了）。
      // 这时 total 不可信：按它退回末页会跳进一个凭空的页码，按它写「共 N 条」会和眼前这几行打脸。
      var partial = (d && d.readPartial) || '';
      // 做完动作后当前页可能被抽空（最后一条已不在这一档里）：退回真正的末页重拉一次。
      if (!partial && !list.length && wfReviewOffset > 0) {
        wfReviewOffset = Math.max(0, Math.floor((total - 1) / WF_REVIEW_PAGE) * WF_REVIEW_PAGE);
        return wfLoadReviews();
      }
      wfRenderReviewBar(total, list.length, partial);
      var cnt = $('#wfReviewCount');
      // 计数徽标只在「待操作」档亮（它的意思是「有 N 条等你」）；全部记录档里它就是历史条数，不该报警。
      // 这一句现在有两个落点：格内那枚读数 + 页签条上那枚角标（2026-11-06 批次 12 那条常驻带退役后，
      // 不切进审核那一格也得看得见「有 N 条等你」）。两处吃同一枚 total、同一档条件，只由下面这一个
      // 表达式算一次——各写一把迟早分叉，而分叉的形状正是角标说 3 条、格内说 5 条那种打脸。
      var waitText = (wfReviewFilter === '' && total && !partial) ? (total + ' 条') : '';
      if (cnt) cnt.textContent = waitText;
      var badge = $('#wfReviewTabBadge');
      if (badge) { badge.textContent = waitText; badge.hidden = !waitText; }
      if (!list.length) {
        box.innerHTML = '<div class="wf-nc-note">' + (partial
          ? ('这一页没读到完整记录：' + esc(partial))
          : (wfReviewFilter === 'all'
            ? '还没有任何投递记录。「自动投简历」跑完一轮后，这里会留下每一轮的决策与投递结果。'
            : '暂无待审核的投递。「自动投简历」跑完一轮后，待审核 / 需人工的记录会出现在这里；' +
              '想看已投递与已跳过的历史记录，切到上方「全部记录」。')) + '</div>';
        return;
      }
      var html = '';
      list.forEach(function (a) {
        var j = a.job || {};
        var chip = wfReviewChip(a.status);
        var when = a.createdAt ? fmtTime(a.createdAt) : '';
        var acts = wfReviewActionable(a.status)
          ? '<div class="wf-review-acts">' +
            '<button class="btn tiny primary" type="button" data-wfact="approve">通过并投递</button>' +
            '<button class="btn tiny ghost" type="button" data-wfact="skip">跳过</button>' +
            '</div>'
          : '';
        // 职位快照整条查不到时，后端点名了为什么查不到；那句病因必须上这一行，
        // 只剩「（职位标题缺失）」会把账算在「画布没抓到职位标题」上。
        var jt = j.title || (a.jobMissing
          ? ('职位读不出来：' + a.jobMissing)
          : '（职位标题缺失）');
        html += '<div class="wf-review-item" data-appid="' + esc(a.id) + '">' +
          '<div class="wf-review-main">' +
          '<div class="wf-review-title">' + esc(jt) +
          (j.company ? (' · ' + esc(j.company)) : '') + '</div>' +
          '<div class="wf-review-meta">' + esc(chip) +
          ' · 评分 ' + (typeof a.score === 'number' ? a.score.toFixed(2) : '—') +
          (j.location ? (' · ' + esc(j.location)) : '') +
          (when ? (' · ' + esc(when)) : '') + '</div>' +
          (a.notes ? ('<div class="wf-nc-note">' + esc(a.notes) + '</div>') : '') +
          '</div>' + acts + '</div>';
      });
      box.innerHTML = html;
      box.querySelectorAll('.wf-review-item').forEach(function (row) {
        var appId = row.getAttribute('data-appid');
        var btnA = row.querySelector('[data-wfact="approve"]');
        var btnS = row.querySelector('[data-wfact="skip"]');
        if (btnA) btnA.addEventListener('click', function () { wfActApp(appId, 'approve', btnA); });
        if (btnS) btnS.addEventListener('click', function () { wfActApp(appId, 'skip', btnS); });
      });
    }).catch(function (e) {
      // 「加载失败」与「这一页没东西」是两件事：不画这一行，页面就留着上一份读数或空态文案，
      // 用户把「没读出来」读成「这一轮没投过」。后端刚点名了是哪张表读不出来，这里得把那句话
      // 带到人眼前；计数徽标与翻页读数一并清掉，否则上方还挂着上一次成功加载的旧条数。
      box.innerHTML = '<div class="wf-nc-note">审核队列加载失败：' +
        esc((e && e.message) || '服务未响应') + '</div>';
      wfRenderReviewBar(0, 0);
      var cnt = $('#wfReviewCount'); if (cnt) cnt.textContent = '';
      // 角标跟着一起清：读不出来却留着一个旧数字，等于催用户去处理一批此刻证明不了还在的投递。
      var badge = $('#wfReviewTabBadge'); if (badge) { badge.textContent = ''; badge.hidden = true; }
    });
  }

  // wfReviewActionable 这条状态还能不能被「通过 / 跳过」操作（终态只作审计，不发动作键）。
  function wfReviewActionable(st) {
    return st === 'pending' || st === 'needs_human' || st === 'approved';
  }

  // wfReviewChip 状态读数（全部记录档里会出现终态，缺省档只有前三类）。
  function wfReviewChip(st) {
    if (st === 'pending') return '待审核';
    if (st === 'needs_human') return '需人工';
    if (st === 'approved') return '已批准待投';
    if (st === 'applied') return '已投递';
    if (st === 'rejected') return '已跳过';
    if (st === 'stale') return '已失效';
    return st || '未知状态';
  }

  // wfRenderReviewBar 画读法两枚档 + 翻页读数。按钮可用性直接吃服务端回包的 total，
  // 「上一页灰着但还能点」这类假象就不会出现。partial 非空时 total 不可信：
  // 只点名病因与本页已读到的条数，不画页码、不给翻页钮——按一个读不出来的总数翻页会把人带进空页。
  function wfRenderReviewBar(total, shown, partial) {
    var bar = $('#wfReviewBar'); if (!bar) return;
    var html = '<button class="btn tiny ghost wf-review-filter' + (wfReviewFilter === '' ? ' active' : '') +
      '" type="button" data-wffilter="">待操作</button>' +
      '<button class="btn tiny ghost wf-review-filter' + (wfReviewFilter === 'all' ? ' active' : '') +
      '" type="button" data-wffilter="all">全部记录</button>';
    if (partial) {
      html += '<span class="wf-review-page">这一页读数不完整：' + esc(partial) +
        '（只画已读到的 ' + shown + ' 条，总数与翻页暂时按不住）</span>';
    } else if (total > WF_REVIEW_PAGE) {
      html += '<span class="wf-review-page">第 ' + (wfReviewOffset + 1) + '–' + (wfReviewOffset + shown) +
        ' 条 / 共 ' + total + ' 条' +
        '<button class="btn tiny ghost" type="button" data-wfpage="prev"' +
        (wfReviewOffset <= 0 ? ' disabled' : '') + '>上一页</button>' +
        '<button class="btn tiny ghost" type="button" data-wfpage="next"' +
        (wfReviewOffset + WF_REVIEW_PAGE >= total ? ' disabled' : '') + '>下一页</button></span>';
    } else {
      html += '<span class="wf-review-page">' + (total ? ('共 ' + total + ' 条') : '') + '</span>';
    }
    bar.innerHTML = html;
    bar.querySelectorAll('[data-wffilter]').forEach(function (b) {
      b.addEventListener('click', function () {
        var f = b.getAttribute('data-wffilter') || '';
        if (f === wfReviewFilter) return;
        wfReviewFilter = f;
        wfReviewOffset = 0; // 换档必回第一页：停在第 3 页看另一档会得到一个凭空的前三页
        wfLoadReviews();
      });
    });
    bar.querySelectorAll('[data-wfpage]').forEach(function (b) {
      b.addEventListener('click', function () {
        var d = b.getAttribute('data-wfpage') === 'next' ? WF_REVIEW_PAGE : -WF_REVIEW_PAGE;
        var next = Math.max(0, wfReviewOffset + d);
        if (next === wfReviewOffset) return;
        wfReviewOffset = next;
        wfLoadReviews();
      });
    });
  }

  /** 审核动作（approve = 真投递 / skip = 转 rejected）；按钮互斥禁用，避免重复点击。 */
  function wfActApp(appId, action, btn) {
    confirmDialog(action === 'approve'
      ? '确认投递这条职位？（会用已配置的浏览器真实提交申请）'
      : '跳过这条投递记录？').then(function (ok) {
      if (!ok) return;
      btn.disabled = true;
      api('POST', '/api/ai/workflows/applications/' + encodeURIComponent(appId) + '/' + action, {})
        .then(function (a) {
          toast(action === 'approve'
            ? ('已投递：' + ((a && a.status) === 'applied' ? '成功' : '状态已更新'))
            : '已跳过', 'ok');
          if (wfEdit && wfEdit.id) wfLoadRuns(wfEdit.id); // 内部会一并刷新审核队列
          else wfLoadReviews();
        })
        .catch(function (e) {
          btn.disabled = false;
          fail(e);
          wfLoadReviews();
        });
    });
  }
