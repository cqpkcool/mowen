# 前端浏览器自动化测试（e2e）深度分析与优化方案

> 分析对象：`mowen-go-v/e2e/` 全部 8 个文件（923 行）
> 分析日期：2026-09-11
> 结论：**三个套件均存在「进程清理失效」类 P0 缺陷，其中 defer_render 套件的核心命题实际上没有被断言**（详见 §3.3）

---

## 0. TL;DR

| 严重度 | 缺陷 | 实测证据 |
|---|---|---|
| **P0-1** | **Git Bash 下 `$!` ≠ Windows PID**，PID 式清理根本杀不掉进程 → 孤儿占端口 → 下一轮可能跑在**旧二进制**上并报 PASS | `$!`=1626 而真实监听进程 PID=23800，`taskkill 1626` 报「没有找到进程」（§3.1） |
| **P0-2** | `frontend_diag` 与 `compaction_ledger` **默认端口完全相同**（8397/8396），且三者共用同一数据目录 | `run_*.sh:26-28` 逐字相同（§3.2） |
| **P0-3** | 「忙时延迟渲染」套件的核心失败模式（气泡**重复**渲染）**没有任何断言**；`domHas` 用 `indexOf` 天然掩盖重复 | `verify_defer_render.js:106-109` 自认退化为「信息项」（§3.3） |
| **P1-1** | 三份 `run_*.sh` 约 **81% 逐行重复**；P0-1 因此被同步复制三份 | `diff` 仅 31 行差异（§3.4） |
| **P1-2** | `selectWorker` 不存在时**不失败而是继续跑**，后续断言在错误页面上执行 | `verify_*.js` 的 `if (hasSelect)`（§3.5） |
| **P1-3** | 异常路径从不关闭浏览器；`(async()=>{})().catch(...)` 直接 `process.exit(2)` | 两个 Playwright 脚本结尾（§3.6） |
| **P1-4** | 无统一入口（`run_all_baseline.sh` 删除后没有替代），跑全量需手记三个脚本名 | §3.7 |
| **P2** | Chrome 路径硬编码两份；压实套件名为 e2e 但零浏览器参与；断言统计口径三份不一致 | §3.8 |

---

## 1. 现状全景

### 1.1 文件清单（改造后）

| 文件 | 行数 | 角色 | 是否用浏览器 |
|---|---|---|---|
| `lib/harness.sh` | 200 | **共享编排基座**（新增） | — |
| `lib/harness.js` | 150 | **共享断言基座**（新增） | — |
| `run_all.sh` | 110 | **统一入口**（新增） | — |
| `run_harness_selfcheck.sh` | 25 | 编排：基座反例自证（新增） | ✅ 仅合成 DOM |
| `run_defer_render.sh` | 47 | 编排：忙时延迟渲染 | — |
| `run_frontend_diag.sh` | 45 | 编排：前端日志门控 | — |
| `run_compaction_ledger.sh` | 55 | 编排：上下文压缩防失忆 | — |
| `verify_harness_selfcheck.js` | 80 | 断言：基座自证（新增） | ✅ |
| `verify_defer_render.js` | 100 | 断言：延迟渲染 + exactly-once | ✅ |
| `verify_frontend_diag.js` | 100 | 断言：日志门控三态 | ✅ |
| `verify_compaction_ledger.js` | 167 | 断言：压缩防失忆 | ❌ |
| `run_chat_rebuild.sh` | 56 | 编排：历史整块重建后的气泡角色、轨迹挂载与按轮切块（新增，端口 8401/8400） | — |
| `verify_chat_rebuild.js` | 233 | 断言：重建后 user 气泡恰好 1 条 / 轨迹仅靠 node_run 帧重挂 / pending 缓冲跨 `finish()` 存活 / 帧内 round 切块且一次执行只一个节点行 | ✅ |
| `fake_llm.js` | 59 | 假模型（流式，制造「忙」窗口） | — |
| `fake_llm_compaction.js` | 179 | 假模型（非流式，识别摘要请求） | — |

> 表内是首次改造（§5）时的清单。此后按同一基座陆续追加了 `model_retry`、`e2e_canvas_topology`、
> `e2e_node_capability`、`task_debug_modal`、`verify_trace`、`quick_model`、`image_preview`、
> `round_detail` 等套件，`run_all.sh` 现登记 **13** 个套件（每个独占一对端口 + 独立数据目录，遵守 R4）。

### 1.2 分层（已在文档与脚本注释中显式区分）

