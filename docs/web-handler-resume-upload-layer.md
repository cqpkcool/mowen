# web/handler：上传整理那一族的实现文档（会话档案 + 工具旋钮）

对应文件（`src/internal/web/handler/`，2026-10-27 批次 1~3 追加，未提交）：

| 文件 | 行数 | 这一本住什么 |
|---|--:|---|
| `loop_handler_resume_upload.go` | 460 | `POST …/template-library/uploads` 整条路：收一份文档 → 转 HTML → 本地结构合成或模型重写 → 模型只起名 → 落盘一对（`<名>.html` + `<名>.schema.json`）→ 回执。本批加的是**会话档案的接线**（`Open` / `Sink` / `SetTools` / `SetLimits` / `bail` / `MarkDone`）与 multipart 那几格的取法。 |
| `loop_handler_resume_upload_tools.go` | 170 | `resumeTplTools`（实现 `tplimport.ToolSet`）＋ `resumeTplToolsOf`（读名单）＋ `toolSetNames`（进档案那一格）。注册表、`ToolPolicy`、沙箱、截断**只认识这一本**，`tplimport` 一概不认识。 |
| `loop_handler_resume_template.go` | 641 | CRUD 那一边（列/树/预览/读源/存源/按提示词改/移动/删）。本批只动了一行：`const resumeTplToolsField = "tools"`（字段名的**唯一**出处）。 |
| `loop_handler_resume_upload_session_test.go` | — | 会话档案接线的行为测试（nil 会话、成功即删、失败保留、回执里念出目录）。 |
| `loop_handler_resume_upload_tools_test.go` | — | 工具集的行为测试（三种 multipart 写法、只读基座、空名单回 nil 接口、截断按员工生效值）。 |

配套的界面侧围栏住在上一层：`src/internal/web/static_resume_tpl_tools_fence_test.go`（五条，读 `go:embed` + `webstatic.Read` 现拼的那份 JS/CSS）。

## 1. 这一族在本批加了什么

用户裁定原话：**「可以设置需要调用那些工具」** + **「把相关内容放到 .mowen/work/tempagentloop/ 下以 json 格式记录回话内容」** +
**「一个 agentloop 结束后就自动删除临时工作目录」**（细化为「成功即删，失败保留待清扫」）。

落点三处，缺一处都不成立：

1. handler 造出会话目录（`tplsession.Open`）并把工具的工作目录钉到它上面；
2. handler 按用户勾中的名字造 `ToolSet`（只读基座 + 白名单减法），交给那条循环；
3. 循环每一轮往 `SessionSink` 上报，档案逐轮落盘；成功 `MarkDone` ⇒ `Close` 整棵删掉。

## 2. 装配顺序（承重，别顺手调换）

```go
wantName := resumeTplNameOf(...)                                  // ① 会话名：用户那格，缺省＝上传文档的主干
sess, serr := tplsession.Open(wantName, mc.Model, spec)            // ② 建目录 + 发档案骨架；失败只 WARN
defer func() { _ = sess.Close() }()                                // ③ 收尾：成功支删目录，失败支补终态
effCfg := h.owner.EffectiveConfig(wid)                             // ④ 该员工的生效配置（截断上限要用它）
tools := newResumeTplTools(h.tools, effCfg, sess.Dir(), resumeTplToolsOf(c.R.MultipartForm))
sink := tplsession.Sink(sess)                                      // ⑤ nil 会话 ⇒ nil 接口
maxTool := 0; if tools != nil { maxTool = tplimport.DefaultMaxToolRounds }
sess.SetTools(toolSetNames(tools))                                 // ⑥ **当时真生效**的那两枚才进档案
sess.SetLimits(tplimport.DefaultMaxRepair, maxTool)
bail := func(why string) { sess.NoteFailure(why); panic(common.ErrBadRequest(why + sess.ScratchHint())) }
```

- ② 排在 `spec` 那把体量闸**之后**：说明书写得太长要在转 HTML 之前就报死，别先建一棵没人要的目录。
- ⑥ 的两枚旋钮必须在造完 `tools` 之后写：面板上勾了 `read_file` 而这一趟压根没接上，档案里却写着它，
  **比没有档案更坏**。
- `sess` 为 nil 时不需要任何判空分支：`tplsession` 那侧每个方法自己吞掉，而 `sess.Dir()` 回空串
  ⇒ `newResumeTplTools` 拿到空工作目录后仍会造出工具集，但那一趟没有现场可读；这条分支由
  `resumeTplToolsOf` 返回 nil（用户没勾）时先一步短路成 nil 接口。

## 3. 三条承重口径（`loop_handler_resume_upload_tools.go` 文件头）

1. **基座策略是 `PolicyReadOnly`，不是 `PolicyFull`。** 这一趟是用户同步等着的一次文档整理，
   产出只从那颗输出工具走，写文件／执行命令在这里没有任何正当用途。
   **用户在面板上勾了什么都不会把写类工具放进来**——勾选只在只读那一档内再做减法
   （`newResumeTplTools` 里 `!tsvc.PolicyReadOnly.Allow(t)` 那一支连进名单的资格都没有）。
2. **工作目录钉在会话目录**：模型真去 `read_file` 读到的是这一趟自己的现场
   （`draft.html` / `cands.txt` / `pages/*.png`，由 `tplsession` 落的盘）。
   沙箱仍是那两圈（员工工作目录 + `<数据根>/work`），这一枚只是把第一圈挪到会话目录；
   第二圈与附件目录必须同批设（`SetWorkRoot` / `SetUploadsDir`，与画布那条主路同一只手），
   少了那两行 `pdf_to_markdown` 之类的附件解析会一律回「上传目录不可用」。
