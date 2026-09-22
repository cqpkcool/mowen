  function initCapabilityTestModal() {
    var m = $('#capabilityTestModal');
    if (!m) return;
    m.addEventListener('click', function (e) {
      if (e.target.id === 'capabilityTestModal') closeCapabilityTestModal();
      var modeBtn = e.target.closest('.ct-mode-btn');
      if (modeBtn) setCapMode(modeBtn.getAttribute('data-mode'));
      if (e.target.id === 'ctFormatArgs') formatCapArgs();
      if (e.target.id === 'ctResetJson' || e.target.id === 'ctResetArgs') resetCapArgs();
      if (e.target.id === 'ctCopyResult') copyCapResult();
    });
    var c = $('#ctClose'); if (c) c.addEventListener('click', closeCapabilityTestModal);
    m.querySelectorAll('.ct-tab').forEach(function (tab) {
      tab.addEventListener('click', function () { switchCapabilityTab(tab.getAttribute('data-cattab')); });
    });
    var list = $('#ctList');
    if (list) list.addEventListener('click', function (e) {
      var item = e.target.closest('.ct-list-item');
      if (item) selectCapabilityTool(item.getAttribute('data-name'), item.getAttribute('data-group'));
    });
    var run = $('#ctRunOne'); if (run) run.addEventListener('click', runSelectedCapabilityTool);
    var ta = $('#ctArgs');
    if (ta) ta.addEventListener('input', function () { if (capMode === 'json') syncJsonToForm(false); });
    document.addEventListener('keydown', function (e) {
      if (!m.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); closeCapabilityTestModal(); }
    });
  }

  // 能力自检：左侧侧边栏按 group 折叠列出 工具/技能/MCP，点击某项在右侧弹出测试窗体
  // （功能描述 + 预填 demo 参数 + 测试按钮），点击测试经 /api/tools/execute 执行实际功能。
  var capTools = [];        // 全部工具（含 function / skill / mcp 三类）
  var capSelected = null;   // 当前选中 {name, group}
  var capCurrentTool = null; // 当前选中的工具对象
  var currentCapTab = 'tools';
  var capCollapsedGroups = {}; // tab -> Set(group)
  var capCollapsedGroupsInited = {}; // tab -> bool（首次渲染后设为 true，避免每次都重置折叠态）
  var capMode = 'form';     // 'form' | 'json'
  var capDemoArgs = {};     // 原始 demo 参数，用于重置
  var capDynamicOptions = {}; // 动态下拉选项缓存：{ sessions: [...] }

  function capGroupLabel(g) {
    var map = {
      core: '核心', file: '文件', search: '搜索', shell: '命令行', plan: '计划',
      worker: '管理', browser: '浏览器', studio: 'studio',
      skill: '技能', mcp: 'MCP',
      media_video: '视频', media_image: '图片', media_doc: '文档', media: 'media',
      nuphus_browser: '浏览器', nuphus_desktop: '桌面', nuphus: 'nuphus'
    };
    return map[g] || g || '其他';
  }

  function loadCapabilityTools() {
    capTools = [];
    setCapabilityListStatus('加载中…');
    api('GET', '/api/tools').then(function (d) {
      capTools = (d && d.tools) || [];
      refreshCapabilityTabCounts();
      switchCapabilityTab(currentCapTab);
    }).catch(function (e) {
      setCapabilityListStatus('加载失败：' + ((e && e.message) ? e.message : '请求错误'));
    });
  }

  function refreshCapabilityTabCounts() {
    var counts = { tools: 0, skills: 0, mcp: 0 };
    capTools.forEach(function (t) {
      var g = (t.group === 'skill') ? 'skills' : (t.group === 'mcp') ? 'mcp' : 'tools';
      counts[g]++;
    });
    setText('#ctTabTools', counts.tools);
    setText('#ctTabSkills', counts.skills);
    setText('#ctTabMcp', counts.mcp);
  }

  function switchCapabilityTab(tab) {
    currentCapTab = tab;
    capSelected = null;
    capCurrentTool = null;
    capMode = 'form';
    var empty = $('#ctEmpty'); if (empty) empty.hidden = false;
    var detail = $('#ctDetail'); if (detail) detail.hidden = true;
    var res = $('#ctResult'); if (res) res.hidden = true;
    setText('#ctResultStatus', '');
    var m = $('#capabilityTestModal');
    if (m) m.querySelectorAll('.ct-tab').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-cattab') === tab);
    });
    var s = $('#ctSearch'); if (s) s.value = '';
    setCapMode('form', true);
    renderCapabilityList(tab);
  }

  function renderCapabilityList(tab) {
    var list = $('#ctList');
    if (!list) return;
    var items = capTools.filter(function (t) {
      if (tab === 'skills') return t.group === 'skill';
      if (tab === 'mcp') return t.group === 'mcp';
      return t.group !== 'skill' && t.group !== 'mcp';
    });

    var s = $('#ctSearch');
    var q = (s && s.value || '').trim().toLowerCase();
    if (q) {
      items = items.filter(function (t) {
        var gLabel = capGroupLabel(t.group);
        var blob = ((t.name || '') + ' ' + (t.description || '') + ' ' + gLabel).toLowerCase();
        return blob.indexOf(q) !== -1;
      });
    }

    if (!items.length) { setCapabilityListStatus(q ? '没有匹配的工具' : '该分类暂无工具'); syncCapExpandAllBtn(); return; }

    if (!capCollapsedGroups[tab]) capCollapsedGroups[tab] = new Set();
    var collapsedSet = capCollapsedGroups[tab];

    list.innerHTML = '';
    var groups = {};
    var order = [];
    items.forEach(function (t) {
      var g = t.group || 'misc';
      if (!groups[g]) { groups[g] = []; order.push(g); }
      groups[g].push(t);
    });

    // 首次渲染本 tab 时默认全部折叠；后续保留用户展开/收缩偏好
    if (!capCollapsedGroupsInited[tab]) {
      order.forEach(function (g) { collapsedSet.add(g); });
      capCollapsedGroupsInited[tab] = true;
    }

    order.forEach(function (g) {
      var gItems = groups[g];
      var groupRow = el('div', 'cap-group');
      groupRow.setAttribute('data-g', g);
      var header = el('div', 'cap-group-head');
      var collapsed = collapsedSet.has(g);
      var arrow = el('span', 'cap-group-arrow');
      arrow.innerHTML = CARET_SVG;
      arrow.style.transform = collapsed ? '' : 'rotate(90deg)';
      header.appendChild(arrow);
      header.appendChild(el('span', 'cap-group-name', capGroupLabel(g)));
      header.appendChild(el('span', 'cap-group-count', String(gItems.length)));
      groupRow.appendChild(header);
      var body = el('div', 'cap-group-body' + (collapsed ? ' cap-group-body-collapsed' : ''));
      gItems.forEach(function (t) {
        var item = el('div', 'ct-list-item');
        item.setAttribute('data-name', t.name);
        item.setAttribute('data-group', t.group);
        item.innerHTML =
          '<span class="ct-li-name">' + escHtml(t.name) + '</span>' +
          '<span class="ct-li-desc">' + escHtml(t.description || '') + '</span>' +
          (t.readOnly ? '<span class="ct-li-ro">只读</span>' : '');
        body.appendChild(item);
      });
      header.addEventListener('click', function () {
        var nowCollapsed = body.classList.contains('cap-group-body-collapsed');
        if (nowCollapsed) {
          body.classList.remove('cap-group-body-collapsed');
          collapsedSet.delete(g);
          arrow.style.transform = 'rotate(90deg)';
        } else {
          body.classList.add('cap-group-body-collapsed');
          collapsedSet.add(g);
          arrow.style.transform = '';
        }
        syncCapExpandAllBtn();
      });
      groupRow.appendChild(body);
      list.appendChild(groupRow);
    });

    syncCapExpandAllBtn();
    bindCapabilityBar();
  }

  function syncCapExpandAllBtn() {
    var btn = $('#ctExpandAll');
    if (!btn) return;
    var list = $('#ctList');
    var bodies = list ? list.querySelectorAll('.cap-group-body') : [];
    var collapsedCount = list ? list.querySelectorAll('.cap-group-body-collapsed').length : 0;
    var allExpanded = bodies.length > 0 && collapsedCount === 0;
    btn.textContent = allExpanded ? '全部收缩' : '全部展开';
  }

  function bindCapabilityBar() {
    var bar = $('#ctSearch') && $('#ctSearch').parentElement;
    if (!bar || bar.__capBind) return;
    bar.__capBind = true;
    var searchInput = $('#ctSearch');
    var expandAllBtn = $('#ctExpandAll');
    if (searchInput) {
      searchInput.addEventListener('input', function () {
        renderCapabilityList(currentCapTab);
        var ni = $('#ctSearch');
        if (ni) { ni.focus(); var v = ni.value; ni.setSelectionRange(v.length, v.length); }
      });
    }
    if (expandAllBtn) {
      expandAllBtn.addEventListener('click', function () {
        var list = $('#ctList');
        if (!list) return;
        var anyCollapsed = list.querySelectorAll('.cap-group-body-collapsed').length > 0;
        var expand = anyCollapsed;
        expandAllBtn.textContent = expand ? '全部收缩' : '全部展开';
        list.querySelectorAll('.cap-group-body').forEach(function (b) {
          if (expand) b.classList.remove('cap-group-body-collapsed');
          else b.classList.add('cap-group-body-collapsed');
        });
        list.querySelectorAll('.cap-group-arrow').forEach(function (a) { a.style.transform = expand ? 'rotate(90deg)' : ''; });
        var set = capCollapsedGroups[currentCapTab];
        if (!set) set = capCollapsedGroups[currentCapTab] = new Set();
        if (expand) {
          set.clear();
        } else {
          list.querySelectorAll('.cap-group').forEach(function (grp) { set.add(grp.getAttribute('data-g')); });
        }
      });
    }
  }

  function setCapabilityListStatus(msg) {
    var list = $('#ctList');
    if (list) list.innerHTML = '<div class="ct-list-empty">' + escHtml(msg) + '</div>';
  }

  function selectCapabilityTool(name, group) {
    capSelected = { name: name, group: group };
    var tool = null;
    for (var i = 0; i < capTools.length; i++) { if (capTools[i].name === name) { tool = capTools[i]; break; } }
    if (!tool) return;
    capCurrentTool = tool;
    var empty = $('#ctEmpty'); if (empty) empty.hidden = true;
    var detail = $('#ctDetail'); if (detail) detail.hidden = false;
    setText('#ctDetailGroup', groupLabel(group));
    setText('#ctDetailName', tool.name);
    setText('#ctDetailDesc', tool.description || '（无描述）');
    var args = genDemoArgs(tool.parameters, '', tool.name);
    capDemoArgs = JSON.parse(JSON.stringify(args));
    var ta = $('#ctArgs');
    if (ta) ta.value = JSON.stringify(args, null, 2);
    renderSchemaForm(tool.parameters, args);
    var res = $('#ctResult'); if (res) res.hidden = true;
    setText('#ctResultStatus', '');
    var list = $('#ctList');
    if (list) list.querySelectorAll('.ct-list-item').forEach(function (el) {
      el.classList.toggle('active', el.getAttribute('data-name') === name);
    });
  }

  function groupLabel(group) {
    if (group === 'skill') return '技能';
    if (group === 'mcp') return 'MCP';
    return '工具';
  }

  // 依据 parameters JSON Schema 生成预填 demo 参数。
  // 优先级：schema 显式 default > 枚举首值 > 参数名启发式默认值（按当前 toolName 上下文） > 类型兜底占位值。
  // 对象/数组递归填充，因此所有 function calling 工具打开时都会有可改的默认测试数据。
  function genDemoArgs(schema, key, toolName) {
    if (!schema) return '';
    if (schema.default !== undefined && schema.default !== null) {
      return JSON.parse(JSON.stringify(schema.default));
    }
    var type = schema.type || 'string';
    // 参数名启发式优先（覆盖 object/array 的递归，如 modelConfig / todos）
    var h = heuristicDefault(key, type, schema, toolName);
    if (h !== undefined) return h;
    if (type === 'object') {
      if (schema.properties) {
        var out = {};
        Object.keys(schema.properties).forEach(function (k) {
          out[k] = genDemoArgs(schema.properties[k], k, toolName);
        });
        return out;
      }
      return {};
    }
    if (type === 'array') {
      if (schema.items) return [genDemoArgs(schema.items, key, toolName)];
      return [];
    }
    if (type === 'integer' || type === 'number') return 0;
    if (type === 'boolean') return false;
    if (type === 'string' && schema.enum && schema.enum.length) return schema.enum[0];
    return '';
  }

  // 常见参数名启发式默认值表；未命中时回退类型占位，保证所有 function calling 参数都有值。
  function heuristicDefault(key, type, schema, toolName) {
    if (!key) return undefined;
    var t = (toolName || '').toLowerCase();
    if (type === 'string' && schema && schema.enum && schema.enum.length) return schema.enum[0];

    // ---- demo 测试数据目录约定（所有 function calling 工具统一）----
    //   输入文件：test_dir/input<序号>.<扩展名>（扩展名按工具类型推导）
    //   输出文件：test_dir/<工具名>/out.<扩展名>
    //   输入目录：test_dir       输出目录：test_dir/<工具名>
    // 媒体/文档工具额外做上下文感知（输出扩展名需匹配工具白名单，避免触发扩展名校验失败）。
    var fn = (t || 'output');
    var inF = function (ext, suffix) { return 'test_dir/input' + (suffix || '') + '.' + (ext || 'txt'); };
    var outF = function (ext) { return 'test_dir/' + fn + '/out.' + (ext || 'txt'); };
    var outD = function () { return 'test_dir/' + fn; };
    var isImageTool = t.indexOf('image') !== -1 && t.indexOf('pdf') === -1 && t.indexOf('video') === -1;
    var isVideoTool = t.indexOf('video') !== -1 || t.indexOf('audio') !== -1;

    if (key === 'path') {
      if (isImageTool) return inF('jpg');
      if (isVideoTool) return inF('mp4');
      if (t.indexOf('pdf') !== -1) return inF('pdf');
      if (t.indexOf('doc') !== -1) return inF('docx');
      return inF('txt');
    }
    if (/^input_path$/i.test(key)) {
      if (isImageTool) return inF('jpg');
      if (isVideoTool) return inF('mp4');
      if (t.indexOf('pdf') !== -1) return inF('pdf');
      if (t.indexOf('doc') !== -1) return inF('docx');
      return inF('txt');
    }
    if (/^input_paths$/i.test(key)) {
      if (t.indexOf('images_to_pdf') !== -1 || isImageTool) return [inF('jpg', '1'), inF('jpg', '2')];
      if (t.indexOf('pdf') !== -1) return [inF('pdf', '1'), inF('pdf', '2')];
      if (isVideoTool) return [inF('mp4', '1'), inF('mp4', '2')];
      return [inF('txt', '1'), inF('txt', '2')];
    }
    // 通用输出文件参数：output_path / output_file / dest / destination / new_path / to_path
    if (/^(output_path|output_file|dest|destination|new_path|to_path)$/i.test(key)) {
      if (t.indexOf('gif') !== -1) return outF('gif');
      if (t.indexOf('audio') !== -1 || t.indexOf('video_extract_audio') !== -1) return outF('mp3');
      if (isImageTool) return outF('png');
      if (t.indexOf('pdf') !== -1) return outF('pdf');
      if (isVideoTool) return outF('mp4');
      if (t.indexOf('doc') !== -1) return outF('docx');
      return outF('txt');
    }
    // 通用输出目录参数
    if (/^(output_dir|out_dir|dest_dir|destination_dir)$/i.test(key)) return outD();

    // 媒体处理常用数值/枚举参数
    if (key === 'fps') return 10;
    if (key === 'scale') return 480;
    if (key === 'width') return 800;
    if (key === 'height') return 600;
    if (key === 'max_width') return 800;
    if (key === 'max_height') return 600;
    if (key === 'bitrate') return '192k';
    if (key === 'start_sec') return 0;
    if (key === 'end_sec') return 10;
    if (key === 'interval_secs') return 1;
    if (key === 'direction') return 'horizontal';
    if (key === 'degrees') return 90;
    if (/^pages$/i.test(key)) return [1, 3];
    if (key === 'max_pages') return 5;
    if (key === 'max_chars') return 2000;
    if (key === 'quality') {
      if (t.indexOf('image') !== -1) return 82;
      if (t.indexOf('video') !== -1) return 'medium';
      return 82;
    }
    if (key === 'format') {
      if (t.indexOf('audio') !== -1 || t.indexOf('video_extract_audio') !== -1) return 'mp3';
      if (t.indexOf('image') !== -1) return 'png';
      return 'mp4';
    }

    // 通用输入文件 / 目录参数：一律落在 test_dir 下
    if (/^(target_file|file_path|filepath|path|file|target|source|source_path|src_path|old_path|filename)$/i.test(key)) return inF('txt');
    if (/^(target_directory|directory|dir|folder|target_dir|source_dir|src_dir|input_dir)$/i.test(key)) return 'test_dir';
    // 注：create_dirs / create_files 的 paths 数组由 schema 自带 default（test_dir/sub1...）提供，
    // 遵循「schema 显式 default 优先」，此处不再重复约定。
    if (key === 'content') return 'Hello, World!\n';
    if (key === 'old_string') return 'Hello, World!';
    if (key === 'new_string') return 'Hello, Mowen!';

    if (key === 'command') return 'echo hello';
    if (key === 'description') return '测试命令';

    if (/^(query|search|keyword|q)$/i.test(key)) return 'test query';

    // grep 能力自检：默认在工作区根目录下搜所有文件，确保用户只要改关键字就能查到东西。
    if (t === 'grep') {
      if (/^(pattern|regex|regexp)$/i.test(key)) return 'TODO';
      if (key === 'path') return '.';
      if (/^(glob|include|exclude|mask|filter)$/i.test(key)) return '*';
      if (key === 'head_limit') return 20;
    }
    if (/^(pattern|regex|regexp)$/i.test(key)) return 'TODO|FIXME';
    if (/^(glob|include|exclude|mask|filter)$/i.test(key)) return '**/*.go';
    if (key === 'url') return 'https://example.com';
    if (/^(selector|xpath|css_selector)$/i.test(key)) return 'body';
    if (/^(text|input_text)$/i.test(key)) return '测试文本';

    if (key === 'name') return 'test_name';
    if (key === 'title') return '测试标题';
    if (key === 'status') return 'pending';
    if (key === 'type') return 'file';

    if (key === 'depth') return 1;
    if (/^(limit|page_size|per_page|max_results)$/i.test(key)) return 100;
    if (/^(offset|page|skip|start)$/i.test(key)) return 1;

    if (key === 'run_in_background') return false;
    if (key === 'timeout') return 120;
    if (key === 'enabled') return true;
    if (key === 'readOnly') return false;

    if (key === 'role') return 'assistant';
    if (key === 'systemPrompt') return '你是一个乐于助人的 AI 助手。';
    if (key === 'workingDir') return '.';
    if (key === 'configDir') return './config';

    if (key === 'provider') return 'openai';
    if (key === 'model') return 'gpt-4o';
    if (key === 'baseUrl') return 'https://api.openai.com/v1';
    if (key === 'apiKey') return 'sk-...';
    if (key === 'temperature') return 0.7;
    if (key === 'maxTokens') return 2000;
    if (key === 'thinking') return false;
    if (key === 'reasoningEffort') return 'low';
    if (key === 'imageURLEnabled') return true;

    if (key === 'activeForm') return '测试中';
    if (key === 'prompt') return '请描述这张图片的内容';

    if (key === 'modelConfig') {
      return {
        provider: 'openai',
        model: 'gpt-4o',
        baseUrl: 'https://api.openai.com/v1',
        apiKey: 'sk-...',
        temperature: 0.7,
        maxTokens: 2000
      };
    }

    return undefined;
  }

  function setCapMode(mode, silent) {
    if (mode !== 'form' && mode !== 'json') return;
    capMode = mode;
    var formBox = $('#ctFormMode');
    var jsonBox = $('#ctJsonMode');
    if (formBox) formBox.hidden = (mode !== 'form');
    if (jsonBox) jsonBox.hidden = (mode !== 'json');
    var m = $('#capabilityTestModal');
    if (m) m.querySelectorAll('.ct-mode-btn').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-mode') === mode);
    });
    if (!silent) {
      if (mode === 'form') syncJsonToForm(true);
      else syncFormToJson();
    }
  }

  function renderSchemaForm(schema, args) {
    var box = $('#ctFormMode');
    if (!box) return;
    box.innerHTML = '';
    if (!schema || !schema.properties || Object.keys(schema.properties).length === 0) {
      box.innerHTML = '<div class="ct-field-hint">该工具无参数，可直接点击测试。</div>';
      return;
    }
    var required = new Set((schema.required || []));
    Object.keys(schema.properties).forEach(function (key) {
      var p = schema.properties[key];
      var val = args && args[key];
      var field = buildCapField(key, p, val, required.has(key));
      box.appendChild(field);
    });
  }

  function buildCapField(key, p, val, isRequired) {
    var type = (p && p.type) || 'string';
    var desc = (p && p.description) || '';
    var enums = (p && p.enum) || [];
    var wrap = el('div', 'ct-form-field');
    var label = el('label', 'ct-field-label', key);
    if (isRequired) {
      var req = el('span', 'ct-field-required', '*');
      label.appendChild(req);
    }
    wrap.appendChild(label);

    var control;
    if (type === 'boolean') {
      var checkLabel = el('label', 'ct-field-check');
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.setAttribute('data-key', key);
      cb.checked = !!val;
      checkLabel.appendChild(cb);
      checkLabel.appendChild(el('span', '', desc || '启用'));
      control = checkLabel;
    } else if (type === 'integer' || type === 'number') {
      var num = document.createElement('input');
      num.type = 'number';
      num.className = 'ct-field-input';
      num.setAttribute('data-key', key);
      num.value = (val === undefined || val === null) ? '' : String(val);
      if (type === 'integer') num.step = '1';
      control = num;
    } else if (enums && enums.length) {
      var sel = document.createElement('select');
      sel.className = 'ct-field-select';
      sel.setAttribute('data-key', key);
      var placeholder = el('option', '', '-- 请选择 --');
      placeholder.value = '';
      sel.appendChild(placeholder);
      enums.forEach(function (opt) {
        var o = el('option', '', String(opt));
        o.value = String(opt);
        if (val !== undefined && String(val) === String(opt)) o.selected = true;
        sel.appendChild(o);
      });
      control = sel;
    } else if (p && p['x-source'] === 'sessions') {
      var ssel = document.createElement('select');
      ssel.className = 'ct-field-select';
      ssel.setAttribute('data-key', key);
      ssel.setAttribute('data-x-source', 'sessions');
      var emptyOpt = el('option', '', '当前会话（留空）');
      emptyOpt.value = '';
      ssel.appendChild(emptyOpt);
      var sessions = capDynamicOptions.sessions || [];
      if (!sessions.length) {
        var loadingOpt = el('option', '', '（会话列表加载中…）');
        loadingOpt.value = '';
        ssel.appendChild(loadingOpt);
      }
      sessions.forEach(function (s) {
        var label = (s.title || s.id || '');
        if (s.id && s.title && s.title !== s.id) label += ' (' + s.id.slice(0, 8) + '...)';
        var o = el('option', '', label);
        o.value = s.id || '';
        if (val !== undefined && String(val) === String(s.id || '')) o.selected = true;
        ssel.appendChild(o);
      });
      control = ssel;
    } else if (isTextareaProp(key, type, desc)) {
      var ta = document.createElement('textarea');
      ta.className = 'ct-field-textarea';
      ta.setAttribute('data-key', key);
      ta.rows = 3;
      ta.value = (val === undefined || val === null) ? '' : String(val);
      control = ta;
    } else if (type === 'array' || type === 'object') {
      var jta = document.createElement('textarea');
      jta.className = 'ct-field-textarea';
      jta.setAttribute('data-key', key);
      jta.setAttribute('data-json', '1');
      jta.rows = 3;
      jta.value = JSON.stringify(val === undefined ? (type === 'array' ? [] : {}) : val, null, 2);
      control = jta;
    } else {
      var inp = document.createElement('input');
      inp.type = 'text';
      inp.className = 'ct-field-input';
      inp.setAttribute('data-key', key);
      inp.value = (val === undefined || val === null) ? '' : String(val);
      if (p && p.placeholder) inp.placeholder = p.placeholder;
      control = inp;
    }

    wrap.appendChild(control);
    if (desc) {
      wrap.appendChild(el('div', 'ct-field-hint', desc));
    }

    control.addEventListener('input', syncFormToJson);
    control.addEventListener('change', syncFormToJson);
    return wrap;
  }

  function isTextareaProp(key, type, desc) {
    if (type !== 'string') return false;
    var hints = ['content', 'code', 'script', 'prompt', 'text', 'json', 'html', 'query', 'body', 'message', 'sql', 'yaml', 'markdown'];
    var low = (key + ' ' + (desc || '')).toLowerCase();
    return hints.some(function (h) { return low.indexOf(h) !== -1; });
  }

  function collectFormArgs() {
    var out = {};
    var m = $('#ctFormMode');
    if (!m) return out;
    m.querySelectorAll('[data-key]').forEach(function (ctrl) {
      var key = ctrl.getAttribute('data-key');
      var type = ctrl.getAttribute('type');
      var isJson = ctrl.getAttribute('data-json') === '1';
      if (ctrl.tagName === 'INPUT' && type === 'checkbox') {
        out[key] = ctrl.checked;
      } else if (ctrl.tagName === 'INPUT' && type === 'number') {
        var v = ctrl.value.trim();
        if (v === '') out[key] = 0;
        else {
          var n = Number(v);
          out[key] = isNaN(n) ? v : n;
        }
      } else if (isJson) {
        try {
          out[key] = JSON.parse(ctrl.value || '{}');
        } catch (e) {
          out[key] = {};
        }
      } else {
        out[key] = ctrl.value;
      }
    });
    return out;
  }

  function syncFormToJson() {
    var args = collectFormArgs();
    var ta = $('#ctArgs');
    if (ta) ta.value = JSON.stringify(args, null, 2);
  }

  function syncJsonToForm(tryRender) {
    var ta = $('#ctArgs');
    if (!ta) return;
    try {
      var args = JSON.parse(ta.value || '{}');
      if (args === null || typeof args !== 'object' || Array.isArray(args)) args = {};
      if (tryRender && capCurrentTool) renderSchemaForm(capCurrentTool.parameters, args);
    } catch (e) {
      // JSON 编辑时可能暂时不合法，不回写表单
    }
  }

  function formatCapArgs() {
    var ta = $('#ctArgs');
    if (!ta) return;
    try {
      var obj = JSON.parse(ta.value || '{}');
      ta.value = JSON.stringify(obj, null, 2);
      syncJsonToForm(true);
    } catch (e) {
      setText('#ctResultStatus', 'JSON 格式错误');
    }
  }

  function resetCapArgs() {
    if (!capCurrentTool) return;
    capDemoArgs = genDemoArgs(capCurrentTool.parameters, '', capCurrentTool.name);
    var ta = $('#ctArgs');
    if (ta) ta.value = JSON.stringify(capDemoArgs, null, 2);
    renderSchemaForm(capCurrentTool.parameters, capDemoArgs);
    setText('#ctResultStatus', '');
  }

  function setCapRunning(running) {
    var btn = $('#ctRunOne');
    var spin = $('#ctRunSpinner');
    var txt = btn ? btn.querySelector('.ct-btn-text') : null;
    if (btn) btn.disabled = !!running;
    if (spin) spin.hidden = !running;
    if (txt) txt.textContent = running ? '执行中' : '测试';
  }

  function runSelectedCapabilityTool() {
    if (!capSelected) { setText('#ctResultStatus', '请先选择一项'); return; }
    var ta = $('#ctArgs');
    var raw = ta ? ta.value : '';
    var args = {};
    if (raw && raw.trim()) {
      try {
        args = JSON.parse(raw);
        if (args === null || typeof args !== 'object' || Array.isArray(args)) args = {};
      } catch (err) {
        setText('#ctResultStatus', '参数 JSON 解析失败');
        showCapResult(false, '', '参数 JSON 解析失败：' + err.message, 0);
        return;
      }
    }
    setCapRunning(true);
    setText('#ctResultStatus', '执行中…');
    setCapStatusClass('running');
    var res = $('#ctResult'); if (res) res.hidden = true;
    // 工具测试以「当前编辑 worker 的工作目录」执行：携带 workerId，由后端按 worker 解析工作目录
    // （未保存的新 worker 无 id，退回全局工作区，与旧行为一致）。
    var workerModal = document.getElementById('modalWorker');
    var workerId = workerModal ? (workerModal.getAttribute('data-id') || '') : '';
    api('POST', '/api/tools/execute', { name: capSelected.name, args: args, workerId: workerId }).then(function (d) {
      var ok = !!(d && d.ok);
      var result = (d && d.result != null) ? String(d.result) : '';
      var dur = (d && d.durationMs != null) ? d.durationMs : 0;
      setCapRunning(false);
      setText('#ctResultStatus', ok ? '执行成功' : '执行失败');
      setCapStatusClass(ok ? 'ok' : 'err');
      showCapResult(ok, result, ok ? '' : result, dur);
    }).catch(function (e) {
      setCapRunning(false);
      var msg = (e && e.message) ? e.message : '请求失败';
      setText('#ctResultStatus', '请求失败');
      setCapStatusClass('err');
      showCapResult(false, '', msg, 0);
    });
  }

  function setCapStatusClass(kind) {
    var s = $('#ctResultStatus');
    if (!s) return;
    s.classList.remove('ok', 'err');
    if (kind === 'ok' || kind === 'err') s.classList.add(kind);
  }

  function showCapResult(ok, result, errMsg, dur) {
    var res = $('#ctResult'); if (!res) return;
    res.hidden = false;
    res.classList.toggle('ok', ok);
    res.classList.toggle('err', !ok);
    setText('#ctResultBody', ok ? result : errMsg);
    setText('#ctResultMeta', '耗时 ' + dur + ' ms');
    var label = $('#ctResultLabel');
    if (label) label.textContent = ok ? '执行成功' : '执行失败';
  }

  function copyCapResult() {
    var body = $('#ctResultBody');
    if (!body) return;
    var text = body.textContent || '';
    if (!text) return;
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        var btn = $('#ctCopyResult');
        if (btn) { btn.textContent = '已复制'; btn.classList.add('copied'); setTimeout(function () { btn.textContent = '复制'; btn.classList.remove('copied'); }, 1500); }
        toast('已复制到剪贴板', 'ok');
      }).catch(function () { fallbackCopy(text); });
    } else {
      fallbackCopy(text);
    }
  }

  function fallbackCopy(text) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed'; ta.style.left = '-9999px';
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand('copy');
      var btn = $('#ctCopyResult');
      if (btn) { btn.textContent = '已复制'; btn.classList.add('copied'); setTimeout(function () { btn.textContent = '复制'; btn.classList.remove('copied'); }, 1500); }
      toast('已复制到剪贴板', 'ok');
    } catch (e) {
      toast('复制失败', 'err');
    }
    document.body.removeChild(ta);
  }

  function setText(sel, txt) {
    var el = $(sel); if (el) el.textContent = (txt == null ? '' : String(txt));
  }

  function openRolePresetsModal() {
    closeTsMenu();
    rpEditingId = null;
    $('#rpForm').hidden = true;
    $('#rpSave').hidden = true;
    $('#rpFormErr').textContent = '';
    $('#rpSearch').value = '';
    loadRolePresetsTable().catch(fail);
    show('#modalRolePresets');
  }

  function loadRolePresetsTable() {
    return api('GET', ROLE_PRESET_API).then(function (list) {
      S.rolePresets = list || [];
      renderRolePresetsTable($('#rpSearch').value);
    });
  }

  function renderRolePresetsTable(filter) {
    var box = $('#rpRows'); if (!box) return;
    filter = (filter || '').toLowerCase();
    var items = S.rolePresets.filter(function (p) {
      return !filter || (p.name || '').toLowerCase().indexOf(filter) >= 0 || (p.role || '').toLowerCase().indexOf(filter) >= 0;
    });
    box.innerHTML = '';
    $('#rpEmpty').style.display = items.length ? 'none' : 'block';
    items.forEach(function (p) {
      var tr = document.createElement('tr');
      tr.innerHTML =
        '<td class="cell-name">' + escHtml(p.name) + '</td>' +
        '<td class="cell-sub">' + escHtml(p.role || '—') + '</td>' +
        '<td>' + escHtml(p.mode || 'assistant') + '</td>' +
        '<td>' + (p.builtIn ? '<span class="tag tag-builtin">内置</span>' : '') + '</td>' +
        '<td class="col-act"><span class="row-act">' +
          '<button class="btn link" data-act="edit">编辑</button>' +
          (p.builtIn ? '' : '<button class="btn link danger" data-act="del">删除</button>') +
        '</span></td>';
      tr.querySelector('[data-act="edit"]').addEventListener('click', function () { editRolePreset(p); });
      var del = tr.querySelector('[data-act="del"]');
      if (del) del.addEventListener('click', function () { deleteRolePreset(p.id, p.name); });
      box.appendChild(tr);
    });
  }

  function newRolePreset() {
    rpEditingId = null;
    $('#rpFormTitle').textContent = '新建预设';
    $('#rpFName').value = '';
    $('#rpFRole').value = '';
    $('#rpFPrompt').value = '';
    setModePick('#rpFModeRow', 'assistant');
    $('#rpFormErr').textContent = '';
    $('#rpForm').hidden = false;
    $('#rpSave').hidden = false;
    $('#rpFName').focus();
  }

  function editRolePreset(p) {
    rpEditingId = p.id;
    $('#rpFormTitle').textContent = '编辑预设 · ' + (p.name || p.id);
    $('#rpFName').value = p.name || '';
    $('#rpFRole').value = p.role || '';
    $('#rpFPrompt').value = p.systemPrompt || '';
    setModePick('#rpFModeRow', p.mode || 'assistant');
    $('#rpFormErr').textContent = '';
    $('#rpForm').hidden = false;
    $('#rpSave').hidden = false;
    $('#rpFName').focus();
  }

  function setModePick(sel, mode) {
    $$(sel + ' .mode-pick').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-mode') === mode);
    });
  }

  function saveRolePreset() {
    var name = $('#rpFName').value.trim();
    if (!name) { $('#rpFormErr').textContent = '名称不能为空'; return; }
    var act = $('#rpFModeRow .mode-pick.active');
    var mode = act ? act.getAttribute('data-mode') : 'assistant';
    var body = {
      name: name,
      role: $('#rpFRole').value.trim(),
      systemPrompt: $('#rpFPrompt').value,
      mode: mode
    };
    var p = rpEditingId
      ? api('PUT', ROLE_PRESET_API + '/' + rpEditingId, body)
      : api('POST', ROLE_PRESET_API, body);
    p.then(function () {
      $('#rpForm').hidden = true;
      $('#rpSave').hidden = true;
      toast(rpEditingId ? '已更新预设' : '已新建预设', 'ok');
      return loadRolePresetsTable();
    }).catch(fail);
  }

  function deleteRolePreset(id, name) {
    confirmDialog('删除角色预设「' + (name || id) + '」？').then(function (ok) {
      if (!ok) return;
      api('DELETE', ROLE_PRESET_API + '/' + id).then(function () {
        toast('已删除', 'ok');
        return loadRolePresetsTable();
      }).catch(fail);
    });
  }

  // ============================================================ 维护：模型配置值表
  var MODEL_API = '/api/ai/config/models';

  function openModelTableModal() {
    closeTsMenu();
    mtPickMode = false;
    mtEditingId = null;
    $('#mtForm').hidden = true;
    $('#mtSave').hidden = true;
    $('#mtFormErr').textContent = '';
    $('#mtSearch').value = '';
    $('#mtNew').style.display = '';
    $('#modalModelTable .modal-head span').textContent = '模型配置值表';
    loadModelTable().catch(fail);
    // 注入存储键小字（model_configs 表各列）
    applyCfgKeyHints(document.getElementById('mtForm'), CFG_KEY_HINTS_MODEL_TABLE);
    show('#modalModelTable');
  }

  function loadModelTable() {
    return api('GET', MODEL_API).then(function (list) {
      mtRows = list || [];
      renderModelTable($('#mtSearch').value);
      // 同步预设选择行的显隐：表为空时隐藏
      var row = $('#modelPresetRow');
      if (row) row.style.display = mtRows.length ? '' : 'none';
    });
  }

  function renderModelTable(filter) {
    var box = $('#mtRows'); if (!box) return;
    filter = (filter || '').toLowerCase();
    var items = mtRows.filter(function (r) {
      return !filter || [r.name, r.label, r.model, r.provider, r.baseUrl].join(' ').toLowerCase().indexOf(filter) >= 0;
    });
    box.innerHTML = '';
    $('#mtEmpty').style.display = items.length ? 'none' : 'block';
    items.forEach(function (r) {
      var tr = document.createElement('tr');
      tr.innerHTML =
        '<td class="cell-name">' + escHtml(r.name || r.label || '') + '</td>' +
        '<td class="cell-mono">' + escHtml(r.provider || '') + '</td>' +
        '<td class="cell-mono">' + escHtml(r.model || '') + '</td>' +
        '<td class="cell-sub cell-mono">' + escHtml(r.baseUrl || '') + '</td>' +
        '<td>' + (r.builtIn ? '<span class="tag tag-builtin">内置</span>' : '') + '</td>' +
        '<td class="col-act"><span class="row-act">' +
          (mtPickMode
            ? '<button class="btn primary small" data-act="pick">选择</button>'
            : ('<button class="btn link" data-act="edit">编辑</button>' +
              (r.builtIn ? '' : '<button class="btn link danger" data-act="del">删除</button>'))
          ) +
        '</span></td>';
      if (mtPickMode) {
        tr.querySelector('[data-act="pick"]').addEventListener('click', function () { pickModelPreset(r); });
      } else {
        tr.querySelector('[data-act="edit"]').addEventListener('click', function () { editModelRow(r); });
        var del = tr.querySelector('[data-act="del"]');
        if (del) del.addEventListener('click', function () { deleteModelRow(r.id, r.name || r.id); });
      }
      box.appendChild(tr);
    });
  }

  /** 从模型配置值表中选择一条预设，填充到 worker 模型配置表单（worker/global/reviewer 三方共用）。 */
  function pickModelPreset(r) {
    $('#modalModelTable').hidden = true;
    mtPickMode = false;
    var pfx = mtPickTarget === 'global' ? 'g' : 'f';
    fillProviderSelect($('#' + pfx + 'Provider'), r.provider || '');
    $('#' + pfx + 'Model').value = r.model || '';
    $('#' + pfx + 'BaseUrl').value = r.baseUrl || '';
    toast('已选择预设：' + (r.name || r.label || r.model), 'ok');
  }

  /** 「秒」输入框 → 毫秒（落库单位）。空值/非正数返回 0，表示未指定（后端走默认或继承）。
   *  全站的超时参数在界面上统一以「秒」呈现，仅落库与后端内部仍用毫秒。 */
  function secondsToMs(v) {
    var s = parseInt((v === undefined || v === null) ? '' : String(v).trim(), 10);
    return (isFinite(s) && s > 0) ? s * 1000 : 0;
  }

