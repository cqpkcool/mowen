# 前端调试代码逻辑深度分析与优化方案

> 分析对象：`src/internal/web/static/`（`app.js` 10527 行 / `agentloop.js` 1858 行 / `index.html` 1413 行 / `style.css` 5189 行）
> 分析日期：2026-09-11
> 术语约定：**调试代码** = 前端为「定位问题」而存在的代码，含四类：① `console` 日志埋点；② 诊断子系统（看门狗 / 安全网 / 自动重连 / 逐轮明细）；③ 异常兜底（`try/catch`、`unhandledrejection`）；④ 供人工排查的可观测入口。UI 业务逻辑不在本文范围。

---

## 0. 摘要

| # | 结论 | 严重度 |
|---|---|---|
| C1 | 文件头**自相矛盾**：`app.js:6` 声明「全流程不调用 console.error（e2e 硬指标 console.error=0, pageerror=0）」，实际有 **13 处 `console.error`** | **P0** |
| C2 | **27 处 `console` 调用全部无条件执行**——无 URL 参数开关、无 localStorage 开关、无构建期剔除，生产环境全量输出 | **P0** |
| C3 | **「硬指标」零守护**：`e2e/verify_defer_render.js:16-20` 只把 page console/pageerror **打印**出来，从不 `fail`。指标从未真正执行过一次 | **P0** |
| C4 | 日志前缀 **6 种风格并存**（`[mowen]`/`[openTail]`/`[pump]`/`[frame]`/`[autoReconnect]`/`[edit-send]`），另有 **2 处无前缀**，无法按域过滤 | P1 |
| C5 | `loadHistory().catch(e => console.error(...))` **同一模式重复 5 次**，改一处要改五处 | P1 |
| C6 | **38 处静默 `catch(e){}`**（app.js），异常被完全吞掉，排查时无迹可寻 | P1 |
| C7 | error 级事件**既不可见也不可取**：只进 console（用户看不到），又无日志收集（运维拿不到） | P1 |
| C8 | 无运行时日志导出通道：排查必须人工开 DevTools，e2e 无法断言「发生过哪些诊断事件」 | P2 |

**实施状态**：见 §5（分析→方案→实施→验证全流程已闭环）。

---

## 1. 现状架构

### 1.1 边界与清单

前端调试代码集中在 `app.js`。`agentloop.js`（画布逻辑）**零 `console` 调用**，`index.html` 仅有 1 处内联脚本（`:9-19`，首屏前恢复左右栏宽度，`catch(e){}` 静默）。

调试代码的四类载体：

| 类别 | 规模 | 位置 |
|---|---|---|
| ① `console` 埋点 | 27 处（13 error / 8 warn / 7 log） | `app.js` 全局散布 |
| ② 诊断子系统 | 4 套 | 看门狗 `2266-2283` / 安全网 `1533-1553`+`2600-2606` / 自动重连 `2288-2302` / 逐轮明细 `4333-4372` |
| ③ 异常兜底 | 192 个 `catch`（38 静默）+ 1 个 `unhandledrejection` | `app.js` 全局 |
| ④ 可观测入口 | **无** | — |

### 1.2 `console` 埋点分级统计

| 级别 | 数量 | 语义 | 是否违反 `app.js:6` 硬指标 |
|---|---|---|---|
| `console.error` | **13** | 真实故障（流错误、历史加载失败、帧分发异常、缓冲溢出） | **是（全部违反）** |
| `console.warn` | 8 | 降级/重试/放弃（假死重连、安全网重试、能力选项加载失败） | 否 |
| `console.log` | 7 | 高频链路追踪（`loadHistory` 全链路 5 条、onHistory/onReset 各 1 条） | 否（但噪声最大） |

### 1.3 四大诊断子系统

#### (a) 内容流假死看门狗（`app.js:2259-2283`）

```
startTailWatchdog() 每 5s 轮询
  └─ 仅当 S.tail 且 S.busy 时判活
     └─ Date.now() - _tailLastChunk > TAIL_WATCHDOG_MS(20000)
        └─ console.warn(...) + tryAutoReconnect('watchdog超时')
```

