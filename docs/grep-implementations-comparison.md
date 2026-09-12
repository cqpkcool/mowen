# agent/ 下各项目 grep 实现对比与最优方案推荐

> 调研范围：`D:/dev/gencode/workspace/agent/grok/agent/` 下的 7 个 agent 项目 +
> 当前项目 `mowen-go-v`（Go 后端 + JS 前端）。
> 目标：横向对比各项目的「文件内容/文件名检索工具」实现，提炼能力矩阵，给出
> **推荐最优方案**，并落到本项目 `mowen-go-v` 的可执行改造计划。

---

## 1. 术语与口径（避免歧义）

| 术语 | 定义 |
|---|---|
| grep 工具 | 提供给 LLM 调用的、按正则/字面量检索文件内容或文件名的 tool（schema 名为 `grep`/`search`/`search_files`）。 |
| 引擎 | 实际执行检索的程序。分三类：**A. 纯 Go/语言原生遍历**（无外部依赖）；**B. ripgrep(`rg`) 子进程包装**；**C. 系统 `grep`/`find` 回退**。 |
| gitignore 语义 | 是否自动跳过 `.gitignore` 中声明的文件/目录（rg 默认行为），以及是否读取工程级 ignore 文件。 |
| 输出保护 | 对超长行、超大文件、过多匹配做截断/封顶，防止单次调用撑爆上下文。 |
| 零匹配引导 | 当 0 命中时，是否主动给出「可能是大小写/隐藏文件/正则元字符」的修正提示。 |
| 上下文行 | `-A/-B/-C`（后/前/前后 N 行）能力。 |

---

## 2. 各项目实现画像

### 2.1 opencode（TypeScript / Effect 框架）— `packages/core/src/tool/grep.ts` + `ripgrep/binary.ts`
- **引擎**：**B（rg 子进程）**。工具层 `grep.ts` 只负责 schema/权限/格式化，真正检索委托给 `Ripgrep.Service`。
- **rg 二进制自举**：`binary.ts` 内置版本 **15.1.0**，按平台（含 `x64-win32`/`arm64-win32` 的 zip）从 GitHub release 下载、解压、缓存到 `Global.Path.bin`；若系统 `which rg` 命中则直接复用。
- **参数 schema**：`pattern`（必填，正则）、`path`（相对目录，缺省为当前 Location）、`include`（glob）、`limit`（最大匹配数）。
- **输出**：`FileSystem.Match[]`，格式化为 `path:` / `  Line N: text` 的紧凑文本；无上下文行、无字节封顶（依赖 rg 的 `limit` 行数）。
- **gitignore**：rg 默认尊重 `.gitignore` 与隐藏目录；额外 `--hidden` 以覆盖隐藏文件。
- **取消/超时**：依托 Effect 的 `ChildProcess` Stream，由上层生命周期管理。
- **评价**：实现清爽、可移植性强（自带 rg），但功能面偏薄（无 `-C`、无字面量开关、无零匹配引导）。

### 2.2 pi / `@earendil-works/pi-agent-core`（TypeScript）— `packages/coding-agent/src/core/tools/grep.ts`
- **引擎**：**B（rg 子进程）**，`ensureTool("rg")` 解析/下载 rg；失败则直接 reject（不回退系统 grep）。
- **参数 schema**：`pattern`、`path`、`glob`、`ignoreCase`、`literal`（字面量 `-F`）、`context`（-C 前后行）、`limit`（默认 100）。
- **输出保护（最细致之一）**：
  - 单行长行截断 `truncateLine()` 到 `GREP_MAX_LINE_LENGTH`；
  - 整体输出字节封顶 `DEFAULT_MAX_BYTES`（KB 级）；
  - 命中数封顶 `limit`，超限给出「Use limit=N 获取更多」提示；
  - 行截断/字节截断/命中封顶分别用 `details` 标记，UI 可呈现。
- **取消**：完整支持 `AbortSignal`，监听 `abort` → `child.kill()`。
- **可插拔**：`GrepOperations` 接口（`isDirectory`/`readFile`）允许把检索委托到远端（如 SSH），不绑定本地 fs。
- **gitignore**：rg 默认尊重；`--hidden` 覆盖隐藏文件。
- **评价**：在「输出保护 + 取消 + 可插拔」维度上最完整，是本项目最值得对标的对象。

