# Git 代码管理功能

循环进化系统「工作区即 git 仓库」这一块的完整口径：分支只读显示、分支管理弹层、初始化仓库、每轮改动统计（影子快照）、任务级回退。本文是这块的**唯一出处**，改行为先改这里。

## 1. 分工与不变量

一个 worker 的工作目录（`dirFor` = `common.ResolveWorkerWorkingDir`，与文件沙箱同一口径）可以是一个真实 git 仓库。围绕它有两条互不打架的读路 + 两条写路：

| 路径 | 位置 | 是否 spawn git | 频率 |
|------|------|----------------|------|
| 只读分支（芯片） | `filesnap.Branch` / `ListBranches` | **绝不** | 每次切会话 / 打开弹层 |
| 影子快照（改动统计） | `filesnap.Snapshooter`（分离式影子库） | 是 | 每轮开工/收尾 + 轮询 |
| 真实仓库写操作 | `filesnap/worktree.go`（checkout/init/commit） | 是 | 用户点按钮才跑 |
| 任务级回退 | `filesnap/restore.go`（读影子库 → 写工作区文件） | 是（`ls-tree` + 一条 `cat-file --batch`） | 用户点回退才跑 |

四条承重不变量：

1. **高频读数零 spawn**：`branch.go` 直读 `.git/HEAD`、`refs/heads/`、`packed-refs`。Windows 起子进程几十毫秒起步，而这几个本来就是几十字节文本；没装 git 的机器分支照样显示。代价是不感知 rebase/冲突中间态——这里要的是「在哪个分支」，不是「git 状态机走到哪一步」。`branch.go` 里「不得出现 os/exec」有围栏钉着。**linked worktree 要跟两跳**：`.git` 文件 → 各自 gitdir（HEAD 在这，同一仓库的不同 worktree 此刻就在不同分支上）→ `commondir` 一跳（`refs/heads` 与 `packed-refs` 的真身，git 2.39 实测 linked gitdir 里根本没有 refs/——不跟这跳清单恒空，弹层误报「零提交」、检出被「分支不存在」误拒、init 守卫放行已有提交的库）。
2. **问不出来就不显示**：芯片少显示一次可以接受，显示一个猜出来的目录名/分支名不行（见 §3 三态）。
3. **检出绝不 --force**：脏工作区让 git 自己拒绝，报错原文回给用户，而不是替他丢掉未提交改动。
4. **本机没有 git 就不摆出 git 功能**：`git` 与 `repo` 是两个正交事实，前端据此把**整类** git 入口收起（§3b）。装了 git 但没建仓 ≠ 没有 git。

## 2. 路由清单

全部挂在 `PREFIXES = ["/api/ai/workers"]` 下，`:id` 为 worker id。

| 方法 路径 | handler | 作用 | spawn |
|-----------|---------|------|-------|
| `GET  /:id/workspace` | `workspaceInfo` | 目录名 + 当前分支 + `repo` | 否 |
| `GET  /:id/workspace-diff` | `workspaceDiff` | 在飞轮次至今的改动（进度芯片） | 影子库 |
| `GET  /:id/workspace/branches` | `workspaceBranches` | 本地分支清单 + current + git 可得性 | 否 |
| `POST /:id/workspace/checkout` | `workspaceCheckout` | 检出本地分支 | 是 |
| `POST /:id/workspace/branch-create` | `workspaceBranchCreate` | 新建并立即切过去；重名与零提交仓库都 409 | 是 |
| `POST /:id/workspace/init-plan` | `workspaceInitPlan` | 量级测量 + LLM 生成 `.gitignore` 预览，**不写盘** | 否（仅读目录） |
| `POST /:id/workspace/init-apply` | `workspaceInitApply` | 落盘用户确认的清单 + init + 首次提交 | 是 |
| `POST /:id/workspace/workdir-switch` | `workspaceWorkdirSwitch` | 换这个员工的工作目录：只收绝对路径 + 危险目录拒绝 + 目录不存在则建 | 否 |
| `GET  /:id/workspace-file-diff` | `workspaceFileDiff` | 一个文件在**某一轮**里的逐行增减（改动明细那一行点开） | 影子库 |
| `GET  /:id/workspace/task-revert-plan` | `workspaceTaskRevertPlan` | 任务级回退**预览**：这条链动过的路径逐条标注写回/删除/跳过 + 字节数 + 「之后又被改过」，一个字节都不写 | 影子库（`ls-tree`） |
| `POST /:id/workspace/task-revert` | `workspaceTaskRevert` | 真的落盘：服务端**自己重算**那份清单再执行，逐文件回报失败 | 影子库（`ls-tree` + `cat-file`） |

「在资源管理器中打开目录」不新开端点，复用既有 `POST /:id/files/open`（沙箱内解析，`path` 缺省即工作目录根）。

## 3. 只读芯片：三态口径

