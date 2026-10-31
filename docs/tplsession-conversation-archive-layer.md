# tplsession：模板整理那条循环的会话档案层（实现文档）

对应目录：`src/internal/template/tplsession/`（2026-10-27 新增，服务「上传一份文档 → 整理成 HTML 模板」那条**不走画布**的 agent 循环）。
批次 4（清扫接线与文档收口）落地；三本验证台账见第 7 节。

## 0. 一句话

那条循环死掉时，用户手里原来只有一行回包文案；这一层让它变成**一行文案 + 一棵目录**：
`<数据根>/work/tempagentloop/<会话名>-<id>/session.json`，逐轮记录问了模型什么、它交了什么、哪一处不合格，
外加这一趟的现场文件（底稿 HTML、候选清单、PDF 页面图）。**成功即删，失败保留**，超龄由下次启动清扫。

## 1. 这一层为什么存在（旧形状缺什么）

画布那条主路有三行库记录（worker / task / run）加 `round_traces`、`agentloop_node_runs`，
跑坏了能去库里逐轮翻。上传整理这条路是 handler 直接调 `tplimport`，一行库都不写：

- 于是**轮数、每一轮的参数原文、工具结果、token 读数**在盘上没有任何痕迹；
- `Usage` 那三个数不在这里递出去就永久丢失（全仓唯一不写库的模型调用）；
- 用户裁定的「失败保留」如果只留一行文案、不给路径，那份留痕等于不存在 —— 所以
  `ScratchHint()` 必须由包自己出这一句，回执里念出绝对路径。

刻意**不做**的三件事（不是漏掉）：不复用画布那套 `LoopSession`、不做上下文压缩、不做会话列表界面。
这条循环是用户同步等着的一次上传，最长也就 `DefaultMaxRepair + DefaultMaxToolRounds` 那一档往返，
上压缩与库记录只会把「一行文案 + 一棵目录」这个形状复杂化。

## 2. 文件地图（每本住什么）

| 文件 | 行数 | 职责 |
|---|--:|---|
| `record.go` | 127 | 档案的**形状**与取值域：`Record` / `Limits` / `Round` / `Usage` / `File` 五枚结构、`StatusOK/StatusFailed/StatusRunning` 三枚状态、`MaxFieldChars = 4000`（按**字**裁）；文件头那三条承重口径是这一层的判据出处。 |
| `session.go` | 278 | 档案的**生命周期**：`Open`（建目录 + 发骨架）、`sanitizeName`（用户那一格 → 单段目录名）、逐段追加的六个方法、`MarkDone`/`Close`（成功即删／失败补终态）、`writeAtomic`（同目录 tmp + rename）。 |
| `sink.go` | 54 | 适配器：`Sink(sess)` 把 `*Session` 包成 `tplimport.SessionSink`。`sess == nil` 时返回**nil 接口**而不是 `&sink{nil}`。 |
| `session_test.go` | 321 | 生命周期行为测试：名字净化、逐轮 flush 可见、原子落盘、成功即删/失败保留、`StatusRunning` 只剩中途形状。 |
| `sink_test.go` | 190 | 适配器测试：nil 接口形状、`Turn`/`Artifact` 逐字段搬运、截断由接收方补。 |

## 3. `session.json` 的字段名（改标签要同步本文件与围栏）

顶层（`Record`）：`id` / `name` / `scratch` / `startedAt` / `endedAt` / `status` / `model` / `spec` /
`tools` / `limits` / `rounds` / `files` / `error`。

`limits`：`maxRepair` / `maxToolRounds`。
`rounds[]`：`index` / `phase` / `role` / `name` / `text` / `truncated` / `usage`（`usage` = `prompt` / `completion` / `total`）。
`files[]`：`kind` / `path` / `bytes` / `sha1`。

取值域：

- `status` ∈ `ok`（随即被删，盘上只剩中途那几版可能见过）／`failed`／`running`。
  **看见一枚 `running` 就知道上一次是被外力打断的**（进程没了、没走到 `Close`）。
