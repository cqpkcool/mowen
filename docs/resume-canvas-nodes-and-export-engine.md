# 简历成稿这一族：三枚画布节点与它们底下的四台引擎

落地日期 2026-10-21。这份是**实现文档**（哪一层干什么、口径落在哪个函数、改完要跑什么），
不是需求文档。需求侧的形状写在 `docs/project-function-map.md` §3（三枚新节点那一三行）
与 §4（出厂画布 `resume-template` 那条描述）。

```
画布上：开始 → 思考（整理简历素材） ↔ 成稿分流 → 工具（读素材）
                            └──（不再要工具 / 轮数达上限）──┐
                                                          ▼
                              约束生成（模型调用约束） → 渲染并导出（模板渲染，含 pdf/docx/pptx）
                                                          → 校验交付 → 交付验收分流 →（判负）回成稿 / （通过）结束

代码里：nodes/model_constraint.go ─┐
        nodes/template_render.go ──┴─→ internal/template/render   （数据契约 + 出厂 9 套 + 渲染 + 那棵模板库）
                                      internal/template/export   （JSON→Markdown→docx/pptx、HTML→pdf）
                                        internal/htmlprint       （无头 Chrome 打印）
                                        internal/docproc/pptxgen （Markdown→OOXML）
        nodes/workspace.go ──────────→ internal/common.ResolveWorkerWorkingDir（工作目录的唯一货币）
        两处读模板 ──────────────────→ internal/template/render.ResumeLibraryBase（数据根 → 其下 template/）
                                       （handler 与节点各解各的＝「面板列得出、节点读不到」那条静默失败的起手式）
```

一条总口径贯穿全部五层：**同一件事只有一个实现**。工具链（`render_resume` / `html_to_pdf` /
`ppt_write`）与画布节点走的是同一批函数，所以模型自己调工具产出的那份文件，与画布上那两颗
节点产出的那份，逐字节相同。分两处实现早晚会在某一条参数上分叉（`missingkey=zero` 漏一边就是一份空白页）。

---

## 1. `src/internal/htmlprint` —— HTML → PDF

**职责**：把一份本地 `.html` 用无头 Chrome 打印成 PDF 字节。整个仓库只有这一处会起 Chrome 打印，
`tool/impl/html_to_pdf.go` 与 `resume/export/pdf.go` 都是它的两个调用方。

| 出口 | 契约 |
|---|---|
| `Papers() []string` | 纸张取值域的唯一出处（当前 `a4` / `letter`）。前端下拉与配置层都对着它比，不手抄第二份。 |
| `IsPaper(p string) bool` | 大小写与空白先收过再问。 |
| `DefaultPaper = "a4"` | 留空时的纸张。**注意**：留空才回落缺省，填了不认的名字**不回落**（见下）。 |
| `Print(htmlPath string, o Options) ([]byte, error)` | 输入必须是盘上真实存在的 HTML；返回 PDF 字节，落盘由调用方做（这样调用方能按自己的引擎名记账）。 |

四条硬口径（第 4 条于 2026-10-27 加，用户报「点生成 HTML 模板时弹黑窗体」）：

1. **非法纸张必须报错，不能悄悄换 A4**。`Options.Paper` 填了不认的名字时 `Print` 直接失败，
   理由是「纸张 xx 不支持（可选 a4 / letter）」。这一条于 2026-10-21 改过：以前是回落 A4，
   于是回执写着用户填的名字、盘上却是另一份尺寸——那是骗人。
   改这条会让 `html_to_pdf` 工具的既有行为变严（同一个决定的两面，如实记在这里）。
2. `renderSettle`（600ms）与 `printTimeout`（120s）是两件事：前者等排版稳定，后者是整条打印的天花板。
3. 缺 Chrome 时的错误必须点名 Chrome，而不是「转换失败」——「失败」与「这台机器没装」是两个不同的下一步。

4. **起浏览器那一手必须掐掉 Windows 给它配的控制台窗**。交付出去的 `server.exe` 是 GUI 子系统
   （名下没有控制台），而随包捆绑的 `chrome-headless-shell.exe` 是 CONSOLE 子系统，
   Windows 于是在起它那一刻现场新建一张**可见黑窗**——`--headless` 只管渲染，不管窗口。
   chromedp v0.16.0 起手不设 `SysProcAttr`（`allocate.go:183` 只在 `modifyCmdFunc` 非空时才碰那把 cmd），
   所以起手权要用 `chromedp.ModifyCmdFunc(subproc.NoConsole)` 收回来，且**只在 windows 挂**
   （`ModifyCmdFunc` 是整份替换库默认那份，Linux 里面有 `Pdeathsig=SIGKILL`；
   判据是 `consoleHookNeeded(goos)`，见 `htmlprint.go`）。
   两格验证缺一不可：`noconsole_windows_test.go` 用 FreeConsole 复刻那张「名下没有控制台」的父进程，
   量的是选项到 `CreateProcess` 这一段真不真（对照腿会真闪一张窗，那是被判的症状本身，不许跳）；
   `htmlprint_test.go` 整行钉住产品链路上「到底挂不挂」。

**改完跑什么**：`go test ./internal/htmlprint/`。

## 2. `src/internal/docproc/pptxgen` —— Markdown → PPTX

**职责**：把一份「幻灯片脚本」写成正宗的 OOXML `.pptx`（自拼 zip + 三份 part，不依赖任何第三方库）。

| 出口 | 契约 |
|---|---|
| `type Slide` / `type Block` / `type Kind` | 一张幻灯片 = 一个标题 + 若干块；块 kinds 只有 `title` / `bullet` / `number` / `text`。 |
| `Build(path string, slides []Slide, docTitle string) error` | 落盘。写完不回头读（回执由调用方按盘上事实给，见 `export.statOK`）。 |
| `ParseMarkdown(md string) []Slide` | 2026-10-21 新增。把 Markdown 切成 `[]Slide`：出现 `---` 就**只**按它分张；否则只在 `#` 一级标题处分张（`##` 及更深留在本片当片内小节）。`-`/`*` 与 `1.`/`2)` 都是项目符号（序号前缀整段剥掉，正文一个字不残），`#` 前缀行是标题。 |

`ParseMarkdown` 这一层为什么要长在 pptxgen 里而不是 export 里：**切张规则是 PPT 的形状知识**
（哪一行算标题、`---` 之后新起一张），放调用方就会长出第二套切法。`tool/impl/ppt_write.go` 与
`resume/export/pptx.go` 两个入口因此共用同一份解析。

两条既有偏差已在 2026-10-21 这一批改掉（用户批准），现在的尺子与文案同一条：
- 切张：`ppt_write` 的描述一直写着「每个 `#` 一级标题起一张新片、`##`/`###` 是片内小节」，
  解析器原先却认**任何** `#` 前缀行——一份只有 `##` 的稿子会裂成一堆只剩标题的空片。
  现按 `isLevelOneHeading`（正好一枚 `#`）切，由 `TestParseMarkdownNoRuleSplitsOnLevelOneOnly` 钉住；
- 有序项：原先用「第一个空格/点/括号」的下标切片剥前缀，`1.` 里先命中的是那个点，于是留下
  `". 做 X"`（`2)` 同理留括号）。现改成 `reOrdered` 的分组起点切片，由
  `TestParseMarkdownOrderedPrefixStripped` 逐枚钉 `1.` / `2)` / `1.2. 非列表` 三形。

**改完跑什么**：`go test ./internal/docproc/pptxgen/ ./internal/tool/impl/`。

## 3. `src/internal/template/render` —— 数据契约 + 出厂 9 套 + 渲染 + 那棵模板库

**职责**：回答四个问题——什么是一份**合契约的简历数据**、出厂有哪几套主题、那棵模板库住在哪个目录、
怎么把数据渲成页面。
它是这一族唯一的判据出处：提示词里的格式骨架、面板上看到的栏目清单、校验用的键白名单，
全部来自同一次反射（`resumeShape()`）。