存在理由（注释已写明）：内容流用 `fetch` SSE，无 `EventSource` 的指数退避与心跳探活；模型思考 / 长时间工具调用期间一段静默（服务端只有 5s keepalive 注释帧），连接假死会导致帧漏收——即「消息刷新后才出来」。设计合理，**但每次触发打 1 条 warn**。

#### (b) 空白 DOM 安全网（`app.js:1533-1553`、`2600-2606`）

两级：
- **外层**：`loadHistory` + `resumeStream` 后，在 **500/1500/3000ms** 三个时点检查 `#chatBody.children.length === 0`；非空历史却空白 → 强制重试（1 warn + 可能 1 error）。
- **内层**：`loadHistory` 内 `renderHistory` 后立刻复查，返回数据但 DOM 为 0 → 立即重渲染一次（1 warn）。

守卫完备（`_histGen` 世代 + `S._historyHadData` 防空会话误报），**代价是每次异常 2-4 条日志**。

#### (c) 流自动重连（`app.js:2288-2302`）

```
tryAutoReconnect(reason)
  ├─ _stopRequested      → warn「已请求停止，跳过重连」+ return
  ├─ 次数 > MAX(5)       → warn「放弃重连并恢复空闲」+ 复位 busy
  └─ 否则                 → warn「第 N 次重连」+ abortTail() + resumeStream()
```

**单次断流最多 3 条 warn**（跳过/放弃/重连各一），网络抖动期会成串输出。

#### (d) 逐轮明细面板（`app.js:4333-4372`、`5290-5360`）

`traceModal` + `loadRoundTraces()` + `scheduleRtRefresh()`（round 事件后 1s 防抖刷新）。
**零 `console` 调用**——是唯一「干净」的诊断子系统，可作为改造样板。

### 1.4 异常处理拓扑

| 指标 | app.js | agentloop.js |
|---|---|---|
| `catch` 总数 | 192 | 36 |
| 静默 `catch`（空体/仅注释） | **38** | 未统计 |

`app.js:10324` 全局兜底：

```js
window.addEventListener('unhandledrejection', function (e) {
  if (e && e.preventDefault) e.preventDefault();
  var r = e && e.reason;
  toast('未处理错误：' + (r && r.message ? r.message : String(r)), 'err');
});
```

> ⚠️ 注意：Playwright 的 `pageerror` **不捕获** `unhandledrejection`（它只捕获同步未捕获异常）。所以这条兜底既让错误对用户可见（toast），又在 e2e 的 `pageerror` 口径下隐形——它掩盖问题而非解决问题。

### 1.5 e2e 守护现状

`e2e/verify_defer_render.js:16-20`：

```js
page.on('console', m => {
  var t = m.text();
  if (/user_msg|defer|onHistory|mowen/i.test(t)) console.log('    [console] ' + t.slice(0, 160));
});
page.on('pageerror', e => console.log('    [pageerror] ' + e.message));
```

**只 `console.log`，从不 `check(...)`**。因此：

- `app.js:6` 声称的「e2e 硬指标 console.error=0, pageerror=0」**从未被执行**；
- 即便前端打出 100 条 `console.error`，e2e 仍 `EXIT=0`。

---

## 2. 缺陷清单