```
Layer 1  单元测试        go test ./...                      全绿
Layer 2  集成测试        run_compaction_ledger.sh          11 断言  ← 无浏览器
Layer 3  浏览器 e2e      run_defer_render.sh               11 断言
                        run_frontend_diag.sh              13 断言
                        run_chat_rebuild.sh               23 断言  ← 历史重建后的气泡角色 + 轨迹挂载 + 按轮切块
Layer 0  基座自证        run_harness_selfcheck.sh          10 断言  ← 合成 DOM，无需后端

统一入口： bash e2e/run_all.sh        （串行跑 Layer 0/2/3，单一退出码）
```

> 注：改造前 `defer_render` 名义 6 条断言，其中「气泡重复/丢失」这一核心命题实际
> 未被覆盖（§3.3）；改造后同场景 11 条，含 2 条 exactly-once 硬断言。

> **P2-2**：当前 `verify_compaction_ledger.js` 放在「e2e」目录下且不含浏览器操作，
> 容易误导为 UI 测试。改造后应在文件名/文档中显式标注层级。

### 1.3 单个套件的执行时序

```
run_X.sh
 ├─ 1. 路径解析（pwd -W 取 Windows 风格路径）
 ├─ 2. 起假模型        node fake_llm*.js <FPORT> &
 ├─ 3. 起服务          ( cd .run && MOWEN_PORT=<PORT> server.exe > log ) &
 ├─ 4. 就绪轮询        curl /api/ai/workers × 20（每秒 1 次）
 ├─ 5. 建 worker       POST /api/ai/workers（模型指向假模型）
 ├─ 6. 跑断言          node verify_X.js <workerId>
 └─ 7. trap cleanup    taskkill /PID <pid> /F
```

---

## 2. 写得好的地方（应当保留）

分析不应只挑错，以下设计是有效的，改造时不可破坏：

| 编号 | 优点 | 位置 |
|---|---|---|
| **G1** | **`pwd -W` 取 Windows 风格路径**——Git Bash 的 `/d/...` 传给 Windows node 会因无法识别而 `MODULE_NOT_FOUND` | 三份 `run_*.sh:17-24` |
| **G2** | **`NO_PROXY=127.0.0.1,localhost`**——Go 走系统代理会让「调本地假模型」直接 connect refused | `run_*.sh:55` |
| **G3** | **worker 名带随机后缀**——数据目录跨次复用，重名会被服务端 `DUPLICATE_NAME` 拒绝 | `run_*.sh:66` |
| **G4** | **假模型数据与对照组分离**：`fake_llm_compaction.js` 用中文而非 `x×N` 撑上下文——token 估算对 CJK 按 1.0/字、ASCII 只 0.25/字，中文才能用小体积稳定跨过压缩阈值 | `fake_llm_compaction.js:144-163` |
| **G5** | **`...endpoints` 明确的退出码语义**：0=全通过 / 1=断言失败 / 2=环境或脚本异常 | 三份 verify + run |
| **G6** | **隔离数据目录 `e2e/.run/.mowen`** 不污染仓库根 `worker.db` | `run_*.sh:30` |
| **G7** | 场景构造注释带**踩坑说明**（如「/chat 不能预置 sessionId」「环形缓冲会被 reload 清空」） | `verify_*.js` 多处 |

---

## 3. 缺陷清单

### 3.1 【P0-1】`cleanup()` 杀不掉真正的服务进程

**位置**：三份 `run_*.sh` 的启动与清理两处

```bash
# 启动（run_defer_render.sh:54-57）
( cd "$RUNDIR" && \
  NO_PROXY="..." no_proxy="..." \
  MOWEN_PORT="$PORT" "$BIN" > "$RUNDIR/server.log" 2>&1 ) &      # ← ① 子 shell
PIDS+=($!)                                                        # ← ② 捕到的是子 shell 的 PID

# 清理（run_defer_render.sh:34-38）
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    [ -n "$pid" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F >/dev/null 2>&1   # ← ③ 缺 /T
  done
}
```

**根因（两层，第二层才是真凶）**

**第 1 层（表象）**——`( cd X && CMD >log ) &` 是**复合命令列表**，bash 不会把它优化成
`exec`，于是 fork 出两层：`bash(子shell)` → `server.exe`。`$!` 捕到的是外层子 shell，
而 `taskkill /F` **不带 `/T` 只杀指定进程、不杀子进程树** → `server.exe` 成为孤儿。

**第 2 层（真凶，实机核出）**——**即便直接后台起进程，`$!` 也不是 Windows PID**：

```
$ node -e "...listen(45321)..." &
$ echo $!
1626                                    ← $! 报的
$ netstat -ano | grep LISTENING
TCP 127.0.0.1:45321  ... LISTENING  23800   ← 真实进程
$ taskkill /PID 1626 /T /F
错误: 没有找到进程 "1626"。            ← 直接失败
```