| 出口 | 契约 |
|---|---|
| `Validate(raw []byte) Report` | 解析 + 形状扶正 + 内容判据。`Report{Data, JSON, Fatals, Notes}`；`OK()` 只看 Fatals。 |
| `Report.FatalsText() / NotesText()` | 逐条「- 路径：说明」的中文文本，直接进提示词与面板。 |
| `SchemaHelp() string` | 一份可照抄的空骨架 JSON（含嵌套条目）。约束节点的提示词内嵌它。 |
| `BuiltinSections() []string` | 顶层栏目名（字典序，11 枚）。面板的栏目勾选表 ⇔ 这张表，由跨语言围栏逐条对。 |
| `BuiltinIDs/BuiltinName/IsBuiltin/BuiltinBytes(baseDir,id)` | 出厂那 9 套的名单与中文展示名，只来自 `builtinNames` 那一张表。这张表现在同时是三件事的唯一出处：**释放哪几份**、**树上那一行叫什么**、**身份判据**（`内置/` 那一层里叫这个名字的文件＝出厂件，不可删、不可移；判据是 `IsBuiltinSlot`，所以前端交回来的裸 id（`classic`）与带层的盘上路径（`内置/classic`）两种写法都拦得住——只认其中一种就是给另一种留一条能删掉出厂件的缝）。`BuiltinBytes` 2026-10-24 起收 `baseDir`，读的是盘上那一份，入参不是出厂 id 时报死（调用方拿它当断言用）。 |
| `RenderBytes(tplBytes, name, data []byte) ([]byte, error)` | stdlib `html/template`，`missingkey=zero`。工具与节点共用。 |
| `ResumeLibraryBase(dataRoot)` | 模板库的**目录口径唯一出处**：数据根本身，其下 `template/` 才是那一层库根。面板那一栏（`handler.resumeTplBaseDir`＝`ResumeLibraryBase(config.RootDir())`）与执行链路（`nodes.resume_template_resolve`＝`ResumeLibraryBase(ctx.DataRoot)`）两边都调它——各解各的就长成「面板列得出、节点读不到」。旧口径「每个员工一份 `<工作目录>/resume-templates/`」已并进来这一棵。 |
| `ReleaseBuiltinTemplates(baseDir)` | **go:embed 只留作出厂源**：启动时把 `templates/*.html` 释放成库里 `内置/` 那一层的真文件（2026-10-24 第九回合「真搬家」：落点由 `templateRel` 这一枚别名腿承担，id 仍是裸名 `classic`，`workConfig.theme` 里存量那枚不改）。四条口径——⓪**先搬家、再补缺**，同一枚 `releaseMu` 同一趟（`moveBuiltinsIntoGroupDir` 把还躺在库根的出厂裸名一次搬进 `内置/`；反过来先补缺会让 `内置/classic.html` 拿到出厂字节，用户改过版式的那一份随后被降格成 `classic-2`——顺序是承重的，同一趟还顺带把「列得出、读不到」的库根同名影子按 `stemFree` 让位）；①**只补缺失，已存在一律不动**（用户改过的版式每次启动被冲回出厂值＝偷吃他的编辑；代价是出厂件后来改版式时存量机器看不到新版本，与画布模板那条陈旧性同一个形状，要生效得删盘上那一份再重启）；②**只看该住的那一层**（往别的目录塞一份同名的经典版式不会把出厂件挡掉，反之出厂件被移走也不会长出第二份）；③单份写失败不中断其余。`releaseMu` 护住「启动释放」与「读口那次惰性自愈」同时补同一份文件的路——两条 `WriteFile` 交错会读出半截 HTML。 |
| `TemplateBytes(baseDir,id)` | **运行期唯一一条读模板字节的路**：出厂件与用户上传的走同一条（旧形状是出厂读 embed、用户读盘，两把尺）。id＝相对库根的**路径**（去扩展名，`a/b/我的模板`）；库里那枚恰好是出厂件而库根那份不在盘上时，先就地释放再读——否则「面板还没打开过就跑画布」那一趟会因为 `classic.html` 缺失报死，而那是程序自己该补齐的东西。 |
| `ListTemplateTree` / `CreateTemplateDir` / `DeleteTemplateDir` / `MoveTemplate` / `ListTemplates` / `SaveUserTemplate` / `DeleteUserTemplate` | 那棵树本身：`ListTemplates` 只列**库根那一层**（平表读口，树形之后作向后兼容），其余走 `ListTemplateTree` 递归。`baseDir` 一律由调用方递进来（见上面 `ResumeLibraryBase` 那一行）；id 先逐段净化（`safeUserTemplateID`），落点再二次校验仍在这层目录内（净化后仍带穿越的那一种）。出厂那 9 套不可删（`DeleteUserTemplate` 里的理由是「删了下次启动会按出厂那份补回来」）、不可移（`MoveTemplate` 口径 1），这一条在 handler 与这里各判一次——两道闸不是一道。**列举这一趟不许有写**：树上每一行都得是盘上的文件（`.layout.json` 归位台账与虚拟「内置」组 2026-10-24 一起退场，理由见 tree.go 文件头口径 2）。 |
| `(*ResumeRenderData).SectionEmpty(key) bool` | 某一顶层栏目**有没有真内容**。未知键保守报 `true`。 |
| `(*ResumeRenderData).FilledSections() []string` | 这轮真收下了哪几栏（字典序），写进节点账面与注入块。 |

五条承重口径：

1. **扶正与判死分两档**。数组写成字符串列表、数字写成文本这类「形状歪但同一份数据」的自动扶正并记
   `Notes`；写成对象/未知键这类只能判死并记 `Fatals`——留着它只会渲染出空白栏。
2. **空壳不算有内容**（`sectionFilled`）：空数组、只含 `{}` 的条目、全空白的 `basic`、值是空数组的
   `customData` 都算「没有这一栏」。这是 `requireSections` 的立足点，否则模型交一批空壳就能过闸。
   唯一例外是 `globalSettings`：它的口径是「写没写过设置」，有键就算写过。
3. **输出必须可复算**：`customData` 的栏目名按字典序落盘，同一份输入两次的字节与结论次序逐位相同
   （`Validate` 有专门用例钉这条）——否则重问提示词每轮都不同，e2e 与台账没法比。
4. 模板里没写的键**判死**（「模板里没有这个键，写了也不会出现在简历上」），而不是静默丢掉。
5. **盘上是唯一原件**（2026-10-24 存储改址，用户原话「不要嵌入方式引用，释放到 `<数据根>/template/`
   通过目录来管理」）：出厂那 9 套从 `go:embed` 搬成库根里的真文件之后，「读一份模板」只剩一件事可做，
   用户在面板上改的那一版、节点执行时读的那一份、盘上躺着的那一个文件，是同一个东西；
   代价是**没有数据根就没有模板库**（改址前出厂件嵌在二进制里，不要任何目录也读得到）——
   这一条由 `nodes` 那族的 ⑤′ 与 `resume_nodes_test.go` 钉住，handler 与节点两侧都对空根报死并给出路。

**改完跑什么**：`go test ./internal/template/render/`（契约、出厂释放与唯一读口、目录树与移动、版式取用值
四族；用例数别抄在这里，现数 `grep -c '^func Test' src/internal/template/render/*_test.go`）。

## 4. `src/internal/template/export` —— 一份数据 → pdf / docx / pptx

**职责**：画布上「文档转换」那一格的落地层，也是工具链的共用出口。不调 LLM、不判格式合法性。