`GET /workspace` 返回 `{dir, name, branch, repo}`。`branch` 与 `repo` 组合回答三个不同问题，前端据此画三种结果——**第三种「不知道」绝不能画成「没有」**：

- `repo=true` + `branch` 非空 → 正常画分支芯片。
- `repo=false` → 确定不是 git 仓库，画「没有可用的本地分支」说明芯片（这是结论，点开走「初始化仓库」一支）。
- `repo=true` + `branch` 为空 → 是仓库但 HEAD 读不出（游离 HEAD 写坏 / 半截 `.git`）→ 什么都不画。

`ListBranches` 的 `current` 只在「HEAD 指向的 ref 真的存在于 refs 里」时给值：刚 init 无提交 → 空列表空 current；detached HEAD → 空 current（不拿 sha 冒充分支名）。

## 3b. `git` 键：本机有没有 git，以及整类隐藏

`GET /workspace` 的 `repo` 说的是「这个目录是不是仓库」，`git` 说的是「这台机器有没有 git 二进制」（`HasGitBin`，纯本机事实，与目录无关）。两者**正交**，所以是两个键而不是一个：`git=false` 时 `repo` 照样可以是 `true`，此时如果只发 `repo`，前端会画出一枚「没有可用的本地分支」说明芯片——把「没装 git」误报成「没建仓」，并把用户引进一条注定失败的「初始化仓库」回路。

判据 `S.gitAvailable` 三态：`null`=还没问到 / `true`=有 / `false`=**确认**没有。`gitUiOn()` 只在 `!== false` 时为真——**没问到 ≠ 没有**，绝不因为一次请求失败就把功能整片抹掉。

`git=false` 时**整类** git 入口不渲染（不是禁用，也不是渲染后再报错）：

| 入口 | 收口位置 |
|------|----------|
| 分支芯片 + 「无分支」说明芯片 | `paintWorkspaceChips` 在目录芯片之后 `if (!gitUiOn()) return;`（一枚早返回覆盖整族） |
| 分支弹层 `manage` / `init` 两支 | `openBranchPop` 首行按 mode 放行 `dir`、其余直接返回（目录一支不是 git 功能，保留） |
| 改动明细行的逐行 diff 入口 | `fileDiffable` 加 `!gitUiOn()` 分支，`filePopRow` 的 title 说清「本机没有可用的 git」 |
| 任务行的回退按钮 | `canRevert === true && gitUiOn()` 才建节点 |

后端不靠这道闸门保安全：`requireGitBin` 是回退的第 4 道闸（`GIT_UNAVAILABLE`），检出/新建/初始化本来就有各自的前置判定。前端隐藏只是「不摆出这台机器做不到的事」，直连 API 的人仍然拿不到假成功。

`git` 变 false 的那一次会顺手重画任务列表（`setGitGate` 里 `loadSessionTasks()`）：按钮是每一行独立构造的，芯片收得了自己，收不了别人的行。

## 4. 影子快照（改动统计）

与工作区真实 `.git` 完全分离：影子库建在 `<数据根>/shadow/<工作区绝对路径哈希>`，`git init --bare` 产出，**只写对象库 + 索引，从不产生 commit、不动任何 ref、从不碰用户 `.git`**。

- 轮次开工拍一张基线 tree（`CaptureForRoundStart`，超时收紧，因为它是用户等到首帧的时间），收尾拍一张，两端点 `Diff` 出 `messages.files_json`。
- `GET /workspace-diff` 喂运行中进度芯片：起点是开工那张，终点是此刻 `TryCapture` 现拍的——与收尾用同一对端点、同一个 Diff，所以运行中数字与事后芯片不分叉。
- `TryCapture` 拿不到锁立刻 `ErrBusy`、不排队（排队 = 等一次全树 `git add -A`，表现为「点了发送数字一动不动」）；撞锁时回上一次成功的 `lastDiff` 而不是回空（回空会被前端当成「还没改」，数字闪没再涨回）。
- 会话不在飞 / 本机无 git / 快照失败 ⇒ `files` 给空数组，绝不给来路不明的计数。

**超时**（`filesnap.go`）：add 60s、开轮 8s、diff 20s、checkout 60s、commit 120s。

**命令执行纪律**（`run`/`exec`）：
- `GIT_CONFIG_GLOBAL`/`GIT_CONFIG_SYSTEM` 指向不存在的路径——屏蔽全局/系统 gitconfig。否则用户机器的 `core.excludesFile` 会让模型刚写的文件从芯片凭空消失（少报比不报更糟：UI 会理直气壮说「没改」）。工作区自己的 `.gitignore` 仍生效（那是项目语义）。
- `GIT_TERMINAL_PROMPT=0`，绝不等凭据。
- `-c core.quotePath=false`（中文路径不转义）、`-c core.bare=false`（影子库是 bare，add/write-tree 要对着工作区跑）。
- 超时单独成错，别和「git 觉得没问题」混成一类。
- `resolveGit`：`MOWEN_GIT_BIN` 显式指定优先（`=off`/`none` 是明确关闭开关，也供测试钉降级），其次 PATH，进程内只探一次。