Git Bash / MSYS2 的进程模拟层里，`$!` 与 Windows 进程表的 PID **不是同一套编号**
（对**直接后台起的原生进程**亦然，不限于「子 shell」那一类）。这意味着：

> ⚠️ **任何依赖 `$!` 的清理方案在本平台上都不可靠。**
> 「加 `exec`」只是修掉第 1 层的子集，治不了第 2 层。

可靠做法是**按端口反查 PID 再杀**：`netstat -ano | grep LISTENING` → 取 PID → `taskkill /T /F`。

> ⚠️ 顺带说明：项目长期记忆里那条红线本就写着「`taskkill /PID X /F /T`」，
> **带 `/T`**。三个脚本都没遵守，等于把已知红线又违反了三次。

**实测复现（三重）**

1. 受控实验：子 shell 里跑一个每 300ms 写心跳文件的 node，`taskkill /PID $! /F` 后 truncate
   心跳文件，1.2s 后长度回到 5 → **子进程仍活着**。
2. 真实 `server.exe`：脚本正常退出、cleanup 已执行后，`netstat` 显示 **PID 18872 仍在
   `LISTENING` 8395**。
3. `$!` ≠ Windows PID：见上方 terminals 输出（1626 vs 23800）。

**危害链（最坏情况）**

```
① 上一轮 e2e 退出 → server.exe 成为孤儿，继续占着 8397
                    ↓
② 改了 app.js，重编 server.exe，再跑同一个套件
                    ↓
③ 新 server.exe bind 8397 失败（端口已占）
                    ↓
④ 就绪探测 curl http://127.0.0.1:8397/api/ai/workers 依然 200
   ← 它打到的是【上一轮的旧 server.exe】
                    ↓
⑤ e2e 全程跑在旧二进制上，断言全绿
                    ↓
   ❌ 假阳性：测的是旧代码，报告却能通过
```

这是所有缺陷里最严重的一条：**它不产生可见失败，而是产生假的成功**。

---

### 3.2 【P0-2】两个套件默认端口逐字相同 + 共用数据目录

```bash
# run_compaction_ledger.sh:26-27
PORT="${MOWEN_E2E_PORT:-8397}"
FPORT="${MOWEN_FAKE_PORT:-8396}"

# run_frontend_diag.sh:27-28
PORT="${MOWEN_E2E_PORT:-8397}"     # ← 完全相同
FPORT="${MOWEN_FAKE_PORT:-8396}"   # ← 完全相同
```

三份脚本还**共用同一数据目录** `$HERE/.run/.mowen`（无按套件隔离），叠加后果：

| 场景 | 后果 |
|---|---|
| 并发跑两个套件 | 必有一个 bind 失败 + §3.1 的假就绪 → 假阳性 |
| 串行跑，前一个有孤儿残留 | 后者连到前者的服务 → 测错对象 |
| 两个套件同时写同一个 `worker.db` | 触碰「SQLite 单连接」红线 → `database is locked` |
| 压实套件 `PUT /config` 改了 worker 配置 | 跨轮污染，后续套件受影响 |

---

### 3.3 【P0-3】核心命题没有被断言

`verify_defer_render.js` 的命题是「**忙时不本地渲染用户气泡，改由服务端 user_msg 帧补渲染**」。

这个功能的**真正失败模式**是：

- ❌ 模式 A：本地渲染了 + 服务端又补渲染 → **气泡重复两条**
- ❌ 模式 B：本地没渲染 + 服务端也没补 → **用户消息永久丢失**

现有 6 条断言覆盖情况：

| 断言 | 覆盖了什么 | 没覆盖什么 |
|---|---|---|
| 第一条：进入忙态 | ✅ | — |
| 第一条：本地立即渲染 | 空闲路径正常 | — |
| 第二条：忙时不本地渲染 | 提交后 900ms 未出现 | 只是某个时刻的快照，不排除之后重复 |
| 第二条：收到排队提示 | notice 帧正常 | — |
| 第二条：由 user_msg 补渲染 | 最终出现了 | ❌ **不排除出现了两次** |
| 顺序正确 | A 在 B 之前 | — |

**关键**：`domHas` 用 `innerText.indexOf(x) >= 0`（`verify_defer_render.js:34`），
返回布尔，**天然无法发现重复**。而最能区分 A/B 的那段判别逻辑，在源码里被显式降级：

```js
// verify_defer_render.js:106-109
// 注：来源判别受「同会话任务是否并行调度」影响，DOM 轮询无法稳定区分，
//     仅作信息输出不计分。
console.log('  INFO   来源判别（信息项）:: distinct=' + ... );
```