| 出口 | 契约 |
|---|---|
| `Convert(req Request) []Result` | 按勾选逐格式独立成单。**不返回 error**：「转换失败」是逐格式的事实，压成一个 error 就丢了「哪条成了」。 |
| `Request{Data, HTMLPath, OutDir, Base, Formats, Title, Paper, Background}` | `Data` 必须是**已过 `render.ValidateDocData` 扶正的数据**；`HTMLPath` 只有 pdf 那一条吃。 |
| `Result{Format, Path, Bytes, Engine, Err}` / `Result.OK()` | 每条一个回执。`Engine`：**pdf 那条是实际跑起来那枚浏览器的现读身份**（`bundled/156.0.8078.47`、`system/unknown`…，档位与判据见 `htmlprint/discover.go`），docx/pptx 两条仍是常量 `docproc-native` / `pptxgen-ooxml`。 |
| `Formats() / FormatNames() / IsFormat()` | 格式取值域（`pdf`/`docx`/`pptx`）与人话名，前端勾选表 ⇔ 这张表。 |
| `statOK(f, engine, path)` | 写完按**盘上事实**回执（存在且非 0 字节）。「写函数返回 nil」不算成功。 |

三条承重口径：

1. **一条失败不拖其余**。勾了三种而本机既没随包捆绑的浏览器、也找不到 Chrome/Chromium 时，必须拿到
   docx/pptx 两条成功回执 + 一条**点名每一处试过的位置**的失败回执，而不是整批失败——那会让人以为
   转换节点坏了。（那句回执现在最该指的是交付包里那枚 `chrome-headless-shell`，不是「去装 Chrome」。）
2. **docx/pptx 不解析 HTML**。HTML 是排版结果，从里面抠段落要么引一个 HTML 解析依赖、要么写一份会漏的
   正则；两条都不如直接拿那份**已校验的 JSON** 现搭 Markdown（`markdown.go`），再交给已经验过的写手。
   这也是「模板渲染节点不许改写内容通道」那条口径存在的原因。
3. **不认识的格式名原样还一条失败回执**，而不是悄悄少一条——少了的那条最容易被读成
   「支持它但这次没出」，那是查不动的。`normalizeSelection` 在「一个合法的都没勾上」时返回空集合，
   调用方（节点）据此当场报死，避免被读成「没勾＝三种全出」。

**改完跑什么**：`go test ./internal/template/export/`（8 条：独立成单、缺 HTML、0 字节、非法格式名、
留空＝三种全出、标题回落链、绝对路径闸门、扩展名）。

## 5. `src/internal/loop/nodes` 的两枚新节点 + `workspace.go`

（2026-10-21 合并：「模板渲染」与「文档转换」合成一枚「渲染并导出」，见下行表格那条说明。）

| 文件 | 类型键 | 调模型 | 一句话 |
|---|---|---|---|
| `model_constraint.go` + `model_constraint_config.go` | `model-constraint` | 是（独立评估会话，1～1+maxRepair 次） | 只准交一份合模板契约的简历 JSON；合格才写内容通道，并把 JSON 与**对应主题的 HTML 模板**同批落盘。 |
| `template_render.go` + `template_render_config.go` | `template-render` | 否 | 那份 JSON + 一份模板 → `resume.html` 落盘，**并就地**转 pdf/docx/pptx（与页面同目录、同主干）；**改写内容通道**为逐格式收据。 |
| `workspace.go` | — | — | 这一族共用的落盘两手：取工作目录、把用户手打的文件名收成一名、挑上游产物、记产物清单。另加「按数据里某一栏命名」那一族：`artifactPathPlaceholderRe`（`{点分路径}` 是唯一形状，旧的单段别名 `{name}` 2026-10-25 整枚摘掉）/ `artifactNamePaths`（收集占位路径、去重、定次序）/ `artifactNameSegs`+`artifactNameSegment`（逐枚取值并收成安全字形，**取不到或仍是「待填写」这类占位字都判失败**，2026-10-22）/ `expandArtifactPaths`（逐枚替换、其余字节一个不动）/ `segsInPathOrder`（账面那串的次序）/ `safeArtifactRel`（只留一层子目录、剔 `..` 与非法字符）。 |
| `resume_template_resolve.go` | — | — | 「一格 theme → 那一份模板字节」的唯一一处解析：拿那枚 id 去**全局库**（`resumeLibraryDir`＝`render.ResumeLibraryBase(DataRoot)`，即 `<数据根>/template/`）读那一份真文件——2026-10-24 起出厂件与用户上传的同住这一棵、同一条读法，不再有「先内置后上传」两次查表；读不到才回落 `classic`（并把被放弃的原值留在 `FallbackFrom`）。`DataRoot` 为空一律报错：改址后没有数据根就没有库，按 `WorkspaceRoot` 去推或按进程 cwd 猜都是第二套目录货币。两枚节点共用它。 |

四条只有代码里才看得见的口径：

1. **theme 只有一枚格子、只有一处解析**。格子住在「配置」栏里（2026-10-21 起是一枚隐藏 input，真身是
   `workConfig.theme`），编辑器是节点弹窗的「模板」那一栏——它由画布工具栏那枚「简历模板」浮层搬进来，
   原先「配置」栏里那枚手抄的主题下拉整族退场（后端加一套主题而前端不跟＝静默选不到，正是旧台账 W3 那把刀）。
   约束节点照旧把「JSON + 与之对应的那份模板」同批落盘，渲染节点的 `builtin` 档读同一格；
   而「这一格此刻读不读得到」在配置层判不了（那一层看不到工作目录），所以解析只写在
   `resume_template_resolve.go` 一处、两枚节点共用——各写一遍早晚漂成两把尺：同一行模板，
   约束节点落盘成功、渲染节点报死。
2. **判不通过时不写内容通道**（约束节点），也不 `Inject`。内容通道留给上游那段素材，判定通道写着差在哪，
   回炉还是收口是画布上分支的事——与 `judge` 节点同一套（判定不通过也返回 `passed`）。
   紧随其后的渲染节点因此报死，并点名「模型调用约束判它不合格时不会写这一格」。
3. **渲染节点挑模板时排掉自己的输出**（`lastHTMLArtifact(ctx, ownOut)`）。自环重跑（渲染→分支→渲染）时
   清单里既有上一轮成品也有上游模板，不排就会拿渲染结果当模板再渲一次——每轮都「成功」，内容在套娃。
4. **渲染并导出的数据取自内容通道、页面取自产物清单**（`lastJSONArtifact` 是被上游改写时的退路）。
   两样都拿，缺一样就少一种格式，而不是整批失败。三种格式与页面**同目录、同主干**
   （`OutDir` = 刚写的那份 .html 的目录，`Base` = 它的文件名去扩展名）：主干名只在这一格配一次，
   不存在「网页简历叫张三、导出件叫 resume」那种两处各写一半的分叉（合并前 `baseName` 是独立一格，
   2026-10-21 随合并取消）。
5. **按姓名分目录**：文件名三格（`jsonName` / `templateName` / `htmlName`）认的是 `{点分路径}` 占位符，
   出厂默认就是 `{basic.name}/{basic.name}.json`、`{basic.name}/{basic.name}-template.html`、`{basic.name}/{basic.name}.html`；
   2026-10-25 用户裁定：旧的单段别名 `{name}` **整枚摘掉**，命名只有逐字路径这一型（存量画布不迁移，
   它现在读作「顶层有个键 name」，取不到就在判定里点名）；落盘前由 `artifactNameSegs` 逐枚取值、
   `artifactNameSegment` 收成安全字形，**取不到就判失败**而不是回落通用名；
   「待填写」「待填写姓名」这类占位字同样判死（2026-10-22 用户裁定：不许输出占位文件夹）——
   它们非空，旧的空名判据拦不住；两条都写进判定清单，约束节点带着它重问一次模型。

