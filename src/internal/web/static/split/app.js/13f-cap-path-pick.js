  // ── 工具测试表单的路径字段：右侧「选择」按钮（根目录 = 当前 worker 工作目录）────
  //
  // 判据按**词元**判，不逐个键名枚举：工具的 JSON schema 没有「这是路径」的显式标记，键名是
  // 唯一线索，而这一族只会越来越长（img_path / images_dir / file_paths / data_yaml / out …）。
  // 逐个枚举的代价是 2026-10-31 那版真机反馈——yolo_detect 的 image_path、yolo_dataset 的
  // images_dir 一格按钮都没有，而 read_file 的 target_file 有：同一张表单上两种待遇。
  //
  // 只认无歧义的词元：目录词 dir(s)/directory/directories/folder(s)/root，
  // 文件词 path(s)/file(s)/filename(s)/image(s)/img(s)/filepath/yaml/out。
  // 先判目录再判文件（images_dir 是目录，不是「一张图片」）。
  // 通用的 input/output/source/target/dest 不进表——output_mode 这种非路径键会中招；
  // 真实 schema 里它们总是与 path/dir 同现（input_path / output_dir），不需要单独兜。
  // 剩下几枚**同键不同义**的按工具点名（见 capPathKind 里的特判）。

  /** 键名 → 词元（camelCase 与下划线两种写法都拆开）。 */
  function capTokens(key) {
    return String(key || '')
      .replace(/([a-z0-9])([A-Z])/g, '$1_$2')
      .toLowerCase()
      .split(/_+/)
      .filter(Boolean);
  }

  var CAP_DIR_TOKENS = { dir: 1, dirs: 1, directory: 1, directories: 1, folder: 1, folders: 1, root: 1 };
  var CAP_FILE_TOKENS = {
    path: 1, paths: 1, filepath: 1, file: 1, files: 1, filename: 1, filenames: 1,
    image: 1, images: 1, img: 1, imgs: 1, yaml: 1, out: 1
  };

  /** 键名 → 'file' / 'dir'；判不出来返回 ''（不挂按钮）。 */
  function capPathKind(key, toolName) {
    var k = String(key || '');
    var t = String(toolName || '').toLowerCase();
    // 同键不同义：值域不是路径的那个工具里，这枚键不挂按钮（render_resume 的 template 是模板 id）。
    if (/^template$/i.test(k)) return /^(word_apply_template|desktop_find)$/i.test(t) ? 'file' : '';
    if (/^target$/i.test(k)) return 'file';
    if (/^model$/i.test(k)) return t === 'yolo_train' ? 'file' : '';
    if (/^data$/i.test(k)) return t === 'render_resume' ? 'file' : '';
    // grep 的 path 是在哪搜（目录）；create_dirs 的 paths 是目录清单，create_files 的是文件清单。
    if (/^path$/i.test(k) && t === 'grep') return 'dir';
    if (/^paths$/i.test(k) && t.indexOf('create_dirs') >= 0) return 'dir';
    var toks = capTokens(k);
    var i;
    for (i = 0; i < toks.length; i++) if (CAP_DIR_TOKENS[toks[i]]) return 'dir';
    for (i = 0; i < toks.length; i++) if (CAP_FILE_TOKENS[toks[i]]) return 'file';
    return '';
  }

  /** 当前工具测试所属 worker 的工作目录（绝对路径）；没有 worker 时回 '' → 选择器落全局工作区。 */
  function capWorkerRoot() {
    var wid = capWorkerId || '';
    if (!wid) return Promise.resolve('');
    return api('GET', API + '/' + encodeURIComponent(wid) + '/workspace')
      .then(function (d) { return (d && d.dir) || ''; })
      .catch(function () { return ''; });
  }

  /** 包一层「控件 + 选择按钮」；isArray=true 时选中的那一枚追加进 JSON 数组而不是覆盖。 */
  function capWrapPath(input, key, kind, isArray) {
    var row = el('div', 'ct-field-row' + (isArray ? ' rows' : ''));
    row.appendChild(input);
    var btn = el('button', 'btn tiny ghost ct-path-pick', kind === 'file' ? '选择文件' : '选择目录');
    btn.type = 'button';
    btn.setAttribute('data-path-pick', key);
    btn.addEventListener('click', function () {
      var cur = String(input.value || '').trim();
      // 相对值（test_dir/input.txt）不当起点：它在 worker 工作目录下未必存在，交给 root 兜住。
      var initial = /^([a-zA-Z]:[\\/]|[\\/])/.test(cur) ? cur : '';
      capWorkerRoot().then(function (root) {
        DirPicker.open(initial, function (picked) {
          if (isArray) capAppendPath(input, picked);
          else {
            input.value = picked;
            input.dispatchEvent(new Event('input', { bubbles: true }));
          }
        }, { mode: kind, root: root });
      });
    });
    row.appendChild(btn);
    return row;
  }

  /** 把选中路径追加进数组文本域（保持 JSON 形状；input 事件照常驱动 form → json 同步）。 */
  function capAppendPath(input, picked) {
    var arr;
    try { arr = JSON.parse(String(input.value || '[]')); } catch (e) { arr = []; }
    if (!Array.isArray(arr)) arr = [];
    arr.push(picked);
    input.value = JSON.stringify(arr, null, 2);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  }