> 结论：**该套件名义上有 6 条断言，但对「重复渲染 / 永久丢失」这两件最该防的事，零设防。**
> 这是一种「伪验证」——看起来有守护，实际不设防。性质与 2026-09-11 前端日志那次一致
> （`console.error=0` 写在文件头但从未真正断言）。

**为什么这是可修的**：DOM 侧有稳定选择器 `.tmsg.user`（`app.js:2764` 用 `el('div','tmsg '+role)` 生成），
精确计数不需要猜 — 数一下 `#chatBody .tmsg.user` 里有几个气泡的文案包含目标串即可。

---

### 3.4 【P1-1】三份编排脚本约 81% 逐行重复

```
$ diff run_defer_render.sh run_frontend_diag.sh | grep -c '^[<>]'
31        # 两份 ~82 行的脚本只有 31 行差异
```

重复块及其行数：

| 重复内容 | 行数 | 差异部分 |
|---|---|---|
| 路径解析（`pwd -W` 取 HERE/ROOT） | 10 | 无 |
| `cleanup` + `trap cleanup EXIT` | 7 | 无 |
| `$BIN` 存在性检查 | 4 | 无 |
| 起假模型 + 健康检查 | 5 | 假模型文件名、日志名 |
| 起服务 + 就绪轮询 | 9 | 日志名、额外环境变量 |
| 建 worker | 8 | worker 名前缀 |
| 打 stats / 跑 verify | 5 | verify 脚本名、传入环境变量 |

**这是 P0-1 的根因**：缺陷不是写了三遍，而是「复制粘贴式扩展」让同一缺陷被同步复制三份。
新增第四个套件时，同样的坑会第四次出现。

---

### 3.5 【P1-2】`selectWorker` 缺失时不 fail-fast

```js
// verify_defer_render.js:26-28 / verify_frontend_diag.js:45-47
const hasSelect = await page.evaluate(() => typeof window.selectWorker === 'function');
console.log('  window.selectWorker = ' + hasSelect);
if (hasSelect) await page.evaluate(id => window.selectWorker(id), WID);
```

`window.selectWorker` 由 `app.js:10631` 导出。一旦前端改坏（导出丢失、IIFE 提前抛错），
`hasSelect=false` → **跳过选人，测试继续跑**。后续所有断言都在「没选中目标 worker」的页面上执行：

- 若断言恰好成立 → **假通过**
- 若不成立 → 报出一堆看起来像是「功能坏了」的 FAIL，真实原因却是「没选 worker」

两种都不是真信号，且都会浪费一轮排查。

---

### 3.6 【P1-3】异常路径泄漏浏览器

```js
})().catch(e => { console.error('SCRIPT ERROR: ' + e.message); process.exit(2); });
```

`process.exit(2)` 立即退出，`await browser.close()` 从未执行。
每次脚本异常都会在后台留一组 headless Chrome 进程；跑多了会拖慢机器，
且错误信息只有一句 `SCRIPT ERROR`，看不到当时的页面状态。

---

### 3.7 【P1-4】无统一入口

2026-09-10 工作区清空时删掉了 `run_all_baseline.sh`（22 套历史基线），替代理缺失。
跑全量需要手动记住：

```bash
bash e2e/run_defer_render.sh        # 端口 8399/8398
bash e2e/run_frontend_diag.sh       # 端口 8397/8396
bash e2e/run_compaction_ledger.sh   # 端口 8397/8396  ← 与其它两个需错开
```

没有汇总结果、没有「全部通过」的单一退出码，无法挂 CI。

---

### 3.8 【P2】其它

| 编号 | 缺陷 | 位置 |
|---|---|---|
| **B-1** | Chrome 路径硬编码两份（`C:\Program Files\Google\Chrome\...`），换机器即全挂且报错隐晦 | `verify_defer_render.js:3`、`verify_frontend_diag.js:12` |
| **B-2** | `BASE + '/?debug=1'`：若 `BASE` 末尾带斜杠会拼成 `//?debug=1` | `verify_frontend_diag.js:108` |
| **B-3** | `readCompactEvents()` 整目录扫描调试日志，不按 session 隔离，依赖 run 脚本 `rm -rf debug` 兜底 | `verify_compaction_ledger.js:54-71` |
| **B-4** | 断言统计口径不一致：defer/diag 用 `results[]` 数组 + 逐条打印；compaction 用模块级 `pass/fail` 计数，失败时不列出全部条目 | 三份 verify |
| **B-5** | 自拟头文件哪里有其它字幕/中英 naming 不统一：`check()` 在 defer/diag 里签名是 `(name, pass, detail)`，compaction 里是 `(name, ok, detail)` 且返回值语义不同 | 同上 |
| **B-6** | 退出码语义（0/1/2）写在注释里但无统一文档 | 全部 |
| **B-7** | 假模型 `listen()` 失败未捕获，端口被占时只报「假模型未就绪」 | `fake_llm*.js` |