配置层的共同形状（照 `word_template_config.go` 那一份抄）：键名常量 + `xxxConfigKeys` 白名单 +
`xxxConfig` 结构 + `xxxCfgOf` 宽松回落。两条铁律：**非法值不判死**（这几格都是手打文本，一个错字符
让整轮任务失败的代价与收益不成比例），但**原值必须留着回显**（`RawTheme` / `InvalidMode` /
`FormatsRaw` / `MaxRepairRaw`）——静默回落会被读成「我填的那套没生效＝引擎坏了」。
主题那一格在 2026-10-21 多了一条同口径的**执行期**回落：`resumeTemplate.FallbackFrom` 记着被放弃的原值，
两枚节点都把它写成账面键 `invalidTheme` 并同句写进判定（键名沿用旧的那个，两枚节点是一套说法）。
唯一的例外是 `maxRepair`：`0` 是有意义的取值（完全不重问），所以先分辨「没填」与「填了 0」，
不能拿 `src.Int` 把两者一起当成 0。

**改完跑什么**：
- `go test ./internal/loop/nodes/` —— 含 `resume_nodes_test.go` 那 28 条（配置回落、取 JSON、
  工作区两手段、theme 三形解析、渲染/转换的每条致命出口、逐格式独立成单、未知格式名）；
- `go test ./internal/template/tplimport/` —— 那条**不走画布**的导入循环（包 2026-10-24 随模板库一起改名，
  旧路径 `internal/resume/tplimport/` 已不存在；用例数别抄在这里，现数 `grep -h '^func Test' internal/template/tplimport/*_test.go | wc -l`。
  档位三判各一条、
  验收闸的五道判据逐条、回灌重问的三种形状：只吐正文／调了清单外的名字／参数被 max_tokens 截断、
  超长数字按原文留下、模板档不许改写模板本体、入参与模型故障）。判据全在这一层，handler 与节点侧都不重抄一遍；
- `go test ./internal/web/handler/ -run TestResumeTemplate` —— 面板那一族出口的后端（用例数现数：
  `grep -h '^func TestResumeTemplate' internal/web/handler/*_test.go | wc -l`）。旧的那一手是列 9+1 且每行带
  `hasData`、预览给空 data 时改用库里那份配套 JSON 并回 `dataUsed`、上传=**交后台 agent 整理**且落点必须与
  节点侧同一处、提示词真进得了模型、跑满 3 轮仍不合规就报死、一次只收一份、两步落盘的第二步失败要回滚第一步、
  出厂件不可删、非 `.html` 退回、删模板连配套数据一起删、未知员工 404；2026-10-24 存储改址那一批另补四手：
  **列的那一趟就能列出 9 枚出厂件**（盘上没有时由这一趟补齐，`TestResumeTemplateListHasNineBuiltin`）、
  出厂件的源码读得出且**没填 `as` 就当场覆盖库根那一份**（`...SourceOverwritesBuiltin` / `...ReviseBuiltinWithoutAsOverwrites`）、
  填了 `as` 走另存而出厂件不动（`...ReviseBuiltinWithAsLeavesBuiltin`）、以及树那一族（嵌套列举 / 建删目录 /
  `TestResumeTemplateMoveTemplate` 成对搬且拒搬出厂件）；
- `go test ./internal/loop/dao/` —— `node_iface_test.go` 的 17 类普查与 58 对被拒连线穷尽清单；
- `go test ./internal/web/ -run TestResume` —— 两枚节点的跨语言围栏（用例数现数：
  `grep -h '^func TestResume' internal/web/static_resume*_test.go | wc -l`——2026-10-24 那片超千行的围栏被
  按主题拆出 `static_resume_tpl_upload_target_fence_test.go`，所以别只数那一个大文件），面板键 ⇔ Go 白名单 ⇔ 标签点名、
  栏目/纸张/格式三张表 ⇔ 后端取值域、注册点逐一登记、压缩族归属，加上「模板」那一栏的八条：
  栏注册与重绘后接线、不是浮层且给确定高度、行与钮两套钩子（模板行必须挂 `data-builtin`——右键那一段靠它认出厂件，
  认不出就给「删除 / 移进来」两条它执行不了的旋钮）、theme 不许有第二份手抄清单、
  隐藏格子三侧同名、渲染节点在 upstream 档那句「theme 不读」的现场提示、
  2026-10-23 那张上传录入表单的可关形状（`TestResumeTemplateUploadPanelIsClosableOverlay`：三套钩子各管一头
  ＋开关单一出处＋`[hidden]` 那条 display＋`.modal-box` 四条按屏算的尺寸全顶掉＋定位锚在 `.rtp-cover`
  ＋文件钮只一枚＋提示词是 textarea 且排在那颗钮的 `</label>` 之后＋`.rtp-notice` 留在表单那一片外
  ＋选完文件不即发＋上传那趟不再问确认窗＋上一版居中卡的五个类名不许长回来）、
  以及 2026-10-23 那颗「上传 HTML 文档」钮改语义后的接线一条
  （`TestResumeTemplateUploadIsAgentImport`：两枚 multipart 字段名从 Go 的常量现取而不是手抄、
  文件格不许带 `multiple`、提示词那一格必须在那颗钮的 `</label>` **之后**（在里面的话点进输入框＝弹文件框）、
  busy 那句与回执都画进同一格、回包四样读数两头都在、配套数据「点中即用」那一路的三处串）；
- `go test ./internal/dao/impl/ -run TestMigrateV19` —— 存量出厂画布的换形（只换没被改过的那几张）。
- `bash e2e/run_resume_tpl.sh` —— 出厂画布 `resume-template` 的真进程整链（38 条断言，见 §6 第 1 条）。
  脚本自己不 `go build`（harness 的既有口径），必须先构建一份新 exe 再 `MOWEN_E2E_BIN=` 指过来；
  默认占 8449（被测服务）/ 8448（假模型），已登记进 `run_all.sh` 的三处注册位。
  ⚠ 2026-10-24 实测这一套**跑不起来**：出厂种子图现在是 7 枚节点（`start/思考/成稿分流/工具/约束生成/渲染并导出/结束`），
  而它的前置组还钉着 9 枚（校验交付 + 交付验收分流那一环没了）⇒ `exit 2`。那条改形不属于「模板库落盘改址」这一族，
  是另一路在飞的活；本轮的运行期读盘由 `nodes` 那 28 条（含 ⑤′「没有数据根就一份都读不到」）与 handler 那几条代证。