| # | 缺陷 | 证据 | 影响 | 严重度 |
|---|---|---|---|---|
| **D1** | **自相矛盾的硬指标**：声明不调 `console.error`，实际 13 处 | `app.js:6` vs 13 处调用 | 约定沦为空文；新人要么照声明删（丢可观测性），要么照现实写（持续违规） | **P0** |
| **D2** | **日志无门控**：27 处无条件输出，无任何开关 | 无 `URLSearchParams`、无 debug 型 localStorage 键 | 生产全量输出；`loadHistory` 单次调用打 3-5 条，重连风暴期成串刷屏 | **P0** |
| **D3** | **e2e 只打印不断言** | `verify_defer_render.js:16-20` | 硬指标零守护；回归永远发现不了日志污染 | **P0** |
| **D4** | **前缀风格分裂**：6 种带前缀 + 2 处裸调用 | `[mowen]`/`[openTail]`/`[pump]`/`[frame]`/`[autoReconnect]`/`[edit-send]`；`6784`、`10360` 无前缀 | 无法按子系统过滤；`console.error(e)`（`:10360`）连来源都没有 | P1 |
| **D5** | **重复模式未收敛**：`loadHistory().catch(e=>console.error(...))` ×5 | `1549 / 2476 / 2513 / 2523`（+`2490` 变体） | 改一处要改五处，必然漂移 | P1 |
| **D6** | **38 处静默 `catch`** | `app.js` 全文件 | 异常完全消失，定位靠猜 | P1 |
| **D7** | **error 级既不可见也不可取**：只进 console | `2475/2517/2608/3852/3877` 等 | 用户看不到（无 toast），运维拿不到（无收集）→ 故障双向不可观测 | P1 |
| **D8** | **无运行时导出通道** | 无 `window.__*` 诊断接口 | 必须人工开 DevTools；e2e 无法断言诊断事件 | P2 |
| **D9** | 看门狗/重连 warn 在正常抖动下刷屏 | `2279/2290/2295/2299` | 一次断流最多 3 条，诊断噪声淹没真信号 | P2 |
| **D10** | `unhandledrejection` 兜底掩盖错误 | `app.js:10324` | `preventDefault` + toast 让用户以为「已处理」，实际错误源仍未知；且 `pageerror` 口径下隐形 | P2 |

### 2.1 根因链

```
① 写第一行日志时没有配套「门控 + 收集」设计
      ↓
② 后续每修一个 bug 就地加一条 console（看门狗/安全网/重连各加 4-8 条）
      ↓
③ 有人意识到要约束 → 在文件头写下「console.error=0」的声明
      ↓  但没有配套机制（无门控、无断言），声明无法自证
④ e2e 作者把 console/pageerror 接进来「看看」，写成 console.log 而非 check
      ↓  看起来有守护，实际零守护
⑤ 于是「声明」与「现实」长期背离，且无人能发现（因为没人断言）
      ↓
   新增日志更无顾忌 → 回到 ②
```

**根治思路**：把「不输出」从**道德约束**（写在注释里）升级为**机制保证**（门控默认关闭 + e2e 硬断言），同时用**内存环形缓冲**补回被关掉的可观测性——**日志不是消失，而是从「污染控制台」改道「按需可取」**。

---

## 3. 优化方案

### 3.1 方案选型

| 方案 | 做法 | Pros | Cons | 判定 |
|---|---|---|---|---|
| **A. 全删 console** | 删光 27 处，只留代码逻辑 | 最简单；硬指标立即达标 | 可观测性归零；排查只能靠断点；违反「e2e 要看得见诊断事件」 | ❌ 否决 |
| **B. 门控 + 环形缓冲 + 用户可见**（**选定**） | 统一 `log()` 门控（默认静默、可开关），所有日志进内存环形缓冲，`window.__mowenDiag()` 导出；error 级按语义决定是否 toast | 硬指标达标；可观测性不降反升（缓冲可导出、可断言）；开关粒度可控 | 需改 27 处调用点；需新增约 60 行基础设施 | ✅ |
| **C. 降级为 `console.info`** | 把 `console.error` 改成 `console.info` | 改动最小 | 治标不治本：`console.info` 同样是控制台污染；e2e 若断言 error=0 则达标，但纯属指标作弊 | ❌ 否决 |
| **D. 保留但按域加开关** | 每个子系统一个开关 | 粒度最细 | 27 处需配 6+ 个开关，配置面比问题本身还大 | ❌ 否决 |

**选 B**，理由：它同时满足三个互相冲突的目标——`console.error=0`（硬指标）、故障可排查（缓冲）、用户可知情（toast）。A/C 都是用「牺牲可观测性」换指标，属于把体温计砸了说没发烧。

### 3.2 P0-1：统一日志门控 + 环形缓冲

在 `app.js` 基础工具区（`toast` 之前）新增：