---

## 4. 优化方案

### 4.1 总纲

```
            ┌─────────────────────────────────────┐
            │  抽出共享基座（去重 + 集中修管线）   │
            │  e2e/lib/harness.sh                 │
            │  e2e/lib/harness.js                 │
            └───────────────┬─────────────────────┘
                            │ 三个套件改为 source 基座
        ┌───────────────────┼───────────────────┐
        ▼                   ▼                   ▼
  run_defer_render   run_frontend_diag   run_compaction
        └───────────────────┴───────────────────┘
                            │
                     run_all.sh（统一入口）
```

核心原则：**把「进程/端口/路径」这类易错且必须一致的机制收敛到唯一实现**，
套件脚本只保留「我这个场景特有的东西」（哪个假模型、哪个断言脚本、哪个端口）。

### 4.2 P0-1 修复：按端口反查 PID 来杀 + 启动前/退出后双闸门

> ⚠️ 本节的最终实现**与分析初稿不同**。初稿认为根因只是「子 shell PID」，修复方案是加 `exec`。
> 实机验证时发现第二层根因：**`$!` 根本不等于 Windows PID**（§3.1），因此改为
> **按端口反查 PID**，并额外加两道闸门。这是本轮最重要的认知修正。

三层防护：

**第 1 层 — 按端口反查 PID（主手段，唯一在本平台可靠）**

```bash
e2e_pids_on_port() {
  MSYS_NO_PATHCONV=1 netstat -ano 2>/dev/null | grep ":$1 .*LISTENING" | awk '{print $NF}' | sort -u
}
e2e_kill_port() {
  for p in $(e2e_pids_on_port "$1"); do
    MSYS_NO_PATHCONV=1 taskkill /PID "$p" /T /F >/dev/null 2>&1
  done
}
```

**第 1.5 层 — `exec` 与 `/T /F`（减少无用进程 + 兜底）**

`exec` 让子 shell 直接变成目标进程，少一层 wrapper；`/T /F` 对齐项目既有红线。
两者都不能单独解决第 2 层根因，故降级为辅助手段。

**第 2 层 — 启动前闸门 `e2e_require_free_port`**

端口脏则 fail-fast。**这是堵死假阳性链的关键一环**：
没有它时，端口被占 → 我们启动的实例 bind 失败 → 就绪探测却依然成功（打到别人的服务）
→ 整轮跑在错误对象上。宁可在这里报错，也不要跑一轮假的通过。

**第 3 层 — 退出后自检 `e2e_assert_port_free`**

不依赖「机制上应该没问题」，直接在 cleanup 后断言端口真的释放了：

```bash
e2e_assert_port_free() {
  local port="$1" secs="${2:-6}" i
  for i in $(seq 1 $((secs * 2))); do
    e2e_port_in_use "$port" || return 0
    sleep 0.5
  done
  echo "[e2e][FATAL] 端口 $port 在 cleanup 后仍被占用 —— 存在孤儿进程。"
  MSYS_NO_PATHCONV=1 netstat -ano 2>/dev/null | grep ":$port .*LISTENING" | sed 's/^/[e2e][FATAL]   /'
  return 1
}
```

> 第 3 层的价值：**把一个静默发生的缺陷转成显式失败**。
> 即便将来有人改坏了第 1/2 层，测试也会立刻报警而不是悄悄通过。
> 已用变异测试验证其有效性（§6.3）——故意清空清理登记表，它如期报 FATAL。

### 4.3 P0-2 修复：端口与数据目录按套件隔离

| 套件 | 服务端口 | 假模型端口 | 数据目录 |
|---|---|---|---|
| `defer_render` | 8399 | 8398 | `.run/.mowen-defer-render` |
| `frontend_diag` | 8397 | 8396 | `.run/.mowen-frontend-diag` |
| `compaction_ledger` | **8395** | **8394** | `.run/.mowen-compaction` |

数据目录原来三份共用 `.run/.mowen`，改为按套件派生，彻底排除 SQLite 单连接写冲突。

### 4.4 P0-3 修复：补 exactly-once 断言

用户气泡有稳定选择器 `#chatBody .tmsg.user`，可以精确计数而非 `indexOf`：

```js
/** 统计文案含 text 的【用户气泡】数量（不是字符串出现次数）。 */
async function countUserBubbles(page, text) {
  return page.evaluate(t => {
    const nodes = document.querySelectorAll('#chatBody .tmsg.user');
    let n = 0;
    for (const el of nodes) {
      if ((el.innerText || '').indexOf(t) >= 0) n++;
    }
    return n;
  }, text);
}
```

