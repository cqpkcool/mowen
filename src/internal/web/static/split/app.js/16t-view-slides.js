  // ═══════════════════════════════════════════════════════════════
  // 16t-view-slides.js — 幻灯片 / 放映族
  //
  // 语义抄参考项目 main.rs:3545/3652（新建/删除幻灯片）、main.rs:3672（隐藏）、
  // ImpressRibbonSlideShow（参考项目自己是空壳，这里做成真能翻页的放映层）。
  // Esc 只收放映不带走整窗——与办公窗 15f 那条裁定同一口径。
  // ═══════════════════════════════════════════════════════════════

  /** 新建 / 隐藏 / 重置 / 编号 / 大小：改的是屏上这一叠幻灯片，不写文件。 */
  function ovSlide(panel, kind, key, op) {
    var stage = ovQ(panel, '.pv-stage');
    var slides = ovQA(panel, '.pv-stage .pv-slide');
    if (!stage || !slides.length) { ovNote(panel, kind, '当前没有可操作的幻灯片', true); return true; }
    var cur = slides.filter(function (s) { return s.classList.contains('pv-current'); })[0] || slides[0];
    if (op === 'new') {
      var clone = cur.cloneNode(true);
      clone.classList.remove('pv-current');
      clone.setAttribute('data-pv-n', String(slides.length + 1));
      ovQA(clone, '.pv-text, .pv-para, .pv-ph').forEach(function (t) { t.textContent = ''; });
      // 克隆出来的这一张不能带走原张上预览内插的对象与动画——那是「重复上一张的内容」，不是「复制版式」。
      ovQA(clone, '.ov-obj, .ov-ins-tbl').forEach(function (t) { t.parentNode.removeChild(t); });
      (ovQ(panel, '.pv-deck-holder') || stage).appendChild(clone);
      var thumbs = ovQ(panel, '.pv-thumbs');
      if (thumbs) {
        var it = el('div', 'pv-thumb');
        it.setAttribute('data-pv-go', String(slides.length + 1));
        it.appendChild(el('span', 'pv-thumb-no', String(slides.length + 1)));
        var paper = el('div', 'pv-thumb-paper');
        paper.appendChild(clone.cloneNode(true));
        it.appendChild(paper);
        thumbs.appendChild(it);
      }
      var realSt = (typeof pvStates !== 'undefined') ? pvStates[key] : null;
      if (realSt) { realSt.slides = slides.length + 1; pvSelect(realSt, slides.length + 1); }
      ovNote(panel, kind, '预览内新建一张空白幻灯片（不写入文件）');
    } else if (op === 'hide') {
      cur.classList.toggle('ov-slide-hidden');
      ovNote(panel, kind, cur.classList.contains('ov-slide-hidden') ? '预览内已隐藏这一张（不写入文件）' : '已取消隐藏');
    } else if (op === 'reset') {
      // 「重置」的主语是这一张上预览内加出来的东西：插的对象、套的格式、加的动画。
      var gone = ovQA(cur, '.ov-obj, .ov-ins-tbl').length;
      ovQA(cur, '.ov-obj, .ov-ins-tbl').forEach(function (n) { n.parentNode.removeChild(n); });
      ovQA(cur, '.pv-text, .pv-para, .pv-ph, .pv-td').forEach(function (n) {
        n.classList.remove('ov-fmt', 'ov-anim-on', 'ov-anim-run');
        n.removeAttribute('data-ov-anim'); n.removeAttribute('data-ov-anim-name');
      });
      if (typeof pvSyncThumb === 'function') pvSyncThumb(panel);
      ovNote(panel, kind, '预览内已重置这一张：收掉 ' + gone + ' 枚插入的对象与全部临时标记（不写入文件）');
    } else if (op === 'number') {
      cur.classList.toggle('ov-slide-number');
      ovNote(panel, kind, cur.classList.contains('ov-slide-number') ? '已显示幻灯片编号' : '已隐藏幻灯片编号');
    } else if (op === 'size') {
      panel.classList.toggle('ov-slide-wide');
      ovNote(panel, kind, panel.classList.contains('ov-slide-wide') ? '已切宽屏比例（预览内）' : '已还原 16:9');
    }
    return true;
  }

  /** 收放映层：只摘这一层，别动下面那张预览面板。 */
  function ovShowClose(panel) {
    var layer = ovQ(panel, '.ov-show');
    if (layer) layer.parentNode.removeChild(layer);
    document.removeEventListener('keydown', panel._ovShowKey);
    panel._ovShowKey = null;
  }

  /** 放映：全屏逐张翻页，方向键 / 点击 / Esc，参考项目只是空壳这里做真。 */
  function ovShow(panel, kind, st, from) {
    var existing = ovQ(panel, '.ov-show');
    if (existing) { ovShowClose(panel); return true; }
    var slides = ovQA(panel, '.pv-stage .pv-slide');
    if (!slides.length) slides = ovQA(panel, '.dv-paper');
    if (!slides.length) { ovNote(panel, kind, '没有可放映的页面', true); return true; }
    var at = 0, i;
    if (from !== 'first') {
      for (i = 0; i < slides.length; i++) {
        if (slides[i].classList.contains('pv-current')) { at = i; break; }
      }
    }
    var layer = el('div', 'ov-show');
    var box = el('div', 'ov-show-box');
    var bar = el('div', 'ov-show-bar');
    var no = el('span', 'ov-show-no', '');
    var close = el('button', 'ov-show-close', '× 退出放映 (Esc)');
    close.type = 'button';
    bar.appendChild(no); bar.appendChild(close);
    layer.appendChild(box); layer.appendChild(bar);
    panel.appendChild(layer);
    var draw = function () {
      box.innerHTML = '';
      var c = slides[at].cloneNode(true);
      c.classList.add('ov-show-page');
      c.classList.remove('pv-current');
      box.appendChild(c);
      no.textContent = (at + 1) + ' / ' + slides.length;
    };
    var step = function (d) { at = (at + d + slides.length) % slides.length; draw(); };
    var onKey = function (e) {
      if (e.key === 'Escape') { ovShowClose(panel); e.stopPropagation(); }
      else if (e.key === 'ArrowRight' || e.key === 'PageDown' || e.key === ' ') { step(1); e.preventDefault(); }
      else if (e.key === 'ArrowLeft' || e.key === 'PageUp') { step(-1); e.preventDefault(); }
    };
    panel._ovShowKey = onKey;
    document.addEventListener('keydown', onKey, true);
    layer.addEventListener('click', function (e) {
      if (e.target === close || close.contains(e.target)) ovShowClose(panel);
      else step(1);
    });
    draw();
    ovNote(panel, kind, '放映中：← → 翻页，Esc 退出');
    return true;
  }