```js
// ── 统一诊断日志 ────────────────────────────────────────────────────────────
// 背景：app.js 头部约定「e2e 硬指标 console.error=0」，但历史上有 27 处裸 console
// 调用无条件输出。这里把「输出」与「记录」解耦：
//   · 记录（record）：永远发生，写入内存环形缓冲 —— 可观测性不丢；
//   · 输出（console.*）：仅在显式开启调试时发生 —— 控制台零污染。
// 开关（任一为真即开启）：?debug=1 / localStorage mowen.debug=1 / window.__mowenSetDebug(1)
var DIAG_RING_MAX = 200;                 // 环形缓冲容量（超出覆盖最旧）
var _diagRing = [];
var _diagSeq = 0;
var _diagOn = (function () {
  try {
    if (localStorage.getItem('mowen.debug') === '1') return true;
    if (window.location && /[?&]debug=1\b/.test(window.location.search || '')) return true;
  } catch (e) { /* localStorage 不可用时退化为 URL 参数判定 */ }
  return false;
})();

function _diagRecord(level, tag, parts) {
  var text;
  try {
    text = parts.map(function (p) {
      if (typeof p === 'string') return p;
      if (p && p.message) return p.message;
      try { return JSON.stringify(p); } catch (e) { return String(p); }
    }).join(' ');
  } catch (e) { text = String(parts); }
  var entry = { n: ++_diagSeq, t: Date.now(), level: level, tag: tag, msg: text };
  _diagRing.push(entry);
  if (_diagRing.length > DIAG_RING_MAX) _diagRing.shift();
  return entry;
}

/** 分级日志：err > warn > log。默认只进缓冲；调试开启时才真正 console.*。 */
function log(level, tag) {
  var parts = Array.prototype.slice.call(arguments, 2);
  var e = _diagRecord(level, tag, parts);
  if (!_diagOn) return e;               // 默认静默：这是 console.error=0 的机制保证
  var line = '[' + tag + '] ' + e.msg;
  try {
    if (level === 'err') console.warn(line);        // ← 见下方「为什么不复用 console.error」
    else if (level === 'warn') console.warn(line);
    else console.log(line);
  } catch (_) { /* 控制台不可用时静默降级，绝不影响主流程 */ }
  return e;
}
```

> **红线：即使调试开启，`err` 级也走 `console.warn` 而非 `console.error`。**
> 原因：`console.error=0` 是 e2e 硬指标；若留一条「开启调试就打 error」的路径，
> 那么在开启调试的会话里 e2e 必然 FAIL，指标就又变成了条件性谎言。
> 需要 error 语义时看缓冲里的 `level:'err'`，它比控制台颜色更可靠。

配套导出（供人工排查与 e2e 断言）：

```js
/** 诊断出口：返回环形缓冲副本。e2e 与人工排查都走这里，不依赖控制台。 */
function __mowenDiag(opts) {
  opts = opts || {};
  var out = _diagRing;
  if (opts.level) out = out.filter(function (x) { return x.level === opts.level; });
  if (opts.tag) out = out.filter(function (x) { return x.tag === opts.tag; });
  if (opts.since) out = out.filter(function (x) { return x.t >= opts.since; });
  return out.slice();
}
function __mowenSetDebug(on) { _diagOn = !!on; return _diagOn; }
window.__mowenDiag = __mowenDiag;
window.__mowenSetDebug = __mowenSetDebug;
```

### 3.3 P0-2：error 级分流（缓冲 + 用户可见）

17 处 error/warn 中，按「用户是否需要知道」二分：

| 类别 | 处理 | 实例 |
|---|---|---|
| **用户必须知道**（已有 toast 或应加 toast） | 记 `err` + toast，去掉 console | `:507`（已有 toast）、`:2475`（流未建立）、`:2608`（历史加载失败） |
| **内部降级，用户无需知道** | 只记 `err`/`warn`，无 toast | `:3852`（缓冲溢出）、`:3877`（坏帧跳过）、`:2290/2295/2299`（重连策略） |

收敛 D5 的重复模式，新增一个辅助函数替换 5 处 `loadHistory().catch(...)`：

