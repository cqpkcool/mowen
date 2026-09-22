// e2e「工作量上界」通道 —— 把「前端卡不卡」变成可断言的红/绿。
//
// 为什么必须自建这一条通道（本项目踩过的坑）：
//   性能优化天生无法证明。断言「气泡出现了」「拖拽后告警对了」都是**功能**断言，
//   把每 token 全量重写改成增量追加，功能断言一句都不会红 —— 于是「优化」可以是
//   纯注释，可以是反向劣化，测试照样 PASS。要么有工作量通道，要么就别声称优化过。
//
// 两条先实测出来的结论（否则上界会定得像随手挑的）：
//   1) 无头 Chrome 的 rAF 不限帧：实机 1.6s 内跑了 479 帧（≈300fps），比 token 到达速率
//      还快。所以「改成每帧合并一次」在这里根本不构成节省，任何以帧数为分母的上界都会
//      把「每 token 一次」和「每帧一次」判成同形。分母只能用 token 数（由假模型如实上报，
//      见 fake_llm_burst.js 的 /__stats）。
//   2) 但总量也不能直接当判据：ChatScroll 的被动 scroll 回调每帧读一次几何是它的本职工作
//      （发生在帧生命周期内，不触发强制同步布局）。所以几何读取必须**按调用点归因**，
//      只把「每 token 热路径入口直接造成的读取」计入预算。归因靠栈帧函数名，见下。
//
// 采集方式：document_start 用 addInitScript 包住 DOM 原型上那些「每调用一次就是一份真实
// 开销」的口子，按桶计数：
//   · Element.prototype 的 scrollHeight/clientHeight/scrollTop…  → 强制回流读取（带调用链）
//   · Node.textContent / Element.innerHTML 的 getter 与 setter   → 全量重写次数与字符数
//   · querySelector(All) 按选择器前缀分桶                        → 画布节点逐条查找次数
// 时间通道用常驻 rAF 帧间隔采样（帧间隔就是主线程被占住的直接证据）。
// PerformanceObserver('longtask') 在无头里实测恒不产出条目（count 一直是 0），故不用它。
//
// 每条通道都必须在套件里先过一次「人为制造已知开销 → 读数如实跟上」的对照断言，
// 因为守卫自己静默失明时，所有上界会集体绿得干净（本项目的既有教训）。
//
// 第六段（流式上屏峰值）是 M7 变异逼出来的必需通道：整轮收尾 finishLive 会用服务端 history
// 整帧重渲染，所以「轮末 DOM 里有多少字」根本证明不了「流式过程画没画」。删掉每 token 上屏
// 那一行，只看轮末 DOM 的断言照样绿 —— 峰值采样在传输层收到 done 帧的时刻封口，只算之前。
//
// 用法：
//   const UB = require('./lib/ui_budget.js');
//   const browser = await H.launch();
//   const { page } = await H.openApp(browser, BASE, WID, { init: p => UB.install(p) });
//   await UB.trackChatBody(page);           // 把 #chatBody 登记进几何计数
//   await UB.reset(page);
//   await UB.startPeak(page);               // 发送前打开峰值采样（当场记基线）
//   ... 触发一段流式 ...
//   const s = await UB.snapshot(page);      // { geom, chain, dom, read, app, qs, sse, peak, frames, maxGap }