### 2.3 hermes-agent（Python）— `tools/file_operations_search.py`（`SearchMixin`）
- **引擎**：**B 优先，C 回退**。先 `rg`，无 `rg` 时回退 `grep`/`find`（含 `find ... -prune` 路径级剪枝）。
- **这是最稳健、最工程化的实现**，亮点：
  - **rg 解析缓存 + 版本探测**：`_resolve_command("rg")` 缓存路径；`_modified_rg_capability_error` 要求 **rg ≥14** 才支持按修改时间精确排序（否则报可操作错误）。
  - **macOS TCC 保护目录剪枝**：递归搜索 `$HOME`/`/` 等根时，自动排除 `Desktop/Documents/...`，避免触发未授权隐私弹窗（仅 warning，绝不丢数据）。
  - **根级并发准入**：每 `(backend, root)` 同时只允许一个遍历（`threading.Condition`），避免多搜索互相踩踏。
  - **零匹配引导 `_zero_match_probe`**：0 命中时依次用 `-i`（大小写）、`--hidden --no-ignore`（隐藏/被 ignore）、`-F`（正则元字符）做代价极低的 count 探测，返回第一条命中提示。
  - **多行正则自动 `-U`**、`--max-columns 2000` 防巨型单行、**超时**（exit 124 识别）、**SIGPIPE(141) 良性判定**（head 截断导致的退出码忽略）。
  - **多路径解析**：`path` 含逗号/空格时拆成多根分别搜再合并，标注 skipped 缺失项。
  - **输出保护**：`content` 截断到 500 字符/行。
- **评价**：防御面最全（权限、并发、超时、错误分类、零匹配引导），但复杂度也最高，是「生产级健壮性」的标杆。

### 2.4 grok-build（Rust）— `crates/codegen/xai-grok-tools/src/grep/`
- **引擎**：**B（rg 子进程）**，`grep/ripgrep.rs` 的 `rg_path()` 解析/下载 rg，主流程 `grep/mod.rs` spawn rg。
- **参数**：`pattern`、`path`、`glob`、`output_mode`（content/files）等，由 `ToolRegistryBuilder` 注册为 schema 工具。
- **能力面**：与 opencode 同族——rg 默认 gitignore 语义，功能偏标准；无 explicit 的 `-C`/字面量/零匹配引导（取决于其 schema 暴露了哪些 rg flag）。
- **评价**：稳健的 rg 包装，工程化好，但相对 opencode 没有「二进制自举下载」那条额外保险（依赖运行环境已装 rg）。

### 2.5 mowen-go-v（本项目，Go）— `src/internal/tool/impl/file_tools.go:261 NewGrepTool`
- **引擎**：**A（纯 Go 原生遍历）**，`filepath.WalkDir` + `regexp` 逐行匹配，**不依赖任何外部程序**。
- **参数**：`pattern`、`path`、`glob`、`output_mode`(content/files)、`case_insensitive`、`head_limit`(默认 80)。
- **忽略策略**：`isIgnored()` **硬编码**目录名：` .git / node_modules / target / .idea / __pycache__ / .gradle`。
- **输出保护**：单行超 400 字符截断；`2MB` 以上文件跳过；按 `head_limit` 封顶。
- **缺失能力**：
  - ❌ 不读 `.gitignore`/`.ignore`（只靠硬编码目录名）；
  - ❌ 无超时与可取消（大仓库 `WalkDir` 可能长时间阻塞，且不被调用方中断）；
  - ❌ 无 `-A/-B/-C` 上下文行；
  - ❌ 无零匹配引导；
  - ❌ 无字节级总输出封顶（仅靠行数 + 单行截断）。
- **评价**：零依赖、可移植、改起来简单，但健壮性/语义完整度在 7 个项目中处于**最底层**。

### 2.6 codex（Rust / shell-based）— 无独立 grep 工具
- **结论**：codex 是 **shell-first agent**，没有专门 `grep` tool；模型通过 `bash` 工具直接跑 `rg`/`grep` 命令（grep/rg 仅出现在测试 fixture 的命令字符串里，如 `rg TODO`）。
- **评价**：不在「工具实现」对比范畴，但印证了一个事实——**主流 agent 都把检索交给 rg 子进程**，而非自己写遍历。

### 2.7 headroom（Rust + Python / proxy 层）— 非 grep 工具，而是 grep 输出的「压缩器」
- **结论**：headroom 不是 agent，而是**坐在 agent 前的上下文预算/压缩代理**。它**不实现检索**，而是拦截工具结果：
  - `crates/headroom-core/src/transforms/search_compressor.rs`：压缩 search/grep 类工具的输出，控制 token 占用；
  - `proxy/interceptors/astgrep.py`：把冗长 `Read` 输出替换为 ast-grep 抽取的函数/类签名大纲。
- **评价**：提供「grep 结果后处理压缩」这一独特维度——本项目若担心 grep 撑爆上下文，可借鉴其「结果侧压缩」思路（而非只靠工具侧截断）。

---

## 3. 能力矩阵