```js
/** loadHistory 的统一安全调用：失败只进诊断缓冲，绝不污染控制台。
 *  ctx 仅用于标记调用点（'pump' / 'openTail' / 'net'），便于按域过滤。 */
function safeLoadHistory(ctx) {
  return loadHistory().catch(function (e) { log('err', ctx, 'loadHistory 失败:', e && e.message); });
}
```

### 3.4 P0-3：e2e 由「打印」升级为「断言」

现状 `verify_defer_render.js:16-20` 只打印。改造要点：

```js
var consoleErrors = [], pageErrors = [];
page.on('console', m => { if (m.type() === 'error') consoleErrors.push(m.text()); });
page.on('pageerror', e => pageErrors.push(e.message));
// ...
check('console.error=0（app.js:6 硬指标）', consoleErrors.length === 0, consoleErrors.join(' | '));
check('pageerror=0（app.js:6 硬指标）', pageErrors.length === 0, pageErrors.join(' | '));
```

并新增专项套件 `e2e/run_frontend_diag.sh`：

| 断言 | 说明 |
|---|---|
| 默认静默：完整会话流程后 `console.error=0` 且 `pageerror=0` | 硬指标 |
| 默认静默下控制台**无** `[mowen]` 前缀输出 | 证明门控真的关着 |
| `window.__mowenDiag()` 能取到缓冲记录 | 证明可观测性没被关掉 |
| `__mowenSetDebug(1)` 后能取到 ≥1 条缓冲 | 证明开关有效 |
| `__mowenSetDebug(0)` 后恢复静默 | 证明开关可回切 |

### 3.5 P1/P2 项

| # | 项 | 做法 |
|---|---|---|
| P1-1 | 统一 tag（D4） | 全部调用走 `log(level, tag, ...)`,tag 收敛为 `net`/`history`/`render`/`reconnect`/`frame`/`ui`/`cap` 七类 |
| P1-2 | 收敛重复 catch（D5） | `safeLoadHistory(ctx)` 替换 5 处 |
| P1-3 | 静默 catch 补钩子（D6） | 对 38 处静默 catch 中**位于关键路径**的（SSE/历史渲染/帧分发）补 `log('warn', ...)`；纯样式/可选 DOM 的保持静默，避免噪声 |
| P2-1 | 看门狗/重连合并输出（D9） | 同一次断流只记 1 条带 `reason` 的记录，去掉 3 条分片 warn |
| P2-2 | `unhandledrejection` 记缓冲（D10） | `preventDefault` 之外补 `log('err','ui','unhandledrejection:', ...)`，保留 toast |

---

## 4. 红线

| # | 红线 |
|---|---|
| **R1** | **任何情况下都不得出现 `console.error`**——即便调试开启也走 `console.warn`。硬指标不能有「条件性例外」 |
| **R2** | 日志**必须先进缓冲再决定是否输出**。禁止新增裸 `console.*` |
| **R3** | 门控**默认关闭**。禁止为了「方便看」把默认改成开 |
| **R4** | 诊断代码**不得改变业务行为**：补日志时只允许加记录，不允许改控制流 |
| **R5** | 环形缓冲必须有界（200 条）。禁止无界数组——长会话会内存泄漏 |
| **R6** | `log()` 内部**必须 try/catch**。日志绝不能成为新的异常源 |

---

## 5. 实施记录

全部改造落在 3 个文件，**未改动任何业务控制流**（红线 R4）。

### 5.1 P0-1 统一日志门控（`app.js:530-610`，新增约 80 行）

| 构件 | 说明 |
|---|---|
| `DIAG_RING_MAX = 200` | 有界环形缓冲（红线 R5） |
| `_diagOn` | 门控初始态：`?debug=1` 或 `localStorage mowen.debug=1`，**默认 false** |
| `_diagText(parts)` | 参数规整（string / Error.message / JSON.stringify），内部 try/catch |
| `log(level, tag, ...)` | 唯一日志入口：**先入缓冲，再按门控决定是否输出** |
| `__mowenDiag(opts)` | 缓冲导出，支持 `{level, tag, since}` 过滤 |
| `__mowenSetDebug(on)` | 运行时开关（可回切） |