- `bash e2e/run_resume_tpl_upload.sh` —— **编辑期**那一半（2026-10-24 存储改址后实测 116 条 / 58s；条数别抄在
  这里，套件自己那行 `RESULT: PASS=n FAIL=n` 是权威）：节点弹窗里那栏「模板」在真浏览器 +
  真服务 + 真磁盘上是一条闭环还是一条断链。列出厂 9 套（树顶那几行，且树上不许有 `[data-system]` 那种盘外标记
  → 由 `pinBuiltinsFirst` 钉位、由行上的 `data-builtin` 认身份）→ 上传一份自制 `.html`（核对落的是**全局模板库**
  `<数据根>/template/` 的库根，既不是进程 cwd 也不是某个员工的工作目录——2026-10-24 起不再按员工分家）
  → 传完即选中并推回 `theme` 那一格 → 预览渲的就是刚上传那一份
  （页面里读得到自制的标记串）→ 保存后库里 `workConfig.theme` 就是它 → 重开弹窗认的还是库里那份 →
  删除后盘上随之消失、格子被改成不悬空的那个 id。另钉三条反向裁定：配置栏那枚手抄主题下拉已退场（真身是一枚隐藏
  input）、工具栏上没有「简历模板」那颗按钮、不读 `theme` 的那类节点不挂这一栏。
  2026-10-22 起这一栏换了三处形（第三处是 2026-10-23 那把「+」），断言跟着加：①右栏拆成「预览 / 数据 JSON」两条页签（页签样式照知识库管理面板
  那一排），两格都常驻 DOM——切只改 `.active`，断言钉「iframe 的 srcdoc 没丢」「textarea 里的草稿没丢」；
  ②多选框从「配置」栏搬进来一批：当时是两组（约束＝必须写出内容的栏目(requireSections) / 渲染＝导出的格式(formats)），
  **2026-10-23 改判后只剩栏目那一组**——formats 搬回「配置」栏，由 `04` 的 `alTrFormatsField` 画（渲染节点编辑不需要
  模板预览，导出格式作配置项更顺手）；那一栏再画一份就是两枚同名 `data-dc-format` 勾选框，读回那句
  `querySelectorAll('[data-dc-format]:checked')` 跨栏收集，改一边另一边照旧生效。台账 F7/F8 两格分别钉这两手。
  并且数据格上多了一条「+ 添加一项」——栏目下拉从当前 JSON 现算
  （顶层数组 + `customData` 下的每个键），加出来的新项字段照该栏现有第一条的键、值留空。**2026-10-24 用户截图
  裁定这一排整删**（连 `alResumeTemplateAddItem` / `alRtpFillAddSections` / 两份 seed 表 / `.rtp-add` 三条样式）：
  要加一条经历，直接照着下面那格里现有那条复制一份改字段就行，那一排只是把同一件事包了一层皮。
  同批改的是那一格的**排版**：面板往数据格写字节时（`alRtpSetData` 一个出口，出厂样例 / 配套数据 / 上传回执
  三条来源都走它）先 `JSON.parse` 再按两空格缩进重排，解析不了就原样返回——上游那两份字节都爱把一个栏目的
  字段挤在同一行（`"basic": {"name": …, "phone": …}`），而这一格是拿来逐字段改的，横排读不动。e2e 钉的是
  「嵌套那一层各占一行」+「没有整栏挤一行的长行」+「仍能解析」，只数有没有换行不算证明（手写样例本来就带 `\n`）。
  同日第二刀把这组
  勾选框从栏底（`.rtp-body` 之后、两个页签都看得见）挪进了「数据 JSON」那一格、数据格下方——它勾的就是那份
  JSON 该长出哪些键，与预览页无关。判据因此是**几何**而不是 DOM 计数：预览页里那一块 rect 高为 0、切到数据页
  后显形且 `top` 在数据格底边之下；只数 `[data-mc-sec]` 的话「搬到预览页也常驻的老位置」照样全绿。
  ③同日第三刀（用户截图裁定）把那颗「+ 上传 HTML 文档」从左栏底收进列表栏顶那枚「+」；**2026-10-24 第五刀**
  把那枚「+」整撤（用户原话「那个按钮就不要了」）——入口只剩这棵目录树上的右键菜单一条腿：根层空白给「新建目录 /
  新建模板」，模板行只给「删除这份模板」。**同日第六刀**（用户那句「导入到这里面的东西没用去掉」，截图圈的就是
  栏顶那行「导入到：___ ✕」）把那一行读数**连同它背后那枚隐式状态 `st.dir`** 一起整撤，改判两件事：
  ①「这一份落到哪一层」改由上传表单里「模板名称」那一格自己说——写成 `目录/名字` 就落进那一层；右键某目录点
  「新建模板」时那一格当场预填成 `目录/`（只换前缀、留着他已经敲过的那段名字），右键空白＝不写前缀、落根层。
  ②移动的方向由**右键的那一行目录**给：目录行给「新建子目录 / 新建模板 / 删除目录」，并在左栏确实选着一份
  搬得动的模板时多出一条「把选中的模板移进来」（判据 `alRtpSelMovableInto`：得选着东西、不是出厂件、且还没在
  那一层或其子层里）——一条点了必然报错的条目就是装饰，所以它按条件给，不给就是那三选一。
  落点由此只剩名字格一个出处：删掉那枚目录时，指向它的那串前缀必须跟着撤（`alRtpDropDeadNamePrefix`，对着刚重拉
  的树判，所以删父目录连子层前缀一起清），留着就是让名字格写一个盘上已经不存在的落点。
  同一批把第五刀那枚**虚拟目录**「内置」也一并退场：它存在的理由正是「出厂件住在 `go:embed` 里、盘上无处安放，
  界面上只能凭空画一组」；2026-10-24 落盘改址（用户原话「不要嵌入方式引用，释放到 `.mowen/template/` 通过目录来管理」）
  之后盘上就是它们的住处，盘上有了原件，那一组凭空的东西必须跟着走——台账（`.layout.json`）与盘上结构会各说一套，
  而界面上只能有一套账。出厂那 9 套从此住在库里那枚**真的**叫 `内置` 的目录下（2026-10-24 第九回合，
  用户原话「我让你把内容模板挂内置目录下面」——上一批把它们钉在库根树顶、把「内置」当一枚虚拟组，那还是两套账的一半）：
  库根那一屏不再列得出出厂模板行，`pinBuiltinsFirst` 只剩「把 `内置/` 这枚目录钉在树顶」这一件事
  （`sortNodes` 按名字排，中文目录名之间排不出用户心里那条序，出厂那一层只能钉不能排）。
  同一批把「两枚坐标」与那条**条状背景**一起钉住（用户那句原话「显示文件不要那个条状背景」）。
  树上一行同时带 `path`（盘上真实相对路径 `内置/classic`）与 `id`（规范 id，出厂件＝裸名 `classic`），少发任何一条都会出事：
  只发 path ⇒ 存量画布里那枚 `classic` 判成「已不在库里」，并在整树重拉那一刻被悄悄改选成第一枚；
  只发 id ⇒ 删「内置」那一层的确认句按前缀数出 0 份、点下去却真删掉 9 份（唯一出处是 `tplNodeToJSON` 上方那段 ⚠）。
  前端行键与选中态按 id 算（`var key = n.id || n.path;`——后端没发 id 时才回落 path），只有按前缀的算术认 path。
  条状背景的根因**不在列表那一族**：`style.css/27` 给「模板名称」那枚输入框写的皮用的是裸类名 `.rtp-name`，
  而列表每一行的名字也叫 `.rtp-name`（一枚 `<span>`），1px 边框加圆角底色于是跟着套到每一行上。
  修法是把那条选择器收紧成 `input.rtp-name`——**不是删掉那条规则**（表单里那枚输入框还得有皮），
  所以 e2e 两头各量一条：行内名字 span 必须平（含选中那一行），表单那枚 input 必须还量得到 1px 边框。
  只量前者会放过「整条规则被删掉」那种假绿。
  那一行同样**不给右键菜单**：判据是行上的 `data-builtin`（`04a` 的 contextmenu 第一段 `tg.kind === 'tpl' && tg.builtin`
  就当场回执，连浏览器那一份原生菜单一起拦掉），删除与移进来两条它都执行不了（删了下次启动按出厂那份补回来；
  `内置/` 那一份是释放落点，移走会长出第二份同名版式，而 `classic` 又是回落要读的缺省主题），
  给就是两枚死旋钮；它只留「能改」那一条——源码读口对出厂件同样开，`writable` 恒为 `true`。
  「新建模板」= 原那颗「＋导入」点开的那张表单，落点跟着右键那一行走（右键某目录＝那一层当场写进名字格的前缀；
  右键空白＝落根层）。同日第四刀（同一颗钮，
  用户再裁一次「不采用弹出窗，用 modal-box 样式录入框，覆盖整图二上，提示词录入为 memo」）把它从「居中一张
  **可关的卡**」换成**一张铺满右栏内容区的录入表单**（`.rtp-upload-form` 直接挂 `.modal-box`；卡头一枚 ✕ 与页脚
  一枚「取消」收起、整理成功自动收起、失败留着方便重选文件；提示词那一格从一行 input 换成 textarea，那颗文件钮
  底下多出一行「已选：<文件名>」；提交由「选完文件即发」改成页脚那颗「生成 HTML 模板」，随之撤掉提交后再问的
  那扇确认窗——页脚那颗就是同意本身，表单里那句「要等模型跑完、不成功不落地」已经把代价写在界面上）。
  五处形状是刻意的，各自都有一条只有真浏览器才量得到的失效：表单锚在新长的 `.rtp-cover`（两条页签连同页签底下
  那一整块，就是用户圈住的那一片）而不是 `.rtp-main`——`.rtp-notice` 那句「正在调用模型整理模板…」与 `.rtp-warn`
  必须留在环外，盖住它们就是把这一族唯一交代「没卡住、在等模型」的地方藏起来；`.modal-box` 那四条是按屏算的
  （460px / 92vw / min(88vh,100%) / `display:flex`），四条都得顶掉，并配一条
  `.rtp-upload-form[hidden]{display:none}`——少任何一条它就退回居中一小块、或永远关不上；
  收起只切 `hidden`、表单常驻 DOM——销毁重建会连用户刚填的提示词与选好的文件一起丢；提示词那一格必须排在
  `</label>` **之后**（label 套着的控件都是那颗文件钮的替身，在里面打字＝弹文件选择框）；
  文件钮全栏只此一枚——留两份时 `querySelector('[data-rtp="files"]')` 只认第一枚，往另一枚填文件不发请求。
  判据因此是**实量矩形（表单四边包住 `.rtp-cover`/`.rtp-tabs`/`.rtp-stage`、`.rtp-notice` 的顶边在表单底边之下）
  + `closest()` 归属**，不是类名：Go 那侧的 `TestResumeTemplateUploadPanelIsClosableOverlay` 只能钉字符串接线，
  少了 `[hidden]` 那条样式、锚错环节、四条尺寸漏顶一条、开关不落这四件事都得在页面里量才看得见。
  2026-10-23 这一套改跑**导入循环**那一半，假模型也换成 `e2e/fake_llm_resume_import.js`——它按**后端下发的工具名**
  回话（档判错就交错，由后端那句「没有交 template」接住并 400，假模型不替后端把错掩盖掉），断言侧从它的
  `/__log` 上量这一条链唯一看不见的那段：恰好两跳、`firstRound` 由真到假、第二轮被回贴的正文里点着 `basic.name`、
  面板那一格那句提示词真进了请求（`reqSection` 读得到「双栏」）。**两档各跑一遍**：成品文档走 convert（盘上那份
  带 agent 的标记串、不带原文那枚），已是一份模板的走 template（盘上字节**仍是上传原文**，模型交回来的那份被丢弃）；
  配套数据 `<id>.json` 与模板同批落盘、选中即灌进数据格（重开弹窗认的还是它，而不是面板那份写死的「张三」）、
  删除时两个文件一起消失；同步等待期间那一格必须写着「正在调用模型整理模板」。默认占 8451 / 8450，同样登记进
  `run_all.sh` 的三处注册位。脚本每次先 `rm -rf` 那份工作目录，**2026-10-24 起还要先清数据根**：模板库改址后
  上传的那几份躺在 `<数据根>/template/` 里，只清工作目录等于把上一轮的残留带进「上传前库里只有出厂
  9 套」这一格（假红，反过来也假绿），而复用同一个 worker 名还会撞 `DUPLICATE_NAME` ⇒ 建 worker 失败、整套一条断言都不跑；
  kinds 那一套（8453 / 8452）同一批补上同一条清根。这套也有牙，量过：把 `alRtpPushTheme` 里 `f.value = st.sel;` 改成空转后重编译，
  同一条命令跑出 **6 FAIL / exit 1**（红在「传完即选中」「保存后库里就是它」「重开认的还是库里那份」「渲染节点那一格」
  四路，外加删除与盘上两处连锁），源码按 sha1 还原。