**并发**：`lockOf(worktree)` 按工作区串行——同一影子库共享索引文件，两条并发 `git add` 会互相踩；不同工作区各有影子库互不影响。真实仓库写操作（§5）共用这把锁，与影子捕获互斥：同一目录上两条 git 写路径并发跑没有意义，排队比交错好。

### 4b. 某一轮里一个文件的逐行改动（`Patch` + `GET /workspace-file-diff`）

芯片那行「+125 −0」只说量，点开要看的是**这一轮**这个文件改了哪几行。数据本来就在那两张 tree 里，缺的只是把它们留到事后的凭据：

- `messages.snap_from` / `snap_to`（schema v14）与 `files_json` **同一条 UPDATE** 写入。分开写会留一个中间态：崩溃后芯片有数字、点开什么都没有。
- 两条取端点对的路，对应界面上两个入口：收据带 `messageId` → 读该轮那两张（历史唯一正确口径——拿开工端点对「现在」，会把之后每一轮的写入都混进来，而界面上一切正常）；运行中只带 `sessionId` → 开工端点用在飞登记那张，终点 `TryCapture` 现拍，撞锁回上一次**成对**测量里的 tree，与芯片数字同源。
- `Patch` 刻意**不取工作树锁**：tree-to-tree 只读对象库，不碰共享索引；取锁就等于让一次点击排在一轮 60 秒的全树 `git add` 后面，表现是「点了没反应」。
- 512KB 上限（同步请求要有上界），且截断只停在整行末尾——截在半行会让下游每一行的行号都错位。
- 路径先过 `ToolContext.Resolve/Rel`，`--` 之后再进 git：客户端给的字符串永远不落进参数位。`messageId` 与 `sessionId` 必须自洽（消息自带的 session_id 与参数比对），否则凭一个消息 id 就能读到别的会话。
- 看不了就说看不了（404 + 一句话），绝不回空 diff：空 diff 与「这个文件那一轮没改」在界面上长得一样。

### 4c. 任务级回退（`PlanRestore`/`Restore` + `workspace_revert_handler.go`）

任务行上的 ↩：把这个任务动过的那些文件换回**它开工之前**的样子。四条口径：

- **基准 = 影子快照**（`messages.snap_from`），不是用户仓库的提交。于是没建仓也能回退、回退不会往用户历史里塞提交、也不碰他的 `.git`（读的是 `<数据根>/shadow/<哈希>` 那棵对象库）。
- **范围 = 该任务链的 `files_json` 路径并集**，任务之后用户自己改的其它文件一个字节不动。整条链（根任务 + 评审修订子任务）一起算：只回根任务那一遍，用户看到的是「点了没反应」。
- **基准取链里最早那一轮的 `snap_from`**（`rounds[0]`，按 seq 升序）——即「这个任务开工前」。
- **处置由裁判定，不由调用方定**：`PlanRestore` 拿基准 tree 整棵 `ls-tree -r -l -z`，命中路径 ⇒ 写回（临时文件 + rename，保留原权限位），未命中 ⇒ 删除（说明它那时不存在）。软链/子模块/gitlink 一律不写（`Reason` 记原因、跳过），因为那一种「恢复」会把用户的符号链接换成普通文件。

六道闸门的**顺序**是判据的一部分（worker 归属 404 → 参数齐备 400 → 任务归属 404 → `requireGitBin` GIT_UNAVAILABLE → `rejectWhileBusy` 409 → 基准可用 404）：回退会重写工作区文件，与检出分支撞同一把在飞闸门；而「这条链压根没快照」和「基准哈希还在但对象读不出来」是两句不同的话——前者让你去装 git / 重跑任务，后者提示影子库被清过。