3. **名单外的名字不进 `Specs`**，而 `tplimport` 在真调用前还会再问一次 `Allowed` ——
   那是给模型硬调清单外的东西准备的**回灌文案**，不是第二道执行闸。同一件事在两处各判一次，迟早有一处漂。

## 4. 名单的三种写法必须算出同一份

`resumeTplToolsOf` 认「可空、可重复、可以逗号挤在一格」：`FormData.append('tools', n)` 连发 N 次是复选框最自然的形状，
而 curl 试接口的人习惯 `tools=a,b`。两种算出来的名单若不同，「页面上勾了、curl 里没生效」这种假故障永远查不下去。
空白项直接丢（空串进名单只会让 `Specs` 少一颗却什么都不说明）；`seen` 去重，重复勾选不重复下发。

`selected` 为空 ⇒ `newResumeTplTools` 返回 **nil 接口**（那一维**没开**，而不是「开着一颗都不给」）：
旧客户端、e2e 夹具与「没勾选」都走这一支，`tplimport` 那边 `tools == nil` 时下发清单与轮数形状与加这一维之前逐字节相同。

## 5. 面板上那一排 chip 的数据来源

- 清单只有一个出处：`GET /api/tools`（`factory.go:368`）逐颗报 `name/group/description/readOnly/parameters`。
  前端 `alRtpLoadTools` 只留 `readOnly === true` 的那些，**不自己抄一份名单**（注册表长工具的那天它就陈旧）。
- 字段名唯一出处是 Go 侧的 `resumeTplToolsField`；前端 `fd.append('tools', …)` 与它同名，
  这条同源性由 `TestResumeTemplateToolsFieldSharesOneName` 钉。
- chip 的重写判据是「名单签名」（只有名字列表），勾选态**刻意不在签名里**；禁用态每次同步（`cb.disabled = !!st.busy`）。
  这两条一旦写成「签名含勾选态」，点一下就整片 `innerHTML` 重写、刚点中的那枚被换掉。
- 说明句必须点名 `<数据根>/work/tempagentloop/` 那一圈（勾了工具要知道模型读的是哪儿）；
  围栏去 `common` 现取 `WorkDirName` 与 `TempAgentLoopDirName` 两个常量拼出那一串，两种声明写法都认。

## 6. 落点与清扫（这一族之外、但同一条链）

- 模板库：`<数据根>/work/template/`，唯一出处是 `render` 包里那一对：`ResumeLibraryBase`（交数据根本身）+ `libraryDir`（圈内那一层由它拼，`template/render/render.go:470`）。面板与执行链路各解各的，必须解出同一处。
- 会话根：`<数据根>/work/tempagentloop/`，`common.AgentLoopTempRoot()`；**不在绑定那一刻建**（用时自建）。
- 清扫：`common.SweepAgentLoopTemp()`，一小时的线，接线在 `config/aimgmt.go` 「`BindWorkRoot` 成功」那条腿里，
  与暂存根那本账分两条日志、各点各的根。判据 `src/internal/config/tempsweep_fence_test.go`（读剥注释那份）。

## 7. 验证（三本台账 + e2e，账面都在仓库外）

| 靶子 | 命令 | 账面 |
|---|---|---|
| handler 接线与会话档案 | `python scratch/agentloopsess/run_all.py` | 19 正格抓到 + 2 对照全绿（`ledger.md`） |
| 前端静态围栏（批次 3 那枚旋钮） | `python scratch/agentloopsess/run_fence.py` | 15 正格 + 2 对照（`ledger_fence.md`） |
| 装配里启动清扫的接线形状（批次 4） | `python scratch/agentloopsess/run_config.py` | 7 正格 + 2 对照（`ledger_config.md`） |
| 真浏览器 | `bash e2e/run_resume_tpl_upload.sh`（先 `go build` 出被验的那份 exe，`MOWEN_E2E_BIN` 给绝对 Windows 路径） | PASS=157 / FAIL=0，含 `1c'` 那 7 格 chip 形状与「勾中的那颗真的下发到模型」 |

三本的分工与教训记在 `scratch/agentloopsess/notes.md`（第五节是批次 4 那本）。

## 8. 改这一族之前要知道的坑

1. **nil 接口 vs 包着 nil 的接口**：`tplsession.Sink(nil)` 必须返回 nil，否则 `tplimport` 里
   `sink != nil` 那几处判空整片失效。
2. **`request.tools[0]` 永远是那颗输出工具**（`withTools` 把白名单**追加在后面**）。假模型与 e2e 都按这一条读，
   改成前面插会把这条隐含契约打断，症状是「后端说没有按要求调用工具」。
3. **档案里写截断后的文本**：`Invoke` 回的是截断那一份，`tplimport` 直接记它——档案要回答的是
   「模型下一轮读到了什么」，而不是「工具本来能吐多少」。
4. **失败回执必须念出目录**（`ScratchHint()`）。只说「没有保存任何文件」而不给路径，「失败保留」这半条承诺等于没兑现。
5. **三处跨语言围栏按字面读这一族的文件**（见 `loop_handler_resume_upload.go` 文件头那条 ⚠）：
   挪东西之前先想清楚那句话该由哪一本被读到。
6. **会话名是用户输入**：净化在 `tplsession`，真正的单段边界在 `common.MkdirAgentLoopTemp`；
   不要在这一层再加一把尺（口径 4）。