| 维度 | opencode | pi | hermes-agent | grok-build | **mowen-go-v（本项目）** | codex | headroom |
|---|---|---|---|---|---|---|---|
| 引擎 | rg(B) | rg(B) | rg(B)+grep(C) | rg(B) | **纯Go(A)** | shell | 无(压缩) |
| rg 二进制自举下载 | ✅ | ✅(ensureTool) | ❌(用环境) | ❌(用环境) | N/A | N/A | N/A |
| gitignore 语义 | ✅(默认) | ✅(默认) | ✅(默认) | ✅(默认) | ❌(硬编码目录) | ✅(靠 rg) | N/A |
| 文件名检索 files_only | ❌ | ❌ | ✅ | ✅ | ✅ | ✅ | N/A |
| 上下文行 -C | ❌ | ✅ | ✅ | 视schema | ❌ | ✅ | N/A |
| 字面量 -F | ❌ | ✅ | ✅ | 视schema | ❌ | ✅ | N/A |
| 大小写 -i | ❌ | ✅ | ✅(probe) | 视schema | ✅ | ✅ | N/A |
| 超时/取消 | Effect流 | ✅AbortSignal | ✅(124/Signal) | 视实现 | ❌ | 由shell | N/A |
| 单行长行截断 | ❌ | ✅ | ✅(500) | 视实现 | ✅(400) | ✅ | ✅(压缩) |
| 总输出字节封顶 | ❌ | ✅ | ❌(行数) | 视实现 | ❌ | — | ✅ |
| 命中数封顶 limit | ✅ | ✅ | ✅ | ✅ | ✅(80) | — | N/A |
| 零匹配引导 | ❌ | ❌ | ✅(3探针) | ❌ | ❌ | — | N/A |
| 跨平台/权限剪枝 | ❌ | ❌ | ✅(macOS TCC) | ❌ | ❌ | — | N/A |
| 多路径合并 | ❌ | ❌ | ✅ | ❌ | ❌ | — | N/A |
| 结果侧压缩 | ❌ | ❌ | ❌ | ❌ | ❌ | — | ✅ |

---

## 4. 关键设计维度深入

> 下列维度是「工具好坏」的真正分水岭，按优先级排序。

### R1. gitignore 语义（最该补的）
纯 Go 硬编码目录名的代价：用户 `.gitignore` 里的 `dist/`、`*.log`、私有忽略项全部命中，grep 结果充满噪声、且可能泄漏被 ignore 的敏感文件。**rg 默认即尊重 `.gitignore`+`.ignore`+隐藏目录**，改 rg 子进程可免费获得该语义。

### R2. 超时与可取消（健壮性的底线）
本项目 `WalkDir` 在大仓库/网络挂载盘上可能阻塞数分钟且无中断入口。hermes 用 exit 124 识别超时、pi 用 `AbortSignal`，都应借鉴。**最低要求**：给检索设硬超时（如 30s）+ 上下文取消钩子。

### R3. 输出保护（防撑爆上下文）
三道闸门最稳：**单行长行截断**（pi 2000 上限、本项目 400、hermes 500）→ **总字节封顶**（pi 的 `DEFAULT_MAX_BYTES`）→ **命中数封顶**（已有 limit）。headroom 进一步在「结果侧」做 token 压缩，可作为补充而非替代。

### R4. 上下文行 -C / 字面量 -F / 大小写 -i
pi 与 hermes 都暴露 `-C`；hermes 还把「多行正则自动 -U」「-F 字面量」做成默认友好。本项目缺 `-C` 是高频痛点（定位错误点时常需看前后行）。

### R5. 零匹配引导（对 LLM 最友好）
hermes 的 `_zero_match_probe` 是体验分水岭：0 命中时主动告诉模型「可能是大小写/隐藏文件/正则元字符」，显著降低无效重试轮次。成本低（三次 count-only rg），收益高。

### R6. 跨平台与权限剪枝
仅 hermes 处理 macOS TCC 保护目录；Windows 上本项目用的是 Go 原生路径，需注意原生路径（如 `C:/...`）与 MSYS 路径（`/c/...`）的分辨——opencode/pi 的 rg 包装都显式处理了 `rg.exe` 与 native 路径。

---

## 5. 推荐最优方案

> 结论先行：**不要继续在纯 Go 遍历上打补丁，改为「rg 子进程包装」为主、纯 Go 为可选回退的混合方案**，并按优先级吸收 pi（输出保护/取消/字面量）与 hermes（零匹配引导/超时/权限剪枝/错误分类）的设计。

### 5.1 为什么选 rg 子进程（而非纯 Go）
| 方案 | 优点 | 缺点 | 结论 |
|---|---|---|---|
| 纯 Go 遍历（现状） | 零依赖、改起来快 | 不读 gitignore、无超时、慢、需手写全部语义 | ❌ 不推荐继续主用 |
| rg 子进程（推荐） | 免费获得 gitignore/隐藏/极速/多编码/`-C -F -i`；生态成熟 | 需 rg 可用（自带自举下载即可解） | ✅ 推荐 |
| 系统 grep/find 回退 | 兜底 | 语义与 rg 不一致、慢、易踩路径坑 | 仅作最后兜底 |