## 6. 还没被自动化的两件事

1. **约束节点的整条生成链由 `e2e/run_resume_tpl.sh` 那一套真进程跑**（2026-10-21 落地，38 PASS / 0 FAIL，
   16s；假模型 → 交一份被发明键 `experiences` 的坏 JSON → 当场判死并重问 → 第二份才落盘）。
   节点单测刻意不覆盖它：那里的产出是一整份 JSON，桩在单测层只能证「函数被叫过」。
   **编辑期**那一半（面板选中 ↔ 那一格的值 ↔ 盘上那份文件）由 `e2e/run_resume_tpl_upload.sh` 跑，两套合起来才叫「上传的模板真被用上」。
   2026-10-23 第四刀后重跑：**79 PASS / 0 FAIL / 46s**（被测二进制 `tmp/server_tpl.exe`，仓库根那份没动）。
   2026-10-24 落盘改址这一批之后（同一份 `tmp/server_tpl.exe`，清过数据根起跑）：编辑期那套 **116 PASS / 0 FAIL / 58s**，
   四种文档那一套 **77 PASS / 0 FAIL / 35s**；执行期那套（`run_resume_tpl.sh`）**没跑通**——它的前置组还钉着出厂图
   9 枚节点，而种子图现在是 7 枚（另一路在飞的改形），`exit 2` 停在断言之前，故本轮的运行期读盘只由 Go 那侧代证。
   那一套里那句「确认框说的话」现在由**页内观察器**收：同日另一路批次把删除那一族的 `confirm` 换成了
   `window.confirmDialog`（`.modal` + 取消/确定），原生 `page.on('dialog')` 从此一条也收不到，
   而症状不是某条断言红、是删除那趟**根本不发请求**（下游 25 条一起红）。第四刀之后上传那一趟不再问确认窗
   （页脚那颗钮就是同意本身），观察器于是兼一条反向断言：整趟上传零条确认框。观察器的两条判据别省事：
   `.modal-head` 的文本实测连卡头那枚 ✕ 一起读（`确认×`），只能按「以『确认』开头」比；
   这一页常驻 18 枚 `.modal`（各弹窗骨架，display:none，其中一枚头写着「请确认」），必须再按可见高度筛，
   否则装上观察器那一拍就把常驻弹窗当确认框点了。
   这套有牙，量过：把 `model_constraint.go` 循环里那一句 `if rep.OK() {` 改成 `if true {`
   （＝校验结果不再决定要不要重问/落盘）重新构建后同一条命令跑出 **20 FAIL、退出码 1**，
   红在那三枚交付件全部「文件缺失」、`attempts=1`、以及画布状态收成 `error`；源码按 sha1 逐字节还原。