- `phase` ∈ `convert` / `rename` / `import`（三枚定义在 `tplimport/sink.go`，本包原样落盘）。
- `role` ∈ `assistant` / `tool`，一轮通常成对出现。
- `kind` ∈ `draft` / `cands` / `page`。
- `rounds[].text` 一格里装三种东西（正文／工具参数原文／回灌的那句话），靠 `role`+`name` 区分：
  分三格会把一条往来拆散，档案要回答的是「这一轮模型看见了什么、吐了什么」。

## 4. 生命周期口径（判据的唯一出处）

1. **每次追加都 flush 一次**，不是等 `Close`。那条循环最容易死在模型调用之间（超时、进程被打断），
   而恰恰是那种时刻最需要现场。只在 `Close` 写文件，「失败保留」就只兑现了 handler 自己 catch 住的那半。
2. **成功即删**：`MarkDone()` ⇒ `Close()` 走 `os.RemoveAll(dir)`。模板已经落到 `work/template`，
   档案没有留的价值（第二份记录只会与库里的不一致）。
3. **失败保留**：没 `MarkDone` ⇒ `Close()` 补 `Status=failed`、`EndedAt`，最后一次落盘，目录留在盘上给人看。
   `Error` 为空时补一句「这一趟没走到落盘（handler 没有记下具体原因）」——
   读的人要能区分「handler 忘了记」与「这一趟本来就没原因」。
4. **收尸人只有一个**：`common.SweepAgentLoopTemp()`（一小时的线），接线在 `config/aimgmt.go`
   「`BindWorkRoot` 成功」那条腿里，与暂存根那本账**分两条日志、各点各的根**。
   判据是源码级围栏 `src/internal/config/tempsweep_fence_test.go`，理由见第 7 节。
5. **正文截断后入档、二进制不进 JSON**：一份 430KB 底稿抄进 JSON 会变成近一倍的转义串，
   而它作为文件本来就躺在同一棵目录里（`draft.html`）；档案只记 `path` + `bytes` + `sha1`。
   `sha1` 留它是为了让「档案说存了这份、盘上那份还是不是那份」可判——失败现场被人手工动过，只比字节数看不出来。
6. **档案写不下去不打断这一趟**：各方法里 `_ = err`。档案是现场，不是这条循环的依赖；
   为一枚页面图落不了盘而把用户那份文档报死，比少一枚产物糟得多。
   但 `Open` 里那次首发例外：连骨架都写不下去就撤掉目录、把错交回调用方（那里还没有别的访问者）。
7. **会话名是用户输入**：`sanitizeName` 只做「不会因此报死」的净化（分隔符换下划线、裁到 60 字、去空、
   兜底 `session`），真正的边界判据在 `common.MkdirAgentLoopTemp` 那道单段闸门。
   空白必须在净化**之前**判掉：`common.SanitizeSegment` 在 Windows 上会把空串补成 `"_"`，
   拿它的输出再判空会让同一份档案在非 Windows 叫 `session`、在这台机器叫 `_`。
8. **这一棵目录在文件工具沙箱的第 2 圈（`work`）里面** ⇒ 开了工具之后，模型读文件的工具读得到
   这一趟的文档正文与档案。这是刻意接受的代价（给会话目录单开一圈对工具毫无保护意义，只是把它藏起来）；
   密钥与业务库在圈外，见 `common/rootlayout.go` 那条 `TestWorkCircleExcludesDatabaseAndUserConfig`。

## 5. 依赖方向（为什么接口在 tplimport、适配器在这里）

```
web/handler  ──构造──▶  tplsession.Session ──Sink()──▶ tplimport.SessionSink（tplimport 逐轮调用）
      └── newResumeTplTools(...) ──▶ tplimport.ToolSet（注册表 / ToolPolicy / 沙箱 / 截断都在 handler 那侧）
```

- 接口与 `Turn`/`Usage` 类型定义在**生产者**那一侧（`tplimport/sink.go`），因为只有它知道每一轮交了什么；
  「怎么把它们变成盘上的 JSON」是本包的事。适配器放进 handler 等于把存储形状漏到 HTTP 层。