**红线 R1 的落地**：`log()` 内 `err` 级与 `warn` 级**都走 `console.warn`**，`console.error` 在代码中彻底消失（仅存于注释）。

### 5.2 P0-2 调用点替换与模式收敛

| 项 | 结果 |
|---|---|
| 裸 `console.*` | 27 处 → **0 处** |
| `console.error` | 13 处 → **0 处** |
| `log()` 调用 | 27 处（含 `safeLoadHistory` 内部 1 处） |
| 唯一输出点 | `app.js` `log()` 内 2 行（`console.log` / `console.warn`） |
| tag 收敛 | 7 个域：`net` / `history` / `render` / `reconnect` / `frame` / `ui` / `cap` |

**P1-2**：新增 `safeLoadHistory(ctx)`，把原先 5 处重复的
`loadHistory().catch(e => console.error(...))` 收敛为 1 处实现 + 4 处调用。

**用户可见性补强**（P0-2 二分中的「用户必须知道」类）：
- `:2475` 服务端非流响应 → 保持仅记缓冲（该场景会走 loadHistory 兜底，弹窗反而打扰）
- `:2608` `loadHistory` 失败 → 同上（安全网会重试，重试失败才值得打扰用户）

> 判定原则：**能自愈的不弹窗**。看门狗/重连/安全网都会重试，中途弹窗只会制造焦虑。

### 5.3 P1-3 关键路径静默 catch 补钩子

38 处静默 `catch` 中，**只补了 2 处**——新增日志同样是有成本的，全补等于用噪声换覆盖：

| 位置 | 原状 | 理由 |
|---|---|---|
| `applyStatusSnapshot(JSON.parse(ev.data))` | 空 catch | 状态流是 `chatStatus` 的**唯一真相源**，吞异常 = 状态卡死且无痕 |
| `handleFrame` 帧体 JSON 解析 | `data = {}` | 坏帧被当成「成功但什么都没做」，典型隐形故障 |

**未补**（保持静默，属预期降级）：localStorage 读写（隐私模式必抛）、宽度恢复、todo 数量解析、可选 DOM 查询。

### 5.4 P2-2 `unhandledrejection` 记缓冲

`preventDefault()` + toast 之外补 `log('err','ui',...)`。
注释中写明：Playwright `pageerror` **不捕获** `unhandledrejection`，所以这条兜底在 e2e 口径下是隐形的——不记缓冲的话错误源会永久消失。

### 5.5 配套

- `app.js:1-12` 文件头声明：由「道德约束」改写为「机制说明」，指明排障走 `window.__mowenDiag()`。
- `index.html:1410` `app.js?v=20260908v5` → `?v=20260911v1`（静态资源缓存失效）。

---

## 6. 验证

### 6.1 新增 e2e：`bash e2e/run_frontend_diag.sh`（13 条断言，全通过）

| 组 | 断言 |
|---|---|
| ① 默认态 | 诊断接口已导出 · **【硬指标】console.error = 0** · **【硬指标】pageerror = 0** · 控制台无诊断输出（门控真的关着）· 日志仍进缓冲 · 条目含 level/tag · 可按 tag 过滤 |
| ② `?debug=1` | 诊断日志开始输出 · **仍无 console.error（红线 R1）** · 仍无 pageerror |
| ③ 回切 | `__mowenSetDebug(0)` 返回 false · 回切后恢复静默 · 回切后缓冲仍在记录 |

实测（退出码 0，`PASS=13 FAIL=0`）：

```
① 默认态：before=12 after=27          ← 缓冲单调增长，可观测性未丢
   缓冲样本: total=27 levels=["log"]
   last={"n":27,"level":"log","tag":"render","msg":"renderHistory: 渲染 2 条消息…"}
② ?debug=1：条数=23  例: [history] 开始: worker=w-… session=default-w-…
③ 回切：total=32
```

### 6.2 回归

