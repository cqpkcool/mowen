  // ==================================================== 围栏代码块工具条（复制 / 下载）
  //
  // md() 给每个 ``` 围栏铺一层 .md-code，右上角悬停出「复制 / 下载」。聊天气泡和 md 文件
  // 全屏预览共用同一个渲染器，所以两处一起有，不必各挂一套。
  //
  // 为什么用文档级委托：md() 返回的是 HTML 字符串，流式期间每个合并帧都拿 innerHTML 重画
  // 整条气泡，绑在按钮上的监听会被反复建了又丢。
  //
  // 为什么按钮不带代码原文：复制/下载都从同级 <code> 的 textContent 现取——浏览器已经把
  // 实体还原成原字符。再往 data-* 里塞一份转义文本，只是多一个会漂移的口径。

  /** 工具条按钮的唯一出口：class 与 data-code-act 一起出，别处不许再手拼这个形状。 */
  function codeToolBtn(act, label) {
    return '<button type="button" class="md-code-btn" data-code-act="' + act + '">' + label + '</button>';
  }

  // data-lang → 下载文件后缀。认不出的一律 .txt：宁可后缀丑，也不要造出打不开的文件。
  var CODE_EXT = {
    bash: 'sh', c: 'c', cpp: 'cpp', css: 'css', go: 'go', html: 'html', ini: 'ini',
    java: 'java', javascript: 'js', json: 'json', jsx: 'jsx', kotlin: 'kt', less: 'less',
    lua: 'lua', md: 'md', python: 'py', rust: 'rs', scss: 'scss', sh: 'sh', shell: 'sh',
    sql: 'sql', toml: 'toml', ts: 'ts', tsx: 'tsx', typescript: 'ts', xml: 'xml',
    yaml: 'yml', yml: 'yml', zsh: 'sh'
  };

  /** 把代码块存成文件下载：纯前端 Blob，不经过服务端。 */
  function downloadCodeBlock(code) {
    var pre = code.parentNode;
    var lang = String((pre && pre.getAttribute('data-lang')) || '').toLowerCase();
    var a = document.createElement('a');
    a.href = URL.createObjectURL(new Blob([code.textContent || ''], { type: 'text/plain;charset=utf-8' }));
    a.download = 'code.' + (CODE_EXT[lang] || 'txt');
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    // 不能当场 revoke：部分浏览器此刻还没开始传，URL 已失效
    setTimeout(function () { URL.revokeObjectURL(a.href); }, 4000);
  }

  document.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('.md-code-btn') : null;
    if (!btn) return;
    var box = btn.closest('.md-code');
    var code = box && box.querySelector('pre.md-pre > code');
    if (!code) return;
    var act = btn.getAttribute('data-code-act');
    if (act === 'copy') {
      copyTextWithHint(code.textContent || '', btn);
    } else if (act === 'download') {
      try {
        downloadCodeBlock(code);
        showCopyTip(btn, '已下载');
      } catch (err) {
        showCopyTip(btn, '下载失败');
        log('warn', 'code', '下载代码块失败:', err && err.message);
      }
    }
  });