- **POST 不接收客户端回传的清单**：那等于让用户点一下按钮就能删任意工作区文件。执行侧重新 `plan()` 一遍，预览与执行同一次 `PlanRestore`、同一份沙箱判据（`ctx.Resolve`），所以弹窗里的数字不会在落盘时变卦。
- `canRevert` 长在任务列表的每一行上，判据是「该链有 `snap_from` **且** `files_json` 真记下了路径」——有基准没路径 = 回退了个空，那一行按钮本就不该出现。REST 与 SSE 两条推送共用 `sessionTaskRows` 一份构造（两处各写一遍必分叉，`canRevert` 会只在刷新后出现）。
- **两次 spawn 拿全部内容**：一次 `ls-tree` 拿元数据，一条常驻 `cat-file --batch` 按哈希逐个吐正文并直接落盘。Windows 起进程几十毫秒起步，逐个 `cat-file` 就是一个同步请求里十几秒的进程风暴。喂进去的是 `ls-tree` 给回来的 40 位十六进制哈希，不是用户字符串。
- 上界：待写正文合计 256MB，超了直接拒并给一句话（「先清掉大文件再回退」），不做「写到一半满了停」——半份账比没账更容易误导。整批作废的那一类（`cat-file` 起不来 / 读到一半断流）不回「部分成功」。
- **每一次 git 都要在到点之后说得出话**（#91，2026-09-29）。`exec.CommandContext` 的超时只**杀直接子进程**，而孙子（Windows 上的 shim、任何继承了 stdout 写端的后代）还活着时 `Wait` 收不到 EOF ⇒ 「git 超时」那两句人话永远说不出口，调用方连 worker 调度槽一起吊在那里。本机读数：不设 `WaitDelay` 时 20 秒过去 `Wait` 仍未返回，设成 2s 后 4s 内返回且已收集的输出一个字节不少。git 那两处 spawn 各带上限（`filesnap.go:358` 与 `restore.go:242`），整类由 `common/subproc_drain_fence_test.go` 扫 `src/internal` 每一处 `exec.CommandContext` 绑定。**报错方向在这两处是「仍报失败」，不是保留输出**：那份 stdout 要被当机器可读清单解析，一句被截断的 `ls-tree` 会读成「那个路径不在基准树里」，回退就把用户本来就有的文件删掉。
- **`WaitDelay` 结构上兜不到的那一处登记在册，而不是装成修好了**（#93 待裁定）：`cat-file --batch` 的读侧在走到 `Wait` 之前会一直读下去，而 Windows 的匿名管道拒绝 `SetReadDeadline`（见 `restore.go:303` 那段）。给它挂一个「读够 N 字节就断」的旋钮在本机永远不生效，那是假装修。
- 回执里 `laterTouched` 非空时弹窗要橙色警告：这些文件在本任务之后又被别的任务改过，回退会连带把那部分抹掉。

## 5. 真实仓库写操作（worktree.go）

`execGit` 与 `run` 的区别：不注入 `--git-dir/--work-tree`，让 git 自己发现 `.git`（linked worktree 的 gitdir 间接层因此天然正确）。仍屏蔽 gitconfig。

- `CheckoutBranch(worktree, branch)`：`git checkout <branch>`。绝不 `--force`。
- `CreateBranch`：`git checkout -b`（建完即切，与参照产品「新建分支」同语义）。端点侧先过两道闸：重名（refs 清单）与**零提交**——本机 git 2.39 实测在 unborn HEAD 上 `checkout -b` 会成功但只挪 HEAD（refs/heads 不落盘、看不见也删不掉，防重复清单永远是空的），所以清单为空时直接 409 指回弹层的「补齐首次提交」回路。
- `InitRepo`：先试 `git init -b main`（新仓库默认分支名不该由本机 git 版本的历史默认决定），老 git 不认这个开关时退回裸 `init`，默认分支叫什么由 git 定——调用方 init 完回读 HEAD 报真值。
- `CommitAll(msg)`：`add -A` + `-c user.name=mowen -c user.email=mowen@localhost commit`（新 init 仓库无身份；读写用户全局 gitconfig 既被刻意屏蔽、也不该由本机偏好决定仓库历史里的作者）。

## 6. init 两步流（N 组四条裁定，2026-09-23）

① 动作 = git init + 生成 `.gitignore` + 首次提交；② 忽略清单由 LLM 生成，先弹窗预览、可编辑、用户确认后才落盘——故拆 plan（只问模型、一个字节不写）/ apply（落盘用户改过的那份）；③ 已有 `.gitignore` 时**只追加、原文一字不动**；④ 量级闸门（3000 文件 / 200MB）：系统从不自动提议（入口永远是用户点说明芯片），plan 报真实量级，越线时弹层显式警告后仍由用户拍板。

