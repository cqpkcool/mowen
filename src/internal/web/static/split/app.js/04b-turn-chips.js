  // ============================================================ 轮次脚部芯片
  //
  // 两个芯片的口径都刻意与后端同源，绝不各算一套：
  //   · 「步骤 i / n」取模型自报的 todo 清单 —— 最后一次 todo_write 即全量状态
  //     （todo_write 语义是整表提交，与 compaction/todo_ledger.go 同一条判据）；
  //   · 「N 个文件已修改」取 messages.files_json —— 影子 git 仓库两次快照的净 diff，
  //     所以 run_terminal_cmd 直接写盘也算得进来。
  // 轮次收尾时把残留的 in_progress 画成已完成：被「停止」打断的运行不该永远挂着转圈。
  // 两者都只在真的有数据时出现（无字段 = 无芯片），本机没有 git 就静默缺席而不是显示 0。

  /** todosFromToolArgs 解析 todo_write 参数里的完整清单（兼容形态同 countTodos；解析不出返回 null）。 */
  function todosFromToolArgs(argsStr) {
    if (!argsStr) return null;
    try {
      var o = JSON.parse(argsStr);
      if (o && Array.isArray(o.todos)) return o.todos;
      if (o && Array.isArray(o.arguments) && o.arguments[0] && Array.isArray(o.arguments[0].todos)) {
        return o.arguments[0].todos;
      }
    } catch (e) {}
    return null;
  }

  /** lastTurnTodos 取一组消息里最后一次 todo_write 的清单；一次都没有返回 null。 */
  function lastTurnTodos(msgs) {
    var found = null;
    (msgs || []).forEach(function (m) {
      if (!m || !m.tool_calls) return;
      m.tool_calls.forEach(function (tc) {
        var fn = tc['function'] || {};
        if ((fn.name || tc.name) !== 'todo_write') return;
        var list = todosFromToolArgs(fn.arguments || tc.arguments);
        if (list && list.length) found = list;   // 往后扫到底：后写的清单覆盖先写的
      });
    });
    return found;
  }

  /** stepState 三态判据的唯一定义处：收尾态把残留的 in_progress 收敛成已完成
   *  （被「停止」打断的运行不该永远挂着转圈）。点数、明细行、hover 摘要三处都走这里，
   *  否则「芯片写着 3 / 3，展开却有一行还在转圈」这种自相矛盾迟早会出现。 */
  function stepState(t, isFinal) {
    var s = (t && t.status) || 'pending';
    if (s === 'in_progress') return isFinal ? 'completed' : 'in_progress';
    return s === 'completed' ? 'completed' : 'pending';
  }

  /** stepText 一行的标题文案：缺失时退到进行中文案，再退到占位符 —— 宁可显示得糙，也不让一行凭空消失。 */
  function stepText(t) {
    return (t && (t.title || t.activeForm)) || '（无标题）';
  }

  /** stepStats 算芯片文案里的完成数。 */
  function stepStats(todos, isFinal) {
    var list = todos || [];
    var done = 0;
    list.forEach(function (t) {
      if (stepState(t, isFinal) === 'completed') done++;
    });
    return { done: done, total: list.length };
  }

  /** stampTurnSteps 给每一轮（以用户消息切分）最后一条可见助手消息盖上 _steps，供脚部芯片渲染。
   *  返回值是**尾组**（= 此刻在飞的那一轮，或刚刚结束的那一轮）的清单，喂给 historyStepsTodos。
   *  返回的是尾组而不是「最后一张找到的清单」：新一轮还没有 todo_write 时必须交出 null，
   *  否则上一轮的清单会顺着这条链活到新一轮的进度条上。
   *  @param {Array} list 消息行（服务端按 seq 升序，带 taskId）
   *  @param {string} [openTailTask] 屏上最旧一行的 taskId —— 上翻前插专用。给了它、且本段**尾组**首行
   *         的 taskId 与它相同，就说明这半截属于已经上了屏的那一轮：那一轮的真收尾在更新的一页里，
   *         这里不许盖芯片（否则同一轮挂出两枚步骤收据，点数还停在半截进度上），尾组交回 null。
   *         不填（刷新整屏重画那条路）= 不判，与分页前的行为逐字一致。 */
  function stampTurnSteps(list, openTailTask) {
    var msgs = [];
    var tail = null;
    var close = function (isTail) {
      // 只判尾组：中间每一组都在「下一条 user」处封口，那一定是完整的一轮，半截无从谈起。
      var halfOpen = isTail && !!openTailTask && msgs.length > 0 && msgs[0].taskId === openTailTask;
      var todos = msgs.length ? lastTurnTodos(msgs) : null;
      if (todos && !halfOpen) msgs[msgs.length - 1]._steps = todos;
      tail = halfOpen ? null : todos;
      msgs = [];
    };
    (list || []).forEach(function (m) {
      if (!m || m.bundled) return;
      if (m.role === 'user') { close(false); return; }
      if (m.role === 'assistant') msgs.push(m);
    });
    close(true);
    return tail;
  }

  /** buildChip 造一个「摘要行 + 点击展开明细」的脚部芯片。 */
  function buildChip(labelText, sumNode, popRows) {
    var chip = el('div', 'turn-chip');
    chip.appendChild(el('span', 'tc-label', labelText));
    if (sumNode) chip.appendChild(sumNode);
    var caret = el('span', 'tc-caret');
    caret.innerHTML = CARET_SVG;
    chip.appendChild(caret);
    var pop = el('div', 'chip-pop');
    popRows.forEach(function (r) { pop.appendChild(r); });
    chip.appendChild(pop);
    chip.addEventListener('click', function () { chip.classList.toggle('open'); });
    return chip;
  }

  /** stepPopRow 一行步骤明细：✓ 已完成 / 转圈 进行中 / ○ 待办。 */
  function stepPopRow(t, isFinal) {
    var s = stepState(t, isFinal);
    var row = el('div', 'pop-row');
    if (s === 'completed') row.appendChild(el('span', 'chip-mark mk-done', '✓'));
    else if (s === 'in_progress') row.appendChild(el('span', 'chip-mark mk-run'));
    else row.appendChild(el('span', 'chip-mark mk-wait', '○'));
    row.appendChild(el('span', 'pop-text', stepText(t)));
    return row;
  }

  /** stepPopRows 一张清单 → 明细行数组。
   *  轮末收据芯片与输入框上方的运行中进度条共用这一份行构造（理由同 filePopRows：两处各写一遍，早晚一处能点开一处不能）。 */
  function stepPopRows(todos, isFinal) {
    return (todos || []).map(function (t) { return stepPopRow(t, isFinal); });
  }

  /** buildStepsChip 步骤芯片：标签给 done/total，点开是整张清单。
   *
   *  这里**不挂 title**（2026-09-30 用户裁定）：title 是系统画的白色气泡，内容与点开那张深色弹层
   *  一字不差 —— 同一份清单在同一界面上说两遍，还是两种完全不同的长相。进度条那一段同理。 */
  function buildStepsChip(todos, isFinal) {
    var st = stepStats(todos, isFinal);
    var chip = buildChip('步骤 ' + st.done + ' / ' + st.total, null, stepPopRows(todos, isFinal));
    return chip;
  }

  /** fileKindText 一个文件在本轮的改动类型文案，与 .pop-kind 那个字母一一对应（两边不许各说一套）。 */
  function fileKindText(f) {
    if (f.binary) return '二进制';
    if (f.kind === 'added') return '新增';
    if (f.kind === 'deleted') return '删除';
    return '修改';
  }

  /** fileDiffable 这一行能不能点开逐行改动。
   *  只有二进制不能：影子库里存的是内容，git 对二进制给不出逐行，芯片上那两列本来就是「-」。
   *  本轮删除的文件现在是**能**点开的 —— 工作区里已经没有它了，全文预览永远打不开，
   *  这一轮被删掉的内容只剩 diff 这一个出口（2026-09-26 裁定：明细行开 diff，撤掉预览）。 */
  function fileDiffable(f) {
    if (!f || !f.path) return false;
    if (f.binary) return false;
    // 本机没有 git 二进制：逐行 diff 是 spawn 出来的，整类入口一律不给（判据只此一处，别在渲染处再写一遍）。
    if (!gitUiOn()) return false;
    return true;
  }

  /** filePopRow 一个文件的明细行：改动类型字母 + 路径 + 净增删行数。二进制没有行数可算，只标 B。
   *
   *  title 与点击不是装饰，是这一行的两个缺口：路径列被 .pop-path 的 ellipsis 截断（长路径在界面上
   *  永远读不完整），而整颗芯片的 click 只负责展开/收起——点到行上什么也不发生。所以
   *  ① title 给完整路径 + 类型 + 行数；② 能点的行挂 openFileDiff（看的是**这一轮**的逐行改动，
   *  不是文件当前内容），不能点的要把「为什么不能」写进 title，而不是留一个点了报错的行。
   *  ref 是这一行的归属：{sid, mid}。收据带 mid（点开就是那一轮），运行中只带 sid（对此刻现拍）。 */
  function filePopRow(f, ref) {
    var row = el('div', 'pop-row');
    if (f.binary) row.appendChild(el('span', 'pop-kind pk-bin', 'B'));
    else if (f.kind === 'added') row.appendChild(el('span', 'pop-kind pk-add', 'A'));
    else if (f.kind === 'deleted') row.appendChild(el('span', 'pop-kind pk-del', 'D'));
    else row.appendChild(el('span', 'pop-kind pk-mod', 'M'));
    row.appendChild(el('span', 'pop-path', f.path || ''));
    if (!f.binary) {
      row.appendChild(el('span', 'tc-plus', '+' + (Number(f.additions) || 0)));
      row.appendChild(el('span', 'tc-minus', '-' + (Number(f.deletions) || 0)));
    }
    var tip = (f.path || '（路径未知）') + '\n' + fileKindText(f) +
      (f.binary ? '' : ' · +' + (Number(f.additions) || 0) + ' −' + (Number(f.deletions) || 0));
    if (fileDiffable(f)) {
      row.classList.add('clickable');
      tip += '\n点击查看本轮逐行改动';
      (function (path) {
        row.addEventListener('click', function (e) {
          e.stopPropagation();   // 不冒到芯片上：否则开完弹窗顺手把那枚芯片收起
          openFileDiff(path, ref, row);
        });
      })(f.path);
    } else if (f.binary) {
      tip += '\n二进制文件，没有逐行改动可看';
    } else if (f.path && !gitUiOn()) {
      // 不能落到最后那句「后端没给出路径」：路径明明给了，不能点的是另一件事。
      tip += '\n本机没有可用的 git，看不到逐行改动';
    } else {
      tip += '\n后端没给出路径，无法定位改动';
    }
    row.title = tip;
    return row;
  }

  /** filePopRows 一组改动 → 明细行数组，二进制排最后。
   *  轮末收据芯片与输入框上方的运行中进度条共用这一份行构造：两处各写一遍，早晚一处有 title 一处没有、
   *  一处能点开 diff 一处不能。ref 一并透传，两处点的才分别是「那一轮」和「到现在」。 */
  function filePopRows(files, ref) {
    var rows = [];
    (files || []).forEach(function (f) { if (!f.binary) rows.push(filePopRow(f, ref)); });
    (files || []).forEach(function (f) { if (f.binary) rows.push(filePopRow(f, ref)); });
    return rows;
  }

  /** fileTotals 一组改动的汇总口径：文件数按全部算，行数只算非二进制（二进制那两列本来就是假的）。
   *  轮末收据芯片与输入框上方的运行中进度条共用这一个算法，两处数字不许分叉。 */
  function fileTotals(files) {
    var adds = 0, dels = 0;
    (files || []).forEach(function (f) {
      if (f.binary) return;
      adds += Number(f.additions) || 0;
      dels += Number(f.deletions) || 0;
    });
    return { count: (files || []).length, adds: adds, dels: dels };
  }

  /** buildFilesChip 本轮工作区净改动芯片：摘要给「N 个文件已修改 +A −M」，点开逐文件列明细。
   *  ref 透传给每一行：收据那一份带 mid，点开的才是**那一轮**的逐行改动。 */
  function buildFilesChip(files, ref) {
    var t = fileTotals(files);
    var sum = el('span', 'tc-sum');
    sum.appendChild(el('span', 'tc-plus', '+' + t.adds));
    sum.appendChild(el('span', 'tc-minus', '-' + t.dels));
    return buildChip(t.count + ' 个文件已修改', sum, filePopRows(files, ref));
  }

  /** buildTurnFoot 助手气泡下方的芯片行；两个芯片都没有时返回 null，不占位。 */
  function buildTurnFoot(m) {
    var foot = null;
    var add = function (node) {
      if (!foot) foot = el('div', 'msg-foot');
      foot.appendChild(node);
    };
    if (m._steps && m._steps.length) add(buildStepsChip(m._steps, true));
    // 每一枚收据带自己的归属：messageId 定基准那一轮的两张快照，sessionId 给后端比对归属。
    if (m.files && m.files.length) add(buildFilesChip(m.files, { sid: m.sessionId, mid: m.id }));
    return foot;
  }

  // 本轮实时状态：todo_write 帧写进来的整张清单。它是输入框上方那条运行中进度条（见
  // 「16-run-pill-workspace.js」）的步骤口径来源，聊天区不再另挂一枚实时芯片 ——
  // 同一个「步骤 1 / 4」在屏上转两次，只会让人怀疑两个数字是不是在说两件事。
  var liveStepsTodos = null;

  // 同一张清单的**第二来源**：每次历史重建从消息里的 tool_calls 现推出的尾组（= 在飞那一轮）清单。
  // 为什么需要它（2026-10-07）：liveStepsTodos 只活在浏览器内存里，唯一的写入点是 SSE 的
  // todo_write 帧，而后端重放只保留最近 800 条事件（chat/session_output_bus.go 的 maxBuffer）。
  // 长任务里那一帧早被挤出窗口 ⇒ 刷新页面 / 重开窗口 / 第二个客户端看同一个在飞任务时，
  // 进度条上「N 个文件已修改」还在（那一段每 4s 从 /workspace-diff 现问，是服务端状态），
  // 「步骤 i / n」整段消失 —— 直到模型下一次写清单。实测：同一个 run 第 12 轮刷新能恢复、第 14 轮刷新就没了。
  // 它是纯派生值（每次 renderHistory 整体重算，不与实时帧合并、不做增量），所以不会自己变陈旧；
  // 两个变量各只有一个写入者，读数一律走下面那一个出口。
  var historyStepsTodos = null;

  /** setHistorySteps 上面那个派生值的唯一写入者（四个调用点全部由围栏逐条点名）。
   *  · renderHistory：每次整体重算，绝不做增量合并 —— 尾组没有 todo_write 时它必须交回 null，
   *    这样「上一轮的清单活到新一轮的进度条上」这种撒谎在写入侧就断了；
   *  · 新一轮开始（两个 submit）与切会话/切员工（resetChatState）：立刻作废，不等下一次历史重算。 */
  function setHistorySteps(todos) {
    historyStepsTodos = (todos && todos.length) ? todos : null;
  }

  /** pillStepTodos 运行中进度条步骤段的唯一读数出口：实时帧优先，历史派生值兜底。
   *  实时优先是因为它一定不比历史旧；兜底是为了重连窗口外那一段还能报出进度。 */
  function pillStepTodos() { return liveStepsTodos || historyStepsTodos; }

  /** refreshLiveSteps todo_write 帧到达：更新本轮清单并重画输入框上方的进度条。 */
  function refreshLiveSteps(todos) {
    if (!todos || !todos.length) return;   // 解析不出清单就不动：宁缺不假
    liveStepsTodos = todos;
    renderRunPill();
  }

  // e2e 测试 seam：芯片口径的四个纯函数（不碰 DOM）+ 文件行渲染器（往 detached 节点里画，不进聊天区）。
  // filePopRow 之所以要单独能调：二进制文件那一行在真实套件里造不出来（要让 git 判成二进制
  // 得往工作区塞一个 PE 文件），但「B 标记 + 不显示行数」这条口径不能没人看管。
  // paintWorkspaceChips 同理：分支芯片有三态，本机工作区永远是「不是仓库」那一态，
  // 「是仓库但 HEAD 读不出 ⇒ 不许画成『没有分支』」这一格在真页面上造不出来，只能直接喂 payload。
  // stepPopRow 同理再加一格：模型自报的清单里「一项都没有标题」在真剧本里造不出来
  // （假模型的 todo_write 一直带 title），可「退到 activeForm、再退到占位符」这条兜底恰恰是
  // 明细行会不会少一行的分水岭。（悬停摘要那份 2026-09-30 已删：白色系统气泡与深色弹层说同一句话。）
  window.__chipFnsForTest = {
    todosFromToolArgs: todosFromToolArgs,
    lastTurnTodos: lastTurnTodos,
    stepStats: stepStats,
    pillStepTodos: pillStepTodos,
    stampTurnSteps: stampTurnSteps,
    stepPopRow: stepPopRow,
    fileTotals: fileTotals,
    filePopRow: filePopRow,
    paintWorkspaceChips: paintWorkspaceChips
  };