// ───────────────────────────────────────────── 页内采集器（自包含，勿引用外部变量）
function ubInit() {
  var W = window;
  if (W.__UBS) return;
  var S = {
    geom: {},    // '元素名.属性' -> 次数（含 xxxSet，代表写 scrollTop 这类同样触发回流的口子）
    chain: {},   // '属性' -> { 'f1<f2<f3' -> 次数 }：把读取归因到真正的调用点
    dom: {},     // '桶.prop' -> { calls, chars }
    read: {},    // '桶.prop' -> 次数（读整段文本同样是 O(n) 开销，必须和写入分开算）
    app: {},     // '桶.appendChild' -> { calls, chars }：增量追加式写入
    qs: {},      // '方法 选择器前缀' -> 次数
    sse: {},     // 帧名 -> 浏览器实际收到的帧数（在传输层数，与产品代码无关，用作上界的分母）
    doneAt: 0,   // 本轮 done 帧到达传输层的时刻（performance.now）：给 peak 采样封口用
    peak: 0,     // 流式期间（done 之前）#chatBody .rtext 相对基线的字数增量峰值
    base: 0,     // 本轮开始时的 .rtext 字数基线
    peakOn: false,
    frames: 0,
    maxGap: 0,
    last: 0,
    initErr: ''
  };
  W.__UBS = S;

  var names = new WeakMap();
  W.__UBTRACK = function (name, el) { if (el) names.set(el, name); };

  // #chatBody 里全部推理正文的字数合计。刻意走 TreeWalker 的 node.data：那些被包的口子
  //（textContent getter）一个都不碰，否则「每 25ms 采一次样」会自己把「整段读取次数」这条
  // 上界撑起来 —— 采集器绝不能成为被测的开销。
  function rtextLen() {
    var list = document.querySelectorAll('#chatBody .rtext');
    var tot = 0;
    for (var i = 0; i < list.length; i++) {
      var w = document.createTreeWalker(list[i], NodeFilter.SHOW_TEXT, null);
      for (var n = w.nextNode(); n; n = w.nextNode()) tot += n.data.length;
    }
    return tot;
  }

  function bump(o, k) { o[k] = (o[k] || 0) + 1; }
  function bumpW(o, k, n) { var e = o[k] || (o[k] = { calls: 0, chars: 0 }); e.calls++; e.chars += n; }

  // 取调用链上的函数名（跳过采集器自己的帧）。只要函数名，不要行号：
  // 行号会随每次前端改动漂移，而「谁读了这个几何量」这件事与行号无关。
  // V8 给对象方法的名字带 'Object.' 前缀（如 Object.distFromBottom），统一剥掉，
  // 让归因键只由职责名组成。
  var SELF_FRAMES = { callerChain: 1, ubInit: 1, get: 1, set: 1, value: 1 };
  function callerChain() {
    var st = '';
    try { st = new Error().stack || ''; } catch (e) { return '?'; }
    var parts = st.split('\n');
    var fns = [];
    for (var i = 0; i < parts.length && fns.length < 4; i++) {
      var m = /at\s+([\w$.<>]+)\s*\(/.exec(parts[i]);
      var nm = m ? m[1] : '';
      if (nm.indexOf('Object.') === 0) nm = nm.slice(7);
      if (nm.indexOf('window.') === 0) nm = nm.slice(7);
      if (!nm || SELF_FRAMES[nm]) continue;
      fns.push(nm);
    }
    return fns.join('<') || '?';
  }

  try {
    // ── 1) 几何读取：只统计登记过的元素。读 scrollHeight/clientHeight/scrollTop 会强制
    //    同步布局（reflow），正是「每 token 滚动一次」这类卡顿的代价所在。
    var EP = Element.prototype;
    var GEOM = ['scrollHeight', 'clientHeight', 'clientWidth', 'scrollWidth', 'scrollTop'];
    for (var gi = 0; gi < GEOM.length; gi++) {
      (function (p) {
        var d = Object.getOwnPropertyDescriptor(EP, p);
        if (!d || !d.get) return;
        var og = d.get, os = d.set;
        var acc = {
          configurable: true, enumerable: d.enumerable,
          get: function () {
            var n = names.get(this);
            if (n) {
              bump(S.geom, n + '.' + p);
              var c = S.chain[p] || (S.chain[p] = {});
              bump(c, callerChain());
            }
            return og.call(this);
          }
        };
        if (os) {
          acc.set = function (v) {
            var n = names.get(this);
            if (n) {
              bump(S.geom, n + '.' + p + 'Set');
              var c = S.chain[p + 'Set'] || (S.chain[p + 'Set'] = {});
              bump(c, callerChain());
            }
            return os.call(this, v);
          };
        }
        Object.defineProperty(EP, p, acc);
      })(GEOM[gi]);
    }

    // ── 2) 整段文本的读与写。二者都是 O(当前长度) 的全量操作：
    //    「每收到一个 token 就把整条消息重写一遍」= O(n²)，正是这里要拦住的模式。
    function bucket(el) {
      if (!el || el.nodeType !== 1) return null;
      var c = el.classList;
      if (!c) return null;
      if (c.contains('rtext')) return 'rtext';         // 推理过程正文（J② 的路径）
      if (c.contains('tool-label')) return 'rlabel';   // 推理折叠行的摘要标题
      if (c.contains('bubble')) return 'bubble';       // 回复气泡
      if (c.contains('tmsg')) return 'tmsg';
      return null;
    }
    var TXT = [['textContent', Node.prototype], ['innerHTML', Element.prototype]];
    for (var ti = 0; ti < TXT.length; ti++) {
      (function (p, proto) {
        var d = Object.getOwnPropertyDescriptor(proto, p);
        if (!d || !d.get) return;
        var og = d.get, os = d.set;
        Object.defineProperty(proto, p, {
          configurable: true, enumerable: d.enumerable,
          get: function () {
            var b = bucket(this);
            if (b) bump(S.read, b + '.' + p);
            return og.call(this);
          },
          set: function (v) {
            var b = bucket(this);
            if (b) bumpW(S.dom, b + '.' + p, String(v == null ? '' : v).length);
            return os.call(this, v);
          }
        });
      })(TXT[ti][0], TXT[ti][1]);
    }

    // ── 2b) 追加式写入也要计量，否则「改成增量追加」会让上面那条整段重写上界**空洞地通过**
    //    （一次整段写都没有 ⇒ 读数 0 ⇒ 永远 ≤ 上界 = 假绿）。追加是 O(delta)，本身是正确算法，
    //    所以它的上界系数允许到 1.0×token，但字符总量必须 ≈ 最终长度（这才是 O(n) 的真 signature）。
    var oAppend = Node.prototype.appendChild;
    Node.prototype.appendChild = function (n) {
      var b = bucket(this);
      if (b) {
        var ch = (n && n.nodeType === 3) ? String(n.data == null ? '' : n.data).length : 0;
        bumpW(S.app, b + '.appendChild', ch);
      }
      return oAppend.apply(this, arguments);
    };

    // ── 3) querySelector 分桶。画布压线检测对每个节点都查一次卡片 DOM，
    //    次数 = 节点数 × 重画次数，是「拖拽期每帧全量检测」的直接代理量。
    var PRE = ['.rf-cnode[data-nid=', '.rf-cv-edge', '.rf-cv-edges'];
    function qsBucket(sel) {
      sel = String(sel == null ? '' : sel);
      for (var i = 0; i < PRE.length; i++) {
        if (sel.length >= PRE[i].length && sel.slice(0, PRE[i].length) === PRE[i]) return PRE[i];
      }
      return null;
    }
    var qprotos = [];
    [Element.prototype, Document.prototype].forEach(function (pr) {
      if (Object.getOwnPropertyDescriptor(pr, 'querySelector')) qprotos.push(pr);
    });
    if (!qprotos.length && typeof ParentNode !== 'undefined') qprotos.push(ParentNode.prototype);
    qprotos.forEach(function (proto) {
      ['querySelector', 'querySelectorAll'].forEach(function (m) {
        var d = Object.getOwnPropertyDescriptor(proto, m);
        if (!d || typeof d.value !== 'function') return;
        var ofn = d.value;
        Object.defineProperty(proto, m, {
          configurable: true, enumerable: d.enumerable, writable: d.writable,
          value: function (sel) {
            var b = qsBucket(sel);
            if (b) bump(S.qs, m + ' ' + b);
            return ofn.apply(this, arguments);
          }
        });
      });
    });

    // ── 4) 传输层帧计数：上界的分母「到底到了多少 token」必须在**与被测代码无关**的一层数。
    //    前端用 fetch + body.getReader() + TextDecoder 逐帧解析 SSE（06-send-streaming.js:494），
    //    所以包住 TextDecoder.prototype.decode 就站在了产品代码的上游：它数到几帧，
    //    渲染层就被叫了几次，与被测实现怎么写毫无关系。只按整行匹配，避免把 data 里的
    //    "event:" 字样误算成帧。
    try {
      var TDP = TextDecoder.prototype, odec = TDP.decode;
      var tails = new WeakMap();
      TDP.decode = function () {
        var out = odec.apply(this, arguments);
        if (typeof out === 'string' && out) {
          var s = (tails.get(this) || '') + out;
          var cut = s.lastIndexOf('\n') + 1;          // 只扫已完整成行的部分，残行留给下一块
          if (cut > 0) {
            var body = s.slice(0, cut), m, re = /^event:\s*([A-Za-z_][\w-]*)\s*$/gm;
            while ((m = re.exec(body))) {
              bump(S.sse, m[1]);
              if (m[1] === 'done') S.doneAt = performance.now();
            }
            s = s.slice(cut);
          }
          tails.set(this, s);
        }
        return out;
      };
    } catch (e) { S.sseErr = String(e && e.message); }

    // ── 5) 常驻 rAF 帧计数 + 帧间隔：时间通道。主线程被同步占住多久，下一帧就迟到多久。
    (function loop(t) {
      if (S.last) {
        S.frames++;
        var g = t - S.last;
        if (g > S.maxGap) S.maxGap = Math.round(g);
      }
      S.last = t;
      requestAnimationFrame(loop);
    })(0);

    // ── 6) 流式期间的上屏字数增量峰值（M7 变异实测出来的必需通道）。
    //    为什么不能只看「整轮结束后的 DOM」：finishLive 会用服务端 history 整帧重渲染，
    //    推理正文**到收尾才第一次进 DOM** 也一样能被数到 —— 于是「每 token 什么都不画、
    //    收尾一把梭」这种退化在这条通道下是绿的，而那恰恰是 J② 要防的反面（流式形同虚设）。
    //    封口靠传输层时间戳：收到 done 帧后不再采样，峰值只可能来自流式过程。
    setInterval(function () {
      if (!S.peakOn || S.doneAt) return;
      var d = rtextLen() - S.base;
      if (d > S.peak) S.peak = d;
    }, 25);
  } catch (e) {
    S.initErr = String(e && e.message);
  }

  W.__UBSNAP = function () {
    return {
      geom: S.geom, chain: S.chain, dom: S.dom, read: S.read, app: S.app, qs: S.qs, sse: S.sse,
      peak: S.peak, doneAt: Math.round(S.doneAt), frames: S.frames, maxGap: S.maxGap,
      initErr: S.initErr, sseErr: S.sseErr || ''
    };
  };
  // 峰值采样默认关闭：只在该轮「发送前」打开，并当场记下已有正文长度作基线 ——
  // 之后报的都是**本轮增量**，上一轮残留的推理正文不会被算进来充当本轮的上屏量。
  W.__UBPEAK = function (on) {
    S.peakOn = !!on;
    if (on) { S.base = rtextLen(); S.peak = 0; }
  };
  W.__UBRESET = function () {
    S.geom = {}; S.chain = {}; S.dom = {}; S.read = {}; S.app = {}; S.qs = {}; S.sse = {};
    S.frames = 0; S.maxGap = 0; S.last = 0; S.initErr = '';
    S.peak = 0; S.doneAt = 0; S.peakOn = false; S.base = 0;
  };
}

const INIT_SRC = '(' + ubInit.toString() + ')()';

// ───────────────────────────────────────────── node 侧接口
/** 必须在导航之前调用（走 harness openApp 的 opts.init 钩子）。 */
async function install(page) {
  await page.addInitScript({ content: INIT_SRC });
}

/** 把 #chatBody 登记进几何计数（自动滚动只发生在这个容器上）。 */
async function trackChatBody(page) {
  const ok = await page.evaluate(() => {
    const el = document.querySelector('#chatBody');
    if (!el || typeof window.__UBTRACK !== 'function') return false;
    window.__UBTRACK('chatBody', el);
    return true;
  });
  if (!ok) throw new Error('ui_budget 未能登记 #chatBody —— 采集器未安装或元素不存在，后续所有上界断言都会假通过');
  return ok;
}

async function reset(page) {
  await page.evaluate(() => window.__UBRESET());
}

/** 打开「流式期间上屏字数峰值」采样。必须在点发送**之前**调用（见页内第 6 段注释）。 */
async function startPeak(page) {
  const ok = await page.evaluate(() => {
    if (typeof window.__UBPEAK !== 'function') return false;
    window.__UBPEAK(true);
    return true;
  });
  if (!ok) throw new Error('ui_budget 峰值采样打不开（__UBPEAK 未安装）—— R2 会退化成恒假通过');
  return ok;
}

async function snapshot(page) {
  return page.evaluate(() => window.__UBSNAP());
}

/** 传输层收到的某一类帧数（上界的分母）。 */
function sseCount(snap, name) {
  return (snap.sse || {})[name] || 0;
}

/** 归因求和：调用链里出现某个函数名（按整段匹配）的读取次数。 */
function chainSum(snap, prop, re, excludeRe) {
  const c = (snap.chain || {})[prop] || {};
  return Object.keys(c)
    .filter(k => re.test(k) && !(excludeRe && excludeRe.test(k)))
    .reduce((a, k) => a + c[k], 0);
}

function domEntry(snap, key) {
  const e = (snap.dom || {})[key];
  return { calls: e ? e.calls : 0, chars: e ? e.chars : 0 };
}
/** 追加式写入的桶（calls/chars），与整段重写分开算，两条上界各自成立。 */
function appEntry(snap, key) {
  const e = (snap.app || {})[key];
  return { calls: e ? e.calls : 0, chars: e ? e.chars : 0 };
}

function readCount(snap, key) {
  return (snap.read || {})[key] || 0;
}

function geomTotal(snap, name) {
  return Object.keys(snap.geom || {})
    .filter(k => k.indexOf(name + '.') === 0)
    .reduce((a, k) => a + snap.geom[k], 0);
}

function qsTotal(snap, sel) {
  return Object.keys(snap.qs || {})
    .filter(k => k.indexOf(sel) >= 0)
    .reduce((a, k) => a + snap.qs[k], 0);
}

/** 把快照压成几行日志：红了以后不看代码就知道是哪一处、由谁造成的。 */
function fmt(s) {
  const line = o => (o && Object.keys(o).length ? JSON.stringify(o) : '∅');
  const dom = Object.keys(s.dom || {}).map(k => k + '(' + s.dom[k].calls + '次/' + s.dom[k].chars + '字)').join(', ') || '∅';
  const app = Object.keys(s.app || {}).map(k => k + '(' + s.app[k].calls + '次/' + s.app[k].chars + '字)').join(', ') || '∅';
  return 'frames=' + s.frames + ' 最大帧间隔=' + s.maxGap + 'ms'
    + '\n      sse: ' + line(s.sse) + ' 流式峰值=' + s.peak + '字(done@' + s.doneAt + 'ms)'
    + '\n      geom: ' + line(s.geom)
    + '\n      write: ' + dom
    + '\n      append: ' + app
    + '\n      read: ' + line(s.read)
    + '\n      qs: ' + line(s.qs)
    + '\n      chain: ' + line(s.chain)
    + (s.initErr ? '\n      ⚠️ 采集器异常: ' + s.initErr : '');
}

module.exports = {
  install,
  trackChatBody,
  startPeak,
  reset,
  snapshot,
  chainSum,
  domEntry,
  appEntry,
  readCount,
  sseCount,
  geomTotal,
  qsTotal,
  fmt
};