新增两条断言，直接堵住 §3.3 的两个失败模式：

| 断言 | 防的模式 |
|---|---|
| **第二条：用户气泡恰好渲染 1 次（不重复）** | 模式 A（本地渲染 + user_msg 补渲染 = 两条） |
| 第二条：由 user_msg 帧补渲染 | 模式 B 的一半（本地不渲染时服务端必须补） |

> 关于源码里那句「DOM 轮询无法稳定区分，仅作信息输出」：
> 不必强求区分气泡**来源**（那是服务端时序问题，应由抓帧验证），
> 但可以稳定断言**最终计数**（那是 DOM 事实）。二者不冲突——
> 「来源判别」保留为 INFO，「渲染次数」升级为硬断言。

### 4.5 P1-2 / P1-3 修复：fail-fast 与 finally 关浏览器

```js
async function selectTargetWorker(page, wid) {
  const ok = await page.evaluate(() => typeof window.selectWorker === 'function');
  if (!ok) throw new Error('window.selectWorker 未导出 —— 前端初始化失败，断言无意义');
  await page.evaluate(id => window.selectWorker(id), wid);
}
```

统一收尾（异常也保证关浏览器）：

```js
let browser = null;
try {
  browser = await chromium.launch({ executablePath: resolveChrome(), headless: true });
  // ... 所有断言
} catch (e) {
  reporter.error(e);
  process.exitCode = 2;
} finally {
  if (browser) await browser.close().catch(() => {});
}
```

### 4.6 P1-4：统一入口 `run_all.sh`

串行跑三个套件（不并发——SQLite 单连接 + 端口都在本机），汇总成一张表，
单一退出码便于挂 CI：

```bash
bash e2e/run_all.sh
# ─────────────────────────────────────────
#  套件                结果   耗时
#  ────────────────────────────────────────
#  defer_render        PASS   42s
#  frontend_diag       PASS   38s
#  compaction_ledger   PASS   21s
#  ────────────────────────────────────────
#  汇总：PASS=3 FAIL=0   退出码=0
```

### 4.7 方案 Pros / Cons

| 方案 | Pros | Cons | 结论 |
|---|---|---|---|
| **A. 维持现状，只给每个脚本打补丁** | 改动小、审阅快 | P0-1 会被复制三份；下次新增套件依然踩同样的坑 | ❌ 不采纳 |
| **B. 抽共享基座 + 三套件改为声明式配置** | 机制类缺陷只有一处实现；新增套件 ~20 行；后置自检可防回归 | 需重写 3 个编排脚本；首次落地风险高于打补丁 | ✅ **采纳** |
| **C. 换成 Playwright Test Runner（`@playwright/test`）** | 原生并发/重试/报告/ fixture | 需引入 npm 依赖与 `playwright.config.ts`；现有「Go 服务 + 假模型」进程拓扑不在其 fixture 模型内；Windows 下 node_modules 需重新安装 | ⏸ 暂不采纳：收益主要在报告层，可用 `run_all.sh` 低成本覆盖；进程治理才是当前痛点 |
| **D. 用 Docker 隔离每套进程/端口** | 彻底消除端口与 DB 冲突 | Windows 本地开发环境不是 Docker-first；构建镜像会拖慢 e2e | ❌ 不采纳 |

---

## 5. 实施记录

### 5.1 新增文件

| 文件 | 行数 | 职责 |
|---|---|---|
| `e2e/lib/harness.sh` | ~200 | 共享编排基座：路径、端口探测、进程治理、就绪等待、建 worker、汇总 |
| `e2e/lib/harness.js` | ~150 | 共享断言基座：Chrome 解析、URL 拼接、fail-fast 选人、DOM 计数、`finally` 收尾 |
| `e2e/run_all.sh` | — | 统一入口：脏端口预检 + 串行跑四套件 + 汇总表 + 单一退出码 |
| `e2e/run_harness_selfcheck.sh` | — | 基座自检入口（无需后端，~3s） |
| `e2e/verify_harness_selfcheck.js` | ~80 | 合成 DOM 上的反例自证（R7 计数能否发现重复气泡） |
| `docs/frontend-e2e-analysis.md` | 本文 | 分析与方案 |

### 5.2 改造对照

