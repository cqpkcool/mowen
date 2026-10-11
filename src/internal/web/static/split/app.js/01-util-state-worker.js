/*
 * mowen-chatroom 前端 SPA（worker 单聊）
 *
 * 约定：
 *  - 所有 REST 走 api()，统一解析 {ok,data} 包络，失败抛 ApiError 由调用方 toast 提示；
 *  - 全流程不调用 console.error / 不抛未捕获异常（e2e 硬指标 console.error=0, pageerror=0）；
 *    → 该指标由「统一诊断日志 log()」机制保证：所有日志默认只进内存环形缓冲，
 *      除非显式开启调试（?debug=1 / localStorage mowen.debug=1）才真正输出，
 *      且 err 级也走 console.warn。禁止新增裸 console.*（见 log() 处红线 R1/R3）。
 *      排障用 window.__mowenDiag() 取缓冲，不要靠控制台。
 *  - 流式对话用 fetch + body.getReader() 逐帧解析 SSE，done 帧后按服务端 history 重渲染兜底。
 */
(function () {
  'use strict';

  // ============================================================ 基础工具

  var API = '/api/ai/workers';
  var LS_WORKER = 'mowen.worker';
  var LS_SESSION = 'mowen.session';
  var LS_DOCK = 'mowen.dock';
  // 流式输出偏好：全局默认 + 每个 worker 单独偏好（均存 localStorage，后端不持久化）
  var LS_GLOBAL_STREAM = 'mowen.globalStream';
  var LS_WORKER_STREAM = 'mowen.workerStream';
  // 本地待发队列：任务在跑时用户输入只写这里，不发请求（见下方「本地待发队列」一节）
  var LS_CHAT_QUEUE = 'mowen.chatQueue';
  // 附件正文的旁路键：主键里只留轻条目（id/text/nAtt），几十 KB 的 content 不进每次落盘的 JSON。
  // 分开存不是洁癖：主队列的持久化被合并在 400ms 一拍，串大字段会把这一下 stringify 撑回点击级卡顿。
  var LS_CHAT_QUEUE_ATT = 'mowen.chatQueue.atts';
  // 统一箭头图标：与轨迹行头 .trace-caret 同款空心 chevron（默认朝右，展开旋转 90° 朝下）。
  var CARET_SVG = '<svg class="trace-caret" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="M9 18l6-6-6-6"/></svg>';
  // 队列行的编辑/删除图标：不带 class（靠 .lq-icon svg 选择器上色 sizing），避免多造一次性的类名
  var LQ_EDIT_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
  var LQ_DEL_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6l-1 14H6L5 6"/><path d="M10 11v5M14 11v5"/></svg>';
  // 折回的箭头（↩ 的字形）：插话要和「编辑/删除」在视觉分量上分开，所以图标 + 文字并用。
  var LQ_INTERJECT_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 14l-4-4 4-4"/><path d="M5 10h11a4 4 0 0 1 4 4v5"/></svg>';
  // 行首的「排队中」记号（↳ 的字形）：按 2026-09-25 参照图一的单行布局补的前缀图标。
  var LQ_MARK_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 4v5a4 4 0 0 0 4 4h11"/><path d="M17 10l4 3-4 3"/></svg>';

  // 任务行四枚操作图标：与 dock 节头 .dah-ico / 左缘 .i-svg 同一套线性规格
  // （16 网格、stroke=currentColor、圆头），尺寸交给 .task-row .pdel-btn svg 统一给，
  // 所以这里不带 class —— 多造一次性类名只会被死码围栏判死。
  var TK_TRACE_SVG = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M2.5 13.5h11"/><path d="M5 13.5V8.5M8 13.5V4M11 13.5V6.8"/></svg>';
  var TK_ART_SVG = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M2 5l2-2h8l2 2v8a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V5z"/><path d="M2 5h12"/></svg>';
  var TK_DEBUG_SVG = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="5.6" width="6" height="8.6" rx="3"/><path d="M8 6.6v7"/><path d="M6.6 5.2L5.6 3.4M9.4 5.2l1-1.8"/><path d="M5 8H2.8M11 8h2.2M5 11.4H2.8M11 11.4h2.2"/></svg>';
  var TK_DEL_SVG = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3.2 4.4h9.6"/><path d="M6.1 4.4V3.3a1 1 0 0 1 1-1h1.8a1 1 0 0 1 1 1v1.1"/><path d="M4.5 4.4l.6 8.1a1 1 0 0 0 1 .95h3.8a1 1 0 0 0 1-.95l.6-8.1"/><path d="M6.6 7v3.6M9.4 7v3.6"/></svg>';

  // 界面通用线性图标族：2026-09-26 裁定「emoji 当标签」整族退役，这一族是它的替代品。
  // 规格同 dock 节头 / .i-svg（fill=none + stroke=currentColor + 圆头），尺寸统一交给 .ui-ico
  // —— class 是承重的：SVG 不带 width/height 时浏览器会退回 300×150，所以每条都必须带它。
  var ICO_COPY_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>';
  var ICO_SEARCH_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="8"/><path d="M21 21l-4.3-4.3"/></svg>';
  var ICO_FILE_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><path d="M13 2v7h7"/></svg>';
  var ICO_BOT_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="8" width="16" height="12" rx="3"/><path d="M12 4v4"/><circle cx="12" cy="2.6" r="1.4"/><path d="M9 13v1.6M15 13v1.6"/></svg>';
  var ICO_HISTORY_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 3v5h5"/><path d="M3.05 13A9 9 0 1 0 6 5.3L3 8"/><path d="M12 7.5v5l3.5 2"/></svg>';
  var ICO_CHAT_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>';
  var ICO_TOOL_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/></svg>';
  var ICO_GLOBE_SVG = '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M2 12h20"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"/></svg>';

  /** 全局流式默认：默认开启。 */
  function getGlobalStreamPref() {
    return localStorage.getItem(LS_GLOBAL_STREAM) !== '0';
  }
  /** 取某个 worker 的流式偏好：worker 未单独设置时回落全局默认。 */
  function getWorkerStreamPref(id) {
    if (id) {
      var map = {};
      try { map = JSON.parse(localStorage.getItem(LS_WORKER_STREAM) || '{}'); } catch (e) { map = {}; }
      if (Object.prototype.hasOwnProperty.call(map, id)) return !!map[id];
    }
    return getGlobalStreamPref();
  }
  function $(sel) { return document.querySelector(sel); }
  function $$(sel) { return Array.prototype.slice.call(document.querySelectorAll(sel)); }

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = String(text);
    return n;
  }

  function esc(s) {
    return String(s === undefined || s === null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  }

  // ─────────────────────────────────────────────────────────────────────────────
  // 折叠 JSON 视图（纯前端零依赖）。用于评审对话里像 request body 这种巨型 JSON
  // 字符串：解析后渲染成 ▸/▾ 树，键值类型用颜色区分；解析失败回退为纯文本。
  // 容器（.rt-returned）自带 max-height + overflow-y:auto，长树状结构天然可滚动。
  // ─────────────────────────────────────────────────────────────────────────────
  function tryParseJsonText(s) {
    if (typeof s !== 'string') return null;
    var t = s.trim();
    if (!t) return null;
    var c = t.charCodeAt(0);
    if (c !== 123 /* { */ && c !== 91 /* [ */) return null;
    try { return JSON.parse(t); } catch (e) { return null; }
  }
  function jvScalar(v) {
    if (v === null) return '<span class="jv-null">null</span>';
    if (typeof v === 'string') return '<span class="jv-str">"' + esc(v) + '"</span>';
    if (typeof v === 'number') return '<span class="jv-num">' + esc(String(v)) + '</span>';
    if (typeof v === 'boolean') return '<span class="jv-bool">' + esc(String(v)) + '</span>';
    return '<span class="jv-str">"' + esc(String(v)) + '"</span>';
  }
  // recursive node; defaultOpen 控制初始折叠深度（depth<1=最外层默认展开）
  function jvNode(value, depth) {
    var defaultOpen = depth < 1;
    var openCls = defaultOpen ? ' jv-open' : '';
    var caret = defaultOpen ? '▾' : '▸';

    if (Array.isArray(value)) {
      if (value.length === 0) return '<span class="jv-punc">[ ]</span>';
      var head = '<a class="jv-toggle' + openCls + '" href="javascript:void(0)" data-act="jv-toggle">' +
        '<span class="jv-caret">' + caret + '</span>' +
        '<span class="jv-punc">[</span> <span class="jv-meta">' + value.length + ' 项</span> <span class="jv-punc">]</span></a>';
      var rows = '';
      for (var i = 0; i < value.length; i++) {
        rows += '<div class="jv-row jv-arr"><span class="jv-key jv-idx">' + i + '</span><span class="jv-colon">:</span> ' + jvNode(value[i], depth + 1) + '</div>';
      }
      return head + '<div class="jv-children"' + (defaultOpen ? '' : ' style="display:none"') + '>' + rows + '</div>';
    }
    if (value && typeof value === 'object') {
      var keys = Object.keys(value);
      if (keys.length === 0) return '<span class="jv-punc">{ }</span>';
      var head2 = '<a class="jv-toggle' + openCls + '" href="javascript:void(0)" data-act="jv-toggle">' +
        '<span class="jv-caret">' + caret + '</span>' +
        '<span class="jv-punc">{</span> <span class="jv-meta">' + keys.length + ' 键</span> <span class="jv-punc">}</span></a>';
      var rows2 = '';
      for (var j = 0; j < keys.length; j++) {
        var k = keys[j];
        rows2 += '<div class="jv-row"><span class="jv-key">"' + esc(k) + '"</span><span class="jv-colon">:</span> ' + jvNode(value[k], depth + 1) + '</div>';
      }
      return head2 + '<div class="jv-children"' + (defaultOpen ? '' : ' style="display:none"') + '>' + rows2 + '</div>';
    }
    return jvScalar(value);
  }
  function renderJsonViewer(text) {
    var parsed = tryParseJsonText(text);
    // 复制按钮里携带的文本：能解析就用 pretty 化（2 缩进），不能就回退原文。
    // attrEsc 防 JSON 里 `"`/`&` 撑破 attribute；dataset 读回时浏览器自动反转。
    var formatted = parsed === null ? (text || '') : JSON.stringify(parsed, null, 2);
    function attrEsc(s) { return String(s).replace(/&/g, '&amp;').replace(/"/g, '&quot;'); }
    var btn = '<button type="button" class="jv-copy" data-act="jv-copy" data-text="'
      + attrEsc(formatted) + '" title="复制到剪贴板（pretty JSON）">' + ICO_COPY_SVG + ' 复制</button>';
    var body = parsed === null ? jvScalar(text) : jvNode(parsed, 0);
    return btn + '<div class="jv">' + body + '</div>';
  }

  // ────────────────────────────────────────────────────────────────────────────
  // UI 字段 → 存储键的小字标识
  //
  // 用户需求：每个配置项下面加一行小字，告诉「这个 UI 字段对应到 SQLite / JSON 里的什么 key」。
  // 范围：本轮覆盖三处模型配置面（与截图一致），不含运行参数/能力/组织配置面板
  //       （那部分走 renderConfigFields + schema，未来统一扩展时再单独处理）。
  // ────────────────────────────────────────────────────────────────────────────

  /** 给 form 内每个已知字段 form-group 末尾追加一行 key 小字。幂等：重复调用会先清掉本函数上次产物。 */
  function applyCfgKeyHints(formRoot, keymap) {
    if (!formRoot || !keymap) return;
    // 先清掉旧注入（防 modal 多次打开叠加）
    formRoot.querySelectorAll('.cfg-key[data-cfg-key]').forEach(function (n) { n.remove(); });
    Object.keys(keymap).forEach(function (id) {
      var inp = document.getElementById(id);
      if (!inp) return;
      if (!formRoot.contains(inp)) return;
      // 取最近的容器：worker 表单走 .form-group；mtForm 单元格走 .mf-cell
      var wrap = inp.closest('.form-group, .mf-cell');
      if (!wrap) wrap = inp.parentNode;
      var hint = document.createElement('div');
      hint.className = 'cfg-key';
      hint.setAttribute('data-cfg-key', '1');   // 标识来源，方便后续清掉
      hint.textContent = 'key: ' + keymap[id];
      wrap.appendChild(hint);
    });
  }

  /**
   * 各面板的 keymap（key 标识 = 真实存储路径）。
   * 后端已经在 GET 时把 snake_case 列转 camelCase，本表按"前端的 camelCase 名"也注明 SQLite 列名。
   */
  var CFG_KEY_HINTS_GLOBAL_MODEL = {
    // 全局默认模型（model_defaults 表，row id='global'）
    'gProvider':           'model_defaults.provider',
    'gModel':              'model_defaults.model',
    'gBaseUrl':            'model_defaults.base_url',
    'gApiKey':             'model_defaults.api_key',
    'gReasoning':          'model_defaults.reasoning_effort',
    'gTemp':               'model_defaults.temperature',
    'gMaxTokens':          'model_defaults.max_tokens',
    'gThinking':           'model_defaults.thinking',
    'gVision':             'model_defaults.image_url_enabled',
    // 流式输出启用 → localStorage（不是 DB 列）
    'gGlobalStream':       'localStorage[LS_GLOBAL_STREAM] (流式输出启停偏好)',
    // 预设选择按钮：跳到 model_configs 表，不直接写字段
    'btnPickGlobalModelPreset': 'model_configs.* (引用)',
    // 关联记忆/能力字段（同 modal 内的其它 g* 输入框）
    'gUserMemory':         'workers.user_memory (新 worker 默认继承)',
    'gClientConfig':       'workers.client_config (新 worker 默认继承)',
    'gNonEmployeeInfo':    'workers.non_employee_info (组织级信息)',
    'gToolsEnabled':       'workers.tools.enabled (默认能力)',
    'gSkillsEnabled':      'workers.skills.enabled (默认能力)',
    'gMcpEnabled':         'workers.mcp.enabled (默认能力)'
  };

  var CFG_KEY_HINTS_WORKER = {
    // ── 基本信息面板（workers 表顶层列） ──
    'fName':               'workers.name (TEXT 列)',
    'fRole':               'workers.role (TEXT 列)',
    'fPrompt':             'workers.system_prompt (TEXT 列)',
    'fWorkingDir':         'workers.working_dir (TEXT 列)',
    // 默认工作模式（mode-pick 组，无 input id，整组共用）→ workers.mode
    // ── 模型配置面板（workers.model_config_json JSON 列；每个 worker 独立全量副本，不再继承全局） ──
    'fProvider':           'workers.model_config_json.provider（独立副本，创建时由默认配置填充）',
    'fModel':              'workers.model_config_json.model',
    'fBaseUrl':            'workers.model_config_json.baseUrl',
    'fApiKey':             'workers.model_config_json.apiKey',
    'fTemp':               'workers.model_config_json.temperature',
    'fMaxTokens':          'workers.model_config_json.maxTokens',
    'fThinking':           'workers.model_config_json.thinking',
    'fVision':             'workers.model_config_json.imageUrlEnabled',
    'fReasoning':          'workers.model_config_json.reasoningEffort',
    'fWorkerStream':       'localStorage[LS_WORKER_STREAM] (单 worker 流式启停偏好)',
    // ── 用户信息（原"记忆与人设 → 记忆"子面板的两个未绑定字段已删除）──
    'fUserMemory':         'workers.user_memory (TEXT 列)',
    'fClientConfig':       'workers.client_config (TEXT 列，纯文本客户配置)',
    // ── 能力面板（workers.config JSON 列 — tools / skills / mcp 子键） ──
    'cap_tools_enabled':   'workers.config_json.tools.enabled (BOOLEAN)',
    'cap_skills_enabled':  'workers.config_json.skills.enabled (BOOLEAN)',
    'cap_mcp_enabled':     'workers.config_json.mcp.enabled (BOOLEAN)'
  };

  // 古董兼容：#modalModel（早期全局默认模型小弹窗，已被 #modalBasicInfo 模型 tab 替代但保留入口）
  var CFG_KEY_HINTS_MODAL_MODEL = {
    'fPreset':             'model_configs.id (引用预设)',
    'fProvider':           'model_defaults.provider',
    'fModel':              'model_defaults.model',
    'fBaseUrl':            'model_defaults.base_url',
    'fApiKey':             'model_defaults.api_key',
    'fTemp':               'model_defaults.temperature',
    'fMaxTokens':          'model_defaults.max_tokens',
    'fThinking':           'model_defaults.thinking',
    'fGlobalStream':       'localStorage[LS_GLOBAL_STREAM] (流式输出启停偏好)',
    'mReasoning':          'model_defaults.reasoning_effort'
  };

  /** 判断文件是否应作为「文本」读取并注入模型（文本 mime 或常见源码/文档扩展名）。 */
  function isTextFile(f) {
    var t = f.type || '';
    if (t.indexOf('text/') === 0) return true;
    if (/^application\/(json|xml|javascript|typescript|x-yaml|ld\+json)$/.test(t)) return true;
    if (t.indexOf('+json') >= 0 || t.indexOf('+xml') >= 0) return true;
    var name = (f.name || '').toLowerCase();
    return /\.(txt|md|markdown|json|xml|yml|yaml|csv|tsv|log|ini|cfg|conf|toml|env|properties|py|js|mjs|cjs|ts|jsx|tsx|java|go|c|h|hpp|cc|cpp|cs|rb|php|swift|kt|kts|rs|scala|sh|bash|zsh|ps1|sql|html|htm|xhtml|css|scss|sass|less|vue|svelte|gradle|r|pl|lua|dart|asm|s|vim|editorconfig|gitignore|dockerfile|makefile|cmake|tex|rst)$/.test(name);
  }

  /** 以文本方式读取文件内容（Promise）。 */
  function readFileText(file) {
    return new Promise(function (resolve) {
      try {
        var r = new FileReader();
        r.onload = function () { resolve(String(r.result == null ? '' : r.result)); };
        r.onerror = function () { resolve(''); };
        r.readAsText(file);
      } catch (e) { resolve(''); }
    });
  }

  function fmtTime(ms) {
    if (!ms) return '';
    var d = new Date(Number(ms));
    if (isNaN(d.getTime())) return '';
    var p = function (n) { return n < 10 ? '0' + n : '' + n; };
    return p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }

  // 短时间格式（仅 HH:MM，用于消息气泡内）
  function fmtShortTime(ms) {
    if (!ms) return '';
    var d = new Date(Number(ms));
    if (isNaN(d.getTime())) return '';
    var p = function (n) { return n < 10 ? '0' + n : '' + n; };
    return p(d.getHours()) + ':' + p(d.getMinutes());
  }

  /** 复制用户消息（文本 + 首图）到剪贴板：用 ClipboardItem 同时写 text/plain 与 image/png。
   *  即使 ClipboardItem.write 写图失败，fetch 拿到的 blob 也会缓存到 S._lastCopy，
   *  paste handler 在 60s 内能用相同文本命中缓存，把图片补回为附件（解决真实 Chrome 中
   复制的图片偶尔无法落剪贴板导致粘贴只剩文本的问题）。 */
  function copyMessageWithImages(text, images, btn) {
    var imgs = images || [];
    // 1) 先 fetch 所有图片到内存缓存（这一步是 paste 兜底的唯一保证）
    var imgPromises = imgs.map(function (im) {
      return fetch(im.url).then(function (res) { return res.blob(); }).then(function (blob) {
        return { blob: blob, name: im.name || ('pasted_' + Date.now() + '.png'), mime: blob.type || 'image/png', size: blob.size };
      }).catch(function () { return null; });
    });
    Promise.all(imgPromises).then(function (blobs) {
      blobs = blobs.filter(Boolean);
      if (blobs.length) {
        S._lastCopy = { text: text || '', blobs: blobs, ts: Date.now() };
      }
      // 2) 尝试用 ClipboardItem 一次性写 text + image（best effort）
      if (blobs.length && navigator.clipboard && navigator.clipboard.write && window.ClipboardItem) {
        var pngBlob = blobs[0].blob;
        var pngType = (pngBlob.type === 'image/png' || pngBlob.type === 'image/jpeg' || pngBlob.type === 'image/jpg' || pngBlob.type === 'image/webp') ? pngBlob.type : 'image/png';
        var item = {};
        item['text/plain'] = new Blob([text || ''], { type: 'text/plain' });
        item[pngType] = pngBlob;
        navigator.clipboard.write([new ClipboardItem(item)]).then(function () {
          showCopyTip(btn, blobs.length > 1 ? ('已复制（含 ' + blobs.length + ' 张图片）') : '已复制');
        }).catch(function () {
          // 写图失败降级为纯文本（图片已缓存到 S._lastCopy，paste 时能回查）
          copyTextWithHint(text || '', btn);
        });
        return;
      }
      copyTextWithHint(text || '', btn);
    });
  }

  // 编辑用户消息（回填到输入框）
  // 消息 DOM 唯一索引（用于编辑等操作精确定位目标消息元素）
  var _msgDomIdx = 0;

  /** 编辑用户消息：将气泡内容替换为内联编辑器（textarea + 附件预览 + 取消/发送）。
   *  @param {number} mid - 目标消息的 data-mid（由 renderMessage 分配的唯一索引）
   *  @param {string} text - 原始文本内容
   *  @param {Array} images - 原始消息的图片附件 [{url, name}]
   *  @param {Array} files - 原始消息的非图片文件附件 [{url, name, mime, kind}]
   */
  function editUserMessage(mid, text, images, files) {
    // 通过 data-mid 精确定位目标消息（不再依赖文本内容匹配）
    var body = $('#chatBody');
    if (!body) return;
    var targetWrap = body.querySelector('.tmsg.user[data-mid="' + mid + '"]');
    if (!targetWrap) return;
    var targetBubble = targetWrap.querySelector('.bubble');
    if (!targetBubble) return;

    // 保存原始 HTML 以便取消时恢复
    var origHTML = targetBubble.innerHTML;

    // 构建图片缩略图 HTML（若有图片）
    var imgsHTML = '';
    if (images && images.length) {
      imgsHTML = '<div class="msg-edit-imgs">';
      images.forEach(function (im) {
        imgsHTML += '<div class="msg-edit-img-wrap" data-url="' + esc(im.url || '') + '" data-name="' + esc(im.name || '') + '">' +
          '<img class="msg-edit-img" src="' + esc(im.url || '') + '" alt="' + esc(im.name || '') + '" />' +
          '<span class="msg-edit-img-del" title="移除">&times;</span>' +
          '</div>';
      });
      imgsHTML += '</div>';
    }

    // 构建文件附件 chip HTML（若有非图片文件）
    var filesHTML = '';
    if (files && files.length) {
      filesHTML = '<div class="msg-edit-files">';
      files.forEach(function (f) {
        filesHTML += '<div class="msg-edit-file-wrap" data-url="' + esc(f.url || '') + '" data-name="' + esc(f.name || '') +
          '" data-mime="' + esc(f.mime || '') + '" data-kind="' + esc(f.kind || 'file') + '">' +
          '<span class="msg-edit-file-ico"><svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg></span>' +
          '<span class="msg-edit-file-name">' + esc(f.name || '文件') + '</span>' +
          '<span class="msg-edit-file-del" title="移除">&times;</span>' +
          '</div>';
      });
      filesHTML += '</div>';
    }

    // 建立 url -> 附件对象 映射（含 content），供发送时回填，避免把大内容塞进 DOM 属性
    var fileMap = {};
    if (files) {
      files.forEach(function (f) { if (f && f.url) fileMap[f.url] = f; });
    }

    // 构建编辑器 HTML（直接用字符串确保结构完整）
    var editorHTML =
      '<div class="msg-edit">' +
        imgsHTML +
        filesHTML +
        '<textarea class="msg-edit-ta" placeholder="输入修改后的消息…">' + esc(text) + '</textarea>' +
        '<div class="msg-edit-btns">' +
          '<button type="button" class="btn tiny ghost msg-edit-cancel">取消</button>' +
          '<button type="button" class="btn tiny primary msg-edit-send">发送</button>' +
        '</div>' +
      '</div>';

    targetBubble.innerHTML = editorHTML;
    targetBubble.classList.add('editing');

    var ta = targetBubble.querySelector('.msg-edit-ta');
    var cancelBtn = targetBubble.querySelector('.msg-edit-cancel');
    var sendBtn = targetBubble.querySelector('.msg-edit-send');

    if (!ta || !cancelBtn || !sendBtn) { targetBubble.innerHTML = origHTML; return; }

    // 附件缩略图删除按钮：点击 × 移除该图片
    var delBtns = targetBubble.querySelectorAll('.msg-edit-img-del');
    for (var di = 0; di < delBtns.length; di++) {
      (function (btn) {
        btn.onclick = function (ev) {
          ev.stopPropagation();
          var wrap = btn.parentNode;
          if (wrap && wrap.parentNode) wrap.parentNode.removeChild(wrap);
        };
      })(delBtns[di]);
    }

    // 文件附件删除按钮：点击 × 移除该文件
    var fileDelBtns = targetBubble.querySelectorAll('.msg-edit-file-del');
    for (var fdi = 0; fdi < fileDelBtns.length; fdi++) {
      (function (btn) {
        btn.onclick = function (ev) {
          ev.stopPropagation();
          var wrap = btn.parentNode;
          if (wrap && wrap.parentNode) wrap.parentNode.removeChild(wrap);
        };
      })(fileDelBtns[fdi]);
    }

    // 自动调整高度
    ta.addEventListener('input', function () {
      ta.style.height = 'auto';
      ta.style.height = Math.min(ta.scrollHeight, 200) + 'px';
    });

    // 聚焦并移到末尾
    ta.focus();
    ta.setSelectionRange(ta.value.length, ta.value.length);
    ta.style.height = 'auto';
    ta.style.height = Math.min(ta.scrollHeight, 200) + 'px';

    // 取消：恢复原始内容
    cancelBtn.onclick = function (ev) {
      ev.stopPropagation();
      targetBubble.innerHTML = origHTML;
      targetBubble.classList.remove('editing');
    };

    // 发送：直接从 textarea 取值构造 payload 提交（不依赖 input.value 中转）
    sendBtn.onclick = function (ev) {
      ev.stopPropagation();
      try {
        var newText = (ta.value || '').trim();

        // 收集未被删除的图片附件（用户可点击 × 移除）
        var keptImgs = [];
        var imgWraps = targetBubble.querySelectorAll('.msg-edit-img-wrap');
        for (var i = 0; i < imgWraps.length; i++) {
          var url = imgWraps[i].getAttribute('data-url') || '';
          var name = imgWraps[i].getAttribute('data-name') || '';
          if (url) keptImgs.push({ url: url, name: name });
        }

        // 收集未被删除的文件附件（用户可点击 × 移除）
        var keptFiles = [];
        var fileWraps = targetBubble.querySelectorAll('.msg-edit-file-wrap');
        for (var fi = 0; fi < fileWraps.length; fi++) {
          var furl = fileWraps[fi].getAttribute('data-url') || '';
          var fname = fileWraps[fi].getAttribute('data-name') || '';
          var fmime = fileWraps[fi].getAttribute('data-mime') || '';
          var fkind = fileWraps[fi].getAttribute('data-kind') || 'file';
          if (furl) {
            // 从 fileMap 回填 content（编辑器 DOM 不含 content，避免大文本塞属性）
            var fsrc = fileMap[furl] || {};
            keptFiles.push({ url: furl, name: fname, mime: fmime, kind: fkind, content: fsrc.content != null ? fsrc.content : null });
          }
        }

        if (!newText && !keptImgs.length && !keptFiles.length) { toast('请输入内容', 'err'); return; }

        // 前置检查
        if (!S.worker) { toast('请先选择一个 Worker', 'warn'); return; }

        // 恢复原始气泡外观（必须在读 ta.value + 收集附件之后）
        targetBubble.innerHTML = origHTML;
        targetBubble.classList.remove('editing');

        // 同步底部输入框 UI（仅视觉效果）
        var input = $('#chatInput');
        if (input) input.value = newText;

        // 清理全局状态
        if (input) { input.value = ''; S._fitInput && S._fitInput(); }
        refreshComposerButtons();
        S.attachments = [];
        renderAttachPreview();

        // 直接渲染本地用户消息气泡（与 send() 同等效果）
        renderUserMessageLocal({
          role: 'user',
          content: newText,
          images: keptImgs.map(function (im) { return { url: im.url, name: im.name }; }),
          attachments: keptFiles.map(function (f) { return { url: f.url, name: f.name, mime: f.mime, kind: f.kind, content: f.content }; }),
          createdAt: Date.now()
        });

        // 【核心修复】直接从 newText + 附件构造 payload，不经 input.value 中转
        var payload = { message: newText, sessionId: S.sessionId || '' };
        var allAtts = keptImgs.map(function (im) {
          return { url: im.url, name: im.name, kind: 'image', mime: 'image/*' };
        }).concat(keptFiles.map(function (f) {
          return { url: f.url, name: f.name, kind: f.kind, mime: f.mime, content: f.content };
        }));
        if (allAtts.length) {
          payload.attachments = allAtts;
          if (keptImgs.length) {
            payload.images = keptImgs.map(function (im) {
              return { url: im.url, name: im.name, mime: 'image/*' };
            });
          }
        }

        // 按 Worker 偏好走同步或流式提交（与 send() 末尾一致）
        var doResubmit = function () {
          if (!getWorkerStreamPref(S.worker && S.worker.id)) submitSync(payload);
          else submitStreaming(payload);
        };
        // 重发语义：先删除该消息此前提交的任务及关联消息，再提交新文本。
        // 接口同任务列表 pdel-btn（DELETE pending-tasks/:taskId）/ tdel-btn（DELETE session-tasks/:taskId，
        // 后端级联删 messages + chat_events + agentloop 运行记录）；排队删除失败（任务已不在队列）直接忽略。
        // 删完先重载历史清掉旧气泡，再提交，避免新旧气泡并存。
        var oldTaskId = targetWrap.getAttribute('data-task-id') || '';
        if (oldTaskId && S.worker) {
          var delUrls = [
            API + '/' + S.worker.id + '/pending-tasks/' + oldTaskId,
            API + '/' + S.worker.id + '/session-tasks/' + oldTaskId
          ];
          Promise.all(delUrls.map(function (u) {
            return fetch(u, { method: 'DELETE' }).then(function (r) { return r.json(); }).catch(function () { return null; });
          // 必须等历史重载落定后再提交：loadHistory 是异步的，不等待就直接提交会导致
          // 本地乐观气泡与重载后的服务端气泡并存（双气泡/残留），刷新后才恢复正常。
          })).then(function () {
            return loadHistory().catch(function () {});
          }).then(doResubmit);
        } else {
          doResubmit();
        }

      } catch (e) {
        log('err', 'ui', 'edit-send 发送异常:', e && e.message);
        toast('发送出错：' + (e.message || '未知错误'), 'err');
        try { targetBubble.innerHTML = origHTML; targetBubble.classList.remove('editing'); } catch (_) {}
      }
    };

    // Enter 发送，Shift+Enter 换行（输入法组词的回车只确认候选词）
    ta.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        sendBtn.click();
      }
    });
  }

  function fmtSize(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    return (n / 1024 / 1024).toFixed(1) + ' MB';
  }

  // ─────────────────────────────────────────────────────────────────────────────
  // 统一诊断日志（2026-09-11）
  //
  // 背景：本文件头部约定「全流程不调用 console.error（e2e 硬指标 console.error=0）」，
  // 但历史上有 27 处裸 console 调用无条件输出，且 e2e 只打印不断言 —— 指标从未真正执行过。
  // 这里把「记录」与「输出」解耦：
  //   · 记录：永远发生，写入有界环形缓冲（可观测性不丢，且可从 window.__mowenDiag() 导出）；
  //   · 输出：仅在显式开启调试时发生（控制台零污染 = 硬指标的机制保证，而非道德约束）。
  //
  // 红线 R1：任何情况下都不得出现 console.error —— 即便调试开启，err 级也走 console.warn。
  //          否则「开启调试 → e2e FAIL」会让硬指标变成条件性谎言。
  // 红线 R3：门控默认关闭。禁止为了「方便看」把默认改成开。
  // 红线 R6：log() 内部必须 try/catch，日志绝不能成为新的异常源。
  // ─────────────────────────────────────────────────────────────────────────────
  var DIAG_RING_MAX = 200;   // 环形缓冲容量（红线 R5：必须有界，防长会话内存泄漏）
  var _diagRing = [];
  var _diagSeq = 0;

  /** 调试开关初始态：?debug=1 或 localStorage mowen.debug=1 任一命中即开。默认关闭。 */
  var _diagOn = (function () {
    try {
      if (window.localStorage && localStorage.getItem('mowen.debug') === '1') return true;
      if (window.location && /[?&]debug=1\b/.test(window.location.search || '')) return true;
    } catch (e) { /* localStorage 不可用时退化为 URL 参数判定，绝不抛错 */ }
    return false;
  })();

  /** 把任意参数规整为单行文本（对象走 JSON，Error 走 message）。 */
  function _diagText(parts) {
    try {
      return parts.map(function (p) {
        if (typeof p === 'string') return p;
        if (p && p.message) return String(p.message);
        if (p && p.name && p.name === 'AbortError') return 'AbortError';
        try { return JSON.stringify(p); } catch (e) { return String(p); }
      }).join(' ');
    } catch (e) {
      return String(parts);
    }
  }

  /**
   * 分级日志。level: 'err' > 'warn' > 'log'；tag 用于按子系统过滤
   * （net/history/render/reconnect/frame/ui/cap）。
   * 返回写入的缓冲条目（便于调用方需要时取用）。
   */
  function log(level, tag) {
    var parts = Array.prototype.slice.call(arguments, 2);
    var entry;
    try {
      entry = { n: ++_diagSeq, t: Date.now(), level: level, tag: tag, msg: _diagText(parts) };
      _diagRing.push(entry);
      if (_diagRing.length > DIAG_RING_MAX) _diagRing.shift();
    } catch (e) {
      return null; // 缓冲写失败也不得影响主流程
    }
    if (!_diagOn) return entry;   // 默认静默
    try {
      var line = '[' + tag + '] ' + entry.msg;
      // R1：err 级同样走 warn —— console.error 在本项目中被 e2e 硬指标禁用。
      if (level === 'log') console.log(line);
      else console.warn(line);
    } catch (_) { /* 控制台不可用时静默降级 */ }
    return entry;
  }

  /** 诊断出口：返回环形缓冲副本（可按需过滤）。e2e 与人工排查都走这里，不依赖控制台。 */
  function __mowenDiag(opts) {
    opts = opts || {};
    var out = _diagRing;
    if (opts.level) out = out.filter(function (x) { return x.level === opts.level; });
    if (opts.tag) out = out.filter(function (x) { return x.tag === opts.tag; });
    if (opts.since) out = out.filter(function (x) { return x.t >= opts.since; });
    return out.slice();
  }
  /** 运行时切换调试输出开关（返回切换后的状态）。 */
  function __mowenSetDebug(on) { _diagOn = !!on; return _diagOn; }
  try {
    window.__mowenDiag = __mowenDiag;
    window.__mowenSetDebug = __mowenSetDebug;
  } catch (e) { /* 非浏览器环境（如单测）忽略 */ }

  function toast(msg, kind) {
    var box = $('#toasts');
    if (!box) return;
    var t = el('div', 'toast' + (kind ? ' ' + kind : ''), msg);
    box.appendChild(t);
    setTimeout(function () { if (t.parentNode) t.parentNode.removeChild(t); }, 4200);
  }

  function ApiError(code, message, status) {
    this.name = 'ApiError';
    this.code = code || 'ERROR';
    this.message = message || '请求失败';
    this.status = status || 0;
  }
  ApiError.prototype = Object.create(Error.prototype);

  /** 统一 REST 调用：解析 {ok,data} 包络，失败抛 ApiError。 */
  function api(method, path, body) {
    var opt = { method: method, headers: { 'Accept': 'application/json' } };
    if (body !== undefined && body !== null) {
      opt.headers['Content-Type'] = 'application/json';
      opt.body = JSON.stringify(body);
    }
    return fetch(path, opt).then(function (res) {
      return res.text().then(function (txt) {
        var j = null;
        try { j = txt ? JSON.parse(txt) : null; } catch (e) { j = null; }
        if (!j) throw new ApiError('BAD_RESPONSE', 'HTTP ' + res.status + ' 响应不是合法 JSON', res.status);
        if (j.ok !== true) throw new ApiError(j.code || 'ERROR', j.message || ('HTTP ' + res.status), res.status);
        return j.data;
      });
    }, function () {
      throw new ApiError('NETWORK', '网络不可达，服务是否已启动？', 0);
    });
  }

  /** 统一错误提示：MODEL_NOT_CONFIGURED 引导去设置。 */
  function fail(e) {
    var msg = (e && e.message) ? e.message : '未知错误';
    if (e && e.code === 'MODEL_NOT_CONFIGURED') {
      toast(msg + '（点左侧「更多 → 模型设置」）', 'err');
      openModelModal();
      return;
    }
    toast(msg, 'err');
  }

  /** 顶栏连接状态指示（对齐 webapp 标题栏）：state ∈ online | offline | busy */
  function setConn(state) {
    var dot = $('#connDot'), lab = $('#connLabel');
    if (!dot || !lab) return;
    dot.className = 'conn-dot ' + (state === 'online' ? 'online' : state === 'offline' ? 'offline' : 'busy');
    lab.textContent = state === 'online' ? '就绪' : state === 'offline' ? '离线' : '连接中';
  }

  // ============================================================ 状态

  var S = {
    workers: [],
    worker: null,
    sessions: [],
    sessionId: '',
    busy: false,    // 当前 (worker,session) 是否有任务在跑——驱动「停止」按钮态（原 running/streaming 合并，二者永远同步）
    gitAvailable: null,  // 本机有没有 git 二进制：null=还没问到 / true=有 / false=确认没有。整类 git 入口的唯一判据（见 16 分片的 gitUiOn）
    abort: null,       // 当前流式连接的 AbortController，切换 worker/会话时主动断开旧流
    fileDir: '.',
    editing: '',
    attachments: [],   // 待发送文件附件 [{id,url,name,mime,size,kind:'image'|'file',content?}]
    skippedImages: [],  // 被过滤的图片名（无视觉模型）：持久提示用
    model: null,
    providers: [],
    live: null,   // 流式渲染上下文
    tail: null,      // 前端「消费线程」：当前订阅出站总线的 SSE reader（持久续连）
    tailAbort: null, // 消费线程的 AbortController
    tailSession: null, // 当前 tail 订阅的会话 id；切换/删除会话后据此判断是否需要重建订阅
    _tailGen: 0,      // 消费线程世代号：每次 openTail 自增，旧流回调据此跳过，避免覆盖新流状态
    _histGen: 0,      // loadHistory 请求世代号：仅最新请求的响应才渲染，防陈旧响应回退 DOM
    _historyHadData: false,  // 最近一次 loadHistory 是否返回过非空数据（安全网据此区分"空会话正常"与"渲染失败异常"）
    pending: 0,       // 已提交尚未完成的任务数（含排队）；用于精确管理 busy 态，避免队列期间按钮误复位
    rolePresets: [],   // 角色预设列表（从 /api/ai/role-presets 加载）
    _rtSessionId: '',  // trace modal 当前关联的会话 ID（用于自动刷新逐轮追踪）
    _rtTraceId: '',    // trace modal 当前关联的 trace ID
    _rtTaskId: '',     // trace modal 当前关联的任务 ID（从任务列表「明细」进入时绑定；空=整会话视角）
    _lastCopy: null,    // 最近一次「带图复制」缓存 {text, blobs:[{blob,name,mime,size}], ts}，用于 ClipboardItem.write 写图失败时 paste handler 兜底还原图片
    quickReasoningEffort: '',  // 弹窗选择：推理强度（''=不指定 / minimal / low / medium / high / maximum；maximum 在 DeepSeek 端归一化为 max）
    quickModelId: '',           // 弹窗选择：模型 id（来自 /api/ai/config/models，始终写入当前 worker 独立 modelConfig）
    _lastSubmitParams: null,    // 最近一次发送的提交参数（message/sessionId/attachments/images），异常时用于复现
    _debugCapture: null         // 捕获到的模型异常信息（如竖线乱码、模型卸载），供调试弹窗展示
  };
  // 按 worker ID 追踪运行状态（跨 worker 切换不丢失）
  var _runningWorkerIds = {};  // { workerId: true }
  // 调试句柄：便于控制台 / 自动化探查运行时状态（S 为模块作用域，默认不在 window 上）
  window.S = S;
  // 暴露内部函数供自动化测试调用
  S.renderAttachPreview = renderAttachPreview;
  S.clearAttachments = clearAttachments;
  S.openGlobalConfigModal = openGlobalConfigModal;
  S.saveGlobalConfig = saveGlobalConfig;

  // 进行中的工具卡片映射（key = tool id 或 name），供 toolEnd 精确定位，避免靠 DOM 倒序猜测
  var pendingToolCards = {};

  // 工具帧缓冲队列：tool_start/tool_end 到达时若 Trace 尚未绑定 live 消息（首个 live 创建前、
  // 轮次边界 finish 之后、断线重放窗口），与 node_run 一样先入队，等 bindLive flush 轨迹节点后
  // 再按序落位 —— 否则工具卡会孤儿化平铺在聊天顶层，而不是挂在「执行工具」节点名下。
  var pendingToolFrames = [];

  // 排队消息文本集合（用于发送前快速去重；与后端 findDuplicatePending 双保险）
  var pendingTexts = new Set();

  // ============================================================ worker

  function loadWorkers(preferId) {
    return api('GET', API).then(function (list) {
      S.workers = list || [];
      renderWorkers();
      var want = preferId || (S.worker && S.worker.id) || localStorage.getItem(LS_WORKER) || '';
      var hit = null;
      for (var i = 0; i < S.workers.length; i++) if (S.workers[i].id === want) hit = S.workers[i];
      if (!hit && S.workers.length) hit = S.workers[0];
      if (hit) return (window.selectWorker || selectWorker)(hit.id);
      S.worker = null;
      renderChatHeader();
      setChatEnabled(false);
      return null;
    });
  }

  function renderWorkers() {
    var root = $('#workerList');
    root.innerHTML = '';
    $('#workerEmpty').style.display = S.workers.length ? 'none' : 'block';
    if (!S.workers.length) return;

    // 平铺列表（不分组）
    S.workers.forEach(function (w) { root.appendChild(workerItemEl(w)); });

    // 渲染后不自动套用搜索过滤：避免浏览器 autofill 回填的旧值导致刷新后误隐藏 worker。
    // 过滤只在用户主动输入时触发（见 bind 中 workerSearch 的 input 事件）。
    // 每次渲染都清空搜索框，防止浏览器 autofill 注入残留值。
    var q = $('#workerSearch');
    if (q) { q.value = ''; }
  }

  // 头像配色（对齐 webapp AVATAR_COLORS）
  var AVATAR_COLORS = ['#5B8DEF','#46B97C','#E0923C','#C96BB0','#5FB6C9','#B0804F','#7E7BD6','#D06666'];
  function initial(name) {
    var n = (name || '?').trim();
    return n ? n.charAt(0).toUpperCase() : '?';
  }
  function avatarColor(name) {
    var h = 0, s = name || '';
    for (var i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0;
    return AVATAR_COLORS[h % AVATAR_COLORS.length];
  }

  /**
   * 渲染单个 worker 列表项（微信式布局：头像 | 信息区 | 删除按钮）。
   * 结构对齐 mowen-chatroom 的 .wx-item 样式体系。
   */
  function workerItemEl(w) {
    var isRunning = !!_runningWorkerIds[w.id] || !!w.busy;
    var li = el('div', 'wx-item' + (S.worker && S.worker.id === w.id ? ' active' : '') + (isRunning ? ' running' : ''));
    li.setAttribute('data-id', w.id);
    li.setAttribute('data-name', (w.name || w.id).toLowerCase());
    li.setAttribute('data-role', (w.role || '').toLowerCase());

    // 头像（38px 圆角方块，白色首字）
    var avatar = el('div', 'wx-avatar');
    avatar.style.background = avatarColor(w.name || w.id);
    avatar.textContent = initial(w.name || w.id);
    li.appendChild(avatar);

    // 信息区：上排（名称 + 计数/时间）+ 下排（预览文本 + 状态点）
    var info = el('div', 'wx-info');
    var top = el('div', 'wx-top');
    top.appendChild(el('span', 'wx-name', w.name || w.id));
    var countText = (w.sessionCount || w.totalSessions || 0) + '/' + (w.messageCount || w.totalMessages || 8);
    top.appendChild(el('span', 'wx-time', countText));
    info.appendChild(top);
    var bottom = el('div', 'wx-bottom');
    // worker 列表项下方不再把 systemPrompt 当成"消息预览"展示：它易与聊天内容混淆，
    // 且「清空会话」只清消息/任务/追踪，不会动 systemPrompt，导致用户误以为残留了消息。
    // 改为只显示角色/模式身份标签，清空会话后该栏彻底无聊天内容。
    var roleLabel = w.role || 'assistant';
    var modeLabel = (w.mode || 'assistant') === 'agent' ? '\u81ea\u4e3b\u6267\u884c' : '\u5bf9\u8bdd';
    var subText = '[' + modeLabel + '] ' + roleLabel;
    bottom.appendChild(el('span', 'wx-preview', subText));
    var dotClass = 'wx-online';
    if (w.busy) dotClass += ' busy';
    else dotClass += ' on';
    var dot = el('span', dotClass);
    dot.title = w.busy ? '\u8fd0\u884c\u4e2d' : '\u7a7a\u95f2';
    bottom.appendChild(dot);
    info.appendChild(bottom);
    li.appendChild(info);

    // 删除按钮（hover 时显示）
    var delBtn = el('button', 'wx-delete', '\u00d7');
    delBtn.title = '\u5220\u9664worker';
    delBtn.addEventListener('click', function (ev) {
      ev.stopPropagation();
      confirmDialog('\u786e\u8ba4\u5220\u9664 worker\u300c' + (w.name || w.id) + '\u300d\uff1f\u5176\u4f1a\u8bdd\u4e0e\u6d88\u606f\u4e00\u5e76\u5220\u9664\u3002').then(function (ok) {
        if (!ok) return;
        api('DELETE', API + '/' + w.id, {}).then(function () {
          if (S.worker && S.worker.id === w.id) { S.worker = null; S.sessionId = ''; }
          toast('\u5df2\u5220\u9664', 'ok');
          return loadWorkers();
        }).catch(fail);
      });
    });
    li.appendChild(delBtn);

    li.addEventListener('click', function () { (window.selectWorker || selectWorker)(w.id).catch(fail); });
    return li;
  }

  /** 按 name / role 过滤worker列表：kw 为空时显示全部。 */
  function filterWorkers(kw) {
    kw = (kw || '').toLowerCase().trim();
    var items = document.querySelectorAll('#workerList .wx-item');
    var visible = 0;
    items.forEach(function (it) {
      var hit = !kw
        || (it.getAttribute('data-name') || '').indexOf(kw) >= 0
        || (it.getAttribute('data-role') || '').indexOf(kw) >= 0;
      it.style.display = hit ? '' : 'none';
      if (hit) visible++;
    });
    // 无匹配时给出提示，避免列表一片空白无反馈
    var empty = $('#workerEmpty');
    if (empty) {
      empty.textContent = kw && !visible ? '没有匹配「' + kw + '」的worker' : '还没有 worker，点「+」创建一个。';
      empty.style.display = visible ? 'none' : 'block';
    }
  }

  function mkBtn(text, cls, fn) {
    var b = el('button', cls, text);
    b.type = 'button';
    b.addEventListener('click', fn);
    return b;
  }