### 5.2 推荐架构（落到本项目的 4 层）
1. **引擎层**：`resolveRG()` 先查环境 `rg`（含 Windows 的 `rg.exe`、cargo/scoop/winget 候选路径），缺失则自举下载（学 opencode 的版本固定 + 平台分发包）。失败时回退到现有纯 Go 遍历（保底可用）。
2. **执行层**：spawn `rg --json --line-number --with-filename --hidden --max-columns=2000`，按需拼 `-i`/`-F`/`-C N`/`--glob`。
3. **保护/语义层**（核心差异点）：
   - 硬超时 30s + `context` 取消（`cmd.Process.Kill`）；
   - 单行长行截断（与现有 400 对齐，或提至 2000 配 `--max-columns`）；
   - 总字节封顶（吸收 pi 的 `DEFAULT_MAX_BYTES`）；
   - 命中数 `limit`（保留现有 head_limit，默认 80→建议 100）；
   - 零匹配引导：0 命中时跑 `-i`/`--hidden --no-ignore`/`-F` 三次 count 探测，回提示（吸收 hermes）；
   - exit 124 识别为超时、exit 2 仅当无 payload 时判失败（吸收 hermes 的错误分类）。
4. **结果侧（可选）**：借鉴 headroom，对超长 grep 输出做 token 压缩后再入上下文。

### 5.3 参数 schema 推荐（向后兼容现有调用）
保留：`pattern, path, glob, output_mode(content|files), case_insensitive, head_limit`。
**新增**：`context`(前后行 N)、`literal`(字面量)、`timeout`(可选秒，默认 30)、`hidden`(是否含隐藏，默认 true)。
`files` 模式：用 `rg --files -g` 实现文件名检索（补上当前缺失的「按文件名找文件」健全性）。

---

## 6. 对本项目 mowen-go-v 的可执行改造计划

> 改动集中在一个新文件 `src/internal/tool/impl/grep_rg.go`，`file_tools.go` 的 `NewGrepTool` 改为「优先 rg，缺失回退纯 Go」。纯 Go 遍历保留为 `grepFallback`。

1. **`resolveRG()`**：环境探测 + 自举下载缓存（固定 rg 版本，平台映射 win/linux/darwin）。
2. **`buildRGArgs()`**：按 schema 拼参数（含 `-C`/`-i`/`-F`/`--glob`/`--max-columns`/`--json`）。
3. **`runRG()`**：`exec.CommandContext(ctx, rg, args...)` 实现超时+取消；流式读 `--json` 逐行解析为 `{path,line,text}`；做字节封顶与行截断；exit 124→超时错误、exit 2→仅当无 payload 判失败。
4. **`zeroMatchProbe()`**：0 命中时三次 count-only 探测，返回可操作提示字符串。
5. **`NewGrepTool` 改造**：`Execute` 内先 `rg, err := resolveRG()`；`err==nil` 走 `runRG`，否则走原纯 Go `grepFallback`（保证无 rg 环境仍可用）。
6. **`isIgnored` 保留**仅作回退路径使用；主路径交给 rg 的 gitignore 语义。
7. **e2e/单测**：新增 `grep_rg_test.go`（rg 命中、零匹配引导、超时、`-C`、files 模式）；Playwright 回归「grep 走 rg 且尊重 .gitignore」。
8. **server.exe 重编** + e2e 全绿。

### 取舍说明（pros/cons）
- ✅ 一次性补齐 gitignore/上下文行/取消/零匹配引导，与主流 agent（opencode/pi/hermes/grok-build）对齐；
- ✅ 不破坏现有调用（schema 向后兼容），纯 Go 兜底保证可移植；
- ⚠️ 引入 rg 外部依赖：用「自举下载 + 纯 Go 兜底」把风险压到最低；
- ⚠️ 复杂度上升：集中在单一新文件，不污染 `file_tools.go` 既有逻辑。

---

## 7. 一句话总结

7 个外部项目中 **6 个（opencode / pi / hermes-agent / grok-build / codex / headroom 的检索语义）都把检索交给 ripgrep 子进程**，只有**本项目 mowen-go-v 仍在纯 Go 遍历**。最优路径：**改为主用 rg 子进程（自带二进制自举 + 纯 Go 兜底），并吸收 pi 的输出保护/取消与 hermes 的零匹配引导/超时/错误分类**，按 §6 计划落地即可让本项目 grep 从「最底层」跃升到「生产级」。