- `measureWorkspace`：遍历（跳过 `.git`——**目录与 gitdir 指针文件两种形态都跳**：linked worktree/子模块的 `.git` 是几十字节的文件，旧判据带 `IsDir()` 挡不住它，指针会被数进量级、进顶层清单还喂进提示词），数文件、累计字节、采顶层清单（≤60 项）与扩展名分布（≤30 种）喂提示词；`initWalkCap=50000` 硬上界数的是**所有条目（目录也算）**——只数文件的旧口径在「巨量目录、零星文件」的树上永远不触发，继续走会把「打开弹窗等清单」变成「等一次全盘遍历」；触发后 `truncated` 如实报「下面的数字是下限」。
- 提示词硬性规则：只输出文件内容、只忽略不该进版本库的东西、**绝不忽略源码/测试/文档/配置本体**、结合目录画像不堆无关模板、≤60 行。
- `cleanGitignore` 按「块」摘取 markdown 围栏（前言/尾注/裸 ``` 一并丢弃，闭合栏缺失时内容照收），统一换行与尾空白；并摘掉「整行恰好是 `.gitignore` / `/.gitignore`」的**自废规则**——清单无视自己时 `add -A` 颗粒无收，首次提交必死 `nothing to commit`（git 2.39 实测），重入弹窗会永远补不上这一脚；`mergeGitignore` 追加时跳过与原文逐行同义的条目。
- apply 里 init 成功但首次提交失败 → 分开报（「仓库已初始化，但首次提交失败」500），不把半成功说成全失败。

模型来源与「评审员自动生成」同惯例：worker 的 modelConfig 优先、缺配回退默认；没配模型 409 `MODEL_NOT_CONFIGURED`，报错带 provider/model。

## 7. 分支名校验（validBranchName）

进 spawn 之前的前置闸门，真正的裁判仍是 git 本身，这里只为挡明显坏输入并给比 stderr 可读的报错：

- 首字符必须字母/数字（挡掉以 `-` 开头被当成 git 选项的参数注入面）；
- 允许字母数字与 `.` `_` `-` `/`；
- 空 / 超 200 拒绝；
- 禁止 `..`、`//`、`.lock` 结尾、`/` 结尾、`/` 后紧跟 `.` 或 `..`；
- 禁 `HEAD`：git 自己拒**创建**这条名（实测 2.39），但检出的存在性预检查的是**磁盘 refs 清单**——外来的 `refs/heads/HEAD`（手工拷库/别的工具写进去的）会骗过预检，而 `checkout HEAD` 按保留符号解析：原地不动、exit 0，「一步没走」被报成检出成功，属 pathspec 丢改动那一族假成功。名字闸是唯一挡得住它的层（用例先证「refs/heads/HEAD 确实进清单」这个前提再端判行为）。

## 8. 忙时闸门

检出会重写工作区文件，撞上在飞轮次 = 「任务读到一半分支变了」。`workspaceCheckout`/`workspaceBranchCreate`/`workspaceInitApply` 在动 git 前调 `rejectWhileBusy`：判据与状态流 busy 同源——`dispatcher.RunningItems(workerID)` 非空 或 `bus.IsProducingAny(workerID)`。命中回 409，文案给出路（等本轮结束或先停止任务）。**前端禁用只是体验，后端 409 才是判据**。

`workspaceWorkdirSwitch` 走同一道闸，理由同构：在飞轮次的读写会跟着新目录一起换了地方。闸门的**位置**也是口径的一部分——必须排在一切磁盘动作之前，否则被拒的那一次仍然会在磁盘上留下一个新建目录（静态围栏同时钉「恰好一处」与「早于 MkdirAll」，因为位置判据只看第一次出现）。

## 8b. 切换工作目录

为什么不复用 `PUT /:id {workingDir}`（员工编辑弹窗那条通用保存口）：

- 它把相对路径交给 `ResolveWorkingDir`，会**静默**解析到服务进程的 cwd（不是用户以为的位置）；本端点直接拒收非绝对路径。
- 它没有忙闸门。
- 危险目录（盘符根、`/etc`、`\Windows`、`\Program Files`、home 下的凭据目录）沿用建员同一判据 `common.IsForbiddenWorkingDir`。

目录不存在时当场 `MkdirAll` 建出来（选择器里可以新建目录，选完回来目录必须还在），回包 `created=true` 把这件事说给用户。成功后三处一起收口：库里那份 `workingDir`、`InvalidateWorkerCache`、前端（芯片重问 + 文件面板回到新目录根 + 收起弹层）。

## 9. 前端

`src/internal/web/static/split/`：
- `16-run-pill-workspace.js` — 工作区/分支芯片、`repo=false`「无分支」说明芯片、运行进度芯片轮询 workspace-diff。目录名那枚也是 `dir` 一支的入口位，并把画芯片那份回包存进 `wsChipInfo`（弹层显示的路径与芯片同源，不另问一次后端）。`gitAvailable`/`gitUiOn()`/`setGitGate()` 也在这里（§3b 整类隐藏的唯一判据，目录芯片之后那一枚早返回）。
- `16b-branch-pop.js` — 分支弹层 `#branchPop`（`#wsChips` 的兄弟节点，host 每次刷新整段重建故不能挂其内）。三模式分流：`dir`（当前工作目录全路径 + 在资源管理器中打开 + 切换到其他目录，复用 `DirPicker`；忙时切换禁用）、`manage`（搜索框 + 本地分支列表当前打勾 + 新建）、`init`（idle→planning→preview→applying 两步流，对应 §6）。`manage`/`init` 两支在 `gitUiOn()` 为假时根本不打开（§3b）。弹层内错误一律就地说明，不 toast 后装作没事。点弹层外任意处收起（有输入框不能靠 blur）。
- `08b-file-diff.js` — 改动明细那一行点开的逐行改动弹窗 `#fileDiffModal`（壳子首次使用时 JS 建，内容全现算，所以不进 index.html）。行号从 hunk 头往后推，内容一律 `textContent`（patch 里是用户文件内容）。两个入口共用它：收据传 `{sid, mid}`、运行中只传 `{sid}`，差别就是 §4b 那两条基准。
- `08c-task-revert.js` — 任务行的 ↩ 与回退确认弹窗 `#taskRevertModal`（§4c）。按钮只在 `t.canRevert === true && gitUiOn()` 时建；GET 预览失败就地写在弹窗 body 里并留「关闭」，不弹 toast 走人；确认按钮 POST 时**只回 `{sessionId, taskId}`**（清单由服务端重算，见 §4c）；`failed` 非空时不报成功、把失败逐条留在面板上。执行成功后重拉任务列表与芯片（回退改了磁盘，进度那两枚读数是文件系统的函数）。
- `04-status-stream-turn-chips.js` 的 `filePopRow/filePopRows` 是明细行的唯一构造处，运行中进度条与轮末收据都从这里建行（§4b 的 ref 也从这里透传）。这一行的点击是 `openFileDiff`，不再是整份文件预览（2026-09-26 裁定）；预览本身还在，服务对象是文件 dock 与轨迹产物。`gitUiOn()` 为假时这些行一律不可点（§3b），并把「为什么看不了」写进 title。

