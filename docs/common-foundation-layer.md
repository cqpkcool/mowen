# common：数据根与底层工具这一包的实现文档

目录：`src/internal/common/`
状态：这一包是老牌底子（日志/业务异常/路径/字符串），2026-10-27 两批新增住在这里——**公共工作目录 `work` 一圈**（`temp.go`）与**数据根一级清单**（`rootlayout.go`），均未提交。对应裁定（原话）：

> 把系统任务依赖文件及库：包括临时文件都放到 ./.mowen/目录下的对应目录比如临时文件 ./.mowen/temp下
> 把temp + template + uploads 整合到.mowen下一个目录这样判断会少一些
> 把.mowen下的目录好好的重新规划一下（选定范围＝清垃圾 + 名字归一 + 根清单围栏，**不改任何产品路径形状**）
> function calling 创建文件，读写文件凡是操作./.mowen及工作目录都合法

---

## 1. 这一包为什么存在

它是**唯一被允许被所有下游 import 的那一层**（自己不 import 本仓任何业务包，只依赖标准库 + `jsonx` + `go-pinyin`）。所以这里每条判据的取舍都是「有没有第二个出处」级别的：一处写死，别处只准调用，不准再复述一遍。

数据根这一族是这层里最新、也最容易长出第二份的形状：数据根 `<exe 目录>/.mowen` 是 gitignore 掉的运行期目录，**盘上长成什么样没有任何文档或迁移脚本管得着**，于是它需要一张自己的账（§3）。

## 2. 文件地图（14 本，每本住什么）

| 文件 | 行数 | 职责 |
|---|--:|---|
| `log.go` | 239 | 异步日志，`<数据根>/log/server.log`。带缓冲 channel + 单 writer 协程；`SetLogDir` 交入数据根、`FlushLog` 只排空不退、`CloseLog` 才停 writer 并等句柄关闭。 |
| `debuglog.go` | 94 | 连续调试落盘：`<数据根>/debug/<sessionId>.log` 的 JSONL，开关来自 `MOWEN_DEBUG_LOG` / `ai.debug.log` / `--debugLog`。写失败一律静默。 |
| `bizerror.go` | 124 | 业务异常 `BizError{Code,Msg,Cause}` + 九枚快捷构造 + `HTTPStatus`（码→状态码）/`ErrHTTPStatus`/`ErrCode`。 |
| `ids.go` | 47 | `IDOf(prefix)`＝时间戳 + 进程内原子序；四枚快捷 `IDWorker/IDSession/IDMessage/IDTrace`，加 `DefaultSession`。 |
| `str.go` | 58 | 字符串助手：`IsBlank/NotBlank/FirstNonBlank/Clip/ClipN/Brief/Truncate`。`Nz` 现为恒等函数（调用侧空串是合法值，不做替换），留着只是给「这里收的可能为空」留个名字。 |
| `pathutil.go` | 341 | 路径这一族：`ResolveWorkingDir`、危险根闸门 `IsForbiddenWorkingDir`、`AbsNorm/IsWithin/EnsureDir/WriteFile/Exists/IsDir`、用户输入清洗 `CleanUserPath/StripQuotes/SanitizeSegment/PathSegments`、保留名 `IsWindowsReservedName/IsReservedName`。 |
| `longpath_windows.go` / `longpath_other.go` | 74/27 | `mkdirAll`/`writeFile` 的平台两形：Windows 上路径超 `longPathThreshold=240` 且普通调用失败时，加 `\\?\` 扩展长度前缀重试一次。 |
| `workdir.go` | 105 | worker 默认工作目录：`./.mowen/workspace/<拼音大写字母>` 的推导（`WorkerDefaultWorkingDir`）、识别（`WorkerDefaultTail`）与解析（`ResolveWorkerWorkingDir`）。 |
| `throwaway.go` | 66 | 「这条 exe 是不是跑完就没了的构建产物」的**单一定义** `ThrowawayBuildDir` + 包装 `LooksLikeThrowawayBuild`。 |
| `netsafe.go` | 128 | SSRF 闸门：`IsBlockedHost`（含端口/IPv6 字面量/域名）与 `IsBlockedURL`，拦回环、私网、链路本地与云元数据端点。 |
| `event_bus.go` | 130 | SSE 推送总线 `WebEventBus`（订阅/退订/发布 + `Version` 单调计数），事件类型即「前端该刷新哪块」。 |
| `temp.go` | 201 | **公共工作目录**：`work` 一圈的形状（`WorkDirOf/UploadsDirOf/TempRoot`）、绑定（`BindWorkRoot`）、建暂存目录（`MkdirTemp`）与启动清扫（`SweepTempRoot`，一小时的线）；2026-10-27 追加会话根三枚——`AgentLoopTempRoot`（`<数据根>/work/tempagentloop`，未绑定时回落系统临时目录，**绑定时不建、用时自建**）、`MkdirAgentLoopTemp`（单段边界闸门在这里，不在调用方）、`SweepAgentLoopTemp`（同一根、同一条一小时的线，另立一本账）。 |
| `rootlayout.go` | 199 | **数据根一级清单**：七枚分类 + 21 枚名字常量（第 22 枚 `WorkDirName` 住 `temp.go`，钉子围栏把两处一起逐字看；work 圈那四枚二级条目 `temp/template/uploads/tempagentloop` 同块声明、不进一级表） + 18 行登记表（谁拥有、声明住在哪一行、有没有回链），以及「不在清单上＝不是本产品建的」那条判断和它的 WARN 文案。 |

调用侧最密的三处：`config`（装配数据根与配置）、`tool/services.ToolContext`（沙箱两圈）、`web/handler`（上传与模板库落点）。

## 3. 数据根的形状（本批定形，产品路径一个字没动）

```
<exe 目录>/.mowen/
├── config.properties        用户配置
├── mcp/  skills/            用户配置
├── workspace/               产出＝文件工具沙箱 第 1 圈
├── worker.db                状态（刻意在 work 圈外：里面有 API 密钥）
├── shadow/  kb-refine/      产出
├── log/  debug/             日志
├── models/  onnxruntime/  chrome-headless-shell-win64/  qdrant/   引擎
├── instance.lock instance.info  desktop-window.json  tray-profile-main/   状态
└── work/                    暂存＝沙箱 第 2 圈（本批新增的圈）
    ├── temp/                用完即走：转 HTML 的临时 docx、页面图、抽帧、内核落盘目录
    ├── template/            模板库（简历/文档模板的仓库）
    ├── uploads/             上传语料
    └── tempagentloop/         模板整理那条循环的会话档案（一趟一棵，成功即删／失败留着待清扫，见 template/tplsession）