2. **本族的变异台账在 `scratch/resumenodemut/`**（79 格 = 上一本 64 格（48 抓 + 2 格如实登记为对照，0 非法）
   + 2026-10-23 第四刀重写后的 **U 族 15 格**（第三刀那 10 格的锚点全落在旧的居中卡上，逐格换掉）；
   整本同日已在快照副本跑完：**63 抓 / 2 对照 / 0 非法 / 2 与期望不符（N6、M4）/ 12 SKIP**；
   旧那 12 格 SKIP 的锚点仍落后于并发批次（`doc_convert` 改名那一批），SKIP 只说明锚点找不到、不说明形状没牙；
   2026-10-21 两次扩容：批准「pptxgen 两处偏差按解析器就文案」补 P1~P3；「模板」栏搬进节点弹窗那一批补
   RS 族 4 格（一处解析的三条回落与「没工作目录就不许猜 cwd」）、H 族 2 格（面板列得出/预览点得中都必须
   与节点侧同一处目录）、F 族 6 格（行委托两套钩子、重绘后接线、门控放宽、函数被关回画布体内、
   状态改回模块级单例、撤掉那条确定高度），并把随旧形状失效的三格换形：M3（`InvalidTheme` 已不存在 →
   改钉「先解析工作目录再烧模型调用」那条次序）、N2（`loadTemplate` 现返回 `resumeTemplate` → 改钉跨档不回落）、
   W3（主题下拉已删 → 改钉 theme 格子三侧同名，另补 W7 钉反向）。
   2026-10-23 补 **A 族 12 格**，管的是「上传 HTML 文档＝交后台那条不走画布的 agent 循环」这一整条链：
   A1 模板档必须丢开模型吐回的模板、只用上传那份字节（`import.go` 里那句档位判定）、
   A2 渲不出 `basic.name` 就不收（验收闸最后那道）、A3 `Classify` 的「解析得过 ⇒ 模板档」判反、
   A4 调了清单外的工具名必须回灌重问、A6 提示词在模板档里不许带 `template` 字段（否则模型会顺手改写用户的模板）、
   A5 超长数字按原文留下（删掉 `dec.UseNumber()`）、A7 节点上填的提示词真得进请求、
   A8 一次只收一份（`len(hdrs) > 1` 放宽成 `> 2`）、A9 两步落盘的第二步失败要把第一步回滚、
   A10 删模板连配套 `<id>.json` 一起删、A11 前端「点中即用」那条 `dataDirty` 闸、A12 busy 之外还得画回执。
   **其中两格先是逃掉的，各自都追到了根因、不是登记成对照了事**：A5 逃是因为夹具本身钝——11 位电话在
   float64 里精确、而 Go 的 JSON 编码器对 1e21 以下的数用定点格式，删掉 `UseNumber` 是等价变异，
   于是补了 `TestRunKeepsLongDigitsVerbatim`（18 位 `json.Number`）给它长牙；F5 逃是因为**围栏自己松了**——
   它只查 `m._rtp` 这个名字在不在场，而取状态那个 getter 里也写着它，已收紧成认「创建那一句在场」
   （`m._rtp = alRtpState()`）。这两处一个改判据一个补用例，产品语义没动。
   同日按「formats 搬回配置栏」那条改判补了 **F7/F8 两格**（判据是 `TestResumeSectionOptionsMatchDataContract`
   新写的那三条：配置栏那一支得真调 `alTrFormatsField(`、模板栏那个槽不许再出现任何 `FormatsField(`、
   上一代那枚 `alDocFormatsField` 不许长回来），两格各挡一头——「只画一处」这条裁定两头都可能被破，
   而破掉之后界面上照样齐全、零报错；复跑 F1~F8 + A11/A12 共 **10 格全抓**。
   同日第四刀「那颗钮从居中浮层改成铺满右栏内容区的 modal-box 录入表单、提示词录入为 memo、
   提交改成页脚那颗钮」把 **U 族整族重写成 15 格**（判据还是 `TestResumeTemplateUploadPanelIsClosableOverlay`，
   15 格各挡一头：`[hidden]` 那条 `display:none`、`position:absolute + inset:0`、`.rtp-cover` 那枚 `relative` 锚、
   `.modal-box` 四条按屏算的尺寸漏顶一条、重画不按开关落 hidden、「+」不落开关、✕ 与「取消」不落开关、
   整理成功不收表单、`.rtp-notice` 被圈进表单那一片、那张表单缺省就开着、memo 换回一行 input、
   提交权回到文件格（选完即发）、上传那一趟再问一扇确认窗、上一版居中卡的类名长回来、
   页脚那颗的钩子名两头漂了），
   跑在快照副本里逐格实跑 **15 格全抓**、0 非法——这一族没有一格是登记成对照放过的。
   整本 79 格同日一并跑完：**63 抓 / 2 对照 / 0 非法 / 2 与期望不符（N6、M4）/ 12 SKIP**，
   与期望不符那两格的归因见下一段（都不是本族第四刀新加的形状）。
   它会把产品源码临时改坏再跑判据，所以**跑之前必须确认没有别的构建在飞**，且它不进 git。
   这条在 2026-10-23 有了具体的形状：本仓同时有另一路批次在写同一棵树（当天 `desktop/geometry.go`、
   `04b`、`resume_nodes_test.go` 都有人动过），逐格「读原字节→下毒→跑→按 sha1 还原」在这种树上不安全，
   所以整本跑在一份 tar 快照副本里（当天两份：`D:\dev\scratch\resumemut-copy` 与改了围栏之后的
   `resumemut-copy2`，排除 `.git`/`tmp`/`workspace`/`e2e`/`scratch`/`build_tmp`/`resume-assistant`/根 `server.exe`，
   `.mowen` 那 3.4 GB 模型数据也要排掉；`robocopy` 那条路不通，用 `tar -cf -`/`tar -xf -`，
   副本再单独补一份 `scratch/resumenodemut`——台账自己不在主副本里）。
   跑法：`python scratch/resumenodemut/run_all.py drycheck` 先验锚点，再 `... run` 逐格下毒；
   改动上面任何一条「承重口径」后重跑它，`ledger.md` 里出现 `!=` 就是这一族漏判，必须补判据而不是删格子。
   **2026-10-24 落盘改址这一批没有跑它**，理由写在这里而不是含糊过去：本仓当天同时有另一路批次在写同一棵树，
   且当天真的在反复重建 exe——台账的「读原字节→下毒→重建→跑判据→按 sha1 还原」在这种树上不安全（在飞构建会把
   别人的改动烘进出厂 exe，或被别人占住共享产物 ⇒ 变异体压根没进二进制，账面就成了假账）。
   这一批的牙因此先由判据本身给：`render` 那四族用例（释放只补缺失、唯一读口那次惰性自愈、树与移动、旧库搬迁）、
   handler 那几条（出厂件读得出也覆盖得动、带 `as` 走另存且原出厂件不动、移动成对搬且拒搬出厂件）、
   web 围栏那条 `data-builtin`（认不出出厂件就给两枚死旋钮），以及 e2e 那两组（树顶九行、右键按类型给条目、
   移动真 rename 且根层不留底）。**下一批若要补跑**：先把 `run_all.py` 的锚点逐格 drycheck 一遍——
   被这批换掉的对象（`.layout.json`、虚拟「内置」组、`[data-system]` 那种盘外标记）都已不在盘上，
   锚点找不到会整片 SKIP，而 SKIP 只说明锚点落后，不说明形状没牙。
   **本轮账面**（2026-10-23 第四刀后整本重跑，63 抓）：除那 63 抓之外，`2 与期望不符 N6,M4` + `12 SKIP（锚点落后）N1,N5,D1,D2,D3,D4,D5,I1,I2,S1,V1,V2`
   ——全都不是这一族漏判，而是另一路批次改了被钉的对象，两件事分开看：D1~D5 那五格是**文件缺失**
   （`nodes/doc_convert.go` 与 `doc_convert_config.go` 已不在盘上，而 `doc-convert` 这个键在
   `migrate_v19.go` 与 web 围栏里还留着引用；`services/templates_resume_tpl_test.go:68` 现在就断言这张出厂图上
   **没有** `doc-convert` ⇒ 那一枚转换节点是整族退场还是并进别处，要等他们给口径，本族不替他们改文档）；
   其余七格（N1、N5、I1、I2、S1、V1、V2）是**锚点在那份文件里落到 0 处或 2 处**（注册表、出厂种子与
   `migrate_v19` 签名的形状被那批改过）——SKIP 只说明锚点找不到，不说明形状没牙。
   另两格与期望不符：render 节点「改写内容通道」的裁定当天反向且测试跟着改名（N6）、
   `safeArtifactRel` 取代了 `safeArtifactName` 且转义另有 `resume_nodes_test.go:303` 覆盖（M4）。
   等那批落地后按现形换格，别删。`run_cell` 已改成「文件不在就 SKIP」，并把 SKIP 从退出码里分开算——
   整本扫到一半 `FileNotFoundError` 会让 `ledger.md` 根本写不出来（当天第一次真踩过）；
   复跑 `drycheck` 报的 12 处 `ANCHOR x0/x2` 与这 12 格一一对上，余下 67 格锚点全部唯一（也就是盘上没有残留的毒）。
   两格对照（本族刻意不判的形状）：面板侧把 `maxRepair` 夹进 0..3 的那一手（后端 `clampRepair` 有判据，
   面板读回这一手没有）；说明书里「判不通过时不写内容通道」那一句被改反（文案与实现分叉没有文本围栏）。
   还有一条记在台账文件里而不在这份文档里规矩：**锚点按各自文件的行尾走**——本仓 `core.autocrlf=true`，
   检出的老文件整本 CRLF、本族新写的四处是 LF，多行锚点不重打行尾就会 `ANCHOR x0`（量的不是形状变了）。