## 10. 已知边界（刻意不做）

- 无面向用户的 commit 能力（仅 init 固定消息 `chore: initialize repository`）。
- 有「某一轮里一个文件的逐行增减」（§4b），没有：整仓库的 diff、任意两轮之间/跨仓库历史的对比、暂存区与工作区未提交改动的对比，也没有 stash/status/remotes/merge/tag/blame/log——这块只做「看清在哪个分支 + 改了多少 + 改的是哪几行 + 把一个任务动过的文件退回开工前 + 从零建仓 + 换/开工作目录」，不做成 git 客户端。
- 同 worker 并发轮次 diff 交错（`worker_workspace_snapshot.go`）：登记按 sessionId，两个在飞轮次同时改同一目录时进度数字会互含，属可接受降级。
- 检出/新建错误直转 409 并回显 git stderr 原文（briefOut 截断 160 rune）：信息泄露风险低，换来的是用户能看到真原因。
- **回退没有「撤销这次回退」**（本批裁定）：基准只有开工那一张，回退之后工作区就成了新的现状，再回一次回的是同一张基准而不是回退前。要给用户反悔的余地就得另存一份现状，那是下一批的事，不是这里顺手加个按钮能糊过去的。
- **回退不覆盖任务之后用户手改的其它文件**，但**同一路径**上那部分会一起被抹掉——这就是 `laterTouched` 警告存在的原因，也是它足够用的原因：范围始终等于任务点名的那些路径。
- 回退只认 `files_json` 记下来的路径。那一轮没记路径（无 git / 快照失败 / 跑在功能上线前）⇒ 按钮不出现，而不是出现后报错。

## 11. 测试映射

