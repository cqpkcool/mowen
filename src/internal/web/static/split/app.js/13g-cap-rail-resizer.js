// ── 能力自检左栏的拖动条（2026-10-31）：形状照知识库管理面板 .kbmp-shell 那根────
// 2026-10-31 外提成独立分片：13 当时 1,017 行，顶破了仓库那道 1,000 行体量围栏；
// 这枚只碰 .ct-layout 上的 --ct-rail-w 与 #ctRailResizer 两处，与 13 的树/表单无共用状态。
// 调用点仍在 13 的 initCapabilityTestModal 里（分片按名拼接，函数声明同处一个作用域）。

  /** 左栏拖动条（2026-10-31 用户裁定，形状照知识库管理面板 .kbmp-shell）：拖动只写
   *  .ct-layout 上的 --ct-rail-w，栏宽只有这一个出处。MIN 290 = 四枚按内容定宽的页签
   *  连间距连条内距排成一行所需的宽度（实测 287，留 3px 余量）；MAX 480 再宽右栏的
   *  参数表单就没地方了。 */
  function bindCtRailResizer() {
    var body = document.querySelector('#capabilityTestModal .ct-layout');
    var bar = $('#ctRailResizer');
    var pane = body && body.querySelector('.ct-sidebar');
    if (!body || !bar || !pane) return;
    var MIN = 290, MAX = 480;
    bar.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var left = pane.getBoundingClientRect().left;
      function move(ev) {
        var w = Math.round(ev.clientX - left);
        if (w < MIN) w = MIN; else if (w > MAX) w = MAX;
        body.style.setProperty('--ct-rail-w', w + 'px');
      }
      function up() {
        bar.classList.remove('dragging');
        window.removeEventListener('mousemove', move);
        window.removeEventListener('mouseup', up);
      }
      bar.classList.add('dragging');
      window.addEventListener('mousemove', move);
      window.addEventListener('mouseup', up);
    });
  }
