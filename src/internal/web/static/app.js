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
  // 统一箭头图标：与轨迹行头 .trace-caret 同款空心 chevron（默认朝右，展开旋转 90° 朝下）。
  var CARET_SVG = '<svg class="trace-caret" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="M9 18l6-6-6-6"/></svg>';
  // 队列行的编辑/删除图标：不带 class（靠 .lq-icon svg 选择器上色 sizing），避免多造一次性的类名
  var LQ_EDIT_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
  var LQ_DEL_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6l-1 14H6L5 6"/><path d="M10 11v5M14 11v5"/></svg>';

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
      + attrEsc(formatted) + '" title="复制到剪贴板（pretty JSON）">📋 复制</button>';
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

  var CFG_KEY_HINTS_MODEL_TABLE = {
    // 模型配置值表（model_configs 表，每行一条预设）
    'mtFName':             'model_configs.name',
    'mtFProvider':         'model_configs.provider',
    'mtFModel':            'model_configs.model',
    'mtFBaseUrl':          'model_configs.base_url',
    'mtFApiKey':           'model_configs.api_key',
    'mtFTemp':             'model_configs.temperature',
    'mtFMaxTokens':        'model_configs.max_tokens',
    'mtFTimeoutMs':        'model_configs.timeout_ms',
    'mtFConnMs':           'model_configs.connect_timeout_ms',
    'mtFRetries':          'model_configs.max_retries',
    'mtFThinking':         'model_configs.thinking',
    'mtFVision':           'model_configs.image_url_enabled',
    'mtFReasoning':        'model_configs.reasoning_effort'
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
        clearPlaceholder();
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

  var ROLE_PRESET_API = '/api/ai/role-presets';

  /** 加载角色预设列表（幂等，重复调用覆盖）。 */
  function loadRolePresets() {
    return api('GET', ROLE_PRESET_API).then(function (list) {
      S.rolePresets = list || [];
    }).catch(function () { S.rolePresets = []; });
  }

  /** 渲染角色预设下拉列表。 */
  function renderRolePresetDropdown(filter) {
    var container = $('#rolePresetList');
    if (!container) return;
    filter = (filter || '').toLowerCase();
    var items = S.rolePresets.filter(function (p) {
      return !filter || p.name.toLowerCase().indexOf(filter) >= 0 || (p.role || '').toLowerCase().indexOf(filter) >= 0;
    });
    container.innerHTML = '';
    if (!items.length) {
      container.innerHTML = '<div class="role-preset-item" style="color:var(--text-dim,#777);cursor:default;padding:14px;text-align:center;font-size:12px;">无匹配的预设</div>';
      return;
    }
    items.forEach(function (p) {
      var el = document.createElement('div');
      el.className = 'role-preset-item';
      el.setAttribute('data-id', p.id);
      el.innerHTML = '<span class="rp-name">' + escHtml(p.name) + '</span>' +
        '<span class="rp-role">' + escHtml(p.role || '—') + '</span>';
      el.addEventListener('click', function (e) { e.stopPropagation(); applyRolePreset(p); });
      container.appendChild(el);
    });
  }

  /** 将选中的角色预设填入表单（名称、角色、系统提示词、工作模式）。 */
  function applyRolePreset(p) {
    if (!p) return;
    $('#fName').value = p.name || '';
    $('#fRole').value = p.role || '';
    $('#fPrompt').value = p.systemPrompt || '';
    // 设置工作模式
    var mode = p.mode || 'assistant';
    var fModeSel = document.getElementById('fMode');
    if (fModeSel) fModeSel.value = mode;
    // 关闭选择弹窗
    closeRolePickerModal();
    // 聚焦到名称输入框以便用户微调
    $('#fName').focus();
  }

  /** 打开角色预设选择弹窗。 */
  function openRolePickerModal() {
    var modal = $('#modalRolePicker');
    if (!modal) return;
    renderRolePresetDropdown($('#rolePresetSearch').value);
    modal.removeAttribute('hidden');
    modal.style.display = '';
    $('#rolePresetSearch').focus();
  }

  function closeRolePickerModal() {
    var modal = $('#modalRolePicker');
    if (modal) { modal.setAttribute('hidden', ''); modal.style.display = 'none'; }
  }

  function hideRolePresetDropdown() {
    closeRolePickerModal();
  }

  /** HTML 转义防 XSS。 */
  function escHtml(s) {
    if (!s) return '';
    return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  }

  /**
   * 渲染 source 字符串：把反引号 `` `xxx` `` 包起来的 DB 表/列名转成 `<code>` 高亮，
   * 其余文字转义。供 openCtxCatPopup 显示「DB 表 workers.system_prompt 列」之类。
   */
  function formatSourceHtml(s) {
    if (!s) return '';
    var out = escHtml(s);
    // 配对 ``…`` 转为 <code>…</code>（多次匹配）
    return out.replace(/`([^`]+)`/g, '<code class="ctx-source-code">$1</code>');
  }

  function openWorkerModal(w) {
    $('#workerModalTitle').textContent = w ? ('\u7f16\u8f91 AI worker \u00b7 ' + (w.name || w.id)) : '\u65b0\u5efa AI worker';
    $('#modalWorker').setAttribute('data-id', w ? w.id : '');
    // 确保模型数据（S.model / S.kinds / S.modelConfigs）已加载，否则 Provider 下拉为空
    var fillForm = function () {
    // 员工身份
    $('#fName').value = w ? (w.name || '') : '';
    $('#fRole').value = w ? (w.role || '') : '';
    $('#fPrompt').value = w ? (w.systemPrompt || '') : '';
    // 模式下拉：新建 worker 时默认取后端 config/info 的 defaultMode（避免前端硬编码 'assistant'）
    var curMode = (w && w.mode) ? w.mode : (S.info && S.info.defaultMode ? S.info.defaultMode : 'assistant');
    var fModeSel2 = document.getElementById('fMode');
    if (fModeSel2) fModeSel2.value = curMode;
    // 工作目录
    setWorkingDir(w ? (w.workingDir || '') : '');

    // 清空错误提示
    var errEl = $('#workerFormErr');
    if (errEl) errEl.textContent = '';

    // 运行参数面板（员工配置）：全局默认基座 + 本 worker 覆盖
    renderWorkerConfig(w);

    // 能力面板（工具 / 技能 / MCP）：主开关 + 逐项开关，默认开启
    initCapEdit(w);

    // 用户记忆 / 客户配置：以全局默认为基座，worker 留空即继承全局
    var wd = (S.workerDefaults || {});
    $('#fUserMemory').value = (w && (w.userMemory || w.user_memory)) ? (w.userMemory || w.user_memory) : (wd.userMemory || '');
    $('#fClientConfig').value = (w && (w.clientConfig || w.client_config)) ? (w.clientConfig || w.client_config) : (wd.clientConfig || '');

    // 模型配置面板：新建 worker 以「默认配置」全量填充（独立副本），编辑时以 worker 自身配置为准。
    var gm = S.model || {};
    var wm = (w && w.modelConfig) ? w.modelConfig : {};
    // 新建、或历史数据仍为继承壳（无实际字段 / 显式 inherit:true）时，用默认配置作为初始值
    // （后端会在未提供时再次以默认配置全量快照兜底，保证拿到完整独立副本）。
    var useDefault = !w || !wm || Object.keys(wm).length === 0 || wm.inherit === true;
    var src = useDefault ? gm : wm;
    fillProviderSelect($('#fProvider'), src.provider || '');
    $('#fModel').value = src.model || '';
    $('#fBaseUrl').value = src.baseUrl || '';
    $('#fApiKey').value = '';
    $('#fApiKey').placeholder = (src.apiKeySet || wm.apiKeySet)
      ? ('已配置 ' + ((wm.apiKey || gm.apiKey) || '****') + '（留空不修改）')
      : '未配置';
    $('#fTemp').value = (src.temperature !== undefined && src.temperature !== null) ? src.temperature : 0.7;
    $('#fMaxTokens').value = src.maxTokens || 100000;
    $('#fThinking').checked = (src.thinking !== undefined) ? !!src.thinking : true;
    $('#fVision').checked = (src.imageUrlEnabled !== undefined) ? !!src.imageUrlEnabled : false;
    $('#fReasoning').value = src.reasoningEffort || '';
    // 超时参数：后端存毫秒，界面统一「秒」（留空 = 继承全局默认，不预填）
    $('#fTimeout').value = (src.timeoutMs > 0) ? Math.round(src.timeoutMs / 1000) : '';
    $('#fConn').value = (src.connectTimeoutMs > 0) ? Math.round(src.connectTimeoutMs / 1000) : '';
    $('#fRetries').value = (src.maxRetries != null) ? src.maxRetries : '';

    // 默认显示「基本信息」tab
    switchWorkerTab('basic');
    $('#modalWorker').removeAttribute('hidden');
    // 注入存储键小字（worker 模型配置 / workers.client_config JSON）
    applyCfgKeyHints(document.getElementById('modalWorker'), CFG_KEY_HINTS_WORKER);
    };
    loadModel().then(fillForm).catch(function () { fillForm(); });
    // 加载模型配置值表，同步「预设选择」行显隐（表为空则隐藏）
    loadModelTable().then(function () {
      var row = $('#modelPresetRow');
      if (row) row.style.display = (mtRows && mtRows.length > 0) ? '' : 'none';
    }).catch(function () {});
  }

  /** 读取 worker 弹窗中的模型配置：返回完整独立配置对象（无 inherit）。apiKey 留空不修改时不发送。 */
  function workerModelConfig() {
    var temp = parseFloat($('#fTemp').value);
    var maxT = parseInt($('#fMaxTokens').value, 10);
    var o = {
      provider: $('#fProvider').value.trim() || undefined,
      model: $('#fModel').value.trim() || undefined,
      baseUrl: $('#fBaseUrl').value.trim() || undefined,
      apiKey: $('#fApiKey').value.trim() || undefined,
      thinking: $('#fThinking').checked,
      imageUrlEnabled: $('#fVision').checked,
      reasoningEffort: $('#fReasoning').value || undefined
    };
    if (isFinite(temp)) o.temperature = temp;
    if (isFinite(maxT)) o.maxTokens = maxT;
    // 超时参数：界面以「秒」为单位，落库统一毫秒（留空 = 继承全局默认，不下发该键）
    var toMs = function (sel) {
      var el = $(sel); if (!el) return null;
      var raw = (el.value || '').trim();
      if (raw === '') return null;
      var s = parseInt(raw, 10);
      return (isFinite(s) && s > 0) ? s * 1000 : null;
    };
    var tMs = toMs('#fTimeout'), cMs = toMs('#fConn');
    if (tMs) o.timeoutMs = tMs;
    if (cMs) o.connectTimeoutMs = cMs;
    var rEl = $('#fRetries');
    if (rEl) {
      var rr = (rEl.value || '').trim();
      if (rr !== '') { var rn = parseInt(rr, 10); if (isFinite(rn) && rn >= 0) o.maxRetries = rn; }
    }
    return o;
  }

  function saveWorker() {
    var id = $('#modalWorker').getAttribute('data-id');
    var errEl = $('#workerFormErr');
    var name = $('#fName').value.trim();
    if (!name) { if (errEl) errEl.textContent = '\u8bf7\u586b\u5199\u540d\u79f0'; return; }

    var payload = {
      name: name,
      role: $('#fRole').value.trim() || undefined,
      mode: getSelectedMode(),
      workingDir: $('#fWorkingDir').value.trim(),
      systemPrompt: $('#fPrompt').value,
      modelConfig: workerModelConfig(),
      config: (function () {
        var cfg = collectConfigFields($('#workerCfgFieldsSchedule'), { schema: CONFIG_SCHEMA, base: CONFIG_VALUES, mode: 'worker' });
        Object.assign(cfg, collectConfigFields($('#workerCfgFieldsChatmode'), { schema: CONFIG_SCHEMA, base: CONFIG_VALUES, mode: 'worker' }));
        Object.assign(cfg, collectConfigFields($('#workerCfgFieldsContext'), { schema: CONFIG_SCHEMA, base: CONFIG_VALUES, mode: 'worker' }));
        // 能力面板（工具 / 技能 / MCP）：只按勾选项构建注册数据，必须把完整选中清单写死进
        // worker.config（不依赖全局默认，也不只在「与全局不同」时才写）。这样运行期只读取
        // worker 自身配置即可，避免未勾选的工具被全量注册。
        if (S_capEdit) {
          cfg.tools = capToSelectedCfg(S_capEdit.tools, S.catTools);
          cfg.skills = capToSelectedCfg(S_capEdit.skills, S.catSkills);
          cfg.mcp = capToSelectedCfg(S_capEdit.mcp, S.catMcp);
        }
        return cfg;
      })(),
      userMemory: overrideText($('#fUserMemory').value, (S.workerDefaults || {}).userMemory),
      clientConfig: overrideText($('#fClientConfig').value, (S.workerDefaults || {}).clientConfig)
    };
    var p = id ? api('PUT', API + '/' + id, payload) : api('POST', API, payload);
    p.then(function (w) {
      $('#modalWorker').setAttribute('hidden', '');
      toast(id ? '\u5df2\u4fdd\u5b58' : '\u5df2\u521befa ' + w.name, 'ok');
      return loadWorkers(w.id).then(function () { return loadFiles('.'); });
    }).catch(fail);
  }

  // ============================================================ 目录选择器（工作目录）

  /** 更新工作目录显示区与隐藏输入框。 */
  function setWorkingDir(path) {
    var input = $('#fWorkingDir'), display = $('#fWorkingDirDisplay'), clearBtn = $('#btnClearWorkingDir');
    if (input) input.value = path || '';
    if (display) {
      display.textContent = path || '留空使用默认 .mowen/workspace/<worker名称拼音大写>';
      display.classList.toggle('empty', !path);
      display.title = path || '';
    }
    if (clearBtn) clearBtn.disabled = !path;
  }

  var DirPicker = {
    mask: null,
    onSelect: null,
    state: { path: null, parent: '', drives: [], entries: [] },
    open: function (initialPath, onSelect) {
      if (this.mask) return;
      this.onSelect = onSelect || null;
      this.state = { path: null, parent: '', drives: [], entries: [] };
      var mask = el('div', 'wp-mask');
      mask.innerHTML =
        '<div class="wp-dialog">' +
          '<div class="wp-head"><span>选择工作目录</span><button class="x" id="wpClose">×</button></div>' +
          '<div class="wp-body">' +
            '<div class="wp-sidebar"><div class="wp-title">驱动器</div><div class="wp-drives" id="wpDrives"></div></div>' +
            '<div class="wp-main">' +
              '<div class="wp-pathbar"><button class="btn" id="wpUp">↑ 上级目录</button><div class="wp-spacer"></div><button class="btn" id="wpRefresh">↻ 刷新</button></div>' +
              '<div class="wp-current" id="wpCurrent"></div>' +
              '<div class="wp-list" id="wpList"></div>' +
            '</div>' +
          '</div>' +
          '<div class="wp-foot"><button class="modal-btn" id="wpCancel">取消</button><button class="modal-btn modal-btn-primary" id="wpOk">选择</button></div>' +
        '</div>';
      document.body.appendChild(mask);
      this.mask = mask;
      this.bind(mask);
      this.load(initialPath);
    },
    close: function () {
      if (this.mask) { this.mask.remove(); this.mask = null; }
      this.onSelect = null;
    },
    bind: function (mask) {
      var self = this;
      mask.addEventListener('mousedown', function (e) { if (e.target === mask) self.close(); });
      mask.querySelector('#wpClose').onclick = function () { self.close(); };
      mask.querySelector('#wpCancel').onclick = function () { self.close(); };
      mask.querySelector('#wpOk').onclick = function () {
        if (!self.state.path) { toast('请先选择一个目录', 'err'); return; }
        if (self.onSelect) self.onSelect(self.state.path);
        self.close();
      };
      mask.querySelector('#wpUp').onclick = function () {
        if (self.state.parent) self.browse(self.state.parent);
      };
      mask.querySelector('#wpRefresh').onclick = function () {
        if (self.state.path) self.browse(self.state.path);
      };
    },
    load: function (initialPath) {
      var self = this;
      return this.loadDrives().then(function () {
        var start = initialPath;
        if (!start) {
          return api('GET', '/api/fs/workspace').then(function (ws) {
            start = ws && ws.workspace;
            if (!start && self.state.drives.length) start = self.state.drives[0].path;
            if (start) return self.browse(start);
          }).catch(function () {
            if (self.state.drives.length) return self.browse(self.state.drives[0].path);
          });
        }
        return self.browse(start);
      });
    },
    loadDrives: function () {
      var self = this;
      return api('GET', '/api/fs/drives').then(function (r) {
        self.state.drives = (r && r.drives) || [];
      }).catch(function () {
        self.state.drives = [];
      }).then(function () {
        self.renderDrives();
      });
    },
    browse: function (path) {
      var self = this;
      if (!path) return Promise.resolve();
      return api('GET', '/api/fs/browse?path=' + encodeURIComponent(path)).then(function (r) {
        if (r && r.path !== undefined) {
          self.state.path = r.path || path;
          self.state.parent = r.parent || '';
          self.state.entries = (r.entries || []).filter(function (it) { return it.isDir || it.is_dir; });
        } else {
          toast('浏览失败', 'err');
          self.state.path = path; self.state.parent = ''; self.state.entries = [];
        }
      }).catch(function (e) {
        toast('浏览失败：' + (e && e.message ? e.message : e), 'err');
        self.state.path = path; self.state.parent = ''; self.state.entries = [];
      }).then(function () {
        self.renderDrives();
        self.renderBrowse();
      });
    },
    renderDrives: function () {
      var box = $('#wpDrives');
      if (!box) return;
      box.innerHTML = '';
      var self = this;
      this.state.drives.forEach(function (d) {
        var active = self.state.path && (self.state.path === d.path || self.state.path.toLowerCase().startsWith(d.path.toLowerCase()));
        var row = el('div', 'wp-drive' + (active ? ' active' : ''));
        row.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg><span>' + escHtml(d.name) + '</span>';
        row.onclick = function () { self.browse(d.path); };
        box.appendChild(row);
      });
    },
    renderBrowse: function () {
      var pathEl = $('#wpCurrent'), list = $('#wpList'), up = $('#wpUp');
      if (pathEl) pathEl.textContent = this.state.path || '';
      if (up) up.disabled = !this.state.parent;
      if (!list) return;
      list.innerHTML = '';
      if (!this.state.entries.length) { list.innerHTML = '<div class="wp-empty">该目录为空</div>'; return; }
      var self = this;
      this.state.entries.forEach(function (it) {
        var row = el('div', 'wp-item');
        row.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg><span>' + escHtml(it.name) + '</span>';
        row.onclick = function () { self.browse(it.path); };
        list.appendChild(row);
      });
    }
  };

  // ============================================================ 会话

  /**
   * 拉取某 worker 的会话列表。
   * @param {object} [opts] { heavy: true } 时额外重载 history / files / calls（切 worker、切会话、清空等需要全量）；
   *        消息发送完成（done）时传 { heavy:false }——history 已实时渲染，只刷新会话列表 + 调用追踪，避免界面闪烁与两次多余网络往返。
   */
  function loadSessions(preferId, opts) {
    opts = opts || {};
    var heavy = opts.heavy !== false;
    if (!S.worker) return Promise.resolve();
    var wid = S.worker.id;
    return api('GET', API + '/' + wid + '/sessions').then(function (list) {
      S.sessions = (list || []).filter(function (s) { return s.status !== 'deleted'; });
      var want = preferId || S.sessionId || S.worker.defaultSessionId || '';
      var hit = null;
      for (var i = 0; i < S.sessions.length; i++) if (S.sessions[i].id === want) hit = S.sessions[i];
      if (!hit && S.sessions.length) hit = S.sessions[0];
      S.sessionId = hit ? hit.id : '';
      if (S.sessionId) localStorage.setItem(LS_SESSION, S.sessionId);
      else localStorage.removeItem(LS_SESSION);
      renderSessions();
      renderChatHeader();
      if (!heavy) return Promise.resolve();
      return Promise.all([loadHistory(), loadFiles('.')]).then(function () {
        // 删除/切换会话后：旧消费线程仍订阅被删或旧会话，若不重建会导致新会话的流式输出不渲染。
        // 此处据 tailSession 与当前 sessionId 是否一致决定是否重建订阅。
        if (S.tailSession !== S.sessionId) return resumeStream();
      });
    });
  }

  function renderSessions() {
    var ul = $('#sessionList');
    ul.innerHTML = '';
    $('#sessionEmpty').style.display = S.sessions.length ? 'none' : 'block';

    S.sessions.forEach(function (s) {
      var li = el('li', 'session-item' + (s.id === S.sessionId ? ' active' : ''));
      li.setAttribute('data-id', s.id);
      var main = el('div', 'smain');
      main.appendChild(el('div', 'stitle', s.title || '未命名会话'));
      main.appendChild(el('div', 'smeta', (s.messageCount || 0) + ' 条 · ' + fmtTime(s.updatedAt || s.createdAt)));
      li.appendChild(main);

      var ops = el('div', 'row-ops');
      ops.appendChild(mkBtn('重命名', 'btn tiny ghost', function (ev) {
        ev.stopPropagation();
        promptDialog('新的会话名称', s.title || '').then(function (name) {
          if (name === null) return;
          name = name.trim();
          if (!name) return;
          api('PUT', API + '/' + S.worker.id + '/sessions/' + s.id, { title: name })
            .then(function () { return loadSessions(s.id); }).catch(fail);
        });
      }));
      ops.appendChild(mkBtn('删除', 'btn tiny ghost', function (ev) {
        ev.stopPropagation();
        confirmDialog('删除会话「' + (s.title || s.id) + '」？（软删除，历史仍保留在库中）').then(function (ok) {
          if (!ok) return;
          api('DELETE', API + '/' + S.worker.id + '/sessions/' + s.id, {}).then(function () {
            if (S.sessionId === s.id) S.sessionId = '';
            toast('会话已删除', 'ok');
            return loadSessions();
          }).catch(fail);
        });
      }));
      li.appendChild(ops);

      li.addEventListener('click', function () {
        if (S.sessionId === s.id) return;
        // 切会话前：断开旧流、清运行态，让按钮立刻回到空闲
        resetChatState();
        S.sessionId = s.id;
        localStorage.setItem(LS_SESSION, s.id);
        renderSessions();
        renderChatHeader();
        Promise.all([loadHistory(), loadSessionTasks()])
          .then(resumeStream)
          .catch(fail);
      });
      ul.appendChild(li);
    });
  }

  function newSession() {
    if (!S.worker) return;
    ChatScroll.userLocked = false;  // 新会话，解除锁定
    api('POST', API + '/' + S.worker.id + '/sessions', { title: '新会话 ' + fmtTime(Date.now()) })
      .then(function (s) { S.sessionId = s.id; return loadSessions(s.id); })
      .then(function () { toast('已创建会话', 'ok'); if (S.worker) loadCtxUsage(); loadSessionTasks().catch(function () {}); })
      .catch(fail);
  }

  // ============================================================ 对话渲染

  function renderChatHeader() {
    // 本地待发队列随上下文一起刷新：切员工/会话后显示的是「这个会话」自己的待发列表
    // （loadSessions 与会话点击都在 S.sessionId 落定后才调本函数，这里是唯一的收口点）。
    renderChatQueue();
    // col-mid（主对话区）显隐：按当前员工维度判定
    //   合并后只有「员工」模块：选中 worker 才显示主对话区
    var mid = document.querySelector('.col.col-mid');
    if (mid) {
      var showMid = !!S.worker;
      mid.style.display = showMid ? 'flex' : 'none';
    }
    // workbench.module-* 类控制 .worker-only-dock / .studio-only-dock 显隐。
    // 所有 S.worker/S.currentStudio 改变后自动同步（下沉到 renderChatHeader）。
    // has-review-team 由 S.currentStudio 是否绑定决定（无工作室=空态）。
    //       selectWorker(studio.executorWorkerId, {committee:true})，因此 S.worker 必然同时有值。
    //       这里绝不能加 `&& !S.worker`，否则工作室分支永假 → .studio-only-dock（委员会）永不显示。
    //   · _module==='studios'  → 工作室视图（用户点了工作室 tab、尚未选具体 studio；
    //       即便此时仍有 worker 被选中也要让工作室列表/dock 可见，否则点了 tab 像没反应）
    //   · S.worker 有值        → 员工视图
    //   · 都没有               → 都不显（dashboard：仅左员工栏）
    var wb = document.querySelector('.workbench');
    if (wb) {
      // 合并后只有「员工」模块；has-review-team 由 S.currentStudio 是否绑定决定
      wb.classList.toggle('module-workers', true);
      wb.classList.toggle('module-studios', false);
      wb.classList.toggle('has-review-team', !!S.currentStudio);
    }
    $('#chatWorkerName').textContent = S.worker ? (S.worker.name || S.worker.id) : '未选择 worker';
    // 聊天头部「Agent Loop 画布」入口：仅当选中 worker 时显示，并绑定当前 worker id
    var loopHeadBtn = $('#btnOpenAgentLoopChatHead');
    if (loopHeadBtn) {
      if (S.worker && S.worker.id) {
        loopHeadBtn.hidden = false;
        loopHeadBtn.setAttribute('data-worker-id', S.worker.id);
      } else {
        loopHeadBtn.hidden = true;
        loopHeadBtn.removeAttribute('data-worker-id');
      }
    }
    // （已删）工作室标题 #chatStudioName：工作室合并进员工后 S.currentStudio 恒为 null，
    // 该 span 与其 .studio-only-head 样式一并从 index.html / style.css 删除，此处同步移除填充代码。
    // 实现者换绑 picker 已移除（1:1 映射，执行员工=当前选中员工）
    // 标题栏头像（编辑员工入口）：有 worker 时显示首字 + 配色，否则显示占位
    var av = $('#btnEditEmployee');
    if (av) {
      if (S.worker) {
        var key = S.worker.name || S.worker.id;
        av.textContent = initial(key);
        av.style.background = avatarColor(key);
      } else {
        av.textContent = '?';
        av.style.background = '#4E5254';
      }
    }
    // 上下文用量：worker / 会话切换时刷新实时进度条
    if (S.worker) loadCtxUsage();
  }

  function setChatEnabled(on) {
    var busy = S.busy;
    // 流式进行中仍允许输入/发送：新消息交给服务端按 (worker,session) FIFO 排队，不再静默丢弃
    $('#chatInput').disabled = !on;
    refreshComposerButtons();
    $('#btnAttach').disabled = !on || !S.worker;
    $('#btnClearInput').disabled = !on;
    $('#btnClearChat').disabled = !on || S.busy;
    $('#btnNewSession').disabled = !on;
    $('#btnReloadSessions').disabled = !on;
    $('#btnReloadFiles').disabled = !on;
    $('#btnSwitchDir').disabled = !on;
    $('#btnNewFile').disabled = !on;
    $('#btnNewDir').disabled = !on;
    $('#btnOpenDir').disabled = !on;
    // 调用追踪面板已删除
    $('#btnReloadTodos').disabled = !on;
    $('#btnReloadPending').disabled = !on;
    $('#btnReloadCtxUsage').disabled = !on;
    $('#btnEditEmployee').disabled = !on;
    // chatStatus 细粒度：空闲 / 生成中…（worker 自身产出） / 审核中…（存在进行中的评审跑次）。
    // S.reviewing 仅 busy 时生效。
    var cls, txt;
    if (!busy) { cls = 'idle'; txt = '空闲'; }
    else if (S.reviewing) { cls = 'reviewing'; txt = '审核中…'; }
    else { cls = 'busy'; txt = '生成中…'; }
    $('#chatStatus').className = 'status ' + cls;
    $('#chatStatus').textContent = txt;
  }

  /** 进入/退出「任务运行中」态：联动输入框冻结与「停止」按钮激活态 + worker 列表动画。 */
  function setBusy(on) {
    S.busy = !!on;
    // 退出忙态时同步清掉「审核中」标记，避免陈旧状态在下次进入 busy 时误显示。
    if (!on) { S.reviewing = false; }
    // 维护 per-worker 运行状态映射（跨切换不丢失）
    if (S.worker) {
      if (on) _runningWorkerIds[S.worker.id] = true;
      else delete _runningWorkerIds[S.worker.id];
    }
    // 全量刷新所有 worker 项的 running 类（不再只刷 active）
    var items = document.querySelectorAll('#workerList .wx-item');
    for (var i = 0; i < items.length; i++) {
      var wid = items[i].getAttribute('data-id');
      var isRunning = !!_runningWorkerIds[wid];
      items[i].classList.toggle('running', isRunning);
      // 切换状态点：busy ↔ on
      var dot = items[i].querySelector('.wx-online');
      if (dot) {
        dot.classList.toggle('busy', isRunning);
        dot.classList.toggle('on', !isRunning);
      }
    }
    setChatEnabled(true);
    // 队列行的「插话」按钮可用性随 busy 变（空闲时无处可插），这里统一刷一次视图
    renderChatQueue();
    if (!on) scheduleQueueFlush();  // 本轮收尾：把本地待发队列按序推给服务端
  }

  /**
   * 联动发送 / 停止按钮：单一按钮（#btnSend）二合一，仅用「颜色状态」区分两种角色。
   *  - 后台忙 且 输入框为空：红色 = 停止按钮（点击触发 stopChat）
   *  - 其余（空闲 / 忙但有文本可排队）：绿色 = 发送按钮（点击触发 send），无文本时置灰禁用
   * 图标随 stop-mode 切换（发送箭头 / 停止方块），但视觉主信号是颜色。
   */
  function refreshComposerButtons() {
    var on = !!S.worker;
    var busy = S.busy;
    var ta = $('#chatInput');
    var hasText = ta && (ta.value || '').trim().length > 0;
    var stopMode = busy && !hasText;
    var btn = $('#btnSend');
    if (!btn) return;
    btn.classList.toggle('stop-mode', stopMode);
    btn.disabled = !on || (!stopMode && !hasText);
    btn.title = stopMode ? '停止' : '发送';
  }

  /** 主动断开前端「消费线程」（切换 worker / 会话 / 离开页面时调用，避免旧流串入新视图）。 */
  function abortTail() {
    if (S.tailAbort) { try { S.tailAbort.abort(); } catch (e) {} S.tailAbort = null; }
    S.tail = null;
    S.tailSession = null;
  }

  // ---------------------------------------------------------- 内容流假死看门狗
  // 内容流（/chat/stream）用 fetch SSE，无 EventSource 自带的指数退避重连，也无心跳探活。
  // 评审阶段是静默的（评审员 Review() 直接 client.Chat，不出任何业务帧，仅服务端每 5s 一条 keepalive 注释），
  // 此时若连接因标签页后台节流 / 网络抖动而「假死」（reader.read() 挂起且无错误），
  // 评审结束后下发的 user_msg 帧会被漏收，只能刷新页面走 reset+history 从 DB 重建才出现 —— 即「反馈刷新后才出来」。
  // 看门狗：记录最近一次收到分块的时间；仅当内容流正订阅且处于 producing(busy) 态、且超过阈值无任何分块时，
  // 主动 abortTail + resumeStream 重连；重连后 reset+history（DB 权威源，runOne 落库后才发帧）即把漏掉的评审气泡补出。
  var _tailLastChunk = 0;        // 内容流最近一次收到分块的时间戳（看门狗判活依据）
  var _tailWatchdogStarted = false;
  var TAIL_WATCHDOG_MS = 20000;  // 假死阈值：>4× 服务端 5s keepalive 未收到任何分块即判定假死并重连
  var _streamDropCount = 0;      // 连续断流次数（pump 意外结束或看门狗超时均累加），用于限制最大自动重连次数
  var MAX_STREAM_RETRIES = 5;    // 最大自动重连次数，超出后放弃并恢复空闲（避免网络彻底故障时无限重连）
  var _stopRequested = false;    // 用户是否已点「停止」：为 true 时禁止自动重连拉起 busy 态（防停止后重连复活）
  var _historyReplaceAllowed = false;  // 是否允许下一个 history 帧覆盖 DOM：仅续连/刷新时置 true，正常发送时置 false
  function startTailWatchdog() {
    if (_tailWatchdogStarted) return;
    _tailWatchdogStarted = true;
    setInterval(function () {
      // 仅当内容流正订阅且 producing(busy) 时才需要 keepalive；非 busy/未订阅则视为健康并续期。
      if (!S.tail || !S.busy) { _tailLastChunk = Date.now(); return; }
      if (Date.now() - _tailLastChunk > TAIL_WATCHDOG_MS) {
        log('warn', 'reconnect', '内容流 ' + TAIL_WATCHDOG_MS + 'ms 无分块，疑似假死，自动重连以补全漏收帧');
        tryAutoReconnect('watchdog超时');
      }
    }, 5000);
  }

  /** 流意外断开时的自动重连逻辑（pump 结束 + 看门狗超时 共用）。
   *  仅当仍 busy 且未超限且用户未点停止时才重连；否则安全回落到空闲态。
   *  reason 仅用于日志区分触发来源。 */
  function tryAutoReconnect(reason) {
    if (_stopRequested) {
      log('warn', 'reconnect', '已请求停止，跳过重连 (' + reason + ')');
      return;
    }
    _streamDropCount++;
    if (_streamDropCount > MAX_STREAM_RETRIES) {
      log('warn', 'reconnect', '已达最大重连次数 (' + MAX_STREAM_RETRIES + ')，放弃重连并恢复空闲 (' + reason + ')');
      if (S.busy) { S.pending = 0; setBusy(false); S.live = null; pendingToolCards = {}; pendingToolFrames = []; }
      return;
    }
    log('warn', 'reconnect', '第 ' + _streamDropCount + ' 次重连 (' + reason + ')');
    abortTail();
    resumeStream();
  }

  // ---------------------------------------------------------- 全局任务状态流
  // 双源架构：
  //   - 内容流（/chat/stream）done 帧 → 即时信号源（0 延迟），优先级最高
  //   - 状态流（/status-stream）按需推送 → 事件驱动修正源（不再定时轮询数据库）
  // done 帧到达后设 _lastDoneTs，applyStatusSnapshot 在冷却期内信任本地 idle 判断，
  // 防止状态流旧快照（busy:true）覆盖已完成的正确状态。
  var _statusStream = null;   // EventSource 实例（全页生命周期，自带断线重连）
  var _statusById = {};       // workerId -> { busy, running, pending, runningSessions:[] }
  var _lastDoneTs = 0;        // 内容流最近一次 done 帧时间戳（用于冷却期守卫）
  var DONE_COOLDOWN_MS = 1500; // done 帧后冷却窗：此期内状态流的 busy 推送被降级为 idle
  var _lastStopTs = 0;        // 用户最近一次点「停止」的时间戳（防止状态流旧快照把按钮拉回停止态）
  var STOP_COOLDOWN_MS = 3000; // 停止后冷却窗：此期内状态流的 busy 推送被降级为 idle
  var _committeePrevBusy = false; // 上一帧当前员工是否 busy（用于检测忙→闲跳变，触发委员会刷新）
  function ensureStatusStream() {
    if (_statusStream && _statusStream.readyState !== 2 /* CLOSED */) return;
    if (typeof EventSource === 'undefined') return;
    try {
      var es = new EventSource(API + '/status-stream');
      _statusStream = es;
      es.addEventListener('status', function (ev) {
        // P1-3：状态流是 chatStatus 的唯一真相源，这里吞异常会表现为「状态卡死/错乱」且无任何痕迹。
        // 补诊断记录（仅进缓冲，不改控制流）——原先的空 catch 让这类故障完全无法定位。
        try { applyStatusSnapshot(JSON.parse(ev.data || '{}')); }
        catch (e) { log('err', 'net', 'status 帧解析/应用失败:', e && e.message, 'raw=', String(ev.data || '').slice(0, 200)); }
      });
      // 事件驱动：服务端仅在相关数据变化时经 SSE 推送同名事件，前端据此刷新对应面板，
      // 替代原先对 reviewers / reviewer-runs / session-tasks / background-tasks 的前端定时轮询。
      ['reviewers', 'reviewer_runs', 'session_tasks', 'background_tasks', 'agent_loops', 'role_presets'].forEach(function (name) {
        es.addEventListener(name, onStatusDataEvent);
      });
      // EventSource 内置指数退避重连，无需手动重建；错误仅静默记录。
      es.onerror = function () {};
    } catch (e) {
      _statusStream = null;
    }
  }

  // 服务端推送的「数据变更」事件：按类型刷新对应面板（仅当面板展开 / 当前会话匹配时处理）。
  // 事件体含 {type, workerId, sessionId, payload, ts}：
  //   - workerId 与当前员工不一致时忽略（全局连接只关心当前员工）。
  //   - payload 非空时服务端已把最新数据一并推来，前端直接用其刷新 UI，不再发 GET。
  function onStatusDataEvent(ev) {
    try {
      var d = JSON.parse(ev.data || '{}');
      var type = d.type;
      var wid = d.workerId || '';
      if (wid && S.worker && wid !== S.worker.id) return;
      var payload = d.payload;
      if (type === 'reviewers' || type === 'reviewer_runs') {
        // 仅委员会 dock 段展开时刷新；cmApplyCommitteeData 复用 cmLoadReviewers 的渲染逻辑。
        var csec = document.querySelector('.dock-acc-section[data-acc="committee"]');
        if (csec && !csec.classList.contains('collapsed') && _committeeWorkerId) {
          if (payload && payload.reviewers && payload.runsView) {
            cmApplyCommitteeData(payload.reviewers, payload.runsView);
          } else {
            cmLoadReviewers();
          }
        }
      } else if (type === 'agent_loops') {
        if (typeof window.onAgentLoopsEvent === 'function') window.onAgentLoopsEvent(wid);
      } else if (type === 'session_tasks') {
        if (d.sessionId && d.sessionId !== S.sessionId) return;
        if (payload && payload.tasks) {
          renderSessionTasks(payload.tasks);
        } else {
          loadSessionTasks().catch(function () {});
        }
      } else if (type === 'background_tasks') {
        var bsec = document.querySelector('.dock-acc-section[data-acc="background-tasks"]');
        if (bsec && !bsec.classList.contains('collapsed')) {
          if (payload && payload.tasks) {
            renderBackgroundTasks(payload.tasks);
          } else {
            loadBackgroundTasks().catch(function () {});
          }
        }
      } else if (type === 'role_presets') {
        // 角色预设被创建/更新/删除（含 LLM function calling 写入）后，刷新内存列表，
        // 若角色预设选择弹窗或维护面板正开着则立即重渲染。
        loadRolePresets().then(function () {
          var picker = document.getElementById('modalRolePicker');
          if (picker && !picker.hasAttribute('hidden')) {
            renderRolePresetDropdown($('#rolePresetSearch').value);
          }
          var maint = document.getElementById('modalRolePresets');
          if (maint && !maint.hasAttribute('hidden')) {
            renderRolePresetsTable($('#rpSearch').value);
          }
        }).catch(function () {});
      }
    } catch (e) {}
  }

  /** 状态快照收口：用服务端真相统一 worker 圆点 + 当前会话 chatStatus / btnSend。
   *  走 canonical setBusy() 路径（不再手动操作 S.busy + setChatEnabled），
   *  确保 _runningWorkerIds 维护、全量圆点刷新、chatStatus/btnSend 全部通过统一入口。
   *
   *  冷却期守卫：内容流 done 帧到达后 DONE_COOLDOWN_MS 内，
   *  若状态流仍推送当前 worker 为 busy（轮询延迟/旧快照），则降级为 idle——
   *  因为内容流的 done 帧是即时信号（0 延迟），比 700ms 轮询更准确。 */
  function applyStatusSnapshot(snap) {
    var inDoneCooldown = (Date.now() - _lastDoneTs) < DONE_COOLDOWN_MS;
    var inStopCooldown = (Date.now() - _lastStopTs) < STOP_COOLDOWN_MS;
    var inCooldown = inDoneCooldown || inStopCooldown;
    var workers = (snap && snap.workers) || [];
    _statusById = {};
    var liveIds = {};
    workers.forEach(function (w) {
      _statusById[w.id] = w;
      liveIds[w.id] = true;
      // 冷却期内：若内容流已报告完成，忽略状态流的 busy 残留
      if (w.busy && inCooldown && S.worker && w.id === S.worker.id) {
        delete _runningWorkerIds[w.id]; // 信任 content stream 的 done 帧
      } else if (w.busy) {
        _runningWorkerIds[w.id] = true;
      } else {
        delete _runningWorkerIds[w.id];
      }
    });
    // A7：清理快照中已不存在（被删除）的 worker 运行态标记，避免同 id 复用误显示运行中圆点
    for (var rid in _runningWorkerIds) {
      if (!liveIds[rid]) delete _runningWorkerIds[rid];
    }
    // 全量刷新所有 worker 项圆点（覆盖 w.busy 与旧 _runningWorkerIds 残留）
    var items = document.querySelectorAll('#workerList .wx-item');
    for (var i = 0; i < items.length; i++) {
      var wid = items[i].getAttribute('data-id');
      var isRunning = !!_runningWorkerIds[wid];
      items[i].classList.toggle('running', isRunning);
      var dot = items[i].querySelector('.wx-online');
      if (dot) {
        dot.classList.toggle('busy', isRunning);
        dot.classList.toggle('on', !isRunning);
      }
    }
    // 用 canonical setBusy 统一 chatStatus / btnSend
    var cur = S.worker && _statusById[S.worker.id];
    var effectiveBusy = !!(cur && cur.busy);
    // reviewing 仅当 busy 时有效：空闲员工不可能在审核；同时写入全局态供 setChatEnabled 渲染「审核中…」。
    S.reviewing = !!(effectiveBusy && cur && cur.reviewing);
    // 只要前端还在等待内容流 done/error 帧（S.pending>0），就不允许状态流把 busy 覆盖成 false。
    // 否则员工任务刚完成、评审/续改间隙的 700ms 轮询窗口会把按钮恢复成「空闲」，
    // 而串行评审实际仍在同一 agent loop 内运行（需求：按钮保持处理中直到审核结束）。
    if (!effectiveBusy && (S.pending || 0) > 0) effectiveBusy = true;
    // 冷却期内且服务端说 busy → 强制 idle（done 帧优先）；但 pending 等待期间不适用冷却覆盖。
    if (effectiveBusy && inCooldown && (S.pending || 0) === 0) effectiveBusy = false;
    // 当前员工本轮由「忙」转「闲」：评审/任务结束时会由服务端下发 reviewer_runs / session_tasks
    // 事件并携带 payload 刷新对应面板，这里不再额外发 GET。
    _committeePrevBusy = effectiveBusy;
    setBusy(effectiveBusy);
  }

  /**
   * 打开/复用前端「消费线程」：订阅当前 (worker,session) 的出站总线（SSE）。
   * 返回 Promise，在 SSE 握手完成（订阅已登记）后立即 resolve，便于生产者提交前确保已订阅。
   * 订阅后由 pump 独立消费事件并渲染；连接断开只是退订，不影响后端任务。
   */
  function openTail() {
    abortTail();
    startTailWatchdog(); // 幂等：仅首次启动看门狗定时器
    if (!S.worker) return Promise.resolve();
    S.tailAbort = new AbortController();
    S.tailSession = S.sessionId;
    _streamDropCount = 0;   // 新连接尝试：重置断流计数（用户显式操作或自动重连都走这里）
    // 注意：_stopRequested 不在此处重置——只有用户主动发消息才清停止标记
    var gen = ++S._tailGen;
    var url = API + '/' + S.worker.id + '/chat/stream';
    return fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Accept': 'text/event-stream' },
      body: JSON.stringify({ sessionId: S.sessionId || '' }),
      signal: S.tailAbort.signal
    }).then(function (res) {
      // A5：此前未检查 res.ok / res.body，服务端 500 等错误包络会被静默当"空闲"。
      if (!res.ok || !res.body) {
        if (gen !== S._tailGen) return null;
        S.tail = null;
        S._resuming = false;
        log('err', 'net', 'server returned ' + res.status + ' (not streaming)');
        safeLoadHistory('net');
        return null;
      }
      var ct = res.headers.get('content-type') || '';
      if (ct.indexOf('text/event-stream') < 0) {
        if (gen !== S._tailGen) return null;
        S.tail = null; // 空闲：无运行中任务，需主动加载持久化历史
        S._resuming = false; // 续连但无任务在跑：清除标记，避免误拉起面板
        // 【不再主动 setBusy(false)】状态流（/status-stream + applyStatusSnapshot）是唯一真相源，
        // 会在 ≤700ms 内自动推送快照修正 chatStatus/btnSend/圆点。
        // 此处若误 reset（V9 残留），会与任务列表"执行中"产生视觉矛盾——这正是用户反馈的根因。
        loadHistory().catch(function (e) {
          // worker 不存在等错误不应静默吞掉
          var msg = e && e.message ? e.message : '加载历史失败';
          log('err', 'net', 'loadHistory error:', msg);
        });
        return null;
      }
      // 若服务端正在生产中，会先发 reset 帧让前端清空并以缓冲重建；空闲则保留 loadHistory 已渲染的历史
      S.live = null;
      S.tail = res.body.getReader();
      _tailLastChunk = Date.now(); // 新连接：时间戳续期，避免看门狗在首帧到达前误判假死
      // pump 独立运行：订阅已登记，本 Promise 立即 resolve 以便生产者提交。
      // SSE 结束时与 DB 历史对账：即使续连期间个别 DONE 帧被错过，DOM 最终也与权威历史一致（不丢消息）。
      // 【修复】pump 意外结束时若仍 busy，不再直接 setBusy(false)（旧逻辑假设流结束=任务完成，但长时间运行
      // 的任务会因网络/节流导致 SSE 断开，后端仍在跑）。改为尝试自动重连（tryAutoReconnect），让新连接从服务端获取真实状态：
      //   - 服务端仍在生产 → 新流带 reset 帧 → onReset() → setBusy(true) ✓
      //   - 服务端已完成 → 新流返回非 SSE → loadHistory + 保持空闲 ✓
      // 仅当重连次数超限才放弃并恢复空闲（tryAutoReconnect 内部处理）。
      pump(S.tail).then(function () {
        if (gen !== S._tailGen) return; // A2：旧流已失效，跳过回调，避免覆盖新流状态
        S.tail = null;
        if (S.busy) {
          // 安全网：SSE 流意外结束时，若有未完成的 live 内容先收尾
          if (S.live && S.live.text) finishLive(null);
          tryAutoReconnect('pump正常结束仍busy');
        }
        safeLoadHistory('net');
      }).catch(function (err) {
        if (err && err.name === 'AbortError') return; // A1：主动切换中断，非错误（截图根因）
        if (gen !== S._tailGen) return; // A2：旧流已失效，跳过回调
        log('err', 'net', 'stream error:', err && err.message);
        S.tail = null;
        if (S.busy) {
          if (S.live && S.live.text) finishLive(null);
          tryAutoReconnect('pump异常结束仍busy');
        }
        safeLoadHistory('net');
      });
      return null;
    }).catch(function (e) {
      if (e && e.name === 'AbortError') return null; // 主动切换，忽略
      if (gen !== S._tailGen) return null; // A2：旧流已失效
      S.tail = null;
      return null;
    });
  }

  /** 确保消费线程已建立（且订阅的是当前会话），返回握手完成的 Promise。 */
  function ensureTail() {
    if (S.tail && S.tailSession === S.sessionId) return Promise.resolve();
    return openTail();
  }

  /**
   * 切worker/切会话前调用：断开旧流、清运行态，让按钮立刻回到空闲（避免「点工人却仍显示生成中」）。
   * 不等续连：UI 上立刻复位，后端真实状态由消费线程异步补上。
   */
  function resetChatState() {
    abortTail();
    _stopRequested = false;  // 切换会话/员工：清除停止标记
    _streamDropCount = 0;
    _historyReplaceAllowed = false;  // 切走/清空时不允许任何历史帧覆盖 DOM
    S.busy = false;
    S.pending = 0;
    S.live = null;
    pendingToolCards = {};
    pendingToolFrames = [];  // 切换会话/员工：缓冲的工具帧一并作废
    liveStepsEl = null;      // 实时步骤芯片属于「这一轮这个会话」，切走即作废
    liveStepsTodos = null;
    S._pendingSubmit = null;  // 切换会话/手动清空时丢弃暂存
    setChatEnabled(true);
  }

  /**
   * 续连（页面加载 / 切换会话后调用）：打开前端「消费线程」订阅出站总线。
   * 无运行中任务则保持空闲；有运行中任务则进入 busy 态并从缓冲重建当前这一轮。
   */
  function resumeStream() {
    S._resuming = true;  // 标记「刷新/切会话后的续连」，onReset 据此自动拉起「正在执行」面板
    _stopRequested = false;  // 刷新/续连：用户主动操作，清除停止标记
    return openTail();
  }

  function clearChatBody() {
    var b = $('#chatBody');
    if (b) b.innerHTML = '';
    if (window.Trace) Trace.clear();  // 清除执行轨迹容器（与聊天内容同步）
    pendingToolCards = {};
    pendingToolFrames = [];  // 会话/worker 切换：缓冲的工具帧一并作废
    _msgDomIdx = 0;  // 重置消息 DOM 索引（清空后重建，ID 从 1 开始）
    ChatScroll.userLocked = false;  // 内容重建，解除锁定
  }

  function loadHistory() {
    if (!S.worker) return Promise.resolve();
    var reqSession = S.sessionId;
    var gen = ++S._histGen;   // A6：请求世代号，仅最新请求的响应才允许渲染
    var url = API + '/' + S.worker.id + '/chat-history' + (reqSession ? '?sessionId=' + encodeURIComponent(reqSession) : '');
    log('log', 'history', '开始: worker=' + S.worker.id + ' session=' + (reqSession || '(空)'));
    return api('GET', url).then(function (list) {
      log('log', 'history', 'API 返回:', (list || []).length, '条消息');
      // A6：陈旧响应守卫（同会话也可能乱序：先发出的少消息请求后返回会回退 DOM）
      if (gen !== S._histGen) {
        log('log', 'history', '陈旧响应丢弃: gen=' + gen + ' 当前=' + S._histGen);
        return;
      }
      // 防止跨会话陈旧响应：请求发出后若已切换到其它会话，丢弃本次渲染
      if (S.sessionId !== reqSession) {
        log('log', 'history', '跨会话响应丢弃: 请求=' + reqSession + ' 当前=' + S.sessionId);
        return;
      }
      renderHistory(list || []);
      // 全局防御：history 里同一 session 的多个轨迹块若各自带 running 节点，只保留最后一个呼吸，
      // 避免 attachTraceRows 把旧轮次/溢出轮次的残留 running 节点分到其它消息里时同时高亮。
      dedupeRunningTraceHighlights();
      // 恢复本地提交消息（若 history 来自 DB 但新消息尚未落库，会出现短暂缺失）
      maybeRestorePendingSubmit();
      // 记录本次是否返回了非空数据（供安全网判断"空白是正常还是异常"）
      S._historyHadData = (list || []).length > 0;
      // 安全网：如果 API 返回了数据但 DOM 仍为空，说明 renderMessage 可能静默失败
      var body = $('#chatBody');
      if ((list || []).length > 0 && body.children.length === 0) {
        log('warn', 'history', 'API 返回', list.length, '条但 renderHistory 产出 0 个 DOM 节点 — 重渲染一次');
        body.innerHTML = '';
        renderHistory(list || []);
      }
    }).catch(function (e) {
      log('err', 'history', 'loadHistory 失败:', e && e.message);
    });
  }

  /**
   * 安全网：判断「服务端下发的历史数组」是否完整覆盖了当前 DOM 中已有的用户消息。
   * 若 DOM 中某条已渲染的用户消息在 history 里找不到对应项，说明该 history 不完整
   * （典型：DONE 帧的 history 被按错误/过期的 sessionId 取数，或流式过程中被截断），
   * 此时若直接 renderHistory 会 innerHTML='' 把更早的会话消息整批清掉——而 DB 里其实还在
   * （点 worker 刷新可恢复）。本函数用于阻止这类「丢消息」重渲染。
   * 仅比对「用户消息」：助手/工具消息是从用户消息推导出来的，只要用户消息全在，重渲染即安全。
   */
  function historyCoversDom(hist) {
    var domUsers = document.querySelectorAll('#chatBody > .tmsg.user .bubble');
    var histUsers = [];
    (hist || []).forEach(function (m) {
      if (m && (m.role === 'user')) histUsers.push(normalizeContent(m.content || ''));
    });
    for (var i = 0; i < domUsers.length; i++) {
      var dt = normalizeContent(domUsers[i].textContent || '');
      if (!dt) continue; // 纯图片/附件（无文本）用户消息不参与保护，避免误拦正常重渲染
      var found = false;
      for (var j = 0; j < histUsers.length; j++) {
        // 双向子串匹配：容忍历史版本被归一化/截断，取较短串在较长串中查找
        var shorter = dt.length <= histUsers[j].length ? dt : histUsers[j];
        var longer = dt.length <= histUsers[j].length ? histUsers[j] : dt;
        if (longer.indexOf(shorter) >= 0) { found = true; break; }
      }
      if (!found) return false;
    }
    return true;
  }

  /** loadHistory 的统一安全调用（P1-2）：失败只进诊断缓冲，绝不污染控制台。
   *  ctx 仅用于标记调用点（net / render），便于按域过滤。
   *  收敛了原先 5 处重复的 loadHistory().catch(e => console.error(...)) 模式。 */
  function safeLoadHistory(ctx) {
    return loadHistory().catch(function (e) {
      log('err', ctx || 'history', 'loadHistory 失败:', e && e.message);
    });
  }

  // 全局去重呼吸节点：renderHistory 重建完所有消息后，只保留 DOM 顺序最后一个 running 节点的高亮。
  // 双保险作用：(1) 后端/录制器把旧节点置为 done 因故未生效时；(2) attachTraceRows 把旧轮次/溢出
  // 轮次的残留 running 节点分到不同 assistant 消息时，避免多个消息里同时出现呼吸节点。
  function dedupeRunningTraceHighlights() {
    var nodes = document.querySelectorAll('#chatBody .trace-node-name.rf-trace-running');
    if (!nodes || nodes.length <= 1) return;
    for (var i = 0; i < nodes.length - 1; i++) {
      nodes[i].classList.remove('rf-trace-running');
    }
  }

  function renderHistory(list) {
    var body = $('#chatBody');
    _renderedReviewerTasks = {};  // 历史重建：评审反馈去重状态一并重置（历史里已含这些消息）
    _renderedReviewerContent = {}; // 同源+同内容去重表同样随历史重建清空
    _msgDomIdx = 0;  // 历史重建：重置索引，确保 data-mid 从 1 递增
    // 实时芯片随 DOM 一起作废（重建后由 stampTurnSteps 出静态芯片；下一轮 newLive 再挂新的）
    liveStepsEl = null;
    // 每轮最后一条助手消息盖上本轮的 todo 清单，芯片才有归属；无清单的轮次不盖（也就不显示）
    stampTurnSteps(list);
    // 离屏构建所有消息节点后一次性替换，避免 innerHTML='' + 逐条 appendChild 导致的闪烁
    var fragment = document.createDocumentFragment();
    // 刷新渲染口径：同任务内的中间轮消息（assistant 工具调用 / tool 结果）已收进执行轨迹节点，
    // 后端打 bundled 标记，这里跳过，避免非正文内容既挂节点下、又作为独立气泡重复出现。
    (list || []).forEach(function (m) {
      if (m.bundled) return;
      // 刷新渲染按轮对齐实时：带 traceRows 且 round>1 的 assistant 前插入「第 N / M 轮」分隔，
      // 与运行期 roundSep 同构（实时在下一轮 node_run 前下发）。round=0（历史数据）不插入，保持原单块。
      if (m.role === 'assistant' && m.traceRows && m.round && m.round > 1) {
        fragment.appendChild(buildRoundSep(m.round, m.roundTotal));
      }
      fragment.appendChild(renderMessage(m));
    });
    body.innerHTML = '';
    body.appendChild(fragment);
    log('log', 'render', 'renderHistory: 渲染', (list || []).length, '条消息, DOM子节点数:', body.children.length);
    // 全局去重呼吸节点：只保留最后一个 running 节点高亮，防止分块渲染后多个旧节点同时呼吸。
    dedupeRunningTraceHighlights();
    ChatScroll.scroll(true);  // 历史加载强制到底
    // 恢复本地提交消息（若 history 来自 DB 但新消息尚未落库，会出现短暂缺失）
    maybeRestorePendingSubmit();
    // 聊天区刚被整块重建：上一条 live 助手消息（连同挂在它里面的实时轨迹）已脱离文档。
    // 若此时仍有 run 在飞，必须显式作废，否则两处连锁哑故障：
    //   ① S.live 仍指向孤儿节点 —— 后续 delta 全写进看不见的地方，流式输出整段消失；
    //   ② Trace 因 liveReady() 为假改走 pending 缓冲，而下一次 round 帧的 finish() 会把
    //      这批缓冲按「上一轮已结束」清空 —— 本轮轨迹永久丢失，只有刷新才恢复
    //      （刷新走 traceRows→buildFromRows 只读重建，与 live 挂载无关）。
    // invalidateLive 与 finish 的区别就是**保留**缓冲；缓冲非空时立即重挂，让轨迹当场回来。
    if (S.busy && window.Trace && Trace.invalidateLive) {
      Trace.invalidateLive();
      S.live = null;
      S._liveMountLost = true;
      if (Trace.hasPending && Trace.hasPending()) openRoundMessage();
    }
  }
  // e2e 测试 seam：verify_trace.js 用它在真实浏览器里断言「刷新按轮渲染」与实时对齐。
  // 仅暴露只读的 renderHistory 引用，无副作用；非临时钩子，保留以保证该回归可测。
  window.__renderHistoryForTest = renderHistory;

  /** 在 reset→history 周期后检查：本地提交的用户消息是否被服务端 history 遗漏，若是则补回。 */
  function maybeRestorePendingSubmit() {
    if (!S._pendingSubmit) return;
    // 仅当暂存消息属于当前会话时才恢复；切到其它会话（含新建空会话）时丢弃，
    // 否则会把上一会话刚发送的消息泄漏进新会话的聊天体（表现为新建会话后残留上一条消息）。
    if (S._pendingSubmit.sessionId && S._pendingSubmit.sessionId !== S.sessionId) {
      S._pendingSubmit = null;
      return;
    }
    var body = $('#chatBody');
    var pendingText = (S._pendingSubmit.content || '').trim();
    if (!pendingText) { S._pendingSubmit = null; return; }
    // 检查当前 DOM 中是否已有用户气泡（history 可能已包含）。
    // 双向子串匹配：历史版本可能被归一化/截断，取较短串在较长串中查找。
    var bubbles = body.querySelectorAll('.tmsg.user .bubble');
    for (var i = 0; i < bubbles.length; i++) {
      var bt = (bubbles[i].textContent || '').trim();
      var shorter = pendingText.length <= bt.length ? pendingText : bt;
      var longer = pendingText.length <= bt.length ? bt : pendingText;
      if (longer.indexOf(shorter) >= 0 || shorter.length > 20 && longer.indexOf(shorter.slice(0, 20)) >= 0) {
        S._pendingSubmit = null;  // 已在 history 中，无需恢复
        return;
      }
    }
    // 未找到 — 用暂存数据重新渲染。锚点保留：服务端落库这条之前，重建后仍能补回；
    // 落库后上面那段 `.tmsg.user` 扫描命中即自动作废，所以一轮重建只会长出一个气泡。
    var ps = S._pendingSubmit;
    S._pendingSubmit = null;
    // 必须走 renderUserBubble：它把 role 写死成 'user'。暂存对象本身不带 role，直接喂给
    // renderUserMessageLocal → renderMessage 会命中 `m.role || 'assistant'` 默认值，
    // 于是「我刚发的那句话」被画成助手气泡（且因为回写的暂存不带 role，每重建一次就多一条）。
    // isLocal=true 保留暂存锚点：服务端还没落库这条消息时，后续任意次重建都能补回来。
    renderUserBubble(ps, true);
  }

  function renderMessage(m) {
    var role = m.role || 'assistant';
    if (role === 'tool') {
      return toolCardFromMessage(m);
    }
    // 评审员反馈消息（source=reviewer）：与「我发的」在视觉上必须一眼可分辨，
    // 且绝不能看起来像「我发的那句话被改掉了」（需求 8.2 / 8.6）。
    var isReviewerMsg = (role === 'user' && m.source === 'reviewer');
    var wrap = el('div', 'tmsg ' + role + (isReviewerMsg ? ' reviewer-msg' : ''));
    // 用户消息分配唯一 DOM 索引（供 editUserMessage 精确定位）；评审员反馈不可编辑，不分配
    var mid = 0;
    if (role === 'user' && !isReviewerMsg) { mid = ++_msgDomIdx; wrap.setAttribute('data-mid', mid); }
    // 用户气泡按任务幂等去重：history 重建（m.taskId 来自 messages.task_id）与 SSE user_msg 帧（m.taskId 来自 tasks.id）
    // 共用同一 taskId，前端据此去重，覆盖纯文本 / 图片 / 附件等所有内容形态（区别于脆弱的 textContent 子串匹配）。
    if (role === 'user' && !isReviewerMsg && m.taskId) { wrap.setAttribute('data-task-id', m.taskId); }
    // 发送方头像：助手/系统显示在左侧（头像+名称），用户显示在右侧（仅头像，用强调色区分）
    var name = isReviewerMsg ? ('评审员 ' + (m.sourceName || '评审委员会')) : roleLabel(role);
    var who = el('div', 'who');
    // 头像：首字母圆角方块；用户用强调色，评审员用琥珀色，助手/其它保持绿色
    var avatarClass = 'who-avatar wx-avatar wx-avatar-sm' +
      (isReviewerMsg ? ' reviewer-avatar' : (role === 'user' ? ' user-avatar' : ''));
    var avatar = el('span', avatarClass, name.charAt(0).toUpperCase());
    if (isReviewerMsg) {
      who.appendChild(avatar);
      who.appendChild(el('span', 'msg-src-tag', '评审反馈'));
      who.appendChild(document.createTextNode(' ' + name));
    } else if (role === 'user') {
      who.appendChild(avatar);
    } else {
      who.appendChild(avatar);
      who.appendChild(document.createTextNode(' ' + name));
    }
    wrap.appendChild(who);
    // 历史回看：本轮执行轨迹渲染为只读折叠块，置于回复内容之前，与运行期实时轨迹同构。
    // 优先用 chat_events 持久化轨迹行（traceRows：含节点名 name / 执行 guid / 状态 / 输出 parentId 关联）；
    // 回退到旧 messages.trace JSON（历史数据兼容）。二者结构不同，但都重建为「节点行 + 节点下挂输出」。
    var traceHasReasoning = false; // 轨迹行（chat_events）是否已承载本轮推理（避免正文重复渲染）
    if (role === 'assistant' && window.Trace) {
      var tb = null;
      if (m.traceRows && window.Trace.buildFromRows) {
        tb = window.Trace.buildFromRows(m.traceRows);
        for (var ti = 0; ti < m.traceRows.length; ti++) {
          if (m.traceRows[ti] && m.traceRows[ti].reasoning) { traceHasReasoning = true; break; }
        }
      } else if (m.trace && window.Trace.buildReadonly) {
        tb = window.Trace.buildReadonly(m.trace);
      }
      if (tb) wrap.appendChild(tb);
    }
    if (role === 'user' && m.kind === 'submit') {
      // submit 标签挂到气泡内 meta 行
    }
    // 本轮执行轨迹已承载工具调用 / 工具结果（挂在节点名下），正文不再重复渲染工具占位与工具卡片
    var hasTrace = !!(m.traceRows || m.trace);
    // 每一轮（含中间轮）的助手气泡保留该轮自身的最终答复文本——这与运行期实时轨迹对齐：
    // 实时渲染中每一轮也会在其气泡里显示本轮回复，刷新只是把同样的「气泡 + 节点下产出」重建出来，
    // 不重复进气泡的仅是工具占位 / 工具卡片（已在节点下），而非本轮的对话回复本身。
    var body0 = normalizeContent(m.content) || ((m.tool_calls && m.tool_calls.length && !hasTrace) ? '（请求调用工具）' : '');
    // 推理过程：折叠行显示（默认纯文本，点击展开）。若本轮执行轨迹行已带 reasoning（chat_events 持久化，
    // 已挂在「模型思考」节点名下），则不再于正文重复渲染一行 —— 推理只出现在节点里。
    if (m.reasoning_content && !traceHasReasoning) {
      var rtext = m.reasoning_content;
      var rpreview = rtext.length > 120 ? rtext.slice(0, 117) + '...' : rtext;
      rpreview = rpreview.replace(/\s+/g, ' ').trim();
      var rcard = el('div', 'toolcard reasoning-card');
      var rth = el('div', 'th');
      rth.appendChild(el('span', 'tname', '推理'));
      rcard.appendChild(rth);
      var rbody = el('div', 'rtext');
      rbody.textContent = rtext;
      rcard.appendChild(rbody);
      wrap.appendChild(buildCollapsibleInline('推理 ' + rpreview, rcard, 'reasoning'));
    }
    if (body0) {
      var bubble = el('div', 'bubble');
      // 用户消息：图片渲染在气泡内部文字上方
      if (role === 'user' && m.images && m.images.length) {
        var gal = el('div', 'msg-imgs');
        m.images.forEach(function (im) {
          var a = el('img', 'msg-img');
          a.src = im.url; a.alt = im.name || '';
          a.addEventListener('click', function () { window.open(im.url, '_blank'); });
          gal.appendChild(a);
        });
        bubble.appendChild(gal);
      }
      // 用户消息：非图片文件附件（HTML、文本等）渲染为文件 chip
      if (role === 'user' && m.attachments && m.attachments.length) {
        var fileChips = el('div', 'msg-file-chips');
        m.attachments.forEach(function (att) {
          if (att.kind === 'image') return; // 图片已在上方渲染
          var chip = el('span', 'msg-file-chip');
          chip.title = att.name || '';
          // 文件图标 SVG
          var ico = el('span', 'msg-file-ico');
          ico.innerHTML = '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>';
          chip.appendChild(ico);
          // 文件名（可点击打开）
          var nameEl = el('span', 'msg-file-name', att.name || '文件');
          if (att.url) {
            var link = el('a', '');
            link.href = att.url; link.target = '_blank'; link.appendChild(nameEl);
            chip.appendChild(link);
          } else {
            chip.appendChild(nameEl);
          }
          fileChips.appendChild(chip);
        });
        if (fileChips.children.length > 0) bubble.appendChild(fileChips);
      }
      if (role === 'user' && !isReviewerMsg) {
        // 用户自己发的消息：原样显示「我发的数据」——不过 md() 渲染。
        // 否则 # 标题 / *强调* / `代码` 等会被 markdown 解析器改写成样式，用户会误以为
        // 内容被改、不是自己发的原文（需求：「应该渲染成我发的数据」）。
        // createTextNode 天然防 XSS；多行文本由 .bubble 的 white-space:pre-wrap 保留换行。
        bubble.style.whiteSpace = 'pre-wrap';
        bubble.appendChild(document.createTextNode(body0));
      } else {
        bubble.innerHTML += md(body0);
      }
      // 用户消息：气泡下方右侧显示时间戳 + 复制/编辑图标
      if (role === 'user') {
        var meta = el('div', 'msg-meta');
        if (m.createdAt) {
          var ts = el('span', 'msg-time', fmtShortTime(m.createdAt));
          meta.appendChild(ts);
        }
        var copyBtn = el('span', 'msg-action');
        copyBtn.innerHTML = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>';
        copyBtn.title = '复制';
        copyBtn.style.position = 'relative';
        copyBtn.addEventListener('click', function () {
          // 含图片时同时复制 text/plain + image/png，粘贴可还原
          copyMessageWithImages(body0, m.images || [], copyBtn);
        });
        meta.appendChild(copyBtn);
        // 评审员反馈不给「编辑」入口：它不是用户敲的，改它会把评审意见伪造成用户新需求。
        if (!isReviewerMsg) {
          var editBtn = el('span', 'msg-action');
          editBtn.innerHTML = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.828 2.828 0 114 4L7.5 20.5 2 22l1.5-5.5L17 3z"/></svg>';
          editBtn.title = '编辑';
          editBtn.addEventListener('click', function () { editUserMessage(mid, body0, (m.images || []).slice(), (m.attachments || []).slice()); });
          meta.appendChild(editBtn);
        }
      }
      wrap.appendChild(bubble);
      // notice 消息：若 content 包含换行（首行=摘要，后续行=detail），渲染为紧凑行内可展开（tool-inline-row 风格）
      if (role === 'notice' && body0 && body0.indexOf('\n') >= 0) {
        var lines = body0.split('\n');
        var summary = lines[0];
        var detailText = lines.slice(1).join('\n').trim();
        var detailPanel = el('div', 'tool-panel notice-panel');
        detailPanel.appendChild(el('pre', 'notice-detail', esc(detailText)));
        var inlineNotice = buildCollapsibleInline(summary, detailPanel, 'notice');
        // 替换默认图标为警告图标
        var nIconEl = inlineNotice.querySelector('.tool-icon');
        if (nIconEl) nIconEl.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>';
        bubble.textContent = '';
        bubble.appendChild(inlineNotice);
      }
      if (role === 'user' && meta) {
        wrap.appendChild(meta);
      }
    }
    if (m.tool_calls && m.tool_calls.length && !hasTrace) {
      appendToolCallCards(wrap, m.tool_calls);
    }
    // 助手气泡尾部：本轮步骤进度芯片（由 stampTurnSteps 盖在整轮最后一条助手消息上）
    // 与工作区改动芯片（files_json 只挂在产生答复的那条上）。都没有就不建行。
    if (role === 'assistant') {
      var foot = buildTurnFoot(m);
      if (foot) wrap.appendChild(foot);
    }
    return wrap;
  }

  /** 统计 todo_write 参数里的任务项数（解析失败返回 0）。 */
  function countTodos(argsStr) {
    try {
      var o = JSON.parse(argsStr);
      if (o && Array.isArray(o.todos)) return o.todos.length;
      if (o && Array.isArray(o.arguments) && o.arguments[0] && Array.isArray(o.arguments[0].todos)) {
        return o.arguments[0].todos.length;
      }
    } catch (e) {}
    return 0;
  }

  // ============================================================ 轮次脚部芯片
  //
  // 两个芯片的口径都刻意与后端同源，绝不各算一套：
  //   · 「步骤 i / n」取模型自报的 todo 清单 —— 最后一次 todo_write 即全量状态
  //     （todo_write 语义是整表提交，与 buildmessage/todo_ledger.go 同一条判据）；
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

  /** stepStats 算芯片文案里的完成数：completed 计入，收尾态把 in_progress 一并算作已完成。 */
  function stepStats(todos, isFinal) {
    var list = todos || [];
    var done = 0;
    list.forEach(function (t) {
      var s = t && t.status;
      if (s === 'completed' || (isFinal && s === 'in_progress')) done++;
    });
    return { done: done, total: list.length };
  }

  /** stampTurnSteps 给每一轮（以用户消息切分）最后一条可见助手消息盖上 _steps，供脚部芯片渲染。 */
  function stampTurnSteps(list) {
    var msgs = [];
    var close = function () {
      if (!msgs.length) return;
      var todos = lastTurnTodos(msgs);
      if (todos) msgs[msgs.length - 1]._steps = todos;
      msgs = [];
    };
    (list || []).forEach(function (m) {
      if (!m || m.bundled) return;
      if (m.role === 'user') { close(); return; }
      if (m.role === 'assistant') msgs.push(m);
    });
    close();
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
    var s = (t && t.status) || 'pending';
    if (isFinal && s === 'in_progress') s = 'completed';
    var row = el('div', 'pop-row');
    if (s === 'completed') row.appendChild(el('span', 'chip-mark mk-done', '✓'));
    else if (s === 'in_progress') row.appendChild(el('span', 'chip-mark mk-run'));
    else row.appendChild(el('span', 'chip-mark mk-wait', '○'));
    // 标题缺失时退到进行中文案，再退到占位符：宁可显示得糙，也不让一行凭空消失
    row.appendChild(el('span', 'pop-text', (t && (t.title || t.activeForm)) || '（无标题）'));
    return row;
  }

  /** buildStepsChip 步骤芯片：标签给 done/total，点开是整张清单。 */
  function buildStepsChip(todos, isFinal) {
    var st = stepStats(todos, isFinal);
    var rows = (todos || []).map(function (t) { return stepPopRow(t, isFinal); });
    return buildChip('步骤 ' + st.done + ' / ' + st.total, null, rows);
  }

  /** filePopRow 一个文件的明细行：改动类型字母 + 路径 + 净增删行数。二进制没有行数可算，只标 B。 */
  function filePopRow(f) {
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
    return row;
  }

  /** buildFilesChip 本轮工作区净改动芯片：摘要给「N 个文件已修改 +A −M」，点开逐文件列明细。 */
  function buildFilesChip(files) {
    var adds = 0, dels = 0, rows = [];
    files.forEach(function (f) {
      if (f.binary) return;   // 二进制不进汇总：行数本来就是假的
      adds += Number(f.additions) || 0;
      dels += Number(f.deletions) || 0;
      rows.push(filePopRow(f));
    });
    files.forEach(function (f) { if (f.binary) rows.push(filePopRow(f)); });
    var sum = el('span', 'tc-sum');
    sum.appendChild(el('span', 'tc-plus', '+' + adds));
    sum.appendChild(el('span', 'tc-minus', '-' + dels));
    return buildChip(files.length + ' 个文件已修改', sum, rows);
  }

  /** buildTurnFoot 助手气泡下方的芯片行；两个芯片都没有时返回 null，不占位。 */
  function buildTurnFoot(m) {
    var foot = null;
    var add = function (node) {
      if (!foot) foot = el('div', 'msg-foot');
      foot.appendChild(node);
    };
    if (m._steps && m._steps.length) add(buildStepsChip(m._steps, true));
    if (m.files && m.files.length) add(buildFilesChip(m.files));
    return foot;
  }

  // 实时步骤芯片：本轮只有一个，挂在当前助手气泡里。newLive 每建一个新气泡就把它搬过去
  // （appendChild 天然移动），所以「跟手」而不会每轮复制出一个。
  var liveStepsEl = null;
  var liveStepsTodos = null;

  /** mountLiveSteps 把实时芯片放进 wrap（已存在则整体搬过去）；本轮还没报过清单就什么都不做。 */
  function mountLiveSteps(wrap) {
    if (!liveStepsTodos || !liveStepsTodos.length) return;
    if (!liveStepsEl) liveStepsEl = buildStepsChip(liveStepsTodos, false);
    if (!wrap) return;
    var prev = liveStepsEl.parentNode;
    var foot = el('div', 'msg-foot');
    foot.appendChild(liveStepsEl);
    wrap.appendChild(foot);
    // 上一块芯片所在气泡被搬空后留下的空行会白占一行高度，一并收掉
    if (prev && prev !== foot && !prev.firstChild) prev.remove();
  }

  /** refreshLiveSteps todo_write 帧到达：更新本轮清单并重画芯片。 */
  function refreshLiveSteps(todos) {
    if (!todos || !todos.length) return;   // 解析不出清单就不动芯片：宁缺不假
    liveStepsTodos = todos;
    if (liveStepsEl && liveStepsEl.isConnected) {
      var fresh = buildStepsChip(todos, false);
      liveStepsEl.parentNode.replaceChild(fresh, liveStepsEl);
      liveStepsEl = fresh;
      return;
    }
    mountLiveSteps(S.live ? S.live.wrap : null);
  }

  /** sealLiveSteps 轮次收尾：芯片还留在 DOM 里（history 没覆盖 DOM、跳过整帧重渲染那条路）时
   *  按「已结束」重画一次，让残留的进行中立刻停止转圈。 */
  function sealLiveSteps() {
    if (!liveStepsEl || !liveStepsEl.isConnected) return;
    var fresh = buildStepsChip(liveStepsTodos, true);
    liveStepsEl.parentNode.replaceChild(fresh, liveStepsEl);
    liveStepsEl = fresh;
  }

  // e2e 测试 seam：芯片口径的三个纯函数（不碰 DOM）+ 文件行渲染器（往 detached 节点里画，不进聊天区）。
  // filePopRow 之所以要单独能调：二进制文件那一行在真实套件里造不出来（要让 git 判成二进制
  // 得往工作区塞一个 PE 文件），但「B 标记 + 不显示行数」这条口径不能没人看管。
  window.__chipFnsForTest = {
    todosFromToolArgs: todosFromToolArgs,
    lastTurnTodos: lastTurnTodos,
    stepStats: stepStats,
    filePopRow: filePopRow
  };

  /**
   * todo_write 是「任务清单」工具：完整清单已在左侧「AI自主规划列表」dock 面板持久展示，
   * 不应再把整张 todos JSON 当成模型回复刷进聊天区（否则看起来像「模型把我的规划内容当回复吐出来了」）。
   * 聊天区只给一行极简提示，点击展开也只说明去 dock 看，避免污染对话流。
   */
  function appendTodoWriteCard(wrap, argsStr) {
    var n = countTodos(argsStr);
    var card = el('div', 'toolcard');
    var th = el('div', 'th');
    th.appendChild(el('span', 'tname', 'todo_write'));
    card.appendChild(th);
    card.appendChild(el('div', 'ttext', '已规划 ' + n + ' 项任务 · 完整清单见左侧「AI自主规划列表」'));
    wrap.appendChild(buildCollapsibleInline('📋 已规划 ' + n + ' 项任务', card, 'todo_write'));
  }

  /** 为本轮请求的工具调用渲染折叠行（默认纯文本，点击展开卡片）。 */
  function appendToolCallCards(wrap, toolCalls) {
    toolCalls.forEach(function (tc) {
      var fn = tc['function'] || {};
      var name = fn.name || tc.name || 'tool';
      var argsStr = fn.arguments || '';
      // todo_write 走极简渲染（见 appendTodoWriteCard），不把完整 todos JSON 刷进聊天区
      if (name === 'todo_write') { appendTodoWriteCard(wrap, argsStr); return; }
      // 生成摘要文本
      var summary = buildToolSummary(name, argsStr);
      var fullCard = buildToolCard(name, argsStr, null, '调用');
      wrap.appendChild(buildCollapsibleInline(summary, fullCard, name));
    });
  }

  /** 从 tool 结果消息生成折叠行（默认纯文本，点击展开卡片）。 */
  function toolCardFromMessage(m) {
    var name = m.name || 'tool';
    var raw = m.content || '';
    var status = '成功';
    var statusClass = 'ok';
    // 尝试判断失败
    if (raw && (raw.toLowerCase().includes('error') || raw.toLowerCase().includes('fail') || raw.toLowerCase().includes('异常'))) {
      status = '失败'; statusClass = 'fail';
    }
    var summary = buildToolSummary(name, raw);
    var fullCard = buildToolCard(name, raw, status, '结果', statusClass);
    return buildCollapsibleInline(summary, fullCard, name);
  }

  /** 生成工具调用的单行摘要文本。 */
  function buildToolSummary(name, content) {
    var text = content || '';
    // 截取前 120 字符作为摘要
    var preview = text.length > 120 ? text.slice(0, 117) + '...' : text;
    // 换行替换为空格
    preview = preview.replace(/\s+/g, ' ').trim();
    var label = name === 'Bash' || name === 'bash' || name === 'shell' ? '已运行' : (name + '');
    return label + ' ' + preview;
  }

  /** 构建完整的工具卡片 DOM（展开态）。 */
  function buildToolCard(name, content, status, stateLabel, statusClass) {
    statusClass = statusClass || (status ? 'ok' : '');
    var card = el('div', 'toolcard' + (statusClass ? ' ' + statusClass : ''));
    var th = el('div', 'th');
    th.appendChild(el('span', 'tname', name));
    if (stateLabel) th.appendChild(el('span', 'tstate', stateLabel));
    if (status) {
      var st = el('span', 'tstatus', status);
      st.style.marginLeft = 'auto';
      st.style.color = statusClass === 'fail' ? '#F0A8A5' : '#8FCB7A';
      th.appendChild(st);
    }
    card.appendChild(th);
    // 内容区
    var json = tryParseJson(content);
    var body;
    if (json !== null) {
      body = el('pre', 'tjson');
      body.textContent = JSON.stringify(json, null, 2);
    } else {
      body = pre(null, content);
    }
    card.appendChild(body);
    return card;
  }

  /** 构建折叠行组件：极简模式 —— 左侧箭头与「执行工具」轨迹行头同款（折叠朝右 ▶ / 展开旋转 90° 朝下 ▼），
   *  默认收起只显示摘要行，点击切换展开/收起；复制按钮 hover 显示。 */
  function buildCollapsibleInline(summaryText, fullCardEl, typeName) {
    var wrapper = el('div', 'tool-inline');
    // 摘要行
    var row = el('div', 'tool-inline-row');
    // 展开箭头：置于行首（与轨迹行头 .trace-caret 同款样式与旋转行为）
    var expander = el('button', 'tool-expand');
    expander.innerHTML = CARET_SVG;
    expander.title = '展开';
    var icon = el('span', 'tool-icon');
    icon.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="2"/><path d="M9 12h6"/></svg>';
    var label = el('span', 'tool-label', summaryText);
    // 复制按钮：复制完整内容（摘要 + 展开后的详细文本/JSON）
    var copyBtn = el('button', 'tool-copy');
    copyBtn.innerHTML = '<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>';
    copyBtn.title = '复制';
    copyBtn.addEventListener('click', function (e) {
      e.stopPropagation();
      var detailText = fullCardEl && fullCardEl.textContent ? fullCardEl.textContent : '';
      var fullText = detailText ? (summaryText + '\n\n' + detailText) : summaryText;
      copyTextWithHint(fullText, copyBtn);
    });
    row.appendChild(expander);
    row.appendChild(icon);
    row.appendChild(label);
    row.appendChild(copyBtn);
    // 展开内容
    var panel = el('div', 'tool-panel');
    panel.style.display = 'none';
    panel.appendChild(fullCardEl);
    wrapper.appendChild(row);
    wrapper.appendChild(panel);
    // 点击切换
    row.addEventListener('click', function (e) {
      e.stopPropagation();
      var visible = panel.style.display !== 'none';
      panel.style.display = visible ? 'none' : '';
      wrapper.classList.toggle('expanded', !visible);
      expander.title = visible ? '展开' : '收起';
      expander.style.transform = visible ? '' : 'rotate(90deg)';
    });
    return wrapper;
  }

  /** 复制文本到剪贴板（含 execCommand 降级），并在按钮上方显示气泡提示。 */
  function copyTextWithHint(text, btn) {
    var ok = function () { showCopyTip(btn, '已复制'); };
    var fail = function () { showCopyTip(btn, '复制失败'); };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(ok, function () {
        // 降级路径
        if (legacyCopy(text)) ok(); else fail();
      });
      return;
    }
    if (legacyCopy(text)) ok(); else fail();
  }

  /** 在按钮上方显示一个临时气泡提示（复制 tips），1.2s 后自动消失。 */
  function showCopyTip(btn, text) {
    if (!btn) return;
    var old = btn.querySelector('.copy-tip');
    if (old) old.parentNode.removeChild(old);
    var tip = el('span', 'copy-tip', text);
    btn.appendChild(tip);
    if (btn._tipTimer) clearTimeout(btn._tipTimer);
    btn._tipTimer = setTimeout(function () {
      if (tip.parentNode) tip.parentNode.removeChild(tip);
    }, 1200);
  }

  function legacyCopy(text) {
    try {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.top = '-1000px';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      var ok = document.execCommand('copy');
      document.body.removeChild(ta);
      return !!ok;
    } catch (e) { return false; }
  }

  /** 安全解析 JSON，失败返回 null。 */
  function tryParseJson(s) {
    if (typeof s !== 'string') return null;
    s = s.trim();
    if (!s || (s[0] !== '{' && s[0] !== '[')) return null;
    try { return JSON.parse(s); } catch (e) { return null; }
  }

  function pre(cls, text) {
    var p = el('pre', cls);
    p.textContent = String(text === undefined || text === null ? '' : text);
    return p;
  }

  function roleLabel(role) {
    if (role === 'user') return '我';
    if (role === 'assistant') return assistantName();
    if (role === 'notice') return '系统提示';
    if (role === 'error') return '错误';
    if (role === 'system') return 'system';
    return role;
  }

  /** 助手消息的发送者名：优先用当前 worker 名称，未选中时回退「AI」。 */
  function assistantName() {
    if (S.worker && (S.worker.name || S.worker.id)) return S.worker.name || S.worker.id;
    return 'AI';
  }

  // ---- Mermaid：优先用 vendor/mermaid.min.js（真 dagre 分层 + Brandes-Köpf 坐标），
  // 失败回落到下面的内置手写布局。
  //
  // 为什么要两条轨：md() 是同步返回 HTML 字符串的，而 mermaid.render 是异步的，所以
  // 先就地塞入手写 SVG 占位（保证「图一定在、且立刻可见」），再由 MutationObserver 把
  // .md-mermaid[data-mm] 异步替换成 mermaid 的产物。这样 3.5MB 的库只在页面真的出现
  // mermaid 代码块时才注入、且只注入一次；离线/加载失败/图语法超纲时占位图仍在，
  // 不会塌成空白。流式渲染每来一帧就重建一次 DOM，所以升级排程带一个静默期（MM_QUIET_MS），
  // 并跳过已被下一帧顶替掉的节点：一段流中的 mermaid 只按最终源码排版一次。
  // id 用单调递增序号而不是数组下标：MM_BY_ID 会淘汰最旧的条目，下标一旦平移，
  // DOM 里残留的 data-mm 就会指向别的图（把 A 图画在 B 块上）。
  var MM_IDX = Object.create(null), MM_BY_ID = Object.create(null), MM_SVG = Object.create(null);
  var MM_FAIL = Object.create(null), MM_WAIT = Object.create(null);
  var MM_NEXT = 0, MM_OLDEST = 1, MM_SEQ = 0, MM_LIB = null, MM_DEAD = false;
  var MM_TIMER = null;
  var MM_QUIET_MS = 400, MM_MAX_SRC = 400;

  // 三个映射都以模型输出的源码字符串为键，必须用无原型对象：否则源码恰好是
  // 'toString' / 'constructor' 时会命中原型上的函数，下游 +idx 变 NaN，图就悄悄不升级。
  function mmRemember(src) {
    var id = MM_IDX[src];
    if (id !== undefined) return id;
    id = ++MM_NEXT;
    MM_IDX[src] = id; MM_BY_ID[id] = src;
    if (MM_NEXT - MM_OLDEST >= MM_MAX_SRC) mmForget();
    return id;
  }

  // 流式渲染每来一帧都会登记一条「更长一截」的新源码，几百 token 就是几百条字符串。
  // 不封顶的话一个会话翻几页长回答就能攒下几十 MB 的死源码，所以只保留最新一半。
  function mmForget() {
    var cut = MM_NEXT - (MM_MAX_SRC >> 1);
    for (var id = MM_OLDEST; id < cut; id++) {
      var s = MM_BY_ID[id];
      if (s === undefined) continue;
      delete MM_BY_ID[id]; delete MM_IDX[s]; delete MM_SVG[s]; delete MM_FAIL[s]; delete MM_WAIT[id];
    }
    MM_OLDEST = cut;
  }

  function mmLoadLib() {
    if (MM_LIB) return MM_LIB;
    MM_LIB = new Promise(function (resolve, reject) {
      var s = document.createElement('script');
      s.src = 'vendor/mermaid.min.js?v=20260921v1';
      s.onload = function () {
        try {
          // securityLevel 用默认的 strict：气泡里的 mermaid 源码来自模型输出，
          // loose 会让 htmlLabels 走 innerHTML，等于给提示注入开了一条 XSS 通道。
          window.mermaid.initialize({
            startOnLoad: false,
            theme: 'base',
            flowchart: { nodeSpacing: 50, rankSpacing: 50, padding: 8, useMaxWidth: true },
            themeVariables: { fontFamily: 'inherit' }
          });
          resolve();
        } catch (e) { reject(e); }
      };
      s.onerror = function () { reject(new Error('mermaid.min.js 加载失败')); };
      document.head.appendChild(s);
    });
    MM_LIB.catch(function () { MM_DEAD = true; });
    return MM_LIB;
  }

  function mmApply(el, src, svg) {
    MM_SVG[src] = svg;
    if (!el.isConnected) return; // 流式重建后原节点已脱离文档，只留缓存
    el.innerHTML = svg;
    el.setAttribute('data-mm-done', '1');
  }

  function mmRender(el, src) {
    mmLoadLib().then(function () {
      if (MM_SVG[src]) { mmApply(el, src, MM_SVG[src]); return; }
      var id = 'mm-svg-' + (++MM_SEQ);
      return window.mermaid.render(id, src).then(function (r) { mmApply(el, src, r.svg); });
    }).catch(function (e) {
      MM_FAIL[src] = true; // 单张图失败只标记这张，保留它的占位布局
      if (window.console) console.warn('mermaid 渲染失败，保留内置布局：', (e && e.message) || e);
    });
  }

  // 每来一帧就重新排程，等源码「安静」MM_QUIET_MS 再渲染：dagre 一次几十毫秒，
  // 若按帧渲染，一段流式 mermaid 会把中间那几十上百个半成品全排一遍版。
  function mmSchedule() {
    if (MM_TIMER) clearTimeout(MM_TIMER);
    MM_TIMER = setTimeout(mmFlush, MM_QUIET_MS);
  }

  function mmFlush() {
    MM_TIMER = null;
    var wait = MM_WAIT;
    MM_WAIT = Object.create(null);
    Object.keys(wait).forEach(function (id) {
      var el = wait[id];
      // 节点已被更新的流式帧换掉 → 这张半成品不必再渲染（省掉大部分开销）。
      // 真留在屏上的（历史消息、已完成的回答）照常升级。
      if (!el.isConnected) return;
      var src = MM_BY_ID[id];
      if (src === undefined || MM_FAIL[src]) return;
      if (MM_SVG[src]) { mmApply(el, src, MM_SVG[src]); return; }
      mmRender(el, src);
    });
  }

  function mmOne(el) {
    var id = +el.getAttribute('data-mm');
    var src = MM_BY_ID[id];
    if (src === undefined || MM_FAIL[src]) return;
    if (MM_SVG[src]) { mmApply(el, src, MM_SVG[src]); return; }
    MM_WAIT[id] = el;
    mmSchedule();
  }

  function mmUpgrade(root) {
    if (MM_DEAD || !root || !root.querySelectorAll) return;
    var list = root.querySelectorAll('.md-mermaid[data-mm]:not([data-mm-done])');
    for (var k = 0; k < list.length; k++) mmOne(list[k]);
  }

  function mmObserve() {
    if (!window.MutationObserver || !document.body) return;
    new MutationObserver(function (muts) {
      for (var a = 0; a < muts.length; a++) {
        var nodes = muts[a].addedNodes;
        for (var b = 0; b < nodes.length; b++) {
          var n = nodes[b];
          if (!n || n.nodeType !== 1) continue;
          if (n.matches && n.matches('.md-mermaid[data-mm]:not([data-mm-done])')) mmOne(n);
          mmUpgrade(n);
        }
      }
    }).observe(document.body, { childList: true, subtree: true });
  }

  /** Markdown 渲染：先整体转义 HTML 再解析，天然防 XSS。
   *  块级：标题 #~######、分隔线、引用 >、无序/有序列表、表格、围栏代码块、段落(单换行转 <br>)。
   *  行内：行内代码、粗体 **、斜体 *、删除线 ~~、链接 [t](u)、图片 ![a](u)。 */
  function md(text) {
    var src = String(text === undefined || text === null ? '' : text);
    if (!src) return '';
    // 换行归一化：Windows 文件是 CRLF，split('\n') 会留下行尾 \r，
    // 导致 `$` 锚定的标题/分隔线等判定失效、而 isBlockStart（无 `$` 锚点）仍命中，
    // 段落循环一次都不消费 → 外层死循环 push 直到 Invalid array length（双击 .md 文件必现）。
    src = src.replace(/\r\n?/g, '\n');

    // 1) 抽取围栏代码块（内容不解析行内 markdown），用占位符保护
    var blocks = [];
    src = src.replace(/```([^\n]*)\n([\s\S]*?)```/g, function (_all, info, body) {
      blocks.push({ lang: (info || '').trim(), body: body.replace(/\n$/, '') });
      return '\u0000CB' + (blocks.length - 1) + '\u0000';
    });

    var lines = src.split('\n');
    var out = [];
    var i = 0;

    function codeBlockHtml(b) {
      if ((b.lang || '').toLowerCase() === 'mermaid') {
        var src = b.body;
        // 已渲染过（流式重建同一段源码）→ 直接出终态，observer 不再插手
        if (MM_SVG[src]) return '<div class="md-mermaid" data-mm="' + mmRemember(src) + '" data-mm-done="1">' + MM_SVG[src] + '</div>';
        return '<div class="md-mermaid" data-mm="' + mmRemember(src) + '">' + (renderMermaidFlowchart(src) || '') + '</div>';
      }
      return '<pre class="md-pre"' + (b.lang ? ' data-lang="' + esc(b.lang) + '"' : '') + '><code>' + esc(b.body) + '</code></pre>';
    }

    // mermaid flowchart 子集渲染（零依赖 SVG）：支持 flowchart LR/TD，
    // 节点 A[框]/A(体育场)/A{菱形}/A[(圆柱回退体育场)]/A[[子程序回退方框]]，
    // 边 A-->B、A-->|文|B、A -- 文 --> B、A-.文.->B（虚线）。
    // 解析失败返回 ''，调用方回退为代码块展示。纯字符串拼接，可在 node 下单测。
    var __mmuid = 0;
    function renderMermaidFlowchart(body) {
      try {
        var g = parseMermaidFlowchart(String(body || ''));
        if (!g || !g.nodes.length || !g.edges.length) return '';
        return layoutMermaidSvg(g);
      } catch (e) { return ''; }
    }
    function parseMermaidFlowchart(text) {
      var lines = String(text).split('\n');
      var dir = 'TD', nodes = {}, order = [], edges = [];
      var i, line;
      for (i = 0; i < lines.length; i++) {
        line = lines[i].trim();
        if (!line || line.indexOf('%%') === 0) continue;
        var dm = line.match(/^flowchart\s+(LR|RL|TD|TB|BT)$/i);
        if (dm) { dir = dm[1].toUpperCase(); continue; }
        if (/^flowchart\s*$/i.test(line)) continue;
        parseMermaidEdgeLine(line, nodes, order, edges);
      }
      if (!order.length) return null;
      return { dir: dir, nodes: order.map(function (id) { return nodes[id]; }), edges: edges };
    }
    function mmNode(nodes, order, id, label, shape) {
      id = (id || '').trim();
      if (!id) return null;
      if (!nodes[id]) {
        nodes[id] = { id: id, label: label != null ? label : id, shape: shape || 'rect' };
        order.push(id);
      } else if (label != null && (nodes[id].label === nodes[id].id)) {
        nodes[id].label = label;
        if (shape) nodes[id].shape = shape;
      } else if (label != null && shape && nodes[id].shape === 'rect') {
        nodes[id].shape = shape;
      }
      return nodes[id];
    }
    function mmUnquote(s) {
      s = (s || '').trim();
      if (s.length >= 2 && s.charAt(0) === '"' && s.charAt(s.length - 1) === '"') return s.slice(1, -1);
      return s;
    }
    // 解析单行边语句（含节点定义）：返回 true 表示消费成功，无法识别返回 false（整行忽略）。
    function parseMermaidEdgeLine(line, nodes, order, edges) {
      // 节点定义必须出现在行首（锚定 ^）：否则 `T --> A[xxx]` 会把行尾的 A 定义误判成行首，
      // 整行提前返回，边永远解析不出来。注意 alternation 把两字符 opener 放前面，
      // 否则 `[(` 会被 `[` 抢先匹配，圆柱节点永远解析成带括号文本的方框。
      var reNode = /^([A-Za-z0-9_\u4e00-\u9fa5]+)\s*(\[\[|\[\(|\(\(|\[|\(|\{)([\s\S]*)$/;
      var m = line.match(reNode);
      var rest = line, firstId = null;
      if (m && (rest = m[3], true)) {
        firstId = m[1];
        var open = m[2], closeRe, shape = 'rect';
        if (open === '[[') { closeRe = /\]\]/; }
        else if (open === '[(') { closeRe = /\)\]/; shape = 'cylinder'; }
        else if (open === '[') { closeRe = /\]/; }
        else if (open === '((') { closeRe = /\)\)/; shape = 'stadium'; }
        else if (open === '(') { closeRe = /\)/; shape = 'stadium'; }
        else if (open === '{') { closeRe = /\}/; shape = 'diamond'; }
        var ci = rest.search(closeRe);
        if (ci < 0) return false;
        mmNode(nodes, order, firstId, mmUnquote(rest.slice(0, ci)), shape);
        rest = rest.slice(ci + (open === '[[' || open === '[(' || open === '((' ? 2 : 1)).trim();
        if (!rest) return true;
      }
      // 边链：A --> B / A -->|t| B / A -- t --> B / A -.t.-> B / A ==> B
      var reEdge = /^(--[=>]\s*(?:\|([^|]*)\|\s*)?|--\s+([^-]+?)\s+--[=>]\s*|-\.\s*([^-.]*?)\s*\.-?>\s*)/;
      var cur = firstId;
      var guard = 0;
      while (rest && guard++ < 32) {
        var e = rest.match(reEdge);
        if (!e || !cur) {
          // 行首裸 ID（A --> ... 中 A 无预定义）：尝试取 ID 开头
          var im = rest.match(/^([A-Za-z0-9_\u4e00-\u9fa5]+)\s*(.*)$/);
          if (!im) return cur ? true : false;
          cur = mmNode(nodes, order, im[1], null, null) ? im[1] : null;
          rest = (im[2] || '').trim();
          continue;
        }
        var label = (e[2] != null ? e[2] : (e[3] != null ? e[3] : (e[4] != null ? e[4] : ''))).trim();
        var dotted = rest.charAt(0) === '-' && rest.charAt(1) === '.';
        rest = rest.slice(e[0].length).trim();
        var nm = rest.match(/^([A-Za-z0-9_\u4e00-\u9fa5]+)\s*(\[\[|\[\(|\(\(|\[|\(|\{)?/);
        if (!nm) return true;
        var nid = nm[1], nshape = null, nlabel = null;
        if (nm[2]) {
          // 目标带内联形状：复用节点定义解析
          var sub = rest.slice(nm[0].length);
          var closer = nm[2] === '[[' ? /\]\]/ : nm[2] === '[(' ? /\)\]/ : nm[2] === '((' ? /\)\)/ : nm[2] === '[' ? /\]/ : nm[2] === '(' ? /\)/ : /\}/;
          var si = sub.search(closer);
          if (si >= 0) {
            nlabel = mmUnquote(sub.slice(0, si));
            nshape = nm[2] === '{' ? 'diamond' : (nm[2] === '[(' ? 'cylinder' : (nm[2] === '(' || nm[2] === '((' ? 'stadium' : 'rect'));
            rest = sub.slice(si + (nm[2].length > 1 ? 2 : 1)).trim();
          } else { rest = ''; }
          mmNode(nodes, order, nid, nlabel, nshape);
        } else {
          mmNode(nodes, order, nid, null, null);
          rest = rest.slice(nm[1].length).trim();
        }
        edges.push({ from: cur, to: nid, label: label, dotted: dotted });
        cur = nid;
      }
      return true;
    }
    // 文本宽度估算（15px 系统字体：CJK 15px，其余 7.5px），用于盒宽与 label 背景。
    function mmTextW(s) {
      var w = 0, i, c;
      s = String(s == null ? '' : s);
      for (i = 0; i < s.length; i++) { c = s.charCodeAt(i); w += c > 255 ? 15 : 7.5; }
      return w;
    }
    function mmWrap(label, maxW) {
      var out = [''], cur = '';
      var curW = 0, i, ch, w;
      label = String(label == null ? '' : label);
      for (i = 0; i < label.length; i++) {
        ch = label[i]; w = label.charCodeAt(i) > 255 ? 15 : 7.5;
        if (curW + w > maxW && cur) { out.push(''); curW = 0; }
        if (!cur) out[out.length - 1] = '';
        out[out.length - 1] += ch; cur = out[out.length - 1]; curW += w;
        if (out.length >= 3) {
          // 最多 3 行，超长截断
          var rest = label.slice(i + 1);
          if (rest) out[out.length - 1] += '…';
          break;
        }
      }
      return out.filter(function (l, li) { return li === 0 || l; });
    }
    function layoutMermaidSvg(g) {
      var horiz = (g.dir === 'LR' || g.dir === 'RL');
      var W = 170, H = 64, GX = 70, GY = 90;
      // BFS 分层（环边忽略已访问，保证终止）
      var incoming = {}, i, e, id;
      g.nodes.forEach(function (n) { incoming[n.id] = 0; });
      g.edges.forEach(function (ed) { if (incoming[ed.to] != null && ed.from !== ed.to) incoming[ed.to]++; });
      var depth = {}, queue = [];
      g.nodes.forEach(function (n) { if (!incoming[n.id]) { depth[n.id] = 0; queue.push(n.id); } });
      if (!queue.length) { depth[g.nodes[0].id] = 0; queue.push(g.nodes[0].id); }
      var adj = {};
      g.edges.forEach(function (ed) { (adj[ed.from] = adj[ed.from] || []).push(ed.to); });
      while (queue.length) {
        var cur = queue.shift();
        (adj[cur] || []).forEach(function (nx) {
          if (depth[nx] == null) { depth[nx] = depth[cur] + 1; queue.push(nx); }
        });
      }
      g.nodes.forEach(function (n) { if (depth[n.id] == null) depth[n.id] = 0; });
      var maxD = 0;
      g.nodes.forEach(function (n) { if (depth[n.id] > maxD) maxD = depth[n.id]; });
      var layers = [];
      g.nodes.forEach(function (n) { (layers[depth[n.id]] = layers[depth[n.id]] || []).push(n); });
      // 盒尺寸（按文本估算，label 最多折 3 行）
      g.nodes.forEach(function (n) {
        var ls = mmWrap(n.label, 160);
        n._lines = ls.length ? ls : [''];
        var tw = 0;
        n._lines.forEach(function (l) { tw = Math.max(tw, mmTextW(l)); });
        n._w = Math.min(320, Math.max(140, tw + 60));
        n._h = Math.max(60, n._lines.length * 22 + 26);
        if (n.shape === 'diamond') { n._w = Math.max(n._w, 140); n._h = Math.max(n._h, 84); }
      });
      var maxW = 0;
      layers.forEach(function (L) {
        var w = 0;
        L.forEach(function (n) { w = Math.max(w, n._w); });
        L._w = w;
        if (w > maxW) maxW = w;
      });
      // 坐标：每层独立宽度、整层居中；再自底向上把父节点拉到子节点均值处（对称扇出），
      // 同层重叠时右移消解，最后整体归一化到 padding。
      var pos = {};
      var layerW = layers.map(function (L) {
        var w = 0;
        L.forEach(function (n) { w += n._w; });
        return w + GX * (L.length - 1);
      });
      var canvasW = Math.max.apply(null, layerW.concat([0]));
      // LR 纵向主轴：按最宽层（节点最多层）定中线，各层对称扇出
      var lrRows = 1;
      layers.forEach(function (L) { lrRows = Math.max(lrRows, L.length); });
      var lrMidY = 70 + (lrRows - 1) * 116 / 2;
      var layerY = [];
      if (!horiz) {
        var accY = 60, li;
        for (li = 0; li < layers.length; li++) {
          var mh = 0;
          layers[li].forEach(function (n) { mh = Math.max(mh, n._h); });
          layers[li]._mh = mh;
          layerY[li] = accY + mh / 2;
          accY += mh + 66;
        }
      }
      layers.forEach(function (L, d) {
        var x = (canvasW - layerW[d]) / 2;
        L.forEach(function (nd, k) {
          if (horiz) {
            // 同层节点以画布纵向中线为轴对称扇出：单节点落主轴，多节点上下对称
            pos[nd.id] = { x: d * (maxW + 150) + maxW / 2, y: lrMidY + (k - (L.length - 1) / 2) * 116 };
          } else {
            pos[nd.id] = { x: x + nd._w / 2, y: layerY[d] };
            x += nd._w + GX;
          }
        });
      });
      if (!horiz) {
        var dd, k, j;
        for (dd = maxD - 1; dd >= 0; dd--) {
          var Ld = layers[dd] || [];
          Ld.forEach(function (nd) {
            var kids = (adj[nd.id] || []).filter(function (c) { return depth[c] === dd + 1 && pos[c]; });
            if (!kids.length) return;
            var mean = 0;
            kids.forEach(function (c) { mean += pos[c].x; });
            pos[nd.id].x = mean / kids.length;
          });
          var sorted = Ld.slice().sort(function (a, b) { return pos[a.id].x - pos[b.id].x; });
          for (k = 1; k < sorted.length; k++) {
            var need = (sorted[k - 1]._w + sorted[k]._w) / 2 + 26;
            if (pos[sorted[k].id].x - pos[sorted[k - 1].id].x < need) {
              var shift = need - (pos[sorted[k].id].x - pos[sorted[k - 1].id].x);
              for (j = k; j < sorted.length; j++) pos[sorted[j].id].x += shift;
            }
          }
        }
        // 归一化：最左盒边距到 40
        var minX = Infinity;
        g.nodes.forEach(function (n) { if (pos[n.id]) minX = Math.min(minX, pos[n.id].x - n._w / 2); });
        if (minX !== Infinity && minX < 40) {
          var dx0 = 40 - minX;
          g.nodes.forEach(function (n) { if (pos[n.id]) pos[n.id].x += dx0; });
        }
      }
      var uid = 'mm' + (++__mmuid) + '_';
      var s = '';
      var maxX = 0, maxY = 0;
      g.nodes.forEach(function (n) {
        var p = pos[n.id], hw = n._w / 2, hh = n._h / 2;
        maxX = Math.max(maxX, p.x + hw); maxY = Math.max(maxY, p.y + hh);
      });
      // 逆流边（TD 往上）右侧绕行通道预留：必须在 viewBox 写出前计入，否则绕行线被裁剪。
      if (!horiz) {
        g.edges.forEach(function (ed) {
          var pa = pos[ed.from], pb = pos[ed.to];
          if (pa && pb && pb.y < pa.y - 10) { maxX += 150; return; }
        });
      } else {
        // LR 逆流回边下方绕行（下偏 D 按跨度加深，保证 U 形底部低于途中所有盒子）：
        // 短回边 D=110，多层长回边按跨度加深（上限 260），viewBox 按实际最大下潜预留。
        var needPadY = 0;
        g.edges.forEach(function (ed) {
          var pa = pos[ed.from], pb = pos[ed.to];
          if (pa && pb && pb.x < pa.x - 10) {
            var na2 = null, nb2 = null;
            g.nodes.forEach(function (n) { if (n.id === ed.from) na2 = n; if (n.id === ed.to) nb2 = n; });
            var ax2 = pa.x + (na2 ? na2._w / 2 : 60), bx2 = pb.x - (nb2 ? nb2._w / 2 : 60);
            var dd = Math.min(260, 110 + (ax2 - bx2) * 0.12);
            needPadY = Math.max(needPadY, Math.max(pa.y, pb.y) + dd);
          }
        });
        if (needPadY > 0) maxY = Math.max(maxY, needPadY);
      }
      maxX += 40; maxY += 40;
      // 配色对齐 mermaid 官方 flowchart-v2（claude.ai 渲染实测）：
      // 节点 #f4efe4 / 描边 #7a6c52 / 1px，边线与箭头 #8a7f6d / 1px，
      // 边标签白底（label 白底 pill），字体系统 sans。
      var mmFont = "-apple-system,BlinkMacSystemFont,'Segoe UI','Microsoft YaHei',sans-serif";
      s += '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ' + maxX + ' ' + maxY + '" width="100%" style="max-width:900px;height:auto;display:block;font-family:' + mmFont + ';">';
      s += '<defs><marker id="' + uid + 'ar" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path class="mm-arrow" d="M0,0 L10,5 L0,10 z" fill="#8a7f6d"></path></marker></defs>';
      var escT = function (t) { return esc(t); };
      // 边（平滑贝塞尔：TD 纵向 S 形，LR 横向 S 形；回边同样适用）。
      // 逆流边（TD 往上 / LR 往左）走绕行通道，禁止直线横穿节点盒：
      // TD 从右侧绕（控制点右偏 D），LR 从下方绕（控制点下偏 D）。
      g.edges.forEach(function (ed) {
        var a = pos[ed.from], b = pos[ed.to];
        if (!a || !b) return;
        var na = g.nodes.filter(function (n) { return n.id === ed.from; })[0];
        var nb = g.nodes.filter(function (n) { return n.id === ed.to; })[0];
        var ax = a.x, ay = a.y + (na ? na._h / 2 : 26), bx = b.x, by = b.y - (nb ? nb._h / 2 : 26);
        var d, lx, ly;
        if (horiz) {
          ax = a.x + (na ? na._w / 2 : 60); ay = a.y;
          bx = b.x - (nb ? nb._w / 2 : 60); by = b.y;
          var c1x = ax, c1y = ay, c2x = bx, c2y = by;
          if (bx < ax - 10) {
            // 逆流回边：下方绕行 U 形，下潜深度与预留算法一致（跨度越大越深）
            var spanD = Math.min(260, 110 + (ax - bx) * 0.12);
            c1y = ay + spanD; c2y = by + spanD;
          } else {
            var mx = (ax + bx) / 2;
            c1x = mx; c2x = mx;
          }
          d = 'M' + ax + ',' + ay + ' C' + c1x + ',' + c1y + ' ' + c2x + ',' + c2y + ' ' + bx + ',' + by;
          lx = (ax + 3 * c1x + 3 * c2x + bx) / 8; ly = (ay + 3 * c1y + 3 * c2y + by) / 8;
        } else {
          var dUp = by < ay - 10;
          var dd = dUp ? 130 : 0;
          var cc1x = ax + (dUp ? dd : 0), cc2x = bx + (dUp ? dd : 0);
          var my = (ay + by) / 2;
          var ccy1 = dUp ? ay : my, ccy2 = dUp ? by : my;
          d = 'M' + ax + ',' + ay + ' C' + cc1x + ',' + ccy1 + ' ' + cc2x + ',' + ccy2 + ' ' + bx + ',' + by;
          lx = (ax + 3 * cc1x + 3 * cc2x + bx) / 8; ly = (ay + 3 * ccy1 + 3 * ccy2 + by) / 8;
        }
        s += '<path class="mm-edge" d="' + d + '" fill="none" stroke="#8a7f6d" stroke-width="1"' + (ed.dotted ? ' stroke-dasharray="5,4"' : '') + ' marker-end="url(#' + uid + 'ar)"></path>';
        if (ed.label) {
          // 边标签底衬（官方 edgeLabel 白底半透明）；深色预览里由 CSS 换成深底 + 细描边
          var lw = mmTextW(ed.label) + 18;
          s += '<g><rect class="mm-elabel-bg" x="' + (lx - lw / 2) + '" y="' + (ly - 11) + '" width="' + lw + '" height="22" fill="#ffffff" opacity="0.92"></rect>';
          s += '<text class="mm-label" x="' + lx + '" y="' + (ly + 4.5) + '" text-anchor="middle" font-size="13" fill="#42392e">' + escT(ed.label) + '</text></g>';
        }
      });
      // 节点
      g.nodes.forEach(function (n) {
        var p = pos[n.id], hw = n._w / 2, hh = n._h / 2;
        var box = '#f4efe4', ink = '#42392e', line = '#7a6c52';
        var inner = '';
        var dyOff = n.shape === 'cylinder' ? 5 : 0;
        n._lines.forEach(function (ln, li) {
          var ty = p.y - ((n._lines.length - 1) * 22) / 2 + li * 22 + 5.5 + dyOff;
          inner += '<text class="mm-label" x="' + p.x + '" y="' + ty + '" text-anchor="middle" font-size="15" fill="' + ink + '">' + escT(ln) + '</text>';
        });
        if (n.shape === 'diamond') {
          s += '<polygon class="mm-box" points="' + p.x + ',' + (p.y - hh) + ' ' + (p.x + hw) + ',' + p.y + ' ' + p.x + ',' + (p.y + hh) + ' ' + (p.x - hw) + ',' + p.y + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></polygon>' + inner;
        } else if (n.shape === 'cylinder') {
          // 数据库圆柱：顶椭圆 + 柱体 + 底弧
          var ry = Math.min(11, hh * 0.28);
          s += '<path class="mm-box" d="M' + (p.x - hw) + ',' + (p.y - hh + ry) + ' L' + (p.x - hw) + ',' + (p.y + hh - ry) + ' A' + hw + ',' + ry + ' 0 0 0 ' + (p.x + hw) + ',' + (p.y + hh - ry) + ' L' + (p.x + hw) + ',' + (p.y - hh + ry) + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></path>';
          s += '<ellipse class="mm-box" cx="' + p.x + '" cy="' + (p.y - hh + ry) + '" rx="' + hw + '" ry="' + ry + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></ellipse>' + inner;
        } else if (n.shape === 'stadium') {
          s += '<rect class="mm-box" x="' + (p.x - hw) + '" y="' + (p.y - hh) + '" width="' + n._w + '" height="' + n._h + '" rx="' + hh + '" fill="' + box + '" stroke="' + line + '" stroke-width="1"></rect>' + inner;
        } else {
          s += '<rect class="mm-box" x="' + (p.x - hw) + '" y="' + (p.y - hh) + '" width="' + n._w + '" height="' + n._h + '" rx="2" fill="' + box + '" stroke="' + line + '" stroke-width="1"></rect>' + inner;
        }
      });
      s += '</svg>';
      return s;
    }

    while (i < lines.length) {
      var line = lines[i];

      // 独立成行的代码块占位符
      var m = line.match(/^\u0000CB(\d+)\u0000$/);
      if (m) { out.push(codeBlockHtml(blocks[+m[1]])); i++; continue; }

      // 空行
      if (/^\s*$/.test(line)) { i++; continue; }

      // 标题
      var h = line.match(/^(#{1,6})\s+(.*)$/);
      if (h) { var lvl = h[1].length; out.push('<h' + lvl + '>' + inline(esc(h[2].trim())) + '</h' + lvl + '>'); i++; continue; }

      // 分隔线
      if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) { out.push('<hr>'); i++; continue; }

      // 引用
      if (/^\s*>\s?/.test(line)) {
        var q = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
          q.push(inline(esc(lines[i].replace(/^\s*>\s?/, ''))));
          i++;
        }
        out.push('<blockquote>' + q.join('<br>') + '</blockquote>');
        continue;
      }

      // 表格：表头含 | 且下一行是分隔行
      if (/\|/.test(line) && i + 1 < lines.length && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(lines[i + 1])) {
        var head = splitRow(line);
        var aligns = splitRow(lines[i + 1]).map(function (c) {
          var t = c.trim(); var l = t.charAt(0) === ':'; var r = t.charAt(t.length - 1) === ':';
          return l && r ? 'center' : r ? 'right' : l ? 'left' : '';
        });
        i += 2;
        var trows = [];
        while (i < lines.length && /\|/.test(lines[i]) && !/^\s*$/.test(lines[i])) {
          trows.push(splitRow(lines[i])); i++;
        }
        var thead = '<tr>' + head.map(function (c, idx) {
          return '<th' + (aligns[idx] ? ' style="text-align:' + aligns[idx] + '"' : '') + '>' + inline(esc(c)) + '</th>';
        }).join('') + '</tr>';
        var tbody = trows.map(function (row) {
          return '<tr>' + row.map(function (c, idx) {
            return '<td' + (aligns[idx] ? ' style="text-align:' + aligns[idx] + '"' : '') + '>' + inline(esc(c)) + '</td>';
          }).join('') + '</tr>';
        }).join('');
        out.push('<div class="md-table-wrap"><table>' + thead + tbody + '</table></div>');
        continue;
      }

      // 无序列表
      if (/^\s*[-*+]\s+/.test(line)) {
        var ul = [];
        while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
          ul.push('<li>' + inline(esc(lines[i].replace(/^\s*[-*+]\s+/, ''))) + '</li>');
          i++;
        }
        out.push('<ul>' + ul.join('') + '</ul>');
        continue;
      }

      // 有序列表
      if (/^\s*\d+\.\s+/.test(line)) {
        var ol = [];
        while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
          ol.push('<li>' + inline(esc(lines[i].replace(/^\s*\d+\.\s+/, ''))) + '</li>');
          i++;
        }
        out.push('<ol>' + ol.join('') + '</ol>');
        continue;
      }

      // 段落：吞掉连续的非块起始行
      var para = [];
      while (i < lines.length && !/^\s*$/.test(lines[i]) && !isBlockStart(lines[i], lines[i + 1])) {
        para.push(inline(esc(lines[i])));
        i++;
      }
      out.push('<p>' + para.join('<br>') + '</p>');
    }

    var html = out.join('');
    // 还原任何残留的代码块占位符（例如行内 ```）
    html = html.replace(/\u0000CB(\d+)\u0000/g, function (_a, n) { return codeBlockHtml(blocks[+n]); });
    return html;
  }

  /** 行内 markdown：在已 esc 的文本上做标记替换（安全）。 */
  function inline(s) {
    var codes = [];
    s = s.replace(/`([^`\n]+)`/g, function (_a, c) { codes.push(c); return '\u0001IC' + (codes.length - 1) + '\u0001'; });
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/\*([^*\n]+)\*/g, '<em>$1</em>');
    s = s.replace(/~~([^~]+)~~/g, '<del>$1</del>');
    s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, function (_a, t, u) {
      if (/^(https?:|\/|#|mailto:)/i.test(u)) {
        u = u.replace(/["'<>\s]/g, '');
        return '<a href="' + u + '" target="_blank" rel="noopener noreferrer">' + t + '</a>';
      }
      return t;
    });
    s = s.replace(/!\[([^\]]*)\]\(([^)\s]+)\)/g, function (_a, alt, u) {
      if (/^(https?:|\/|data:image\/)/i.test(u)) {
        u = u.replace(/["'<>\s]/g, '');
        return '<img alt="' + alt + '" src="' + u + '">';
      }
      return '';
    });
    s = s.replace(/\u0001IC(\d+)\u0001/g, function (_a, n) { return '<code>' + codes[+n] + '</code>'; });
    return s;
  }

  /** 判断某行是否开启新的块级结构（供段落吞并时排除）。 */
  function isBlockStart(line, next) {
    if (/^\s*$/.test(line)) return true;
    if (/^\u0000CB\d+\u0000$/.test(line)) return true;
    if (/^#{1,6}\s+/.test(line)) return true;
    if (/^\s*>\s?/.test(line)) return true;
    if (/^\s*[-*+]\s+/.test(line)) return true;
    if (/^\s*\d+\.\s+/.test(line)) return true;
    if (/\|/.test(line) && next && /^\s*\|?[\s:|-]+\|[\s:|-]*$/.test(next)) return true;
    return false;
  }

  /** 表格行拆分（去掉首尾管道符，按 | 切分）。 */
  function splitRow(r) {
    var s = String(r || '').trim().replace(/^\|/, '').replace(/\|$/, '');
    if (!s) return [];
    return s.split('|').map(function (c) { return c.trim(); });
  }

  /** 判断文本是否含 markdown 语法（用于流式渲染的快/慢路径切换）。 */
  function hasMd(t) {
    return t.indexOf('`') >= 0 || t.indexOf('**') >= 0 || t.indexOf('~~') >= 0
      || t.indexOf('#') >= 0 || t.indexOf('>') >= 0 || t.indexOf('|') >= 0
      || t.indexOf('[') >= 0 || t.indexOf('!') >= 0
      || /(^|\n)\s*[-*+]\s/.test(t) || /(^|\n)\s*\d+\.\s/.test(t)
      || /(^|\n)\s*#{1,6}\s/.test(t) || /(^|\n)\s*>/.test(t)
      || /^-{3,}\s|^\*{3,}\s|^\s*_{3,}\s/.test(t);
  }

  // 调试/测试辅助：暴露 markdown 渲染器供 e2e 自检（不影响正常渲染）
  try { if (typeof window !== 'undefined') window.MD = md; } catch (e) {}

  // ============================================================ 智能滚动（用户滚动锁定版）

  var ChatScroll = {
    msgs: null,
    scrollBtn: null,
    scrollTopBtn: null,

    /** 用户是否主动上翻并锁定了自动滚动（一旦锁定，流式输出不再强制拉到底） */
    userLocked: false,

    /** 判定"在底部"的容差（px）—— 仅用于判断是否需要显示回底按钮 */
    BOTTOM_TOLERANCE: 60,

    /** 判定"用户主动上翻"的阈值（px）—— 超过此距离视为用户想留在当前位置 */
    LOCK_THRESHOLD: 120,

    init: function () {
      this.msgs = $('#chatBody');
      this.scrollBtn = $('#scrollToBottom');
      this.scrollTopBtn = $('#scrollToTop');
      if (this.scrollBtn) this.scrollBtn.onclick = function () { ChatScroll.forceBottom(); };
      if (this.scrollTopBtn) this.scrollTopBtn.onclick = function () { ChatScroll.scrollToTop(); };
      if (this.msgs) this.msgs.addEventListener('scroll', function () { ChatScroll.onScroll(); }, { passive: true });
    },

    /** 当前距底部多少 px（正值=未到底部的距离，0=贴底） */
    distFromBottom: function () {
      var m = this.msgs;
      if (!m) return 0;
      return m.scrollHeight - m.scrollTop - m.clientHeight;
    },

    /** 是否在底部附近（容差 BOTTOM_TOLERANCE） */
    atBottom: function () {
      return this.distFromBottom() < this.BOTTOM_TOLERANCE;
    },

    /**
     * 滚动事件处理 —— 核心改动：追踪用户意图
     * - 用户向上滚超过 LOCK_THRESHOLD → 加锁（后续流式不再拉到底）
     * - 用户回到接近底部 → 解锁
     */
    onScroll: function () {
      var dist = this.distFromBottom();
      // 向上滚离底部超过阈值 → 用户想看上面的内容，加锁
      if (dist > this.LOCK_THRESHOLD) {
        this.userLocked = true;
      }
      // 回到接近底部 → 自动解锁
      if (dist < this.BOTTOM_TOLERANCE) {
        this.userLocked = false;
      }
      // 更新按钮显隐
      var atB = !this.userLocked && dist < this.BOTTOM_TOLERANCE;
      this._setScrollBtn(!atB, this.userLocked);
      var nearT = this.msgs && this.msgs.scrollTop < 90;
      this._setScrollTopBtn(!nearT);
    },

    _setScrollBtn: function (show, hasNew) {
      if (!this.scrollBtn) return;
      this.scrollBtn.classList.toggle('hidden', !show);
      this.scrollBtn.classList.toggle('has-new', !!hasNew);
    },
    _setScrollTopBtn: function (show) {
      if (!this.scrollTopBtn) return;
      this.scrollTopBtn.classList.toggle('hidden', !show);
    },

    /**
     * 智能滚动（被流式/消息插入频繁调用）：
     * - 用户已锁定 → 只亮"有新消息"按钮，绝不滚
     * - force=true → 强制解锁 + 滚到底
     * - 当前在底部且未锁定 → 跟随滚到底
     * - 否则 → 只亮提示按钮
     */
    scroll: function (force) {
      if (force) { this.forceBottom(); return; }
      // 用户已主动上翻锁定 → 绝不打扰
      if (this.userLocked) {
        this._setScrollBtn(true, true);
        return;
      }
      // 未锁定但在底部附近 → 正常跟随
      if (this.atBottom()) {
        if (this.msgs) this.msgs.scrollTop = this.msgs.scrollHeight;
        this._setScrollBtn(false, false);
      } else {
        this._setScrollBtn(true, true);
      }
    },

    /** 强制滚到底部（点击按钮 / 发送消息等场景调用），同时解除用户锁定 */
    forceBottom: function () {
      this.userLocked = false;
      if (this.msgs) this.msgs.scrollTop = this.msgs.scrollHeight;
      this._setScrollBtn(false, false);
    },

    scrollToTop: function () {
      if (this.msgs) this.msgs.scrollTop = 0;
      this._setScrollTopBtn(false);
    }
  };

  // ============================================================ 发送 / 流式

  // ============================================================ 本地待发队列
  //
  // 当前 (worker,session) 有任务在跑时，用户的新输入**不出本机**：写进 localStorage，
  // 渲染成输入框上方的列表，等这一轮 done 之后再按序推给服务端。
  //
  // 为什么不再走服务端排队（/chat/stream 的 (worker,session) FIFO）：
  //  - 消息一旦离开浏览器就回不来：刷新、换标签页、断网，用户看到的「已排队」全是假的；
  //  - 「编辑 / 删除」在服务端排队上做不到（排队期间没有任何可改的本地对象）；
  //  - 「插话」要求话还在用户手上——已经 POST 出去的消息只能排在后面，插不进正在跑的那一轮。
  // 服务端的排队能力原样保留（别的入口仍在用），只是聊天发送不再依赖它。

  var CHAT_QUEUE_MAX = 200;     // 每个会话最多存 200 条，超出丢最旧的（队列是缓冲，不是存档）
  var QUEUE_RETRY_MS = 5000;    // 推送失败后的退避：状态流每 ~700ms 就会再触发一次 flush，不设退避等于死循环重投
  var _chatQueueMem = null;     // localStorage 写失败（配额 / 隐私模式）时的本次会话兜底
  var _queueFlushing = false;   // 单飞：一次只推一条，等它投递完成再推下一条
  var _queueRetryAt = 0;        // 退避截止时间戳

  /** 队列按会话分键：切员工/会话不能串台。 */
  function queueKey() {
    if (!S.worker) return '';
    return (S.worker.id || '') + '|' + (S.sessionId || '');
  }

  function readChatQueue() {
    if (_chatQueueMem) return _chatQueueMem;
    try {
      var j = JSON.parse(localStorage.getItem(LS_CHAT_QUEUE) || '{}');
      return (j && typeof j === 'object' && !Array.isArray(j)) ? j : {};
    } catch (e) { return {}; }
  }

  /** 写队列：内存兜底恒先更新，持久化失败只降级提示，绝不吞掉用户的话。 */
  function writeChatQueue(map) {
    _chatQueueMem = map;
    try {
      localStorage.setItem(LS_CHAT_QUEUE, JSON.stringify(map));
      return true;
    } catch (e) {
      toast('本地存储空间不足，待发送列表未能持久化（刷新后会丢失）', 'warn');
      return false;
    }
  }

  /** 当前会话的待发列表（返回值仅供读取；改写请走 updateQueue）。 */
  function currentQueue() {
    var k = queueKey();
    if (!k) return [];
    var list = readChatQueue()[k];
    return Array.isArray(list) ? list : [];
  }

  function findQueueItem(id) {
    var list = currentQueue();
    for (var i = 0; i < list.length; i++) if (list[i].id === id) return list[i];
    return null;
  }

  /** fn(list) → 新列表；空列表直接删键，避免 localStorage 里堆垃圾键。 */
  function updateQueue(fn) {
    var k = queueKey();
    if (!k) return;
    var map = readChatQueue();
    var next = fn(Array.isArray(map[k]) ? map[k] : []);
    if (!next || !next.length) delete map[k];
    else map[k] = next.slice(-CHAT_QUEUE_MAX);
    writeChatQueue(map);
    renderChatQueue();
  }

  /** 渲染输入框上方的待发列表。只用 textContent 落用户文本，附件内容不进 DOM。 */
  function renderChatQueue() {
    var box = $('#localQueue');
    if (!box) return;
    var list = currentQueue();
    box.innerHTML = '';
    box.hidden = list.length === 0;
    if (!list.length) return;
    box.appendChild(el('div', 'lq-head', (_stopRequested
      ? '待发送 ' + list.length + ' 条 · 已停止，暂不自动推送'
      : '待发送 ' + list.length + ' 条 · 当前任务结束后自动推送')));
    for (var i = 0; i < list.length; i++) {
      var it = list[i];
      var row = el('div', 'lq-row');
      row.setAttribute('data-qid', it.id);
      row.appendChild(el('span', 'lq-text', it.text));
      var nAtt = (it.atts && it.atts.length) || 0;
      if (nAtt) row.appendChild(el('span', 'lq-att', nAtt + ' 个附件'));
      var btns = el('div', 'lq-btns');
      var bIn = el('button', 'lq-btn lq-interject', '插话');
      bIn.type = 'button';
      bIn.setAttribute('data-qact', 'interject');
      // 插话要有「正在执行的这一轮」才有意义；带附件的消息后端插话通道不携带附件，也不能插。
      bIn.disabled = !S.busy || nAtt > 0;
      bIn.title = nAtt ? '带附件的消息不能插话，将在当前任务结束后发送'
        : (S.busy ? '插进正在执行的这一轮' : '当前没有执行中的任务');
      btns.appendChild(bIn);
      var bEd = el('button', 'lq-icon');
      bEd.type = 'button';
      bEd.innerHTML = LQ_EDIT_SVG;
      bEd.title = '编辑';
      bEd.setAttribute('data-qact', 'edit');
      btns.appendChild(bEd);
      var bDel = el('button', 'lq-icon');
      bDel.type = 'button';
      bDel.innerHTML = LQ_DEL_SVG;
      bDel.title = '删除';
      bDel.setAttribute('data-qact', 'del');
      btns.appendChild(bDel);
      row.appendChild(btns);
      box.appendChild(row);
    }
  }

  /** 点击委托：整张列表只绑一次，行怎么重渲染都不用重挂监听。 */
  function bindChatQueue() {
    var box = $('#localQueue');
    if (!box) return;
    box.addEventListener('click', function (e) {
      var btn = e.target && e.target.closest('[data-qact]');
      if (!btn || !box.contains(btn)) return;
      var row = btn.closest('.lq-row');
      var id = row && row.getAttribute('data-qid');
      if (!id) return;
      var act = btn.getAttribute('data-qact');
      if (act === 'interject') interjectQueueEntry(id);
      else if (act === 'edit') editQueueEntry(id, row);
      else if (act === 'del') removeQueueEntry(id);
    });
  }

  /** 入队（不发包）。附件整条存下来，推送时原样重建提交体。 */
  function enqueueChatQueue(text, atts) {
    updateQueue(function (cur) {
      return cur.concat([{
        id: 'q' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8),
        workerId: S.worker.id,
        sessionId: S.sessionId || '',
        text: text,
        atts: atts || [],
        createdAt: Date.now()
      }]);
    });
  }

  function removeQueueEntry(id) {
    updateQueue(function (cur) {
      return cur.filter(function (it) { return it.id !== id; });
    });
  }

  /** 行内编辑：就地把文本换成输入框，Enter/失焦提交，Esc 放弃。 */
  function editQueueEntry(id, row) {
    var item = findQueueItem(id);
    var txt = row && row.querySelector('.lq-text');
    if (!item || !txt) return;
    var inp = el('input', 'lq-input');
    inp.value = item.text;
    txt.replaceWith(inp);
    inp.focus();
    inp.select();
    var settled = false;
    function commit() {
      if (settled) return;
      settled = true;
      var v = (inp.value || '').trim();
      if (!v) { removeQueueEntry(id); return; }
      if (v === item.text) { renderChatQueue(); return; }
      updateQueue(function (cur) {
        return cur.map(function (it) { return it.id === id ? Object.assign({}, it, { text: v }) : it; });
      });
    }
    function cancel() {
      if (settled) return;
      settled = true;
      renderChatQueue();
    }
    inp.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); commit(); }
      else if (e.key === 'Escape') { e.preventDefault(); cancel(); }
      e.stopPropagation();   // 别冒到文档级监听（Esc 关面板 / Enter 发送）
    });
    inp.addEventListener('blur', commit);
  }

  /** 「插话」：把队列里这句话送进**正在执行的这一轮**（下一次模型生成），而不是排在后面。 */
  function interjectQueueEntry(id) {
    var item = findQueueItem(id);
    if (!item) return;
    api('POST', API + '/' + S.worker.id + '/chat/interject', {
      message: item.text, sessionId: S.sessionId || ''
    }).then(function () {
      removeQueueEntry(id);
      toast('已插话到当前任务', 'ok');
    }).catch(function (e) {
      // 点下去的这一刻任务刚好收尾：后端回 409「没有在飞任务」。用户要的是「这句话生效」，
      // 那就当普通消息发出去——留在队列里等自动推送反而更慢。
      if (e && e.code === 'NOT_RUNNING') {
        removeQueueEntry(id);
        deliver(item.text, item.atts);
        return;
      }
      toast('插话失败：' + (e && e.message ? e.message : '未知错误'), 'err');
    });
  }

  /** 延后一拍再推：setBusy(false) 的调用栈还在收尾，当场投递会把两轮搅在一起。 */
  function scheduleQueueFlush() { setTimeout(flushChatQueue, 0); }

  /**
   * 服务端任务列表为准的推送判定：这一轮还在 running、或服务端仍排着 pending，就不推，
   * 免得刷新/切会话时把话投进一个正在执行的会话。
   */
  function maybeFlushChatQueue(list) {
    var tasks = list || [];
    for (var i = 0; i < tasks.length; i++) {
      var st = tasks[i] && tasks[i].status;
      if (st === 'running' || st === 'pending') return;
    }
    flushChatQueue();
  }

  /**
   * 空闲时把本地队列按序推一条给服务端。
   * 一次只推一条：submitStreaming 只负责投递（POST 立刻返回），真正的产出由 tail 帧驱动，
   * 下一条要等这一轮 done → setBusy(false) → 再回到这里，所以这里不写循环。
   */
  function flushChatQueue() {
    if (_queueFlushing || !S.worker) return;
    if (_stopRequested) return;               // 用户点了停止：不再自动往下推
    if (S.busy || (S.pending || 0) > 0) return;
    if (Date.now() < _queueRetryAt) return;   // 上次投递失败的退避窗口
    var list = currentQueue();
    if (!list.length) return;
    var item = list[0];
    _queueFlushing = true;
    updateQueue(function (cur) { return cur.slice(1); });
    deliver(item.text, item.atts).then(function (ok) {
      _queueFlushing = false;
      if (ok === false) {
        // 没送到服务端：放回队首，列表里看得见，用户仍可手动处理（编辑后重发 / 删除）。
        updateQueue(function (cur) { return [item].concat(cur); });
        _queueRetryAt = Date.now() + QUEUE_RETRY_MS;
        toast('发送失败，消息已留在待发送列表', 'err');
        return;
      }
      flushChatQueue();  // 同步路径（submitSync）此时已跑完并回到空闲，接着推下一条
    });
  }

  /** 由文本 + 附件构造提交体（发送、队列推送、插话回落共用，避免两处口径漂移）。 */
  function buildPayload(text, atts) {
    var payload = { message: text, sessionId: S.sessionId || '' };
    var list = atts || [];
    if (list.length) {
      // 通用文件附件：文本类带 content，交给后端注入到用户正文
      payload.attachments = list.map(function (a) {
        var o = { id: a.id, url: a.url, name: a.name, mime: a.mime, size: a.size, kind: a.kind };
        if (a.content != null) o.content = a.content;
        return o;
      });
      // 视觉模型：图片仍走 images 多模态通道（保持现有逻辑）
      var imgs = list.filter(function (a) { return a.kind === 'image'; });
      if (imgs.length) payload.images = imgs.map(function (a) { return { id: a.id, url: a.url, name: a.name, mime: a.mime }; });
    }
    return payload;
  }

  /** 交付一条消息：本地立即画用户气泡 + 按流式偏好投递。返回「是否送到服务端」的 Promise。 */
  function deliver(text, atts) {
    renderUserMessageLocal({
      role: 'user',
      content: text,
      images: (atts || []).filter(function (a) { return a.kind === 'image'; })
        .map(function (a) { return { url: a.url, name: a.name }; }),
      attachments: (atts || []).filter(function (a) { return a.kind !== 'image'; })
        .map(function (a) { return { url: a.url, name: a.name, mime: a.mime, kind: a.kind }; }),
      createdAt: Date.now()
    });
    return dispatchPayload(buildPayload(text, atts));
  }

  /** 把提交体送出去：按 worker 的流式偏好走同步 /chat 或流式 /chat/stream。 */
  function dispatchPayload(payload) {
    // 保留提交参数：一旦发生竖线乱码等渲染异常，可据此复现或调试。
    S._lastSubmitParams = JSON.parse(JSON.stringify(payload));
    S._lastSubmitParams.submittedAt = Date.now();
    if (!getWorkerStreamPref(S.worker && S.worker.id)) return submitSync(payload);
    return submitStreaming(payload);
  }

  /** 本地立即渲染用户提交信息（正常流程：点击发送即显示，无去重，不由服务端决定时机）。 */
  function renderUserMessageLocal(m) {
    if (!m || (!m.content && !(m.images && m.images.length) && !(m.attachments && m.attachments.length))) return; // 不渲染空气泡
    var wrap = renderMessage(m);
    wrap.classList.add('msg-submit');
    wrap.setAttribute('data-kind', 'submit');
    $('#chatBody').appendChild(wrap);
    S.live = null;           // 用户消息自成一笔，不并入助手 live 气泡
    // 记住本次本地提交，以便在 reset→history 周期中恢复（防止服务端帧清空后丢失）
    S._pendingSubmit = { content: m.content, images: m.images, attachments: m.attachments, createdAt: m.createdAt, sessionId: S.sessionId };
    ChatScroll.scroll();
  }

  function send() {
    if (!S.worker) return;
    ChatScroll.userLocked = false;
    var input = $('#chatInput');
    var text = (input.value || '').trim().replace(ATT_REF_RE, '').replace(/[ \t]+/g, ' ').trim();
    var atts = (S.attachments || []).slice();
    if (!text && !atts.length) { toast('请输入内容或选择文件', 'err'); return; }

    clearPlaceholder();
    input.value = '';
    S._fitInput && S._fitInput();
    refreshComposerButtons();
    clearAttachments();

    // 忙 → 只入本地队列，**一个请求都不发**（见「本地待发队列」一节）：这一轮结束后由 flushChatQueue
    // 按序推送，期间用户随时可以编辑、删除，或者点「插话」把它塞进正在跑的这一轮。
    if (S.busy) { enqueueChatQueue(text, atts); return; }
    deliver(text, atts);
  }

  /** 上传文件到服务端，返回 [{id,url,name,mime,size}]。所有模型都可用（后端不再限定图片）。 */
  function uploadFiles(files) {
    if (!files || !files.length) return Promise.resolve([]);
    var fd = new FormData();
    for (var i = 0; i < files.length; i++) fd.append('file', files[i]);
    return fetch('/api/ai/uploads', { method: 'POST', body: fd })
      .then(function (res) { return res.text(); })
      .then(function (txt) {
        var j = JSON.parse(txt);
        if (!j.ok) throw new ApiError(j.code || 'ERROR', j.message || '上传失败');
        return (j.data && j.data.items) || [];
      });
  }

  /** 正则：匹配输入框中的附件引用（[图片 N:...] 或 [文件 N:...]） */
  var ATT_REF_RE = /\[(?:图片|文件) (\d+):[^\]]*\]/g;

  /** 将附件渲染为输入框上方的视觉 chip（图标+文件名），hover 显示删除按钮。 */
  function renderAttachPreview() {
    var box = $('#attachPreview');
    if (!box) return;
    var list = S.attachments || [];
    box.innerHTML = '';
    var has = list.length > 0;
    box.hidden = !has;
    box.classList.toggle('hidden', !has);
    // 同步清理输入框中的旧引用文本
    var input = $('#chatInput');
    if (input) {
      var val = (input.value || '').trim().replace(ATT_REF_RE, '').replace(/\s{2,}/g, ' ').trim();
      input.value = val;
      S._fitInput && S._fitInput();
    }
    list.forEach(function (att, idx) {
      var isImg = att.kind === 'image';
      var chip = el('div', 'att-chip' + (isImg ? ' att-chip-img' : ' att-chip-file'));
      // 图标（SVG：图片=相框山景 / 文件=文档）
      var ico = el('span', 'att-ico');
      ico.innerHTML = isImg
        ? '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="M21 15l-5-5L5 21"/></svg>'
        : '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>';
      chip.appendChild(ico);
      // 文件名
      var name = el('span', 'att-name', att.name || (isImg ? '图片' : '文件'));
      chip.appendChild(name);
      // 删除按钮（hover 显示）
      var rm = el('button', 'att-rm', '\u00D7');
      rm.title = '移除 ' + (att.name || '');
      rm.addEventListener('click', function (e) {
        e.stopPropagation();
        S.attachments.splice(idx, 1);
        renderAttachPreview();
      });
      chip.appendChild(rm);
      chip.title = att.name || '';
      box.appendChild(chip);
    });
  }

  /** 清空已选图片（切换 worker / 发送后调用）。 */
  function clearAttachments() {
    S.attachments = [];
    S.skippedImages = [];
    renderAttachPreview();
    renderSkippedImages();
  }

  /** 渲染「被跳过的图片」持久提示行（无视觉模型选了图片时）。toast 仅作即时反馈，这里保证可见可关。 */
  function renderSkippedImages() {
    var box = $('#attachSkipped');
    if (!box) return;
    var list = S.skippedImages || [];
    box.innerHTML = '';
    if (!list.length) {
      box.hidden = true;
      box.classList.add('hidden');
      return;
    }
    box.hidden = false;
    box.classList.remove('hidden');
    var warn = el('span', 'skipped-warn', '⚠ ' + list.length + ' 张图片已跳过：当前模型无视觉能力');
    box.appendChild(warn);
    if (list.length <= 3) {
      var names = el('span', 'skipped-names', list.join('、'));
      box.appendChild(names);
    } else {
      var namesMore = el('span', 'skipped-names', list.slice(0, 3).join('、') + ' 等 ' + list.length + ' 张');
      box.appendChild(namesMore);
    }
    var rm = el('button', 'skipped-rm', '×');
    rm.title = '忽略此提示';
    rm.setAttribute('type', 'button');
    rm.addEventListener('click', function (e) {
      e.stopPropagation();
      S.skippedImages = [];
      renderSkippedImages();
    });
    box.appendChild(rm);
  }

  /** 非流式：同步 /chat，保持原逻辑。 */
  function submitSync(payload) {
    _stopRequested = false;  // 用户主动发消息：清除停止标记
    _streamDropCount = 0;
    setBusy(true);
    S.pending = (S.pending || 0) + 1;
    return api('POST', API + '/' + S.worker.id + '/chat', payload).then(function (data) {
      if (data && data.history && data.history.length) {
        if (historyCoversDom(data.history)) renderHistory(data.history);
        else log('warn', 'render', 'submitSync 跳过整帧重渲染：history 未覆盖 DOM 已有用户消息，防止丢消息');
      }
      if (data && data.success === false) toast('对话未成功：' + (data.error || '未知原因'), 'err');
      if (data && data.sessionId) { S.sessionId = data.sessionId; localStorage.setItem(LS_SESSION, data.sessionId); }
      // 聊天若由 worker 的 agent loop 画布驱动，给出可跳转的运行入口。
      if (data && data.agentLoopRunId && typeof window.openAgentLoopRun === 'function') {
        try {
          var chip = document.createElement('div');
          chip.className = 'al-run-chip';
          chip.textContent = '↳ 本次由 Agent Loop 画布驱动 · 查看运行';
          chip.title = '查看本次对话的画布运行详情';
          chip.addEventListener('click', function () { window.openAgentLoopRun(S.worker.id, data.agentLoopRunId); });
          var body = document.getElementById('chatBody');
          if (body) body.appendChild(chip);
        } catch (_) {}
      }
      return true;   // 已送到服务端（对话是否成功另说）
    }).catch(function (e) {
      if (e && e.code === 'DUPLICATE') { toast('该消息已在队列中', 'warn'); return true; }  // 服务端已有这条，别放回本地队列重投
      appendError(e.message); fail(e);
      return false;
    }).then(function (delivered) {
      S.pending = Math.max(0, (S.pending || 0) - 1);
      if (!S.pending) setBusy(false);
      loadSessions(S.sessionId, { heavy: false }).catch(function () {});
      loadPending().catch(function () {}); // 刷新去重缓存（与后端真实排队状态同步）
      return delivered !== false;
    });
  }

  /** 流式：先确保消费线程已订阅，再 POST 入队；输出由消费线程从出站总线渲染。 */
  function submitStreaming(payload) {
    _stopRequested = false;  // 用户主动发消息：清除停止标记，允许新的 SSE 连接正常工作
    _streamDropCount = 0;     // 重置断流计数
    setBusy(true);
    S.pending = (S.pending || 0) + 1;
    // 【修复】Producer 先于 Consumer：旧逻辑 ensureTail() 在 api() 之前执行，
    // consumer 向 /chat/stream 查询时任务尚未启动 → 服务端返回非 SSE → consumer 关闭。
    // 等 producer 真正触发任务后 SSE 流无人监听，导致长任务无实时渲染。
    // 新逻辑：先发送消息触发任务，再建立消费连接（此时服务端已有运行中任务，consumer 能正确接上）。
    return api('POST', API + '/' + S.worker.id + '/chat/stream', payload).then(function (data) {
      // 同步服务端返回的 sessionId（确保后续请求使用同一会话）
      if (data && data.sessionId) {
        S.sessionId = data.sessionId;
        localStorage.setItem(LS_SESSION, data.sessionId);
      }
      // Producer 成功后重建消费连接：任务已在服务端运行，consumer 可接上 SSE 流
      return ensureTail();
    }).then(function () {
      loadSessions(S.sessionId, { heavy: false }).catch(function () {});
      return true;   // 投递成功：本地队列可以把这条摘掉
    }).catch(function (e) {
      S.pending = Math.max(0, (S.pending || 0) - 1);
      if (!S.pending) setBusy(false);
      if (e && e.code === 'DUPLICATE') { toast('该消息已在队列中', 'warn'); return true; }
      var msg = e && e.message ? e.message : '提交失败';
      appendError(msg);
      toast(msg, 'err');  // 双重提示：聊天区错误气泡 + 顶部 toast，确保用户可见
      return false;
    }).then(function (delivered) {
      // 无论成功/失败，刷新 pending 去重缓存（与后端真实状态同步；DUPLICATE 被拒后自动允许重试）
      loadPending().catch(function () {});
      return delivered;
    });
  }

  /** 清除首屏占位（空会话提示），避免与真实消息混排。 */
  function clearPlaceholder() {
    var body = $('#chatBody');
    var ph = $('#chatPlaceholder');
    if (ph && ph.parentNode) ph.parentNode.removeChild(ph);
    var placeholder = body.querySelector('.placeholder');
    if (placeholder) body.removeChild(placeholder);
  }

  // ============================================================ 斜杠指令面板（/ 启动器：指令 + 技能）
  // 输入以 / 开头的词时弹出；列出内置指令与已加载技能，支持过滤、键盘导航与选择插入。
  // 指令中 clear / new 由前端直接执行，其余插入 /token（伪命令，由模型解释）；技能插入 /<技能名>。
  var SLASH_COMMANDS = [
    { cmd: 'help',   title: '帮助',     desc: '显示可用命令与用法说明' },
    { cmd: 'recap',  title: '会话总结', desc: '让助手总结当前会话要点（伪命令，由模型处理）' },
    { cmd: 'export', title: '导出会话', desc: '导出当前会话为文件（伪命令，由模型处理）' },
    { cmd: 'clear',  title: '清空会话', desc: '清空当前会话的全部消息', run: 'clear' },
    { cmd: 'new',    title: '新建会话', desc: '新建一个会话', run: 'new' },
    { cmd: 'skills', title: '列出技能', desc: '列出当前已加载的全部技能' },
    { cmd: 'tools',  title: '列出工具', desc: '列出当前 worker 可用的 function 工具' }
  ];

  var S_slash = { open: false, items: [], index: 0, wordStart: 0 };

  // ============================================================ 通用自动完成面板辅助（斜杠 / @ 共用）
  // caretWord / setPaletteIndex / open|closePaletteDom / insertTokenAtCaret / attachPaletteDelegation
  // 被下方「/ 指令」与「@ 文件」两套面板复用，消除重复实现。

  /** 取 caret 处「以 trigger 开头、且不含空格」的当前词；否则返回 inactive。 */
  function caretWord(trigger) {
    var ta = $('#chatInput');
    if (!ta) return { active: false };
    var val = ta.value;
    var pos = (ta.selectionStart != null) ? ta.selectionStart : val.length;
    var before = val.slice(0, pos);
    var sp = before.lastIndexOf(' ');
    var word = before.slice(sp + 1);
    if (word.charAt(0) === trigger && word.indexOf(' ') < 0) {
      return { active: true, query: word.slice(1), wordStart: sp + 1, wordEnd: pos };
    }
    return { active: false };
  }

  function setPaletteIndex(state, boxId, i) {
    if (!state.items.length) return;
    state.index = (i + state.items.length) % state.items.length;
    var box = $(boxId);
    if (!box) return;
    Array.prototype.forEach.call(box.querySelectorAll('.slash-item'), function (el, idx) {
      el.classList.toggle('active', idx === state.index);
    });
    var act = box.querySelector('.slash-item.active');
    if (act) act.scrollIntoView({ block: 'nearest' });
  }

  function openPaletteDom(state, boxId) {
    var box = $(boxId);
    if (box) box.hidden = false;
    state.open = true;
  }

  function closePaletteDom(state, boxId, resetFn) {
    var box = $(boxId);
    if (box) box.hidden = true;
    state.open = false;
    state.items = [];
    state.index = 0;
    if (resetFn) resetFn();
  }

  /** 把 prefix+token+空格 插入 caret 当前 trigger 词处并保留焦点（斜杠/ @ 共用）。 */
  function insertTokenAtCaret(triggerChar, prefix, token, ta) {
    var st = caretWord(triggerChar);
    var wordStart = st.active ? st.wordStart : (ta.value.lastIndexOf(triggerChar) >= 0 ? ta.value.lastIndexOf(triggerChar) : 0);
    var pos = (ta.selectionStart != null) ? ta.selectionStart : ta.value.length;
    var before = ta.value.slice(0, wordStart);
    var after = ta.value.slice(pos);
    var ins = prefix + token + ' ';
    ta.value = before + ins + after;
    var caret = (before + ins).length;
    ta.setSelectionRange(caret, caret);
    ta.focus();
    if (S._fitInput) S._fitInput();
    refreshComposerButtons();
  }

  /** 事件委托：面板只绑定一次，点击/悬停按 data-i 派发到 state.items。 */
  function attachPaletteDelegation(boxId, state, applyFn) {
    var box = $(boxId);
    if (!box || box._pb) return;
    box._pb = true;
    box.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var el = e.target.closest('.slash-item');
      if (!el) return;
      applyFn(state.items[+el.getAttribute('data-i')]);
    });
    box.addEventListener('mouseover', function (e) {
      var el = e.target.closest('.slash-item');
      if (!el) return;
      setPaletteIndex(state, boxId, +el.getAttribute('data-i'));
    });
  }

  /** 按 query 过滤：内置指令 + 已加载技能（复用 S.catSkills）。 */
  function slashBuildItems(query) {
    var q = (query || '').toLowerCase();
    var cmds = SLASH_COMMANDS.filter(function (c) {
      if (!q) return true;
      return c.cmd.toLowerCase().indexOf(q) >= 0
        || c.title.toLowerCase().indexOf(q) >= 0
        || (c.desc || '').toLowerCase().indexOf(q) >= 0;
    }).map(function (c) {
      return { kind: 'cmd', token: c.cmd, title: c.title, desc: c.desc, run: c.run };
    });
    var skills = (S.catSkills || []).filter(function (s) {
      if (!q) return true;
      return (s.name || '').toLowerCase().indexOf(q) >= 0
        || (s.label || '').toLowerCase().indexOf(q) >= 0
        || (s.desc || '').toLowerCase().indexOf(q) >= 0;
    }).map(function (s) {
      return { kind: 'skill', token: s.name, title: s.label || s.name, desc: s.desc || '' };
    });
    return cmds.concat(skills);
  }

  /** 输入框内容变化时调用：决定显示 / 隐藏面板并刷新列表。 */
  function updateSlashMenu() {
    var st = caretWord('/');
    if (!st.active) { closeSlashMenu(); return; }
    var items = slashBuildItems(st.query);
    S_slash.items = items;
    S_slash.wordStart = st.wordStart;
    S_slash.index = 0;
    if (!items.length) { closeSlashMenu(); return; }
    renderSlashMenu(items);
    openPaletteDom(S_slash, '#slashMenu');
  }

  function renderSlashMenu(items) {
    var box = $('#slashMenu');
    if (!box) return;
    if (!items.length) { box.innerHTML = '<div class="slash-empty">无匹配项</div>'; return; }
    var html = '';
    var lastKind = null;
    items.forEach(function (it, i) {
      if (it.kind !== lastKind) {
        html += '<div class="slash-group">' + (it.kind === 'cmd' ? '指令' : '技能') + '</div>';
        lastKind = it.kind;
      }
      var active = (i === S_slash.index) ? ' active' : '';
      html += '<div class="slash-item' + active + '" data-i="' + i + '">';
      html += '<span class="slash-badge slash-badge-' + it.kind + '">' + (it.kind === 'cmd' ? '指令' : '技能') + '</span>';
      html += '<div class="slash-text"><div class="slash-name">/' + escHtml(it.token) + '</div>';
      if (it.desc) html += '<div class="slash-desc">' + escHtml(it.desc) + '</div>';
      html += '</div></div>';
    });
    box.innerHTML = html;
    var act = box.querySelector('.slash-item.active');
    if (act) act.scrollIntoView({ block: 'nearest' });
  }

  function setSlashIndex(i) { setPaletteIndex(S_slash, '#slashMenu', i); }
  function slashMove(d) { setSlashIndex(S_slash.index + d); }
  function closeSlashMenu() { closePaletteDom(S_slash, '#slashMenu'); }

  /** 选中某项：clear/new 直接执行，其余把 /token + 空格插入 caret 当前 / 词处并保留焦点。 */
  function applySlash(it) {
    if (!it) return;
    if (it.run === 'clear') { closeSlashMenu(); clearChat(); return; }
    if (it.run === 'new') { closeSlashMenu(); newSession(); return; }
    var ta = $('#chatInput');
    insertTokenAtCaret('/', '/', it.token, ta);
    closeSlashMenu();
  }

  // ============================================================ @ 文件引用面板（@ 启动器：引用对话文件）
  // 输入 @ 弹出当前 worker 工作区文件列表（支持子目录下钻），选中文件插入 @<相对路径> 引用，模型/工具按工作区解析。
  var S_at = { open: false, items: [], index: 0, wordStart: 0, dir: '.', entries: null };

  function atLoadEntries(dir, cb) {
    if (!S.worker) { cb([]); return; }
    api('GET', API + '/' + S.worker.id + '/files?path=' + encodeURIComponent(dir || '.'))
      .then(function (d) { cb(d.entries || []); })
      .catch(function () { cb([]); });
  }

  function atParentDir(dir) {
    if (!dir || dir === '.' || dir === '' || dir === '/') return '.';
    var parts = String(dir).split('/');
    parts.pop();
    return parts.length ? parts.join('/') : '.';
  }

  /** caret 处「以 @ 开头、且不含空格」的当前词（复用通用 caretWord）。 */
  function atFilter(entries, q) {
    q = (q || '').toLowerCase();
    var list = (entries || []).filter(function (f) {
      if (!q) return true;
      return (f.name || '').toLowerCase().indexOf(q) >= 0
        || (f.path || '').toLowerCase().indexOf(q) >= 0;
    });
    list.sort(function (a, b) {
      if (!!a.isDir !== !!b.isDir) return a.isDir ? -1 : 1;
      return (a.name || '').localeCompare(b.name || '');
    });
    return list;
  }

  /** 输入框内容变化时调用：决定显示 / 隐藏 @ 面板并刷新列表（首次进入目录异步拉取）。 */
  function updateAtMenu() {
    var st = caretWord('@');
    if (!st.active) { closeAtMenu(); return; }
    S_at.wordStart = st.wordStart;
    S_at.index = 0;
    if (S_at.entries == null) {
      openPaletteDom(S_at, '#atMenu');
      renderAtMenu([], true);
      atLoadEntries(S_at.dir, function (entries) {
        S_at.entries = entries;
        if (!caretWord('@').active) return; // 拉取期间已失焦 / 关闭
        renderAtMenu(atFilter(entries, st.query));
      });
      return;
    }
    renderAtMenu(atFilter(S_at.entries, st.query));
    openPaletteDom(S_at, '#atMenu');
  }

  function renderAtMenu(items, loading) {
    var box = $('#atMenu');
    if (!box) return;
    if (loading && (!items || !items.length)) { box.innerHTML = '<div class="slash-empty">加载中…</div>'; return; }
    var showUp = S_at.dir !== '.' && S_at.dir !== '' && S_at.dir !== '/';
    var rows = [];
    if (showUp) rows.push({ kind: 'up', name: '..', path: atParentDir(S_at.dir), isDir: true });
    (items || []).forEach(function (f) {
      rows.push({ kind: f.isDir ? 'dir' : 'file', name: f.name, path: f.path, isDir: !!f.isDir, size: f.size, modifiedAt: f.modifiedAt });
    });
    S_at.items = rows;
    if (!rows.length) { box.innerHTML = '<div class="slash-empty">无匹配文件</div>'; return; }
    var html = '';
    rows.forEach(function (it, i) {
      var active = (i === S_at.index) ? ' active' : '';
      var badge = it.kind === 'up' ? '上级' : (it.kind === 'dir' ? '目录' : '文件');
      var bcls = it.kind === 'up' ? 'up' : (it.kind === 'dir' ? 'dir' : 'file');
      var meta = '';
      if (it.kind === 'file') {
        meta = (it.path && it.path !== it.name ? it.path + ' · ' : '') + fmtSize(it.size || 0);
        if (it.modifiedAt) meta += ' · ' + fmtTime(it.modifiedAt);
      } else if (it.kind === 'dir') {
        meta = it.path;
      } else {
        meta = atParentDir(S_at.dir);
      }
      html += '<div class="slash-item' + active + '" data-i="' + i + '">';
      html += '<span class="slash-badge slash-badge-' + bcls + '">' + badge + '</span>';
      html += '<div class="slash-text"><div class="slash-name">' + escHtml(it.name) + '</div>';
      if (meta) html += '<div class="slash-desc">' + escHtml(meta) + '</div>';
      html += '</div></div>';
    });
    box.innerHTML = html;
    var act = box.querySelector('.slash-item.active');
    if (act) act.scrollIntoView({ block: 'nearest' });
  }

  function setAtIndex(i) { setPaletteIndex(S_at, '#atMenu', i); }
  function atMove(d) { setAtIndex(S_at.index + d); }
  function closeAtMenu() { closePaletteDom(S_at, '#atMenu', function () { S_at.dir = (S.fileDir || '.'); S_at.entries = null; }); }

  /** 选中某项：目录 / 上级 下钻，文件插入 @<相对路径> 引用。 */
  function applyAtRef(it) {
    if (!it) return;
    if (it.kind === 'up' || it.isDir) { atDrill(it.path); return; }
    var ta = $('#chatInput');
    insertTokenAtCaret('@', '@', it.path, ta);
    closeAtMenu();
  }

  /** 下钻到某目录：把 caret 处的 @ 词重置为纯 @，重载该目录条目并保持面板打开。 */
  function atDrill(dirPath) {
    S_at.dir = dirPath;
    S_at.entries = null;
    var ta = $('#chatInput');
    var st = caretWord('@');
    if (st.active) {
      var pos = (ta.selectionStart != null) ? ta.selectionStart : ta.value.length;
      var before = ta.value.slice(0, st.wordStart);
      var after = ta.value.slice(pos);
      ta.value = before + '@' + after;
      var caret = (before + '@').length;
      ta.setSelectionRange(caret, caret);
      if (S._fitInput) S._fitInput();
    }
    updateAtMenu();
  }

  function pump(reader) {
    var dec = new TextDecoder('utf-8');
    var buf = '';
    var MAX_BUF = 8 * 1024 * 1024; // A4：单帧缓冲上限 8MB，超限丢弃已缓冲内容，防长会话 done 帧拖垮标签页
    function step() {
      return reader.read().then(function (r) {
        if (r.done) return null;
        _tailLastChunk = Date.now(); // 看门狗：任何分块到达即视为连接存活（含 keepalive 注释分块）
        buf += dec.decode(r.value, { stream: true });
        var idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          var frame = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          handleFrame(frame);
        }
        if (buf.length > MAX_BUF) {
          log('err', 'frame', '单帧缓冲 > 8MB，丢弃最旧一半并保留尾部待重同步');
          buf = buf.slice(buf.length - (MAX_BUF >> 1));
          S._frameOverflows = (S._frameOverflows || 0) + 1;
        }
        return step();
      });
    }
    return step();
  }

  function handleFrame(frame) {
    var name = '';
    var dataLines = [];
    frame.split('\n').forEach(function (line) {
      if (line.indexOf('event:') === 0) name = line.slice(6).trim();
      else if (line.indexOf('data:') === 0) dataLines.push(line.slice(5).trim());
      // ": xxx" 为保活注释，忽略
    });
    if (!name) return;
    var data = {};
    if (dataLines.length) {
      // P1-3：坏帧静默降级成 {} 会让该帧「看起来成功了」却什么也没做，是典型隐形故障。记缓冲留痕。
      try { data = JSON.parse(dataLines.join('\n')) || {}; }
      catch (e) { data = {}; log('err', 'frame', 'JSON 解析失败 event=' + name + ':', e && e.message); }
    }
    try {
      dispatch(name, data); // A3：单帧渲染异常不应杀死整个 pump 循环，坏帧跳过并留痕
    } catch (e) {
      log('err', 'frame', 'dispatch 失败 event=' + name + ':', e && e.message);
    }
  }

  function newLive() {
    var body = $('#chatBody');
    var wrap = el('div', 'tmsg assistant');
    var aname = assistantName();
    var who = el('div', 'who');
    var avatar = el('span', 'who-avatar wx-avatar wx-avatar-sm', aname.charAt(0).toUpperCase());
    who.appendChild(avatar);
    who.appendChild(document.createTextNode(' ' + aname));
    wrap.appendChild(who);
    // 推理：流式期间先隐藏，内容到达后转为折叠行
    var reasoningWrap = el('div', 'tool-inline');
    var rrow = el('div', 'tool-inline-row');
    var ricon = el('span', 'tool-icon');
    ricon.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 5v14M5 12h14"/></svg>';
    var rlabel = el('span', 'tool-label', '推理中...');
    // 整行可点击展开/收起，不再单独放展开箭头按钮（冗余图标）
    rrow.appendChild(ricon); rrow.appendChild(rlabel);
    var rpanel = el('div', 'tool-panel');
    rpanel.style.display = 'none';
    var rcard = el('div', 'toolcard reasoning-card');
    var rth = el('div', 'th');
    rth.appendChild(el('span', 'tname', '推理'));
    rcard.appendChild(rth);
    var rtext = el('div', 'rtext');
    rcard.appendChild(rtext);
    rpanel.appendChild(rcard);
    reasoningWrap.appendChild(rrow);
    reasoningWrap.appendChild(rpanel);
    // 点击切换
    rrow.addEventListener('click', function () {
      var visible = rpanel.style.display !== 'none';
      rpanel.style.display = visible ? 'none' : '';
      reasoningWrap.classList.toggle('expanded', !visible);
    });
    reasoningWrap.style.display = 'none';
    var bubble = el('div', 'bubble');
    wrap.appendChild(reasoningWrap);
    wrap.appendChild(bubble);
    // 本轮已报过 todo 清单的话，把步骤芯片搬到这个新气泡的尾部（实时进度只跟最新气泡）
    mountLiveSteps(wrap);
    body.appendChild(wrap);
    // 执行轨迹：把轨迹容器挂到当前助手消息内、回复气泡之前（node_run 可能早于本调用，已在 Trace 内缓冲）
    if (window.Trace && window.Trace.bindLive) { try { Trace.bindLive(wrap); } catch (e) {} }
    // 轨迹节点已就位（缓冲的 node_run 已 flush）：把缓冲的工具帧落位到「执行工具」节点名下
    flushPendingToolFrames();
    ChatScroll.scroll();  // 智能滚动：用户上翻时不强制跟手
    S._liveMountLost = false;  // 挂载点已复位：node_run 帧不必再补一次重挂（见 renderHistory 收尾）
    return { wrap: wrap, bubble: bubble, reasoning: reasoningWrap, rtext: rtext, rlabel: rlabel, text: '', tools: {}, _garbageCleared: false };
  }

  function ensureLive() {
    if (!S.live) S.live = newLive();
    return S.live;
  }

  /** 事件帧路由：把 SSE 事件分发到对应的处理器。 */
  function dispatch(name, data) {
    switch (name) {
      case 'history':   return onHistory(data);
      case 'delta':     return onDelta(data);
      case 'reasoning': return onReasoning(data);
      case 'reset':     return onReset();
      case 'error':     return onError(data);
      case 'done':      return onDone(data);
      case 'event':     return onEventFrame(data);
    }
  }

  // 生产中点刷新：服务端先下发权威历史（含已落库的用户输入与历史轮次）再重放本轮流式输出，
  // 既不与已落库 history 重复，也不会错流到别的 (worker,session)，刷新绝不丢消息。
  //
  // 防护：historyForReconnect 会截断最后一条 user 之后的 assistant（假设后续由 delta 帧重建）。
  // 当 assistant 已通过后端原地更新落库、无 delta 帧重建时，SSE history
  // 是 loadHistory 已渲染数据的子集。若直接 renderHistory 会 innerHTML='' 清掉完整数据导致丢消息。
  // 因此仅当 SSE history 数据量 > 当前 DOM 子节点数时才执行替换（SSE 数据更完整才覆盖）。
  function onHistory(data) {
    // history 帧随 reset 帧下发，reset 帧已经把「是否允许覆盖」记录到 _historyReplaceAllowed。
    // 非续连/刷新场景（正常发送新消息后服务端产出的 reset+history）禁止覆盖 DOM，
    // 否则会把本地已渲染的用户气泡或前一条助手回复清空。
    var allowed = _historyReplaceAllowed;
    _historyReplaceAllowed = false;  // 消费一次即复位
    if (data && data.history && data.history.length > 0) {
      if (!allowed) {
        log('log', 'render', 'onHistory 跳过（非续连/刷新场景，禁止覆盖 DOM）');
        return;
      }
      var body = $('#chatBody');
      // 只统计「消息级」直接子节点：.round-sep（轮次分隔）在 history 里没有对应条目，
      // 计入会让 domCount 虚高 → 权威 history 被误判为「不比 DOM 更完整」而整帧跳过 → 本轮新消息永久丢失。
      // 消息级节点共三类：.tmsg（用户/助手/评审/提示/错误气泡）、.toolcard（流式中的工具卡）、
      // .tool-inline（history 里 role=tool 的行）。嵌套的 .tool-inline（推理折叠行/提示详情）不计，故用子选择器。
      var domCount = document.querySelectorAll('#chatBody > .tmsg, #chatBody > .toolcard, #chatBody > .tool-inline').length;
      if (domCount > 0 && data.history.length <= domCount) {
        log('log', 'render', 'onHistory 跳过（DOM已有', domCount, '条 ≥ SSE history', data.history.length, '条，防止截断覆盖）');
        return;
      }
      // 安全网：即便数量占优，也要确认不会丢消息（DONE/reset 帧的 history 可能因 session 取数错误而缺消息）
      if (!historyCoversDom(data.history)) {
        log('warn', 'render', 'onHistory 跳过整帧重渲染：history 未覆盖 DOM 已有用户消息，防止丢消息（点 worker 刷新可恢复）');
        return;
      }
      renderHistory(data.history);
    }
  }

  // 内容归一化：仅裁「整条消息级」的首位空白/首空行；整体仅空白时返回 ''（避免空气泡）。
  // 注意：绝不对单帧 delta 内部做裁剪，以免破坏流式与代码块边界；真实内容到达后 /^\\s+/ 即 no-op。
  function normalizeContent(text) {
    var s = String(text == null ? '' : text);
    return s.replace(/^\s+/, '');
  }

  function onDelta(data) {
    // 模型节点（画布）的流式产出：归位到「模型思考」轨迹节点名下（中间过程），
    // 最终答复节点则仍走气泡。后端已在 delta 帧打上 nodeType/nodeId/step 标签；
    // step 为该节点本次执行轮次，用 nodeId#step 复合键唯一定位，多轮反射循环互不串写。
    if (data && data.nodeType === 'model' && data.nodeId && window.Trace) {
      var isFinal = window.Trace.isFinalAnswerMode && window.Trace.isFinalAnswerMode();
      if (!isFinal) {
        var mkey = data.nodeId + '#' + (data.step != null ? data.step : 0);
        window.Trace.appendModelOutput(mkey, data.text || '');
        return;
      }
      // 最终答复节点：继续下方气泡渲染逻辑
    }
    var lv = ensureLive();
    lv.text += (data.text || '');
    lv.text = normalizeContent(lv.text);   // 流式累积中持续裁首位空白，真实内容到达后即不再触发
    if (!lv.text) { ChatScroll.scroll(); return; }  // 纯空白帧：不落空气泡
    // 快路径：纯文本（无 markdown 标记）直接用 textContent，避免每帧全量重解析 md()（长回复 O(n²)）
    if (!hasMd(lv.text)) {
      lv._mdQueued = false;  // 文本已同步覆盖，挂起的 md 渲染不再需要
      lv.bubble.textContent = lv.text;
    } else if (!lv._mdQueued) {
      // 慢路径按帧合并：高频 delta 只排一次 rAF，避免每帧全量 md() 重解析
      lv._mdQueued = true;
      requestAnimationFrame(function () {
        lv._mdQueued = false;
        if (S.live !== lv || !lv.text) return;  // done/切会话后 live 已回收，不写游离节点
        lv.bubble.innerHTML = md(lv.text);
        ChatScroll.scroll();
      });
    }
    ChatScroll.scroll();  // 流式文本：智能滚动
    requestCtxUsageRefresh();  // 上下文用量实时刷新（节流）
  }

  // 检测模型输出是否为无意义乱码：长串重复标点/符号/空白，几乎没有字母/数字/中文。
  // 长度 ≥20 且有意义字符（字母/数字/CJK）占比 <10% 时判定为乱码，可覆盖竖线、感叹号、
  // 连字符、等号等后端量化模型常见的「中断残骸」。
  function isModelGarbageText(text) {
    var s = String(text || '');
    if (s.length < 20) return false;
    var meaningful = s.replace(/[^a-zA-Z0-9\u4e00-\u9fa5]/g, '').length;
    return meaningful / s.length < 0.1;
  }

  function onReasoning(data) {
    var l2 = ensureLive();
    // 本轮已经命中过乱码并清空：后续 reasoning 增量大概率仍是乱码残骸，直接丢弃，
    // 避免清空后下一个 chunk 又把竖线/感叹号重新填回来。
    if (l2._garbageCleared) return;
    l2.reasoning.style.display = '';
    l2.rtext.textContent += (data.text || '');
    l2.rtext.textContent = normalizeContent(l2.rtext.textContent);  // 仅裁首位空白，保留推理过程内部格式
    // 模型乱码检测：一旦捕获到连续无意义字符，立即保存提交参数并中断当前 reasoning 渲染，
    // 避免用户看到满屏竖线/感叹号；同时给出可展开的错误提示与复现入口。
    if (isModelGarbageText(l2.rtext.textContent)) {
      l2._garbageCleared = true;
      var captured = {
        type: 'model_garbage',
        time: Date.now(),
        preview: l2.rtext.textContent.slice(0, 200),
        submitParams: S._lastSubmitParams || null
      };
      S._debugCapture = captured;
      try { localStorage.setItem('mowen.debug.capture', JSON.stringify(captured)); } catch (e) {}
      log('warn', 'render', '检测到模型乱码，已保存提交参数:', captured.preview.slice(0, 80));
      // 清空乱码残骸，改为异常提示
      l2.rtext.textContent = '';
      l2.rlabel.textContent = '推理异常（乱码）';
      l2.reasoning.classList.add('reasoning-abnormal');
      var tip = el('div', 'reasoning-abnormal-tip', '⚠️ 模型输出异常（无意义乱码），已保留提交参数。可点击任务项上的 🐛 调试图标复现。');
      l2.rtext.appendChild(tip);
      ChatScroll.scroll();
      return;
    }
    // 更新摘要标签
    if (l2.rlabel) {
      var preview = l2.rtext.textContent.length > 80 ? l2.rtext.textContent.slice(0, 77) + '...' : l2.rtext.textContent;
      l2.rlabel.textContent = '推理 ' + preview.replace(/\s+/g, ' ').trim();
    }
    ChatScroll.scroll();  // 推理过程：智能滚动
    requestCtxUsageRefresh();  // 上下文用量实时刷新（节流）
  }

  // 服务端告知「正在生产中、请清空并以缓冲重建当前这一轮」：避免与已落库 history 重复
  function onReset() {
    var wasResuming = S._resuming;   // 本次是否是「刷新/切会话后的续连」
    _historyReplaceAllowed = wasResuming; // 仅续连/刷新场景才允许后续 history 帧覆盖 DOM；正常发送时不允许。
    S._resuming = false;
    _streamDropCount = 0;           // 收到 reset 帧：重连成功且服务端确在生产，重置断流计数
    setBusy(true);                  // 复用标准 busy 入口：更新 worker 列表动画 + 启动轮询
    log('log', 'render', 'onReset: wasResuming=', wasResuming, '不清空DOM(重构后)');
    // 【重构】不再主动清空 DOM！
    // 旧逻辑问题：reset 帧到达时立即 clearChatBody()，但 history 帧尚未到达 → 空白窗口。
    // 后续修复（_pendingResetClear 延迟清空）仍有竞态窗口。
    // 新逻辑：loadHistory 已在 resumeStream 之前完成，DOM 必定已有 DB 历史。
    // reset 帧仅设置状态标志，由后续 history 帧触发 renderHistory 原子替换（无缝）。
    // 若 history 帧永远不到达（极端异常），DOM 保留 loadHistory 的数据，用户至少能看到历史。
    // 注意：续连时【不再】清空 S._pendingSubmit —— 本地乐观渲染的用户消息（空闲时 send 路径）
    // 需要它作为「renderHistory 清空 DOM 后」的恢复锚点。切换会话的清理由 resetChatState 负责，
    // 跨会话泄漏由 maybeRestorePendingSubmit 的 sessionId 校验拦截，此处多此一举只会让刚提交的
    // 用户消息在 history 重建时永久丢失（表现为「清了渲染框却没渲染我发的数据」）。
    S.live = null;
    pendingToolCards = {};
    pendingToolFrames = [];  // 重连重建：缓冲的工具帧随历史重渲染作废（结果已在轨迹节点 trace_output 里）
    // 续连且确有任务在跑：自动拉起「消息队列」面板（含内嵌正在执行），恢复脉冲动画
    if (wasResuming) {
      var psec = document.querySelector('.dock-acc-section[data-acc="pending"]');
      if (psec) {
        // 全局手风琴：收起所有其他 section
        var allSecs = document.querySelectorAll('.dock-acc-section');
        for (var i = 0; i < allSecs.length; i++) {
          if (allSecs[i] === psec) continue;
          allSecs[i].classList.add('collapsed');
        }
        psec.classList.remove('collapsed');
        localStorage.setItem(LS_DOCK, 'pending');
      }
    }
  }

  // 出错：本任务结束，pending 减一；归零才解除 busy（队列中仍有任务则保持）
  function onError(data) {
    S.pending = Math.max(0, (S.pending || 0) - 1);
    if (!S.pending) { setBusy(false); _lastDoneTs = Date.now(); }
    appendError(data.message || '对话出错');
  }

  // 一轮结束：pending 减一；归零才解除 busy（队列中仍有排队任务则保持生成态）
  function onDone(data) {
    if (window.Trace) Trace.finish();  // 收尾执行轨迹 banner（卡片保留为归档）
    S.pending = Math.max(0, (S.pending || 0) - 1);
    if (!S.pending) {
      setBusy(false); // 内部会清 S.reviewing
      _lastDoneTs = Date.now(); // 标记内容流 done 帧时间，冷却期内状态流不覆盖
    }
    finishLive(data);
    loadSessionTasks().catch(function () {}); // 任务完成（含 done/stopped/cancelled）后刷新会话任务列表
    // 逐轮明细 modal 不自动刷新（会冲掉用户手动折叠态），由标题栏 ⟳ 按钮手动刷新。
  }

  function onEventFrame(data) {
    var ev = data.event || '';
    if (ev === 'tool_start') { toolStart(data); return; }
    if (ev === 'tool_end') { toolEnd(data); return; }
    // 执行轨迹（Reflection Graph Trace）：节点进入/结束 + 条件分支命中。
    // 逐轮明细 modal 不自动刷新，轨迹事件只驱动左侧执行轨迹。
    if (ev === 'node_run') {
      if (window.Trace) {
        // 挂载点曾被历史重建抹掉（S._liveMountLost）：本轮接下来可能只剩纯工具节点，既没有
        // round 也没有 delta 帧，缓冲就永远没人 flush。node_run 是这条链上唯一还在来的帧，
        // 由它补一次重挂。正常运行期首节点不触发此分支（那时标记为假），不会打乱按轮对齐。
        if (S._liveMountLost && !S.live) openRoundMessage();
        Trace.onNodeRun(data);
      }
      return;
    }
    if (ev === 'edge_taken') { if (window.Trace) Trace.onEdgeTaken(data); return; }
    if (ev === 'round') { roundSep(data); return; }
    if (ev === 'error') { appendError(data.message || data.text || '对话出错'); return; }
    if (ev === 'notice') { appendNotice(data, data.text || '', data.detail || ''); return; }
    // 护栏检测通知：文本空转 / 工具停滞 —— 渲染为带样式的系统告警气泡（不再只写后端日志）
    if (ev === 'text_loop_warning') { appendGuard('warn', data.message || '文本空转预警'); return; }
    if (ev === 'text_loop_abort') { appendGuard('abort', data.message || '文本空转已终止'); return; }
    if (ev === 'stagnation_warning') { appendGuard('warn', data.message || '工具停滞预警'); return; }
    if (ev === 'stagnation_abort') { appendGuard('abort', data.message || '工具停滞已终止'); return; }
    if (ev === 'stagnation_paused') { appendGuard('paused', data.message || '工具已暂停'); return; }
    // user_msg 帧：服务端在「开始处理某任务」时下发的提交信息（需求 8.6）。
    //   - source=user（我发的）：点击发送时已本地渲染过，这里跳过，避免重复气泡；
    //   - source=reviewer（评审员反馈）：本地从未渲染过，必须靠本帧出现。
    //     早期实现把整类 user_msg 帧一律丢弃，导致评审反馈在消息流里凭空消失——
    //     用户看到的正是「我发的那条消息被评审内容顶掉了」。
    if (ev === 'user_msg') { onUserMsgFrame(data); return; }
    // tool_delta 等暂不渲染
    //    // trace_ready 事件不再发出（一级调用追踪面板已删除）。
    // round_ready：逐轮明细 modal 改为纯手动刷新，这里只消费事件不拉取。
    if (ev === 'round_ready') { return; }
    // 评审阶段级可见（P0-1）：review_start 渲染「正在审查」气泡，review_done/review_error 把它原地
    // 更新为结束态。评审过程（评审员思考 / 工具调用）一律不下发、不渲染；审查结论也不写
    // 「通过 / 未通过」判定——有改进意见时，意见本身会作为评审员消息出现在下方。
    if (ev === 'review_start') { onReviewStartFrame(data); return; }
    if (ev === 'review_done' || ev === 'review_error') { onReviewDoneFrame(data, ev); return; }
  }

  // 评审阶段级可见：渲染「🔍 正在审查…」系统气泡（按 taskId 标记，供 review_done 原地更新）。
  // 评审过程（评审员的思考 / 工具调用）一律不下发、不渲染，聊天区在审查期间只有这一条状态消息。
  function onReviewStartFrame(data) {
    var taskId = (data && data.taskId) || '';
    var body = $('#chatBody');
    if (!body) return;
    var wrap = el('div', 'tmsg review');
    if (taskId) wrap.setAttribute('data-review-task', taskId);
    wrap.appendChild(el('div', 'bubble', '🔍 正在审查…'));
    body.appendChild(wrap);
    S.live = null;
    ChatScroll.scroll();
  }

  // 评审阶段级可见：处理 review_done / review_error。
  //
  // 【形态红线】聊天区只渲染「正在审查」这一条状态消息，绝不下发「通过 / 未通过」这类判定套话：
  //   - 调用失败（error）才是真正需人介入的，保留告警并指向委员会面板；
  //   - 其余终态（approved / exhausted）与「发回续改（revising）」一律只把「正在审查」气泡从
  //     聊天区移除——结论对聊天区没有信息量：有改进意见 → 意见本身作为评审员消息出现在下方，
  //     无改进意见 → 什么都不该说。
  function onReviewDoneFrame(data, ev) {
    var taskId = (data && data.taskId) || '';
    var decision = (data && data.decision) || '';
    var body = $('#chatBody');
    if (!body) return;
    if (decision === 'error') {
      // 仅调用失败保留聊天区告警（需人介入）。
      var text = '⚠️ 审查调用失败，详见委员会面板';
      var cls = 'tmsg review error';
      var existing = null;
      if (taskId) {
        var nodes = body.querySelectorAll('.tmsg.review');
        for (var i = 0; i < nodes.length; i++) {
          if (nodes[i].getAttribute('data-review-task') === taskId) { existing = nodes[i]; break; }
        }
      }
      if (existing) {
        var b = existing.querySelector('.bubble');
        if (b) b.textContent = text;
        existing.className = cls;
        ChatScroll.scroll();
        return;
      }
      var wrap = el('div', cls);
      if (taskId) wrap.setAttribute('data-review-task', taskId);
      wrap.appendChild(el('div', 'bubble', text));
      body.appendChild(wrap);
      S.live = null;
      ChatScroll.scroll();
      return;
    }
    // 非 error：把本 task 的「正在审查」气泡从聊天区移除（若存在），不写任何结论。
    if (taskId) {
      var ns = body.querySelectorAll('.tmsg.review');
      for (var j = 0; j < ns.length; j++) {
        if (ns[j].getAttribute('data-review-task') === taskId) {
          if (ns[j].parentNode) ns[j].parentNode.removeChild(ns[j]);
          break;
        }
      }
    }
  }

  // 已渲染过的评审员反馈任务（taskId → true），供 user_msg 帧幂等去重：
  // 断线重连或重复下发时同一子任务只渲染一次气泡。历史重建时随 renderHistory 清空。
  var _renderedReviewerTasks = {};
  // 同源+同内容去重表（sourceName + 归一化内容 → true）：DB 历史不含 task_id 列，
  // 看门狗重连后 reset+history 已从 DB 重建含本评审气泡，缓冲重放会再发一次 user_msg 帧，
  // 用「同源+同内容」兜底去重，避免重复气泡（taskId 去重覆盖同连接内场景，本表覆盖跨重连场景）。
  var _renderedReviewerContent = {};

  /**
   * 处理服务端下发的 user_msg 帧（需求 8.6）。
   * 只渲染评审员反馈（source=reviewer）；我发的消息在点击发送时已本地渲染，此处跳过避免重复。
   */
  // 跨重连兜底去重：renderHistory（history 帧）会重置 _renderedReviewerContent / _renderedReviewerTasks，
  // 但 history 帧已把评审反馈气泡渲染进 DOM。若此时缓冲重放又下发同一 user_msg 帧，仅靠内存表无法去重，
  // 故用「DOM 中是否已存在同 taskId / 同内容同源的评审反馈气泡」兜底，避免重连出现重复反馈气泡（P1-1）。
  // 比对用「首行(结论)」而非全文：renderMessage 会把 "- 文件:行" findings 渲染掉项目符号，
  // 导致缓冲帧原始内容(含 "\n- ")与已渲染 textContent(无 "- ")无法做整串子串匹配；首行结论渲染前后一致，稳定。
  function domHasReviewerFeedback(taskId, norm) {
    var nodes = document.querySelectorAll('#chatBody .tmsg');
    var firstLine = norm ? norm.split('\n')[0].replace(/\s+/g, '') : '';
    for (var i = 0; i < nodes.length; i++) {
      if (taskId && nodes[i].getAttribute('data-task-id') === taskId) return true;
      if (firstLine && (nodes[i].textContent || '').replace(/\s+/g, '').indexOf(firstLine) >= 0 &&
          nodes[i].querySelector && nodes[i].querySelector('.msg-src-tag')) return true;
    }
    return false;
  }

  /** 当前 DOM 中是否已存在与给定文本相同的用户气泡（用于去重，避免重复渲染）。 */
  function domHasUserBubble(text) {
    if (!text) return false;
    var bubbles = document.querySelectorAll('#chatBody .tmsg.user .bubble');
    for (var i = 0; i < bubbles.length; i++) {
      if ((bubbles[i].textContent || '').indexOf(text) >= 0) return true;
    }
    return false;
  }

  /** 当前 DOM 中是否已存在带指定 taskId 的「我发的」用户气泡（taskId 级去重兜底）。 */
  function domHasUserBubbleByTaskId(taskId) {
    if (!taskId) return false;
    var nodes = document.querySelectorAll('#chatBody .tmsg.user[data-task-id]');
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].getAttribute('data-task-id') === taskId) return true;
    }
    return false;
  }

  /**
   * 本地暂存的提交与服务端下发的 user_msg 帧是否为「同一条」。
   * 必须比对内容而不是比对 sessionId：同一会话里可以同时有好几条用户话 ——
   * 「本轮乐观提交的原文」还挂在 S._pendingSubmit 上时，插话帧带着**同一个 sessionId** 到达，
   * 按 sessionId 粗判会把插话气泡当成重复而永久漏渲染。
   */
  function samePendingSubmit(p, m) {
    if (!p || !m) return false;
    if (normalizeContent(p.content || '') !== normalizeContent(m.content || '')) return false;
    if (((p.images && p.images.length) || 0) !== ((m.images && m.images.length) || 0)) return false;
    if (((p.attachments && p.attachments.length) || 0) !== ((m.attachments && m.attachments.length) || 0)) return false;
    return true;
  }

  /**
   * 渲染一条「用户」气泡（不含本地暂存逻辑）。
   * isLocal=true 表示本地点击发送（需写入 S._pendingSubmit 供续连恢复）；
   * isLocal=false 表示来自服务端 user_msg 帧（续连/系统代发的自规划任务），仅渲染、不污染暂存态。
   */
  function renderUserBubble(m, isLocal) {
    var content = normalizeContent(m.content || '');
    if (!content && !(m.images && m.images.length) && !(m.attachments && m.attachments.length)) return;
    var wrap = renderMessage({
      role: 'user',
      content: m.content || '',
      images: m.images || [],
      attachments: m.attachments || [],
      createdAt: m.createdAt || Date.now(),
      kind: 'submit'
    });
    wrap.classList.add('msg-submit');
    wrap.setAttribute('data-kind', 'submit');
    if (m.taskId) wrap.setAttribute('data-task-id', m.taskId);
    $('#chatBody').appendChild(wrap);
    S.live = null;   // 用户消息自成一笔，不并入助手 live 气泡
    if (isLocal) {
      S._pendingSubmit = {
        content: m.content, images: m.images, attachments: m.attachments,
        createdAt: m.createdAt, sessionId: S.sessionId
      };
    }
    ChatScroll.scroll();
  }

  function onUserMsgFrame(data) {
    var m = data && data.message ? data.message : null;
    if (!m) return;
    var isReviewer = (m.source || 'user') === 'reviewer';
    var content = normalizeContent(m.content || '');

    // 我发的消息：本地点击发送（send 路径）通常已渲染。
    // 若 S._pendingSubmit 存在说明本地刚发过，由 renderHistory/maybeRestorePendingSubmit 接管，
    // 本帧不再渲染（避免与历史重建/恢复路径产生重复气泡）。
    if (!isReviewer) {
      // 我发的消息：本地点击发送（send 路径）通常已渲染；以下按优先级去重，避免重复气泡：
      // 0) 本地乐观渲染暂存（S._pendingSubmit）——必须与本帧内容一致才算命中：
      //    插话帧带着同一 sessionId 在流式中到达，而暂存里还是本轮最初的原文，按会话粗判会把插话漏掉；
      // 1) taskId 级：history 重建或已渲染气泡已带 data-task-id（覆盖图片/附件等 content 为空场景）；
      // 2) 文本兜底：content 子串匹配（taskId 缺失时的最后防线）。
      if (S._pendingSubmit && S._pendingSubmit.sessionId === S.sessionId &&
          samePendingSubmit(S._pendingSubmit, m)) return;
      if (m.taskId && domHasUserBubbleByTaskId(m.taskId)) return;
      if (content && domHasUserBubble(content)) return;
      renderUserBubble(m, false);
      return;
    }

    var taskId = m.taskId || '';
    if (taskId && _renderedReviewerTasks[taskId]) return;
    // 同源+同内容兜底去重：看门狗重连后 reset+history 已重建本气泡，缓冲重放再发时按内容跳过。
    var contentKey = (m.sourceName || '') + '\u0001' + content;
    if (_renderedReviewerContent[contentKey]) return;
    // 跨重连 DOM 兜底：history 帧已渲染同内容气泡（且重置了内存去重表），重放再发时按 DOM 存在性跳过。
    if (domHasReviewerFeedback(taskId, content)) return;
    if (taskId) _renderedReviewerTasks[taskId] = true;
    _renderedReviewerContent[contentKey] = true;
    var body = $('#chatBody');
    if (!body) return;
    var wrap = renderMessage({
      role: 'user',
      content: m.content || '',
      source: 'reviewer',
      sourceName: m.sourceName || '',
      createdAt: m.createdAt || Date.now(),
      kind: 'submit'
    });
    wrap.classList.add('msg-submit');
    wrap.setAttribute('data-kind', 'submit');
    if (taskId) wrap.setAttribute('data-task-id', taskId);
    body.appendChild(wrap);
    S.live = null;   // 评审反馈自成一笔，不并入助手 live 气泡
    ChatScroll.scroll();
  }

  function toolStart(d) {
    var body = $('#chatBody');
    var name = d.name || 'tool';
    var argsStr = d.args ? (typeof d.args === 'string' ? d.args : JSON.stringify(d.args)) : '';
    // todo_write 帧顺带驱动本轮的步骤芯片：清单是整表提交，直接以最新一张为准。
    if (name === 'todo_write') refreshLiveSteps(todosFromToolArgs(argsStr));

    // agent loop 实时轨迹：把工具结果折叠到「执行工具」节点名下，不再作为独立卡片平铺。
    var nest = window.Trace && window.Trace.currentToolNest ? window.Trace.currentToolNest() : null;
    var key = d.id || name;
    // 画布任务但轨迹容器未就绪（首个 live 创建前 / 轮次边界 finish 之后 / 重连重放窗口）：
    // 此时 nest 必为 null，直接落 body 会孤儿化 —— 与 node_run 同策略先缓冲，bindLive 时按序 flush。
    // 判据用「本会话已出现过轨迹事件」(hasTraceActivity)：非画布任务永远不会有 node_run，保持 body 平铺回退。
    if (!nest && window.Trace && window.Trace.hasTraceActivity && window.Trace.hasTraceActivity()) {
      pendingToolFrames.push({ kind: 'tool_start', d: d });
      if (pendingToolFrames.length > 100) pendingToolFrames.shift();  // 有界防泄漏
      if (S.live) S.live = null;   // 与正常路径一致：工具执行后模型继续输出时另起新气泡
      return;
    }
    var card = el('div', 'toolcard');
    var th = el('div', 'th');
    th.appendChild(el('span', 'tname', name));
    th.appendChild(el('span', 'tstate', '执行中…'));
    card.appendChild(th);
    // todo_write 参数即完整 todos JSON，已在「AI自主规划列表」dock 展示，聊天区不展开刷屏（仍显示结果行）。
    if (argsStr && name !== 'todo_write') card.appendChild(pre('targs', argsStr));

    if (nest) {
      var summary = buildToolSummary(name, argsStr || name);
      var inline = buildCollapsibleInline(summary, card, name);
      // 极简模式：工具调用默认收起，只显示一行摘要；点击行可展开查看参数/结果卡
      nest.appendChild(inline);
      pendingToolCards[key] = { card: card, inline: inline, inTrace: true };
    } else {
      body.appendChild(card);
      pendingToolCards[key] = { card: card, inTrace: false };
    }
    // 工具执行后模型还会继续输出：结束当前气泡，后续 delta 建新气泡
    if (S.live) S.live = null;
    ChatScroll.scroll();  // 工具开始：智能滚动
  }

  function toolEnd(d) {
    var key = d.id || d.name;
    // 对应的 tool_start 还在缓冲队列里（未 flush、无卡片）：把 end 一并入队，flush 时按序配对。
    for (var qi = 0; qi < pendingToolFrames.length; qi++) {
      if (pendingToolFrames[qi].kind === 'tool_start' &&
          ((pendingToolFrames[qi].d.id || pendingToolFrames[qi].d.name || 'tool') === key)) {
        pendingToolFrames.push({ kind: 'tool_end', d: d });
        return;
      }
    }
    var pt = pendingToolCards[key] || null;
    var card = pt ? pt.card : null;
    // 兜底：映射未命中（如历史卡片/非 trace 场景）时按 DOM 倒序匹配同名「执行中…」卡片
    if (!card) {
      var cards = $('#chatBody').querySelectorAll('.toolcard');
      for (var i = cards.length - 1; i >= 0; i--) {
        var nm = cards[i].querySelector('.tname');
        if (nm && nm.textContent === (d.name || '') && cards[i].querySelector('.tstate').textContent === '执行中…') { card = cards[i]; break; }
      }
    }
    if (!card) return;
    delete pendingToolCards[key];
    card.className = 'toolcard ' + (d.ok === false ? 'fail' : 'ok');
    card.querySelector('.tstate').textContent = (d.ok === false ? '失败' : '完成') + (d.ms ? ' · ' + d.ms + 'ms' : '');
    var out = d.result !== undefined ? d.result : d.output;
    card.appendChild(pre(null, out || ''));
    // trace 内挂时：同步更新折叠行摘要，并随工具完成自动收起（节点折叠后结果一并隐藏）。
    if (pt && pt.inline) {
      var label = pt.inline.querySelector('.tool-label');
      if (label) label.textContent = buildToolSummary(d.name || 'tool', out || '');
      var panel = pt.inline.querySelector('.tool-panel');
      var expander = pt.inline.querySelector('.tool-expand');
      if (panel) panel.style.display = 'none';
      if (expander) { expander.style.transform = ''; expander.title = '展开'; }
      pt.inline.classList.remove('expanded');
    }
    ChatScroll.scroll();  // 工具结束：智能滚动
  }

  // flushPendingToolFrames 把缓冲的工具帧按序重放：bindLive 已 flush 轨迹节点事件，
  // 此时 currentToolNest 必能命中「执行工具」节点（running 优先，否则回退最近一次创建的），
  // 工具卡随之挂进节点名下的 .trace-nest，与实时路径同构。任务终止仍未 flush 的帧直接丢弃
  // （工具结果已由 trace_recorder 落库为节点 trace_output，节点展开可见，无需补卡）。
  function flushPendingToolFrames() {
    if (!pendingToolFrames.length) return;
    var q = pendingToolFrames;
    pendingToolFrames = [];
    for (var i = 0; i < q.length; i++) {
      try {
        if (q[i].kind === 'tool_start') toolStart(q[i].d);
        else toolEnd(q[i].d);
      } catch (e) { log('warn', 'render', 'flushPendingToolFrames 异常', e); }
    }
    ChatScroll.scroll();
  }

  // 判断 trace modal 是否处于打开状态且有查询条件
  function _rtSessionId() {
    return $('#traceModal') && $('#traceModal').classList.contains('active') ? (S._rtSessionId || '') : '';
  }

  // 手动刷新逐轮明细：先记录当前折叠态，拉取后原样恢复（刷新不再冲掉手动折叠）。
  function manualTraceRefresh() {
    if (!_rtSessionId()) return;
    S._rtOpenState = collectRtOpenState();
    loadRoundTraces(S._rtSessionId, S._rtTraceId, S._rtTaskId);
  }

  // 收集当前弹窗的展开态：顶层节点（data-nrid）+ 各级 section（节点 key + 标题）。
  function collectRtOpenState() {
    var open = { nodes: {}, secs: {} };
    var list = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
    for (var i = 0; i < list.length; i++) {
      var n = list[i];
      var key = n.getAttribute('data-nrid');
      if (!key) continue;
      var b = n.querySelector('.rt-node-tree-body');
      var nodeOpen = b && b.style.display !== 'none';
      if (nodeOpen) open.nodes[key] = true;
      var secs = n.querySelectorAll('.rt-node-section');
      for (var si = 0; si < secs.length; si++) {
        var st = secs[si].querySelector('.rt-node-section-title');
        var sbody = secs[si].querySelector('.rt-node-section-body');
        if (st && sbody && sbody.style.display !== 'none') open.secs[key + '|' + st.textContent] = true;
        var subs = secs[si].querySelectorAll('.rt-node-subsection');
        for (var ui = 0; ui < subs.length; ui++) {
          var ut = subs[ui].querySelector('.rt-node-subsection-title');
          var ubody = subs[ui].querySelector('.rt-node-subsection-body');
          if (ut && ubody && ubody.style.display !== 'none' && st) {
            open.secs[key + '|' + st.textContent + '|' + ut.textContent] = true;
          }
        }
      }
    }
    return open;
  }

  // 恢复折叠态（manualTraceRefresh 拉取后调用；无记录时走默认首节点展开）。
  function restoreRtOpenState(open) {
    if (!open) return false;
    var list = document.querySelectorAll('#roundTraceList .rt-node-tree-node');
    for (var i = 0; i < list.length; i++) {
      var n = list[i];
      var key = n.getAttribute('data-nrid');
      if (!key) continue;
      var b = n.querySelector('.rt-node-tree-body');
      var arrow = n.querySelector('.rt-node-tree-arrow');
      var show = !!open.nodes[key];
      if (b) b.style.display = show ? '' : 'none';
      if (arrow) arrow.textContent = show ? '▼' : '▶';
      var secs = n.querySelectorAll('.rt-node-section');
      for (var si = 0; si < secs.length; si++) {
        var st = secs[si].querySelector('.rt-node-section-title');
        var sbody = secs[si].querySelector('.rt-node-section-body');
        var sarrow = secs[si].querySelector('.rt-node-section-arrow');
        var sshow = !!(st && open.secs[key + '|' + st.textContent]);
        if (sbody) sbody.style.display = sshow ? 'block' : 'none';
        if (sarrow) sarrow.textContent = sshow ? '▼' : '▶';
        var subs = secs[si].querySelectorAll('.rt-node-subsection');
        for (var ui = 0; ui < subs.length; ui++) {
          var ut = subs[ui].querySelector('.rt-node-subsection-title');
          var ubody = subs[ui].querySelector('.rt-node-subsection-body');
          var uarrow = subs[ui].querySelector('.rt-node-subsection-arrow');
          var ushow = !!(ut && st && open.secs[key + '|' + st.textContent + '|' + ut.textContent]);
          if (ubody) ubody.style.display = ushow ? 'block' : 'none';
          if (uarrow) uarrow.textContent = ushow ? '▼' : '▶';
        }
      }
    }
    return true;
  }

  // 打开「逐轮明细」modal。
  // 唯一公开入口：顶部工具栏按钮（sessionId 视角）+ 任务列表每行的「明细」按钮（taskId 视角）。
  // 行为：
  //   1) 把当前会话写入 S._rtSessionId（_rtSessionId() 自动拿 modal active 状态判断是否触发 round 自动刷新）
  //   2) 标题写当前 sessionId 末段（任务视角追加任务文本预览）
  //   3) 立即调 loadRoundTraces(sessionId, '', taskId) 拉一遍当前快照
  //   4) 显示 modal（active 类）
  function openTraceModal(taskId, taskLabel) {
    if (!S.worker) { toast('请先选择 worker', 'warn'); return; }
    if (!S.sessionId) { toast('当前会话为空', 'warn'); return; }
    var sessionId = S.sessionId;
    var shortId = sessionId.length > 14 ? sessionId.slice(0, 14) + '…' : sessionId;
    $('#traceTitle').textContent = '逐轮明细 · ' + shortId +
      (taskId && taskLabel ? ' · ' + taskLabel : '');
    S._rtSessionId = sessionId;
    S._rtTraceId = '';
    S._rtTaskId = taskId || '';
    $('#traceModal').classList.add('active');
    loadRoundTraces(sessionId, '', S._rtTaskId);
  }

  function roundSep(d) {
    var round = d && d.round ? Number(d.round) : 0;
    // 第 1 轮不画分隔线，但同样要立即开本轮消息（见下方 openRoundMessage 根因说明）。
    if (!round || round <= 1) {
      if (round === 1) openRoundMessage();
      return;
    }
    // 与上一轮的执行轨迹解绑：DONE 帧被后端 hold 到任务最终才下发，round 事件到来时
    // Trace 仍指向旧 live wrap；若不 finish，后续 node_run 会错画进上一轮轨迹。
    // 注意：引擎对入口节点的 node_run 先于本 round 帧下发，且该帧自带 round —— Trace 的
    // 「新一轮边界检测」（帧的 round 超过当前块轮号）已先行 finish 解绑，此处 finish 幂等
    // （已解绑则保留缓冲），仅作为 round 帧先到的兜底。
    if (window.Trace && window.Trace.finish) Trace.finish();
    S.live = null;
    openRoundMessage();
    // 分隔线必须紧贴本轮消息**之前**：openRoundMessage 可能复用「先于 round 帧被文本帧创建」
    // 的本轮消息（重连重放/乱序窗口），若把分隔线 append 到容器尾，它会落到本轮消息之后——
    // 视觉上分隔线错位一轮（「第 2 轮」出现在第 2 轮消息后面）。故插到本轮消息元素之前。
    var body = $('#chatBody');
    var sep = el('div', 'round-sep');
    sep.appendChild(el('span', null, '第 ' + round + ' / ' + (d.max || '?') + ' 轮'));
    var liveEl = S.live && S.live.wrap && S.live.wrap.parentNode === body ? S.live.wrap : null;
    if (liveEl) body.insertBefore(sep, liveEl);
    else body.appendChild(sep);
    ChatScroll.scroll();  // 轮次分隔：智能滚动
    // 逐轮明细 modal 不自动刷新（手动 ⟳ 按钮负责）。
  }

  // openRoundMessage：轮次边界处立即创建本轮助手 live 消息，并把 Trace 缓冲的本轮 node_run
  // 事件落位到新消息的轨迹里（bindLive flush + flushPendingToolFrames）。
  //
  // 根因（2026-09-16）：live 消息原本要等首条 reasoning/delta 才创建（newLive 由文本帧驱动），
  // 而画布循环（模型思考→是否调用工具→执行工具→模型思考）里很多模型轮「纯工具调用、零文本输出」，
  // 等不到任何文本帧 —— 下一轮的 node_run 便在 Trace pending 里持续堆积，最终随未来某条文本帧
  // 一起 flush 进同一条消息。表现为：
  //   1) 上一轮消息的「执行工具」后面多出一条带呼吸动效的「模型思考」（实为下一轮的 running 节点）；
  //   2) 一条消息里连续出现两个「模型思考」（本轮 done 行 + 下一轮 running 行）；
  //   3) 呼吸动效落在「上一轮消息」的行上，最新消息的行反而不呼吸。
  // ROUND 帧每轮模型执行都会下发（loop_session.ModelStep 开头），是权威轮次边界：在此立即
  // ensureLive()，每轮轨迹严格落进各自的消息，与刷新后的按轮渲染（traceRounds）口径一致。
  function openRoundMessage() {
    if (!S.busy) return;  // 仅生成中的任务开新消息；DONE 后的迟到 round 帧不再造空消息
    // 非画布任务（全程无轨迹事件）不开：保持纯文本聊天的旧行为
    if (!(window.Trace && Trace.hasTraceActivity && Trace.hasTraceActivity())) return;
    ensureLive();
  }

  // buildRoundSep 刷新/历史回看用的「第 N / M 轮」分隔元素（与运行期 roundSep 同构，但返回 DOM 供离屏 fragment 使用）。
  function buildRoundSep(round, total) {
    var sep = el('div', 'round-sep');
    sep.appendChild(el('span', null, '第 ' + (round || '?') + ' / ' + (total || '?') + ' 轮'));
    return sep;
  }

  // 系统提示气泡。data 为原始 notice 帧：noticeId 用于重连重放去重，keepLive 用于保住正在流式输出的 live 气泡落点。
  function appendNotice(data, text, detail) {
    var nd = data || {};
    // 去重：后端给排队提示打了 noticeId（queued:<taskId>）。同一帧在 SSE 断线重连时会被重放，
    // 无去重则消息流里会堆出多条一模一样的提示气泡。
    var nid = nd.noticeId || '';
    if (nid && document.querySelector('#chatBody > [data-notice-id="' + nid + '"]')) return;
    var wrap = el('div', 'tmsg notice');
    if (nid) wrap.setAttribute('data-notice-id', nid);
    var b = el('div', 'bubble');
    if (detail) {
      // 紧凑行内可展开（tool-inline-row 风格）：左侧警告图标 + 摘要文本 + 右侧 > 箭头
      var detailPanel = el('div', 'tool-panel notice-panel');
      detailPanel.appendChild(el('pre', 'notice-detail', esc(detail)));
      var inlineNotice = buildCollapsibleInline(text, detailPanel, 'notice');
      // 替换默认图标为警告图标
      var nIconEl = inlineNotice.querySelector('.tool-icon');
      if (nIconEl) nIconEl.innerHTML = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>';
      b.appendChild(inlineNotice);
    } else {
      b.textContent = text;
    }
    wrap.appendChild(b);
    $('#chatBody').appendChild(wrap);
    // keepLive：提示帧只是旁路确认，不是流的分隔点。无条件清空 S.live 会让下一条 delta 经
    // ensureLive() 新建气泡——表现为「一条回复被这条提示劈成两半」。
    if (!nd.keepLive) S.live = null;
    ChatScroll.scroll();  // 系统提示：智能滚动
  }

  // 护栏检测通知：文本空转 / 工具停滞的预警、终止、暂停，渲染为独立样式气泡。
  // kind ∈ {warn, abort, paused}，对应 style.css 中 .tmsg.guard.* 三档配色。
  function appendGuard(kind, text) {
    var wrap = el('div', 'tmsg guard ' + kind);
    var b = el('div', 'bubble', text);
    wrap.appendChild(b);
    $('#chatBody').appendChild(wrap);
    S.live = null;
    ChatScroll.scroll();  // 护栏告警：智能滚动
  }

  function appendError(text) {
    var wrap = el('div', 'tmsg error');
    wrap.appendChild(el('div', 'who', '错误'));
    var b = el('div', 'bubble');
    // 错误文本可点击展开（长错误信息折叠显示，点击后展示完整内容）
    var summary = text || '未知错误';
    var isLong = summary.length > 80;
    if (isLong) {
      var detailPanel = el('div', 'error-detail-panel');
      detailPanel.appendChild(el('pre', 'error-detail', esc(summary)));
      var inlineErr = buildCollapsibleInline(summary.slice(0, 80) + '…', detailPanel, 'error');
      b.appendChild(inlineErr);
    } else {
      // 短错误也支持点击复制完整信息
      b.innerHTML = '<span class="error-msg" title="' + esc(summary.replace(/"/g, '&quot;')) + '">' + esc(summary) + '</span>';
      b.style.cursor = 'pointer';
      b.addEventListener('click', function () {
        // 点击展开完整错误详情
        if (b.querySelector('.error-detail')) return; // 已展开
        var detail = el('div', 'error-detail');
        detail.textContent = summary;
        b.appendChild(detail);
      });
    }
    wrap.appendChild(b);
    $('#chatBody').appendChild(wrap);
    S.live = null;
    ChatScroll.scroll();  // 错误提示：智能滚动
  }

  function finishLive(d) {
    if (d && d.sessionId) {
      S.sessionId = d.sessionId;
      localStorage.setItem(LS_SESSION, d.sessionId);
    }
    // 以服务端 history 为准重渲染，保证刷新前后一致。
    // 安全网：若 history 未覆盖 DOM 中已有的用户消息（典型为 DONE 帧按错误/过期 sessionId 取数，
    // 或流式过程中被截断），整帧重渲染会 innerHTML='' 把更早会话消息清空——而 DB 里还在（刷新可恢复）。
    // 此时拒绝覆盖，保留当前 DOM（流式气泡已是正确结果），避免「以前的消息被清空」。
    if (d && d.history && d.history.length) {
      if (historyCoversDom(d.history)) {
        renderHistory(d.history);
      } else {
        log('warn', 'render', 'finishLive 跳过整帧重渲染：服务端 history 未覆盖 DOM 已有用户消息，防止丢消息（点 worker 刷新可恢复）');
      }
    }
    // 本轮结束：实时芯片要么已被上面的重建替换成静态芯片，要么就是这条兜底路径还留在 DOM 里
    // —— 两种情况都要把残留的「进行中」结算掉并作废本轮实时状态（下一轮从干净状态开始）。
    sealLiveSteps();
    liveStepsEl = null;   // 结算完即作废引用：否则下一轮的 todo_write 会去重画上「上一轮那枚芯片」
    liveStepsTodos = null;
    // 运行失败：把错误明确渲染到聊天区。DONE 帧的 renderHistory 会把 onError 已加的错误气泡冲掉，
    // 这里在重渲染之后重建一次，确保用户一定看得到报错原因。
    if (d && d.success === false && d.error) {
      var errMsg = d.error;
      // 去重：移除可能被 onError 已添加的同类气泡，避免重复
      var prevErr = document.querySelectorAll('#chatBody > .tmsg.error');
      for (var i = 0; i < prevErr.length; i++) prevErr[i].remove();
      appendError(errMsg);
    }
    if (d && d.success === false) toast('对话未成功：' + (d.error || d.exitCondition || '未知原因'), 'err');
    else if (d && d.exitCondition && d.exitCondition !== 'stop') toast('结束原因：' + d.exitCondition);
    S.live = null;
    pendingToolCards = {};
    if (S.worker) loadCtxUsage();  // 一轮结束，刷新上下文用量实时进度条
    // busy 态由 dispatch('done'/'error') 按 pending 计数统一解除；此处不再无条件复位
    if (!document.querySelector('.dock-acc-section[data-acc="todos"]').classList.contains('collapsed')) {
      loadTodos().catch(fail);
    }
    if (!document.querySelector('.dock-acc-section[data-acc="pending"]').classList.contains('collapsed')) {
      loadPending().catch(fail);
      loadSessionTasks().catch(fail);
    }
  }

  function stopChat() {
    if (!S.worker) return;
    // 立即同步停掉「当前会话」：一次点击即生效，不依赖后端枚举返回——
    // 此前先做 GET /running-tasks 再决定，导致几百 ms 延迟 + 多任务弹窗，
    // 用户体感「点了没反应」而重复点击（点两次才停）。
    // 前端 tail 立即断开 + busy 立即解除，体感即时停止；后端 cancel 异步完成。
    doStopSession(S.sessionId, true);
    // 后台枚举该 worker 下是否还有其他 running 任务；仅当存在「其他会话」时才弹窗让用户选择是否一并停止。
    api('GET', API + '/' + S.worker.id + '/running-tasks').then(function (list) {
      list = list || [];
      var others = list.filter(function (p) { return (p.sessionId || '') !== S.sessionId; });
      if (others.length) openStopTasksModal(others);
    }).catch(function () {});
  }

  /** 停止某个会话的后台任务并清空其排队；若为当前会话则前端立即解除 busy。silent=true 时不单独吐司。 */
  function doStopSession(sid, silent) {
    if (!S.worker) return;
    S.pending = 0;
    _stopRequested = true;   // 标记「已请求停止」：禁止自动重连拉回 busy 态（防停止后重连复活）
    _streamDropCount = MAX_STREAM_RETRIES; // 达到上限，阻止后续自动重连
    abortTail();             // 断开当前 tail：防止看门狗/重连在停止生效前重新连上 SSE 并收到 reset 帧恢复 busy
    if (sid === S.sessionId) {
      setBusy(false);
      // 启动停止冷却期：状态流可能因轮询延迟仍推送 busy:true，避免按钮被旧快照拉回停止态，
      // 导致用户感觉「点了停止没反应、需要再点一次」。
      _lastStopTs = Date.now();
    }
    api('POST', API + '/' + S.worker.id + '/stop-task', { sessionId: sid || '' })
      .then(function () { if (!silent) toast('已请求停止'); })
      .catch(fail);
  }

  /** 多选弹窗：列出所有正在运行的后台任务，用户勾选后逐个停止。 */
  function openStopTasksModal(list) {
    var overlay = document.createElement('div');
    overlay.className = 'modal';
    overlay.id = 'stopTasksModal';
    var box = document.createElement('div');
    box.className = 'modal-box';
    box.style.width = '460px';

    var head = el('div', 'modal-head');
    head.appendChild(document.createTextNode('选择要停止的任务'));
    var closeBtn = document.createElement('button');
    closeBtn.className = 'x';
    closeBtn.textContent = '×';
    closeBtn.addEventListener('click', function () { overlay.remove(); });
    head.appendChild(closeBtn);

    var body = el('div', 'modal-body');
    body.style.padding = '10px 14px';
    body.style.maxHeight = '60vh';
    body.style.overflowY = 'auto';

    var cbs = [];
    list.forEach(function (p) {
      var row = el('label', 'stop-task-row');
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.checked = true;
      cb.value = p.sessionId || '';
      var text = p.userText || '（空消息）';
      var preview = text.length > 50 ? text.slice(0, 50) + '…' : text;
      var meta = (p.sessionId ? ('会话 ' + p.sessionId) : '') + (p.submittedAt ? (' · ' + fmtTime(p.submittedAt)) : '');
      var span = el('span', 'stop-task-label');
      span.appendChild(document.createTextNode(preview));
      if (meta) span.appendChild(el('span', 'stop-task-meta', meta));
      row.appendChild(cb);
      row.appendChild(span);
      // 行内点击切换勾选（点 checkbox 本身不重复触发）
      row.addEventListener('click', function (e) { if (e.target !== cb) { cb.checked = !cb.checked; updateStopCount(); } });
      body.appendChild(row);
      cbs.push(cb);
    });

    var foot = el('div', 'modal-foot');
    foot.style.justifyContent = 'flex-end';
    var btnCancel = mkBtn('取消', 'btn ghost', function () { overlay.remove(); });
    var btnOk = mkBtn('停止选中', 'btn primary', function () {
      var chosen = cbs.filter(function (c) { return c.checked; }).map(function (c) { return c.value; });
      overlay.remove();
      if (!chosen.length) return;
      chosen.forEach(function (sid) { doStopSession(sid, true); });
      toast('已请求停止 ' + chosen.length + ' 个任务');
    });
    foot.appendChild(btnCancel);
    foot.appendChild(btnOk);

    function updateStopCount() {
      var n = cbs.filter(function (c) { return c.checked; }).length;
      btnOk.textContent = '停止选中' + (n ? ' (' + n + ')' : '');
      btnOk.disabled = n === 0;
    }
    updateStopCount();

    box.appendChild(head);
    box.appendChild(body);
    box.appendChild(foot);
    overlay.appendChild(box);
    overlay.addEventListener('click', function (e) { if (e.target === overlay) overlay.remove(); });
    document.body.appendChild(overlay);
    btnOk.focus();
    overlay.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.preventDefault(); overlay.remove(); }
    });
  }

  function clearChat() {
    if (!S.worker) return;
    confirmDialog('清空当前会话的全部消息？').then(function (ok) {
      if (!ok) return;
      api('POST', API + '/' + S.worker.id + '/clear-context', { sessionId: S.sessionId || '' })
        .then(function () {
          // 立即丢弃本地暂存并清空 DOM：
          // renderHistory([]) 后会调用 maybeRestorePendingSubmit，若 S._pendingSubmit 仍在，
          // 会把「用html模拟太阳系」这类已删除消息重新渲染出来，导致清空后仍有残留。
          S._pendingSubmit = null;
          S.live = null;
          _historyReplaceAllowed = false;  // 清空后禁止历史帧覆盖，避免残留或错位
          clearChatBody();
          // 清空会话后，若「逐轮追踪」modal 开着且绑定当前会话，立即重载（后端 round_traces 已一并删除）。
          // 任务明细视角在清空后失效（任务与追踪已删），退回整会话视角。
          if (_rtSessionId() && S._rtSessionId === S.sessionId) {
            S._rtTaskId = '';
            loadRoundTraces(S._rtSessionId, '', '');
          }
          toast('已清空', 'ok');
          return Promise.all([loadHistory(), loadSessions(S.sessionId), loadPending(), loadSessionTasks()]);
        })
        .then(function () { if (S.worker) loadCtxUsage(); })
        .catch(fail);
    });
  }

  // ============================================================ 文件面板

  function loadFiles(path) {
    if (!S.worker) return Promise.resolve();
    var p = path === undefined ? S.fileDir : path;
    return api('GET', API + '/' + S.worker.id + '/files?path=' + encodeURIComponent(p || '.')).then(function (d) {
      S.fileDir = d.path || '.';
      $('#filePath').textContent = (d.workingDir || '') + (S.fileDir && S.fileDir !== '.' ? ' / ' + S.fileDir : '');
      renderFiles(d.entries || []);
    }).catch(function (e) {
      $('#filePath').textContent = '（无法读取目录）';
      renderFiles([]);
      if (e && e.code !== 'NOT_FOUND') throw e;
    });
  }

  // ---- 文件/目录 SVG 图标模板 ----
  var SVG_FOLDER = '<svg class="i-svg ic-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4a1 1 0 011-1h3.586a1 1 0 01.707.293l1 1A1 1 0 009 4.5V12a1 1 0 01-1 1H3a1 1 0 01-1-1V4z"/></svg>';
  var SVG_FILE   = '<svg class="i-svg ic-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><path d="M13 5H8l-1-2H3a1 1 0 00-1 1v9a1 1 0 001 1h10a1 1 0 001-1V6a1 1 0 00-1-1z"/></svg>';

  function renderFiles(entries) {
    var ul = $('#fileList');
    ul.innerHTML = '';
    var cur = S.fileDir || '.';
    var hasParent = cur !== '.' && cur !== '' && cur !== '/';
    var total = hasParent ? entries.length + 1 : entries.length;
    $('#fileEmpty').style.display = total ? 'none' : 'block';

    // ---- 上级目录 ".." 条目（与普通目录行样式一致，仅名称用 ".."） ----
    if (hasParent) {
      var pli = el('li', 'file-item file-parent');
      var prow = el('div', 'frow');
      var pnm = el('div', 'fname');
      pnm.innerHTML = SVG_FILE + '<span>..</span>';
      prow.appendChild(pnm);
      prow.appendChild(el('div', 'fmeta', '目录'));
      pli.appendChild(prow);
      pli.addEventListener('dblclick', function () { fileUp(); });
      ul.appendChild(pli);
    }

    // ---- 普通条目 ----
    entries.forEach(function (f) {
      var li = el('li', 'file-item');
      var row = el('div', 'frow');           /* 横向行：图标+名称 | 元信息 | 删除 */
      var nm = el('div', 'fname');
      nm.innerHTML = (f.isDir ? SVG_FILE : SVG_FOLDER) + '<span>' + escHtml(f.name) + '</span>';
      row.appendChild(nm);
      row.appendChild(el('div', 'fmeta', (f.isDir ? '目录' : fmtSize(f.size)) + (f.modifiedAt ? ' · ' + fmtTime(f.modifiedAt) : '')));

      /* 删除按钮（右侧） */
      var delBtn = el('button', 'btn-del', '');
      delBtn.innerHTML = '<svg class="i-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3 4h10M5 4V3a1 1 0 011-1h4a1 1 0 011 1v1M6 7v5M10 7v5M4 4l1 9h6l1-9"/></svg>';
      delBtn.title = '删除' + (f.isDir ? '目录' : '文件');
      delBtn.addEventListener('click', function (ev) {
        ev.stopPropagation();
        confirmDialog('删除' + (f.isDir ? '目录' : '文件') + ' ' + f.name + '？').then(function (ok) {
          if (!ok) return;
          api('POST', API + '/' + S.worker.id + '/files/delete', { path: f.path })
            .then(function () { toast('已删除', 'ok'); return loadFiles(S.fileDir); }).catch(fail);
        });
      });
      row.appendChild(delBtn);
      li.appendChild(row);

      /* 双击：目录进入 / 文件打开 */
      li.addEventListener('dblclick', function () {
        if (f.isDir) { loadFiles(f.path).catch(fail); }
        else { openFile(f.path); }
      });
      ul.appendChild(li);
    });
  }

  /** 图片扩展名白名单（与后端 files/raw 的 imageContentTypes 对齐）。 */
  var IMAGE_EXT_RE = /\.(png|jpe?g|gif|webp|bmp|svg|ico|avif)$/i;
  function isImageFile(name) { return IMAGE_EXT_RE.test(name || ''); }

  function openFile(path) {
    if (!S.worker) return;
    if (isImageFile(path)) { FileModal.openImage(path); return; }
    api('GET', API + '/' + S.worker.id + '/files/read?path=' + encodeURIComponent(path)).then(function (d) {
      FileModal.open(d.path, d.content || '', d.path, true);
    }).catch(fail);
  }

  /* ========================= 全屏文件编辑弹窗（FileModal） ========================= */
  var FileModal = {
    state: null,
    keywords: new Set(['public','private','protected','static','final','abstract','class','interface','enum','extends','implements','import','package','return','if','else','for','while','do','switch','case','break','continue','new','try','catch','finally','throw','throws','this','super','void','int','long','double','float','boolean','char','byte','short','null','true','false','var','let','const','function','def','fn','fun','val','mut','struct','impl','use','mod','pub','type','in','of','as','elif','then','end','yield','async','await','from','export','default']),

    open: function(name, content, path, editable) {
      // 图片文件：正文是二进制，文本读出来是乱码，直接走原始字节预览。
      if (isImageFile(name)) { this.openImage(path || name); return; }
      var full = content || '';
      var truncated = (full.length > 60000);
      var src = truncated ? full.slice(0, 60000) + '\n\n… (内容过大，仅预览前 60000 字符）' : full;
      $('#fmName').textContent = name;
      this.state = { name: name, path: path || null, dirty: false, editable: !!editable };
      // 预览区
      var isHtml = /\.html?$/i.test(name);
      var isMd = /\.(md|markdown)$/i.test(name);
      var isCode = /\.(txt|json|js|ts|jsx|tsx|java|py|go|css|xml|properties|log|c|cpp|h|hpp|rs|sh|bash|zsh|yml|yaml|ini|toml|sql|bat|ps1|gradle|kt|kts|swift|php|rb|pl|lua|vue|svelte)$/i.test(name);
      var preview = $('#fmBodyPreview');
      if (isHtml) {
        preview.innerHTML = '';
        var iframe = document.createElement('iframe');
        iframe.srcdoc = src;
        preview.appendChild(iframe);
        preview.classList.remove('empty');
      } else if (isMd) {
        preview.innerHTML = '<div class="mowen-content md-preview">' + md(src) + '</div>';
        preview.classList.remove('empty');
      } else if (isCode) {
        preview.innerHTML = '<div class="mowen-content">' + this.highlight(src) + '</div>';
        preview.classList.remove('empty');
      } else {
        preview.innerHTML = '<div>该文件类型不支持预览</div>';
        preview.classList.add('empty');
      }
      // 源码（文本显示）区
      var ta = $('#fmTextarea');
      ta.value = full;
      ta.readOnly = !this.state.editable;
      this.updateLineNumbers();
      $('#fmSave').style.display = this.state.editable ? '' : 'none';
      this.switchTab('preview');
      $('#fileModal').classList.add('active');
    },

    /** 图片预览：<img> 直连 files/raw 原始字节端点（不走文本 read，避免二进制乱码）。 */
    openImage: function(path) {
      var name = String(path || '').split('/').pop();
      $('#fmName').textContent = name;
      this.state = { name: name, path: path, dirty: false, editable: false, binary: true };
      var preview = $('#fmBodyPreview');
      preview.innerHTML = '';
      var img = document.createElement('img');
      img.className = 'fm-img-preview';
      img.alt = name;
      img.addEventListener('error', function () {
        preview.innerHTML = '<div>图片加载失败或格式不支持</div>';
        preview.classList.add('empty');
      });
      img.src = API + '/' + S.worker.id + '/files/raw?path=' + encodeURIComponent(path);
      preview.appendChild(img);
      preview.classList.remove('empty');
      // 源码 tab 对二进制无意义：占位只读，隐藏保存按钮。
      var ta = $('#fmTextarea');
      ta.value = '（二进制图片文件，不支持文本查看与编辑）';
      ta.readOnly = true;
      this.updateLineNumbers();
      $('#fmSave').style.display = 'none';
      this.switchTab('preview');
      $('#fileModal').classList.add('active');
    },

    close: function() {
      var fm = $('#fileModal');
      if (!fm.classList.contains('active')) return;
      if (this.state && this.state.dirty) {
        if (!confirm('有未保存的修改，确定关闭？')) return;
      }
      fm.classList.remove('active');
      var preview = $('#fmBodyPreview');
      preview.innerHTML = ''; preview.classList.add('empty');
      $('#fmTextarea').value = '';
      $('#fmLineNumbers').textContent = '';
      $('#fmBodyPreview').classList.remove('active');
      $('#fmBodySource').classList.remove('active');
      $('#fmTabPreview').classList.add('active');
      $('#fmTabSource').classList.remove('active');
      this.state = null;
    },

    highlight: function(code) {
      var kw = this.keywords;
      var re = /(\/\/[^\n]*|\/\*[\s\S]*?\*\/)|("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`(?:[^`\\]|\\.)*`)|\b(\d+(?:\.\d+)?)\b|([A-Za-z_$][A-Za-z0-9_$]*)/g;
      var esc = function(s) { return String(s == null ? '' : s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); };
      var hlLine = function(line) {
        var safe = esc(line); var out = '', last = 0, m;
        while ((m = re.exec(safe)) !== null) {
          out += safe.slice(last, m.index);
          if (m[1]) out += '<span class="c-comment">' + m[1] + '</span>';
          else if (m[2]) out += '<span class="c-string">' + m[2] + '</span>';
          else if (m[3]) out += '<span class="c-number">' + m[3] + '</span>';
          else if (m[4]) {
            var w = m[4];
            if (kw.has(w)) out += '<span class="c-keyword">' + w + '</span>';
            else if (/^\s*\(/.test(safe.slice(re.lastIndex))) out += '<span class="c-method">' + w + '</span>';
            else out += w;
          }
          last = re.lastIndex;
        }
        return out + safe.slice(last);
      };
      var lines = String(code || '').replace(/\r\n/g,'\n').split('\n');
      return lines.map(function(line, i) {
        return '<div class="code-line"><span class="line-num">' + (i+1) + '</span><span class="line-code">' + hlLine(line) + '</span></div>';
      }).join('');
    },

    switchTab: function(tab) {
      var isSrc = (tab === 'source');
      $('#fmTabPreview').classList.toggle('active', !isSrc);
      $('#fmTabSource').classList.toggle('active', isSrc);
      $('#fmBodyPreview').classList.toggle('active', !isSrc);
      $('#fmBodySource').classList.toggle('active', isSrc);
      if (isSrc) { this.updateLineNumbers(); this.syncScroll(); }
    },

    updateLineNumbers: function() {
      var ta = $('#fmTextarea');
      var count = ta.value.split('\n').length;
      var nums = [];
      for (var i = 1; i <= count; i++) nums.push(i);
      $('#fmLineNumbers').textContent = nums.join('\n');
    },

    syncScroll: function() {
      var ta = $('#fmTextarea');
      $('#fmLineNumbers').scrollTop = ta.scrollTop;
    },

    onInput: function() {
      if (this.state) this.state.dirty = true;
      this.updateLineNumbers();
      this.syncScroll();
    },

    save: function() {
      if (!this.state || !this.state.path) return;
      var self = this;
      var content = $('#fmTextarea').value;
      api('POST', API + '/' + S.worker.id + '/files/write', { path: this.state.path, content: content })
        .then(function () {
          self.state.dirty = false;
          toast('已保存', 'ok');
        })
        .catch(fail);
    },

    bind: function() {
      var self = this;
      $('#fmClose').addEventListener('click', function() { self.close(); });
      $('#fileModal').addEventListener('click', function(e) { if (e.target.id === 'fileModal') self.close(); });
      $('#fmTabPreview').addEventListener('click', function() { self.switchTab('preview'); });
      $('#fmTabSource').addEventListener('click', function() { self.switchTab('source'); });
      $('#fmSave').addEventListener('click', function() { self.save(); });
      $('#fmTextarea').addEventListener('input', function() { self.onInput(); });
      $('#fmTextarea').addEventListener('scroll', function() { self.syncScroll(); });
      document.addEventListener('keydown', function(e) {
        if (!$('#fileModal').classList.contains('active')) return;
        if (e.key === 'Escape') { e.preventDefault(); self.close(); }
      });
    }
  };

  // ============================================================ 调用追踪全屏弹窗
  function initTraceModal() {
    function closeTraceModal() {
      $('#traceModal').classList.remove('active');
      S._rtSessionId = '';
      S._rtTraceId = '';
      S._rtTaskId = '';
      S._rtOpenState = null;
    }
    $('#traceClose').addEventListener('click', function () { closeTraceModal(); });
    var rtBtn = $('#traceRefresh');
    if (rtBtn) rtBtn.addEventListener('click', function () { manualTraceRefresh(); });
    $('#traceModal').addEventListener('click', function (e) {
      if (e.target.id === 'traceModal') closeTraceModal();
    });
    document.addEventListener('keydown', function (e) {
      if (!$('#traceModal').classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); closeTraceModal(); }
    });
  }

  function newEntry(isDir) {
    if (!S.worker) return;
    promptDialog(isDir ? '新目录名称' : '新文件名称（如 note.txt）', '').then(function (name) {
      if (name === null) return;
      name = name.trim();
      if (!name) return;
      var base = (S.fileDir && S.fileDir !== '.') ? S.fileDir + '/' + name : name;
      api('POST', API + '/' + S.worker.id + '/files', { path: base, isDir: isDir, content: '' })
        .then(function () { toast('已创建', 'ok'); return loadFiles(S.fileDir); })
        .catch(fail);
    });
  }

  function fileUp() {
    var cur = S.fileDir || '.';
    if (cur === '.' || cur === '') return;
    var i = cur.lastIndexOf('/');
    loadFiles(i > 0 ? cur.slice(0, i) : '.').catch(fail);
  }

  // ============================================================ 调用追踪

  // 排队消息已并入 sessionTaskList（会话任务列表），不再有独立 pending 列表。
  // 保留 loadPending 作为兼容别名，统一刷新 sessionTaskList（含去重缓存同步）。
  function loadPending() {
    return loadSessionTasks();
  }

  // 会话任务列表：当前会话全部 tasks（含所有状态），按顺序显示在 pending 下方
  function loadSessionTasks() {
    if (!S.worker || !S.sessionId) {
      renderSessionTasks([]);
      return Promise.resolve();
    }
    var url = API + '/' + S.worker.id + '/session-tasks?sessionId=' + encodeURIComponent(S.sessionId);
    return api('GET', url).then(function (list) {
      renderSessionTasks(list || []);
      // 任务列表是「这个会话到底还在不在跑」的服务端真相，也是刷新/切会话后唯一会到达的
      // 队列推送时机（那种场景下 busy 从未变过，setBusy(false) 钩子不会触发）。
      maybeFlushChatQueue(list || []);
      return list || [];
    });
  }
  function renderSessionTasks(list) {
    S.sessionTasks = list || [];
    var ul = $('#sessionTaskList');
    if (!ul) return;
    ul.innerHTML = '';
    // 同步去重缓存（原 renderPending 的职责，现并入此函数，排队消息已统一在 sessionTaskList）
    pendingTexts.clear();
    (list || []).forEach(function (t) { if (t.userText) pendingTexts.add(t.userText); });
    if (!S.sessionId) return;
    // 有任务时隐藏「当前没有积压消息」，无任务时显示
    var empty = $('#pendingEmpty');
    if (empty) empty.hidden = list.length > 0;
    // 按 id 建索引，用于计算任务链深度（沿 parent_task_id 递归），实现「task#1 下挂 task#2、task#3」的层级缩进（需求 8.6.3）。
    var byId = {};
    (list || []).forEach(function (t) { if (t && t.id) byId[t.id] = t; });
    function depthOfTask(t) {
      var d = 0, cur = t, guard = {};
      while (cur && cur.parentTaskId && byId[cur.parentTaskId] && !guard[cur.parentTaskId]) {
        guard[cur.parentTaskId] = true;
        cur = byId[cur.parentTaskId];
        if (++d > 12) break; // 防御异常深链
      }
      return d;
    }
    list.forEach(function (t) {
      var li = el('li', 'msg-item task-row');
      li.setAttribute('data-task-id', t.id || '');
      // 任务链层级缩进：子任务相对父任务右移，直观呈现「评审反馈 → 修订」的串链关系（需求 8.6.3）。
      var depth = depthOfTask(t);
      if (depth > 0) li.style.marginLeft = (depth * 18) + 'px';
      // 状态徽章
      var statusMap = { pending: '排队中', running: '执行中', done: '已完成', failed: '失败', cancelled: '已取消', stopped: '已停止', reviewing: '审核中', revising: '修订中' };
      var statusCls = { pending: 'queue', running: 'running', done: 'done', failed: 'failed', cancelled: 'cancelled', stopped: 'stopped', reviewing: 'reviewing', revising: 'revising' };
      var top = el('div', 'mtop');
      // 若任务已被工作室接审，优先显示评审周期状态，避免员工任务「已完成」被误解为整个流程结束。
      var effectiveStatus = (t.reviewCycleStatus === 'reviewing' || t.reviewCycleStatus === 'revising') ? t.reviewCycleStatus : t.status;
      var scls = statusCls[effectiveStatus] || 'queue';
      var statusTag = el('span', 'mrole ' + scls, statusMap[effectiveStatus] || effectiveStatus);
      // 失败徽章可点击：展开/收起失败详情面板（数据由 session-tasks 接口的 errorMsg 字段携带）。
      if (t.status === 'failed') {
        statusTag.classList.add('fail-clickable');
        statusTag.title = '点击查看失败详情';
        statusTag.addEventListener('click', function (e) {
          e.stopPropagation();
          toggleTaskError(t, li, statusTag);
        });
      }
      var text = t.userText || '';
      var preview = text.length > 50 ? text.slice(0, 50) + '\u2026' : text;
      top.appendChild(el('span', 'mpreview', preview || '\uff08\u7a7a\u6d88\u606f\uff09'));
      // 操作按钮组（右侧）：逐轮明细 + 删除
      var btns = el('span', 'task-btns');
      var traceBtn = el('button', 'pdel-btn trace-btn', '\uD83D\uDCCA'); // 📊 逐轮明细
      traceBtn.title = '查看该任务的逐轮模型调用明细';
      traceBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openTraceModal(t.id, preview);
      });
      btns.appendChild(traceBtn);
      // 产物按钮
      var artBtn = el('button', 'pdel-btn artifacts-btn', '\uD83D\uDCC1'); // 📁 查看产出
      artBtn.title = '查看该任务的文件产出清单';
      artBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        toggleTaskArtifacts(t.id, li, artBtn);
      });
      btns.appendChild(artBtn);
      // 运行统计按钮
      var statsBtn = el('button', 'pdel-btn stats-btn', '\uD83D\uDCC8'); // 📈 运行统计
      statsBtn.title = '查看该任务的运行统计（耗时 / 模型调用 / 步数 / 步骤轨迹）';
      statsBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        toggleTaskStats(t.id, li, statsBtn);
      });
      btns.appendChild(statsBtn);
      // 调试按钮：展示/复现该任务的提交参数与异常信息
      var debugBtn = el('button', 'pdel-btn debug-btn', '\uD83D\uDC1B'); // 🐛
      debugBtn.title = '查看下游 LLM 请求详情（提交配置 / 工具 / 消息）';
      debugBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        openTaskDebugModal(t);
      });
      btns.appendChild(debugBtn);
      // 删除按钮
      var delBtn = el('button', 'pdel-btn tdel-btn', '\u00D7'); // ×
      delBtn.title = '删除该任务及其关联消息';
      delBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        deleteSessionTask(t);
      });
      btns.appendChild(delBtn);
      top.appendChild(btns);
      li.appendChild(top);
      var bottom = el('div', 'mbottom');
      // 状态标签放在时间前面
      bottom.appendChild(statusTag);
      // 发起者标记（需求 8.6.3：每一环标着是谁发起的 —— 用户原始提交标「我」、评审委员会反馈标「评审员 XXX」）。
      if (t.source === 'reviewer') {
        bottom.appendChild(el('span', 'msg-src-tag', '评审员 ' + (t.sourceName || '委员会')));
      } else if (t.source === 'user' || !t.source) {
        bottom.appendChild(el('span', 'mrole user', '我'));
      }
      if (t.createdAt) bottom.appendChild(el('span', 'mtime', fmtTime(t.createdAt)));
      if (t.mode) bottom.appendChild(el('span', 'mrole ' + t.mode, t.mode));
      li.appendChild(bottom);
      li.title = text || '\uff08\u7a7a\u6d88\u606f\uff09';
      ul.appendChild(li);
    });
  }

  /** 点「失败」徽章：展开/收起该任务的失败详情面板。
   *  数据来源：session-tasks（REST + SSE 推送均附带）里 failed 任务的 errorMsg 字段，
   *  由后端从 agentloop_runs 最新一条 run 的 error_msg 提取（截断至 4000 字符）。 */
  function toggleTaskError(t, rowEl, badgeEl) {
    var next = rowEl.nextElementSibling;
    if (next && next.classList && next.classList.contains('task-error-panel')) {
      next.remove();
      badgeEl.classList.remove('active');
      return;
    }
    // 先收起其它已展开的失败详情（同列表同时只留一个，避免视觉噪音）
    var panels = $('#sessionTaskList').querySelectorAll('.task-error-panel');
    Array.prototype.forEach.call(panels, function (p) { p.remove(); });
    $('#sessionTaskList').querySelectorAll('.fail-clickable.active').forEach(function (b) { b.classList.remove('active'); });
    var panel = el('div', 'task-error-panel');
    var head = el('div', 'tep-head');
    head.appendChild(el('span', 'tep-title', '失败详情' + (t.failEndedAt ? ' · ' + fmtTime(t.failEndedAt) : (t.finishedAt ? ' · ' + fmtTime(t.finishedAt) : ''))));
    var closeBtn = el('button', 'pdel-btn tep-close', '\u00D7');
    closeBtn.title = '收起';
    closeBtn.addEventListener('click', function (e) {
      e.stopPropagation();
      panel.remove();
      badgeEl.classList.remove('active');
    });
    head.appendChild(closeBtn);
    panel.appendChild(head);
    var msg = t.errorMsg && String(t.errorMsg).trim()
      ? String(t.errorMsg).trim()
      : '无错误记录（任务未进入 agent loop 即失败，或运行审计记录已被清理）';
    panel.appendChild(el('pre', 'tep-body', msg));
    rowEl.parentNode.insertBefore(panel, rowEl.nextSibling);
    badgeEl.classList.add('active');
  }

  /** 打开任务调试弹窗：展示「该任务最新一次提交给下游 LLM 的完整请求」——提交配置 / 提交工具 / 提交数据(消息)。
   *  数据来源：/run-stats 聚合的 latestModelRequest（model 节点运行时捕获，已落库 agentloop_node_runs.request_json）。 */
  function openTaskDebugModal(t) {
    if (!S.worker) { toast('请先选择 worker', 'warn'); return; }
    // 满屏窗体：与画布弹窗共用 rf-modal / rf-canvas-modal 规范（见 R-14）。
    // 调试弹窗的内容量级（配置 pill / 工具清单 / 完整消息体）远超普通弹窗，
    // 局限式窗体（旧实现固定 720px）会让所有内容挤在窄列里反复内部滚动。
    var overlay = el('div', 'modal rf-modal rf-canvas-modal n8n-debug-modal');
    overlay.id = 'taskDebugModal';
    var box = el('div', 'modal-box n8n-debug-box');

    var head = el('div', 'modal-head n8n-debug-head');
    head.appendChild(el('span', 'n8n-debug-title', '调试 · 下游 LLM 请求详情 · ' + (t.id || '').slice(0, 12)));

    // 工具栏：测试（重新清空并拉取）/ 复杂（原始 JSON 视图）/ 复制（输出格式 JSON 到剪贴板）
    var toolbar = el('div', 'n8n-debug-toolbar');
    var testBtn = el('button', 'n8n-debug-btn', '测试');
    testBtn.title = '重新清空弹窗并拉取最新 run-stats（只读，不删除任务数据）';
    var complexBtn = el('button', 'n8n-debug-btn', '复杂');
    complexBtn.title = '切换「原始 JSON」完整视图（含 _nodeRunId / _startedAt 等元字段）';
    var copyBtn = el('button', 'n8n-debug-btn', '复制');
    copyBtn.title = '复制输出格式 JSON 到剪贴板';
    toolbar.appendChild(testBtn);
    toolbar.appendChild(complexBtn);
    toolbar.appendChild(copyBtn);
    head.appendChild(toolbar);

    var closeBtn = el('button', 'x n8n-debug-x', '×');
    closeBtn.title = '关闭';
    closeBtn.addEventListener('click', function () { overlay.remove(); });
    head.appendChild(closeBtn);
    box.appendChild(head);

    var body = el('div', 'modal-body n8n-debug-body');
    body.appendChild(el('div', 'n8n-debug-hint', '加载中…'));
    box.appendChild(body);
    overlay.appendChild(box);
    document.body.appendChild(overlay);

    var url = API + '/' + encodeURIComponent(S.worker.id) + '/tasks/' + encodeURIComponent(t.id) + '/run-stats';
    var currentReq = null; // 最近一次 latestModelRequest，供 复杂/复制 复用
    var rawMode = false;   // 复杂视图开关

    // 根据 currentReq 重绘正文（rawMode 时直接输出完整原始 JSON）
    function paint() {
      body.innerHTML = '';
      if (!currentReq) {
        body.appendChild(el('div', 'n8n-debug-empty', '该任务暂无下游 LLM 请求记录。'));
        return;
      }
      if (rawMode) {
        var pre = el('pre', 'n8n-debug-pre n8n-debug-raw');
        pre.textContent = JSON.stringify(currentReq, null, 2);
        body.appendChild(pre);
      } else {
        try {
          renderLLMRequestDebug(body, currentReq);
        } catch (e) {
          // 渲染异常与「加载失败」区分开，避免把前端 bug 伪装成接口问题。
          log('err', 'ui', 'taskDebug render failed:', String((e && e.message) || e));
          body.innerHTML = '';
          body.appendChild(el('div', 'n8n-debug-empty', '渲染失败：' + esc(String((e && e.message) || e))));
        }
      }
    }

    // 拉取并渲染最新 run-stats（测试按钮复用：清空弹窗 → 重新请求）
    function loadDebug() {
      body.innerHTML = '';
      body.appendChild(el('div', 'n8n-debug-hint', '加载中…'));
      api('GET', url).then(function (j) {
        if (!overlay.isConnected) return; // 用户已关闭
        if (!j) { currentReq = null; paint(); return; }
        var req = j.latestModelRequest;
        if (!req || !req.model) {
          currentReq = null;
          var st = (j.summary && j.summary.status) || '';
          body.innerHTML = '';
          body.appendChild(el('div', 'n8n-debug-empty',
            '该任务暂无下游 LLM 请求记录（状态：' + (st || '未知') + '）。\n' +
            '可能尚未运行、未走到模型节点，或运行审计已清理。可改用「运行统计」查看步骤轨迹。'));
          return;
        }
        currentReq = req;
        paint();
      }).catch(function (e) {
        if (!overlay.isConnected) return;
        currentReq = null;
        body.innerHTML = '';
        body.appendChild(el('div', 'n8n-debug-empty', '加载失败：' + esc(String((e && e.message) || e))));
      });
    }

    // 测试：重新清空并拉取最新 run-stats（只读重拉，不删除任何任务数据）
    testBtn.addEventListener('click', function () { loadDebug(); });

    // 复杂：切换原始 JSON 完整视图（含 _nodeRunId / _startedAt 等元字段）
    complexBtn.addEventListener('click', function () {
      rawMode = !rawMode;
      complexBtn.classList.toggle('active', rawMode);
      complexBtn.textContent = rawMode ? '简洁' : '复杂';
      paint();
    });

    // 复制：把输出格式 JSON 写入剪贴板（复用全局 copyTextWithHint，含 execCommand 降级 + 气泡提示）
    copyBtn.addEventListener('click', function () {
      if (!currentReq) { toast('暂无可复制的数据', 'warn'); return; }
      copyTextWithHint(JSON.stringify(currentReq, null, 2), copyBtn);
    });

    loadDebug();
  }

  /**
   * 可折叠区块：默认收缩；点击标题展开/收起。返回 {el, body, set}。
   * 注意：本文件另有一个旧版 collapsibleSection(title, content, expanded)（供 renderRoundCard 用），
   * 二者同名会被后者覆盖（函数声明提升，后者胜出），故此处必须用独立名字 —— 见 docs/reflection-graph-canvas-design.md R-11。
   */
  function dbgCollapsibleSection(title, subtitle, bodyEl, opts) {
    opts = opts || {};
    var wrap = el('div', 'n8n-debug-sec n8n-debug-sec-collapsible');
    if (opts.child) wrap.classList.add('n8n-debug-sec-child');
    var head = el('div', 'n8n-debug-sec-title n8n-debug-sec-head');
    var chevron = el('span', 'n8n-debug-chevron');
    chevron.innerHTML = CARET_SVG;
    head.appendChild(chevron);
    head.appendChild(el('span', 'n8n-debug-sec-bar'));
    var labelWrap = el('span', 'n8n-debug-sec-label-wrap');
    labelWrap.appendChild(el('span', 'n8n-debug-sec-label', title));
    if (subtitle) labelWrap.appendChild(el('span', 'n8n-debug-sec-subtitle', subtitle));
    head.appendChild(labelWrap);
    var body = el('div', 'n8n-debug-sec-body');
    if (bodyEl) body.appendChild(bodyEl);
    wrap.appendChild(head);
    wrap.appendChild(body);
    var expanded = false;
    function set(on) {
      expanded = on;
      body.style.display = on ? '' : 'none';
      chevron.style.transform = on ? 'rotate(90deg)' : '';
      head.classList.toggle('expanded', on);
    }
    head.addEventListener('click', function () { set(!expanded); });
    set(!!opts.defaultOpen); // 必须显式初始化：否则 body 保持默认可见，并非「默认收缩」
    return { el: wrap, body: body, set: set };
  }

  /** 渲染下游 LLM 请求详情（n8n 深色风格）：提交配置 + 提交工具 + 提交数据/消息。默认全部折叠。 */
  function renderLLMRequestDebug(body, req) {
    // 元信息：捕获自哪个节点运行、何时提交
    if (req._nodeRunId || req._startedAt) {
      var meta = el('div', 'n8n-debug-meta');
      if (req._nodeRunId) meta.appendChild(el('span', 'n8n-debug-chip n8n-chip-purple', '节点运行 ' + String(req._nodeRunId).slice(0, 10)));
      if (req._startedAt) meta.appendChild(el('span', 'n8n-debug-chip', '提交于 ' + fmtTime(req._startedAt)));
      body.appendChild(meta);
    }

    function cfgPill(label, val, kind) {
      var c = el('div', 'n8n-debug-pill' + (kind ? ' n8n-pill-' + kind : ''));
      c.appendChild(el('span', 'n8n-debug-pill-k', label));
      c.appendChild(el('span', 'n8n-debug-pill-v', (val == null || val === '') ? '—' : String(val)));
      return c;
    }

    // 1) 提交配置
    var cfgGrid = el('div', 'n8n-debug-grid');
    cfgGrid.appendChild(cfgPill('模型', req.model, 'accent'));
    cfgGrid.appendChild(cfgPill('温度', req.temperature));
    cfgGrid.appendChild(cfgPill('最大Token', req.max_tokens));
    cfgGrid.appendChild(cfgPill('流式', req.stream === true ? '开启' : (req.stream === false ? '关闭' : req.stream)));
    if (req.thinking) cfgGrid.appendChild(cfgPill('思考', typeof req.thinking === 'object' ? 'enabled' : req.thinking));
    if (req.reasoning_effort) cfgGrid.appendChild(cfgPill('推理强度', req.reasoning_effort, 'green'));
    if (req.tool_choice) cfgGrid.appendChild(cfgPill('工具选择', req.tool_choice));
    var toolCount = (req.tools && req.tools.length) || 0;
    cfgGrid.appendChild(cfgPill('工具数', toolCount + ' 个', toolCount > 0 ? 'accent' : ''));
    var shown = { model: 1, temperature: 1, max_tokens: 1, stream: 1, thinking: 1, reasoning_effort: 1, tool_choice: 1, tools: 1, messages: 1, stream_options: 1, _nodeRunId: 1, _startedAt: 1 };
    Object.keys(req).forEach(function (k) {
      if (shown[k]) return;
      cfgGrid.appendChild(cfgPill(k, typeof req[k] === 'object' ? JSON.stringify(req[k]) : req[k]));
    });
    body.appendChild(dbgCollapsibleSection('提交配置', '来源：配置层', cfgGrid).el);

    // 2) 提交工具
    var toolWrap = el('div', 'n8n-debug-tools');
    if (toolCount > 0) {
      (req.tools || []).forEach(function (tdef) {
        var fn = (tdef && tdef.function) || {};
        var name = fn.name || (tdef && tdef.name) || '(未命名)';
        var desc = fn.description || '';
        if (desc.length > 140) desc = desc.slice(0, 140) + '…';
        var tp = el('div', 'n8n-debug-tool');
        tp.appendChild(el('span', 'n8n-debug-tool-name', name));
        if (desc) tp.appendChild(el('span', 'n8n-debug-tool-desc', desc));
        toolWrap.appendChild(tp);
      });
    } else {
      toolWrap.appendChild(el('div', 'n8n-debug-empty', '（无工具 / 纯对话请求）'));
    }
    body.appendChild(dbgCollapsibleSection('提交工具', '(' + toolCount + ' 个)', toolWrap).el);

    // 3) 提交消息 / 数据
    var msgWrap = el('div', 'n8n-debug-msgs');
    var msgs = req.messages || [];
    if (msgs.length === 0) {
      msgWrap.appendChild(el('div', 'n8n-debug-empty', '（无消息）'));
    } else {
      msgs.forEach(function (m, i) { msgWrap.appendChild(renderDebugMessage(m, i)); });
    }
    body.appendChild(dbgCollapsibleSection('提交数据 · 消息', '(' + msgs.length + ' 条)', msgWrap).el);
  }

  /** 渲染单条提交消息：默认可折叠收缩；工具调用作为子项也默认可折叠收缩。 */
  function renderDebugMessage(m, idx) {
    var role = m.role || 'unknown';
    var card = el('div', 'n8n-debug-msg n8n-msg-' + role);
    var head = el('div', 'n8n-debug-msg-head n8n-debug-msg-head-collapsible');
    var chevron = el('span', 'n8n-debug-chevron');
    chevron.innerHTML = CARET_SVG;
    head.appendChild(chevron);
    head.appendChild(el('span', 'n8n-debug-msg-idx', '#' + (idx + 1)));
    head.appendChild(el('span', 'n8n-debug-role n8n-role-' + role, role));
    if (role === 'assistant' && m.tool_calls && m.tool_calls.length) {
      head.appendChild(el('span', 'n8n-debug-sub', '含工具调用 ×' + m.tool_calls.length));
    } else if (role === 'tool') {
      head.appendChild(el('span', 'n8n-debug-sub', '工具结果' + (m.tool_call_id ? ' · ' + m.tool_call_id : '')));
    } else if (role === 'system') {
      head.appendChild(el('span', 'n8n-debug-sub', '系统提示'));
    }
    card.appendChild(head);

    var content = el('div', 'n8n-debug-msg-body');
    if (role === 'assistant' && m.tool_calls && m.tool_calls.length) {
      m.tool_calls.forEach(function (tc, ti) {
        content.appendChild(renderDebugToolCall(tc, ti, true));
      });
      if (m.content) {
        var at = el('div', 'n8n-debug-text');
        at.textContent = m.content;
        content.appendChild(at);
      }
    } else {
      var c = m.content;
      if (typeof c === 'string') {
        var tx = el('div', 'n8n-debug-text');
        tx.textContent = c;
        content.appendChild(tx);
      } else if (c && Array.isArray(c)) {
        c.forEach(function (part) {
          if (!part) return;
          if (part.type === 'text') {
            var pt = el('div', 'n8n-debug-text');
            pt.textContent = part.text;
            content.appendChild(pt);
          } else if (part.type === 'image_url' || part.type === 'image') {
            content.appendChild(el('div', 'n8n-debug-sub', '[图片内容 ' + part.type + ']'));
          } else {
            content.appendChild(el('div', 'n8n-debug-sub', '[非文本块 ' + (part.type || '?') + ']'));
          }
        });
      } else if (c != null) {
        var pre2 = el('pre', 'n8n-debug-pre');
        pre2.textContent = JSON.stringify(c, null, 2);
        content.appendChild(pre2);
      } else {
        content.appendChild(el('div', 'n8n-debug-sub', '（空内容）'));
      }
    }
    card.appendChild(content);

    var expanded = false;
    content.style.display = 'none';
    head.addEventListener('click', function () {
      expanded = !expanded;
      content.style.display = expanded ? '' : 'none';
      chevron.style.transform = expanded ? 'rotate(90deg)' : '';
      head.classList.toggle('expanded', expanded);
    });
    return card;
  }

  /** 渲染单条工具调用：默认折叠，点击函数名展开参数。 */
  function renderDebugToolCall(tc, idx, collapsed) {
    var fn = tc.function || {};
    var wrap = el('div', 'n8n-debug-tc');
    var head = el('div', 'n8n-debug-tc-head');
    var chevron = el('span', 'n8n-debug-chevron');
    chevron.innerHTML = CARET_SVG;
    head.appendChild(chevron);
    head.appendChild(el('span', 'n8n-debug-tc-name', fn.name || ''));
    wrap.appendChild(head);

    var args = fn.arguments;
    if (typeof args === 'string') { try { args = JSON.parse(args); } catch (e) {} }
    var pre = el('pre', 'n8n-debug-pre');
    pre.textContent = (typeof args === 'string') ? args : JSON.stringify(args, null, 2);
    var body = el('div', 'n8n-debug-tc-body');
    body.appendChild(pre);
    wrap.appendChild(body);

    var expanded = !collapsed;
    body.style.display = collapsed ? 'none' : '';
    chevron.style.transform = collapsed ? '' : 'rotate(90deg)';
    head.addEventListener('click', function () {
      expanded = !expanded;
      body.style.display = expanded ? '' : 'none';
      chevron.style.transform = expanded ? 'rotate(90deg)' : '';
      head.classList.toggle('expanded', expanded);
    });
    return wrap;
  }
  function deleteSessionTask(t) {
    if (!t.id || !S.worker) return;
    confirmDialog('删除任务「' + (t.userText || t.id).slice(0, 30) + '」？\n将同时删除该任务的关联消息记录。').then(function (ok) {
      if (!ok) return;
      deleteSessionTaskById(t.id, false);
    });
  }

  /** 实际删除任务。silent=true 时不弹 toast，用于发送前批量清理。 */
  function deleteSessionTaskById(taskId, silent) {
    if (!taskId || !S.worker) return Promise.resolve();
    return fetch(API + '/' + S.worker.id + '/session-tasks/' + taskId, { method: 'DELETE' })
      .then(function (r) { return r.json(); })
      .then(function (j) {
        if (j.ok !== false) {
          if (!silent) toast('已删除（消息 ' + (j.data && j.data.messages || 0) + ' 条）', 'ok');
          loadHistory().catch(function () {});
          loadSessionTasks().catch(function () {});
        } else {
          if (!silent) toast(j.message || '删除失败', 'err');
        }
      })
      .catch(function () { if (!silent) toast('删除失败', 'err'); });
  }

  /**
   * 发送前：只删除本会话的「空壳任务」——非运行中 **且** 无任何产出（无 assistant 回复、无气泡）。
   *
   * ⚠️ 历史缺陷：旧实现删除「所有非运行中任务」，而后端删除任务会级联删 messages + chat_events
   * （task_store.go::DeleteByID），等于每发一条新消息就把上一轮的会话上下文与聊天气泡清空。
   * 现在只清「空壳」（排队未执行 / 启动即失败、什么都没留下的任务），有真实产出的任务一律保留。
   * hasOutput 由后端下发（GET /session-tasks 与 SSE 任务列表，TaskStore.TaskIDsWithOutput）；
   * 字段缺失/旧数据时保守视为「有产出」，宁可不删，避免误删历史。
   */
  function deleteNonRunningSessionTasks() {
    if (!S.worker || !S.sessionId) return Promise.resolve();
    var tasks = (S.sessionTasks || []).filter(function (t) {
      if (!t.id || t.status === 'running') return false;
      return t.hasOutput === false;
    });
    if (!tasks.length) return Promise.resolve();
    return Promise.all(tasks.map(function (t) { return deleteSessionTaskById(t.id, true); }));
  }

  // ---- 任务产物查看（内联展开/收起）----

  function toggleTaskArtifacts(taskId, rowEl, btnEl) {
    if (!S.worker || !S.sessionId) { toast('请先选择 worker 和会话', 'warn'); return; }
    var existing = rowEl.querySelector('.task-artifacts-panel');
    if (existing) {
      // 已展开 → 收起
      existing.remove();
      btnEl.classList.remove('active');
      return;
    }
    // 展开：先显示 loading 面板
    var panel = el('div', 'task-artifacts-panel');
    panel.innerHTML = '<span class="art-loading">加载中\u2026</span>';
    rowEl.appendChild(panel);
    btnEl.classList.add('active');
    fetch(API + '/' + S.worker.id + '/session-tasks/' + taskId + '/artifacts?sessionId=' + encodeURIComponent(S.sessionId))
      .then(function (r) { return r.json(); })
      .then(function (j) {
        if (!panel.isConnected) return; // 已被移除
        panel.innerHTML = '';
        if (j.ok === false) {
          panel.appendChild(el('span', 'art-err', j.message || '加载失败'));
          return;
        }
        var files = (j.data && j.data.artifacts) || [];
        var count = (j.data && j.data.count) || 0;
        if (count === 0) {
          panel.appendChild(el('span', 'art-empty', '\uFF08\u65E0\u6587\u4EF6\u4EA7\u51FA\uFF09'));
          return;
        }
        var list = el('ul', 'art-file-list');
        files.forEach(function (f) {
          var item = el('li', 'art-file-item');
          var icon = el('span', 'art-file-icon', '📄'); // 📄
          var name = el('span', 'art-file-name', f);
          item.appendChild(icon);
          item.appendChild(name);
          // 产物直达：点击经文件弹窗打开（html 可渲染预览）。
          item.title = '点击打开：' + f;
          item.style.cursor = 'pointer';
          (function (path) {
            item.addEventListener('click', function () { openFile(path); });
          })(f);
          list.appendChild(item);
        });
        var header = el('div', 'art-header');
        header.appendChild(el('span', 'art-count', count + ' \u4E2A\u6587\u4EF6'));
        panel.appendChild(header);
        panel.appendChild(list);
      })
      .catch(function () {
        if (panel.isConnected) panel.innerHTML = '<span class="art-err">\u52A0\u8F7D\u5931\u8D25</span>';
      });
  }

  // 任务运行统计：点击任务行「📈」按钮，展开/收起该次运行的摘要与步骤轨迹。
  // 数据由后端 /api/ai/workers/:wid/tasks/:tid/run-stats 聚合（agentloop_runs + agentloop_node_runs + chat_events）。
  function toggleTaskStats(taskId, rowEl, btnEl) {
    if (!S.worker) { toast('\u8BF7\u5148\u9009\u62E9 worker', 'warn'); return; }
    var modal = $('#taskStatsModal');
    var body = $('#taskStatsBody');
    if (!modal || !body) { toast('\u7EDF\u8BA1\u5F39\u7A97\u672A\u5C31\u7EEA', 'err'); return; }
    var taskLabel = (rowEl && rowEl.querySelector('.mpreview')) ? rowEl.querySelector('.mpreview').textContent : '';
    $('#taskStatsTitle').textContent = '\u4EFB\u52A1\u8FD0\u884C\u7EDF\u8BA1' + (taskLabel ? ' · ' + taskLabel.slice(0, 24) : '');
    body.innerHTML = '<span class="ts-loading">\u52A0\u8F7D\u4E2D\u2026</span>';
    modal.hidden = false; // 打开弹窗（close 由全局 data-close / Esc 处理）
    var url = API + '/' + encodeURIComponent(S.worker.id) + '/tasks/' + encodeURIComponent(taskId) + '/run-stats';
    api('GET', url).then(function (j) {
      if (modal.hidden) return; // 用户已关闭弹窗
      if (!j) { body.innerHTML = '<span class="ts-err">\u65E0\u6570\u636E</span>'; return; }
      renderTaskStats(body, j);
    }).catch(function (e) {
      if (!modal.hidden) body.innerHTML = '<span class="ts-err">\u52A0\u8F7D\u5931\u8D25\uFF1A' + esc(String(e && e.message || e)) + '</span>';
    });
  }

  // 渲染运行统计面板：上方摘要网格，下方步骤轨迹表格。
  function renderTaskStats(panel, j) {
    panel.innerHTML = '';
    var sum = j.summary || {};
    // 摘要网格
    var grid = el('div', 'ts-grid');
    function kv(k, v, cls) {
      var cell = el('div', 'ts-cell' + (cls ? ' ' + cls : ''));
      cell.appendChild(el('span', 'ts-k', k));
      cell.appendChild(el('span', 'ts-v', v == null || v === '' ? '\u2014' : String(v)));
      return cell;
    }
    var dur = sum.durationMs ? (sum.durationMs / 1000) : 0;
    var durStr = dur >= 60 ? (Math.floor(dur / 60) + '\u5206' + (dur % 60 ? (dur % 60) + '\u79D2' : '')) : (dur + '\u79D2');
    grid.appendChild(kv('\u5F00\u59CB', sum.startTime ? fmtTime(sum.startTime) : ''));
    grid.appendChild(kv('\u7ED3\u675F', sum.endTime ? fmtTime(sum.endTime) : ''));
    grid.appendChild(kv('\u603B\u8017\u65F6', durStr));
    grid.appendChild(kv('\u72B6\u6001', sum.status || ''));
    grid.appendChild(kv('\u9000\u51FA\u539F\u56E0', sum.exitReason || '', sum.exitReason ? 'ts-err-cell' : ''));
    grid.appendChild(kv('\u6A21\u578B\u8C03\u7528', sum.modelCalls != null ? sum.modelCalls + ' \u6B21' : ''));
    grid.appendChild(kv('\u5B8C\u6210\u6B65\u6570', sum.steps != null ? sum.steps + ' \u6B65' : ''));
    grid.appendChild(kv('\u4F7F\u7528\u6A21\u578B', sum.model || ''));
    panel.appendChild(grid);
    // 步骤轨迹
    var traj = j.stepTrajectory || [];
    var msgs = j.messages || [];
    if (traj.length === 0 && msgs.length === 0) {
      panel.appendChild(el('div', 'ts-empty', j.hasRun ? '\uFF08\u65E0\u8282\u70B9\u8FD0\u884C\u8BB0\u5F55\uFF09' : '\uFF08\u8BE5\u4EFB\u52A1\u672A\u8D70\u5F15\u64CD\u753B\u5E03\uFF0C\u4EE5 chat_events \u63A8\u5BFC\uFF09'));
    }
    if (traj.length > 0) {
      var tbl = el('table', 'ts-traj');
      var thead = el('thead');
      thead.innerHTML = '<tr><th>#</th><th>\u8282\u70B9</th><th>\u72B6\u6001</th><th>\u8017\u65F6</th><th>\u4EA7\u51FA\u9884\u89C8</th></tr>';
      tbl.appendChild(thead);
      var tbody = el('tbody');
      traj.forEach(function (nr, i) {
        var tr = el('tr');
        var stepDur = (nr.endedAt && nr.startedAt && nr.endedAt > nr.startedAt) ? Math.round((nr.endedAt - nr.startedAt) / 1000) + '\u79D2' : '\u2014';
        var out = nr.output || '';
        if (out.length > 80) out = out.slice(0, 80) + '\u2026';
        tr.innerHTML = '<td>' + (i + 1) + '</td>' +
          '<td>' + esc(nr.nodeType || '') + '</td>' +
          '<td>' + esc(nr.status || '') + '</td>' +
          '<td>' + esc(stepDur) + '</td>' +
          '<td class="ts-out">' + esc(out) + '</td>';
        tbody.appendChild(tr);
      });
      tbl.appendChild(tbody);
      var cap = el('div', 'ts-cap', '\u6B65\u9AA4\u8F68\u8FF9\uff08' + traj.length + ' \u4E2A\u8282\u70B9\u8FD0\u884C\uff09');
      panel.appendChild(cap);
      panel.appendChild(tbl);
    } else if (msgs.length > 0) {
      // 无 run：用 chat_events 时间线作为轨迹兜底
      var mtbl = el('table', 'ts-traj');
      var mhead = el('thead');
      mhead.innerHTML = '<tr><th>#</th><th>\u89D2\u8272</th><th>\u65F6\u95F4</th><th>\u9884\u89C8</th></tr>';
      mtbl.appendChild(mhead);
      var mbody = el('tbody');
      msgs.forEach(function (m, i) {
        var tr = el('tr');
        tr.innerHTML = '<td>' + (i + 1) + '</td>' +
          '<td>' + esc(m.role || '') + '</td>' +
          '<td>' + esc(m.createdAt ? fmtTime(m.createdAt) : '') + '</td>' +
          '<td class="ts-out">' + esc(m.preview || '') + '</td>';
        mbody.appendChild(tr);
      });
      mtbl.appendChild(mbody);
      var mcap = el('div', 'ts-cap', 'chat_events \u8BB0\u5F55\uff08' + msgs.length + ' \u6761\uff0C\u65E0\u5F15\u64CD\u753B\u5E03 run\uff09');
      panel.appendChild(mcap);
      panel.appendChild(mtbl);
    }
  }

  function loadTodos() {
    if (!S.worker) return Promise.resolve();
    var url = API + '/' + S.worker.id + '/todo-list' + (S.sessionId ? '?sessionId=' + encodeURIComponent(S.sessionId) : '');
    return api('GET', url).then(function (list) { renderTodos(list || []); });
  }

  function todoStatusInfo(s) {
    if (s === 'in_progress') return { label: '进行中', cls: 'prog' };
    if (s === 'completed') return { label: '已完成', cls: 'done' };
    return { label: '待办', cls: 'pend' };
  }

  function renderTodos(list) {
    var ul = $('#todoList');
    ul.innerHTML = '';
    $('#todoEmpty').style.display = list.length ? 'none' : 'block';
    list.forEach(function (t) {
      var info = todoStatusInfo(t.status);
      var li = el('li', 'msg-item');
      var top = el('div', 'mtop');
      top.appendChild(el('span', 'tstatus ' + info.cls, info.label));
      if (t.seq != null) top.appendChild(el('span', 'mseq', '#' + t.seq));
      top.appendChild(el('span', 'mtime', t.createdAt ? fmtTime(t.createdAt) : ''));
      li.appendChild(top);
      if (t.title) li.appendChild(el('div', 'ttitle', t.title));
      if (t.description) li.appendChild(el('div', 'tdesc', t.description));
      if (t.activeForm) li.appendChild(el('div', 'tactive', '↻ ' + t.activeForm));
      li.appendChild(el('div', 'mmeta', (t.sessionId || '') + (t.updatedAt ? ' · 更新 ' + fmtTime(t.updatedAt) : '')));
      ul.appendChild(li);
    });
  }

  // ============================================================ Timeline 逐轮追踪
  var TL_ARROW = CARET_SVG;

  // -----------------------------------------------------------------
  // 通用 timeline 节点构造器（被 renderRoundTraces 复用）。
  //   color      - data-color 主题色（round/round-loop）
  //   label      - head 主标签
  //   metaHTML   - head 右侧一段 HTML（含 chip 等）
  //   iconKey    - tl-dot 内 SVG icon 名；传 'round'/'round-loop' 时会渲染轮次数字
  //   bodyHTML   - 可折叠内容区
  //   dotText    - 仅在 iconKey 为 'round'/'round-loop' 时使用（圆内数字替代 SVG）
  // -----------------------------------------------------------------
  function tlNode(color, label, metaHTML, iconKey, bodyHTML, dotText) {
    var n = el('div', 'tl-node');
    n.setAttribute('data-color', color);
    var dot = el('div', 'tl-dot');
    var useRoundNum = (iconKey === 'round' || iconKey === 'round-loop');
    if (useRoundNum) {
      var numSpan = el('span', 'tl-dot-num');
      numSpan.textContent = dotText != null ? String(dotText) : '';
      dot.appendChild(numSpan);
    }
    // 其它 iconKey 走空圆点（早期 6 段 trace 已删除，TL_ICONS 表不再维护）
    dot.addEventListener('click', function (e) { e.stopPropagation(); toggleNode(n); });
    n.appendChild(dot);
    var arrow = el('span', 'tl-arrow');
    arrow.innerHTML = TL_ARROW;
    arrow.addEventListener('click', function (e) { e.stopPropagation(); toggleNode(n); });
    n.appendChild(arrow);
    var head = el('div', 'tl-head');
    head.appendChild(el('span', 'tl-label', label));
    if (metaHTML) {
      var metaWrap = el('span', 'tl-meta');
      if (typeof metaHTML === 'string') metaWrap.textContent = metaHTML;
      else metaWrap.appendChild(metaHTML);
      head.appendChild(metaWrap);
    }
    head.addEventListener('click', function () { toggleNode(n); });
    n.appendChild(head);
    if (bodyHTML) {
      var body = el('div', 'tl-body');
      if (typeof bodyHTML === 'string') body.innerHTML = bodyHTML;
      else body.appendChild(bodyHTML);
      n.appendChild(body);
    }
    return n;
  }

  // 拉取并渲染逐轮调用追踪（细粒度）：每轮提交消息[来源标注] + 模型返回 + 空转逐字对比。
  // taskId 非空时仅拉取该任务的逐轮追踪（一次任务对应一次 Run 的所有轮次）。
  function loadRoundTraces(sessionId, traceId, taskId) {
    var panel = $('#roundTraceList');
    if (!panel) return;
    panel.innerHTML = '<div class="rt-loading">加载逐轮明细…</div>';
    if (!S.worker || !sessionId) { panel.innerHTML = '<div class="rt-empty">无会话，无法加载逐轮明细</div>'; return; }
    var url = API + '/' + S.worker.id + '/round-traces?limit=200' +
      '&sessionId=' + encodeURIComponent(sessionId) +
      (traceId ? '&traceId=' + encodeURIComponent(traceId) : '') +
      (taskId ? '&taskId=' + encodeURIComponent(taskId) : '');
    api('GET', url).then(function (data) {
      // 接口同时返回 roundTraces 和 nodeRuns
      var roundTraces = (data && data.roundTraces) || [];
      var nodeRuns = (data && data.nodeRuns) || [];
      renderRoundTraces(roundTraces, nodeRuns);
    }).catch(function (e) {
      panel.innerHTML = '<div class="rt-empty">逐轮明细加载失败：' + (e && e.message ? e.message : e) + '</div>';
    });
  }

  // 渲染逐轮追踪列表：优先按节点分组树形折叠，无 node_runs 时退化为按轮次平铺。
  function renderRoundTraces(list, nodeRuns) {
    var panel = $('#roundTraceList');
    if (!panel) return;
    panel.innerHTML = '';
    if (!list.length && !(nodeRuns && nodeRuns.length)) {
      panel.appendChild(el('div', 'rt-empty', '本轮运行暂无逐轮追踪记录（可能调用在进入循环前已失败）。'));
      return;
    }
    // 有 node_runs 时，按节点分组渲染树形结构
    if (nodeRuns && nodeRuns.length) {
      renderNodeTree(list, nodeRuns, panel);
      return;
    }
    // 无 node_runs 时，退化为原来的按轮次平铺
    var nodes = [];
    list.forEach(function (rt) {
      var n = renderRoundCard(rt);
      panel.appendChild(n);
      nodes.push(n);
    });
    for (var i = 0; i < nodes.length; i++) nodes[i].classList.add('collapsed');
  }

  // 节点类型 → 中文名称映射
  function nodeTypeLabel(type) {
    var map = {
      'start': '开始节点',
      'model': '模型节点',
      'tools': '工具节点',
      'judge': '判断节点',
      'branch': '分支节点',
      'intent': '意图分流节点',
      'validate': '验证节点',
      'plan': '规划节点',
      'summarize': '观察摘要节点',
      'compact': '上下文压缩节点',
      'repl': '代码执行节点',
      'e2e': '端到端节点',
      'end': '结束节点'
    };
    return map[type] || (type ? type + '节点' : '未知节点');
  }

  // 节点状态 → 徽章样式
  function nodeStatusBadge(status) {
    var cls = 'rt-node-badge';
    var label = status || '未知';
    if (status === 'done' || status === 'completed') { cls += ' done'; label = '完成'; }
    else if (status === 'error' || status === 'failed') { cls += ' error'; label = '出错'; }
    else if (status === 'running') { cls += ' running'; label = '运行中'; }
    else if (status === 'skipped') { cls += ' skipped'; label = '跳过'; }
    else if (status === 'stopped' || status === 'aborted') { cls += ' stopped'; label = '已停止'; }
    else if (status === 'pending') { cls += ' pending'; label = '待执行'; }
    return '<span class="' + cls + '">' + label + '</span>';
  }

  // 全局执行序号 → 带圈数字角标 ① ② ③ …
  function circledNum(n) {
    var circled = ['①','②','③','④','⑤','⑥','⑦','⑧','⑨','⑩','⑪','⑫','⑬','⑭','⑮','⑯','⑰','⑱','⑲','⑳'];
    if (n >= 1 && n <= 20) return circled[n - 1];
    return '(' + n + ')';
  }

  // 节点是否调用大模型（来自需求文档 4.4 索引）：true=调LLM / false=纯逻辑 / 'skip'=命中 skipped 三态未调
  function nodePowerInfo(type, nr) {
    var judge = (nr && nr.judge) || {};
    switch (type) {
      case 'model': return { cls: 'llm', tag: '调LLM' };
      case 'judge': return { cls: 'llm', tag: '调LLM' };
      case 'validate': return { cls: 'llm', tag: '调LLM' };
      case 'e2e':
        if (judge.skipped) return { cls: 'skip', tag: '跳过·未调LLM' };
        return { cls: 'llm', tag: '调LLM' };
      case 'intent':
        if (judge.intent === undefined) return { cls: 'logic', tag: '纯逻辑' }; // 未配意图规则：透传不调模型
        return { cls: 'llm', tag: '调LLM·意图分类' };
      // plan 只在 generate/replan 时调模型（responseJson.raw 有值）；queue 模式纯推进游标。
      case 'plan':
        if (!(nr && nr.responseJson && nr.responseJson.raw)) return { cls: 'logic', tag: '纯逻辑·取下一步' };
        return { cls: 'llm', tag: '调LLM·规划' };
      // summarize 在上游产出不长时零成本透传（不写 responseJson）。
      case 'summarize':
        if (!(nr && nr.responseJson && Object.keys(nr.responseJson).length)) return { cls: 'logic', tag: '纯逻辑·透传' };
        return { cls: 'llm', tag: '调LLM·压缩' };
      // compact 是否烧了 LLM 只取决于「这次真压了没有」：报告里的 summaryCallCount 是后端
      // 数出来的真实摘要次数（0 = 未触发/detect/被护栏放弃），不能拿 responseJson 是否有值来猜——
      // 压缩节点每次执行都写报告，包括没压的那次。
      case 'compact':
        var cr = nr && nr.responseJson && nr.responseJson.report;
        if (cr && cr.summaryCallCount > 0) return { cls: 'llm', tag: '调LLM·压缩' };
        if (cr && cr.mode === 'detect') return { cls: 'logic', tag: '纯逻辑·只检测' };
        return { cls: 'logic', tag: '纯逻辑·未触发' };
      // repl 自身不调模型，只把代码投进常驻内核执行。
      case 'repl':
        return { cls: 'logic', tag: '纯逻辑·内核执行' };
      default: return { cls: 'logic', tag: '纯逻辑' };
    }
  }

  // 通用折叠/展开绑定
  function bindToggle(headEl, bodyEl, arrowEl) {
    headEl.style.cursor = 'pointer';
    headEl.addEventListener('click', function () {
      var isOpen = bodyEl.style.display !== 'none';
      bodyEl.style.display = isOpen ? 'none' : 'block';
      if (arrowEl) arrowEl.textContent = isOpen ? '▶' : '▼';
    });
  }

  // 判断节点细化：解析 Judgment JSON，显示详细判定信息
  function renderJudgeDetail(judgeJson) {
    var frag = document.createDocumentFragment();
    if (!judgeJson || !Object.keys(judgeJson).length) {
      frag.appendChild(el('div', 'rt-empty', '无判定结果'));
      return frag;
    }

    // 意图分流节点：判定通道里放的是分类结果（intent + raw），没有 pass/score 语义。
    if (judgeJson.intent !== undefined) {
      var iRow = el('div', 'rt-judge-result');
      if (judgeJson.intent) {
        iRow.appendChild(el('span', 'rt-judge-badge pass', '意图：' + judgeJson.intent));
      } else {
        iRow.appendChild(el('span', 'rt-judge-badge skipped', '⚠ 未识别意图（走默认走向）'));
      }
      frag.appendChild(iRow);
      if (judgeJson.raw) {
        frag.appendChild(el('div', 'rt-sub sub2', '模型原始输出'));
        var rawPre0 = el('pre', 'rt-node-pre');
        rawPre0.textContent = String(judgeJson.raw);
        frag.appendChild(rawPre0);
      }
      return frag;
    }

    // 判定结果概览
    var pass = judgeJson.pass;
    var score = judgeJson.score;
    var skipped = judgeJson.skipped;
    var skipReason = judgeJson.skipReason;
    var issues = judgeJson.issues || [];

    // 结果徽章
    var resultRow = el('div', 'rt-judge-result');
    if (skipped) {
      resultRow.appendChild(el('span', 'rt-judge-badge skipped', '⚠ 不适用'));
      if (skipReason) {
        resultRow.appendChild(el('span', 'rt-judge-reason', '原因：' + skipReason));
      }
    } else if (pass) {
      resultRow.appendChild(el('span', 'rt-judge-badge pass', '✓ 通过'));
      if (score !== undefined) {
        resultRow.appendChild(el('span', 'rt-judge-score', '分数：' + score));
      }
    } else {
      resultRow.appendChild(el('span', 'rt-judge-badge fail', '✗ 不通过'));
      if (score !== undefined) {
        resultRow.appendChild(el('span', 'rt-judge-score', '分数：' + score));
      }
    }
    frag.appendChild(resultRow);

    // 问题列表
    if (issues.length) {
      frag.appendChild(el('div', 'rt-sub sub2', '发现的问题（' + issues.length + ' 个）'));
      var issuesWrap = el('div', 'rt-issues');
      issues.forEach(function (issue, i) {
        var row = el('div', 'rt-issue-item', (i + 1) + '. ' + issue);
        issuesWrap.appendChild(row);
      });
      frag.appendChild(issuesWrap);
    }

    // 原始 JSON
    var rawSec = el('div', 'rt-node-subsection');
    var rawHead = el('div', 'rt-node-subsection-head');
    rawHead.appendChild(el('span', 'rt-node-subsection-arrow', '▶'));
    rawHead.appendChild(el('span', 'rt-node-subsection-title', '原始判定数据'));
    var rawBody = el('div', 'rt-node-subsection-body');
    rawBody.style.display = 'none';
    var rawPre = el('pre', 'rt-node-pre');
    rawPre.textContent = JSON.stringify(judgeJson, null, 2);
    rawBody.appendChild(rawPre);
    rawSec.appendChild(rawHead);
    rawSec.appendChild(rawBody);
    frag.appendChild(rawSec);
    bindToggle(rawHead, rawBody, rawHead.querySelector('.rt-node-subsection-arrow'));

    return frag;
  }

  // 按节点分组渲染树形结构
  // ========== 工具函数：创建二级折叠区 ==========
  function makeSection(title, contentBuilder) {
    var sec = el('div', 'rt-node-section');
    var head = el('div', 'rt-node-section-head');
    head.appendChild(el('span', 'rt-node-section-arrow', '▶'));
    head.appendChild(el('span', 'rt-node-section-title', title));
    var body = el('div', 'rt-node-section-body');
    body.style.display = 'none';
    
    if (typeof contentBuilder === 'function') {
      contentBuilder(body);
    }
    
    sec.appendChild(head);
    sec.appendChild(body);
    bindToggle(head, body, head.querySelector('.rt-node-section-arrow'));
    return sec;
  }

  // ========== 工具函数：创建「键 → 值」行（复用 .rt-cfg-kv 样式）==========
  function makeKV(label, value) {
    var kv = el('div', 'rt-cfg-kv');
    kv.appendChild(el('span', 'rt-cfg-k', label));
    kv.appendChild(el('span', 'rt-cfg-v', value == null ? '' : String(value)));
    return kv;
  }

  // ========== 工具函数：创建子折叠区 ==========
  function makeSubSection(title, contentBuilder) {
    var sec = el('div', 'rt-node-subsection');
    var head = el('div', 'rt-node-subsection-head');
    head.appendChild(el('span', 'rt-node-subsection-arrow', '▶'));
    head.appendChild(el('span', 'rt-node-subsection-title', title));
    var body = el('div', 'rt-node-subsection-body');
    body.style.display = 'none';
    
    if (typeof contentBuilder === 'function') {
      contentBuilder(body);
    }
    
    sec.appendChild(head);
    sec.appendChild(body);
    bindToggle(head, body, head.querySelector('.rt-node-subsection-arrow'));
    return sec;
  }

  function renderNodeTree(roundTraces, nodeRuns, panel) {
    var rtList = roundTraces.slice();
    var modelRtIdx = 0;
    var treeRoot = el('div', 'rt-node-tree-root');
    // 手动刷新携带的折叠态（manualTraceRefresh 收集）；初次打开为 null，走默认首节点展开。
    var rtOpen = S._rtOpenState || null;
    S._rtOpenState = null;

    // 运行级汇总（供结束节点「结果汇总」与工具节点结果 join 用，一次遍历算完）：
    // maxRound 全运行最大轮次；totalTokens 各模型节点 usage.total 累加；
    // toolCallCount 各模型节点 responseJson.toolCalls 计数累加；
    // modelReqMsgsByRound[round] 模型节点 requestJson.messages（ToAPI 形状，tool 结果带 tool_call_id/name）；
    // modelRespCallsByRound[round] 模型节点 responseJson.toolCalls 原文（{id,function:{name,arguments}}）。
    var runAgg = { maxRound: 0, nodeCount: 0, totalTokens: 0, toolCallCount: 0 };
    var modelReqMsgsByRound = {};
    var modelRespCallsByRound = {};
    nodeRuns.forEach(function (r) {
      if (!r || r.status === 'pending') return;
      runAgg.nodeCount++;
      if (r.round > runAgg.maxRound) runAgg.maxRound = r.round;
      if ((r.nodeType || r.node_type) !== 'model') return;
      var resp = r.responseJson || r.response_json || {};
      var usage = resp.usage || {};
      runAgg.totalTokens += (+usage.total) || 0;
      var tcs = Array.isArray(resp.toolCalls) ? resp.toolCalls : [];
      runAgg.toolCallCount += tcs.length;
      if (r.round != null) {
        modelRespCallsByRound[r.round] = tcs;
        var rq = r.requestJson || r.request_json || {};
        if (Array.isArray(rq.messages)) modelReqMsgsByRound[r.round] = rq.messages;
      }
    });

    nodeRuns.forEach(function (nr, idx, arr) {
      if (nr.status === 'pending') return;

      var nodeType = nr.nodeType || nr.node_type || 'unknown';
      // 执行过程以「节点名称」为标题：轨迹重建路径带 name（如「模型思考」「是否调用工具」），
      // 画布引擎路径无独立 name 时回退到类型标签。有 name 时再附一个类型小标签，便于对照节点类型。
      var nodeName = nr.name || nodeTypeLabel(nodeType);
      var statusBadge = nodeStatusBadge(nr.status);
      var duration = nr.endedAt && nr.startedAt ? (nr.endedAt - nr.startedAt) + 'ms' : '—';
      var roundInfo = nr.round ? '第 ' + nr.round + ' 轮' : '';

      // 模型节点按顺序取对应的 round_traces
      var rt = {};
      if (nodeType === 'model' && modelRtIdx < rtList.length) {
        rt = rtList[modelRtIdx];
        modelRtIdx++;
      }

      var rtMsgs = rtArray(rt.submittedMessages);
      var rtCfg = rtObject(rt.submittedConfig);
      var rtTools = rtArray(rt.submittedTools);
      var rtTokens = rtObject(rt.returnedTokens);
      var rtToolCalls = rtArray(rt.returnedToolCalls);
      var rtToolsExec = rtArray(rt.toolsExecuted);

      // round_traces 缺失回退：agentloop 画布路径不写 round_traces（仅旧 DefaultAgent 写），
      // 模型节点的 rt 恒为空。提交参数改从节点自带 request_json 取（ModelExecutor 在
      // 「请求已组装、尚未提交」时即时落库的真实请求体），返回详情从 response_json 取，
      // 保证「模型思考」节点始终能对照「本次提交了什么 ↔ 产出了什么」。
      var modelReqJ = (nodeType === 'model' && nr.requestJson) || {};
      var modelRespJ = (nodeType === 'model' && nr.responseJson) || {};
      var effMsgs = rtMsgs.length ? rtMsgs : rtArray(modelReqJ.messages);
      var effCfg = rtCfg;
      if (!Object.keys(effCfg).length && (modelReqJ.model || modelReqJ.temperature != null)) {
        effCfg = {};
        if (modelReqJ.model) effCfg.model = modelReqJ.model;
        if (modelReqJ.temperature != null) effCfg.temperature = modelReqJ.temperature;
        if (modelReqJ.max_tokens) effCfg.max_tokens = modelReqJ.max_tokens;
        if (modelReqJ.tool_choice) effCfg.tool_choice = modelReqJ.tool_choice;
        if (modelReqJ.reasoning_effort) effCfg.reasoning_effort = modelReqJ.reasoning_effort;
        if (modelReqJ.thinking) effCfg.thinking = 'enabled';
        if (modelReqJ.stream != null) effCfg.stream = modelReqJ.stream;
      }
      // request/response 里的 tools / toolCalls 是 OpenAI 线上格式（function 内嵌），摊平成渲染器期望的结构。
      // 注意：round_traces 存的 submittedTools 与 request_json 存的 tools 是同一形状，都必须过归一化；
      // 此前只有回退分支做映射，round_traces 非空时直接用原文导致全部渲染成 unknown。
      var normTool = function (t) {
        if (typeof t === 'string') return { name: t, description: '', parameters: {} };
        var fn = (t && t.function) || {};
        return { name: fn.name || (t && t.name) || 'unknown', description: fn.description || (t && t.description) || '', parameters: fn.parameters || (t && t.parameters) || {} };
      };
      var effTools = (rtTools.length ? rtTools : rtArray(modelReqJ.tools)).map(normTool);
      var effToolCalls = rtToolCalls.length ? rtToolCalls : rtArray(modelRespJ.toolCalls).map(function (tc) {
        var fn = (tc && tc.function) || {};
        return { name: fn.name || (tc && tc.name) || 'unknown', arguments: fn.arguments != null ? fn.arguments : (tc && tc.arguments) };
      });
      var effTokens = (rtTokens.prompt || rtTokens.completion || rtTokens.total) ? rtTokens : {
        prompt: modelRespJ.usage && modelRespJ.usage.promptTokens,
        completion: modelRespJ.usage && modelRespJ.usage.completionTokens,
        total: modelRespJ.usage && modelRespJ.usage.totalTokens
      };
      var effContent = rt.returnedContent || modelRespJ.content || '';
      var effReasoning = rt.returnedReasoning || modelRespJ.reasoning || '';

      // 构建一级节点
      var nodeWrap = el('div', 'rt-node-tree-node');
      nodeWrap.setAttribute('data-nrid', nr.id || ('idx' + idx));

      // 标题行
      var head = el('div', 'rt-node-tree-head');
      var arrow = el('span', 'rt-node-tree-arrow', idx === 0 ? '▼' : '▶');
      var idxBadge = el('span', 'rt-node-idx', circledNum(idx + 1));
      var title = el('span', 'rt-node-tree-title', nodeName);
      var meta = el('span', 'rt-node-tree-meta');
      var power = nodePowerInfo(nodeType, nr);
      var toolCount = (nodeType === 'model') ? effToolCalls.length : 0;
      meta.innerHTML = statusBadge +
        (roundInfo ? ' <span class="rt-node-round">' + roundInfo + '</span>' : '') +
        ' <span class="rt-node-duration">' + duration + '</span>' +
        ' <span class="rt-node-power ' + power.cls + '">' + power.tag + '</span>' +
        (nr.name ? ' <span class="rt-node-type">' + nodeTypeLabel(nodeType) + '</span>' : '') +
        (toolCount ? ' <span class="rt-node-tools">⚙' + toolCount + '</span>' : '');
      head.appendChild(arrow);
      head.appendChild(idxBadge);
      head.appendChild(title);
      head.appendChild(meta);

      // 内容区
      var body = el('div', 'rt-node-tree-body');
      if (idx !== 0) body.style.display = 'none';

      // ==========================================
      //  1. 开始节点（start）：展示会话创建/复用、任务注入、配置加载、上下文初始化
      // ==========================================
      if (nodeType === 'start') {
        var startReq = nr.requestJson || {};
        var sess = startReq.session || {};
        var taskInj = startReq.taskInjection || {};
        var cfg = startReq.config || {};
        var ctxInit = startReq.contextInit || {};

        // ① 会话创建 / 复用
        body.appendChild(makeSection('会话创建 / 复用', function (body) {
          body.appendChild(makeKV('会话 ID', sess.id || '—'));
          body.appendChild(makeKV('Worker ID', sess.workerId || '—'));
          body.appendChild(makeKV('类型', sess.reused ? '复用既有会话' : '新建会话'));
        }));

        // ② 任务注入
        body.appendChild(makeSection('任务注入', function (body) {
          var status = taskInj.injected
            ? '已注入（跳过重复）'
            : (taskInj.userPersisted ? '用户消息已由调度器落库（跳过重复落库）' : '待注入为首条 user 消息');
          body.appendChild(makeKV('状态', status));
          if (taskInj.text) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = String(taskInj.text);
            body.appendChild(pre);
          }
        }));

        // ③ 配置加载（系统提示词 / 模型 / 工具）
        body.appendChild(makeSection('配置加载（系统提示词 / 模型 / 工具）', function (body) {
          body.appendChild(makeKV('模型', (cfg.provider ? cfg.provider + '/' : '') + (cfg.model || '—')));
          body.appendChild(makeKV('模式', cfg.mode || '—'));
          body.appendChild(makeKV('系统提示词', cfg.systemPromptLen ? (cfg.systemPromptLen + ' 字符') : '空'));
          var tools = (cfg.tools || []);
          body.appendChild(makeKV('工具数', String(tools.length)));
          if (tools.length) {
            var tw = el('div', 'rt-cfg');
            tools.forEach(function (t) {
              var chip = el('span', 'rt-cfg-kv');
              chip.appendChild(el('span', 'rt-cfg-k', '工具'));
              chip.appendChild(el('span', 'rt-cfg-v', t));
              tw.appendChild(chip);
            });
            body.appendChild(tw);
          }
        }));

        // ④ 上下文初始化（system + user）
        body.appendChild(makeSection('上下文初始化（system + user）', function (body) {
          if (ctxInit.systemPrompt) {
            body.appendChild(makeSubSection('system 提示词', function (b) {
              var pre = el('pre', 'rt-node-pre');
              pre.textContent = String(ctxInit.systemPrompt);
              b.appendChild(pre);
            }));
          }
          if (ctxInit.user) {
            body.appendChild(makeSubSection('user（首条消息）', function (b) {
              var pre = el('pre', 'rt-node-pre');
              pre.textContent = String(ctxInit.user);
              b.appendChild(pre);
            }));
          } else {
            body.appendChild(makeKV('user', '（已注入，不重复追加）'));
          }
        }));

        // ⑤ 流出数据（初始消息列表 → 流向模型节点）
        body.appendChild(makeSection('流出数据（初始消息列表 → 流向模型节点）', function (body) {
          if (nr.output) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = formatRawText(nr.output);
            body.appendChild(pre);
          }
        }));
      }

      // ==========================================
      //  2. 模型节点（model）
      // ==========================================
      if (nodeType === 'model') {
        // 输入（上游消息上下文）：模型节点的真实流入 = 本次提交给 LLM 的完整消息列表
        //（request_json.messages，含系统提示/历史/工具结果回喂），无记录时给出占位提示。
        // 注：不再展示「上一节点输出」—— nr.output 是本节点自身产出（已在流出数据展示），
        // 挂在流入下会与「模型产出」重复且标签错位。
        body.appendChild(makeSection('输入（上游消息上下文）', function (body) {
          // 提交消息
          if (effMsgs.length) {
            body.appendChild(makeSubSection('提交消息（' + effMsgs.length + ' 条）', function (body) {
              // 来源统计
              var srcCount = {};
              effMsgs.forEach(function (m) { var s = m && m.source ? m.source : 'other'; srcCount[s] = (srcCount[s] || 0) + 1; });
              if (Object.keys(srcCount).length) {
                var statWrap = el('div', 'rt-src-stat');
                Object.keys(srcCount).sort().forEach(function (s) {
                  statWrap.appendChild(el('span', 'rt-src rt-src-' + srcClass(s), s + ' × ' + srcCount[s]));
                });
                body.appendChild(statWrap);
              }
              // 每条消息详情
              var subWrap = el('div', 'rt-msgs');
              effMsgs.forEach(function (m, mi) {
                var row = el('div', 'rt-msg');
                row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
                row.appendChild(el('span', 'rt-src rt-src-' + srcClass(m && m.source), (m && m.source) || 'other'));
                row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
                var c = el('div', 'rt-msg-content');
                c.textContent = (!m || m.content == null ? '' : String(m.content));
                row.appendChild(c);
                subWrap.appendChild(row);
              });
              body.appendChild(subWrap);
            }));
          } else {
            body.appendChild(el('div', 'rt-empty', '无提交消息记录（该节点未落库 request_json）'));
          }
        }));

        // 任务注入检查：首轮（round<=1）由首节点注入用户任务文本，非首轮不重复注入
        //（任务文本已在首轮进入会话历史）。注入文本取本轮提交消息中的首条 user 消息。
        body.appendChild(makeSection('任务注入检查', function (body) {
          if (nr.round != null && nr.round > 1) {
            body.appendChild(el('div', 'rt-sub sub2', '非首轮，不重复注入（任务文本已在首轮进入会话历史）'));
            return;
          }
          var firstUser = null;
          for (var ui = 0; ui < effMsgs.length; ui++) {
            if (effMsgs[ui] && effMsgs[ui].role === 'user') { firstUser = effMsgs[ui]; break; }
          }
          if (firstUser && firstUser.content) {
            body.appendChild(el('div', 'rt-sub sub2', '首轮已注入用户任务文本'));
            var injPre = el('pre', 'rt-node-pre');
            injPre.textContent = String(firstUser.content);
            body.appendChild(injPre);
          } else {
            body.appendChild(el('div', 'rt-empty', '未找到可注入的用户任务文本'));
          }
        }));

        // 执行节拍：调用计数（轮次）/ 节点标签（流式打标）/ 提交前落库状态。
        // 全局累计调用计数未持久化，这里展示本轮轮次；流式 delta/reasoning 帧打标用 nodeId。
        body.appendChild(makeSection('执行节拍', function (body) {
          body.appendChild(makeKV('调用轮次', nr.round != null ? ('第 ' + nr.round + ' 轮模型调用') : '未知'));
          body.appendChild(makeKV('流式标签', nr.nodeId || nr.node_id || '—'));
          body.appendChild(makeKV('提交前落库', effMsgs.length
            ? ('request_json 已在请求组装完成时落库（' + effMsgs.length + ' 条消息 · ' + effTools.length + ' 个工具）')
            : '未落库（该节点缺失 request_json）'));
        }));

        // ② 节点配置（模型/温度/工具）
        var cfgKeys = Object.keys(effCfg);
        if (cfgKeys.length) {
          body.appendChild(makeSection('节点配置（模型/温度/工具）', function (body) {
            var cfgWrap = el('div', 'rt-cfg');
            cfgKeys.sort().forEach(function (k) {
              cfgWrap.appendChild(makeKV(k, effCfg[k]));
            });
            body.appendChild(cfgWrap);
          }));
        }

        // ③ 可用工具
        if (effTools.length) {
          body.appendChild(makeSection('可用工具（' + effTools.length + ' 个）', function (body) {
            var toolsWrap = el('div', 'rt-tools');
            effTools.forEach(function (tool, i) {
              var row = el('div', 'rt-tool');
              row.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              row.appendChild(el('span', 'rt-tool-name', tool.name || 'unknown'));
              if (tool.description) {
                row.appendChild(el('span', 'rt-tool-desc', tool.description));
              }
              // 参数 schema 可展开
              var hasParams = tool.parameters && Object.keys(tool.parameters).length;
              if (hasParams) {
                var detail = el('div', 'rt-tool-detail');
                var detailInner = el('pre', 'rt-tool-params');
                detailInner.textContent = JSON.stringify(tool.parameters, null, 2);
                detail.appendChild(detailInner);
                row.appendChild(detail);
                row.style.cursor = 'pointer';
                row.title = '点击展开/收起参数 schema';
                row.addEventListener('click', function () { detail.classList.toggle('active'); });
              }
              toolsWrap.appendChild(row);
            });
            body.appendChild(toolsWrap);
          }));
        }

        // ④ 流出数据（本节点产出）
        var hasOutflow = effContent || effReasoning || effToolCalls.length || effTokens.prompt || nr.output;
        if (hasOutflow) {
          body.appendChild(makeSection('流出数据（本节点产出）', function (body) {
            // 模型返回文本
            if (effContent || effReasoning) {
              body.appendChild(makeSubSection('模型返回文本', function (body) {
                if (effContent) {
                  var contentBox = el('div', 'rt-returned');
                  contentBox.textContent = effContent;
                  body.appendChild(contentBox);
                }
                if (effReasoning) {
                  body.appendChild(el('div', 'rt-sub sub2', '推理 (reasoning)'));
                  var rb = el('div', 'rt-returned reasoning');
                  rb.textContent = effReasoning;
                  body.appendChild(rb);
                }
              }));
            }
            // 来自 chat_events 轨迹重建（内置 loop 无 round_traces 映射）：直接展示节点输出
            if (!effContent && !effReasoning && nr.output) {
              body.appendChild(makeSubSection('模型产出（节点输出）', function (body) {
                var pre = el('pre', 'rt-node-pre');
                pre.textContent = formatRawText(nr.output);
                body.appendChild(pre);
              }));
            }
            // 工具调用请求
            if (effToolCalls.length) {
              body.appendChild(makeSubSection('工具调用请求（' + effToolCalls.length + ' 次）', function (body) {
                var tcWrap = el('div', 'rt-tool-calls');
                effToolCalls.forEach(function (tc, i) {
                  var tcRow = el('div', 'rt-tool-call');
                  tcRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
                  tcRow.appendChild(el('span', 'rt-tool-name', tc.name || 'unknown'));
                  if (tc.arguments) {
                    var paramsDetail = el('div', 'rt-tool-detail');
                    var paramsPre = el('pre', 'rt-tool-params');
                    paramsPre.textContent = typeof tc.arguments === 'string' ? tc.arguments : JSON.stringify(tc.arguments, null, 2);
                    paramsDetail.appendChild(paramsPre);
                    tcRow.appendChild(paramsDetail);
                    tcRow.style.cursor = 'pointer';
                    tcRow.addEventListener('click', function () { paramsDetail.classList.toggle('active'); });
                  }
                  tcWrap.appendChild(tcRow);
                });
                body.appendChild(tcWrap);
              }));
            }
            // Token 用量
            if (effTokens.prompt || effTokens.completion || effTokens.total) {
              body.appendChild(makeSubSection('Token 用量', function (body) {
                var tokRow = el('div', 'rt-cfg');
                tokRow.appendChild(makeKV('Prompt', effTokens.prompt || 0));
                tokRow.appendChild(makeKV('Completion', effTokens.completion || 0));
                tokRow.appendChild(makeKV('Total', effTokens.total || 0));
                body.appendChild(tokRow);
              }));
            }
          }));
        }

        // ⑤ 工具执行结果
        if (rtToolsExec.length) {
          body.appendChild(makeSection('工具执行结果（' + rtToolsExec.length + ' 个）', function (body) {
            var execWrap = el('div', 'rt-tools-exec');
            rtToolsExec.forEach(function (toolName, i) {
              var row = el('div', 'rt-tool-exec-item');
              row.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              row.appendChild(el('span', 'rt-tool-name', toolName));
              execWrap.appendChild(row);
            });
            body.appendChild(execWrap);
          }));
        }
        // ⑥ 输出更新与流向：lastOutput/lastToolCalls 写回会话上下文；
        // 有工具调用 → 工具节点（下一轮），否则 → 结束节点（直接答复）。
        body.appendChild(makeSection('输出更新与流向', function (body) {
          body.appendChild(makeKV('lastOutput', '已更新（' + (effContent || '').length + ' 字符）'));
          body.appendChild(makeKV('lastToolCalls', '已更新（' + effToolCalls.length + ' 个）'));
          body.appendChild(makeKV('流向', effToolCalls.length ? '→ 工具节点（存在工具调用请求）' : '→ 结束节点（无工具调用，直接答复）'));
        }));

        // ⑦ 错误处理：API 调用失败 / 空响应（nr.errorMsg 由 MarkError 写入）。
        if (nr.errorMsg) {
          body.appendChild(makeSection('错误处理', function (body) {
            var kind = '上游 API 调用失败';
            if (/空响应/.test(nr.errorMsg)) kind = '空响应（模型返回为空）';
            else if (/取消|cancel/i.test(nr.errorMsg)) kind = '用户手动终止';
            body.appendChild(makeKV('错误类型', kind));
            var errPre = el('pre', 'rt-node-pre');
            errPre.textContent = String(nr.errorMsg);
            body.appendChild(errPre);
          }));
        }
      }

      // ==========================================
      //  3. 判断 / 验证节点（judge / validate）
      // ==========================================
      if (nodeType === 'judge' || nodeType === 'validate') {
        // ① 流入数据（上游输入）
        body.appendChild(makeSection('流入数据（上游输入）', function (body) {
          if (nr.output) {
            body.appendChild(makeSubSection('判断输入（上一节点输出）', function (body) {
              var pre = el('pre', 'rt-node-pre');
              pre.textContent = formatRawText(nr.output);
              body.appendChild(pre);
            }));
          }
        }));

        // ② 流出数据（判定结果）
        if (nr.judge && Object.keys(nr.judge).length) {
          body.appendChild(makeSection('流出数据（判定结果）', function (body) {
            // 最终判定结果
            body.appendChild(makeSubSection('最终判定结果', function (body) {
              body.appendChild(renderJudgeDetail(nr.judge));
            }));
          }));
        }

        // ③ 模型调用详情（独立 eval 会话）
        var hasReq = nr.requestJson && Object.keys(nr.requestJson).length;
        var hasResp = nr.responseJson && Object.keys(nr.responseJson).length;
        if (hasReq || hasResp) {
          body.appendChild(makeSection('模型调用详情（独立 eval 会话）', function (body) {
            // 提交给 LLM 的请求
            if (hasReq) {
              body.appendChild(makeSubSection('提交给 LLM 的请求', function (body) {
                var reqMsgs = nr.requestJson.messages || [];
                if (reqMsgs.length) {
                  body.appendChild(el('div', 'rt-sub sub2', '提交消息（' + reqMsgs.length + ' 条）'));
                  var reqMsgWrap = el('div', 'rt-msgs');
                  reqMsgs.forEach(function (m, mi) {
                    var row = el('div', 'rt-msg');
                    row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
                    row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
                    var c = el('div', 'rt-msg-content');
                    c.textContent = (!m || m.content == null ? '' : String(m.content));
                    row.appendChild(c);
                    reqMsgWrap.appendChild(row);
                  });
                  body.appendChild(reqMsgWrap);
                }
              }));
            }
            // LLM 返回的结果
            if (hasResp) {
              body.appendChild(makeSubSection('LLM 返回结果', function (body) {
                if (nr.responseJson.content) {
                  body.appendChild(el('div', 'rt-sub sub2', '返回文本'));
                  var respContent = el('div', 'rt-returned');
                  respContent.textContent = nr.responseJson.content;
                  body.appendChild(respContent);
                }
                if (nr.responseJson.tokens) {
                  var tok = nr.responseJson.tokens;
                  body.appendChild(el('div', 'rt-sub sub2', 'Token 用量'));
                  var tokRow = el('div', 'rt-cfg');
                  tokRow.appendChild(makeKV('Prompt', tok.prompt || 0));
                  tokRow.appendChild(makeKV('Completion', tok.completion || 0));
                  tokRow.appendChild(makeKV('Total', tok.total || 0));
                  body.appendChild(tokRow);
                }
              }));
            }
          }));
        }
      }

      // ==========================================
      //  4. 分支/意图分流节点（branch/intent）：自身仅透传，路由决策来自引擎 EDGE_TAKEN（已落库 nodeRun.responseJson）
      //     intent 的 responseJson 同时含分类模型返回，这里增量合并了 nextNode/label/reason。
      // ==========================================
      if (nodeType === 'branch' || nodeType === 'intent') {
        // ① 流入数据（上游输出文本，branch/intent 透传 lastOutput）
        if (nr.output) {
          body.appendChild(makeSection('流入数据（上游输出文本）', function (body) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = formatRawText(nr.output);
            body.appendChild(pre);
          }));
        }

        // ② 路由决策（来自运行时 EDGE_TAKEN：命中规则 label + 理由 + 目标节点）
        var dec = nr.responseJson || {};
        var decSec = makeSection('路由决策', function (body) {
          if (dec.label) {
            body.appendChild(el('div', 'rt-route-label-row', '命中规则：' + dec.label));
          }
          if (dec.reason) {
            body.appendChild(el('div', 'rt-route-reason-row', '理由：' + dec.reason));
          }
          if (dec.nextNode) {
            var nextRow = el('div', 'rt-route-next-row');
            nextRow.appendChild(el('span', 'rt-route-label', '走向：'));
            nextRow.appendChild(el('span', 'rt-route-target', nodeTypeLabel(dec.nextNode) + '（' + dec.nextNode + '）'));
            body.appendChild(nextRow);
          }
          if (!dec.label && !dec.reason && !dec.nextNode) {
            body.appendChild(el('div', 'rt-empty', '无路由决策记录（运行时未下发 EDGE_TAKEN 或未落库）'));
          }
        });
        body.appendChild(decSec);
      }

      //  4b. 意图分流节点：分类结果（标签 + 模型原始输出）与被分类的输入文本
      if (nodeType === 'intent' && nr.judge && nr.judge.intent !== undefined) {
        body.appendChild(makeSection('流出数据（意图分类）', function (body) {
          body.appendChild(renderJudgeDetail(nr.judge));
        }));
      }

      // ==========================================
      //  5. 工具节点（tools）
      // ==========================================
      if (nodeType === 'tools') {
        // 输入：同轮模型节点返回的 tool_calls（{id, function:{name, arguments}}）；
        // 回退本节点 requestJson.toolCalls（轨迹重建路径）。无调用时为空转透传。
        var sameRoundCalls = modelRespCallsByRound[nr.round] || [];
        var ownReq = (nr.requestJson || nr.request_json) || {};
        var ownReqCalls = Array.isArray(ownReq.toolCalls) ? ownReq.toolCalls : [];
        var inCalls = sameRoundCalls.length ? sameRoundCalls : ownReqCalls;
        // 执行结果：下一轮（round+1）模型请求中的 role=tool 消息，
        // 按 tool_call_id 精确 join（兼容 toolCallId 写法），取不到时按工具名回退。
        var nextMsgs = modelReqMsgsByRound[(nr.round || 0) + 1] || [];
        var findToolResult = function (callId, callName) {
          for (var ri = 0; ri < nextMsgs.length; ri++) {
            var m = nextMsgs[ri];
            if (!m || m.role !== 'tool') continue;
            if (callId && (m.tool_call_id === callId || m.toolCallId === callId)) return m;
          }
          for (var rj = 0; rj < nextMsgs.length; rj++) {
            var m2 = nextMsgs[rj];
            if (m2 && m2.role === 'tool' && callName && m2.name === callName) return m2;
          }
          return null;
        };
        var normInCall = function (tc) {
          if (typeof tc === 'string') return { id: '', name: tc, args: '' };
          var fn = (tc && tc.function) || {};
          var args = fn.arguments != null ? fn.arguments : ((tc && tc.arguments) || '');
          return { id: (tc && (tc.id || tc.callId)) || '', name: fn.name || (tc && tc.name) || 'unknown', args: args };
        };
        // 结果文本是否命中失败标记（role=tool 消息不带成功位，只能按文案启发式判定）。
        var toolFailRe = /未知工具|执行失败|参数错误|执行超时|timeout|timed out/i;
        if (inCalls.length) {
          body.appendChild(makeSection('输入（模型返回的 tool_calls · ' + inCalls.length + ' 个）', function (body) {
            var tcWrap = el('div', 'rt-tool-calls');
            inCalls.forEach(function (rawTc, i) {
              var tc = normInCall(rawTc);
              var tcRow = el('div', 'rt-tool-call');
              tcRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              tcRow.appendChild(el('span', 'rt-tool-name', tc.name));
              if (tc.id) tcRow.appendChild(el('span', 'mmeta', tc.id));
              if (tc.args) {
                var paramsDetail = el('div', 'rt-tool-detail');
                var paramsPre = el('pre', 'rt-tool-params');
                paramsPre.textContent = typeof tc.args === 'string' ? tc.args : JSON.stringify(tc.args, null, 2);
                paramsDetail.appendChild(paramsPre);
                tcRow.appendChild(paramsDetail);
                tcRow.style.cursor = 'pointer';
                tcRow.addEventListener('click', function () { paramsDetail.classList.toggle('active'); });
              }
              tcWrap.appendChild(tcRow);
            });
            body.appendChild(tcWrap);
          }));
        } else {
          body.appendChild(makeSection('输入（模型返回的 tool_calls）', function (body) {
            body.appendChild(el('div', 'rt-empty', '本轮无工具调用请求（空转透传上游输出）'));
          }));
        }

        // 逐个执行与结果：逐调用展示执行结果（role=tool 回灌内容），
        // 兼容轨迹重建路径的结构化 toolResults（含成功态）。
        var toolResults = (nr.responseJson && nr.responseJson.toolResults) || [];
        var fedCount = 0;
        for (var fi = 0; fi < inCalls.length; fi++) {
          var fc = normInCall(inCalls[fi]);
          if (findToolResult(fc.id, fc.name)) fedCount++;
        }
        if (inCalls.length || nr.output || toolResults.length) {
          body.appendChild(makeSection('逐个执行与结果', function (body) {
            // 画布引擎路径：按调用 join 结果
            if (inCalls.length) {
              var tcWrap2 = el('div', 'rt-tool-calls');
              inCalls.forEach(function (rawTc, i) {
                var tc = normInCall(rawTc);
                var res = findToolResult(tc.id, tc.name);
                var resText = res && res.content != null ? String(res.content) : '';
                var tcRow = el('div', 'rt-tool-call');
                tcRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
                tcRow.appendChild(el('span', 'rt-tool-name', tc.name));
                var badgeCls = 'pending', badgeTxt = '… 待回灌';
                // 占位结果（normalize.go 系统补齐）：该调用从未执行——分支未路由到工具节点，
                // 文件不会被创建。必须先判，否则会误显示 ✓ 成功。
                var missingStub = res && resText.indexOf('工具结果缺失') >= 0;
                if (res) {
                  if (missingStub) { badgeCls = 'pending'; badgeTxt = '⚠ 未执行'; }
                  else if (toolFailRe.test(resText)) { badgeCls = 'fail'; badgeTxt = '✗ 失败'; }
                  else { badgeCls = 'success'; badgeTxt = '✓ 成功'; }
                }
                tcRow.appendChild(el('span', 'rt-status-badge ' + badgeCls, badgeTxt));
                if (missingStub) {
                  tcRow.appendChild(el('div', 'rt-sub sub2', '该调用未被执行（分支未路由到工具节点），对应文件未创建'));
                }
                // 涉及文件：调用参数 + 结果文本中提取路径，点击经文件弹窗打开（html 可渲染预览）。
                appendTraceFileRow(tcRow, extractFilePaths(tc.args, resText));
                if (res && res.content != null) {
                  var resultDetail = el('div', 'rt-tool-detail');
                  var resultPre = el('pre', 'rt-tool-params');
                  resultPre.textContent = '【role=tool' + (res.tool_call_id || res.toolCallId ? ' · ' + (res.tool_call_id || res.toolCallId) : '') + '】\n' + String(res.content);
                  resultDetail.appendChild(resultPre);
                  tcRow.appendChild(resultDetail);
                  tcRow.style.cursor = 'pointer';
                  tcRow.addEventListener('click', function () { resultDetail.classList.toggle('active'); });
                }
                tcWrap2.appendChild(tcRow);
              });
              body.appendChild(tcWrap2);
            }
            // 执行结果原文（本节点输出透传）
            if (nr.output) {
              body.appendChild(makeSubSection('节点输出原文', function (body) {
                var pre = el('pre', 'rt-node-pre');
                pre.textContent = formatRawText(nr.output);
                body.appendChild(pre);
              }));
            }
            // 轨迹重建路径的结构化结果清单（含成功态）
            if (toolResults.length) {
              var trWrap = el('div', 'rt-tool-results');
              toolResults.forEach(function (tr, i) {
                var trRow = el('div', 'rt-tool-result');
                trRow.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
                trRow.appendChild(el('span', 'rt-tool-name', tr.name || 'unknown'));
                var statusBadge = el('span', 'rt-status-badge ' + (tr.success ? 'success' : 'fail'));
                statusBadge.textContent = tr.success ? '✓ 成功' : '✗ 失败';
                trRow.appendChild(statusBadge);
                if (tr.result || tr.error) {
                  var resultDetail2 = el('div', 'rt-tool-detail');
                  var resultPre2 = el('pre', 'rt-tool-params');
                  resultPre2.textContent = tr.error ? ('错误：' + tr.error) : (typeof tr.result === 'string' ? tr.result : JSON.stringify(tr.result, null, 2));
                  resultDetail2.appendChild(resultPre2);
                  trRow.appendChild(resultDetail2);
                  trRow.style.cursor = 'pointer';
                  trRow.addEventListener('click', function () { resultDetail2.classList.toggle('active'); });
                }
                trWrap.appendChild(trRow);
              });
              body.appendChild(trWrap);
            }
          }));
        }

        // 结果格式化与历史回灌：工具结果已格式化为 role=tool 消息追加到会话历史，供下一轮模型调用。
        body.appendChild(makeSection('结果格式化与历史回灌', function (body) {
          body.appendChild(makeKV('回灌消息', fedCount + ' / ' + inCalls.length + ' 条 role=tool 消息已追加到会话历史'));
          body.appendChild(el('div', 'rt-sub sub2', '供下一轮模型调用使用'));
        }));

        // 输出流向与终止：有下一轮模型请求 → 回到模型节点；aborted → 护栏停止/用户终止。
        body.appendChild(makeSection('输出流向', function (body) {
          if (nr.status === 'aborted') {
            body.appendChild(makeKV('流向', '循环中止（工具护栏停止 / 用户终止，属正常终止）'));
          } else if (modelReqMsgsByRound[(nr.round || 0) + 1]) {
            body.appendChild(makeKV('流向', '→ 模型节点（第 ' + ((nr.round || 0) + 1) + ' 轮）'));
          } else {
            body.appendChild(makeKV('流向', '→ 模型节点（等待下一轮模型调用）'));
          }
        }));

        // 错误处理：工具不存在 / 参数解析失败 / 执行超时（由 errorMsg 携带）；aborted 属正常终止。
        if (nr.errorMsg) {
          body.appendChild(makeSection(nr.status === 'aborted' ? '终止说明' : '错误处理', function (body) {
            var kind = '工具执行失败';
            if (/未知工具/.test(nr.errorMsg)) kind = '工具不存在（已回错误消息给模型）';
            else if (/参数/.test(nr.errorMsg)) kind = '参数解析失败（已回参数错误给模型）';
            else if (/超时|timeout/i.test(nr.errorMsg)) kind = '执行超时（已回超时错误给模型）';
            else if (nr.status === 'aborted') kind = '护栏停止 / 用户终止（正常终止，非错误）';
            body.appendChild(makeKV('类型', kind));
            var errPre2 = el('pre', 'rt-node-pre');
            errPre2.textContent = String(nr.errorMsg);
            body.appendChild(errPre2);
          }));
        }
      }

      // ==========================================
      //  6. 结束节点（end）
      // ==========================================
      if (nodeType === 'end') {
        // 输入：上游节点输出（按执行顺序取前一个节点实例的产出）。
        var prevNr = (arr && idx > 0) ? arr[idx - 1] : null;
        body.appendChild(makeSection('输入（上游节点输出）', function (body) {
          if (prevNr && prevNr.output) {
            body.appendChild(el('div', 'rt-sub sub2', '来自：' + (prevNr.name || nodeTypeLabel(prevNr.nodeType || prevNr.node_type || ''))));
            var inPre = el('pre', 'rt-node-pre');
            inPre.textContent = formatRawText(prevNr.output);
            body.appendChild(inPre);
          } else {
            body.appendChild(el('div', 'rt-empty', '无上游输出记录'));
          }
        }));

        // 结果汇总：最终输出文本 + 运行轮次统计 + 总 token 用量 + 工具调用次数（同次运行聚合）。
        body.appendChild(makeSection('结果汇总', function (body) {
          if (nr.output) {
            body.appendChild(makeSubSection('最终输出文本', function (body) {
              var outPre = el('pre', 'rt-node-pre');
              outPre.textContent = formatRawText(nr.output);
              body.appendChild(outPre);
            }));
          }
          body.appendChild(makeKV('运行轮次统计', '共 ' + runAgg.maxRound + ' 轮 · ' + runAgg.nodeCount + ' 个节点实例'));
          body.appendChild(makeKV('总 Token 用量', runAgg.totalTokens || 0));
          body.appendChild(makeKV('工具调用次数', runAgg.toolCallCount || 0));
        }));

        // 状态持久化：node_run 行已标记 status=done。
        body.appendChild(makeSection('状态持久化', function (body) {
          body.appendChild(makeKV('node_run', (nr.id || '—')));
          body.appendChild(makeKV('status', nr.status === 'done' ? 'done（将会话标记为结束）' : (nr.status || '—')));
          body.appendChild(makeKV('落库时间', nr.endedAt ? fmtTime(nr.endedAt) : '—'));
        }));

        // 资源释放：会话关闭、临时资源释放（后端 Close 路径）。
        body.appendChild(makeSection('资源释放', function (body) {
          body.appendChild(el('div', 'rt-sub sub2', '会话已关闭，临时资源已释放，最终结果已给用户'));
        }));

        // 触发场景推断：按本次运行此前节点状态区分正常路由结束 / 手动终止或护栏停止后收尾。
        // 三种触发场景：分支路由到 end / 达到最大迭代次数强制结束 / 用户手动终止。
        body.appendChild(makeSection('触发场景', function (body) {
          var sawError = false, sawAbort = false;
          for (var ti = 0; ti < idx; ti++) {
            var pn = arr ? arr[ti] : null;
            if (!pn) continue;
            if (pn.status === 'error') sawError = true;
            if (pn.status === 'aborted' || pn.status === 'stopped') sawAbort = true;
          }
          body.appendChild(makeKV('推断', sawError ? '异常收尾（存在失败节点）'
            : (sawAbort ? '用户手动终止 / 护栏停止后收尾' : '分支路由到 end，正常结束')));
        }));
      }

      // ==========================================
      //  7. E2E 测试节点（e2e）
      // ==========================================
      if (nodeType === 'e2e') {
        var e2eReq = nr.requestJson || {};
        var e2eResp = nr.responseJson || {};

        // ① 待测产物清单（responseJson.artifacts：tools 节点从工具参数别名表收集的真实文件）
        var e2eArts = e2eResp.artifacts || [];
        var e2eIter = e2eResp.iteration || 0;
        var e2eMaxIter = e2eResp.maxIterations || 0;
        body.appendChild(makeSection('待测产物清单', function (body) {
          if (e2eIter && e2eMaxIter) {
            body.appendChild(makeKV('测试迭代', '第 ' + e2eIter + ' / ' + e2eMaxIter + ' 轮'));
          }
          if (typeof e2eResp.specWritten === 'boolean') {
            body.appendChild(makeKV('spec 脚本', (e2eResp.specWritten ? '✓ 已由模型落盘' : '· 模型未落盘 spec')
              + (e2eResp.specPath ? '：' + e2eResp.specPath : '')));
          }
          if (e2eResp.skippedBeforeModel) {
            body.appendChild(makeKV('未发起测试', e2eResp.skipReason || '（未给出原因）'));
          }
          if (!e2eArts.length) {
            body.appendChild(el('div', 'rt-empty', '本轮无待测产物：上游 tools 节点没有执行过写文件类工具（write_file / create_files / search_replace / browser_*），E2E 无对象可测。'));
            return;
          }
          body.appendChild(el('div', 'rt-sub sub2', '产物文件（' + e2eArts.length + ' 个，相对工作区或绝对路径）'));
          var artWrap = el('div', 'rt-cfg');
          e2eArts.forEach(function (p, i) {
            artWrap.appendChild(makeKV('#' + (i + 1), String(p)));
          });
          body.appendChild(artWrap);
        }));

        // ② 评估输入（上游输出）+ ③ 模型请求 / 响应（主会话，ask 阶段仅一次调用）
        //    按**小节内真会渲染的东西**判空，不能按「responseJson 非空」判：
        //    早退闸门也写了 responseJson（skippedBeforeModel / skipReason / artifacts），
        //    用非空当条件会挂出一个标题声称「问过模型」、内容却全空的小节。
        var e2eReqMsgs = (e2eReq.messages && e2eReq.messages.length) ? e2eReq.messages : [];
        if (e2eReqMsgs.length || e2eResp.content) {
          body.appendChild(makeSection('模型请求 / 响应（主会话，ask 阶段）', function (body) {
            if (e2eReqMsgs.length) {
              body.appendChild(makeSubSection('提交给 LLM 的请求（' + e2eReqMsgs.length + ' 条，含上游产出 + E2E 提示）', function (body) {
                var reqMsgWrap = el('div', 'rt-msgs');
                e2eReqMsgs.forEach(function (m, mi) {
                  var row = el('div', 'rt-msg');
                  row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
                  row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
                  var c = el('div', 'rt-msg-content');
                  c.textContent = (!m || m.content == null ? '' : String(m.content));
                  row.appendChild(c);
                  reqMsgWrap.appendChild(row);
                });
                body.appendChild(reqMsgWrap);
              }));
            }
            if (e2eResp.content) {
              body.appendChild(makeSubSection('LLM 返回结果', function (body) {
                var rc = el('div', 'rt-returned');
                rc.textContent = e2eResp.content;
                body.appendChild(rc);
              }));
            }
          }));
        }

        // ④ 判定结果（三态：pass / score / skipped）
        if (nr.judge && Object.keys(nr.judge).length) {
          body.appendChild(makeSection('判定结果（三态）', function (body) {
            body.appendChild(makeSubSection('最终判定结果', function (body) {
              body.appendChild(renderJudgeDetail(nr.judge));
            }));
          }));
        }

        // ⑤ 测试摘要（NodeRun.Output = e2eResultSummary 写入）
        if (nr.output) {
          body.appendChild(makeSection('测试摘要', function (body) {
            var pre = el('pre', 'rt-node-pre');
            pre.textContent = formatRawText(nr.output);
            body.appendChild(pre);
          }));
        }

        // ⑥ 交棒给画布的调用：本节点不执行工具，ask 阶段模型产出的 tool_calls 由「测试收敛」branch
        //    的 toolcalls:any 边交给 [执行工具] 节点落盘（spec 就写在那里）。
        //    artifactCalls 由后端用「工具层路径参数别名表」解析（前端不再猜 file_path / path 哪个对）。
        var e2eCalls = e2eResp.artifactCalls || [];
        if (!e2eCalls.length) {
          var legacy = e2eResp.toolCalls || [];
          e2eCalls = legacy.map(function (tc) {
            var fn = (tc && tc.function) || {};
            return { name: fn.name || (tc && tc.name) || 'unknown', paths: [] };
          });
        }
        if (e2eCalls.length) {
          body.appendChild(makeSection('交给 [执行工具] 节点的调用（' + e2eCalls.length + ' 次）', function (body) {
            var tcWrap = el('div', 'rt-tool-calls');
            e2eCalls.forEach(function (tc, i) {
              var t = tc || {};
              var row = el('div', 'rt-tool-call');
              row.appendChild(el('span', 'rt-tool-idx', '#' + (i + 1)));
              row.appendChild(el('span', 'rt-tool-name', t.name || 'unknown'));
              var ps = t.paths || [];
              if (ps.length) {
                var pEl = el('span', 'rt-tool-args');
                pEl.textContent = '→ ' + ps.join('、');
                row.appendChild(pEl);
              }
              tcWrap.appendChild(row);
            });
            body.appendChild(tcWrap);
          }));
        }
      }

      // ==========================================
      //  8. 规划 / 观察摘要 / 代码执行（plan / summarize / repl）
      //     三者的结构化状态都落在 NodeRun.responseJson（见 loop/nodes 对应执行器）。
      // ==========================================
      function rtPre(text) {
        var pre = el('pre', 'rt-node-pre');
        pre.textContent = text == null ? '' : String(text);
        return pre;
      }
      // 独立 eval 会话（plan / summarize）提交给 LLM 的最后一条消息即完整 prompt。
      function rtEvalPromptSec(nr, title) {
        var msgs = (nr.requestJson && nr.requestJson.messages) || [];
        if (!msgs.length) return null;
        var last = msgs[msgs.length - 1];
        return makeSection(title, function (body) {
          body.appendChild(rtPre(last && last.content != null ? String(last.content) : ''));
        });
      }
      if (nodeType === 'plan') {
        var pState = nr.responseJson || {};
        var pSteps = pState.steps || [];
        body.appendChild(makeSection('步骤队列与进度（引擎侧事实，不靠模型自己数）', function (body) {
          body.appendChild(makeKV('进度', '第 ' + ((pState.cursor || 0) + 1) + ' / ' + pSteps.length + ' 步' +
            (pState.replans ? ' · 已重规划 ' + pState.replans + ' 次' : '')));
          if (!pSteps.length) {
            body.appendChild(el('div', 'rt-empty', '本次未产出步骤清单（取队列模式或规划失败）'));
            return;
          }
          pSteps.forEach(function (s, i) {
            if (!s) return;
            body.appendChild(makeKV((s.done ? '✓ ' : '· ') + '第' + (i + 1) + '步',
              (s.title || '') + (s.result ? ' → ' + String(s.result).replace(/\s+/g, ' ').slice(0, 200) : '')));
          });
        }));
        if (pState.raw) {
          body.appendChild(makeSection('规划模型原始输出', function (body) {
            body.appendChild(rtPre(pState.raw));
          }));
          var pPrompt = rtEvalPromptSec(nr, '提交给 LLM 的规划 prompt（独立 eval 会话）');
          if (pPrompt) body.appendChild(pPrompt);
        }
      }
      if (nodeType === 'summarize') {
        var sState = nr.responseJson || {};
        if (Object.keys(sState).length) {
          body.appendChild(makeSection('压缩情况（长产出 → 短结论）', function (body) {
            body.appendChild(makeKV('模式', sState.mode === 'rolling' ? '滚动摘要（并入本轮既有摘要）' : '单次压缩'));
            body.appendChild(makeKV('字符数', (sState.fromChars || 0) + ' → ' + (sState.toChars || 0)));
          }));
        } else {
          body.appendChild(makeSection('压缩情况（长产出 → 短结论）', function (body) {
            body.appendChild(el('div', 'rt-empty', '上游产出不长，本节点零成本透传（未调用模型）'));
          }));
        }
        if (nr.output) {
          body.appendChild(makeSection('流出数据（摘要 / 透传文本）', function (body) {
            body.appendChild(rtPre(nr.output));
          }));
        }
        if (sState.raw) {
          var sPrompt = rtEvalPromptSec(nr, '提交给 LLM 的压缩 prompt（独立 eval 会话）');
          if (sPrompt) body.appendChild(sPrompt);
        }
      }
      if (nodeType === 'repl') {
        var rState = nr.responseJson || {};
        if (Object.keys(rState).length) {
          body.appendChild(makeSection('内核执行', function (body) {
            body.appendChild(makeKV('内核', (rState.kernel || 'node') + (rState.restarted ? '（本轮重启，命名空间已丢失）' : '（常驻，跨轮共享变量）')));
            body.appendChild(makeKV('结果', rState.ok ? '成功' : '失败'));
            if (rState.durationMs != null) body.appendChild(makeKV('耗时', rState.durationMs + ' ms'));
          }));
          if (rState.code) {
            body.appendChild(makeSection('提交的代码', function (body) { body.appendChild(rtPre(rState.code)); }));
          }
          if (rState.logs) {
            body.appendChild(makeSection('stdout / 日志', function (body) { body.appendChild(rtPre(rState.logs)); }));
          }
          if (rState.value) {
            body.appendChild(makeSection('返回值', function (body) { body.appendChild(rtPre(rState.value)); }));
          }
          if (rState.error) {
            body.appendChild(makeSection('异常栈（回喂模型用于修复）', function (body) { body.appendChild(rtPre(rState.error)); }));
          }
        }
        if (nr.judge && Object.keys(nr.judge).length) {
          body.appendChild(makeSection('判定结果（供分支按失败次数回环）', function (body) {
            body.appendChild(renderJudgeDetail(nr.judge));
          }));
        }
        if (nr.output) {
          body.appendChild(makeSection('流出数据（观察文本）', function (body) {
            body.appendChild(rtPre(nr.output));
          }));
        }
      }

      // ==========================================
      //  9. 上下文压缩（compact）：报告结构见 loop/nodes/compact.go
      //     ignoredKeys 必须显式显示——那是「面板上填了、后端不认」的假旋钮，不写出来没人会发现。
      // ==========================================
      if (nodeType === 'compact') {
        var cState = nr.responseJson || {};
        var cRep = cState.report || {};
        var cModeText = {
          auto: 'auto（到点才压，与模型节点每轮前的自动护栏同一判据）',
          force: 'force（此处无条件压一次）',
          detect: 'detect（只报水位，不动历史）'
        };
        var cBlockedText = {
          budget_off: '压缩总开关关闭（触发预算为 0）',
          cooldown: '上次压缩省不足，冷却期内',
          not_due: '既未超阈值也未到间隔',
          below_min_compactable: '历史规模未达最小可压下限',
          build_failed: '上下文组装失败，已放弃本次',
          nothing_to_compact: '没有可压内容',
          below_min_reduction: '未达收缩护栏比例，放弃并进入冷却'
        };
        body.appendChild(makeSection('上下文压缩（改写会话历史，不改流向下游的那份文本）', function (cb) {
          if (!cState.report) {
            cb.appendChild(el('div', 'rt-empty', '未取得压缩结果（会话不支持压缩，或节点在执行前失败）'));
            return;
          }
          cb.appendChild(makeKV('方式', cModeText[cRep.mode] || cRep.mode));
          cb.appendChild(makeKV('结论', cRep.acted ? '已压缩（' + (cRep.reason || '') + '）'
            : cRep.mode === 'detect'
              ? (cRep.wouldAct ? '判据成立，此处可压缩（detect 不动手）' : '未达压缩条件（' + (cBlockedText[cRep.blocked] || cRep.blocked) + '）')
              : '未压缩（' + (cBlockedText[cRep.blocked] || cRep.blocked || '未知') + '）'));
          cb.appendChild(makeKV('估算 token', (cRep.estBefore || 0) + (cRep.acted ? ' → ' + (cRep.estAfter || 0) : '') +
            '（预算 ' + (cRep.budget || 0) + '，触发线 ' + (cRep.threshold || 0) + '）'));
          cb.appendChild(makeKV('消息条数', (cRep.messagesBefore || 0) + ' → ' + (cRep.messagesAfter || 0) +
            '（摘要模型调用 ' + (cRep.summaryCallCount || 0) + ' 次）'));
          if ((cRep.dropped || 0) + (cRep.compacted || 0) + (cRep.shrunk || 0) > 0) {
            cb.appendChild(makeKV('明细', '丢弃 ' + (cRep.dropped || 0) + ' 条 · 摘要 ' + (cRep.compacted || 0) +
              ' 条 · 折叠工具结果 ' + (cRep.shrunk || 0) + ' 条'));
          }
          if (cState.ignoredKeys && cState.ignoredKeys.length) {
            cb.appendChild(el('div', 'rt-err', '未识别的参数（本次未生效）：' + cState.ignoredKeys.join('、')));
          }
          var cEff = cRep.effective || {}, cOv = cState.overrides || {};
          var cEffKeys = Object.keys(cEff);
          if (cEffKeys.length) {
            cb.appendChild(makeKV('本次生效值', cEffKeys.map(function (k) {
              return k + '=' + cEff[k] + (cOv[k] != null ? '（节点覆写）' : '（继承全局）');
            }).join('　')));
          }
        }));
      }

      // ==========================================
      //  通用：报错信息（有错才显示）
      // ==========================================
      if (nr.errorMsg) {
        body.appendChild(makeSection('报错信息', function (body) {
          var errBox = el('div', 'rt-error-box');
          errBox.textContent = nr.errorMsg;
          body.appendChild(errBox);
        }));
      }

      // 组装节点
      nodeWrap.appendChild(head);
      nodeWrap.appendChild(body);
      treeRoot.appendChild(nodeWrap);

      // 绑定一级折叠
      head.addEventListener('click', function () {
        body.style.display = body.style.display === 'none' ? '' : 'none';
        arrow.textContent = body.style.display === 'none' ? '▶' : '▼';
      });
    });

    panel.appendChild(treeRoot);
    // 手动刷新：恢复收集到的折叠态（无记录时保持默认首节点展开）。
    if (rtOpen) restoreRtOpenState(rtOpen);
  }

  // 从调用参数与结果文本中提取文件路径（可点击打开）：
  // 参数常见字段 path/file_path/target_file/paths，结果文本匹配「已创建/已覆盖写入/已修改」与绝对路径。
  // 工具节点执行行与模型节点调用请求行共用（后者 resultText 传空，只从参数提取）。
  function extractFilePaths(argsVal, resultText) {
    var out = [];
    var push = function (p) {
      p = String(p == null ? '' : p).trim().replace(/[\s）】」’”'"，。、；：!?.]+$/, '');
      if (!p || out.indexOf(p) >= 0) return;
      out.push(p);
    };
    var grabArgs = function (o) {
      if (!o || typeof o !== 'object') return;
      ['path', 'file_path', 'target_file', 'file', 'filename'].forEach(function (k) {
        if (typeof o[k] === 'string') push(o[k]);
      });
      ['paths', 'files', 'dirs', 'targets'].forEach(function (k) {
        if (Array.isArray(o[k])) o[k].forEach(function (v) { if (typeof v === 'string') push(v); });
      });
    };
    if (typeof argsVal === 'string') {
      try { grabArgs(JSON.parse(argsVal)); } catch (e) { /* 非 JSON 参数不解析 */ }
    } else grabArgs(argsVal);
    var s = String(resultText || ''), m;
    var re1 = /(?:已创建|已覆盖写入|已修改)\s*([^，。\n]+)/g;
    while ((m = re1.exec(s))) push(m[1]);
    var re2 = /[A-Za-z]:\\[^\s"'<>|]+/g;
    while ((m = re2.exec(s))) push(m[0]);
    return out;
  }

  // 工具调用行下的文件行：📁 文件 + 可点击路径（经 openFile 文件弹窗打开，可渲染预览 html）。
  function appendTraceFileRow(tcRow, filePaths) {
    if (!filePaths.length) return;
    var filesRow = el('div', 'rt-tool-files');
    filesRow.appendChild(el('span', 'rt-sub sub2', '📁 文件：'));
    filePaths.forEach(function (fp) {
      var link = el('span', 'rt-file-link', fp.length > 60 ? '…' + fp.slice(-60) : fp);
      link.title = '点击打开：' + fp;
      (function (path) {
        link.addEventListener('click', function (e) {
          e.stopPropagation();
          openFile(path);
        });
      })(fp);
      filesRow.appendChild(link);
    });
    tcRow.appendChild(filesRow);
  }

  function rtArray(v) {
    if (!v) return [];
    if (Array.isArray(v)) return v;
    if (typeof v === 'string') {
      if (!v.trim()) return [];
      try { var p = JSON.parse(v); return Array.isArray(p) ? p : []; } catch (e) { return []; }
    }
    return [];
  }
  function rtObject(v) {
    if (!v) return {};
    if (typeof v === 'object' && !Array.isArray(v)) return v;
    if (typeof v === 'string') {
      if (!v.trim()) return {};
      try { var p = JSON.parse(v); return (p && typeof p === 'object' && !Array.isArray(p)) ? p : {}; } catch (e) { return {}; }
    }
    return {};
  }

  // 把可能带转义换行符的原始文本，尽可能格式化成可读形式。
  // 优先当 JSON 美化；不是 JSON 则把 \n / \t 还原为真实空白。
  function formatRawText(s) {
    if (s == null) return '';
    var str = String(s).trim();
    if (!str) return '';
    // 外层是 JSON 字符串（含引号）时先解一次
    if (str.length > 1 && str.charAt(0) === '"' && str.charAt(str.length - 1) === '"') {
      try { str = JSON.parse(str); } catch (e) {}
    }
    // 尝试当对象/数组 JSON 美化
    try {
      var p = JSON.parse(str);
      if (p && typeof p === 'object') return JSON.stringify(p, null, 2);
    } catch (e) {}
    // 还原字面量换行/制表符
    return str.replace(/\\n/g, '\n').replace(/\\t/g, '\t').replace(/\\r/g, '\r').replace(/\\"/g, '"');
  }

  // 判断文本是否适合单行展示
  function isSingleLineFormatted(s) {
    if (!s) return true;
    var str = String(s).trim();
    if (str.indexOf('\n') !== -1) return false;
    if (str.indexOf('\\n') !== -1) return false;
    return str.length < 80;
  }

  // 可折叠分区：head 点击切换 body 显隐。
  // content 必须是单个 DOM 元素（可用 DocumentFragment 包多个）。
  function collapsibleSection(title, content, expanded) {
    var wrap = el('div', 'rt-section');
    var head = el('div', 'rt-section-head');
    var indicator = el('span', 'rt-section-indicator', expanded ? '\u25bc' : '\u25b6');
    var titleSpan = el('span', 'rt-section-title', title);
    head.appendChild(indicator);
    head.appendChild(titleSpan);
    var secBody = el('div', 'rt-section-body');
    secBody.appendChild(content);
    if (!expanded) secBody.style.display = 'none';
    head.addEventListener('click', function () {
      var isOpen = secBody.style.display !== 'none';
      secBody.style.display = isOpen ? 'none' : 'block';
      indicator.textContent = isOpen ? '\u25b6' : '\u25bc';
    });
    wrap.appendChild(head);
    wrap.appendChild(secBody);
    return wrap;
  }

  // 单轮卡片：返回可折叠 timeline 节点（与 #traceTimeline 共用样式系统）
  //   head: 第 N 轮 + 元信息 chips
  //   body: 提交配置 + 注册提交的工具 + 提交消息(来源标注) + 模型返回 + 重复对比
  function renderRoundCard(rt) {
    var rtMsgs = rtArray(rt.submittedMessages);
    var rtCfg = rtObject(rt.submittedConfig);
    var rtTools = rtArray(rt.submittedTools);
    var rtTokens = rtObject(rt.returnedTokens);
    var rtToolCalls = rtArray(rt.returnedToolCalls);
    var rtToolsExec = rtArray(rt.toolsExecuted);

    // ---- head 元信息（chips） ----
    var metaWrap = el('span', 'rt-round-meta');
    metaWrap.style.display = 'flex';
    metaWrap.style.gap = '6px';
    metaWrap.style.flexWrap = 'wrap';
    metaWrap.style.alignItems = 'center';
    metaWrap.appendChild(el('span', 'rt-chip', (rt.durationMs || 0) + ' ms'));
    if (rt.returnedFinishReason) metaWrap.appendChild(el('span', 'rt-chip', 'finish=' + rt.returnedFinishReason));
    var toolN = rtToolsExec.length || rtToolCalls.length;
    if (toolN) metaWrap.appendChild(el('span', 'rt-chip tool', '工具×' + toolN));
    metaWrap.appendChild(el('span', 'rt-chip', '消息×' + rtMsgs.length));
    if (rt.loopDetected) metaWrap.appendChild(el('span', 'rt-chip loop', '⚠ 空转 streak=' + rt.loopStreak));

    // ---- body 主体：树形分类结构 ----
    var body = el('div', 'tl-round-body');

    // ====== 流入数据（上游输入）======
    var inflowWrap = el('div', 'rt-tree-group');

    // 提交消息（来源标注）
    var srcCount = {};
    rtMsgs.forEach(function (m) { var s = m && m.source ? m.source : 'other'; srcCount[s] = (srcCount[s] || 0) + 1; });
    var msgsFrag = document.createDocumentFragment();
    if (Object.keys(srcCount).length) {
      var statWrap = el('div', 'rt-src-stat');
      Object.keys(srcCount).sort().forEach(function (s) {
        statWrap.appendChild(el('span', 'rt-src rt-src-' + srcClass(s), s + ' × ' + srcCount[s]));
      });
      msgsFrag.appendChild(statWrap);
    }
    var subWrap = el('div', 'rt-msgs');
    rtMsgs.forEach(function (m, mi) {
      var row = el('div', 'rt-msg');
      row.appendChild(el('span', 'rt-msg-idx', '#' + (mi + 1)));
      row.appendChild(el('span', 'rt-src rt-src-' + srcClass(m && m.source), (m && m.source) || 'other'));
      row.appendChild(el('span', 'rt-msg-role', (m && m.role) || '?'));
      var c = el('div', 'rt-msg-content');
      c.textContent = (!m || m.content == null ? '' : String(m.content));
      row.appendChild(c);
      subWrap.appendChild(row);
    });
    msgsFrag.appendChild(subWrap);
    inflowWrap.appendChild(collapsibleSection('提交消息（' + rtMsgs.length + ' 条）', msgsFrag, false));

    body.appendChild(collapsibleSection('流入数据（上游输入）', inflowWrap, false));

    // ====== 节点配置 ======
    var cfgKeys = Object.keys(rtCfg);
    if (cfgKeys.length) {
      var cfgWrap = el('div', 'rt-cfg');
      cfgKeys.sort().forEach(function (k) {
        var kv = el('span', 'rt-cfg-kv');
        kv.appendChild(el('span', 'rt-cfg-k', k));
        kv.appendChild(el('span', 'rt-cfg-v', String(rtCfg[k])));
        cfgWrap.appendChild(kv);
      });
      body.appendChild(collapsibleSection('节点配置（模型/温度/工具）', cfgWrap, false));
    }

    // ====== 可用工具（tool definitions）======
    if (rtTools.length) {
      var toolsWrap = el('div', 'rt-tools');
      rtTools.forEach(function (t, ti) {
        var def = t && (t.function || t);
        var tname = (def && def.name) || (t && t.name) || '(未命名)';
        var tdescRaw = (def && def.description) || '';
        var tdesc = formatRawText(tdescRaw);
        var params = (def && def.parameters) || (t && t.parameters) || null;
        var props = params && typeof params.properties === 'object' ? Object.keys(params.properties) : [];
        var required = params && Array.isArray(params.required) ? params.required : [];
        var hasParams = props.length > 0;
        var row = el('div', 'rt-tool');
        var head = el('div', 'rt-tool-head');
        head.appendChild(el('span', 'rt-tool-name', (ti + 1) + '. ' + tname));
        if (tdesc) {
          var desc = document.createElement('span');
          desc.className = 'rt-tool-desc';
          // 单行直接展示；多行折叠为摘要，点击展开
          if (isSingleLineFormatted(tdesc)) {
            desc.textContent = tdesc.length > 80 ? tdesc.slice(0, 80) + '\u2026' : tdesc;
          } else {
            var firstLine = tdesc.split('\n')[0].trim();
            desc.textContent = (firstLine.length > 70 ? firstLine.slice(0, 70) + '\u2026' : firstLine) + ' \u00b7 \u5c55\u5f00';
            desc.style.cursor = 'pointer';
            desc.title = '\u70b9\u51fb\u5c55\u5f00\u5b8c\u6574\u63cf\u8ff0';
            var descDetail = el('div', 'rt-tool-desc-detail');
            var descPre = el('pre', 'rt-tool-desc-pre');
            descPre.textContent = tdesc;
            descDetail.appendChild(descPre);
            row.appendChild(descDetail);
            desc.addEventListener('click', function (e) {
              e.stopPropagation();
              descDetail.classList.toggle('active');
            });
          }
          head.appendChild(desc);
        }
        var meta = el('span', 'rt-tool-meta');
        meta.textContent = '参数 ' + props.length + ' / 必填 ' + required.length;
        head.appendChild(meta);
        row.appendChild(head);
        if (hasParams) {
          var detail = el('div', 'rt-tool-detail');
          var detailInner = el('pre', 'rt-tool-params');
          detailInner.textContent = JSON.stringify(params, null, 2);
          detail.appendChild(detailInner);
          row.appendChild(detail);
          head.style.cursor = 'pointer';
          head.title = '点击展开/收起参数 schema';
          head.addEventListener('click', function () { detail.classList.toggle('active'); });
        }
        toolsWrap.appendChild(row);
      });
      body.appendChild(collapsibleSection('注册提交的工具（' + rtTools.length + ' 个）', toolsWrap, true));
    }

    // ====== 流出数据（本节点产出）======
    var outflowWrap = el('div', 'rt-tree-group');

    // 模型返回
    var respFrag = document.createDocumentFragment();
    if (rt.returnedContent) {
      var contentBox = el('div', 'rt-returned');
      contentBox.textContent = rt.returnedContent;
      respFrag.appendChild(contentBox);
    }
    if (rt.returnedReasoning) {
      respFrag.appendChild(el('div', 'rt-sub sub2', '推理 (reasoning)'));
      var rb = el('div', 'rt-returned reasoning');
      rb.textContent = rt.returnedReasoning;
      respFrag.appendChild(rb);
    }
    if (rtToolCalls.length) {
      respFrag.appendChild(el('div', 'rt-sub sub2', '请求的工具调用（' + rtToolCalls.length + '）'));
      var tcWrap = el('div', 'rt-toolcalls');
      rtToolCalls.forEach(function (tc) {
        var tcr = el('div', 'rt-toolcall');
        var tname = (tc && tc.name) || '(未知)';
        var targsRaw = (tc && tc.arguments) || '';
        var targs = formatRawText(targsRaw);
        var isSingle = isSingleLineFormatted(targs);
        var head = el('div', 'rt-tc-head');
        head.appendChild(el('span', 'rt-tc-name', tname));
        if (!isSingle) {
          var expand = el('span', 'rt-tc-toggle', '\u5c55\u5f00');
          head.appendChild(expand);
        }
        tcr.appendChild(head);
        var ta = el('pre', 'rt-tc-args' + (isSingle ? ' inline' : ''));
        ta.textContent = targs;
        tcr.appendChild(ta);
        if (!isSingle) {
          head.style.cursor = 'pointer';
          head.title = '点击展开/收起参数';
          head.addEventListener('click', function () {
            var active = ta.classList.toggle('expanded');
            expand.textContent = active ? '\u6536\u8d77' : '\u5c55\u5f00';
          });
        }
        tcWrap.appendChild(tcr);
      });
      respFrag.appendChild(tcWrap);
    }

    if (rtTokens.prompt || rtTokens.completion || rtTokens.total) {
      respFrag.appendChild(el('div', 'rt-sub sub2', 'Token：prompt=' + (rtTokens.prompt || 0) +
        ' completion=' + (rtTokens.completion || 0) + ' total=' + (rtTokens.total || 0)));
    }

    // 模型返回文本（从 respFrag 中提取出来作为流出数据的子项）
    outflowWrap.appendChild(collapsibleSection('模型返回文本', respFrag, false));

    // ====== 工具执行结果 ======
    if (rtToolsExec.length) {
      var execWrap = el('div', 'rt-tools-exec');
      rtToolsExec.forEach(function (te, i) {
        execWrap.appendChild(el('div', 'rt-tool-exec-item', (i+1) + '. ' + te));
      });
      body.appendChild(collapsibleSection('工具执行结果（' + rtToolsExec.length + ' 个）', execWrap, false));
    }

    body.appendChild(collapsibleSection('流出数据（本节点产出）', outflowWrap, false));

    // ====== 报错信息 ======
    var errWrap = el('div', 'rt-error-group');
    if (rt.loopDetected) {
      errWrap.appendChild(el('div', 'rt-err', '⚠ 空转检测：streak=' + (rt.loopStreak || '')));
    } else {
      errWrap.appendChild(el('div', 'rt-empty', '无'));
    }
    body.appendChild(collapsibleSection('报错信息', errWrap, false));

    // 重复对比
    if (rt.loopDetected) {
      var diffWrap = renderContentDiff(rt.loopPrevContent || '', rt.loopCurContent || '');
      body.appendChild(collapsibleSection('⚠ 文本空转：本轮与上轮 content 逐字对比', diffWrap, true));
    }

    var colorKey = rt.loopDetected ? 'round-loop' : 'round';
    return tlNode(colorKey, '第 ' + rt.round + ' 轮', metaWrap, 'round', body, rt.round);
  }

  // 轻量指纹（djb2），用于「内容是否同一份」的快速肉眼比对。
  function rtFingerprint(s) {
    var h = 5381;
    for (var i = 0; i < s.length; i++) { h = ((h << 5) + h + s.charCodeAt(i)) | 0; }
    return (h >>> 0).toString(16).padStart(8, '0');
  }

  // 把文本按「公共前缀 / 差异段 / 公共后缀」三段渲染，差异段高亮。
  function rtDiffSegments(text, pre, sufStart) {
    var frag = document.createDocumentFragment();
    if (pre > 0) frag.appendChild(el('span', 'rt-dseg same', text.slice(0, pre)));
    var mid = text.slice(pre, sufStart);
    if (mid) frag.appendChild(el('span', 'rt-dseg diff', mid));
    else frag.appendChild(el('span', 'rt-dseg empty', '∅'));
    if (sufStart < text.length) frag.appendChild(el('span', 'rt-dseg same', text.slice(sufStart)));
    return frag;
  }

  // 细粒度对比两段 content：字符数/行数/指纹 + 首个差异位置 + 公共前后缀对齐高亮。
  function renderContentDiff(prev, cur) {
    var box = el('div', 'rt-diff');
    var p = prev == null ? '' : String(prev);
    var c = cur == null ? '' : String(cur);
    var pr = Array.from(p), cr = Array.from(c);
    var identical = p === c;

    // 概要度量行
    var stat = el('div', 'rt-diff-stat');
    stat.appendChild(el('span', 'rt-chip', '上轮 ' + pr.length + ' 字符 / ' + p.split('\n').length + ' 行'));
    stat.appendChild(el('span', 'rt-chip', '本轮 ' + cr.length + ' 字符 / ' + c.split('\n').length + ' 行'));
    stat.appendChild(el('span', 'rt-chip', 'fp(上) ' + rtFingerprint(p)));
    stat.appendChild(el('span', 'rt-chip', 'fp(本) ' + rtFingerprint(c)));
    box.appendChild(stat);

    if (identical) {
      box.appendChild(el('div', 'rt-diff-same',
        '✓ 两轮 content 逐字节完全一致（' + pr.length + ' 字符，指纹 ' + rtFingerprint(p) + '）——判定为文本空转'));
      box.appendChild(el('div', 'rt-diff-col-head', '重复的 content（两轮相同）'));
      var same = el('div', 'rt-diff-text');
      same.textContent = c || '(空)';
      box.appendChild(same);
      return box;
    }

    // 公共前缀 / 公共后缀
    var pre = 0;
    while (pre < pr.length && pre < cr.length && pr[pre] === cr[pre]) pre++;
    var suf = 0;
    while (suf < pr.length - pre && suf < cr.length - pre &&
           pr[pr.length - 1 - suf] === cr[cr.length - 1 - suf]) suf++;
    var pMidLen = pr.length - pre - suf;
    var cMidLen = cr.length - pre - suf;

    box.appendChild(el('div', 'rt-diff-diff',
      '✗ 存在差异：公共前缀 ' + pre + ' 字符，公共后缀 ' + suf + ' 字符，' +
      '差异段 上轮 ' + pMidLen + ' 字符 / 本轮 ' + cMidLen + ' 字符（首个差异位于第 ' + (pre + 1) + ' 字符）'));

    box.appendChild(el('div', 'rt-diff-col-head', '上一轮 content（灰=相同，红=差异）'));
    var prevBox = el('div', 'rt-diff-text seg');
    prevBox.appendChild(rtDiffSegments(pr.join(''), pre, pr.length - suf));
    box.appendChild(prevBox);

    box.appendChild(el('div', 'rt-diff-col-head', '本轮 content（灰=相同，红=差异）'));
    var curBox = el('div', 'rt-diff-text seg');
    curBox.appendChild(rtDiffSegments(cr.join(''), pre, cr.length - suf));
    box.appendChild(curBox);
    return box;
  }

  function srcClass(src) {
    if (!src) return 'other';
    if (src.indexOf('config') === 0) return 'config';
    if (src.indexOf('input') === 0) return 'input';
    if (src.indexOf('session') === 0) return 'session';
    if (src.indexOf('loop') === 0) return 'loop';
    return 'other';
  }
  // 暴露给调试/测试（不依赖闭包）
  window.renderRoundTraces = renderRoundTraces;
  window.renderContentDiff = renderContentDiff;

  /** 切换单个节点的展开/收起 */
  function toggleNode(n) {
    n.classList.toggle('collapsed');
  }

  // ============================================================ 模型设置

  function loadModel() {
    return Promise.all([
      api('GET', '/api/ai/config/model'),
      api('GET', '/api/ai/config/models').catch(function () { return []; }),
      api('GET', '/api/ai/config/kinds').catch(function () { return []; })
    ]).then(function (r) {
      S.model = r[0] || {};
      S.modelConfigs = r[1] || [];
      S.kinds = r[2] || [];
      // 预设下拉从 model_configs 数据表取（不含自定义项）
      ['#gmPreset', '#gPreset'].forEach(function (selId) {
        var sel = document.getElementById(selId);
        if (!sel) return;
        sel.innerHTML = '';
        S.modelConfigs.forEach(function (p) {
          var o = el('option', null, (p.name || p.label || '') + '  ' + (p.model || ''));
          o.value = p.id;
          sel.appendChild(o);
        });
      });
      // 同步工具栏快捷模型按钮（解决刷新后显示「—（不指定）」的初始化 bug）
      if (S.syncQuickModelState) S.syncQuickModelState();
    });
  }

  /** 用已注册实现类类型填充 provider 下拉；extra 可追加额外项（如 'custom'）；保留当前值（即便不在列表中，避免既有配置丢失）。 */
  function fillProviderSelect(sel, current, extra) {
    var kinds = S.kinds || [];
    var opts = kinds.slice();
    if (current && opts.indexOf(current) < 0) opts.push(current);
    (extra || []).forEach(function (e) {
      if (opts.indexOf(e) < 0) opts.push(e);
    });
    sel.innerHTML = '';
    opts.forEach(function (k) {
      var o = el('option', null, k || '（请选择）');
      o.value = k || '';
      sel.appendChild(o);
    });
    sel.value = current || (opts[0] || '');
  }

  /** 确保下拉中存在某个取值对应的 option（用于预设回填等场景）。 */
  function ensureProviderOption(sel, value) {
    if (!value) return;
    for (var i = 0; i < sel.options.length; i++) {
      if (sel.options[i].value === value) return;
    }
    var o = el('option', null, value);
    o.value = value;
    sel.appendChild(o);
  }

  function openModelModal() {
    // 每次打开都重新拉取全局默认模型，避免沿用启动时可能已过期的 S.model
    loadModel().then(fillModelModal).catch(function (e) {
      fillModelModal();
      toast('模型配置读取失败：' + e.message, 'err');
    });
    // 注入存储键小字（古董兼容入口 #modalModel，本身仍存 model_defaults）
    applyCfgKeyHints(document.getElementById('modalModel'), CFG_KEY_HINTS_MODAL_MODEL);
  }

  function fillModelModal() {
    var m = S.model || {};
    fillProviderSelect($('#gmProvider'), m.provider || '');
    $('#gmModel').value = m.model || '';
    $('#gmBaseUrl').value = m.baseUrl || '';
    $('#gmApiKey').value = '';
    $('#gmApiKey').placeholder = m.apiKeySet ? ('已配置 ' + (m.apiKey || '****') + '（留空不修改）') : '未配置';
    $('#gmTemp').value = m.temperature !== undefined ? m.temperature : 0.7;
    $('#gmMaxTokens').value = m.maxTokens || 100000;
    $('#gmThinking').checked = !!m.thinking;
    $('#mReasoning').value = m.reasoningEffort || '';
    // 超时参数：后端存毫秒，界面统一「秒」（留空 = 继承内置默认）
    $('#mTimeout').value = (m.timeoutMs > 0) ? Math.round(m.timeoutMs / 1000) : '';
    $('#mConn').value = (m.connectTimeoutMs > 0) ? Math.round(m.connectTimeoutMs / 1000) : '';
    $('#mRetries').value = (m.maxRetries != null) ? m.maxRetries : '';
    $('#gmGlobalStream').checked = getGlobalStreamPref();
    $('#probeResult').textContent = '';
    $('#probeResult').className = 'probe';
    // 预设下拉无「当前默认」概念：默认选中第一个选项即可（用户点「选择」才拷贝字段）
    var defaultId = '';
    var sel = $('#gmPreset');
    // 先确保该 id 对应的 option 存在（防御性）
    var found = false;
    for (var j = 0; j < sel.options.length; j++) {
      if (sel.options[j].value === defaultId) { found = true; break; }
    }
    // 匹配不到则回退到第一个选项（无自定义项，下拉始终有选中）
    sel.value = found ? defaultId : (sel.options.length ? sel.options[0].value : '');
    show('#modalModel');
  }

  function modelForm() {
    var o = {
      provider: $('#gmProvider').value.trim(),
      model: $('#gmModel').value.trim(),
      baseUrl: $('#gmBaseUrl').value.trim(),
      temperature: Number($('#gmTemp').value),
      maxTokens: Number($('#gmMaxTokens').value),
      thinking: $('#gmThinking').checked,
      reasoningEffort: $('#mReasoning').value || undefined
    };
    var k = $('#gmApiKey').value.trim();
    if (k) o.apiKey = k;
    // 超时参数：界面以「秒」为单位，落库统一毫秒（留空 = 继承内置默认，不下发该键）
    var gmToMs = function (sel) {
      var el = $(sel); if (!el) return null;
      var raw = (el.value || '').trim();
      if (raw === '') return null;
      var s = parseInt(raw, 10);
      return (isFinite(s) && s > 0) ? s * 1000 : null;
    };
    var gtMs = gmToMs('#mTimeout'), gcMs = gmToMs('#mConn');
    if (gtMs) o.timeoutMs = gtMs;
    if (gcMs) o.connectTimeoutMs = gcMs;
    var grEl = $('#mRetries');
    if (grEl) {
      var grr = (grEl.value || '').trim();
      if (grr !== '') { var grn = parseInt(grr, 10); if (isFinite(grn) && grn >= 0) o.maxRetries = grn; }
    }
    return o;
  }

  function saveModel() {
    localStorage.setItem(LS_GLOBAL_STREAM, $('#gmGlobalStream').checked ? '1' : '0');
    api('PUT', '/api/ai/config/model', modelForm()).then(function () {
      hide('#modalModel');
      toast('模型配置已保存', 'ok');
      return loadModel();
    }).catch(fail);
  }

  function probeModel() {
    var box = $('#probeResult');
    box.className = 'probe';
    box.textContent = '测试中…';
    api('POST', '/api/ai/config/probe', modelForm()).then(function (d) {
      if (d.ok) {
        box.className = 'probe ok';
        box.textContent = '连接成功 · ' + (d.latencyMs || 0) + 'ms · ' + (d.endpoint || d.baseUrl || '');
      } else {
        box.className = 'probe bad';
        box.textContent = '连接失败：' + (d.error || '未知原因');
      }
    }).catch(function (e) {
      box.className = 'probe bad';
      box.textContent = '连接失败：' + e.message;
    });
  }

  /** 全局配置弹窗内模型配置的「测试连接」。 */
  function probeGlobalModel() {
    var box = $('#probeResultGlobal');
    if (!box) return;
    box.className = 'probe';
    box.textContent = '测试中…';
    var o = {
      provider: $('#gProvider').value.trim(),
      model: $('#gModel').value.trim(),
      baseUrl: $('#gBaseUrl').value.trim()
    };
    var k = $('#gApiKey').value.trim();
    if (k) o.apiKey = k;
    api('POST', '/api/ai/config/probe', o).then(function (d) {
      if (d.ok) {
        box.className = 'probe ok';
        box.textContent = '连接成功 · ' + (d.latencyMs || 0) + 'ms · ' + (d.endpoint || d.baseUrl || '');
      } else {
        box.className = 'probe bad';
        box.textContent = '连接失败：' + (d.error || '未知原因');
      }
    }).catch(function (e) {
      box.className = 'probe bad';
      box.textContent = '连接失败：' + e.message;
    });
  }

  function applyPreset(id) {
    if (!id) return;
    // 从 model_configs 数据表查找
    for (var i = 0; i < S.modelConfigs.length; i++) {
      var p = S.modelConfigs[i];
      if (p.id !== id) continue;
      // 回填全部字段
      if (p.provider) { ensureProviderOption($('#fProvider'), p.provider); $('#fProvider').value = p.provider; }
      if (p.model) $('#fModel').value = p.model;
      if (p.baseUrl) $('#fBaseUrl').value = p.baseUrl;
      if (p.apiKeySet) $('#fApiKey').placeholder = '预设自带 key（留空即用预设）';
      if (p.temperature != null) $('#fTemp').value = p.temperature;
      if (p.maxTokens) $('#fMaxTokens').value = p.maxTokens;
      if (p.thinking) $('#fThinking').checked = !!p.thinking;
      if (p.imageUrlEnabled !== undefined) $('#fVision').checked = !!p.imageUrlEnabled;
      if (p.reasoningEffort !== undefined) $('#fReasoning').value = p.reasoningEffort || '';
      toast('已加载模型配置：「' + (p.name || p.label || '') + '」', 'ok');
      return;
    }
  }

  // ============================================================ 弹窗 / dock

  function show(sel) { $(sel).hidden = false; }
  function hide(sel) { $(sel).hidden = true; }

  function bindModals() {
    // 同时覆盖旧 .modal 与新建worker用的 .worker-config-modal
    $$('.modal, .worker-config-modal').forEach(function (m) {
      m.addEventListener('click', function (e) {
        if (e.target === m) m.hidden = true;
        if (e.target.hasAttribute && e.target.hasAttribute('data-close')) m.hidden = true;
      });
    });
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') $$('.modal, .worker-config-modal').forEach(function (m) { m.hidden = true; });
    });
  }

  function bindDock() {
    // 标准手风琴：全局同时只展开一个 section（不论 worker / studio 模块）。
    var allSections = $$('.dock-acc-section');
    function collapseOthers(section) {
      allSections.forEach(function (s) {
        if (s === section) return;
        s.classList.add('collapsed');
      });
    }
    $$('.dock-acc-header').forEach(function (header) {
      header.addEventListener('click', function () {
        var key = header.getAttribute('data-toggle');
        var section = header.closest('.dock-acc-section');
        var isCollapsed = section.classList.contains('collapsed');

        if (isCollapsed) {
          // 展开此项前，先收起同模块其余项（互斥）
          collapseOthers(section);
          section.classList.remove('collapsed');
          // 延迟加载数据
          if (key === 'directory') loadFiles(S.fileDir).catch(fail);
          if (key === 'todos') loadTodos().catch(fail);
          if (key === 'pending') { loadSessionTasks().catch(fail); }
          if (key === 'context') loadCtxUsage().catch(fail);
          localStorage.setItem(LS_DOCK, key);
        } else {
          // 已展开 → 收起（允许全部收起）
          section.classList.add('collapsed');
          localStorage.removeItem(LS_DOCK);
        }
      });
    });

    // 恢复上次展开状态（仅在同模块内恢复，避免跨模块污染）
    var saved = localStorage.getItem(LS_DOCK);
    if (saved) {
      var t = document.querySelector('.dock-acc-section[data-acc="' + saved + '"]');
      if (t) {
        // 只收起同模块的其他 section
        collapseOthers(t);
        t.classList.remove('collapsed');
      }
      // 如果 saved 指向的 section 不存在（被删/改 key），保持 HTML 默认（session 展开）
    }
  }

  // ============================================================ 启动

  function bind() {
    $('#btnNewWorker').addEventListener('click', function () {
      openWorkerModal(null);
    });
    // 顶部工具栏：编辑员工配置
    $('#btnEditEmployee').addEventListener('click', function () {
      if (!S.worker) { toast('请先从左侧选择一个 worker', 'warn'); return; }
      openWorkerModal(S.worker);
    });
    // 新建worker弹窗：保存 / 取消 / 关闭（×）
    $('#createOk').addEventListener('click', saveWorker);
    $('#createCancel').addEventListener('click', function () { $('#modalWorker').hidden = true; hideRolePresetDropdown(); });
    $('#workerClose').addEventListener('click', function () { $('#modalWorker').hidden = true; hideRolePresetDropdown(); });
    // 一键继承全局：清空本 worker 全部运行参数 / 能力覆盖（运行参数输入框回落全局默认，能力回落全局默认）。
    $('#btnWorkerResetGlobal').addEventListener('click', function () {
      resetWorkerToGlobal();
      toast('已重置为继承全局默认（保存后生效）', 'ok');
    });
    // 工作目录选择器
    $('#btnPickWorkingDir').addEventListener('click', function () {
      DirPicker.open($('#fWorkingDir').value.trim(), function (path) { setWorkingDir(path); });
    });
    $('#btnClearWorkingDir').addEventListener('click', function () { setWorkingDir(''); });
    // 角色预设选择器（弹窗模式）
    $('#btnRolePreset').addEventListener('click', function (e) {
      e.stopPropagation();
      openRolePickerModal();
    });
    $('#rolePresetSearch').addEventListener('input', function () {
      renderRolePresetDropdown(this.value);
    });
    $('#rolePresetSearch').addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { closeRolePickerModal(); $('#fName').focus(); }
    });
    // 弹窗关闭按钮 / 取消按钮
    $('#rpPickClose').addEventListener('click', function () { closeRolePickerModal(); });
    $('#rpPickCancel').addEventListener('click', function () { closeRolePickerModal(); });
    // 能力面板（工具 / 技能 / MCP）主开关：联动列表显隐与禁用态
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.addEventListener('change', function () { setCapMaster(key, this.checked); });
    });
    // 模式下拉框（助理 / 计划 / 问答）：原生 select 自管理选中态，无需额外点击绑定
    var fModeInit = document.getElementById('fMode');
    if (fModeInit && !fModeInit.value) fModeInit.value = 'assistant';
    // 模型配置不再有「继承全局」开关：每个 worker 独立保存（见 openWorkerModal / workerModelConfig）。
    $('#btnReloadWorkers').addEventListener('click', function () {
      loadWorkers().catch(fail);
    });
    // 模型配置：从预设表选择按钮
    var btnPick = $('#btnPickModelPreset');
    if (btnPick) btnPick.addEventListener('click', function () {
      mtPickMode = true;
      mtPickTarget = 'worker';
      closeTsMenu();
      mtEditingId = null;
      $('#mtForm').hidden = true;
      $('#mtSave').hidden = true;
      $('#mtNew').style.display = 'none';
      $('#modalModelTable .modal-head span').textContent = '选择模型预设';
      $('#mtSearch').value = '';
      loadModelTable().then(function () { show('#modalModelTable'); }).catch(fail);
    });
    // 全局配置：从预设表选择按钮
    var btnPickG = $('#btnPickGlobalModelPreset');
    if (btnPickG) btnPickG.addEventListener('click', function () {
      mtPickMode = true;
      mtPickTarget = 'global';
      closeTsMenu();
      mtEditingId = null;
      $('#mtForm').hidden = true;
      $('#mtSave').hidden = true;
      $('#mtNew').style.display = 'none';
      $('#modalModelTable .modal-head span').textContent = '选择模型预设';
      $('#mtSearch').value = '';
      loadModelTable().then(function () { show('#modalModelTable'); }).catch(fail);
    });

    // 左缘图标导航 + 分组侧边栏交互
    $('#tsWorkersBtn').addEventListener('click', function () {
      switchModule('workers');
      var c = $('#workerList'); if (c) c.scrollTop = 0;
      var s = $('#workerSearch'); if (s) { s.focus(); s.select(); }
    });
    // （工作室 tab 已合并进员工模块：tsStudiosBtn 已从 DOM 移除，评审委员会作为员工模块附加 dock 面板）
    // 工具条最上方：仅控制左侧员工栏 <aside id="colLeft" class="col col-left tool-window"> 的显示/隐藏
    $('#tsToggleLeft').addEventListener('click', function () {
      var left = $('#colLeft');
      if (!left) return;
      var hidden = left.classList.toggle('hidden');
      this.classList.toggle('active', !hidden);
      this.title = hidden ? '显示员工栏' : '隐藏员工栏';
    });
    $('#tsMenuBtn').addEventListener('click', function (e) {
      e.stopPropagation();
      var p = $('#tsMenuPopup');
      if (p.style.display === 'block') { p.style.display = 'none'; this.classList.remove('active'); return; }
      var r = this.getBoundingClientRect();
      p.style.left = (r.right + 6) + 'px';
      p.style.bottom = 'auto';
      p.style.transform = 'none';
      p.style.display = 'block';
      // 先显示再测量高度：按钮贴底时向上展开，避免弹出菜单溢出视口
      var ph = p.offsetHeight;
      var belowSpace = window.innerHeight - r.bottom;
      if (ph + 8 <= belowSpace) {
        p.style.top = (r.bottom + 6) + 'px';
      } else {
        p.style.top = Math.max(8, r.top - ph - 6) + 'px';
      }
      this.classList.add('active');
    });
    document.addEventListener('click', function (e) {
      var p = $('#tsMenuPopup');
      if (p && p.style.display === 'block' && !e.target.closest('#tsMenuPopup') && !e.target.closest('#tsMenuBtn')) {
        p.style.display = 'none';
        var b = $('#tsMenuBtn'); if (b) b.classList.remove('active');
      }
    });
    // 更多功能：维护入口（工具自检入口已移入 worker 编辑弹窗「工具」页签）
    $('#tsMenuRolePresets').addEventListener('click', openRolePresetsModal);
    $('#tsMenuModelTable').addEventListener('click', openModelTableModal);
    $('#tsMenuBasicInfo').addEventListener('click', openGlobalConfigModal);
    // worker 弹窗「工具」页签：工具测试入口（以该 worker 的工作目录实测工具 / 技能 / MCP）
    var btnToolTest = $('#btnWorkerToolTest');
    if (btnToolTest) btnToolTest.addEventListener('click', openCapabilityTestModal);
    // 弹窗内左侧分类导航：点击切换右侧面板（worker 弹窗已改为标题栏折叠，无需此绑定）
    document.querySelectorAll('#biSidebar .wm-cat-item').forEach(function (it) {
      it.addEventListener('click', function () { switchGlobalCat(it.getAttribute('data-cat')); });
    });
    // 角色预设维护表单
    $('#rpSearch').addEventListener('input', function () { renderRolePresetsTable(this.value); });
    $('#rpNew').addEventListener('click', newRolePreset);
    $('#rpSave').addEventListener('click', saveRolePreset);
    $('#rpCancel').addEventListener('click', function () { $('#modalRolePresets').hidden = true; });
    document.querySelectorAll('#rpFModeRow .mode-pick').forEach(function (btn) {
      btn.addEventListener('click', function () {
        $$('#rpFModeRow .mode-pick').forEach(function (b) { b.classList.remove('active'); });
        btn.classList.add('active');
      });
    });
    // 模型配置值表维护表单
    $('#mtSearch').addEventListener('input', function () { renderModelTable(this.value); });
    $('#mtNew').addEventListener('click', newModelRow);
    $('#mtSave').addEventListener('click', saveModelRow);
    $('#mtCancel').addEventListener('click', function () { $('#modalModelTable').hidden = true; });
    // 基础信息维护表单
    $('#biSave').addEventListener('click', saveGlobalConfig);
    $('#workerSearch').addEventListener('input', function () { filterWorkers(this.value); });

    // 压制 Chrome 自动补全下拉框：先设 readonly（Chrome 不对 readonly 弹历史列表），
    // 聚焦时再移除 readonly 恢复可输入。
    var es = $('#workerSearch');
    if (es) {
      es.setAttribute('readonly', '');
      es.addEventListener('focus', function () { this.removeAttribute('readonly'); });
      es.addEventListener('blur', function () { this.setAttribute('readonly', ''); });
    }

    // 新建worker表单：拦截 Enter 隐式提交（避免页面刷新），统一走保存按钮
    var ef = $('#workerForm');
    if (ef) ef.addEventListener('submit', function (e) { e.preventDefault(); saveWorker(); });

    // 顶部「全局配置」按钮已移除（worker 模型配置改为独立副本，入口在 worker 弹窗 / 快捷模型）
    var bm = $('#btnModel');
    if (bm) bm.addEventListener('click', openGlobalConfigModal);
    $('#btnSaveModel').addEventListener('click', saveModel);
    $('#btnProbe').addEventListener('click', probeModel);
    var btnProbeGlobal = $('#btnProbeGlobal');
    if (btnProbeGlobal) btnProbeGlobal.addEventListener('click', probeGlobalModel);
    $('#gmPreset').addEventListener('change', function () { applyPreset($('#gmPreset').value); });

    // 单按钮二合一：忙且无文本 → 停止；有文本 → 发送（忙时只入本地队列，不碰服务端）
    // 发送前会先删除当前会话所有非运行中任务，避免旧任务/旧消息干扰重发（需求：先调用 tdel-btn 删除逻辑再重新发送）。
    $('#btnSend').addEventListener('click', function () {
      var ta = $('#chatInput');
      var hasText = ta && (ta.value || '').trim().length > 0;
      if (S.busy && !hasText) { stopChat(); return; }
      // 忙时 send() 只会写本地队列，一个请求都不发 —— 也就没理由顺手删服务端的积压任务。
      if (S.busy) { send(); return; }
      deleteNonRunningSessionTasks().then(send).catch(send);
    });
    $('#btnAttach').addEventListener('click', function () {
      var fi = $('#fileAttach');
      if (fi && !fi.disabled) fi.click();
    });
    $('#btnClearInput').addEventListener('click', function () {
      var input = $('#chatInput');
      input.value = '';
      S._fitInput && S._fitInput();
      refreshComposerButtons();
      clearAttachments();
    });
    $('#fileAttach').addEventListener('change', function () {
      var files = Array.prototype.slice.call(this.files || []);
      var self = this;
      if (!files.length) return;
      var vision = !!(S.worker && S.worker.visionEnabled);
      // 非视觉模型：过滤掉图片（用户需求：不支持视觉的模型不发送图片）
      var picked = [], skippedImg = 0, skippedNames = [];
      files.forEach(function (f) {
        var isImg = (f.type && f.type.indexOf('image/') === 0);
        if (isImg && !vision) { skippedImg++; skippedNames.push(f.name); return; }
        picked.push(f);
      });
      if (skippedImg) {
        toast('当前模型不支持图片，已跳过 ' + skippedImg + ' 个图片文件', 'warn');
        S.skippedImages = S.skippedImages || [];
        skippedNames.forEach(function (n) { if (S.skippedImages.indexOf(n) < 0) S.skippedImages.push(n); });
        renderSkippedImages();
      }
      if (!picked.length) { self.value = ''; return; }
      // 先并行读取文本类文件内容（发送时随附件注入模型正文），读完再上传
      var reads = picked.map(function (f) {
        if (!isTextFile(f)) return Promise.resolve(null);
        return readFileText(f).then(function (txt) { return { key: f.name + '\u0000' + f.size, txt: txt }; });
      });
      Promise.all(reads).then(function (resList) {
        var textMap = {};
        resList.forEach(function (r) { if (r) textMap[r.key] = r.txt; });
        return uploadFiles(picked).then(function (items) {
          items.forEach(function (it) {
            var mime = it.mime || '';
            var isImg = mime.indexOf('image/') === 0;
            var key = it.name + '\u0000' + it.size;
            // 优先使用客户端读取的内容，其次用服务端返回的 content（后端对文本文件已注入）
            var content = textMap[key] != null ? textMap[key] : (it.content || null);
            S.attachments.push({
              id: it.id, url: it.url, name: it.name, mime: mime, size: it.size,
              kind: isImg ? 'image' : (it.kind || 'file'), content: content
            });
          });
          renderAttachPreview();
        });
      }).catch(function (e) {
        toast('文件上传失败：' + (e && e.message ? e.message : '未知错误'), 'err');
      }).then(function () { self.value = ''; });
    });
    $('#btnClearChat').addEventListener('click', clearChat);
    // 快捷模型设置（⚙ 按钮）：两行 + 子菜单 + 存储位置提示
    //   模型行：选项取自 /api/ai/config/models（即 model_configs 表），不再硬编码温度档。
    //   推理强度：固定 enum（暂无 API 暴露），仅写入 reasoningEffort 字段。
    //   读写端点：始终写入当前 worker 自身的 modelConfig（详见 persistQuickModel）。
    initQuickModelSettings();
    function initQuickModelSettings() {
      var btn = $('#btnQuickModel');
      var pop = $('#quickModelPopover');
      var sub = $('#qmSubmenu');
      if (!btn || !pop || !sub) return;
      // 推理强度 enum（与全局默认配置 → 模型配置 → 推理强度下拉完全对齐：
      //   (不指定)/最小/低/中/高/最高；最高档 v='maximum' 在 DeepSeek 端归一化为 'max'）
      var QM_REASONING_OPTS = [
        { v: '',         label: '(不指定)' },
        { v: 'minimal',  label: '最小' },
        { v: 'low',      label: '低' },
        { v: 'medium',   label: '中' },
        { v: 'high',     label: '高' },
        { v: 'maximum',  label: '最高' },
      ];
      function reasoningText(v) {
        var o = QM_REASONING_OPTS.find(function (x) { return x.v === v; });
        return o ? o.label : String(v || '');
      }
      // 当前选中模型对象（优先 liveModels，其次 modelConfigs）
      function pickModelById(id) {
        if (!id) return null;
        var live = (S.liveModels || []).find(function (m) { return m.id === id; });
        if (live) return { id: live.id, label: live.id, provider: live.provider, baseUrl: live.baseUrl, _source: 'live' };
        var row = (S.modelConfigs || []).find(function (m) { return m.id === id; });
        if (row) return row;
        return { id: id, label: id, _source: 'unknown' };
      }
      function modelLabel(m) {
        if (!m) return '—';
        // 优先展示真实模型名：model_configs 预设行的 name 是「预设别名」（如「内网 MLX」），
        // 折叠态按钮应显示实际模型名（如 Qwen3.6-35B-A3B-8bit）而非别名；live 模型无 model 字段则回落 id。
        return m.model || m.label || m.name || m.id || '—';
      }
      function truncate(s, n) {
        s = String(s || '');
        return s.length > n ? s.slice(0, n - 1) + '…' : s;
      }
      function renderRowTexts() {
        var rt = $('#qmReasoningText'); if (rt) rt.textContent = reasoningText(S.quickReasoningEffort);
        var mt = $('#qmModelText'); if (mt) mt.textContent = modelLabel(pickModelById(S.quickModelId));
        renderQuickModelLabel();
      }
      function renderQuickModelLabel() {
        var main = $('#qmMainLabel'); var sub = $('#qmSubLabel');
        if (!main || !sub) return;
        var m = pickModelById(S.quickModelId);
        main.textContent = truncate(modelLabel(m), 18);
        sub.textContent = reasoningText(S.quickReasoningEffort);
      }
      // 根据当前生效配置（worker 独立配置或默认配置）同步快捷按钮状态，不触发远端探活。
      // 远端模型列表仍延迟到 popover 打开时拉取（loadCurrentModelConfig）。
      function syncQuickModelState() {
        var cfg = null;
        if (S.worker && S.worker.modelConfig && Object.keys(S.worker.modelConfig).length &&
            S.worker.modelConfig.inherit !== true) {
          cfg = S.worker.modelConfig;
        } else {
          cfg = S.model || {};
        }
        S.quickReasoningEffort = (cfg && cfg.reasoningEffort) || '';
        var modelName = (cfg && cfg.model) || '';
        S.quickModelId = modelName;
        if (S.modelConfigs && modelName) {
          var match = S.modelConfigs.find(function (m) { return m.model === modelName; });
          if (match) S.quickModelId = match.id;
        }
        renderQuickModelLabel();
      }
      S.syncQuickModelState = syncQuickModelState;
      // 初始化默认值（boot 完成 / worker 切换 / loadModel 后会由 syncQuickModelState 覆盖为真实值）
      S.quickModelId = '';
      S.quickReasoningEffort = '';
      S.liveModels = [];        // 当前 worker 远端 /v1/models 返回的实时模型列表 [{id, owned_by, provider, baseUrl}]
      S.liveModelsKey = '';     // 缓存键：provider + '|' + baseUrl
      S.liveModelsLoading = false;     // 探活进行中（子菜单显示「正在获取…」而非基础表兜底）
      S.liveModelsUnreachable = false; // 下游不可达（探活失败）：子菜单显示空，不回退基础表
      S._liveModelsPromise = null;     // 进行中的探活 promise（子菜单打开时用于完成后重渲染）
      S._qmLiveCfg = null;             // 最近一次探活的 {provider, baseUrl}
      renderRowTexts();

      /**
       * 按当前 worker 配置（provider+baseUrl）走「后端代理」调 /v1/models 拿实时模型列表。
       * 不从基础表 model_configs 取（那些是预置的 DeepSeek 官方 / 内网 MLX 等少数几条，跟实际 worker
       * 连接的下游服务器能提供的模型清单不一致，例如 MLX 上面有 Qwen3.6-27B / Qwen3.6-35B-A3B-6bit /
       * Qwen3.6-35B-A3B-8bit / Qwen3.8-27B 等 7 个 Qwen 系列）。
       *
       * 用 POST /api/ai/config/probe：body 只传 {provider, baseUrl}（不传 apiKey，
       * 让后端用该 worker 落库的 model_config（含独立 apiKey）调用远端，避免前端持有/传输密钥）。
       *
       * 缓存：相同 workerId+provider+baseUrl 60s 内复用；切换 worker / 改 baseUrl 后重新拉。
       */
      function loadLiveModels(cfg) {
        if (!cfg || !cfg.baseUrl) {
          S.liveModels = [];
          S.liveModelsKey = '';
          S.liveModelsLoading = false;
          S.liveModelsUnreachable = false;
          return Promise.resolve([]);
        }
        var key = (cfg.workerId || '') + '|' + (cfg.provider || '') + '|' + cfg.baseUrl;
        var now = Date.now();
        if (key === S.liveModelsKey && S.liveModels && S.liveModels._ts && (now - S.liveModels._ts) < 60000) {
          return Promise.resolve(S.liveModels);
        }
        S.liveModelsLoading = true;
        var p = api('POST', '/api/ai/config/probe', { workerId: cfg.workerId, provider: cfg.provider, baseUrl: cfg.baseUrl })
          .then(function (d) {
            S.liveModelsLoading = false;
            var data = (d && d.data) ? d.data : d;
            if (!data || !data.ok) {
              // 下游不可达：显示空，不缓存（下次打开重试），也不回退基础表预置列表
              S.liveModels = [];
              S.liveModelsKey = '';
              S.liveModelsUnreachable = true;
              return [];
            }
            S.liveModelsUnreachable = false;
            var list = [];
            if (data.models) {
              // OpenAI standard: {object:'list', data:[{id, owned_by, ...}]}
              var arr = data.models;
              if (arr && arr.data && Array.isArray(arr.data)) arr = arr.data;
              if (Array.isArray(arr)) {
                arr.forEach(function (it) {
                  if (!it) return;
                  var id = it.id || it.model || it.name;
                  if (!id) return;
                  list.push({
                    id: id,
                    owned_by: it.owned_by || it.owner || '',
                    provider: cfg.provider,
                    baseUrl: cfg.baseUrl,
                  });
                });
              }
            }
            list._ts = now;
            list._key = key;
            S.liveModels = list;
            S.liveModelsKey = key;
            return list;
          })
          .catch(function (e) {
            // 探活异常（网络失败/接口报错）＝下游不可达：显示空，不缓存（下次打开重试），不回退基础表
            S.liveModelsLoading = false;
            S.liveModels = [];
            S.liveModelsKey = '';
            S.liveModelsUnreachable = true;
            return [];
          });
        S._liveModelsPromise = p;
        return p;
      }

      function buildModelOptions() {
        // 下游不可达（探活失败）：显示空，绝不回退 modelConfigs（基础表预置列表会误导用户以为模型可用）
        if (S.liveModelsUnreachable) return [];
        // 优先 liveModels（远端实时），仅「无可探活端点（无 baseUrl）」才 fallback modelConfigs
        var live = S.liveModels || [];
        if (live.length) {
          return live.map(function (m) {
            return {
              id: m.id,
              label: m.id,
              sub: m.owned_by ? ' ' + m.owned_by : (' ' + (m.provider || '') + ' · 实时'),
            };
          });
        }
        var list = S.modelConfigs || [];
        return list.map(function (m) {
          return {
            id: m.id,
            label: modelLabel(m),
            sub: m.provider ? (' ' + m.provider + '/' + (m.model || m.id)) : '',
          };
        });
      }
      function openSubmenu(rowEl) {
        var key = rowEl.getAttribute('data-qm-row');
        sub.dataset.key = key;
        pop.querySelectorAll('.qm-row.qm-open').forEach(function (r) { r.classList.remove('qm-open'); });
        rowEl.classList.add('qm-open');
        var html = '';
        if (key === 'model') {
          if (S.liveModelsLoading) {
            // 探活进行中：显示加载态，完成后若子菜单仍开着则原地重渲染
            html = '<div class="qm-sub-empty">正在获取模型列表…</div>';
            var pLive = S._liveModelsPromise;
            if (pLive) pLive.then(function () {
              if (!sub.hidden && sub.dataset.key === 'model') openSubmenu(rowEl);
            });
          } else {
            // 无缓存（首次/已过期）且已知探活端点：现场补一次探活，完成后原地重渲染
            if (!S.liveModelsKey && !S.liveModelsUnreachable && S._qmLiveCfg && S._qmLiveCfg.baseUrl) {
              var p2 = loadLiveModels(S._qmLiveCfg);
              if (p2) p2.then(function () {
                if (!sub.hidden && sub.dataset.key === 'model') openSubmenu(rowEl);
              });
              if (S.liveModelsLoading) html = '<div class="qm-sub-empty">正在获取模型列表…</div>';
            }
            if (!html) {
              var opts = buildModelOptions();
              if (!opts.length) {
                html = '<div class="qm-sub-empty">' + (S.liveModelsUnreachable
                  ? '下游模型不可达，暂无可用模型'
                  : '暂无模型（请去「更多 → 模型配置值表」添加）') + '</div>';
              } else {
                opts.forEach(function (o) {
                  var sel = o.id === S.quickModelId;
                  html += '<div class="qm-sub-opt' + (sel ? ' selected' : '') + '" data-qm-sub-value="' + escHtml(o.id) + '">' +
                    '<span class="qm-sub-name">' + escHtml(o.label) + '</span>' +
                    '<span class="qm-sub-sub">' + escHtml(o.sub) + '</span>' +
                    '</div>';
                });
              }
            }
          }
        } else if (key === 'reasoning') {
          QM_REASONING_OPTS.forEach(function (o) {
            var sel = o.v === S.quickReasoningEffort;
            html += '<div class="qm-sub-opt' + (sel ? ' selected' : '') + '" data-qm-sub-value="' + escHtml(o.v) + '">' + escHtml(o.label) + '</div>';
          });
        }
        sub.innerHTML = html;
        sub.hidden = false;
        // 「都向上弹」+ 子菜单 fixed 自适应：
        //   left = popover.right + 4（超视口右则贴右；超左则贴左）
        //   bottom = vh - row.top + 4 → sub 底边贴在 row 上方 4px（向上展开）
        //   max-height = row 上方可用空间（避免越出视口顶）
        //   必要时把 popover 下移（同步 rowR0）使 sub 完全在视口内
        var MENU_PAD = 6;
        var ROW_GAP = 4;
        var vh = window.innerHeight || document.documentElement.clientHeight;
        var vw = window.innerWidth || document.documentElement.clientWidth;
        var popR = pop.getBoundingClientRect();
        var rowR0 = rowEl.getBoundingClientRect();
        // 第一次布局：贴 rowEl 上方（向上弹）
        sub.style.left = Math.min(popR.right + 4, Math.max(MENU_PAD, vw - 144 - MENU_PAD)) + 'px';
        sub.style.top = 'auto';
        sub.style.bottom = (vh - rowR0.top + ROW_GAP) + 'px';
        // 上方可用高度 = row.top - GAP - PAD（向下展开时 = vh - bottom）
        var availH = Math.max(60, rowR0.top - ROW_GAP - MENU_PAD);
        sub.style.maxHeight = availH + 'px';
        var subR = sub.getBoundingClientRect();
        // 顶部越界（row 接近视口顶）：把 popover 下移 → rowR0 下移 → 上方空间变大
        if (subR.top < MENU_PAD) {
          var diffTop = MENU_PAD - subR.top;
          var curTop1 = parseFloat(pop.style.top) || popR.top;
          pop.style.top = (curTop1 + diffTop) + 'px';
          var newRowTop = rowR0.top + diffTop;
          sub.style.bottom = (vh - newRowTop + ROW_GAP) + 'px';
          sub.style.maxHeight = Math.max(60, newRowTop - ROW_GAP - MENU_PAD) + 'px';
          subR = sub.getBoundingClientRect();
        }
        // 底部越界（向上弹理论上 subR.bottom ≤ row.top - 4，但 row 接近视口底要兜底）
        if (subR.bottom > vh - MENU_PAD) {
          var diffBot = subR.bottom - (vh - MENU_PAD) + MENU_PAD;
          var curTop2 = parseFloat(pop.style.top) || popR.top;
          pop.style.top = (curTop2 + diffBot) + 'px';
          var newRowTop2 = rowR0.top + diffBot;
          sub.style.bottom = (vh - newRowTop2 + ROW_GAP) + 'px';
          sub.style.maxHeight = Math.max(60, newRowTop2 - ROW_GAP - MENU_PAD) + 'px';
          subR = sub.getBoundingClientRect();
        }
        // 左/右越界
        if (subR.left < MENU_PAD) sub.style.left = MENU_PAD + 'px';
        if (subR.right > vw - MENU_PAD) sub.style.left = Math.max(MENU_PAD, vw - subR.width - MENU_PAD) + 'px';
      }
      function closeSubmenu() { sub.hidden = true; }
      function closePopover() { pop.hidden = true; closeSubmenu(); }
      // 按钮 click：切换主 popover（向上弹：避免视口底部空间不足被裁）
      btn.addEventListener('click', function (e) {
        e.stopPropagation();
        if (pop.hidden) {
          var rect = btn.getBoundingClientRect();
          // 先临时显示以测量高度，再定位到按钮上方
          pop.hidden = false;
          pop.style.left = rect.left + 'px';
          pop.style.visibility = 'hidden';
          var h = pop.offsetHeight || 200;
          pop.style.visibility = '';
          pop.style.top = Math.max(6, rect.top - h - 6) + 'px';
          loadCurrentModelConfig().then(renderRowTexts);
        } else {
          closePopover();
        }
      });
      // 行 click：打开子菜单
      pop.querySelectorAll('.qm-row[data-qm-row]').forEach(function (row) {
        row.addEventListener('click', function (e) {
          e.stopPropagation();
          openSubmenu(row);
        });
      });
      // 子菜单选项 click：更新 state + 写入后端（按 inherit 选端点）+ 渲染 + 关闭子菜单
      sub.addEventListener('click', function (e) {
        e.stopPropagation();
        var opt = e.target.closest('.qm-sub-opt');
        if (!opt) return;
        var v = opt.getAttribute('data-qm-sub-value');
        var key = sub.dataset.key;
        if (!key) return;
        if (key === 'model') S.quickModelId = v;
        else if (key === 'reasoning') S.quickReasoningEffort = v;
        renderRowTexts();
        // 持久化到后端（按 inherit 选全局或独立端点）
        persistQuickModel(key);
        closeSubmenu();
      });

      /**
       * 若 worker edit dialog 当前正打开且编辑的就是 S.worker，
       * 重新填充「继承全局 / 模型 / 推理强度 / temperature / thinking / vision / maxTokens」
       * 等所有派生自 S.model 或 S.worker.modelConfig 的字段。
       * 不重置 fApiKey（保留用户已输入但未保存的 key 草稿）。
       */
      function refreshWorkerModalIfOpen() {
        var modal = document.getElementById('modalWorker');
        if (!modal || modal.hidden) return;
        if (modal.getAttribute('data-id') !== (S.worker && S.worker.id)) return;
        var w = S.worker;
        var wm = (w && w.modelConfig) || {};
        var gm = S.model || {};
        // 新建、或历史数据仍为继承壳（无实际字段 / 显式 inherit:true）时回退默认配置。
        var useDefault = !wm || Object.keys(wm).length === 0 || wm.inherit === true;
        var src = useDefault ? gm : wm;
        fillProviderSelect($('#fProvider'), src.provider || '');
        $('#fModel').value = src.model || '';
        $('#fBaseUrl').value = src.baseUrl || '';
        // fApiKey 不动（用户可能正在输入）
        $('#fTemp').value = (src.temperature !== undefined && src.temperature !== null) ? src.temperature : 0.7;
        $('#fMaxTokens').value = src.maxTokens || 100000;
        $('#fThinking').checked = (src.thinking !== undefined) ? !!src.thinking : true;
        $('#fVision').checked = (src.imageUrlEnabled !== undefined) ? !!src.imageUrlEnabled : false;
        $('#fReasoning').value = src.reasoningEffort || '';
      }

      /**
       * 持久化当前选择：
       *   - model 行：写 provider + model + temperature（来自被选 model_configs 行）+ 当前 reasoningEffort
       *   - reasoning 行：只更新 reasoningEffort，不动 model 相关字段
       *
       * 端点：始终写入当前 worker 自身（workers.model_config_json JSON 列）。
       * 每个 worker 拥有独立模型配置，与默认配置无继承关系。
       * 失败 toast，成功静默。
       */
      function persistQuickModel(changedKey) {
        if (!S.worker) return;
        var wm = (S.worker.modelConfig) || {};
        var picked = pickModelById(S.quickModelId);
        var reasoningEffort = S.quickReasoningEffort || '';
        // 以 worker 自身配置为基座（独立副本），叠加本次选择。
        // 关键：apiKey 绝对不能回传。S.worker.modelConfig 来自 API 出口脱敏对象，
        // 若回传会把掩码串写回 DB；即使后端 mergeModelConfig 会识别 ****，
        // 前端也不应承担此风险。快速选择器只改 model/reasoning，不应带 apiKey。
        var newMc = Object.assign({}, wm, { reasoningEffort: reasoningEffort });
        delete newMc.apiKey;
        delete newMc.api_key;
        delete newMc.apikey;
        if (changedKey === 'model' || (changedKey === undefined && picked)) {
          // 兼容两种来源：
          //   modelConfigs 行: {id, name, provider, model, baseUrl, temperature, ...}
          //   liveModels 项:   {id, provider, baseUrl, _source:'live'}  （同一 baseUrl 共享）
          //   切换 model 时只换 model 名字，baseUrl/provider 保留当前 worker 的；temperature 来自 wm 默认
          var pickedModelName = picked ? (picked.model || picked.id) : '';
          var pickedProvider = picked ? (picked.provider || '') : '';
          var pickedBaseUrl = picked ? (picked.baseUrl || '') : '';
          newMc.model = pickedModelName;
          if (pickedProvider) newMc.provider = pickedProvider;
          if (pickedBaseUrl) newMc.baseUrl = pickedBaseUrl;
          newMc.temperature = (typeof picked.temperature === 'number') ? picked.temperature : (wm.temperature || 0.7);
        }
        // 写 worker 自身：本地缓存同步 + 刷新行文字 + 若 dialog 开着也重渲染
        api('PUT', '/api/ai/workers/' + S.worker.id, { modelConfig: newMc })
          .then(function () {
            S.worker.modelConfig = newMc;
            if (Array.isArray(S.workers)) {
              var i2 = S.workers.findIndex(function (x) { return x.id === S.worker.id; });
              if (i2 >= 0) S.workers[i2].modelConfig = newMc;
            }
            renderRowTexts();
            renderQuickModelLabel();
            refreshWorkerModalIfOpen();
          })
          .catch(function (e) {
            toast('保存 worker 设置失败：' + (e && e.message || '未知'), 'err');
          });
      }

      /**
       * 打开 popover 时拉取当前实际生效配置：worker 独立配置直接取自身；
       * 仅历史数据显式 inherit:true 才回退全局默认。
       * 拉完后再走「远端 /v1/models」实时拉当前 worker 端点可用的模型列表（写入 S.liveModels），
       * 优先按 provider+model 命中 liveModels 项，回填到 S.quickModelId。
       */
      function loadCurrentModelConfig() {
        if (!S.worker) return Promise.resolve();
        var wm = (S.worker.modelConfig) || {};
        var inherit = wm.inherit === true; // 仅历史数据显式 inherit:true 才回退全局
        var cfgP = inherit
          ? api('GET', '/api/ai/config/model').catch(function () { return null; })
          : Promise.resolve(wm);
        return cfgP.then(function (cfg) {
          if (!cfg) return;
          // 推理强度
          var re = (typeof cfg.reasoningEffort !== 'undefined')
            ? cfg.reasoningEffort
            : (typeof cfg.reasoning_effort !== 'undefined' ? cfg.reasoning_effort : '');
          S.quickReasoningEffort = re || '';
          // 实时拉当前 worker 端点的模型列表
          S._qmLiveCfg = { provider: cfg.provider, baseUrl: cfg.baseUrl, workerId: S.worker && S.worker.id };
          return loadLiveModels({ provider: cfg.provider, baseUrl: cfg.baseUrl, workerId: S.worker && S.worker.id }).then(function (live) {
            if (!cfg.model) return;
            // 优先按 liveModels 命中：相同 baseUrl 下找同名 model
            var match = null;
            if (live && live.length) {
              match = live.find(function (m) { return m.id === cfg.model; }) || null;
            }
            if (!match && S.modelConfigs && S.modelConfigs.length) {
              // 退化：基础表里按 provider+model 命中
              match = (S.modelConfigs || []).find(function (m) {
                return m.provider === cfg.provider && m.model === cfg.model;
              }) || null;
              if (!match) match = (S.modelConfigs || []).find(function (m) { return m.model === cfg.model; }) || null;
              if (match) match = { id: match.id };
            }
            if (!match && cfg.model) {
              // 最后兜底：直接把 model 名作为 id（用户在远端新加的模型）
              match = { id: cfg.model };
            }
            S.quickModelId = match ? match.id : '';
          });
        });
      }
      // 全局点击 / ESC：关闭主 popover + 子菜单
      document.addEventListener('click', function (e) {
        if (pop.hidden && sub.hidden) return;
        if (e.target.closest('#quickModelPopover') || e.target.closest('#btnQuickModel')) return;
        closePopover();
      });
      document.addEventListener('keydown', function (e) {
        if (e.key === 'Escape') closePopover();
      });
    }
    $('#btnToggleDock').addEventListener('click', function () {
      var right = $('#colRight');
      var hidden = right.classList.toggle('dock-hidden');
      var rs = $('#rightResizer');
      if (rs) rs.classList.toggle('hidden', hidden);
      this.classList.toggle('off', hidden);
      this.title = hidden ? '显示右侧面板' : '隐藏右侧面板';
    });
    $('#btnCloseChat').addEventListener('click', closeCurrentChat);
    // 上下文用量：dock 面板刷新按钮 + 展开时自动加载
    var reloadCtxBtn = $('#btnReloadCtxUsage');
    if (reloadCtxBtn) reloadCtxBtn.addEventListener('click', function () { if (S.worker) loadCtxUsage(); });
    // 监听 context 面板展开 → 首次展开时自动加载
    document.querySelectorAll('.dock-acc-header[data-toggle="context"]').forEach(function (h) {
      h.addEventListener('click', function () {
        var sec = this.closest('.dock-acc-section');
        if (sec && !sec.classList.contains('collapsed') && S.worker && !ctxLoaded) {
          loadCtxUsage();
        }
      });
    });
    $('#chatInput').addEventListener('keydown', function (e) {
      if (S_slash.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); slashMove(1); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); slashMove(-1); return; }
        if (e.key === 'Enter' || e.key === 'Tab') {
          if (S_slash.items.length) { e.preventDefault(); applySlash(S_slash.items[S_slash.index]); }
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); closeSlashMenu(); return; }
      } else if (S_at.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); atMove(1); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); atMove(-1); return; }
        if (e.key === 'Enter' || e.key === 'Tab') {
          if (S_at.items.length) { e.preventDefault(); applyAtRef(S_at.items[S_at.index]); }
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); closeAtMenu(); return; }
      }
      // 输入法组词期间的回车是在「确认候选词」，不是发送 —— 中文输入下少这一道就会误发。
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(); }
    });

    // 本地待发队列：整张列表只绑一次点击委托
    bindChatQueue();

    /* textarea 自动撑高：随内容行数动态调整高度 */
    (function () {
      var ta = $('#chatInput');
      function fit() {
        ta.style.height = 'auto';
        ta.style.height = Math.min(ta.scrollHeight, 200) + 'px';
        refreshComposerButtons();
      }
      ta.addEventListener('input', fit);
      // 初始适配 + 窗口 resize 后也重新计算（防极端情况）
      fit();
      window.addEventListener('resize', fit);
      // 暴露给 send() 清空后调用
      S._fitInput = fit;
      // 斜杠指令 / @文件引用 面板：输入时分别根据 caret 处 / 或 @ 开头的词触发与过滤
      ta.addEventListener('input', function () { updateSlashMenu(); updateAtMenu(); });
      // 事件委托：面板只绑定一次，避免每次渲染重复 addEventListener
      attachPaletteDelegation('#slashMenu', S_slash, applySlash);
      attachPaletteDelegation('#atMenu', S_at, applyAtRef);
    })();

    // 点击面板外部（非输入框、非面板）时关闭斜杠 / @ 菜单
    document.addEventListener('click', function (e) {
      var sbox = $('#slashMenu');
      if (sbox && !sbox.hidden && !sbox.contains(e.target) && e.target !== $('#chatInput')) closeSlashMenu();
      var abox = $('#atMenu');
      if (abox && !abox.hidden && !abox.contains(e.target) && e.target !== $('#chatInput')) closeAtMenu();
    });

    // 输入框粘贴图片：剪贴板里 image/* → 上传到 /api/ai/uploads → 加为附件
    // 兜底：若剪贴板无 image 但与 S._lastCopy 缓存的文本一致且在 60s 内，从内存补回图片
    $('#chatInput').addEventListener('paste', function (e) {
      var cd = e.clipboardData;
      if (!cd) return;
      var files = [];
      for (var i = 0; i < cd.items.length; i++) {
        var it = cd.items[i];
        if (it.kind === 'file' && it.type && it.type.indexOf('image/') === 0) {
          var f = it.getAsFile();
          if (f) files.push(f);
        }
      }
      // 兜底：clipboardData 里的图片丢了 → 查 S._lastCopy 内存缓存
      if (!files.length && S._lastCopy && (Date.now() - S._lastCopy.ts) < 60000) {
        var pastedText = cd.getData && cd.getData('text/plain') || '';
        if (pastedText.trim() && pastedText.trim() === S._lastCopy.text.trim()) {
          files = S._lastCopy.blobs.map(function (b) {
            return new File([b.blob], b.name, { type: b.mime });
          });
        }
      }
      if (!files.length) return; // 让浏览器默认处理纯文本粘贴
      e.preventDefault();
      // 把剪贴板里的文本手动插入到 input（替代被 preventDefault 阻止的默认行为）
      var pastedText2 = cd.getData && cd.getData('text/plain') || '';
      if (pastedText2) {
        var input = $('#chatInput');
        if (input) {
          if (document.queryCommandSupported && document.queryCommandSupported('insertText')) {
            document.execCommand('insertText', false, pastedText2);
          } else {
            var start = input.selectionStart || input.value.length;
            var end = input.selectionEnd || input.value.length;
            input.value = input.value.slice(0, start) + pastedText2 + input.value.slice(end);
            input.selectionStart = input.selectionEnd = start + pastedText2.length;
            input.dispatchEvent(new Event('input', { bubbles: true }));
          }
        }
      }
      uploadFiles(files).then(function (items) {
        items.forEach(function (it) {
          S.attachments.push({
            id: it.id, url: it.url, name: it.name, mime: it.mime || '', size: it.size,
            kind: 'image', content: it.content || null
          });
        });
        renderAttachPreview();
        toast('已粘贴 ' + files.length + ' 张图片', 'ok');
      }).catch(function (err) {
        toast('粘贴图片失败：' + (err && err.message || '未知错误'), 'err');
      });
    });

    $('#btnNewSession').addEventListener('click', newSession);
    $('#btnReloadSessions').addEventListener('click', function () { loadSessions(S.sessionId).catch(fail); });

    // 用户记忆 / 客户配置已合并进 worker 编辑弹窗的「记忆」面板（不再作为独立 tab），不再需要独立按钮绑定

    $('#btnReloadFiles').addEventListener('click', function () { loadFiles(S.fileDir).catch(fail); });
    $('#btnSwitchDir').addEventListener('click', function () {
      if (!S.worker) return;
      // 用当前完整路径（worker工作目录 + 当前子目录）作为初始路径
      var base = S.worker.workingDir || '';
      var cur = (S.fileDir && S.fileDir !== '.') ? S.fileDir : '';
      var initial = cur ? base + (base.endsWith('/') || base.endsWith('\\') ? '' : '/') + cur : base;
      DirPicker.open(initial, function (absPath) {
        // 先关闭弹窗（不依赖内部 close 时序）
        DirPicker.close();
        // 提交到服务端：把选中的绝对路径作为 worker 的新工作目录持久化
        var wd = absPath;
        api('PUT', API + '/' + S.worker.id, { workingDir: wd }).then(function (w) {
          S.worker = w;
          S.fileDir = '.';
          $('#filePath').textContent = (w.workingDir || wd);
          toast('已切换工作目录', 'ok');
          return loadFiles('.');
        }).catch(function (e) { fail(e); loadFiles('.').catch(function(){}); });
      });
    });
    $('#btnNewFile').addEventListener('click', function () { newEntry(false); });
    $('#btnNewDir').addEventListener('click', function () { newEntry(true); });
    $('#btnOpenDir').addEventListener('click', function () {
      if (!S.worker) return;
      api('POST', API + '/' + S.worker.id + '/files/open', { path: S.fileDir || '.' })
        .then(function () { toast('已在资源管理器中打开'); }).catch(fail);
    });
    FileModal.bind();
    initTraceModal();
    initReviewerRunModal();
    initTestRunModal();
    initReviewHistoryModal();
    initCapabilityTestModal();
    ChatScroll.init();

    bindModals();
    bindDock();
    $('#btnReloadTodos').addEventListener('click', function () { loadTodos().catch(fail); });
    // 刷新按钮：排队消息已并入 sessionTaskList，统一刷新该列表
    $('#btnReloadPending').addEventListener('click', function () { loadSessionTasks().catch(fail); });
    // 后台任务面板：刷新按钮 + 列表事件委托（输出 / 停止）
    var btnBgRefresh = $('#btnBgTasksRefresh');
    if (btnBgRefresh) btnBgRefresh.addEventListener('click', function () { loadBackgroundTasks().catch(fail); });
    var bgList = $('#bgTaskList');
    if (bgList) bgList.addEventListener('click', function (e) {
      var tgt = e.target.closest ? e.target.closest('button[data-task]') : null;
      if (!tgt) return;
      var tid = tgt.getAttribute('data-task');
      if (tgt.classList.contains('bgt-output')) bgShowOutput(tid);
      else if (tgt.classList.contains('bgt-kill')) bgKillTask(tid);
    });
  }

  // ============================================================ 维护：角色预设
  var rpEditingId = null;
  var mtRows = [];
  var mtEditingId = null;
  var mtPickMode = false;
  var mtPickTarget = 'worker'; // 'worker' | 'global'

  function closeTsMenu() {
    var p = $('#tsMenuPopup'); if (p) p.style.display = 'none';
    var b = $('#tsMenuBtn'); if (b) b.classList.remove('active');
  }

  // ---------------------------------------------------------- 全屏能力自检（function calling / MCP / Skill）
  function openCapabilityTestModal() {
    closeTsMenu();
    $('#capabilityTestModal').classList.add('active');
    // 从 worker 弹窗打开时提示测试以该 worker 的工作目录执行；否则为全局工作区。
    var wm = document.getElementById('modalWorker');
    var wid = wm ? (wm.getAttribute('data-id') || '') : '';
    setText('#ctSub', wid
      ? '点击左侧 工具 / 技能 / MCP 项开始测试；测试以当前 worker 的工作目录执行'
      : '点击左侧 工具 / 技能 / MCP 项，右侧弹出测试窗体（功能描述 + demo 参数 + 测试按钮），点击测试执行实际功能');
    capDynamicOptions = {};
    if (wid) loadCapDynamicOptions(wid);
    loadCapabilityTools();
  }

  function closeCapabilityTestModal() {
    $('#capabilityTestModal').classList.remove('active');
  }

  // 加载能力自检所需的动态下拉数据（如 session_id 下拉列表）。
  function loadCapDynamicOptions(wid) {
    if (!wid) return;
    api('GET', API + '/' + encodeURIComponent(wid) + '/sessions')
      .then(function (data) {
        if (Array.isArray(data)) {
          capDynamicOptions.sessions = data;
          // 若当前已渲染的表单包含 session_id 下拉，刷新之
          if (capCurrentTool) renderSchemaForm(capCurrentTool.parameters, collectFormArgs());
        }
      })
      .catch(function (e) { log('warn', 'cap', 'loadCapDynamicOptions 失败:', e && e.message); });
  }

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

  function newModelRow() {
    mtEditingId = null;
    $('#mtFormTitle').textContent = '新建配置';
    $('#mtFName').value = '';
    // 以全局默认模型配置（后端 GET /api/ai/config/model）为预填模板，避免前端硬编码默认值
    var m = S.model || {};
    fillProviderSelect($('#mtFProvider'), m.provider || 'openai', ['custom']);
    $('#mtFModel').value = m.model || '';
    $('#mtFBaseUrl').value = m.baseUrl || '';
    $('#mtFApiKey').value = '';
    $('#mtFApiKey').placeholder = '输入 API Key';
    $('#mtFTemp').value = m.temperature !== undefined ? m.temperature : 0.7;
    $('#mtFMaxTokens').value = m.maxTokens || 100000;
    // 超时：界面「秒」（后端毫秒），读时 ÷1000；兜底 600s 与 model.timeoutMs 默认一致
    $('#mtFTimeoutMs').value = (m.timeoutMs > 0) ? Math.round(m.timeoutMs / 1000) : 600;
    $('#mtFConnMs').value = (m.connectTimeoutMs > 0) ? Math.round(m.connectTimeoutMs / 1000) : 8;
    $('#mtFRetries').value = m.maxRetries != null ? m.maxRetries : 1;
    $('#mtFRetryCap').value = m.maxRetryAttemptsCap != null ? m.maxRetryAttemptsCap : 5;
    $('#mtFRetryBackoffMs').value = m.retryBackoffMs != null ? m.retryBackoffMs : 3000;
    $('#mtFThinking').checked = !!m.thinking;
    $('#mtFVision').checked = !!m.imageUrlEnabled;
    $('#mtFReasoning').value = m.reasoningEffort || '';
    $('#mtFormErr').textContent = '';
    $('#mtForm').hidden = false;
    $('#mtSave').hidden = false;
    $('#mtFName').focus();
  }

  function editModelRow(r) {
    mtEditingId = r.id;
    $('#mtFormTitle').textContent = '编辑配置 · ' + (r.name || r.id);
    $('#mtFName').value = r.name || '';
    fillProviderSelect($('#mtFProvider'), r.provider || 'openai', ['custom']);
    $('#mtFModel').value = r.model || '';
    $('#mtFBaseUrl').value = r.baseUrl || '';
    $('#mtFApiKey').value = r.apiKey || '';
    $('#mtFApiKey').placeholder = r.apiKeySet ? '（已脱敏，留空保留原值）' : '输入 API Key';
    $('#mtFTemp').value = r.temperature != null ? r.temperature : 0.7;
    $('#mtFMaxTokens').value = r.maxTokens || 100000;
    // 超时：界面「秒」（后端毫秒），读时 ÷1000
    $('#mtFTimeoutMs').value = (r.timeoutMs > 0) ? Math.round(r.timeoutMs / 1000) : 600;
    $('#mtFConnMs').value = (r.connectTimeoutMs > 0) ? Math.round(r.connectTimeoutMs / 1000) : 8;
    $('#mtFRetries').value = r.maxRetries != null ? r.maxRetries : 1;
    $('#mtFRetryCap').value = r.maxRetryAttemptsCap != null ? r.maxRetryAttemptsCap : 5;
    $('#mtFRetryBackoffMs').value = r.retryBackoffMs != null ? r.retryBackoffMs : 3000;
    $('#mtFThinking').checked = !!r.thinking;
    $('#mtFVision').checked = !!r.imageUrlEnabled;
    $('#mtFReasoning').value = r.reasoningEffort || '';
    $('#mtFormErr').textContent = '';
    $('#mtForm').hidden = false;
    $('#mtSave').hidden = false;
    $('#mtFName').focus();
  }

  function saveModelRow() {
    var name = $('#mtFName').value.trim();
    var model = $('#mtFModel').value.trim();
    var baseUrl = $('#mtFBaseUrl').value.trim();
    if (!name) { $('#mtFormErr').textContent = '名称不能为空'; return; }
    if (!model) { $('#mtFormErr').textContent = '模型名不能为空'; return; }
    if (!baseUrl) { $('#mtFormErr').textContent = 'Base URL 不能为空'; return; }
    var body = {
      name: name,
      provider: $('#mtFProvider').value,
      model: model,
      baseUrl: baseUrl,
      temperature: Number($('#mtFTemp').value),
      maxTokens: Number($('#mtFMaxTokens').value),
      // 超时：界面填「秒」，落库统一毫秒（空值不下发，后端按默认处理）
      timeoutMs: secondsToMs($('#mtFTimeoutMs').value) || undefined,
      connectTimeoutMs: secondsToMs($('#mtFConnMs').value) || undefined,
      maxRetries: Number($('#mtFRetries').value),
      maxRetryAttemptsCap: Number($('#mtFRetryCap').value),
      retryBackoffMs: Number($('#mtFRetryBackoffMs').value),
      thinking: $('#mtFThinking').checked,
      imageUrlEnabled: $('#mtFVision').checked,
      reasoningEffort: $('#mtFReasoning').value
    };
    var k = $('#mtFApiKey').value.trim();
    if (k) body.apiKey = k;
    var p = mtEditingId
      ? api('PUT', MODEL_API + '/' + mtEditingId, body)
      : api('POST', MODEL_API, body);
    p.then(function () {
      $('#mtForm').hidden = true;
      $('#mtSave').hidden = true;
      toast(mtEditingId ? '已更新配置' : '已新建配置', 'ok');
      return loadModelTable().then(function () { return loadModel(); });
    }).catch(fail);
  }

  function deleteModelRow(id, name) {
    confirmDialog('删除模型配置「' + (name || id) + '」？').then(function (ok) {
      if (!ok) return;
      api('DELETE', MODEL_API + '/' + id).then(function () {
        toast('已删除', 'ok');
        return loadModelTable().then(function () { return loadModel(); });
      }).catch(fail);
    });
  }

  // ============================================================ 维护：配置（全局默认 / 员工运行参数 共用一套渲染）

  /** 全局默认配置 schema 与值（boot 时拉取，新建 worker 弹窗也复用）。 */
  var CONFIG_SCHEMA = [];
  var CONFIG_VALUES = {};

  function cfgInputId(name) { return 'cfg_' + name; }

  function safeJson(x) {
    try { return typeof x === 'string' ? JSON.parse(x) : (x || {}); } catch (e) { return {}; }
  }

  /**
   * 通用配置字段渲染：按 schema 分组渲染输入控件。
   * opts: { schema, values, base, mode } —— mode='worker' 时与 base 比较，差异项标「已覆盖」并提供「恢复全局」。
   */
  function renderConfigFields(container, opts) {
    var schema = opts.schema || [], values = opts.values || {}, base = opts.base || {}, mode = opts.mode || 'global', filterGroup = opts.filterGroup || null;
    container.innerHTML = '';
    var filtered = filterGroup ? schema.filter(function (f) { return f.group === filterGroup; }) : schema;
    if (!filtered.length) { container.appendChild(el('div', 'maint-form-err', '暂无可配置项')); return; }
    var groups = {};
    filtered.forEach(function (f) { (groups[f.group] = groups[f.group] || []).push(f); });
    Object.keys(groups).forEach(function (g) {
      container.appendChild(el('div', 'cfg-group-title', g));
      groups[g].forEach(function (f) {
        var val = (values[f.name] != null) ? values[f.name] : f.def;
        var fg = el('div', 'form-group');
        // bool 类型由 cfg-check-row 自带 label，不在此处重复添加
        if (f.type !== 'bool') {
          // 给 label 加 for= 关联到 input，消除 DevTools "No label associated with a form field" 警告
          var lab = el('label', null, f.label + (f.unit ? '（' + f.unit + '）' : ''));
          lab.htmlFor = cfgInputId(f.name);
          fg.appendChild(lab);
        }
        var input;
        if (f.type === 'select' || f.type === 'enum') {
          input = el('select', 'worker-select'); input.id = cfgInputId(f.name);
          var modeLabels = { assistant: '助理（直接干）', ask: '问答（只回答）', plan: '计划（先规划）', agent: '智能体模式' };
          (f.options || []).forEach(function (o) {
            var op = document.createElement('option');
            op.value = o;
            op.textContent = (f.type === 'enum' && modeLabels[o]) ? modeLabels[o] : o;
            if (String(val) === o) op.selected = true;
            input.appendChild(op);
          });
        } else if (f.type === 'bool') {
          input = el('input'); input.type = 'checkbox'; input.id = cfgInputId(f.name);
          input.checked = (val === true || val === 'true' || val === 1 || val === '1');
          var checkRow = el('div', 'cfg-check-row');
          checkRow.appendChild(input);
          // 给布尔 label 加 for= 关联到 checkbox，DevTools 友好
          var boolLab = el('label', 'cfg-check-label', f.label);
          boolLab.htmlFor = cfgInputId(f.name);
          checkRow.appendChild(boolLab);
          fg.appendChild(checkRow);
        } else {
          input = el('input'); input.type = 'number'; input.id = cfgInputId(f.name);
          // 浮点字段（如轮询间隔秒，可小数）放开 step，否则 number input 默认 step=1 无法录入 0.2
          input.step = (f.type === 'float') ? 'any' : '1';
          if (f.min != null) input.min = f.min;
          if (f.max != null) input.max = f.max;
          input.value = val;
        }
        if (f.type !== 'bool') fg.appendChild(input);
        // 存储键小字标识（schema 驱动版：worker 弹窗 + 全局配置的运行参数面板共用）
        // 注意：不加 data-cfg-key 标记，避免 openWorkerModal/openGlobalConfigModal 末尾的
        // applyCfgKeyHints(formRoot, ...) 把这些节点误清（它只清 [data-cfg-key]）。
        var keyHint = el('div', 'cfg-key');
        keyHint.textContent = (mode === 'worker')
          ? ('key: workers.config["' + f.name + '"]')
          : ('key: ' + f.name + ' (config.properties)');
        keyHint.title = '双击复制完整 key';
        keyHint.addEventListener('dblclick', function () {
          try { navigator.clipboard.writeText(keyHint.textContent || ''); } catch (_) {}
        });
        fg.appendChild(keyHint);
        container.appendChild(fg);
      });
    });
  }

  /** 两个配置值是否相等（按类型归一化比较）。 */
  function valsEqual(a, b, type) {
    if (type === 'bool') return !!a === !!b;
    return String(a) === String(b);
  }

  /** 从容器收集字段值。
   * mode='worker'：仅返回与全局默认（base）不同的覆盖项，未改的键不写入 —— 使 worker.config 最小、
   * 「已覆盖」标注有意义，且契合「新增 worker 用全局配置初始化、只记录真正个性化的差异」的语义。
   * mode='global'：整体返回（全局配置本就是全量）。 */
  function collectConfigFields(container, opts) {
    var schema = opts.schema || [], base = opts.base || {}, mode = opts.mode || 'global';
    var out = {};
    schema.forEach(function (f) {
      var inp = document.getElementById(cfgInputId(f.name));
      if (!inp) return;
      var val;
      if (f.type === 'select' || f.type === 'enum') val = inp.value;
      else if (f.type === 'bool') val = inp.checked;
      else val = Number(inp.value);
      if (mode === 'worker') {
        var b = (base[f.name] === undefined || base[f.name] === null) ? f.def : base[f.name];
        if (valsEqual(val, b, f.type)) return;
      }
      out[f.name] = val;
    });
    return out;
  }

  function openGlobalConfigModal() {
    closeTsMenu();
    Promise.all([loadGlobalConfig(), loadModel()]).then(function (res) {
      var d = res[0];
      var ro = $('#biReadonly');
      if (ro) {
        ro.innerHTML = '';
        [
          ['服务地址', (d.values.host || '') + ':' + (d.values.port != null ? d.values.port : '')],
          ['数据目录', d.values.rootDir || ''],
          ['数据库', d.values.dbPath || ''],
          ['工作区', d.values.workspace || ''],
          ['MCP 目录', d.values.mcpDir || ''],
          ['技能目录', d.values.skillsDir || ''],
          ['版本', d.values.version || '']
        ].forEach(function (kv) {
          ro.appendChild(el('div', 'info-key', kv[0]));
          ro.appendChild(el('div', 'info-val', kv[1]));
        });
      }
      renderConfigFields($('#cfgFieldsSchedule'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '调度与连接' });
      renderConfigFields($('#cfgFieldsChatmode'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '对话模式' });
      renderConfigFields($('#cfgFieldsContext'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '上下文与工具' });
      renderConfigFields($('#cfgFieldsGuard'), { schema: d.schema, values: d.values, mode: 'global', filterGroup: '护栏与安全' });
      // 回填全局 worker 默认配置（记忆 + 能力开关）
      var wd = normalizeWorkerDefaults(d.values && d.values.workerDefaults);
      $('#gUserMemory').value = wd.userMemory || '';
      $('#gClientConfig').value = wd.clientConfig || '';
      $('#gNonEmployeeInfo').value = wd.nonEmployeeInfo || '';
      $('#gToolsEnabled').checked = wd.tools.enabled !== false;
      $('#gSkillsEnabled').checked = wd.skills.enabled !== false;
      $('#gMcpEnabled').checked = wd.mcp.enabled !== false;
      // 初始化全局能力编辑态，用于渲染列表和收集禁用项
      S_globalCapEdit = {
        tools: capDefault(wd.tools),
        skills: capDefault(wd.skills),
        mcp: capDefault(wd.mcp)
      };
      // 渲染全局默认工具/技能/MCP 列表（与 worker 弹窗共用同一份目录数据）
      ensureCapCatalogs().then(function () {
        renderCapList('gToolsList', 'tools', S.catTools || [], S_globalCapEdit.tools);
        renderCapList('gSkillsList', 'skills', S.catSkills || [], S_globalCapEdit.skills);
        renderCapList('gMcpList', 'mcp', S.catMcp || [], S_globalCapEdit.mcp);
      }).catch(function () {
        renderCapList('gToolsList', 'tools', [], S_globalCapEdit.tools);
        renderCapList('gSkillsList', 'skills', [], S_globalCapEdit.skills);
        renderCapList('gMcpList', 'mcp', [], S_globalCapEdit.mcp);
      });
      // 回填全局模型配置
      (function () {
        var m = S.model || {};
        fillProviderSelect($('#gProvider'), m.provider || '');
        $('#gModel').value = m.model || '';
        $('#gBaseUrl').value = m.baseUrl || '';
        $('#gApiKey').value = '';
        $('#gApiKey').placeholder = m.apiKeySet ? ('已配置（留空不修改）') : '未配置';
        $('#gTemp').value = m.temperature !== undefined ? m.temperature : 0.7;
        $('#gMaxTokens').value = m.maxTokens || 100000;
        $('#gThinking').checked = !!m.thinking;
        $('#gVision').checked = !!m.imageUrlEnabled;
        $('#gReasoning').value = m.reasoningEffort || '';
        $('#gGlobalStream').checked = getGlobalStreamPref();
        // 预设下拉无「当前默认」概念：默认选中第一个选项（用户点「选择」才拷贝字段）
        var sel = $('#gPreset');
        if (sel) {
          sel.value = sel.options.length ? sel.options[0].value : '';
        }
      })();
      // 全局能力主开关联动：取消勾选时列表变灰 + 禁用子项
      [
        { cb: 'gToolsEnabled', list: 'gToolsList', key: 'tools' },
        { cb: 'gSkillsEnabled', list: 'gSkillsList', key: 'skills' },
        { cb: 'gMcpEnabled', list: 'gMcpList', key: 'mcp' }
      ].forEach(function (pair) {
        var el = $('#' + pair.cb);
        if (!el) return;
        // 移除旧监听（防重复绑定）
        var newEl = el.cloneNode(true);
        el.parentNode.replaceChild(newEl, el);
        newEl.addEventListener('change', function () {
          if (S_globalCapEdit) S_globalCapEdit[pair.key].enabled = this.checked;
          var list = $('#' + pair.list);
          if (list) {
            list.classList.toggle('cap-off', !this.checked);
            list.querySelectorAll('input[type=checkbox]').forEach(function (cb) { cb.disabled = !this.checked; }.bind(this));
          }
        });
      });
      $('#biFormErr').textContent = '';
      // 注入存储键小字（全局默认模型对应 model_defaults 表 row id='global'）
      applyCfgKeyHints(document.getElementById('biConfigMain'), CFG_KEY_HINTS_GLOBAL_MODEL);
      show('#modalBasicInfo');
    }).catch(fail);
  }

  function loadGlobalConfig() {
    return api('GET', '/api/ai/config').then(function (d) {
      S.config = d;                 // { values, schema }
      CONFIG_SCHEMA = d.schema || [];
      CONFIG_VALUES = d.values || {};
      S.info = d.values || {};      // 兼容新建 worker 弹窗取 defaultMode
      S.workerDefaults = normalizeWorkerDefaults(d.values && d.values.workerDefaults);
      return d;
    });
  }

  /** 规范化全局 worker 默认配置：补齐缺失键，保证结构稳定。 */
  function normalizeWorkerDefaults(o) {
    o = (o && typeof o === 'object') ? o : {};
    var out = {
      userMemory: o.userMemory || '',
      clientConfig: o.clientConfig || '',
      nonEmployeeInfo: o.nonEmployeeInfo || '',
      tools: capDefault(o.tools),
      skills: capDefault(o.skills),
      mcp: capDefault(o.mcp)
    };
    return out;
  }
  function capDefault(c) {
    c = (c && typeof c === 'object') ? c : {};
    var selected = Array.isArray(c.selected) ? c.selected : null;
    var disabled = Array.isArray(c.disabled) ? c.disabled : [];
    return { enabled: c.enabled !== false, selected: selected, disabled: disabled.slice() };
  }

  function saveGlobalConfig() {
    var bodyS = collectConfigFields($('#cfgFieldsSchedule'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyC = collectConfigFields($('#cfgFieldsChatmode'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyX = collectConfigFields($('#cfgFieldsContext'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var bodyG = collectConfigFields($('#cfgFieldsGuard'), { schema: CONFIG_SCHEMA, mode: 'global' });
    var body = Object.assign({}, bodyS, bodyC, bodyX, bodyG);
    // 全局 worker 默认配置（记忆 + 能力开关）
    var gCap = S_globalCapEdit || { tools: capDefault(), skills: capDefault(), mcp: capDefault() };
    body.workerDefaults = {
      userMemory: $('#gUserMemory').value,
      clientConfig: $('#gClientConfig').value,
      nonEmployeeInfo: $('#gNonEmployeeInfo').value,
      tools: capToSelectedCfg(gCap.tools, S.catTools),
      skills: capToSelectedCfg(gCap.skills, S.catSkills),
      mcp: capToSelectedCfg(gCap.mcp, S.catMcp)
    };
    api('PUT', '/api/ai/config', body).then(function () {
      // 同时保存全局模型配置
      var modelBody = {
        provider: $('#gProvider').value.trim(),
        model: $('#gModel').value.trim(),
        baseUrl: $('#gBaseUrl').value.trim(),
        temperature: Number($('#gTemp').value),
        maxTokens: Number($('#gMaxTokens').value),
        thinking: $('#gThinking').checked,
        imageUrlEnabled: $('#gVision').checked,
        reasoningEffort: $('#gReasoning').value
      };
      var gKey = $('#gApiKey').value.trim();
      if (gKey) modelBody.apiKey = gKey;
      localStorage.setItem(LS_GLOBAL_STREAM, $('#gGlobalStream').checked ? '1' : '0');
      return api('PUT', '/api/ai/config/model', modelBody);
    }).then(function () {
      toast('全局默认配置已保存（运行参数 + 模型即时生效）', 'ok');
      $('#modalBasicInfo').setAttribute('hidden', '');
      return Promise.all([loadGlobalConfig(), loadModel()]);
    }).catch(fail);
  }

  /** 新建/编辑 worker 弹窗里的「运行参数」面板：全局默认基座 + 该 worker 局部覆盖。 */
  function renderWorkerConfig(w) {
    var ov = (w && w.config) ? (typeof w.config === 'string' ? safeJson(w.config) : w.config) : {};
    var merged = Object.assign({}, CONFIG_VALUES, ov);
    // modalWorker 运行参数：3 个子分类（无基本信息 tab）
    renderConfigFields($('#workerCfgFieldsSchedule'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '调度与连接' });
    renderConfigFields($('#workerCfgFieldsChatmode'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '对话模式' });
    renderConfigFields($('#workerCfgFieldsContext'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '上下文与工具' });
    renderConfigFields($('#workerCfgFieldsGuard'), { schema: CONFIG_SCHEMA, values: merged, base: CONFIG_VALUES, mode: 'worker', filterGroup: '护栏与安全' });
  }

  /** 一键继承全局：把本 worker 的全部运行参数输入框回落到全局默认值，能力覆盖回落全局默认。
   * 仅影响前端编辑态，保存后 worker.config 才会真正只携带差异项（collectConfigFields 仅回写差异）。 */
  function resetWorkerToGlobal() {
    ['workerCfgFieldsSchedule', 'workerCfgFieldsChatmode', 'workerCfgFieldsContext', 'workerCfgFieldsGuard'].forEach(function (id) {
      CONFIG_SCHEMA.forEach(function (f) {
        var inp = document.getElementById(cfgInputId(f.name));
        if (!inp) return;
        var gv = (CONFIG_VALUES[f.name] !== undefined && CONFIG_VALUES[f.name] !== null) ? CONFIG_VALUES[f.name] : f.def;
        if (f.type === 'bool') inp.checked = !!gv;
        else inp.value = gv;
      });
    });
    // 能力：回落全局默认（全部启用、无停用项）。
    var wd = normalizeWorkerDefaults(S.workerDefaults);
    S_capEdit = { tools: capDefault(wd.tools), skills: capDefault(wd.skills), mcp: capDefault(wd.mcp) };
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.checked = S_capEdit[key].enabled;
    });
    renderCapLists();
  }

  // ============================================================ 能力面板（工具 / 技能 / MCP）
  // 每个能力一组「主开关 + 逐项开关」：默认开启，可手动关闭/停用。
  // 编辑态暂存于 S_capEdit，保存时写入 worker.config 的 tools / skills / mcp 字段。
  var S_capEdit = null;
  // 全局默认配置的能力编辑态（与 S_capEdit 独立，用于 modalBasicInfo 的 defaults 面板）
  var S_globalCapEdit = null;

  // 新建 worker 时的默认工具勾选集（function calling 白名单）：
  // 与系统内置管理 worker 的默认工具一致（用户指定）：视频7 + 管理2 + 命令行4 + nuphus2。
  // 新建时默认只勾选这些、不全部勾选；其余工具由用户按需手动勾选。
  // 与后端 create_worker 工具（misc_tools.go defaultToolSelection）保持一致。
  var DEFAULT_TOOL_SELECTION = [
    // 视频（7）
    'video_compress', 'video_extract_audio', 'video_extract_frames', 'video_info',
    'video_to_gif', 'video_cut', 'audio_convert',
    // 管理（2）
    'create_role_preset', 'create_worker',
    // 命令行（4）
    'run_terminal_cmd', 'get_task_output', 'kill_task', 'list_tasks',
    // nuphus（2）
    'image_ocr', 'semantic_search'
  ];

  /** 拉取三类能力的服务端全量清单（一次拉取，多次复用）。 */
  function loadCapabilityCatalogs() {
    return Promise.all([
      api('GET', '/api/tools').then(function (d) {
        // 全局 ToolRegistry 包含 skill/mcp 桥接工具；工具面板只展示真正的 function calling 工具，
        // 排除 skill / mcp 分组（它们各自有独立的「技能」「MCP」面板）。
        var EXCLUDE_GROUPS = { skill: 1, mcp: 1 };
        S.catTools = ((d && d.tools) || []).filter(function (t) { return !EXCLUDE_GROUPS[t.group]; }).map(function (t) {
          return {
            name: t.name,
            label: t.name,
            desc: t.description || '',
            group: t.group || '',
            ro: !!t.readOnly
          };
        });
      }).catch(function () { S.catTools = []; }),
      api('GET', '/api/skills').then(function (d) {
        S.catSkills = ((d && d.skills) || []).map(function (s) {
          return {
            name: s.name,
            label: s.displayName || s.name,
            desc: s.description || (s.scope ? ('作用域：' + s.scope) : ''),
            group: 'skill',
            ro: false
          };
        });
      }).catch(function () { S.catSkills = []; }),
      api('GET', '/api/mcp/servers').then(function (d) {
        var servers = (d && d.servers) || [];
        S.catMcp = servers.map(function (s) {
          var tip = s.connected ? (s.toolCount + ' 个工具') : (s.enabled === false ? '已禁用' : '未连接');
          return {
            name: s.id,
            label: s.id,
            desc: (s.kind || 'mcp') + ' · ' + tip,
            group: 'mcp',
            ro: false
          };
        });
      }).catch(function () { S.catMcp = []; })
    ]).then(function () { S._capLoaded = true; });
  }

  /** 确保清单已加载（幂等）。 */
  function ensureCapCatalogs() {
    if (S._capLoaded) return Promise.resolve();
    return loadCapabilityCatalogs();
  }

  /** 从 worker.config 解析某能力的开关状态（worker 未配置时回落全局默认）。 */
  function capFromCfg(cfg, key, global) {
    var s = (cfg && cfg[key]) ? cfg[key] : (global || {});
    // 白名单 selected（显式勾选的工具名）；存在即生效，空数组表示「未选中任何项」。
    // 旧黑名单 disabled（未勾选的工具名映射）仍兼容：无 selected 时按 disabled 反推勾选态。
    var selected = Array.isArray(s.selected) ? s.selected : null;
    var disabled = {};
    (Array.isArray(s.disabled) ? s.disabled : []).forEach(function (n) { disabled[n] = true; });
    return { enabled: s.enabled !== false, selected: selected, disabled: disabled };
  }

  /** 打开弹窗时初始化编辑态：回填主开关 + 渲染列表。worker 未配置能力时以全局默认为基座。 */
  function initCapEdit(w) {
    var ov = (w && w.config) ? (typeof w.config === 'string' ? safeJson(w.config) : w.config) : {};
    var wd = S.workerDefaults || normalizeWorkerDefaults();
    S_capEdit = {
      tools: capFromCfg(ov, 'tools', wd.tools),
      skills: capFromCfg(ov, 'skills', wd.skills),
      mcp: capFromCfg(ov, 'mcp', wd.mcp)
    };
    // 新建 worker 且工具能力未显式限定（无 selected 白名单）时，
    // 默认只勾选核心工具集、不全部勾选；编辑已有 worker
    // 或全局默认已配置 selected 时保持原样。
    if (!w && S_capEdit.tools.enabled && !Array.isArray(S_capEdit.tools.selected)) {
      S_capEdit.tools.selected = DEFAULT_TOOL_SELECTION.slice();
    }
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = $('#cap_' + key + '_enabled');
      if (cb) cb.checked = S_capEdit[key].enabled;
    });
    ensureCapCatalogs().then(renderCapLists).catch(function () { renderCapLists(); });
  }

  /** 渲染三个能力的列表。 */
  function renderCapLists() {
    renderCapList('toolsList', 'tools', S.catTools || [], S_capEdit.tools);
    renderCapList('skillsList', 'skills', S.catSkills || [], S_capEdit.skills);
    renderCapList('mcpList', 'mcp', S.catMcp || [], S_capEdit.mcp);
  }

  // 分组标签中文映射（按 group 字段值映射成截图里的可读名称）
  var GROUP_LABELS = { core: '核心', file: '文件', search: '搜索', shell: '命令行', plan: '计划', worker: '管理', browser: 'browser', studio: 'studio', skill: '技能', mcp: 'MCP', media_video: '视频', media_image: '图片', media_doc: '文档', nuphus_browser: '浏览器', nuphus_desktop: '桌面' };

  /** 构造一条 cap-item 行（label + checkbox + 名称 + group badge + 只读 + 描述）。 */
  function buildCapItem(it, state, key) {
    var row = el('label', 'cap-item');
    var cb = document.createElement('input');
    cb.type = 'checkbox';
    // 白名单语义：勾选态 = 主开关开 且（selected 存在则「在 selected 中」/ 否则「不在 disabled 映射中」）。
    var checked = state.enabled && (Array.isArray(state.selected)
      ? state.selected.indexOf(it.name) !== -1
      : !state.disabled[it.name]);
    cb.checked = checked;
    cb.disabled = !state.enabled;
    cb.setAttribute('data-name', it.name);
    cb.addEventListener('change', function () {
      if (Array.isArray(state.selected)) {
        // 白名单：勾选=加入 selected；取消=从 selected 移除。
        if (this.checked) {
          if (state.selected.indexOf(it.name) === -1) state.selected.push(it.name);
        } else {
          state.selected = state.selected.filter(function (n) { return n !== it.name; });
        }
      } else {
        // 兼容旧黑名单：勾选=移出 disabled；取消=加入 disabled。
        if (this.checked) delete state.disabled[it.name];
        else state.disabled[it.name] = true;
      }
    });
    row.appendChild(cb);
    var txt = el('div', 'cap-item-txt');
    var html = '';
    html += '<div class="cap-item-head">';
    html += '<span class="cap-item-name">' + escHtml(it.label || it.name) + '</span>';
    if (it.group) {
      var gLabel = GROUP_LABELS[it.group] || it.group;
      html += '<span class="cap-badge cap-badge-' + escHtml(it.group) + '">' + escHtml(gLabel) + '</span>';
    }
    if (it.ro) html += '<span class="cap-badge cap-badge-ro">只读</span>';
    html += '</div>';
    if (it.desc) html += '<span class="cap-item-desc">' + escHtml(it.desc) + '</span>';
    txt.innerHTML = html;
    row.appendChild(txt);
    return row;
  }

  function renderCapList(containerId, key, items, state) {
    var c = $('#' + containerId);
    if (!c) return;
    // 「可用工具」面板走按 group 折叠模式（数据驱动的 dataset.toolsList）
    if (key === 'tools' && c.dataset && c.dataset.toolsList === '1') {
      renderToolsGrouped(containerId, items, state);
      return;
    }
    c.classList.toggle('cap-off', !state.enabled);
    c.innerHTML = '';
    if (!items.length) {
      c.innerHTML = '<div class="cap-empty">暂无可选项（服务未提供清单）</div>';
      return;
    }
    items.forEach(function (it) { c.appendChild(buildCapItem(it, state, key)); });
  }

  /** 同步"全部展开/收缩"按钮文案：当且仅当所有分组都已展开时显示"全部收缩"，否则"全部展开"。 */
  function syncExpandAllBtn(c) {
    if (!c) return;
    var bar = c.previousElementSibling;
    var btn = bar && bar.querySelector ? bar.querySelector('.cap-tools-expand-all') : null;
    if (!btn) return;
    var bodies = c.querySelectorAll('.cap-group-body');
    var collapsedCount = c.querySelectorAll('.cap-group-body-collapsed').length;
    var allExpanded = bodies.length > 0 && collapsedCount === 0;
    btn.textContent = allExpanded ? '全部收缩' : '全部展开';
  }

  /** 渲染"工具"面板：按 group 折叠 + 顶部搜索 + 全部展开按钮。
   *  折叠态由 c._expandedGroups（group 名集合）记忆，跨搜索重渲染保留，避免"一打字就折叠"的错乱。 */
  function renderToolsGrouped(containerId, items, state) {
    var c = $('#' + containerId);
    if (!c) return;
    if (!c._expandedGroups) c._expandedGroups = new Set();
    c.classList.toggle('cap-off', !state.enabled);
    c.innerHTML = '';

    // 把数据驱动的 dataset 写到容器自身（位置独立于 list 内部，避免搜索框被擦）
    // 阅读 search 值：从兄弟 bar 元素读（同一 modal 内）
    var bar = c.previousElementSibling;
    var searchInput = bar && bar.classList.contains('cap-tools-bar') ? bar.querySelector('.cap-tools-search') : null;
    var q = searchInput ? (searchInput.value || '').trim().toLowerCase() : '';

    // 过滤 & 分组
    var filtered = items.filter(function (it) {
      if (!q) return true;
      var gLabel = GROUP_LABELS[it.group] || (it.group || '');
      var blob = ((it.label || it.name) + ' ' + (it.name || '') + ' ' + (it.desc || '') + ' ' + gLabel).toLowerCase();
      return blob.indexOf(q) !== -1;
    });
    if (!filtered.length) {
      c.innerHTML = '<div class="cap-empty">没有匹配的工具</div>';
      syncExpandAllBtn(c);
      return;
    }

    // 按 group 顺序聚合（保持 first-seen 顺序）
    var groups = {};
    var order = [];
    filtered.forEach(function (it) {
      var g = it.group || 'misc';
      if (!groups[g]) { groups[g] = []; order.push(g); }
      groups[g].push(it);
    });

    order.forEach(function (g) {
      var gItems = groups[g];
      var isChecked = function (it) {
        return state.enabled && (Array.isArray(state.selected)
          ? state.selected.indexOf(it.name) !== -1
          : !state.disabled[it.name]);
      };
      var enabledCount = gItems.filter(isChecked).length;
      var groupRow = el('div', 'cap-group');
      groupRow.setAttribute('data-g', g);
      var header = el('div', 'cap-group-head');
      if (!state.enabled) header.classList.add('cap-group-off');
      var expanded = c._expandedGroups.has(g);
      var arrow = el('span', 'cap-group-arrow');
      arrow.innerHTML = CARET_SVG;
      arrow.style.transform = expanded ? 'rotate(90deg)' : '';
      header.appendChild(arrow);
      var gLabel = GROUP_LABELS[g] || g;
      header.appendChild(el('span', 'cap-group-name', gLabel));
      header.appendChild(el('span', 'cap-group-count', String(gItems.length)));
      header.appendChild(el('span', 'cap-group-on', '✓' + enabledCount));
      groupRow.appendChild(header);
      var body = el('div', 'cap-group-body' + (expanded ? '' : ' cap-group-body-collapsed'));
      gItems.forEach(function (it) { body.appendChild(buildCapItem(it, state, 'tools')); });
      header.addEventListener('click', function () {
        var collapsed = body.classList.contains('cap-group-body-collapsed');
        if (collapsed) { body.classList.remove('cap-group-body-collapsed'); c._expandedGroups.add(g); arrow.style.transform = 'rotate(90deg)'; }
        else { body.classList.add('cap-group-body-collapsed'); c._expandedGroups.delete(g); arrow.style.transform = ''; }
        syncExpandAllBtn(c);
      });
      groupRow.appendChild(body);
      c.appendChild(groupRow);
    });

    syncExpandAllBtn(c);
    // 绑定 bar（搜索框 + 全部展开/折叠按钮）。bind 一次即可（重复调用可重绑，避免内存泄漏）。
    bindToolsBar(c, bar);
  }

  /** 绑定"可用工具"bar（搜索框 + 全部展开）。bar 是 list 容器的紧邻前一兄弟元素。 */
  function bindToolsBar(c, bar) {
    if (!bar || !bar.classList.contains('cap-tools-bar') || bar.__bind) return;
    bar.__bind = true;
    var searchInput = bar.querySelector('.cap-tools-search');
    var expandAllBtn = bar.querySelector('.cap-tools-expand-all');
    // 搜索框：input 即时过滤（debounce 在浏览器 16ms 内足够，避免 focus 抖动）
    if (searchInput) {
      searchInput.addEventListener('input', function () {
        // 取当前 state 并重渲染列表（bar 自身不变，保焦点）
        var st = _resolveStateForToolsList(c);
        if (!st) return;
        renderToolsGrouped(c.id, S.catTools || [], st);
        // restore focus + caret
        var ni = bar.querySelector('.cap-tools-search');
        if (ni) { ni.focus(); var v = ni.value; ni.setSelectionRange(v.length, v.length); }
      });
    }
    if (expandAllBtn) {
      expandAllBtn.addEventListener('click', function () {
        var bodies = c.querySelectorAll('.cap-group-body');
        var anyCollapsed = bodies.length > 0 && c.querySelectorAll('.cap-group-body-collapsed').length > 0;
        // 语义：还有折叠的 → 展开全部；已全部展开 → 收缩全部。按钮文字随动作切换，绝不反转。
        var expand = anyCollapsed;
        expandAllBtn.textContent = expand ? '全部收缩' : '全部展开';
        c.querySelectorAll('.cap-group-body').forEach(function (b) {
          if (expand) b.classList.remove('cap-group-body-collapsed');
          else b.classList.add('cap-group-body-collapsed');
        });
        c.querySelectorAll('.cap-group-arrow').forEach(function (a) {
          a.style.transform = expand ? 'rotate(90deg)' : '';
        });
        // 同步容器记忆集合
        if (c._expandedGroups) {
          c._expandedGroups = new Set();
          if (expand) c.querySelectorAll('.cap-group').forEach(function (grp) { c._expandedGroups.add(grp.getAttribute('data-g')); });
        }
      });
    }
  }

  /** 从容器反推当前编辑态（3 处 panels 共用渲染函数）。 */
  function _resolveStateForToolsList(c) {
    if (!c) return null;
    var id = c.id || '';
    if (id === 'toolsList' && S_capEdit) return S_capEdit.tools;
    if (id === 'gToolsList' && S_globalCapEdit) return S_globalCapEdit.tools;
    if (id === 'rvmToolsList' && _rvCapEdit) return _rvCapEdit.tools;
    if (id === 'rvToolsList' && _rvCapEdit) return _rvCapEdit.tools;
    return null;
  }

  /** 主开关变化：更新编辑态并刷新列表（保留逐项禁用集合）。 */
  function setCapMaster(key, on) {
    if (!S_capEdit) return;
    S_capEdit[key].enabled = on;
    var catalog = (key === 'tools') ? (S.catTools || []) : (key === 'skills') ? (S.catSkills || []) : (S.catMcp || []);
    renderCapList(key + 'List', key, catalog, S_capEdit[key]);
  }

  /** 把编辑态序列化为保存用的结构。 */
  // 把编辑态转换为可下发的白名单能力配置 { enabled, selected:[勾选的工具名] }。
  // selected 为「仅这些工具被注册」的显式清单——运行期只按 selected 构建注册数据。
  //   - state.selected 存在（白名单路径）：直接采用。
  //   - state.selected 为 null（旧黑名单路径）：由「全部 - disabled 映射」反推勾选项。
  function capToSelectedCfg(state, items) {
    var sel = [];
    if (state && state.enabled) {
      if (Array.isArray(state.selected)) {
        sel = state.selected.slice();
      } else {
        (items || []).forEach(function (it) { if (!state.disabled[it.name]) sel.push(it.name); });
      }
    }
    return { enabled: !!(state && state.enabled), selected: sel };
  }

  /** 比较两个能力开关状态是否一致（enabled + selected 集合；兼容旧 disabled 映射）。 */

  /** 记忆文本覆盖判断：与全局默认一致则回落（返回空串继承全局），否则返回当前值。 */
  function overrideText(v, global) {
    var g = (global == null ? '' : String(global)).trim();
    var cur = (v == null ? '' : String(v)).trim();
    return cur === g ? '' : (v == null ? '' : String(v));
  }

  function boot(isReload) {
    ensureStatusStream(); // 全页生命周期的全局状态流：worker 圆点 + chatStatus 唯一真相源
    var tasks = [
      loadModel().catch(function (e) { toast('模型配置读取失败：' + e.message, 'err'); }),
      loadGlobalConfig().catch(function (e) { toast('全局配置读取失败：' + e.message, 'err'); }),
      loadRolePresets().catch(function () { /* 非关键 */ }),
      loadCapabilityCatalogs().catch(function () { /* 非关键 */ }),
      loadWorkers().catch(fail)
    ];
    return Promise.all(tasks).then(function () {
      setConn('online');
      if (isReload) toast('已刷新', 'ok');
    }).catch(function () { setConn('offline'); });
  }

  // 左侧工具栏宽度拖拽调整
  function bindLeftResizer() {
    var layout = document.querySelector('.layout');
    var resizer = $('#leftResizer');
    if (!layout || !resizer) return;
    var RAIL = 42;          // 左缘图标导航列宽
    var MIN = 160, MAX = 480;
    var dragging = false;

    // 恢复上次保存的宽度
    try {
      var saved = parseInt(localStorage.getItem('mowen_left_w'), 10);
      if (saved >= MIN && saved <= MAX) layout.style.setProperty('--left-w', saved + 'px');
    } catch (e) {}

    resizer.addEventListener('mousedown', function (e) {
      e.preventDefault();
      dragging = true;
      resizer.classList.add('dragging');
      document.body.style.cursor = 'col-resize';
      document.body.style.userSelect = 'none';
    });
    document.addEventListener('mousemove', function (e) {
      if (!dragging) return;
      var rect = layout.getBoundingClientRect();
      var x = e.clientX - rect.left - RAIL;
      if (x < MIN) x = MIN;
      if (x > MAX) x = MAX;
      layout.style.setProperty('--left-w', x + 'px');
    });
    document.addEventListener('mouseup', function () {
      if (!dragging) return;
      dragging = false;
      resizer.classList.remove('dragging');
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      try { localStorage.setItem('mowen_left_w', layout.style.getPropertyValue('--left-w')); } catch (e) {}
    });
  }

  function bindRightResizer() {
    var main = document.querySelector('.chat-main');
    var resizer = $('#rightResizer');
    var dock = $('#colRight');
    if (!main || !resizer || !dock) return;
    var MIN = 220, MAX = 560;
    var dragging = false;

    // 恢复上次保存的宽度（首屏前已由 head 内联脚本预置，这里仅兜底）
    try {
      var saved = parseInt(localStorage.getItem('mowen_right_w'), 10);
      if (saved >= MIN && saved <= MAX) document.documentElement.style.setProperty('--right-w', saved + 'px');
    } catch (e) {}

    resizer.addEventListener('mousedown', function (e) {
      e.preventDefault();
      dragging = true;
      resizer.classList.add('dragging');
      document.body.style.cursor = 'col-resize';
      document.body.style.userSelect = 'none';
    });
    document.addEventListener('mousemove', function (e) {
      if (!dragging) return;
      var rect = main.getBoundingClientRect();
      // 鼠标到 chat-main 右缘的距离即 dock 目标宽度（右移鼠标 → dock 变窄）
      var w = rect.right - e.clientX;
      if (w < MIN) w = MIN;
      if (w > MAX) w = MAX;
      document.documentElement.style.setProperty('--right-w', w + 'px');
    });
    document.addEventListener('mouseup', function () {
      if (!dragging) return;
      dragging = false;
      resizer.classList.remove('dragging');
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      try {
        var cur = parseInt(getComputedStyle(dock).width, 10);
        localStorage.setItem('mowen_right_w', cur);
      } catch (e) {}
    });
  }

  // ============================================================ 评审员委员会（无工作室化）
  // 评审委员会直接挂在员工上：评审员即一切，不再有「工作室」概念（需求第十一节）。
  // 所有请求走 /api/ai/workers/:workerId/... 端点。
  var API_WORKER = '/api/ai/workers';
  var _committeeWorkerId = null;     // 当前选中员工 id（用于拼接 /api/ai/workers/:workerId 端点）

  // ---------------------------------------------------------- 委员会面板
  // 无工作室化：委员会面板随「当前选中员工」常驻显示，没有独立的工作室视图。
  // 端点统一为 /api/ai/workers/:workerId/committee。
  function loadCommittee() {
    var viewEl = $('#committeeView');
    var wid = S.worker && S.worker.id;
    if (!wid) {
      if (viewEl) viewEl.innerHTML = '<div class="empty small">请先在左侧选择一个员工</div>';
      return Promise.resolve();
    }
    _committeeWorkerId = wid;
    var url = API_WORKER + '/' + encodeURIComponent(wid) + '/committee';
    return api('GET', url).then(function (view) {
      renderCommittee(view || {});
      return view;
    }).catch(function (e) {
      // 接口失败仍保持面板可见（显示空态引导），不阻断用户操作。
      renderCommittee({ studio: { executorWorkerId: wid, reviewerCount: 0 } });
      throw e;
    });
  }

  function cmVerdictClass(v) {
    if (v === 'pass') return 'assistant';
    if (v === 'fail' || v === 'revise_request') return 'tool';
    if (v === 'error') return 'tool'; // 模型/基础设施调用失败：红，区别于真实「不通过」
    return '';
  }
  function cmVerdictLabel(v) {
    if (v === 'pass') return '通过';
    if (v === 'fail') return '不通过';
    if (v === 'revise_request') return '修订';
    if (v === 'error') return '调用失败';
    return '待定';
  }

  // 委员会面板：与 dock 中其他面板（会话/文件/AI自主规划列表/任务列表）共用同一套组件词汇。
  // 折叠外壳由 index.html 提供；此处只渲染内部 list / 工具条，默认直接展开委员列表。
  function renderCommittee(view) {
    var el = $('#committeeView');
    if (!el) return;
    var wid = S.worker && S.worker.id;
    var html = '';
    html += '<div class="members-toolbar">';
    html += '<button class="btn tiny" id="btnReviewerAdd">+ 添加评审员</button>';
    var autoBtnCls = 'btn tiny ghost' + (cmAutoGenerating ? ' btn-loading' : '');
    var autoBtnText = cmAutoGenerating ? '生成中…' : '🤖 自动生成';
    var autoBtnDisabled = cmAutoGenerating ? ' disabled' : '';
    html += '<button class="' + autoBtnCls + '" id="btnReviewerAuto" title="按当前员工人设让下游 LLM 推荐 3 个互补评审员"' + autoBtnDisabled + '>' + autoBtnText + '</button>';
    html += '<button class="btn tiny danger ghost" id="btnReviewerClear" title="清空本员工全部评审员（评审员本体删除，历史评审记录保留）">清空</button>';
    html += '<button class="btn tiny ghost" id="btnReviewerRefresh" title="手动刷新委员列表">刷新</button>';
    html += '<button class="btn tiny ghost" id="btnReviewHistory" title="弹出全屏历史评审记录（时间线）">📜 历史评审记录</button>';
    html += '</div>';
    html += '<div id="rvList" class="members"></div>';

    // 渲染前：保存列表滚动位置，避免手动刷新重写 DOM 后跳回顶部
    var rvListBefore = $('#rvList');
    _rvScrollTops['rvList'] = rvListBefore ? rvListBefore.scrollTop : 0;
    el.innerHTML = html;

    // 工具条：添加（弹窗）/ 自动生成 / 清空 / 手动刷新
    var addBtn = $('#btnReviewerAdd');
    if (addBtn) addBtn.addEventListener('click', function () {
      fetchGlobalDefaultModel().then(function (defaultMc) {
        cmOpenReviewerModal(null, defaultMc);
      });
    });
    // 自动生成 / 清空 / 刷新
    var autoBtn = $('#btnReviewerAuto');
    if (autoBtn) autoBtn.addEventListener('click', cmAutoGenerateReviewers);
    var clearBtn = $('#btnReviewerClear');
    if (clearBtn) clearBtn.addEventListener('click', cmClearReviewersConfirm);
    var refreshBtn = $('#btnReviewerRefresh');
    if (refreshBtn) refreshBtn.addEventListener('click', function () { loadCommittee().catch(function () {}); });
    // 全屏历史评审记录时间线
    var historyBtn = $('#btnReviewHistory');
    if (historyBtn) historyBtn.addEventListener('click', openReviewHistoryModal);
    // 列表点击委托：编辑 / 停用-启用 / 删除
    var rvList = $('#rvList');
    if (rvList) rvList.addEventListener('click', function (e) {
      var btn = e.target.closest ? e.target.closest('button[data-act]') : null;
      if (!btn) return;
      var id = btn.getAttribute('data-id');
      var act = btn.getAttribute('data-act');
      if (act === 'edit') {
        var r = (_rvCache || []).filter(function (x) { return x.id === id; })[0];
        cmOpenReviewerModal(r);
      } else if (act === 'del') {
        cmDeleteReviewer(id);
      } else if (act === 'toggle') {
        cmToggleReviewer(id, btn.getAttribute('data-enabled') === '1');
      }
    });
    // 渲染骨架后立刻加载评审员列表与其审批记录（按当前选中员工寻址）。
    cmLoadReviewers();
  }

  // ---------------------------------------------------------- 委员会「委员」列表：评审员管理（深抽：独立实体）
  var _rvCache = [];          // 当前工作室评审员列表缓存（编辑时按 id 取回完整对象）
  var _rvEditing = null;      // 正在编辑的评审员对象（null=新增）
  var _rvOriginalMc = null;   // 编辑模式原始 modelConfig 深拷贝（保存时作基座）
  var _rvOpenIn = null;       // 编辑器打开位置：'inline'（卡片编辑内联） | 'modal'（添加评审员弹窗）
  var _rvScrollTops = {};     // 委员会面板内独立滚动容器 scrollTop：{rvList:N}（手动刷新重写 DOM 前保存，渲染后恢复）

  function cmLoadReviewers(sid) {
    sid = sid || _committeeWorkerId;
    if (!sid) return;
    _committeeWorkerId = sid;
    // 委员列表 + 本工作室全部评审跑次（含决策）一次性拉取：把跑次按 reviewerId 分组后挂到各委员卡片下，
    // 点击某条审批记录复用现有 reviewerRunModal 弹窗看完整调用过程（诊断记录/历史 tab 已移除，数据改挂此处）。
    // 后端额外回传 currentTaskId（最近一次跑次归属的根任务）；内联审批记录只展示该任务的跑次，
    // 其余历史全部仍由全屏时间线（📜 历史评审记录）呈现。
    //
    // 注意：除了切换 worker / 手动刷新，其它数据刷新由 /status-stream 的 SSE 帧携带 payload 直接驱动，
    // 不再发 GET 轮询。cmApplyCommitteeData 复用同一段分组/渲染逻辑。
    Promise.all([
      api('GET', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers'),
      api('GET', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewer-runs').catch(function () { return { runs: [], decisions: [], currentTaskId: '' }; })
    ]).then(function (res) {
      cmApplyCommitteeData(res[0] || [], res[1] || {});
    }).catch(fail);
  }

  // 把「评审员列表 + 跑次视图」渲染到委员会面板；被 cmLoadReviewers 与 SSE payload 共用。
  function cmApplyCommitteeData(list, runsView) {
    var runs = (runsView && runsView.runs) || [];
    var decisions = (runsView && runsView.decisions) || [];
    var currentTaskId = (runsView && runsView.currentTaskId) || '';
    // 决策按 runId 建索引，便于每条跑次显示其裁决摘要
    var decByRun = {};
    decisions.forEach(function (d) { if (d && d.runId) decByRun[d.runId] = d; });
    // 仅保留「当前最新任务」关联的跑次用于内联展示（无 currentTaskId 时回退展示全部，避免空面板）。
    var curRuns = currentTaskId
      ? runs.filter(function (r) { return (r.rootTaskId || r.taskId) === currentTaskId; })
      : runs;
    var byRev = groupRunsByReviewer(curRuns);
    var byRevAll = groupRunsByReviewer(runs);
    cmRenderReviewers(list, byRev, decByRun, byRevAll, currentTaskId);
  }

  // 把评审跑次按 reviewerId 分组，并按 startedAt 倒序（最新在前）。
  function groupRunsByReviewer(runs) {
    var byRev = {};
    (runs || []).forEach(function (run) {
      var rid = run.reviewerId;
      if (!rid) return;
      (byRev[rid] = byRev[rid] || []).push(run);
    });
    Object.keys(byRev).forEach(function (rid) {
      byRev[rid].sort(function (a, b) { return (b.startedAt || 0) - (a.startedAt || 0); });
    });
    return byRev;
  }

  function cmModelLabel(mc) {
    if (typeof mc === 'string') { try { mc = JSON.parse(mc); } catch (e) { mc = null; } }
    mc = mc || {};
    return (mc.provider || mc.model) ? (esc(mc.provider || '') + (mc.model ? '/' + esc(mc.model) : '')) : '继承执行员工';
  }

  function cmRenderReviewers(list, byRev, decByRun, byRevAll, currentTaskId) {
    byRev = byRev || {};
    byRevAll = byRevAll || byRev;
    decByRun = decByRun || {};
    _rvCache = list;
    var box = $('#rvList');
    if (!box) return;
    if (list.length === 0) {
      box.innerHTML = '<div class="empty small">尚无评审员，点击「+ 添加评审员」创建。评审员与员工逻辑一致，可独立配置模型与工具。</div>';
      return;
    }
    var html = '<ul class="msg-list">';
    list.forEach(function (r) {
      html += '<li class="msg-item" data-rid="' + esc(r.id) + '">';
      html += '<div class="mtop">';
      html += '<span class="mrole ' + (r.enabled ? 'assistant' : 'tool') + '">' + (r.enabled ? '启用' : '停用') + '</span>';
      html += '<span class="mtime">#' + (r.orderNo || 0) + '</span>';
      html += '<span class="mtime">' + esc(r.name) + '</span>';
      html += '</div>';
      html += '<div class="tdesc">' + esc(r.role || r.name) + '</div>';
      // 工作目录已固定 = 绑定员工 workingDir，不再单独展示评审员自己的目录（避免歧义）。
      html += '<div class="mmeta smeta">' + cmModelLabel(r.modelConfig) + '</div>';
      html += '<div class="mmeta">';
      html += '<button class="btn tiny" data-act="edit" data-id="' + esc(r.id) + '">编辑</button> ';
      html += '<button class="btn tiny ghost" data-act="toggle" data-id="' + esc(r.id) + '" data-enabled="' + (r.enabled ? '1' : '0') + '">' + (r.enabled ? '停用' : '启用') + '</button> ';
      html += '<button class="btn tiny ghost" data-act="del" data-id="' + esc(r.id) + '">删除</button>';
      html += '</div>';
      // ── 审批记录：挂到该评审员下，按 runId 点击复用 reviewerRunModal 看完整调用过程 ──
      // 内联只展示「当前最新任务」关联的跑次（byRev）；byRevAll 为全量，用于显示「N 条历史」提示。
      var runsAll = byRevAll[r.id] || [];
      var runs = byRev[r.id] || [];
      html += '<div class="rv-records">';
      if (runsAll.length === 0) {
        html += '<div class="empty tiny">暂无审批记录</div>';
      } else {
        // 头部文案：仅在命中「最新任务」过滤（当前任务跑次数 < 全量）时标注，避免无历史时误导。
        var head = '审批记录（' + runs.length + '）';
        if (currentTaskId && runs.length !== runsAll.length) {
          head = '审批记录 · 最新任务（' + runs.length + '/' + runsAll.length + '）';
        } else if (currentTaskId) {
          head = '审批记录 · 最新任务（' + runs.length + '）';
        }
        html += '<div class="rv-records-head">' + head + '</div>';
        if (runs.length === 0) {
          // 当前任务还没有该评审员的跑次，但历史里存在 → 引导去全屏时间线查看全部。
          html += '<div class="empty tiny">当前任务暂无评审记录（共 ' + runsAll.length + ' 条历史，点 📜 查看）</div>';
        } else {
          html += '<ul class="rv-run-list">';
          runs.forEach(function (run) {
            var dec = decByRun[run.id] || {};
            var verdict = dec.decision || run.status || '—';
            var vcls = (verdict === 'pass') ? 'assistant' : (verdict === 'fail' || verdict === 'error') ? 'tool' : 'queue';
            var label = (verdict === 'pass') ? '通过' : (verdict === 'fail') ? '不通过' : (verdict === 'error') ? '调用失败' : esc(verdict);
            var when = run.endedAt || run.startedAt || 0;
            html += '<li class="rv-run-item" data-run="' + esc(run.id) + '" title="点击查看本次评审的完整调用过程">';
            html += '<span class="mrole ' + vcls + '">' + label + '</span>';
            if (run.round != null) html += '<span class="mtime">第' + esc(run.round) + '轮</span>';
            if (when) html += '<span class="mtime">' + esc(fmtTime(when)) + '</span>';
            html += '<span class="rv-run-go">查看 ›</span>';
            html += '</li>';
          });
          html += '</ul>';
        }
      }
      html += '</div>';
      html += '</li>';
    });
    html += '</ul>';
    box.innerHTML = html;
    // 恢复手动刷新前的滚动位置（renderCommittee 重写 DOM 时会丢失）
    box.scrollTop = _rvScrollTops['rvList'] || 0;
    // 审批记录点击 → 复用现有逐轮明细弹窗
    box.querySelectorAll('.rv-run-item[data-run]').forEach(function (it) {
      it.addEventListener('click', function (e) {
        e.stopPropagation();
        openReviewerRunModal(it.getAttribute('data-run'));
      });
    });
  }

  function cmField(id, label, val, type) {
    return '<div class="form-group"><label>' + esc(label) + '</label><input id="' + id + '" class="input" type="' + (type || 'text') + '" value="' + esc(val || '') + '"></div>';
  }

  // ---------------------------------------------------------- 评审员弹窗（添加 / 编辑共用，左侧分类导航 + 右侧表单，复用 .wm-* 词汇）
  // 拉取全局默认模型配置（评审员新建时预填 provider/model/baseUrl/apiKey 掩码值）
  function fetchGlobalDefaultModel() {
    return api('GET', '/api/ai/config/model').then(function (m) {
      return (m && typeof m === 'object') ? m : (S.model || {});
    }).catch(function () { return S.model || {}; });
  }

  // rev 有值 = 编辑模式（预填 + PUT），否则 = 添加模式（创建 + POST）
  // defaultMc: 新建模式下从全局默认配置复制的模型参数（含 apiKey 掩码值；保存时掩码不发送）
  function cmOpenReviewerModal(rev, defaultMc) {
    if (!_committeeWorkerId) return;
    _rvEditing = rev || null;
    // 保存原始 modelConfig 深拷贝（编辑模式保存时以此为基座，避免后端整字段覆盖丢失 apiKey 等字段）
    _rvOriginalMc = (rev && rev.modelConfig)
      ? (typeof rev.modelConfig === 'string' ? safeJson(rev.modelConfig) : rev.modelConfig)
      : null;
    _rvOpenIn = 'modal';
    var modal = $('#modalReviewerAdd'); if (!modal) return;
    var body = $('#rvmBody'); if (!body) return;
    body.innerHTML = '';
    // 宽弹窗走 sidebar 布局（参照 modalWorker）
    body.appendChild(_rvBuildEditorBody(rev, 'rvm', 'sidebar', defaultMc));
    // 给 rvmBody 加上 wm-two-col，让 sidebar + form 横排
    body.classList.add('wm-two-col');
    modal.hidden = false;
    // 标题 / 保存按钮文案随模式切换
    var titleEl = $('#rvmTitle'); if (titleEl) titleEl.textContent = rev ? '编辑评审员' : '添加评审员';
    var saveBtn = $('#rvmSave'); if (saveBtn) saveBtn.textContent = rev ? '保存' : '创建';
    // 保存 / 关闭 事件
    var close = function () { cmCloseReviewerModal(); };
    var save = function () { cmSaveReviewerModal(); };
    $('#rvmHeadClose').onclick = close;
    $('#rvmCancel').onclick = close;
    $('#rvmSave').onclick = save;
    // 初始化 cap-edit 并用 rvm 前缀渲染（编辑模式预填 rev.toolConfig）
    initReviewerCapEdit(rev && rev.toolConfig, 'rvm');
    if (_rvCapEdit) {
      var t = document.getElementById('rvm_tools_enabled'); if (t) t.checked = _rvCapEdit.tools.enabled;
      var sk = document.getElementById('rvm_skills_enabled'); if (sk) sk.checked = _rvCapEdit.skills.enabled;
      var mp = document.getElementById('rvm_mcp_enabled'); if (mp) mp.checked = _rvCapEdit.mcp.enabled;
    }
    // 左侧分类导航点击（限定在 rvmBody 范围内）
    var sidebar = body.querySelector('.rv-sidebar');
    if (sidebar) {
      sidebar.querySelectorAll('.wm-cat-item').forEach(function (it) {
        it.addEventListener('click', function () { switchReviewerCat(body, it.getAttribute('data-cat')); });
      });
    }
    ['tools', 'skills', 'mcp'].forEach(function (key) {
      var cb = document.getElementById('rvm_' + key + '_enabled');
      if (cb) cb.addEventListener('change', function () { setReviewerCapMaster(key, this.checked, 'rvm'); });
    });
    // 关闭兜底：scrim / data-close / Esc 都走 cmCloseReviewerModal 统一清理
    modal._rvmClose = function (e) {
      if (e && e.target && (e.target === modal || (e.target.hasAttribute && e.target.hasAttribute('data-close')))) {
        cmCloseReviewerModal();
      }
    };
    modal.addEventListener('click', modal._rvmClose);
    // Esc：用 capture phase + stopImmediatePropagation 抢在 bindModals 全局 handler（直接 hidden=true，不清 class）之前
    modal._rvmEsc = function (e) {
      if (e.key === 'Escape' && !modal.hidden) {
        e.stopImmediatePropagation();
        cmCloseReviewerModal();
      }
    };
    document.addEventListener('keydown', modal._rvmEsc, true);
    setTimeout(function () { var n = $('#rvmName'); if (n) n.focus(); }, 30);
  }

  function cmCloseReviewerModal() {
    var modal = $('#modalReviewerAdd');
    if (modal) {
      modal.hidden = true;
      if (modal._rvmClose) modal.removeEventListener('click', modal._rvmClose);
      if (modal._rvmEsc) document.removeEventListener('keydown', modal._rvmEsc, true);
    }
    var body = $('#rvmBody'); if (body) { body.innerHTML = ''; body.classList.remove('wm-two-col'); }
    _rvEditing = null;
    _rvOriginalMc = null;
    _rvOpenIn = null;
    // 关闭弹窗后由用户手动刷新面板，不再自动轮询
  }

  // 共用编辑器构造：rev=null 表示新建（不读 review 字段）；prefix 决定 ID 前缀（rv=内联编辑 / rvm=添加弹窗）
  // layout='tabs'（默认）：顶部横向子导航（窄容器，例如 dock 内嵌编辑）
  // layout='sidebar'：左侧分类导航 + 右侧表单（参考 modalWorker，宽容器专用）
  function _rvBuildEditorBody(rev, prefix, layout, defaultMc) {
    layout = layout || 'tabs';
    var isRvm = prefix === 'rvm';
    var isSidebar = layout === 'sidebar';
    var frag = document.createDocumentFragment();
    if (isSidebar) {
      // 左：sidebar（参照 modalWorker 的 .wm-cats）
      var sidebar = document.createElement('nav');
      sidebar.className = 'wm-cats rv-sidebar';
      sidebar.setAttribute('id', prefix + 'Sidebar');
      sidebar.innerHTML =
        '<div class="wm-cats-title">配置分类</div>' +
        '<div class="wm-cat-list">' +
          '<div class="wm-cat-item active" data-cat="basic">基本信息</div>' +
          '<div class="wm-cat-item" data-cat="model">模型配置</div>' +
          '<div class="wm-cat-item" data-cat="params">运行参数</div>' +
          '<div class="wm-cat-item" data-cat="cap">能力</div>' +
        '</div>';
      frag.appendChild(sidebar);
    } else {
      // 顶部：横向子导航（保持旧行为）
      var nav = document.createElement('nav');
      nav.className = 'cap-sub-nav';
      nav.innerHTML =
        '<div class="cap-sub-item active" data-sub="basic">基本信息</div>' +
        '<div class="cap-sub-item" data-sub="model">模型配置</div>' +
        '<div class="cap-sub-item" data-sub="params">运行参数</div>' +
        '<div class="cap-sub-item" data-sub="cap">能力</div>';
      frag.appendChild(nav);
    }
    var body = document.createElement('div');
    body.className = isSidebar ? 'wm-form rv-form' : 'cap-sub-body';
    // 基本信息
    var basic = document.createElement('div');
    basic.className = isSidebar ? 'wm-pane active' : 'cap-sub-pane active';
    basic.setAttribute('data-panel', 'basic');
    basic.innerHTML =
      cmField(prefix + 'Name', '名称 *', rev && rev.name) +
      cmField(prefix + 'Role', '角色', rev && rev.role) +
      '<div class="form-group"><label>系统提示词</label><textarea id="' + prefix + 'Prompt" rows="4" class="input">' + esc(rev && rev.systemPrompt || '') + '</textarea></div>' +
      cmField(prefix + 'WorkDir', '工作目录', rev && rev.workingDir);
    body.appendChild(basic);
    // 模型配置：编辑模式读 rev.modelConfig；新建模式从 defaultMc（全局默认）复制。
    // apiKey 从 mc（全局默认或评审员自身配置）预填掩码值，让用户看到"已配置"状态；
    // 保存时若值为掩码（含 *）则视为未修改、不发送（后端 Merge 继承原值或默认 key）。
    var mc;
    if (rev) {
      mc = typeof rev.modelConfig === 'string' ? safeJson(rev.modelConfig) : (rev.modelConfig || {});
    } else {
      mc = (defaultMc && typeof defaultMc === 'object') ? defaultMc : {};
    }
    mc = mc || {};
    var apiKeyVal = (mc.apiKey && typeof mc.apiKey === 'string') ? mc.apiKey : '';
    var model = document.createElement('div');
    model.className = isSidebar ? 'wm-pane' : 'cap-sub-pane';
    model.setAttribute('data-panel', 'model');
    model.innerHTML =
      cmField(prefix + 'Provider', 'Provider', mc.provider) +
      cmField(prefix + 'Model', '模型', mc.model) +
      cmField(prefix + 'BaseUrl', 'Base URL', mc.baseUrl) +
      cmField(prefix + 'ApiKey', 'API Key', apiKeyVal, 'password');
    body.appendChild(model);
    // 运行参数
    var params = document.createElement('div');
    params.className = isSidebar ? 'wm-pane' : 'cap-sub-pane';
    params.setAttribute('data-panel', 'params');
    var initialOrder = rev && rev.orderNo != null ? rev.orderNo : 0;
    var initialEnabled = rev ? !!rev.enabled : true;
    // 超时参数：界面统一以「秒」为单位（后端按毫秒存储，保存时 ×1000、读取时 ÷1000）。
    // 此前评审员编辑界面根本没有这三个字段，模型端点慢/偶发 404 时报错却让用户去调
    // 一个无从下手的 timeoutMs——评审失败还会被误当「评审未通过」回写员工。
    var toSec = function (ms) { return (typeof ms === 'number' && ms > 0) ? Math.round(ms / 1000) : ''; };
    params.innerHTML =
      '<div class="form-group"><label>排序（越小越靠前）</label><input id="' + prefix + 'Order" class="input" type="number" value="' + initialOrder + '"></div>' +
      '<div class="form-group"><label>最大评审次数（0=默认3）</label><input id="' + prefix + 'MaxRev" class="input" type="number" min="0" max="20" value="' + (rev && rev.maxRevisions != null ? rev.maxRevisions : 3) + '" placeholder="0 表示使用默认 3 次"></div>' +
      '<div class="form-group"><label class="row"><input id="' + prefix + 'Enabled" type="checkbox" ' + (initialEnabled ? 'checked' : '') + '><span>启用该评审员</span></label></div>' +
      '<div class="form-group"><label>超时（秒）</label><input id="' + prefix + 'Timeout" class="input" type="number" min="1" step="1" value="' + toSec(mc.timeoutMs) + '" placeholder="留空继承全局默认"></div>' +
      '<div class="form-group"><label>连接超时（秒）</label><input id="' + prefix + 'Conn" class="input" type="number" min="1" step="1" value="' + toSec(mc.connectTimeoutMs) + '" placeholder="留空继承全局默认"></div>' +
      '<div class="form-group"><label>失败重试次数</label><input id="' + prefix + 'Retries" class="input" type="number" min="0" max="5" step="1" value="' + (mc.maxRetries != null ? mc.maxRetries : '') + '" placeholder="留空继承全局默认"></div>' +
      '<div class="form-group"><div class="worker-form-hint">模型端点响应慢或偶发超时可适当调大「超时（秒）」；留空则继承全局默认模型配置。</div></div>';
    body.appendChild(params);
    // 能力
    var cap = document.createElement('div');
    cap.className = isSidebar ? 'wm-pane' : 'cap-sub-pane';
    cap.setAttribute('data-panel', 'cap');
    cap.innerHTML =
      '<div class="form-group"><label class="row"><input type="checkbox" id="' + prefix + '_tools_enabled"><span>启用工具能力</span></label></div>' +
      '<div class="form-group"><label>可用工具（取消勾选可单独停用）</label>' +
        '<div class="cap-tools-bar">' +
          '<input type="text" class="cap-tools-search" placeholder="搜索工具…">' +
          '<button type="button" class="cap-tools-expand-all">全部展开</button>' +
        '</div>' +
        '<div id="' + prefix + 'ToolsList" class="cap-list" data-tools-list="1"></div>' +
      '</div>' +
      '<div class="form-group"><label class="row"><input type="checkbox" id="' + prefix + '_skills_enabled"><span>启用技能能力</span></label></div>' +
      '<div class="form-group"><label>可用技能（取消勾选可单独停用）</label><div id="' + prefix + 'SkillsList" class="cap-list"></div></div>' +
      '<div class="form-group"><label class="row"><input type="checkbox" id="' + prefix + '_mcp_enabled"><span>启用 MCP 能力</span></label></div>' +
      '<div class="form-group"><label>已注册 MCP（取消勾选可单独停用）</label><div id="' + prefix + 'McpList" class="cap-list"></div></div>';
    body.appendChild(cap);
    frag.appendChild(body);
    return frag;
  }

  /** 评审员编辑器左侧分类导航切换（在传入 root 范围内查找 .wm-cat-item / .wm-pane）。 */
  function switchReviewerCat(root, cat) {
    var r = root || document;
    $$('.wm-cat-item', r).forEach(function (it) {
      it.classList.toggle('active', it.getAttribute('data-cat') === cat);
    });
    $$('.wm-pane', r).forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-panel') === cat);
    });
  }
  window.switchReviewerCat = switchReviewerCat;

  // 评审员弹窗保存：编辑模式（_rvEditing 有值）走 PUT，添加模式走 POST；读 rvm* 表单。
  // 编辑模式以评审员原始 modelConfig 为基座（后端是整字段覆盖非 Merge），只叠加表单中用户实际修改的字段；
  // apiKey 未改动（仍为掩码含 *）则保留原值，避免后端覆盖导致真 key 丢失。
  function cmSaveReviewerModal() {
    var studio = _committeeWorkerId;
    if (!studio) return;
    var name = $('#rvmName').value.trim();
    if (!name) { toast('评审员名称不能为空', 'err'); return; }
    // 编辑模式：从原始 modelConfig 深拷贝起步（后端直接覆盖，不是 Merge）；
    // 新建模式：从零构建（后续 POST 创建时后端会做 Merge 继承默认 key）。
    var mc = _rvOriginalMc
      ? JSON.parse(JSON.stringify(_rvOriginalMc))
      : {};
    var p = $('#rvmProvider').value.trim(), m = $('#rvmModel').value.trim(), b = $('#rvmBaseUrl').value.trim(), k = $('#rvmApiKey').value.trim();
    if (p) mc.provider = p;
    if (m) mc.model = m;
    if (b) mc.baseUrl = b;
    // apiKey 处理：
    //   - 含 * → 掩码值（预填未改），编辑模式保留 _rvOriginalMc.apiKey，新建模式不设（后端继承）
    //   - 不含 * 且非空 → 用户手动输入了新 key，显式覆盖
    //   - 空串 → 用户清空了字段，显式置空（后端按空串="未指定"处理）
    if (k && k.indexOf('*') < 0) {
      mc.apiKey = k; mc.apiKeySet = true;
    } else if (!k && _rvOriginalMc) {
      // 用户手动清空（删光 password 字段内容）：显式删除 apiKey 让后端回退默认
      delete mc.apiKey; mc.apiKeySet = false;
    }
    // else: 掩码值未改 → mc 已包含 _rvOriginalMc 的原 apiKey（深拷贝保留），无需操作
    // 超时参数：表单以「秒」为单位，落库统一毫秒。留空 = 不写入（后端继承全局默认）；
    // 显式清空（用户删光）则置 0，让 Merge 的 pickPositive 跳过、回退全局默认。
    var secToMs = function (sel, key) {
      var el = $(sel); if (!el) return;
      var raw = (el.value || '').trim();
      if (raw === '') { delete mc[key]; return; }
      var s = parseInt(raw, 10);
      if (isFinite(s) && s > 0) mc[key] = s * 1000;
    };
    secToMs('#rvmTimeout', 'timeoutMs');
    secToMs('#rvmConn', 'connectTimeoutMs');
    var rEl = $('#rvmRetries');
    if (rEl) {
      var rr = (rEl.value || '').trim();
      if (rr === '') delete mc.maxRetries;
      else { var rn = parseInt(rr, 10); if (isFinite(rn) && rn >= 0) mc.maxRetries = rn; }
    }
    var body = {
      name: name,
      role: $('#rvmRole').value.trim(),
      systemPrompt: $('#rvmPrompt').value,
      modelConfig: JSON.stringify(mc),
      toolConfig: reviewerCapToCfg(),
      workingDir: $('#rvmWorkDir').value.trim(),
      orderNo: parseInt($('#rvmOrder').value, 10) || 0,
      maxRevisions: parseInt($('#rvmMaxRev').value, 10) || 0,
      enabled: $('#rvmEnabled').checked
    };
    var req;
    if (_rvEditing) req = api('PUT', API_WORKER + '/' + encodeURIComponent(studio) + '/reviewers/' + encodeURIComponent(_rvEditing.id), body);
    else req = api('POST', API_WORKER + '/' + encodeURIComponent(studio) + '/reviewers', body);
    req.then(function () {
      toast(_rvEditing ? '评审员已更新' : '评审员已添加', 'ok');
      cmCloseReviewerModal();
      // 保存成功后服务端会下发 reviewers 事件并携带 payload 刷新面板，不再主动 GET。
    }).catch(function (e) { toast((e && e.message) || '保存失败', 'err'); });
  }

  function cmDeleteReviewer(id) {
    if (!_committeeWorkerId) return;
    if (!confirm('确定删除该评审员？其评审记录将一并删除。')) return;
    api('DELETE', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/reviewers/' + encodeURIComponent(id))
      .then(function () { toast('评审员已删除', 'ok'); cmLoadReviewers(); })
      .catch(fail);
  }

  function cmToggleReviewer(id, enabled) {
    if (!_committeeWorkerId) return;
    api('POST', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/reviewers/' + encodeURIComponent(id) + '/toggle', { enabled: !enabled })
      .then(function () { cmLoadReviewers(); })
      .catch(fail);
  }

  // 评审员能力编辑态（独立变量，避免与员工表单 S_capEdit 的 ID/状态冲突）
  var _rvCapEdit = null;
  // scope = 'rv' (inline 编辑，ID: rvToolsList / rv_tools_enabled …) | 'rvm' (添加弹窗，ID: rvmToolsList / rvm_tools_enabled …)
  function initReviewerCapEdit(toolConfig, scope) {
    var ov = (toolConfig && typeof toolConfig === 'string') ? safeJson(toolConfig) : (toolConfig || {});
    var wd = S.workerDefaults || normalizeWorkerDefaults();
    _rvCapEdit = {
      tools: capFromCfg(ov, 'tools', wd.tools),
      skills: capFromCfg(ov, 'skills', wd.skills),
      mcp: capFromCfg(ov, 'mcp', wd.mcp),
      __scope: scope || 'rv'
    };
    ensureCapCatalogs().then(function () { renderReviewerCapLists(_rvCapEdit.__scope); }).catch(function () { renderReviewerCapLists(_rvCapEdit.__scope); });
  }
  function _rvCapListId(scope, key) { return scope + key.charAt(0).toUpperCase() + key.slice(1) + 'List'; }
  function renderReviewerCapLists(scope) {
    if (!_rvCapEdit) return;
    var s = scope || _rvCapEdit.__scope || 'rv';
    renderCapList(_rvCapListId(s, 'tools'), 'tools', S.catTools || [], _rvCapEdit.tools);
    renderCapList(_rvCapListId(s, 'skills'), 'skills', S.catSkills || [], _rvCapEdit.skills);
    renderCapList(_rvCapListId(s, 'mcp'), 'mcp', S.catMcp || [], _rvCapEdit.mcp);
  }
  function setReviewerCapMaster(key, on, scope) {
    if (!_rvCapEdit) return;
    _rvCapEdit[key].enabled = on;
    var s = scope || _rvCapEdit.__scope || 'rv';
    var catalog = (key === 'tools') ? (S.catTools || []) : (key === 'skills') ? (S.catSkills || []) : (S.catMcp || []);
    renderCapList(_rvCapListId(s, key), key, catalog, _rvCapEdit[key]);
  }
  function reviewerCapToCfg() {
    var s = _rvCapEdit || {
      tools: { enabled: true, disabled: {} }, skills: { enabled: true, disabled: {} }, mcp: { enabled: true, disabled: {} }
    };
    return JSON.stringify({
      tools: capToSelectedCfg(s.tools, S.catTools),
      skills: capToSelectedCfg(s.skills, S.catSkills),
      mcp: capToSelectedCfg(s.mcp, S.catMcp)
    });
  }

  // ---------------------------------------------------------- 评审员逐轮明细弹窗（委员卡片「审批记录」点击触发）
  // 复用 worker 的 rt-/tl- 样式：模型构建参数卡 + 评审对话流时间线 + 最终决策卡。
  function rrRoleLabel(role) {
    switch (role) {
      case 'system': return '人设';
      case 'user': return '提交';
      case 'request': return '提交数据来源';
      case 'assistant': return '评审输出';
      case 'tool': return '工具结果';
      default: return role || '?';
    }
  }

  function openReviewerRunModal(runId) {
    if (!_committeeWorkerId) { toast('请先选择员工', 'warn'); return; }
    var title = $('#rrTitle');
    if (title) title.textContent = '评审员逐轮明细 · ' + (runId.length > 12 ? runId.slice(0, 12) + '…' : runId);
    var body = $('#rrBody');
    if (body) body.innerHTML = '<div class="rt-loading">加载评审明细…</div>';
    $('#reviewerRunModal').classList.add('active');
    api('GET', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/reviewer-runs/' + encodeURIComponent(runId))
      .then(function (d) { renderReviewerRunDetail(d || {}); })
      .catch(function (e) {
        var b = $('#rrBody');
        if (!b) return;
        // 404：跑次已不存在（可能清空评审历史 / 删评审员级联清理 / 跨会话遗留）。
        // 直接把面板里这条 stale 行摘掉，避免重复点击再次 404；同时刷新整列计数与决策状态。
        if (e && e.status === 404) {
          var stale = document.querySelector('.rv-run-item[data-run="' + runId + '"]');
          if (stale) {
            var ul = stale.parentElement;
            stale.remove();
            if (ul && ul.children.length === 0) {
              var headEl = ul.previousElementSibling;
              ul.remove();
              if (headEl && headEl.classList && headEl.classList.contains('rv-records-head')) headEl.remove();
              var holder = ul && ul.parentElement;
              if (holder) holder.innerHTML = '<div class="empty tiny">暂无审批记录</div>';
            }
          }
          toast('该评审跑次已被清理，已从审批记录移除', 'warn');
          b.innerHTML = '<div class="rt-empty">评审跑次不存在（可能已被清空或属于历史会话）。已从审批记录列表移除。</div>';
          loadCommittee().catch(function () {});
          return;
        }
        b.innerHTML = '<div class="rt-empty">加载失败：' + esc(e && e.message ? e.message : e) + '</div>';
      });
  }

  // 渲染单跑次明细：模型构建参数（脱敏）+ 评审对话流 + 最终决策。全部复用 rt-* 样式体系。
  function renderReviewerRunDetail(data) {
    var box = $('#rrBody');
    if (!box) return;
    if (!data || !data.run) { box.innerHTML = '<div class="rt-empty">无明细数据</div>'; return; }
    var run = data.run || {}, rev = data.reviewer || {}, msgs = data.messages || [], dec = data.decision || {}, task = data.task || {};
    var mc = run.modelConfig || {};
    var html = '';

    // —— 评审员 + 状态头 ——
    html += '<div class="rt-section">';
    html += '<div class="rt-section-head"><span class="rt-section-title">评审员 ' + esc(rev.name || run.reviewerId) + '</span>';
    html += '<span class="rt-section-sub">' + esc(rev.role || '') + ' · 第' + (run.round || 1) + '轮 · ' + esc(run.status || '') + '</span></div>';
    html += '<div class="rt-section-store">存放位置：DB 表 <code>reviewer_runs</code> / <code>reviewer_messages</code> / <code>reviewer_decisions</code>（独立存储，不混入员工对话）</div>';

    // —— 评审对象：被评审的任务/消息 ——
    html += '<div class="rt-sub">评审对象</div>';
    html += '<div class="rt-cfg">';
    html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">来源</span><span class="rt-cfg-v">' + esc(task.source === 'reviewer' ? '评审反馈' : (task.sourceName || '用户提交')) + '</span></span>';
    html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">模式</span><span class="rt-cfg-v">' + esc(task.mode || 'agent') + '</span></span>';
    html += '</div>';
    if (task.userText) {
      html += '<div class="rt-returned task-text">' + esc(task.userText) + '</div>';
    } else {
      html += '<div class="rt-empty tiny">未找到关联任务内容</div>';
    }

    // —— 模型构建参数卡 ——
    html += '<div class="rt-sub">模型构建参数</div>';
    // 请求端点 URL：每次提交给大模型的实际地址（<baseUrl>/chat/completions），「url」维度。
    if (run.requestUrl) {
      html += '<div class="rt-cfg">' +
        '<span class="rt-cfg-kv"><span class="rt-cfg-k">请求端点 URL</span>' +
        '<span class="rt-cfg-v mono">' + esc(run.requestUrl) + '</span></span>' +
        '<button type="button" class="rt-cfg-btn" data-act="tr-open" title="复用本跑次记录的请求体 + 可改参数 + 重提交到服务端">' + CARET_SVG + ' 测试本次请求</button>' +
        '</div>';
    }
    var cfgKeys = ['provider', 'model', 'baseUrl', 'temperature', 'maxTokens', 'thinking', 'reasoningEffort', 'imageUrlEnabled', 'timeoutMs', 'connectTimeoutMs', 'maxRetries'];
    html += '<div class="rt-cfg">';
    cfgKeys.forEach(function (k) {
      if (mc[k] === undefined || mc[k] === null || mc[k] === '') return;
      // 超时类字段落库是毫秒，展示统一换算成「秒」并标注单位（与配置界面口径一致）
      var showK = k, showV = String(mc[k]);
      if (k === 'timeoutMs' || k === 'connectTimeoutMs') {
        showK = (k === 'timeoutMs' ? '超时' : '连接超时') + '（秒）';
        showV = (typeof mc[k] === 'number' && mc[k] > 0) ? String(Math.round(mc[k] / 1000)) : showV;
      } else if (k === 'maxRetries') {
        showK = '失败重试次数';
      }
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">' + esc(showK) + '</span><span class="rt-cfg-v">' + esc(showV) + '</span></span>';
    });
    if (mc.apiKeySet) html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">apiKey</span><span class="rt-cfg-v">已配置（已脱敏）</span></span>';
    html += '</div>';

    // —— token 用量 ——
    var tu = run.tokenUsage || {};
    if (tu.promptTokens || tu.completionTokens || tu.totalTokens) {
      html += '<div class="rt-sub sub2">Token 用量</div><div class="rt-cfg">';
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">prompt</span><span class="rt-cfg-v">' + (tu.promptTokens || 0) + '</span></span>';
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">completion</span><span class="rt-cfg-v">' + (tu.completionTokens || 0) + '</span></span>';
      html += '<span class="rt-cfg-kv"><span class="rt-cfg-k">total</span><span class="rt-cfg-v">' + (tu.totalTokens || 0) + '</span></span></div>';
    }

    // —— 下发的工具规格 ——
    var specs = [];
    try { specs = JSON.parse(run.toolSpecs || '[]'); } catch (e) {}
    if (specs.length) {
      html += '<div class="rt-sub sub2">下发的工具规格 (' + specs.length + ')</div><div class="rt-toolcalls">';
      specs.forEach(function (t) {
        html += '<div class="rt-toolcall"><span class="rt-tc-name">' + esc(t.name || '(匿名)') + '</span>' + (t.description ? '<div class="rt-tc-args">' + esc(t.description) + '</div>' : '') + '</div>';
      });
      html += '</div>';
    }
    html += '</div>'; // end 模型 section

    // —— 评审对话流时间线 ——
    html += '<div class="rt-section"><div class="rt-section-head"><span class="rt-section-title">评审对话流</span><span class="rt-section-sub">' + msgs.length + ' 条</span></div>';
    html += '<div class="round-trace-list">';
    if (!msgs.length) {
      html += '<div class="rt-empty">该跑次无独立对话记录</div>';
    } else {
      msgs.forEach(function (m, i) {
        html += '<div class="rt-card' + (i === msgs.length - 1 ? '' : ' collapsed') + '">';
        html += '<div class="rt-card-head"><span class="rt-round-no">#' + (m.seq || (i + 1)) + ' · ' + esc(rrRoleLabel(m.role)) + '</span>';
        html += '<span class="rt-round-meta"><span class="rt-chip">' + esc(m.role) + '</span></span></div>';
        html += '<div class="rt-card-body">';
        if (m.reasoning) html += '<div class="rt-sub sub2">推理</div><div class="rt-returned reasoning">' + esc(m.reasoning) + '</div>';
        var rawContent = m.content || '';
        var parsedAsJson = tryParseJsonText(rawContent) !== null;
        var bodyHtml = parsedAsJson ? renderJsonViewer(rawContent) : esc(rawContent);
        var contentCls = 'rt-returned' + (m.role === 'request' ? ' mono' : '') + (parsedAsJson ? ' jv-wrap' : '');
        html += '<div class="rt-sub sub2">内容</div><div class="' + contentCls + '">' + bodyHtml + '</div>';
        var tcs = [];
        try { tcs = JSON.parse(m.toolCalls || '[]'); } catch (e) {}
        if (tcs.length) {
          html += '<div class="rt-sub sub2">工具调用 (' + tcs.length + ')</div><div class="rt-toolcalls">';
          tcs.forEach(function (tc) {
            html += '<div class="rt-toolcall"><span class="rt-tc-name">' + esc(tc.name || '(匿名)') + '</span><div class="rt-tc-args">' + (tc.arguments ? esc(tc.arguments) : '') + '</div></div>';
          });
          html += '</div>';
        }
        html += '</div></div>';
      });
    }
    html += '</div></div>'; // end 对话流 section

    // —— 最终决策卡 ——
    html += '<div class="rt-section"><div class="rt-section-head"><span class="rt-section-title">最终决策</span></div>';
    if (dec && dec.decision) {
      html += '<div class="rt-card"><div class="rt-card-head"><span class="rt-round-no">';
      html += '<span class="mrole ' + cmVerdictClass(dec.decision) + '">' + esc(cmVerdictLabel(dec.decision)) + '</span> 评分 ' + (dec.score || 0) + '</span>';
      html += '<span class="rt-round-meta"><span class="rt-chip">' + esc(fmtTime(dec.createdAt)) + '</span></span></div>';
      html += '<div class="rt-card-body" style="display:block">';
      if (dec.comments) html += '<div class="rt-sub sub2">评审意见</div><div class="rt-returned">' + esc(dec.comments) + '</div>';
      var ev = dec.evidence || [];
      if (ev.length) {
        html += '<div class="rt-sub sub2">证据 (' + ev.length + ')</div><div class="rt-toolcalls">';
        ev.forEach(function (e) {
          html += '<div class="rt-toolcall"><span class="rt-tc-name">' + esc(e.file || '-') + (e.line ? ' :' + esc(String(e.line)) : '') + '</span>' + (e.issue ? '<div class="rt-tc-args">' + esc(e.issue) + '</div>' : '') + '</div>';
        });
        html += '</div>';
      }
      html += '</div></div>';
    } else {
      html += '<div class="rt-empty">无决策记录</div>';
    }
    html += '</div>'; // end 决策 section

    box.innerHTML = html;
    // 卡片展开/收起
    box.querySelectorAll('.rt-card-head').forEach(function (h) {
      h.addEventListener('click', function () { h.parentElement.classList.toggle('collapsed'); });
    });
    // JSON 视图：▸/▾ 折叠切换 + 「复制」按钮（与测试弹窗共用 bindJsonViewer）
    bindJsonViewer(box);
    // 「▶ 测试本次请求」按钮：打开 testRunModal，预填本跑次请求体 + 模型参数
    box.querySelectorAll('[data-act="tr-open"]').forEach(function (btn) {
      btn.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        openTestRunModal(data);
      });
    });
  }

  function initReviewerRunModal() {
    function close() { $('#reviewerRunModal').classList.remove('active'); }
    var c = $('#rrClose'); if (c) c.addEventListener('click', close);
    var m = $('#reviewerRunModal');
    if (m) m.addEventListener('click', function (e) { if (e.target.id === 'reviewerRunModal') close(); });
    document.addEventListener('keydown', function (e) {
      if (!m || !m.classList.contains('active')) return;
      // 测试弹窗叠在本弹窗之上时，Esc 只关测试弹窗
      var tr = $('#testRunModal');
      if (tr && tr.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); close(); }
    });
  }

  // ========================================================== 测试评审请求（#testRunModal）
  // 场景：评审跑次里存了当时真正发给大模型的请求体（role=request 那条消息）。这里把它原样
  // 摊开成可编辑的 pretty JSON，改完参数直接按原端点重发，响应同样以折叠 JSON 呈现。
  // 请求由浏览器直接发出（不经过 mowen 后端），因此不涉及服务端 SSRF；失败时给出 CORS 提示。

  // 强制展开某个容器内的所有 .jv-toggle（错误态：让结构一次可见，省去逐层点击）
  function trExpandAllJson(root) {
    if (!root) return;
    root.querySelectorAll('.jv-toggle').forEach(function (a) {
      a.classList.add('jv-open');
      var caret = a.querySelector('.jv-caret');
      if (caret) caret.textContent = '▾';
      var body = a.nextElementSibling;
      if (body && body.classList && body.classList.contains('jv-children')) {
        body.style.display = '';
      }
    });
  }

  // 绑定某个容器内所有 JSON 视图节点的交互（▸/▾ 折叠 + 复制），可重复调用。
  function bindJsonViewer(root) {
    if (!root) return;
    root.querySelectorAll('.jv-toggle').forEach(function (a) {
      if (a.getAttribute('data-jv-bound') === '1') return;
      a.setAttribute('data-jv-bound', '1');
      a.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        a.classList.toggle('jv-open');
        var caret = a.querySelector('.jv-caret');
        if (caret) caret.textContent = a.classList.contains('jv-open') ? '▾' : '▸';
        var body = a.nextElementSibling;
        if (body && body.classList && body.classList.contains('jv-children')) {
          body.style.display = a.classList.contains('jv-open') ? '' : 'none';
        }
      });
    });
    root.querySelectorAll('.jv-copy').forEach(function (b) {
      if (b.getAttribute('data-jv-bound') === '1') return;
      b.setAttribute('data-jv-bound', '1');
      b.addEventListener('click', function (e) {
        e.preventDefault(); e.stopPropagation();
        // 复用全局 copyTextWithHint（navigator.clipboard + execCommand 降级 + 气泡提示）
        copyTextWithHint(b.getAttribute('data-text') || '', b);
      });
    });
  }

  var _trOriginalBody = '';  // 本次跑次重建出的完整请求体（pretty JSON），供「恢复原始」使用
  var _trSending = false;    // 发送中闸门，避免连点

  // 取跑次里最后一次真正下发给大模型的 messages（role === 'request'）。
  // 注意：库里只存了请求体的 messages 部分（cr.ToJSON().Arr("messages").JSON()），
  // 不含 model / tools / temperature。重发前必须按跑次配置把这些补齐，否则端点会报缺参。
  function trRequestBodyOf(data) {
    var msgs = (data && data.messages) || [];
    var last = '';
    for (var i = 0; i < msgs.length; i++) {
      if (msgs[i].role === 'request' && msgs[i].content) last = msgs[i].content;
    }
    return last;
  }

  // 依据跑次记录重建「完整请求体」，字段顺序与后端 ChatRequest.ToJSON 保持一致：
  // model → messages → tools/tool_choice → temperature → max_tokens → stream。
  function trBuildFullBody(data) {
    var run = (data && data.run) || {};
    var mc = run.modelConfig || {};
    var raw = trRequestBodyOf(data);
    var parsed = tryParseJsonText(raw);
    if (parsed === null) return trPretty(raw);   // 解析不了就原样摊开，交由用户自行修
    var messages = Array.isArray(parsed) ? parsed : [parsed];
    var body = { model: mc.model || '', messages: messages };
    var tools = null;
    try { tools = JSON.parse(run.toolSpecs || '[]'); } catch (e) { tools = null; }
    if (Array.isArray(tools) && tools.length) { body.tools = tools; body.tool_choice = 'auto'; }
    if (mc.temperature !== undefined && mc.temperature !== null && mc.temperature !== '') {
      var t = Number(mc.temperature);
      if (!isNaN(t)) body.temperature = t;
    }
    var mt = Number(mc.maxTokens);
    if (!isNaN(mt) && mt > 0) body.max_tokens = mt;
    body.stream = false;
    return trPretty(JSON.stringify(body));
  }

  // 能解析就 pretty 输出（2 空格缩进），否则原样返回
  function trPretty(text) {
    var p = tryParseJsonText(text);
    if (p === null) return text || '';
    try { return JSON.stringify(p, null, 2); } catch (e) { return text || ''; }
  }

  function trSetMeta(sel, text, cls) {
    var el = $(sel); if (!el) return;
    el.className = 'tr-meta' + (cls ? ' ' + cls : '');
    el.textContent = text;
  }

  function trByteLen(s) {
    try { return new Blob([s]).size; } catch (e) { return (s || '').length; }
  }

  // apiKey 脱敏：只留前 3 + 后 4 位（与后端 MaskModelConfigJSON 的脱敏口径一致）
  function trMaskKey(k) {
    var bare = String(k || '').trim().replace(/^bearer\s+/i, '').trim();
    if (!bare) return '';
    if (bare.length <= 8) return '****';
    return bare.slice(0, 3) + '****' + bare.slice(-4);
  }

  // 渲染「实际请求头」预览。apiKey 走 HTTP header（与后端 openai_compat 一致），
  // 不在 JSON body 里 —— 这里显式摆出来，避免用户以为填了没提交。
  function trHeadersText() {
    var url = (($('#trUrl') || {}).value || '').trim();
    var key = (($('#trApiKey') || {}).value || '').trim();
    var path = '(未填写)';
    try { var u = new URL(url); path = u.pathname + (u.search || ''); } catch (e) { path = url || '(未填写)'; }
    var lines = [
      'POST ' + path,
      'Content-Type: application/json',
      key ? ('Authorization: Bearer ' + trMaskKey(key)) : 'Authorization: （未填写，不发送）',
    ];
    return lines;
  }

  function trRenderHeaders() {
    var el = $('#trHeaders'); if (!el) return;
    var key = (($('#trApiKey') || {}).value || '').trim();
    var lines = trHeadersText();
    el.innerHTML = lines.map(function (l) {
      var warn = /未填写/.test(l);
      return '<div class="tr-h-line' + (warn ? ' warn' : '') + '">' + esc(l) + '</div>';
    }).join('');
    el.classList.toggle('has-key', !!key);
  }

  // 实时校验请求体 JSON，并把结果写进 #trBodyMeta
  function trCheckBody() {
    var ta = $('#trBodyText');
    if (!ta) return { ok: false, err: '缺少请求体输入框', obj: null };
    var raw = ta.value || '';
    var p = tryParseJsonText(raw);
    var bytes = trByteLen(raw);
    if (p === null) {
      var why = '';
      try { JSON.parse(raw); } catch (e) { why = (e && e.message) ? String(e.message) : ''; }
      trSetMeta('#trBodyMeta', 'JSON 解析失败' + (why ? '：' + why : '') + ' · ' + bytes + ' B', 'err');
      return { ok: false, err: '请求体不是合法 JSON', obj: null };
    }
    var n = Array.isArray(p) ? (p.length + ' 项') : (Object.keys(p).length + ' 键');
    trSetMeta('#trBodyMeta', 'JSON 合法 · 顶层 ' + n + ' · ' + bytes + ' B', 'ok');
    return { ok: true, obj: p, err: '' };
  }

  // 把响应渲染成折叠 JSON（非 JSON 时按原文回退）
  // 4xx/5xx 时叠加 .tr-resp-err（红边） + 顶部红 banner（从 JSON 里抽 error/message 字段）
  function trRenderResponse(status, statusText, elapsedMs, text) {
    var resp = $('#trResp'); if (!resp) return;
    var parsed = tryParseJsonText(text);
    var isErr = status >= 400;
    var banner = '';
    if (isErr && parsed !== null) {
      var msg = trExtractError(parsed);
      if (msg) banner = '<div class="tr-resp-banner" data-tr-banner="1">⚠ ' + esc(msg) + '</div>';
    }
    if (parsed === null) {
      resp.className = 'tr-empty' + (isErr ? ' tr-resp-err' : '');
      resp.innerHTML = banner + '<pre>' + esc(text || '(空响应体)') + '</pre>';
    } else {
      resp.className = 'jv-area' + (isErr ? ' tr-resp-err' : '');
      resp.innerHTML = banner + renderJsonViewer(text);
      bindJsonViewer(resp);
      // 错误态：自动展开整棵 JSON 树，方便一眼看到 type / code 等结构化字段，
      // 不必逐层点击。banner 与 JSON 内 error.message 重复可接受 —— 一行结论 + 完整结构同时可见。
      if (isErr) trExpandAllJson(resp);
    }
    trSetMeta('#trRespMeta',
      'HTTP ' + status + (statusText ? ' ' + statusText : '') + ' · ' + elapsedMs + ' ms · ' + trByteLen(text) + ' B'
      + (parsed === null ? ' · 非 JSON，按原文显示' : ''),
      isErr ? 'err' : 'ok');
  }

  // 从常见 JSON 错误结构里抽第一条人类可读的错误文本。
  // 命中顺序：error.message > message > error（string） > detail > msg > error.code > err。
  function trExtractError(obj) {
    if (!obj || typeof obj !== 'object') return '';
    if (typeof obj.error === 'string' && obj.error) return obj.error;
    if (obj.error && typeof obj.error === 'object') {
      if (typeof obj.error.message === 'string' && obj.error.message) return obj.error.message;
      if (obj.error.code !== undefined && obj.error.code !== null) return String(obj.error.code);
      if (typeof obj.error.type === 'string' && obj.error.type) return obj.error.type;
    }
    if (typeof obj.message === 'string' && obj.message) return obj.message;
    if (typeof obj.detail === 'string' && obj.detail) return obj.detail;
    if (typeof obj.msg === 'string' && obj.msg) return obj.msg;
    if (typeof obj.err === 'string' && obj.err) return obj.err;
    return '';
  }

  // 发送测试：经 mowen 后端代理（POST /api/ai/test-request）发起真实 HTTP 请求。
  // 不走浏览器直连 —— 模型端点大多不放行 CORS，直连会被同源策略拦成 "Failed to fetch"。
  // apiKey 仅随本次请求内存态传递，后端不落盘。
  function trSubmit() {
    if (_trSending) return;
    var chk = trCheckBody();
    if (!chk.ok) { toast(chk.err || '请求体不是合法 JSON', 'warn'); return; }
    var urlEl = $('#trUrl'), keyEl = $('#trApiKey'), btn = $('#trSubmit');
    var url = ((urlEl && urlEl.value) || '').trim();
    if (!url) { toast('请填写请求端点 URL', 'warn'); return; }
    if (!/^https?:\/\//i.test(url)) { toast('URL 必须以 http:// 或 https:// 开头', 'warn'); return; }
    var key = ((keyEl && keyEl.value) || '').trim();

    _trSending = true;
    if (btn) { btn.disabled = true; btn.textContent = '发送中…'; }
    trSetMeta('#trRespMeta', '请求已发出，等待响应…', '');
    var resp = $('#trResp');
    if (resp) { resp.className = 'tr-empty'; resp.textContent = '等待响应…'; }

    // 经服务端代理发出（POST /api/ai/test-request），不走浏览器直连：
    // 模型端点大多不放行 CORS，浏览器直连会被同源策略拦成莫名其妙的 "Failed to fetch"。
    api('POST', '/api/ai/test-request', { url: url, apiKey: key, body: chk.obj })
      .then(function (d) {
        d = d || {};
        if (d.ok === false) {
          // 代理层就失败了（地址被拦 / 连不上 / 构造请求出错）—— 没有 HTTP 状态码
          var resp2 = $('#trResp');
          if (resp2) {
            resp2.className = 'tr-empty tr-resp-err';
            resp2.innerHTML = '<div class="tr-resp-banner">⚠ ' + esc(d.error || '请求失败') + '</div>';
          }
          trSetMeta('#trRespMeta', '请求未发出 · ' + (d.elapsedMs || 0) + ' ms · ' + esc(url), 'err');
          return;
        }
        trRenderResponse(d.status || 0, d.statusText || '', d.elapsedMs || 0, d.body || '');
      })
      .catch(function (e) {
        var msg = (e && e.message) ? String(e.message) : String(e);
        var resp2 = $('#trResp');
        if (resp2) {
          resp2.className = 'tr-empty tr-resp-err';
          resp2.innerHTML = '<div class="tr-resp-banner">⚠ ' + esc('测试接口调用失败：' + msg) + '</div>';
        }
        trSetMeta('#trRespMeta', '请求失败', 'err');
      })
      .then(function () {
        _trSending = false;
        var b2 = $('#trSubmit');
        if (b2) { b2.disabled = false; b2.textContent = '发送测试'; }
      });
  }

  function openTestRunModal(data) {
    var run = (data && data.run) || {}, rev = (data && data.reviewer) || {};
    var raw = trRequestBodyOf(data);
    if (!run.requestUrl && !raw) { toast('该跑次没有记录请求端点与请求体，无法测试', 'warn'); return; }
    _trOriginalBody = trBuildFullBody(data);
    var u = $('#trUrl'); if (u) u.value = run.requestUrl || '';
    var k = $('#trApiKey'); if (k) k.value = '';   // 服务端不下发明文 key，每次手工填，仅内存态
    var ta = $('#trBodyText'); if (ta) ta.value = _trOriginalBody;
    var sub = $('#trSub');
    if (sub) sub.textContent = (rev.name || run.reviewerId || '') + ' · 第' + (run.round || 1) + '轮 · ' + (((run.modelConfig || {}).model) || '');
    trSetMeta('#trRespMeta', '尚未发送', '');
    var resp = $('#trResp'); if (resp) { resp.className = 'tr-empty'; resp.textContent = '等待发送…'; }
    trRenderHeaders();
    trCheckBody();
    $('#testRunModal').classList.add('active');
    if (ta) setTimeout(function () { try { ta.focus(); } catch (e) {} }, 30);
  }

  function initTestRunModal() {
    var m = $('#testRunModal');
    if (!m) return;
    function close() { m.classList.remove('active'); }
    var c = $('#trClose'); if (c) c.addEventListener('click', close);
    m.addEventListener('click', function (e) { if (e.target.id === 'testRunModal') close(); });
    var ta = $('#trBodyText');
    if (ta) ta.addEventListener('input', function () { trCheckBody(); });
    // URL / apiKey 变化 → 实时刷新「实际请求头」预览
    var ue = $('#trUrl'); if (ue) ue.addEventListener('input', trRenderHeaders);
    var ke = $('#trApiKey'); if (ke) ke.addEventListener('input', trRenderHeaders);
    var s = $('#trSubmit'); if (s) s.addEventListener('click', trSubmit);
    var r = $('#trReset');
    if (r) r.addEventListener('click', function () {
      var ta2 = $('#trBodyText'); if (ta2) ta2.value = _trOriginalBody;
      trCheckBody();
      toast('已恢复为本次跑次的原始请求体', 'ok');
    });
    document.addEventListener('keydown', function (e) {
      if (!m.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); close(); }
    });
  }

  // ---------------------------------------------------------- 全屏历史评审记录（时间线）
  function openReviewHistoryModal() {
    if (!_committeeWorkerId) { toast('请先选择员工', 'warn'); return; }
    var body = $('#rhBody');
    if (body) body.innerHTML = '<div class="rh-loading">加载历史评审记录…</div>';
    var sub = $('#rhSub');
    if (sub) sub.textContent = '';
    $('#reviewHistoryModal').classList.add('active');
    api('GET', API_WORKER + '/' + encodeURIComponent(_committeeWorkerId) + '/review-history')
      .then(function (d) { renderReviewHistory(d || {}); })
      .catch(function (e) {
        var b = $('#rhBody');
        if (b) b.innerHTML = '<div class="rh-empty">加载失败：' + esc(e && e.message ? e.message : e) + '</div>';
      });
  }

  // 渲染历史评审记录时间线：每轮 = 用户消息（我发的）+ worker 产出 + 各评审员评语。
  function renderReviewHistory(data) {
    var box = $('#rhBody');
    if (!box) return;
    var rounds = (data && data.rounds) || [];
    var sub = $('#rhSub');
    if (sub) sub.textContent = rounds.length ? ('共 ' + rounds.length + ' 轮评审') : '';
    if (!rounds.length) {
      box.innerHTML = '<div class="rh-empty">该员工暂无评审历史记录</div>';
      return;
    }
    var html = '<div class="rh-timeline">';
    rounds.forEach(function (r, i) {
      html += '<div class="rh-item" data-idx="' + i + '">';
      // —— 轮次头（可点击折叠）——
      html += '<div class="rh-round-head" title="点击折叠/展开">';
      html += '<span class="rh-chevron">' + CARET_SVG + '</span>';
      html += '<span class="rh-round-no">第 ' + (rounds.length - i) + ' 轮</span>';
      if (r.createdAt) html += '<span class="rh-round-time">' + esc(fmtTime(r.createdAt)) + '</span>';
      html += '</div>';
      // —— 轮次内容 ——
      html += '<div class="rh-round-body">';
      // —— 用户消息（我发的）——
      html += '<div class="rh-block user"><div class="rh-block-label">💬 我发的消息</div>';
      var um = (r.userMessage || '').trim();
      html += '<div class="rh-text' + (um ? '' : ' empty') + '">' + (um ? esc(um) : '（无消息内容）') + '</div></div>';
      // —— worker 产出 ——
      html += '<div class="rh-block worker"><div class="rh-block-label">🛠 worker 产出</div>';
      var wo = (r.workerOutput || '').trim();
      html += '<div class="rh-text' + (wo ? '' : ' empty') + '">' + (wo ? esc(wo) : '（无产出内容）') + '</div></div>';
      // —— 评审员评语 ——
      var revs = r.reviewers || [];
      html += '<div class="rh-block revs"><div class="rh-block-label">⚖ 评审员评语（' + revs.length + '）</div>';
      if (!revs.length) {
        html += '<div class="rh-text empty">（本轮无评审员评语）</div>';
      } else {
        revs.forEach(function (rv) {
          html += '<div class="rh-rev-card">';
          html += '<div class="rh-rev-head">';
          html += '<span class="rh-badge mrole ' + cmVerdictClass(rv.decision) + '">' + esc(cmVerdictLabel(rv.decision)) + '</span>';
          html += '<span class="rh-rev-name">' + esc(rv.reviewerName || rv.reviewerId) + '</span>';
          if (rv.reviewerRole) html += '<span class="rh-rev-role">' + esc(rv.reviewerRole) + '</span>';
          if (rv.round) html += '<span class="rh-rev-round">第' + rv.round + '轮</span>';
          html += '</div>';
          var cm = (rv.comments || '').trim();
          if (cm) html += '<div class="rh-rev-comment">' + esc(cm) + '</div>';
          var ev = rv.evidence || [];
          if (ev.length) {
            html += '<div class="rh-rev-ev">';
            ev.forEach(function (e) {
              var loc = (e.file || '') + (e.line ? ':' + String(e.line) : '');
              html += '<div class="rh-rev-ev-item">- <span class="ev-loc">' + esc(loc) + '</span> ' + esc(e.issue || '') + '</div>';
            });
            html += '</div>';
          }
          html += '</div>';
        });
      }
      html += '</div>'; // end revs block
      html += '</div>'; // end rh-round-body
      html += '</div>'; // end rh-item
    });
    html += '</div>'; // end timeline
    box.innerHTML = html;
    // 绑定轮次折叠：点击 rh-round-head 切换本 rh-item 的 .collapsed
    var items = box.querySelectorAll('.rh-item');
    items.forEach(function (item) {
      var head = item.querySelector('.rh-round-head');
      if (head) {
        head.addEventListener('click', function () {
          item.classList.toggle('collapsed');
        });
      }
    });
  }

  function initReviewHistoryModal() {
    function close() { $('#reviewHistoryModal').classList.remove('active'); }
    var c = $('#rhClose'); if (c) c.addEventListener('click', close);
    var m = $('#reviewHistoryModal');
    if (m) m.addEventListener('click', function (e) { if (e.target.id === 'reviewHistoryModal') close(); });
    document.addEventListener('keydown', function (e) {
      if (!m || !m.classList.contains('active')) return;
      if (e.key === 'Escape') { e.preventDefault(); close(); }
    });
  }

  // ---------------------------------------------------------- 后台任务面板（worker 模块）
  // 数据刷新改为服务端事件驱动（见 onStatusDataEvent），不再有前端定时器轮询。

  // 状态 → dock 已有 .mrole.* 配色（assistant=绿/user=蓝/queue=橙/tool=红），不另造样式
  function bgStatusClass(s) {
    switch (s) {
      case 'running': return 'assistant';   // 绿：运行中
      case 'starting': return 'queue';      // 橙：启动中
      case 'done': return 'user';           // 蓝：已退出
      case 'failed': return 'tool';         // 红：失败
      case 'killed': return 'tool';         // 红：被终止
      default: return '';
    }
  }

  function bgFmtDuration(ms) {
    if (!ms || ms < 1000) return (ms || 0) + 'ms';
    var s = Math.floor(ms / 1000);
    if (s < 60) return s + 's';
    var m = Math.floor(s / 60);
    if (m < 60) return m + 'm' + (s % 60) + 's';
    var h = Math.floor(m / 60);
    return h + 'h' + (m % 60) + 'm';
  }

  // 拉取并渲染当前 worker 的后台任务列表
  function loadBackgroundTasks() {
    if (!S.worker) return Promise.resolve();
    var refreshBtn = $('#btnBgTasksRefresh');
    if (refreshBtn) refreshBtn.disabled = false;
    return api('GET', API + '/' + encodeURIComponent(S.worker.id) + '/background-tasks').then(function (data) {
      renderBackgroundTasks((data && data.tasks) || []);
      return data;
    }).catch(function (e) {
      if (e && e.code !== 'NOT_FOUND') toast((e && e.message) || '加载后台任务失败', 'err');
      throw e;
    });
  }

  function renderBackgroundTasks(tasks) {
    var list = $('#bgTaskList'), empty = $('#bgTaskEmpty'), badge = $('#bgTaskBadge');
    if (!list) return;
    // 保存已展开输出的 taskId（polling 重写 DOM 后会丢失展开态）
    var expandedOutTasks = [];
    list.querySelectorAll('.bgt-out').forEach(function (pre) {
      if (!pre.classList.contains('hidden')) {
        var taskId = pre.id.replace('bgt-out-', '');
        if (taskId) expandedOutTasks.push(taskId);
      }
    });
    if (badge) {
      var running = tasks.filter(function (t) { return t.status === 'running'; }).length;
      badge.textContent = tasks.length ? (running ? (running + '/' + tasks.length) : String(tasks.length)) : '';
      badge.classList.toggle('has', tasks.length > 0);
    }
    if (!tasks.length) {
      list.innerHTML = '';
      if (empty) empty.style.display = '';
      return;
    }
    if (empty) empty.style.display = 'none';
    var html = '';
    tasks.forEach(function (t) {
      var portLine = t.port > 0
        ? '<a class="bg-url" href="' + esc(t.url) + '" target="_blank" rel="noopener" title="点击打开 ' + esc(t.url) + '">🌐 ' + esc(t.url) + '</a>'
        : '';
      var dur = t.durationMs > 0 ? bgFmtDuration(t.durationMs) : '';
      html += '<li class="msg-item bg-task" data-task="' + esc(t.id) + '">';
      html += '<div class="mtop">';
      html += '<span class="mrole ' + bgStatusClass(t.status) + '">' + esc(t.status) + '</span>';
      html += '<span class="bgt-name">' + esc(t.name || t.command || t.id) + '</span>';
      if (t.pid > 0) html += '<span class="bgt-pid">PID ' + t.pid + '</span>';
      if (t.port > 0) html += '<span class="bgt-port">:' + t.port + '</span>';
      if (dur) html += '<span class="mtime">' + dur + '</span>';
      html += '</div>';
      html += '<div class="mmeta bgt-cmd">' + esc(t.command) + '</div>';
      if (portLine) html += '<div class="bgt-urlrow">' + portLine + '</div>';
      html += '<div class="mmeta bgt-actions">';
      html += '<button class="btn tiny ghost bgt-output" data-task="' + esc(t.id) + '" title="查看累积输出">🔍 输出</button>';
      if (t.status === 'running' || t.status === 'starting') {
        html += '<button class="btn tiny danger ghost bgt-kill" data-task="' + esc(t.id) + '" title="终止进程">⏹ 停止</button>';
      }
      html += '</div>';
      html += '<pre class="bgt-out hidden" id="bgt-out-' + esc(t.id) + '"></pre>';
      html += '</li>';
    });
    list.innerHTML = html;
    // 恢复已展开输出（重新拉取最新内容并展开）
    expandedOutTasks.forEach(function (taskId) { bgShowOutput(taskId); });
  }

  // 查看任务累积输出（GET .../output），写入对应 <pre> 并切换显隐
  function bgShowOutput(taskId) {
    var pre = document.getElementById('bgt-out-' + taskId);
    if (!pre) return;
    if (!pre.classList.contains('hidden')) { pre.classList.add('hidden'); pre.textContent = ''; return; }
    api('GET', API + '/' + encodeURIComponent(S.worker.id) + '/background-tasks/' + encodeURIComponent(taskId) + '/output')
      .then(function (d) {
        var out = (d && d.output) || '';
        pre.textContent = out || '（暂无输出）';
        pre.classList.remove('hidden');
      })
      .catch(fail);
  }

  // 终止任务（POST .../kill），成功后刷新列表
  function bgKillTask(taskId) {
    api('POST', API + '/' + encodeURIComponent(S.worker.id) + '/background-tasks/' + encodeURIComponent(taskId) + '/kill')
      .then(function () { toast('已发送终止信号', 'ok'); loadBackgroundTasks().catch(function () {}); })
      .catch(fail);
  }

  // 后台任务面板刷新：已由服务端事件驱动（background_tasks 事件 → onStatusDataEvent → loadBackgroundTasks），
  // 仅当后台任务 dock 段展开时拉取，无定时器轮询。

  // ---------------------------------------------------------- 委员会面板滚动同步（轻量，非轮询）
  // 仅注册一次全局滚动监听：#rvList 每次 cmLoadReviewers 渲染会被 innerHTML 重写，
  // 渲染后从 _rvScrollTops['rvList'] 恢复滚动位置，避免事件驱动刷新时跳回顶部。
  // 数据刷新已全部改为服务端事件驱动（见 onStatusDataEvent），此处不再有任何定时器。
  var _committeeScrollBound = false;

  function ensureCommitteeScrollSync() {
    if (_committeeScrollBound) return;
    _committeeScrollBound = true;
    document.addEventListener('scroll', function (e) {
      if (e.target && e.target.id === 'rvList') _rvScrollTops['rvList'] = e.target.scrollTop;
    }, true);
  }

  // ---------------------------------------------------------- 工作室管理弹窗 / 实现者换绑 picker（已移除）
  // 无工作室化后不再有「新建/编辑/删除工作室」入口，评审员直接归属员工（需求第十一节）；
  // 侧栏 #studioList 与换绑 chip 的 HTML 一并删除 → 工作室数据仍可由 by-worker committee 端点取，
  // 但前端不再维护独立列表，也不再换绑执行员工（1:1 映射：执行员工就是当前选中员工）。

  // ---------------------------------------------------------- 左侧模块（合并后仅「员工」）
  var _module = 'workers';

  function switchModule(m) {
    _module = 'workers';
    $('#tsWorkersBtn').classList.toggle('active', true);
    $('#workerList').style.display = 'block';
    var title = document.querySelector('.col-left .session-header-title');
    if (title) title.textContent = '员工';
    var search = $('#workerSearch');
    if (search) { search.placeholder = '搜索worker'; search.value = ''; }
    var wb = document.querySelector('.workbench');
    if (wb) {
      wb.classList.toggle('module-workers', true);
      wb.classList.toggle('module-studios', false);
      wb.classList.toggle('has-review-team', !!S.currentStudio);
    }
    renderChatHeader();
  }
  function clearCommitteePanel() {
    var viewEl = $('#committeeView');
    // 合并后委员会面板是员工模块的常驻 dock 面板，不再存在独立的「工作室视图」——
    // 旧文案「委员会面板仅在工作室视图显示」会让用户以为走错了地方。
    if (viewEl) viewEl.innerHTML = '<div class="empty small">请先在左侧选择一个员工</div>';
    _committeeWorkerId = null;
  }

  // ---------------------------------------------------------- 委员会面板：手动刷新绑定
  // 工作室管理弹窗（#modalStudios）已废弃，不再绑定其保存/删除逻辑（见需求第十一节）。
  function bindCommittee() {
    var viewEl = $('#committeeView');
    if (!viewEl) return;
    // 点击面板空白处手动刷新；不拦截按钮、评审员卡片、审批记录等交互元素。
    viewEl.addEventListener('click', function (e) {
      var t = e.target;
      if (t.closest('button, input, select, textarea, .msg-item, .rv-run-item, .rv-records, a')) return;
      loadCommittee().catch(function () {});
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    mmObserve(); // mermaid 占位图 → 异步换成 dagre 布局（见 mmLoadLib 注释）
    try {
      bind();
      bindCommittee();
      bindLeftResizer();
      bindRightResizer();
      // bindExecPickerTrigger 已移除（实现者换绑 picker 已删除）
      // 执行轨迹「新一轮边界」回调（判据是 node_run 帧自带的 round，与后端 traceRounds 同口径）：
      // 作废当前 live 消息，使新一轮推理/正文落进新气泡；
      // 「第 N / M 轮」分隔由随后到达的 round 帧补发（roundSep）。
      if (window.Trace && window.Trace.setRoundBoundary) {
        window.Trace.setRoundBoundary(function () { S.live = null; });
      }
      setChatEnabled(false);
      renderChatHeader();
      boot(false);
    } catch (e) {
      setConn('offline');
      toast('初始化失败：' + (e && e.message ? e.message : e), 'err');
    }
  });

  // 兜底：任何漏网的 Promise 拒绝转成 toast，避免污染控制台。
  //
  // 注意（P2-2）：Playwright 的 pageerror 只捕获同步未捕获异常，不捕获 unhandledrejection。
  // 所以这条兜底在 e2e 口径下是隐形的——它让用户「看得见提示」，却也让错误源永久消失。
  // 故除 toast 外必须写入诊断缓冲，否则排障时无从追查（__mowenDiag({level:'err'}) 可查）。
  window.addEventListener('unhandledrejection', function (e) {
    if (e && e.preventDefault) e.preventDefault();
    var r = e && e.reason;
    var msg = r && r.message ? r.message : String(r);
    log('err', 'ui', 'unhandledrejection:', msg);
    toast('未处理错误：' + msg, 'err');
  });

  // ============================================================ cmConfirm
  // 通用确认 modal 工具：复用 #cmConfirm 弹窗，避免到处写 confirm/alert。
  //
  // 关键设计：
  // · 自定义 modal（不调浏览器 confirm），与本项目 modal 体系（data-close + capture Esc）一致；
  // · capture 阶段拦截 Esc，避免被全局 bindModals 提前 hidden=true 短路；
  // · 每次 open 前先 close（清理上一次的状态/事件），杜绝重复绑定与事件泄漏；
  // · danger=true 时确认按钮加 .danger 样式并改文案前缀「确认」。
  function cmConfirm(opts) {
    var m = $('#cmConfirm');
    if (!m) { log('warn', 'ui', 'cmConfirm: #cmConfirm 不存在'); return Promise.resolve(false); }
    var title = (opts && opts.title) || '请确认';
    var body = (opts && opts.body) || '';
    var okText = (opts && opts.okText) || '确认';
    var cancelText = (opts && opts.cancelText) || '取消';
    var danger = !!(opts && opts.danger);
    var onOk = (opts && opts.onOk) || null;

    cmConfirmClose(); // 先关一次，清理旧状态

    $('#cmConfirmTitle').textContent = title;
    $('#cmConfirmBody').textContent = body;
    var okBtn = $('#cmConfirmOk');
    okBtn.textContent = danger ? '确认' + (okText === '确认' ? '' : okText) : okText;
    okBtn.classList.toggle('danger', danger);
    var cancelBtn = $('#cmConfirmCancel');
    cancelBtn.textContent = cancelText;

    function done(result) {
      cmConfirmClose();
      if (result && onOk) { try { onOk(); } catch (e) { log('err', 'ui', 'cmConfirm 确认回调异常:', e && e.message); } }
    }

    okBtn._cmHandler = function () { done(true); };
    cancelBtn._cmHandler = function () { done(false); };
    // × 关闭视同取消
    var xBtn = m.querySelector('.x');
    if (xBtn) xBtn._cmHandler = function () { done(false); };
    okBtn.addEventListener('click', okBtn._cmHandler);
    cancelBtn.addEventListener('click', cancelBtn._cmHandler);
    if (xBtn) xBtn.addEventListener('click', xBtn._cmHandler);

    m._cmEscHandler = function (e) {
      if (e.key === 'Escape') {
        e.stopImmediatePropagation();
        e.preventDefault();
        done(false);
      }
    };
    document.addEventListener('keydown', m._cmEscHandler, true);

    m.hidden = false;
    // 焦点放到取消（破坏性操作默认取消更安全）
    setTimeout(function () { cancelBtn.focus(); }, 0);
  }

  function cmConfirmClose() {
    var m = $('#cmConfirm');
    if (!m) return;
    m.hidden = true;
    if (m._cmEscHandler) {
      document.removeEventListener('keydown', m._cmEscHandler, true);
      m._cmEscHandler = null;
    }
    var okBtn = $('#cmConfirmOk');
    var cancelBtn = $('#cmConfirmCancel');
    var xBtn = m.querySelector('.x');
    if (okBtn && okBtn._cmHandler) okBtn.removeEventListener('click', okBtn._cmHandler);
    if (cancelBtn && cancelBtn._cmHandler) cancelBtn.removeEventListener('click', cancelBtn._cmHandler);
    if (xBtn && xBtn._cmHandler) xBtn.removeEventListener('click', xBtn._cmHandler);
    if (okBtn) okBtn._cmHandler = null;
    if (cancelBtn) cancelBtn._cmHandler = null;
    if (xBtn) xBtn._cmHandler = null;
  }

  // ============================================================ 评审员：自动生成 / 清空

  // cmAutoGenerating 控制「自动生成评审员」按钮的全局 loading 态。
  // 因为 committee panel 每 2.5s polling 会重绘整个 DOM，按钮必须在渲染时就根据
  // 该标志输出 loading 样式，否则请求过程中会被 polling 刷回初始态。
  var cmAutoGenerating = false;

  // cmAutoGenerateReviewers 调后端 LLM（function calling）按绑定员工人设推荐 3 个互补评审员。
  // 全程 loading 态包裹按钮，避免双击重复触发；polling 重绘也会保持该态。
  // 错误处理走专属分支（不调全局 fail），避免 MODEL_NOT_CONFIGURED 时自动弹出
  // 「全局默认模型」窗 —— 该窗与本流程无关（评审员直接用绑定 worker 模型，不应让用户去配全局默认）。
  function cmAutoGenerateReviewers() {
    var sid = _committeeWorkerId;
    if (!sid) { toast('请先选择员工', 'err'); return; }
    if (cmAutoGenerating) return;
    cmAutoGenerating = true;
    // 只更新按钮为 loading 态，不要调用无参 renderCommittee()——那会因 view 缺失
    // 把整个面板清空成黑屏。polling 后续重绘会保持 loading。
    var btn = $('#btnReviewerAuto');
    if (btn) {
      btn.disabled = true;
      btn.classList.add('btn-loading');
      btn.textContent = '生成中…';
    }
    api('POST', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers/auto-generate', null)
      .then(function (data) {
        var created = (data && data.created) || [];
        var failed = (data && data.failed) || [];
        var cleared = (data && data.cleared) || 0;
        var lines = [];
        if (cleared > 0) {
          lines.push('已清空 ' + cleared + ' 名原评审员，成功 ' + created.length + ' / 失败 ' + failed.length);
        } else {
          lines.push('成功 ' + created.length + ' / 失败 ' + failed.length);
        }
        if (created.length) {
          lines.push('新建：' + created.map(function (c) { return c.name + '（' + c.role + '）'; }).join('、'));
        }
        if (failed.length) {
          lines.push('失败：' + failed.map(function (f) { return (f.name || '?') + '（' + f.reason + '）'; }).join('、'));
        }
        if (data && data.modelName) {
          lines.push('（模型：' + (data.modelProvider || '?') + ' / ' + data.modelName + '）');
        }
        toast(lines.join('\n'), failed.length ? 'warn' : 'ok');
        // 自动生成完成后服务端会下发 reviewers 事件并携带 payload 刷新面板，不再主动 GET。
      })
      .catch(function (e) {
        // 专属错误分支：MODEL_NOT_CONFIGURED → 提示去给执行员工配模型（不是全局默认）；
        // 后端响应 message 已带「执行员工=名字/ID + provider」上下文，照原样显示。
        // 其它错误给通用提示，绝不打开 #modalModel 干扰用户。
        toast('自动生成评审员失败：' + (e && e.message ? e.message : '未知错误'), 'err');
      })
      .then(function () {
        cmAutoGenerating = false;
        renderCommittee();
      });
  }

  // cmClearReviewersConfirm 弹自定义确认 modal，确认后调 DELETE 清空。
  // 预拉列表失败也用通用 body 弹（不能因为读不到数量就完全不弹——用户已经点按钮了）。
  function cmClearReviewersConfirm() {
    var sid = _committeeWorkerId;
    if (!sid) { toast('请先选择员工', 'err'); return; }
    var btn = $('#btnReviewerClear');
    if (btn) btn.disabled = true;
    var genericBody = '将清空本员工的全部评审员（评审员本体删除，不再归属该员工）。\n\n' +
      '· 历史评审记录保留在系统内（审计可追溯）。\n' +
      '· 此操作不可撤销。';
    var showConfirm = function (n) {
      var body = n === 0
        ? '本员工当前没有评审员，无需清空。'
        : genericBody.replace('将清空本员工的全部评审员', '将清空本员工的全部 ' + n + ' 名评审员');
      if (n === 0) { toast(body, 'warn'); if (btn) btn.disabled = false; return; }
      cmConfirm({
        title: '确认清空评审员',
        body: body,
        danger: true,
        okText: '清空',
        onOk: function () { cmClearReviewersExec(sid); }
      });
      if (btn) btn.disabled = false;
    };
    api('GET', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers', null)
      .then(function (list) { showConfirm(Array.isArray(list) ? list.length : 0); })
      .catch(function () { showConfirm(-1); }); // -1 → 用通用 body（不显示具体数量）
  }

  function cmClearReviewersExec(sid) {
    var btn = $('#btnReviewerClear');
    if (btn) btn.disabled = true;
    api('DELETE', API_WORKER + '/' + encodeURIComponent(sid) + '/reviewers', null)
      .then(function (data) {
        toast('已清空 ' + (data && data.deleted != null ? data.deleted : 0) + ' 名评审员', 'ok');
        // 清空完成后服务端会下发 reviewers 事件并携带 payload 刷新面板，不再主动 GET。
      })
      .catch(fail)
      .then(function () { if (btn) btn.disabled = false; });
  }

  // 测试用 hook：暴露给 e2e 验证使用，不影响生产逻辑
  if (typeof window !== 'undefined') {
    window.__mowen_test = {
      renderMessage: renderMessage,
      copyMessageWithImages: copyMessageWithImages,
      uploadFiles: uploadFiles,
      getS: function () { return S; },
      roundSep: roundSep,
      onEventFrame: onEventFrame,  // e2e：注入 node_run/edge_taken 帧必须走这里（含 live 挂载复位判定）
      toolStart: toolStart,
      toolEnd: toolEnd,
      flushPendingToolFrames: flushPendingToolFrames
    };
  }

  // 暴露给 agentloop.js（worker agent loop 画布脚本，reflection.js 的 1:1 镜像）复用的全局辅助。
  // 注意：删除反思图模块时，原 reflection.js 同款 window.* 暴露 block 被一并移除；
  // agentloop.js 仍依赖以下全局，故在此恢复暴露（不含反思专属的 rfWorkerCtl）。
  if (typeof window !== 'undefined') {
    window.api = api;
    window.esc = esc;
    window.toast = toast;
    window.fail = fail;
    window.cmField = cmField;
    window.API_WORKER = API_WORKER;
    window.selectWorker = selectWorker;
  }
})();