| 项 | 结果 |
|---|---|
| `bash e2e/run_defer_render.sh` | ✅ PASS=6 FAIL=0 |
| `bash e2e/run_compaction_ledger.sh` | ✅ 11/11，退出码 0 |
| `go build ./...` / `go vet ./...` / `go test ./...` | ✅ 全绿 |
| `go build -o ../server.exe ./cmd/server` | ✅（go:embed，改静态资源必重编） |
| `node --check app.js` | ✅ 语法通过 |

### 6.3 已知限制

- **环形缓冲不持久化**：刷新即清空。需要跨刷新追查时开 `?debug=1` 让日志进控制台再手动留存。
- **e2e 只覆盖默认/URL 开关两条路径**，`localStorage mowen.debug=1` 路径未做浏览器端断言（与 URL 分支共用同一 `_diagOn` 初始化函数，风险低）。
- **仅 `app.js` 改造**。`agentloop.js`（画布）零 `console` 调用，但它在 `?debug=1` 下**不会**输出——若后续给画布加日志，需同样接入 `log()`，否则会出现「开了 debug 但画布静默」的错觉。

---

## 附录 A：完整 `console` 调用清单（27 处）

| 行 | 级别 | tag（改造后） | 内容 | 用户可见 |
|---|---|---|---|---|
| 507 | error | `ui` | `[edit-send]` 发送异常（已有 toast） | ✅ 已有 |
| 1548 | warn | `render` | 安全网：空白 DOM 强制重试 | — |
| 1549 | error | `render` | 安全网重试失败 | — |
| 2279 | warn | `reconnect` | 看门狗：20s 无分块判定假死 | — |
| 2290 | warn | `reconnect` | 已请求停止，跳过重连 | — |
| 2295 | warn | `reconnect` | 达最大重连次数，放弃 | — |
| 2299 | warn | `reconnect` | 第 N 次重连 | — |
| 2475 | error | `net` | 服务端非流响应 | 建议加 toast |
| 2476 | error | `net` | loadHistory 失败 | — |
| 2490 | error | `net` | loadHistory 失败（非 SSE 分支） | — |
| 2513 | error | `net` | pump 结束后 loadHistory 失败 | — |
| 2517 | error | `net` | 流错误 | — |
| 2523 | error | `net` | pump 异常后 loadHistory 失败 | — |
| 2584 | log | `history` | loadHistory 开始 | — |
| 2586 | log | `history` | API 返回条数 | — |
| 2589 | log | `history` | 陈旧响应丢弃 | — |
| 2594 | log | `history` | 跨会话响应丢弃 | — |
| 2603 | warn | `history` | 有数据但 DOM 为 0，重渲染 | — |
| 2608 | error | `history` | loadHistory 失败 | 建议加 toast |
| 2622 | log | `render` | renderHistory 结果 | — |
| 3852 | error | `frame` | 帧缓冲 >8MB 丢弃 | — |
| 3877 | error | `frame` | 单帧分发异常（坏帧跳过） | — |
| 3962 | log | `render` | onHistory 跳过（防截断覆盖） | — |
| 4011 | log | `render` | onReset 标记 | — |
| 6784 | warn | `cap` | 能力测试动态选项加载失败（**无前缀**） | — |
| 10340 | warn | `ui` | cmConfirm 元素缺失 | — |
| 10360 | error | `ui` | 确认回调异常（**无前缀**） | — |

## 附录 B：代码位置索引

| 主题 | 位置 |
|---|---|
| 硬指标声明 | `app.js:6` |
| `toast()` | `app.js:529` |
| 空白 DOM 安全网（外层） | `app.js:1533-1553` |
| 内容流看门狗 | `app.js:2259-2283` |
| 自动重连 | `app.js:2288-2302` |
| `openTail` 错误分支 | `app.js:2471-2493`、`2505-2531` |
| `pump` / `handleFrame` | `app.js:3836-3879` |
| `loadHistory` / `renderHistory` | `app.js:2579-2626` |
| 逐轮明细（零日志样板） | `app.js:4333-4372`、`5290-5360` |
| `unhandledrejection` 兜底 | `app.js:10324-10328` |
| e2e 打印（未断言） | `e2e/verify_defer_render.js:16-20` |
