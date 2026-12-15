  // ============================================================ 技能编辑器（可视化编辑技能）
  //
  // 「更多 → 自动化」下与工作流 / Function Graph 并列的模块。面板 #modalSkillEditor（index.html/01j），
  // 开合走 WORK_TABS 的 { key:'sk' }（12f）；本片负责左栏目录树、右栏表单/源码/预览三页签、
  // 以及新建/保存/删除/预览/导入/导出的全部前端逻辑。
  //
  // 后端只扩展了已有 SkillHandler（/api/skills/*）：tree 拿每根一棵的目录树，
  // source 读原文，create/save/delete 落盘到 <rootDir>/skills（impl/writer.go 防越界），
  // preview 不落盘地预览渲染。表单↔源码双向同步在前端做：切换页签时按 meta 重排 SKILL.md。
  //
  // 拆分理由：放在 17 段、且必须排在 17-testrun-boot-tail.js 之前——那段收口整个 app.js 的 IIFE，
  // 排在它后面就落到 IIFE 外，取不到 api()/$ 这些闭包内的函数。

  var skState = {
    trees: [],          // /api/skills/tree 回包：每根一棵
    roots: [],          // 根元信息
    collapsed: {},      // 目录折叠态：key = abs 路径，跨重绘保留
    sel: null,          // 当前选中的 skill 节点（含 abs/path/writable/info）
    selAbs: '',         // 单击选中的 abs：只管树里的高亮，双击才加载内容；与 curAbs 分离，避免单击改错保存/删除目标
    selDir: '',         // 最近点选的目录 abs：工具条「新建子目录」的落点
    curAbs: '',         // 当前打开编辑的 SKILL.md 绝对路径
    curWritable: true,  // 当前技能是否可写（只读来源禁止保存/删除/新建子项）
    tab: 'form',        // 当前页签 form|source|preview
    filter: '',         // 搜索词（小写）
    dirty: false        // 有未保存改动
  };

  var SK_FOLDER_SVG = '<svg class="wf-tico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>';
  var SK_SKILL_SVG = '<svg class="wf-tico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M6 3h9l4 4v14H6z"/><path d="M14 3v5h5M9 12h7M9 16h5"/></svg>';

  function skOpen() { closeTsMenu(); workTabOpen('sk'); }
  function skOnShow() { skLoadTree(); }

  /** 左栏目录树：过滤 + 每根一棵，目录任意层级嵌套，SKILL.md 为叶子。 */
  function skLoadTree() {
    return api('GET', '/api/skills/tree').then(function (d) {
      skState.trees = (d && d.trees) ? d.trees : [];
      skState.roots = (d && d.roots) ? d.roots : [];
      skRenderTree();
    }).catch(function (e) {
      var box = $('#skTree');
      if (box) box.innerHTML = '<div class="sk-tempty">技能树读取失败：' + esc(e && e.message ? e.message : '未知错误') + '</div>';
    });
  }

  function skFilterHitNode(n) {
    if (!skState.filter) return true;
    if ((n.name || '').toLowerCase().indexOf(skState.filter) >= 0) return true;
    var info = n.info || {};
    if (((info.description || '') + ' ' + (info.shortDescription || '')).toLowerCase().indexOf(skState.filter) >= 0) return true;
    if (n.type === 'dir') {
      var kids = n.children || [];
      for (var i = 0; i < kids.length; i++) if (skFilterHitNode(kids[i])) return true;
    }
    return false;
  }

  function skRenderTree() {
    var box = $('#skTree');
    if (!box) return;
    if (!skState.trees.length) {
      box.innerHTML = '<div class="sk-tempty">还没有扫描到技能。点「＋」新建，或把 SKILL.md 放进技能目录后刷新。</div>';
      return;
    }
    var html = '';
    skState.trees.forEach(function (root) {
      if (!skFilterHitNode(root)) return;
      var writable = !!root.writable;
      var cnt = skCountSkills(root);
      html += '<div class="sk-root-h" data-sk-root="' + esc(root.abs || root.path || '') +
        '" data-sk-w="' + (writable ? '1' : '0') + '"><span>' + esc(root.name || '技能目录') + '</span>' +
        '<span class="sk-root-tag">' + (writable ? '可写' : '只读') + ' · ' + cnt + '</span></div>';
      html += skRenderChildren(root.children || [], 0, root.abs);
    });
    box.innerHTML = html || '<div class="sk-tempty">没有匹配的技能或目录。</div>';
  }

  function skCountSkills(n) {
    if (n.type === 'skill') return 1;
    var c = 0;
    (n.children || []).forEach(function (ch) { c += skCountSkills(ch); });
    return c;
  }

  function skRenderChildren(children, depth, rootAbs) {
    var html = '';
    children.forEach(function (n) {
      if (!skFilterHitNode(n)) return;
      var pad = 8 + depth * 14;
      if (n.type === 'dir') {
        var collapsed = !!skState.collapsed[n.abs || n.path];
        var open = skState.filter ? true : !collapsed;
        html += '<div class="wf-trow wf-tfolder sk-trow' + (open ? ' wf-topen' : '') +
          '" data-sk-dir="' + esc(n.abs || '') + '" data-sk-w="' + (n.writable ? '1' : '0') +
          '" style="padding-left:' + pad + 'px">' +
          '<span class="wf-tcaret' + (open ? ' wf-tcaret-open' : '') + '">' + CARET_SVG + '</span>' +
          SK_FOLDER_SVG + '<span class="wf-tname">' + esc(n.name) + '</span></div>';
        if (open) html += skRenderChildren(n.children || [], depth + 1, rootAbs);
      } else {
        var focus = skState.selAbs || skState.curAbs;
        var sel = focus && focus === n.abs ? ' wf-tsel' : '';
        var badge = n.writable ? '' : '<span class="sk-tbadge">只读</span>';
        html += '<div class="wf-trow wf-tleaf sk-tleaf' + sel +
          '" data-sk-leaf="' + esc(n.abs || '') + '" data-sk-w="' + (n.writable ? '1' : '0') +
          '" style="padding-left:' + (pad + 14) + 'px">' +
          '<span class="wf-tcaret leaf"></span>' + SK_SKILL_SVG +
          '<span class="wf-tname">' + esc(n.name) + '</span>' + badge + '</div>';
      }
    });
    return html;
  }

  /** 在树里递归找一枚节点（按 abs 路径）。 */
  function skFindNode(nodes, abs) {
    for (var i = 0; i < nodes.length; i++) {
      var n = nodes[i];
      if (n.abs === abs) return n;
      if (n.children) { var f = skFindNode(n.children, abs); if (f) return f; }
    }
    return null;
  }
  function skFindAny(abs) {
    for (var i = 0; i < skState.trees.length; i++) {
      var f = skFindNode([skState.trees[i]], abs);
      if (f) return f;
    }
    return null;
  }

  function skOpenSkill(abs) {
    skHint('', '');
    return api('GET', '/api/skills/source?path=' + encodeURIComponent(abs)).then(function (d) {
      skState.curAbs = d.path || abs;
      skState.selAbs = skState.curAbs;
      skState.curWritable = d.writable !== false;
      var info = d.info || {};
      // 表单字段做兜底：源码解析失败时 info 可能缺，仍让正文可编。
      skSetForm({
        name: info.name || '', displayName: info.displayName || '', description: info.description || '',
        shortDescription: info.shortDescription || '', author: info.author || '', argumentHint: info.argumentHint || '',
        whenToUse: info.whenToUse || '', examples: info.examples || [], userInvocable: info.userInvocable !== false,
        disableModelInvocation: !!info.disableModelInvocation, body: skBodyFromSource(d.source || '')
      });
      $('#skSource').value = d.source || '';
      $('#skEdit').hidden = false;
      $('#skEmpty').hidden = true;
      $('#skTitle').textContent = info.displayName || info.name || abs.split(/[\\/]/).slice(-2)[0] || '技能';
      skSetToolbarEnabled(skState.curWritable);
      skMarkDirty(false);
      skSwitchTab('form');
      skRenderTree();
      if (d.parseError) skHint('源码解析有告警：' + d.parseError + '（可直接改源码修复）', 'err');
      else if (!skState.curWritable) skHint('该技能来自只读目录：可查看/预览/导出，编辑后请用「另存为」写入本机技能目录。', '');
    }).catch(function (e) { fail(e); });
  }

  function skSetToolbarEnabled(on) {
    ['skSave', 'skDelete'].forEach(function (id) { var b = $('#' + id); if (b) b.disabled = !on; });
  }

  /** 从 SKILL.md 源码里只取正文（frontmatter 之后），供表单正文框初值。 */
  function skBodyFromSource(src) {
    var t = src.replace(/^\s+/, '');
    if (t.indexOf('---') !== 0) return src;
    var rest = t.slice(3);
    var close = rest.indexOf('\n---');
    if (close < 0) return src;
    return rest.slice(close + 4).replace(/^[ \t\r\n]+/, '');
  }

  function skSetForm(m) {
    $('#skFName').value = m.name || '';
    $('#skFDisplay').value = m.displayName || '';
    $('#skFDesc').value = m.description || '';
    $('#skFShort').value = m.shortDescription || '';
    $('#skFAuthor').value = m.author || '';
    $('#skFArg').value = m.argumentHint || '';
    $('#skFWhen').value = m.whenToUse || '';
    $('#skFExamples').value = (m.examples || []).join('\n');
    $('#skFUser').checked = m.userInvocable !== false;
    $('#skFNoModel').checked = !!m.disableModelInvocation;
    $('#skFBody').value = m.body || '';
  }

  function skReadForm() {
    return {
      name: $('#skFName').value.trim(), displayName: $('#skFDisplay').value.trim(),
      description: $('#skFDesc').value, shortDescription: $('#skFShort').value.trim(),
      author: $('#skFAuthor').value.trim(), argumentHint: $('#skFArg').value.trim(),
      whenToUse: $('#skFWhen').value, examples: $('#skFExamples').value.split('\n').map(function (s) { return s.trim(); }).filter(Boolean),
      userInvocable: $('#skFUser').checked, disableModelInvocation: $('#skFNoModel').checked,
      body: $('#skFBody').value, enabled: true
    };
  }

  /** 表单 → SKILL.md 源码：与后端 impl.Serialize 同一套字段口径（name 恒为 slug，显示名放 metadata.display-name；块标量 |-）。 */
  function skSerializeForm(m) {
    var slug = String(m.name || '').trim() || 'new-skill';
    var disp = String(m.displayName || '').trim();
    var hasDisp = disp && disp !== slug;
    var lines = ['---', 'name: ' + skInline(slug), 'description: ' + skBlock(m.description || '')];
    if (hasDisp || m.shortDescription || m.author) {
      lines.push('metadata:');
      if (hasDisp) lines.push('  display-name: ' + skInline(disp));
      if (m.shortDescription) lines.push('  short-description: ' + skInline(m.shortDescription));
      if (m.author) lines.push('  author: ' + skInline(m.author));
    }
    if (m.argumentHint) lines.push('argument-hint: ' + skBlock(m.argumentHint));
    if (m.whenToUse) lines.push('when-to-use: ' + skBlock(m.whenToUse));
    lines.push('user-invocable: ' + (m.userInvocable ? 'true' : 'false'));
    lines.push('disable-model-invocation: ' + (m.disableModelInvocation ? 'true' : 'false'));
    if (m.examples && m.examples.length) {
      lines.push('examples:');
      m.examples.forEach(function (e) { lines.push('  - ' + skInline(e)); });
    }
    lines.push('---', '', m.body || '');
    return lines.join('\n') + (/\n$/.test(m.body || '') ? '' : '\n');
  }
  function skInline(s) { return '"' + String(s).replace(/\r/g, '').replace(/\n/g, ' ') + '"'; }
  function skBlock(s) {
    s = String(s || '').replace(/\r/g, '');
    if (!s.trim()) return '""';
    return '|-\n' + s.split('\n').map(function (l) { return '  ' + l; }).join('\n');
  }

  function skSwitchTab(name) {
    // 离开源码页签前把源码同步进表单，避免两边各改各的。
    if (skState.tab === 'source' && name !== 'source') {
      var info = skParseSourceLite($('#skSource').value);
      skSetForm(info);
    }
    // 离开表单页签前把表单写回源码，保证源码页签看到的是当前表单内容。
    if (skState.tab === 'form' && name === 'source') {
      $('#skSource').value = skSerializeForm(skReadForm());
    }
    skState.tab = name;
    $$('#modalSkillEditor [data-sktab]').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-sktab') === name);
    });
    $$('#modalSkillEditor [data-skpane]').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-skpane') === name);
    });
    if (name === 'preview') skPreview();
  }

  /** 源码 → 表单的轻量解析（只填字段，不落盘）；与后端 ParseContent 同字段口径。 */
  function skParseSourceLite(src) {
    var out = { name: '', displayName: '', description: '', shortDescription: '', author: '', argumentHint: '',
      whenToUse: '', examples: [], userInvocable: true, disableModelInvocation: false, body: skBodyFromSource(src) };
    var t = src.replace(/^\s+/, '');
    if (t.indexOf('---') !== 0) return out;
    var rest = t.slice(3), close = rest.indexOf('\n---');
    if (close < 0) return out;
    var yaml = rest.slice(0, close);
    // 逐行解析：顶层 key 用块标量(|- / >)收集后续缩进行；metadata: 的子键 (display-name/
    // short-description/author) 直接落到 out。与后端 parseYamlBlock + parseMetadataBlock 同口径。
    var key = '', buffer = [], block = false, inMeta = false;
    function flush() { if (key) assignSkField(out, key, buffer.join('\n').trim()); buffer = []; }
    yaml.split('\n').forEach(function (line) {
      var indented = /^\s/.test(line);
      var kv = line.match(/^\s*([a-z][a-z0-9-]*):\s*(.*)$/);
      if (kv && !indented) {
        flush();
        key = kv[1];
        var val = kv[2].trim();
        inMeta = (key === 'metadata');
        block = (val === '|-' || val === '|' || val === '>-' || val === '>' || val === '');
        buffer = block ? [] : [val];
      } else if (kv && inMeta && /^\s{2}\S/.test(line)) {
        assignSkField(out, kv[1], kv[2].trim());
      } else if (block && key && indented && line.trim()) {
        buffer.push(line.replace(/^\s+/, ''));
      } else if (block && key && !line.trim()) {
        buffer.push('');
      }
    });
    flush();
    if (out.name && !out.displayName) out.displayName = out.name;
    out.examples = skParseExamples(yaml);
    out.userInvocable = out.userInvocable !== false;
    return out;
  }
  function assignSkField(out, key, val) {
    val = skUnquote(val);
    if (key === 'name') { out.name = val; }
    else if (key === 'description') out.description = val;
    else if (key === 'argument-hint') out.argumentHint = val;
    else if (key === 'when-to-use') out.whenToUse = val;
    else if (key === 'user-invocable') out.userInvocable = !/^(false|0|no)$/i.test(val);
    else if (key === 'disable-model-invocation') out.disableModelInvocation = /^(true|1|yes)$/i.test(val);
    else if (key === 'short-description') out.shortDescription = val;
    else if (key === 'author') out.author = val;
    else if (key === 'display-name') out.displayName = val;
  }
  function skUnquote(v) {
    v = String(v || '').trim();
    if (v.length >= 2 && ((v[0] === '"' && v[v.length - 1] === '"') || (v[0] === "'" && v[v.length - 1] === "'"))) return v.slice(1, -1);
    return v;
  }
  function skParseExamples(yaml) {
    var out = [], on = false;
    yaml.split('\n').forEach(function (line) {
      if (/^examples:\s*$/.test(line)) { on = true; return; }
      if (on && /^\s*-\s+/.test(line)) out.push(skUnquote(line.replace(/^\s*-\s+/, '')));
      else if (on && !/^\s/.test(line)) on = false;
    });
    return out;
  }

  function skCurrentSource() {
    if (skState.tab === 'source') return $('#skSource').value;
    if (skState.tab === 'preview') return skSerializeForm(skReadForm());
    return skSerializeForm(skReadForm());
  }

  function skHint(msg, kind) {
    var e = $('#skHint'); if (!e) return;
    e.textContent = msg || '';
    e.className = 'sk-hint' + (kind ? ' sk-hint-' + kind : '');
    e.hidden = !msg;
  }
  function skMarkDirty(on) {
    skState.dirty = !!on;
    var t = $('#skTitle');
    if (t && t.textContent) t.textContent = (on ? '● ' : '') + t.textContent.replace(/^● /, '');
  }

  function skSave() {
    if (!skState.curAbs) { skHint('还没有打开技能。', 'err'); return; }
    if (!skState.curWritable) { skHint('只读目录里的技能不能保存；请用「另存为」写入本机技能目录。', 'err'); return; }
    var src = skCurrentSource();
    skHint('正在保存…', '');
    return api('POST', '/api/skills/save', { path: skState.curAbs, source: src }).then(function (d) {
      skState.curAbs = d.path || skState.curAbs;
      skMarkDirty(false);
      skHint('已保存并热更新工具清单。', 'ok');
      skLoadTree();
    }).catch(function (e) { skHint('保存失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
  }

  function skDelete() {
    if (!skState.curAbs) { skHint('还没有打开技能。', 'err'); return; }
    if (!skState.curWritable) { skHint('只读目录里的技能不能删除。', 'err'); return; }
    var abs = skState.curAbs;
    confirmDialog('确定删除这个技能？\n' + abs + '\n\n此操作不可撤销。').then(function (ok) {
      if (!ok) return;
      return api('POST', '/api/skills/delete', { path: abs }).then(function () {
        skState.curAbs = ''; skState.sel = null; skState.selAbs = '';
        $('#skEdit').hidden = true; $('#skEmpty').hidden = false;
        skHint('已删除。', 'ok'); skLoadTree();
      }).catch(function (e) { skHint('删除失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
    });
  }

  function skNewSkill() {
    promptDialog('新建技能名称（小写字母/数字/连字符，如 my-skill）：', '').then(function (name) {
      if (!name || !name.trim()) return;
      name = name.trim();
      // 目录：若当前选中一枚目录，则建在它下面（保留嵌套层次）。
      var dir = skState.selDir || '';
      promptDialog('放在哪个子目录？（可留空＝技能根目录；多级用 / 分隔）', dir).then(function (d) {
        if (d === null) return;
        return api('POST', '/api/skills/create', { name: name, dir: d || '', source: '' }).then(function (r) {
          skHint('已新建：' + (r.path || name), 'ok');
          skLoadTree().then(function () { if (r.path) skOpenSkill(r.path); });
        }).catch(function (e) { skHint('新建失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
      });
    });
  }

  // ============================================================ 右键菜单：目录/技能增删改查
  //
  // 复用 01b-ui-ctx-menu.js 的 window.mowenCtxOpen（同一套收起四条腿），按「技能 / 目录 /
  // 空白」三类目标给菜单项。所有写侧动作都带 parentAbs（树节点的绝对路径）回后端，由
  // impl.RelDirUnderRoot 换算成相对可写根的路径——前端不手算盘符与大小写。
  // 只读来源（workspace / 用户级）只给查看·定位·导出·复制路径，写动作一律不显。

  function skWritableRootAbs() {
    for (var i = 0; i < skState.roots.length; i++) {
      if (skState.roots[i].writable) return skState.roots[i].path || '';
    }
    return '';
  }

  /** 从 SKILL.md 绝对路径取所在目录（跨平台同时认 / 与 \）。 */
  function skParentOf(abs) {
    var s = String(abs || '').replace(/[\\/]+$/, '');
    var i = Math.max(s.lastIndexOf('/'), s.lastIndexOf('\\'));
    return i > 0 ? s.slice(0, i) : '';
  }
  function skNameOf(abs) {
    var s = String(abs || '').replace(/[\\/]+$/, '').split(/[\\/]/);
    var last = s.pop() || '';
    return /^skill\.md$/i.test(last) ? (s.pop() || last) : last;
  }
  function skCollectDirs(nodes, out) {
    (nodes || []).forEach(function (n) {
      if (n.type === 'dir') { out.push(n.abs || ''); skCollectDirs(n.children, out); }
    });
    return out;
  }

  function skDownloadText(name, text) {
    var blob = new Blob([text], { type: 'text/markdown;charset=utf-8' });
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url; a.download = name;
    document.body.appendChild(a); a.click();
    setTimeout(function () { document.body.removeChild(a); URL.revokeObjectURL(url); }, 0);
  }

  function skCtxTarget(e) {
    var t = e.target && e.target.closest ? e.target : null;
    if (!t || !t.closest) return { type: 'blank', abs: '', writable: true };
    var leaf = t.closest('[data-sk-leaf]');
    if (leaf) return { type: 'skill', abs: leaf.getAttribute('data-sk-leaf') || '', writable: leaf.getAttribute('data-sk-w') !== '0' };
    var dir = t.closest('[data-sk-dir]');
    if (dir) return { type: 'dir', abs: dir.getAttribute('data-sk-dir') || '', writable: dir.getAttribute('data-sk-w') !== '0' };
    var rh = t.closest('[data-sk-root]');
    if (rh) return { type: 'dir', abs: rh.getAttribute('data-sk-root') || '', writable: rh.getAttribute('data-sk-w') !== '0' };
    return { type: 'blank', abs: '', writable: true };
  }

  function skCtxItems(tg) {
    var it = [];
    if (tg.type === 'skill') {
      it.push({ act: 'open', label: '打开 / 编辑' });
      it.push({ act: 'export', label: '导出 SKILL.md' });
      if (tg.writable) {
        it.push({ sep: true });
        it.push({ act: 'copy', label: '另存为副本…' });
        it.push({ act: 'rename', label: '重命名…' });
        it.push({ act: 'del-skill', label: '删除技能', del: true });
      }
      it.push({ sep: true });
      it.push({ act: 'reveal', label: '在资源管理器中显示' });
      it.push({ act: 'copy-path', label: '复制文件路径' });
      if (tg.writable) {
        it.push({ act: 'new-skill', label: '在此目录新建技能…' });
        it.push({ act: 'mkdir', label: '在此目录新建子目录…' });
      }
    } else if (tg.type === 'dir') {
      if (tg.writable) {
        it.push({ act: 'new-skill', label: '在此目录新建技能…' });
        it.push({ act: 'mkdir', label: '在此目录新建子目录…' });
        it.push({ act: 'rename', label: '重命名目录…' });
        it.push({ act: 'del-dir', label: '删除目录（含子项）', del: true });
        it.push({ sep: true });
        it.push({ act: 'install-url', label: '从 URL 安装到该目录…' });
      }
      it.push({ act: 'reveal', label: '在资源管理器中打开' });
      it.push({ act: 'copy-path', label: '复制目录路径' });
      it.push({ sep: true });
      it.push({ act: 'online', label: '查网上技能…' });
      it.push({ act: 'expand', label: '展开 / 折叠该目录' });
    } else {
      it.push({ act: 'new-skill', label: '新建技能…' });
      it.push({ act: 'mkdir', label: '新建子目录…' });
      it.push({ act: 'install-url', label: '通过 URL 安装技能…' });
      it.push({ act: 'online', label: '查网上技能…' });
      it.push({ sep: true });
      it.push({ act: 'expand-all', label: '全部展开' });
      it.push({ act: 'collapse-all', label: '全部折叠' });
    }
    it.push({ sep: true });
    it.push({ act: 'refresh', label: '刷新技能树' });
    return it;
  }

  /** 目标对应的「新建 / 安装落点」：目录节点用它自己，技能节点用所在目录，空白用根。 */
  function skCtxParent(tg) {
    if (tg.type === 'dir') return tg.abs;
    if (tg.type === 'skill') return skParentOf(tg.abs);
    return skWritableRootAbs();
  }

  function skNewSkillIn(parentAbs) {
    promptDialog('新建技能名称（小写字母/数字/连字符，如 my-skill）：', '').then(function (name) {
      if (!name) return;
      return api('POST', '/api/skills/create', { name: name, parentAbs: parentAbs || '' }).then(function (r) {
        skHint('已新建：' + (r.path || name), 'ok');
        return skLoadTree().then(function () { if (r.path) skOpenSkill(r.path); });
      }).catch(function (e) { skHint('新建失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
    });
  }

  function skNewFolder() {
    var parentAbs = skState.selDir || (skState.curAbs ? skParentOf(skState.curAbs) : skWritableRootAbs());
    skNewFolderIn(parentAbs);
  }

  function skNewFolderIn(parentAbs) {
    promptDialog('新目录名（多级用 / 分隔，如 team/docs）：', '').then(function (name) {
      if (!name) return;
      return api('POST', '/api/skills/mkdir', { name: name, parentAbs: parentAbs || '' }).then(function (r) {
        skHint('已新建目录：' + (r.path || name), 'ok');
        skLoadTree();
      }).catch(function (e) { skHint('新建目录失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
    });
  }

  function skInstallWithOverwrite(route, body) {
    skHint('正在下载并安装技能…', '');
    return api('POST', route, body).then(function (r) {
      skHint('已安装：' + (r.path || ''), 'ok');
      return skLoadTree().then(function () { if (r.path) skOpenSkill(r.path); });
    }).catch(function (e) {
      var msg = (e && e.message) ? e.message : '未知错误';
      if (msg.indexOf('已存在') >= 0) {
        return confirmDialog('同名技能已存在，覆盖它吗？\n' + msg).then(function (ok) {
          if (!ok) { skHint('已取消安装。', ''); return; }
          var again = {};
          for (var k in body) if (Object.prototype.hasOwnProperty.call(body, k)) again[k] = body[k];
          again.overwrite = true;
          return skInstallWithOverwrite(route, again);
        });
      }
      skHint('安装失败：' + msg, 'err');
    });
  }

  function skInstallUrlIn(parentAbs) {
    promptDialog('技能地址（SKILL.md 直链 / zip 包 / GitHub 仓库目录 / skills.sh 详情页）：', '').then(function (url) {
      if (!url) return;
      skInstallWithOverwrite('/api/skills/install-url', { url: url, parentAbs: parentAbs || '', overwrite: false });
    });
  }

  /** 网上技能检索窗：服务端代理 skills.sh，结果逐条可安装或在系统浏览器里查看。 */
  function skOnlineDialog(parentAbs) {
    var overlay = document.createElement('div');
    overlay.className = 'modal dialog-overlay';
    var box = document.createElement('div');
    box.className = 'modal-box';
    box.style.width = '580px';

    var head = el('div', 'modal-head', '网上技能');
    var x = document.createElement('button');
    x.className = 'x'; x.type = 'button'; x.textContent = '\u00d7';
    x.addEventListener('click', function () { overlay.remove(); });
    head.appendChild(x);

    var body = el('div', 'modal-body');
    var bar = el('div', 'sk-online-bar');
    var input = document.createElement('input');
    input.className = 'input'; input.type = 'text';
    input.placeholder = '搜索技能，如 pdf / excel / frontend';
    input.setAttribute('aria-label', '搜索网上技能');
    var btn = mkBtn('搜索', 'btn primary', function () { run(); });
    bar.appendChild(input); bar.appendChild(btn);
    var status = el('div', 'sk-online-busy', '输入关键词后回车或点「搜索」。');
    status.hidden = false;
    var list = el('div', 'sk-online-list');
    body.appendChild(bar); body.appendChild(status); body.appendChild(list);

    var foot = el('div', 'modal-foot');
    foot.style.justifyContent = 'flex-end';
    foot.appendChild(mkBtn('关闭', 'btn ghost', function () { overlay.remove(); }));
    box.appendChild(head); box.appendChild(body); box.appendChild(foot);
    overlay.appendChild(box);
    overlay.addEventListener('click', function (e) { if (e.target === overlay) overlay.remove(); });
    overlay.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); overlay.remove(); }
    });
    document.body.appendChild(overlay);
    input.focus();
    input.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); run(); } });

    var rows = [];
    function say(msg) { status.textContent = msg; status.hidden = !msg; }
    function run() {
      var q = (input.value || '').trim();
      if (!q) { say('请输入搜索词。'); return; }
      say('正在检索…');
      list.innerHTML = '';
      api('GET', '/api/skills/search-online?q=' + encodeURIComponent(q) + '&limit=12').then(function (d) {
        rows = (d && d.skills) ? d.skills : [];
        if (!rows.length) { say('没有检索到技能。'); list.innerHTML = ''; return; }
        say('找到 ' + rows.length + ' 条结果；安装会写入本机技能目录。');
        var html = '';
        rows.forEach(function (r, i) {
          html += '<div class="sk-online-item"><div class="sk-online-meta"><span class="sk-online-name">' +
            esc(r.name || r.skillId || '') + '</span><span class="sk-online-sub">' +
            esc(r.source || '') + ' · ' + (r.installs || 0) + ' 次安装</span></div>' +
            '<div class="sk-online-acts">' +
            '<button type="button" class="btn ghost" data-sk-oact="view" data-sk-oi="' + i + '">查看网页</button>' +
            '<button type="button" class="btn primary" data-sk-oact="install" data-sk-oi="' + i + '">安装</button>' +
            '</div></div>';
        });
        list.innerHTML = html;
      }).catch(function (e) { say('检索失败：' + (e && e.message ? e.message : '未知错误')); });
    }

    list.addEventListener('click', function (e) {
      var b = e.target && e.target.closest ? e.target.closest('[data-sk-oact]') : null;
      if (!b) return;
      var idx = parseInt(b.getAttribute('data-sk-oi'), 10);
      var r = rows[idx];
      if (!r) return;
      if (b.getAttribute('data-sk-oact') === 'view') {
        api('POST', '/api/desktop/open-url', { url: r.pageUrl || '' })
          .catch(function (err) { say('打开浏览器失败：' + (err && err.message ? err.message : '未知错误')); });
        return;
      }
      b.disabled = true;
      say('正在安装 ' + (r.name || r.skillId || '') + '…');
      skInstallWithOverwrite('/api/skills/install-online', {
        source: r.source || '', skillId: r.skillId || '', parentAbs: parentAbs || '', overwrite: false
      }).then(function () { overlay.remove(); }).catch(function () { b.disabled = false; });
    });
  }

  function skCtxRun(act, tg) {
    var parent = skCtxParent(tg);
    var abs = tg.abs;
    if (act === 'refresh') { skLoadTree(); skHint('已刷新技能树。', ''); return; }
    if (act === 'open') { if (abs) skOpenSkill(abs); return; }
    if (act === 'new-skill') { skNewSkillIn(parent); return; }
    if (act === 'mkdir') { skNewFolderIn(parent); return; }
    if (act === 'install-url') { skInstallUrlIn(parent); return; }
    if (act === 'online') { skOnlineDialog(parent); return; }
    if (act === 'expand') {
      if (!abs) return;
      if (skState.collapsed[abs]) delete skState.collapsed[abs]; else skState.collapsed[abs] = true;
      skRenderTree(); return;
    }
    if (act === 'expand-all' || act === 'collapse-all') {
      var dirs = [];
      skState.trees.forEach(function (n) { skCollectDirs([n], dirs); });
      dirs.forEach(function (d) {
        if (act === 'collapse-all') skState.collapsed[d] = true; else delete skState.collapsed[d];
      });
      skRenderTree(); return;
    }
    if (act === 'copy-path') {
      var text = abs || skWritableRootAbs();
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(function () { skHint('已复制路径：' + text, 'ok'); })
          .catch(function () { skHint('复制失败，路径：' + text, 'err'); });
      } else skHint('路径：' + text, '');
      return;
    }
    if (act === 'reveal') {
      api('POST', '/api/skills/reveal', { path: abs || skWritableRootAbs() })
        .then(function (d) { skHint('已在资源管理器中打开：' + (d.dir || ''), 'ok'); })
        .catch(function (e) { skHint('打开失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
      return;
    }
    if (act === 'export') {
      api('GET', '/api/skills/source?path=' + encodeURIComponent(abs)).then(function (d) {
        skDownloadText(skNameOf(abs) + '.md', d.source || '');
        skHint('已导出 SKILL.md。', 'ok');
      }).catch(function (e) { skHint('导出失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
      return;
    }
    if (act === 'copy') {
      promptDialog('副本名称（小写字母/数字/连字符）：', skNameOf(abs) + '-copy').then(function (name) {
        if (!name) return;
        return api('POST', '/api/skills/copy', { path: abs, name: name, parentAbs: parent || '' }).then(function (r) {
          skHint('已创建副本：' + (r.path || name), 'ok');
          return skLoadTree().then(function () { if (r.path) skOpenSkill(r.path); });
        }).catch(function (e) { skHint('复制失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
      });
      return;
    }
    if (act === 'rename') {
      promptDialog('新名称（小写字母/数字/连字符）：', skNameOf(abs)).then(function (name) {
        if (!name) return;
        return api('POST', '/api/skills/rename', { path: abs, name: name }).then(function (r) {
          if (skState.curAbs && skState.curAbs.indexOf(abs) >= 0) {
            skState.curAbs = ''; skState.selAbs = '';
            $('#skEdit').hidden = true; $('#skEmpty').hidden = false;
          }
          skHint('已重命名：' + (r.path || name), 'ok');
          skLoadTree();
        }).catch(function (e) { skHint('重命名失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
      });
      return;
    }
    if (act === 'del-skill' || act === 'del-dir') {
      var isDir = act === 'del-dir';
      confirmDialog('确定删除' + (isDir ? '这个目录及其下全部技能' : '这个技能') + '？\n' + abs + '\n\n此操作不可撤销。')
        .then(function (ok) {
          if (!ok) return;
          return api('POST', isDir ? '/api/skills/delete-dir' : '/api/skills/delete', { path: abs }).then(function () {
            if (!isDir && skState.curAbs === abs) {
              skState.curAbs = ''; skState.sel = null; skState.selAbs = '';
              $('#skEdit').hidden = true; $('#skEmpty').hidden = false;
            }
            skHint('已删除。', 'ok'); skLoadTree();
          }).catch(function (e) { skHint('删除失败：' + (e && e.message ? e.message : '未知错误'), 'err'); });
        });
    }
  }

  function skBindContextMenu() {
    var box = $('#skTree'); if (!box) return;
    box.addEventListener('contextmenu', function (e) {
      e.preventDefault();
      var tg = skCtxTarget(e);
      if (window.mowenCtxOpen) {
        window.mowenCtxOpen(e.clientX, e.clientY, skCtxItems(tg), function (act) { skCtxRun(act, tg); });
      }
    });
  }

  function skPreview() {
    var out = $('#skPreviewOut'); if (!out) return;
    var src = skCurrentSource();
    var args = $('#skPreviewArgs').value || '';
    return api('POST', '/api/skills/preview', { source: src, args: args, path: skState.curAbs || 'preview/SKILL.md' }).then(function (d) {
      out.textContent = d.rendered || '(空)';
      if (d.ok === false) skHint('预览出错：' + (d.error || '未知错误'), 'err');
    }).catch(function (e) { out.textContent = '预览失败：' + (e && e.message ? e.message : '未知错误'); });
  }

  function skImport() {
    var input = document.createElement('input');
    input.type = 'file'; input.accept = '.md,.markdown,text/markdown,text/plain';
    input.addEventListener('change', function (e) {
      var f = e.target.files && e.target.files[0];
      if (!f) return;
      var reader = new FileReader();
      reader.onload = function () {
        var text = String(reader.result || '');
        $('#skSource').value = text;
        skSwitchTab('source');
        var info = skParseSourceLite(text);
        skSetForm(info);
        skMarkDirty(true);
        skHint('已导入 ' + f.name + '；检查无误后点「保存」落盘。', 'ok');
      };
      reader.onerror = function () { skHint('导入失败：文件读取错误。', 'err'); };
      reader.readAsText(f);
    });
    input.click();
  }

  function skExport() {
    var name = ($('#skFName').value || $('#skFDisplay').value || 'skill').trim() || 'skill';
    var src = skCurrentSource();
    var blob = new Blob([src], { type: 'text/markdown;charset=utf-8' });
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url; a.download = name + '.md';
    document.body.appendChild(a); a.click();
    setTimeout(function () { document.body.removeChild(a); URL.revokeObjectURL(url); }, 0);
  }

  // 事件绑定：左栏树点击/折叠、工具条、页签、输入脏标记、搜索、左右拖动。
  function skBindTree() {
    var box = $('#skTree'); if (!box) return;
    box.addEventListener('click', function (e) {
      var t = e.target && e.target.closest ? e.target : null;
      if (!t || !t.closest) return;
      var dir = t.closest('[data-sk-dir]');
      if (dir) {
        var abs = dir.getAttribute('data-sk-dir');
        var open = !!skState.collapsed[abs];
        if (open) delete skState.collapsed[abs]; else skState.collapsed[abs] = true;
        skRenderTree();
        skState.selDir = abs;
        return;
      }
      var leaf = t.closest('[data-sk-leaf]');
      if (leaf) {
        var a = leaf.getAttribute('data-sk-leaf');
        skState.sel = skFindAny(a);
        skState.selAbs = a;
        skState.selDir = '';
        // 单击只选中：仅切 class，不整树重绘——否则 DOM 节点被替换，浏览器不会再派发 dblclick。
        $$('#skTree [data-sk-leaf]').forEach(function (el) {
          el.classList.toggle('wf-tsel', el.getAttribute('data-sk-leaf') === a);
        });
        skHint('双击技能可查看 / 编辑内容。', '');
      }
    });
    // 双击技能叶子：加载原文到右侧表单 / 源码 / 预览。
    box.addEventListener('dblclick', function (e) {
      var t = e.target && e.target.closest ? e.target : null;
      if (!t || !t.closest) return;
      var leaf = t.closest('[data-sk-leaf]');
      if (!leaf) return;
      var a = leaf.getAttribute('data-sk-leaf');
      skState.sel = skFindAny(a);
      skState.selAbs = a;
      skState.selDir = '';
      skOpenSkill(a);
    });
  }

  function skBindToolbar() {
    var bind = function (id, fn) { var b = $('#' + id); if (b) b.addEventListener('click', fn); };
    bind('skSave', skSave);
    bind('skDelete', skDelete);
    bind('skImport', skImport);
    bind('skExport', skExport);
    bind('skNew', skNewSkill);
    bind('skNewFolder', skNewFolder);
    bind('skReload', function () { skLoadTree(); skHint('已刷新技能树。', ''); });
    bind('skOnline', function () { skOnlineDialog(skCtxParent({ type: 'blank', abs: '', writable: true })); });
    bind('skUrlInstall', function () { skInstallUrlIn(skCtxParent({ type: 'blank', abs: '', writable: true })); });
    bind('skPreviewRun', skPreview);
    $$('#modalSkillEditor [data-sktab]').forEach(function (b) {
      b.addEventListener('click', function () { skSwitchTab(b.getAttribute('data-sktab')); });
    });
    ['skFName', 'skFDisplay', 'skFDesc', 'skFShort', 'skFAuthor', 'skFArg', 'skFWhen', 'skFExamples',
      'skFUser', 'skFNoModel', 'skFBody'].forEach(function (id) {
      var el = $('#' + id); if (el) el.addEventListener('input', function () { skMarkDirty(true); });
    });
    var src = $('#skSource'); if (src) src.addEventListener('input', function () { skMarkDirty(true); });
    var search = $('#skSearch'); if (search) search.addEventListener('input', function () {
      skState.filter = (search.value || '').trim().toLowerCase(); skRenderTree();
    });
    var args = $('#skPreviewArgs'); if (args) args.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') skPreview();
    });
  }

  function skBindResizer() {
    var bar = $('#skResizer'); if (!bar) return;
    var wrap = $('.sk-wrap'); if (!wrap) return;
    var dragging = false;
    bar.addEventListener('mousedown', function (e) {
      dragging = true; bar.classList.add('dragging'); e.preventDefault();
    });
    document.addEventListener('mousemove', function (e) {
      if (!dragging) return;
      var rect = wrap.getBoundingClientRect();
      var w = Math.max(180, Math.min(520, e.clientX - rect.left));
      wrap.style.setProperty('--sk-rail-w', w + 'px');
    });
    document.addEventListener('mouseup', function () {
      if (!dragging) return; dragging = false; bar.classList.remove('dragging');
    });
  }

  // 菜单入口：全局点击代理（与 Function Graph 同款），命中 #tsMenuSkillEditor 即开标签。
  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target : null;
    if (t && t.closest('#tsMenuSkillEditor')) { e.preventDefault(); skOpen(); }
  });

  skBindTree();
  skBindToolbar();
  skBindContextMenu();
  skBindResizer();