- 依赖方向因此是 `tplsession → tplimport`（只用类型，不调它的循环）。反方向一行都不许写：
  `tplimport` 口径 3 说死「本包一个字节都不落盘」，一旦它 import 回本包，那条口径就名存实亡。
- `tplimport` 里所有上报走 `reportTurn`/`reportArtifact` 两枚判空入口，`nil` 是常态而不是错误；
  刻意**不**包一层 no-op sink —— 那样「档案到底接上没有」在盘上看不出来。
- 会话目录建不起来时 handler 只 WARN，`sess` 为 nil：本包每个方法开头判一次 nil（可 nil 调用），
  这样调用方不必到处 `if s != nil`；同时 `sess.Dir()` 回空串 ⇒ 工具那一维同批不开（没有会话目录＝没有第一圈）。

## 6. 会话目录里到底有什么

```
<数据根>/work/tempagentloop/<会话名>-<id>/
    session.json          档案本体（tmp + rename 原子写）
    draft.html            kind=draft：文档转出来的 HTML 底稿
    cands.txt             kind=cands：结构层交给模型起名的候选清单
    pages/page-1.png …    kind=page：PDF 那一趟喂给视觉模型的页面图
```

`rel` 由调用方的代码给出（不是用户输入），所以 `WriteArtifact` 不设边界判据；子目录由 `MkdirAll` 顺手建。
`convert` 那一步**不接工具**是刻意的：那一刻目录里除了页面图本身什么都没有（底稿正是这一步的产出），
给它读文件的口子只会让它分心。面板上那枚工具旋钮因此只作用于后两步（`rename` / `import`）。

## 7. 验证：包内测试 + 三本台账

- 包内：`go test ./src/internal/template/tplsession/`（生命周期 + 适配器两本）。
- 台账（都在仓库外 `scratch/agentloopsess/`，先 `--drycheck` 再 `run`）：
  - `run_all.py`：handler 接线与会话档案（`./src/internal/web/handler/`），19 正格 + 2 对照，账面 `ledger.md`；
  - `run_fence.py`：批次 3 那枚工具旋钮的前端静态围栏（`./src/internal/web/`），15 正格 + 2 对照，账面 `ledger_fence.md`；
  - `run_config.py`：批次 4 启动清扫的**接线形状**（`./src/internal/config/`），7 正格 + 2 对照，账面 `ledger_config.md`。
  三本靶子不同，格子不重叠；经验与教训按本记在 `scratch/agentloopsess/notes.md`。
- e2e：`e2e/verify_resume_tpl_upload.js` 的 `1c'` 那一组量 chip 形状（数量＝注册表只读数、13×13 勾选框、
  提交钮仍在表单内、勾选读数会变、重画后勾选还在），并把勾中的那颗工具名回读假模型的 `/__log`
  （`toolNames` 是下发清单的全貌，index 0 仍是那颗输出工具）。

## 8. 改这一族之前要知道的坑

1. **清扫没有可观测的行为窗口**：夹具里的根刚建出来，永远 0 条残留，行为测试跑起来什么都不发生。
   所以那两条判据只能读源码，而且要读 `codeOfNoComments` 那一份 —— 同族登记过「整句删掉抄进紧邻注释」的坑。
2. **两条日志必须按「调用之后紧跟的那段」切**，整段 `Contains` 会把「对调两条文案」这种变异放过 ——
   而那恰恰是「两本账合成一条、说不清收的是哪一棵」的形状。
3. **`Sink(nil)` 必须返回 nil 接口**：`&sink{nil}` 会让 `tplimport` 那侧的 `sink != nil` 判空整片失效。
4. **这族用例必须串行**：会话根取自 `BindWorkRoot` 写进包级变量的那枚全局值，`t.Parallel()` 会让两趟上传往同一棵目录里写。
5. **改名要三处同批**：`json` 标签（本文件第 3 节）、`common` 那枚目录名常量、前端说明句里点名的那一圈
   （`static_resume_tpl_tools_fence_test.go` 会去 `common` 现取两个名字拼出说明句）。