| 被测 | 测试文件 |
|------|----------|
| `Branch`/`ListBranches`/`resolveGitDir`/零 spawn 围栏 | `filesnap/branch_test.go` |
| linked worktree 读数：refs 走 `commondir` 一跳、HEAD 各读各的、检出预检不误拒、主仓库 HEAD 不受牵连 | `filesnap/worktree_test.go`（`TestListBranchesInLinkedWorktree`）|
| 影子快照 numstat/CRLF/中文路径/二进制/无 git 降级 | `filesnap/filesnap_test.go` |
| `TryCapture`/残骸锁/超时 | `filesnap/capture_lock_test.go` |
| `workspaceInfo`/`workspaceDiff` 三态与在飞 | `handler/workspace_handler_test.go` |
| 轮次捕获写 files_json | `handler/worker_handler_filesnap_test.go` |
| `CheckoutBranch` 三形态（脏同名文件必报错/干净切换挂分支/缺分支不 spawn）| `filesnap/worktree_test.go` |
| `validBranchName`、分支列表/检出/新建端点（含忙时闸门、409/400 分档、零提交上新建被拒且 HEAD 不动）| `handler/workspace_branch_handler_test.go` |
| init plan 不落盘/有提交才拒/零提交放行，apply 建库+首提交/只追加/半成功重入/自无视清单洗到可提交 | `handler/workspace_init_handler_test.go` |
| workdir-switch：相对路径/危险目录 400、忙 409 且不建目录、缺目录建出并落库、缓存失效 | `handler/workspace_dir_handler_test.go` |
| `Patch`：只出这个文件、删除的文件仍显示内容、新增全是 +、逃逸与 `-` 开头路径拒收、无 tree 不可用、截断停在整行、中文路径不转义、不取工作树锁 | `filesnap/patch_test.go` |
| `workspaceFileDiff`：收据的基准就是那一轮（之后的写入不混进来）、运行中现拍与芯片同源、收尾后只带 sessionId 必须拒、跨会话 messageId 拒、路径逃逸 400、无 git / tree 读不出各有说法 | `handler/workspace_file_diff_handler_test.go` |
| `PlanRestore`/`Restore`：命中写回、未命中删除、软链与 gitlink/子模块只跳过不改类型、字节上界拒整批、`cat-file` 断流不写半份账、权限位保留、中文路径、无 git 降级 | `filesnap/restore_test.go` |
| `ListRoundSnaps`：只取带 `snap_from` 的 assistant 轮、按 seq 升序、别的会话读不到 | `dao/impl/conversation_dao_roundsnap_test.go` |
| 回退六道闸门的顺序与说法（归属 404 / 缺参 400 / 无 git `GIT_UNAVAILABLE` / 在飞 409 且**磁盘没动** / 无快照与基准失效各一句）、整链并集、基准是链里最早那张、POST 自己重算清单（客户端回传的路径不参与）、预览与执行同一份 plan、`laterTouched` 只标本链之后 | `handler/workspace_revert_handler_test.go` |
| `canRevert` 按链根判定（根与评审修订子任务同一个值、有快照但无路径 ⇒ false），且 REST 与 SSE 两处**同一份构造** | `handler/workspace_revert_handler_test.go`（`TestSessionTasksCanRevertFollowsChain` / `TestSessionTaskRowsSingleProducer`） |
| `git` 与 `repo` 正交：同一目录两次问，只让 `git` 翻面，`repo`/`dir`/`name` 一字不变 | `handler/workspace_handler_test.go`（`TestWorkspaceInfoGitKeyIndependentFromRepo`） |
| 落库与回读：`files_json` 与两张 tree 同一条 UPDATE 写、`MessageSnap` 只认成对的两个哈希（缺一个即「读不出来」而不是空 diff） | `dao/impl/conversation_dao_test.go`、`dao/impl/migrate_v*` 的列断言 |
| 芯片前端契约（明细行开的是逐行改动而非整份预览、删除行可点、ref 带 mid、patch 只从后端来、行号只从 `@@` 头取、CRLF 行尾剥除、类名→样式接线）| `web/static_workspace_contract_test.go` |
| 浏览器级：改动明细两处入口 + 刷新后仍点得开（快照哈希确实走了库）| `e2e/run_turn_chips.sh` + `e2e/verify_turn_chips.js`（C9d / C16b / C18b / C19c）|
| 分支弹层静态契约（检出只用裸形态、零提交修复回路、提示词无裸 markdown）| `web/static_branch_pop_contract_test.go` |
| 本文档自身的三方存活围栏（文档点名的用例名/路由/文件钉必须全活；数量级正对照防「空集真」；检测器配「必须失败」自检查，剥注释一步不许省）| `web/git_doc_parity_fence_test.go` |
| 芯片前端契约 + 目录一支（打开/切换的跨语言键、闸门位置与数量、类名→样式接线）| `web/static_workspace_contract_test.go`、`web/static_branch_contract_test.go` |
| 浏览器级：芯片→弹层→检出/新建→初始化两步流→目录一支（含原生目录选择弹窗） | `e2e/run_branch_pop.sh` + `e2e/verify_branch_pop.js` |
| 回退入口的前端契约（↩ 的两条判据各管一件事、整类闸门的位置与数量、预览与执行的键名对账、POST 绝不回传清单、三类失败各自有一句人话、弹窗类名↔样式双向对账）| `web/static_revert_contract_test.go` |
| 浏览器级：两轮真写盘 → 回退任务 A（写回 + 删除，逐字节比磁盘）→ 再回退任务 B（基准是 A 之后那份，且撤不到 A 建的文件）；以及**同一份库**重启后本机没有 git 时整类入口一枚不画、目录一支照旧点得开 | `e2e/run_task_revert.sh` + `e2e/verify_task_revert.js` / `e2e/verify_git_off_ui.js` |
| git / 浏览器 / rg / 媒体每一条 spawn 的收尸上限：`Helper` 的取值口径、孙子握着 stdout 写端时到点仍报**失败**（清单被截断比没清单更坏）、给人看的那份输出保留并补一句「可能少了最后一截」 | `filesnap/waitdelay_test.go`、`tool/browserexec/waitdelay_test.go` |
| 整类围栏：`src/internal` 每一处 `exec.CommandContext` 绑定都带上限（归属按绑定处的**位置区间**算，不按变量名建索引——browserexec 两条路径都叫 `ecmd`，按名字合成就把「每一处」退化成「至少一处」），出厂预算必须是「退出量级」的 1~10s | `common/subproc_drain_fence_test.go`（`TestFenceEveryCommandContextCarriesWaitDelay` / `TestFenceDrainWaitBudgetsAreExitSized`）|
| 源文件编码本身：全仓库 `.go` 必须是合法 UTF-8 且**不含 C1 区间**（U+0080–U+009F，双重编码唯一会产出的那段），且扫描名单规模与中文文件数各有下限（防「扫了个空集」这种假绿）| `common/source_encoding_fence_test.go`（`TestFenceSourceFilesAreReadableUTF8`）|