## 7. 第九回合（真搬家 + 那条「条状背景」）：验证资产与账面

用户两句原话：「我让你把内容模板挂内置目录下面」「显示文件不要那个条状背景」。两刀落成的形状与各自的尺子：

**① 出厂 9 份真搬进 `<数据根>/template/内置/`**（AskUserQuestion 三选后拍定的就是这一条：改
`ReleaseBuiltinTemplates` 的落点，启动时把还躺在库根的那 9 份一次搬过去、不碰用户自己的；
id 一个都不改，`classic` 照旧解析得到，回落那条不拆）。「内置」从此是树上一枚**真目录**：能进能退、
右键那套四条都真执行得动，也守住「树上只有盘上有的行」。承重的次序是**先搬家、再补缺**，同一枚
`releaseMu` 同一趟（`moveBuiltinsIntoGroupDir` 走在补齐之前），反过来的话 `内置/classic.html` 先拿到出厂字节、
用户改过版式的那一份随后被降格成 `classic-2`——他看到的是「我改的经典版自己变回出厂的了」。
`freeStem`/`stemFree` 把出厂裸名永远当已占用：真搬家之后库根那个位置是空的，按盘比会放行一枚 `classic.html`
落进库根，而 `templateRel` 根本不读它——列得出、读不到，且没有任何回执。

**② 两枚坐标**（这一刀是①逼出来的）：树上一行同时带 `path`（盘上真实相对路径 `内置/classic`）与 `id`
（规范 id，出厂件＝裸名 `classic`）。少发任何一条都会出事，而且两处坏法不同：只发 path ⇒ 存量画布里那枚
`classic` 判成「已不在库里」，并在整树重拉那一刻被悄悄改选成第一枚；只发 id ⇒ 删「内置」那一层的确认句按前缀
数出 0 份、点下去却真删掉 9 份。前端行键与选中态按 id 算（`var key = n.id || n.path;`），只有按前缀的算术认 path。
唯一出处写在 `tplNodeToJSON` 上方那段 ⚠ 与 `tree.go` 口径 4。

**③ 条状背景**：根因**不在列表那一族**。`style.css/27` 给「模板名称」那枚输入框写的皮用了裸类名 `.rtp-name`，
而列表每一行的名字**也叫** `.rtp-name`（一枚 `<span>`），1px 边框加圆角底色就跟着套到每一行上。
修法是把那条选择器收紧成 `input.rtp-name`——**不是删掉那条规则**（表单里那枚输入框还得有皮）。
所以 e2e 两头各量一条计算样式：行内名字 span 必须平（含选中那一行），表单那枚 input 必须还量得到 1px 边框；
只量前者会放过「整条规则被删掉」那种假绿。

### 账面（2026-10-25 实跑）

- Go：`go test ./internal/web/... ./internal/template/...` 全绿。新增一条 HTTP 层用例
  `TestResumeTemplateTreePinsTwoCoordinatesAndBuiltinSlot`（钉五件事：`内置` 是 `type:"dir"` 且带 `builtin`、
  `内置/classic` 那一行的 `id`/`path` 逐字各就各位、用户件的 `id` 与 `path` 相同、两种写法的删除与移动都 400
  且理由点名「出厂」/「不可删除」、被拦之后仍在原地，外加一条反向 `甲/classic` → 真目录 200）；
  围栏 `TestResumeTemplateTreeKeepsSelection` 的第三条判据从「按 `n.path` 比 st.sel」换成三条现量
  （行键取 `n.id || n.path`、选中比的是 `key`、**不许**再出现 `n.path === st.sel`）。
- e2e：`bash e2e/run_resume_tpl_upload.sh` **136 PASS / 0 FAIL / 64s**（第八回合那 121 条之上加 11 格，
  上一记 132 条；2026-10-25 那一刀「上传文档应该调整到选中框内」新写 3 条判据，整趟读数从 132 走到 136）：
  已选那一行对虚线框的**实量包含关系**
  （`getBoundingClientRect` 两头各量一次，`inside` 由四边算出来，不是读类名）、那一圈 `dashed` 长在容器上
  而那颗文件钮 `border:none`、点行内那枚「✕ 去掉这份」时 `page.on('filechooser')` **计数为 0**
  （塞进 label 那种写法就在这里炸：✕ 成了文件钮的替身）、去掉之后重选同一份仍成；
  被测二进制 `src/tmp/server_tpl.exe`，仓库根那份用户正在跑的没动）。因为面板一次只列一层，
  整库账改走现拉树的 `libCounts()`（层级无关），形状账分「库根」与「内置层」两屏各量，
  每一趟点行/删除/改选前先 `backToRoot()` 或 `intoDir('内置')`；旧写法「直接 querySelector 那一行」
  在出厂件上找不到也返回 true，等于没牙，已全部换成 `pickRow()`。`run_resume_tpl_kinds.sh` 复跑 **77 PASS / 0 FAIL / 35s**。
- 变异台账：新开一本 `scratch/bkinmut/run_all.py`（不进 git），**17 格 = 16 抓 / 1 格如实登记为没牙（R8）/ 0 非法**，
  聚合 sha1 收尾与出厂逐字节一致。C1 那一格（皮退回裸类名）只能由真浏览器判，实测 3 格红。
  跑法、逐格判决与那条 M4 复活的教训（**夹具给的落点必须是盘上真存在的目录**——移动那两条闸排在目标目录校验之后，
  落点是枚模板时请求在「目标目录不存在」就停了，闸根本没走到，第一次就是这么活下来的）都写在该目录的 `ledger.md`。
- 那一刀另外补了四格在 `scratch/resumenodemut/run_all.py`（U 族，判据名同为
  `TestResumeTemplateUploadPanelIsClosableOverlay`）：U16 把已选那一行搬回框外、U17 把它塞进那颗文件钮的 label、
  U18 让容器那圈 `dashed` 退回 `solid`、U19 让文件钮自己再画一圈（框中框）。**四格全抓**，逐格还原后 sha1 与跑前一致。
  ⚠ 这一本整本的账面**已不适用**：`drycheck` 现报 83 格 / 36 格不能下刀——18 格点的那些路径已不存在
  （另一路会话正把整族 `src/internal/resume/` 改名成 `src/internal/template/`，`resume/render`→`template/render`、
  `resume/tplimport`→`template/tplimport`，本回合没跟着搬），另 18 格的锚点落在 2026-10-25 那两刀之前的老串上
  （「覆盖整片面板」把 `// /rtp-cover…` 改成 `// /rtp-body`、树形那一轮重画了 `.rtp-body` 那一片）。
  这不是本族漏判；复跑整本前要先重锚、并把路径改成现名，本回合只按单格复跑新加的那四格。

### 这一批留下的两条待裁（本回合没动）

1. **`内置` 那一层的「删除目录」真执行得动**：`render.DeleteTemplateDir` 没把这枚库根目录当保留名挡掉，
   右键给的四条里包含它，点下去连 9 份出厂件一起 `RemoveAll`、用户改过的那一版从此按出厂值补回；
   而出厂**模板行**本身反而一条菜单都不挂（只有一句栏底回执）。要么给这一层加闸，要么右键不给那条。
   e2e 里那一格因此只读菜单标签与动作名，**从不点击** `deldir`（页内确认框观察器会自动点确定）。
2. **R8 那一格没牙**：「补缺写失败必须计入 `errs`」在 `t.TempDir()` 里造不出失败（Windows 目录只读属性不挡创建文件，
   把目标位做成同名目录又被上面那句 `fileExists` 判成「已存在」跳过）；要补牙得给释放那一步开一条可注入的写手接缝，
   那是改行为的重构，不在本回合档位内。