| 项 | 改造前 | 改造后 |
|---|---|---|
| 编排脚本 | 3 份各 81~92 行，~81% 逐行重复 | 各自 ~35 行，只声明端口 / 假模型 / 断言脚本，机制全部下沉到 `harness.sh` |
| 进程清理 | `taskkill /PID $! /F`（无效，见 §3.1） | 按端口反查 PID + `/T /F`；`exec` 与 PID 兜底为辅 |
| 清理有效性验证 | 无 | 退出后 `e2e_assert_port_free` 断言端口已释放，失败即 ERROR |
| 启动前保护 | 无 | `e2e_require_free_port`：端口脏则 fail-fast |
| 端口分配 | `compaction` 与 `frontend_diag` **同为 8397/8396** | 8399/8398 · 8397/8396 · **8395/8394** 三套互不重叠 |
| 数据目录 | 三套件共用 `.run/.mowen` | 按套件派生 `.mowen-defer-render` / `-frontend-diag` / `-compaction` |
| 浏览器断言 | `domHas` 用 `indexOf`，无重复检测 | `#chatBody .tmsg.user` DOM 计数，新增 2 条 exactly-once 硬断言 |
| 前置条件 | `selectWorker` 缺失时静默跳过 | 抛错 fail-fast（R6） |
| 异常路径 | `process.exit(2)`，浏览器泄漏 | `finally { browser.close() }`（R5） |
| Chrome 路径 | 两份硬编码绝对路径 | `resolveChrome()`：环境变量 + 候选路径探测 + 清晰报错 |
| 入口 | 无统一入口 | `bash e2e/run_all.sh`（也可指定单套件） |
| 断言总数 | 30（6+13+11，其中 6 条核心命题失效） | **45**（10+11+13+11，含 10 条基座自证） |

### 5.3 过程中踩到并修掉的三个坑

1. **`e2e_create_worker` 的进度 `echo` 打到 stdout**
   ——以 `WID="$(e2e_create_worker ...)"` 调用时，命令替换把 `[e2e] worker = xxx` 连同真实 id
   一起捕获，workerId 变成 `w-xxxw-xxx`（日志里能看出两次 id 首尾相接），
   后续 `PUT /config` 与 `/chat` 全部 404。**修：进度信息一律走 `>&2`。**

2. **调试日志目录少了一层**
   ——`server.exe` 以 cwd 为「父目录」，自己会在其下再建 `.mowen` 作为数据根目录，
   所以 debug 实际落在 `$DATA_DIR/.mowen/debug`。写成 `$DATA_DIR/debug` 时
   11 条断言里唯一失败的是「至少发生 1 次压缩」（扫不到事件），而压缩其实**真的发生了**。
   > 这个失败很容易被误读成「压缩功能坏了」，实际纯粹是测试脚手架的路径算错。
   > 已在脚本里就地写明原因。

3. **汇总表分隔行渲染成 `| | | | |`**
   ——`printf '| %.0s' {1..22}` 的用法有误，改为 `printf '|%s|%s|%s|' "$(printf '%.0s-' {1..22})" ...`。

---

## 6. 验证

### 6.1 `bash e2e/run_all.sh`（全量，退出码 0）

```
| 套件               | 结果 | 耗时 |
|----------------------|--------|--------|
| harness_selfcheck    | PASS   | 3s |
| defer_render         | PASS   | 33s |
| frontend_diag        | PASS   | 49s |
| compaction_ledger    | PASS   | 23s |
| 总计               | PASS   | 109s |

[e2e] 退出码 = 0
```

断言分布：**10**（基座自证）+ **11**（延迟渲染）+ **13**（日志门控）+ **11**（压缩防失忆）= **45 条**。
跑完后 `8394~8399` 六个端口监听数均为 **0** —— 孤儿残留已根治。

### 6.2 新增核心断言确实生效

`defer_render` 的 exactly-once 两条在真实场景下的取值：

```
PASS  第一条：气泡恰好 1 个（无重复渲染）  :: count=1
PASS  第二条：忙时不本地渲染（关键断言）  :: 提交后 900ms 气泡数=0
PASS  第二条：由服务端 user_msg 帧补渲染  :: t+5419ms
PASS  终态：第二条气泡恰好 1 个（既不重复也不丢失）  :: count=1
```

### 6.3 反例自证（证明「能通过的断言」不是永远通过的断言）

一条永远 PASS 的断言等于没有断言。两条防线都做了变异测试：

**R7（DOM 计数能否发现重复气泡）** —— `verify_harness_selfcheck.js` 在合成 DOM 里放
**2 个相同文案的用户气泡**（旁边再放助手气泡与 notice 也含同文案），要求计数返回 2：

```
PASS  R7 计数：重复的用户气泡被数成 2 个  :: count=2
PASS  R7 计数：只数用户气泡（助手/notice 中的同文案不计）
```