> 评审发现的缺口（`worktree.go` 无单测、两个 branch handler 与 init plan/apply 无测试、分支弹层无任何静态围栏）已在完善轮以单测 + 静态围栏 + 浏览器级 e2e 补齐（上表全部行）。
> 承重性由四组变异验证背书：分支/初始化那一族 17 条（M13 把 `validBranchName` 里「禁 HEAD 保留名」那行改成不匹配的字面量 ⇒ 前提自证用例变红；M14 把「摘除自废规则」那行换成永不匹配的字面量 ⇒ 真 git 行为用例与清洗表驱动双双变红；M15 把 `commondir` 文件名改成不存在的 ⇒ linked worktree 清单退回恒空、行为用例变红；M16 把遍历跳 `.git` 的判据退回带 `IsDir()` ⇒ `.git` 指针文件重新混进画像、行为用例变红；M17 撤掉文档围栏的「剥整行注释」一步 ⇒ 注册被整行注释掉仍判活、自检用例变红）、目录那一支 20 条（含「把路由注册整行注释掉」——Go 侧源码判据出口统一过 goStripLineComments 才抓得住它）、逐行改动那一族 15 条（改回开预览、收据丢 messageId、删除行重新不可点、`patch` 自己攒行、不剥 CRLF、CSS 改类名、路由不注册、`Patch` 去拿工作树锁、去掉字节上界、`-p` 放到 git、在飞读数改用阻塞 Capture、跨会话不比对、tree 读不出时回空 diff、`snap_to` 不落库），以及 filesnap/handler 侧的既有闸门族，全部被对应用例抓住，无一漏网。
>
> 任务级回退与「没有 git 就整类不摆 git 功能」这一族由**两层**背书。静态围栏 17 条（↩ 少一个判据、闸门挪位或短路、`gitUiOn` 改写、请求键名分家、POST 回传清单、部分失败不 return、成功不重问、明细行挂上点击、弹窗类名单边缺失等）全部被抓。浏览器级 6 条跑在真产物上（`e2e/run_task_revert.sh` 两格：拆掉 ↩ 的 git 判据 / 拆掉 `fileDiffable` 的 git 判据 / 拆掉芯片族的整类闸门 ⇒ 第 2 格红；砍掉 `deleteOne` 那条腿或 `toWrite` 那条腿、把 `laterTouched` 钉成 false ⇒ 第 1 格的磁盘判据红），六条全被抓。
> 这两层的分工不是重复：围栏证「接线写在正确的位置」，e2e 证「这条接线在真浏览器 + 真 git + 真磁盘上确实动起来」。e2e 第一次跑就撞出一处只有磁盘能暴露的假象——假模型按整段上下文数工具调用，第二轮一进来就看见上一轮留下的两次 `run_terminal_cmd`，于是一个字节都没写；表现是「任务 B 没有文件改动 ⇒ `canRevert=false` ⇒ ↩ 不画」，看着完全像产品缺陷。判据本身没错，错的是夹具把两轮当成了一轮（改成本轮计数后 23/23 + 10/10）。
>
> 上面那句「四组」只数 git 域自己那几族。#91/#90A/#92（2026-09-29）这一批跨了四个包（filesnap、browserexec、nuphus、common），另起一份台账 `scratch/drainmut/run_all.py`：**22 格 = 17 抓 + 5 对照必须绿**，0 MISSED / 0 非法变异。git 域在册的是 W 组那 12 格（W1/W2 = filesnap 少 `WaitDelay` / 哨兵写错，都由行为用例判红；W5/W6 rg、W7 媒体、W8 新增一处 spawn 不带上限还把注释写成「已带」、W10 出厂预算调到 50ms）。这一轮同时踩出**三处台账自己的缺陷**，记在这儿是因为它们都会伪装成产品红：① 判决只能认 `--- PASS/FAIL: 那一格`，不能吃退出码——Windows 上被杀进程的孙子还映射着测试二进制时，`go: unlinkat …test.exe: Access is denied` 会把一次 PASS 打成非 0；② 乱码变异的方向反了（`decode('utf-8').encode('latin-1')`）只会得到一串 `?`、里面根本没有 C1，那条判据本来就不该抓它，表现为 MISSED；③ 临时新建的 `.go` 里留 unused import 会被编译器先接管 = **非法变异**而不是抓到（表现为 build failed，读成「围栏有效」就把台账的假绿当成功）。另有一条通用规矩在本轮落地：账面脚本**同文件两处改动会互相覆盖**，所以变更多处时必须一次落一份 dict 并带幂等闸。