```

装配次序是**承重的**（`config/aimgmt.go`，每次构造配置都走一遍）：

```
ensureDirs → migrateIntoWork(旧三棵 os.Rename 进 work) → 一级清单 WARN → common.BindWorkRoot → SweepTempRoot → SweepAgentLoopTemp
```

次序错两种死法：绑定排在搬迁之前 ⇒ `BindWorkRoot` 预建了空的 `work/uploads`，而 Windows 的 `os.Rename` 对已存在目标**一律失败**，用户上传过的附件永远留在旧位置；清单核对排在搬迁之前 ⇒ 每轮启动都把那三棵旧名报成「未登记」，三条假红。这条次序由 `config.TestWarnIsWiredAfterMigration`（源码索引比较）钉住。

**出厂二进制实测**（2026-10-27）：`go build -o tmp/server_workroot.exe ./cmd/server`，再把 `--rootDir` 指进一枚主动塞了 `bindprobe/`、`pdfcache/`、`wtnode.txt` 的假根，`<根>/log/server.log` 的**第一行**就是 `WARN [AiManagementConfig] 数据根里有 3 枚一级条目不在清单上（只报告，不删）: bindprobe、pdfcache、wtnode.txt`，而这三枚事后仍在盘上——「WARN 不代删」这件事是量出来的，不是读代码读出来的。

## 4. 口径（判据的唯一出处，改代码前先读这一段）

1. **work 圈只圈「用完即走」**。原子落盘的伴生 `.tmp`（`psdedit/impl`、`docproc/ooxml`、`filesnap`）**故意不搬**：它们必须与目标同目录，跨目录/跨卷 rename 会失败——搬进中枢等于把「宁可留 .tmp 也不能毁原件」换成「改名失败当场截断重写」。它们也不进 `tempFenceAllowlist`：那族写法的 dir 实参是目标文件自己的目录而不是空串，围栏从形状上就放行，往表里塞沉默行会让「查漂」判据立刻假红。
2. **宿主判据不许被重定向污染**。`ThrowawayBuildDir` 与 `htmlprint` 的发现链问的是「系统 `%TEMP%` 在哪」，必须直调 `os.TempDir()`，**不许换成 `TempRoot()`**。这四行登记在 `common/temp_fence_test.go` 的 `tempFenceAllowlist`（换掉或删掉那条调用却留着行 ⇒ 红）。
3. **危险根闸门只判数据根自己一次**，复用同一条 `common.IsForbiddenWorkingDir`（用户拍板「同一条判据复用」）。判据范围刻意收敛在「文件系统根 + 系统敏感目录 + 家目录凭据目录」，既挡住模型把沙箱根设成 `/` 或 `C:\`，又不误伤工作区之外的合法项目路径。
4. **沙箱两圈**：`{workingDir}` + `work` 根。合并三棵树进同一枚父目录的全部理由就是这里——多**一个前缀**而不是三处各判一次。`SandboxRejectPrefix` 那句回给模型的话术与 `tool/impl.describeErr`、`Resolve` 共用一枚常量。
5. **绑定是全局那一份，每次构造都重绑，不是进程级 Once**。用 Once 时同进程里第二份配置（单测夹具一人一个 `t.TempDir` 根）会带着第一份的死根走，实测一片「转格式报死」都长这样：`GetFileAttributesEx …\work/temp: The system cannot find the path specified`。
6. **清单只记名字，不含父路径**。拼不拼、拼到谁下面由各宿主自己决定；这次改动明确不许动路径形状（打包脚本、实例锁、e2e 禁名清单都按现形状读盘）。
7. **`Linked` 的语义**：true＝宿主那行真的回链本清单（Site 里出现 `common.`）；false＝登记表只**记账**，由 `TestRootLayoutSitesHitOwnerSourceOnce` 去逐字读宿主源码那行声明对表——宿主改名不改这张表，代价是一条红测试。不回的七枚宿主（`kb/gemma`、`engine/onnx`、`htmlprint`、`kb/qdrant`、`instancelock`（两行）、`desktop`、`tray`）要么根本不依赖 common，要么那枚名字由外部供应商决定（`chrome-headless-shell-win64` 是 zip 的根目录名，改名要连着改打包脚本）。
8. **work 圈里的四棵不进一级表**（它们是二级条目；`config.legacyWorkNames` 只列**旧形状里存在的那三棵** `temp/template/uploads`，`tempagentloop` 是 2026-10-27 新加的，没有旧名要搬，所以不在那份清单上——别把它补进去，补了搬迁会把一枚不存在的路径当「搬一半」报出来）。登记成一级条目会让盘上还没搬家的老根（根下直接躺着 `temp/`）看起来合法——那正是要 WARN 出来的陈旧形状。所以那条围栏拿**本地字面量**判，不跟着常量走（跟着常量走＝同义反复，改了 helper 一条都不红）。
9. **WARN 只报名字与条数，绝不出现「删除/清理」字样，也绝不删盘上任何东西**；函数**返回文本而不自己写日志**——判据的靶子是名单，不是日志出口。
10. **`UnknownRootEntries` 逐字 `==` 比较，不 Trim、不做前缀**。Trim 会让 `" work "` 这种脏名字合法化，前缀会让 `worker.db-wal`/`config.properties.tmp` 这种邻居漏判。整枚空白才跳过。
11. **日志从 2026-10-07 起只有文件一个出口**。交付的 exe 是 GUI 子系统（`-H=windowsgui`），往 stdout 那份拷贝写进的是无效句柄；`SetLogDir` 从「可选镜像」变成「唯一出口」，必须在第一条日志之前调用（`app.Run` 第一句就是这件事）。e2e 的硬指标读的是这份文件。
12. **默认工作目录那串 `./.mowen/workspace/` 是应用派生的标记，不是「按进程 cwd 打开的相对路径」**：认形状、按**当时的数据根**重解。留字面量而不迁库，是为了让存量行不搬家也认得出；把它换掉（含大小写、含分隔符写法）那批行就再也认不出来。
13. **外部输入的地址在真正发请求前必须过 `IsBlockedHost`**（`mcp.json` 的 url、前端 probe 的 baseUrl）；解析失败时保守放行域名，交由调用方 DNS 后再判。

## 5. 验证：包内 14 本测试 + 两本仓库外台账

包内（判决都直接打在真盘或真源码上，不留 mock）：

- `rootlayout_fence_test.go` 7 条：登记表自身良构（名字非空/不含分隔符/不以点开头的保留例外/不重号、分类在取值域内、File⇔Site 一致）、22 枚常量逐字钉子、每行 Site 在宿主源码里**命中恰好一次**、work 四子不进一级表、work 圈不含 `worker.db` 与 `config.properties`、`UnknownRootEntries` 六组输入（16 枚干净名单⇒0；五枚残留⇒全报且保序；`worker.db-wal` 那类邻居⇒3；旧形状⇒3；空白与 `.`/`..`⇒0；`" bindprobe "`⇒照原样报）、WARN 文案点名条目与条数且不含删盘字样。
- `temp_test.go` 9 条 + `temp_fence_test.go` 1 条：未绑定回落系统 `%TEMP%`、`TempRoot` 是 `work` 的子、绑定把三棵放进同一圈、空路径与危险根都拒、清扫的一小时线、根缺失时静默、`TestMkdirTempSelfHealsMissingRoot`（自愈那条：`MkdirTemp` 自己补建缺失的根）。
- `pathutil_test.go` 7 条 / `workdir_default_test.go` 4 条：清洗与保留名、长路径建目录、默认形状的识别与重解（含「用户自填的相对路径仍按 cwd」这一半）。
- `throwaway_test.go` 4 条 + `throwaway_fence_test.go` 4 条：两个宿主都委托到同一定义、围栏用「调用点」而非「排版」判（把 delegate 换成内联判断要红）。
- `log_lifecycle_test.go` 5 + `log_lifecycle_fence_test.go` 6 + `log_close_test.go` 1 + `log_stranded_test.go` 2：`SetLogDir` 在交接前置闸、两条关闭路径都放句柄、生命周期上不许留 Once 守卫、换接收器先释放旧的、只有一个 sink。
- `subproc_drain_fence_test.go` 3 条：每条命令的 context 都带 `WaitDelay`、排水预算按退出量级、没有子进程接到我们自己的 std 句柄。
- `source_encoding_fence_test.go` 1 条：源文件按 UTF-8 读得动。
- `config/rootlayout_warn_test.go`（同批新增）5 条：搬迁前后名单的次序、干净根静默、拒绝代删、空白与读不动的根静默、以及 §3 那条源码次序围栏。

两本仓库外台账（跑完逐字节还原并校验；`--dry` 先验锚点）：

- `..\..\scratch\workcirclemut\run_all.py`（仓库外，绝对路径 D:\dev\gencode\workspace\agent\scratch\workcirclemut） — **29 格＝28 抓 + 1 阴性对照**（A 中枢形状 9 / B 搬迁与装配 8 / C 模板库 2 / D 沙箱两圈 5 / E 越权字样契约 2 / F 装配接线 2）。
- `..\..\scratch\rootlayoutmut\run_all.py`（仓库外，绝对路径 D:\dev\gencode\workspace\agent\scratch\rootlayoutmut） — **13 格＝12 抓 + 1 对照**，账面 `summary killed=12 control-ok=1 other=0 cells=13`。其中 R2 第一版是**等价变异**（改 `CatLog` 常量声明会连带改掉用同一批常量搭起来的 `allRootCategories`，判据不成立），改成只动一行数据登记 `Category: RootCategory("LOG")` 才被杀。

## 6. 盘上清掉的五枚残留

`bindprobe/`、`pdfcache/`、`wt1.json`、`wt2.json`、`wtnode.txt`——都是探针批次留在数据根一层的东西，2026-10-27 可逆挪进 `..\scratch\_trash_mowen_20261027\`（仓库外，绝对路径 D:\dev\gencode\workspace\agent\grok\scratch\_trash_mowen_20261027），没有直接删。它们是 §4.9 那条 WARN 存在的理由：清单之外的名字不是本产品建的，报出来，由人决定。

## 7. 刻意还没做（待裁，别当漏改）

- **`state/` + `log/` 分层**与「七分类落成七个物理目录」：那要动打包脚本、实例锁与 e2e 禁名清单，用户这一批明确圈在「不改产品路径形状」。
- 数据根**自己**的名字 `.mowen` 没有回链清单：它由 `config.defaultRootName` 与 `htmlprint.dataRootName` 两份同值把着（已有一条同值围栏），且 app 的打包围栏用正则读那两行的**字面量形状**；改成回链会先打断那条围栏，判据一点没变强。
- 根 `server.exe` 与桌面交付包相对本批形状已陈旧：要跑前端/e2e 必须先重打包（构建落 `scratch`/`tmp` 那份，不动用户在跑的根 exe）。