> 若把选择器写成 `.tmsg`（而非 `.tmsg.user`），这里会得到 4 —— 即 P0-3 的防线会被
> 这条自检当场抓出来，而不是等到线上出重复气泡。

**R3（退出后端口自检能否发现清理失效）** —— 变异脚本故意清空端口登记表与 PID 列表
（模拟改造前的缺陷），后置自检如期报警：

```
[e2e][FATAL] 端口 8393 在 cleanup 后仍被占用 —— 存在孤儿进程。
[e2e][FATAL]     TCP 127.0.0.1:8393 ... LISTENING  14492
✅ 变异被检出 —— R3 防线有效
```

### 6.4 Go 侧回归

`go build ./...` ✅ · `go vet ./...` ✅ · `go test ./...` 全绿（本轮未改动 Go 代码，
按项目纪律仍例行验证）。

---

## 附录 A：缺陷 ↔ 代码位置索引

> 行号为**改造前**的位置；这些缺陷现已在 `e2e/lib/harness.sh` / `harness.js` 中集中修复，
> 保留索引便于回溯与审计。

| 缺陷 | 原位置 |
|---|---|
| P0-1 缺 `/T` | `run_defer_render.sh:36`、`run_frontend_diag.sh:39`、`run_compaction_ledger.sh:38` |
| P0-1 子 shell 未 exec | `run_defer_render.sh:56`、`run_frontend_diag.sh:59`、`run_compaction_ledger.sh:59` |
| P0-2 端口撞车 | `run_compaction_ledger.sh:26-27` ⟷ `run_frontend_diag.sh:27-28` |
| P0-2 共享数据目录 | 三份 `run_*.sh` 均 `cd "$RUNDIR"` 且 `.mowen` 无后缀 |
| P0-3 无重复断言 | `verify_defer_render.js:34, 54, 106-109` |
| P1-2 无 fail-fast | `verify_defer_render.js:26-28`、`verify_frontend_diag.js:45-47` |
| P1-3 异常泄漏浏览器 | `verify_defer_render.js:126`、`verify_frontend_diag.js:135` |
| B-1 Chrome 硬编码 | `verify_defer_render.js:3`、`verify_frontend_diag.js:12` |
| B-2 URL 拼接 | `verify_frontend_diag.js:108` |

## 附录 B：e2e 编写红线（新增）

| # | 红线 | 理由 |
|---|---|---|
| **R1** | **清理进程按【端口】反查 PID（`netstat -ano \| grep LISTENING`），不要依赖 `$!`** | 实机核出：Git Bash 下 `$!` ≠ Windows PID（`$!`=1626 / 真实 PID=23800），`taskkill $!` 直接报「没有找到进程」。依赖 `$!` 的方案必然失效 |
| **R2** | `taskkill` 一律带 **`/T /F`** | 项目既有红线：`MSYS_NO_PATHCONV=1 taskkill /PID X /F /T`。不带 `/T` 只杀指定进程，不杀子进程树 |
| **R3** | 套件退出后**必须断言端口已释放**（`e2e_assert_port_free`） | 孤儿进程不会让测试失败，它会让下一轮连到**旧二进制**并报 PASS —— 假阳性比 FAIL 危险得多 |
| **R4** | 每个套件的**端口与数据目录必须唯一** | 本机 SQLite 单连接，并发写会 `database is locked` |
| **R5** | 浏览器断言脚本必须 `finally { browser.close() }` | 异常路径泄漏 headless Chrome |
| **R6** | 关键前置条件（如 `window.selectWorker`）不满足时 **fail-fast**，不得跳过继续跑 | 跳过会产生假通过或无意义失败 |
| **R7** | 断言「数量」用 DOM 计数（`querySelectorAll().length`），**不用 `innerText.indexOf`** | `indexOf` 返回布尔，天然掩盖重复渲染 |
| **R8** | `pwd -W` 取路径；给 node 传路径必须是 Windows 风格 | Git Bash 的 `/d/...` 会让 Windows node 报 `MODULE_NOT_FOUND` |
| **R9** | 服务进程必须设 `NO_PROXY=127.0.0.1,localhost` | Go 走系统代理会 connect refused |
| **R10** | worker 名带随机后缀 | 数据目录跨次复用，重名会被 `DUPLICATE_NAME` 拒绝 |
| **R11** | 供 `$(...)` 捕获的函数，**进度信息必须打到 stderr**（`>&2`） | 本轮踩坑：进度 `echo` 打到 stdout 被一并捕获，workerId 变成 `[e2e] worker = xxxw-xxx`，后续请求全部 404 |
| **R12** | 新增断言必须配一条**反例自证**（能否被证伪） | 永远 PASS 的断言等于零守护；合成 DOM / 变异脚本是低成本实现方式 |
