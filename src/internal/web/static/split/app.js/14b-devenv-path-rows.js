  // ── 开发环境·工具链路径（固定 5 行「标签 + 输入框 + 选择文件」）────────────────
  //
  // 2026-10-31 用户裁定：凡是录入路径的地方，右侧都要有选择按钮。原来这 5 个 key 合并成一个
  // 「名称: 路径」多行文本控件——一列文本里放不下按钮，名称只能靠用户手写、还得按名称反解析。
  // 改成固定 5 行后名称成了行标签：保存时不再有「无法识别的行」这种半残输入，识别失败整族消失。
  var DEVENV_PATH_FIELDS = [
    { key: 'mavenPath', label: 'Maven' },
    { key: 'goPath', label: 'Go' },
    { key: 'pythonPath', label: 'Python' },
    { key: 'javaPath', label: 'Java' },
    { key: 'nodePath', label: 'Node.js' }
  ];
  // schema 过滤仍要这份集合（这 5 键由行式控件管，不再由 renderConfigFields 渲染）。
  var DEVENV_PATH_KEY_SET = { mavenPath: 1, goPath: 1, pythonPath: 1, javaPath: 1, nodePath: 1 };

  /** 渲染（首次）或回填（之后）5 行；宿主是 index.html 的 #devEnvPaths div。 */
  function fillDevEnvRows(paths) {
    var host = $('#devEnvPaths');
    if (!host) return;
    paths = paths || {};
    if (!host.querySelector('[data-devenv-key]')) {
      host.innerHTML = '';
      DEVENV_PATH_FIELDS.forEach(function (f) {
        var row = el('div', 'devenv-row');
        row.appendChild(el('span', 'devenv-label', f.label));
        var inp = el('input', 'input');
        inp.type = 'text';
        inp.setAttribute('data-devenv-key', f.key);
        inp.placeholder = '留空表示这台机器上不配这个工具链';
        row.appendChild(inp);
        var btn = el('button', 'btn tiny ghost', '选择文件');
        btn.type = 'button';
        btn.setAttribute('data-devenv-pick', f.key);
        btn.addEventListener('click', function () {
          var cur = String(inp.value || '').trim();
          var initial = /^([a-zA-Z]:[\\/]|[\\/])/.test(cur) ? cur : '';
          DirPicker.open(initial, function (picked) {
            inp.value = picked;
            inp.dispatchEvent(new Event('input', { bubbles: true }));
          }, { mode: 'file', title: '选择 ' + f.label });
        });
        row.appendChild(btn);
        host.appendChild(row);
      });
    }
    DEVENV_PATH_FIELDS.forEach(function (f) {
      var inp = host.querySelector('[data-devenv-key="' + f.key + '"]');
      if (inp) inp.value = (paths[f.key] == null) ? '' : String(paths[f.key]);
    });
  }

  /** 读 5 行现值 → { mavenPath: ..., goPath: ... }（空串照收：留空＝这台机器不配它）。 */
  function collectDevEnvPaths() {
    var out = {};
    DEVENV_PATH_FIELDS.forEach(function (f) {
      var inp = document.querySelector('#devEnvPaths [data-devenv-key="' + f.key + '"]');
      out[f.key] = inp ? inp.value.trim() : '';
    });
    return out;
  }
